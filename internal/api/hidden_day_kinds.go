package api

import "strings"

// hiddenDayKindKeys are the names the delete question calls hidden data by: the
// ones the day form and Settings use for the fields themselves.
var hiddenDayKindKeys = map[string]string{
	"sex_activity":   "dashboard.intimacy",
	"bbt":            "dashboard.bbt",
	"bbt_details":    "settings.tracking.track_bbt_details",
	"cervical_mucus": "dashboard.cervical_mucus",
	"lh_test":        "dashboard.lh_test",
	"cycle_factors":  "dashboard.cycle_factors",
	"notes":          "dashboard.notes",
}

// hiddenDayKindLabels is kinds as the question lists them, empty for none.
func hiddenDayKindLabels(messages map[string]string, kinds []string) string {
	labels := make([]string, len(kinds))
	for index, kind := range kinds {
		labels[index] = translateMessage(messages, hiddenDayKindKeys[kind])
	}
	return strings.Join(labels, ", ")
}
