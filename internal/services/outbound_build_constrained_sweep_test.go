package services

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
)

// buildConstrainedOutboundReasons reads a file the type-checked load left out
// (another GOOS, a custom build tag) by syntax alone: an import of an outbound
// client package, or a call of a method named Deliver, is a client the
// declaration sweep never saw.
func buildConstrainedOutboundReasons(path string, source any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var reasons []string
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		if _, listed := outboundClientObjects[imported]; listed {
			reasons = append(reasons, "imports "+imported)
			continue
		}
		for _, prefix := range outboundClientPackagePrefixes {
			if strings.HasPrefix(imported, prefix) {
				reasons = append(reasons, "imports "+imported)
			}
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "Deliver" {
			reasons = append(reasons, "calls a Deliver method")
		}
		return true
	})
	return reasons, nil
}

// TestNoBuildConstrainedFileReachesAnOutboundClient covers what the
// type-checked sweep cannot load: a non-test file under cmd/ or internal/ that
// the build constraints of this run exclude. Such a file may not build or drive
// an outbound client at all; one that must is moved out from behind its
// constraint, where the declaration sweep names it.
func TestNoBuildConstrainedFileReachesAnOutboundClient(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}
	seen := map[string]bool{}
	for _, pkg := range loadEmailGuardTree(t) {
		for _, ignored := range pkg.IgnoredFiles {
			relative, err := filepath.Rel(root, ignored)
			if err != nil {
				t.Fatalf("relativize %s: %v", ignored, err)
			}
			relative = filepath.ToSlash(relative)
			if !strings.HasSuffix(relative, ".go") || strings.HasSuffix(relative, "_test.go") {
				continue
			}
			if !strings.HasPrefix(relative, "cmd/") && !strings.HasPrefix(relative, "internal/") {
				continue
			}
			seen[relative] = true
			reasons, err := buildConstrainedOutboundReasons(ignored, nil)
			if err != nil {
				t.Fatalf("parse %s: %v", relative, err)
			}
			for _, reason := range reasons {
				t.Errorf("%s sits behind a build constraint the sweep does not load and %s: move the client out from behind the constraint so TestOutboundNetworkClientsAreAClosedSet names it", relative, reason)
			}
		}
	}
	anchor := "internal/cli/password_prompt_windows.go"
	if runtime.GOOS == "windows" {
		anchor = "internal/cli/password_prompt_unix.go"
	}
	if !seen[anchor] {
		t.Fatalf("the sweep did not read %s, which this platform's build excludes; it read %v", anchor, sortedKeys(seen))
	}
}

func TestBuildConstrainedScanClassifiesItsOwnFixtures(t *testing.T) {
	cases := map[string]struct {
		source string
		flags  bool
	}{
		"http client":       {"package x\nimport \"net/http\"\nvar _ = http.DefaultClient\n", true},
		"oauth2 subpackage": {"package x\nimport _ \"golang.org/x/oauth2/jwt\"\n", true},
		"deliver call":      {"package x\nfunc f(d interface{ Deliver() }) { d.Deliver() }\n", true},
		"bystander":         {"package x\nimport \"os\"\nvar _ = os.Stdin\n", false},
	}
	for name, fixture := range cases {
		reasons, err := buildConstrainedOutboundReasons(name+".go", fixture.source)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (len(reasons) > 0) != fixture.flags {
			t.Errorf("%s: reasons %v, want flagged=%v", name, reasons, fixture.flags)
		}
	}
}
