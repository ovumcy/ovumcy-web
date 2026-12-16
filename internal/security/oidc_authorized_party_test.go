package security

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TestExchangeCodeChecksTheAuthorizedParty drives a signed, nonce-matching
// token through the real exchange: go-oidc accepts any aud that contains this
// client, so the azp and single-audience rules are this client's own. Each
// refused shape is paired with an accepted one through the same client, so the
// refusals cannot pass by refusing everything.
func TestExchangeCodeChecksTheAuthorizedParty(t *testing.T) {
	cases := []struct {
		name    string
		aud     any
		azp     string
		refusal string
	}{
		{name: "single audience without azp", aud: "ovumcy"},
		{name: "single audience, azp is this client", aud: "ovumcy", azp: "ovumcy"},
		{name: "single audience as a one-element array", aud: []string{"ovumcy"}, azp: "ovumcy"},
		{name: "several audiences, azp is this client", aud: []string{"ovumcy", "other-api"}, azp: "ovumcy", refusal: "names an audience besides this client"},
		{name: "another audience listed before this client", aud: []string{"other-api", "ovumcy"}, azp: "ovumcy", refusal: "names an audience besides this client"},
		{name: "this client listed twice", aud: []string{"ovumcy", "ovumcy"}, azp: "ovumcy"},
		{name: "azp names another client", aud: []string{"ovumcy", "other-client"}, azp: "other-client", refusal: "azp names another client"},
		{name: "single audience, azp names another client", aud: "ovumcy", azp: "other-client", refusal: "azp names another client"},
		{name: "azp is this client padded", aud: "ovumcy", azp: " ovumcy", refusal: "azp names another client"},
		{name: "azp is this client in another case", aud: "ovumcy", azp: "Ovumcy", refusal: "azp names another client"},
		{name: "several audiences without azp", aud: []string{"ovumcy", "other-client"}, refusal: "several audiences and no azp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, caPEM := newMockOIDCProvider(t)
			caFile := writeIssuerCAFile(t, caPEM)
			claims := jwt.MapClaims{
				"iss":   mock.issuer,
				"sub":   "subject-azp",
				"aud":   tc.aud,
				"exp":   time.Now().Add(time.Hour).Unix(),
				"iat":   time.Now().Unix(),
				"nonce": "nonce-azp",
				"email": "owner@example.com",
			}
			if tc.azp != "" {
				claims["azp"] = tc.azp
			}
			mock.idToken = mustSignMockIDToken(t, mock, claims)

			client := newExchangeTestClient(t, mock, caFile)
			result, err := client.ExchangeCode(context.Background(), "auth-code", "verifier-xyz", "nonce-azp")
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("expected the token to be accepted, got %v", err)
				}
				if result.Claims.Subject != "subject-azp" {
					t.Fatalf("accepted token lost its subject: %+v", result.Claims)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refusal) {
				t.Fatalf("expected refusal %q, got err %v, claims %+v", tc.refusal, err, result.Claims)
			}
		})
	}
}
