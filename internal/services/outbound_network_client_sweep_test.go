package services

import (
	"go/ast"
	"go/types"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"golang.org/x/tools/go/packages"
)

const outboundFixtureFile = "zz_outbound_client_fixture.go"

// outboundClientDeclarations are the only top-level declarations in non-test
// files under cmd/ and internal/ that build or drive a client able to reach
// another host, keyed "file#Declaration" ("file#Type.Method" for a method),
// each with the destination it reaches and who chose it. No destination is
// fixed by the project: each is the operator's configuration, an owner's own
// setting, or loopback; each value opens with "operator:" or "owner:". The
// same destinations are listed in SECURITY.md, "Outbound connections".
var outboundClientDeclarations = map[string]string{
	"internal/cli/healthcheck.go#probeHealthEndpoint":                             "operator: the instance's own /healthz and /readyz on its bind address, loopback when unspecified",
	"internal/db/postgres.go#openPostgresConnection":                              "operator: the PostgreSQL server at DATABASE_URL",
	"internal/testdb/postgres.go#pingPostgresDSN":                                 "operator: the test PostgreSQL the test run was given; the package is imported only by tests and never linked into the binary",
	"internal/security/oidc_http_limits.go#oidcBoundedBodyTransport":              "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc_http_limits.go#oidcBoundedBodyTransport.RoundTrip":    "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#OIDCClient":                                        "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#OIDCClient.AuthCodeURL":                            "operator: builds the redirect to the identity provider; the browser follows it, the server dials nothing",
	"internal/security/oidc.go#OIDCClient.ExchangeCode":                           "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#OIDCClient.UserInfoClaims":                         "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#OIDCClient.clientContext":                          "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#OIDCClient.loadProvider":                           "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#OIDCClient.loadUserInfoProvider":                   "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/security/oidc.go#newOIDCHTTPClient":                                 "operator: the identity provider at OIDC_ISSUER_URL (discovery, JWKS, token, userinfo); identity claims, no health data",
	"internal/services/webhook_delivery.go#NewWebhookDeliverer":                   "owner: the system resolver, asked only for the host of that owner's webhook URL",
	"internal/services/webhook_delivery.go#newWebhookHTTPClient":                  "owner: the webhook URL that owner saved; the reminder payload",
	"internal/services/webhook_delivery.go#webhookDeliveryClient":                 "owner: the webhook URL that owner saved; the reminder payload",
	"internal/services/webhook_delivery.go#webhookDeliveryClient.Deliver":         "owner: the webhook URL that owner saved; the reminder payload",
	"internal/services/webhook_notify_service.go#WebhookNotifyService.deliverOne": "owner: hands the deliverer that owner's saved webhook URL and the due reminder's payload",
	"internal/services/webhook_test_message.go#WebhookTestService.Send":           "owner: hands the deliverer that owner's saved webhook URL and the fixed test payload",
}

// outboundClientPackagePrefixes are module paths whose every subpackage counts
// as an outbound client package, so a token source or transport added in a
// subpackage the map above does not spell is still found.
var outboundClientPackagePrefixes = []string{"golang.org/x/oauth2/"}

// outboundClientObjects are the declarations that open a connection or carry
// a request to another host, by package path. A type listed here covers its
// methods too, so a client received without its type ever being spelled is
// still found where its Do or Dial is called. A nil set means the whole
// package.
var outboundClientObjects = map[string]map[string]bool{
	"net/http": {
		"Client": true, "Transport": true, "DefaultClient": true, "DefaultTransport": true,
		"Get": true, "Post": true, "Head": true, "PostForm": true,
		"NewRequest": true, "NewRequestWithContext": true, "RoundTripper": true,
	},
	"net/http/httputil": {"ReverseProxy": true, "NewSingleHostReverseProxy": true},
	"net": {
		"Dial": true, "DialTimeout": true, "DialTCP": true, "DialUDP": true, "DialIP": true, "DialUnix": true,
		"Dialer": true, "Resolver": true, "DefaultResolver": true,
		"LookupHost": true, "LookupIP": true, "LookupAddr": true, "LookupCNAME": true, "LookupMX": true,
		"LookupNS": true, "LookupTXT": true, "LookupSRV": true, "LookupPort": true, "LookupNetIP": true,
		"ResolveIPAddr": true, "ResolveTCPAddr": true, "ResolveUDPAddr": true,
	},
	"crypto/tls":                         {"Dial": true, "DialWithDialer": true, "Dialer": true},
	"net/smtp":                           nil,
	"github.com/gofiber/fiber/v3/client": nil,
	"github.com/gofiber/fiber/v3/middleware/proxy": nil,
	"golang.org/x/crypto/acme":                     nil,
	"golang.org/x/crypto/acme/autocert":            nil,
	"golang.org/x/net/http2":                       {"Transport": true, "ConfigureTransport": true, "ConfigureTransports": true},
	"golang.org/x/net/websocket":                   nil,
	"golang.org/x/net/proxy":                       nil,
	"log/syslog":                                   nil,
	"net/rpc":                                      nil,
	"github.com/valyala/fasthttp": {
		"Client": true, "HostClient": true, "PipelineClient": true, "LBClient": true, "TCPDialer": true,
		"Do": true, "DoTimeout": true, "DoDeadline": true, "DoRedirects": true,
		"Get": true, "GetTimeout": true, "GetDeadline": true, "Post": true,
		"Dial": true, "DialTimeout": true, "DialDualStack": true, "DialDualStackTimeout": true,
	},
	"golang.org/x/oauth2":               {"HTTPClient": true, "NewClient": true, "Config": true, "Transport": true},
	"github.com/coreos/go-oidc/v3/oidc": {"NewProvider": true, "ClientContext": true, "NewRemoteKeySet": true, "Provider": true, "RemoteKeySet": true, "ProviderConfig": true, "IDTokenVerifier": true},
	"database/sql":                      {"Open": true, "OpenDB": true},
	"gorm.io/driver/postgres":           {"Open": true, "New": true, "Dialector": true, "Config": true},
	"github.com/jackc/pgx/v5":           {"Connect": true, "ConnectConfig": true, "ConnConfig": true},
	"github.com/jackc/pgx/v5/pgxpool":   nil,
	"github.com/jackc/pgx/v5/pgconn":    {"Connect": true, "ConnectConfig": true, "DialFunc": true},
	"github.com/jackc/pgx/v5/stdlib":    {"OpenDB": true, "GetDefaultDriver": true},
	// The project's own delivery seam: a caller of Deliver chooses what leaves
	// and where to, so each caller is a named declaration too. Keyed
	// "Type.Method", the interface method and the concrete one alike.
	"github.com/ovumcy/ovumcy-web/internal/services": {"WebhookDeliverer.Deliver": true, "webhookDeliveryClient.Deliver": true},
}

// isOutboundClientObject reports whether object is one of outboundClientObjects
// or a method of a type listed there.
func isOutboundClientObject(object types.Object) bool {
	if object == nil || object.Pkg() == nil {
		return false
	}
	path := object.Pkg().Path()
	for _, prefix := range outboundClientPackagePrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	names, listed := outboundClientObjects[path]
	if !listed {
		return false
	}
	if names == nil {
		return true
	}
	if function, ok := object.(*types.Func); ok && function.Signature().Recv() != nil {
		receiver := function.Signature().Recv().Type()
		if pointer, ok := receiver.(*types.Pointer); ok {
			receiver = pointer.Elem()
		}
		named, ok := receiver.(*types.Named)
		return ok && (names[named.Obj().Name()] || names[named.Obj().Name()+"."+function.Name()])
	}
	return names[object.Name()]
}

// declarationUnits splits a top-level declaration into the units the
// allowlist keys: a function or method whole, and each spec of a var, const or
// type group on its own, so a client added to a listed group is still new.
func declarationUnits(declaration ast.Decl) map[string]ast.Node {
	group, ok := declaration.(*ast.GenDecl)
	if !ok {
		return map[string]ast.Node{declarationName(declaration): declaration}
	}
	units := map[string]ast.Node{}
	for _, spec := range group.Specs {
		switch named := spec.(type) {
		case *ast.ValueSpec:
			for _, name := range named.Names {
				units[name.Name] = named
			}
		case *ast.TypeSpec:
			units[named.Name.Name] = named
		default:
			units["a package-level declaration"] = spec
		}
	}
	return units
}

// declarationName names a function declaration: the function, or Type.Method
// for a method.
func declarationName(declaration ast.Decl) string {
	switch typed := declaration.(type) {
	case *ast.FuncDecl:
		if typed.Recv == nil || len(typed.Recv.List) == 0 {
			return typed.Name.Name
		}
		receiver := typed.Recv.List[0].Type
		if star, ok := receiver.(*ast.StarExpr); ok {
			receiver = star.X
		}
		if indexed, ok := receiver.(*ast.IndexExpr); ok {
			receiver = indexed.X
		}
		if indexed, ok := receiver.(*ast.IndexListExpr); ok {
			receiver = indexed.X
		}
		if ident, ok := receiver.(*ast.Ident); ok {
			return ident.Name + "." + typed.Name.Name
		}
		return typed.Name.Name
	}
	return "a package-level declaration"
}

type outboundClientUse struct {
	file      string
	at        string
	object    string
	enclosing string
}

// findOutboundClientUses returns every identifier in the loaded syntax that
// resolves to an outbound client declaration, with the top-level declaration
// it sits in.
func findOutboundClientUses(loaded []*packages.Package) []outboundClientUse {
	var uses []outboundClientUse
	for _, pkg := range loaded {
		for _, file := range pkg.Syntax {
			path := filepath.Clean(pkg.Fset.Position(file.Package).Filename)
			for _, declaration := range file.Decls {
				for enclosing, unit := range declarationUnits(declaration) {
					ast.Inspect(unit, func(node ast.Node) bool {
						ident, ok := node.(*ast.Ident)
						if !ok {
							return true
						}
						if object := pkg.TypesInfo.Uses[ident]; isOutboundClientObject(object) {
							uses = append(uses, outboundClientUse{
								file:      path,
								at:        pkg.Fset.Position(ident.Pos()).String(),
								object:    object.Pkg().Path() + "." + object.Name(),
								enclosing: enclosing,
							})
						}
						return true
					})
				}
			}
		}
	}
	return uses
}

// TestOutboundNetworkClientsAreAClosedSet holds SECURITY.md's egress claim on
// the side the code controls: every top-level declaration under cmd/ and
// internal/ that builds or drives an outbound client is named above with the
// destination it reaches, and every named declaration still does. A new one
// means a new path out of the instance, which the policy has to name before
// this list does.
func TestOutboundNetworkClientsAreAClosedSet(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}
	found := map[string]string{}
	for _, use := range findOutboundClientUses(withoutEmailGuardFixtures(loadEmailGuardTree(t))) {
		relative, err := filepath.Rel(root, use.file)
		if err != nil {
			t.Fatalf("relativize %s: %v", use.file, err)
		}
		relative = filepath.ToSlash(relative)
		if !strings.HasPrefix(relative, "cmd/") && !strings.HasPrefix(relative, "internal/") {
			continue
		}
		key := relative + "#" + use.enclosing
		if _, seen := found[key]; !seen {
			found[key] = use.object + " at " + use.at
		}
	}
	for _, key := range sortedKeys(found) {
		if _, ok := outboundClientDeclarations[key]; !ok {
			t.Errorf("%s builds or drives an outbound client (%s) and is not a named egress declaration: name its destination in SECURITY.md and here", key, found[key])
		}
	}
	for _, key := range sortedKeys(outboundClientDeclarations) {
		destination := outboundClientDeclarations[key]
		if !strings.HasPrefix(destination, "operator: ") && !strings.HasPrefix(destination, "owner: ") {
			t.Errorf("named egress declaration %s must say who chose its destination (\"operator: ...\" or \"owner: ...\"), got %q", key, destination)
		}
		if _, ok := found[key]; !ok {
			t.Errorf("named egress declaration %s no longer builds or drives an outbound client: drop the entry", key)
		}
	}
}

// TestOutboundClientScanClassifiesItsOwnFixtures proves the detector on each
// shape it claims, overlaid into internal/services and type-checked there, and
// on a bystander that only uses net/http's and net's constants and parsers.
func TestOutboundClientScanClassifiesItsOwnFixtures(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}
	fixture := filepath.Join(root, "internal", "services", outboundFixtureFile)
	loaded, err := testpackages.Load(&packages.Config{
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Dir:     root,
		Overlay: map[string][]byte{fixture: []byte(outboundClientFixtureSource)},
	}, "./internal/services")
	if err != nil {
		t.Fatalf("load the fixture package: %v", err)
	}
	for _, pkg := range loaded {
		for _, packageError := range pkg.Errors {
			t.Fatalf("%s does not type-check: %v", pkg.PkgPath, packageError)
		}
	}

	found := map[string]bool{}
	for _, use := range findOutboundClientUses(loaded) {
		if use.file == fixture {
			found[use.enclosing] = true
		}
	}
	for _, name := range []string{
		"outboundFixturePackageGet", "outboundFixtureClientLiteral", "outboundFixtureDefaultClient",
		"outboundFixtureTransportLiteral", "outboundFixtureDialer", "outboundFixtureDial",
		"outboundFixtureResolver", "outboundFixtureSMTP", "outboundFixtureOAuthClient",
		"outboundFixtureOIDCProvider", "outboundFixtureFasthttp", "outboundFixtureClientMethodOnly",
		"outboundFixtureTLSDial", "outboundFixturePostgres", "outboundFixtureGroupClient",
		"outboundFixtureDeliverCaller", "outboundFixtureOAuthSubpackage",
	} {
		if !found[name] {
			t.Errorf("the scan missed %s (found %v)", name, sortedKeys(found))
		}
	}
	if found["outboundFixtureGroupFirst"] {
		t.Error("outboundFixtureGroupFirst shares a var group with a client but holds none; the group must be keyed per name")
	}
	if found["outboundFixtureBystander"] {
		t.Error("outboundFixtureBystander only uses status codes, method names, ParseIP and GenerateVerifier; it reaches no host and must not count")
	}
}

const outboundClientFixtureSource = `package services

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/smtp"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/valyala/fasthttp"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
	"gorm.io/driver/postgres"
)

func outboundFixtureDeliverCaller(ctx context.Context, deliverer WebhookDeliverer) {
	_ = deliverer.Deliver(ctx, "https://example.invalid", WebhookPayload{})
}

func outboundFixtureOAuthSubpackage(ctx context.Context) any { return (&jwt.Config{}).Client(ctx) }

func outboundFixturePackageGet() { _, _ = http.Get("https://example.invalid") }

func outboundFixtureClientLiteral() any { return &http.Client{} }

func outboundFixtureDefaultClient() any { return http.DefaultClient }

func outboundFixtureTransportLiteral() any { return &http.Transport{} }

func outboundFixtureDialer() any { return &net.Dialer{} }

func outboundFixtureDial() { _, _ = net.Dial("tcp", "example.invalid:80") }

func outboundFixtureResolver(ctx context.Context) { _, _ = net.DefaultResolver.LookupHost(ctx, "example.invalid") }

func outboundFixtureSMTP() { _ = smtp.SendMail("example.invalid:25", nil, "", nil, nil) }

func outboundFixtureOAuthClient(ctx context.Context) any { return oauth2.NewClient(ctx, nil) }

func outboundFixtureOIDCProvider(ctx context.Context) { _, _ = oidc.NewProvider(ctx, "https://example.invalid") }

func outboundFixtureFasthttp() { _, _, _ = fasthttp.Get(nil, "https://example.invalid") }

func outboundFixtureTLSDial() { _, _ = tls.Dial("tcp", "example.invalid:443", nil) }

func outboundFixturePostgres() any { return postgres.Open("postgres://example.invalid/db") }

var (
	outboundFixtureGroupFirst  = 1
	outboundFixtureGroupClient = &http.Client{}
)

func outboundFixtureClientSource() *http.Client { return nil }

func outboundFixtureClientMethodOnly() {
	client := outboundFixtureClientSource()
	_, _ = client.Do(nil)
}

func outboundFixtureBystander() (int, string, net.IP, string) {
	return http.StatusOK, http.MethodPost, net.ParseIP("127.0.0.1"), oauth2.GenerateVerifier()
}
`
