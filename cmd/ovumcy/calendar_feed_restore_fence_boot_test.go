package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestMustEnforceCalendarFeedRestoreFenceAcrossBoots drives the real boot
// wrapper against a real migrated SQLite database. The two facts it pins are
// the ones the wrapper alone can be wrong about: a restart with the fence in
// place keeps the marker byte-identical, and a restart whose fence file was
// replaced (what a restored database looks like from the fence's side) mints a
// new one. The disarm semantics are proven in internal/db, the decision table
// in internal/services.
func TestMustEnforceCalendarFeedRestoreFenceAcrossBoots(t *testing.T) {
	fencePath := filepath.Join(t.TempDir(), "calendar-feed.fence")
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "fence-boot.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories, fence := bootstrap.BuildRepositories(database, fencePath)

	mustEnforceCalendarFeedRestoreFence(fence, false)
	first := storedFenceMarker(t, repositories)
	if first == "" {
		t.Fatal("first boot must record a non-empty fence marker")
	}
	onDisk, err := os.ReadFile(fencePath)
	if err != nil {
		t.Fatalf("the fence file must exist after the first boot: %v", err)
	}
	if strings.TrimSpace(string(onDisk)) != first {
		t.Fatalf("both halves must hold the same token; file %q, app_state %q", strings.TrimSpace(string(onDisk)), first)
	}

	mustEnforceCalendarFeedRestoreFence(fence, false)
	if second := storedFenceMarker(t, repositories); second != first {
		t.Fatalf("an ordinary restart must keep the marker (before=%q, after=%q)", first, second)
	}

	// A database that came back from a backup carries a marker this fence file
	// never wrote. Rewriting the file is the same disagreement seen from the
	// other side, and is what a test can stage without a second database.
	if err := os.WriteFile(fencePath, []byte("a-different-generation\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	mustEnforceCalendarFeedRestoreFence(fence, false)
	third := storedFenceMarker(t, repositories)
	if third == first || third == "a-different-generation" || third == "" {
		t.Fatalf("a disagreeing fence must mint a fresh marker (before=%q, after=%q)", first, third)
	}
}

// TestMustEnforceCalendarFeedRestoreFenceWithoutAFenceDoesNotStopTheBoot pins
// the deployment decision this fix rests on: an operator who pulls the new
// image without adding the mount, and who set CALENDAR_FEED_FENCE_OPTOUT to
// accept the residual, gets a booting instance with its feeds disarmed, not a
// container that will not start. It also pins that nothing is recorded, so the
// next unanchored boot cannot read as agreement.
func TestMustEnforceCalendarFeedRestoreFenceWithoutAFenceDoesNotStopTheBoot(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "fence-unanchored.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories, fence := bootstrap.BuildRepositories(database, "")

	mustEnforceCalendarFeedRestoreFence(fence, true)

	if marker := storedFenceMarker(t, repositories); marker != "" {
		t.Fatalf("an unanchored boot must record no marker, got %q", marker)
	}
}

// TestEnforceCalendarFeedRestoreFenceRefusesTheBootWithoutAFence pins the v2.0
// deploy contract (WEB-399): with no usable fence and no opt-out the boot is
// refused with an error naming the variable, the docs section and the
// opt-out, and the refused boot writes nothing — no disarm stamp that would
// cost every owner a sign-in once the operator mounts the fence.
func TestEnforceCalendarFeedRestoreFenceRefusesTheBootWithoutAFence(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "fence-refused.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories, fence := bootstrap.BuildRepositories(database, "")

	_, err = enforceCalendarFeedRestoreFence(context.Background(), fence, false)
	if !errors.Is(err, errCalendarFeedFenceRequired) {
		t.Fatalf("a boot without a fence must be refused, got %v", err)
	}
	for _, want := range []string{"CALENDAR_FEED_FENCE_PATH", "Calendar Feed Restore Fence", calendarFeedFenceOptOutEnv + "=true"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal must name %q, got %q", want, err)
		}
	}
	if _, found, err := repositories.AppState.Get(context.Background(), models.AppStateKeyCalendarFeedFenceUnanchored); err != nil || found {
		t.Fatalf("a refused boot must not stamp the database (found=%v, err=%v)", found, err)
	}
}

// TestEnforceCalendarFeedRestoreFenceRefusesAnUnwritableFenceWithoutCostingTheNextBoot
// covers the second refusal across two boots (WEB-427): a fence that reads but
// cannot be written is only found inside the pass, and is refused there too,
// still without writing anything. The operator then fixes the mount, and the
// next boot is the upgrade's first boot — not a restore — so every owner keeps
// their password and session. A stamp left by the refused boot made that boot
// revoke every local sign-in on the instance.
func TestEnforceCalendarFeedRestoreFenceRefusesAnUnwritableFenceWithoutCostingTheNextBoot(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "fence-unwritable.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	// A parent directory that does not exist: the read finds no token yet on
	// every platform, and the write, which never creates the parent, fails.
	fenceDir := filepath.Join(t.TempDir(), "absent")
	fencePath := filepath.Join(fenceDir, "calendar-feed.fence")
	repositories, fence := bootstrap.BuildRepositories(database, fencePath)
	owner := seedOwner(t, repositories, "fence-upgrade@example.com", 14)

	_, refusal := enforceCalendarFeedRestoreFence(context.Background(), fence, false)
	if !errors.Is(refusal, errCalendarFeedFenceRequired) {
		t.Fatalf("an unwritable fence must refuse the boot, got %v", refusal)
	}
	// What the operator reads is the log line, so the sentence is checked after
	// the formatting that line goes through.
	for _, want := range []string{"the directory " + fenceDir + " does not exist", "create it"} {
		if line := logsafe.BootError(refusal); !strings.Contains(line, want) {
			t.Fatalf("the refusal over a missing directory must say %q, got %q", want, line)
		}
	}
	if _, found, err := repositories.AppState.Get(context.Background(), models.AppStateKeyCalendarFeedFenceUnanchored); err != nil || found {
		t.Fatalf("a refused boot must not stamp the database (found=%v, err=%v)", found, err)
	}

	if err := os.Mkdir(fenceDir, 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := enforceCalendarFeedRestoreFence(context.Background(), fence, false); err != nil {
		t.Fatalf("the boot after the mount is fixed must start, got %v", err)
	}
	if storedFenceMarker(t, repositories) == "" {
		t.Fatal("the boot after the mount is fixed must record the fence")
	}
	after, err := repositories.Users.FindByID(context.Background(), owner.ID)
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if after.PasswordHash != owner.PasswordHash || !after.LocalAuthEnabled || after.AuthSessionVersion != owner.AuthSessionVersion {
		t.Fatalf("a refused boot must not cost the next boot a revocation (hash kept=%v, local=%v, session version %d -> %d)",
			after.PasswordHash == owner.PasswordHash, after.LocalAuthEnabled, owner.AuthSessionVersion, after.AuthSessionVersion)
	}
}

// TestCalendarFeedRestoreFenceStartupMessage pins the operator-facing log line.
// The unanchored line is the one that has to carry a remedy: it is the only
// signal an operator gets that their feeds are being cleared on every start,
// and it has to name the variable and say the mount must be outside the backup.
func TestCalendarFeedRestoreFenceStartupMessage(t *testing.T) {
	if got := calendarFeedRestoreFenceStartupMessage(services.CalendarFeedRestoreFenceOutcome{}); got != "" {
		t.Fatalf("an agreeing fence must log nothing, got %q", got)
	}

	firstBoot := calendarFeedRestoreFenceStartupMessage(services.CalendarFeedRestoreFenceOutcome{FirstBoot: true})
	if !strings.Contains(firstBoot, "restore fence armed") {
		t.Fatalf("first boot must confirm the fence armed, got %q", firstBoot)
	}

	broken := calendarFeedRestoreFenceStartupMessage(services.CalendarFeedRestoreFenceOutcome{ContinuityBroken: true, DisarmedFeeds: 2})
	if !strings.Contains(broken, "2 armed calendar feed(s) disarmed") || !strings.Contains(broken, "backup restore") {
		t.Fatalf("a broken fence must name the count and the cause, got %q", broken)
	}

	// UnanchoredHistory qualifies ContinuityBroken rather than replacing it, so
	// both flags are set together on this outcome. The switch must still read
	// it as the unanchored-history case, not the plain backup-restore one: the
	// two share a cause (ContinuityBroken) but need different operator text,
	// and a case-order slip would silently produce the wrong line.
	unanchoredHistory := calendarFeedRestoreFenceStartupMessage(services.CalendarFeedRestoreFenceOutcome{
		ContinuityBroken:  true,
		UnanchoredHistory: true,
		DisarmedFeeds:     5,
		Revoked:           models.RestoreRevocationCounts{OIDCLogoutStates: 4},
	})
	if strings.Contains(unanchoredHistory, "backup restore") {
		t.Fatalf("an unanchored-history fence must not read as a backup restore, got %q", unanchoredHistory)
	}
	for _, want := range []string{"armed for the first time on a database that had already run without one", "5 armed calendar feed(s) disarmed", "not a restore", "Later starts disarm nothing", "OIDC identity link(s) were deleted", "4 stored provider sign-out record(s) were deleted", "confirm the subject there", "hint only"} {
		if !strings.Contains(unanchoredHistory, want) {
			t.Fatalf("the unanchored-history line must contain %q, got %q", want, unanchoredHistory)
		}
	}

	unanchored := calendarFeedRestoreFenceStartupMessage(services.CalendarFeedRestoreFenceOutcome{
		Unanchored:      true,
		UnanchoredCause: errors.New("read-only file system"),
		DisarmedFeeds:   3,
	})
	for _, want := range []string{"CALENDAR_FEED_FENCE_PATH", "NOT part of any database backup", "every start will disarm again", "3 armed calendar feed(s) disarmed", "database half of the fence marker dropped", "removed authenticators, unlinked SSO identities", "clear every TOTP enrollment", "(issuer, subject) pair"} {
		if !strings.Contains(unanchored, want) {
			t.Fatalf("the unanchored line must contain %q, got %q", want, unanchored)
		}
	}
}

// TestRestoreBootLineCountsTheLinksAndEnrollmentsItRemoved drives a real
// restore boot (a fence file that disagrees with the database) over an account
// holding a TOTP enrollment and two linked identities, and pins the operator
// line: it counts both, names `reset-password --full`, and no longer promises
// that a linked identity signs the owner in.
func TestRestoreBootLineCountsTheLinksAndEnrollmentsItRemoved(t *testing.T) {
	fencePath := filepath.Join(t.TempDir(), "calendar-feed.fence")
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "fence-restore-line.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	repositories, fence := bootstrap.BuildRepositories(database, fencePath)
	ctx := context.Background()
	if _, err := enforceCalendarFeedRestoreFence(ctx, fence, false); err != nil {
		t.Fatalf("first boot: %v", err)
	}
	owner := seedOwner(t, repositories, "restore-line@example.com", 14)
	if err := database.Model(&models.User{}).Where("id = ?", owner.ID).
		Updates(map[string]any{"totp_secret": "sealed-seed", "totp_enabled": true, "totp_last_used_step": int64(5)}).Error; err != nil {
		t.Fatalf("enrol TOTP: %v", err)
	}
	if err := database.Create(&models.OIDCLogoutState{SessionID: "restored-session", UserID: owner.ID, EndSessionEndpoint: "https://idp.example/logout", IDTokenHint: "sealed-hint", ExpiresAt: time.Now().Add(time.Hour).UTC()}).Error; err != nil {
		t.Fatalf("store a provider sign-out record: %v", err)
	}
	for _, subject := range []string{"one", "two"} {
		if err := database.Create(&models.OIDCIdentity{UserID: owner.ID, Issuer: "https://idp.example", Subject: subject, CreatedAt: time.Now().UTC()}).Error; err != nil {
			t.Fatalf("link an identity: %v", err)
		}
	}

	if err := os.WriteFile(fencePath, []byte("a-different-generation\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	outcome, err := enforceCalendarFeedRestoreFence(ctx, fence, false)
	if err != nil {
		t.Fatalf("restore boot: %v", err)
	}
	line := calendarFeedRestoreFenceStartupMessage(outcome)
	for _, want := range []string{"2 OIDC identity link(s) were deleted", "1 second-factor enrollment(s) were cleared", "1 stored provider sign-out record(s) were deleted", "reset-password <email> --full", "confirm the subject with the identity provider", "hint only"} {
		if !strings.Contains(line, want) {
			t.Fatalf("the restore line must contain %q, got %q", want, line)
		}
	}
	if strings.Contains(line, "signs in through it") {
		t.Fatalf("the restore line must not promise an SSO sign-in, got %q", line)
	}
	after, err := repositories.Users.FindByID(ctx, owner.ID)
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if after.TOTPEnabled || after.TOTPSecret != "" {
		t.Fatalf("the restore boot must clear the enrollment, got %+v", after)
	}
}

func storedFenceMarker(t *testing.T, repositories *db.Repositories) string {
	t.Helper()
	value, found, err := repositories.AppState.Get(context.Background(), models.AppStateKeyCalendarFeedRestoreFence)
	if err != nil {
		t.Fatalf("AppState.Get: %v", err)
	}
	if !found {
		return ""
	}
	return value
}
