package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// testTimeout ends one test that hangs; the slowest takes about 15 seconds.
const testTimeout = 10 * time.Minute

// block is one coverable span of a file and the tests that executed it, as
// positions in Index.Tests.
type block struct {
	StartLine, StartCol, EndLine, EndCol int
	Tests                                []int
}

// Index names the tests behind every executed block, by file base name.
type Index struct {
	Tests []string
	Files map[string][]block
}

// coverage collects the profiles of single tests: the tests behind each
// executed block, keyed by the profile line without its count.
type coverage struct {
	mu     sync.Mutex
	blocks map[string][]int
	failed []string
}

var testName = regexp.MustCompile(`^(Test|Example|Fuzz)[\p{L}\p{N}_]*$`)

// buildIndex answers gremlins' coverage pass: it writes the profile gremlins
// asked for and the index the mutants' runs read.
func buildIndex(config settings, profile string) error {
	work, err := os.MkdirTemp("", "mutationselect-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()

	binary := filepath.Join(work, "suite.test")
	compile := exec.Command(config.realGo, "test", "-run=^$", "-vet=off", "-cover", "-o", binary, ".")
	compile.Dir = config.packageDir
	if out, err := compile.CombinedOutput(); err != nil {
		return fmt.Errorf("compile the suite: %w\n%s", err, out)
	}
	tests, err := listTests(config, binary)
	if err != nil {
		return err
	}
	covered := runEachTest(config, binary, work, tests)
	// A few tests may fail on their own; more than that is a broken machine,
	// and an index built on it would call mutants survivors for no reason.
	if len(covered.failed)*20 > len(tests) {
		return fmt.Errorf("%d of %d tests failed, the first: %s", len(covered.failed), len(tests), covered.failed[0])
	}
	index, err := newIndex(tests, covered.blocks)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(index)
	if err != nil {
		return err
	}
	if err := os.WriteFile(config.index, encoded, 0o600); err != nil {
		return err
	}
	logLine(config, "index: %d tests, %d executed blocks, %d tests failed and are left out", len(tests), len(covered.blocks), len(covered.failed))
	return os.WriteFile(profile, mergedProfile(covered.blocks), 0o600)
}

func listTests(config settings, binary string) ([]string, error) {
	list := exec.Command(binary, "-test.list", ".*")
	list.Dir = config.packageDir
	out, err := list.Output()
	if err != nil {
		return nil, fmt.Errorf("list the tests: %w", err)
	}
	var tests []string
	for _, line := range strings.Split(string(out), "\n") {
		if name := strings.TrimSpace(line); testName.MatchString(name) {
			tests = append(tests, name)
		}
	}
	if len(tests) == 0 {
		return nil, fmt.Errorf("%s has no tests", config.packageDir)
	}
	slices.Sort(tests)
	return tests, nil
}

func runEachTest(config settings, binary, work string, tests []string) *coverage {
	covered := &coverage{blocks: map[string][]int{}}
	next := make(chan int)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Go(func() {
			for test := range next {
				profile := filepath.Join(work, fmt.Sprintf("%d.cover", test))
				err := runTest(config, binary, profile, tests[test])
				covered.add(config, test, tests[test], profile, err)
				_ = os.Remove(profile)
			}
		})
	}
	for test := range tests {
		next <- test
	}
	close(next)
	wg.Wait()
	return covered
}

func runTest(config settings, binary, profile, name string) error {
	args := []string{"-test.run", "^" + name + "$", "-test.timeout", testTimeout.String(), "-test.coverprofile", profile}
	if config.skip != "" {
		args = append(args, "-test.skip", config.skip)
	}
	run := exec.Command(binary, args...)
	run.Dir = config.packageDir
	return run.Run()
}

// add records one test's profile. A test that fails on its own unmutated code
// would "kill" every mutant it runs for, so it is left out.
func (c *coverage) add(config settings, test int, name, profile string, failure error) {
	var executed []string
	if failure == nil {
		executed, failure = executedBlocks(profile)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if failure != nil {
		c.failed = append(c.failed, name)
		logLine(config, "left out: %s: %v", name, failure)
		return
	}
	for _, key := range executed {
		c.blocks[key] = append(c.blocks[key], test)
	}
}

// executedBlocks reads the profile lines with a count above zero, without it.
func executedBlocks(profile string) ([]string, error) {
	file, err := os.Open(profile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	var keys []string
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		line := lines.Text()
		at := strings.LastIndexByte(line, ' ')
		if strings.HasPrefix(line, "mode:") || at < 0 || line[at+1:] == "0" {
			continue
		}
		keys = append(keys, line[:at])
	}
	return keys, lines.Err()
}

func newIndex(tests []string, blocks map[string][]int) (Index, error) {
	index := Index{Tests: tests, Files: map[string][]block{}}
	for key, executedBy := range blocks {
		file, span, _ := strings.Cut(key, ":")
		var b block
		var statements int
		if _, err := fmt.Sscanf(span, "%d.%d,%d.%d %d", &b.StartLine, &b.StartCol, &b.EndLine, &b.EndCol, &statements); err != nil {
			return Index{}, fmt.Errorf("coverage profile line %q: %w", key, err)
		}
		b.Tests = executedBy
		name := path.Base(file)
		index.Files[name] = append(index.Files[name], b)
	}
	return index, nil
}

func mergedProfile(blocks map[string][]int) []byte {
	keys := make([]string, 0, len(blocks))
	for key := range blocks {
		keys = append(keys, key+" 1\n")
	}
	slices.Sort(keys)
	return []byte("mode: set\n" + strings.Join(keys, ""))
}
