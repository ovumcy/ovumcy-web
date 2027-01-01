package api

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Transport-side projection of the egress ledger.
//
// Every i18n key below is a LITERAL at its own call site. The natural shape here
// is fmt.Sprintf("settings.egress.state.webhook.%s", state), and it is refused:
// the reachability barrier resolves computed key families only through a
// registered enumerator, so an assembled key would either fail the run by name
// or, once registered, put the catalogue's reachability behind a second
// declaration that can drift from this switch. A literal per state keeps the
// sweep able to see every key without knowing anything about this file.
//
// Every switch below is total over its enumeration, and
// TestEgressLedgerViewModelNamesAKeyForEveryState walks those enumerations to
// prove it. Each therefore ends in an unreachable empty return, kept so a state
// added without a case renders a blank line rather than failing the request, and
// marked once here instead of arguing the same point at three call sites.

// settingsEgressPathView is one path's rendered row. The timestamp is carried as
// two separate strings — a machine-readable attribute value and a display string
// — so no translated sentence ever has to interpolate a date.
type settingsEgressPathView struct {
	State        string
	StateKey     string
	Host         string
	Destination  string
	EvidenceKey  string
	EvidenceISO  string
	EvidenceText string
	PayloadKeys  []string
	// PolledKey/PolledISO/PolledText carry the calendar-feed last-polled mark
	// (WEB-46); left zero on the webhook path, which has no such mark.
	PolledKey  string
	PolledISO  string
	PolledText string
	// PolicyKey names the address-policy sentence on the webhook path; empty
	// where the instance refuses no private address or no host was derived.
	PolicyKey string
	// FailureISO/FailureText/FailureReasonKey carry the last failed delivery on
	// the webhook path (WEB-612); all empty when none is recorded.
	FailureISO       string
	FailureText      string
	FailureReasonKey string
}

// settingsEgressView is the whole owner-only block.
type settingsEgressView struct {
	Section    string
	SectionKey string

	Webhook settingsEgressPathView
	// WebhookRemovable is false only when there is no endpoint to withdraw.
	WebhookRemovable bool
	// WebhookTestable offers the test message (WEB-613) only for a readable,
	// usable endpoint on an instance that delivers: the three states the
	// outbound-disabled overlay replaces.
	WebhookTestable bool
	Enabled         bool
	NotifyPeriod    bool
	NotifyOvulation bool
	// WebhookShown is what the Save and Remove forms post back.
	WebhookShown string

	Feed settingsEgressPathView
	// FeedActionable is false while the row could not be read: offering "create a
	// link" there is how an owner ends up with a second link beside one that
	// still works.
	FeedActionable bool
	// FeedTokenPresent chooses rotate+withdraw over create.
	FeedTokenPresent bool
	// FeedMintable is false while the server's switch is off: create and rotate
	// would be refused, and only withdrawing a stored link is offered.
	FeedMintable bool
	// FeedDetailedTitles pre-checks the rotate form's title opt-in with the
	// stored link's choice (WEB-379). Always false when no link is stored.
	FeedDetailedTitles bool
	// FeedPeriodSpan and FeedFertileWindow pre-check the rotate form's span
	// opt-ins with the stored link's choices (WEB-381). Always false when no
	// link is stored.
	FeedPeriodSpan    bool
	FeedFertileWindow bool
	// FeedShown is the hidden field of both mint forms: the link state this
	// card shows, so a mint from an outdated card is refused.
	FeedShown string

	// ResultPath names the control group the answer's result belongs beside:
	// egressResultWebhook or egressResultFeed. Empty for a plain page load, where
	// no result exists and no focus is moved.
	ResultPath string
	// DraftWebhookURL is what the owner typed into a webhook save the service
	// REFUSED as an invalid URL, handed back so a typo can be fixed rather than
	// retyped. It is set on that refusal path only and never from the stored
	// endpoint: a successful save, a reload and every other refusal leave it
	// empty, so the stored URL still never leaves the server.
	DraftWebhookURL string

	// CycleDay is the cycle-day reminder rules block (WEB-383).
	CycleDay settingsEgressCycleDayView
}

// settingsEgressCycleDayView is the rules block. CanAdd is false while the rules
// could not be read or the per-owner cap is reached. LabelHost names where an
// opted-in label would be sent, so the warning beside the opt-in says it.
type settingsEgressCycleDayView struct {
	Readable  bool
	Rules     []services.EgressCycleDayRule
	CanAdd    bool
	Hours     []int
	MinDay    int
	MaxDay    int
	MaxLabel  int
	LabelHost string
	// AddressShown is what each reminder form posts back about the destination
	// its warning named.
	AddressShown string
}

func buildSettingsEgressCycleDayView(ledger services.EgressLedger) settingsEgressCycleDayView {
	hours := make([]int, 24)
	for hour := range hours {
		hours[hour] = hour
	}
	return settingsEgressCycleDayView{
		Readable:  ledger.CycleDay.Readable,
		Rules:     ledger.CycleDay.Rules,
		CanAdd:    ledger.CycleDay.Readable && len(ledger.CycleDay.Rules) < models.CycleDayReminderMaxPerOwner,
		Hours:     hours,
		MinDay:    models.CycleDayReminderMinDay,
		MaxDay:    models.CycleDayReminderMaxDay,
		MaxLabel:  models.CycleDayReminderLabelMaxRunes,
		LabelHost: ledger.Webhook.Host,

		AddressShown: ledger.Webhook.AddressShown,
	}
}

const (
	egressResultWebhook = "webhook"
	egressResultFeed    = "feed"
	// egressResultCycleDay answers a cycle-day reminder rule write (WEB-383).
	egressResultCycleDay = "cycle_day"
)

// buildSettingsEgressView projects the domain ledger onto the template's view.
func buildSettingsEgressView(c fiber.Ctx, ledger services.EgressLedger, location *time.Location) settingsEgressView {
	language := currentLanguage(c)

	// An endpoint the server cannot open gets no evidence line: the ledger holds
	// back the mark there, and "none" would deny a delivery that is recorded.
	webhookEvidenceKey := ""
	if ledger.Webhook.LastDeliveredAt != nil {
		webhookEvidenceKey = "settings.egress.evidence.webhook.recorded"
	} else if ledger.Webhook.State == services.EgressWebhookNotConfigured || ledger.Webhook.State.VouchesForEndpoint() {
		webhookEvidenceKey = "settings.egress.evidence.webhook.none"
	}
	feedEvidenceKey := "settings.egress.evidence.feed.none"
	if ledger.Feed.RevealedAt != nil {
		feedEvidenceKey = "settings.egress.evidence.feed.recorded"
	}
	// No link, or a row that could not be read, gets no polled line at all: the
	// "none" sentence is a statement about a stored link and would otherwise
	// assert something the server never observed.
	feedPolledKey := ""
	if egressFeedTokenPresent(ledger.Feed.State) {
		feedPolledKey = "settings.egress.feed_polled.none"
		if ledger.Feed.LastPolledOn != nil {
			feedPolledKey = "settings.egress.feed_polled.recorded"
		}
	}

	webhookISO, webhookText := egressTimestampStrings(language, location, ledger.Webhook.LastDeliveredAt)
	failureISO, failureText := egressTimestampStrings(language, location, ledger.Webhook.LastFailedAt)
	failureReasonKey := ""
	if ledger.Webhook.LastFailedAt != nil {
		failureReasonKey = egressWebhookFailureReasonMessageKey(ledger.Webhook.LastFailureReason)
	}
	feedISO, feedText := egressTimestampStrings(language, location, ledger.Feed.RevealedAt)
	feedPolledISO, feedPolledText := feedPolledDisplayString(language, ledger.Feed.LastPolledOn)

	return settingsEgressView{
		Section:    string(ledger.Section),
		SectionKey: egressSectionStateMessageKey(ledger.Section),

		Webhook: settingsEgressPathView{
			State:        string(ledger.Webhook.State),
			StateKey:     egressWebhookStateMessageKey(ledger.Webhook.State),
			Host:         ledger.Webhook.Host,
			Destination:  ledger.Webhook.Destination,
			EvidenceKey:  webhookEvidenceKey,
			EvidenceISO:  webhookISO,
			EvidenceText: webhookText,
			PayloadKeys:  egressWebhookPayloadMessageKeys(ledger.Webhook.PayloadFields),
			PolicyKey:    egressWebhookPolicyMessageKey(ledger.Webhook.PrivateAddressesRefused),

			FailureISO:       failureISO,
			FailureText:      failureText,
			FailureReasonKey: failureReasonKey,
		},
		CycleDay:         buildSettingsEgressCycleDayView(ledger),
		WebhookRemovable: ledger.Webhook.State != services.EgressWebhookNotConfigured,
		WebhookTestable:  webhookTestableState(ledger.Webhook.State),
		Enabled:          ledger.Webhook.Enabled,
		NotifyPeriod:     ledger.Webhook.NotifyPeriod,
		NotifyOvulation:  ledger.Webhook.NotifyOvulation,
		WebhookShown:     ledger.Webhook.Shown,

		Feed: settingsEgressPathView{
			State:        string(ledger.Feed.State),
			StateKey:     egressFeedStateMessageKey(ledger.Feed.State),
			EvidenceKey:  feedEvidenceKey,
			EvidenceISO:  feedISO,
			EvidenceText: feedText,
			PayloadKeys:  egressFeedPayloadMessageKeys(ledger.Feed),
			PolledKey:    feedPolledKey,
			PolledISO:    feedPolledISO,
			PolledText:   feedPolledText,
		},
		FeedActionable:     ledger.Feed.State != services.EgressFeedUnknown,
		FeedTokenPresent:   egressFeedTokenPresent(ledger.Feed.State),
		FeedMintable:       ledger.Feed.State != services.EgressFeedServerOff && ledger.Feed.State != services.EgressFeedServerOffStored,
		FeedDetailedTitles: ledger.Feed.DetailedTitles,
		FeedPeriodSpan:     ledger.Feed.PeriodSpan,
		FeedFertileWindow:  ledger.Feed.FertileWindow,
		FeedShown:          ledger.Feed.Shown,
	}
}

// egressTimestampStrings renders the one timestamp a path can prove, in the two
// forms the markup needs. The value never enters a translated sentence.
//
// It resolves in the REQUEST's location, like every other date this application
// shows. Rendered in UTC it names the wrong calendar day for any owner far
// enough east or west of it -- a delivery accepted at 23:30Z is yesterday to the
// page and today to the owner reading it, and the datetime attribute agrees with
// the page.
func egressTimestampStrings(language string, location *time.Location, value *time.Time) (string, string) {
	if value == nil {
		return "", ""
	}
	// Both call sites resolve the request location first, so this is a fail-safe
	// rather than a path: time.Time.In(nil) panics, and a date one day out is a
	// smaller failure than a 500 on the settings page. It is covered rather than
	// exempted, because an exemption citing a test that does not exercise it is
	// the same false claim as a Regression naming a test that does not hold the
	// rule.
	if location == nil {
		location = time.UTC
	}
	stamp := value.In(location)
	return stamp.Format(time.RFC3339), services.LocalizedDateDisplay(language, stamp)
}

// feedPolledDisplayString renders the last-polled DAY (WEB-46), and
// deliberately never through egressTimestampStrings: that helper resolves
// `.In(location)` because its two callers hold an instant, but
// CalendarFeedLastPolledOn is stored as the repo's UTC-midnight DATE form for
// the owner's OWN calendar day (users.timezone), already resolved once in
// ResolveFeed. Shifting it again into the viewer's request location here would
// re-derive a second, possibly different, calendar day — a stored date-only
// value is shown from its own Y-M-D and never re-resolved through a location —
// so the display is built straight from it via
// LocalizedDateDisplay/CalendarDayKey, never via `.In(loc)`.
func feedPolledDisplayString(language string, value *time.Time) (iso, text string) {
	if value == nil {
		return "", ""
	}
	return services.CalendarDayKey(*value), services.LocalizedDateDisplay(language, *value)
}

// egressFeedTokenPresent reports whether a link exists to rotate or withdraw.
func egressFeedTokenPresent(state services.EgressFeedState) bool {
	switch state {
	case services.EgressFeedIssuedCurrentKey, services.EgressFeedIssuedPreviousKey, services.EgressFeedIssuedBeforeRecorded, services.EgressFeedServerOffStored:
		return true
	}
	return false
}

// egressSectionStateMessageKey names the heading sentence for each heading state.
func egressSectionStateMessageKey(state services.EgressSectionState) string {
	switch state {
	case services.EgressSectionNeedsAttention:
		return "settings.egress.state.section.needs_attention"
	case services.EgressSectionPathsEnabled:
		return "settings.egress.state.section.paths_enabled"
	case services.EgressSectionNoPathEnabled:
		return "settings.egress.state.section.no_path_enabled"
	}
	// codecov:ignore:start -- unreachable, see "Every switch below is total".
	return ""
	// codecov:ignore:end
}

func egressWebhookPolicyMessageKey(privateAddressesRefused bool) string {
	if privateAddressesRefused {
		return "settings.egress.webhook.private_addresses_refused"
	}
	return ""
}

func webhookTestableState(state services.EgressWebhookState) bool {
	switch state {
	case services.EgressWebhookArmed, services.EgressWebhookStoredOff, services.EgressWebhookStoredNoKinds, services.EgressWebhookCycleDayUnknown:
		return true
	}
	return false
}

// egressWebhookFailureReasonMessageKey names the sentence for each failure
// reason. The ledger has already merged the reason for the address policy, so
// this switch only translates; an unknown value gets the generic sentence.
func egressWebhookFailureReasonMessageKey(reason services.WebhookFailureReason) string {
	switch reason {
	case services.WebhookFailureInvalidURL:
		return "settings.egress.webhook.failure_reason.invalid_url"
	case services.WebhookFailureAddressRefused:
		return "settings.egress.webhook.failure_reason.address_refused"
	case services.WebhookFailureSchemeNotAllowed:
		return "settings.egress.webhook.failure_reason.scheme_not_allowed"
	case services.WebhookFailurePortNotAllowed:
		return "settings.egress.webhook.failure_reason.port_not_allowed"
	case services.WebhookFailureUnreachable:
		return "settings.egress.webhook.failure_reason.unreachable"
	case services.WebhookFailureRedirectRefused:
		return "settings.egress.webhook.failure_reason.redirect_refused"
	case services.WebhookFailureRejected:
		return "settings.egress.webhook.failure_reason.rejected"
	}
	return "settings.egress.webhook.failure_reason.not_delivered"
}

// egressWebhookStateMessageKey names the sentence for each webhook state.
func egressWebhookStateMessageKey(state services.EgressWebhookState) string {
	switch state {
	case services.EgressWebhookNotConfigured:
		return "settings.egress.state.webhook.not_configured"
	case services.EgressWebhookUnreadable:
		return "settings.egress.state.webhook.unreadable"
	case services.EgressWebhookUnusable:
		return "settings.egress.state.webhook.unusable"
	case services.EgressWebhookRefusedScheme:
		return "settings.egress.state.webhook.refused_scheme"
	case services.EgressWebhookRefusedPort:
		return "settings.egress.state.webhook.refused_port"
	case services.EgressWebhookRefusedAddress:
		return "settings.egress.state.webhook.refused_address"
	case services.EgressWebhookOutboundDisabled:
		return "settings.egress.state.webhook.outbound_disabled"
	case services.EgressWebhookStoredOff:
		return "settings.egress.state.webhook.stored_off"
	case services.EgressWebhookStoredNoKinds:
		return "settings.egress.state.webhook.stored_no_kinds"
	case services.EgressWebhookCycleDayUnknown:
		return "settings.egress.state.webhook.cycle_day_unknown"
	case services.EgressWebhookArmed:
		return "settings.egress.state.webhook.armed"
	}
	// codecov:ignore:start -- unreachable, see "Every switch below is total".
	return ""
	// codecov:ignore:end
}

// egressFeedStateMessageKey names the sentence for each feed state.
func egressFeedStateMessageKey(state services.EgressFeedState) string {
	switch state {
	case services.EgressFeedUnknown:
		return "settings.egress.state.feed.unknown"
	case services.EgressFeedServerOff:
		return "settings.egress.state.feed.server_off"
	case services.EgressFeedServerOffStored:
		return "settings.egress.state.feed.server_off_stored"
	case services.EgressFeedNone:
		return "settings.egress.state.feed.none"
	case services.EgressFeedIssuedBeforeRecorded:
		return "settings.egress.state.feed.issued_before_recorded"
	case services.EgressFeedIssuedPreviousKey:
		return "settings.egress.state.feed.issued_previous_key"
	case services.EgressFeedIssuedCurrentKey:
		return "settings.egress.state.feed.issued_current_key"
	}
	// codecov:ignore:start -- unreachable, see "Every switch below is total".
	return ""
	// codecov:ignore:end
}

// egressWebhookPayloadMessageKeys names each field a reminder carries.
func egressWebhookPayloadMessageKeys(fields []services.EgressPayloadField) []string {
	keys := make([]string, 0, len(fields))
	for _, field := range fields {
		switch field {
		case "title":
			keys = append(keys, "settings.egress.payload.webhook.title")
		case "message":
			keys = append(keys, "settings.egress.payload.webhook.message")
		case "disclaimer":
			keys = append(keys, "settings.egress.payload.webhook.disclaimer")
		case "type":
			keys = append(keys, "settings.egress.payload.webhook.type")
		case "event_date":
			keys = append(keys, "settings.egress.payload.webhook.event_date")
		case "event_date_end":
			keys = append(keys, "settings.egress.payload.webhook.event_date_end")
		case "lead_days":
			keys = append(keys, "settings.egress.payload.webhook.lead_days")
		case "cycle_day":
			keys = append(keys, "settings.egress.payload.webhook.cycle_day")
		}
	}
	return keys
}

// egressFeedPayloadMessageKeys names each iCalendar property a feed event carries.
// The SUMMARY line follows the stored link's title choice (WEB-379), and the
// span opt-ins (WEB-381) name the extra events and the extra DESCRIPTION line
// they add, so the ledger says what the feed actually sends.
func egressFeedPayloadMessageKeys(feed services.EgressFeedLedger) []string {
	fields := feed.PayloadFields
	keys := make([]string, 0, len(fields)+2)
	for _, field := range fields {
		switch field {
		case "uid":
			keys = append(keys, "settings.egress.payload.feed.uid")
		case "dtstamp":
			keys = append(keys, "settings.egress.payload.feed.dtstamp")
		case "dtstart":
			keys = append(keys, "settings.egress.payload.feed.dtstart")
		case "dtend":
			keys = append(keys, "settings.egress.payload.feed.dtend")
		case "summary":
			switch {
			case feed.DetailedTitles && feed.FertileWindow:
				keys = append(keys, "settings.egress.payload.feed.summary_detailed_fertile_window")
			case feed.DetailedTitles:
				keys = append(keys, "settings.egress.payload.feed.summary_detailed")
			default:
				keys = append(keys, "settings.egress.payload.feed.summary")
			}
		case "description":
			if feed.FertileWindow {
				keys = append(keys, "settings.egress.payload.feed.description_fertile_window")
			} else {
				keys = append(keys, "settings.egress.payload.feed.description")
			}
		case "transp":
			keys = append(keys, "settings.egress.payload.feed.transp")
		}
	}
	if feed.PeriodSpan {
		keys = append(keys, "settings.egress.payload.feed.period_span")
	}
	if feed.FertileWindow {
		keys = append(keys, "settings.egress.payload.feed.fertile_window")
	}
	return keys
}
