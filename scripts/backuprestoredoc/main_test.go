// Package backuprestoredoc EXECUTES the backup and restore runbook in
// docs/self-hosted.md instead of trusting its prose.
//
// The runbook documents two procedures, one per storage engine, and makes a
// specific claim about each: the Postgres restore, with the schema dropped
// first and `psql` run under `-v ON_ERROR_STOP=1`, brings back every table,
// row and sequence the dump carried; the SQLite named-volume archive captures
// `ovumcy.db`, `ovumcy.db-wal` and `ovumcy.db-shm` together, and the restore
// puts them back. Until this package, both claims and all four destructive
// commands existed only as prose — a repository-wide search for `pg_dump`,
// `ON_ERROR_STOP`, the schema drop, `docker volume rm` or `tar xzf` matched
// documentation and the changelog, never a test, a script or a workflow — so a
// real incident would have been the first end-to-end run of either.
//
// The commands are therefore READ OUT OF THE DOCUMENT and executed verbatim
// against ephemeral resources. Nothing here restates a command as a Go string
// literal. What each half substitutes, and why the substitution is the thing
// that keeps a `go test ./...` on a self-hoster’s own machine away from a real
// deployment, is stated where it happens: composeExecPrefix below for Postgres,
// the volume name and the compose lifecycle bracket in volume_test.go, and
// refusedInAnExecutedCommand in shell_test.go, which refuses to run whatever a
// substitution missed. A drift between the prose an operator follows and a
// procedure that works is what turns this red.
//
// What the two halves cover:
//
//   - the documented `pg_dump` backup block, and the documented restore block
//     whole — the checks on the chosen dump and the rollback dump, which have
//     to come before the destructive line, then dropping and recreating the
//     `public` schema and the `-v ON_ERROR_STOP=1` replay — run with only its
//     placeholder pointed at the timestamped dump the backup actually wrote;
//   - the same restore refusing a dump cut off before its completion line,
//     and the named-volume restore an empty archive, before anything is
//     destroyed;
//   - the claim about what that restore leaves behind, over the application’s
//     own migrated schema and with a deliberately drifted intermediate
//     generation, so a restore that moved nothing cannot pass. What "the same
//     export" means, and the two differences that survive any restore, are
//     export_compare_test.go’s subject;
//   - the runbook’s own "data intact, or drifted since the backup" table row —
//     the restore that exits 0 having restored no row — as the counterfactual
//     that makes the drop step and ON_ERROR_STOP load-bearing rather than
//     decorative, down to the sequences it rewinds and the collision that
//     follows;
//   - the documented named-volume archive and restore (`tar czf` / `docker
//     volume rm` + `create` / `tar xzf`), against an ephemeral volume holding
//     the application’s own SQLite database, drifted the same three ways and
//     read back through the repositories;
//   - the whole-WAL-set claim: the fixture is written with the connection held
//     OPEN, so the rows are in `ovumcy.db-wal` rather than in the database
//     file, and an archive that missed the sidecars restores the clean, empty
//     instance the runbook’s Post-Restore Verification warns about.
//
// What stays outside, deliberately: `docker compose down` / `up -d` are
// asserted present in the restore block and then removed rather than run —
// this package never starts the application, it writes the volume and reads it
// back itself — and the operator-side checklist in Post-Restore Verification,
// which is performed against a running instance and cannot be seen from here.
// Two properties that CAN be seen from here are checked instead:
// TestPostRestoreVerificationPointsAtTheCalendarFeedNote and
// TestPostRestoreVerificationPointsAtTheErasureNote hold the checklist to the
// two cross-references an operator needs — and, for the second, to the
// specific claims docs/gdpr.md makes about what a restore does to data a
// clear-data or account-deletion request already removed — since nothing else
// enforces either.
package backuprestoredoc

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	// runbookPath is the operator document under test, and postgresSection the
	// heading whose fenced blocks are the Postgres procedure — the named-volume
	// sections are volume_test.go's. Reading a named section rather than the
	// whole file keeps every extraction honest: a renamed or removed heading
	// fails there instead of quietly matching some other `pg_dump` further down
	// the page.
	runbookPath     = "docs/self-hosted.md"
	postgresSection = "## Backup and Restore Contract"

	// postRestoreSection is the checklist an operator works through after a
	// restore, and the two constants under it are the ends of the one
	// cross-reference it has to carry. The link itself is DERIVED from the
	// heading rather than written out a second time, so a heading that is
	// reworded takes the expected anchor with it instead of leaving a link that
	// still matches a section that no longer exists.
	postRestoreSection      = "## Post-Restore Verification"
	calendarFeedNoteDoc     = "docs/gdpr.md"
	calendarFeedNoteHeading = "## Backup Restore and the Calendar Feed"

	// erasureNoteDoc and erasureNoteHeading are the checklist's second
	// cross-reference, same shape as the calendar-feed one above: a restore
	// also brings back rows a `clear-data` or account-deletion request removed
	// after the backup was taken, and gdpr.md is where an operator is told
	// what that means and what to do about it.
	erasureNoteDoc     = "docs/gdpr.md"
	erasureNoteHeading = "## Backup Restore and Erasure"

	// The claims that make the erasure passages load-bearing rather than
	// decorative, one per side of the cross-reference. Each is a short
	// fragment distinctive enough that ordinary rewording of the sentences
	// around it leaves the fragment standing, while deleting or hollowing out
	// the passage removes it along with everything else — pinning the claim
	// instead of quoting the paragraph whole.
	//
	// Every fragment below carries its OWN negation where the claim it pins is
	// a negative one, rather than stopping just short of it: a fragment that
	// reads as a positive claim on its own, extracted from a sentence whose
	// negation sits just outside it in the document ("Neither operation
	// leaves a tombstone" pinned as merely "leaves a tombstone"), stays green
	// on the exact inverse of the claim — flip the quantifier in the document
	// ("Each operation leaves a tombstone... so a restore CAN tell") and the
	// substring this guard looks for is still there.
	runbookErasureConsequenceClaim = "erasure did not happen in the restored database"
	runbookErasureNoTombstoneClaim = "no server-side memory of having run"
	runbookErasureRemedyClaim      = "re-apply it manually"
	gdprErasureConsequenceClaim    = "silently undo a data subject's erasure request"
	gdprErasureNoTombstoneClaim    = "no way to tell that an erasure ran"
	gdprErasureRemedyClaim         = "re-apply any request timestamped after the backup"

	// composeExecPrefix is how the runbook reaches the database: the bundled
	// compose stack's postgres service, without a TTY. It is the ONE part of a
	// documented command this guard rewrites — `docker exec -i <container>` is
	// the same call against a container named directly instead of resolved by
	// service name — and everything to its right, redirections and pipes
	// included, runs exactly as written. A runbook that switches transport
	// (podman, a remote psql, a different service name) stops containing this
	// prefix and fails the extraction rather than silently running something
	// else.
	composeExecPrefix = "docker compose exec -T postgres"

	// The two additions the runbook declares load-bearing. They are asserted
	// present, not supplied: the guard would otherwise pass on a document that
	// had dropped them.
	dropSchemaStatement = "DROP SCHEMA public CASCADE"
	createSchemaClause  = "CREATE SCHEMA public"
	onErrorStopFlag     = "-v ON_ERROR_STOP=1"
)

// bashBlock matches one fenced shell block of the runbook.
var bashBlock = regexp.MustCompile("(?s)```bash\n(.*?)```")

const (
	// dumpVariable names the dump in both Postgres blocks: the backup assigns
	// it a timestamped name, the restore assigns it the generation to restore
	// and replays from it.
	dumpVariable = "DUMP_FILE"
	// rollbackVariable names the copy of the current data each restore block
	// writes before anything is destroyed.
	rollbackVariable = "ROLLBACK_FILE"
)

// postgresRestoreSafeguards are the restore's own lines that must have run
// before the schema is dropped: the chosen dump checked, and the rollback dump
// in place under its final name.
var postgresRestoreSafeguards = []string{
	`grep -q '^COPY public\.' "$DUMP_FILE"`,
	`grep -q '^-- PostgreSQL database dump complete' "$DUMP_FILE"`,
	`mv "$ROLLBACK_FILE.tmp" "$ROLLBACK_FILE"`,
}

// runbookCommands is the Postgres procedure as the document spells it.
type runbookCommands struct {
	// backup is the whole first fenced block, run as one script.
	backup string
	// restore is the whole second fenced block. drop and replay are the two of
	// its blank-line-separated steps that rewrite the database, kept so the
	// counterfactual can be derived from them.
	restore string
	drop    string
	replay  string
	// generation is how the backup names a dump, its timestamp turned into a
	// pattern; chosen is the restore's placeholder for the dump to restore,
	// which has to match it. The restore runs with only that placeholder
	// pointed at the dump the backup actually wrote.
	generation *regexp.Regexp
	chosen     string
}

// documentedPostgresCommands reads the Postgres backup and restore commands out
// of the runbook. Every shape assertion here fails CLOSED: an extraction that
// found nothing, or found something it did not recognise, is this guard's own
// failure rather than a reason to test less.
func documentedPostgresCommands(t *testing.T) runbookCommands {
	t.Helper()

	section := runbookSectionText(t, postgresSection)
	blocks := bashBlock.FindAllStringSubmatch(section, -1)
	if len(blocks) != 2 {
		t.Fatalf("%s: expected exactly 2 shell blocks under %q (backup, then restore), found %d — the extraction no longer matches the document", runbookPath, postgresSection, len(blocks))
	}

	backup := strings.TrimSpace(blocks[0][1])
	restore := strings.TrimSpace(blocks[1][1])

	if !strings.Contains(backup, "pg_dump") {
		t.Fatalf("%s: the first shell block under %q does not run pg_dump:\n%s", runbookPath, postgresSection, backup)
	}

	// The restore's steps are blank-line separated. The schema drop is the one
	// step that names it, and the replay is the last, reading the chosen dump
	// on stdin; the counterfactual is derived from exactly these two.
	steps := splitBlankLineSeparated(restore)
	var drops []string
	for _, step := range steps {
		if strings.Contains(step, dropSchemaStatement) {
			drops = append(drops, step)
		}
	}
	if len(drops) != 1 {
		t.Fatalf("%s: expected exactly 1 restore step dropping the schema, found %d:\n%s", runbookPath, len(drops), restore)
	}
	drop, replay := drops[0], steps[len(steps)-1]
	if replay == drop || !strings.HasSuffix(replay, `< "$`+dumpVariable+`"`) {
		t.Fatalf("%s: the restore block no longer ends by replaying \"$%s\" on stdin:\n%s", runbookPath, dumpVariable, restore)
	}

	for _, required := range []struct {
		command string
		name    string
		substr  string
	}{
		{drop, "the schema-drop step", dropSchemaStatement},
		{drop, "the schema-drop step", createSchemaClause},
		{drop, "the schema-drop step", onErrorStopFlag},
		{replay, "the dump replay", onErrorStopFlag},
	} {
		if !strings.Contains(required.command, required.substr) {
			t.Fatalf("%s: %s no longer contains %q — the runbook calls it load-bearing, so this guard refuses to run a procedure without it:\n%s", runbookPath, required.name, required.substr, required.command)
		}
	}

	commands := runbookCommands{backup: backup, restore: restore, drop: drop, replay: replay}
	for _, command := range []string{commands.backup, commands.drop, commands.replay} {
		if !strings.Contains(command, composeExecPrefix) {
			t.Fatalf("%s: documented command does not reach the database through %q, so this guard cannot run it as written:\n%s", runbookPath, composeExecPrefix, command)
		}
	}

	if err := safeguardsPrecede(restore, dropSchemaStatement, postgresRestoreSafeguards...); err != nil {
		t.Fatalf("%s: the Postgres restore %v:\n%s", runbookPath, err, restore)
	}
	commands.generation, commands.chosen = agreedGeneration(t, backup, restore, dumpVariable)
	return commands
}

// written returns the dump the documented backup wrote in dir, as the runbook
// spells its path.
func (commands runbookCommands) written(t *testing.T, dir string) string {
	t.Helper()
	return writtenGeneration(t, dir, path.Dir(commands.chosen), commands.chosen, commands.generation)
}

// restoreOf returns block — the documented restore, or a counterfactual
// derived from it — with its placeholder pointed at file.
func (commands runbookCommands) restoreOf(t *testing.T, block string, file string) string {
	t.Helper()

	script, err := pointedAt(block, dumpVariable, file)
	if err != nil {
		t.Fatalf("%s: %v", runbookPath, err)
	}
	return script
}

// runbookSectionText returns the text of one section of the runbook, from its
// heading to the next one.
func runbookSectionText(t *testing.T, heading string) string {
	t.Helper()
	return documentSectionText(t, runbookPath, heading)
}

// documentSectionText returns the text of one section of the named document,
// from its heading to the next one. Reading a named section rather than the
// whole file keeps every extraction honest: a renamed or removed heading
// fails here instead of quietly matching some other passage further down the
// page.
func documentSectionText(t *testing.T, docPath, heading string) string {
	t.Helper()

	path := filepath.Join(repoRoot(t), filepath.FromSlash(docPath))
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}

	document := strings.ReplaceAll(string(content), "\r\n", "\n")
	start := strings.Index(document, "\n"+heading+"\n")
	if start < 0 {
		t.Fatalf("%s: section %q not found — a renamed heading leaves this guard reading nothing, so it fails here instead", docPath, heading)
	}
	rest := document[start+1:]
	end := strings.Index(rest[len(heading):], "\n## ")
	if end < 0 {
		return rest
	}
	return rest[:len(heading)+end]
}

// The runbook names every backup generation, and every rollback copy a restore
// takes, with a UTC timestamp, so a new file never replaces an older one; the
// restore names the generation to restore as a literal placeholder. A backup
// that writes one name and a restore that reads another documents a restore
// that cannot work, and no assertion about either block alone would see it —
// so the backup's name is turned into a pattern, timestamp included, and the
// placeholder has to match it.
var dateStamp = regexp.MustCompile(`\$\(date -u \+([^)\s]+)\)`)

// assignment matches the one line of a block that assigns variable, with an
// optional trailing comment.
func assignment(variable string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(variable) + `="([^"]*)"[ \t]*(?:#.*)?$`)
}

// assignedValue returns the value block assigns to variable, which it must
// assign exactly once.
func assignedValue(block, variable string) (string, error) {
	matches := assignment(variable).FindAllStringSubmatch(block, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("expected exactly 1 assignment of %s, found %d in:\n%s", variable, len(matches), block)
	}
	return matches[0][1], nil
}

// namingPattern turns a name carrying exactly one `$(date -u +FORMAT)` into a
// pattern every name it can expand to matches. Anything else that expands is
// refused: the pattern would not be the name the shell writes.
func namingPattern(value string) (*regexp.Regexp, error) {
	stamps := dateStamp.FindAllStringSubmatchIndex(value, -1)
	if len(stamps) != 1 {
		return nil, fmt.Errorf("%q carries %d `$(date -u +…)` timestamps, want exactly 1", value, len(stamps))
	}
	stamp := stamps[0]
	prefix, suffix := value[:stamp[0]], value[stamp[1]:]
	if strings.Contains(prefix+suffix, "$") {
		return nil, fmt.Errorf("%q expands something besides its timestamp", value)
	}

	var pattern strings.Builder
	format := value[stamp[2]:stamp[3]]
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			pattern.WriteString(regexp.QuoteMeta(format[i : i+1]))
			continue
		}
		i++
		if i == len(format) {
			return nil, fmt.Errorf("%q ends its date format with a bare %%", value)
		}
		switch format[i] {
		case 'Y':
			pattern.WriteString(`\d{4}`)
		case 'm', 'd', 'H', 'M', 'S':
			pattern.WriteString(`\d{2}`)
		default:
			return nil, fmt.Errorf("%q uses date conversion %%%c, which this guard does not know", value, format[i])
		}
	}
	return regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + pattern.String() + regexp.QuoteMeta(suffix) + `$`), nil
}

// generationAgreement returns how the backup names a generation and the
// restore's placeholder for the one to restore, failing unless the placeholder
// is a name the backup can write and one the restore's own rollback copy
// cannot take.
func generationAgreement(backup, restore, variable string) (*regexp.Regexp, string, error) {
	written, err := assignedValue(backup, variable)
	if err != nil {
		return nil, "", fmt.Errorf("the backup block: %w", err)
	}
	generation, err := namingPattern(written)
	if err != nil {
		return nil, "", fmt.Errorf("the backup block: %w", err)
	}
	chosen, err := assignedValue(restore, variable)
	if err != nil {
		return nil, "", fmt.Errorf("the restore block: %w", err)
	}
	if strings.Contains(chosen, "$") || !generation.MatchString(chosen) {
		return nil, "", fmt.Errorf("the backup writes %s=%q but the restore reads %q — following the runbook as written would restore the wrong file, or none", variable, written, chosen)
	}

	rollbackName, err := assignedValue(restore, rollbackVariable)
	if err != nil {
		return nil, "", fmt.Errorf("the restore block: %w", err)
	}
	rollback, err := namingPattern(rollbackName)
	if err != nil {
		return nil, "", fmt.Errorf("the restore block: %w", err)
	}
	if rollback.MatchString(chosen) {
		return nil, "", fmt.Errorf("the rollback copy the restore writes (%q) can take the name of the generation being restored (%q)", rollbackName, chosen)
	}
	return generation, chosen, nil
}

func agreedGeneration(t *testing.T, backup, restore, variable string) (*regexp.Regexp, string) {
	t.Helper()

	generation, chosen, err := generationAgreement(backup, restore, variable)
	if err != nil {
		t.Fatalf("%s: %v", runbookPath, err)
	}
	return generation, chosen
}

// pointedAt rewrites the one line of block that assigns variable so that it
// names file, and changes nothing else — the only rewrite this guard makes to
// a restore beyond the transport and the volume name.
func pointedAt(block, variable, file string) (string, error) {
	if _, err := assignedValue(block, variable); err != nil {
		return "", err
	}
	return assignment(variable).ReplaceAllLiteralString(block, variable+`="`+file+`"`), nil
}

// safeguardsPrecede fails unless each safeguard line appears in block before
// the first line containing destructive: a check or a rollback that runs only
// after the data is gone protects nothing.
func safeguardsPrecede(block, destructive string, safeguards ...string) error {
	lines := strings.Split(block, "\n")
	firstLine := func(substr string) int {
		for i, line := range lines {
			if strings.Contains(line, substr) {
				return i
			}
		}
		return -1
	}

	at := firstLine(destructive)
	if at < 0 {
		return fmt.Errorf("no longer contains %q", destructive)
	}
	for _, safeguard := range safeguards {
		switch found := firstLine(safeguard); {
		case found < 0:
			return fmt.Errorf("no longer contains %q", safeguard)
		case found > at:
			return fmt.Errorf("runs %q only after %q", safeguard, destructive)
		}
	}
	return nil
}

// writtenGeneration returns the one generation a documented backup left in
// hostDir under workdir, spelled the way placeholder spells it. One run of the
// backup per directory is what every caller does, so a second generation, or
// a `*.tmp` the backup should have renamed, is a failure rather than a choice.
func writtenGeneration(t *testing.T, workdir, hostDir, placeholder string, generation *regexp.Regexp) string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(workdir, filepath.FromSlash(hostDir)))
	if err != nil {
		t.Fatalf("list what the documented backup wrote to %s: %v", hostDir, err)
	}
	var found []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("the documented backup left %s behind in %s — it renames its file only after the content check, so a `.tmp` means a run that did not finish", entry.Name(), hostDir)
		}
		if spelled := path.Join(path.Dir(placeholder), entry.Name()); generation.MatchString(spelled) {
			found = append(found, spelled)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected the documented backup to leave exactly 1 file matching %s in %s, found %v", generation, hostDir, found)
	}
	return found[0]
}

// splitBlankLineSeparated splits a shell block into the commands an operator
// runs one at a time.
func splitBlankLineSeparated(block string) []string {
	var commands []string
	for _, chunk := range strings.Split(block, "\n\n") {
		if trimmed := strings.TrimSpace(chunk); trimmed != "" {
			commands = append(commands, trimmed)
		}
	}
	return commands
}

// TestDocumentedPostgresCommandsAreTheOnesThisGuardRuns pins the extraction
// itself, so a reader can see which strings the executable guard below actually
// takes out of the runbook — and so the fail-closed branches are exercised
// against fixtures rather than only in the day they fire for real.
func TestDocumentedPostgresCommandsAreTheOnesThisGuardRuns(t *testing.T) {
	commands := documentedPostgresCommands(t)

	if !strings.Contains(commands.backup, composeExecPrefix+" sh -lc 'pg_dump") {
		t.Errorf("backup command is not the documented pg_dump call: %q", commands.backup)
	}
	if !strings.HasPrefix(commands.drop, composeExecPrefix) {
		t.Errorf("schema-drop step does not start with the documented transport: %q", commands.drop)
	}
	if !strings.HasPrefix(commands.replay, composeExecPrefix) || !strings.HasSuffix(commands.replay, `< "$`+dumpVariable+`"`) {
		t.Errorf("dump replay does not feed the chosen dump to psql on stdin: %q", commands.replay)
	}
	if !commands.generation.MatchString(commands.chosen) {
		t.Errorf("the restore's placeholder %q is not a name the backup writes (%s)", commands.chosen, commands.generation)
	}
}

// TestGenerationAgreementHoldsTheRestoreToTheBackupsName pins the cross-check
// that replaced one literal file name shared by both blocks, against fixtures.
func TestGenerationAgreementHoldsTheRestoreToTheBackupsName(t *testing.T) {
	const backup = `DUMP_FILE="backups/db-$(date -u +%Y%m%dT%H%M%SZ).sql"`
	const rollback = `ROLLBACK_FILE="backups/db-rollback-$(date -u +%Y%m%dT%H%M%SZ).sql"`

	generation, chosen, err := generationAgreement(backup, `DUMP_FILE="backups/db-20260101T000000Z.sql"   # the generation to restore`+"\n"+rollback, "DUMP_FILE")
	if err != nil {
		t.Fatalf("a placeholder the backup can write was refused: %v", err)
	}
	if chosen != "backups/db-20260101T000000Z.sql" {
		t.Errorf("placeholder read as %q", chosen)
	}
	for _, name := range []string{"backups/db-rollback-20260101T000000Z.sql", "backups/db-2026.sql", "db-20260101T000000Z.sql"} {
		if generation.MatchString(name) {
			t.Errorf("%s matches %q, which the backup cannot write", generation, name)
		}
	}

	for _, refused := range []struct{ name, backup, restore string }{
		{"another name", backup, `DUMP_FILE="backups/other-20260101T000000Z.sql"` + "\n" + rollback},
		{"a computed placeholder", backup, `DUMP_FILE="backups/db-$(date -u +%Y%m%dT%H%M%SZ).sql"` + "\n" + rollback},
		{"no timestamp in the backup", `DUMP_FILE="backups/db.sql"`, `DUMP_FILE="backups/db.sql"` + "\n" + rollback},
		{"a backup name expanding more than its timestamp", `DUMP_FILE="$DIR/db-$(date -u +%Y%m%dT%H%M%SZ).sql"`, `DUMP_FILE="x/db-20260101T000000Z.sql"` + "\n" + rollback},
		{"a rollback that can take the restored name", backup, `DUMP_FILE="backups/db-20260101T000000Z.sql"` + "\n" + `ROLLBACK_FILE="backups/db-$(date -u +%Y%m%dT%H%M%SZ).sql"`},
		{"no rollback", backup, `DUMP_FILE="backups/db-20260101T000000Z.sql"`},
	} {
		if _, _, err := generationAgreement(refused.backup, refused.restore, "DUMP_FILE"); err == nil {
			t.Errorf("%s: accepted", refused.name)
		}
	}
}

// TestPointedAtRewritesOnlyThePlaceholder pins the one rewrite made to a
// restore block to run it: the placeholder line, nothing around it.
func TestPointedAtRewritesOnlyThePlaceholder(t *testing.T) {
	block := "set -euo pipefail\nDUMP_FILE=\"backups/db-20260101T000000Z.sql\"   # the generation to restore\n  -e DUMP_FILE=\"$DUMP_FILE\" \\\ncat \"$DUMP_FILE\""
	got, err := pointedAt(block, "DUMP_FILE", "backups/db-20261214T101010Z.sql")
	if err != nil {
		t.Fatal(err)
	}
	want := "set -euo pipefail\nDUMP_FILE=\"backups/db-20261214T101010Z.sql\"\n  -e DUMP_FILE=\"$DUMP_FILE\" \\\ncat \"$DUMP_FILE\""
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if _, err := pointedAt(block+"\nDUMP_FILE=\"again\"", "DUMP_FILE", "x"); err == nil {
		t.Error("a block assigning the placeholder twice was rewritten")
	}
}

// TestSafeguardsPrecedeRefusesACheckAfterTheDestruction pins the ordering
// assertion both restore extractions make.
func TestSafeguardsPrecedeRefusesACheckAfterTheDestruction(t *testing.T) {
	if err := safeguardsPrecede("check\nrollback\ndestroy", "destroy", "check", "rollback"); err != nil {
		t.Errorf("the documented order was refused: %v", err)
	}
	for _, refused := range []struct{ name, block string }{
		{"rollback after", "check\ndestroy\nrollback"},
		{"check missing", "rollback\ndestroy"},
		{"nothing destroyed", "check\nrollback"},
	} {
		if err := safeguardsPrecede(refused.block, "destroy", "check", "rollback"); err == nil {
			t.Errorf("%s: accepted", refused.name)
		}
	}
}

// TestChangeDetectionRunsTheGoLanesForARunbookOnlyDiff asserts that CI still
// detects a change to the document this package executes, and still lets that
// detection reach the lanes that run it.
//
// Both halves matter and neither implies the other. The Go lanes are skipped
// for a diff CI judges to be documentation only, and this runbook is
// documentation by every spelling the filter knows — the `docs/` prefix and
// the `.md` suffix both — so it is detected on its own and then FORCES
// `run_core`, the ground the Go lanes derive from. It deliberately does not
// force `run_e2e`: the guard rides the Go lanes alone, and a runbook typo
// must not buy a full browser battery that cannot look at it.
//
// Measured 2026-08-20: 10 of the 22 commits touching the file since June
// carried nothing else, so half of all runbook edits ride on this. Every
// piece of it is a rule keyed on a SPELLING — a rename here, or a tidy-up
// there, would silently restore the hole. This is the check that makes either
// fail instead.
func TestChangeDetectionRunsTheGoLanesForARunbookOnlyDiff(t *testing.T) {
	path := filepath.Join(repoRoot(t), ".github", "workflows", "ci.yml")
	workflow, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the CI workflow: %v", err)
	}

	for _, required := range []struct {
		fragment string
		why      string
	}{
		{
			fragment: "runbook_re='^" + strings.ReplaceAll(runbookPath, ".", `\.`) + "$'",
			why:      "the runbook is no longer named by its pattern, so a diff touching only it reads as documentation",
		},
		{
			fragment: `runbook_changes="$(printf '%s\n' "$files" | grep -E "$runbook_re" || true)"`,
			why:      "the runbook pattern is no longer applied to the changed files, so a diff touching only it reads as documentation",
		},
		{
			fragment: "if [ -n \"${runbook_changes:-}\" ]; then\n            run_core=true",
			why:      "the detection no longer forces the core suite, so the Go lanes skip the diff they exist to judge here",
		},
		{
			fragment: "[ -z \"$beyond_specs\" ] && [ -z \"${runbook_changes:-}\" ]",
			why:      "the browser-spec-only slice takes the forced core suite straight back, since it excuses every docs/ path",
		},
	} {
		if !strings.Contains(string(workflow), required.fragment) {
			t.Errorf(".github/workflows/ci.yml no longer carries %q: %s, and this guard would not run on a change to %s", required.fragment, required.why, runbookPath)
		}
	}
}

// TestPostRestoreVerificationPointsAtTheCalendarFeedNote holds the restore
// checklist to the one consequence of a restore that is invisible from inside
// it: the calendar-feed columns come back with everything else, so a
// subscription an owner revoked or rotated AFTER the backup was taken is armed
// again at its old subscribe URL. docs/gdpr.md records that consequence, and an
// operator who follows this runbook alone never opens that page, which is why
// the checklist has to carry the pointer itself.
//
// Both ends of the link are checked, because either one rotting leaves the same
// operator uninformed: the pointer has to be in the section being read, and the
// section it points at has to still exist under the anchor it resolves to.
func TestPostRestoreVerificationPointsAtTheCalendarFeedNote(t *testing.T) {
	anchor := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(calendarFeedNoteHeading, "## "), " ", "-"))
	link := strings.TrimPrefix(calendarFeedNoteDoc, "docs/") + "#" + anchor

	checklist := runbookSectionText(t, postRestoreSection)
	if !strings.Contains(checklist, link) {
		t.Errorf("%s: section %q does not link %q — an operator following only the runbook is never told that a revoked or rotated calendar feed comes back with the restored data", runbookPath, postRestoreSection, link)
	}

	content, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(calendarFeedNoteDoc)))
	if err != nil {
		t.Fatalf("read %s: %v", calendarFeedNoteDoc, err)
	}
	if !strings.Contains(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n"+calendarFeedNoteHeading+"\n") {
		t.Errorf("%s: heading %q is gone, so the runbook's cross-reference resolves to nothing", calendarFeedNoteDoc, calendarFeedNoteHeading)
	}
}

// TestPostRestoreVerificationPointsAtTheErasureNote holds the checklist's
// second cross-reference to the same standard as the calendar-feed one above:
// a restore also brings back rows a `clear-data` or account-deletion request
// removed after the backup was taken, and docs/gdpr.md is where an operator
// is told what that means and what to do about it. An operator who follows
// this runbook alone never opens that page, which is why the checklist has
// to carry the pointer — and, pinned here, the reasoning that makes following
// it necessary rather than optional busywork.
//
// Both ends of the link are checked, as with the calendar-feed note. On top
// of that, the specific claims each passage makes are pinned on both sides:
// that a restore silently resurrects the erasure (the risk), that neither
// `clear-data` nor account deletion leaves anything inside the database that
// would flag it (why the risk is invisible from inside a restore), and that
// the operator has to re-apply the request manually (the remedy). A passage
// that keeps its heading and its cross-reference link but drops one of these
// claims — hollowed out rather than deleted outright — still fails here.
func TestPostRestoreVerificationPointsAtTheErasureNote(t *testing.T) {
	anchor := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(erasureNoteHeading, "## "), " ", "-"))
	link := strings.TrimPrefix(erasureNoteDoc, "docs/") + "#" + anchor

	checklist := runbookSectionText(t, postRestoreSection)
	if !strings.Contains(checklist, link) {
		t.Errorf("%s: section %q does not link %q — an operator following only the runbook is never told that a restore also resurrects rows a clear-data or account-deletion request removed", runbookPath, postRestoreSection, link)
	}
	for _, required := range []struct{ substr, why string }{
		{runbookErasureConsequenceClaim, "no longer says a restore brings back rows an erasure request removed after the backup"},
		{runbookErasureNoTombstoneClaim, "no longer says clear-data and account deletion leave nothing that would flag the erasure to a restore"},
		{runbookErasureRemedyClaim, "no longer tells the operator to re-apply the erasure request manually"},
	} {
		if !strings.Contains(checklist, required.substr) {
			t.Errorf("%s: section %q %s — missing %q", runbookPath, postRestoreSection, required.why, required.substr)
		}
	}

	content, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(erasureNoteDoc)))
	if err != nil {
		t.Fatalf("read %s: %v", erasureNoteDoc, err)
	}
	if !strings.Contains(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n"+erasureNoteHeading+"\n") {
		t.Errorf("%s: heading %q is gone, so the runbook's cross-reference resolves to nothing", erasureNoteDoc, erasureNoteHeading)
	}

	section := documentSectionText(t, erasureNoteDoc, erasureNoteHeading)
	for _, required := range []struct{ substr, why string }{
		{gdprErasureConsequenceClaim, "no longer says a restore silently undoes an erasure request"},
		{gdprErasureNoTombstoneClaim, "no longer says a restore has no way to tell that an erasure ran"},
		{gdprErasureRemedyClaim, "no longer tells the operator to re-apply a request timestamped after the backup"},
	} {
		if !strings.Contains(section, required.substr) {
			t.Errorf("%s: section %q %s — missing %q", erasureNoteDoc, erasureNoteHeading, required.why, required.substr)
		}
	}
}

// TestSplitBlankLineSeparatedKeepsOperatorSteps proves the restore block is cut
// where an operator would cut it, using fixtures rather than the real document.
func TestSplitBlankLineSeparatedKeepsOperatorSteps(t *testing.T) {
	cases := []struct {
		name  string
		block string
		want  []string
	}{
		{"two steps", "first --flag\n\nsecond --flag\n", []string{"first --flag", "second --flag"}},
		{"one step", "only --flag\n", []string{"only --flag"}},
		{"trailing blank lines are not a step", "first\n\n\nsecond\n\n", []string{"first", "second"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := splitBlankLineSeparated(testCase.block)
			if len(got) != len(testCase.want) {
				t.Fatalf("got %d commands %q, want %d", len(got), got, len(testCase.want))
			}
			for i := range got {
				if got[i] != testCase.want[i] {
					t.Fatalf("command %d: got %q, want %q", i, got[i], testCase.want[i])
				}
			}
		})
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}
