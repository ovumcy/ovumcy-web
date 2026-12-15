package services

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var ErrLoginResetTokenIssue = errors.New("login reset token issue")
var ErrAuthLoginRateLimited = errors.New("auth login rate limited")

// ErrAuthSecondFactorUnavailable refuses a sign-in whose account has TOTP
// enrolled but a stored secret that no longer decrypts (a SECRET_KEY rotation
// or loss). No session or reset token is issued on the first factor alone
// (WEB-621); the way back is the recovery-code reset or the operator's
// `reset-password --full`.
var ErrAuthSecondFactorUnavailable = errors.New("auth second factor unavailable")

type LoginAuthService interface {
	AuthenticateCredentials(ctx context.Context, email string, password string) (models.User, error)
}

type LoginResetTokenIssuer interface {
	IssueResetTokenForUser(secretKey []byte, user *models.User, purpose string, ttl time.Duration, now time.Time) (string, error)
}

type LoginService struct {
	auth          LoginAuthService
	reset         LoginResetTokenIssuer
	attemptPolicy *AuthAttemptPolicy
	// totp is consulted instead of the raw TOTPEnabled column so an
	// enrolled-but-unverifiable secret is never treated as "no second
	// factor" or "second factor, forever." Nil in tests that construct a
	// LoginService directly and never call SetTOTPVerifier: Authenticate
	// then falls back to the pre-existing TOTPEnabled-only check, which is
	// exactly today's behaviour for those tests. Production always wires a
	// real *TOTPService via SetTOTPVerifier in bootstrap.
	totp TOTPFactorVerifier
}

// Why a sign-in was routed to the forced reset; the reset_required security
// event carries it. An operator flag is the only cause since WEB-621: an
// unverifiable second factor is refused, never reset on the password alone.
const ResetCauseMustChangePassword = "must_change_password"

// forcedResetCause is "" when the account is not routed to the forced reset.
func forcedResetCause(mustChangePassword bool) string {
	if mustChangePassword {
		return ResetCauseMustChangePassword
	}
	return ""
}

// secondFactorUnavailable reports an account whose enrolled TOTP secret does
// not decrypt and that no operator flag routes to the forced reset: sign-in
// cannot satisfy its second factor, so it is refused (WEB-621).
func secondFactorUnavailable(user models.User, totp TOTPFactorVerifier) bool {
	return !user.MustChangePassword && user.TOTPEnabled && totp != nil && totp.Unverifiable(user)
}

type LoginResult struct {
	User                  models.User
	RequiresPasswordReset bool
	ResetCause            string
	ResetToken            string
	RequiresTOTP          bool
}

func NewLoginService(auth LoginAuthService, reset LoginResetTokenIssuer, limiter *AttemptLimiter) *LoginService {
	return &LoginService{
		auth:          auth,
		reset:         reset,
		attemptPolicy: NewAuthAttemptPolicy("login", limiter, DefaultLoginAttemptsLimit, DefaultLoginAttemptsWindow),
	}
}

func (service *LoginService) ConfigureAttemptLimits(attempts int, window time.Duration) {
	service.attemptPolicy.Configure(attempts, window)
}

// SetTOTPVerifier wires the derived TOTP-verifiability check Authenticate
// uses to decide between raising a 2FA challenge and refusing a second
// factor it cannot check. Called once from bootstrap with the same
// *TOTPService the 2FA handlers use, after both are constructed.
func (service *LoginService) SetTOTPVerifier(verifier TOTPFactorVerifier) {
	service.totp = verifier
}

// ResetAttempts forgives the failures of the client that just signed in. The
// caller runs it only after the cookie that carries the sign-in onward — the
// session, the TOTP-pending or the forced-reset cookie — has been issued, so a
// correct password whose sign-in then failed keeps the count it found.
// clientKey must be the one Authenticate was given. Password sign-in runs
// without a session, so only the client bucket is cleared and the account's
// identity bucket is left to age out (see AuthAttemptPolicy.ResetClient).
func (service *LoginService) ResetAttempts(clientKey string) {
	service.attemptPolicy.ResetClient(clientKey)
}

// Authenticate checks the password and routes the sign-in. It never resets
// the attempt budget, even on success: that is ResetAttempts, run by the
// caller once the sign-in has landed.
func (service *LoginService) Authenticate(
	ctx context.Context,
	secretKey []byte,
	clientKey string,
	email string,
	password string,
	resetTokenTTL time.Duration,
	now time.Time,
) (LoginResult, error) {
	normalizedEmail := NormalizeAuthEmail(email)
	// The attempt is reserved BEFORE the compare and stays booked if the compare
	// fails: a check that only reads the count would let every request that
	// arrives during the compare (a full bcrypt) pass the same count.
	//
	// Only the client bucket refuses before the compare. A spent account bucket
	// still runs it: the correct password goes on (to the second factor where
	// one is enrolled), and every other outcome is refused as rate-limited, as
	// before. Past the account budget, guessing at one account is therefore
	// bounded per client address only (WEB-617).
	reservation, admitted, identitySpent := service.attemptPolicy.ReserveClientGated(secretKey, clientKey, normalizedEmail, now)
	if !admitted {
		return LoginResult{}, ErrAuthLoginRateLimited
	}
	// An address that normalizes to nothing names no identity bucket, so the
	// attempt would be budgeted by client alone; it can also name no account.
	// Refuse it as a failed credential before any lookup.
	if normalizedEmail == "" {
		return LoginResult{}, ErrAuthInvalidCreds
	}

	// The lookup gets the SAME normalized address the budget is keyed on, so
	// the account a success is booked against is the one the failures were.
	user, err := service.auth.AuthenticateCredentials(ctx, normalizedEmail, password)
	if err != nil {
		// Fail closed: the reservation stays booked on every error but one. A
		// lookup or storage error is already answered as ErrAuthInvalidCreds by
		// AuthenticateCredentials, and an error of any other kind says nothing
		// that proves the password was right. The one refusal given its slot
		// back is the unsupported role, which AuthenticateCredentials reaches
		// only after the password compared correct.
		if errors.Is(err, ErrAuthUnsupportedRole) {
			reservation.Refund()
		}
		if identitySpent {
			return LoginResult{}, ErrAuthLoginRateLimited
		}
		return LoginResult{}, err
	}
	// The password is correct: the reservation was never a failure. The count
	// goes back to what it was; the budget is still only reset by the caller
	// once the sign-in has landed.
	reservation.Refund()

	// A correct password does not reset the budget here: the sign-in can
	// still fail below (the reset token) and in the caller (the cookie that
	// carries it onward). The caller resets through ResetAttempts once that
	// cookie is issued.
	result := LoginResult{User: user}

	// MustChangePassword is a routing flag an operator sets out of band
	// (`ovumcy reset-password <email>`) and outranks TOTP unconditionally:
	// the operator's step is the out-of-band factor.
	//
	// Without it, an enrolled TOTP whose secret does not decrypt (a SECRET_KEY
	// rotation is the common cause) can satisfy no challenge, and a reset on
	// the password alone would issue a session on one factor. Refuse instead
	// (WEB-621): the recovery-code reset or the operator path is the way back.
	if secondFactorUnavailable(user, service.totp) {
		return LoginResult{}, ErrAuthSecondFactorUnavailable
	}

	if cause := forcedResetCause(user.MustChangePassword); cause != "" {
		// Authenticate only reaches this branch after AuthenticateCredentials
		// has verified a LOCAL password, and the plain login route is
		// Authenticate's only caller (WEB-77 removed the other one, OIDC
		// link-confirm's own password challenge), so the token always
		// carries the forced-from-local purpose, never forced-from-OIDC. See
		// PasswordResetTokenPurposeForcedLocal.
		token, err := service.reset.IssueResetTokenForUser(secretKey, &user, PasswordResetTokenPurposeForcedLocal, resetTokenTTL, now)
		if err != nil {
			return LoginResult{}, ErrLoginResetTokenIssue
		}
		result.RequiresPasswordReset = true
		result.ResetCause = cause
		result.ResetToken = token
		return result, nil
	}

	// Require the factor everywhere it is verifiable: reaching here means
	// TOTP is either not enrolled, or enrolled and verifiable.
	if user.TOTPEnabled {
		result.RequiresTOTP = true
	}
	return result, nil
}
