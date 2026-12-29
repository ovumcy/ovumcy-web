// Package apideps holds the dependency contract of the HTTP layer: the
// Dependencies aggregate that internal/api consumes and the workflow-service
// ports it depends on. It lives outside internal/api so the composition layer
// (internal/bootstrap) can construct Dependencies without importing
// internal/api, which would otherwise create an import cycle when the api test
// helpers reuse the shared wiring. apideps deliberately imports only lower
// layers (services, models, security) and never internal/db, preserving the
// rule that internal/api stays free of any internal/db dependency.
package apideps

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

type RegistrationWorkflowService interface {
	RegisterOwnerAccount(ctx context.Context, email string, rawPassword string, confirmPassword string, setupCode string, createdAt time.Time, language string, pickup models.RegisterPickupToken) (models.User, string, error)
	RegistrationOpen(ctx context.Context) bool
	// SetupCodeRequired reports whether an open sign-up also asks for the setup
	// code.
	SetupCodeRequired() bool
}

type LoginWorkflowService interface {
	Authenticate(ctx context.Context, secretKey []byte, clientKey string, email string, password string, resetTokenTTL time.Duration, now time.Time) (services.LoginResult, error)
	// ResetAttempts clears the signing-in client's failure count; the caller
	// runs it only once the sign-in's cookie has been issued.
	ResetAttempts(clientKey string)
}

// RegisterPickupTokenStore reads and atomically consumes the nonces that back
// the sealed `ovumcy_register_pickup` cookie; a nonce is stored together with
// the account it belongs to (RegisterOwnerAccount). The interface lets tests
// substitute an in-memory implementation without spinning up a database.
type RegisterPickupTokenStore interface {
	// Peek resolves a live token's user_id without spending it, so a caller
	// can seal what it must hand over before the single-use grant is spent
	// (WEB-64, the WEB-58 shape).
	Peek(ctx context.Context, nonce string, now time.Time) (uint, bool, error)
	Consume(ctx context.Context, nonce string, now time.Time) (uint, bool, error)
}

type OIDCWorkflowService interface {
	Enabled() bool
	LocalPublicAuthEnabled() bool
	ResponseMode() security.OIDCResponseMode
	IssuerURL() string
	PostLogoutRedirectURL() string
	// ProviderLogoutEnabled is asked at LOGOUT time, not only when the
	// end-session material is stored: the transport layer composes a provider
	// redirect from a stored row only while the configuration in force still
	// asks for one.
	ProviderLogoutEnabled() bool
	StartAuth(ctx context.Context, state string, nonce string, codeVerifier string) (string, error)
	StartReauth(ctx context.Context, state string, nonce string, codeVerifier string) (string, error)
	Authenticate(ctx context.Context, code string, codeVerifier string, expectedNonce string, now time.Time) (services.OIDCLoginResult, error)
	ValidateReauthExchange(ctx context.Context, code string, codeVerifier string, expectedNonce string, expectedUserID uint, maxAuthAge time.Duration, now time.Time) error
	// SignInStop is the error OIDC sign-in stops on for a resolved user, nil
	// when sign-in reaches it.
	SignInStop(user models.User) error
	// VerifyIdentityLinkReauth checks the identity-link step-up and returns the
	// identity it resolved to; it writes nothing.
	VerifyIdentityLinkReauth(ctx context.Context, code string, codeVerifier string, expectedNonce string, targetUserID uint, maxAuthAge time.Duration, now time.Time) (security.OIDCClaims, error)
	// ConfirmAndLinkIdentity writes the link only from expectedSessionVersion,
	// bumping AuthSessionVersion in the same write, and returns the version it
	// left the account at.
	ConfirmAndLinkIdentity(ctx context.Context, targetUserID uint, expectedSessionVersion int, claims security.OIDCClaims, linkTime time.Time) (int, error)
	// UnlinkIdentity removes one identity from the account and bumps its
	// AuthSessionVersion in the same write — only from the version user
	// carries — and returns the version it left the account at; the caller
	// has already verified the current local password.
	UnlinkIdentity(ctx context.Context, user models.User, identityID uint) (int, error)
	// ListLinkedIdentities returns the identities bound to userID, for the
	// owner's own settings page.
	ListLinkedIdentities(ctx context.Context, userID uint) ([]services.LinkedOIDCIdentity, error)
}
