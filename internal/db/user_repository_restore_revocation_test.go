package db

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// TestRevokeRestoredAccessReachesEveryAccount pins the restore fence's second
// bulk write (WEB-399, WEB-408) on both dialects: every account's session
// version moves, every stored endpoint is cleared with its delivery mark and an
// advanced revocation epoch, every local password is revoked into the
// OIDC-only shape, and the owners' webhook preferences stay.
func TestRevokeRestoredAccessReachesEveryAccount(t *testing.T) {
	dialects := map[string]func(t *testing.T) *UserRepository{
		"sqlite": openWebhookRepoForTest,
		"postgres": func(t *testing.T) *UserRepository {
			return NewUserRepository(openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
		},
	}
	for name, open := range dialects {
		t.Run(name, func(t *testing.T) {
			repo := open(t)
			ctx := context.Background()
			withHook := createUserForTimezoneTest(t, repo, "restore-revoke-hook@example.com")
			without := createUserForTimezoneTest(t, repo, "restore-revoke-plain@example.com")
			oidcOnly := createUserForTimezoneTest(t, repo, "restore-revoke-oidc@example.com")
			if err := repo.database.Model(&models.User{}).Where("id = ?", withHook.ID).Updates(map[string]any{
				"webhook_enabled":          true,
				"webhook_url":              "sealed-endpoint",
				"webhook_notify_ovulation": false,
				"recovery_code_hash":       "recovery",
			}).Error; err != nil {
				t.Fatalf("store a webhook: %v", err)
			}
			// A legacy passwordless row can still hold a recovery-code hash.
			if err := repo.database.Model(&models.User{}).Where("id = ?", oidcOnly.ID).
				Updates(map[string]any{"password_hash": "", "local_auth_enabled": false, "recovery_code_hash": "legacy-recovery"}).Error; err != nil {
				t.Fatalf("make an OIDC-only account: %v", err)
			}
			// A seed stored with the enabled flag off: only the secret arm of
			// the enrollment predicate matches this row.
			if err := repo.database.Model(&models.User{}).Where("id = ?", without.ID).
				Updates(map[string]any{"totp_secret": "stored-seed", "totp_enabled": false}).Error; err != nil {
				t.Fatalf("store a seed without enabling TOTP: %v", err)
			}
			// A restored TOTP enrollment on the account with the endpoint and an
			// OIDC-only account, two linked identities on the latter and one on
			// the former; the plain account holds neither.
			if err := repo.database.Model(&models.User{}).Where("id IN ?", []uint{withHook.ID, oidcOnly.ID}).Updates(map[string]any{
				"totp_secret": "sealed-seed", "totp_enabled": true, "totp_last_used_step": int64(77),
			}).Error; err != nil {
				t.Fatalf("enrol TOTP: %v", err)
			}
			for _, link := range []models.OIDCIdentity{
				{UserID: withHook.ID, Issuer: "https://idp.example", Subject: "hook"},
				{UserID: oidcOnly.ID, Issuer: "https://idp.example", Subject: "oidc-a"},
				{UserID: oidcOnly.ID, Issuer: "https://idp-two.example", Subject: "oidc-b"},
			} {
				link.CreatedAt = time.Now().UTC()
				if err := repo.database.Create(&link).Error; err != nil {
					t.Fatalf("link an identity: %v", err)
				}
			}
			beforeHook := reloadUserForWebhookRevocationTest(t, repo, withHook.ID)
			beforePlain := reloadUserForWebhookRevocationTest(t, repo, without.ID)

			appState := NewAppStateRepository(repo.database)
			if err := appState.Set(ctx, models.AppStateKeyAuthSessionEpoch, "epoch-before-the-restore"); err != nil {
				t.Fatalf("seed the epoch: %v", err)
			}
			now := time.Now().UTC()
			for _, row := range []any{
				&models.OIDCLogoutState{SessionID: "live", UserID: oidcOnly.ID, EndSessionEndpoint: "https://idp.example/logout", IDTokenHint: "sealed-hint", ExpiresAt: now.Add(time.Hour)},
				&models.OIDCLogoutState{SessionID: "expired", UserID: withHook.ID, EndSessionEndpoint: "https://idp.example/logout", IDTokenHint: "sealed-hint", ExpiresAt: now.Add(-time.Hour)},
				&models.DailyLog{UserID: withHook.ID, Date: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), IsPeriod: true},
				&models.SymptomType{UserID: withHook.ID, Name: "custom", Color: "#AABBCC"},
				&models.CycleDayReminder{UserID: withHook.ID, CycleDay: 15, RemindAtHour: 9},
				&models.RegisterPickupToken{Nonce: "nonce", UserID: withHook.ID, ExpiresAt: now.Add(time.Hour), CreatedAt: now},
				&models.AuthSession{SIDHash: "sid-hash", UserID: withHook.ID, SessionVersion: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)},
				&models.OperatorAction{OccurredAt: now, Command: "users set-email", TargetUserID: &withHook.ID, Outcome: models.OperatorActionOutcomeOK},
			} {
				if err := repo.database.Create(row).Error; err != nil {
					t.Fatalf("seed %T: %v", row, err)
				}
			}
			wantRows := countRowsOfEveryTable(t, repo)
			if wantRows["oidc_identities"] != 3 || wantRows["oidc_logout_states"] != 2 || wantRows["daily_logs"] != 1 {
				t.Fatalf("the seed is not in the tables: %v", wantRows)
			}

			counts, err := repo.RevokeRestoredAccess(ctx, "epoch-after-the-restore")
			if err != nil {
				t.Fatalf("RevokeRestoredAccess: %v", err)
			}
			// The only two tables a restore empties; no other loses or gains a row.
			wantRows["oidc_identities"], wantRows["oidc_logout_states"] = 0, 0
			if rows := countRowsOfEveryTable(t, repo); !maps.Equal(rows, wantRows) {
				t.Fatalf("rows per table after the revocation = %v, want %v", rows, wantRows)
			}
			if stored, found, err := appState.Get(ctx, models.AppStateKeyAuthSessionEpoch); err != nil || !found || stored != "epoch-after-the-restore" {
				t.Fatalf("the revocation must rotate the stored session epoch, got %q (found %t, err %v)", stored, found, err)
			}
			if counts != (models.RestoreRevocationCounts{Sessions: 3, WebhookEndpoints: 1, LocalSignIns: 2, SecondFactors: 3, OIDCIdentities: 3, OIDCLogoutStates: 2}) {
				t.Fatalf("expected 3 sessions, 1 endpoint, 2 passwords, 3 enrollments, 3 identities and 2 provider sign-out records revoked, got %+v", counts)
			}
			var remainingLinks int64
			if err := repo.database.Model(&models.OIDCIdentity{}).Count(&remainingLinks).Error; err != nil || remainingLinks != 0 {
				t.Fatalf("every restored OIDC link must be deleted, %d remain (err %v)", remainingLinks, err)
			}
			for _, id := range []uint{withHook.ID, oidcOnly.ID, without.ID} {
				user := reloadUserForWebhookRevocationTest(t, repo, id)
				if user.TOTPEnabled || user.TOTPSecret != "" || user.TOTPLastUsedStep != 0 {
					t.Fatalf("account %d keeps a restored TOTP enrollment: %+v", id, user)
				}
			}

			afterHook := reloadUserForWebhookRevocationTest(t, repo, withHook.ID)
			afterPlain := reloadUserForWebhookRevocationTest(t, repo, without.ID)
			if afterHook.AuthSessionVersion != beforeHook.AuthSessionVersion+1 || afterPlain.AuthSessionVersion != beforePlain.AuthSessionVersion+1 {
				t.Fatalf("every account's session version must move: hook %d→%d, plain %d→%d",
					beforeHook.AuthSessionVersion, afterHook.AuthSessionVersion, beforePlain.AuthSessionVersion, afterPlain.AuthSessionVersion)
			}
			if legacy := reloadUserForWebhookRevocationTest(t, repo, oidcOnly.ID); legacy.RecoveryCodeHash != "" {
				t.Fatalf("a passwordless row keeps its recovery-code hash: %q", legacy.RecoveryCodeHash)
			}
			for _, user := range []models.User{afterHook, afterPlain} {
				if user.PasswordHash != "" || user.RecoveryCodeHash != "" || user.LocalAuthEnabled {
					t.Fatalf("account %d keeps a restored credential: hash %q, recovery %q, local %t", user.ID, user.PasswordHash, user.RecoveryCodeHash, user.LocalAuthEnabled)
				}
			}
			if afterHook.WebhookEnabled || afterHook.WebhookURL != "" || afterHook.WebhookLastDeliveredAt != nil {
				t.Fatalf("the endpoint must be cleared, got %+v", afterHook)
			}
			if afterHook.WebhookConfigVersion != beforeHook.WebhookConfigVersion+1 {
				t.Fatalf("the revocation epoch must advance: %d→%d", beforeHook.WebhookConfigVersion, afterHook.WebhookConfigVersion)
			}
			if afterHook.WebhookNotifyOvulation {
				t.Fatal("the owner's per-kind opt-in must survive")
			}
			if afterPlain.WebhookConfigVersion != beforePlain.WebhookConfigVersion {
				t.Fatal("an account with no endpoint must not have its webhook epoch moved")
			}
		})
	}
}

// countRowsOfEveryTable takes the tables from the schema, so a table added later
// is counted without anyone listing it here.
func countRowsOfEveryTable(t *testing.T, repo *UserRepository) map[string]int64 {
	t.Helper()
	tables, err := repo.database.Migrator().GetTables()
	if err != nil {
		t.Fatalf("list the tables: %v", err)
	}
	rows := make(map[string]int64, len(tables))
	for _, table := range tables {
		var count int64
		if err := repo.database.Table(table).Count(&count).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		rows[table] = count
	}
	return rows
}

// TestRevokeRestoredAccessWritesNothingWhenAnyStatementFails pins the
// one-transaction claim: a refused password revocation, session bump or
// endpoint clear rolls back every other statement, so the boot retries all of
// them rather than recording a restore it only partly answered.
func TestRevokeRestoredAccessWritesNothingWhenAnyStatementFails(t *testing.T) {
	for _, column := range []string{"password_hash", "auth_session_version", "webhook_url", "totp_secret", "oidc_identities", "oidc_logout_states"} {
		t.Run(column, func(t *testing.T) {
			repo := openWebhookRepoForTest(t)
			user := createUserForTimezoneTest(t, repo, "restore-revoke-refused@example.com")
			if err := repo.database.Model(&models.User{}).Where("id = ?", user.ID).
				Updates(map[string]any{"webhook_enabled": true, "webhook_url": "sealed-endpoint", "totp_secret": "sealed-seed", "totp_enabled": true}).Error; err != nil {
				t.Fatalf("store a webhook: %v", err)
			}
			if err := repo.database.Create(&models.OIDCIdentity{UserID: user.ID, Issuer: "https://idp.example", Subject: "refused", CreatedAt: time.Now().UTC()}).Error; err != nil {
				t.Fatalf("link an identity: %v", err)
			}
			if err := repo.database.Create(&models.OIDCLogoutState{SessionID: "refused", UserID: user.ID, EndSessionEndpoint: "https://idp.example/logout", IDTokenHint: "sealed-hint", ExpiresAt: time.Now().Add(time.Hour).UTC()}).Error; err != nil {
				t.Fatalf("store a provider sign-out record: %v", err)
			}
			// An OIDC-only account too, so the session bump that runs first —
			// over accounts with no password — has a row to be refused on.
			oidcOnly := createUserForTimezoneTest(t, repo, "restore-revoke-refused-oidc@example.com")
			if err := repo.database.Model(&models.User{}).Where("id = ?", oidcOnly.ID).
				Updates(map[string]any{"password_hash": "", "local_auth_enabled": false}).Error; err != nil {
				t.Fatalf("make an OIDC-only account: %v", err)
			}
			before := reloadUserForWebhookRevocationTest(t, repo, user.ID)
			trigger := `CREATE TRIGGER refuse_` + column + ` BEFORE UPDATE OF ` + column + ` ON users BEGIN SELECT RAISE(ABORT, 'refused'); END`
			if strings.HasPrefix(column, "oidc_") {
				trigger = `CREATE TRIGGER refuse_` + column + ` BEFORE DELETE ON ` + column + ` BEGIN SELECT RAISE(ABORT, 'refused'); END`
			}
			if err := repo.database.Exec(trigger).Error; err != nil {
				t.Fatalf("create the trigger: %v", err)
			}
			rowsBefore := countRowsOfEveryTable(t, repo)

			appState := NewAppStateRepository(repo.database)
			if err := appState.Set(context.Background(), models.AppStateKeyAuthSessionEpoch, "epoch-before-the-restore"); err != nil {
				t.Fatalf("seed the epoch: %v", err)
			}

			counts, err := repo.RevokeRestoredAccess(context.Background(), "epoch-after-the-restore")
			if err == nil {
				t.Fatal("a refused statement must surface as an error")
			}
			if stored, _, err := appState.Get(context.Background(), models.AppStateKeyAuthSessionEpoch); err != nil || stored != "epoch-before-the-restore" {
				t.Fatalf("a failed revocation must leave the session epoch as it was, got %q (err %v)", stored, err)
			}
			if counts != (models.RestoreRevocationCounts{}) {
				t.Fatalf("a failed revocation must report no counts, got %+v", counts)
			}
			delete(rowsBefore, "app_state") // the epoch above was seeded after the count
			rowsAfter := countRowsOfEveryTable(t, repo)
			delete(rowsAfter, "app_state")
			if !maps.Equal(rowsAfter, rowsBefore) {
				t.Fatalf("a failed revocation must delete nothing: before %v, after %v", rowsBefore, rowsAfter)
			}
			after := reloadUserForWebhookRevocationTest(t, repo, user.ID)
			if after.AuthSessionVersion != before.AuthSessionVersion || after.WebhookURL != before.WebhookURL ||
				after.PasswordHash != before.PasswordHash || after.LocalAuthEnabled != before.LocalAuthEnabled ||
				after.TOTPSecret != before.TOTPSecret || after.TOTPEnabled != before.TOTPEnabled {
				t.Fatalf("a failed revocation must leave the row as it was: before %+v, after %+v", before, after)
			}
		})
	}
}

// TestRevokeRestoredAccessRefusesABlankSessionEpoch pins that the rotation
// cannot be skipped by passing nothing: a blank epoch is refused before any
// account is touched, so a restore boot never revokes without rotating.
func TestRevokeRestoredAccessRefusesABlankSessionEpoch(t *testing.T) {
	repo := openWebhookRepoForTest(t)
	user := createUserForTimezoneTest(t, repo, "restore-revoke-blank-epoch@example.com")
	before := reloadUserForWebhookRevocationTest(t, repo, user.ID)

	for _, blank := range []string{"", "  "} {
		if _, err := repo.RevokeRestoredAccess(context.Background(), blank); err == nil {
			t.Fatalf("a blank epoch %q must be refused", blank)
		}
	}
	after := reloadUserForWebhookRevocationTest(t, repo, user.ID)
	if after.AuthSessionVersion != before.AuthSessionVersion || after.PasswordHash != before.PasswordHash {
		t.Fatalf("a refused revocation must write nothing: before %+v, after %+v", before, after)
	}
}

// TestRevokeRestoredAccessWritesNothingWhenTheSecondFactorCountFails pins that
// the TOTP count taken before the bumping statements is an error path, not a
// best-effort number: a store that cannot answer it must not revoke anything
// or rotate the session epoch, so the boot retries the whole revocation.
func TestRevokeRestoredAccessWritesNothingWhenTheSecondFactorCountFails(t *testing.T) {
	repo := openWebhookRepoForTest(t)
	user := createUserForTimezoneTest(t, repo, "restore-revoke-count-refused@example.com")
	before := reloadUserForWebhookRevocationTest(t, repo, user.ID)

	appState := NewAppStateRepository(repo.database)
	if err := appState.Set(context.Background(), models.AppStateKeyAuthSessionEpoch, "epoch-before-the-restore"); err != nil {
		t.Fatalf("seed the epoch: %v", err)
	}
	// The epoch write that runs first succeeds; the count then names a column
	// that no longer exists.
	if err := repo.database.Exec(`ALTER TABLE users RENAME COLUMN totp_secret TO totp_secret_unreadable`).Error; err != nil {
		t.Fatalf("rename the counted column: %v", err)
	}

	counts, err := repo.RevokeRestoredAccess(context.Background(), "epoch-after-the-restore")
	if err == nil || !strings.Contains(err.Error(), "totp_secret") {
		t.Fatalf("an unanswerable second-factor count must surface its own error, got %v", err)
	}
	if counts != (models.RestoreRevocationCounts{}) {
		t.Fatalf("a failed revocation must report no counts, got %+v", counts)
	}
	if stored, _, err := appState.Get(context.Background(), models.AppStateKeyAuthSessionEpoch); err != nil || stored != "epoch-before-the-restore" {
		t.Fatalf("a failed count must leave the session epoch as it was, got %q (err %v)", stored, err)
	}
	var after models.User
	if err := repo.database.Select("auth_session_version", "password_hash").First(&after, user.ID).Error; err != nil {
		t.Fatalf("reload the account: %v", err)
	}
	if after.AuthSessionVersion != before.AuthSessionVersion || after.PasswordHash != before.PasswordHash {
		t.Fatalf("a failed count must leave the row as it was: before %+v, after %+v", before, after)
	}
}

func reloadUserForWebhookRevocationTest(t *testing.T, repo *UserRepository, userID uint) models.User {
	t.Helper()
	var user models.User
	if err := repo.database.First(&user, userID).Error; err != nil {
		t.Fatalf("reload user %d: %v", userID, err)
	}
	return user
}
