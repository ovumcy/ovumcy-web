package db

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrDailyLogOwnerRequired is returned by DailyLogRepository.Save and
// UpdateSymptomIDs when the entry carries no owner. Both scope their write by
// entry.UserID in the query itself (see Save's doc comment); a zero UserID is
// invalid input, not a wildcard — matching Where("user_id = ?", 0) would
// ordinarily just match zero rows and return nil, a silent no-op that looks
// exactly like a successful write of an entry nobody asked to persist.
var ErrDailyLogOwnerRequired = errors.New("daily log entry owner is required")

// errNoteLeftOut refuses a full-row write of a day read without its note.
var errNoteLeftOut = errors.New("daily log entry was read without its note")

// busyRetryAttempts / busyRetryBackoff bound the application-level retry on
// SQLITE_BUSY. `_txlock=immediate` (see sqlite.go) removes the
// SQLITE_BUSY_SNAPSHOT (517) class that bypasses the busy handler, but under
// heavy concurrent writers the plain SQLITE_BUSY (5) can still surface when the
// busy handler declines to wait to avoid a write-lock livelock. A short bounded
// retry of the whole transaction absorbs that residue so concurrent day writes
// never surface a 500. Non-BUSY errors are never retried.
const (
	busyRetryAttempts = 6
	busyRetryBackoff  = 5 * time.Millisecond
)

// isSQLiteBusy reports whether err is a SQLITE_BUSY / "database is locked"
// contention error that is safe to retry with a fresh transaction.
func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(strings.ToLower(msg), "database is locked")
}

type DailyLogRepository struct {
	database *gorm.DB
	// inTransaction marks a handle WithinTransaction made.
	inTransaction bool
}

func NewDailyLogRepository(database *gorm.DB) *DailyLogRepository {
	return &DailyLogRepository{database: database}
}

// ListByUser returns the owner's whole history, oldest first, without the text
// of the notes (ListByUserRange).
func (repo *DailyLogRepository) ListByUser(ctx context.Context, userID uint) ([]models.DailyLog, error) {
	return repo.ListByUserRange(ctx, userID, nil, nil)
}

// noteBlanks is every character strings.TrimSpace removes, so the database and
// DayHasData agree on which notes are empty.
const noteBlanks = " \t\n\v\f\r\u0085\u00a0\u1680" +
	"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a" +
	"\u2028\u2029\u202f\u205f\u3000"

// markNotesLeftOut sets NoteLeftOut on the loaded days that have a note. scope
// is the read's own owner and date filter.
func markNotesLeftOut(scope *gorm.DB, logs []models.DailyLog) error {
	if len(logs) == 0 {
		return nil
	}
	var ids []uint
	if err := scope.Where("TRIM(notes, ?) <> ''", noteBlanks).Pluck("id", &ids).Error; err != nil {
		return err
	}
	noted := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		noted[id] = struct{}{}
	}
	for index := range logs {
		_, logs[index].NoteLeftOut = noted[logs[index].ID]
	}
	return nil
}

// EarliestDateByUser returns the owner's oldest stored day; found is false when
// the owner has no entries. A zero userID is refused like a zero-owner write:
// it bounds the owner's calendar, and an unscoped answer must not stand in for it.
func (repo *DailyLogRepository) EarliestDateByUser(ctx context.Context, userID uint) (time.Time, bool, error) {
	if userID == 0 {
		return time.Time{}, false, ErrDailyLogOwnerRequired
	}
	logs := make([]models.DailyLog, 0, 1)
	if err := repo.database.WithContext(ctx).
		Select("date").
		Where("user_id = ?", userID).
		Order("date ASC").
		Limit(1).
		Find(&logs).Error; err != nil {
		return time.Time{}, false, err
	}
	if len(logs) == 0 {
		return time.Time{}, false, nil
	}
	return logs[0].Date, true, nil
}

// markSpottingSymptom resolves, once per read, which of the owner's loaded days
// carry the built-in Spotting symptom, and sets the read-time flag the cycle
// boundary rule consumes. A symptom is a per-owner catalog row (and an archived
// one still labels past days), so the lookup is scoped to the owner and skipped
// when no loaded day names any symptom at all.
func (repo *DailyLogRepository) markSpottingSymptom(ctx context.Context, userID uint, logs []models.DailyLog) error {
	anySymptom := false
	for index := range logs {
		if len(logs[index].SymptomIDs) > 0 {
			anySymptom = true
			break
		}
	}
	if !anySymptom {
		return nil
	}

	var ids []uint
	if err := repo.database.WithContext(ctx).
		Model(&models.SymptomType{}).
		Where("user_id = ? AND is_builtin = ? AND lower(name) = ?", userID, true, "spotting").
		Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	spotting := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		spotting[id] = struct{}{}
	}
	for index := range logs {
		for _, id := range logs[index].SymptomIDs {
			if _, ok := spotting[id]; ok {
				logs[index].HasSpottingSymptom = true
				break
			}
		}
	}
	return nil
}

// ListByUserRange returns the owner's days from fromStart up to toEnd, oldest
// first; a nil bound is open. The range may span the whole history, so a day
// comes without the text of its note, which can take most of the memory: Notes
// is empty and NoteLeftOut says there is one. ListByUserDayRange and
// FindByUserAndDayRange read the text.
//
// Outside a transaction the read waits for the request's turn (historygate).
// Inside one it does not: the transaction holds locks the turn's holder may be
// waiting for, and its owner-row lock already admits one per account.
func (repo *DailyLogRepository) ListByUserRange(ctx context.Context, userID uint, fromStart *time.Time, toEnd *time.Time) ([]models.DailyLog, error) {
	if userID == 0 {
		return nil, ErrDailyLogOwnerRequired
	}
	if !repo.inTransaction {
		if err := historygate.Hold(ctx, userID); err != nil {
			return nil, err
		}
	}
	scope := func() *gorm.DB {
		query := repo.database.WithContext(ctx).Model(&models.DailyLog{}).Where("user_id = ?", userID)
		if fromStart != nil {
			query = query.Where("date >= ?", *fromStart)
		}
		if toEnd != nil {
			query = query.Where("date < ?", *toEnd)
		}
		return query
	}

	logs := make([]models.DailyLog, 0)
	if err := scope().Omit("notes").Order("date ASC, id ASC").Find(&logs).Error; err != nil {
		return nil, err
	}
	if err := markNotesLeftOut(scope(), logs); err != nil {
		return nil, err
	}
	if err := repo.markSpottingSymptom(ctx, userID, logs); err != nil {
		return nil, err
	}
	return logs, nil
}

func (repo *DailyLogRepository) ListByUserDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) ([]models.DailyLog, error) {
	if userID == 0 {
		return nil, ErrDailyLogOwnerRequired
	}
	logs := make([]models.DailyLog, 0)
	if err := repo.database.WithContext(ctx).
		Where("user_id = ? AND date >= ? AND date < ?", userID, dayStart, dayEnd).
		Order("date DESC, id DESC").
		Find(&logs).Error; err != nil {
		return nil, err
	}
	return logs, nil
}

func (repo *DailyLogRepository) FindByUserAndDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) (models.DailyLog, bool, error) {
	return findDailyLogInDayRange(repo.database.WithContext(ctx), userID, dayStart, dayEnd)
}

// FindByUserAndDayRangeForUpdate is FindByUserAndDayRange for a write that
// merges onto the row it reads: on PostgreSQL the read is SELECT … FOR UPDATE,
// so a concurrent transaction merging onto the same day waits for this one to
// commit and then reads the row it left, instead of both merging onto the same
// old row and the later commit erasing the earlier one's fields. It locks only
// inside a transaction (WithinTransaction).
//
// SQLite has no row lock and the dialect drops the clause; it needs none,
// because its write transactions open with BEGIN IMMEDIATE (`_txlock=immediate`,
// sqlite.go), so a second writer cannot begin its read until the first commits.
//
// A day with no row locks nothing. Two first writes of the same day then both
// insert, and the unique (user_id, date) index refuses the later one — Create
// reports that as a UniqueConstraintError, which the caller answers by
// re-running its transaction to read and merge onto the row that won.
func (repo *DailyLogRepository) FindByUserAndDayRangeForUpdate(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) (models.DailyLog, bool, error) {
	return findDailyLogInDayRange(repo.database.WithContext(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}), userID, dayStart, dayEnd)
}

func findDailyLogInDayRange(query *gorm.DB, userID uint, dayStart time.Time, dayEnd time.Time) (models.DailyLog, bool, error) {
	if userID == 0 {
		return models.DailyLog{}, false, ErrDailyLogOwnerRequired
	}
	entry := models.DailyLog{}
	result := query.
		Select(
			"id",
			"user_id",
			"date",
			"is_period",
			"cycle_start",
			"is_uncertain",
			"flow",
			"mood",
			"sex_activity",
			"bbt",
			"bbt_excluded",
			"bbt_time_minutes",
			"bbt_site",
			"new_thermometer",
			"cervical_mucus",
			"mucus_sensation",
			"mucus_appearance",
			"pregnancy_test",
			"lh_test",
			"cycle_factor_keys",
			"symptom_ids",
			"notes",
			"auto_filled",
			"created_at",
			"updated_at",
		).
		Where("user_id = ? AND date >= ? AND date < ?", userID, dayStart, dayEnd).
		Order("date DESC, id DESC").
		Limit(1).
		Find(&entry)
	if result.Error != nil {
		return models.DailyLog{}, false, result.Error
	}
	if result.RowsAffected == 0 {
		return models.DailyLog{}, false, nil
	}
	return entry, true, nil
}

// Create inserts a new day row. A zero entry.UserID is refused rather than
// written: an owner-scoped read or the account-erasure sweep can never
// address a row with no owner, so it would sit unreachable forever instead of
// failing loudly at write time.
//
// A refusal by the unique (user_id, date) index — the day was created by a
// concurrent write after this one read it as absent — is a
// UniqueConstraintError, so a merging writer can tell it from a failed write
// and retry onto the row that exists now.
//
// At the account's day limit it refuses with models.ErrStoredDayLimit. The
// limit holds against concurrent writes only inside a transaction, where every
// day write runs.
func (repo *DailyLogRepository) Create(ctx context.Context, entry *models.DailyLog) error {
	if err := requireRoomForDays(repo.database.WithContext(ctx), entry.UserID, 1); err != nil {
		return err
	}
	return classifyUniqueConstraintError(repo.database.WithContext(ctx).Create(entry).Error, "daily_logs(user_id, date)")
}

// importDayInsertBatchSize bounds how many day rows go into a single INSERT.
// CreateInBatches chunks the slice so a large import (up to MaxImportEntries)
// never exceeds the driver's per-statement bound-parameter limit (SQLite's
// SQLITE_MAX_VARIABLE_NUMBER, Postgres' 65535): ~18 columns × 500 rows stays
// well under both.
const importDayInsertBatchSize = 500

// CreateBatch inserts multiple day rows, chunked into statements of
// importDayInsertBatchSize. The JSON import path uses it to write all new days
// at once instead of one INSERT per day. Per-row hooks (BeforeSave) still run,
// so stored dates are normalized to UTC-midnight exactly as with single Create.
// CreateBatch refuses the whole batch when any entry carries a zero UserID,
// for the same reason as Create: a zero-owner row would be unreachable by
// every owner-scoped read and by account erasure. A batch that would take an
// account past the day limit is refused whole too (see Create).
func (repo *DailyLogRepository) CreateBatch(ctx context.Context, entries []models.DailyLog) error {
	if len(entries) == 0 {
		return nil
	}
	adding := make(map[uint]int, 1)
	for _, entry := range entries {
		if entry.UserID == 0 {
			return ErrDailyLogOwnerRequired
		}
		adding[entry.UserID]++
	}
	for userID, days := range adding {
		if err := requireRoomForDays(repo.database.WithContext(ctx), userID, days); err != nil {
			return err
		}
	}
	return repo.database.WithContext(ctx).CreateInBatches(&entries, importDayInsertBatchSize).Error
}

// Save persists a full update of an already-owned row. Like the read/delete
// methods it is scoped by user_id: the update can only touch a row whose
// user_id matches the entry's own UserID, so a mutated entry.UserID can never
// silently reassign or overwrite another owner's row (defense-in-depth for the
// household multi-owner boundary). Every caller sources entry from a
// user-scoped read first, so a legitimate write always matches its row.
//
// Model(...).Select("*").Updates mirrors gorm.Save's "update all fields
// including zero values" semantics while deliberately omitting Save's
// upsert-on-zero-rows-affected fallback: under the guard a cross-owner attempt
// matches zero rows, and that fallback would otherwise re-create/overwrite the
// row by primary key and defeat the scope.
//
// An entry whose note text was left out by a history read is refused: writing
// it back would erase the note.
//
// A saved row's UpdatedAt is always later than its CreatedAt: a restore tells a
// row written once from a day a person saved by the two being equal. The clock
// alone does not keep them apart, since on Windows it moves in steps of half a
// millisecond or more. A microsecond is the finest step PostgreSQL stores.
func (repo *DailyLogRepository) Save(ctx context.Context, entry *models.DailyLog) error {
	if entry.UserID == 0 {
		return ErrDailyLogOwnerRequired
	}
	if entry.NoteLeftOut {
		return errNoteLeftOut
	}
	savedAt := repo.database.NowFunc()
	if earliest := entry.CreatedAt.Add(time.Microsecond); savedAt.Before(earliest) {
		savedAt = earliest
	}
	return repo.database.WithContext(ctx).
		Session(&gorm.Session{NowFunc: func() time.Time { return savedAt }}).
		Model(entry).
		Where("user_id = ?", entry.UserID).
		Select("*").
		Updates(entry).Error
}

func (repo *DailyLogRepository) DeleteByUserAndDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) error {
	if userID == 0 {
		return ErrDailyLogOwnerRequired
	}
	return repo.database.WithContext(ctx).Where("user_id = ? AND date >= ? AND date < ?", userID, dayStart, dayEnd).Delete(&models.DailyLog{}).Error
}

// ClearLastPeriodStartOn clears users.last_period_start for userID when it
// falls on the calendar day starting at dayStart (a canonical UTC midnight),
// and leaves it alone otherwise. It runs on this repository's handle, so inside
// WithinTransaction it commits or rolls back with the day write that un-marked
// the day. A zero userID is refused, never a reason to skip the scope.
func (repo *DailyLogRepository) ClearLastPeriodStartOn(ctx context.Context, userID uint, dayStart time.Time) error {
	query, err := scopedUserUpdateTx(repo.database.WithContext(ctx), userID)
	if err != nil {
		return err
	}
	return query.
		Where("last_period_start >= ? AND last_period_start < ?", dayStart, dayStart.AddDate(0, 0, 1)).
		Update("last_period_start", nil).Error
}

// MoveLastPeriodStartOn sets users.last_period_start for userID to the day
// starting at toDay when it currently falls on the calendar day starting at
// fromDay (canonical UTC midnights), and leaves it alone otherwise. It runs on
// this repository's handle, so inside WithinTransaction it commits with the
// manual cycle-start replace that moved the mark. A zero userID is refused.
func (repo *DailyLogRepository) MoveLastPeriodStartOn(ctx context.Context, userID uint, fromDay time.Time, toDay time.Time) error {
	query, err := scopedUserUpdateTx(repo.database.WithContext(ctx), userID)
	if err != nil {
		return err
	}
	return query.
		Where("last_period_start >= ? AND last_period_start < ?", fromDay, fromDay.AddDate(0, 0, 1)).
		Update("last_period_start", toDay).Error
}

// LoadLastPeriodStartForUpdate reads users.last_period_start for userID on this
// repository's handle, so inside WithinTransaction a day write that derives a
// row-less day's period tick from the stored onboarding start reads the start
// its own transaction commits beside. On PostgreSQL the read is SELECT … FOR
// UPDATE: a concurrent Settings write of the start waits for the day write, or
// the day write waits for it and reads what it left. SQLite drops the clause
// and needs none (BEGIN IMMEDIATE serializes writers). A zero userID is
// refused, never a reason to skip the scope.
func (repo *DailyLogRepository) LoadLastPeriodStartForUpdate(ctx context.Context, userID uint) (*time.Time, error) {
	if userID == 0 {
		return nil, errors.New("user id is required")
	}
	var user models.User
	if err := repo.database.WithContext(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Select("id", "last_period_start").
		Where("id = ?", userID).
		First(&user).Error; err != nil {
		return nil, err
	}
	return user.LastPeriodStart, nil
}

// LoadSettingsByID is UserRepository.LoadSettingsByID on this repository's
// handle: inside WithinTransaction it reads on the transaction's own connection,
// never a second one from the pool.
func (repo *DailyLogRepository) LoadSettingsByID(ctx context.Context, userID uint) (models.User, error) {
	return (&UserRepository{database: repo.database}).LoadSettingsByID(ctx, userID)
}

// RequireOwnerSessionVersionForUpdate locks the owner row on this repository's
// handle and refuses with models.ErrAuthSessionVersionChanged unless its
// auth_session_version is sessionVersion, the version the request's session
// carries. Run first inside WithinTransaction, it orders the transaction's
// writes against clear-data, which locks the same row FOR UPDATE and bumps the
// version: a write whose session the wipe revoked finds the bumped version and
// writes nothing, so no row it would have written outlives the wipe. On
// PostgreSQL the read is SELECT … FOR UPDATE; SQLite drops the clause and needs
// none (BEGIN IMMEDIATE serializes writers). A zero userID, a version below 1
// and a missing owner row are refusals, never a reason to skip the comparison.
func (repo *DailyLogRepository) RequireOwnerSessionVersionForUpdate(ctx context.Context, userID uint, sessionVersion int) error {
	return requireOwnerSessionVersionForUpdate(ctx, repo.database, userID, sessionVersion)
}

// requireOwnerSessionVersionForUpdate is RequireOwnerSessionVersionForUpdate on
// any transaction handle. With the owner row locked it also refuses a requester
// whose own session was ended (requireLiveRequestSessionTx).
func requireOwnerSessionVersionForUpdate(ctx context.Context, database *gorm.DB, userID uint, sessionVersion int) error {
	if userID == 0 {
		return errors.New("user id is required")
	}
	if sessionVersion < 1 {
		return models.ErrAuthSessionVersionChanged
	}
	var owner models.User
	err := database.WithContext(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Select("id", "auth_session_version").
		Where("id = ?", userID).
		First(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.ErrAuthSessionVersionChanged
	}
	if err != nil {
		return err
	}
	stored := owner.AuthSessionVersion
	if stored < 1 {
		stored = 1
	}
	if stored != sessionVersion {
		return models.ErrAuthSessionVersionChanged
	}
	return requireLiveRequestSessionTx(ctx, database, userID)
}

// RestoreLastPeriodStartIfUnset sets users.last_period_start for userID to day
// only while it is unset, on this repository's handle, so inside
// WithinTransaction it commits under the transaction's owner-session check. A
// zero userID is refused.
func (repo *DailyLogRepository) RestoreLastPeriodStartIfUnset(ctx context.Context, userID uint, day time.Time) error {
	query, err := scopedUserUpdateTx(repo.database.WithContext(ctx), userID)
	if err != nil {
		return err
	}
	return query.Where("last_period_start IS NULL").Update("last_period_start", day).Error
}

// UpdateLutealPhase writes the owner's derived users.luteal_phase cache on this
// repository's handle, so inside WithinTransaction it commits under the
// transaction's owner-session check. A zero userID is refused.
func (repo *DailyLogRepository) UpdateLutealPhase(ctx context.Context, userID uint, lutealPhase int) error {
	query, err := scopedUserUpdateTx(repo.database.WithContext(ctx), userID)
	if err != nil {
		return err
	}
	return query.Update("luteal_phase", lutealPhase).Error
}

// SetLongPeriodWarningCycleStart records the cycle whose long-period warning
// the owner acknowledged, on this repository's handle (see UpdateLutealPhase).
// A zero userID is refused.
func (repo *DailyLogRepository) SetLongPeriodWarningCycleStart(ctx context.Context, userID uint, cycleStart time.Time) error {
	query, err := scopedUserUpdateTx(repo.database.WithContext(ctx), userID)
	if err != nil {
		return err
	}
	return query.Update("long_period_warning_cycle_start", cycleStart).Error
}

// MarkPeriodTipShown records that the owner was shown the period tip, on this
// repository's handle (see UpdateLutealPhase). A zero userID is refused.
func (repo *DailyLogRepository) MarkPeriodTipShown(ctx context.Context, userID uint) error {
	query, err := scopedUserUpdateTx(repo.database.WithContext(ctx), userID)
	if err != nil {
		return err
	}
	return query.Update("shown_period_tip", true).Error
}

// SymptomRepository is a symptom repository on this repository's handle: inside
// WithinTransaction its writes commit or roll back with the transaction.
func (repo *DailyLogRepository) SymptomRepository() *SymptomRepository {
	return NewSymptomRepository(repo.database)
}

// ListSymptoms reads the owner's symptoms on this repository's handle, inside
// WithinTransaction on the transaction's own connection.
func (repo *DailyLogRepository) ListSymptoms(ctx context.Context, userID uint) ([]models.SymptomType, error) {
	return repo.SymptomRepository().ListByUser(ctx, userID)
}

// UpdateSymptomIDs updates only the symptom_ids column, scoped by user_id so the
// write can only touch a row whose user_id matches the entry's own UserID
// (defense-in-depth, mirroring Save and the read/delete methods).
func (repo *DailyLogRepository) UpdateSymptomIDs(ctx context.Context, entry *models.DailyLog) error {
	if entry.UserID == 0 {
		return ErrDailyLogOwnerRequired
	}
	return repo.database.WithContext(ctx).Model(entry).Where("user_id = ?", entry.UserID).Select("symptom_ids").Updates(entry).Error
}

// WithinTransaction runs fn against a transaction-scoped repository bound to a
// single DB transaction. The provided repository must be used for all reads and
// writes inside fn so they commit or roll back atomically.
//
// The transaction is retried a bounded number of times on SQLITE_BUSY (see
// busyRetryAttempts); each retry runs fn again against a fresh transaction, so
// fn must be idempotent with respect to its own reads (the day upsert is: it
// re-reads before writing). Non-BUSY errors return immediately. Under a context
// with a deadline the deadline bounds the retries instead of the count, so a
// request that never got the lock ends as timed out, not as a failed write.
//
// The SQLite write turn is taken here, over all attempts, because transactOnce
// runs on a connection of its own, past the pool that hands turns out.
//
// The transaction is readCommitted: a write that waited for the owner's row must
// count the days and symptoms the one before it stored.
// Regression: TestTwoWritesAtOnceNeverPassAnOwnersLimit.
func (repo *DailyLogRepository) WithinTransaction(ctx context.Context, fn func(*DailyLogRepository) error) error {
	if turn := sqliteWriteTurnOf(repo.database); turn != nil {
		release, err := turn.take(ctx)
		if err != nil {
			return err
		}
		defer release()
	}
	_, bounded := ctx.Deadline()
	var err error
	for attempt := 0; bounded || attempt < busyRetryAttempts; attempt++ {
		err = repo.transactOnce(ctx, fn)
		if !isSQLiteBusy(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(busyRetryBackoff * time.Duration(attempt+1)):
		}
	}
	return err
}

// transactOnce runs one transaction on one connection. SQLite keeps a
// transaction open when its COMMIT fails, and the pool would hand that
// connection on with the database's write lock still held: it is rolled back
// first.
func (repo *DailyLogRepository) transactOnce(ctx context.Context, fn func(*DailyLogRepository) error) error {
	return repo.database.WithContext(ctx).Connection(func(pinned *gorm.DB) error {
		connection := pinned.Session(&gorm.Session{NewDB: true})
		committing := false
		err := connection.Transaction(func(tx *gorm.DB) error {
			err := fn(&DailyLogRepository{database: tx, inTransaction: true})
			committing = err == nil
			return err
		}, readCommitted)
		if err != nil && committing {
			_ = connection.WithContext(context.WithoutCancel(ctx)).Exec("ROLLBACK").Error
		}
		return err
	})
}
