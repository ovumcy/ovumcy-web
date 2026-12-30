package security

import (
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
	if !regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$`).MatchString(first) {
		t.Fatalf("the code is not four groups of four typable characters")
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

// The code is shown to a person, so it must not be derived under the label of a
// key that signs or hides something else.
func TestSetupCodeHasAKeyLabelOfItsOwn(t *testing.T) {
	for name, label := range map[string]string{
		"auth session":        AuthSessionTokenKeyLabel,
		"password reset":      PasswordResetTokenKeyLabel,
		"account reference":   AuditAccountRefKeyLabel,
		"field rebind digest": FieldRebindDigestKeyLabel,
		"day form account":    DayFormAccountKeyLabel,
	} {
		if SetupCodeKeyLabel == label {
			t.Errorf("the setup code shares its key label with %s", name)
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
