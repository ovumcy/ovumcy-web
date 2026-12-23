package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// newSwitchingEndpoint answers every request with 101 Switching Protocols and
// then neither writes nor closes. net/http hands such a connection over to the
// caller, out of reach of the client timeout and the request context. closed
// receives one value per connection the caller ended.
func newSwitchingEndpoint(t *testing.T) (address string, closed <-chan struct{}) {
	t.Helper()
	ended := make(chan struct{}, 16)
	var mu sync.Mutex
	var held []net.Conn
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			return
		}
		mu.Lock()
		held = append(held, conn)
		mu.Unlock()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\nConnection: Upgrade\r\n\r\n")
		_, _ = io.Copy(io.Discard, conn)
		ended <- struct{}{}
	}))
	t.Cleanup(func() {
		mu.Lock()
		for _, conn := range held {
			_ = conn.Close()
		}
		mu.Unlock()
		server.Close()
	})
	return server.URL, ended
}

func TestWebhookDeliveryIsNotHeldByASwitchingProtocolsAnswer(t *testing.T) {
	address, closed := newSwitchingEndpoint(t)
	result := make(chan error, 1)
	go func() {
		result <- NewWebhookDeliverer(false, permissiveWebhookPolicy()).Deliver(context.Background(), address, samplePayload())
	}()

	select {
	case err := <-result:
		var failure *webhookDeliveryError
		if !errors.As(err, &failure) || failure.reason != WebhookFailureRejected {
			t.Errorf("a 101 answer ends the delivery with %v, want it rejected", err)
		}
	case <-time.After(webhookDeliveryTimeout / 2):
		t.Fatalf("the delivery is still waiting %s after a complete 101 answer", webhookDeliveryTimeout/2)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the connection of a 101 answer stays open after the delivery")
	}
}

// deadlineConn records the deadline set on it and whether it was closed.
type deadlineConn struct {
	net.Conn
	deadline time.Time
	closed   bool
	err      error
}

func (conn *deadlineConn) SetDeadline(deadline time.Time) error {
	conn.deadline = deadline
	return conn.err
}

func (conn *deadlineConn) Close() error {
	conn.closed = true
	return nil
}

// The deadline on the connection is what ends a read that no client timeout
// reaches, whichever answer leads there.
func TestGuardedDialContextPutsTheDeliveryBudgetOnTheConnection(t *testing.T) {
	conn := &deadlineConn{}
	dial := guardedDialContext((&stubDial{conn: conn}).dial, fakeResolver{}, isPrivateIP)
	if _, err := dial(context.Background(), "tcp", "8.8.8.8:443"); err != nil {
		t.Fatalf("dial: %v", err)
	}
	if left := time.Until(conn.deadline); left <= 0 || left > webhookDeliveryTimeout {
		t.Errorf("the connection has %s left, want at most %s", left, webhookDeliveryTimeout)
	}

	refusing := &deadlineConn{err: errors.New("no deadlines here")}
	dial = guardedDialContext((&stubDial{conn: refusing}).dial, fakeResolver{}, isPrivateIP)
	if _, err := dial(context.Background(), "tcp", "8.8.8.8:443"); !errors.Is(err, refusing.err) || !refusing.closed {
		t.Errorf("a connection that takes no deadline: err %v, closed %t; want it closed and refused", err, refusing.closed)
	}
}

// heldDeliverer keeps every request to a held address on the wire until release
// is closed and reports each other one on delivered.
type heldDeliverer struct {
	held      map[string]bool
	release   chan struct{}
	delivered chan string
}

func (deliverer *heldDeliverer) Deliver(_ context.Context, target string, _ WebhookPayload) error {
	if deliverer.held[target] {
		<-deliverer.release
		return errors.New("held to the end of its budget")
	}
	deliverer.delivered <- target
	return nil
}

func slowEndpointFixture(now time.Time, addresses []string) (*stubNotifyRepo, stubLogReader) {
	repo := &stubNotifyRepo{}
	logs := stubLogReader{byUser: map[uint][]models.DailyLog{}}
	for i, address := range addresses {
		id := uint(i + 1)
		repo.records = append(repo.records, dueRecord(id, address, now, 26))
		logs.byUser[id] = completedCycleStartLogs(id, now.AddDate(0, 0, -26))
	}
	return repo, logs
}

// Every place but one is taken by an endpoint that does not answer, all of them
// listed first; the owners after them still get their reminders meanwhile.
func TestNotifyPassServesTheOtherOwnersWhileAnEndpointIsSilent(t *testing.T) {
	now := time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC)
	const silent, healthy = notifyPassConcurrency - 1, 12
	deliverer := &heldDeliverer{held: map[string]bool{}, release: make(chan struct{}), delivered: make(chan string, healthy)}
	var addresses []string
	for i := range silent + healthy {
		addresses = append(addresses, fmt.Sprintf("https://owner-%d.example/hook", i+1))
		deliverer.held[addresses[i]] = i < silent
	}
	repo, logs := slowEndpointFixture(now, addresses)

	reports := make(chan NotifyReport, 1)
	go func() {
		report, _ := newTestNotifyService(repo, logs, stubDecryptor{}, deliverer).RunOnce(context.Background(), now, time.UTC, false)
		reports <- report
	}()

	served := map[string]bool{}
	patience := time.After(10 * time.Second)
	for len(served) < healthy {
		select {
		case target := <-deliverer.delivered:
			served[target] = true
		case <-patience:
			close(deliverer.release)
			t.Fatalf("%d of %d owners were served while %d endpoints stayed silent", len(served), healthy, silent)
		}
	}
	close(deliverer.release)

	report := <-reports
	if report.OwnersScanned != silent+healthy || report.Due != silent+healthy || report.Sent != healthy || report.Failed != silent {
		t.Errorf("report %+v, want %d sent and %d failed", report, healthy, silent)
	}
	for i, id := range report.OwnerIDsFailed {
		if id != uint(i+1) {
			t.Errorf("failed owners %v, want 1 to %d in order", report.OwnerIDsFailed, silent)
			break
		}
	}
}

// Two real passes in a row over an endpoint that holds its connection and one
// that works: neither pass waits for the first, so the next one starts.
func TestNotifyPassEndsAndRunsAgainPastAnEndpointThatHoldsItsConnection(t *testing.T) {
	now := time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC)
	holding, _ := newSwitchingEndpoint(t)
	var received atomic.Int32
	working := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received.Add(1) }))
	defer working.Close()

	for pass := int32(1); pass <= 2; pass++ {
		repo, logs := slowEndpointFixture(now, []string{holding, working.URL})
		service := newTestNotifyService(repo, logs, stubDecryptor{}, NewWebhookDeliverer(false, permissiveWebhookPolicy()))
		done := make(chan NotifyReport, 1)
		go func() {
			report, _ := service.RunOnce(context.Background(), now, time.UTC, false)
			done <- report
		}()
		select {
		case report := <-done:
			if report.Sent != 1 || report.Failed != 1 || received.Load() != pass {
				t.Errorf("pass %d: %+v with %d requests at the working endpoint, want one sent and one failed", pass, report, received.Load())
			}
		case <-time.After(webhookDeliveryTimeout / 2):
			t.Fatalf("pass %d has not ended after %s", pass, webhookDeliveryTimeout/2)
		}
	}
}

// stoppingDeliverer stops the server while its request is on the wire.
type stoppingDeliverer struct{ stop context.CancelFunc }

func (deliverer stoppingDeliverer) Deliver(ctx context.Context, _ string, _ WebhookPayload) error {
	deliverer.stop()
	<-ctx.Done()
	return ctx.Err()
}

// The claim is taken before the request, so a stop that cut the request off and
// kept the claim would lose the reminder for the whole cycle.
func TestNotifyPassCutOffByAStopLeavesTheReminderForTheNext(t *testing.T) {
	fixture := newWebhookRevocationFixture(t, "notify-cut-off-by-a-stop")
	logs := stubLogReader{byUser: map[uint][]models.DailyLog{fixture.ownerID: fixture.logs}}
	disclaimer := stubDisclaimer{text: "not medical advice"}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	report, err := NewWebhookNotifyService(fixture.repo, logs, stubDecryptor{}, stoppingDeliverer{stop: stop}, disclaimer).RunOnce(ctx, fixture.now, time.UTC, false)
	if err != nil || report.Due != 1 || report.Failed != 1 {
		t.Fatalf("the pass the stop cut off: %+v, %v; want its one reminder failed", report, err)
	}

	report, deliverer := fixture.runPass(t, nil)
	if report.Sent != 1 || len(deliverer.deliveries()) != 1 {
		t.Errorf("the next pass: %+v with %d requests, want the reminder sent", report, len(deliverer.deliveries()))
	}
}

func TestNotifyPassStartsNoOwnerAfterAStop(t *testing.T) {
	now := time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC)
	addresses := make([]string, 3*notifyPassConcurrency)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("https://owner-%d.example/hook", i+1)
	}
	repo, logs := slowEndpointFixture(now, addresses)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	report, err := newTestNotifyService(repo, logs, stubDecryptor{}, stoppingDeliverer{stop: stop}).RunOnce(ctx, now, time.UTC, false)
	if err != nil || report.OwnersScanned == 0 || report.OwnersScanned > notifyPassConcurrency {
		t.Errorf("the stopped pass went through %d of %d owners (%v), want at most %d", report.OwnersScanned, len(addresses), err, notifyPassConcurrency)
	}
}

type panickingDeliverer struct{}

func (panickingDeliverer) Deliver(context.Context, string, WebhookPayload) error {
	panic("deliverer broke")
}

// The scheduler recovers a panicking pass on the goroutine that called it.
func TestNotifyPassRaisesAWorkersPanicOnTheCaller(t *testing.T) {
	now := time.Date(2026, 4, 5, 9, 0, 0, 0, time.UTC)
	repo, logs := slowEndpointFixture(now, []string{"https://a.example/hook", "https://b.example/hook"})
	var recovered any
	captureLogOutput(t, func() {
		defer func() { recovered = recover() }()
		_, _ = newTestNotifyService(repo, logs, stubDecryptor{}, panickingDeliverer{}).RunOnce(context.Background(), now, time.UTC, false)
	})
	if recovered != "deliverer broke" {
		t.Errorf("recovered %v on the calling goroutine, want the deliverer's panic", recovered)
	}
}
