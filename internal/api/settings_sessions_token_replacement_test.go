package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// ASVS V7.2.4: ending one device with the password hands this browser a new
// session and ends the one it arrived with. The new session is of the same kind
// (remembered or not), and a device nobody named stays signed in.
func TestASVS_V7_2_4_EndingOneDeviceReplacesThisDevicesSession(t *testing.T) {
	for name, ttl := range map[string]time.Duration{"ordinary session": defaultAuthTokenTTL, "remembered session": rememberAuthTokenTTL} {
		t.Run(name, func(t *testing.T) {
			remembered := ttl > defaultAuthTokenTTL
			ctx := newSettingsSecurityTestContext(t, "sessions-replaced@example.com")
			service := services.NewAuthService(nil)
			service.ConfigureSessionEpoch(testAuthSessionEpoch)
			token, _, err := service.BuildAuthSessionTokenWithSessionID([]byte(testAppSecretKey), ctx.user.ID, ctx.user.Role, ctx.user.AuthSessionVersion, ttl, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			ctx.authCookie = authCookieName + "=" + sealAuthCookieTokenForTest(t, token)
			assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device before")
			bystander := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
			target := seedOtherDevice(t, ctx.database, ctx.user)

			response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+target, url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
			if response.StatusCode != http.StatusOK {
				t.Fatalf("sign-out = %d, want 200", response.StatusCode)
			}
			reissued := reissuedAuthCookie(t, response, authCookieName)
			if persistent := !responseCookie(response.Cookies(), authCookieName).Expires.IsZero(); persistent != remembered {
				t.Fatalf("the new cookie is persistent=%t, want %t", persistent, remembered)
			}
			assertAuthCookieOpensDashboard(t, ctx, reissued, "this device, on the new session")
			assertAuthCookieIsRevoked(t, ctx, ctx.authCookie, "the session this device arrived with")
			assertAuthCookieOpensDashboard(t, ctx, bystander, "a device nobody named")

			var live []models.AuthSession
			if err := ctx.database.Where("user_id = ? AND revoked_at IS NULL AND remembered = ?", ctx.user.ID, remembered).Find(&live).Error; err != nil {
				t.Fatal(err)
			}
			want := 1
			if !remembered {
				// The bystander and the sign-in the test context began with.
				want = 3
			}
			if len(live) != want {
				t.Fatalf("%d live sessions with remembered=%t, want %d", len(live), remembered, want)
			}
		})
	}
}

// A sign-out whose replacement session cannot be recorded ends nothing: the
// person stays signed in on the session they have, and so does the other device.
func TestEndingOneDeviceEndsNothingWhenThisSessionCannotBeReplaced(t *testing.T) {
	ctx := newSettingsSecurityTestContext(t, "sessions-replace-fault@example.com")
	other := loginAndExtractAuthCookieWithCSRF(t, ctx.app, ctx.user.Email, "StrongPass1")
	_, hashes := settingsPageSessionHashes(t, ctx, ctx.authCookie)
	if len(hashes) != 1 {
		t.Fatalf("%d other devices, want 1", len(hashes))
	}
	if err := ctx.database.Exec(`CREATE TRIGGER fail_register BEFORE INSERT ON auth_sessions BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}

	response := settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current/sessions/"+hashes[0], url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "application/json"})
	spec := settingsSessionFaultErrorSpec()
	if body := mustReadBodyString(t, response.Body); response.StatusCode != spec.Status || !strings.Contains(body, spec.Key) {
		t.Fatalf("sign-out = %d %q, want %d %s", response.StatusCode, body, spec.Status, spec.Key)
	}
	if cookie := responseCookie(response.Cookies(), authCookieName); cookie != nil {
		t.Fatalf("the refused sign-out touched this device's cookie: %v", cookie)
	}
	assertAuthCookieOpensDashboard(t, ctx, ctx.authCookie, "this device")
	assertAuthCookieOpensDashboard(t, ctx, other, "the other device")
}
