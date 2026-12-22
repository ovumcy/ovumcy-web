package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
)

// stalledUpload is a request whose head is complete and whose body never is.
const stalledUpload = "POST /api/v1/sessions HTTP/1.1\r\nHost: app\r\nAccept: application/json\r\n" +
	"Content-Type: application/json\r\nContent-Length: 20\r\n\r\n{"

// readAnswer reads one response and reports whether the server closed the
// connection after it. Status 0 means it closed without answering.
func readAnswer(t *testing.T, conn net.Conn, patience time.Duration) (status int, closed bool) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			t.Fatalf("no answer within %s", patience)
		}
		return 0, true
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	_, err = reader.ReadByte()
	timeout, ok := err.(net.Error)
	return response.StatusCode, err != nil && (!ok || !timeout.Timeout())
}

// ASVS V15.2.2: fasthttp allocates a request's declared body before any limiter
// runs, so the number of connections is what bounds the memory a client that
// never signs in can take. Past the cap a connection is refused, the open ones
// are still served, and a freed place is usable again.
func TestASVS_V15_2_2_OpenConnectionsAreCapped(t *testing.T) {
	const limit = 4
	var logged bytes.Buffer
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(&logged)

	app := newFiberApp(runtimeConfig{
		Location:           time.UTC,
		DefaultLanguage:    "en",
		RateLimits:         uniformRateLimits(t, 1000, time.Minute),
		MaxOpenConnections: limit,
	}, newRateLimitTestHandler(t))
	address := listenRawTestApp(t, app)
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	held := make([]net.Conn, limit)
	for i := range held {
		held[i] = dial()
		if _, err := io.WriteString(held[i], stalledUpload); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	for range 2 {
		if status, closed := readAnswer(t, dial(), 5*time.Second); status != http.StatusServiceUnavailable || !closed {
			t.Fatalf("a connection past the cap: status %d, closed %t, want 503 and closed", status, closed)
		}
	}

	if _, err := io.WriteString(held[0], strings.Repeat(" ", 18)+"}"); err != nil {
		t.Fatalf("finish a held upload: %v", err)
	}
	if status, _ := readAnswer(t, held[0], time.Second); status != http.StatusForbidden {
		t.Fatalf("a connection opened before the cap was reached got %d, want the 403 of the app's own CSRF check", status)
	}

	_ = held[1].Close()
	served := 0
	for deadline := time.Now().Add(5 * time.Second); served != http.StatusOK && time.Now().Before(deadline); {
		conn := dial()
		_, _ = io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: app\r\nConnection: close\r\n\r\n")
		served, _ = readAnswer(t, conn, 5*time.Second)
	}
	if served != http.StatusOK {
		t.Fatalf("after a place was freed a new connection got %d, want 200", served)
	}

	log.SetOutput(originalWriter)
	if lines := strings.Count(logged.String(), "MAX_OPEN_CONNECTIONS limit"); lines != 1 {
		t.Fatalf("the refusals wrote %d log lines, want one a minute:\n%s", lines, logged.String())
	}
}

// MAX_OPEN_CONNECTIONS defaults to 1000, takes 100 to 100000, and refuses the
// boot on anything else instead of falling back.
func TestASVS_V15_2_2_LoadRuntimeConfigReadsTheConnectionCap(t *testing.T) {
	for value, want := range map[string]int{"": 1000, "100": 100, " 5000 ": 5000, "100000": 100000} {
		t.Run("accepts "+value, func(t *testing.T) {
			minimalRuntimeEnv(t)
			t.Setenv("MAX_OPEN_CONNECTIONS", value)
			config, err := loadRuntimeConfig(time.UTC)
			if err != nil {
				t.Fatalf("load runtime config: %v", err)
			}
			if got := fiberConfigForRuntime(config, nil).Concurrency; got != want {
				t.Fatalf("the server runs with a cap of %d, want %d", got, want)
			}
		})
	}
	for _, value := range []string{"0", "-1", "99", "100001", "1k", "unlimited"} {
		t.Run("refuses "+value, func(t *testing.T) {
			minimalRuntimeEnv(t)
			t.Setenv("MAX_OPEN_CONNECTIONS", value)
			_, err := loadRuntimeConfig(time.UTC)
			if err == nil || !strings.Contains(err.Error(), "MAX_OPEN_CONNECTIONS") || !strings.Contains(err.Error(), value) {
				t.Fatalf("MAX_OPEN_CONNECTIONS=%q: error %v, want a refusal naming the key and value", value, err)
			}
		})
	}
	if got := fiberConfigForRuntime(runtimeConfig{}, nil).Concurrency; got != maxOpenConnectionsDefault {
		t.Fatalf("a configuration without a cap runs with %d, want %d", got, maxOpenConnectionsDefault)
	}
}

// A cap above the default is named on every start; the default and a lower one
// are silent.
func TestStartupNamesARaisedConnectionCap(t *testing.T) {
	for limit, want := range map[int]bool{100: false, 1000: false, 1001: true} {
		var logged bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&logged)
		logStartup(runtimeConfig{Location: time.UTC, Port: "8080", MaxOpenConnections: limit})
		log.SetOutput(previous)
		if got := strings.Contains(logged.String(), "NOTE: MAX_OPEN_CONNECTIONS="); got != want {
			t.Errorf("cap %d: note printed = %t, want %t", limit, got, want)
		}
	}
}

// ASVS V15.2.2: a client that stops sending does not keep its connection, so a
// capped place comes back by itself.
func TestASVS_V15_2_2_AStalledUploadIsCutOff(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		RateLimits:      uniformRateLimits(t, 1000, time.Minute),
	}, newRateLimitTestHandler(t))
	server := app.Server()
	if server.ReadTimeout != 30*time.Second || server.IdleTimeout != 120*time.Second {
		t.Fatalf("read timeout %s, idle timeout %s, want 30s and 2m", server.ReadTimeout, server.IdleTimeout)
	}
	const shortened = time.Second
	server.ReadTimeout, server.IdleTimeout = shortened, shortened
	address := listenRawTestApp(t, app)

	for name, raw := range map[string]string{
		"a body that never ends": stalledUpload,
		"a head that never ends": "GET /login HTTP/1.1\r\nHost: app\r\nX-Slow: ",
		"nothing at all":         "",
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.Dial("tcp", address)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer func() { _ = conn.Close() }()
			if _, err := io.WriteString(conn, raw); err != nil {
				t.Fatalf("write: %v", err)
			}
			if status, closed := readAnswer(t, conn, 5*shortened); !closed || (status != 0 && status != http.StatusRequestTimeout) {
				t.Fatalf("status %d, closed %t, want the connection closed, with at most a 408", status, closed)
			}
		})
	}
}

// A body that keeps arriving, one byte at a time, gets the same 30 seconds as
// one that stops: the deadline is for the whole request, not for each read.
func TestASVS_V15_2_2_ATrickledUploadIsCutOff(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		RateLimits:      uniformRateLimits(t, 1000, time.Minute),
	}, newRateLimitTestHandler(t))
	app.Server().ReadTimeout = time.Second
	conn, err := net.Dial("tcp", listenRawTestApp(t, app))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	head := strings.Replace(stalledUpload, "Content-Length: 20", "Content-Length: 1000", 1)
	if _, err := io.WriteString(conn, head); err != nil {
		t.Fatalf("write: %v", err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				if _, err := io.WriteString(conn, " "); err != nil {
					return
				}
			}
		}
	}()
	if status, closed := readAnswer(t, conn, 5*time.Second); !closed || (status != 0 && status != http.StatusRequestTimeout) {
		t.Fatalf("status %d, closed %t, want the connection closed, with at most a 408", status, closed)
	}
}

// A served connection that then stays silent is closed by the idle limit. The
// read limit is left at 30 seconds, so it cannot be what closes it.
func TestASVS_V15_2_2_AnIdleConnectionIsClosed(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		RateLimits:      uniformRateLimits(t, 1000, time.Minute),
	}, newRateLimitTestHandler(t))
	app.Server().IdleTimeout = time.Second
	conn, err := net.Dial("tcp", listenRawTestApp(t, app))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: app\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if status, closed := readAnswer(t, conn, 5*time.Second); status != http.StatusOK || !closed {
		t.Fatalf("status %d, closed %t, want a 200 and then the connection closed", status, closed)
	}
}

type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (locked *lockedBuffer) Write(data []byte) (int, error) {
	locked.mu.Lock()
	defer locked.mu.Unlock()
	return locked.buffer.Write(data)
}

func (locked *lockedBuffer) String() string {
	locked.mu.Lock()
	defer locked.mu.Unlock()
	return locked.buffer.String()
}

// Refusals inside the interval after a line are reported when it ends, without
// waiting for another connection to come or go.
func TestRefusedConnectionsAreReportedWhenTheIntervalEnds(t *testing.T) {
	var logged lockedBuffer
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(&logged)

	app := fiber.New(fiber.Config{Concurrency: 1})
	logRefusedConnections(app, time.Second)
	address := listenRawTestApp(t, app)
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	if _, err := io.WriteString(dial(), "GET / HTTP/1.1\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	for range 3 {
		if status, _ := readAnswer(t, dial(), 5*time.Second); status != http.StatusServiceUnavailable {
			t.Fatalf("a connection past the cap got %d, want 503", status)
		}
	}
	for _, want := range []string{"refused: 1 since", "refused: 2 since"} {
		for deadline := time.Now().Add(5 * time.Second); !strings.Contains(logged.String(), want); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no line with %q:\n%s", want, logged.String())
			}
		}
	}
}

// ASVS V15.2.2 asks for a documented strategy: the figures the validation
// reference gives for the server's own limits are the ones it runs with.
func TestASVS_V15_2_2_ValidationReferenceStatesTheServerLimits(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "validation-reference.md"))
	if err != nil {
		t.Fatalf("read the validation reference: %v", err)
	}
	document := strings.Join(strings.Fields(string(raw)), " ")
	config := fiberConfigForRuntime(runtimeConfig{}, nil)
	for _, want := range []string{
		fmt.Sprintf("| Request | Body of a restore, compressed and decompressed | %d MiB |", config.BodyLimit>>20),
		fmt.Sprintf("| Request | Body of any other request | %d KiB |", api.MaxOrdinaryRequestBodyBytes>>10),
		fmt.Sprintf("| Instance | Open connections | %d by default", config.Concurrency),
		fmt.Sprintf("has %.0f seconds to arrive", config.ReadTimeout.Seconds()),
		fmt.Sprintf("closed after %.0f seconds without a request", config.IdleTimeout.Seconds()),
		fmt.Sprintf("a budget of %.0f seconds", api.RequestBudget.Seconds()),
	} {
		if !strings.Contains(document, want) {
			t.Errorf("the validation reference does not state %q", want)
		}
	}
}

// ASVS V15.3.4: through the production middleware chain a client cannot buy a
// fresh sign-in budget with a forwarding header, whether the server trusts no
// proxy, trusts another one, or trusts the one that appended the real address;
// and an address a trusted proxy names does reach the limiter.
func TestASVS_V15_3_4_AForwardedAddressCountsOnlyFromATrustedProxy(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	const budget = 3
	spoofed := func(i int) string { return fmt.Sprintf("198.51.100.%d", i+1) }
	for _, tc := range []struct {
		name    string
		proxy   proxySettings
		headers func(i int) string
		refused bool
	}{
		{
			name: "no proxy trusted",
			headers: func(i int) string {
				return "X-Forwarded-For: " + spoofed(i) + "\r\nX-Real-IP: " + spoofed(i) + "\r\nForwarded: for=" + spoofed(i) + "\r\n"
			},
			refused: true,
		},
		{
			name:    "the peer is not the trusted proxy",
			proxy:   proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"172.30.0.2/32"}},
			headers: func(i int) string { return "X-Real-IP: " + spoofed(i) + "\r\n" },
			refused: true,
		},
		{
			name:    "a spoofed hop left of the one the proxy appended",
			proxy:   proxySettings{Enabled: true, Header: fiber.HeaderXForwardedFor, TrustedProxies: []string{"127.0.0.1/32"}},
			headers: func(i int) string { return "X-Forwarded-For: " + spoofed(i) + ", 203.0.113.7\r\n" },
			refused: true,
		},
		{
			name:    "another header than the configured one",
			proxy:   proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"127.0.0.1/32"}},
			headers: func(i int) string { return "X-Real-IP: 203.0.113.7\r\nX-Forwarded-For: " + spoofed(i) + "\r\n" },
			refused: true,
		},
		{
			name:    "clients the trusted proxy tells apart",
			proxy:   proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"127.0.0.1/32"}},
			headers: func(i int) string { return "X-Real-IP: " + spoofed(i) + "\r\n" },
			refused: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := uniformRateLimits(t, 1000, time.Minute)
			limits.LoginMax = budget
			address := listenRawTestApp(t, newFiberApp(runtimeConfig{
				Location:        time.UTC,
				DefaultLanguage: "en",
				RateLimits:      limits,
				Proxy:           tc.proxy,
			}, newRateLimitTestHandler(t)))
			for i := range budget + 1 {
				status, _, _ := sendRawRequest(t, address, "POST /api/v1/sessions HTTP/1.1\r\nHost: app\r\nAccept: application/json\r\n"+
					tc.headers(i)+"Content-Length: 0\r\nConnection: close\r\n\r\n")
				if want := tc.refused && i == budget; (status == http.StatusTooManyRequests) != want {
					t.Fatalf("attempt %d got %d, want a 429: %t", i+1, status, want)
				}
			}
		})
	}
}
