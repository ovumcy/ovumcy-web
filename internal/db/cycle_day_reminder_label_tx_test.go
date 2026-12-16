package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// TestCycleDayReminderUpdateReportsABlankedLabelFromInsideItsTransaction: the
// stored label that decides whether an edit erased text is read on the update's
// own transaction, so a same-owner edit between a separate read and the write
// cannot hide the erasure from the caller that owes the WAL cut.
func TestCycleDayReminderUpdateReportsABlankedLabelFromInsideItsTransaction(t *testing.T) {
	users, rules := openCycleDayReminderReposForTest(t)
	user := createUserForTimezoneTest(t, users, "cdr-label-tx@example.com")
	ctx := context.Background()
	rule := createCycleDayRuleForTest(t, rules, user.ID, 5, 9)

	labelReadsOnATransaction := []bool{}
	err := users.database.Callback().Query().Before("gorm:query").Register("test:label_read_tx", func(tx *gorm.DB) {
		if tx.Statement.Table != "cycle_day_reminders" {
			return
		}
		_, inTransaction := tx.Statement.ConnPool.(*sql.Tx)
		labelReadsOnATransaction = append(labelReadsOnATransaction, inTransaction)
	})
	if err != nil {
		t.Fatalf("register callback: %v", err)
	}

	blank := models.CycleDayReminderInput{CycleDay: 5, RemindAtHour: 9}
	cleared, err := rules.UpdateReportingLabelCleared(ctx, user.ID, rule.ID, blank)
	if err != nil || !cleared {
		t.Fatalf("blanking a stored label must report it, got cleared=%t err=%v", cleared, err)
	}
	if len(labelReadsOnATransaction) != 1 || !labelReadsOnATransaction[0] {
		t.Fatalf("the stored label must be read once, on the update's transaction, got %v", labelReadsOnATransaction)
	}
	cleared, err = rules.UpdateReportingLabelCleared(ctx, user.ID, rule.ID, blank)
	if err != nil || cleared {
		t.Fatalf("blanking an already blank label erases nothing, got cleared=%t err=%v", cleared, err)
	}
	cleared, err = rules.UpdateReportingLabelCleared(ctx, user.ID, rule.ID, cycleDayReminderInputForTest(5, 9))
	if err != nil || cleared {
		t.Fatalf("setting a label erases nothing, got cleared=%t err=%v", cleared, err)
	}
	cleared, err = rules.UpdateReportingLabelCleared(ctx, user.ID, rule.ID+99, blank)
	if !errors.Is(err, ErrCycleDayReminderNotFound) || cleared {
		t.Fatalf("a missing rule is not found and erases nothing, got cleared=%t err=%v", cleared, err)
	}
}
