// Command mutationselect stands in for `go` while gremlins runs, so that each
// mutant is judged only by the tests that execute the mutated code.
//
// gremlins v0.6.0 judges every mutant with the whole package suite and has no
// flag to narrow it. The internal/api suite takes about 30 minutes and
// internal/services about 9 (2026-12-28), so a baseline of their 7200
// candidates needed some 270 runner hours, and every shard ran into a limit. A
// test that never executes the mutated code cannot notice the mutant, so
// leaving it out changes the cost and not the verdict.
//
// scripts/mutation.sh installs this command as `go` in front of PATH. It acts
// on the two calls gremlins makes and passes every other one through:
//
//   - the coverage pass (`go test ... -coverprofile F ./pkg/...`): every test
//     runs in a process of its own, several at a time, which gives the profile
//     gremlins asked for and, beside it, an index of the tests behind each
//     block of code;
//   - a mutant's run (`go test ... -failfast .`): the mutated file is compared
//     with the original, and the index names the tests to run. A mutant that
//     cannot be placed runs the whole suite.
//
// Settings come from the environment, because gremlins owns the command line:
// MUTATION_REAL_GO (the go command), MUTATION_PACKAGE_DIR (the unmutated
// package), MUTATION_INDEX (the index file), MUTATION_SELECTION_LOG (what each
// mutant ran), MUTATION_SKIP_TESTS (a -skip pattern, may be empty).
package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
)

type settings struct {
	realGo, packageDir, index, log, skip string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "mutationselect: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	config, err := loadSettings()
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "test" {
		if at := slices.Index(args, "-coverprofile"); at >= 0 && at+1 < len(args) {
			return buildIndex(config, args[at+1])
		}
		if slices.Contains(args, "-failfast") {
			args = selectTests(config, args)
		}
	}
	return syscall.Exec(config.realGo, append([]string{config.realGo}, args...), os.Environ())
}

func loadSettings() (settings, error) {
	config := settings{
		realGo:     os.Getenv("MUTATION_REAL_GO"),
		packageDir: os.Getenv("MUTATION_PACKAGE_DIR"),
		index:      os.Getenv("MUTATION_INDEX"),
		log:        os.Getenv("MUTATION_SELECTION_LOG"),
		skip:       os.Getenv("MUTATION_SKIP_TESTS"),
	}
	if config.realGo == "" || config.packageDir == "" || config.index == "" || config.log == "" {
		return settings{}, errors.New("MUTATION_REAL_GO, MUTATION_PACKAGE_DIR, MUTATION_INDEX and MUTATION_SELECTION_LOG must be set")
	}
	return config, nil
}

// logLine appends one line to the log. Several mutants run at once; an append
// of one short line does not interleave.
func logLine(config settings, format string, args ...any) {
	file, err := os.OpenFile(config.log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(file, format+"\n", args...)
	_ = file.Close()
}
