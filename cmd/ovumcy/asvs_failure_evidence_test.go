package main

import (
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

var terminalColor = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// storageFaultCanary stands for what a driver error can carry: a statement, a
// table, a file path. No answer may contain it.
const storageFaultCanary = "SELECT canary_column FROM canary_table: /canary/path/ovumcy.db"

// storageFault breaks the storage under the production app on demand.
type storageFault struct {
	// reads breaks every read past the session check, by an error or a panic.
	reads func(tx *gorm.DB)
	// failWrite breaks the nth write from the moment it is set; 0 breaks none.
	failWrite, writes int
	fired             bool
}

func (fault *storageFault) armWrite(nth int) {
	fault.failWrite, fault.writes, fault.fired = nth, 0, false
}

func (fault *storageFault) armReads(broken func(tx *gorm.DB)) {
	fault.reads, fault.fired = broken, false
}

func failStorage(tx *gorm.DB) { _ = tx.AddError(errors.New(storageFaultCanary)) }

func panicInStorage(*gorm.DB) { panic(storageFaultCanary) }

func injectStorageFault(t *testing.T, database *gorm.DB) *storageFault {
	t.Helper()
	fault := &storageFault{}
	onRead := func(tx *gorm.DB) {
		// The session check reads these two; failing it would test nothing else.
		if fault.reads == nil || tx.Statement.Table == "users" || tx.Statement.Table == "auth_sessions" {
			return
		}
		fault.fired = true
		fault.reads(tx)
	}
	onWrite := func(tx *gorm.DB) {
		// Two updates may fail without the change that triggers them. The derived
		// luteal length is computed again at the next save and the next boot. The
		// mark on a replaced session's record comes after the version bump that
		// ended the session.
		values, _ := tx.Statement.Dest.(map[string]any)
		_, derived := values["luteal_phase"]
		_, ended := values["revoked_at"]
		if fault.failWrite == 0 || len(values) == 1 && (derived || ended && tx.Statement.Table == "auth_sessions") {
			return
		}
		if fault.writes++; fault.writes == fault.failWrite {
			fault.fired = true
			failStorage(tx)
		}
	}
	onDelete := func(tx *gorm.DB) {
		// Expired sessions are swept in passing, and no check accepts one.
		if tx.Statement.Table != "auth_sessions" {
			onWrite(tx)
		}
	}
	callbacks := database.Callback()
	for name, err := range map[string]error{
		"query":  callbacks.Query().Before("gorm:query").Register("test:read_fault", onRead),
		"row":    callbacks.Row().Before("gorm:row").Register("test:read_fault", onRead),
		"create": callbacks.Create().Before("gorm:create").Register("test:write_fault", onWrite),
		"update": callbacks.Update().Before("gorm:update").Register("test:write_fault", onWrite),
		"delete": callbacks.Delete().Before("gorm:delete").Register("test:write_fault", onDelete),
		"raw":    callbacks.Raw().Before("gorm:raw").Register("test:write_fault", onWrite),
	} {
		if err != nil {
			t.Fatalf("register the %s fault: %v", name, err)
		}
	}
	return fault
}

// failureTestApp is the production app for one signed-in owner, its storage
// breakable and its request log captured.
type failureTestApp struct {
	t                *testing.T
	app              *fiber.App
	database         *gorm.DB
	fault            *storageFault
	requestLog       *syncBuffer
	cookies, csrfKey string
}

func newFailureTestApp(t *testing.T) *failureTestApp {
	t.Helper()
	originalWriter, originalStream := log.Writer(), logger.ConfigDefault.Stream
	log.SetOutput(io.Discard)
	requestLog := newSyncBuffer()
	logger.ConfigDefault.Stream = requestLog
	t.Cleanup(func() {
		log.SetOutput(originalWriter)
		logger.ConfigDefault.Stream = originalStream
	})

	handler, database := newRateLimitTestHandlerAndDB(t)
	app := newFiberApp(runtimeConfig{
		Location:        time.UTC,
		DefaultLanguage: "en",
		RateLimits:      uniformRateLimits(t, 100000, time.Minute),
	}, handler)
	auth := loginOnProductionStack(t, app, database, "failure-evidence@example.com")
	csrfKey, csrfCookie := issueCSRFFormCredentials(t, app)
	return &failureTestApp{
		t: t, app: app, database: database, fault: injectStorageFault(t, database),
		requestLog: requestLog, cookies: auth + "; " + csrfCookie, csrfKey: csrfKey,
	}
}

func (test *failureTestApp) do(method, path, body string) (int, string) {
	test.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Cookie", test.cookies)
	request.Header.Set("X-CSRF-Token", test.csrfKey)
	response, err := test.app.Test(request, testConfigNoTimeout)
	if err != nil {
		test.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, string(mustReadAll(test.t, response))
}

func (test *failureTestApp) requireNothingInternal(request, body string) {
	test.t.Helper()
	for _, internal := range []string{"canary", "goroutine ", ".go:", "gorm", "sqlite"} {
		if strings.Contains(strings.ToLower(body), internal) {
			test.t.Errorf("%s: the answer to a storage failure contains %q: %.300s", request, internal, body)
		}
	}
}

// storedRows renders every row of every table.
func (test *failureTestApp) storedRows() string {
	test.t.Helper()
	var tables []string
	if err := test.database.Raw("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name").Scan(&tables).Error; err != nil {
		test.t.Fatalf("list the tables: %v", err)
	}
	var dump strings.Builder
	for _, table := range tables {
		var rows []map[string]any
		if err := test.database.Raw("SELECT * FROM " + table).Scan(&rows).Error; err != nil {
			test.t.Fatalf("read %s: %v", table, err)
		}
		for _, row := range rows {
			line, err := json.Marshal(row)
			if err != nil {
				test.t.Fatalf("render a row of %s: %v", table, err)
			}
			fmt.Fprintf(&dump, "%s %s\n", table, line)
		}
	}
	return dump.String()
}

// ASVS V16.5.1, V16.5.3, V16.3.4: whether the storage answers with an error or a
// handler panics on it, every page and API read is refused with a generic 5xx,
// the request log holds a line with that status, and the next request is served.
func TestASVS_V16_5_1_AStorageFailureIsRefusedGenericallyAndLogged(t *testing.T) {
	test := newFailureTestApp(t)
	var paths []string
	for _, route := range test.app.GetRoutes(true) {
		if route.Method == http.MethodGet && !strings.ContainsAny(route.Path, ":*") {
			paths = append(paths, route.Path)
		}
	}
	for name, broken := range map[string]func(*gorm.DB){"error": failStorage, "panic": panicInStorage} {
		t.Run(name, func(t *testing.T) {
			test.t = t
			refused := 0
			for _, path := range paths {
				test.fault.armReads(broken)
				logged := len(test.requestLog.String())
				status, body := test.do(http.MethodGet, path, "")
				fired := test.fault.fired
				test.fault.armReads(nil)
				if !fired {
					continue
				}
				refused++
				if status < http.StatusInternalServerError {
					t.Errorf("GET %s answers %d over a storage failure", path, status)
				}
				test.requireNothingInternal("GET "+path, body)
				if line := terminalColor.ReplaceAllString(test.requestLog.String()[logged:], ""); !strings.Contains(line, fmt.Sprintf("| %d |", status)) || !strings.Contains(line, "| "+path+" |") {
					t.Errorf("GET %s answered %d, the request log says %q", path, status, line)
				}
			}
			if refused < 5 {
				t.Fatalf("the fault reached %d of %d routes", refused, len(paths))
			}
			if status, _ := test.do(http.MethodGet, "/dashboard", ""); status != http.StatusOK {
				t.Fatalf("the dashboard answers %d after the storage came back", status)
			}
		})
	}
}

// ASVS V16.5.3: a change that fails at any one of its writes is refused and
// leaves every table as it was; without the failure the same request goes
// through, so each case reaches the storage.
func TestASVS_V16_5_3_AFailedWriteChangesNothing(t *testing.T) {
	test := newFailureTestApp(t)
	today := time.Now().UTC()
	yesterday, lastMonth := today.AddDate(0, 0, -1).Format(time.DateOnly), today.AddDate(0, 0, -30).Format(time.DateOnly)
	const current = "/api/v1/users/current"
	for _, change := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/days/" + yesterday, `{"is_period":true,"flow":"medium","notes":"evidence"}`},
		{http.MethodPatch, "/api/v1/days/" + yesterday, `{"mood":3}`},
		{http.MethodPost, "/api/v1/days/" + lastMonth + "/cycle-start", `{}`},
		{http.MethodDelete, "/api/v1/days/" + yesterday, ``},
		{http.MethodPost, "/api/v1/symptoms", `{"name":"Evidence","icon":"*","color":"#AA5500"}`},
		{http.MethodPatch, current + "/profile", `{"display_name":"Evidence"}`},
		{http.MethodPatch, current + "/interface", `{"language":"ru","theme":"dark"}`},
		{http.MethodPatch, current + "/tracking", `{"track_bbt":true}`},
		{http.MethodPatch, current + "/cycle", `{"cycle_length":30,"period_length":6}`},
		{http.MethodPost, current + "/calendar-feed", `{}`},
		{http.MethodDelete, current + "/calendar-feed", `{}`},
		{http.MethodPost, current + "/recovery-code", `{"password":"StrongPass1","current_password":"StrongPass1"}`},
	} {
		request := change.method + " " + change.path
		for nth := 1; ; nth++ {
			before := test.storedRows()
			test.fault.armWrite(nth)
			status, body := test.do(change.method, change.path, change.body)
			fired := test.fault.fired
			test.fault.armWrite(0)
			unchanged := test.storedRows() == before
			if !fired {
				if status >= http.StatusBadRequest || unchanged {
					t.Errorf("%s: status %d, stored rows unchanged: %t, with a working storage: %.200s", request, status, unchanged, body)
				}
				if nth == 1 {
					t.Errorf("%s: no write was ever broken", request)
				}
				break
			}
			if status < http.StatusInternalServerError {
				t.Errorf("%s: status %d although write %d failed", request, status, nth)
			}
			if !unchanged {
				t.Errorf("%s: write %d failed and the request still changed the stored rows", request, nth)
			}
			test.requireNothingInternal(request, body)
			if nth == 50 {
				t.Fatalf("%s: still writing after %d writes", request, nth)
			}
		}
	}
}

// ASVS V16.5.2: with the identity provider down a sign-in through it is refused
// on the login page, and password sign-in still works.
func TestASVS_V16_5_2_AnUnreachableIdentityProviderLeavesPasswordSignIn(t *testing.T) {
	logged := newSyncBuffer()
	originalWriter := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(originalWriter) })

	var provider *httptest.Server
	provider = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": provider.URL, "authorization_endpoint": provider.URL + "/authorize", "token_endpoint": provider.URL + "/token",
			"jwks_uri": provider.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	t.Cleanup(provider.Close)
	providerCA := filepath.Join(t.TempDir(), "provider-ca.crt")
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})
	if err := os.WriteFile(providerCA, certificate, 0o600); err != nil {
		t.Fatalf("write the provider's certificate: %v", err)
	}

	// Control: the same start, while the provider answers, is sent to it.
	app, _ := newProviderSignInApp(t, provider.URL, providerCA)
	if status, location := startProviderSignIn(t, app); status != http.StatusTemporaryRedirect || !strings.HasPrefix(location, provider.URL+"/authorize?") {
		t.Fatalf("with the provider up: status %d to %q, want a redirect to the provider", status, location)
	}
	if !strings.Contains(logged.String(), `action="auth.oidc_start" outcome="success"`) || strings.Contains(logged.String(), `action="auth.oidc_start" outcome="failure"`) {
		t.Fatalf("an accepted start was not logged as one: %q", logged.String())
	}

	provider.Close()
	app, database := newProviderSignInApp(t, provider.URL, providerCA)
	if status, location := startProviderSignIn(t, app); status != http.StatusSeeOther || location != "/login" {
		t.Fatalf("status %d to %q, want a redirect to /login", status, location)
	}
	if !strings.Contains(logged.String(), `action="auth.oidc_start" outcome="failure"`) {
		t.Fatalf("the refused sign-in left no log line: %q", logged.String())
	}
	loginOnProductionStackNamed(t, app, database, "provider-down@example.com", api.CSRFCookieWireName(true), api.AuthCookieWireName(true))
}

// newProviderSignInApp is the production app with a sign-in through issuer.
func newProviderSignInApp(t *testing.T, issuer, caFile string) (*fiber.App, *gorm.DB) {
	t.Helper()
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "ovumcy.db")})
	if err != nil {
		t.Fatalf("open the database: %v", err)
	}
	if sqlDB, err := database.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	oidc := security.OIDCConfig{
		Enabled: true, IssuerURL: issuer, ClientID: "ovumcy", ClientSecret: "test-client-secret", CAFile: caFile,
		RedirectURL: "https://tracker.example.com/auth/oidc/callback", LoginMode: security.OIDCLoginModeHybrid,
	}
	config := runtimeConfig{
		SecretKey: rateLimitTestHandlerSecretKey, Location: time.UTC, DefaultLanguage: "en",
		RememberMeTTLDays: 30, RateLimits: uniformRateLimits(t, 1000, time.Minute), OIDC: oidc,
		CookieSecure: true, // without it the start is refused before the provider is asked
	}
	i18nManager := newRateLimitTestI18nManager(t)
	handler, err := newHandlerFromConfig(config, i18nManager, bootstrap.BuildDependencies(
		db.NewRepositories(database), []byte(rateLimitTestSecretKey), i18nManager, bootstrap.Options{
			AuthSessionEpoch: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			RegistrationMode: services.RegistrationModeOpen,
			OIDCConfig:       oidc,
			LoginAttempts:    bootstrap.AttemptLimit{Max: 8, Window: 15 * time.Minute},
			RecoveryAttempts: bootstrap.AttemptLimit{Max: 8, Window: time.Hour},
			LogoutAttempts:   &bootstrap.AttemptLimit{},
			AuditLogEnabled:  true,
		}))
	if err != nil {
		t.Fatalf("build the handler: %v", err)
	}
	return newFiberApp(config, handler), database
}

// startProviderSignIn returns the status and the target of the answer. No start
// may hand out a session.
func startProviderSignIn(t *testing.T, app *fiber.App) (int, string) {
	t.Helper()
	start := httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil)
	start.Header.Set("Sec-Fetch-Site", "same-origin")
	response, err := app.Test(start, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("start the provider sign-in: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if cookie := testResponseCookie(response.Cookies(), api.AuthCookieWireName(true)); cookie != nil && cookie.Value != "" {
		t.Fatal("the start of a provider sign-in set a session cookie")
	}
	return response.StatusCode, response.Header.Get("Location")
}

// ASVS V16.3.4: a PostgreSQL server that offers no TLS, or an untrusted
// certificate, stops the boot with an error that says so and not the password.
func TestASVS_V16_3_4_ADatabaseTLSFailureIsNamed(t *testing.T) {
	certificate := httptest.NewUnstartedServer(nil)
	certificate.StartTLS()
	t.Cleanup(certificate.Close)

	for name, tc := range map[string]struct {
		serve func(net.Conn)
		want  string
	}{
		"no TLS": {func(conn net.Conn) { _, _ = conn.Write([]byte("N")) }, "refused TLS"},
		"untrusted certificate": {func(conn net.Conn) {
			_, _ = conn.Write([]byte("S"))
			_ = tls.Server(conn, certificate.TLS).Handshake()
		}, "certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					sslRequest := make([]byte, 8)
					if _, err := io.ReadFull(conn, sslRequest); err == nil {
						tc.serve(conn)
					}
					_ = conn.Close()
				}
			}()

			address := url.URL{
				Scheme: "postgres", User: url.UserPassword("ovumcy", "canary-password"), Host: listener.Addr().String(),
				Path: "/ovumcy", RawQuery: "sslmode=verify-full&connect_timeout=5",
			}
			_, err = db.OpenDatabase(db.Config{Driver: db.DriverPostgres, PostgresURL: address.String()})
			if err == nil {
				t.Fatal("the database opened without a verified TLS connection")
			}
			line := logsafe.BootError(err)
			if !strings.Contains(line, tc.want) {
				t.Errorf("the boot error does not name the TLS failure: %q", line)
			}
			if strings.Contains(line, "canary-password") {
				t.Errorf("the boot error carries the database password: %q", line)
			}
		})
	}
}
