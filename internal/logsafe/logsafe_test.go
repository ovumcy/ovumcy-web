package logsafe

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// ASVS V16.4.1: an error text carrying a decoded CR/LF must not start a forged
// log line; the interior of the message is escaped, not only its ends.
func TestASVS_V16_4_1_ErrorEscapesInteriorLineBreaks(t *testing.T) {
	got := Error(errors.New("driver said:\r\nsecurity event: action=\"auth.login\" outcome=\"success\"\nnext"))
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("Error left a raw line break in %q", got)
	}
	want := `driver said:\x0d\x0asecurity event: action="auth.login" outcome="success"\x0anext`
	if got != want {
		t.Fatalf("Error = %q, want %q", got, want)
	}
}

// ASVS V16.2.5: the redaction rules still run with the escape in place.
func TestASVS_V16_2_5_ErrorStillMasksSecretShapesAndKeepsEnds(t *testing.T) {
	if got := Error(nil); got != "" {
		t.Fatalf("Error(nil) = %q", got)
	}
	got := Error(errors.New("  \nlookup owner@example.com failed\n"))
	if got != "lookup :email failed" {
		t.Fatalf("Error = %q", got)
	}
}

// ASVS V16.4.1 / V16.2.5: every log call in the repository that prints an
// error value does it through the redactor. The set is enumerated from the
// source (no allowlist): a call to a log printer, or to a logf callback, whose
// argument is a bare error identifier or an err.Error() call is a raw error
// line. A new one fails here.
func TestASVS_V16_4_1_NoRawErrorReachesALogCall(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	var violations []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".claude", "node_modules", "vendor", "web":
				if path != root {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || !isLogPrinter(call) {
				return true
			}
			for _, arg := range call.Args {
				if isRawError(arg) {
					violations = append(violations, fset.Position(call.Pos()).String())
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("a log call prints a raw error; wrap it in logsafe.Error (or api.SafeLogError):\n%s", strings.Join(violations, "\n"))
	}
}

// ASVS V16.4.1 / V16.2.5: a boot line keeps the migration and env names the
// operator needs, still masks an email and still cannot be split in two.
func TestASVS_V16_4_1_BootErrorKeepsNamesMasksEmailAndEscapes(t *testing.T) {
	got := BootError(errors.New(" apply 041_auth_session_version_legacy_backfill.sql: set CALENDAR_FEED_FENCE_REQUIRE_MOUNT\r\nfor a@b.example \n"))
	want := `apply 041_auth_session_version_legacy_backfill.sql: set CALENDAR_FEED_FENCE_REQUIRE_MOUNT\x0d\x0afor :email`
	if got != want {
		t.Fatalf("BootError = %q, want %q", got, want)
	}
	if got := BootError(nil); got != "" {
		t.Fatalf("BootError(nil) = %q", got)
	}
}

func isLogPrinter(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == "logf"
	case *ast.SelectorExpr:
		pkg, ok := fn.X.(*ast.Ident)
		if !ok || pkg.Name != "log" {
			return false
		}
		switch fn.Sel.Name {
		case "Printf", "Print", "Println", "Fatalf", "Fatal", "Fatalln", "Panicf", "Panic", "Panicln":
			return true
		}
	}
	return false
}

func isRawError(arg ast.Expr) bool {
	switch value := arg.(type) {
	case *ast.Ident:
		name := strings.ToLower(value.Name)
		return name == "err" || strings.HasSuffix(name, "err")
	case *ast.CallExpr:
		selector, ok := value.Fun.(*ast.SelectorExpr)
		return ok && selector.Sel.Name == "Error" && len(value.Args) == 0
	}
	return false
}
