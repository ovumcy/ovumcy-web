package services

import "context"

type ownerSessionContextKey struct{}

type ownerSession struct {
	userID         uint
	sessionVersion int
}

// WithOwnerSession binds the authenticated session's owner and session version
// to ctx. The session funnel calls it once the session resolves; the day and
// import write transactions read it back (withinOwnerSessionTransaction).
func WithOwnerSession(ctx context.Context, userID uint, sessionVersion int) context.Context {
	return context.WithValue(ctx, ownerSessionContextKey{}, ownerSession{
		userID:         userID,
		sessionVersion: NormalizeAuthSessionVersion(sessionVersion),
	})
}

// ownerSessionVersionLocker is the transaction handle's locking check of the
// owner row's session version (db.DailyLogRepository implements it).
type ownerSessionVersionLocker interface {
	RequireOwnerSessionVersionForUpdate(ctx context.Context, userID uint, sessionVersion int) error
}

// withinOwnerSessionTransaction runs fn in runInTx only after the transaction
// locked the owner row and found it at the version the request's session
// carries. Without that check a write authenticated before clear-data could
// commit after the wipe and outlive it. A context with no owner session, an
// owner other than userID, or a handle that cannot run the check is a refusal
// with ErrAuthSessionVersionChanged: nothing is written.
func withinOwnerSessionTransaction(ctx context.Context, runInTx DayLogTxRunner, userID uint, fn func(DayLogRepository) error) error {
	owner, ok := ctx.Value(ownerSessionContextKey{}).(ownerSession)
	if !ok || userID == 0 || owner.userID != userID {
		return ErrAuthSessionVersionChanged
	}
	return runInTx(ctx, func(txLogs DayLogRepository) error {
		locker, ok := txLogs.(ownerSessionVersionLocker)
		if !ok {
			return ErrAuthSessionVersionChanged
		}
		if err := locker.RequireOwnerSessionVersionForUpdate(ctx, userID, owner.sessionVersion); err != nil {
			return err
		}
		return fn(txLogs)
	})
}
