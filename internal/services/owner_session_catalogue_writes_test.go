package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// boundSymptomService is the symptom service as bootstrap wires it: catalogue
// writes on database's real transaction runner, under the owner-session check.
func boundSymptomService(database *gorm.DB) *SymptomService {
	repositories := db.NewRepositories(database)
	service := NewSymptomService(repositories.Symptoms)
	service.BindOwnerSessionTx(func(ctx context.Context, fn func(DayLogRepository) error) error {
		return repositories.DailyLogs.WithinTransaction(ctx, func(tx *db.DailyLogRepository) error {
			return fn(tx)
		})
	}, func(tx DayLogRepository) SymptomRepository {
		return tx.(*db.DailyLogRepository).SymptomRepository()
	})
	return service
}

// assertCatalogueWritesHonorOwnerSession: a symptom create, edit, hide or
// restore and the period-tip ack whose session a revocation (clear-data among
// them) has since bumped write nothing and report the refusal; the current
// session's writes land.
func assertCatalogueWritesHonorOwnerSession(t *testing.T, database *gorm.DB) {
	t.Helper()
	symptoms := boundSymptomService(database)
	days := withOwnerSessionTx(database)
	userID := createDayServiceTestUser(t, database, "catalogue-owner-session@example.com").ID
	live := models.SymptomType{UserID: userID, Name: "Kept", Icon: "x", Color: "#FF0000"}
	archivedAt := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	hidden := models.SymptomType{UserID: userID, Name: "Hidden", Icon: "x", Color: "#FF0000", ArchivedAt: &archivedAt}
	for _, symptom := range []*models.SymptomType{&live, &hidden} {
		if err := database.Create(symptom).Error; err != nil {
			t.Fatalf("seed symptom: %v", err)
		}
	}
	if err := database.Exec(`UPDATE users SET auth_session_version = 2 WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("bump version: %v", err)
	}

	stale := WithOwnerSession(context.Background(), userID, 1)
	if _, err := symptoms.CreateSymptomForUser(stale, userID, "Resurrected", "", ""); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the create to be refused, got %v", err)
	}
	if _, err := symptoms.UpdateSymptomForUser(stale, userID, live.ID, "Renamed", "x", "#00FF00"); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the edit to be refused, got %v", err)
	}
	if err := symptoms.ArchiveSymptomForUser(stale, userID, live.ID, archivedAt); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the hide to be refused, got %v", err)
	}
	if err := symptoms.RestoreSymptomForUser(stale, userID, hidden.ID); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the restore to be refused, got %v", err)
	}
	if err := days.AcknowledgePeriodTip(stale, userID); !errors.Is(err, ErrAuthSessionVersionChanged) {
		t.Fatalf("expected the period-tip ack to be refused, got %v", err)
	}

	var stored []models.SymptomType
	if err := database.Where("user_id = ? AND is_builtin = ?", userID, false).Order("id").Find(&stored).Error; err != nil {
		t.Fatalf("load symptoms: %v", err)
	}
	if len(stored) != 2 || stored[0].Name != "Kept" || stored[0].ArchivedAt != nil || stored[1].ArchivedAt == nil {
		t.Fatalf("expected the refused writes to leave the catalogue as seeded, got %+v", stored)
	}
	var owner models.User
	if err := database.Select("id", "shown_period_tip").Where("id = ?", userID).First(&owner).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	if owner.ShownPeriodTip {
		t.Fatal("expected the refused ack to leave the period tip unshown")
	}

	current := WithOwnerSession(context.Background(), userID, 2)
	if _, err := symptoms.CreateSymptomForUser(current, userID, "Fresh", "", ""); err != nil {
		t.Fatalf("expected the current session's create to land, got %v", err)
	}
	if _, err := symptoms.UpdateSymptomForUser(current, userID, live.ID, "Renamed", "x", "#00FF00"); err != nil {
		t.Fatalf("expected the current session's edit to land, got %v", err)
	}
	if err := symptoms.RestoreSymptomForUser(current, userID, hidden.ID); err != nil {
		t.Fatalf("expected the current session's restore to land, got %v", err)
	}
	if err := symptoms.ArchiveSymptomForUser(current, userID, live.ID, archivedAt); err != nil {
		t.Fatalf("expected the current session's hide to land, got %v", err)
	}
	if err := days.AcknowledgePeriodTip(current, userID); err != nil {
		t.Fatalf("expected the current session's ack to land, got %v", err)
	}
	if err := database.Select("id", "shown_period_tip").Where("id = ?", userID).First(&owner).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	if !owner.ShownPeriodTip {
		t.Fatal("expected the current session's ack to mark the period tip shown")
	}
}

func TestCatalogueWritesHonorOwnerSessionOnSQLite(t *testing.T) {
	_, database := newDayServiceIntegration(t)
	assertCatalogueWritesHonorOwnerSession(t, database)
}

func TestCatalogueWritesHonorOwnerSessionOnPostgres(t *testing.T) {
	_, database := newDayServicePostgresIntegration(t)
	assertCatalogueWritesHonorOwnerSession(t, database)
}

// TestCheckedTxRefusesACatalogueWriteItsHandleCannotMake: a checked
// transaction whose handle yields no symptom repository, or cannot write the
// period-tip flag, refuses the write instead of making it through the base
// repository beside the transaction.
func TestCheckedTxRefusesACatalogueWriteItsHandleCannotMake(t *testing.T) {
	handle := &checkedOnlyTxLogs{}
	runner := func(ctx context.Context, fn func(DayLogRepository) error) error { return fn(handle) }
	ctx := ownerCtx(1)

	for name, txSymptoms := range map[string]func(DayLogRepository) SymptomRepository{
		"no binder":          nil,
		"binder yields none": func(DayLogRepository) SymptomRepository { return nil },
	} {
		symptoms := NewSymptomService(nil)
		symptoms.BindOwnerSessionTx(runner, txSymptoms)
		if _, err := symptoms.CreateSymptomForUser(ctx, 1, "Name", "", ""); !errors.Is(err, errOwnerTxHandleUnsupported) {
			t.Fatalf("%s: expected the create to be refused, got %v", name, err)
		}
	}

	days := NewDayServiceWithTx(handle, importStubUsers{}, runner)
	if err := days.AcknowledgePeriodTip(ctx, 1); !errors.Is(err, errOwnerTxHandleUnsupported) {
		t.Fatalf("expected the period-tip ack to be refused, got %v", err)
	}
}
