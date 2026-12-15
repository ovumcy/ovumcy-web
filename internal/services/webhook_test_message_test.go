package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type testSendSource struct {
	rows map[uint]models.User
	err  error
}

func (source testSendSource) LoadSettingsByID(_ context.Context, userID uint) (models.User, error) {
	if source.err != nil {
		return models.User{}, source.err
	}
	return source.rows[userID], nil
}

// testSendDecryptor "decrypts" by stripping a per-owner prefix, so a row read
// for the wrong owner cannot produce a destination.
type testSendDecryptor struct{}

func (testSendDecryptor) DecryptWebhookURL(userID uint, encryptedURL string) (string, error) {
	if encryptedURL == "" {
		return "", nil
	}
	prefix := "enc:" + string(rune('0'+userID)) + ":"
	if !strings.HasPrefix(encryptedURL, prefix) {
		return "", errors.New("open failed")
	}
	return strings.TrimPrefix(encryptedURL, prefix), nil
}

type testSendDelivery struct {
	url     string
	payload WebhookPayload
}

type testSendDeliverer struct {
	err   error
	sends []testSendDelivery
}

func (deliverer *testSendDeliverer) Deliver(_ context.Context, url string, payload WebhookPayload) error {
	deliverer.sends = append(deliverer.sends, testSendDelivery{url: url, payload: payload})
	return deliverer.err
}

type testSendCopy struct{ disclaimer string }

func (copy testSendCopy) Disclaimer(language string) string {
	if copy.disclaimer == "" {
		return ""
	}
	return copy.disclaimer + "@" + language
}

func (testSendCopy) Message(language string, key string) string { return key + "@" + language }

func newTestSendFixture(deliverer *testSendDeliverer, outbound bool, block bool) *WebhookTestService {
	source := testSendSource{rows: map[uint]models.User{
		1: {ID: 1, WebhookURL: "enc:1:https://ntfy.example.test/one", InterfaceLanguage: "de"},
		2: {ID: 2, WebhookURL: "enc:2:https://ntfy.example.test/two"},
		3: {ID: 3},
	}}
	return NewWebhookTestService(source, testSendDecryptor{}, deliverer, testSendCopy{disclaimer: "not medical advice"}, outbound, block)
}

func TestWebhookTestSendsTheFixedNeutralPayloadToTheStoredEndpointOnly(t *testing.T) {
	deliverer := &testSendDeliverer{}
	service := newTestSendFixture(deliverer, true, true)

	outcome, err := service.Send(context.Background(), 1, time.Now())
	if err != nil || !outcome.Delivered || outcome.Reason != "" {
		t.Fatalf("outcome=%+v err=%v, want delivered", outcome, err)
	}
	if len(deliverer.sends) != 1 {
		t.Fatalf("sends=%d, want 1", len(deliverer.sends))
	}
	sent := deliverer.sends[0]
	if sent.url != "https://ntfy.example.test/one" {
		t.Fatalf("destination=%q, want owner 1's stored endpoint", sent.url)
	}
	want := WebhookPayload{
		Title:      "webhook.test.title@de",
		Message:    "webhook.test.message@de",
		Disclaimer: "not medical advice@de",
		Type:       DueReminderTypeTest,
	}
	if sent.payload != want {
		t.Fatalf("payload=%+v, want %+v", sent.payload, want)
	}
	body, err := json.Marshal(sent.payload)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["event_date"] != "" || fields["lead_days"] != float64(0) {
		t.Fatalf("a test payload carries no date and no lead window: %s", body)
	}
	if _, present := fields["event_date_end"]; present {
		t.Fatalf("event_date_end must be absent: %s", body)
	}
	if _, present := fields["cycle_day"]; present {
		t.Fatalf("cycle_day must be absent: %s", body)
	}
}

func TestWebhookTestRefusesWithoutSendingWhenNothingMaySend(t *testing.T) {
	cases := []struct {
		name     string
		userID   uint
		outbound bool
		copy     testSendCopy
	}{
		{name: "instance delivers no reminders", userID: 1, outbound: false},
		{name: "zero owner id", userID: 0, outbound: true},
		{name: "no stored endpoint", userID: 3, outbound: true},
		{name: "blank disclaimer", userID: 1, outbound: true, copy: testSendCopy{}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			deliverer := &testSendDeliverer{}
			service := newTestSendFixture(deliverer, testCase.outbound, true)
			if testCase.name == "blank disclaimer" {
				service.localized = testCase.copy
			}
			_, err := service.Send(context.Background(), testCase.userID, time.Now())
			if !errors.Is(err, ErrWebhookTestUnavailable) {
				t.Fatalf("err=%v, want ErrWebhookTestUnavailable", err)
			}
			if len(deliverer.sends) != 0 {
				t.Fatalf("sends=%d, want none", len(deliverer.sends))
			}
		})
	}
}

func TestWebhookTestRefusesAnEndpointThatDoesNotOpenForThisOwner(t *testing.T) {
	deliverer := &testSendDeliverer{}
	service := newTestSendFixture(deliverer, true, true)
	service.users = testSendSource{rows: map[uint]models.User{2: {ID: 2, WebhookURL: "enc:1:https://ntfy.example.test/one"}}}

	if _, err := service.Send(context.Background(), 2, time.Now()); !errors.Is(err, ErrWebhookTestUnavailable) {
		t.Fatalf("err=%v, want ErrWebhookTestUnavailable", err)
	}
	if len(deliverer.sends) != 0 {
		t.Fatalf("sends=%d, want none", len(deliverer.sends))
	}
}

func TestWebhookTestBudgetIsPerOwnerAndCountsEverySend(t *testing.T) {
	deliverer := &testSendDeliverer{err: &webhookDeliveryError{reason: WebhookFailureRejected, message: "x"}}
	service := newTestSendFixture(deliverer, true, true)
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	for i := range DefaultWebhookTestLimit {
		if _, err := service.Send(context.Background(), 1, start.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if _, err := service.Send(context.Background(), 1, start.Add(10*time.Minute)); !errors.Is(err, ErrWebhookTestRateLimited) {
		t.Fatalf("err=%v, want ErrWebhookTestRateLimited after %d failed sends", err, DefaultWebhookTestLimit)
	}
	if len(deliverer.sends) != DefaultWebhookTestLimit {
		t.Fatalf("sends=%d, want %d", len(deliverer.sends), DefaultWebhookTestLimit)
	}
	if _, err := service.Send(context.Background(), 2, start.Add(10*time.Minute)); err != nil {
		t.Fatalf("another owner shares no budget: %v", err)
	}
	if _, err := service.Send(context.Background(), 1, start.Add(DefaultWebhookTestWindow+time.Minute)); err != nil {
		t.Fatalf("the oldest send has left the window: %v", err)
	}
}

func TestWebhookTestBudgetForgetsOwnersWhoseWindowHasPassed(t *testing.T) {
	budget := newWebhookTestBudget(DefaultWebhookTestLimit, DefaultWebhookTestWindow)
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	budget.take(1, start)
	budget.finish(1)
	budget.take(2, start.Add(2*DefaultWebhookTestWindow))
	budget.finish(2)
	if _, kept := budget.sends[1]; kept || len(budget.sends) != 1 {
		t.Fatalf("sends=%v, want only owner 2 once owner 1's window passed", budget.sends)
	}
}

func TestWebhookTestReturnsALoadFailure(t *testing.T) {
	service := newTestSendFixture(&testSendDeliverer{}, true, true)
	service.users = testSendSource{err: errors.New("database is closed")}
	if _, err := service.Send(context.Background(), 1, time.Now()); err == nil || errors.Is(err, ErrWebhookTestUnavailable) {
		t.Fatalf("err=%v, want the load failure itself", err)
	}
}

func TestWebhookTestRefusalsSpendNoBudget(t *testing.T) {
	deliverer := &testSendDeliverer{}
	service := newTestSendFixture(deliverer, true, true)
	now := time.Now()
	for range DefaultWebhookTestLimit + 2 {
		_, _ = service.Send(context.Background(), 3, now)
	}
	service.users = testSendSource{rows: map[uint]models.User{3: {ID: 3, WebhookURL: "enc:3:https://ntfy.example.test/three"}}}
	if _, err := service.Send(context.Background(), 3, now); err != nil {
		t.Fatalf("refused attempts must not spend the budget: %v", err)
	}
}

func TestWebhookTestCollapsesEveryNetworkOutcomeWithTheGateOnOrOff(t *testing.T) {
	failures := []WebhookFailureReason{
		WebhookFailureAddressRefused,
		WebhookFailureUnreachable,
		WebhookFailureRedirectRefused,
		WebhookFailureRejected,
	}
	for _, raw := range failures {
		for _, block := range []bool{true, false} {
			deliverer := &testSendDeliverer{err: &webhookDeliveryError{reason: raw, message: "host only"}}
			outcome, err := newTestSendFixture(deliverer, true, block).Send(context.Background(), 1, time.Now())
			if err != nil {
				t.Fatalf("%s block=%v: %v", raw, block, err)
			}
			if outcome.Delivered || outcome.Reason != WebhookFailureNotDelivered {
				t.Fatalf("%s block=%v: outcome=%+v, want one generic reason whatever the gate says", raw, block, outcome)
			}
		}
	}

	deliverer := &testSendDeliverer{err: ErrWebhookDeliveryURLScheme}
	outcome, _ := newTestSendFixture(deliverer, true, true).Send(context.Background(), 1, time.Now())
	if outcome.Reason != WebhookFailureInvalidURL {
		t.Fatalf("reason=%q, want invalid_url", outcome.Reason)
	}
	deliverer = &testSendDeliverer{err: errors.New("dial tcp 10.0.0.7:443: connect: connection refused")}
	outcome, _ = newTestSendFixture(deliverer, true, false).Send(context.Background(), 1, time.Now())
	if outcome.Reason != WebhookFailureNotDelivered {
		t.Fatalf("an unclassified error must not surface: reason=%q", outcome.Reason)
	}
}

type blockingTestSendDeliverer struct {
	entered chan struct{}
	release chan struct{}
}

func (deliverer blockingTestSendDeliverer) Deliver(context.Context, string, WebhookPayload) error {
	deliverer.entered <- struct{}{}
	<-deliverer.release
	return nil
}

func TestWebhookTestAdmitsOneSendPerOwnerAtATime(t *testing.T) {
	deliverer := blockingTestSendDeliverer{entered: make(chan struct{}), release: make(chan struct{})}
	service := newTestSendFixture(nil, true, true)
	service.deliverer = deliverer

	done := make(chan error, 1)
	go func() {
		_, err := service.Send(context.Background(), 1, time.Now())
		done <- err
	}()
	<-deliverer.entered
	if _, err := service.Send(context.Background(), 1, time.Now()); !errors.Is(err, ErrWebhookTestRateLimited) {
		t.Fatalf("a second send while one is in flight: err=%v, want ErrWebhookTestRateLimited", err)
	}
	close(deliverer.release)
	if err := <-done; err != nil {
		t.Fatalf("first send: %v", err)
	}
	go func() { <-deliverer.entered }()
	if _, err := service.Send(context.Background(), 1, time.Now()); err != nil {
		t.Fatalf("a send after the first finished: %v", err)
	}
}

func TestWebhookTestPayloadTakesANeutralNtfyTag(t *testing.T) {
	if got := ntfyTagsForReminderType(DueReminderTypeTest); got != webhookNtfyTagsTest {
		t.Fatalf("tag=%q, want %q", got, webhookNtfyTagsTest)
	}
}
