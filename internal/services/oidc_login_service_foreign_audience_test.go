package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/security"
)

// TestEveryOIDCExchangeKeepsIssuerAndSignatureRefusalsRecognisable pins that the
// sign-in exchange answers the generic failure yet keeps the issuer-mismatch and
// signature sentinels the audit line's cause reads, without the provider's text.
func TestEveryOIDCExchangeKeepsIssuerAndSignatureRefusalsRecognisable(t *testing.T) {
	for _, cause := range []error{security.ErrOIDCIDTokenIssuerMismatch, security.ErrOIDCIDTokenSignatureInvalid} {
		service := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true, exchangeErr: errors.Join(errors.New("verify oidc id_token: provider detail other-api"), cause)}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)
		_, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Now())
		if !errors.Is(err, ErrOIDCAuthenticationFailed) || !errors.Is(err, cause) {
			t.Fatalf("expected the generic failure carrying %v, got %v", cause, err)
		}
		if strings.Contains(err.Error(), "other-api") {
			t.Fatalf("exchange error leaked provider detail: %v", err)
		}
	}
}

// TestEveryOIDCExchangeKeepsAForeignAudienceRecognisable drives each of the
// service's code exchanges (sign-in, local-password or erasure step-up,
// identity link) with a foreign-audience refusal and with another exchange
// error. Both answer ErrOIDCAuthenticationFailed; only the first also carries
// the foreign-audience sentinel, and neither carries the provider's text.
func TestEveryOIDCExchangeKeepsAForeignAudienceRecognisable(t *testing.T) {
	exchanges := map[string]func(*OIDCLoginService) error{
		"sign-in": func(service *OIDCLoginService) error {
			_, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Now())
			return err
		},
		"step-up reauth": func(service *OIDCLoginService) error {
			return service.ValidateReauthExchange(context.Background(), "code", "verifier", "nonce", 7, time.Minute, time.Now())
		},
		"identity link reauth": func(service *OIDCLoginService) error {
			_, err := service.VerifyIdentityLinkReauth(context.Background(), "code", "verifier", "nonce", 7, time.Minute, time.Now())
			return err
		},
	}
	for name, exchange := range exchanges {
		t.Run(name, func(t *testing.T) {
			foreign := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true, exchangeErr: security.ErrOIDCIDTokenForeignAudience}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)
			err := exchange(foreign)
			if !errors.Is(err, ErrOIDCAuthenticationFailed) || !errors.Is(err, security.ErrOIDCIDTokenForeignAudience) {
				t.Fatalf("expected the generic failure carrying the foreign-audience cause, got %v", err)
			}

			providerDetail := errors.New("oidc nonce mismatch: provider said other-api")
			other := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true, exchangeErr: providerDetail}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)
			err = exchange(other)
			if !errors.Is(err, ErrOIDCAuthenticationFailed) || errors.Is(err, security.ErrOIDCIDTokenForeignAudience) {
				t.Fatalf("expected the bare generic failure, got %v", err)
			}
			if strings.Contains(err.Error(), "other-api") {
				t.Fatalf("exchange error leaked provider detail: %v", err)
			}
		})
	}
}
