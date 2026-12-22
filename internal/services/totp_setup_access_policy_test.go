package services

import (
	"net/http"
	"testing"
)

// The exempt set is five exact method and path pairs. Every other spelling of
// them is refused: the policy is handed the normalized wire and routed paths,
// and a difference between the two, or a path cleaning would change, is never
// an exemption.
func TestASVS_V6_3_3_OnlyTheExactSetupRequestsAreExempt(t *testing.T) {
	exempt := []struct{ method, path string }{
		{http.MethodGet, "/settings/2fa"},
		{http.MethodPut, "/api/v1/users/current/2fa"},
		{http.MethodPost, "/api/v1/users/current/password/step-up"},
		{http.MethodPost, "/logout"},
		{http.MethodDelete, "/api/v1/sessions/current"},
	}
	methods := []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
	}
	for _, allowed := range exempt {
		for _, method := range methods {
			want := method != allowed.method
			if got := ShouldEnforceTOTPSetupAccess(method, allowed.path, allowed.path); got != want {
				t.Errorf("%s %s: enforce = %t, want %t", method, allowed.path, got, want)
			}
		}
	}

	refused := []struct{ name, wire, routed string }{
		{"trailing slash", "/settings/2fa/", "/settings/2fa/"},
		{"case", "/Settings/2FA", "/Settings/2FA"},
		{"encoded path", "/settings/%32fa", "/settings/%32fa"},
		{"encoded path the router decoded", "/settings/%32fa", "/settings/2fa"},
		{"dot segments", "/settings/x/../2fa", "/settings/x/../2fa"},
		{"dot segments the router removed", "/dashboard/../settings/2fa", "/settings/2fa"},
		{"doubled slash", "/settings//2fa", "/settings//2fa"},
		{"deeper path", "/settings/2fa/extra", "/settings/2fa/extra"},
		{"another path", "/settings", "/settings"},
	}
	for _, tc := range refused {
		if !ShouldEnforceTOTPSetupAccess(http.MethodGet, tc.wire, tc.routed) {
			t.Errorf("%s: GET wire %q routed %q was exempted", tc.name, tc.wire, tc.routed)
		}
	}
}
