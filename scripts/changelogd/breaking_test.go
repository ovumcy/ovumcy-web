package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The released section of 3.1.0 is the sample: a minor version that carries
// two API breaks and two configuration breaks. Judged from 3.0.1 on it is
// refused; the check as it runs starts after it, and finds nothing.
func TestThe310SectionIsRefusedAndTheChangelogAfterItIsNot(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", changelogFile))
	if err != nil {
		t.Fatal(err)
	}

	sample := ""
	for _, problem := range breakingReleaseProblems(string(content), "3.0.1") {
		if strings.HasPrefix(problem, "3.1.0 ") {
			sample = problem
		}
	}
	if sample == "" {
		t.Fatal("3.1.0 raises no major number and lists breaks, and was accepted")
	}
	for _, want := range []string{"3.0.1", "4 breaking entries", "password policy follows ASVS 5.0", "calendar-feed", "`COOKIE_SECURE` is on", "webhook addresses must be `https`"} {
		if !strings.Contains(sample, want) {
			t.Errorf("the refusal of 3.1.0 does not name %q:\n%s", want, sample)
		}
	}

	if problems := breakingReleaseProblems(string(content), lastUncheckedRelease); len(problems) > 0 {
		t.Errorf("a release after %s breaks without a major version:\n%s", lastUncheckedRelease, strings.Join(problems, "\n"))
	}
}

func TestBreakingEntriesReadsTheMarkerAndTheSection(t *testing.T) {
	got := breakingEntries(strings.Split(`### Breaking Changes

Read these first.

- A line with no marker of its own.

### Changed

- **Breaking (API shape): a field is gone.** Text.
* **Breaking: a cookie is renamed.**
**Breaking (configuration), compose:** a variable is required.
- **A non-breaking change.** It is not a breaking change, and **Breaking** here marks nothing.
- **Breakfast reminder.** A word that only starts the same.
`, "\n"))
	want := []string{
		"- A line with no marker of its own.",
		"- **Breaking (API shape): a field is gone.** Text.",
		"* **Breaking: a cookie is renamed.**",
		"**Breaking (configuration), compose:** a variable is required.",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("breakingEntries =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestBreakingProblemAsksForAHigherMajorNumber(t *testing.T) {
	entries := []string{"- **Breaking (API shape): a field is gone.**"}
	for _, testCase := range []struct {
		version, previous string
		entries           []string
		refused           bool
	}{
		{"3.1.1", "3.1.0", entries, true},
		{"3.2.0", "3.1.0", entries, true},
		{"4.0.0", "3.1.0", entries, false},
		{"10.0.0", "9.4.0", entries, false},
		{"9.5.0", "10.0.0", entries, true},
		{"3.2.0", "3.1.0", nil, false},
		{"1.0.0", "", entries, false},
	} {
		problem := breakingProblem(testCase.version, testCase.previous, testCase.entries)
		if (problem != "") != testCase.refused {
			t.Errorf("%s after %q with %d break(s): %q, want refused = %v", testCase.version, testCase.previous, len(testCase.entries), problem, testCase.refused)
		}
	}
}

func TestCompareVersionsGoesByNumberNotByText(t *testing.T) {
	for _, testCase := range []struct {
		version, other string
		want           int
	}{
		{"3.1.0", "3.1.0", 0},
		{"3.10.0", "3.9.9", 1},
		{"3.0.1", "3.1.0", -1},
		{"10.0.0", "9.99.99", 1},
	} {
		if got := compareVersions(testCase.version, testCase.other); got != testCase.want {
			t.Errorf("compareVersions(%s, %s) = %d, want %d", testCase.version, testCase.other, got, testCase.want)
		}
	}
}

func TestAssembleRefusesABreakUnderAMinorVersionAndWritesNothing(t *testing.T) {
	for name, fragment := range map[string]string{
		"a marked entry":      "### Changed\n\n- **Breaking (API shape): a field is gone.**\n",
		"the section's entry": "### Breaking Changes\n\n- **A route answers 403.**\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "CHANGELOG.md", fixtureChangelog)
			writeFile(t, dir, "changelog.d/break.md", fragment)

			_, err := assemble(dir, "1.1.0", "2026-02-02")
			if err == nil || !strings.Contains(err.Error(), "does not raise the major number of 1.0.0") {
				t.Fatalf("assemble = %v, want a refusal naming the previous release", err)
			}
			if got := readFile(t, dir, "CHANGELOG.md"); got != fixtureChangelog {
				t.Errorf("the refused assembly rewrote CHANGELOG.md:\n%s", got)
			}
			if got := readFile(t, dir, "changelog.d/break.md"); got != fragment {
				t.Errorf("the refused assembly touched the fragment:\n%s", got)
			}

			if _, err := assemble(dir, "2.0.0", "2026-02-02"); err != nil {
				t.Fatalf("a major version was refused: %v", err)
			}
		})
	}
}

// The release pull request is where a hand-made section, or a heading whose
// number was changed after assembly, would pass assemble by.
func TestCheckRefusesAReleaseSectionWhoseBreakHasNoMajorVersion(t *testing.T) {
	for version, refused := range map[string]bool{"4.1.0": true, "5.0.0": false} {
		t.Run(version, func(t *testing.T) {
			dir := initRepo(t)
			released := strings.Replace(fixtureChangelog, "## [1.0.0] - 2026-01-01",
				"## ["+version+"] - 2026-02-02\n\n### Changed\n\n- **Breaking (API shape): a field is gone.**\n\n## [4.0.0] - 2026-01-01", 1)
			writeFile(t, dir, "CHANGELOG.md", released)
			commitAll(t, dir, "chore: release "+version)

			failure, err := check(dir, "main", "", gitOutput)
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if got := strings.Contains(failure, "does not raise the major number of 4.0.0"); got != refused {
				t.Errorf("refused for the version = %v, want %v:\n%s", got, refused, failure)
			}
		})
	}
}
