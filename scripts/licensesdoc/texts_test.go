package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const repositoryRoot = "../.."

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readText(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(content), "\r\n", "\n")
}

func row(pkg, link string) string {
	return "| `" + pkg + "` | MIT | [license text](" + link + ") |"
}

func TestLicenseTextsCarryEveryFileOfEveryRow(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"go/LICENSE":                "the Go terms\n",
		"one/LICENSE":               "\r\nterms of one\r\n",
		"one/NOTICE":                "notice of one",
		"one/LICENSE-3RD-PARTY.md":  "others inside one",
		"one/license.go":            "package one",
		"one/README.md":             "not a license",
		"one/inner/deep/x.go":       "package deep",
		"one/inner/COPYING.txt":     "terms of the inner part",
		"two/License":               "terms of two",
		"two/LICENSES/ignored.text": "a directory is not a license file",
	})
	modules := []module{{"example.com/one", filepath.Join(tree, "one")}, {"example.com/one/two", filepath.Join(tree, "two")}}
	table := strings.Join([]string{
		"| Package | License | Text |", "| --- | --- | --- |",
		row("example.com/one/inner/deep", "https://example.com/one/blob/v1.0.0/inner/COPYING.txt"),
		row("example.com/one", "https://cs.opensource.google/one/+/v1.0.0:LICENSE"),
		row("example.com/one/two/sub", "https://example.com/two/blob/v1.0.0/License"),
	}, "\n")

	got, err := licenseTexts(table, modules, filepath.Join(tree, "go"))
	if err != nil {
		t.Fatal(err)
	}
	headings := regexp.MustCompile(`(?m)^={80}\n(.+)\n={80}$`).FindAllStringSubmatch(got, -1)
	var titles []string
	for _, heading := range headings {
		titles = append(titles, heading[1])
	}
	want := []string{
		"Go standard library and runtime: LICENSE",
		"example.com/one/inner/deep: COPYING.txt",
		"example.com/one: LICENSE", "example.com/one: LICENSE-3RD-PARTY.md", "example.com/one: NOTICE",
		"example.com/one/two/sub: License",
	}
	if !slices.Equal(titles, want) {
		t.Errorf("the headings are %q, want %q", titles, want)
	}
	for _, text := range []string{"\nterms of one\n", "\nnotice of one\n", "\nothers inside one\n", "\nterms of the inner part\n", "\nterms of two\n", "\nthe Go terms\n"} {
		if !strings.Contains(got, text) {
			t.Errorf("the texts lack %q", text)
		}
	}
	if strings.Contains(got, "\r") {
		t.Error("the texts keep a carriage return, so two systems would generate two files")
	}
}

func TestLicenseTextsRefuseWhatTheyCannotAccountFor(t *testing.T) {
	tree := writeTree(t, map[string]string{"go/LICENSE": "terms", "one/LICENSE": "terms", "bare/main.go": "package bare"})
	one := module{"example.com/one", filepath.Join(tree, "one")}
	bare := module{"example.com/bare", filepath.Join(tree, "bare")}
	rowOne := row("example.com/one", "https://example.com/one/blob/v1.0.0/LICENSE")
	for name, testCase := range map[string]struct {
		table, goRoot, want string
		modules             []module
	}{
		"a module with no row":    {rowOne, "go", "no table row speaks for it", []module{one, bare}},
		"a row with no module":    {rowOne, "go", "belongs to no module", nil},
		"a neighbour's prefix":    {row("example.com/one-more", "https://example.com/LICENSE"), "go", "belongs to no module", []module{one}},
		"a row it cannot read":    {"| `example.com/one` | MIT | see upstream |", "go", "a shape this command does not read", []module{one}},
		"no license file on disk": {row("example.com/bare", "https://example.com/bare/blob/v1.0.0/LICENSE"), "go", "holds no LICENSE", []module{bare}},
		"no toolchain license":    {rowOne, "missing", "Go standard library and runtime", []module{one}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := licenseTexts(testCase.table, testCase.modules, filepath.Join(tree, testCase.goRoot))
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Errorf("licenseTexts = %v, want a refusal saying %q", err, testCase.want)
			}
		})
	}
}

// committedReport is the go-licenses report the committed table stands for:
// its own rows, with the overridden ones as the tool reports them.
func committedReport(t *testing.T) string {
	t.Helper()
	_, table, err := replaceBlock(readText(t, inventoryPath), "")
	if err != nil {
		t.Fatal(err)
	}
	lines := overriddenReportRows()
	for line := range strings.SplitSeq(table, "\n") {
		cells := regexp.MustCompile("^\\| `([^`]+)` \\| ([^|]+) \\| \\[license text\\]\\(([^)]+)\\) \\|$").FindStringSubmatch(line)
		if cells == nil {
			continue
		}
		if _, overridden := overrides[cells[1]]; !overridden {
			lines = append(lines, strings.Join([]string{cells[1], cells[3], cells[2]}, ","))
		}
	}
	return strings.Join(lines, "\n")
}

// The committed texts are what the image and the archives carry. They are
// compared here against the module cache, on every run of the Go tests, and
// once more in CI beside a fresh go-licenses report.
func TestTheCommittedTextsAreThePinnedModulesOwn(t *testing.T) {
	t.Chdir(repositoryRoot)
	report := committedReport(t)
	if done, err := run([]string{"--check"}, strings.NewReader(report), "."); err != nil {
		t.Fatalf("-check over the committed files: %q, %v", done, err)
	}

	inventory, texts := readText(t, inventoryPath), readText(t, textsPath)
	stale := strings.Replace(texts, "MIT License", "MIT Licence", 1)
	firstRow := regexp.MustCompile("(?m)^\\| `github.com/google/uuid`.*\n").FindString(inventory)
	if stale == texts || firstRow == "" {
		t.Fatal("the committed files no longer hold the lines this test changes")
	}

	for name, files := range map[string]map[string]string{
		"a changed text":  {inventoryPath: inventory, textsPath: stale},
		"no texts at all": {inventoryPath: inventory},
	} {
		directory := writeTree(t, files)
		if _, err := run([]string{"--check"}, strings.NewReader(report), directory); err == nil || !strings.Contains(err.Error(), "-write-texts") {
			t.Errorf("%s: -check = %v, want the command that regenerates the texts", name, err)
		}
		if _, err := run([]string{"-write-texts"}, nil, directory); err != nil {
			t.Errorf("%s: -write-texts: %v", name, err)
		}
		if readText(t, filepath.Join(directory, textsPath)) != texts || readText(t, filepath.Join(directory, inventoryPath)) != inventory {
			t.Errorf("%s: -write-texts did not bring back the committed files", name)
		}
	}

	directory := writeTree(t, map[string]string{inventoryPath: strings.Replace(inventory, firstRow, "", 1), textsPath: stale})
	if _, err := run([]string{"--check"}, strings.NewReader(report), directory); err == nil || !strings.Contains(err.Error(), "is stale") {
		t.Errorf("a table that lacks a row: -check = %v", err)
	}
	if _, err := run([]string{"-write"}, strings.NewReader(report), directory); err != nil {
		t.Errorf("-write: %v", err)
	}
	if readText(t, filepath.Join(directory, textsPath)) != texts || readText(t, filepath.Join(directory, inventoryPath)) != inventory {
		t.Error("-write did not bring back the committed files")
	}
}

func TestRunRefusesWhatItCannotRead(t *testing.T) {
	t.Chdir(repositoryRoot)
	report := committedReport(t)
	inventory := readText(t, inventoryPath)
	goMod := readText(t, "go.mod")

	for name, args := range map[string][]string{
		"no mode": nil, "two modes": {"-write", "--check"}, "an unknown flag": {"-nope"},
	} {
		if _, err := run(args, strings.NewReader(report), "."); err != errUsage {
			t.Errorf("%s: %v, want the usage", name, err)
		}
	}
	for name, testCase := range map[string]struct {
		report, want string
		files        map[string]string
	}{
		"no inventory":               {report, inventoryPath, nil},
		"an inventory with no block": {report, "markers", map[string]string{inventoryPath: "nothing generated here\n"}},
		"an empty report":            {"", "empty", map[string]string{inventoryPath: inventory}},
		"a package nobody ships":     {report + "\nexample.com/stray,https://example.com/stray/LICENSE,MIT", "belongs to no module", map[string]string{inventoryPath: inventory}},
	} {
		if _, err := run([]string{"-write"}, strings.NewReader(testCase.report), writeTree(t, testCase.files)); err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("%s: %v, want a refusal saying %q", name, err, testCase.want)
		}
	}

	for name, files := range map[string]map[string]string{
		"no go.mod":             nil,
		"a module bumped alone": {"go.mod": "module x\n"},
		"no ./cmd/ovumcy":       {"go.mod": goMod},
	} {
		t.Run(name, func(t *testing.T) {
			documents := writeTree(t, map[string]string{inventoryPath: inventory})
			t.Chdir(writeTree(t, files))
			if _, err := run([]string{"-write-texts"}, nil, documents); err == nil {
				t.Error("the texts were written without the module they describe")
			}
			if _, err := os.Stat(filepath.Join(documents, textsPath)); err == nil {
				t.Error("a refused run left a texts file behind")
			}
		})
	}
}
