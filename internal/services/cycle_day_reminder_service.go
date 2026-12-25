package services

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var (
	ErrCycleDayReminderNotFound     = models.ErrCycleDayReminderNotFound
	ErrCycleDayReminderLimit        = models.ErrCycleDayReminderLimit
	ErrCycleDayReminderInvalidDay   = errors.New("invalid cycle-day reminder day")
	ErrCycleDayReminderInvalidHour  = errors.New("invalid cycle-day reminder hour")
	ErrCycleDayReminderInvalidLabel = errors.New("invalid cycle-day reminder label")
	ErrCycleDayReminderDuplicate    = errors.New("duplicate cycle-day reminder")
	ErrCycleDayReminderOwner        = errors.New("cycle-day reminder owner is required")
	// ErrCycleDayReminderChanged refuses a write from a page that showed a rule,
	// or a label destination, that has changed since.
	ErrCycleDayReminderChanged = errors.New("cycle-day reminder changed elsewhere")
)

// The settings status keys a successful cycle-day reminder write reports.
const (
	SettingsCycleDayReminderAddedStatus   = "cycle_day_reminder_added"
	SettingsCycleDayReminderSavedStatus   = "cycle_day_reminder_saved"
	SettingsCycleDayReminderRemovedStatus = "cycle_day_reminder_removed"
)

// CycleDayReminderStore is the persistence seam (*db.CycleDayReminderRepository).
type CycleDayReminderStore interface {
	ListByUser(ctx context.Context, userID uint) ([]models.CycleDayReminder, error)
	Create(ctx context.Context, userID uint, input models.CycleDayReminderInput, guards ...models.CycleDayReminderGuard) error
	// UpdateReportingLabelCleared rewrites the rule and reports whether it blanked
	// a stored label, read inside the write's own transaction.
	UpdateReportingLabelCleared(ctx context.Context, userID uint, ruleID uint, input models.CycleDayReminderInput, guards ...models.CycleDayReminderGuard) (bool, error)
	Delete(ctx context.Context, userID uint, ruleID uint, guards ...models.CycleDayReminderGuard) error
}

// CycleDayReminderService owns validation of the owner's cycle-day reminder
// rules (WEB-383). Every write is owner-scoped by the store.
type CycleDayReminderService struct {
	store CycleDayReminderStore
	// ownerSessionStore yields the store bound to the owner-session check
	// (BindOwnerSession).
	ownerSessionStore OwnerSessionBinder[CycleDayReminderStore]
	// journal cuts the SQLite WAL once a rule delete or a label clear commits,
	// so the erased label does not stay in the log's frames; nil skips it.
	journal ErasureJournal
}

func NewCycleDayReminderService(store CycleDayReminderStore) *CycleDayReminderService {
	return &CycleDayReminderService{store: store}
}

// BindOwnerSession runs the owner's rule creates and edits on the store bind
// yields for the request's session (db.CycleDayReminderRepository's
// UnderOwnerSession): a rule written by a session revoked mid-request, by
// clear-data among others, is refused instead of outliving the wipe.
func (service *CycleDayReminderService) BindOwnerSession(bind OwnerSessionBinder[CycleDayReminderStore]) {
	service.ownerSessionStore = bind
}

// BindErasureJournal wires the post-delete WAL cut; the composition root
// always binds it.
func (service *CycleDayReminderService) BindErasureJournal(journal ErasureJournal) {
	service.journal = journal
}

// withinOwnerSession runs fn on the store bound to ctx's owner session.
func (service *CycleDayReminderService) withinOwnerSession(ctx context.Context, userID uint, fn func(CycleDayReminderStore) error) error {
	return withinFencedOwnerSession(ctx, service.ownerSessionStore, service.store, userID, fn)
}

// List returns the owner's rules.
func (service *CycleDayReminderService) List(ctx context.Context, userID uint) ([]models.CycleDayReminder, error) {
	if userID == 0 {
		return nil, ErrCycleDayReminderOwner
	}
	return service.store.ListByUser(ctx, userID)
}

// Create validates and stores a new rule.
func (service *CycleDayReminderService) Create(ctx context.Context, userID uint, input models.CycleDayReminderInput, shown ...CycleDayReminderShown) error {
	if userID == 0 {
		return ErrCycleDayReminderOwner
	}
	normalized, err := NormalizeCycleDayReminderInput(input)
	if err != nil {
		return err
	}
	return mapCycleDayReminderWriteError(service.withinOwnerSession(ctx, userID, func(store CycleDayReminderStore) error {
		// A new rule has no stored one to compare with.
		var page []CycleDayReminderShown
		if len(shown) > 0 {
			page = []CycleDayReminderShown{{Address: shown[0].Address}}
		}
		return store.Create(ctx, userID, normalized, cycleDayReminderGuards(page, normalized.SendLabel)...)
	}))
}

// Update validates and rewrites one of the owner's rules.
func (service *CycleDayReminderService) Update(ctx context.Context, userID uint, ruleID uint, input models.CycleDayReminderInput, shown ...CycleDayReminderShown) error {
	if userID == 0 {
		return ErrCycleDayReminderOwner
	}
	if ruleID == 0 {
		return ErrCycleDayReminderNotFound
	}
	normalized, err := NormalizeCycleDayReminderInput(input)
	if err != nil {
		return err
	}
	labelCleared := false
	err = mapCycleDayReminderWriteError(service.withinOwnerSession(ctx, userID, func(store CycleDayReminderStore) error {
		var err error
		labelCleared, err = store.UpdateReportingLabelCleared(ctx, userID, ruleID, normalized, cycleDayReminderGuards(shown, normalized.SendLabel)...)
		return err
	}))
	if err != nil {
		return err
	}
	// Blanking a label erases it, as clearing a day note does.
	if labelCleared {
		service.truncateJournalAfterErasure(ctx)
	}
	return nil
}

// Delete removes one of the owner's rules.
func (service *CycleDayReminderService) Delete(ctx context.Context, userID uint, ruleID uint, shown ...CycleDayReminderShown) error {
	if userID == 0 {
		return ErrCycleDayReminderOwner
	}
	if ruleID == 0 {
		return ErrCycleDayReminderNotFound
	}
	if err := service.store.Delete(ctx, userID, ruleID, cycleDayReminderGuards(shown, false)...); err != nil {
		return err
	}
	service.truncateJournalAfterErasure(ctx)
	return nil
}

func (service *CycleDayReminderService) truncateJournalAfterErasure(ctx context.Context) {
	if service.journal != nil {
		service.journal.TruncateAfterErasure(ctx)
	}
}

// NormalizeCycleDayReminderInput bounds the day and hour, trims the label and
// refuses control characters in it. A rule without a label cannot opt into
// sending one.
func NormalizeCycleDayReminderInput(input models.CycleDayReminderInput) (models.CycleDayReminderInput, error) {
	if input.CycleDay < models.CycleDayReminderMinDay || input.CycleDay > models.CycleDayReminderMaxDay {
		return models.CycleDayReminderInput{}, ErrCycleDayReminderInvalidDay
	}
	if input.RemindAtHour < 0 || input.RemindAtHour > 23 {
		return models.CycleDayReminderInput{}, ErrCycleDayReminderInvalidHour
	}
	label := strings.TrimSpace(input.Label)
	if !utf8.ValidString(label) || utf8.RuneCountInString(label) > models.CycleDayReminderLabelMaxRunes {
		return models.CycleDayReminderInput{}, ErrCycleDayReminderInvalidLabel
	}
	for _, r := range label {
		// Format characters (Cf) are invisible and can reorder what the owner
		// reads back, e.g. U+202E right-to-left override.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return models.CycleDayReminderInput{}, ErrCycleDayReminderInvalidLabel
		}
	}
	input.Label = label
	input.SendLabel = input.SendLabel && label != ""
	return input, nil
}

type cycleDayReminderUniqueConstraintError interface {
	UniqueConstraint() string
}

func mapCycleDayReminderWriteError(err error) error {
	var unique cycleDayReminderUniqueConstraintError
	if errors.As(err, &unique) {
		return ErrCycleDayReminderDuplicate
	}
	return err
}
