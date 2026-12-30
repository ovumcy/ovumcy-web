package services

import (
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// The policy counts characters and the hash counts bytes: the longest password
// the policy accepts, in the widest characters, must hash and compare.
func TestMR4TheLongestPasswordInBytesCanBeStored(t *testing.T) {
	password := strings.Repeat("\U0001F511", maxPasswordRunes)
	if len(password) != maxStoredPasswordBytes {
		t.Fatalf("test setup: %d bytes, want %d", len(password), maxStoredPasswordBytes)
	}
	stored, err := hashPassword(password)
	if err != nil {
		t.Fatalf("hashPassword: %v", err)
	}
	if err := comparePasswordHash(stored, password); err != nil {
		t.Fatalf("the stored password does not compare: %v", err)
	}
}

// A password that fits bcrypt has one stored form, the plain one: the form of a
// long password never answers for it.
func TestMR4ThePlainLimitIsNotALongPassword(t *testing.T) {
	password := strings.Repeat("a", bcryptInputLimit)
	digest, err := bcrypt.GenerateFromPassword(longPasswordDigest(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("GenerateFromPassword: %v", err)
	}
	if err := comparePasswordHash(longPasswordHashMarker+string(digest), password); err == nil {
		t.Fatalf("a password of %d bytes matched the stored form of a long one", bcryptInputLimit)
	}
}
