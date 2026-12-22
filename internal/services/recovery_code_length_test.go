package services

import (
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

var mintedRecoveryCodePattern = regexp.MustCompile(`^OVUM(-[A-HJ-NP-Z2-9]{4}){7}$`)

// ASVS V11.5.1: a minted recovery code is 28 symbols drawn from 32, 140 bits,
// and its bcrypt input stays whole (under 72 bytes).
func TestASVS_V11_5_1_MintedRecoveryCodeCarries140Bits(t *testing.T) {
	seen := map[rune]bool{}
	for range 200 {
		code, err := GenerateRecoveryCode()
		if err != nil {
			t.Fatalf("GenerateRecoveryCode: %v", err)
		}
		if !mintedRecoveryCodePattern.MatchString(code) {
			t.Fatalf("minted code %q is not OVUM- plus seven groups of four from the 32-symbol alphabet", code)
		}
		if len(code) > 72 {
			t.Fatalf("minted code is %d bytes, past bcrypt's 72-byte input", len(code))
		}
		for _, symbol := range strings.ReplaceAll(strings.TrimPrefix(code, "OVUM-"), "-", "") {
			seen[symbol] = true
		}
	}
	// 28 symbols of 5 bits each: all 32 symbols must be reachable for the 5.
	if len(seen) != 32 {
		t.Fatalf("5600 draws reached %d of 32 symbols", len(seen))
	}

	code, hash, err := GenerateRecoveryCodeHash()
	if err != nil {
		t.Fatalf("GenerateRecoveryCodeHash: %v", err)
	}
	if !mintedRecoveryCodePattern.MatchString(code) {
		t.Fatalf("GenerateRecoveryCodeHash minted %q", code)
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(code)) != nil {
		t.Fatal("the hash does not verify the whole minted code")
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(code[:len(code)-1]+"!")) == nil {
		t.Fatal("the hash ignores the last symbol of the code")
	}
}

// ASVS V11.5.1: exactly two body lengths are accepted, 28 (minted) and 12
// (issued earlier), with case, spaces and dashes normalized.
func TestASVS_V11_5_1_OnlyTheMintedAndTheEarlierLengthAreAccepted(t *testing.T) {
	alphabet := strings.Repeat("ABCDEFGHJKLMNPQRSTUVWXYZ23456789", 2)
	for length := range 41 {
		body := alphabet[:length]
		want := length == 12 || length == 28
		for _, typed := range []string{body, "ovum" + body, "  OVUM-" + strings.ToLower(body) + " ", "OVUM " + strings.Join(strings.Split(body, ""), "-")} {
			normalized := NormalizeRecoveryCode(typed)
			if got := ValidateRecoveryCodeFormat(normalized) == nil; got != want {
				t.Fatalf("body of %d symbols typed as %q: accepted=%v, want %v", length, typed, got, want)
			}
			if want && strings.ReplaceAll(normalized, "-", "") != "OVUM"+body {
				t.Fatalf("NormalizeRecoveryCode(%q) = %q", typed, normalized)
			}
		}
	}
	// The format check on its own refuses whole groups of any other count.
	for groups := range 10 {
		code := "OVUM" + strings.Repeat("-ABCD", groups)
		if got, want := ValidateRecoveryCodeFormat(code) == nil, groups == 3 || groups == 7; got != want {
			t.Fatalf("%d groups: accepted=%v, want %v", groups, got, want)
		}
	}
}
