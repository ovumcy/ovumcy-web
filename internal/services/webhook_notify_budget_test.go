package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// slowDeliverer takes its time over every request and then answers with err.
type slowDeliverer struct {
	stubDeliverer
	takes time.Duration
	err   error
}

func (deliverer *slowDeliverer) Deliver(ctx context.Context, target string, payload WebhookPayload) error {
	time.Sleep(deliverer.takes)
	_ = deliverer.stubDeliverer.Deliver(ctx, target, payload)
	return deliverer.err
}

func threeDueCycleDayRules() []models.CycleDayReminder {
	return []models.CycleDayReminder{cycleDayTestRule(1, 10, 7), cycleDayTestRule(2, 10, 8), cycleDayTestRule(3, 10, 9)}
}

// An owner whose address has used up its time keeps the rest of the reminders
// for the next pass: they are neither claimed nor counted as failed.
func TestNotifyPassLeavesTheRestOfASlowOwnersRemindersForTheNextPass(t *testing.T) {
	const address = "https://slow.example/hook"
	for name, answer := range map[string]error{"an accepted request": nil, "a failed request": errors.New("too late")} {
		t.Run(name, func(t *testing.T) {
			deliverer := &slowDeliverer{takes: 20 * time.Millisecond, err: answer}
			service, _, store := newCycleDayNotifyService(cycleDayNotifyRecord(address), cycleDayHistory(cycleDayTestStart), threeDueCycleDayRules(), deliverer, cycleDayTestCopy)
			service.ownerBudget = time.Millisecond

			var report NotifyReport
			logged := captureLogOutput(t, func() {
				report, _ = service.RunCycleDayOnce(context.Background(), cycleDayInstant(cycleDayTestStart, 10, 12), time.UTC, false)
			})
			if report.Due != 3 || report.Postponed != 2 || report.Sent+report.Failed != 1 {
				t.Errorf("report %+v, want one of three reminders tried and two postponed", report)
			}
			if len(store.claims) != 1 || len(deliverer.deliveries()) != 1 {
				t.Errorf("%d claims and %d requests, want one of each", len(store.claims), len(deliverer.deliveries()))
			}
			if !strings.Contains(logged, "2 reminder(s) left for the next pass, owner id=1") || strings.Contains(logged, "slow.example") {
				t.Errorf("want one line with the count and the owner id only, got %q", logged)
			}
		})
	}
}

// The shipped budget leaves room for an address that answers at an ordinary
// pace, and for more than the two predictions, which have no pass until the
// next day.
func TestNotifyPassSendsEveryReminderToAnAddressThatAnswers(t *testing.T) {
	deliverer := &slowDeliverer{takes: 20 * time.Millisecond}
	service, _, _ := newCycleDayNotifyService(cycleDayNotifyRecord("https://hook.example/a"), cycleDayHistory(cycleDayTestStart), threeDueCycleDayRules(), deliverer, cycleDayTestCopy)
	report, err := service.RunCycleDayOnce(context.Background(), cycleDayInstant(cycleDayTestStart, 10, 12), time.UTC, false)
	if err != nil || report.Sent != 3 || report.Postponed != 0 {
		t.Errorf("report %+v, %v; want all three sent", report, err)
	}
	if notifyOwnerBudget <= 2*webhookDeliveryTimeout {
		t.Errorf("the owner budget %s does not outlast the two predictions of a silent address", notifyOwnerBudget)
	}
}

// silentRepo and its siblings take one query of the pass and never answer it.
type silentRepo struct {
	*stubNotifyRepo
	list, claim bool
}

func (repo silentRepo) ListAllForNotify(ctx context.Context) ([]models.WebhookNotifyRecord, error) {
	if repo.list {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return repo.stubNotifyRepo.ListAllForNotify(ctx)
}

func (repo silentRepo) ClaimWebhookWatermark(ctx context.Context, userID uint, reminderType string, anchor time.Time, previous *time.Time, configVersion int) (bool, error) {
	if repo.claim {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return repo.stubNotifyRepo.ClaimWebhookWatermark(ctx, userID, reminderType, anchor, previous, configVersion)
}

type silentLogs struct{}

func (silentLogs) ListByUser(ctx context.Context, _ uint) ([]models.DailyLog, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type silentRules struct{ *stubCycleDayStore }

func (silentRules) ListByUser(ctx context.Context, _ uint) ([]models.CycleDayReminder, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A database that takes a query and never answers ends that query, not the
// scheduler: the pass returns.
func TestNotifyPassEndsWhenAQueryIsNeverAnswered(t *testing.T) {
	now := time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC)
	repo, logs := slowEndpointFixture(now, []string{"https://hook.example/a"})
	disclaimer := stubDisclaimer{text: "not medical advice"}
	newService := func(users NotifyUserRepository, reader NotifyLogReader) *WebhookNotifyService {
		return NewWebhookNotifyService(users, reader, stubDecryptor{}, &stubDeliverer{}, disclaimer)
	}
	for name, testCase := range map[string]struct {
		service    *WebhookNotifyService
		passFails  bool
		wantFailed int
		wantSent   int
	}{
		"the list of owners":  {service: newService(silentRepo{stubNotifyRepo: repo, list: true}, logs), passFails: true},
		"the day logs":        {service: newService(repo, silentLogs{})},
		"the claim":           {service: newService(silentRepo{stubNotifyRepo: repo, claim: true}, logs), wantFailed: 1},
		"the cycle-day rules": {service: newService(repo, logs).WithCycleDayReminders(silentRules{&stubCycleDayStore{}}), wantSent: 1},
	} {
		t.Run(name, func(t *testing.T) {
			if testCase.service.queryBudget != notifyQueryBudget {
				t.Fatalf("the service is built with a query budget of %s", testCase.service.queryBudget)
			}
			testCase.service.queryBudget = 20 * time.Millisecond
			type result struct {
				report NotifyReport
				err    error
			}
			done := make(chan result, 1)
			go func() {
				report, err := testCase.service.RunOnce(context.Background(), now, time.UTC, false)
				done <- result{report, err}
			}()
			select {
			case got := <-done:
				if (got.err != nil) != testCase.passFails || got.report.Failed != testCase.wantFailed || got.report.Sent != testCase.wantSent {
					t.Errorf("report %+v, error %v", got.report, got.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the pass still waits for the query")
			}
		})
	}
}
