package services

import (
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The session gate (ValidateSupportedWebUser) admits a role after
// normalisation; every later owner check must read the role the same way, or
// a stored " Owner " passes the gate and then loses owner-only behaviour.
func TestOwnerChecksAgreeWithTheSessionGateOnANonCanonicalRole(t *testing.T) {
	user := &models.User{Role: " Owner "}
	if err := ValidateSupportedWebUser(user); err != nil {
		t.Fatalf("gate refused a normalisable owner role: %v", err)
	}
	if !RequiresOnboarding(user) {
		t.Fatal("RequiresOnboarding compared the role exactly")
	}
	if rule := ownerRunningPeriodRule(user, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)); rule.today.IsZero() {
		t.Fatal("ownerRunningPeriodRule compared the role exactly")
	}
}
