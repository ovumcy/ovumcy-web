package services

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var (
	ErrOnboardingStepsRequired       = errors.New("complete onboarding steps first")
	ErrOnboardingCompletionNotNeeded = errors.New("onboarding completion not required")
	// ErrOnboardingCompletionFailed marks a SaveStep2AndComplete error the
	// completion raised, not the step-2 write; neither was kept.
	ErrOnboardingCompletionFailed    = errors.New("onboarding completion failed")
	ErrOnboardingStartDateRequired   = errors.New("onboarding start date is required")
	ErrOnboardingStartDateOutOfRange = errors.New("onboarding start date out of range")
	ErrOnboardingStartDateInvalid    = errors.New("onboarding start date invalid")
	ErrOnboardingStep2InputInvalid   = errors.New("onboarding step2 input invalid")
	ErrOnboardingStartChanged        = errors.New("onboarding start changed elsewhere")
)

type OnboardingUserRepository interface {
	FindByID(ctx context.Context, userID uint) (models.User, error)
	SaveOnboardingStep1(ctx context.Context, userID uint, start time.Time) error
	ClearOnboardingStart(ctx context.Context, userID uint) error
	SaveOnboardingStep2(ctx context.Context, userID uint, cycleLength int, periodLength int, autoPeriodFill bool, irregularCycle bool, usageGoal string) error
	CompleteOnboarding(ctx context.Context, userID uint, start *time.Time, fillEndDay time.Time, autoPeriodFill bool, language string, weekStart string) error
}

type OnboardingService struct {
	users OnboardingUserRepository
	// runInTx and txUsers run the onboarding writes under the owner-session
	// check (BindOwnerSessionTx).
	runInTx DayLogTxRunner
	txUsers func(DayLogRepository) OnboardingUserRepository
	// inCheckedTx: this service is the one withinOwnerSession hands fn, already
	// inside the checked transaction, so its writes join it.
	inCheckedTx bool
}

func NewOnboardingService(users OnboardingUserRepository) *OnboardingService {
	return &OnboardingService{users: users}
}

// BindOwnerSessionTx runs the onboarding writes in runInTx under the
// owner-session check (withinOwnerSessionTransaction): clear-data resets every
// column they write and erases the days the completion seeds, so a write
// authenticated before the wipe never commits after it. txUsers is the user
// repository on the transaction's handle; a handle it yields none for is
// refused rather than written beside the transaction.
func (service *OnboardingService) BindOwnerSessionTx(runInTx DayLogTxRunner, txUsers func(DayLogRepository) OnboardingUserRepository) {
	service.runInTx = runInTx
	service.txUsers = txUsers
}

// withinOwnerSession runs fn on this service's users bound to the checked
// transaction's handle. Unbound (no runner) it refuses a request's owner
// session (refuseUnboundOwnerSession) and runs fn on this service as it is
// only for a context with none: a unit test.
func (service *OnboardingService) withinOwnerSession(ctx context.Context, userID uint, fn func(*OnboardingService) error) error {
	if service.runInTx == nil {
		if !service.inCheckedTx {
			if err := refuseUnboundOwnerSession(ctx); err != nil {
				return err
			}
		}
		return fn(service)
	}
	return withinOwnerSessionTransaction(ctx, service.runInTx, userID, func(tx DayLogRepository) error {
		var users OnboardingUserRepository
		if service.txUsers != nil {
			users = service.txUsers(tx)
		}
		if users == nil {
			return errOwnerTxHandleUnsupported
		}
		return fn(&OnboardingService{users: users, inCheckedTx: true})
	})
}

// SaveStep1 stores the step-1 start. shownStart is at most one value: the
// stored start the submitting page showed (see refuseChangedStart).
func (service *OnboardingService) SaveStep1(ctx context.Context, userID uint, valuesStart time.Time, shownStart ...string) error {
	return service.withinOwnerSession(ctx, userID, func(tx *OnboardingService) error {
		if err := tx.refuseChangedStart(ctx, userID, onboardingStartKey(&valuesStart), shownStart); err != nil {
			return err
		}
		return tx.completedOrStepError(ctx, userID, tx.users.SaveOnboardingStep1(ctx, userID, valuesStart))
	})
}

// onboardingStartKey is the stored start as a step-1 page carries it: its own
// UTC calendar date, or "" for none. No account zone takes part, since a zone
// that skipped a day would give two dates one name.
func onboardingStartKey(start *time.Time) string {
	if start == nil {
		return ""
	}
	return start.UTC().Format(time.DateOnly)
}

// OnboardingShownStart is the value a step-1 page sends back for user.
func OnboardingShownStart(user *models.User) string {
	if user == nil {
		return ""
	}
	return onboardingStartKey(user.LastPeriodStart)
}

// refuseChangedStart refuses a step-1 write from a page whose stored start has
// changed since it was rendered, so an outdated tab cannot replace or withdraw
// the date another one saved. A write that sent no value is not checked. A
// stored start that already equals what this write leaves (want) is a repeat of
// it and passes. A completed account is left to the write's own refusal.
func (service *OnboardingService) refuseChangedStart(ctx context.Context, userID uint, want string, shownStart []string) error {
	if len(shownStart) == 0 {
		return nil
	}
	current, err := service.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if current.OnboardingCompleted {
		return nil
	}
	shown := shownStart[0]
	if shown != "" {
		if _, err := time.Parse(time.DateOnly, shown); err != nil {
			return ErrOnboardingStartChanged
		}
	}
	stored := onboardingStartKey(current.LastPeriodStart)
	if shown != stored && want != stored {
		return ErrOnboardingStartChanged
	}
	return nil
}

// completedOrStepError reads a refused onboarding write, a step or the
// completion: the repository writes either only on an owner still in
// onboarding, so a write that lost the race to a completion (a late submit, a
// second tab) is ErrOnboardingCompletionNotNeeded,
// which the handler answers as it answers a completed account up front.
// Only the guard's own refusal (no row matched) is read that way: any other
// error, a storage fault included, is returned as itself so it is logged.
func (service *OnboardingService) completedOrStepError(ctx context.Context, userID uint, err error) error {
	if !errors.Is(err, models.ErrUserOwnerRequired) {
		return err
	}
	current, findErr := service.users.FindByID(ctx, userID)
	if findErr == nil && IsOwnerUser(&current) && current.OnboardingCompleted {
		return ErrOnboardingCompletionNotNeeded
	}
	return err
}

// SkipStep1 answers step 1 with "I'll add it later". The account is left with
// no last period start — a date an earlier step-1 submit of the same onboarding
// stored is withdrawn — which is the state the account holds after clear-data,
// so every surface already knows how to render it. The answer itself is not
// stored: the caller carries it to the completion (see
// CompleteOnboardingSkippingStart), because the schema has no column for it.
func (service *OnboardingService) SkipStep1(ctx context.Context, userID uint, shownStart ...string) error {
	return service.withinOwnerSession(ctx, userID, func(tx *OnboardingService) error {
		if err := tx.refuseChangedStart(ctx, userID, "", shownStart); err != nil {
			return err
		}
		return tx.completedOrStepError(ctx, userID, tx.users.ClearOnboardingStart(ctx, userID))
	})
}

func (service *OnboardingService) ValidateStep1StartDate(start time.Time, now time.Time, location *time.Location) error {
	if start.IsZero() {
		return ErrOnboardingStartDateRequired
	}

	minDate, maxDate := OnboardingDateBounds(now, location)
	day := DateAtLocation(start, location)
	if day.Before(minDate) || day.After(maxDate) {
		return ErrOnboardingStartDateOutOfRange
	}

	return nil
}

func (service *OnboardingService) ValidateAndParseStep1StartDate(raw string, now time.Time, location *time.Location) (time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, ErrOnboardingStartDateRequired
	}

	parsed, err := ParseDayDate(value, location)
	if err != nil {
		return time.Time{}, ErrOnboardingStartDateInvalid
	}
	if err := service.ValidateStep1StartDate(parsed, now, location); err != nil {
		return time.Time{}, err
	}
	// Stored date-only field: canonicalize to UTC midnight of the same
	// calendar day (see day_utils.go on the two shapes).
	return CalendarDay(parsed, time.UTC), nil
}

// SaveStep2 persists the cycle defaults collected by the second onboarding
// step plus the usage goal. The age bracket is deliberately NOT among them:
// onboarding stopped asking for it, and the column is owned by the settings
// cycle form alone, so a step-2 save can never overwrite an answer given there.
func (service *OnboardingService) SaveStep2(ctx context.Context, userID uint, cycleLength int, periodLength int, autoPeriodFill bool, irregularCycle bool, usageGoal string) (int, int, error) {
	safeCycleLength, safePeriodLength := SanitizeOnboardingCycleAndPeriod(cycleLength, periodLength)
	if err := service.withinOwnerSession(ctx, userID, func(tx *OnboardingService) error {
		return tx.completedOrStepError(ctx, userID, tx.users.SaveOnboardingStep2(
			ctx,
			userID,
			safeCycleLength,
			safePeriodLength,
			autoPeriodFill,
			irregularCycle,
			NormalizeUsageGoal(usageGoal),
		))
	}); err != nil {
		return 0, 0, err
	}
	return safeCycleLength, safePeriodLength, nil
}

// OnboardingStep2Answers are the step-2 answers as ParseAndNormalizeStep2Input
// returned them.
type OnboardingStep2Answers struct {
	CycleLength    int
	PeriodLength   int
	AutoPeriodFill bool
	IrregularCycle bool
	UsageGoal      string
}

// SaveStep2AndComplete stores the step-2 answers and completes onboarding in one
// transaction, so a completion that fails leaves none of the answers behind.
// skippedStart selects CompleteOnboardingSkippingStart over
// CompleteOnboardingForUser. ErrOnboardingStepsRequired is not such a failure:
// the owner is sent back to step 1 with the answers kept.
func (service *OnboardingService) SaveStep2AndComplete(ctx context.Context, userID uint, answers OnboardingStep2Answers, now time.Time, location *time.Location, language string, skippedStart bool) error {
	stepsRequired := false
	err := service.withinOwnerSession(ctx, userID, func(tx *OnboardingService) error {
		if _, _, err := tx.SaveStep2(ctx, userID, answers.CycleLength, answers.PeriodLength, answers.AutoPeriodFill, answers.IrregularCycle, answers.UsageGoal); err != nil {
			return err
		}
		complete := tx.CompleteOnboardingForUser
		if skippedStart {
			complete = tx.CompleteOnboardingSkippingStart
		}
		_, err := complete(ctx, userID, now, location, language)
		stepsRequired = errors.Is(err, ErrOnboardingStepsRequired)
		if err == nil || stepsRequired {
			return nil
		}
		return fmt.Errorf("%w: %w", ErrOnboardingCompletionFailed, err)
	})
	if err == nil && stepsRequired {
		return ErrOnboardingStepsRequired
	}
	return err
}

// ParseAndNormalizeStep2Input normalizes the raw step-2 submission. An unset or
// unknown usage goal resolves to the neutral default, which is what the visible
// skip action submits.
func (service *OnboardingService) ParseAndNormalizeStep2Input(cycleRaw string, periodRaw string, autoPeriodFill bool, irregularCycle bool, usageGoal string) (int, int, bool, bool, string, error) {
	cycleLength, err := strconv.Atoi(strings.TrimSpace(cycleRaw))
	if err != nil {
		return 0, 0, false, false, "", ErrOnboardingStep2InputInvalid
	}
	periodLength, err := strconv.Atoi(strings.TrimSpace(periodRaw))
	if err != nil {
		return 0, 0, false, false, "", ErrOnboardingStep2InputInvalid
	}

	safeCycleLength, safePeriodLength := SanitizeOnboardingCycleAndPeriod(cycleLength, periodLength)
	return safeCycleLength, safePeriodLength, autoPeriodFill, irregularCycle, NormalizeUsageGoal(usageGoal), nil
}

// CompleteOnboardingForUser also settles the two locale-bound preferences the
// owner has had no chance to choose yet. language is the normalized, supported
// language the onboarding pages rendered in ("" when none applies): it is
// stored only while the account has none (WEB-216), and the week start follows
// the account's language — Settings, where it is chosen, is unreachable before
// onboarding completes (WEB-257).
func (service *OnboardingService) CompleteOnboardingForUser(ctx context.Context, userID uint, now time.Time, location *time.Location, language string) (time.Time, error) {
	return service.completeOnboarding(ctx, userID, now, location, language, false)
}

// CompleteOnboardingSkippingStart completes onboarding for an owner who
// answered step 1 with the skip. Where the account holds a start it behaves as
// CompleteOnboardingForUser (a start given after the skip wins); without one it
// completes with no start and seeds no day, and the returned day is the zero
// time. The refusal CompleteOnboardingForUser gives a start-less account stays
// for every caller that did not skip.
func (service *OnboardingService) CompleteOnboardingSkippingStart(ctx context.Context, userID uint, now time.Time, location *time.Location, language string) (time.Time, error) {
	return service.completeOnboarding(ctx, userID, now, location, language, true)
}

func (service *OnboardingService) completeOnboarding(ctx context.Context, userID uint, now time.Time, location *time.Location, language string, skippedStart bool) (time.Time, error) {
	var seeded time.Time
	err := service.withinOwnerSession(ctx, userID, func(tx *OnboardingService) error {
		var err error
		seeded, err = tx.completeOnboardingWith(ctx, userID, now, location, language, skippedStart)
		return err
	})
	if err != nil {
		return time.Time{}, err
	}
	return seeded, nil
}

// completeOnboardingWith reads the answers and completes on service's users,
// so under the owner-session check both run on the checked transaction.
func (service *OnboardingService) completeOnboardingWith(ctx context.Context, userID uint, now time.Time, location *time.Location, language string, skippedStart bool) (time.Time, error) {
	current, err := service.users.FindByID(ctx, userID)
	if err != nil {
		return time.Time{}, err
	}
	// Re-read under the lock: a completion that committed after the handler's
	// eligibility check must not seed the period a second time.
	if current.OnboardingCompleted {
		return time.Time{}, ErrOnboardingCompletionNotNeeded
	}
	if current.LastPeriodStart == nil && !skippedStart {
		return time.Time{}, ErrOnboardingStepsRequired
	}

	languageToStore := ""
	if strings.TrimSpace(current.InterfaceLanguage) == "" {
		languageToStore = language
	}
	weekStart := OnboardingWeekStart(current.InterfaceLanguage, language)

	if current.LastPeriodStart == nil {
		// Typed nil: the repository settles the flag and the preferences and
		// writes no day, so a zero time never reaches its fill loop.
		if err := service.completedOrStepError(ctx, userID, service.users.CompleteOnboarding(ctx, userID, nil, time.Time{}, current.AutoPeriodFill, languageToStore, weekStart)); err != nil {
			return time.Time{}, err
		}
		return time.Time{}, nil
	}

	startDay := CalendarDay(*current.LastPeriodStart, time.UTC)
	_, periodLength := SanitizeOnboardingCycleAndPeriod(current.CycleLength, current.PeriodLength)
	// The seeded period stops at the owner's local today, on the same bound as
	// the day auto-fill: a period still in progress is recorded only through the
	// day the owner has reached, never ahead of it. The bound is resolved in the
	// owner's location and handed over as the UTC-midnight calendar day the
	// repository iterates.
	fillEndDay := CalendarDay(periodFillLastDay(startDay, periodLength, now, location), time.UTC)
	if err := service.completedOrStepError(ctx, userID, service.users.CompleteOnboarding(ctx, userID, &startDay, fillEndDay, current.AutoPeriodFill, languageToStore, weekStart)); err != nil {
		return time.Time{}, err
	}
	return startDay, nil
}

func SanitizeOnboardingCycleAndPeriod(cycleLength int, periodLength int) (int, int) {
	safeCycleLength := ClampOnboardingCycleLength(cycleLength)
	safePeriodLength := ClampOnboardingPeriodLength(periodLength)

	maxPeriodLength := MaxPeriodLengthForCycle(safeCycleLength)
	if safePeriodLength > maxPeriodLength {
		safePeriodLength = maxPeriodLength
	}

	return safeCycleLength, safePeriodLength
}

func MaxPeriodLengthForCycle(cycleLength int) int {
	safeCycleLength := ClampOnboardingCycleLength(cycleLength)
	maxPeriodLength := safeCycleLength - minCycleReserveDays
	if maxPeriodLength < 1 {
		return 1
	}
	if maxPeriodLength > MaxOnboardingPeriodLength {
		return MaxOnboardingPeriodLength
	}
	return maxPeriodLength
}

func IsCompatibleCycleAndPeriod(cycleLength int, periodLength int) bool {
	return ClampOnboardingPeriodLength(periodLength) <= MaxPeriodLengthForCycle(cycleLength)
}

func ClampOnboardingCycleLength(value int) int {
	if value < 15 {
		return 15
	}
	if value > 90 {
		return 90
	}
	return value
}

func ClampOnboardingPeriodLength(value int) int {
	if value < 1 {
		return 1
	}
	if value > MaxOnboardingPeriodLength {
		return MaxOnboardingPeriodLength
	}
	return value
}

// MinOnboardingCycleLength is the shortest cycle length onboarding and Settings
// accept.
const MinOnboardingCycleLength = 15

// MaxOnboardingPeriodLength is the longest period length onboarding and Settings
// accept, and the most days buildCycles counts of a recorded period.
const MaxOnboardingPeriodLength = 14

func IsValidOnboardingCycleLength(value int) bool {
	return value >= MinOnboardingCycleLength && value <= 90
}

func IsValidOnboardingPeriodLength(value int) bool {
	return value >= 1 && value <= MaxOnboardingPeriodLength
}

func ResolveCycleAndPeriodDefaults(cycleLength int, periodLength int) (int, int) {
	resolvedCycleLength := cycleLength
	if !IsValidOnboardingCycleLength(resolvedCycleLength) {
		resolvedCycleLength = models.DefaultCycleLength
	}

	resolvedPeriodLength := periodLength
	if !IsValidOnboardingPeriodLength(resolvedPeriodLength) {
		resolvedPeriodLength = models.DefaultPeriodLength
	}

	return resolvedCycleLength, resolvedPeriodLength
}

// OnboardingStartDateWindowDays is how far back step 1 accepts a last-period
// start, in days before today. It is also the number the range error states in
// every locale ("within the last 60 days"), and the two are held together by
// TestOnboardingRangeCopyStatesTheEnforcedWindow.
const OnboardingStartDateWindowDays = 60

// OnboardingDateBounds returns the window step 1 accepts, which is also the
// window the date picker offers: the last OnboardingStartDateWindowDays days,
// ending today.
//
// The floor used to be raised to 1 January of the current year whenever that
// was the later of the two, which made the accepted window one single day on
// 1 January and shorter than the copy promised through all of January and
// February. Completion is impossible without a start date unless step 1 was
// skipped (ValidateOnboardingCompletionEligibility), so an owner onboarding in
// that stretch could only proceed by entering a date they knew to be wrong —
// and that date anchors the first cycle and every estimate built on it. The window
// crossing into the previous calendar year is the point, not a side effect.
func OnboardingDateBounds(now time.Time, location *time.Location) (time.Time, time.Time) {
	if location == nil {
		location = time.UTC
	}

	today := DateAtLocation(now.In(location), location)
	return AddCalendarDays(today, -OnboardingStartDateWindowDays, location), today
}

func RequiresOnboarding(user *models.User) bool {
	if user == nil {
		return false
	}
	return IsOwnerUser(user) && !user.OnboardingCompleted
}

// ValidateOnboardingCompletionEligibility refuses a completion with no last
// period start unless the owner answered step 1 with the skip.
func ValidateOnboardingCompletionEligibility(user *models.User, skippedStart bool) error {
	if !RequiresOnboarding(user) {
		return ErrOnboardingCompletionNotNeeded
	}
	if user.LastPeriodStart == nil && !skippedStart {
		return ErrOnboardingStepsRequired
	}
	return nil
}

func PostLoginRedirectPath(user *models.User) string {
	if RequiresOnboarding(user) {
		return "/onboarding"
	}
	return "/dashboard"
}
