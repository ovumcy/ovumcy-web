package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"
)

// REQUEST_HEADERS_MAX_BYTES defaults to 16 KB, takes 4 to 64 KB, and refuses the
// boot on anything else instead of falling back.
func TestLoadRuntimeConfigReadsTheRequestHeaderLimit(t *testing.T) {
	read := func(t *testing.T, value string) (runtimeConfig, error) {
		t.Helper()
		minimalRuntimeEnv(t)
		t.Setenv("REQUEST_HEADERS_MAX_BYTES", value)
		return loadRuntimeConfig(time.UTC)
	}
	for value, want := range map[string]int{
		"":        16384,
		"4096":    4096,
		" 32768 ": 32768,
		"65536":   65536,
	} {
		t.Run("accepts "+value, func(t *testing.T) {
			config, err := read(t, value)
			if err != nil {
				t.Fatalf("load runtime config: %v", err)
			}
			if config.RequestHeadersMaxBytes != want {
				t.Fatalf("RequestHeadersMaxBytes = %d, want %d", config.RequestHeadersMaxBytes, want)
			}
		})
	}
	for _, value := range []string{"0", "-1", "4095", "65537", "16k", "16KB", "unlimited"} {
		t.Run("refuses "+value, func(t *testing.T) {
			_, err := read(t, value)
			if err == nil {
				t.Fatalf("REQUEST_HEADERS_MAX_BYTES=%q booted", value)
			}
			if !strings.Contains(err.Error(), "REQUEST_HEADERS_MAX_BYTES") || !strings.Contains(err.Error(), value) {
				t.Fatalf("the refusal does not name the key and value: %v", err)
			}
		})
	}
}

// The setting has to reach the listener through newFiberApp, the constructor
// main() uses: raised it serves a head the default refuses, lowered it refuses
// one the default serves.
func TestRequestHeaderLimitMovesTheServedHead(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	log.SetOutput(io.Discard)

	for _, tc := range []struct {
		name            string
		limit           int
		served, refused int
	}{
		{name: "raised", limit: 32768, served: 20000, refused: 32768},
		{name: "lowered", limit: 4096, served: 2000, refused: 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newFiberApp(runtimeConfig{
				Location:               time.UTC,
				DefaultLanguage:        "en",
				RateLimits:             uniformRateLimits(t, 1000, time.Minute),
				RequestHeadersMaxBytes: tc.limit,
			}, newRateLimitTestHandler(t))
			address := listenRawTestApp(t, app)

			if status, _, _ := requestWithCookieOfSize(t, address, tc.served); status != http.StatusOK {
				t.Fatalf("a %d-byte cookie under a limit of %d: status %d, want 200", tc.served, tc.limit, status)
			}
			status, body, _ := requestWithCookieOfSize(t, address, tc.refused)
			if status != http.StatusRequestHeaderFieldsTooLarge || !strings.Contains(body, "request_headers_too_large") {
				t.Fatalf("a %d-byte cookie under a limit of %d: status %d, body %q, want the mapped 431", tc.refused, tc.limit, status, body)
			}
		})
	}
}

// A limit above the default is named on every start; the default and a lower
// one are silent.
func TestStartupNamesARaisedRequestHeaderLimit(t *testing.T) {
	for limit, want := range map[int]bool{4096: false, 16384: false, 16385: true, 65536: true} {
		var logged bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&logged)
		logStartup(runtimeConfig{Location: time.UTC, Port: "8080", RequestHeadersMaxBytes: limit})
		log.SetOutput(previous)
		if got := strings.Contains(logged.String(), "NOTE: REQUEST_HEADERS_MAX_BYTES="); got != want {
			t.Errorf("limit %d: note printed = %t, want %t", limit, got, want)
		}
	}
}
