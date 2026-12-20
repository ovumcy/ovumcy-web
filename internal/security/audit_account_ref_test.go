package security

import (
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

func TestAuditAccountRefRefusesMissingInputs(t *testing.T) {
	if _, err := AuditAccountRef([]byte("0123456789abcdef0123456789abcdef"), "  "); !errors.Is(err, ErrAuditAccountRefEmailRequired) {
		t.Fatalf("blank email: %v", err)
	}
	if _, err := AuditAccountRef(nil, "owner@example.com"); !errors.Is(err, ErrTokenSigningKeyMissing) {
		t.Fatalf("empty secret: %v", err)
	}
}
