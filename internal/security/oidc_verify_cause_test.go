package security

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TestClassifyIDTokenVerifyErrorReadsTheRealVerifier drives a signed token
// through the real exchange and the real go-oidc verifier, so a library release
// that rewords either refusal fails here instead of silently dropping the
// audit cause. Each case must carry exactly its own sentinel, and an accepted
// token carries none.
func TestClassifyIDTokenVerifyErrorReadsTheRealVerifier(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, mock *mockOIDCProvider, claims jwt.MapClaims) string
		want   error
	}{
		{
			name: "valid token",
			mutate: func(t *testing.T, mock *mockOIDCProvider, claims jwt.MapClaims) string {
				return mustSignMockIDToken(t, mock, claims)
			},
		},
		{
			name: "issuer is another provider",
			mutate: func(t *testing.T, mock *mockOIDCProvider, claims jwt.MapClaims) string {
				claims["iss"] = "https://impersonator.example"
				return mustSignMockIDToken(t, mock, claims)
			},
			want: ErrOIDCIDTokenIssuerMismatch,
		},
		{
			name: "signature does not verify",
			mutate: func(t *testing.T, mock *mockOIDCProvider, claims jwt.MapClaims) string {
				token := mustSignMockIDToken(t, mock, claims)
				dot := strings.LastIndex(token, ".")
				signature := []byte(token[dot+1:])
				if signature[0] == 'A' {
					signature[0] = 'B'
				} else {
					signature[0] = 'A'
				}
				return token[:dot+1] + string(signature)
			},
			want: ErrOIDCIDTokenSignatureInvalid,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			caFile := writeIssuerCAFile(t, caPEM)
			claims := jwt.MapClaims{
				"iss":   mock.issuer,
				"sub":   "subject-cause",
				"aud":   "ovumcy",
				"exp":   time.Now().Add(time.Hour).Unix(),
				"iat":   time.Now().Unix(),
				"nonce": "nonce-cause",
				"email": "owner@example.com",
			}
			mock.idToken = tc.mutate(t, mock, claims)

			client := newExchangeTestClient(t, mock, caFile)
			_, err := client.ExchangeCode(context.Background(), "auth-code", "verifier-xyz", "nonce-cause")
			if tc.want == nil {
				if err != nil {
					t.Fatalf("expected the token to be accepted, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected the token to be refused")
			}
			for _, sentinel := range []error{ErrOIDCIDTokenIssuerMismatch, ErrOIDCIDTokenSignatureInvalid} {
				if got, want := errors.Is(err, sentinel), sentinel == tc.want; got != want {
					t.Fatalf("sentinel %v: matched=%t, want %t (err: %v)", sentinel, got, want, err)
				}
			}
		})
	}
}

// TestClassifyIDTokenVerifyErrorLeavesOtherRefusalsUnclassified keeps the cause
// a statement about the two refusals only: an expired token or any other text
// stays plain.
func TestClassifyIDTokenVerifyErrorLeavesOtherRefusalsUnclassified(t *testing.T) {
	plain := errors.New("oidc: token is expired")
	got := classifyIDTokenVerifyError(plain)
	if got != plain {
		t.Fatalf("expected an unrecognised refusal back unchanged, got %v", got)
	}
}

// TestClassifyIDTokenVerifyErrorLeavesAKeyFetchOutageUnclassified: go-oidc
// wraps a failed JWKS fetch as "failed to verify signature: fetching keys …"
// (oidc/verify.go, oidc/jwks.go); that is an outage, not a bad signature.
func TestClassifyIDTokenVerifyErrorLeavesAKeyFetchOutageUnclassified(t *testing.T) {
	outage := errors.New("failed to verify signature: fetching keys oidc: get keys failed: 503 Service Unavailable")
	if got := classifyIDTokenVerifyError(outage); got != outage {
		t.Fatalf("expected a key-fetch outage back unclassified, got %v", got)
	}
}
