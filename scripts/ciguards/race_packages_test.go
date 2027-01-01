package ciguards

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// unracedPackages are the packages with concurrency of their own that no race
// lane runs, each with its reason. An entry whose package has lost that
// concurrency, or is raced after all, fails as stale.
var unracedPackages = map[string]string{
	"internal/testdb": "starts the databases other packages' tests use; it has no tests of its own to race and is not in the binary",
}

var racedPathRe = regexp.MustCompile(`\s\./([\w./-]+)`)

// RacedPaths returns the package paths of every uncommented `go test -race`
// command, without the leading `./`; a tree keeps its `/...`.
func RacedPaths(content string) []string {
	var raced []string
	for line := range strings.SplitSeq(strings.ReplaceAll(content, "\\\n", " "), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || !goTestRaceRe.MatchString(line) {
			continue
		}
		for _, match := range racedPathRe.FindAllStringSubmatch(line, -1) {
			raced = append(raced, strings.TrimSuffix(match[1], "/"))
		}
	}
	return raced
}

func isRaced(pkg string, raced []string) bool {
	return slices.ContainsFunc(raced, func(target string) bool {
		tree, whole := strings.CutSuffix(target, "/...")
		return pkg == tree || whole && strings.HasPrefix(pkg, tree+"/")
	})
}

// StartsOrSharesConcurrency reports whether a file starts a goroutine or
// imports a package whose only use is to share state between goroutines.
func StartsOrSharesConcurrency(file *ast.File) bool {
	for _, spec := range file.Imports {
		switch spec.Path.Value {
		case `"sync"`, `"sync/atomic"`, `"golang.org/x/sync/errgroup"`, `"golang.org/x/sync/singleflight"`:
			return true
		}
	}
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		if _, ok := node.(*ast.GoStmt); ok {
			found = true
		}
		return !found
	})
	return found
}

func packagesWithTheirOwnConcurrency(t *testing.T, root string) []string {
	t.Helper()

	packages := map[string]bool{}
	for _, tree := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				return fmt.Errorf("parse %s: %w", name, err)
			}
			if StartsOrSharesConcurrency(file) {
				relative, err := filepath.Rel(root, name)
				if err != nil {
					return err
				}
				packages[path.Dir(filepath.ToSlash(relative))] = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", tree, err)
		}
	}
	return slices.Sorted(maps.Keys(packages))
}

// The race lanes name their packages by hand, so a package that gains a
// goroutine or a lock would be raced by nobody and every lane would stay
// green. This reads the code for who needs a race lane and the workflow for who
// has one. A package raced in part (internal/api, cmd/ovumcy) counts as raced:
// which of its tests run is the lane's own business.
func TestEveryPackageWithItsOwnConcurrencyIsRaced(t *testing.T) {
	concurrent := packagesWithTheirOwnConcurrency(t, repoRoot(t))
	for _, known := range []string{"cmd/ovumcy", "internal/reminders"} {
		if !slices.Contains(concurrent, known) {
			t.Errorf("%s is not among the packages read as concurrent (%v): the reader has gone blind", known, concurrent)
		}
	}

	raced := RacedPaths(workflowfile.Read(t, ciWorkflow))
	for _, pkg := range concurrent {
		if unracedPackages[pkg] == "" && !isRaced(pkg, raced) {
			t.Errorf("%s starts goroutines or holds locks and no `go test -race` in %s names it (raced: %v)", pkg, ciWorkflow, raced)
		}
	}
	for pkg := range unracedPackages {
		if !slices.Contains(concurrent, pkg) || isRaced(pkg, raced) {
			t.Errorf("unracedPackages names %s, which is raced or has no concurrency of its own: the entry is stale", pkg)
		}
	}
}

func TestRacedPathsReadsTheCommandsAndNothingElse(t *testing.T) {
	src := "  # go test -race ./commented/\n" +
		"  run: go test -race -timeout 20m ./internal/a/... ./internal/b/\n" +
		"  run: go test ./plain/\n" +
		"    go test -race \\\n" +
		"      -run \"$run_pattern\" ./cmd/c\n"
	raced := RacedPaths(src)
	if want := []string{"internal/a/...", "internal/b", "cmd/c"}; !slices.Equal(raced, want) {
		t.Fatalf("RacedPaths = %v, want %v", raced, want)
	}
	for pkg, want := range map[string]bool{
		"internal/a": true, "internal/a/deep": true, "internal/ab": false,
		"internal/b": true, "internal/b/deep": false, "cmd/c": true, "plain": false,
	} {
		if got := isRaced(pkg, raced); got != want {
			t.Errorf("isRaced(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func TestStartsOrSharesConcurrencySeesEachSign(t *testing.T) {
	for src, want := range map[string]bool{
		"package p\nimport \"sync\"\nvar m sync.Mutex\n":                 true,
		"package p\nimport \"sync/atomic\"\nvar n atomic.Int64\n":        true,
		"package p\nfunc f() { if true { go f() } }\n":                   true,
		"package p\nimport \"strings\"\nvar s = strings.ToUpper(\"\")\n": false,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if got := StartsOrSharesConcurrency(file); got != want {
			t.Errorf("StartsOrSharesConcurrency = %v, want %v for:\n%s", got, want, src)
		}
	}
}
