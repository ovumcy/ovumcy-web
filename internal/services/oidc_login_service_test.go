package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

type stubOIDCProviderClient struct {
	enabled       bool
	authURL       string
	config        security.OIDCConfig
	exchange      security.OIDCExchangeResult
	authErr       error
	exchangeErr   error
	lastAuthExtra map[string]string

	// userInfo is what UserInfoClaims answers; nil answers
	// security.ErrOIDCUserInfoUnavailable, a provider with no endpoint.
	// userInfoErr, when set, is returned instead. userInfoCalls counts the
	// calls and userInfoExchange keeps the exchange the last one was handed.
	userInfo         *security.OIDCClaims
	userInfoErr      error
	userInfoCalls    int
	userInfoExchange security.OIDCExchangeResult
}

func (stub *stubOIDCProviderClient) Enabled() bool {
	return stub.enabled
}

func (stub *stubOIDCProviderClient) LocalPublicAuthEnabled() bool {
	return stub.config.LocalPublicAuthEnabled()
}

func (stub *stubOIDCProviderClient) Config() security.OIDCConfig {
	return stub.config
}

func (stub *stubOIDCProviderClient) AuthCodeURL(_ context.Context, _, _, _ string, extra map[string]string) (string, error) {
	stub.lastAuthExtra = extra
	if stub.authErr != nil {
		return "", stub.authErr
	}
	return stub.authURL, nil
}

func (stub *stubOIDCProviderClient) ExchangeCode(context.Context, string, string, string) (security.OIDCExchangeResult, error) {
	if stub.exchangeErr != nil {
		return security.OIDCExchangeResult{}, stub.exchangeErr
	}
	return stub.exchange, nil
}

func (stub *stubOIDCProviderClient) UserInfoClaims(_ context.Context, exchange security.OIDCExchangeResult) (security.OIDCClaims, error) {
	stub.userInfoCalls++
	stub.userInfoExchange = exchange
	switch {
	case stub.userInfoErr != nil:
		return security.OIDCClaims{}, stub.userInfoErr
	case stub.userInfo == nil:
		return security.OIDCClaims{}, security.ErrOIDCUserInfoUnavailable
	}
	return *stub.userInfo, nil
}

type stubOIDCIdentityStore struct {
	identity       models.OIDCIdentity
	found          bool
	findErr        error
	createErr      error
	touchedID      uint
	touchedUserID  uint
	touchedAt      time.Time
	created        models.OIDCIdentity
	createCallSeen bool
	// lastIssuer / lastSubject record the lookup key the service handed over.
	// Without them the stub answers every (issuer, subject) with the same
	// identity, so a swapped or constant key at the resolution seam changes
	// nothing observable and a mis-scoped link would go unnoticed.
	lastIssuer  string
	lastSubject string

	revokedFromVersion int
	requiredVersion    int
	revokeErr          error

	revokedOnCreate bool
	listed          []models.OIDCIdentity
	listErr         error
	lastListUserID  uint
	deleteErr       error
	deleteCalls     int
	deletedID       uint
	// deleteNotFound simulates a delete that loses a race: the owner-scoped read
	// above found the identity, but by the time the delete runs it is already
	// gone — (false, nil), not an error.
	deleteNotFound bool

	deleteLocalSignInOpen bool
}

func (stub *stubOIDCIdentityStore) FindByIssuerSubject(_ context.Context, issuer string, subject string) (models.OIDCIdentity, bool, error) {
	stub.lastIssuer = issuer
	stub.lastSubject = subject
	if stub.findErr != nil {
		return models.OIDCIdentity{}, false, stub.findErr
	}
	if !stub.found {
		return models.OIDCIdentity{}, false, nil
	}
	return stub.identity, true, nil
}

func (stub *stubOIDCIdentityStore) Create(ctx context.Context, identity *models.OIDCIdentity) error {
	stub.createCallSeen = true
	if identity != nil {
		stub.created = *identity
	}
	return stub.createErr
}

// CreateAndRevokeSessions records into the same fields as Create — a link is a
// link to the assertions that read them — and additionally marks that the
// write carried the session-version bump.
func (stub *stubOIDCIdentityStore) CreateAndRevokeSessions(ctx context.Context, identity *models.OIDCIdentity, expectedSessionVersion int) error {
	stub.revokedOnCreate = true
	stub.revokedFromVersion = expectedSessionVersion
	if stub.revokeErr != nil {
		return stub.revokeErr
	}
	return stub.Create(ctx, identity)
}

func (stub *stubOIDCIdentityStore) RequireOwnerSession(_ context.Context, _ uint, sessionVersion int) error {
	stub.requiredVersion = sessionVersion
	return stub.revokeErr
}

func (stub *stubOIDCIdentityStore) ListByUser(_ context.Context, userID uint) ([]models.OIDCIdentity, error) {
	stub.lastListUserID = userID
	if stub.listErr != nil {
		return nil, stub.listErr
	}
	owned := make([]models.OIDCIdentity, 0, len(stub.listed))
	for _, identity := range stub.listed {
		if identity.UserID == userID {
			owned = append(owned, identity)
		}
	}
	return owned, nil
}

func (stub *stubOIDCIdentityStore) DeleteForUserAndRevokeSessions(_ context.Context, userID uint, identityID uint, _ int, localSignInOpen bool) (bool, error) {
	stub.deleteCalls++
	stub.deleteLocalSignInOpen = localSignInOpen
	if stub.deleteErr != nil {
		return false, stub.deleteErr
	}
	if stub.deleteNotFound {
		return false, nil
	}
	for index, identity := range stub.listed {
		if identity.ID == identityID && identity.UserID == userID {
			stub.listed = append(stub.listed[:index], stub.listed[index+1:]...)
			stub.deletedID = identityID
			return true, nil
		}
	}
	return false, nil
}

func (stub *stubOIDCIdentityStore) TouchLastUsed(ctx context.Context, identityID uint, userID uint, usedAt time.Time) error {
	stub.touchedID = identityID
	stub.touchedUserID = userID
	stub.touchedAt = usedAt
	return nil
}

type stubOIDCUserStore struct {
	byID    models.User
	byIDErr error
	// lastLookupID records the id the service resolved the account with. The
	// stub answers any id with the same user, so this is the only way a test
	// can see the account lookup being scoped to the linked identity's owner
	// rather than to a constant.
	lastLookupID    uint
	byEmail         models.User
	byEmailFound    bool
	byEmailAll      []models.User
	byEmailErr      error
	lastLookupEmail string
}

type stubOIDCAutoProvisioner struct {
	user   models.User
	err    error
	called bool
	email  string
}

func (stub *stubOIDCAutoProvisioner) AutoProvisionOwnerAccount(ctx context.Context, email string, _ time.Time) (models.User, error) {
	stub.called = true
	stub.email = email
	if stub.err != nil {
		return models.User{}, stub.err
	}
	return stub.user, nil
}

func (stub *stubOIDCUserStore) FindByID(_ context.Context, userID uint) (models.User, error) {
	stub.lastLookupID = userID
	if stub.byIDErr != nil {
		return models.User{}, stub.byIDErr
	}
	return stub.byID, nil
}

func (stub *stubOIDCUserStore) FindAllByNormalizedEmail(ctx context.Context, email string) ([]models.User, error) {
	stub.lastLookupEmail = email
	switch {
	case stub.byEmailErr != nil:
		return nil, stub.byEmailErr
	case stub.byEmailAll != nil:
		return stub.byEmailAll, nil
	case !stub.byEmailFound:
		return nil, nil
	}
	return []models.User{stub.byEmail}, nil
}

func TestOIDCLoginServiceResponseMode(t *testing.T) {
	var nilService *OIDCLoginService
	if got := nilService.ResponseMode(); got != security.OIDCResponseModeFormPost {
		t.Fatalf("nil service must default to form_post, got %q", got)
	}

	query := NewOIDCLoginService(&stubOIDCProviderClient{config: security.OIDCConfig{ResponseMode: security.OIDCResponseModeQuery}}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)
	if got := query.ResponseMode(); got != security.OIDCResponseModeQuery {
		t.Fatalf("expected query response mode from config, got %q", got)
	}

	formPost := NewOIDCLoginService(&stubOIDCProviderClient{config: security.OIDCConfig{ResponseMode: security.OIDCResponseModeFormPost}}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)
	if got := formPost.ResponseMode(); got != security.OIDCResponseModeFormPost {
		t.Fatalf("expected form_post response mode from config, got %q", got)
	}
}

func TestOIDCLoginServiceStartAuthRequiresEnabledProvider(t *testing.T) {
	t.Parallel()

	service := NewOIDCLoginService(&stubOIDCProviderClient{}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)

	if _, err := service.StartAuth(context.Background(), "state", "nonce", "verifier"); !errors.Is(err, ErrOIDCDisabled) {
		t.Fatalf("expected ErrOIDCDisabled, got %v", err)
	}
}

func TestOIDCLoginServiceAuthenticateUsesExistingIdentityLink(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.March, 28, 11, 30, 0, 0, time.UTC)
	identities := &stubOIDCIdentityStore{
		found: true,
		identity: models.OIDCIdentity{
			ID:      44,
			UserID:  7,
			Issuer:  "https://id.example.com",
			Subject: "owner-subject",
		},
	}
	users := &stubOIDCUserStore{
		byID: models.User{
			ID:                  7,
			Role:                models.RoleOwner,
			OnboardingCompleted: true,
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "owner-subject",
				Email:         "owner@example.com",
				EmailVerified: true,
			},
		},
	}, identities, users, nil)

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", now)
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if result.NewlyLinked {
		t.Fatal("did not expect existing identity to be linked again")
	}
	if result.User.ID != 7 {
		t.Fatalf("expected linked user id 7, got %d", result.User.ID)
	}
	// The stubs answer any argument with the same record, so the returned user
	// alone proves nothing about scoping. Pin the lookup keys themselves: the
	// identity must be resolved by the asserted (issuer, subject) pair, and the
	// account by that identity's owner id — not by a constant.
	if identities.lastIssuer != "https://id.example.com" {
		t.Fatalf("expected identity lookup by issuer %q, got %q", "https://id.example.com", identities.lastIssuer)
	}
	if identities.lastSubject != "owner-subject" {
		t.Fatalf("expected identity lookup by subject %q, got %q", "owner-subject", identities.lastSubject)
	}
	if users.lastLookupID != 7 {
		t.Fatalf("expected the account to be resolved by the linked identity's owner id 7, got %d", users.lastLookupID)
	}
	if identities.touchedID != 44 {
		t.Fatalf("expected last-used touch for identity 44, got %d", identities.touchedID)
	}
	if !identities.touchedAt.Equal(now) {
		t.Fatalf("expected last-used timestamp %s, got %s", now, identities.touchedAt)
	}
	if identities.createCallSeen {
		t.Fatal("did not expect Create() for an existing identity link")
	}
}

// TestOIDCLoginServiceAuthenticateRequiresConfirmationOnFirstLinkToExistingEmail
// pins the defence against malicious / sloppy upstream IdP account takeover:
// when an OIDC callback resolves to a pre-existing local user by email but no
// (issuer, subject) link exists yet, Authenticate must REFUSE to auto-link.
// It returns ErrOIDCLinkRequiresConfirmation with the pending claims so the
// handler can demand explicit password confirmation before
// ConfirmAndLinkIdentity creates the link.
func TestOIDCLoginServiceAuthenticateRequiresConfirmationOnFirstLinkToExistingEmail(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.March, 28, 12, 0, 0, 0, time.UTC)
	identities := &stubOIDCIdentityStore{}
	users := &stubOIDCUserStore{
		byEmailFound: true,
		byEmail: models.User{
			ID:                  9,
			Email:               "owner@example.com",
			Role:                models.RoleOwner,
			OnboardingCompleted: true,
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "first-login-sub",
				Email:         " Owner@Example.com ",
				EmailVerified: true,
			},
		},
	}, identities, users, nil)

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", now)
	if !errors.Is(err, ErrOIDCLinkRequiresConfirmation) {
		t.Fatalf("Authenticate() expected ErrOIDCLinkRequiresConfirmation, got err=%v result=%+v", err, result)
	}
	if result.NewlyLinked {
		t.Fatal("did not expect NewlyLinked when link confirmation is required")
	}
	if result.User.ID != 9 {
		t.Fatalf("expected pending-link target user id 9, got %d", result.User.ID)
	}
	if users.lastLookupEmail != "owner@example.com" {
		t.Fatalf("expected normalized email lookup, got %q", users.lastLookupEmail)
	}
	if result.PendingLinkClaims == nil {
		t.Fatal("expected PendingLinkClaims to carry the pending issuer/subject")
	}
	if result.PendingLinkClaims.Issuer != "https://id.example.com" || result.PendingLinkClaims.Subject != "first-login-sub" {
		t.Fatalf("unexpected pending claims: %+v", result.PendingLinkClaims)
	}
	if identities.createCallSeen {
		t.Fatal("did not expect Create() — auto-link to a pre-existing email is exactly the vulnerability this guard prevents")
	}
}

// TestOIDCLoginServiceConfirmAndLinkIdentityPersistsLink covers the path the
// handler uses after the password-confirmation step succeeds.
func TestOIDCLoginServiceConfirmAndLinkIdentityPersistsLink(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.March, 28, 12, 0, 0, 0, time.UTC)
	identities := &stubOIDCIdentityStore{}
	service := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true}, identities, &stubOIDCUserStore{}, nil)

	claims := security.OIDCClaims{
		Issuer:  "https://id.example.com",
		Subject: "first-login-sub",
		Email:   "owner@example.com",
	}
	if _, err := service.ConfirmAndLinkIdentity(context.Background(), 9, 1, claims, now); err != nil {
		t.Fatalf("ConfirmAndLinkIdentity() unexpected error: %v", err)
	}
	if !identities.createCallSeen {
		t.Fatal("expected Create() after confirmation")
	}
	if identities.created.UserID != 9 || identities.created.Issuer != claims.Issuer || identities.created.Subject != claims.Subject {
		t.Fatalf("unexpected persisted identity: %+v", identities.created)
	}
	if identities.created.LastUsedAt == nil || !identities.created.LastUsedAt.Equal(now) {
		t.Fatalf("expected LastUsedAt=%s, got %+v", now, identities.created.LastUsedAt)
	}
}

// The link revokes only from the version the caller verified and reports the
// version it left: the next one after a write, the verified one when the pair
// was already linked and nothing was written. A store that found the version
// moved surfaces as ErrAuthSessionVersionChanged, never as a plain link
// failure the Settings mapper would word as "claimed by another account".
func TestOIDCLoginServiceConfirmAndLinkIdentityCarriesTheVerifiedSessionVersion(t *testing.T) {
	t.Parallel()

	claims := security.OIDCClaims{Issuer: "https://id.example.com", Subject: "versioned-sub"}
	link := func(identities *stubOIDCIdentityStore, expected int) (int, error) {
		service := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true}, identities, &stubOIDCUserStore{}, nil)
		return service.ConfirmAndLinkIdentity(context.Background(), 9, expected, claims, time.Now())
	}

	written := &stubOIDCIdentityStore{}
	if version, err := link(written, 4); err != nil || version != 5 || written.revokedFromVersion != 4 {
		t.Fatalf("expected a write from version 4 leaving 5, got version=%d from=%d err=%v", version, written.revokedFromVersion, err)
	}
	legacy := &stubOIDCIdentityStore{}
	if version, err := link(legacy, 0); err != nil || version != 2 || legacy.revokedFromVersion != 1 {
		t.Fatalf("expected a legacy zero to revoke from 1 leaving 2, got version=%d from=%d err=%v", version, legacy.revokedFromVersion, err)
	}
	existing := &stubOIDCIdentityStore{found: true, identity: models.OIDCIdentity{ID: 3, UserID: 9, Issuer: claims.Issuer, Subject: claims.Subject}}
	if version, err := link(existing, 4); err != nil || version != 4 || existing.revokedOnCreate || existing.requiredVersion != 4 {
		t.Fatalf("expected an existing link to check version 4, write nothing and report it, got version=%d checked=%d revoked=%v err=%v", version, existing.requiredVersion, existing.revokedOnCreate, err)
	}
	// The no-op answer re-issues a session too, so an ended device is refused.
	ended := &stubOIDCIdentityStore{found: true, identity: existing.identity, revokeErr: models.ErrAuthSessionVersionChanged}
	if version, err := link(ended, 4); !errors.Is(err, ErrAuthSessionVersionChanged) || errors.Is(err, ErrOIDCLinkFailed) || version != 0 || ended.touchedID != 0 {
		t.Fatalf("expected an existing link to refuse an ended device, got version=%d touched=%d err=%v", version, ended.touchedID, err)
	}
	faulted := &stubOIDCIdentityStore{found: true, identity: existing.identity, revokeErr: errors.New("disk full")}
	if version, err := link(faulted, 4); !errors.Is(err, ErrOIDCLinkFailed) || version != 0 {
		t.Fatalf("expected a failed session check to read as ErrOIDCLinkFailed, got version=%d err=%v", version, err)
	}
	moved := &stubOIDCIdentityStore{revokeErr: models.ErrAuthSessionVersionChanged}
	if version, err := link(moved, 4); !errors.Is(err, ErrAuthSessionVersionChanged) || errors.Is(err, ErrOIDCLinkFailed) || version != 0 {
		t.Fatalf("expected ErrAuthSessionVersionChanged and no version, got version=%d err=%v", version, err)
	}
	failed := &stubOIDCIdentityStore{revokeErr: errors.New("disk full")}
	if _, err := link(failed, 4); !errors.Is(err, ErrOIDCLinkFailed) {
		t.Fatalf("expected any other store error to read as ErrOIDCLinkFailed, got %v", err)
	}
}

// TestOIDCLoginServiceConfirmAndLinkIdentityRefusesCrossUserClaim ensures the
// confirmation step fails closed if a race or DB inconsistency means the
// (issuer, subject) was already claimed by a different user between callback
// and confirmation submission.
func TestOIDCLoginServiceConfirmAndLinkIdentityRefusesCrossUserClaim(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.March, 28, 12, 0, 0, 0, time.UTC)
	identities := &stubOIDCIdentityStore{
		found: true,
		identity: models.OIDCIdentity{
			ID:      11,
			UserID:  44, // already linked to a DIFFERENT user
			Issuer:  "https://id.example.com",
			Subject: "first-login-sub",
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true}, identities, &stubOIDCUserStore{byID: models.User{ID: 44, Role: models.RoleOwner}}, nil)

	claims := security.OIDCClaims{Issuer: "https://id.example.com", Subject: "first-login-sub"}
	if _, err := service.ConfirmAndLinkIdentity(context.Background(), 9, 1, claims, now); !errors.Is(err, ErrOIDCLinkFailed) {
		t.Fatalf("expected ErrOIDCLinkFailed for cross-user claim, got %v", err)
	}
	if identities.createCallSeen {
		t.Fatal("did not expect Create() when (issuer, subject) is already linked to another user")
	}
}

func TestOIDCLoginServiceAuthenticateRejectsUnverifiedEmail(t *testing.T) {
	t.Parallel()

	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "no-verified-email",
				Email:         "owner@example.com",
				EmailVerified: false,
			},
		},
	}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)

	if _, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{}); !errors.Is(err, ErrOIDCAccountUnavailable) {
		t.Fatalf("expected ErrOIDCAccountUnavailable, got %v", err)
	}
}

// TestOIDCLoginServiceAuthenticateMapsLinkPersistenceFailure exercises the
// link-failure mapping on the auto-provision path (the only Authenticate path
// that still calls linkIdentity inline — the existing-email path now requires
// confirmation and links through ConfirmAndLinkIdentity instead, covered
// separately).
// TestOIDCLoginServiceAuthenticateSetsRequiresTOTPForLinkedTOTPAccount pins
// session issuance parity (docs/security/oidc-and-sessions.md) at the service
// layer: an OIDC callback resolving to an already-linked identity whose
// account has TOTP enabled must come back with RequiresTOTP set, the same
// signal LoginResult.RequiresTOTP carries for the local login path
// (login_service.go). The handler gates on this field rather than on the raw
// User.TOTPEnabled value; this test is what proves the service actually
// derives it.
func TestOIDCLoginServiceAuthenticateSetsRequiresTOTPForLinkedTOTPAccount(t *testing.T) {
	t.Parallel()

	identities := &stubOIDCIdentityStore{
		found: true,
		identity: models.OIDCIdentity{
			ID:      9,
			UserID:  7,
			Issuer:  "https://id.example.com",
			Subject: "owner-subject",
		},
	}
	users := &stubOIDCUserStore{
		byID: models.User{
			ID:          7,
			Role:        models.RoleOwner,
			TOTPEnabled: true,
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "owner-subject",
				Email:         "owner@example.com",
				EmailVerified: true,
			},
		},
	}, identities, users, nil)

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.RequiresTOTP {
		t.Fatal("expected RequiresTOTP for a linked identity whose account has TOTP enabled")
	}
}

// TestOIDCLoginServiceAuthenticateMustChangePasswordStillRequiresTOTP pins the
// order the OIDC arm takes for an account carrying BOTH MustChangePassword and
// TOTPEnabled: the second factor first, then the forced reset, as on the local
// arm (TestLoginServiceForcedResetOfATOTPAccountRaisesTheChallenge): a reset
// token minted off the provider exchange alone would be a one-factor path to a
// new password and a session.
func TestOIDCLoginServiceAuthenticateMustChangePasswordStillRequiresTOTP(t *testing.T) {
	t.Parallel()

	identities := &stubOIDCIdentityStore{
		found: true,
		identity: models.OIDCIdentity{
			ID:      9,
			UserID:  7,
			Issuer:  "https://id.example.com",
			Subject: "owner-subject",
		},
	}
	users := &stubOIDCUserStore{
		byID: models.User{
			ID:                 7,
			Role:               models.RoleOwner,
			TOTPEnabled:        true,
			MustChangePassword: true,
			LocalAuthEnabled:   true,
			PasswordHash:       forcedResetTestHash,
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "owner-subject",
				Email:         "owner@example.com",
				EmailVerified: true,
			},
		},
	}, identities, users, nil)

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.RequiresTOTP {
		t.Fatal("expected RequiresTOTP: an OIDC exchange alone must not reach the forced reset of a TOTP account")
	}
	if !result.User.MustChangePassword {
		t.Fatal("expected the returned user to still carry MustChangePassword for the handler's own reset routing")
	}
	if !result.RequiresPasswordReset {
		t.Fatal("expected RequiresPasswordReset for a MustChangePassword account, mirroring LoginService.Authenticate")
	}
}

// TestOIDCLoginServiceAuthenticateRefusesUnverifiableTOTP pins WEB-621 on the
// OIDC path, mirroring TestLoginServiceRefusesUnverifiableTOTPWithoutMustChangePassword:
// an account enrolled in TOTP whose secret does not decrypt and that carries
// no MustChangePassword flag is refused. OIDC alone is one factor, so neither
// a session nor a forced reset may follow from it; SignInStop names the same
// stop so the link refusal cannot drift from sign-in.
func TestOIDCLoginServiceAuthenticateRefusesUnverifiableTOTP(t *testing.T) {
	t.Parallel()

	identities := &stubOIDCIdentityStore{
		found: true,
		identity: models.OIDCIdentity{
			ID:      9,
			UserID:  8,
			Issuer:  "https://id.example.com",
			Subject: "owner-subject-unverifiable",
		},
	}
	users := &stubOIDCUserStore{
		byID: models.User{
			ID:          8,
			Role:        models.RoleOwner,
			TOTPEnabled: true,
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "owner-subject-unverifiable",
				Email:         "owner-unverifiable@example.com",
				EmailVerified: true,
			},
		},
	}, identities, users, nil)
	service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{8: true}})

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
	if !errors.Is(err, ErrAuthSecondFactorUnavailable) {
		t.Fatalf("Authenticate() error = %v, want ErrAuthSecondFactorUnavailable", err)
	}
	if result.RequiresPasswordReset || result.RequiresTOTP || result.User.ID != 0 {
		t.Fatalf("expected an empty result on refusal, got %+v", result)
	}
	if stop := service.SignInStop(users.byID); !errors.Is(stop, ErrAuthSecondFactorUnavailable) {
		t.Fatalf("SignInStop() = %v, want ErrAuthSecondFactorUnavailable", stop)
	}
}

// TestOIDCLoginServiceAuthenticateRequiresTOTPWhenVerifiable is the companion
// case: with a TOTPFactorVerifier wired, a normal enrolled-and-verifiable
// account must still be routed to the TOTP challenge.
func TestOIDCLoginServiceAuthenticateRequiresTOTPWhenVerifiable(t *testing.T) {
	t.Parallel()

	identities := &stubOIDCIdentityStore{
		found: true,
		identity: models.OIDCIdentity{
			ID:      10,
			UserID:  11,
			Issuer:  "https://id.example.com",
			Subject: "owner-subject-verifiable",
		},
	}
	users := &stubOIDCUserStore{
		byID: models.User{
			ID:          11,
			Role:        models.RoleOwner,
			TOTPEnabled: true,
		},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "owner-subject-verifiable",
				Email:         "owner-verifiable@example.com",
				EmailVerified: true,
			},
		},
	}, identities, users, nil)
	service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{}})

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.RequiresTOTP {
		t.Fatal("expected a verifiable TOTP account to still require the TOTP challenge")
	}
	if result.RequiresPasswordReset {
		t.Fatal("did not expect the forced-reset branch for a verifiable account")
	}
}

func TestOIDCLoginServiceAuthenticateMapsLinkPersistenceFailure(t *testing.T) {
	t.Parallel()

	provisioner := &stubOIDCAutoProvisioner{
		user: models.User{ID: 5, Email: "owner@example.com", Role: models.RoleOwner},
	}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		config: security.OIDCConfig{
			Enabled:                     true,
			AutoProvision:               true,
			AutoProvisionAllowedDomains: []string{"example.com"},
		},
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "duplicate-link",
				Email:         "owner@example.com",
				EmailVerified: true,
			},
		},
	}, &stubOIDCIdentityStore{
		createErr: errors.New("duplicate key"),
	}, &stubOIDCUserStore{}, provisioner)

	if _, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{}); !errors.Is(err, ErrOIDCLinkFailed) {
		t.Fatalf("expected ErrOIDCLinkFailed, got %v", err)
	}
}

func TestOIDCLoginServiceAuthenticateAutoProvisionsWhenEnabled(t *testing.T) {
	t.Parallel()

	provisioner := &stubOIDCAutoProvisioner{
		user: models.User{
			ID:                  17,
			Email:               "owner@example.com",
			Role:                models.RoleOwner,
			LocalAuthEnabled:    false,
			OnboardingCompleted: false,
		},
	}
	identities := &stubOIDCIdentityStore{}
	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		config: security.OIDCConfig{
			Enabled:                     true,
			AutoProvision:               true,
			AutoProvisionAllowedDomains: []string{"example.com"},
		},
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "autoprovision-sub",
				Email:         "owner@example.com",
				EmailVerified: true,
			},
		},
	}, identities, &stubOIDCUserStore{}, provisioner)

	result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
	if err != nil {
		t.Fatalf("Authenticate() unexpected error: %v", err)
	}
	if !result.AutoProvisioned {
		t.Fatal("expected auto-provisioned result")
	}
	if !provisioner.called || provisioner.email != "owner@example.com" {
		t.Fatalf("expected auto-provisioner call for normalized email, got called=%v email=%q", provisioner.called, provisioner.email)
	}
	if !identities.createCallSeen || identities.created.UserID != 17 {
		t.Fatalf("expected persisted identity link for auto-provisioned user, got %+v", identities.created)
	}
}

func TestOIDCLoginServiceRejectsAutoProvisionOutsideAllowedDomains(t *testing.T) {
	t.Parallel()

	service := NewOIDCLoginService(&stubOIDCProviderClient{
		enabled: true,
		config: security.OIDCConfig{
			Enabled:                     true,
			AutoProvision:               true,
			AutoProvisionAllowedDomains: []string{"example.com"},
		},
		exchange: security.OIDCExchangeResult{
			Claims: security.OIDCClaims{
				Issuer:        "https://id.example.com",
				Subject:       "autoprovision-sub",
				Email:         "owner@blocked.example.org",
				EmailVerified: true,
			},
		},
	}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, &stubOIDCAutoProvisioner{})

	if _, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{}); !errors.Is(err, ErrOIDCAccountUnavailable) {
		t.Fatalf("expected ErrOIDCAccountUnavailable, got %v", err)
	}
}

// TestOIDCSignInStopRefusesAForcedResetNoCodeCouldPass pins the stop raised
// before the forced-reset challenge: with the authenticator secret
// unverifiable, only the recovery code can pass it, so with no stored code, or
// on an oidc_only instance where nothing redeems one, the challenge would be a
// dead end and the callback refuses instead.
func TestOIDCSignInStopRefusesAForcedResetNoCodeCouldPass(t *testing.T) {
	t.Parallel()

	const hash = "$2a$10$0123456789abcdef01234uVwxyzABCD0123456789abcdef01234"
	base := models.User{
		ID:                 21,
		Role:               models.RoleOwner,
		PasswordHash:       hash,
		LocalAuthEnabled:   true,
		TOTPEnabled:        true,
		MustChangePassword: true,
	}
	enabledConfig := func(mode security.OIDCLoginMode) security.OIDCConfig {
		return security.OIDCConfig{Enabled: true, LoginMode: mode}
	}
	cases := []struct {
		name         string
		mode         security.OIDCLoginMode
		unverifiable bool
		recoveryHash string
		want         error
	}{
		{name: "verifiable secret", mode: security.OIDCLoginModeHybrid, recoveryHash: "", want: nil},
		{name: "unverifiable with a recovery code", mode: security.OIDCLoginModeHybrid, unverifiable: true, recoveryHash: hash, want: nil},
		{name: "unverifiable without a recovery code", mode: security.OIDCLoginModeHybrid, unverifiable: true, want: ErrAuthSecondFactorUnavailable},
		{name: "unverifiable on oidc_only", mode: security.OIDCLoginModeOIDCOnly, unverifiable: true, recoveryHash: hash, want: ErrAuthSecondFactorUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			service := NewOIDCLoginService(&stubOIDCProviderClient{enabled: true, config: enabledConfig(tc.mode)}, &stubOIDCIdentityStore{}, &stubOIDCUserStore{}, nil)
			service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{21: tc.unverifiable}})
			user := base
			user.RecoveryCodeHash = tc.recoveryHash
			if got := service.SignInStop(user); !errors.Is(got, tc.want) || (tc.want == nil && got != nil) {
				t.Fatalf("SignInStop() = %v, want %v", got, tc.want)
			}
			user.MustChangePassword = false
			user.TOTPEnabled = tc.unverifiable
			if got := service.SignInStop(user); tc.unverifiable && !errors.Is(got, ErrAuthSecondFactorUnavailable) {
				t.Fatalf("without the reset flag SignInStop() = %v, want the WEB-621 refusal", got)
			}
		})
	}
}
