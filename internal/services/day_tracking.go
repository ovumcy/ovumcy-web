package services

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const (
	TemperatureUnitCelsius    = "c"
	TemperatureUnitFahrenheit = "f"
	DefaultTemperatureUnit    = TemperatureUnitCelsius

	MinDayBBTCelsius = 34.0
	MaxDayBBTCelsius = 43.0

	// bbtStoredScale is the canonical stored precision for a BBT reading:
	// ten-thousandths of a degree Celsius. bbtStoredGridValue is the one
	// rounding onto that grid; roundStoredTemperatureValue and the shift
	// detector's comparisons (cycle_signals.go) both go through it.
	bbtStoredScale = 10000
)

func NormalizeDaySexActivity(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.SexActivityProtected:
		return models.SexActivityProtected
	case models.SexActivityUnprotected:
		return models.SexActivityUnprotected
	default:
		return models.SexActivityNone
	}
}

// DaySexActivity, DayPregnancyTest, DayLHTest, DayFlow and DayBBTSite are a
// stored day's values as reads show them, never the raw columns: a row may
// hold ' NONE ' or 'Positive'.
func DaySexActivity(entry models.DailyLog) string {
	return NormalizeDaySexActivity(entry.SexActivity)
}

func DayPregnancyTest(entry models.DailyLog) string {
	return NormalizeDayPregnancyTest(entry.PregnancyTest)
}

func DayLHTest(entry models.DailyLog) string {
	return NormalizeDayLHTest(entry.LHTest)
}

func DayFlow(entry models.DailyLog) string {
	return NormalizeDayFlow(entry.Flow)
}

func DayBBTSite(entry models.DailyLog) string {
	return NormalizeDayBBTSite(entry.BBTSite)
}

func IsValidDaySexActivity(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", models.SexActivityNone, models.SexActivityProtected, models.SexActivityUnprotected:
		return true
	default:
		return false
	}
}

func NormalizeDayCervicalMucus(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.CervicalMucusDry:
		return models.CervicalMucusDry
	case models.CervicalMucusMoist:
		return models.CervicalMucusMoist
	case models.CervicalMucusCreamy:
		return models.CervicalMucusCreamy
	case models.CervicalMucusEggWhite:
		return models.CervicalMucusEggWhite
	default:
		return models.CervicalMucusNone
	}
}

func IsValidDayCervicalMucus(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", models.CervicalMucusNone, models.CervicalMucusDry, models.CervicalMucusMoist, models.CervicalMucusCreamy, models.CervicalMucusEggWhite:
		return true
	default:
		return false
	}
}

func NormalizeDayPregnancyTest(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.PregnancyTestNegative:
		return models.PregnancyTestNegative
	case models.PregnancyTestPositive:
		return models.PregnancyTestPositive
	default:
		return models.PregnancyTestNone
	}
}

func IsValidDayPregnancyTest(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", models.PregnancyTestNone, models.PregnancyTestNegative, models.PregnancyTestPositive:
		return true
	default:
		return false
	}
}

func NormalizeDayLHTest(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case models.LHTestNegative:
		return models.LHTestNegative
	case models.LHTestPositive:
		return models.LHTestPositive
	default:
		return models.LHTestNone
	}
}

func IsValidDayLHTest(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", models.LHTestNone, models.LHTestNegative, models.LHTestPositive:
		return true
	default:
		return false
	}
}

// IsValidDayBBT reports whether a basal body temperature value is acceptable
// for storage. A nil pointer means "not measured" and is always valid; a
// measured value is valid only inside the physiological range. There is no
// sentinel: an unmeasured reading is nil, not 0.
func IsValidDayBBT(value *float64) bool {
	if value == nil {
		return true
	}
	return *value >= MinDayBBTCelsius && *value <= MaxDayBBTCelsius
}

// IsRecognisedTemperatureUnit reports whether a save may carry raw: an omitted
// unit (the full-snapshot default, c) or one of the two real values.
func IsRecognisedTemperatureUnit(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TemperatureUnitCelsius, TemperatureUnitFahrenheit:
		return true
	default:
		return false
	}
}

func NormalizeTemperatureUnit(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TemperatureUnitFahrenheit:
		return TemperatureUnitFahrenheit
	default:
		return TemperatureUnitCelsius
	}
}

func TemperatureUnitSymbol(unit string) string {
	switch NormalizeTemperatureUnit(unit) {
	case TemperatureUnitFahrenheit:
		return "°F"
	default:
		return "°C"
	}
}

func TemperatureUnitRange(unit string) (float64, float64) {
	switch NormalizeTemperatureUnit(unit) {
	case TemperatureUnitFahrenheit:
		return roundTemperatureValue(celsiusToFahrenheit(MinDayBBTCelsius)), roundTemperatureValue(celsiusToFahrenheit(MaxDayBBTCelsius))
	default:
		return MinDayBBTCelsius, MaxDayBBTCelsius
	}
}

func FormatDayBBTForInput(value *float64, unit string) string {
	normalized := normalizeStoredDayBBT(value)
	if normalized == nil {
		return ""
	}
	if NormalizeTemperatureUnit(unit) == TemperatureUnitFahrenheit {
		return fmt.Sprintf("%.2f", roundTemperatureValue(celsiusToFahrenheit(*normalized)))
	}
	return fmt.Sprintf("%.2f", *normalized)
}

// FormatDayBBTForInputLocalized is the editor field's value: the account's unit
// at two decimals with trailing zeros trimmed (98.60 reads 98,6, 36.75 stays
// 36,75) and the language's decimal separator, so the field shows the form the
// owner typed. Every reader of the field takes either separator: the save
// parses a comma (ParseDayBBTRawWithUnit) and the field script keeps the
// separator named by data-temperature-separator.
func FormatDayBBTForInputLocalized(language string, value *float64, unit string) string {
	text := FormatDayBBTForInput(value, unit)
	if text == "" {
		return ""
	}
	text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	return localizeDecimalSeparator(language, text)
}

// TemperatureInputSeparator is the decimal separator the editor field keeps for
// a language, named on the field for its script.
func TemperatureInputSeparator(language string) string {
	return decimalSeparatorFor(language)
}

// FormatDayBBTForDisplay is the read-only form of a day's temperature: the
// account's unit, the language's decimal separator and the one precision the
// stats page prints, so a summary and a chart never disagree. The editor field
// has its own form, FormatDayBBTForInputLocalized.
func FormatDayBBTForDisplay(language string, value *float64, unit string) string {
	normalized := normalizeStoredDayBBT(value)
	if normalized == nil {
		return ""
	}
	if NormalizeTemperatureUnit(unit) == TemperatureUnitFahrenheit {
		return FormatLocalizedNumber(language, roundTemperatureValue(celsiusToFahrenheit(*normalized)))
	}
	return FormatLocalizedNumber(language, *normalized)
}

// ParseDayBBTRawWithUnit parses a raw temperature form field into a nullable
// stored value. An empty field means "not measured" and yields nil; a parsed
// value is normalized (and unit-converted) and returned as a pointer.
func ParseDayBBTRawWithUnit(raw string, unit string) (*float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	normalized := strings.ReplaceAll(trimmed, ",", ".")
	value, err := strconv.ParseFloat(normalized, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid day bbt: %w", err)
	}
	return ConvertDayBBTToStorage(&value, unit), nil
}

// ConvertDayBBTToStorage is the INPUT gate for a temperature: it takes what the
// owner typed, in the account's own unit, and answers that value converted to
// Celsius and rounded onto the stored grid — or nil for "not measured". It
// judges nothing beyond the sentinel: 32 °F comes back as a pointer to 0.0 and
// 20 °F as one to -6.6667, both of them readings left for IsValidDayBBT to
// refuse. So the order is fixed, convert HERE and validate after, and a caller
// that validates first is judging a number in the wrong unit.
//
// Both transports go through it before NormalizeDayEntryInput judges the
// result, the form via ParseDayBBTRawWithUnit's string parse and the JSON bind
// with the float encoding/json gave it, so neither writes whatever unit the
// caller sent straight to storage and both round identically.
//
// The "not measured" sentinel is read HERE, in the unit that was typed, and
// this is the only place entitled to read it. A non-positive entry is the owner
// saying nothing was measured; anything above it is a reading, and the
// physiological range (IsValidDayBBT) is what then accepts or refuses it. Read
// after the conversion instead, that same test swallowed every Fahrenheit entry
// in (0, 32] as well — 20 °F is not an empty field, it is an impossible
// reading — and the day was saved with a null temperature and no word to the
// owner. This is the one full statement of that placement; the tests, the
// changelog and the spec point back here.
//
// A non-finite entry is neither answer and is handed on as it stands, so the
// range refuses it — which makes validation a PRECONDITION of every caller:
// what comes back is a value in stored units, not a value fit to store, and the
// two callers here both reach NormalizeDayEntryInput before anything is written. Without that, -Inf would BE the sentinel — it is
// non-positive — and a value no thermometer can produce would be filed as the
// owner's "nothing measured", while NaN, non-positive under no comparison, was
// already refused. Same input, opposite outcomes, on the sign of an infinity.
func ConvertDayBBTToStorage(value *float64, unit string) *float64 {
	if value == nil {
		return nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) {
		nonFinite := *value
		return &nonFinite
	}
	if *value <= 0 {
		return nil
	}
	converted := *value
	if NormalizeTemperatureUnit(unit) == TemperatureUnitFahrenheit {
		converted = fahrenheitToCelsius(converted)
	}
	rounded := roundStoredTemperatureValue(converted)
	return &rounded
}

// normalizeStoredDayBBT rounds an already-Celsius value onto the stored grid
// and answers nil for a non-measurement. Its two halves are reached very
// differently.
//
// The nil half runs on every ordinary path: a day saved without a temperature
// (NormalizeDayEntryInput's closing pass, day_input.go), a restored file whose
// reading the import already emptied (normalizeExportBBT, import_service.go),
// and a row the day form renders as an empty field (FormatDayBBTForInput).
//
// The non-positive half is a floor rather than a live path. Migration 024
// rewrote the legacy 0 sentinel to NULL on both engines
// (migrations/024_daily_logs_bbt_nullable.sql and its postgres twin), and since
// the "not measured" answer moved into the owner's own unit no writer can store
// a non-positive value at all — a save is refused by IsValidDayBBT one step
// earlier, an import emptied by normalizeExportBBT. It stays for the row that
// arrives from outside those writers: a backup taken before 024, a database
// edited by hand. Such a row has to render as an empty field, not as a
// measurement of zero. Regression:
// TestFormatDayBBTForInputRendersALegacyZeroAsNotMeasured.
//
// Because it runs after any conversion and never learns the owner's unit, it
// cannot be the place the sentinel is judged — ConvertDayBBTToStorage says why.
func normalizeStoredDayBBT(value *float64) *float64 {
	if value == nil || *value <= 0 {
		return nil
	}
	rounded := roundStoredTemperatureValue(*value)
	return &rounded
}

// roundStoredTemperatureValue rounds a reading to its canonical STORED form.
// Storage is always Celsius, and it keeps more decimals than either unit
// displays on purpose: a reading entered in Fahrenheit is converted before it
// is stored, and one step of 0.01 °F is 0.0056 °C, so a stored value rounded to
// the two Celsius decimals the form shows cannot represent what the owner
// typed. It came back one hundredth of a degree away after every save — a
// recorded measurement altered without notice, far below the 0.1-0.5 °F shift a
// BBT chart is read for and therefore invisible to every other check. Four
// decimals keep every 0.01 °F step distinct and exactly recoverable, while
// still collapsing the float noise the conversion produces.
func roundStoredTemperatureValue(value float64) float64 {
	return bbtStoredGridValue(value) / bbtStoredScale
}

// bbtStoredGridValue is the one rounding onto the stored grid: the reading as
// a whole number of bbtStoredScale-ths, kept as float64 so whatever the form
// parser lets through (NaN, 1e300) stays a defined value for IsValidDayBBT to
// refuse rather than an out-of-range int64 conversion.
func bbtStoredGridValue(value float64) float64 {
	return math.Round(value * bbtStoredScale)
}

// bbtStoredUnits is bbtStoredGridValue as an integer, for values already known
// to be finite and small: readings that passed IsValidDayBBT, and the margin
// constant. Comparisons in these units are exact where a float64 addition is
// not: 36.2 + 0.2 is 36.400000000000006, one ULP above a third day recorded
// as 36.4.
func bbtStoredUnits(value float64) int64 {
	return int64(bbtStoredGridValue(value))
}

// roundTemperatureValue rounds to the two decimals a temperature is DISPLAYED
// with, in whichever unit it is being shown. It is a presentation rounding, not
// the stored one.
func roundTemperatureValue(value float64) float64 {
	return math.Round(value*100) / 100
}

func celsiusToFahrenheit(value float64) float64 {
	return value*9/5 + 32
}

func fahrenheitToCelsius(value float64) float64 {
	return (value - 32) * 5 / 9
}
