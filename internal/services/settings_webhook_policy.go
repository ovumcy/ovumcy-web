package services

// SettingsWebhookUpdatedStatus is the flash/HTMX success status emitted after a
// webhook-settings save succeeds (issue #124). It mirrors
// SettingsTrackingUpdatedStatus: a single stable outcome key that
// SettingsStatusTranslationKey maps to the localized banner copy.
const SettingsWebhookUpdatedStatus = "webhook_updated"

// The same two outcomes when the write also took the label opt-in off the
// owner's reminder rules.
const (
	SettingsWebhookUpdatedLabelsOffStatus = "webhook_updated_labels_off"
	SettingsWebhookRemovedLabelsOffStatus = "webhook_removed_labels_off"
)

// SettingsWebhookRemovedStatus is the outcome key for withdrawing the stored
// endpoint. It is deliberately NOT SettingsWebhookUpdatedStatus: "saved" and
// "withdrawn" are different events to the owner, and the ledger's whole subject
// is that a surface says which one happened.
const SettingsWebhookRemovedStatus = "webhook_removed"

// SettingsWebhookTestDeliveredStatus is the outcome key for a test message the
// stored endpoint accepted (WEB-613).
const SettingsWebhookTestDeliveredStatus = "webhook_test_delivered"
