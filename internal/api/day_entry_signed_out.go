package api

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/httpx"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// refusedDayEntry is a day entry posted without JavaScript after its session
// ended, as the refusal page posts it again once its owner has signed in.
type refusedDayEntry struct {
	Action  string
	Method  string
	Account string
	Fields  []refusedDayField
	HasNote bool
	Note    string
}

type refusedDayField struct {
	Name  string
	Value string
}

type refusedDayEntryLocalKey struct{}

const dayNotesField = "notes"

// dayEntryFieldNames are the values of a day form, each of which may also come
// with its base (dayBaseKeyPrefix). A value the form gains belongs here, or a
// refused entry comes back without it. Regression:
// TestEndedSessionEntryCarriesEveryFieldOfTheDayForms.
var dayEntryFieldNames = []string{
	"is_period", "cycle_start", "period_from_stored_start", "flow", "mood",
	"sex_activity", "cervical_mucus", "mucus_sensation", "mucus_appearance",
	"pregnancy_test", "lh_test", "bbt", "bbt_excluded", "bbt_time", "bbt_site",
	"new_thermometer", "symptom_ids", "cycle_factor_keys", dayNotesField,
}

// dayEntryMarkNames are what a day form sends beside its values.
var dayEntryMarkNames = []string{
	dayShownField, symptomShownField, daySaveOrderField, "ack_period_tip", "source",
}

func isDayEntryFieldName(name string) bool {
	return slices.Contains(dayEntryMarkNames, name) ||
		slices.Contains(dayEntryFieldNames, strings.TrimPrefix(name, dayBaseKeyPrefix))
}

// plainDaySaveDate is the day a browser form without JavaScript saves; false for
// every other request, the delete and the cycle-start mark of a day included.
func plainDaySaveDate(c fiber.Ctx) (time.Time, bool) {
	if !arrivedAsOverriddenFormPost(c) || (c.Method() != fiber.MethodPut && c.Method() != fiber.MethodPatch) {
		return time.Time{}, false
	}
	if _, page := plainPageFormBackPath(c); !page {
		return time.Time{}, false
	}
	date, ok := strings.CutPrefix(httpx.RoutingNormalizedPath(c.Path()), "/api/v1/days/")
	if !ok {
		return time.Time{}, false
	}
	day, err := time.Parse("2006-01-02", date)
	return day, err == nil
}

// keepEntryOfEndedSession decides, for a request AuthRequired refuses with err,
// whether the refusal gives the day entry back. It does so only for a session
// that is known to have ended, whose cookie this server issued for the account
// that rendered the form: the text is that account's own, and nothing else of
// the account is read. A request with no such cookie proves no account and gets
// nothing back.
//
// The browser keeps the cookie of this one refusal, so a second Save before the
// sign-in is answered the same way. The cookie opens nothing: its session is
// recorded as ended. Where that record could not be written only the limit
// refuses it, and the cookie goes as on every other refusal.
func (handler *Handler) keepEntryOfEndedSession(c fiber.Ctx, err error) {
	if !errors.Is(err, services.ErrAuthSessionTokenRevoked) && !errors.Is(err, services.ErrAuthSessionIdleTimeout) {
		return
	}
	userID, ok := handler.requestHeadSessionOwner(&c.Request().Header)
	if !ok || !handler.keepRefusedDayEntry(c, userID) {
		return
	}
	if !errors.Is(err, services.ErrAuthSessionIdleNotEnded) {
		handler.withdrawSealedCookie(c, authCookieSpec)
	}
}

// keepRefusedDayEntry hands the entry of a day save to the page that says the
// sign-in has ended, when every account binding the form carries is userID's. It
// lives in this request alone. Only the names of a day form are taken, never one
// the request made up; the binding is minted, not copied, and the page adds its
// own CSRF token.
func (handler *Handler) keepRefusedDayEntry(c fiber.Ctx, userID uint) bool {
	day, ok := plainDaySaveDate(c)
	if !ok {
		return false
	}
	account := &models.User{ID: userID}
	if dayFormBindingRefused(handler.dayFormBinder(), account, presentedDayFormAccountBindings(c), true) {
		return false
	}
	binding, err := handler.dayFormAccountBinding(account)
	if err != nil {
		return false // codecov:ignore -- a binding of this id matched above
	}
	entry := &refusedDayEntry{Action: "/api/v1/days/" + day.Format("2006-01-02"), Method: c.Method(), Account: binding}
	// MethodOverride routes an urlencoded form only, so PostArgs is the whole of it.
	c.RequestCtx().PostArgs().All()(func(key, value []byte) bool {
		name := string(key)
		switch {
		case name == dayNotesField:
			// The save reads the first one.
			if !entry.HasNote {
				entry.HasNote, entry.Note = true, string(value)
			}
		case isDayEntryFieldName(name):
			entry.Fields = append(entry.Fields, refusedDayField{Name: name, Value: string(value)})
		}
		return true
	})
	c.Locals(refusedDayEntryLocalKey{}, entry)
	return true
}

func keptDayEntry(c fiber.Ctx) *refusedDayEntry {
	entry, _ := c.Locals(refusedDayEntryLocalKey{}).(*refusedDayEntry)
	return entry
}
