package models

import (
	"context"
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
