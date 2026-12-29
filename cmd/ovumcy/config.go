package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

var (
	utf8BOM    = []byte{0xEF, 0xBB, 0xBF}
	utf16LEBOM = []byte{0xFF, 0xFE}
	utf16BEBOM = []byte{0xFE, 0xFF}
)

type runtimeConfig struct {
	Location         *time.Location
	SecretKey        string
	DatabaseConfig   db.Config
	Port             string
	ListenAddress    string
	DefaultLanguage  string
	RegistrationMode services.RegistrationMode
	CookieSecure     bool
	// CookieSecureUnset: CookieSecure is the default, not a value the operator
	// wrote. Startup says so, because a plain-HTTP server cannot sign anyone in.
	CookieSecureUnset bool
	// SecretKeyAllowWeak is SECRET_KEY_ALLOW_WEAK: a new server starts under a
	// weak key instead of being refused. An unusable value refuses the boot.
	SecretKeyAllowWeak bool
	// SecretKeyPrevious is SECRET_KEY_PREVIOUS or the file it names: it reads
	// stored fields not yet re-encrypted. Empty when neither is set.
	SecretKeyPrevious string
	HSTSEnabled       bool
	OIDC              security.OIDCConfig
	RateLimits        rateLimitSettings
	Proxy             proxySettings
	AuditLogEnabled   bool
	// RequestHeadersMaxBytes is REQUEST_HEADERS_MAX_BYTES: the largest request
	// head the server reads. An unusable value refuses the boot.
	RequestHeadersMaxBytes int
	// MaxOpenConnections is MAX_OPEN_CONNECTIONS: how many client connections
	// the server holds at once. An unusable value refuses the boot.
	MaxOpenConnections int
	// RememberMeTTLDays is REMEMBER_ME_TTL_DAYS: how long a remember-me sign-in
	// lasts. A set value that is not a day count in range refuses the boot.
	RememberMeTTLDays int
	// SessionIdleTimeout and RememberMeIdleTimeout are how long an ordinary and a
	// remembered session may go unused; 0 turns the limit off. An unusable value
	// refuses the boot.
	SessionIdleTimeout    time.Duration
	RememberMeIdleTimeout time.Duration
	// TOTPAcceptNextCode is TOTP_ACCEPT_NEXT_CODE and RequireTOTP is
	// REQUIRE_TOTP, both off by default. An unusable value refuses the boot:
	// a mistyped requirement must not run as no requirement.
	TOTPAcceptNextCode bool
	RequireTOTP        bool
	// PublicBaseURL is PUBLIC_BASE_URL, validated by api.ParsePublicBaseURL:
	// the origin the calendar-feed subscribe URL is built from. Empty reveals
	// the path without a host. A malformed value refuses the boot.
	PublicBaseURL string
	// CalendarFeedChoice is CALENDAR_FEED_ENABLED, nil when unset. main settles
	// it against the database into CalendarFeedServed, which starts false.
	CalendarFeedChoice *bool
	CalendarFeedServed bool
	// CalendarFeedFencePath is CALENDAR_FEED_FENCE_PATH: the file the boot-time
	// restore fence keeps its non-rollbackable half in. It has to live OUTSIDE
	// whatever a database backup captures — that is the whole mechanism — so it
	// is an operator-supplied path rather than one the app derives: only the
	// operator knows which of their mounts their backups skip. Empty (the
	// default for a bare binary; the image sets it) means no fence, which fails
	// closed: every armed calendar feed is disarmed on every boot.
	CalendarFeedFencePath string
	// CalendarFeedFenceOptOut is CALENDAR_FEED_FENCE_OPTOUT. From v2.0 a boot
	// with no usable fence is refused (WEB-399), because without one a restore
	// can revive signed-out sessions, replaced passwords, removed authenticators,
	// unlinked SSO identities and removed webhook endpoints. Setting it accepts
	// that residual: the instance boots, disarms feeds on every start and warns,
	// but revokes none of them on a restore it cannot see.
	CalendarFeedFenceOptOut bool
	// CalendarFeedFenceRequireMount is CALENDAR_FEED_FENCE_REQUIRE_MOUNT, which
	// the container image sets: the fence directory must then be a mounted
	// volume, not the container's writable layer, or the boot is refused like
	// any other unusable fence (WEB-506). Unset — a bare binary — changes
	// nothing.
	CalendarFeedFenceRequireMount bool
	// WebhookBlockPrivate mirrors the WEBHOOK_BLOCK_PRIVATE_ADDRESSES egress gate
	// the notify CLI reads (resolveWebhookBlockPrivate), so the built-in
	// scheduler wires the same deliverer hardening.
	WebhookBlockPrivate bool
	// WebhookURLPolicy is which scheme and port a webhook address may use.
	WebhookURLPolicy  services.WebhookURLPolicy
	ReminderScheduler reminderSchedulerSettings
}

// reminderSchedulerSettings configures the optional built-in reminder scheduler
// (issue #125). Enabled is DEFAULT FALSE: the always-on outbound component ships
// off and is opted into explicitly via REMINDER_SCHEDULER_ENABLED. Hour is the
// LOCAL hour-of-day (0-23) the daily pass runs at (REMINDER_SCHEDULER_HOUR,
// default 9); the scheduler reuses config.Location, there is no separate
// reminder timezone.
type reminderSchedulerSettings struct {
	Enabled bool
	Hour    int
}

// Every RATE_LIMIT_* setting has a ceiling as well as a floor: a value above it
// falls back to the default (logged at boot) instead of widening the budget,
// so an oversized max or a stray zero cannot switch a limiter off. A window is
// held to [1s, 24h]: a unit slip there (15s for 15m) still widens a
// non-credential budget. A credential window is held to [1m, 24h]: seconds
// is not a budget worth the name on the endpoints that guard a password, a
// recovery token or a TOTP code. A refused credential window takes its MAX
// down to the default with it, as a pair above the rate does. On the
// credential endpoints the pair is also held to a per-minute rate
// (getCredentialRateLimit), which is what stops a unit slip from widening
// them and the per-account login budget with them. The ceilings
// are sized to what a self-hosted instance behind one address can need, not to
// what the process could survive; the load-bearing cost on the credential
// endpoints stays the bcrypt compare each request pays (cost 12, ~250 ms of
// CPU), which these caps bound the rate of rather than replace.
const (
	rateLimitWindowFloor   = time.Second
	rateLimitWindowCeiling = 24 * time.Hour
	// The five credential windows (login, registration, forgot-password, the
	// 2FA challenge, the password-reset redeem) start here instead of at
	// rateLimitWindowFloor; every other window keeps the one-second floor.
	rateLimitCredentialWindowFloor = time.Minute
	// Login, registration and password-reset requests each cost a bcrypt
	// compare or hash; the per-account login and recovery budgets read the
	// same numbers. 100 in a window is already a dozen times the default.
	rateLimitCredentialMaxCeiling = 100
	// The count ceiling above does not bound the RATE: 100 over a one-second
	// window is 6000 bcrypt compares a minute from one address. Each
	// credential pair is therefore also held to this many requests per minute
	// (max/window), about half a bcrypt a second. The credential window floor
	// keeps the window from being that short; this check is what holds a count
	// of 100 to a window of at least 200s.
	rateLimitCredentialPerMinuteCeiling = 30
	// Logout is one storage write per request; the per-IP row stays wide
	// enough for a household behind one address, the per-account budget
	// never needs more than a handful.
	rateLimitLogoutMaxCeiling        = 600
	rateLimitLogoutAccountMaxCeiling = 200
	// Authenticated API reads are cheap; ten times the default covers an
	// HTMX-heavy session without becoming no limit at all.
	rateLimitAPIMaxCeiling = 3000
	// The feed is the cookieless surface with no other cap; a calendar client
	// polls every 15-60 minutes, so two requests a second is far beyond any
	// fleet of devices behind one address.
	rateLimitCalendarFeedMaxCeiling = 120
	// GET /calendar builds the month grid plus its projected cycles
	// (BuildCalendarDayStates / appendPredictedCycles); its own upper-bound
	// clamp and iteration cap (services.CalendarMaximumNavigableMonth,
	// maxProjectedCyclesInGrid — WEB-14 SEC-H5) already hold that cost to a
	// small, request-size-independent constant, so this budget sits with the
	// other authenticated reads rather than the cheap-request /api default: ten
	// times the default covers an HTMX-heavy session without being no limit.
	rateLimitCalendarMaxCeiling = 3000
)

func getRateLimitMax(key string, fallback int, ceiling int) int {
	return getEnvIntInRange(key, fallback, 1, ceiling)
}

func getRateLimitWindow(key string, fallback time.Duration) time.Duration {
	return getEnvDurationInRange(key, fallback, rateLimitWindowFloor, rateLimitWindowCeiling)
}

// credentialRateWithinCeiling holds a credential pair to
// rateLimitCredentialPerMinuteCeiling, compared in integers so no rounding can
// admit a pair a hair above it.
func credentialRateWithinCeiling(maxRequests int, window time.Duration) bool {
	return time.Duration(maxRequests)*time.Minute <= rateLimitCredentialPerMinuteCeiling*window
}

// getCredentialRateLimit reads the MAX/WINDOW pair of a credential endpoint
// (login, registration, password reset, the 2FA challenge, the password-reset
// redeem): each half is bounded on its own, then the pair is held to the
// per-minute rate ceiling. A pair above it, or a refused window (below the
// one-minute floor, above a day, unparseable), falls back to BOTH defaults,
// logged — keeping either half would leave a rate the operator never chose. It
// is the only reader of the credential count ceiling and the only place the
// ten LOGIN, REGISTER, FORGOT_PASSWORD, TOTP_CHALLENGE and
// PASSWORD_RESET_REDEEM keys are named as literals; a key assembled at run
// time is not held to that.
func getCredentialRateLimit(maxKey, windowKey string, fallbackMax int, fallbackWindow time.Duration) (int, time.Duration) {
	maxRequests := getRateLimitMax(maxKey, fallbackMax, rateLimitCredentialMaxCeiling)
	window, windowOK := lookupEnvDurationInRange(windowKey, fallbackWindow, rateLimitCredentialWindowFloor, rateLimitWindowCeiling)
	if !windowOK {
		log.Printf("%s is dropped with the refused %s, using fallbacks %d and %s",
			maxKey, windowKey, fallbackMax, fallbackWindow) // #nosec G706 -- operator-managed startup configuration read once at boot, never from a request.
		return fallbackMax, fallbackWindow
	}
	if credentialRateWithinCeiling(maxRequests, window) {
		return maxRequests, window
	}
	log.Printf("invalid %s=%d with %s=%s: a credential endpoint allows at most %d requests per minute (for example %s=100 with %s=200s), using fallbacks %d and %s",
		maxKey, maxRequests, windowKey, window, rateLimitCredentialPerMinuteCeiling, maxKey, windowKey, fallbackMax, fallbackWindow) // #nosec G706 -- operator-managed startup configuration read once at boot, never from a request.
	return fallbackMax, fallbackWindow
}

type rateLimitSettings struct {
	LoginMax             int
	LoginWindow          time.Duration
	ForgotPasswordMax    int
	ForgotPasswordWindow time.Duration
	RegisterMax          int
	RegisterWindow       time.Duration
	// TOTPChallengeMax/TOTPChallengeWindow and PasswordResetRedeemMax/Window
	// (WEB-70) are the edge rows for the two credential-verifying routes that
	// used to draw on the /api catch-all alone: the 2FA login challenge and the
	// password-reset redeem. Read through getCredentialRateLimit like the three
	// pairs above, so they share the same count ceiling and per-minute rate.
	TOTPChallengeMax          int
	TOTPChallengeWindow       time.Duration
	PasswordResetRedeemMax    int
	PasswordResetRedeemWindow time.Duration
	// LogoutMax/LogoutWindow size the per-IP edge limiter in front of
	// DELETE /api/v1/sessions/current. LogoutAccountMax/LogoutAccountWindow
	// size the per-account, identity-keyed budget AuthService enforces behind
	// it. They are deliberately separate pairs: one bounds requests from an
	// address, the other bounds failures against one account, and a household
	// instance behind one address needs the first wide while the second stays
	// tight. Wiring both from one pair — which is what shipped until this split
	// — silently ran the account budget at the per-IP number.
	LogoutMax           int
	LogoutWindow        time.Duration
	LogoutAccountMax    int
	LogoutAccountWindow time.Duration
	APIMax              int
	APIWindow           time.Duration
	// CalendarFeed is deliberately NOT the API budget. The feed is a cookieless
	// unauthenticated endpoint and this is the only cap on it; it was sized when
	// every well-formed request cost a bcrypt compare, and since migration 032
	// moved verification (and its timing equalization) to a keyed MAC it bounds
	// only the residual bcrypt of a row minted before that. A calendar client
	// polls once per refresh interval, so a small budget is generous. See
	// docs/security/auth-policy-and-rate-limits.md.
	CalendarFeedMax    int
	CalendarFeedWindow time.Duration
	// Calendar is the authenticated GET /calendar page's own budget — outside
	// /api, so the APIMax limiter above never reaches it. Keyed the same way as
	// the sibling authenticated routes (see the keyGen call at this limiter's
	// mount point in server.go). See docs/security/auth-policy-and-rate-limits.md.
	CalendarMax    int
	CalendarWindow time.Duration
}

type proxySettings struct {
	Enabled        bool
	Header         string
	TrustedProxies []string
}

// maxSecretKeyFileBytes caps the SECRET_KEY_FILE read (see resolveSecretKey).
const maxSecretKeyFileBytes int64 = 8 << 10

// maxDatabaseURLFileBytes caps the DATABASE_URL_FILE read (see
// resolveDatabaseConfig). A Postgres DSN with a long password and several
// query parameters comfortably fits well under this.
const maxDatabaseURLFileBytes int64 = 8 << 10

// maxOIDCClientSecretFileBytes caps the OIDC_CLIENT_SECRET_FILE read (see
// resolveOIDCConfig).
const maxOIDCClientSecretFileBytes int64 = 8 << 10

// codecov:ignore:start -- main() composition-root wiring: fatal-exits on an
// invalid runtime config at boot. loadRuntimeConfig (the resolution logic) is
// unit-tested directly; the log.Fatal path cannot run under `go test`.
func mustLoadRuntimeConfig(location *time.Location) runtimeConfig {
	config, err := loadRuntimeConfig(location)
	if err != nil {
		log.Fatal(logsafe.BootError(err))
	}
	return config
}

// codecov:ignore:end

func loadRuntimeConfig(location *time.Location) (runtimeConfig, error) {
	secretKey, err := resolveSecretKey()
	if err != nil {
		return runtimeConfig{}, fmt.Errorf("invalid SECRET_KEY: %w", err)
	}
	secretKeyPrevious, err := resolvePreviousSecretKey(secretKey)
	if err != nil {
		return runtimeConfig{}, fmt.Errorf("invalid %s: %w", previousSecretKeyEnv, err)
	}
	secretKeyAllowWeak, err := getEnvBoolStrict(secretKeyAllowWeakEnv, false)
	if err != nil {
		return runtimeConfig{}, err
	}

	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return runtimeConfig{}, fmt.Errorf("invalid database config: %w", err)
	}

	port, err := resolvePort()
	if err != nil {
		return runtimeConfig{}, fmt.Errorf("invalid PORT: %w", err)
	}

	listenAddress, err := resolveListenAddress()
	if err != nil {
		return runtimeConfig{}, fmt.Errorf("invalid LISTEN_ADDRESS: %w", err)
	}

	proxy, err := resolveProxySettings()
	if err != nil {
		return runtimeConfig{}, err
	}

	registrationMode, err := resolveRegistrationMode()
	if err != nil {
		return runtimeConfig{}, err
	}

	cookieSecure, cookieSecureSet, err := resolveCookieSecure()
	if err != nil {
		return runtimeConfig{}, err
	}
	// HSTS follows a COOKIE_SECURE=true the operator wrote, never the default:
	// the header pins every port of the host name to HTTPS for a year, so an
	// upgrade must not send it unasked. HSTS_ENABLED overrides either way.
	hstsEnabled, err := getEnvBoolStrict("HSTS_ENABLED", cookieSecure && cookieSecureSet)
	if err != nil {
		return runtimeConfig{}, err
	}
	webhookBlockPrivate, err := resolveWebhookBlockPrivate(registrationMode)
	if err != nil {
		return runtimeConfig{}, err
	}
	webhookURLPolicy, err := resolveWebhookURLPolicy()
	if err != nil {
		return runtimeConfig{}, err
	}
	// Strict for the same reason as the toggles above: the fallback is the
	// posture the operator was trying to leave. AUDIT_LOG_ENABLED=ture used to
	// start without the audit stream an incident investigation had switched on,
	// and the only trace of it was one line in the boot log.
	auditLogEnabled, err := getEnvBoolStrict("AUDIT_LOG_ENABLED", false)
	if err != nil {
		return runtimeConfig{}, err
	}
	requestHeadersMaxBytes, err := getEnvIntInRangeStrict("REQUEST_HEADERS_MAX_BYTES", requestHeadersMaxBytesDefault, requestHeadersMaxBytesMin, requestHeadersMaxBytesMax)
	if err != nil {
		return runtimeConfig{}, err
	}
	maxOpenConnections, err := getEnvIntInRangeStrict("MAX_OPEN_CONNECTIONS", maxOpenConnectionsDefault, maxOpenConnectionsMin, maxOpenConnectionsMax)
	if err != nil {
		return runtimeConfig{}, err
	}
	// Strict as well: a fallback would hand an operator who mistyped a shorter
	// lifetime (REMEMBER_ME_TTL_DAYS=7, =14d) the 30-day default instead.
	rememberMeTTLDays, err := getEnvIntInRangeStrict("REMEMBER_ME_TTL_DAYS", api.RememberMeTTLDaysDefault, api.RememberMeTTLDaysMin, api.RememberMeTTLDaysMax)
	if err != nil {
		return runtimeConfig{}, err
	}
	sessionIdleTimeout, err := getEnvTimeoutStrict("SESSION_IDLE_TIMEOUT", services.DefaultSessionIdleTimeout, api.SessionIdleTimeoutMin, api.SessionIdleTimeoutMax)
	if err != nil {
		return runtimeConfig{}, err
	}
	rememberMeIdleTimeout, err := getEnvTimeoutStrict("REMEMBER_ME_IDLE_TIMEOUT", services.DefaultRememberedSessionIdleTimeout, api.SessionIdleTimeoutMin, api.RememberMeIdleTimeoutMax)
	if err != nil {
		return runtimeConfig{}, err
	}
	totpAcceptNextCode, err := getEnvBoolStrict("TOTP_ACCEPT_NEXT_CODE", false)
	if err != nil {
		return runtimeConfig{}, err
	}
	requireTOTP, err := getEnvBoolStrict("REQUIRE_TOTP", false)
	if err != nil {
		return runtimeConfig{}, err
	}
	publicBaseURL, err := api.ParsePublicBaseURL(getEnv("PUBLIC_BASE_URL", ""))
	if err != nil {
		return runtimeConfig{}, err
	}
	// The origin carries the feed's bearer token: on an HTTPS instance an
	// http:// origin would hand it to calendar clients in cleartext.
	if cookieSecure && strings.HasPrefix(publicBaseURL, "http://") {
		if cookieSecureSet {
			return runtimeConfig{}, fmt.Errorf("PUBLIC_BASE_URL %q is http:// while COOKIE_SECURE is on; use the https:// origin", publicBaseURL)
		}
		return runtimeConfig{}, fmt.Errorf("PUBLIC_BASE_URL %q is http:// while COOKIE_SECURE is unset, which means on; use the https:// origin, or set COOKIE_SECURE=false if this server is opened over plain HTTP", publicBaseURL)
	}
	oidcConfig, err := resolveOIDCConfig(cookieSecure, registrationMode)
	if err != nil {
		return runtimeConfig{}, err
	}

	calendarFeedChoice, err := resolveCalendarFeedChoice()
	if err != nil {
		return runtimeConfig{}, err
	}
	calendarFeedFencePath, err := resolveCalendarFeedFencePath()
	if err != nil {
		return runtimeConfig{}, err
	}
	// Strict: a typo must not turn a refused boot into an accepted residual.
	calendarFeedFenceOptOut, err := getEnvBoolStrict(calendarFeedFenceOptOutEnv, false)
	if err != nil {
		return runtimeConfig{}, err
	}
	// Strict: a typo would silently drop the image's mount check.
	calendarFeedFenceRequireMount, err := getEnvBoolStrict(security.CalendarFeedFenceRequireMountEnv, false)
	if err != nil {
		return runtimeConfig{}, err
	}

	loginMax, loginWindow := getCredentialRateLimit("RATE_LIMIT_LOGIN_MAX", "RATE_LIMIT_LOGIN_WINDOW", 8, 15*time.Minute)
	registerMax, registerWindow := getCredentialRateLimit("RATE_LIMIT_REGISTER_MAX", "RATE_LIMIT_REGISTER_WINDOW", 8, 15*time.Minute)
	forgotPasswordMax, forgotPasswordWindow := getCredentialRateLimit("RATE_LIMIT_FORGOT_PASSWORD_MAX", "RATE_LIMIT_FORGOT_PASSWORD_WINDOW", 8, time.Hour)
	// WEB-70: the 2FA challenge and the password-reset redeem each verify a
	// credential and sat under the /api catch-all alone, with no edge row of
	// their own. Neither pays the login/register/forgot-password CPU-cost shape
	// (a bcrypt compare on every well-formed request): the 2FA challenge checks
	// a TOTP code and pays no bcrypt at all, and the redeem first runs
	// ResolveUserByResetToken (an HMAC JWT parse plus fingerprint/session-version
	// checks) — only a request carrying a valid token reaches
	// ResetPasswordAndRotateRecoveryCodeCAS, where the new password is hashed.
	// The ceiling here instead bounds credential guessing directly — TOTP codes
	// on one route, reset tokens on the other. Only the 2FA challenge has a
	// service-level attempt budget behind it (the per-account, per-client
	// "totp" budget, checked in the handler); the redeem has none, so the edge
	// ceiling is its only guess bound. Same mechanism, same ceiling as the three pairs
	// above; sized like the login pair rather than forgot-password's 1-hour
	// window, since both are a continuation of an already-started flow.
	totpChallengeMax, totpChallengeWindow := getCredentialRateLimit("RATE_LIMIT_TOTP_CHALLENGE_MAX", "RATE_LIMIT_TOTP_CHALLENGE_WINDOW", 8, 15*time.Minute)
	passwordResetRedeemMax, passwordResetRedeemWindow := getCredentialRateLimit("RATE_LIMIT_PASSWORD_RESET_REDEEM_MAX", "RATE_LIMIT_PASSWORD_RESET_REDEEM_WINDOW", 8, 15*time.Minute)

	return runtimeConfig{
		Location:                      location,
		SecretKey:                     secretKey,
		SecretKeyPrevious:             secretKeyPrevious,
		DatabaseConfig:                databaseConfig,
		Port:                          port,
		ListenAddress:                 listenAddress,
		DefaultLanguage:               getEnv("DEFAULT_LANGUAGE", "en"),
		CalendarFeedFencePath:         calendarFeedFencePath,
		CalendarFeedFenceOptOut:       calendarFeedFenceOptOut,
		CalendarFeedFenceRequireMount: calendarFeedFenceRequireMount,
		RegistrationMode:              registrationMode,
		CookieSecure:                  cookieSecure,
		CookieSecureUnset:             !cookieSecureSet,
		HSTSEnabled:                   hstsEnabled,
		OIDC:                          oidcConfig,
		RateLimits: rateLimitSettings{
			LoginMax:                  loginMax,
			LoginWindow:               loginWindow,
			RegisterMax:               registerMax,
			RegisterWindow:            registerWindow,
			ForgotPasswordMax:         forgotPasswordMax,
			ForgotPasswordWindow:      forgotPasswordWindow,
			TOTPChallengeMax:          totpChallengeMax,
			TOTPChallengeWindow:       totpChallengeWindow,
			PasswordResetRedeemMax:    passwordResetRedeemMax,
			PasswordResetRedeemWindow: passwordResetRedeemWindow,
			LogoutMax:                 getRateLimitMax("RATE_LIMIT_LOGOUT_MAX", 60, rateLimitLogoutMaxCeiling),
			LogoutWindow:              getRateLimitWindow("RATE_LIMIT_LOGOUT_WINDOW", 15*time.Minute),
			// Defaulted from the service constants so the documented account
			// budget and the code cannot drift apart.
			LogoutAccountMax:    getRateLimitMax("RATE_LIMIT_LOGOUT_ACCOUNT_MAX", services.DefaultLogoutAttemptsLimit, rateLimitLogoutAccountMaxCeiling),
			LogoutAccountWindow: getRateLimitWindow("RATE_LIMIT_LOGOUT_ACCOUNT_WINDOW", services.DefaultLogoutAttemptsWindow),
			APIMax:              getRateLimitMax("RATE_LIMIT_API_MAX", 300, rateLimitAPIMaxCeiling),
			APIWindow:           getRateLimitWindow("RATE_LIMIT_API_WINDOW", time.Minute),
			CalendarFeedMax:     getRateLimitMax("RATE_LIMIT_CALENDAR_FEED_MAX", 20, rateLimitCalendarFeedMaxCeiling),
			CalendarFeedWindow:  getRateLimitWindow("RATE_LIMIT_CALENDAR_FEED_WINDOW", time.Minute),
			CalendarMax:         getRateLimitMax("RATE_LIMIT_CALENDAR_MAX", 300, rateLimitCalendarMaxCeiling),
			CalendarWindow:      getRateLimitWindow("RATE_LIMIT_CALENDAR_WINDOW", time.Minute),
		},
		Proxy:                  proxy,
		AuditLogEnabled:        auditLogEnabled,
		RequestHeadersMaxBytes: requestHeadersMaxBytes,
		MaxOpenConnections:     maxOpenConnections,
		SecretKeyAllowWeak:     secretKeyAllowWeak,
		RememberMeTTLDays:      rememberMeTTLDays,
		SessionIdleTimeout:     sessionIdleTimeout,
		RememberMeIdleTimeout:  rememberMeIdleTimeout,
		TOTPAcceptNextCode:     totpAcceptNextCode,
		RequireTOTP:            requireTOTP,
		PublicBaseURL:          publicBaseURL,
		CalendarFeedChoice:     calendarFeedChoice,
		WebhookBlockPrivate:    webhookBlockPrivate,
		WebhookURLPolicy:       webhookURLPolicy,
		ReminderScheduler: reminderSchedulerSettings{
			Enabled: getEnvBool("REMINDER_SCHEDULER_ENABLED", false),
			// getEnvInt rejects values <1, so hour 0 (valid) would be lost; use a
			// dedicated range helper that accepts the full 0-23 clock.
			Hour: getEnvIntInRange("REMINDER_SCHEDULER_HOUR", 9, 0, 23),
		},
	}, nil
}

func resolveRegistrationMode() (services.RegistrationMode, error) {
	mode, err := services.ParseRegistrationMode(getEnv("REGISTRATION_MODE", ""))
	if err != nil {
		return "", err
	}
	return mode, nil
}

// resolveCookieSecure reads COOKIE_SECURE, on unless the operator turns it off.
// set reports whether the operator wrote a value.
func resolveCookieSecure() (secure bool, set bool, err error) {
	secure, err = getEnvBoolStrict("COOKIE_SECURE", true)
	return secure, strings.TrimSpace(os.Getenv("COOKIE_SECURE")) != "", err
}

// resolveWebhookBlockPrivate reads WEBHOOK_BLOCK_PRIVATE_ADDRESSES as a
// tri-state. Unset follows the registration mode: on under open registration,
// where strangers hold accounts and an unguarded webhook is a blind probe into
// the operator's network, and under first-owner, the unset mode, so an upgrade
// that moved an install from open to first-owner kept its guard; off under
// closed, where household owners legitimately target LAN ntfy / Home
// Assistant. An explicit value always wins.
// The server boot and the notify CLI both read it here, so the two delivery
// paths cannot land on different postures for one env file.
func resolveWebhookBlockPrivate(mode services.RegistrationMode) (bool, error) {
	return getEnvBoolStrict("WEBHOOK_BLOCK_PRIVATE_ADDRESSES", mode != services.RegistrationModeClosed)
}

// resolveWebhookURLPolicy reads WEBHOOK_ALLOW_HTTP and WEBHOOK_ALLOWED_PORTS.
// The server, `notify` and `webhook set` all read them here.
func resolveWebhookURLPolicy() (services.WebhookURLPolicy, error) {
	allowHTTP, err := getEnvBoolStrict("WEBHOOK_ALLOW_HTTP", false)
	if err != nil {
		return services.WebhookURLPolicy{}, err
	}
	value := os.Getenv("WEBHOOK_ALLOWED_PORTS")
	policy, err := services.ParseWebhookAllowedPorts(services.WebhookURLPolicy{AllowHTTP: allowHTTP}, value)
	if err != nil {
		return services.WebhookURLPolicy{}, fmt.Errorf("invalid WEBHOOK_ALLOWED_PORTS=%q: %w", value, err)
	}
	return policy, nil
}

// resolveCalendarFeedFencePath reads CALENDAR_FEED_FENCE_PATH for the boot-time
// restore fence.
//
// No default: an unset value must reach the fence as "not configured" so it
// fails closed. A default path would guess at a mount the operator never made
// and turn a loud refusal into a fence that silently vanishes.
//
// A relative path refuses the boot instead, because this server is not the only
// process that opens that file: `ovumcy users delete` and a forced `ovumcy
// reset-password` confirm and advance the SAME fence before removing an owner's
// calendar feed, and each resolves a relative path against its own working
// directory rather than this one's. Taken verbatim it would give the server a
// fence that works and every operator removal a refusal whose documented remedy
// — point the server at this path — is already satisfied. Refusing is deliberately
// not "treat it as unconfigured": that would disarm every armed feed on each
// start, which is worse than what a relative path does today.
func resolveCalendarFeedFencePath() (string, error) {
	fencePath := strings.TrimSpace(os.Getenv(security.CalendarFeedFencePathEnv))
	if fencePath != "" && !security.CalendarFeedFencePathRooted(fencePath) {
		return "", fmt.Errorf("invalid %s=%q: the operator CLI resolves a relative fence path against its own working directory, not the server's, and refuses it, so give an absolute path (for example /app/fence/calendar-feed.fence)",
			security.CalendarFeedFencePathEnv, fencePath)
	}
	return fencePath, nil
}

// resolveOIDCConfig resolves the client secret only when OIDC is enabled. A
// disabled instance never consumes it, so a stale or unreadable
// OIDC_CLIENT_SECRET_FILE left in its env is not read and does not block the
// boot — the same rule DATABASE_URL_FILE follows on a sqlite instance. Once
// enabled, today's rule stands unchanged: OIDC_CLIENT_SECRET wins when both are
// set, and a file that is the only source and cannot be read refuses the boot.
//
// OIDC_ENABLED is strict: it gates Validate, so a typo that fell back to off
// would skip every OIDC check while OIDC_LOGIN_MODE=oidc_only stopped applying
// — password sign-in and open registration would come back on, silently.
func resolveOIDCConfig(cookieSecure bool, registrationMode services.RegistrationMode) (security.OIDCConfig, error) {
	enabled, err := getEnvBoolStrict("OIDC_ENABLED", false)
	if err != nil {
		return security.OIDCConfig{}, err
	}

	clientSecret := ""
	if enabled {
		clientSecret, err = resolveSecretFromEnvOrFile("OIDC_CLIENT_SECRET", "OIDC_CLIENT_SECRET_FILE", maxOIDCClientSecretFileBytes)
		if err != nil {
			return security.OIDCConfig{}, err
		}
	}

	config := security.OIDCConfig{
		Enabled:                     enabled,
		IssuerURL:                   getEnv("OIDC_ISSUER_URL", ""),
		ClientID:                    getEnv("OIDC_CLIENT_ID", ""),
		ClientSecret:                clientSecret,
		RedirectURL:                 getEnv("OIDC_REDIRECT_URL", ""),
		CAFile:                      getEnv("OIDC_CA_FILE", ""),
		AutoProvision:               getEnvBool("OIDC_AUTO_PROVISION", false),
		LoginMode:                   security.OIDCLoginMode(getEnv("OIDC_LOGIN_MODE", string(security.OIDCLoginModeHybrid))),
		LogoutMode:                  security.OIDCLogoutMode(getEnv("OIDC_LOGOUT_MODE", string(security.OIDCLogoutModeLocal))),
		ResponseMode:                security.OIDCResponseMode(getEnv("OIDC_RESPONSE_MODE", string(security.OIDCResponseModeFormPost))),
		PostLogoutRedirectURL:       getEnv("OIDC_POST_LOGOUT_REDIRECT_URL", ""),
		AutoProvisionAllowedDomains: parseCSV(getEnv("OIDC_AUTO_PROVISION_ALLOWED_DOMAINS", "")),
		AllowedExtraAudiences:       parseCSV(getEnv("OIDC_ALLOWED_EXTRA_AUDIENCES", "")),
	}
	if err := config.Validate(cookieSecure, registrationMode == services.RegistrationModeOpen); err != nil {
		return security.OIDCConfig{}, err
	}
	return config, nil
}

func resolveProxySettings() (proxySettings, error) {
	enabled, err := getEnvBoolStrict("TRUST_PROXY_ENABLED", false)
	if err != nil {
		return proxySettings{}, err
	}

	settings := proxySettings{
		Enabled:        enabled,
		Header:         strings.TrimSpace(getEnv("PROXY_HEADER", fiber.HeaderXForwardedFor)),
		TrustedProxies: parseCSV(getEnv("TRUSTED_PROXIES", "127.0.0.1,::1")),
	}

	if !settings.Enabled {
		return settings, nil
	}
	if settings.Header == "" {
		settings.Header = fiber.HeaderXForwardedFor
	}
	if len(settings.TrustedProxies) == 0 {
		return proxySettings{}, fmt.Errorf("TRUST_PROXY_ENABLED=true requires at least one TRUSTED_PROXIES entry")
	}
	if err := validateTrustedProxies(settings.TrustedProxies); err != nil {
		return proxySettings{}, err
	}
	return settings, nil
}

// validateTrustedProxies refuses a TRUSTED_PROXIES entry the trust boundary
// could never use, so the boot fails loudly instead of running on a smaller
// trusted set than the operator wrote.
//
// The rules are the ones newTrustedProxyMatcher (and fiber's own
// handleTrustedProxy) apply: an entry containing "/" is a CIDR range, anything
// else is matched by exact net.IP string — hence the canonical-spelling check,
// since "2001:DB8::1" parses fine yet never equals the "2001:db8::1" the
// matcher looks up. An entry that fails either rule used to be dropped (bad
// CIDR) or stored where nothing can match it (everything else): the proxy then
// stayed untrusted, every client behind it fell back to the socket peer and
// shared one rate-limit bucket, while the startup banner counted the raw CSV
// and reported the typo as configured.
//
// A repeated IP is refused for the same reason though both spellings are well
// formed: the matcher keys its exact set by the entry and collapses the pair
// into one, so the banner would count a trusted proxy the matcher does not
// hold — the same lie the typo told, minted by a copy-paste instead. A repeated
// CIDR is left alone: ranges are appended to a slice, so both copies survive
// and the two counts still agree.
func validateTrustedProxies(entries []string) error {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if strings.Contains(entry, "/") {
			if _, _, err := net.ParseCIDR(entry); err != nil {
				return fmt.Errorf("invalid TRUSTED_PROXIES entry %q: not a CIDR range (for example 10.0.0.0/8)", entry)
			}
			continue
		}
		parsed := net.ParseIP(entry)
		if parsed == nil {
			return fmt.Errorf("invalid TRUSTED_PROXIES entry %q: not an IP address or CIDR range", entry)
		}
		if canonical := parsed.String(); canonical != entry {
			return fmt.Errorf("invalid TRUSTED_PROXIES entry %q: an IP is matched literally, so it must be written in canonical form (%q)", entry, canonical)
		}
		if _, duplicate := seen[entry]; duplicate {
			return fmt.Errorf("invalid TRUSTED_PROXIES entry %q: listed more than once", entry)
		}
		seen[entry] = struct{}{}
	}
	return nil
}

func resolveDatabaseConfig() (db.Config, error) {
	driver := db.Driver(strings.ToLower(strings.TrimSpace(getEnv("DB_DRIVER", string(db.DriverSQLite)))))
	config := db.Config{
		Driver:     driver,
		SQLitePath: getEnv("DB_PATH", filepath.Join("data", "ovumcy.db")),
	}

	// Only resolve DATABASE_URL/DATABASE_URL_FILE when the driver actually
	// consumes it. The old plain os.Getenv("DATABASE_URL") read could never
	// fail; resolving through the bounded-file helper CAN fail (unreadable
	// file, directory path, oversized file), and a sqlite instance carrying a
	// stale DATABASE_URL_FILE — an old value left in .env, or a Swarm secret
	// mount that vanished on redeploy — must not have that turn into a reason
	// to refuse booting a database it never touches.
	if driver == db.DriverPostgres {
		databaseURL, err := resolveSecretFromEnvOrFile("DATABASE_URL", "DATABASE_URL_FILE", maxDatabaseURLFileBytes)
		if err != nil {
			return db.Config{}, err
		}
		config.PostgresURL = databaseURL
	}

	if err := config.Validate(); err != nil {
		return db.Config{}, err
	}
	return config, nil
}

func mustLoadLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		log.Printf("invalid TZ %q, falling back to UTC", name)
		return time.UTC
	}
	return location
}

func resolveSecretKey() (string, error) {
	secret, err := resolveSecretFromEnvOrFile("SECRET_KEY", "SECRET_KEY_FILE", maxSecretKeyFileBytes)
	if err != nil {
		return "", err
	}

	if secret == "" {
		return "", fmt.Errorf("SECRET_KEY is required")
	}

	lower := strings.ToLower(secret)
	switch lower {
	case "change_me_in_production", "replace_with_at_least_32_random_characters", "replace_me", "changeme":
		return "", fmt.Errorf("SECRET_KEY cannot use placeholder value %q", secret)
	}
	if len(secret) < 32 {
		return "", fmt.Errorf("SECRET_KEY must be at least 32 characters")
	}
	if warning := secretKeyWeaknessWarning(secret); warning != "" {
		log.Print(warning)
	}
	if warning := secretKeySourceConflictWarning(strings.TrimSpace(os.Getenv("SECRET_KEY")), strings.TrimSpace(os.Getenv("SECRET_KEY_FILE"))); warning != "" {
		log.Print(warning)
	}
	return secret, nil
}

// resolveSecretFromEnvOrFile resolves one sensitive configuration value that
// may be supplied either directly via envVar or, for Docker Swarm/Compose
// secrets on the shell-free runtime image (distroless: no `sh -c 'export
// X=$(cat …)'` workaround is possible), via fileEnvVar naming a local file to
// read it from — generalizing the SECRET_KEY/SECRET_KEY_FILE pattern so every
// sensitive value resolves the same way instead of drifting per variable.
//
// envVar wins silently over fileEnvVar when both are set, matching SECRET_KEY's
// existing, tested precedence over SECRET_KEY_FILE — one behavior, reused
// rather than re-decided per variable. Silent is only safe once the operator
// can find out some other way: a wrong SECRET_KEY fails loudly at first use,
// but a wrong DATABASE_URL or OIDC_CLIENT_SECRET does not fail at all — it
// just points at the wrong database or provider — and there is no shell in
// the distroless runtime image to go looking. So every resolution logs one
// line at boot naming which variable supplied the value, and — when both were
// set — naming the fileEnvVar that was ignored. The resolved value itself is
// never included in any error or log line — only the variable names. Neither is
// the value of fileEnvVar: a secret put there by mistake is not a path.
//
// The file is read through security.ReadBoundedSecretFile, which rejects
// directories/special files and caps the read at maxBytes; its content is
// trimmed the same way a plain env value already is, so a trailing newline
// from `echo secret > file` never leaks into the resolved value. A file that
// cannot be read aborts with an error naming fileEnvVar — callers that only
// consume the value on some other condition (a particular DB_DRIVER, OIDC
// enabled) must gate the call on that condition themselves, so a stale or
// dangling fileEnvVar for a value nothing reads never blocks boot.
func resolveSecretFromEnvOrFile(envVar, fileEnvVar string, maxBytes int64) (string, error) {
	value := strings.TrimSpace(os.Getenv(envVar))
	filePath := strings.TrimSpace(os.Getenv(fileEnvVar))

	if value != "" {
		if filePath != "" {
			log.Printf("config: %s supplied via environment; %s is also set but ignored (%s takes precedence)", envVar, fileEnvVar, envVar)
		} else {
			log.Printf("config: %s supplied via environment", envVar)
		}
		return value, nil
	}

	if filePath == "" {
		return "", nil
	}

	content, err := security.ReadBoundedSecretFile(filePath, fileEnvVar, maxBytes)
	if err != nil {
		return "", fmt.Errorf("failed to read %s: %w", fileEnvVar, err)
	}
	log.Printf("config: %s supplied via %s", envVar, fileEnvVar)
	// The BOM stays part of the value: stripping it would silently change the
	// secret of an instance that has always read it. The warning names the
	// editor artefact so a re-save without it is not a mystery key change.
	if bytes.HasPrefix(content, utf8BOM) {
		log.Printf("config: WARNING %s starts with a UTF-8 byte-order mark, which is kept as part of %s; saving the file without it changes the value", fileEnvVar, envVar)
	}
	// A UTF-16 file (the PowerShell 5.1 redirect default) starts FF FE or FE FF;
	// its value is not the text the operator typed, and the mark and the NUL
	// padding count toward the length floor, so name the encoding too.
	if bytes.HasPrefix(content, utf16LEBOM) || bytes.HasPrefix(content, utf16BEBOM) {
		switch envVar {
		case "SECRET_KEY":
			log.Printf("config: WARNING %s starts with a UTF-16 byte-order mark; the file is read as raw bytes, not as text. Re-saving it as UTF-8 without a mark changes %s, which invalidates sessions, sealed cookies, encrypted fields and calendar feed links: plan it as a key rotation, with this file kept unchanged and named in SECRET_KEY_PREVIOUS_FILE (docs/self-hosted.md, Secret Handling and Rotation)", fileEnvVar, envVar)
		case previousSecretKeyEnv:
			log.Printf("config: WARNING %s starts with a UTF-16 byte-order mark; the file is read as raw bytes. That is right only if the old key was read from this same file: do not re-save it", fileEnvVar)
		default:
			log.Printf("config: WARNING %s starts with a UTF-16 byte-order mark; the file is read as raw bytes, not as text, so %s is not the value typed: re-save it as UTF-8 without a mark", fileEnvVar, envVar)
		}
	}
	return strings.TrimSpace(string(content)), nil
}

// utf16TextLength measures a secret read from a UTF-16 file by the text it
// encodes, not by its raw bytes: every character takes two bytes there (plus
// the mark), so the byte count overstates the key's strength by half. ok is
// false for a value that is not UTF-16: no mark, and not the NUL-interleaved
// ASCII a mark-less UTF-16 save (iconv -t UTF-16LE) produces.
func utf16TextLength(secret string) (length int, ok bool) {
	raw := []byte(secret)
	var read func([]byte) uint16
	body := raw
	switch {
	case bytes.HasPrefix(raw, utf16LEBOM):
		read, body = binary.LittleEndian.Uint16, raw[2:]
	case bytes.HasPrefix(raw, utf16BEBOM):
		read, body = binary.BigEndian.Uint16, raw[2:]
	case nulInterleaved(raw, 1):
		read = binary.LittleEndian.Uint16
	case nulInterleaved(raw, 0):
		read = binary.BigEndian.Uint16
	default:
		return 0, false
	}
	units := make([]uint16, 0, len(body)/2)
	for i := 0; i+1 < len(body); i += 2 {
		units = append(units, read(body[i:i+2]))
	}
	return utf8.RuneCountInString(strings.TrimSpace(string(utf16.Decode(units)))), true
}

// nulInterleaved reports whether every byte at the given parity is NUL and
// no byte at the other parity is: ASCII text saved as UTF-16 without a mark.
func nulInterleaved(raw []byte, nulParity int) bool {
	if len(raw) < 4 {
		return false
	}
	for i, b := range raw {
		if (i%2 == nulParity) != (b == 0) {
			return false
		}
	}
	return true
}

func resolvePort() (string, error) {
	raw := strings.TrimSpace(getEnv("PORT", "8080"))
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("PORT must be a number between 1 and 65535")
	}
	return strconv.Itoa(port), nil
}

func resolveListenAddress() (string, error) {
	raw := strings.TrimSpace(os.Getenv("LISTEN_ADDRESS"))
	if raw == "" {
		return "", nil
	}
	address := net.ParseIP(raw)
	if address == nil {
		return "", fmt.Errorf("LISTEN_ADDRESS must be an IP address such as 127.0.0.1 or ::1")
	}
	return address.String(), nil
}
