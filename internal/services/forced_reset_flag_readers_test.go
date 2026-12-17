package services

import (
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"golang.org/x/tools/go/packages"
)

// mustChangePasswordReaders are the production functions allowed to READ
// models.User.MustChangePassword. Everything that routes a sign-in, honours a
// second-factor grant or validates a session asks forcedResetPending instead,
// because the raw flag outlives the password it asks to replace (WEB-626): a
// site reading the column directly would strand that account again.
var mustChangePasswordReaders = map[string]string{
	"internal/services.forcedResetPending": "the one reading of the flag; the current-user payload reports it through ForcedResetPending",
}

// TestMustChangePasswordIsReadOnlyThroughForcedResetPending resolves every
// selector by declaration (types.Info), so a read through an alias, a pointer
// or a struct copy is found as well as the plain field spelling.
func TestMustChangePasswordIsReadOnlyThroughForcedResetPending(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	config := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo |
			packages.NeedImports | packages.NeedDeps,
		Dir: "../..",
	}
	loaded, err := testpackages.Load(config, "./internal/...", "./cmd/...")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if packages.PrintErrors(loaded) > 0 {
		t.Fatal("type-checking the tree reported errors")
	}

	field := mustChangePasswordField(t, loaded)
	readers := map[string]bool{}
	for _, pkg := range loaded {
		for _, file := range pkg.Syntax {
			for _, reader := range fieldReaders(pkg, file, field) {
				readers[reader] = true
			}
		}
	}

	var unexpected []string
	for reader := range readers {
		if _, ok := mustChangePasswordReaders[reader]; !ok {
			unexpected = append(unexpected, reader)
		}
	}
	sort.Strings(unexpected)
	if len(unexpected) > 0 {
		t.Fatalf("MustChangePassword is read outside forcedResetPending: %s", strings.Join(unexpected, ", "))
	}
	for name := range mustChangePasswordReaders {
		if !readers[name] {
			t.Fatalf("allowed reader %s reads nothing; drop its entry or the walk went blind", name)
		}
	}
}

func mustChangePasswordField(t *testing.T, loaded []*packages.Package) *types.Var {
	t.Helper()
	for _, pkg := range loaded {
		if !strings.HasSuffix(pkg.PkgPath, "/internal/models") {
			continue
		}
		user, ok := pkg.Types.Scope().Lookup("User").(*types.TypeName)
		if !ok {
			break
		}
		structType := user.Type().Underlying().(*types.Struct)
		for i := range structType.NumFields() {
			if f := structType.Field(i); f.Name() == "MustChangePassword" {
				return f
			}
		}
	}
	t.Fatal("models.User.MustChangePassword is declared nowhere in the loaded tree")
	return nil
}

// fieldReaders names the function enclosing each read of field in file. A
// write (the left side of an assignment) and a composite-literal key are not
// reads.
func fieldReaders(pkg *packages.Package, file *ast.File, field *types.Var) []string {
	var found []string
	written := map[*ast.SelectorExpr]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		if assign, ok := node.(*ast.AssignStmt); ok && assign.Tok == token.ASSIGN {
			for _, lhs := range assign.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok {
					written[sel] = true
				}
			}
		}
		return true
	})
	short := strings.TrimPrefix(pkg.PkgPath, "github.com/ovumcy/ovumcy-web/")
	for _, decl := range file.Decls {
		// A read in a package-level initializer has no enclosing function; it
		// is reported under the file so the guard does not go blind there.
		name := short + ".<package-level " + pkg.Fset.Position(decl.Pos()).Filename + ">"
		var root ast.Node = decl
		if fn, ok := decl.(*ast.FuncDecl); ok {
			if fn.Body == nil {
				continue
			}
			name, root = short+"."+fn.Name.Name, fn.Body
		}
		ast.Inspect(root, func(node ast.Node) bool {
			sel, ok := node.(*ast.SelectorExpr)
			if !ok || written[sel] {
				return true
			}
			if pkg.TypesInfo.Uses[sel.Sel] == field {
				found = append(found, name)
			}
			return true
		})
	}
	return found
}
