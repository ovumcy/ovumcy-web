package api

import (
	"fmt"
	"strings"
)

// accountEventScope is how much of an action the short lines cover.
type accountEventScope int

const (
	// everyOutcome: the action is written whether it was refused or done.
	everyOutcome accountEventScope = iota + 1
	// unlessSuccess: only what did not go through. The successful outcome is
	// routine, or another action of this list records it.
	unlessSuccess
)

// accountEventActions is the whole of what the log says about accounts while
// the audit stream is off: signing in, and what changes how an account signs in,
// where its data goes, or whether it still exists. An action outside it is
// silent there. docs/security/logging.md lists the same actions.
var accountEventActions = map[string]accountEventScope{
	"auth.login":          everyOutcome,
	"auth.2fa":            everyOutcome,
	"auth.oidc_start":     unlessSuccess,
	"auth.oidc_callback":  everyOutcome,
	"auth.logout":         unlessSuccess,
	"auth.register":       everyOutcome,
	"auth.recovery_start": everyOutcome,
	"auth.reset_password": everyOutcome,

	"auth.password_change":               everyOutcome,
	localPasswordSetupStartAction:        everyOutcome,
	"auth.local_password_setup.callback": everyOutcome,
	"auth.recovery_code_regenerate":      everyOutcome,
	totpVerifyAction:                     everyOutcome,
	totpDisableAction:                    everyOutcome,
	oidcIdentityLinkConfirmAction:        everyOutcome,
	oidcIdentityUnlinkAction:             everyOutcome,
	sessionRevokeMutation.action:         everyOutcome,
	sessionRevokeOthersMutation.action:   everyOutcome,

	calendarFeedGenerateMutation.action: everyOutcome,
	calendarFeedRotateMutation.action:   everyOutcome,
	calendarFeedRevokeMutation.action:   everyOutcome,
	webhookSettingsMutation.action:      everyOutcome,
	webhookRemoveMutation.action:        everyOutcome,
	dataExportAction:                    everyOutcome,
	dayImportMutation.action:            everyOutcome,
	clearDataValidateAction:             everyOutcome,
	clearDataMutation.action:            everyOutcome,
	deleteAccountMutation.action:        everyOutcome,
}

// accountEventFields are the only fields of a security event a short line
// repeats. Each holds one of a fixed set of words. The account id, the role, the
// account reference, the counts of a restore and the request's own values are
// not among them, so a field added to an event stays out of the default log.
var accountEventFields = []string{"reason", "cause", "endpoint_change"}

// accountEventLine is the short line for one security event while the audit
// stream is off, or "" for an event that has none. It takes no request, so it
// can hold nothing of one.
func accountEventLine(action string, outcome string, fields ...SecurityEventField) string {
	action, outcome = strings.TrimSpace(action), strings.TrimSpace(outcome)
	switch accountEventActions[action] {
	case everyOutcome:
	case unlessSuccess:
		if outcome == "success" {
			return ""
		}
	default:
		return ""
	}

	parts := []string{fmt.Sprintf("action=%q", action), fmt.Sprintf("outcome=%q", outcome)}
	for _, name := range accountEventFields {
		for _, field := range fields {
			if normalizeSecurityEventKey(field.Key) == name && strings.TrimSpace(field.Value) != "" {
				parts = append(parts, fmt.Sprintf("%s=%q", name, strings.TrimSpace(field.Value)))
			}
		}
	}
	return "account event: " + strings.Join(parts, " ")
}
