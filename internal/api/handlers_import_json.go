package api

import (
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// dayImportMutation tags the restore as an audited health-data mutation. The
// audit line carries only counts/outcome — never the imported records.
var dayImportMutation = healthMutationKind{action: "data.import", target: "day_entry"}

// ImportJSON restores an owner's prior JSON export. Transport-only: it resolves
// the session owner, hands the raw body to the service, and maps the typed
// outcome. Owner scoping, validation, and the additive (skip-existing) contract
// all live in services.ImportService. CSRF is enforced by global middleware;
// OwnerOnly is declared explicitly on the route.
func (handler *Handler) ImportJSON(c fiber.Ctx) error {
	user, ok := currentUser(c)
	// codecov:ignore:start -- defensive: AuthRequired middleware guarantees a session user on this route, so this guard is unreachable via routing
	if !ok || user == nil {
		return handler.failMutation(c, dayImportMutation, unauthorizedErrorSpec())
	}
	// codecov:ignore:end

	// The declared type must be the one the parser below holds the bytes to.
	if requestMediaType(c) != fiber.MIMEApplicationJSON {
		return handler.failMutation(c, dayImportMutation, transportErrorSpecForStatus(fiber.StatusUnsupportedMediaType))
	}

	result, err := handler.importService.ImportJSON(
		c.Context(),
		user.ID,
		c.Body(),
		handler.requestLocation(c),
	)
	if err != nil {
		return handler.failMutation(c, dayImportMutation, mapImportError(err))
	}

	// The counts ride along as extra fields on the typed path; assembling the
	// domain and target here by hand would put this line outside the one place
	// that writes them, where a later change to the tagging would skip it.
	handler.logMutationSuccess(
		c,
		dayImportMutation,
		securityEventField("added", strconv.Itoa(result.Added)),
		securityEventField("skipped", strconv.Itoa(result.Skipped)),
		securityEventField("rejected", strconv.Itoa(result.Rejected)),
		securityEventField("adjusted", strconv.Itoa(result.Adjusted)),
	)
	return handler.respondImportSuccess(c, result)
}

func (handler *Handler) respondImportSuccess(c fiber.Ctx, result services.ImportResult) error {
	if isHTMX(c) {
		return sendHTMLFragment(c, htmxSettingsSuccessMarkup(c, "data_imported", "Restored your data."))
	}
	// A JSON body is a JSON caller (httpx.AcceptsJSON), so no form fallback.
	return c.JSON(fiber.Map{
		"ok":       true,
		"added":    result.Added,
		"skipped":  result.Skipped,
		"rejected": result.Rejected,
		"adjusted": result.Adjusted,
	})
}
