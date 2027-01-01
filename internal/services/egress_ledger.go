package services

import (
	"context"
	"crypto/subtle"
	"log"
	"net"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The egress ledger: one owner-scoped account of every path by which anything
// about an owner can leave this instance, and of what each path can PROVE.
//
// The organizing rule is that a rendered state is a proposition whose falsifier
// the code can detect. "Active" is not such a proposition for a calendar feed:
// the verifier plaintext is never stored and its MAC cannot be recomputed, so a
// selector proves a row exists and nothing else — after a SECRET_KEY rotation
// the row still has a selector and the issued link no longer resolves. Nor is a
// claim watermark a delivery time: it is a cycle anchor written BEFORE the POST
// and restored when the POST fails. Every field below is chosen so that the
// sentence it drives can be shown wrong by something the instance observes.
//
// What is deliberately absent is as load-bearing as what is here. There is no
// count, no "in use" and no rotation history for the .ics feed: polls are
// unaudited on purpose, and adding a field here beyond the one exception below
// is how that decision would be reversed by accident. The one exception is
// LastPolledOn (migration 040, WEB-46): the owner's calendar day of the most
// recent successful, token-verified poll, coarsened to day granularity with no
// IP, no user agent and no per-request row — an owner-facing signal, not a
// per-request log. There is no "revoked" either — revoke,
// the restore fence, the rotation sentinel and a recovery-code regeneration all
// clear the same three columns, so "revoked" is indistinguishable from "never
// created" and would be a sentence with no falsifier.

// EgressWebhookState is the webhook path's single mutually exclusive state.
type EgressWebhookState string

const (
	// EgressWebhookNotConfigured — no endpoint ciphertext is stored.
	EgressWebhookNotConfigured EgressWebhookState = "not_configured"
	// EgressWebhookUnreadable — an endpoint is stored and this instance cannot
	// open it. Evaluated BEFORE any toggle: a row whose ciphertext no longer
	// opens cannot deliver whatever its flags say, and ordering the toggles first
	// is how a broken key would stay invisible behind "delivery is off".
	EgressWebhookUnreadable EgressWebhookState = "unreadable"
	// EgressWebhookUnusable — the ciphertext opened and names no host. Distinct
	// from unreadable on purpose: one is a key problem, the other a stored-value
	// problem, and the owner's next action differs.
	EgressWebhookUnusable EgressWebhookState = "unusable"
	// EgressWebhookRefusedAddress — the stored host is an address the delivery
	// guard refuses before any request leaves (WebhookHostRefusedByAddressPolicy).
	// It is evaluated after the delivery-off toggle, so a row the owner switched
	// off never raises the heading, and it outranks outbound_disabled because
	// the operator CLI applies the same guard: a cron-driven pass would refuse
	// it too.
	EgressWebhookRefusedAddress EgressWebhookState = "refused_address"
	// EgressWebhookRefusedScheme and EgressWebhookRefusedPort — the URL policy
	// refuses the stored address. Judged where refused_address is, and ahead of
	// it, the order the deliverer applies.
	EgressWebhookRefusedScheme EgressWebhookState = "refused_scheme"
	EgressWebhookRefusedPort   EgressWebhookState = "refused_port"
	// EgressWebhookOutboundDisabled — the endpoint is readable but this instance
	// runs no delivery pass, so nothing will leave by this path whatever the
	// row says. REMINDER_SCHEDULER_ENABLED ships off, so this is the default
	// instance's honest answer.
	EgressWebhookOutboundDisabled EgressWebhookState = "outbound_disabled"
	// EgressWebhookStoredOff — delivery is switched off for this owner.
	EgressWebhookStoredOff EgressWebhookState = "stored_off"
	// EgressWebhookStoredNoKinds — delivery is on, no reminder kind is opted into
	// and the owner has no cycle-day reminder: nothing is due, ever.
	EgressWebhookStoredNoKinds EgressWebhookState = "stored_no_kinds"
	// EgressWebhookCycleDayUnknown — delivery is on, no reminder kind is opted
	// into, and the cycle-day reminders could not be read. The notify pass sends
	// those whatever the two kinds say, so "nothing is due" is not known here.
	EgressWebhookCycleDayUnknown EgressWebhookState = "cycle_day_unknown"
	// EgressWebhookArmed — a readable endpoint, delivery on, and at least one
	// reminder to send: an opted-in kind or a cycle-day reminder. It names all
	// three as possible and none as chosen: any one of them reaches the state.
	EgressWebhookArmed EgressWebhookState = "armed"
)

// EgressWebhookStates enumerates the webhook states in evaluation order. It is
// the order itself, not a list of names: a renderer or a test that walks it
// walks the precedence the state machine applies.
var EgressWebhookStates = []EgressWebhookState{
	EgressWebhookNotConfigured,
	EgressWebhookUnreadable,
	EgressWebhookUnusable,
	EgressWebhookRefusedScheme,
	EgressWebhookRefusedPort,
	EgressWebhookRefusedAddress,
	EgressWebhookOutboundDisabled,
	EgressWebhookStoredOff,
	EgressWebhookStoredNoKinds,
	EgressWebhookCycleDayUnknown,
	EgressWebhookArmed,
}

// EgressFeedState is the .ics feed path's single mutually exclusive state.
//
// None of these says the link works. The three "issued" states differ only in
// what the row's recorded key epoch permits saying, which is the whole of what
// is knowable: a stamp equal to the running epoch means the link was minted
// under the key this instance still holds, so whoever holds it can still be cut
// off by revoking it here.
type EgressFeedState string

const (
	// EgressFeedUnknown — the row could not be read, or this instance could not
	// derive its own key epoch. Not the same as "none": answering "no feed" from
	// a read that never saw the row invites the owner to mint a second link
	// beside one that still works.
	EgressFeedUnknown EgressFeedState = "unknown"
	// EgressFeedServerOff — the operator's switch is off and no link is stored.
	EgressFeedServerOff EgressFeedState = "server_off"
	// EgressFeedServerOffStored — the switch is off and a link is still stored. It
	// answers nothing now and would answer again if the switch went back on, so
	// the owner can still withdraw it.
	EgressFeedServerOffStored EgressFeedState = "server_off_stored"
	// EgressFeedNone — no selector is stored.
	EgressFeedNone EgressFeedState = "none"
	// EgressFeedIssuedBeforeRecorded — a link exists, minted before the epoch was
	// recorded (the column is not backfilled). Nothing can be said about which
	// key it was minted under.
	EgressFeedIssuedBeforeRecorded EgressFeedState = "issued_before_recorded"
	// EgressFeedIssuedPreviousKey — a link exists and was minted under a key this
	// instance no longer runs.
	EgressFeedIssuedPreviousKey EgressFeedState = "issued_previous_key"
	// EgressFeedIssuedCurrentKey — a link exists, minted under the running key.
	// The only state in which the ledger says the link can still be withdrawn
	// here.
	EgressFeedIssuedCurrentKey EgressFeedState = "issued_current_key"
)

// EgressFeedStates enumerates the feed states in evaluation order.
var EgressFeedStates = []EgressFeedState{
	EgressFeedUnknown,
	EgressFeedServerOff,
	EgressFeedServerOffStored,
	EgressFeedNone,
	EgressFeedIssuedBeforeRecorded,
	EgressFeedIssuedPreviousKey,
	EgressFeedIssuedCurrentKey,
}

// EgressSectionState is the section heading's own state. It is a full automaton
// over the two paths rather than a summary of either, because the combination
// both paths quiet — an endpoint saved but switched off, no feed — is the
// ordinary configuration and belonged to neither path's states.
type EgressSectionState string

const (
	// EgressSectionNeedsAttention dominates: something is stored that cannot do
	// what it looks like it does.
	EgressSectionNeedsAttention EgressSectionState = "needs_attention"
	// EgressSectionPathsEnabled — at least one path can carry something out.
	EgressSectionPathsEnabled EgressSectionState = "paths_enabled"
	// EgressSectionNoPathEnabled — nothing leaves by either path.
	EgressSectionNoPathEnabled EgressSectionState = "no_path_enabled"
)

// EgressSectionStates enumerates the heading states in precedence order.
var EgressSectionStates = []EgressSectionState{
	EgressSectionNeedsAttention,
	EgressSectionPathsEnabled,
	EgressSectionNoPathEnabled,
}

// EgressPayloadField names one field a path carries off the instance. The
// ledger lists them because "nothing leaves" is a claim about CONTENT, and a
// surface that enumerates the pipes while staying silent about what runs through
// them answers a weaker question than the one an owner asked.
type EgressPayloadField string

// WebhookPayloadFields lists what a webhook reminder carries, by its wire name.
// It is pinned against WebhookPayload itself, so a field added to or removed
// from that struct fails the suite rather than quietly changing what leaves
// while the page keeps describing the old shape.
//
// event_date is a PREDICTED date and disclaimer is the medical-safety sentence:
// both are payload, not decoration, and are named here as things that leave.
// event_date_end leaves only with a range, and cycle_day only with a cycle-day
// reminder; both are listed because they can leave.
func WebhookPayloadFields() []EgressPayloadField {
	return []EgressPayloadField{
		"title",
		"message",
		"disclaimer",
		"type",
		"event_date",
		"event_date_end",
		"lead_days",
		"cycle_day",
	}
}

// CalendarFeedPayloadFields lists the iCalendar properties one feed event
// carries. It is pinned against a rendered feed rather than against a struct,
// because the builder writes properties directly.
//
// uid is listed for the same reason event_date is listed above: it is built from
// the reminder kind and its date, so the kind leaves in it even though the
// summary is deliberately neutral.
func CalendarFeedPayloadFields() []EgressPayloadField {
	return []EgressPayloadField{
		"uid",
		"dtstamp",
		"dtstart",
		"dtend",
		"summary",
		"description",
		"transp",
	}
}

// EgressWebhookLedger is the webhook path's rendered account. The three stored
// toggles ride it rather than the page's unconditional view data: they are this
// owner's delivery configuration, and a session that is not the owner must
// receive their ABSENCE, not a false reading of them.
type EgressWebhookLedger struct {
	State           EgressWebhookState
	Enabled         bool
	NotifyPeriod    bool
	NotifyOvulation bool
	// Host is at most a hostname, and only in a state that opened the ciphertext.
	Host string
	// Destination is host[:port] plus a masked path (a route segment, an ellipsis,
	// the last four characters), for the owner's own page (see
	// webhookDestinationDisplay). Present exactly when Host is.
	Destination string
	// LastDeliveredAt is the ONLY delivery evidence, and it comes only from
	// webhook_last_delivered_at, written after a 2xx. It is suppressed in every
	// state that cannot vouch for the endpoint it would describe.
	LastDeliveredAt *time.Time
	// LastFailedAt and LastFailureReason are the last failed delivery (WEB-612),
	// suppressed in the same states as LastDeliveredAt. The reason has already
	// passed PublicWebhookFailureReason for this instance's address policy.
	LastFailedAt      *time.Time
	LastFailureReason WebhookFailureReason
	// PrivateAddressesRefused is the instance's WEBHOOK_BLOCK_PRIVATE_ADDRESSES
	// gate, reported only where a host was derived: a hostname that resolves to a
	// private address is refused at send time, which the page can say but not
	// predict without resolving the name.
	PrivateAddressesRefused bool
	// Shown and AddressShown are the fingerprints the webhook and reminder forms
	// post back (webhookShown, webhookAddressShown).
	Shown         string
	AddressShown  string
	PayloadFields []EgressPayloadField
}

// EgressFeedLedger is the .ics path's rendered account.
type EgressFeedLedger struct {
	State EgressFeedState
	// RevealedAt marks the one-time reveal as CONSUMED. It is not a fetch, not a
	// display, and not a count: the server observes a claim being spent and
	// nothing about whether the link was ever opened.
	RevealedAt *time.Time
	// LastPolledOn is the owner's calendar day of the most recent successful,
	// token-verified poll (migration 040, WEB-46) — the one deliberate exception
	// to "polls are unaudited" the comment above names.
	LastPolledOn *time.Time
	// DetailedTitles reports the stored link's title choice (WEB-379). It is
	// false whenever no link is stored: there is no feed for it to describe.
	// It is the CHOICE, not the rendered body: BuildCalendarFeedICS still sends
	// the neutral title when a required localized title resolves blank. The
	// ledger may name more than leaves the instance, never less (WEB-529).
	DetailedTitles bool
	// PeriodSpan and FertileWindow report the stored link's span choices
	// (WEB-381), false whenever no link is stored, like DetailedTitles. They
	// too describe the choice: a gate that withholds a span today does not
	// clear them.
	PeriodSpan    bool
	FertileWindow bool
	// Shown is the stored link state the card's mint forms send back.
	Shown         string
	PayloadFields []EgressPayloadField
}

// EgressLedger is the whole owner-scoped account. It is built only for an owner
// and reaches the view layer only through a gated optional block, so a session
// that is not the row's owner receives no field of it at all — not a false one.
type EgressLedger struct {
	Section EgressSectionState
	Webhook EgressWebhookLedger
	Feed    EgressFeedLedger
	// CycleDay is the owner's cycle-day reminder rules (WEB-383), which ride the
	// webhook path.
	CycleDay EgressCycleDayLedger
}

// EgressCycleDayLedger lists the rules without their send watermark: a claim is
// not delivery evidence, so it never reaches the view. Readable is false when
// the rules could not be loaded; the view then offers no add form.
type EgressCycleDayLedger struct {
	Readable bool
	Rules    []EgressCycleDayRule
}

// EgressCycleDayRule is one rule as the settings card shows it.
type EgressCycleDayRule struct {
	ID           uint
	CycleDay     int
	RemindAtHour int
	Label        string
	SendLabel    bool
	// Shown is the fingerprint the rule's forms post back.
	Shown string
}

// EgressLedgerCycleDayReader is the rules seam (*db.CycleDayReminderRepository).
type EgressLedgerCycleDayReader interface {
	ListByUser(ctx context.Context, userID uint) ([]models.CycleDayReminder, error)
}

// WithCycleDayReminders wires the rules reader into the ledger.
func (service *EgressLedgerService) WithCycleDayReminders(reader EgressLedgerCycleDayReader) *EgressLedgerService {
	service.cycleDay = reader
	return service
}

func (service *EgressLedgerService) buildCycleDayLedger(ctx context.Context, userID uint) EgressCycleDayLedger {
	if service.cycleDay == nil {
		return EgressCycleDayLedger{}
	}
	rules, err := service.cycleDay.ListByUser(ctx, userID)
	if err != nil {
		log.Printf("egress ledger: load cycle-day reminders failed, owner id=%d", userID)
		return EgressCycleDayLedger{}
	}
	ledger := EgressCycleDayLedger{Readable: true, Rules: make([]EgressCycleDayRule, 0, len(rules))}
	for _, rule := range rules {
		ledger.Rules = append(ledger.Rules, EgressCycleDayRule{
			ID:           rule.ID,
			CycleDay:     rule.CycleDay,
			RemindAtHour: rule.RemindAtHour,
			Label:        rule.Label,
			SendLabel:    rule.SendLabel,
			Shown:        cycleDayReminderShown(rule.CycleDay, rule.RemindAtHour, rule.Label, rule.SendLabel),
		})
	}
	return ledger
}

// EgressLedgerWebhookDisplayBuilder is the readability seam. It exists so the
// ledger never holds the secret key and never sees a decrypt error's text.
type EgressLedgerWebhookDisplayBuilder interface {
	BuildWebhookURLDisplay(userID uint, encryptedURL string) WebhookURLDisplay
}

// EgressLedgerFeedStatusBuilder is the feed seam. It returns no token, no
// selector and no URL.
type EgressLedgerFeedStatusBuilder interface {
	BuildFeedStatus(ctx context.Context, userID uint) CalendarFeedStatus
}

// EgressLedgerService assembles the ledger. outboundDeliveryEnabled is a domain
// fact — "this instance runs a delivery pass" — resolved once at composition
// time from the runtime configuration, so no handler and no template ever reads
// configuration for itself.
type EgressLedgerService struct {
	webhook                 EgressLedgerWebhookDisplayBuilder
	feed                    EgressLedgerFeedStatusBuilder
	outboundDeliveryEnabled bool
	blockPrivateAddresses   bool
	// showNetworkFailureReasons is false until WithAddressPolicy says private
	// addresses are allowed, so an unwired ledger renders only merged reasons.
	showNetworkFailureReasons bool
	cycleDay                  EgressLedgerCycleDayReader
}

// WithAddressPolicy wires the resolved WEBHOOK_BLOCK_PRIVATE_ADDRESSES gate, the
// same value the deliverer is built from.
func (service *EgressLedgerService) WithAddressPolicy(blockPrivateAddresses bool) *EgressLedgerService {
	service.blockPrivateAddresses = blockPrivateAddresses
	service.showNetworkFailureReasons = !blockPrivateAddresses
	return service
}

// NewEgressLedgerService wires the ledger.
func NewEgressLedgerService(webhook EgressLedgerWebhookDisplayBuilder, feed EgressLedgerFeedStatusBuilder, outboundDeliveryEnabled bool) *EgressLedgerService {
	return &EgressLedgerService{webhook: webhook, feed: feed, outboundDeliveryEnabled: outboundDeliveryEnabled}
}

// EgressLedgerInput is exactly what the ledger may see of an owner's row, and it
// is a struct rather than models.User for the reason the whole surface exists:
// the two claim watermarks are not delivery evidence, and the argument that they
// never reach the view is stronger when they never reach the frame. A guard over
// identifiers catches them being NAMED here; this makes them unavailable, so the
// mistake is a compile error rather than a review finding.
//
// EncryptedWebhookURL is ciphertext and is opened only behind the readability
// seam: the ledger holds no key and sees no decrypt error's text.
type EgressLedgerInput struct {
	UserID              uint
	EncryptedWebhookURL string
	WebhookEnabled      bool
	NotifyPeriod        bool
	NotifyOvulation     bool
	LastDeliveredAt     *time.Time
	LastFailedAt        *time.Time
	LastFailureReason   string
}

// EgressLedgerInputFromUser narrows a loaded row to what the ledger reads. It is
// the one place a models.User and the ledger meet, and it copies eight fields by
// name — a ninth cannot arrive by widening a struct somewhere else.
func EgressLedgerInputFromUser(user models.User) EgressLedgerInput {
	input := EgressLedgerInput{
		UserID:              user.ID,
		EncryptedWebhookURL: user.WebhookURL,
		WebhookEnabled:      user.WebhookEnabled,
		NotifyPeriod:        user.WebhookNotifyPeriod,
		NotifyOvulation:     user.WebhookNotifyOvulation,
		LastDeliveredAt:     user.WebhookLastDeliveredAt,
		LastFailedAt:        user.WebhookLastFailedAt,
	}
	if user.WebhookLastFailureReason != nil {
		input.LastFailureReason = *user.WebhookLastFailureReason
	}
	return input
}

// BuildEgressLedger derives the ledger for one owner. row carries the webhook
// columns already loaded by the settings projection; the feed half is read
// through its own seam, which is where a load failure becomes "unknown".
func (service *EgressLedgerService) BuildEgressLedger(ctx context.Context, row EgressLedgerInput) EgressLedger {
	display := service.webhook.BuildWebhookURLDisplay(row.UserID, row.EncryptedWebhookURL)
	cycleDay := service.buildCycleDayLedger(ctx, row.UserID)
	intrinsicState := resolveIntrinsicWebhookState(row, cycleDay, display, service.blockPrivateAddresses)
	webhookState := service.applyOutboundDeliveryOverlay(intrinsicState)
	host := webhookHostForState(webhookState, display)

	feedStatus := service.feed.BuildFeedStatus(ctx, row.UserID)
	feedState := resolveFeedState(feedStatus)

	lastFailedAt := deliveryEvidenceForState(webhookState, row.LastFailedAt)
	var lastFailureReason WebhookFailureReason
	if lastFailedAt != nil {
		lastFailureReason = PublicWebhookFailureReason(WebhookFailureReason(row.LastFailureReason), !service.showNetworkFailureReasons)
	}

	return EgressLedger{
		Section: resolveEgressSectionState(intrinsicState, feedState),
		Webhook: EgressWebhookLedger{
			State:             webhookState,
			Enabled:           row.WebhookEnabled,
			NotifyPeriod:      row.NotifyPeriod,
			NotifyOvulation:   row.NotifyOvulation,
			Host:              host,
			Destination:       webhookDestinationForState(webhookState, display),
			LastDeliveredAt:   deliveryEvidenceForState(webhookState, row.LastDeliveredAt),
			LastFailedAt:      lastFailedAt,
			LastFailureReason: lastFailureReason,
			PrivateAddressesRefused: service.blockPrivateAddresses && row.WebhookEnabled &&
				host != "" && net.ParseIP(host) == nil && webhookState != EgressWebhookRefusedAddress &&
				webhookState != EgressWebhookRefusedScheme && webhookState != EgressWebhookRefusedPort,
			PayloadFields: WebhookPayloadFields(),
			Shown:         webhookShown(row.EncryptedWebhookURL, row.WebhookEnabled, row.NotifyPeriod, row.NotifyOvulation),
			AddressShown:  webhookAddressShown(row.EncryptedWebhookURL),
		},
		Feed: EgressFeedLedger{
			State:          feedState,
			RevealedAt:     revealEvidenceForState(feedState, feedStatus.RevealedAt),
			LastPolledOn:   pollEvidenceForState(feedState, feedStatus.LastPolledOn),
			DetailedTitles: feedStatus.Configured && feedStatus.DetailedTitles,
			PeriodSpan:     feedStatus.Configured && feedStatus.PeriodSpan,
			FertileWindow:  feedStatus.Configured && feedStatus.FertileWindow,
			Shown:          feedStatus.Shown,
			PayloadFields:  CalendarFeedPayloadFields(),
		},
		CycleDay: cycleDay,
	}
}

// resolveIntrinsicWebhookState answers what THIS ROW is, in the one order the
// states may be evaluated in: readability before every toggle, so a row whose
// ciphertext no longer opens reports the key problem instead of hiding it behind
// a flag that cannot matter.
//
// It deliberately knows nothing about whether this instance runs a delivery
// pass. That is an instance-wide fact, laid over the answer below, and keeping
// it out of here is what leaves exactly ONE place that decides whether a row is
// armed -- the heading needs that judgement too, and a second predicate spelling
// it out again is the same rule written twice.
func resolveIntrinsicWebhookState(row EgressLedgerInput, cycleDay EgressCycleDayLedger, display WebhookURLDisplay, blockPrivateAddresses bool) EgressWebhookState {
	switch {
	case display.Readability == WebhookURLAbsent:
		return EgressWebhookNotConfigured
	case display.Readability == WebhookURLUnreadable:
		return EgressWebhookUnreadable
	case strings.TrimSpace(display.Host) == "":
		return EgressWebhookUnusable
	case !row.WebhookEnabled:
		return EgressWebhookStoredOff
	case display.Refusal == WebhookURLRefusedScheme:
		return EgressWebhookRefusedScheme
	case display.Refusal == WebhookURLRefusedPort:
		return EgressWebhookRefusedPort
	case WebhookHostRefusedByAddressPolicy(display.Host, blockPrivateAddresses):
		return EgressWebhookRefusedAddress
	case row.NotifyPeriod || row.NotifyOvulation || len(cycleDay.Rules) > 0:
		return EgressWebhookArmed
	case !cycleDay.Readable:
		return EgressWebhookCycleDayUnknown
	default:
		return EgressWebhookStoredNoKinds
	}
}

// applyOutboundDeliveryOverlay lays the instance-wide fact over the row's own
// state, which is what this path's rendered precedence means: an instance that
// runs no delivery pass says so rather than reporting per-owner toggles that
// cannot take effect.
//
// It covers exactly the four states that ARE delivery configuration.
// not_configured, unreadable and unusable outrank it because they are facts
// about the stored row that no instance setting explains away, and a broken key
// reported as "delivery is switched off" is how one would stay invisible.
func (service *EgressLedgerService) applyOutboundDeliveryOverlay(intrinsic EgressWebhookState) EgressWebhookState {
	if service.outboundDeliveryEnabled {
		return intrinsic
	}
	switch intrinsic {
	case EgressWebhookStoredOff, EgressWebhookStoredNoKinds, EgressWebhookCycleDayUnknown, EgressWebhookArmed:
		return EgressWebhookOutboundDisabled
	}
	return intrinsic
}

// resolveFeedState answers only what the recorded epoch permits. An instance
// that cannot derive its own epoch says "unknown" rather than reporting a
// mismatch it did not measure.
func resolveFeedState(status CalendarFeedStatus) EgressFeedState {
	switch {
	case !status.Known:
		return EgressFeedUnknown
	case status.SwitchedOff && status.Configured:
		return EgressFeedServerOffStored
	case status.SwitchedOff:
		return EgressFeedServerOff
	case !status.Configured:
		return EgressFeedNone
	case status.CurrentKeyEpoch == "":
		return EgressFeedUnknown
	case status.KeyEpoch == "":
		return EgressFeedIssuedBeforeRecorded
	case subtle.ConstantTimeCompare([]byte(status.KeyEpoch), []byte(status.CurrentKeyEpoch)) != 1:
		return EgressFeedIssuedPreviousKey
	default:
		return EgressFeedIssuedCurrentKey
	}
}

// resolveEgressSectionState is the heading automaton, and it reads the INTRINSIC
// webhook state on purpose. needs_attention dominates so a working path never
// masks a broken one.
//
// Asking the intrinsic state whether it is armed is the whole of what the
// heading has to know about this path. The rendered state cannot answer it on a
// default instance: outbound_disabled collapses stored_off, stored_no_kinds,
// cycle_day_unknown and armed into one word, and the heading needs them apart, because "this PROCESS
// runs no reminder pass" is not "nothing can reach the endpoint" -- the operator
// CLI delivers from cron on exactly the instances that ship the scheduler off.
// So the heading errs toward warning for an armed row, and must not for a row
// the owner switched off, which on that instance wears the same rendered state.
func resolveEgressSectionState(webhook EgressWebhookState, feed EgressFeedState) EgressSectionState {
	switch webhook {
	case EgressWebhookUnreadable, EgressWebhookUnusable, EgressWebhookRefusedScheme,
		EgressWebhookRefusedPort, EgressWebhookRefusedAddress, EgressWebhookCycleDayUnknown:
		return EgressSectionNeedsAttention
	}
	switch feed {
	case EgressFeedUnknown, EgressFeedIssuedPreviousKey:
		return EgressSectionNeedsAttention
	}
	if webhook == EgressWebhookArmed {
		return EgressSectionPathsEnabled
	}
	switch feed {
	case EgressFeedIssuedCurrentKey, EgressFeedIssuedBeforeRecorded:
		return EgressSectionPathsEnabled
	}
	return EgressSectionNoPathEnabled
}

// webhookHostForState surfaces a host only where one was actually derived.
func webhookHostForState(state EgressWebhookState, display WebhookURLDisplay) string {
	if state == EgressWebhookNotConfigured || state == EgressWebhookUnreadable {
		return ""
	}
	return display.Host
}

// webhookDestinationForState follows webhookHostForState: the destination
// is shown exactly where the host is, and nowhere a host was not derived.
func webhookDestinationForState(state EgressWebhookState, display WebhookURLDisplay) string {
	if state == EgressWebhookNotConfigured || state == EgressWebhookUnreadable {
		return ""
	}
	return display.Destination
}

// deliveryEvidenceForState suppresses the delivery mark in every state that
// cannot vouch for the endpoint the mark describes.
//
// The suppression is not cosmetic. The clearing rule fires on a SAVE, so a row
// whose ciphertext stopped opening — a rotated key, never re-saved — still holds
// the mark from the last delivery under the old key. Rendered unconditionally it
// would read "the last delivery was accepted on <date>" directly beneath "this
// instance can no longer open that endpoint".
//
// outbound_disabled vouches: the endpoint opened, a save that changes it clears
// the mark, and `ovumcy notify` from cron writes the mark while this process runs
// no pass. Hiding it there made the card say that no delivery is recorded.
func deliveryEvidenceForState(state EgressWebhookState, deliveredAt *time.Time) *time.Time {
	if !state.VouchesForEndpoint() {
		return nil
	}
	return deliveredAt
}

// VouchesForEndpoint reports whether the card may speak about deliveries to the
// stored endpoint: whether one is stored and opens to a usable address.
func (state EgressWebhookState) VouchesForEndpoint() bool {
	switch state {
	case EgressWebhookNotConfigured, EgressWebhookUnreadable, EgressWebhookUnusable:
		return false
	}
	return true
}

// revealEvidenceForState suppresses the reveal mark where there is no link for
// it to be about.
func revealEvidenceForState(state EgressFeedState, revealedAt *time.Time) *time.Time {
	if state == EgressFeedUnknown || state == EgressFeedNone || state == EgressFeedServerOff {
		return nil
	}
	return revealedAt
}

// pollEvidenceForState suppresses the last-polled mark where there is no link
// for it to be about, on the same two states revealEvidenceForState suppresses
// on: a mark rendered for an unread row or an absent link would be a date about
// nothing. It is not suppressed for EgressFeedIssuedPreviousKey, exactly as the
// reveal mark is not — a poll recorded under a since-rotated key is still true
// history about a link that existed, not a claim about the current one.
func pollEvidenceForState(state EgressFeedState, lastPolledOn *time.Time) *time.Time {
	if state == EgressFeedUnknown || state == EgressFeedNone || state == EgressFeedServerOff {
		return nil
	}
	return lastPolledOn
}
