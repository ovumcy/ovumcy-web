package api

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// A Settings form posts base_<name> beside each value: what the control was
// rendered with. An unticked box is absent from the body, so its base is the
// only record that it was there. A caller that sends none says nothing about
// what it saw, and its values are written as sent.

// formBase is the posted base_<name>, nil when the body does not carry it.
func formBase(c fiber.Ctx, name string) *string {
	if !c.Request().PostArgs().Has("base_" + name) {
		return nil
	}
	value := formBodyValue(c, "base_"+name)
	return &value
}

func formBaseBool(c fiber.Ctx, name string) *bool {
	raw := formBase(c, name)
	if raw == nil {
		return nil
	}
	value := services.ParseBoolLike(*raw)
	return &value
}

// formBaseInt is formBase for a number; false when it is not one.
func formBaseInt(c fiber.Ctx, name string) (*int, bool) {
	raw := formBase(c, name)
	if raw == nil {
		return nil, true
	}
	value, err := strconv.Atoi(strings.TrimSpace(*raw))
	if err != nil {
		return nil, false
	}
	return &value, true
}

// negatedBase turns a published hide_* base into the shown spelling.
func negatedBase(hidden *bool) *bool {
	if hidden == nil {
		return nil
	}
	shown := services.TrackingVisibilityFromHiddenColumns(services.TrackingHiddenColumns{HideSexChip: *hidden}).ShowSexChip
	return &shown
}
