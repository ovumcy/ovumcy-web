package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/valyala/fasthttp"
)

const largeRestoreBytes = maxRequestBodyBytes

func newRestoreUploadTestApp(t *testing.T, owners int) (*fiber.App, []string) {
	t.Helper()
	originalWriter := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(originalWriter) })

	handler, database := newRateLimitTestHandlerAndDB(t)
	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		RateLimits:      uniformRateLimits(t, 1000, time.Minute),
	}, handler)
	cookies := make([]string, owners)
	for i := range cookies {
		cookies[i] = loginOnProductionStack(t, app, database, fmt.Sprintf("restore-upload-%d@example.com", i))
	}
	return app, cookies
}

// sendRestore opens a connection and sends a restore's head, framed by framing,
// and the first bytes of its body.
func sendRestore(t *testing.T, address, cookie, framing, body string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := io.WriteString(conn, "POST "+importJSONPath+" HTTP/1.1\r\nHost: app\r\nAccept: application/json\r\n"+
		"Content-Type: application/json\r\nConnection: close\r\nCookie: "+cookie+"\r\n"+framing+"\r\n\r\n"+body); err != nil {
		t.Fatalf("write: %v", err)
	}
	return conn
}

// keptAnswer reads one response the server does not close the connection after.
func keptAnswer(t *testing.T, conn net.Conn) int {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.Close {
		t.Fatalf("the server closes the connection after its %d", response.StatusCode)
	}
	return response.StatusCode
}

func declaredLength(length int) string { return fmt.Sprintf("Content-Length: %d", length) }

// waitForRestoreStatus repeats a restore until it gets the wanted status: a
// slot is given back on the server's side of a connection, after the client has
// seen it end.
func waitForRestoreStatus(t *testing.T, want int, attempt func() int) {
	t.Helper()
	got := 0
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = attempt(); got == want {
			return
		}
	}
	t.Fatalf("status %d, want %d", got, want)
}

// ASVS V15.2.2: fasthttp sets a restore's declared 16 MiB aside before the body
// arrives, so stalled restores are held to one per account and two in all, and
// what one signed-in client can make the server hold stays small.
func TestASVS_V15_2_2_StalledRestoresCannotFillTheMemory(t *testing.T) {
	const attempts = 24
	app, cookies := newRestoreUploadTestApp(t, 1)
	address := listenRawTestApp(t, app)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	conns := make([]net.Conn, attempts)
	for i := range conns {
		conns[i] = sendRestore(t, address, cookies[0], declaredLength(largeRestoreBytes), "{")
	}
	refused := 0
	for _, conn := range conns {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		line := make([]byte, len("HTTP/1.1 429"))
		if _, err := io.ReadFull(conn, line); err == nil && string(line) == "HTTP/1.1 429" {
			refused++
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("%d stalled restores hold %d MiB, %d refused", attempts, held>>20, refused)
	if held > 3*largeRestoreBytes {
		t.Errorf("one account's stalled restores hold %d MiB", held>>20)
	}
	if refused != attempts-1 {
		t.Errorf("%d of %d simultaneous restores were refused, want all but one", refused, attempts)
	}
}

// ASVS V15.2.2: a few KiB sent compressed can spell 16 MiB of list values, so
// what one restore makes the server hold is measured from the socket on. The
// service's own cases are in internal/services/import_memory_test.go.
func TestASVS_V15_2_2_ASmallCompressedRestoreCannotFillTheMemory(t *testing.T) {
	app, cookies := newRestoreUploadTestApp(t, 1)
	token, csrfCookie := issueCSRFFormCredentials(t, app)
	address := listenRawTestApp(t, app)
	body := `{"entries":[0` + strings.Repeat(",0", (largeRestoreBytes-16)/2) + `]}`
	framing := gzipFraming(t, body) + "\r\nX-CSRF-Token: " + token
	packed := gzipString(t, body)

	// Live heap, counted by each cycle of a collector that runs often: garbage
	// not yet collected depends on the machine.
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	live := func() uint64 {
		sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		metrics.Read(sample)
		return sample[0].Value.Uint64()
	}
	runtime.GC()
	before := live()
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		top := before
		for {
			top = max(top, live())
			select {
			case <-stop:
				peak <- top - before
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	conn := sendRestore(t, address, cookies[0]+"; "+csrfCookie, framing, packed)
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	answer, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	status := response.StatusCode
	close(stop)
	held := <-peak
	// The size limit in front of the restore answers 413 too, with another key.
	if !strings.Contains(string(answer), `"error":"import file too large"`) {
		t.Errorf("the file was not refused by the entry limit: %.200s", answer)
	}
	t.Logf("%d KiB sent, answer %d, %d MiB held at most", len(packed)>>10, status, held>>20)
	if status != http.StatusRequestEntityTooLarge {
		t.Errorf("answer %d, want %d for a file past the entry limit", status, http.StatusRequestEntityTooLarge)
	}
	if held > 8*largeRestoreBytes {
		t.Errorf("a %d KiB upload made the server hold %d MiB", len(packed)>>10, held>>20)
	}
}

func TestLargeRestoresAreLimitedPerAccountAndInAll(t *testing.T) {
	app, cookies := newRestoreUploadTestApp(t, api.MaxConcurrentLargeRestores+1)
	address := listenRawTestApp(t, app)
	full := "{" + strings.Repeat(" ", maxOrdinaryRequestBodyBytes) + "}"
	complete := func(cookie string) int {
		status, _ := readAnswer(t, sendRestore(t, address, cookie, declaredLength(len(full)), full), 5*time.Second)
		return status
	}

	// An upload holds the account's slot once a second, complete one is refused.
	held := make([]net.Conn, api.MaxConcurrentLargeRestores)
	for i := range held {
		waitForRestoreStatus(t, http.StatusTooManyRequests, func() int {
			if held[i] != nil {
				_ = held[i].Close()
			}
			held[i] = sendRestore(t, address, cookies[i], declaredLength(largeRestoreBytes), "{")
			_ = held[i].SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			if _, err := held[i].Read(make([]byte, 1)); err == nil {
				return 0
			}
			return complete(cookies[i])
		})
	}
	other := cookies[len(cookies)-1]

	status, body, header := sendRawRequest(t, address, "POST "+importJSONPath+" HTTP/1.1\r\nHost: app\r\nAccept: application/json\r\n"+
		"Content-Type: application/json\r\nCookie: "+other+"\r\n"+declaredLength(largeRestoreBytes)+"\r\n\r\n")
	readLimit := fmt.Sprintf("%.0f", app.Server().ReadTimeout.Seconds())
	if status != http.StatusTooManyRequests || header.Get("Retry-After") != readLimit || !strings.Contains(body, `"too many requests"`) {
		t.Fatalf("a restore past the limit: status %d, Retry-After %q, body %s", status, header.Get("Retry-After"), body)
	}

	// The limit is on large bodies: an ordinary restore still reaches the app's
	// own checks, and so does a length no slot would help.
	for name, tc := range map[string]struct {
		framing, body string
		want          int
	}{
		"small":            {declaredLength(2), "{}", http.StatusForbidden},
		"small, chunked":   {"Transfer-Encoding: chunked", "2\r\n{}\r\n0\r\n\r\n", http.StatusForbidden},
		"small, gzip":      {gzipFraming(t, "{}"), gzipString(t, "{}"), http.StatusForbidden},
		"gzip, expanding":  {gzipFraming(t, strings.Repeat(" ", maxOrdinaryRequestBodyBytes+1)), gzipString(t, strings.Repeat(" ", maxOrdinaryRequestBodyBytes+1)), http.StatusTooManyRequests},
		"past the 16 MiB":  {declaredLength(largeRestoreBytes + 1), "", http.StatusRequestEntityTooLarge},
		"100-continue":     {declaredLength(largeRestoreBytes) + "\r\nExpect: 100-continue", "", http.StatusTooManyRequests},
		"chunked past cap": {"Transfer-Encoding: chunked", fmt.Sprintf("%x\r\n", largeRestoreBytes), http.StatusRequestEntityTooLarge},
	} {
		if status, _ := readAnswer(t, sendRestore(t, address, other, tc.framing, tc.body), 5*time.Second); status != tc.want {
			t.Errorf("%s: status %d, want %d", name, status, tc.want)
		}
	}

	// Giving one up frees it, for another account too.
	_ = held[0].Close()
	waitForRestoreStatus(t, http.StatusForbidden, func() int { return complete(other) })
}

// A restore that had its slot and still ran past 16 MiB is too large, not one too
// many: a client told 429 would send the same file again and again.
func TestARestorePastItsCapIsTooLargeWithEverySlotFree(t *testing.T) {
	app, cookies := newRestoreUploadTestApp(t, 1)
	address := listenRawTestApp(t, app)
	pastCap := fmt.Sprintf("%x\r\n", largeRestoreBytes+1)
	for _, tc := range []struct{ name, framing, body string }{
		{"declared", declaredLength(largeRestoreBytes + 1), ""},
		{"chunked", "Transfer-Encoding: chunked", pastCap},
		{"chunked, gzip", "Transfer-Encoding: chunked\r\nContent-Encoding: gzip", pastCap},
	} {
		if status, _ := readAnswer(t, sendRestore(t, address, cookies[0], tc.framing, tc.body), 5*time.Second); status != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: status %d, want %d", tc.name, status, http.StatusRequestEntityTooLarge)
		}
	}
}

// A slot comes back however the request ends, so a finished or broken restore
// does not refuse the account's next one.
func TestARestoreSlotComesBackHoweverTheRequestEnds(t *testing.T) {
	app, cookies := newRestoreUploadTestApp(t, 1)
	app.Server().ReadTimeout = time.Second
	// Counts the restores given a slot: a client that leaves reads no answer, so
	// nothing else tells when the server has taken its head.
	var slotsTaken atomic.Int64
	limit := app.Server().HeaderReceived
	app.Server().HeaderReceived = func(header *fasthttp.RequestHeader) fasthttp.RequestConfig {
		config := limit(header)
		if config.MaxRequestBodySize > maxOrdinaryRequestBodyBytes {
			slotsTaken.Add(1)
		}
		return config
	}
	address := listenRawTestApp(t, app)
	full := "{" + strings.Repeat(" ", maxOrdinaryRequestBodyBytes) + "}"
	served := func() int {
		status, _ := readAnswer(t, sendRestore(t, address, cookies[0], declaredLength(len(full)), full), 5*time.Second)
		return status
	}
	waitForRestoreStatus(t, http.StatusForbidden, served)

	for name, end := range map[string]func(t *testing.T){
		"served": func(t *testing.T) { _ = served() },
		"served, compressed": func(t *testing.T) {
			_, _ = readAnswer(t, sendRestore(t, address, cookies[0], gzipFraming(t, full), gzipString(t, full)), 5*time.Second)
		},
		"client gone": func(t *testing.T) {
			before := slotsTaken.Load()
			conn := sendRestore(t, address, cookies[0], declaredLength(largeRestoreBytes), "{")
			// Closed any earlier, the upload could take its slot in the middle
			// of the next case.
			for deadline := time.Now().Add(5 * time.Second); slotsTaken.Load() == before; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the upload took no slot")
				}
			}
			_ = conn.Close()
		},
		"timed out": func(t *testing.T) {
			if status, closed := readAnswer(t, sendRestore(t, address, cookies[0], declaredLength(largeRestoreBytes), "{"), 5*time.Second); status != http.StatusRequestTimeout || !closed {
				t.Fatalf("status %d, closed %t, want a 408 and the connection closed", status, closed)
			}
		},
		"broken chunk": func(t *testing.T) {
			_, _ = readAnswer(t, sendRestore(t, address, cookies[0], "Transfer-Encoding: chunked", "2\r\n{}xx"), 5*time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			end(t)
			waitForRestoreStatus(t, http.StatusForbidden, served)
		})
	}
}

// The server's error hook gives the slot back itself. Over the wire that does not
// show: fasthttp reuses the head, and any next request on it frees the slot.
func TestARefusedUploadGivesItsSlotBackAtOnce(t *testing.T) {
	app, cookies := newRestoreUploadTestApp(t, 1)
	server := app.Server()
	head := func() *fasthttp.RequestCtx {
		ctx := &fasthttp.RequestCtx{}
		ctx.Init(&fasthttp.Request{}, nil, nil)
		header := &ctx.Request.Header
		header.SetMethod(http.MethodPost)
		header.SetRequestURI(importJSONPath)
		header.Set("Cookie", cookies[0])
		header.SetContentLength(largeRestoreBytes)
		return ctx
	}
	limit := func(ctx *fasthttp.RequestCtx) int {
		return server.HeaderReceived(&ctx.Request.Header).MaxRequestBodySize
	}
	broken, next := head(), head()
	if got := limit(broken); got != largeRestoreBytes {
		t.Fatalf("the first restore may send %d bytes, want %d", got, largeRestoreBytes)
	}
	if got := limit(next); got != maxOrdinaryRequestBodyBytes {
		t.Fatalf("a second restore may send %d bytes, want %d", got, maxOrdinaryRequestBodyBytes)
	}
	server.ErrorHandler(broken, io.ErrUnexpectedEOF)
	if got := limit(next); got != largeRestoreBytes {
		t.Fatalf("after the first one broke off the next may send %d bytes, want %d", got, largeRestoreBytes)
	}
}

// A connection kept open after a large restore does not keep the restore's body:
// fasthttp would hold the buffer for the connection's next request. Nor does its
// slot stay taken, whether the app answered or fiber did before any middleware,
// as it does a request that names more than 16 trailers.
func TestAKeptConnectionDoesNotHoldItsLargeRestore(t *testing.T) {
	const connections = 8
	app, cookies := newRestoreUploadTestApp(t, 1)
	address := listenRawTestApp(t, app)
	body := strings.Repeat(" ", largeRestoreBytes)
	trailers := make([]string, 17)
	for i := range trailers {
		trailers[i] = fmt.Sprintf("X-T%d", i)
	}

	for name, tc := range map[string]struct {
		header string
		want   int
	}{
		"answered by the app":    {"", http.StatusForbidden},
		"refused before the app": {"Trailer: " + strings.Join(trailers, ", ") + "\r\n", http.StatusRequestHeaderFieldsTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			for i := range connections {
				conn, err := net.Dial("tcp", address)
				if err != nil {
					t.Fatalf("dial: %v", err)
				}
				defer func() { _ = conn.Close() }()
				if _, err := io.WriteString(conn, "POST "+importJSONPath+" HTTP/1.1\r\nHost: app\r\nAccept: application/json\r\nContent-Type: application/json\r\n"+
					"Cookie: "+cookies[0]+"\r\n"+tc.header+declaredLength(len(body))+"\r\n\r\n"+body); err != nil {
					t.Fatalf("write %d: %v", i, err)
				}
				if status := keptAnswer(t, conn); status != tc.want {
					t.Fatalf("restore %d: status %d, want %d", i, status, tc.want)
				}
			}
			runtime.GC()
			runtime.ReadMemStats(&after)
			if held := int64(after.HeapAlloc) - int64(before.HeapAlloc); held > 3*largeRestoreBytes {
				t.Fatalf("%d idle connections hold %d MiB", connections, held>>20)
			}
			runtime.KeepAlive(body)
		})
	}
}

func gzipString(t *testing.T, body string) string {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(writer, body); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	return compressed.String()
}

func gzipFraming(t *testing.T, body string) string {
	t.Helper()
	return declaredLength(len(gzipString(t, body))) + "\r\nContent-Encoding: gzip"
}
