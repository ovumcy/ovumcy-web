package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// ASVS V2.3.3 (WEB-657): a step that fails half-way leaves nothing behind.

func refuseInsertsInto(t *testing.T, database *gorm.DB, table string) (allow func()) {
	t.Helper()
	create := []string{`CREATE TRIGGER refuse_insert BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'injected'); END`}
	drop := `DROP TRIGGER refuse_insert`
	if database.Name() == string(DriverPostgres) {
		create = []string{
			`CREATE FUNCTION refuse_insert() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$ LANGUAGE plpgsql`,
			`CREATE TRIGGER refuse_insert BEFORE INSERT ON ` + table + ` FOR EACH ROW EXECUTE FUNCTION refuse_insert()`,
		}
		drop = `DROP TRIGGER refuse_insert ON ` + table
	}
	for _, statement := range create {
		if err := database.Exec(statement).Error; err != nil {
			t.Fatalf("install the fault on %s: %v", table, err)
		}
	}
	return func() {
		t.Helper()
		if err := database.Exec(drop).Error; err != nil {
			t.Fatalf("remove the fault on %s: %v", table, err)
		}
	}
}

func countRows(t *testing.T, database *gorm.DB, model any) int64 {
	t.Helper()
	var count int64
	if err := database.Model(model).Count(&count).Error; err != nil {
		t.Fatalf("count %T: %v", model, err)
	}
	return count
}

func TestASVS_V2_3_3_ASignUpWhosePickupCannotBeStoredCreatesNoAccountSQLite(t *testing.T) {
	assertSignUpAndPickupLandTogether(t, openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "sign-up-rollback.db")))
}

func TestASVS_V2_3_3_ASignUpWhosePickupCannotBeStoredCreatesNoAccountPostgres(t *testing.T) {
	assertSignUpAndPickupLandTogether(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}

func assertSignUpAndPickupLandTogether(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repos := NewRepositories(database)
	pickup := models.RegisterPickupToken{Nonce: "sign-up-nonce", ExpiresAt: time.Now().UTC().Add(5 * time.Minute)}
	symptoms := []models.SymptomType{{Name: "Cramps", Icon: "x"}}

	for _, firstOnly := range []bool{true, false} {
		allow := refuseInsertsInto(t, database, "register_pickup_tokens")
		err := repos.Users.CreateUserWithSymptomsAndPickup(ctx, firstOwnerTestUser(1), symptoms, pickup, firstOnly)
		var refused *RegisterPickupIssueError
		if !errors.As(err, &refused) || !refused.RegisterPickupIssueFailure() || refused.Unwrap() == nil || refused.Error() != "register pickup write failed" {
			t.Fatalf("firstOnly=%t: a sign-up whose pickup was refused = %v, want the pickup failure", firstOnly, err)
		}
		if users, seeded := countRows(t, database, &models.User{}), countRows(t, database, &models.SymptomType{}); users != 0 || seeded != 0 {
			t.Fatalf("firstOnly=%t: the refused sign-up left %d accounts and %d symptoms", firstOnly, users, seeded)
		}
		allow()
		if database.Name() == string(DriverPostgres) {
			if err := database.Exec(`DROP FUNCTION refuse_insert()`).Error; err != nil {
				t.Fatal(err)
			}
		}
	}

	// The same address signs up once the fault is gone, and its pickup resolves
	// to the account created with it.
	owner := firstOwnerTestUser(1)
	if err := repos.Users.CreateUserWithSymptomsAndPickup(ctx, owner, symptoms, pickup, true); err != nil {
		t.Fatalf("sign-up after the fault: %v", err)
	}
	if userID, live, err := repos.RegisterPickupTokens.Peek(ctx, pickup.Nonce, time.Now()); err != nil || !live || userID != owner.ID {
		t.Fatalf("pickup resolves to (%d, %t, %v), want the new account %d", userID, live, err, owner.ID)
	}
}

func TestASVS_V2_3_3_AProviderAccountWhoseIdentityCannotBeStoredIsNotCreatedSQLite(t *testing.T) {
	assertProviderAccountAndIdentityLandTogether(t, openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "provider-rollback.db")))
}

func TestASVS_V2_3_3_AProviderAccountWhoseIdentityCannotBeStoredIsNotCreatedPostgres(t *testing.T) {
	assertProviderAccountAndIdentityLandTogether(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}

// assertProviderAccountAndIdentityLandTogether also holds that the identity is
// bound to the account created with it and never to another one: that is what
// keeps this write from linking an existing account.
func assertProviderAccountAndIdentityLandTogether(t *testing.T, database *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repos := NewRepositories(database)
	symptoms := []models.SymptomType{{Name: "Cramps", Icon: "x"}}
	existing := firstOwnerTestUser(0)
	if err := repos.Users.Create(ctx, existing); err != nil {
		t.Fatalf("existing account: %v", err)
	}
	identity := models.OIDCIdentity{UserID: existing.ID, Issuer: "https://id.example.com", Subject: "provider-sign-in", CreatedAt: time.Now().UTC()}
	refusal := func(name string, err error) {
		t.Helper()
		var refused *OIDCIdentityLinkError
		if !errors.As(err, &refused) || !refused.OIDCIdentityLinkFailure() || refused.Unwrap() == nil || refused.Error() != "oidc identity write failed" {
			t.Fatalf("%s = %v, want the identity failure", name, err)
		}
	}

	allow := refuseInsertsInto(t, database, "oidc_identities")
	refusal("an account whose identity was refused", repos.Users.CreateUserWithSymptomsAndIdentity(ctx, firstOwnerTestUser(1), symptoms, identity, false))
	allow()
	if users, seeded := countRows(t, database, &models.User{}), countRows(t, database, &models.SymptomType{}); users != 1 || seeded != 0 {
		t.Fatalf("the refused creation left %d accounts and %d symptoms, want the existing account alone", users, seeded)
	}

	owner := firstOwnerTestUser(1)
	if err := repos.Users.CreateUserWithSymptomsAndIdentity(ctx, owner, symptoms, identity, false); err != nil {
		t.Fatalf("creation after the fault: %v", err)
	}
	stored, found, err := repos.OIDCIdentities.FindByIssuerSubject(ctx, identity.Issuer, identity.Subject)
	if err != nil || !found || stored.UserID != owner.ID || owner.ID == existing.ID {
		t.Fatalf("identity belongs to account %d (found %t, err %v), want the created account %d", stored.UserID, found, err, owner.ID)
	}

	// The identity already signs somebody in: no second account beside it.
	refusal("an account for a held identity", repos.Users.CreateUserWithSymptomsAndIdentity(ctx, firstOwnerTestUser(2), symptoms, identity, false))
	if users, seeded := countRows(t, database, &models.User{}), countRows(t, database, &models.SymptomType{}); users != 2 || seeded != 1 {
		t.Fatalf("an account for a held identity left %d accounts and %d symptoms, want 2 and 1", users, seeded)
	}
	if err := repos.Users.CreateUserWithSymptomsAndIdentity(ctx, firstOwnerTestUser(3), symptoms, models.OIDCIdentity{Issuer: identity.Issuer, Subject: "first-only"}, true); !errors.As(err, new(AccountsExistError)) {
		t.Fatalf("a first-only creation beside an account: want AccountsExistError, got %v", err)
	}
}

func TestASVS_V2_3_3_AFailedOnboardingCompletionKeepsNoStep2AnswersSQLite(t *testing.T) {
	assertFailedCompletionKeepsNoStep2Answers(t, openSQLiteForMigrationBootstrapTest(t, filepath.Join(t.TempDir(), "onboarding-rollback.db")))
}

func TestASVS_V2_3_3_AFailedOnboardingCompletionKeepsNoStep2AnswersPostgres(t *testing.T) {
	assertFailedCompletionKeepsNoStep2Answers(t, openPostgresForMigrationBootstrapTest(t, startPostgresTestConfig(t)))
}

func assertFailedCompletionKeepsNoStep2Answers(t *testing.T, database *gorm.DB) {
	t.Helper()
	repos := NewRepositories(database)
	onboarding := services.NewOnboardingService(repos.Users)
	onboarding.BindOwnerSessionTx(ownerSessionTxRunner(repos), func(tx services.DayLogRepository) services.OnboardingUserRepository {
		return repos.Users.OnTransactionOf(tx.(*DailyLogRepository))
	})
	userID := createDailyLogTestUser(t, database, "onboarding-rollback@example.com")
	session := services.WithOwnerSession(context.Background(), userID, 1)
	start := time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	answers := services.OnboardingStep2Answers{CycleLength: 35, PeriodLength: 7, AutoPeriodFill: true, IrregularCycle: true, UsageGoal: models.UsageGoalTrying}
	if err := onboarding.SaveStep1(session, userID, start); err != nil {
		t.Fatalf("step 1: %v", err)
	}
	before := loadOnboardingAnswers(t, database, userID)
	if before.CycleLength == answers.CycleLength || before.PeriodLength == answers.PeriodLength {
		t.Fatalf("the fixture already holds the submitted answers: %+v", before)
	}

	allow := refuseInsertsInto(t, database, "daily_logs")
	if err := onboarding.SaveStep2AndComplete(session, userID, answers, now, time.UTC, "en", false); err == nil {
		t.Fatal("a completion whose days were refused reported success")
	}
	after := loadOnboardingAnswers(t, database, userID)
	if after.CycleLength != before.CycleLength || after.PeriodLength != before.PeriodLength || after.AutoPeriodFill != before.AutoPeriodFill ||
		after.IrregularCycle != before.IrregularCycle || after.UsageGoal != before.UsageGoal || after.Completed {
		t.Fatalf("the failed step changed the account: before %+v, after %+v", before, after)
	}
	allow()

	if err := onboarding.SaveStep2AndComplete(session, userID, answers, now, time.UTC, "en", false); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	saved := loadOnboardingAnswers(t, database, userID)
	if !saved.Completed || saved.CycleLength != answers.CycleLength || saved.PeriodLength != answers.PeriodLength {
		t.Fatalf("the retry saved %+v, want %+v", saved, answers)
	}
	if days := countRows(t, database, &models.DailyLog{}); days == 0 {
		t.Fatal("the retry recorded no day of the period")
	}
}
