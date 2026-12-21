package services

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// MaxImportEntries bounds how many day records a single restore payload may
// carry. Well above a lifetime of daily logging (~50 years), but finite so a
// crafted file cannot force unbounded work. The transport layer additionally
// caps the raw body size before this is ever reached.
const MaxImportEntries = 20000

// MaxImportCustomSymptoms bounds how many *new* custom symptoms a single restore
// may create. Symptom reconciliation creates one row per distinct
// other_symptoms name, each preceded by a catalog scan; without this cap a
// crafted file could force hundreds of thousands of INSERTs (O(n^2) with the
// growing catalog) plus permanent catalog bloat. The bound is far above any
// realistic hand-curated catalog. A file needing more is refused whole
// (ErrImportTooManyCustomSymptoms), never restored with some names dropped:
// the restore is additive, so a day written without its symptoms would be
// skipped by every later restore of the same file and stay incomplete.
const MaxImportCustomSymptoms = 200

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
	// ErrImportTooManyCustomSymptoms marks a payload whose new days name more
	// new custom symptoms than MaxImportCustomSymptoms; nothing is restored.
	ErrImportTooManyCustomSymptoms = errors.New("import payload names too many new custom symptoms")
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
// account. It is additive by design: existing days are never overwritten or
// deleted, so no re-authentication is required (contrast clear-data). Every
// write is scoped to the authenticated user_id and every field is treated as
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

// importPayloadEnvelope mirrors importPayload but keeps each entry as raw JSON
// instead of decoding it into ExportJSONEntry. ImportJSON uses it to count
// entries — and refuse an over-cap payload with ErrImportTooLarge — from the
// cheap top-level split alone, before paying for the per-entry typed decode
// (one ExportJSONEntry, with its nested slices and struct, per entry) that
// materialisation is. The body is already bounded to maxRequestBodyBytes
// (cmd/ovumcy/server.go, 16 MiB) before this ever runs, but a crafted file of
// many minimal entries can still pack far more than MaxImportEntries into that
// ceiling, so the count still has to be checked before the expensive decode.
type importPayloadEnvelope struct {
	Entries []json.RawMessage `json:"entries"`
	// LastPeriodStart is the export's additive, optional onboarding start. It is
	// kept raw so a file from an older release (field absent) and a malformed
	// value both leave the restore of the days untouched.
	LastPeriodStart json.RawMessage `json:"last_period_start"`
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
	parsed, err := ParseDayDate(strings.TrimSpace(value), location)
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
	day := CalendarDay(parsed, time.UTC)
	if CalendarDaysBetween(DateAtLocation(now, resolveOwnerLocation(owner.Timezone, location)), day) > 0 {
		return nil, nil
	}
	return &day, nil
}

// restoreOnboardingStart writes the planned start on the write transaction's
// handle, so it commits or rolls back with the days: an import never answers
// with an error after its days have committed.
func (service *ImportService) restoreOnboardingStart(ctx context.Context, txLogs DayLogRepository, userID uint, day time.Time) error {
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
	otherNames  []string
}

// ImportJSON parses a prior JSON export and creates every day it does not
// already have, in a single transaction. Malformed or duplicate day records
// are counted as rejected and skipped without aborting the restore. Days that
// already exist are left untouched (skipped). location canonicalizes the
// calendar day; the stored Date is UTC-midnight, matching the export shape.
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

	envelope, entries, err := decodeImportPayload(raw)
	if err != nil {
		return ImportResult{}, err
	}

	planned, rejected := service.planEntries(entries, location)

	// A file holding a future day is refused before the transaction opens; the
	// transaction re-reads the stored days and checks again before writing.
	if len(planned) > 0 {
		existing, err := existingDayKeys(ctx, service.logs, userID, planned)
		if err != nil {
			return ImportResult{}, ErrImportWriteFailed
		}
		if err := validateNewDayObservations(planned, existing, now, location); err != nil {
			return ImportResult{}, err
		}
	}

	onboardingStart, err := service.plannedOnboardingStart(ctx, userID, envelope.LastPeriodStart, now, location)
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

// decodeImportPayload splits the file into entries, refuses an over-cap count
// before the per-entry typed decode, then decodes each entry.
func decodeImportPayload(raw []byte) (importPayloadEnvelope, []ExportJSONEntry, error) {
	var envelope importPayloadEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return importPayloadEnvelope{}, nil, ErrImportMalformed
	}
	if len(envelope.Entries) > MaxImportEntries {
		return importPayloadEnvelope{}, nil, ErrImportTooLarge
	}

	entries := make([]ExportJSONEntry, len(envelope.Entries))
	for i, rawEntry := range envelope.Entries {
		if err := json.Unmarshal(rawEntry, &entries[i]); err != nil {
			return importPayloadEnvelope{}, nil, ErrImportMalformed
		}
	}
	return envelope, entries, nil
}

// planEntries validates every incoming record: it parses and canonicalizes the
// date, rejects duplicate calendar days within the file, and normalizes every
// field through normalizeImportEntryInput. That normalization is deliberately
// LENIENT where a day save is strict, and the two must not be read as the same
// rules: a save REFUSES an out-of-vocabulary enum or an out-of-range reading
// and hands the owner back their form, while a restore has no one to ask and
// drops the offending field to its neutral value, keeping the rest of the day —
// the file is restored, that one field is not. Pinned by
// TestImportServiceSanitizesGarbageValues.
func (service *ImportService) planEntries(entries []ExportJSONEntry, location *time.Location) ([]plannedImportDay, int) {
	planned := make([]plannedImportDay, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	rejected := 0

	for _, entry := range entries {
		parsed, err := ParseDayDate(entry.Date, location)
		if err != nil {
			rejected++
			continue
		}
		// Date-only stored value: canonicalize to UTC-midnight from the parsed
		// calendar components WITHOUT In(location), or negative-offset zones
		// shift the day backward (day_utils.go / issue #48).
		dayStart := CalendarDay(parsed, time.UTC)
		dayKey := CalendarDayKey(dayStart)
		if _, dup := seen[dayKey]; dup {
			rejected++
			continue
		}

		seen[dayKey] = struct{}{}
		input := normalizeImportEntryInput(entry)

		// cycle_start / is_uncertain only make sense on a period day; drop them
		// otherwise so a crafted file cannot persist an inconsistent anchor.
		planned = append(planned, plannedImportDay{
			dayStart:    dayStart,
			input:       input,
			cycleStart:  entry.CycleStart && input.IsPeriod,
			isUncertain: entry.IsUncertain && input.IsPeriod,
			adjusted:    importEntryAdjusted(entry, input),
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
// it goes through, so a backup restored over its own rows still restores.
// writeDays runs it again against the stored days its transaction re-reads: a
// day deleted between the two reads is new by then.
func validateNewDayObservations(planned []plannedImportDay, existing map[string]struct{}, now time.Time, location *time.Location) error {
	for _, day := range planned {
		if _, found := existing[CalendarDayKey(day.dayStart)]; found {
			continue
		}
		if validateDayObservationDate(models.DailyLog{}, day.input, day.dayStart, now, location) != nil {
			return ErrImportFutureObservation
		}
	}
	return nil
}

// customSymptomNamesOfNewDays collects the first-seen spelling of each custom
// symptom name, keyed by its normalized form, over the planned days that are
// not already stored.
func customSymptomNamesOfNewDays(planned []plannedImportDay, existing map[string]struct{}) map[string]string {
	originals := make(map[string]string)
	for _, day := range planned {
		if _, found := existing[CalendarDayKey(day.dayStart)]; found {
			continue
		}
		for _, name := range day.otherNames {
			key := normalizeSymptomNameKey(name)
			if key == "" {
				continue
			}
			if _, ok := originals[key]; !ok {
				originals[key] = strings.TrimSpace(name)
			}
		}
	}
	return originals
}

// normalizeImportEntryInput sanitizes every field of an incoming record to a
// safe value, mirroring what the export writer emits: unknown or malformed
// enum values collapse to their neutral default (none/0) rather than aborting
// the whole day, notes are length-capped, and invalid cycle-factor keys are
// dropped. This keeps a minimal or foreign file importable while guaranteeing
// no out-of-vocabulary value reaches the database. Flow is forced to none on a
// non-period day, matching the manual-entry contract.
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
	// time or an unknown site is "not recorded", by the leniency above.
	bbtTime, err := ParseDayBBTTime(entry.BBTTime)
	if err != nil {
		bbtTime = nil
	}
	input.setBBTDetails(normalizeDayBBTDetails(input.BBT, dayBBTDetails{TimeMinutes: bbtTime, Site: entry.BBTSite, NewThermometer: entry.NewThermo}))
	// A file written before migration 051 carries cervical_mucus alone and is
	// mapped onto the pair as the migration mapped stored days. A half the file
	// names out of vocabulary counts as absent.
	if IsValidDayMucusSensation(entry.MucusSense) {
		input.MucusSensation = entry.MucusSense
	}
	if IsValidDayMucusAppearance(entry.MucusAppear) {
		input.MucusAppearance = entry.MucusAppear
	}
	input = normalizeDayMucusInput(input)
	if !input.IsPeriod {
		input.Flow = models.FlowNone
	}
	return input
}

// importEntryAdjusted reports whether normalizeImportEntryInput (or the
// period-only marks planEntries drops) left out or cut something the record
// carried: an out-of-vocabulary or out-of-range value, a reading's detail with
// no reading kept, a period-only mark on a non-period day, or notes over the
// cap. An absent or neutral value is not an adjustment, so a minimal file or
// an older export without the newer keys counts none. A custom symptom name
// the symptom rules refuse is dropped later, in the write pass, and is counted
// there (importCustomSymptomDropped).
func importEntryAdjusted(entry ExportJSONEntry, input DayEntryInput) bool {
	enumDropped := func(raw string, kept string, neutral string) bool {
		raw = strings.ToLower(strings.TrimSpace(raw))
		return raw != "" && raw != neutral && kept == neutral
	}
	_, cycleFactorsValid := NormalizeDayCycleFactorKeys(entry.CycleFactors)
	// The legacy field is read only when the file names no pair (normalizeDayMucusInput).
	legacyMucusRead := strings.TrimSpace(entry.MucusSense) == "" && strings.TrimSpace(entry.MucusAppear) == ""

	switch {
	case enumDropped(entry.Flow, input.Flow, models.FlowNone),
		enumDropped(entry.SexActivity, input.SexActivity, NormalizeDaySexActivity("")),
		legacyMucusRead && enumDropped(entry.CervicalMucus, NormalizeDayCervicalMucus(entry.CervicalMucus), NormalizeDayCervicalMucus("")),
		enumDropped(entry.PregnancyTest, input.PregnancyTest, NormalizeDayPregnancyTest("")),
		enumDropped(entry.LHTest, input.LHTest, NormalizeDayLHTest("")):
		return true
	case entry.MucusSense != "" && !IsValidDayMucusSensation(entry.MucusSense),
		entry.MucusAppear != "" && !IsValidDayMucusAppearance(entry.MucusAppear):
		return true
	case entry.MoodRating != 0 && input.Mood == 0,
		entry.BBT != nil && input.BBT == nil,
		entry.BBTExcluded && !input.BBTExcluded,
		strings.TrimSpace(entry.BBTTime) != "" && input.BBTTimeMinutes == nil,
		strings.TrimSpace(entry.BBTSite) != "" && input.BBTSite == models.BBTSiteNone,
		entry.NewThermo && !input.NewThermometer:
		return true
	case (entry.CycleStart || entry.IsUncertain) && !input.IsPeriod,
		!cycleFactorsValid,
		input.Notes != entry.Notes:
		return true
	}
	return false
}

// reconcileSymptoms guarantees the built-in catalog exists, indexes it by
// normalized name, and creates any custom symptom named in the payload that is
// not already present. A name the symptom rules refuse (too long, reserved,
// invalid characters) is skipped, as an out-of-vocabulary field is: the day
// still imports without that association, and every later restore of the file
// refuses it the same way. Anything else fails the whole restore: a name that
// would be the (MaxImportCustomSymptoms+1)-th new row
// (ErrImportTooManyCustomSymptoms), and a storage failure (ErrImportWriteFailed).
// symptoms is the reconciler on the day-write transaction (symptomsOn), so a
// symptom is created only by an import whose owner-session check passed, and
// the rollback either refusal causes takes back every row created before it.
func reconcileSymptoms(ctx context.Context, symptoms ImportSymptomReconciler, userID uint, otherOriginals map[string]string) (map[string]uint, []models.SymptomType, error) {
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

	keys := make([]string, 0, len(otherOriginals))
	for key := range otherOriginals {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	createdCount := 0
	for _, key := range keys {
		if _, ok := catalogByKey[key]; ok {
			continue
		}
		created, err := symptoms.CreateSymptomForUser(ctx, userID, otherOriginals[key], "", "")
		if isSymptomValidationError(err) {
			continue
		}
		if err != nil {
			return nil, nil, ErrImportWriteFailed
		}
		// Checked after the create so a name the rules refuse never counts; the
		// row this create stored is taken back by the rollback the refusal causes.
		if createdCount >= MaxImportCustomSymptoms {
			return nil, nil, ErrImportTooManyCustomSymptoms
		}
		catalogByKey[normalizeSymptomNameKey(created.Name)] = created.ID
		createdCount++
	}

	return catalogByKey, builtins, nil
}

// writeDays creates the missing days atomically. Existing days are counted as
// skipped and left exactly as they are.
//
// Existing days are found with a single range read spanning the planned dates
// rather than one lookup per day, and the new rows are inserted with one batched
// Create instead of one INSERT per day — turning the previous O(n) round trips
// (up to ~40k for a full MaxImportEntries restore) into a bounded handful. The
// planner has already de-duplicated calendar days within the file, so the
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
		if onboardingStart != nil {
			if err := service.restoreOnboardingStart(ctx, txLogs, userID, *onboardingStart); err != nil {
				return ErrImportWriteFailed
			}
		}
		if len(planned) == 0 {
			return nil
		}
		existing, err := existingDayKeys(ctx, txLogs, userID, planned)
		if err != nil {
			return ErrImportWriteFailed
		}
		if err := validateNewDayObservations(planned, existing, now, location); err != nil {
			return err
		}
		// Custom symptoms are created only for days that will be written: a file
		// of days the owner already has imports nothing and leaves no symptom.
		symptoms, err := service.symptomsOn(txLogs)
		if err != nil {
			return ErrImportWriteFailed
		}
		catalogByKey, builtins, err := reconcileSymptoms(ctx, symptoms, userID, customSymptomNamesOfNewDays(planned, existing))
		if err != nil {
			return err
		}

		newEntries := make([]models.DailyLog, 0, len(planned))
		localSkipped, localAdjusted := 0, 0
		for _, day := range planned {
			if _, found := existing[CalendarDayKey(day.dayStart)]; found {
				localSkipped++
				continue
			}
			if day.adjusted || importCustomSymptomDropped(day.otherNames, catalogByKey) {
				localAdjusted++
			}

			symptomIDs := resolveImportSymptomIDs(day.flags, day.otherNames, builtins, catalogByKey)
			newEntries = append(newEntries, models.DailyLog{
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
			})
		}

		if err := dropCompetingImportedCycleStarts(ctx, txLogs, userID, newEntries); err != nil {
			return ErrImportWriteFailed
		}

		if err := txLogs.CreateBatch(ctx, newEntries); err != nil {
			return ErrImportWriteFailed
		}

		written = ImportResult{Added: len(newEntries), Skipped: localSkipped, Adjusted: localAdjusted}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}

	return written, nil
}

// dropCompetingImportedCycleStarts holds the file's cycle-start marks to the
// rule a day save holds: one start per period episode. An episode that already
// holds a stored start keeps it and loses the file's marks; otherwise the
// earliest marked day of the file keeps its mark. A dropped mark clears the
// day's uncertainty flag with it, as a replaced start does on a save.
func dropCompetingImportedCycleStarts(ctx context.Context, txLogs DayLogRepository, userID uint, newEntries []models.DailyLog) error {
	marked := make([]int, 0)
	for index := range newEntries {
		if newEntries[index].CycleStart {
			marked = append(marked, index)
		}
	}
	if len(marked) == 0 {
		return nil
	}
	stored, err := txLogs.ListByUser(ctx, userID)
	if err != nil {
		return err
	}

	combined := make([]models.DailyLog, 0, len(stored)+len(newEntries))
	combined = append(append(combined, stored...), newEntries...)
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
	for _, entry := range stored {
		if !entry.IsPeriod || !entry.CycleStart {
			continue
		}
		if cluster := clusterOf(entry.Date); cluster >= 0 {
			taken[cluster] = struct{}{}
		}
	}

	sort.SliceStable(marked, func(i, j int) bool {
		return newEntries[marked[i]].Date.Before(newEntries[marked[j]].Date)
	})
	for _, index := range marked {
		cluster := clusterOf(newEntries[index].Date)
		if cluster < 0 {
			continue
		}
		if _, held := taken[cluster]; held {
			newEntries[index].CycleStart = false
			newEntries[index].IsUncertain = false
			continue
		}
		taken[cluster] = struct{}{}
	}
	return nil
}

// existingDayKeys returns the set of calendar-day keys the owner already has
// among the planned dates. It issues one range read covering the min..max
// planned day and keeps only the days actually planned, so a sparse import that
// spans a wide range never mistakes an unrelated in-between day for a conflict.
func existingDayKeys(ctx context.Context, txLogs DayLogRepository, userID uint, planned []plannedImportDay) (map[string]struct{}, error) {
	minDay, maxDay := planned[0].dayStart, planned[0].dayStart
	wanted := make(map[string]struct{}, len(planned))
	for _, day := range planned {
		wanted[CalendarDayKey(day.dayStart)] = struct{}{}
		if day.dayStart.Before(minDay) {
			minDay = day.dayStart
		}
		if day.dayStart.After(maxDay) {
			maxDay = day.dayStart
		}
	}

	rows, err := txLogs.ListByUserDayRange(ctx, userID, minDay, maxDay.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}

	existing := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		key := CalendarDayKey(CalendarDay(row.Date, time.UTC))
		if _, ok := wanted[key]; ok {
			existing[key] = struct{}{}
		}
	}
	return existing, nil
}

// resolveImportSymptomIDs turns the exported symptom representation back into
// owner-scoped symptom IDs: built-in flags map through exportSymptomColumn to
// the matching catalog entry, and each custom name resolves through the
// (already reconciled) name index. All IDs originate from the owner's own
// catalog, so no cross-account reference is possible.
// importCustomSymptomDropped reports whether a day names a custom symptom that
// reconcileSymptoms refused, so the day is written without that link.
func importCustomSymptomDropped(otherNames []string, catalogByKey map[string]uint) bool {
	for _, name := range otherNames {
		key := normalizeSymptomNameKey(name)
		if key == "" {
			continue
		}
		if _, ok := catalogByKey[key]; !ok {
			return true
		}
	}
	return false
}

func resolveImportSymptomIDs(flags ExportSymptomFlags, otherNames []string, builtins []models.SymptomType, catalogByKey map[string]uint) []uint {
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

	for _, name := range otherNames {
		key := normalizeSymptomNameKey(name)
		if key == "" {
			continue
		}
		if id, ok := catalogByKey[key]; ok {
			set[id] = struct{}{}
		}
	}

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
