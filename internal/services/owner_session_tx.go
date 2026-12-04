package services

import (
	"context"
	"errors"
	"time"
)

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

// ownerSessionVersionFor is the session version ctx's owner session carries for
// userID. A context with no owner session, an owner other than userID, or a
// zero userID is the refusal withinOwnerSessionTransaction gives.
func ownerSessionVersionFor(ctx context.Context, userID uint) (int, error) {
	owner, ok := ctx.Value(ownerSessionContextKey{}).(ownerSession)
	if !ok || userID == 0 || owner.userID != userID {
		return 0, ErrAuthSessionVersionChanged
	}
	return owner.sessionVersion, nil
}

// OwnerSessionBinder binds a repository to the owner-session check for one
// owner and session version, run inside each of its fenced writes' own
// transaction (db.UserRepository.UnderOwnerSession). A nil result is refused.
type OwnerSessionBinder[T any] func(userID uint, sessionVersion int) T

// withinFencedOwnerSession runs fn on the repository bind yields for the
// session ctx carries for userID. Unbound (nil bind) it refuses a request's
// owner session (refuseUnboundOwnerSession) and runs fn on unbound only for a
// context with none: a unit test, an operator CLI, the notify pass.
func withinFencedOwnerSession[T comparable](ctx context.Context, bind OwnerSessionBinder[T], unbound T, userID uint, fn func(T) error) error {
	if bind == nil {
		if err := refuseUnboundOwnerSession(ctx); err != nil {
			return err
		}
		return fn(unbound)
	}
	version, err := ownerSessionVersionFor(ctx, userID)
	if err != nil {
		return err
	}
	var none T
	users := bind(userID, version)
	if users == none {
		return errOwnerTxHandleUnsupported
	}
	return fn(users)
}

// errOwnerSessionUnbound: a service bootstrap never bound to the owner-session
// check was handed a request's owner session. Its write would run unchecked, so
// it is refused as a wiring fault.
var errOwnerSessionUnbound = errors.New("owner-session check is not bound for this write")

// refuseUnboundOwnerSession is the refusal an unbound service gives a context
// carrying an owner session: only a request authenticated through the session
// funnel carries one, and its write must run under the check.
func refuseUnboundOwnerSession(ctx context.Context) error {
	if _, ok := ctx.Value(ownerSessionContextKey{}).(ownerSession); ok {
		return errOwnerSessionUnbound
	}
	return nil
}

// ownerSessionRefusalOr keeps the owner-session refusal recognizable through a
// caller that reports every other failure as fallback: the transport answers
// the refusal as a signed-out session, not as a write fault.
func ownerSessionRefusalOr(err error, fallback error) error {
	if errors.Is(err, ErrAuthSessionVersionChanged) {
		return ErrAuthSessionVersionChanged
	}
	return fallback
}

// ownerColumnsWriter is the transaction handle's writes of derived owner
// columns (db.DailyLogRepository implements it).
type ownerColumnsWriter interface {
	UpdateLutealPhase(ctx context.Context, userID uint, lutealPhase int) error
	SetLongPeriodWarningCycleStart(ctx context.Context, userID uint, cycleStart time.Time) error
}

// periodTipWriter is the transaction handle's write of the owner's period-tip
// flag (db.DailyLogRepository implements it).
type periodTipWriter interface {
	MarkPeriodTipShown(ctx context.Context, userID uint) error
}

// refreshLutealPhaseUnderOwnerSession recomputes users.luteal_phase from the
// owner's logs and writes it inside within (the service's owner-session
// transaction): a recompute racing clear-data is refused rather than writing a
// value derived from erased days back after the wipe reset the column. The
// bound is the owner's today; location is only the fallback for an owner with
// no captured timezone (resolveOwnerLocation) or whose settings fail to load.
func refreshLutealPhaseUnderOwnerSession(ctx context.Context, users DayUserRepository, within func(context.Context, uint, func(DayLogRepository) error) error, userID uint, now time.Time, location *time.Location) error {
	ownerLocation := location
	boundaryCtx := BoundaryContext{}
	if settings, err := users.LoadSettingsByID(ctx, userID); err == nil {
		ownerLocation = resolveOwnerLocation(settings.Timezone, location)
		boundaryCtx = BoundaryContextFor(&settings, time.Time{})
	}
	return within(ctx, userID, func(txLogs DayLogRepository) error {
		logs, err := txLogs.ListByUser(ctx, userID)
		if err != nil {
			return err
		}
		lutealPhase := deriveUserLutealPhase(logs, now, ownerLocation, boundaryCtx)
		if writer, ok := txLogs.(ownerColumnsWriter); ok {
			return writer.UpdateLutealPhase(ctx, userID, lutealPhase)
		}
		if err := refuseBaseWriteInOwnerTx(txLogs); err != nil {
			return err
		}
		return users.UpdateByID(ctx, userID, map[string]any{"luteal_phase": lutealPhase})
	})
}

// errOwnerTxHandleUnsupported: a checked transaction's handle cannot make a
// write on the transaction itself.
var errOwnerTxHandleUnsupported = errors.New("owner-session transaction handle cannot write this column")

// refuseBaseWriteInOwnerTx refuses a write through the base repository while
// tx is a checked transaction's handle (it ran the owner-session check): that
// write would wait on the users row the transaction itself holds. Only an
// untransacted handle (no runner configured) falls back to the base repository.
func refuseBaseWriteInOwnerTx(tx DayLogRepository) error {
	if _, checked := tx.(ownerSessionVersionLocker); checked {
		return errOwnerTxHandleUnsupported
	}
	return nil
}
