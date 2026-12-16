package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// The exact feature list is written out here on purpose: the header test
// elsewhere compares the response to the constant itself, so dropping a
// feature from the constant (or the header) would pass it.
func TestPermissionsPolicyListsExactlyTheDeclaredFeatures(t *testing.T) {
	want := []string{
		"geolocation", "camera", "microphone", "accelerometer", "gyroscope",
		"magnetometer", "payment", "usb", "serial", "hid", "bluetooth", "midi",
		"display-capture", "screen-wake-lock", "idle-detection",
		"xr-spatial-tracking", "publickey-credentials-get", "encrypted-media",
		"autoplay", "picture-in-picture", "fullscreen",
	}
	var parts []string
	for _, feature := range want {
		parts = append(parts, feature+"=()")
	}
	if got := strings.Join(parts, ", "); permissionsPolicyDefault != got {
		t.Fatalf("Permissions-Policy feature list changed:\n got %q\nwant %q", permissionsPolicyDefault, got)
	}
	if headerPermissionsPolicy != "Permissions-Policy" {
		t.Fatalf("header name = %q", headerPermissionsPolicy)
	}
}

// main() cannot run under go test, so the wiring is read from its source: the
// timestamped log writer, writing to stderr, and zero flags must be installed
// exactly once, before the first CLI dispatch. A second log.SetOutput or
// log.SetFlags anywhere in main() could undo it, so it fails the pin too.
func TestMainInstallsTheTimestampedLogWriterFirst(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	var body *ast.BlockStmt
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "main" && fn.Recv == nil {
			body = fn.Body
		}
	}
	if body == nil {
		t.Fatal("main.go has no main function")
	}

	var flagsStmts, outputStmts []int
	dispatch := -1
	for index, stmt := range body.List {
		ast.Inspect(stmt, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				pkg, _ := fn.X.(*ast.Ident)
				if pkg == nil || pkg.Name != "log" {
					return true
				}
				switch fn.Sel.Name {
				case "SetFlags":
					if len(call.Args) == 1 {
						if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == "0" {
							flagsStmts = append(flagsStmts, index)
							return true
						}
					}
					t.Errorf("main() calls log.SetFlags with something other than the literal 0 (statement %d)", index)
				case "SetOutput":
					if len(call.Args) == 1 && isStderrLogstampWriter(call.Args[0]) {
						outputStmts = append(outputStmts, index)
						return true
					}
					t.Errorf("main() calls log.SetOutput with something other than logstamp.Writer{Out: os.Stderr} (statement %d)", index)
				}
			case *ast.Ident:
				if fn.Name == "tryRunCLICommand" && dispatch < 0 {
					dispatch = index
				}
			}
			return true
		})
	}
	if len(flagsStmts) != 1 || len(outputStmts) != 1 {
		t.Fatalf("main() must set the log flags and output exactly once; found SetFlags(0) at %v and SetOutput(logstamp.Writer) at %v", flagsStmts, outputStmts)
	}
	if dispatch < 0 {
		t.Fatal("main() no longer calls tryRunCLICommand: the ordering this test pins has no anchor")
	}
	if flagsStmts[0] > dispatch || outputStmts[0] > dispatch {
		t.Fatalf("log wiring (flags stmt %d, output stmt %d) must precede the CLI dispatch (stmt %d)", flagsStmts[0], outputStmts[0], dispatch)
	}
}

func isStderrLogstampWriter(expr ast.Expr) bool {
	comp, ok := expr.(*ast.CompositeLit)
	if !ok {
		return false
	}
	typ, ok := comp.Type.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "Writer" {
		return false
	}
	if pkg, ok := typ.X.(*ast.Ident); !ok || pkg.Name != "logstamp" {
		return false
	}
	for _, element := range comp.Elts {
		pair, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, _ := pair.Key.(*ast.Ident)
		value, _ := pair.Value.(*ast.SelectorExpr)
		if key != nil && key.Name == "Out" && value != nil && value.Sel.Name == "Stderr" {
			return true
		}
	}
	return false
}
