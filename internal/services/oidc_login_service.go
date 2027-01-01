package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

var (
	ErrOIDCDisabled              = errors.New("oidc disabled")
	ErrOIDCUnavailable           = errors.New("oidc unavailable")
	ErrOIDCCallbackInvalid       = errors.New("oidc callback invalid")
	ErrOIDCAuthenticationFailed  = errors.New("oidc authentication failed")
	ErrOIDCAccountUnavailable    = errors.New("oidc account unavailable")
	ErrOIDCIdentityResolveFailed = errors.New("oidc identity resolve failed")
	ErrOIDCLinkFailed            = errors.New("oidc identity link failed")
	ErrOIDCProvisionFailed       = errors.New("oidc account provision failed")
	// ErrOIDCReauthStale indicates the provider returned a successful exchange
	// whose auth_time is older than the requested max age — the user did not
	// provably re-authenticate; the provider may have answered from a cached
	// SSO session despite prompt=login + max_age=0. Signing in again can clear
	// it, so the owner-facing copy asks for exactly that.
	ErrOIDCReauthStale = errors.New("oidc reauth stale")
	// ErrOIDCReauthAuthTimeMissing indicates the exchange carried NO auth_time
	// at all: the provider never said when the sign-in happened. OpenID
	// Connect Core requires the claim whenever max_age is sent, and every
	// step-up sends max_age=0, so this is a non-conforming provider rather
	// than a slow owner — no retry can succeed until the provider is fixed,
	// and an operator reading the audit stream must be able to tell the two
	// apart.
	//
	// It WRAPS ErrOIDCReauthStale on purpose. The two verdicts are distinct,
	// but "the freshness proof did not hold" is true of both, so a consumer
	// that knows only the coarse sentinel keeps refusing instead of falling
	// through to its default arm. A consumer that must distinguish them
	// matches this one FIRST; the switch order is not a convention here but a
	// pinned invariant — api.TestEveryReauthStaleMatchIsPrecededByTheMissingAuthTimeMatch.
	ErrOIDCReauthAuthTimeMissing = fmt.Errorf("oidc reauth auth_time missing: %w", ErrOIDCReauthStale)
	// ErrOIDCReauthIdentityMismatch indicates the (issuer, subject) returned by
	// the reauth callback is not linked to the user that started the step-up
	// flow. Treated as a hard failure to prevent cross-account substitution.
	ErrOIDCReauthIdentityMismatch = errors.New("oidc reauth identity mismatch")
	// ErrOIDCLinkRequiresConfirmation indicates the OIDC exchange resolved to a
	// pre-existing local user by email, but the (issuer, subject) pair is not
	// yet linked to that user. Auto-linking would let a malicious or sloppy
	// upstream IdP take over the account by asserting a verified email it does
	// not actually control. The handler must capture the pending claims and
	// require an explicit confirmation step (current local password) before
	// the link is written. OIDCLoginResult.PendingLinkClaims carries the
	// claims to persist; OIDCLoginResult.User carries the target user. Both are
	// empty when the address is one two accounts share (findUserByEmail): there
	// is no single target, so a caller must check PendingLinkClaims for nil.
	ErrOIDCLinkRequiresConfirmation = errors.New("oidc identity link requires confirmation")
	// ErrOIDCIdentityNotFound indicates an unlink named no identity bound to the
	// requesting account — missing, zero, or another owner's id alike.
	ErrOIDCIdentityNotFound = errors.New("oidc identity not found")
	// ErrOIDCUnlinkLastSignIn indicates removing the identity would leave the
	// account with no way to sign in: no other linked identity, and no local
	// password sign-in available (none set, or OIDC_LOGIN_MODE=oidc_only). It is
	// the shared value from internal/models: the identity repository raises the
	// same error from inside the delete transaction, where the check that holds
	// under concurrency runs.
	ErrOIDCUnlinkLastSignIn = models.ErrOIDCUnlinkLastSignIn
	// ErrAuthSessionVersionChanged indicates the account's sessions were
	// revoked by another write after the caller verified its factors, so the
	// link was not written: the caller refuses rather than mint a session.
	ErrAuthSessionVersionChanged = models.ErrAuthSessionVersionChanged
)

type OIDCProviderClient interface {
	Enabled() bool
	LocalPublicAuthEnabled() bool
	Config() security.OIDCConfig
	AuthCodeURL(ctx context.Context, state string, nonce string, codeVerifier string, extra map[string]string) (string, error)
	ExchangeCode(ctx context.Context, code string, codeVerifier string, expectedNonce string) (security.OIDCExchangeResult, error)
	// UserInfoClaims returns exchange.Claims with Email and EmailVerified read
	// from the provider's UserInfo endpoint, or security.ErrOIDCUserInfoUnavailable
	// when the provider has no endpoint it may be asked at.
	UserInfoClaims(ctx context.Context, exchange security.OIDCExchangeResult) (security.OIDCClaims, error)
}

type OIDCIdentityStore interface {
	FindByIssuerSubject(ctx context.Context, issuer string, subject string) (models.OIDCIdentity, bool, error)
	// CreateAndRevokeSessions binds an identity to an EXISTING account and
	// bumps its AuthSessionVersion in the same atomic write — only from
	// expectedSessionVersion; any other stored version rolls the link back with
	// ErrAuthSessionVersionChanged.
	CreateAndRevokeSessions(ctx context.Context, identity *models.OIDCIdentity, expectedSessionVersion int) error
	// RequireOwnerSession refuses with ErrAuthSessionVersionChanged unless the
	// account is still at sessionVersion and the requesting device is live.
	RequireOwnerSession(ctx context.Context, userID uint, sessionVersion int) error
	ListByUser(ctx context.Context, userID uint) ([]models.OIDCIdentity, error)
	// DeleteForUserAndRevokeSessions removes one owner-scoped identity and bumps
	// the owner's AuthSessionVersion in the same atomic write; false means no
	// row with that id belongs to userID. Inside that write it refuses, with
	// ErrOIDCUnlinkLastSignIn, a delete that leaves no identity and no usable
	// local password (localSignInOpen: the instance accepts password sign-in).
	DeleteForUserAndRevokeSessions(ctx context.Context, userID uint, identityID uint, expectedSessionVersion int, localSignInOpen bool) (bool, error)
	TouchLastUsed(ctx context.Context, identityID uint, userID uint, usedAt time.Time) error
}

// LinkedOIDCIdentity is the owner-facing view of one bound identity: enough to
// tell two links apart and pick one to remove, nothing the provider did not
// already show the owner.
type LinkedOIDCIdentity struct {
	ID       uint
	Issuer   string
	LinkedAt time.Time
}

type OIDCUserStore interface {
	FindByID(ctx context.Context, userID uint) (models.User, error)
	// FindAllByNormalizedEmail is read only through resolveUniqueUserByEmail.
	FindAllByNormalizedEmail(ctx context.Context, email string) ([]models.User, error)
}

type OIDCAutoProvisioner interface {
	// AutoProvisionOwnerAccount creates the account together with identity, the
	// sign-in it was created for: both are stored, or neither. The identity is
	// bound to the created account, whatever owner it names.
	AutoProvisionOwnerAccount(ctx context.Context, email string, identity models.OIDCIdentity, createdAt time.Time) (models.User, error)
}

type OIDCLogoutState struct {
	UserID                uint
	EndSessionEndpoint    string
	IDTokenHint           string
	PostLogoutRedirectURL string
}

type OIDCLoginResult struct {
	User            models.User
	NewlyLinked     bool
	AutoProvisioned bool
	Logout          *OIDCLogoutState
	// RequiresTOTP is set whenever the resolved account has TOTP enabled,
	// RequiresPasswordReset or not: as on the local login path, a forced
	// reset does not outrank TOTP. The handler sets the pending-TOTP
	// cookie (a forced-reset grant when both are set) and redirects to
	// /auth/2fa before ever minting a session or a reset token.
	RequiresTOTP bool
	// RequiresPasswordReset mirrors LoginResult.RequiresPasswordReset
	// (login_service.go): set while a forced reset is pending
	// (forcedResetPending); RequiresTOTP may be set alongside it.
	RequiresPasswordReset bool
	// ResetCause mirrors LoginResult.ResetCause, "" when RequiresPasswordReset
	// is unset.
	ResetCause string
	// PendingLinkClaims is non-nil only when Authenticate returned
	// ErrOIDCLinkRequiresConfirmation. The callback fails closed inline on
	// this signal (WEB-77): it mints no cookie and issues no session. The
	// only two ways to complete the link are the authenticated Settings
	// step-up and the operator CLI.
	PendingLinkClaims *security.OIDCClaims
	// RefusedAccountEmail is the login email of the account a refused sign-in
	// resolved to, "" where it resolved to none or to an address two accounts
	// share. It feeds the audit line's account reference and grants nothing.
	RefusedAccountEmail string
}

type OIDCLoginService struct {
	client      OIDCProviderClient
	identities  OIDCIdentityStore
	users       OIDCUserStore
	provisioner OIDCAutoProvisioner
	config      security.OIDCConfig
	// totp is consulted instead of the raw TOTPEnabled column so an
	// enrolled-but-unverifiable secret is never treated as "no second
	// factor" or "second factor, forever." Nil unless SetTOTPVerifier is
	// called, which is exactly today's TOTPEnabled-only behaviour for tests
	// that never wire it. Production always wires a real *TOTPService via
	// SetTOTPVerifier in bootstrap.
	totp TOTPFactorVerifier
}

func NewOIDCLoginService(client OIDCProviderClient, identities OIDCIdentityStore, users OIDCUserStore, provisioner OIDCAutoProvisioner) *OIDCLoginService {
	config := security.OIDCConfig{}
	if client != nil {
		config = client.Config()
	}
	return &OIDCLoginService{
		client:      client,
		identities:  identities,
		users:       users,
		provisioner: provisioner,
		config:      config,
	}
}

// SetTOTPVerifier wires the derived TOTP-verifiability check Authenticate
// uses to decide between raising a 2FA challenge and refusing a second
// factor it cannot check. Called once from bootstrap with the same
// *TOTPService the local login path and the 2FA handlers use.
func (service *OIDCLoginService) SetTOTPVerifier(verifier TOTPFactorVerifier) {
	service.totp = verifier
}

func (service *OIDCLoginService) Enabled() bool {
	return service != nil && service.client != nil && service.client.Enabled()
}

func (service *OIDCLoginService) LocalPublicAuthEnabled() bool {
	if service == nil {
		return true
	}
	return service.config.LocalPublicAuthEnabled()
}

// ResponseMode reports the configured OIDC response mode (form_post or query).
// The transport layer uses it to decide whether the callback is also served
// over GET and which request source (body vs query) the callback parameters
// are read from. The config is sanitized at construction, so this is always a
// concrete mode; a nil service (OIDC disabled) reports the form_post default.
func (service *OIDCLoginService) ResponseMode() security.OIDCResponseMode {
	if service == nil {
		return security.OIDCResponseModeFormPost
	}
	return service.config.ResponseMode
}

// IssuerURL reports the configured issuer, the origin every provider endpoint
// is pinned to. The transport layer re-applies that pin to provider-logout
// state it reads back from storage. A nil service (OIDC disabled) reports no
// issuer, which pins nothing and so admits no stored endpoint.
func (service *OIDCLoginService) IssuerURL() string {
	if service == nil {
		return ""
	}
	return service.config.IssuerURL
}

// PostLogoutRedirectURL reports the post-logout return address the current
// configuration resolves to. The transport layer composes the provider
// end-session redirect from this value, never from the copy stored with the
// logout state, so a row written under an earlier configuration cannot name
// where the provider sends the browser afterwards. A nil service (OIDC
// disabled) reports none, which composes no provider redirect.
func (service *OIDCLoginService) PostLogoutRedirectURL() string {
	if service == nil {
		return ""
	}
	postLogoutRedirectURL := strings.TrimSpace(service.config.ResolvedPostLogoutRedirectURL())
	// First-party only, re-checked where the value is handed out rather than
	// trusted from boot validation alone: the provider sends the browser to
	// this address after sign-out, so it must be on this instance's own origin —
	// the origin of the configured OIDC callback. Anything else composes no
	// provider redirect and the sign-out completes locally.
	if !security.SameOriginURLString(service.config.RedirectURL, postLogoutRedirectURL) {
		return ""
	}
	return postLogoutRedirectURL
}

// ProviderLogoutEnabled reports whether the configuration in force NOW routes
// a sign-out through the provider's end-session endpoint. It is the single
// predicate both sides of the provider-logout bridge ask: buildLogoutState
// consults it before writing a row, and the transport layer consults it again
// at logout time before composing any end-session redirect from one. A stored
// row lives for days and is only a carrier of the per-session material the
// provider needs — never evidence of the mode that produced it — so an
// instance switched to OIDC_LOGOUT_MODE=local, or with OIDC turned off
// entirely, signs out locally from the first request after the switch. A nil
// or disabled service reports false, which composes no provider redirect.
func (service *OIDCLoginService) ProviderLogoutEnabled() bool {
	return service.Enabled() && service.config.ProviderLogoutEnabled()
}

func (service *OIDCLoginService) StartAuth(ctx context.Context, state string, nonce string, codeVerifier string) (string, error) {
	return service.startAuthWithExtra(ctx, state, nonce, codeVerifier, nil)
}

// StartReauth forces the provider to perform a fresh interactive login by
// adding prompt=login and max_age=0 to the authorize URL. Used for step-up
// flows like enabling a local password from an OIDC-only account where we
// must verify that the holder of the current session also controls the
// upstream identity right now (not via a stale cached SSO session).
func (service *OIDCLoginService) StartReauth(ctx context.Context, state string, nonce string, codeVerifier string) (string, error) {
	return service.startAuthWithExtra(ctx, state, nonce, codeVerifier, map[string]string{
		"prompt":  "login",
		"max_age": "0",
	})
}

func (service *OIDCLoginService) startAuthWithExtra(ctx context.Context, state string, nonce string, codeVerifier string, extra map[string]string) (string, error) {
	if !service.Enabled() {
		return "", ErrOIDCDisabled
	}
	if strings.TrimSpace(state) == "" || strings.TrimSpace(nonce) == "" || strings.TrimSpace(codeVerifier) == "" {
		return "", ErrOIDCCallbackInvalid
	}
	url, err := service.client.AuthCodeURL(ctx, state, nonce, codeVerifier, extra)
	if err != nil {
		return "", ErrOIDCUnavailable
	}
	return url, nil
}

// ValidateReauthExchange runs an OIDC code exchange in the context of a
// step-up re-auth (e.g. promoting an OIDC-only account to local auth). It
// enforces three properties that plain Authenticate does NOT:
//
//   - the (issuer, subject) returned by the provider must already be linked to
//     expectedUserID. This stops an attacker who hijacked an OIDC-only session
//     from completing the step-up by signing in with their OWN provider account.
//   - the provider must actually have performed a fresh interactive
//     authentication, proven by auth_time alone (REQUIRED by the spec
//     whenever max_age was sent). A token without auth_time is refused; iat
//     is never accepted in its place.
//   - auth_time must lie within maxAuthAge of now. A small
//     forward-tolerance handles modest clock skew.
//
// Deviations are reported as ErrOIDCReauthIdentityMismatch, or as one of the
// two freshness verdicts reauthFreshnessVerdict draws: ErrOIDCReauthStale for a
// sign-in that is too old, ErrOIDCReauthAuthTimeMissing for a provider that
// never dated it at all. The handler keeps them apart in the audit stream and
// in the owner-facing copy, because only one of the two can be cleared by
// trying again.
func (service *OIDCLoginService) ValidateReauthExchange(ctx context.Context, code string, codeVerifier string, expectedNonce string, expectedUserID uint, maxAuthAge time.Duration, now time.Time) error {
	if !service.Enabled() {
		return ErrOIDCDisabled
	}
	if expectedUserID == 0 {
		return ErrOIDCReauthIdentityMismatch
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(codeVerifier) == "" || strings.TrimSpace(expectedNonce) == "" {
		return ErrOIDCCallbackInvalid
	}

	exchange, err := service.client.ExchangeCode(ctx, code, codeVerifier, expectedNonce)
	if err != nil {
		return oidcExchangeFailure(err)
	}

	identity, found, err := service.identities.FindByIssuerSubject(ctx, exchange.Claims.Issuer, exchange.Claims.Subject)
	if err != nil {
		return ErrOIDCIdentityResolveFailed
	}
	if !found || identity.UserID != expectedUserID {
		return ErrOIDCReauthIdentityMismatch
	}

	if err := reauthFreshnessVerdict(exchange.Claims, maxAuthAge, now); err != nil {
		return err
	}

	_ = service.identities.TouchLastUsed(ctx, identity.ID, expectedUserID, effectiveOIDCLoginTime(now))
	return nil
}

// reauthFreshnessVerdict returns nil when the exchange proves a sign-in inside
// the window, and otherwise the sentinel that says WHY. The two refusals are
// separated here, at the single place that reads the claim, rather than at each
// caller: a copy per step-up is how the class would end up fixed at N of N+1
// sites, one of them still telling the owner to try again on a provider where
// no retry can work.
func reauthFreshnessVerdict(claims security.OIDCClaims, maxAuthAge time.Duration, now time.Time) error {
	if maxAuthAge <= 0 {
		// Not a provider fault: the caller asked for a window nothing can sit
		// inside. "Too old" is the honest verdict and it stays this side of the
		// missing-claim check, so a zero window cannot be reported as a
		// non-conforming provider.
		return ErrOIDCReauthStale
	}
	// iat is never a fallback: it dates the token, not the authentication, so a
	// provider answering prompt=login from a cached SSO session mints a fresh iat
	// over a stale sign-in. A token without auth_time proves nothing here — and
	// it is a different failure from a sign-in that is merely too old, because
	// the owner cannot resolve it by signing in again.
	reference := claims.AuthTime
	if reference.IsZero() {
		return ErrOIDCReauthAuthTimeMissing
	}
	if reference.After(now.Add(1 * time.Minute)) {
		// Clock skew tolerance in one direction only — clearly future-dated
		// timestamps look forged or like provider misconfiguration. The claim
		// IS present, so this is the stale verdict, not the missing one.
		return ErrOIDCReauthStale
	}
	if now.Sub(reference) > maxAuthAge {
		return ErrOIDCReauthStale
	}
	return nil
}

func (service *OIDCLoginService) Authenticate(ctx context.Context, code string, codeVerifier string, expectedNonce string, now time.Time) (OIDCLoginResult, error) {
	if !service.Enabled() {
		return OIDCLoginResult{}, ErrOIDCDisabled
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(codeVerifier) == "" || strings.TrimSpace(expectedNonce) == "" {
		return OIDCLoginResult{}, ErrOIDCCallbackInvalid
	}

	exchange, err := service.client.ExchangeCode(ctx, code, codeVerifier, expectedNonce)
	if err != nil {
		return OIDCLoginResult{}, oidcExchangeFailure(err)
	}
	if !hasIdentityKey(exchange.Claims) {
		return OIDCLoginResult{}, ErrOIDCAuthenticationFailed
	}

	result, err := service.authenticateExchange(ctx, exchange, effectiveOIDCLoginTime(now))
	if errors.Is(err, ErrOIDCLinkRequiresConfirmation) {
		// Preserve the pending-link payload (User + PendingLinkClaims; empty for
		// a shared address) so the handler can stash them in the confirmation
		// cookie. Logout state is intentionally not built — no session was issued.
		return result, err
	}
	if err != nil {
		return OIDCLoginResult{RefusedAccountEmail: result.RefusedAccountEmail}, err
	}
	// Session issuance parity (docs/security/oidc-and-sessions.md): a linked
	// identity re-authenticating here must clear the same second factor the
	// local login path requires; an enrolled-but-unverifiable secret
	// (SECRET_KEY rotation) is refused, because OIDC alone is one factor
	// (WEB-621).
	if secondFactorUnavailable(result.User, service.totp) {
		return OIDCLoginResult{RefusedAccountEmail: result.User.Email}, ErrAuthSecondFactorUnavailable
	}
	result.ResetCause = service.resetCause(result.User)
	result.RequiresPasswordReset = result.ResetCause != ""
	// As on the local arm, a forced reset does not outrank TOTP: the provider
	// exchange would be the only factor behind the reset token it mints. Both
	// flags set means the second factor first, then the reset (WEB-626).
	result.RequiresTOTP = result.User.TOTPEnabled
	result.Logout = service.buildLogoutState(exchange.Session, result.User.ID)
	return result, nil
}

func (service *OIDCLoginService) authenticateExchange(ctx context.Context, exchange security.OIDCExchangeResult, loginTime time.Time) (OIDCLoginResult, error) {
	if result, found, err := service.authenticateLinkedIdentity(ctx, exchange, loginTime); found || err != nil {
		return result, err
	}

	claims, err := service.emailClaims(ctx, exchange)
	if err != nil {
		return OIDCLoginResult{}, err
	}

	user, autoProvisioned, err := service.resolveUserForClaims(ctx, claims, loginTime)
	if err != nil {
		return OIDCLoginResult{RefusedAccountEmail: user.Email}, err
	}

	// Defence against malicious / sloppy upstream IdP asserting an email that
	// already belongs to a pre-existing local account: refuse to auto-link.
	// The handler captures these claims in a sealed pending-link cookie and
	// requires the holder of the existing account to confirm with their
	// current local password before the link is created. Auto-provisioned new
	// users are unaffected — by definition no other party holds that email.
	if !autoProvisioned {
		return OIDCLoginResult{
			User:                user,
			PendingLinkClaims:   &claims,
			RefusedAccountEmail: user.Email,
		}, ErrOIDCLinkRequiresConfirmation
	}

	// The identity was stored with the account.
	return OIDCLoginResult{
		User:            user,
		NewlyLinked:     true,
		AutoProvisioned: true,
	}, nil
}

// ConfirmAndLinkIdentity performs the link previously refused by
// authenticateExchange after the holder of the target account has proven
// possession (typically via local-password confirmation). The handler is
// responsible for the password check; this method only persists the link and
// touches last-used. It refuses linkage if the (issuer, subject) is already
// taken by a different user — guarding against a concurrent claim from a
// second confirmation flow.
//
// expectedSessionVersion is the AuthSessionVersion the caller verified its
// factors against. The link is written only from that version, and the
// returned version is the one this call left the account at: a caller that
// mints a session does so only while a fresh read still shows it, so a
// revocation landing on either side of the link write is never outlived.
func (service *OIDCLoginService) ConfirmAndLinkIdentity(ctx context.Context, targetUserID uint, expectedSessionVersion int, claims security.OIDCClaims, linkTime time.Time) (int, error) {
	if !service.Enabled() {
		return 0, ErrOIDCDisabled
	}
	if targetUserID == 0 || !hasIdentityKey(claims) {
		return 0, ErrOIDCLinkFailed
	}
	expectedSessionVersion = NormalizeAuthSessionVersion(expectedSessionVersion)

	existing, found, err := service.identities.FindByIssuerSubject(ctx, claims.Issuer, claims.Subject)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrOIDCIdentityResolveFailed, err)
	}
	if found {
		if existing.UserID != targetUserID {
			// (issuer, subject) was claimed by somebody else between the OIDC
			// callback that issued the pending-link cookie and this
			// confirmation. Fail closed.
			return 0, service.claimedElsewhereError(ctx, existing.UserID)
		}
		// Nothing is written, but a device ended meanwhile is refused as a link
		// would refuse it, not told that its confirmation went through.
		if err := service.identities.RequireOwnerSession(ctx, targetUserID, expectedSessionVersion); err != nil {
			if errors.Is(err, ErrAuthSessionVersionChanged) {
				return 0, ErrAuthSessionVersionChanged
			}
			return 0, fmt.Errorf("%w: %w", ErrOIDCIdentityResolveFailed, err)
		}
		_ = service.identities.TouchLastUsed(ctx, existing.ID, targetUserID, effectiveOIDCLoginTime(linkTime)) // codecov:ignore -- best-effort last-used touch; error intentionally ignored
		return expectedSessionVersion, nil
	}

	// An explicit link changes how an existing account can be entered, so it
	// bumps AuthSessionVersion in the same write (session invalidation
	// invariant); the caller re-issues its own session afterwards. The
	// auto-provision path bumps nothing: that account is created in the same
	// write as its identity and has no earlier session to revoke.
	identity := newOIDCIdentityRecord(targetUserID, claims, linkTime)
	if err := service.identities.CreateAndRevokeSessions(ctx, &identity, expectedSessionVersion); err != nil {
		// A fence outcome is kept whole and checked first. A refusal (WEB-464),
		// or a confirmed fence whose continuity broke after the operator gate,
		// wrote nothing, so the link is retryable — not a pair some other
		// account already holds. A half-advanced fence arrives joined to the
		// write's own failure, a session-version conflict included, and
		// returning that conflict bare would hide that the file moved.
		if !isCalendarFeedFenceOutcome(err) {
			if errors.Is(err, ErrAuthSessionVersionChanged) {
				return 0, ErrAuthSessionVersionChanged
			}
			// The pair was linked between the lookup above and this write. Only
			// this refusal says that another account holds it.
			if isRegistrationUniqueConstraintError(err) {
				return 0, ErrOIDCLinkFailed
			}
		}
		return 0, fmt.Errorf("%w: %w", ErrOIDCIdentityResolveFailed, err)
	}
	return expectedSessionVersion + 1, nil
}

// ListLinkedIdentities returns the identities bound to userID for the owner's
// own settings page. A zero userID lists nothing.
func (service *OIDCLoginService) ListLinkedIdentities(ctx context.Context, userID uint) ([]LinkedOIDCIdentity, error) {
	if service == nil || service.identities == nil || userID == 0 {
		return nil, nil
	}
	identities, err := service.identities.ListByUser(ctx, userID)
	if err != nil {
		return nil, ErrOIDCIdentityResolveFailed
	}
	linked := make([]LinkedOIDCIdentity, 0, len(identities))
	for _, identity := range identities {
		if identity.UserID != userID {
			// codecov:ignore:start -- the store scopes by user_id in the query;
			// this is the second half of the privacy boundary, not a live branch.
			continue
			// codecov:ignore:end
		}
		linked = append(linked, LinkedOIDCIdentity{ID: identity.ID, Issuer: identity.Issuer, LinkedAt: identity.CreatedAt})
	}
	return linked, nil
}

// UnlinkIdentity removes one identity from the requesting account. The caller
// has already verified a fresh factor (the current local password); this
// method owns the rules that do not depend on the transport:
//
//   - the identity id is combined with the session's user id in the delete
//     itself, so another owner's id reads as not-found;
//   - the account must keep a way in: removing its only identity is refused
//     unless local password sign-in is both set up and allowed on this
//     instance (OIDC_LOGIN_MODE=hybrid);
//   - the delete bumps AuthSessionVersion in the same write, so every session
//     issued before the unlink — including one a removed identity minted —
//     is revoked;
//   - the delete is written only from the session version user carries (the
//     one the request was authenticated with): an account revoked by another
//     write in between is left as it was and the result is
//     ErrAuthSessionVersionChanged.
//
// On success it returns the session version the delete left the account at; a
// caller re-issuing this device's session does so only while a fresh read
// still shows it.
func (service *OIDCLoginService) UnlinkIdentity(ctx context.Context, user models.User, identityID uint) (int, error) {
	if !service.Enabled() {
		return 0, ErrOIDCDisabled
	}
	if user.ID == 0 || identityID == 0 {
		return 0, ErrOIDCIdentityNotFound
	}
	identities, err := service.identities.ListByUser(ctx, user.ID)
	if err != nil {
		return 0, ErrOIDCIdentityResolveFailed
	}
	owned := false
	for _, identity := range identities {
		if identity.ID == identityID && identity.UserID == user.ID {
			owned = true
			break
		}
	}
	if !owned {
		return 0, ErrOIDCIdentityNotFound
	}
	localSignInOpen := service.LocalPublicAuthEnabled()
	localSignInAvailable := user.LocalAuthEnabled &&
		strings.TrimSpace(user.PasswordHash) != "" &&
		localSignInOpen
	if len(identities) <= 1 && !localSignInAvailable {
		return 0, ErrOIDCUnlinkLastSignIn
	}
	// The read above answers the common case; the store re-checks the same rule
	// inside the delete transaction, which is what holds against a concurrent
	// unlink of the account's other identity.
	expectedSessionVersion := NormalizeAuthSessionVersion(user.AuthSessionVersion)
	deleted, err := service.identities.DeleteForUserAndRevokeSessions(ctx, user.ID, identityID, expectedSessionVersion, localSignInOpen)
	if errors.Is(err, ErrOIDCUnlinkLastSignIn) {
		return 0, ErrOIDCUnlinkLastSignIn
	}
	if errors.Is(err, ErrAuthSessionVersionChanged) {
		return 0, ErrAuthSessionVersionChanged
	}
	if err != nil {
		return 0, ErrOIDCIdentityResolveFailed
	}
	if !deleted {
		return 0, ErrOIDCIdentityNotFound
	}
	return expectedSessionVersion + 1, nil
}

// VerifyIdentityLinkReauth checks the Settings step-up for linking a NEW OIDC
// identity and returns the identity the exchange resolved to, WITHOUT linking
// it. It runs a fresh code exchange and requires the same freshness proof as
// ValidateReauthExchange (prompt=login + max_age enforced via
// reauthFreshnessVerdict).
//
// Nothing is persisted here (WEB-401): the callback that reaches this method is
// CSRF-exempt and can be driven cross-site with an attacker's own code against
// the owner's PKCE challenge, so the identity it returns is only a candidate.
// The owner is shown it on a same-origin confirmation page, and the link is
// written by ConfirmAndLinkIdentity from the CSRF-protected confirm request.
//
// It deliberately does NOT reuse ValidateReauthExchange: that helper requires
// the returned (issuer, subject) to already be linked to expectedUserID,
// which is exactly backwards for linking. An identity already linked to a
// DIFFERENT account is refused here, before the owner is asked to confirm a
// link that cannot be written; ConfirmAndLinkIdentity re-checks it at write
// time.
func (service *OIDCLoginService) VerifyIdentityLinkReauth(ctx context.Context, code string, codeVerifier string, expectedNonce string, targetUserID uint, maxAuthAge time.Duration, now time.Time) (security.OIDCClaims, error) {
	if !service.Enabled() {
		return security.OIDCClaims{}, ErrOIDCDisabled
	}
	if targetUserID == 0 {
		return security.OIDCClaims{}, ErrOIDCLinkFailed
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(codeVerifier) == "" || strings.TrimSpace(expectedNonce) == "" {
		return security.OIDCClaims{}, ErrOIDCCallbackInvalid
	}

	exchange, err := service.client.ExchangeCode(ctx, code, codeVerifier, expectedNonce)
	if err != nil {
		return security.OIDCClaims{}, oidcExchangeFailure(err)
	}

	if err := reauthFreshnessVerdict(exchange.Claims, maxAuthAge, now); err != nil {
		return security.OIDCClaims{}, err
	}
	if !hasIdentityKey(exchange.Claims) {
		return security.OIDCClaims{}, ErrOIDCLinkFailed
	}

	existing, found, err := service.identities.FindByIssuerSubject(ctx, exchange.Claims.Issuer, exchange.Claims.Subject)
	if err != nil {
		return security.OIDCClaims{}, ErrOIDCIdentityResolveFailed
	}
	if found && existing.UserID != targetUserID {
		return security.OIDCClaims{}, service.claimedElsewhereError(ctx, existing.UserID)
	}
	return exchange.Claims, nil
}

// resetCause is the forced-reset reason sign-in routes a linked user through,
// "" when there is none.
func (service *OIDCLoginService) resetCause(user models.User) string {
	return forcedResetCause(user)
}

// SignInStop is the one definition of where OIDC sign-in stops short of a
// resolved user: a role it refuses (ErrOIDCAccountUnavailable) or a second
// factor it cannot check (ErrAuthSecondFactorUnavailable). nil means sign-in
// reaches the user or its second-factor or forced-reset step. An operator flag
// on an account with no local password is not a stop: forcedResetPending does
// not hold for it, so it signs in as an unflagged account (WEB-626). The OIDC
// callback and the link refusal both read it, so the two cannot drift.
func (service *OIDCLoginService) SignInStop(user models.User) error {
	if ValidateSupportedWebUser(&user) != nil {
		return ErrOIDCAccountUnavailable
	}
	if secondFactorUnavailable(user, service.totp) {
		return ErrAuthSecondFactorUnavailable
	}
	if service.forcedResetSecondFactorUnsatisfiable(user) {
		return ErrAuthSecondFactorUnavailable
	}
	return nil
}

// forcedResetSecondFactorUnsatisfiable reports a forced reset reached through
// OIDC whose second-factor challenge no code could pass: the authenticator
// secret does not decrypt, and there is no recovery code the instance would
// accept in its place — none stored, or OIDC_LOGIN_MODE=oidc_only, where
// nothing redeems one. The way back is the operator's `reset-password --full`.
func (service *OIDCLoginService) forcedResetSecondFactorUnsatisfiable(user models.User) bool {
	if service.resetCause(user) == "" || !user.TOTPEnabled || service.totp == nil || !service.totp.Unverifiable(user) {
		return false
	}
	return strings.TrimSpace(user.RecoveryCodeHash) == "" || !service.LocalPublicAuthEnabled()
}

// claimedElsewhereError is the refusal for an identity another account holds.
// It names the claim (ErrOIDCLinkFailed) only when SignInStop says sign-in with
// that identity reaches the holder; otherwise it is SignInStop's error. That
// error still differs from the confirm page an unheld identity reaches, so it
// tells a caller freshly re-authenticated as that identity, and no one else,
// that some account holds it.
func (service *OIDCLoginService) claimedElsewhereError(ctx context.Context, holderID uint) error {
	holder, err := service.users.FindByID(ctx, holderID)
	if err != nil {
		return ErrOIDCIdentityResolveFailed
	}
	if stop := service.SignInStop(holder); stop != nil {
		return stop
	}
	return ErrOIDCLinkFailed
}

func (service *OIDCLoginService) authenticateLinkedIdentity(ctx context.Context, exchange security.OIDCExchangeResult, loginTime time.Time) (OIDCLoginResult, bool, error) {
	identity, found, err := service.identities.FindByIssuerSubject(ctx, exchange.Claims.Issuer, exchange.Claims.Subject)
	if err != nil {
		return OIDCLoginResult{}, false, ErrOIDCIdentityResolveFailed
	}
	if !found {
		return OIDCLoginResult{}, false, nil
	}

	user, err := service.users.FindByID(ctx, identity.UserID)
	if err != nil {
		return OIDCLoginResult{}, true, ErrOIDCIdentityResolveFailed
	}
	if err := ValidateSupportedWebUser(&user); err != nil {
		return OIDCLoginResult{RefusedAccountEmail: user.Email}, true, ErrOIDCAccountUnavailable
	}
	_ = service.identities.TouchLastUsed(ctx, identity.ID, identity.UserID, loginTime)
	return OIDCLoginResult{User: user}, true, nil
}

// emailClaims returns the claims an unlinked sign-in resolves its account by.
// An ID token that already carries a verified address is used as is, with no
// UserInfo request: that is the sign-in every such provider had before, and it
// owes nothing to an endpoint it never needed. Otherwise the claims are read
// from the provider's UserInfo endpoint, which is where OpenID Connect delivers
// the email scope's claims to a code-flow client (Core 1.0 §5.4). A linked
// (issuer, subject) never reaches this, so neither a returning sign-in nor a
// step-up ever depends on UserInfo.
//
// A provider with no usable endpoint keeps the ID token's claims, and
// resolveUserForClaims refuses the address they lack exactly as before. Any
// UserInfo failure — the request, its status, a sub that is not the ID
// token's — fails the sign-in.
func (service *OIDCLoginService) emailClaims(ctx context.Context, exchange security.OIDCExchangeResult) (security.OIDCClaims, error) {
	if exchange.Claims.EmailVerified && strings.TrimSpace(exchange.Claims.Email) != "" {
		return exchange.Claims, nil
	}
	claims, err := service.client.UserInfoClaims(ctx, exchange)
	switch {
	case errors.Is(err, security.ErrOIDCUserInfoUnavailable):
		return exchange.Claims, nil
	case err != nil:
		return security.OIDCClaims{}, ErrOIDCAuthenticationFailed
	}
	return claims, nil
}

func (service *OIDCLoginService) resolveUserForClaims(ctx context.Context, claims security.OIDCClaims, loginTime time.Time) (models.User, bool, error) {
	normalizedEmail := NormalizeAuthEmail(claims.Email)
	if !claims.EmailVerified || normalizedEmail == "" {
		return models.User{}, false, ErrOIDCAccountUnavailable
	}
	return service.findOrProvisionUser(ctx, normalizedEmail, claims, loginTime)
}

// findUserByEmail refuses an address two accounts share with the answer
// a single unlinked account gets — ErrOIDCLinkRequiresConfirmation — so the
// callback never tells a shared mailbox from an ordinary one, and neither
// account is linked, signed in, or provisioned beside.
func (service *OIDCLoginService) findUserByEmail(ctx context.Context, normalizedEmail string) (models.User, bool, error) {
	user, found, err := resolveUniqueUserByEmail(ctx, service.users, normalizedEmail)
	var ambiguous *AmbiguousEmailError
	switch {
	case errors.As(err, &ambiguous):
		return models.User{}, false, ErrOIDCLinkRequiresConfirmation
	case err != nil:
		return models.User{}, false, ErrOIDCIdentityResolveFailed
	}
	return user, found, nil
}

// findOrProvisionUser answers an account whose role it refuses with that
// account beside the error, so the refusal can be logged against it.
func (service *OIDCLoginService) findOrProvisionUser(ctx context.Context, normalizedEmail string, claims security.OIDCClaims, loginTime time.Time) (models.User, bool, error) {
	user, found, err := service.findUserByEmail(ctx, normalizedEmail)
	if err != nil {
		return models.User{}, false, err
	}
	if found {
		if err := ValidateSupportedWebUser(&user); err != nil {
			return user, false, ErrOIDCAccountUnavailable
		}
		return user, false, nil
	}
	if !service.config.AllowsAutoProvision(normalizedEmail) || service.provisioner == nil {
		return models.User{}, false, ErrOIDCAccountUnavailable
	}
	return service.autoProvisionOrLookupUser(ctx, normalizedEmail, claims, loginTime)
}

func (service *OIDCLoginService) autoProvisionOrLookupUser(ctx context.Context, normalizedEmail string, claims security.OIDCClaims, loginTime time.Time) (models.User, bool, error) {
	if !hasIdentityKey(claims) {
		return models.User{}, false, ErrOIDCLinkFailed
	}
	user, err := service.provisioner.AutoProvisionOwnerAccount(ctx, normalizedEmail, newOIDCIdentityRecord(0, claims, loginTime), loginTime)
	if err == nil {
		return user, true, nil
	}
	if errors.Is(err, ErrRegistrationIdentity) {
		return models.User{}, false, ErrOIDCLinkFailed
	}
	// Closed registration refuses with the answer an address an account holds
	// gets (WEB-493): a distinct reply here would tell any user of the
	// configured IdP whether the asserted email has an account. The cause
	// stays wrapped for the operator's audit line only.
	if errors.Is(err, ErrAuthRegistrationDisabled) {
		return models.User{}, false, fmt.Errorf("%w: %w", ErrOIDCAccountUnavailable, ErrAuthRegistrationDisabled)
	}
	if !errors.Is(err, ErrAuthEmailExists) {
		return models.User{}, false, ErrOIDCProvisionFailed
	}

	user, found, lookupErr := service.findUserByEmail(ctx, normalizedEmail)
	if lookupErr != nil {
		return models.User{}, false, lookupErr
	}
	if !found {
		return models.User{}, false, ErrOIDCProvisionFailed
	}
	if err := ValidateSupportedWebUser(&user); err != nil {
		return user, false, ErrOIDCAccountUnavailable
	}
	return user, false, nil
}

func newOIDCIdentityRecord(userID uint, claims security.OIDCClaims, linkTime time.Time) models.OIDCIdentity {
	linkTime = effectiveOIDCLoginTime(linkTime)
	return models.OIDCIdentity{
		UserID:     userID,
		Issuer:     strings.TrimSpace(claims.Issuer),
		Subject:    strings.TrimSpace(claims.Subject),
		CreatedAt:  linkTime,
		LastUsedAt: &linkTime,
	}
}

// hasIdentityKey reports whether the claims carry the (issuer, subject) pair
// every identity is keyed on. A blank either half identifies nobody, so it is
// refused rather than looked up or bound (the claims parser refuses it first;
// this is the service's own half of that rule, for any other claims source).
func hasIdentityKey(claims security.OIDCClaims) bool {
	return strings.TrimSpace(claims.Issuer) != "" && strings.TrimSpace(claims.Subject) != ""
}

func effectiveOIDCLoginTime(now time.Time) time.Time {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.UTC()
}

// buildLogoutState assembles the provider-logout material for the account the
// callback just resolved. userID is that account's id and is required: the
// state is persisted as a row account erasure reaches by user_id, so building
// one without an owner would put a row beyond the reach of the erasure it must
// obey (`docs/SECURITY_INVARIANTS.md`). Returning nil here is the same
// outcome as a provider that offers no end-session endpoint — the caller
// simply issues no logout state.
func (service *OIDCLoginService) buildLogoutState(session security.OIDCSession, userID uint) *OIDCLogoutState {
	if !service.ProviderLogoutEnabled() || userID == 0 {
		return nil
	}

	endSessionEndpoint := strings.TrimSpace(session.EndSessionEndpoint)
	idTokenHint := strings.TrimSpace(session.IDTokenHint)
	postLogoutRedirectURL := strings.TrimSpace(service.config.ResolvedPostLogoutRedirectURL())
	if endSessionEndpoint == "" || idTokenHint == "" || postLogoutRedirectURL == "" {
		return nil
	}

	return &OIDCLogoutState{
		UserID:                userID,
		EndSessionEndpoint:    endSessionEndpoint,
		IDTokenHint:           idTokenHint,
		PostLogoutRedirectURL: postLogoutRedirectURL,
	}
}

// oidcExchangeFailure collapses every exchange error into
// ErrOIDCAuthenticationFailed, so no provider detail reaches the reply; only the
// refusals listed below stay recognisable, for the audit line's cause.
func oidcExchangeFailure(err error) error {
	for _, cause := range []error{
		security.ErrOIDCIDTokenForeignAudience,
		security.ErrOIDCIDTokenIssuerMismatch,
		security.ErrOIDCIDTokenSignatureInvalid,
		security.ErrOIDCIDTokenExpired,
		security.ErrOIDCIDTokenNonceMismatch,
		security.ErrOIDCIDTokenAudienceMismatch,
		security.ErrOIDCTokenExchangeFailed,
		security.ErrOIDCProviderUnreachable,
		security.ErrOIDCIDTokenMalformed,
		security.ErrOIDCDiscoveryInvalid,
	} {
		if errors.Is(err, cause) {
			return errors.Join(ErrOIDCAuthenticationFailed, cause)
		}
	}
	return ErrOIDCAuthenticationFailed
}
