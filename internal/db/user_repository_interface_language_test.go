package db

import (
	"context"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func reloadUserInterfaceLanguage(t *testing.T, repo *UserRepository, userID uint) string {
	t.Helper()
	var reloaded models.User
	if err := repo.database.First(&reloaded, userID).Error; err != nil {
		t.Fatalf("reload user %d: %v", userID, err)
	}
	return reloaded.InterfaceLanguage
}

func TestUpdateInterfaceLanguagePersistsValueScopedToTheOwner(t *testing.T) {
	repo := openTimezoneRepoForTest(t)
	owner := createUserForTimezoneTest(t, repo, "language-owner@example.com")
	other := createUserForTimezoneTest(t, repo, "language-other@example.com")

	if got := reloadUserInterfaceLanguage(t, repo, owner.ID); got != "" {
		t.Fatalf("expected an empty interface language on a fresh account, got %q", got)
	}

	if _, err := repo.UpdateInterfaceLanguage(context.Background(), other.ID, "de"); err != nil {
		t.Fatalf("seed other owner language: %v", err)
	}

	stored, err := repo.UpdateInterfaceLanguage(context.Background(), owner.ID, "ru")
	if err != nil {
		t.Fatalf("UpdateInterfaceLanguage: %v", err)
	}
	if !stored {
		t.Fatal("expected the write to report a matched row for an existing account")
	}

	if got := reloadUserInterfaceLanguage(t, repo, owner.ID); got != "ru" {
		t.Fatalf("expected the owner's language persisted as ru, got %q", got)
	}
	// The household-multi-owner isolation boundary: one owner's preference
	// write never reaches another owner's row.
	if got := reloadUserInterfaceLanguage(t, repo, other.ID); got != "de" {
		t.Fatalf("expected the other owner's language untouched at de, got %q", got)
	}
}

// TestUpdateInterfaceLanguageReportsAnUnmatchedRow pins the signal the settings
// save depends on. An UPDATE matching no row is not a driver error, so without
// the row-matched flag a save against an account that no longer exists would
// look exactly like a successful one.
func TestUpdateInterfaceLanguageReportsAnUnmatchedRow(t *testing.T) {
	repo := openTimezoneRepoForTest(t)

	stored, err := repo.UpdateInterfaceLanguage(context.Background(), 99999, "ru")
	if err != nil {
		t.Fatalf("expected no driver error for a nonexistent account, got %v", err)
	}
	if stored {
		t.Fatal("expected the write to report no matched row for a nonexistent account")
	}
}

// The conditional writes touch the row only while it holds one of the values
// named, and only the owner's own row.
func TestConditionalPreferenceWritesKeepAValueStoredSince(t *testing.T) {
	repo := openTimezoneRepoForTest(t)
	owner := createUserForTimezoneTest(t, repo, "replace-owner@example.com")
	other := createUserForTimezoneTest(t, repo, "replace-other@example.com")
	ctx := context.Background()
	writes := map[string]struct {
		replace func(from []string, value string) (bool, error)
		stored  func(user models.User) string
	}{
		"display_name": {
			func(from []string, value string) (bool, error) {
				return repo.ReplaceDisplayName(ctx, owner.ID, from, value)
			},
			func(user models.User) string { return user.DisplayName },
		},
		"interface_language": {
			func(from []string, value string) (bool, error) {
				return repo.ReplaceInterfaceLanguage(ctx, owner.ID, from, value)
			},
			func(user models.User) string { return user.InterfaceLanguage },
		},
	}
	for column, write := range writes {
		t.Run(column, func(t *testing.T) {
			if err := repo.database.Model(&models.User{}).Where("id IN ?", []uint{owner.ID, other.ID}).Update(column, "one").Error; err != nil {
				t.Fatalf("seed: %v", err)
			}
			steps := []struct {
				from     []string
				value    string
				replaced bool
				want     string
			}{
				{[]string{"", "two"}, "three", false, "one"},
				{[]string{"two", "one"}, "three", true, "three"},
			}
			for _, step := range steps {
				replaced, err := write.replace(step.from, step.value)
				if err != nil || replaced != step.replaced {
					t.Fatalf("replace from %q: replaced=%t err=%v", step.from, replaced, err)
				}
				var owned, untouched models.User
				if err := repo.database.First(&owned, owner.ID).Error; err != nil {
					t.Fatalf("reload the owner: %v", err)
				}
				if err := repo.database.First(&untouched, other.ID).Error; err != nil {
					t.Fatalf("reload the other owner: %v", err)
				}
				if write.stored(owned) != step.want || write.stored(untouched) != "one" {
					t.Fatalf("stored %q, other owner %q", write.stored(owned), write.stored(untouched))
				}
			}
		})
	}

	sqlDB, err := repo.database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	for column, write := range writes {
		if replaced, err := write.replace([]string{"one"}, "two"); err == nil || replaced {
			t.Errorf("%s on a closed database: replaced=%t err=%v", column, replaced, err)
		}
	}
}
