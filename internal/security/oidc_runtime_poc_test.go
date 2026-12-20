package security

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
)

// newTestCAAndLeaf produces a fresh test CA and a leaf certificate
// signed by it that is valid for 127.0.0.1 / ::1 / localhost. This is
// the only way to get an x509 chain that ovumcy's `OIDC_CA_FILE` path
// will trust: httptest.NewTLSServer ships only a self-signed leaf with
// no CA basic-constraints, which fails verification because the leaf
// is not a CA.
func newTestCAAndLeaf(t *testing.T) (caPEM []byte, serverCert tls.Certificate) {
	t.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey (CA): %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ovumcy-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(2 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate (CA): %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("ParseCertificate (CA): %v", err)
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey (leaf): %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "ovumcy-test-mock-idp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(2 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
		DNSNames:     []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate (leaf): %v", err)
	}
	serverCert = tls.Certificate{
		Certificate: [][]byte{leafDER, caDER},
		PrivateKey:  leafKey,
	}
	return caPEM, serverCert
}

// These tests are the closest thing to a "Mock IdP runtime PoC" we can
// reasonably build inside a unit-test framework. Rather than spinning up
// ovumcy as a server, fronting it with a TLS reverse proxy, and driving a
// browser through the OIDC dance, we stand up a controlled OIDC provider
// via httptest.NewTLSServer and exercise the exact production code path
// (security.OIDCClient.loadProvider, the resulting *oidc.IDTokenVerifier)
// against malicious-by-construction discovery metadata and a forged ID
// token. The discovery + JWKS + token endpoints are real HTTP over real
// TLS; the assertions land directly on the hardened code from Sprint 1.
//
// Two contracts are pinned:
//
//   - Finding #1: sanitizeOIDCEndSessionEndpoint host-pins the
//     discovery-supplied logout endpoint to the configured issuer URL,
//     so a discovery document pointing at a different host is rejected
//     and the provider falls back to local-only logout.
//
//   - Finding #6: provider.Verifier is configured with an explicit
//     SupportedSigningAlgs allowlist (RS/ES/PS + EdDSA), so a token
//     forged with alg=HS256 using the JWKS public key as the HMAC
//     secret cannot pass verification — closing the classical
//     algorithm-confusion downgrade lane.
//
//     The HS256 and alg=none cases below are deliberately narrow: go-oidc
//     filters both out of its own supported-algorithm map, so they stay
//     rejected even with the allowlist unwired, and they pin the library's
//     floor rather than ovumcy's list. What ovumcy itself decides is pinned
//     by two separate tests — TestOIDCSupportedSigningAlgsAreAsymmetricOnly
//     on the list's contents, and
//     TestOIDC_RuntimePoC_VerifierUsesOvumcyAllowlistOverDiscoveredAlgs on
//     the fact that the list actually reaches provider.Verifier.

type mockOIDCProvider struct {
	server *httptest.Server

	privateKey *rsa.PrivateKey
	keyID      string

	// endSessionEndpoint controls what the malicious discovery document
	// advertises. Tests set this to the URL the audit cares about (same
	// origin / different origin / different port / etc.).
	endSessionEndpoint string

	// jwksURI overrides the advertised jwks_uri (default: same-origin
	// issuer+"/jwks"). Tests set it to a cross-origin value to exercise the
	// jwks_uri origin-pin rejection in loadProvider.
	jwksURI string

	// tokenEndpoint overrides the advertised token_endpoint (default:
	// same-origin issuer+"/token"). Tests set it to a cross-origin value to
	// exercise the token_endpoint origin-pin rejection in loadProvider.
	tokenEndpoint string

	// userInfoEndpoint overrides the advertised userinfo_endpoint (default:
	// same-origin issuer+"/userinfo"), and omitUserInfoEndpoint leaves the
	// member out of discovery altogether. Tests use them to exercise the
	// userinfo_endpoint origin pin in loadProvider.
	userInfoEndpoint     string
	omitUserInfoEndpoint bool

	// userInfoBody is what /userinfo answers: served as application/json, or,
	// with userInfoSigned, signed RS256 with the mock's key and served as
	// application/jwt. userInfoStatus, when set, replaces the 200 with that
	// status, and userInfoRedirectTo answers 302 to that URL instead. Every
	// request is counted in userInfoRequests and its Authorization header kept
	// in userInfoAuthorization.
	// userInfoSigner, when set, signs the application/jwt answer in place of
	// the mock (a key the issuer's JWKS does not hold), and
	// userInfoCorruptSignature changes one character inside the signature (not
	// the last, whose low bits are base64 padding and may decode unchanged).
	userInfoBody             map[string]any
	userInfoSigned           bool
	userInfoSigner           *mockOIDCProvider
	userInfoCorruptSignature bool
	userInfoStatus           int
	userInfoRedirectTo       string
	userInfoRequests         atomic.Int64
	userInfoAuthorization    atomic.Value

	// discoveryRedirectTo, when set, makes the canonical discovery path
	// answer 302 to this URL instead of serving the document. Tests use it
	// to exercise the redirect origin-pin on the OIDC HTTP client (a
	// same-origin target must be followed, a cross-origin one refused).
	discoveryRedirectTo string

	// signingAlgsSupported overrides the advertised
	// id_token_signing_alg_values_supported (default: RS256 only, which every
	// other test in the package relies on because it signs RS256). A test sets
	// it to an algorithm the id_token is NOT signed with to prove that the
	// verifier follows ovumcy's own allowlist and not the discovery document.
	signingAlgsSupported []string

	// discoveryRawBody, when set, is served verbatim in place of the composed
	// document, so a test can express JSON the map below cannot — a field of the
	// wrong type, or the same key twice.
	discoveryRawBody string

	// discoveryIssuer, when set, replaces the "issuer" member of the composed
	// document while every endpoint stays on this mock's origin, so a test can
	// present a discovery document naming an issuer other than the URL it was
	// fetched from.
	discoveryIssuer string

	// idToken, when set, makes the /token endpoint answer a successful OAuth2
	// token response carrying this signed id_token so the real ExchangeCode
	// path can be driven end-to-end. Left empty it keeps the historical 501
	// stub, so pre-existing tests that never exchange a code are unaffected.
	idToken string
	// omitIDToken answers the token request with a well-formed response that
	// carries no id_token at all.
	omitIDToken bool

	// discoveryPadding, jwksPadding and tokenPadding add a filler member of
	// that many bytes to the respective response while keeping it a valid
	// document, and discoveryHeaderPadding adds a response header of that many
	// bytes to discovery: the response-size caps on the OIDC HTTP client are
	// driven through them. A padded token response is form-encoded, the one
	// shape oauth2's own 1 MiB truncation still parses.
	discoveryPadding       int
	discoveryHeaderPadding int
	jwksPadding            int
	tokenPadding           int

	// countedOnIssuer answers and counts every request under /counted/ on the
	// issuer origin. It is the same counter a foreign origin runs in
	// oidc_foreign_origin_no_request_test.go, mounted here so a test can show
	// that a fetch pointed at the issuer origin does arrive.
	countedOnIssuer *originRequestCounter

	// issuer is the URL returned in discovery and in JWT iss claims.
	// httptest.NewTLSServer assigns it at startup.
	issuer string
}

func newMockOIDCProvider(t *testing.T) (*mockOIDCProvider, []byte) {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	mock := &mockOIDCProvider{privateKey: priv, keyID: "test-key-1", countedOnIssuer: &originRequestCounter{}}

	mux := http.NewServeMux()
	mux.Handle("/counted/", mock.countedOnIssuer)
	mux.HandleFunc("/.well-known/openid-configuration", mock.serveDiscovery)
	mux.HandleFunc("/alt-discovery", mock.serveDiscoveryDocument)
	mux.HandleFunc("/jwks", mock.serveJWKS)
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "authorize stub: PoC tests do not drive the browser flow", http.StatusNotImplemented)
	})
	mux.HandleFunc("/token", mock.serveToken)
	mux.HandleFunc("/userinfo", mock.serveUserInfo)

	caPEM, serverCert := newTestCAAndLeaf(t)
	server := httptest.NewUnstartedServer(mux)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{serverCert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	mock.server = server
	mock.issuer = mock.server.URL

	t.Cleanup(mock.server.Close)
	return mock, caPEM
}

func (m *mockOIDCProvider) serveDiscovery(w http.ResponseWriter, r *http.Request) {
	if m.discoveryRedirectTo != "" {
		http.Redirect(w, r, m.discoveryRedirectTo, http.StatusFound)
		return
	}
	m.serveDiscoveryDocument(w, r)
}

func (m *mockOIDCProvider) serveDiscoveryDocument(w http.ResponseWriter, r *http.Request) {
	if m.discoveryRawBody != "" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(m.discoveryRawBody))
		return
	}

	jwksURI := m.issuer + "/jwks"
	if m.jwksURI != "" {
		jwksURI = m.jwksURI
	}
	tokenEndpoint := m.issuer + "/token"
	if m.tokenEndpoint != "" {
		tokenEndpoint = m.tokenEndpoint
	}
	signingAlgs := []string{"RS256"}
	if len(m.signingAlgsSupported) > 0 {
		signingAlgs = m.signingAlgsSupported
	}
	issuer := m.issuer
	if m.discoveryIssuer != "" {
		issuer = m.discoveryIssuer
	}
	payload := map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                m.issuer + "/authorize",
		"token_endpoint":                        tokenEndpoint,
		"jwks_uri":                              jwksURI,
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": signingAlgs,
	}
	if m.endSessionEndpoint != "" {
		payload["end_session_endpoint"] = m.endSessionEndpoint
	}
	if !m.omitUserInfoEndpoint {
		userInfoEndpoint := m.issuer + "/userinfo"
		if m.userInfoEndpoint != "" {
			userInfoEndpoint = m.userInfoEndpoint
		}
		payload["userinfo_endpoint"] = userInfoEndpoint
	}
	if m.discoveryPadding > 0 {
		payload["x_padding"] = strings.Repeat("a", m.discoveryPadding)
	}
	if m.discoveryHeaderPadding > 0 {
		w.Header().Set("X-Padding", strings.Repeat("a", m.discoveryHeaderPadding))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

// serveToken answers the OAuth2 code-exchange POST. With no idToken configured
// it preserves the historical 501 stub (PoC tests that never exchange a code);
// once a test sets mock.idToken it returns a well-formed token response so the
// production ExchangeCode path can run against a real signed id_token.
func (m *mockOIDCProvider) serveToken(w http.ResponseWriter, r *http.Request) {
	if m.omitIDToken {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-access-token", "token_type": "Bearer", "expires_in": 3600})
		return
	}
	if m.idToken == "" {
		http.Error(w, "token stub: PoC tests do not exchange the code", http.StatusNotImplemented)
		return
	}
	if m.tokenPadding > 0 {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = w.Write([]byte(url.Values{
			"access_token": {"test-access-token"},
			"token_type":   {"Bearer"},
			"expires_in":   {"3600"},
			"id_token":     {m.idToken},
		}.Encode() + "&x_padding=" + strings.Repeat("a", m.tokenPadding)))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "test-access-token",
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     m.idToken,
	})
}

// serveUserInfo answers the UserInfo GET with userInfoBody, shaped by the
// userInfo* fields above.
func (m *mockOIDCProvider) serveUserInfo(w http.ResponseWriter, r *http.Request) {
	m.userInfoRequests.Add(1)
	m.userInfoAuthorization.Store(r.Header.Get("Authorization"))
	if m.userInfoRedirectTo != "" {
		http.Redirect(w, r, m.userInfoRedirectTo, http.StatusFound)
		return
	}
	if m.userInfoStatus != 0 {
		http.Error(w, "userinfo stub refusal", m.userInfoStatus)
		return
	}
	if m.userInfoSigned {
		signer := m
		if m.userInfoSigner != nil {
			signer = m.userInfoSigner
		}
		signed, err := signTestRS256IDToken(signer, jwt.MapClaims(m.userInfoBody))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if m.userInfoCorruptSignature {
			at := len(signed) - 10
			replacement := byte('A')
			if signed[at] == 'A' {
				replacement = 'B'
			}
			signed = signed[:at] + string(replacement) + signed[at+1:]
		}
		w.Header().Set("Content-Type", "application/jwt")
		_, _ = w.Write([]byte(signed))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(m.userInfoBody)
}

func (m *mockOIDCProvider) serveJWKS(w http.ResponseWriter, r *http.Request) {
	pub := m.privateKey.PublicKey
	nBytes := pub.N.Bytes()
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	payload := map[string]any{
		"keys": []any{
			map[string]any{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": m.keyID,
				"n":   base64.RawURLEncoding.EncodeToString(nBytes),
				"e":   base64.RawURLEncoding.EncodeToString(eBytes),
			},
		},
	}
	if m.jwksPadding > 0 {
		payload["x_padding"] = strings.Repeat("a", m.jwksPadding)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

// writeIssuerCAFile writes the test CA PEM that signed the mock IdP's
// leaf certificate to a temp file. ovumcy reads CA bundles through
// OIDC_CA_FILE / security.OIDCConfig.CAFile, so this is the natural
// integration point — exactly the same code path a self-hosted
// operator would use with a private IdP CA.
func writeIssuerCAFile(t *testing.T, caPEM []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "issuer-ca.pem")
	if err := os.WriteFile(path, caPEM, 0o600); err != nil {
		t.Fatalf("write CA bundle: %v", err)
	}
	return path
}

// TestOIDC_RuntimePoC_HostPinRejectsCrossOriginEndSessionEndpoint is the
// runtime contract for Finding #1: even a fully-valid discovery document
// served over real TLS by the configured issuer cannot trick Ovumcy into
// adopting a logout endpoint on a different host. The malicious endpoint
// satisfies every shape check (HTTPS, no fragment, absolute) — the only
// thing that catches it is the issuer host-pin added by sanitizeOIDCEnd
// SessionEndpoint(rawEndpoint, issuerURL).
func TestOIDC_RuntimePoC_HostPinRejectsCrossOriginEndSessionEndpoint(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	// Same-shape but different host — exactly the attacker payload the
	// audit cared about.
	mock.endSessionEndpoint = "https://attacker.example/logout?client=ovumcy"

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err != nil {
		t.Fatalf("loadProvider against mock IdP: %v", err)
	}
	if got := client.metadata.EndSessionEndpoint; got != "" {
		t.Fatalf("host-pin failed: malicious end_session_endpoint %q was accepted (got %q); the discovery document should have been stripped to fall back to local logout", mock.endSessionEndpoint, got)
	}
}

// TestOIDC_RuntimePoC_HostPinAcceptsSameOriginEndSessionEndpoint is the
// "happy path" companion to the test above. A legitimate IdP that
// publishes its logout endpoint on the same origin as its issuer must
// flow through, otherwise the host-pin would also break provider logout
// for normal deployments.
func TestOIDC_RuntimePoC_HostPinAcceptsSameOriginEndSessionEndpoint(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.endSessionEndpoint = mock.issuer + "/logout"

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err != nil {
		t.Fatalf("loadProvider against mock IdP: %v", err)
	}
	if got := client.metadata.EndSessionEndpoint; got != mock.endSessionEndpoint {
		t.Fatalf("same-origin end_session_endpoint should pass the host-pin; got %q, want %q", got, mock.endSessionEndpoint)
	}
}

// TestOIDC_RuntimePoC_JWKSOriginPinRejectsCrossOrigin is the runtime contract
// for the jwks_uri SSRF pin: a discovery document served over real TLS by the
// configured issuer cannot point the server-side key fetch at a different
// origin. loadProvider must refuse before the verifier ever fetches the JWKS.
func TestOIDC_RuntimePoC_JWKSOriginPinRejectsCrossOrigin(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.jwksURI = "https://attacker.example/jwks"

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err == nil {
		t.Fatal("jwks_uri origin pin failed: a cross-origin jwks_uri was accepted; loadProvider must refuse it")
	}
}

// TestOIDC_RuntimePoC_JWKSOriginPinAcceptsSameOrigin is the happy-path companion:
// the default same-origin jwks_uri must continue to load, otherwise the pin
// would break normal self-hosted providers (Keycloak / authentik / Authelia).
func TestOIDC_RuntimePoC_JWKSOriginPinAcceptsSameOrigin(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	// jwksURI left empty → defaults to the same-origin issuer+"/jwks".

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err != nil {
		t.Fatalf("same-origin jwks_uri must pass the pin: %v", err)
	}
}

// TestOIDC_RuntimePoC_TokenEndpointOriginPinRejectsCrossOrigin is the runtime
// contract for the token_endpoint SSRF pin: a discovery document served over
// real TLS by the configured issuer cannot point the server-side code
// exchange (which carries the client secret and authorization code) at a
// different origin. loadProvider must refuse before any exchange can run.
func TestOIDC_RuntimePoC_TokenEndpointOriginPinRejectsCrossOrigin(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.tokenEndpoint = "https://attacker.example/token"

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err == nil {
		t.Fatal("token_endpoint origin pin failed: a cross-origin token_endpoint was accepted; loadProvider must refuse it")
	}
}

// TestOIDC_RuntimePoC_DiscoveryRedirectCrossOriginRefused is the runtime
// contract for the redirect origin-pin on the OIDC HTTP client. The
// endpoints from discovery are origin-pinned as URLs, but without a
// CheckRedirect policy the HTTP requests themselves could still be steered
// off-origin by a redirecting response. A discovery fetch answered with a
// 302 to another host must fail closed — the policy refuses before any
// cross-origin request is sent.
func TestOIDC_RuntimePoC_DiscoveryRedirectCrossOriginRefused(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.discoveryRedirectTo = "https://attacker.example/.well-known/openid-configuration"

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err == nil {
		t.Fatal("redirect origin pin failed: a cross-origin discovery redirect was followed; loadProvider must refuse it")
	}
}

// TestOIDC_RuntimePoC_DiscoveryRedirectSameOriginFollowed is the happy-path
// companion: a same-origin redirect (an IdP normalizing its discovery path)
// must still be followed, otherwise the redirect pin would break legitimate
// deployments whose well-known path answers with a local redirect.
func TestOIDC_RuntimePoC_DiscoveryRedirectSameOriginFollowed(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.discoveryRedirectTo = mock.issuer + "/alt-discovery"

	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err != nil {
		t.Fatalf("same-origin discovery redirect must be followed: %v", err)
	}
}

// TestOIDC_RuntimePoC_AlgorithmConfusionRejected is the runtime contract
// for Finding #6: even when an attacker controls the upstream IdP's
// discovery + JWKS + token responses, they cannot trick the verifier
// into accepting a token signed with HS256 (using the JWKS RSA public
// key as the HMAC secret) — the classical algorithm-confusion downgrade
// path. The fix is the explicit SupportedSigningAlgs allowlist passed
// to provider.Verifier; this test forges exactly that token and
// asserts the verifier refuses to open it.
func TestOIDC_RuntimePoC_AlgorithmConfusionRejected(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	caFile := writeIssuerCAFile(t, caPEM)

	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	_, verifier, err := client.loadProvider(client.clientContext(context.Background()))
	if err != nil {
		t.Fatalf("loadProvider: %v", err)
	}

	// Forge an ID token with alg=HS256, using the marshaled RSA public
	// key as the symmetric secret. This is the textbook
	// algorithm-confusion payload.
	pubBytes := x509.MarshalPKCS1PublicKey(&mock.privateKey.PublicKey)
	hmacSecret := pubBytes

	claims := jwt.MapClaims{
		"iss":   mock.issuer,
		"sub":   "attacker",
		"aud":   "ovumcy",
		"exp":   time.Now().Add(time.Hour).Unix(),
		"iat":   time.Now().Unix(),
		"nonce": "any-nonce",
	}
	forged := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	forged.Header["kid"] = mock.keyID
	rawForged, err := forged.SignedString(hmacSecret)
	if err != nil {
		t.Fatalf("sign forged HS256 token: %v", err)
	}

	if _, err := verifier.Verify(context.Background(), rawForged); err == nil {
		t.Fatal("algorithm confusion succeeded: verifier accepted an HS256-forged token that was signed with the JWKS RSA public key as the HMAC secret. The SupportedSigningAlgs allowlist is not being applied.")
	}
	// Also assert that the verifier still accepts a properly signed RS256
	// token from the same mock IdP — otherwise the test would pass for
	// the wrong reason (a verifier that rejects everything).
	rs256, err := signTestRS256IDToken(mock, claims)
	if err != nil {
		t.Fatalf("sign RS256 control token: %v", err)
	}
	if _, err := verifier.Verify(context.Background(), rs256); err != nil {
		t.Fatalf("control RS256 token rejected by verifier (the allowlist is too strict): %v", err)
	}
}

// TestOIDC_RuntimePoC_AlgorithmNoneRejected is a companion contract:
// the historical alg=none lane (no signature at all) must also be
// rejected by the verifier. go-oidc has refused alg=none for years, but
// the explicit allowlist makes the contract test trivial — and if a
// future library swap silently re-enables it the test catches it.
func TestOIDC_RuntimePoC_AlgorithmNoneRejected(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	caFile := writeIssuerCAFile(t, caPEM)
	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})
	_, verifier, err := client.loadProvider(client.clientContext(context.Background()))
	if err != nil {
		t.Fatalf("loadProvider: %v", err)
	}

	// Hand-craft an unsigned JWT (alg=none).
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	body := fmt.Sprintf(`{"iss":%q,"sub":"attacker","aud":"ovumcy","exp":%d,"iat":%d,"nonce":"any"}`,
		mock.issuer, time.Now().Add(time.Hour).Unix(), time.Now().Unix())
	payload := base64.RawURLEncoding.EncodeToString([]byte(body))
	unsigned := header + "." + payload + "."

	if _, err := verifier.Verify(context.Background(), unsigned); err == nil {
		t.Fatal("verifier accepted an alg=none token; SupportedSigningAlgs allowlist must exclude it")
	}
}

// TestOIDCSupportedSigningAlgsAreAsymmetricOnly reads the contents of the
// allowlist ovumcy hands to provider.Verifier. Nothing else in internal/ does:
// the HS256 and alg=none PoCs above cannot observe this list, because go-oidc
// refuses both algorithms on its own account, so an edit that added "HS256" or
// "none" to oidcSupportedSigningAlgs would leave the whole package green while
// re-opening the algorithm-confusion lane at the ovumcy end. The assertion is
// written as a property (nothing symmetric, nothing unsigned) rather than a
// copy of the shipped slice, so adding another asymmetric algorithm needs no
// edit here and adding a symmetric one cannot be absorbed.
func TestOIDCSupportedSigningAlgsAreAsymmetricOnly(t *testing.T) {
	algs := oidcSupportedSigningAlgs()
	if len(algs) == 0 {
		t.Fatal("oidcSupportedSigningAlgs is empty: provider.Verifier would fall back to the algorithms advertised by the discovery document, leaving the IdP to decide which signatures ovumcy accepts")
	}
	for _, alg := range algs {
		switch {
		case strings.TrimSpace(alg) == "":
			t.Errorf("oidcSupportedSigningAlgs contains a blank algorithm %q", alg)
		case strings.EqualFold(strings.TrimSpace(alg), "none"):
			t.Errorf("oidcSupportedSigningAlgs contains %q: an unsigned ID token would be accepted", alg)
		case strings.HasPrefix(strings.ToUpper(strings.TrimSpace(alg)), "HS"):
			t.Errorf("oidcSupportedSigningAlgs contains the symmetric algorithm %q: a token forged with the JWKS public key as the HMAC secret would verify (algorithm confusion)", alg)
		}
	}
	if !slices.Contains(algs, oidc.RS256) {
		t.Errorf("oidcSupportedSigningAlgs does not contain %q; every mainstream IdP signs ID tokens with it, so dropping it breaks sign-in rather than hardening it (got %v)", oidc.RS256, algs)
	}
}

// TestOIDC_RuntimePoC_VerifierUsesOvumcyAllowlistOverDiscoveredAlgs is the
// case the HS256 and alg=none PoCs cannot be: it is red when the
// SupportedSigningAlgs allowlist is missing from the oidc.Config that
// loadProvider passes to provider.Verifier. go-oidc substitutes the
// discovery-advertised algorithm set whenever that field is left empty, so
// without the allowlist the upstream document — not ovumcy — decides which
// signatures the verifier will open.
//
// The mock advertises ES256 only while the ID token is signed RS256. With the
// allowlist wired in, ovumcy's own list wins and the RS256 token verifies;
// with it gone, the verifier is pinned to the advertised ES256 and refuses the
// control token. A token signed by a foreign RSA key is checked in the same
// test so a verifier that opened everything could not pass for the wrong
// reason.
func TestOIDC_RuntimePoC_VerifierUsesOvumcyAllowlistOverDiscoveredAlgs(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	// Diverge from the ID token's real algorithm: RS256 is signed below.
	mock.signingAlgsSupported = []string{"ES256"}
	caFile := writeIssuerCAFile(t, caPEM)

	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	_, verifier, err := client.loadProvider(client.clientContext(context.Background()))
	if err != nil {
		t.Fatalf("loadProvider: %v", err)
	}

	claims := jwt.MapClaims{
		"iss":   mock.issuer,
		"sub":   "subject",
		"aud":   "ovumcy",
		"exp":   time.Now().Add(time.Hour).Unix(),
		"iat":   time.Now().Unix(),
		"nonce": "any-nonce",
	}
	rs256, err := signTestRS256IDToken(mock, claims)
	if err != nil {
		t.Fatalf("sign RS256 control token: %v", err)
	}
	if _, err := verifier.Verify(context.Background(), rs256); err != nil {
		t.Fatalf("verifier refused a correctly signed RS256 ID token while the IdP advertised ES256 only: %v; ovumcy's SupportedSigningAlgs allowlist is not reaching provider.Verifier, so go-oidc fell back to the discovery-advertised algorithms", err)
	}

	// Wrong-reason guard: the verifier above must not be one that opens
	// anything. The same claims signed by a key the JWKS never published are
	// refused.
	foreignKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey (foreign signer): %v", err)
	}
	foreign := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	foreign.Header["kid"] = mock.keyID
	rawForeign, err := foreign.SignedString(foreignKey)
	if err != nil {
		t.Fatalf("sign foreign RS256 token: %v", err)
	}
	if _, err := verifier.Verify(context.Background(), rawForeign); err == nil {
		t.Fatal("verifier accepted an RS256 ID token signed by a key the mock IdP never published in its JWKS")
	}
}

// TestGoOIDCFallsBackToDiscoveredAlgsWithoutAnAllowlist pins the library
// behaviour that the test above borrows its power from, so a dependency bump
// cannot quietly restore the vacuity this file exists to remove.
//
// TestOIDC_RuntimePoC_VerifierUsesOvumcyAllowlistOverDiscoveredAlgs is red on
// a missing allowlist only because go-oidc, handed an oidc.Config with an
// empty SupportedSigningAlgs, substitutes the algorithms the discovery
// document advertised (Provider.newVerifier in oidc/verify.go — named by
// symbol, since a bump falsifies a line offset and not a name).
// The day that fallback becomes "default to RS256" or to a fixed asymmetric
// set, the RS256 control verifies with or without ovumcy's allowlist, and the
// discriminator goes green in both states while proving nothing. This test
// fails first, and it names the cause: the library stopped reading discovery.
//
// It builds the bare verifier deliberately — production never does — against a
// mock advertising ES256 only, and asserts the RS256 token is refused. The
// allowlisted verifier from the same provider accepts that same token, which
// is the anchor: the refusal is attributable to the empty config field, not to
// a malformed token.
func TestGoOIDCFallsBackToDiscoveredAlgsWithoutAnAllowlist(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	mock.signingAlgsSupported = []string{"ES256"}
	caFile := writeIssuerCAFile(t, caPEM)

	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})

	if _, _, err := client.loadProvider(client.clientContext(context.Background())); err != nil {
		t.Fatalf("loadProvider: %v", err)
	}

	rs256, err := signTestRS256IDToken(mock, jwt.MapClaims{
		"iss":   mock.issuer,
		"sub":   "subject",
		"aud":   "ovumcy",
		"exp":   time.Now().Add(time.Hour).Unix(),
		"iat":   time.Now().Unix(),
		"nonce": "any-nonce",
	})
	if err != nil {
		t.Fatalf("sign RS256 control token: %v", err)
	}

	bare := client.provider.Verifier(&oidc.Config{ClientID: "ovumcy"})
	if _, err := bare.Verify(context.Background(), rs256); err == nil {
		t.Fatal("go-oidc no longer restricts a verifier built without SupportedSigningAlgs to the discovery-advertised algorithms: an RS256 token verified against an IdP advertising ES256 only. TestOIDC_RuntimePoC_VerifierUsesOvumcyAllowlistOverDiscoveredAlgs depends on that fallback to detect a missing allowlist and is now vacuous — give it a different discriminator before trusting it again")
	}

	allowlisted := client.provider.Verifier(&oidc.Config{
		ClientID:             "ovumcy",
		SupportedSigningAlgs: oidcSupportedSigningAlgs(),
	})
	if _, err := allowlisted.Verify(context.Background(), rs256); err != nil {
		t.Fatalf("control: the same token must verify once ovumcy's allowlist is supplied, otherwise the refusal above says nothing about the fallback: %v", err)
	}
}

// signTestRS256IDToken signs a control token with the mock IdP's real
// RSA key so the algorithm-confusion test can assert positive behaviour
// on the safe path.
func signTestRS256IDToken(mock *mockOIDCProvider, claims jwt.MapClaims) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = mock.keyID
	return token.SignedString(mock.privateKey)
}

// Sanity helper: confirm that the mock IdP serves a valid discovery
// document. Useful if a future change to the test fixture breaks the
// happy-path tests and we need to bisect.
func TestOIDC_RuntimePoC_MockProviderReachable(t *testing.T) {
	mock, caPEM := newMockOIDCProvider(t)
	caFile := writeIssuerCAFile(t, caPEM)

	client := NewOIDCClient(OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.issuer,
		ClientID:     "ovumcy",
		ClientSecret: "test-secret",
		RedirectURL:  "https://ovumcy.example/auth/oidc/callback",
		CAFile:       caFile,
		LoginMode:    OIDCLoginModeHybrid,
		LogoutMode:   OIDCLogoutModeAuto,
	})
	oauthCfg, verifier, err := client.loadProvider(client.clientContext(context.Background()))
	if err != nil {
		t.Fatalf("loadProvider: %v", err)
	}
	if oauthCfg.Endpoint.AuthURL == "" {
		t.Fatal("mock provider did not surface an authorize endpoint")
	}
	if verifier == nil {
		t.Fatal("mock provider did not produce an ID token verifier")
	}
	if _, err := url.Parse(mock.issuer); err != nil {
		t.Fatalf("mock issuer URL malformed: %v", err)
	}
}

// Make sure the test helpers below compile even if the asn1 / pkix
// imports get tree-shaken; this is a no-op at runtime.
var _ = pkix.Name{}
