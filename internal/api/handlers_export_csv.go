package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"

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
	days, err := handler.exportService.OpenDays(c.Context(), user, from, to, services.DateAtLocation(now, location), location)
	if err != nil {
		return handler.failEgress(c, exportCSVEgress, exportFetchLogsErrorSpec())
	}
	if err := handler.sendInParts(c, user.ID, days.Count(), exportCSVParts(days), handler.egressBrokenOff(c, exportCSVEgress)); err != nil {
		return handler.failEgress(c, exportCSVEgress, unsentAnswerSpec(err, exportFetchLogsErrorSpec()))
	}

	setExportAttachmentHeaders(c, "text/csv", buildExportFilename(now, "csv"))
	handler.logEgressSuccess(c, exportCSVEgress)
	return nil
}

func exportCSVParts(days *services.ExportDays) answerPart {
	records := [][]string{services.ExportCSVHeaders()}
	return func(ctx context.Context) ([]byte, error) {
		rows, err := days.NextCSVRows(ctx)
		if err != nil && records == nil {
			return nil, err
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		for _, row := range rows {
			records = append(records, row.Columns())
		}
		output, err := encodeExportCSV(records)
		records = nil
		return output, err
	}
}

// encodeExportCSV writes into a bytes.Buffer, whose Write never returns an
// error, so its error branch is defensive.
func encodeExportCSV(records [][]string) ([]byte, error) {
	var output bytes.Buffer
	if err := csv.NewWriter(&output).WriteAll(records); err != nil {
		return nil, err // codecov:ignore -- unreachable: bytes.Buffer writes cannot fail
	}
	return output.Bytes(), nil
}
