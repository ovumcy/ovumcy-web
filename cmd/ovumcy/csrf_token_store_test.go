package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/csrf"
)

// newCSRFStoreProbeApp mounts the REAL production csrfMiddlewareConfig with its
// storage swapped for a small bounded one, so a few hundred requests reach the
// cap the production wiring sets at csrfTokenStoreCapacity.
func newCSRFStoreProbeApp(t *testing.T, capacity int) (*fiber.App, *boundedTokenStore) {
	t.Helper()

	handler := newRateLimitTestHandler(t)
	config := csrfMiddlewareConfig(false, handler)
	store := newBoundedTokenStore(capacity)
	config.Storage = store

	app := fiber.New(fiberConfig(proxySettings{}, handler))
	app.Use(csrf.New(config))
	app.Get(csrfProbeTokenPath, func(c fiber.Ctx) error {
		return c.SendString(csrf.TokenFromContext(c))
	})
	app.Post(csrfProbeMutatingPath, func(c fiber.Ctx) error {
		return c.SendStatus(http.StatusOK)
	})
	return app, store
}

func issueCookielessCSRFToken(t *testing.T, app *fiber.App) csrfProbeCredentials {
	t.Helper()

	response, err := app.Test(httptest.NewRequest(http.MethodGet, csrfProbeTokenPath, nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("cookieless GET failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read csrf token body: %v", err)
	}
	cookies := response.Cookies()
	if len(cookies) != 1 || strings.TrimSpace(string(body)) == "" {
		t.Fatalf("a cookieless GET must answer one CSRF cookie and a token, got %d cookies", len(cookies))
	}
	return csrfProbeCredentials{token: strings.TrimSpace(string(body)), cookie: cookies[0].Name + "=" + cookies[0].Value}
}

func submitWithCSRFCredentials(t *testing.T, app *fiber.App, credentials csrfProbeCredentials) int {
	t.Helper()
	status, _ := submitLoggedWithCSRFCredentials(t, app, credentials)
	return status
}

// submitLoggedWithCSRFCredentials also returns what the security-event stream
// logged, so a refusal can be tied to the storage miss and not another check.
func submitLoggedWithCSRFCredentials(t *testing.T, app *fiber.App, credentials csrfProbeCredentials) (int, string) {
	t.Helper()

	originalWriter := log.Writer()
	defer log.SetOutput(originalWriter)
	var logged bytes.Buffer
	log.SetOutput(&logged)

	form := url.Values{"csrf_token": {credentials.token}}
	request := httptest.NewRequest(http.MethodPost, csrfProbeMutatingPath, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", credentials.cookie)
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("csrf submission failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, logged.String()
}

// Each GET without a CSRF cookie is issued and stores a token, so an
// unauthenticated client grows the store with plain page loads. The store must
// stop at its cap however many such requests arrive. The count is asserted equal
// to the cap, not merely below it: an empty store would also be "within" it.
func TestCSRFTokenStoreStaysWithinItsCapUnderCookielessGETs(t *testing.T) {
	const capacity = 25
	app, store := newCSRFStoreProbeApp(t, capacity)

	for range capacity * 8 {
		request := httptest.NewRequest(http.MethodGet, csrfProbeTokenPath, nil)
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("cookieless GET failed: %v", err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("cookieless GET answered %d, want 200", response.StatusCode)
		}
		if got := store.Len(); got > capacity {
			t.Fatalf("token store holds %d entries after a cookieless GET, cap is %d", got, capacity)
		}
	}
	if got := store.Len(); got != capacity {
		t.Fatalf("token store holds %d entries after %d cookieless GETs, want exactly the cap %d", got, capacity*8, capacity)
	}
}

// An evicted token is an ordinary refusal: the form that carries it is answered
// 403 by the CSRF middleware, and the newest token — still stored — is accepted.
func TestEvictedCSRFTokenIsRefusedAndALiveOneIsAccepted(t *testing.T) {
	const capacity = 3
	app, store := newCSRFStoreProbeApp(t, capacity)

	oldest := issueCookielessCSRFToken(t, app)
	if status := submitWithCSRFCredentials(t, app, oldest); status != http.StatusOK {
		t.Fatalf("a stored token was answered %d, want 200 (the positive control)", status)
	}
	for range capacity {
		issueCookielessCSRFToken(t, app)
	}
	newest := issueCookielessCSRFToken(t, app)

	if got := store.Len(); got != capacity {
		t.Fatalf("token store holds %d entries, want the cap %d", got, capacity)
	}
	status, logged := submitLoggedWithCSRFCredentials(t, app, oldest)
	if status != http.StatusForbidden {
		t.Fatalf("an evicted token was answered %d, want the CSRF refusal 403", status)
	}
	if !strings.Contains(logged, `reason="missing token"`) {
		t.Fatalf("the refusal did not come from the storage miss; logged: %q", logged)
	}
	if status := submitWithCSRFCredentials(t, app, newest); status != http.StatusOK {
		t.Fatalf("the newest token was answered %d, want 200", status)
	}
}

// The mount in production carries the bounded store: a config that falls back
// to fiber's own unbounded in-memory storage would pass every test above.
func TestProductionCSRFConfigUsesTheBoundedTokenStore(t *testing.T) {
	for _, cookieSecure := range []bool{false, true} {
		store, ok := csrfMiddlewareConfig(cookieSecure, nil).Storage.(*boundedTokenStore)
		if !ok || store == nil {
			t.Fatalf("csrfMiddlewareConfig(cookieSecure=%t).Storage = %T, want *boundedTokenStore", cookieSecure, csrfMiddlewareConfig(cookieSecure, nil).Storage)
		}
		if store.capacity != csrfTokenStoreCapacity || store.capacity <= 0 {
			t.Fatalf("token store capacity = %d, want csrfTokenStoreCapacity = %d", store.capacity, csrfTokenStoreCapacity)
		}
	}
}

func TestBoundedTokenStoreReportsLiveEvictionsOncePerMinute(t *testing.T) {
	var logged bytes.Buffer
	original := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(original) })

	store := newAuditedBoundedTokenStore(2, true)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	value := []byte("+")
	lines := func() []string {
		var out []string
		for _, line := range strings.Split(logged.String(), "\n") {
			if strings.Contains(line, `action="csrf.token_store"`) {
				out = append(out, line)
			}
		}
		return out
	}

	for _, key := range []string{"a", "b", "c", "d", "e"} {
		_ = store.Set(key, value, time.Hour)
	}
	got := lines()
	if len(got) != 1 || !strings.Contains(got[0], `outcome="live_evicted" count="1"`) {
		t.Fatalf("first flood: want one line with count 1, got %q", got)
	}
	for _, secret := range []string{`"a"`, `"b"`, `"c"`, `"d"`, `"e"`} {
		if strings.Contains(got[0], "key="+secret) {
			t.Fatalf("the line carries a key: %s", got[0])
		}
	}

	clock = clock.Add(10 * time.Second)
	_ = store.Set("f", value, time.Hour)
	_ = store.Set("g", value, time.Hour)
	if got := lines(); len(got) != 1 {
		t.Fatalf("a second burst inside the minute added lines: %q", got)
	}

	clock = clock.Add(2 * time.Minute)
	_ = store.Set("h", value, time.Hour)
	got = lines()
	if len(got) != 2 || !strings.Contains(got[1], `count="5"`) {
		t.Fatalf("after the minute: want a second line with count 5 (4 held back + 1), got %q", got)
	}
}

func TestBoundedTokenStoreStaysSilentWithoutAuditOrWhenOnlyExpiredEntriesGo(t *testing.T) {
	var logged bytes.Buffer
	original := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(original) })

	quiet := newAuditedBoundedTokenStore(1, false)
	_ = quiet.Set("a", []byte("+"), time.Hour)
	_ = quiet.Set("b", []byte("+"), time.Hour)

	audited := newAuditedBoundedTokenStore(1, true)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	audited.now = func() time.Time { return clock }
	_ = audited.Set("a", []byte("+"), time.Minute)
	clock = clock.Add(2 * time.Minute)
	_ = audited.Set("b", []byte("+"), time.Minute)

	if logged.Len() != 0 {
		t.Fatalf("unexpected line: %s", logged.String())
	}
}

func TestBoundedTokenStoreConcurrentSetGetDelete(t *testing.T) {
	store := newBoundedTokenStore(16)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				key := strconv.Itoa((worker*31 + i) % 40)
				_ = store.Set(key, []byte("+"), time.Hour)
				_, _ = store.Get(key)
				if i%3 == 0 {
					_ = store.Delete(key)
				}
				if store.Len() > 16 {
					t.Errorf("store grew past its cap")
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if got := store.Len(); got > 16 {
		t.Fatalf("store holds %d entries, cap 16", got)
	}
}

func TestBoundedTokenStoreDropsExpiredEntriesBeforeLiveOnes(t *testing.T) {
	store := newBoundedTokenStore(2)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	value := []byte("+")

	_ = store.Set("short", value, time.Minute)
	clock = clock.Add(30 * time.Second)
	_ = store.Set("long", value, time.Hour)
	clock = clock.Add(2 * time.Minute)

	if got, _ := store.Get("short"); got != nil {
		t.Fatal("an expired entry was still served")
	}
	_ = store.Set("third", value, time.Hour)

	for _, key := range []string{"long", "third"} {
		if got, _ := store.Get(key); got == nil {
			t.Fatalf("live entry %q was evicted while an expired one could have gone", key)
		}
	}
	if got := store.Len(); got != 2 {
		t.Fatalf("store holds %d entries, want 2", got)
	}
}

func TestBoundedTokenStoreRefreshKeepsAnEntryAheadOfOlderOnes(t *testing.T) {
	store := newBoundedTokenStore(2)
	value := []byte("+")

	_ = store.Set("a", value, time.Hour)
	_ = store.Set("b", value, time.Hour)
	_ = store.Set("a", value, time.Hour) // refreshed: now the newest
	_ = store.Set("c", value, time.Hour) // evicts the least recently written, b

	if got, _ := store.Get("b"); got != nil {
		t.Fatal("the least recently written entry survived at capacity")
	}
	for _, key := range []string{"a", "c"} {
		if got, _ := store.Get(key); got == nil {
			t.Fatalf("entry %q was evicted", key)
		}
	}
	_ = store.Delete("a")
	if got := store.Len(); got != 1 {
		t.Fatalf("store holds %d entries after a delete, want 1", got)
	}
	_ = store.Reset()
	if got := store.Len(); got != 0 {
		t.Fatalf("store holds %d entries after a reset, want 0", got)
	}
}

// A write at capacity drops the expired front entry itself, without a read
// having found it expired first, and keeps the live ones.
func TestBoundedTokenStoreWriteAtCapacityDropsExpiredFrontEntry(t *testing.T) {
	store := newBoundedTokenStore(2)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return clock }
	value := []byte("+")

	_ = store.Set("short", value, time.Minute)
	_ = store.Set("long", value, time.Hour)
	clock = clock.Add(2 * time.Minute)
	_ = store.Set("third", value, time.Hour)

	if got, _ := store.Get("long"); got == nil {
		t.Fatal("a live entry was evicted while an expired one stood at the front")
	}
	if got := store.Len(); got != 2 {
		t.Fatalf("store holds %d entries, want 2", got)
	}
}

// The context-taking methods are what the middleware calls; they must reach the
// same bounded state, an empty key or value is ignored, and a store that cannot
// hold anything stores nothing instead of looping.
func TestBoundedTokenStoreContextMethodsAndDegenerateInputs(t *testing.T) {
	ctx := context.Background()
	store := newBoundedTokenStore(2)

	if err := store.SetWithContext(ctx, "k", []byte("+"), time.Hour); err != nil {
		t.Fatalf("SetWithContext: %v", err)
	}
	if got, err := store.GetWithContext(ctx, "k"); err != nil || string(got) != "+" {
		t.Fatalf("GetWithContext = %q, %v, want the stored value", got, err)
	}
	_ = store.Set("", []byte("+"), time.Hour)
	_ = store.Set("empty-value", nil, time.Hour)
	if got := store.Len(); got != 1 {
		t.Fatalf("store holds %d entries, want 1 (empty key and value are ignored)", got)
	}
	if err := store.DeleteWithContext(ctx, "k"); err != nil {
		t.Fatalf("DeleteWithContext: %v", err)
	}
	if got := store.Len(); got != 0 {
		t.Fatalf("DeleteWithContext left %d entries", got)
	}
	_ = store.Set("k", []byte("+"), time.Hour)
	if err := store.ResetWithContext(ctx); err != nil {
		t.Fatalf("ResetWithContext: %v", err)
	}
	if got := store.Len(); got != 0 {
		t.Fatalf("ResetWithContext left %d entries", got)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	empty := newBoundedTokenStore(0)
	_ = empty.Set("k", []byte("+"), time.Hour)
	if got := empty.Len(); got > 1 {
		t.Fatalf("a zero-capacity store holds %d entries", got)
	}
}
