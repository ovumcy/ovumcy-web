package api

import (
	"bytes"
	"strings"
	"testing"
)

// Native fuzz targets for the request-facing parsers. The ordinary `go test`
// lane runs each over its seed corpus only; `go test -fuzz=<Name>` explores
// further on demand.

func FuzzSecureCookieOpen(f *testing.F) {
	codec, err := newSecureCookieCodec([]byte("fuzz-secret-key-0123456789abcdef0123456789"))
	if err != nil {
		f.Fatalf("codec: %v", err)
	}
	sealed, err := codec.seal("totp_pending", []byte(`{"uid":7}`))
	if err != nil {
		f.Fatalf("seal seed: %v", err)
	}
	for _, seed := range []struct {
		purpose   string
		plaintext []byte
		raw       string
	}{
		{"totp_pending", []byte(`{"uid":7}`), sealed},
		{"totp_pending", nil, sealed + "A"},
		{"recovery_code", []byte("x"), sealed},
		{" ", []byte("x"), "v2."},
		{"flash", []byte{}, "v1.AAAA"},
		{"flash", []byte("\x00\xff"), "v2.!!!!"},
		{"flash", []byte("y"), " v2." + strings.Repeat("A", 40) + " "},
	} {
		f.Add(seed.purpose, seed.plaintext, seed.raw)
	}
	f.Fuzz(func(t *testing.T, purpose string, plaintext []byte, raw string) {
		opened, err := codec.open(purpose, raw)
		if err == nil && (strings.TrimSpace(purpose) != "totp_pending" || !bytes.Equal(opened, []byte(`{"uid":7}`))) {
			// The only value this codec sealed outside the loop body is the
			// totp_pending seed; any other success is a forgery.
			t.Fatalf("open(%q, %q) accepted a value the codec never sealed: %q", purpose, raw, opened)
		}
		if strings.TrimSpace(purpose) == "" {
			return
		}
		value, err := codec.seal(purpose, plaintext)
		if err != nil {
			t.Fatalf("seal(%q): %v", purpose, err)
		}
		got, err := codec.open(purpose, value)
		if err != nil || !bytes.Equal(got, plaintext) {
			t.Fatalf("round trip under %q: got %q, %v; want %q", purpose, got, err, plaintext)
		}
		other := strings.TrimSpace(purpose) + "x"
		if _, err := codec.open(other, value); err == nil {
			t.Fatalf("a value sealed for %q opened under %q", purpose, other)
		}
	})
}

func FuzzParsePublicBaseURL(f *testing.F) {
	for _, seed := range []string{
		"", "   ", "https://ovumcy.example", "https://ovumcy.example/", "HTTP://LAN.Home:8080",
		"https://[2001:db8::1]:8443", "ovumcy.example", "//ovumcy.example", "ftp://ovumcy.example",
		"https://", "https://:8443", "https://ovumcy.example:", "https://user:pw@ovumcy.example",
		"https://ovumcy.example/app", "https://ovumcy.example?x=1", "https://ovumcy.example/?",
		"https://ovumcy.example#frag", "https://ovumcy.example\x7f", "https://ovumcy.example#",
		"https://ovumcy.example/%2F", "https://ovumcy.example.", "https://[fe80::1%25eth0]",
		"https://ovumcy.example:0", "https://ovumcy.example:99999",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got, err := ParsePublicBaseURL(raw)
		if err != nil || got == "" {
			return
		}
		if !strings.HasPrefix(got, "http://") && !strings.HasPrefix(got, "https://") {
			t.Fatalf("ParsePublicBaseURL(%q) = %q, not an http(s) origin", raw, got)
		}
		if strings.HasSuffix(got, "/") || strings.ContainsAny(got, "?#@") {
			t.Fatalf("ParsePublicBaseURL(%q) = %q carries more than an origin", raw, got)
		}
		if again, err := ParsePublicBaseURL(got); err != nil || again != got {
			t.Fatalf("ParsePublicBaseURL is not idempotent: %q -> %q -> %q, %v", raw, got, again, err)
		}
	})
}

func FuzzParseRequestTimezone(f *testing.F) {
	for _, seed := range []string{
		"", "UTC", "Europe/Berlin", " America/New_York ", "America%2FNew_York", "Local", "local",
		"../../etc/passwd", "Europe/../UTC", "%zz", "Etc/GMT+5", strings.Repeat("A", 200),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		location, canonical, ok := parseRequestTimezone(raw)
		if !ok {
			if location != nil || canonical != "" {
				t.Fatalf("parseRequestTimezone(%q) refused but returned %v %q", raw, location, canonical)
			}
			return
		}
		if location == nil || canonical == "" || strings.EqualFold(canonical, "Local") {
			t.Fatalf("parseRequestTimezone(%q) accepted %v %q", raw, location, canonical)
		}
		if _, again, ok := parseRequestTimezone(canonical); !ok || again != canonical {
			t.Fatalf("canonical %q from %q does not parse back to itself (%q, %v)", canonical, raw, again, ok)
		}
	})
}
