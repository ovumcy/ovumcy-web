package security

import (
	"errors"
	"strings"
	"testing"
)

// goldenFieldKeyID is the key id of goldenFieldSecretKey, computed from the
// HKDF labels outside this package. goldenFieldCiphertextNamed is the current
// stored form: marker, key id, and the payload of the older golden value.
const (
	goldenFieldKeyID           = "6eb83d6fac8cb7d1"
	goldenFieldCiphertextNamed = "v2." + goldenFieldKeyID + "." + goldenFieldCiphertextAAD
)

const (
	otherFieldSecretKey = "another-field-secret-key-9876543210abc"
	thirdFieldSecretKey = "a-third-field-secret-key-qwertyuiop12"
)

func sealedField(t *testing.T, plaintext string, key string, aad string) string {
	t.Helper()
	value, err := EncryptField(plaintext, []byte(key), []byte(aad))
	if err != nil {
		t.Fatalf("EncryptField: %v", err)
	}
	return value
}

func TestASVS_V11_2_2_StoredFieldNamesItsKey(t *testing.T) {
	t.Parallel()

	key := []byte(goldenFieldSecretKey)
	aad := []byte(goldenFieldAAD)

	keyID, err := FieldKeyID(key)
	if err != nil || keyID != goldenFieldKeyID {
		t.Fatalf("FieldKeyID = %q, %v; want %q", keyID, err, goldenFieldKeyID)
	}
	if plaintext, err := DecryptField(goldenFieldCiphertextNamed, key, aad); err != nil || plaintext != goldenFieldPlaintext {
		t.Fatalf("golden named ciphertext = %q, %v", plaintext, err)
	}
	sealed := sealedField(t, goldenFieldPlaintext, goldenFieldSecretKey, goldenFieldAAD)
	if !strings.HasPrefix(sealed, "v2."+goldenFieldKeyID+".") || strings.Count(sealed, ".") != 2 {
		t.Fatalf("stored form = %q, want marker, key id, payload", sealed)
	}
	if !FieldSealedUnder(sealed, key) || FieldSealedUnder(sealed, []byte(otherFieldSecretKey)) {
		t.Fatal("FieldSealedUnder does not tell the two keys apart")
	}
	if FieldSealedUnder(goldenFieldCiphertextAAD, key) || FieldSealedUnder(sealed, nil) {
		t.Fatal("FieldSealedUnder accepted a value without an id, or no key")
	}
	if marker, err := FieldFormatMarker(key); err != nil || marker != "v2."+goldenFieldKeyID {
		t.Fatalf("FieldFormatMarker = %q, %v", marker, err)
	}
	if _, err := FieldFormatMarker(nil); err == nil {
		t.Fatal("an empty key has no format marker")
	}
	if _, err := FieldKeyID(nil); err == nil {
		t.Fatal("an empty key has no key id")
	}
}

func TestASVS_V11_2_2_PreviousKeyOpensForReadingOnly(t *testing.T) {
	t.Parallel()

	current, previous := []byte(otherFieldSecretKey), []byte(goldenFieldSecretKey)
	aad := []byte(goldenFieldAAD)

	for name, value := range map[string]string{
		"value without an id": goldenFieldCiphertextAAD,
		"value with an id":    goldenFieldCiphertextNamed,
	} {
		plaintext, err := DecryptFieldWithPrevious(value, current, previous, aad)
		if err != nil || plaintext != goldenFieldPlaintext {
			t.Errorf("%s under the previous key = %q, %v", name, plaintext, err)
		}
		if _, err := DecryptFieldWithPrevious(value, current, nil, aad); err == nil {
			t.Errorf("%s opened with no previous key", name)
		}
		if _, err := DecryptFieldWithPrevious(value, current, []byte{}, aad); err == nil {
			t.Errorf("%s opened with an empty previous key", name)
		}
		if _, err := DecryptFieldWithPrevious(value, current, []byte(thirdFieldSecretKey), aad); err == nil {
			t.Errorf("%s opened under a previous key that did not seal it", name)
		}
	}
	// A value under the current key opens whatever the previous one is.
	sealed := sealedField(t, goldenFieldPlaintext, otherFieldSecretKey, goldenFieldAAD)
	if plaintext, err := DecryptFieldWithPrevious(sealed, current, previous, aad); err != nil || plaintext != goldenFieldPlaintext {
		t.Fatalf("current-key value = %q, %v", plaintext, err)
	}
	if _, err := DecryptFieldWithPrevious(sealed, nil, current, aad); err == nil {
		t.Fatal("an absent current key must be refused, even with a previous one")
	}
}

func TestASVS_V11_2_2_UnknownOrSwappedKeyIDIsRefused(t *testing.T) {
	t.Parallel()

	current, previous := []byte(goldenFieldSecretKey), []byte(otherFieldSecretKey)
	aad := []byte(goldenFieldAAD)
	underThird := sealedField(t, goldenFieldPlaintext, thirdFieldSecretKey, goldenFieldAAD)

	_, err := DecryptFieldWithPrevious(underThird, current, previous, aad)
	if !errors.Is(err, ErrFieldKeyUnknown) {
		t.Fatalf("unknown key id = %v, want ErrFieldKeyUnknown", err)
	}
	payload := underThird[strings.LastIndex(underThird, ".")+1:]
	if strings.Contains(err.Error(), payload) || strings.Contains(err.Error(), goldenFieldPlaintext) {
		t.Fatal("the refusal carries the value")
	}

	otherID, err := FieldKeyID(previous)
	if err != nil {
		t.Fatal(err)
	}
	swapped := "v2." + otherID + "." + goldenFieldCiphertextAAD
	_, err = DecryptFieldWithPrevious(swapped, current, previous, aad)
	if err == nil || errors.Is(err, ErrFieldKeyUnknown) {
		t.Fatalf("id swapped for the other key's id = %v, want a failed open", err)
	}

	for name, value := range map[string]string{
		"marker stripped, id kept": strings.TrimPrefix(goldenFieldCiphertextNamed, "v2."),
		"id stripped, marker kept": "v2." + goldenFieldCiphertextAAD,
		"unknown marker":           "v3." + goldenFieldKeyID + "." + goldenFieldCiphertextAAD,
		"empty id":                 "v2.." + goldenFieldCiphertextAAD,
		"legacy unbound, named":    "v2." + goldenFieldKeyID + "." + goldenFieldCiphertextLegacy,
	} {
		if _, err := DecryptFieldWithPrevious(value, current, previous, aad); err == nil {
			t.Errorf("%s opened", name)
		}
	}
	// With marker and id both removed the value is the older form, which opens
	// under its own binding and no other.
	if _, err := DecryptFieldWithPrevious(goldenFieldCiphertextAAD, current, previous, aad); err != nil {
		t.Fatalf("older form: %v", err)
	}
	if _, err := OpenLegacyUnboundField(goldenFieldCiphertextNamed, current); err == nil {
		t.Fatal("a named value opened as the unbound format")
	}
}

func TestASVS_V11_2_2_BindingHoldsUnderEitherKey(t *testing.T) {
	t.Parallel()

	current, previous := []byte(goldenFieldSecretKey), []byte(otherFieldSecretKey)
	otherRow := []byte("ovumcy.field.totp_secret:43")
	otherColumn := []byte("ovumcy.field.webhook_url:42")

	for name, key := range map[string]string{"current": goldenFieldSecretKey, "previous": otherFieldSecretKey} {
		named := sealedField(t, goldenFieldPlaintext, key, goldenFieldAAD)
		for _, value := range []string{named, named[strings.LastIndex(named, ".")+1:]} {
			if opened, err := DecryptFieldWithPrevious(value, current, previous, []byte(goldenFieldAAD)); err != nil || opened != goldenFieldPlaintext {
				t.Fatalf("control: a value under the %s key does not open under its own binding: %v", name, err)
			}
			for _, aad := range [][]byte{otherRow, otherColumn} {
				if _, err := DecryptFieldWithPrevious(value, current, previous, aad); err == nil {
					t.Errorf("a value under the %s key opened under %s", name, aad)
				}
			}
		}
	}
}

func TestASVS_V11_2_2_PreviousKeyOpensNoCookie(t *testing.T) {
	t.Parallel()

	aad := []byte("ovumcy.cookie.test")
	oldCipher, err := NewSecureCookieCipher([]byte(goldenFieldSecretKey))
	if err != nil {
		t.Fatal(err)
	}
	cookie, err := oldCipher.Seal([]byte("session"), aad)
	if err != nil {
		t.Fatal(err)
	}
	newCipher, err := NewSecureCookieCipher([]byte(otherFieldSecretKey))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newCipher.Open(cookie, aad); err == nil {
		t.Fatal("a cookie sealed under the previous key opened under the current one")
	}
}
