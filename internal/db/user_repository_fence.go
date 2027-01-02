package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// CalendarFeedFence records, OUTSIDE the database, that the set of armed
// calendar feeds — or a session, credential or login identity — just changed.
// Every write in this package that arms, rotates or removes a feed calls it,
// except the two boot-time bulk disarms, in the same shape and for the same
// reason the webhook revocation epoch is advanced by every writer of a delivery
// configuration: a revocation that exists only inside the database is undone by
// restoring a backup taken before it, and the restored rows carry no sign that
// it happened.
//
// Each advance writes the fence file, then runs commit — the writer's own
// transaction — with the token that transaction records as the database half
// beside the protected row ("" when it records none), all under the fence's
// lock. runFencedWrite is the one builder of that transaction.
//
// Implemented by services.CalendarFeedRestoreFence; declared here so this layer
// depends on the behaviour rather than on the layer above it.
type CalendarFeedFence interface {
	Advance(ctx context.Context, commit func(marker string) error) error
	AdvanceOrRefuse(ctx context.Context, commit func(marker string) error) error
	AdvanceOrDiverge(ctx context.Context, commit func(marker string) error) error
}

// calendarFeedFenceAdvance is one of CalendarFeedFence's three methods, bound
// to a fence.
type calendarFeedFenceAdvance func(ctx context.Context, commit func(marker string) error) error

// readCommitted opens a transaction at PostgreSQL's own default level, whatever
// default the operator gave the database. At REPEATABLE READ every statement
// reads the state from before the transaction's first one, so an erasure that
// waited for a journal row to be written would not see that row, and the id of
// the erased account would stay in it. SQLite has one level and ignores it.
// Regression: TestAnErasureAndAJournalRowNeverLeaveTheErasedID.
var readCommitted = &sql.TxOptions{Isolation: sql.LevelReadCommitted}

// runFencedWrite is how every revoke-or-erase writer reaches the database:
// advance writes the fence file first, then calls back into the ONE
// transaction built here, which records the marker it is handed and runs write
// — the protected row write — beside it (WEB-505). A consistent backup taken
// at any moment therefore holds either the old marker and the old row, with
// the file already ahead, which the next boot reads as a restore, or the new
// marker and the new row together; never the new marker beside a row the
// writer has not yet revoked. write must issue every statement through the tx
// it is handed, never through the repository's own handle. A nil advance (no
// fence wired) runs the same transaction with no marker.
//
// The transaction is readCommitted: a write that waited for the account's row
// must see what the transaction it waited for has stored.
func runFencedWrite(ctx context.Context, database *gorm.DB, advance calendarFeedFenceAdvance, write func(tx *gorm.DB) error) error {
	commit := func(marker string) error {
		return database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if marker != "" {
				if err := setAppStateTx(tx, models.AppStateKeyCalendarFeedRestoreFence, marker); err != nil {
					return err
				}
			}
			return write(tx)
		}, readCommitted)
	}
	if advance == nil {
		return commit("")
	}
	return advance(ctx, commit)
}

// errFencedWriteInsideTransaction refuses a calendar-feed-fenced write on a
// repository OnTransactionOf bound to an open transaction.
var errFencedWriteInsideTransaction = errors.New("calendar-feed fenced write refused inside an open transaction")

type ownerSessionBinding struct {
	userID         uint
	sessionVersion int
}

// UnderOwnerSession is this repository with every fenced write (the ones that
// go through advanceCalendarFeedFence*) refused with
// models.ErrAuthSessionVersionChanged unless userID's stored
// auth_session_version is still sessionVersion. The check locks the owner row
// inside the write's own transaction, which the fence opens while holding its
// writer lock. Clear-data takes the fence lock before the row lock too, so the
// order is the same on every path: a refused write cannot outlive the wipe,
// and the guard cannot deadlock with it, as an owner-row lock taken around
// the fence would. Writes that bypass the fence are not checked; callers hand
// out only the fenced write they bound this for.
func (repo *UserRepository) UnderOwnerSession(userID uint, sessionVersion int) *UserRepository {
	return &UserRepository{
		database:          repo.database,
		calendarFeedFence: repo.calendarFeedFence,
		ownerSession:      &ownerSessionBinding{userID: userID, sessionVersion: sessionVersion},
		onCheckedTx:       repo.onCheckedTx,
	}
}

// newAccountOwnerID is the owner a fenced account creation writes for: none
// yet, so a repository bound to an owner session refuses it.
const newAccountOwnerID uint = 0

// require is the owner-session check on tx for a write of userID's rows. A
// write for any owner other than the one the session was checked for is
// refused, or the check would vouch for rows it never looked at.
func (binding *ownerSessionBinding) require(ctx context.Context, tx *gorm.DB, userID uint) error {
	if userID == 0 || userID != binding.userID {
		return models.ErrAuthSessionVersionChanged
	}
	return requireOwnerSessionVersionForUpdate(ctx, tx, binding.userID, binding.sessionVersion)
}

// checkedWrite is write of userID's rows preceded, on the same transaction, by
// the owner-session check UnderOwnerSession bound.
func (repo *UserRepository) checkedWrite(ctx context.Context, userID uint, write func(tx *gorm.DB) error) func(tx *gorm.DB) error {
	binding := repo.ownerSession
	if binding == nil {
		return write
	}
	return func(tx *gorm.DB) error {
		if err := binding.require(ctx, tx, userID); err != nil {
			return err
		}
		return write(tx)
	}
}

// refuseFencedWriteInsideTransaction is the onCheckedTx refusal every fenced
// write helper checks first.
func (repo *UserRepository) refuseFencedWriteInsideTransaction() error {
	if repo.onCheckedTx {
		return errFencedWriteInsideTransaction
	}
	return nil
}

// advanceCalendarFeedFence is called by every write that changes which calendar
// feeds are armed, and every one of them calls it BEFORE that write. The rule
// is that the fence may never be BEHIND the row state. Advancing after leaves a
// window in which the row says revoked and the fence does not, and a restore
// across that window revives the feed — the defect this whole mechanism exists
// for. Advancing first cannot produce it: a crash in the window leaves the fence
// ahead of a row that never changed, which is a still-armed feed and an
// operation the owner never saw succeed, so they retry it. After an advance the
// two halves AGREE, so no later boot disarms on its account; the safety comes
// from the ordering itself, never from a boot-time backstop.
//
// A backup taken INSIDE the window cannot revive anything either (WEB-505):
// the database half of the token commits in the SAME transaction as the row
// write (runFencedWrite), so a consistent snapshot holds the new marker only
// beside the new row. A snapshot taken after the file write and before that
// transaction holds the old marker while the file holds the new token, and
// the boot over its restore reads the disagreement as a restore and revokes.
//
// What failure of the advance itself does differs by caller:
//
//   - SaveCalendarFeedToken and ClearCalendarFeedToken return it. There the
//     write IS the arming or the revocation, so a fence that cannot record it
//     refuses the operation and the owner retries. SaveWebhookSettings and
//     RemoveWebhookDestination return it too (WEB-408): no feed moves there,
//     but the write can withdraw a webhook endpoint, and a restore across it
//     the fence never saw would hand that endpoint back to the next notify
//     pass. The fence is the only restore detector the boot pass has, so a
//     revocation it does not record is one no boot can answer.
//     Advance retries an unwritable fence file, then refuses it as well as a
//     database failure (WEB-414), so a fence volume that stays broken costs
//     the owner one retry rather than costing every owner the next boot's
//     full restore revocation. A file that reads as absent — an unmounted
//     volume — is refused too (WEB-469): mounted again, its old token agrees
//     with a restored pre-revocation backup.
//   - Every session or credential writer — sign-out, password change, TOTP
//     toggle, operator email re-home, OIDC link and unlink in
//     OIDCIdentityRepository, recovery-code rotation, the operator reset, the
//     reset-token redeem — goes through advanceCalendarFeedFenceOrRefuse,
//     which retries a failed fence-file write and returns the refusal when
//     every retry fails (WEB-464).
//   - Clear-data and account erasure go through
//     advanceCalendarFeedFenceBestEffort and proceed: refusing would keep
//     health data the owner asked to have gone over a fence volume.
//
// This reasoning is the server's own; it holds only for a write acting on the
// account's OWN feed, never for the operator CLI acting on someone else's,
// which is why the operator CLI first confirms the fence (ConfirmAdvances in
// internal/services), after which every advance refuses an unset fence path
// too.
//
// Deliberately NOT called by the two boot-time bulk disarms: the restore fence
// records its own token immediately after its disarm, and the key-rotation
// sentinel's disarm is answered by the key epoch, which a restore brings back
// together with the rows it belongs to. Nor by BackfillCalendarFeedVerifierMAC,
// which neither grants nor removes access — it rewrites a derived column for a
// token that already verified, on a read path taken by every first poll.
//
// The fence file is written first; write — the row write — then runs inside
// the transaction that records the database half (runFencedWrite). A refusal
// never runs write.
func (repo *UserRepository) advanceCalendarFeedFence(ctx context.Context, userID uint, write func(tx *gorm.DB) error) error {
	if err := repo.refuseFencedWriteInsideTransaction(); err != nil {
		return err
	}
	var advance calendarFeedFenceAdvance
	if repo.calendarFeedFence != nil {
		advance = repo.calendarFeedFence.Advance
	}
	return runFencedWrite(ctx, repo.database, advance, repo.checkedWrite(ctx, userID, write))
}

// advanceCalendarFeedFenceOrRefuse is the form for every write that revokes
// sessions or changes a credential or the login identity (WEB-418): a restore
// across one of them would revive the cookie, password, second factor or
// identity it replaced, so it moves the fence as a feed revocation does, the
// file BEFORE the row write (WEB-397), and the database half in the row
// write's own transaction (WEB-505). A refusal never runs write.
//
// It calls AdvanceOrRefuse: a transient fence-file failure is retried away, and
// a persistent one refuses with nothing written in either half (WEB-464).
// Moving the database half alone instead, as these writers did after WEB-454,
// leaves the file at the token a backup taken before the write also holds, so
// restoring that backup before the next boot reads as continuity and revives
// what the write revoked.
func (repo *UserRepository) advanceCalendarFeedFenceOrRefuse(ctx context.Context, userID uint, write func(tx *gorm.DB) error) error {
	if err := repo.refuseFencedWriteInsideTransaction(); err != nil {
		return err
	}
	return advanceFenceOrRefuse(ctx, repo.database, repo.calendarFeedFence, repo.checkedWrite(ctx, userID, write))
}

func advanceFenceOrRefuse(ctx context.Context, database *gorm.DB, fence CalendarFeedFence, write func(tx *gorm.DB) error) error {
	var advance calendarFeedFenceAdvance
	if fence != nil {
		advance = fence.AdvanceOrRefuse
	}
	return runFencedWrite(ctx, database, advance, write)
}

// advanceCalendarFeedFenceBestEffort is the form for clear-data and account
// erasure, whose feed clear is a side effect: refusing an erasure because a
// calendar-feed marker could not be written would keep health data the owner
// asked to have gone, while the hole the divergence leaves — a pre-erasure
// backup restored before the next boot — brings that data back with the
// restore itself. Its error is the erasure's own (or, from a fence the
// operator CLI confirmed, that fence's refusal, which runs no write); the
// server's fence never refuses here.
//
// It calls AdvanceOrDiverge, never Advance: an unwritable fence file, after the
// retries, must not leave both halves agreeing across a write that proceeds, so
// the database half moves alone, in the erasure's transaction, and the next
// boot runs the full ContinuityBroken pass. The remaining route — a failed
// token mint, neither half written over a writable fence — WOULD lose the
// record, and takes an OS-level entropy fault; the fence marks it unreachable
// for the same reason.
func (repo *UserRepository) advanceCalendarFeedFenceBestEffort(ctx context.Context, userID uint, write func(tx *gorm.DB) error) error {
	if err := repo.refuseFencedWriteInsideTransaction(); err != nil {
		return err
	}
	var advance calendarFeedFenceAdvance
	if repo.calendarFeedFence != nil {
		advance = repo.calendarFeedFence.AdvanceOrDiverge
	}
	return runFencedWrite(ctx, repo.database, advance, repo.checkedWrite(ctx, userID, write))
}
