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
	"github.com/ovumcy/ovumcy-web/internal/security"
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
	if message := calendarFeedSwitchStartupMessage(services.CalendarFeedSwitchOutcome{EndedWithoutFence: true}); !strings.Contains(message, "now off") || !strings.Contains(message, "without a usable restore fence") || !strings.Contains(message, calendarFeedEnabledEnv+"=true") {
		t.Errorf("a feed that ended without a fence does not say so: %q", message)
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

// refusingFenceFile is the real fence file on a mount that can stop taking
// writes, or go away altogether.
type refusingFenceFile struct {
	*security.CalendarFeedFenceFile
	readOnly, gone bool
}

func (file *refusingFenceFile) Read() (string, bool, error) {
	if file.gone {
		return "", false, security.ErrCalendarFeedFenceNotConfigured
	}
	return file.CalendarFeedFenceFile.Read()
}

func (file *refusingFenceFile) Write(value string) error {
	switch {
	case file.gone:
		return security.ErrCalendarFeedFenceNotConfigured
	case file.readOnly:
		return errors.New("read-only file system")
	}
	return file.CalendarFeedFenceFile.Write(value)
}

// ASVS V14.2.1: under CALENDAR_FEED_FENCE_OPTOUT a start that cannot use the
// fence cannot tell a restored backup, so it neither turns the feed on nor keeps
// a link. A file that only refused writes costs nobody a session or a password
// once it takes them again, and the feed stays off then too.
func TestASVS_V14_2_1_RestoredBackupWithoutAUsableFenceTurnsNoFeedOn(t *testing.T) {
	ctx := context.Background()
	off := false
	for name, testCase := range map[string]struct {
		gone, backupBeforeFirstSwitchStart bool
	}{
		"unwritable fence, backup holds the record":            {},
		"unwritable fence, backup from before the switch came": {backupBeforeFirstSwitchStart: true},
		"no fence, backup holds the record":                    {gone: true},
		"no fence, backup from before the switch came":         {gone: true, backupBeforeFirstSwitchStart: true},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "feed-switch-unusable-fence.db")
			file := &refusingFenceFile{CalendarFeedFenceFile: security.NewCalendarFeedFenceFile(filepath.Join(t.TempDir(), "calendar-feed.fence"))}
			session := func(run func(repositories *db.Repositories, fence *services.CalendarFeedRestoreFence)) {
				t.Helper()
				database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
				if err != nil {
					t.Fatalf("OpenDatabase: %v", err)
				}
				defer closeDatabase(database)
				repositories := db.NewRepositories(database)
				fence := services.NewCalendarFeedRestoreFence(repositories.AppState, repositories.Users, file)
				run(repositories.WithCalendarFeedFence(fence), fence)
			}
			start := func(optOut bool, choice *bool) (outcome services.CalendarFeedSwitchOutcome, fenceOutcome services.CalendarFeedRestoreFenceOutcome, armed bool) {
				t.Helper()
				session(func(repositories *db.Repositories, fence *services.CalendarFeedRestoreFence) {
					pass, err := readCalendarFeedSwitch(ctx, repositories)
					if err != nil {
						t.Fatalf("read switch: %v", err)
					}
					if fenceOutcome, err = enforceCalendarFeedRestoreFence(ctx, fence, optOut); err != nil {
						t.Fatalf("restore fence: %v", err)
					}
					if outcome, err = pass.settle(ctx, fenceOutcome, choice); err != nil {
						t.Fatalf("settle switch: %v", err)
					}
					if armed, err = repositories.Users.HasArmedCalendarFeed(ctx); err != nil {
						t.Fatalf("read links: %v", err)
					}
				})
				return outcome, fenceOutcome, armed
			}
			var owner models.User
			reloadOwner := func() (reloaded models.User) {
				t.Helper()
				session(func(repositories *db.Repositories, _ *services.CalendarFeedRestoreFence) {
					var err error
					if reloaded, err = repositories.Users.FindByID(ctx, owner.ID); err != nil {
						t.Fatalf("reload owner: %v", err)
					}
				})
				return reloaded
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
				if _, err := enforceCalendarFeedRestoreFence(ctx, fence, true); err != nil {
					t.Fatalf("arm the fence: %v", err)
				}
				owner = seedOwner(t, repositories, "feed-switch-unusable@example.com", 1)
				if err := repositories.Users.SaveCalendarFeedToken(ctx, owner.ID, models.CalendarFeedTokenColumns{Selector: "selector", VerifierHash: "hash", VerifierMAC: "mac"}); err != nil {
					t.Fatalf("arm feed: %v", err)
				}
			})
			if testCase.backupBeforeFirstSwitchStart {
				takeBackup()
			}
			if got, _, armed := start(true, nil); !got.CarriedOver || !armed {
				t.Fatalf("upgrade start = %+v, armed=%v; want the feed carried over with its link", got, armed)
			}
			if !testCase.backupBeforeFirstSwitchStart {
				takeBackup()
			}
			before := reloadOwner()

			file.readOnly, file.gone = !testCase.gone, testCase.gone
			if got, _, armed := start(true, &off); got.Enabled || armed {
				t.Fatalf("switched-off start = %+v, armed=%v; want it off with no link", got, armed)
			}

			for _, suffix := range []string{"-wal", "-shm"} {
				if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("clear %s: %v", suffix, err)
				}
			}
			if err := os.WriteFile(dbPath, backup, 0o600); err != nil {
				t.Fatalf("restore backup: %v", err)
			}
			got, fenceOutcome, armed := start(true, nil)
			if want := (services.CalendarFeedSwitchOutcome{EndedWithoutFence: true}); got != want || armed {
				t.Fatalf("start over the restored backup = %+v, armed=%v; want %+v and no link", got, armed, want)
			}
			if fenceOutcome.Unwritable == testCase.gone || fenceOutcome.Unanchored != testCase.gone || fenceOutcome.DisarmedFeeds != 1 {
				t.Fatalf("restore fence = %+v", fenceOutcome)
			}
			if got, _, _ := start(true, nil); got != (services.CalendarFeedSwitchOutcome{}) {
				t.Fatalf("the start after that = %+v, want a feed that is simply off", got)
			}
			if testCase.gone {
				return
			}

			file.readOnly = false
			got, fenceOutcome, _ = start(false, nil)
			if got != (services.CalendarFeedSwitchOutcome{}) || fenceOutcome != (services.CalendarFeedRestoreFenceOutcome{}) {
				t.Fatalf("start once the file takes writes = %+v, fence %+v; want a feed that is off and plain agreement", got, fenceOutcome)
			}
			after := reloadOwner()
			if after.AuthSessionVersion != before.AuthSessionVersion || after.PasswordHash != before.PasswordHash || after.RecoveryCodeHash != before.RecoveryCodeHash {
				t.Fatal("a write failure that passed must sign nobody out and leave every password and recovery code")
			}
		})
	}
}

// Declared exception (1) of the switch in docs/SECURITY_INVARIANTS.md. The feed
// is turned off while the fence cannot be used, then an older backup is restored
// beside the fence file, usable again and still holding that backup's marker.
// Both halves agree, so the restore is not recognised. The two operator steps
// the document names close it.
func TestCalendarFeedTurnedOffWithoutAFenceIsUndoneByAnOlderBackup(t *testing.T) {
	ctx := context.Background()
	off := false
	fences := map[string]func(file *refusingFenceFile, broken bool){
		"file refused writes": func(file *refusingFenceFile, broken bool) { file.readOnly = broken },
		"volume was away":     func(file *refusingFenceFile, broken bool) { file.gone = broken },
	}
	for fenceName, setBroken := range fences {
		for stepName, step := range map[string]struct {
			choice          *bool
			removeFenceFile bool
			want            services.CalendarFeedSwitchOutcome
			wantLink        bool
			wantNext        services.CalendarFeedSwitchOutcome
		}{
			"no operator step": {
				want: services.CalendarFeedSwitchOutcome{Enabled: true, CarriedOver: true}, wantLink: true,
				wantNext: services.CalendarFeedSwitchOutcome{Enabled: true, CarriedOver: true},
			},
			"the variable stays false": {choice: &off, wantLink: true},
			"the fence file is removed": {
				removeFenceFile: true,
				want:            services.CalendarFeedSwitchOutcome{EndedByRestore: true},
			},
		} {
			t.Run(fenceName+", "+stepName, func(t *testing.T) {
				dbPath := filepath.Join(t.TempDir(), "feed-switch-declared.db")
				fencePath := filepath.Join(t.TempDir(), "calendar-feed.fence")
				file := &refusingFenceFile{CalendarFeedFenceFile: security.NewCalendarFeedFenceFile(fencePath)}
				start := func(optOut bool, choice *bool, seed func(*db.Repositories)) (outcome services.CalendarFeedSwitchOutcome, armed bool) {
					t.Helper()
					database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
					if err != nil {
						t.Fatalf("OpenDatabase: %v", err)
					}
					defer closeDatabase(database)
					repositories := db.NewRepositories(database)
					fence := services.NewCalendarFeedRestoreFence(repositories.AppState, repositories.Users, file)
					repositories = repositories.WithCalendarFeedFence(fence)
					if seed != nil {
						if _, err := enforceCalendarFeedRestoreFence(ctx, fence, optOut); err != nil {
							t.Fatalf("arm the fence: %v", err)
						}
						seed(repositories)
					}
					pass, err := readCalendarFeedSwitch(ctx, repositories)
					if err != nil {
						t.Fatalf("read switch: %v", err)
					}
					fenceOutcome, err := enforceCalendarFeedRestoreFence(ctx, fence, optOut)
					if err != nil {
						t.Fatalf("restore fence: %v", err)
					}
					if outcome, err = pass.settle(ctx, fenceOutcome, choice); err != nil {
						t.Fatalf("settle switch: %v", err)
					}
					if armed, err = repositories.Users.HasArmedCalendarFeed(ctx); err != nil {
						t.Fatalf("read links: %v", err)
					}
					return outcome, armed
				}

				if got, armed := start(true, nil, func(repositories *db.Repositories) {
					owner := seedOwner(t, repositories, "feed-switch-declared@example.com", 1)
					if err := repositories.Users.SaveCalendarFeedToken(ctx, owner.ID, models.CalendarFeedTokenColumns{Selector: "selector", VerifierHash: "hash", VerifierMAC: "mac"}); err != nil {
						t.Fatalf("arm feed: %v", err)
					}
				}); !got.CarriedOver || !armed {
					t.Fatalf("upgrade start = %+v, armed=%v; want the feed carried over with its link", got, armed)
				}
				backup, err := os.ReadFile(dbPath)
				if err != nil {
					t.Fatalf("take backup: %v", err)
				}

				setBroken(file, true)
				if got, armed := start(true, &off, nil); got.Enabled || armed {
					t.Fatalf("switched-off start = %+v, armed=%v; want it off with no link", got, armed)
				}
				setBroken(file, false)

				for _, suffix := range []string{"-wal", "-shm"} {
					if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("clear %s: %v", suffix, err)
					}
				}
				if err := os.WriteFile(dbPath, backup, 0o600); err != nil {
					t.Fatalf("restore backup: %v", err)
				}
				if step.removeFenceFile {
					if err := os.Remove(fencePath); err != nil {
						t.Fatalf("remove the fence file: %v", err)
					}
				}
				if got, armed := start(false, step.choice, nil); got != step.want || armed != step.wantLink {
					t.Fatalf("start over the restored backup = %+v, armed=%v; want %+v, armed=%v", got, armed, step.want, step.wantLink)
				}
				if got, _ := start(false, nil, nil); got != step.wantNext {
					t.Fatalf("the start after that, variable unset = %+v; want %+v", got, step.wantNext)
				}
			})
		}
	}
}

// A start under CALENDAR_FEED_FENCE_OPTOUT whose fence cannot be written has
// dropped the database half of the marker. Turning the feed off must not record
// one again: with it, every later sign-out and password change is refused.
func TestCalendarFeedTurnedOffWithoutAFenceRecordsNoMarker(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "feed-switch-optout.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories, fence := bootstrap.BuildRepositories(database, filepath.Join(t.TempDir(), "missing", "calendar-feed.fence"))
	if err := repositories.AppState.Set(ctx, models.AppStateKeyCalendarFeedPriorUse, "in_use"); err != nil {
		t.Fatalf("seed the record: %v", err)
	}

	pass, err := readCalendarFeedSwitch(ctx, repositories)
	if err != nil || !pass.prior.InUse {
		t.Fatalf("read switch: in use=%t, err=%v", pass.prior.InUse, err)
	}
	fenceOutcome, err := enforceCalendarFeedRestoreFence(ctx, fence, true)
	if err != nil || !fenceOutcome.Unanchored {
		t.Fatalf("restore fence = %+v, %v; want an unanchored start", fenceOutcome, err)
	}
	off := false
	if got, err := pass.settle(ctx, fenceOutcome, &off); err != nil || got.Enabled {
		t.Fatalf("settle = %+v, %v; want the feed off", got, err)
	}
	if _, found, err := repositories.AppState.Get(ctx, models.AppStateKeyCalendarFeedRestoreFence); err != nil || found {
		t.Fatalf("fence marker recorded=%t, err=%v; want none", found, err)
	}
	if next, err := readCalendarFeedSwitch(ctx, repositories); err != nil || next.prior.InUse {
		t.Fatalf("next start reads in use=%t, err=%v; want the record ended", next.prior.InUse, err)
	}
}

func TestBootstrapOptionsCarryTheCalendarFeedSwitch(t *testing.T) {
	for _, served := range []bool{false, true} {
		if got := bootstrapOptions(runtimeConfig{CalendarFeedServed: served}).CalendarFeedEnabled; got != served {
			t.Errorf("CalendarFeedServed=%t reached the services as %t", served, got)
		}
	}
}
