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
// rather than the base repository. Under a transaction-handle guard that is a
// lock wait, not a write outliving the wipe, and refuseBaseWriteInOwnerTx plus
// the tx-bound services cover it at run time. Under a fenced guard (the
// writer UnderOwnerSession binds) a base-repository write would be unchecked:
// the run-time tests that assert the base store stays unwritten carry that
// (TestCycleDayReminderWritesRunOnTheBoundStore, the bootstrap binding test).
//
// Anti-vacuity is by name, never by count: the day upsert and the import must
// be reachable from a handler and must reach a write only through a guard.

// ownerScopedWriteRepositories are the repositories whose writes touch rows
// clear-data erases or resets: daily_logs, symptom_types, cycle_day_reminders
// (a label may name a medication), and the users row. Every users write
// counts, because which columns a method writes is not visible to this walk; a
// write of a column clear-data keeps is allowlisted with that reason.
var ownerScopedWriteRepositories = map[string]bool{
	modulePath + "/internal/db.DailyLogRepository":         true,
	modulePath + "/internal/db.SymptomRepository":          true,
	modulePath + "/internal/db.UserRepository":             true,
	modulePath + "/internal/db.CycleDayReminderRepository": true,
}

// ownerScopedUserColumnWrites are writes outside those repositories that count
// as owner-scoped writes too. Empty: UserRepository is covered whole above.
var ownerScopedUserColumnWrites = map[string]bool{}

// ownerSessionGuards run their func-typed argument under the owner-session
// check. The forwarding methods fall back to an unchecked call only when no
// transaction runner is configured, which bootstrap.BuildDependencies never
// leaves unset; the value says so per entry.
var ownerSessionGuards = map[string]string{
	modulePath + "/internal/services.withinOwnerSessionTransaction":                "the check itself",
	"(*" + modulePath + "/internal/services.DayService).withinTransaction":         "forwards to withinOwnerSessionTransaction; bootstrap always sets runInTx",
	"(*" + modulePath + "/internal/services.ImportService).withinTransaction":      "forwards to withinOwnerSessionTransaction; bootstrap always sets runInTx",
	"(*" + modulePath + "/internal/services.SymptomService).withinOwnerSession":    "forwards to withinOwnerSessionTransaction; bootstrap binds BindOwnerSessionTx",
	"(*" + modulePath + "/internal/services.SettingsService).withinOwnerSession":   "forwards to withinOwnerSessionTransaction; bootstrap binds BindOwnerSessionTx",
	"(*" + modulePath + "/internal/services.OnboardingService).withinOwnerSession": "forwards to withinOwnerSessionTransaction; bootstrap binds BindOwnerSessionTx",
	// The fenced saves check inside the fence's own transaction instead
	// (db.UserRepository.UnderOwnerSession): the fence takes its writer lock
	// before that transaction, so an owner-row lock around it would invert the
	// order clear-data takes the two in.
	"(*" + modulePath + "/internal/services.CalendarFeedSettingsService).withinOwnerSession": "hands fn the writer UnderOwnerSession binds; bootstrap binds BindOwnerSession",
	"(*" + modulePath + "/internal/services.WebhookSettingsService).withinOwnerSession":      "hands fn the writer UnderOwnerSession binds; bootstrap binds BindOwnerSession",
	"(*" + modulePath + "/internal/services.CycleDayReminderService).withinOwnerSession":     "hands fn the store UnderOwnerSession binds; bootstrap binds BindOwnerSession",
}

// ownerSessionGuardParams are func-typed parameters a function only ever
// receives a guard for (checked at every call site by the barrier).
var ownerSessionGuardParams = map[string]string{
	modulePath + "/internal/services.refreshLutealPhaseUnderOwnerSession": "within",
}

const (
	servicesPkg = modulePath + "/internal/services"
	dbPkg       = modulePath + "/internal/db"
)

// ownerSessionCheckBodies pins what each guard, and each helper a guard
// delegates to, must itself call, down to the locked read of the owner row.
// Recognising a guard by name alone passed a guard gutted to a bare call of fn;
// with the pins that guard turns this barrier red. Every guard has an entry.
var ownerSessionCheckBodies = map[string][]string{
	servicesPkg + ".withinOwnerSessionTransaction":                {"(" + servicesPkg + ".ownerSessionVersionLocker).RequireOwnerSessionVersionForUpdate"},
	"(*" + servicesPkg + ".DayService).withinTransaction":         {servicesPkg + ".withinOwnerSessionTransaction", servicesPkg + ".refuseUnboundOwnerSession"},
	"(*" + servicesPkg + ".ImportService).withinTransaction":      {servicesPkg + ".withinOwnerSessionTransaction", servicesPkg + ".refuseUnboundOwnerSession"},
	"(*" + servicesPkg + ".OnboardingService).withinOwnerSession": {servicesPkg + ".withinOwnerSessionTransaction", servicesPkg + ".refuseUnboundOwnerSession"},
	"(*" + servicesPkg + ".SymptomService).withinOwnerSession":    {servicesPkg + ".withinOwnerSessionTransaction", servicesPkg + ".refuseUnboundOwnerSession"},
	"(*" + servicesPkg + ".SettingsService).withinOwnerSession":   {servicesPkg + ".withinOwnerSessionTransaction", servicesPkg + ".refuseUnboundOwnerSession"},

	"(*" + servicesPkg + ".CalendarFeedSettingsService).withinOwnerSession":   {servicesPkg + ".withinFencedOwnerSession"},
	"(*" + servicesPkg + ".WebhookSettingsService).withinOwnerSession":        {servicesPkg + ".withinFencedOwnerSession"},
	"(*" + servicesPkg + ".CycleDayReminderService).withinOwnerSession":       {servicesPkg + ".withinFencedOwnerSession"},
	servicesPkg + ".withinFencedOwnerSession":                                 {servicesPkg + ".ownerSessionVersionFor", servicesPkg + ".refuseUnboundOwnerSession"},
	"(*" + dbPkg + ".UserRepository).advanceCalendarFeedFence":                {"(*" + dbPkg + ".UserRepository).checkedWrite"},
	"(*" + dbPkg + ".UserRepository).advanceCalendarFeedFenceOrRefuse":        {"(*" + dbPkg + ".UserRepository).checkedWrite"},
	"(*" + dbPkg + ".UserRepository).advanceCalendarFeedFenceBestEffort":      {"(*" + dbPkg + ".UserRepository).checkedWrite"},
	"(*" + dbPkg + ".UserRepository).checkedWrite":                            {"(*" + dbPkg + ".ownerSessionBinding).require"},
	"(*" + dbPkg + ".CycleDayReminderRepository).Create":                      {"(*" + dbPkg + ".CycleDayReminderRepository).requireOwnerSession"},
	"(*" + dbPkg + ".CycleDayReminderRepository).UpdateReportingLabelCleared": {"(*" + dbPkg + ".CycleDayReminderRepository).requireOwnerSession"},
	"(*" + dbPkg + ".CycleDayReminderRepository).requireOwnerSession":         {"(*" + dbPkg + ".ownerSessionBinding).require"},
	"(*" + dbPkg + ".ownerSessionBinding).require":                            {dbPkg + ".requireOwnerSessionVersionForUpdate"},
	"(*" + dbPkg + ".DailyLogRepository).RequireOwnerSessionVersionForUpdate": {dbPkg + ".requireOwnerSessionVersionForUpdate"},
	// The load-bearing site: the owner row read under a write lock.
	ownerSessionLoadBearingCheck: {"(*gorm.io/gorm.DB).Clauses", "(*gorm.io/gorm.DB).First"},
}

// ownerSessionLoadBearingCheck is where every guard's chain ends. Anti-vacuity:
// the pins must reach it, or they pin forwarding and nothing that refuses.
const ownerSessionLoadBearingCheck = dbPkg + ".requireOwnerSessionVersionForUpdate"

// ownerSessionFencedHops are the edges the pins cannot see: a call through
// the func value bootstrap binds. withinFencedOwnerSession hands fn what bind
// yields, the repository UnderOwnerSession bound, whose fenced writes run the
// check; bootstrap's TestBuildDependenciesBindsTheEgressAndOnboardingWritesToTheOwnerSession
// pins the binding at run time.
var ownerSessionFencedHops = map[string][]string{
	servicesPkg + ".withinFencedOwnerSession": {
		"(*" + dbPkg + ".UserRepository).advanceCalendarFeedFence",
		"(*" + dbPkg + ".UserRepository).advanceCalendarFeedFenceOrRefuse",
		"(*" + dbPkg + ".CycleDayReminderRepository).Create",
		"(*" + dbPkg + ".CycleDayReminderRepository).UpdateReportingLabelCleared",
	},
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
	"(*services.TOTPService).DisableTOTP -> (*db.UserRepository).DisableTOTPConsumingRecoveryCodeAndRevokeSessions":              "second-factor write spending the recovery code, compare-and-set on auth_session_version; clear-data keeps both",
	"(*services.TOTPService).SpendRecoveryCodeForForcedReset -> (*db.UserRepository).ConsumeRecoveryCodeAndRevokeSessions":       "spends the recovery code answering a second-factor challenge (the operator-forced reset's, or the SSO local-password setup start's), compare-and-set on auth_session_version; clear-data keeps it",
	"(*services.AuthService).RevokeAuthSessions -> (*db.UserRepository).BumpAuthSessionVersion":                                  "a revocation: after the wipe it only revokes further",
	"(*services.AuthService).ClaimRecoveryCodeReveal -> (*db.UserRepository).ClaimRecoveryCodeReveal":                            "one-time reveal claim of the recovery code, which clear-data keeps",
	// The signed-in-devices registry (WEB-647) holds no data clear-data erases.
	"(*services.AuthService).RevokeOtherAuthSessions -> (*db.UserRepository).RevokeOtherAuthSessions":   "ends the other devices by compare-and-set on auth_session_version, which also checks the requester's own registry row",
	"(*services.AuthService).RevokeAuthSession -> (*db.UserRepository).RevokeAuthSession":               "ends one device; checks the requester's version and registry row itself under the owner row lock (TestEndingADeviceRefusesARequesterSignedOutMeanwhile)",
	"(*services.AuthService).RevokePriorAuthSession -> (*db.UserRepository).RevokePriorAuthSession":     "sign-in hygiene: only ends the browser's previous session",
	"(*services.AuthService).RegisterIssuedAuthSession -> (*db.UserRepository).RegisterAuthSession":     "the row of a session being issued; the version check refuses that session once revoked",
	"(*services.AuthService).checkAuthSessionRegistry -> (*db.UserRepository).ResolveAuthSessionRecord": "the per-device check itself: registers a pre-registry cookie, moves last_seen_at, and ends a session past its idle limit",
	// Sign-in and sign-up: no owner session exists yet, and the columns are
	// credentials clear-data keeps or a new account's row.
	"(*services.AuthService).rehashPasswordIfStale -> (*db.UserRepository).UpgradePasswordHashCAS":                                         "sign-in hash upgrade, compare-and-set on the hash; clear-data keeps the password",
	"(*services.AuthService).ResetPasswordAndRotateRecoveryCodeCAS -> (*db.UserRepository).UpdatePasswordRecoveryCodeAndRevokeSessionsCAS": "pre-session reset, compare-and-set; clear-data keeps credentials",
	"(*services.AuthService).ResetPasswordKeepRecoveryCodeCAS -> (*db.UserRepository).UpdatePasswordKeepRecoveryCodeAndRevokeSessionsCAS":  "pre-session forced reset of a two-factor account, compare-and-set; clear-data keeps credentials",
	"(*services.TOTPService).ValidateCode -> (*db.UserRepository).ClaimTOTPStep":                                                           "sign-in replay guard; clear-data keeps TOTP state",
	"(*services.RegistrationService).createAccount -> (*db.UserRepository).CreateUserWithSymptoms":                                         "sign-up and first OIDC sign-in create a new account; no wipe can precede it",
	"(*services.RegistrationService).createAccount -> (*db.UserRepository).CreateFirstUserWithSymptoms":                                    "first-owner sign-up creates the only account; no wipe can precede it",
	"(*services.RegistrationService).createAccount -> (*db.UserRepository).CreateUserWithSymptomsAndPickup":                                "web sign-up creates a new account and its pickup; no wipe can precede it",
	// Columns clear-data deliberately keeps.
	"(*services.SettingsService).UpdateDisplayName -> (*db.UserRepository).UpdateDisplayName":                      "clear-data keeps the display name",
	"(*services.SettingsService).SaveShownDisplayName -> (*db.UserRepository).ReplaceDisplayName":                  "clear-data keeps the display name",
	"(*services.SettingsService).SaveShownInterfaceLanguage -> (*db.UserRepository).ReplaceInterfaceLanguage":      "clear-data keeps interface_language (TestClearAllDataPreservesInterfaceLanguage)",
	"(*services.SettingsService).SaveInterfaceLanguage -> (*db.UserRepository).UpdateInterfaceLanguage":            "clear-data keeps interface_language (TestClearAllDataPreservesInterfaceLanguage)",
	"(*services.CalendarFeedService).markPolled -> (*db.UserRepository).MarkCalendarFeedPolled":                    "token-authenticated feed poll, no owner session; poll bookkeeping only",
	"(*services.CalendarFeedService).backfillVerifierMAC -> (*db.UserRepository).BackfillCalendarFeedVerifierMAC":  "token-authenticated feed poll, no owner session; verifier bookkeeping only",
	"(*services.CalendarFeedSettingsService).ClaimFeedReveal -> (*db.UserRepository).ClaimCalendarFeedReveal":      "one-time reveal claim; it arms nothing",
	"(*services.CalendarFeedSettingsService).RevokeFeedToken -> (*db.UserRepository).ClearCalendarFeedToken":       "a revocation: after the wipe it only clears again",
	"(*services.WebhookSettingsService).RemoveWebhookDestination -> (*db.UserRepository).RemoveWebhookDestination": "a removal: after the wipe it only clears again",
	"(*services.CycleDayReminderService).Delete -> (*db.CycleDayReminderRepository).Delete":                        "a removal: after the wipe it only removes again",
}

// ownerSessionAntiVacuity are reached from a handler and write only under a
// guard; a sweep that stopped seeing them measures nothing.
var ownerSessionAntiVacuity = []string{
	"(*" + modulePath + "/internal/services.DayService).UpsertDayEntryWithAutoFillAt",
	"(*" + modulePath + "/internal/services.ImportService).ImportJSON",
	"(*" + modulePath + "/internal/services.CalendarFeedSettingsService).GenerateFeedToken",
	"(*" + modulePath + "/internal/services.WebhookSettingsService).SaveWebhookSettingsFromForm",
	"(*" + modulePath + "/internal/services.OnboardingService).SaveStep1",
	"(*" + modulePath + "/internal/services.OnboardingService).CompleteOnboardingForUser",
	"(*" + modulePath + "/internal/services.CycleDayReminderService).Create",
	"(*" + modulePath + "/internal/services.CycleDayReminderService).Update",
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
	fun := call.Fun
	// An explicit instantiation, f[T](...), names f.
	switch index := fun.(type) {
	case *ast.IndexExpr:
		fun = index.X
	case *ast.IndexListExpr:
		fun = index.X
	}
	switch fun := fun.(type) {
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
	assertOwnerSessionGuardBodies(t, graph)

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

// assertOwnerSessionGuardBodies: every guard is pinned, every pinned body still
// makes its calls, and every guard's pinned chain ends at the locked check.
func assertOwnerSessionGuardBodies(t *testing.T, graph *writeGraph) {
	t.Helper()
	for name := range ownerSessionGuards {
		if _, pinned := ownerSessionCheckBodies[name]; !pinned {
			t.Errorf("guard %s has no body pin in ownerSessionCheckBodies; a gutted body would pass on its name", shortWriteName(name))
		}
	}
	for name, required := range ownerSessionCheckBodies {
		calls, ok := graph.callsIn(name)
		if !ok {
			t.Errorf("pinned %s is declared nowhere in the tree", shortWriteName(name))
			continue
		}
		for _, callee := range required {
			if calls[callee] == nil {
				t.Errorf("%s no longer calls %s; it would vouch for writes nothing checks", shortWriteName(name), shortWriteName(callee))
			}
		}
	}
	for name := range ownerSessionGuards {
		if !graph.pinsReachLoadBearingCheck(name, map[string]bool{}) {
			t.Errorf("the pins from guard %s never reach %s; they pin forwarding, not the check", shortWriteName(name), shortWriteName(ownerSessionLoadBearingCheck))
		}
	}
	for name, required := range ownerSessionCheckBodies {
		if name == ownerSessionLoadBearingCheck {
			continue // its pins are the locked read's own builder calls
		}
		if node := graph.declByName(name); node != nil {
			for _, finding := range pinnedChecksGateTheWrite(name, node, required) {
				t.Errorf("%s: %s", shortWriteName(name), finding)
			}
		}
	}
	for key := range ownerSessionUngatedBranches {
		guard, call, _ := strings.Cut(key, " ")
		if node := graph.declByName(guard); node == nil || !bodyCalls(node, call) {
			t.Errorf("ungated branch %q is no longer in its guard; drop it", key)
		}
	}
}

// bodyCalls reports a call spelled call in node's body.
func bodyCalls(node *writeNode, call string) bool {
	hit := false
	ast.Inspect(node.body, func(n ast.Node) bool {
		if expr, ok := n.(*ast.CallExpr); ok && types.ExprString(expr) == call {
			hit = true
		}
		return !hit
	})
	return hit
}

// ownerSessionGatedWrites are the gorm calls a pinned check must precede.
var ownerSessionGatedWrites = map[string]bool{
	"(*gorm.io/gorm.DB).Create":          true,
	"(*gorm.io/gorm.DB).CreateInBatches": true,
	"(*gorm.io/gorm.DB).FirstOrCreate":   true,
	"(*gorm.io/gorm.DB).Save":            true,
	"(*gorm.io/gorm.DB).Update":          true,
	"(*gorm.io/gorm.DB).Updates":         true,
	"(*gorm.io/gorm.DB).UpdateColumn":    true,
	"(*gorm.io/gorm.DB).UpdateColumns":   true,
	"(*gorm.io/gorm.DB).Delete":          true,
	"(*gorm.io/gorm.DB).Exec":            true,
}

// ownerSessionUngatedBranches are writes a guard runs with no check of its own,
// keyed by guard and call, with the reason.
var ownerSessionUngatedBranches = map[string]string{
	"(*" + servicesPkg + ".SymptomService).withinOwnerSession fn(service)":    "inCheckedTx: OnCheckedTransaction's caller already holds the checked transaction",
	"(*" + servicesPkg + ".SettingsService).withinOwnerSession fn(service)":   "inCheckedTx: the service withinOwnerSession built inside its checked transaction",
	"(*" + servicesPkg + ".OnboardingService).withinOwnerSession fn(service)": "inCheckedTx: the service withinOwnerSession built inside its checked transaction",
}

// pinnedCheck is one pinned call and the block its statement sits in.
type pinnedCheck struct {
	call  *ast.CallExpr
	block ast.Node
}

// pinnedChecksGateTheWrite: a pinned call whose error is neither returned nor
// tested with a returning branch refuses nothing, and a write — a call of the
// body's func-typed parameter, or a gorm write — must follow a pinned call
// whose block encloses it: a check moved below its write, or into a sibling
// branch, is caught. Allowlisted exceptions: ownerSessionUngatedBranches.
func pinnedChecksGateTheWrite(guard string, node *writeNode, required []string) []string {
	pinned := map[string]bool{}
	for _, name := range required {
		pinned[name] = true
	}
	funcParams := map[types.Object]bool{}
	if node.fn != nil {
		params := node.fn.Type().(*types.Signature).Params()
		for i := range params.Len() {
			if _, ok := params.At(i).Type().Underlying().(*types.Signature); ok {
				funcParams[params.At(i)] = true
			}
		}
	}

	var findings []string
	var stack []ast.Node
	var checks []pinnedCheck
	var writes []*ast.CallExpr
	writeAncestors := map[*ast.CallExpr]map[ast.Node]bool{}
	ast.Inspect(node.body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if call, ok := n.(*ast.CallExpr); ok {
			name := ""
			if fn, ok := writeCalleeObject(node.info, call).(*types.Func); ok {
				name = fn.Origin().FullName()
			}
			isWrite := false
			switch {
			case pinned[name]:
				checks = append(checks, pinnedCheck{call: call, block: innermostBlock(stack)})
				if dropped := droppedCheckError(node, stack, call); dropped != "" {
					findings = append(findings, fmt.Sprintf("the result of %s is %s; a check whose refusal is not returned refuses nothing", shortWriteName(name), dropped))
				}
			case ownerSessionGatedWrites[name]:
				isWrite = true
			default:
				// A parameter handed a literal is a runner (runInTx): the literal's
				// own calls are the writes, and the walk judges them there.
				ident, ok := call.Fun.(*ast.Ident)
				isWrite = ok && funcParams[node.info.Uses[ident]] && !takesFuncLit(call)
			}
			if isWrite {
				writes = append(writes, call)
				ancestors := map[ast.Node]bool{}
				for _, ancestor := range stack {
					ancestors[ancestor] = true
				}
				writeAncestors[call] = ancestors
			}
		}
		stack = append(stack, n)
		return true
	})
	for _, write := range writes {
		if ownerSessionUngatedBranches[guard+" "+types.ExprString(write)] != "" {
			continue
		}
		gated := false
		for _, check := range checks {
			if check.call.Pos() < write.Pos() && writeAncestors[write][check.block] {
				gated = true
				break
			}
		}
		if !gated {
			findings = append(findings, fmt.Sprintf("the write %s is not preceded by a pinned check in a block enclosing it", types.ExprString(write)))
		}
	}
	return findings
}

// innermostBlock is the nearest block statement on stack.
func innermostBlock(stack []ast.Node) ast.Node {
	for i := len(stack) - 1; i >= 0; i-- {
		if block, ok := stack[i].(*ast.BlockStmt); ok {
			return block
		}
	}
	return nil
}

func takesFuncLit(call *ast.CallExpr) bool {
	for _, arg := range call.Args {
		if _, ok := arg.(*ast.FuncLit); ok {
			return true
		}
	}
	return false
}

// droppedCheckError names how an error-returning check's result escapes being
// a refusal, or "" when it is returned directly, or tested in an if whose body
// returns — the comparison itself, or a name it is bound to.
func droppedCheckError(node *writeNode, stack []ast.Node, call *ast.CallExpr) string {
	if !returnsError(node.info, call) || len(stack) == 0 {
		return ""
	}
	switch parent := stack[len(stack)-1].(type) {
	case *ast.ReturnStmt:
		return ""
	case *ast.BinaryExpr:
		if len(stack) > 1 {
			if ifStmt, ok := stack[len(stack)-2].(*ast.IfStmt); ok && ifStmt.Cond == parent && bodyReturns(ifStmt.Body) {
				return ""
			}
		}
		return "compared without a returning branch"
	case *ast.AssignStmt:
		last, ok := parent.Lhs[len(parent.Lhs)-1].(*ast.Ident)
		if !ok || last.Name == "_" {
			return "assigned to _"
		}
		object := node.info.Defs[last]
		if object == nil {
			object = node.info.Uses[last]
		}
		if errorTestedAndReturned(node, object) {
			return ""
		}
		return "bound to " + last.Name + " and never tested with a returning branch"
	}
	return "neither returned nor tested"
}

// returnsError reports whether call's last result is an error.
func returnsError(info *types.Info, call *ast.CallExpr) bool {
	typ := info.TypeOf(call)
	if tuple, ok := typ.(*types.Tuple); ok {
		if tuple.Len() == 0 {
			return false
		}
		typ = tuple.At(tuple.Len() - 1).Type()
	}
	return typ != nil && types.Identical(typ, types.Universe.Lookup("error").Type())
}

// errorTestedAndReturned: object is returned, or read in the condition of an
// if whose body returns.
func errorTestedAndReturned(node *writeNode, object types.Object) bool {
	if object == nil {
		return false
	}
	found := false
	ast.Inspect(node.body, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.ReturnStmt:
			for _, result := range stmt.Results {
				if ident, ok := result.(*ast.Ident); ok && node.info.Uses[ident] == object {
					found = true
				}
			}
		case *ast.IfStmt:
			if stmt.Cond != nil && mentions(node.info, stmt.Cond, object) && bodyReturns(stmt.Body) {
				found = true
			}
		}
		return !found
	})
	return found
}

func mentions(info *types.Info, expr ast.Expr, object types.Object) bool {
	hit := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if ident, ok := n.(*ast.Ident); ok && info.Uses[ident] == object {
			hit = true
		}
		return !hit
	})
	return hit
}

// bodyReturns reports a return statement in block outside nested literals.
func bodyReturns(block *ast.BlockStmt) bool {
	hit := false
	ast.Inspect(block, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			hit = true
		}
		return !hit
	})
	return hit
}

// callsIn is every function name's body calls, keyed by full name.
func (graph *writeGraph) callsIn(name string) (map[string]*types.Func, bool) {
	node := graph.declByName(name)
	if node == nil {
		return nil, false
	}
	calls := map[string]*types.Func{}
	ast.Inspect(node.body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if fn, ok := writeCalleeObject(node.info, call).(*types.Func); ok {
				calls[fn.Origin().FullName()] = fn
			}
		}
		return true
	})
	return calls, true
}

// pinsReachLoadBearingCheck follows name's pinned callees, an interface method
// to every module implementation of it, to ownerSessionLoadBearingCheck.
func (graph *writeGraph) pinsReachLoadBearingCheck(name string, seen map[string]bool) bool {
	if name == ownerSessionLoadBearingCheck {
		return true
	}
	if seen[name] {
		return false
	}
	seen[name] = true
	calls, _ := graph.callsIn(name)
	if hops := ownerSessionFencedHops[name]; len(hops) > 0 {
		// Every repository a fenced guard may be handed must end at the check.
		for _, hop := range hops {
			if !graph.pinsReachLoadBearingCheck(hop, map[string]bool{name: true}) {
				return false
			}
		}
		return true
	}
	for _, callee := range ownerSessionCheckBodies[name] {
		next := []string{callee}
		if _, pinned := ownerSessionCheckBodies[callee]; !pinned && calls[callee] != nil {
			next = next[:0]
			for _, impl := range graph.targets(calls[callee]) {
				next = append(next, impl.name)
			}
		}
		for _, candidate := range next {
			if graph.pinsReachLoadBearingCheck(candidate, seen) {
				return true
			}
		}
	}
	return false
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
