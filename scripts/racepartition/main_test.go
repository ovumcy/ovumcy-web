package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// synthesisedListing builds a listing of its own rather than measuring this
// repository. A partitioner is judged on a property — every test lands in
// exactly one shard — and a fixture that reads the real tree would pass for as
// long as that tree happened to be convenient, which is the shape of a green
// fixture that asserts nothing.
func synthesisedListing(count int) []string {
	names := make([]string, 0, count)
	for index := range count {
		names = append(names, fmt.Sprintf("TestSynthesised%03d", index))
	}
	return names
}

// This is the property the whole design rests on. A test matching no shard's
// regexp would run NOWHERE while every shard reported success — a false green
// that no other check in the repository could see.
func TestPartitionsAreExhaustiveAndDisjoint(t *testing.T) {
	for _, of := range []int{1, 2, 3, 5, 8} {
		for _, count := range []int{0, 1, 2, 7, 99, 100} {
			names := synthesisedListing(count)

			seen := map[string]int{}
			for shard := 1; shard <= of; shard++ {
				matcher := regexp.MustCompile(BuildRunRegexp(names, shard, of))
				for _, name := range names {
					if matcher.MatchString(name) {
						seen[name]++
					}
				}
			}

			for _, name := range names {
				if seen[name] != 1 {
					t.Fatalf("of=%d count=%d: %q matched %d shards, want exactly 1",
						of, count, name, seen[name])
				}
			}
		}
	}
}

// A shard's regexp must not select a test whose name merely CONTAINS a
// selected one. `go test -run` is an unanchored match by default, so an
// alternation written without anchors would pull TestFoo's neighbours in with
// it and run them twice across the fleet.
func TestShardRegexpIsAnchored(t *testing.T) {
	names := []string{"TestFoo", "TestFooBar"}
	matcher := regexp.MustCompile(BuildRunRegexp(names, 1, 2))

	selected := []string{}
	for _, name := range names {
		if matcher.MatchString(name) {
			selected = append(selected, name)
		}
	}
	if len(selected) != 1 {
		t.Fatalf("shard 1 of 2 selected %v, want exactly one of %v", selected, names)
	}
}

// An empty shard must match NOTHING. The dangerous spelling of this edge is a
// regexp that matches everything, which would run the whole package on every
// shard and read only as "the lane got slower".
func TestEmptyShardMatchesNothing(t *testing.T) {
	matcher := regexp.MustCompile(BuildRunRegexp(synthesisedListing(2), 3, 3))

	for _, name := range []string{"TestSynthesised000", "TestSynthesised001", "", "Test"} {
		if matcher.MatchString(name) {
			t.Fatalf("empty shard matched %q", name)
		}
	}
}

// The split may not depend on the order the toolchain printed the listing, or
// two shards computed from differently-ordered runs would disagree about who
// owns a test — and a test owned by nobody runs nowhere.
func TestPartitionIgnoresListingOrder(t *testing.T) {
	names := synthesisedListing(20)
	reversed := make([]string, len(names))
	for index, name := range names {
		reversed[len(names)-1-index] = name
	}

	for shard := 1; shard <= 3; shard++ {
		if got, want := BuildRunRegexp(reversed, shard, 3), BuildRunRegexp(names, shard, 3); got != want {
			t.Fatalf("shard %d: reversed listing gave %q, want %q", shard, got, want)
		}
	}
}

// Benchmarks appear in the listing and must be recognised without being
// selected: `go test -run` never executes them. Measured against the real
// listing, which carries BenchmarkBuildCycleStats.
func TestReadNamesRecognisesBenchmarksWithoutSelectingThem(t *testing.T) {
	names, err := readNames(strings.NewReader("TestAlpha\nBenchmarkBuildCycleStats\n"))
	if err != nil {
		t.Fatalf("readNames refused a benchmark line: %v", err)
	}
	if len(names) != 1 || names[0] != "TestAlpha" {
		t.Fatalf("readNames = %v, want just [TestAlpha]", names)
	}
}

func TestReadNamesKeepsTestsAndToleratesTrailers(t *testing.T) {
	listing := strings.Join([]string{
		"TestAlpha",
		"ExampleBeta",
		"FuzzGamma",
		"",
		"ok  \tgithub.com/ovumcy/ovumcy-web/internal/services\t0.412s",
	}, "\n")

	names, err := readNames(strings.NewReader(listing))
	if err != nil {
		t.Fatalf("readNames: %v", err)
	}
	if want := []string{"TestAlpha", "ExampleBeta", "FuzzGamma"}; strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("readNames = %v, want %v", names, want)
	}
}

// A listing carrying something this command cannot account for must fail
// loudly. Skipping the unknown line would drop whatever it named out of every
// shard, which is the exact false green the exhaustiveness property forbids.
func TestReadNamesRefusesAnUnaccountableLine(t *testing.T) {
	if _, err := readNames(strings.NewReader("TestAlpha\nFAIL\tsome/pkg [build failed]\n")); err == nil {
		t.Fatal("readNames accepted a listing it could not account for")
	}
}

// A listing over several packages can name one test twice. Kept twice, the name
// would sit in two shards and each of them would run both tests.
func TestReadNamesCountsANameSharedByTwoPackagesOnce(t *testing.T) {
	names, err := readNames(strings.NewReader("TestShared\nTestAlpha\nok  \ta/one\t0.1s\nTestShared\nok  \ta/two\t0.1s\n"))
	if err != nil {
		t.Fatalf("readNames: %v", err)
	}
	if want := "TestShared,TestAlpha"; strings.Join(names, ",") != want {
		t.Fatalf("readNames = %v, want %s", names, want)
	}
}

func TestEveryShardMustHaveWork(t *testing.T) {
	for _, count := range []int{0, 1, 3} {
		if err := requireWorkForEveryShard(synthesisedListing(count), 4); err == nil {
			t.Errorf("%d test(s) for 4 shards was accepted: a shard would pass having run nothing", count)
		}
	}
	names := synthesisedListing(4)
	if err := requireWorkForEveryShard(names, 4); err != nil {
		t.Fatalf("4 tests for 4 shards was refused: %v", err)
	}
	for shard := 1; shard <= 4; shard++ {
		if selected := selectShard(names, shard, 4); len(selected) != 1 {
			t.Errorf("shard %d of 4 selected %v, want one test", shard, selected)
		}
	}
}

func TestRunPrintsTheShardAndReportsItsSize(t *testing.T) {
	listing := strings.Join(synthesisedListing(5), "\n") + "\nok  \ta/one\t0.1s\n"
	var log strings.Builder
	pattern, err := run([]string{"-shard=2", "-of=2"}, strings.NewReader(listing), &log)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if want := BuildRunRegexp(synthesisedListing(5), 2, 2); pattern != want {
		t.Errorf("run = %q, want %q", pattern, want)
	}
	if want := "racepartition: shard 2/2 selects 2 of 5 tests\n"; log.String() != want {
		t.Errorf("run reported %q, want %q", log.String(), want)
	}

	for name, testCase := range map[string]struct {
		args    []string
		listing string
	}{
		"an unknown flag":         {[]string{"-nope"}, listing},
		"no shard count":          {[]string{"-shard=1"}, listing},
		"a shard past the last":   {[]string{"-shard=3", "-of=2"}, listing},
		"no shard":                {[]string{"-of=2"}, listing},
		"a listing it can't read": {[]string{"-shard=1", "-of=2"}, "FAIL\ta/one [build failed]\n"},
		"fewer tests than shards": {[]string{"-shard=1", "-of=6"}, listing},
	} {
		if pattern, err := run(testCase.args, strings.NewReader(testCase.listing), &log); err == nil || pattern != "" {
			t.Errorf("%s: run = %q, %v, want a refusal and no pattern", name, pattern, err)
		}
	}
}

// A name carrying a regexp metacharacter would change the alternation's
// meaning, so it is refused rather than escaped.
func TestReadNamesRefusesAMetacharacterName(t *testing.T) {
	if _, err := readNames(strings.NewReader("TestAlpha|TestBeta\n")); err == nil {
		t.Fatal("readNames accepted a name carrying a regexp metacharacter")
	}
}
