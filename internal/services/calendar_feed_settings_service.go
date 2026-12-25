package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// Calendar (.ics) feed subscription — settings lifecycle (slice 4).
//
// CalendarFeedSettingsService owns the owner-driven lifecycle of the feed
// bearer token: GENERATE (enable), ROTATE (mint a fresh token; the previous URL
// dies immediately), and REVOKE (disable; the columns are NULLed and the feed
// 404s). It is the business-logic seam the settings api layer calls, so the api
// layer stays transport-only: it never mints a token, touches a repository, or
// splits the token itself.
//
// It is deliberately SEPARATE from CalendarFeedService (which resolves a token
// to an owner and renders the read-only .ics): that service authenticates by
// the path token alone and needs no writer, while this one holds the write path
// and is only ever reached behind an authenticated OwnerOnly + CSRF settings
// request scoped to the session user id. This mirrors the webhook split
// (WebhookSettingsService writes; WebhookNotifyService delivers).
//
// SECRET HANDLING. GenerateCalendarFeedToken returns the shown-once full token
// plus the storables (plaintext selector + keyed verifier MAC + bcrypt verifier
// hash); this service persists only the storables and hands the full token
// straight back to the caller for a ONE-TIME reveal (the same shown-once model as
// recovery codes). The full token is never re-derivable afterward — it is not
// persisted, and the settings view only ever renders configured/not-configured
// status, never the token or the URL. Nothing here logs the token.

// ErrCalendarFeedTokenGenerate wraps a token-generation failure (crypto/rand or
// bcrypt), kept distinct from the persistence error so the handler can map each.
var ErrCalendarFeedTokenGenerate = errors.New("calendar feed token generate")

// ErrCalendarFeedTokenDeliver wraps a failure of the delivery hook that runs
// between the mint and the save; nothing was stored when it is returned.
var ErrCalendarFeedTokenDeliver = errors.New("calendar feed token deliver")

// ErrCalendarFeedTokenPersist wraps a repository write/clear failure.
var ErrCalendarFeedTokenPersist = errors.New("calendar feed token persist")

// ErrCalendarFeedSwitchedOff refuses a mint while the server-wide switch is off.
var ErrCalendarFeedSwitchedOff = errors.New("calendar feed switched off")

// ErrCalendarFeedChanged refuses a mint from a page that showed another link
// than the one stored now (CalendarFeedLinkOptions.Shown).
var ErrCalendarFeedChanged = models.ErrCalendarFeedChanged

// calendarFeedShown is the page fingerprint of the stored link. The selector is
// the link's version (every mint replaces it, a removal empties it) and is not a
// secret; the detail choices change only with a mint, so it covers them.
func calendarFeedShown(selector string) string {
	return ShownDigest(struct{ CalendarFeed string }{strings.TrimSpace(selector)})
}

// CalendarFeedSettingsRepository is the narrow persistence seam the feed
// settings lifecycle needs. SaveCalendarFeedToken writes (creates or rotates)
// the two feed-token columns; ClearCalendarFeedToken NULLs them (revoke).
// Neither bumps auth_session_version — a feed capability is per-surface, not an
// account credential.
type CalendarFeedSettingsRepository interface {
	SaveCalendarFeedToken(ctx context.Context, userID uint, columns models.CalendarFeedTokenColumns) error
	ClearCalendarFeedToken(ctx context.Context, userID uint) error
	// LoadSettingsByID is the single controlled settings projection, and the
	// status read below goes through it rather than through a whole-row read so
	// the two claim watermarks never enter memory on a render path at all.
	// Growing that projection is pinned by
	// TestLoadSettingsProjectionSelectsExactlyTheseColumns.
	LoadSettingsByID(ctx context.Context, userID uint) (models.User, error)
	// ClaimCalendarFeedReveal atomically consumes the owner's one-time reveal of
	// the subscribe URL, returning true only for the call that consumed it.
	// SaveCalendarFeedToken re-arms it in the same statement that mints a token
	// (migration 036).
	// The claim names the selector the reveal was minted for and matches only
	// while the row still carries it, so a reveal cookie from before a rotation
	// cannot consume the new link's mark.
	ClaimCalendarFeedReveal(ctx context.Context, userID uint, selector string, revealedAt time.Time) (bool, error)
}

// CalendarFeedSettingsService is the write-side seam for the feed lifecycle.
type CalendarFeedSettingsService struct {
	users     CalendarFeedSettingsRepository
	secretKey []byte
	// ownerSessionUsers binds the mint's write to the owner-session check
	// (BindOwnerSession).
	ownerSessionUsers OwnerSessionBinder[CalendarFeedTokenWriter]
	// switchedOff is the server-wide switch (CalendarFeedSwitch).
	switchedOff bool
}

// SetServed applies the server-wide switch. Off, no link is minted or rotated;
// revoking a stored one stays possible.
func (service *CalendarFeedSettingsService) SetServed(served bool) {
	service.switchedOff = !served
}

// CalendarFeedTokenWriter is the feed mint's one write.
type CalendarFeedTokenWriter interface {
	SaveCalendarFeedToken(ctx context.Context, userID uint, columns models.CalendarFeedTokenColumns) error
}

// BindOwnerSession runs the mint's write under the owner-session check, so a
// mint authenticated before clear-data never re-arms a feed after the wipe.
// bind yields the writer checked inside the fenced write's own transaction.
func (service *CalendarFeedSettingsService) BindOwnerSession(bind OwnerSessionBinder[CalendarFeedTokenWriter]) {
	service.ownerSessionUsers = bind
}

// withinOwnerSession runs fn on the checked writer for the request's session.
// Unbound (a unit test) it runs fn on this service's repository.
func (service *CalendarFeedSettingsService) withinOwnerSession(ctx context.Context, userID uint, fn func(CalendarFeedTokenWriter) error) error {
	return withinFencedOwnerSession[CalendarFeedTokenWriter](ctx, service.ownerSessionUsers, service.users, userID, fn)
}

// NewCalendarFeedSettingsService wires the lifecycle service from the user
// repository and the application secret. secretKey derives the keyed verifier MAC
// stored with every minted token (same injection shape as
// NewWebhookSettingsService / NewTOTPService). The repository is required in
// production; tests may pass a stub.
func NewCalendarFeedSettingsService(users CalendarFeedSettingsRepository, secretKey []byte) *CalendarFeedSettingsService {
	return &CalendarFeedSettingsService{users: users, secretKey: secretKey}
}

// GenerateFeedToken mints a fresh feed token for the owner, persists the
// selector + verifier hash (scoped strictly to userID), and returns the
// shown-once full token for a one-time reveal. It is used for BOTH the initial
// enable and rotation: a rotate is just a second GenerateFeedToken, and because
// SaveCalendarFeedToken overwrites the previous (selector, verifierHash) pair,
// the previous token stops verifying the instant this write commits (its
// verifier no longer matches the new hash and its selector no longer resolves).
//
// The returned token is a secret: the caller must reveal it exactly once
// (sealed one-time cookie) and never render it into an HTML value on a later
// settings load. This method never logs the token.
//
// options are the owner's choices for this link (CalendarFeedLinkOptions),
// persisted in the same write as the token.
//
// deliver, when non-nil, hands the minted token and its selector to the one
// place that can show it (the sealed reveal cookie) AFTER the mint and BEFORE
// the save. The order is the point: a save that committed first and a delivery
// that then failed would kill the previous URL and never show the new one. A
// delivery error stops the call with nothing saved, so the previous token keeps
// serving; a save error after a delivery leaves the delivered value naming a
// selector that was never stored, which the caller retracts.
func (service *CalendarFeedSettingsService) GenerateFeedToken(ctx context.Context, userID uint, options CalendarFeedLinkOptions, deliver func(token, selector string) error) (string, error) {
	if service.switchedOff {
		return "", ErrCalendarFeedSwitchedOff
	}
	fullToken, columns, err := GenerateCalendarFeedToken(service.secretKey)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrCalendarFeedTokenGenerate, err)
	}
	columns.DetailedTitles = options.DetailedTitles
	columns.PeriodSpan = options.PeriodSpan
	columns.FertileWindow = options.FertileWindow
	if options.Shown != "" {
		// The page's fingerprint names a selector only if the stored one still
		// matches it; the write then compares that selector in its transaction.
		stored, err := service.users.LoadSettingsByID(ctx, userID)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrCalendarFeedTokenPersist, err)
		}
		if !ShownHolds(options.Shown, calendarFeedShown(stored.CalendarFeedSelector)) {
			return "", ErrCalendarFeedChanged
		}
		columns.ReplacesSelector = &stored.CalendarFeedSelector
	}
	if deliver != nil {
		if err := deliver(fullToken, columns.Selector); err != nil {
			return "", fmt.Errorf("%w: %v", ErrCalendarFeedTokenDeliver, err)
		}
	}
	if err := service.withinOwnerSession(ctx, userID, func(users CalendarFeedTokenWriter) error {
		return users.SaveCalendarFeedToken(ctx, userID, columns)
	}); err != nil {
		// Kept whole: a half-advanced fence arrives joined to the refusal.
		if errors.Is(err, ErrAuthSessionVersionChanged) || errors.Is(err, ErrCalendarFeedChanged) {
			return "", fmt.Errorf("%w: %w", ErrCalendarFeedTokenPersist, err)
		}
		return "", fmt.Errorf("%w: %v", ErrCalendarFeedTokenPersist, err)
	}
	return fullToken, nil
}

// RevokeFeedToken disables the owner's feed by NULLing both token columns,
// scoped strictly to userID. After it commits, any previously-issued feed URL
// 404s (its selector resolves no row). Idempotent: revoking an already-off feed
// is a no-op write that still succeeds.
func (service *CalendarFeedSettingsService) RevokeFeedToken(ctx context.Context, userID uint) error {
	if err := service.users.ClearCalendarFeedToken(ctx, userID); err != nil {
		return fmt.Errorf("%w: %v", ErrCalendarFeedTokenPersist, err)
	}
	return nil
}

// ClaimFeedReveal consumes the owner's one-time reveal of the subscribe URL and
// reports whether THIS call is the one that got it. False means the reveal was
// already spent — a replayed sealed cookie, a second tab, a re-issued request —
// and the caller must render no URL and audit no egress.
//
// Retracting the sealed cookie in the reveal response asks the browser to forget
// the value and cannot bind a client that kept it, which is why the mark is what
// makes "shown exactly once" true.
//
// A zero userID is refused here, before the repository is reached: an absent
// owner id is invalid input, not a claim that applies to whichever row comes
// first. The compare-and-set below would match no row either — the guard makes
// the refusal explicit rather than resting on that.
//
// selector is the one the sealed reveal was minted for: an empty one is refused
// here as a zero owner id is, and the repository matches it against the row, so
// a reveal minted for an earlier link claims nothing after a rotation.
func (service *CalendarFeedSettingsService) ClaimFeedReveal(ctx context.Context, userID uint, selector string, revealedAt time.Time) (bool, error) {
	if userID == 0 {
		return false, fmt.Errorf("%w: calendar feed reveal requires an owner id", ErrCalendarFeedTokenPersist)
	}
	if selector == "" {
		return false, fmt.Errorf("%w: calendar feed reveal requires a selector", ErrCalendarFeedTokenPersist)
	}
	claimed, err := service.users.ClaimCalendarFeedReveal(ctx, userID, selector, revealedAt)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrCalendarFeedTokenPersist, err)
	}
	return claimed, nil
}

// CalendarFeedStatus is the render-safe projection the settings view uses. It
// carries no token, no selector and no URL, so a normal settings load can
// describe the feed without any secret reaching the page.
//
// Known is the field a load failure needs. Without it the zero value said
// "no feed configured", which is a claim about the ROW made by a read that never
// saw the row -- and the one claim an owner would act on by generating a second
// token beside a first one that still works.
//
// RevealedAt marks the one-time reveal as CONSUMED. It is not a fetch record on
// its own: it says the link was shown to a person once, never whether anyone
// subscribed.
//
// LastPolledOn (migration 040, WEB-46) is the one deliberate exception to "polls
// of the .ics feed are unaudited": the owner's calendar day on which a
// successful, token-verified poll most recently served the feed, coarsened to
// day granularity with no IP, no user agent and no per-request row. It is not
// a fetch count and not a client identity — only the one date.
//
// KeyEpoch is the row's stamp and CurrentKeyEpoch the value this instance
// derives from its running SECRET_KEY. Their comparison is the only honest thing
// that can be said about whether the issued link still resolves: the verifier
// plaintext is not stored and its MAC cannot be recomputed, so the presence of a
// selector proves the row exists and nothing more. CurrentKeyEpoch is empty when
// the epoch could not be derived, and a comparison against an empty value is
// never treated as a match.
type CalendarFeedStatus struct {
	Known      bool
	Configured bool
	// SwitchedOff says the server serves no feed at all (CalendarFeedSwitch).
	SwitchedOff     bool
	RevealedAt      *time.Time
	LastPolledOn    *time.Time
	KeyEpoch        string
	CurrentKeyEpoch string
	// DetailedTitles is the stored title choice (WEB-379). It describes the
	// stored link only, so a reader must ignore it when no link is configured.
	DetailedTitles bool
	// PeriodSpan and FertileWindow are the stored span choices (WEB-381), read
	// under the same rule as DetailedTitles.
	PeriodSpan    bool
	FertileWindow bool
	// Shown is the fingerprint a mint form sends back (calendarFeedShown).
	Shown string
}

// CalendarFeedLinkOptions are the owner's per-link choices from the generate or
// rotate form. Every field defaults to false, which keeps the feed body as it
// was before each opt-in existed. They belong to the link they were chosen for:
// written beside its token and reset by every disarm.
type CalendarFeedLinkOptions struct {
	// DetailedTitles names the estimate type in event titles (WEB-379).
	DetailedTitles bool
	// PeriodSpan sends each predicted period as a multi-day span once the
	// period length has been observed (WEB-381).
	PeriodSpan bool
	// FertileWindow adds the estimated fertile window the calendar grid shades
	// (WEB-381).
	FertileWindow bool
	// Shown is the link state the asking page rendered (CalendarFeedStatus.Shown).
	// Empty, the mint replaces whatever is stored, as for a caller with no page.
	Shown string
}

// BuildFeedStatus derives the render-safe feed projection for an owner, scoped
// to userID. The verifier plaintext is never stored and never read here, so this
// seam cannot leak the token. A load error yields the zero value, whose Known is
// false: the caller must render "unknown", never "not configured".
func (service *CalendarFeedSettingsService) BuildFeedStatus(ctx context.Context, userID uint) CalendarFeedStatus {
	user, err := service.users.LoadSettingsByID(ctx, userID)
	if err != nil {
		return CalendarFeedStatus{}
	}
	// A derivation failure (no SECRET_KEY) leaves CurrentKeyEpoch empty, which the
	// state machine reads as "cannot judge" rather than as a mismatch: telling an
	// owner their link was issued under a superseded key because this process
	// could not derive its own epoch would be a guess wearing a fact's clothes.
	currentEpoch, epochErr := security.CalendarFeedKeyEpoch(service.secretKey)
	// codecov:ignore:start -- unreachable on a wired instance: the derivation
	// fails only for an EMPTY secret key, and every composition root supplies
	// one. Kept because the alternative to leaving the epoch empty is reporting a
	// mismatch this process never measured.
	if epochErr != nil {
		currentEpoch = ""
	}
	// codecov:ignore:end
	return CalendarFeedStatus{
		Known:           true,
		SwitchedOff:     service.switchedOff,
		Configured:      strings.TrimSpace(user.CalendarFeedSelector) != "",
		RevealedAt:      user.CalendarFeedRevealedAt,
		LastPolledOn:    user.CalendarFeedLastPolledOn,
		KeyEpoch:        strings.TrimSpace(user.CalendarFeedKeyEpoch),
		CurrentKeyEpoch: currentEpoch,
		DetailedTitles:  user.CalendarFeedDetailedTitles,
		PeriodSpan:      user.CalendarFeedPeriodSpan,
		FertileWindow:   user.CalendarFeedFertileWindow,
		Shown:           calendarFeedShown(user.CalendarFeedSelector),
	}
}
