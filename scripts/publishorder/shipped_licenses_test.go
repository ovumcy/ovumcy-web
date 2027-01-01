package publishorder

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const binariesPackageStep = "Build and package"

// shippedLicenses are the files a person who has only the image, or only an
// archive, reads the licenses from.
var shippedLicenses = []string{"LICENSE", "THIRD_PARTY_LICENSES.md", "THIRD_PARTY_LICENSE_TEXTS.txt"}

func runtimeStage(t *testing.T) string {
	t.Helper()
	content := workflowfile.Read(t, "Dockerfile")
	_, stage, found := strings.Cut(content, "\nFROM scratch AS runtime\n")
	if !found {
		t.Fatal("the Dockerfile has no `FROM scratch AS runtime` stage")
	}
	return stage
}

// TestTheImageCarriesTheLicenses holds the image's half, and the other side of
// the inventory's promise about it: whatever the runtime stage takes from the
// Alpine stage is named in the inventory, so a new data file cannot ship
// unlisted.
func TestTheImageCarriesTheLicenses(t *testing.T) {
	stage := runtimeStage(t)
	want := "\nCOPY --chown=0:0 --chmod=0644 " + strings.Join(shippedLicenses, " ") + " /usr/share/licenses/ovumcy/\n"
	if !strings.Contains(stage, want) {
		t.Errorf("the runtime stage lacks %q", strings.TrimSpace(want))
	}

	_, inventory, found := strings.Cut(workflowfile.Read(t, "THIRD_PARTY_LICENSES.md"), "\n## Runtime container image\n")
	if !found {
		t.Fatal("THIRD_PARTY_LICENSES.md has no section on the runtime container image")
	}
	copies := regexp.MustCompile(`(?m)^COPY --from=runtime-assets (.+)$`).FindAllStringSubmatch(stage, -1)
	listed := 0
	for _, line := range copies {
		words := slices.DeleteFunc(strings.Fields(line[1]), func(word string) bool { return strings.HasPrefix(word, "--") })
		target := words[len(words)-1]
		sources := words[:len(words)-1]
		if strings.HasPrefix(target, "/app/") {
			continue
		}
		if !strings.HasSuffix(target, "/") {
			sources = []string{target}
		}
		for _, shipped := range sources {
			listed++
			if !strings.Contains(inventory, "`"+shipped+"`") {
				t.Errorf("the image ships %s, which THIRD_PARTY_LICENSES.md does not name", shipped)
			}
		}
	}
	if listed < 5 {
		t.Errorf("read %d files the image takes from the Alpine stage, fewer than it ships: the reader has gone blind", listed)
	}
}

// TestTheArchivesCarryTheLicenses runs the packaging step with a stand-in for
// the compiler and opens what it packed.
func TestTheArchivesCarryTheLicenses(t *testing.T) {
	bash := requireBash(t)
	job := workflowfile.Job(t, binariesWorkflow, "build")
	shim := `
go() {
  while [ "$#" -gt 0 ]; do
    if [ "$1" = -o ]; then printf 'binary for %s\n' "$GOARCH" > "$2"; chmod +x "$2"; return 0; fi
    shift
  done
  return 1
}
`
	runner := t.TempDir()
	command := runBashScript(t, bash, job, binariesPackageStep, shim+stepScript(t, job, binariesPackageStep)+`
mkdir "$RUNNER_TEMP/opened"
for archive in "$RUNNER_TEMP"/out/assets/*.tar.gz; do gzip -dc "$archive" | tar -C "$RUNNER_TEMP/opened" -xf -; done
`)
	command.Dir = filepath.Join("..", "..")
	command.Env = append(os.Environ(),
		"RELEASE_TAG=v2.1.0", "TAG_SHA="+signedSHA, "TAG_EPOCH=1700000000", "RUNNER_TEMP="+posixPath(t, bash, runner))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("the packaging step failed: %v\n%s", err, output)
	}

	for _, arch := range []string{"amd64", "arm64"} {
		directory := filepath.Join(runner, "opened", "ovumcy_v2.1.0_linux_"+arch)
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		want := append([]string{"ovumcy"}, shippedLicenses...)
		slices.Sort(names)
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Errorf("the %s archive holds %q, want %q", arch, names, want)
		}
		for _, name := range shippedLicenses {
			packed, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				t.Fatal(err)
			}
			source, err := os.ReadFile(filepath.Join("..", "..", name))
			if err != nil {
				t.Fatal(err)
			}
			if string(packed) != string(source) {
				t.Errorf("the %s archive's %s is not the repository's", arch, name)
			}
		}
	}
}

// posixPath spells a directory the way the script's own shell does: GNU tar
// reads the colon of a Windows drive as a remote host.
func posixPath(t *testing.T, bash, directory string) string {
	t.Helper()
	command := exec.Command(bash, "-c", "pwd")
	command.Dir = directory
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}
