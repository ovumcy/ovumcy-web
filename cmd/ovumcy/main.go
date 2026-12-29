package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/logstamp"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/reminders"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"gorm.io/gorm"
)

// codecov:ignore:start -- main() composition root: this whole function body is
// sequencing/wiring, never business logic. Every function it calls
// (mustLoadLocation, mustLoadRuntimeConfig, mustOpenDatabase,
// mustNewI18nManager, mustNewHandler, newFiberApp, installGracefulShutdown,
// startReminderScheduler, logStartup, runServer, closeDatabase, ...) already
// carries its own direct unit tests or its own narrower codecov:ignore with a
// reason (bootstrap.BuildDependencies is exercised via the internal/api test
// helper; startReminderScheduler's own glue is covered in internal/reminders).
// main() itself is invoked only by the built binary and is exercised by
// image-smoke/e2e, never `go test` — there is no seam to unit-test "does main
// call these in the right order" other than running the real process. Do NOT
// add a per-line ignore here for a new call in this body; it is already
// covered by this region. If you add a CONDITIONAL or a decision (anything
// beyond "call the next already-tested helper") to main(), move that logic
// into its own tested helper function instead of leaving it here uncovered.
func main() {
	log.SetFlags(0)
	log.SetOutput(logstamp.Writer{Out: os.Stderr})
	mustConfigureLogFormat()
	handled, err := tryRunCLICommand()
	if err != nil {
		log.Fatal(logsafe.BootError(err))
	}
	if handled {
		return
	}

	location := mustLoadLocation(getEnv("TZ", "Local"))
	time.Local = location

	config := mustLoadRuntimeConfig(location)
	// Before the database: a refused DEFAULT_LANGUAGE must not leave migrations applied.
	i18nManager := mustNewI18nManager(config.DefaultLanguage)
	database := mustOpenDatabase(config.DatabaseConfig)
	repositories, calendarFeedFence := bootstrap.BuildRepositories(database, config.CalendarFeedFencePath, calendarFeedFenceOptions(config)...)
	// The schema check comes first: every pass below assumes the schema the
	// migrations built, and it only reads.
	mustVerifySchemaInvariants(repositories)
	// Before any pass writes: a refused start must leave the server new.
	mustRefuseWeakKeyOnNewServer(repositories, config)
	// Every boot pass must run after mustOpenDatabase (migrations applied) and
	// before any listener exists: no feed poll can race the revocation, no
	// request can observe a half-repaired identity, and no surface can render a
	// prediction from a luteal-phase estimate the upgrade has not corrected yet.
	// The luteal recompute does not fail the boot — see
	// recomputeDerivedLutealPhases.
	// Of the passes that write, the restore fence runs first because its disarm
	// is the wider one: it answers "is this even the database that holds my
	// revocations", which the key-rotation sentinel behind it assumes.
	mustProbeDatabaseWritable(repositories)
	// What the command line recorded while the server was down, said once.
	reportOperatorActionsAtBoot(repositories)
	calendarFeedSwitch := mustReadCalendarFeedSwitch(repositories)
	fenceOutcome := mustEnforceCalendarFeedRestoreFence(calendarFeedFence, config.CalendarFeedFenceOptOut)
	// Right behind the fence, which may have just cleared every link: a start that
	// dies in a later pass must not lose the record that a link existed.
	config.CalendarFeedServed = mustSettleCalendarFeedSwitch(calendarFeedSwitch, fenceOutcome, config.CalendarFeedChoice)
	mustEnforceCalendarFeedKeyRotation(repositories, []byte(config.SecretKey))
	mustRenormalizeAuthEmails(repositories)
	mustRebindFieldCiphertexts(repositories, []byte(config.SecretKey), []byte(config.SecretKeyPrevious))
	mustRecordFieldFormat(repositories, []byte(config.SecretKey))
	recomputeDerivedLutealPhases(repositories, location)
	// The session epoch is loaded AFTER the restore fence: a boot that saw a
	// restore has already replaced it inside the revocation's transaction, so
	// the value held in memory from here on is the rotated one. A failure ends
	// the boot; nothing serves under an epoch this pass did not read.
	authSessionEpoch := mustLoadAuthSessionEpoch(repositories)
	dependencies := bootstrap.BuildDependencies(repositories, []byte(config.SecretKey), i18nManager, bootstrapOptionsUnderEpoch(config, authSessionEpoch))
	handler := mustNewHandler(config, i18nManager, dependencies)
	app := newFiberApp(config, handler)
	served := make(chan struct{})
	sigCtx, stopSignals := installGracefulShutdown(app, served)
	defer stopSignals()

	// Optional built-in reminder scheduler (issue #125). Started AFTER the
	// signal context is wired and BEFORE runServer, gated on config (default
	// OFF). It observes sigCtx — the same context that stops the server — and is
	// launched with `go` inside Start, so it can neither delay app.Listen nor
	// touch served/app shutdown. schedulerDone closes when it has fully drained
	// (an already-closed channel when the scheduler is disabled).
	schedulerDone := startReminderScheduler(sigCtx, config, repositories, i18nManager)

	webhookCheckCtx, cancelWebhookCheck := bootPassContext()
	logPolicyRefusedWebhooks(webhookCheckCtx, repositories.Users,
		services.NewWebhookSettingsService(repositories.Users, []byte(config.SecretKey)).WithPreviousSecretKey([]byte(config.SecretKeyPrevious)).WithURLPolicy(config.WebhookURLPolicy))
	cancelWebhookCheck()
	// Last: it ends with the key-file warning, which must close the start-up log.
	logStartup(config)
	network, address := listenTarget(config.ListenAddress, config.Port)
	err = runServer(app, network, address)
	close(served)
	// The server has stopped. If the scheduler is running, wait (bounded) for any
	// in-flight pass to finish reading/writing the DB, THEN close the DB — so the
	// database outlives the last reminder access on this single exit path.
	reminders.Drain(schedulerDone, reminders.DefaultStopBudget)
	closeDatabase(database)
	if err != nil {
		log.Fatalf("server exited: %s", logsafe.BootError(err))
	}
}

// codecov:ignore:end

// runServer blocks in app.Listen until the listener fails or a graceful stop
// completes, then returns the listen error. It no longer closes the database:
// the optional reminder scheduler may still be draining an in-flight pass that
// reads/writes the DB, so closeDatabase is sequenced by main AFTER the scheduler
// drain (see main). The database is still closed on BOTH exit paths — there is
// one main return path and main always closes it — SQLite still checkpoints its
// WAL and releases the file before the process exits.
func runServer(app *fiber.App, network string, address string) error {
	// Fiber v3 moved DisableStartupMessage out of fiber.Config and into the
	// per-listen ListenConfig; keep the banner suppressed as before.
	return app.Listen(address, fiber.ListenConfig{
		DisableStartupMessage: true,
		ListenerNetwork:       network,
	})
}

// listenTarget returns the network and address the server binds. Unset keeps
// the IPv4-only wildcard every earlier release bound, so an upgrade opens no
// IPv6 port a host firewall may not cover. An IPv4 address keeps tcp4 because
// Go's "tcp" turns any wildcard, 0.0.0.0 included, into a dual-stack socket;
// only an IPv6 address takes "tcp", which makes "::" dual-stack.
func listenTarget(listenAddress string, port string) (string, string) {
	ip := net.ParseIP(listenAddress)
	if ip == nil {
		ip = net.IPv4zero
	}
	if ip.To4() != nil {
		return fiber.NetworkTCP4, net.JoinHostPort(ip.String(), port)
	}
	return fiber.NetworkTCP, net.JoinHostPort(ip.String(), port)
}

// startReminderScheduler builds and launches the optional built-in reminder
// scheduler (issue #125) when REMINDER_SCHEDULER_ENABLED is on, returning a
// channel that closes once the scheduler goroutine has fully drained. When the
// scheduler is OFF (the default) it returns an already-closed channel so the
// caller's drain is an instant no-op and no goroutine, timer, or outbound
// component is created. The scheduler reuses the SAME notify service recipe the
// `ovumcy notify` CLI uses (bootstrap.BuildNotifyService) plus the app_state
// marker repository, and observes sigCtx for shutdown.
//
// It takes the repositories main already built rather than building its own:
// building a second set would attach a second calendar-feed restore fence over
// the same path, and that fence's lock covers one instance, so two of them
// serialize nothing against each other.
//
// codecov:ignore:start -- main() composition-root wiring; the scheduler logic
// (nextRun, catch-up, marker, drain) is unit-tested in internal/reminders and
// this glue only assembles boot-built collaborators.
func startReminderScheduler(sigCtx context.Context, config runtimeConfig, repositories *db.Repositories, i18nManager *i18n.Manager) <-chan struct{} {
	if !config.ReminderScheduler.Enabled {
		closed := make(chan struct{})
		close(closed)
		return closed
	}

	notifyService := bootstrap.BuildNotifyService(repositories, []byte(config.SecretKey), []byte(config.SecretKeyPrevious), i18nManager, config.WebhookBlockPrivate, config.WebhookURLPolicy)
	scheduler := reminders.New(notifyService, repositories.AppState, reminders.Config{
		Hour:     config.ReminderScheduler.Hour,
		Location: config.Location,
	})
	return scheduler.Start(sigCtx)
}

// codecov:ignore:end

func closeDatabase(database *gorm.DB) {
	sqlDB, err := database.DB()
	if err == nil {
		err = sqlDB.Close()
	}
	if err != nil {
		log.Printf("database close: %s", api.SafeLogError(err))
	}
}

func mustOpenDatabase(databaseConfig db.Config) *gorm.DB {
	database, report, err := db.OpenDatabaseReporting(databaseConfig)
	if err != nil {
		log.Fatalf("database init failed: %s", logsafe.BootError(err)) // codecov:ignore -- log.Fatalf exits the test binary
	}
	log.Print(report.String())
	return database
}

// bootPassStorageBudget is how long any one boot repair or sentinel pass may
// wait on storage before the boot stops waiting for it. The value and its
// rationale live with bootstrap.PassStorageBudget, which the operator CLI's
// schema check shares.
const bootPassStorageBudget = bootstrap.PassStorageBudget

// bootPassContext returns the bounded context a boot pass runs under, together
// with the cancel its caller must defer. It exists so the boot passes cannot
// drift apart on the budget or on whether they have one at all — an inline copy
// of the same WithTimeout in each pass is the shape that drifts.
func bootPassContext() (context.Context, context.CancelFunc) {
	return bootstrap.PassContext()
}

// mustVerifySchemaInvariants stops the boot when a schema fact the application
// relies on but never re-establishes itself does not hold (see
// bootstrap.VerifySchemaInvariants). The refusal names what is missing and how to
// restore it; nothing is repaired here.
func mustVerifySchemaInvariants(repositories *db.Repositories) {
	ctx, cancel := bootPassContext()
	defer cancel()
	if err := bootstrap.VerifySchemaInvariants(ctx, repositories); err != nil {
		log.Fatalf("schema check failed: %s", logsafe.BootError(err)) // codecov:ignore -- log.Fatalf exits the process; TestServerRefusesToStartWithoutTheNormalizedEmailIndex pins the exit through the built binary
	}
}

func mustRefuseWeakKeyOnNewServer(repositories *db.Repositories, config runtimeConfig) {
	ctx, cancel := bootPassContext()
	defer cancel()
	if err := refuseWeakKeyOnNewServer(ctx, repositories, config.SecretKey, config.SecretKeyAllowWeak); err != nil {
		log.Fatal(logsafe.BootError(err)) // codecov:ignore -- log.Fatal exits the process; the refusal is tested through refuseWeakKeyOnNewServer
	}
}

// mustEnforceCalendarFeedRestoreFence runs the boot-time calendar-feed restore
// fence: when the fence file outside the database disagrees with the marker
// inside it, this database is not the one this instance last ran with — a
// backup restore under an unchanged SECRET_KEY, the case the key-rotation
// sentinel below structurally cannot see — and every armed feed is disarmed
// before a listener exists. The decision logic lives (tested) in
// services.CalendarFeedRestoreFence; this wrapper wires repositories and the
// file anchor, fails the boot on a DATABASE error, and prints the
// operator-facing line. From v2.0 an unusable fence fails the boot too
// (WEB-399) unless CALENDAR_FEED_FENCE_OPTOUT accepts the residual; with the
// opt-out it disarms and warns, on every start, until the mount is there. The
// outcome goes on to the feed switch, which trusts no record from a database
// the fence did not recognise.
func mustEnforceCalendarFeedRestoreFence(fence *services.CalendarFeedRestoreFence, optOut bool) services.CalendarFeedRestoreFenceOutcome {
	ctx, cancel := bootPassContext()
	defer cancel()
	outcome, err := enforceCalendarFeedRestoreFence(ctx, fence, optOut)
	if err != nil {
		log.Fatal(logsafe.BootError(err)) // codecov:ignore -- the refusals are tested through enforceCalendarFeedRestoreFence; log.Fatal exits the test binary
	}
	if message := calendarFeedRestoreFenceStartupMessage(outcome); message != "" {
		log.Print(message)
	}
	return outcome
}

const calendarFeedFenceOptOutEnv = security.CalendarFeedFenceOptOutEnv

// calendarFeedFenceMountCheck is the host's mount check; a variable only so the
// boot test can stand in the writable-layer verdict on a platform without
// st_dev or mountinfo.
var calendarFeedFenceMountCheck security.CalendarFeedFenceMountCheck = security.CheckCalendarFeedFenceMounted

// calendarFeedFenceOptions are the fence options main passes to the server's
// bootstrap.BuildRepositories call. With CALENDAR_FEED_FENCE_REQUIRE_MOUNT (the
// image sets it) the fence file refuses a directory on the container's
// writable layer at its first read, so the restore fence's boot pass reports
// it as an unusable fence and the start is refused — writing nothing — exactly
// as an unwritable fence is (WEB-506). The operator CLI does not take the
// check: every command of it that would revoke needs both fence halves to
// agree first, and a server that ran this check never armed a writable-layer
// fence to agree with — without the opt-out it refused to start, and with
// CALENDAR_FEED_FENCE_OPTOUT=true it runs unanchored, so whatever its later
// advances write there is refused by the next start before it is ever read.
func calendarFeedFenceOptions(config runtimeConfig) []security.CalendarFeedFenceOption {
	if !config.CalendarFeedFenceRequireMount {
		return nil
	}
	return []security.CalendarFeedFenceOption{security.WithCalendarFeedFenceMountCheck(calendarFeedFenceMountCheck)}
}

// errCalendarFeedFenceRequired is the refused boot's error, naming the
// variable, the docs section and the opt-out.
var errCalendarFeedFenceRequired = errors.New("calendar-feed restore fence required")

// enforceCalendarFeedRestoreFence is mustEnforceCalendarFeedRestoreFence
// without the exit. A refused boot writes nothing: Enforce's unanchored path
// disarms and stamps the database, and a stamp from a boot that never served
// would cost every owner a sign-in on the first start after the operator
// mounts the fence. A fence that reads but cannot be written is only found
// inside the pass, so without the opt-out the pass runs as EnforceRequired,
// which refuses that fence before its first write too (WEB-427).
func enforceCalendarFeedRestoreFence(ctx context.Context, fence *services.CalendarFeedRestoreFence, optOut bool) (services.CalendarFeedRestoreFenceOutcome, error) {
	enforce := fence.EnforceRequired
	if optOut {
		enforce = fence.Enforce
	}
	outcome, err := enforce(ctx)
	if err != nil {
		return outcome, fmt.Errorf("calendar-feed restore fence failed: %w", err) // codecov:ignore -- reachable only when the DB fails between migration and this first read
	}
	if outcome.Unanchored && !optOut {
		return outcome, calendarFeedFenceRefusal(outcome.UnanchoredCause)
	}
	return outcome, nil
}

func calendarFeedFenceRefusal(cause error) error {
	return fmt.Errorf("%w (%v): refusing to start. Mount a persistent directory that is NOT part of any database backup and point %s at a file inside it, using an absolute path (docs/self-hosted.md → Calendar Feed Restore Fence). Without it a restored backup cannot be told from the database it replaced, and the restore would revive calendar feeds, signed-out sessions, replaced passwords, removed authenticators, unlinked SSO identities and removed webhook endpoints. To start anyway and accept that, set %s=true",
		errCalendarFeedFenceRequired, cause, security.CalendarFeedFencePathEnv, calendarFeedFenceOptOutEnv)
}

// mustEnforceCalendarFeedKeyRotation runs the boot-time calendar-feed
// key-rotation sentinel. On a boot where SECRET_KEY (or the feed-MAC label set)
// changed since the previous one it clears EVERY armed feed row, so returning to
// an older key cannot revive a leaked subscribe URL; on a boot where no epoch is
// stored at all — an upgrade past the sentinel arrives holding legacy pre-032
// rows and no record of the key that minted them — it clears the MAC-less
// rows, whose key-independent bcrypt hashes would otherwise keep a leaked
// subscribe URL alive. The decision logic lives (tested) in
// services.CalendarFeedRotationSentinel; this wrapper only wires repositories,
// fails the boot hard on an error, and prints the operator-facing line.
func mustEnforceCalendarFeedKeyRotation(repositories *db.Repositories, secretKey []byte) {
	ctx, cancel := bootPassContext()
	defer cancel()
	sentinel := services.NewCalendarFeedRotationSentinel(repositories.AppState, repositories.Users, secretKey)
	outcome, err := sentinel.Enforce(ctx)
	if err != nil {
		log.Fatalf("calendar-feed key-rotation check failed: %s", logsafe.BootError(err)) // codecov:ignore -- reachable only when the DB fails between migration and this first read
	}
	if message := calendarFeedRotationStartupMessage(outcome); message != "" {
		log.Print(message)
	}
}

// codecov:ignore:start -- main() wiring; the decisions are tested through readCalendarFeedSwitch and settle, and log.Fatal exits the test binary

// mustReadCalendarFeedSwitch reads whether this server had a feed link before
// the switch existed. It runs before the passes that may clear every link.
func mustReadCalendarFeedSwitch(repositories *db.Repositories) calendarFeedSwitchBoot {
	ctx, cancel := bootPassContext()
	defer cancel()
	boot, err := readCalendarFeedSwitch(ctx, repositories)
	if err != nil {
		log.Fatalf("calendar-feed switch check failed: %s", logsafe.BootError(err))
	}
	return boot
}

// mustSettleCalendarFeedSwitch records that reading once the restore fence has
// passed, prints the warning an enabled feed owes, and returns the switch.
func mustSettleCalendarFeedSwitch(boot calendarFeedSwitchBoot, fence services.CalendarFeedRestoreFenceOutcome, choice *bool) bool {
	ctx, cancel := bootPassContext()
	defer cancel()
	outcome, err := boot.settle(ctx, fence, choice)
	if err != nil {
		log.Fatalf("calendar-feed switch check failed: %s", logsafe.BootError(err))
	}
	if message := calendarFeedSwitchStartupMessage(outcome); message != "" {
		log.Print(message)
	}
	return outcome.Enabled
}

// codecov:ignore:end

// mustLoadAuthSessionEpoch returns the session epoch the server mints and
// checks every auth token under, creating it on the first boot that finds none
// (an upgrade: every session minted before the claim existed ends once). It
// must run after the restore fence pass. The decision logic lives (tested) in
// loadAuthSessionEpoch.
func mustLoadAuthSessionEpoch(repositories *db.Repositories) string {
	ctx, cancel := bootPassContext()
	defer cancel()
	epoch, message, err := loadAuthSessionEpoch(ctx, repositories.AppState)
	if err != nil {
		log.Fatal(logsafe.BootError(err)) // codecov:ignore -- log.Fatal exits the test binary; the refusal is tested through loadAuthSessionEpoch
	}
	if message != "" {
		log.Print(message)
	}
	return epoch
}

// loadAuthSessionEpoch is mustLoadAuthSessionEpoch without the exit. The epoch
// is never empty on a nil error.
func loadAuthSessionEpoch(ctx context.Context, store interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key string, value string) error
	SetIfAbsent(ctx context.Context, key string, value string) (bool, error)
}) (string, string, error) {
	epoch, created, err := services.LoadAuthSessionEpoch(ctx, store)
	if err != nil {
		return "", "", fmt.Errorf("auth session epoch failed: %w", err)
	}
	if epoch == "" {
		return "", "", errors.New("auth session epoch failed: empty epoch") // codecov:ignore -- defensive: services.LoadAuthSessionEpoch returns only a validated non-empty epoch on a nil error, so no store can reach this
	}
	if created {
		return epoch, "auth session epoch created: sessions issued before it are signed out once", nil
	}
	return epoch, "", nil
}

// mustProbeDatabaseWritable refuses a boot over a database that reads but does
// not write. It runs before the restore fence, whose file half would otherwise
// advance ahead of a row write that then fails.
func mustProbeDatabaseWritable(repositories *db.Repositories) {
	ctx, cancel := bootPassContext()
	defer cancel()
	if err := repositories.AppState.ProbeWritable(ctx); err != nil {
		log.Fatalf("the database is readable but refused a write; check that the data volume is writable by the app user (uid 10001) and, under SELinux, labelled for the container: %s", logsafe.BootError(err)) // codecov:ignore -- log.Fatalf exits the process; the refusal itself is TestAppStateProbeWritableCommitsNothingAndRefusesAReadOnlyStore
	}
}

// reportOperatorActionsAtBoot runs the operator journal pass and logs what it
// prints. A failure does not stop the boot: the journal is a record of what
// already happened, so refusing to serve over it would only hide the instance.
// The error is logged and the unreported rows stay for the next start.
func reportOperatorActionsAtBoot(repositories *db.Repositories) {
	ctx, cancel := bootPassContext()
	defer cancel()
	if err := reportOperatorActions(ctx, repositories.OperatorActions, time.Now().UTC(), func(line string) { log.Print(line) }); err != nil {
		log.Printf("operator journal: %s", api.SafeLogError(err)) // codecov:ignore -- reachable only when the DB fails between migration and this pass
	}
}

// mustRenormalizeAuthEmails runs the one-shot boot pass that rewrites auth
// emails stored by the pre-strict normalizer (whole display-name-decorated
// inputs) down to their bare parsed address, so those accounts keep signing in
// under the strict addr-spec rule. The decision logic lives (tested) in
// services.AuthEmailRenormalizer; this wrapper wires repositories, fails the
// boot hard on a storage error, and prints the operator-facing line.
func mustRenormalizeAuthEmails(repositories *db.Repositories) {
	ctx, cancel := bootPassContext()
	defer cancel()
	renormalizer := services.NewAuthEmailRenormalizer(repositories.AppState, repositories.Users)
	outcome, err := renormalizer.Run(ctx)
	if err != nil {
		log.Fatalf("auth email renormalization failed: %s", logsafe.BootError(err)) // codecov:ignore -- reachable only when the DB fails between migration and this first read
	}
	if message := authEmailRenormalizeStartupMessage(outcome); message != "" {
		log.Print(message)
	}
}

// mustRebindFieldCiphertexts converts field ciphertext sealed before context
// binding (only users.totp_secret was ever written that way; the webhook and
// logout-hint columns were bound from their first sealed release)
// into ciphertext bound to its field and account. The pass is keyed on the data,
// not on a recorded flag, so a restored backup with legacy rows is converted on
// the next start. A storage error ends the boot (the next start continues); a
// row no key opens is left untouched, counted in a summary line (a refused
// duplicate or possible transplant also logs its owner id), and does not stop
// the boot: that account's second factor or webhook is then refused, exactly as
// an undecryptable field is refused elsewhere.
//
// A legacy value only the previous key opens is left for
// `ovumcy reencrypt-fields`: a mistyped SECRET_KEY must not take it over. With a
// previous key set, every start then says in one warning how many stored values
// still need it.
func mustRebindFieldCiphertexts(repositories *db.Repositories, secretKey []byte, previous ...[]byte) {
	ctx, cancel := bootPassContext()
	defer cancel()
	var previousSecretKey []byte
	if len(previous) > 0 {
		previousSecretKey = previous[0]
	}
	rebinder := services.NewFieldCiphertextRebinder(repositories.FieldCiphertexts, secretKey).WithPreviousSecretKey(previousSecretKey)
	outcomes, err := rebinder.Run(ctx)
	if err != nil {
		log.Fatalf("field ciphertext conversion failed: %s", logsafe.BootError(err)) // codecov:ignore -- reachable only when the DB fails between migration and this pass
	}
	for _, message := range fieldCiphertextRebindStartupMessages(outcomes) {
		log.Print(message)
	}
	if len(previousSecretKey) == 0 {
		return
	}
	needing, err := rebinder.CountNeedingPreviousKey(ctx)
	if err != nil {
		log.Fatalf("field ciphertext check failed: %s", logsafe.BootError(err)) // codecov:ignore -- reachable only when the DB fails right after the pass above
	}
	unopened := 0
	for _, outcome := range outcomes {
		unopened += outcome.Pending()
	}
	log.Print(previousKeyStartupWarning(needing, unopened, previousSecretKeySetting()))
}

// mustRecordFieldFormat records which stored-field form this server reads, and
// under which key, for `ovumcy reencrypt-fields` to check before it writes.
func mustRecordFieldFormat(repositories *db.Repositories, secretKey []byte) {
	ctx, cancel := bootPassContext()
	defer cancel()
	marker, err := security.FieldFormatMarker(secretKey)
	if err == nil {
		err = repositories.AppState.Set(ctx, models.AppStateKeyFieldCiphertextFormat, marker)
	}
	if err != nil {
		log.Fatalf("recording the field format failed: %s", logsafe.BootError(err)) // codecov:ignore -- reachable only when the DB fails between migration and this pass
	}
}

// previousKeyStartupWarning is the one line a start with a previous key prints.
// setting is the variable that supplied it. unopened counts the values left
// untouched: with none that needs the key, they point at a mistyped one, which
// must not read as a finished rotation.
func previousKeyStartupWarning(needing int, unopened int, setting string) string {
	if needing == 0 && unopened > 0 {
		return fmt.Sprintf("WARNING: %s is set, but it opens no stored field, and %d stored field(s) could not be read. If two-factor sign-in or reminders stopped at the rotation, this is not the key that sealed them: correct it (a key that was read from a file has to come from that same file, through SECRET_KEY_PREVIOUS_FILE) and restart. Otherwise remove it.", setting, unopened)
	}
	if needing == 0 {
		return fmt.Sprintf("WARNING: %s is set and no stored field needs it: remove it now and restart. Keep a copy of that key as long as you keep backups made before the fields were re-encrypted.", setting)
	}
	return fmt.Sprintf("WARNING: %s is set: %d stored field(s) still need it. Run `ovumcy reencrypt-fields`, then remove %s and restart.", setting, needing, setting)
}

// fieldCiphertextRebindStartupMessages renders one operator-facing line per
// column the pass changed or could not read, and nothing for a column whose
// rows were all bound already. Counts only: no key, plaintext, ciphertext or id.
func fieldCiphertextRebindStartupMessages(outcomes []services.FieldRebindOutcome) []string {
	legacyOpens := map[string]bool{}
	for _, column := range services.FieldCiphertextColumns() {
		legacyOpens[column.Name] = column.LegacyPlaintext != nil
	}
	messages := make([]string, 0, len(outcomes))
	for _, outcome := range outcomes {
		if outcome.Rewritten == 0 && outcome.Pending() == 0 && outcome.AwaitingReencrypt == 0 {
			continue
		}
		message := fmt.Sprintf("field encryption: %s: %d row(s) rebound to their account", outcome.Column, outcome.Rewritten)
		if outcome.Pending() > 0 && legacyOpens[outcome.Column] {
			message += fmt.Sprintf(", %d row(s) NOT converted and left untouched (%d unreadable with the current SECRET_KEY, %d changed during the pass, %d not a value this column holds, %d bound to another account or column (possible transplant), %d legacy value(s) shared by several accounts) — see docs/self-hosted.md, Upgrade notes", outcome.Pending(), outcome.Unreadable, outcome.Raced, outcome.Refused, outcome.Transplanted, outcome.Duplicated)
		} else if outcome.Pending() > 0 {
			// This column never opens the unbound format, so a value sealed
			// under another key is counted as refused, never as unreadable.
			message += fmt.Sprintf(", %d row(s) NOT converted and left untouched (%d changed during the pass, %d not bound to this column and account: moved here, damaged, or sealed with another SECRET_KEY, %d bound to another account or column (possible transplant)) — see docs/self-hosted.md, Upgrade notes", outcome.Pending(), outcome.Raced, outcome.Refused, outcome.Transplanted)
		}
		if outcome.AwaitingReencrypt > 0 {
			message += fmt.Sprintf("; %d row(s) in the oldest format, sealed with the previous key, wait for `ovumcy reencrypt-fields`: two-factor sign-in is refused for their accounts until it has run", outcome.AwaitingReencrypt)
		}
		if outcome.ProbesExhausted > 0 {
			message += fmt.Sprintf("; %d unclassified row(s) were not fully searched for another account's binding (probe budget spent), so a transplant among them may be unreported", outcome.ProbesExhausted)
		}
		messages = append(messages, message)
	}
	return messages
}

// recomputeDerivedLutealPhases runs the one-shot boot pass that rewrites the
// derived users.luteal_phase cache under the corrected personalized inference,
// so an account whose logs no longer support an inference stops predicting
// ovulation a day early. The decision logic lives (tested) in
// services.LutealPhaseRecomputer; this wrapper wires repositories and prints the
// operator-facing line.
//
// Deliberately NOT a must* wrapper, unlike the passes above: the column is a
// derived cache with a safe fallback, so a storage error must not turn into an
// instance that will not start. It is logged, the marker stays unwritten, and the
// next boot retries.
func recomputeDerivedLutealPhases(repositories *db.Repositories, location *time.Location) {
	ctx, cancel := bootPassContext()
	defer cancel()
	recomputer := services.NewLutealPhaseRecomputer(repositories.AppState, repositories.Users, repositories.DailyLogs, location)
	outcome, err := recomputer.Run(ctx)
	if err != nil {
		log.Printf("luteal-phase recompute failed: %s (retried on the next start)", api.SafeLogError(err))
	}
	if message := lutealPhaseRecomputeStartupMessage(outcome); message != "" {
		log.Print(message)
	}
}

// calendarFeedRestoreFenceStartupMessage renders the operator-facing startup
// line for the restore fence. It stays quiet ("") only for the one routine case
// — both halves agreed — so a stable banner still means the fence is arming
// each start. Counts only, never a selector or a subscribe URL.
func calendarFeedRestoreFenceStartupMessage(outcome services.CalendarFeedRestoreFenceOutcome) string {
	switch {
	case outcome.Unanchored:
		// Both patterns are single literals on purpose: a pattern assembled from
		// concatenated pieces is invisible to go vet's printf checker, and the
		// locale-format guard refuses one for that reason.
		return fmt.Sprintf("calendar-feed restore fence unavailable (%v): %d armed calendar feed(s) disarmed, the database half of the fence marker dropped, and every start will disarm again; the first start that has the fence back will disarm once more before re-arming, and will sign every owner out, revoke every local password, delete every OIDC identity link and clear every TOTP enrollment, so record each account's OIDC (issuer, subject) pair from the identity provider before it. Mount a persistent directory that is NOT part of any database backup and point CALENDAR_FEED_FENCE_PATH at a file inside it, using an absolute path — a relative one is refused at startup, by this server and by the operator CLI alike (see docs/self-hosted.md → Calendar Feed Restore Fence); without it a restored backup cannot be told from the database it replaced. CALENDAR_FEED_FENCE_OPTOUT is set, so this instance runs anyway and a restore here can revive signed-out sessions, replaced passwords, removed authenticators, unlinked SSO identities, removed webhook endpoints and a calendar feed that was turned off (keep CALENDAR_FEED_ENABLED=false set to hold it off)", outcome.UnanchoredCause, outcome.DisarmedFeeds)
	case outcome.UnanchoredHistory:
		// Ahead of the plain ContinuityBroken line below, because this outcome
		// sets both flags and only this text explains a disarm on a start where
		// nothing was restored and no two markers disagreed.
		return fmt.Sprintf("calendar-feed restore fence armed for the first time on a database that had already run without one: %d armed calendar feed(s) disarmed; owners re-generate subscribe URLs from settings. This is expected on the first start after you mounted the fence, and it is not a restore — while the fence was unavailable, nothing outside the database recorded a revocation, so a backup taken then cannot be told from the database it would replace. Later starts disarm nothing. Every owner was signed out (%d account(s)), %d stored webhook endpoint(s) were cleared, %d local password(s) were revoked, %d OIDC identity link(s) were deleted and %d second-factor enrollment(s) were cleared for the same reason, with no restore behind it. %d stored provider sign-out record(s) were deleted with the sessions they belonged to. No owner has a sign-in path left, so run `ovumcy reset-password <email> --full` for each account and, under OIDC_LOGIN_MODE=oidc_only, `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` (take the pair from the identity provider and confirm the subject there; a copy of the oidc_identities table from before this start is a hint only, and a link an intruder added would be re-created from it); owners then re-enroll TOTP, re-link SSO (outside oidc_only) and re-enter a webhook URL in settings", outcome.DisarmedFeeds, outcome.Revoked.Sessions, outcome.Revoked.WebhookEndpoints, outcome.Revoked.LocalSignIns, outcome.Revoked.OIDCIdentities, outcome.Revoked.SecondFactors, outcome.Revoked.OIDCLogoutStates)
	case outcome.ContinuityBroken:
		return fmt.Sprintf("calendar-feed restore fence: this database is not the one this instance last wrote (backup restore, or a recreated fence): %d armed calendar feed(s) disarmed; owners re-generate subscribe URLs from settings. Every owner was signed out (%d account(s)), %d stored webhook endpoint(s) were cleared, %d local password(s) were revoked, %d OIDC identity link(s) were deleted and %d second-factor enrollment(s) were cleared, because a restore rolls back sign-outs, password resets, unlinked identities, removed authenticators and webhook removals made after the backup. %d stored provider sign-out record(s) were deleted with the sessions they belonged to. A restore leaves no self-service sign-in: no owner has a sign-in path left, so run `ovumcy reset-password <email> --full` for each account and, under OIDC_LOGIN_MODE=oidc_only, `ovumcy link-oidc-identity <email> --issuer <issuer> --subject <subject>` (confirm the subject with the identity provider; the backup's oidc_identities table is a hint only, and a link an intruder added would be re-created from it); owners then re-enroll TOTP, re-link SSO (outside oidc_only) and re-enter a webhook URL in settings", outcome.DisarmedFeeds, outcome.Revoked.Sessions, outcome.Revoked.WebhookEndpoints, outcome.Revoked.LocalSignIns, outcome.Revoked.OIDCIdentities, outcome.Revoked.SecondFactors, outcome.Revoked.OIDCLogoutStates)
	case outcome.FirstBoot:
		return "calendar-feed restore fence armed: a later restore of a backup taken before a revocation will disarm calendar feeds automatically"
	}
	return ""
}

// calendarFeedRotationStartupMessage renders the operator-facing startup line
// for a detected rotation, and stays quiet ("") for the routine cases — a new
// installation's first boot and an unchanged key — so the startup banner is
// stable run to run. The one first boot that does speak is an upgrade that
// brought MAC-less feeds with it: those are disarmed rather than adopted as a
// baseline, and their owners have to be told why a subscribe URL stopped
// answering.
func calendarFeedRotationStartupMessage(outcome services.CalendarFeedRotationOutcome) string {
	if outcome.FirstBoot {
		if outcome.DisarmedFeeds == 0 {
			return ""
		}
		return fmt.Sprintf("calendar-feed key epoch recorded for the first time: %d legacy calendar feed(s) predating the keyed MAC disarmed, because nothing records which SECRET_KEY minted them; owners re-generate subscribe URLs from settings", outcome.DisarmedFeeds)
	}
	if !outcome.RotationDetected {
		return ""
	}
	if outcome.DisarmedFeeds == 0 {
		return "SECRET_KEY rotation detected: no armed calendar feeds to disarm"
	}
	return fmt.Sprintf("SECRET_KEY rotation detected: %d armed calendar feed(s) disarmed; owners re-generate subscribe URLs from settings", outcome.DisarmedFeeds)
}

// authEmailRenormalizeStartupMessage renders the operator-facing startup line
// for the one-shot email repair, and stays quiet ("") when there was nothing
// to do — the startup banner must be stable run to run. Counts only, never
// addresses: emails must not reach logs.
func authEmailRenormalizeStartupMessage(outcome services.AuthEmailRenormalizeOutcome) string {
	if outcome.AlreadyDone {
		return ""
	}
	skipped := outcome.SkippedConflicts + outcome.SkippedUnrenormalizable
	if outcome.Renormalized == 0 && skipped == 0 {
		return ""
	}
	if skipped == 0 {
		return fmt.Sprintf("auth email repair: %d stored email(s) rewritten to their bare address", outcome.Renormalized)
	}
	return fmt.Sprintf("auth email repair: %d stored email(s) rewritten to their bare address, %d left for operator review (duplicate mailbox or unparseable) — see docs/self-hosted.md, Troubleshooting", outcome.Renormalized, skipped)
}

// lutealPhaseRecomputeStartupMessage renders the operator-facing startup line
// for the one-shot luteal-phase recompute, and stays quiet ("") when there was
// nothing to do — the startup banner must be stable run to run. Counts only:
// a per-account estimate is health data and must not reach logs.
func lutealPhaseRecomputeStartupMessage(outcome services.LutealPhaseRecomputeOutcome) string {
	if outcome.AlreadyDone {
		return ""
	}
	if outcome.Corrected == 0 && outcome.Failed == 0 {
		return ""
	}
	if outcome.Failed == 0 {
		return fmt.Sprintf("luteal-phase recompute: %d stored estimate(s) corrected", outcome.Corrected)
	}
	return fmt.Sprintf("luteal-phase recompute: %d stored estimate(s) corrected, %d account(s) could not be read or written — retried on the next start, and a count that repeats across starts is a durable fault to investigate", outcome.Corrected, outcome.Failed)
}

func mustNewI18nManager(defaultLanguage string) *i18n.Manager {
	i18nManager, err := i18n.NewManager(defaultLanguage) // codecov:ignore -- main() composition-root wiring; runs only in the binary (exercised by e2e).
	if err != nil {
		log.Fatalf("i18n init failed: %s", logsafe.BootError(err)) // codecov:ignore -- log.Fatalf exits the test binary; the unsupported-default refusal is TestNewManagerRefusesAnUnsupportedDefault
	}
	return i18nManager
}

// newHandlerFromConfig builds the handler and hands it every setting the runtime
// config resolved for it. It is split out of mustNewHandler so a test drives the
// same constructor the binary does and can prove no setting is dropped on the way.
func newHandlerFromConfig(config runtimeConfig, i18nManager *i18n.Manager, dependencies api.Dependencies) (*api.Handler, error) {
	handler, err := api.NewHandler(config.SecretKey, config.Location, i18nManager, config.CookieSecure, dependencies)
	if err != nil {
		return nil, err
	}
	if err := handler.SetRememberMeTTLDays(config.RememberMeTTLDays); err != nil {
		return nil, err
	}
	if err := handler.SetSessionIdleTimeouts(config.SessionIdleTimeout, config.RememberMeIdleTimeout); err != nil {
		return nil, err
	}
	if err := handler.SetPublicBaseURL(config.PublicBaseURL); err != nil {
		return nil, err
	}
	handler.SetRequireTOTP(config.RequireTOTP)
	handler.SetAcceptNextTOTPCode(config.TOTPAcceptNextCode)
	// The instance host is one of the words a password may not contain.
	services.ConfigurePasswordPolicyInstanceHost(config.PublicBaseURL)
	return handler, nil
}

func mustNewHandler(config runtimeConfig, i18nManager *i18n.Manager, dependencies api.Dependencies) *api.Handler {
	handler, err := newHandlerFromConfig(config, i18nManager, dependencies) // codecov:ignore -- main() composition-root wiring; runs only in the binary (exercised by e2e).
	if err != nil {
		log.Fatalf("handler init failed: %s", logsafe.BootError(err)) // codecov:ignore -- log.Fatalf exits the test binary; the refusals are TestNewHandlerFromConfigHandsTheLifetimeToTheHandler
	}
	// Cache-bust versioned static asset URLs (?v=<token>) so a new build
	// invalidates stale JS/CSS without operator action; resolveAssetVersion
	// falls back ldflags → VCS revision → process start, so even a `go run`
	// deployment never serves a shared constant token across builds.
	handler.SetAssetVersion(resolveAssetVersion()) // codecov:ignore -- main() composition-root wiring; runs only in the binary (exercised by e2e).
	return handler
}

// installGracefulShutdown wires SIGINT/SIGTERM to a graceful stop. served
// must be closed once app.Listen (inside runServer) returns, for any reason —
// it bounds retryShutdown so a signal arriving after the server already
// exited doesn't spin.
//
// It returns both the stop function (to release the signal registration on
// exit) AND the signal context. The context is observed by the optional
// reminder scheduler so it stops on the SAME SIGINT/SIGTERM that stops the
// server. The scheduler only reads that context — it NEVER references served,
// the fiber app, or app shutdown, so it stays entirely clear of the boot-window
// shutdown race that retryShutdown/served exist to bridge.
func installGracefulShutdown(app *fiber.App, served <-chan struct{}) (context.Context, context.CancelFunc) {
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		retryShutdown(app, shutdownCtx, served)
	}()
	return sigCtx, stopSignals
}

// shutdownRetryInterval is how often retryShutdown re-attempts the graceful
// stop while it is still being silently no-oped in the boot window. It is a
// named constant (not an inline literal) so the retry loop and the tests that
// drive it deterministically share one source of truth.
const shutdownRetryInterval = 20 * time.Millisecond

// retryShutdown calls app.ShutdownWithContext until it takes effect.
// fasthttp's ShutdownWithContext silently no-ops ("if s.ln == nil { return
// nil }") when called before Serve has registered the listener — the boot
// window between fiber's net.Listen and fasthttp registering it, which fiber
// v3's own OnListen hook fires strictly *before* (listen.go: runOnListenHooks
// precedes app.server.Serve(ln)). A single call can silently lose the stop
// request in that window; retrying until served closes (Listen has returned,
// so either the stop already landed or there's nothing left to stop) bridges
// it without slowing down the common, non-racing case.
func retryShutdown(app *fiber.App, ctx context.Context, served <-chan struct{}) {
	retryShutdownFunc(app.ShutdownWithContext, ctx, served, shutdownRetryInterval)
}

// retryShutdownFunc is the interval-driven retry loop behind retryShutdown,
// with the shutdown call and tick interval injected. Production passes
// app.ShutdownWithContext and shutdownRetryInterval, so retryShutdown's
// behavior is byte-for-byte unchanged; the seam exists purely so tests can
// exercise the retry/log/terminate contract deterministically. A stub
// shutdown func lets the error-branch test force a persistent failure without
// depending on real fasthttp accept timing (whether the raw connection is
// counted as open at the instant of the stop call) — the race that made
// TestRetryShutdownLogsPersistentShutdownError flaky under load.
func retryShutdownFunc(shutdown func(context.Context) error, ctx context.Context, served <-chan struct{}, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := shutdown(ctx); err != nil {
			log.Printf("server shutdown failed: %s", api.SafeLogError(err))
			return
		}
		select {
		case <-served:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// bootstrapOptionsUnderEpoch is bootstrapOptions plus the session epoch the boot
// loaded after the restore fence pass.
func bootstrapOptionsUnderEpoch(config runtimeConfig, authSessionEpoch string) bootstrap.Options {
	options := bootstrapOptions(config)
	options.AuthSessionEpoch = authSessionEpoch
	return options
}

// bootstrapOptions maps the runtime configuration onto the dependency-build
// options. It is its own function so the mapping is testable: the two logout
// budgets read from two different configuration pairs, and wiring the
// per-account limiter from the per-IP pair is exactly the defect this
// separation closes (docs/security/auth-policy-and-rate-limits.md).
func bootstrapOptions(config runtimeConfig) bootstrap.Options {
	return bootstrap.Options{
		RegistrationMode: config.RegistrationMode,
		OIDCConfig:       config.OIDC,
		LoginAttempts:    bootstrap.AttemptLimit{Max: config.RateLimits.LoginMax, Window: config.RateLimits.LoginWindow},
		RecoveryAttempts: bootstrap.AttemptLimit{Max: config.RateLimits.ForgotPasswordMax, Window: config.RateLimits.ForgotPasswordWindow},
		// The ACCOUNT pair, never LogoutMax/LogoutWindow: those size the per-IP
		// edge limiter in server.go.
		LogoutAttempts:  &bootstrap.AttemptLimit{Max: config.RateLimits.LogoutAccountMax, Window: config.RateLimits.LogoutAccountWindow},
		AuditLogEnabled: config.AuditLogEnabled,
		// The same flag that decides whether the scheduler runs decides what the
		// settings surface may claim about webhook delivery.
		OutboundDeliveryEnabled:      config.ReminderScheduler.Enabled,
		CalendarFeedEnabled:          config.CalendarFeedServed,
		WebhookBlockPrivateAddresses: config.WebhookBlockPrivate,
		WebhookURLPolicy:             config.WebhookURLPolicy,
		PreviousSecretKey:            []byte(config.SecretKeyPrevious),
	}
}
