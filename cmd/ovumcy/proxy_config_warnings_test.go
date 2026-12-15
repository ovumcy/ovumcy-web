package main

import (
	"bytes"
	"log"
	"net"
	"strings"
	"testing"
	"time"
)

func TestProxyConfigWarnings(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		proxy proxySettings
		want  []string
	}{
		{"shipped proxy example", proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"172.30.0.2"}}, nil},
		{"forwarded-for, any case", proxySettings{Enabled: true, Header: "x-forwarded-for", TrustedProxies: []string{"10.0.0.0/8"}}, nil},
		{"arbitrary header", proxySettings{Enabled: true, Header: "Anything-Goes", TrustedProxies: []string{"127.0.0.1"}}, []string{`PROXY_HEADER="Anything-Goes"`}},
		{"trust every IPv4 address", proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"0.0.0.0/0"}}, []string{"0.0.0.0/0"}},
		{"trust every IPv6 address", proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"127.0.0.1", "::/0"}}, []string{"::/0"}},
		{"trust every IPv4 address, v4-mapped", proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"::ffff:0:0/96"}}, []string{"::ffff:0:0/96"}},
		{"narrow range", proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"10.0.0.0/1"}}, nil},
		{"invalid entry while trust is off", proxySettings{Enabled: false, Header: "X-Forwarded-For", TrustedProxies: []string{"10.0.0.0/33"}}, []string{"10.0.0.0/33"}},
		{"default entries while trust is off", proxySettings{Enabled: false, Header: "X-Forwarded-For", TrustedProxies: []string{"127.0.0.1", "::1"}}, nil},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			got := proxyConfigWarnings(testCase.proxy)
			if len(got) != len(testCase.want) {
				t.Fatalf("warnings = %q, want %d naming %q", got, len(testCase.want), testCase.want)
			}
			for i, fragment := range testCase.want {
				if !strings.HasPrefix(got[i], "WARNING: ") || !strings.Contains(got[i], fragment) {
					t.Errorf("warning %d = %q, want a WARNING naming %q", i, got[i], fragment)
				}
			}
		})
	}
}

func TestLogStartupPrintsProxyConfigWarnings(t *testing.T) {
	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var output bytes.Buffer
	log.SetOutput(&output)

	logStartup(runtimeConfig{
		Location: time.UTC,
		Port:     "8080",
		Proxy:    proxySettings{Enabled: true, Header: "X-Real-IP", TrustedProxies: []string{"0.0.0.0/0"}},
	})

	if !strings.Contains(output.String(), "WARNING: TRUSTED_PROXIES includes 0.0.0.0/0") {
		t.Fatalf("startup log lacks the trust-everything warning: %q", output.String())
	}
}

// The v4-mapped /96 case above is a warning because the matcher really does
// trust every IPv4 peer through it.
func TestTrustedProxyMatcherTrustsEveryIPv4PeerThroughTheMappedRange(t *testing.T) {
	if !newTrustedProxyMatcher([]string{"::ffff:0:0/96"}).contains(net.ParseIP("8.8.8.8")) {
		t.Fatal("::ffff:0:0/96 no longer trusts 8.8.8.8 — the warning for it is now a false alarm")
	}
}
