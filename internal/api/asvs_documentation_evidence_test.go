package api

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/services"
)

// Evidence for the ASVS 5.0 requirements about the documentation itself. A run
// recorded once says nothing about a later edit, so each document is held here
// to what the requirement asks it to state, and to the values the code uses.

// readRepositoryDocument returns a document with its line ends normalised.
func readRepositoryDocument(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// requireStatements fails for every sentence the text no longer contains. Line
// breaks inside a paragraph do not count.
func requireStatements(t *testing.T, what, text string, statements ...string) {
	t.Helper()
	flat := strings.Join(strings.Fields(text), " ")
	for _, want := range statements {
		if !strings.Contains(flat, want) {
			t.Errorf("%s does not state %q", what, want)
		}
	}
}

// tableAfter returns the rows of the first table behind marker, by the text of
// the first cell. A row with an empty cell or another number of cells than the
// header fails: a table that leaves a question open does not answer it.
func tableAfter(t *testing.T, document, marker string) (header []string, rows map[string][]string) {
	t.Helper()
	_, rest, found := strings.Cut(document, marker)
	if !found {
		t.Fatalf("the document has no %q", marker)
	}
	rows = map[string][]string{}
	for line := range strings.Lines(rest) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			if header != nil {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for index := range cells {
			cells[index] = strings.TrimSpace(cells[index])
		}
		if header == nil {
			header = cells
			continue
		}
		if strings.HasPrefix(cells[0], "---") {
			continue
		}
		if len(cells) != len(header) {
			t.Fatalf("%q: row %q has %d cells, the header %d", marker, cells[0], len(cells), len(header))
		}
		for index, cell := range cells {
			if cell == "" {
				t.Errorf("%q: row %q leaves %q empty", marker, cells[0], header[index])
			}
		}
		rows[cells[0]] = cells[1:]
	}
	if len(rows) == 0 {
		t.Fatalf("no table behind %q", marker)
	}
	return header, rows
}

func requireRows(t *testing.T, what string, rows map[string][]string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, found := rows[name]; !found {
			t.Errorf("%s has no row %q", what, name)
		}
	}
}

// ASVS V5.1.1: permitted type, extension and size of the only upload, and how a
// file is kept harmless. TestASVS_V15_2_2_ValidationReferenceStatesTheServerLimits
// holds the size to the server's configuration.
func TestASVS_V5_1_1_TheUploadIsDocumented(t *testing.T) {
	document := readRepositoryDocument(t, "docs/security/validation-reference.md")
	requireStatements(t, "File Upload and Download", documentSection(t, document, "## File Upload and Download"),
		"Restoring an export is the only upload.",
		"does not end in `.json`",
		"accepts only a body declared as `application/json`",
		"The file is parsed in memory and never stored, executed or served back.",
		"There is no antivirus scan.",
		"not valid JSON, is too large, or would pass an account limit is refused whole.",
		"An unusable day record is skipped and counted.",
		"Exports are sent as attachments with `nosniff`",
		"could run as a formula gets a leading `'`.",
	)
	_, limits := tableAfter(t, document, "\n## Limits\n")
	if limits["Request"] == nil || !strings.Contains(document, "| Request | Body of a restore, compressed and decompressed |") {
		t.Error("the limits do not give the size of a restore packed and unpacked")
	}
}

// ASVS V7.1.1: both idle limits, both absolute lifetimes and the reasons for
// going past NIST SP 800-63B.
func TestASVS_V7_1_1_SessionLifetimesAndTheirDeviationAreDocumented(t *testing.T) {
	document := readRepositoryDocument(t, "docs/security/known-disclosures.md")
	section := documentSection(t, document, "### Auth sessions: idle limits and a long absolute lifetime (accepted design decision)")
	days := func(d time.Duration) int { return int(d.Hours() / 24) }
	requireStatements(t, "Auth sessions", section,
		fmt.Sprintf("%.0f minutes for an ordinary sign-in, %d days for one made with *Remember me*",
			services.DefaultSessionIdleTimeout.Minutes(), days(services.DefaultRememberedSessionIdleTimeout)),
		fmt.Sprintf("absolute TTL, however much it is used: %d days, or %d days with *Remember me* (`REMEMBER_ME_TTL_DAYS`, %d to %d;",
			days(defaultAuthTokenTTL), RememberMeTTLDaysDefault, RememberMeTTLDaysMin, RememberMeTTLDaysMax),
		"NIST SP 800-63B (revision 3) asks at its AAL2 level for a new sign-in after 30 minutes without use and after 12 hours in any case.",
		"Two things deviate from it on purpose, because",
		"What bounds a session in place of the 12 hours is that",
	)
}

// ASVS V7.1.2: the number of parallel sessions, and what stands in for a limit.
func TestASVS_V7_1_2_ParallelSessionsAreDocumented(t *testing.T) {
	requireStatements(t, "Authentication and sessions",
		documentSection(t, readRepositoryDocument(t, "docs/SECURITY_INVARIANTS.md"), "## Authentication and sessions"),
		"The number of concurrent sessions per account is unlimited by design: each is listed and individually revocable.",
		"The owner ends one device, or every other device,",
	)
}

// ASVS V7.1.3: the provider's session next to Ovumcy's, how each ends, and what
// asks for a new sign-in.
func TestASVS_V7_1_3_TheTwoSessionsOfAFederatedSignInAreDocumented(t *testing.T) {
	document := readRepositoryDocument(t, "docs/oidc.md")
	section := documentSection(t, document, "## Two Separate Sessions")
	_, rows := tableAfter(t, document, "\n## Two Separate Sessions\n")
	requireRows(t, "Two Separate Sessions", rows,
		"Who creates and ends it", "How long it lasts", "What signing out of it does", "What disabling the person there does")
	if stepupReauthMaxAge != 5*time.Minute {
		t.Errorf("a step-up accepts a sign-in up to %s old, the document says five minutes", stepupReauthMaxAge)
	}
	requireStatements(t, "Two Separate Sessions", section,
		fmt.Sprintf("%.0f minutes without use, %.0f days in any case",
			services.DefaultSessionIdleTimeout.Minutes(), defaultAuthTokenTTL.Hours()/24),
		"Ovumcy does not support OpenID Connect back-channel or front-channel logout",
		"To shut a person out at once, disable them at the provider **and** end the access in Ovumcy",
		"accepts only an `auth_time` from the last five minutes",
	)
}

// ASVS V11.1.1: every stage of the key life cycle has a rule.
func TestASVS_V11_1_1_TheKeyLifeCycleIsDocumented(t *testing.T) {
	document := readRepositoryDocument(t, "docs/security/cryptography.md")
	_, stages := tableAfter(t, document, "\n## Key Management\n")
	requireRows(t, "Key Management", stages,
		"Generation", "Distribution", "Storage", "Access", "Use", "Backup", "Rotation", "Retirement", "Loss")
	requireStatements(t, "Key Management", documentSection(t, document, "## Key Management"),
		"This policy follows the key life cycle of NIST SP 800-57 Part 1.",
		"One instance, one key.",
		"The server process and the operator.",
		"There is no fixed interval.",
	)
}

// documentedPrimitives names, for every cryptographic package the application
// imports, what the algorithm inventory must say about it. An import that is
// not here has no documented use.
var documentedPrimitives = map[string]string{
	"crypto/aes":                   "AES-256-GCM",
	"crypto/cipher":                "AES-256-GCM",
	"crypto/hmac":                  "HMAC-SHA256",
	"crypto/rand":                  "`crypto/rand` for every token, nonce, state, code and key",
	"crypto/sha256":                "SHA-256",
	"golang.org/x/crypto/bcrypt":   "bcrypt, cost 12",
	"golang.org/x/crypto/hkdf":     "HKDF-SHA256",
	"github.com/golang-jwt/jwt/v5": "JWT HS256",
	"github.com/pquerna/otp":       "RFC 6238, HMAC-SHA1",
	"github.com/pquerna/otp/totp":  "RFC 6238, HMAC-SHA1",
	"github.com/coreos/go-oidc/v3/oidc": "ID tokens verified against the provider's JWKS with asymmetric " +
		"algorithms only",
	// Certificates and the comparison itself, not algorithms Ovumcy chooses.
	"crypto/subtle": "",
	"crypto/tls":    "",
	"crypto/x509":   "",
}

var (
	keyLabel         = regexp.MustCompile(`^ovumcy\.[a-z0-9.-]+\.v[0-9]+$`)
	cryptographyPath = regexp.MustCompile(`^(crypto/|golang\.org/x/crypto/|github\.com/(golang-jwt|pquerna|coreos/go-oidc|go-jose)/)`)
)

// ASVS V11.1.2: the inventory names every primitive the application imports and
// every key label it derives with, and says what each key may protect.
func TestASVS_V11_1_2_TheCryptographicInventoryCoversTheCode(t *testing.T) {
	document := readRepositoryDocument(t, "docs/security/cryptography.md")
	_, algorithms := tableAfter(t, document, "\n## Algorithm Inventory\n")
	requireRows(t, "Algorithm Inventory", algorithms,
		"Password hashes", "Recovery code", "TOTP", "Field encryption, sealed cookies", "Session and reset tokens",
		"Calendar-feed token", "Keyed identifiers", "OIDC", "Unkeyed digests", "Random values")
	inventory := documentSection(t, document, "## Algorithm Inventory")

	imports, labels := map[string]string{}, map[string]string{}
	for _, tree := range []string{"cmd", "internal"} {
		root := filepath.Join("..", "..", tree)
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
				strings.Contains(filepath.ToSlash(path), "/internal/test") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				if name, err := strconv.Unquote(spec.Path.Value); err == nil && cryptographyPath.MatchString(name) {
					imports[name] = path
				}
			}
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				if value, err := strconv.Unquote(literal.Value); err == nil && keyLabel.MatchString(strings.TrimSuffix(value, ":")) {
					labels[value] = path
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("read the sources under %s: %v", tree, err)
		}
	}
	if imports["crypto/aes"] == "" || imports["golang.org/x/crypto/bcrypt"] == "" || labels["ovumcy.secure-cookie.key.v2"] == "" {
		t.Fatalf("the sweep misses the cookie cipher or the password hash: imports %v, labels %v", imports, labels)
	}
	for name, path := range imports {
		statement, known := documentedPrimitives[name]
		if !known {
			t.Errorf("%s imports %s, which the algorithm inventory does not cover", path, name)
		} else if !strings.Contains(inventory, statement) {
			t.Errorf("the algorithm inventory does not state %q for %s", statement, name)
		}
	}
	for label, path := range labels {
		if !strings.Contains(document, label) {
			t.Errorf("%s uses the label %s, which cryptography.md does not name", path, label)
		}
	}

	purposes, protects := tableAfter(t, document, "\nWhat the keys may protect:\n")
	if len(purposes) != 3 || purposes[1] != "Protects" || purposes[2] != "Must not protect" {
		t.Errorf("the key purposes have the columns %v", purposes)
	}
	requireRows(t, "What the keys may protect", protects, "Field encryption", "Sealed cookies", "Token signing", "Keyed identifiers")
	_, foreign := tableAfter(t, document, "\nKeys and secrets that Ovumcy uses but does not generate:\n")
	requireRows(t, "Keys and secrets that Ovumcy does not generate", foreign,
		"OIDC client secret", "OIDC signing keys (public)", "Database password", "CA certificates", "TLS certificate and private key")
}

// ASVS V13.1.1: the connections of the application, and the one an owner may
// point somewhere. TestOutboundNetworkClientsAreAClosedSet in internal/services
// holds the outbound clients of the code to a closed list.
func TestASVS_V13_1_1_EveryConnectionIsDocumented(t *testing.T) {
	document := readRepositoryDocument(t, "docs/self-hosted.md")
	header, rows := tableAfter(t, document, "\n**V13.1.1 — inventory of what the app talks to**\n")
	if strings.Join(header, "|") != "Connection|When|Where to|Protocol" {
		t.Errorf("the connection inventory has the columns %v", header)
	}
	requireRows(t, "the connection inventory", rows, "Reverse proxy to app",
		"In-container health probe (`ovumcy healthcheck`, `readycheck`)", "Postgres", "OIDC provider", "Reminder webhook")
	if len(rows) != 5 {
		t.Errorf("the connection inventory has %d rows; review this test with it", len(rows))
	}
	requireStatements(t, "the connection inventory", document,
		"the default install (SQLite, no OIDC, no webhook) opens no outbound connection. The only place a user chooses an external location is the reminder webhook.")
}

var inventoryTable = regexp.MustCompile("(?m)^\\*\\*`([a-z_]+)`\\*\\*")

// ASVS V14.1.1: the data is sorted into protection levels, encoded data by what
// it contains, and the inventory names every table the database has.
func TestASVS_V14_1_1_EveryStoredTableIsInTheClassifiedInventory(t *testing.T) {
	document := readRepositoryDocument(t, "docs/security/data-handling.md")
	levels := documentSection(t, document, "## Protection Levels")
	_, rows := tableAfter(t, document, "\n## Protection Levels\n")
	requireRows(t, "Protection Levels", rows,
		"**1. Secrets**", "**2. Health data**", "**3. Personal data**", "**4. Operational data**")
	requireStatements(t, "Protection Levels", levels,
		"Every stored value belongs to one of four levels.",
		"Encoding does not lower a level: a token in Base64 or a JWT payload has the level of what it contains.",
		"Level 2 is special-category data under GDPR Art. 9. Level 3 is personal data under GDPR.",
	)

	documented := map[string]bool{}
	for _, match := range inventoryTable.FindAllStringSubmatch(documentSection(t, document, "## Data Inventory"), -1) {
		documented[match[1]] = true
	}
	tables, err := newInputEvidenceOwner(t, "asvs-1411@example.com", true).database.Migrator().GetTables()
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	for _, table := range tables {
		if !documented[table] && !strings.HasPrefix(table, "sqlite_") && table != "schema_migrations" {
			t.Errorf("the table %s is not in the data inventory", table)
		}
		delete(documented, table)
	}
	for table := range documented {
		t.Errorf("the data inventory names the table %s, which does not exist", table)
	}
}

// ASVS V14.1.2: every level has a rule for each kind of protection.
func TestASVS_V14_1_2_EveryProtectionLevelHasItsRequirements(t *testing.T) {
	header, rows := tableAfter(t, readRepositoryDocument(t, "docs/security/data-handling.md"),
		"\nLevel 2 is special-category data under GDPR Art. 9.")
	if strings.Join(header, "|") != "Requirement|1. Secrets|2. Health data|3. Personal data|4. Operational data" {
		t.Errorf("the protection requirements have the columns %v", header)
	}
	requireRows(t, "the protection requirements", rows, "Encryption in the database", "Encryption in transit", "Integrity",
		"Access", "Logs", "Privacy measures", "Retention", "Erasure", "Backups")
}

// ASVS V15.1.1: the time frames for a component with a known vulnerability, and
// for updates in general.
func TestASVS_V15_1_1_RemediationTimeFramesAreDocumented(t *testing.T) {
	document := readRepositoryDocument(t, "SECURITY.md")
	_, rows := tableAfter(t, document, "\n## Dependency Updates\n")
	for severity, want := range map[string]string{
		"Known to be exploited, or critical": "7 days",
		"High":                               "30 days",
		"Medium or low":                      "90 days",
		"No known vulnerability":             "90 days after the new version is published; direct dependencies and the base image only",
	} {
		if got := rows[severity]; len(got) != 1 || got[0] != want {
			t.Errorf("%s: the target is %v, want %s", severity, got, want)
		}
	}
	requireStatements(t, "Dependency Updates", documentSection(t, document, "## Dependency Updates"),
		"The clock starts when a fixed version is available",
		"It stops when a release containing the fix is published.",
	)
}

// ASVS V16.1.1: what each layer logs, where to, who reads it and for how long.
func TestASVS_V16_1_1_TheLogInventoryCoversEveryLayer(t *testing.T) {
	document := readRepositoryDocument(t, "docs/self-hosted.md")
	header, rows := tableAfter(t, document, "\n**V16.1.1, V16.2.3 — what is logged, where it goes, how long it stays**\n")
	if strings.Join(header, "|") != "Layer|What it writes|Where|Retention and access" {
		t.Errorf("the log inventory has the columns %v", header)
	}
	requireRows(t, "the log inventory", rows, "Ovumcy", "Reverse proxy", "Database")
	if ovumcy := strings.Join(rows["Ovumcy"], " "); !strings.Contains(ovumcy, "(security/logging.md)") {
		t.Error("the log inventory does not point at the format of the application's own lines")
	}
	logging := readRepositoryDocument(t, "docs/security/logging.md")
	requireStatements(t, "logging.md", logging, "## Format",
		"`LOG_FORMAT` chooses how every line above and below is written.",
		"`json` (any case) writes one JSON object per line",
		"security event:")
}
