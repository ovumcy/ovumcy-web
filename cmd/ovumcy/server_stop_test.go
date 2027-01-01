package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

const stopTestDeadline = 30 * time.Second

// serveHeldRequest runs the server with one request its handler holds until
// release closes, and returns once the handler has it.
func serveHeldRequest(t *testing.T, ctx context.Context, stopBudget time.Duration) (release chan struct{}, answered chan string, returned chan error) {
	t.Helper()
	release, answered, returned = make(chan struct{}), make(chan string, 1), make(chan error, 1)
	entered := make(chan struct{})
	app := fiber.New()
	app.Get("/held", func(c fiber.Ctx) error {
		close(entered)
		<-release
		return c.SendString("saved")
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { returned <- runServer(ctx, app, listener, stopBudget) }()
	go func() {
		client := &http.Client{Timeout: stopTestDeadline}
		response, err := client.Get("http://" + listener.Addr().String() + "/held")
		if err != nil {
			answered <- err.Error()
			return
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		answered <- string(body)
	}()
	select {
	case <-entered:
	case <-time.After(stopTestDeadline):
		t.Fatal("the request never reached its handler")
	}
	return release, answered, returned
}

func waitForServer(t *testing.T, returned <-chan error) {
	t.Helper()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatalf("runServer: %v", err)
		}
	case <-time.After(stopTestDeadline):
		t.Fatal("runServer did not return after the stop")
	}
}

// main closes the database once runServer returns, so a request still running
// then would lose its save.
func TestAStopWaitsForAnOpenRequest(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	release, answered, returned := serveHeldRequest(t, ctx, stopTestDeadline)

	stop()
	select {
	case err := <-returned:
		close(release)
		t.Fatalf("runServer returned (%v) while a request was still running", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	waitForServer(t, returned)
	if body := <-answered; body != "saved" {
		t.Fatalf("the open request got %q, want its answer", body)
	}
}

func TestAStopGivesUpOnAnOpenRequestAtItsLimit(t *testing.T) {
	logged := captureBootLog(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	release, _, returned := serveHeldRequest(t, ctx, 200*time.Millisecond)
	defer close(release)

	stop()
	waitForServer(t, returned)
	if !strings.Contains(logged.String(), "requests still open after 200ms are cut off") {
		t.Fatalf("the stop does not say that it cut a request off: %q", logged.String())
	}
}

// A signal can arrive between the start of the scheduler and the first accept.
func TestAStopBeforeTheServerServesEndsIt(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	returned := make(chan error, 1)
	go func() { returned <- runServer(ctx, fiber.New(), listener, serverStopBudget) }()
	waitForServer(t, returned)
}

// os.Process delivers only os.Kill on windows, so this one runs on Linux.
func TestSIGTERMStopsTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself SIGTERM on windows")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	release, answered, returned := serveHeldRequest(t, ctx, stopTestDeadline)

	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatalf("find own process: %v", err)
	}
	if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	<-ctx.Done()
	close(release)
	waitForServer(t, returned)
	if body := <-answered; body != "saved" {
		t.Fatalf("the open request got %q, want its answer", body)
	}
}

func TestATakenPortClosesTheDatabase(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "taken-port.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	taken, _ := freeLoopbackPort(t)

	if listener, err := listenOrCloseDatabase(database, fiber.NetworkTCP4, taken.Addr().String()); err == nil {
		_ = listener.Close()
		t.Fatal("a taken address was handed out twice")
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("database.DB: %v", err)
	}
	if err := pool.Ping(); err == nil {
		t.Fatal("the database is still open after a start that cannot serve")
	}
}

func TestAFreePortIsTakenWithTheDatabaseOpen(t *testing.T) {
	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "free-port.db")})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	pool, err := database.DB()
	if err != nil {
		t.Fatalf("database.DB: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	listener, err := listenOrCloseDatabase(database, fiber.NetworkTCP4, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on a free port: %v", err)
	}
	defer func() { _ = listener.Close() }()
	if again, err := net.Listen("tcp4", listener.Addr().String()); err == nil {
		_ = again.Close()
		t.Fatal("the address is still free after the server took it")
	}
	if err := pool.Ping(); err != nil {
		t.Fatalf("the database of a server about to serve is closed: %v", err)
	}
}

// The built binary is started on a taken port with the scheduler due at once: a
// start that cannot serve must run no reminder pass, and a pass marks its day.
func TestAServerThatCannotServeSendsNoReminders(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess boot test skipped under -short")
	}
	taken, _ := freeLoopbackPort(t)
	dbPath := filepath.Join(t.TempDir(), "taken-port-start.db")
	env := map[string]string{
		"DB_DRIVER":                  "sqlite",
		"DB_PATH":                    dbPath,
		"SECRET_KEY":                 strings.Repeat("0123456789abcdef", 4),
		"SECRET_KEY_ALLOW_WEAK":      "true",
		"LISTEN_ADDRESS":             "127.0.0.1",
		"PORT":                       strconv.Itoa(taken.Addr().(*net.TCPAddr).Port),
		"CALENDAR_FEED_FENCE_PATH":   "",
		"CALENDAR_FEED_FENCE_OPTOUT": "true",
		"REMINDER_SCHEDULER_ENABLED": "true",
		"REMINDER_SCHEDULER_HOUR":    "0",
	}
	binary := buildOvumcyBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary)
	cmd.Env = filteredOSEnv(env)
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exitErr) || !strings.Contains(string(output), "server exited") {
		t.Fatalf("the start must fail on the taken port, got %v (%v)\n%s", err, ctx.Err(), output)
	}

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: dbPath})
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { closeDatabase(database) })
	day, ran, err := db.NewRepositories(database).AppState.Get(context.Background(), models.AppStateKeyLastReminderRunDate)
	if err != nil {
		t.Fatalf("read the last reminder day: %v", err)
	}
	if ran {
		t.Fatalf("a server that could not serve ran the reminders of %s\n%s", day, output)
	}
}
