package ciguards

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// missingMappedTests returns every ci_test reference of a requirement table
// that names no Go test under root, with the row that names it, and how many
// references there were. A reference is `package/path.TestName`.
func missingMappedTests(t *testing.T, root string, table []byte) (missing []string, total int) {
	t.Helper()
	var parsed struct {
		Requirements []struct {
			ID       string `json:"id"`
			Evidence []struct {
				Kind string `json:"kind"`
				Ref  string `json:"ref"`
			} `json:"evidence"`
		} `json:"requirements"`
	}
	if err := json.Unmarshal(table, &parsed); err != nil {
		t.Fatalf("read the requirement table: %v", err)
	}
	declared := map[string]map[string]bool{}
	for _, row := range parsed.Requirements {
		for _, item := range row.Evidence {
			if item.Kind != "ci_test" {
				continue
			}
			total++
			dot := strings.LastIndex(item.Ref, ".")
			if dot < 0 {
				missing = append(missing, row.ID+" "+item.Ref)
				continue
			}
			directory, name := item.Ref[:dot], item.Ref[dot+1:]
			if declared[directory] == nil {
				declared[directory] = testsDeclaredIn(t, filepath.Join(root, filepath.FromSlash(directory)))
			}
			if !declared[directory][name] {
				missing = append(missing, row.ID+" "+item.Ref)
			}
		}
	}
	return missing, total
}

func testsDeclaredIn(t *testing.T, directory string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		for _, declaration := range file.Decls {
			if fn, ok := declaration.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				names[fn.Name.Name] = true
			}
		}
	}
	return names
}

// The generator that checks the table in a pull request cannot see whether a
// named test exists, and a release stops at one that did not run. So a rename
// or a removal fails here, in the change that makes it.
func TestEveryTestTheRequirementTableNamesExists(t *testing.T) {
	root := filepath.Join("..", "..")
	table, err := os.ReadFile(filepath.Join(root, "docs", "security", "evidence", "RELEASE_REQUIREMENTS.json"))
	if err != nil {
		t.Fatalf("read the requirement table: %v", err)
	}
	missing, total := missingMappedTests(t, root, table)
	if total < 100 {
		t.Fatalf("the table names only %d tests: this check reads the wrong field", total)
	}
	for _, reference := range missing {
		t.Errorf("the requirement table names a test that does not exist: %s", reference)
	}
}

func TestMissingMappedTestsNamesTheRowAndTheTest(t *testing.T) {
	missing, total := missingMappedTests(t, filepath.Join("..", ".."), []byte(`{"requirements":[
		{"id":"V1.1.1","evidence":[
			{"kind":"ci_test","ref":"scripts/ciguards.TestMissingMappedTestsNamesTheRowAndTheTest"},
			{"kind":"ci_test","ref":"scripts/ciguards.TestThatWasRenamed"},
			{"kind":"recorded_run","ref":"EV-0001"}]},
		{"id":"V1.1.2","evidence":[
			{"kind":"ci_test","ref":"no/such/package.TestX"},
			{"kind":"ci_test","ref":"TestWithoutAPackage"}]}]}`))
	want := "V1.1.1 scripts/ciguards.TestThatWasRenamed|V1.1.2 no/such/package.TestX|V1.1.2 TestWithoutAPackage"
	if got := strings.Join(missing, "|"); got != want || total != 4 {
		t.Fatalf("missing %q of %d, want %q of 4", got, total, want)
	}
}
