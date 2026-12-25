package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Calendar (.ics) feed subscription — settings lifecycle handlers (slice 4).
//
// Three OwnerOnly + CSRF-protected endpoints let the owner manage the feed:
//   - POST   /api/v1/users/current/calendar-feed         → GenerateCalendarFeed
//   - POST   /api/v1/users/current/calendar-feed/rotate  → RotateCalendarFeed
//   - DELETE /api/v1/users/current/calendar-feed         → RevokeCalendarFeed
//
// All three are transport-only: CalendarFeedSettingsService owns token minting,
// persistence, and the status projection. Each is scoped strictly to the
// authenticated session's user id (currentUser), declares handler.OwnerOnly on
// its route, and is CSRF-protected by the global middleware (none is in the CSRF
// exemption list). None bumps auth_session_version — a per-surface feed
// capability is not an account credential; the recovery/compromise force-clear
// hooks live in the DB layer's atomic session-invalidation updates instead.
//
// SECRET HANDLING. The subscribe URL embeds the bearer token, so generate/rotate
// NEVER return it in the JSON/HTML body or a redirect query. Instead they seal
// the full URL into a one-time cookie (calendar_feed_reveal_cookie.go) and
// redirect to a dedicated reveal page that shows it exactly once, mirroring the
// recovery-code reveal. Revoke carries no secret. Nothing here logs the token.
//
// "Exactly once" is enforced by users.calendar_feed_revealed_at (migration 036),
// not by the cookie retraction: the mint NULLs the mark in the same write that
// persists the token, and the reveal page claims it with a compare-and-set. The
// cookie decides WHICH URL may be shown and the mark decides WHETHER it still
// may be, so a client that kept the sealed value gains nothing by presenting it
// again.

var (
	calendarFeedGenerateMutation = healthMutationKind{action: "settings.calendar_feed_generate", target: "calendar_feed"}
	calendarFeedRotateMutation   = healthMutationKind{action: "settings.calendar_feed_rotate", target: "calendar_feed"}
	calendarFeedRevokeMutation   = healthMutationKind{action: "settings.calendar_feed_revoke", target: "calendar_feed"}
)

// calendarFeedRevealEgress tags the one-time reveal of the subscribe URL. The
// URL is a standing read-only capability over the owner's predicted cycle, so
// the audited moment is the one where it reaches a person — the later polls by
// a calendar client are not per-request audited (a bearer-token route that
// answers 404 with no oracle would have to log its own refusals to be useful,
// which is an oracle moved into the log; see docs/security/known-disclosures.md).
// The one exception, at day granularity, is users.calendar_feed_last_polled_on
// (migration 040, WEB-46): the owner's calendar day of the most recent
// successful poll, with no IP, no user agent and no per-request row — an
// owner-facing signal on the settings card, not an audit log entry. The event
// below records the fact of the reveal; the URL never enters the line.
var calendarFeedRevealEgress = healthEgressKind{action: "settings.calendar_feed_reveal", target: "calendar_feed"}

// calendarFeedRevealPath is the dedicated one-time reveal page the generate and
// rotate handlers redirect to after sealing the subscribe URL.
const calendarFeedRevealPath = "/settings/calendar-feed"

// GenerateCalendarFeed mints a fresh feed token for the owner (initial enable),
// seals the resulting subscribe URL for a one-time reveal, and redirects to the
// reveal page. If a feed is already configured this simply rotates it (the old
// URL dies immediately) — the UI only offers Generate when none is configured.
func (handler *Handler) GenerateCalendarFeed(c fiber.Ctx) error {
	return handler.issueCalendarFeedToken(c, calendarFeedGenerateMutation, false)
}

// RotateCalendarFeed mints a NEW feed token, invalidating the previous one
// (its selector no longer resolves and its verifier no longer matches), then
// reveals the new subscribe URL once. Used when the owner suspects the current
// URL leaked but wants to keep the feed enabled.
func (handler *Handler) RotateCalendarFeed(c fiber.Ctx) error {
	return handler.issueCalendarFeedToken(c, calendarFeedRotateMutation, true)
}

// issueCalendarFeedToken is the shared generate/rotate body: mint + persist the
// token via the service, build the subscribe URL, seal it into the one-time
// reveal cookie, and redirect to the reveal page. rotated selects the
// reveal-page heading and the JSON status.
func (handler *Handler) issueCalendarFeedToken(c fiber.Ctx, mutation healthMutationKind, rotated bool) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, mutation, unauthorizedErrorSpec())
	}

	// Absent means unchecked: the neutral title (WEB-379), single estimated
	// days and no fertile window (WEB-381) are the defaults.
	options := services.CalendarFeedLinkOptions{
		DetailedTitles: services.ParseBoolLike(formBodyValue(c, "calendar_feed_detailed_titles")),
		PeriodSpan:     services.ParseBoolLike(formBodyValue(c, "calendar_feed_period_span")),
		FertileWindow:  services.ParseBoolLike(formBodyValue(c, "calendar_feed_fertile_window")),
		Shown:          formBodyValue(c, "shown_feed"),
	}
	// The reveal cookie is sealed BEFORE the token is saved, inside the service's
	// delivery hook: a seal that fails then stores nothing and the previous URL
	// keeps serving, instead of the old URL dying with the new one never shown.
	// The cookie names the minted selector, so it opens only the link it was
	// sealed for.
	_, err := handler.calendarFeedSettings.GenerateFeedToken(c.Context(), user.ID, options, func(token, selector string) error {
		return handler.setCalendarFeedRevealCookie(c, user.ID, selector, handler.calendarFeedSubscribeURL(token), rotated)
	})
	if errors.Is(err, services.ErrCalendarFeedSwitchedOff) {
		return handler.failMutation(c, mutation, settingsCalendarFeedSwitchedOffErrorSpec())
	}
	if err != nil {
		// A save that failed after the seal queued a cookie naming a selector
		// that was never stored; withdraw it rather than clearing the browser's
		// copy, which may hold the unseen reveal of the link that keeps serving.
		if errors.Is(err, services.ErrCalendarFeedTokenPersist) {
			handler.withdrawSealedCookie(c, calendarFeedRevealCookieSpec)
		}
		// The page was outdated: an HTMX caller gets the card rebuilt from the
		// stored state, a plain form post goes back to Settings.
		if errors.Is(err, services.ErrCalendarFeedChanged) {
			return handler.failEgressMutation(c, mutation, user, settingsCalendarFeedChangedErrorSpec(), egressResultFeed, "")
		}
		return handler.failMutation(c, mutation, ownerSessionRefusalOrSpec(err, settingsCalendarFeedUpdateErrorSpec()))
	}

	handler.logMutationSuccess(c, mutation)

	status := services.SettingsCalendarFeedGeneratedStatus
	if rotated {
		status = services.SettingsCalendarFeedRotatedStatus
	}
	if acceptsJSON(c) {
		// JSON clients get the next path to the one-time reveal, NEVER the URL
		// itself — the secret only ever leaves via the sealed reveal cookie.
		return c.JSON(fiber.Map{
			"ok":        true,
			"status":    status,
			"next_step": "calendar_feed_reveal",
			"next_path": calendarFeedRevealPath,
		})
	}
	return redirectToPath(c, calendarFeedRevealPath)
}

// RevokeCalendarFeed disables the owner's feed by clearing both token columns.
// Any previously-issued subscribe URL 404s immediately. It carries no secret.
// The answer is respondEgressMutation's: a JSON status, the whole egress card
// rebuilt from a read taken after the write for an HTMX caller, or a flash and a
// redirect to /settings.
func (handler *Handler) RevokeCalendarFeed(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, calendarFeedRevokeMutation, unauthorizedErrorSpec())
	}

	if err := handler.calendarFeedSettings.RevokeFeedToken(c.Context(), user.ID); err != nil {
		return handler.failEgressMutation(c, calendarFeedRevokeMutation, user, settingsCalendarFeedUpdateErrorSpec(), egressResultFeed, "")
	}

	handler.logMutationSuccess(c, calendarFeedRevokeMutation)
	// The answer is the whole egress block rebuilt from a read taken after this
	// write, not a toast swapped in beside the sentence the write just made
	// false. Before the ledger, an HTMX revoke replaced the status island alone
	// and left "a link is issued" standing next to "the feed was turned off".
	return handler.respondEgressMutation(c, user, egressResultFeed, services.SettingsCalendarFeedRevokedStatus)
}

// ShowCalendarFeedRevealPage renders the subscribe URL exactly once. It reads
// the sealed one-time reveal cookie, CLAIMS the owner's server-side reveal mark,
// clears the cookie, and shows the URL. A refresh, a later visit, or a replay of
// the original sealed value finds the mark already claimed and redirects back to
// /settings, so the URL is never shown again until a generate or rotate mints a
// new token and re-arms the mark in the same write.
func (handler *Handler) ShowCalendarFeedRevealPage(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	}

	state := handler.readCalendarFeedRevealState(c, user.ID)
	if state.FeedURL == "" {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	// Shown-once is decided HERE, by the server-side consumption mark, not by the
	// cookie retraction below: a client that kept the sealed value can present it
	// again on this same session, and a retraction it never obeyed costs it
	// nothing. The claim is a compare-and-set, so a replay and a concurrent
	// second reveal both lose and land on /settings — the same place an absent
	// cookie lands. A claim that errors is refused for the same reason: the mark
	// is what makes the reveal single-use, and a reveal that cannot record itself
	// is not single-use. The cost of refusing is one rotation from settings.
	// The claim is bound to the selector the cookie was sealed for: after a
	// rotation the stored selector differs, the claim matches no row, and the
	// stale cookie neither renders its dead URL nor spends the new link's mark.
	claimed, err := handler.calendarFeedSettings.ClaimFeedReveal(c.Context(), user.ID, state.Selector, time.Now())
	if err != nil || !claimed {
		// Audited on the same action data.export audits its own refusals on. An
		// operator counting disclosures counts outcome="success"; one asking
		// whether anybody tried to replay a spent reveal has nothing else to read,
		// and silence here made the attempt indistinguishable from nobody visiting
		// at all. The two arms take different outcomes on purpose — a claim that
		// ERRORED is this side failing, not somebody being refused.
		if err != nil {
			handler.logEgressFailure(c, calendarFeedRevealEgress, "reveal_claim_failed") // codecov:ignore -- the claim errors only on a storage fault, which AuthRequired's own user load reaches first
		} else {
			handler.logEgressDenied(c, calendarFeedRevealEgress, "reveal_already_claimed")
		}
		handler.clearCalendarFeedRevealCookie(c)
		return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
	}
	// Retract the cookie too: the mark refuses the replay, and this keeps an
	// unusable value from lingering in the browser.
	handler.clearCalendarFeedRevealCookie(c)
	handler.logEgressSuccess(c, calendarFeedRevealEgress)

	return handler.render(c, "calendar_feed_reveal", fiber.Map{
		"Title":               localizedPageTitle(currentMessages(c), "meta.title.calendar_feed", "Ovumcy | Calendar feed"),
		"CurrentUser":         user,
		"CalendarFeedURL":     state.FeedURL,
		"CalendarFeedNoHost":  strings.HasPrefix(state.FeedURL, "/"),
		"CalendarFeedRotated": state.Rotated,
		"HideNavigation":      true,
	})
}

// refuseCalendarFeedRevealRequest is the first-party guard's exit
// for GET /settings/calendar-feed: the page's own lost-race exit, back to
// /settings where the owner can rotate and try again.
//
// It deliberately does NOT clear the reveal cookie. Clearing it would hand the
// forged request the very outcome the guard exists to deny — the owner's one
// reveal destroyed by someone else's link — where the refusal alone leaves the
// sealed URL and the unclaimed mark both intact for the owner's own visit.
// The refusal is audited only when the request carried a reveal cookie at all.
// A visit with none had nothing to take, and the guard runs BEFORE the handler
// that would have discovered that — so auditing unconditionally would fill the
// stream with stray links and prefetches on sessions with no armed feed, and an
// operator could not tell those from the one line this event exists to carry.
// Presence is read off the raw cookie, which unseals nothing and decides nothing
// else: whether the value is any good is still the handler's question, on the
// owner's own visit.
func (handler *Handler) refuseCalendarFeedRevealRequest(c fiber.Ctx, reason string) error {
	if handler.requestSealedCookie(c, calendarFeedRevealCookieSpec) != "" {
		handler.logEgressDenied(c, calendarFeedRevealEgress, reason)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/settings")
}

// calendarFeedSubscribeURL builds the subscribe URL for a freshly minted token
// on the PUBLIC_BASE_URL origin. Unset, it is the path alone: a Host or
// forwarded-host header is the caller's claim, and the bearer URL must never be
// shown under a host the operator did not name. The reveal page then completes
// the path in the browser from the address the owner opened. The token comes
// straight from GenerateCalendarFeedToken, so it is URL-path-safe.
func (handler *Handler) calendarFeedSubscribeURL(token string) string {
	return handler.publicBaseURL + CalendarFeedRateLimitPrefix + "/" + token + calendarFeedRouteSuffix
}
