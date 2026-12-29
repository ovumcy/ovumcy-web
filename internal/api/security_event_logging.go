package api

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

type SecurityEventField struct {
	Key   string
	Value string
}

// LogSecurityEvent emits one audit line when the operator enabled the
// audit stream (Dependencies.AuditLogEnabled, from AUDIT_LOG_ENABLED), and
// otherwise the short line of accountEventLine, if the action has one.
// Exported for the entrypoint middleware (CSRF error handler, rate-limit
// handlers); handler code uses the unexported helpers below. The flag is
// carried per Handler instead of package state, so tests construct apps
// with the stream on or off without mutating globals.
func (handler *Handler) LogSecurityEvent(c fiber.Ctx, action string, outcome string, fields ...SecurityEventField) {
	if !handler.auditLogEnabled {
		printEventLine(accountEventLine(action, outcome, fields...))
		return
	}
	emitSecurityEvent(c, action, outcome, fields...)
}

func printEventLine(line string) {
	if line != "" {
		log.Print(line)
	}
}

// AuditLogEnabled reports whether the operator turned the audit stream on, for
// emitters that have no request context to pass to LogSecurityEvent.
func (handler *Handler) AuditLogEnabled() bool {
	return handler != nil && handler.auditLogEnabled
}

func emitSecurityEvent(c fiber.Ctx, action string, outcome string, fields ...SecurityEventField) {
	if c == nil {
		return
	}
	log.Print(formatSecurityEvent(c, action, outcome, fields...))
}

func formatSecurityEvent(c fiber.Ctx, action string, outcome string, fields ...SecurityEventField) string {
	extraFields := make([]SecurityEventField, 0, len(fields))
	for _, field := range fields {
		key := normalizeSecurityEventKey(field.Key)
		if key == "" {
			continue
		}
		extraFields = append(extraFields, SecurityEventField{
			Key:   key,
			Value: strings.TrimSpace(field.Value),
		})
	}
	sort.Slice(extraFields, func(left int, right int) bool {
		return extraFields[left].Key < extraFields[right].Key
	})

	parts := []string{
		fmt.Sprintf("action=%q", strings.TrimSpace(action)),
		fmt.Sprintf("outcome=%q", strings.TrimSpace(outcome)),
		fmt.Sprintf("method=%q", c.Method()),
		fmt.Sprintf("path=%q", SafeRequestLogPath(c)),
		fmt.Sprintf("format=%q", securityEventRequestFormat(c)),
	}

	if user, ok := currentUser(c); ok && user != nil {
		parts = append(parts,
			fmt.Sprintf("user_id=%q", strconv.FormatUint(uint64(user.ID), 10)),
			fmt.Sprintf("role=%q", strings.TrimSpace(user.Role)),
		)
	} else if field, ok := auditAccountRefField(c, action); ok {
		parts = append(parts, fmt.Sprintf("%s=%q", field.Key, field.Value))
	}

	for _, field := range extraFields {
		parts = append(parts, fmt.Sprintf("%s=%q", field.Key, field.Value))
	}

	return "security event: " + strings.Join(parts, " ")
}

func normalizeSecurityEventKey(key string) string {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return ""
	}
	return strings.ReplaceAll(normalized, " ", "_")
}

func securityEventRequestFormat(c fiber.Ctx) string {
	switch {
	case isHTMX(c):
		return "htmx"
	case acceptsJSON(c):
		return "json"
	default:
		return "html"
	}
}

func securityEventField(key string, value string) SecurityEventField {
	return SecurityEventField{Key: key, Value: value}
}

func (handler *Handler) logSecurityEvent(c fiber.Ctx, action string, outcome string, fields ...SecurityEventField) {
	handler.LogSecurityEvent(c, action, outcome, fields...)
}

func (handler *Handler) logSecurityError(c fiber.Ctx, action string, spec APIErrorSpec, fields ...SecurityEventField) {
	combined := make([]SecurityEventField, 0, len(fields)+1)
	combined = append(combined, fields...)
	if strings.TrimSpace(spec.Key) != "" {
		combined = append(combined, securityEventField("reason", spec.Key))
	}
	handler.logSecurityEvent(c, action, securityEventOutcomeForSpec(spec), combined...)
}

// The audit stream carries three domains, and they are deliberately distinct
// values rather than one value with a modifier, because they answer different
// incident questions. health_data selects the actions that CHANGED or DESTROYED
// an owner's tracked data; health_egress the ones that carried it OUT of the
// instance; account the ones that changed the account record without touching
// the cycle record. Widening health_data to cover egress would make the erasure
// question return every routine CSV download — the same loss of precision that
// keeps the display name in its own domain. A review that wants both health
// classes at once matches the shared `health_` prefix in one clause.
const (
	healthDataDomain   = "health_data"
	healthEgressDomain = "health_egress"
	accountDomain      = "account"
)

// auditDomainFields builds the domain (plus optional target) prefix every
// audited line carries. It is the single place any domain value is written, so
// a new surface cannot invent a second spelling of a field operators filter on.
// WHICH domain a call site may pass is not decided here but one level up, by
// the typed kinds below — the compiler is what keeps a display-name change out
// of the health-data stream, not this function.
func auditDomainFields(domain string, target string, extra ...SecurityEventField) []SecurityEventField {
	fields := make([]SecurityEventField, 0, len(extra)+2)
	fields = append(fields, securityEventField("domain", domain))
	if normalizedTarget := strings.TrimSpace(target); normalizedTarget != "" {
		fields = append(fields, securityEventField("target", normalizedTarget))
	}
	return append(fields, extra...)
}

func (handler *Handler) logAuditDomainEvent(c fiber.Ctx, domain string, action string, outcome string, target string, extra ...SecurityEventField) {
	handler.logSecurityEvent(c, action, outcome, auditDomainFields(domain, target, extra...)...)
}

func (handler *Handler) logAuditDomainError(c fiber.Ctx, domain string, action string, spec APIErrorSpec, target string, extra ...SecurityEventField) {
	handler.logSecurityError(c, action, spec, auditDomainFields(domain, target, extra...)...)
}

func (handler *Handler) logHealthDataMutation(c fiber.Ctx, action string, outcome string, target string, extra ...SecurityEventField) {
	handler.logAuditDomainEvent(c, healthDataDomain, action, outcome, target, extra...)
}

func (handler *Handler) logHealthDataMutationError(c fiber.Ctx, action string, spec APIErrorSpec, target string, extra ...SecurityEventField) {
	handler.logAuditDomainError(c, healthDataDomain, action, spec, target, extra...)
}

// healthMutationKind names one audited health-data mutation: the security
// event action plus its target field. Handlers declare kinds as file-level
// declarations and pass them to the helpers below, so a re-typed string
// literal cannot silently mis-tag an audit line (the compiler has no
// opinion on "health.symptom_craete"). A mutation that changes the account
// record without touching the cycle record declares an accountMutationKind
// instead; see that type for why the two are not one type with a domain field.
type healthMutationKind struct {
	action string
	target string
}

// accountMutationKind names an audited mutation of the ACCOUNT record that does
// not touch the owner's health data. It is a separate type from
// healthMutationKind rather than a domain field on it, so the compiler — not a
// reviewer — is what keeps a display-name change out of the health-data stream:
// `domain="health_data"` is the filter an incident review uses to select the
// actions that changed the cycle record, and a mechanism that stamps it on
// whatever it is handed answers that question with a yes it did not earn.
type accountMutationKind struct {
	action string
	target string
}

func (handler *Handler) logAccountMutationSuccess(c fiber.Ctx, kind accountMutationKind, extra ...SecurityEventField) {
	handler.logAuditDomainEvent(c, accountDomain, kind.action, "success", kind.target, extra...)
}

func (handler *Handler) logAccountMutationError(c fiber.Ctx, kind accountMutationKind, spec APIErrorSpec, extra ...SecurityEventField) {
	handler.logAuditDomainError(c, accountDomain, kind.action, spec, kind.target, extra...)
}

// failAccountMutation is the account-domain twin of failMutation: log the
// denied/failed audit event and respond with the mapped error.
func (handler *Handler) failAccountMutation(c fiber.Ctx, kind accountMutationKind, spec APIErrorSpec) error {
	handler.logAccountMutationError(c, kind, spec)
	return handler.respondMappedError(c, spec)
}

// The success/error helpers of both domains take the extra fields a specific
// handler wants to add (the restore's counts), so a handler that needs one is
// not pushed off the typed path and into assembling `domain` by hand — which is
// how the JSON restore came to be the one health-data line outside this file.
// The account pair carries the same variadic tail although nothing passes one
// today: the drift starts with the first handler that has a count to report.
func (handler *Handler) logMutationSuccess(c fiber.Ctx, kind healthMutationKind, extra ...SecurityEventField) {
	handler.logHealthDataMutation(c, kind.action, "success", kind.target, extra...)
}

func (handler *Handler) logMutationError(c fiber.Ctx, kind healthMutationKind, spec APIErrorSpec, extra ...SecurityEventField) {
	handler.logHealthDataMutationError(c, kind.action, spec, kind.target, extra...)
}

// failMutation is the common tail of mutation handlers: log the
// denied/failed audit event and respond with the mapped error. extra carries
// any fields a specific refusal needs the log line to keep beyond the mapped
// spec's key — e.g. the settings re-auth call sites' reauth_cause (WEB-54).
func (handler *Handler) failMutation(c fiber.Ctx, kind healthMutationKind, spec APIErrorSpec, extra ...SecurityEventField) error {
	handler.logMutationError(c, kind, spec, extra...)
	return handler.respondMappedError(c, spec)
}

// healthEgressKind names one audited health-data egress: an action that carries
// an owner's health data out of the instance, or that hands a person a secret
// granting standing access to it. It is the read-side counterpart of
// healthMutationKind and follows the same rule — declared once per handler file
// so no event-name or target literal is left at a call site.
//
// A kind may also carry one constant detail field (the export format). That
// detail belongs to the kind rather than to each call site: written out by hand
// it was present on five branches of the CSV handler and absent from the two in
// the shared prologue, so a rejected export could not be attributed to a format.
type healthEgressKind struct {
	action string
	target string
	detail SecurityEventField
}

func (kind healthEgressKind) detailFields() []SecurityEventField {
	if strings.TrimSpace(kind.detail.Key) == "" {
		return nil
	}
	return []SecurityEventField{kind.detail}
}

func (handler *Handler) logEgressSuccess(c fiber.Ctx, kind healthEgressKind) {
	handler.logAuditDomainEvent(c, healthEgressDomain, kind.action, "success", kind.target, kind.detailFields()...)
}

func (handler *Handler) logEgressError(c fiber.Ctx, kind healthEgressKind, spec APIErrorSpec) {
	handler.logAuditDomainError(c, healthEgressDomain, kind.action, spec, kind.target, kind.detailFields()...)
}

// logEgressDenied audits an egress refused before it produced anything, where
// the refusal is answered by the surface's own redirect rather than a mapped
// error — so there is no APIErrorSpec for logEgressError to read the outcome and
// the reason from. The value stays the one the spec-driven path already emits
// for a 4xx, so no operator filter has to learn anything new.
func (handler *Handler) logEgressDenied(c fiber.Ctx, kind healthEgressKind, reason string) {
	handler.logEgressOutcome(c, kind, "denied", reason)
}

// logEgressFailure is the server-fault sibling of logEgressDenied: the same
// audited egress, not produced because THIS side could not produce it. The two
// exist separately because securityEventOutcomeForSpec draws exactly that line by
// status, and a redirect-answered refusal has no status to draw it from — so
// without the split a database outage would read as a burst of refused replays,
// and an operator watching for failures would have to read reasons to find them.
func (handler *Handler) logEgressFailure(c fiber.Ctx, kind healthEgressKind, reason string) {
	handler.logEgressOutcome(c, kind, "failure", reason)
}

func (handler *Handler) logEgressOutcome(c fiber.Ctx, kind healthEgressKind, outcome string, reason string) {
	fields := append(kind.detailFields(), securityEventField("reason", reason))
	handler.logAuditDomainEvent(c, healthEgressDomain, kind.action, outcome, kind.target, fields...)
}

// egressEnd returns the audit of a download sent in parts, to be called with how
// it ended (sendInParts). The request is gone by then, so every line it may need
// is written now.
func (handler *Handler) egressEnd(c fiber.Ctx, kind healthEgressKind) func(error) {
	line := func(outcome string, extra ...SecurityEventField) string {
		if !handler.auditLogEnabled {
			return accountEventLine(kind.action, outcome, extra...)
		}
		fields := append(kind.detailFields(), extra...)
		return formatSecurityEvent(c, kind.action, outcome, auditDomainFields(healthEgressDomain, kind.target, fields...)...)
	}
	sent := line("success")
	signedOut := line("denied", securityEventField("reason", "session ended during download"))
	clientLeft := line("failure", securityEventField("reason", "client did not read to the end"))
	failed := line("failure", securityEventField("reason", "download broken off"))
	return func(err error) {
		switch {
		case err == nil:
			printEventLine(sent)
		case errors.Is(err, errAnswerSessionEnded):
			printEventLine(signedOut)
		case errors.Is(err, errAnswerClientLeft):
			printEventLine(clientLeft)
		default:
			printEventLine(failed)
		}
	}
}

// failEgress is the common tail of egress handlers: log the denied/failed audit
// event and respond with the mapped error.
func (handler *Handler) failEgress(c fiber.Ctx, kind healthEgressKind, spec APIErrorSpec) error {
	handler.logEgressError(c, kind, spec)
	return handler.respondMappedError(c, spec)
}

func securityEventOutcomeForSpec(spec APIErrorSpec) string {
	if spec.Status >= fiber.StatusInternalServerError {
		return "failure"
	}
	return "denied"
}
