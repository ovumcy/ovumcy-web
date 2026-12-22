package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

type stubOperatorUserRepo struct {
	listUsers       []models.OperatorUserSummary
	listErr         error
	user            models.User
	found           bool
	findErr         error
	deleteErr       error
	deletedUserID   uint
	deleteWasCalled bool
	createErr       error
	createWasCalled bool
	createdUser     *models.User
	createdSymptoms []models.SymptomType
	existsTaken     bool
	existsErr       error
	existsEmail     string
	existsExcluded  uint
	setEmailChanged bool
	setEmailErr     error
	setEmailUserID  uint
	setEmailFrom    string
	setEmailTo      string
	// findAllByEmailUsers overrides the single-row [stub.user] shape
	// FindAllByNormalizedEmail otherwise derives from stub.found, for the one
	// case that shape cannot express: more than one row on the same address.
	findAllByEmailUsers []models.User
	// createEmailTaken and createExistsErr answer CreateOwner's pre-insert
	// existence check, kept apart from the set-email check above.
	createEmailTaken bool
	createExistsErr  error
}

func (stub *stubOperatorUserRepo) ExistsByNormalizedEmail(context.Context, string) (bool, error) {
	return stub.createEmailTaken, stub.createExistsErr
}

func (stub *stubOperatorUserRepo) ListOperatorUserSummaries(context.Context) ([]models.OperatorUserSummary, error) {
	if stub.listErr != nil {
		return nil, stub.listErr
	}
	return stub.listUsers, nil
}

func (stub *stubOperatorUserRepo) FindAllByNormalizedEmail(context.Context, string) ([]models.User, error) {
	if stub.findErr != nil {
		return nil, stub.findErr
	}
	if stub.findAllByEmailUsers != nil {
		return stub.findAllByEmailUsers, nil
	}
	if stub.found {
		return []models.User{stub.user}, nil
	}
	return nil, nil
}

func (stub *stubOperatorUserRepo) FindByIDOptional(context.Context, uint) (models.User, bool, error) {
	if stub.findErr != nil {
		return models.User{}, false, stub.findErr
	}
	return stub.user, stub.found, nil
}

func (stub *stubOperatorUserRepo) ExistsByNormalizedEmailExcludingUser(_ context.Context, email string, excludeUserID uint) (bool, error) {
	stub.existsEmail = email
	stub.existsExcluded = excludeUserID
	return stub.existsTaken, stub.existsErr
}

func (stub *stubOperatorUserRepo) SetUserEmailByIDAndRevokeSessions(_ context.Context, userID uint, fromEmail string, toEmail string) (bool, error) {
	stub.setEmailUserID = userID
	stub.setEmailFrom = fromEmail
	stub.setEmailTo = toEmail
	return stub.setEmailChanged, stub.setEmailErr
}

func (stub *stubOperatorUserRepo) DeleteAccountAndRelatedData(ctx context.Context, userID uint) error {
	stub.deleteWasCalled = true
	stub.deletedUserID = userID
	return stub.deleteErr
}

func (stub *stubOperatorUserRepo) CreateUserWithSymptoms(_ context.Context, user *models.User, symptoms []models.SymptomType) error {
	stub.createWasCalled = true
	stub.createdUser = user
	stub.createdSymptoms = symptoms
	if stub.createErr != nil {
		return stub.createErr
	}
	user.ID = 1
	return nil
}

type stubOwnerBuilder struct {
	user models.User
	code string
	err  error

	localSignInEnabled bool
}

func (stub *stubOwnerBuilder) BuildOwnerUserWithRecovery(email string, _ string, localSignInEnabled bool, _ time.Time) (models.User, string, error) {
	stub.localSignInEnabled = localSignInEnabled
	if stub.err != nil {
		return models.User{}, "", stub.err
	}
	user := stub.user
	user.Email = email
	return user, stub.code, nil
}

type fakeUniqueConstraintError struct{}

func (fakeUniqueConstraintError) Error() string            { return "UNIQUE constraint failed: users.email" }
func (fakeUniqueConstraintError) UniqueConstraint() string { return "users.email" }

func TestOperatorUserServiceListUsers(t *testing.T) {
	t.Parallel()

	service := NewOperatorUserService(&stubOperatorUserRepo{
		listUsers: []models.OperatorUserSummary{
			{ID: 1, Email: "owner@example.com", Role: models.RoleOwner},
		},
	}, nil)

	users, err := service.ListUsers(context.Background())
	if err != nil {
		t.Fatalf("ListUsers() unexpected error: %v", err)
	}
	if len(users) != 1 || users[0].Email != "owner@example.com" {
		t.Fatalf("expected list to contain owner@example.com, got %#v", users)
	}
}

func TestOperatorUserServiceGetUserByEmailNormalizesInput(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.March, 15, 9, 0, 0, 0, time.UTC)
	service := NewOperatorUserService(&stubOperatorUserRepo{
		user: models.User{
			ID:                  7,
			DisplayName:         "Owner",
			Email:               "owner@example.com",
			Role:                models.RoleOwner,
			OnboardingCompleted: true,
			CreatedAt:           now,
		},
		found: true,
	}, nil)

	user, err := service.GetUserByEmail(context.Background(), " Owner@Example.com ")
	if err != nil {
		t.Fatalf("GetUserByEmail() unexpected error: %v", err)
	}
	if user.ID != 7 || user.Email != "owner@example.com" || user.DisplayName != "Owner" {
		t.Fatalf("unexpected user summary: %#v", user)
	}
}

// TestOperatorUserServiceGetUserByEmailRefusesAnAmbiguousAddress pins the
// shared resolveUniqueUserByEmail behaviour at this call site: two rows on
// one mailbox (the shape RenormalizeUserEmail leaves standing) must be
// refused, naming both ids, rather than resolved to whichever the repository
// happens to return first. DeleteUserByEmail inherits this because it calls
// GetUserByEmail.
func TestOperatorUserServiceGetUserByEmailRefusesAnAmbiguousAddress(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{
		findAllByEmailUsers: []models.User{
			{ID: 5, Email: "owner@example.com"},
			{ID: 18, Email: "owner@example.com"},
		},
	}
	service := NewOperatorUserService(repo, nil)

	_, err := service.GetUserByEmail(context.Background(), "owner@example.com")
	var ambiguous *AmbiguousEmailError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("expected *AmbiguousEmailError, got %v", err)
	}
	if got, want := ambiguous.IDs, []uint{5, 18}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("expected ambiguous ids %v, got %v", want, got)
	}

	if _, err := service.DeleteUserByEmail(context.Background(), "owner@example.com"); !errors.As(err, &ambiguous) {
		t.Fatalf("expected DeleteUserByEmail to inherit the ambiguity refusal, got %v", err)
	}
	if repo.deleteWasCalled {
		t.Fatal("did not expect a delete write on an ambiguous address")
	}
}

func TestOperatorUserServiceDeleteUserByEmail(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{
		user:  models.User{ID: 9, Email: "owner@example.com", Role: models.RoleOwner},
		found: true,
	}
	service := NewOperatorUserService(repo, nil)

	user, err := service.DeleteUserByEmail(context.Background(), "owner@example.com")
	if err != nil {
		t.Fatalf("DeleteUserByEmail() unexpected error: %v", err)
	}
	if !repo.deleteWasCalled || repo.deletedUserID != 9 {
		t.Fatalf("expected delete for user id 9, got called=%t id=%d", repo.deleteWasCalled, repo.deletedUserID)
	}
	if user.ID != 9 || user.Email != "owner@example.com" {
		t.Fatalf("unexpected deleted user summary: %#v", user)
	}
}

func TestOperatorUserServiceDeleteUserByEmailErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		repo *stubOperatorUserRepo
		err  error
	}{
		{
			name: "invalid email",
			repo: &stubOperatorUserRepo{},
			err:  ErrOperatorUserEmailInvalid,
		},
		{
			name: "not found",
			repo: &stubOperatorUserRepo{},
			err:  ErrOperatorUserNotFound,
		},
		{
			name: "delete failed",
			repo: &stubOperatorUserRepo{
				user:      models.User{ID: 10, Email: "owner@example.com"},
				found:     true,
				deleteErr: errors.New("db down"),
			},
			err: ErrOperatorUserDeleteFailed,
		},
	}

	for _, testCase := range testCases {

		t.Run(testCase.name, func(t *testing.T) {
			service := NewOperatorUserService(testCase.repo, nil)
			_, err := service.DeleteUserByEmail(context.Background(), "not-an-email")
			if testCase.name != "invalid email" {
				_, err = service.DeleteUserByEmail(context.Background(), "owner@example.com")
			}
			if !errors.Is(err, testCase.err) {
				t.Fatalf("expected error %v, got %v", testCase.err, err)
			}
		})
	}
}

func TestOperatorUserServiceCreateOwnerProvisionsOwnerWithSymptoms(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{}
	builder := &stubOwnerBuilder{
		user: models.User{Role: models.RoleOwner, AuthSessionVersion: 1},
		code: "OVUM-AAAA-BBBB-CCCC",
	}
	service := NewOperatorUserService(repo, builder)

	summary, recoveryCode, err := service.CreateOwner(context.Background(), " Owner@Example.com ", "StrongPass1", true, time.Now().UTC(), nil)
	if err != nil {
		t.Fatalf("CreateOwner() unexpected error: %v", err)
	}
	if !repo.createWasCalled {
		t.Fatal("expected CreateUserWithSymptoms to be called")
	}
	if recoveryCode != "OVUM-AAAA-BBBB-CCCC" {
		t.Fatalf("expected recovery code to be returned, got %q", recoveryCode)
	}
	if summary.Email != "owner@example.com" {
		t.Fatalf("expected normalized email, got %q", summary.Email)
	}
	if len(repo.createdSymptoms) == 0 {
		t.Fatal("expected built-in symptoms to be seeded")
	}
	if repo.createdUser == nil || repo.createdUser.Role != models.RoleOwner {
		t.Fatalf("expected owner role on created user, got %#v", repo.createdUser)
	}
}

func TestOperatorUserServiceCreateOwnerAllowsMultipleOwners(t *testing.T) {
	t.Parallel()

	// Household self-hosting: creating a second independent owner is allowed.
	// Only a duplicate email is rejected (by the unique index — see next test).
	repo := &stubOperatorUserRepo{}
	builder := &stubOwnerBuilder{user: models.User{Role: models.RoleOwner}, code: "OVUM-DDDD-EEEE-FFFF"}
	service := NewOperatorUserService(repo, builder)

	summary, _, err := service.CreateOwner(context.Background(), "daughter@example.com", "StrongPass1", true, time.Now().UTC(), nil)
	if err != nil {
		t.Fatalf("CreateOwner() unexpected error for a second owner: %v", err)
	}
	if !repo.createWasCalled {
		t.Fatal("expected the second owner account to be created")
	}
	if summary.Email != "daughter@example.com" {
		t.Fatalf("expected normalized email, got %q", summary.Email)
	}
}

func TestOperatorUserServiceCreateOwnerMapsDuplicateEmail(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{createErr: fakeUniqueConstraintError{}}
	builder := &stubOwnerBuilder{user: models.User{Role: models.RoleOwner}, code: "OVUM-AAAA-BBBB-CCCC"}
	service := NewOperatorUserService(repo, builder)

	_, _, err := service.CreateOwner(context.Background(), "owner@example.com", "StrongPass1", true, time.Now().UTC(), nil)
	if !errors.Is(err, ErrOperatorUserEmailExists) {
		t.Fatalf("expected ErrOperatorUserEmailExists from a duplicate email, got %v", err)
	}
}

func TestOperatorUserServiceCreateOwnerWrapsBuilderError(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{}
	builder := &stubOwnerBuilder{err: errors.New("hash failure")}
	service := NewOperatorUserService(repo, builder)

	_, _, err := service.CreateOwner(context.Background(), "owner@example.com", "StrongPass1", true, time.Now().UTC(), nil)
	if !errors.Is(err, ErrOperatorUserCreateFailed) {
		t.Fatalf("expected ErrOperatorUserCreateFailed from builder error, got %v", err)
	}
	if repo.createWasCalled {
		t.Fatal("expected no persistence when the builder fails")
	}
}

func TestOperatorUserServiceCreateOwnerWrapsPersistenceError(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{createErr: errors.New("db unavailable")}
	builder := &stubOwnerBuilder{user: models.User{Role: models.RoleOwner}, code: "OVUM-AAAA-BBBB-CCCC"}
	service := NewOperatorUserService(repo, builder)

	_, _, err := service.CreateOwner(context.Background(), "owner@example.com", "StrongPass1", true, time.Now().UTC(), nil)
	if !errors.Is(err, ErrOperatorUserCreateFailed) {
		t.Fatalf("expected ErrOperatorUserCreateFailed from a non-unique persistence error, got %v", err)
	}
}

// TestOperatorUserServiceCreateOwnerKeepsTheFenceOutcomeInTheChain: the CLI
// tells a half-advanced fence from a refusal by errors.Is on this error, so the
// persistence error must stay wrapped, not flattened into text.
func TestOperatorUserServiceCreateOwnerKeepsTheFenceOutcomeInTheChain(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{createErr: fmt.Errorf("commit: %w", ErrCalendarFeedFenceHalfAdvanced)}
	builder := &stubOwnerBuilder{user: models.User{Role: models.RoleOwner}, code: "OVUM-AAAA-BBBB-CCCC"}
	service := NewOperatorUserService(repo, builder)

	_, _, err := service.CreateOwner(context.Background(), "owner@example.com", "StrongPass1", true, time.Now().UTC(), nil)
	if !errors.Is(err, ErrOperatorUserCreateFailed) || !errors.Is(err, ErrCalendarFeedFenceHalfAdvanced) {
		t.Fatalf("expected both ErrOperatorUserCreateFailed and ErrCalendarFeedFenceHalfAdvanced in the chain, got %v", err)
	}
}

// TestOperatorUserServiceCreateOwnerAnswersATakenAddressBeforeTheGate: an
// existing address creates nothing, so neither the fence gate nor the insert
// runs, and a --skip-if-exists re-run needs no fence.
func TestOperatorUserServiceCreateOwnerAnswersATakenAddressBeforeTheGate(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{createEmailTaken: true}
	builder := &stubOwnerBuilder{user: models.User{Role: models.RoleOwner}, code: "OVUM-AAAA-BBBB-CCCC"}
	service := NewOperatorUserService(repo, builder)

	gateRan := false
	_, _, err := service.CreateOwner(context.Background(), "owner@example.com", "StrongPass1", true, time.Now().UTC(), func(context.Context) error {
		gateRan = true
		return nil
	})
	if !errors.Is(err, ErrOperatorUserEmailExists) {
		t.Fatalf("expected ErrOperatorUserEmailExists, got %v", err)
	}
	if gateRan || repo.createWasCalled {
		t.Fatalf("a taken address must run neither the gate (%v) nor the insert (%v)", gateRan, repo.createWasCalled)
	}
}

func TestOperatorUserServiceCreateOwnerRefusesWhenTheExistenceCheckFails(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{createExistsErr: errors.New("db unavailable")}
	builder := &stubOwnerBuilder{user: models.User{Role: models.RoleOwner}, code: "OVUM-AAAA-BBBB-CCCC"}
	service := NewOperatorUserService(repo, builder)

	gateRan := false
	_, _, err := service.CreateOwner(context.Background(), "owner@example.com", "StrongPass1", true, time.Now().UTC(), func(context.Context) error {
		gateRan = true
		return nil
	})
	if !errors.Is(err, ErrOperatorUserCreateFailed) {
		t.Fatalf("expected ErrOperatorUserCreateFailed, got %v", err)
	}
	if gateRan || repo.createWasCalled {
		t.Fatalf("a failed existence read must run neither the gate (%v) nor the insert (%v)", gateRan, repo.createWasCalled)
	}
}

func TestOperatorUserServiceCreateOwnerValidatesInput(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		email    string
		password string
		want     error
	}{
		{name: "invalid email", email: "not-an-email", password: "StrongPass1", want: ErrOperatorUserEmailInvalid},
		{name: "empty email", email: "  ", password: "StrongPass1", want: ErrOperatorUserEmailRequired},
		{name: "weak password", email: "owner@example.com", password: "weak", want: ErrOperatorUserPasswordWeak},
		{name: "too long password", email: "owner@example.com", password: "A1" + strings.Repeat("b", maxPasswordRunes-1), want: ErrOperatorUserPasswordTooLong},
		{name: "common password", email: "owner@example.com", password: "Password1", want: ErrOperatorUserPasswordTooCommon},
		{name: "padded common password", email: "owner@example.com", password: " Password1 ", want: ErrOperatorUserPasswordTooCommon},
	}

	for _, testCase := range testCases {

		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			repo := &stubOperatorUserRepo{}
			service := NewOperatorUserService(repo, &stubOwnerBuilder{})
			_, _, err := service.CreateOwner(context.Background(), testCase.email, testCase.password, true, time.Now().UTC(), nil)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("expected %v, got %v", testCase.want, err)
			}
			if repo.createWasCalled {
				t.Fatal("expected no creation on validation failure")
			}
		})
	}
}

func TestOperatorUserServiceSetEmailByIDWritesTheCanonicalAddress(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{
		user:            models.User{ID: 9, Email: "second account <dup@example.com>", Role: models.RoleOwner},
		found:           true,
		setEmailChanged: true,
	}
	service := NewOperatorUserService(repo, nil)

	before, after, err := service.SetEmailByID(context.Background(), 9, "  Second@Example.com ", nil)
	if err != nil {
		t.Fatalf("SetEmailByID() unexpected error: %v", err)
	}
	if repo.setEmailUserID != 9 || repo.setEmailFrom != "second account <dup@example.com>" || repo.setEmailTo != "second@example.com" {
		t.Fatalf("unexpected write: id=%d from=%q to=%q", repo.setEmailUserID, repo.setEmailFrom, repo.setEmailTo)
	}
	// The uniqueness pre-check must exclude the row being repaired, or a
	// case-only correction would report itself as the conflict.
	if repo.existsEmail != "second@example.com" || repo.existsExcluded != 9 {
		t.Fatalf("unexpected uniqueness probe: email=%q excluded=%d", repo.existsEmail, repo.existsExcluded)
	}
	if before.Email != "second account <dup@example.com>" || after.Email != "second@example.com" || after.ID != before.ID {
		t.Fatalf("unexpected summaries: before=%#v after=%#v", before, after)
	}
}

func TestOperatorUserServiceSetEmailByIDLeavesAnUnchangedAddressAlone(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{
		user:            models.User{ID: 9, Email: "owner@example.com", Role: models.RoleOwner},
		found:           true,
		setEmailChanged: true,
	}
	service := NewOperatorUserService(repo, nil)

	before, after, err := service.SetEmailByID(context.Background(), 9, " Owner@Example.com ", nil)
	if err != nil {
		t.Fatalf("SetEmailByID() unexpected error: %v", err)
	}
	if repo.setEmailUserID != 0 || repo.setEmailTo != "" {
		t.Fatalf("a no-op repair must not reach the write: id=%d to=%q", repo.setEmailUserID, repo.setEmailTo)
	}
	if before.Email != "owner@example.com" || after.Email != before.Email {
		t.Fatalf("unexpected summaries: before=%#v after=%#v", before, after)
	}
}

func TestOperatorUserServiceSetEmailByIDErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		userID uint
		email  string
		repo   *stubOperatorUserRepo
		want   error
	}{
		{name: "missing id", userID: 0, email: "owner@example.com", repo: &stubOperatorUserRepo{}, want: ErrOperatorUserIDRequired},
		{name: "unknown id", userID: 9, email: "owner@example.com", repo: &stubOperatorUserRepo{}, want: ErrOperatorUserNotFound},
		{
			name: "decorated address", userID: 9, email: "jane doe <jane@example.com>",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true},
			want: ErrOperatorUserEmailInvalid,
		},
		{
			name: "address already taken", userID: 9, email: "taken@example.com",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true, existsTaken: true},
			want: ErrOperatorUserEmailExists,
		},
		{
			name: "unique index refuses the write", userID: 9, email: "taken@example.com",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true, setEmailErr: fakeUniqueConstraintError{}},
			want: ErrOperatorUserEmailExists,
		},
		{
			// The lost race left the fence file ahead; that outranks the race.
			name: "unique index refuses the write over a half-advanced fence", userID: 9, email: "taken@example.com",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true, setEmailErr: errors.Join(
				fakeUniqueConstraintError{},
				&CalendarFeedFenceStepError{Sentinel: ErrCalendarFeedFenceHalfAdvanced, Cause: errors.New("db down")},
			)},
			want: ErrCalendarFeedFenceHalfAdvanced,
		},
		{
			name: "row moved under the repair", userID: 9, email: "owner@example.com",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true},
			want: ErrOperatorUserChangedUnderRepair,
		},
		{
			name: "write failed", userID: 9, email: "owner@example.com",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true, setEmailErr: errors.New("db down")},
			want: ErrOperatorUserSetEmailFailed,
		},
		{
			name: "lookup failed", userID: 9, email: "owner@example.com",
			repo: &stubOperatorUserRepo{findErr: errors.New("db down")},
			want: ErrOperatorUserLookupFailed,
		},
		{
			name: "uniqueness probe failed", userID: 9, email: "owner@example.com",
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "stored@example.com"}, found: true, existsErr: errors.New("db down")},
			want: ErrOperatorUserLookupFailed,
		},
	}

	for _, testCase := range testCases {

		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			service := NewOperatorUserService(testCase.repo, nil)
			_, _, err := service.SetEmailByID(context.Background(), testCase.userID, testCase.email, nil)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("expected %v, got %v", testCase.want, err)
			}
		})
	}
}

func TestOperatorUserServiceDeleteUserByID(t *testing.T) {
	t.Parallel()

	repo := &stubOperatorUserRepo{
		user:  models.User{ID: 9, Email: "second account <dup@example.com>", Role: models.RoleOwner},
		found: true,
	}
	service := NewOperatorUserService(repo, nil)

	user, err := service.DeleteUserByID(context.Background(), 9)
	if err != nil {
		t.Fatalf("DeleteUserByID() unexpected error: %v", err)
	}
	if !repo.deleteWasCalled || repo.deletedUserID != 9 {
		t.Fatalf("expected delete for user id 9, got called=%t id=%d", repo.deleteWasCalled, repo.deletedUserID)
	}
	// The summary carries the STORED identity, which is what the CLI puts in
	// front of the operator before it erases anything.
	if user.Email != "second account <dup@example.com>" {
		t.Fatalf("unexpected deleted user summary: %#v", user)
	}
}

func TestOperatorUserServiceDeleteUserByIDErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		userID uint
		repo   *stubOperatorUserRepo
		want   error
	}{
		{name: "missing id", userID: 0, repo: &stubOperatorUserRepo{}, want: ErrOperatorUserIDRequired},
		{name: "unknown id", userID: 9, repo: &stubOperatorUserRepo{}, want: ErrOperatorUserNotFound},
		{
			name: "delete failed", userID: 9,
			repo: &stubOperatorUserRepo{user: models.User{ID: 9, Email: "owner@example.com"}, found: true, deleteErr: errors.New("db down")},
			want: ErrOperatorUserDeleteFailed,
		},
	}

	for _, testCase := range testCases {

		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			service := NewOperatorUserService(testCase.repo, nil)
			_, err := service.DeleteUserByID(context.Background(), testCase.userID)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("expected %v, got %v", testCase.want, err)
			}
			// An id that never resolved must not reach the erasure.
			if testCase.want != ErrOperatorUserDeleteFailed && testCase.repo.deleteWasCalled {
				t.Fatal("expected no erasure on a failed lookup")
			}
		})
	}
}
