package services

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// MaxImportEntries bounds how many day records a single restore payload may
// carry. Well above a lifetime of daily logging (~50 years), but finite so a
// crafted file cannot force unbounded work. The transport layer additionally
// caps the raw body size before this is ever reached.
const MaxImportEntries = 20000

var (
	// ErrImportMalformed marks a payload that is not the expected JSON shape.
	ErrImportMalformed = errors.New("import payload is malformed")
	// ErrImportTooLarge marks a payload carrying more than MaxImportEntries.
	ErrImportTooLarge = errors.New("import payload too large")
	// ErrImportWriteFailed marks a persistence failure during the atomic
	// restore transaction; the whole import is rolled back when it fires.
	ErrImportWriteFailed = errors.New("import write failed")
	// ErrImportFutureObservation marks a payload whose new day records a period
	// or a pregnancy-test result past the day-observation bound a day save holds
	// (validateDayObservationDate); nothing of the file is restored.
	ErrImportFutureObservation = errors.New("import payload records a future observation")
	// ErrImportTooManyCustomSymptoms marks a payload whose new days would take
	// the account past MaxCustomSymptomsPerOwner. It is refused whole, never
	// restored with some names dropped: the restore is additive, so a day
	// written without its symptoms would be skipped by every later restore of
	// the same file and stay incomplete.
	ErrImportTooManyCustomSymptoms = errors.New("import payload names too many new custom symptoms")
	// ErrImportTooManyDays marks a payload whose new days would take the account
	// past models.MaxStoredDaysPerOwner. It is refused whole: a restore that
	// kept only some of the days would look complete.
	ErrImportTooManyDays = errors.New("import payload takes the account past its stored day limit")
)

// importSymptomFlagGetters mirrors exportSymptomFlagSetters in reverse: given a
// built-in symptom column key it reports whether the corresponding flag is set
// on an exported entry. Deriving symptom IDs through this map plus
// exportSymptomColumn keeps the import direction in lockstep with the export
// direction without duplicating the name→column vocabulary.
var importSymptomFlagGetters = map[string]func(ExportSymptomFlags) bool{
	"cramps":            func(f ExportSymptomFlags) bool { return f.Cramps },
	"headache":          func(f ExportSymptomFlags) bool { return f.Headache },
	"acne":              func(f ExportSymptomFlags) bool { return f.Acne },
	"mood_swings":       func(f ExportSymptomFlags) bool { return f.Mood },
	"bloating":          func(f ExportSymptomFlags) bool { return f.Bloating },
	"fatigue":           func(f ExportSymptomFlags) bool { return f.Fatigue },
	"breast_tenderness": func(f ExportSymptomFlags) bool { return f.BreastTenderness },
	"back_pain":         func(f ExportSymptomFlags) bool { return f.BackPain },
	"nausea":            func(f ExportSymptomFlags) bool { return f.Nausea },
	"spotting":          func(f ExportSymptomFlags) bool { return f.Spotting },
	"irritability":      func(f ExportSymptomFlags) bool { return f.Irritability },
	"insomnia":          func(f ExportSymptomFlags) bool { return f.Insomnia },
	"food_cravings":     func(f ExportSymptomFlags) bool { return f.FoodCravings },
	"diarrhea":          func(f ExportSymptomFlags) bool { return f.Diarrhea },
	"constipation":      func(f ExportSymptomFlags) bool { return f.Constipation },
	"swelling":          func(f ExportSymptomFlags) bool { return f.Swelling },
}

// ImportResult reports the outcome of a restore. Added and Skipped sum to the
// number of well-formed days in the payload; Rejected counts malformed or
// duplicate day records that were dropped without touching the database.
// Adjusted counts the added days that were written with a value dropped or cut
// (importEntryAdjusted); it is a subset of Added, never a fourth outcome.
type ImportResult struct {
	Added    int
	Skipped  int
	Rejected int
	Adjusted int
}

// ImportSymptomReconciler is the subset of SymptomService the import path
// needs: guarantee the built-in catalog exists, read it, and create missing
// custom symptoms by name.
type ImportSymptomReconciler interface {
	EnsureBuiltinSymptoms(ctx context.Context, userID uint) error
	FetchSymptoms(ctx context.Context, userID uint) ([]models.SymptomType, error)
	CreateSymptomForUser(ctx context.Context, userID uint, name string, icon string, color string) (models.SymptomType, error)
}

// ImportService restores an owner's own Ovumcy JSON export back into their
// account. It is additive by design: a day a person recorded is never
// overwritten or deleted, so no re-authentication is required (contrast
// clear-data); a day only a period fill or the setup wrote gives its place to
// the file's record (isPlaceholderFor). Every write is scoped to the authenticated user_id and every field is treated as
// untrusted input and re-normalized through the same policies as a manual day
// entry.
type ImportService struct {
	logs     DayLogRepository
	users    DayUserRepository
	symptoms ImportSymptomReconciler
	runInTx  DayLogTxRunner

	symptomsInTx ImportSymptomsInTx
}

// NewImportService wires the restore path. runInTx may be nil (tests with
// in-memory stubs), in which case the write loop runs non-atomically against
// the base repository.
func NewImportService(logs DayLogRepository, users DayUserRepository, symptoms ImportSymptomReconciler, runInTx DayLogTxRunner) *ImportService {
	return &ImportService{
		logs:     logs,
		users:    users,
		symptoms: symptoms,
		runInTx:  runInTx,
	}
}

// ImportSymptomsInTx returns the custom-symptom reconciler bound to the
// transaction handle tx, or nil when tx offers none.
type ImportSymptomsInTx func(tx DayLogRepository) ImportSymptomReconciler

// BindSymptomsInTx wires how the restore reaches symptoms on its day-write
// transaction. Without it (in-memory stubs) symptoms are reconciled through the
// base reconciler.
func (service *ImportService) BindSymptomsInTx(bind ImportSymptomsInTx) {
	service.symptomsInTx = bind
}

// symptomsOn is the reconciler for tx: the bound one, or — only for an
// untransacted handle — the base one (refuseBaseWriteInOwnerTx).
func (service *ImportService) symptomsOn(tx DayLogRepository) (ImportSymptomReconciler, error) {
	if service.symptomsInTx != nil {
		if bound := service.symptomsInTx(tx); bound != nil {
			return bound, nil
		}
	}
	if err := refuseBaseWriteInOwnerTx(tx); err != nil {
		return nil, err
	}
	return service.symptoms, nil
}

func (service *ImportService) withinTransaction(ctx context.Context, userID uint, fn func(DayLogRepository) error) error {
	if service.runInTx != nil {
		return withinOwnerSessionTransaction(ctx, service.runInTx, userID, fn)
	}
	if err := refuseUnboundOwnerSession(ctx); err != nil {
		return err
	}
	return fn(service.logs)
}

type importPayload struct {
	Entries []ExportJSONEntry `json:"entries"`
}

// plannedOnboardingStart reads the exported onboarding start the restore puts
// back as the account's last_period_start, or nil when there is none to put
// back. Like the day restore it only fills a gap: an account that already
// holds a start keeps it, and an unreadable or future value is ignored rather
// than failing the restore of the days. It runs before the write transaction,
// so a failed read refuses the import before anything commits.
func (service *ImportService) plannedOnboardingStart(ctx context.Context, userID uint, raw json.RawMessage, now time.Time, location *time.Location) (*time.Time, error) {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return nil, nil
	}
	day, err := parseImportDate(strings.TrimSpace(value))
	if err != nil || service.users == nil {
		return nil, nil
	}
	owner, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return nil, ErrImportWriteFailed
	}
	if owner.LastPeriodStart != nil && !owner.LastPeriodStart.IsZero() {
		return nil, nil
	}
	if CalendarDaysBetween(DateAtLocation(now, resolveOwnerLocation(owner.Timezone, location)), day) > 0 {
		return nil, nil
	}
	return &day, nil
}

// restoreOnboardingStart writes the planned start on the write transaction's
// handle, so it commits or rolls back with the days: an import never answers
// with an error after its days have committed. A stored day without a period on
// that date wins over the file, start included: the owner took the start back,
// and it would mark a period on a day the forms show without one.
func (service *ImportService) restoreOnboardingStart(ctx context.Context, txLogs DayLogRepository, userID uint, day time.Time) error {
	dayStart, dayEnd := DayRange(day, time.UTC)
	stored, found, err := txLogs.FindByUserAndDayRangeForUpdate(ctx, userID, dayStart, dayEnd)
	if err != nil {
		return err
	}
	if found && !stored.IsPeriod {
		return nil
	}
	if restorer, ok := txLogs.(lastPeriodStartRestorer); ok {
		return restorer.RestoreLastPeriodStartIfUnset(ctx, userID, day)
	}
	return service.users.UpdateByID(ctx, userID, map[string]any{"last_period_start": day})
}

// lastPeriodStartRestorer is the transaction handle's fill of an unset
// onboarding start (db.DailyLogRepository implements it).
type lastPeriodStartRestorer interface {
	RestoreLastPeriodStartIfUnset(ctx context.Context, userID uint, day time.Time) error
}

// plannedImportDay is a fully validated day held between the parse pass and the
// atomic write pass. Symptom IDs are resolved only in the write pass, after any
// missing custom symptoms have been created.
type plannedImportDay struct {
	dayStart    time.Time
	input       DayEntryInput
	cycleStart  bool
	isUncertain bool
	adjusted    bool
	flags       ExportSymptomFlags
	otherNames  importSymptomNames
}

// ImportJSON parses a prior JSON export and writes every day the account has no
// record of a person's for, in a single transaction. Malformed or duplicate day
// records are counted as rejected and skipped without aborting the restore. Days
// a person recorded are left untouched (skipped). location is the request's zone,
// for what counts as a future day; the file's dates are read without it
// (parseImportDate).
func (service *ImportService) ImportJSON(ctx context.Context, userID uint, raw []byte, location *time.Location) (ImportResult, error) {
	// A restore carries no instant of its own; the observation bound and the
	// derived column are both held at the owner's today, so the clock is read
	// here rather than threaded through the import route.
	return service.importAt(ctx, userID, raw, time.Now(), location)
}

func (service *ImportService) importAt(ctx context.Context, userID uint, raw []byte, now time.Time, location *time.Location) (ImportResult, error) {
	if location == nil {
		location = time.UTC
	}

	rawStart, entries, err := decodeImportPayload(raw)
	if err != nil {
		return ImportResult{}, err
	}

	planned, rejected := service.planEntries(entries)

	// A file holding a future day is refused before the transaction opens; the
	// transaction re-reads the stored days and checks again before writing.
	if len(planned) > 0 {
		stored, err := service.storedDaysOf(ctx, service.logs, userID, planned)
		if err != nil {
			return ImportResult{}, ErrImportWriteFailed
		}
		if err := validateNewDayObservations(planned, stored, now, location); err != nil {
			return ImportResult{}, err
		}
		// Nothing read here is kept for the write, so the owner's pages need
		// not wait for it.
		historygate.Release(ctx)
	}

	onboardingStart, err := service.plannedOnboardingStart(ctx, userID, rawStart, now, location)
	if err != nil {
		return ImportResult{}, err
	}

	written, err := service.writeDays(ctx, userID, planned, onboardingStart, now, location)
	if err != nil {
		return ImportResult{}, err
	}
	service.refreshDerivedCycleSettings(ctx, userID, now, location)

	written.Rejected = rejected
	return written, nil
}

// parseImportDate reads a date of the file as the stored calendar date, UTC
// midnight. A backup gives back every day it holds, so the owner's zone has no
// say: one saved under a date that zone skipped keeps that date.
func parseImportDate(raw string) (time.Time, error) {
	return ParseDayDate(raw, time.UTC)
}

// planEntries validates every incoming record: it parses the date, rejects a
// record naming a word outside a field's vocabulary (importEntryVocabularyValid),
// rejects duplicate calendar days within the file, and normalizes every field
// through normalizeImportEntryInput. A
// rejected record writes nothing, so a corrected file still restores its day:
// a day stored with the word dropped would be skipped by every later restore.
// That normalization stays LENIENT where a day save is strict: an out-of-range
// reading is refused by a save, while a restore has no one to ask and drops it
// to "not recorded", keeping the rest of the day. Pinned by
// TestImportServiceSanitizesGarbageValues.
func (service *ImportService) planEntries(entries []importEntry) ([]plannedImportDay, int) {
	planned := make([]plannedImportDay, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	rejected := 0

	for _, entry := range entries {
		dayStart, err := parseImportDate(entry.Date)
		if err != nil {
			rejected++
			continue
		}
		if !importEntryVocabularyValid(entry.ExportJSONEntry) {
			rejected++
			continue
		}
		dayKey := CalendarDayKey(dayStart)
		if _, dup := seen[dayKey]; dup {
			rejected++
			continue
		}

		seen[dayKey] = struct{}{}
		input := normalizeImportEntryInput(entry.ExportJSONEntry)

		// cycle_start / is_uncertain only make sense on a period day; drop them
		// otherwise so a crafted file cannot persist an inconsistent anchor.
		planned = append(planned, plannedImportDay{
			dayStart:    dayStart,
			input:       input,
			cycleStart:  entry.CycleStart && input.IsPeriod,
			isUncertain: entry.IsUncertain && input.IsPeriod,
			adjusted:    importEntryAdjusted(entry.ExportJSONEntry, input),
			flags:       entry.Symptoms,
			otherNames:  entry.OtherSymptoms,
		})
	}

	return planned, rejected
}

// validateNewDayObservations holds every planned day the owner does not
// already have to the bound a day save holds: a period or a pregnancy-test
// result is an observation, so a file recording one past today plus
// manualCycleStartFutureDays is refused whole, before any custom symptom is
// created. A day already stored is skipped by the write, as a save re-stating
// it goes through, so a backup restored over its own rows still restores. A day
// whose place the file takes is judged against the row there, as a save is.
// writeDays runs it again against the stored days its transaction re-reads: a
// day deleted between the two reads is new by then.
func validateNewDayObservations(planned []plannedImportDay, stored storedImportDays, now time.Time, location *time.Location) error {
	for _, day := range planned {
		if stored.keeps(day.dayStart) {
			continue
		}
		if validateDayObservationDate(stored.placeholders[CalendarDayKey(day.dayStart)], day.input, day.dayStart, now, location) != nil {
			return ErrImportFutureObservation
		}
	}
	return nil
}

// importEntryVocabularyValid reports whether every field of the record that
// takes one of a fixed set of words holds one of them. Case and surrounding
// space are ignored, and an absent value is valid, so a minimal file passes.
// cervical_mucus beside either half of its pair is never read, so it is not
// judged there.
func importEntryVocabularyValid(entry ExportJSONEntry) bool {
	flow := strings.ToLower(strings.TrimSpace(entry.Flow))
	_, cycleFactorsValid := NormalizeDayCycleFactorKeys(entry.CycleFactors)
	legacyMucusRead := strings.TrimSpace(entry.MucusSense) == "" && strings.TrimSpace(entry.MucusAppear) == ""

	return (flow == "" || IsValidDayFlow(flow)) &&
		IsValidDaySexActivity(entry.SexActivity) &&
		(!legacyMucusRead || IsValidDayCervicalMucus(entry.CervicalMucus)) &&
		IsValidDayMucusSensation(entry.MucusSense) &&
		IsValidDayMucusAppearance(entry.MucusAppear) &&
		IsValidDayPregnancyTest(entry.PregnancyTest) &&
		IsValidDayLHTest(entry.LHTest) &&
		IsValidDayBBTSite(entry.BBTSite) &&
		cycleFactorsValid
}

// normalizeImportEntryInput brings a record whose vocabulary was already
// checked (importEntryVocabularyValid) to its stored form: words to their
// canonical spelling, an out-of-range mood or temperature to "not recorded",
// notes to the length cap. Flow is forced to none on a non-period day,
// matching the manual-entry contract.
func normalizeImportEntryInput(entry ExportJSONEntry) DayEntryInput {
	cycleFactors, _ := NormalizeDayCycleFactorKeys(entry.CycleFactors)
	input := DayEntryInput{
		IsPeriod:    entry.Period,
		Flow:        NormalizeDayFlow(entry.Flow),
		Mood:        normalizeExportMood(entry.MoodRating),
		SexActivity: NormalizeDaySexActivity(entry.SexActivity),
		// Rounded onto the stored grid like a day save, so a restored file
		// cannot put a reading off the grid the shift detector compares on.
		// The export is always Celsius, so there is no unit to judge and no
		// ConvertDayBBTToStorage here: a reading the range refuses becomes
		// "not measured" (normalizeExportBBT) under the per-field leniency
		// planEntries describes, where a day save would refuse the write.
		BBT:             normalizeStoredDayBBT(normalizeExportBBT(entry.BBT)),
		CervicalMucus:   NormalizeDayCervicalMucus(entry.CervicalMucus),
		PregnancyTest:   NormalizeDayPregnancyTest(entry.PregnancyTest),
		LHTest:          NormalizeDayLHTest(entry.LHTest),
		CycleFactorKeys: cycleFactors,
		Notes:           TrimDayNotes(entry.Notes),
	}
	// A file written before the flag existed has no bbt_excluded key, which
	// decodes as false: every reading it carries is counted, as it was. A flag
	// beside no surviving reading excludes nothing and is dropped.
	input.BBTExcluded = normalizeDayBBTExcluded(input.BBT, entry.BBTExcluded)
	// A file written before migration 050 has no detail keys: every reading
	// imports without a time, a site or a new-thermometer marker. A malformed
	// time is "not recorded", by the leniency above.
	bbtTime, err := ParseDayBBTTime(entry.BBTTime)
	if err != nil {
		bbtTime = nil
	}
	input.setBBTDetails(normalizeDayBBTDetails(input.BBT, dayBBTDetails{TimeMinutes: bbtTime, Site: entry.BBTSite, NewThermometer: entry.NewThermo}))
	// A file written before migration 051 carries cervical_mucus alone and is
	// mapped onto the pair as the migration mapped stored days.
	input.MucusSensation, input.MucusAppearance = entry.MucusSense, entry.MucusAppear
	input = normalizeDayMucusInput(input)
	if !input.IsPeriod {
		input.Flow = models.FlowNone
	}
	return input
}

// importEntryAdjusted reports whether normalizeImportEntryInput (or the
// period-only marks planEntries drops) left out or cut something the record
// carried: an out-of-range value, a reading's detail with no reading kept, a
// period-only value on a non-period day, or notes over the cap. An absent or
// neutral value is not an adjustment, so a minimal file or an older export
// without the newer keys counts none; nor does the bbt 0 that an old export
// wrote for "not measured". A custom symptom name the symptom rules
// refuse is dropped later, in the write pass, and is counted there
// (importCustomSymptomDropped).
func importEntryAdjusted(entry ExportJSONEntry, input DayEntryInput) bool {
	switch {
	case input.Flow != NormalizeDayFlow(entry.Flow):
		return true
	case entry.MoodRating != 0 && input.Mood == 0,
		entry.BBT != nil && *entry.BBT != 0 && input.BBT == nil,
		entry.BBTExcluded && !input.BBTExcluded,
		strings.TrimSpace(entry.BBTTime) != "" && input.BBTTimeMinutes == nil,
		strings.TrimSpace(entry.BBTSite) != "" && input.BBTSite == models.BBTSiteNone,
		entry.NewThermo && !input.NewThermometer:
		return true
	case (entry.CycleStart || entry.IsUncertain) && !input.IsPeriod,
		input.Notes != entry.Notes:
		return true
	}
	return false
}

// reconcileSymptoms guarantees the built-in catalog exists, indexes it by
// normalized name, and creates any custom symptom named in the payload that is
// not already present. A name the symptom rules refuse (too long, reserved,
// invalid characters) is skipped, as an out-of-range reading is: the day
// still imports without that association, and every later restore of the file
// refuses it the same way. Anything else fails the whole restore: a name that
// would take the account past its custom-symptom limit
// (ErrImportTooManyCustomSymptoms), and a storage failure (ErrImportWriteFailed).
// symptoms is the reconciler on the day-write transaction (symptomsOn), so a
// symptom is created only by an import whose owner-session check passed, and
// the rollback either refusal causes takes back every row created before it.
func reconcileSymptoms(ctx context.Context, symptoms ImportSymptomReconciler, userID uint, planned []plannedImportDay, stored storedImportDays) (map[string]uint, []models.SymptomType, error) {
	catalog, err := symptoms.FetchSymptoms(ctx, userID)
	if err != nil {
		return nil, nil, err
	}

	catalogByKey := make(map[string]uint, len(catalog))
	builtins := make([]models.SymptomType, 0, len(catalog))
	for _, symptom := range catalog {
		key := normalizeSymptomNameKey(symptom.Name)
		if key != "" {
			if _, ok := catalogByKey[key]; !ok {
				catalogByKey[key] = symptom.ID
			}
		}
		if symptom.IsBuiltin {
			builtins = append(builtins, symptom)
		}
	}

	if err := createNewCustomSymptoms(ctx, symptoms, userID, planned, stored, catalogByKey); err != nil {
		return nil, nil, err
	}
	return catalogByKey, builtins, nil
}

// createNewCustomSymptoms creates, in file order and under its first-seen
// spelling, each custom symptom that a day the restore writes names and
// catalogByKey lacks, and adds it there. Each is created as it is read, so the
// limit on an account's symptoms ends the reading of a file that names millions.
// Only the create knows which names are reserved, so counting names beforehand
// would refuse a file whose reserved ones it skips.
func createNewCustomSymptoms(ctx context.Context, symptoms ImportSymptomReconciler, userID uint, planned []plannedImportDay, stored storedImportDays, catalogByKey map[string]uint) error {
	// Bounded by the created and the reserved names: a name the rules refuse for
	// its spelling is not kept.
	tried := make(map[string]struct{})
	for _, day := range planned {
		if stored.keeps(day.dayStart) {
			continue
		}
		var failure error
		day.otherNames.each(func(name string) bool {
			key := normalizeSymptomNameKey(name)
			if _, known := catalogByKey[key]; known {
				return true
			}
			if _, done := tried[key]; done {
				return true
			}
			if _, err := normalizeSymptomNameInput(name); err != nil {
				return true
			}
			tried[key] = struct{}{}
			created, err := symptoms.CreateSymptomForUser(ctx, userID, strings.TrimSpace(name), "", "")
			switch {
			case err == nil:
				catalogByKey[normalizeSymptomNameKey(created.Name)] = created.ID
			case isSymptomValidationError(err):
			case errors.Is(err, ErrCustomSymptomLimit):
				failure = ErrImportTooManyCustomSymptoms
			default:
				failure = ErrImportWriteFailed
			}
			return failure == nil
		})
		if failure != nil {
			return failure
		}
	}
	return nil
}

// writeDays writes the days of the file atomically: the missing ones are created
// and a placeholder (isPlaceholderFor) gives its place to the file's record. Any
// other existing day is counted as skipped and left exactly as it is.
//
// Existing days are found with a single range read spanning the planned dates
// rather than one lookup per day, and the new rows are inserted with one batched
// Create instead of one INSERT per day — turning the previous O(n) round trips
// (up to ~40k for a full MaxImportEntries restore) into a bounded handful, plus
// one update for each placeholder. The planner has already de-duplicated calendar days within the file, so the
// existing-day set alone decides skip-vs-insert. Counting is derived from slice
// lengths (not incremented in place) so a SQLITE_BUSY retry of the enclosing
// transaction recomputes clean totals instead of doubling them.
func (service *ImportService) writeDays(ctx context.Context, userID uint, planned []plannedImportDay, onboardingStart *time.Time, now time.Time, location *time.Location) (ImportResult, error) {
	if len(planned) == 0 && onboardingStart == nil {
		return ImportResult{}, nil
	}

	var written ImportResult
	// The days and the onboarding start commit in one transaction under the
	// owner-session check: neither outlives a clear-data wipe, and a failure
	// in either rolls back both.
	err := service.withinTransaction(ctx, userID, func(txLogs DayLogRepository) error {
		// Read before the start is restored: a start that comes from the file was
		// not named to this account and makes no day of it a placeholder.
		var stored storedImportDays
		if len(planned) > 0 {
			var err error
			if stored, err = service.storedDaysOf(ctx, txLogs, userID, planned); err != nil {
				return ErrImportWriteFailed
			}
		}
		if onboardingStart != nil {
			if err := service.restoreOnboardingStart(ctx, txLogs, userID, *onboardingStart); err != nil {
				return ErrImportWriteFailed
			}
		}
		if len(planned) == 0 {
			return nil
		}
		if err := validateNewDayObservations(planned, stored, now, location); err != nil {
			return err
		}
		// Custom symptoms are created only for days that will be written: a file
		// of days the owner already has imports nothing and leaves no symptom.
		symptoms, err := service.symptomsOn(txLogs)
		if err != nil {
			return ErrImportWriteFailed
		}
		catalogByKey, builtins, err := reconcileSymptoms(ctx, symptoms, userID, planned, stored)
		if err != nil {
			return err
		}

		// An entry with an ID takes the place of the row it names.
		entries := make([]models.DailyLog, 0, len(planned))
		// One flag per entry: a day counts once however much it lost.
		adjusted := make([]bool, 0, len(planned))
		localSkipped := 0
		for _, day := range planned {
			if stored.keeps(day.dayStart) {
				localSkipped++
				continue
			}
			adjusted = append(adjusted, day.adjusted || importCustomSymptomDropped(day.otherNames, catalogByKey))

			symptomIDs := resolveImportSymptomIDs(day.flags, day.otherNames, builtins, catalogByKey)
			entry := models.DailyLog{
				UserID:          userID,
				Date:            day.dayStart,
				IsPeriod:        day.input.IsPeriod,
				CycleStart:      day.cycleStart,
				IsUncertain:     day.isUncertain,
				Flow:            day.input.Flow,
				Mood:            day.input.Mood,
				SexActivity:     day.input.SexActivity,
				BBT:             day.input.BBT,
				BBTExcluded:     day.input.BBTExcluded,
				BBTTimeMinutes:  day.input.BBTTimeMinutes,
				BBTSite:         day.input.BBTSite,
				NewThermometer:  day.input.NewThermometer,
				CervicalMucus:   day.input.CervicalMucus,
				MucusSensation:  day.input.MucusSensation,
				MucusAppearance: day.input.MucusAppearance,
				PregnancyTest:   day.input.PregnancyTest,
				LHTest:          day.input.LHTest,
				CycleFactorKeys: day.input.CycleFactorKeys,
				SymptomIDs:      symptomIDs,
				Notes:           day.input.Notes,
				// The export carries no provenance, so an imported day is the
				// owner's own record (WEB-282).
				AutoFilled: autoFilledMark(false),
			}
			if row, found := stored.placeholders[CalendarDayKey(day.dayStart)]; found {
				entry = takePlaceOf(row, entry)
			}
			entries = append(entries, entry)
		}

		dropped, err := dropCompetingImportedCycleStarts(ctx, txLogs, userID, entries)
		if err != nil {
			return ErrImportWriteFailed
		}
		for _, index := range dropped {
			adjusted[index] = true
		}
		localAdjusted := 0
		for _, dayAdjusted := range adjusted {
			if dayAdjusted {
				localAdjusted++
			}
		}

		newEntries := make([]models.DailyLog, 0, len(entries))
		for index := range entries {
			if entries[index].ID == 0 {
				newEntries = append(newEntries, entries[index])
				continue
			}
			if err := txLogs.Save(ctx, &entries[index]); err != nil {
				return ErrImportWriteFailed
			}
		}
		err = txLogs.CreateBatch(ctx, newEntries)
		if errors.Is(err, ErrStoredDayLimit) {
			return ErrImportTooManyDays
		}
		if err != nil {
			return ErrImportWriteFailed
		}

		written = ImportResult{Added: len(entries), Skipped: localSkipped, Adjusted: localAdjusted}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}

	return written, nil
}

// dropCompetingImportedCycleStarts drops the file's cycle-start marks that fall
// in a period where the account already holds a start: the stored one stays. The
// marks of the file never compete with each other, because a day save can leave
// two starts in one period and a restore gives back what the backup holds. A
// dropped mark clears the day's uncertainty flag with it, as a replaced start
// does on a save. An entry with an ID replaces the stored row it names, and where
// that row holds the start, the entry holds it too. It returns the indexes of the
// entries it changed.
func dropCompetingImportedCycleStarts(ctx context.Context, txLogs DayLogRepository, userID uint, entries []models.DailyLog) ([]int, error) {
	marked := make([]int, 0)
	replaced := make(map[uint]struct{})
	for index := range entries {
		if entries[index].CycleStart {
			marked = append(marked, index)
		}
		if entries[index].ID != 0 {
			replaced[entries[index].ID] = struct{}{}
		}
	}
	if len(marked) == 0 {
		return nil, nil
	}
	stored, err := txLogs.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(stored) == 0 {
		return nil, nil
	}

	combined := make([]models.DailyLog, 0, len(stored)+len(entries))
	for _, entry := range stored {
		if _, gone := replaced[entry.ID]; !gone {
			combined = append(combined, entry)
		}
	}
	combined = append(combined, entries...)
	clusters := buildPeriodClusters(combined)
	clusterOf := func(day time.Time) int {
		canonical := dateOnly(day)
		index := sort.Search(len(clusters), func(i int) bool { return !clusters[i].End.Before(canonical) })
		if index < len(clusters) && withinPeriodCluster(canonical, clusters[index].Start, clusters[index].End) {
			return index
		}
		return -1
	}

	taken := make(map[int]struct{}, len(clusters))
	holders := make(map[uint]struct{})
	for _, entry := range stored {
		if !entry.IsPeriod || !entry.CycleStart {
			continue
		}
		if _, found := replaced[entry.ID]; found {
			holders[entry.ID] = struct{}{}
		}
		if cluster := clusterOf(entry.Date); cluster >= 0 {
			taken[cluster] = struct{}{}
		}
	}

	dropped := make([]int, 0)
	for _, index := range marked {
		if _, holder := holders[entries[index].ID]; holder {
			continue
		}
		if _, held := taken[clusterOf(entries[index].Date)]; !held {
			continue
		}
		entries[index].CycleStart = false
		entries[index].IsUncertain = false
		dropped = append(dropped, index)
	}
	return dropped, nil
}

// resolveImportSymptomIDs turns the exported symptom representation back into
// owner-scoped symptom IDs: built-in flags map through exportSymptomColumn to
// the matching catalog entry, and each custom name resolves through the
// (already reconciled) name index. All IDs originate from the owner's own
// catalog, so no cross-account reference is possible.
// importCustomSymptomDropped reports whether a day names a custom symptom that
// reconcileSymptoms refused, so the day is written without that link.
func importCustomSymptomDropped(otherNames importSymptomNames, catalogByKey map[string]uint) bool {
	dropped := otherNames.refused
	otherNames.each(func(name string) bool {
		_, known := catalogByKey[normalizeSymptomNameKey(name)]
		dropped = dropped || !known
		return !dropped
	})
	return dropped
}

func resolveImportSymptomIDs(flags ExportSymptomFlags, otherNames importSymptomNames, builtins []models.SymptomType, catalogByKey map[string]uint) []uint {
	set := make(map[uint]struct{})

	for _, symptom := range builtins {
		column := exportSymptomColumn(symptom.Name)
		if column == "other" {
			continue
		}
		if getter, ok := importSymptomFlagGetters[column]; ok && getter(flags) {
			set[symptom.ID] = struct{}{}
		}
	}

	otherNames.each(func(name string) bool {
		if id, ok := catalogByKey[normalizeSymptomNameKey(name)]; ok {
			set[id] = struct{}{}
		}
		return true
	})

	if len(set) == 0 {
		return []uint{}
	}
	ids := make([]uint, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// refreshDerivedCycleSettings recomputes the owner's luteal-phase estimate once
// after a bulk restore (the second of the derivation's three writers: day
// save, bulk restore, boot recompute). Mirrors DayService.refreshDerivedCycleSettings,
// including the owner-zone bound: `location` is only the fallback for an
// owner with no captured timezone, resolveOwnerLocation prefers the persisted
// one, same reasoning as the day-save family (day_service.go). Kept as a
// best-effort side effect (a failure here never fails the import).
func (service *ImportService) refreshDerivedCycleSettings(ctx context.Context, userID uint, now time.Time, location *time.Location) {
	if service == nil || service.users == nil || service.logs == nil {
		return
	}
	_ = refreshLutealPhaseUnderOwnerSession(ctx, service.users, service.withinTransaction, userID, now, location)
}
