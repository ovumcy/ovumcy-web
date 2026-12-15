package db

import (
	"context"

	"gorm.io/gorm"
)

// SQLiteJournal cuts the SQLite write-ahead log after an erasure a service
// commits on its own transaction (a day delete, a note clear), as the
// account-wide erasures do in UserRepository. It holds the pool, never a
// transaction handle: a checkpoint cannot run inside a transaction.
type SQLiteJournal struct {
	database *gorm.DB
}

func NewSQLiteJournal(database *gorm.DB) *SQLiteJournal {
	return &SQLiteJournal{database: database}
}

func (journal *SQLiteJournal) TruncateAfterErasure(ctx context.Context) {
	truncateSQLiteJournalBestEffort(ctx, journal.database)
}
