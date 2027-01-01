package services

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// fixedURLDecryptor sends every owner's reminders to one address.
type fixedURLDecryptor string

func (address fixedURLDecryptor) DecryptWebhookURL(uint, string) (string, error) {
	return string(address), nil
}

// quickDeliverer is the production deliverer with a short wait for an answer.
func quickDeliverer(t *testing.T) WebhookDeliverer {
	t.Helper()
	client := newWebhookDelivererWithResolver(false, permissiveWebhookPolicy(), fakeResolver{})
	transport, ok := client.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the deliverer's transport is a %T", client.httpClient.Transport)
	}
	transport.ResponseHeaderTimeout = 200 * time.Millisecond
	return client
}

// newReceiver reads each request in full, counts it, and answers with answer.
func newReceiver(t *testing.T, answer http.HandlerFunc) (address string, received *atomic.Int32) {
	t.Helper()
	received = &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		received.Add(1)
		answer(writer, request)
	}))
	t.Cleanup(server.Close)
	return server.URL, received
}

func hangUp(writer http.ResponseWriter, answer string) {
	conn, _, err := http.NewResponseController(writer).Hijack()
	if err != nil {
		return
	}
	_, _ = io.WriteString(conn, answer)
	_ = conn.Close()
}

// Every pass runs against one real database, so a reminder the first pass gave
// back is sent again by the second.
func runTwoPasses(t *testing.T, name string, address string) (first NotifyReport, second NotifyReport) {
	t.Helper()
	fixture := newWebhookRevocationFixture(t, name)
	service := NewWebhookNotifyService(fixture.repo, &revokingLogReader{logs: fixture.logs}, fixedURLDecryptor(address), quickDeliverer(t), stubDisclaimer{text: "not medical advice"})
	reports := make([]NotifyReport, 2)
	for i := range reports {
		report, err := service.RunOnce(context.Background(), fixture.now, time.UTC, false)
		if err != nil {
			t.Fatalf("pass %d: %v", i+1, err)
		}
		reports[i] = report
	}
	return reports[0], reports[1]
}

// Whether a receiver that gave no answer took the message is unknown, so a
// second copy may be a duplicate and is not sent.
func TestAReminderTheReceiverNeverAnsweredIsSentOnce(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"no-answer-in-time": func(_ http.ResponseWriter, request *http.Request) { <-request.Context().Done() },
		"connection-closed": func(writer http.ResponseWriter, _ *http.Request) { hangUp(writer, "") },
		"no-http-answer":    func(writer http.ResponseWriter, _ *http.Request) { hangUp(writer, "SSH-2.0-other\r\n") },
		"answer-breaks-off-in-silence": func(writer http.ResponseWriter, request *http.Request) {
			conn, _, err := http.NewResponseController(writer).Hijack()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n")
			_, _ = io.Copy(io.Discard, conn)
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			address, received := newReceiver(t, answer)
			first, second := runTwoPasses(t, "unconfirmed-"+name, address)
			if got := received.Load(); got != 1 {
				t.Errorf("the receiver got the reminder %d times over two passes, want once", got)
			}
			if first.Due != 1 || first.Sent != 0 || first.Failed != 0 {
				t.Errorf("first pass %+v, want the one reminder neither sent nor failed", first)
			}
			if second.Due != 0 || second.Failed != 0 {
				t.Errorf("second pass %+v, want nothing due", second)
			}
		})
	}
}

// An answer that is not a 2xx says the reminder was not taken; a connection that
// was never made carried none. Each is tried again.
func TestAReminderTheReceiverRefusedIsSentAgain(t *testing.T) {
	refusals := map[string]http.HandlerFunc{
		"status": func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusServiceUnavailable) },
		"redirect": func(writer http.ResponseWriter, request *http.Request) {
			http.Redirect(writer, request, "/elsewhere", http.StatusFound)
		},
	}
	for name, answer := range refusals {
		t.Run(name, func(t *testing.T) {
			address, received := newReceiver(t, answer)
			first, second := runTwoPasses(t, "refused-"+name, address)
			if first.Failed != 1 || second.Failed != 1 || received.Load() != 2 {
				t.Errorf("passes %+v and %+v with %d requests, want the reminder failed and tried again", first, second, received.Load())
			}
		})
	}

	t.Run("unreachable", func(t *testing.T) {
		closed := httptest.NewServer(http.NotFoundHandler())
		closed.Close()
		first, second := runTwoPasses(t, "refused-unreachable", closed.URL)
		if first.Failed != 1 || second.Failed != 1 {
			t.Errorf("passes %+v and %+v, want the reminder failed and tried again", first, second)
		}
	})
}
