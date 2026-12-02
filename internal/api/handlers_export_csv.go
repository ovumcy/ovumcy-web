package api

import (
	"bytes"
	"encoding/csv"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// exportCSVEgress tags the CSV download as audited health-data egress: the
// action operators already filter on, the scope that left the instance, and the
// format, declared once for every branch of the handler.
var exportCSVEgress = healthEgressKind{
	action: dataExportAction,
	target: exportEgressTarget,
	detail: securityEventField("export_format", "csv"),
}

func (handler *Handler) ExportCSV(c fiber.Ctx) error {
	user, from, to, spec := handler.exportUserAndRange(c, exportCSVEgress)
	if spec != nil {
		return handler.respondMappedError(c, *spec)
	}
	location := handler.requestLocation(c)
	now := handler.clockNow().In(location)
	rows, err := handler.exportService.BuildCSVRows(c.Context(), user.ID, from, to, location)
	if err != nil {
		return handler.failEgress(c, exportCSVEgress, exportFetchLogsErrorSpec())
	}
	cycles, err := handler.exportService.BuildCycles(c.Context(), user, from, to, services.DateAtLocation(now, location), location)
	if err != nil {
		return handler.failEgress(c, exportCSVEgress, exportFetchLogsErrorSpec())
	}
	rows = services.WithOnboardingStartRow(rows, services.ExportOnboardingStart(user, from, to))
	cycles.PlaceCSVRows(rows)

	records := make([][]string, 0, len(rows))
	for _, row := range rows {
		records = append(records, row.Columns())
	}
	output, err := encodeExportCSV(services.ExportCSVHeaders(), records)
	if err != nil {
		return handler.failEgress(c, exportCSVEgress, exportBuildErrorSpec()) // codecov:ignore -- unreachable: bytes.Buffer writes cannot fail
	}

	setExportAttachmentHeaders(c, "text/csv", buildExportFilename(now, "csv"))
	handler.logEgressSuccess(c, exportCSVEgress)
	return c.Send(output)
}

// encodeExportCSV writes into a bytes.Buffer, whose Write never returns an
// error, so its error branch is defensive.
func encodeExportCSV(headers []string, records [][]string) ([]byte, error) {
	var output bytes.Buffer
	writer := csv.NewWriter(&output)
	if err := writer.Write(headers); err != nil {
		return nil, err // codecov:ignore -- unreachable: bytes.Buffer writes cannot fail
	}
	if err := writer.WriteAll(records); err != nil {
		return nil, err // codecov:ignore -- unreachable: bytes.Buffer writes cannot fail
	}
	return output.Bytes(), nil
}
