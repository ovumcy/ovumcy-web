package db

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The last failed delivery (migration 053, WEB-612) is a statement about ONE
// endpoint under ONE configuration, exactly like the delivery mark, so it must
// never outlive either. Every test below seeds a recorded failure and proves the
// path under test clears it (or, for the controls, leaves it).

func seedWebhookFailureForTest(t *testing.T, repo *UserRepository, userID uint) {
	t.Helper()
	if err := repo.database.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"webhook_enabled":             true,
		"webhook_url":                 "ciphertext-a",
		"webhook_last_failed_at":      time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC),
		"webhook_last_failure_reason": "unreachable",
	}).Error; err != nil {
		t.Fatalf("seed a recorded failure: %v", err)
	}
	seeded := reloadUserForWebhook(t, repo, userID)
	if seeded.WebhookLastFailedAt == nil || seeded.WebhookLastFailureReason == nil {
		t.Fatal("the fixture did not record a failure: the clear assertion would pass vacuously")
	}
}

func assertWebhookFailureCleared(t *testing.T, repo *UserRepository, userID uint, path string) {
	t.Helper()
	after := reloadUserForWebhook(t, repo, userID)
	if after.WebhookLastFailedAt != nil || after.WebhookLastFailureReason != nil {
		t.Fatalf("%s left the last failed delivery standing (%v, %v)", path, after.WebhookLastFailedAt, after.WebhookLastFailureReason)
	}
}

func assertWebhookFailureKept(t *testing.T, repo *UserRepository, userID uint, path string) {
	t.Helper()
	after := reloadUserForWebhook(t, repo, userID)
	if after.WebhookLastFailedAt == nil || after.WebhookLastFailureReason == nil {
		t.Fatalf("%s cleared a failure about an endpoint it did not change", path)
	}
}

func TestEveryWebhookClearPathClearsTheLastFailure(t *testing.T) {
	ctx := context.Background()
	saveFrom := func(repo *UserRepository, userID uint, columns models.WebhookSettingsColumns) error {
		columns.ExpectedConfigVersion = reloadUserForWebhook(t, repo, userID).WebhookConfigVersion
		columns.ReminderLeadDays = models.DefaultReminderLeadDays
		return repo.SaveWebhookSettings(ctx, userID, columns)
	}
	cases := []struct {
		name  string
		run   func(repo *UserRepository, userID uint) error
		clear bool
	}{
		{"endpoint change", func(repo *UserRepository, userID uint) error {
			return saveFrom(repo, userID, models.WebhookSettingsColumns{Enabled: true, EncryptedURL: "ciphertext-b", NotifyPeriod: true, ClearLastDeliveredAt: true})
		}, true},
		{"switching delivery off", func(repo *UserRepository, userID uint) error {
			return saveFrom(repo, userID, models.WebhookSettingsColumns{Enabled: false, EncryptedURL: "ciphertext-a", NotifyPeriod: true})
		}, true},
		{"keeping an unreadable endpoint", func(repo *UserRepository, userID uint) error {
			return saveFrom(repo, userID, models.WebhookSettingsColumns{Enabled: true, KeepEncryptedURL: true, NotifyPeriod: true})
		}, true},
		{"toggle-only save, control", func(repo *UserRepository, userID uint) error {
			return saveFrom(repo, userID, models.WebhookSettingsColumns{Enabled: true, EncryptedURL: "ciphertext-a", NotifyPeriod: false, NotifyOvulation: true})
		}, false},
		{"endpoint removal", func(repo *UserRepository, userID uint) error {
			return repo.RemoveWebhookDestination(ctx, userID)
		}, true},
		{"clear-data", func(repo *UserRepository, userID uint) error {
			return repo.ClearAllDataAndResetSettings(ctx, userID, storedSessionVersionForTest(t, repo, userID))
		}, true},
		{"restore revocation", func(repo *UserRepository, _ uint) error {
			_, err := repo.RevokeRestoredAccess(ctx, "epoch-after-the-restore")
			return err
		}, true},
		{"operator full reset", func(repo *UserRepository, userID uint) error {
			return repo.ForceResetPasswordAndRevokeSessions(ctx, userID, "operator-hash", true)
		}, true},
		{"operator password-only reset, control", func(repo *UserRepository, userID uint) error {
			return repo.ForceResetPasswordAndRevokeSessions(ctx, userID, "operator-hash", false)
		}, false},
		{"accepted delivery", func(repo *UserRepository, userID uint) error {
			epoch := reloadUserForWebhook(t, repo, userID).WebhookConfigVersion
			return repo.MarkWebhookDelivered(ctx, userID, time.Date(2026, 5, 2, 9, 0, 0, 0, time.UTC), epoch)
		}, true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			repo := openWebhookRepoForTest(t)
			user := createUserForTimezoneTest(t, repo, "wh-failure-clear@example.com")
			seedWebhookFailureForTest(t, repo, user.ID)
			if err := testCase.run(repo, user.ID); err != nil {
				t.Fatalf("%s: %v", testCase.name, err)
			}
			if testCase.clear {
				assertWebhookFailureCleared(t, repo, user.ID, testCase.name)
			} else {
				assertWebhookFailureKept(t, repo, user.ID, testCase.name)
			}
		})
	}
}

// TestASameStampAcceptanceClearsAFailureBetweenTwoDeliveries: one pass stamps
// every write with one clock, so success, failure, success leaves the second
// delivery mark refused; the failure must still be cleared.
func TestASameStampAcceptanceClearsAFailureBetweenTwoDeliveries(t *testing.T) {
	repo := openWebhookRepoForTest(t)
	ctx := context.Background()
	user := createUserForTimezoneTest(t, repo, "wh-failure-same-stamp@example.com")
	epoch := reloadUserForWebhook(t, repo, user.ID).WebhookConfigVersion
	stamp := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	if err := repo.MarkWebhookDelivered(ctx, user.ID, stamp, epoch); err != nil {
		t.Fatalf("first delivery: %v", err)
	}
	if err := repo.MarkWebhookFailed(ctx, user.ID, stamp, "unreachable", epoch); err != nil {
		t.Fatalf("failure: %v", err)
	}
	if reloadUserForWebhook(t, repo, user.ID).WebhookLastFailedAt == nil {
		t.Fatal("the failure was not recorded, so this case proves nothing")
	}
	if err := repo.MarkWebhookDelivered(ctx, user.ID, stamp, epoch); err != nil {
		t.Fatalf("second delivery: %v", err)
	}
	assertWebhookFailureCleared(t, repo, user.ID, "a same-stamp acceptance")
	if err := repo.MarkWebhookDelivered(ctx, user.ID, stamp, epoch+1); err != nil {
		t.Fatalf("moved-epoch delivery: %v", err)
	}
}

// TestMarkWebhookDeliveredReportsAFailedFailureClear: the failure clear runs
// first and its error is returned, not swallowed before the mark.
func TestMarkWebhookDeliveredReportsAFailedFailureClear(t *testing.T) {
	repo := openWebhookRepoForTest(t)
	user := createUserForTimezoneTest(t, repo, "wh-failure-closed@example.com")
	sqlDB, err := repo.database.DB()
	if err != nil {
		t.Fatalf("sql handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := repo.MarkWebhookDelivered(context.Background(), user.ID, time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC), 0); err == nil {
		t.Fatal("a delivery mark on a closed database reported success")
	}
}

// TestAccountDeletionLeavesNoFailureRecord: deletion removes the row, so the
// failure columns go with it.
func TestAccountDeletionLeavesNoFailureRecord(t *testing.T) {
	repo := openWebhookRepoForTest(t)
	user := createUserForTimezoneTest(t, repo, "wh-failure-delete@example.com")
	seedWebhookFailureForTest(t, repo, user.ID)
	if err := repo.DeleteAccountAndRelatedData(context.Background(), shownAccountForTest(t, repo.database, user.ID)); err != nil {
		t.Fatalf("DeleteAccountAndRelatedData: %v", err)
	}
	var remaining int64
	if err := repo.database.Model(&models.User{}).Where("id = ?", user.ID).Count(&remaining).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if remaining != 0 {
		t.Fatal("the deleted account's row, and its failure record, survived")
	}
}

func TestMarkWebhookFailedRecordsUnderTheClaimedEpochOnly(t *testing.T) {
	repo := openWebhookRepoForTest(t)
	ctx := context.Background()
	user := createUserForTimezoneTest(t, repo, "wh-failure-epoch@example.com")
	other := createUserForTimezoneTest(t, repo, "wh-failure-other@example.com")
	epoch := reloadUserForWebhook(t, repo, user.ID).WebhookConfigVersion
	failedAt := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)

	if err := repo.MarkWebhookFailed(ctx, user.ID, failedAt, "rejected", epoch+1); err != nil {
		t.Fatalf("MarkWebhookFailed (moved epoch): %v", err)
	}
	if reloadUserForWebhook(t, repo, user.ID).WebhookLastFailedAt != nil {
		t.Fatal("a failure was recorded against a configuration the owner has since changed")
	}

	if err := repo.MarkWebhookFailed(ctx, user.ID, failedAt, "rejected", epoch); err != nil {
		t.Fatalf("MarkWebhookFailed: %v", err)
	}
	stored := reloadUserForWebhook(t, repo, user.ID)
	if stored.WebhookLastFailedAt == nil || !stored.WebhookLastFailedAt.Equal(failedAt) || stored.WebhookLastFailureReason == nil || *stored.WebhookLastFailureReason != "rejected" {
		t.Fatalf("the failure was not recorded: %v %v", stored.WebhookLastFailedAt, stored.WebhookLastFailureReason)
	}
	if stored.WebhookConfigVersion != epoch {
		t.Fatal("recording a failure advanced the revocation epoch")
	}

	if err := repo.MarkWebhookFailed(ctx, user.ID, failedAt.Add(-time.Hour), "unreachable", epoch); err != nil {
		t.Fatalf("MarkWebhookFailed (older): %v", err)
	}
	if got := reloadUserForWebhook(t, repo, user.ID); !got.WebhookLastFailedAt.Equal(failedAt) || *got.WebhookLastFailureReason != "rejected" {
		t.Fatal("an older failure walked the record backwards")
	}

	if got := reloadUserForWebhook(t, repo, other.ID); got.WebhookLastFailedAt != nil || got.WebhookLastFailureReason != nil {
		t.Fatal("recording one owner's failure touched another owner's row")
	}
	if err := repo.MarkWebhookFailed(ctx, 0, failedAt, "rejected", epoch); err == nil {
		t.Fatal("a zero owner id must be refused")
	}
}

// TestEveryDeliveryMarkClearAlsoClearsTheFailure is the completeness guard,
// derived from the file: every function that names webhook_last_delivered_at in
// an update map names both failure columns too, and the failure columns appear
// nowhere else except MarkWebhookFailed, their one setter.
func TestEveryDeliveryMarkClearAlsoClearsTheFailure(t *testing.T) {
	const path = "user_repository.go"
	const markColumn = `"webhook_last_delivered_at"`
	failureColumns := []string{`"webhook_last_failed_at"`, `"webhook_last_failure_reason"`}

	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), path, source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	named := map[string]map[string]bool{}
	note := func(function, column string) {
		if named[function] == nil {
			named[function] = map[string]bool{}
		}
		named[function][column] = true
	}
	for _, declaration := range parsed.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Body == nil {
			continue
		}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			var literal *ast.BasicLit
			switch typed := node.(type) {
			case *ast.KeyValueExpr:
				literal, _ = typed.Key.(*ast.BasicLit)
			case *ast.IndexExpr:
				literal, _ = typed.Index.(*ast.BasicLit)
			}
			if literal != nil && literal.Kind == token.STRING {
				note(function.Name.Name, literal.Value)
			}
			return true
		})
	}

	markWriters := 0
	var missing, stray []string
	for function, columns := range named {
		if columns[markColumn] {
			markWriters++
			for _, failure := range failureColumns {
				if !columns[failure] {
					missing = append(missing, function+" "+failure)
				}
			}
			continue
		}
		if function == "MarkWebhookFailed" {
			continue
		}
		for _, failure := range failureColumns {
			if columns[failure] {
				stray = append(stray, function+" "+failure)
			}
		}
	}
	if markWriters < 5 {
		t.Fatalf("found only %d delivery-mark writers: the scan is not measuring what it claims", markWriters)
	}
	sort.Strings(missing)
	sort.Strings(stray)
	if len(missing) > 0 {
		t.Fatalf("these clear the delivery mark but leave the last failure standing: %v", missing)
	}
	if len(stray) > 0 {
		t.Fatalf("these write a failure column without the delivery mark beside it: %v", stray)
	}
}
