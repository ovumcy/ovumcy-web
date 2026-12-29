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

// ASVS V16.4.1: the line and paragraph separators break a line in some viewers,
// and an invisible character or a broken byte makes one read as something else.
func TestASVS_V16_4_1_EscapeControlLeavesNothingInvisible(t *testing.T) {
	for value, want := range map[string]string{
		"a\u2028b\u2029c":               `a\u2028b\u2029c`,
		"a\u0085b\u009bc":               `a\x85b\x9bc`,
		"a\u202eb\u200bc":               `a\u202eb\u200bc`,
		"a\xffb":                        `a\xffb`,
		"a\U000e0001b":                  `a\U000e0001b`,
		"\u00c9t\u00e9 \u2116 \ufffd 5": "\u00c9t\u00e9 \u2116 \ufffd 5",
	} {
		if got := EscapeControl(value); got != want {
			t.Errorf("EscapeControl(%q) = %q, want %q", value, got, want)
		}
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
	for value, want := range map[string]string{
		"token abcdefghijklmnopqrstuvwxyz0123\nrefused": `token :token\x0arefused`,
		"code OVUM-ABCD-EFGH-JKLM\nrefused":             `code :code\x0arefused`,
		"code 123456\nrefused":                          `code :code\x0arefused`,
		"status 503 on port 5432\nretry":                `status 503 on port 5432\x0aretry`,
	} {
		if got := Error(errors.New(value)); got != want {
			t.Errorf("Error(%q) = %q, want %q", value, got, want)
		}
	}
}

// ASVS V16.4.1 / V16.2.5: no log call in the repository is handed a raw error.
// The calls are enumerated from the source (no allowlist): the log package, a
// *log.Logger under any declared name and a logf callback, with the error taken
// bare, as err.Error(), as a field, or wrapped in fmt.Sprintf and the like. A
// new one fails here. It reads names, not types, and does not follow a message
// built into a variable before the call.
func TestASVS_V16_4_1_NoRawErrorReachesALogCall(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	var files []*ast.File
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
		files = append(files, file)
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if violations := rawErrorLogCalls(fset, files); len(violations) > 0 {
		t.Fatalf("a log call prints a raw error; wrap it in logsafe.Error (or api.SafeLogError):\n%s", strings.Join(violations, "\n"))
	}
	if calls := logCalls(files); len(files) < 300 || calls < 80 {
		t.Fatalf("found %d log calls in %d files: the sweep does not see the application", calls, len(files))
	}
}

// logCalls counts the calls the guard judges.
func logCalls(files []*ast.File) int {
	names := logNames{loggers: map[string]bool{}, errorFields: map[string]bool{}}
	for _, file := range files {
		ast.Inspect(file, names.collect)
	}
	calls := 0
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok && names.isLogPrinter(call) {
				calls++
			}
			return true
		})
	}
	return calls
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

// ASVS V16.4.1: each shape the guard claims to see is flagged, and the
// redacted spellings are not.
func TestASVS_V16_4_1_RawErrorGuardSeesEveryShape(t *testing.T) {
	const header = "package p\ntype result struct{ cause error }\n"
	for name, testCase := range map[string]struct {
		body    string
		flagged bool
	}{
		"bare":                 {`func f(err error) { log.Printf("%v", err) }`, true},
		"Error method":         {`func f(e error) { log.Print(e.Error()) }`, true},
		"Sprintf":              {`func f(err error) { log.Println(fmt.Sprintf("%v", err)) }`, true},
		"concatenation":        {`func f(err error) { log.Print("failed: " + err.Error()) }`, true},
		"escaped only":         {`func f(err error) { log.Print(logsafe.EscapeControl(err.Error())) }`, true},
		"error-typed field":    {`func f(r result) { log.Printf("%v", r.cause) }`, true},
		"error-named field":    {`func f(r other) { log.Printf("%v", r.lastErr) }`, true},
		"logger variable":      {`func f(err error) { out := log.New(os.Stderr, "", 0); out.Printf("%v", err) }`, true},
		"logger parameter":     {`func f(sink *log.Logger, err error) { sink.Println(err) }`, true},
		"logger field":         {`type s struct{ journal *log.Logger }; func (v s) f(err error) { v.journal.Print(err) }`, true},
		"default logger":       {`func f(err error) { log.Default().Printf("%v", err) }`, true},
		"logf method":          {`func f(v s, err error) { v.logf("%v", err) }`, true},
		"redacted":             {`func f(err error) { log.Printf("%s", logsafe.Error(err)) }`, false},
		"redacted in Sprintf":  {`func f(err error) { log.Print(fmt.Sprintf("%s", logsafe.BootError(err))) }`, false},
		"request-log redactor": {`func f(err error) { log.Print(SafeLogError(err)) }`, false},
		"not a logger":         {`func f(err error) { report.Printf("%v", err) }`, false},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "fixture.go", header+testCase.body, 0)
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if got := len(rawErrorLogCalls(fset, []*ast.File{file})) > 0; got != testCase.flagged {
			t.Errorf("%s: flagged = %v, want %v", name, got, testCase.flagged)
		}
	}
}

// logNames holds what the guard learns from the whole source before it judges a
// call: the names a *log.Logger is bound to and the struct fields typed error.
type logNames struct {
	loggers     map[string]bool
	errorFields map[string]bool
}

func rawErrorLogCalls(fset *token.FileSet, files []*ast.File) []string {
	names := logNames{loggers: map[string]bool{}, errorFields: map[string]bool{}}
	for _, file := range files {
		ast.Inspect(file, names.collect)
	}
	var violations []string
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || !names.isLogPrinter(call) {
				return true
			}
			for _, arg := range call.Args {
				if names.isRawError(arg) {
					violations = append(violations, fset.Position(call.Pos()).String())
					break
				}
			}
			return true
		})
	}
	return violations
}

func (names logNames) collect(node ast.Node) bool {
	switch decl := node.(type) {
	case *ast.StructType:
		for _, field := range decl.Fields.List {
			if ident, ok := field.Type.(*ast.Ident); ok && ident.Name == "error" {
				for _, name := range field.Names {
					names.errorFields[name.Name] = true
				}
			}
		}
	case *ast.Field:
		if isLoggerType(decl.Type) {
			for _, name := range decl.Names {
				names.loggers[name.Name] = true
			}
		}
	case *ast.ValueSpec:
		for index, name := range decl.Names {
			if isLoggerType(decl.Type) || (index < len(decl.Values) && isLoggerValue(decl.Values[index])) {
				names.loggers[name.Name] = true
			}
		}
	case *ast.AssignStmt:
		for index, value := range decl.Rhs {
			if isLoggerValue(value) && index < len(decl.Lhs) {
				names.loggers[lastName(decl.Lhs[index])] = true
			}
		}
	}
	return true
}

func isLoggerType(expr ast.Expr) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok {
		return false
	}
	selector, ok := star.X.(*ast.SelectorExpr)
	return ok && lastName(selector.X) == "log" && selector.Sel.Name == "Logger"
}

func isLoggerValue(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	return ok && lastName(selector.X) == "log" && (selector.Sel.Name == "New" || selector.Sel.Name == "Default")
}

// lastName is the identifier an expression ends in: x, or the Sel of a.x.
func lastName(expr ast.Expr) string {
	switch value := expr.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		return value.Sel.Name
	}
	return ""
}

func (names logNames) isLogPrinter(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == "logf"
	case *ast.SelectorExpr:
		switch fn.Sel.Name {
		case "logf":
			return true
		case "Printf", "Print", "Println", "Fatalf", "Fatal", "Fatalln", "Panicf", "Panic", "Panicln":
			receiver := lastName(fn.X)
			return receiver == "log" || names.loggers[receiver] || isLoggerValue(fn.X)
		}
	}
	return false
}

// isRawError looks through every expression and call wrapping an argument; only
// the redactors end the search.
func (names logNames) isRawError(arg ast.Expr) bool {
	switch value := arg.(type) {
	case *ast.Ident:
		return isErrorName(value.Name)
	case *ast.SelectorExpr:
		return isErrorName(value.Sel.Name) || names.errorFields[value.Sel.Name]
	case *ast.BinaryExpr:
		return names.isRawError(value.X) || names.isRawError(value.Y)
	case *ast.ParenExpr:
		return names.isRawError(value.X)
	case *ast.CallExpr:
		if selector, ok := value.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Error" && len(value.Args) == 0 {
			return true
		}
		switch lastName(value.Fun) {
		case "SafeLogError", "BootError":
			return false
		case "Error":
			if selector, ok := value.Fun.(*ast.SelectorExpr); ok && lastName(selector.X) == "logsafe" {
				return false
			}
		}
		for _, inner := range value.Args {
			if names.isRawError(inner) {
				return true
			}
		}
	}
	return false
}

func isErrorName(name string) bool {
	lower := strings.ToLower(name)
	return lower == "err" || strings.HasSuffix(lower, "err")
}
