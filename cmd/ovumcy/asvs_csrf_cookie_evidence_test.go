package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/api"
)

// ASVS V3.3.2: the CSRF cookie, which the framework writes and not the
// application, is not sent with a write from another site.
func TestASVS_V3_3_2_TheCSRFCookieIsNotSentWithACrossSiteWrite(t *testing.T) {
	app := newCalendarFeedNoCookieTestApp(t)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/login", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	_ = response.Body.Close()
	cookie := testResponseCookie(response.Cookies(), api.CSRFCookieWireName(false))
	if cookie == nil || cookie.Value == "" {
		t.Fatalf("GET /login answered %d and set no CSRF cookie", response.StatusCode)
	}
	if cookie.SameSite != http.SameSiteLaxMode || !cookie.HttpOnly {
		t.Fatalf("CSRF cookie: SameSite %v, HttpOnly %t, want Lax and HttpOnly", cookie.SameSite, cookie.HttpOnly)
	}
}
