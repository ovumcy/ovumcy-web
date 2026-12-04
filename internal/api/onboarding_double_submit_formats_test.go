package api

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestOnboardingDoubleSubmitLandsOnTheDashboardInEveryFormat: the request user
// still reads as not onboarded, but a completion committed first, so the
// service's re-check under the lock answers ErrOnboardingCompletionNotNeeded.
// Every route that completes onboarding (step 2's «Finish» and /complete) must
// land the owner on the dashboard in the no-JS, HTMX and JSON shapes — never
// the finish error and its failure audit — and must not complete twice.
func TestOnboardingDoubleSubmitLandsOnTheDashboardInEveryFormat(t *testing.T) {
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)

	routes := []struct {
		name    string
		path    string
		body    string
		handler func(*Handler) fiber.Handler
		// audited is the success line a route that wrote its own columns owes.
		audited string
	}{
		{"step 2", "/api/v1/onboarding/steps/2", "cycle_length=28&period_length=5", func(h *Handler) fiber.Handler { return h.OnboardingStep2 }, "onboarding.cycle_update"},
		{"complete", "/api/v1/onboarding/complete", "", func(h *Handler) fiber.Handler { return h.OnboardingComplete }, ""},
	}
	formats := []struct {
		name    string
		headers map[string]string
		check   func(t *testing.T, response *http.Response)
	}{
		{"no-JS", nil, func(t *testing.T, response *http.Response) {
			if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/dashboard" {
				t.Fatalf("expected 303 to /dashboard, got %d %q", response.StatusCode, response.Header.Get("Location"))
			}
		}},
		{"HTMX", map[string]string{"HX-Request": "true"}, func(t *testing.T, response *http.Response) {
			if response.StatusCode >= http.StatusMultipleChoices || response.Header.Get("HX-Redirect") != "/dashboard" {
				t.Fatalf("expected a 2xx HX-Redirect to /dashboard, got %d %q", response.StatusCode, response.Header.Get("HX-Redirect"))
			}
		}},
		{"JSON", map[string]string{"Accept": "application/json"}, func(t *testing.T, response *http.Response) {
			if response.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d", response.StatusCode)
			}
		}},
	}

	for _, route := range routes {
		for _, format := range formats {
			t.Run(route.name+"/"+format.name, func(t *testing.T) {
				completed := false
				repository := stubOnboardingRepository{
					findByID: func(context.Context, uint) (models.User, error) {
						return models.User{ID: 4, Role: models.RoleOwner, OnboardingCompleted: true, LastPeriodStart: &start}, nil
					},
					saveStep2: func(context.Context, uint, int, int, bool, bool, string) error { return nil },
					complete: func(context.Context, uint, *time.Time, time.Time, bool, string, string) error {
						completed = true
						return nil
					},
				}
				handler := &Handler{auditLogEnabled: true, location: time.UTC, onboardingSvc: services.NewOnboardingService(repository)}
				app := fiber.New()
				app.Post(route.path, func(c fiber.Ctx) error {
					c.Locals(contextUserKey, &models.User{ID: 4, Role: models.RoleOwner, LastPeriodStart: &start})
					return c.Next()
				}, route.handler(handler))

				originalWriter := log.Writer()
				defer log.SetOutput(originalWriter)
				var output bytes.Buffer
				log.SetOutput(&output)

				request := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.body))
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				for key, value := range format.headers {
					request.Header.Set(key, value)
				}
				response, err := app.Test(request, testConfigNoTimeout)
				if err != nil {
					t.Fatalf("request: %v", err)
				}
				defer func() { _ = response.Body.Close() }()

				format.check(t, response)
				if completed {
					t.Fatal("expected the second completion to write nothing")
				}
				if strings.Contains(output.String(), `outcome="failure"`) {
					t.Fatalf("expected no failure audit, got %q", output.String())
				}
				if route.audited != "" {
					assertHealthDataMutationAudited(t, output.String(), route.audited, "success", "cycle_settings")
				}
			})
		}
	}
}
