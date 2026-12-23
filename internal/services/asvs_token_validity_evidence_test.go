package services

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// ASVS V9.1.3: the key that checks the server's own tokens is the server's. A
// token signed with another key is refused whatever key its header names.
func TestASVS_V9_1_3_ATokenCannotNameItsOwnKey(t *testing.T) {
	secret, other := []byte("test-auth-secret"), []byte("another-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	sessionToken, _, err := BuildAuthSessionTokenWithVersionAndSessionID(secret, 42, "owner", 1, testSessionEpoch, time.Hour, now)
	if err != nil {
		t.Fatalf("mint a session token: %v", err)
	}
	sessionClaims, err := ParseAuthSessionToken(secret, sessionToken, now)
	if err != nil {
		t.Fatalf("read the session token back: %v", err)
	}
	resetToken, err := BuildPasswordResetToken(secret, 42, "$2a$10$testhashvaluefortokenclaims", 1, testSessionEpoch, PasswordResetTokenPurposeRecovery, time.Hour, now)
	if err != nil {
		t.Fatalf("mint a reset token: %v", err)
	}
	resetClaims, err := ParsePasswordResetToken(secret, resetToken, now)
	if err != nil {
		t.Fatalf("read the reset token back: %v", err)
	}

	for _, kind := range []struct {
		name    string
		domain  authTokenDomain
		claims  jwt.Claims
		read    func(token string) error
		invalid error
	}{
		{"session", authSessionTokenDomain, sessionClaims, func(token string) error { _, err := ParseAuthSessionToken(secret, token, now); return err }, ErrAuthSessionTokenInvalid},
		{"password reset", passwordResetTokenDomain, resetClaims, func(token string) error { _, err := ParsePasswordResetToken(secret, token, now); return err }, ErrPasswordResetTokenInvalid},
	} {
		own, err := security.DeriveTokenSigningKey(secret, kind.domain.keyLabel)
		if err != nil {
			t.Fatalf("derive the server's signing key: %v", err)
		}
		for name, header := range map[string]map[string]any{
			"no hint": {},
			"jwk":     {"jwk": map[string]any{"kty": "oct", "alg": "HS256", "k": base64.RawURLEncoding.EncodeToString(other)}},
			"jku":     {"jku": "https://attacker.example/jwks"},
			"x5u":     {"x5u": "https://attacker.example/cert"},
			"kid":     {"kid": string(other)},
		} {
			t.Run(kind.name+" "+name, func(t *testing.T) {
				sign := func(key []byte) string {
					token := jwt.NewWithClaims(jwt.SigningMethodHS256, kind.claims)
					token.Header["typ"] = kind.domain.typ
					for field, value := range header {
						token.Header[field] = value
					}
					raw, err := token.SignedString(key)
					if err != nil {
						t.Fatalf("sign: %v", err)
					}
					return raw
				}
				if err := kind.read(sign(own)); err != nil {
					t.Errorf("signed with the server's key: %v, want accepted", err)
				}
				if err := kind.read(sign(other)); !errors.Is(err, kind.invalid) {
					t.Errorf("signed with another key: %v, want %v", err, kind.invalid)
				}
			})
		}
	}
}

// TestASVS_V9_2_1_ATokenCountsOnlyInsideItsValidityWindow holds both signed
// tokens the server issues to the window they carry, at its edges: accepted up
// to the second before `exp`, refused from `exp` on, and refused before `nbf`
// when a correctly signed token carries one (the server's own tokens do not).
func TestASVS_V9_2_1_ATokenCountsOnlyInsideItsValidityWindow(t *testing.T) {
	secret := []byte("test-auth-secret")
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)
	const ttl = 10 * time.Minute

	sessionToken, _, err := BuildAuthSessionTokenWithVersionAndSessionID(secret, 42, "owner", 1, testSessionEpoch, ttl, now)
	if err != nil {
		t.Fatalf("mint a session token: %v", err)
	}
	resetToken, err := BuildPasswordResetToken(secret, 42, "$2a$10$testhashvaluefortokenclaims", 1, testSessionEpoch, PasswordResetTokenPurposeRecovery, ttl, now)
	if err != nil {
		t.Fatalf("mint a reset token: %v", err)
	}

	for _, tc := range []struct {
		name    string
		token   string
		read    func(token string, at time.Time) error
		resign  func(t *testing.T, notBefore time.Time) string
		expired error
		invalid error
	}{
		{
			name:  "session",
			token: sessionToken,
			read: func(token string, at time.Time) error {
				_, err := ParseAuthSessionToken(secret, token, at)
				return err
			},
			resign: func(t *testing.T, notBefore time.Time) string {
				claims, err := ParseAuthSessionToken(secret, sessionToken, now)
				if err != nil {
					t.Fatalf("read the session token back: %v", err)
				}
				claims.NotBefore = jwt.NewNumericDate(notBefore)
				token, err := signAuthSessionClaims(secret, claims)
				if err != nil {
					t.Fatalf("sign the session token again: %v", err)
				}
				return token
			},
			expired: ErrAuthSessionTokenExpired,
			invalid: ErrAuthSessionTokenInvalid,
		},
		{
			name:  "password reset",
			token: resetToken,
			read: func(token string, at time.Time) error {
				_, err := ParsePasswordResetToken(secret, token, at)
				return err
			},
			resign: func(t *testing.T, notBefore time.Time) string {
				claims, err := ParsePasswordResetToken(secret, resetToken, now)
				if err != nil {
					t.Fatalf("read the reset token back: %v", err)
				}
				claims.NotBefore = jwt.NewNumericDate(notBefore)
				token, err := signPasswordResetClaims(secret, claims)
				if err != nil {
					t.Fatalf("sign the reset token again: %v", err)
				}
				return token
			},
			expired: ErrPasswordResetTokenExpired,
			invalid: ErrPasswordResetTokenInvalid,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.read(tc.token, now.Add(ttl-time.Second)); err != nil {
				t.Errorf("a second before exp: %v, want accepted", err)
			}
			for _, late := range []time.Duration{0, time.Second, 24 * time.Hour} {
				if err := tc.read(tc.token, now.Add(ttl+late)); !errors.Is(err, tc.expired) {
					t.Errorf("%s after exp: %v, want %v", late, err, tc.expired)
				}
			}

			notBefore := now.Add(5 * time.Minute)
			delayed := tc.resign(t, notBefore)
			if err := tc.read(delayed, notBefore.Add(-time.Second)); !errors.Is(err, tc.invalid) {
				t.Errorf("a second before nbf: %v, want %v", err, tc.invalid)
			}
			if err := tc.read(delayed, notBefore); err != nil {
				t.Errorf("at nbf: %v, want accepted", err)
			}
		})
	}
}
