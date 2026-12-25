package api

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// A transaction holds one connection of the pool, and on SQLite the write lock
// with it. A read or write inside it that goes through the pool asks for a
// second one, which the writers queued on that lock may all be holding: saves
// made at the same moment then stall until a busy timeout. With a pool of ONE
// connection the second one can never be had, so the fault shows on a single
// request, with no timing: the request waits for the pool.
//
// Every write route the app registers is sent here. A route with no case fails
// the test.

func TestNoWriteRouteNeedsASecondConnection(t *testing.T) {
	everyWriteRouteRunsOnOneConnection(t, false)
}

func TestNoWriteRouteNeedsASecondConnectionPostgres(t *testing.T) {
	everyWriteRouteRunsOnOneConnection(t, true)
}

const singleConnectionPassword = "StrongPass1"

type singleConnection struct {
	app      *fiber.App
	database *gorm.DB
	waits    func() int64
	accounts int
}

// singleConnectionAccount is one signed-in account of its own, so no case
// depends on what another left behind.
type singleConnectionAccount struct {
	*singleConnection
	user   models.User
	cookie string
}

func (fixture *singleConnection) account(t *testing.T, onboarded bool) singleConnectionAccount {
	t.Helper()
	fixture.accounts++
	user := createOnboardingTestUser(t, fixture.database, fmt.Sprintf("one-conn-%d@example.com", fixture.accounts), singleConnectionPassword, onboarded)
	return singleConnectionAccount{singleConnection: fixture, user: user, cookie: loginAndExtractAuthCookie(t, fixture.app, user.Email, singleConnectionPassword)}
}

// send makes one request and refuses it if anything waited for the pool: a
// failed second read whose error is swallowed answers 200 all the same.
func (account singleConnectionAccount) send(t *testing.T, method string, path string, contentType string, body string, want int) string {
	t.Helper()
	request, err := http.NewRequest(method, path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cookie", account.cookie)
	before := account.waits()
	response, err := account.app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	if waited := account.waits() - before; waited != 0 {
		t.Errorf("%s %s asked for a second connection %d time(s) while holding one (status %d): %s", method, path, waited, response.StatusCode, raw)
	}
	if response.StatusCode != want {
		t.Errorf("%s %s = %d, want %d: %s", method, path, response.StatusCode, want, raw)
	}
	return string(raw)
}

func (account singleConnectionAccount) json(t *testing.T, method string, path string, body string, want int) string {
	t.Helper()
	return account.send(t, method, path, "application/json", body, want)
}

// dayForm sends a day write as the rendered form does, with what it was shown.
func (account singleConnectionAccount) dayForm(t *testing.T, method string, date string, form url.Values, want int) {
	t.Helper()
	page := dayShownPage{app: account.app, db: account.database, cookie: account.cookie, user: account.user, date: date}
	form.Set("shown_day", page.shown(t))
	form.Set(dayFormAccountField, page.account(t))
	account.send(t, method, "/api/v1/days/"+date, "application/x-www-form-urlencoded", form.Encode(), want)
}

func (account singleConnectionAccount) update(t *testing.T, values map[string]any) {
	t.Helper()
	if err := account.database.Model(&models.User{}).Where("id = ?", account.user.ID).Updates(values).Error; err != nil {
		t.Fatalf("prepare account: %v", err)
	}
}

func (account singleConnectionAccount) firstID(t *testing.T, model any) uint {
	t.Helper()
	var id uint
	if err := account.database.Model(model).Where("user_id = ?", account.user.ID).Select("id").Order("id").Limit(1).Scan(&id).Error; err != nil || id == 0 {
		t.Fatalf("find the account's %T: id %d, %v", model, id, err)
	}
	return id
}

func (account singleConnectionAccount) symptom(t *testing.T) string {
	t.Helper()
	account.json(t, http.MethodPost, "/api/v1/symptoms", `{"name":"Own one","icon":"✨","color":"#112233"}`, http.StatusCreated)
	return fmt.Sprintf("/api/v1/symptoms/%d", account.firstID(t, &models.SymptomType{}))
}

func (account singleConnectionAccount) reminder(t *testing.T) string {
	t.Helper()
	account.json(t, http.MethodPost, "/api/v1/users/current/cycle-day-reminders", `{"cycle_day":3,"remind_at_hour":9,"label":"tea"}`, http.StatusOK)
	return fmt.Sprintf("/api/v1/users/current/cycle-day-reminders/%d", account.firstID(t, &models.CycleDayReminder{}))
}

const (
	singleConnectionDay  = "2026-03-10"
	singleConnectionHook = `{"webhook_enabled":true,"webhook_url":"https://example.com/hook","webhook_notify_period":true}`
)

// writeRouteCases drives each write route. The status is what says the request
// got as far as the case means it to: a write of the owner's data answers 2xx,
// and a refusal is expected only where this app cannot complete the route
// (no identity provider, no enrolled second factor, no code to redeem).
func writeRouteCases(fixture *singleConnection) map[string]func(t *testing.T) {
	signedIn := func(method string, path string, body string, want int) func(t *testing.T) {
		return func(t *testing.T) { fixture.account(t, true).json(t, method, path, body, want) }
	}
	password := `{"password":"` + singleConnectionPassword + `"}`
	dayPath := "/api/v1/days/" + singleConnectionDay

	return map[string]func(t *testing.T){
		"PUT /api/v1/days/:date": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.update(t, map[string]any{"auto_period_fill": true})
			// A period day with the fill on reads the settings for the running
			// period, and the inline answer reads them again.
			owner.dayForm(t, http.MethodPut, singleConnectionDay, url.Values{"is_period": {"true"}, "confirm_cycle_start": {"true"}}, http.StatusOK)
			owner.json(t, http.MethodPut, dayPath, `{"is_period":false,"mood":3}`, http.StatusOK)
		},
		"PATCH /api/v1/days/:date": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.update(t, map[string]any{"auto_period_fill": true})
			owner.dayForm(t, http.MethodPatch, singleConnectionDay, url.Values{"is_period": {"true"}, "base_is_period": {"false"}}, http.StatusOK)
		},
		"DELETE /api/v1/days/:date": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodPut, dayPath, `{"is_period":true}`, http.StatusOK)
			owner.dayForm(t, http.MethodDelete, singleConnectionDay, url.Values{}, http.StatusNoContent)
		},
		"POST /api/v1/days/:date/cycle-start": signedIn(http.MethodPost, dayPath+"/cycle-start", `{}`, http.StatusOK),

		"POST /api/v1/symptoms": func(t *testing.T) { fixture.account(t, true).symptom(t) },
		"PATCH /api/v1/symptoms/:id": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodPatch, owner.symptom(t), `{"name":"Renamed","icon":"✨","color":"#112233"}`, http.StatusOK)
		},
		"DELETE /api/v1/symptoms/:id": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodDelete, owner.symptom(t), "", http.StatusOK)
		},
		"POST /api/v1/symptoms/:id/restore": func(t *testing.T) {
			owner := fixture.account(t, true)
			path := owner.symptom(t)
			owner.json(t, http.MethodDelete, path, "", http.StatusOK)
			owner.json(t, http.MethodPost, path+"/restore", "", http.StatusOK)
		},

		"POST /api/v1/users/current/cycle-day-reminders": func(t *testing.T) { fixture.account(t, true).reminder(t) },
		"PATCH /api/v1/users/current/cycle-day-reminders/:id": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodPatch, owner.reminder(t), `{"cycle_day":4,"remind_at_hour":9,"label":""}`, http.StatusOK)
		},
		"DELETE /api/v1/users/current/cycle-day-reminders/:id": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodDelete, owner.reminder(t), "", http.StatusOK)
		},

		"POST /api/v1/users/current/webhook": signedIn(http.MethodPost, "/api/v1/users/current/webhook", singleConnectionHook, http.StatusOK),
		"DELETE /api/v1/users/current/webhook": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodPost, "/api/v1/users/current/webhook", singleConnectionHook, http.StatusOK)
			owner.json(t, http.MethodDelete, "/api/v1/users/current/webhook", "", http.StatusOK)
		},
		"POST /api/v1/users/current/webhook/test": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodPost, "/api/v1/users/current/webhook", singleConnectionHook, http.StatusOK)
			owner.json(t, http.MethodPost, "/api/v1/users/current/webhook/test", "", http.StatusOK)
		},

		"POST /api/v1/users/current/calendar-feed": signedIn(http.MethodPost, "/api/v1/users/current/calendar-feed", `{}`, http.StatusOK),
		"POST /api/v1/users/current/calendar-feed/rotate": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodPost, "/api/v1/users/current/calendar-feed", `{}`, http.StatusOK)
			owner.json(t, http.MethodPost, "/api/v1/users/current/calendar-feed/rotate", `{}`, http.StatusOK)
		},
		"DELETE /api/v1/users/current/calendar-feed": signedIn(http.MethodDelete, "/api/v1/users/current/calendar-feed", "", http.StatusOK),

		"PATCH /api/v1/users/current/profile":   signedIn(http.MethodPatch, "/api/v1/users/current/profile", `{"display_name":"A"}`, http.StatusOK),
		"PATCH /api/v1/users/current/interface": signedIn(http.MethodPatch, "/api/v1/users/current/interface", `{"language":"ru","theme":"dark"}`, http.StatusOK),
		"POST /api/v1/users/current/once-tips":  signedIn(http.MethodPost, "/api/v1/users/current/once-tips", `{"tip":"dashboard-first-tour"}`, http.StatusNoContent),
		"PATCH /api/v1/users/current/tracking":  signedIn(http.MethodPatch, "/api/v1/users/current/tracking", `{"track_bbt":true,"temperature_unit":"c","week_starts_on":"monday"}`, http.StatusOK),
		"POST /api/v1/users/current/timezone":   signedIn(http.MethodPost, "/api/v1/users/current/timezone", `{"timezone":"Europe/Belgrade"}`, http.StatusOK),
		"PATCH /api/v1/users/current/cycle": func(t *testing.T) {
			owner := fixture.account(t, true)
			// A moved start reads the day history inside the transaction.
			owner.json(t, http.MethodPatch, "/api/v1/users/current/cycle", `{"cycle_length":30,"period_length":5,"last_period_start":"2026-03-01"}`, http.StatusOK)
			owner.json(t, http.MethodPatch, "/api/v1/users/current/cycle", `{"last_period_start":"2026-03-03","usage_goal":"health"}`, http.StatusOK)
		},
		"PATCH /api/v1/users/current/reminders": signedIn(http.MethodPatch, "/api/v1/users/current/reminders", `{"reminder_lead_days":5}`, http.StatusOK),

		"POST /api/v1/imports/json": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.update(t, map[string]any{"last_period_start": nil})
			owner.json(t, http.MethodPost, "/api/v1/imports/json", `{"last_period_start":"2026-02-01","entries":[{"date":"2026-02-01","period":true,"symptoms":{},"other":["Own import"]}]}`, http.StatusOK)
		},

		"POST /api/v1/onboarding/steps/1": func(t *testing.T) {
			owner := fixture.account(t, false)
			owner.json(t, http.MethodPost, "/api/v1/onboarding/steps/1", `{"last_period_start":"2026-03-01"}`, http.StatusOK)
			owner.json(t, http.MethodPost, "/api/v1/onboarding/steps/1", `{"skip_last_period":true}`, http.StatusOK)
		},
		"POST /api/v1/onboarding/steps/2": func(t *testing.T) {
			owner := fixture.account(t, false)
			owner.json(t, http.MethodPost, "/api/v1/onboarding/steps/1", `{"last_period_start":"2026-03-01"}`, http.StatusOK)
			owner.json(t, http.MethodPost, "/api/v1/onboarding/steps/2", `{"cycle_length":28,"period_length":5,"auto_period_fill":true}`, http.StatusOK)
		},
		"POST /api/v1/onboarding/complete": func(t *testing.T) {
			owner := fixture.account(t, false)
			owner.json(t, http.MethodPost, "/api/v1/onboarding/steps/1", `{"last_period_start":"2026-03-01"}`, http.StatusOK)
			owner.json(t, http.MethodPost, "/api/v1/onboarding/complete", `{}`, http.StatusOK)
		},

		"POST /api/v1/users/current/data-wipe/validate": signedIn(http.MethodPost, "/api/v1/users/current/data-wipe/validate", password, http.StatusOK),
		"POST /api/v1/users/current/data-wipe":          signedIn(http.MethodPost, "/api/v1/users/current/data-wipe", password, http.StatusOK),
		"DELETE /api/v1/users/current":                  signedIn(http.MethodDelete, "/api/v1/users/current", password, http.StatusOK),

		"PUT /api/v1/users/current/password":       signedIn(http.MethodPut, "/api/v1/users/current/password", `{"current_password":"StrongPass1","new_password":"StrongPass2","confirm_password":"StrongPass2"}`, http.StatusOK),
		"POST /api/v1/users/current/recovery-code": signedIn(http.MethodPost, "/api/v1/users/current/recovery-code", password, http.StatusOK),
		"PUT /api/v1/users/current/2fa":            signedIn(http.MethodPut, "/api/v1/users/current/2fa", `{"code":"000000"}`, http.StatusBadRequest),
		"DELETE /api/v1/users/current/2fa":         signedIn(http.MethodDelete, "/api/v1/users/current/2fa", `{"password":"StrongPass1","code":"000000"}`, http.StatusOK),

		"DELETE /api/v1/users/current/sessions/:id": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.json(t, http.MethodDelete, "/api/v1/users/current/sessions/999999", password, http.StatusNotFound)
		},
		"DELETE /api/v1/users/current/sessions": signedIn(http.MethodDelete, "/api/v1/users/current/sessions", password, http.StatusOK),

		"POST /api/v1/users/current/password/step-up":      signedIn(http.MethodPost, "/api/v1/users/current/password/step-up", `{}`, http.StatusBadRequest),
		"POST /api/v1/users/current/data-wipe/step-up":     signedIn(http.MethodPost, "/api/v1/users/current/data-wipe/step-up", `{}`, http.StatusBadRequest),
		"POST /api/v1/users/current/deletion/step-up":      signedIn(http.MethodPost, "/api/v1/users/current/deletion/step-up", `{}`, http.StatusBadRequest),
		"POST /api/v1/users/current/sessions/step-up":      signedIn(http.MethodPost, "/api/v1/users/current/sessions/step-up", `{}`, http.StatusBadRequest),
		"POST /api/v1/users/current/oidc/link/step-up":     signedIn(http.MethodPost, "/api/v1/users/current/oidc/link/step-up", `{}`, http.StatusServiceUnavailable),
		"POST /api/v1/users/current/oidc/link/confirm":     signedIn(http.MethodPost, "/api/v1/users/current/oidc/link/confirm", `{}`, http.StatusServiceUnavailable),
		"POST /api/v1/users/current/oidc/link/cancel":      signedIn(http.MethodPost, "/api/v1/users/current/oidc/link/cancel", `{}`, http.StatusOK),
		"DELETE /api/v1/users/current/oidc/identities/:id": signedIn(http.MethodDelete, "/api/v1/users/current/oidc/identities/999999", "", http.StatusServiceUnavailable),
		"POST /auth/oidc/callback":                         signedIn(http.MethodPost, "/auth/oidc/callback", `{}`, http.StatusSeeOther),

		"POST /api/v1/users": func(t *testing.T) {
			anonymous := singleConnectionAccount{singleConnection: fixture}
			anonymous.json(t, http.MethodPost, "/api/v1/users", `{"email":"one-conn-new@example.com","password":"StrongPass1","confirm_password":"StrongPass1","consent":"true"}`, http.StatusCreated)
		},
		"POST /api/v1/sessions": func(t *testing.T) {
			owner := fixture.account(t, true)
			owner.cookie = ""
			owner.json(t, http.MethodPost, "/api/v1/sessions", `{"email":"`+owner.user.Email+`","password":"StrongPass1"}`, http.StatusOK)
		},
		"POST /api/v1/sessions/2fa-challenge": signedIn(http.MethodPost, "/api/v1/sessions/2fa-challenge", `{"code":"000000"}`, http.StatusUnauthorized),
		"DELETE /api/v1/sessions/current":     signedIn(http.MethodDelete, "/api/v1/sessions/current", "", http.StatusOK),
		"POST /logout":                        signedIn(http.MethodPost, "/logout", "", http.StatusOK),
		"POST /api/v1/password-resets":        signedIn(http.MethodPost, "/api/v1/password-resets", `{"email":"nobody@example.com","recovery_code":"OVUM-0000-0000-0000","password":"StrongPass2"}`, http.StatusBadRequest),
		"POST /api/v1/password-resets/redeem": signedIn(http.MethodPost, "/api/v1/password-resets/redeem", `{"password":"StrongPass2","confirm_password":"StrongPass2"}`, http.StatusBadRequest),
		"POST " + LanguageSwitchPath: func(t *testing.T) {
			fixture.account(t, true).send(t, http.MethodPost, LanguageSwitchPath, "application/x-www-form-urlencoded", "lang=ru&next=%2Fdashboard", http.StatusSeeOther)
		},
	}
}

func everyWriteRouteRunsOnOneConnection(t *testing.T, postgres bool) {
	app, database := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
		postgres:                postgres,
		requestBudget:           5 * time.Second,
		webhookTestDeliverer:    &capturingTestDeliverer{},
		outboundDeliveryEnabled: true,
		now:                     func() time.Time { return time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC) },
	})
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	fixture := &singleConnection{app: app, database: database, waits: func() int64 { return sqlDB.Stats().WaitCount }}
	cases := writeRouteCases(fixture)

	registered := map[string]bool{}
	for _, route := range app.GetRoutes(true) {
		switch route.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			continue
		}
		path := route.Path
		if len(path) > 1 {
			path = strings.TrimSuffix(path, "/")
		}
		key := route.Method + " " + path
		if registered[key] {
			continue
		}
		registered[key] = true
		run, found := cases[key]
		if !found {
			t.Errorf("write route %q has no case in writeRouteCases: add the request that reaches its write", key)
			continue
		}
		t.Run(key, run)
	}
	for key := range cases {
		if !registered[key] {
			t.Errorf("writeRouteCases names %q, which the app does not register", key)
		}
	}
}
