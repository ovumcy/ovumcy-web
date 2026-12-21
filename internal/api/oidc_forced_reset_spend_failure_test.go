package api

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// interceptRecoveryCodeSpend runs act inside the write that spends the
// recovery code, once, before the row is updated.
func interceptRecoveryCodeSpend(t *testing.T, database *gorm.DB, act func(tx *gorm.DB)) {
	t.Helper()
	fired := false
	err := database.Callback().Update().Before("gorm:update").Register("test:intercept_recovery_code_spend", func(tx *gorm.DB) {
		values, ok := tx.Statement.Dest.(map[string]any)
		if fired || !ok {
			return
		}
		if _, spends := values["recovery_code_hash"]; !spends {
			return
		}
		fired = true
		act(tx)
	})
	if err != nil {
		t.Fatalf("register update callback: %v", err)
	}
}

// TestOIDCForcedResetChallengeRefusesWhenTheRecoveryCodeSpendFails pins the
// two ways the spend of a verified recovery code can fail: a revocation that
// lands between the read and the spend expires the challenge, any other write
// failure answers an internal error, and neither mints a reset token nor
// clears the code.
func TestOIDCForcedResetChallengeRefusesWhenTheRecoveryCodeSpendFails(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		act        func(userID uint) func(tx *gorm.DB)
		wantStatus int
		wantKey    string
	}{
		"session version moved": {
			act: func(userID uint) func(tx *gorm.DB) {
				return func(tx *gorm.DB) {
					if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET auth_session_version = auth_session_version + 1 WHERE id = ?", userID).Error; err != nil {
						_ = tx.AddError(err)
					}
				}
			},
			wantStatus: http.StatusUnauthorized,
			wantKey:    "totp session expired",
		},
		"write failed": {
			act: func(uint) func(tx *gorm.DB) {
				return func(tx *gorm.DB) { _ = tx.AddError(errors.New("forced write failure")) }
			},
			wantStatus: http.StatusInternalServerError,
			wantKey:    "totp internal error",
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newForcedOIDCResetChallenge(t)
			pending := f.pendingFromCallback(t)
			priorHash := f.storedUser(t).RecoveryCodeHash
			interceptRecoveryCodeSpend(t, f.database, testCase.act(f.user.ID))

			assertForcedResetChallengeRefused(t, f.submit(t, pending, f.recoveryCode), testCase.wantStatus, testCase.wantKey)

			var stored models.User
			if err := f.database.First(&stored, f.user.ID).Error; err != nil {
				t.Fatalf("reload user: %v", err)
			}
			// Equal, not merely non-empty: a spend that cleared the code and a
			// re-mint that replaced it would also leave a hash behind.
			if priorHash == "" || stored.RecoveryCodeHash != priorHash {
				t.Fatal("expected the owner's recovery code to survive a refused spend unchanged")
			}
		})
	}
}
