package main

import (
	"bufio"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// framingAnswers sends raw bytes on one connection and returns the status of
// every response read before the server closes it or falls silent, and whether
// it closed it.
func framingAnswers(t *testing.T, address, raw string) (statuses []int, closed bool) {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte(raw)); err != nil {
		t.Fatalf("write: %v", err)
	}
	reader := bufio.NewReader(conn)
	for {
		if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatalf("set deadline: %v", err)
		}
		response, err := http.ReadResponse(reader, nil)
		if err != nil {
			timeout, ok := err.(net.Error)
			return statuses, !ok || !timeout.Timeout()
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		statuses = append(statuses, response.StatusCode)
	}
}

// ASVS V4.2.1: the server decides where a request ends in one way only, so a
// front proxy that read the same bytes differently cannot be made to slip a
// second request past it. Ambiguous framing is refused and the connection
// closed; where Transfer-Encoding and Content-Length meet, Content-Length is
// ignored and the connection is not reused.
func TestASVS_V4_2_1_AmbiguousFramingNeverYieldsASecondRequest(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	reached := make(chan string, 16)
	// The served configuration with a route that records what reached it; the
	// framing is settled before any middleware runs.
	handler := newRateLimitTestHandler(t)
	app := fiber.New(fiberConfigForRuntime(runtimeConfig{Location: time.UTC, DefaultLanguage: "en"}, handler))
	installPerRouteBodyLimits(app, handler)
	app.All("/framing/:name", func(c fiber.Ctx) error {
		reached <- c.Params("name") + ":" + string(c.Body())
		return c.SendStatus(http.StatusOK)
	})
	address := listenRawTestApp(t, app)

	const smuggled = "GET /framing/smuggled HTTP/1.1\r\nHost: app\r\n\r\n"
	head := func(lines ...string) string {
		return "POST /framing/outer HTTP/1.1\r\nHost: app\r\n" + strings.Join(lines, "\r\n") + "\r\n\r\n"
	}
	for _, tc := range []struct {
		name, raw string
		// outer is the body the first request is served with; "" means it is
		// refused before any handler.
		outer string
	}{
		{"CL and TE, chunked wins", head("Content-Length: 5", "Transfer-Encoding: chunked") + "3\r\nabc\r\n0\r\n\r\n" + smuggled, "abc"},
		{"TE and CL, chunked wins", head("Transfer-Encoding: chunked", "Content-Length: 5") + "3\r\nabc\r\n0\r\n\r\n" + smuggled, "abc"},
		{"two different lengths", head("Content-Length: 3", "Content-Length: 50") + "abc" + smuggled, ""},
		{"two equal lengths", head("Content-Length: 3", "Content-Length: 3") + "abc" + smuggled, ""},
		{"a length list", head("Content-Length: 3, 3") + "abc" + smuggled, ""},
		{"a signed length", head("Content-Length: +3") + "abc" + smuggled, ""},
		{"a negative length", head("Content-Length: -3") + "abc" + smuggled, ""},
		{"a length past 64 bits", head("Content-Length: 18446744073709551619") + "abc" + smuggled, ""},
		{"an unknown coding", head("Transfer-Encoding: xchunked", "Content-Length: 3") + "abc" + smuggled, ""},
		{"chunked listed after another coding", head("Transfer-Encoding: gzip, chunked") + "0\r\n\r\n" + smuggled, ""},
		{"two Transfer-Encoding fields", head("Transfer-Encoding: chunked", "Transfer-Encoding: identity") + "0\r\n\r\n" + smuggled, ""},
		{"a space before the colon", head("Transfer-Encoding : chunked", "Content-Length: 3") + "abc" + smuggled, ""},
		{"a broken chunk size", head("Transfer-Encoding: chunked") + "zz\r\nabc\r\n0\r\n\r\n" + smuggled, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statuses, closed := framingAnswers(t, address, tc.raw)
			if !closed {
				t.Errorf("the connection stayed open after ambiguous framing")
			}
			if len(statuses) > 1 {
				t.Errorf("one request got %d answers: %v", len(statuses), statuses)
			}
			if tc.outer == "" && len(statuses) == 1 && statuses[0] < http.StatusBadRequest {
				t.Errorf("answered %d, want a refusal", statuses[0])
			}
			var got []string
			for len(reached) > 0 {
				got = append(got, <-reached)
			}
			want := ""
			if tc.outer != "" {
				want = "outer:" + tc.outer
			}
			if strings.Join(got, " ") != want {
				t.Errorf("handlers were reached with %q, want %q", got, want)
			}
		})
	}

	t.Run("two well-framed requests are both served", func(t *testing.T) {
		statuses, _ := framingAnswers(t, address, head("Content-Length: 3")+"abc"+smuggled)
		if len(statuses) != 2 || len(reached) != 2 {
			t.Fatalf("pipelined requests got %v, %d handler calls: the probe cannot see a smuggled request", statuses, len(reached))
		}
	})
}
