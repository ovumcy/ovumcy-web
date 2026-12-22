package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		outcome, err := pass.settle(ctx, choice)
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
}

func TestBootstrapOptionsCarryTheCalendarFeedSwitch(t *testing.T) {
	for _, served := range []bool{false, true} {
		if got := bootstrapOptions(runtimeConfig{CalendarFeedServed: served}).CalendarFeedEnabled; got != served {
			t.Errorf("CalendarFeedServed=%t reached the services as %t", served, got)
		}
	}
}
