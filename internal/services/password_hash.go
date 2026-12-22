package services

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// bcryptInputLimit is the number of bytes bcrypt reads: GenerateFromPassword
// refuses a longer input and CompareHashAndPassword ignores the rest of one.
const bcryptInputLimit = 72

// longPasswordHashMarker opens the stored form of a password longer than
// bcryptInputLimit; a bcrypt hash follows it. The marker names the scheme and
// its version, so another scheme gets another marker and never reinterprets
// this one. A stored hash without it is plain bcrypt over the password itself,
// the only form releases up to 3.0.1 wrote and the one shorter passwords keep.
const longPasswordHashMarker = "$ovumcy-hmac-sha256$v=1" // #nosec G101 -- a public format marker, not a credential.

// longPasswordDigestLabel is the HMAC key of the digest bcrypt gets in place of
// a long password. It is a public label, not a secret: it makes the digest
// useless against a list of plain SHA-256 password hashes leaked elsewhere.
// SECRET_KEY is deliberately not used, because rotating it must not end every
// long password.
const longPasswordDigestLabel = "ovumcy.password.long.v1"

// maxStoredPasswordBytes is the most bytes a password the policy accepts can
// take. A longer candidate is never digested, so an oversized submission costs
// the same whichever form the account's hash has.
const maxStoredPasswordBytes = maxPasswordRunes * utf8.UTFMax

var errPasswordHashMismatch = errors.New("password does not match the stored hash")

// longPasswordDigest is base64, not the raw digest, because a raw one may hold
// a NUL byte; its 43 characters are inside bcryptInputLimit.
func longPasswordDigest(password string) []byte {
	mac := hmac.New(sha256.New, []byte(longPasswordDigestLabel))
	mac.Write([]byte(password))
	return []byte(base64.RawStdEncoding.EncodeToString(mac.Sum(nil)))
}

// hashPassword is the only way a password becomes users.password_hash. It
// refuses what comparePasswordHash would never accept, so a caller that skipped
// the policy gets an error and not a hash nobody can sign in with.
func hashPassword(password string) (string, error) {
	if len(password) > maxStoredPasswordBytes {
		return "", ErrPasswordTooLong
	}
	if len(password) <= bcryptInputLimit {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordHashCost)
		return string(hash), err
	}
	hash, err := bcrypt.GenerateFromPassword(longPasswordDigest(password), passwordHashCost)
	if err != nil {
		return "", err // codecov:ignore -- bcrypt only errors on an out-of-range cost
	}
	return longPasswordHashMarker + string(hash), nil
}

// comparePasswordHash reports whether candidate is the password behind
// storedHash. It runs exactly one bcrypt compare whatever the stored form and
// the candidate's length, which is what the timing equalizers account for; a
// candidate no stored password can equal is refused after that compare.
func comparePasswordHash(storedHash string, candidate string) error {
	bcryptHash, long := strings.CutPrefix(storedHash, longPasswordHashMarker)
	comparable := len(candidate) <= bcryptInputLimit
	operand := []byte(candidate)
	if long {
		comparable = len(candidate) > bcryptInputLimit && len(candidate) <= maxStoredPasswordBytes
		if comparable {
			operand = longPasswordDigest(candidate)
		}
	}
	if err := bcrypt.CompareHashAndPassword([]byte(bcryptHash), operand); err != nil {
		return err
	}
	if !comparable {
		return errPasswordHashMismatch
	}
	return nil
}

// passwordHashStoredCost is the bcrypt cost of a stored hash in either form.
func passwordHashStoredCost(storedHash string) (int, error) {
	return bcrypt.Cost([]byte(strings.TrimPrefix(storedHash, longPasswordHashMarker)))
}
