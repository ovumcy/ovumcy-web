package services

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The session gate normalises the role (case and surrounding space), so a read
// that compares the raw stored value exactly can disagree with it. Every
// read of the role in the transport and service layers and in the templates
// goes through IsOwnerUser. The db layer is outside the sweep on purpose: it
// validates the row about to be written, where an exact match is the point.
//
// What the sweep does not see: a role copied into a local variable or struct
// field and compared there, an alias of the selector, and a call such as
// strings.EqualFold(user.Role, ...) or a map lookup keyed by the role. It
// reads source syntax (an ==, != or switch whose operand is a `.Role`
// selector), not types.

var rawTemplateRoleReference = regexp.MustCompile(`\.Role\b`)

func isRawRoleSelector(expr ast.Expr) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "Role"
}

// rawRoleCompares lists every ==/!= or switch over a raw `.Role` selector in
// the file, as "file:line".
func rawRoleCompares(t *testing.T, path string) []string {
	t.Helper()

	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var found []string
	ast.Inspect(file, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.BinaryExpr:
			if (typed.Op == token.EQL || typed.Op == token.NEQ) && (isRawRoleSelector(typed.X) || isRawRoleSelector(typed.Y)) {
				found = append(found, fileSet.Position(typed.Pos()).String())
			}
		case *ast.SwitchStmt:
			if typed.Tag != nil && isRawRoleSelector(typed.Tag) {
				found = append(found, fileSet.Position(typed.Pos()).String())
			}
		}
		return true
	})
	return found
}

func TestNoLayerReadsTheRoleWithAnExactCompare(t *testing.T) {
	var violations []string
	goFiles, templates := 0, 0

	for _, root := range []string{".", filepath.Join("..", "api"), filepath.Join("..", "cli"), filepath.Join("..", "reminders"), filepath.Join("..", "..", "cmd", "ovumcy")} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			goFiles++
			violations = append(violations, rawRoleCompares(t, path)...)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	err := filepath.WalkDir(filepath.Join("..", "templates"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		templates++
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for index, line := range strings.Split(string(content), "\n") {
			if rawTemplateRoleReference.MatchString(line) {
				violations = append(violations, path+":"+strconv.Itoa(index+1))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}

	if goFiles < 50 || templates < 10 {
		t.Fatalf("the sweep walked %d Go files and %d templates: too few to have measured anything", goFiles, templates)
	}
	if len(violations) != 0 {
		t.Fatalf("these sites read the raw role instead of IsOwnerUser (the session gate normalises it): %v", violations)
	}
}

// The load-bearing sites, by name: the one normalising compare, and the two
// readers this sweep once found exact.
func TestRoleCompareSweepSeesItsLoadBearingSites(t *testing.T) {
	policy, err := os.ReadFile("user_role_policy.go")
	if err != nil {
		t.Fatalf("read user_role_policy.go: %v", err)
	}
	if !strings.Contains(string(policy), "NormalizeUserRole(user.Role) == models.RoleOwner") {
		t.Fatal("IsOwnerUser no longer holds the one normalised role compare the sweep relies on")
	}

	view, err := os.ReadFile("settings_view_service.go")
	if err != nil {
		t.Fatalf("read settings_view_service.go: %v", err)
	}
	symptoms := string(view)
	start := strings.Index(symptoms, "func (service *SettingsViewService) BuildSettingsSymptomsViewData")
	if start < 0 || !strings.Contains(symptoms[start:start+400], "IsOwnerUser(user)") {
		t.Fatal("BuildSettingsSymptomsViewData must gate on IsOwnerUser")
	}

	settings, err := os.ReadFile(filepath.Join("..", "templates", "settings.html"))
	if err != nil {
		t.Fatalf("read settings.html: %v", err)
	}
	if !strings.Contains(string(settings), "{{if isOwnerUser .CurrentUser}}") {
		t.Fatal("settings.html no longer gates its sections on isOwnerUser")
	}

	// The sweep's own detector must flag an exact compare when shown one.
	probe := filepath.Join(t.TempDir(), "probe.go")
	if err := os.WriteFile(probe, []byte("package p\nfunc f(u struct{ Role string }) bool { return u.Role == \"owner\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := rawRoleCompares(t, probe); len(got) != 1 {
		t.Fatalf("the detector missed a raw role compare: %v", got)
	}
}
