// Package bootstrap is the composition root that wires the db repositories into
// the domain services and assembles them into the apideps.Dependencies the HTTP
// handler consumes. It is the single source of that wiring, shared by the
// production binary (cmd/ovumcy) and the internal/api test helpers, so the two
// cannot drift. bootstrap sits above internal/api in the dependency graph and
// may import internal/db; internal/api itself must not.
package bootstrap

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/apideps"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// NewAuthService takes the signed-in-devices registry from the user repository by
// type assertion and runs without one when it is missing. The production
// repository must satisfy it: a drifted signature fails the build here instead
// of silently switching per-device sign-out off.
var _ services.AuthSessionRegistry = (*db.UserRepository)(nil)

// AttemptLimit configures a rate-limited attempt policy: at most Max attempts
// per Window.
type AttemptLimit struct {
	Max    int
	Window time.Duration
}

// Options carries the wiring knobs that differ between the production binary and
// the test helpers. The zero value is a valid, minimal test configuration.
type Options struct {
	// RegistrationMode selects open/invite/closed owner registration.
	RegistrationMode services.RegistrationMode
	// OIDCConfig configures the OIDC client. The zero value yields a disabled client.
	OIDCConfig security.OIDCConfig
	// OIDCServiceOverride, when non-nil, replaces the built OIDC login service.
	// Tests inject a stub through it; production leaves it nil.
	OIDCServiceOverride apideps.OIDCWorkflowService
	// AuthSessionEpoch is the session epoch the boot loaded after the restore
	// fence (services.LoadAuthSessionEpoch). Left empty, the auth service mints
	// nothing and resolves nothing: an unset epoch fails closed.
	AuthSessionEpoch string
	// LoginAttempts and RecoveryAttempts configure the login and
	// password-recovery attempt limiters. Both are always applied.
	LoginAttempts    AttemptLimit
	RecoveryAttempts AttemptLimit
	// LogoutAttempts, when non-nil, configures the logout attempt limiter.
	// Production sets it; tests leave it nil to keep the service default.
	LogoutAttempts *AttemptLimit
	// AuditLogEnabled gates the per-action security-event audit stream.
	AuditLogEnabled bool
	// OutboundDeliveryEnabled says whether this instance runs the built-in
	// reminder pass at all (REMINDER_SCHEDULER_ENABLED, off by default). It is
	// wired here rather than read where it is rendered so the settings surface
	// receives a DOMAIN fact and not a configuration lookup: on a default
	// instance every webhook column is inert, and a surface that called such a
	// row "armed" would claim a capability the process does not have.
	OutboundDeliveryEnabled bool
	// CalendarFeedEnabled is the resolved server-wide feed switch
	// (services.CalendarFeedSwitch). The zero value serves no feed.
	CalendarFeedEnabled bool
	// WebhookBlockPrivateAddresses is the resolved WEBHOOK_BLOCK_PRIVATE_ADDRESSES
	// gate the deliverer is built from, so the settings surface can say when
	// the stored endpoint is one the guard refuses.
	WebhookBlockPrivateAddresses bool
	// WebhookURLPolicy is which scheme and port a webhook address may use. The
	// zero value is the strict default.
	WebhookURLPolicy services.WebhookURLPolicy
	// PreviousSecretKey is SECRET_KEY_PREVIOUS: the key stored fields may still
	// be sealed under. It reaches the readers of those fields and nothing else.
	// Empty is no previous key.
	PreviousSecretKey []byte
}

// i18nDisclaimerProvider adapts the i18n Manager to services.NotifyCopyProvider:
// it answers any catalogue key for a language, and names the medical-safety
// disclaimer (i18n key medical.disclaimer — the single catalogue entry every
// predictive surface renders) through its own method, falling back to the
// manager's default language (Messages merges the default over the target). It
// is the seam the request-free egress passes use so every payload carries
// owner-localized copy — the reminder headline and sentence as well as the
// "estimates, not medical advice or a method of contraception" string — without
// importing the whole Manager into internal/services.
type i18nDisclaimerProvider struct {
	manager *i18n.Manager
}

const disclaimerMessageKey = "medical.disclaimer"

func (provider i18nDisclaimerProvider) Disclaimer(language string) string {
	return provider.Message(language, disclaimerMessageKey)
}

// Message returns the catalogue entry for key at language. A nil manager (never
// production, only a partially wired test) yields the empty string rather than
// panicking, matching Disclaimer's original behavior.
func (provider i18nDisclaimerProvider) Message(language string, key string) string {
	if provider.manager == nil {
		return ""
	}
	return provider.manager.Messages(language)[key]
}

// VerifySchemaInvariants checks the schema facts the application relies on but
// must never re-establish itself, and returns an error naming the first one that
// does not hold. The boot calls it once the migrations have applied and before
// any boot pass or listener: a missing idx_users_email_normalized can only have
// been dropped out of band or lost in a restore, it never comes back on its own,
// and without it a registration race can create two accounts on one address.
// Nothing here repairs: re-creating an index at boot would bypass the migration
// that first checks the table for rows the index cannot cover.
func VerifySchemaInvariants(ctx context.Context, repositories *db.Repositories) error {
	return repositories.Health.VerifyNormalizedEmailIndex(ctx)
}

// importSymptomsInTx binds the restore's symptom writes to its day-write
// transaction. A handle that is not the database's yields none, and the import
// then refuses rather than write symptoms beside the transaction.
func importSymptomsInTx(symptomService *services.SymptomService) services.ImportSymptomsInTx {
	return func(tx services.DayLogRepository) services.ImportSymptomReconciler {
		handle, ok := tx.(*db.DailyLogRepository)
		if !ok {
			return nil
		}
		return symptomService.OnCheckedTransaction(handle.SymptomRepository())
	}
}

// symptomsOnTxHandle is the symptom repository on a day-write transaction's
// handle; a handle that is not the database's yields none, and the catalogue
// write is refused.
func symptomsOnTxHandle(tx services.DayLogRepository) services.SymptomRepository {
	handle, ok := tx.(*db.DailyLogRepository)
	if !ok {
		return nil
	}
	return handle.SymptomRepository()
}

// usersOnTxHandle binds users to a day-write transaction's handle for the
// settings writes clear-data resets; a handle that is not the database's
// yields none, and the write is refused.
func usersOnTxHandle(users *db.UserRepository) func(services.DayLogRepository) services.SettingsUserRepository {
	return func(tx services.DayLogRepository) services.SettingsUserRepository {
		handle, ok := tx.(*db.DailyLogRepository)
		if !ok {
			return nil
		}
		return users.OnTransactionOf(handle)
	}
}

// onboardingUsersOnTxHandle is usersOnTxHandle for the onboarding writes.
func onboardingUsersOnTxHandle(users *db.UserRepository) func(services.DayLogRepository) services.OnboardingUserRepository {
	return func(tx services.DayLogRepository) services.OnboardingUserRepository {
		handle, ok := tx.(*db.DailyLogRepository)
		if !ok {
			return nil
		}
		return users.OnTransactionOf(handle)
	}
}

// BuildNotifyService assembles the request-free webhook notify pass (issue #124,
// slice 3) from the SAME repositories and secret the web path uses, so a future
// in-process scheduler (#125) can reuse this exact recipe. secretKey decrypts
// each owner's stored webhook_url (aad-bound to the owner id); blockPrivateAddresses
// wires the resolved WEBHOOK_BLOCK_PRIVATE_ADDRESSES egress gate. The
// returned service reaches a real socket only through the hardened deliverer.
// previousSecretKey (empty for none) only reads addresses not yet re-encrypted.
func BuildNotifyService(repositories *db.Repositories, secretKey []byte, previousSecretKey []byte, i18nManager *i18n.Manager, blockPrivateAddresses bool, urlPolicy services.WebhookURLPolicy) *services.WebhookNotifyService {
	webhookSettings := services.NewWebhookSettingsService(repositories.Users, secretKey).WithPreviousSecretKey(previousSecretKey).WithURLPolicy(urlPolicy)
	deliverer := services.NewWebhookDeliverer(blockPrivateAddresses, urlPolicy)
	return services.NewWebhookNotifyService(
		repositories.Users,
		repositories.DailyLogs,
		webhookSettings,
		deliverer,
		i18nDisclaimerProvider{manager: i18nManager},
	).WithCycleDayReminders(repositories.CycleDayReminders).
		WithAddressPolicy(blockPrivateAddresses)
}

// BuildWebhookTestService wires the owner-triggered test message (WEB-613).
// deliverer must be built from opts.WebhookBlockPrivateAddresses; it is a
// parameter only so API tests can substitute a capturing stub.
func BuildWebhookTestService(repositories *db.Repositories, webhookSettings *services.WebhookSettingsService, i18nManager *i18n.Manager, deliverer services.WebhookDeliverer, opts Options) *services.WebhookTestService {
	return services.NewWebhookTestService(
		repositories.Users,
		webhookSettings,
		deliverer,
		i18nDisclaimerProvider{manager: i18nManager},
		opts.OutboundDeliveryEnabled,
		opts.WebhookBlockPrivateAddresses,
	)
}

// BuildDependencies wires the repositories and configuration into the domain
// services the HTTP handler requires. Both the production binary and the
// internal/api test helpers call it so their wiring stays identical.
func BuildDependencies(repositories *db.Repositories, secretKey []byte, i18nManager *i18n.Manager, opts Options) apideps.Dependencies {
	authService := services.NewAuthService(repositories.Users)
	authService.ConfigureSessionEpoch(opts.AuthSessionEpoch)
	if opts.LogoutAttempts != nil {
		authService.ConfigureLogoutAttemptLimits(opts.LogoutAttempts.Max, opts.LogoutAttempts.Window)
	}
	attemptLimiter := services.NewAttemptLimiter()
	passwordResetService := services.NewPasswordResetService(authService, attemptLimiter)
	passwordResetService.ConfigureRecoveryAttemptLimits(opts.RecoveryAttempts.Max, opts.RecoveryAttempts.Window)
	loginService := services.NewLoginService(authService, passwordResetService, attemptLimiter)
	loginService.ConfigureAttemptLimits(opts.LoginAttempts.Max, opts.LoginAttempts.Window)
	dailyLogs := repositories.DailyLogs
	dayLogTxRunner := func(ctx context.Context, fn func(services.DayLogRepository) error) error {
		return dailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(tx)
		})
	}
	dayService := services.NewDayServiceWithTx(dailyLogs, repositories.Users, dayLogTxRunner)
	dayService.BindErasureJournal(repositories.Journal)
	var reservedSymptomNames []string
	if i18nManager != nil {
		reservedSymptomNames = services.BuiltinSymptomReservedNames(i18nManager)
	}
	symptomService := services.NewSymptomService(repositories.Symptoms, reservedSymptomNames...)
	symptomService.BindOwnerSessionTx(dayLogTxRunner, symptomsOnTxHandle)
	registrationService := services.NewRegistrationService(authService, repositories.Users, opts.RegistrationMode, secretKey)
	viewerService := services.NewViewerService(dayService, symptomService)
	statsService := services.NewStatsService(dayService, symptomService)
	calendarViewService := services.NewCalendarViewService(dayService, statsService)
	calendarFeedService := services.NewCalendarFeedService(repositories.Users, dayService, i18nDisclaimerProvider{manager: i18nManager}, secretKey)
	calendarFeedService.SetServed(opts.CalendarFeedEnabled)
	calendarFeedSettingsService := services.NewCalendarFeedSettingsService(repositories.Users, secretKey)
	calendarFeedSettingsService.SetServed(opts.CalendarFeedEnabled)
	calendarFeedSettingsService.BindOwnerSession(func(userID uint, sessionVersion int) services.CalendarFeedTokenWriter {
		return repositories.Users.UnderOwnerSession(userID, sessionVersion)
	})
	onboardingService := services.NewOnboardingService(repositories.Users)
	onboardingService.BindOwnerSessionTx(dayLogTxRunner, onboardingUsersOnTxHandle(repositories.Users))
	dashboardViewService := services.NewDashboardViewService(statsService, viewerService, dayService)
	exportService := services.NewExportService(dayService, symptomService)
	importService := services.NewImportService(dailyLogs, repositories.Users, symptomService, dayLogTxRunner)
	importService.BindSymptomsInTx(importSymptomsInTx(symptomService))
	settingsService := services.NewSettingsService(repositories.Users)
	settingsService.BindOwnerSessionTx(dayLogTxRunner, usersOnTxHandle(repositories.Users))
	// A Settings start move removes the old start's fill days only while the
	// owner's logs still show it opening the newest cycle.
	settingsService.AttachDayLogReader(dayService)
	// Attach the shared limiter and the secret key so the re-auth budget keys on
	// (client, account) like the other auth policies rather than on the client
	// alone. The budget itself is not operator-tunable: unlike the edge limiters
	// it guards a credential check. It is the account's one password re-auth
	// budget: the 2FA disable confirmation draws it too.
	settingsService.ConfigureReauthAttempts(
		secretKey,
		attemptLimiter,
		services.DefaultSettingsReauthAttemptsLimit,
		services.DefaultSettingsReauthAttemptsWindow,
	)
	webhookSettingsService := services.NewWebhookSettingsService(repositories.Users, secretKey).WithPreviousSecretKey(opts.PreviousSecretKey).WithURLPolicy(opts.WebhookURLPolicy)
	webhookSettingsService.BindOwnerSession(func(userID uint, sessionVersion int) services.WebhookSettingsWriter {
		return repositories.Users.UnderOwnerSession(userID, sessionVersion)
	})
	cycleDayReminderService := services.NewCycleDayReminderService(repositories.CycleDayReminders)
	cycleDayReminderService.BindErasureJournal(repositories.Journal)
	cycleDayReminderService.BindOwnerSession(func(userID uint, sessionVersion int) services.CycleDayReminderStore {
		return repositories.CycleDayReminders.UnderOwnerSession(userID, sessionVersion)
	})
	egressLedgerService := services.NewEgressLedgerService(webhookSettingsService, calendarFeedSettingsService, opts.OutboundDeliveryEnabled).
		WithCycleDayReminders(repositories.CycleDayReminders).
		WithAddressPolicy(opts.WebhookBlockPrivateAddresses)
	totpService := services.NewTOTPService(repositories.Users, secretKey, attemptLimiter)
	totpService.SetPreviousSecretKey(opts.PreviousSecretKey)
	// The enrollment-code budget (totp.enroll) books every wrong code a signed-in
	// owner submits while confirming 2FA. Like settings.reauth above it is not
	// operator-tunable, and its default matches settings.reauth's.
	totpService.ConfigureEnrollAttempts(
		services.DefaultTOTPEnrollAttemptsLimit,
		services.DefaultTOTPEnrollAttemptsWindow,
	)
	// Every session-issuing path consults the same derived TOTP-verifiability
	// predicate instead of the raw TOTPEnabled column (see TOTPFactorVerifier,
	// internal/services/totp_service.go): wire it onto the local login service
	// and onto the concrete OIDC login service below, before the latter is
	// boxed into the apideps.OIDCWorkflowService interface.
	loginService.SetTOTPVerifier(totpService)
	oidcLogoutStateService := services.NewOIDCLogoutStateService(repositories.OIDCLogout, secretKey).WithPreviousSecretKey(opts.PreviousSecretKey)

	oidcLoginService := services.NewOIDCLoginService(
		security.NewOIDCClient(opts.OIDCConfig),
		repositories.OIDCIdentities,
		repositories.Users,
		registrationService,
	)
	oidcLoginService.SetTOTPVerifier(totpService)
	var oidcService apideps.OIDCWorkflowService = oidcLoginService
	if opts.OIDCServiceOverride != nil {
		oidcService = opts.OIDCServiceOverride
	}

	return apideps.Dependencies{
		AuditLogEnabled:        opts.AuditLogEnabled,
		AuthService:            authService,
		RegistrationService:    registrationService,
		PasswordResetService:   passwordResetService,
		LoginService:           loginService,
		OIDCService:            oidcService,
		OIDCLogoutStateSvc:     oidcLogoutStateService,
		DayService:             dayService,
		SymptomService:         symptomService,
		ViewerService:          viewerService,
		StatsService:           statsService,
		CalendarViewService:    calendarViewService,
		CalendarFeedService:    calendarFeedService,
		CalendarFeedSettings:   calendarFeedSettingsService,
		DashboardViewService:   dashboardViewService,
		ExportService:          exportService,
		ImportService:          importService,
		SettingsService:        settingsService,
		SettingsViewService:    services.NewSettingsViewService(settingsService, exportService, symptomService, egressLedgerService),
		WebhookSettingsService: webhookSettingsService,
		WebhookTestService: BuildWebhookTestService(repositories, webhookSettingsService, i18nManager,
			services.NewWebhookDeliverer(opts.WebhookBlockPrivateAddresses, opts.WebhookURLPolicy), opts),
		CycleDayReminders:    cycleDayReminderService,
		OnboardingService:    onboardingService,
		SetupService:         services.NewSetupService(repositories.Users),
		TOTPService:          totpService,
		ReadinessService:     services.NewReadinessService(repositories.Health),
		RegisterPickupTokens: repositories.RegisterPickupTokens,
	}
}
