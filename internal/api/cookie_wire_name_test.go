package api

import (
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// sealedCookieSpecsByName is every declared sealed-cookie spec, keyed by its
// base name. TestEverySealedCookieSpecWritesClearsAndReadsUnderItsWireName
// holds its key set equal to the roster the expiry sweep derives from the
// source, so a spec added later fails here until it is listed.
var sealedCookieSpecsByName = map[string]sealedCookieSpec{
	authCookieName:                   authCookieSpec,
	flashCookieName:                  flashCookieSpec,
	exemptFlashCookieName:            exemptFlashCookieSpec,
	recoveryCodeCookieName:           recoveryCodeCookieSpec,
	calendarFeedRevealCookieName:     calendarFeedRevealCookieSpec,
	registerPickupCookieName:         registerPickupCookieSpec,
	resetPasswordCookieName:          resetPasswordCookieSpec,
	oidcStateCookieName:              oidcStateCookieSpec,
	oidcStepupCookieName:             oidcStepupCookieSpec,
	oidcStepupContinuationCookieName: oidcStepupContinuationCookieSpec,
	oidcLogoutBridgeCookieName:       oidcLogoutBridgeCookieSpec,
	oidcBinderCookieName:             oidcBinderCookieSpec,
	oidcLinkPendingCookieName:        oidcLinkPendingCookieSpec,
	totpPendingCookieName:            totpPendingCookieSpec,
	totpSetupCookieName:              totpSetupCookieSpec,
}

// secureWireName is a sealed cookie's (or the CSRF cookie's) name on a
// COOKIE_SECURE deployment, for tests that drive a secure handler by base name.
func secureWireName(t *testing.T, name string) string {
	t.Helper()

	if name == csrfCookieName {
		return CSRFCookieWireName(true)
	}
	spec, ok := sealedCookieSpecsByName[name]
	if !ok {
		t.Fatalf("secureWireName: %q is no declared sealed cookie", name)
	}
	return cookieWireName(spec.name, spec.path, true)
}

// wireNameFor is a sealed cookie's (or the CSRF cookie's) name on a deployment
// whose COOKIE_SECURE is cookieSecure, for helpers shared by secure and plain
// test apps: exactly one name per deployment, the one that deployment reads.
func wireNameFor(t *testing.T, name string, cookieSecure bool) string {
	t.Helper()

	secure := secureWireName(t, name)
	if cookieSecure {
		return secure
	}
	return name
}

func TestCookieWireNameFollowsPathAndCookieSecure(t *testing.T) {
	cases := []struct {
		name, path string
		secure     bool
		want       string
	}{
		{"ovumcy_auth", "/", true, "__Host-ovumcy_auth"},
		{"ovumcy_oidc_auth", "/auth/oidc/callback", true, "__Secure-ovumcy_oidc_auth"},
		{"ovumcy_auth", "/", false, "ovumcy_auth"},
		{"ovumcy_oidc_auth", "/auth/oidc/callback", false, "ovumcy_oidc_auth"},
		// An empty path is not "/": the browser would default it to the
		// request's directory, which a `__Host-` cookie may not carry.
		{"ovumcy_x", "", true, "__Secure-ovumcy_x"},
	}
	for _, testCase := range cases {
		if got := cookieWireName(testCase.name, testCase.path, testCase.secure); got != testCase.want {
			t.Errorf("cookieWireName(%q, %q, %t) = %q, want %q", testCase.name, testCase.path, testCase.secure, got, testCase.want)
		}
	}
	if got := CSRFCookieWireName(true); got != "__Host-ovumcy_csrf" {
		t.Errorf("CSRFCookieWireName(true) = %q, want __Host-ovumcy_csrf", got)
	}
	if got := CSRFCookieWireName(false); got != "ovumcy_csrf" {
		t.Errorf("CSRFCookieWireName(false) = %q, want ovumcy_csrf", got)
	}
}

func TestEverySealedCookieSpecWritesClearsAndReadsUnderItsWireName(t *testing.T) {
	roster := sealedCookieRosterFrom(t, parseSealedCookiePackageFiles(t))
	listed := make([]string, 0, len(sealedCookieSpecsByName))
	for name, spec := range sealedCookieSpecsByName {
		if spec.name != name {
			t.Fatalf("sealedCookieSpecsByName[%q] holds the spec of %q", name, spec.name)
		}
		listed = append(listed, name)
	}
	sort.Strings(roster)
	sort.Strings(listed)
	if len(roster) != len(listed) {
		t.Fatalf("declared sealed cookies %v, listed here %v — list every spec in sealedCookieSpecsByName", roster, listed)
	}
	for i := range roster {
		if roster[i] != listed[i] {
			t.Fatalf("declared sealed cookies %v, listed here %v — list every spec in sealedCookieSpecsByName", roster, listed)
		}
	}

	for _, name := range listed {
		spec := sealedCookieSpecsByName[name]
		t.Run(name, func(t *testing.T) {
			secure := newSealedExpirySweepHandler()
			wire := secure.cookieName(spec)
			if wire == spec.name {
				t.Fatalf("under COOKIE_SECURE %s kept its unprefixed name", spec.name)
			}

			written := runSealedCookieProbeRequest(t, nil, func(c fiber.Ctx) error {
				return secure.writeSealedCookie(c, spec, []byte("wire-name-probe"), time.Time{})
			})
			defer func() { _ = written.Body.Close() }()
			if responseCookie(written.Cookies(), spec.name) != nil {
				t.Fatalf("the write also set the unprefixed %s", spec.name)
			}
			cookie := responseCookie(written.Cookies(), wire)
			if cookie == nil || cookie.Value == "" {
				t.Fatalf("the write set no %s; Set-Cookie: %q", wire, written.Header.Values("Set-Cookie"))
			}
			if !cookie.Secure || cookie.Path != spec.path || cookie.Domain != "" || !cookie.HttpOnly {
				t.Fatalf("%s needs Secure, Path=%s, no Domain and HttpOnly for its prefix; got Secure=%t Path=%q Domain=%q HttpOnly=%t",
					wire, spec.path, cookie.Secure, cookie.Path, cookie.Domain, cookie.HttpOnly)
			}
			if opened, err := secure.openCookieValue(spec.name, cookie.Value); err != nil || string(opened) != "wire-name-probe" {
				t.Fatalf("the value does not open under the base name %s (AAD): %q, %v", spec.name, opened, err)
			}

			read := func(cookieName string) string {
				got := ""
				response := runSealedCookieProbeRequest(t, map[string]string{cookieName: cookie.Value}, func(c fiber.Ctx) error {
					got = secure.requestSealedCookie(c, spec)
					return nil
				})
				_ = response.Body.Close()
				return got
			}
			if got := read(wire); got != cookie.Value {
				t.Fatalf("the reader did not see the value under %s", wire)
			}
			if got := read(spec.name); got != "" {
				t.Fatalf("the reader honoured the unprefixed %s, which a sibling subdomain can plant", spec.name)
			}

			cleared := runSealedCookieProbeRequest(t, nil, func(c fiber.Ctx) error {
				secure.clearSealedCookie(c, spec)
				return nil
			})
			defer func() { _ = cleared.Body.Close() }()
			expired := responseCookie(cleared.Cookies(), wire)
			if expired == nil || expired.Value != "" || !expired.Expires.Before(time.Now()) || expired.Path != spec.path {
				t.Fatalf("the clear did not expire %s at Path=%s; Set-Cookie: %q", wire, spec.path, cleared.Header.Values("Set-Cookie"))
			}
			// A prefixed cookie without Secure is rejected by the browser, so
			// a clear that drops it leaves the live value in place.
			if !expired.Secure || expired.Domain != "" {
				t.Fatalf("the clear of %s needs Secure and no Domain for its prefix; got Secure=%t Domain=%q", wire, expired.Secure, expired.Domain)
			}

			plain := newSealedExpirySweepHandler()
			plain.cookieSecure = false
			if got := plain.cookieName(spec); got != spec.name {
				t.Fatalf("with COOKIE_SECURE off %s became %q", spec.name, got)
			}
		})
	}
}

// Every other sealed cookie's unprefixed copy is retired too, at its own path
// and SameSite, so a pre-WEB-573 TOTP-setup, reset or flash cookie stops riding
// along; the auth spec is retired by name with the CSRF cookie.
func TestRetiredSealedCookieSpecsCoverEveryOtherSealedCookie(t *testing.T) {
	retired := make(map[string]sealedCookieSpec, len(retiredSealedCookieSpecs))
	for _, spec := range retiredSealedCookieSpecs {
		retired[spec.name] = spec
	}
	for name := range sealedCookieSpecsByName {
		if _, listed := retired[name]; listed == (name == authCookieName) {
			t.Fatalf("retiredSealedCookieSpecs and the sealed roster disagree on %q", name)
		}
	}
	if len(retired) != len(sealedCookieSpecsByName)-1 {
		t.Fatalf("retiredSealedCookieSpecs holds %d specs, want every sealed cookie but auth (%d)", len(retired), len(sealedCookieSpecsByName)-1)
	}

	stale := make(map[string]string, len(retired))
	for name := range retired {
		stale[name] = "stale"
	}
	run := func(handler *Handler) *http.Response {
		return runSealedCookieProbeRequest(t, stale, func(c fiber.Ctx) error {
			handler.expireRetiredCookies(c)
			return nil
		})
	}

	response := run(newSealedExpirySweepHandler())
	defer func() { _ = response.Body.Close() }()
	for name := range retired {
		spec := sealedCookieSpecsByName[name]
		cookie := responseCookie(response.Cookies(), name)
		if cookie == nil || cookie.Value != "" || !cookie.Expires.Before(time.Now()) || cookie.Path != spec.path || !cookie.Secure || cookie.Domain != "" ||
			!strings.Contains(strings.ToLower(cookie.Raw), "samesite="+strings.ToLower(spec.sameSiteOrLax())) {
			t.Fatalf("a secure deployment did not expire the pre-prefix %s at Path=%s SameSite=%s; Set-Cookie: %q", name, spec.path, spec.sameSiteOrLax(), response.Header.Values("Set-Cookie"))
		}
	}

	plain := newSealedExpirySweepHandler()
	plain.cookieSecure = false
	kept := run(plain)
	defer func() { _ = kept.Body.Close() }()
	if values := kept.Header.Values("Set-Cookie"); len(values) != 0 {
		t.Fatalf("with COOKIE_SECURE off the unprefixed names are the live ones, yet got Set-Cookie %q", values)
	}
}

func TestRetiredCookieNamesAreExactlyThePrePrefixAuthAndCSRF(t *testing.T) {
	if retiredCookieNames != [...]string{"ovumcy_auth", "ovumcy_csrf"} {
		t.Fatalf("retiredCookieNames = %v: the by-name retraction is declared for the pre-prefix auth and CSRF names only", retiredCookieNames)
	}

	expire := func(handler *Handler, cookies map[string]string) *http.Response {
		return runSealedCookieProbeRequest(t, cookies, func(c fiber.Ctx) error {
			handler.expireRetiredCookies(c)
			return nil
		})
	}
	stale := map[string]string{"ovumcy_auth": "stale", "ovumcy_csrf": "stale"}

	secure := newSealedExpirySweepHandler()
	response := expire(secure, stale)
	defer func() { _ = response.Body.Close() }()
	for _, name := range retiredCookieNames {
		cookie := responseCookie(response.Cookies(), name)
		if cookie == nil || cookie.Value != "" || !cookie.Expires.Before(time.Now()) || cookie.Path != "/" || !cookie.Secure || cookie.Domain != "" {
			t.Fatalf("a secure deployment did not expire the pre-prefix %s at Path=/; Set-Cookie: %q", name, response.Header.Values("Set-Cookie"))
		}
	}

	absent := expire(secure, nil)
	defer func() { _ = absent.Body.Close() }()
	if values := absent.Header.Values("Set-Cookie"); len(values) != 0 {
		t.Fatalf("a request carrying no pre-prefix cookie got Set-Cookie %q", values)
	}

	plain := newSealedExpirySweepHandler()
	plain.cookieSecure = false
	kept := expire(plain, stale)
	defer func() { _ = kept.Body.Close() }()
	if values := kept.Header.Values("Set-Cookie"); len(values) != 0 {
		t.Fatalf("with COOKIE_SECURE off the unprefixed names are the live ones, yet got Set-Cookie %q", values)
	}
}
