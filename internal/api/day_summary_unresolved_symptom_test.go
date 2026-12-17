package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestCalendarDaySummaryReadsUnresolvableSymptomIDsAsNoSymptoms pins WEB-641:
// a day whose stored symptom ids have no symptom row behind them rendered the
// Symptoms heading over an empty list and hid the no-data label. Such ids now
// read as absent: the row shows the no-data label, while a resolvable archived
// symptom beside a dangling id still renders as a chip.
func TestCalendarDaySummaryReadsUnresolvableSymptomIDsAsNoSymptoms(t *testing.T) {
	const danglingID = uint(987654)
	for _, tc := range []struct {
		name         string
		withArchived bool
	}{
		{"only an unresolvable id", false},
		{"archived symptom beside an unresolvable id", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, database := newOnboardingTestApp(t)
			user := createOnboardingTestUser(t, database, "summary-symptom-"+strings.ReplaceAll(tc.name, " ", "-")+"@example.com", "StrongPass1", true)

			ids := []uint{danglingID}
			if tc.withArchived {
				archivedAt := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)
				archived := models.SymptomType{UserID: user.ID, Name: "Archived ache", Icon: "A", Color: "#111111", ArchivedAt: &archivedAt}
				if err := database.Create(&archived).Error; err != nil {
					t.Fatalf("create archived symptom: %v", err)
				}
				ids = append(ids, archived.ID)
			}
			if err := database.Create(&models.DailyLog{
				UserID:     user.ID,
				Date:       time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC),
				Flow:       models.FlowNone,
				SymptomIDs: ids,
			}).Error; err != nil {
				t.Fatalf("create daily log: %v", err)
			}

			authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
			request := httptest.NewRequest(http.MethodGet, "/calendar/day/2026-02-17", nil)
			request.Header.Set("Accept-Language", "en")
			request.Header.Set("Cookie", authCookie)
			response := mustAppResponse(t, app, request)
			assertStatusCode(t, response, http.StatusOK)
			rendered := mustReadBodyString(t, response.Body)

			_, after, found := strings.Cut(rendered, ">Symptoms<")
			if !found {
				t.Fatalf("expected the summary's Symptoms row, got %q", rendered)
			}
			row, _, _ := strings.Cut(after, "</div>")
			if strings.Contains(row, " hidden") {
				t.Fatalf("expected the row to render only what it shows, got %q", row)
			}
			hasNoData := strings.Contains(row, ">-<")
			if tc.withArchived {
				if !strings.Contains(row, "Archived ache") || hasNoData {
					t.Fatalf("expected the archived symptom and no no-data label, got %q", row)
				}
				return
			}
			if strings.Contains(row, "<li") || !hasNoData {
				t.Fatalf("expected only the no-data label, got %q", row)
			}
		})
	}
}
