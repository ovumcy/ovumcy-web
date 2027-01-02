package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestTheGateAnswersOnlyForACommittedChange walks one small repository through
// the states a branch can be in when the gate is asked.
func TestTheGateAnswersOnlyForACommittedChange(t *testing.T) {
	t.Chdir(t.TempDir())
	git := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	refuses := func(base, want string) {
		t.Helper()
		files, err := committedChange(base)
		if err == nil {
			t.Fatalf("the gate would judge %d file(s) against %s, want a refusal that says %q", files, base, want)
		}
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal = %q, want it to say %q", err, want)
		}
	}
	judges := func(base string, want int) {
		t.Helper()
		files, err := committedChange(base)
		if err != nil || files != want {
			t.Fatalf("committedChange(%s) = %d, %v; want %d file(s) and no refusal", base, files, err, want)
		}
	}

	git("init", "--quiet", "--initial-branch=main")
	git("config", "user.name", "test")
	git("config", "user.email", "test@example.com")
	git("config", "commit.gpgsign", "false")
	git("config", "core.hooksPath", "none")
	write("logic.go", "package p\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "base")
	git("switch", "--quiet", "--create", "change")
	refuses("main", "since main change no file")

	write("logic.go", "package p\n\nvar changed = 1\n")
	refuses("main", "logic.go")
	git("commit", "--quiet", "-a", "-m", "change")
	judges("main", 1)
	refuses("change", "since change change no file")

	write("new name.go", "package p\n")
	refuses("main", "new name.go")
	git("add", ".")
	refuses("main", "new name.go")
	git("commit", "--quiet", "-m", "second file")
	judges("main", 2)

	write("coverage.out", "mode: atomic\n")
	write("README.md", "text\n")
	judges("main", 2)

	git("switch", "--quiet", "--create", "documents", "main")
	git("add", "README.md")
	git("commit", "--quiet", "-m", "documents")
	judges("main", 1)

	refuses("no-such-branch", "no-such-branch")
}

func TestThePassSaysWhetherAnythingWasMeasured(t *testing.T) {
	documents := passReport(3, 0, "origin/main")
	if !strings.Contains(documents, "nothing to cover") || !strings.Contains(documents, "3 file(s)") || strings.Contains(documents, "OK") {
		t.Errorf("a change without a line to cover reads %q", documents)
	}
	measured := passReport(3, 7, "origin/main")
	if !strings.Contains(measured, "gate OK: 7 modified coverable line(s)") || strings.Contains(measured, "nothing to cover") {
		t.Errorf("a measured change reads %q", measured)
	}
}

func TestParseCoverageProfileAndLineState(t *testing.T) {
	profile := "mode: atomic\n" +
		"github.com/ovumcy/ovumcy-web/internal/db/sqlite.go:12.45,17.2 3 1\n" +
		"github.com/ovumcy/ovumcy-web/internal/db/sqlite.go:20.2,22.3 2 0\n"

	cov := parseCoverageProfile(profile, "github.com/ovumcy/ovumcy-web")
	blocks, ok := cov["internal/db/sqlite.go"]
	if !ok {
		t.Fatalf("expected internal/db/sqlite.go in coverage map")
	}
	if len(blocks) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(blocks))
	}

	cases := []struct {
		line int
		want int
	}{
		{line: 12, want: stateCovered},
		{line: 15, want: stateCovered},
		{line: 21, want: stateUncovered},
		{line: 100, want: stateNonCoverable},
	}
	for _, c := range cases {
		if got := lineState(blocks, c.line); got != c.want {
			t.Fatalf("lineState(line=%d) = %d, want %d", c.line, got, c.want)
		}
	}
}

func TestParseDiffAddedLinesGatesProductionGoOnly(t *testing.T) {
	diff := "" +
		"diff --git a/internal/db/sqlite.go b/internal/db/sqlite.go\n" +
		"--- a/internal/db/sqlite.go\n" +
		"+++ b/internal/db/sqlite.go\n" +
		"@@ -16,1 +16,2 @@\n" +
		"+\tdsn := \"new\"\n" +
		"+\t_ = dsn\n" +
		"diff --git a/internal/db/sqlite_test.go b/internal/db/sqlite_test.go\n" +
		"+++ b/internal/db/sqlite_test.go\n" +
		"@@ -1,0 +5,1 @@\n" +
		"+// test-only line\n" +
		"diff --git a/scripts/patchcov/main.go b/scripts/patchcov/main.go\n" +
		"+++ b/scripts/patchcov/main.go\n" +
		"@@ -1,0 +1,1 @@\n" +
		"+// tooling line\n"

	added := parseDiffAddedLines(diff)
	want := map[string][]int{"internal/db/sqlite.go": {16, 17}}
	if !reflect.DeepEqual(added, want) {
		t.Fatalf("parseDiffAddedLines = %v, want %v (test files and scripts/ must be excluded)", added, want)
	}
}

func TestHunkNewStart(t *testing.T) {
	cases := map[string]int{
		"@@ -16,1 +16,2 @@":          16,
		"@@ -1,0 +5,1 @@ func Foo()": 5,
		"@@ -10 +10 @@":              10,
	}
	for hunk, want := range cases {
		if got := hunkNewStart(hunk); got != want {
			t.Fatalf("hunkNewStart(%q) = %d, want %d", hunk, got, want)
		}
	}
}

func TestIsGatedFile(t *testing.T) {
	for _, f := range []string{"internal/db/sqlite.go", "cmd/ovumcy/main.go"} {
		if !isGatedFile(f) {
			t.Fatalf("expected %q to be gated", f)
		}
	}
	for _, f := range []string{
		"internal/db/sqlite_test.go",
		"scripts/patchcov/main.go",
		"internal/testdb/postgres.go",
		"README.md",
		"web/static/js/app.js",
	} {
		if isGatedFile(f) {
			t.Fatalf("expected %q to NOT be gated", f)
		}
	}
}

func TestMarkedLinesAndLineIgnored(t *testing.T) {
	src := filepath.Join(t.TempDir(), "x.go")
	content := "package x\n" + // 1
		"func A() error {\n" + // 2
		"\tif err := f(); err != nil {\n" + // 3
		"\t\treturn err // codecov:ignore -- unreachable\n" + // 4
		"\t}\n" + // 5
		"\treturn nil\n" + // 6
		"}\n" + // 7
		"// codecov:ignore:start\n" + // 8
		"func B() {}\n" + // 9
		"// codecov:ignore:end\n" // 10
	if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	marked := markedLines(src)
	for _, ln := range []int{4, 8, 9, 10} {
		if !marked[ln] {
			t.Fatalf("line %d should be marked", ln)
		}
	}
	for _, ln := range []int{1, 2, 3, 5, 6, 7} {
		if marked[ln] {
			t.Fatalf("line %d should NOT be marked", ln)
		}
	}

	// The uncovered if-body block [3,5] shares the marker on line 4, so the
	// closing brace on line 5 is excluded too; the covered return on line 6 is not.
	blocks := []coverBlock{{start: 3, end: 5, covered: false}}
	if !lineIgnored(blocks, 5, marked) {
		t.Fatal("line 5 (closing brace) should be ignored via its annotated block")
	}
	if lineIgnored(blocks, 6, marked) {
		t.Fatal("line 6 should not be ignored")
	}
}

const leadingMarkerHint = "leading // codecov:ignore comment"

func writeSource(t *testing.T, lines ...string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "x.go")
	if err := os.WriteFile(src, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestFailureReportHintsAtTheLeadingMarkerTrap(t *testing.T) {
	// In every fixture the uncovered if arm spans armStart..armStart+2.
	cases := []struct {
		name        string
		source      []string
		armStart    int
		wantFailure bool
		wantHint    bool
	}{
		{
			name: "leading marker above the arm",
			source: []string{
				"package x", "func A() error {",
				"\t// codecov:ignore -- unreachable",
				"\tif err := f(); err != nil {", "\t\treturn err", "\t}", "\treturn nil", "}",
			},
			armStart: 4, wantFailure: true, wantHint: true,
		},
		{
			name: "leading marker separated by a blank line",
			source: []string{
				"package x", "func A() error {",
				"\t// codecov:ignore -- unreachable", "",
				"\tif err := f(); err != nil {", "\t\treturn err", "\t}", "\treturn nil",
			},
			armStart: 5, wantFailure: true, wantHint: true,
		},
		{
			name: "trailing marker",
			source: []string{
				"package x", "func A() error {", "\t// an ordinary comment",
				"\tif err := f(); err != nil {", "\t\treturn err // codecov:ignore -- unreachable", "\t}", "\treturn nil",
			},
			armStart: 4,
		},
		{
			name: "start and end block",
			source: []string{
				"package x", "func A() error {", "\t// codecov:ignore:start",
				"\tif err := f(); err != nil {", "\t\treturn err", "\t}", "\t// codecov:ignore:end", "\treturn nil",
			},
			armStart: 4,
		},
		{
			name: "ordinary uncovered line",
			source: []string{
				"package x", "func A() error {", "\t// an ordinary comment",
				"\tif err := f(); err != nil {", "\t\treturn err", "\t}", "\treturn nil",
			},
			armStart: 4, wantFailure: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := writeSource(t, c.source...)
			arm := []coverBlock{{start: c.armStart, end: c.armStart + 2, covered: false}}
			lines := []int{c.armStart, c.armStart + 1, c.armStart + 2}
			uncovered, trapped := uncoveredLines(file, arm, lines)
			if (len(uncovered) > 0) != c.wantFailure {
				t.Fatalf("uncovered = %v, want failure = %v", uncovered, c.wantFailure)
			}
			if (len(trapped) > 0) != c.wantHint {
				t.Fatalf("trapped = %v, want hint = %v", trapped, c.wantHint)
			}
			if !c.wantFailure {
				return
			}
			report := failureReport(uncovered, trapped)
			if !strings.Contains(report, "patch coverage gate FAILED") {
				t.Fatalf("report lost the failure verdict:\n%s", report)
			}
			if got := strings.Contains(report, leadingMarkerHint); got != c.wantHint {
				t.Fatalf("hint present = %v, want %v in:\n%s", got, c.wantHint, report)
			}
			if c.wantHint && !strings.Contains(report, "end of the line") {
				t.Fatalf("hint does not name the fix (move the marker to the end of the line):\n%s", report)
			}
		})
	}
}

func TestUnmeasuredLinesNamesStatementsTheProfileNeverListed(t *testing.T) {
	t.Chdir(t.TempDir())
	write := func(name, source string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("logic.go", `package p

type shape struct{ sides int }

func count(s shape) int {
	return s.sides
}

func empty() {}

var double = func(n int) int {
	return 2 * n
}

func wired() {
	panic("unreachable") // codecov:ignore
}
`)
	write("other_platform.go", "//go:build neverbuilt\n\npackage p\n\nfunc f() int {\n\treturn 1\n}\n")

	cases := []struct {
		name  string
		file  string
		lines []int
		want  []string
	}{
		{"a statement", "logic.go", []int{6}, []string{"logic.go:6"}},
		{"a statement in a package-level closure", "logic.go", []int{12}, []string{"logic.go:12"}},
		{"declarations and an empty body", "logic.go", []int{1, 3, 9}, nil},
		{"a marked line", "logic.go", []int{16}, nil},
		{"a file this platform does not build", "other_platform.go", []int{6}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := unmeasuredLines(c.file, c.lines)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("unmeasuredLines(%s, %v) = %v, want %v", c.file, c.lines, got, c.want)
			}
		})
	}
}

func TestReadModulePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "go.mod")
	if err := os.WriteFile(path, []byte("module github.com/ovumcy/ovumcy-web\n\ngo 1.26.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readModulePath(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != "github.com/ovumcy/ovumcy-web" {
		t.Fatalf("readModulePath = %q", got)
	}
}
