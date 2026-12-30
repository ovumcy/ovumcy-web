package services

import (
	"context"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/security"
)

// The status carries this instance's own key epoch, which is what tells a link
// issued under an earlier key from one that still works.
func TestMR4TheFeedStatusCarriesTheEpochOfTheCurrentKey(t *testing.T) {
	want, err := security.CalendarFeedKeyEpoch([]byte(calendarFeedTestSecretKey))
	if err != nil || want == "" {
		t.Fatalf("test setup: epoch %q, %v", want, err)
	}
	service := NewCalendarFeedSettingsService(&stubCalendarFeedSettingsRepo{}, []byte(calendarFeedTestSecretKey))
	if status := service.BuildFeedStatus(context.Background(), 7); !status.Known || status.CurrentKeyEpoch != want {
		t.Fatalf("known = %t, epoch = %q; want this key's epoch %q", status.Known, status.CurrentKeyEpoch, want)
	}
}
