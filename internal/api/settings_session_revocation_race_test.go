package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

// revokingWriteHooks is the seam the race regressions below commit another
// write through: it sits around the real user repository, so each posture
// change still runs its real compare-and-set, and only the moment before that
// write is handed to the test. The request has been authenticated by then —
// the auth middleware loaded the account on the way in — so a revocation
// committed in beforeWrite is exactly one that lands between the session's
// check and the write it authorises.
//
// storedVersion, when set, hands the write the version stored at that moment
// instead of the one the request authenticated with: the compare-and-set
// degrades to the unconditional bump these writes made before they took a
// version, which is what the negative controls measure.
//
// sessionIssuanceFault is installed as the handler's seam of the same name, so
// a site's write can commit and the session re-issue after it still fail.
type revokingWriteHooks struct {
	beforeWrite          func()
	storedVersion        func() int
	sessionIssuanceFault func() error
	// consumeFault, when set, fails the recovery-code spend itself (the write
	// that spends a code answering a second-factor challenge).
	consumeFault func() error
}

// install rebuilds the three services that make a revoking write before a
// session mint over the wrapped repository, configured as the composition root
// configures them.
func (hooks *revokingWriteHooks) install(dependencies *Dependencies, users *db.UserRepository) {
	repository := &revokingWriteUserRepository{UserRepository: users, hooks: hooks}
	dependencies.AuthService = services.NewAuthService(repository)
	dependencies.AuthService.ConfigureSessionEpoch(testAuthSessionEpoch)
	settingsService := services.NewSettingsService(repository)
	settingsService.ConfigureReauthAttempts(
		[]byte(testAppSecretKey),
		services.NewAttemptLimiter(),
		services.DefaultSettingsReauthAttemptsLimit,
		services.DefaultSettingsReauthAttemptsWindow,
	)
	dependencies.SettingsService = settingsService
	dependencies.TOTPService = services.NewTOTPService(repository, []byte(testAppSecretKey), services.NewAttemptLimiter())
}

func (hooks *revokingWriteHooks) enter(expectedSessionVersion int) int {
	if hooks.beforeWrite != nil {
		hooks.beforeWrite()
	}
	if hooks.storedVersion != nil {
		return hooks.storedVersion()
	}
	return expectedSessionVersion
}

type revokingWriteUserRepository struct {
	*db.UserRepository
	hooks *revokingWriteHooks
}

func (repository *revokingWriteUserRepository) UpdatePasswordAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, mustChangePassword bool) error {
	return repository.UserRepository.UpdatePasswordAndRevokeSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion), passwordHash, mustChangePassword)
}

func (repository *revokingWriteUserRepository) UpdatePasswordRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, recoveryHash string, mustChangePassword bool, beforeCommit func(sessionVersion int) error) error {
	return repository.UserRepository.UpdatePasswordRecoveryCodeAndRevokeSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion), passwordHash, recoveryHash, mustChangePassword, beforeCommit)
}

func (repository *revokingWriteUserRepository) UpdateRecoveryCodeHashAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, recoveryHash string, beforeCommit func(sessionVersion int) error) error {
	return repository.UserRepository.UpdateRecoveryCodeHashAndRevokeSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion), recoveryHash, beforeCommit)
}

func (repository *revokingWriteUserRepository) UpdateTOTPFieldsAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, encryptedSecret string, enabled bool, lastUsedStep int64) error {
	return repository.UserRepository.UpdateTOTPFieldsAndRevokeSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion), encryptedSecret, enabled, lastUsedStep)
}

func (repository *revokingWriteUserRepository) DisableTOTPConsumingRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int) error {
	return repository.UserRepository.DisableTOTPConsumingRecoveryCodeAndRevokeSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion))
}

func (repository *revokingWriteUserRepository) ConsumeRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int) (int, error) {
	if repository.hooks.consumeFault != nil {
		if err := repository.hooks.consumeFault(); err != nil {
			return 0, err
		}
	}
	return repository.UserRepository.ConsumeRecoveryCodeAndRevokeSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion))
}

func (repository *revokingWriteUserRepository) ClearAllDataAndResetSettings(ctx context.Context, userID uint, expectedSessionVersion int) error {
	return repository.UserRepository.ClearAllDataAndResetSettings(ctx, userID, repository.hooks.enter(expectedSessionVersion))
}

func (repository *revokingWriteUserRepository) DeleteAccountFromAuthSessionVersion(ctx context.Context, userID uint, expectedSessionVersion int) error {
	return repository.UserRepository.DeleteAccountFromAuthSessionVersion(ctx, userID, repository.hooks.enter(expectedSessionVersion))
}

func (repository *revokingWriteUserRepository) RevokeAuthSession(ctx context.Context, userID uint, sessionVersion int, sidHash string, now time.Time) (bool, error) {
	return repository.UserRepository.RevokeAuthSession(ctx, userID, repository.hooks.enter(sessionVersion), sidHash, now)
}

// The sign-out takes its version from the request's session, not from a caller.
func (repository *revokingWriteUserRepository) BumpAuthSessionVersion(ctx context.Context, userID uint) error {
	repository.hooks.enter(0)
	return repository.UserRepository.BumpAuthSessionVersion(ctx, userID)
}

func (repository *revokingWriteUserRepository) RevokeOtherAuthSessions(ctx context.Context, userID uint, expectedSessionVersion int) (int, error) {
	return repository.UserRepository.RevokeOtherAuthSessions(ctx, userID, repository.hooks.enter(expectedSessionVersion))
}

// The OIDC step-up deletion answers the same refusal through its own exit:
// the callback, not a settings form, so the signed-out redirect rather than
// the mapped error.
func TestDeleteAccountStepupRefusesASessionARevocationCommittedMidwayWouldNotReach(t *testing.T) {
	t.Parallel()

	hooks := &revokingWriteHooks{}
	fixture := newOIDCStepupFixtureWithOptions(t, "race-delete-account-stepup@example.com", onboardingTestAppOptions{revokingWrites: hooks}, nil)
	fixture.oidcStub.reauthErr = nil
	users := db.NewRepositories(fixture.database).Users
	revocations := 0
	hooks.beforeWrite = func() {
		revocations++
		if err := users.BumpAuthSessionVersion(context.Background(), fixture.user.ID); err != nil {
			t.Errorf("sign out everywhere: %v", err)
		}
	}

	startResponse := postErasureStepupStart(t, fixture, "/api/v1/users/current/deletion/step-up")
	defer func() { _ = startResponse.Body.Close() }()
	stepupCookie := readStepupCookie(t, startResponse)
	state := extractStepupCallbackState(t, fixture)

	response := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
	defer func() { _ = response.Body.Close() }()

	if revocations != 1 {
		t.Fatalf("expected the sign-out to run once inside the callback, ran %d times: the race under test never happened", revocations)
	}
	if got := countStepupAccounts(t, fixture); got != 1 {
		t.Fatalf("the refused step-up deletion still erased the account, accounts = %d", got)
	}
	if location := response.Header.Get("Location"); location != "/login" {
		t.Fatalf("expected the signed-out refusal to land on /login, got %d %q", response.StatusCode, location)
	}
	if got := response.Header.Get(headerClearSiteData); got != "" {
		t.Fatalf("a refused deletion must not send Clear-Site-Data, got %q", got)
	}
	assertAuthCookieLeftAlone(t, revokingWriteRun{app: fixture.app, cookieSecure: fixture.cookieSecure, authCookie: fixture.authCookie}, response)
}

// Account deletion is an erasure gated on a fresh re-auth, so a revocation
// committed after the request authenticated and before the delete must refuse
// it and sign this device out, the rule clear-data follows above (WEB-395 L4).
// It has no re-issued session to compare, so it runs outside the site table:
// the negative control shows the unconditional delete it replaced erasing
// through a revocation it never saw.
func TestDeleteAccountRefusesASessionARevocationCommittedMidwayWouldNotReach(t *testing.T) {
	t.Parallel()

	for _, mode := range []struct {
		name              string
		email             string
		browserForm       bool
		transport         revokingWriteTransport
		fromStoredVersion bool
	}{
		{name: "json", email: "json"},
		{name: "fetch", email: "fetch", transport: revokingWriteFetch},
		{name: "browser form", email: "browser", browserForm: true},
		{name: "negative control: delete from the stored version", email: "control", fromStoredVersion: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()

			hooks := &revokingWriteHooks{}
			ctx := revokingWriteSettingsContext(t, "race-delete-account-"+mode.email+"@example.com", hooks)
			run := settingsRevokingWriteRun(t, ctx, http.MethodDelete, "/api/v1/users/current", url.Values{"password": {"StrongPass1"}}, "", mode.transport)
			if mode.browserForm {
				run.flash = true
				run.send = func() *http.Response {
					return settingsFormRequestWithCSRF(t, ctx, http.MethodDelete, "/api/v1/users/current", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "text/html"})
				}
			}
			users := db.NewRepositories(run.database).Users
			versionBefore := storedAuthSessionVersion(t, run.database, run.userID)
			revocations := 0
			hooks.beforeWrite = func() {
				revocations++
				if err := users.BumpAuthSessionVersion(context.Background(), run.userID); err != nil {
					t.Errorf("sign out everywhere: %v", err)
				}
			}
			if mode.fromStoredVersion {
				hooks.storedVersion = func() int {
					var stored models.User
					if err := run.database.First(&stored, run.userID).Error; err != nil {
						t.Errorf("load user %d: %v", run.userID, err)
					}
					return stored.AuthSessionVersion
				}
			}

			response := run.send()
			if revocations != 1 {
				t.Fatalf("expected the sign-out to run once inside the request, ran %d times: the race under test never happened", revocations)
			}
			var remaining int64
			if err := run.database.Model(&models.User{}).Where("id = ?", run.userID).Count(&remaining).Error; err != nil {
				t.Fatalf("count accounts: %v", err)
			}

			if mode.fromStoredVersion {
				if remaining != 0 {
					t.Fatal("negative control: the unconditional delete should have erased the account")
				}
				return
			}
			assertRevokedMidwayRefusal(t, run, response)
			if remaining != 1 {
				t.Fatal("the refused delete still erased the account")
			}
			if versionAfter := storedAuthSessionVersion(t, run.database, run.userID); versionAfter != versionBefore+1 {
				t.Fatalf("expected the account left at the sign-out's version %d, got %d", versionBefore+1, versionAfter)
			}
		})
	}
}

// revokingWriteRun is one site's request, prepared up to the point of sending.
type revokingWriteRun struct {
	app *fiber.App
	// cookieSecure is the app's COOKIE_SECURE, which decides the wire names
	// its auth and flash cookies are written under.
	cookieSecure bool
	database     *gorm.DB
	userID       uint
	authCookie   string
	send         func() *http.Response
	// flash marks a site that answers a browser navigation with a flash and a
	// redirect rather than with the mapped JSON error; htmx marks one answered
	// to an HTMX request, whose redirect rides HX-Redirect.
	flash bool
	htmx  bool
}

type revokingWriteSite struct {
	name    string
	prepare func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun
	// effect renders the site's own write as stored, so "nothing was written"
	// is a comparison against the value before the request.
	effect func(t *testing.T, database *gorm.DB, userID uint) string
	// reissuesAfterCommit marks a site that re-issues this device's session
	// through refreshCurrentSession once its write committed, so a failed
	// re-issue leaves it signed out with the change in place.
	reissuesAfterCommit bool
	// reissueFailureSpec is the spec a reissuesAfterCommit site answers with
	// when the write committed but the reissue itself failed (WEB-85): the
	// change already landed, so it is never authSessionCreateErrorSpec.
	// nil for a site that is not reissuesAfterCommit.
	reissueFailureSpec func() APIErrorSpec
	// securityEventAction/securityEventOutcome name the audit line a
	// reissuesAfterCommit site's write logs BEFORE the reissue attempt
	// (precedent: "unlinked" before UnlinkOIDCIdentity's reissue), so a failed
	// reissue must still show the event as having fired.
	securityEventAction  string
	securityEventOutcome string
}

func revokingWriteSettingsContext(t *testing.T, email string, hooks *revokingWriteHooks) settingsSecurityTestContext {
	t.Helper()
	return newSettingsSecurityTestContextWithOptions(t, email, onboardingTestAppOptions{enableCSRF: true, auditLogEnabled: true, revokingWrites: hooks, sessionIssuanceFault: hooks.sessionIssuanceFault})
}

// revokingWriteTransport is how a site's request is sent: as a JSON client, as
// the settings page's HTMX form, or as a script's fetch naming neither (Accept
// */*). The fetch keeps the mapped envelope: a 303 to /login would be followed
// to a 200 and read as saved.
type revokingWriteTransport int

const (
	revokingWriteJSON revokingWriteTransport = iota
	revokingWriteHTMX
	revokingWriteFetch
)

func (transport revokingWriteTransport) siteSuffix() (string, string) {
	switch transport {
	case revokingWriteHTMX:
		return " (HTMX)", "-htmx"
	case revokingWriteFetch:
		return " (fetch)", "-fetch"
	default:
		return "", ""
	}
}

func settingsRevokingWriteRun(t *testing.T, ctx settingsSecurityTestContext, method string, path string, form url.Values, extraCookie string, transport revokingWriteTransport) revokingWriteRun {
	t.Helper()
	return revokingWriteRun{
		app:        ctx.app,
		database:   ctx.database,
		userID:     ctx.user.ID,
		authCookie: ctx.authCookie,
		htmx:       transport == revokingWriteHTMX,
		send: func() *http.Response {
			headers := map[string]string{"Accept": "application/json"}
			switch transport {
			case revokingWriteHTMX:
				headers = map[string]string{"HX-Request": "true"}
			case revokingWriteFetch:
				headers = map[string]string{"Accept": "*/*"}
			}
			if extraCookie != "" {
				headers["Cookie"] = joinCookieHeader(ctx.authCookie, cookiePair(ctx.csrfCookie), extraCookie)
			}
			return settingsFormRequestWithCSRF(t, ctx, method, path, form, headers)
		},
	}
}

func storedUserForRace(t *testing.T, database *gorm.DB, userID uint) models.User {
	t.Helper()
	var user models.User
	if err := database.First(&user, userID).Error; err != nil {
		t.Fatalf("load user %d: %v", userID, err)
	}
	return user
}

func revokingWriteSites() []revokingWriteSite {
	sites := append(allSettingsPostureRevokingWriteSites(), erasureRevokingWriteSites()...)
	return append(sites, localPasswordStartRevokingWriteSite(revokingWriteJSON), localPasswordStartRevokingWriteSite(revokingWriteFetch))
}

// localPasswordStartRevokingWriteSite is the SSO local-password setup start of
// a 2FA account answering with a recovery code: it spends the code in a
// compare-and-set from the version it verified the code against, and re-issues
// this device's session past it.
func localPasswordStartRevokingWriteSite(transport revokingWriteTransport) revokingWriteSite {
	suffix, tag := transport.siteSuffix()
	return revokingWriteSite{
		name: "local password setup start by recovery code" + suffix,
		prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
			fixture, recoveryCode := newTwoFactorStepupFixtureWithOptions(t, "race-local-start"+tag+"@example.com", onboardingTestAppOptions{revokingWrites: hooks})
			accept := "application/json"
			if transport == revokingWriteFetch {
				accept = "*/*"
			}
			return revokingWriteRun{
				app:          fixture.app,
				cookieSecure: fixture.cookieSecure,
				database:     fixture.database,
				userID:       fixture.user.ID,
				authCookie:   fixture.authCookie,
				send: func() *http.Response {
					return fixture.postStartWithCodeAccepting(t, recoveryCode, accept)
				},
			}
		},
		effect: func(t *testing.T, database *gorm.DB, userID uint) string {
			return storedUserForRace(t, database, userID).RecoveryCodeHash
		},
	}
}

func allSettingsPostureRevokingWriteSites() []revokingWriteSite {
	var sites []revokingWriteSite
	for _, transport := range []revokingWriteTransport{revokingWriteJSON, revokingWriteHTMX, revokingWriteFetch} {
		sites = append(sites, settingsPostureRevokingWriteSites(transport)...)
	}
	return sites
}

// settingsPostureRevokingWriteSites are the settings-page posture changes that
// serve both JSON clients and the page's own HTMX forms. The HTMX variant is
// the one a signed-out refusal reaches from the browser: the cookie is already
// cleared, so the answer has to send the page to /login rather than swap an
// error envelope into a page that no longer has a session.
func settingsPostureRevokingWriteSites(transport revokingWriteTransport) []revokingWriteSite {
	suffix, tag := transport.siteSuffix()
	return []revokingWriteSite{
		{
			name:                 "password change" + suffix,
			reissuesAfterCommit:  true,
			reissueFailureSpec:   passwordChangedSignInAgainErrorSpec,
			securityEventAction:  "auth.password_change",
			securityEventOutcome: "success",
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				ctx := revokingWriteSettingsContext(t, "race-password-change"+tag+"@example.com", hooks)
				return settingsRevokingWriteRun(t, ctx, http.MethodPut, "/api/v1/users/current/password", url.Values{
					"current_password": {"StrongPass1"},
					"new_password":     {"EvenStronger2"},
					"confirm_password": {"EvenStronger2"},
				}, "", transport)
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				return storedUserForRace(t, database, userID).PasswordHash
			},
		},
		{
			name: "recovery code regeneration" + suffix,
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				ctx := revokingWriteSettingsContext(t, "race-recovery-regenerate"+tag+"@example.com", hooks)
				return settingsRevokingWriteRun(t, ctx, http.MethodPost, "/api/v1/users/current/recovery-code", url.Values{"password": {"StrongPass1"}}, "", transport)
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				return storedUserForRace(t, database, userID).RecoveryCodeHash
			},
		},
		{
			name:                 "TOTP enrollment" + suffix,
			reissuesAfterCommit:  true,
			reissueFailureSpec:   totpEnabledSignInAgainErrorSpec,
			securityEventAction:  "settings.2fa.verify",
			securityEventOutcome: "enabled",
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				ctx := revokingWriteSettingsContext(t, "race-totp-enable"+tag+"@example.com", hooks)
				key, err := getTOTPServiceForTest(ctx.database).GenerateSetupKey("Ovumcy", ctx.user.Email)
				if err != nil {
					t.Fatalf("GenerateSetupKey: %v", err)
				}
				code, err := totp.GenerateCode(key.Secret(), time.Now())
				if err != nil {
					t.Fatalf("GenerateCode: %v", err)
				}
				setupCookie := sealTOTPSetupCookieForTest(t, []byte(testAppSecretKey), ctx.user.ID, key.Secret())
				return settingsRevokingWriteRun(t, ctx, http.MethodPut, "/api/v1/users/current/2fa", url.Values{"code": {code}, "password": {"StrongPass1"}}, setupCookie, transport)
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				user := storedUserForRace(t, database, userID)
				return fmt.Sprintf("enabled=%v secret=%q", user.TOTPEnabled, user.TOTPSecret)
			},
		},
		{
			name:                 "TOTP disable" + suffix,
			reissuesAfterCommit:  true,
			reissueFailureSpec:   totpDisabledSignInAgainErrorSpec,
			securityEventAction:  "settings.2fa.disable",
			securityEventOutcome: "disabled",
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				ctx := revokingWriteSettingsContext(t, "race-totp-disable"+tag+"@example.com", hooks)
				if err := getTOTPServiceForTest(ctx.database).EnableTOTP(context.Background(), ctx.user.ID, ctx.user.AuthSessionVersion, "JBSWY3DPEHPK3PXP", verifiedEnrollmentStepForTest(t, "JBSWY3DPEHPK3PXP")); err != nil {
					t.Fatalf("EnableTOTP setup: %v", err)
				}
				ctx.refreshAuthCookie(t)
				return settingsRevokingWriteRun(t, ctx, http.MethodDelete, "/api/v1/users/current/2fa", url.Values{"password": {"StrongPass1"}, "code": {currentTOTPCode(t, "JBSWY3DPEHPK3PXP")}}, "", transport)
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				user := storedUserForRace(t, database, userID)
				return fmt.Sprintf("enabled=%v secret=%q", user.TOTPEnabled, user.TOTPSecret)
			},
		},
		{
			// The recovery-code confirmation commits through its own write, which
			// also spends the code: the same compare-and-set must refuse it.
			name:                 "TOTP disable by recovery code" + suffix,
			reissuesAfterCommit:  true,
			reissueFailureSpec:   totpDisabledSignInAgainErrorSpec,
			securityEventAction:  "settings.2fa.disable",
			securityEventOutcome: "disabled",
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				ctx := revokingWriteSettingsContext(t, "race-totp-disable-recovery"+tag+"@example.com", hooks)
				if err := getTOTPServiceForTest(ctx.database).EnableTOTP(context.Background(), ctx.user.ID, ctx.user.AuthSessionVersion, "JBSWY3DPEHPK3PXP", verifiedEnrollmentStepForTest(t, "JBSWY3DPEHPK3PXP")); err != nil {
					t.Fatalf("EnableTOTP setup: %v", err)
				}
				recoveryCode := mustSetRecoveryCodeForUser(t, ctx.database, ctx.user.ID)
				ctx.refreshAuthCookie(t)
				return settingsRevokingWriteRun(t, ctx, http.MethodDelete, "/api/v1/users/current/2fa", url.Values{"password": {"StrongPass1"}, "code": {recoveryCode}}, "", transport)
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				user := storedUserForRace(t, database, userID)
				return fmt.Sprintf("enabled=%v secret=%q recovery=%q", user.TOTPEnabled, user.TOTPSecret, user.RecoveryCodeHash)
			},
		},
	}
}

func clearDataRevokingWriteSite(transport revokingWriteTransport) revokingWriteSite {
	suffix, tag := transport.siteSuffix()
	return revokingWriteSite{
		name: "clear data" + suffix,
		prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
			ctx := revokingWriteSettingsContext(t, "race-clear-data"+tag+"@example.com", hooks)
			day := models.DailyLog{UserID: ctx.user.ID, Date: time.Date(2026, time.March, 3, 0, 0, 0, 0, time.UTC), IsPeriod: true, Flow: models.FlowMedium}
			if err := ctx.database.Create(&day).Error; err != nil {
				t.Fatalf("create a tracked day: %v", err)
			}
			return settingsRevokingWriteRun(t, ctx, http.MethodPost, "/api/v1/users/current/data-wipe", url.Values{"password": {"StrongPass1"}}, "", transport)
		},
		effect: func(t *testing.T, database *gorm.DB, userID uint) string {
			var days int64
			if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&days).Error; err != nil {
				t.Fatalf("count tracked days: %v", err)
			}
			return fmt.Sprintf("days=%d", days)
		},
	}
}

func erasureRevokingWriteSites() []revokingWriteSite {
	return []revokingWriteSite{
		clearDataRevokingWriteSite(revokingWriteJSON),
		clearDataRevokingWriteSite(revokingWriteFetch),
		{
			// The same wipe submitted by a plain browser form: the refused write
			// has already cleared the cookie, so the answer has to land on /login
			// rather than as the JSON envelope the site above asks for.
			name: "clear data from a browser form",
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				ctx := revokingWriteSettingsContext(t, "race-clear-data-browser@example.com", hooks)
				day := models.DailyLog{UserID: ctx.user.ID, Date: time.Date(2026, time.March, 3, 0, 0, 0, 0, time.UTC), IsPeriod: true, Flow: models.FlowMedium}
				if err := ctx.database.Create(&day).Error; err != nil {
					t.Fatalf("create a tracked day: %v", err)
				}
				run := settingsRevokingWriteRun(t, ctx, http.MethodPost, "/api/v1/users/current/data-wipe", url.Values{"password": {"StrongPass1"}}, "", revokingWriteJSON)
				run.flash = true
				run.send = func() *http.Response {
					return settingsFormRequestWithCSRF(t, ctx, http.MethodPost, "/api/v1/users/current/data-wipe", url.Values{"password": {"StrongPass1"}}, map[string]string{"Accept": "text/html"})
				}
				return run
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				var days int64
				if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&days).Error; err != nil {
					t.Fatalf("count tracked days: %v", err)
				}
				return fmt.Sprintf("days=%d", days)
			},
		},
		{
			name: "local password enrollment",
			prepare: func(t *testing.T, hooks *revokingWriteHooks) revokingWriteRun {
				fixture := newOIDCStepupFixtureWithOptions(t, "race-local-password@example.com", onboardingTestAppOptions{revokingWrites: hooks}, nil)
				startResponse := fixture.postStart(t, "EvenStronger2", "EvenStronger2")
				t.Cleanup(func() { _ = startResponse.Body.Close() })
				stepupCookie := readStepupCookie(t, startResponse)
				state := extractStepupCallbackState(t, fixture)
				return revokingWriteRun{
					app:          fixture.app,
					cookieSecure: fixture.cookieSecure,
					database:     fixture.database,
					userID:       fixture.user.ID,
					authCookie:   fixture.authCookie,
					flash:        true,
					send: func() *http.Response {
						response := postOIDCStepupCallback(t, fixture, stepupCookie, state, "callback-code")
						t.Cleanup(func() { _ = response.Body.Close() })
						return response
					},
				}
			},
			effect: func(t *testing.T, database *gorm.DB, userID uint) string {
				user := storedUserForRace(t, database, userID)
				return fmt.Sprintf("local=%v password=%q recovery=%q", user.LocalAuthEnabled, user.PasswordHash, user.RecoveryCodeHash)
			},
		},
	}
}

// Every posture change that revokes the account's sessions and then re-issues
// this device's one writes only from the version the request authenticated
// with. A sign-out everywhere committed after the request was authenticated
// and before its write must therefore refuse the write, sign this device out,
// and leave the account at the version the sign-out produced. The negative
// control runs the same interleaving with the write taking whatever version is
// stored — the unconditional bump — and the change goes through a revocation
// it never saw; the positive control shows an undisturbed request still
// succeeds on a session the next request accepts, while the one it arrived
// with is revoked.
func TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach(t *testing.T) {
	t.Parallel()

	modes := []struct {
		name              string
		revoke            bool
		fromStoredVersion bool
		// endDevice ends only the requesting device: its registry row is
		// tombstoned and the account's version does not move (WEB-647).
		endDevice bool
	}{
		{name: "sign-out everywhere before the write", revoke: true},
		{name: "this device ended before the write", endDevice: true},
		{name: "negative control: write from the stored version", revoke: true, fromStoredVersion: true},
		{name: "positive control: no concurrent write"},
	}
	for _, site := range revokingWriteSites() {
		for _, mode := range modes {
			t.Run(site.name+"/"+mode.name, func(t *testing.T) {
				t.Parallel()

				hooks := &revokingWriteHooks{}
				run := site.prepare(t, hooks)
				users := db.NewRepositories(run.database).Users
				versionBefore := storedAuthSessionVersion(t, run.database, run.userID)
				effectBefore := site.effect(t, run.database, run.userID)
				revocations := 0
				if mode.revoke {
					// The hook runs on the request's goroutine, where t.Fatalf is not allowed.
					hooks.beforeWrite = func() {
						revocations++
						if err := users.BumpAuthSessionVersion(context.Background(), run.userID); err != nil {
							t.Errorf("sign out everywhere: %v", err)
						}
					}
				}
				if mode.fromStoredVersion {
					hooks.storedVersion = func() int {
						var stored models.User
						if err := run.database.First(&stored, run.userID).Error; err != nil {
							t.Errorf("load user %d: %v", run.userID, err)
						}
						return stored.AuthSessionVersion
					}
				}

				if mode.endDevice {
					hooks.beforeWrite = func() {
						revocations++
						ended := run.database.Model(&models.AuthSession{}).Where("user_id = ?", run.userID).Update("revoked_at", time.Now().UTC())
						if ended.Error != nil || ended.RowsAffected == 0 {
							t.Errorf("end this device: %d row(s), %v", ended.RowsAffected, ended.Error)
						}
					}
				}

				response := run.send()

				if (mode.revoke || mode.endDevice) && revocations != 1 {
					t.Fatalf("expected the sign-out to run once inside the request, ran %d times: the race under test never happened", revocations)
				}
				versionAfter := storedAuthSessionVersion(t, run.database, run.userID)
				effectAfter := site.effect(t, run.database, run.userID)

				if (mode.revoke && !mode.fromStoredVersion) || mode.endDevice {
					assertRevokedMidwayRefusal(t, run, response)
					wantVersion := versionBefore + 1
					if mode.endDevice {
						wantVersion = versionBefore
					}
					if versionAfter != wantVersion {
						t.Fatalf("expected the account left at version %d, got %d", wantVersion, versionAfter)
					}
					if effectAfter != effectBefore {
						t.Fatalf("the refused write still landed: before %s, after %s", effectBefore, effectAfter)
					}
					return
				}

				if response.StatusCode >= http.StatusBadRequest {
					t.Fatalf("expected the change to succeed, got %d: %s", response.StatusCode, mustReadBodyString(t, response.Body))
				}
				if run.flash {
					assertNoSettingsErrorFlash(t, response, run.cookieSecure)
				}
				if effectAfter == effectBefore {
					t.Fatalf("expected the site's write to land, stored value unchanged: %s", effectAfter)
				}
				wantVersion := versionBefore + 1
				if mode.revoke {
					wantVersion++
				}
				if versionAfter != wantVersion {
					t.Fatalf("expected the stored session version %d, got %d", wantVersion, versionAfter)
				}
				if mode.revoke {
					return
				}
				if !linkConfirmSessionOpensDashboard(t, run.app, response, run.cookieSecure) {
					t.Fatal("expected the re-issued session to open /dashboard")
				}
				assertPreRequestSessionRevoked(t, run.app, run.authCookie)
			})
		}
	}
}

// A posture change whose write committed and whose session re-issue then
// failed has cleared this device's cookie inside refreshCurrentSession, so it
// is the same signed-out refusal as a revocation that raced the write: a JSON
// client keeps the mapped envelope, an HTMX form is sent to /login with the
// refusal on the auth flash channel. The fault is armed after prepare, whose
// own sign-in must still succeed.
//
// Each site answers its OWN reissueFailureSpec rather than the generic
// authSessionCreateErrorSpec (WEB-85): the write committed, so "failed to
// create session"/"failed to ... " would be false, and the site's own
// "... sign in again" key says so. The security event each site's write logs
// (enabled/disabled/success) is asserted too, over the audit stream captured
// around the request — which is why this test and its subtests do not call
// t.Parallel(): the stream is the package-wide *log.Logger, and asserting on
// it races against any OTHER test writing through it concurrently.
func TestSettingsPostureReissueFailureAnswersSignedOut(t *testing.T) {
	for _, site := range allSettingsPostureRevokingWriteSites() {
		if !site.reissuesAfterCommit {
			continue
		}
		t.Run(site.name, func(t *testing.T) {
			var armed atomic.Bool
			hooks := &revokingWriteHooks{sessionIssuanceFault: func() error {
				if armed.Load() {
					return errors.New("injected session issuance fault")
				}
				return nil
			}}
			run := site.prepare(t, hooks)
			effectBefore := site.effect(t, run.database, run.userID)

			armed.Store(true)
			originalWriter := log.Writer()
			var auditOutput bytes.Buffer
			log.SetOutput(&auditOutput)
			t.Cleanup(func() { log.SetOutput(originalWriter) })
			response := run.send()
			log.SetOutput(originalWriter)

			// Anti-vacuity: the write committed, so the refusal can only have
			// come from the re-issue after it.
			if effectAfter := site.effect(t, run.database, run.userID); effectAfter == effectBefore {
				t.Fatalf("expected the write to commit before the re-issue failed, stored value unchanged: %s", effectAfter)
			}
			assertMappedRefusal(t, run, response, site.reissueFailureSpec())
			assertSecurityEventNamesActor(t, auditOutput.String(), site.securityEventAction, site.securityEventOutcome, run.userID)
		})
	}
}

// assertMappedRefusal pins the refusal of a change that committed and could not
// re-issue this device's session: the given spec, and a cleared auth cookie that
// opens nothing.
func assertMappedRefusal(t *testing.T, run revokingWriteRun, response *http.Response, spec APIErrorSpec) {
	t.Helper()
	assertRefusalAnswer(t, run, response, spec)
	assertAuthCookieCleared(t, run.app, response, run.cookieSecure)
}

// assertAuthCookieLeftAlone pins the cookie half of a refusal raised by another
// write: this browser may already hold the session that write issued, so the
// answer names no auth cookie, and the session the request came with is refused.
func assertAuthCookieLeftAlone(t *testing.T, run revokingWriteRun, response *http.Response) {
	t.Helper()
	if cookie := responseCookie(response.Cookies(), wireNameFor(t, authCookieName, run.cookieSecure)); cookie != nil {
		t.Fatalf("expected the auth cookie left alone, got %+v", cookie)
	}
	assertPreRequestSessionRevoked(t, run.app, run.authCookie)
}

// assertRefusalAnswer pins what a refused request is told. A page-bound answer
// lands on /login on the auth channel: without a session /settings would bounce
// there anyway and drop a settings flash on the way.
func assertRefusalAnswer(t *testing.T, run revokingWriteRun, response *http.Response, spec APIErrorSpec) {
	t.Helper()
	if run.flash || run.htmx {
		assertSignedOutRefusal(t, response, spec.Key, run.htmx, run.cookieSecure)
	} else {
		body := mustReadBodyString(t, response.Body)
		if response.StatusCode != spec.Status || !strings.Contains(body, spec.Key) {
			t.Fatalf("expected %d %q, got %d: %s", spec.Status, spec.Key, response.StatusCode, body)
		}
		if contentType := response.Header.Get("Content-Type"); !strings.HasPrefix(contentType, fiber.MIMEApplicationJSON) {
			t.Fatalf("expected the JSON envelope, got Content-Type %q", contentType)
		}
	}
}

// assertRevokedMidwayRefusal is for the sites whose write itself was refused by
// a revocation that raced it (nothing committed, unlike the reissue-only
// failures above).
func assertRevokedMidwayRefusal(t *testing.T, run revokingWriteRun, response *http.Response) {
	t.Helper()
	assertRefusalAnswer(t, run, response, authSessionCreateErrorSpec())
	assertAuthCookieLeftAlone(t, run, response)
}

// assertIdentityChangeAppliedRefusal is assertRevokedMidwayRefusal's counterpart
// for reissueSessionAfterIdentityChange's OTHER refusal: the link or unlink has
// already gone through by the time a separate revocation's version wins the
// reload, so "failed to create session" would be false.
func assertIdentityChangeAppliedRefusal(t *testing.T, run revokingWriteRun, response *http.Response) {
	t.Helper()
	assertRefusalAnswer(t, run, response, authIdentityChangeAppliedSignInAgainErrorSpec())
	assertAuthCookieLeftAlone(t, run, response)
}

func assertAuthCookieCleared(t *testing.T, app *fiber.App, response *http.Response, cookieSecure bool) {
	t.Helper()
	authCookie := responseCookie(response.Cookies(), wireNameFor(t, authCookieName, cookieSecure))
	if authCookie == nil || strings.TrimSpace(authCookie.Value) != "" {
		t.Fatalf("expected the auth cookie cleared, got %+v", authCookie)
	}
	if linkConfirmSessionOpensDashboard(t, app, response, cookieSecure) {
		t.Fatal("expected no usable session after the refusal")
	}
}

func assertNoSettingsErrorFlash(t *testing.T, response *http.Response, cookieSecure bool) {
	t.Helper()
	flashCookie := responseCookie(response.Cookies(), wireNameFor(t, flashCookieName, cookieSecure))
	if flashCookie == nil || strings.TrimSpace(flashCookie.Value) == "" {
		return
	}
	if payload := decodeFlashCookieForTest(t, flashCookie.Value); payload.SettingsError != "" {
		t.Fatalf("expected no settings refusal, got %q", payload.SettingsError)
	}
}

// assertPreRequestSessionRevoked requires the exact bounce AuthRequired gives
// a revoked session on a page route.
func assertPreRequestSessionRevoked(t *testing.T, app *fiber.App, cookieHeader string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookieHeader)
	response := mustAppResponse(t, app, request)
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/login" {
		t.Fatalf("expected the pre-request session bounced to /login, got %d Location %q", response.StatusCode, response.Header.Get("Location"))
	}
}

// realIdentityOIDCWorkflowService keeps the stub for the provider round trip
// and routes the identity write — the link a step-up completes, and the
// unlink — through the real service and repository, so the write's
// compare-and-set and the handler's post-write re-read meet the same
// database. The provider exchange is the stub's in every api test; what is
// under test here starts after it.
//
// beforeWrite and afterWrite commit a concurrent write on either side of the
// identity write; storedVersion hands the write the version stored at that
// moment instead of the one the request authenticated with.
type realIdentityOIDCWorkflowService struct {
	*stubOIDCWorkflowService
	real *services.OIDCLoginService

	beforeWrite   func()
	afterWrite    func()
	storedVersion func() int
}

func (service *realIdentityOIDCWorkflowService) enter(expectedSessionVersion int) int {
	if service.beforeWrite != nil {
		service.beforeWrite()
	}
	if service.storedVersion != nil {
		return service.storedVersion()
	}
	return expectedSessionVersion
}

func (service *realIdentityOIDCWorkflowService) leave() {
	if service.afterWrite != nil {
		service.afterWrite()
	}
}

func (service *realIdentityOIDCWorkflowService) ConfirmAndLinkIdentity(ctx context.Context, targetUserID uint, expectedSessionVersion int, claims security.OIDCClaims, now time.Time) (int, error) {
	if _, err := service.stubOIDCWorkflowService.ConfirmAndLinkIdentity(ctx, targetUserID, expectedSessionVersion, claims, now); err != nil {
		return 0, err
	}
	linkedVersion, err := service.real.ConfirmAndLinkIdentity(ctx, targetUserID, service.enter(expectedSessionVersion), claims, now)
	service.leave()
	return linkedVersion, err
}

func (service *realIdentityOIDCWorkflowService) UnlinkIdentity(ctx context.Context, user models.User, identityID uint) (int, error) {
	user.AuthSessionVersion = service.enter(user.AuthSessionVersion)
	unlinkedVersion, err := service.real.UnlinkIdentity(ctx, user, identityID)
	service.leave()
	return unlinkedVersion, err
}

// Linking or unlinking an identity revokes the account's sessions and
// re-issues this device's one. A sign-out everywhere committed before the
// write refuses it; one committed after the write but before the re-read lets
// the change stand and signs this device out, because a session re-issued at
// the version the re-read shows would outlive that sign-out. An
// already-linked pair writes nothing: a sign-out before its check refuses it,
// and past the check no session is issued, so a sign-out that lands there still
// ends this device.
// The negative control has the write take whatever version is stored and the
// change goes through a revocation it never saw; the positive control shows
// an undisturbed change re-issues a session the next request accepts, while
// the one it arrived with is revoked.
func TestSettingsIdentityChangesRefuseASessionARevocationCommittedMidwayWouldNotReach(t *testing.T) {
	t.Parallel()

	const linkIssuer, linkSubject = "https://id.example.com", "race-linked-subject"
	cases := []struct {
		name              string
		unlink            bool
		alreadyLinked     bool
		revokeBefore      bool
		revokeAfter       bool
		fromStoredVersion bool
		wantRefused       bool
		// wantChangeApplied marks a refusal that comes from
		// reissueSessionAfterIdentityChange's post-commit version-mismatch arm
		// rather than the write's own compare-and-set: the link or unlink has
		// already gone through by the time the race is observed, so the refusal
		// answers authIdentityChangeAppliedSignInAgainErrorSpec instead of
		// authSessionCreateErrorSpec. A sign-out before the write, or before an
		// already-linked pair's session check, keeps the latter.
		wantChangeApplied bool
		// htmx sends the unlink as the settings page's HTMX request instead of
		// JSON, so the signed-out refusal has a page to redirect.
		htmx bool
		// fetch sends the request as a script's fetch (Accept */*), which keeps
		// the mapped envelope instead of following a redirect to /login.
		fetch bool
	}{
		{name: "link (fetch): sign-out before the write", fetch: true, revokeBefore: true, wantRefused: true},
		{name: "link (fetch): sign-out after the write", fetch: true, revokeAfter: true, wantRefused: true, wantChangeApplied: true},
		{name: "unlink (fetch): sign-out before the write", unlink: true, fetch: true, revokeBefore: true, wantRefused: true},
		{name: "unlink (fetch): sign-out after the write", unlink: true, fetch: true, revokeAfter: true, wantRefused: true, wantChangeApplied: true},
		{name: "link: sign-out before the write", revokeBefore: true, wantRefused: true},
		{name: "link: sign-out after the write", revokeAfter: true, wantRefused: true, wantChangeApplied: true},
		{name: "link: sign-out before an already-linked confirmation", alreadyLinked: true, revokeBefore: true, wantRefused: true},
		{name: "link: sign-out after an already-linked confirmation", alreadyLinked: true, revokeAfter: true},
		{name: "link: already-linked confirmation, no concurrent write", alreadyLinked: true},
		{name: "link: negative control: write from the stored version", revokeBefore: true, fromStoredVersion: true},
		{name: "link: positive control: no concurrent write"},
		{name: "unlink: sign-out before the write", unlink: true, revokeBefore: true, wantRefused: true},
		{name: "unlink: sign-out after the write", unlink: true, revokeAfter: true, wantRefused: true, wantChangeApplied: true},
		{name: "unlink: negative control: write from the stored version", unlink: true, revokeBefore: true, fromStoredVersion: true},
		{name: "unlink: positive control: no concurrent write", unlink: true},
		{name: "unlink (htmx): sign-out before the write", unlink: true, htmx: true, revokeBefore: true, wantRefused: true},
		{name: "unlink (htmx): sign-out after the write", unlink: true, htmx: true, revokeAfter: true, wantRefused: true, wantChangeApplied: true},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var workflow *realIdentityOIDCWorkflowService
			fixture := newOIDCStepupFixtureWithOptions(t, fmt.Sprintf("race-identity-%d@example.com", index), onboardingTestAppOptions{}, func(stub *stubOIDCWorkflowService) OIDCWorkflowService {
				workflow = &realIdentityOIDCWorkflowService{stubOIDCWorkflowService: stub}
				return workflow
			})
			repositories := db.NewRepositories(fixture.database)
			workflow.real = services.NewOIDCLoginService(enabledOIDCProviderForLinkTest{}, repositories.OIDCIdentities, repositories.Users, nil)
			fixture.oidcStub.identityLinkClaims = security.OIDCClaims{Issuer: linkIssuer, Subject: linkSubject}
			if tc.alreadyLinked {
				// Inserted directly: a link through the repository would bump
				// the version and revoke the fixture's session before the test.
				identity := models.OIDCIdentity{UserID: fixture.user.ID, Issuer: linkIssuer, Subject: linkSubject, CreatedAt: time.Now().UTC()}
				if err := fixture.database.Create(&identity).Error; err != nil {
					t.Fatalf("pre-link the identity: %v", err)
				}
			}

			revocations := 0
			revoke := func() {
				revocations++
				if err := repositories.Users.BumpAuthSessionVersion(context.Background(), fixture.user.ID); err != nil {
					t.Errorf("sign out everywhere: %v", err)
				}
			}

			var send func() *http.Response
			if tc.unlink {
				giveLinkFixtureAPassword(t, fixture)
				identityID := strconv.FormatUint(uint64(fixture.identity.ID), 10)
				send = func() *http.Response {
					var response *http.Response
					switch {
					case tc.htmx:
						response = deleteOIDCIdentityWithFormat(t, fixture, identityID, linkFixturePassword, "text/html", true)
					case tc.fetch:
						response = deleteOIDCIdentityWithFormat(t, fixture, identityID, linkFixturePassword, "*/*", false)
					default:
						response = deleteOIDCIdentity(t, fixture, identityID, linkFixturePassword, true)
					}
					t.Cleanup(func() { _ = response.Body.Close() })
					return response
				}
			} else {
				pendingCookie := readOIDCLinkPendingCookie(t, runOIDCIdentityLinkCallback(t, fixture))
				send = func() *http.Response {
					accept := noJSBrowserAccept
					if tc.fetch {
						accept = "*/*"
					}
					response := postOIDCIdentityLinkInterstitialFormAccepting(t, fixture, "/api/v1/users/current/oidc/link/confirm", fixture.authCookie, pendingCookie, true, accept)
					t.Cleanup(func() { _ = response.Body.Close() })
					return response
				}
			}

			if tc.revokeBefore {
				workflow.beforeWrite = revoke
			}
			if tc.revokeAfter {
				workflow.afterWrite = revoke
			}
			if tc.fromStoredVersion {
				// The hooks run on the request's goroutine, where t.Fatalf is not allowed.
				workflow.storedVersion = func() int {
					var stored models.User
					if err := fixture.database.First(&stored, fixture.user.ID).Error; err != nil {
						t.Errorf("load user %d: %v", fixture.user.ID, err)
					}
					return stored.AuthSessionVersion
				}
			}
			versionBefore := storedAuthSessionVersion(t, fixture.database, fixture.user.ID)

			response := send()

			if (tc.revokeBefore || tc.revokeAfter) && revocations != 1 {
				t.Fatalf("expected the sign-out to run once inside the request, ran %d times: the race under test never happened", revocations)
			}
			// The identity write lands unless it was a no-op or a revocation
			// before it refused it.
			written := !tc.alreadyLinked && (!tc.revokeBefore || tc.fromStoredVersion)
			wantVersion := versionBefore
			if tc.revokeBefore || tc.revokeAfter {
				wantVersion++
			}
			if written {
				wantVersion++
			}
			if got := storedAuthSessionVersion(t, fixture.database, fixture.user.ID); got != wantVersion {
				t.Fatalf("expected the stored session version %d, got %d", wantVersion, got)
			}
			if tc.unlink {
				var remaining int64
				if err := fixture.database.Model(&models.OIDCIdentity{}).Where("id = ?", fixture.identity.ID).Count(&remaining).Error; err != nil {
					t.Fatalf("count the identity: %v", err)
				}
				if wantRemaining := !written; (remaining == 1) != wantRemaining {
					t.Fatalf("expected the identity present=%v, found %d rows", wantRemaining, remaining)
				}
			} else {
				_, linked, err := repositories.OIDCIdentities.FindByIssuerSubject(context.Background(), linkIssuer, linkSubject)
				if wantLinked := written || tc.alreadyLinked; err != nil || linked != wantLinked {
					t.Fatalf("expected linked=%v, got linked=%v err=%v", wantLinked, linked, err)
				}
			}

			run := revokingWriteRun{app: fixture.app, cookieSecure: fixture.cookieSecure, authCookie: fixture.authCookie, flash: !tc.unlink && !tc.fetch, htmx: tc.htmx}
			if tc.wantRefused {
				if tc.wantChangeApplied {
					assertIdentityChangeAppliedRefusal(t, run, response)
				} else {
					assertRevokedMidwayRefusal(t, run, response)
				}
				return
			}
			if response.StatusCode >= http.StatusBadRequest {
				t.Fatalf("expected the change to succeed, got %d: %s", response.StatusCode, mustReadBodyString(t, response.Body))
			}
			if !tc.unlink {
				flashCookie := responseCookie(response.Cookies(), wireNameFor(t, flashCookieName, fixture.cookieSecure))
				if flashCookie == nil || decodeFlashCookieForTest(t, flashCookie.Value).SettingsSuccess != "oidc_identity_linked" {
					t.Fatal("expected the oidc_identity_linked flash")
				}
			}
			if tc.alreadyLinked {
				if issued := responseCookie(response.Cookies(), wireNameFor(t, authCookieName, fixture.cookieSecure)); issued != nil {
					t.Fatalf("a confirmation that linked nothing must not touch the session cookie, got %+v", issued)
				}
				if tc.revokeAfter {
					assertPreRequestSessionRevoked(t, fixture.app, fixture.authCookie)
					return
				}
				request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
				request.Header.Set("Accept-Language", "en")
				request.Header.Set("Cookie", fixture.authCookie)
				if status := mustAppResponse(t, fixture.app, request).StatusCode; status != http.StatusOK {
					t.Fatalf("expected the session the request came with to stay signed in, got %d", status)
				}
				return
			}
			if !linkConfirmSessionOpensDashboard(t, fixture.app, response, fixture.cookieSecure) {
				t.Fatal("expected the re-issued session to open /dashboard")
			}
			if !tc.fromStoredVersion {
				assertPreRequestSessionRevoked(t, fixture.app, fixture.authCookie)
			}
		})
	}
}

// enabledOIDCProviderForLinkTest is the smallest provider the real
// OIDCLoginService accepts as enabled. The identity-link CAS race above never
// talks to the provider, so the exchange methods are never reached.
//
// Moved here from the now-deleted public link-confirm route's own CAS
// regressions (WEB-77): the invariant this helper exercises —
// ConfirmAndLinkIdentity's CAS and the post-link session re-mint — is not
// specific to that retired route, and this file's own
// TestSettingsIdentityChangesRefuseASessionARevocationCommittedMidwayWouldNotReach
// pins it for the identity link/unlink path that is still live.
type enabledOIDCProviderForLinkTest struct{}

func (enabledOIDCProviderForLinkTest) Enabled() bool                { return true }
func (enabledOIDCProviderForLinkTest) LocalPublicAuthEnabled() bool { return true }
func (enabledOIDCProviderForLinkTest) Config() security.OIDCConfig {
	return security.OIDCConfig{Enabled: true, LoginMode: security.OIDCLoginModeHybrid}
}
func (enabledOIDCProviderForLinkTest) AuthCodeURL(context.Context, string, string, string, map[string]string) (string, error) {
	panic("this fixture never starts a provider round trip")
}
func (enabledOIDCProviderForLinkTest) ExchangeCode(context.Context, string, string, string) (security.OIDCExchangeResult, error) {
	panic("this fixture never exchanges a code")
}
func (enabledOIDCProviderForLinkTest) UserInfoClaims(context.Context, security.OIDCExchangeResult) (security.OIDCClaims, error) {
	panic("this fixture never asks the UserInfo endpoint")
}

// storedAuthSessionVersion re-reads the persisted AuthSessionVersion,
// bypassing any in-memory copy the request path might still be holding.
func storedAuthSessionVersion(t *testing.T, database *gorm.DB, userID uint) int {
	t.Helper()
	var user models.User
	if err := database.First(&user, userID).Error; err != nil {
		t.Fatalf("load user %d: %v", userID, err)
	}
	return user.AuthSessionVersion
}

// linkConfirmSessionOpensDashboard reports whether the auth cookie the
// response set, if any, is accepted on the next request.
func linkConfirmSessionOpensDashboard(t *testing.T, app *fiber.App, response *http.Response, cookieSecure bool) bool {
	t.Helper()
	authCookie := responseCookie(response.Cookies(), wireNameFor(t, authCookieName, cookieSecure))
	if authCookie == nil || strings.TrimSpace(authCookie.Value) == "" {
		return false
	}
	request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Cookie", cookiePair(authCookie))
	return mustAppResponse(t, app, request).StatusCode == http.StatusOK
}
