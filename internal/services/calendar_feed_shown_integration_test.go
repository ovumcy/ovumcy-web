package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"gorm.io/gorm"
)

// A link replaced or removed after the page's fingerprint was accepted and
// before the write is caught by the write's own transaction: the delivery hook
// runs exactly in that window.

func TestCalendarFeedShownRaceOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	assertCalendarFeedShownRace(t, database)
}

func TestCalendarFeedShownRaceOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	assertCalendarFeedShownRace(t, database)
}

func assertCalendarFeedShownRace(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	user := createDayServiceTestUser(t, database, "feed-shown-race@example.com")
	users := db.NewRepositories(database).Users
	service := NewCalendarFeedSettingsService(users, []byte("0123456789abcdef0123456789abcdef"))
	mint := func(shown string, meanwhile func()) error {
		_, err := service.GenerateFeedToken(ctx, user.ID, CalendarFeedLinkOptions{Shown: shown}, func(string, string) error {
			if meanwhile != nil {
				meanwhile()
			}
			return nil
		})
		return err
	}
	storedSelector := func() string {
		stored, err := users.LoadSettingsByID(ctx, user.ID)
		if err != nil {
			t.Fatalf("load settings: %v", err)
		}
		return stored.CalendarFeedSelector
	}

	for name, meanwhile := range map[string]func() error{
		"another link was created": func() error { return mint("", nil) },
		"the link was removed":     func() error { return service.RevokeFeedToken(ctx, user.ID) },
	} {
		if err := mint("", nil); err != nil {
			t.Fatalf("%s: seed link: %v", name, err)
		}
		var after string
		err := mint(service.BuildFeedStatus(ctx, user.ID).Shown, func() {
			if err := meanwhile(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			after = storedSelector()
		})
		if !errors.Is(err, ErrCalendarFeedChanged) {
			t.Fatalf("%s: err = %v, want ErrCalendarFeedChanged", name, err)
		}
		if got := storedSelector(); got != after {
			t.Fatalf("%s: the refused mint changed the stored link", name)
		}
	}

	// A current fingerprint passes, over no link as over a stored one.
	for _, name := range []string{"over a stored link", "over no link"} {
		if name == "over no link" {
			if err := service.RevokeFeedToken(ctx, user.ID); err != nil {
				t.Fatalf("revoke: %v", err)
			}
		}
		before := storedSelector()
		if err := mint(service.BuildFeedStatus(ctx, user.ID).Shown, nil); err != nil {
			t.Fatalf("%s: a current page was refused: %v", name, err)
		}
		if got := storedSelector(); got == "" || got == before {
			t.Fatalf("%s: no new link stored", name)
		}
	}
}
