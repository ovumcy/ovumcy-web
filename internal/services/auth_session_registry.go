package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// DefaultAuthSessionTTL is the lifetime of an ordinary (not remembered)
// sign-in. A session that outlives it was issued with remember-me. The API
// layer issues tokens with the same value.
const DefaultAuthSessionTTL = 7 * 24 * time.Hour

// ErrAuthSessionNotFound is the one answer for a session id the owner does not
// have: unknown, already ended, expired, or another owner's. The caller cannot
// tell these apart.
var ErrAuthSessionNotFound = errors.New("auth session not found")

// AuthSessionRegistry is the signed-in-devices registry (migration 055). The
// user repository implements it; NewAuthService picks it up from there, and a
// repository that does not (a test double) leaves the registry off.
type AuthSessionRegistry interface {
	RegisterAuthSession(ctx context.Context, session models.AuthSession) error
	ResolveAuthSessionRecord(ctx context.Context, limits models.AuthSessionIdleLimits, seed models.AuthSession, now time.Time) (revoked bool, err error)
	ListActiveAuthSessions(ctx context.Context, userID uint, sessionVersion int, now time.Time) ([]models.AuthSession, error)
	RevokeAuthSession(ctx context.Context, userID uint, sessionVersion int, sidHash string, now time.Time) (bool, error)
	RevokePriorAuthSession(ctx context.Context, userID uint, sidHash string, now time.Time) (bool, error)
	RevokeOtherAuthSessions(ctx context.Context, userID uint, expectedSessionVersion int) (int, error)
}

// AuthSessionIDHash is how a session id is stored and addressed: SHA-256, hex.
// The registry never holds the id carried in the cookie.
func AuthSessionIDHash(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(sessionID))
	return hex.EncodeToString(sum[:])
}

// AuthSessionView is one signed-in device as the settings page shows it.
type AuthSessionView struct {
	ID          string
	CreatedAt   time.Time
	LastSeenAt  time.Time
	Remembered  bool
	CurrentOnIt bool
}

// RegisterIssuedAuthSession records a session (IssuedAuthSession) at the moment
// it is issued, so the owner sees it before its first request.
func (service *AuthService) RegisterIssuedAuthSession(ctx context.Context, session models.AuthSession) error {
	if service.sessions == nil {
		return nil
	}
	return service.sessions.RegisterAuthSession(ctx, session)
}

// IssuedAuthSession is the registry row of a session being minted.
func IssuedAuthSession(userID uint, sessionID string, sessionVersion int, issuedAt time.Time, ttl time.Duration) models.AuthSession {
	return models.AuthSession{
		SIDHash:        AuthSessionIDHash(sessionID),
		UserID:         userID,
		SessionVersion: NormalizeAuthSessionVersion(sessionVersion),
		CreatedAt:      issuedAt,
		LastSeenAt:     issuedAt,
		ExpiresAt:      issuedAt.Add(ttl),
		Remembered:     ttl > DefaultAuthSessionTTL,
	}
}

// checkAuthSessionRegistry runs after the version compare: a session whose id
// was ended by its owner, or that went unused past its idle limit, is refused,
// and one the registry has not met yet (a cookie issued before the registry
// existed) is registered as active now. A token without a
// session id carries nothing to look up and is left to the version check.
func (service *AuthService) checkAuthSessionRegistry(ctx context.Context, limits models.AuthSessionIdleLimits, claims *AuthSessionClaims, now time.Time) error {
	if service.sessions == nil || strings.TrimSpace(claims.SessionID) == "" {
		return nil
	}
	seed := models.AuthSession{
		SIDHash:        AuthSessionIDHash(claims.SessionID),
		UserID:         claims.UserID,
		SessionVersion: NormalizeAuthSessionVersion(claims.SessionVersion),
		Remembered:     authSessionClaimsRemembered(claims),
	}
	seed.CreatedAt, seed.ExpiresAt = now, now.Add(DefaultAuthSessionTTL)
	if claims.IssuedAt != nil {
		seed.CreatedAt = claims.IssuedAt.Time
	}
	if claims.ExpiresAt != nil {
		seed.ExpiresAt = claims.ExpiresAt.Time
	}
	justEnded := false
	limits.JustEnded = &justEnded
	revoked, err := service.sessions.ResolveAuthSessionRecord(ctx, limits, seed, now)
	if errors.Is(err, models.ErrAuthSessionIdleNotEnded) {
		return ErrAuthSessionIdleNotEnded
	}
	if errors.Is(err, models.ErrAuthSessionIdle) {
		return ErrAuthSessionIdleTimeout
	}
	if err != nil {
		return errors.Join(ErrAuthSessionLookupFailed, err)
	}
	if revoked && justEnded {
		return ErrAuthSessionJustEnded
	}
	if revoked {
		return ErrAuthSessionTokenRevoked
	}
	return nil
}

func authSessionClaimsRemembered(claims *AuthSessionClaims) bool {
	if claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return false
	}
	return claims.ExpiresAt.Sub(claims.IssuedAt.Time) > DefaultAuthSessionTTL
}

// ListAuthSessions returns the owner's live sessions at their current version,
// the one named currentSessionID flagged.
func (service *AuthService) ListAuthSessions(ctx context.Context, userID uint, sessionVersion int, currentSessionID string, now time.Time) ([]AuthSessionView, error) {
	if service.sessions == nil || userID == 0 {
		return nil, nil
	}
	rows, err := service.sessions.ListActiveAuthSessions(ctx, userID, NormalizeAuthSessionVersion(sessionVersion), now)
	if err != nil {
		return nil, err
	}
	current := AuthSessionIDHash(currentSessionID)
	views := make([]AuthSessionView, 0, len(rows))
	for _, row := range rows {
		// Its next request would be refused, so it is not signed in any more.
		if service.sessionIdleLimits.Exceeded(row, now) {
			continue
		}
		views = append(views, AuthSessionView{
			ID: row.SIDHash, CreatedAt: row.CreatedAt, LastSeenAt: row.LastSeenAt,
			Remembered: row.Remembered, CurrentOnIt: current != "" && row.SIDHash == current,
		})
	}
	return views, nil
}

// RevokeAuthSession ends one of the owner's sessions by its registry id. The
// session the request is made from is not ended here: signing this device out is
// the logout route's job. sessionVersion is the version the caller verified the
// re-authentication against; a requester signed out since is refused with
// ErrAuthSessionVersionChanged.
func (service *AuthService) RevokeAuthSession(ctx context.Context, userID uint, sessionVersion int, sessionHash string, currentSessionID string, now time.Time) error {
	if service.sessions == nil || userID == 0 {
		return ErrAuthSessionNotFound
	}
	sessionHash = strings.TrimSpace(sessionHash)
	if sessionHash == "" || sessionHash == AuthSessionIDHash(currentSessionID) {
		return ErrAuthSessionNotFound
	}
	ended, err := service.sessions.RevokeAuthSession(ctx, userID, NormalizeAuthSessionVersion(sessionVersion), sessionHash, now)
	if err != nil {
		return err
	}
	if !ended {
		return ErrAuthSessionNotFound
	}
	return nil
}

// RevokeOtherAuthSessions ends every session of the owner issued so far by
// moving the account's session version, and returns the version the caller must
// re-issue the requesting device's session at. A requester signed out since
// sessionVersion was read is refused with ErrAuthSessionVersionChanged.
func (service *AuthService) RevokeOtherAuthSessions(ctx context.Context, userID uint, sessionVersion int) (int, error) {
	if service.sessions == nil || userID == 0 {
		return 0, ErrAuthSessionNotFound
	}
	return service.sessions.RevokeOtherAuthSessions(ctx, userID, NormalizeAuthSessionVersion(sessionVersion))
}

// RevokePriorAuthSession ends the session behind a still-valid auth cookie that
// a browser presents while signing in again, so a sign-in does not leave the
// previous session of that browser alive. A token that does not verify, or names
// no session, is ignored: there is nothing of it to end.
func (service *AuthService) RevokePriorAuthSession(ctx context.Context, secretKey []byte, rawToken string, now time.Time) {
	if service.sessions == nil {
		return
	}
	claims, err := service.verifyAuthSessionTokenWithoutStorage(secretKey, rawToken, now)
	if err != nil || claims.UserID == 0 || strings.TrimSpace(claims.SessionID) == "" {
		return
	}
	// A cookie the registry has not met yet needs its row before it can be
	// ended: without one the next request that carries it would register it live.
	if err := service.checkAuthSessionRegistry(ctx, service.sessionIdleLimits, claims, now); err != nil {
		return
	}
	_, _ = service.sessions.RevokePriorAuthSession(ctx, claims.UserID, AuthSessionIDHash(claims.SessionID), now)
}
