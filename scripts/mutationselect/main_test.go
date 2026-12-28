package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const samplePackage = `package sample

func Bigger(a, b int) bool {
	return a > b
}

func Sum(values []int) int {
	total := 0
	for _, value := range values {
		total = total + value // a comment
	}
	return total
}
`

const sampleTests = `package sample

import "testing"

func TestBigger(t *testing.T) {
	if !Bigger(2, 1) {
		t.Fatal("2 is bigger than 1")
	}
}

func TestSum(t *testing.T) {
	if Sum([]int{1, 2}) != 3 {
		t.Fatal("1 + 2 is 3")
	}
}

func TestSumPostgres(t *testing.T) { _ = Sum([]int{1}) }

func TestAlwaysFails(t *testing.T) {
	_ = Bigger(1, 2)
	t.Fatal("fails on unmutated code")
}
`

func writeSample(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod": "module sample\n\ngo 1.27\n", "sample.go": source, "sample_test.go": sampleTests,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func sampleSettings(t *testing.T, packageDir string) settings {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	return settings{
		realGo: realGo, packageDir: packageDir, skip: "Postgres",
		index: filepath.Join(work, "index.json"), log: filepath.Join(work, "tests.log"),
	}
}

// writeSampleIndex stands in for a coverage pass over the sample.
func writeSampleIndex(t *testing.T, config settings) {
	t.Helper()
	encoded, err := json.Marshal(Index{
		Tests: []string{"TestBigger", "TestSum"},
		Files: map[string][]block{"sample.go": {
			{StartLine: 3, StartCol: 28, EndLine: 5, EndCol: 2, Tests: []int{0}},
			{StartLine: 7, StartCol: 28, EndLine: 9, EndCol: 32, Tests: []int{1}},
			{StartLine: 9, StartCol: 32, EndLine: 11, EndCol: 3, Tests: []int{1}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.index, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

// One coverage pass over a real package: the index credits each block to the
// tests that ran it, and leaves out a skipped test and one that fails anyway.
func TestTheCoveragePassIndexesTheTestsBehindEachBlock(t *testing.T) {
	config := sampleSettings(t, writeSample(t, samplePackage))
	// One failure in four would read as a broken machine.
	padding := &strings.Builder{}
	padding.WriteString("package sample\n\nimport \"testing\"\n")
	for _, name := range strings.Fields("A B C D E F G H I J K L M N O P") {
		padding.WriteString("\nfunc TestPadding" + name + "(t *testing.T) {}\n")
	}
	if err := os.WriteFile(filepath.Join(config.packageDir, "padding_test.go"), []byte(padding.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "coverage")
	if err := buildIndex(config, profile); err != nil {
		t.Fatal(err)
	}

	merged, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(merged), "mode: set\n") || !strings.Contains(string(merged), "sample/sample.go:4.2,5.1 1 1\n") {
		t.Errorf("the profile gremlins reads:\n%s", merged)
	}
	for mutation, want := range map[[2]string]string{
		{"a > b", "a >= b"}:                 "^(TestBigger)$",
		{"total + value", "total - value"}: "^(TestSum)$",
	} {
		mutated := writeSample(t, strings.Replace(samplePackage, mutation[0], mutation[1], 1))
		if got, where, err := patternFor(config, mutated); err != nil || got != want {
			t.Errorf("%s at %s: pattern %q, error %v, want %q", mutation[1], where, got, err, want)
		}
	}
}

func TestTheCoveragePassRefusesABrokenSuite(t *testing.T) {
	config := sampleSettings(t, writeSample(t, samplePackage))
	err := buildIndex(config, filepath.Join(t.TempDir(), "coverage"))
	if err == nil || !strings.Contains(err.Error(), "1 of 4 tests failed, the first: TestAlwaysFails") {
		t.Fatalf("error %v, want the failed share named", err)
	}
}

// gremlins prints the mutated file anew, so spacing and line ends move while
// only one token changed.
func TestAMutantIsFoundByItsTokenNotItsLayout(t *testing.T) {
	config := sampleSettings(t, writeSample(t, samplePackage))
	writeSampleIndex(t, config)
	relaid := strings.NewReplacer("\t", "        ", "total + value", "total  -  value", "total := 0\n", "total := 0;\n").Replace(samplePackage)

	pattern, where, err := patternFor(config, writeSample(t, relaid))
	if err != nil || pattern != "^(TestSum)$" || where != "sample.go:10:17" {
		t.Fatalf("pattern %q at %s, error %v", pattern, where, err)
	}
}

func TestAMutantsRunIsNarrowed(t *testing.T) {
	config := sampleSettings(t, writeSample(t, samplePackage))
	writeSampleIndex(t, config)
	args := []string{"test", "-timeout", "5s", "-failfast", "."}

	t.Chdir(writeSample(t, strings.Replace(samplePackage, "a > b", "a <= b", 1)))
	want := []string{"test", "-vet=off", "-skip=Postgres", "-run=^(TestBigger)$", "-timeout", "5s", "-failfast", "."}
	if got := selectTests(config, args); !slices.Equal(got, want) {
		t.Errorf("a placed mutant runs %q, want %q", got, want)
	}

	// With nothing to place, or no index, no test may be left out.
	whole := []string{"test", "-vet=off", "-skip=Postgres", "-timeout", "5s", "-failfast", "."}
	if err := os.Remove(config.index); err != nil {
		t.Fatal(err)
	}
	if got := selectTests(config, args); !slices.Equal(got, whole) {
		t.Errorf("without an index: %q, want %q", got, whole)
	}
	t.Chdir(writeSample(t, samplePackage))
	if got := selectTests(config, args); !slices.Equal(got, whole) {
		t.Errorf("without a mutant: %q, want %q", got, whole)
	}
}
