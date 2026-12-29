package main

import (
	"net"
	"strconv"
	"strings"
	"testing"
)

const unknownArgument = "resett-password"

func freeLoopbackPort(t *testing.T) (net.Listener, string) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
}

// Beside a running server a mistyped command is refused before any start step.
func TestAnUnknownArgumentBesideARunningServerStartsNothing(t *testing.T) {
	_, port := freeLoopbackPort(t)
	t.Setenv("LISTEN_ADDRESS", "127.0.0.1")
	t.Setenv("PORT", port)

	handled, err := tryRunCLICommandWithHandlers([]string{unknownArgument, "owner@example.com"}, cliCommandHandlers{})
	if !handled || err == nil {
		t.Fatalf("got (%t, %v), want a refusal", handled, err)
	}
	if !strings.Contains(err.Error(), "--help") || strings.Contains(err.Error(), unknownArgument) {
		t.Fatalf("the refusal must point at --help and not repeat the argument: %v", err)
	}
}

// Where a server can start, an unknown argument has never stopped it, and does
// not now: a deployment that passes one keeps starting, with a warning.
func TestAnUnknownArgumentDoesNotStopAServerThatCanStart(t *testing.T) {
	listener, port := freeLoopbackPort(t)
	if err := listener.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	t.Setenv("LISTEN_ADDRESS", "127.0.0.1")
	t.Setenv("PORT", port)
	logged := captureBootLog(t)

	if handled, err := tryRunCLICommandWithHandlers([]string{unknownArgument}, cliCommandHandlers{}); handled || err != nil {
		t.Fatalf("got (%t, %v), want the start to go on", handled, err)
	}
	if !strings.Contains(logged.String(), "WARNING: the first argument is not an ovumcy command") || strings.Contains(logged.String(), unknownArgument) {
		t.Fatalf("want one warning that does not repeat the argument, got %q", logged.String())
	}
	again, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		t.Fatalf("the check left the address in use: %v", err)
	}
	_ = again.Close()
}

func TestAnArgumentTheStartItselfJudgesIsLeftToIt(t *testing.T) {
	logged := captureBootLog(t)
	for name, testCase := range map[string]struct{ argument, port string }{
		"a blank argument": {" ", "8080"},
		"an unusable PORT": {unknownArgument, "not-a-port"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("LISTEN_ADDRESS", "")
			t.Setenv("PORT", testCase.port)
			if handled, err := tryRunCLICommandWithHandlers([]string{testCase.argument}, cliCommandHandlers{}); handled || err != nil {
				t.Fatalf("got (%t, %v), want the start to go on", handled, err)
			}
		})
	}
	if logged.Len() != 0 {
		t.Fatalf("nothing was to be said, got %q", logged.String())
	}
}
