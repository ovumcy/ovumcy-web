package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// operatorActionBootLineCap bounds how many journal rows one start prints. The
// rows past it stay in the table and are counted on a closing line.
const operatorActionBootLineCap = 50

// reportOperatorActions is the boot pass over the operator journal: it prints
// one always-on line per action the command line recorded since the previous
// start (at most the cap), marks exactly the rows it printed reported so the
// next start does not print them again and does print the ones past the cap,
// and deletes rows past their retention.
//
// Reporting comes before the purge so a row that is both unreported and past
// retention is still said once. A row recorded while this pass runs is left for
// the next start: the pass reads a high-water mark first and touches nothing
// above it.
func reportOperatorActions(ctx context.Context, repo *db.OperatorActionRepository, now time.Time, printLine func(string)) error {
	through, err := repo.MaxUnreportedID(ctx)
	if err != nil {
		return fmt.Errorf("read the operator journal: %w", err)
	}
	if through != 0 {
		rows, total, err := repo.ListUnreported(ctx, through, operatorActionBootLineCap)
		if err != nil {
			return fmt.Errorf("read the operator journal: %w", err) // codecov:ignore -- reachable only when the database fails between the high-water read just above and this one
		}
		for _, line := range operatorActionStartupMessages(rows, total) {
			printLine(line)
		}
		// Only the rows printed above: the ones past the cap stay unreported and
		// are printed by the next start.
		printed := make([]uint, 0, len(rows))
		for _, row := range rows {
			printed = append(printed, row.ID)
		}
		if err := repo.MarkReported(ctx, printed, now); err != nil {
			return fmt.Errorf("mark the operator journal reported: %w", err)
		}
	}
	if _, err := repo.PurgeOlderThan(ctx, now.Add(-db.OperatorActionRetention)); err != nil {
		return fmt.Errorf("purge the operator journal: %w", err)
	}
	return nil
}

// operatorActionStartupMessages renders the lines for the rows read. Every
// field is a closed value written by the CLI (a command name, an id, an outcome,
// option names), and %q escapes any control character in the two text ones, so
// no row can forge or split a log line.
func operatorActionStartupMessages(rows []models.OperatorAction, total int64) []string {
	messages := make([]string, 0, len(rows)+1)
	for _, row := range rows {
		owner := "none"
		if row.TargetUserID != nil {
			owner = strconv.FormatUint(uint64(*row.TargetUserID), 10)
		}
		outcome := strconv.Quote(row.Outcome)
		switch row.Outcome {
		case models.OperatorActionOutcomeOK, models.OperatorActionOutcomeRefused, models.OperatorActionOutcomeFailed:
			outcome = row.Outcome
		}
		message := fmt.Sprintf("operator action: at=%s command=%q owner id=%s outcome=%s",
			row.OccurredAt.UTC().Format(time.RFC3339), row.Command, owner, outcome)
		if row.Flags != "" {
			message += fmt.Sprintf(" flags=%q", row.Flags)
		}
		messages = append(messages, message)
	}
	if more := total - int64(len(rows)); more > 0 {
		messages = append(messages, fmt.Sprintf("operator action: … and %d more recorded since the previous start (see the operator_actions table)", more))
	}
	return messages
}
