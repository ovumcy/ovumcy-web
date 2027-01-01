package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// notifyUsage is the single usage string for the notify command, returned for
// every argument error so the contract is stable and testable.
const notifyUsage = "usage: ovumcy notify [--dry-run] [--show-health-details] [--fail-on-delivery-error]"

// notifyOptions holds the parsed notify flags.
type notifyOptions struct {
	// dryRun computes and prints what WOULD be sent, making no outbound request
	// and writing no watermark.
	dryRun bool
	// showHealthDetails opts the dry-run preview into the per-reminder health
	// specifics (reminder type + estimated date). Off by default: those specifics
	// describe an identified owner's predicted cycle, so an operator has to ask
	// for them consciously rather than capture them by accident in a log or a
	// cron mailer. It has no effect outside --dry-run — a delivery pass produces
	// no preview at all.
	showHealthDetails bool
	// failOnDeliveryError makes the command exit non-zero when any individual
	// delivery failed or an owner's stored data could not be read, even though the
	// pass itself completed. An unconfirmed delivery does not count. Off by
	// default: a single unreachable owner endpoint is an expected transient, not a pass
	// failure.
	failOnDeliveryError bool
}

// notifyServiceRunner is the narrow behavior the command needs from the notify
// service, so the command can be tested with a stub that never opens a DB or a
// socket.
type notifyServiceRunner interface {
	RunOnce(ctx context.Context, now time.Time, location *time.Location, dryRun bool) (services.NotifyReport, error)
}

// RunNotifyCommand is the operator entry point for `ovumcy notify`: a
// request-free pass that delivers any due webhook reminders (issue #124). It is
// local-only, mirroring the users/healthcheck subcommands. It resolves its
// collaborators (DB, decrypt key, i18n disclaimer, egress gate) from the same
// configuration the web binary uses and delegates to runNotifyCommand.
//
// secretKey decrypts each owner's stored webhook URL; defaultLanguage localizes
// the mandatory disclaimer; location is the server timezone fallback for owners
// with no persisted zone; blockPrivateAddresses is the off-by-default egress
// gate; fenceOptOut is CALENDAR_FEED_FENCE_OPTOUT, parsed as strictly as the
// server parses it.
func RunNotifyCommand(
	databaseConfig db.Config,
	secretKey string,
	defaultLanguage string,
	location *time.Location,
	blockPrivateAddresses bool,
	urlPolicy services.WebhookURLPolicy,
	fenceOptOut bool,
	args []string,
	previousSecretKey ...PreviousSecretKey,
) error {
	return runNotifyOperatorCommand(databaseConfig, calendarFeedFencePath(), secretKey, defaultLanguage, location, blockPrivateAddresses, urlPolicy, fenceOptOut, args, os.Stdout, previousSecretKey...)
}

// runNotifyOperatorCommand is RunNotifyCommand with its fence path and output
// stream injected, so a test can drive a restored database and read what the
// command printed without touching the environment or the real stdout.
func runNotifyOperatorCommand(
	databaseConfig db.Config,
	fencePath string,
	secretKey string,
	defaultLanguage string,
	location *time.Location,
	blockPrivateAddresses bool,
	urlPolicy services.WebhookURLPolicy,
	fenceOptOut bool,
	args []string,
	output io.Writer,
	previousSecretKey ...PreviousSecretKey,
) error {
	opts, err := parseNotifyArgs(args)
	if err != nil {
		return err
	}

	i18nManager, err := i18n.NewManager(defaultLanguage)
	if err != nil {
		return fmt.Errorf("i18n init failed: %w", err)
	}

	repositories, fence, closeDatabase, err := openOperatorRepositories(databaseConfig, fencePath)
	if err != nil {
		return err
	}
	defer closeDatabase()

	ctx, cancel := bootstrap.PassContext()
	defer cancel()
	if err := confirmNotifyFenceContinuity(ctx, fencePath, fence, fenceOptOut, output); err != nil {
		return err
	}

	service := bootstrap.BuildNotifyService(repositories, []byte(secretKey), previousKeyBytes(previousSecretKey), i18nManager, blockPrivateAddresses, urlPolicy)
	if opts.dryRun {
		// A dry run sends nothing and writes no watermark, so it leaves no row.
		return runNotifyCommand(service, opts, time.Now(), location, output)
	}

	recorder := &notifyReportRecorder{inner: service}
	runErr := runNotifyCommand(recorder, opts, time.Now(), location, output)
	return recordNotifyPass(repositories.OperatorActions, opts, recorder, runErr)
}

// recordNotifyPass journals a delivery pass. A scheduled pass that found nothing
// due changes nothing: recording it would put one row per cron tick in the
// journal and bury the actions an operator took by hand. A pass that delivered
// or failed something, could not read an owner's data, or failed as a whole, is
// recorded; so is one with an unconfirmed delivery, since a request left.
func recordNotifyPass(repo *db.OperatorActionRepository, opts notifyOptions, recorder *notifyReportRecorder, runErr error) error {
	report := recorder.report
	unreadable := len(report.OwnerIDsUnreadable) > 0
	if runErr == nil && report.Sent == 0 && report.Failed == 0 && report.Unconfirmed == 0 && !unreadable {
		return nil
	}
	action := operatorAction{
		command: "notify",
		flags:   operatorFlagNames(operatorFlag{name: "--fail-on-delivery-error", set: opts.failOnDeliveryError}),
	}
	outcome := models.OperatorActionOutcomeOK
	if recorder.passFailed || report.Failed > 0 || unreadable {
		outcome = models.OperatorActionOutcomeFailed
	}
	return joinJournalError(runErr, recordOperatorAction(repo, action, 0, outcome))
}

// notifyReportRecorder keeps what a notify pass reported, so the journal can
// tell a pass that delivered something from one that found nothing due.
type notifyReportRecorder struct {
	inner      notifyServiceRunner
	report     services.NotifyReport
	passFailed bool
}

func (recorder *notifyReportRecorder) RunOnce(ctx context.Context, now time.Time, location *time.Location, dryRun bool) (services.NotifyReport, error) {
	report, err := recorder.inner.RunOnce(ctx, now, location, dryRun)
	recorder.report = report
	recorder.passFailed = err != nil
	return report, err
}

// runNotifyCommand runs one notify pass and prints a secret-free report. now and
// location are injected so tests drive the decision deterministically. It exits
// (returns nil) when the pass completes even with zero due reminders; it returns
// an error only on a pass-level failure (DB/config) or — when
// --fail-on-delivery-error is set — when at least one delivery failed or one
// owner's stored data could not be read.
func runNotifyCommand(
	service notifyServiceRunner,
	opts notifyOptions,
	now time.Time,
	location *time.Location,
	output io.Writer,
) error {
	if output == nil {
		output = os.Stdout
	}

	report, err := service.RunOnce(context.Background(), now, location, opts.dryRun)
	if err != nil {
		return fmt.Errorf("notify pass failed: %w", err)
	}

	printNotifyReport(output, report, opts.showHealthDetails)

	if unreadable := len(report.OwnerIDsUnreadable); opts.failOnDeliveryError && (report.Failed > 0 || unreadable > 0) {
		return fmt.Errorf("webhook deliveries failed: %d, owners whose data could not be read: %d", report.Failed, unreadable)
	}
	return nil
}

// printNotifyReport writes the aggregate counts. By default it prints ONLY
// counts, owner ids, and destination hosts — never a URL, token, reminder type,
// estimated date, or payload — so the default notify output is safe in an
// operator log or install script.
//
// showHealthDetails opts the dry-run preview into the per-reminder specifics
// (type + estimated date). Those ARE health data about an identified owner, so
// that output belongs in the same protection class as the database, never a
// shared log or a cron mailer.
func printNotifyReport(output io.Writer, report services.NotifyReport, showHealthDetails bool) {
	mode := "delivery"
	if report.DryRun {
		mode = "dry-run (no request sent, no watermark written)"
	}
	_, _ = fmt.Fprintf(output, "Webhook notify pass complete (%s).\n", mode)
	_, _ = fmt.Fprintf(output, "  owners scanned:     %d\n", report.OwnersScanned)
	_, _ = fmt.Fprintf(output, "  reminders due:      %d\n", report.Due)
	_, _ = fmt.Fprintf(output, "  delivered:          %d\n", report.Sent)
	_, _ = fmt.Fprintf(output, "  skipped (already sent): %d\n", report.SkippedIdempotent)
	_, _ = fmt.Fprintf(output, "  failed:             %d\n", report.Failed)
	_, _ = fmt.Fprintf(output, "  not confirmed (no answer, not sent again): %d\n", report.Unconfirmed)
	_, _ = fmt.Fprintf(output, "  withheld (disclaimer blank): %d\n", report.WithheldDisclaimer)
	_, _ = fmt.Fprintf(output, "  left for the next pass (slow address): %d\n", report.Postponed)
	if len(report.OwnerIDsFailed) > 0 {
		_, _ = fmt.Fprintf(output, "  owners with failures: %s\n", formatOwnerIDs(report.OwnerIDsFailed))
	}
	if len(report.OwnerIDsUnreadable) > 0 {
		_, _ = fmt.Fprintf(output, "  owners whose data could not be read: %s\n", formatOwnerIDs(report.OwnerIDsUnreadable))
	}

	// On a dry run, print what WOULD be sent. The destination is a HOST at most
	// (never the URL or token) in either form.
	if report.DryRun && len(report.DryRunPreview) > 0 {
		printNotifyDryRunPreview(output, report.DryRunPreview, showHealthDetails)
	}
}

// printNotifyDryRunPreview renders the "would send" block of a dry run.
//
// By default it prints one line per owner endpoint: how many reminders would go
// out and to which HOST — enough to verify a schedule or a fresh deployment
// (which owners are armed, how many reminders are pending, where they point)
// without recording what any owner's cycle is predicted to do. With
// showHealthDetails the operator has explicitly asked for the specifics and gets
// one line per reminder, carrying its type and estimated date. Neither form ever
// prints the URL, its path or query, or a token.
func printNotifyDryRunPreview(output io.Writer, preview []services.NotifyPreviewLine, showHealthDetails bool) {
	if showHealthDetails {
		_, _ = fmt.Fprintln(output, "  would send (health details shown on request):")
		for _, line := range preview {
			_, _ = fmt.Fprintf(output, "    owner %d: %s on %s -> host %s\n", line.OwnerID, line.Type, line.EventDate, services.WebhookHostInALine(line.Host))
		}
		return
	}

	_, _ = fmt.Fprintln(output, "  would send:")
	for _, entry := range summarizeNotifyPreview(preview) {
		_, _ = fmt.Fprintf(output, "    owner %d: %d due -> host %s\n", entry.ownerID, entry.count, services.WebhookHostInALine(entry.host))
	}
	_, _ = fmt.Fprintln(output, "  (reminder types and estimated dates omitted; pass --show-health-details to include them)")
}

// notifyPreviewSummary is one aggregated dry-run preview row: how many reminders
// would reach one owner's destination host, carrying no per-reminder specific.
type notifyPreviewSummary struct {
	ownerID uint
	host    string
	count   int
}

// summarizeNotifyPreview collapses the per-reminder preview into one row per
// owner endpoint, preserving first-seen order so the output is deterministic. It
// deliberately drops the reminder type and the estimated date — the two health
// specifics — keeping only what the default preview is allowed to state.
func summarizeNotifyPreview(preview []services.NotifyPreviewLine) []notifyPreviewSummary {
	type endpoint struct {
		ownerID uint
		host    string
	}

	summaries := make([]notifyPreviewSummary, 0, len(preview))
	positions := make(map[endpoint]int, len(preview))
	for _, line := range preview {
		key := endpoint{ownerID: line.OwnerID, host: line.Host}
		if position, seen := positions[key]; seen {
			summaries[position].count++
			continue
		}
		positions[key] = len(summaries)
		summaries = append(summaries, notifyPreviewSummary{ownerID: line.OwnerID, host: line.Host, count: 1})
	}
	return summaries
}

// formatOwnerIDs renders a list of owner ids for the report (ids are not
// secrets). Comma-separated, in the order encountered.
func formatOwnerIDs(ids []uint) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("%d", id))
	}
	return strings.Join(parts, ", ")
}

// parseNotifyArgs parses the notify flags, returning notifyUsage on any unknown
// argument or positional. The command takes no positional arguments.
func parseNotifyArgs(args []string) (notifyOptions, error) {
	opts := notifyOptions{}
	for _, arg := range args {
		value := strings.TrimSpace(arg)
		switch value {
		case "":
			continue
		case "--dry-run":
			opts.dryRun = true
		case "--show-health-details":
			opts.showHealthDetails = true
		case "--fail-on-delivery-error":
			opts.failOnDeliveryError = true
		default:
			return notifyOptions{}, errors.New(notifyUsage)
		}
	}
	return opts, nil
}
