package security

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/hkdf"
)

// A stored field value is "v2.<key id>.<payload>", the payload being base64url
// nonce||ciphertext. Values written by earlier releases are the payload alone;
// "." is not in the base64url alphabet, so the two forms cannot be confused.
const fieldCiphertextMarker = "v2."

const fieldKeyIDBytes = 8

// ErrFieldKeyUnknown is returned for a stored value whose key id belongs to
// none of the keys given. It carries nothing from the value.
var ErrFieldKeyUnknown = errors.New("field crypto: value was sealed under a key that is not configured")

// FieldKeyID names secretKey in a stored field value: an HKDF output under its
// own label pair, so it says nothing about the encryption key. It is not
// authenticated; it only picks the key to try.
func FieldKeyID(secretKey []byte) (string, error) {
	if len(secretKey) == 0 {
		return "", errors.New("field crypto: secret key is required")
	}
	id := make([]byte, fieldKeyIDBytes)
	reader := hkdf.New(sha256.New, secretKey, []byte(fieldKeyIDSaltLabel), []byte(fieldKeyIDInfoLabel))
	if _, err := io.ReadFull(reader, id); err != nil {
		return "", fmt.Errorf("field crypto: derive key id: %w", err) // codecov:ignore -- defensive: HKDF read cannot fail for 8 bytes
	}
	return hex.EncodeToString(id), nil
}

// FieldFormatMarker names the stored-field form this release writes and the key
// it writes it under. A server start records it (app_state), so that
// `ovumcy reencrypt-fields` can tell a server that reads this form under this
// key from an older one. Like the key id, it is not a secret.
func FieldFormatMarker(secretKey []byte) (string, error) {
	id, err := FieldKeyID(secretKey)
	if err != nil {
		return "", err
	}
	return fieldCiphertextMarker + id, nil
}

// FieldSealedUnder reports whether encoded is in the current form and names
// secretKey. It does not open the value.
func FieldSealedUnder(encoded string, secretKey []byte) bool {
	id, err := FieldKeyID(secretKey)
	return err == nil && strings.HasPrefix(encoded, fieldCiphertextMarker+id+".")
}

// FieldOpensUnder reports whether encoded opens under secretKey alone, for the
// callers that ask which key a value needs and want no plaintext.
func FieldOpensUnder(encoded string, secretKey []byte, aad []byte) bool {
	_, err := DecryptField(encoded, secretKey, aad)
	return err == nil
}

// EncryptField encrypts a plaintext string with AES-256-GCM using a key
// derived from secretKey via HKDF-SHA256 (the field-crypto label pair in
// sealed_cipher.go). The ciphertext is bound to `aad` through the AEAD
// authentication tag, so an attacker with database write access cannot swap
// the ciphertext from one row or column into another under the same key
// without invalidating the tag — DecryptField with a different aad will fail
// to open.
//
// `aad` MUST be non-empty. Callers should use a stable, context-specific
// identifier such as "ovumcy.field.<purpose>:<row id>" (for example
// "ovumcy.field.totp_secret:42"). Empty aad would re-introduce the
// cross-row swap vector that this function exists to close.
//
// The returned value carries the key id and is suitable for persistent storage
// in the database.
func EncryptField(plaintext string, secretKey []byte, aad []byte) (string, error) {
	if len(secretKey) == 0 {
		return "", errors.New("field crypto: secret key is required")
	}
	if len(aad) == 0 {
		return "", errors.New("field crypto: aad is required")
	}
	keyID, err := FieldKeyID(secretKey)
	if err != nil {
		return "", err // codecov:ignore -- the key was checked non-empty above
	}
	payload, err := sealFieldCiphertext(plaintext, secretKey, aad)
	if err != nil {
		return "", err // codecov:ignore -- the key was checked above, so only a crypto/rand error is left
	}
	return fieldCiphertextMarker + keyID + "." + payload, nil
}

// DecryptField is DecryptFieldWithPrevious with no previous key. The
// application's readers use the latter, so that a key rotation does not cut
// them off from stored values.
func DecryptField(encoded string, secretKey []byte, aad []byte) (string, error) {
	return DecryptFieldWithPrevious(encoded, secretKey, nil, aad)
}

// DecryptFieldWithPrevious opens a stored field value under the supplied aad
// and under no other. A value with a key id opens only under the key the id
// names; a value without one is tried under secretKey, then previousKey. An
// empty previousKey is never tried. previousKey is for reading only.
//
// There is deliberately NO fallback to the unbound (no-aad) format that early
// releases wrote: such a value opens for any row under the same key, so
// accepting it here would let a ciphertext be moved between fields or
// accounts. Rows still in that format are converted at boot (or, when only the
// previous key opens them, by `ovumcy reencrypt-fields`) by the field
// ciphertext rebinder (services.FieldCiphertextRebinder), the only caller of
// the legacy opener in field_crypto_legacy.go; until then, and for any value
// that stays unconverted, this function refuses them like any tampered value.
func DecryptFieldWithPrevious(encoded string, secretKey []byte, previousKey []byte, aad []byte) (string, error) {
	if len(secretKey) == 0 {
		return "", errors.New("field crypto: secret key is required")
	}
	if len(aad) == 0 {
		// An empty aad would open the unbound format through the normal path.
		return "", errors.New("field crypto: aad is required")
	}
	keys := [][]byte{secretKey}
	if len(previousKey) > 0 {
		keys = append(keys, previousKey)
	}

	if rest, named := strings.CutPrefix(encoded, fieldCiphertextMarker); named {
		id, payload, found := strings.Cut(rest, ".")
		if !found {
			return "", errors.New("field crypto: decode: malformed stored value")
		}
		for _, key := range keys {
			keyID, err := FieldKeyID(key)
			if err != nil {
				return "", err // codecov:ignore -- every key in the list is non-empty
			}
			if id == keyID {
				return openFieldCiphertext(payload, key, aad)
			}
		}
		return "", ErrFieldKeyUnknown
	}

	var firstErr error
	for _, key := range keys {
		plaintext, err := openFieldCiphertext(encoded, key, aad)
		if err == nil {
			return plaintext, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return "", firstErr
}

// sealFieldCiphertext returns the payload alone, without marker or key id.
func sealFieldCiphertext(plaintext string, secretKey []byte, aad []byte) (string, error) {
	fieldCipher, err := newFieldCipher(secretKey)
	if err != nil {
		return "", err
	}

	payload, err := fieldCipher.Seal([]byte(plaintext), aad)
	if err != nil {
		return "", fmt.Errorf("field crypto: seal: %w", err) // codecov:ignore -- defensive: AEAD Seal only fails on a crypto/rand error
	}

	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func openFieldCiphertext(encoded string, secretKey []byte, aad []byte) (string, error) {
	fieldCipher, err := newFieldCipher(secretKey)
	if err != nil {
		return "", err
	}

	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("field crypto: decode: %w", err)
	}

	plaintext, err := fieldCipher.Open(payload, aad)
	if err != nil {
		return "", fmt.Errorf("field crypto: decrypt: %w", err)
	}

	return string(plaintext), nil
}
