package api

import (
	"html"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// periodOffConfirmHeader carries, on every answered HTMX day save, the question
// the saved day's period toggle asks from then on (its data-period-off-confirm,
// query-escaped like X-Ovumcy-Notice), empty when it asks nothing. Both day
// forms stay open after a save without re-rendering, so without it a tick saved
// in the open form would un-tick later without the question its render lacked.
// periodOffConfirmKeyHeader is the locale key of that question
// (data-period-off-confirm-key), as X-Ovumcy-Notice-Key is the notice's; the two
// go out together, both empty when nothing is asked.
const (
	periodOffConfirmHeader    = "X-Ovumcy-Period-Off-Confirm"
	periodOffConfirmKeyHeader = "X-Ovumcy-Period-Off-Confirm-Key"
	deleteDayConfirmHeader    = "X-Ovumcy-Delete-Confirm"
	deleteDayHiddenHeader     = "X-Ovumcy-Delete-Hidden"
)

// setPeriodOffConfirmHeader sends neither header when the question cannot be
// rendered, so the form keeps the one it was rendered with.
func (handler *Handler) setPeriodOffConfirmHeader(c fiber.Ctx, effect services.PeriodOffEffect) {
	question := ""
	if effect.Any() {
		rendered, err := handler.renderComponentString("period_off_confirm", fiber.Map{"Messages": currentMessages(c), "Lang": currentLanguage(c), "Effect": effect})
		if err != nil {
			return // codecov:ignore -- the components tree parses components/*.html at NewHandler; TestDaySaveAnswersWithTheQuestionTheSavedToggleAsks renders it
		}
		question = headerQuestion(rendered)
	}
	c.Set(periodOffConfirmHeader, question)
	c.Set(periodOffConfirmKeyHeader, effect.MessageKey())
}

// setDeleteConfirmHeader sends the question the day's delete control asks from
// then on, which goes stale with a save as the toggle's does, and the kinds of
// hidden data it names, which the delete sends back as delete_hidden.
func (handler *Handler) setDeleteConfirmHeader(c fiber.Ctx, effect services.PeriodOffEffect, entry models.DailyLog) {
	user, _ := currentUser(c)
	hidden := services.HiddenDayKinds(user, entry)
	rendered, err := handler.renderComponentString("delete_day_confirm", fiber.Map{"Messages": currentMessages(c), "Lang": currentLanguage(c), "Effect": effect, "Hidden": hidden})
	if err != nil {
		return // codecov:ignore -- the components tree parses components/*.html at NewHandler
	}
	c.Set(deleteDayConfirmHeader, headerQuestion(rendered))
	c.Set(deleteDayHiddenHeader, strings.Join(hidden, ","))
}

// headerQuestion is a rendered question as plain text for a header: the script
// that reads it sets it as an attribute's value, where markup entities would show.
func headerQuestion(rendered string) string {
	return url.QueryEscape(strings.TrimSpace(html.UnescapeString(rendered)))
}
