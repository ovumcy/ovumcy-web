package security

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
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
	got := classifyIDTokenVerifyError(outage)
	if errors.Is(got, ErrOIDCIDTokenSignatureInvalid) || !errors.Is(got, ErrOIDCProviderUnreachable) {
		t.Fatalf("expected a key-fetch outage read as an unreachable provider, never a bad signature, got %v", got)
	}
}

// C6: go-oidc quotes the token's own iss and aud in the messages it builds, so
// a value the token chose must not steer the classification. An issuer refusal
// whose quoted iss mentions the key fetch is still an issuer mismatch, and an
// audience refusal whose quoted aud mentions the issuer phrase is still an
// audience one.
func TestClassifyIDTokenVerifyErrorIgnoresPhrasesTheTokenChose(t *testing.T) {
	issuer := errors.New(`oidc: id token issued by a different provider, expected "https://id.example" got "https://x/fetching keys"`)
	if got := classifyIDTokenVerifyError(issuer); !errors.Is(got, ErrOIDCIDTokenIssuerMismatch) || errors.Is(got, ErrOIDCProviderUnreachable) {
		t.Fatalf("token-chosen iss suppressed or redirected the issuer cause: %v", got)
	}
	audience := errors.New(`oidc: expected audience "ovumcy" got ["id token issued by a different provider fetching keys"]`)
	got := classifyIDTokenVerifyError(audience)
	if !errors.Is(got, ErrOIDCIDTokenAudienceMismatch) || errors.Is(got, ErrOIDCIDTokenIssuerMismatch) || errors.Is(got, ErrOIDCProviderUnreachable) {
		t.Fatalf("token-chosen aud redirected the audience cause: %v", got)
	}
}

func TestClassifyIDTokenVerifyErrorReadsATypedExpiry(t *testing.T) {
	got := classifyIDTokenVerifyError(&oidc.TokenExpiredError{Expiry: time.Now().Add(-time.Hour)})
	if !errors.Is(got, ErrOIDCIDTokenExpired) {
		t.Fatalf("an expired token carries no expiry cause: %v", got)
	}
}

func TestClassifyTokenExchangeErrorTellsATransportFaultFromARefusal(t *testing.T) {
	transport := classifyTokenExchangeError(&url.Error{Op: "Post", URL: "https://id.example/token", Err: errors.New("connection refused")})
	if !errors.Is(transport, ErrOIDCProviderUnreachable) || errors.Is(transport, ErrOIDCTokenExchangeFailed) {
		t.Fatalf("transport fault: %v", transport)
	}
	refused := classifyTokenExchangeError(&oauth2.RetrieveError{Response: &http.Response{StatusCode: http.StatusBadRequest}})
	if !errors.Is(refused, ErrOIDCTokenExchangeFailed) || errors.Is(refused, ErrOIDCProviderUnreachable) {
		t.Fatalf("provider refusal: %v", refused)
	}
}

// The expiry, audience and nonce causes read from the real verifier too, so a
// go-oidc release that rewords its audience refusal fails here.
func TestExchangeCodeNamesExpiredAudienceAndNonceRefusals(t *testing.T) {
	cases := []struct {
		name   string
		claims func(claims jwt.MapClaims)
		want   error
	}{
		{"expired", func(claims jwt.MapClaims) { claims["exp"] = time.Now().Add(-time.Hour).Unix() }, ErrOIDCIDTokenExpired},
		{"audience of another client", func(claims jwt.MapClaims) { claims["aud"] = "someone-else" }, ErrOIDCIDTokenAudienceMismatch},
		{"nonce of another sign-in", func(claims jwt.MapClaims) { claims["nonce"] = "another-nonce" }, ErrOIDCIDTokenNonceMismatch},
	}
	all := []error{ErrOIDCIDTokenExpired, ErrOIDCIDTokenAudienceMismatch, ErrOIDCIDTokenNonceMismatch, ErrOIDCIDTokenIssuerMismatch, ErrOIDCIDTokenSignatureInvalid, ErrOIDCProviderUnreachable}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			caFile := writeIssuerCAFile(t, caPEM)
			claims := jwt.MapClaims{
				"iss": mock.issuer, "sub": "subject-cause", "aud": "ovumcy",
				"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
				"nonce": "nonce-cause", "email": "owner@example.com",
			}
			tc.claims(claims)
			mock.idToken = mustSignMockIDToken(t, mock, claims)
			_, err := newExchangeTestClient(t, mock, caFile).ExchangeCode(context.Background(), "auth-code", "verifier-xyz", "nonce-cause")
			if err == nil {
				t.Fatal("expected the token to be refused")
			}
			for _, sentinel := range all {
				if got, want := errors.Is(err, sentinel), sentinel == tc.want; got != want {
					t.Fatalf("sentinel %v: matched=%t, want %t (err: %v)", sentinel, got, want, err)
				}
			}
		})
	}
}
