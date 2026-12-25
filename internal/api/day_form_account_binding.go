package api

import (
	"bytes"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// dayFormAccountField is the hidden field every rendered day write carries
// (the dashboard journal, the calendar day editor, both delete controls and
// every cycle-start form), and every settings write guarded by
// RefuseSettingsFormFromAnotherAccount: an opaque binding to the account that
// rendered the page (security.DayFormAccountBinding). dayFormAccountHeader
// carries the same value for a client request that sends no form body (the
// dashboard autosave's undo is a DELETE with headers only; the settings restore
// sends the export file itself as its body).
//
// The binding exists because a day write refused for an expired session offers
// sign-in in a new tab and then a retry of the same form, and because any page
// left open keeps its controls after a different account signs in elsewhere in
// the same browser. The session cookie is browser-wide and the CSRF token is
// not bound to an account, so without the binding an old tab would save,
// delete or mark a cycle start on the SECOND account's day. A write whose
// binding names another account is refused with 409 and nothing is written.
//
// A request from a rendered page (HTMX, or a form post that accepts text/html)
// without any binding is refused the same way: a page that lost the field must
// not disable the check. Only a client that never renders a page — a JSON API
// caller — may omit it, and its writes keep the behaviour they had.
//
// The names say "day form" for historical reasons only: the same field and
// header also bind the settings writes (see each constant). They stay as they
// are, because renaming either would answer 409 to every page rendered before
// the deploy that carries the old name.
const (
	// dayFormAccountField is the form field name. Despite the name it is also
	// the field of the settings, symptom and onboarding forms guarded by
	// RefuseSettingsFormFromAnotherAccount, not only of day forms.
	dayFormAccountField = "day_form_account"
	// dayFormAccountHeader is the header name. Despite the name it is also the
	// carrier for a settings write with no form body to hold the field, such as
	// the settings restore, which sends the export file itself as its body.
	dayFormAccountHeader = "X-Ovumcy-Day-Form-Account"
)

func dayFormAccountChangedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day form account changed")
}

// dayFormPageAccountChangedErrorSpec is the same refusal for a READ: the day
// editor or grid a page fetched is not served to a page rendered for another
// account. It carries its own message, and so its own copy, because nothing is
// being saved ("This entry was not saved" would be wrong) and the way out is to
// reload.
func dayFormPageAccountChangedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day form page account changed")
}

// dayFormBinder is the handler's binding minter and checker. The key derived
// from the secret is computed on first use and kept (a Handler may be built as a
// bare literal, as the cookie codec's is); sync.Once keeps that first use
// race-free under concurrent requests.
func (handler *Handler) dayFormBinder() *security.DayFormAccountBinder {
	handler.dayFormBinderOnce.Do(func() {
		handler.dayFormBinderCached = security.NewDayFormAccountBinder(handler.secretKey)
	})
	return handler.dayFormBinderCached
}

// dayFormGridAccountChangedErrorSpec is the same refusal for the calendar GRID's
// refresh. The grid the owner is looking at stays on screen as rendered, so
// "this day can't be opened" would describe nothing she did; its own message,
// and so its own copy, says the calendar is out of date.
func dayFormGridAccountChangedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "day form grid account changed")
}

// dayFormAccountBinding is the value the day forms render for user.
func (handler *Handler) dayFormAccountBinding(user *models.User) (string, error) {
	return handler.dayFormBinder().Binding(user.ID)
}

// settingsFormAccountChangedErrorSpec is the same refusal for a settings write
// a page hosts — the cycle settings form, the dashboard's usage-goal switch and
// the settings restore. It carries its own message, and so its own copy,
// because what was refused is a change to the account's settings or a restore,
// not a day entry.
func settingsFormAccountChangedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "settings form account changed")
}

// RefuseDayFormFromAnotherAccount returns the middleware every day write route
// mounts after OwnerOnly, refusing as kind. Every binding the request carries —
// each urlencoded body value, each multipart value and each header value, the
// field name matched in any letter case — must be the binding of the account
// now signed in, compared in constant time: one valid copy cannot mask a
// mismatching one. No binding at all passes only for a request that did not
// come from a rendered page.
func (handler *Handler) RefuseDayFormFromAnotherAccount(kind healthMutationKind) fiber.Handler {
	return handler.refuseFormFromAnotherAccount(dayFormAccountChangedErrorSpec(), func(c fiber.Ctx, spec APIErrorSpec) error {
		return handler.failDayMutation(c, kind, spec)
	})
}

// RefuseSettingsFormFromAnotherAccount is the same guard for the settings and
// onboarding writes a rendered page hosts outside the day forms: every
// /api/v1/users/current settings write, the symptom writes, the onboarding
// steps, and POST /api/v1/imports/json (the settings restore, which sends the
// binding in the header). The rule and the binding are the day forms' own; the
// refusal is recorded under the route's own audit kind and answered with the
// settings copy.
func (handler *Handler) RefuseSettingsFormFromAnotherAccount(kind healthMutationKind) fiber.Handler {
	return handler.refuseFormFromAnotherAccount(settingsFormAccountChangedErrorSpec(), func(c fiber.Ctx, spec APIErrorSpec) error {
		return handler.failMutation(c, kind, spec)
	})
}

// RefuseAccountSettingsFormFromAnotherAccount is
// RefuseSettingsFormFromAnotherAccount for a route whose audit kind is an
// account-record mutation, which the compiler keeps out of the health-data
// stream.
func (handler *Handler) RefuseAccountSettingsFormFromAnotherAccount(kind accountMutationKind) fiber.Handler {
	return handler.refuseFormFromAnotherAccount(settingsFormAccountChangedErrorSpec(), func(c fiber.Ctx, spec APIErrorSpec) error {
		return handler.failAccountMutation(c, kind, spec)
	})
}

// RefuseUnauditedSettingsFormFromAnotherAccount is the same guard for the one
// settings write that records no audit event at all, success or refusal
// (PATCH /api/v1/users/current/interface): the refusal is answered the way its
// handler answers every other failure, with no line of its own.
func (handler *Handler) RefuseUnauditedSettingsFormFromAnotherAccount() fiber.Handler {
	return handler.refuseFormFromAnotherAccount(settingsFormAccountChangedErrorSpec(), func(c fiber.Ctx, spec APIErrorSpec) error {
		return handler.respondMappedError(c, spec)
	})
}

// RefuseSecurityFormFromAnotherAccount is the same guard for a settings write
// whose handler records a plain security event under action, outside both audit
// domains: the credential changes, the erasure password pre-check and the
// identity link and unlink. A current password is no substitute for the binding:
// two accounts in one browser may share it.
func (handler *Handler) RefuseSecurityFormFromAnotherAccount(action string) fiber.Handler {
	return handler.refuseFormFromAnotherAccount(settingsFormAccountChangedErrorSpec(), func(c fiber.Ctx, spec APIErrorSpec) error {
		handler.logSecurityError(c, action, spec)
		return handler.respondMappedError(c, spec)
	})
}

// renderedAccountBinding is the binding a page or fragment rendered now carries
// for the account it is rendered for: the CurrentUser the page names, or else
// the session's own account (a settings fragment names none). Empty when no
// account is signed in, which no write form is rendered for.
func (handler *Handler) renderedAccountBinding(c fiber.Ctx, data fiber.Map) string {
	user, _ := data["CurrentUser"].(*models.User)
	if user == nil {
		user, _ = currentUser(c)
	}
	if user == nil || user.ID == 0 {
		return ""
	}
	binding, err := handler.dayFormAccountBinding(user)
	if err != nil {
		return "" // codecov:ignore -- NewHandler refuses an empty secret and the id is non-zero here
	}
	return binding
}

// refuseFormFromAnotherAccount is the one middleware body both guards share:
// refused answers a request whose bindings fail dayFormBindingRefused, through
// fail, the route's own audited error path.
func (handler *Handler) refuseFormFromAnotherAccount(refused APIErrorSpec, fail func(c fiber.Ctx, spec APIErrorSpec) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := currentUser(c)
		if !ok {
			return fail(c, unauthorizedErrorSpec()) // codecov:ignore -- OwnerOnly precedes this on every route that mounts it
		}
		if dayFormBindingRefused(handler.dayFormBinder(), user, presentedDayFormAccountBindings(c), dayWriteFromRenderedPage(c)) {
			return fail(c, refused)
		}
		return c.Next()
	}
}

// dayFormPageReadAction is the audit action of a refused day-editor read. The
// read changes nothing and carries nothing out, so it is in neither health
// domain; like the owner-only guard, it records an access refusal.
const dayFormPageReadAction = "access.day_form_page"

// RefuseDayFormPageFromAnotherAccount guards the reads a page makes of the day
// editor it hosts. The calendar page renders no day write itself: its editor is
// fetched from /calendar/day/:date by HTMX, and its grid refreshes from
// /calendar, each time from whichever account is signed in at that moment. The
// page therefore carries ITS binding on every request made from inside it
// (hx-headers on the calendar view), and this middleware refuses a read whose
// binding names another account: the stale tab must not show the second
// account's day, nor mint a form bound to that account for a save to follow.
//
// An HTMX read with no binding is refused like a write is (the page lost its
// header). A request that is not HTMX and carries none — opening the URL
// directly, or the no-JavaScript day form — is answered: the response renders
// its own data and its own binding for the account now signed in, so nothing
// from another account's page is in play.
func (handler *Handler) RefuseDayFormPageFromAnotherAccount(c fiber.Ctx) error {
	return handler.refuseDayFormReadFromAnotherAccount(c, dayFormPageAccountChangedErrorSpec())
}

// RefuseCalendarGridFromAnotherAccount is RefuseDayFormPageFromAnotherAccount
// for the grid refresh (GET /calendar): the rule, the binding and the audit
// record are the same, the answer carries the grid's own message.
func (handler *Handler) RefuseCalendarGridFromAnotherAccount(c fiber.Ctx) error {
	return handler.refuseDayFormReadFromAnotherAccount(c, dayFormGridAccountChangedErrorSpec())
}

// refuseDayFormReadFromAnotherAccount is the rule and the audit record of every
// read that carries a day-form binding; only the answered spec differs.
func (handler *Handler) refuseDayFormReadFromAnotherAccount(c fiber.Ctx, spec APIErrorSpec) error {
	user, ok := currentUser(c)
	if !ok {
		return c.Next() // codecov:ignore -- AuthRequired precedes this on every route that mounts it
	}
	// Cloned because fasthttp reuses PeekAll's slice on the next header read,
	// which isHTMX makes: uncloned, the binding reads as the HX-Request value.
	presented := slices.Clone(c.Request().Header.PeekAll(dayFormAccountHeader))
	if dayFormBindingRefused(handler.dayFormBinder(), user, presented, isHTMX(c)) {
		handler.logSecurityError(c, dayFormPageReadAction, spec)
		return handler.respondMappedError(c, spec)
	}
	return c.Next()
}

// RefuseBoundDashboardReadFromAnotherAccount guards the dashboard page for the
// clients that name their account on it: after a save, the journal fetches the
// page again and paints its status header into the page it already shows
// (refreshDashboardStatusHeader), and a day-save conflict's keep-mine or
// take-theirs fetches it to merge the stored day into the open form
// (resolveDaySaveConflict). Each fetch carries the binding of the page it will
// be painted or merged into. Under another account the page it asks for is
// that account's, and the refusal keeps it from crossing the network to a stale
// tab at all; the tab's own checks stay as a second layer.
//
// Only a request that carries the binding is judged, by the rule and with the
// refusal and audit record of RefuseDayFormPageFromAnotherAccount. Opening the
// page by its URL, a reload, a link, a form's GET and an HTMX boost carry none
// and are answered exactly as before: unlike the calendar's fetches, the
// dashboard is also the page the browser navigates to, so a missing binding
// is not evidence of a page that lost its header.
func (handler *Handler) RefuseBoundDashboardReadFromAnotherAccount(c fiber.Ctx) error {
	if len(c.Request().Header.PeekAll(dayFormAccountHeader)) == 0 {
		return c.Next()
	}
	return handler.RefuseDayFormPageFromAnotherAccount(c)
}

// exportAccountChangedErrorSpec is the refusal of an export read a page of
// another account makes: nothing is saved and nothing is downloaded.
func exportAccountChangedErrorSpec() APIErrorSpec {
	return globalErrorSpec(fiber.StatusConflict, APIErrorCategoryConflict, "export account changed")
}

// RefuseBoundExportFromAnotherAccount guards the export summary and downloads
// the settings page fetches: a page rendered for one account is not handed the
// days of another signed in since. As on the dashboard, only a request that
// carries the binding is judged; a script sends none and is served.
func (handler *Handler) RefuseBoundExportFromAnotherAccount(kind healthEgressKind) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := currentUser(c)
		presented := c.Request().Header.PeekAll(dayFormAccountHeader)
		if !ok || len(presented) == 0 || !dayFormBindingRefused(handler.dayFormBinder(), user, presented, true) {
			return c.Next()
		}
		spec := exportAccountChangedErrorSpec()
		handler.logEgressError(c, kind, spec)
		return handler.respondMappedError(c, spec)
	}
}

// dayFormBindingRefused is the one rule both guards apply: a request from a
// rendered page must carry a binding, and every binding presented must name
// user. A request that did not come from a rendered page may carry none.
func dayFormBindingRefused(binder *security.DayFormAccountBinder, user *models.User, presented [][]byte, fromRenderedPage bool) bool {
	if len(presented) == 0 {
		return fromRenderedPage
	}
	for _, value := range presented {
		if !binder.Matches(user.ID, string(value)) {
			return true
		}
	}
	return false
}

// presentedDayFormAccountBindings collects every copy of the binding the
// request carries, from every source a client can send it in.
func presentedDayFormAccountBindings(c fiber.Ctx) [][]byte {
	var presented [][]byte
	field := []byte(dayFormAccountField)
	c.RequestCtx().PostArgs().All()(func(key, value []byte) bool {
		if bytes.EqualFold(key, field) {
			presented = append(presented, value)
		}
		return true
	})
	if form, err := c.MultipartForm(); err == nil && form != nil {
		for name, values := range form.Value {
			if !strings.EqualFold(name, dayFormAccountField) {
				continue
			}
			for _, value := range values {
				presented = append(presented, []byte(value))
			}
		}
	}
	presented = append(presented, c.Request().Header.PeekAll(dayFormAccountHeader)...)
	return presented
}

// dayWriteFromRenderedPage reports whether the request came from a page the
// server rendered: an HTMX request, or a form post (urlencoded or multipart)
// whose Accept names text/html. Despite the name it is not limited to day
// writes: refuseFormFromAnotherAccount applies it to the settings, symptom and
// onboarding writes too.
func dayWriteFromRenderedPage(c fiber.Ctx) bool {
	if isHTMX(c) {
		return true
	}
	contentType := strings.ToLower(c.Get(fiber.HeaderContentType))
	formBody := strings.HasPrefix(contentType, fiber.MIMEApplicationForm) || strings.HasPrefix(contentType, fiber.MIMEMultipartForm)
	return formBody && strings.Contains(strings.ToLower(c.Get(fiber.HeaderAccept)), "text/html")
}
