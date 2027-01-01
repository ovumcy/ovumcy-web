package db

import (
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
)

// scopedUserUpdateBuilders are the only two functions in the package allowed to
// build a users-table UPDATE query's bare `id = ?` clause. Both refuse a zero
// id (ErrUserOwnerRequired) before returning the query, which is exactly the
// property this guard exists to keep true of every OTHER function: none of them
// may construct that same `Model(&models.User{}).Where("id = ?", userID)` shape
// on their own, because doing so would skip the refusal.
var scopedUserUpdateBuilders = map[string]bool{
	"UserRepository.scopedUserUpdate": true,
	"scopedUserUpdateTx":              true,
}

// userRowReadsByID are the functions that read one users row by a raw `id = ?`
// and write nothing through that query. Each refuses a zero id itself or
// refuses when no row matches. A read that is not named here is an offender
// like a write, so an in-transaction read is built through scopedUserUpdateTx.
var userRowReadsByID = map[string]string{
	"DailyLogRepository.LoadLastPeriodStartForUpdate": "refuses a zero id, and a missing row is an error",
	"requireOwnerSessionVersionForUpdate":             "refuses a zero id, and a missing row is a changed session",
	"requireRoomForDays":                              "refuses a zero id; it locks the row and counts the owner's days",
	"requireRemainingSignInTx":                        "runs after the account row was locked, and a missing row is an error",
	"OIDCLogoutStateRepository.Save":                  "a missing row is refused as unattributed",
}

// writersAcrossAccounts are the functions whose purpose is to change every
// account at once. All of them take something away, and none takes an owner id.
var writersAcrossAccounts = map[string]string{
	"UserRepository.DisarmCalendarFeedTokensWithoutMAC": "clears feed links no current key vouches for, at start",
	"UserRepository.DisarmAllCalendarFeedTokens":        "clears every feed link after a restore or a key change",
	"UserRepository.RevokeRestoredAccess":               "revokes the sign-ins and endpoints a restored backup brought back",
}

// concatenatedPredicateSites are the compound writers whose WHERE predicate is
// not a string literal at all but a concatenation. They are named here because
// a scan keyed on the literal's SHAPE skipped exactly these two while reporting
// a healthy population: removing ReleaseWebhookWatermark's refusal left the
// guard green. Counting sites cannot catch that — the count was satisfied by
// the wrong members — so the two load-bearing names are asserted directly.
var concatenatedPredicateSites = map[string]string{
	"UserRepository.ClaimWebhookWatermark":   "accepted because it returns the zero-row outcome to its caller",
	"UserRepository.ReleaseWebhookWatermark": "accepted because it calls requireUserOwnerID before building the clause",
}

// bareIDClause matches one conjunct that scopes a users-table UPDATE to a
// single owner. It is applied per conjunct rather than to the whole predicate:
// `id = ?` anywhere in the AND-chain scopes the write, so a site spelled
// `Where("totp_enabled = ? AND id = ?", ...)` is the same shape as the leading
// form and must be classified the same way.
var bareIDClause = regexp.MustCompile(`(?i)^(users\.)?id\s*=\s*\?$`)

// conjunctSeparator splits an AND-chain. Case-insensitive because the spelling
// of the keyword is the author's choice and carries no meaning here.
var conjunctSeparator = regexp.MustCompile(`(?i)\s+AND\s+`)

// usersWriteSQL matches a statement that writes the users table by hand. The
// scan cannot judge how such a statement is scoped, so none is accepted.
var usersWriteSQL = regexp.MustCompile("(?i)\\b(update|delete\\s+from|insert\\s+into|replace\\s+into)\\s+[\"`]?users\\b")

// nonLiteralPredicatePart stands in for the parts of a concatenated predicate
// that are not string literals (`columns.watermark`, a helper's return). It
// contains neither a conjunct separator nor an `id = ?`, so substituting it can
// neither invent nor hide a scoping clause.
const nonLiteralPredicatePart = "<expr>"

// gormReads end a chain that returns rows and writes nothing.
var gormReads = map[string]bool{
	"First": true, "Last": true, "Take": true, "Find": true,
	"Pluck": true, "Count": true, "Scan": true, "Row": true, "Rows": true,
}

// userUpdateSite is what the scan concludes about one function that builds a
// users-table query scoped by an `id = ?` conjunct.
type userUpdateSite struct {
	// bare: the predicate is the scoping clause and nothing else — the shape
	// only scopedUserUpdate/scopedUserUpdateTx may build.
	bare bool
	// concatenated: the predicate was assembled from a concatenation rather
	// than written as one string literal.
	concatenated bool
	// guardBeforeClause: requireUserOwnerID is called with its error returned
	// to the caller, and that check sits before the Where that builds the
	// clause. Order is part of the property — a refusal reached after the
	// query was built refuses nothing.
	guardBeforeClause bool
	// reportsZeroRows: RowsAffected is not merely read but reaches the caller —
	// returned, or tested in a condition that returns. A read whose result is
	// dropped is the silent success this guard is about.
	reportsZeroRows bool
}

// userUpdateScan is what the scan found, by function.
type userUpdateScan struct {
	sites map[string]userUpdateSite
	// reads name functions with a query by id that ends in a read.
	reads map[string]bool
	// opaque names functions whose Where predicate yields no string literal at
	// all, so nothing can be concluded about it either way.
	opaque map[string]bool
	// handwritten names functions that hold an SQL statement writing users.
	handwritten map[string]bool
	// spanning names functions that write users without naming one owner, or
	// hand such a query on, where the scan cannot follow it.
	spanning map[string]bool
}

// scanUserUpdateSites classifies every function that builds a users-table
// predicate containing an `id = ?` conjunct. A query counts as one on users
// unless its chain names another model or table: one the scan cannot place is
// judged, not skipped.
func scanUserUpdateSites(info *types.Info, files []*ast.File) userUpdateScan {
	scan := userUpdateScan{
		sites: map[string]userUpdateSite{}, reads: map[string]bool{},
		opaque: map[string]bool{}, handwritten: map[string]bool{}, spanning: map[string]bool{},
	}
	forEachFunction(files, func(name string, function *ast.FuncDecl) {
		site := userUpdateSite{}
		clauseAt := token.NoPos
		clauseBuiltAt := func(at token.Pos) {
			if clauseAt == token.NoPos || at < clauseAt {
				clauseAt = at
			}
		}
		parents := parentsIn(function.Body)
		ast.Inspect(function.Body, func(node ast.Node) bool {
			if expression, ok := node.(ast.Expr); ok {
				if text, known := constantText(info, expression); known && usersWriteSQL.MatchString(text) {
					scan.handwritten[name] = true
				}
			}
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method := gormMethod(info, call)
			if method != "" && chainSpansAccounts(info, gormChain(parents, call)) {
				scan.spanning[name] = true
			}
			if method == "Delete" && len(call.Args) > 1 && modelName(info.TypeOf(call.Args[0])) == "User" {
				// Delete(&models.User{}, userID): the id is the predicate.
				clauseBuiltAt(call.Pos())
				return true
			}
			if method != "Where" || len(call.Args) == 0 {
				return true
			}
			chain := gormChain(parents, call)
			if !chainMayReachUsers(info, chain) {
				return true
			}
			skeleton, literalParts, concatenated := predicateSkeleton(info, call.Args[0])
			if literalParts == 0 {
				scan.opaque[name] = true
				return true
			}
			conjuncts, namesOwner := ownerConjuncts(skeleton)
			if !namesOwner {
				return true
			}
			if chainOnlyReads(info, chain) {
				scan.reads[name] = true
				if _, named := userRowReadsByID[name]; named {
					return true
				}
			}
			if len(conjuncts) == 1 {
				site.bare = true
			}
			if concatenated {
				site.concatenated = true
			}
			clauseBuiltAt(call.Pos())
			return true
		})
		if clauseAt == token.NoPos {
			return
		}

		guardAt := token.NoPos
		ast.Inspect(function.Body, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.ReturnStmt:
				for _, result := range typed.Results {
					if mentionsRowsAffected(result) {
						site.reportsZeroRows = true
					}
				}
			case *ast.IfStmt:
				// Only a refusal whose error is returned counts: `_ =
				// requireUserOwnerID(id)` or a branch that returns nil calls
				// the guard and still lets the zero id through.
				if isReturnedOwnerGuard(typed) && (guardAt == token.NoPos || typed.Pos() < guardAt) {
					guardAt = typed.Pos()
				}
				// `if result.RowsAffected == 0 { return Err... }`: the zero-row
				// outcome reaches the caller through the branch rather than
				// through the return expression — but only if the branch hands
				// back a value; `return nil` there is the silent success itself.
				if mentionsRowsAffected(typed.Cond) && returnsAValue(typed.Body) {
					site.reportsZeroRows = true
				}
			}
			return true
		})
		site.guardBeforeClause = guardAt != token.NoPos && guardAt < clauseAt
		scan.sites[name] = site
	})
	return scan
}

// parentsIn maps every node below root to the node that holds it.
func parentsIn(root ast.Node) map[ast.Node]ast.Node {
	parents := map[ast.Node]ast.Node{}
	var open []ast.Node
	ast.Inspect(root, func(node ast.Node) bool {
		if node == nil {
			open = open[:len(open)-1]
			return true
		}
		if len(open) > 0 {
			parents[node] = open[len(open)-1]
		}
		open = append(open, node)
		return true
	})
	return parents
}

// gormChain is every call of the method chain that call belongs to, before and
// after it: for `tx.Model(m).Where(p).Update(c, v)` all three.
func gormChain(parents map[ast.Node]ast.Node, call *ast.CallExpr) []*ast.CallExpr {
	last := call
	for {
		selector, ok := parents[last].(*ast.SelectorExpr)
		if !ok {
			break
		}
		next, ok := parents[selector].(*ast.CallExpr)
		if !ok || next.Fun != ast.Expr(selector) {
			break
		}
		last = next
	}
	var chain []*ast.CallExpr
	for current := ast.Expr(last); ; {
		link, ok := current.(*ast.CallExpr)
		if !ok {
			return chain
		}
		chain = append(chain, link)
		selector, ok := link.Fun.(*ast.SelectorExpr)
		if !ok {
			return chain
		}
		current = selector.X
	}
}

// ownerConjuncts splits a predicate into its AND-chain and reports whether one
// conjunct scopes it to a single owner.
func ownerConjuncts(skeleton string) (conjuncts []string, namesOwner bool) {
	conjuncts = conjunctSeparator.Split(skeleton, -1)
	return conjuncts, slices.ContainsFunc(conjuncts, func(conjunct string) bool {
		return bareIDClause.MatchString(strings.TrimSpace(conjunct))
	})
}

// chainTarget is the model or table a chain names: by Table, by Model, or by
// the rows it reads, writes or deletes. The users table answers "User" either
// way, and "" means the chain does not say.
func chainTarget(info *types.Info, chain []*ast.CallExpr) string {
	target := ""
	for _, call := range chain {
		if len(call.Args) == 0 {
			continue
		}
		switch method := gormMethod(info, call); method {
		case "Table":
			table, known := constantText(info, call.Args[0])
			if known && table == "users" {
				return "User"
			}
			return table
		case "Model":
			if model := modelName(info.TypeOf(call.Args[0])); model != "" {
				return model
			}
		case "First", "Last", "Take", "Find", "Delete", "Create", "Save", "Updates", "Scan":
			if target == "" {
				target = modelName(info.TypeOf(call.Args[0]))
			}
		}
	}
	return target
}

// chainMayReachUsers is false only when the chain names another table.
func chainMayReachUsers(info *types.Info, chain []*ast.CallExpr) bool {
	target := chainTarget(info, chain)
	return target == "" || target == "User"
}

// chainSpansAccounts reports a chain on the users table that is not known to
// only read and names no single owner: an UPDATE or DELETE that can reach
// several accounts, or a query without an owner handed on in a variable. A row
// stored whole (Create, Save) carries its own id, and a predicate the scan
// cannot read is reported as unreadable instead.
func chainSpansAccounts(info *types.Info, chain []*ast.CallExpr) bool {
	if chainTarget(info, chain) != "User" || chainOnlyReads(info, chain) {
		return false
	}
	for _, call := range chain {
		switch method := gormMethod(info, call); {
		case method == "Create" || method == "Save":
			return false
		case method == "Delete" && len(call.Args) > 1:
			return false
		case method == "Where" && len(call.Args) > 0:
			skeleton, literalParts, _ := predicateSkeleton(info, call.Args[0])
			if _, namesOwner := ownerConjuncts(skeleton); namesOwner || literalParts == 0 {
				return false
			}
		}
	}
	return true
}

func chainOnlyReads(info *types.Info, chain []*ast.CallExpr) bool {
	reads := false
	for _, call := range chain {
		switch method := gormMethod(info, call); {
		case gormReads[method]:
			reads = true
		case method == "Delete" || method == "Save" || method == "Create" || strings.HasPrefix(method, "Update"):
			return false
		}
	}
	return reads
}

// modelName is the name of the internal/models type behind pointers and
// slices, or "" for any other type.
func modelName(kind types.Type) string {
	for {
		switch typed := kind.(type) {
		case *types.Pointer:
			kind = typed.Elem()
		case *types.Slice:
			kind = typed.Elem()
		case *types.Named:
			if object := typed.Obj(); object.Pkg() != nil && object.Pkg().Path() == modelsPackagePath {
				return object.Name()
			}
			return ""
		default:
			return ""
		}
	}
}

// predicateSkeleton flattens a Where predicate expression into the SQL text it
// will produce, with every non-literal part replaced by
// nonLiteralPredicatePart. It reports how many string literals it found (zero
// means nothing can be read off the expression) and whether the predicate was
// concatenated rather than written whole.
func predicateSkeleton(info *types.Info, expression ast.Expr) (skeleton string, literalParts int, concatenated bool) {
	if text, known := constantText(info, expression); known {
		return text, 1, false
	}
	switch typed := expression.(type) {
	case *ast.ParenExpr:
		return predicateSkeleton(info, typed.X)
	case *ast.BinaryExpr:
		if typed.Op != token.ADD {
			return nonLiteralPredicatePart, 0, false
		}
		left, leftLiterals, _ := predicateSkeleton(info, typed.X)
		right, rightLiterals, _ := predicateSkeleton(info, typed.Y)
		return left + right, leftLiterals + rightLiterals, true
	default:
		return nonLiteralPredicatePart, 0, false
	}
}

func mentionsRowsAffected(node ast.Node) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if selector, ok := n.(*ast.SelectorExpr); ok && selector.Sel.Name == "RowsAffected" {
			found = true
		}
		return !found
	})
	return found
}

// isReturnedOwnerGuard matches `if err := requireUserOwnerID(...); err != nil
// { return ..., err }`: the refusal runs and its error is what the branch
// hands back.
func isReturnedOwnerGuard(stmt *ast.IfStmt) bool {
	assign, ok := stmt.Init.(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return false
	}
	call, ok := assign.Rhs[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	if callee, ok := call.Fun.(*ast.Ident); !ok || callee.Name != "requireUserOwnerID" {
		return false
	}
	errName, ok := assign.Lhs[0].(*ast.Ident)
	if !ok || errName.Name == "_" {
		return false
	}
	cond, ok := stmt.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.NEQ || !namesIdent(cond.X, errName.Name) || !namesIdent(cond.Y, "nil") {
		return false
	}
	for _, inner := range stmt.Body.List {
		ret, ok := inner.(*ast.ReturnStmt)
		if !ok {
			continue
		}
		for _, result := range ret.Results {
			if namesIdent(result, errName.Name) {
				return true
			}
		}
	}
	return false
}

// returnsAValue reports whether a branch returns something other than nil or
// the query's own Error, which is nil on a zero-row UPDATE.
func returnsAValue(body *ast.BlockStmt) bool {
	for _, inner := range body.List {
		ret, ok := inner.(*ast.ReturnStmt)
		if !ok {
			continue
		}
		for _, result := range ret.Results {
			if namesIdent(result, "nil") {
				continue
			}
			if selector, ok := result.(*ast.SelectorExpr); ok && selector.Sel.Name == "Error" {
				continue
			}
			return true
		}
	}
	return false
}

func namesIdent(node ast.Node, name string) bool {
	ident, ok := node.(*ast.Ident)
	return ok && ident.Name == name
}

// unguardedUserUpdateSites names the functions that build the scoping clause
// and satisfy none of the accepted shapes.
func unguardedUserUpdateSites(sites map[string]userUpdateSite) []string {
	var offenders []string
	for _, name := range slices.Sorted(maps.Keys(sites)) {
		if scopedUserUpdateBuilders[name] {
			// The builders themselves are the one place the bare shape is
			// allowed to appear.
			continue
		}
		site := sites[name]
		// A bare `Where("id = ?", userID)` outside the two builders, whatever
		// query it is chained off of (repo.database or a transaction's tx),
		// built the scoped clause without the zero-id refusal.
		if site.bare || (!site.guardBeforeClause && !site.reportsZeroRows) {
			offenders = append(offenders, name)
		}
	}
	return offenders
}

// TestUserRepositoryUpdatesGoThroughTheScopingHelper is the completeness
// guard the zero-id refusal depends on. The privacy boundary treats an
// absent or zero id as invalid input, never as a wildcard: a raw
// `Model(&models.User{}).Where("id = ?", userID)` — bare, compounded in any
// position of the AND-chain, or concatenated together from pieces — built
// outside a guarded shape would let a zero id reach the database unrefused.
// Two shapes are accepted for a function that builds such a clause:
//
//  1. It is scopedUserUpdate/scopedUserUpdateTx themselves (the bare clause's
//     only builders).
//  2. It calls requireUserOwnerID BEFORE building the query, OR it reports the
//     query's zero-row outcome to its caller (a compare-and-set write whose
//     zero-row result is legitimately ambiguous between "no owner" and
//     "predicate didn't match", and which already surfaces that ambiguity
//     honestly instead of swallowing it).
//
// A function that builds the clause and does neither is a silent-success
// hole: a zero id matches zero rows, the write reports success, and nothing
// downstream notices.
//
// A write that names no owner at all is refused as well, unless
// writersAcrossAccounts declares it.
//
// The set of users-table UPDATE builders is derived from the source of the
// whole package rather than re-listed: the day and identity repositories write
// that table too, and a hand-written mirror of the writers would agree with
// itself while a new writer went unguarded.
func TestUserRepositoryUpdatesGoThroughTheScopingHelper(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	pkg := loadDBPackageWithFixture(t)
	scan := scanUserUpdateSites(pkg.TypesInfo, pkg.Syntax)

	// A predicate the scan cannot read is not a predicate the scan cleared. If
	// one appears it has to be made readable rather than silently skipped,
	// which is how the concatenated writers were skipped before.
	opaque, opaqueSamples := splitFixtureFindings(sortedNamesOf(scan.opaque))
	if len(opaque) > 0 {
		t.Errorf("these functions pass a Where predicate the scan cannot read, so it cannot tell whether they scope by id: %v", opaque)
	}
	requireSamples(t, opaqueSamples, "Unreadable")

	handwritten, handwrittenSamples := splitFixtureFindings(sortedNamesOf(scan.handwritten))
	if len(handwritten) > 0 {
		t.Errorf("these functions write the users table in handwritten SQL, whose scope this guard cannot judge: %v", handwritten)
	}
	requireSamples(t, handwrittenSamples, "RawSQL")

	spanning, spanningSamples := splitFixtureFindings(sortedNamesOf(scan.spanning))
	for _, name := range spanning {
		if _, declared := writersAcrossAccounts[name]; !declared {
			t.Errorf("%s writes the users table, or hands such a query on, without naming one owner: scope it through scopedUserUpdate/scopedUserUpdateTx", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(writersAcrossAccounts)) {
		if !scan.spanning[name] {
			t.Errorf("%s no longer writes across accounts: drop it from writersAcrossAccounts", name)
		}
	}
	// The samples of the column guards are scoped by an address, so this one
	// refuses them too.
	requireSamples(t, spanningSamples,
		"EveryRow", "EveryRowDeleted", "QueryHandedOn", "NotByID",
		"URLWithoutMark", "URLAloneWithoutMark", "MarkWithoutURLOrFailure", "FailureWithoutMark",
		"MintWithoutMark", "MintAlone", "MintByIndex", "Revoke",
	)

	// Anti-vacuity, by name rather than by population: a count of sites is
	// satisfied by the wrong members, and the previous shape of this scan found
	// a healthy set while missing both concatenated writers entirely.
	for name := range scopedUserUpdateBuilders {
		if site, found := scan.sites[name]; !found || !site.bare {
			t.Errorf("the scan did not find %s building the bare scoped WHERE clause: it is not measuring what it claims", name)
		}
	}
	for name, why := range concatenatedPredicateSites {
		if site, found := scan.sites[name]; !found || !site.concatenated {
			t.Errorf("%s is not among the id-scoped writers that build their predicate by concatenation (%s): move the name to a site that does, or that path is unexercised", name, why)
		}
	}
	// Each acceptance arm is claimed by a named site, so neither can rot into
	// an arm that accepts everything.
	if !scan.sites["UserRepository.ReleaseWebhookWatermark"].guardBeforeClause {
		t.Error("ReleaseWebhookWatermark must call requireUserOwnerID before it builds the scoped clause: it is the site that holds the guard-first arm")
	}
	if !scan.sites["UserRepository.ClaimWebhookWatermark"].reportsZeroRows {
		t.Error("ClaimWebhookWatermark must report its zero-row outcome to its caller: it is the site that holds the RowsAffected arm")
	}
	for _, name := range slices.Sorted(maps.Keys(userRowReadsByID)) {
		if !scan.reads[name] {
			t.Errorf("%s no longer reads a users row by id: drop it from userRowReadsByID", name)
		}
	}

	offenders, refused := splitFixtureFindings(unguardedUserUpdateSites(scan.sites))
	if len(offenders) > 0 {
		t.Errorf("these functions build a users-table query scoped by a raw `id = ?` conjunct without going through scopedUserUpdate/scopedUserUpdateTx, calling requireUserOwnerID first, or reporting the zero-row outcome, so a zero id would reach them unrefused: %v", offenders)
	}
	requireSamples(t, refused,
		"BareClause", "ConstantClause", "LeadingClause", "TrailingClause", "ConcatenatedClause",
		"RowsDropped", "GuardTooLate", "GuardDiscarded", "GuardSwallowed",
		"ZeroRowsNil", "ZeroRowsQueryError",
		"TableUnknown", "TableByName", "InlineDelete", "Read",
	)
}
