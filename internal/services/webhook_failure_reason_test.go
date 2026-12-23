package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestRealDelivererFailuresClassifyToTheirReason drives the hardened deliverer
// into each failure branch and reads the raw reason back through the same
// classifier the notify pass uses.
func TestRealDelivererFailuresClassifyToTheirReason(t *testing.T) {
	rejecting := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer rejecting.Close()
	redirecting := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, "http://example.invalid/", http.StatusFound)
	}))
	defer redirecting.Close()
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()

	const hostname = "gotify.lan"
	cases := []struct {
		name      string
		deliverer WebhookDeliverer
		url       string
		want      WebhookFailureReason
	}{
		{"non-2xx", NewWebhookDeliverer(false, permissiveWebhookPolicy()), rejecting.URL, WebhookFailureRejected},
		{"redirect", NewWebhookDeliverer(false, permissiveWebhookPolicy()), redirecting.URL, WebhookFailureRedirectRefused},
		{"nothing listening", NewWebhookDeliverer(false, permissiveWebhookPolicy()), closedURL, WebhookFailureUnreachable},
		{"literal refused before the dial", NewWebhookDeliverer(true, permissiveWebhookPolicy()), rejecting.URL, WebhookFailureAddressRefused},
		{"hostname refused by the dialer", newWebhookDelivererWithResolver(true, permissiveWebhookPolicy(), resolverFor(hostname, "127.0.0.1")), hostnameTargetFor(t, rejecting.URL, hostname), WebhookFailureAddressRefused},
		{"scheme", NewWebhookDeliverer(false, permissiveWebhookPolicy()), "ftp://example.com/hook", WebhookFailureInvalidURL},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var err error
			captureLogOutput(t, func() { err = testCase.deliverer.Deliver(context.Background(), testCase.url, samplePayload()) })
			if err == nil {
				t.Fatal("expected the delivery to fail")
			}
			if got := classifyWebhookDeliveryError(err); got != testCase.want {
				t.Fatalf("classified as %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestPublicWebhookFailureReasonMergesNetworkReasonsWhateverTheGateSays(t *testing.T) {
	network := []WebhookFailureReason{WebhookFailureAddressRefused, WebhookFailureUnreachable, WebhookFailureRedirectRefused, WebhookFailureRejected}
	for _, reason := range network {
		if got := PublicWebhookFailureReason(reason, true); got != WebhookFailureNotDelivered {
			t.Fatalf("%q with private addresses blocked became %q: an open instance would tell refused from unreachable", reason, got)
		}
		if got := PublicWebhookFailureReason(reason, false); got != WebhookFailureNotDelivered {
			t.Fatalf("%q with private addresses allowed became %q: a closed multi-owner instance would let an owner probe its LAN", reason, got)
		}
	}
	for _, block := range []bool{true, false} {
		if got := PublicWebhookFailureReason(WebhookFailureInvalidURL, block); got != WebhookFailureInvalidURL {
			t.Fatalf("invalid_url (block=%t) became %q", block, got)
		}
		for _, unknown := range []WebhookFailureReason{"", "status_503", "connection refused"} {
			if got := PublicWebhookFailureReason(unknown, block); got != WebhookFailureNotDelivered {
				t.Fatalf("an unknown stored value %q (block=%t) rendered as %q", unknown, block, got)
			}
		}
	}
	if got := WebhookFailureReasonFor(errors.New("anything"), false); got != WebhookFailureNotDelivered {
		t.Fatalf("an unclassified error became %q", got)
	}
}

// failingDeliverer fails with a given error and may run a hook first.
type failingDeliverer struct {
	err    error
	during func()
}

func (d failingDeliverer) Deliver(context.Context, string, WebhookPayload) error {
	if d.during != nil {
		d.during()
	}
	return d.err
}

func TestNotifyPassRecordsTheLastFailureUnderThePinnedEpoch(t *testing.T) {
	now := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	unreachable := &webhookDeliveryError{reason: WebhookFailureUnreachable, message: "webhook delivery to host \"x\" failed: transport_error"}
	cases := []struct {
		name   string
		policy *bool
		want   WebhookFailureReason
	}{
		{"unwired service stores the merged reason", nil, WebhookFailureNotDelivered},
		{"private addresses blocked", boolPointer(true), WebhookFailureNotDelivered},
		{"private addresses allowed", boolPointer(false), WebhookFailureNotDelivered},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			record := dueRecord(1, "url-1", now, 26)
			record.WebhookConfigVersion = 7
			repo := &stubNotifyRepo{records: []models.WebhookNotifyRecord{record}}
			logs := stubLogReader{byUser: map[uint][]models.DailyLog{1: completedCycleStartLogs(1, now.AddDate(0, 0, -26))}}
			service := newTestNotifyService(repo, logs, stubDecryptor{}, failingDeliverer{err: unreachable})
			if testCase.policy != nil {
				service.WithAddressPolicy(*testCase.policy)
			}
			if _, err := service.RunOnce(context.Background(), now, time.UTC, false); err != nil {
				t.Fatalf("RunOnce: %v", err)
			}
			if len(repo.failureMarks) == 0 {
				t.Fatal("a failed delivery left no failure record")
			}
			for _, mark := range repo.failureMarks {
				if mark.userID != 1 || !mark.at.Equal(now) || mark.configVersion != 7 || mark.reason != string(testCase.want) {
					t.Fatalf("unexpected failure mark %+v, want reason %q at the pass clock under epoch 7", mark, testCase.want)
				}
			}
		})
	}

	t.Run("an accepted delivery records no failure", func(t *testing.T) {
		repo := &stubNotifyRepo{records: []models.WebhookNotifyRecord{dueRecord(1, "url-1", now, 26)}}
		logs := stubLogReader{byUser: map[uint][]models.DailyLog{1: completedCycleStartLogs(1, now.AddDate(0, 0, -26))}}
		service := newTestNotifyService(repo, logs, stubDecryptor{}, readingDeliverer{})
		if _, err := service.RunOnce(context.Background(), now, time.UTC, false); err != nil {
			t.Fatalf("RunOnce: %v", err)
		}
		if len(repo.failureMarks) != 0 {
			t.Fatalf("an accepted delivery recorded a failure: %+v", repo.failureMarks)
		}
	})

	t.Run("a pass stopped by its own context records nothing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		repo := &stubNotifyRepo{records: []models.WebhookNotifyRecord{dueRecord(1, "url-1", now, 26)}}
		logs := stubLogReader{byUser: map[uint][]models.DailyLog{1: completedCycleStartLogs(1, now.AddDate(0, 0, -26))}}
		service := newTestNotifyService(repo, logs, stubDecryptor{}, failingDeliverer{err: unreachable, during: cancel})
		report, _ := service.RunOnce(ctx, now, time.UTC, false)
		if report.Failed == 0 {
			t.Fatal("the delivery never ran, so this case proves nothing")
		}
		if len(repo.failureMarks) != 0 {
			t.Fatalf("a cancelled pass was recorded as an endpoint failure: %+v", repo.failureMarks)
		}
	})

	t.Run("a failed failure write does not change the report", func(t *testing.T) {
		repo := &stubNotifyRepo{records: []models.WebhookNotifyRecord{dueRecord(1, "url-1", now, 26)}, failureMarkErr: errors.New("db down")}
		logs := stubLogReader{byUser: map[uint][]models.DailyLog{1: completedCycleStartLogs(1, now.AddDate(0, 0, -26))}}
		service := newTestNotifyService(repo, logs, stubDecryptor{}, failingDeliverer{err: unreachable})
		report, err := service.RunOnce(context.Background(), now, time.UTC, false)
		if err != nil || report.Failed == 0 || report.Sent != 0 {
			t.Fatalf("unexpected report %+v, err %v", report, err)
		}
	})
}

func boolPointer(value bool) *bool { return &value }

func TestEgressLedgerShowsTheLastFailureMergedForTheAddressPolicy(t *testing.T) {
	failedAt := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	build := func(block bool, readability WebhookURLReadability, stored string) EgressWebhookLedger {
		service := NewEgressLedgerService(
			&stubEgressWebhookDisplay{display: WebhookURLDisplay{Readability: readability, Host: "ntfy.example.io"}},
			&stubEgressFeedStatus{status: CalendarFeedStatus{Known: true}},
			true,
		).WithAddressPolicy(block)
		return service.BuildEgressLedger(context.Background(), EgressLedgerInput{
			UserID: 7, WebhookEnabled: true, NotifyPeriod: true,
			LastFailedAt: &failedAt, LastFailureReason: stored,
		}).Webhook
	}

	if got := build(false, WebhookURLReadable, "unreachable"); got.LastFailedAt == nil || got.LastFailureReason != WebhookFailureNotDelivered {
		t.Fatalf("private addresses allowed: a stored network reason must merge too, got %v %q", got.LastFailedAt, got.LastFailureReason)
	}
	// A network reason stored by an earlier release never surfaces, gate on or off.
	if got := build(true, WebhookURLReadable, "address_refused"); got.LastFailureReason != WebhookFailureNotDelivered {
		t.Fatalf("private addresses blocked: a network reason rendered as %q", got.LastFailureReason)
	}
	unwired := NewEgressLedgerService(
		&stubEgressWebhookDisplay{display: WebhookURLDisplay{Readability: WebhookURLReadable, Host: "ntfy.example.io"}},
		&stubEgressFeedStatus{status: CalendarFeedStatus{Known: true}},
		true,
	).BuildEgressLedger(context.Background(), EgressLedgerInput{
		UserID: 7, WebhookEnabled: true, NotifyPeriod: true,
		LastFailedAt: &failedAt, LastFailureReason: "unreachable",
	}).Webhook
	if unwired.LastFailureReason != WebhookFailureNotDelivered {
		t.Fatalf("a ledger built without an address policy rendered %q unmerged", unwired.LastFailureReason)
	}
	if got := build(false, WebhookURLUnreadable, "unreachable"); got.LastFailedAt != nil || got.LastFailureReason != "" {
		t.Fatal("an unreadable endpoint must not carry a failure it cannot vouch for")
	}
}

// The pass writes both marks holding its lock, so neither may wait for the
// database without a limit.
func TestNotifyPassMarksADeliveryUnderADeadline(t *testing.T) {
	now := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	for _, testCase := range []struct {
		name      string
		deliverer WebhookDeliverer
	}{
		{"accepted", readingDeliverer{}},
		{"failed", failingDeliverer{err: errors.New("refused")}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			repo := &stubNotifyRepo{records: []models.WebhookNotifyRecord{dueRecord(1, "url-1", now, 26)}}
			logs := stubLogReader{byUser: map[uint][]models.DailyLog{1: completedCycleStartLogs(1, now.AddDate(0, 0, -26))}}
			service := newTestNotifyService(repo, logs, stubDecryptor{}, testCase.deliverer)
			if _, err := service.RunOnce(context.Background(), now, time.UTC, false); err != nil {
				t.Fatalf("RunOnce: %v", err)
			}
			if len(repo.markBounded) == 0 || slices.Contains(repo.markBounded, false) {
				t.Fatalf("marks written under a deadline: %v, want all and at least one", repo.markBounded)
			}
		})
	}
}
