package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"strconv"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// RunUsersCommand runs `ovumcy users`. localSignInEnabled reports whether the
// instance's OIDC_LOGIN_MODE leaves local sign-in on, and newServerKeyRefusal is
// the error a new server refuses to start with over its SECRET_KEY; only `create`
// resolves either.
func RunUsersCommand(databaseConfig db.Config, localSignInEnabled func() (bool, error), newServerKeyRefusal func() error, args []string) error {
	return runUsersCommandIn(databaseConfig, localSignInEnabled, newServerKeyRefusal, args, calendarFeedFencePath(), os.Stdin, os.Stdout)
}

func runUsersCommandIn(databaseConfig db.Config, localSignInEnabled func() (bool, error), newServerKeyRefusal func() error, args []string, fencePath string, input io.Reader, output io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: ovumcy users <list|delete|create|set-email>")
	}

	subcommand := strings.ToLower(strings.TrimSpace(args[0]))
	switch subcommand {
	case "list":
		if len(args) != 1 {
			return errors.New("usage: ovumcy users list")
		}
	case "delete":
		if _, err := parseUsersDeleteArgs(args[1:]); err != nil {
			return err
		}
	case "create":
		if _, err := parseUsersCreateArgs(args[1:]); err != nil {
			return err
		}
	case "set-email":
		if _, err := parseUsersSetEmailArgs(args[1:]); err != nil {
			return err
		}
	default:
		return errors.New("usage: ovumcy users <list|delete|create|set-email>")
	}

	var openOptions []operatorOpenOption
	if subcommand == "create" {
		openOptions = append(openOptions, mayCreateDatabase)
	}
	repositories, fence, closeDatabase, err := openOperatorRepositories(databaseConfig, fencePath, openOptions...)
	if err != nil {
		return err
	}
	defer closeDatabase()

	service := services.NewOperatorUserService(repositories.Users, services.NewAuthService(repositories.Users))

	switch subcommand {
	case "list":
		return runUsersList(service, output)
	case "delete":
		return runJournaled(repositories.OperatorActions, usersDeleteJournalAction(service, args[1:]), func() error {
			return runUsersDelete(service, fencePath, fence, args[1:], input, output)
		})
	case "create":
		action := usersCreateJournalAction(service, args[1:])
		return runJournaled(repositories.OperatorActions, action, func() error {
			if err := refuseCreateOnNewServer(repositories, newServerKeyRefusal); err != nil {
				return err
			}
			return runUsersCreate(service, fencePath, fence, localSignInEnabled, args[1:], input, output, action.unchanged)
		})
	case "set-email":
		action := usersSetEmailJournalAction(service, args[1:])
		return runJournaled(repositories.OperatorActions, action, func() error {
			return runUsersSetEmail(service, fencePath, fence, args[1:], output, action.unchanged)
		})
	default:
		return errors.New("usage: ovumcy users <list|delete|create|set-email>") // codecov:ignore -- unreachable: the subcommand is validated in the switch above
	}
}

// refuseCreateOnNewServer stops `users create` where the server itself would
// refuse to start: the first account makes the server an existing one, and an
// existing server only warns about a weak key.
func refuseCreateOnNewServer(repositories *db.Repositories, newServerKeyRefusal func() error) error {
	ctx, cancel := bootstrap.PassContext()
	defer cancel()
	isNew, err := bootstrap.IsNewServer(ctx, repositories)
	if err != nil {
		return fmt.Errorf("check whether this server is new: %w", err)
	}
	if !isNew {
		return nil
	}
	return newServerKeyRefusal()
}

// The three builders below describe the journal row of a users subcommand from
// the arguments the dispatcher already validated, so each parse here cannot
// fail. They name option names only.

func usersDeleteJournalAction(service *services.OperatorUserService, args []string) operatorAction {
	opts, _ := parseUsersDeleteArgs(args)
	normalizedEmail := ""
	if opts.userID == 0 {
		normalizedEmail = services.NormalizeAuthEmail(opts.email)
	}
	return operatorAction{
		erasesTarget: true,
		command:      "users delete",
		flags: operatorFlagNames(
			operatorFlag{name: "--id", set: opts.userID != 0},
			operatorFlag{name: "--yes", set: opts.skipConfirm},
		),
		targetBefore: operatorTargetByHandle(service, opts.userID, normalizedEmail),
		accounts:     service,
	}
}

func usersCreateJournalAction(service *services.OperatorUserService, args []string) operatorAction {
	opts, _ := parseUsersCreateArgs(args)
	normalizedEmail := services.NormalizeAuthEmail(opts.email)
	return operatorAction{
		command:   "users create",
		unchanged: new(bool),
		flags: operatorFlagNames(
			operatorFlag{name: "--show-recovery-code", set: opts.showRecoveryCode},
			operatorFlag{name: "--skip-if-exists", set: opts.skipIfExists},
		),
		// The account does not exist yet: it is found by the address once the
		// command has run, and an address no account holds journals no target.
		targetAfter: func() uint { return operatorTargetByHandle(service, 0, normalizedEmail) },
	}
}

func usersSetEmailJournalAction(service *services.OperatorUserService, args []string) operatorAction {
	opts, _ := parseUsersSetEmailArgs(args)
	return operatorAction{
		command:      "users set-email",
		unchanged:    new(bool),
		flags:        []string{"--id"},
		targetBefore: opts.userID,
		accounts:     service,
	}
}

func runUsersList(service *services.OperatorUserService, output io.Writer) error {
	users, err := service.ListUsers(context.Background())
	if err != nil {
		return err
	}

	if output == nil {
		output = os.Stdout
	}
	if len(users) == 0 {
		_, _ = fmt.Fprintln(output, "No users found.")
		return nil
	}

	writer := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(writer, "ID\tEMAIL\tROLE\tDISPLAY NAME\tONBOARDED\tCREATED AT")
	for _, user := range users {
		displayName := strings.TrimSpace(user.DisplayName)
		if displayName == "" {
			displayName = "-"
		}
		onboarded := "no"
		if user.OnboardingCompleted {
			onboarded = "yes"
		}
		_, _ = fmt.Fprintf(
			writer,
			"%d\t%s\t%s\t%s\t%s\t%s\n",
			user.ID,
			user.Email,
			user.Role,
			displayName,
			onboarded,
			user.CreatedAt.UTC().Format("2006-01-02 15:04:05Z"),
		)
	}
	return writer.Flush()
}

func runUsersDelete(service *services.OperatorUserService, fencePath string, fence *services.CalendarFeedRestoreFence, args []string, input io.Reader, output io.Writer) error {
	opts, err := parseUsersDeleteArgs(args)
	if err != nil {
		return err
	}

	normalizedEmail := ""
	if opts.userID == 0 {
		normalizedEmail, err = normalizeOperatorEmailArgument(opts.email)
		if err != nil {
			return err
		}
	}

	user, err := resolveOperatorUser(service, opts.userID, normalizedEmail)
	if err != nil {
		return mapOperatorUserLookupError(err, opts.userID, normalizedEmail)
	}

	if output == nil {
		output = os.Stdout
	}
	if !opts.skipConfirm {
		// %q, not %s: an account addressed by id may be one of the legacy rows
		// the boot repair had to leave standing, whose stored value carries a
		// display name and looks nothing like the address the operator has in
		// mind. Quoting it is what makes the confirmation a real check.
		_, _ = fmt.Fprintf(output, "Delete account %q (id=%d, role=%s) and all related health data? Type DELETE to continue: ", user.Email, user.ID, user.Role)
		confirmed, confirmErr := readDeleteConfirmation(input)
		if confirmErr != nil {
			return confirmErr
		}
		if !confirmed {
			return errors.New("account deletion cancelled")
		}
	}

	// The erasure takes the account row and its calendar feed with it, so this
	// process must confirm and advance the SAME fence the server does before
	// that happens — never merely warn about it. Raised here, past the
	// confirmation and immediately before the write, so a cancelled deletion
	// never reaches it and a refusal here means the row is never touched.
	if err := confirmOperatorFeedRevocation(context.Background(), fencePath, fence, output); err != nil {
		return err
	}

	// The account resolved above, never the typed handle: an address resolved a
	// second time can belong to somebody else by now.
	if err := service.DeleteShownUser(context.Background(), user); err != nil {
		return usersDeleteWriteError(fencePath, user, err)
	}
	_, _ = fmt.Fprintf(output, "Deleted account %q (id=%d).\n", user.Email, user.ID)
	return nil
}

// usersDeleteWriteError words a deletion that did not happen. An account that is
// no longer the one shown is a refusal, not a failed write, and re-running the
// command as it stands could name another account, so it asks for a look at the
// list first. A fence left half-advanced has its own remedy and comes first; the
// look at the list is then part of it.
func usersDeleteWriteError(fencePath string, shown models.OperatorUserSummary, err error) error {
	changed := errors.Is(err, models.ErrShownAccountChanged)
	if changed && !errors.Is(err, services.ErrCalendarFeedFenceHalfAdvanced) {
		return fmt.Errorf("account %q (id=%d): %w. Nothing was deleted. Check the accounts with ovumcy users list before running the command again", shown.Email, shown.ID, models.ErrShownAccountChanged)
	}
	failed := operatorFeedRevocationCommitted(fencePath, err, func(err error) error { return fmt.Errorf("delete account: %w", err) })
	if changed {
		return fmt.Errorf("%w. Check the accounts with ovumcy users list before that re-run: the account shown has changed or is gone", failed)
	}
	return failed
}

const usersDeleteUsage = "usage: ovumcy users delete <email>|--id <id> [--yes]"

// usersDeleteOptions carries exactly one handle, resolved by
// resolveOperatorUser, whose doc comment carries why the id form has to exist
// beside the address one.
type usersDeleteOptions struct {
	email       string
	userID      uint
	skipConfirm bool
}

func parseUsersDeleteArgs(args []string) (usersDeleteOptions, error) {
	opts := usersDeleteOptions{}
	for index := 0; index < len(args); index++ {
		value := strings.TrimSpace(args[index])
		switch {
		case value == "":
			continue
		case value == "--yes":
			opts.skipConfirm = true
		case isUsersIDFlag(value):
			userID, consumed, err := parseUsersIDFlag(args, index, usersDeleteUsage)
			if err != nil {
				return usersDeleteOptions{}, err
			}
			if opts.userID != 0 {
				return usersDeleteOptions{}, errors.New(usersDeleteUsage)
			}
			opts.userID = userID
			index += consumed
		case strings.HasPrefix(value, "--"):
			return usersDeleteOptions{}, errors.New(usersDeleteUsage)
		default:
			if opts.email != "" {
				return usersDeleteOptions{}, errors.New(usersDeleteUsage)
			}
			opts.email = value
		}
	}

	if (opts.email == "") == (opts.userID == 0) {
		return usersDeleteOptions{}, errors.New(usersDeleteUsage)
	}
	return opts, nil
}

func isUsersIDFlag(value string) bool {
	return value == "--id" || strings.HasPrefix(value, "--id=")
}

// parseUsersIDFlag accepts both `--id 7` and `--id=7`, and reports how many
// FOLLOWING arguments it consumed. The id is the one printed by `users list`,
// so anything that is not a positive whole number is a typo, not a row.
func parseUsersIDFlag(args []string, index int, usage string) (uint, int, error) {
	raw := ""
	consumed := 0
	if after, found := strings.CutPrefix(strings.TrimSpace(args[index]), "--id="); found {
		raw = strings.TrimSpace(after)
	} else {
		if index+1 >= len(args) {
			return 0, 0, errors.New(usage)
		}
		raw = strings.TrimSpace(args[index+1])
		consumed = 1
	}

	userID, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || userID == 0 {
		return 0, 0, fmt.Errorf("invalid account id %q (see ovumcy users list)", raw)
	}
	return uint(userID), consumed, nil
}

func readDeleteConfirmation(input io.Reader) (bool, error) {
	if input == nil {
		return false, errors.New("confirmation input is required")
	}
	reader := bufio.NewReader(input)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read delete confirmation: %w", err)
	}
	return strings.EqualFold(strings.TrimSpace(line), "DELETE"), nil
}

// runUsersCreate provisions an owner account. The creation advances the restore
// fence like a revocation does (WEB-538): an account created after a backup is
// dropped by the restore that follows, and its id is handed out again, so the
// fence must record the creation or no boot reads that restore. It therefore
// passes the same operator fence gate as `users delete`, after the service's own
// refusals and immediately before the insert, and a refusal writes nothing.
//
// unchanged (nil when the caller does not journal) is set when --skip-if-exists
// found the account already there.
func runUsersCreate(service *services.OperatorUserService, fencePath string, fence *services.CalendarFeedRestoreFence, localSignInEnabled func() (bool, error), args []string, input io.Reader, output io.Writer, unchanged *bool) error {
	opts, err := parseUsersCreateArgs(args)
	if err != nil {
		return err
	}
	if localSignInEnabled == nil {
		return errors.New("local sign-in mode resolver is required")
	}
	localSignIn, err := localSignInEnabled()
	if err != nil {
		return fmt.Errorf("invalid OIDC config: %w", err)
	}

	password, err := readCreatePassword(input)
	if err != nil {
		return err
	}
	defer clear(password)

	if output == nil {
		output = os.Stdout
	}
	var gateErr error
	gateRan := false
	summary, recoveryCode, err := service.CreateOwner(context.Background(), opts.email, string(password), localSignIn, time.Now().UTC(), func(ctx context.Context) error {
		gateRan = true
		gateErr = confirmOperatorFeedRevocation(ctx, fencePath, fence, output)
		return gateErr
	})
	if gateErr != nil {
		return gateErr
	}
	if err != nil && gateRan && !errors.Is(err, services.ErrOperatorUserEmailExists) {
		return operatorFeedRevocationCommitted(fencePath, err, mapUsersCreateError)
	}
	if err != nil {
		// --skip-if-exists makes provisioning idempotent for install scripts
		// (re-runs, upgrades): an existing email is not an error. It never
		// updates the existing account — use reset-password to change a password.
		if opts.skipIfExists && errors.Is(err, services.ErrOperatorUserEmailExists) {
			_, _ = fmt.Fprintf(output, "Account %s already exists — skipping.\n", opts.email)
			markOperatorUnchanged(unchanged)
			return nil
		}
		return mapUsersCreateError(err)
	}

	_, _ = fmt.Fprintf(output, "✅ Created owner account %s (id=%d).\n", summary.Email, summary.ID)
	switch {
	case !localSignIn:
		_, _ = fmt.Fprintln(output, "No recovery code was issued: with OIDC_LOGIN_MODE=oidc_only nothing can redeem one. After a move to hybrid, generate one from Settings.")
	case opts.showRecoveryCode:
		_, _ = fmt.Fprintf(output, "Recovery code: %s\n", recoveryCode)
		_, _ = fmt.Fprintln(output, "Store it securely now — it is shown only once and must never be saved in install logs or scripts.")
	default:
		_, _ = fmt.Fprintln(output, "No recovery code was printed. Sign in and regenerate one from Settings to enable self-service password recovery.")
	}
	_, _ = fmt.Fprintln(output, "The owner completes onboarding (last period start, cycle defaults) on first sign-in.")
	return nil
}

type usersCreateOptions struct {
	email            string
	showRecoveryCode bool
	skipIfExists     bool
}

func parseUsersCreateArgs(args []string) (usersCreateOptions, error) {
	const usage = "usage: ovumcy users create <email> [--show-recovery-code] [--skip-if-exists]"
	opts := usersCreateOptions{}
	for _, arg := range args {
		value := strings.TrimSpace(arg)
		switch {
		case value == "":
			continue
		case value == "--show-recovery-code":
			opts.showRecoveryCode = true
		case value == "--skip-if-exists":
			opts.skipIfExists = true
		case strings.HasPrefix(value, "--"):
			return usersCreateOptions{}, errors.New(usage)
		default:
			if opts.email != "" {
				return usersCreateOptions{}, errors.New(usage)
			}
			opts.email = value
		}
	}

	if opts.email == "" {
		return usersCreateOptions{}, errors.New(usage)
	}
	return opts, nil
}

// readCreatePassword obtains the new owner's password without exposing it in
// argv or the environment. On an interactive terminal it prompts twice with echo
// disabled (reusing the reset-password prompt). When stdin is piped or redirected
// — the declarative-provisioning path, e.g. a YunoHost install script — it reads
// the password as the first line of stdin.
func readCreatePassword(input io.Reader) ([]byte, error) {
	// codecov:ignore:start -- interactive TTY prompt; the terminal branch needs a real terminal and is exercised only interactively
	if file, ok := input.(*os.File); ok && stdinIsTerminal(file) {
		return promptNewPassword()
	}
	// codecov:ignore:end
	return readPasswordLine(input)
}

// readPasswordLine keeps the password exactly as piped, as the web forms and
// the terminal prompt do; only the line terminator is stripped. A whitespace-only
// password is left to the strength policy to refuse.
func readPasswordLine(input io.Reader) ([]byte, error) {
	line, err := readFirstLine(input)
	if errors.Is(err, errStdinRequired) {
		return nil, errors.New("password input is required")
	}
	if err != nil {
		return nil, fmt.Errorf("read password: %w", err)
	}
	if line == "" {
		return nil, errors.New("password is required")
	}
	return []byte(line), nil
}

var errStdinRequired = errors.New("stdin is required")

// readFirstLine returns stdin's first line without its LF or CRLF terminator.
// Its errors name no value: each caller says what it was reading.
func readFirstLine(input io.Reader) (string, error) {
	if input == nil {
		return "", errStdinRequired
	}
	reader := bufio.NewReader(input)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	line = strings.TrimSuffix(line, "\n")
	return strings.TrimSuffix(line, "\r"), nil
}

func stdinIsTerminal(file *os.File) bool {
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

const usersSetEmailUsage = "usage: ovumcy users set-email --id <id> <email>"

// runUsersSetEmail is the non-destructive half of the leftover runbook: it
// re-homes ONE account, addressed by the id `users list` prints, to an address
// a later sign-in can actually reproduce. Deleting such a row was never a
// repair — the account's health history goes with it — and until this command
// existed the runbook's "remove or re-home it deliberately" had no re-home to
// name.
//
// The re-home revokes every session of the account, so it passes the same
// operator fence gate as `users delete` (WEB-418): a revocation recorded only in
// the database is one a restored backup undoes. The service runs the gate after
// its own refusals, so a no-op or a refused address advances nothing.
//
// unchanged (nil when the caller does not journal) is set when the account
// already answered to the address.
func runUsersSetEmail(service *services.OperatorUserService, fencePath string, fence *services.CalendarFeedRestoreFence, args []string, output io.Writer, unchanged *bool) error {
	opts, err := parseUsersSetEmailArgs(args)
	if err != nil {
		return err
	}
	if output == nil {
		output = os.Stdout
	}

	var gateErr error
	gateRan := false
	before, after, err := service.SetEmailByID(context.Background(), opts.userID, opts.email, func(ctx context.Context) error {
		gateRan = true
		gateErr = confirmOperatorFeedRevocation(ctx, fencePath, fence, output)
		return gateErr
	})
	switch {
	case gateErr != nil:
		return gateErr
	case err != nil && gateRan:
		return operatorFeedRevocationCommitted(fencePath, err, func(err error) error { return mapUsersSetEmailError(err, opts.userID) })
	case err != nil:
		return mapUsersSetEmailError(err, opts.userID)
	}

	if before.Email == after.Email {
		_, _ = fmt.Fprintf(output, "Account id=%d (role=%s) already answers to %s; nothing was changed and no session was revoked.\n", before.ID, before.Role, after.Email)
		markOperatorUnchanged(unchanged)
		return nil
	}
	// %q on the stored value: a legacy row's decorated form differs from the
	// address it contains, and the operator needs to see which one moved.
	_, _ = fmt.Fprintf(output, "Account id=%d (role=%s) re-homed: %q → %s\n", before.ID, before.Role, before.Email, after.Email)
	_, _ = fmt.Fprintln(output, "Every session of this account was revoked; its health data is untouched. Sign in with the new address.")
	return nil
}

type usersSetEmailOptions struct {
	userID uint
	email  string
}

func parseUsersSetEmailArgs(args []string) (usersSetEmailOptions, error) {
	opts := usersSetEmailOptions{}
	for index := 0; index < len(args); index++ {
		value := strings.TrimSpace(args[index])
		switch {
		case value == "":
			continue
		case isUsersIDFlag(value):
			userID, consumed, err := parseUsersIDFlag(args, index, usersSetEmailUsage)
			if err != nil {
				return usersSetEmailOptions{}, err
			}
			if opts.userID != 0 {
				return usersSetEmailOptions{}, errors.New(usersSetEmailUsage)
			}
			opts.userID = userID
			index += consumed
		case strings.HasPrefix(value, "--"):
			return usersSetEmailOptions{}, errors.New(usersSetEmailUsage)
		default:
			if opts.email != "" {
				return usersSetEmailOptions{}, errors.New(usersSetEmailUsage)
			}
			opts.email = value
		}
	}

	if opts.userID == 0 || opts.email == "" {
		return usersSetEmailOptions{}, errors.New(usersSetEmailUsage)
	}
	return opts, nil
}

// mapUsersSetEmailError takes the id it was addressed by so the two refusals
// it shares with every other account subcommand — an absent id, an id that
// names no row — can be answered by mapOperatorUserLookupError in the one
// wording all of them use. The rest are this command's own: here the address
// is the NEW value being written, not a handle a lookup failed on.
func mapUsersSetEmailError(err error, userID uint) error {
	switch {
	case errors.Is(err, services.ErrOperatorUserIDRequired), errors.Is(err, services.ErrOperatorUserNotFound):
		return mapOperatorUserLookupError(err, userID, "")
	case errors.Is(err, services.ErrOperatorUserEmailRequired):
		return errors.New("email is required")
	case errors.Is(err, services.ErrOperatorUserEmailInvalid):
		return errors.New("invalid email address: pass the bare address, with no display name or angle brackets")
	case errors.Is(err, services.ErrOperatorUserEmailExists):
		return errors.New("another account already answers to this email address")
	case errors.Is(err, services.ErrOperatorUserChangedUnderRepair):
		return errors.New("this account's email changed while the repair ran — re-read ovumcy users list and retry")
	default:
		return fmt.Errorf("set email: %w", err)
	}
}

func mapUsersCreateError(err error) error {
	switch {
	case errors.Is(err, services.ErrOperatorUserEmailRequired):
		return errors.New("email is required")
	case errors.Is(err, services.ErrOperatorUserEmailInvalid):
		return errors.New("invalid email address")
	case errors.Is(err, services.ErrOperatorUserPasswordTooLong):
		return errors.New(tooLongPasswordMessage)
	case errors.Is(err, services.ErrOperatorUserPasswordTooCommon):
		return errors.New(tooCommonPasswordMessage)
	case errors.Is(err, services.ErrOperatorUserPasswordWeak):
		return errors.New(weakPasswordMessage)
	case errors.Is(err, services.ErrOperatorUserEmailExists):
		return errors.New("an account with this email already exists (use reset-password to change its password)")
	default:
		return fmt.Errorf("create owner: %w", err)
	}
}
