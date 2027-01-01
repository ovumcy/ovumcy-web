package api

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// exportJSONEgress tags the JSON download as audited health-data egress; see
// exportCSVEgress for the shape.
var exportJSONEgress = healthEgressKind{
	action: dataExportAction,
	target: exportEgressTarget,
	detail: securityEventField("export_format", "json"),
}

func (handler *Handler) ExportJSON(c fiber.Ctx) error {
	user, from, to, spec := handler.exportUserAndRange(c, exportJSONEgress)
	if spec != nil {
		return handler.respondMappedError(c, *spec)
	}
	location := handler.requestLocation(c)
	now := handler.clockNow().In(location)
	days, err := handler.exportService.OpenDays(c.Context(), user, from, to, services.DateAtLocation(now, location), location)
	if err != nil {
		return handler.failEgress(c, exportJSONEgress, exportFetchLogsErrorSpec())
	}

	payload := fiber.Map{
		"exported_at": now.Format(time.RFC3339),
		"entries":     []services.ExportJSONEntry{},
	}
	// Additive and optional: the owner's onboarding start, a cycle boundary of its
	// own that no logged day carries. Absent when the account has none.
	if onboardingStart := services.ExportOnboardingStart(user, from, to); onboardingStart != "" {
		payload["last_period_start"] = onboardingStart
	}
	// Additive and optional: the icon, colour and hidden state of the owner's own
	// symptoms, which the days name only. Absent when the account has none.
	if len(days.CustomSymptoms) > 0 {
		payload["custom_symptoms"] = days.CustomSymptoms
	}
	// Additive and opt-in: the completed cycles' summaries (GH #1394). Restore
	// does not read them, so a file carrying them restores as one without.
	if exportCyclesRequested(c) {
		summaries := days.Cycles.Summaries
		if summaries == nil {
			summaries = []services.ExportCycleSummary{}
		}
		payload["cycles"] = summaries
	}

	serialized, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		// Defensive: the payload holds only strings and export DTOs, none of which
		// carry a channel, a func, or a cyclic reference, so marshalling cannot fail.
		return handler.failEgress(c, exportJSONEgress, exportBuildErrorSpec()) // codecov:ignore -- unreachable: the export payload is always marshalable
	}
	if err := handler.sendInParts(c, user.ID, days.Count(), jsonArrayParts(exportJSONDocument(serialized), days.NextJSONEntries, encodeExportJSONEntry), handler.egressEnd(c, exportJSONEgress)); err != nil {
		return handler.failEgress(c, exportJSONEgress, unsentAnswerSpec(err, exportFetchLogsErrorSpec()))
	}

	setExportAttachmentHeaders(c, fiber.MIMEApplicationJSON, buildExportFilename(now, "json"))
	return nil
}

// exportJSONDocument splits the file, serialized without its days, around its
// entries array. The parts then add up to what json.MarshalIndent would write
// for the whole of it.
func exportJSONDocument(serialized []byte) jsonArray {
	const entriesKey = `"entries": `
	head, tail, _ := bytes.Cut(serialized, []byte(entriesKey+"[]"))
	return jsonArray{head: append(head[:len(head):len(head)], entriesKey...), tail: tail, itemIndent: "\n    ", endIndent: "\n  "}
}

func encodeExportJSONEntry(entry services.ExportJSONEntry) ([]byte, error) {
	return json.MarshalIndent(entry, "    ", "  ")
}
