package services

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

const (
	DefaultLoginAttemptsLimit  = 8
	DefaultLoginAttemptsWindow = 15 * time.Minute
)

// ReserveClientGated's wider gates, as multiples of the policy's limit, all in
// the policy's window (WEB-617). Each IPv6 prefix is a budget its holder cannot
// multiply by rotating the narrower prefixes inside it: a /48 holder gets
// gateFactor48 * limit failures per window, not one budget per /64. The account
// ceiling counts every failure at one identity, spent bucket or not, and
// refuses before the compare once reached: a high-threshold lockout that bounds
// guessing however many networks take part.
const (
	gateFactor56         = 2
	gateFactor48         = 4
	accountCeilingFactor = 8
)

type AuthAttemptPolicy struct {
	scope    string
	limiter  *AttemptLimiter
	attempts int
	window   time.Duration
}

// attemptFigures is one budget's limit and window.
type attemptFigures struct {
	attempts int
	window   time.Duration
}

// scopeAttemptDefaults is each budget's own default, the figures a policy falls
// back to when the ones it was built with are below the floor. A scope absent
// from it takes the sign-in figures; a guard test reads every scope this
// package constructs a policy for from the source and refuses one missing here.
var scopeAttemptDefaults = map[string]attemptFigures{
	"login":           {DefaultLoginAttemptsLimit, DefaultLoginAttemptsWindow},
	"recovery":        {DefaultRecoveryAttemptsLimit, DefaultRecoveryAttemptsWindow},
	"logout":          {DefaultLogoutAttemptsLimit, DefaultLogoutAttemptsWindow},
	"totp":            {DefaultTOTPAttemptsLimit, DefaultTOTPAttemptsWindow},
	"totp.enroll":     {DefaultTOTPEnrollAttemptsLimit, DefaultTOTPEnrollAttemptsWindow},
	"settings.reauth": {DefaultSettingsReauthAttemptsLimit, DefaultSettingsReauthAttemptsWindow},
}

func NewAuthAttemptPolicy(scope string, limiter *AttemptLimiter, attempts int, window time.Duration) *AuthAttemptPolicy {
	if limiter == nil {
		limiter = NewAttemptLimiter()
	}

	// The policy starts from the scope's own defaults and takes the caller's
	// figures only through Configure's floors: a limit below one would refuse
	// every attempt and a window below a second would never count one. A figure
	// below its floor leaves THIS budget's default, never another budget's.
	scope = strings.TrimSpace(scope)
	defaults, known := scopeAttemptDefaults[scope]
	if !known {
		defaults = attemptFigures{DefaultLoginAttemptsLimit, DefaultLoginAttemptsWindow}
	}
	policy := &AuthAttemptPolicy{
		scope:    scope,
		limiter:  limiter,
		attempts: defaults.attempts,
		window:   defaults.window,
	}
	policy.Configure(attempts, window)
	return policy
}

func (policy *AuthAttemptPolicy) Configure(attempts int, window time.Duration) {
	if attempts >= 1 {
		policy.attempts = attempts
	}
	if window >= time.Second {
		policy.window = window
	}
}

// Reserve draws an attempt for every budget but the two session-less
// credential checks, which use ReserveClientGated. It refuses (ok false)
// when the client bucket or the identity bucket is spent, and otherwise books
// one provisional attempt under both in the same critical section (see
// AttemptLimiter.Reserve), so the compare the caller runs next is covered by the
// limit however many requests arrive at once. The caller leaves the reservation
// booked when the compare fails and calls Refund on the reservation when it
// succeeds or never ran. There is deliberately no separate check and no
// separate failure booking: a check that does not reserve is a window for every
// concurrent request to read the same count.
func (policy *AuthAttemptPolicy) Reserve(secretKey []byte, clientKey string, identity string, now time.Time) (*AttemptReservation, bool) {
	return policy.limiter.Reserve(policy.keys(secretKey, clientKey, identity), now, policy.budget())
}

// ReserveClientGated is Reserve for password sign-in (WEB-617). The client
// gates refuse up front; a spent identity bucket admits the request on them alone
// and reports identitySpent, so the caller lets a correct password through and
// answers anything else as rate-limited. Without it, anyone who knows an address
// could keep its owner out by spending the bucket.
//
// An IPv6 client is also gated on its /64, /56 and /48: one host holds a whole
// /64 and a customer often a /56 or /48, so a per-address bucket alone would let
// it rotate addresses and turn "bounded per address" into "bounded by CPU" once
// the identity bucket is spent. The account ceiling (accountCeilingFactor) bounds
// the identity across every client. Success resets clear only the exact-address
// bucket; the network gates and the ceiling age out.
func (policy *AuthAttemptPolicy) ReserveClientGated(secretKey []byte, clientKey string, identity string, now time.Time) (reservation *AttemptReservation, admitted bool, identitySpent bool) {
	keys := policy.keys(secretKey, clientKey, identity)
	budget := policy.budget()
	gates := []GatedKey{{Key: keys[0], Budget: budget}}
	for _, network := range ipv6Networks(clientKey) {
		gates = append(gates, GatedKey{
			Key:    fmt.Sprintf("%s:client%d:%s", policy.scope, network.bits, network.prefix),
			Budget: policy.scaledBudget(network.factor, 1),
		})
	}
	if len(keys) > 1 {
		gates = append(gates, GatedKey{
			Key:    fmt.Sprintf("%s:ceiling:%s", policy.scope, hashAuthAttemptIdentity(secretKey, strings.TrimSpace(identity))),
			Budget: policy.scaledBudget(accountCeilingFactor, policy.attempts),
		})
	}
	return policy.limiter.ReserveGated(gates, keys[1:], now, budget)
}

// scaledBudget is the policy's budget with its limit multiplied by factor,
// pinned against the size-cap trim from pinFrom live attempts.
func (policy *AuthAttemptPolicy) scaledBudget(factor int, pinFrom int) AttemptBudget {
	budget := policy.budget()
	budget.Limit *= factor
	budget.PinFrom = pinFrom
	return budget
}

type ipv6Network struct {
	bits   int
	factor int
	prefix string
}

// ipv6Networks is the /64, /56 and /48 of an IPv6 client key with each gate's
// factor, nil for anything else (IPv4, an IPv4-mapped address, or a key that
// is not an address). The edge key generator publishes an IPv6 client as its
// masked "<prefix>/64" (clientAddressKey in cmd/ovumcy), never as an address.
func ipv6Networks(clientKey string) []ipv6Network {
	addr, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimSpace(clientKey), "/64"))
	if err != nil || !addr.Is6() || addr.Is4In6() {
		return nil
	}
	addr = addr.WithZone("")
	networks := make([]ipv6Network, 0, 3)
	for _, gate := range []struct{ bits, factor int }{{64, 1}, {56, gateFactor56}, {48, gateFactor48}} {
		prefix, err := addr.Prefix(gate.bits)
		if err != nil {
			return nil // codecov:ignore -- Prefix fails only on an invalid address or bit count, ruled out above
		}
		networks = append(networks, ipv6Network{bits: gate.bits, factor: gate.factor, prefix: prefix.String()})
	}
	return networks
}

// ipv6Network64 is the /64 of an IPv6 client key, "" for anything else.
func ipv6Network64(clientKey string) string {
	networks := ipv6Networks(clientKey)
	if len(networks) == 0 {
		return ""
	}
	return networks[0].prefix
}

// The policy has two success resets, and each caller names the one its flow
// needs; there is deliberately no plain Reset to fall back on.
//
// ResetClient is for flows reachable WITHOUT a session (password sign-in, the
// password-reset start, the sign-in TOTP step). It forgives the failures of
// the client that just succeeded — its own client bucket, and nothing else.
// The identity bucket is left to age out of its window: it pools the failures
// of EVERY client that tried this identity, so clearing it on one client's
// success would let the owner's own sign-in wipe the budget an attacker
// elsewhere had spent guessing at the same account.
func (policy *AuthAttemptPolicy) ResetClient(clientKey string) {
	policy.limiter.ResetAll(policy.keys(nil, clientKey, ""))
}

// ResetAll is for flows that already require a live session of the account
// being checked (the settings re-authentication password check, the password
// change, the TOTP disable confirmation). It clears the client bucket AND the
// identity bucket. Only the session holder reaches these flows, so the
// identity bucket holds that owner's own mistakes; keeping it after a correct
// answer would let ordinary typos accumulate until the owner is locked out of
// their own settings.
func (policy *AuthAttemptPolicy) ResetAll(secretKey []byte, clientKey string, identity string) {
	policy.limiter.ResetAll(policy.keys(secretKey, clientKey, identity))
}

func (policy *AuthAttemptPolicy) budget() AttemptBudget {
	return AttemptBudget{Scope: policy.scope, Limit: policy.attempts, Window: policy.window}
}

func (policy *AuthAttemptPolicy) keys(secretKey []byte, clientKey string, identity string) []string {
	keys := []string{fmt.Sprintf("%s:client:%s", policy.scope, NormalizeLimiterKey(clientKey))}
	normalizedIdentity := strings.TrimSpace(identity)
	if normalizedIdentity != "" {
		keys = append(keys, fmt.Sprintf("%s:identity:%s", policy.scope, hashAuthAttemptIdentity(secretKey, normalizedIdentity)))
	}
	return keys
}

func hashAuthAttemptIdentity(secretKey []byte, identity string) string {
	mac := hmac.New(sha256.New, secretKey)
	_, _ = mac.Write([]byte("ovumcy.auth-attempt.identity.v1:"))
	_, _ = mac.Write([]byte(identity))
	return hex.EncodeToString(mac.Sum(nil))
}
