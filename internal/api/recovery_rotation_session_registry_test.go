package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// ASVS V7.5.2 (WEB-647): the three recovery-code rotations seal their session
// inside the write's transaction, so its registry row must be inserted by that
// transaction: present as soon as the route answers, and a row that cannot be
// inserted rolls the rotation back.

// refuseAuthSessionInserts makes every registry insert fail in the database,
// the one failure no handler seam stands in for. It returns the undo.
func refuseAuthSessionInserts(t *testing.T, database *gorm.DB) func() {
	t.Helper()
	if err := database.Exec("CREATE TRIGGER web647_refuse BEFORE INSERT ON auth_sessions BEGIN SELECT RAISE(ABORT, 'refused'); END").Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	return func() {
		if err := database.Exec("DROP TRIGGER web647_refuse").Error; err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
	}
}

func assertOneRegisteredSessionAtCurrentVersion(t *testing.T, database *gorm.DB, before models.User) {
	t.Helper()
	after := loadUserRowForRotationTest(t, database, before.ID)
	if after.RecoveryCodeHash == before.RecoveryCodeHash {
		t.Fatal("the rotation did not commit")
	}
	var rows int64
	if err := database.Model(&models.AuthSession{}).
		Where("user_id = ? AND session_version = ? AND revoked_at IS NULL", before.ID, after.AuthSessionVersion).
		Count(&rows).Error; err != nil {
		t.Fatalf("count registry rows: %v", err)
	}
	if rows != 1 {
		t.Fatalf("registry rows at the rotated version = %d, want 1", rows)
	}
}

func TestResetPasswordRegistersItsSessionWithTheRotation(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
	user := createOnboardingTestUser(t, database, "web647-reset@example.com", "StrongPass1", true)
	recoveryCode := mustSetRecoveryCodeForUser(t, database, user.ID)
	resetCookie := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, recoveryCode, "StrongPass1")
	redeem := func() *http.Response {
		form := url.Values{"password": {"EvenStronger2"}, "confirm_password": {"EvenStronger2"}}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets/redeem", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Cookie", resetPasswordCookieName+"="+resetCookie)
		return mustAppResponse(t, app, request)
	}

	before := loadUserRowForRotationTest(t, database, user.ID)
	restore := refuseAuthSessionInserts(t, database)
	refused := redeem()
	defer func() { _ = refused.Body.Close() }()
	if refused.StatusCode < 400 {
		t.Fatalf("redeem with an unwritable registry = %d, want a refusal", refused.StatusCode)
	}
	assertRotationLeftRowAndCookiesUntouched(t, database, before, refused, authCookieName, recoveryCodeCookieName)

	restore()
	accepted := redeem()
	defer func() { _ = accepted.Body.Close() }()
	assertStatusCode(t, accepted, http.StatusOK)
	assertOneRegisteredSessionAtCurrentVersion(t, database, before)
}

func TestRegenerateRecoveryCodeRegistersItsSessionWithTheRotation(t *testing.T) {
	t.Parallel()

	ctx := newSettingsSecurityTestContext(t, "web647-regenerate@example.com")
	_ = mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
	regenerate := func() *http.Response {
		return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/recovery-code", url.Values{
			"password": {"StrongPass1"},
		}, map[string]string{"Accept": "application/json"})
	}

	before := loadUserRowForRotationTest(t, ctx.database, ctx.user.ID)
	restore := refuseAuthSessionInserts(t, ctx.database)
	refused := regenerate()
	defer func() { _ = refused.Body.Close() }()
	if refused.StatusCode < 400 {
		t.Fatalf("regeneration with an unwritable registry = %d, want a refusal", refused.StatusCode)
	}
	assertRotationLeftRowAndCookiesUntouched(t, ctx.database, before, refused, authCookieName, recoveryCodeCookieName)

	restore()
	accepted := regenerate()
	defer func() { _ = accepted.Body.Close() }()
	assertStatusCode(t, accepted, http.StatusOK)
	assertOneRegisteredSessionAtCurrentVersion(t, ctx.database, before)
}

func TestLocalPasswordSetupRegistersItsSessionWithTheRotation(t *testing.T) {
	t.Parallel()

	stub := &stubOIDCWorkflowService{enabled: true, localPublicAuthEnabled: true}
	app, database, handler := newSettingsMutationStepupApp(t, stub)
	oidcUser := models.User{
		Email:               "web647-local-setup@example.com",
		Role:                models.RoleOwner,
		OnboardingCompleted: true,
		AuthSessionVersion:  1,
		CycleLength:         28,
		PeriodLength:        5,
		AutoPeriodFill:      true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := database.Create(&oidcUser).Error; err != nil {
		t.Fatalf("create oidc-only user: %v", err)
	}
	authCookie := issueAuthCookieForUserNamed(t, oidcUser, secureWireName(t, authCookieName))
	complete := func() *http.Response {
		stepupCookie, stateValue := seedStepupCookie(t, app, handler, oidcUser.ID)
		form := url.Values{"state": {stateValue}, "code": {"stub-code"}}
		request := httptest.NewRequest(http.MethodPost, "/auth/oidc/callback", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Cookie", joinCookieHeader(authCookie, stepupCookie))
		return mustAppResponse(t, app, request)
	}

	before := loadUserRowForRotationTest(t, database, oidcUser.ID)
	restore := refuseAuthSessionInserts(t, database)
	refused := complete()
	defer func() { _ = refused.Body.Close() }()
	assertRotationLeftRowAndCookiesUntouched(t, database, before, refused, secureWireName(t, authCookieName), secureWireName(t, recoveryCodeCookieName))

	restore()
	accepted := complete()
	defer func() { _ = accepted.Body.Close() }()
	assertOneRegisteredSessionAtCurrentVersion(t, database, before)
}

// A rotation run under a plain context has no transaction that would insert the
// row, so the delivery refuses instead of issuing an unregistered session.
func TestRotationDeliveryRefusesWithoutItsRegistryHolder(t *testing.T) {
	t.Parallel()

	handler := &Handler{location: time.UTC, secretKey: []byte(testHandlerSecretKey), authService: authServiceUnderTestEpoch()}
	owner := &models.User{ID: 7, Role: models.RoleOwner, AuthSessionVersion: 2}

	sessionOnly, sessionOnlyDelivery := handler.newSessionOnlyDelivery(false)
	if err := sessionOnly(owner, ""); !errors.Is(err, errRotationSessionUnbound) || sessionOnlyDelivery.session != (preparedSession{}) {
		t.Fatalf("session-only delivery under a plain context = %v, want the unbound refusal", err)
	}
	reveal, revealDelivery := handler.newRecoveryCodeDelivery(false, services.PostLoginRedirectPath, recoveryCodeSurfaceDedicated)
	if err := reveal(owner, "OVUM-ABCD-EFGH-JKLM"); !errors.Is(err, errRotationSessionUnbound) || revealDelivery.session != (preparedSession{}) {
		t.Fatalf("reveal delivery under a plain context = %v, want the unbound refusal", err)
	}
}
