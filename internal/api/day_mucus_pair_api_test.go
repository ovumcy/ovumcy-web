package api

import (
	"net/http"
	"testing"
)

// The mucus pair through the day endpoint: a body naming only cervical_mucus
// (an older client) is mapped onto the pair, a PATCH naming one half keeps the
// other and re-derives cervical_mucus, and a half outside the vocabulary is
// refused.
func TestDayEndpointThreadsTheMucusPair(t *testing.T) {
	t.Parallel()

	app, database := newOnboardingTestApp(t)
	user := createOnboardingTestUser(t, database, "day-mucus-pair@example.com", "StrongPass1", true)
	authCookie := loginAndExtractAuthCookie(t, app, user.Email, "StrongPass1")
	const path = "/api/v1/days/2026-03-05"

	if status, raw := sendDayRequest(t, app, http.MethodPut, path, authCookie, "", `{"cervical_mucus":"creamy"}`); status != http.StatusOK {
		t.Fatalf("legacy PUT: status %d (%s)", status, raw)
	}
	day := getDayForTest(t, app, path, authCookie, "")
	if day.MucusSensation != "none" || day.MucusAppearance != "creamy" || day.CervicalMucus != "creamy" {
		t.Fatalf("legacy PUT: got %q %q %q", day.MucusSensation, day.MucusAppearance, day.CervicalMucus)
	}

	if status, raw := sendDayRequest(t, app, http.MethodPatch, path, authCookie, "", `{"mucus_sensation":"wet"}`); status != http.StatusOK {
		t.Fatalf("sensation PATCH: status %d (%s)", status, raw)
	}
	day = getDayForTest(t, app, path, authCookie, "")
	if day.MucusSensation != "wet" || day.MucusAppearance != "creamy" || day.CervicalMucus != "eggwhite" {
		t.Fatalf("sensation PATCH: got %q %q %q", day.MucusSensation, day.MucusAppearance, day.CervicalMucus)
	}

	if status, _ := sendDayRequest(t, app, http.MethodPatch, path, authCookie, "", `{"mucus_appearance":"eggwhite"}`); status != http.StatusBadRequest {
		t.Fatalf("an appearance outside the vocabulary: status %d, want 400", status)
	}
}
