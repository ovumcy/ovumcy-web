package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// withOIDCBinder appends the binder cookie response set to a Cookie header
// carrying an OIDC flow cookie forward, as the browser that started the flow
// would send it.
func withOIDCBinder(t *testing.T, response *http.Response, header string) string {
	t.Helper()

	binder := responseCookie(response.Cookies(), secureWireName(t, oidcBinderCookieName))
	if binder == nil || strings.TrimSpace(binder.Value) == "" {
		t.Fatal("expected the response that minted an OIDC flow cookie to set the binder cookie")
	}
	return header + "; " + binder.Name + "=" + binder.Value
}

// sweepBinders holds, per sweep handler, the binder its first OIDC mint set, so
// the sealed-cookie sweeps present every flow cookie from the one browser that
// minted it.
var sweepBinders sync.Map

func rememberSweepBinder(handler *Handler, response *http.Response) {
	binder := responseCookie(response.Cookies(), handler.cookieName(oidcBinderCookieSpec))
	if binder != nil && strings.TrimSpace(binder.Value) != "" {
		sweepBinders.LoadOrStore(handler, binder.Value)
	}
}

// withSweepBinder adds the handler's binder to cookies unless they already
// carry a value under that name (the binder's own probe presents its own).
func withSweepBinder(handler *Handler, cookies map[string]string) map[string]string {
	value, ok := sweepBinders.Load(handler)
	if !ok {
		return cookies
	}
	merged := map[string]string{handler.cookieName(oidcBinderCookieSpec): value.(string)}
	for name, cookieValue := range cookies {
		merged[name] = cookieValue
	}
	return merged
}

// TestOIDCCallbackRefusesAStateCookiePlantedFromAnotherBrowser is the WEB-581
// regression. `__Secure-` lets a sibling subdomain plant the narrow-path state
// cookie, so an attacker who starts a sign-in in its own browser can carry that
// sealed state, plus the code and state its provider returned, into the victim's
// callback. Without the binder this signs the victim into the attacker's account.
func TestOIDCCallbackRefusesAStateCookiePlantedFromAnotherBrowser(t *testing.T) {
	t.Parallel()

	for _, victimHasBinder := range []bool{false, true} {
		name := "victim without a binder"
		if victimHasBinder {
			name = "victim with its own binder"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stub := newStubOIDCWorkflowService(true)
			stub.authURL = "https://id.example.com/authorize"
			app, _ := newOnboardingTestAppWithOptions(t, onboardingTestAppOptions{
				cookieSecure: true,
				oidcService:  stub,
			})

			victimCookies := ""
			if victimHasBinder {
				victimStart := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
				defer func() { _ = victimStart.Body.Close() }()
				victimBinder := responseCookie(victimStart.Cookies(), secureWireName(t, oidcBinderCookieName))
				if victimBinder == nil {
					t.Fatal("expected the victim's start to set a binder cookie")
				}
				victimCookies = "; " + victimBinder.Name + "=" + victimBinder.Value
			}

			attackerStart := mustAppResponse(t, app, httptest.NewRequest(http.MethodGet, "/auth/oidc/start", nil))
			defer func() { _ = attackerStart.Body.Close() }()
			attackerState := responseCookie(attackerStart.Cookies(), secureWireName(t, oidcStateCookieName))
			if attackerState == nil {
				t.Fatal("expected the attacker's start to set a state cookie")
			}

			callback := httptest.NewRequest(http.MethodPost, security.OIDCCallbackPath, strings.NewReader(url.Values{
				"state": {stub.lastStartState},
				"code":  {"attacker-code"},
			}.Encode()))
			callback.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			callback.Header.Set(headerSecFetchSite, secFetchSiteCrossSite)
			callback.Header.Set("Cookie", attackerState.Name+"="+attackerState.Value+victimCookies)

			response := mustAppResponse(t, app, callback)
			defer func() { _ = response.Body.Close() }()
			assertStatusCode(t, response, http.StatusSeeOther)
			if location := response.Header.Get("Location"); location != "/login" {
				t.Fatalf("expected the planted state to be refused to /login, got %q", location)
			}
			if stub.lastAuthCode != "" {
				t.Fatalf("a planted state must not reach the code exchange, got code %q", stub.lastAuthCode)
			}
			if authCookie := responseCookie(response.Cookies(), secureWireName(t, authCookieName)); authCookie != nil && strings.TrimSpace(authCookie.Value) != "" {
				t.Fatal("a planted state must not issue a session")
			}
		})
	}
}

// binderReaderCase drives one OIDC flow cookie through its own setter and
// reader, so every reader is held to the binder the same way.
type binderReaderCase struct {
	name  string
	spec  sealedCookieSpec
	mint  func(handler *Handler, c fiber.Ctx) error
	honor func(handler *Handler, c fiber.Ctx) bool
}

func binderReaderCases(t *testing.T) []binderReaderCase {
	t.Helper()

	stepupState := func() oidcStepupState {
		state, err := newOIDCIdentityLinkStepupState(time.Now(), 42)
		if err != nil {
			t.Fatalf("build step-up state: %v", err)
		}
		return state
	}
	return []binderReaderCase{
		{
			name: "state",
			spec: oidcStateCookieSpec,
			mint: func(handler *Handler, c fiber.Ctx) error {
				state, err := newOIDCAuthState(time.Now())
				if err != nil {
					return err
				}
				return handler.setOIDCStateCookie(c, state)
			},
			honor: func(handler *Handler, c fiber.Ctx) bool { return handler.peekOIDCStateCookie(c).State != "" },
		},
		{
			name:  "step-up",
			spec:  oidcStepupCookieSpec,
			mint:  func(handler *Handler, c fiber.Ctx) error { return handler.setOIDCStepupCookie(c, stepupState()) },
			honor: func(handler *Handler, c fiber.Ctx) bool { return handler.peekOIDCStepupCookie(c).State != "" },
		},
		{
			name: "step-up hand-off",
			spec: oidcStepupContinuationCookieSpec,
			mint: func(handler *Handler, c fiber.Ctx) error {
				continuation, err := newOIDCStepupContinuation(time.Now(), stepupState(), "provider-code")
				if err != nil {
					return err
				}
				return handler.setOIDCStepupContinuationCookie(c, continuation)
			},
			honor: func(handler *Handler, c fiber.Ctx) bool {
				return handler.peekOIDCStepupContinuationCookie(c).Code != ""
			},
		},
		{
			name: "logout bridge",
			spec: oidcLogoutBridgeCookieSpec,
			mint: func(handler *Handler, c fiber.Ctx) error {
				return handler.setOIDCLogoutBridgeCookie(c, "session-id", 42, time.Now())
			},
			honor: func(handler *Handler, c fiber.Ctx) bool {
				return handler.readOIDCLogoutBridgeCookie(c, time.Now()).validAt(time.Now())
			},
		},
	}
}

func TestOIDCFlowCookiesAreHonouredOnlyWithTheBinderTheyWereMintedFor(t *testing.T) {
	t.Parallel()

	for _, testCase := range binderReaderCases(t) {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			handler := newStepupTestHandler(t)
			app := fiber.New()
			app.Get("/mint", func(c fiber.Ctx) error {
				if err := testCase.mint(handler, c); err != nil {
					return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
				}
				return c.SendStatus(fiber.StatusNoContent)
			})
			app.Get("/read", func(c fiber.Ctx) error {
				if testCase.honor(handler, c) {
					return c.SendStatus(fiber.StatusNoContent)
				}
				return c.SendStatus(fiber.StatusConflict)
			})

			mint := func() (flow string, binder string) {
				response, err := app.Test(httptest.NewRequest(http.MethodGet, "/mint", nil), testConfigNoTimeout)
				if err != nil {
					t.Fatalf("mint: %v", err)
				}
				defer func() { _ = response.Body.Close() }()
				assertStatusCode(t, response, http.StatusNoContent)
				flowCookie := responseCookie(response.Cookies(), handler.cookieName(testCase.spec))
				binderCookie := responseCookie(response.Cookies(), handler.cookieName(oidcBinderCookieSpec))
				if flowCookie == nil || binderCookie == nil {
					t.Fatal("expected the mint to set both the flow cookie and the binder")
				}
				return flowCookie.Name + "=" + flowCookie.Value, binderCookie.Name + "=" + binderCookie.Value
			}
			read := func(cookieHeader string) *http.Response {
				request := httptest.NewRequest(http.MethodGet, "/read", nil)
				request.Header.Set("Cookie", cookieHeader)
				response, err := app.Test(request, testConfigNoTimeout)
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				return response
			}

			flowA, binderA := mint()
			flowB, binderB := mint()

			for name, header := range map[string]string{
				"no binder":              flowA,
				"another browser's":      flowA + "; " + binderB,
				"an unsealed binder":     flowA + "; " + handler.cookieName(oidcBinderCookieSpec) + "=forged",
				"the binder, unprefixed": flowA + "; " + oidcBinderCookieName + "=" + strings.SplitN(binderA, "=", 2)[1],
				// __Host- admits one per host: a second binder is one this host
				// never set, and neither copy is trusted.
				"a duplicate binder": flowA + "; " + binderB + "; " + binderA,
			} {
				response := read(header)
				if response.StatusCode != http.StatusConflict {
					t.Fatalf("%s: expected the %s cookie to be refused, got status %d", name, testCase.name, response.StatusCode)
				}
				assertSealedCookieCleared(t, response.Cookies(), handler.cookieName(testCase.spec), testCase.spec.path)
				_ = response.Body.Close()
			}

			for name, header := range map[string]string{
				"its own binder": flowA + "; " + binderA,
				// A sibling's planted copy is sent beside the owner's own under
				// the same name, possibly first: it must neither shadow the
				// owner's flow nor get it retracted.
				"a planted copy sent first": flowB + "; " + flowA + "; " + binderA,
			} {
				response := read(header)
				assertStatusCode(t, response, http.StatusNoContent)
				if touched := responseCookie(response.Cookies(), handler.cookieName(testCase.spec)); touched != nil {
					t.Fatalf("%s: an honoured %s cookie must not be touched, got %q", name, testCase.name, touched.String())
				}
				_ = response.Body.Close()
			}
		})
	}
}

// TestOIDCBinderIsKeptAcrossFlowsInOneBrowser holds the reuse rule: a second
// OIDC start in the same browser rewrites the binder with the value it already
// had, so a flow started in another tab stays completable.
func TestOIDCBinderIsKeptAcrossFlowsInOneBrowser(t *testing.T) {
	t.Parallel()

	handler := newStepupTestHandler(t)
	app := fiber.New()
	app.Get("/mint", func(c fiber.Ctx) error {
		state, err := newOIDCAuthState(time.Now())
		if err != nil {
			return err
		}
		if err := handler.setOIDCStateCookie(c, state); err != nil {
			return err
		}
		if _, err := handler.oidcBinderHash(c); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Get("/read", func(c fiber.Ctx) error {
		if handler.peekOIDCStateCookie(c).State == "" {
			return c.SendStatus(fiber.StatusConflict)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	first, err := app.Test(httptest.NewRequest(http.MethodGet, "/mint", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("first mint: %v", err)
	}
	defer func() { _ = first.Body.Close() }()
	binderName := handler.cookieName(oidcBinderCookieSpec)
	firstState := responseCookie(first.Cookies(), handler.cookieName(oidcStateCookieSpec))
	firstBinder := responseCookie(first.Cookies(), binderName)
	read := func(binderValue string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/read", nil)
		request.Header.Set("Cookie", firstState.Name+"="+firstState.Value+"; "+binderName+"="+binderValue)
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		assertStatusCode(t, response, http.StatusNoContent)
	}
	// A second use in the same response must not mint a binder the state it
	// already sealed does not carry.
	read(firstBinder.Value)

	secondRequest := httptest.NewRequest(http.MethodGet, "/mint", nil)
	secondRequest.Header.Set("Cookie", binderName+"="+firstBinder.Value)
	second, err := app.Test(secondRequest, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("second mint: %v", err)
	}
	defer func() { _ = second.Body.Close() }()
	rewritten := responseCookie(second.Cookies(), binderName)
	if rewritten == nil || rewritten.Value == "" {
		t.Fatal("expected the second start to refresh the binder cookie")
	}
	read(rewritten.Value)
}

func TestOIDCBinderCookieIsHostPrefixedAndCrossSite(t *testing.T) {
	t.Parallel()

	handler := newStepupTestHandler(t)
	app := fiber.New()
	app.Get("/mint", func(c fiber.Ctx) error {
		if _, err := handler.oidcBinderHash(c); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/mint", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	defer func() { _ = response.Body.Close() }()

	binder := responseCookie(response.Cookies(), hostCookiePrefix+oidcBinderCookieName)
	if binder == nil {
		t.Fatalf("expected %s%s", hostCookiePrefix, oidcBinderCookieName)
	}
	if binder.Path != "/" || binder.Domain != "" || !binder.Secure || !binder.HttpOnly || binder.SameSite != http.SameSiteNoneMode {
		t.Fatalf("binder must be Path=/, host-only, Secure, HttpOnly, SameSite=None; got %q", binder.String())
	}
}

// TestOIDCFlowSettersRefuseWhenTheBinderCannotBeSealed holds every setter to
// minting nothing unbound: a deployment whose codec never builds cannot seal a
// binder, and the flow cookie must not go out without one.
func TestOIDCFlowSettersRefuseWhenTheBinderCannotBeSealed(t *testing.T) {
	t.Parallel()

	for _, testCase := range binderReaderCases(t) {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			handler := newKeylessSealedCookieHandler()
			app := fiber.New()
			app.Get("/mint", func(c fiber.Ctx) error {
				if err := testCase.mint(handler, c); err == nil {
					return c.SendStatus(fiber.StatusNoContent)
				}
				return c.SendStatus(fiber.StatusConflict)
			})
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/mint", nil), testConfigNoTimeout)
			if err != nil {
				t.Fatalf("mint: %v", err)
			}
			defer func() { _ = response.Body.Close() }()
			assertStatusCode(t, response, http.StatusConflict)
			if flow := responseCookie(response.Cookies(), handler.cookieName(testCase.spec)); flow != nil && flow.Value != "" {
				t.Fatalf("a %s cookie went out without a binder: %q", testCase.name, flow.String())
			}
		})
	}
}

func TestOIDCStepupContinuationRefusesAStepupBoundToAnotherBrowser(t *testing.T) {
	t.Parallel()

	handler := newStepupTestHandler(t)
	app := fiber.New()
	app.Get("/park", func(c fiber.Ctx) error {
		state, err := newOIDCIdentityLinkStepupState(time.Now(), 42)
		if err != nil {
			return err
		}
		state.BinderHash = hashOIDCBinder("another-browser")
		continuation, err := newOIDCStepupContinuation(time.Now(), state, "provider-code")
		if err != nil {
			return err
		}
		if err := handler.setOIDCStepupContinuationCookie(c, continuation); err == nil {
			return c.SendStatus(fiber.StatusNoContent)
		}
		return c.SendStatus(fiber.StatusConflict)
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/park", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("park: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	assertStatusCode(t, response, http.StatusConflict)
	if parked := responseCookie(response.Cookies(), handler.cookieName(oidcStepupContinuationCookieSpec)); parked != nil {
		t.Fatalf("another browser's step-up was parked: %q", parked.String())
	}
}

// TestOIDCBinderReaderKeepsABinderMintedEarlierInTheResponse holds the reader
// to the binder this response already wrote: an unusable binder on the request
// must not queue a clear over the fresh one.
func TestOIDCBinderReaderKeepsABinderMintedEarlierInTheResponse(t *testing.T) {
	t.Parallel()

	handler := newStepupTestHandler(t)
	app := fiber.New()
	app.Get("/mint-then-read", func(c fiber.Ctx) error {
		hash, err := handler.oidcBinderHash(c)
		if err != nil {
			return err
		}
		if read := handler.requestOIDCBinder(c, time.Now()); read == "" || hashOIDCBinder(read) != hash {
			return c.SendStatus(fiber.StatusConflict)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/mint-then-read", nil)
	request.Header.Set("Cookie", handler.cookieName(oidcBinderCookieSpec)+"=forged")
	response, err := app.Test(request, testConfigNoTimeout)
	if err != nil {
		t.Fatalf("mint then read: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	assertStatusCode(t, response, http.StatusNoContent)
	binder := responseCookie(response.Cookies(), handler.cookieName(oidcBinderCookieSpec))
	if binder == nil || strings.TrimSpace(binder.Value) == "" {
		t.Fatal("the binder minted in this response was replaced by a clear")
	}
}
