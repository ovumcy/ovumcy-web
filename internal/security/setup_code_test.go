package security

import (
	"bytes"
	"encoding/base32"
	"regexp"
	"strings"
	"testing"
)

func TestSetupCodeIsStablePerKeyAndTypable(t *testing.T) {
	first, err := SetupCode([]byte("first-secret-key"))
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	again, err := SetupCode([]byte("first-secret-key"))
	if err != nil || again != first {
		t.Fatalf("the same key must give the same code after a restart")
	}
	other, err := SetupCode([]byte("second-secret-key"))
	if err != nil || other == first {
		t.Fatalf("another key must give another code")
	}
	if !regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){6}$`).MatchString(first) {
		t.Fatalf("the code is not seven groups of four typable characters")
	}
}

func TestSetupCodeMatchesOnlyItsOwnServer(t *testing.T) {
	key := []byte("first-secret-key")
	code, err := SetupCode(key)
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	for name, typed := range map[string]string{
		"as printed":     code,
		"lower case":     strings.ToLower(code),
		"without dashes": strings.ReplaceAll(code, "-", ""),
		"with spaces":    " " + strings.ReplaceAll(code, "-", " ") + "\n",
	} {
		if !SetupCodeMatches(key, typed) {
			t.Errorf("%s: refused", name)
		}
	}

	other, err := SetupCode([]byte("second-secret-key"))
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	for name, typed := range map[string]string{
		"empty":              "",
		"dashes only":        "---",
		"cut short":          code[:len(code)-1],
		"with more after it": code + "A",
		"of another server":  other,
	} {
		if SetupCodeMatches(key, typed) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ASVS V11.5.1: a value that nobody may guess has at least 128 bits. The groups
// typed are counted too: a code that decodes to less than it shows is refused here.
func TestASVS_V11_5_1_TheSetupCodeHasAtLeast128Bits(t *testing.T) {
	secretKey := []byte("first-secret-key")
	code, err := SetupCode(secretKey)
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	shown, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(foldSetupCode(code))
	if err != nil {
		t.Fatalf("decode the code: %v", err)
	}
	key, err := DeriveTokenSigningKey(secretKey, SetupCodeKeyLabel)
	if err != nil {
		t.Fatalf("derive the key: %v", err)
	}
	if bits := len(shown) * 8; bits < 128 || !bytes.HasPrefix(key, shown) {
		t.Fatalf("the code carries %d bits of its key, want at least 128", bits)
	}
	if SetupCodeMatches(secretKey, code[:len("AAAA-AAAA-AAAA-AAAA")]) {
		t.Fatal("the first 80 bits of the code are enough")
	}
}

// The code is shown to a person, so it must not be the beginning of a key that
// signs or hides something else.
func TestSetupCodeIsNoPartOfAnotherKey(t *testing.T) {
	secretKey := []byte("first-secret-key")
	code, err := SetupCode(secretKey)
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}
	shown, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(foldSetupCode(code))
	if err != nil {
		t.Fatalf("decode the code: %v", err)
	}
	for name, label := range map[string]string{
		"auth session":        AuthSessionTokenKeyLabel,
		"password reset":      PasswordResetTokenKeyLabel,
		"account reference":   AuditAccountRefKeyLabel,
		"field rebind digest": FieldRebindDigestKeyLabel,
		"day form account":    DayFormAccountKeyLabel,
	} {
		key, err := DeriveTokenSigningKey(secretKey, label)
		if err != nil {
			t.Fatalf("derive the %s key: %v", name, err)
		}
		if bytes.HasPrefix(key, shown) {
			t.Errorf("the setup code gives away the beginning of the %s key", name)
		}
	}
}

func TestSetupCodeWithoutAKeyIsRefused(t *testing.T) {
	if _, err := SetupCode(nil); err == nil {
		t.Fatal("a code was derived from no key")
	}
	if SetupCodeMatches(nil, "") {
		t.Fatal("a server with no key matched an empty code")
	}
}
