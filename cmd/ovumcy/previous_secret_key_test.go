package main

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

const (
	leftBehind  = "5d1f0a9c3b7e42618a04c6d2f9b3e8a7"
	bootLogFlag = "holds the same key as SECRET_KEY"
)

func captureBootLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(writer) })
	return &output
}

func setPreviousKeyEnv(t *testing.T, value, filePath string) {
	t.Helper()
	t.Setenv(previousSecretKeyEnv, value)
	t.Setenv(previousSecretKeyFileEnv, filePath)
}

func TestASVS_V11_2_2_ThePreviousKeyIsReadFromOneSetting(t *testing.T) {
	setValidBootEnv(t)
	for name, testCase := range map[string]struct{ value, filePath, want, setting string }{
		"neither":      {"", "", "", previousSecretKeyFileEnv},
		"the variable": {" " + leftBehind + " ", "", leftBehind, previousSecretKeyEnv},
		"the file":     {"", writeSecretKeyFile(t, leftBehind+"\n"), leftBehind, previousSecretKeyFileEnv},
		"a weak key":   {"aaaaaaaa", "", "aaaaaaaa", previousSecretKeyEnv},
	} {
		t.Run(name, func(t *testing.T) {
			setPreviousKeyEnv(t, testCase.value, testCase.filePath)
			logged := captureBootLog(t)
			got, err := resolvePreviousSecretKey(strongTestKey)
			if err != nil || got != testCase.want {
				t.Fatalf("resolvePreviousSecretKey: err=%v, matched=%t", err, got == testCase.want)
			}
			if setting := previousSecretKeySetting(); setting != testCase.setting {
				t.Fatalf("setting = %q, want %q", setting, testCase.setting)
			}
			if strings.Contains(logged.String(), "WARNING") {
				t.Fatalf("a usable previous key warned: %q", logged.String())
			}
			inUse := ""
			if testCase.value == "" {
				inUse = testCase.filePath
			}
			if got := previousKeyFileInUse(); got != inUse {
				t.Fatalf("file in use = %q, want %q", got, inUse)
			}
		})
	}
}

func TestASVS_V11_2_2_AnUnusablePreviousKeySettingRefusesTheStart(t *testing.T) {
	setValidBootEnv(t)
	for name, testCase := range map[string]struct {
		value, filePath string
		wants           []string
	}{
		"both set":       {leftBehind, writeSecretKeyFile(t, leftBehind), []string{previousSecretKeyEnv, previousSecretKeyFileEnv, "both set"}},
		"an absent file": {"", filepath.Join(t.TempDir(), "absent"), []string{previousSecretKeyFileEnv}},
		"an empty file":  {"", writeSecretKeyFile(t, ""), []string{previousSecretKeyFileEnv, "holds no key"}},
		"a blank file":   {"", writeSecretKeyFile(t, " \n\n"), []string{previousSecretKeyFileEnv, "holds no key"}},
		"a directory":    {"", t.TempDir(), []string{previousSecretKeyFileEnv}},
	} {
		t.Run(name, func(t *testing.T) {
			setPreviousKeyEnv(t, testCase.value, testCase.filePath)
			_, loadErr := loadRuntimeConfig(time.UTC)
			notifyErr := runNotifyWithPreviousKey(db.Config{}, strongTestKey, "en", time.UTC, false, services.WebhookURLPolicy{}, false, nil)
			webhookErr := runWebhookWithPreviousKey(db.Config{}, strongTestKey, services.WebhookURLPolicy{}, []string{"show", "owner@example.com"})
			for caller, err := range map[string]error{"server": loadErr, "notify": notifyErr, "webhook": webhookErr} {
				if err == nil {
					t.Fatalf("%s accepted the setting", caller)
				}
				for _, want := range append(testCase.wants, "invalid "+previousSecretKeyEnv) {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("%s: the refusal lacks %q: %v", caller, want, err)
					}
				}
				if strings.Contains(err.Error(), leftBehind) {
					t.Fatalf("%s: the refusal holds the key", caller)
				}
			}
		})
	}
}

func TestASVS_V11_2_2_TheCurrentKeyAsPreviousWarnsAndStarts(t *testing.T) {
	setValidBootEnv(t)
	t.Setenv("SECRET_KEY", strongTestKey)
	setPreviousKeyEnv(t, strongTestKey, "")
	logged := captureBootLog(t)

	config, err := loadRuntimeConfig(time.UTC)
	if err != nil {
		t.Fatalf("equal keys must not refuse the start: %v", err)
	}
	if config.SecretKeyPrevious != strongTestKey {
		t.Fatal("the previous key is not in the runtime config")
	}
	if !strings.Contains(logged.String(), bootLogFlag) || !strings.Contains(logged.String(), previousSecretKeyEnv) {
		t.Fatalf("no warning: %q", logged.String())
	}
	if strings.Contains(logged.String(), strongTestKey) {
		t.Fatal("the log holds the key")
	}

	setPreviousKeyEnv(t, leftBehind, "")
	logged.Reset()
	config, err = loadRuntimeConfig(time.UTC)
	if err != nil || strings.Contains(logged.String(), bootLogFlag) {
		t.Fatalf("different keys: err=%v log=%q", err, logged.String())
	}
	if got := string(bootstrapOptions(config).PreviousSecretKey); got != leftBehind {
		t.Fatal("the previous key does not reach the service wiring")
	}
}

func TestPreviousKeyFileInUTF16IsNotToBeSavedAgain(t *testing.T) {
	setValidBootEnv(t)
	setPreviousKeyEnv(t, "", writeSecretKeyFile(t, utf16FileContents(leftBehind, false)))
	logged := captureBootLog(t)
	if _, err := resolvePreviousSecretKey(strongTestKey); err != nil {
		t.Fatalf("resolvePreviousSecretKey: %v", err)
	}
	if !strings.Contains(logged.String(), "do not re-save it") || strings.Contains(logged.String(), "plan it as a key rotation") {
		t.Fatalf("log: %q", logged.String())
	}
}

func TestASVS_V11_2_2_EveryStartSaysWhatStillNeedsThePreviousKey(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "previous-count.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories := db.NewRepositories(database)
	owner := seedOwner(t, repositories, "previous-count@example.com", 14)

	logged := captureBootLog(t)
	current, previous := []byte(strongTestKey), []byte(leftBehind)
	start := func() string {
		t.Helper()
		logged.Reset()
		mustRebindFieldCiphertexts(repositories, current, previous)
		return logged.String()
	}

	for setting, env := range map[string][2]string{
		previousSecretKeyEnv:     {leftBehind, ""},
		previousSecretKeyFileEnv: {"", writeSecretKeyFile(t, leftBehind)},
	} {
		setPreviousKeyEnv(t, env[0], env[1])
		storeSealedTOTP(t, database, owner.ID, "")
		line := start()
		for _, want := range []string{"WARNING: " + setting + " is set and no stored field needs it", "remove it now"} {
			if !strings.Contains(line, want) {
				t.Fatalf("nothing left: the start lacks %q: %q", want, line)
			}
		}
		sealed := storeSealedTOTP(t, database, owner.ID, leftBehind)
		line = start()
		for _, want := range []string{"WARNING: " + setting + " is set: 1 stored field(s) still need it", "ovumcy reencrypt-fields"} {
			if !strings.Contains(line, want) {
				t.Fatalf("one left: the start lacks %q: %q", want, line)
			}
		}
		if strings.Count(line, "WARNING") != 1 {
			t.Fatalf("want one warning: %q", line)
		}
		for _, value := range []string{strongTestKey, leftBehind, sealed} {
			if strings.Contains(line, value) {
				t.Fatal("the warning holds a key or a stored value")
			}
		}
		// A mistyped previous key opens nothing: that is no reason to remove it.
		storeSealedTOTP(t, database, owner.ID, weakTestKey)
		line = start()
		if !strings.Contains(line, "WARNING: "+setting+" is set, but it opens no stored field, and 1 stored field(s) could not be read") || strings.Contains(line, "remove it now") {
			t.Fatalf("mistyped key: %q", line)
		}
	}

	// Without a previous key the start says nothing about one.
	logged.Reset()
	mustRebindFieldCiphertexts(repositories, []byte(leftBehind))
	if strings.Contains(logged.String(), "PREVIOUS") {
		t.Fatalf("log: %q", logged.String())
	}
}

// storeSealedTOTP stores a two-factor secret sealed under key, or empties the
// column when key is "".
func storeSealedTOTP(t *testing.T, database *gorm.DB, userID uint, key string) string {
	t.Helper()
	sealed := ""
	if key != "" {
		var err error
		sealed, err = security.EncryptField("JBSWY3DPEHPK3PXP", []byte(key), []byte("ovumcy.field.totp_secret:"+strconv.FormatUint(uint64(userID), 10)))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
	}
	if err := database.Model(&models.User{}).Where("id = ?", userID).Update("totp_secret", sealed).Error; err != nil {
		t.Fatalf("store totp_secret: %v", err)
	}
	return sealed
}

func TestASVS_V11_2_2_APreviousKeyFileOpenBeyondItsOwnerIsReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	setValidBootEnv(t)
	current, previous := writeSecretKeyFile(t, strongTestKey), writeSecretKeyFile(t, leftBehind)
	t.Setenv("SECRET_KEY", "")
	t.Setenv("SECRET_KEY_FILE", current)
	setPreviousKeyEnv(t, "", previous)

	if warning := previousKeyFileModeWarning(previous); warning != "" {
		t.Fatalf("mode 0600 warned: %q", warning)
	}
	for _, path := range []string{current, previous} {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	logged := captureBootLog(t)
	logSecretKeyFileModeWarning()
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want two warnings: %q", lines)
	}
	for _, want := range []string{"previous application key", previousSecretKeyFileEnv, "mode 0644", "reencrypt-fields"} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("the first warning lacks %q: %q", want, lines[0])
		}
	}
	if !strings.Contains(lines[1], "the file SECRET_KEY_FILE names") {
		t.Fatalf("the current key's warning must come last: %q", lines[1])
	}
}

func TestPreviousKeyFileModeWarningNeedsAFileItCanRead(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "absent")} {
		if warning := previousKeyFileModeWarning(path); warning != "" {
			t.Fatalf("path %q warned: %q", path, warning)
		}
	}
}

func TestTryRunCLICommandWithHandlersDispatchesReencryptFields(t *testing.T) {
	setValidBootEnv(t)
	t.Setenv("SECRET_KEY", strongTestKey)
	setPreviousKeyEnv(t, leftBehind, "")

	var got []string
	handled, err := tryRunCLICommandWithHandlers([]string{"reencrypt-fields", "extra"}, cliCommandHandlers{
		runReencryptFields: func(databaseConfig db.Config, secretKey string, previousSecretKey string, args []string) error {
			got = append([]string{string(databaseConfig.Driver), secretKey, previousSecretKey}, args...)
			return nil
		},
	})
	if !handled || err != nil {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	if want := []string{string(db.DriverSQLite), strongTestKey, leftBehind, "extra"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("the handler did not receive the resolved keys and arguments (%d values)", len(got))
	}

	if handled, err := tryRunCLICommandWithHandlers([]string{"reencrypt-fields"}, cliCommandHandlers{}); !handled || err == nil {
		t.Fatalf("a missing handler: handled=%t err=%v", handled, err)
	}
	for name, testCase := range map[string]struct{ env, value, want string }{
		"database":     {"DB_DRIVER", "nothing", "invalid database config"},
		"current key":  {"SECRET_KEY", "", "invalid SECRET_KEY:"},
		"previous key": {previousSecretKeyFileEnv, "also-set", "invalid " + previousSecretKeyEnv},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(testCase.env, testCase.value)
			handled, err := tryRunCLICommandWithHandlers([]string{"reencrypt-fields"}, cliCommandHandlers{
				runReencryptFields: func(db.Config, string, string, []string) error {
					t.Fatal("the command ran on an unusable setting")
					return nil
				},
			})
			if !handled || err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("handled=%t err=%v, want %q", handled, err, testCase.want)
			}
		})
	}
}

// The previous key reads the three stored fields and nothing else: a session
// cookie and a calendar-feed link it sealed are refused once it is previous.
func TestASVS_V11_2_2_ThePreviousKeyOpensNoSessionAndNoFeed(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "rotation.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories := db.NewRepositories(database)
	i18nManager := newRateLimitTestI18nManager(t)
	build := func(current, previous string) (*fiber.App, bootstrapped) {
		t.Helper()
		dependencies := bootstrap.BuildDependencies(repositories, []byte(current), i18nManager, bootstrap.Options{
			AuthSessionEpoch:    "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			RegistrationMode:    services.RegistrationModeOpen,
			LoginAttempts:       bootstrap.AttemptLimit{Max: 8, Window: 15 * time.Minute},
			RecoveryAttempts:    bootstrap.AttemptLimit{Max: 8, Window: time.Hour},
			LogoutAttempts:      &bootstrap.AttemptLimit{},
			CalendarFeedEnabled: true,
			PreviousSecretKey:   []byte(previous),
		})
		config := runtimeConfig{SecretKey: current, Location: time.UTC, DefaultLanguage: "en", RememberMeTTLDays: 30, RateLimits: uniformRateLimits(t, 100000, time.Hour)}
		handler, err := newHandlerFromConfig(config, i18nManager, dependencies)
		if err != nil {
			t.Fatalf("build the handler: %v", err)
		}
		return newFiberApp(config, handler), bootstrapped{
			feed: func(token string) bool {
				_, served, err := dependencies.CalendarFeedService.ResolveFeed(ctx, token, time.Now(), time.UTC)
				if err != nil {
					t.Fatalf("ResolveFeed: %v", err)
				}
				return served
			},
			address: func(userID uint, stored string) bool {
				_, err := dependencies.WebhookSettingsService.DecryptWebhookURL(userID, stored)
				return err == nil
			},
			twoFactor: func(user models.User) bool {
				return !dependencies.TOTPService.Unverifiable(user)
			},
			hint: func(userID uint) bool {
				_, found, err := dependencies.OIDCLogoutStateSvc.Load(ctx, "rotation-boot", userID, time.Now())
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				return found
			},
		}
	}
	dashboard := func(app *fiber.App, cookie string) int {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		request.Header.Set("Cookie", cookie)
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("GET /dashboard: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		return response.StatusCode
	}

	oldApp, old := build(leftBehind, "")
	cookie := loginOnProductionStack(t, oldApp, database, "rotation-boot@example.com")
	var owner models.User
	if err := database.Where("email = ?", "rotation-boot@example.com").First(&owner).Error; err != nil {
		t.Fatalf("load the owner: %v", err)
	}
	token, columns, err := services.GenerateCalendarFeedToken([]byte(leftBehind))
	if err != nil {
		t.Fatalf("GenerateCalendarFeedToken: %v", err)
	}
	if err := repositories.Users.SaveCalendarFeedToken(ctx, owner.ID, columns); err != nil {
		t.Fatalf("SaveCalendarFeedToken: %v", err)
	}
	if status := dashboard(oldApp, cookie); status != http.StatusOK {
		t.Fatalf("control: the session under its own key = %d", status)
	}
	if !old.feed(token) {
		t.Fatal("control: the feed link under its own key is not served")
	}

	owner.TOTPEnabled = true
	owner.TOTPSecret = storeSealedTOTP(t, database, owner.ID, leftBehind)
	address, err := security.EncryptField("https://ntfy.example/rotation", []byte(leftBehind), []byte("ovumcy.field.webhook_url:"+strconv.FormatUint(uint64(owner.ID), 10)))
	if err != nil {
		t.Fatalf("seal the address: %v", err)
	}
	logout := services.NewOIDCLogoutStateService(repositories.OIDCLogout, []byte(leftBehind))
	if err := logout.Save(ctx, "rotation-boot", services.OIDCLogoutState{UserID: owner.ID, EndSessionEndpoint: "https://id.example.test/logout", IDTokenHint: "hint"}, time.Now()); err != nil {
		t.Fatalf("save the logout state: %v", err)
	}

	newApp, rotated := build(strongTestKey, leftBehind)
	if status := dashboard(newApp, cookie); status == http.StatusOK {
		t.Fatal("a session sealed under the previous key was accepted")
	}
	if rotated.feed(token) {
		t.Fatal("a feed link issued under the previous key was served")
	}
	// The same server does read the stored fields, so the refusals above are
	// not a server that never got the previous key.
	if !rotated.twoFactor(owner) || !rotated.address(owner.ID, address) || !rotated.hint(owner.ID) {
		t.Fatalf("stored fields under the previous key: two-factor=%t address=%t hint=%t",
			rotated.twoFactor(owner), rotated.address(owner.ID, address), rotated.hint(owner.ID))
	}

	_, alone := build(strongTestKey, "")
	if alone.twoFactor(owner) || alone.address(owner.ID, address) || alone.hint(owner.ID) {
		t.Fatal("a server without the previous key read a stored field")
	}
}

// bootstrapped asks one wired server whether it still accepts each thing.
type bootstrapped struct {
	feed      func(token string) bool
	address   func(userID uint, stored string) bool
	twoFactor func(user models.User) bool
	hint      func(userID uint) bool
}
