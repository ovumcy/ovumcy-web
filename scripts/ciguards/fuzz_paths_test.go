package ciguards

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const modulePrefix = "github.com/ovumcy/ovumcy-web/"

var fuzzedPackage = regexp.MustCompile(`(?m)^\s*compile_native_go_fuzzer\s+` + regexp.QuoteMeta(modulePrefix) + `(\S+)`)

// PathFilterCovers refuses a pull request path filter that leaves out a package
// the fuzz targets are built from: a change to that package would merge
// without the fuzz check ever starting, and nothing would report it.
func PathFilterCovers(workflow string, packages []string) error {
	_, filter, found := strings.Cut(workflow, "\n    paths:\n")
	if !found {
		return fmt.Errorf("no `paths:` filter under `pull_request:`")
	}
	var globs []string
	for line := range strings.SplitSeq(filter, "\n") {
		entry, isEntry := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !isEntry {
			break
		}
		globs = append(globs, strings.Trim(entry, `"'`))
	}
	var missing []string
	for _, pkg := range packages {
		if !slices.Contains(globs, pkg+"/**") {
			missing = append(missing, pkg+"/**")
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the path filter leaves out %s, which the fuzz targets are built from", strings.Join(missing, ", "))
	}
	return nil
}

func TestPathFilterCoversRefusesAMissingPackage(t *testing.T) {
	const workflow = "on:\n  pull_request:\n    paths:\n      - \"internal/a/**\"\n      - \"go.mod\"\n\njobs:\n  steps:\n      - \"internal/b/**\"\n"

	if err := PathFilterCovers(workflow, []string{"internal/a"}); err != nil {
		t.Errorf("a listed package was refused: %v", err)
	}
	if err := PathFilterCovers(workflow, []string{"internal/a", "internal/b"}); err == nil || !strings.Contains(err.Error(), "internal/b/**") {
		t.Errorf("a package outside the filter was accepted: %v", err)
	}
	if err := PathFilterCovers("on:\n  pull_request:\n", nil); err == nil {
		t.Error("a workflow without a path filter was accepted")
	}
}

func TestFuzzWorkflowStartsForEveryPackageItsTargetsAreBuiltFrom(t *testing.T) {
	root := repoRoot(t)
	script, err := os.ReadFile(filepath.Join(root, ".clusterfuzzlite", "build.sh"))
	if err != nil {
		t.Fatalf("read build.sh: %v", err)
	}
	args := []string{"list", "-deps"}
	for _, match := range fuzzedPackage.FindAllStringSubmatch(string(script), -1) {
		args = append(args, "./"+match[1])
	}
	if len(args) == 2 {
		t.Fatal("build.sh names no fuzzed package of this repository — this guard would judge nothing")
	}

	list := exec.Command("go", args...)
	list.Dir = root
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	var packages []string
	for line := range strings.FieldsSeq(string(out)) {
		if pkg, ours := strings.CutPrefix(line, modulePrefix); ours {
			packages = append(packages, pkg)
		}
	}
	if len(packages) == 0 {
		t.Fatal("go list named no package of this repository")
	}

	if err := PathFilterCovers(workflowfile.Read(t, ".github/workflows/cflite_pr.yml"), packages); err != nil {
		t.Fatal(err)
	}
}
