package db

import (
	"context"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// ErrUserOwnerRequired is returned when a write that acts on exactly one
// account arrives with no account to act on. A zero id is invalid input, not a
// wildcard and not a no-op: Where("id = ?", 0) matches zero rows and reports
// nil, so the caller is told its write succeeded while nothing was written.
// Most users-table UPDATEs in this package are scoped through scopedUserUpdate or
// scopedUserUpdateTx (via requireUserOwnerID), the only two builders of the
// bare `id = ?` clause. A handful of compare-and-set writers build a compound
// `id = ? AND <extra predicate>` clause instead (a webhook watermark claim, a
// one-time reveal claim, a CAS credential rotation): those either inspect
// RowsAffected themselves and report a zero-row outcome honestly to the
// caller, or — where a zero-row outcome is legitimately silent by design
// (MarkWebhookDelivered, ReleaseWebhookWatermark,
// BackfillCalendarFeedVerifierMAC, MarkCalendarFeedPolled) — call
// requireUserOwnerID directly before building the query, so a zero id cannot
// hide behind that silence.
// TestUserRepositoryUpdatesGoThroughTheScopingHelper enforces both shapes.
var ErrUserOwnerRequired = models.ErrUserOwnerRequired

type UserRepository struct {
	database *gorm.DB
	// calendarFeedFence is nil in tests and in any binary that provably never
	// changes feed state; the advance is then a no-op. Production wiring goes
	// through bootstrap.BuildRepositories, which always attaches one.
	calendarFeedFence CalendarFeedFence
	// ownerSession, when set (UnderOwnerSession), is checked inside every fenced
	// write's own transaction before the write runs.
	ownerSession *ownerSessionBinding
	// onCheckedTx (OnTransactionOf): the handle is a transaction that already
	// holds the owner row, so a fenced write here would take the fence's writer
	// lock after the row — the reverse of clear-data's order — and is refused.
	onCheckedTx bool
}

func NewUserRepository(database *gorm.DB) *UserRepository {
	return &UserRepository{database: database}
}

// OnTransactionOf is this repository on the handle of logs: inside
// DailyLogRepository.WithinTransaction its writes commit or roll back with that
// transaction, under its owner-session check. Its fenced writes refuse
// (errFencedWriteInsideTransaction): they run on the unbound repository, whose
// fence lock is taken before the owner row.
func (repo *UserRepository) OnTransactionOf(logs *DailyLogRepository) *UserRepository {
	return &UserRepository{database: logs.database, onCheckedTx: true}
}

// requireUserOwnerID refuses a zero id rather than letting it reach a
// `WHERE id = ?` that a zero id would turn into a silent no-op. See
// ErrUserOwnerRequired.
func requireUserOwnerID(userID uint) error {
	if userID == 0 {
		return ErrUserOwnerRequired
	}
	return nil
}

// scopedUserUpdate is the single builder of a users-table UPDATE query in
// this repository outside a transaction: it refuses a zero id and returns a
// query already scoped to exactly one row, `Model(&models.User{}).Where("id =
// ?", userID)`. Every method of this package that mutates a users row goes
// through it (or scopedUserUpdateTx, which takes the handle) rather than
// repeating the WHERE clause, so a call site cannot drop the zero-id guard by
// omission and a new site is covered by construction.
// Guarded by TestUserRepositoryUpdatesGoThroughTheScopingHelper.
func (repo *UserRepository) scopedUserUpdate(ctx context.Context, userID uint) (*gorm.DB, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return nil, err
	}
	return repo.database.WithContext(ctx).Model(&models.User{}).Where("id = ?", userID), nil
}

// scopedUserUpdateTx is scopedUserUpdate's in-transaction variant: a writer
// running inside `Transaction(func(tx *gorm.DB) error {...})` must build its
// query off tx, never off repo.database, or it would re-enter a connection
// outside the transaction's own. Same refusal, same query shape.
func scopedUserUpdateTx(tx *gorm.DB, userID uint) (*gorm.DB, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return nil, err
	}
	return tx.Model(&models.User{}).Where("id = ?", userID), nil
}
