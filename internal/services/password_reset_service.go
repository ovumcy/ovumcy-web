package services

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const (
	DefaultRecoveryAttemptsLimit  = 8
	DefaultRecoveryAttemptsWindow = 15 * time.Minute
)

var (
	ErrPasswordRecoveryRateLimited  = errors.New("password recovery rate limited")
	ErrPasswordRecoveryInputInvalid = errors.New("password recovery input invalid")
	ErrPasswordRecoveryCodeInvalid  = errors.New("password recovery code invalid")
)

type PasswordResetService struct {
	auth           *AuthService
	recoveryPolicy *AuthAttemptPolicy
}

func NewPasswordResetService(auth *AuthService, limiter *AttemptLimiter) *PasswordResetService {
	if limiter == nil {
		limiter = NewAttemptLimiter()
	}
	return &PasswordResetService{
		auth:           auth,
		recoveryPolicy: NewAuthAttemptPolicy("recovery", limiter, DefaultRecoveryAttemptsLimit, DefaultRecoveryAttemptsWindow),
	}
}

func (service *PasswordResetService) ConfigureRecoveryAttemptLimits(attempts int, window time.Duration) {
	service.recoveryPolicy.Configure(attempts, window)
}

// IssueResetTokenForUser mints a token with the given purpose. Every caller
// mints one of the two FORCED purposes — the plain login route reaches this
// via LoginService, which always passes PasswordResetTokenPurposeForcedLocal
// (WEB-77 removed the only other route that used to share this call, OIDC
// link-confirm's password challenge); the OIDC callback's own
// must-change-password branch passes PasswordResetTokenPurposeForcedOIDC
// directly. StartRecovery below is the only recovery-purpose minter and does
// not go through this method.
func (service *PasswordResetService) IssueResetTokenForUser(secretKey []byte, user *models.User, purpose string, ttl time.Duration, now time.Time) (string, error) {
	if user == nil {
		return "", ErrAuthUserRequired
	}
	return service.auth.BuildPasswordResetToken(secretKey, user.ID, user.PasswordHash, user.AuthSessionVersion, purpose, ttl, now)
}

// StartRecovery mints a password-reset token for an owner who proves TWO
// factors: the account's current password AND its recovery code. The recovery
// code stands in for the second factor (TOTP), never for the password — an
// owner whose TOTP secret stopped decrypting after a SECRET_KEY rotation still
// knows the password, while an attacker who photographed the recovery code once
// no longer holds a standing takeover credential.
//
// An address that does not normalize to a usable email is malformed input,
// visible to the caller without any lookup, and answers
// ErrPasswordRecoveryInputInvalid. Every failure past that point — unknown
// address, local auth disabled, wrong recovery code, wrong or absent password,
// unsupported role — returns the SAME ErrPasswordRecoveryCodeInvalid, so the
// route reveals neither account existence nor which operand was wrong. Every
// failure, the malformed one included, stays booked. Once the account bucket
// is spent, every outcome short of both factors verified, a storage error
// included, answers ErrPasswordRecoveryRateLimited instead.
func (service *PasswordResetService) StartRecovery(ctx context.Context, secretKey []byte, limiterKey string, email string, rawRecoveryCode string, password string, now time.Time, tokenTTL time.Duration) (token string, err error) {
	if service.auth == nil {
		return "", errors.New("auth service is required")
	}
	if now.IsZero() {
		now = time.Now()
	}

	normalizedEmail := NormalizeAuthEmail(email)
	// The attempt is reserved before any compare and stays booked on every
	// refusal and every error below, a storage error included; only a request
	// that verified both factors gives the slot back. See AttemptLimiter.Reserve.
	// As at sign-in (WEB-617), only the client bucket refuses up front: a spent
	// account bucket lets both correct factors through and refuses the rest as
	// rate-limited, so knowing the address cannot keep its owner out.
	reservation, admitted, identitySpent := service.recoveryPolicy.ReserveClientGated(secretKey, limiterKey, normalizedEmail, now)
	if !admitted {
		return "", ErrPasswordRecoveryRateLimited
	}
	verified := false
	defer func() {
		if identitySpent && !verified {
			err = ErrPasswordRecoveryRateLimited
			token = ""
		}
	}()
	if normalizedEmail == "" {
		return "", ErrPasswordRecoveryInputInvalid
	}

	code := NormalizeRecoveryCode(rawRecoveryCode)
	if err := ValidateRecoveryCodeFormat(code); err != nil {
		return "", ErrPasswordRecoveryCodeInvalid
	}

	// The password goes in as typed: the lookup tries it raw and, for an input
	// with edge whitespace, its trimmed legacy form, exactly as sign-in does
	// (matchPasswordHash).
	user, err := service.auth.FindUserByEmailRecoveryCodeAndPassword(ctx, normalizedEmail, code, password)
	if err != nil {
		if errors.Is(err, ErrRecoveryCodeNotFound) {
			return "", ErrPasswordRecoveryCodeInvalid
		}
		// A storage error is not a verdict on the operands, but the attempt stays
		// booked all the same: failing closed keeps a flapping store from being
		// a way to compare operands without drawing the budget, and it matches
		// what the sign-in flow does with the same fault.
		return "", err
	}
	// Both factors verified: the reservation was never a failure.
	reservation.Refund()
	verified = true

	token, err = service.auth.BuildPasswordResetToken(secretKey, user.ID, user.PasswordHash, user.AuthSessionVersion, PasswordResetTokenPurposeRecovery, tokenTTL, now)
	if err != nil {
		return "", err
	}

	// Unauthenticated flow: forgive this client only (see ResetClient).
	service.recoveryPolicy.ResetClient(limiterKey)
	return token, nil
}

// IssueForcedResetTokenAfterSecondFactor mints a forced reset token for an
// account with TOTP on once its second-factor challenge has passed with
// secondFactor (a PasswordResetSecondFactor* constant). Only that challenge
// calls it: a forced token naming no factor does not redeem for such an
// account (resolveUserAndGrantByResetToken).
func (service *PasswordResetService) IssueForcedResetTokenAfterSecondFactor(secretKey []byte, user *models.User, purpose string, secondFactor string, ttl time.Duration, now time.Time) (string, error) {
	if user == nil {
		return "", ErrAuthUserRequired
	}
	if !isForcedPasswordResetPurpose(purpose) || secondFactor == "" {
		return "", ErrPasswordResetTokenInvalid
	}
	return service.auth.BuildPasswordResetTokenAfterSecondFactor(secretKey, user.ID, user.PasswordHash, user.AuthSessionVersion, purpose, secondFactor, ttl, now)
}

// forcedResetKeepsRecoveryCode reports whether a redeem leaves the account's
// recovery code alone: the token is one of the two operator-forced purposes and
// the account has two-factor on, unless the token's challenge was answered with
// the recovery code, which that challenge spent. Only then does the redeem mint
// a new one (GOV-407 7-8268); an account that held no code before an
// authenticator-answered challenge is not handed one.
func forcedResetKeepsRecoveryCode(claims *PasswordResetClaims, user *models.User) bool {
	if claims == nil || user == nil || !user.TOTPEnabled || !isForcedPasswordResetPurpose(claims.Purpose) {
		return false
	}
	return claims.SecondFactor != PasswordResetSecondFactorRecoveryCode
}

// resetMustReplacePassword reports whether a redeem has to refuse the account's
// present password as the new one: the operator set that password and asked for
// another. A recovery token of an account the operator's reset still waits on
// counts too, since its redeem clears the same flag; any other recovery reset
// may keep the password.
func resetMustReplacePassword(claims *PasswordResetClaims, user *models.User) bool {
	return isForcedPasswordResetPurpose(claims.Purpose) || forcedResetPending(*user)
}

// CompleteReset redeems a reset token: it rewrites the password and rotates
// the recovery code in one compare-and-set write (an operator-forced reset of
// a two-factor account keeps the stored code instead and returns an empty one,
// unless its challenge spent it: forcedResetKeepsRecoveryCode). deliver seals the new
// session and the code's reveal before that write commits (see
// RecoveryCodeDelivery); if it fails, the reset never happened. With
// localSignInEnabled false no code is minted (ResetPasswordAndRotateRecoveryCodeCAS).
func (service *PasswordResetService) CompleteReset(ctx context.Context, secretKey []byte, rawToken string, password string, confirmPassword string, now time.Time, localSignInEnabled bool, deliver RecoveryCodeDelivery) (*models.User, string, error) {
	if service.auth == nil {
		return nil, "", errors.New("auth service is required")
	}
	if err := service.auth.ValidateResetPasswordInput(password, confirmPassword); err != nil {
		return nil, "", err
	}

	user, claims, err := service.auth.resolveUserAndGrantByResetToken(ctx, secretKey, rawToken, now)
	if err != nil {
		return nil, "", ErrInvalidResetToken
	}
	// The token has named the account, so the context-word rule can now read
	// its address; the pre-check above could not.
	if err := service.auth.ValidateResetPasswordForAccount(user.Email, password); err != nil {
		return nil, "", err
	}
	if resetMustReplacePassword(claims, user) {
		if _, unchanged := matchPasswordHash(user.PasswordHash, password); unchanged {
			return nil, "", ErrAuthPasswordUnchanged
		}
	}

	// Capture the password hash that the token was validated against before
	// the write. ResetPasswordAndRotateRecoveryCodeCAS passes it as a CAS
	// predicate so only one of any concurrent redeems of the same token can
	// win; the loser receives ErrResetTokenAlreadyConsumed.
	oldPasswordHash := user.PasswordHash

	// An operator-forced reset of an account with two-factor on keeps the
	// owner's stored code and returns none, unless its challenge spent that
	// code. A recovery-purpose token needs no such rule: it was minted only
	// after the owner's own code was spent.
	if localSignInEnabled && forcedResetKeepsRecoveryCode(claims, user) {
		if err := service.auth.ResetPasswordKeepRecoveryCodeCAS(ctx, user, oldPasswordHash, password, deliver); err != nil {
			return nil, "", err
		}
		return user, "", nil
	}

	recoveryCode, err := service.auth.ResetPasswordAndRotateRecoveryCodeCAS(ctx, user, oldPasswordHash, password, localSignInEnabled, deliver)
	if err != nil {
		return nil, "", err
	}

	return user, recoveryCode, nil
}
