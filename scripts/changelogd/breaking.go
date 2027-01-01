package main

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
)

// lastUncheckedRelease is the newest release published before a breaking entry
// was compared with its version. 3.1.0 carries such entries under a minor
// version; released text is not rewritten, so the check starts after it.
const lastUncheckedRelease = "3.1.0"

const breakingSection = "### Breaking Changes"

// breakingEntryPattern matches an entry that opens its bold summary with the
// word Breaking, whatever follows in the marker: (API shape), (configuration)
// or a bare colon. The same word further into an entry marks nothing.
var breakingEntryPattern = regexp.MustCompile(`(?i)^\s*(?:[-*+]\s+)?\*\*Breaking\b`)

// breakingEntries returns the lines of a changelog text that declare a break:
// every entry carrying the marker, and every list item under
// "### Breaking Changes".
func breakingEntries(lines []string) []string {
	var found []string
	underBreaking := false
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		if strings.HasPrefix(line, "### ") {
			underBreaking = line == breakingSection
			continue
		}
		if breakingEntryPattern.MatchString(line) || underBreaking && strings.HasPrefix(line, "- ") {
			found = append(found, line)
		}
	}
	return found
}

// compareVersions orders two X.Y.Z versions number by number. Both come
// through versionPattern or releaseHeadingPattern, so each part is digits; the
// parts are compared as text, where no length can overflow.
func compareVersions(version, other string) int {
	left, right := strings.Split(version, "."), strings.Split(other, ".")
	for i := range left {
		if order := compareNumbers(left[i], right[i]); order != 0 {
			return order
		}
	}
	return 0
}

func compareNumbers(left, right string) int {
	left, right = strings.TrimLeft(left, "0"), strings.TrimLeft(right, "0")
	return cmp.Or(cmp.Compare(len(left), len(right)), strings.Compare(left, right))
}

// breakingProblem says why version may not carry entries after previous, or ""
// when it may: there is no break among them, no earlier release to break, or
// the major number went up.
func breakingProblem(version, previous string, entries []string) string {
	if len(entries) == 0 || previous == "" {
		return ""
	}
	major, _, _ := strings.Cut(version, ".")
	previousMajor, _, _ := strings.Cut(previous, ".")
	if compareNumbers(major, previousMajor) > 0 {
		return ""
	}
	var report strings.Builder
	fmt.Fprintf(&report, "%s does not raise the major number of %s and carries %d breaking entries; a break ships in a major release only (CONTRIBUTING.md, API Stability Contract):\n", version, previous, len(entries))
	for _, entry := range entries {
		fmt.Fprintf(&report, "  %.120s\n", strings.TrimSpace(entry))
	}
	return report.String()
}

// breakingReleaseProblems judges every released section of a changelog newer
// than the release since, each against the section below it.
func breakingReleaseProblems(content, since string) []string {
	type release struct {
		version string
		body    []string
	}
	var releases []release
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		if heading := releaseHeadingPattern.FindStringSubmatch(line); heading != nil {
			releases = append(releases, release{version: heading[1]})
		} else if len(releases) > 0 {
			last := &releases[len(releases)-1]
			last.body = append(last.body, line)
		}
	}

	var problems []string
	for i := range len(releases) - 1 {
		current := releases[i]
		if compareVersions(current.version, since) <= 0 {
			continue
		}
		if problem := breakingProblem(current.version, releases[i+1].version, breakingEntries(current.body)); problem != "" {
			problems = append(problems, problem)
		}
	}
	return problems
}

// previousRelease is the version of the first released section in tail, or ""
// for a changelog that has none.
func previousRelease(tail []string) string {
	for _, line := range tail {
		if heading := releaseHeadingPattern.FindStringSubmatch(strings.TrimRight(line, "\r")); heading != nil {
			return heading[1]
		}
	}
	return ""
}
