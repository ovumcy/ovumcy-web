package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// permissiveWebhookPolicy is for tests whose subject is not the URL policy.
func permissiveWebhookPolicy() WebhookURLPolicy {
	return WebhookURLPolicy{AllowHTTP: true, AnyPort: true}
}

func checkWebhookPolicy(t *testing.T, policy WebhookURLPolicy, raw string) error {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return policy.Check(parsed)
}

// The zero value is what an unwired constructor holds, so it must be the strict
// default.
func TestASVS_V12_3_1_ZeroValueWebhookPolicyIsStrict(t *testing.T) {
	t.Parallel()

	var zero WebhookURLPolicy
	cases := []struct {
		raw  string
		want error
	}{
		{"https://example.test/h", nil},
		{"HTTPS://example.test:443/h", nil},
		{"https://example.test:8443/h", nil},
		{"http://example.test/h", ErrWebhookURLSchemeNotAllowed},
		{"http://example.test:443/h", ErrWebhookURLSchemeNotAllowed},
		{"ftp://example.test/h", ErrWebhookURLSchemeNotAllowed},
		{"https://example.test:80/h", ErrWebhookURLPortNotAllowed},
		{"https://example.test:22/h", ErrWebhookURLPortNotAllowed},
	}
	for _, testCase := range cases {
		if err := checkWebhookPolicy(t, zero, testCase.raw); !errors.Is(err, testCase.want) {
			t.Errorf("%s: got %v, want %v", testCase.raw, err, testCase.want)
		}
	}

	unwired := NewWebhookSettingsService(&stubWebhookRepo{}, []byte(webhookTestSecretKey))
	err := unwired.SaveWebhookSettings(context.Background(), 1, WebhookSettingsUpdate{Enabled: true, URL: "http://example.test/h"})
	if !errors.Is(err, ErrWebhookURLSchemeNotAllowed) {
		t.Errorf("unwired settings service: got %v, want the scheme refusal", err)
	}
}

func TestASVS_V1_3_6_EachSettingWidensOnlyWhatItNames(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		allowHTTP bool
		ports     string
		raw       string
		want      error
	}{
		{"allow http default port", true, "", "http://h.test/", nil},
		{"allow http keeps port set", true, "", "http://h.test:8080/", ErrWebhookURLPortNotAllowed},
		{"allow http keeps 443", true, "", "https://h.test/", nil},
		{"list replaces the default", false, "9000", "https://h.test/", ErrWebhookURLPortNotAllowed},
		{"list allows its port", false, " 443 , 9000 ", "https://h.test:9000/", nil},
		{"list does not allow http", false, "80", "http://h.test/", ErrWebhookURLSchemeNotAllowed},
		{"list drops port 80", true, "443", "http://h.test/", ErrWebhookURLPortNotAllowed},
		{"any port", false, "any", "https://h.test:22/", nil},
		{"any port keeps scheme", false, "any", "http://h.test:22/", ErrWebhookURLSchemeNotAllowed},
	}
	for _, testCase := range cases {
		policy, err := ParseWebhookAllowedPorts(WebhookURLPolicy{AllowHTTP: testCase.allowHTTP}, testCase.ports)
		if err != nil {
			t.Fatalf("%s: parse: %v", testCase.name, err)
		}
		if got := checkWebhookPolicy(t, policy, testCase.raw); !errors.Is(got, testCase.want) {
			t.Errorf("%s: got %v, want %v", testCase.name, got, testCase.want)
		}
	}

	for _, bad := range []string{"443,", ",443", "0", "70000", "443;80", "any,443", "-1", "https"} {
		if _, err := ParseWebhookAllowedPorts(WebhookURLPolicy{}, bad); err == nil {
			t.Errorf("WEBHOOK_ALLOWED_PORTS=%q must be refused", bad)
		}
	}

	if (WebhookURLPolicy{Ports: []int{443, 8443}}).WidensPorts() {
		t.Error("a subset of 443/8443 widens nothing")
	}
	if !(WebhookURLPolicy{Ports: []int{443, 80}}).WidensPorts() {
		t.Error("port 80 widens the set")
	}
}

func TestASVS_V1_3_6_SaveRefusesANewDisallowedAddress(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		raw  string
		want error
	}{
		{"http://h.test/x", ErrWebhookURLSchemeNotAllowed},
		{"https://h.test:8080/x", ErrWebhookURLPortNotAllowed},
		{"https://h.test/x", nil},
	} {
		for _, enabled := range []bool{true, false} {
			repo := &stubWebhookRepo{}
			svc := NewWebhookSettingsService(repo, []byte(webhookTestSecretKey))
			err := svc.SaveWebhookSettings(context.Background(), 1, WebhookSettingsUpdate{Enabled: enabled, URL: testCase.raw})
			wantSaves := 0
			if testCase.want == nil {
				wantSaves = 1
			}
			if !errors.Is(err, testCase.want) || repo.saveCalls != wantSaves {
				t.Errorf("%s enabled=%t: err=%v saves=%d, want %v and %d", testCase.raw, enabled, err, repo.saveCalls, testCase.want, wantSaves)
			}
		}
	}
}

// A refused address that is already stored must never trap its owner.
func TestASVS_V12_3_1_OwnerIsNotTrappedOnAStoredRefusedAddress(t *testing.T) {
	t.Parallel()

	const userID = uint(7)
	const stored = "http://h.test:8080/topic"

	cases := []struct {
		name          string
		storedEnabled bool
		update        WebhookSettingsUpdate
		want          error
	}{
		{"switch off", true, WebhookSettingsUpdate{Enabled: false, URL: stored}, nil},
		{"change kinds, delivery left on", true, WebhookSettingsUpdate{Enabled: true, URL: stored, NotifyPeriod: true}, nil},
		{"remove the address", true, WebhookSettingsUpdate{Enabled: false, URL: ""}, nil},
		{"replace it", true, WebhookSettingsUpdate{Enabled: true, URL: "https://h.test/topic"}, nil},
		{"switch on for the stored one", false, WebhookSettingsUpdate{Enabled: true, URL: stored}, ErrWebhookURLSchemeNotAllowed},
		{"replace with another refused one", true, WebhookSettingsUpdate{Enabled: true, URL: stored + "2"}, ErrWebhookURLSchemeNotAllowed},
	}
	for _, testCase := range cases {
		ciphertext := storeWebhookURLForForm(t, userID, stored)
		repo := &stubWebhookRepo{loadUser: models.User{WebhookURL: ciphertext, WebhookEnabled: testCase.storedEnabled}}
		svc := NewWebhookSettingsService(repo, []byte(webhookTestSecretKey))
		err := svc.SaveWebhookSettings(context.Background(), userID, testCase.update)
		if !errors.Is(err, testCase.want) {
			t.Errorf("%s: got %v, want %v", testCase.name, err, testCase.want)
			continue
		}
		wantSaves := 1
		if testCase.want != nil {
			wantSaves = 0
		}
		if got := repo.saveCalls + repo.removeCalls; got != wantSaves {
			t.Errorf("%s: %d writes, want %d", testCase.name, got, wantSaves)
		}
	}
}

func TestASVS_V1_3_6_DeliveryDoesNotDialADisallowedAddress(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()

	for _, testCase := range []struct {
		policy WebhookURLPolicy
		reason WebhookFailureReason
		want   error
	}{
		{WebhookURLPolicy{}, WebhookFailureSchemeNotAllowed, ErrWebhookURLSchemeNotAllowed},
		{WebhookURLPolicy{AllowHTTP: true}, WebhookFailurePortNotAllowed, ErrWebhookURLPortNotAllowed},
	} {
		var err error
		output := captureLogOutput(t, func() {
			err = NewWebhookDeliverer(false, testCase.policy).Deliver(context.Background(), server.URL+"/secret-topic", samplePayload())
		})
		if requests.Load() != 0 {
			t.Fatalf("%s: the refused server received a request", testCase.reason)
		}
		if !errors.Is(err, testCase.want) {
			t.Errorf("got %v, want %v", err, testCase.want)
		}
		if !strings.Contains(output, "webhook delivery skipped: reason="+string(testCase.reason)+" host=127.0.0.1") {
			t.Errorf("log %q lacks the %s line", output, testCase.reason)
		}
		if strings.Contains(output, "secret-topic") {
			t.Errorf("log carries the address: %q", output)
		}
	}

	// Control: the same server is reached once the policy allows it.
	if err := NewWebhookDeliverer(false, permissiveWebhookPolicy()).Deliver(context.Background(), server.URL, samplePayload()); err != nil || requests.Load() != 1 {
		t.Fatalf("control delivery: err=%v requests=%d", err, requests.Load())
	}
}

func TestASVS_V12_3_1_LedgerSaysWhyAStoredAddressIsNotSentTo(t *testing.T) {
	t.Parallel()

	const userID = uint(7)
	for _, testCase := range []struct {
		raw     string
		refusal WebhookURLRefusal
		state   EgressWebhookState
	}{
		{"http://h.test/topic", WebhookURLRefusedScheme, EgressWebhookRefusedScheme},
		{"https://h.test:8080/topic", WebhookURLRefusedPort, EgressWebhookRefusedPort},
		{"https://h.test/topic", WebhookURLNotRefused, ""},
	} {
		svc := NewWebhookSettingsService(&stubWebhookRepo{}, []byte(webhookTestSecretKey))
		display := svc.BuildWebhookURLDisplay(userID, storeWebhookURLForForm(t, userID, testCase.raw))
		if display.Refusal != testCase.refusal {
			t.Errorf("%s: refusal %q, want %q", testCase.raw, display.Refusal, testCase.refusal)
		}
		state := resolveIntrinsicWebhookState(EgressLedgerInput{WebhookEnabled: true, EncryptedWebhookURL: "stored"}, EgressCycleDayLedger{}, display, false)
		if testCase.state != "" && state != testCase.state {
			t.Errorf("%s: state %q, want %q", testCase.raw, state, testCase.state)
		}
		if testCase.state == "" && (state == EgressWebhookRefusedScheme || state == EgressWebhookRefusedPort) {
			t.Errorf("%s: allowed address read %q", testCase.raw, state)
		}
	}
}

func TestASVS_V12_3_1_BootCountsStoredEnabledRefusedAddresses(t *testing.T) {
	t.Parallel()

	svc := NewWebhookSettingsService(&stubWebhookRepo{}, []byte(webhookTestSecretKey))
	record := func(id uint, raw string, enabled bool) models.WebhookNotifyRecord {
		return models.WebhookNotifyRecord{ID: id, WebhookURL: storeWebhookURLForForm(t, id, raw), WebhookEnabled: enabled}
	}
	records := []models.WebhookNotifyRecord{
		record(1, "http://a.test/x", true),
		record(2, "https://b.test:8080/x", true),
		record(3, "http://c.test/x", false),
		record(4, "https://d.test/x", true),
		{ID: 5, WebhookURL: "not-a-ciphertext", WebhookEnabled: true},
	}
	if got := svc.CountPolicyRefusedDestinations(records); got != 2 {
		t.Errorf("count = %d, want 2", got)
	}
	if got := svc.CountPolicyRefusedDestinations(records[2:]); got != 0 {
		t.Errorf("count = %d, want 0", got)
	}
}

// Whatever cannot be judged is refused: a port number no integer holds, an
// address that does not parse, and a stored row that cannot be read to prove the
// address is the one already there.
func TestASVS_V1_3_6_UnjudgeableAddressIsRefused(t *testing.T) {
	t.Parallel()

	if err := checkWebhookPolicy(t, WebhookURLPolicy{}, "https://h.test:99999999999999999999/x"); !errors.Is(err, ErrWebhookURLPortNotAllowed) {
		t.Errorf("overlong port: got %v, want the port refusal", err)
	}
	if err := permissiveWebhookPolicy().checkSave("https://h.test:port/x", true, "", false); !errors.Is(err, ErrWebhookURLInvalid) {
		t.Errorf("unparseable address: got %v, want %v", err, ErrWebhookURLInvalid)
	}

	for _, testCase := range []struct {
		name string
		repo *stubWebhookRepo
	}{
		{"row does not load", &stubWebhookRepo{loadErr: errors.New("load boom")}},
		{"address does not decrypt", &stubWebhookRepo{loadUser: models.User{WebhookURL: "not-a-ciphertext", WebhookEnabled: true}}},
	} {
		svc := NewWebhookSettingsService(testCase.repo, []byte(webhookTestSecretKey))
		err := svc.SaveWebhookSettings(context.Background(), 7, WebhookSettingsUpdate{Enabled: true, URL: "http://h.test/topic"})
		if !errors.Is(err, ErrWebhookURLSchemeNotAllowed) || testCase.repo.saveCalls != 0 {
			t.Errorf("%s: err=%v saves=%d, want the scheme refusal and no save", testCase.name, err, testCase.repo.saveCalls)
		}
	}
}
