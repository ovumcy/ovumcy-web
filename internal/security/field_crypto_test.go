package security

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestEncryptDecryptField_RoundTrip(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aad := []byte("ovumcy.field.test:42")
	plaintext := "JBSWY3DPEHPK3PXP"

	encrypted, err := EncryptField(plaintext, key, aad)
	if err != nil {
		t.Fatalf("EncryptField() error: %v", err)
	}
	if encrypted == plaintext {
		t.Fatal("EncryptField() returned plaintext unchanged")
	}

	decrypted, err := DecryptField(encrypted, key, aad)
	if err != nil {
		t.Fatalf("DecryptField() error: %v", err)
	}
	if decrypted != plaintext {
		t.Fatalf("round-trip mismatch: got %q, want %q", decrypted, plaintext)
	}
}

func TestEncryptField_ProducesDistinctCiphertexts(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aad := []byte("ovumcy.field.test:42")
	plaintext := "JBSWY3DPEHPK3PXP"

	first, err := EncryptField(plaintext, key, aad)
	if err != nil {
		t.Fatalf("EncryptField() first error: %v", err)
	}
	second, err := EncryptField(plaintext, key, aad)
	if err != nil {
		t.Fatalf("EncryptField() second error: %v", err)
	}
	if first == second {
		t.Fatal("EncryptField() produced identical ciphertexts for same input (nonce re-use)")
	}
}

func TestDecryptField_WrongKey(t *testing.T) {
	aad := []byte("ovumcy.field.test:42")
	key1 := []byte("a-sufficiently-long-test-secret!")
	key2 := []byte("a-different-sufficiently-long-k!")

	encrypted, err := EncryptField("mysecret", key1, aad)
	if err != nil {
		t.Fatalf("EncryptField() error: %v", err)
	}

	_, err = DecryptField(encrypted, key2, aad)
	if err == nil {
		t.Fatal("DecryptField() with wrong key should return an error")
	}
}

func TestDecryptField_TamperedCiphertext(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aad := []byte("ovumcy.field.test:42")

	encrypted, err := EncryptField("mysecret", key, aad)
	if err != nil {
		t.Fatalf("EncryptField() error: %v", err)
	}

	split := strings.LastIndex(encrypted, ".") + 1
	named, sealed := encrypted[:split], encrypted[split:]
	payload, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatalf("decode sealed value: %v", err)
	}
	const gcmNonceSize = 12
	cases := []struct {
		name  string
		index int
	}{
		{"first nonce byte", 0},
		{"first body byte", gcmNonceSize},
		{"last tag byte", len(payload) - 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flipped := append([]byte(nil), payload...)
			flipped[tc.index] ^= 0x01
			tampered := named + base64.RawURLEncoding.EncodeToString(flipped)
			if tampered == encrypted {
				t.Fatal("bit flip left the encoded value unchanged")
			}
			if _, err := DecryptField(tampered, key, aad); err == nil {
				t.Fatalf("DecryptField() accepted a value with one bit flipped in the %s", tc.name)
			}
		})
	}
}

func TestEncryptField_EmptyKey(t *testing.T) {
	aad := []byte("ovumcy.field.test:42")
	_, err := EncryptField("plaintext", []byte{}, aad)
	if err == nil {
		t.Fatal("EncryptField() with empty key should return an error")
	}
}

// TestEncryptField_EmptyAAD captures the contract that EncryptField refuses
// to seal under nil/empty aad, since that would re-introduce the cross-row
// swap vector this revision exists to close.
func TestEncryptField_EmptyAAD(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	if _, err := EncryptField("plaintext", key, nil); err == nil {
		t.Fatal("EncryptField() with nil aad must fail")
	}
	if _, err := EncryptField("plaintext", key, []byte{}); err == nil {
		t.Fatal("EncryptField() with empty aad must fail")
	}
}

func TestDecryptField_EmptyKey(t *testing.T) {
	aad := []byte("ovumcy.field.test:42")
	_, err := DecryptField("somevalue", []byte{}, aad)
	if err == nil {
		t.Fatal("DecryptField() with empty key should return an error")
	}
}

func TestDecryptField_InvalidBase64(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aad := []byte("ovumcy.field.test:42")
	_, err := DecryptField("not!valid!base64!!", key, aad)
	if err == nil {
		t.Fatal("DecryptField() with invalid base64 should return an error")
	}
}

// TestDecryptField_RejectsWrongAAD is the load-bearing contract test for
// Finding #2: a ciphertext sealed under one aad cannot be opened under a
// different aad, even with the correct key. Without aad binding, an
// attacker with database write privilege could lift one user's encrypted
// TOTP secret into another user's row and pass 2FA with their own code.
func TestDecryptField_RejectsWrongAAD(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aadA := []byte("ovumcy.field.totp_secret:1")
	aadB := []byte("ovumcy.field.totp_secret:2")

	encrypted, err := EncryptField("JBSWY3DPEHPK3PXP", key, aadA)
	if err != nil {
		t.Fatalf("EncryptField() error: %v", err)
	}
	if _, err := DecryptField(encrypted, key, aadB); err == nil {
		t.Fatal("DecryptField() must reject a ciphertext sealed under a different aad")
	}
}

// TestDecryptField_RefusesALegacyUnboundCiphertext pins the retired fallback:
// a ciphertext sealed BEFORE aad binding (aead.Seal(..., nil)) opens under any
// aad of the same key, so the normal read path must refuse it. Only the
// migration's OpenLegacyUnboundField opens that format, and it refuses a bound
// value in turn, so a converted row is never taken for a legacy one.
func TestDecryptField_RefusesALegacyUnboundCiphertext(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aad := []byte("ovumcy.field.totp_secret:42")
	legacyCiphertext := encryptFieldLegacyForTest(t, key, "JBSWY3DPEHPK3PXP")

	if plaintext, err := DecryptField(legacyCiphertext, key, aad); err == nil {
		t.Fatalf("DecryptField() opened a legacy unbound ciphertext (%d bytes of plaintext)", len(plaintext))
	}
	if plaintext, err := DecryptField(legacyCiphertext, key, nil); err == nil {
		t.Fatalf("DecryptField() with an empty aad opened a legacy unbound ciphertext (%d bytes of plaintext)", len(plaintext))
	}
	if plaintext, err := OpenLegacyUnboundField(legacyCiphertext, key); err != nil || plaintext != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("the migration door must open the legacy format: %q, %v", plaintext, err)
	}

	bound, err := EncryptField("JBSWY3DPEHPK3PXP", key, aad)
	if err != nil {
		t.Fatalf("EncryptField() error: %v", err)
	}
	if _, err := OpenLegacyUnboundField(bound, key); err == nil {
		t.Fatal("OpenLegacyUnboundField() opened an aad-bound ciphertext")
	}
	if _, err := OpenLegacyUnboundField(legacyCiphertext, nil); err == nil {
		t.Fatal("OpenLegacyUnboundField() with an empty key must fail")
	}
}

// TestDecryptField_RejectsTooShortCiphertext pins the length-boundary guard: a
// payload shorter than the GCM nonce can never carry a valid nonce+tag and must
// be rejected with an error rather than panicking on an out-of-range slice. The
// inputs are valid base64url so they reach the length check (not the decode
// guard).
func TestDecryptField_RejectsTooShortCiphertext(t *testing.T) {
	key := []byte("a-sufficiently-long-test-secret!")
	aad := []byte("ovumcy.field.test:42")
	for _, short := range []string{"", "AA", "AAAA"} {
		if _, err := DecryptField(short, key, aad); err == nil {
			t.Fatalf("DecryptField(%q) must reject a too-short ciphertext", short)
		}
	}
}
