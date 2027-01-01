package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// webhookURLEnv is the environment variable the operator may use to supply the
// webhook endpoint out-of-band. The endpoint is a SECRET (it can embed an
// ntfy/Gotify token), so it must never be passed as an argv argument — argv
// leaks into shell history, `ps`, and process listings. It is read either from
// this env var, only when --url-env names it as the source, or interactively
// from stdin (--url-stdin) — and it is never printed back, only its host.
const webhookURLEnv = "OVUMCY_WEBHOOK_URL"

// webhookUsage is the single usage string returned for every argument error so
// the contract is stable and testable. It is a single line without trailing
// punctuation (staticcheck ST1005), mirroring notifyUsage. The endpoint URL is
// a secret and is NEVER an argv argument: it is supplied via the
// OVUMCY_WEBHOOK_URL environment variable with --url-env, or --url-stdin (see
// the flag reference in the RunWebhookCommand doc comment).
const webhookUsage = "usage: ovumcy webhook <show|set> <email> " +
	"[--enabled=<bool>] [--notify-period=<bool>] [--notify-ovulation=<bool>] " +
	"[--reminder-lead-days=<0-14>] [--url-env | --url-stdin | --clear-url] [--dry-run] " +
	"(URL via " + webhookURLEnv + " with --url-env, or --url-stdin, never argv)"

// webhookSetOptions holds the parsed `webhook set` flags. The tri-state pointer
// fields distinguish "flag not given" (nil, leave as-is) from an explicit
// true/false, so a single flag changes exactly one setting.
type webhookSetOptions struct {
	email            string
	enabled          *bool
	notifyPeriod     *bool
	notifyOvulation  *bool
	reminderLeadDays *int
	readURLFromStdin bool
	readURLFromEnv   bool
	clearURL         bool
	dryRun           bool
}

// RunWebhookCommand is the operator entry point for `ovumcy webhook`: a
// local-only command to configure an owner's webhook notification settings
// (issue #124), mirroring the users/notify subcommands. It resolves the DB and
// the decrypt/encrypt secretKey from the same configuration the web binary uses
// (the caller passes them, exactly like RunNotifyCommand) and delegates to
// runWebhookCommand with real stdin/stdout.
//
// Subcommands:
//
//	show <email>   print status: configured/not + the destination HOST only
//	               (never the full URL, path, query, or token) and the toggles.
//	set  <email>   configure settings. Flags:
//	                 --enabled=<true|false>          master delivery switch
//	                 --notify-period=<true|false>    upcoming-period reminders
//	                 --notify-ovulation=<true|false> upcoming-ovulation reminders
//	                 --reminder-lead-days=<0-14>     shared lead window (clamped)
//	                 --url-env                       read the endpoint from OVUMCY_WEBHOOK_URL
//	                 --url-stdin                     read the endpoint from stdin
//	                 --clear-url                     remove any stored endpoint (and
//	                                                 turn delivery off unless --enabled is given)
//	                 --dry-run                       validate + print, write nothing
//
// SECURITY: the endpoint URL is a secret (it can embed an ntfy/Gotify token) and
// is NEVER accepted as an argv argument (argv leaks into shell history, `ps`, and
// process listings). Supply it out-of-band via the OVUMCY_WEBHOOK_URL environment
// variable named by --url-env, or interactively via --url-stdin (a no-echo
// prompt on a TTY, or the first line of a piped stdin). The variable is read
// only when --url-env asks for it, so an ambient export can never quietly decide
// which endpoint an owner's reminders are armed against. The URL is never echoed
// back — only its host.
func RunWebhookCommand(databaseConfig db.Config, secretKey string, urlPolicy services.WebhookURLPolicy, args []string, previousSecretKey ...PreviousSecretKey) error {
	return runWebhookCommand(databaseConfig, secretKey, urlPolicy, args, os.Stdin, os.Stdout, previousSecretKey...)
}

func runWebhookCommand(databaseConfig db.Config, secretKey string, urlPolicy services.WebhookURLPolicy, args []string, input io.Reader, output io.Writer, previousSecretKey ...PreviousSecretKey) error {
	return runWebhookCommandWithFence(databaseConfig, secretKey, calendarFeedFencePath(), urlPolicy, args, input, output, previousSecretKey...)
}

// runWebhookCommandWithFence parses and dispatches the webhook subcommand.
// input/output are injected so tests drive the flow with buffers (no real
// terminal), and fencePath so they need no process-wide environment. It
// validates arguments before opening the DB so a bad invocation never touches
// persistence.
func runWebhookCommandWithFence(databaseConfig db.Config, secretKey string, fencePath string, urlPolicy services.WebhookURLPolicy, args []string, input io.Reader, output io.Writer, previousSecretKey ...PreviousSecretKey) error {
	if len(args) == 0 {
		return errors.New(webhookUsage)
	}

	subcommand := strings.ToLower(strings.TrimSpace(args[0]))
	switch subcommand {
	case "show":
		email, err := parseWebhookShowArgs(args[1:])
		if err != nil {
			return err
		}
		service, _, cleanup, err := openWebhookCLIService(databaseConfig, secretKey, fencePath, urlPolicy, previousSecretKey...)
		if err != nil {
			return err
		}
		defer cleanup()
		return runWebhookShow(service, email, output)
	case "set":
		opts, err := parseWebhookSetArgs(args[1:])
		if err != nil {
			return err
		}
		// Resolve the endpoint URL (a secret) BEFORE opening the DB so an
		// interactive prompt is not wedged between DB-open and close, and so a
		// missing-secret error surfaces without side effects.
		patch, err := buildWebhookPatch(opts, input)
		if err != nil {
			return err
		}
		handle, err := openWebhookCLIHandle(databaseConfig, secretKey, fencePath, urlPolicy, previousSecretKey...)
		if err != nil {
			return err
		}
		defer handle.cleanup()
		run := func() error {
			return runWebhookSet(handle.service, fencePath, handle.fence, opts, patch, output)
		}
		if opts.dryRun {
			// A dry run writes nothing, so it leaves no journal row either.
			return run()
		}
		return runJournaled(handle.journal, webhookSetJournalAction(handle.users, opts), run)
	default:
		return errors.New(webhookUsage)
	}
}

// openWebhookCLIService opens the database and assembles the CLI webhook
// settings orchestration from the same repositories and secret the web path
// uses (services.NewWebhookSettingsService, mirroring bootstrap.BuildNotifyService's
// settings half). It returns the fence its repositories were built with — `set`
// confirms against that same fence before it writes — and a cleanup that
// closes the DB handle.
func openWebhookCLIService(databaseConfig db.Config, secretKey string, fencePath string, urlPolicy services.WebhookURLPolicy, previousSecretKey ...PreviousSecretKey) (*services.WebhookSettingsCLIService, *services.CalendarFeedRestoreFence, func(), error) {
	handle, err := openWebhookCLIHandle(databaseConfig, secretKey, fencePath, urlPolicy, previousSecretKey...)
	if err != nil {
		return nil, nil, nil, err
	}
	return handle.service, handle.fence, handle.cleanup, nil
}

// webhookCLIHandle is what an opened `webhook` command works with: the settings
// service, the fence it confirms against, the journal it records into, and the
// account lookup the journal row's target comes from.
type webhookCLIHandle struct {
	service *services.WebhookSettingsCLIService
	fence   *services.CalendarFeedRestoreFence
	journal *db.OperatorActionRepository
	users   *services.OperatorUserService
	cleanup func()
}

func openWebhookCLIHandle(databaseConfig db.Config, secretKey string, fencePath string, urlPolicy services.WebhookURLPolicy, previousSecretKey ...PreviousSecretKey) (webhookCLIHandle, error) {
	repositories, fence, closeDatabase, err := openOperatorRepositories(databaseConfig, fencePath)
	if err != nil {
		return webhookCLIHandle{}, err
	}
	settingsService := services.NewWebhookSettingsService(repositories.Users, []byte(secretKey)).WithPreviousSecretKey(previousKeyBytes(previousSecretKey)).WithURLPolicy(urlPolicy)
	return webhookCLIHandle{
		service: services.NewWebhookSettingsCLIService(repositories.Users, settingsService),
		fence:   fence,
		journal: repositories.OperatorActions,
		users:   services.NewOperatorUserService(repositories.Users, services.NewAuthService(repositories.Users)),
		cleanup: closeDatabase,
	}, nil
}

// webhookSetJournalAction names the options a `webhook set` ran with, never a
// value: the endpoint is a secret and the address is the account's login.
func webhookSetJournalAction(users *services.OperatorUserService, opts webhookSetOptions) operatorAction {
	return operatorAction{
		command: "webhook set",
		flags: operatorFlagNames(
			operatorFlag{name: "--enabled", set: opts.enabled != nil},
			operatorFlag{name: "--notify-period", set: opts.notifyPeriod != nil},
			operatorFlag{name: "--notify-ovulation", set: opts.notifyOvulation != nil},
			operatorFlag{name: "--reminder-lead-days", set: opts.reminderLeadDays != nil},
			operatorFlag{name: "--url-env", set: opts.readURLFromEnv},
			operatorFlag{name: "--url-stdin", set: opts.readURLFromStdin},
			operatorFlag{name: "--clear-url", set: opts.clearURL},
		),
		targetBefore: operatorTargetByHandle(users, 0, services.NormalizeAuthEmail(opts.email)),
		accounts:     users,
	}
}

// runWebhookShow prints the owner's webhook status: configured/not and the
// destination HOST only — never the full URL, path, query, or token.
func runWebhookShow(service *services.WebhookSettingsCLIService, email string, output io.Writer) error {
	view, err := service.ResolveWebhookSettings(context.Background(), email)
	if err != nil {
		return mapWebhookError(err, email)
	}
	if output == nil {
		output = os.Stdout
	}
	printWebhookStatus(output, email, view)
	return nil
}

// runWebhookSet applies the parsed patch (merged onto the current settings by
// the service) and prints a REDACTED confirmation — enabled state, toggles,
// lead days, and host only. On --dry-run nothing is written.
//
// A real write passes confirmOperatorFeedRevocation first (WEB-414). Every save
// advances the webhook revocation epoch and can withdraw an endpoint —
// disabled, cleared, replaced, a reminder kind turned off — and one recorded
// only in the database is handed back to `ovumcy notify` by a restore of an
// earlier backup. The repository's own Advance records nothing when this shell
// has no fence path, so this process confirms and advances the server's fence
// or refuses, as `users delete` and a forced `reset-password` do. The preview
// runs first so an invalid patch or an unknown owner is refused before the
// fence moves.
func runWebhookSet(service *services.WebhookSettingsCLIService, fencePath string, fence *services.CalendarFeedRestoreFence, opts webhookSetOptions, patch services.WebhookSettingsPatch, output io.Writer) error {
	if output == nil {
		output = os.Stdout
	}
	ctx := context.Background()
	view, err := service.PreviewWebhookSettings(ctx, opts.email, patch)
	if err != nil {
		return mapWebhookError(err, opts.email)
	}
	if opts.dryRun {
		_, _ = fmt.Fprintf(output, "[dry-run] no changes written. Would set webhook for %s:\n", opts.email)
		printWebhookStatus(output, "", view)
		return nil
	}

	if err := confirmOperatorFeedRevocation(ctx, fencePath, fence, output); err != nil {
		return err
	}
	view, err = service.ApplyWebhookSettings(ctx, opts.email, patch, false)
	if err != nil {
		return operatorFeedRevocationCommitted(fencePath, err, func(err error) error { return mapWebhookError(err, opts.email) })
	}
	_, _ = fmt.Fprintf(output, "webhook configured for %s:\n", opts.email)
	printWebhookStatus(output, "", view)
	return nil
}

// printWebhookStatus writes the safe status view. It prints ONLY the toggle
// state, the lead window, and the destination HOST — never the URL/token — so
// the output is safe in an operator log or install script. When email is
// non-empty it is included as a leading line (the show path); the set path
// prints its own header first and passes an empty email here.
func printWebhookStatus(output io.Writer, email string, view services.WebhookSettingsView) {
	if strings.TrimSpace(email) != "" {
		_, _ = fmt.Fprintf(output, "webhook status for %s:\n", email)
	}
	_, _ = fmt.Fprintf(output, "  enabled:          %t\n", view.Enabled)
	_, _ = fmt.Fprintf(output, "  endpoint:         %s\n", webhookEndpointStatus(view))
	_, _ = fmt.Fprintf(output, "  notify period:    %t\n", view.NotifyPeriod)
	_, _ = fmt.Fprintf(output, "  notify ovulation: %t\n", view.NotifyOvulation)
	_, _ = fmt.Fprintf(output, "  reminder lead days: %d\n", view.ReminderLeadDays)
}

// webhookEndpointStatus renders the endpoint line with the HOST ONLY, never the
// full URL or token. It answers the three situations the row admits separately:
// nothing stored, something stored this instance cannot open, and an endpoint it
// can. The middle one used to be unreachable here because the resolve path
// failed before printing anything, which hid the only row an operator has to act
// on.
func webhookEndpointStatus(view services.WebhookSettingsView) string {
	switch view.Readability {
	case services.WebhookURLAbsent:
		return "not configured"
	case services.WebhookURLUnreadable:
		return "stored, unreadable by this instance (SECRET_KEY changed?): set a new endpoint or clear it"
	}
	host := strings.TrimSpace(view.Host)
	// codecov:ignore:start -- not reachable from a save: ValidateWebhookURL
	// requires a host, so a row written by this application always yields one. A
	// restored or hand-edited row can still carry a hostless value, and this
	// reports it without leaking rather than printing an empty host.
	if host == "" {
		return "configured, no host"
	}
	// codecov:ignore:end
	return fmt.Sprintf("configured (host %s)", services.WebhookHostInALine(host))
}

// buildWebhookPatch turns the parsed set options into a service patch, reading
// the endpoint URL securely when the operator is setting one. The URL is read
// from the OVUMCY_WEBHOOK_URL env var (--url-env) or from stdin (--url-stdin) —
// NEVER argv. parseWebhookSetArgs has already refused more than one of
// --url-env, --url-stdin and --clear-url.
//
// The variable is read only under --url-env. An ambient OVUMCY_WEBHOOK_URL (an
// operator profile, a prior invocation, a compose env_file inherited by `docker
// compose run`) is otherwise ignored: a flag-only edit keeps the stored endpoint
// rather than re-pointing an owner's reminders at whatever the shell exported.
func buildWebhookPatch(opts webhookSetOptions, input io.Reader) (services.WebhookSettingsPatch, error) {
	patch := services.WebhookSettingsPatch{
		Enabled:          opts.enabled,
		NotifyPeriod:     opts.notifyPeriod,
		NotifyOvulation:  opts.notifyOvulation,
		ReminderLeadDays: opts.reminderLeadDays,
	}

	if opts.clearURL {
		patch.ClearURL()
		return patch, nil
	}

	if opts.readURLFromEnv {
		envURL := strings.TrimSpace(os.Getenv(webhookURLEnv))
		if envURL == "" {
			return services.WebhookSettingsPatch{}, fmt.Errorf("--url-env given but %s is empty", webhookURLEnv)
		}
		patch.SetURL(envURL)
		return patch, nil
	}

	if opts.readURLFromStdin {
		rawURL, err := readWebhookURL(input)
		if err != nil {
			return services.WebhookSettingsPatch{}, err
		}
		patch.SetURL(string(rawURL))
		return patch, nil
	}

	// No URL source given: keep any existing endpoint (a flag-only edit). If the
	// operator is enabling delivery without a stored endpoint, the reused
	// SaveWebhookSettings path rejects it with ErrWebhookURLInvalid.
	return patch, nil
}

// readWebhookURL obtains the endpoint URL without exposing it in argv or the
// environment listing. On an interactive terminal it prompts with echo disabled
// (reusing the reset-password no-echo terminal read); when stdin is piped or
// redirected it reads the URL as the first line of stdin. It mirrors
// readCreatePassword's TTY-vs-pipe branch. The value is a secret and is never
// echoed.
func readWebhookURL(input io.Reader) ([]byte, error) {
	// codecov:ignore:start -- interactive TTY prompt; the terminal branch needs a real terminal and is exercised only interactively (mirrors readCreatePassword in users.go)
	if file, ok := input.(*os.File); ok && stdinIsTerminal(file) {
		raw, err := readPasswordFromTerminal("Enter webhook URL (input hidden): ")
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return nil, errors.New("webhook url is required")
		}
		return []byte(trimmed), nil
	}
	// codecov:ignore:end
	return readWebhookURLLine(input)
}

// readWebhookURLLine reads the endpoint URL as the first line of a piped stdin.
// It never echoes the value.
func readWebhookURLLine(input io.Reader) ([]byte, error) {
	line, err := readFirstLine(input)
	if errors.Is(err, errStdinRequired) {
		return nil, errors.New("webhook url is required")
	}
	if err != nil {
		return nil, fmt.Errorf("read webhook url: %w", err)
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, errors.New("webhook url is required")
	}
	return []byte(line), nil
}

// parseWebhookShowArgs parses `webhook show <email>`.
func parseWebhookShowArgs(args []string) (string, error) {
	email := ""
	for _, arg := range args {
		value := strings.TrimSpace(arg)
		switch {
		case value == "":
			continue
		case strings.HasPrefix(value, "--"):
			return "", errors.New(webhookUsage)
		default:
			if email != "" {
				return "", errors.New(webhookUsage)
			}
			email = value
		}
	}
	if email == "" {
		return "", errors.New(webhookUsage)
	}
	return email, nil
}

// parseWebhookSetArgs parses `webhook set <email> [flags]`. Boolean settings use
// an explicit --flag=<true|false> form (not bare presence) so the tri-state
// merge can leave an unspecified setting untouched. An unknown flag, a second
// positional, or a malformed value returns webhookUsage.
func parseWebhookSetArgs(args []string) (webhookSetOptions, error) {
	opts := webhookSetOptions{}
	for _, arg := range args {
		if err := applyWebhookSetArg(&opts, strings.TrimSpace(arg)); err != nil {
			return webhookSetOptions{}, err
		}
	}

	if opts.email == "" {
		return webhookSetOptions{}, errors.New(webhookUsage)
	}
	sources := 0
	for _, given := range []bool{opts.readURLFromEnv, opts.readURLFromStdin, opts.clearURL} {
		if given {
			sources++
		}
	}
	if sources > 1 {
		return webhookSetOptions{}, errors.New("--url-env, --url-stdin and --clear-url are mutually exclusive")
	}
	return opts, nil
}

// applyWebhookSetArg mutates opts for a single trimmed `webhook set` argument.
// An empty argument is a no-op; an unknown flag, a malformed value, or a second
// positional returns webhookUsage (or the flag parser's error).
func applyWebhookSetArg(opts *webhookSetOptions, value string) error {
	switch {
	case value == "":
		return nil
	case value == "--url-stdin":
		opts.readURLFromStdin = true
	case value == "--url-env":
		opts.readURLFromEnv = true
	case value == "--clear-url":
		opts.clearURL = true
	case value == "--dry-run":
		opts.dryRun = true
	case strings.HasPrefix(value, "--enabled="):
		parsed, err := parseWebhookBoolFlag(value)
		if err != nil {
			return err
		}
		opts.enabled = parsed
	case strings.HasPrefix(value, "--notify-period="):
		parsed, err := parseWebhookBoolFlag(value)
		if err != nil {
			return err
		}
		opts.notifyPeriod = parsed
	case strings.HasPrefix(value, "--notify-ovulation="):
		parsed, err := parseWebhookBoolFlag(value)
		if err != nil {
			return err
		}
		opts.notifyOvulation = parsed
	case strings.HasPrefix(value, "--reminder-lead-days="):
		parsed, err := parseWebhookIntFlag(value)
		if err != nil {
			return err
		}
		opts.reminderLeadDays = parsed
	case strings.HasPrefix(value, "--"):
		return errors.New(webhookUsage)
	default:
		if opts.email != "" {
			return errors.New(webhookUsage)
		}
		opts.email = value
	}
	return nil
}

// parseWebhookBoolFlag parses a --key=<true|false> flag value into a *bool. It
// accepts only strconv.ParseBool-recognized truthy/falsy tokens; anything else
// returns webhookUsage.
func parseWebhookBoolFlag(arg string) (*bool, error) {
	_, rawValue, _ := strings.Cut(arg, "=")
	parsed, err := strconv.ParseBool(strings.TrimSpace(rawValue))
	if err != nil {
		return nil, errors.New(webhookUsage)
	}
	return &parsed, nil
}

// parseWebhookIntFlag parses a --key=<int> flag value into an *int. Out-of-range
// values are NOT rejected here — the service clamps reminder_lead_days into
// [0,14] — but a non-numeric value returns webhookUsage.
func parseWebhookIntFlag(arg string) (*int, error) {
	_, rawValue, _ := strings.Cut(arg, "=")
	parsed, err := strconv.Atoi(strings.TrimSpace(rawValue))
	if err != nil {
		return nil, errors.New(webhookUsage)
	}
	return &parsed, nil
}

// mapWebhookError converts service errors into stable operator-facing messages.
// It never embeds a URL or token. The email is echoed only for not-found (the
// operator supplied it on the command line, so it is not a secret disclosure).
func mapWebhookError(err error, email string) error {
	switch {
	case errors.Is(err, services.ErrWebhookOwnerNotFound):
		return fmt.Errorf("owner %s not found", strings.ToLower(strings.TrimSpace(email)))
	case errors.Is(err, services.ErrOperatorUserEmailRequired):
		return errors.New("email is required")
	case errors.Is(err, services.ErrOperatorUserEmailInvalid):
		return errors.New("invalid email address")
	case errors.Is(err, services.ErrWebhookURLInvalid):
		return errors.New("webhook url invalid: must be an absolute http or https URL")
	case errors.Is(err, services.ErrWebhookConfigVersionChanged):
		return errors.New("webhook settings changed while this command ran: nothing was written, run it again")
	default:
		return fmt.Errorf("configure webhook: %w", err)
	}
}
