package ciguards

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

const (
	localChecks   = "scripts/check.sh"
	allGoPackages = "./cmd/... ./internal/... ./migrations/... ./scripts/... ./web/..."
)

// requiredChecks are the contexts main's ruleset requires, as read from
// `gh api repos/ovumcy/ovumcy-web/rules/branches/main`. The ruleset is not a
// file of this repository, so no test can see it change.
var requiredChecks = []string{
	"test", "race", "patch-coverage", "changelog-fragment",
	"e2e", "e2e-postgres-smoke", "e2e-cross-browser",
	"gosec", "govulncheck", "gitleaks", "trivy-fs", "trivy-image",
	"Analyze (go)", "Analyze (javascript-typescript)", "Analyze (actions)",
}

// runnerOnlySteps are the `run:` steps of the jobs below that the local command
// leaves out, each because it prepares the runner or is named in CONTRIBUTING.md
// as CI's alone.
var runnerOnlySteps = map[string]string{
	"Builder toolchain matches go.mod":                     "named in CONTRIBUTING.md",
	"Requirement table and evidence register":              "named in CONTRIBUTING.md",
	"Verify the restored binaries are the pinned versions": "the runner's tool cache",
	"Verify the restored binary is the pinned version":     "the runner's tool cache",
	"Install deadcode":                                     "installs a tool",
	"Install actionlint":                                   "installs a tool",
	"Install govulncheck":                                  "installs a tool",
	"Install frontend dependencies":                        "installs the packages",
	"Prepare security artifact directory":                  "the runner's artifact",
	"Determine base ref":                                   "the event's base",
	"Pass on merge queue runs":                             "the event",
	"Pass on dependency updates":                           "the event",
	"Fail on unhandled trigger":                            "the event",
}

// localSpelling is what check.sh writes where its command differs from the
// step's: the report the runner uploads, the base it fetched.
var localSpelling = map[string][]string{
	"Go dead code": {`"$tool_path" -test $packages`},
	"Licenses inventory matches the dependency graph": {"GOOS=linux CGO_ENABLED=0", "report ./cmd/ovumcy | go run ./scripts/licensesdoc -check"},
	"Committed bundles must match a fresh build":      {"git diff --exit-code -- web/static/", `test -z "$(git status --porcelain -- web/static/)"`},
	"Run gosec":                {`"$tool_path" -quiet ./cmd/... ./internal/...`},
	"Run govulncheck":          {`GOVULNCHECK_VERSION || return` + "\n" + `  "$tool_path" $packages`},
	"Check changelog fragment": {"go run ./scripts/changelogd check"},
}

var (
	stepName    = regexp.MustCompile(`(?m)^        name: (.+)$|^      - name: (.+)$`)
	oneLineRun  = regexp.MustCompile(`(?m)^        run: ([^|>\n].*)$`)
	hasRun      = regexp.MustCompile(`(?m)^        run:`)
	installedGo = regexp.MustCompile(`"\$\(go env GOPATH\)/bin/[a-z-]+"`)
)

// TestTheLocalCommandRunsWhatCIRuns reads every step of the jobs a workstation
// can repeat. A step that check.sh does not carry, and that is not declared
// above, is a check a contributor first meets in a red pull request.
func TestTheLocalCommandRunsWhatCIRuns(t *testing.T) {
	script := workflowfile.Read(t, localChecks)
	if !strings.Contains(script, "\npackages=\""+allGoPackages+"\"\n") {
		t.Fatalf("%s no longer names the module's Go trees as CI does", localChecks)
	}
	seen := map[string]bool{}
	for _, job := range []struct{ workflow, job string }{
		{ciWorkflow, "test-go-analysis"}, {ciWorkflow, "test-frontend"}, {ciWorkflow, "patch-coverage"},
		{securityWorkflow, "gosec"}, {securityWorkflow, "govulncheck"},
		{".github/workflows/changelog.yml", "changelog-fragment"},
	} {
		for _, step := range workflowfile.Steps(workflowfile.Job(t, job.workflow, job.job)) {
			if !hasRun.MatchString(step) {
				continue
			}
			match := stepName.FindStringSubmatch(step)
			if match == nil {
				t.Errorf("%s, job %s has a `run:` step with no name", job.workflow, job.job)
				continue
			}
			name := match[1] + match[2]
			seen[name] = true
			if _, declared := runnerOnlySteps[name]; declared {
				continue
			}
			wanted, declared := localSpelling[name]
			if !declared {
				command := oneLineRun.FindStringSubmatch(step)
				if command == nil {
					t.Errorf("%s, job %s: %q is a new multi-line check; give it to %s and name its command here", job.workflow, job.job, name, localChecks)
					continue
				}
				line := strings.ReplaceAll(strings.Trim(command[1], "'"), allGoPackages, "$packages")
				wanted = []string{installedGo.ReplaceAllString(line, `"$$tool_path"`)}
			}
			for _, command := range wanted {
				if !strings.Contains(script, command) {
					t.Errorf("%s, job %s runs %q; %s has no `%s`", job.workflow, job.job, name, localChecks, command)
				}
			}
		}
	}
	for name := range runnerOnlySteps {
		if !seen[name] {
			t.Errorf("the step %q is declared here and no job has it", name)
		}
	}
	for name := range localSpelling {
		if !seen[name] {
			t.Errorf("the step %q is declared here and no job has it", name)
		}
	}
}

// TestTheLocalCommandBuildsAToolAsCIDoes: a tool CI builds against its own
// golang.org/x/tools fails on every package when it is installed plainly, and
// the command would put that down to the change.
func TestTheLocalCommandBuildsAToolAsCIDoes(t *testing.T) {
	const action = "uses: ./.github/actions/go-install-on-xtools\n"
	script := workflowfile.Read(t, localChecks)
	built := regexp.MustCompile(action + ` +with:\n +package: (\S+)\n +version: \$\{\{ env\.(\w+) \}\}\n +xtools-version: \$\{\{ env\.ANALYSIS_XTOOLS_VERSION \}\}\n`)
	uses, read := 0, 0
	for _, workflow := range []string{ciWorkflow, securityWorkflow} {
		content := workflowfile.Read(t, workflow)
		uses += strings.Count(content, action)
		for _, match := range built.FindAllStringSubmatch(content, -1) {
			read++
			if want := " " + match[1] + " " + match[2] + " xtools || return\n"; !strings.Contains(script, want) {
				t.Errorf("%s builds %s against its own x/tools; %s has no `%s`", workflow, match[1], localChecks, strings.TrimSpace(want))
			}
		}
	}
	if marked := strings.Count(script, " xtools || return\n"); read == 0 || read != uses || marked != read {
		t.Errorf("CI builds %d tools this way, this test read %d and %s marks %d", uses, read, localChecks, marked)
	}
}

// TestContributingNamesEveryCheckThatStopsAMerge holds the table to the
// required checks, and to the names the local command accepts.
func TestContributingNamesEveryCheckThatStopsAMerge(t *testing.T) {
	guide := workflowfile.Read(t, "CONTRIBUTING.md")
	for _, check := range requiredChecks {
		if !strings.Contains(guide, "\n| `"+check+"` |") {
			t.Errorf("CONTRIBUTING.md has no row for the required check %q", check)
		}
	}
	script := workflowfile.Read(t, localChecks)
	names := regexp.MustCompile(`(?m)^all="(.+)"$`).FindStringSubmatch(script)
	if names == nil {
		t.Fatalf("%s no longer lists its checks in all=", localChecks)
	}
	for name := range strings.FieldsSeq(names[1]) {
		if !strings.Contains(guide, "`"+name+"`") {
			t.Errorf("CONTRIBUTING.md does not name the local check %q", name)
		}
	}
	for _, function := range regexp.MustCompile(`(?m)^check_(\w+)\(\)`).FindAllStringSubmatch(script, -1) {
		if name := strings.ReplaceAll(function[1], "_", "-"); !strings.Contains(" "+names[1]+" ", " "+name+" ") {
			t.Errorf("%s has the check %q and a full run leaves it out: all= does not name it", localChecks, name)
		}
	}
}

// TestTheLocalCommandNeverCallsAMissingAnswerAPass runs check.sh in a small
// repository of its own, with a stand-in for go.
func TestTheLocalCommandNeverCallsAMissingAnswerAPass(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is required to run %s: %v", localChecks, err)
	}
	// A function outranks PATH, and an exported one reaches the script's shell.
	// `command` is one of them so that gosec is missing on every machine.
	shim := `
go() {
  case "$1" in
    env) echo /nowhere ;;
    version) printf '\tmod\texample.com/tool\t%s\n\tdep\tgolang.org/x/tools\tv0.0.2\n' "$TOOL_VERSION" ;;
    vet) return "${VET:-0}" ;;
  esac
}
deadcode() { printf '%s' "${DEAD:-}"; }
staticcheck() { :; }
command() { [ "$2" != gosec ] && builtin command "$@"; }
export -f go deadcode staticcheck command
exec bash scripts/check.sh "$@"
`
	root := t.TempDir()
	if output, err := exec.Command("git", "init", "--quiet", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	for name, content := range map[string]string{
		"run.sh":                         shim,
		"scripts/check.sh":               workflowfile.Read(t, localChecks),
		"scripts/new.go":                 "package scripts\n",
		".github/workflows/ci.yml":       workflowfile.Read(t, ciWorkflow),
		".github/workflows/security.yml": workflowfile.Read(t, securityWorkflow),
	} {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pin := func(variable string) string {
		found := regexp.MustCompile(`(?m)^ *` + variable + `: *(\S+)$`).FindStringSubmatch(workflowfile.Read(t, ciWorkflow))
		if found == nil {
			t.Fatalf("ci.yml no longer pins %s", variable)
		}
		return found[1]
	}
	deadcode, staticcheck, xtools := pin("DEADCODE_VERSION"), pin("STATICCHECK_VERSION"), pin("ANALYSIS_XTOOLS_VERSION")
	for _, testCase := range []struct {
		name string
		args []string
		env  []string
		code int
		want []string
	}{
		{"everything passes", []string{"vet", "deadcode"}, nil, 0, []string{"passed: vet deadcode\n", "FAILED: none\n", "NOT RUN: none\n"}},
		{"one fails and the next still runs", []string{"vet", "deadcode"}, []string{"VET=1"}, 1, []string{"passed: deadcode\n", "FAILED: vet\n"}},
		{"findings with a zero exit", []string{"deadcode"}, []string{"DEAD=unused.go: f"}, 1, []string{"unused.go: f", "FAILED: deadcode\n"}},
		{"a missing tool", []string{"vet", "gosec"}, nil, 1, []string{"gosec is not installed", " golang.org/x/tools@" + xtools + " && ", "passed: vet\n", "NOT RUN: gosec\n"}},
		{"no node_modules", []string{"frontend"}, nil, 1, []string{"run npm ci", "NOT RUN: frontend\n"}},
		{"Go files not committed", []string{"go-test"}, nil, 1, []string{"patch coverage was not judged", "NOT RUN: go-test\n"}},
		{"another version", []string{"deadcode"}, []string{"TOOL_VERSION=v0.0.1"}, 0, []string{"this is deadcode v0.0.1; CI runs " + deadcode + " and", "deadcode@" + deadcode + "\n"}},
		{"CI's version on another x/tools", []string{"staticcheck"}, []string{"TOOL_VERSION=" + staticcheck}, 0,
			[]string{"this is staticcheck " + staticcheck + " with golang.org/x/tools v0.0.2; CI runs " + staticcheck + " with golang.org/x/tools " + xtools}},
		{"an unknown name", []string{"vet", "lint"}, nil, 2, []string{"no check is called 'lint'"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			command := exec.Command(bash, append([]string{"run.sh"}, testCase.args...)...)
			command.Dir = root
			command.Env = append(append(os.Environ(), "TOOL_VERSION="+deadcode), testCase.env...)
			output, _ := command.CombinedOutput()
			if code := command.ProcessState.ExitCode(); code != testCase.code {
				t.Errorf("check.sh ended with %d, want %d:\n%s", code, testCase.code, output)
			}
			for _, want := range testCase.want {
				if !strings.Contains(string(output), want) {
					t.Errorf("check.sh did not say %q:\n%s", want, output)
				}
			}
		})
	}

	t.Run("no commit to judge", func(t *testing.T) {
		for _, args := range [][]string{
			{"config", "user.name", "test"},
			{"config", "user.email", "test@example.com"},
			{"config", "commit.gpgsign", "false"},
			{"config", "core.hooksPath", "none"},
			{"add", "."},
			{"commit", "--quiet", "-m", "all"},
		} {
			if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, output)
			}
		}
		command := exec.Command(bash, "run.sh", "go-test")
		command.Dir = root
		command.Env = append(os.Environ(), "BASE_REF=HEAD")
		output, _ := command.CombinedOutput()
		if code := command.ProcessState.ExitCode(); code != 1 {
			t.Errorf("check.sh ended with %d, want 1:\n%s", code, output)
		}
		for _, want := range []string{"the commits since HEAD change no file", "NOT RUN: go-test\n"} {
			if !strings.Contains(string(output), want) {
				t.Errorf("check.sh did not say %q:\n%s", want, output)
			}
		}
	})
}
