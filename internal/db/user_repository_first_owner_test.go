package db

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

func firstOwnerTestUser(index int) *models.User {
	return &models.User{
		Email:            fmt.Sprintf("first-%d@example.com", index),
		PasswordHash:     "hash",
		RecoveryCodeHash: "recovery",
		Role:             models.RoleOwner,
		CycleLength:      models.DefaultCycleLength,
		PeriodLength:     models.DefaultPeriodLength,
		AutoPeriodFill:   true,
		CreatedAt:        time.Now().UTC(),
	}
}

// signUpFirstOwner is the first-owner web sign-up's own write.
func signUpFirstOwner(repo *UserRepository, user *models.User) error {
	pickup := models.RegisterPickupToken{Nonce: "pickup-" + user.Email, ExpiresAt: time.Now().UTC().Add(5 * time.Minute)}
	return repo.CreateUserWithSymptomsAndPickup(context.Background(), user, nil, pickup, true)
}

// assertOnlyOneFirstOwnerLands races first sign-ups on an empty instance
// (WEB-616): exactly one lands, every other is refused as AccountsExistError or
// a lock/serialization fault, and the table ends with one account.
func assertOnlyOneFirstOwnerLands(t *testing.T, repo *UserRepository) {
	t.Helper()
	const racers = 6
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		landed  int
		refused int
	)
	start := make(chan struct{})
	for index := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := signUpFirstOwner(repo, firstOwnerTestUser(index))
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				landed++
			} else if errors.As(err, new(AccountsExistError)) {
				refused++
			}
		}()
	}
	close(start)
	wg.Wait()

	count, err := repo.CountUsers(context.Background())
	if err != nil {
		t.Fatalf("count users: %v", err)
	}
	if landed != 1 || count != 1 {
		t.Fatalf("racing first sign-ups: landed=%d refused=%d accounts=%d; want exactly one", landed, refused, count)
	}

	err = signUpFirstOwner(repo, firstOwnerTestUser(racers))
	var exists AccountsExistError
	if !errors.As(err, &exists) || !exists.AccountsAlreadyExist() || err.Error() != "an account already exists" {
		t.Fatalf("a first-owner insert beside an account: want AccountsExistError, got %v", err)
	}
	if err := repo.CreateUserWithSymptoms(context.Background(), firstOwnerTestUser(racers+1), nil); err != nil {
		t.Fatalf("the ungated insert (open mode, users create) must still add an owner: %v", err)
	}
}

func TestFirstOnlyCreationAdmitsOnlyOneRacingSignUpSQLite(t *testing.T) {
	assertOnlyOneFirstOwnerLands(t, openRegistrationRepositoryForTest(t))
}

// A failed emptiness read must refuse the insert, never read as an empty instance.
func TestFirstOnlyCreationRefusesWhenTheCountFails(t *testing.T) {
	repo := openRegistrationRepositoryForTest(t)
	if err := repo.database.Exec("ALTER TABLE users RENAME TO users_moved").Error; err != nil {
		t.Fatalf("rename users: %v", err)
	}
	err := signUpFirstOwner(repo, firstOwnerTestUser(0))
	if err == nil || errors.As(err, new(AccountsExistError)) {
		t.Fatalf("want the count fault, got %v", err)
	}
}

func TestFirstOnlyCreationAdmitsOnlyOneRacingSignUpPostgres(t *testing.T) {
	config := startPostgresTestConfig(t)
	assertOnlyOneFirstOwnerLands(t, NewUserRepository(openPostgresForMigrationBootstrapTest(t, config)))
}
