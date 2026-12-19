package security

import (
	"encoding/base64"
	"errors"
	"fmt"
)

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
// The returned value is base64url-encoded and suitable for persistent
// storage in the database.
func EncryptField(plaintext string, secretKey []byte, aad []byte) (string, error) {
	if len(secretKey) == 0 {
		return "", errors.New("field crypto: secret key is required")
	}
	if len(aad) == 0 {
		return "", errors.New("field crypto: aad is required")
	}
	return sealFieldCiphertext(plaintext, secretKey, aad)
}

// DecryptField opens a ciphertext produced by EncryptField under the supplied
// aad and under no other. There is deliberately NO fallback to the unbound
// (no-aad) format that early releases wrote: such a value opens for any row
// under the same key, so accepting it here would let a ciphertext be moved
// between fields or accounts. Rows still in that format are converted at boot
// by the field ciphertext rebinder (services.FieldCiphertextRebinder), the
// only caller of the legacy opener in field_crypto_legacy.go; until then, and
// for any value that stays unconverted, this function refuses them like any
// tampered value.
func DecryptField(encoded string, secretKey []byte, aad []byte) (string, error) {
	if len(secretKey) == 0 {
		return "", errors.New("field crypto: secret key is required")
	}
	if len(aad) == 0 {
		// An empty aad would open the unbound format through the normal path.
		return "", errors.New("field crypto: aad is required")
	}
	return openFieldCiphertext(encoded, secretKey, aad)
}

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
