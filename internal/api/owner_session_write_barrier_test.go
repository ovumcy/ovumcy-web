package api

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"golang.org/x/tools/go/packages"
)

// Clear-data erases the owner's days and custom symptoms and resets the owner
// columns derived from them, in one transaction that bumps
// auth_session_version. A write a request authenticated before the wipe makes
// AFTER it outlives the erasure (constitution: "Containment survives state
// transitions"). The writes that guard against it run under the owner-session
// check (services.withinOwnerSessionTransaction): the transaction locks the
// owner row and writes nothing unless the session version the request carried
// is still the stored one.
//
// This barrier finds the class instead of its instances. From every
// *api.Handler method it walks the production call graph — static calls, method
// values, and interface calls resolved to every module type that implements
// the interface (class-hierarchy analysis, which over-approximates the edges it
// does follow) — and stops at a repository write to the erased rows. It does not
// follow a call through a func-typed variable, field or parameter: the
// transaction runners and guard callbacks are the only such calls on these
// paths, and the guards are recognised by name. A function literal handed to a
// guard (ownerSessionGuards) runs under the check, so the walk does not enter
// it unguarded. Every write still reached is a finding unless
// ownerSessionUncheckedWrites names its edge with a reason.
//
// Out of its scope: whether a guarded write uses the transaction's handle
// rather than the base repository. That is a lock wait, not a write outliving
// the wipe, and refuseBaseWriteInOwnerTx plus the tx-bound services cover it at
// run time.
//
// Anti-vacuity is by name, never by count: the day upsert and the import must
// be reachable from a handler and must reach a write only through a guard.

// ownerScopedWriteRepositories are the repositories whose writes touch rows
// clear-data erases or resets: daily_logs, symptom_types, and the users row.
// Every users write counts, because which columns a method writes is not
// visible to this walk; a write of a column clear-data keeps is allowlisted
// with that reason.
var ownerScopedWriteRepositories = map[string]bool{
	modulePath + "/internal/db.DailyLogRepository": true,
	modulePath + "/internal/db.SymptomRepository":  true,
	modulePath + "/internal/db.UserRepository":     true,
}

// ownerScopedUserColumnWrites are writes outside those repositories that count
// as owner-scoped writes too. Empty: UserRepository is covered whole above.
var ownerScopedUserColumnWrites = map[string]bool{}

// ownerSessionGuards run their func-typed argument under the owner-session
// check. The forwarding methods fall back to an unchecked call only when no
// transaction runner is configured, which bootstrap.BuildDependencies never
// leaves unset; the value says so per entry.
var ownerSessionGuards = map[string]string{
	modulePath + "/internal/services.withinOwnerSessionTransaction":              "the check itself",
	"(*" + modulePath + "/internal/services.DayService).withinTransaction":       "forwards to withinOwnerSessionTransaction; bootstrap always sets runInTx",
	"(*" + modulePath + "/internal/services.ImportService).withinTransaction":    "forwards to withinOwnerSessionTransaction; bootstrap always sets runInTx",
	"(*" + modulePath + "/internal/services.SymptomService).withinOwnerSession":  "forwards to withinOwnerSessionTransaction; bootstrap binds BindOwnerSessionTx",
	"(*" + modulePath + "/internal/services.SettingsService).withinOwnerSession": "forwards to withinOwnerSessionTransaction; bootstrap binds BindOwnerSessionTx",
}

// ownerSessionGuardParams are func-typed parameters a function only ever
// receives a guard for (checked at every call site by the barrier).
var ownerSessionGuardParams = map[string]string{
	modulePath + "/internal/services.refreshLutealPhaseUnderOwnerSession": "within",
}

// ownerSessionUncheckedWrites names an owner-scoped write a handler reaches
// outside the check, keyed "caller -> write", with the reason it cannot outlive
// clear-data or is out of the class.
var ownerSessionUncheckedWrites = map[string]string{
	"(*services.SymptomService).ensureBuiltinSymptomsListed -> (*db.SymptomRepository).CreateBatch": "seeds only missing built-in catalogue rows; clear-data keeps built-ins, so the seed restores nothing it erased",

	// Revocations and credential writes: each is itself a compare-and-set from
	// the session version its re-auth verified (a session clear-data revoked
	// fails it) or only bumps the version further, and writes columns
	// clear-data keeps (constitution: Session invalidation).
	"(*services.SettingsService).ClearAllData -> (*db.UserRepository).ClearAllDataAndResetSettings":                              "the wipe itself, compare-and-set on auth_session_version",
	"(*services.SettingsService).DeleteAccount -> (*db.UserRepository).DeleteAccountFromAuthSessionVersion":                      "erasure, compare-and-set on auth_session_version",
	"(*services.SettingsService).ChangePassword -> (*db.UserRepository).UpdatePasswordAndRevokeSessions":                         "credential write, compare-and-set on auth_session_version; clear-data keeps the password",
	"(*services.SettingsService).FinalizeLocalPasswordSetup -> (*db.UserRepository).UpdatePasswordRecoveryCodeAndRevokeSessions": "credential write, compare-and-set on auth_session_version; clear-data keeps the password",
	"(*services.AuthService).RegenerateRecoveryCode -> (*db.UserRepository).UpdateRecoveryCodeHashAndRevokeSessions":             "credential write, compare-and-set on auth_session_version; clear-data keeps the recovery code",
	"(*services.TOTPService).EnableTOTP -> (*db.UserRepository).UpdateTOTPFieldsAndRevokeSessions":                               "second-factor write, compare-and-set on auth_session_version; clear-data keeps TOTP state",
	"(*services.TOTPService).DisableTOTP -> (*db.UserRepository).UpdateTOTPFieldsAndRevokeSessions":                              "second-factor write, compare-and-set on auth_session_version; clear-data keeps TOTP state",
	"(*services.AuthService).RevokeAuthSessions -> (*db.UserRepository).BumpAuthSessionVersion":                                  "a revocation: after the wipe it only revokes further",
	"(*services.AuthService).ClaimRecoveryCodeReveal -> (*db.UserRepository).ClaimRecoveryCodeReveal":                            "one-time reveal claim of the recovery code, which clear-data keeps",
	// Sign-in and sign-up: no owner session exists yet, and the columns are
	// credentials clear-data keeps or a new account's row.
	"(*services.AuthService).rehashPasswordIfStale -> (*db.UserRepository).UpgradePasswordHashCAS":                                         "sign-in hash upgrade, compare-and-set on the hash; clear-data keeps the password",
	"(*services.AuthService).ResetPasswordAndRotateRecoveryCodeCAS -> (*db.UserRepository).UpdatePasswordRecoveryCodeAndRevokeSessionsCAS": "pre-session reset, compare-and-set; clear-data keeps credentials",
	"(*services.TOTPService).ValidateCode -> (*db.UserRepository).ClaimTOTPStep":                                                           "sign-in replay guard; clear-data keeps TOTP state",
	"(*services.TOTPService).ValidateCode -> (*db.UserRepository).UpgradeTOTPSecretCiphertextCAS":                                          "sign-in ciphertext upgrade, compare-and-set; clear-data keeps TOTP state",
	"(*services.RegistrationService).RegisterOwnerAccount -> (*db.UserRepository).CreateUserWithSymptoms":                                  "sign-up creates a new account; no wipe can precede it",
	"(*services.RegistrationService).AutoProvisionOwnerAccount -> (*db.UserRepository).CreateUserWithSymptoms":                             "first OIDC sign-in creates a new account; no wipe can precede it",
	// Columns clear-data deliberately keeps.
	"(*services.SettingsService).UpdateDisplayName -> (*db.UserRepository).UpdateDisplayName":                      "clear-data keeps the display name",
	"(*services.SettingsService).SaveInterfaceLanguage -> (*db.UserRepository).UpdateInterfaceLanguage":            "clear-data keeps interface_language (TestClearAllDataPreservesInterfaceLanguage)",
	"(*services.CalendarFeedService).markPolled -> (*db.UserRepository).MarkCalendarFeedPolled":                    "token-authenticated feed poll, no owner session; poll bookkeeping only",
	"(*services.CalendarFeedService).backfillVerifierMAC -> (*db.UserRepository).BackfillCalendarFeedVerifierMAC":  "token-authenticated feed poll, no owner session; verifier bookkeeping only",
	"(*services.CalendarFeedSettingsService).ClaimFeedReveal -> (*db.UserRepository).ClaimCalendarFeedReveal":      "one-time reveal claim; it arms nothing",
	"(*services.CalendarFeedSettingsService).RevokeFeedToken -> (*db.UserRepository).ClearCalendarFeedToken":       "a revocation: after the wipe it only clears again",
	"(*services.WebhookSettingsService).RemoveWebhookDestination -> (*db.UserRepository).RemoveWebhookDestination": "a removal: after the wipe it only clears again",
	// Open siblings, tracked on the WEB-598 checklist with a ready brief: each
	// writes a column clear-data resets (a feed token, a webhook endpoint, the
	// onboarding answers incl. last_period_start) without the check.
	"(*services.CalendarFeedSettingsService).GenerateFeedToken -> (*db.UserRepository).SaveCalendarFeedToken": "open sibling (WEB-598 checklist): re-arms a feed the wipe removed",
	"(*services.WebhookSettingsService).SaveWebhookSettings -> (*db.UserRepository).SaveWebhookSettings":      "open sibling (WEB-598 checklist): re-arms an endpoint the wipe cleared",
	"(*services.OnboardingService).SaveStep1 -> (*db.UserRepository).SaveOnboardingStep1":                     "open sibling (WEB-598 checklist): onboarding answers clear-data resets",
	"(*services.OnboardingService).SaveStep2 -> (*db.UserRepository).SaveOnboardingStep2":                     "open sibling (WEB-598 checklist): onboarding answers clear-data resets",
	"(*services.OnboardingService).SkipStep1 -> (*db.UserRepository).ClearOnboardingStart":                    "open sibling (WEB-598 checklist): onboarding answers clear-data resets",
	"(*services.OnboardingService).completeOnboarding -> (*db.UserRepository).CompleteOnboarding":             "open sibling (WEB-598 checklist): onboarding answers clear-data resets",
}

// ownerSessionAntiVacuity are reached from a handler and write only under a
// guard; a sweep that stopped seeing them measures nothing.
var ownerSessionAntiVacuity = []string{
	"(*" + modulePath + "/internal/services.DayService).UpsertDayEntryWithAutoFillAt",
	"(*" + modulePath + "/internal/services.ImportService).ImportJSON",
}

var gormWriteMethods = map[string]bool{
	"Create": true, "CreateInBatches": true, "Save": true, "Update": true, "Updates": true,
	"UpdateColumn": true, "UpdateColumns": true, "Delete": true, "Exec": true, "FirstOrCreate": true,
}

type writeNode struct {
	name     string
	fn       *types.Func // nil for a function literal
	info     *types.Info
	body     *ast.BlockStmt
	edges    map[*writeNode]bool
	guarded  map[*writeNode]bool // literals handed to a guard
	gormWrit bool
}

type writeGraph struct {
	decls        map[*types.Func]*writeNode
	nodes        []*writeNode
	concrete     []types.Type
	chaCache     map[*types.Func][]*writeNode
	guardArgSite []string // call sites of a guard-param function whose argument is not a guard
	handlers     []*writeNode
}

var (
	writeGraphOnce   sync.Once
	writeGraphCached *writeGraph
	writeGraphErr    error
)

func loadWriteGraph(t *testing.T) *writeGraph {
	t.Helper()
	writeGraphOnce.Do(func() {
		writeGraphCached, writeGraphErr = buildWriteGraph()
	})
	if writeGraphErr != nil {
		t.Fatalf("the barrier could not read the tree, so nothing here is a clean bill: %v", writeGraphErr)
	}
	return writeGraphCached
}

func buildWriteGraph() (*writeGraph, error) {
	root, err := moduleRootForBarrier()
	if err != nil {
		return nil, err
	}
	config := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo |
			packages.NeedImports | packages.NeedDeps,
		Dir:   root,
		Tests: false,
	}
	loaded, err := testpackages.Load(config, "./internal/...")
	if err != nil {
		return nil, err
	}
	if packages.PrintErrors(loaded) > 0 {
		return nil, fmt.Errorf("type-checking the tree reported errors")
	}
	graph := &writeGraph{decls: map[*types.Func]*writeNode{}, chaCache: map[*types.Func][]*writeNode{}}
	for _, pkg := range loaded {
		for _, name := range pkg.Types.Scope().Names() {
			if tn, ok := pkg.Types.Scope().Lookup(name).(*types.TypeName); ok && !tn.IsAlias() {
				if named, ok := tn.Type().(*types.Named); ok && !types.IsInterface(named) && named.TypeParams().Len() == 0 {
					graph.concrete = append(graph.concrete, named, types.NewPointer(named))
				}
			}
		}
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				fn, ok := pkg.TypesInfo.Defs[fd.Name].(*types.Func)
				if !ok {
					continue
				}
				node := &writeNode{name: fn.FullName(), fn: fn, info: pkg.TypesInfo, body: fd.Body}
				graph.decls[fn] = node
				graph.nodes = append(graph.nodes, node)
				if recv := fn.Signature().Recv(); recv != nil && pkg.PkgPath == apiPackagePath && namedTypeString(recv.Type()) == apiPackagePath+".Handler" {
					graph.handlers = append(graph.handlers, node)
				}
			}
		}
	}
	for _, node := range append([]*writeNode(nil), graph.nodes...) {
		graph.link(node, node.name, node.fn)
	}
	return graph, nil
}

func namedTypeString(typ types.Type) string {
	if ptr, ok := typ.(*types.Pointer); ok {
		typ = ptr.Elem()
	}
	if named, ok := typ.(*types.Named); ok && named.Obj().Pkg() != nil {
		return named.Obj().Pkg().Path() + "." + named.Obj().Name()
	}
	return ""
}

// link records node's edges: every function it names, and every literal it
// declares (guarded when handed to a guard). declName is the enclosing
// declaration, for the guard parameters.
func (graph *writeGraph) link(node *writeNode, declName string, declFn *types.Func) {
	node.edges = map[*writeNode]bool{}
	node.guarded = map[*writeNode]bool{}
	guardedLits := map[*ast.FuncLit]bool{}
	ast.Inspect(node.body, func(n ast.Node) bool {
		switch expr := n.(type) {
		case *ast.CallExpr:
			if graph.isGuardCall(node.info, expr, declName) {
				for _, arg := range expr.Args {
					if lit, ok := arg.(*ast.FuncLit); ok {
						guardedLits[lit] = true
					}
				}
			}
			graph.checkGuardParamSite(node.info, expr)
			if sel, ok := expr.Fun.(*ast.SelectorExpr); ok && gormWriteMethods[sel.Sel.Name] {
				if fn, ok := node.info.Uses[sel.Sel].(*types.Func); ok && fn.Signature().Recv() != nil && namedTypeString(fn.Signature().Recv().Type()) == "gorm.io/gorm.DB" {
					node.gormWrit = true
				}
			}
		case *ast.FuncLit:
			lit := &writeNode{name: declName + " (func literal)", info: node.info, body: expr.Body}
			graph.nodes = append(graph.nodes, lit)
			graph.link(lit, declName, declFn)
			if guardedLits[expr] {
				node.guarded[lit] = true
			} else {
				node.edges[lit] = true
			}
			return false
		case *ast.Ident:
			if fn, ok := node.info.Uses[expr].(*types.Func); ok {
				for _, target := range graph.targets(fn) {
					node.edges[target] = true
				}
			}
		}
		return true
	})
}

func writeCalleeObject(info *types.Info, call *ast.CallExpr) types.Object {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return info.Uses[fun]
	case *ast.SelectorExpr:
		return info.Uses[fun.Sel]
	}
	return nil
}

func (graph *writeGraph) isGuardCall(info *types.Info, call *ast.CallExpr, declName string) bool {
	switch obj := writeCalleeObject(info, call).(type) {
	case *types.Func:
		return ownerSessionGuards[obj.Origin().FullName()] != ""
	case *types.Var:
		return ownerSessionGuardParams[declName] == obj.Name()
	}
	return false
}

// checkGuardParamSite records a call of a guard-param function whose argument
// at that parameter is not a guard.
func (graph *writeGraph) checkGuardParamSite(info *types.Info, call *ast.CallExpr) {
	fn, ok := writeCalleeObject(info, call).(*types.Func)
	if !ok {
		return
	}
	param := ownerSessionGuardParams[fn.Origin().FullName()]
	if param == "" {
		return
	}
	params := fn.Signature().Params()
	for i := range params.Len() {
		if params.At(i).Name() != param || i >= len(call.Args) {
			continue
		}
		var argFn *types.Func
		switch arg := call.Args[i].(type) {
		case *ast.SelectorExpr:
			argFn, _ = info.Uses[arg.Sel].(*types.Func)
		case *ast.Ident:
			argFn, _ = info.Uses[arg].(*types.Func)
		}
		if argFn == nil || ownerSessionGuards[argFn.Origin().FullName()] == "" {
			graph.guardArgSite = append(graph.guardArgSite, fmt.Sprintf("%s passes %s", fn.FullName(), types.ExprString(call.Args[i])))
		}
	}
}

// targets resolves fn to declared module functions: itself, or for an
// interface method every module type's implementation.
func (graph *writeGraph) targets(fn *types.Func) []*writeNode {
	fn = fn.Origin()
	if node, ok := graph.decls[fn]; ok {
		return []*writeNode{node}
	}
	recv := fn.Signature().Recv()
	if recv == nil {
		return nil
	}
	iface, ok := recv.Type().Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	if cached, ok := graph.chaCache[fn]; ok {
		return cached
	}
	var resolved []*writeNode
	for _, typ := range graph.concrete {
		if !types.Implements(typ, iface) {
			continue
		}
		obj, _, _ := types.LookupFieldOrMethod(typ, true, fn.Pkg(), fn.Name())
		if method, ok := obj.(*types.Func); ok {
			if node, ok := graph.decls[method.Origin()]; ok {
				resolved = append(resolved, node)
			}
		}
	}
	graph.chaCache[fn] = resolved
	return resolved
}

// isOwnerScopedWrite: a write method of an owner-scoped repository (it calls a
// gorm write, directly or through its own package's helpers), or a listed
// users-column write.
func (graph *writeGraph) isOwnerScopedWrite(node *writeNode, memo map[*writeNode]bool) bool {
	if node.fn == nil {
		return false
	}
	if ownerScopedUserColumnWrites[node.name] {
		return true
	}
	recv := node.fn.Signature().Recv()
	if recv == nil || !ownerScopedWriteRepositories[namedTypeString(recv.Type())] {
		return false
	}
	return graph.writesTransitively(node, node.fn.Pkg(), memo, map[*writeNode]bool{})
}

func (graph *writeGraph) writesTransitively(node *writeNode, pkg *types.Package, memo, seen map[*writeNode]bool) bool {
	if written, ok := memo[node]; ok {
		return written
	}
	if seen[node] {
		return false
	}
	seen[node] = true
	written := node.gormWrit
	for next := range node.edges {
		if written {
			break
		}
		if next.fn == nil || next.fn.Pkg() == pkg {
			written = graph.writesTransitively(next, pkg, memo, seen)
		}
	}
	memo[node] = written
	return written
}

type writeReach struct {
	unchecked map[string]bool // "caller -> write" reached outside every guard
	reached   map[string]bool // every declared function reached from a handler
}

func (graph *writeGraph) reachFromHandlers() writeReach {
	memo := map[*writeNode]bool{}
	reach := writeReach{unchecked: map[string]bool{}, reached: map[string]bool{}}
	seen := map[*writeNode]bool{}
	queue := append([]*writeNode(nil), graph.handlers...)
	for _, handler := range graph.handlers {
		seen[handler] = true
	}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		reach.reached[node.name] = true
		for next := range node.edges {
			if graph.isOwnerScopedWrite(next, memo) {
				reach.unchecked[shortWriteName(node.name+" -> "+next.name)] = true
				continue
			}
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return reach
}

// writesOnlyUnderGuard: from start, every owner-scoped write is reached
// through a guarded literal, and at least one is.
func (graph *writeGraph) writesOnlyUnderGuard(start *writeNode) (guarded, unguarded []string) {
	memo := map[*writeNode]bool{}
	type state struct {
		node    *writeNode
		guarded bool
	}
	seen := map[state]bool{{start, false}: true}
	queue := []state{{start, false}}
	guardedSet, unguardedSet := map[string]bool{}, map[string]bool{}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		visit := func(next *writeNode, guarded bool) {
			if graph.isOwnerScopedWrite(next, memo) {
				if guarded {
					guardedSet[next.name] = true
				} else {
					unguardedSet[shortWriteName(current.node.name+" -> "+next.name)] = true
				}
				return
			}
			if s := (state{next, guarded}); !seen[s] {
				seen[s] = true
				queue = append(queue, s)
			}
		}
		for next := range current.node.edges {
			visit(next, current.guarded)
		}
		for next := range current.node.guarded {
			visit(next, true)
		}
	}
	return sortedWriteNames(guardedSet), sortedWriteNames(unguardedSet)
}

func sortedWriteNames(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func shortWriteName(name string) string {
	return strings.ReplaceAll(name, modulePath+"/internal/", "")
}

// TestEveryOwnerScopedWriteFromAHandlerRunsUnderTheOwnerSessionCheck is the
// class barrier for writes outliving clear-data.
func TestEveryOwnerScopedWriteFromAHandlerRunsUnderTheOwnerSessionCheck(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	graph := loadWriteGraph(t)
	if len(graph.handlers) == 0 {
		t.Fatal("found no *api.Handler method; the walk has no root")
	}
	for name := range ownerSessionGuards {
		if !graph.hasDecl(name) {
			t.Fatalf("guard %s is declared nowhere in the tree; the barrier would treat nothing as checked", shortWriteName(name))
		}
	}
	for _, site := range graph.guardArgSite {
		t.Errorf("a guard parameter receives something other than a guard: %s", shortWriteName(site))
	}

	reach := graph.reachFromHandlers()
	for _, name := range ownerSessionAntiVacuity {
		if !reach.reached[name] {
			t.Fatalf("%s is no longer reached from any handler; the walk lost the write paths it exists to judge", shortWriteName(name))
		}
		start := graph.declByName(name)
		guarded, unguarded := graph.writesOnlyUnderGuard(start)
		if len(guarded) == 0 {
			t.Fatalf("%s reaches no owner-scoped write under a guard; the sink or guard recognition is broken", shortWriteName(name))
		}
		if len(unguarded) > 0 {
			t.Errorf("%s reaches owner-scoped writes outside the guard:\n  %s", shortWriteName(name), strings.Join(unguarded, "\n  "))
		}
	}

	var findings []string
	for edge := range reach.unchecked {
		if ownerSessionUncheckedWrites[edge] == "" {
			findings = append(findings, edge)
		}
	}
	sort.Strings(findings)
	if len(findings) > 0 {
		t.Errorf("owner-scoped writes a handler reaches outside the owner-session check (run them under withinOwnerSessionTransaction, or allowlist the edge with a reason):\n  %s", strings.Join(findings, "\n  "))
	}
	for edge := range ownerSessionUncheckedWrites {
		if !reach.unchecked[edge] {
			t.Errorf("allowlisted edge %q is no longer reached; drop it", edge)
		}
	}
}

func (graph *writeGraph) hasDecl(name string) bool {
	return graph.declByName(name) != nil
}

func (graph *writeGraph) declByName(name string) *writeNode {
	for fn, node := range graph.decls {
		if fn.FullName() == name {
			return node
		}
	}
	return nil
}
