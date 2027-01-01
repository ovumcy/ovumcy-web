package services

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const exportDateLayout = "2006-01-02"

// ExportCSVHeaders returns the CSV header row as a fresh slice. It is a copy
// on purpose: the header row is the export's schema, and it used to be an
// exported package-level slice handed straight to the writer, so one consumer
// writing into it would have relabelled or malformed every export in the
// process — concurrent ones included — with no boundary to catch it.
func ExportCSVHeaders() []string {
	headers := make([]string, len(exportCSVHeaders))
	copy(headers, exportCSVHeaders)
	return headers
}

var exportCSVHeaders = []string{
	"Date",
	"Period",
	"Flow",
	"Mood rating",
	"Sex activity",
	"BBT (C)",
	"Cervical mucus",
	"Cramps",
	"Headache",
	"Acne",
	"Mood",
	"Bloating",
	"Fatigue",
	"Breast tenderness",
	"Back pain",
	"Nausea",
	"Spotting",
	"Irritability",
	"Insomnia",
	"Food cravings",
	"Diarrhea",
	"Constipation",
	"Swelling",
	"Cycle factors",
	"Other",
	"Notes",
	"Pregnancy test",
	"Cycle start",
	"Uncertain",
	"LH test",
	"BBT excluded",
	"BBT time",
	"BBT site",
	"New thermometer",
	"Mucus sensation",
	"Mucus appearance",
	"Cycle number",
	"Cycle day",
}

// exportSymptomColumnsByName maps a symptom's name onto the built-in KEY whose
// export column it fills. It is derived from the catalog rather than written
// out beside it: the hand-written table had one name too many — both "Mood
// swings" and "Mood" resolved to the built-in Mood column, though only the
// first is a built-in name and "Mood" is a name an owner's own symptom may
// carry, since it is not among BuiltinSymptomReservedNames. That symptom was
// then exported as the built-in AND dropped from other_symptoms (a matched
// name never reaches that set), so a re-import restored a different symptom
// with nothing signalling the substitution.
var exportSymptomColumnsByName = buildExportSymptomColumnIndex()

func buildExportSymptomColumnIndex() map[string]string {
	builtins := models.DefaultBuiltinSymptoms()
	index := make(map[string]string, len(builtins))
	for _, builtin := range builtins {
		index[strings.ToLower(strings.TrimSpace(builtin.Name))] = builtin.Key
	}
	return index
}

// exportSymptomFlagSetters is keyed on the built-in catalog KEY, one entry per
// built-in — the bijection TestExportSymptomColumnsAreABijectionOntoTheBuiltin
// Catalog pins. Anything that is not a built-in key is an other symptom.
var exportSymptomFlagSetters = map[string]func(*ExportSymptomFlags){
	"cramps": func(flags *ExportSymptomFlags) {
		flags.Cramps = true
	},
	"headache": func(flags *ExportSymptomFlags) {
		flags.Headache = true
	},
	"acne": func(flags *ExportSymptomFlags) {
		flags.Acne = true
	},
	"mood_swings": func(flags *ExportSymptomFlags) {
		flags.Mood = true
	},
	"bloating": func(flags *ExportSymptomFlags) {
		flags.Bloating = true
	},
	"fatigue": func(flags *ExportSymptomFlags) {
		flags.Fatigue = true
	},
	"breast_tenderness": func(flags *ExportSymptomFlags) {
		flags.BreastTenderness = true
	},
	"back_pain": func(flags *ExportSymptomFlags) {
		flags.BackPain = true
	},
	"nausea": func(flags *ExportSymptomFlags) {
		flags.Nausea = true
	},
	"spotting": func(flags *ExportSymptomFlags) {
		flags.Spotting = true
	},
	"irritability": func(flags *ExportSymptomFlags) {
		flags.Irritability = true
	},
	"insomnia": func(flags *ExportSymptomFlags) {
		flags.Insomnia = true
	},
	"food_cravings": func(flags *ExportSymptomFlags) {
		flags.FoodCravings = true
	},
	"diarrhea": func(flags *ExportSymptomFlags) {
		flags.Diarrhea = true
	},
	"constipation": func(flags *ExportSymptomFlags) {
		flags.Constipation = true
	},
	"swelling": func(flags *ExportSymptomFlags) {
		flags.Swelling = true
	},
}

type ExportDayReader interface {
	FetchAllLogsForUser(ctx context.Context, userID uint) ([]models.DailyLog, error)
	FetchLogsForOptionalRange(ctx context.Context, userID uint, from *time.Time, to *time.Time, location *time.Location) ([]models.DailyLog, error)
}

type ExportSymptomReader interface {
	FetchSymptoms(ctx context.Context, userID uint) ([]models.SymptomType, error)
}

type ExportService struct {
	days     ExportDayReader
	symptoms ExportSymptomReader
	// names are the symptom names one file keeps, set for the service that reads
	// its parts (OpenDays). Nil reads the catalogue anew for every build.
	names *exportSymptomNames
}

type ExportSummary struct {
	TotalEntries int
	HasData      bool
	DateFrom     string
	DateTo       string
}

type ExportSymptomFlags struct {
	Cramps           bool `json:"cramps"`
	Headache         bool `json:"headache"`
	Acne             bool `json:"acne"`
	Mood             bool `json:"mood"`
	Bloating         bool `json:"bloating"`
	Fatigue          bool `json:"fatigue"`
	BreastTenderness bool `json:"breast_tenderness"`
	BackPain         bool `json:"back_pain"`
	Nausea           bool `json:"nausea"`
	Spotting         bool `json:"spotting"`
	Irritability     bool `json:"irritability"`
	Insomnia         bool `json:"insomnia"`
	FoodCravings     bool `json:"food_cravings"`
	Diarrhea         bool `json:"diarrhea"`
	Constipation     bool `json:"constipation"`
	Swelling         bool `json:"swelling"`
}

type ExportJSONEntry struct {
	Date          string             `json:"date"`
	Period        bool               `json:"period"`
	CycleStart    bool               `json:"cycle_start"`
	IsUncertain   bool               `json:"is_uncertain"`
	Flow          string             `json:"flow"`
	MoodRating    int                `json:"mood_rating"`
	SexActivity   string             `json:"sex_activity"`
	BBT           *float64           `json:"bbt,omitempty"`
	BBTExcluded   bool               `json:"bbt_excluded"`
	BBTTime       string             `json:"bbt_time"`
	BBTSite       string             `json:"bbt_site"`
	NewThermo     bool               `json:"new_thermometer"`
	CervicalMucus string             `json:"cervical_mucus"`
	MucusSense    string             `json:"mucus_sensation"`
	MucusAppear   string             `json:"mucus_appearance"`
	PregnancyTest string             `json:"pregnancy_test"`
	LHTest        string             `json:"lh_test"`
	CycleFactors  []string           `json:"cycle_factors"`
	Symptoms      ExportSymptomFlags `json:"symptoms"`
	OtherSymptoms []string           `json:"other_symptoms"`
	Notes         string             `json:"notes"`
	CycleNumber   int                `json:"cycle_number,omitempty"`
	CycleDay      int                `json:"cycle_day,omitempty"`
}

type ExportCSVRow struct {
	Date          string
	Period        bool
	CycleStart    bool
	IsUncertain   bool
	Flow          string
	MoodRating    int
	SexActivity   string
	BBT           *float64
	BBTExcluded   bool
	BBTTime       string
	BBTSite       string
	NewThermo     bool
	CervicalMucus string
	MucusSense    string
	MucusAppear   string
	PregnancyTest string
	LHTest        string
	CycleFactors  []string
	Symptoms      ExportSymptomFlags
	OtherSymptoms []string
	Notes         string
	CycleNumber   int
	CycleDay      int
}

func NewExportService(days ExportDayReader, symptoms ExportSymptomReader) *ExportService {
	return &ExportService{
		days:     days,
		symptoms: symptoms,
	}
}

func (service *ExportService) LoadDataForRange(ctx context.Context, userID uint, from *time.Time, to *time.Time, location *time.Location) ([]models.DailyLog, map[uint]string, error) {
	logs, err := service.days.FetchLogsForOptionalRange(ctx, userID, from, to, location)
	if err != nil {
		return nil, nil, err
	}

	names := service.names
	if names == nil {
		names, _, err = readExportSymptomNames(ctx, service.symptoms, userID)
	} else {
		err = names.addNamedBy(ctx, service.symptoms, userID, logs)
	}
	if err != nil {
		return nil, nil, err
	}

	return logs, names.byID, nil
}

func (service *ExportService) BuildSummary(ctx context.Context, userID uint, from *time.Time, to *time.Time, _ *time.Location) (ExportSummary, error) {
	logs, err := service.days.FetchAllLogsForUser(ctx, userID)
	if err != nil {
		return ExportSummary{}, err
	}
	return summarizeExportLogs(exportLogsInRange(logs, from, to)), nil
}

// BuildSummaryHistoryAndWindow returns two aggregates over ONE read of the
// owner's entries: the whole history, and the part of it up to and including
// the `through` calendar day. The settings page needs exactly that pair — the
// export panel's selectable bounds come from everything the owner has, its
// default window stops at today — and asking BuildSummary twice fetched and
// materialized every daily_logs row twice on every settings render, on a page
// that displays neither figure until the panel is opened. The narrowing is
// applied here, over rows already in hand, instead of as a second query.
func (service *ExportService) BuildSummaryHistoryAndWindow(ctx context.Context, userID uint, through time.Time, _ *time.Location) (ExportSummary, ExportSummary, error) {
	logs, err := service.days.FetchAllLogsForUser(ctx, userID)
	if err != nil {
		return ExportSummary{}, ExportSummary{}, err
	}

	window := make([]models.DailyLog, 0, len(logs))
	for _, logEntry := range logs {
		// DailyLog.Date is a UTC-midnight date-only value and `through` is a
		// calendar day resolved in the request location, so the two are ordered
		// as calendar days rather than as instants: compared directly, every
		// non-UTC zone would move the boundary by a day (day_utils.go).
		if CalendarDaysBetween(logEntry.Date, through) >= 0 {
			window = append(window, logEntry)
		}
	}

	return summarizeExportLogs(logs), summarizeExportLogs(window), nil
}

// summarizeExportLogs reduces a set of entries to the count and the calendar
// range the export surfaces quote.
func summarizeExportLogs(logs []models.DailyLog) ExportSummary {
	if len(logs) == 0 {
		return ExportSummary{}
	}

	first := logs[0].Date
	last := logs[0].Date
	for _, logEntry := range logs[1:] {
		if logEntry.Date.Before(first) {
			first = logEntry.Date
		}
		if logEntry.Date.After(last) {
			last = logEntry.Date
		}
	}

	// first/last come from DailyLog.Date, which migration 019 canonicalizes to
	// UTC-midnight. DateAtLocation() applies .In(location) and would shift the
	// calendar day backward by one for negative-offset zones (Pago_Pago,
	// Adak, …) — see the explicit warning in day_utils.go. Use CalendarDayKey
	// to read the stored calendar components verbatim instead.
	return ExportSummary{
		TotalEntries: len(logs),
		HasData:      true,
		DateFrom:     CalendarDayKey(first),
		DateTo:       CalendarDayKey(last),
	}
}

func (service *ExportService) BuildJSONEntries(ctx context.Context, userID uint, from *time.Time, to *time.Time, location *time.Location) ([]ExportJSONEntry, error) {
	logs, symptomNames, err := service.LoadDataForRange(ctx, userID, from, to, location)
	if err != nil {
		return nil, err
	}

	entries := make([]ExportJSONEntry, 0, len(logs))
	for _, logEntry := range logs {
		flags, other := buildExportSymptomFlags(logEntry.SymptomIDs, symptomNames)
		entries = append(entries, ExportJSONEntry{
			Date:          CalendarDayKey(logEntry.Date),
			Period:        logEntry.IsPeriod,
			CycleStart:    logEntry.CycleStart,
			IsUncertain:   logEntry.IsUncertain,
			Flow:          normalizeExportFlow(logEntry.Flow),
			MoodRating:    normalizeExportMood(logEntry.Mood),
			SexActivity:   NormalizeDaySexActivity(logEntry.SexActivity),
			BBT:           normalizeExportBBT(logEntry.BBT),
			BBTExcluded:   exportBBTExcluded(logEntry),
			BBTTime:       FormatDayBBTTime(exportBBTDetails(logEntry).TimeMinutes),
			BBTSite:       exportBBTDetails(logEntry).Site,
			NewThermo:     exportBBTDetails(logEntry).NewThermometer,
			CervicalMucus: exportCervicalMucus(logEntry),
			MucusSense:    exportMucusSensation(logEntry),
			MucusAppear:   exportMucusAppearance(logEntry),
			PregnancyTest: NormalizeDayPregnancyTest(logEntry.PregnancyTest),
			LHTest:        NormalizeDayLHTest(logEntry.LHTest),
			CycleFactors:  normalizeExportCycleFactorKeys(logEntry.CycleFactorKeys),
			Symptoms:      flags,
			OtherSymptoms: other,
			Notes:         logEntry.Notes,
		})
	}
	return entries, nil
}

func (service *ExportService) BuildCSVRows(ctx context.Context, userID uint, from *time.Time, to *time.Time, location *time.Location) ([]ExportCSVRow, error) {
	logs, symptomNames, err := service.LoadDataForRange(ctx, userID, from, to, location)
	if err != nil {
		return nil, err
	}

	rows := make([]ExportCSVRow, 0, len(logs))
	for _, logEntry := range logs {
		flags, other := buildExportSymptomFlags(logEntry.SymptomIDs, symptomNames)
		rows = append(rows, ExportCSVRow{
			Date:          CalendarDayKey(logEntry.Date),
			Period:        logEntry.IsPeriod,
			CycleStart:    logEntry.CycleStart,
			IsUncertain:   logEntry.IsUncertain,
			Flow:          csvFlowLabel(logEntry.Flow),
			MoodRating:    normalizeExportMood(logEntry.Mood),
			SexActivity:   csvSexActivityLabel(logEntry.SexActivity),
			BBT:           normalizeExportBBT(logEntry.BBT),
			BBTExcluded:   exportBBTExcluded(logEntry),
			BBTTime:       FormatDayBBTTime(exportBBTDetails(logEntry).TimeMinutes),
			BBTSite:       exportBBTDetails(logEntry).Site,
			NewThermo:     exportBBTDetails(logEntry).NewThermometer,
			CervicalMucus: csvCervicalMucusLabel(exportCervicalMucus(logEntry)),
			MucusSense:    csvMucusSensationLabel(exportMucusSensation(logEntry)),
			MucusAppear:   csvMucusAppearanceLabel(exportMucusAppearance(logEntry)),
			PregnancyTest: csvPregnancyTestLabel(logEntry.PregnancyTest),
			LHTest:        csvLHTestLabel(logEntry.LHTest),
			CycleFactors:  csvCycleFactorLabels(logEntry.CycleFactorKeys),
			Symptoms:      flags,
			OtherSymptoms: other,
			Notes:         logEntry.Notes,
		})
	}
	return rows, nil
}

// ExportOnboardingStart is the owner's stored start (users.last_period_start),
// a cycle boundary of its own, as the export's calendar date. It is empty when
// the account holds none, or when a requested range leaves the date out — the
// range limits what leaves the instance, so the start follows it like a day does.
func ExportOnboardingStart(user *models.User, from *time.Time, to *time.Time) string {
	if user == nil || user.LastPeriodStart == nil || user.LastPeriodStart.IsZero() {
		return ""
	}
	day := dateOnly(*user.LastPeriodStart)
	if !exportRangeHoldsDay(from, to, day) {
		return ""
	}
	return day.Format(exportDateLayout)
}

// WithOnboardingStartRow marks cycle_start on the onboarding date in the CSV
// rows, adding a bare row (date and cycle_start only) in date order when no day
// was logged on it. An empty onboardingStart leaves the rows as they are.
func WithOnboardingStartRow(rows []ExportCSVRow, onboardingStart string) []ExportCSVRow {
	if onboardingStart == "" {
		return rows
	}
	position := len(rows)
	for index := range rows {
		if rows[index].Date == onboardingStart {
			rows[index].CycleStart = true
			return rows
		}
		if rows[index].Date > onboardingStart {
			position = index
			break
		}
	}
	rows = append(rows, ExportCSVRow{})
	copy(rows[position+1:], rows[position:])
	rows[position] = ExportCSVRow{Date: onboardingStart, CycleStart: true}
	return rows
}

func (row ExportCSVRow) Columns() []string {
	cycleFactors := sanitizeCSVTextList(row.CycleFactors)
	otherSymptoms := sanitizeCSVTextList(row.OtherSymptoms)
	notes := sanitizeCSVTextCell(row.Notes)

	return []string{
		row.Date,
		csvYesNo(row.Period),
		row.Flow,
		csvMoodRating(row.MoodRating),
		row.SexActivity,
		csvBBTValue(row.BBT),
		row.CervicalMucus,
		csvYesNo(row.Symptoms.Cramps),
		csvYesNo(row.Symptoms.Headache),
		csvYesNo(row.Symptoms.Acne),
		csvYesNo(row.Symptoms.Mood),
		csvYesNo(row.Symptoms.Bloating),
		csvYesNo(row.Symptoms.Fatigue),
		csvYesNo(row.Symptoms.BreastTenderness),
		csvYesNo(row.Symptoms.BackPain),
		csvYesNo(row.Symptoms.Nausea),
		csvYesNo(row.Symptoms.Spotting),
		csvYesNo(row.Symptoms.Irritability),
		csvYesNo(row.Symptoms.Insomnia),
		csvYesNo(row.Symptoms.FoodCravings),
		csvYesNo(row.Symptoms.Diarrhea),
		csvYesNo(row.Symptoms.Constipation),
		csvYesNo(row.Symptoms.Swelling),
		cycleFactors,
		otherSymptoms,
		notes,
		row.PregnancyTest,
		csvYesNo(row.CycleStart),
		csvYesNo(row.IsUncertain),
		row.LHTest,
		csvYesNo(row.BBTExcluded),
		row.BBTTime,
		row.BBTSite,
		csvYesNo(row.NewThermo),
		row.MucusSense,
		row.MucusAppear,
		csvCycleDay(row.CycleNumber),
		csvCycleDay(row.CycleDay),
	}
}

// The one-field cervical_mucus is exported derived from the pair, the value a
// day save writes, so the three columns of a day always agree.
func exportCervicalMucus(logEntry models.DailyLog) string {
	return DeriveCervicalMucus(storedDayMucus(logEntry))
}

func exportMucusSensation(logEntry models.DailyLog) string {
	sensation, _ := storedDayMucus(logEntry)
	return sensation
}

func exportMucusAppearance(logEntry models.DailyLog) string {
	_, appearance := storedDayMucus(logEntry)
	return appearance
}

// exportBBTDetails carries the measurement details only beside the reading the
// export carries, by the rule a day save keeps them.
func exportBBTDetails(logEntry models.DailyLog) dayBBTDetails {
	return normalizeDayBBTDetails(normalizeExportBBT(logEntry.BBT), storedDayBBTDetails(logEntry))
}

// exportBBTExcluded carries the owner's exclusion only beside the reading the
// export carries, so a file never states an exclusion of nothing.
func exportBBTExcluded(logEntry models.DailyLog) bool {
	return normalizeDayBBTExcluded(normalizeExportBBT(logEntry.BBT), logEntry.BBTExcluded)
}

func buildExportSymptomFlags(symptomIDs []uint, symptomNames map[uint]string) (ExportSymptomFlags, []string) {
	flags := ExportSymptomFlags{}
	otherSet := make(map[string]struct{})

	for _, symptomID := range symptomIDs {
		name, ok := symptomNames[symptomID]
		if !ok {
			continue
		}

		if setExportSymptomFlag(&flags, exportSymptomColumn(name)) {
			continue
		}

		trimmed := strings.TrimSpace(name)
		if trimmed != "" {
			otherSet[trimmed] = struct{}{}
		}
	}

	other := make([]string, 0, len(otherSet))
	for name := range otherSet {
		other = append(other, name)
	}
	sort.Strings(other)

	return flags, other
}

func setExportSymptomFlag(flags *ExportSymptomFlags, column string) bool {
	setter, ok := exportSymptomFlagSetters[column]
	if !ok {
		return false
	}
	setter(flags)
	return true
}

func exportSymptomColumn(name string) string {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if column, ok := exportSymptomColumnsByName[normalized]; ok {
		return column
	}
	return "other"
}

func csvYesNo(value bool) string {
	if value {
		return "Yes"
	}
	return "No"
}

func csvFlowLabel(flow string) string {
	switch strings.ToLower(strings.TrimSpace(flow)) {
	case models.FlowSpotting:
		return "Spotting"
	case models.FlowLight:
		return "Light"
	case models.FlowMedium:
		return "Medium"
	case models.FlowHeavy:
		return "Heavy"
	default:
		return "None"
	}
}

func normalizeExportFlow(flow string) string {
	switch strings.ToLower(strings.TrimSpace(flow)) {
	case models.FlowSpotting:
		return models.FlowSpotting
	case models.FlowLight:
		return models.FlowLight
	case models.FlowMedium:
		return models.FlowMedium
	case models.FlowHeavy:
		return models.FlowHeavy
	default:
		return models.FlowNone
	}
}

func normalizeExportMood(value int) int {
	if value >= MinDayMood && value <= MaxDayMood {
		return value
	}
	return 0
}

// normalizeExportBBT canonicalizes a stored BBT for export/import: an
// unmeasured (nil) or out-of-range value becomes nil so it is emitted as
// absent, and a valid reading is passed through. Combined with the
// `omitempty` tag on the export entry, an unmeasured day carries no `bbt` key.
// Export emits the stored value as it is; the import side rounds what it
// accepts (normalizeImportEntryInput).
func normalizeExportBBT(value *float64) *float64 {
	if value == nil || !IsValidDayBBT(value) {
		return nil
	}
	return value
}

func csvMoodRating(value int) string {
	if value <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", value)
}

func csvSexActivityLabel(value string) string {
	switch NormalizeDaySexActivity(value) {
	case models.SexActivityProtected:
		return "Protected"
	case models.SexActivityUnprotected:
		return "Unprotected"
	default:
		return "None"
	}
}

// csvBBTValue keeps the historical CSV cell shape for an unmeasured reading: an
// empty cell (never "0"). A measured value renders with two decimals.
func csvBBTValue(value *float64) string {
	normalized := normalizeExportBBT(value)
	if normalized == nil {
		return ""
	}
	return fmt.Sprintf("%.2f", *normalized)
}

func csvCervicalMucusLabel(value string) string {
	switch NormalizeDayCervicalMucus(value) {
	case models.CervicalMucusDry:
		return "Dry"
	case models.CervicalMucusMoist:
		return "Moist"
	case models.CervicalMucusCreamy:
		return "Creamy"
	case models.CervicalMucusEggWhite:
		return "Egg white"
	default:
		return "None"
	}
}

func csvMucusSensationLabel(value string) string {
	switch NormalizeDayMucusSensation(value) {
	case models.MucusSensationDry:
		return "Dry"
	case models.MucusSensationMoist:
		return "Moist"
	case models.MucusSensationWet:
		return "Wet"
	default:
		return "None"
	}
}

func csvMucusAppearanceLabel(value string) string {
	switch NormalizeDayMucusAppearance(value) {
	case models.MucusAppearanceCreamy:
		return "Creamy"
	case models.MucusAppearanceStretchy:
		return "Stretchy"
	default:
		return "None"
	}
}

func csvPregnancyTestLabel(value string) string {
	switch NormalizeDayPregnancyTest(value) {
	case models.PregnancyTestNegative:
		return "Negative"
	case models.PregnancyTestPositive:
		return "Positive"
	default:
		return "None"
	}
}

// csvLHTestLabel leaves the cell empty for "no result", unlike the older
// pregnancy test column: an empty cell is what the mobile app writes, and a
// day with no LH test is the common case.
func csvLHTestLabel(value string) string {
	switch NormalizeDayLHTest(value) {
	case models.LHTestNegative:
		return "Negative"
	case models.LHTestPositive:
		return "Positive"
	default:
		return ""
	}
}

func normalizeExportCycleFactorKeys(keys []string) []string {
	normalized, _ := NormalizeDayCycleFactorKeys(keys)
	result := make([]string, len(normalized))
	copy(result, normalized)
	return result
}

func csvCycleFactorLabels(keys []string) []string {
	normalized, _ := NormalizeDayCycleFactorKeys(keys)
	labels := make([]string, 0, len(normalized))
	for _, key := range normalized {
		labels = append(labels, csvCycleFactorLabel(key))
	}
	return labels
}

func csvCycleFactorLabel(key string) string {
	switch key {
	case models.CycleFactorStress:
		return "Stress"
	case models.CycleFactorIllness:
		return "Illness"
	case models.CycleFactorTravel:
		return "Travel"
	case models.CycleFactorSleepDisruption:
		return "Sleep disruption"
	case models.CycleFactorMedicationChange:
		return "Medication change"
	case models.CycleFactorAlcohol:
		return "Alcohol"
	default:
		return ""
	}
}
