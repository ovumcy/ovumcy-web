package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// AuditAccountRefKeyLabel is the HKDF info label of the key that pseudonymizes
// a login email on the pre-session `auth.*` audit events. The audit line of a
// refused sign-in names no account (the visitor has no session), so a credential
// stuffing run and a password spray against one mailbox read the same; a keyed
// reference lets an operator group denials by account without the log holding
// an address. The value is an HMAC under a key derived from SECRET_KEY: a
// pseudonym that links attempts, not an anonymiser. A reader of the log alone
// cannot turn a reference back into an address, but one who can also send
// requests to the public sign-in endpoint can submit a candidate address and
// read the reference its own line carries, then look for it elsewhere in the
// log. A reference outlives the account it named: deleting the account removes
// no line, and the references stay until the log rotates. Rotating SECRET_KEY
// (or bumping the label) changes every reference, and lines written before the
// change no longer group with those after it.
const AuditAccountRefKeyLabel = "ovumcy.audit-account-ref.v1" // #nosec G101 -- public HKDF info label, not a secret; the key material is SECRET_KEY.

// FieldRebindDigestKeyLabel is the HKDF info label of the key under which the
// start-time field rebinder digests the plaintext of every row it can open, to
// find one value held by two rows. The digest lives in memory for one pass and
// is never stored or logged.
const FieldRebindDigestKeyLabel = "ovumcy.field-rebind-plaintext-digest.v1" // #nosec G101 -- public HKDF info label, not a secret; the key material is SECRET_KEY.

// auditAccountRefHexLen is how much of the MAC the reference keeps: 64 bits is
// ample to group the accounts of one instance and short enough to read.
const auditAccountRefHexLen = 16

var ErrAuditAccountRefEmailRequired = errors.New("audit account ref: email required")

// AuditAccountRef returns the keyed, truncated pseudonym of an already
// normalized login email. A blank email is refused rather than pseudonymized:
// every blank would share one value and group unrelated requests.
func AuditAccountRef(secretKey []byte, normalizedEmail string) (string, error) {
	email := strings.TrimSpace(normalizedEmail)
	if email == "" {
		return "", ErrAuditAccountRefEmailRequired
	}
	key, err := DeriveTokenSigningKey(secretKey, AuditAccountRefKeyLabel)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(email))
	return hex.EncodeToString(mac.Sum(nil))[:auditAccountRefHexLen], nil
}
