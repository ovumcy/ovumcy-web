package services

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/testdb"
	"gorm.io/gorm"
)

// failOIDCIdentityInserts makes the database itself refuse every new
// oidc_identities row until the returned function is called: the fault lands
// after the account's own insert, where no stub can stand in for the rollback.
func failOIDCIdentityInserts(t *testing.T, database *gorm.DB) (restore func()) {
	t.Helper()
	install := []string{
		`CREATE TRIGGER refuse_identity BEFORE INSERT ON oidc_identities BEGIN SELECT RAISE(ABORT, 'injected'); END`,
	}
	remove := `DROP TRIGGER refuse_identity`
	if database.Name() == string(db.DriverPostgres) {
		install = []string{
			`CREATE FUNCTION refuse_identity() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$`,
			`CREATE TRIGGER refuse_identity BEFORE INSERT ON oidc_identities FOR EACH ROW EXECUTE FUNCTION refuse_identity()`,
		}
		remove = `DROP TRIGGER refuse_identity ON oidc_identities`
	}
	for _, statement := range install {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("install the fault: %v", err)
		}
	}
	return func() {
		if err := database.Exec(remove).Error; err != nil {
			t.Fatalf("remove the fault: %v", err)
		}
	}
}

// TestFirstProviderSignInLeavesNoAccountWithoutItsLink drives a first provider
// sign-in that creates its account, on a real database, while the identity row
// cannot be written: nothing of the account may stay, and the same person gets
// in on the next try. An account left without its link would hold the address
// and refuse that person from then on.
func TestFirstProviderSignInLeavesNoAccountWithoutItsLink(t *testing.T) {
	for name, config := range map[string]func(*testing.T) db.Config{
		"sqlite": func(t *testing.T) db.Config {
			return db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "first-sign-in.db")}
		},
		"postgres": func(t *testing.T) db.Config {
			return db.Config{Driver: db.DriverPostgres, PostgresURL: testdb.StartPostgresDSN(t, "ovumcy_first_sign_in_test")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Date(2026, time.September, 27, 10, 0, 0, 0, time.UTC)
			database := newTwoOwnerIntegrationDatabaseWithConfig(t, config(t))
			repositories := db.NewRepositories(database)
			registration := NewRegistrationService(NewAuthService(repositories.Users), repositories.Users, RegistrationModeOpen, nil)
			signIn := func() (OIDCLoginResult, error) {
				return NewOIDCLoginService(&stubOIDCProviderClient{
					enabled: true,
					config:  security.OIDCConfig{Enabled: true, AutoProvision: true},
					exchange: security.OIDCExchangeResult{Claims: security.OIDCClaims{
						Issuer: "https://id.example.com", Subject: "first-sign-in", Email: "new@example.com", EmailVerified: true,
					}},
				}, repositories.OIDCIdentities, repositories.Users, registration).Authenticate(ctx, "code", "verifier", "nonce", now)
			}
			rows := func(model any) int64 {
				t.Helper()
				var count int64
				if err := database.Model(model).Count(&count).Error; err != nil {
					t.Fatalf("count %T: %v", model, err)
				}
				return count
			}

			restore := failOIDCIdentityInserts(t, database)
			if result, err := signIn(); err == nil {
				t.Fatalf("a sign-in whose link could not be written must fail, got account %d", result.User.ID)
			}
			if users, symptoms := rows(&models.User{}), rows(&models.SymptomType{}); users != 0 || symptoms != 0 {
				t.Errorf("the failed first sign-in left %d accounts and %d symptoms, want none", users, symptoms)
			}

			restore()
			result, err := signIn()
			if err != nil {
				t.Fatalf("the same person's next try must get in: %v", err)
			}
			if !result.AutoProvisioned || !result.NewlyLinked {
				t.Errorf("next try: AutoProvisioned = %v, NewlyLinked = %v, want both", result.AutoProvisioned, result.NewlyLinked)
			}
			identity, found, err := repositories.OIDCIdentities.FindByIssuerSubject(ctx, "https://id.example.com", "first-sign-in")
			if err != nil || !found || identity.UserID != result.User.ID {
				t.Fatalf("identity = %+v (found %v, err %v), want one of account %d", identity, found, err, result.User.ID)
			}
			if users, symptoms := rows(&models.User{}), rows(&models.SymptomType{}); users != 1 || symptoms != int64(len(BuiltinSymptomRecordsForUser(0))) {
				t.Errorf("after the next try: %d accounts and %d symptoms, want 1 and the built-in set", users, symptoms)
			}

			returning, err := signIn()
			if err != nil || returning.User.ID != result.User.ID || returning.NewlyLinked || returning.AutoProvisioned {
				t.Fatalf("a later sign-in must find the linked account %d, got %+v (err %v)", result.User.ID, returning.User.ID, err)
			}
		})
	}
}
