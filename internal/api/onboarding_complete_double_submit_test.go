package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestOnboardingCompleteDoubleSubmitLandsOnTheDashboard: the request user still
// reads as not onboarded, but a completion committed first, so the service's
// re-check under the lock refuses. The owner is done and lands on the
// dashboard, never on the finish error; nothing is completed twice.
func TestOnboardingCompleteDoubleSubmitLandsOnTheDashboard(t *testing.T) {
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	completed := false
	repository := stubOnboardingRepository{
		findByID: func(context.Context, uint) (models.User, error) {
			return models.User{ID: 4, Role: models.RoleOwner, OnboardingCompleted: true, LastPeriodStart: &start}, nil
		},
		complete: func(context.Context, uint, *time.Time, time.Time, bool, string, string) error {
			completed = true
			return nil
		},
	}
	handler := &Handler{location: time.UTC, onboardingSvc: services.NewOnboardingService(repository)}
	app := fiber.New()
	app.Post("/api/v1/onboarding/complete", func(c fiber.Ctx) error {
		c.Locals(contextUserKey, &models.User{ID: 4, Role: models.RoleOwner, LastPeriodStart: &start})
		return c.Next()
	}, handler.OnboardingComplete)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/onboarding/complete", strings.NewReader(""))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/dashboard" {
		t.Fatalf("expected 303 to /dashboard, got %d %q", response.StatusCode, response.Header.Get("Location"))
	}
	if completed {
		t.Fatal("expected the second completion to write nothing")
	}
}
