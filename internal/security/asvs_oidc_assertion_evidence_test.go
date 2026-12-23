package security

import (
	"context"
	"encoding/base64"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ASVS V6.8.2, V9.1.3: the ID token is believed only on a signature made by a
// key the configured provider publishes. Every token below names a valid
// account and is otherwise in order; what differs is who signed it and which
// key its header asks the reader to use. The token's own hints (`jwk`, `jku`,
// `x5u`) are neither believed nor fetched.
func TestASVS_V6_8_2_OnlyTheConfiguredProvidersSignatureIsBelieved(t *testing.T) {
	const nonce = "nonce-assertion"
	mock, issuerCA := newMockOIDCProvider(t)
	intruder, _ := newMockOIDCProvider(t)
	foreign, foreignCounter, foreignCA := newForeignOriginServer(t)
	caFile := writeIssuerCAFile(t, slices.Concat(issuerCA, foreignCA))

	claims := func() jwt.MapClaims {
		return jwt.MapClaims{
			"iss": mock.issuer, "sub": "user-123", "aud": "ovumcy", "nonce": nonce,
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		}
	}
	signed := func(t *testing.T, signer *mockOIDCProvider, header map[string]any) string {
		t.Helper()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims())
		token.Header["kid"] = mock.keyID
		for name, value := range header {
			token.Header[name] = value
		}
		raw, err := token.SignedString(signer.privateKey)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		return raw
	}
	exchange := func(t *testing.T, idToken string) (*OIDCClient, OIDCExchangeResult, error) {
		t.Helper()
		mock.idToken, mock.omitIDToken = idToken, idToken == ""
		client := newExchangeTestClient(t, mock, caFile)
		result, err := client.ExchangeCode(context.Background(), "auth-code", "verifier-xyz", nonce)
		return client, result, err
	}

	public := intruder.privateKey.PublicKey
	intruderJWK := map[string]any{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": mock.keyID,
		"n": base64.RawURLEncoding.EncodeToString(public.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(public.E)).Bytes()),
	}

	genuine := signed(t, mock, nil)
	if _, result, err := exchange(t, genuine); err != nil || result.Claims.Subject != "user-123" {
		t.Fatalf("a token the provider signed: subject %q, err %v, want accepted", result.Claims.Subject, err)
	}

	parts := strings.Split(genuine, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode the payload: %v", err)
	}
	altered := strings.Replace(string(payload), "user-123", "user-999", 1)
	if altered == string(payload) {
		t.Fatal("the payload does not hold the subject to alter")
	}

	for _, tc := range []struct {
		name string
		raw  string
		want error
	}{
		{"no token at all", "", ErrOIDCTokenExchangeFailed},
		{"unsigned", base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + parts[1] + ".", ErrOIDCIDTokenMalformed},
		{"signature cut off", parts[0] + "." + parts[1] + ".", ErrOIDCIDTokenSignatureInvalid},
		{"claims changed after signing", parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(altered)) + "." + parts[2], ErrOIDCIDTokenSignatureInvalid},
		{"another key under the provider's key id", signed(t, intruder, nil), ErrOIDCIDTokenSignatureInvalid},
		{"the signing key in the header (jwk)", signed(t, intruder, map[string]any{"jwk": intruderJWK}), ErrOIDCIDTokenSignatureInvalid},
		{"a key set address in the header (jku)", signed(t, intruder, map[string]any{"jku": foreign.URL + "/jwks"}), ErrOIDCIDTokenSignatureInvalid},
		{"a certificate address in the header (x5u)", signed(t, intruder, map[string]any{"x5u": foreign.URL + "/cert.pem"}), ErrOIDCIDTokenSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, result, err := exchange(t, tc.raw)
			if !errors.Is(err, tc.want) {
				t.Errorf("err %v, want %v", err, tc.want)
			}
			if result.Claims.Subject != "" {
				t.Errorf("the refused token still named subject %q", result.Claims.Subject)
			}
			if count := foreignCounter.requests.Load(); count != 0 {
				t.Fatalf("%d requests went to the address the token named", count)
			}
			if strings.Contains(tc.name, "address in the header") {
				requireForeignOriginReachable(t, client, foreign, foreignCounter)
				foreignCounter.requests.Store(0)
			}
		})
	}
}
