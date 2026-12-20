package security

import (
	"bytes"
	"errors"
	"testing"
)

func TestAuditAccountRefIsKeyedStableAndPerEmail(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	other := []byte("fedcba9876543210fedcba9876543210")

	first, err := AuditAccountRef(key, "owner@example.com")
	if err != nil || len(first) != 16 {
		t.Fatalf("ref = %q, err %v, want 16 hex characters", first, err)
	}
	again, _ := AuditAccountRef(key, "owner@example.com")
	if again != first {
		t.Fatalf("same email gave %q then %q", first, again)
	}
	if different, _ := AuditAccountRef(key, "other@example.com"); different == first {
		t.Fatal("two emails share a reference")
	}
	if rotated, _ := AuditAccountRef(other, "owner@example.com"); rotated == first {
		t.Fatal("rotating the secret kept the reference")
	}
}

// The vector was computed outside this code (HKDF-SHA256 with the token-signing
// salt and the label, then HMAC-SHA256 of the email, first 16 hex): a change to
// the derivation, the label or the truncation breaks every reference an
// operator already holds, and must be a decision.
func TestAuditAccountRefGoldenVector(t *testing.T) {
	got, err := AuditAccountRef([]byte("0123456789abcdef0123456789abcdef"), "owner@example.com")
	if err != nil {
		t.Fatalf("AuditAccountRef: %v", err)
	}
	if want := "00a95eb2ff75805b"; got != want {
		t.Fatalf("ref = %q, want %q", got, want)
	}
}

// A reference must not be derivable from a key another feature holds: the
// audit key differs from the key of any other label over the same secret.
func TestAuditAccountRefKeyDiffersFromAnotherLabelsKey(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	audit, err := DeriveTokenSigningKey(secret, AuditAccountRefKeyLabel)
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{DayFormAccountKeyLabel, FieldRebindDigestKeyLabel, "ovumcy.audit-account-ref.v2"} {
		other, err := DeriveTokenSigningKey(secret, label)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(audit, other) {
			t.Fatalf("the audit key equals the key of %q", label)
		}
	}
	if AuditAccountRefKeyLabel == DayFormAccountKeyLabel || AuditAccountRefKeyLabel == FieldRebindDigestKeyLabel || DayFormAccountKeyLabel == FieldRebindDigestKeyLabel {
		t.Fatal("two features share one HKDF label")
	}
}

func TestAuditAccountRefRefusesMissingInputs(t *testing.T) {
	if _, err := AuditAccountRef([]byte("0123456789abcdef0123456789abcdef"), "  "); !errors.Is(err, ErrAuditAccountRefEmailRequired) {
		t.Fatalf("blank email: %v", err)
	}
	if _, err := AuditAccountRef(nil, "owner@example.com"); !errors.Is(err, ErrTokenSigningKeyMissing) {
		t.Fatalf("empty secret: %v", err)
	}
}
