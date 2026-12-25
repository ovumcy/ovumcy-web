package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func TestASVS_V12_3_1_BootRefusesABadWebhookPolicySetting(t *testing.T) {
	for _, testCase := range []struct{ key, value string }{
		{"WEBHOOK_ALLOW_HTTP", "onn"},
		{"WEBHOOK_ALLOWED_PORTS", "443,"},
		{"WEBHOOK_ALLOWED_PORTS", "0"},
		{"WEBHOOK_ALLOWED_PORTS", "70000"},
		{"WEBHOOK_ALLOWED_PORTS", "443;80"},
		{"WEBHOOK_ALLOWED_PORTS", "any,443"},
	} {
		t.Run(testCase.key+"="+testCase.value, func(t *testing.T) {
			t.Setenv(testCase.key, testCase.value)
			_, err := resolveWebhookURLPolicy()
			if err == nil || !strings.Contains(err.Error(), testCase.key) || !strings.Contains(err.Error(), testCase.value) {
				t.Fatalf("got %v, want a refusal naming %s and %q", err, testCase.key, testCase.value)
			}
		})
	}
}

func TestASVS_V12_3_1_WebhookPolicyBootConfigDefaultsStrictAndWarnsOnWidening(t *testing.T) {
	for _, testCase := range []struct {
		name, allowHTTP, ports string
		warnings               []string
	}{
		{"default", "", "", nil},
		{"subset of the default", "", "443", nil},
		{"http", "true", "", []string{"WEBHOOK_ALLOW_HTTP=true"}},
		{"any port", "", "any", []string{"WEBHOOK_ALLOWED_PORTS=any"}},
		{"another port", "", "443,9000", []string{"WEBHOOK_ALLOWED_PORTS=[443 9000]"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("WEBHOOK_ALLOW_HTTP", testCase.allowHTTP)
			t.Setenv("WEBHOOK_ALLOWED_PORTS", testCase.ports)
			policy, err := resolveWebhookURLPolicy()
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if testCase.allowHTTP == "" && testCase.ports == "" && (policy.AllowHTTP || policy.AnyPort || len(policy.Ports) != 0) {
				t.Fatalf("unset settings gave %+v, want the zero value", policy)
			}
			warnings := webhookURLPolicyWarnings(policy)
			if len(warnings) != len(testCase.warnings) {
				t.Fatalf("warnings = %q, want %d", warnings, len(testCase.warnings))
			}
			for index, want := range testCase.warnings {
				if !strings.HasPrefix(warnings[index], "WARNING: "+want) {
					t.Errorf("warning %q does not start with %q", warnings[index], want)
				}
			}
		})
	}
}

type capturingWebhookRepo struct{ saved models.WebhookSettingsColumns }

func (repo *capturingWebhookRepo) SaveWebhookSettings(_ context.Context, _ uint, columns models.WebhookSettingsColumns) error {
	repo.saved = columns
	return nil
}

func (repo *capturingWebhookRepo) LoadSettingsByID(context.Context, uint) (models.User, error) {
	return models.User{}, nil
}

func (repo *capturingWebhookRepo) RemoveWebhookDestination(context.Context, uint, ...int) error {
	return nil
}

type stubWebhookLister struct {
	records []models.WebhookNotifyRecord
	err     error
}

func (lister stubWebhookLister) ListAllForNotify(context.Context) ([]models.WebhookNotifyRecord, error) {
	return lister.records, lister.err
}

func TestASVS_V1_3_6_BootLogsOnlyTheCountOfRefusedAddresses(t *testing.T) {
	const secretKey = "test-secret-key-32-bytes-padding!"
	// A row is encrypted through the settings service's own save, under a
	// policy that allows it.
	record := func(id uint, address string) models.WebhookNotifyRecord {
		t.Helper()
		capture := &capturingWebhookRepo{}
		writer := services.NewWebhookSettingsService(capture, []byte(secretKey)).
			WithURLPolicy(services.WebhookURLPolicy{AllowHTTP: true, AnyPort: true})
		if err := writer.SaveWebhookSettings(context.Background(), id, services.WebhookSettingsUpdate{Enabled: true, URL: address}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		return models.WebhookNotifyRecord{ID: id, WebhookURL: capture.saved.EncryptedURL, WebhookEnabled: true}
	}
	settings := services.NewWebhookSettingsService(&capturingWebhookRepo{}, []byte(secretKey))

	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	run := func(lister stubWebhookLister) string {
		output.Reset()
		logPolicyRefusedWebhooks(context.Background(), lister, settings)
		return output.String()
	}

	got := run(stubWebhookLister{records: []models.WebhookNotifyRecord{
		record(11, "http://secret-host.test/topic"),
		record(12, "https://secret-host.test:8080/topic"),
		record(13, "https://fine.test/topic"),
	}})
	for _, want := range []string{"WARNING: 2 stored and enabled", "WEBHOOK_ALLOW_HTTP", "WEBHOOK_ALLOWED_PORTS"} {
		if !strings.Contains(got, want) {
			t.Errorf("count line %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "secret-host") || strings.Contains(got, "/topic") {
		t.Errorf("count line carries an address: %q", got)
	}
	if got := run(stubWebhookLister{records: []models.WebhookNotifyRecord{record(13, "https://fine.test/topic")}}); got != "" {
		t.Errorf("no refused address must log nothing, got %q", got)
	}
	if got := run(stubWebhookLister{err: errors.New("boom")}); strings.Count(got, "\n") != 1 || !strings.Contains(got, "check skipped") {
		t.Errorf("read failure must log one line, got %q", got)
	}
}
