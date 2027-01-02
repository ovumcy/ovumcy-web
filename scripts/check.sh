#!/usr/bin/env bash
# Runs the checks a pull request must pass and a workstation can run.
#
#   bash scripts/check.sh                 every check below, the Go tests last
#   bash scripts/check.sh vet frontend    only the named ones
#
# The commands are the ones CI runs; scripts/ciguards refuses a step in CI that
# this file neither runs nor is known to leave out. CONTRIBUTING.md says which
# required check each name belongs to and which checks only CI can run.
#
# A check whose tool is missing is reported as NOT RUN and the command fails: an
# answer nobody got is not a pass. Nothing is installed, and no file is written
# outside web/static/ (`frontend` rebuilds it) and the temporary directory.
set -uo pipefail

root="$(git rev-parse --show-toplevel)" && cd "$root" || exit 2

packages="./cmd/... ./internal/... ./migrations/... ./scripts/... ./web/..."
base="${BASE_REF:-origin/main}"
not_run=75

# pin <variable> prints the version CI holds in it.
pin() { sed -n "s/^ *$1: *//p" .github/workflows/ci.yml .github/workflows/security.yml | head -n 1; }

# tool <command> <import path> <variable holding CI's version> [xtools]
# finds the tool, and says so when it is not built as CI builds it. `xtools` marks
# the ones CI builds against a golang.org/x/tools of its own choice, because theirs
# may not read what the Go toolchain writes (.github/actions/go-install-on-xtools).
tool() {
  local path pinned wanted build version
  pinned="$(pin "$3")"
  wanted="$pinned"
  build="go install $2@$pinned"
  if [ "${4:-}" = xtools ]; then
    wanted="$pinned with golang.org/x/tools $(pin ANALYSIS_XTOOLS_VERSION)"
    build="dir=\"\$(mktemp -d)\" && go -C \"\$dir\" mod init build && go -C \"\$dir\" get $2@$pinned golang.org/x/tools@$(pin ANALYSIS_XTOOLS_VERSION) && go -C \"\$dir\" install $2"
  fi
  path="$(command -v "$1" || command -v "$(go env GOPATH)/bin/$1")" || {
    printf '%s\n' "$1 is not installed. CI runs $wanted. To build it:" "  $build"
    return "$not_run"
  }
  # Git Bash names a program without the .exe that go looks for.
  [ -f "$path.exe" ] && path="$path.exe"
  version="$(go version -m "$path" | awk -v xtools="${4:-}" '
    $1 == "mod" { printf "%s", $3 }
    $1 == "dep" && $2 == "golang.org/x/tools" && xtools { printf " with %s %s", $2, $3 }')"
  if [ "$version" != "$wanted" ]; then
    printf '%s\n' "note: this is $1 ${version:-of an unknown version}; CI runs $wanted and may judge differently. To build that one:" "  $build"
  fi
  tool_path="$path"
}

check_changelog() { BASE_REF="$base" go run ./scripts/changelogd check; }

check_archcheck() { go run ./scripts/archcheck; }

check_vet() { go vet $packages; }

check_staticcheck() {
  tool staticcheck honnef.co/go/tools/cmd/staticcheck STATICCHECK_VERSION xtools || return
  "$tool_path" $packages
}

check_golangci() {
  tool golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint GOLANGCI_LINT_VERSION xtools || return
  "$tool_path" run $packages
}

# deadcode exits 0 with findings, so its output is the answer.
check_deadcode() {
  tool deadcode golang.org/x/tools/cmd/deadcode DEADCODE_VERSION || return
  local findings
  findings="$("$tool_path" -test $packages)" || return
  [ -z "$findings" ] || { printf '%s\n' "$findings"; return 1; }
}

check_actionlint() {
  tool actionlint github.com/rhysd/actionlint/cmd/actionlint ACTIONLINT_VERSION || return
  "$tool_path" -shellcheck=
}

check_licenses() {
  tool go-licenses github.com/google/go-licenses GO_LICENSES_VERSION || return
  GOOS=linux CGO_ENABLED=0 "$tool_path" report ./cmd/ovumcy | go run ./scripts/licensesdoc -check
}

check_gosec() {
  tool gosec github.com/securego/gosec/v2/cmd/gosec GOSEC_VERSION xtools || return
  "$tool_path" -quiet ./cmd/... ./internal/...
}

check_govulncheck() {
  tool govulncheck golang.org/x/vuln/cmd/govulncheck GOVULNCHECK_VERSION || return
  "$tool_path" $packages
}

check_frontend() {
  [ -d node_modules ] || { echo "node_modules is missing: run npm ci."; return "$not_run"; }
  npm run lint:js && npm run lint:types && npm run test:unit && npm run build || return
  git diff --exit-code -- web/static/ && test -z "$(git status --porcelain -- web/static/)" && return
  echo "web/static/ is not what the sources build: commit the files the build just wrote."
  return 1
}

# One run answers both `test` and `patch-coverage`. The profile is new each time:
# patchcov believes an old one (TESTING.md, "Checking patch coverage locally").
# It judges commits only and refuses without them. `go run` turns every exit code
# of a program into 1, so the two cases it has no answer for are told apart here.
check_go_test() {
  local profile answer
  profile="$(mktemp)" || return
  go test $packages -timeout 30m -count=1 \
    -covermode=atomic -coverprofile="$profile" -coverpkg="${packages// /,}"
  answer=$?
  if [ "$answer" -ne 0 ]; then
    :
  elif [ -n "$(git status --porcelain --untracked-files=all -- '*.go')" ]; then
    echo "The tests pass, but patch coverage was not judged: there are Go files that are not committed. Commit them and run go-test again."
    answer="$not_run"
  elif git diff --quiet "$base...HEAD" --; then
    echo "The tests pass, but patch coverage was not judged: the commits since $base change no file."
    answer="$not_run"
  else
    COVERAGE_FILE="$profile" BASE_REF="$base" go run ./scripts/patchcov
    answer=$?
  fi
  rm -f "$profile"
  return "$answer"
}

all="changelog archcheck vet staticcheck golangci deadcode actionlint licenses gosec govulncheck frontend go-test"
[ "$#" -gt 0 ] || set -- $all
for name in "$@"; do
  case " $all " in
    *" $name "*) ;;
    *) echo "check.sh: no check is called '$name'; there are: $all" >&2; exit 2 ;;
  esac
done

passed="" failed="" skipped=""
for name in "$@"; do
  echo "== $name"
  "check_${name//-/_}"
  case $? in
    0) passed="$passed $name" ;;
    "$not_run") skipped="$skipped $name" ;;
    *) failed="$failed $name" ;;
  esac
done

echo
echo "passed:${passed:- none}"
echo "FAILED:${failed:- none}"
echo "NOT RUN:${skipped:- none}"
echo "Only CI runs the rest; CONTRIBUTING.md lists it."
[ -z "$failed$skipped" ]
