package services

import (
	"errors"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var (
	ErrSettingsCycleLengthOutOfRange    = errors.New("settings cycle length out of range")
	ErrSettingsPeriodLengthOutOfRange   = errors.New("settings period length out of range")
	ErrSettingsPeriodLengthIncompatible = errors.New("settings period length incompatible with cycle length")
	ErrSettingsCycleStartDateInvalid    = errors.New("settings cycle start date invalid")
	// ErrSettingsPeriodStartMoved refuses a save that changes a start other than
	// the one the person was shown. Nothing of that save is written.
	ErrSettingsPeriodStartMoved = errors.New("settings period start moved since it was shown")
)

// CycleSettingsMembers records which cycle columns a save may write. A save
// writes the members it names and no others, so a request that never mentioned
// the tracking mode cannot revert a mode another request set between this one's
// authentication and its write — the omitted-member promise held across two
// overlapping requests, not only inside one.
//
// last_period_start is absent here on purpose: it carries its own
// LastPeriodStartSet, which already distinguishes "not sent" from "sent empty",
// a distinction the other members do not have.
type CycleSettingsMembers struct {
	CycleLength        bool
	PeriodLength       bool
	AutoPeriodFill     bool
	IrregularCycle     bool
	UnpredictableCycle bool
	AgeGroup           bool
	UsageGoal          bool
}

// AllCycleSettingsMembers marks every member present: the answer for a full
// snapshot, which is what the settings form submits.
func AllCycleSettingsMembers() CycleSettingsMembers {
	return CycleSettingsMembers{
		CycleLength:        true,
		PeriodLength:       true,
		AutoPeriodFill:     true,
		IrregularCycle:     true,
		UnpredictableCycle: true,
		AgeGroup:           true,
		UsageGoal:          true,
	}
}

// CycleSettingsBase is what a cycle form was rendered with, member by member; a
// nil member was not said. The last period start has its own pair of fields.
type CycleSettingsBase struct {
	CycleLength        *int
	PeriodLength       *int
	AutoPeriodFill     *bool
	IrregularCycle     *bool
	UnpredictableCycle *bool
	AgeGroup           *string
	UsageGoal          *string
}

// settleCycleSettings drops from updates every member the page left alone, puts
// the stored value in its place in settings, and refuses lengths that would not
// fit together once written.
func settleCycleSettings(settings *CycleSettingsUpdate, updates map[string]any, stored models.User) error {
	base := settings.Base
	var baseAgeGroup, baseUsageGoal *string
	if base.AgeGroup != nil {
		ageGroup := NormalizeAgeGroup(*base.AgeGroup)
		baseAgeGroup = &ageGroup
	}
	if base.UsageGoal != nil {
		usageGoal := NormalizeUsageGoal(*base.UsageGoal)
		baseUsageGoal = &usageGoal
	}
	storedCycle, storedPeriod := ResolveCycleAndPeriodDefaults(stored.CycleLength, stored.PeriodLength)

	written := &shownSettings{columns: map[string]any{}}
	present := settings.Present
	if present.CycleLength {
		settings.CycleLength = settleShownColumn(written, "cycle_length", base.CycleLength, settings.CycleLength, storedCycle)
	}
	if present.PeriodLength {
		settings.PeriodLength = settleShownColumn(written, "period_length", base.PeriodLength, settings.PeriodLength, storedPeriod)
	}
	if present.AutoPeriodFill {
		settings.AutoPeriodFill = settleShownColumn(written, "auto_period_fill", base.AutoPeriodFill, settings.AutoPeriodFill, stored.AutoPeriodFill)
	}
	if present.IrregularCycle {
		settings.IrregularCycle = settleShownColumn(written, "irregular_cycle", base.IrregularCycle, settings.IrregularCycle, stored.IrregularCycle)
	}
	if present.UnpredictableCycle {
		settings.UnpredictableCycle = settleShownColumn(written, "unpredictable_cycle", base.UnpredictableCycle, settings.UnpredictableCycle, stored.UnpredictableCycle)
	}
	if present.AgeGroup {
		settings.AgeGroup = settleShownColumn(written, "age_group", baseAgeGroup, NormalizeAgeGroup(settings.AgeGroup), NormalizeAgeGroup(stored.AgeGroup))
	}
	if present.UsageGoal {
		settings.UsageGoal = settleShownColumn(written, "usage_goal", baseUsageGoal, NormalizeUsageGoal(settings.UsageGoal), NormalizeUsageGoal(stored.UsageGoal))
	}
	if written.err != nil {
		return written.err
	}

	lengthWritten := false
	for _, column := range []string{"cycle_length", "period_length", "auto_period_fill", "irregular_cycle", "unpredictable_cycle", "age_group", "usage_goal"} {
		if _, ok := written.columns[column]; !ok {
			delete(updates, column)
		} else if column == "cycle_length" || column == "period_length" {
			lengthWritten = true
		}
	}
	if lengthWritten {
		cycle, period := storedCycle, storedPeriod
		if present.CycleLength {
			cycle = settings.CycleLength
		}
		if present.PeriodLength {
			period = settings.PeriodLength
		}
		if !IsCompatibleCycleAndPeriod(cycle, period) {
			return ErrSettingsPeriodLengthIncompatible
		}
	}
	return nil
}

type CycleSettingsValidationInput struct {
	// Base is carried through to the save.
	Base               CycleSettingsBase
	CycleLength        int
	PeriodLength       int
	AutoPeriodFill     bool
	IrregularCycle     bool
	UnpredictableCycle bool
	AgeGroup           string
	UsageGoal          string
	LastPeriodStartRaw string
	LastPeriodStartSet bool
	// LastPeriodStartShown is the start the person was shown when they made the
	// change ("" for none); nil when the caller does not say. It is a condition
	// on the start, never a value to write.
	LastPeriodStartShown *string
	// LastPeriodStartStored is the start stored when the page was rendered,
	// which differs from the shown one when it was later than that page's today.
	// Like LastPeriodStartShown it is a condition, never a value to write.
	LastPeriodStartStored *string
	// Present names the members this input actually carries. The zero value
	// writes nothing, so a caller building this by hand states its answer.
	Present CycleSettingsMembers
}

// CycleSettingsPatch is a cycle-settings body read member by member: a nil field
// was not in the body at all, which is a different fact from a field carrying a
// zero value. Only a transport that can express the difference builds one — an
// HTML form cannot, since an unchecked box is simply not submitted and would
// read as "leave it alone", so the form surface keeps sending a full snapshot.
type CycleSettingsPatch struct {
	CycleLength        *int
	PeriodLength       *int
	AutoPeriodFill     *bool
	IrregularCycle     *bool
	UnpredictableCycle *bool
	AgeGroup           *string
	UsageGoal          *string
	// A nil LastPeriodStart leaves the stored anchor alone, and so does an
	// empty string: that is what the JSON surface has always meant by it, and
	// this change is not the place to give an existing spelling a destructive
	// new reading. Clearing the anchor stays a form-surface operation, which
	// says it with a present-but-empty field.
	LastPeriodStart       *string
	LastPeriodStartShown  *string
	LastPeriodStartStored *string
	// Conditions on the members above, never values to write.
	BaseCycleLength        *int
	BasePeriodLength       *int
	BaseAutoPeriodFill     *bool
	BaseIrregularCycle     *bool
	BaseUnpredictableCycle *bool
	BaseAgeGroup           *string
	BaseUsageGoal          *string
}

// ResolveCycleSettingsPatch answers what a partial cycle save means: every
// member the body omitted keeps the value the account already holds, and only
// what was actually sent can change. Absence used to mean the field's zero
// value, so a caller saving the cycle lengths alone silently rewrote
// `usage_goal` to `health` — turning an owner tracking to avoid pregnancy into
// one tracking for general health, which reframes the fertile window across
// every surface — and wiped `age_group` back to unknown the same way.
//
// It lives here rather than in the transport layer because what an absent field
// means is a question about the account, not about HTTP: the resolution reads
// the stored record.
func (service *SettingsService) ResolveCycleSettingsPatch(current *models.User, patch CycleSettingsPatch) CycleSettingsValidationInput {
	stored := models.User{}
	if current != nil {
		stored = *current
	}

	resolved := CycleSettingsValidationInput{
		CycleLength:        stored.CycleLength,
		PeriodLength:       stored.PeriodLength,
		AutoPeriodFill:     stored.AutoPeriodFill,
		IrregularCycle:     stored.IrregularCycle,
		UnpredictableCycle: stored.UnpredictableCycle,
		AgeGroup:           stored.AgeGroup,
		UsageGoal:          stored.UsageGoal,
		Base: CycleSettingsBase{
			CycleLength:        patch.BaseCycleLength,
			PeriodLength:       patch.BasePeriodLength,
			AutoPeriodFill:     patch.BaseAutoPeriodFill,
			IrregularCycle:     patch.BaseIrregularCycle,
			UnpredictableCycle: patch.BaseUnpredictableCycle,
			AgeGroup:           patch.BaseAgeGroup,
			UsageGoal:          patch.BaseUsageGoal,
		},
	}
	if patch.CycleLength != nil {
		resolved.CycleLength = *patch.CycleLength
		resolved.Present.CycleLength = true
	}
	if patch.PeriodLength != nil {
		resolved.PeriodLength = *patch.PeriodLength
		resolved.Present.PeriodLength = true
	}
	if patch.AutoPeriodFill != nil {
		resolved.AutoPeriodFill = *patch.AutoPeriodFill
		resolved.Present.AutoPeriodFill = true
	}
	if patch.IrregularCycle != nil {
		resolved.IrregularCycle = *patch.IrregularCycle
		resolved.Present.IrregularCycle = true
	}
	if patch.UnpredictableCycle != nil {
		resolved.UnpredictableCycle = *patch.UnpredictableCycle
		resolved.Present.UnpredictableCycle = true
	}
	if patch.AgeGroup != nil {
		resolved.AgeGroup = *patch.AgeGroup
		resolved.Present.AgeGroup = true
	}
	if patch.UsageGoal != nil {
		resolved.UsageGoal = *patch.UsageGoal
		resolved.Present.UsageGoal = true
	}
	if patch.LastPeriodStart != nil && strings.TrimSpace(*patch.LastPeriodStart) != "" {
		resolved.LastPeriodStartRaw = *patch.LastPeriodStart
		resolved.LastPeriodStartSet = true
		resolved.LastPeriodStartShown = patch.LastPeriodStartShown
		resolved.LastPeriodStartStored = patch.LastPeriodStartStored
	}
	return resolved
}

func (service *SettingsService) ValidateCycleSettings(input CycleSettingsValidationInput, now time.Time, location *time.Location) (CycleSettingsUpdate, error) {
	if !IsValidOnboardingCycleLength(input.CycleLength) {
		return CycleSettingsUpdate{}, ErrSettingsCycleLengthOutOfRange
	}
	if !IsValidOnboardingPeriodLength(input.PeriodLength) {
		return CycleSettingsUpdate{}, ErrSettingsPeriodLengthOutOfRange
	}

	if !IsCompatibleCycleAndPeriod(input.CycleLength, input.PeriodLength) {
		return CycleSettingsUpdate{}, ErrSettingsPeriodLengthIncompatible
	}

	update := CycleSettingsUpdate{
		Present:            input.Present,
		Base:               input.Base,
		CycleLength:        input.CycleLength,
		PeriodLength:       input.PeriodLength,
		AutoPeriodFill:     input.AutoPeriodFill,
		IrregularCycle:     input.IrregularCycle,
		UnpredictableCycle: input.UnpredictableCycle,
		AgeGroup:           NormalizeAgeGroup(input.AgeGroup),
		UsageGoal:          NormalizeUsageGoal(input.UsageGoal),
		LastPeriodStartSet: input.LastPeriodStartSet,
	}

	if !input.LastPeriodStartSet {
		return update, nil
	}

	if location == nil {
		location = time.UTC
	}
	update.now = now
	update.location = location

	rawDate := strings.TrimSpace(input.LastPeriodStartRaw)
	if input.LastPeriodStartShown != nil {
		shown, err := canonicalShownPeriodStart(*input.LastPeriodStartShown, location)
		if err != nil {
			return CycleSettingsUpdate{}, ErrSettingsCycleStartDateInvalid
		}
		if rawDate == shown {
			// The person did not touch the start, so this save has no say over
			// it: not over a start moved since, nor over one that has left the
			// window the form accepts.
			update.LastPeriodStartSet = false
			return update, nil
		}
		update.LastPeriodStartShown = &shown
	}
	if input.LastPeriodStartStored != nil {
		// Read in UTC, as storedPeriodStartKey writes it: a zone that skipped
		// a day would read its date as the next one.
		stored, err := canonicalShownPeriodStart(*input.LastPeriodStartStored, time.UTC)
		if err != nil {
			return CycleSettingsUpdate{}, ErrSettingsCycleStartDateInvalid
		}
		update.LastPeriodStartStored = &stored
	}
	if rawDate == "" {
		update.LastPeriodStart = nil
		return update, nil
	}

	parsedDay, err := ParseDayDate(rawDate, location)
	if err != nil {
		return CycleSettingsUpdate{}, ErrSettingsCycleStartDateInvalid
	}

	minCycleStart, today := SettingsCycleStartDateBounds(now, location)
	if parsedDay.Before(minCycleStart) || parsedDay.After(today) {
		return CycleSettingsUpdate{}, ErrSettingsCycleStartDateInvalid
	}

	// Stored date-only field: canonicalize to UTC midnight of the same
	// calendar day (see day_utils.go on the two shapes).
	canonical := CalendarDay(parsedDay, time.UTC)
	update.LastPeriodStart = &canonical
	return update, nil
}

func canonicalShownPeriodStart(raw string, location *time.Location) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	day, err := ParseDayDate(raw, location)
	if err != nil {
		return "", err
	}
	return CalendarDayKey(day), nil
}

// shownPeriodStart is the stored start as the Settings form shows it, nil for
// none: a start later than today appears as today. The page and the check of a
// save against what the page showed both read it here.
func shownPeriodStart(stored *time.Time, today time.Time, location *time.Location) *time.Time {
	if stored == nil {
		return nil
	}
	shown := CalendarDay(*stored, location)
	if shown.After(today) {
		shown = today
	}
	return &shown
}

// storedPeriodStartKey is the stored start's own calendar date, "" for none. No
// zone is applied: one that skipped a day would give two dates one key.
func storedPeriodStartKey(stored *time.Time) string {
	if stored == nil {
		return ""
	}
	return CalendarDayKey(stored.UTC())
}

// periodStartMovedSinceShown reports whether the stored start is no longer the
// one the person was shown. A caller that also says which date was stored is
// held to that date: the shown one stands for any start later than the page's
// today.
func periodStartMovedSinceShown(stored *time.Time, settings CycleSettingsUpdate) bool {
	if settings.LastPeriodStartShown == nil {
		return false
	}
	if settings.LastPeriodStartStored != nil {
		return storedPeriodStartKey(stored) != *settings.LastPeriodStartStored
	}
	_, today := SettingsCycleStartDateBounds(settings.now, settings.location)
	current := ""
	if shown := shownPeriodStart(stored, today, settings.location); shown != nil {
		current = CalendarDayKey(*shown)
	}
	return current != *settings.LastPeriodStartShown
}

func (service *SettingsService) ApplyCycleSettings(user *models.User, update CycleSettingsUpdate) {
	if user == nil {
		return
	}

	// Applied member for member, exactly as SaveCycleSettings writes them: the
	// in-request user has to end up carrying what the row carries. Normalizing a
	// member this save did not write would render it as changed in the response
	// while the stored value stayed as it was.
	if update.Present.CycleLength {
		user.CycleLength = update.CycleLength
	}
	if update.Present.PeriodLength {
		user.PeriodLength = update.PeriodLength
	}
	if update.Present.AutoPeriodFill {
		user.AutoPeriodFill = update.AutoPeriodFill
	}
	if update.Present.IrregularCycle {
		user.IrregularCycle = update.IrregularCycle
	}
	if update.Present.UnpredictableCycle {
		user.UnpredictableCycle = update.UnpredictableCycle
	}
	if update.Present.AgeGroup {
		user.AgeGroup = NormalizeAgeGroup(update.AgeGroup)
	}
	if update.Present.UsageGoal {
		user.UsageGoal = NormalizeUsageGoal(update.UsageGoal)
	}

	if !update.LastPeriodStartSet {
		return
	}
	if update.LastPeriodStart == nil {
		user.LastPeriodStart = nil
		return
	}

	day := *update.LastPeriodStart
	user.LastPeriodStart = &day
}

// ApplyUsageGoal mirrors a goal-only save onto the in-request user so the rest
// of the response is framed by the mode just chosen, without touching any other
// cycle field (the partial counterpart of ApplyCycleSettings).
func (service *SettingsService) ApplyUsageGoal(user *models.User, usageGoal string) {
	if user == nil {
		return
	}
	user.UsageGoal = NormalizeUsageGoal(usageGoal)
}

// AlternativeUsageGoals lists the modes the owner is not currently in, in a
// stable order, so a quick-switch surface can offer every other mode without
// re-offering the one already in force. The order matches the chooser on every
// other surface: the neutral default first, the two alternative modes after it.
func AlternativeUsageGoals(current string) []string {
	normalized := NormalizeUsageGoal(current)
	alternatives := make([]string, 0, 2)
	for _, goal := range []string{models.UsageGoalHealth, models.UsageGoalAvoid, models.UsageGoalTrying} {
		if goal != normalized {
			alternatives = append(alternatives, goal)
		}
	}
	return alternatives
}

// SettingsCycleStartWindowDays is how far back the settings form accepts a
// cycle start, in days before today. A year of history: correcting this value
// is the one route an owner has to the anchor every prediction is measured
// from, and a cycle that began months ago is exactly the case an irregular or
// paused history produces.
//
// The floor used to be 1 January of the current year, which is a calendar
// artefact and not a cycle one: on 2 January the form took two dates, and a
// cycle that began in December — the normal case in early January — could only
// be recorded as a later, wrong date. Onboarding's twin carried the same floor
// and became a rolling window (OnboardingDateBounds, 60 days, the number its
// copy states); this one is wider because it is a correction surface rather
// than a first-run one, and rolling for the same reason. The window only ever
// grew: every date the January floor accepted is inside it.
const SettingsCycleStartWindowDays = 365

// SettingsCycleStartDateBounds returns the window the settings form accepts for
// the last cycle start, which is also the window its date picker offers: the
// last SettingsCycleStartWindowDays days, ending today.
func SettingsCycleStartDateBounds(now time.Time, location *time.Location) (time.Time, time.Time) {
	if location == nil {
		location = time.UTC
	}
	today := DateAtLocation(now.In(location), location)
	return AddCalendarDays(today, -SettingsCycleStartWindowDays, location), today
}
