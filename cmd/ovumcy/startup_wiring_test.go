package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// These tests hold the calls that hand a resolved setting to the code that uses
// it. Each setting and each user of it has tests of its own; a value dropped or
// swapped between the two leaves all of those green.

// bootTestClient gives up on a server that accepts a connection and never answers.
var bootTestClient = &http.Client{Timeout: 10 * time.Second}

// startServerBinary runs the built server until it answers /healthz. The
// returned stop ends the process and gives back what it logged.
func startServerBinary(t *testing.T, binary string, env map[string]string) (string, func() string) {
	t.Helper()
	port := strconv.Itoa(freeTCPPort(t))
	logPath := filepath.Join(t.TempDir(), "server.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatalf("create the log: %v", err)
	}
	full := map[string]string{
		"DB_DRIVER": "sqlite", "LISTEN_ADDRESS": "127.0.0.1", "PORT": port, "TZ": "UTC", "COOKIE_SECURE": "false",
		"SECRET_KEY_FILE": "", "SECRET_KEY_PREVIOUS": "", "SECRET_KEY_PREVIOUS_FILE": "", "CALENDAR_FEED_ENABLED": "",
		"CALENDAR_FEED_FENCE_OPTOUT": "", "CALENDAR_FEED_FENCE_REQUIRE_MOUNT": "", "PUBLIC_BASE_URL": "", "REMINDER_SCHEDULER_ENABLED": "",
	}
	for key, value := range env {
		full[key] = value
	}
	cmd := exec.Command(binary)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = filteredOSEnv(full)
	for key, value := range full {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the server: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	stop := func() string {
		_ = cmd.Process.Kill()
		<-exited
		_ = logFile.Close()
		output, _ := os.ReadFile(logPath)
		return string(output)
	}
	t.Cleanup(func() { stop() })

	base := "http://127.0.0.1:" + port
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		select {
		case <-exited:
			t.Fatalf("the server exited:\n%s", stop())
		default:
		}
		if response, err := bootTestClient.Get(base + "/healthz"); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return base, stop
			}
		}
	}
	t.Fatalf("the server did not answer in a minute:\n%s", stop())
	return "", nil
}

// main() hands the settled feed switch to the server, the previous key to the
// pass that counts what still needs it, and records the field format. No seam
// reaches those lines, so the built binary runs them.
func TestServerStartHandsItsSettingsOn(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess boot test skipped under -short")
	}
	directory := t.TempDir()
	databaseConfig := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(directory, "wiring.db")}
	withDatabase := func(use func(repositories *db.Repositories)) {
		t.Helper()
		database, err := db.OpenDatabase(databaseConfig)
		if err != nil {
			t.Fatalf("OpenDatabase: %v", err)
		}
		defer closeDatabase(database)
		use(db.NewRepositories(database))
	}
	var owner models.User
	withDatabase(func(repositories *db.Repositories) {
		owner = seedOwner(t, repositories, "wiring@example.com", 14)
	})
	binary := buildOvumcyBinary(t)
	start := func(overrides map[string]string) (string, func() string) {
		t.Helper()
		env := map[string]string{
			"DB_PATH":                  databaseConfig.SQLitePath,
			"SECRET_KEY":               strongTestKey,
			"CALENDAR_FEED_FENCE_PATH": filepath.Join(directory, "calendar-feed.fence"),
		}
		for key, value := range overrides {
			env[key] = value
		}
		return startServerBinary(t, binary, env)
	}

	// The first start arms the fence and the key epoch, which would otherwise
	// clear the link stored below.
	_, stop := start(map[string]string{"CALENDAR_FEED_ENABLED": "true"})
	stop()

	token, columns, err := services.GenerateCalendarFeedToken([]byte(strongTestKey))
	if err != nil {
		t.Fatalf("GenerateCalendarFeedToken: %v", err)
	}
	withDatabase(func(repositories *db.Repositories) {
		if err := repositories.Users.SaveCalendarFeedToken(context.Background(), owner.ID, columns); err != nil {
			t.Fatalf("SaveCalendarFeedToken: %v", err)
		}
	})
	for _, step := range []struct {
		choice string
		want   int
	}{{"true", http.StatusOK}, {"false", http.StatusNotFound}} {
		base, stop := start(map[string]string{"CALENDAR_FEED_ENABLED": step.choice})
		response, err := bootTestClient.Get(base + api.CalendarFeedRateLimitPrefix + "/" + token + ".ics")
		if err != nil {
			t.Fatalf("GET the feed: %v", err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if output := stop(); response.StatusCode != step.want {
			t.Fatalf("CALENDAR_FEED_ENABLED=%s: the feed answers %d, want %d\n%s", step.choice, response.StatusCode, step.want, output)
		}
	}

	database, err := db.OpenDatabase(databaseConfig)
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	storeSealedTOTP(t, database, owner.ID, strongTestKey)
	closeDatabase(database)
	_, stop = start(map[string]string{"SECRET_KEY": leftBehind, "SECRET_KEY_PREVIOUS": strongTestKey})
	if output := stop(); !strings.Contains(output, "SECRET_KEY_PREVIOUS is set: 1 stored field(s) still need it") {
		t.Fatalf("the start did not read the stored field under the previous key:\n%s", output)
	}
	want, err := security.FieldFormatMarker([]byte(leftBehind))
	if err != nil {
		t.Fatalf("marker: %v", err)
	}
	withDatabase(func(repositories *db.Repositories) {
		got, found, err := repositories.AppState.Get(context.Background(), models.AppStateKeyFieldCiphertextFormat)
		if err != nil || !found || got != want {
			t.Fatalf("recorded field format %q (found=%t, err=%v), want %q", got, found, err, want)
		}
	})
}

// ASVS V11.2.2: `ovumcy notify` reads an address the previous key sealed, so
// reminders go on between a rotation and `ovumcy reencrypt-fields`.
func TestASVS_V11_2_2_NotifyDeliversToAnAddressUnderThePreviousKey(t *testing.T) {
	var delivered atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { delivered.Add(1) }))
	defer endpoint.Close()

	databaseConfig := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "notify-previous.db")}
	database, err := db.OpenDatabase(databaseConfig)
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	ctx := context.Background()
	repositories := db.NewRepositories(database)
	owner := seedOwner(t, repositories, "notify-previous@example.com", 14)
	sealed, err := security.EncryptField(endpoint.URL+"/topic", []byte(leftBehind), []byte("ovumcy.field.webhook_url:"+strconv.FormatUint(uint64(owner.ID), 10)))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if err := database.Model(&models.User{}).Where("id = ?", owner.ID).Updates(map[string]any{"webhook_enabled": true, "webhook_url": sealed}).Error; err != nil {
		t.Fatalf("store the address: %v", err)
	}
	start := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -9)
	if err := repositories.DailyLogs.Create(ctx, &models.DailyLog{UserID: owner.ID, Date: start, IsPeriod: true, CycleStart: true}); err != nil {
		t.Fatalf("seed the cycle start: %v", err)
	}
	// Day 11 covers a run that crosses midnight UTC.
	for _, day := range []int{10, 11} {
		if err := repositories.CycleDayReminders.Create(ctx, owner.ID, models.CycleDayReminderInput{CycleDay: day}); err != nil {
			t.Fatalf("seed the reminder: %v", err)
		}
	}
	closeDatabase(database)

	t.Setenv(security.CalendarFeedFencePathEnv, "")
	for _, step := range []struct {
		previous string
		want     int32
	}{{"", 0}, {leftBehind, 1}} {
		setPreviousKeyEnv(t, step.previous, "")
		if err := runNotifyWithPreviousKey(databaseConfig, strongTestKey, "en", time.UTC, false, services.WebhookURLPolicy{AllowHTTP: true, AnyPort: true}, true, nil); err != nil {
			t.Fatalf("notify: %v", err)
		}
		if got := delivered.Load(); got != step.want {
			t.Fatalf("previous key set=%t: %d reminder(s) sent, want %d", step.previous != "", got, step.want)
		}
	}
}

// ASVS V11.2.3: `ovumcy users create` is handed the server's own judgement of
// the key; internal/cli holds what the command does with it.
func TestASVS_V11_2_3_UsersCreateIsHandedTheServersKeyRefusal(t *testing.T) {
	setValidBootEnv(t)
	for key, refused := range map[string]bool{weakTestKey: true, strongTestKey: false} {
		t.Setenv("SECRET_KEY", key)
		ran := false
		handled, err := tryRunCLICommandWithHandlers([]string{"users", "create"}, cliCommandHandlers{
			runUsers: func(_ db.Config, _ func() (bool, error), newServerKeyRefusal func() error, _ []string) error {
				ran = true
				if err := newServerKeyRefusal(); (err != nil) != refused {
					t.Errorf("weak key=%t: refusal = %v", refused, err)
				}
				return nil
			},
		})
		if !handled || err != nil || !ran {
			t.Fatalf("handled=%t ran=%t err=%v", handled, ran, err)
		}
	}
}

// ASVS V7.3.1: SESSION_IDLE_TIMEOUT governs a sign-in without "Remember me" and
// REMEMBER_ME_IDLE_TIMEOUT one with it. Both are durations, so a swap compiles.
func TestASVS_V7_3_1_EachIdleTimeoutGovernsItsOwnKindOfSignIn(t *testing.T) {
	const short, long, unused = 30 * time.Minute, 5 * 24 * time.Hour, 31 * time.Minute
	for name, testCase := range map[string]struct {
		ordinary, remembered time.Duration
		rememberedSignIn     bool
		want                 int
	}{
		"ordinary past its own limit":     {short, long, false, http.StatusSeeOther},
		"ordinary within its own limit":   {long, short, false, http.StatusOK},
		"remembered past its own limit":   {long, short, true, http.StatusSeeOther},
		"remembered within its own limit": {short, long, true, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "idle.db")})
			if err != nil {
				t.Fatalf("OpenDatabase: %v", err)
			}
			t.Cleanup(func() { closeDatabase(database) })
			i18nManager := newRateLimitTestI18nManager(t)
			dependencies := bootstrap.BuildDependencies(db.NewRepositories(database), []byte(strongTestKey), i18nManager, bootstrap.Options{
				AuthSessionEpoch: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				RegistrationMode: services.RegistrationModeOpen,
				LoginAttempts:    bootstrap.AttemptLimit{Max: 8, Window: 15 * time.Minute},
				RecoveryAttempts: bootstrap.AttemptLimit{Max: 8, Window: time.Hour},
				LogoutAttempts:   &bootstrap.AttemptLimit{},
			})
			config := runtimeConfig{
				SecretKey: strongTestKey, Location: time.UTC, DefaultLanguage: "en", RememberMeTTLDays: 30,
				RateLimits: uniformRateLimits(t, 100000, time.Hour), SessionIdleTimeout: testCase.ordinary, RememberMeIdleTimeout: testCase.remembered,
			}
			handler, err := newHandlerFromConfig(config, i18nManager, dependencies)
			if err != nil {
				t.Fatalf("build the handler: %v", err)
			}
			app := newFiberApp(config, handler)
			cookie := loginOnProductionStack(t, app, database, "idle-wiring@example.com")
			result := database.Model(&models.AuthSession{}).Where("1 = 1").
				Updates(map[string]any{"last_seen_at": time.Now().UTC().Add(-unused), "remembered": testCase.rememberedSignIn})
			if result.Error != nil || result.RowsAffected != 1 {
				t.Fatalf("age the session: rows=%d err=%v", result.RowsAffected, result.Error)
			}
			request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
			request.Header.Set("Cookie", cookie)
			response, err := app.Test(request, testConfigNoTimeout)
			if err != nil {
				t.Fatalf("GET /dashboard: %v", err)
			}
			_ = response.Body.Close()
			if response.StatusCode != testCase.want {
				t.Fatalf("GET /dashboard after %s without use = %d, want %d", unused, response.StatusCode, testCase.want)
			}
		})
	}
}
