package services

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"golang.org/x/crypto/bcrypt"
)

const (
	recoveryCodePrefix           = "OVUM"
	recoveryCodeGroupLength      = 4
	recoveryCodeBodyLength       = 7 * recoveryCodeGroupLength
	legacyRecoveryCodeBodyLength = 3 * recoveryCodeGroupLength

	// PasswordResetTokenPurposeRecovery marks a token minted by the email +
	// recovery-code flow (ForgotPassword/StartRecovery). It is the only
	// purpose ForgotPassword itself gates on the instance-wide local-sign-in
	// toggle, so its redeem must be gated identically.
	PasswordResetTokenPurposeRecovery = "password_reset_recovery"
	// PasswordResetTokenPurposeForcedOIDC marks a token minted after an OIDC
	// sign-in resolves to an account carrying MustChangePassword. An
	// oidc_only instance legitimately mints and redeems these with local
	// sign-in switched off.
	PasswordResetTokenPurposeForcedOIDC = "password_reset_forced_oidc"
	// PasswordResetTokenPurposeForcedLocal marks a token minted after a LOCAL
	// password authenticates successfully against an account carrying
	// MustChangePassword — the plain login route is LoginService.Authenticate's
	// sole caller since WEB-77 removed the only other one, OIDC link-confirm's
	// own password challenge. Unlike the OIDC purpose, this one must NOT
	// survive the instance toggle being off: the factor that produced it is
	// exactly the one the operator disabled.
	PasswordResetTokenPurposeForcedLocal = "password_reset_forced_local"

	// PasswordResetSecondFactorAuthenticator and
	// PasswordResetSecondFactorRecoveryCode name the factor a forced reset's
	// second-factor challenge passed with (PasswordResetClaims.SecondFactor).
	PasswordResetSecondFactorAuthenticator = "authenticator"
	PasswordResetSecondFactorRecoveryCode  = "recovery_code"
)

// passwordResetSecondFactorValid reports whether a token may carry
// secondFactor for purpose: none at all, or a known factor on a forced purpose.
func passwordResetSecondFactorValid(purpose string, secondFactor string) bool {
	switch secondFactor {
	case "":
		return true
	case PasswordResetSecondFactorAuthenticator, PasswordResetSecondFactorRecoveryCode:
		return isForcedPasswordResetPurpose(purpose)
	}
	return false
}

func isForcedPasswordResetPurpose(purpose string) bool {
	return purpose == PasswordResetTokenPurposeForcedLocal || purpose == PasswordResetTokenPurposeForcedOIDC
}

// passwordResetTokenAllowedPurposes is the redeem-time allow-list: an
// unrecognised or legacy Purpose (including the single pre-migration value
// every reset token carried before this split) refuses here rather than
// being reinterpreted as one of the three current values. BuildPasswordResetToken
// mints only members of this set.
var passwordResetTokenAllowedPurposes = map[string]bool{
	PasswordResetTokenPurposeRecovery:    true,
	PasswordResetTokenPurposeForcedOIDC:  true,
	PasswordResetTokenPurposeForcedLocal: true,
}

var (
	ErrPasswordResetTokenMissing              = errors.New("missing reset token")
	ErrPasswordResetTokenInvalid              = errors.New("invalid reset token")
	ErrPasswordResetTokenInvalidPurpose       = errors.New("invalid reset token purpose")
	ErrPasswordResetTokenExpired              = errors.New("expired reset token")
	ErrPasswordResetTokenInvalidUserID        = errors.New("invalid reset token user id")
	ErrPasswordResetTokenInvalidPasswordState = errors.New("invalid reset token password state")
	ErrPasswordResetTokenInvalidSessionEpoch  = errors.New("invalid reset token session epoch")
)

type PasswordResetClaims struct {
	UserID        uint   `json:"uid"`
	Purpose       string `json:"purpose"`
	PasswordState string `json:"password_state"`
	// SessionVersion is the account's auth_session_version when the grant was
	// minted. Every credential or posture change — password change or reset,
	// recovery-code regeneration, forced operator reset, TOTP enable/disable,
	// session revocation — bumps that column in the same write, so a grant
	// minted before any of them is refused at redeem
	// (ResolveUserByResetToken). The password fingerprint alone does not see a
	// recovery-code rotation: a grant proven with the old code would otherwise
	// still rewrite the password after the owner had rotated it away.
	SessionVersion int `json:"sv"`
	// Epoch is the session epoch the grant was minted under; a grant without
	// one, or with one the server no longer holds, is refused
	// (AuthService.ParsePasswordResetGrant).
	Epoch string `json:"ep"`
	// SecondFactor names the factor a forced reset's second-factor challenge
	// passed with before the token was minted; "" when no challenge was asked
	// (no TOTP on the account, or a recovery token, whose recovery code is the
	// second factor). A forced token naming none does not redeem for an account
	// with TOTP on (resolveUserAndGrantByResetToken), and only one naming the
	// recovery code — which the challenge spent — has the redeem issue a new
	// code (forcedResetKeepsRecoveryCode).
	SecondFactor string `json:"f2,omitempty"`
	jwt.RegisteredClaims
}

// BuildPasswordResetToken mints the reset token. storedHash is the account's
// bcrypt hash as read from the row — never a raw password; the caller has one
// only in the shape it already persists. sessionVersion is the same row's
// auth_session_version (see PasswordResetClaims.SessionVersion). purpose must
// be one of the three PasswordResetTokenPurpose* constants — it is what
// ParsePasswordResetToken's redeem-time allow-list decides on, not any
// out-of-band signal such as a cookie-carried bool.
func BuildPasswordResetToken(secretKey []byte, userID uint, storedHash string, sessionVersion int, epoch string, purpose string, ttl time.Duration, now time.Time) (string, error) {
	return BuildPasswordResetTokenAfterSecondFactor(secretKey, userID, storedHash, sessionVersion, epoch, purpose, "", ttl, now)
}

// BuildPasswordResetTokenAfterSecondFactor is BuildPasswordResetToken for a
// forced reset whose second-factor challenge passed with secondFactor.
func BuildPasswordResetTokenAfterSecondFactor(secretKey []byte, userID uint, storedHash string, sessionVersion int, epoch string, purpose string, secondFactor string, ttl time.Duration, now time.Time) (string, error) {
	if !passwordResetTokenAllowedPurposes[purpose] {
		return "", ErrPasswordResetTokenInvalidPurpose
	}
	if !passwordResetSecondFactorValid(purpose, secondFactor) {
		return "", ErrPasswordResetTokenInvalid
	}
	if epoch == "" {
		return "", ErrAuthSessionEpochUnavailable
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if now.IsZero() {
		now = time.Now()
	}

	passwordState := PasswordStateFingerprint(storedHash)
	if passwordState == "" {
		return "", ErrPasswordResetTokenInvalidPasswordState
	}

	claims := PasswordResetClaims{
		UserID:         userID,
		Purpose:        purpose,
		PasswordState:  passwordState,
		SessionVersion: NormalizeAuthSessionVersion(sessionVersion),
		Epoch:          epoch,
		SecondFactor:   secondFactor,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatUint(uint64(userID), 10),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}

	// Signed under the password-reset key domain (its own HKDF-derived key,
	// `aud` and `typ`), never under SECRET_KEY itself: see authTokenDomain.
	return signPasswordResetClaims(secretKey, &claims)
}

func ParsePasswordResetToken(secretKey []byte, rawToken string, now time.Time) (*PasswordResetClaims, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, ErrPasswordResetTokenMissing
	}
	if now.IsZero() {
		now = time.Now()
	}

	claims := &PasswordResetClaims{}
	token, err := passwordResetTokenDomain.parse(secretKey, rawToken, claims, now)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrPasswordResetTokenExpired
		}
		return nil, ErrPasswordResetTokenInvalid
	}
	if !token.Valid {
		return nil, ErrPasswordResetTokenInvalid
	}
	if !passwordResetTokenAllowedPurposes[claims.Purpose] {
		return nil, ErrPasswordResetTokenInvalidPurpose
	}
	if claims.ExpiresAt == nil || claims.ExpiresAt.Before(now) {
		return nil, ErrPasswordResetTokenExpired
	}
	if claims.UserID == 0 {
		return nil, ErrPasswordResetTokenInvalidUserID
	}
	if strings.TrimSpace(claims.PasswordState) == "" {
		return nil, ErrPasswordResetTokenInvalidPasswordState
	}
	// A grant with no epoch is refused, never normalized to 1: that would bind
	// it to every account still at version 1.
	if claims.SessionVersion < 1 {
		return nil, ErrPasswordResetTokenInvalidSessionEpoch
	}
	if claims.Epoch == "" {
		return nil, ErrPasswordResetTokenInvalidSessionEpoch
	}
	if !passwordResetSecondFactorValid(claims.Purpose, claims.SecondFactor) {
		return nil, ErrPasswordResetTokenInvalid
	}
	return claims, nil
}

// PasswordResetTokenRefusedByLocalAuthGate reports whether the
// instance-wide local-sign-in toggle (localPublicAuthEnabled) is the correct
// reason to refuse rawToken right now. It answers true only when the token
// parses successfully — valid signature, not expired — and its SIGNED
// purpose is recovery or forced-from-LOCAL: the two purposes produced by (or
// gated identically to) a local password, which is exactly the factor the
// operator disabled. A forced-from-OIDC token answers false: an oidc_only
// instance legitimately mints and must keep redeeming those with local
// sign-in switched off.
//
// A token that fails to parse for ANY reason — expired, malformed, wrong
// signature, or an unrecognised/legacy purpose — also answers false. That is
// deliberate: such a token is invalid on its own terms, and the caller must
// let the ordinary invalid-token path (ResolveUserByResetToken/CompleteReset,
// or the page's own grant parse) say so. Collapsing every parse
// failure into "the instance toggle refused this" mislabels routine expiry —
// the default outcome of every forced-from-OIDC reset a user takes longer
// than the 30-minute TTL to complete — as an operator-configuration refusal,
// and floods the security log with a local-recovery-disabled entry that
// never happened. The actual security property does not depend on which of
// the two refusal paths answers: a token that fails to parse here still
// fails to parse in CompleteReset, so redemption is refused either way — only
// the message and the logged reason change.
//
// A grant the session epoch no longer covers is one such token: the gate reads
// it through ParsePasswordResetGrant like every other reader.
func (service *AuthService) PasswordResetTokenRefusedByLocalAuthGate(secretKey []byte, rawToken string, now time.Time) bool {
	claims, err := service.ParsePasswordResetGrant(secretKey, rawToken, now)
	if err != nil {
		return false
	}
	return claims.Purpose != PasswordResetTokenPurposeForcedOIDC
}

// PasswordStateFingerprint reduces an account's ALREADY-HASHED credential to a
// short change-detection value carried inside a reset token.
//
// storedHash is the bcrypt hash read from `users.password_hash`. A raw password
// never reaches this function and must never be passed to it: the only callers
// read the column, and the raw secret a request carries is spent exclusively on
// `bcrypt.CompareHashAndPassword`. The SHA-256 below is therefore **not**
// password hashing and must not be read as such — it fingerprints a value that
// is already a slow, salted hash, so that a token dies the moment the
// credential behind it changes. `ResolveUserByResetToken` recomputes this over
// the current row and refuses a token whose fingerprint no longer matches,
// which is what makes a reset token effectively one-time.
//
// A password KDF would be the wrong primitive here and buy nothing: the input
// is not low-entropy, it is not a secret an attacker can test candidates
// against, and the comparison must be cheap enough to run on every redeem.
func PasswordStateFingerprint(storedHash string) string {
	normalizedHash := strings.TrimSpace(storedHash)
	if normalizedHash == "" {
		return ""
	}

	sum := sha256.Sum256([]byte("ovumcy.reset.password-state.v1:" + normalizedHash))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// IsPasswordStateFingerprintMatch compares a token's carried fingerprint with
// one recomputed over storedHash — again the bcrypt hash from the row, never a
// raw password. See PasswordStateFingerprint.
func IsPasswordStateFingerprintMatch(expected string, storedHash string) bool {
	actual := PasswordStateFingerprint(storedHash)
	if strings.TrimSpace(expected) == "" || strings.TrimSpace(actual) == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

func GenerateRecoveryCodeHash() (string, string, error) {
	code, err := GenerateRecoveryCode()
	if err != nil {
		return "", "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(code), passwordHashCost)
	if err != nil {
		return "", "", err
	}
	return code, string(hash), nil
}

// GenerateRecoveryCode is the only generator: every code the product mints is
// OVUM- plus seven groups of four from a 32-symbol alphabet, 140 bits (ASVS
// V11.5.1). The whole code is 39 bytes, under bcrypt's 72-byte input limit.
func GenerateRecoveryCode() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	value, err := security.RandomString(recoveryCodeBodyLength, alphabet)
	if err != nil {
		return "", err
	}

	return formatRecoveryCode(value), nil
}

// formatRecoveryCode renders a canonical body as the prefix and dash-separated
// groups of four.
func formatRecoveryCode(body string) string {
	var code strings.Builder
	code.WriteString(recoveryCodePrefix)
	for start := 0; start < len(body); start += recoveryCodeGroupLength {
		code.WriteByte('-')
		code.WriteString(body[start : start+recoveryCodeGroupLength])
	}
	return code.String()
}

func NormalizeRecoveryCode(raw string) string {
	normalized := strings.ToUpper(strings.TrimSpace(raw))
	normalized = strings.ReplaceAll(normalized, " ", "")
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.TrimPrefix(normalized, recoveryCodePrefix)
	// Only reformat when the body is 28 or 12 ASCII alphanumerics. A byte-length
	// check plus byte slicing is unsafe for multi-byte/invalid-UTF-8 input, where
	// ToUpper can change the byte length and a slice can split a rune, yielding
	// unstable, non-idempotent output. Recovery code bodies are always [A-Z0-9].
	if !isCanonicalRecoveryCodeBody(normalized) {
		return strings.ToUpper(strings.TrimSpace(raw))
	}
	return formatRecoveryCode(normalized)
}

// isCanonicalRecoveryCodeBody reports whether value is a canonical
// recovery-code body: ASCII alphanumerics of exactly the minted length (28) or
// the length of a code issued before it (12), which stays valid until it is
// spent or regenerated. Because every accepted character is single-byte ASCII,
// byte indexing the result is safe.
func isCanonicalRecoveryCodeBody(value string) bool {
	if len(value) != recoveryCodeBodyLength && len(value) != legacyRecoveryCodeBodyLength {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
