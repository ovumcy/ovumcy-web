package services

import (
	"context"
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

var (
	// ErrTOTPDisableCodeMalformed is a disable confirmation that is neither six
	// digits nor a recovery code. It is refused before the budget is read.
	ErrTOTPDisableCodeMalformed = errors.New("totp disable code malformed")
	// ErrTOTPDisableCodeInvalid is a well-formed authenticator or recovery code
	// that did not verify (wrong, replayed, or no usable factor to check it
	// against). The attempt stays booked on the totp budget.
	ErrTOTPDisableCodeInvalid = errors.New("totp disable code invalid")
	// ErrTOTPDisableUnproven is a DisableTOTP call without a proof that
	// VerifyDisableSecondFactor issued for the same account.
	ErrTOTPDisableUnproven = errors.New("totp disable second factor not verified")
)

// TOTPDisableProof records that a disable request presented a valid second
// factor for one account. Only VerifyDisableSecondFactor builds a non-zero one.
type TOTPDisableProof struct {
	verified         bool
	userID           uint
	recoveryCodeUsed bool
}

// RecoveryCodeUsed reports whether the second factor was the recovery code,
// which the disable write spends.
func (proof TOTPDisableProof) RecoveryCodeUsed() bool {
	return proof.recoveryCodeUsed
}

func isSixDigitCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for index := range len(code) {
		if code[index] < '0' || code[index] > '9' {
			return false
		}
	}
	return true
}

// VerifyDisableSecondFactor checks the second factor a 2FA disable must carry
// on top of the password: a current authenticator code or the account's unused
// recovery code. Both draw the sign-in "totp" budget for (client, account):
// a malformed code is refused uncounted, a spent budget refuses before any
// compare (ErrTOTPRateLimited), a code that does not verify stays booked, and a
// verified one gives its slot back. The caller forgives the client's count with
// ResetAttempts only once the disable has committed.
//
// An authenticator code is claimed through ValidateCode, so it cannot be
// replayed into a sign-in. A recovery code is only compared here; DisableTOTP
// spends it in the disable write.
func (service *TOTPService) VerifyDisableSecondFactor(ctx context.Context, secretKey []byte, attempt ReauthAttempt, user models.User, code string) (TOTPDisableProof, error) {
	if user.ID == 0 || attempt.UserID != user.ID {
		return TOTPDisableProof{}, ErrTOTPDisableUnproven
	}
	authenticatorCode := isSixDigitCode(code)
	recoveryCode := ""
	if !authenticatorCode {
		recoveryCode = NormalizeRecoveryCode(code)
		if ValidateRecoveryCodeFormat(recoveryCode) != nil {
			return TOTPDisableProof{}, ErrTOTPDisableCodeMalformed
		}
	}

	reservation, err := service.ReserveAttempt(secretKey, attempt.ClientKey, user.ID, attempt.Now)
	if err != nil {
		return TOTPDisableProof{}, err
	}

	if !authenticatorCode {
		if user.RecoveryCodeHash == "" || bcrypt.CompareHashAndPassword([]byte(user.RecoveryCodeHash), []byte(recoveryCode)) != nil {
			return TOTPDisableProof{}, ErrTOTPDisableCodeInvalid
		}
		reservation.Refund()
		return TOTPDisableProof{verified: true, userID: user.ID, recoveryCodeUsed: true}, nil
	}

	// An unverifiable secret (SECRET_KEY rotated) can match no code; the
	// recovery code is the way off it.
	if !service.Verifiable(user) {
		return TOTPDisableProof{}, ErrTOTPDisableCodeInvalid
	}
	valid, err := service.ValidateCode(ctx, user.ID, user.TOTPSecret, code)
	if errors.Is(err, ErrTOTPReplayed) {
		return TOTPDisableProof{}, ErrTOTPDisableCodeInvalid
	}
	if err != nil {
		reservation.Refund()
		return TOTPDisableProof{}, err
	}
	if !valid {
		return TOTPDisableProof{}, ErrTOTPDisableCodeInvalid
	}
	reservation.Refund()
	return TOTPDisableProof{verified: true, userID: user.ID}, nil
}
