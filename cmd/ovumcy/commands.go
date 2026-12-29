package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/cli"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func tryRunCLICommand() (bool, error) {
	return tryRunCLICommandWithHandlers(os.Args[1:], cliCommandHandlers{
		runResetPassword:    cli.RunResetPasswordCommand,
		runUsers:            cli.RunUsersCommand,
		runHealthcheck:      cli.RunHealthcheckCommand,
		runReadycheck:       cli.RunReadycheckCommand,
		runNotify:           runNotifyWithPreviousKey,       // codecov:ignore -- main() composition-root wiring; this os.Args dispatch wrapper runs only in the binary (the handler is unit-tested via tryRunCLICommandWithHandlers with a stub)
		runWebhook:          runWebhookWithPreviousKey,      // codecov:ignore -- main() composition-root wiring; this os.Args dispatch wrapper runs only in the binary (the handler is unit-tested via tryRunCLICommandWithHandlers with a stub)
		runRepair:           cli.RunRepairCommand,           // codecov:ignore -- main() composition-root wiring; this os.Args dispatch wrapper runs only in the binary (the handler is unit-tested via tryRunCLICommandWithHandlers with a stub)
		runLinkOIDCIdentity: cli.RunLinkOIDCIdentityCommand, // codecov:ignore -- main() composition-root wiring; this os.Args dispatch wrapper runs only in the binary (the handler is unit-tested via tryRunCLICommandWithHandlers with a stub)
		runReencryptFields:  cli.RunReencryptFieldsCommand,  // codecov:ignore -- main() composition-root wiring; this os.Args dispatch wrapper runs only in the binary (the handler is unit-tested via tryRunCLICommandWithHandlers with a stub)
		runSetupCode:        cli.RunSetupCodeCommand,        // codecov:ignore -- main() composition-root wiring; this os.Args dispatch wrapper runs only in the binary (the handler is unit-tested via tryRunCLICommandWithHandlers with a stub)
	})
}

// helpOutput is where `ovumcy --help` prints; a variable so a test can capture it.
var helpOutput io.Writer = os.Stdout

const usageText = `usage: ovumcy [command]

With no command, ovumcy starts the server (configured through environment variables).

commands:
  setup-code                    print the code the first sign-up asks for
  reset-password <email>        set a new local password for an account
  users <list|delete|create|set-email>
  webhook <show|set> <email>    show or set an account's reminder webhook
  notify                        run one reminder delivery pass
  reencrypt-fields              seal stored secrets under the current SECRET_KEY
  repair                        repair a database a failed migration left behind
  link-oidc-identity            bind an OIDC identity to an account
  healthcheck                   probe the running server's liveness
  readycheck                    probe the running server's readiness
  --help, -h                    print this text and exit
`

type cliCommandHandlers struct {
	runResetPassword    func(databaseConfig db.Config, args []string) error
	runUsers            func(databaseConfig db.Config, localSignInEnabled func() (bool, error), newServerKeyRefusal func() error, args []string) error
	runHealthcheck      func(listenAddress string, port string, timeout time.Duration) error
	runReadycheck       func(listenAddress string, port string, timeout time.Duration) error
	runNotify           func(databaseConfig db.Config, secretKey string, defaultLanguage string, location *time.Location, blockPrivateAddresses bool, urlPolicy services.WebhookURLPolicy, fenceOptOut bool, args []string) error
	runWebhook          func(databaseConfig db.Config, secretKey string, urlPolicy services.WebhookURLPolicy, args []string) error
	runRepair           func(databaseConfig db.Config, args []string) error
	runLinkOIDCIdentity func(databaseConfig db.Config, oidcConfig security.OIDCConfig, args []string) error
	runReencryptFields  func(databaseConfig db.Config, secretKey string, previousSecretKey string, args []string) error
	runSetupCode        func(databaseConfig db.Config, mode services.RegistrationMode, secretKey string, args []string) error
}

func tryRunCLICommandWithHandlers(args []string, handlers cliCommandHandlers) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}

	switch strings.TrimSpace(args[0]) {
	case "":
		return false, nil
	case "--help", "-h":
		// Before any config or database access: asking for usage must never
		// boot the server against the live data.
		_, err := fmt.Fprint(helpOutput, usageText)
		return true, err
	case "reset-password":
		return handleResetPasswordCommand(args, handlers)
	case "users":
		return handleUsersCommand(args, handlers)
	case "healthcheck":
		return handleHealthcheckCommand(args, handlers)
	case "readycheck":
		return handleReadycheckCommand(args, handlers)
	case "notify":
		return handleNotifyCommand(args, handlers)
	case "webhook":
		return handleWebhookCommand(args, handlers)
	case "repair":
		return handleRepairCommand(args, handlers)
	case "link-oidc-identity":
		return handleLinkOIDCIdentityCommand(args, handlers)
	case "reencrypt-fields":
		return handleReencryptFieldsCommand(args, handlers)
	case "setup-code":
		return handleSetupCodeCommand(args, handlers)
	default:
		return refuseUnknownArgumentBesideAServer()
	}
}

// refuseUnknownArgumentBesideAServer judges an argument that is no command. The
// server has always ignored one and started, and a deployment may rest on that,
// so it still starts, with a warning. The exception is an address already in
// use: a mistyped command beside a running server. A start would fail on that
// address too, but only after its passes had run on the live database.
// The argument itself is not repeated: it may be a value typed out of place.
func refuseUnknownArgumentBesideAServer() (bool, error) {
	port, portErr := resolvePort()
	listenAddress, addressErr := resolveListenAddress()
	if portErr != nil || addressErr != nil {
		return false, nil // the start refuses either value in its own words
	}
	network, address := listenTarget(listenAddress, port)
	listener, err := net.Listen(network, address)
	if err != nil {
		return true, fmt.Errorf("the first argument is not an ovumcy command, and no server can start here because %s cannot be listened on (is the server already running?): %w. Nothing was started or changed; `ovumcy --help` lists the commands", address, err)
	}
	_ = listener.Close()
	log.Printf("WARNING: the first argument is not an ovumcy command and is ignored: the server starts. If you meant to run a command, stop this process and see `ovumcy --help`; otherwise remove the argument.")
	return false, nil
}

// handleSetupCodeCommand resolves the key and the mode exactly as the server
// does: a code derived from anything else would be refused by the sign-up page.
func handleSetupCodeCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if handlers.runSetupCode == nil {
		return true, fmt.Errorf("setup-code handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	registrationMode, err := resolveRegistrationMode()
	if err != nil {
		return true, err
	}
	secretKey, err := resolveSecretKey()
	if err != nil {
		return true, fmt.Errorf("invalid SECRET_KEY: %w", err)
	}
	return true, handlers.runSetupCode(databaseConfig, registrationMode, secretKey, args[1:])
}

// handleReencryptFieldsCommand resolves both keys exactly as the server does.
func handleReencryptFieldsCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if handlers.runReencryptFields == nil {
		return true, fmt.Errorf("reencrypt-fields handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	secretKey, err := resolveSecretKey()
	if err != nil {
		return true, fmt.Errorf("invalid SECRET_KEY: %w", err)
	}
	previousSecretKey, err := resolvePreviousSecretKey(secretKey)
	if err != nil {
		return true, fmt.Errorf("invalid %s: %w", previousSecretKeyEnv, err)
	}
	logSecretKeyFileModeWarning()
	return true, handlers.runReencryptFields(databaseConfig, secretKey, previousSecretKey, args[1:])
}

func handleResetPasswordCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if handlers.runResetPassword == nil {
		return true, fmt.Errorf("reset-password handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	configurePasswordPolicyHostFromEnv()
	return true, handlers.runResetPassword(databaseConfig, args[1:])
}

// configurePasswordPolicyHostFromEnv hands PUBLIC_BASE_URL to the password
// policy for the commands that set a password: the server does it at boot, but
// a CLI invocation never reaches that path, and the instance host is one of the
// words a password may not contain. An unset or malformed value leaves the host
// out of the rule; the server's boot is where a malformed one is refused.
func configurePasswordPolicyHostFromEnv() {
	base, err := api.ParsePublicBaseURL(getEnv("PUBLIC_BASE_URL", ""))
	if err != nil {
		base = ""
	}
	services.ConfigurePasswordPolicyInstanceHost(base)
}

func handleUsersCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if len(args) < 2 {
		return true, fmt.Errorf("usage: ovumcy users <list|delete|create|set-email>")
	}
	if handlers.runUsers == nil {
		return true, fmt.Errorf("users handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	configurePasswordPolicyHostFromEnv()
	return true, handlers.runUsers(databaseConfig, resolveLocalSignInEnabled, resolveNewServerKeyRefusal, args[1:])
}

// resolveLocalSignInEnabled reads only the two variables the mode depends on,
// parsed as the boot parses them: provisioning must not start failing on an
// OIDC secret or CA file it never uses.
func resolveLocalSignInEnabled() (bool, error) {
	enabled, err := getEnvBoolStrict("OIDC_ENABLED", false)
	if err != nil {
		return false, err
	}
	if !enabled {
		return true, nil
	}
	switch security.OIDCLoginMode(strings.ToLower(strings.TrimSpace(os.Getenv("OIDC_LOGIN_MODE")))) {
	case "", security.OIDCLoginModeHybrid:
		return true, nil
	case security.OIDCLoginModeOIDCOnly:
		return false, nil
	default:
		return false, fmt.Errorf("OIDC_LOGIN_MODE must be hybrid or oidc_only")
	}
}

func handleHealthcheckCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if len(args) != 1 {
		return true, fmt.Errorf("usage: ovumcy healthcheck")
	}
	if handlers.runHealthcheck == nil {
		return true, fmt.Errorf("healthcheck handler is required")
	}
	port, err := resolvePort()
	if err != nil {
		return true, fmt.Errorf("invalid PORT: %w", err)
	}
	listenAddress, err := resolveListenAddress()
	if err != nil {
		return true, fmt.Errorf("invalid LISTEN_ADDRESS: %w", err)
	}
	return true, handlers.runHealthcheck(listenAddress, port, 0)
}

func handleReadycheckCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if len(args) != 1 {
		return true, fmt.Errorf("usage: ovumcy readycheck")
	}
	if handlers.runReadycheck == nil {
		return true, fmt.Errorf("readycheck handler is required")
	}
	port, err := resolvePort()
	if err != nil {
		return true, fmt.Errorf("invalid PORT: %w", err)
	}
	listenAddress, err := resolveListenAddress()
	if err != nil {
		return true, fmt.Errorf("invalid LISTEN_ADDRESS: %w", err)
	}
	return true, handlers.runReadycheck(listenAddress, port, 0)
}

func handleNotifyCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if handlers.runNotify == nil {
		return true, fmt.Errorf("notify handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	secretKey, err := resolveSecretKey()
	if err != nil {
		return true, fmt.Errorf("invalid SECRET_KEY: %w", err)
	}
	logSecretKeyFileModeWarning()
	location := mustLoadLocation(getEnv("TZ", "Local"))
	defaultLanguage := getEnv("DEFAULT_LANGUAGE", "en")
	// Strict, exactly as at server boot: this pass is where the egress gate is
	// enforced, so a value the server would refuse to start on must not be
	// reinterpreted here into an unguarded delivery run.
	registrationMode, err := resolveRegistrationMode()
	if err != nil {
		return true, err
	}
	blockPrivateAddresses, err := resolveWebhookBlockPrivate(registrationMode)
	if err != nil {
		return true, err
	}
	if !blockPrivateAddresses {
		// Under every registration mode, unlike at server boot: this command
		// reads its own environment, which may be wider than the server's.
		log.Printf("WARNING: this run may send reminders to private, loopback and link-local addresses, because its own environment has WEBHOOK_BLOCK_PRIVATE_ADDRESSES=false, or leaves it unset with REGISTRATION_MODE=closed. If no webhook goes to your own network, set WEBHOOK_BLOCK_PRIVATE_ADDRESSES=true for this command.")
	}
	urlPolicy, err := resolveWebhookURLPolicy()
	if err != nil {
		return true, err
	}
	logWebhookURLPolicyWarnings(urlPolicy)
	// Strict for the same reason: a typo must not turn a refused delivery into
	// an accepted residual.
	fenceOptOut, err := getEnvBoolStrict(calendarFeedFenceOptOutEnv, false)
	if err != nil {
		return true, err
	}
	return true, handlers.runNotify(databaseConfig, secretKey, defaultLanguage, location, blockPrivateAddresses, urlPolicy, fenceOptOut, args[1:])
}

// handleRepairCommand is deliberately the only subcommand that takes no secret
// and reaches the database with migrations left unapplied: it runs when a
// migration has stopped every other path into this instance, so anything it
// needed from a healthy boot would make it unreachable exactly when it is
// wanted.
func handleRepairCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if handlers.runRepair == nil {
		return true, fmt.Errorf("repair handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	return true, handlers.runRepair(databaseConfig, args[1:])
}

// handleLinkOIDCIdentityCommand resolves the OIDC config the same way boot
// does (resolveOIDCConfig, defined in config.go) rather than a lighter
// bespoke reader: `link-oidc-identity` is the operator's no-session recovery
// path for issue #701, and a config this instance's boot would refuse (e.g.
// COOKIE_SECURE=false with OIDC_ENABLED=true) must refuse here too, not mint a
// binding a real sign-in could never reach.
func handleLinkOIDCIdentityCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if handlers.runLinkOIDCIdentity == nil {
		return true, fmt.Errorf("link-oidc-identity handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	cookieSecure, _, err := resolveCookieSecure()
	if err != nil {
		return true, err
	}
	registrationMode, err := resolveRegistrationMode()
	if err != nil {
		return true, err
	}
	oidcConfig, err := resolveOIDCConfig(cookieSecure, registrationMode)
	if err != nil {
		return true, fmt.Errorf("invalid OIDC config: %w", err)
	}
	return true, handlers.runLinkOIDCIdentity(databaseConfig, oidcConfig, args[1:])
}

func handleWebhookCommand(args []string, handlers cliCommandHandlers) (bool, error) {
	if len(args) < 2 {
		return true, fmt.Errorf("usage: ovumcy webhook <show|set> <email> [flags]")
	}
	if handlers.runWebhook == nil {
		return true, fmt.Errorf("webhook handler is required")
	}
	databaseConfig, err := resolveDatabaseConfig()
	if err != nil {
		return true, fmt.Errorf("invalid database config: %w", err)
	}
	secretKey, err := resolveSecretKey()
	if err != nil {
		return true, fmt.Errorf("invalid SECRET_KEY: %w", err)
	}
	logSecretKeyFileModeWarning()
	urlPolicy, err := resolveWebhookURLPolicy()
	if err != nil {
		return true, err
	}
	logWebhookURLPolicyWarnings(urlPolicy)
	return true, handlers.runWebhook(databaseConfig, secretKey, urlPolicy, args[1:])
}
