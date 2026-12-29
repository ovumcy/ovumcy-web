package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// ASVS V14.2.1: the first start after the upgrade clears every link without a
// MAC in the key check and then dies there. The record of earlier use must
// already be stored, or the next start finds no link and turns the feed off.
// It runs the built binary, since only main() holds the order of the passes.
func TestASVS_V14_2_1_StartThatDiesAtTheKeyCheckKeepsTheFeedRecord(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess boot test skipped under -short")
	}

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "feed-switch-boot.db")
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	repositories := db.NewRepositories(database)
	owner := models.User{Email: "feed-switch-boot@example.com", PasswordHash: "x", Role: models.RoleOwner, CreatedAt: time.Now().UTC()}
	if err := repositories.Users.Create(ctx, &owner); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := repositories.Users.SaveCalendarFeedToken(ctx, owner.ID, models.CalendarFeedTokenColumns{Selector: "selector", VerifierHash: "hash"}); err != nil {
		t.Fatalf("arm feed: %v", err)
	}
	if err := database.Exec("CREATE TRIGGER refuse_key_epoch BEFORE INSERT ON app_state WHEN NEW.key = '" + models.AppStateKeyCalendarFeedKeyEpoch + "' BEGIN SELECT RAISE(ABORT, 'key epoch refused'); END").Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	closeDatabase(database)

	env := map[string]string{
		"DB_DRIVER":                  "sqlite",
		"DB_PATH":                    dbPath,
		"SECRET_KEY":                 "0123456789abcdef0123456789abcdef",
		"PORT":                       strconv.Itoa(freeTCPPort(t)),
		"CALENDAR_FEED_FENCE_PATH":   filepath.Join(t.TempDir(), "calendar-feed.fence"),
		"CALENDAR_FEED_FENCE_OPTOUT": "",
		"CALENDAR_FEED_ENABLED":      "",
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, buildOvumcyBinary(t))
	cmd.Env = filteredOSEnv(env)
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if runCtx.Err() != nil || !errors.As(err, &exitErr) {
		t.Fatalf("the server must die at the key check, got err=%v\n%s", err, output)
	}
	if !strings.Contains(string(output), "calendar-feed key-rotation check failed") {
		t.Fatalf("the server died elsewhere:\n%s", output)
	}

	database, err = db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories = db.NewRepositories(database)
	if armed, err := repositories.Users.HasArmedCalendarFeed(ctx); err != nil || armed {
		t.Fatalf("the key check must have cleared the link first (armed=%v, err=%v)", armed, err)
	}
	next, err := readCalendarFeedSwitch(ctx, repositories)
	if err != nil {
		t.Fatalf("next start: %v", err)
	}
	if !next.prior.InUse {
		t.Fatal("the next start no longer knows this server used the feed")
	}
}
