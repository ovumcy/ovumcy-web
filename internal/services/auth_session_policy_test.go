package services

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestBuildAndParseAuthSessionToken(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	token, _, err := BuildAuthSessionTokenWithVersionAndSessionID(secret, 42, "owner", 3, testSessionEpoch, 30*time.Minute, now)
	if err != nil {
		t.Fatalf("BuildAuthSessionTokenWithVersionAndSessionID() unexpected error: %v", err)
	}

	claims, err := ParseAuthSessionToken(secret, token, now.Add(1*time.Minute))
	if err != nil {
		t.Fatalf("ParseAuthSessionToken() unexpected error: %v", err)
	}
	if claims.UserID != 42 {
		t.Fatalf("expected user id 42, got %d", claims.UserID)
	}
	if claims.Role != "owner" {
		t.Fatalf("expected role owner, got %q", claims.Role)
	}
	if claims.SessionVersion != 3 {
		t.Fatalf("expected session version 3, got %d", claims.SessionVersion)
	}
	if claims.SessionID == "" {
		t.Fatal("expected auth session token to carry a session id")
	}
}

// ASVS V7.2.3: the session id inside the signed token is looked up in the
// registry on every request, so it is a reference token: 128 random bits, never
// issued twice. That the bits come from crypto/rand is held by
// TestASVS_V11_1_2_TheCryptographicInventoryCoversTheCode in internal/api.
func TestASVS_V7_2_3_ASessionIDCarries128RandomBits(t *testing.T) {
	seen := map[string]bool{}
	var set, cleared [16]byte
	for range 1000 {
		id, err := GenerateAuthSessionID()
		if err != nil {
			t.Fatalf("GenerateAuthSessionID() error: %v", err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(id)
		if err != nil || len(raw) != 16 {
			t.Fatalf("session id %q decodes to %d bytes (%v), want 16", id, len(raw), err)
		}
		if seen[id] {
			t.Fatalf("session id %q was issued twice", id)
		}
		seen[id] = true
		for index, value := range raw {
			set[index] |= value
			cleared[index] |= ^value
		}
	}
	for index := range set {
		if set[index] != 0xff || cleared[index] != 0xff {
			t.Errorf("byte %d of a session id has a bit that never changes", index)
		}
	}
}

func TestParseAuthSessionTokenRejectsExpired(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	token, _, err := BuildAuthSessionTokenWithVersionAndSessionID(secret, 42, "owner", 1, testSessionEpoch, 1*time.Minute, now)
	if err != nil {
		t.Fatalf("BuildAuthSessionTokenWithVersionAndSessionID() unexpected error: %v", err)
	}

	_, err = ParseAuthSessionToken(secret, token, now.Add(2*time.Minute))
	if !errors.Is(err, ErrAuthSessionTokenExpired) {
		t.Fatalf("expected ErrAuthSessionTokenExpired, got %v", err)
	}
}

func TestParseAuthSessionTokenRejectsInvalidSignature(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	token, _, err := BuildAuthSessionTokenWithVersionAndSessionID(secret, 42, "owner", 1, testSessionEpoch, 30*time.Minute, now)
	if err != nil {
		t.Fatalf("BuildAuthSessionTokenWithVersionAndSessionID() unexpected error: %v", err)
	}

	_, err = ParseAuthSessionToken([]byte("other-secret"), token, now.Add(1*time.Minute))
	if !errors.Is(err, ErrAuthSessionTokenInvalid) {
		t.Fatalf("expected ErrAuthSessionTokenInvalid, got %v", err)
	}
}

func TestParseAuthSessionTokenRejectsWrongAlgorithm(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	claims := AuthSessionClaims{
		UserID:    42,
		Role:      "owner",
		SessionID: "session-for-version-normalization",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}
	unsigned := jwt.NewWithClaims(jwt.SigningMethodNone, claims)
	rawToken, err := unsigned.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign none token: %v", err)
	}

	_, err = ParseAuthSessionToken(secret, rawToken, now.Add(1*time.Minute))
	if !errors.Is(err, ErrAuthSessionTokenInvalid) {
		t.Fatalf("expected ErrAuthSessionTokenInvalid, got %v", err)
	}
}

// A token with no epoch is refused like both grant parsers refuse one, never
// normalized to 1: that would bind it to every account still at version 1
// (WEB-400).
func TestParseAuthSessionTokenRefusesMissingOrNonPositiveVersion(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	for _, version := range []int{0, -1} {
		claims := AuthSessionClaims{
			UserID:         42,
			Role:           "owner",
			SessionVersion: version,
			SessionID:      "session-without-epoch",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
				IssuedAt:  jwt.NewNumericDate(now),
			},
		}
		rawToken, err := signAuthSessionClaims(secret, &claims)
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}

		if _, err := ParseAuthSessionToken(secret, rawToken, now.Add(1*time.Minute)); !errors.Is(err, ErrAuthSessionTokenInvalid) {
			t.Fatalf("sv=%d: expected ErrAuthSessionTokenInvalid, got %v", version, err)
		}
	}
}

func TestParseAuthSessionTokenRejectsMissingSessionID(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	claims := AuthSessionClaims{
		UserID:         42,
		Role:           "owner",
		SessionVersion: 1,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}
	rawToken, err := signAuthSessionClaims(secret, &claims)
	if err != nil {
		t.Fatalf("sign missing-session-id token: %v", err)
	}

	_, err = ParseAuthSessionToken(secret, rawToken, now.Add(1*time.Minute))
	if !errors.Is(err, ErrAuthSessionTokenInvalid) {
		t.Fatalf("expected ErrAuthSessionTokenInvalid, got %v", err)
	}
}
