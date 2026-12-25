package services

import "github.com/ovumcy/ovumcy-web/internal/models"

// What the notifications forms were shown (see ShownDigest). The stored address
// is fingerprinted by its ciphertext, never by its plaintext: every write of it
// seals under a fresh nonce, so the fingerprint moves with each save and says
// nothing about the address.

// webhookShown is what the webhook Save and Remove forms showed: the stored
// address and the three switches. The reminder lead window is not part of it,
// since those forms neither show nor write it.
func webhookShown(encryptedURL string, enabled, notifyPeriod, notifyOvulation bool) string {
	return ShownDigest(struct {
		URL             string
		Enabled         bool
		NotifyPeriod    bool
		NotifyOvulation bool
	}{encryptedURL, enabled, notifyPeriod, notifyOvulation})
}

// webhookAddressShown is the destination a reminder form's label warning named.
func webhookAddressShown(encryptedURL string) string {
	return ShownDigest(encryptedURL)
}

// cycleDayReminderShown is what a stored rule's forms showed.
func cycleDayReminderShown(cycleDay, remindAtHour int, label string, sendLabel bool) string {
	return ShownDigest(struct {
		CycleDay     int
		RemindAtHour int
		Label        string
		SendLabel    bool
	}{cycleDay, remindAtHour, label, sendLabel})
}

// CycleDayReminderShown is what a reminder form posts back. Each field is
// optional; a write without it is judged as before.
type CycleDayReminderShown struct {
	// Rule is the fingerprint of the rule the form showed.
	Rule string
	// Address is the fingerprint of the destination its label warning named. It
	// is checked only when the write would send the label.
	Address string
}

// cycleDayReminderGuards turns what the page showed into the check the store
// runs inside the write's transaction; none when there is nothing to check.
func cycleDayReminderGuards(shown []CycleDayReminderShown, sendLabel bool) []models.CycleDayReminderGuard {
	if len(shown) == 0 {
		return nil
	}
	page := shown[0]
	if !sendLabel {
		page.Address = ""
	}
	if page.Rule == "" && page.Address == "" {
		return nil
	}
	return []models.CycleDayReminderGuard{func(stored models.CycleDayReminder, encryptedURL string) error {
		if !ShownHolds(page.Rule, cycleDayReminderShown(stored.CycleDay, stored.RemindAtHour, stored.Label, stored.SendLabel)) ||
			!ShownHolds(page.Address, webhookAddressShown(encryptedURL)) {
			return ErrCycleDayReminderChanged
		}
		return nil
	}}
}
