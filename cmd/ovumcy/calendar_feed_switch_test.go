package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func TestCalendarFeedChoiceIsStrict(t *testing.T) {
	for value, want := range map[string]string{"": "unset", "  ": "unset", "true": "on", "1": "on", "false": "off", "ture": "refused"} {
		setValidBootEnv(t)
		t.Setenv(calendarFeedEnabledEnv, value)
		config, err := loadRuntimeConfig(time.UTC)
		got := "refused"
		switch {
		case err != nil && !strings.Contains(err.Error(), calendarFeedEnabledEnv):
			t.Fatalf("%q: the refusal does not name the key: %v", value, err)
		case err != nil:
		case config.CalendarFeedChoice == nil:
			got = "unset"
		case *config.CalendarFeedChoice:
			got = "on"
		default:
			got = "off"
		}
		if got != want {
			t.Errorf("%s=%q reads as %s, want %s", calendarFeedEnabledEnv, value, got, want)
		}
	}
}

// ASVS V14.2.1: a database with a feed link from before the switch keeps the
// feed, through a boot pass that clears the link and on every later start; a new
// database starts with it off and stays off after the operator's opt-in ends.
func TestASVS_V14_2_1_CalendarFeedSwitchAcrossBoots(t *testing.T) {
	ctx := context.Background()
	on := true
	open := func(t *testing.T) *db.Repositories {
		t.Helper()
		database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "feed-switch.db")})
		if err != nil {
			t.Fatalf("OpenDatabase: %v", err)
		}
		t.Cleanup(func() { closeDatabase(database) })
		return db.NewRepositories(database)
	}
	arm := func(t *testing.T, repositories *db.Repositories) {
		t.Helper()
		user := models.User{Email: "feed-switch@example.com", PasswordHash: "x", Role: models.RoleOwner, CreatedAt: time.Now().UTC()}
		if err := repositories.Users.Create(ctx, &user); err != nil {
			t.Fatalf("create user: %v", err)
		}
		if err := repositories.Users.SaveCalendarFeedToken(ctx, user.ID, models.CalendarFeedTokenColumns{Selector: "selector", VerifierHash: "hash", VerifierMAC: "mac"}); err != nil {
			t.Fatalf("arm feed: %v", err)
		}
	}
	boot := func(t *testing.T, repositories *db.Repositories, choice *bool, between func()) services.CalendarFeedSwitchOutcome {
		t.Helper()
		pass, err := readCalendarFeedSwitch(ctx, repositories)
		if err != nil {
			t.Fatalf("read switch: %v", err)
		}
		if between != nil {
			between()
		}
		outcome, err := pass.settle(ctx, services.CalendarFeedRestoreFenceOutcome{}, choice)
		if err != nil {
			t.Fatalf("settle switch: %v", err)
		}
		return outcome
	}

	t.Run("upgraded server", func(t *testing.T) {
		repositories := open(t)
		arm(t, repositories)
		disarm := func() {
			if _, err := repositories.Users.DisarmAllCalendarFeedTokens(ctx); err != nil {
				t.Fatalf("disarm: %v", err)
			}
		}
		carried := services.CalendarFeedSwitchOutcome{Enabled: true, CarriedOver: true}
		if got := boot(t, repositories, nil, disarm); got != carried {
			t.Fatalf("first boot = %+v, want %+v", got, carried)
		}
		if got := boot(t, repositories, nil, nil); got != carried {
			t.Fatalf("second boot = %+v, want %+v", got, carried)
		}
	})

	t.Run("upgraded server the operator turned off", func(t *testing.T) {
		repositories := open(t)
		arm(t, repositories)
		off := false
		if got := boot(t, repositories, nil, nil); !got.CarriedOver {
			t.Fatalf("first boot = %+v, want the feed carried over", got)
		}
		if got := boot(t, repositories, &off, nil); got.Enabled {
			t.Fatalf("switched-off boot = %+v", got)
		}
		if got := boot(t, repositories, nil, nil); got.Enabled {
			t.Fatalf("losing the variable brought the stored links back: %+v", got)
		}
	})

	t.Run("new server", func(t *testing.T) {
		repositories := open(t)
		if got := boot(t, repositories, nil, nil); got.Enabled {
			t.Fatalf("a new server serves the feed: %+v", got)
		}
		if got := boot(t, repositories, &on, nil); !got.Enabled || got.CarriedOver {
			t.Fatalf("opted-in boot = %+v", got)
		}
		arm(t, repositories)
		if got := boot(t, repositories, nil, nil); got.Enabled {
			t.Fatalf("the feed outlived the operator's opt-in: %+v", got)
		}
	})
}

func TestASVS_V14_2_1_EnabledCalendarFeedWarnsAtBoot(t *testing.T) {
	for name, outcome := range map[string]services.CalendarFeedSwitchOutcome{
		"by choice":    {Enabled: true},
		"carried over": {Enabled: true, CarriedOver: true},
	} {
		message := calendarFeedSwitchStartupMessage(outcome)
		for _, want := range []string{"WARNING", calendarFeedEnabledEnv, "false", "URL"} {
			if !strings.Contains(message, want) {
				t.Errorf("%s: the startup line lacks %q: %q", name, want, message)
			}
		}
	}
	if message := calendarFeedSwitchStartupMessage(services.CalendarFeedSwitchOutcome{}); message != "" {
		t.Errorf("a feed that is off prints %q", message)
	}
	if message := calendarFeedSwitchStartupMessage(services.CalendarFeedSwitchOutcome{EndedByRestore: true}); !strings.Contains(message, "now off") || !strings.Contains(message, calendarFeedEnabledEnv+"=true") {
		t.Errorf("a feed the restore ended does not say so: %q", message)
	}
}

// ASVS V14.2.1: a backup from before the operator turned the feed off must not
// turn it back on once the variable is lost. Nothing else happens between the
// backup and the "off", so only the off itself can move the restore fence.
func TestASVS_V14_2_1_RestoredBackupDoesNotTurnTheFeedBackOn(t *testing.T) {
	ctx := context.Background()
	off := false
	for name, backupBeforeFirstSwitchStart := range map[string]bool{
		"backup holds the record":            false,
		"backup from before the switch came": true,
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "feed-switch-restore.db")
			fencePath := filepath.Join(t.TempDir(), "calendar-feed.fence")
			session := func(run func(repositories *db.Repositories, fence *services.CalendarFeedRestoreFence)) {
				t.Helper()
				database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
				if err != nil {
					t.Fatalf("OpenDatabase: %v", err)
				}
				defer closeDatabase(database)
				run(bootstrap.BuildRepositories(database, fencePath))
			}
			start := func(choice *bool) (outcome services.CalendarFeedSwitchOutcome, armed bool) {
				t.Helper()
				session(func(repositories *db.Repositories, fence *services.CalendarFeedRestoreFence) {
					pass, err := readCalendarFeedSwitch(ctx, repositories)
					if err != nil {
						t.Fatalf("read switch: %v", err)
					}
					fenceOutcome, err := enforceCalendarFeedRestoreFence(ctx, fence, false)
					if err != nil {
						t.Fatalf("restore fence: %v", err)
					}
					if outcome, err = pass.settle(ctx, fenceOutcome, choice); err != nil {
						t.Fatalf("settle switch: %v", err)
					}
					if armed, err = repositories.Users.HasArmedCalendarFeed(ctx); err != nil {
						t.Fatalf("read links: %v", err)
					}
				})
				return outcome, armed
			}
			var backup []byte
			takeBackup := func() {
				t.Helper()
				content, err := os.ReadFile(dbPath)
				if err != nil {
					t.Fatalf("take backup: %v", err)
				}
				backup = content
			}

			session(func(repositories *db.Repositories, fence *services.CalendarFeedRestoreFence) {
				if _, err := enforceCalendarFeedRestoreFence(ctx, fence, false); err != nil {
					t.Fatalf("arm the fence: %v", err)
				}
				owner := seedOwner(t, repositories, "feed-switch-restore@example.com", 1)
				if err := repositories.Users.SaveCalendarFeedToken(ctx, owner.ID, models.CalendarFeedTokenColumns{Selector: "selector", VerifierHash: "hash", VerifierMAC: "mac"}); err != nil {
					t.Fatalf("arm feed: %v", err)
				}
			})
			if backupBeforeFirstSwitchStart {
				takeBackup()
			}
			if got, armed := start(nil); !got.CarriedOver || !armed {
				t.Fatalf("upgrade start = %+v, armed=%v; want the feed carried over with its link", got, armed)
			}
			if !backupBeforeFirstSwitchStart {
				takeBackup()
			}
			if got, armed := start(&off); got.Enabled || !armed {
				t.Fatalf("switched-off start = %+v, armed=%v; want it off with the link kept", got, armed)
			}

			for _, suffix := range []string{"-wal", "-shm"} {
				if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("clear %s: %v", suffix, err)
				}
			}
			if err := os.WriteFile(dbPath, backup, 0o600); err != nil {
				t.Fatalf("restore backup: %v", err)
			}
			if got, armed := start(nil); got.Enabled || !got.EndedByRestore || armed {
				t.Fatalf("start over the restored backup = %+v, armed=%v; want the feed off and no link", got, armed)
			}
			if got, _ := start(nil); got != (services.CalendarFeedSwitchOutcome{}) {
				t.Fatalf("the start after that = %+v, want a feed that is simply off", got)
			}
		})
	}
}

func TestBootstrapOptionsCarryTheCalendarFeedSwitch(t *testing.T) {
	for _, served := range []bool{false, true} {
		if got := bootstrapOptions(runtimeConfig{CalendarFeedServed: served}).CalendarFeedEnabled; got != served {
			t.Errorf("CalendarFeedServed=%t reached the services as %t", served, got)
		}
	}
}
