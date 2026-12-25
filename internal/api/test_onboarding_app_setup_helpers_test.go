package api

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/csrf"
	"github.com/ovumcy/ovumcy-web/internal/apideps"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"github.com/ovumcy/ovumcy-web/internal/testdb"
	"gorm.io/gorm"
)

func newOnboardingTestApp(t *testing.T) (*fiber.App, *gorm.DB) {
	t.Helper()
	return newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{})
}

func newOnboardingTestAppWithCookieSecure(t *testing.T, cookieSecure bool) (*fiber.App, *gorm.DB) {
	t.Helper()
	return newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{cookieSecure: cookieSecure})
}

func newOnboardingTestAppWithCSRF(t *testing.T) (*fiber.App, *gorm.DB) {
	t.Helper()
	return newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{enableCSRF: true})
}

func newOnboardingTestAppWithRegistrationMode(t *testing.T, registrationMode services.RegistrationMode) (*fiber.App, *gorm.DB) {
	t.Helper()
	return newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{registrationMode: registrationMode})
}

type onboardingTestAppOptions struct {
	cookieSecure     bool
	enableCSRF       bool
	registrationMode services.RegistrationMode
	oidcService      OIDCWorkflowService
	auditLogEnabled  bool
	assetVersion     string
	// rememberMeTTLDays, when non-zero, is passed to SetRememberMeTTLDays as
	// REMEMBER_ME_TTL_DAYS would be at boot.
	rememberMeTTLDays int
	// envelopeTransportErrors routes a *fiber.Error the app returns (a CSRF
	// refusal) through RespondTransportError, as the production error handler
	// does; without it the bare test app answers fiber's default text/plain.
	envelopeTransportErrors bool
	// oidcEnabled and oidcLogoutMode are the two halves of the configuration
	// the provider-logout gate reads at sign-out time. The package default
	// leaves OIDC off and the mode at its `local` default, under which a
	// stored provider-logout row composes no end-session redirect at all — so
	// a test that expects the provider hop has to name the configuration that
	// allows it (providerLogoutTestAppOptions), and a test of the switched-off
	// instance names the other one.
	oidcEnabled    bool
	oidcLogoutMode security.OIDCLogoutMode
	// bodyLimit overrides fiber's DefaultBodyLimit for this app. Zero keeps the
	// default. Body-cap regressions set a small value so the compressed payload
	// under test stays a few hundred bytes on the wire while its decoded size
	// crosses the cap.
	bodyLimit int
	// dayService replaces the day service the composition root builds, for the
	// regressions that need one of its reads to fail. It is a factory rather
	// than a value because the database is created inside the app helper, and
	// a fault-injecting repository has to wrap the real one to stay a day
	// service in every other respect.
	dayService func(database *gorm.DB) *services.DayService
	// outboundDeliveryEnabled mirrors REMINDER_SCHEDULER_ENABLED. It ships off,
	// and an app left at the default renders every readable webhook row as
	// "this instance sends no reminders" -- correct, and the reason the egress
	// matrix has to be able to turn it on to reach the states behind it.
	outboundDeliveryEnabled bool
	// calendarFeedSwitchedOff is CALENDAR_FEED_ENABLED=false. Apps under test
	// serve the feed unless they ask for this.
	calendarFeedSwitchedOff bool
	// webhookBlockPrivateAddresses mirrors the resolved
	// WEBHOOK_BLOCK_PRIVATE_ADDRESSES gate the settings ledger reports.
	webhookBlockPrivateAddresses bool
	// webhookURLPolicy is the scheme and port policy; its zero value is the
	// production default.
	webhookURLPolicy services.WebhookURLPolicy
	// webhookTestDeliverer, when set, replaces the real deliverer behind the
	// webhook test message, so no test reaches a socket.
	webhookTestDeliverer services.WebhookDeliverer
	// requestBudget, when set, is the production request deadline: a request
	// that waits for something it cannot have answers instead of hanging.
	requestBudget time.Duration
	// sessionIssuanceFault is installed as the handler's seam of the same name:
	// while it returns an error, minting a session fails the way no request can
	// make it fail. Tests arm it after signing in, so the sign-in itself works.
	sessionIssuanceFault func() error
	// recoveryCodeIssuanceFault is installed as the handler's seam of the same
	// name: while it returns an error, sealing the recovery-code reveal cookie
	// fails the way no request can make it fail.
	recoveryCodeIssuanceFault func() error
	// registerPickupTokenStoreWrap, when set, wraps the real
	// RegisterPickupTokenStore the composition root builds (dependencies.RegisterPickupTokens)
	// before it is handed to the handler. It receives the real store so
	// Issue/Peek can still delegate to it, and returns the store the handler
	// will use — for the two post-Peek Consume-stage races (a store error, a
	// concurrent redeem that already won) that a real race cannot reliably
	// reproduce in a test.
	registerPickupTokenStoreWrap func(apideps.RegisterPickupTokenStore) apideps.RegisterPickupTokenStore
	// oidcServiceFromDeps, when set, replaces the OIDC workflow service with
	// one built from the composition root's own wiring, after it ran: a test
	// that needs the real OIDCLoginService provisioning through the SAME
	// registration service the HTTP routes use (only the provider client is a
	// double) gets it here, since the database exists only inside this helper.
	oidcServiceFromDeps func(dependencies Dependencies, repositories *db.Repositories) OIDCWorkflowService
	// revokingWrites, when set, is installed around the user repository the
	// auth, settings and TOTP services write through, for the race regressions
	// that commit another write between a request's authentication and its own
	// revoking write (see revokingWriteHooks).
	revokingWrites *revokingWriteHooks
	// now is installed as the handler's clock seam; nil keeps the wall clock.
	now func() time.Time
	// totpEnrollWindow, when non-zero, replaces the totp.enroll budget's window
	// (through the same ConfigureEnrollAttempts the composition root calls), so a
	// regression can wait a spent budget out on the wall clock.
	totpEnrollWindow time.Duration
	// trustedProxies, when set, trusts those CIDRs the way cmd/ovumcy/server.go
	// trusts an operator's proxy list: X-Forwarded-For as the proxy header, and
	// the forwarded host honoured from a trusted peer.
	trustedProxies []string
	// onHandler receives the built handler, for a test that changes a setting
	// while the app is serving.
	onHandler func(*Handler)
	// postgres runs the app on a disposable Postgres instead of SQLite. The
	// test's own name must say Postgres: CI's Postgres lane selects by it.
	postgres bool
}

func newOnboardingTestAppWithOptions(t *testing.T, options onboardingTestAppOptions) (*fiber.App, *gorm.DB) {
	t.Helper()

	databasePath := filepath.Join(t.TempDir(), "ovumcy-onboarding-test.db")

	databaseConfig := db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}
	if options.postgres {
		if name, _, _ := strings.Cut(t.Name(), "/"); !strings.Contains(name, "Postgres") {
			t.Fatalf("%s runs on Postgres without Postgres in its name: test-go-rest would skip it", name)
		}
		databaseConfig = db.Config{Driver: db.DriverPostgres, PostgresURL: testdb.StartPostgresDSN(t, "ovumcy_api")}
	}
	database, err := db.OpenDatabase(databaseConfig)
	if err != nil {
		t.Fatalf("open %s: %v", databaseConfig.Driver, err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	i18nManager, err := i18n.NewManager("en")
	if err != nil {
		t.Fatalf("init i18n: %v", err)
	}

	handler, err := NewHandler(testAppSecretKey, time.UTC, i18nManager, options.cookieSecure, newTestHandlerDependencies(database, i18nManager, options))
	if err != nil {
		t.Fatalf("init handler: %v", err)
	}
	if options.assetVersion != "" {
		handler.SetAssetVersion(options.assetVersion)
	}
	if options.rememberMeTTLDays != 0 {
		if err := handler.SetRememberMeTTLDays(options.rememberMeTTLDays); err != nil {
			t.Fatalf("set remember-me lifetime: %v", err)
		}
	}
	handler.sessionIssuanceFault = options.sessionIssuanceFault
	handler.recoveryCodeIssuanceFault = options.recoveryCodeIssuanceFault
	handler.now = options.now
	if options.onHandler != nil {
		options.onHandler(handler)
	}

	appConfig := fiber.Config{BodyLimit: options.bodyLimit}
	if len(options.trustedProxies) > 0 {
		appConfig.ProxyHeader = fiber.HeaderXForwardedFor
		appConfig.TrustProxy = true
		appConfig.TrustProxyConfig = fiber.TrustProxyConfig{Proxies: options.trustedProxies}
	}
	if options.envelopeTransportErrors {
		appConfig.ErrorHandler = func(c fiber.Ctx, err error) error {
			if errors.Is(err, ErrCSRFRefused) {
				return handler.RespondCSRFRefused(c)
			}
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				return handler.RespondTransportError(c, fiberErr.Code)
			}
			return handler.RespondTransportError(c, fiber.StatusInternalServerError)
		}
	}
	app := fiber.New(appConfig)
	if options.bodyLimit > 0 {
		chooseBodyLimitFromTheHead(app, handler)
	}
	app.Use(MethodOverride(handler))
	app.Use(handler.LanguageMiddleware)
	if options.enableCSRF {
		app.Use(csrf.New(testCSRFMiddlewareConfig(options.cookieSecure, handler)))
	}
	if options.requestBudget > 0 {
		app.Use(RequestDeadlineGuard(options.requestBudget, handler))
	}
	RegisterRoutes(app, handler)
	app.Use(handler.NotFound)
	return app, database
}

// testAppSecretKey is the application secret the shared test app is wired with.
// A test that mints something keyed by SECRET_KEY outside the app (a calendar-feed
// verifier MAC, say) must use this same value, or the app will refuse what the
// test just stored.
const testAppSecretKey = "test-secret-key"

// testAuthSessionEpoch is the well-formed session epoch every test app is built
// under, and the one a test mints a hand-built token with.
const testAuthSessionEpoch = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// otherTestAuthSessionEpoch is a well-formed epoch the test apps do not hold:
// what a payload minted before a restore rotated the stored one carries.
const otherTestAuthSessionEpoch = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

// sealCookieForTestApp seals an arbitrary payload under the shared test app's
// secret, producing a cookie value the app will genuinely open. Use it to hand
// the app a well-sealed but adversarially SHAPED payload — one no production
// producer would mint — so a read-path guard can be exercised on its own.
func sealCookieForTestApp(t *testing.T, cookieName string, payload []byte) string {
	t.Helper()
	codec, err := newSecureCookieCodec([]byte(testAppSecretKey))
	if err != nil {
		t.Fatalf("init secure cookie codec: %v", err)
	}
	sealed, err := codec.seal(cookieName, payload)
	if err != nil {
		t.Fatalf("seal %s payload: %v", cookieName, err)
	}
	return sealed
}

func newTestHandlerDependencies(database *gorm.DB, i18nManager *i18n.Manager, options ...onboardingTestAppOptions) Dependencies {
	var appOptions onboardingTestAppOptions
	if len(options) > 0 {
		appOptions = options[0]
	}

	registrationMode := services.RegistrationModeOpen
	if appOptions.registrationMode != "" {
		registrationMode = appOptions.registrationMode
	}

	// Delegate to the shared composition-root wiring (internal/bootstrap), the
	// same recipe the production binary uses, so the two cannot drift. Tests pass
	// the default attempt limits, an OIDC config that is disabled unless the
	// options ask otherwise, and—unlike production—leave LogoutAttempts unset
	// to keep the auth-service default. The config always names
	// testOIDCIssuerURL and testOIDCPostLogoutRedirectURL, whatever the switch
	// says: stored provider-logout state is pinned to the configured issuer
	// origin and the provider redirect takes its return address from the
	// configuration, so both stay observable on a switched-off instance —
	// which is the state in which a stored row must NOT produce a hop.
	repositories := db.NewRepositories(database)
	dependencies := bootstrap.BuildDependencies(repositories, []byte(testAppSecretKey), i18nManager, bootstrap.Options{
		AuthSessionEpoch: testAuthSessionEpoch,
		RegistrationMode: registrationMode,
		OIDCConfig: security.OIDCConfig{
			Enabled:               appOptions.oidcEnabled,
			LogoutMode:            appOptions.oidcLogoutMode,
			IssuerURL:             testOIDCIssuerURL,
			PostLogoutRedirectURL: testOIDCPostLogoutRedirectURL,
			// The callback origin is what makes the post-logout address
			// first-party; boot requires it whenever OIDC is on.
			RedirectURL: testOIDCPostLogoutRedirectURL,
		},
		OIDCServiceOverride:          appOptions.oidcService,
		LoginAttempts:                bootstrap.AttemptLimit{Max: services.DefaultLoginAttemptsLimit, Window: services.DefaultLoginAttemptsWindow},
		RecoveryAttempts:             bootstrap.AttemptLimit{Max: services.DefaultRecoveryAttemptsLimit, Window: time.Hour},
		AuditLogEnabled:              appOptions.auditLogEnabled,
		OutboundDeliveryEnabled:      appOptions.outboundDeliveryEnabled,
		CalendarFeedEnabled:          !appOptions.calendarFeedSwitchedOff,
		WebhookBlockPrivateAddresses: appOptions.webhookBlockPrivateAddresses,
		WebhookURLPolicy:             appOptions.webhookURLPolicy,
	})
	if appOptions.dayService != nil {
		dependencies.DayService = appOptions.dayService(database)
	}
	if appOptions.webhookTestDeliverer != nil {
		dependencies.WebhookTestService = bootstrap.BuildWebhookTestService(repositories, dependencies.WebhookSettingsService, i18nManager, appOptions.webhookTestDeliverer, bootstrap.Options{
			OutboundDeliveryEnabled:      appOptions.outboundDeliveryEnabled,
			WebhookBlockPrivateAddresses: appOptions.webhookBlockPrivateAddresses,
		})
	}
	if appOptions.revokingWrites != nil {
		appOptions.revokingWrites.install(&dependencies, repositories.Users)
	}
	if appOptions.totpEnrollWindow != 0 {
		dependencies.TOTPService.ConfigureEnrollAttempts(services.DefaultTOTPEnrollAttemptsLimit, appOptions.totpEnrollWindow)
	}
	if appOptions.oidcServiceFromDeps != nil {
		dependencies.OIDCService = appOptions.oidcServiceFromDeps(dependencies, repositories)
	}
	if appOptions.registerPickupTokenStoreWrap != nil {
		dependencies.RegisterPickupTokens = appOptions.registerPickupTokenStoreWrap(dependencies.RegisterPickupTokens)
	}
	return dependencies
}

// testCSRFMiddlewareConfig mirrors csrfMiddlewareConfig (cmd/ovumcy/server.go):
// the same two Next clauses, the OIDC callback exemption scoped to POST and
// the calendar-feed skip keyed on IsCalendarFeedRequest. Nothing type-checks
// that this copy stays in sync with its source, so each clause is pinned
// separately, on THIS copy, by TestTestAppCSRFExemptionIsExactlyProductionsShape
// (calendar_feed_regressions_test.go): a mutating method at the feed route
// still 403s (kills `Next: return true` and a feed clause widened past
// GET/HEAD), and a GET at the OIDC callback still mints ovumcy_csrf (kills the
// OIDC clause losing its POST-method guard). The PRODUCTION copy's own shape —
// the exemption list, and the feed's no-cookie contract across every outcome —
// is guarded independently, on the real app, by
// cmd/ovumcy/csrf_exemption_guard_test.go and
// cmd/ovumcy/calendar_feed_no_cookie_test.go.
func testCSRFMiddlewareConfig(cookieSecure bool, handler *Handler) csrf.Config {
	return csrf.Config{
		Next: func(c fiber.Ctx) bool {
			if c.Method() == fiber.MethodPost && c.Path() == security.OIDCCallbackPath {
				return true
			}
			return IsCalendarFeedRequest(c.Method(), c.Path())
		},
		CookieName:     CSRFCookieWireName(cookieSecure),
		CookieSameSite: "Lax",
		CookieHTTPOnly: true,
		CookieSecure:   cookieSecure,
		IdleTimeout:    time.Hour,
		KeyGenerator:   NewCSRFToken,
		Extractor:      CSRFTokenExtractor(),
		ErrorHandler: func(c fiber.Ctx, err error) error {
			handler.LogSecurityEvent(c, "csrf", "denied", SecurityEventField{
				Key:   "reason",
				Value: CSRFFailureReason(err),
			})
			return ErrCSRFRefused
		},
	}
}

// testConfigNoTimeout restores fiber v2's app.Test(req, -1) "no timeout"
// semantics: v3's default TestConfig times out after 1s, which bcrypt-heavy
// auth tests exceed under coverage instrumentation.
var testConfigNoTimeout = fiber.TestConfig{Timeout: 0, FailOnTimeout: false}
