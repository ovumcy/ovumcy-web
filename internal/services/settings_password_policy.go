package services

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrSettingsPasswordChangeInvalidInput = errors.New("settings password change invalid input")
	ErrSettingsPasswordMismatch           = errors.New("settings password mismatch")
	ErrSettingsInvalidCurrentPassword     = errors.New("settings invalid current password")
	ErrSettingsNewPasswordMustDiffer      = errors.New("settings new password must differ")
	ErrSettingsWeakPassword               = errors.New("settings weak password")
	ErrSettingsPasswordTooLong            = errors.New("settings password too long")
	ErrSettingsPasswordTooCommon          = errors.New("settings password too common")
	ErrSettingsPasswordHashFailed         = errors.New("settings password hash failed")
	ErrSettingsRecoveryCodeGenerateFailed = errors.New("settings recovery code generate failed")
	ErrSettingsPasswordUpdateFailed       = errors.New("settings password update failed")
	// ErrLocalPasswordSetupSecondFactorRequired refuses a local-password
	// enrollment on an account with 2FA on whose step-up verified no second
	// factor: the enrollment mints a recovery code, which turns 2FA off.
	ErrLocalPasswordSetupSecondFactorRequired = errors.New("local password setup second factor required")
)

func (service *SettingsService) ValidatePasswordChange(user *models.User, currentPassword string, newPassword string, confirmPassword string) error {
	passwordHash := reauthPasswordHash(user)

	// The two refusals above this line are decided by what the caller itself
	// submitted, so their latency tells it nothing it did not already know —
	// and equalizing them would spend a full passwordHashCost bcrypt on a
	// branch the re-auth budget gives its reservation back for (the caller
	// reserved the attempt before this ran, and reauthRefusalSpentACompare does
	// not count these refusals as a compare), i.e. CPU no re-auth budget caps.
	// Only the account-state branch below is equalized.
	if currentPassword == "" || newPassword == "" || confirmPassword == "" {
		return ErrSettingsPasswordChangeInvalidInput
	}
	if newPassword != confirmPassword {
		return ErrSettingsPasswordMismatch
	}
	if strings.TrimSpace(passwordHash) == "" {
		equalizeSettingsReauthTiming(currentPassword)
		return ErrSettingsLocalPasswordNotSet
	}
	matchedCurrent, matched := matchPasswordHash(passwordHash, currentPassword)
	if !matched {
		// The compare above spends only what the STORED hash carries, so an
		// account still on a pre-rotation cost is refused faster than the
		// equalized branch above pays — the same reverse oracle
		// AuthenticateCredentials closes. Buy the difference here too.
		topUpAuthCredentialsTiming(passwordHash, currentPassword)
		return ErrSettingsInvalidCurrentPassword
	}
	// The value that proved the account is compared, not the padded input: a
	// legacy account typed with edge whitespace still holds the trimmed form.
	// A new password that differs only by edge whitespace in a direction the
	// trimmed fallback would bridge signs in like the current one, so it is not new.
	if passwordsShareCandidate(matchedCurrent, newPassword) {
		return ErrSettingsNewPasswordMustDiffer
	}
	accountEmail := ""
	if user != nil {
		accountEmail = user.Email
	}
	if err := settingsPasswordPolicyError(ValidatePasswordStrength(newPassword, accountEmail)); err != nil {
		return err
	}
	return nil
}

// settingsPasswordPolicyError is the settings-layer twin of
// authPasswordPolicyError: the same split, carried through this package's own
// sentinels so both the change-password form and the local-password setup form
// can name the length refusal on its own.
func settingsPasswordPolicyError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrPasswordTooLong):
		return ErrSettingsPasswordTooLong
	case errors.Is(err, ErrPasswordTooCommon):
		return ErrSettingsPasswordTooCommon
	default:
		return ErrSettingsWeakPassword
	}
}

func (service *SettingsService) ChangePassword(ctx context.Context, attempt ReauthAttempt, user *models.User, currentPassword string, newPassword string, confirmPassword string) error {
	if user == nil {
		return ErrSettingsPasswordChangeInvalidInput
	}
	// The current-password check inside ValidatePasswordChange is a re-auth
	// factor, so it draws on the same budget as the erasure flows. Without this
	// the change-password form would be a faster password oracle than the login
	// form it protects.
	//
	// It goes through the same budgeted verify as VerifyReauth; only the compare
	// differs. ValidatePasswordChange is that compare because the current-password
	// check cannot be lifted out of it: the blank and mismatch refusals on all
	// three fields must answer before the account-state branch, or their latency
	// would reopen the distinguisher that branch's equalization removes.
	budget := service.SettingsReauthBudget()
	if err := budget.verify(attempt, func() error {
		return service.ValidatePasswordChange(user, currentPassword, newPassword, confirmPassword)
	}); err != nil {
		return err
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(newPassword), passwordHashCost)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSettingsPasswordHashFailed, err)
	}

	if err := service.users.UpdatePasswordAndRevokeSessions(ctx, user.ID, NormalizeAuthSessionVersion(user.AuthSessionVersion), string(hashedPassword), false); err != nil {
		if errors.Is(err, ErrAuthSessionVersionChanged) {
			return ErrAuthSessionVersionChanged
		}
		return fmt.Errorf("%w: %v", ErrSettingsPasswordUpdateFailed, err)
	}
	// Only a change that committed clears the budget: a correct current
	// password whose write was refused proved nothing lasting.
	budget.Reset(attempt)
	user.PasswordHash = string(hashedPassword)
	user.LocalAuthEnabled = true
	user.AuthSessionVersion = NormalizeAuthSessionVersion(user.AuthSessionVersion) + 1
	return nil
}

// PrepareLocalPasswordHash validates a candidate password pair for enabling
// local auth on an OIDC-only account and returns the resulting bcrypt hash
// WITHOUT touching the database. The hash is meant to be carried through a
// step-up OIDC re-auth flow inside a sealed transport cookie; the matching
// FinalizeLocalPasswordSetup call commits the change once re-auth succeeds.
//
// Splitting prepare/finalize this way means a failed or abandoned re-auth
// enrolls nothing: the only write before the finalize is the spend of a
// recovery code presented as the second factor at the start, which an
// abandoned start deliberately leaves spent. The plaintext password never
// has to survive the redirect through the identity provider.
func (service *SettingsService) PrepareLocalPasswordHash(user *models.User, newPassword string, confirmPassword string) (string, error) {
	if user == nil || user.LocalAuthEnabled {
		return "", ErrSettingsPasswordChangeInvalidInput
	}

	if newPassword == "" || confirmPassword == "" {
		return "", ErrSettingsPasswordChangeInvalidInput
	}
	if newPassword != confirmPassword {
		return "", ErrSettingsPasswordMismatch
	}
	if err := settingsPasswordPolicyError(ValidatePasswordStrength(newPassword, user.Email)); err != nil {
		return "", err
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(newPassword), passwordHashCost)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSettingsPasswordHashFailed, err)
	}
	return string(hashedPassword), nil
}

// FinalizeLocalPasswordSetup commits a previously prepared local password
// hash, mints a fresh recovery code, and flips LocalAuthEnabled. Called only
// after a successful step-up OIDC re-auth that has been bound to user.ID.
// deliver seals the re-issued session and the code's reveal before the write
// commits (see RecoveryCodeDelivery); if it fails, nothing is enrolled and user
// is unchanged.
//
// With localSignInEnabled false (OIDC_LOGIN_MODE=oidc_only) nothing can redeem
// a recovery code, so none is minted: the write stores an empty
// recovery_code_hash and deliver receives an empty code (WEB-340).
//
// With 2FA on, secondFactorVerified must report that the step-up's start
// verified an authenticator code or the unused recovery code (WEB-626). A
// recovery code presented there was already spent at the start, which left the
// session version the user carries here; the write replaces the recovery code
// from that version.
func (service *SettingsService) FinalizeLocalPasswordSetup(ctx context.Context, user *models.User, preparedPasswordHash string, localSignInEnabled bool, secondFactorVerified bool, deliver RecoveryCodeDelivery) (string, error) {
	if user == nil || user.LocalAuthEnabled {
		return "", ErrSettingsPasswordChangeInvalidInput
	}
	if user.TOTPEnabled && !secondFactorVerified {
		return "", ErrLocalPasswordSetupSecondFactorRequired
	}
	if strings.TrimSpace(preparedPasswordHash) == "" {
		return "", ErrSettingsPasswordChangeInvalidInput
	}
	if deliver == nil {
		return "", ErrRecoveryCodeDeliveryRequired
	}

	recoveryCode, recoveryHash := "", ""
	if localSignInEnabled {
		var err error
		recoveryCode, recoveryHash, err = GenerateRecoveryCodeHash()
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrSettingsRecoveryCodeGenerateFailed, err) // codecov:ignore -- crypto/rand failure, not reachable in tests
		}
	}
	staged := *user
	if err := service.users.UpdatePasswordRecoveryCodeAndRevokeSessions(ctx, user.ID, NormalizeAuthSessionVersion(user.AuthSessionVersion), preparedPasswordHash, recoveryHash, false, func(sessionVersion int) error {
		staged.PasswordHash = preparedPasswordHash
		staged.RecoveryCodeHash = recoveryHash
		staged.LocalAuthEnabled = true
		staged.AuthSessionVersion = sessionVersion
		staged.MustChangePassword = false
		return deliver(&staged, recoveryCode)
	}); err != nil {
		if errors.Is(err, ErrAuthSessionVersionChanged) {
			return "", ErrAuthSessionVersionChanged
		}
		return "", fmt.Errorf("%w: %v", ErrSettingsPasswordUpdateFailed, err)
	}
	*user = staged
	return recoveryCode, nil
}
