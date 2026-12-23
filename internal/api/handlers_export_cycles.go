package api

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// exportCyclesCSVEgress tags the cycle summaries download, the CSV form of the
// JSON export's opt-in cycles section, as audited health-data egress.
var exportCyclesCSVEgress = healthEgressKind{
	action: dataExportAction,
	target: exportEgressTarget,
	detail: securityEventField("export_format", "cycles_csv"),
}

// exportCyclesRequested reads the opt-in for the JSON export's cycles section
// from wherever the range is read (exportRangeInputValues).
func exportCyclesRequested(c fiber.Ctx) bool {
	switch strings.ToLower(strings.TrimSpace(c.Query("cycles"))) {
	case "1", "true", "on":
		return true
	}
	return false
}

func (handler *Handler) ExportCyclesCSV(c fiber.Ctx) error {
	user, from, to, spec := handler.exportUserAndRange(c, exportCyclesCSVEgress)
	if spec != nil {
		return handler.respondMappedError(c, *spec)
	}
	location := handler.requestLocation(c)
	now := handler.clockNow().In(location)
	cycles, err := handler.exportService.BuildCycles(c.Context(), user, from, to, services.DateAtLocation(now, location), location)
	if err != nil {
		return handler.failEgress(c, exportCyclesCSVEgress, exportFetchLogsErrorSpec())
	}

	records := make([][]string, 0, len(cycles.Summaries)+1)
	records = append(records, services.ExportCycleCSVHeaders())
	for _, summary := range cycles.Summaries {
		records = append(records, summary.Columns())
	}
	output, err := encodeExportCSV(records)
	if err != nil {
		return handler.failEgress(c, exportCyclesCSVEgress, exportBuildErrorSpec()) // codecov:ignore -- unreachable: bytes.Buffer writes cannot fail
	}

	setExportAttachmentHeaders(c, "text/csv", buildExportFilenameFor("ovumcy-cycles", now, "csv"))
	handler.logEgressSuccess(c, exportCyclesCSVEgress)
	return c.Send(output)
}
