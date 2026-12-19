package services

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"
)

// A refresh that cannot complete is logged without the owner id or the
// underlying error text. Not parallel: it captures the process-wide log output.
func TestRefreshDerivedCycleSettingsFailureLogsNeitherOwnerNorError(t *testing.T) {
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })

	const ownerID = 481516
	service := NewDayService(newDayLogRepositoryStub(), &dayUserRepositoryStub{})
	// An owner session on a service with no transaction runner: the refresh is
	// refused as a wiring fault, which is the failure whose line is under test.
	ctx := WithOwnerSession(context.Background(), ownerID, 1)
	service.refreshDerivedCycleSettings(ctx, ownerID, time.Now().UTC(), time.UTC)

	logged := output.String()
	if !strings.Contains(logged, "luteal_phase not refreshed") {
		t.Fatalf("expected the refresh failure line, got %q", logged)
	}
	if strings.Contains(logged, "481516") || strings.Contains(logged, "user") || strings.Contains(logged, "owner") {
		t.Fatalf("the refresh failure line must not name the owner, got %q", logged)
	}
	if strings.Contains(logged, errOwnerSessionUnbound.Error()) {
		t.Fatalf("the refresh failure line must not carry the error text, got %q", logged)
	}
}
