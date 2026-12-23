package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// ASVS V12.3.1: the whole `ovumcy notify` command, from its arguments to the
// endpoint. The address was stored while http and any port were allowed; a pass
// under the default policy must not reach it, and the same pass under the wider
// policy must, or the first half would prove nothing.
func TestASVS_V12_3_1_NotifySendsOnlyWhereItsPolicyAllows(t *testing.T) {
	var delivered atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { delivered.Add(1) }))
	defer endpoint.Close()

	databasePath := createCLIUsersDatabase(t)
	owner := createCLIUsersUser(t, databasePath, "notify-policy@example.com", "Owner", models.RoleOwner, true, time.Now().UTC())
	fencePath := armOperatorFence(t, databasePath)
	if err := runWebhookCommandWithFence(sqliteConfig(databasePath), testNotifySecretKey, fencePath, permissiveWebhookPolicy(),
		[]string{"set", owner.Email, "--enabled=true", "--url-stdin"}, strings.NewReader(endpoint.URL+"/topic\n"), &bytes.Buffer{}); err != nil {
		t.Fatalf("webhook set: %v", err)
	}
	withNotifyRepositories(t, databasePath, fencePath, func(repositories *db.Repositories, _ *services.CalendarFeedRestoreFence) {
		start := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -9)
		if err := repositories.DailyLogs.Create(context.Background(), &models.DailyLog{UserID: owner.ID, Date: start, IsPeriod: true, CycleStart: true}); err != nil {
			t.Fatalf("seed the cycle start: %v", err)
		}
		// Day 11 covers a run that crosses midnight UTC.
		for _, day := range []int{10, 11} {
			if err := repositories.CycleDayReminders.Create(context.Background(), owner.ID, models.CycleDayReminderInput{CycleDay: day}); err != nil {
				t.Fatalf("seed the reminder: %v", err)
			}
		}
	})

	notify := func(policy services.WebhookURLPolicy) string {
		t.Helper()
		var output bytes.Buffer
		if err := runNotifyOperatorCommand(sqliteConfig(databasePath), fencePath, testNotifySecretKey, "en", time.UTC, false, policy, false, nil, &output); err != nil {
			t.Fatalf("notify: %v", err)
		}
		return output.String()
	}
	if report := notify(services.WebhookURLPolicy{}); delivered.Load() != 0 {
		t.Fatalf("notify under the default policy sent to %s: %s", endpoint.URL, report)
	}
	if report := notify(permissiveWebhookPolicy()); delivered.Load() != 1 {
		t.Fatalf("control: notify under the wider policy sent %d reminder(s), want 1: %s", delivered.Load(), report)
	}
}
