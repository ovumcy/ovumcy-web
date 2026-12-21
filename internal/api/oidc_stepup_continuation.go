package api

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Cross-site step-up continuation.
//
// A provider on another registrable site returns the authorization code as a
// form_post, so the callback arrives as a CROSS-SITE POST. The step-up cookies
// are SameSite=None and reach it, but the session cookie is SameSite=Lax and
// does not: Lax withholds cookies on a cross-site POST. Every step-up purpose
// resolves the owner from that session (a request-carried user id is never
// trusted alone), so the callback cannot tell who is completing the action and
// refuses — the R2 failure.
//
// The bounce fixes that without widening any cookie's reach. The cross-site
// POST validates the sealed state, parks what it learned in a single-use
// continuation cookie, and 303s to a same-origin GET. A top-level GET
// navigation is exactly what SameSite=Lax permits, so the session cookie
// arrives there and the completion runs with the owner identified as before.
// The continuation itself stays Lax for the same reason — it only ever has to
// survive that one navigation — and is Secure, HttpOnly, path-scoped to the
// continue route, one-time, and valid for a minute.
const oidcStepupContinuationTTL = time.Minute

type oidcStepupContinuation struct {
	Stepup oidcStepupState `json:"stepup"`
	// Code is the authorization code the provider posted. It is carried rather
	// than re-read on the continue leg because the provider posted it to the
	// callback and nothing re-sends it; it is single-use at the provider too,
	// so a replayed continuation buys an attacker a code the token endpoint
	// has already burned.
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

func newOIDCStepupContinuation(now time.Time, stepup oidcStepupState, code string) (oidcStepupContinuation, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(code) == "" {
		return oidcStepupContinuation{}, errors.New("oidc stepup continuation requires an authorization code")
	}
	if !stepup.validAt(now) {
		return oidcStepupContinuation{}, errors.New("oidc stepup continuation requires a valid step-up payload")
	}
	return oidcStepupContinuation{
		Stepup:    stepup,
		Code:      code,
		ExpiresAt: now.UTC().Add(oidcStepupContinuationTTL).Format(time.RFC3339Nano),
	}, nil
}

func (continuation oidcStepupContinuation) validAt(now time.Time) bool {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(continuation.ExpiresAt))
	if err != nil || !expiresAt.After(now.UTC()) {
		return false
	}
	return strings.TrimSpace(continuation.Code) != "" && continuation.Stepup.validAt(now)
}

var oidcStepupContinuationCookieSpec = sealedCookieSpec{
	name: oidcStepupContinuationCookieName,
	path: oidcCallbackContinuePath,
	// Lax, not None: the continuation only has to survive the one top-level
	// GET navigation this handler redirects to, which is precisely what Lax
	// allows. Widening it to None would hand the completion leg to any
	// cross-site request that can reach the route.
	forceSecure: true,
}

func (handler *Handler) setOIDCStepupContinuationCookie(c fiber.Ctx, continuation oidcStepupContinuation) error {
	if !handler.cookieSecure {
		return errors.New("oidc stepup continuation cookie requires secure transport")
	}
	if !continuation.validAt(time.Now()) {
		return errors.New("oidc stepup continuation cookie payload is required")
	}
	// The hand-off is bound to the browser in this request. A step-up that
	// already names a binder must name this one: parking another browser's
	// step-up here would hand its completion to this browser.
	binderHash, err := handler.oidcBinderHash(c)
	if err != nil {
		return err
	}
	if continuation.Stepup.BinderHash != "" && continuation.Stepup.BinderHash != binderHash {
		return errors.New("oidc stepup continuation names another browser's binder")
	}
	continuation.Stepup.BinderHash = binderHash

	payload, err := json.Marshal(continuation)
	if err != nil {
		return err // codecov:ignore -- defensive: a struct of strings cannot fail encoding/json
	}
	return handler.writeSealedCookie(c, oidcStepupContinuationCookieSpec, payload, time.Now().Add(oidcStepupContinuationTTL))
}

// peekOIDCStepupContinuationCookie decodes the continuation and returns a
// payload it HONOURS without clearing it. Spending it is the caller's own step
// once the payload has been validated, so a stray request to the continue
// route cannot destroy an in-flight completion: the same consume-after-validate
// ordering the transit cookies follow.
//
// A value it REFUSES is retracted here instead, in the response that refused
// it — the convention parseTOTPPendingCookie follows. No live completion can
// reach one of those arms: setOIDCStepupContinuationCookie refuses to park a
// payload that is empty or already expired, and an expired one is past the
// bound this reader itself enforces. Left riding, it is re-sent to the continue
// route on every later navigation there, carrying a sealed step-up payload the
// server has already said it will not act on. The clear sits in the reader
// because the reader is the only place that knows a value was presented and
// found unusable; ContinueOIDCStepup sees an empty continuation and would have
// to repeat the clear, and the next caller added without it reintroduces the
// leak. A missing cookie retracts nothing: there is no value to retract, and an
// empty value is already the cleared state.
//
// openCookieValue folds two arms into one — the codec that will not build and
// the envelope that will not open — and both retract. The codec one is not a
// transient failure to be forgiven: cookieCodec() builds under a sync.Once
// held on the Handler and caches the error on that Handler, so the cache is
// per instance rather than per process; the server composes one Handler
// (cmd/ovumcy), so within a running instance a codec that failed once fails
// for every later request and no flow it refuses can complete.
//
// The binder (WEB-581) is checked by readBoundOIDCCookie, which tries every
// same-named value presented; see peekOIDCStateCookie.
func (handler *Handler) peekOIDCStepupContinuationCookie(c fiber.Ctx) oidcStepupContinuation {
	continuation, _ := readBoundOIDCCookie(handler, c, oidcStepupContinuationCookieSpec,
		func(continuation oidcStepupContinuation) bool { return continuation.validAt(time.Now()) },
		func(continuation oidcStepupContinuation) string { return continuation.Stepup.BinderHash })
	return continuation
}

func (handler *Handler) clearOIDCStepupContinuationCookie(c fiber.Ctx) {
	handler.clearSealedCookie(c, oidcStepupContinuationCookieSpec)
}

// refuseOIDCStepupContinueRequest is the first-party guard's exit for the
// continue route. It spends nothing and says nothing about whether a
// continuation was waiting: an off-origin initiator, an embed, or a
// speculative load all leave through the same settings refusal, so a page on
// another site learns neither that a step-up is in flight nor what it was for.
//
// This refusal fires on exactly the request requireFirstPartyRequest exists to
// name — off-origin included — so it is itself a CSRF-exempt/token-less write
// (WEB-40): the exempt channel, not the shared page slot a same-origin
// navigation may have pending. See exemptFlashCookieSpec.
func (handler *Handler) refuseOIDCStepupContinueRequest(c fiber.Ctx, reason string) error {
	spec := settingsOIDCAuthenticationFailedErrorSpec()
	handler.logSecurityError(c, "auth.oidc_callback", spec, SecurityEventField{Key: "refused", Value: reason})
	return handler.redirectSettingsRefusalCSRFExempt(c, spec)
}

// refuseOIDCStepupCallback flashes spec against action and returns the owner to
// /settings by the route the ARRIVING request can actually carry. On a
// same-site callback that is the ordinary 303. On the cross-site one it is the
// same same-origin document the success path hands over with — though NOT for
// the same reason, and the difference is worth stating because it is easy to
// carry the success leg's argument over and be wrong.
//
// The success leg has to have the document: Sec-Fetch-Site is computed over the
// whole redirect chain, so a 303 would reach the continue route still labelled
// cross-site and requireFirstPartyRequest would refuse the owner's own return.
// Nothing guards /settings, so that argument does not transfer here.
//
// What is left is cookie delivery, and there the answer is browser-dependent
// rather than settled. SameSite=Lax by definition DOES send on a cross-site
// top-level GET navigation, which is what a 303 out of the form POST produces —
// so on a browser that judges only the initiator and the target, ovumcy_auth
// and ovumcy_flash both arrive and the 303 is fine. A browser that instead
// judges the whole redirect chain, the way Fetch Metadata does, sees a chain
// begun by a cross-site POST and withholds both: the owner lands on /login with
// nothing said, and the flash she was owed surfaces on some later navigation,
// attached to a page it says nothing about. The document removes the dependency
// — the navigation it starts is same-origin in fact, under either rule — rather
// than betting the refusal channel on which rule the browser implements.
func (handler *Handler) refuseOIDCStepupCallback(c fiber.Ctx, action string, spec APIErrorSpec) error {
	handler.logSecurityError(c, action, spec)
	if callbackArrivedCrossSite(c) {
		// This arm is reached with the request Sec-Fetch-Site itself states as
		// cross-site (WEB-40): the exempt channel, never the shared page slot —
		// see exemptFlashCookieSpec. The same-site arm below keeps the ordinary
		// channel: it runs only once Sec-Fetch-Site has said this is NOT a
		// cross-site request.
		handler.logValidationRefusal(c, spec)
		handler.setCSRFExemptFlashCookie(c, FlashPayload{SettingsError: spec.Key})
		return respondOIDCSameOriginHandoff(c, "/settings")
	}
	// callbackArrivedCrossSite only matches a STATED "cross-site" (WEB-40 round
	// 3): a stated "same-site" and a missing Fetch Metadata family both fall
	// through to here, and neither is evidence this 303 will land on a
	// same-origin navigation — a sibling subdomain or a client sending no
	// Sec-Fetch-Site at all can reach this arm too. redirectSettingsRefusal
	// unconditionally writes the shared page slot, so this arm defers to the
	// origin-aware variant instead.
	return handler.redirectSettingsRefusalForRequestOrigin(c, spec)
}

// callbackArrivedCrossSite reports whether the browser says this request came
// from another site. Sec-Fetch-Site is set by the browser and page script
// cannot forge it (the Sec- prefix is a forbidden header name), so a request
// claiming same-origin cannot talk its way into the bounce. A request with no
// Fetch Metadata at all is treated as same-site: only a STATED cross-site
// decides, the same monotone rule firstPartyRequestRefusal applies, because a
// proxy that forwards part of the family and drops the rest must not change
// how a request is handled. The cost is named in docs/oidc.md — on a browser
// that sends no Fetch Metadata (older than Chrome 76 / Firefox 90 / Safari
// 16.4) a cross-site step-up reaches the same dead end as behind a stripping
// proxy: the direct path, refusing because no session came with the POST. The
// alternative is worse than the cost. Reading silence as cross-site would
// route those browsers through a hand-off whose continue route is guarded by
// that same absent header, so the one-time leg would become reachable exactly
// where nothing can tell the owner's navigation from another site's.
func callbackArrivedCrossSite(c fiber.Ctx) bool {
	return strings.TrimSpace(c.Get(headerSecFetchSite)) == secFetchSiteCrossSite
}

// dispatchStepupCompletion routes a validated step-up to the handler written
// for its purpose, and is the one place on the completion path where the
// callback state is matched against the sealed step-up. The cross-site bounce
// below matches it too, earlier and for its own duty: it refuses before it
// parks anything for the continue leg.
//
// The check sits at this seam rather than inside each completion because a
// per-purpose copy fixes the class at N of N+1: a fourth purpose taught to the
// switch below would inherit nothing. The direct callback's own match cannot
// take that duty — it runs before the step-up cookie is spent, which is the
// reason it exists, and it says nothing about a leg that reaches dispatch by
// another route.
//
// On the continue leg the comparison is degenerate by construction: the
// continuation carries the state it is checked against, so it can only agree.
// What makes that leg safe is the match the cross-site callback performed
// before parking anything. So the seam refuses nothing today that the callback
// did not already refuse; what it buys is the leg or the purpose added next,
// which inherits the check instead of having to remember it.
//
// The purpose is dispatched on, never inferred: validAt has already refused a
// payload whose purpose is unknown or whose fields do not match the purpose it
// names. An unhandled purpose falls through to the ordinary refusal.
func (handler *Handler) dispatchStepupCompletion(c fiber.Ctx, state oidcStepupState, exchange oidcCallbackExchange) error {
	if !state.matchesState(exchange.State) {
		spec := settingsOIDCAuthenticationFailedErrorSpec()
		handler.logSecurityError(c, stepupActionForPurpose(state), spec)
		return handler.redirectSettingsRefusal(c, spec)
	}

	switch state.Purpose {
	case oidcStepupPurposeLocalPasswordSetup:
		return handler.completeLocalPasswordSetupReauth(c, state, exchange)
	case oidcStepupPurposeErasure:
		return handler.completeErasureStepupReauth(c, state, exchange)
	case oidcStepupPurposeIdentityLink:
		return handler.completeOIDCIdentityLinkStepup(c, state, exchange)
	case oidcStepupPurposeSessionRevoke:
		return handler.completeSessionRevokeStepup(c, state, exchange)
	}
	// codecov:ignore:start -- forward-compat guard: validAt refuses an unknown
	// purpose before dispatch, so a fourth purpose can only reach here by being
	// taught to validAt without being taught to this switch.
	spec := settingsOIDCAuthenticationFailedErrorSpec()
	handler.logSecurityError(c, "auth.oidc_callback", spec)
	return handler.redirectSettingsRefusal(c, spec)
	// codecov:ignore:end
}

// stepupActionForPurpose names the audit action a bounce refusal belongs to.
// The per-purpose completion handlers each log their own; the bounce runs
// before dispatch, so it has to derive the same name or the cross-site leg
// would report every refusal as a generic callback failure.
func stepupActionForPurpose(state oidcStepupState) string {
	switch state.Purpose {
	case oidcStepupPurposeLocalPasswordSetup:
		return "auth.local_password_setup.callback"
	case oidcStepupPurposeErasure:
		if flow, known := erasureStepupFlowFor(state.Operation); known {
			return flow.stepupAction
		}
		return "auth.oidc_callback" // codecov:ignore -- validAt refuses an erasure payload whose operation is not one of the two known ones
	case oidcStepupPurposeIdentityLink:
		return oidcIdentityLinkStepupAction
	case oidcStepupPurposeSessionRevoke:
		return sessionRevokeStepupAction
	default:
		return "auth.oidc_callback" // codecov:ignore -- validAt refuses an unknown purpose before any caller here can reach it
	}
}

// bounceStepupToSameSiteContinue validates what the cross-site POST carried
// and parks it for the same-origin GET that follows. Nothing is exchanged with
// the provider here and no action is committed: the code is still unspent when
// the continue leg resolves the session and completes the step-up.
func (handler *Handler) bounceStepupToSameSiteContinue(c fiber.Ctx, state oidcStepupState, exchange oidcCallbackExchange) error {
	// The refusals below name the purpose the owner actually started, not a
	// generic callback action: an operator reading the audit trail after a
	// failed erasure must not have to guess which step-up it was.
	action := stepupActionForPurpose(state)

	// State first: a callback that does not match the sealed state is not this
	// owner's flow and must not be parked for completion.
	if !state.matchesState(exchange.State) {
		// codecov:ignore:start -- unreachable from the only caller: the callback
		// refuses a mismatching state before it spends the step-up cookie, so
		// this arm guards a second caller rather than that one.
		return handler.refuseOIDCStepupCallback(c, action, settingsOIDCAuthenticationFailedErrorSpec())
		// codecov:ignore:end
	}
	if exchange.Error != "" {
		return handler.refuseOIDCStepupCallback(c, action, settingsOIDCUnavailableErrorSpec())
	}

	continuation, err := newOIDCStepupContinuation(time.Now(), state, exchange.Code)
	if err != nil {
		return handler.refuseOIDCStepupCallback(c, action, settingsOIDCAuthenticationFailedErrorSpec())
	}
	if err := handler.setOIDCStepupContinuationCookie(c, continuation); err != nil {
		// codecov:ignore:start -- defensive: the payload validated one line above
		// and the route only runs on a secure deployment, so the two refusals
		// inside the setter are unreachable from here; what is left is an AEAD
		// seal error.
		return handler.refuseOIDCStepupCallback(c, action, settingsOIDCUnavailableErrorSpec())
		// codecov:ignore:end
	}

	// A same-origin document, not a 303. Sec-Fetch-Site describes the whole
	// redirect CHAIN, so a redirect issued from this cross-site POST would
	// still arrive at the continue route labelled cross-site — and that route
	// spends a one-time hand-off, the very class requireFirstPartyRequest
	// guards. An interstitial served from this origin makes the next
	// navigation same-origin in fact, so the guard can stand there and a page
	// on another site cannot produce a request that satisfies it.
	return respondOIDCSameOriginHandoff(c, oidcCallbackContinuePath)
}

// ContinueOIDCStepup is the same-site half of the cross-site bounce: a
// top-level GET navigation, which SameSite=Lax delivers the session cookie to,
// so the completion below identifies the owner exactly as the direct callback
// does. It consumes the continuation only once the payload has validated.
//
// The dispatch seam below matches the state again, but on this leg that
// comparison is degenerate: the exchange is built from the continuation, so it
// can only agree with itself. What stands behind the state on this leg is the
// match the cross-site callback made before parking anything.
func (handler *Handler) ContinueOIDCStepup(c fiber.Ctx) error {
	continuation := handler.peekOIDCStepupContinuationCookie(c)
	// One evaluation, the reader's: a refused value comes back as the zero
	// continuation and is already retracted by the response this handler is
	// writing into. No payload the reader honours carries an empty Code.
	if continuation.Code == "" {
		spec := settingsOIDCAuthenticationFailedErrorSpec()
		handler.logSecurityError(c, "auth.oidc_callback", spec)
		// requireFirstPartyRequest guards this route but is deliberately
		// monotone (see firstPartyRequestRefusal): a stated "same-site" origin
		// or a missing Fetch Metadata family both pass it, so a request that
		// reaches here with no continuation waiting is not provably the
		// owner's own return navigation (WEB-40 round 3).
		return handler.redirectSettingsRefusalForRequestOrigin(c, spec)
	}
	handler.clearOIDCStepupContinuationCookie(c)

	return handler.dispatchStepupCompletion(c, continuation.Stepup, oidcCallbackExchange{
		Code:  continuation.Code,
		State: continuation.Stepup.State,
	})
}
