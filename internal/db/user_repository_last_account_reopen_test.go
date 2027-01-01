package db

import (
	"context"
	"errors"
	"testing"
)

// TestDeletingTheLastAccountReopensFirstOwnerSignUp pins the current, disclosed
// behaviour: first-owner registration is decided by the account count alone, so
// once the only account is deleted the instance reads as empty again and the
// next sign-up lands as a new first owner. Closing it for good would take a
// persisted marker and is a product decision, not a fix made here.
func TestDeletingTheLastAccountReopensFirstOwnerSignUp(t *testing.T) {
	repo := openRegistrationRepositoryForTest(t)
	ctx := context.Background()

	first := firstOwnerTestUser(0)
	if err := repo.CreateFirstUserWithSymptoms(ctx, first, nil); err != nil {
		t.Fatalf("first owner: %v", err)
	}
	if err := repo.CreateFirstUserWithSymptoms(ctx, firstOwnerTestUser(1), nil); !errors.As(err, new(AccountsExistError)) {
		t.Fatalf("a second sign-up while the account exists must be refused as AccountsExistError, got %v", err)
	}

	if err := repo.DeleteAccountAndRelatedData(ctx, shownAccountForTest(t, repo.database, first.ID)); err != nil {
		t.Fatalf("delete the only account: %v", err)
	}
	count, err := repo.CountUsers(ctx)
	if err != nil || count != 0 {
		t.Fatalf("the instance must read empty after the last account is deleted, got count=%d err=%v", count, err)
	}
	successor := firstOwnerTestUser(2)
	if err := repo.CreateFirstUserWithSymptoms(ctx, successor, nil); err != nil {
		t.Fatalf("first-owner sign-up must be open again after the last account is deleted, got %v", err)
	}
	if successor.ID == 0 {
		t.Fatalf("the new first owner must have been inserted")
	}
}
