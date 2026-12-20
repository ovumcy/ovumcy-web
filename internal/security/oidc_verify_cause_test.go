package security

import (
	"context"
	"encoding/base64"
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
	cases := map[string]struct {
		message string
		want    error
		other   error
	}{
		"transport fault": {
			message: `failed to verify signature: fetching keys oidc: get keys failed Get "https://id.example/jwks": dial tcp: connection refused`,
			want:    ErrOIDCProviderUnreachable, other: ErrOIDCDiscoveryInvalid,
		},
		"non-200 key set": {
			message: "failed to verify signature: fetching keys oidc: get keys failed: 503 Service Unavailable",
			want:    ErrOIDCDiscoveryInvalid, other: ErrOIDCProviderUnreachable,
		},
		"key set that does not parse": {
			message: "failed to verify signature: fetching keys oidc: failed to decode keys: invalid character '<' <html>",
			want:    ErrOIDCDiscoveryInvalid, other: ErrOIDCProviderUnreachable,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := classifyIDTokenVerifyError(errors.New(tc.message))
			if errors.Is(got, ErrOIDCIDTokenSignatureInvalid) || !errors.Is(got, tc.want) || errors.Is(got, tc.other) {
				t.Fatalf("a key-fetch failure must read as %v, never a bad signature or %v, got %v", tc.want, tc.other, got)
			}
		})
	}
}

// go-oidc quotes an unsupported header alg into "oidc: malformed jwt: …", and
// the alg is the token's to choose: whatever phrase it holds, the refusal is a
// malformed token, never a key-fetch outage or a bad signature.
func TestClassifyIDTokenVerifyErrorReadsAMalformedTokenWhateverItsAlgSays(t *testing.T) {
	for _, alg := range []string{"fetching keys", "failed to verify signature", "failed to verify id token signature", "no public keys able to verify jwt", "none"} {
		message := `oidc: malformed jwt: go-jose/go-jose: unexpected signature algorithm "` + alg + `"; expected ["RS256"]`
		got := classifyIDTokenVerifyError(errors.New(message))
		if !errors.Is(got, ErrOIDCIDTokenMalformed) || errors.Is(got, ErrOIDCProviderUnreachable) || errors.Is(got, ErrOIDCDiscoveryInvalid) || errors.Is(got, ErrOIDCIDTokenSignatureInvalid) {
			t.Fatalf("alg %q: cause is not malformed alone: %v", alg, got)
		}
	}
	// A phrase that is not at the head of the verifier's own message is not it.
	embedded := errors.New(`oidc: something quoted "failed to verify signature: fetching keys"`)
	if got := classifyIDTokenVerifyError(embedded); got != embedded {
		t.Fatalf("a key-fetch phrase in the middle of a message was classified: %v", got)
	}
}

// The same through the real verifier: a token whose header names an alg the
// verifier cannot accept is refused as malformed.
func TestExchangeCodeReadsAnUnsupportedHeaderAlgAsMalformed(t *testing.T) {
	for _, alg := range []string{"fetching keys", "failed to verify signature"} {
		t.Run(alg, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			caFile := writeIssuerCAFile(t, caPEM)
			header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"` + alg + `","typ":"JWT"}`))
			payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"` + mock.issuer + `"}`))
			mock.idToken = header + "." + payload + "." + base64.RawURLEncoding.EncodeToString([]byte("sig"))
			_, err := newExchangeTestClient(t, mock, caFile).ExchangeCode(context.Background(), "auth-code", "verifier-xyz", "nonce-cause")
			if !errors.Is(err, ErrOIDCIDTokenMalformed) || errors.Is(err, ErrOIDCProviderUnreachable) || errors.Is(err, ErrOIDCIDTokenSignatureInvalid) {
				t.Fatalf("alg %q: want malformed alone, got %v", alg, err)
			}
		})
	}
}

// A token response with no id_token is the provider refusing the sign-in, not
// a verification outcome: it reads as an exchange failure.
func TestExchangeCodeReadsAMissingIDTokenAsAnExchangeFailure(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.omitIDToken = true
	_, err := newExchangeTestClient(t, mock, writeIssuerCAFile(t, caPEM)).ExchangeCode(context.Background(), "auth-code", "verifier-xyz", "nonce-cause")
	if !errors.Is(err, ErrOIDCTokenExchangeFailed) || errors.Is(err, ErrOIDCProviderUnreachable) {
		t.Fatalf("want an exchange failure alone, got %v", err)
	}
}

func TestClassifyDiscoveryErrorTellsATransportFaultFromAnUnusableAnswer(t *testing.T) {
	transport := classifyDiscoveryError(&url.Error{Op: "Get", URL: "https://id.example/.well-known/openid-configuration", Err: errors.New("connection refused")})
	if !errors.Is(transport, ErrOIDCProviderUnreachable) || errors.Is(transport, ErrOIDCDiscoveryInvalid) {
		t.Fatalf("transport fault: %v", transport)
	}
	if got := classifyDiscoveryError(context.DeadlineExceeded); !errors.Is(got, ErrOIDCProviderUnreachable) {
		t.Fatalf("timeout: %v", got)
	}
	for _, answer := range []error{
		errors.New("404 Not Found: <html>"),
		errors.New("oidc: failed to decode provider discovery object: invalid character"),
		&oidc.IssuerMismatchError{Provided: "https://id.example", Discovered: "https://other.example"},
	} {
		if got := classifyDiscoveryError(answer); !errors.Is(got, ErrOIDCDiscoveryInvalid) || errors.Is(got, ErrOIDCProviderUnreachable) {
			t.Fatalf("%v: %v", answer, got)
		}
	}
}

// Through loadProvider: a refused discovered endpoint and a document that does
// not parse are discovery_invalid; a provider nobody answers for is unreachable.
func TestLoadProviderNamesDiscoveryInvalidAndUnreachableApart(t *testing.T) {
	load := func(t *testing.T, mock *mockOIDCProvider, issuer string, caPEM []byte) error {
		t.Helper()
		client := NewOIDCClient(OIDCConfig{
			Enabled: true, IssuerURL: issuer, ClientID: "ovumcy", ClientSecret: "test-secret",
			RedirectURL: "https://ovumcy.example/auth/oidc/callback", CAFile: writeIssuerCAFile(t, caPEM),
			LoginMode: OIDCLoginModeHybrid, LogoutMode: OIDCLogoutModeAuto,
		})
		_, _, err := client.loadProvider(client.clientContext(context.Background()))
		return err
	}
	document := func(issuer string, endpoints string) string {
		return `{"issuer": "` + issuer + `", ` + endpoints + `, "response_types_supported": ["code"], "subject_types_supported": ["public"], "id_token_signing_alg_values_supported": ["RS256"]}`
	}
	cases := map[string]func(mock *mockOIDCProvider) string{
		"foreign jwks_uri": func(mock *mockOIDCProvider) string {
			return document(mock.issuer, `"authorization_endpoint": "`+mock.issuer+`/authorize", "token_endpoint": "`+mock.issuer+`/token", "jwks_uri": "https://other.example/jwks"`)
		},
		"foreign token_endpoint": func(mock *mockOIDCProvider) string {
			return document(mock.issuer, `"authorization_endpoint": "`+mock.issuer+`/authorize", "token_endpoint": "https://other.example/token", "jwks_uri": "`+mock.issuer+`/jwks"`)
		},
		"foreign authorization_endpoint": func(mock *mockOIDCProvider) string {
			return document(mock.issuer, `"authorization_endpoint": "https://other.example/authorize", "token_endpoint": "`+mock.issuer+`/token", "jwks_uri": "`+mock.issuer+`/jwks"`)
		},
		"document that does not parse": func(*mockOIDCProvider) string { return "<html>not json</html>" },
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			mock.discoveryRawBody = body(mock)
			err := load(t, mock, mock.issuer, caPEM)
			if !errors.Is(err, ErrOIDCDiscoveryInvalid) || errors.Is(err, ErrOIDCProviderUnreachable) {
				t.Fatalf("want discovery_invalid alone, got %v", err)
			}
		})
	}
	t.Run("nobody answers", func(t *testing.T) {
		mock, caPEM := newMockOIDCProvider(t)
		err := load(t, mock, "https://127.0.0.1:1", caPEM)
		if !errors.Is(err, ErrOIDCProviderUnreachable) || errors.Is(err, ErrOIDCDiscoveryInvalid) {
			t.Fatalf("want provider_unreachable alone, got %v", err)
		}
	})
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
