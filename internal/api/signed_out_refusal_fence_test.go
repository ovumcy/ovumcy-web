package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// signedOutRefusalFenceCallers is every function that answers a signed-out
// refusal through respondSignedOutRefusal, mapped to the regression that sends
// it a script's fetch (Accept */*) and requires the mapped envelope back, never
// a 303 to /login. respondSignedOutRefusal is the load-bearing site: the fence
// lives there, so a caller added without a fetch case still gets the 401, and
// this list makes the new caller name its regression.
var signedOutRefusalFenceCallers = map[string]string{
	"respondMappedError":            "TestStaleSessionSymptomCreateAnswersSignedOutOnEveryTransport/fetch*",
	"ChangePassword":                "TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach/password change (fetch), TestSettingsPostureReissueFailureAnswersSignedOut/password change (fetch)",
	"RegenerateRecoveryCode":        "TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach/recovery code regeneration (fetch)",
	"VerifyTOTP2FAEnrollment":       "TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach/TOTP enrollment (fetch), TestSettingsPostureReissueFailureAnswersSignedOut/TOTP enrollment (fetch)",
	"DisableTOTP2FA":                "TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach/TOTP disable (fetch), TestSettingsPostureReissueFailureAnswersSignedOut/TOTP disable (fetch)",
	"StartLocalPasswordSetupReauth": "TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach/local password setup start by recovery code (fetch)/sign-out everywhere before the write",
	"ClearAllData":                  "TestSettingsRevokingWritesRefuseASessionARevocationCommittedMidwayWouldNotReach/clear data (fetch)",
	"DeleteAccount":                 "TestDeleteAccountRefusesASessionARevocationCommittedMidwayWouldNotReach/fetch",
	"ConfirmOIDCIdentityLink":       "TestSettingsIdentityChangesRefuseASessionARevocationCommittedMidwayWouldNotReach/link (fetch)*",
	"UnlinkOIDCIdentity":            "TestSettingsIdentityChangesRefuseASessionARevocationCommittedMidwayWouldNotReach/unlink (fetch)*",
	"revokeSessionsWithPassword":    "TestSettingsSignOutAllOtherDevicesReissueFailureAnswersSignedOut/fetch",
	"AuthRequired":                  "TestALateSignOutWithAReplacedCookieIsNotPassedOverInSilence (the POST /logout with Accept */*)",
}

// signedOutRedirectDirectCallers may call redirectSignedOutRefusal past the
// fence, each because no script's fetch reaches that call.
var signedOutRedirectDirectCallers = map[string]string{
	"respondSignedOutRefusal":          "the fence itself",
	"apiError":                         "only under plainPageFormBackPath, which admits a text/html form alone",
	"AuthRequired":                     "an /api request reaches it only as a text/html plain form; any other path is a page navigation",
	"completeErasureStepupReauth":      "a navigation back from the identity provider",
	"completeLocalPasswordSetupReauth": "a navigation back from the identity provider",
	"completeSessionRevokeStepup":      "a navigation back from the identity provider",
}

// TestEverySignedOutRefusalCallerKeepsAFetchOnTheEnvelope pins who answers a
// signed-out refusal, read from the package source: every caller of the fence
// names its fetch regression, and the unfenced redirect has no caller a script
// can reach.
func TestEverySignedOutRefusalCallerKeepsAFetchOnTheEnvelope(t *testing.T) {
	t.Parallel()

	fenced, direct := signedOutRefusalCallSites(t)
	assertCallerSetMatches(t, "respondSignedOutRefusal", fenced, signedOutRefusalFenceCallers)
	assertCallerSetMatches(t, "redirectSignedOutRefusal", direct, signedOutRedirectDirectCallers)
}

func assertCallerSetMatches(t *testing.T, callee string, found map[string]bool, pinned map[string]string) {
	t.Helper()
	for name := range found {
		if _, ok := pinned[name]; !ok {
			t.Errorf("%s calls %s but is not pinned: name the regression that sends it a fetch (Accept */*)", name, callee)
		}
	}
	for name := range pinned {
		if !found[name] {
			t.Errorf("%s is pinned as a caller of %s but no longer calls it", name, callee)
		}
	}
}

// signedOutRefusalCallSites returns the functions in this package's non-test
// sources that call respondSignedOutRefusal and redirectSignedOutRefusal.
func signedOutRefusalCallSites(t *testing.T) (map[string]bool, map[string]bool) {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob package sources: %v", err)
	}
	sort.Strings(paths)
	fenced, direct := map[string]bool{}, map[string]bool{}
	scanned := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, source, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		scanned++
		for _, declaration := range parsed.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch selector.Sel.Name {
				case "respondSignedOutRefusal":
					fenced[function.Name.Name] = true
				case "redirectSignedOutRefusal":
					direct[function.Name.Name] = true
				}
				return true
			})
		}
	}
	if scanned == 0 || len(fenced) == 0 || len(direct) == 0 {
		t.Fatalf("scanned %d sources, found %d fenced and %d direct callers: the scan read nothing", scanned, len(fenced), len(direct))
	}
	return fenced, direct
}
