package main

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// ASVS V3.3.1, V3.3.3 and V12.2.1: a server whose operator set nothing sends
// its cookies over HTTPS only, under the __Host- prefix. Turning that off is an
// explicit choice, named at every start.
func TestASVS_V3_3_1_CookiesAreHTTPSOnlyUnlessTurnedOff(t *testing.T) {
	const (
		warning = "WARNING: COOKIE_SECURE=false"
		note    = "NOTE: COOKIE_SECURE is unset"
	)
	for _, testCase := range []struct {
		name, value string
		secure      bool
		hsts        bool
		logged      string
	}{
		{name: "unset", value: "", secure: true, logged: note},
		{name: "blank", value: "  ", secure: true, logged: note},
		{name: "on", value: "true", secure: true, hsts: true},
		{name: "off", value: "false", logged: warning},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			setValidBootEnv(t)
			t.Setenv("HSTS_ENABLED", "")
			t.Setenv("PUBLIC_BASE_URL", "")
			t.Setenv("COOKIE_SECURE", testCase.value)

			config, err := loadRuntimeConfig(time.UTC)
			if err != nil {
				t.Fatalf("load runtime config: %v", err)
			}
			if config.CookieSecure != testCase.secure {
				t.Fatalf("CookieSecure = %t, want %t", config.CookieSecure, testCase.secure)
			}
			// The year-long HTTPS pin is never switched on by a default.
			if config.HSTSEnabled != testCase.hsts {
				t.Fatalf("HSTSEnabled = %t, want %t", config.HSTSEnabled, testCase.hsts)
			}

			originalWriter := log.Writer()
			defer log.SetOutput(originalWriter)
			var output bytes.Buffer
			log.SetOutput(&output)
			logStartup(config)
			log.SetOutput(originalWriter)
			for _, line := range []string{warning, note} {
				if got, want := strings.Contains(output.String(), line), line == testCase.logged; got != want {
					t.Errorf("startup log holds %q = %t, want %t: %q", line, got, want, output.String())
				}
			}

			app, _ := newCookiePrefixTestApp(t, config.CookieSecure)
			page := cookiePrefixGet(t, app, "/login", "")
			name := "ovumcy_csrf"
			if testCase.secure {
				name = "__Host-ovumcy_csrf"
			}
			cookie := testResponseCookie(page.Cookies(), name)
			if cookie == nil || cookie.Secure != testCase.secure {
				t.Fatalf("GET /login: want %s with Secure=%t, got %q", name, testCase.secure, page.Header.Values("Set-Cookie"))
			}
			if page.StatusCode != http.StatusOK {
				t.Fatalf("GET /login = %d", page.StatusCode)
			}
		})
	}
}

// An upgraded plain-HTTP server that names its own http:// address is told
// which line to add, and that line is enough to start it.
func TestASVS_V12_2_1_PlainHTTPBaseURLNeedsTheExplicitOptOut(t *testing.T) {
	setValidBootEnv(t)
	t.Setenv("COOKIE_SECURE", "")
	t.Setenv("PUBLIC_BASE_URL", "http://ovumcy.example")
	if _, err := loadRuntimeConfig(time.UTC); err == nil || !strings.Contains(err.Error(), "PUBLIC_BASE_URL") || !strings.Contains(err.Error(), "COOKIE_SECURE=false") {
		t.Fatalf("the refusal must name the key and the way out, got: %v", err)
	}
	// An operator who wrote true mistyped the address: do not offer them false.
	t.Setenv("COOKIE_SECURE", "true")
	if _, err := loadRuntimeConfig(time.UTC); err == nil || !strings.Contains(err.Error(), "PUBLIC_BASE_URL") || strings.Contains(err.Error(), "COOKIE_SECURE=false") {
		t.Fatalf("a written true must be refused without offering the opt-out, got: %v", err)
	}
	t.Setenv("COOKIE_SECURE", "false")
	if _, err := loadRuntimeConfig(time.UTC); err != nil {
		t.Fatalf("the opt-out must start the server: %v", err)
	}
}

// The operator command reads the same default as the server: with COOKIE_SECURE
// unset an OIDC configuration the server accepts is not refused by the CLI.
func TestLinkOIDCIdentityReadsTheServerCookieSecureDefault(t *testing.T) {
	for value, accepted := range map[string]bool{"": true, "false": false} {
		setValidBootEnv(t)
		setValidOIDCTestEnv(t)
		t.Setenv("COOKIE_SECURE", value)

		called := false
		_, err := tryRunCLICommandWithHandlers([]string{"link-oidc-identity", "owner@example.com"}, cliCommandHandlers{
			runLinkOIDCIdentity: func(db.Config, security.OIDCConfig, []string) error { called = true; return nil },
		})
		if called != accepted || (err == nil) != accepted {
			t.Errorf("COOKIE_SECURE=%q: handler called = %t, err = %v, want accepted = %t", value, called, err, accepted)
		}
		if _, err := loadRuntimeConfig(time.UTC); (err == nil) != accepted {
			t.Errorf("COOKIE_SECURE=%q: server start err = %v, want accepted = %t", value, err, accepted)
		}
	}
}
