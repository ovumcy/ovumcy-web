package services

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// failingCycleDayStore cannot read the owner's rules.
type failingCycleDayStore struct{ *stubCycleDayStore }

func (failingCycleDayStore) ListByUser(context.Context, uint) ([]models.CycleDayReminder, error) {
	return nil, errors.New("database is locked")
}

// A storage fault that does not stop a pass leaves one line naming the owner, and
// a pass without the fault leaves none: an operator has no other trace of it.
func TestMR4AStorageFaultInsideAPassIsLogged(t *testing.T) {
	now := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	fault := errors.New("database is locked")
	for name, tc := range map[string]struct {
		line       string
		undelivers bool
		inject     func(*stubNotifyRepo, *WebhookNotifyService)
	}{
		"the rules cannot be read": {"load cycle-day reminders failed, owner id=1", false, func(_ *stubNotifyRepo, service *WebhookNotifyService) {
			service.WithCycleDayReminders(failingCycleDayStore{&stubCycleDayStore{}})
		}},
		"the delivery cannot be recorded": {"delivery mark write failed after an accepted delivery, owner id=1", false, func(repo *stubNotifyRepo, _ *WebhookNotifyService) {
			repo.markErr = fault
		}},
		"the claim cannot be given back": {"watermark release failed after a failed delivery, owner id=1", true, func(repo *stubNotifyRepo, _ *WebhookNotifyService) {
			repo.releaseErr = fault
		}},
		"the failure cannot be recorded": {"failure mark write failed after a failed delivery, owner id=1", true, func(repo *stubNotifyRepo, _ *WebhookNotifyService) {
			repo.failureMarkErr = fault
		}},
	} {
		t.Run(name, func(t *testing.T) {
			pass := func(faulty bool) string {
				owner := dueRecord(1, "https://a.example/hook", now, 26)
				repo := &stubNotifyRepo{records: []models.WebhookNotifyRecord{owner}}
				logs := stubLogReader{byUser: map[uint][]models.DailyLog{1: {periodStartLog(1, *owner.LastPeriodStart)}}}
				service := newTestNotifyService(repo, logs, stubDecryptor{}, &stubDeliverer{failEvery: tc.undelivers}).WithCycleDayReminders(&stubCycleDayStore{})
				if faulty {
					tc.inject(repo, service)
				}

				var captured bytes.Buffer
				previous := log.Writer()
				log.SetOutput(&captured)
				defer log.SetOutput(previous)
				report, err := service.RunOnce(context.Background(), now, time.UTC, false)
				if err != nil {
					t.Fatalf("RunOnce: %v", err)
				}
				if report.Sent+report.Failed != 1 || (report.Failed == 1) != tc.undelivers {
					t.Fatalf("report = %+v, want one reminder, delivered = %t", report, !tc.undelivers)
				}
				return captured.String()
			}
			if logged := pass(true); !strings.Contains(logged, tc.line) {
				t.Errorf("log = %q, want a line with %q", logged, tc.line)
			}
			if logged := pass(false); strings.Contains(logged, tc.line) {
				t.Errorf("a pass without the fault logged %q", tc.line)
			}
		})
	}
}

// A notice that the day reminders are on hold is one reminder of the pass, so it
// counts as withheld when there is no disclaimer to send it with.
func TestMR4AHoldNoticeCountsAsOneReminder(t *testing.T) {
	now := cycleDayInstant(cycleDayTestStart, 30, 10)
	deliverer := &stubDeliverer{}
	service, _, _ := newCycleDayNotifyService(cycleDayNotifyRecord("https://a.example/hook"), cycleDayHistory(cycleDayTestStart),
		[]models.CycleDayReminder{cycleDayTestRule(4, 30, 9)}, deliverer, stubDisclaimer{})

	report, err := service.RunOnce(context.Background(), now, time.UTC, false)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if report.WithheldDisclaimer != 1 || len(deliverer.deliveries()) != 0 {
		t.Fatalf("withheld = %d, delivered = %d; want the one notice withheld", report.WithheldDisclaimer, len(deliverer.deliveries()))
	}
}

func TestMR4ARangeReminderIsTitledByItsKind(t *testing.T) {
	service := &WebhookNotifyService{localized: stubDisclaimer{text: "estimate only"}}
	day := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	for kind, want := range map[string]string{DueReminderTypePeriod: "Period reminder", DueReminderTypeOvulation: "Ovulation reminder"} {
		if title, _ := service.reminderRangeCopy(DueReminder{Type: kind, EventDate: day, EventDateEnd: day.AddDate(0, 0, 4)}, "en"); title != want {
			t.Errorf("a range of kind %q is titled %q, want %q", kind, title, want)
		}
	}
}
