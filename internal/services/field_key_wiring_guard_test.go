package services

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	securityImportPath = "github.com/ovumcy/ovumcy-web/internal/security"
	securityDir        = "internal/security/"
)

// fieldKeyWiring is what the production source says must receive the previous
// key. Both sets are derived from the declarations, so a reader or a builder
// added later is held to the same rule without being listed here.
type fieldKeyWiring struct {
	// readers is the constructor of every type that takes a previous key
	// through a With/SetPreviousSecretKey method.
	readers map[string]bool
	// params is, per function name, the position of its previous key parameter.
	params map[string]int
}

func parseSources(t *testing.T, sources map[string]string) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fileSet := token.NewFileSet()
	files := map[string]*ast.File{}
	for path, source := range sources {
		file, err := parser.ParseFile(fileSet, path, source, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files[path] = file
	}
	return fileSet, files
}

func previousKeyParameter(name string, kind ast.Expr) bool {
	switch strings.ToLower(name) {
	case "previous", "previouskey", "previoussecretkey":
	default:
		return false
	}
	switch strings.TrimPrefix(strings.TrimPrefix(types.ExprString(kind), "..."), "[]") {
	case "byte", "[]byte", "string", "PreviousSecretKey":
		return true
	}
	return false
}

func deriveFieldKeyWiring(files map[string]*ast.File) fieldKeyWiring {
	wiring := fieldKeyWiring{readers: map[string]bool{}, params: map[string]int{}}
	for _, file := range files {
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			name := function.Name.Name
			if function.Recv != nil && (name == "WithPreviousSecretKey" || name == "SetPreviousSecretKey") {
				receiver := strings.TrimPrefix(types.ExprString(function.Recv.List[0].Type), "*")
				wiring.readers["New"+receiver] = true
			}
			position := 0
			for _, field := range function.Type.Params.List {
				for _, parameter := range field.Names {
					if previousKeyParameter(parameter.Name, field.Type) {
						wiring.params[name] = position
					}
					position++
				}
			}
		}
	}
	return wiring
}

// namesThePreviousKey reports whether the expression reads something called
// previous. It refuses nil, an empty value and the current key.
func namesThePreviousKey(expression ast.Expr) bool {
	found := false
	ast.Inspect(expression, func(node ast.Node) bool {
		if ident, ok := node.(*ast.Ident); ok && strings.Contains(strings.ToLower(ident.Name), "previous") {
			found = true
		}
		return !found
	})
	return found
}

func calledName(call *ast.CallExpr) string {
	switch function := call.Fun.(type) {
	case *ast.Ident:
		return function.Name
	case *ast.SelectorExpr:
		return function.Sel.Name
	}
	return ""
}

// check returns the ways the sources read stored fields without the previous
// key, and how often each constructor and builder was called.
func (wiring fieldKeyWiring) check(fileSet *token.FileSet, files map[string]*ast.File) ([]string, map[string]int) {
	var violations []string
	calls := map[string]int{}
	report := func(position token.Pos, message string) {
		violations = append(violations, fileSet.Position(position).Filename+": "+message)
	}
	for path, file := range files {
		insideSecurity := strings.HasPrefix(path, securityDir)
		securityName := ""
		for _, imported := range file.Imports {
			if value, _ := strconv.Unquote(imported.Path.Value); value == securityImportPath {
				securityName = "security"
				if imported.Name != nil {
					securityName = imported.Name.Name
				}
				if securityName == "." {
					report(imported.Pos(), "dot import of the security package hides DecryptField")
				}
			}
		}
		for _, decl := range file.Decls {
			// wired holds the constructor calls that receive the previous key in
			// their own chain or on the variable they were assigned to.
			wired := map[*ast.CallExpr]bool{}
			assigned := map[string]*ast.CallExpr{}
			var constructions []*ast.CallExpr
			ast.Inspect(decl, func(node ast.Node) bool {
				switch typed := node.(type) {
				case *ast.SelectorExpr:
					if ident, ok := typed.X.(*ast.Ident); ok && !insideSecurity && securityName != "" && ident.Name == securityName && typed.Sel.Name == "DecryptField" {
						report(typed.Pos(), "single-key security.DecryptField; use DecryptFieldWithPrevious")
					}
				case *ast.AssignStmt:
					if len(typed.Lhs) == 1 && len(typed.Rhs) == 1 {
						if target, ok := typed.Lhs[0].(*ast.Ident); ok {
							if call, ok := typed.Rhs[0].(*ast.CallExpr); ok {
								if root := constructorIn(call, wiring.readers); root != nil {
									assigned[target.Name] = root
								}
							}
						}
					}
				case *ast.CallExpr:
					name := calledName(typed)
					if wiring.readers[name] {
						calls[name]++
						constructions = append(constructions, typed)
					}
					// Inside internal/security the single-key opener passes nil on
					// purpose.
					if position, takes := wiring.params[name]; takes && !insideSecurity {
						calls[name]++
						if position >= len(typed.Args) || !namesThePreviousKey(typed.Args[position]) {
							report(typed.Pos(), name+" is called without the previous key")
						}
					}
					if name == "WithPreviousSecretKey" || name == "SetPreviousSecretKey" {
						if len(typed.Args) == 1 && namesThePreviousKey(typed.Args[0]) {
							selector, ok := typed.Fun.(*ast.SelectorExpr)
							if !ok {
								return true
							}
							if root := constructorIn(selector.X, wiring.readers); root != nil {
								wired[root] = true
							}
							if ident, ok := selector.X.(*ast.Ident); ok && assigned[ident.Name] != nil {
								wired[assigned[ident.Name]] = true
							}
						}
					}
				}
				return true
			})
			for _, call := range constructions {
				if !wired[call] {
					report(call.Pos(), calledName(call)+" is built without the previous key")
				}
			}
		}
	}
	sort.Strings(violations)
	return violations, calls
}

// constructorIn returns the reader constructor at the root of a method chain.
func constructorIn(expression ast.Expr, readers map[string]bool) *ast.CallExpr {
	for {
		call, ok := expression.(*ast.CallExpr)
		if !ok {
			return nil
		}
		if readers[calledName(call)] {
			return call
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil
		}
		expression = selector.X
	}
}

// Every non-test construction of a stored-field reader, and every call of a
// function that forwards the previous key, hands it over; nothing outside
// internal/security opens a field with the current key alone.
func TestASVS_V11_2_2_EveryStoredFieldReaderReceivesThePreviousKey(t *testing.T) {
	fileSet, files := parseSources(t, nonTestGoFiles(t, "internal", "cmd"))
	wiring := deriveFieldKeyWiring(files)

	// Anti-vacuity: what the derivation has to reach for the rules to measure
	// anything.
	for _, reader := range []string{"NewTOTPService", "NewWebhookSettingsService", "NewOIDCLogoutStateService"} {
		if !wiring.readers[reader] {
			t.Fatalf("the scan no longer derives %s as a reader: %v", reader, wiring.readers)
		}
	}
	for _, builder := range []string{"BuildNotifyService", "openWebhookCLIHandle", "RunNotifyCommand", "RunWebhookCommand"} {
		if _, ok := wiring.params[builder]; !ok {
			t.Fatalf("the scan no longer derives %s as taking the previous key: %v", builder, wiring.params)
		}
	}

	violations, calls := wiring.check(fileSet, files)
	for _, violation := range violations {
		t.Error(violation)
	}
	for reader := range wiring.readers {
		if calls[reader] == 0 {
			t.Errorf("no non-test code builds %s: the scan measures nothing for it", reader)
		}
	}
	for _, builder := range []string{"BuildNotifyService", "openWebhookCLIHandle", "RunNotifyCommand", "RunWebhookCommand"} {
		if calls[builder] == 0 {
			t.Errorf("no non-test code calls %s: the scan measures nothing for it", builder)
		}
	}

	// Each rule against a source that breaks it. The offending file is parsed
	// with the real ones, so it is judged by the same derived sets.
	const header = "package offender\nimport (\n\t\"" + securityImportPath + "\"\n)\n"
	for name, testCase := range map[string]struct{ body, want string }{
		"single-key open": {
			"func read(v string, k, a []byte) { _, _ = security.DecryptField(v, k, a) }",
			"single-key security.DecryptField",
		},
		"single-key open as a value": {
			"var open = security.DecryptField",
			"single-key security.DecryptField",
		},
		"two-factor service without it": {
			"func build() { s := services.NewTOTPService(users, key, nil); s.SetAcceptNextCode(true) }",
			"NewTOTPService is built without",
		},
		"webhook service without it": {
			"func build() { _ = services.NewWebhookSettingsService(users, key).WithURLPolicy(policy) }",
			"NewWebhookSettingsService is built without",
		},
		"logout service without it": {
			"func build() { _ = services.NewOIDCLogoutStateService(store, key) }",
			"NewOIDCLogoutStateService is built without",
		},
		"handed nil": {
			"func build() { _ = services.NewWebhookSettingsService(users, key).WithPreviousSecretKey(nil) }",
			"NewWebhookSettingsService is built without",
		},
		"handed the current key": {
			"func build() { s := services.NewTOTPService(users, key, nil); s.SetPreviousSecretKey(key) }",
			"NewTOTPService is built without",
		},
		"notify builder handed nil": {
			"func build() { _ = bootstrap.BuildNotifyService(repos, key, nil, i18n, true, policy) }",
			"BuildNotifyService is called without",
		},
		"notify builder with the keys swapped": {
			"func build() { _ = bootstrap.BuildNotifyService(repos, previousSecretKey, key, i18n, true, policy) }",
			"BuildNotifyService is called without",
		},
		"webhook command without the variadic key": {
			"func run() { _ = cli.RunWebhookCommand(config, key, policy, args) }",
			"RunWebhookCommand is called without",
		},
		"notify command without the variadic key": {
			"func run() { _ = cli.RunNotifyCommand(config, key, lang, location, true, policy, false, args) }",
			"RunNotifyCommand is called without",
		},
	} {
		t.Run(name, func(t *testing.T) {
			offendingSet, offending := parseSources(t, map[string]string{"internal/offender/offender.go": header + testCase.body})
			got, _ := wiring.check(offendingSet, offending)
			if !slices.ContainsFunc(got, func(violation string) bool { return strings.Contains(violation, testCase.want) }) {
				t.Fatalf("violations = %q, want one holding %q", got, testCase.want)
			}
		})
	}
}
