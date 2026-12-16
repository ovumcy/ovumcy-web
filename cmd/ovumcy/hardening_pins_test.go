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
// timestamped log writer and zero flags must be installed before the first CLI
// dispatch, or every later log line loses its UTC stamp.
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

	setFlags, setOutput, dispatch := -1, -1, -1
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
				if fn.Sel.Name == "SetFlags" && len(call.Args) == 1 {
					if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == "0" && setFlags < 0 {
						setFlags = index
					}
				}
				if fn.Sel.Name == "SetOutput" && len(call.Args) == 1 {
					if comp, ok := call.Args[0].(*ast.CompositeLit); ok && setOutput < 0 {
						if sel, ok := comp.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Writer" {
							if x, ok := sel.X.(*ast.Ident); ok && x.Name == "logstamp" {
								setOutput = index
							}
						}
					}
				}
			case *ast.Ident:
				if fn.Name == "tryRunCLICommand" && dispatch < 0 {
					dispatch = index
				}
			}
			return true
		})
	}
	if setFlags < 0 || setOutput < 0 {
		t.Fatalf("main() must call log.SetFlags(0) and log.SetOutput(logstamp.Writer{...}); found flags=%d output=%d", setFlags, setOutput)
	}
	if dispatch < 0 {
		t.Fatal("main() no longer calls tryRunCLICommand: the ordering this test pins has no anchor")
	}
	if setFlags > dispatch || setOutput > dispatch {
		t.Fatalf("log wiring (flags stmt %d, output stmt %d) must precede the CLI dispatch (stmt %d)", setFlags, setOutput, dispatch)
	}
}
