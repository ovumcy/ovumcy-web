package services

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

// ErrResetTokenAlreadyConsumed is the shared value from internal/models, not a
// second one with the same text. It is raised by the repository's CAS update
// and reaches callers here unchanged, and this package cannot import
// internal/db — a redeclaration would leave errors.Is false across the layer
// boundary for the very error being tested for.
var ErrResetTokenAlreadyConsumed = models.ErrResetTokenAlreadyConsumed

var (
	ErrRecoveryCodeNotFound  = errors.New("recovery code not found")
	ErrInvalidResetToken     = errors.New("invalid reset token")
	ErrAuthUserRequired      = errors.New("auth user is required")
	ErrAuthUserNotFound      = errors.New("auth user not found")
	ErrAuthUserLookupFailed  = errors.New("auth user lookup failed")
	ErrRecoveryCodeGenerate  = errors.New("recovery code generation failed")
	ErrRecoveryCodeUpdate    = errors.New("recovery code update failed")
	ErrAuthRegisterInvalid   = errors.New("auth register invalid input")
	ErrAuthEmailExists       = errors.New("auth email already exists")
	ErrAuthRegisterFailed    = errors.New("auth register failed")
	ErrAuthPasswordMismatch  = errors.New("auth register password mismatch")
	ErrAuthWeakPassword      = errors.New("auth register weak password")
	ErrAuthPasswordTooLong   = errors.New("auth register password too long")
	ErrAuthPasswordTooCommon = errors.New("auth register password too common")
	ErrAuthPasswordUnchanged = errors.New("auth reset password unchanged")
	ErrAuthInvalidCreds      = errors.New("auth invalid credentials")
	ErrAuthResetInvalid      = errors.New("auth reset invalid input")
	ErrAuthPasswordHash      = errors.New("auth password hash failed")
	ErrAuthPasswordUpdate    = errors.New("auth password update failed")
	// ErrAuthUserIDRequired mirrors ErrOperatorUserIDRequired: an id-addressed
	// reset with no id is invalid input, the same way a blank email is, never a
	// reason to fall through to a lookup that would compare a zero id against
	// nothing and match nothing meaningful.
	ErrAuthUserIDRequired = errors.New("auth user id is required")
)

// recoveryCodeTimingEqualizationHash and credentialsTimingEqualizationHash are
// fixed placeholder hashes used by the equalize* helpers below to spend bcrypt
// compute time on the early-return paths in recovery and login. They are never
// compared against a real credential — the result of
// bcrypt.CompareHashAndPassword is discarded — and never authenticate anyone.
// Their embedded cost MUST stay equal to passwordHashCost (test-pinned): a
// cheaper placeholder would make the equalized paths measurably faster than a
// real comparison and reintroduce the account-enumeration timing oracle.
const recoveryCodeTimingEqualizationHash = "$2a$12$KeFGg3nMPoiaOcsZpE9qUevfmpFV3VlY5cAQ.8FazuuHUIgnQrBwS" // #nosec G101 -- fixed placeholder bcrypt hash, see comment above; never authenticates a real user
const credentialsTimingEqualizationHash = "$2a$12$pI5aDx1kby9ZEk9.2NzhBeq77y41xgUaCrP/vyyRCgdGnvaV.UxZm"  // #nosec G101 -- fixed placeholder bcrypt hash, see comment on recoveryCodeTimingEqualizationHash

type AuthUserRepository interface {
	ExistsByNormalizedEmail(ctx context.Context, email string) (bool, error)
	// FindAllByNormalizedEmail is read only through resolveUniqueUserByEmail.
	FindAllByNormalizedEmail(ctx context.Context, email string) ([]models.User, error)
	FindByID(ctx context.Context, userID uint) (models.User, error)
	FindByIDOptional(ctx context.Context, userID uint) (models.User, bool, error)
	Create(ctx context.Context, user *models.User) error
	UpdateRecoveryCodeHashAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, recoveryHash string, beforeCommit func(sessionVersion int) error) error
	UpdatePasswordAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, mustChangePassword bool) error
	// ForceResetPasswordAndRevokeSessions is the operator-reset variant: it
	// rewrites the password, forces change-on-next-login, bumps the session
	// version, AND force-clears the calendar-feed token in one atomic update
	// (feed-clear arm of the force-rotate-on-recovery rule). Distinct from the
	// routine UpdatePasswordAndRevokeSessions, which must NOT touch the feed.
	// clearSecondFactors also clears TOTP and the recovery code and deletes
	// every linked OIDC identity in the same transaction.
	ForceResetPasswordAndRevokeSessions(ctx context.Context, userID uint, passwordHash string, clearSecondFactors bool) error
	UpdatePasswordRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, recoveryHash string, mustChangePassword bool, beforeCommit func(sessionVersion int) error) error
	UpdatePasswordRecoveryCodeAndRevokeSessionsCAS(ctx context.Context, userID uint, oldPasswordHash string, oldSessionVersion int, newPasswordHash string, recoveryHash string, beforeCommit func(sessionVersion int) error) error
	// UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS is the same write
	// without the recovery code: recovery_code_hash and recovery_code_revealed_at
	// stay as stored (the forced reset of an account with two-factor on).
	UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx context.Context, userID uint, oldPasswordHash string, oldSessionVersion int, newPasswordHash string, beforeCommit func(sessionVersion int) error) error
	// UpgradePasswordHashCAS rewrites password_hash WITHOUT bumping
	// auth_session_version — a transparent storage-format upgrade (bcrypt cost
	// rise), not a credential change — and only while password_hash still
	// equals oldPasswordHash. Used only by the opportunistic rehash on
	// successful login; the caller has already proven the password against
	// oldPasswordHash. applied is false when a concurrent credential write won.
	UpgradePasswordHashCAS(ctx context.Context, userID uint, oldPasswordHash string, newPasswordHash string) (applied bool, err error)
	BumpAuthSessionVersion(ctx context.Context, userID uint) error
	// ClaimRecoveryCodeReveal atomically consumes the account's one-time
	// recovery-code reveal, returning true only for the call that consumed it.
	// Every UPDATE that mints a recovery code re-arms it in the same statement
	// (migration 036).
	ClaimRecoveryCodeReveal(ctx context.Context, userID uint, revealedAt time.Time) (bool, error)
}

const (
	DefaultLogoutAttemptsLimit  = 20
	DefaultLogoutAttemptsWindow = 15 * time.Minute
)

// passwordHashCost is the bcrypt cost used for every password and recovery-code
// hash written by this package. It is deliberately higher than
// bcrypt.DefaultCost (10) to widen the offline-guessing margin if the database
// and SECRET_KEY ever leak together. Successful logins opportunistically
// rehash any stored password below this cost (see AuthenticateCredentials), so
// the effective floor rises without forcing a reset. Raising this value is a
// per-hash CPU trade-off: bcrypt work doubles per +1.
const passwordHashCost = 12

type AuthService struct {
	users               AuthUserRepository
	logoutAttemptPolicy *AuthAttemptPolicy
	maxSessionLifetime  time.Duration
	sessionIdleLimits   models.AuthSessionIdleLimits
	// sessionEpoch is the boot-loaded epoch (see ConfigureSessionEpoch). Empty
	// means unconfigured, which refuses every mint and every resolve.
	sessionEpoch string
	// sessions is the signed-in-devices registry; nil when the user repository
	// does not implement it, which leaves per-device revocation off.
	sessions AuthSessionRegistry
}

func NewAuthService(users AuthUserRepository) *AuthService {
	registry, _ := users.(AuthSessionRegistry)
	return &AuthService{
		users:               users,
		sessions:            registry,
		logoutAttemptPolicy: NewAuthAttemptPolicy("logout", nil, DefaultLogoutAttemptsLimit, DefaultLogoutAttemptsWindow),
		maxSessionLifetime:  DefaultMaxAuthSessionLifetime,
		sessionIdleLimits: models.AuthSessionIdleLimits{
			Ordinary:   DefaultSessionIdleTimeout,
			Remembered: DefaultRememberedSessionIdleTimeout,
		},
	}
}

// ConfigureSessionIdleLimits sets how long a session may go unused before
// ResolveAuthSession refuses it. Zero turns that limit off.
func (service *AuthService) ConfigureSessionIdleLimits(limits models.AuthSessionIdleLimits) {
	service.sessionIdleLimits = limits
}

// ConfigureMaxSessionLifetime sets the longest token lifetime ResolveAuthSession
// accepts: the remember-me lifetime the instance issues.
func (service *AuthService) ConfigureMaxSessionLifetime(lifetime time.Duration) {
	service.maxSessionLifetime = lifetime
}

// sessionLifetimeCeiling falls back to the default for a service built without
// NewAuthService, so a zero field never refuses every session or none.
func (service *AuthService) sessionLifetimeCeiling() time.Duration {
	if service.maxSessionLifetime <= 0 {
		return DefaultMaxAuthSessionLifetime
	}
	return service.maxSessionLifetime
}

func (service *AuthService) ConfigureLogoutAttemptLimits(attempts int, window time.Duration) {
	service.logoutAttemptPolicy.Configure(attempts, window)
}

// LogoutAttemptIdentity is the identity the logout budget is keyed by: the
// owner of the session being ended. It deliberately does NOT name the session.
// RevokeAuthSessions bumps AuthSessionVersion, so ResolveAuthSession refuses
// that token on the very next request and no session can reach the logout
// handler twice: a session-keyed budget would top out at one recorded attempt
// against a limit of twenty and could never be spent, leaving the browser
// logout route with no account-side cap at all. The session-independent harm a
// per-owner key used to cause — one owner's sign-outs refusing another's —
// belongs to the client bucket, and is fixed there (logoutClientBucket).
func LogoutAttemptIdentity(userID uint) string {
	return strconv.FormatUint(uint64(userID), 10)
}

// CheckAndRecordLogoutAttempt returns true if the per-account logout rate limit is
// exceeded for this (clientKey, identity) pair. If not exceeded, it also records
// the attempt so subsequent calls count it toward the window; the check and the
// booking are one reservation, so a burst cannot pass the cap together, and a
// logout has no compare to succeed, so the reservation is never refunded. The budget lives
// in its own limiter under its own scope: a logout is an attempt against this
// budget only, never a failure against — and never a reset of — the login,
// recovery or TOTP budgets.
func (service *AuthService) CheckAndRecordLogoutAttempt(secretKey []byte, clientKey string, identity string, now time.Time) bool {
	clientBucket := logoutClientBucket(clientKey, identity)
	_, admitted := service.logoutAttemptPolicy.Reserve(secretKey, clientBucket, identity, now)
	return !admitted
}

// logoutClientBucket scopes the client-keyed bucket to the account as well, the
// way ReauthAttempt.clientBucket does for re-authentication. Logout is reachable
// only with a session in hand, so an address-wide bucket buys no protection an
// attacker could not get around by signing in; it did cause harm: at the
// account budget's size it ran a second, three-times-tighter per-address cap
// under the documented per-IP row, and a household behind one address — or a
// test run from one — was refused its twenty-first sign-out even though each
// owner still had its own budget.
func logoutClientBucket(clientKey string, identity string) string {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return clientKey
	}
	return clientKey + "|" + identity
}

func (service *AuthService) RegistrationEmailExists(ctx context.Context, email string) (bool, error) {
	return service.users.ExistsByNormalizedEmail(ctx, email)
}

func (service *AuthService) CreateUser(ctx context.Context, user *models.User) error {
	return service.users.Create(ctx, user)
}

func (service *AuthService) FindByID(ctx context.Context, userID uint) (models.User, error) {
	return service.users.FindByID(ctx, userID)
}

// FindByIDOptional separates an account that does not exist (found false, no
// error) from a lookup that failed (an error), which FindByID leaves to the
// caller to tell apart by a storage driver's sentinel.
func (service *AuthService) FindByIDOptional(ctx context.Context, userID uint) (models.User, bool, error) {
	return service.users.FindByIDOptional(ctx, userID)
}

// authPasswordPolicyError translates the shared password-policy verdict into
// this layer's sentinels. The too-long refusal keeps its own sentinel the whole
// way to the owner: collapsing it back into ErrAuthWeakPassword here would undo
// the split at the first hop and hand the transport a single spec key again.
func authPasswordPolicyError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrPasswordTooLong):
		return ErrAuthPasswordTooLong
	case errors.Is(err, ErrPasswordTooCommon):
		return ErrAuthPasswordTooCommon
	default:
		return ErrAuthWeakPassword
	}
}

// ValidateRegistrationCredentials judges a sign-up's password pair against the
// password policy, with email as the account address the context-word rule
// reads.
func (service *AuthService) ValidateRegistrationCredentials(email string, password string, confirmPassword string) error {
	if password == "" || confirmPassword == "" {
		return ErrAuthRegisterInvalid
	}
	if password != confirmPassword {
		return ErrAuthPasswordMismatch
	}
	if err := authPasswordPolicyError(ValidatePasswordStrength(password, email)); err != nil {
		return err
	}
	return nil
}

func (service *AuthService) RegisterOwner(ctx context.Context, email string, rawPassword string, confirmPassword string, createdAt time.Time) (models.User, string, error) {
	if err := service.ValidateRegistrationCredentials(email, rawPassword, confirmPassword); err != nil {
		return models.User{}, "", err
	}

	exists, err := service.RegistrationEmailExists(ctx, email)
	if err != nil {
		return models.User{}, "", ErrAuthRegisterFailed
	}
	if exists {
		// Spend the same bcrypt time as the new-account branch so a duplicate-email probe
		// cannot be distinguished from a fresh email by POST /api/v1/users response
		// latency. BuildOwnerUserWithRecovery runs two bcrypt operations (password hash +
		// recovery code hash), so equalize against both placeholders.
		equalizeRegistrationTiming(rawPassword)
		return models.User{}, "", ErrAuthEmailExists
	}

	// Public registration is refused before this under oidc_only (Register).
	user, recoveryCode, err := service.BuildOwnerUserWithRecovery(email, rawPassword, true, createdAt)
	if err != nil {
		return models.User{}, "", ErrAuthRegisterFailed
	}

	return user, recoveryCode, nil
}

// ValidateResetPasswordInput is the reset form's pre-check, run before the
// token names an account: the account's address is not known yet, so the
// context-word rule sees only the product name and the instance host here.
// CompleteReset applies the full rule once the token has resolved the account.
func (service *AuthService) ValidateResetPasswordInput(password string, confirmPassword string) error {
	if password == "" || confirmPassword == "" {
		return ErrAuthResetInvalid
	}
	if password != confirmPassword {
		return ErrAuthPasswordMismatch
	}
	if err := authPasswordPolicyError(ValidatePasswordStrength(password, "")); err != nil {
		return err
	}
	return nil
}

// ValidateResetPasswordForAccount applies the password policy with the
// account's own address, for a reset whose token has already resolved it.
func (service *AuthService) ValidateResetPasswordForAccount(email string, password string) error {
	return authPasswordPolicyError(ValidatePasswordStrength(password, email))
}

// NormalizeForcedResetPassword is the operator-forced reset's whole password
// rule — the emptiness check AND the policy — in one exported call that returns
// the exact string ForceResetPasswordByID will hash.
//
// The password is judged and hashed exactly as given: edge whitespace is part
// of it, counts toward the maximum length, and is never removed.
//
// It is exported because the `ovumcy reset-password` CLI has to apply the rule
// BEFORE it spends the calendar-feed fence's one-shot confirmation, and a
// second, hand-written copy of the rule there does not stay equal to this one:
// a value the CLI checked differently is a value it checked and did not submit.
// Callers pass the returned string on to ForceResetPasswordByID, which applies
// this same function again; it is idempotent, so the second pass changes
// nothing.
func NormalizeForcedResetPassword(raw string, email string) (string, error) {
	newPassword := raw
	if newPassword == "" {
		return "", ErrAuthResetInvalid
	}
	if err := authPasswordPolicyError(ValidatePasswordStrength(newPassword, email)); err != nil {
		return "", err
	}
	return newPassword, nil
}

// ForceResetPasswordByID is the operator-forced reset: it applies the same
// password policy the owner-facing paths do, then rewrites the hash, sets
// must_change_password, re-enables local auth, clears the calendar-feed token
// and bumps auth_session_version in one atomic update (forceResetPassword
// below). It is addressed by id alone, because the id `users list` prints is
// the only handle that reaches EVERY row: a legacy row the strict
// NormalizeAuthEmail rule refuses, or one on a mailbox it shares with another
// account, cannot be reached by any address-taking form at all. Its one
// caller, the `ovumcy reset-password` CLI command, resolves the operator's
// address to that id through OperatorUserService first, so an ambiguous
// address is refused there rather than acted on here. clearSecondFactors is
// the command's --full mode (see ForceResetPasswordAndRevokeSessions).
func (service *AuthService) ForceResetPasswordByID(ctx context.Context, userID uint, newPassword string, clearSecondFactors bool) error {
	if userID == 0 {
		return ErrAuthUserIDRequired
	}
	// The account's address is not known until the lookup below, so this first
	// pass applies the rule without it; the second applies it in full.
	newPassword, err := NormalizeForcedResetPassword(newPassword, "")
	if err != nil {
		return err
	}

	user, found, err := service.users.FindByIDOptional(ctx, userID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAuthUserLookupFailed, err)
	}
	if !found {
		return ErrAuthUserNotFound
	}
	if _, err := NormalizeForcedResetPassword(newPassword, user.Email); err != nil {
		return err
	}

	return service.forceResetPassword(ctx, user.ID, newPassword, clearSecondFactors)
}

// forceResetPassword is the write shared by both addressing forms: hash the
// new password and apply the operator-reset update. Operator reset
// (compromise/lockout recovery) rewrites the password, forces
// change-on-next-login, revokes sessions, and force-clears the calendar-feed
// token in one atomic update. A ROUTINE authenticated change uses
// UpdatePasswordAndRevokeSessions and keeps the feed (manual rotate only).
func (service *AuthService) forceResetPassword(ctx context.Context, userID uint, newPassword string, clearSecondFactors bool) error {
	passwordHash, err := hashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAuthPasswordHash, err)
	}

	if err := service.users.ForceResetPasswordAndRevokeSessions(ctx, userID, passwordHash, clearSecondFactors); err != nil {
		return fmt.Errorf("%w: %w", ErrAuthPasswordUpdate, err)
	}

	return nil
}

// BuildOwnerUserWithRecovery builds a local-password owner record. With
// localSignInEnabled false (OIDC_LOGIN_MODE=oidc_only) nothing can redeem a
// recovery code, so none is minted and the record carries an empty
// recovery_code_hash (WEB-342).
func (service *AuthService) BuildOwnerUserWithRecovery(email string, rawPassword string, localSignInEnabled bool, createdAt time.Time) (models.User, string, error) {
	passwordHash, err := hashPassword(rawPassword)
	if err != nil {
		return models.User{}, "", err
	}
	recoveryCode, recoveryHash := "", ""
	if localSignInEnabled {
		recoveryCode, recoveryHash, err = GenerateRecoveryCodeHash()
		if err != nil {
			return models.User{}, "", err // codecov:ignore -- crypto/rand failure, not reachable in tests
		}
	}
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	user := models.User{
		Email:              email,
		PasswordHash:       passwordHash,
		RecoveryCodeHash:   recoveryHash,
		LocalAuthEnabled:   true,
		AuthSessionVersion: 1,
		Role:               models.RoleOwner,
		CycleLength:        models.DefaultCycleLength,
		PeriodLength:       models.DefaultPeriodLength,
		AutoPeriodFill:     models.DefaultAutoPeriodFill,
		CreatedAt:          createdAt,
	}
	return user, recoveryCode, nil
}

func (service *AuthService) BuildOIDCOwnerUser(email string, createdAt time.Time) (models.User, error) {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	return models.User{
		Email:              email,
		PasswordHash:       "",
		RecoveryCodeHash:   "",
		LocalAuthEnabled:   false,
		AuthSessionVersion: 1,
		Role:               models.RoleOwner,
		CycleLength:        models.DefaultCycleLength,
		PeriodLength:       models.DefaultPeriodLength,
		AutoPeriodFill:     models.DefaultAutoPeriodFill,
		CreatedAt:          createdAt,
	}, nil
}

func (service *AuthService) AuthenticateCredentials(ctx context.Context, email string, password string) (models.User, error) {
	// An address two accounts share is refused exactly as an unknown
	// one — same sentinel, same bcrypt spend — so the duplicate stays
	// invisible and neither account is picked for the caller.
	user, found, err := resolveUniqueUserByEmail(ctx, service.users, email)
	if err != nil || !found {
		equalizeAuthCredentialsTiming(password)
		return models.User{}, ErrAuthInvalidCreds
	}
	if !user.LocalAuthEnabled || strings.TrimSpace(user.PasswordHash) == "" {
		equalizeAuthCredentialsTiming(password)
		return models.User{}, ErrAuthInvalidCreds
	}
	matchedPassword, matched := matchPasswordHash(user.PasswordHash, password)
	if !matched {
		// The comparison above spends only the work the STORED hash carries.
		// An account whose hash predates the current cost is therefore rejected
		// measurably faster than an address with no account, which pays a full
		// passwordHashCost comparison in the equalized branches above — the
		// account-enumeration oracle in reverse. Buy the difference here.
		topUpAuthCredentialsTiming(user.PasswordHash, password)
		return models.User{}, ErrAuthInvalidCreds
	}
	if err := ValidateSupportedWebUser(&user); err != nil {
		return models.User{}, err
	}
	service.rehashPasswordIfStale(ctx, &user, matchedPassword)
	return user, nil
}

// rehashPasswordIfStale opportunistically re-hashes a valid password whose
// stored bcrypt cost is below passwordHashCost, so the effective cost floor
// rises for pre-existing accounts without forcing a reset. It runs only after
// a successful CompareHashAndPassword (the plaintext is proven), rewrites the
// hash in place via UpgradePasswordHashCAS (no auth_session_version bump — the
// credential itself is unchanged), and mutates user.PasswordHash only when the
// write applied, so a caller that persists the struct sees what is stored.
//
// The write is conditional on the hash this login compared against: a
// password change or reset that lands between that compare and the write
// wins, and the upgrade is dropped rather than restoring the old password over
// the new one. The login itself still succeeds; the session minted from the
// stale read dies anyway, because every other password_hash writer bumps
// auth_session_version.
//
// Best-effort by design: a costing/read error, a failed write and a lost race
// are all swallowed so none can turn a valid login into a failure. On the
// next login the upgrade is simply retried.
//
// password is the candidate that MATCHED (matchPasswordHash), never the raw
// input: an account whose hash holds the trimmed legacy form, signed into with
// the same value padded, must be rehashed from the trimmed form it still signs
// in with.
func (service *AuthService) rehashPasswordIfStale(ctx context.Context, user *models.User, password string) {
	if user == nil || user.ID == 0 {
		return
	}
	cost, err := passwordHashStoredCost(user.PasswordHash)
	if err != nil || cost >= passwordHashCost {
		return
	}
	upgraded, err := hashPassword(password)
	if err != nil {
		return // codecov:ignore -- bcrypt only errors on an out-of-range cost
	}
	applied, err := service.users.UpgradePasswordHashCAS(ctx, user.ID, user.PasswordHash, upgraded)
	if err != nil || !applied {
		return
	}
	user.PasswordHash = upgraded
}

// FindUserByEmailRecoveryCodeAndPassword resolves the account behind a recovery
// reset. It requires BOTH the account's current password and its recovery code:
// the code is the substitute for the second factor, never for the first, so one
// captured secret can no longer rewrite the password and mint a session.
//
// Every rejection returns the one ErrRecoveryCodeNotFound, and every rejection
// spends the same bcrypt work as every OTHER rejection — two comparisons at
// passwordHashCost. Where the row exists and its stored hashes were minted
// below that cost, topUpRecoveryLookupTiming buys the shortfall back, so a
// wrong code costs what an address with no account at all costs. A SUCCESS is
// deliberately not held to that total: it runs no top-up, so an account still
// carrying pre-raise hashes verifies more cheaply than it is rejected. Nothing
// leaks by that — reaching the success path already requires both secrets.
//
// The operands are therefore never short-circuited against each other: when the row
// exists, both comparisons run and only their combined result decides, and when
// it does not, equalizeRecoveryCodeLookupTiming spends both against the fixed
// placeholders. A password compare skipped after a failed code compare (or the
// reverse) would be a timing oracle telling an attacker which of the two
// secrets they got right — and, through the code operand, whether the account
// exists at all.
func (service *AuthService) FindUserByEmailRecoveryCodeAndPassword(ctx context.Context, email string, code string, password string) (*models.User, error) {
	normalizedEmail := NormalizeAuthEmail(email)
	if normalizedEmail == "" {
		return nil, ErrRecoveryCodeNotFound
	}
	user, found, err := resolveUniqueUserByEmail(ctx, service.users, normalizedEmail)
	var ambiguous *AmbiguousEmailError
	if errors.As(err, &ambiguous) {
		// Refused as an unknown address, for the reason AuthenticateCredentials
		// gives; the error names the matching ids and must not travel further.
		found, err = false, nil
	}
	if err != nil {
		return nil, err
	}
	if !found {
		equalizeRecoveryCodeLookupTiming(code, password)
		return nil, ErrRecoveryCodeNotFound
	}

	hash := strings.TrimSpace(user.RecoveryCodeHash)
	passwordHash := strings.TrimSpace(user.PasswordHash)
	if !user.LocalAuthEnabled || hash == "" || passwordHash == "" {
		equalizeRecoveryCodeLookupTiming(code, password)
		return nil, ErrRecoveryCodeNotFound
	}
	recoveryCodeMatches := bcrypt.CompareHashAndPassword([]byte(hash), []byte(NormalizeRecoveryCode(code))) == nil
	_, passwordMatches := matchPasswordHash(passwordHash, password)
	if !recoveryCodeMatches || !passwordMatches {
		// Both comparisons ran, but each spent only the work ITS stored hash
		// carries, while equalizeRecoveryCodeLookupTiming above always spends
		// two passwordHashCost comparisons. An account holding hashes minted
		// before the current cost would answer faster than "no such address" —
		// and unlike passwords, a recovery-code hash is never re-minted on a
		// successful use, so a stale cost stays stale. Buy the difference.
		topUpRecoveryLookupTiming(hash, code, passwordHash, password)
		return nil, ErrRecoveryCodeNotFound
	}
	if err := ValidateSupportedWebUser(&user); err != nil {
		return nil, ErrRecoveryCodeNotFound
	}
	return &user, nil
}

// VerifyStoredRecoveryCode reports whether a presented recovery code matches a
// stored bcrypt recovery-code hash. The code is compared exactly as presented:
// the register-pickup flow feeds the server-minted value carried by its sealed
// payload, so normalizing here would only widen what a payload can match.
// User-typed recovery input goes through the normalizing email+code lookup
// above instead. A malformed or empty hash fails closed.
func (service *AuthService) VerifyStoredRecoveryCode(hash string, code string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(code)) == nil
}

// BuildPasswordResetToken forwards to the package-level builder. storedHash is
// the account's bcrypt hash from the row — every caller passes user.PasswordHash
// — and it is fingerprinted, not re-hashed. See PasswordStateFingerprint.
// sessionVersion is the same row's auth_session_version, the epoch the grant
// is bound to. purpose must be one of the PasswordResetTokenPurpose* constants.
func (service *AuthService) BuildPasswordResetToken(secretKey []byte, userID uint, storedHash string, sessionVersion int, purpose string, ttl time.Duration, now time.Time) (string, error) {
	epoch, err := service.SessionEpoch()
	if err != nil {
		return "", err
	}
	return BuildPasswordResetToken(secretKey, userID, storedHash, sessionVersion, epoch, purpose, ttl, now)
}

// BuildPasswordResetTokenAfterSecondFactor forwards to the package-level
// builder of the same name.
func (service *AuthService) BuildPasswordResetTokenAfterSecondFactor(secretKey []byte, userID uint, storedHash string, sessionVersion int, purpose string, secondFactor string, ttl time.Duration, now time.Time) (string, error) {
	epoch, err := service.SessionEpoch()
	if err != nil {
		return "", err
	}
	return BuildPasswordResetTokenAfterSecondFactor(secretKey, userID, storedHash, sessionVersion, epoch, purpose, secondFactor, ttl, now)
}

func (service *AuthService) BuildAuthSessionTokenWithSessionID(secretKey []byte, userID uint, role string, sessionVersion int, ttl time.Duration, now time.Time) (string, string, error) {
	epoch, err := service.SessionEpoch()
	if err != nil {
		return "", "", err
	}
	return BuildAuthSessionTokenWithVersionAndSessionID(secretKey, userID, role, sessionVersion, epoch, ttl, now)
}

func (service *AuthService) ResolveUserByAuthSessionToken(ctx context.Context, secretKey []byte, rawToken string, now time.Time) (*models.User, error) {
	user, _, err := service.ResolveAuthSession(ctx, secretKey, rawToken, now)
	return user, err
}

func (service *AuthService) ResolveAuthSession(ctx context.Context, secretKey []byte, rawToken string, now time.Time) (*models.User, *AuthSessionClaims, error) {
	return service.resolveAuthSession(ctx, service.sessionIdleLimits, secretKey, rawToken, now)
}

// ResolveAuthSessionForSignOut is ResolveAuthSession for a request that does
// nothing but end the session: it makes every check except the idle limit. An
// owner who comes back to an open page and signs out must get the whole
// sign-out, the other devices and the provider session included, not a refusal
// that looks the same.
func (service *AuthService) ResolveAuthSessionForSignOut(ctx context.Context, secretKey []byte, rawToken string, now time.Time) (*models.User, *AuthSessionClaims, error) {
	limits := service.sessionIdleLimits
	limits.ForSignOut = true
	return service.resolveAuthSession(ctx, limits, secretKey, rawToken, now)
}

func (service *AuthService) resolveAuthSession(ctx context.Context, limits models.AuthSessionIdleLimits, secretKey []byte, rawToken string, now time.Time) (*models.User, *AuthSessionClaims, error) {
	claims, err := service.verifyAuthSessionTokenWithoutStorage(secretKey, rawToken, now)
	if err != nil {
		return nil, nil, err
	}

	user, found, err := service.users.FindByIDOptional(ctx, claims.UserID)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrAuthSessionLookupFailed, err)
	}
	if !found {
		return nil, nil, ErrAuthInvalidCreds
	}
	if forcedResetPending(user) {
		return nil, nil, ErrAuthSessionTokenRevoked
	}
	if !AuthSessionVersionsMatch(claims.SessionVersion, user.AuthSessionVersion) {
		return nil, nil, ErrAuthSessionTokenRevoked
	}
	if err := ValidateSupportedWebUser(&user); err != nil {
		return nil, nil, err
	}
	if limits.ForSignOut {
		limits.PastLimit = &claims.PastIdleLimit
	}
	// Per-device revocation: a session its owner ended is refused even though
	// the account version still matches it.
	if err := service.checkAuthSessionRegistry(ctx, limits, claims, now); err != nil {
		return nil, nil, err
	}
	return &user, claims, nil
}

// AuthSessionTokenOwnerWithoutStorage returns the account a session token names
// when the token passes every check ResolveAuthSession makes before it reads the
// account row: signature, expiry, lifetime policy and session epoch. A token
// this accepts may still be revoked by its account's version, so it never stands
// in for ResolveAuthSession where access is decided; it serves a choice that has
// to be made before any storage is reachable, such as a request's body cap.
func (service *AuthService) AuthSessionTokenOwnerWithoutStorage(secretKey []byte, rawToken string, now time.Time) (uint, bool) {
	claims, err := service.verifyAuthSessionTokenWithoutStorage(secretKey, rawToken, now)
	if err != nil {
		return 0, false
	}
	return claims.UserID, true
}

func (service *AuthService) verifyAuthSessionTokenWithoutStorage(secretKey []byte, rawToken string, now time.Time) (*AuthSessionClaims, error) {
	claims, err := ParseAuthSessionToken(secretKey, rawToken, now)
	if err != nil {
		return nil, err
	}
	if !authSessionLifetimeWithinPolicy(claims, service.sessionLifetimeCeiling()) {
		return nil, ErrAuthSessionLifetimeOverPolicy
	}
	// The epoch outranks the user row: a restore rolls back the version and the
	// id counter, so a token from before it can name a row that exists, at the
	// version it carries, for a different owner. Absent, empty and mismatched
	// all refuse; an unconfigured service refuses everything.
	if !service.SessionEpochCurrent(claims.Epoch) {
		return nil, ErrAuthSessionTokenRevoked
	}
	return claims, nil
}

// ParsePasswordResetGrant is ParsePasswordResetToken plus the session-epoch
// check: a grant minted before a restore, or without the claim, is refused
// like any other invalid one. Every reader that acts on a grant's contents —
// the redeem (ResolveUserByResetToken), the page that decides whether to show
// the form, and the local-sign-in gate (PasswordResetTokenRefusedByLocalAuthGate)
// — goes through it, so none of them can honour one the epoch no longer
// covers. The bare ParsePasswordResetToken has no production caller besides it.
func (service *AuthService) ParsePasswordResetGrant(secretKey []byte, rawToken string, now time.Time) (*PasswordResetClaims, error) {
	claims, err := ParsePasswordResetToken(secretKey, rawToken, now)
	if err != nil {
		return nil, err
	}
	if !service.SessionEpochCurrent(claims.Epoch) {
		return nil, ErrPasswordResetTokenInvalidSessionEpoch
	}
	return claims, nil
}

func (service *AuthService) ResolveUserByResetToken(ctx context.Context, secretKey []byte, rawToken string, now time.Time) (*models.User, error) {
	user, _, err := service.resolveUserAndGrantByResetToken(ctx, secretKey, rawToken, now)
	return user, err
}

// resolveUserAndGrantByResetToken is ResolveUserByResetToken that also hands
// back the parsed grant, so the redeem reads the token's signed purpose from the
// very parse that vouched for the user instead of parsing the token again.
func (service *AuthService) resolveUserAndGrantByResetToken(ctx context.Context, secretKey []byte, rawToken string, now time.Time) (*models.User, *PasswordResetClaims, error) {
	claims, err := service.ParsePasswordResetGrant(secretKey, rawToken, now)
	if err != nil {
		return nil, nil, ErrInvalidResetToken
	}

	user, err := service.users.FindByID(ctx, claims.UserID)
	if err != nil {
		return nil, nil, ErrInvalidResetToken
	}
	if !user.LocalAuthEnabled || strings.TrimSpace(user.PasswordHash) == "" {
		return nil, nil, ErrInvalidResetToken
	}
	if !IsPasswordStateFingerprintMatch(claims.PasswordState, user.PasswordHash) {
		return nil, nil, ErrInvalidResetToken
	}
	// The grant dies with the epoch it was minted in: a recovery-code rotation,
	// a session revocation or any other posture change bumps
	// auth_session_version, and none of them touches the password hash the
	// fingerprint above sees. A posture change landing between this read and
	// the write is caught by the compare-and-swap in
	// ResetPasswordAndRotateRecoveryCodeCAS, which keys on this row's version
	// as well as its password hash.
	if !AuthSessionVersionsMatch(claims.SessionVersion, user.AuthSessionVersion) {
		return nil, nil, ErrInvalidResetToken
	}
	// A forced reset of an account with TOTP on is minted only after its
	// second-factor challenge, and the token names the factor that passed. One
	// naming none was minted on a single factor — by a release before the
	// challenge, still inside its TTL after an upgrade that keeps the session
	// epoch — and redeems to nothing: the owner signs in again and meets the
	// challenge.
	if isForcedPasswordResetPurpose(claims.Purpose) && user.TOTPEnabled && claims.SecondFactor == "" {
		return nil, nil, ErrInvalidResetToken
	}
	if err := ValidateSupportedWebUser(&user); err != nil {
		return nil, nil, ErrInvalidResetToken
	}
	return &user, claims, nil
}

// RecoveryCodeDelivery seals everything that hands a freshly rotated recovery
// code to its owner: the one-time reveal, and the re-issued session the reveal
// is claimed under. The rotating write calls it after the write and before the
// commit, with user already carrying the stored values (the session version
// re-read from the row); an error rolls the rotation back, so the account keeps
// its previous code rather than committing one nobody can be shown.
type RecoveryCodeDelivery func(user *models.User, recoveryCode string) error

// ErrRecoveryCodeDeliveryRequired refuses a rotation that names no delivery:
// the code it would mint could never reach anyone.
var ErrRecoveryCodeDeliveryRequired = errors.New("recovery code delivery is required")

// ErrRecoveryCodeUnredeemable refuses minting a recovery code where local
// sign-in is off (OIDC_LOGIN_MODE=oidc_only): both of its consumers refuse
// there, so the code would be a promise nothing honours (WEB-340).
var ErrRecoveryCodeUnredeemable = errors.New("recovery code cannot be redeemed with local sign-in disabled")

// RegenerateRecoveryCode rotates the account's recovery code and revokes its
// sessions. On success user carries the rotated row; on any error, including
// one from deliver, nothing was written and user is unchanged.
func (service *AuthService) RegenerateRecoveryCode(ctx context.Context, user *models.User, localSignInEnabled bool, deliver RecoveryCodeDelivery) (string, error) {
	if user == nil {
		return "", ErrAuthUserRequired
	}
	if !localSignInEnabled {
		return "", ErrRecoveryCodeUnredeemable
	}
	if deliver == nil {
		return "", ErrRecoveryCodeDeliveryRequired
	}
	recoveryCode, recoveryHash, err := GenerateRecoveryCodeHash()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrRecoveryCodeGenerate, err)
	}
	staged := *user
	if err := service.users.UpdateRecoveryCodeHashAndRevokeSessions(ctx, user.ID, NormalizeAuthSessionVersion(user.AuthSessionVersion), recoveryHash, func(sessionVersion int) error {
		staged.RecoveryCodeHash = recoveryHash
		staged.AuthSessionVersion = sessionVersion
		return deliver(&staged, recoveryCode)
	}); err != nil {
		if errors.Is(err, ErrAuthSessionVersionChanged) {
			return "", ErrAuthSessionVersionChanged
		}
		return "", fmt.Errorf("%w: %v", ErrRecoveryCodeUpdate, err)
	}
	*user = staged
	return recoveryCode, nil
}

// ClaimRecoveryCodeReveal consumes the account's one-time recovery-code reveal
// and reports whether THIS call is the one that got it. False means the reveal
// was already spent — a replayed sealed cookie, a second tab, a browser that
// re-issued the request — and the caller must show nothing.
//
// The transport half (retracting the sealed cookie in the reveal response) asks
// the browser to forget the value and cannot bind a client that kept it; this
// mark is the half that holds.
//
// A zero userID is refused here, before the repository is reached: an absent
// owner id is invalid input, not a claim that applies to whichever row comes
// first. The compare-and-set below would match no row either — the guard makes
// the refusal explicit rather than resting on that.
func (service *AuthService) ClaimRecoveryCodeReveal(ctx context.Context, userID uint, revealedAt time.Time) (bool, error) {
	if userID == 0 {
		return false, ErrAuthUserRequired
	}
	return service.users.ClaimRecoveryCodeReveal(ctx, userID, revealedAt)
}

func (service *AuthService) RevokeAuthSessions(ctx context.Context, userID uint) error {
	if userID == 0 {
		return ErrAuthUserRequired
	}
	return service.users.BumpAuthSessionVersion(ctx, userID)
}

// equalizeRecoveryCodeLookupTiming spends, on the early-return paths of the
// recovery lookup, the bcrypt compute of BOTH operands the reset route now
// verifies — the recovery code and the account password. Equalizing only the
// code would make "this address has no account" measurably cheaper than a wrong
// password on a real account by one whole cost-12 comparison, which is the
// account-enumeration oracle this route must not have.
//
// The password operand spends one comparison per passwordCandidates entry, the
// count the real compare spends (matchPasswordHash): an input with edge
// whitespace costs an existing account two comparisons, so a missing one has to
// cost two as well.
func equalizeRecoveryCodeLookupTiming(code string, password string) {
	_ = authTimingEqualizerCompare([]byte(recoveryCodeTimingEqualizationHash), []byte(NormalizeRecoveryCode(code)))
	for _, candidate := range passwordCandidates(password) {
		_ = authTimingEqualizerCompare([]byte(credentialsTimingEqualizationHash), []byte(candidate))
	}
}

// equalizeAuthCredentialsTiming runs a bcrypt comparison against a fixed
// placeholder hash so AuthenticateCredentials spends comparable time on every
// path. Without it, the early "user not found" / "local auth disabled" returns
// short-circuit before any bcrypt work and leak account existence through
// response timing (CWE-208 / CWE-204).
//
// Declared as a var so tests can replace it with an invocation counter,
// asserting "bcrypt was called" without measuring wall-clock time (which is
// flake-prone on shared CI runners). Production code never reassigns this.
var equalizeAuthCredentialsTiming = func(password string) {
	// One comparison per candidate, the count the real compare spends
	// (matchPasswordHash): an input with edge whitespace costs an existing
	// account two comparisons, so an unknown address must cost two.
	for _, candidate := range passwordCandidates(password) {
		_ = authTimingEqualizerCompare([]byte(credentialsTimingEqualizationHash), []byte(candidate))
	}
}

// authTimingEqualizerCompare is the single seam through which the local-auth
// equalizers — login, registration, recovery lookup and settings re-auth —
// spend their bcrypt work. It exists because swapping an equalizer var proves
// nothing about its BODY, and reading a func-declared one's cost off the
// placeholder CONSTANT proves nothing about the comparisons it makes: both
// once left an emptied body with the suite green. Swapping this instead drives
// the shipped body and accounts the comparisons it actually makes, the way
// timingTopUpCompare does for the top-up half. Production code never
// reassigns this; TestTimingEqualizerVarsSpendThroughASeam fails if it does.
var authTimingEqualizerCompare = bcrypt.CompareHashAndPassword

// equalizeRegistrationTiming mirrors the bcrypt work BuildOwnerUserWithRecovery
// performs on a fresh registration (password hash + recovery-code hash) so the
// duplicate-email branch of RegisterOwner spends comparable time and an attacker
// cannot tell a new email from an existing one through POST /api/v1/users
// response latency. Declared as a var for the same test-substitution reason as
// equalizeAuthCredentialsTiming.
var equalizeRegistrationTiming = func(password string) {
	_ = authTimingEqualizerCompare([]byte(credentialsTimingEqualizationHash), []byte(password))
	_ = authTimingEqualizerCompare([]byte(recoveryCodeTimingEqualizationHash), []byte(password))
}

// timingTopUpPlaceholderInput is the value the top-up placeholder hashes below
// are minted from. It is not a credential and cannot become one: the hashes it
// produces are only ever compared with the result discarded, and every real
// verification in this package compares against a hash read from the row.
const timingTopUpPlaceholderInput = "ovumcy timing equalization placeholder"

// timingTopUpHashesByCost holds one placeholder bcrypt hash per cost below
// passwordHashCost. A comparison against a hash at cost k spends ~2^k units of
// bcrypt work, so this table is what lets a rejection buy exactly the work a
// legacy stored hash did not spend (see bcryptCostTopUpSchedule).
//
// The hashes are MINTED, never pasted in as constants: hand-written literals
// would stay pinned to today's passwordHashCost, so raising the constant would
// silently leave the new top cost unpaid and reopen the gap this table closes.
// The one-time price is the sum of 2^k for k = bcrypt.MinCost ..
// passwordHashCost-1, which is just under a single passwordHashCost hash —
// roughly one login's work, paid once at startup and never per request.
var timingTopUpHashesByCost = mintTimingTopUpHashes()

func mintTimingTopUpHashes() map[int][]byte {
	minted := make(map[int][]byte, passwordHashCost-bcrypt.MinCost)
	for cost := bcrypt.MinCost; cost < passwordHashCost; cost++ {
		hash, err := bcrypt.GenerateFromPassword([]byte(timingTopUpPlaceholderInput), cost)
		if err != nil {
			continue // codecov:ignore -- bcrypt only errors on an out-of-range cost; spendBcryptCostTopUp overpays a missing entry rather than under-paying it
		}
		minted[cost] = hash
	}
	return minted
}

// bcryptCostTopUpSchedule names the costs at which dummy bcrypt work has to be
// spent so that a comparison already made against a hash at storedCost adds up
// to the work of a comparison at passwordHashCost.
//
// bcrypt work is exponential in the cost — a comparison at cost c spends ~2^c
// units — and the deficit 2^passwordHashCost - 2^c is exactly the sum of 2^k
// for k = c .. passwordHashCost-1. One dummy comparison at each of those costs
// therefore pays the deficit precisely. The schedule is derived from
// passwordHashCost and the observed stored cost, never from a fixed pair, so
// raising the constant widens it without a second edit.
//
// A stored cost at or above passwordHashCost owes nothing. A cost below
// bcrypt.MinCost cannot come out of bcrypt.Cost (it rejects such a hash
// outright); it is clamped so the schedule stays finite either way.
func bcryptCostTopUpSchedule(storedCost int) []int {
	if storedCost < bcrypt.MinCost {
		storedCost = bcrypt.MinCost
	}
	if storedCost >= passwordHashCost {
		return nil
	}

	schedule := make([]int, 0, passwordHashCost-storedCost)
	for cost := storedCost; cost < passwordHashCost; cost++ {
		schedule = append(schedule, cost)
	}
	return schedule
}

// timingTopUpCompare is the single point at which the top-up spends bcrypt
// work. Declared as a var for the same test-substitution reason as the
// equalize* helpers, but used differently: a guard WRAPS it to account the work
// spendBcryptCostTopUp actually spends, rather than recomputing that work from
// bcryptCostTopUpSchedule. Recomputing it would only prove the schedule is
// consistent with itself, and would stay green if the loop below stopped
// comparing altogether. Production code never reassigns it.
var timingTopUpCompare = func(hash []byte, operand []byte) {
	_ = bcrypt.CompareHashAndPassword(hash, operand)
}

// spendBcryptCostTopUp pays, against placeholder hashes, the bcrypt work a real
// comparison against storedHash left unspent relative to passwordHashCost. Like
// the equalize* helpers it never authenticates anyone: every result is
// discarded, and the placeholders are minted from a fixed non-credential input.
//
// fullCostPlaceholder is the caller's own passwordHashCost placeholder, spent
// whole when the stored hash is unparseable — there bcrypt.CompareHashAndPassword
// rejected the hash without running the KDF at all, so the entire cost is owed
// rather than a deficit, and a zero-work rejection would be the loudest signal
// of the three.
func spendBcryptCostTopUp(storedHash string, operand string, fullCostPlaceholder string) {
	storedCost, err := passwordHashStoredCost(storedHash)
	if err != nil {
		timingTopUpCompare([]byte(fullCostPlaceholder), []byte(operand))
		return
	}

	for _, topUpCost := range bcryptCostTopUpSchedule(storedCost) {
		placeholder, ok := timingTopUpHashesByCost[topUpCost]
		if !ok {
			// Unreachable: the table covers every cost a schedule can name.
			// If it ever does not, overpay by a full comparison instead of
			// silently skipping the work.
			timingTopUpCompare([]byte(fullCostPlaceholder), []byte(operand)) // codecov:ignore -- unreachable while the table covers bcrypt.MinCost..passwordHashCost-1
			return
		}
		timingTopUpCompare(placeholder, []byte(operand))
	}
}

// topUpAuthCredentialsTiming closes the login half of the same gap the
// equalize* helpers close: the early-return branches of AuthenticateCredentials
// always spend a passwordHashCost comparison, while the real comparison spends
// only what the stored hash carries. Declared as a var for the same
// test-substitution reason as equalizeAuthCredentialsTiming — production code
// never reassigns it.
var topUpAuthCredentialsTiming = func(storedHash string, password string) {
	topUpPasswordCandidates(storedHash, password)
}

// topUpPasswordCandidates pays the cost deficit once per passwordCandidates
// entry, because the real compare (matchPasswordHash) spent its stored-cost work
// once per entry: an input with edge whitespace leaves two deficits, not one.
func topUpPasswordCandidates(storedHash string, password string) {
	for _, candidate := range passwordCandidates(password) {
		spendBcryptCostTopUp(storedHash, candidate, credentialsTimingEqualizationHash)
	}
}

// topUpRecoveryLookupTiming is the recovery-lookup counterpart: it tops up both
// operands equalizeRecoveryCodeLookupTiming spends at full cost, each against
// its own placeholder, so a rejection costs the same whether the address has no
// account or the account's stored hashes predate the current cost. The code is
// normalized exactly as the real comparison normalizes it.
var topUpRecoveryLookupTiming = func(recoveryHash string, code string, passwordHash string, password string) {
	spendBcryptCostTopUp(recoveryHash, NormalizeRecoveryCode(code), recoveryCodeTimingEqualizationHash)
	topUpPasswordCandidates(passwordHash, password)
}

// ResetPasswordAndRotateRecoveryCodeCAS is the single-use variant of
// ResetPasswordAndRotateRecoveryCode used by the password-reset flow.
// oldPasswordHash must be the hash that was current when the reset token was
// issued (sourced from the resolved user before any write).
//
// The UPDATE carries the predicate
// `WHERE id = ? AND password_hash = oldPasswordHash AND auth_session_version =
// <the version on user>`. Concurrent or replayed redeems both reach the
// UPDATE, but only one sees RowsAffected == 1; the loser receives
// ErrResetTokenAlreadyConsumed. The version term closes the window between
// resolving the token (which checks the version) and this write: a revocation
// or posture change landing in between makes the reset lose too.
//
// deliver runs inside the write's transaction, before its commit (see
// RecoveryCodeDelivery); an error from it leaves the row, and user, unchanged.
//
// With localSignInEnabled false (OIDC_LOGIN_MODE=oidc_only) nothing can redeem
// a recovery code, so none is minted: the write stores an empty
// recovery_code_hash and deliver receives an empty code (WEB-342).
func (service *AuthService) ResetPasswordAndRotateRecoveryCodeCAS(ctx context.Context, user *models.User, oldPasswordHash string, newPassword string, localSignInEnabled bool, deliver RecoveryCodeDelivery) (string, error) {
	if user == nil {
		return "", ErrAuthUserRequired // codecov:ignore -- defensive; callers always pass a resolved user
	}
	if deliver == nil {
		return "", ErrRecoveryCodeDeliveryRequired
	}

	passwordHash, err := hashPassword(newPassword)
	if err != nil {
		return "", err // codecov:ignore -- bcrypt only errors on an out-of-range cost
	}
	recoveryCode, recoveryHash := "", ""
	if localSignInEnabled {
		recoveryCode, recoveryHash, err = GenerateRecoveryCodeHash()
		if err != nil {
			return "", err // codecov:ignore -- crypto/rand failure, not reachable in tests
		}
	}

	// CAS predicate prevents concurrent / replayed redeems.
	staged := *user
	if err := service.users.UpdatePasswordRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, oldPasswordHash, NormalizeAuthSessionVersion(user.AuthSessionVersion), passwordHash, recoveryHash, func(sessionVersion int) error {
		staged.PasswordHash = passwordHash
		staged.RecoveryCodeHash = recoveryHash
		staged.LocalAuthEnabled = true
		staged.AuthSessionVersion = sessionVersion
		staged.MustChangePassword = false
		return deliver(&staged, recoveryCode)
	}); err != nil {
		return "", err
	}
	*user = staged

	return recoveryCode, nil
}

// ResetPasswordKeepRecoveryCodeCAS is ResetPasswordAndRotateRecoveryCodeCAS for
// an operator-forced reset of an account with two-factor on: same predicate and
// same atomic session-version bump, but no recovery code is minted and the
// stored one (hash and reveal mark) is not touched. deliver runs inside the
// write's transaction with an empty code, so only the re-issued session is
// sealed.
func (service *AuthService) ResetPasswordKeepRecoveryCodeCAS(ctx context.Context, user *models.User, oldPasswordHash string, newPassword string, deliver RecoveryCodeDelivery) error {
	if user == nil {
		return ErrAuthUserRequired // codecov:ignore -- defensive; callers always pass a resolved user
	}
	if deliver == nil {
		return ErrRecoveryCodeDeliveryRequired
	}

	passwordHash, err := hashPassword(newPassword)
	if err != nil {
		return err // codecov:ignore -- bcrypt only errors on an out-of-range cost
	}

	staged := *user
	if err := service.users.UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx, user.ID, oldPasswordHash, NormalizeAuthSessionVersion(user.AuthSessionVersion), passwordHash, func(sessionVersion int) error {
		staged.PasswordHash = passwordHash
		staged.LocalAuthEnabled = true
		staged.AuthSessionVersion = sessionVersion
		staged.MustChangePassword = false
		return deliver(&staged, "")
	}); err != nil {
		return err
	}
	*user = staged

	return nil
}
