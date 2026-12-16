package security

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The configured OIDC_ISSUER_URL is the only issuer this client trusts. Both
// checks below are go-oidc's, reached through loadProvider's wiring: the
// discovery document's "issuer" must equal the configured URL (oidc.NewProvider
// without InsecureIssuerURLContext), and every ID token's iss must equal it too
// (provider.Verifier without SkipIssuerCheck). A second, real mock IdP supplies
// the foreign issuer, so the refused value is a live issuer URL and not a
// made-up string.

// TestExchangeCodeRefusesAnIDTokenFromAnotherIssuer drives the real code
// exchange. The rows expecting the issuer refusal are signed with the configured
// issuer's own key, so the signature check passes and only the issuer
// comparison can refuse them; those rows are red on the mutant that adds
// SkipIssuerCheck: true to the oidc.Config loadProvider passes to
// provider.Verifier. The row the second issuer signed itself pins the
// signature refusal instead.
func TestExchangeCodeRefusesAnIDTokenFromAnotherIssuer(t *testing.T) {
	other, _ := newMockOIDCProvider(t)
	const issuerRefusal = "issued by a different provider"

	cases := []struct {
		name    string
		iss     func(mock *mockOIDCProvider) any
		signer  func(mock *mockOIDCProvider) *mockOIDCProvider
		refusal string
	}{
		{name: "configured issuer", iss: func(m *mockOIDCProvider) any { return m.issuer }},
		{name: "second issuer, signed by the configured issuer's key", iss: func(*mockOIDCProvider) any { return other.issuer }, refusal: issuerRefusal},
		// A token the second issuer minted itself: go-oidc checks the signature
		// before the issuer, so the configured JWKS refuses it first.
		{name: "second issuer, signed by its own key", iss: func(*mockOIDCProvider) any { return other.issuer }, signer: func(*mockOIDCProvider) *mockOIDCProvider { return other }, refusal: "failed to verify signature"},
		{name: "configured issuer with a trailing slash", iss: func(m *mockOIDCProvider) any { return m.issuer + "/" }, refusal: issuerRefusal},
		{name: "iss absent", iss: func(*mockOIDCProvider) any { return nil }, refusal: issuerRefusal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			caFile := writeIssuerCAFile(t, caPEM)
			claims := jwt.MapClaims{
				"sub":   "subject-iss",
				"aud":   "ovumcy",
				"exp":   time.Now().Add(time.Hour).Unix(),
				"iat":   time.Now().Unix(),
				"nonce": "nonce-iss",
				"email": "owner@example.com",
			}
			if iss := tc.iss(mock); iss != nil {
				claims["iss"] = iss
			}
			signer := mock
			if tc.signer != nil {
				signer = tc.signer(mock)
			}
			mock.idToken = mustSignMockIDToken(t, signer, claims)

			client := newExchangeTestClient(t, mock, caFile)
			result, err := client.ExchangeCode(context.Background(), "auth-code", "verifier-xyz", "nonce-iss")
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("a token from the configured issuer must be accepted, got %v", err)
				}
				if result.Claims.Subject != "subject-iss" {
					t.Fatalf("accepted token lost its subject: %+v", result.Claims)
				}
				return
			}
			if err == nil {
				t.Fatalf("an ID token whose iss is not the configured issuer was accepted: claims %+v", result.Claims)
			}
			if !strings.Contains(err.Error(), tc.refusal) {
				t.Fatalf("expected refusal %q, got %v", tc.refusal, err)
			}
		})
	}
}

// TestLoadProviderRefusesADiscoveryDocumentNamingAnotherIssuer serves, from the
// configured issuer URL, a discovery document whose "issuer" member names
// another issuer. Every endpoint in it stays on the configured origin, so the
// origin pins in loadProvider cannot be what refuses it. Red on the mutant that
// wraps loadProvider's context in oidc.InsecureIssuerURLContext before
// oidc.NewProvider.
func TestLoadProviderRefusesADiscoveryDocumentNamingAnotherIssuer(t *testing.T) {
	other, _ := newMockOIDCProvider(t)

	cases := []struct {
		name    string
		issuer  func(mock *mockOIDCProvider) string
		refused bool
	}{
		{name: "configured issuer", issuer: func(*mockOIDCProvider) string { return "" }},
		{name: "second issuer", issuer: func(*mockOIDCProvider) string { return other.issuer }, refused: true},
		{name: "configured issuer with a trailing slash", issuer: func(m *mockOIDCProvider) string { return m.issuer + "/" }, refused: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			mock.discoveryIssuer = tc.issuer(mock)
			client := newExchangeTestClient(t, mock, writeIssuerCAFile(t, caPEM))

			_, verifier, err := client.loadProvider(client.clientContext(context.Background()))
			if !tc.refused {
				if err != nil || verifier == nil {
					t.Fatalf("discovery naming the configured issuer must load, got verifier %v, err %v", verifier, err)
				}
				return
			}
			if err == nil {
				t.Fatal("a discovery document naming another issuer was adopted")
			}
			if !strings.Contains(err.Error(), "did not match the issuer URL returned by provider") {
				t.Fatalf("refused, but not by the issuer check: %v", err)
			}
		})
	}
}
