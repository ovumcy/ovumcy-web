package models

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// AuthSession is one row of the signed-in-devices registry (migration 055).
//
// SIDHash is the SHA-256 of the session id carried inside the sealed auth
// cookie, never the id itself. RevokedAt is a tombstone: a revoked session stays
// refused until its token expires, and a cookie issued before the table existed
// is registered on first sight, which a plain delete would undo.
type AuthSession struct {
	SIDHash        string     `gorm:"column:sid_hash;primaryKey"`
	UserID         uint       `gorm:"column:user_id;not null"`
	SessionVersion int        `gorm:"column:session_version;not null"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null"`
	LastSeenAt     time.Time  `gorm:"column:last_seen_at;not null"`
	ExpiresAt      time.Time  `gorm:"column:expires_at;not null"`
	Remembered     bool       `gorm:"column:remembered;not null"`
	RevokedAt      *time.Time `gorm:"column:revoked_at"`
}

func (AuthSession) TableName() string {
	return "auth_sessions"
}

// ErrAuthSessionIdle refuses a session that went unused for longer than its
// AuthSessionIdleLimits allow.
var ErrAuthSessionIdle = errors.New("auth session idle past its limit")

// ErrAuthSessionIdleNotEnded is ErrAuthSessionIdle when the end could not be
// written: only the limit refuses the session, so a longer one would admit it.
var ErrAuthSessionIdleNotEnded = fmt.Errorf("%w: end not recorded", ErrAuthSessionIdle)

// AuthSessionIdleLimits is how long a session may go unused before it is
// refused. Zero means no limit for that kind of session.
type AuthSessionIdleLimits struct {
	Ordinary   time.Duration
	Remembered time.Duration
	// ForSignOut marks a request that only ends the session: past the limit it is
	// let through. Its row is not ended first, which would refuse the sign-out's
	// own write, and not recorded as used, which would revive the session if that
	// write fails.
	ForSignOut bool
	// PastLimit, when set, is told that ForSignOut let a session past its limit
	// through, so the sign-out can be recorded as such.
	PastLimit *bool
	// JustEnded, when set, is told that the refused session was ended less than
	// EndedAuthSessionCookieGrace ago.
	JustEnded *bool
}

// EndedAuthSessionCookieGrace is how long after a session was ended a refusal of
// it leaves the browser's auth cookie alone. The browser may hold the session
// that replaced it by the time the refusal arrives, and a retraction names the
// cookie, not the value it was sent for. The ended session is refused either way.
const EndedAuthSessionCookieGrace = time.Minute

// Exceeded judges a session by its recorded activity. A time as far ahead of now
// as the limit is long was written before the clock was set back: it says nothing
// about how long the session went unused, so it counts as past the limit.
func (limits AuthSessionIdleLimits) Exceeded(session AuthSession, now time.Time) bool {
	limit := limits.Ordinary
	if session.Remembered {
		limit = limits.Remembered
	}
	return limit > 0 && now.Sub(session.LastSeenAt).Abs() >= limit
}

type requestAuthSessionKey struct{}

// RequestAuthSession names the registry row of the session a request was
// authenticated with, and the account version it was authenticated at.
type RequestAuthSession struct {
	UserID         uint
	SIDHash        string
	SessionVersion int
}

// WithRequestAuthSession binds the session a request was authenticated with.
// Every write that runs under the account's session-version check reads its row
// back on its own transaction: ending ONE device leaves auth_session_version
// alone, so the version alone cannot tell such a write that its own session was
// ended while it was in flight.
func WithRequestAuthSession(ctx context.Context, session RequestAuthSession) context.Context {
	return context.WithValue(ctx, requestAuthSessionKey{}, session)
}

// RequestAuthSessionFrom returns what WithRequestAuthSession bound. bound is
// false for a context no session authenticated: a sign-in, the operator CLI.
func RequestAuthSessionFrom(ctx context.Context) (session RequestAuthSession, bound bool) {
	session, bound = ctx.Value(requestAuthSessionKey{}).(RequestAuthSession)
	return session, bound
}

// PendingAuthSession carries the registry row of a session sealed inside a
// rotating write's transaction. The write holds the database's write lock, so
// the row can only be inserted by that same transaction: the hook that seals the
// session fills Row, and the repository inserts it before committing.
type PendingAuthSession struct {
	Row   *AuthSession
	bound bool
}

// Bound reports whether a write context carries the holder. A hook refuses to
// deliver a session through an unbound one: no transaction would insert its row.
func (pending *PendingAuthSession) Bound() bool { return pending.bound }

type pendingAuthSessionKey struct{}

// WithPendingAuthSession returns a context a rotating write reads pending from.
func WithPendingAuthSession(ctx context.Context, pending *PendingAuthSession) context.Context {
	pending.bound = true
	return context.WithValue(ctx, pendingAuthSessionKey{}, pending)
}

// PendingAuthSessionFrom returns the holder ctx carries, or nil.
func PendingAuthSessionFrom(ctx context.Context) *PendingAuthSession {
	pending, _ := ctx.Value(pendingAuthSessionKey{}).(*PendingAuthSession)
	return pending
}
