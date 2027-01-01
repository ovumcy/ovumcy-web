package api

import (
	"fmt"
	"go/ast"
	"go/types"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"text/template/parse"

	"golang.org/x/tools/go/packages"

	"github.com/ovumcy/ovumcy-web/internal/templates"
	"github.com/ovumcy/ovumcy-web/internal/testpackages"
)

// Source-derived evidence for the ASVS 5.0 input requirements. Each test walks
// the type-checked tree of the application (loadTreeEvidence), so a site added
// later is judged by the same rule.

// applicationSite is one call in shipped application code.
type applicationSite struct {
	pkg      *packages.Package
	function string // "internal/api/flash.go popFlashCookieBySpec"
	call     *ast.CallExpr
	callee   *types.Func
	at       string
	body     ast.Node
}

// applicationCalls lists every statically resolved call under internal/ and
// cmd/, test support packages excluded.
func applicationCalls(t *testing.T, evidence *treeEvidence) []applicationSite {
	t.Helper()
	root, err := moduleRootForBarrier()
	if err != nil {
		t.Fatal(err)
	}
	var sites []applicationSite
	for _, pkg := range evidence.packages {
		path := strings.TrimPrefix(pkg.PkgPath, modulePath+"/")
		if !strings.HasPrefix(path, "internal/") && !strings.HasPrefix(path, "cmd/") || strings.HasPrefix(path, "internal/test") {
			continue
		}
		for _, file := range pkg.Syntax {
			relative, err := filepath.Rel(root, pkg.Fset.Position(file.Package).Filename)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range file.Decls {
				name := "package scope"
				if fn, ok := decl.(*ast.FuncDecl); ok {
					name = fn.Name.Name
				}
				ast.Inspect(decl, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					if callee := calledFunction(pkg.TypesInfo, call); callee != nil {
						sites = append(sites, applicationSite{
							pkg:      pkg,
							function: filepath.ToSlash(relative) + " " + name,
							call:     call,
							callee:   callee,
							at:       relativePosition(t, pkg.Fset.Position(call.Pos())),
							body:     decl,
						})
					}
					return true
				})
			}
		}
	}
	if len(sites) < 5000 {
		t.Fatalf("resolved only %d calls; the application makes far more, so this sweep measured the wrong tree", len(sites))
	}
	return sites
}

func calledFunction(info *types.Info, call *ast.CallExpr) *types.Func {
	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		callee, _ := info.Uses[fun].(*types.Func)
		return callee
	case *ast.SelectorExpr:
		callee, _ := info.Uses[fun.Sel].(*types.Func)
		return callee
	}
	return nil
}

// compareSites fails for every site missing from want and every entry of want
// that no longer names a site.
func compareSites(t *testing.T, what string, got map[string]int, want map[string]int) {
	t.Helper()
	for _, key := range sortedSiteKeys(got) {
		if got[key] != want[key] {
			t.Errorf("%s: %q occurs %d time(s), the reviewed list says %d", what, key, got[key], want[key])
		}
	}
	for _, key := range sortedSiteKeys(want) {
		if got[key] == 0 {
			t.Errorf("%s: the reviewed list names %q, which no longer exists: remove it", what, key)
		}
	}
}

func sortedSiteKeys(sites map[string]int) []string {
	keys := make([]string, 0, len(sites))
	for key := range sites {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// percentDecoders undo an encoding a second time when they meet a value the
// framework has already decoded: the request's query, form and path are decoded
// once before a handler sees them.
var percentDecoders = map[string]bool{
	"net/url.PathUnescape":             true,
	"net/url.QueryUnescape":            true,
	"net/url.ParseQuery":               true,
	"(*net/url.URL).Query":             true,
	"html.UnescapeString":              true,
	"strconv.Unquote":                  true,
	"mime.WordDecoder.Decode":          true,
	"(*mime.WordDecoder).Decode":       true,
	"(*mime.WordDecoder).DecodeHeader": true,
}

// ASVS V1.1.1: every place that undoes a textual encoding is reviewed, and none
// of them runs on a value that was validated before it.
func TestASVS_V1_1_1_EveryTextDecoderIsReviewed(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	got := map[string]int{}
	for _, site := range applicationCalls(t, loadTreeEvidence(t)) {
		if name := site.callee.FullName(); percentDecoders[name] {
			got[site.function+" "+name]++
		}
	}
	compareSites(t, "text decoder", got, map[string]int{
		// The cookie value a browser script wrote with encodeURIComponent; the
		// identifier check runs on the result.
		"internal/api/request_timezone_policy.go parseRequestTimezone net/url.PathUnescape": 1,
		// A question this server rendered from catalogue text alone, sent as plain
		// text: the script that reads the header sets it as an attribute's value.
		"internal/api/period_off_confirm_header.go headerQuestion html.UnescapeString": 1,
		// The raw urlencoded body, read when the framework parsed no form.
		"internal/api/handlers_onboarding_input_helpers.go onboardingFormTimezoneValue net/url.ParseQuery": 1,
		// The provider's own end-session address, taken apart to add two
		// parameters and encoded again.
		"internal/api/oidc_logout_cookie.go providerLogoutRedirectURLFromState (*net/url.URL).Query": 1,
		// The query of a path, one level per nested `back`; each parameter is
		// judged after it, and the result is encoded again.
		"internal/services/redirect_policy.go sanitizeCurrentPathQuery net/url.ParseQuery": 1,
		// Shape check of a stored address for display; the decoded text is
		// dropped and only the encoded one is shown.
		"internal/services/webhook_destination_display.go isCredentialShapedSegment net/url.PathUnescape": 1,
		// One flag of the owner's stored address.
		"internal/services/webhook_delivery.go Deliver (*net/url.URL).Query": 1,
		// The process's own security-event line, whose values it quoted itself;
		// the result is only encoded again as a JSON log field.
		"internal/logstamp/json.go parsePairs strconv.Unquote": 1,
	})
}

// ASVS V1.3.10: a format string is a constant of the program or a sentence of
// the embedded translation catalogue, never a value a request or a stored
// record supplied. The reviewed sites take a catalogue sentence; the verbs of
// those are held to their arguments by
// TestEveryLocalizedFormatPatternAgreesWithItsArgumentList.
func TestASVS_V1_3_10_EveryFormatStringIsAConstantOrACatalogueSentence(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	got := map[string]int{}
	constant := 0
	for _, site := range applicationCalls(t, loadTreeEvidence(t)) {
		index := formatParameter(site.callee)
		if index < 0 || index >= len(site.call.Args) {
			continue
		}
		if site.pkg.TypesInfo.Types[site.call.Args[index]].Value != nil {
			constant++
			continue
		}
		got[site.function]++
	}
	if constant < 100 {
		t.Fatalf("found only %d constant format strings: the sweep does not see the format calls", constant)
	}
	compareSites(t, "computed format string", got, map[string]int{
		"internal/api/handlers_days_status_helpers.go sendDaySaveStatus":     1,
		"internal/api/i18n_helpers.go lookupObservationBoundMessage":         1,
		"internal/api/page_view_data_helpers.go formatBBTLocalizedMessage":   1,
		"internal/api/stats_page_helpers.go buildStatsBBTChartSummary":       4,
		"internal/api/stats_page_helpers.go buildStatsBBTExcludedNote":       1,
		"internal/api/stats_page_helpers.go buildStatsCycleChartSummary":     5,
		"internal/services/stats_view_policy.go BuildCycleTrendLabels":       1,
		"internal/services/webhook_notify_cycle_day.go cycleDayLabelMessage": 1,
		"internal/services/webhook_notify_cycle_day.go cycleDayMessage":      1,
		"internal/services/webhook_notify_service.go reminderCopy":           1,
		"internal/services/webhook_notify_service.go reminderRangeCopy":      1,
		// The database logger's own writer: it hands on the library's format.
		"internal/db/gorm_config.go Printf": 1,
	})
}

// formatParameter returns the index of a printf-style callee's format
// parameter, or -1.
func formatParameter(callee *types.Func) int {
	signature := callee.Signature()
	if !signature.Variadic() {
		return -1
	}
	for index := range signature.Params().Len() {
		parameter := signature.Params().At(index)
		if parameter.Name() == "format" && types.Identical(parameter.Type(), types.Typ[types.String]) {
			return index
		}
	}
	return -1
}

// ASVS V1.3.10: the same rule for the templates, where printf is a function.
func TestASVS_V1_3_10_EveryTemplateFormatStringIsALiteralOrACatalogueSentence(t *testing.T) {
	seen := 0
	err := fs.WalkDir(templates.Files, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(path, ".html") {
			return walkErr
		}
		source, err := fs.ReadFile(templates.Files, path)
		if err != nil {
			return err
		}
		found, unsafe, err := templateFormatStrings(path, string(source))
		if err != nil {
			return err
		}
		seen += found
		for _, use := range unsafe {
			t.Errorf("%s: %s takes its format from page data", path, use)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 20 {
		t.Fatalf("found only %d printf calls in the templates: the sweep does not see them", seen)
	}

	for source, want := range map[string]int{
		`{{printf "%d" .ID}}`:                           0,
		`{{printf (t .Messages "key") .Host}}`:          0,
		`{{template "x" (dict "A" (printf .Notes 1))}}`: 1,
		`{{if .A}}{{printf $.Name}}{{end}}`:             1,
		`{{.Notes | printf}}`:                           1,
		`{{printf (index .Messages .Notes) 1}}`:         1,
	} {
		if _, unsafe, err := templateFormatStrings("fixture", source); err != nil || len(unsafe) != want {
			t.Errorf("%s: reported %v (error %v), want %d", source, unsafe, err, want)
		}
	}
}

// templateFormatStrings counts the printf calls of one template source and
// lists those whose format is neither a literal nor a t/tn lookup.
func templateFormatStrings(path string, source string) (found int, unsafe []string, err error) {
	trees := map[string]*parse.Tree{}
	tree := parse.New(path)
	tree.Mode = parse.SkipFuncCheck
	if _, err := tree.Parse(source, "", "", trees); err != nil {
		return 0, nil, err
	}
	trees[path] = tree

	var walk func(node parse.Node)
	walkBranch := func(branch *parse.BranchNode) {
		walk(branch.Pipe)
		walk(branch.List)
		if branch.ElseList != nil {
			walk(branch.ElseList)
		}
	}
	visited := map[parse.Node]bool{}
	walk = func(node parse.Node) {
		switch typed := node.(type) {
		case *parse.ListNode:
			if typed == nil || visited[typed] {
				return
			}
			visited[typed] = true
			for _, child := range typed.Nodes {
				walk(child)
			}
		case *parse.ActionNode:
			walk(typed.Pipe)
		case *parse.TemplateNode:
			if typed.Pipe != nil {
				walk(typed.Pipe)
			}
		case *parse.IfNode:
			walkBranch(&typed.BranchNode)
		case *parse.WithNode:
			walkBranch(&typed.BranchNode)
		case *parse.RangeNode:
			walkBranch(&typed.BranchNode)
		case *parse.PipeNode:
			for _, command := range typed.Cmds {
				walk(command)
			}
		case *parse.ChainNode:
			walk(typed.Node)
		case *parse.CommandNode:
			if name, ok := typed.Args[0].(*parse.IdentifierNode); ok && name.Ident == "printf" {
				found++
				if len(typed.Args) < 2 || !safeTemplateFormat(typed.Args[1]) {
					unsafe = append(unsafe, typed.String())
				}
			}
			for _, argument := range typed.Args {
				walk(argument)
			}
		}
	}
	for _, associated := range trees {
		if associated.Root != nil {
			walk(associated.Root)
		}
	}
	return found, unsafe, nil
}

func safeTemplateFormat(format parse.Node) bool {
	switch typed := format.(type) {
	case *parse.StringNode:
		return true
	case *parse.PipeNode:
		if len(typed.Cmds) != 1 {
			return false
		}
		name, ok := typed.Cmds[0].Args[0].(*parse.IdentifierNode)
		return ok && (name.Ident == "t" || name.Ident == "tn")
	}
	return false
}

// ASVS V15.3.1: no JSON answer is built from a stored record. Every value
// handed to the response encoder is a response type or a map of named members,
// so a column added to a table reaches a client only when a response names it.
// The members themselves are held to docs/openapi.yaml by
// TestOpenAPIJSONSuccessBodiesMatchTheirDeclaredSchemas.
func TestASVS_V15_3_1_NoJSONAnswerCarriesAStoredRecord(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	evidence := loadTreeEvidence(t)
	answers := 0
	for _, site := range applicationCalls(t, evidence) {
		if site.callee.Name() != "JSON" || site.callee.Pkg() == nil || site.callee.Pkg().Path() != fiberPackagePath {
			continue
		}
		answers++
		for _, value := range answerValues(site.pkg.TypesInfo, site.body, site.call.Args[0]) {
			if record := storedRecordIn(site.pkg.TypesInfo.TypeOf(value), map[types.Type]bool{}); record != "" {
				t.Errorf("%s answers with %s, which holds the stored record %s", site.at, types.ExprString(value), record)
			}
		}
	}
	if answers < 40 {
		t.Fatalf("found only %d JSON answers: the sweep does not see them", answers)
	}

	models := evidence.packageByPath(modulePath + "/internal/models")
	if models == nil {
		t.Fatal("the sweep did not load internal/models")
	}
	user := models.Types.Scope().Lookup("User").Type()
	for _, holder := range []types.Type{
		user,
		types.NewPointer(user),
		types.NewSlice(user),
		types.NewMap(types.Typ[types.String], user),
		types.NewStruct([]*types.Var{types.NewField(0, nil, "Owner", user, false)}, nil),
	} {
		if storedRecordIn(holder, map[types.Type]bool{}) == "" {
			t.Errorf("a stored record inside %s goes unseen", holder)
		}
	}
	if record := storedRecordIn(types.NewSlice(types.Typ[types.Uint]), map[types.Type]bool{}); record != "" {
		t.Errorf("a list of numbers was read as the record %s", record)
	}
}

// answerValues returns the expressions whose types decide what an answer
// carries: the members of a map literal, including those assigned to a local
// map before it is sent, or the expression itself.
func answerValues(info *types.Info, body ast.Node, argument ast.Expr) []ast.Expr {
	switch typed := ast.Unparen(argument).(type) {
	case *ast.CompositeLit:
		if _, isMap := info.TypeOf(typed).Underlying().(*types.Map); !isMap {
			return []ast.Expr{typed}
		}
		var values []ast.Expr
		for _, element := range typed.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				values = append(values, answerValues(info, body, pair.Value)...)
			}
		}
		return values
	case *ast.Ident:
		object := info.Uses[typed]
		if _, isMap := info.TypeOf(typed).Underlying().(*types.Map); !isMap || object == nil {
			return []ast.Expr{typed}
		}
		values := []ast.Expr{typed}
		ast.Inspect(body, func(node ast.Node) bool {
			assign, ok := node.(*ast.AssignStmt)
			if !ok || len(assign.Lhs) != len(assign.Rhs) {
				return true
			}
			for index, target := range assign.Lhs {
				if indexed, ok := target.(*ast.IndexExpr); ok {
					target = indexed.X
				}
				name, ok := target.(*ast.Ident)
				if !ok || info.Uses[name] != object && info.Defs[name] != object {
					continue
				}
				if _, sameName := assign.Rhs[index].(*ast.Ident); sameName {
					values = append(values, assign.Rhs[index])
					continue
				}
				values = append(values, answerValues(info, body, assign.Rhs[index])...)
			}
			return true
		})
		return values
	}
	return []ast.Expr{argument}
}

// storedRecordIn names the first internal/models struct reachable from typ, or
// returns "".
func storedRecordIn(typ types.Type, seen map[types.Type]bool) string {
	if typ == nil || seen[typ] {
		return ""
	}
	seen[typ] = true
	if named, ok := types.Unalias(typ).(*types.Named); ok {
		object := named.Obj()
		if _, isStruct := named.Underlying().(*types.Struct); isStruct && object.Pkg() != nil {
			if object.Pkg().Path() == modulePath+"/internal/models" {
				return object.Name()
			}
			if !strings.HasPrefix(object.Pkg().Path(), modulePath) {
				return ""
			}
		}
	}
	switch under := typ.Underlying().(type) {
	case *types.Pointer:
		return storedRecordIn(under.Elem(), seen)
	case *types.Slice:
		return storedRecordIn(under.Elem(), seen)
	case *types.Array:
		return storedRecordIn(under.Elem(), seen)
	case *types.Map:
		return storedRecordIn(under.Elem(), seen)
	case *types.Struct:
		for field := range under.Fields() {
			if record := storedRecordIn(field.Type(), seen); record != "" {
				return record
			}
		}
	}
	return ""
}

// queryParameters is every parameter the application reads from a URL. All of
// them address a page or a date range; none is a value a write stores.
var queryParameters = map[string]bool{
	"from": true, "to": true, "cycles": true, // exports and the day range
	"month": true, "day": true, "selected": true, "edit": true, "mode": true, // calendar
	"step": true, onboardingSkipFieldName: true, // onboarding page
	"back":   true, // privacy page
	"source": true, // which page a write answers to
	"v":      true, // cache marker of a static file
}

// ASVS V15.3.7: a handler names the source of every parameter it reads. The
// lookups that search the URL and the body together are used nowhere, and a
// parameter is read from the URL only when queryParameters declares it.
func TestASVS_V15_3_7_EveryParameterIsReadFromOneNamedSource(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	// The one look at the raw query arguments only asks whether a removed field is
	// named there, to refuse the request; it reads no value.
	const presenceCheck = "internal/api/handlers_onboarding_input_helpers.go onboardingStep2CarriesRemovedAgeGroup"
	queryReads, presenceChecks := 0, 0
	for _, site := range applicationCalls(t, loadTreeEvidence(t)) {
		if site.callee.Pkg() == nil {
			continue
		}
		origin := site.callee.Pkg().Path()
		if origin != fiberPackagePath && origin != "github.com/valyala/fasthttp" {
			continue
		}
		switch name := site.callee.Name(); name {
		case "FormValue", "Queries", "QueryString", "All", "URI":
			if name == "All" && !strings.Contains(site.callee.FullName(), "Bind)") {
				continue
			}
			if name == "URI" && origin != fiberPackagePath {
				continue
			}
			t.Errorf("%s calls %s, which does not say whether the URL or the body supplied the value", site.at, site.callee.FullName())
		case "QueryArgs":
			asked := queryArgsMember(site)
			if site.function != presenceCheck || asked != `Has("age_group")` {
				t.Errorf("%s reads the raw query arguments (%s); read one declared parameter with Query", site.at, asked)
				continue
			}
			presenceChecks++
		case "Query":
			if origin != fiberPackagePath || len(site.call.Args) == 0 {
				continue
			}
			key, constant := memberKey(site.pkg.TypesInfo, site.call, 0)
			switch {
			case constant && queryParameters[key]:
				queryReads++
			case !constant && strings.HasSuffix(site.function, "oidc_helpers.go oidcCallbackValue"):
				// The provider's callback parameters; see unresolvedKeyExemptions.
			default:
				t.Errorf("%s reads %s from the URL, which queryParameters does not declare", site.at, fmt.Sprintf("%q", key))
			}
		}
	}
	if queryReads < 8 {
		t.Fatalf("found only %d query reads: the sweep does not see them", queryReads)
	}
	if presenceChecks != 1 {
		t.Fatalf("found %d looks at the raw query arguments, want the one in %s", presenceChecks, presenceCheck)
	}
}

// ASVS V6.5.3, V7.2.3, V11.3.1, V11.3.2: random values come from crypto/rand
// alone, and data is encrypted with AES-GCM alone: no other mode, and no block
// encrypted by hand.
func TestASVS_V11_3_1_OnlyGCMAndOnlyTheSecureRandomSource(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	modes, random := 0, 0
	for _, site := range applicationCalls(t, loadTreeEvidence(t)) {
		if site.callee.Pkg() == nil {
			continue
		}
		name := site.callee.Name()
		switch site.callee.Pkg().Path() {
		case "math/rand", "math/rand/v2":
			t.Errorf("%s calls %s, a random source anybody can predict", site.at, site.callee.FullName())
		case "crypto/rand":
			random++
		case "crypto/cipher":
			switch name {
			case "NewGCM":
				modes++
			case "Seal", "Open", "NonceSize", "Overhead":
			default:
				t.Errorf("%s calls %s; data is encrypted with AES-GCM only", site.at, site.callee.FullName())
			}
		}
	}
	if modes == 0 || random < 5 {
		t.Fatalf("found %d ciphers and %d reads of crypto/rand: the sweep does not see them", modes, random)
	}
}

// ASVS V16.2.3: log lines leave through the process's own output only. A writer
// set anywhere else could send them to a place the log inventory does not name.
func TestASVS_V16_2_3_LogLinesLeaveThroughReviewedWritersOnly(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	writers := map[string]int{}
	for _, site := range applicationCalls(t, loadTreeEvidence(t)) {
		if site.callee.Pkg() == nil {
			continue
		}
		name := site.callee.Name()
		switch site.callee.Pkg().Path() {
		case "log", "github.com/gofiber/fiber/v3/log":
			if name == "SetOutput" || name == "SetLogger" || name == "New" {
				writers[site.function+": "+name]++
			}
		case "log/slog", "log/syslog", "gorm.io/gorm/logger":
			if strings.HasPrefix(name, "New") || strings.HasPrefix(name, "Dial") || name == "SetDefault" {
				writers[site.function+": "+name]++
			}
		}
	}
	compareSites(t, "log writers", writers, map[string]int{
		"cmd/ovumcy/main.go main: SetOutput":                     1, // standard error
		"cmd/ovumcy/log_format.go configureLogFormat: SetOutput": 1, // the web framework's own lines
		"internal/db/gorm_config.go newDatabaseLogger: New":      2, // the database library's own lines
	})
}

// queryArgsMember names what is asked of the raw query arguments a call
// returns: the method called on them at once and its constant key.
func queryArgsMember(site applicationSite) string {
	asked := "kept for later"
	ast.Inspect(site.body, func(node ast.Node) bool {
		outer, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		member, ok := ast.Unparen(outer.Fun).(*ast.SelectorExpr)
		if !ok || ast.Unparen(member.X) != site.call {
			return true
		}
		asked = member.Sel.Name + "(an unnamed key)"
		if len(outer.Args) > 0 {
			if key, constant := memberKey(site.pkg.TypesInfo, outer, 0); constant {
				asked = fmt.Sprintf("%s(%q)", member.Sel.Name, key)
			}
		}
		return false
	})
	return asked
}
