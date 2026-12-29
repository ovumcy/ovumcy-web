package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var (
	ErrDayEntryLoadFailed     = errors.New("load day entry failed")
	ErrDayEntryCreateFailed   = errors.New("create day entry failed")
	ErrDayEntryUpdateFailed   = errors.New("update day entry failed")
	ErrDayAutoFillLoadFailed  = errors.New("load day autofill settings failed")
	ErrDayAutoFillCheckFailed = errors.New("check day autofill failed")
	ErrDayAutoFillApplyFailed = errors.New("apply day autofill failed")
	ErrDeleteDayFailed        = errors.New("delete day failed")
	ErrManualCycleStartFailed = errors.New("manual cycle start failed")
	// ErrStoredDayLimit refuses a new day of an account that already stores
	// models.MaxStoredDaysPerOwner. Days it already has stay editable.
	ErrStoredDayLimit = models.ErrStoredDayLimit
)

type DayEntryInput struct {
	IsPeriod        bool
	Flow            string
	Mood            int
	SexActivity     string
	BBT             *float64
	BBTExcluded     bool
	BBTTimeMinutes  *int
	BBTSite         string
	NewThermometer  bool
	CervicalMucus   string // derived from the pair (normalizeDayMucusInput); a write naming neither half is mapped from it
	MucusSensation  string
	MucusAppearance string
	PregnancyTest   string
	LHTest          string
	CycleFactorKeys []string
	Notes           string
	SymptomIDs      []uint
	// ConfirmCycleStart carries the owner's answer to the inline question the
	// day form asks next to the period toggle ("does a new cycle begin here?").
	// It is set only for an explicit yes: an untouched control writes nothing.
	// The write below re-checks the policy that raised the question, so an
	// answer for a day the question was never asked on marks nothing.
	ConfirmCycleStart bool
	// CycleStartAskedOnPage says that answer comes from a rendered page, which
	// reads an accepted save as a marked day: a yes that can no longer be carried
	// out then refuses the write (ErrCycleStartAnswerOutdated).
	CycleStartAskedOnPage bool
	// PeriodFromStoredStart says the form showed the period ticked only
	// because the date is the stored onboarding start and has no row
	// (withOnboardingStartTicked); the day forms post it as a hidden field next
	// to that tick. Saving such a form without the period is the owner
	// un-ticking the start, so the write withdraws it. Without the field a
	// write of a row-less day carries no answer about the period at all (a
	// mood-only JSON PUT), and the start stays. Form transport only: the JSON
	// body has no key for it.
	PeriodFromStoredStart bool
	PreserveSexActivity   bool
	PreserveBBT           bool
	// PreserveBBTDetails keeps the stored measurement details when the form
	// shows the temperature but not its details (the details setting is off).
	PreserveBBTDetails    bool
	PreserveCervicalMucus bool
	PreserveLHTest        bool
	PreserveCycleFactors  bool
	PreserveNotes         bool
}

type ManualCycleStartOptions struct {
	ReplaceExisting bool
	// ReplaceDates is the list the replace question named, as
	// CycleStartReplaceDates spells it; empty from a caller that names none.
	ReplaceDates string
	// ReplaceShown is CycleStartReplaceShown of the list the question named;
	// empty from a caller that rendered no page.
	ReplaceShown  string
	MarkUncertain bool
}

type DayLogRepository interface {
	ListByUser(ctx context.Context, userID uint) ([]models.DailyLog, error)
	ListByUserRange(ctx context.Context, userID uint, fromStart *time.Time, toEnd *time.Time) ([]models.DailyLog, error)
	ListByUserDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) ([]models.DailyLog, error)
	FindByUserAndDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) (models.DailyLog, bool, error)
	EarliestDateByUser(ctx context.Context, userID uint) (time.Time, bool, error)
	// FindByUserAndDayRangeForUpdate is the read a write merges onto: inside a
	// transaction it holds the row until commit, where the database has row
	// locks.
	FindByUserAndDayRangeForUpdate(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) (models.DailyLog, bool, error)
	Create(ctx context.Context, entry *models.DailyLog) error
	CreateBatch(ctx context.Context, entries []models.DailyLog) error
	Save(ctx context.Context, entry *models.DailyLog) error
	DeleteByUserAndDayRange(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time) error
}

// DayLogTxRunner executes fn against a transaction-scoped DayLogRepository so
// that all writes performed through the supplied repository commit or roll
// back atomically. Reads are also tx-scoped, so fn observes its own writes.
// Injected from the composition root; when nil the DayService falls back to a
// pass-through (non-atomic) execution, which is what unit tests with in-memory
// stubs rely on.
type DayLogTxRunner func(ctx context.Context, fn func(DayLogRepository) error) error

type DayUserRepository interface {
	LoadSettingsByID(ctx context.Context, userID uint) (models.User, error)
	UpdateByID(ctx context.Context, userID uint, updates map[string]any) error
}

type DayService struct {
	logs  DayLogRepository
	users DayUserRepository
	// lockedStart is the stored start a transaction-bound service read and
	// locked first (lockedTxService); zero outside a transaction.
	lockedStart heldStoredStart
	runInTx     DayLogTxRunner
	// journal cuts the SQLite WAL after a day delete or a note clear commits;
	// nil (tests with stubs) skips the cut.
	journal ErasureJournal
	// gate and saves order the day saves of one page (orderedDayWrite); ordered
	// is the write a transaction-bound service runs.
	gate    ownerGate
	saves   savedForms
	ordered *orderedDayWrite
}

// ErasureJournal is the database's post-commit WAL cut (db.SQLiteJournal). It
// writes no row, so it sits outside the owner-scoped repositories.
type ErasureJournal interface {
	TruncateAfterErasure(ctx context.Context)
}

// BindErasureJournal wires the post-erasure WAL cut; the composition root
// always binds it.
func (service *DayService) BindErasureJournal(journal ErasureJournal) {
	service.journal = journal
}

// NewDayServiceWithTx wires a transaction runner so multi-step writes commit
// atomically. The composition root supplies runInTx; tests may omit it.
func NewDayServiceWithTx(logs DayLogRepository, users DayUserRepository, runInTx DayLogTxRunner) *DayService {
	return &DayService{
		logs:    logs,
		users:   users,
		runInTx: runInTx,
	}
}

// withinTransaction runs fn atomically under the owner-session check
// (withinOwnerSessionTransaction) when a runner is configured, otherwise it
// executes fn directly against the non-transactional repository.
func (service *DayService) withinTransaction(ctx context.Context, userID uint, fn func(DayLogRepository) error) error {
	if service.runInTx != nil {
		return withinOwnerSessionTransaction(ctx, service.runInTx, userID, fn)
	}
	if err := refuseUnboundOwnerSession(ctx); err != nil {
		return err
	}
	return fn(service.logs)
}

// FetchLogsForUser returns the days of a range without the text of their notes
// (models.DailyLog.NoteLeftOut).
func (service *DayService) FetchLogsForUser(ctx context.Context, userID uint, from time.Time, to time.Time, location *time.Location) ([]models.DailyLog, error) {
	fromStart, _ := DayRange(from, location)
	_, toEnd := DayRange(to, location)
	return service.logs.ListByUserRange(ctx, userID, &fromStart, &toEnd)
}

// FetchLogsForOptionalRange returns the days of a range, oldest first, notes
// included. It is for a range the caller has bounded (dayParts): a whole
// history with its notes can outgrow the server's memory.
func (service *DayService) FetchLogsForOptionalRange(ctx context.Context, userID uint, from *time.Time, to *time.Time, location *time.Location) ([]models.DailyLog, error) {
	start := time.Date(1, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)
	if from != nil {
		start, _ = DayRange(*from, location)
	}
	if to != nil {
		_, end = DayRange(*to, location)
	}
	logs, err := service.logs.ListByUserDayRange(ctx, userID, start, end)
	if err != nil {
		return nil, err
	}
	slices.Reverse(logs)
	return logs, nil
}

// FetchAllLogsForUser returns the whole history without the text of the notes
// (models.DailyLog.NoteLeftOut).
func (service *DayService) FetchAllLogsForUser(ctx context.Context, userID uint) ([]models.DailyLog, error) {
	return service.logs.ListByUser(ctx, userID)
}

// EarliestLogDayForUser returns the owner's oldest stored day as a UTC-midnight
// calendar day, or the zero time when the owner has no entries.
func (service *DayService) EarliestLogDayForUser(ctx context.Context, userID uint) (time.Time, error) {
	day, found, err := service.logs.EarliestDateByUser(ctx, userID)
	if err != nil || !found {
		return time.Time{}, err
	}
	return CalendarDay(day, time.UTC), nil
}

func (service *DayService) FetchLogByDate(ctx context.Context, userID uint, day time.Time, location *time.Location) (models.DailyLog, error) {
	return fetchLogByDate(ctx, service.logs.FindByUserAndDayRange, userID, day, location)
}

// fetchLogByDateForUpdate is FetchLogByDate through the locking read, for a
// write that saves the row it returns or builds its values from it: the row
// it writes back is then the row it read, not one a concurrent write of the
// same day has since replaced.
func (service *DayService) fetchLogByDateForUpdate(ctx context.Context, userID uint, day time.Time, location *time.Location) (models.DailyLog, error) {
	return fetchLogByDate(ctx, service.logs.FindByUserAndDayRangeForUpdate, userID, day, location)
}

func fetchLogByDate(ctx context.Context, find func(context.Context, uint, time.Time, time.Time) (models.DailyLog, bool, error), userID uint, day time.Time, location *time.Location) (models.DailyLog, error) {
	dayStart, dayEnd := DayRange(day, location)
	entry, found, err := find(ctx, userID, dayStart, dayEnd)
	if err != nil {
		return models.DailyLog{}, err
	}
	if !found {
		return models.DailyLog{
			UserID:          userID,
			Date:            dayStart,
			Flow:            models.FlowNone,
			Mood:            0,
			SexActivity:     models.SexActivityNone,
			CervicalMucus:   models.CervicalMucusNone,
			MucusSensation:  models.MucusSensationNone,
			MucusAppearance: models.MucusAppearanceNone,
			PregnancyTest:   models.PregnancyTestNone,
			LHTest:          models.LHTestNone,
			CycleFactorKeys: []string{},
			SymptomIDs:      []uint{},
		}, nil
	}
	entry.SexActivity = NormalizeDaySexActivity(entry.SexActivity)
	entry.MucusSensation, entry.MucusAppearance = storedDayMucus(entry)
	entry.CervicalMucus = DeriveCervicalMucus(entry.MucusSensation, entry.MucusAppearance)
	entry.PregnancyTest = NormalizeDayPregnancyTest(entry.PregnancyTest)
	entry.LHTest = NormalizeDayLHTest(entry.LHTest)
	entry.CycleFactorKeys, _ = NormalizeDayCycleFactorKeys(entry.CycleFactorKeys)
	if !IsValidDayBBT(entry.BBT) {
		entry.BBT = nil
	}
	entry.BBTExcluded = normalizeDayBBTExcluded(entry.BBT, entry.BBTExcluded)
	details := normalizeDayBBTDetails(entry.BBT, storedDayBBTDetails(entry))
	entry.BBTTimeMinutes, entry.BBTSite, entry.NewThermometer = details.TimeMinutes, details.Site, details.NewThermometer
	return entry, nil
}

func (service *DayService) DayHasDataForDate(ctx context.Context, userID uint, day time.Time, location *time.Location) (bool, error) {
	dayStart, dayEnd := DayRange(day, location)
	entries, err := service.logs.ListByUserDayRange(ctx, userID, dayStart, dayEnd)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if DayHasData(entry) {
			return true, nil
		}
	}
	return false, nil
}

// UpsertDayEntry writes one owner's day. Its precondition is that callers
// normalise the payload through NormalizeDayEntryInput first: only the update
// branch merges anything (mergePreservedDayEntryInput), while the create branch
// writes the fields exactly as given and applies no preservation of its own.
// It returns the saved entry and the period mark and flow the day carried
// before the write (the zero value when the day did not exist), so the
// auto-fill side effects can read the anchor's prior state.
// Both branches first hold the write to the observation bound
// (validateDayObservationDate) against the row they locked, at now.
func (service *DayService) UpsertDayEntry(ctx context.Context, userID uint, dayStart time.Time, payload DayEntryInput, now time.Time, location *time.Location) (models.DailyLog, priorDayState, error) {
	// Defensive normalization: collapse any time-of-day or non-UTC offset on
	// the incoming dayStart back to canonical UTC-midnight. The intended
	// contract is "caller already invoked DayRange and is passing canonical
	// UTC-midnight", but if a future caller passes time.Now() or a
	// location-local midnight, the window below would silently drift and
	// re-introduce issue #64 — second upsert misses the existing row and the
	// follow-up Create collides with uidx_user_date. Cheaper to normalize
	// than to debug a regression.
	if !dayStart.IsZero() {
		year, month, day := dayStart.UTC().Date()
		dayStart = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	dayRangeStart := dayStart
	dayRangeEnd := dayStart.AddDate(0, 0, 1)
	// The locking read: the update below writes back every column of the row
	// it read — the preserved hidden fields, cycle_start and is_uncertain
	// included — so a plain read would let it revert a concurrent write of the
	// same day that committed after this read.
	entry, found, err := service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayRangeStart, dayRangeEnd)
	if err != nil {
		return models.DailyLog{}, priorDayState{}, ErrDayEntryLoadFailed
	}
	if !found {
		entry = models.DailyLog{}
	}
	if err := validateDayObservationDate(entry, payload, dayStart, now, location); err != nil {
		return models.DailyLog{}, priorDayState{}, err
	}

	if found {
		previous := priorDayState{IsPeriod: entry.IsPeriod, Flow: entry.Flow, Found: true, Notes: entry.Notes, AutoFilled: entry.AutoFilled, CycleStart: entry.CycleStart, CreatedAt: entry.CreatedAt}
		payload = mergePreservedDayEntryInput(entry, payload)
		entry.IsPeriod = payload.IsPeriod
		if !payload.IsPeriod {
			entry.CycleStart = false
			entry.IsUncertain = false
		}
		entry.Flow = payload.Flow
		entry.Mood = payload.Mood
		entry.SexActivity = payload.SexActivity
		entry.BBT = payload.BBT
		entry.BBTExcluded = payload.BBTExcluded
		entry.BBTTimeMinutes = payload.BBTTimeMinutes
		entry.BBTSite = payload.BBTSite
		entry.NewThermometer = payload.NewThermometer
		entry.CervicalMucus = payload.CervicalMucus
		entry.MucusSensation = payload.MucusSensation
		entry.MucusAppearance = payload.MucusAppearance
		entry.PregnancyTest = payload.PregnancyTest
		entry.LHTest = payload.LHTest
		entry.CycleFactorKeys = payload.CycleFactorKeys
		entry.SymptomIDs = payload.SymptomIDs
		entry.Notes = payload.Notes
		takeOverFilledDay(&entry)
		if err := service.logs.Save(ctx, &entry); err != nil {
			return models.DailyLog{}, priorDayState{}, ErrDayEntryUpdateFailed
		}
		return entry, previous, nil
	}

	entry = models.DailyLog{
		UserID:          userID,
		Date:            dayStart,
		IsPeriod:        payload.IsPeriod,
		Flow:            payload.Flow,
		Mood:            payload.Mood,
		SexActivity:     payload.SexActivity,
		BBT:             payload.BBT,
		BBTExcluded:     payload.BBTExcluded,
		BBTTimeMinutes:  payload.BBTTimeMinutes,
		BBTSite:         payload.BBTSite,
		NewThermometer:  payload.NewThermometer,
		CervicalMucus:   payload.CervicalMucus,
		MucusSensation:  payload.MucusSensation,
		MucusAppearance: payload.MucusAppearance,
		PregnancyTest:   payload.PregnancyTest,
		LHTest:          payload.LHTest,
		CycleFactorKeys: payload.CycleFactorKeys,
		Notes:           payload.Notes,
		SymptomIDs:      payload.SymptomIDs,
		AutoFilled:      autoFilledMark(false),
	}
	if err := service.logs.Create(ctx, &entry); err != nil {
		var uniqueErr interface{ UniqueConstraint() string }
		if errors.As(err, &uniqueErr) {
			return models.DailyLog{}, priorDayState{}, errDayEntryCreatedConcurrently
		}
		if errors.Is(err, ErrStoredDayLimit) {
			return models.DailyLog{}, priorDayState{}, ErrStoredDayLimit
		}
		return models.DailyLog{}, priorDayState{}, ErrDayEntryCreateFailed
	}
	return entry, priorDayState{}, nil
}

// priorDayState is the part of a day the auto-fill side effects read from
// before the write: whether it was a period day and the flow it carried.
// Found reports whether the day had a row at all.
type priorDayState struct {
	IsPeriod bool
	Flow     string
	Found    bool
	Notes    string
	// AutoFilled, CycleStart and CreatedAt say whose the row was and when it
	// appeared, what taking its tick back judges the days around it by.
	AutoFilled *bool
	CycleStart bool
	CreatedAt  time.Time
}

// periodRow is the day's row as it stood before the write, for the walk that
// takes a tick back.
func (previous priorDayState) periodRow() models.DailyLog {
	return models.DailyLog{IsPeriod: previous.IsPeriod, Flow: previous.Flow, AutoFilled: previous.AutoFilled, CycleStart: previous.CycleStart, CreatedAt: previous.CreatedAt}
}

// errDayEntryCreatedConcurrently is the create failure in which the day had no
// row when this write read it and a concurrent write inserted one before this
// insert: the unique (user_id, date) index refused it. It is still
// ErrDayEntryCreateFailed to every caller that does not retry; the partial
// write retries it once, onto the row that won.
var errDayEntryCreatedConcurrently = fmt.Errorf("%w: the day was created by a concurrent write", ErrDayEntryCreateFailed)

func mergePreservedDayEntryInput(existing models.DailyLog, payload DayEntryInput) DayEntryInput {
	if payload.PreserveSexActivity {
		payload.SexActivity = NormalizeDaySexActivity(existing.SexActivity)
	}
	if payload.PreserveBBT {
		if IsValidDayBBT(existing.BBT) {
			payload.BBT = existing.BBT
		} else {
			payload.BBT = nil
		}
		// The exclusion belongs to the reading: a form that does not show the
		// temperature does not speak for it either.
		payload.BBTExcluded = normalizeDayBBTExcluded(payload.BBT, existing.BBTExcluded)
	}
	// The details belong to the reading too, and a form that shows the
	// temperature without them (the details setting is off) does not speak for
	// them: both keep what is stored, beside whichever reading is saved.
	// Only the stored half is normalized here: details the payload carries
	// reach NormalizeDayEntryInput's validation as sent, so a malformed time
	// or site is refused rather than silently dropped, and its own
	// normalization keeps them only beside a reading.
	if payload.PreserveBBT || payload.PreserveBBTDetails {
		payload.setBBTDetails(normalizeDayBBTDetails(payload.BBT, storedDayBBTDetails(existing)))
	}
	if payload.PreserveCervicalMucus {
		payload.MucusSensation, payload.MucusAppearance = storedDayMucus(existing)
		payload.CervicalMucus = DeriveCervicalMucus(payload.MucusSensation, payload.MucusAppearance)
	}
	if payload.PreserveLHTest {
		payload.LHTest = NormalizeDayLHTest(existing.LHTest)
	}
	if payload.PreserveCycleFactors {
		normalized, _ := NormalizeDayCycleFactorKeys(existing.CycleFactorKeys)
		payload.CycleFactorKeys = normalized
	}
	if payload.PreserveNotes {
		payload.Notes = TrimDayNotes(existing.Notes)
	}
	return payload
}

// DayEntryFields names the day fields one partial write states. A field it
// does not name is not that write's subject: PatchDayEntryWithAutoFillAt keeps
// its stored value, so an absent field never clears anything.
//
// The cycle-start flag is deliberately not a member. It is not a value a
// write states but a consequence of the stored period flag (a day that stops
// being a period day stops being a cycle start) or of an explicit mark, so a
// partial write that leaves is_period alone leaves cycle_start alone too.
type DayEntryFields struct {
	IsPeriod        bool
	Flow            bool
	Mood            bool
	SexActivity     bool
	BBT             bool
	BBTExcluded     bool
	BBTTime         bool
	BBTSite         bool
	NewThermometer  bool
	CervicalMucus   bool // the one-field key; named without either half it states the whole pair
	MucusSensation  bool
	MucusAppearance bool
	PregnancyTest   bool
	LHTest          bool
	CycleFactorKeys bool
	Notes           bool
	SymptomIDs      bool
}

// mergeDayEntryPatch builds the full day a partial write leaves behind: every
// field the write names takes the stated value, every other field the stored
// one. existing is the zero row when the day has none, so an absent field on a
// new day starts neutral. Stored values are carried in their normalized form,
// which keeps a legacy spelling already on disk from refusing a write that
// does not touch it; the stated values are validated afterwards exactly as a
// full write's are (NormalizeDayEntryInput), and the derived rules apply to
// the merged day — a stated is_period=false still clears flow and the cycle
// start, the same way a full write does.
//
// PeriodFromStoredStart is an answer about the period, so it travels only with
// a stated is_period. A partial write that leaves is_period out says nothing
// about the period — on a date without a row the merged day reads "no period"
// only because the zero row does — so it never withdraws the stored onboarding
// start, even when a form posts the hidden marker beside an unchecked box
// (which a partial write reads as "not stated", never as an un-tick).
func mergeDayEntryPatch(existing models.DailyLog, patch DayEntryInput, fields DayEntryFields) DayEntryInput {
	merged := patch
	if !fields.IsPeriod {
		merged.IsPeriod = existing.IsPeriod
		merged.PeriodFromStoredStart = false
	}
	if !fields.Flow {
		merged.Flow = NormalizeDayFlow(existing.Flow)
	}
	if !fields.Mood {
		merged.Mood = 0
		if IsValidDayMood(existing.Mood) {
			merged.Mood = existing.Mood
		}
	}
	if !fields.SexActivity {
		merged.SexActivity = NormalizeDaySexActivity(existing.SexActivity)
	}
	if !fields.BBT {
		merged.BBT = nil
		if IsValidDayBBT(existing.BBT) {
			merged.BBT = existing.BBT
		}
	}
	if !fields.BBTExcluded {
		merged.BBTExcluded = existing.BBTExcluded
	}
	// A merged day without a reading has nothing to exclude, whichever half
	// the flag came from.
	merged.BBTExcluded = normalizeDayBBTExcluded(merged.BBT, merged.BBTExcluded)
	if !fields.BBTTime {
		merged.BBTTimeMinutes = existing.BBTTimeMinutes
	}
	if !fields.BBTSite {
		merged.BBTSite = existing.BBTSite
	}
	if !fields.NewThermometer {
		merged.NewThermometer = existing.NewThermometer
	}
	// The details, like the exclusion, describe the merged reading.
	merged.setBBTDetails(normalizeDayBBTDetails(merged.BBT, merged.bbtDetails()))
	sensation, appearance := storedDayMucus(existing)
	if fields.CervicalMucus && !fields.MucusSensation && !fields.MucusAppearance {
		// The one-field key alone: its value is validated as sent by
		// NormalizeDayEntryInput, which maps it onto the pair. A value the
		// stored pair already derives to (an older client echoing what it
		// read) keeps the pair, so wet+creamy is not cut down to stretchy.
		if !IsValidDayCervicalMucus(patch.CervicalMucus) ||
			NormalizeDayCervicalMucus(patch.CervicalMucus) != DeriveCervicalMucus(sensation, appearance) {
			sensation, appearance = "", ""
		}
	} else {
		if fields.MucusSensation {
			sensation = patch.MucusSensation
		}
		if fields.MucusAppearance {
			appearance = patch.MucusAppearance
		}
		merged.CervicalMucus = DeriveCervicalMucus(sensation, appearance)
	}
	merged.MucusSensation, merged.MucusAppearance = sensation, appearance
	if !fields.PregnancyTest {
		merged.PregnancyTest = NormalizeDayPregnancyTest(existing.PregnancyTest)
	}
	if !fields.LHTest {
		merged.LHTest = NormalizeDayLHTest(existing.LHTest)
	}
	if !fields.CycleFactorKeys {
		merged.CycleFactorKeys, _ = NormalizeDayCycleFactorKeys(existing.CycleFactorKeys)
	}
	if !fields.Notes {
		merged.Notes = TrimDayNotes(existing.Notes)
	}
	if !fields.SymptomIDs {
		merged.SymptomIDs = append([]uint{}, existing.SymptomIDs...)
	}
	return merged
}

// ErrDayEntryConflict refuses a partial write that would replace a field
// another write changed after this writer read it: for a field the write names,
// the stored value is neither the value the writer based its edit on nor the
// value it writes. Nothing is written.
var ErrDayEntryConflict = errors.New("day entry changed concurrently")

// DayEntryBase is what a partial write based its edit on: for each field named
// in Fields, the value the writer saw stored when it made the edit (the value
// its page was rendered with, or what its last accepted save left). A field
// written without a base is written unconditionally, as before.
type DayEntryBase struct {
	Values DayEntryInput
	Fields DayEntryFields
	// Shown is what the page was shown (DayShown), nil for a caller without
	// one.
	Shown *PageDayShown
}

// dayField is one field a partial write can name: value is its content in one
// comparable spelling, same how two values compare when equality is not enough.
type dayField struct {
	name  string
	named func(DayEntryFields) bool
	value func(DayEntryInput) any
	same  func(a DayEntryInput, b DayEntryInput) bool
}

func (field dayField) equal(a DayEntryInput, b DayEntryInput) bool {
	if field.same != nil {
		return field.same(a, b)
	}
	return field.value(a) == field.value(b)
}

// dayFields is every member of DayEntryFields.
var dayFields = []dayField{
	{name: "is_period", named: func(f DayEntryFields) bool { return f.IsPeriod }, value: func(d DayEntryInput) any { return d.IsPeriod }},
	{name: "flow", named: func(f DayEntryFields) bool { return f.Flow }, value: func(d DayEntryInput) any { return d.Flow }},
	{name: "mood", named: func(f DayEntryFields) bool { return f.Mood }, value: func(d DayEntryInput) any { return d.Mood }},
	{name: "sex_activity", named: func(f DayEntryFields) bool { return f.SexActivity }, value: func(d DayEntryInput) any { return d.SexActivity }},
	{name: "bbt", named: func(f DayEntryFields) bool { return f.BBT }, value: func(d DayEntryInput) any {
		if reading := normalizeStoredDayBBT(d.BBT); reading != nil {
			return *reading
		}
		return nil
	}, same: func(a DayEntryInput, b DayEntryInput) bool { return sameStoredDayBBT(a.BBT, b.BBT) }},
	{name: "bbt_excluded", named: func(f DayEntryFields) bool { return f.BBTExcluded }, value: func(d DayEntryInput) any { return d.BBTExcluded }},
	{name: "bbt_time", named: func(f DayEntryFields) bool { return f.BBTTime }, value: func(d DayEntryInput) any {
		if d.BBTTimeMinutes != nil {
			return *d.BBTTimeMinutes
		}
		return nil
	}},
	{name: "bbt_site", named: func(f DayEntryFields) bool { return f.BBTSite }, value: func(d DayEntryInput) any { return d.BBTSite }},
	{name: "new_thermometer", named: func(f DayEntryFields) bool { return f.NewThermometer }, value: func(d DayEntryInput) any { return d.NewThermometer }},
	{name: "cervical_mucus", named: func(f DayEntryFields) bool { return f.CervicalMucus }, value: func(d DayEntryInput) any { return d.CervicalMucus }},
	{name: "mucus_sensation", named: func(f DayEntryFields) bool { return f.MucusSensation }, value: func(d DayEntryInput) any { return d.MucusSensation }},
	{name: "mucus_appearance", named: func(f DayEntryFields) bool { return f.MucusAppearance }, value: func(d DayEntryInput) any { return d.MucusAppearance }},
	{name: "pregnancy_test", named: func(f DayEntryFields) bool { return f.PregnancyTest }, value: func(d DayEntryInput) any { return d.PregnancyTest }},
	{name: "lh_test", named: func(f DayEntryFields) bool { return f.LHTest }, value: func(d DayEntryInput) any { return d.LHTest }},
	{name: "cycle_factor_keys", named: func(f DayEntryFields) bool { return f.CycleFactorKeys }, value: func(d DayEntryInput) any { return strings.Join(d.CycleFactorKeys, ",") }},
	{name: "notes", named: func(f DayEntryFields) bool { return f.Notes }, value: func(d DayEntryInput) any { return d.Notes }},
	// A selection is a set: the order a checkbox group posts its members in
	// says nothing about the day.
	{name: "symptom_ids", named: func(f DayEntryFields) bool { return f.SymptomIDs }, value: func(d DayEntryInput) any {
		ids := slices.Clone(d.SymptomIDs)
		slices.Sort(ids)
		return fmt.Sprint(slices.Compact(ids))
	}},
}

// dayEntryPatchConflicts reports whether written — the normalized day the
// patch leaves behind — would replace a field changed by another writer. Only
// a field the write names AND bases can conflict: a field it does not name is
// kept as stored (mergeDayEntryPatch), so it overwrites nothing. A field whose
// stored value already equals the written value is no conflict either, which
// keeps an idempotent re-send of a committed write from being refused. Stored
// and base values are compared in the normalized form a stored value is
// merged in, so a legacy spelling on disk or in the base is not a change.
func dayEntryPatchConflicts(existing models.DailyLog, written DayEntryInput, fields DayEntryFields, base DayEntryBase) bool {
	return dayEntryConflictsUnless(existing, written, fields, base, func(string, any) bool { return false })
}

// dayEntryConflictsUnless is dayEntryPatchConflicts for a write that knows of
// changes of its own page's: own reports whether a field's stored value is one.
func dayEntryConflictsUnless(existing models.DailyLog, written DayEntryInput, fields DayEntryFields, base DayEntryBase, own func(field string, stored any) bool) bool {
	stored := normalizedStoredDayEntry(existing)
	based := normalizedStoredDayEntry(dayLogFromEntryInput(base.Values))
	// A base names only the fields the write changed, so an exclusion's base
	// arrives without its reading; normalized against that absent reading it
	// would always read false and refuse every untick of a stored exclusion.
	based.BBTExcluded = base.Values.BBTExcluded
	// The measurement details are kept beside a reading by the same rule, so
	// their base is compared raw for the same reason.
	based.BBTTimeMinutes = base.Values.BBTTimeMinutes
	based.BBTSite = NormalizeDayBBTSite(base.Values.BBTSite)
	based.NewThermometer = base.Values.NewThermometer
	return slices.ContainsFunc(dayFields, func(field dayField) bool {
		return field.named(fields) && field.named(base.Fields) &&
			!field.equal(stored, based) && !field.equal(stored, written) && !own(field.name, field.value(stored))
	})
}

// normalizedStoredDayEntry is a stored day in the form a partial write merges
// it in: the merge of a write that names nothing.
func normalizedStoredDayEntry(log models.DailyLog) DayEntryInput {
	return mergeDayEntryPatch(log, DayEntryInput{}, DayEntryFields{})
}

// dayLogFromEntryInput carries a base's values into the stored shape, so the
// base is normalized by exactly the rules the stored row is.
func dayLogFromEntryInput(input DayEntryInput) models.DailyLog {
	return models.DailyLog{
		IsPeriod:        input.IsPeriod,
		Flow:            input.Flow,
		Mood:            input.Mood,
		SexActivity:     input.SexActivity,
		BBT:             input.BBT,
		BBTExcluded:     input.BBTExcluded,
		BBTTimeMinutes:  input.BBTTimeMinutes,
		BBTSite:         input.BBTSite,
		NewThermometer:  input.NewThermometer,
		CervicalMucus:   input.CervicalMucus,
		MucusSensation:  input.MucusSensation,
		MucusAppearance: input.MucusAppearance,
		PregnancyTest:   input.PregnancyTest,
		LHTest:          input.LHTest,
		CycleFactorKeys: input.CycleFactorKeys,
		Notes:           input.Notes,
		SymptomIDs:      input.SymptomIDs,
	}
}

// dayBBTBaseTolerance is how far a temperature the page rendered can sit from
// the stored value it shows. The day forms render two decimals in the
// account's unit (FormatDayBBTForInput), so a base read back off the page is
// off by up to half a display step: 0.005 °C, or about 0.0028 °C for a
// Fahrenheit account. The stored grid is finer than either.
const dayBBTBaseTolerance = 0.006

// sameStoredDayBBT compares two temperatures at the precision the page shows
// them: a value one rendering apart is the same reading, not a change made
// elsewhere.
func sameStoredDayBBT(a *float64, b *float64) bool {
	a, b = normalizeStoredDayBBT(a), normalizeStoredDayBBT(b)
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return math.Abs(*a-*b) < dayBBTBaseTolerance
}

func (service *DayService) UpsertDayEntryWithAutoFillAt(ctx context.Context, userID uint, day time.Time, payload DayEntryInput, now time.Time, location *time.Location) (models.DailyLog, error) {
	if location == nil {
		location = time.UTC
	}

	normalized, err := NormalizeDayEntryInput(payload)
	if err != nil {
		return models.DailyLog{}, err
	}

	dayStart, _ := DayRange(day, location)
	return service.writeDayEntryWithAutoFill(ctx, userID, dayStart, now, location, func(*DayService) (DayEntryInput, error) {
		return normalized, nil
	}, noteFullWrite(ctx, dayStart, &shownParts{}, location))
}

// noteFullWrite notes what a write of the whole day left. Its answer carries no
// fingerprint, so a write without a place among its page's has nothing to note.
func noteFullWrite(ctx context.Context, dayStart time.Time, held *shownParts, location *time.Location) func(*DayService) error {
	return func(txService *DayService) error {
		if txService.ordered.order.Page == "" {
			return nil
		}
		_, err := txService.noteLeft(ctx, dayStart, nil, DayEntryFields{}, *held, location)
		return err
	}
}

// UpsertShownDayEntryAt is UpsertDayEntryWithAutoFillAt for a full write made
// from a rendered form, which carries what that form was shown. The form posts
// the whole day, so over a day that changed since, it is refused with
// ErrDayEntryConflict unless it writes exactly what is stored.
func (service *DayService) UpsertShownDayEntryAt(ctx context.Context, userID uint, day time.Time, payload DayEntryInput, shown *PageDayShown, now time.Time, location *time.Location) (models.DailyLog, error) {
	if shown == nil || shown.Sent == "" {
		return service.UpsertDayEntryWithAutoFillAt(ctx, userID, day, payload, now, location)
	}
	if location == nil {
		location = time.UTC
	}

	normalized, err := NormalizeDayEntryInput(payload)
	if err != nil {
		return models.DailyLog{}, err
	}

	dayStart, dayEnd := DayRange(day, location)
	var held shownParts
	return service.writeDayEntryWithAutoFill(ctx, userID, dayStart, now, location, func(txService *DayService) (DayEntryInput, error) {
		existing, found, err := txService.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
		if err != nil {
			return DayEntryInput{}, ErrDayEntryLoadFailed
		}
		tickedFromStart := false
		if !found {
			start, loadErr := txService.storedStart(ctx, userID)
			if loadErr != nil {
				return DayEntryInput{}, ErrDayEntryLoadFailed // codecov:ignore -- the transaction read and locked the stored start before this
			}
			existing = models.DailyLog{}
			tickedFromStart = onboardingStartTicks(&models.User{LastPeriodStart: start}, dayStart, now, location)
		}
		if err := txService.refuseHiddenDayFields(ctx, userID, shown, existing); err != nil {
			return DayEntryInput{}, err
		}
		before, err := txService.dayShownNow(ctx, userID, dayStart, now, location)
		if err != nil {
			return DayEntryInput{}, err
		}
		sent := parseDayShown(shown.Sent)
		held = txService.ordered.shows(sent, before)
		written, err := NormalizeDayEntryInput(mergePreservedDayEntryInput(existing, payload))
		if err != nil {
			return DayEntryInput{}, err // codecov:ignore -- the payload normalized above, and a stored value merged into it was normalized when written
		}
		stored := dayShownFields(normalizedStoredDayEntry(existing))
		wasPeriod := existing.IsPeriod || tickedFromStart
		if !held.content &&
			ShownDigest(stored) != ShownDigest(dayShownFields(normalizedStoredDayEntry(dayLogFromEntryInput(written)))) {
			return DayEntryInput{}, ErrDayEntryConflict
		}
		if err := txService.refuseRenamedSymptoms(ctx, userID, shown, existing.SymptomIDs, written.SymptomIDs); err != nil {
			return DayEntryInput{}, err
		}
		if wasPeriod && !written.IsPeriod && !held.periodOff {
			shown.Next = DayShown{Content: sent.Content, PeriodOff: before.PeriodOff, Details: sent.Details, Delete: sent.Delete}.String()
			return DayEntryInput{}, ErrDayPeriodOffChanged
		}
		return normalized, nil
	}, noteFullWrite(ctx, dayStart, &held, location))
}

// PatchDayEntryWithAutoFillAt is the partial day write: only the fields named
// in fields change, and every other field keeps its stored value
// (mergeDayEntryPatch). The merge reads the stored row inside the same
// transaction as the write, so the day it merges onto is the day it replaces,
// and the per-field precondition on the stored values runs in that same step:
// a named field whose stored value moved off its base to a third value refuses
// the whole write with ErrDayEntryConflict (dayEntryPatchConflicts). What a
// save this write replaces left there is no such change (orderedDayWrite).
//
// A day without a row on the stored onboarding start is the period day the
// forms render ticked (withOnboardingStartTicked), so the merge and the
// precondition read it as one: a write that leaves is_period out keeps the
// tick the owner saw, and one that states is_period=false un-ticks the start.
func (service *DayService) PatchDayEntryWithAutoFillAt(ctx context.Context, userID uint, day time.Time, patch DayEntryInput, fields DayEntryFields, base DayEntryBase, now time.Time, location *time.Location) (models.DailyLog, error) {
	if location == nil {
		location = time.UTC
	}

	dayStart, dayEnd := DayRange(day, location)
	shown := base.Shown
	if shown != nil && shown.Sent == "" {
		shown = nil
	}
	// held: what the page showed of the day this write replaces. When that is
	// all of it, the page may hold the new fingerprint afterwards.
	var held shownParts
	var before DayEntryInput
	resolve := func(txService *DayService) (DayEntryInput, error) {
		// The locking read: a concurrent partial write of the same day waits
		// for this transaction and then merges onto the row it leaves, rather
		// than both merging onto one old row and the later commit erasing the
		// fields the earlier one stated. It comes after the transaction's
		// stored-start lock (lockStoredStart), so a concurrent write of this
		// same row-less day has committed its row before this read runs.
		existing, found, err := txService.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
		if err != nil {
			return DayEntryInput{}, ErrDayEntryLoadFailed
		}
		tickedFromStart := false
		if !found {
			// The stored start the transaction holds: a Settings withdrawal
			// committed before this write is the start it reads, never a
			// snapshot taken beside it.
			start, loadErr := txService.storedStart(ctx, userID)
			if loadErr != nil {
				return DayEntryInput{}, ErrDayEntryLoadFailed
			}
			existing = models.DailyLog{}
			tickedFromStart = onboardingStartTicks(&models.User{LastPeriodStart: start}, dayStart, now, location)
			existing.IsPeriod = tickedFromStart
		}
		if err := txService.refuseHiddenDayFields(ctx, userID, base.Shown, existing); err != nil {
			return DayEntryInput{}, err
		}
		before = normalizedStoredDayEntry(existing)
		written, err := NormalizeDayEntryInput(mergeDayEntryPatch(existing, patch, fields))
		if err != nil {
			return DayEntryInput{}, err
		}
		// Only a page write is refused for a dropped value: a caller with
		// neither a base nor what it was shown is served as sent.
		pageWrite := base.Fields != (DayEntryFields{}) || shown != nil
		if dayEntryConflictsUnless(existing, written, fields, base, txService.ordered.leftByReplaced) || (pageWrite && dayEntryDropsDependent(patch, written, fields)) {
			return DayEntryInput{}, ErrDayEntryConflict
		}
		if err := txService.refuseRenamedSymptoms(ctx, userID, base.Shown, existing.SymptomIDs, written.SymptomIDs); err != nil {
			return DayEntryInput{}, err
		}
		if shown != nil {
			current, err := txService.dayShownNow(ctx, userID, dayStart, now, location)
			if err != nil {
				return DayEntryInput{}, err
			}
			sent := parseDayShown(shown.Sent)
			held = txService.ordered.shows(sent, current)
			// The un-tick does only what its question named, and drops only the
			// mark the page showed.
			if existing.IsPeriod && !written.IsPeriod && !held.periodOff {
				shown.Next = DayShown{Content: sent.Content, PeriodOff: current.PeriodOff, Details: sent.Details, Delete: sent.Delete}.String()
				return DayEntryInput{}, ErrDayPeriodOffChanged
			}
			// Clearing the reading drops its details with it.
			if existing.BBT != nil && written.BBT == nil && !held.details {
				return DayEntryInput{}, ErrDayEntryConflict
			}
		}
		if tickedFromStart && fields.IsPeriod && !written.IsPeriod {
			written.PeriodFromStoredStart = true
		}
		return written, nil
	}
	// Inside the transaction, after the write: the fingerprint of exactly what
	// this write left.
	after := func(txService *DayService) error {
		next, err := txService.noteLeft(ctx, dayStart, &before, fields, held, location)
		if err == nil && held.content {
			shown.Next = next.String()
		}
		return err
	}
	entry, err := service.writeDayEntryWithAutoFill(ctx, userID, dayStart, now, location, resolve, after)
	if errors.Is(err, errDayEntryCreatedConcurrently) {
		// The day had no row to lock and a concurrent write created it first.
		// One more transaction reads that row and merges onto it; the row now
		// exists, so the retry updates rather than inserts, and a second
		// refusal answers as the failed create it is.
		entry, err = service.writeDayEntryWithAutoFill(ctx, userID, dayStart, now, location, resolve, after)
	}
	return entry, err
}

// writeDayEntryWithAutoFill runs one day write, its period autofill and an
// inline cycle-start answer in one transaction. resolve yields the normalized
// full day to write; it runs inside that transaction against its repository,
// so a write that depends on the stored row reads the row it replaces.
func (service *DayService) writeDayEntryWithAutoFill(ctx context.Context, userID uint, dayStart time.Time, now time.Time, location *time.Location, resolve func(*DayService) (DayEntryInput, error), after func(*DayService) error) (models.DailyLog, error) {
	var entry models.DailyLog
	var previous priorDayState
	ordered, err := service.orderedWrite(ctx, userID, dayStart, now)
	if err != nil {
		return models.DailyLog{}, err
	}
	// Held over the derived refresh too: it reads the whole history in a
	// transaction of its own.
	defer ordered.leave()
	if err := ordered.settle(service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		txService, innerErr := ordered.begin(ctx, txLogs)
		if innerErr != nil {
			return innerErr
		}
		normalized, innerErr := resolve(txService)
		if innerErr != nil {
			return innerErr
		}
		entry, previous, innerErr = txService.applyDayWriteAndAutoFill(ctx, userID, dayStart, normalized, now, location)
		if innerErr != nil {
			return innerErr
		}
		if normalized.ConfirmCycleStart {
			entry, innerErr = txService.applyCycleStartAnswer(ctx, userID, normalized, entry, dayStart, now, location)
			if innerErr != nil {
				return innerErr
			}
		}
		return after(txService)
	})); err != nil {
		return models.DailyLog{}, err
	}
	if strings.TrimSpace(previous.Notes) != "" && strings.TrimSpace(entry.Notes) == "" {
		service.truncateJournalAfterErasure(ctx)
	}

	service.refreshDerivedCycleSettings(ctx, userID, now, location)
	return entry, nil
}

// applyDayWriteAndAutoFill performs the anchor day write and its period
// autofill side effects. It carries no transaction of its own so callers can
// compose it inside a single WithinTransaction boundary.
func (service *DayService) applyDayWriteAndAutoFill(ctx context.Context, userID uint, dayStart time.Time, normalized DayEntryInput, now time.Time, location *time.Location) (models.DailyLog, priorDayState, error) {
	entry, previous, err := service.UpsertDayEntry(ctx, userID, dayStart, normalized, now, location)
	if err != nil {
		return models.DailyLog{}, priorDayState{}, err
	}
	// The day forms show the period ticked on a stored onboarding start that
	// has no row and say so in a hidden field (PeriodFromStoredStart), so a
	// save of that form without the period is the same un-tick as one over a
	// stored period day. Row absence alone is not that signal: a write that
	// never showed the tick (a mood-only JSON PUT) keeps the start.
	if !normalized.IsPeriod && (previous.IsPeriod || (!previous.Found && normalized.PeriodFromStoredStart)) {
		if err := service.withdrawOnboardingStartOn(ctx, userID, dayStart); err != nil {
			return models.DailyLog{}, priorDayState{}, err
		}
	}
	if err := service.applyPeriodAutoFillSideEffects(ctx, userID, dayStart, normalized, previous, entry.CreatedAt, now, location); err != nil {
		return models.DailyLog{}, priorDayState{}, err
	}
	return entry, previous, nil
}

// truncateJournalAfterErasure runs once a day delete or a note clear has
// committed, so the erased text does not wait in the SQLite WAL for the next
// automatic checkpoint. Best effort: the erasure itself already committed.
func (service *DayService) truncateJournalAfterErasure(ctx context.Context) {
	if service.journal != nil {
		service.journal.TruncateAfterErasure(ctx)
	}
}

// lastPeriodStartClearer is the day-log repository's write of the one users
// column a day save may change: the stored onboarding start. The production
// repository implements it on its transaction handle (pinned by a compile-time
// assertion in the day service's integration test).
type lastPeriodStartClearer interface {
	ClearLastPeriodStartOn(ctx context.Context, userID uint, dayStart time.Time) error
}

// withdrawOnboardingStartOn handles the explicit un-mark on the date of the
// stored onboarding start (users.last_period_start): a save that turned a
// period day into a non-period day — or un-ticked the period a day form showed
// ticked from the stored start on a date without a row (the form posts
// PeriodFromStoredStart beside that tick) — and a delete of the day both clear
// that start, so the boundary it inserts is gone with the period day. A save
// that keeps the period ticked, one that only adds to an existing non-period
// row on the start date (a mood, a symptom), and a write of a row-less start
// date that carries no form tick (a mood-only JSON PUT) leave the start in
// place. dayStart is the canonical UTC-midnight
// key of the owner's calendar day, the shape the stored start has.
func (service *DayService) withdrawOnboardingStartOn(ctx context.Context, userID uint, dayStart time.Time) error {
	if clearer, ok := service.logs.(lastPeriodStartClearer); ok {
		if err := clearer.ClearLastPeriodStartOn(ctx, userID, dayStart); err != nil {
			return ErrDayEntryUpdateFailed
		}
		// The start this transaction read first is gone for its later reads too.
		if held := service.lockedStart.start; held != nil && dateOnly(*held).Equal(dateOnly(dayStart)) {
			service.lockedStart.start = nil
		}
		return nil
	}
	// A repository without the transactional write refuses when there is a
	// start to withdraw, as the Settings start mover does: clearing it through
	// the user repository would commit outside the day write's transaction, and
	// leaving it would keep a boundary the owner just un-marked.
	stored, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return ErrDayEntryLoadFailed
	}
	if stored.LastPeriodStart == nil || !dateOnly(*stored.LastPeriodStart).Equal(dateOnly(dayStart)) {
		return nil
	}
	return errLastPeriodStartClearUnsupported
}

var errLastPeriodStartClearUnsupported = errors.New("day log repository cannot withdraw the onboarding start with the day write")

// lastPeriodStartReader is the day-log repository's read of the stored
// onboarding start (users.last_period_start) on its own handle, so inside the
// day write's transaction the start a write derives from is the start that
// transaction commits beside. The production repository implements it (pinned
// by a compile-time assertion in the day service's integration test).
//
// Lock order. The read locks the owner's users row (FOR UPDATE on
// PostgreSQL), and every day-service transaction that writes a day takes it
// FIRST, before any day row (lockedTxService): the day write and its autofill,
// the delete, and the manual cycle-start mark. A transaction that took a day
// row and then the users row (a withdrawal of the start, a cycle-start policy
// read) beside one that took them the other way round would deadlock.
type lastPeriodStartReader interface {
	LoadLastPeriodStartForUpdate(ctx context.Context, userID uint) (*time.Time, error)
}

// heldStoredStart is the stored start a transaction read and locked first.
type heldStoredStart struct {
	start *time.Time
	held  bool
}

// txSettingsReader is the day-log repository's settings read on its own handle.
// Inside a transaction every read takes this one: a read through the pool asks
// for a second connection while the transaction holds one and, on SQLite, the
// write lock, and the writers queued on that lock hold the rest of the pool.
// The production repository implements it (pinned by a compile-time assertion
// in the day service's integration test).
type txSettingsReader interface {
	LoadSettingsByID(ctx context.Context, userID uint) (models.User, error)
}

// txDayUsers is the users a transaction-bound DayService holds: the settings
// read on the transaction's handle, and no write (a users column a day write
// changes goes through the handle's own methods).
type txDayUsers struct{ txSettingsReader }

func (txDayUsers) UpdateByID(context.Context, uint, map[string]any) error {
	return errOwnerTxHandleUnsupported
}

// lockedTxService opens a day-write transaction's work: it takes the owner's
// stored-start lock first (the lock order above) and returns the service bound
// to the transaction, carrying the start it read. A repository without the
// read is one with no transaction around it (the in-memory stubs); nothing is
// locked there and the start is read from the settings projection on demand.
func (service *DayService) lockedTxService(ctx context.Context, txLogs DayLogRepository, userID uint) (*DayService, error) {
	txService := &DayService{logs: txLogs, users: service.users}
	if settings, ok := txLogs.(txSettingsReader); ok {
		txService.users = txDayUsers{txSettingsReader: settings}
	}
	reader, ok := txLogs.(lastPeriodStartReader)
	if !ok {
		return txService, nil
	}
	start, err := reader.LoadLastPeriodStartForUpdate(ctx, userID)
	if err != nil {
		return nil, err
	}
	txService.lockedStart = heldStoredStart{start: start, held: true}
	return txService, nil
}

// storedStart is the stored onboarding start this transaction holds, or the
// settings projection's where there is no transaction to hold it.
func (service *DayService) storedStart(ctx context.Context, userID uint) (*time.Time, error) {
	if service.lockedStart.held {
		return service.lockedStart.start, nil
	}
	user, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	return user.LastPeriodStart, nil
}

// applyConfirmedCycleStart marks the day the owner just saved as a cycle start,
// but only when the same policy that raised the inline question still holds for
// the saved entry. Nothing here is inferred: without the explicit yes the
// caller never reaches this function, and a yes that no longer matches the
// policy (the day is not a period day, the day already is a cycle start, a
// competing start sits in the same period cluster) leaves the entry exactly as
// saved — corrections of that kind belong to the separate manual control with
// its own confirmations. It carries no transaction of its own so it composes
// inside the caller's boundary.
func (service *DayService) applyConfirmedCycleStart(ctx context.Context, userID uint, entry models.DailyLog, dayStart time.Time, now time.Time, location *time.Location) (models.DailyLog, error) {
	if !entry.IsPeriod || entry.CycleStart {
		return entry, nil
	}

	logs, err := service.logs.ListByUser(ctx, userID)
	if err != nil {
		return models.DailyLog{}, ErrDayEntryLoadFailed
	}
	userSettings, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return models.DailyLog{}, ErrDayEntryLoadFailed
	}
	// The boundary the policy reads includes the stored start, the one the
	// write's transaction locked first (lockedTxService).
	if service.lockedStart.held {
		userSettings.LastPeriodStart = service.lockedStart.start
	}
	// dayStart is the canonical UTC-midnight write key; the policy works on the
	// location-midnight calendar day, and CalendarDay converts without the
	// In(location) shift that would move the day backwards in UTC-minus locales.
	day := CalendarDay(dayStart, location)
	if !ShouldAskCycleStartQuestion(&userSettings, logs, entry, day, now, location) {
		return entry, nil
	}

	entry.CycleStart = true
	if err := service.logs.Save(ctx, &entry); err != nil {
		return models.DailyLog{}, ErrDayEntryUpdateFailed
	}
	return entry, nil
}

func (service *DayService) applyPeriodAutoFillSideEffects(ctx context.Context, userID uint, dayStart time.Time, normalized DayEntryInput, previous priorDayState, writtenAt time.Time, now time.Time, location *time.Location) error {
	wasPeriod := previous.IsPeriod
	if !normalized.IsPeriod && !wasPeriod {
		return nil
	}

	periodLength, autoPeriodFillEnabled, err := service.LoadAutoFillSettings(ctx, userID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDayAutoFillLoadFailed, err)
	}

	if normalized.IsPeriod {
		return service.autoFillNewPeriodAnchor(ctx, userID, dayStart, writtenAt, wasPeriod, autoPeriodFillEnabled, periodLength, normalized.Flow, now, location)
	}
	// The days following first: that walk asks whether the day before this one
	// is a period day, which the take-back below may change.
	if autoPeriodFillEnabled {
		if err := service.clearAutoFilledNeighborsIfBare(ctx, userID, dayStart, periodLength, previous.periodRow(), location); err != nil {
			return err
		}
	}
	// The earlier rows this day's tick filled go whatever the setting says now.
	if err := service.takeBackDaysFilledByTick(ctx, userID, dayStart, previous.periodRow(), location); err != nil {
		return fmt.Errorf("%w: %v", ErrDayAutoFillApplyFailed, err)
	}
	return nil
}

func (service *DayService) autoFillNewPeriodAnchor(ctx context.Context, userID uint, dayStart time.Time, writtenAt time.Time, wasPeriod bool, autoPeriodFillEnabled bool, periodLength int, flow string, now time.Time, location *time.Location) error {
	if location == nil {
		location = time.UTC
	}
	// Both reads happen before either fill writes: the decision to fill forward
	// reads the days before this one, which the catch-up behind it then fills.
	shouldAutoFill, err := service.ShouldAutoFillPeriodDays(ctx, userID, dayStart, wasPeriod, autoPeriodFillEnabled, periodLength, location)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDayAutoFillCheckFailed, err)
	}
	window, err := service.planRunningPeriod(ctx, userID, dayStart, wasPeriod, autoPeriodFillEnabled, periodLength, now, location)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDayAutoFillCheckFailed, err)
	}
	if shouldAutoFill {
		// A day inside the running period continues it: the forward fill stops at
		// that period's own last day, not periodLength days after this one. A zero
		// lastDay (the day starts a period of its own) leaves the fill unbounded.
		if err := service.autoFillFollowingPeriodDaysThrough(ctx, userID, dayStart, periodLength, flow, writtenAt, now, window.lastDay, location); err != nil {
			return fmt.Errorf("%w: %v", ErrDayAutoFillApplyFailed, err)
		}
	}
	return service.fillRunningPeriodGap(ctx, userID, dayStart, window, flow, writtenAt, location)
}

func (service *DayService) clearAutoFilledNeighborsIfBare(ctx context.Context, userID uint, dayStart time.Time, periodLength int, anchor models.DailyLog, location *time.Location) error {
	shouldClear, err := service.shouldClearAutoFilledNeighbors(ctx, userID, dayStart, location)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDayAutoFillCheckFailed, err)
	}
	if !shouldClear {
		return nil
	}
	if err := service.ClearAutoFilledPeriodNeighbors(ctx, userID, dayStart, periodLength, anchor, location); err != nil {
		return fmt.Errorf("%w: %v", ErrDayAutoFillApplyFailed, err)
	}
	return nil
}

func (service *DayService) shouldClearAutoFilledNeighbors(ctx context.Context, userID uint, dayStart time.Time, location *time.Location) (bool, error) {
	previousDay := AddCalendarDays(dayStart, -1, location)
	previousEntry, err := service.FetchLogByDate(ctx, userID, previousDay, location)
	if err != nil {
		return false, err
	}
	return !previousEntry.IsPeriod, nil
}

// ClearAutoFilledPeriodNeighbors clears IsPeriod and the filled Flow on the days
// after startDay that its own tick filled (daysFilledAfterTick). anchor is
// startDay's row as it was before the un-tick.
func (service *DayService) ClearAutoFilledPeriodNeighbors(ctx context.Context, userID uint, startDay time.Time, periodLength int, anchor models.DailyLog, location *time.Location) error {
	if location == nil {
		location = time.UTC
	}

	filled, err := daysFilledAfterTick(anchor, startDay, periodLength, location, service.lockedDayReader(ctx, userID, location))
	if err != nil {
		return err
	}
	for _, entry := range filled {
		entry.IsPeriod = false
		entry.Flow = models.FlowNone
		if err := service.logs.Save(ctx, &entry); err != nil {
			return err
		}
	}

	return nil
}

// DeleteDayEntry removes the day's row and, when the day is the stored
// onboarding start, withdraws that start in the same transaction: deleting the
// day is an un-mark like un-ticking its period, and a start left behind would
// keep the calendar painting a period day the owner just removed.
func (service *DayService) DeleteDayEntry(ctx context.Context, userID uint, day time.Time, location *time.Location) error {
	return service.DeleteShownDayEntry(ctx, userID, day, "", time.Now(), location)
}

// DeleteShownDayEntry is DeleteDayEntry for a delete asked from a rendered
// page, which carries what it was shown: a day that holds anything else is
// kept and the delete refused with ErrDayDeleteChanged. Deleting a day that is
// already gone, with no stored start on its date, loses nothing and succeeds.
// acknowledged are the kinds of hidden data its question named (HiddenDayKinds):
// a day that holds another one is kept too.
func (service *DayService) DeleteShownDayEntry(ctx context.Context, userID uint, day time.Time, sent string, now time.Time, location *time.Location, acknowledged ...string) error {
	if location == nil {
		location = time.UTC
	}
	dayStart, dayEnd := DayRange(day, location)
	ordered, err := service.orderedWrite(ctx, userID, dayStart, now)
	if err != nil {
		return ErrDeleteDayFailed
	}
	defer ordered.leave()
	if err := ordered.settle(service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		txService, err := ordered.begin(ctx, txLogs)
		if err != nil {
			return err
		}
		var held shownParts
		if sent != "" {
			if held, err = txService.refuseDeleteOfUnseenDay(ctx, userID, dayStart, dayEnd, sent, acknowledged, now, location); err != nil {
				return err
			}
		}
		ticked, _, err := txService.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
		if err != nil {
			return ErrDayEntryLoadFailed
		}
		if err := txService.DeleteDailyLogByDate(ctx, userID, day, location); err != nil {
			return err
		}
		if err := txService.takeBackDaysFilledByTick(ctx, userID, dayStart, ticked, location); err != nil {
			return err
		}
		if err := txService.withdrawOnboardingStartOn(ctx, userID, dayStart); err != nil {
			return err
		}
		return noteFullWrite(ctx, dayStart, &held, location)(txService)
	})); err != nil {
		if errors.Is(err, errDayDeleteRepeated) {
			return nil
		}
		// A later save of the page that asked for this delete wrote the day.
		if errors.Is(err, ErrDayDeleteChanged) || errors.Is(err, ErrDaySaveReplaced) {
			return ErrDayDeleteChanged
		}
		return ownerSessionRefusalOr(err, ErrDeleteDayFailed)
	}
	service.truncateJournalAfterErasure(ctx)
	// DeleteDayEntry carries no instant of its own — the transport never needed
	// one — and the derived column must still be bounded at the owner's today.
	// Reading the clock here keeps that bound rather than threading `now` through
	// the delete route for this one line.
	service.refreshDerivedCycleSettings(ctx, userID, time.Now(), location)
	return nil
}

// refuseDeleteOfUnseenDay returns what of the day the page was shown.
func (service *DayService) refuseDeleteOfUnseenDay(ctx context.Context, userID uint, dayStart time.Time, dayEnd time.Time, sent string, acknowledged []string, now time.Time, location *time.Location) (shownParts, error) {
	before, err := service.dayShownNow(ctx, userID, dayStart, now, location)
	if err != nil {
		return shownParts{}, err
	}
	held := service.ordered.shows(parseDayShown(sent), before)
	entry, found, err := service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
	if err != nil {
		return shownParts{}, ErrDayEntryLoadFailed
	}
	if held.content && held.deletes {
		settings, err := service.users.LoadSettingsByID(ctx, userID)
		if err != nil {
			return shownParts{}, ErrDayEntryLoadFailed
		}
		for _, kind := range HiddenDayKinds(&settings, entry) {
			if !slices.Contains(acknowledged, kind) {
				return shownParts{}, ErrDayDeleteChanged
			}
		}
		return held, nil
	}
	start, err := service.storedStart(ctx, userID)
	if err != nil {
		return shownParts{}, ErrDayEntryLoadFailed
	}
	if !found && (start == nil || !dateOnly(*start).Equal(dateOnly(dayStart))) {
		return held, nil
	}
	return shownParts{}, ErrDayDeleteChanged
}

func (service *DayService) ResolveManualCycleStartPolicy(ctx context.Context, user *models.User, day time.Time, now time.Time, location *time.Location) (ManualCycleStartPolicy, error) {
	logs, err := service.logs.ListByUser(ctx, user.ID)
	if err != nil {
		return ManualCycleStartPolicy{}, err
	}
	return ResolveManualCycleStartPolicy(user, logs, day, now, location), nil
}

func (service *DayService) AcknowledgePeriodTip(ctx context.Context, userID uint) error {
	if service == nil || service.users == nil {
		return nil
	}
	// The flag is a users column clear-data resets, so it commits under the
	// same owner-session check as the day writes.
	return service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		if writer, ok := txLogs.(periodTipWriter); ok {
			return writer.MarkPeriodTipShown(ctx, userID)
		}
		if err := refuseBaseWriteInOwnerTx(txLogs); err != nil {
			return err
		}
		return service.users.UpdateByID(ctx, userID, map[string]any{
			"shown_period_tip": true,
		})
	})
}

func (service *DayService) MarkCycleStartManually(ctx context.Context, userID uint, day time.Time, now time.Time, location *time.Location, options ManualCycleStartOptions) error {
	if !IsAllowedManualCycleStartDate(day, now, location) {
		return ErrManualCycleStartDateInvalid
	}

	leave, err := service.gate.enter(ctx, userID)
	if err != nil {
		return wrapManualCycleStartFailure(err)
	}
	defer leave()
	dayStart, _ := DayRange(day, location)
	if err := service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		txService, err := service.lockedTxService(ctx, txLogs, userID)
		if err != nil {
			return ErrDayEntryLoadFailed
		}
		// The policy judges the history and the stored start this transaction
		// holds, not a read taken before it.
		policy, err := txService.loadManualCycleStartPolicy(ctx, userID, day, now, location)
		if err != nil {
			return ErrDayEntryLoadFailed
		}
		if err := validateManualCycleStartOptions(policy, options); err != nil {
			return err
		}
		// The payload carries every stored field of the day back into the
		// write, so it is read inside the write's transaction, through the
		// locking read: a concurrent write of the day committed before this
		// read is carried, and one after it waits for this commit.
		payload, err := txService.manualCycleStartPayload(ctx, userID, day, location)
		if err != nil {
			return ErrDayEntryLoadFailed
		}
		if _, _, err := txService.applyDayWriteAndAutoFill(ctx, userID, dayStart, payload, now, location); err != nil {
			return err
		}
		entry, err := txService.persistManualCycleStartFlags(ctx, userID, day, location, options, policy)
		if err != nil {
			return err
		}
		// The list the owner agreed to, not one read again: the fill above may
		// have joined this period to another one. Without a conflict nobody was
		// asked, so no other start is touched.
		if len(policy.Replaces) == 0 {
			return nil
		}
		if err := txService.clearCompetingCycleStarts(ctx, userID, policy.Replaces, entry, now, location); err != nil {
			return wrapManualCycleStartFailure(err)
		}
		return nil
	}); err != nil {
		return err
	}
	service.refreshDerivedCycleSettings(ctx, userID, now, location)

	return nil
}

func (service *DayService) loadManualCycleStartPolicy(ctx context.Context, userID uint, day time.Time, now time.Time, location *time.Location) (ManualCycleStartPolicy, error) {
	logs, err := service.logs.ListByUser(ctx, userID)
	if err != nil {
		return ManualCycleStartPolicy{}, err
	}
	userSettings, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return ManualCycleStartPolicy{}, err
	}
	if service.lockedStart.held {
		userSettings.LastPeriodStart = service.lockedStart.start
	}
	return ResolveManualCycleStartPolicy(&userSettings, logs, day, now, location), nil
}

func validateManualCycleStartOptions(policy ManualCycleStartPolicy, options ManualCycleStartOptions) error {
	if policy.MarkOnTheDay {
		return ErrManualCycleStartMarkOnTheDay
	}
	if !replaceAgreed(policy.Replaces, options) {
		return ErrManualCycleStartReplaceRequired
	}
	if policy.ShortGapDays > 0 && !options.MarkUncertain {
		return ErrManualCycleStartConfirmationNeeded
	}
	return nil
}

func (service *DayService) manualCycleStartPayload(ctx context.Context, userID uint, day time.Time, location *time.Location) (DayEntryInput, error) {
	existingEntry, err := service.fetchLogByDateForUpdate(ctx, userID, day, location)
	if err != nil {
		return DayEntryInput{}, err
	}
	// A partial write that names only is_period: every other field is carried
	// through the same normalising reads, so a hand-edited stored value is kept
	// or dropped exactly as a partial day write would, never refused.
	return mergeDayEntryPatch(existingEntry, DayEntryInput{IsPeriod: true}, DayEntryFields{IsPeriod: true}), nil
}

func (service *DayService) persistManualCycleStartFlags(ctx context.Context, userID uint, day time.Time, location *time.Location, options ManualCycleStartOptions, policy ManualCycleStartPolicy) (models.DailyLog, error) {
	dayStart, _ := DayRange(day, location)
	dayEnd := dayStart.AddDate(0, 0, 1)
	entry, found, err := service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
	if err != nil {
		return models.DailyLog{}, wrapManualCycleStartFailure(err)
	}
	if !found {
		return models.DailyLog{}, ErrManualCycleStartFailed
	}

	entry.CycleStart = true
	entry.IsUncertain = options.MarkUncertain && policy.ShortGapDays > 0
	if err := service.logs.Save(ctx, &entry); err != nil {
		return models.DailyLog{}, wrapManualCycleStartFailure(err)
	}
	return entry, nil
}

func wrapManualCycleStartFailure(err error) error {
	return fmt.Errorf("%w: %v", ErrManualCycleStartFailed, err)
}

func (service *DayService) DeleteDailyLogByDate(ctx context.Context, userID uint, day time.Time, location *time.Location) error {
	dayStart, dayEnd := DayRange(day, location)
	return service.logs.DeleteByUserAndDayRange(ctx, userID, dayStart, dayEnd)
}

func (service *DayService) LoadAutoFillSettings(ctx context.Context, userID uint) (int, bool, error) {
	persisted, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return models.DefaultPeriodLength, false, err
	}
	return normalizedAutoFillPeriodLength(persisted.PeriodLength), persisted.AutoPeriodFill, nil
}

func normalizedAutoFillPeriodLength(periodLength int) int {
	if !IsValidOnboardingPeriodLength(periodLength) {
		return models.DefaultPeriodLength
	}
	return periodLength
}

func (service *DayService) ShouldAutoFillPeriodDays(ctx context.Context, userID uint, dayStart time.Time, wasPeriod bool, autoPeriodFillEnabled bool, periodLength int, location *time.Location) (bool, error) {
	if !autoPeriodFillEnabled || periodLength <= 1 || wasPeriod {
		return false, nil
	}

	previousDay := AddCalendarDays(dayStart, -1, location)
	previousEntry, err := service.FetchLogByDate(ctx, userID, previousDay, location)
	if err != nil {
		return false, err
	}
	hasRecentPeriod, err := service.hasPeriodInRecentDays(ctx, userID, dayStart, 3, location)
	if err != nil {
		return false, err
	}
	return !previousEntry.IsPeriod && !hasRecentPeriod, nil
}

func (service *DayService) AutoFillFollowingPeriodDays(ctx context.Context, userID uint, startDay time.Time, periodLength int, flow string, now time.Time, location *time.Location) error {
	return service.autoFillFollowingPeriodDaysThrough(ctx, userID, startDay, periodLength, flow, time.Time{}, now, time.Time{}, location)
}

// autoFillFollowingPeriodDaysThrough is AutoFillFollowingPeriodDays with an
// optional extra last day (a midnight in location, zero for none) that the fill
// does not pass, on top of the period's own length and the owner's today.
// markedAt is the creation stamp of startDay's own row: each filled day carries
// the stamp derived from it (filledByTickStamp), which is what the un-tick
// recognises its own days by.
func (service *DayService) autoFillFollowingPeriodDaysThrough(ctx context.Context, userID uint, startDay time.Time, periodLength int, flow string, markedAt time.Time, now time.Time, throughDay time.Time, location *time.Location) error {
	if periodLength <= 1 {
		return nil
	}
	if location == nil {
		location = time.UTC
	}

	lastDay := periodFillLastDay(startDay, periodLength, now, location)
	if !throughDay.IsZero() && CalendarDaysBetween(throughDay, lastDay) > 0 {
		lastDay = throughDay
	}
	for offset := 1; offset < periodLength; offset++ {
		targetDay := AddCalendarDays(startDay, offset, location)
		if targetDay.After(lastDay) {
			break
		}
		entry, err := service.fetchLogByDateForUpdate(ctx, userID, targetDay, location)
		if err != nil {
			return err
		}

		if entry.ID != 0 {
			if DayHasData(entry) && !entry.IsPeriod {
				break
			}
			if entry.IsPeriod {
				continue
			}

			entry.IsPeriod = true
			entry.Flow = flow
			entry.AutoFilled = autoFilledMark(true)
			if stamp := filledByTickStamp(markedAt, offset); !stamp.IsZero() {
				entry.CreatedAt = stamp
			}
			if err := service.logs.Save(ctx, &entry); err != nil {
				return err
			}
			continue
		}

		newEntry := newAutoFilledPeriodEntry(userID, targetDay, flow)
		newEntry.CreatedAt = filledByTickStamp(markedAt, offset)
		err = service.logs.Create(ctx, &newEntry)
		if errors.Is(err, ErrStoredDayLimit) {
			// The fill is a convenience behind the owner's own write, which may
			// edit a day the account already has: it stops, and the write stays.
			break
		}
		if err != nil {
			return err
		}
	}

	return nil
}

// periodFillLastDay is the last day a period auto-fill starting on startDay may
// write, as a midnight in location: the period's own last day, or the owner's
// local today when that comes first. A fill never records a period day the owner
// has not reached yet. Both auto-fills — the one behind a logged period start and
// the one behind onboarding completion — take their bound from here, so the two
// cannot drift apart.
func periodFillLastDay(startDay time.Time, periodLength int, now time.Time, location *time.Location) time.Time {
	lastDay := AddCalendarDays(startDay, periodLength-1, location)
	today := DateAtLocation(now, location)
	if !today.IsZero() && lastDay.After(today) {
		return today
	}
	return lastDay
}

func (service *DayService) hasPeriodInRecentDays(ctx context.Context, userID uint, day time.Time, lookbackDays int, location *time.Location) (bool, error) {
	if lookbackDays <= 0 {
		return false, nil
	}
	for offset := 1; offset <= lookbackDays; offset++ {
		previousDay := AddCalendarDays(day, -offset, location)
		entry, err := service.FetchLogByDate(ctx, userID, previousDay, location)
		if err != nil {
			return false, err
		}
		if entry.IsPeriod {
			return true, nil
		}
	}
	return false, nil
}

// clearCompetingCycleStarts is the write half of a confirmed replace: the days
// the owner agreed to, and no others, lose their mark. location only says which
// day is today.
func (service *DayService) clearCompetingCycleStarts(ctx context.Context, userID uint, replaces []ReplacedCycleStart, selectedEntry models.DailyLog, now time.Time, location *time.Location) error {
	selectedDay := dateOnly(selectedEntry.Date)

	// Onboarding, Settings and import never store a future start and the cycle
	// anchor ignores one, so a future mark leaves the stored start in place;
	// only the replaced row's cycle_start is cleared.
	selectedNotFuture := !selectedDay.After(requestedCalendarDate(now, location))
	storedStart, err := service.storedStart(ctx, userID)
	if err != nil {
		return err
	}
	for _, replaced := range replaces {
		// The save writes back every column of the row, so it writes the row
		// the locking read returns, not the list's copy: a concurrent write of
		// that day committed since the list was read is kept, not reverted.
		competing, found, err := service.logs.FindByUserAndDayRangeForUpdate(ctx, userID, replaced.Date, replaced.Date.AddDate(0, 0, 1))
		if err != nil {
			return err
		}
		if !found || !competing.CycleStart {
			continue
		}
		competing.CycleStart = false
		competing.IsUncertain = false
		if err := service.logs.Save(ctx, &competing); err != nil {
			return err
		}
		// The replaced start was the stored one: the stored start follows the
		// mark in this same transaction, so the new date is the one start.
		if selectedNotFuture && storedStart != nil && !storedStart.IsZero() && dateOnly(*storedStart).Equal(dateOnly(competing.Date)) {
			if err := service.moveStoredStart(ctx, userID, dateOnly(competing.Date), dateOnly(selectedEntry.Date)); err != nil {
				return err
			}
			storedStart = nil
		}
	}

	return nil
}

// lastPeriodStartMover is the day-log repository's write of the stored start on
// its transaction handle, the move twin of lastPeriodStartClearer.
type lastPeriodStartMover interface {
	MoveLastPeriodStartOn(ctx context.Context, userID uint, fromDay time.Time, toDay time.Time) error
}

var errLastPeriodStartMoveUnsupported = errors.New("day log repository cannot move the stored start with the day write")

func (service *DayService) moveStoredStart(ctx context.Context, userID uint, from time.Time, to time.Time) error {
	mover, ok := service.logs.(lastPeriodStartMover)
	if !ok {
		return errLastPeriodStartMoveUnsupported
	}
	return mover.MoveLastPeriodStartOn(ctx, userID, from, to)
}

// refreshDerivedCycleSettings is the single place the "day save" writer
// family (upsert, delete, manual cycle-start mark — every caller below)
// recomputes the persisted users.luteal_phase cache. The bound is the
// OWNER's today, never the request's: this column is also read by the
// request-free boot recompute (LutealPhaseRecomputer), which has no request
// zone to agree with and resolves purely through resolveOwnerLocation, so a
// write here bounded at the request's zone would silently disagree with the
// boot pass on any day the two zones name a different date — the disagreement
// self-heals only on the NEXT write, not before. `location` (the caller's
// request-resolved zone) stays the fallback for an owner with no captured
// timezone yet, exactly as calendar_feed_service.go's feedLocation already
// does. This calls resolveOwnerLocation, the one owner-timezone resolver
// (webhook_notify_service.go) — it does not add a second one.
func (service *DayService) refreshDerivedCycleSettings(ctx context.Context, userID uint, now time.Time, location *time.Location) {
	if service == nil || service.users == nil || service.logs == nil {
		return
	}

	if err := refreshLutealPhaseUnderOwnerSession(ctx, service.users, service.withinTransaction, userID, now, location); err != nil {
		// Neither the owner id nor the driver's error text goes to the default log
		// stream: the line says only that the cache was left for the next write.
		log.Print("refreshDerivedCycleSettings: luteal_phase not refreshed")
	}
}
