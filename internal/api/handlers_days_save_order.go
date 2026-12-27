package api

import (
	"regexp"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const daySaveOrderField = "save_order"

// daySaveOrderPattern is page.form.number.open: a random page id, the page's own
// number of the form (0 for a delete), the write's number, and that of the oldest
// write it replaces that is still unanswered (its own when there is none).
var daySaveOrderPattern = regexp.MustCompile(`^([0-9a-f]{32})\.(0|[1-9][0-9]{0,8})\.([1-9][0-9]{0,8})\.([1-9][0-9]{0,8})$`)

// parseDaySaveOrder reads the optional save_order of a form body
// (services.SaveOrder); false is a malformed request.
func parseDaySaveOrder(c fiber.Ctx, isDelete bool) (services.SaveOrder, bool) {
	values := formBodyValues(c, daySaveOrderField)
	if len(values) == 0 {
		return services.SaveOrder{}, true
	}
	parts := daySaveOrderPattern.FindStringSubmatch(values[0])
	if len(values) > 1 || parts == nil {
		return services.SaveOrder{}, false
	}
	var numbers [3]int
	for index, digits := range parts[2:] {
		numbers[index], _ = strconv.Atoi(digits)
	}
	order := services.SaveOrder{Page: parts[1], Form: numbers[0], Number: numbers[1], OpenFrom: numbers[2]}
	return order, order.OpenFrom <= order.Number && isDelete == (order.Form == 0)
}

// optionalFormBodyValue is formBodyValue for a key whose absence means something
// else than an empty value: nil when the form body does not carry it.
func optionalFormBodyValue(c fiber.Ctx, key string) *string {
	if values := formBodyValues(c, key); len(values) > 0 {
		return &values[0]
	}
	return nil
}

// formBodyValues is formBodyValue for a key sent more than once.
func formBodyValues(c fiber.Ctx, key string) []string {
	if args := c.RequestCtx().PostArgs(); args.Has(key) {
		var values []string
		for _, value := range args.PeekMulti(key) {
			values = append(values, string(value))
		}
		return values
	}
	form, err := c.MultipartForm()
	if err != nil {
		return nil
	}
	return form.Value[key]
}
