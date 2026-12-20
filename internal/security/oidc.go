package security

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const OIDCCallbackPath = "/auth/oidc/callback"
const defaultOIDCHTTPTimeout = 10 * time.Second
const maxOIDCCABundleBytes int64 = 1 << 20

type OIDCLoginMode string

const (
	OIDCLoginModeHybrid   OIDCLoginMode = "hybrid"
	OIDCLoginModeOIDCOnly OIDCLoginMode = "oidc_only"
)

type OIDCLogoutMode string

const (
	OIDCLogoutModeLocal    OIDCLogoutMode = "local"
	OIDCLogoutModeProvider OIDCLogoutMode = "provider"
	OIDCLogoutModeAuto     OIDCLogoutMode = "auto"
)

// OIDCResponseMode selects how the provider returns the authorization code on
// the callback. form_post (the default) has the IdP auto-POST the code in the
// request body; query has it appended to the redirect URL as a GET. query is an
// explicit opt-in for providers that cannot form_post (better-auth, Dex,
// Pocket ID <2.7): the code lands in the URL, but it is unusable without the
// PKCE verifier, which never leaves the sealed HttpOnly state cookie (it is
// never in transport). See docs/SECURITY_INVARIANTS.md → OIDC response mode.
type OIDCResponseMode string

const (
	OIDCResponseModeFormPost OIDCResponseMode = "form_post"
	OIDCResponseModeQuery    OIDCResponseMode = "query"
)

type OIDCConfig struct {
	Enabled                     bool
	IssuerURL                   string
	ClientID                    string
	ClientSecret                string
	RedirectURL                 string
	CAFile                      string
	AutoProvision               bool
	LoginMode                   OIDCLoginMode
	LogoutMode                  OIDCLogoutMode
	ResponseMode                OIDCResponseMode
	PostLogoutRedirectURL       string
	AutoProvisionAllowedDomains []string
	// AllowedExtraAudiences lists the ID-token aud values, besides ClientID,
	// the operator accepts (an IdP that always adds one, such as ZITADEL's
	// project ID). Each is still a party that could replay the token here.
	AllowedExtraAudiences []string
}

type OIDCClaims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	// IssuedAt is the ID token "iat" claim (always present per RFC). It dates
	// the token, not the sign-in: never use it as step-up freshness proof.
	IssuedAt time.Time
	// AuthTime is the ID token "auth_time" claim. Zero when the provider did
	// not include the claim (it is REQUIRED only when max_age was requested).
	AuthTime time.Time
}

type OIDCSession struct {
	EndSessionEndpoint string
	IDTokenHint        string
}

type OIDCExchangeResult struct {
	Claims  OIDCClaims
	Session OIDCSession

	// userInfo is what UserInfoClaims needs to ask the provider about this
	// sign-in. It is unexported so that only ExchangeCode can fill it: a result
	// assembled anywhere else carries no access token and reaches no endpoint.
	userInfo oidcUserInfoGrant
}

// oidcUserInfoGrant holds the access token the code exchange returned and the
// ID token's sub exactly as issued, untrimmed, because a UserInfo response is
// matched against that value byte for byte.
type oidcUserInfoGrant struct {
	accessToken string
	tokenType   string
	subject     string
}

// ErrOIDCUserInfoUnavailable reports that the provider offers no UserInfo
// endpoint Ovumcy will request: discovery named none, or named one that failed
// the issuer-origin pin. It is not a failed sign-in, and no request was sent.
var ErrOIDCUserInfoUnavailable = errors.New("oidc provider has no usable userinfo_endpoint")

type OIDCClient struct {
	config OIDCConfig

	mu          sync.Mutex
	httpClient  *http.Client
	provider    *oidc.Provider
	metadata    oidcProviderMetadata
	oauthConfig *oauth2.Config
	verifier    *oidc.IDTokenVerifier
	// userInfoEndpoint is the discovery-supplied userinfo_endpoint once it has
	// passed sanitizeOIDCUserInfoEndpoint, or empty when the provider names
	// none or names one that fails the pin.
	userInfoEndpoint string
}

type oidcProviderMetadata struct {
	EndSessionEndpoint string `json:"end_session_endpoint"`
	JWKSURI            string `json:"jwks_uri"`
}

func NewOIDCClient(config OIDCConfig) *OIDCClient {
	config = sanitizeOIDCConfig(config)
	return &OIDCClient{
		config:     config,
		httpClient: newOIDCHTTPClient(config),
	}
}

func (config OIDCConfig) Validate(cookieSecure bool, registrationOpen bool) error {
	config = sanitizeOIDCConfig(config)
	if !config.Enabled {
		return nil
	}
	if err := config.validateRuntimeModes(cookieSecure, registrationOpen); err != nil {
		return err
	}
	if err := config.validateRequiredFields(); err != nil {
		return err
	}
	if err := config.validateIssuerURL(); err != nil {
		return err
	}
	redirectURL, err := config.validateRedirectURL()
	if err != nil {
		return err
	}
	if err := config.validatePostLogoutRedirectURL(redirectURL); err != nil {
		return err
	}
	if err := config.validateCABundle(); err != nil {
		return err
	}
	if err := config.validateProvisioningDomains(); err != nil {
		return err
	}
	return config.validateExtraAudiences()
}

func (config OIDCConfig) validateRuntimeModes(cookieSecure bool, registrationOpen bool) error {
	if !cookieSecure {
		return errors.New("OIDC_ENABLED=true requires COOKIE_SECURE=true")
	}
	if config.LoginMode != OIDCLoginModeHybrid && config.LoginMode != OIDCLoginModeOIDCOnly {
		return errors.New("OIDC_LOGIN_MODE must be hybrid or oidc_only")
	}
	if config.LogoutMode != OIDCLogoutModeLocal && config.LogoutMode != OIDCLogoutModeProvider && config.LogoutMode != OIDCLogoutModeAuto {
		return errors.New("OIDC_LOGOUT_MODE must be local, provider, or auto")
	}
	if config.ResponseMode != OIDCResponseModeFormPost && config.ResponseMode != OIDCResponseModeQuery {
		return errors.New("OIDC_RESPONSE_MODE must be form_post or query")
	}
	if config.AutoProvision && !registrationOpen {
		return errors.New("OIDC_AUTO_PROVISION=true requires REGISTRATION_MODE=open; an unset REGISTRATION_MODE now means first-owner (sign-up closes after the first account), so set REGISTRATION_MODE=open to keep provisioning new owners from your identity provider, or set OIDC_AUTO_PROVISION=false")
	}
	return nil
}

func (config OIDCConfig) validateRequiredFields() error {
	switch {
	case config.IssuerURL == "":
		return errors.New("OIDC_ISSUER_URL is required when OIDC_ENABLED=true")
	case config.ClientID == "":
		return errors.New("OIDC_CLIENT_ID is required when OIDC_ENABLED=true")
	case config.ClientSecret == "":
		return errors.New("OIDC_CLIENT_SECRET is required when OIDC_ENABLED=true")
	case config.RedirectURL == "":
		return errors.New("OIDC_REDIRECT_URL is required when OIDC_ENABLED=true")
	default:
		return nil
	}
}

func (config OIDCConfig) validateIssuerURL() error {
	_, err := validateOIDCHTTPSURL(config.IssuerURL, "OIDC_ISSUER_URL")
	return err
}

func (config OIDCConfig) validateRedirectURL() (*url.URL, error) {
	redirectURL, err := validateOIDCHTTPSURL(config.RedirectURL, "OIDC_REDIRECT_URL")
	if err != nil {
		return nil, err
	}
	if path.Clean(strings.TrimSpace(redirectURL.Path)) != OIDCCallbackPath {
		return nil, fmt.Errorf("OIDC_REDIRECT_URL path must be %s", OIDCCallbackPath)
	}
	return redirectURL, nil
}

func (config OIDCConfig) validatePostLogoutRedirectURL(redirectURL *url.URL) error {
	if config.PostLogoutRedirectURL == "" {
		return nil
	}
	postLogoutURL, err := validateOIDCHTTPSURL(config.PostLogoutRedirectURL, "OIDC_POST_LOGOUT_REDIRECT_URL")
	if err != nil {
		return err
	}
	if !sameOriginURL(redirectURL, postLogoutURL) {
		return errors.New("OIDC_POST_LOGOUT_REDIRECT_URL must match the OIDC redirect origin")
	}
	return nil
}

func (config OIDCConfig) validateCABundle() error {
	if config.CAFile == "" {
		return nil
	}
	return validateOIDCCABundle(config.CAFile)
}

func (config OIDCConfig) validateProvisioningDomains() error {
	for _, domain := range config.AutoProvisionAllowedDomains {
		if !isValidProvisioningDomain(domain) {
			return fmt.Errorf("OIDC_AUTO_PROVISION_ALLOWED_DOMAINS contains invalid domain %q", domain)
		}
	}
	return nil
}

func (config OIDCConfig) validateExtraAudiences() error {
	for _, audience := range config.AllowedExtraAudiences {
		if strings.ContainsFunc(audience, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
			return fmt.Errorf("OIDC_ALLOWED_EXTRA_AUDIENCES contains invalid audience %q", audience)
		}
	}
	return nil
}

func validateOIDCHTTPSURL(rawURL string, envName string) (*url.URL, error) {
	parsedURL, err := url.Parse(rawURL)
	if err != nil || !parsedURL.IsAbs() {
		return nil, fmt.Errorf("%s must be an absolute URL", envName)
	}
	if !strings.EqualFold(parsedURL.Scheme, "https") {
		return nil, fmt.Errorf("%s must use https", envName)
	}
	if parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return nil, fmt.Errorf("%s must not include query or fragment", envName)
	}
	// A non-ASCII host is one HostDialsThisMachine refuses too, but naming it
	// separately tells the operator the actual fix: spell the host in its ASCII
	// `xn--` form.
	if hostHasNonASCII(parsedURL.Hostname()) {
		return nil, fmt.Errorf("%s host must be ASCII: write an internationalized domain in its xn-- (punycode) form", envName)
	}
	if HostDialsThisMachine(parsedURL.Hostname()) {
		return nil, fmt.Errorf("%s must name a remote host", envName)
	}
	return parsedURL, nil
}

// hostHasNonASCII reports whether host holds any byte outside ASCII — the
// spelling HostDialsThisMachine refuses because IDNA mapping decides what it
// dials.
func hostHasNonASCII(host string) bool {
	for index := range len(host) {
		if host[index] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

func (client *OIDCClient) Enabled() bool {
	return client != nil && client.config.Enabled
}

func (config OIDCConfig) LocalPublicAuthEnabled() bool {
	if !config.Enabled {
		return true
	}
	return config.LoginMode != OIDCLoginModeOIDCOnly
}

func (config OIDCConfig) ProviderLogoutEnabled() bool {
	return config.LogoutMode == OIDCLogoutModeAuto || config.LogoutMode == OIDCLogoutModeProvider
}

func (config OIDCConfig) ResolvedPostLogoutRedirectURL() string {
	config = sanitizeOIDCConfig(config)
	if config.PostLogoutRedirectURL != "" {
		return config.PostLogoutRedirectURL
	}

	redirectURL, err := url.Parse(config.RedirectURL)
	if err != nil || !redirectURL.IsAbs() {
		return ""
	}
	redirectURL.Path = "/login"
	redirectURL.RawQuery = ""
	redirectURL.Fragment = ""
	return redirectURL.String()
}

func (config OIDCConfig) AllowsAutoProvision(email string) bool {
	if !config.AutoProvision {
		return false
	}
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedEmail == "" {
		return false
	}
	if len(config.AutoProvisionAllowedDomains) == 0 {
		return true
	}
	atIndex := strings.LastIndex(normalizedEmail, "@")
	if atIndex < 0 || atIndex == len(normalizedEmail)-1 {
		return false
	}
	domain := normalizedProvisioningDomain(normalizedEmail[atIndex+1:])
	for _, allowedDomain := range config.AutoProvisionAllowedDomains {
		if domain == allowedDomain {
			return true
		}
	}
	return false
}

func (client *OIDCClient) LocalPublicAuthEnabled() bool {
	if client == nil {
		return true
	}
	return client.config.LocalPublicAuthEnabled()
}

func (client *OIDCClient) Config() OIDCConfig {
	if client == nil {
		return OIDCConfig{}
	}
	return client.config
}

// AuthCodeURL builds the provider authorize URL. Additional extra parameters
// (e.g. prompt=login, max_age=0) are passed through verbatim via
// oauth2.SetAuthURLParam so callers can force a fresh re-authentication for
// step-up flows without touching the base login parameters.
func (client *OIDCClient) AuthCodeURL(ctx context.Context, state string, nonce string, codeVerifier string, extra map[string]string) (string, error) {
	if !client.Enabled() {
		return "", errors.New("oidc is disabled")
	}
	oauthConfig, _, err := client.loadProvider(client.clientContext(ctx))
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{
		oidc.Nonce(strings.TrimSpace(nonce)),
		oauth2.S256ChallengeOption(strings.TrimSpace(codeVerifier)),
	}
	// Only pin response_mode=form_post when that mode is in effect. In query
	// mode we intentionally omit the parameter so the provider falls back to its
	// query-redirect default (the whole point of the query opt-in). form_post
	// stays the default and is sent explicitly. The code returned in the query
	// is unusable without the PKCE verifier, which never leaves the sealed state
	// cookie — see the response-mode note in the security constitution.
	if client.config.ResponseMode != OIDCResponseModeQuery {
		opts = append(opts, oauth2.SetAuthURLParam("response_mode", "form_post"))
	}
	for key, value := range extra {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		opts = append(opts, oauth2.SetAuthURLParam(key, value))
	}
	return oauthConfig.AuthCodeURL(strings.TrimSpace(state), opts...), nil
}

func (client *OIDCClient) ExchangeCode(ctx context.Context, code string, codeVerifier string, expectedNonce string) (OIDCExchangeResult, error) {
	if !client.Enabled() {
		return OIDCExchangeResult{}, errors.New("oidc is disabled")
	}
	ctx = client.clientContext(ctx)
	oauthConfig, verifier, err := client.loadProvider(ctx)
	if err != nil {
		return OIDCExchangeResult{}, err
	}

	token, err := oauthConfig.Exchange(ctx, strings.TrimSpace(code), oauth2.VerifierOption(strings.TrimSpace(codeVerifier)))
	if err != nil {
		return OIDCExchangeResult{}, classifyTokenExchangeError(fmt.Errorf("exchange oidc authorization code: %w", err))
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || strings.TrimSpace(rawIDToken) == "" {
		return OIDCExchangeResult{}, errors.Join(errors.New("oidc token response is missing id_token"), ErrOIDCTokenExchangeFailed)
	}

	idToken, err := verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return OIDCExchangeResult{}, fmt.Errorf("verify oidc id_token: %w", classifyIDTokenVerifyError(err))
	}
	if strings.TrimSpace(idToken.Nonce) != strings.TrimSpace(expectedNonce) {
		return OIDCExchangeResult{}, ErrOIDCIDTokenNonceMismatch
	}
	// The (issuer, subject) pair is the whole identity: every lookup and every
	// link keys on it. A blank subject is not "some user" — it is no user, and a
	// token carrying one is refused here, before any caller can resolve or bind
	// an identity by it.
	if strings.TrimSpace(idToken.Subject) == "" || strings.TrimSpace(idToken.Issuer) == "" {
		return OIDCExchangeResult{}, errors.New("oidc id_token is missing sub or iss")
	}

	var claims struct {
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"`
		IssuedAt      int64           `json:"iat"`
		AuthTime      int64           `json:"auth_time"`
		AuthorizedBy  string          `json:"azp"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return OIDCExchangeResult{}, fmt.Errorf("decode oidc id_token claims: %w", err)
	}
	if err := checkIDTokenAuthorizedParty(idToken.Audience, claims.AuthorizedBy, client.config.ClientID, client.config.AllowedExtraAudiences); err != nil {
		return OIDCExchangeResult{}, err
	}
	emailVerified, err := parseIDTokenEmailVerified(claims.EmailVerified)
	if err != nil {
		return OIDCExchangeResult{}, err
	}

	var issuedAt time.Time
	if claims.IssuedAt > 0 {
		issuedAt = time.Unix(claims.IssuedAt, 0).UTC()
	}
	var authTime time.Time
	if claims.AuthTime > 0 {
		authTime = time.Unix(claims.AuthTime, 0).UTC()
	}

	return OIDCExchangeResult{
		Claims: OIDCClaims{
			Issuer:        strings.TrimSpace(idToken.Issuer),
			Subject:       strings.TrimSpace(idToken.Subject),
			Email:         strings.TrimSpace(claims.Email),
			EmailVerified: emailVerified,
			IssuedAt:      issuedAt,
			AuthTime:      authTime,
		},
		Session: OIDCSession{
			EndSessionEndpoint: client.metadata.EndSessionEndpoint,
			IDTokenHint:        strings.TrimSpace(rawIDToken),
		},
		userInfo: oidcUserInfoGrant{
			accessToken: token.AccessToken,
			tokenType:   token.TokenType,
			subject:     idToken.Subject,
		},
	}, nil
}

// parseIDTokenEmailVerified reads the ID token's email_verified: a JSON
// boolean, or exactly the string "true" or "false" that some providers (AWS
// Cognito) send. An absent or null claim is unverified: refusing null would
// fail every sign-in, linked ones included, on a provider that emits it.
// Anything else fails the exchange rather than being guessed at, so the
// email-verification gate stays fail-closed (WEB-366).
func parseIDTokenEmailVerified(raw json.RawMessage) (bool, error) {
	switch string(raw) {
	case "", "null":
		return false, nil
	case "true", `"true"`:
		return true, nil
	case "false", `"false"`:
		return false, nil
	}
	return false, errors.New("oidc id_token email_verified is neither a boolean nor \"true\"/\"false\"")
}

// UserInfoClaims asks the provider's UserInfo endpoint for the email claims of
// the sign-in exchange describes, and returns exchange.Claims with Email and
// EmailVerified both taken from the response. The two are replaced together,
// never one alone, so a verification flag is never paired with an address it
// was not issued for.
//
// OpenID Connect Core 1.0 §5.4 delivers the claims of the email scope from the
// UserInfo endpoint whenever the token endpoint issues an access token, as the
// code flow always does; a conforming provider may leave them out of the ID
// token entirely, so this is where they are read.
//
// The response is used only when its sub equals the ID token's exactly (§5.3.2:
// otherwise its values MUST NOT be used). When it names an iss or an aud, the
// iss must be the configured issuer and the aud must include this client;
// go-oidc does not report whether the response was signed, so a signed response
// naming neither is not refused. A signed (application/jwt) response is
// verified by go-oidc against the issuer's JWKS, whose jwks_uri is pinned to the
// issuer origin, with the same asymmetric algorithms ID tokens are held to.
//
// ErrOIDCUserInfoUnavailable means the provider has no usable endpoint and no
// request was made; any other error means the request or its answer failed.
func (client *OIDCClient) UserInfoClaims(ctx context.Context, exchange OIDCExchangeResult) (OIDCClaims, error) {
	if !client.Enabled() {
		return OIDCClaims{}, errors.New("oidc is disabled")
	}
	ctx = client.clientContext(ctx)
	provider, endpoint, err := client.loadUserInfoProvider(ctx)
	if err != nil {
		return OIDCClaims{}, err
	}
	if endpoint == "" {
		return OIDCClaims{}, ErrOIDCUserInfoUnavailable
	}
	grant := exchange.userInfo
	if grant.accessToken == "" {
		return OIDCClaims{}, errors.New("oidc exchange carries no access token")
	}

	// provider.UserInfo requests the discovery value itself, which is the exact
	// string sanitizeOIDCUserInfoEndpoint parsed and accepted. StaticTokenSource
	// never refreshes, so this sends the token the exchange returned and nothing
	// else.
	info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(&oauth2.Token{
		AccessToken: grant.accessToken,
		TokenType:   grant.tokenType,
	}))
	if err != nil {
		// go-oidc puts the provider's response body (up to the body cap) into a
		// non-200 error, so only a transport error, which carries no body, is
		// passed on.
		var transportErr *url.Error
		switch {
		case errors.As(err, &transportErr):
			return OIDCClaims{}, fmt.Errorf("fetch oidc userinfo: %w", transportErr)
		case strings.Contains(err.Error(), errOIDCResponseTooLarge.Error()):
			return OIDCClaims{}, fmt.Errorf("fetch oidc userinfo: %w", errOIDCResponseTooLarge)
		}
		return OIDCClaims{}, errors.New("fetch oidc userinfo failed")
	}
	if info.Subject == "" || info.Subject != grant.subject {
		return OIDCClaims{}, errors.New("oidc userinfo sub does not match the id_token sub")
	}
	if err := client.checkUserInfoBinding(info); err != nil {
		return OIDCClaims{}, err
	}

	claims := exchange.Claims
	claims.Email = strings.TrimSpace(info.Email)
	claims.EmailVerified = info.EmailVerified
	return claims, nil
}

// loadUserInfoProvider returns the discovered provider together with the
// pinned userinfo_endpoint, empty when there is none to request.
func (client *OIDCClient) loadUserInfoProvider(ctx context.Context) (*oidc.Provider, string, error) {
	if _, _, err := client.loadProvider(ctx); err != nil {
		return nil, "", err
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.provider, client.userInfoEndpoint, nil
}

// checkUserInfoBinding refuses a UserInfo response that names another issuer,
// an audience without this client, or an exp already past. A response naming
// none of them passes: plain JSON UserInfo is not required to carry them. The
// exp check matters for a signed response, which go-oidc verifies by signature
// alone, so an older JWT the issuer signed for the same sub would otherwise
// pass as this sign-in's answer.
func (client *OIDCClient) checkUserInfoBinding(info *oidc.UserInfo) error {
	var binding struct {
		Issuer   *string         `json:"iss"`
		Audience json.RawMessage `json:"aud"`
		Expiry   *float64        `json:"exp"`
	}
	if err := info.Claims(&binding); err != nil {
		return fmt.Errorf("decode oidc userinfo iss, aud and exp: %w", err)
	}
	if binding.Issuer != nil && *binding.Issuer != client.config.IssuerURL {
		return errors.New("oidc userinfo iss does not match the issuer")
	}
	// One minute of clock skew is tolerated, as for the step-up's auth_time.
	if binding.Expiry != nil && !time.Unix(int64(*binding.Expiry), 0).After(time.Now().Add(-time.Minute)) {
		return errors.New("oidc userinfo exp has passed")
	}
	if len(binding.Audience) == 0 || string(binding.Audience) == "null" {
		return nil
	}
	audiences, err := decodeOIDCAudience(binding.Audience)
	if err != nil {
		return fmt.Errorf("decode oidc userinfo aud: %w", err)
	}
	if !slices.Contains(audiences, client.config.ClientID) {
		return errors.New("oidc userinfo aud does not include this client")
	}
	return nil
}

// ErrOIDCIDTokenForeignAudience refuses an ID token whose aud names anyone
// besides this client. Callers may tell it apart for the operator's audit line;
// the person signing in sees the generic SSO failure.
var ErrOIDCIDTokenForeignAudience = errors.New("oidc id_token names an audience besides this client")

// ErrOIDCIDTokenIssuerMismatch and ErrOIDCIDTokenSignatureInvalid name the two
// verification refusals an operator can act on (a provider answering under an
// issuer other than the configured one, a token its published keys do not
// verify). Like the foreign-audience refusal, callers tell them apart only for
// the audit line's cause; the sign-in page stays generic, and neither carries a
// value from the token.
var (
	ErrOIDCIDTokenIssuerMismatch   = errors.New("oidc id_token issuer does not match the configured issuer")
	ErrOIDCIDTokenSignatureInvalid = errors.New("oidc id_token signature did not verify")
)

// The remaining refusals of an OIDC callback an operator can tell apart, again
// only for the audit line's cause (the sign-in page stays generic and no
// sentinel carries a value from the token or the provider's answer): an ID
// token past its exp, one whose nonce is not the one this sign-in minted, one
// whose audience or authorized party does not name this client, a token
// endpoint that refused the code, and a provider that could not be reached for
// discovery, the token exchange or its signing keys.
var (
	ErrOIDCIDTokenExpired          = errors.New("oidc id_token has expired")
	ErrOIDCIDTokenNonceMismatch    = errors.New("oidc nonce mismatch")
	ErrOIDCIDTokenAudienceMismatch = errors.New("oidc id_token audience does not name this client")
	ErrOIDCTokenExchangeFailed     = errors.New("oidc token endpoint refused the authorization code")
	ErrOIDCProviderUnreachable     = errors.New("oidc provider could not be reached")
	// ErrOIDCIDTokenMalformed is a token go-oidc could not parse at all (no
	// three-part compact form, an unsupported header alg). It is told apart
	// because the header's alg is quoted into go-oidc's message, so no phrase
	// in that message can be trusted to classify it.
	ErrOIDCIDTokenMalformed = errors.New("oidc id_token is malformed")
	// ErrOIDCDiscoveryInvalid is a provider that answered, but not with a usable
	// document: a discovery or key-set response that was not 200 or did not
	// parse, an issuer other than the configured one, or a discovered endpoint
	// that fails the issuer-origin pin. A transport fault stays
	// ErrOIDCProviderUnreachable.
	ErrOIDCDiscoveryInvalid = errors.New("oidc provider discovery or key set is invalid")
)

// classifyDiscoveryError reads oidc.NewProvider's failure: a transport fault
// (DNS, connect, TLS, timeout, an unreadable body) is an unreachable provider;
// anything else — a non-200 answer, a document that does not parse, an issuer
// mismatch — is a provider that answered with something unusable.
func classifyDiscoveryError(err error) error {
	wrapped := fmt.Errorf("discover oidc provider: %w", err)
	var transport *url.Error
	if errors.As(err, &transport) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		strings.HasPrefix(err.Error(), "unable to read response body") {
		return errors.Join(wrapped, ErrOIDCProviderUnreachable)
	}
	return errors.Join(wrapped, ErrOIDCDiscoveryInvalid)
}

// classifyTokenExchangeError says whether the token exchange failed because the
// provider could not be reached (a transport error: DNS, connect, TLS, timeout)
// or because it answered and refused the code.
func classifyTokenExchangeError(err error) error {
	var transport *url.Error
	if errors.As(err, &transport) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return errors.Join(err, ErrOIDCProviderUnreachable)
	}
	return errors.Join(err, ErrOIDCTokenExchangeFailed)
}

// classifyIDTokenVerifyError joins the sentinel naming why go-oidc's verifier
// refused a token onto err. go-oidc exposes most of these refusals only as
// message text, so the match is on its fixed phrases, pinned against the real
// verifier by TestClassifyIDTokenVerifyErrorReadsTheRealVerifier; an
// unrecognised refusal comes back unclassified.
//
// Order matters, because go-oidc copies token-controlled values (iss, aud)
// into the messages it builds: the refusals that quote the token are tested
// first, so a value the token chose cannot carry a later phrase (the key
// fetch's "fetching keys") into a message and make the refusal read as
// another one. The expiry is a typed error and needs no text at all.
func classifyIDTokenVerifyError(err error) error {
	var expired *oidc.TokenExpiredError
	if errors.As(err, &expired) {
		return errors.Join(err, ErrOIDCIDTokenExpired)
	}
	message := err.Error()
	switch {
	case strings.HasPrefix(message, "oidc: malformed jwt"):
		// The header's alg is quoted into this message ("unexpected signature
		// algorithm \"...\""), so it is classified before any phrase search.
		return errors.Join(err, ErrOIDCIDTokenMalformed)
	case strings.HasPrefix(message, "oidc: id token issued by a different provider"):
		return errors.Join(err, ErrOIDCIDTokenIssuerMismatch)
	case strings.HasPrefix(message, "oidc: expected audience"):
		return errors.Join(err, ErrOIDCIDTokenAudienceMismatch)
	case strings.HasPrefix(message, "failed to verify signature: fetching keys"):
		// go-oidc reports a failed key fetch under the same "failed to verify
		// signature" prefix; it is not a bad signature. The prefix is anchored
		// at the start because the verifier builds it itself, ahead of anything
		// it quotes. A key endpoint that answered with a non-200 status or a
		// document that does not parse is invalid; one that did not answer in
		// transport is unreachable (the verifier flattens the wrapped error to
		// text, so only its message tells them apart).
		rest := strings.TrimPrefix(message, "failed to verify signature: fetching keys ")
		if strings.HasPrefix(rest, "oidc: get keys failed:") || strings.HasPrefix(rest, "oidc: failed to decode keys") {
			return errors.Join(err, ErrOIDCDiscoveryInvalid)
		}
		return errors.Join(err, ErrOIDCProviderUnreachable)
	case strings.HasPrefix(message, "failed to verify signature"):
		// Every signature refusal of go-oidc's verifier ("failed to verify id
		// token signature", "no public keys able to verify jwt") arrives under
		// this prefix, which the verifier writes itself.
		return errors.Join(err, ErrOIDCIDTokenSignatureInvalid)
	}
	return err
}

// checkIDTokenAuthorizedParty adds what go-oidc's audience check leaves out
// (OpenID Connect Core 3.1.3.7, items 4 and 5): an azp naming another client
// is refused, and so is a token issued to several audiences without an azp.
// Beyond Core, a token whose aud names any party besides this client and the
// operator's allowedExtra list is refused even when azp names this client: that
// token is also a valid credential at the other audience, so a relying party
// there could replay it here, and azp — set by the same IdP — does not stop
// that. The foreign-audience check runs before the no-azp one so every
// unlisted audience is audited under the same cause.
func checkIDTokenAuthorizedParty(audiences []string, authorizedParty string, clientID string, allowedExtra []string) error {
	if authorizedParty != "" && authorizedParty != clientID {
		return errors.Join(errors.New("oidc id_token azp names another client"), ErrOIDCIDTokenAudienceMismatch)
	}
	if !slices.Contains(audiences, clientID) {
		return errors.Join(errors.New("oidc id_token aud does not include this client"), ErrOIDCIDTokenAudienceMismatch)
	}
	for _, audience := range audiences {
		if audience != clientID && !slices.Contains(allowedExtra, audience) {
			return ErrOIDCIDTokenForeignAudience
		}
	}
	if authorizedParty == "" && len(audiences) > 1 {
		return errors.Join(errors.New("oidc id_token has several audiences and no azp"), ErrOIDCIDTokenAudienceMismatch)
	}
	return nil
}

// decodeOIDCAudience reads an aud claim in either of the shapes RFC 7519 §4.1.3
// allows: a single string, or an array of strings.
func decodeOIDCAudience(raw json.RawMessage) ([]string, error) {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, err
	}
	return many, nil
}

func (client *OIDCClient) clientContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil || client.httpClient == nil {
		return ctx
	}
	return context.WithValue(ctx, oauth2.HTTPClient, client.httpClient)
}

func (client *OIDCClient) loadProvider(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	client.mu.Lock()
	defer client.mu.Unlock()

	if client.oauthConfig != nil && client.verifier != nil {
		return client.oauthConfig, client.verifier, nil
	}

	provider, err := oidc.NewProvider(ctx, client.config.IssuerURL)
	if err != nil {
		return nil, nil, classifyDiscoveryError(err)
	}

	// The sanitizer runs whether or not Claims reports a decode error:
	// encoding/json keeps filling the remaining fields after a type error, and a
	// field that already decoded keeps the value it decoded — a document
	// repeating end_session_endpoint as a cross-origin string and then as a
	// number errors while leaving that string in place. So a decode error is not
	// a reason to skip the pins; it is the case that most needs them.
	metadata := oidcProviderMetadata{}
	_ = provider.Claims(&metadata)
	metadata.EndSessionEndpoint = sanitizeOIDCEndSessionEndpoint(metadata.EndSessionEndpoint, client.config.IssuerURL)

	// Pin the discovery-supplied jwks_uri to the issuer origin, mirroring the
	// end_session_endpoint host-pin above. go-oidc fetches the verification keys
	// from this URL on the first ID-token verification; refusing a cross-origin
	// jwks_uri here stops a malicious or compromised discovery document from
	// steering that server-side key fetch at an internal or attacker host (SSRF)
	// before any verifier is built. Same-origin jwks_uri (the self-hosted norm:
	// Keycloak / authentik / Authelia) passes unchanged.
	if err := validateDiscoveredJWKSURI(metadata.JWKSURI, client.config.IssuerURL); err != nil {
		return nil, nil, errors.Join(err, ErrOIDCDiscoveryInvalid)
	}

	// Pin the discovery-supplied token_endpoint the same way. The code
	// exchange POSTs the client secret and authorization code to this URL
	// server-side, so a malicious or compromised discovery document could
	// otherwise exfiltrate both to an attacker host or steer the request at
	// internal infrastructure (SSRF).
	if err := validateDiscoveredTokenEndpoint(provider.Endpoint().TokenURL, client.config.IssuerURL); err != nil {
		return nil, nil, errors.Join(err, ErrOIDCDiscoveryInvalid)
	}

	// Pin the discovery-supplied authorization_endpoint the same way. It is the
	// browser hop rather than a server-side fetch, and it carries state, nonce,
	// client_id and redirect_uri: a discovery document naming a foreign origin
	// here would send the owner to a look-alike sign-in page the issuer never
	// served, and one naming a host that dials this machine would send the
	// owner's browser to whatever listens locally on that port.
	if err := validateDiscoveredAuthorizationEndpoint(provider.Endpoint().AuthURL, client.config.IssuerURL); err != nil {
		return nil, nil, errors.Join(err, ErrOIDCDiscoveryInvalid)
	}

	// The userinfo_endpoint is pinned to the issuer origin too, but dropped
	// rather than refused, as end_session_endpoint is: a provider whose ID
	// tokens carry every claim Ovumcy reads needs no UserInfo request, so a
	// foreign endpoint costs that provider nothing and is simply never asked.
	userInfoEndpoint := sanitizeOIDCUserInfoEndpoint(provider.UserInfoEndpoint(), client.config.IssuerURL)

	client.provider = provider
	client.metadata = metadata
	client.userInfoEndpoint = userInfoEndpoint
	client.oauthConfig = &oauth2.Config{
		ClientID:     client.config.ClientID,
		ClientSecret: client.config.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  client.config.RedirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "email"},
	}
	client.verifier = provider.Verifier(&oidc.Config{
		ClientID:             client.config.ClientID,
		SupportedSigningAlgs: oidcSupportedSigningAlgs(),
	})

	return client.oauthConfig, client.verifier, nil
}

// oidcSupportedSigningAlgs returns the asymmetric JWS algorithms Ovumcy
// accepts on ID tokens. Symmetric algorithms (HS*) and "none" are excluded so
// a malicious or downgraded provider cannot trick the verifier into accepting
// a token signed with a known-public RSA/EC JWKS key as if it were a shared
// HMAC secret (algorithm confusion).
func oidcSupportedSigningAlgs() []string {
	return []string{
		oidc.RS256,
		oidc.RS384,
		oidc.RS512,
		oidc.ES256,
		oidc.ES384,
		oidc.ES512,
		oidc.PS256,
		oidc.PS384,
		oidc.PS512,
		oidc.EdDSA,
	}
}

func sanitizeOIDCConfig(config OIDCConfig) OIDCConfig {
	config.IssuerURL = strings.TrimSpace(config.IssuerURL)
	config.ClientID = strings.TrimSpace(config.ClientID)
	config.ClientSecret = strings.TrimSpace(config.ClientSecret)
	config.RedirectURL = strings.TrimSpace(config.RedirectURL)
	config.CAFile = strings.TrimSpace(config.CAFile)
	config.LoginMode = OIDCLoginMode(strings.ToLower(strings.TrimSpace(string(config.LoginMode))))
	if config.LoginMode == "" {
		config.LoginMode = OIDCLoginModeHybrid
	}
	config.LogoutMode = OIDCLogoutMode(strings.ToLower(strings.TrimSpace(string(config.LogoutMode))))
	if config.LogoutMode == "" {
		config.LogoutMode = OIDCLogoutModeLocal
	}
	config.ResponseMode = OIDCResponseMode(strings.ToLower(strings.TrimSpace(string(config.ResponseMode))))
	if config.ResponseMode == "" {
		config.ResponseMode = OIDCResponseModeFormPost
	}
	config.PostLogoutRedirectURL = strings.TrimSpace(config.PostLogoutRedirectURL)
	config.AutoProvisionAllowedDomains = sanitizeProvisioningDomains(config.AutoProvisionAllowedDomains)
	config.AllowedExtraAudiences = sanitizeExtraAudiences(config.AllowedExtraAudiences, config.ClientID)
	return config
}

// sanitizeExtraAudiences trims and deduplicates the list, dropping blanks and
// the client ID itself. Case is kept: aud is compared exactly.
func sanitizeExtraAudiences(rawAudiences []string, clientID string) []string {
	var audiences []string
	for _, audience := range rawAudiences {
		audience = strings.TrimSpace(audience)
		if audience == "" || audience == clientID || slices.Contains(audiences, audience) {
			continue
		}
		audiences = append(audiences, audience)
	}
	return audiences
}

func sanitizeProvisioningDomains(rawDomains []string) []string {
	if len(rawDomains) == 0 {
		return nil
	}

	result := make([]string, 0, len(rawDomains))
	seen := make(map[string]struct{}, len(rawDomains))
	for _, rawDomain := range rawDomains {
		domain := normalizedProvisioningDomain(rawDomain)
		if domain == "" {
			continue
		}
		if _, exists := seen[domain]; exists {
			continue
		}
		seen[domain] = struct{}{}
		result = append(result, domain)
	}
	return result
}

func normalizedProvisioningDomain(rawDomain string) string {
	domain := strings.ToLower(strings.TrimSpace(rawDomain))
	domain = strings.TrimPrefix(domain, "@")
	return strings.TrimSpace(domain)
}

func isValidProvisioningDomain(rawDomain string) bool {
	domain := normalizedProvisioningDomain(rawDomain)
	if domain == "" || strings.Contains(domain, " ") || !strings.Contains(domain, ".") {
		return false
	}
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	return true
}

// sanitizeOIDCEndSessionEndpoint validates a provider-supplied
// `end_session_endpoint` from discovery metadata. The endpoint MUST be:
//   - absolute, HTTPS, no fragment;
//   - same origin (scheme + host + effective port) as the configured
//     issuer URL.
//
// The same-origin pin is critical: without it, a malicious or compromised
// discovery document could redirect the user's logout flow (including any
// `id_token_hint` carried in the URL) to an attacker-controlled host. The
// rest of the OIDC code assumes that whatever survives this function comes
// from the same authority that issued the ID token.
//
// When issuerURL is empty (constant-time discovery / tests / legacy callers
// that have no issuer to pin against), the function enforces the shape alone —
// HTTPS, no fragment, and a host that does not dial this machine — and returns
// the endpoint unchanged.
func sanitizeOIDCEndSessionEndpoint(rawEndpoint string, issuerURL string) string {
	endpoint := strings.TrimSpace(rawEndpoint)
	if endpoint == "" {
		return ""
	}

	parsed, err := url.Parse(endpoint)
	if err != nil || !parsed.IsAbs() {
		return ""
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Fragment != "" || HostDialsThisMachine(parsed.Hostname()) {
		return ""
	}

	issuer := strings.TrimSpace(issuerURL)
	if issuer == "" {
		return parsed.String()
	}
	parsedIssuer, err := url.Parse(issuer)
	if err != nil || !parsedIssuer.IsAbs() {
		return ""
	}
	if !sameOriginURL(parsed, parsedIssuer) {
		return ""
	}
	return parsed.String()
}

// sanitizeOIDCUserInfoEndpoint pins the discovery-supplied userinfo_endpoint to
// the issuer origin. The endpoint survives only when it is an absolute https URL
// with no fragment on the same origin (scheme + host + effective port) as the
// configured issuer, whose host does not dial this machine; anything else,
// including an issuer that does not parse, yields the empty string. A UserInfo
// request carries the access token, so an endpoint on another origin would hand
// that token to whoever serves it.
//
// The value is parsed exactly as discovery supplied it, without trimming:
// go-oidc's Provider.UserInfo requests that same string, so the pin judges the
// URL that is actually dialed.
func sanitizeOIDCUserInfoEndpoint(rawEndpoint string, issuerURL string) string {
	if rawEndpoint == "" {
		return ""
	}
	parsed, err := url.Parse(rawEndpoint)
	if err != nil || !parsed.IsAbs() || !strings.EqualFold(parsed.Scheme, "https") || parsed.Fragment != "" {
		return ""
	}
	if !OnIssuerOrigin(parsed, issuerURL) {
		return ""
	}
	return parsed.String()
}

// validateDiscoveredJWKSURI pins the discovery-supplied jwks_uri to the issuer
// origin. An empty jwks_uri is left for go-oidc to reject during verification
// (there are no keys to fetch); a non-empty one must be an absolute https URL on
// the same origin (scheme + host + effective port) as the configured issuer.
// This is the SSRF companion to sanitizeOIDCEndSessionEndpoint.
func validateDiscoveredJWKSURI(jwksURI string, issuerURL string) error {
	uri := strings.TrimSpace(jwksURI)
	if uri == "" {
		return nil
	}
	parsed, err := url.Parse(uri)
	if err != nil || !parsed.IsAbs() || !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("oidc jwks_uri must be an absolute https URL")
	}
	parsedIssuer, err := url.Parse(strings.TrimSpace(issuerURL))
	if err != nil || !parsedIssuer.IsAbs() {
		return errors.New("oidc issuer URL is invalid")
	}
	if !sameOriginURL(parsed, parsedIssuer) {
		return errors.New("oidc jwks_uri origin must match the issuer origin")
	}
	return nil
}

// validateDiscoveredTokenEndpoint pins the discovery-supplied token_endpoint
// to the issuer origin. An empty endpoint is left for the oauth2 exchange to
// reject (there is nowhere to send the code); a non-empty one must be an
// absolute https URL on the same origin (scheme + host + effective port) as
// the configured issuer. This is the SSRF companion to
// validateDiscoveredJWKSURI for the server-side POST that carries the client
// secret and authorization code.
func validateDiscoveredTokenEndpoint(tokenEndpoint string, issuerURL string) error {
	endpoint := strings.TrimSpace(tokenEndpoint)
	if endpoint == "" {
		return nil
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || !parsed.IsAbs() || !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("oidc token_endpoint must be an absolute https URL")
	}
	parsedIssuer, err := url.Parse(strings.TrimSpace(issuerURL))
	if err != nil || !parsedIssuer.IsAbs() {
		return errors.New("oidc issuer URL is invalid")
	}
	if !sameOriginURL(parsed, parsedIssuer) {
		return errors.New("oidc token_endpoint origin must match the issuer origin")
	}
	return nil
}

// validateDiscoveredAuthorizationEndpoint pins the discovery-supplied
// authorization_endpoint to the issuer origin, exactly as jwks_uri and
// token_endpoint are pinned: an absolute https URL on the same origin (scheme +
// host + effective port) as the configured issuer, whose host does not dial
// this machine. An empty endpoint is refused here rather than deferred to the
// flow, unlike the siblings above: oauth2.Config.AuthCodeURL never validates
// Endpoint.AuthURL, so an empty one composes the relative
// "?client_id=…&state=…" and sends the owner back into ovumcy carrying state
// and nonce instead of failing the sign-in.
func validateDiscoveredAuthorizationEndpoint(authorizationEndpoint string, issuerURL string) error {
	endpoint := strings.TrimSpace(authorizationEndpoint)
	parsed, err := url.Parse(endpoint)
	if err != nil || !parsed.IsAbs() || !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("oidc authorization_endpoint must be an absolute https URL")
	}
	if HostDialsThisMachine(parsed.Hostname()) {
		return errors.New("oidc authorization_endpoint must name a remote host")
	}
	parsedIssuer, err := url.Parse(strings.TrimSpace(issuerURL))
	if err != nil || !parsedIssuer.IsAbs() {
		return errors.New("oidc issuer URL is invalid")
	}
	if !sameOriginURL(parsed, parsedIssuer) {
		return errors.New("oidc authorization_endpoint origin must match the issuer origin")
	}
	return nil
}

// OnIssuerOrigin reports whether endpoint sits on the configured issuer's
// origin (scheme + host + effective port) — the same comparison every
// discovered endpoint is pinned with. It exists for state read back from
// storage after discovery has already run, such as the provider-logout
// end-session URL. An issuer that does not parse as an absolute URL pins
// nothing, so no endpoint is on its origin.
func OnIssuerOrigin(endpoint *url.URL, issuerURL string) bool {
	parsedIssuer, err := url.Parse(strings.TrimSpace(issuerURL))
	if err != nil || !parsedIssuer.IsAbs() {
		return false
	}
	return sameOriginURL(endpoint, parsedIssuer)
}

func validateOIDCCABundle(path string) error {
	content, err := readOIDCCABundle(path)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if ok := pool.AppendCertsFromPEM(content); !ok {
		return errors.New("OIDC_CA_FILE must contain at least one PEM certificate")
	}
	return nil
}

func readOIDCCABundle(path string) ([]byte, error) {
	return ReadBoundedRegularFile(path, "OIDC_CA_FILE", maxOIDCCABundleBytes)
}

func newOIDCHTTPClient(config OIDCConfig) *http.Client {
	transport, _ := http.DefaultTransport.(*http.Transport)
	if transport == nil {
		transport = &http.Transport{}
	} else {
		transport = transport.Clone()
	}

	if config.CAFile != "" {
		if bundle, err := readOIDCCABundle(config.CAFile); err == nil {
			roots, poolErr := x509.SystemCertPool()
			if poolErr != nil || roots == nil {
				roots = x509.NewCertPool()
			}
			if roots.AppendCertsFromPEM(bundle) {
				transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
			}
		}
	}
	transport.MaxResponseHeaderBytes = oidcResponseHeaderLimit

	return &http.Client{
		Timeout:       defaultOIDCHTTPTimeout,
		Transport:     &oidcBoundedBodyTransport{base: transport, limit: oidcResponseBodyLimit},
		CheckRedirect: oidcRedirectPolicy(config.IssuerURL),
	}
}

// oidcRedirectPolicy is the CheckRedirect policy for the OIDC HTTP client.
// Every outbound OIDC request (discovery, JWKS fetch, code exchange, UserInfo)
// starts at a URL that is origin-pinned to the configured issuer; this extends
// the same pin to HTTP redirects, so a redirecting response cannot steer a
// request — or the client secret and authorization code the exchange carries,
// or the access token UserInfo carries — off the issuer origin after the
// initial URL validation passed
// (SSRF via redirect). Same-origin redirects (an IdP normalizing its
// discovery path) follow normally; the stdlib ten-hop cap is re-applied
// because installing a custom CheckRedirect replaces the default that
// enforced it.
func oidcRedirectPolicy(issuerURL string) func(req *http.Request, via []*http.Request) error {
	parsedIssuer, err := url.Parse(strings.TrimSpace(issuerURL))
	issuerPinnable := err == nil && parsedIssuer.IsAbs()
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("oidc http request stopped after 10 redirects")
		}
		if !issuerPinnable {
			return errors.New("oidc http redirect refused: issuer URL is not pinnable")
		}
		if !sameOriginURL(req.URL, parsedIssuer) {
			return errors.New("oidc http redirect left the issuer origin")
		}
		return nil
	}
}

// HostDialsThisMachine reports whether a URL host resolves to the machine doing
// the dialing rather than to a named peer: an empty host (`https://:8443`) and
// the unspecified addresses `0.0.0.0` / `[::]` all do. An OIDC endpoint of that
// shape parses as a valid absolute https URL, so nothing but this check stops
// the client secret and authorization code from being posted to whatever
// listens locally on that port. Loopback literals are deliberately not included:
// a self-hosted issuer on 127.0.0.1 is a supported deployment, as is one on a
// LAN address — so this is NOT an SSRF egress gate and must not be reused as
// one. The gate that refuses private and link-local destinations outright is
// `internal/services/webhook_delivery.go`.
//
// A host holding any non-ASCII byte is refused as well, because what it dials
// is decided by a mapping this check does not run: Go's HTTP transport passes
// the host through IDNA lookup mapping before dialing, and so does a browser, so
// the full-width `０.０.０.０` is dialed as `0.0.0.0`. An internationalized
// deployment spells its host in the ASCII (`xn--`) form, which is what those
// mappings produce anyway.
func HostDialsThisMachine(host string) bool {
	if host == "" {
		return true
	}
	if hostHasNonASCII(host) {
		return true
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		// Go parses only canonical dotted-quad literals, but a resolver with
		// inet_aton semantics reads `0`, `0.1`, `00.0.0.0` and `0x0` as addresses
		// in 0.0.0.0/8 — the very block below. No registered hostname is written
		// that way (a top-level label is never a number), so refusing every
		// numeric spelling Go cannot parse costs no deployment and leaves no
		// spelling of this block for a platform resolver to accept behind the
		// check.
		return isNumericAddressSpelling(host)
	}
	// A zone identifier (`https://[::%25eth0]`) is not part of the address the
	// dialer resolves, and an IPv4-mapped form is the same address wearing a v6
	// shape: strip both before classifying, or either spelling walks past this.
	address = address.WithZone("").Unmap()
	if address.IsUnspecified() {
		return true
	}
	// Every IPv4 address whose first octet is zero — RFC 1122 "this network",
	// 0.0.0.0/8 — is refused, not only the 0.0.0.0 that IsUnspecified matches.
	// Only 0.0.0.0 itself is the address a connect() is known to map to the
	// local host; the rest of the block is refused because it is not a valid
	// destination for any peer, so no working issuer names one and no spelling
	// of the block is left to a platform stack's handling of it. The webhook
	// egress gate refuses the same prefix (`internal/services/webhook_delivery.go`).
	return address.Is4() && address.As4()[0] == 0
}

// isNumericAddressSpelling reports whether every dot-separated label of a host
// is a number in one of the bases inet_aton accepts — decimal, octal (a leading
// zero) or hex (`0x`) — so the host is an address in some spelling, canonical
// or not, and never a hostname. `192.168.001.010` lands here too: its
// octal-looking labels name a different address under inet_aton than they
// appear to, and an ambiguous numeric spelling is refused rather than guessed.
// The caller has already classified the empty host.
func isNumericAddressSpelling(host string) bool {
	for _, label := range strings.Split(host, ".") {
		digits, base := label, "0123456789"
		if len(label) >= 2 && label[0] == '0' && (label[1] == 'x' || label[1] == 'X') {
			digits, base = label[2:], "0123456789abcdefABCDEF"
		}
		for _, char := range digits {
			if !strings.ContainsRune(base, char) {
				return false
			}
		}
	}
	return true
}

func sameOriginURL(left *url.URL, right *url.URL) bool {
	if left == nil || right == nil {
		return false
	}
	// Two hosts that both dial this machine are not the same origin: an issuer
	// and an endpoint that both name no host would otherwise pin to each other.
	if HostDialsThisMachine(left.Hostname()) || HostDialsThisMachine(right.Hostname()) {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(left.Hostname(), right.Hostname()) &&
		effectivePort(left) == effectivePort(right)
}

// SameOriginURLString reports whether two absolute URLs share scheme, host and
// effective port. Unlike sameOriginURL it does not refuse loopback hosts: it
// answers "is this address first-party to that one", which holds for an
// instance served on localhost exactly as for one on a public name. A blank or
// relative operand is never the same origin as anything.
func SameOriginURLString(left string, right string) bool {
	leftURL, err := url.Parse(strings.TrimSpace(left))
	if err != nil || !leftURL.IsAbs() || leftURL.Hostname() == "" {
		return false
	}
	rightURL, err := url.Parse(strings.TrimSpace(right))
	if err != nil || !rightURL.IsAbs() || rightURL.Hostname() == "" {
		return false
	}
	return strings.EqualFold(leftURL.Scheme, rightURL.Scheme) &&
		strings.EqualFold(leftURL.Hostname(), rightURL.Hostname()) &&
		effectivePort(leftURL) == effectivePort(rightURL)
}

func effectivePort(value *url.URL) string {
	if value == nil {
		return ""
	}
	if port := value.Port(); port != "" {
		return port
	}
	switch strings.ToLower(strings.TrimSpace(value.Scheme)) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}
