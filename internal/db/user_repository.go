package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"maps"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

// CalendarFeedFence records, OUTSIDE the database, that the set of armed
// calendar feeds — or a session, credential or login identity — just changed. Every write below that arms, rotates or removes
// a feed calls it, in the same shape and for the same reason the webhook
// revocation epoch is advanced by every writer of a delivery configuration: a
// revocation that exists only inside the database is undone by restoring a
// backup taken before it, and the restored rows carry no sign that it happened.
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

func (repo *UserRepository) CountUsers(ctx context.Context) (int64, error) {
	var count int64
	if err := repo.database.WithContext(ctx).Model(&models.User{}).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (repo *UserRepository) ListOperatorUserSummaries(ctx context.Context) ([]models.OperatorUserSummary, error) {
	summaries := make([]models.OperatorUserSummary, 0)
	if err := repo.database.WithContext(ctx).
		Model(&models.User{}).
		Select("id", "display_name", "email", "role", "onboarding_completed", "created_at").
		Order("created_at ASC").
		Order("id ASC").
		Find(&summaries).Error; err != nil {
		return nil, err
	}
	return summaries, nil
}

func (repo *UserRepository) FindByID(ctx context.Context, userID uint) (models.User, error) {
	var user models.User
	if err := repo.database.WithContext(ctx).First(&user, userID).Error; err != nil {
		return models.User{}, err
	}
	return user, nil
}

func (repo *UserRepository) FindByIDOptional(ctx context.Context, userID uint) (models.User, bool, error) {
	var user models.User
	if err := repo.database.WithContext(ctx).First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.User{}, false, nil
		}
		return models.User{}, false, err
	}
	return user, true, nil
}

// FindAllByNormalizedEmail is the ONLY row-returning lookup by email this
// repository offers. It returns every matching row, ordered by id, because a
// database without idx_users_email_normalized can hold more than one row on
// one mailbox — the migration refuses to build the index over duplicates, so
// only an index dropped or restored away outside the app leaves that state —
// and a single-row lookup would hand back whichever row the query reached
// first. There is deliberately no single-row variant: every caller resolves
// through services.resolveUniqueUserByEmail, which refuses an ambiguous match
// (email_lookup_ambiguity_guard_test.go in internal/services keeps it so).
func (repo *UserRepository) FindAllByNormalizedEmail(ctx context.Context, email string) ([]models.User, error) {
	var users []models.User
	if err := repo.database.WithContext(ctx).
		Where("lower(trim(email)) = ?", email).
		Order("id ASC").
		Find(&users).Error; err != nil {
		return nil, err
	}
	return users, nil
}

func (repo *UserRepository) ExistsByNormalizedEmail(ctx context.Context, email string) (bool, error) {
	var matched int64
	if err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("lower(trim(email)) = ?", email).
		Count(&matched).Error; err != nil {
		return false, err
	}
	return matched > 0, nil
}

// ExistsByNormalizedEmailExcludingUser reports whether any user OTHER than
// excludeUserID already answers to the normalized email. The boot-time email
// renormalizer needs the self-exclusion: rewriting a row whose stored value
// differs from the canonical form only by case or whitespace would otherwise
// see the row itself as the "conflict" and skip the repair.
func (repo *UserRepository) ExistsByNormalizedEmailExcludingUser(ctx context.Context, email string, excludeUserID uint) (bool, error) {
	var count int64
	err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("lower(trim(email)) = ? AND id != ?", email, excludeUserID).
		Count(&count).Error
	return count > 0, err
}

// RenormalizeUserEmail rewrites one user's stored email to its canonical form
// under a compare-and-set on the previous value: if the row changed between
// the read and this write, zero rows match and the caller sees changed=false
// instead of clobbering a concurrent update. It deliberately does not bump
// auth_session_version — the mailbox identity is unchanged, only its stored
// spelling; this is a repair, not a credential rotation.
func (repo *UserRepository) RenormalizeUserEmail(ctx context.Context, userID uint, fromEmail string, toEmail string) (bool, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND email = ?", userID, fromEmail).
		Update("email", toEmail)
	return result.RowsAffected == 1, result.Error
}

// SetUserEmailByIDAndRevokeSessions re-homes ONE account to a new address, and
// unlike RenormalizeUserEmail above it DOES bump auth_session_version, in the
// same statement: the stored email is the login identity — the value both
// AuthenticateCredentials and the OIDC email match resolve an account by — so
// changing it is a change to the account's security posture, and no cookie
// issued against the old identity may keep resolving.
//
// The CAS on the previous value is what makes it safe to run against an
// instance that is up: fromEmail is the exact string the operator was shown by
// `users list`, so a row that moved between that listing and this write matches
// zero rows and the caller reports a conflict instead of overwriting whatever
// stands there now. Uniqueness is not decided here — the unique index on
// lower(trim(email)) is, and its violation surfaces as the error.
//
// It deliberately leaves the calendar-feed columns alone. Re-homing an address
// is a repair of a locked-out account, not a compromise event, so it follows
// the routine-password-change arm of the force-rotate rule: the feed capability
// belongs to the account, not to the address, and the owner keeps the manual
// rotate control.
func (repo *UserRepository) SetUserEmailByIDAndRevokeSessions(ctx context.Context, userID uint, fromEmail string, toEmail string) (bool, error) {
	// A zero id re-homes nothing, and the fence advanced for it would record a
	// revocation that never happened.
	if err := requireUserOwnerID(userID); err != nil {
		return false, err
	}
	var rehomed bool
	err := repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).
			Where("id = ? AND email = ?", userID, fromEmail).
			Updates(map[string]any{
				"email":                toEmail,
				"auth_session_version": gorm.Expr("auth_session_version + 1"),
			})
		if result.Error != nil {
			return classifyUniqueConstraintError(result.Error, "users.email")
		}
		rehomed = result.RowsAffected == 1
		return nil
	})
	if err != nil {
		return false, err
	}
	return rehomed, nil
}

// requireOwnerRole is the persistence half of the owner-role-only boundary, and
// it runs on both account-creating methods below — the only two writes in this
// package that put a role into the users table.
//
// The column's CHECK still admits 'partner', a role the product does not have:
// no constant declares it, no handler or template reads it, and narrowing the
// constraint would mean rebuilding the users table on SQLite, which has no
// ALTER for a CHECK. That rebuild would DROP the account table, and with
// foreign_keys=ON a DROP TABLE fires every ON DELETE CASCADE hanging off it, so
// the migration that tightened one unused constant would delete every day log
// on the instance. The value is therefore refused where it is written instead
// of where it is stored, which is also the only place any current caller can
// reach: containment used to be web-policy only
// (`docs/SECURITY_INVARIANTS.md` → the owner-role-only privacy boundary), and a
// row carrying another role would be accepted by the database and then read by
// code written on the assumption that owner is the only role.
//
// An empty role is the one value that is not a rejection: it means "take the
// column default", which is owner. It is written out explicitly so the row
// never depends on the gorm tag and the migration default agreeing.
func requireOwnerRole(user *models.User) error {
	if user == nil {
		return ErrUnsupportedUserRole
	}
	if user.Role == "" {
		user.Role = models.RoleOwner
		return nil
	}
	if user.Role != models.RoleOwner {
		return ErrUnsupportedUserRole
	}
	return nil
}

// Create and CreateUserWithSymptoms are the only writes that insert a users
// row, and both advance the restore fence before the insert (WEB-538). A row
// created after a backup is invisible to the restore that drops it, and the
// id counter returns to the backup's value, so the next account reuses the
// id at the default session version: a restore the fence never saw would let
// the first account's cookie resolve as the second owner. The advance is the
// refusing form, as for every session writer: a fence volume that stays
// unwritable refuses the creation as an ordinary failure, with the file and
// the database marker both untouched (WEB-464).
func (repo *UserRepository) Create(ctx context.Context, user *models.User) error {
	if err := requireOwnerRole(user); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, newAccountOwnerID, func(tx *gorm.DB) error {
		return classifyUserCreateError(tx.Create(user).Error)
	})
}

// AccountsExistError refuses a firstOnly creation on an instance that already
// holds an account.
type AccountsExistError struct{}

func (AccountsExistError) Error() string              { return "an account already exists" }
func (AccountsExistError) AccountsAlreadyExist() bool { return true }

func (repo *UserRepository) CreateUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType) error {
	return repo.createUserWithSymptoms(ctx, user, symptoms, false, nil)
}

// CreateUserWithSymptomsAndPickup creates the account of a web sign-up together
// with the register-pickup grant that will show its recovery code: an account
// whose grant could not be stored would exist with a code nobody has seen, so
// neither is written without the other. pickup names the nonce and the expiry;
// the owner is the account created here. firstOnly creates on an empty instance
// only (requireNoAccountsTx).
func (repo *UserRepository) CreateUserWithSymptomsAndPickup(ctx context.Context, user *models.User, symptoms []models.SymptomType, pickup models.RegisterPickupToken, firstOnly bool) error {
	return repo.createUserWithSymptoms(ctx, user, symptoms, firstOnly, func(tx *gorm.DB) error {
		if err := issueRegisterPickupTokenTx(tx, pickup.Nonce, user.ID, pickup.ExpiresAt); err != nil {
			return &RegisterPickupIssueError{Err: err}
		}
		return nil
	})
}

// CreateUserWithSymptomsAndIdentity creates the account of a first provider
// sign-in together with the identity that signs it in: an account without one
// would hold the address and refuse the person it was made for, so neither is
// written without the other. The identity's owner is the account created here,
// never one the caller names, so this write cannot bind an existing account.
// firstOnly as in CreateUserWithSymptomsAndPickup.
func (repo *UserRepository) CreateUserWithSymptomsAndIdentity(ctx context.Context, user *models.User, symptoms []models.SymptomType, identity models.OIDCIdentity, firstOnly bool) error {
	return repo.createUserWithSymptoms(ctx, user, symptoms, firstOnly, func(tx *gorm.DB) error {
		identity.UserID = user.ID
		if err := classifyOIDCIdentityCreateError(tx.Create(&identity).Error); err != nil {
			return &OIDCIdentityLinkError{Err: err}
		}
		return nil
	})
}

// requireNoAccountsTx refuses unless the instance holds no account. It shares
// the insert's transaction: SQLite write transactions open with BEGIN
// IMMEDIATE, and on Postgres a self-conflicting table lock serializes two
// racing first sign-ups, so only one can land.
func requireNoAccountsTx(tx *gorm.DB) error {
	var lockErr error
	if tx.Name() == string(DriverPostgres) {
		lockErr = tx.Exec("LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE").Error
	}
	var count int64
	if err := errors.Join(lockErr, tx.Model(&models.User{}).Count(&count).Error); err != nil {
		return err
	}
	if count != 0 {
		return AccountsExistError{}
	}
	return nil
}

// createUserWithSymptoms inserts the account and its seed symptoms in one
// transaction. companion, when given, writes in that transaction what the
// account must not exist without, once user.ID is assigned.
func (repo *UserRepository) createUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType, firstOnly bool, companion func(tx *gorm.DB) error) error {
	if err := requireOwnerRole(user); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, newAccountOwnerID, func(tx *gorm.DB) error {
		if firstOnly {
			if err := requireNoAccountsTx(tx); err != nil {
				return err
			}
		}
		if err := classifyUserCreateError(tx.Create(user).Error); err != nil {
			return err
		}
		if companion != nil {
			if err := companion(tx); err != nil {
				return err
			}
		}
		if len(symptoms) == 0 {
			return nil
		}

		prepared := make([]models.SymptomType, len(symptoms))
		copy(prepared, symptoms)
		for index := range prepared {
			prepared[index].UserID = user.ID
		}

		// The seed rows go in through this transaction's own handle rather
		// than through SymptomRepository, so they are held to the same owner
		// check its inserts are: the id stamped above comes from the insert
		// one statement earlier, and a row that ended up with a zero owner
		// would be unreachable by every owner-scoped read and by account
		// erasure.
		// codecov:ignore:start -- no test can drive this arm: user.ID is
		// assigned by the insert one statement earlier in this same
		// transaction, so prepared never carries a zero owner while that
		// insert succeeds, and the function returns before here when it does
		// not. The check is written for the refactor that moves, reorders or
		// re-sources that insert, and the ordering is pinned by
		// TestUserRepositoryCreateUserWithSymptomsChecksSeedOwnersInSource.
		if err := requireSymptomOwners(prepared); err != nil {
			return &SymptomSeedError{Err: err}
		}
		// codecov:ignore:end

		if err := tx.Create(&prepared).Error; err != nil {
			return &SymptomSeedError{Err: err}
		}
		return nil
	})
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

func (repo *UserRepository) UpdateDisplayName(ctx context.Context, userID uint, displayName string) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	if err := query.Update("display_name", displayName).Error; err != nil {
		return err
	}
	// The previous name stays in the -wal file until a checkpoint; a change or
	// clear is an erasure of it, so cut the log as the note and label erasures do.
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// ReplaceDisplayName is UpdateDisplayName on condition: the name is written only
// while the stored one is among from. False means it is not, and nothing was
// written. One statement decides and writes, so no other save fits in between.
func (repo *UserRepository) ReplaceDisplayName(ctx context.Context, userID uint, from []string, displayName string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("display_name IN ?", from).Update("display_name", displayName)
	if result.Error != nil {
		return false, result.Error
	}
	repo.truncateSQLiteJournalBestEffort(ctx)
	return result.RowsAffected == 1, nil
}

// UpdateUserTimezone persists the owner's IANA timezone name (e.g.
// "Europe/Belgrade"), scoped strictly to userID. The caller (the settings
// service) is responsible for passing only a value that has already cleared the
// request-timezone validator; this method never validates and only writes the
// single column. It touches no security-posture field, so it deliberately does
// not bump auth_session_version.
func (repo *UserRepository) UpdateUserTimezone(ctx context.Context, userID uint, timezone string) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return query.Update("timezone", timezone).Error
}

// ReplaceUserTimezone is UpdateUserTimezone on condition: the zone is written
// only while the stored one is from. False means it is not, and nothing was
// written. One statement decides and writes, so no other save fits in between.
// An account that never stored a zone may hold NULL, which reads as empty.
func (repo *UserRepository) ReplaceUserTimezone(ctx context.Context, userID uint, from string, timezone string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("COALESCE(timezone, '') = ?", from).Update("timezone", timezone)
	return result.RowsAffected == 1, result.Error
}

// UpdateInterfaceLanguage persists the owner's chosen UI language
// (users.interface_language, migration 034) scoped strictly to userID. The
// caller (SettingsService) passes a code already validated against the shipped
// locale catalogue — this method never validates and writes the single column
// only. It touches no security-posture field, so it deliberately does not bump
// auth_session_version.
//
// It returns whether a row was actually updated. A settings save is the one
// caller, and for it a zero-row outcome means the account is gone: reporting it
// as "saved" would show the owner a success flash for a preference nothing
// stored. The distinction has to come from here, because an UPDATE that matches
// nothing is not an error to the driver.
func (repo *UserRepository) UpdateInterfaceLanguage(ctx context.Context, userID uint, language string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Update("interface_language", language)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ReplaceInterfaceLanguage is UpdateInterfaceLanguage on condition: the language
// is written only while the stored one is among from.
func (repo *UserRepository) ReplaceInterfaceLanguage(ctx context.Context, userID uint, from []string, language string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("interface_language IN ?", from).Update("interface_language", language)
	return result.RowsAffected == 1, result.Error
}

// UpdateReminderLeadDays persists the owner's shared reminder lead window
// (users.reminder_lead_days, issue #123) scoped strictly to userID. The caller
// (SettingsService) is responsible for passing an already-clamped value
// (services.NormalizeReminderLeadDays); this method writes that column and the
// revocation epoch below, and no other setting. Like the webhook-settings save
// path it deliberately does NOT bump auth_session_version — a reminder
// preference is not a change to the account's security posture, so no active
// session should be revoked.
//
// It DOES advance webhook_config_version, for the same reason SaveWebhookSettings
// does. reminder_lead_days is SHARED: it is a dashboard-banner preference AND one
// of the columns ListAllForNotify projects, and decideDueReminders decides from
// it — narrowing the window from seven days to zero is the owner saying "not this
// early", and a pass holding the seven-day snapshot would otherwise still deliver
// against it. That is a smaller blast radius than a revoked endpoint and the same
// class, so this write joins the epoch rather than being excused from it: a rule
// applied at two of its three write sites is what leaves the third reachable.
//
// The cost of joining it is SaveWebhookSettings' cost, and this is the path that
// can set the lead window to zero, where that cost is worst: read it there before
// changing anything here. Regression:
// TestUpdateReminderLeadDaysAdvancesTheRevocationEpoch.
func (repo *UserRepository) UpdateReminderLeadDays(ctx context.Context, userID uint, leadDays int) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return query.Updates(map[string]any{
		"reminder_lead_days":     leadDays,
		"webhook_config_version": gorm.Expr("webhook_config_version + 1"),
	}).Error
}

// SaveWebhookSettings persists an owner's webhook notification settings
// (issue #124), scoped strictly to userID. The webhook_url value MUST already
// be ciphertext — the caller (WebhookSettingsService) encrypts the plaintext
// endpoint before this method runs, so persistence never writes a plaintext
// URL. It touches only the notification-settings columns, deliberately NOT
// bumping auth_session_version: a notification-preference change is not a change
// to the account's security posture, so no active session should be revoked.
// It does not clear the *_last_sent_cycle_start watermarks — those are owned by
// the future notify pass, not by a settings edit.
//
// It DOES advance webhook_config_version, the revocation epoch, in the same
// statement. This is the one thing a settings save owes the notify pass, and it
// is owed precisely BECAUSE the watermarks are left alone: a save is also how an
// owner disables delivery, replaces the endpoint or removes it, and a pass that
// snapshotted the previous configuration would otherwise still satisfy the
// watermark compare-and-set and POST to the endpoint the owner was just told was
// gone. Riding the same UPDATE is what makes "the save landed" and "no older
// snapshot can still send" one event rather than two. Advancing (not stamping a
// value the caller chose) keeps it monotonic per row, so no epoch is ever handed
// back to a snapshot that already held it. Regression:
// TestSaveWebhookSettingsAdvancesTheRevocationEpoch,
// TestClaimWebhookWatermarkIsLostAfterTheOwnerDisabledDelivery.
//
// The advance is UNCONDITIONAL, including for a save that changes nothing — the
// settings form re-submitted untouched. The alternative is worse: comparing
// against the stored row to decide whether this save "counts" would put a
// revocation behind a value judgement made from a row read a moment earlier, and
// an egress gate errs toward refusing. (SettingsService.SaveReminderLeadDays
// skips its own no-op UPDATE before reaching persistence, so that saving is
// already taken where it can be taken safely.)
//
// The cost, stated at its worst rather than its typical: an in-flight pass loses
// its claim, and the reminder waits for a pass whose due-set still covers the
// anchor. At the default lead window that is the next day. At a lead window of
// ZERO — reachable, MinReminderLeadDays is 0 — the due test is
// "daysUntil >= 0 && daysUntil <= leadDays" (reminderWithinWindow), so the
// anchor is due on exactly one calendar day and there is no later pass to
// retry it: a save landing inside that one pass drops that cycle's reminder.
// Losing a reminder the owner was mid-way through reconfiguring is the
// fail-closed direction, but it is a dropped reminder and not a delay.
//
// It also decides the fate of webhook_last_delivered_at, in this same statement
// and never in a follow-up: a mark saying "a delivery to your endpoint was
// accepted" must not survive the endpoint it was about by even one read. The
// judgement is the caller's (settings.ClearLastDeliveredAt) because it needs the
// plaintext — persistence sees ciphertext, and a re-encryption of the same URL
// differs from it byte for byte. A save that leaves the destination alone leaves
// the mark alone, which is what a toggle-only save is. Regression:
// TestEveryWebhookURLWriterDecidesTheDeliveryMark.
func (repo *UserRepository) SaveWebhookSettings(ctx context.Context, userID uint, settings models.WebhookSettingsColumns) error {
	updates := map[string]any{
		"webhook_enabled":          settings.Enabled,
		"webhook_notify_period":    settings.NotifyPeriod,
		"webhook_notify_ovulation": settings.NotifyOvulation,
		"reminder_lead_days":       settings.ReminderLeadDays,
		"webhook_config_version":   gorm.Expr("webhook_config_version + 1"),
	}
	// A save that keeps the endpoint writes no endpoint. This is the one shape in
	// which this statement is not a webhook_url writer, so it is also the one
	// shape in which the delivery-mark judgement below has nothing to decide:
	// the mark still describes the column the row still holds.
	//
	// It also cannot arm. An endpoint kept because this instance could not read
	// it is one delivery must not run against, and forcing the flag here makes
	// that structural rather than a rule some caller has to remember: the service
	// refuses the combination too, and this is what holds if a second caller ever
	// arrives without it. The epoch still advances either way -- the per-kind
	// opt-ins and the enable flag ARE delivery configuration, so a pass holding
	// the previous snapshot has to lose its claim whether or not the endpoint
	// column moved.
	if settings.KeepEncryptedURL {
		updates["webhook_enabled"] = false
	} else {
		updates["webhook_url"] = settings.EncryptedURL
		if settings.ClearLastDeliveredAt {
			updates["webhook_last_delivered_at"] = nil
		}
	}
	// The failure record goes with the delivery mark, and also when delivery is
	// switched off: a failure shown under a disabled row reads as a current
	// problem the owner has already acted on.
	if _, cleared := updates["webhook_last_delivered_at"]; cleared || updates["webhook_enabled"] == false {
		updates["webhook_last_failed_at"] = nil
		updates["webhook_last_failure_reason"] = nil
	}
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFence(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		// Pinned to the epoch the caller read: every delivery-configuration
		// writer advances it, so a match proves no removal or other save landed
		// between the caller's read and this write. Regression:
		// TestSaveWebhookSettingsRefusesARowAnotherWriterMovedOn.
		result := query.Where("webhook_config_version = ?", settings.ExpectedConfigVersion).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return models.ErrWebhookConfigVersionChanged
		}
		if settings.WithdrawReminderLabels {
			return withdrawReminderLabelsTx(tx, userID)
		}
		return nil
	})
}

// withdrawReminderLabelsTx takes the label opt-in off every reminder rule of
// userID, inside the transaction that moved or removed their webhook.
func withdrawReminderLabelsTx(tx *gorm.DB, userID uint) error {
	return tx.Model(&models.CycleDayReminder{}).
		Where("user_id = ? AND send_label = ?", userID, true).
		Update("send_label", false).Error
}

// RemoveWebhookDestination withdraws this owner's delivery endpoint and nothing
// else, scoped strictly to userID. It exists because SaveWebhookSettings cannot
// express "remove the destination" without also writing reminder_lead_days,
// webhook_notify_period and webhook_notify_ovulation: a thin handler calling it
// with a zero-valued update would silently narrow the shared lead window to
// zero, which makes a cycle anchor due on exactly one calendar day with no later
// pass to retry it.
//
// It writes webhook_url and therefore decides the fate of webhook_last_delivered_at
// in the same statement: the mark says a delivery to THAT endpoint was accepted,
// so it cannot outlive it by a single read. It never decrypts the ciphertext it
// clears -- an endpoint the instance can no longer open is still an endpoint the
// owner may withdraw, and requiring a successful decrypt here would make the
// unreadable state unrevokable.
//
// It DOES advance webhook_config_version, the revocation epoch, for the reason
// migration 038 states: this is a write to the DELIVERY CONFIGURATION -- whether
// and where delivery happens -- so a pass already holding the previous snapshot
// loses its claim rather than posting to an endpoint the owner just withdrew.
// The per-kind opt-ins and the lead window are deliberately left where the owner
// set them: withdrawing an address is not a request to forget which reminders
// they wanted. Regression: TestRemoveWebhookDestinationLeavesTheKindsAndLeadWindowAlone,
// TestRemoveWebhookDestinationAdvancesTheRevocationEpoch.
//
// expectedVersion pins the removal to the epoch the caller read, as a save is
// pinned: when another write moved the row on, it is refused with
// ErrWebhookConfigVersionChanged and nothing is removed.
func (repo *UserRepository) RemoveWebhookDestination(ctx context.Context, userID uint, expectedVersion ...int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFence(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		pinned := query
		if len(expectedVersion) > 0 {
			pinned = query.Where("webhook_config_version = ?", expectedVersion[0])
		}
		result := pinned.Updates(map[string]any{
			"webhook_enabled":             false,
			"webhook_url":                 "",
			"webhook_last_delivered_at":   nil,
			"webhook_last_failed_at":      nil,
			"webhook_last_failure_reason": nil,
			"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
		})
		if result.Error != nil {
			return result.Error
		}
		if len(expectedVersion) > 0 && result.RowsAffected != 1 {
			return models.ErrWebhookConfigVersionChanged
		}
		return withdrawReminderLabelsTx(tx, userID)
	})
}

// MarkWebhookDelivered records that a delivery to this owner's endpoint was
// ACCEPTED — a 2xx already returned — scoped strictly to userID. It is the only
// writer of webhook_last_delivered_at that sets a value, and the notify pass
// calls it in exactly one place: after Deliver returns nil, never at the claim.
//
// It is a second write, and the claim is emphatically not a substitute for it.
// The claim happens BEFORE the POST, stores a cycle anchor rather than a clock
// reading, and stands for a send that was never accepted until the failure path
// releases it. Reading a watermark as a delivery time is the exact misreading
// this column was added to make impossible.
//
// configVersion is the revocation epoch the delivering pass's snapshot carried —
// the same value it handed ClaimWebhookWatermark — and pinning it here means a
// configuration revoked while the request was on the wire is not credited with a
// delivery. The pass cannot recall that request, but it can decline to record it
// against a configuration the owner has withdrawn.
//
// It does NOT advance that epoch, and that is deliberate rather than an
// oversight of migration 038's "a later writer owes the same advance": the
// obligation is on writers of the DELIVERY CONFIGURATION — whether, where and
// how early delivery happens — and this write changes none of those. Advancing
// here would also break the pass making the call, because the epoch is pinned
// once per owner outside the reminder loop: a bump after a period delivery would
// lose the ovulation claim of that same pass. Regression:
// TestMarkWebhookDeliveredLeavesTheRevocationEpochAlone.
//
// The stamp is monotonic — the predicate refuses a value not later than the one
// stored — so a late-returning delivery cannot walk the mark backwards over a
// newer one. A refused write affects zero rows and is not an error: the mark is
// already at least as current as this call would make it, or the configuration
// moved on. It writes the mark and clears the last failure (migration 053):
// not the epoch it pins, not a watermark, not auth_session_version.
func (repo *UserRepository) MarkWebhookDelivered(ctx context.Context, userID uint, deliveredAt time.Time, configVersion int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	stamp := deliveredAt.UTC()
	// The failure clear has its own predicate: a pass stamps every write with
	// one clock, so a second acceptance at the same stamp is refused by the
	// delivery mark's guard below yet still supersedes a failure between them.
	if err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND webhook_config_version = ?", userID, configVersion).
		Where("webhook_last_failed_at <= ?", stamp).
		Updates(map[string]any{
			"webhook_last_failed_at":      nil,
			"webhook_last_failure_reason": nil,
		}).Error; err != nil {
		return err
	}
	return repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND webhook_config_version = ?", userID, configVersion).
		Where("webhook_last_delivered_at IS NULL OR webhook_last_delivered_at < ?", stamp).
		Updates(map[string]any{
			"webhook_last_delivered_at": stamp,
		}).Error
}

// MarkWebhookFailed records the last FAILED delivery to this owner's endpoint:
// the pass clock and a coarse reason code the caller has already merged for the
// instance's address policy. Like MarkWebhookDelivered it is pinned to the
// revocation epoch the failing pass carried, so a failure against an endpoint
// the owner has since replaced or withdrawn is not recorded against the new one,
// and it advances nothing: not the epoch, not a watermark, not the restore
// fence. The stamp never moves backwards. MarkWebhookDelivered clears both
// columns. Regression: TestMarkWebhookFailedRecordsUnderTheClaimedEpochOnly.
func (repo *UserRepository) MarkWebhookFailed(ctx context.Context, userID uint, failedAt time.Time, reason string, configVersion int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	stamp := failedAt.UTC()
	return repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND webhook_config_version = ?", userID, configVersion).
		Where("webhook_last_failed_at IS NULL OR webhook_last_failed_at <= ?", stamp).
		Updates(map[string]any{
			"webhook_last_failed_at":      stamp,
			"webhook_last_failure_reason": reason,
		}).Error
}

// ListAllForNotify returns the per-owner projection a future request-free batch
// pass needs to decide and send webhook reminders (issue #124). It selects a
// deliberately narrow column whitelist — cycle-prediction inputs, the webhook
// settings, the per-kind watermarks, the encrypted URL, the timezone, and the
// chosen interface language — and nothing else, so the batch query never
// over-reads sensitive per-account data. The last two are what a request-free
// pass has instead of a browser: they decide which calendar day the owner is on
// and which language the payload is written in.
// This is a dedicated method, NOT an overload of LoadSettingsByID (which stays
// the single settings whitelist). webhook_url is returned as CIPHERTEXT;
// decrypt via WebhookSettingsService.DecryptWebhookURL.
//
// webhook_config_version rides the projection because the snapshot is the whole
// problem: everything below is read once, at the start of the pass, and acted on
// minutes later. The epoch is what lets ClaimWebhookWatermark tell an act-on-it
// pass whose configuration is still current from one whose owner has since
// revoked delivery, so it is not an extra column so much as the timestamp of the
// rest of them.
func (repo *UserRepository) ListAllForNotify(ctx context.Context) ([]models.WebhookNotifyRecord, error) {
	records := make([]models.WebhookNotifyRecord, 0)
	if err := repo.database.WithContext(ctx).
		Model(&models.User{}).
		Select(
			"id",
			"cycle_length",
			"period_length",
			"luteal_phase",
			"irregular_cycle",
			"unpredictable_cycle",
			"last_period_start",
			"track_bbt",
			"timezone",
			"interface_language",
			"webhook_enabled",
			"webhook_url",
			"webhook_notify_period",
			"webhook_notify_ovulation",
			"reminder_lead_days",
			"webhook_config_version",
			"webhook_period_last_sent_cycle_start",
			"webhook_ovulation_last_sent_cycle_start",
			"webhook_cycle_day_hold_sent_start",
		).
		Order("id ASC").
		Find(&records).Error; err != nil {
		return nil, err
	}
	return records, nil
}

// ListOwnerLutealPhaseRows returns the per-owner projection the one-shot boot
// recompute of the derived luteal-phase cache walks
// (services.LutealPhaseRecomputer): the id it may update, the stored timezone it
// resolves the owner's calendar day at without a browser request, and the stored
// estimate it compares the recomputed value against. Three columns and nothing
// else — the pass reads day logs through DailyLogRepository, so it never needs a
// sensitive users column.
//
// Scoped to owner rows: luteal_phase is meaningless for any other role, and the
// column CHECK still admits 'partner' even though both account-creating methods
// refuse it. Narrowing the population to one value is safe here for a reason
// worth stating, since a filter that silently drops a row leaves that account on
// its stale estimate forever: the column is NOT NULL and its CHECK admits only
// 'owner' and 'partner', so 'owner' is the whole of the population this pass is
// meant to walk. There is no NULL row, no empty-string row and no third spelling
// for the predicate to exclude by accident.
//
// Ordered by id for a stable listing the projection test can assert against.
// The pass itself does not depend on the order: it derives and writes each row
// independently, with no batching and no resume point, so a retry re-derives
// every row whatever sequence it sees.
func (repo *UserRepository) ListOwnerLutealPhaseRows(ctx context.Context) ([]models.LutealPhaseRecomputeRow, error) {
	rows := make([]models.LutealPhaseRecomputeRow, 0)
	if err := repo.database.WithContext(ctx).
		Model(&models.User{}).
		Select("id", "timezone", "luteal_phase", "last_period_start").
		Where("role = ?", models.RoleOwner).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// webhookKindColumns names the two per-kind columns a claim needs: the
// watermark it compares and sets, and the per-kind opt-in it pins so a kind the
// owner has switched off cannot be claimed.
type webhookKindColumns struct {
	watermark string
	optIn     string
}

// webhookWatermarkColumns maps a reminder kind to its columns. Only these two
// kinds have a watermark; any other value is rejected so a typo can never write
// an unexpected column. Both columns of a kind live in ONE entry rather than in
// two maps keyed alike: a kind present in one map and missing from the other
// would silently drop half of the predicate below, which is the failure this
// pairing cannot have.
var webhookWatermarkColumns = map[string]webhookKindColumns{
	models.WebhookReminderTypePeriod: {
		watermark: "webhook_period_last_sent_cycle_start",
		optIn:     "webhook_notify_period",
	},
	models.WebhookReminderTypeOvulation: {
		watermark: "webhook_ovulation_last_sent_cycle_start",
		optIn:     "webhook_notify_ovulation",
	},
	// The held notice has no opt-in of its own: it exists because cycle-day rules
	// do, and the master switch is the flag that must still be on.
	models.WebhookReminderTypeCycleDayHeld: {
		watermark: "webhook_cycle_day_hold_sent_start",
		optIn:     "webhook_enabled",
	},
}

// canonicalWatermarkAnchor reduces a cycle anchor to UTC midnight, the single
// stored form of every watermark value. It is done HERE rather than by the
// model's BeforeSave hook because these writes go through Update/Updates, which
// bypass the hook — a raw location-bearing time would otherwise be stored
// verbatim and compare unequal to a UTC-midnight anchor on the next pass,
// breaking idempotency and, with it, the claim predicate below.
func canonicalWatermarkAnchor(cycleAnchor time.Time) time.Time {
	year, month, day := cycleAnchor.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// ClaimWebhookWatermark takes an exclusive claim on one (owner, reminder kind,
// cycle anchor) send BEFORE it is delivered, scoped strictly to userID, and
// reports whether this caller won it. reminderType selects the column
// (period/ovulation); cycleAnchor is the cycle-start the reminder covers.
//
// The claim IS the watermark write — there is no second, separate advance after
// delivery. Writing it first is what makes the notify pass safe against overlap:
// the scheduler goroutine and an operator `ovumcy notify` process both compute
// their due-set from a record snapshot, so both can see the same uncovered
// anchor. An unconditional write let both deliver; a conditional one cannot.
//
// The UPDATE is a compare-and-set on the value the caller EXPECTS TO REPLACE —
// previous, the watermark this pass's own record snapshot carried — not on the
// value it is about to write:
//
//   - id = ? scopes the write to one owner, never another row.
//   - "column IS NULL" (previous nil) or "column = previous" is "the column has
//     not moved since I read it". Anything else means another writer got there
//     first, so this pass's due-set was computed against a watermark that no
//     longer exists and its conclusion cannot be trusted.
//
// Keying on the ANCHOR instead ("column <> anchor") is the tempting shorter form
// and it is wrong in one direction that matters: a pass holding a stale snapshot
// would win the claim over a NEWER watermark and move the column BACKWARDS. Its
// own delivery would announce a superseded cycle, and — because the column then
// no longer covers the newer anchor — the newer reminder would ship a second time
// on the next pass. The stale pass must lose. Regression:
// TestClaimWebhookWatermarkIsLostWhenTheColumnMovedSinceTheSnapshot.
//
// The next cycle stays claimable, which is the whole point of comparing against
// previous rather than against a fixed value: a pass that read watermark W and
// decided anchor X is due passes previous=W and wins, moving W to X.
//
// A nil or zero previous expects SQL NULL. A stored zero timestamp is a value
// nothing in this code path writes; were one to exist, every claim against it
// would be lost and the reminder suppressed — the fail-closed direction for an
// egress path, and never a duplicate send.
//
// Exactly one concurrent caller can see one row affected, because the conditional
// UPDATE is evaluated under the row lock: whichever statement runs second reads
// the column the first one already set. Zero rows is a normal outcome, not an
// error — the caller skips the send instead of duplicating it. Same shape as the
// TOTP replay guard's "totp_last_used_step < ?" below.
//
// The watermark alone is NOT the whole predicate, because it cannot see a
// revocation. configVersion is the webhook_config_version the same snapshot
// carried, and it is pinned too: every write to an owner's webhook configuration
// — a settings save, a disable, an endpoint replacement or removal, a change to
// the shared reminder lead window, a clear-data wipe, a restore revocation, a
// forced reset that clears second factors — advances that column in the
// statement that performs it, so a claim presenting the previous epoch matches
// no row. That list is the complete set of writers, not an illustration:
// SaveWebhookSettings, RemoveWebhookDestination, UpdateReminderLeadDays,
// RevokeRestoredAccess, ForceResetPasswordAndRevokeSessions and
// ClearAllDataAndResetSettings (recompute: grep this file for
// "webhook_config_version + 1"), and a later writer owes the same advance
// whenever it CHANGES that configuration — never merely because it touched the
// users row. MarkWebhookDelivered is the counter-example and must
// stay one: it records a delivery that already happened, and advancing there
// would lose this same pass's next claim. It covers WHETHER, WHERE and HOW
// EARLY delivery happens and deliberately not what the reminder would say — a
// cycle-data edit or a timezone capture moves the prediction, which is the
// watermark compare-and-set's own subject, not this column's.
//
// Without the epoch the two revocation
// shapes both survive the watermark check: a settings save deliberately leaves
// the watermarks untouched, so the stale snapshot's compare-and-set still holds,
// and a clear-data wipe NULLs them, which re-opens the first-ever-claim branch
// outright. Either way the pass would POST health data to an endpoint the owner
// had already been told was revoked. The epoch is what makes the constitution's
// "containment survives state transitions" true across this one.
//
// webhook_enabled and the kind's own opt-in are pinned as well, and the honest
// reason is narrower than it first reads: today no reachable path needs them.
// The notify pass returns before the claim for an owner whose snapshot says
// delivery is off, and every write that turns delivery off also advances the
// epoch, so both shapes are already refused a step earlier. They are here as
// this layer's own floor, against the two things that would bypass that step —
// a future caller of this method that does not make the pass's early return,
// and a path that writes those columns without advancing the epoch. An egress
// claim already reading the row is cheap to make state its whole condition and
// expensive to retrofit once something depends on it not doing so. Regression:
// TestClaimWebhookWatermarkIsRefusedWhileDeliveryIsDisabled,
// TestClaimWebhookWatermarkIsRefusedForAKindTheOwnerOptedOutOf.
//
// What this does NOT cover, stated plainly because it cannot be fixed here: a
// send whose claim was already won. The claim is the boundary: a revocation
// committed after it does not stop that one send, because the caller re-reads
// neither webhook_enabled, the epoch nor the row between this claim and the
// POST. The guarantee is that no NEW claim, and so no new request, is won under
// a configuration the owner has revoked. Stated for operators in
// docs/notifications.md.
//
// It touches only the one watermark column: NOT auth_session_version (taking a
// send claim is not a security-posture change), NOT the epoch it reads, and NOT
// any other setting.
func (repo *UserRepository) ClaimWebhookWatermark(ctx context.Context, userID uint, reminderType string, cycleAnchor time.Time, previous *time.Time, configVersion int) (bool, error) {
	columns, ok := webhookWatermarkColumns[reminderType]
	if !ok {
		return false, fmt.Errorf("unknown webhook reminder type %q", reminderType)
	}
	anchorUTC := canonicalWatermarkAnchor(cycleAnchor)

	// The opt-in and enabled flags are bound as parameters rather than written as
	// TRUE/1 literals: the two dialects spell a boolean differently, and the
	// driver already knows which.
	claim := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND webhook_config_version = ? AND webhook_enabled = ? AND "+columns.optIn+" = ?",
			userID, configVersion, true, true)

	// Two spellings rather than one expression with a NULL-valued parameter: SQL
	// equality against NULL is never true in any dialect, so "column = ?" with a
	// NULL bind would silently match no row and lose every first-ever claim.
	if previous == nil || previous.IsZero() {
		claim = claim.Where(columns.watermark + " IS NULL")
	} else {
		claim = claim.Where(columns.watermark+" = ?", *previous)
	}

	result := claim.Update(columns.watermark, anchorUTC)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// ClaimReleaseBudget bounds the write that gives a send claim back. It outlasts
// SQLite's five-second busy wait, so a busy database still answers for itself.
const ClaimReleaseBudget = 6 * time.Second

// claimReleaseContext outlives a cancelled ctx, for ClaimReleaseBudget at most.
func claimReleaseContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), ClaimReleaseBudget)
}

// ReleaseWebhookWatermark gives a claim back after the delivery it covered
// failed, restoring the watermark to the value the claiming pass found, scoped
// strictly to userID. It is what keeps a retryable failure retryable: without it
// a claim taken before a failed POST would read exactly like a successful send
// and permanently suppress the reminder.
//
// The restore is itself a compare-and-set — "column = anchor" — so it can only
// undo THIS pass's own claim. If the column has moved on (a later pass re-claimed
// the anchor, or the owner's row was written by another path), zero rows are
// affected and the newer value stands; rolling back blindly would resurrect a
// reminder somebody else has already sent.
//
// previous must be the SAME value the caller handed ClaimWebhookWatermark, and
// that is exactly what the claim replaced: the claim only succeeds when the
// column still holds previous, so "restore previous" cannot overwrite a value
// this pass never saw. It is written verbatim, not canonicalized — "unchanged"
// means the exact value that was there. A nil previous restores SQL NULL (never
// sent yet). A zero-row outcome is normal and not an error.
//
// It deliberately does NOT pin webhook_config_version the way the claim does,
// and the asymmetry is the point: the claim gates EGRESS, the release only puts
// a column back. A revocation that lands between claim and release must not
// leave the watermark standing on a send that never happened — that would
// suppress the reminder for good on a configuration the owner may re-arm. Where
// the revocation was a clear-data wipe the watermark is already NULL, so the
// "column = anchor" predicate matches nothing and the wipe stands untouched.
//
// It runs under a cancelled ctx too: a stopping server cancels the pass, which
// is what failed the delivery, and the claim must not outlast it. The pass holds
// its lock meanwhile, so the write has ClaimReleaseBudget instead.
func (repo *UserRepository) ReleaseWebhookWatermark(ctx context.Context, userID uint, reminderType string, cycleAnchor time.Time, previous *time.Time) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	columns, ok := webhookWatermarkColumns[reminderType]
	if !ok {
		return fmt.Errorf("unknown webhook reminder type %q", reminderType)
	}
	anchorUTC := canonicalWatermarkAnchor(cycleAnchor)
	var restored any
	if previous != nil && !previous.IsZero() {
		restored = *previous
	}
	releaseCtx, cancel := claimReleaseContext(ctx)
	defer cancel()
	return repo.database.WithContext(releaseCtx).Model(&models.User{}).
		Where("id = ? AND "+columns.watermark+" = ?", userID, anchorUTC).
		Updates(map[string]any{columns.watermark: restored}).Error
}

// SaveCalendarFeedToken sets (creates or rotates) the calendar-feed token
// columns for one owner, scoped strictly to userID. VerifierHash MUST already be
// a bcrypt hash and VerifierMAC an already-computed keyed authenticator — the
// caller derives both from the secret verifier via
// services.GenerateCalendarFeedToken before this method runs, so persistence
// never writes the verifier plaintext. Selector is the non-secret,
// UNIQUE-indexed lookup id.
//
// Both verifier columns are written on every mint: the MAC is what the feed
// endpoint compares, and the bcrypt hash stays current so a rollback to a binary
// that predates migration 032 keeps verifying freshly minted tokens.
//
// Rotation reuses this method: writing a fresh triple overwrites the previous
// one, so the old token stops verifying (its verifier matches neither the new MAC
// nor the new hash, and its selector no longer resolves). It touches only the
// feed-token columns and deliberately does NOT bump auth_session_version: a feed
// token is a per-surface capability, not an account credential, so rotating it
// must not revoke the owner's login sessions.
//
// It also NULLs calendar_feed_revealed_at in the SAME Updates(): a mint arms a
// fresh one-time reveal of the new subscribe URL, so the consumption mark of the
// previous one must not outlive the token it was about. Riding the same write
// means a mint can never leave a token armed with a stale mark that would refuse
// its own reveal.
//
// calendar_feed_key_epoch (migration 039) rides it for the same reason and is
// the only place that value is ever stamped: it names the verification regime
// this token was minted under, so arming a token and recording what armed it are
// one event. Revoke and both bulk disarms deliberately leave it standing — they
// clear the token, and a stamp without a token asserts nothing. That keeps this
// the sole writer, so the restore-fence completeness guard needs no exemption
// for it.
func (repo *UserRepository) SaveCalendarFeedToken(ctx context.Context, userID uint, columns models.CalendarFeedTokenColumns) error {
	// The zero-id refusal comes before the fence, not after it: an id that names
	// no owner retires no token, and a fence advanced for it records a
	// revocation that never happened — a restore from any backup taken before it
	// then disarms every armed feed.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// Fence file ahead of the row write, marker in its transaction: see
	// advanceCalendarFeedFence. A rotation retires the previous token, so this
	// write is a revocation as much as ClearCalendarFeedToken is.
	return repo.advanceCalendarFeedFence(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		// The comparison is part of the update itself, so no other mint or
		// revoke lands between the two. A removed link reads as empty.
		pinned := query
		if columns.ReplacesSelector != nil {
			pinned = query.Where("COALESCE(calendar_feed_selector, '') = ?", *columns.ReplacesSelector)
		}
		result := pinned.Updates(map[string]any{
			"calendar_feed_selector":      columns.Selector,
			"calendar_feed_verifier_hash": columns.VerifierHash,
			"calendar_feed_verifier_mac":  columns.VerifierMAC,
			"calendar_feed_revealed_at":   nil,
			"calendar_feed_key_epoch":     columns.KeyEpoch,
			// A mint/rotate starts a fresh mark for the fresh link: the
			// previous token's poll history says nothing about whether anyone
			// has polled THIS one yet, and NULL is the "never successfully
			// polled" state every rearmed feed starts in.
			"calendar_feed_last_polled_on": nil,
			// The title choice belongs to this link (WEB-379). Every disarm
			// clears it too: a pre-v2 binary mints without writing it, so a flag
			// left on a revoked row would carry over to that link after a
			// re-upgrade (WEB-389).
			"calendar_feed_detailed_titles": columns.DetailedTitles,
			// The span opt-ins belong to this link the same way (WEB-381).
			"calendar_feed_period_span":    columns.PeriodSpan,
			"calendar_feed_fertile_window": columns.FertileWindow,
		})
		if result.Error == nil && result.RowsAffected == 0 && columns.ReplacesSelector != nil {
			return models.ErrCalendarFeedChanged
		}
		return result.Error
	})
}

// ClaimCalendarFeedReveal atomically claims the one-time reveal of the owner's
// calendar-feed subscribe URL, scoped strictly to userID. It returns true iff
// this call is the one that consumed it — the persisted
// calendar_feed_revealed_at was NULL at the moment of the UPDATE.
//
// The compare-and-set is the whole mechanism: clearing the sealed cookie in the
// reveal response asks the browser to forget the value, while a client that kept
// it can present it again. A replay and a concurrent second reveal both find the
// column already set, affect zero rows, and get false. Shaped after ClaimTOTPStep,
// which claims a TOTP step the same way and for the same reason.
//
// The claim also names the selector the reveal was minted for and matches only
// while the row still carries it: a reveal cookie from before a rotation then
// claims nothing, and the new link's mark stays unclaimed for its own cookie.
// An empty selector claims nothing — a missing operand must not disable the
// comparison.
func (repo *UserRepository) ClaimCalendarFeedReveal(ctx context.Context, userID uint, selector string, revealedAt time.Time) (bool, error) {
	if selector == "" {
		return false, nil
	}
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND calendar_feed_selector = ? AND calendar_feed_revealed_at IS NULL", userID, selector).
		Update("calendar_feed_revealed_at", revealedAt.UTC())
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ClaimRecoveryCodeReveal atomically claims the one-time reveal of the owner's
// recovery code, scoped strictly to userID, and returns true iff this call is
// the one that consumed it. It is the recovery-code half of
// ClaimCalendarFeedReveal above and carries the same reasoning: both reveal
// surfaces enforced "shown once" by retracting a cookie, which a retained sealed
// value survives.
func (repo *UserRepository) ClaimRecoveryCodeReveal(ctx context.Context, userID uint, revealedAt time.Time) (bool, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND recovery_code_revealed_at IS NULL", userID).
		Update("recovery_code_revealed_at", revealedAt.UTC())
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// BackfillCalendarFeedVerifierMAC writes the keyed verifier authenticator into a
// row minted before migration 032, which carries a bcrypt hash but no MAC. The
// MAC cannot be derived from the hash (that is the point of a hash), so the only
// moment it can be computed is a request that presents the correct verifier
// plaintext — the feed's own verification path calls this after a successful
// bcrypt fallback, and the row then joins the microsecond fast path.
//
// The UPDATE is a compare-and-set, not a blind write, and every predicate earns
// its place:
//
//   - id = ? scopes the write to the resolved owner (never another row).
//   - calendar_feed_selector = ? pins it to the token that was just verified. If
//     the owner rotated or revoked the feed between the read and this write, the
//     selector no longer matches, zero rows are affected, and the stale MAC is
//     NOT written — without this, a backfill racing a rotation could pair the old
//     token's MAC with the new token's hash and break the fresh subscribe URL
//     until the next rotation.
//   - the NULL-or-empty guard keeps it idempotent and one-way: a row that already
//     carries a MAC is never overwritten, so this path can never replace a live
//     authenticator (in particular it can never "repair" a MAC that mismatches
//     because SECRET_KEY was rotated — that case is a deliberate hard refusal).
//
// A zero-row outcome is a normal, expected result, so it is not an error: the
// caller treats a failed backfill as a missed optimization and still serves the
// feed.
func (repo *UserRepository) BackfillCalendarFeedVerifierMAC(ctx context.Context, userID uint, selector string, verifierMAC string) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND calendar_feed_selector = ? AND (calendar_feed_verifier_mac IS NULL OR calendar_feed_verifier_mac = '')", userID, selector).
		Update("calendar_feed_verifier_mac", verifierMAC).Error
}

// MarkCalendarFeedPolled records, at most once per owner calendar day, that a
// successful token-verified poll served the .ics feed for `day` (WEB-46,
// migration 040; cited by SECURITY.md's Calendar Feed Subscription rows). It
// is called synchronously by CalendarFeedService.ResolveFeed
// right after it builds a successful feed body, never on a failure path, and
// its caller drops the error -- a missed write costs one calendar day of
// staleness on the "last checked" indicator, never a failed poll.
//
// The UPDATE is a compare-and-set shaped exactly like MarkWebhookDelivered's:
//
//   - id = ? scopes the write to the resolved owner (never another row).
//   - calendar_feed_selector = ? pins it to the token that was just verified.
//     If the owner rotated or revoked the feed between the read and this
//     write, the selector no longer matches, zero rows are affected, and no
//     stale mark is written for a token that no longer resolves.
//   - the NULL-or-earlier guard is monotonic: a row already holding today (or
//     a later date, defensively) is never moved backwards. The caller already
//     skips the call in the common case where the loaded row holds today, so
//     this predicate is the belt to that suspenders -- it is what keeps the
//     write safe even if a caller someday stops checking first.
//
// A zero-row outcome is a normal, expected result (lost race with a rotation,
// or the mark already stood at today), so it is not an error.
func (repo *UserRepository) MarkCalendarFeedPolled(ctx context.Context, userID uint, selector string, day time.Time) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	stamp := day.UTC()
	return repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND calendar_feed_selector = ?", userID, selector).
		Where("calendar_feed_last_polled_on IS NULL OR calendar_feed_last_polled_on < ?", stamp).
		Update("calendar_feed_last_polled_on", stamp).Error
}

// ClearCalendarFeedToken revokes an owner's calendar feed by NULLing every feed
// token column, scoped strictly to userID. After this the feed URL 404s (its
// selector resolves no row). Like SaveCalendarFeedToken it does not bump
// auth_session_version — revoking a per-surface capability is not a change to the
// account's login security posture. Uses a typed nil so the columns become SQL
// NULL (feed off), matching the "both NULL = off" default.
func (repo *UserRepository) ClearCalendarFeedToken(ctx context.Context, userID uint) error {
	// The zero-id refusal comes before the fence, not after it: an id that names
	// no owner revokes nothing, and a fence advanced for it records a revocation
	// that never happened — a restore from any backup taken before it then
	// disarms every armed feed.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// Fence file ahead of the row write, marker in its transaction: see
	// advanceCalendarFeedFence. This write IS the revocation, so the fence has
	// to be ahead of it — a crash in between then leaves the owner's intent
	// enforced at the next boot instead of lost.
	return repo.advanceCalendarFeedFence(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		return query.Updates(map[string]any{
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		}).Error
	})
}

// DisarmCalendarFeedTokensWithoutMAC clears the feed-token columns of every row
// that is armed (non-empty selector) but carries NO verifier MAC — the rows
// minted before migration 032, whose bcrypt hash verifies independently of
// SECRET_KEY. The boot-time rotation sentinel calls it only on the boot where
// no calendar-feed key epoch is stored yet (a first start, or an upgrade past
// the sentinel): nothing records which key minted those rows, so the legacy
// ones, which a MAC backfill under today's key would re-arm, are cleared. A
// detected rotation uses DisarmAllCalendarFeedTokens instead.
//
// Rows that do carry a MAC are left in place here: on the absent-epoch boot the
// running key is the only key there is evidence of, and they verify under it.
//
// Like every feed-token write it does not bump auth_session_version: a feed
// capability is not a login credential. The row count feeds the startup log.
func (repo *UserRepository) DisarmCalendarFeedTokensWithoutMAC(ctx context.Context) (int64, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("calendar_feed_selector IS NOT NULL AND calendar_feed_selector != '' AND (calendar_feed_verifier_mac IS NULL OR calendar_feed_verifier_mac = '')").
		Updates(map[string]any{
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		})
	return result.RowsAffected, result.Error
}

// HasArmedCalendarFeed reports whether any account holds a feed link. It spans
// accounts on purpose: the boot asks it about the server, never about an owner.
func (repo *UserRepository) HasArmedCalendarFeed(ctx context.Context) (bool, error) {
	var armed int64
	err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("calendar_feed_selector IS NOT NULL AND calendar_feed_selector != ''").
		Count(&armed).Error
	return armed > 0, err
}

// DisarmAllCalendarFeedTokens clears the feed-token columns of EVERY armed row,
// whatever its verifier generation. The boot-time restore fence calls it when
// the database turns out not to be the one this instance last ran with — a
// backup restore, or a fence that was recreated — and so does the key-rotation
// sentinel when the stored key epoch differs from the running key's.
//
// The wider predicate is what both triggers demand, and is the one difference
// from DisarmCalendarFeedTokensWithoutMAC above. A restore changes no key:
// selector, bcrypt hash and MAC all come back valid together, and every armed
// row, legacy or current, would serve its old subscribe URL again. A rotation
// only makes a MAC row refuse while the new key runs; returning to the old key
// (K1 to K2 to K1) would make it verify again, so the row itself is cleared.
// Narrowing here would leave exactly the rows the findings are about.
//
// calendar_feed_revealed_at is deliberately left standing, as in every other
// disarm: whether the owner has already been shown a URL is a separate fact
// from whether one is armed. Like every feed-token write it does not bump
// auth_session_version — a feed capability is not a login credential — and the
// row count feeds the startup log.
func (repo *UserRepository) DisarmAllCalendarFeedTokens(ctx context.Context) (int64, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("calendar_feed_selector IS NOT NULL AND calendar_feed_selector != ''").
		Updates(map[string]any{
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		})
	return result.RowsAffected, result.Error
}

// RevokeRestoredAccess is the restore fence's second bulk write (WEB-399,
// WEB-408), run after DisarmAllCalendarFeedTokens on a boot that saw a
// restore. It bumps auth_session_version on EVERY account, so no cookie minted
// before the boot validates, and clears every stored webhook endpoint with its
// delivery mark, advancing webhook_config_version so a claim snapshotted
// against the restored row cannot complete. The per-kind opt-ins and the lead
// window stay: they are preferences, not a destination.
//
// It also revokes every local password, leaving the account in the shape an
// OIDC-only account has (no hash, no recovery code, local sign-in off). The
// restored hash may be the compromised one a forced reset after the backup
// point replaced, and nothing in the row says which; must_change_password
// would not contain it, because the forced-reset route accepts that same
// password, and the TOTP enrolment that would gate it is cleared below. The account has no sign-in path until an
// operator runs `ovumcy reset-password --full` (and, under oidc_only,
// `ovumcy link-oidc-identity`).
//
// Every TOTP enrollment (secret, enabled flag, replay step) is cleared and
// every oidc_identities row is deleted in the same transaction: a restored
// seed or link cannot be told from one that an operator's compromise reset
// removed after the backup point. With the recovery code revoked above and the
// links gone, no restored account has a sign-in path left, so each owner needs
// the operator's `ovumcy reset-password <email> --full`, then re-enrols TOTP
// and re-links SSO from settings.
//
// Every oidc_logout_states row goes too. It holds a provider ID token for the
// sign-out of one session, and the bump ends every session, so nothing can use
// the row again; a sign-out after the backup point had already deleted it.
//
// The +1 above is not what keeps a pre-restore cookie out: a cookie minted at a
// later version than the backup holds, or for an id the restore frees for a new
// account, can still match a row the bump leaves at the same number. The
// session epoch does (models.AppStateKeyAuthSessionEpoch): newEpoch replaces
// the stored one in the same transaction, so a restore boot that revoked
// accounts cannot have left the old epoch in force. A blank newEpoch is refused
// before anything is written.
//
// All statements run in one transaction, so a failure leaves none of them and
// the boot retries.
func (repo *UserRepository) RevokeRestoredAccess(ctx context.Context, newEpoch string) (models.RestoreRevocationCounts, error) {
	if strings.TrimSpace(newEpoch) == "" {
		return models.RestoreRevocationCounts{}, errors.New("revoke restored access: a session epoch is required")
	}
	var counts models.RestoreRevocationCounts
	err := repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setAppStateTx(tx, models.AppStateKeyAuthSessionEpoch, newEpoch); err != nil {
			return err
		}
		// The second factor rides in the dump too, and a restore cannot tell
		// whether an operator removed it after the backup point: a TOTP seed an
		// attacker enrolled before a compromise reset would come back. Counted
		// first, because the two bumping statements below clear it on every row.
		var secondFactors int64
		if err := tx.Model(&models.User{}).
			Where("totp_enabled = ? OR (totp_secret IS NOT NULL AND totp_secret != '')", true).
			Count(&secondFactors).Error; err != nil {
			return err
		}
		// Accounts without a local password first: once the statement below
		// has run, every account matches this predicate and would be bumped
		// twice. A legacy passwordless row can still hold a recovery-code
		// hash, so it is cleared here too.
		passwordless := tx.Model(&models.User{}).
			Where("id > 0 AND local_auth_enabled = ? AND password_hash = ''", false).
			Updates(map[string]any{
				"recovery_code_hash":        "",
				"recovery_code_revealed_at": nil,
				"totp_secret":               "",
				"totp_enabled":              false,
				"totp_last_used_step":       int64(0),
				"auth_session_version":      gorm.Expr("auth_session_version + 1"),
			})
		if passwordless.Error != nil {
			return passwordless.Error
		}
		// The bump rides in the same UPDATE as the hash it revokes, as every
		// password_hash writer's must.
		passwords := tx.Model(&models.User{}).
			Where("id > 0 AND (local_auth_enabled = ? OR password_hash != '')", true).
			Updates(map[string]any{
				"password_hash":             "",
				"recovery_code_hash":        "",
				"recovery_code_revealed_at": nil,
				"local_auth_enabled":        false,
				"totp_secret":               "",
				"totp_enabled":              false,
				"totp_last_used_step":       int64(0),
				"auth_session_version":      gorm.Expr("auth_session_version + 1"),
			})
		if passwords.Error != nil {
			return passwords.Error
		}
		webhooks := tx.Model(&models.User{}).
			Where("webhook_url != '' OR webhook_enabled = ?", true).
			Updates(map[string]any{
				"webhook_enabled":             false,
				"webhook_url":                 "",
				"webhook_last_delivered_at":   nil,
				"webhook_last_failed_at":      nil,
				"webhook_last_failure_reason": nil,
				"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
			})
		if webhooks.Error != nil {
			return webhooks.Error
		}
		// The SSO links ride in the dump too, and a restore cannot tell a link
		// an operator removed after the backup point from one that survived.
		identities := tx.Where("id > 0").Delete(&models.OIDCIdentity{})
		if identities.Error != nil {
			return identities.Error
		}
		logoutStates := tx.Where("1 = 1").Delete(&models.OIDCLogoutState{})
		if logoutStates.Error != nil {
			return logoutStates.Error
		}
		counts = models.RestoreRevocationCounts{
			Sessions:         passwordless.RowsAffected + passwords.RowsAffected,
			WebhookEndpoints: webhooks.RowsAffected,
			LocalSignIns:     passwords.RowsAffected,
			SecondFactors:    secondFactors,
			OIDCIdentities:   identities.RowsAffected,
			OIDCLogoutStates: logoutStates.RowsAffected,
		}
		return nil
	})
	if err != nil {
		return models.RestoreRevocationCounts{}, err
	}
	return counts, nil
}

// FindByCalendarFeedSelector resolves the single owner whose calendar_feed_selector
// equals selector, for the by-selector feed lookup (a later slice). It returns
// (user, true, nil) on a hit and (zero, false, nil) when no row matches — the
// same not-found shape as FindByIDOptional — so the caller can keep
// a missing selector and a wrong verifier observationally identical (no oracle).
//
// An empty selector is treated as an immediate miss and never hits the database:
// a feed-off row stores NULL (not the empty string), and an equality match on the
// empty string would never match a NULL column anyway, but the guard makes the
// intent explicit and avoids a pointless query. The returned user carries both
// CalendarFeedVerifierMAC and CalendarFeedVerifierHash so the caller can
// constant-time-verify the verifier half — via the MAC, or via bcrypt for a row
// minted before migration 032 — without a second read.
func (repo *UserRepository) FindByCalendarFeedSelector(ctx context.Context, selector string) (models.User, bool, error) {
	if selector == "" {
		return models.User{}, false, nil
	}
	var user models.User
	if err := repo.database.WithContext(ctx).Where("calendar_feed_selector = ?", selector).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.User{}, false, nil
		}
		return models.User{}, false, err
	}
	return user, true, nil
}

// UpdateRecoveryCodeHashAndRevokeSessions rotates the recovery-code hash and
// bumps auth_session_version in one atomic update (recovery-code regeneration).
//
// It ALSO force-clears the calendar-feed token in the SAME Updates() — the
// compromise arm of the approved force-rotate-on-recovery rule. A feed token is
// a long-lived bearer capability that outlives login sessions, so regenerating
// the recovery code (a security-posture reset the owner performs when they
// suspect the account is compromised) must also disarm any feed URL that may
// have leaked. Clearing (not silently re-minting) is deliberate: the old URL
// dies immediately and the owner re-generates a fresh one afterward from
// settings, so a compromise never leaves a working feed behind. It lives in the
// same Updates() as the version bump so a partial failure can never revoke
// sessions while leaving the feed armed (or vice versa).
//
// recovery_code_revealed_at is NULLed in that same statement because the fresh
// code arms its own one-time reveal (migration 036). Only a MINT clears a reveal
// mark: the feed columns are cleared here rather than re-minted, so
// calendar_feed_revealed_at is deliberately left standing — re-arming the reveal
// of a token that no longer resolves would only make a retained sealed cookie
// presentable again. Regression: TestEveryRecoveryCodeMintClearsItsRevealMark.
//
// The session-version bump is a compare-and-set from expectedSessionVersion,
// the version the caller verified the current password against
// (updateFromAuthSessionVersionTx): if another write revoked the account's
// sessions in between, nothing is rotated and the result is
// models.ErrAuthSessionVersionChanged. The session beforeCommit seals is
// minted inside this transaction, after the row is locked, so no later
// revocation can land between the write and that mint.
func (repo *UserRepository) UpdateRecoveryCodeHashAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, recoveryHash string, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if _, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"recovery_code_hash":            recoveryHash,
			"recovery_code_revealed_at":     nil,
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
		}); err != nil {
			return err
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// runBeforeCommit hands beforeCommit the auth_session_version the write inside
// tx just stored, before tx commits. A rotation that mints a secret its caller
// must still deliver — a recovery code, and the session the reveal is claimed
// under — seals that delivery here, so an error rolls the rotation back rather
// than committing a code nobody can be shown. The version is re-read from the
// row, never derived from a struct loaded before the write. A nil hook has
// nothing to deliver and commits as the write alone did.
func runBeforeCommit(tx *gorm.DB, userID uint, beforeCommit func(sessionVersion int) error) error {
	if beforeCommit == nil {
		return nil
	}
	query, err := scopedUserUpdateTx(tx, userID)
	if err != nil {
		return err // codecov:ignore -- scopedUserUpdateTx refuses only a zero id, and every caller ran requireUserOwnerID on this id before opening the transaction
	}
	var versions []int
	if err := query.Pluck("auth_session_version", &versions).Error; err != nil {
		return err
	}
	if len(versions) != 1 {
		return ErrUserOwnerRequired // codecov:ignore -- the write above matched this row inside the same transaction
	}
	if err := beforeCommit(versions[0]); err != nil {
		return err
	}
	// A session the hook sealed enters the signed-in-devices registry in this
	// transaction: a second connection would wait on the write lock held here,
	// and a row written outside it would outlive a rollback.
	pending := models.PendingAuthSessionFrom(tx.Statement.Context)
	if pending == nil || pending.Row == nil {
		return nil
	}
	if pending.Row.UserID != userID {
		return ErrAuthSessionUnattributed // codecov:ignore -- every hook seals the session of the account it was handed
	}
	return insertAuthSession(tx, *pending.Row)
}

// UpdatePasswordAndRevokeSessions rewrites the password hash and revokes every
// session, by a compare-and-set of auth_session_version from
// expectedSessionVersion, the version the caller verified the current password
// against (updateFromAuthSessionVersionTx). If another write revoked the
// account's sessions in between, nothing is written and the result is
// models.ErrAuthSessionVersionChanged; on success the stored version is
// exactly expectedSessionVersion+1, the one the caller re-issues its session
// at.
func (repo *UserRepository) UpdatePasswordAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, mustChangePassword bool) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		_, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"password_hash":        passwordHash,
			"must_change_password": mustChangePassword,
			"local_auth_enabled":   true,
		})
		return err
	})
}

// ForceResetPasswordAndRevokeSessions is the operator-driven variant of
// UpdatePasswordAndRevokeSessions (the CLI `ovumcy reset-password` path). It rewrites the
// password hash, forces a change-on-next-login, bumps auth_session_version, AND
// force-clears the calendar-feed token — all in one atomic Updates().
//
// It is deliberately SEPARATE from UpdatePasswordAndRevokeSessions because that
// method is ALSO the routine authenticated password-change path
// (SettingsService.ChangePassword), which must NOT disarm the feed: a routine
// change is not a compromise event, and the owner keeps a manual rotate control.
// A forced operator reset, by contrast, is used to recover a compromised or
// locked-out account, so it is the operator-reset arm of the approved
// force-rotate-on-recovery rule: any feed URL that may have leaked is cleared in
// the same write that resets the credential and revokes sessions.
//
// clearSecondFactors is `reset-password --full`: the same UPDATE also clears
// TOTP and the recovery code and withdraws the webhook endpoint, and the same
// transaction deletes every linked OIDC identity, so a factor an attacker
// enrolled or linked, or an endpoint they pointed reminders at, does not
// survive a compromise recovery. The endpoint is withdrawn, not merely
// disabled (WEB-428): a disabled row keeps the intruder's URL one toggle away
// from posting again, and the config-version bump is what makes a delivery
// pass that already read the old row discard its claim, as RevokeRestoredAccess
// does for the same columns. The delete runs after the UPDATE, which holds the owner
// row lock, so a concurrent link either committed before it (and is deleted
// here) or fails its session-version compare-and-set after it. Regression:
// TestForceResetFullDeletesAnIdentityLinkedConcurrentlyOnPostgres.
//
// The second-factor columns are a literal of their own merged into the reset's,
// not keys added by index: the reveal-mark and calendar-feed sweeps read column
// map literals and do not follow index assignment.
func (repo *UserRepository) ForceResetPasswordAndRevokeSessions(ctx context.Context, userID uint, passwordHash string, clearSecondFactors bool) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err // codecov:ignore -- userID already passed requireUserOwnerID above, the helper's only refusal
		}
		columns := map[string]any{
			"password_hash":                 passwordHash,
			"must_change_password":          true,
			"local_auth_enabled":            true,
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
			"auth_session_version":          gorm.Expr("auth_session_version + 1"),
		}
		if clearSecondFactors {
			maps.Copy(columns, map[string]any{
				"totp_secret":                 "",
				"totp_enabled":                false,
				"totp_last_used_step":         0,
				"recovery_code_hash":          "",
				"recovery_code_revealed_at":   nil,
				"webhook_enabled":             false,
				"webhook_url":                 "",
				"webhook_last_delivered_at":   nil,
				"webhook_last_failed_at":      nil,
				"webhook_last_failure_reason": nil,
				"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
			})
		}
		result := query.Updates(columns)
		if result.Error != nil {
			return result.Error // codecov:ignore -- DB-layer error on the reset UPDATE; not reachable in unit tests
		}
		// An account erased between the operator's lookup and this write must not
		// be reported as reset.
		if result.RowsAffected == 0 {
			return ErrUserOwnerRequired
		}
		if !clearSecondFactors {
			return nil
		}
		return tx.Where("user_id = ?", userID).Delete(&models.OIDCIdentity{}).Error
	})
}

// UpgradePasswordHashCAS is the transparent bcrypt-cost upgrade the auth
// service performs after a successful login. It rewrites only password_hash,
// and only while the column still holds oldPasswordHash — the hash that login
// just verified. auth_session_version, must_change_password
// and local_auth_enabled are untouched: same password, stronger hash, so no
// active session is revoked by an internal storage upgrade.
//
// The predicate is what makes the upgrade safe to run late. Between the
// login's read and this write, a password change, reset or operator reset may
// have rewritten the credential; an unconditional write would put the OLD
// password back over it with no session-version bump, and the old password
// would authenticate again after the owner changed it. A lost race returns
// (false, nil) and leaves the newer credential in place; the error is a
// database failure only.
func (repo *UserRepository) UpgradePasswordHashCAS(ctx context.Context, userID uint, oldPasswordHash string, newPasswordHash string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("password_hash = ?", oldPasswordHash).Update("password_hash", newPasswordHash)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// UpdatePasswordRecoveryCodeAndRevokeSessions writes a password hash and a fresh
// recovery-code hash in one atomic update, bumping auth_session_version with
// them. It NULLs recovery_code_revealed_at in the same statement: the code it
// writes is about to be revealed once, so its consumption mark starts unset
// (migration 036). Regression: TestEveryRecoveryCodeMintClearsItsRevealMark.
//
// The session-version bump is a compare-and-set from expectedSessionVersion,
// the version of the session whose step-up authorised the enrollment
// (updateFromAuthSessionVersionTx): if another write revoked the account's
// sessions in between, nothing is enrolled and the result is
// models.ErrAuthSessionVersionChanged.
func (repo *UserRepository) UpdatePasswordRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, passwordHash string, recoveryHash string, mustChangePassword bool, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if _, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"password_hash":             passwordHash,
			"recovery_code_hash":        recoveryHash,
			"recovery_code_revealed_at": nil,
			"must_change_password":      mustChangePassword,
			"local_auth_enabled":        true,
		}); err != nil {
			return err
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// UpdatePasswordRecoveryCodeAndRevokeSessionsCAS is the single-use variant
// used by the password-reset flow. It adds a CAS predicate — `WHERE id = ?
// AND password_hash = <oldHash>` — so concurrent or replayed redeems of the
// same reset token both race to write the new hash and only one wins.
//
// The token embeds a fingerprint of the password_hash at issuance time
// (IsPasswordStateFingerprintMatch). If two requests arrive simultaneously
// with the same valid token, the first UPDATE wins (RowsAffected == 1) and
// writes the new hash; the second finds password_hash != oldHash and affects
// 0 rows, returning ErrResetTokenAlreadyConsumed.
//
// The predicate also carries the auth_session_version the caller read with the
// user row. The reset token is bound to that version, but the binding is only
// checked when the token is resolved; a session revocation, recovery-code
// rotation or 2FA change that lands between that read and this write bumps the
// column, and without the version in the predicate the reset would still land
// on the stale grant. oldSessionVersion is the normalized value (>= 1). A row
// stored at 0 or below cannot match: migration 041 (WEB-50/WEB-65) backfills
// every such row to 1 at boot, so by the time this runs the column is never
// <= 0, and a legacy-0 arm here would only ever match a row that was force-set
// by hand after that migration ran -- never a match this predicate should
// honor.
//
// Returns ErrResetTokenAlreadyConsumed when RowsAffected == 0 (token was
// already redeemed, or the password or session state changed since the row
// was read).
//
// It ALSO force-clears the calendar-feed token in the SAME Updates() — the
// password-reset arm of the approved force-rotate-on-recovery rule. A reset via
// recovery code is a compromise-recovery event (the owner lost the password), so
// any feed URL that may have leaked alongside the password is disarmed in the
// same atomic write that rotates the credential and revokes sessions; the owner
// re-generates a fresh feed afterward. Because the clear rides the same CAS
// UPDATE, a replayed/concurrent redeem that loses the race (RowsAffected == 0)
// neither rotates the credential nor clears the feed — both stay consistent.
// The restore fence is advanced ahead of the CAS (WEB-397), so a losing redeem
// still leaves it advanced; that is harmless, because both halves agree on the
// new token and the feed stays armed.
//
// recovery_code_revealed_at rides that CAS as well, NULLed because the fresh
// code arms its own one-time reveal (migration 036) — and for the same
// consistency reason: the redeem that loses the race must not re-arm a reveal it
// minted no code for. Regression: TestEveryRecoveryCodeMintClearsItsRevealMark.
func (repo *UserRepository) UpdatePasswordRecoveryCodeAndRevokeSessionsCAS(ctx context.Context, userID uint, oldPasswordHash string, oldSessionVersion int, newPasswordHash string, recoveryHash string, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if oldSessionVersion < 1 {
		return ErrResetTokenAlreadyConsumed
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).
			Where("id = ? AND password_hash = ?", userID, oldPasswordHash).
			Where("auth_session_version = ?", oldSessionVersion).
			Updates(map[string]any{
				"password_hash":                 newPasswordHash,
				"recovery_code_hash":            recoveryHash,
				"recovery_code_revealed_at":     nil,
				"must_change_password":          false,
				"local_auth_enabled":            true,
				"calendar_feed_selector":        nil,
				"calendar_feed_verifier_hash":   nil,
				"calendar_feed_verifier_mac":    nil,
				"calendar_feed_detailed_titles": false,
				"calendar_feed_period_span":     false,
				"calendar_feed_fertile_window":  false,
				"calendar_feed_last_polled_on":  nil,
				"auth_session_version":          gorm.Expr("auth_session_version + 1"),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrResetTokenAlreadyConsumed
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS is the reset write for an
// operator-forced reset of an account that has two-factor on: it rewrites the
// password exactly like UpdatePasswordRecoveryCodeAndRevokeSessionsCAS (same
// compare-and-set predicate, same calendar-feed force-clear and fence advance,
// same session-version bump, must_change_password cleared, local sign-in
// re-enabled) but leaves recovery_code_hash AND recovery_code_revealed_at
// untouched. A forced reset of a two-factor account keeps the owner's code
// unless its challenge spent it (forcedResetKeepsRecoveryCode). The owner's
// existing code stays valid, and the reveal mark stays where it was: NULLing it
// would re-arm the one-time reveal, and the sealed reveal cookie is not bound to
// a code version, so a held cookie would show the old code again.
// Regression: TestForcedResetOfATwoFactorAccountIssuesNoRecoveryCode.
func (repo *UserRepository) UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS(ctx context.Context, userID uint, oldPasswordHash string, oldSessionVersion int, newPasswordHash string, beforeCommit func(sessionVersion int) error) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if oldSessionVersion < 1 {
		return ErrResetTokenAlreadyConsumed
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).
			Where("id = ? AND password_hash = ?", userID, oldPasswordHash).
			Where("auth_session_version = ?", oldSessionVersion).
			Updates(map[string]any{
				"password_hash":                 newPasswordHash,
				"must_change_password":          false,
				"local_auth_enabled":            true,
				"calendar_feed_selector":        nil,
				"calendar_feed_verifier_hash":   nil,
				"calendar_feed_verifier_mac":    nil,
				"calendar_feed_detailed_titles": false,
				"calendar_feed_period_span":     false,
				"calendar_feed_fertile_window":  false,
				"calendar_feed_last_polled_on":  nil,
				"auth_session_version":          gorm.Expr("auth_session_version + 1"),
			})
		if result.Error != nil {
			return result.Error // codecov:ignore -- DB-layer error on the reset UPDATE; not reachable in unit tests
		}
		if result.RowsAffected == 0 {
			return ErrResetTokenAlreadyConsumed
		}
		return runBeforeCommit(tx, userID, beforeCommit)
	})
}

// BumpAuthSessionVersion is sign-out and sign-out everywhere. The bump is the
// whole revocation, so it advances the fence like every other session writer:
// a restore across nothing but a sign-out must still read as a restore.
//
// Under a request's session (models.WithRequestAuthSession) the bump is a
// compare-and-set from the version that session was authenticated at. A
// requester signed out meanwhile, alone or with every other device, is refused
// with models.ErrAuthSessionVersionChanged: it must not sign out the device that
// ended it. Nothing is ended then, and the session may have been replaced in the
// same browser, so the caller must not report a sign-out.
func (repo *UserRepository) BumpAuthSessionVersion(ctx context.Context, userID uint) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	session, bound := models.RequestAuthSessionFrom(ctx)
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		if bound {
			_, err := updateFromAuthSessionVersionTx(tx, userID, session.SessionVersion, nil)
			return err
		}
		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil { // codecov:ignore -- requireUserOwnerID above already refused the one id scopedUserUpdateTx rejects
			return err // codecov:ignore -- see above
		}
		return query.UpdateColumn("auth_session_version", gorm.Expr("auth_session_version + 1")).Error
	})
}

// UpdateTOTPFieldsAndRevokeSessions atomically rewrites the TOTP-related
// columns and increments auth_session_version, so every active auth cookie
// for the user is invalidated in the same transaction. Both 2FA enable and
// disable change the account's auth posture and therefore must invalidate
// any session that was issued before the change.
//
// totp_last_used_step is set to lastUsedStep in the same statement. An enable
// passes the RFC 6238 step its confirmation code matched, so that code is
// already consumed when the factor goes live and the sign-in challenge
// (ClaimTOTPStep) refuses it as a replay; a disable passes 0, as there is no
// secret left whose steps could be claimed. An enable with a step of 0 or
// below is refused with ErrTOTPEnrollmentStepMissing and writes nothing: that
// floor would leave the confirmation code valid at the first sign-in.
//
// The increment is a compare-and-set from expectedSessionVersion, the version
// the caller verified its factors against (updateFromAuthSessionVersionTx): if
// another write revoked the account's sessions in between, nothing is written
// and the result is models.ErrAuthSessionVersionChanged; on success the stored
// version is exactly expectedSessionVersion+1.
func (repo *UserRepository) UpdateTOTPFieldsAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int, encryptedSecret string, enabled bool, lastUsedStep int64) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	if enabled && lastUsedStep <= 0 {
		return ErrTOTPEnrollmentStepMissing
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		_, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"totp_secret":         encryptedSecret,
			"totp_enabled":        enabled,
			"totp_last_used_step": lastUsedStep,
		})
		return err
	})
}

// DisableTOTPConsumingRecoveryCodeAndRevokeSessions is the disable written when
// the second factor presented was the recovery code rather than an
// authenticator code: the TOTP columns are cleared as in
// UpdateTOTPFieldsAndRevokeSessions and the recovery code is spent in the same
// statement (hash and reveal mark cleared), under the same compare-and-set
// from expectedSessionVersion. Every writer of recovery_code_hash bumps the
// session version, so a code rotated after the caller verified it refuses
// this write rather than clearing a code nobody presented.
func (repo *UserRepository) DisableTOTPConsumingRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		_, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"totp_secret":               "",
			"totp_enabled":              false,
			"totp_last_used_step":       int64(0),
			"recovery_code_hash":        "",
			"recovery_code_revealed_at": nil,
		})
		return err
	})
}

// ConsumeRecoveryCodeAndRevokeSessions spends the recovery code an operator-
// forced reset's second-factor challenge was answered with: hash and reveal mark
// are cleared and auth_session_version advances in one compare-and-set write
// from expectedSessionVersion, and the version it left is returned so the reset
// token minted next is bound to it. A code rotated or revoked after the caller
// verified it refuses this write (models.ErrAuthSessionVersionChanged) rather
// than clearing a code nobody presented. Unlike a regeneration it leaves the
// calendar-feed token alone: nothing was minted, and a spent code is no new
// posture to re-arm.
func (repo *UserRepository) ConsumeRecoveryCodeAndRevokeSessions(ctx context.Context, userID uint, expectedSessionVersion int) (int, error) {
	if err := requireUserOwnerID(userID); err != nil {
		return 0, err
	}
	nextVersion := 0
	err := repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		next, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"recovery_code_hash":        "",
			"recovery_code_revealed_at": nil,
		})
		nextVersion = next
		return err
	})
	if err != nil {
		return 0, err
	}
	return nextVersion, nil
}

// UpgradeTOTPSecretCiphertextCAS is the transparent re-encryption of a legacy
// (pre-aad-binding) TOTP ciphertext under the current aad-bound format, run
// after a successful 2FA code check. It rewrites only totp_secret, and only
// while the column still holds oldCiphertext — the ciphertext that check just
// opened. auth_session_version, totp_enabled and totp_last_used_step are
// untouched: same secret, new sealing, so no active session is revoked by an
// internal storage upgrade.
//
// The predicate is what makes the upgrade safe to run late. Between the
// check's read and this write, a re-enrollment or a disable may have rewritten
// the secret; an unconditional write would put the OLD secret back over it
// with no session-version bump, and the replaced authenticator would pass 2FA
// again. A lost race returns (false, nil) and leaves the newer secret in
// place; the error is a database failure only.
func (repo *UserRepository) UpgradeTOTPSecretCiphertextCAS(ctx context.Context, userID uint, oldCiphertext string, newCiphertext string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("totp_secret = ?", oldCiphertext).Update("totp_secret", newCiphertext)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ReencryptWebhookURLCiphertextCAS replaces the stored form of the same
// endpoint, only while the column still holds oldCiphertext. The destination
// does not change, so the delivery and failure marks, webhook_config_version
// and auth_session_version stay as they are. A lost race returns (false, nil).
func (repo *UserRepository) ReencryptWebhookURLCiphertextCAS(ctx context.Context, userID uint, oldCiphertext string, newCiphertext string) (bool, error) {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return false, err
	}
	result := query.Where("webhook_url = ?", oldCiphertext).UpdateColumn("webhook_url", newCiphertext)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ClaimTOTPStep atomically claims a TOTP step for the given user. Returns true
// iff the row was updated, i.e. the persisted totp_last_used_step was strictly
// less than `step` at the moment of the UPDATE. Replays and concurrent losers
// observe RowsAffected == 0 and get false.
func (repo *UserRepository) ClaimTOTPStep(ctx context.Context, userID uint, step int64) (bool, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND totp_last_used_step < ?", userID, step).
		Update("totp_last_used_step", step)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func (repo *UserRepository) UpdateByID(ctx context.Context, userID uint, updates map[string]any) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return query.Updates(updates).Error
}

// UpdateCycleSettingsMovingPeriodStart writes the cycle-settings columns and
// carries out move in the same transaction, so a moved start never lands
// without the day logs that follow it, nor the reverse. Every day-log read and
// write is scoped to userID. ClearRows is evaluated on the rows read inside the
// transaction, so a day edited after the service planned the move is judged as
// it now stands. The fill rows share one creation stamp, the cohort a later
// move recognises them by.
func (repo *UserRepository) UpdateCycleSettingsMovingPeriodStart(ctx context.Context, userID uint, updates map[string]any, move models.PeriodStartMove) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if move.ClearRows != nil && !move.ClearFrom.IsZero() {
			var entries []models.DailyLog
			if err := tx.Where("user_id = ? AND date >= ? AND date < ?", userID, move.ClearFrom, move.ClearTo).
				Order("date ASC, id ASC").Find(&entries).Error; err != nil {
				return err
			}
			for _, entry := range move.ClearRows(entries) {
				if err := tx.Where("id = ? AND user_id = ?", entry.ID, userID).Delete(&models.DailyLog{}).Error; err != nil {
					return err
				}
			}
		}
		stamp := time.Now().UTC()
		for _, day := range move.FillDays {
			var count int64
			if err := tx.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ? AND date < ?", userID, day, day.AddDate(0, 0, 1)).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				continue
			}
			entry := bareOnboardingPeriodDay(userID, day, stamp)
			if err := createPeriodDayIfRoom(tx, &entry); err != nil {
				return err
			}
		}
		if !move.ReleaseStart.IsZero() {
			if err := releaseOldPeriodStart(tx, userID, move); err != nil {
				return err
			}
		}
		if !move.MarkDay.IsZero() {
			if err := markNewPeriodStart(tx, userID, move.MarkDay); err != nil {
				return err
			}
		}

		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err // codecov:ignore -- unreachable: requireUserOwnerID above already refused a zero userID before this transaction started
		}
		return query.Updates(updates).Error
	})
}

// releaseOldPeriodStart takes the cycle-start mark off the old start's rows. A
// row the move's predicate calls bare once the mark is off is deleted; one that
// carries other data keeps it. Every read and write is scoped to userID.
func releaseOldPeriodStart(tx *gorm.DB, userID uint, move models.PeriodStartMove) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	var rows []models.DailyLog
	if err := tx.Where("user_id = ? AND date >= ? AND date < ?", userID, move.ReleaseStart, move.ReleaseStart.AddDate(0, 0, 1)).
		Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if !row.CycleStart && !row.IsUncertain {
			continue
		}
		row.CycleStart = false
		row.IsUncertain = false
		if move.ReleaseIsBare != nil && move.ReleaseIsBare(row) {
			if err := tx.Where("id = ? AND user_id = ?", row.ID, userID).Delete(&models.DailyLog{}).Error; err != nil {
				return err
			}
			continue
		}
		if err := tx.Model(&models.DailyLog{}).Where("id = ? AND user_id = ?", row.ID, userID).
			Updates(map[string]any{"cycle_start": false, "is_uncertain": false}).Error; err != nil {
			return err
		}
	}
	return nil
}

// markNewPeriodStart makes day a logged cycle start, as onboarding does: a
// non-period row becomes a period day, a missing row is created as the
// owner's own bare period day, and the cycle-start mark is set.
func markNewPeriodStart(tx *gorm.DB, userID uint, day time.Time) error {
	dayEnd := day.AddDate(0, 0, 1)
	var count int64
	if err := tx.Model(&models.DailyLog{}).Where("user_id = ? AND date >= ? AND date < ?", userID, day, dayEnd).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		entry := bareOnboardingPeriodDay(userID, day, time.Now().UTC())
		entry.CycleStart = true
		manual := false
		entry.AutoFilled = &manual
		return createPeriodDayIfRoom(tx, &entry)
	}
	if err := tx.Model(&models.DailyLog{}).
		Where("user_id = ? AND date >= ? AND date < ? AND is_period = ?", userID, day, dayEnd, false).
		Updates(map[string]any{"is_period": true, "auto_filled": false}).Error; err != nil {
		return err
	}
	return tx.Model(&models.DailyLog{}).
		Where("user_id = ? AND date >= ? AND date < ?", userID, day, dayEnd).
		Update("cycle_start", true).Error
}

// bareOnboardingPeriodDay is the row onboarding's auto-fill writes for a day
// that has none: a period day carrying no other signal. Every row of one fill
// carries the same createdAt, so the rows that write produced stay one
// recognisable cohort — a day the owner ticked by hand later has its own.
func bareOnboardingPeriodDay(userID uint, day time.Time, createdAt time.Time) models.DailyLog {
	autoFilled := true
	return models.DailyLog{
		UserID:        userID,
		Date:          day,
		CreatedAt:     createdAt,
		UpdatedAt:     createdAt,
		IsPeriod:      true,
		Flow:          models.FlowNone,
		SexActivity:   models.SexActivityNone,
		CervicalMucus: models.CervicalMucusNone,
		PregnancyTest: models.PregnancyTestNone,
		LHTest:        models.LHTestNone,
		SymptomIDs:    []uint{},
		AutoFilled:    &autoFilled,
	}
}

// recordOnboardingCycleStart makes the start date the owner entered a logged
// cycle start: a period day carrying the cycle-start mark, so the calendar,
// the export and the observed-cycle count agree on it. The day is the row the
// fill already wrote when auto-fill is on (marked, never duplicated), or a
// single new row when it is off. With auto-fill off the row is the owner's
// own entry, not an auto-fill row, so it carries the manual provenance mark.
func recordOnboardingCycleStart(tx *gorm.DB, userID uint, startDay time.Time, autoPeriodFill bool) error {
	dayEnd := startDay.AddDate(0, 0, 1)
	var entry models.DailyLog
	result := tx.
		Where("user_id = ? AND date >= ? AND date < ?", userID, startDay, dayEnd).
		Order("date DESC, id DESC").
		First(&entry)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		entry = bareOnboardingPeriodDay(userID, startDay, time.Now().UTC())
		entry.CycleStart = true
		if !autoPeriodFill {
			manual := false
			entry.AutoFilled = &manual
		}
		return createPeriodDayIfRoom(tx, &entry)
	}
	if result.Error != nil {
		return result.Error
	}
	return tx.Model(&entry).Where("user_id = ?", userID).Updates(map[string]any{
		"is_period":   true,
		"cycle_start": true,
	}).Error
}

func (repo *UserRepository) LoadSettingsByID(ctx context.Context, userID uint) (models.User, error) {
	var user models.User
	if err := repo.database.WithContext(ctx).
		Select(
			"cycle_length",
			"period_length",
			"luteal_phase",
			"auto_period_fill",
			"local_auth_enabled",
			"irregular_cycle",
			"track_bbt",
			"temperature_unit",
			"track_cervical_mucus",
			"track_lh_test",
			"track_bbt_details",
			"hide_sex_chip",
			"hide_cycle_factors",
			"hide_notes_field",
			"show_historical_phases",
			"week_starts_on",
			"interface_language",
			"shown_period_tip",
			"age_group",
			"usage_goal",
			"unpredictable_cycle",
			"long_period_warning_cycle_start",
			"last_period_start",
			"reminder_lead_days",
			// The owner's persisted IANA zone (models.User.Timezone doc comment):
			// not sensitive, not a secret, and needed here so
			// DayService/ImportService.refreshDerivedCycleSettings can bound the
			// persisted luteal_phase cache at the OWNER's today via
			// resolveOwnerLocation instead of the request's zone (SEC-M14).
			"timezone",
			// Webhook notification settings (issue #124) load here so the
			// settings page can render the write-only URL field's status
			// (configured + host) and the enable/notify toggles. webhook_url is
			// CIPHERTEXT — the settings view decrypts only to extract the host.
			"webhook_enabled",
			"webhook_url",
			"webhook_notify_period",
			"webhook_notify_ovulation",
			// The revocation epoch a webhook save pins its UPDATE to, so a save
			// decided from this read cannot land over a later removal.
			"webhook_config_version",
			// The two marks migration 039 added. They are here and the two
			// *_last_sent_cycle_start watermarks are deliberately NOT: a watermark
			// is a claim taken before a POST and would be read as a delivery time
			// by anything that rendered it, which is the misreading these two
			// columns exist to replace.
			"webhook_last_delivered_at",
			// The last failed delivery (migration 053): a time and a coarse code.
			"webhook_last_failed_at",
			"webhook_last_failure_reason",
			"calendar_feed_key_epoch",
			// The feed columns the egress ledger reads. The selector says a
			// token exists; calendar_feed_revealed_at marks the one-time reveal
			// as CONSUMED and is not a record that anyone fetched the feed.
			// calendar_feed_last_polled_on (migration 040) IS such a record,
			// coarsened to the owner's calendar day on purpose -- it is the one
			// deliberate exception to "polls are unaudited", added so an owner
			// has something to act on beside revoke-and-rotate. No verifier
			// lands here: the plaintext is never stored and the hash and MAC
			// are not renderable.
			"calendar_feed_selector",
			"calendar_feed_revealed_at",
			"calendar_feed_last_polled_on",
			"calendar_feed_detailed_titles",
			"calendar_feed_period_span",
			"calendar_feed_fertile_window",
		).
		First(&user, userID).Error; err != nil {
		return models.User{}, err
	}
	return user, nil
}

func (repo *UserRepository) SaveOnboardingStep1(ctx context.Context, userID uint, start time.Time) error {
	return repo.updateOnboardingOwner(ctx, userID, map[string]any{
		"last_period_start": start,
	})
}

// ClearOnboardingStart answers step 1 with "later": last_period_start returns
// to NULL, which also withdraws a date an earlier step-1 submit of the same
// onboarding stored, so a skip never leaves a start the owner no longer stands
// behind.
func (repo *UserRepository) ClearOnboardingStart(ctx context.Context, userID uint) error {
	return repo.updateOnboardingOwner(ctx, userID, map[string]any{
		"last_period_start": nil,
	})
}

// SaveOnboardingStep2 writes the columns the second onboarding step owns.
// age_group is not among them — onboarding no longer collects it, and the
// column is written by the settings cycle form only.
func (repo *UserRepository) SaveOnboardingStep2(ctx context.Context, userID uint, cycleLength int, periodLength int, autoPeriodFill bool, irregularCycle bool, usageGoal string) error {
	return repo.updateOnboardingOwner(ctx, userID, map[string]any{
		"cycle_length":     cycleLength,
		"period_length":    periodLength,
		"luteal_phase":     14,
		"auto_period_fill": autoPeriodFill,
		"irregular_cycle":  irregularCycle,
		"usage_goal":       usageGoal,
	})
}

// ClearAllDataAndResetSettings erases the owner's logs and custom symptoms and
// resets every preference, in one transaction that also revokes every session.
// The revocation is a compare-and-set of auth_session_version from
// expectedSessionVersion, the version the caller verified its re-auth factor
// against (updateFromAuthSessionVersionTx): if another write revoked the
// account's sessions in between, the whole wipe rolls back with
// models.ErrAuthSessionVersionChanged; on success the stored version is exactly
// expectedSessionVersion+1.
//
// On PostgreSQL the transaction locks the owner row FOR UPDATE first, and the
// deletes run last. A day or symptom insert takes FOR KEY SHARE on that row
// through its foreign key, which the UPDATE's own NO KEY UPDATE lock does not
// conflict with: with the deletes first, a row inserted by a transaction still
// open when they ran committed after them and outlived the wipe. FOR UPDATE
// waits for such a transaction and holds off the next one until the wipe
// commits, so the deletes see every row written before it. SQLite drops the
// clause and needs none (BEGIN IMMEDIATE serializes writers).
func (repo *UserRepository) ClearAllDataAndResetSettings(ctx context.Context, userID uint, expectedSessionVersion int) error {
	// The zero-id refusal precedes the advance: a wipe of no owner removes no
	// feed, and a fence advanced for it records a removal that never happened.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// The wipe takes the owner's feed with it: see advanceCalendarFeedFenceBestEffort.
	err := repo.advanceCalendarFeedFenceBestEffort(ctx, userID, func(tx *gorm.DB) error {
		owner, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err
		}
		var locked []models.User
		if err := owner.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id").Find(&locked).Error; err != nil {
			return err
		}
		_, err = updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, map[string]any{
			"cycle_length":  models.DefaultCycleLength,
			"period_length": models.DefaultPeriodLength,
			"luteal_phase":  14,
			// auto_period_fill resets to models.DefaultAutoPeriodFill (off), not
			// to the value the account carried. Auto-fill MANUFACTURES period
			// days the owner never logged, so leaving it armed would answer an
			// erasure gesture by restarting the generator that produced part of
			// what was just erased — containment has to survive the transition,
			// and the wiped account is a fresh account for this setting.
			"auto_period_fill":                models.DefaultAutoPeriodFill,
			"irregular_cycle":                 false,
			"track_bbt":                       false,
			"temperature_unit":                "c",
			"track_cervical_mucus":            false,
			"track_lh_test":                   false,
			"track_bbt_details":               false,
			"hide_sex_chip":                   false,
			"hide_cycle_factors":              false,
			"hide_notes_field":                false,
			"show_historical_phases":          false,
			"week_starts_on":                  models.DefaultWeekStart,
			"shown_period_tip":                false,
			"shown_dashboard_tour_tip":        false,
			"shown_sex_settings_tip":          false,
			"shown_cervical_mucus_tip":        false,
			"age_group":                       models.AgeGroupUnknown,
			"usage_goal":                      models.UsageGoalHealth,
			"unpredictable_cycle":             false,
			"long_period_warning_cycle_start": nil,
			"last_period_start":               nil,
			// users.timezone is the owner's last observed IANA zone, written from
			// the request (api.UpdateTimezone) and read by the request-free
			// reminder pass. It is a coarse location signal inferred from the
			// owner's browser, so a clear-data wipe must not leave it standing
			// when every other preference resets. Empty string is the value a
			// fresh account carries: migration 026 adds the column with no
			// DEFAULT and models.User.Timezone is a plain string with no gorm
			// default, so the zero value is what both the schema and a new row
			// agree on. The next request re-detects the zone and persists it
			// again, so the reset costs nothing but the stale value.
			"timezone": "",
			// users.interface_language is deliberately ABSENT from this map. It
			// is not health data and not a location signal: it is the language
			// the owner reads the interface in, and resetting it would answer a
			// "wipe my records" gesture by switching the UI back to English
			// mid-session. It survives the wipe exactly as email, password hash
			// and display name do; account deletion removes the row anyway.
			// Regression: TestClearAllDataPreservesInterfaceLanguage.
			//
			// Webhook notification settings (issue #124) are owner data: a
			// clear-data wipe disarms delivery, clears the encrypted endpoint,
			// resets the shared lead window to its default, and clears the
			// per-kind watermarks so no stale reminder fires against the freshly
			// emptied account. The per-kind opt-ins return to their column
			// defaults (both true) to match a fresh account.
			//
			// webhook_config_version is the one webhook column that ADVANCES
			// instead of resetting, and it has to: NULLing the watermarks is
			// precisely what re-opens the claim predicate's first-ever-send
			// branch, so a notify pass that snapshotted this owner before the
			// wipe would find its claim satisfied again and POST to the endpoint
			// this statement just erased. Advancing the epoch in the same
			// UPDATE is what makes the erasure hold against a pass already in
			// flight; resetting it to zero would hand that snapshot its own
			// value back and reopen the window from the other side. Regression:
			// TestClaimWebhookWatermarkIsLostAfterClearData,
			// TestClearAllDataAdvancesTheWebhookRevocationEpoch.
			"webhook_enabled":                         false,
			"webhook_url":                             "",
			"webhook_notify_period":                   true,
			"webhook_notify_ovulation":                true,
			"webhook_period_last_sent_cycle_start":    nil,
			"webhook_ovulation_last_sent_cycle_start": nil,
			"webhook_cycle_day_hold_sent_start":       nil,
			// The delivery mark (migration 039) goes with them, and
			// unconditionally: this statement erases the endpoint, so a mark
			// saying a delivery there was accepted would outlive the only thing
			// that gave it meaning. Unlike the reveal marks below, NULL here is
			// not an armed state — it is "no delivery recorded", which is exactly
			// true of an account whose endpoint this write just cleared.
			"webhook_last_delivered_at":   nil,
			"webhook_last_failed_at":      nil,
			"webhook_last_failure_reason": nil,
			"reminder_lead_days":          models.DefaultReminderLeadDays,
			"webhook_config_version":      gorm.Expr("webhook_config_version + 1"),
			// Calendar (.ics) feed token: a clear-data wipe revokes the feed by
			// NULLing all three columns (selector plus both verifier columns —
			// the MAC arrived with migration 032, after this comment was
			// written), so any previously-issued feed URL 404s against
			// the freshly emptied account (its selector no longer resolves). This
			// is the data-reset arm of the approved force-rotate-on-recovery rule;
			// the password-reset / operator-reset / recovery-regen force-rotate
			// hooks are a later slice.
			"calendar_feed_selector":        nil,
			"calendar_feed_verifier_hash":   nil,
			"calendar_feed_verifier_mac":    nil,
			"calendar_feed_detailed_titles": false,
			"calendar_feed_period_span":     false,
			"calendar_feed_fertile_window":  false,
			"calendar_feed_last_polled_on":  nil,
			// The two shown-once reveal marks (migration 036) are deliberately
			// ABSENT from this map. They are not preferences and hold no health
			// data — each records that a secret was already displayed — and NULL
			// is the ARMED value, so resetting them here would answer a wipe by
			// re-arming a reveal for a sealed cookie the client may still hold.
			// Only a mint clears a mark, and the mints this wipe leaves possible
			// (generate a feed, regenerate the code) each clear their own in the
			// same write. Account deletion removes the row and the marks with it.
			//
			// auth_session_version is bumped by the helper, inside the same
			// transaction, so a successful clear-data wipe also revokes every
			// auth cookie that existed before the wipe. Without this bump a
			// stolen session that was used to trigger the wipe would retain
			// authenticated access to the freshly-empty account, and a
			// legitimate "panic clear" gesture would not actually sign other
			// devices out.
		})
		if err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&models.DailyLog{}).Error; err != nil {
			return err
		}
		// A rule's label may name a medication: the wipe takes the rules too.
		if err := tx.Where("user_id = ?", userID).Delete(&models.CycleDayReminder{}).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ? AND is_builtin = ?", userID, false).Delete(&models.SymptomType{}).Error
	})
	if err != nil {
		return err
	}
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// DeleteAccountAndRelatedData is the operator's erasure (the CLI
// `ovumcy users delete` path): no session stands behind it, so it erases whatever
// session version the row holds. What binds it instead is shown, the account the
// command looked up and put before the operator: a row that is no longer that
// account (OperatorUserSummary.SameAccount), or is gone, is left alone and the
// result is models.ErrShownAccountChanged. The owner's own erasure goes through
// DeleteAccountFromAuthSessionVersion.
func (repo *UserRepository) DeleteAccountAndRelatedData(ctx context.Context, shown models.OperatorUserSummary) error {
	userID := shown.ID
	// A zero id erases nothing, and the fence advance below would then record
	// a removal no owner caused.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// The erased account's feed leaves with its row, which is a removal like any
	// other: a restore that brings the account back brings its subscribe URL
	// back with it. See advanceCalendarFeedFenceBestEffort.
	err := repo.advanceCalendarFeedFenceBestEffort(ctx, userID, func(tx *gorm.DB) error {
		// The owner row is locked before any child row goes, as the owner's
		// erasure does through its claim: a logout-state save waits on it and
		// then finds no owner, instead of landing after the child delete.
		// The id was validated at the top of this function, so the helper's
		// refusal cannot fire here; it stays the way the owner scope is built.
		owner, _ := scopedUserUpdateTx(tx, userID)
		var locked []models.User
		if err := owner.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Select("id", "email", "role", "created_at").Find(&locked).Error; err != nil {
			return err
		}
		// Judged under that lock, so no change fits between this and the delete.
		if len(locked) != 1 || !shown.SameAccount(locked[0]) {
			return models.ErrShownAccountChanged
		}
		if err := deleteAccountChildRowsTx(tx, userID); err != nil {
			return err
		}
		return tx.Delete(&models.User{}, userID).Error
	})
	if err != nil {
		return err
	}
	repo.purgeExpiredOIDCLogoutStatesBestEffort(ctx)
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// DeleteAccountFromAuthSessionVersion is the owner's erasure: it runs only
// while the account is still at expectedSessionVersion, the version the
// session that passed the erasure re-auth carries — the same compare-and-set
// ClearAllDataAndResetSettings applies. A revocation that committed after the
// re-auth (a password change, a sign-out everywhere from another device)
// leaves the account untouched and the result is
// models.ErrAuthSessionVersionChanged.
func (repo *UserRepository) DeleteAccountFromAuthSessionVersion(ctx context.Context, userID uint, expectedSessionVersion int) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	// For the reason DeleteAccountAndRelatedData gives; a refused erasure costs
	// one spare file advance, which its rollback records alone, never a revival.
	err := repo.advanceCalendarFeedFenceBestEffort(ctx, userID, func(tx *gorm.DB) error {
		// The claim comes first so the row lock it takes holds every
		// concurrent revocation off until the erasure commits or rolls back.
		if _, err := updateFromAuthSessionVersionTx(tx, userID, expectedSessionVersion, nil); err != nil {
			return err
		}
		if err := deleteAccountChildRowsTx(tx, userID); err != nil {
			return err
		}
		return tx.Delete(&models.User{}, userID).Error
	})
	if err != nil {
		return err
	}
	repo.purgeExpiredOIDCLogoutStatesBestEffort(ctx)
	repo.truncateSQLiteJournalBestEffort(ctx)
	return nil
}

// deleteAccountChildRowsTx erases every row an account owns outside the users
// table; each erasure deletes the users row itself right after it.
func deleteAccountChildRowsTx(tx *gorm.DB, userID uint) error {
	if err := tx.Where("user_id = ?", userID).Delete(&models.DailyLog{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.SymptomType{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.CycleDayReminder{}).Error; err != nil {
		return err
	}
	// register_pickup_tokens carries no foreign key, and oidc_identities
	// relies on ON DELETE CASCADE. Delete both explicitly so account
	// erasure stays complete (no orphaned auth-linkage rows) and does not
	// depend on foreign_keys being enforced — GDPR erasure must hold even
	// if the FK pragma is ever disabled.
	if err := tx.Where("user_id = ?", userID).Delete(&models.RegisterPickupToken{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&models.OIDCIdentity{}).Error; err != nil {
		return err
	}
	// oidc_logout_states rows carry the owner's user_id (migration 031), so
	// erase them explicitly here alongside the other user-scoped tables. The
	// rows written before 031 had a NULL user_id that this predicate could
	// never match, leaving an id_token_hint behind for up to the state TTL
	// after erasure — migration 033 deleted them, so every row in the table is
	// now attributable and this delete covers all of them.
	if err := tx.Where("user_id = ?", userID).Delete(&models.OIDCLogoutState{}).Error; err != nil {
		return err
	}
	// The signed-in-devices registry (migration 055) cascades with the account,
	// but erasure does not lean on the foreign key being enforced.
	if err := tx.Where("user_id = ?", userID).Delete(&models.AuthSession{}).Error; err != nil {
		return err
	}
	// The operator journal survives the erasure (it holds no personal data and
	// no foreign key), but the id of the erased account is cleared from it in
	// this same transaction, so no row keeps naming an owner who no longer exists.
	return tx.Model(&models.OperatorAction{}).
		Where("target_user_id = ?", userID).
		Update("target_user_id", nil).Error
}

// purgeExpiredOIDCLogoutStatesBestEffort is housekeeping after an erasure has
// committed: purge all globally expired logout-state rows so the table does
// not accumulate stale data. It must NOT run inside the erasure transaction —
// on Postgres any errored statement poisons the transaction (SQLSTATE 25P02),
// so an "ignored" purge failure would abort the erasure itself. The error is
// intentionally dropped: a purge failure must not turn a completed erasure
// into a reported failure.
func (repo *UserRepository) purgeExpiredOIDCLogoutStatesBestEffort(ctx context.Context) {
	_ = repo.database.WithContext(ctx).Where("expires_at <= ?", time.Now().UTC()).Delete(&models.OIDCLogoutState{}).Error
}

// truncateSQLiteJournalBestEffort runs after an erasure commits. The erased
// rows' pre-erasure pages stay in the -wal file until a checkpoint writes the
// zeroed pages back and the log is cut; an automatic (PASSIVE) checkpoint never
// shortens or zeroes the log, so without it a copy of the volume still holds
// what the owner erased until later writes overwrite those frames or the last
// connection closes. TRUNCATE waits busy_timeout on readers and writers; one
// that outlasts it leaves the log to the next erasure or a clean stop. The
// committed erasure is not reported as failed for it, but the operator gets a
// warning line: until then a copy of the volume still holds the erased pages.
// The request's cancellation is dropped: a client that leaves after the commit
// must not leave the erased pages behind. sqliteJournalConnectionWait takes its
// place, so the owner's answer never waits without end on a busy pool.
func (repo *UserRepository) truncateSQLiteJournalBestEffort(ctx context.Context) {
	truncateSQLiteJournalBestEffort(ctx, repo.database)
}

func truncateSQLiteJournalBestEffort(ctx context.Context, database *gorm.DB) {
	warnIncompleteSQLiteJournalTruncate(truncateSQLiteJournal(ctx, database, sqliteJournalConnectionWait), log.Printf)
}

// sqliteJournalConnectionWait bounds the wait for a free pool connection, the
// only step with no end of its own. Once the checkpoint runs, busy_timeout
// bounds its wait for locks and nothing bounds the copying: the driver steps a
// PRAGMA that returns a row without looking at the context, so a deadline there
// would end nothing and only report a finished cut as stopped. Together with
// busy_timeout it stays under the 10 s a stopping server gives its requests.
const sqliteJournalConnectionWait = 4 * time.Second

// truncateSQLiteJournal reports a checkpoint that got no connection, failed, or
// lost to a reader or writer (the result row's busy flag; the statement itself
// succeeds).
func truncateSQLiteJournal(ctx context.Context, database *gorm.DB, connectionWait time.Duration) error {
	if database.Name() != string(DriverSQLite) {
		return nil
	}
	pool, err := database.DB()
	if err != nil {
		return fmt.Errorf("checkpoint failed: %w", err) // codecov:ignore -- defensive: DB() does not fail on a handle OpenDatabase returned
	}
	ctx = context.WithoutCancel(ctx)
	waiting, cancel := context.WithTimeout(ctx, connectionWait)
	defer cancel()
	connection, err := pool.Conn(waiting)
	if err != nil {
		if waiting.Err() != nil {
			return fmt.Errorf("checkpoint not started, no free connection within %s: %w", connectionWait, err)
		}
		return fmt.Errorf("checkpoint failed: %w", err)
	}
	defer func() { _ = connection.Close() }()
	var busy, logFrames, checkpointedFrames int
	if err := connection.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		return fmt.Errorf("checkpoint failed: %w", err)
	}
	// A TRUNCATE checkpoint that cannot copy every frame reports busy; it has
	// no partial-but-not-busy outcome.
	if busy != 0 {
		return fmt.Errorf("checkpoint blocked by another connection (%d of %d frames copied)", checkpointedFrames, logFrames)
	}
	return nil
}

func warnIncompleteSQLiteJournalTruncate(err error, logf func(format string, args ...any)) {
	if err == nil {
		return
	}
	logf("warning: sqlite wal truncate after erasure incomplete: %v; erased pages stay in the -wal file until the next erasure or a clean stop", logsafe.Error(err))
}

// CompleteOnboarding records the onboarding baseline and, when autoPeriodFill
// is on, marks startDay through fillEndDay (both inclusive, UTC-midnight
// calendar days) as period days. Whatever the fill setting, startDay itself is
// written as one logged cycle-start period day (never twice) unless it lies
// past fillEndDay. The caller decides fillEndDay — the period's
// last day or the owner's local today, whichever comes first — so the bound by
// today is not computed here; an end before startDay writes no day at all.
//
// A nil startDay is an owner who skipped the last-period date: no day is
// written, last_period_start is left as it is (NULL after the skip) and only
// the completion flag and the locale-bound preferences are settled. It is a
// pointer so that "no start" cannot be spelled as a zero time, which would
// walk the fill from year 1.
//
// A non-empty weekStart replaces users.week_starts_on; a non-empty language is
// stored in users.interface_language only while that column is still empty, so
// a language the owner already chose is never overwritten.
func (repo *UserRepository) CompleteOnboarding(ctx context.Context, userID uint, start *time.Time, fillEndDay time.Time, autoPeriodFill bool, language string, weekStart string) error {
	// Checked up front, before any DailyLog write runs inside the
	// transaction below: letting a zero id reach those writes first would
	// create owner-less daily-log rows before the users UPDATE ever refused
	// them.
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}

	hasStart := start != nil
	var startDay time.Time
	if hasStart {
		startDay = *start
	}

	return repo.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if hasStart && autoPeriodFill {
			stamp := time.Now().UTC()
			for cursor := startDay; !cursor.After(fillEndDay); cursor = cursor.AddDate(0, 0, 1) {
				dayStart := cursor
				dayEnd := dayStart.AddDate(0, 0, 1)

				var entry models.DailyLog
				result := tx.
					Where("user_id = ? AND date >= ? AND date < ?", userID, dayStart, dayEnd).
					Order("date DESC, id DESC").
					First(&entry)
				if errors.Is(result.Error, gorm.ErrRecordNotFound) {
					entry = bareOnboardingPeriodDay(userID, dayStart, stamp)
					if err := createPeriodDayIfRoom(tx, &entry); err != nil {
						return err
					}
					continue
				}
				if result.Error != nil {
					return result.Error
				}

				if err := tx.Model(&entry).Where("user_id = ?", userID).Updates(map[string]any{
					"is_period":   true,
					"flow":        models.FlowNone,
					"auto_filled": true,
				}).Error; err != nil {
					return err
				}
			}
		}

		// A start the owner's today has not reached yet (fillEndDay is bounded
		// by today) is stored as the baseline only: no logged day is written
		// ahead of the day the owner has reached.
		if hasStart && !fillEndDay.Before(startDay) {
			if err := recordOnboardingCycleStart(tx, userID, startDay, autoPeriodFill); err != nil {
				return err
			}
		}

		if language != "" {
			languageQuery, err := scopedUserUpdateTx(tx, userID)
			if err != nil {
				return err // codecov:ignore -- unreachable: requireUserOwnerID above already refused a zero userID before this transaction started, and userID does not change inside it
			}
			if err := languageQuery.Where("interface_language = ?", "").Update("interface_language", language).Error; err != nil {
				return err
			}
		}

		query, err := scopedUserUpdateTx(tx, userID)
		if err != nil {
			return err // codecov:ignore -- unreachable: requireUserOwnerID above already refused a zero userID before this transaction started, and userID does not change inside it
		}
		updates := map[string]any{
			"onboarding_completed": true,
		}
		if hasStart {
			updates["last_period_start"] = startDay
		}
		if weekStart != "" {
			updates["week_starts_on"] = weekStart
		}
		// A completed owner matches no row, so the refusal also rolls back the
		// day fill above: a second completion never seeds the period again.
		return requireOnboardingOwnerRow(query.Where("role = ? AND onboarding_completed = ?", models.RoleOwner, false).Updates(updates))
	})
}

// requireOnboardingOwnerRow refuses an onboarding write that matched no
// owner's row, so the role check does not rest on the handler alone; inside
// CompleteOnboarding's transaction the refusal also rolls back its day writes.
func requireOnboardingOwnerRow(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUserOwnerRequired
	}
	return nil
}

// updateOnboardingOwner writes one onboarding step's columns on userID's row
// while it is an owner's still in onboarding (requireOnboardingOwnerRow): a
// late or second-tab step never rewrites a completed account's settings.
func (repo *UserRepository) updateOnboardingOwner(ctx context.Context, userID uint, updates map[string]any) error {
	query, err := repo.scopedUserUpdate(ctx, userID)
	if err != nil {
		return err
	}
	return requireOnboardingOwnerRow(query.Where("role = ? AND onboarding_completed = ?", models.RoleOwner, false).Updates(updates))
}
