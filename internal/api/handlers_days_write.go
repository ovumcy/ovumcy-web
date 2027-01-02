package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

type upsertDayRequest struct {
	user            *models.User
	location        *time.Location
	day             time.Time
	payload         dayPayload
	cleanSymptomIDs []uint
	hidden          preservedDayFields
	// fields names what a partial write (PatchDay) states; a full write
	// (UpsertDay) states every field and leaves it zero.
	fields services.DayEntryFields
	// base is what a partial write based its edit on, for the fields it sends
	// a base for (parseDayPayloadBase); a full write has none.
	base services.DayEntryBase
	// shown is what the rendered form was shown, when it sent that.
	shown *services.PageDayShown
	// order places this write among its page's saves.
	order services.SaveOrder
}

// preservedDayFields names the day fields a request must leave to the value
// already stored: the ones the account keeps hidden, which the day form does
// not show and therefore does not speak for. It is resolved once per request
// (hiddenDayFields): parseDayPayload skips reading each hidden field off the
// wire, and the same set, kept on the request, has buildUpsertDayEntryInput mark
// it Preserve* for the save, so the two halves cannot disagree about which
// fields those are. A partial write hands the set to parseDayPayloadFields and
// parseDayPayloadBase too, so neither names a hidden field as stated.
type preservedDayFields struct {
	SexActivity   bool
	BBT           bool
	CervicalMucus bool
	LHTest        bool
	BBTDetails    bool
	CycleFactors  bool
	Notes         bool
}

// hiddenDayFields resolves that set for one request. formBody carries the
// transport condition: a form body is the day editor, which shows no hidden
// field, so a value arriving in one is not written (a page rendered before the
// field was hidden is checked apart, by parseHiddenDayWrite); a JSON body states
// exactly what the client means to write, so it is granted no preservation and
// every field it sends is read. It is validated as well: a temperature outside
// the accepted range, or an unknown spelling of sex_activity, cervical_mucus,
// pregnancy_test or lh_test, is refused with 400, and notes are trimmed.
//
// Which fields an account hides is the services layer's answer, and all of
// them come from one TrackingVisibility so that no tracking column is negated
// in transport. Whether the caller may write this owner's day at all is the
// route's question — days.Put and days.Patch declare OwnerOnly (routes.go) —
// and not this set's. Regression:
// TestUpsertDayRefusesAnImpossibleTemperatureSentAsJSON,
// TestParseDayPayloadSkipsEveryFieldTheAccountHides.
func hiddenDayFields(user *models.User, formBody bool) preservedDayFields {
	if !formBody || user == nil {
		return preservedDayFields{}
	}
	visibility := services.TrackingVisibilityForUser(user)
	return preservedDayFields{
		SexActivity:   visibility.SexChipHidden(),
		BBT:           visibility.BBTFieldHidden(),
		CervicalMucus: visibility.CervicalMucusHidden(),
		LHTest:        visibility.LHTestHidden(),
		BBTDetails:    visibility.BBTDetailsHidden(),
		CycleFactors:  visibility.CycleFactorsHidden(),
		Notes:         visibility.NotesFieldHidden(),
	}
}

var (
	dayUpsertMutation      = healthMutationKind{action: "health.day_upsert", target: "day_entry"}
	cycleStartMarkMutation = healthMutationKind{action: "health.cycle_start_mark", target: "cycle_start"}
)

// UpsertDay is the full-replace day write (PUT): the body states the whole
// day, and a field it omits is cleared, except one the account hides from the
// form that sent it, which keeps its stored value.
func (handler *Handler) UpsertDay(c fiber.Ctx) error {
	request, spec, ok := handler.resolveUpsertDayRequest(c, false)
	if !ok {
		return handler.failDaySave(c, spec)
	}
	if !hasJSONBody(c) && !formStatesDay(c) {
		return handler.failDaySave(c, transportErrorSpecForStatus(fiber.StatusUnsupportedMediaType))
	}

	// The handler's clock, as MarkCycleStart reads it: a period or test the
	// write records is held to the cycle-start bound at this instant.
	entry, err := handler.dayService.UpsertShownDayEntryAt(
		services.WithSaveOrder(c.Context(), request.order),
		request.user.ID,
		request.day,
		buildUpsertDayEntryInput(request.payload, request.cleanSymptomIDs, request.hidden),
		request.shown,
		handler.clockNow().In(request.location),
		request.location,
	)
	if err != nil {
		handler.setRefusedDayWriteHeaders(c, request, err)
		return handler.failDaySave(c, mapDayUpsertError(err))
	}
	return handler.completeDayWrite(c, request, entry)
}

// PatchDay is the partial day write (PATCH): a field the body does not name
// keeps its stored value, unless it depends on a named one: a period turned off
// clears the flow and the cycle start, a temperature cleared takes its details
// along. The merge, and the refusal of a field changed elsewhere since
// the base the body sent for it, are the services layer's
// (PatchDayEntryWithAutoFillAt); this handler only reports which fields and
// bases arrived. Validation, ownership and the answer are UpsertDay's, and it
// audits under the same action.
func (handler *Handler) PatchDay(c fiber.Ctx) error {
	request, spec, ok := handler.resolveUpsertDayRequest(c, true)
	if !ok {
		return handler.failDaySave(c, spec)
	}
	// A yes to the cycle-start question is an edit by itself here: it marks the
	// stored day, where a full replace would empty it.
	if !hasJSONBody(c) && !formStatesDay(c) && !request.payload.ConfirmCycleStart {
		return handler.failDaySave(c, transportErrorSpecForStatus(fiber.StatusUnsupportedMediaType))
	}

	entry, err := handler.dayService.PatchDayEntryWithAutoFillAt(
		services.WithSaveOrder(c.Context(), request.order),
		request.user.ID,
		request.day,
		buildUpsertDayEntryInput(request.payload, request.cleanSymptomIDs, request.hidden),
		request.fields,
		request.base,
		handler.clockNow().In(request.location),
		request.location,
	)
	if err != nil {
		handler.setRefusedDayWriteHeaders(c, request, err)
		return handler.failDaySave(c, mapDayUpsertError(err))
	}
	return handler.completeDayWrite(c, request, entry)
}

// completeDayWrite records and answers a day write that has been saved.
func (handler *Handler) completeDayWrite(c fiber.Ctx, request upsertDayRequest, entry models.DailyLog) error {
	feedback, feedbackErr := handler.applyUpsertDayAcknowledgements(c, request, entry)

	handler.logMutationSuccess(c, dayUpsertMutation)
	// The inline question's answer can turn this save into a cycle-start mark
	// too. Audit it under the same action the dedicated endpoint uses, so an
	// operator filtering on health.cycle_start_mark still sees every mark. A yes
	// is logged when the saved day is a cycle start, one that already was included.
	if request.payload.ConfirmCycleStart && entry.CycleStart {
		handler.logMutationSuccess(c, cycleStartMarkMutation)
	}
	if isHTMX(c) {
		setDayShownHeader(c, request.shown)
	}
	return handler.respondUpsertDaySuccess(c, request.day, entry, feedback, feedbackErr)
}

// formStatesDay reports whether a body that is not JSON holds a day: a day field, or
// shown_day or day_form_account, which every rendered day form carries and whose owner
// may have cleared everything on it. Any other body, such as JSON sent without its content type, says
// nothing about the day: a full replace would read that as "clear it all", and a partial
// write would answer "saved" with nothing applied.
func formStatesDay(c fiber.Ctx) bool {
	fields, err := parseDayPayloadFields(c, true, preservedDayFields{})
	if err != nil {
		return false // codecov:ignore -- the field read of a form body cannot fail
	}
	return fields != (services.DayEntryFields{}) || formValuePresent(c, dayShownField) || formValuePresent(c, dayFormAccountField)
}

func (handler *Handler) resolveUpsertDayRequest(c fiber.Ctx, partial bool) (upsertDayRequest, APIErrorSpec, bool) {
	user, ok := currentUser(c)
	if !ok {
		return upsertDayRequest{}, unauthorizedErrorSpec(), false
	}

	location := handler.requestLocation(c)
	day, err := services.ParseDayDate(c.Params("date"), location)
	if err != nil {
		return upsertDayRequest{}, invalidDateErrorSpec(), false
	}

	formBody := !hasJSONBody(c)
	hidden := hiddenDayFields(user, formBody)
	payload, err := parseDayPayload(c, user, formBody, hidden)
	if err != nil {
		return upsertDayRequest{}, invalidPayloadErrorSpec(), false
	}
	// Read after the payload, so the presence checks see the body it was parsed
	// from.
	var fields services.DayEntryFields
	var base services.DayEntryBase
	shown := &services.PageDayShown{Sent: formBodyValue(c, dayShownField), Symptoms: parseShownSymptoms(c)}
	if partial {
		fields, err = parseDayPayloadFields(c, formBody, hidden)
		if err != nil {
			return upsertDayRequest{}, invalidPayloadErrorSpec(), false // codecov:ignore -- the bind above already decoded this body with the same decoder; a RawMessage target refuses nothing it accepted
		}
		basePayload, baseFields, err := parseDayPayloadBase(c, user, formBody, hidden)
		if err != nil {
			return upsertDayRequest{}, invalidPayloadErrorSpec(), false
		}
		// A base is compared, never written: its symptom ids are taken as
		// sent rather than validated against the account's symptoms, since a
		// symptom deleted since the page rendered is exactly what it may name.
		base = services.DayEntryBase{
			Values: buildUpsertDayEntryInput(basePayload, basePayload.SymptomIDs, preservedDayFields{}),
			Fields: baseFields,
			Shown:  shown,
		}
	}

	// A page write is one carrying shown_day or, on the partial write, a base.
	if shown.Sent != "" || (partial && carriesDayBase(c, formBody)) {
		payload.CycleStartAskedOnPage = payload.ConfirmCycleStart
		shown.Hidden, err = parseHiddenDayWrite(c, user, formBody, partial)
		if err != nil {
			return upsertDayRequest{}, invalidPayloadErrorSpec(), false
		}
	}

	order, ok := parseDaySaveOrder(c, false)
	if !ok {
		return upsertDayRequest{}, invalidPayloadErrorSpec(), false
	}

	cleanIDs, err := handler.symptomService.ValidateSymptomIDs(c.Context(), user.ID, payload.SymptomIDs)
	if err != nil {
		return upsertDayRequest{}, invalidSymptomIDsErrorSpec(), false
	}

	return upsertDayRequest{
		user:            user,
		location:        location,
		day:             day,
		payload:         payload,
		cleanSymptomIDs: cleanIDs,
		hidden:          hidden,
		fields:          fields,
		base:            base,
		shown:           shown,
		order:           order,
	}, APIErrorSpec{}, true
}

func buildUpsertDayEntryInput(payload dayPayload, cleanSymptomIDs []uint, hidden preservedDayFields) services.DayEntryInput {
	return services.DayEntryInput{
		IsPeriod:              payload.IsPeriod,
		ConfirmCycleStart:     payload.ConfirmCycleStart,
		CycleStartAskedOnPage: payload.CycleStartAskedOnPage,
		PeriodFromStoredStart: payload.PeriodFromStoredStart,
		Flow:                  payload.Flow,
		Mood:                  payload.Mood,
		SexActivity:           payload.SexActivity,
		BBT:                   payload.BBT,
		BBTExcluded:           payload.BBTExcluded,
		BBTTimeMinutes:        payload.BBTTimeMinutes,
		BBTSite:               payload.BBTSite,
		NewThermometer:        payload.NewThermometer,
		CervicalMucus:         payload.CervicalMucus,
		MucusSensation:        payload.MucusSensation,
		MucusAppearance:       payload.MucusAppearance,
		PregnancyTest:         payload.PregnancyTest,
		LHTest:                payload.LHTest,
		CycleFactorKeys:       payload.CycleFactorKeys,
		Notes:                 payload.Notes,
		SymptomIDs:            cleanSymptomIDs,
		PreserveSexActivity:   hidden.SexActivity,
		PreserveBBT:           hidden.BBT,
		PreserveBBTDetails:    hidden.BBTDetails,
		PreserveCervicalMucus: hidden.CervicalMucus,
		PreserveLHTest:        hidden.LHTest,
		PreserveCycleFactors:  hidden.CycleFactors,
		PreserveNotes:         hidden.Notes,
	}
}

// applyUpsertDayAcknowledgements records the period-tip acknowledgement a saved
// day write carries, and that the long-period warning was given. The period tip is acknowledged on the day as written, not on
// the request: a partial write that leaves is_period out still saves a period
// day when the stored day is one, and on a full write the two agree.
func (handler *Handler) applyUpsertDayAcknowledgements(c fiber.Ctx, request upsertDayRequest, entry models.DailyLog) (services.DayFeedbackState, error) {
	if !request.user.ShownPeriodTip && entry.IsPeriod && services.ParseBoolLike(formBodyValue(c, "ack_period_tip")) {
		if err := handler.dayService.AcknowledgePeriodTip(c.Context(), request.user.ID); err == nil { // codecov:ignore -- best-effort period-tip ack; error intentionally swallowed, happy path in e2e
			request.user.ShownPeriodTip = true
		}
	}

	feedback, feedbackErr := handler.dayService.ResolveDayFeedback(c.Context(), request.user, request.day, handler.clockNow().In(request.location), request.location)
	// The no-JS redirect carries no notice, so the warning is not recorded as
	// shown there; it stays pending for a save that can display it.
	if feedbackErr == nil && feedback.ShowLongPeriodWarning && !feedback.LongPeriodCycleStart.IsZero() && !dayFormNavigation(c) {
		if err := handler.dayService.AcknowledgeLongPeriodWarning(c.Context(), request.user.ID, feedback.LongPeriodCycleStart, request.location); err == nil { // codecov:ignore -- best-effort long-period-warning ack; error intentionally swallowed
			acknowledgedCycleStart := feedback.LongPeriodCycleStart
			request.user.LongPeriodWarningCycleStart = &acknowledgedCycleStart
		}
	}
	return feedback, feedbackErr
}

func (handler *Handler) respondUpsertDaySuccess(c fiber.Ctx, day time.Time, entry models.DailyLog, feedback services.DayFeedbackState, feedbackErr error) error {
	if dayFormNavigation(c) {
		// A day form submitted without JavaScript: send the browser back to the
		// page the form was on. The calendar editor names itself with
		// source=calendar, a hidden field (dayFormSource reads the query string
		// first, so the ?source= DeleteDay uses works here too); the dashboard
		// form is the default.
		if dayFormSource(c) == "calendar" {
			return redirectOrJSON(c, calendarDayPath(day))
		}
		return redirectOrJSON(c, "/dashboard")
	}
	if isHTMX(c) {
		c.Set("HX-Trigger", "calendar-day-updated")
		if feedbackErr == nil {
			handler.setPeriodOffConfirmHeader(c, feedback.PeriodOff)
			handler.setDeleteConfirmHeader(c, feedback.PeriodOff, entry)
			if feedback.ShowSpottingCycleWarning {
				setEncodedResponseNotice(c, "dashboard.spotting_cycle_warning", translateMessage(currentMessages(c), "dashboard.spotting_cycle_warning"))
			} else if feedback.ShowLongPeriodWarning {
				setEncodedResponseNotice(c, "dashboard.long_period_warning", translateMessage(currentMessages(c), "dashboard.long_period_warning"))
			}
			return handler.sendDaySaveStatus(c, feedback.MessageKey)
		}
		// The save went through, so the toggle's question must follow it: an
		// empty header would drop the question and let the next un-tick move the
		// cycle start unasked. When the effect cannot be read either, no header
		// goes out and the form keeps the question it has.
		if user, ok := currentUser(c); ok {
			location := handler.requestLocation(c)
			if effect, err := handler.dayService.ResolvePeriodOff(c.Context(), user, entry, day, handler.clockNow().In(location), location); err == nil {
				handler.setPeriodOffConfirmHeader(c, effect)
				handler.setDeleteConfirmHeader(c, effect, entry)
			}
		}
		return handler.sendDaySaveStatus(c, "")
	}
	return c.JSON(newDayResponse(entry))
}

func (handler *Handler) MarkCycleStart(c fiber.Ctx) error {
	user, ok := currentUser(c)
	if !ok {
		return handler.failMutation(c, cycleStartMarkMutation, unauthorizedErrorSpec())
	}

	location := handler.requestLocation(c)
	day, err := services.ParseDayDate(c.Params("date"), location)
	if err != nil {
		return handler.failMutation(c, cycleStartMarkMutation, invalidDateErrorSpec())
	}

	// The policy decides whether this mark gets the implantation caution. When
	// it cannot be resolved the zero value suppresses the caution, which is the
	// safe direction for a prediction claim — but a suppressed caution and a
	// caution that was never warranted look identical from outside. The
	// outcome therefore rides the audit line this handler already emits
	// (no new action, no new stream), so an operator can see that the check
	// did not run on a request that still succeeds. Regression:
	// TestMarkCycleStartAuditsAnUnresolvedImplantationPolicy.
	cycleStartPolicy, policyErr := handler.dayService.ResolveManualCycleStartPolicy(c.Context(), user, day, handler.clockNow().In(location), location)
	var auditFields []SecurityEventField
	if policyErr != nil {
		auditFields = append(auditFields, securityEventField("cycle_start_policy", "unresolved"))
	}

	if err := handler.dayService.MarkCycleStartManually(
		c.Context(),
		user.ID,
		day,
		handler.clockNow().In(location),
		location,
		services.ManualCycleStartOptions{
			ReplaceExisting: services.ParseBoolLike(formBodyValue(c, "replace_existing")),
			ReplaceDates:    strings.TrimSpace(formBodyValue(c, "replace_dates")),
			ReplaceShown:    strings.TrimSpace(formBodyValue(c, "replace_shown")),
			MarkUncertain:   services.ParseBoolLike(formBodyValue(c, "mark_uncertain")),
		},
	); err != nil {
		spec := mapDayUpsertError(err)
		if isHTMX(c) && (errors.Is(err, services.ErrManualCycleStartReplaceRequired) || errors.Is(err, services.ErrManualCycleStartMarkOnTheDay)) {
			// The page's question names starts that are no longer the ones a
			// replace would clear, or the page offers a mark on a future day the
			// stored start has since ruled out. It is loaded again as it stands.
			c.Set("HX-Refresh", "true")
			setEncodedResponseNotice(c, spec.Key, translateMessage(currentMessages(c), spec.Key))
		}
		return handler.failMutation(c, cycleStartMarkMutation, spec)
	}
	if !user.ShownPeriodTip && services.ParseBoolLike(formBodyValue(c, "ack_period_tip")) {
		if err := handler.dayService.AcknowledgePeriodTip(c.Context(), user.ID); err == nil { // codecov:ignore -- best-effort period-tip ack; error intentionally swallowed, happy path in e2e
			user.ShownPeriodTip = true
		}
	}

	handler.logMutationSuccess(c, cycleStartMarkMutation, auditFields...)

	if isHTMX(c) {
		// The reload repaints the grid, so no calendar-day-updated beside it:
		// htmx would start the grid GET only for the reload to discard it.
		c.Set("HX-Refresh", "true")
		if cycleStartPolicy.PotentialImplantation {
			setEncodedResponseNotice(c, "dashboard.implantation_warning", translateMessage(currentMessages(c), "dashboard.implantation_warning"))
		}
		return c.SendStatus(fiber.StatusNoContent)
	}
	if acceptsJSON(c) {
		return c.JSON(fiber.Map{"ok": true})
	}

	if dayFormSource(c) == "calendar" {
		return redirectOrJSON(c, calendarDayPath(day))
	}
	return redirectOrJSON(c, "/dashboard")
}

// dayFormNavigation reports whether a day write came from a day form submitted
// without JavaScript. A client that sends PUT or DELETE itself, form body or
// not, keeps its JSON or 204, except a DELETE with source=dashboard, which is
// redirected (DeleteDay).
func dayFormNavigation(c fiber.Ctx) bool {
	return arrivedAsOverriddenFormPost(c) && responseFormat(c) == httpx.ResponseFormatHTML
}

// failDayMutation records and answers a refused day write or delete. A day form
// submitted without JavaScript has no inline error to fill, so its validation
// refusal is answered 422 on the same page-shaped refusal as a refusal before
// the handler: the localized message and a link back to the page the form is
// on. Only the status changes, and only when that page answers
// (plainPageFormBackPath): a JSON or HTMX client, and a form POST whose Accept
// does not name text/html, keep the 400 and the envelope. The long-period
// acknowledgement stays off on this path (dayFormNavigation).
func (handler *Handler) failDayMutation(c fiber.Ctx, kind healthMutationKind, spec APIErrorSpec) error {
	if _, page := plainPageFormBackPath(c); page && dayFormNavigation(c) && spec.Category == APIErrorCategoryValidation && spec.Status == fiber.StatusBadRequest {
		spec.Status = fiber.StatusUnprocessableEntity
	}
	return handler.failMutation(c, kind, spec)
}

// failDaySave is failDayMutation for a save of the day form, whose refusal page
// gives the typed note back, or the whole entry when the session was ended while
// the save was on its way.
func (handler *Handler) failDaySave(c fiber.Ctx, spec APIErrorSpec) error {
	if _, page := plainPageFormBackPath(c); page {
		if user, ok := currentUser(c); ok && isSignedOutRefusal(spec) {
			handler.keepRefusedDayEntry(c, user.ID)
		} else {
			keepRefusedNote(c)
		}
	}
	return handler.failDayMutation(c, dayUpsertMutation, spec)
}

// calendarDayPath is the calendar page opened on day, where a calendar form
// submitted without JavaScript lands.
func calendarDayPath(day time.Time) string {
	return "/calendar?month=" + day.Format("2006-01") + "&day=" + day.Format("2006-01-02")
}
