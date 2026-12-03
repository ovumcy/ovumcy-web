package services

import (
	"context"
	"errors"
	"testing"
)

type recordingOwnerLocker struct {
	DayLogRepository
	gotUserID  uint
	gotVersion int
	err        error
}

func (locker *recordingOwnerLocker) RequireOwnerSessionVersionForUpdate(_ context.Context, userID uint, sessionVersion int) error {
	locker.gotUserID, locker.gotVersion = userID, sessionVersion
	return locker.err
}

func TestOwnerSessionTransactionRefusesWithoutAMatchingCheckedSession(t *testing.T) {
	ran := false
	body := func(DayLogRepository) error { ran = true; return nil }
	runnerOver := func(handle DayLogRepository) DayLogTxRunner {
		return func(ctx context.Context, fn func(DayLogRepository) error) error { return fn(handle) }
	}
	locker := &recordingOwnerLocker{}

	cases := map[string]struct {
		ctx    context.Context
		userID uint
		handle DayLogRepository
	}{
		"no owner session":         {context.Background(), 7, locker},
		"another owner's session":  {WithOwnerSession(context.Background(), 8, 1), 7, locker},
		"zero user id":             {WithOwnerSession(context.Background(), 0, 1), 0, locker},
		"handle without the check": {WithOwnerSession(context.Background(), 7, 1), 7, &stubDayLogRepoNoLocker{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ran = false
			err := withinOwnerSessionTransaction(tc.ctx, runnerOver(tc.handle), tc.userID, body)
			if !errors.Is(err, ErrAuthSessionVersionChanged) || ran {
				t.Fatalf("expected a refusal before the write, got err=%v ran=%v", err, ran)
			}
		})
	}

	t.Run("stale version refused by the locked check", func(t *testing.T) {
		ran = false
		stale := &recordingOwnerLocker{err: ErrAuthSessionVersionChanged}
		err := withinOwnerSessionTransaction(WithOwnerSession(context.Background(), 7, 0), runnerOver(stale), 7, body)
		if !errors.Is(err, ErrAuthSessionVersionChanged) || ran {
			t.Fatalf("expected the locked check's refusal, got err=%v ran=%v", err, ran)
		}
		if stale.gotUserID != 7 || stale.gotVersion != 1 {
			t.Fatalf("expected the check for owner 7 at normalized version 1, got %d/%d", stale.gotUserID, stale.gotVersion)
		}
	})

	t.Run("matching session writes", func(t *testing.T) {
		ran = false
		if err := withinOwnerSessionTransaction(WithOwnerSession(context.Background(), 7, 3), runnerOver(locker), 7, body); err != nil || !ran {
			t.Fatalf("expected the write to run, got err=%v ran=%v", err, ran)
		}
		if locker.gotVersion != 3 {
			t.Fatalf("expected the session's version 3 to be checked, got %d", locker.gotVersion)
		}
	})
}

type stubDayLogRepoNoLocker struct {
	DayLogRepository
}
