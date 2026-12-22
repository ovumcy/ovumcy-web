package services

import (
	"net/http"
	"path"
	"strings"
)

// ShouldEnforceTOTPSetupAccess decides whether a server that requires two-factor
// sign-in refuses a request from an account that has not set it up. It judges
// the wire path and the routed path the way ShouldEnforceOnboardingAccess does,
// and for the same reason: a request the router rewrote is refused, never
// exempted.
//
// The exempt set is what finishing setup takes: the setup page, the write that
// enables the factor, the provider step-up that sets the local password setup
// asks for, and both sign-outs. Each is one exact method and path.
func ShouldEnforceTOTPSetupAccess(method string, wirePath string, routedPath string) bool {
	routed := strings.TrimSpace(routedPath)
	if strings.TrimSpace(wirePath) != routed || path.Clean(routed) != routed {
		return true
	}
	switch routed {
	case "/settings/2fa":
		return method != http.MethodGet
	case "/api/v1/users/current/2fa":
		return method != http.MethodPut
	case "/api/v1/users/current/password/step-up", "/logout":
		return method != http.MethodPost
	case "/api/v1/sessions/current":
		return method != http.MethodDelete
	}
	return true
}
