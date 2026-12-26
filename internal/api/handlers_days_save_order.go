package api

import (
	"regexp"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

const (
	daySaveIDField       = "save_id"
	dayReplacesSaveField = "replaces_save"
	// A page has few saves of one day unanswered at once.
	maxReplacedSavesPerRequest = 4
)

var daySaveIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// parseDaySaveOrder reads the optional save_id and replaces_save of a form
// body (services.SaveOrder); false is a malformed request.
func parseDaySaveOrder(c fiber.Ctx) (services.SaveOrder, bool) {
	ids := formBodyValues(c, daySaveIDField)
	replaces := formBodyValues(c, dayReplacesSaveField)
	if len(ids) > 1 || len(replaces) > maxReplacedSavesPerRequest {
		return services.SaveOrder{}, false
	}
	for _, values := range [][]string{ids, replaces} {
		for _, value := range values {
			if !daySaveIDPattern.MatchString(value) {
				return services.SaveOrder{}, false
			}
		}
	}
	order := services.SaveOrder{Replaces: replaces}
	if len(ids) == 1 {
		order.ID = ids[0]
	}
	return order, true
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
