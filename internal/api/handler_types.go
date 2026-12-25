package api

import (
	"html/template"
	"sync"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/apideps"
	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// The handler's dependency-port interfaces live in internal/apideps (see the
// package doc); these aliases keep the api.* names in handler/test code.
type (
	RegistrationWorkflowService = apideps.RegistrationWorkflowService
	LoginWorkflowService        = apideps.LoginWorkflowService
	RegisterPickupTokenStore    = apideps.RegisterPickupTokenStore
	OIDCWorkflowService         = apideps.OIDCWorkflowService
)

type Handler struct {
	secretKey            []byte
	cookieCodecOnce      sync.Once
	cookieCodecCached    *secureCookieCodec
	cookieCodecErr       error
	dayFormBinderOnce    sync.Once
	dayFormBinderCached  *security.DayFormAccountBinder
	location             *time.Location
	cookieSecure         bool
	i18n                 *i18n.Manager
	templates            map[string]*template.Template
	partials             map[string]*template.Template
	components           *template.Template
	authService          *services.AuthService
	registrationService  RegistrationWorkflowService
	passwordResetSvc     *services.PasswordResetService
	loginService         LoginWorkflowService
	oidcService          OIDCWorkflowService
	oidcLogoutStateSvc   *services.OIDCLogoutStateService
	dayService           *services.DayService
	symptomService       *services.SymptomService
	viewerService        *services.ViewerService
	statsService         *services.StatsService
	calendarViewService  *services.CalendarViewService
	calendarFeedService  *services.CalendarFeedService
	calendarFeedSettings *services.CalendarFeedSettingsService
	dashboardViewService *services.DashboardViewService
	exportService        *services.ExportService
	importService        *services.ImportService
	settingsService      *services.SettingsService
	settingsViewService  *services.SettingsViewService
	webhookSettingsSvc   *services.WebhookSettingsService
	webhookTestSvc       *services.WebhookTestService
	cycleDayReminderSvc  *services.CycleDayReminderService
	onboardingSvc        *services.OnboardingService
	setupService         *services.SetupService
	totpService          *services.TOTPService
	readinessService     *services.ReadinessService
	registerPickupTokens RegisterPickupTokenStore
	auditLogEnabled      bool
	assetVersion         string
	restoreUploads       restoreUploadSlots
	longAnswers          *historygate.Gate
	rememberMeTTL        time.Duration
	// requireTOTP is REQUIRE_TOTP; see totpSetupRequired.
	requireTOTP bool
	// publicBaseURL is PUBLIC_BASE_URL, validated; empty when unset.
	publicBaseURL string
	// sessionIssuanceFault is nil in production. A test sets it to fail session
	// minting the way no request can (a crypto or codec failure), to prove a
	// recovery-code rotation rolls back when its delivery cannot be sealed.
	sessionIssuanceFault func() error
	// recoveryCodeIssuanceFault is nil in production. A test sets it to fail
	// sealing the recovery-code reveal cookie the way no request can (a crypto
	// or codec failure), the reveal-side twin of sessionIssuanceFault above —
	// used to prove the register-pickup seal-order fix (WEB-64) leaves the
	// pickup token retryable when the reveal itself is what fails to seal.
	recoveryCodeIssuanceFault func() error
	// now is nil in production, which reads time.Now (clockNow). A test sets it
	// to meet a today the real clock cannot reach, such as the last accepted day.
	now func() time.Time
}

func (handler *Handler) clockNow() time.Time {
	if handler.now == nil {
		return time.Now()
	}
	return handler.now()
}

// CalendarDay is one cell of the calendar grid. Every field on it is one the
// calendar template interpolates: the day's own state is carried as the three
// rendered forms (CellClass, TextClass, StateKey) rather than as the flags they
// were derived from, so there is one place to read for what a cell looks like.
// Re-exposing a raw predicate here means a template or a handler is about to
// re-decide something buildCalendarDays already decided; the barrier in
// declaration_reachability_barrier_test.go refuses a field nothing reads.
type CalendarDay struct {
	Date             time.Time
	DateString       string
	Day              int
	IsToday          bool
	OpenEditDirectly bool
	HasData          bool
	HasSex           bool
	CellClass        string
	TextClass        string
	StateKey         string
	// NameKeys are the message keys the cell's accessible name reads after
	// its date, in order: what the fill and the markers show, said in words.
	NameKeys               []string
	OvulationDot           bool
	TentativeOvulationMark bool
	Selectable             bool
}

type FlashPayload struct {
	AuthError       string `json:"auth_error,omitempty"`
	SettingsError   string `json:"settings_error,omitempty"`
	SettingsSuccess string `json:"settings_success,omitempty"`
	// SettingsErrorTarget names the settings block a SettingsError belongs to
	// when that block shows its refusal in its own island instead of the
	// page-top banner. normalizeFlashPayload keeps only the known values.
	SettingsErrorTarget string `json:"settings_error_target,omitempty"`
	// ForgotEmail carries the entered address across the two-step password
	// recovery flow (email -> recovery code); its presence selects the second
	// step. The cookie is AEAD-encrypted, and the redirect-safe alternative (a
	// URL query param) would expose the address in logs and history.
	ForgotEmail string `json:"forgot_password_email,omitempty"`
	// AuthEmail refills the email field of a signed-out page for one view: after
	// a refused sign-in or sign-up, and after a language change. Only what the
	// same request sent, and never a password or a code.
	AuthEmail string `json:"auth_email,omitempty"`
	// ExpiresAt is the server-side bound on the flash: setFlashCookie stamps
	// it, popFlashCookie refuses a payload with none or one in the past. The
	// cookie's own Expires is a browser hint; a client that kept the sealed
	// value would otherwise replay the message (and a ForgotEmail prefill)
	// until the key rotates.
	ExpiresAt time.Time `json:"expires_at"`
}

const (
	defaultAuthTokenTTL  = 7 * 24 * time.Hour
	rememberAuthTokenTTL = RememberMeTTLDaysDefault * 24 * time.Hour
)

// Bounds of REMEMBER_ME_TTL_DAYS. The floor stays above defaultAuthTokenTTL:
// sessionWasRemembered tells a remembered session from an ordinary one by a
// lifetime longer than the default, so a remember-me TTL at or below it would
// demote every remembered device to a session cookie on its next re-issue.
const (
	RememberMeTTLDaysDefault = 30
	RememberMeTTLDaysMin     = 8
	RememberMeTTLDaysMax     = 365
)

// Bounds of SESSION_IDLE_TIMEOUT and REMEMBER_ME_IDLE_TIMEOUT; zero, no limit, is
// accepted beside them. Activity is recorded at most once a minute, so a limit
// near that would end a session in use. Past the longest lifetime of its kind of
// session a limit would do nothing.
const (
	SessionIdleTimeoutMin    = 5 * time.Minute
	SessionIdleTimeoutMax    = defaultAuthTokenTTL
	RememberMeIdleTimeoutMax = RememberMeTTLDaysMax * 24 * time.Hour
)
