package security

import (
	"context"
	"errors"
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
	const foreign = "names an audience besides this client"
	cases := []struct {
		name    string
		aud     any
		azp     string
		extra   []string
		refusal string
	}{
		{name: "single audience without azp", aud: "ovumcy"},
		{name: "single audience, azp is this client", aud: "ovumcy", azp: "ovumcy"},
		{name: "single audience as a one-element array", aud: []string{"ovumcy"}, azp: "ovumcy"},
		{name: "this client listed twice", aud: []string{"ovumcy", "ovumcy"}, azp: "ovumcy"},
		{name: "several audiences, azp is this client", aud: []string{"ovumcy", "other-api"}, azp: "ovumcy", refusal: foreign},
		{name: "another audience listed before this client", aud: []string{"other-api", "ovumcy"}, azp: "ovumcy", refusal: foreign},
		{name: "several audiences without azp", aud: []string{"ovumcy", "other-client"}, refusal: foreign},
		{name: "azp names another client", aud: []string{"ovumcy", "other-client"}, azp: "other-client", refusal: "azp names another client"},
		{name: "single audience, azp names another client", aud: "ovumcy", azp: "other-client", refusal: "azp names another client"},
		{name: "azp is this client padded", aud: "ovumcy", azp: " ovumcy", refusal: "azp names another client"},
		{name: "azp is this client in another case", aud: "ovumcy", azp: "Ovumcy", refusal: "azp names another client"},
		{name: "allowed extra audience, azp is this client", aud: []string{"ovumcy", "project-1"}, azp: "ovumcy", extra: []string{"project-1"}},
		{name: "allowed extra audience without azp", aud: []string{"ovumcy", "project-1"}, extra: []string{"project-1"}, refusal: "several audiences and no azp"},
		{name: "allowed extra audience beside an unlisted one", aud: []string{"ovumcy", "project-1", "other-api"}, azp: "ovumcy", extra: []string{"project-1"}, refusal: foreign},
		{name: "allowed extra audience in another case", aud: []string{"ovumcy", "Project-1"}, azp: "ovumcy", extra: []string{"project-1"}, refusal: foreign},
		{name: "allowed extra audience, azp names it", aud: []string{"ovumcy", "project-1"}, azp: "project-1", extra: []string{"project-1"}, refusal: "azp names another client"},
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
			client.config.AllowedExtraAudiences = tc.extra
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
			if (tc.refusal == foreign) != errors.Is(err, ErrOIDCIDTokenForeignAudience) {
				t.Fatalf("foreign-audience sentinel mismatch for refusal %q: %v", tc.refusal, err)
			}
		})
	}
}

func TestOIDCConfigAllowedExtraAudiences(t *testing.T) {
	sanitized := sanitizeOIDCConfig(OIDCConfig{ClientID: " ovumcy ", AllowedExtraAudiences: []string{" project-1 ", "", "ovumcy", "project-1", "Project-1"}})
	if got := strings.Join(sanitized.AllowedExtraAudiences, ","); got != "project-1,Project-1" {
		t.Fatalf("expected trimmed, deduplicated, case-kept list without the client ID, got %q", got)
	}
	if err := (OIDCConfig{AllowedExtraAudiences: []string{"project 1"}}).validateExtraAudiences(); err == nil || !strings.Contains(err.Error(), "OIDC_ALLOWED_EXTRA_AUDIENCES") {
		t.Fatalf("expected an audience with inner whitespace to be refused, got %v", err)
	}
	if err := (OIDCConfig{AllowedExtraAudiences: []string{"project-1\u200b"}}).validateExtraAudiences(); err == nil {
		t.Fatal("expected an audience carrying a zero-width space to be refused")
	}
	if err := checkIDTokenAuthorizedParty([]string{"project-1"}, "", "ovumcy", []string{"project-1"}); err == nil {
		t.Fatal("expected an aud without this client to be refused even when its only entry is allowed")
	}
	if err := (OIDCConfig{AllowedExtraAudiences: []string{"project-1"}}).validateExtraAudiences(); err != nil {
		t.Fatalf("expected a plain audience to validate, got %v", err)
	}
}
