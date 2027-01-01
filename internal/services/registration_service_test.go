package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

type stubRegistrationAuthService struct {
	user         models.User
	recoveryCode string
	oidcUser     models.User
	err          error
	called       bool
	oidcCalled   bool
}

func (stub *stubRegistrationAuthService) RegisterOwner(context.Context, string, string, string, time.Time) (models.User, string, error) {
	stub.called = true
	if stub.err != nil {
		return models.User{}, "", stub.err
	}
	return stub.user, stub.recoveryCode, nil
}

func (stub *stubRegistrationAuthService) BuildOIDCOwnerUser(string, time.Time) (models.User, error) {
	stub.oidcCalled = true
	if stub.err != nil {
		return models.User{}, stub.err
	}
	if stub.oidcUser.ID != 0 || stub.oidcUser.Email != "" {
		return stub.oidcUser, nil
	}
	return stub.user, nil
}

type stubRegistrationStore struct {
	err            error
	called         bool
	firstOnly      bool
	lastPersisted  models.User
	lastSymptomSet []models.SymptomType
	lastPickup     *models.RegisterPickupToken
	lastIdentity   *models.OIDCIdentity
	users          int64
	countErr       error
}

func (stub *stubRegistrationStore) CountUsers(context.Context) (int64, error) {
	return stub.users, stub.countErr
}

func (stub *stubRegistrationStore) CreateUserWithSymptomsAndPickup(_ context.Context, user *models.User, symptoms []models.SymptomType, pickup models.RegisterPickupToken, firstOnly bool) error {
	stub.lastPickup = &pickup
	return stub.create(user, symptoms, firstOnly)
}

func (stub *stubRegistrationStore) CreateUserWithSymptomsAndIdentity(_ context.Context, user *models.User, symptoms []models.SymptomType, identity models.OIDCIdentity, firstOnly bool) error {
	stub.lastIdentity = &identity
	return stub.create(user, symptoms, firstOnly)
}

type stubAccountsExistError struct{}

func (stubAccountsExistError) Error() string              { return "an account already exists" }
func (stubAccountsExistError) AccountsAlreadyExist() bool { return true }

func (stub *stubRegistrationStore) create(user *models.User, symptoms []models.SymptomType, firstOnly bool) error {
	stub.called = true
	stub.firstOnly = firstOnly
	if firstOnly && stub.users != 0 {
		return stubAccountsExistError{}
	}
	if user != nil {
		stub.lastPersisted = *user
	}
	stub.lastSymptomSet = make([]models.SymptomType, len(symptoms))
	copy(stub.lastSymptomSet, symptoms)
	return stub.err
}

type stubRegistrationUniqueConstraintError struct{}

func (stubRegistrationUniqueConstraintError) Error() string { return "unique constraint violation" }
func (stubRegistrationUniqueConstraintError) UniqueConstraint() string {
	return "users.email"
}

// A held identity carries both marks, as the store's own error does.
type stubRegistrationIdentityError struct {
	stubRegistrationUniqueConstraintError
}

func (stubRegistrationIdentityError) OIDCIdentityLinkFailure() bool { return true }

type stubRegistrationSeedWriteError struct{}

func (stubRegistrationSeedWriteError) Error() string { return "symptom seed write failed" }

// The store's own error keeps the database's reason behind Unwrap too.
func (stubRegistrationSeedWriteError) Unwrap() error { return errors.New("database or disk is full") }
func (stubRegistrationSeedWriteError) SymptomSeedFailure() bool {
	return true
}

func TestRegistrationServiceRegisterOwnerAccountSuccess(t *testing.T) {
	service, store := newRegistrationServiceForTest(stubRegistrationFixture{
		userID:       42,
		storeErr:     nil,
		recoveryCode: "OVUM-ABCD-1234-EFGH",
	})

	user, recoveryCode, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup)
	if err != nil {
		t.Fatalf("RegisterOwnerAccount() unexpected error: %v", err)
	}
	if user.ID != 42 {
		t.Fatalf("expected user id 42, got %d", user.ID)
	}
	if recoveryCode != "OVUM-ABCD-1234-EFGH" {
		t.Fatalf("expected recovery code, got %q", recoveryCode)
	}
	if !store.called || store.lastPersisted.ID != 42 {
		t.Fatalf("expected the store to persist user 42")
	}
	if len(store.lastSymptomSet) == 0 {
		t.Fatalf("expected builtin symptoms batch for new registration")
	}
	for _, symptom := range store.lastSymptomSet {
		if symptom.UserID != 0 {
			t.Fatalf("expected symptoms without bound user id before persistence, got %d", symptom.UserID)
		}
		if !symptom.IsBuiltin {
			t.Fatalf("expected builtin symptom in seed set")
		}
	}
}

func TestRegistrationServiceRegisterOwnerAccountPersistsTheRegistrationLanguage(t *testing.T) {
	for _, language := range []string{"ru", ""} {
		service, store := newRegistrationServiceForTest(stubRegistrationFixture{userID: 42, recoveryCode: "OVUM-ABCD-1234-EFGH"})

		user, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, language, registrationServiceTestPickup)
		if err != nil {
			t.Fatalf("RegisterOwnerAccount(%q) unexpected error: %v", language, err)
		}
		if user.InterfaceLanguage != language || store.lastPersisted.InterfaceLanguage != language {
			t.Fatalf("language %q: returned %q, persisted %q", language, user.InterfaceLanguage, store.lastPersisted.InterfaceLanguage)
		}
	}
}

func TestRegistrationServiceRegisterOwnerAccountPropagatesAuthError(t *testing.T) {
	authErr := ErrAuthEmailExists
	auth := &stubRegistrationAuthService{err: authErr}
	store := &stubRegistrationStore{}
	service := NewRegistrationService(auth, store, RegistrationModeOpen, registrationServiceTestKey)

	if _, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, authErr) {
		t.Fatalf("expected auth error %v, got %v", authErr, err)
	}
	if !auth.called {
		t.Fatalf("expected auth registration attempt")
	}
	if store.called {
		t.Fatalf("did not expect persistence call on auth error")
	}
}

func TestRegistrationServiceRegisterOwnerAccountMapsSeedError(t *testing.T) {
	service, store := newRegistrationServiceForTest(stubRegistrationFixture{
		userID:       55,
		storeErr:     stubRegistrationSeedWriteError{},
		recoveryCode: "OVUM-ABCD-1234-EFGH",
	})

	if _, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, ErrRegistrationSeedSymptoms) {
		t.Fatalf("expected ErrRegistrationSeedSymptoms, got %v", err)
	}
	if !store.called || store.lastPersisted.ID != 55 {
		t.Fatalf("expected persistence call for user 55")
	}
}

func TestRegistrationServiceRegisterOwnerAccountMapsUniqueViolationToEmailExists(t *testing.T) {
	service, _ := newRegistrationServiceForTest(stubRegistrationFixture{
		userID:       56,
		storeErr:     stubRegistrationUniqueConstraintError{},
		recoveryCode: "OVUM-ABCD-1234-EFGH",
	})

	if _, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, ErrAuthEmailExists) {
		t.Fatalf("expected ErrAuthEmailExists, got %v", err)
	}
}

func TestRegistrationServiceRegisterOwnerAccountMapsGenericPersistenceError(t *testing.T) {
	service, _ := newRegistrationServiceForTest(stubRegistrationFixture{
		userID:       57,
		storeErr:     errors.New("db down"),
		recoveryCode: "OVUM-ABCD-1234-EFGH",
	})

	if _, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, ErrAuthRegisterFailed) {
		t.Fatalf("expected ErrAuthRegisterFailed, got %v", err)
	}
}

func TestRegistrationServiceRegisterOwnerAccountRejectsClosedMode(t *testing.T) {
	auth := &stubRegistrationAuthService{
		user:         models.User{ID: 99, Email: "owner@example.com"},
		recoveryCode: "OVUM-ABCD-1234-EFGH",
	}
	store := &stubRegistrationStore{}
	service := NewRegistrationService(auth, store, RegistrationModeClosed, registrationServiceTestKey)

	if _, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, ErrAuthRegistrationDisabled) {
		t.Fatalf("expected ErrAuthRegistrationDisabled, got %v", err)
	}
	if auth.called {
		t.Fatalf("did not expect auth registration attempt in closed mode")
	}
	if store.called {
		t.Fatalf("did not expect persistence call in closed mode")
	}
}

// TestFirstOwnerRegistrationClosesOnceAnAccountExists pins WEB-616: under the
// unset default a web sign-up creates the first account only.
func TestFirstOwnerRegistrationClosesOnceAnAccountExists(t *testing.T) {
	newService := func(users int64, countErr error) (*RegistrationService, *stubRegistrationAuthService, *stubRegistrationStore) {
		auth := &stubRegistrationAuthService{user: models.User{ID: 1, Email: "owner@example.com"}, recoveryCode: "OVUM-ABCD-1234-EFGH"}
		store := &stubRegistrationStore{users: users, countErr: countErr}
		return NewRegistrationService(auth, store, RegistrationModeFirstOwner, registrationServiceTestKey), auth, store
	}
	ctx := context.Background()

	empty, _, emptyStore := newService(0, nil)
	if !empty.RegistrationOpen(ctx) {
		t.Fatalf("an empty instance must accept its first sign-up")
	}
	if _, _, err := empty.RegisterOwnerAccount(ctx, "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); err != nil {
		t.Fatalf("first sign-up: %v", err)
	}
	if !emptyStore.firstOnly {
		t.Fatalf("a first-owner sign-up must go through the empty-instance insert")
	}

	taken, takenAuth, _ := newService(1, nil)
	if taken.RegistrationOpen(ctx) {
		t.Fatalf("registration must read closed once an account exists")
	}
	if _, _, err := taken.RegisterOwnerAccount(ctx, "stranger@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, ErrAuthRegistrationDisabled) {
		t.Fatalf("second sign-up: want ErrAuthRegistrationDisabled, got %v", err)
	}
	if takenAuth.called {
		t.Fatalf("a refused sign-up must not hash a password")
	}
	if _, err := taken.AutoProvisionOwnerAccount(ctx, "stranger@example.com", registrationServiceTestIdentity, registrationServiceTestNow); !errors.Is(err, ErrAuthRegistrationDisabled) {
		t.Fatalf("second auto-provision: want ErrAuthRegistrationDisabled, got %v", err)
	}

	faulted, _, _ := newService(0, errors.New("db down"))
	if faulted.RegistrationOpen(ctx) {
		t.Fatalf("a count fault must read closed")
	}
}

// TestFirstOwnerRegistrationLosingTheRaceIsRefused covers the sign-up whose
// pre-check saw an empty instance but whose insert found an account: the
// store's in-transaction refusal answers as closed registration.
func TestFirstOwnerRegistrationLosingTheRaceIsRefused(t *testing.T) {
	auth := &stubRegistrationAuthService{user: models.User{ID: 2, Email: "late@example.com"}, recoveryCode: "OVUM-ABCD-1234-EFGH"}
	store := &racingRegistrationStore{}
	service := NewRegistrationService(auth, store, RegistrationModeFirstOwner, registrationServiceTestKey)
	if _, _, err := service.RegisterOwnerAccount(context.Background(), "late@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); !errors.Is(err, ErrAuthRegistrationDisabled) {
		t.Fatalf("want ErrAuthRegistrationDisabled, got %v", err)
	}
	if _, err := service.AutoProvisionOwnerAccount(context.Background(), "late@example.com", registrationServiceTestIdentity, registrationServiceTestNow); !errors.Is(err, ErrAuthRegistrationDisabled) {
		t.Fatalf("auto-provision: want ErrAuthRegistrationDisabled, got %v", err)
	}
}

type racingRegistrationStore struct{ stubRegistrationStore }

func (*racingRegistrationStore) CreateUserWithSymptomsAndIdentity(context.Context, *models.User, []models.SymptomType, models.OIDCIdentity, bool) error {
	return stubAccountsExistError{}
}

func (*racingRegistrationStore) CreateUserWithSymptomsAndPickup(context.Context, *models.User, []models.SymptomType, models.RegisterPickupToken, bool) error {
	return stubAccountsExistError{}
}

// A web sign-up hands its pickup grant to the insert that creates the account;
// a provider sign-up, which shows no recovery code, hands over its identity.
func TestRegistrationServiceStoresThePickupWithTheAccount(t *testing.T) {
	for _, mode := range []RegistrationMode{RegistrationModeOpen, RegistrationModeFirstOwner} {
		auth := &stubRegistrationAuthService{user: models.User{ID: 1, Email: "owner@example.com"}, recoveryCode: "OVUM-ABCD-1234-EFGH"}
		store := &stubRegistrationStore{}
		service := NewRegistrationService(auth, store, mode, registrationServiceTestKey)
		if _, _, err := service.RegisterOwnerAccount(context.Background(), "owner@example.com", "StrongPass1", "StrongPass1", registrationServiceTestSetupCode, registrationServiceTestNow, "", registrationServiceTestPickup); err != nil {
			t.Fatalf("mode %v: %v", mode, err)
		}
		if store.lastPickup == nil || *store.lastPickup != registrationServiceTestPickup || store.lastIdentity != nil || store.firstOnly != (mode == RegistrationModeFirstOwner) {
			t.Fatalf("mode %v: pickup %+v, identity %+v, firstOnly %t", mode, store.lastPickup, store.lastIdentity, store.firstOnly)
		}

		provider := &stubRegistrationStore{}
		if _, err := NewRegistrationService(auth, provider, mode, registrationServiceTestKey).AutoProvisionOwnerAccount(context.Background(), "owner@example.com", registrationServiceTestIdentity, registrationServiceTestNow); err != nil {
			t.Fatalf("mode %v, provider sign-up: %v", mode, err)
		}
		if provider.lastPickup != nil || provider.lastIdentity == nil || *provider.lastIdentity != registrationServiceTestIdentity || provider.firstOnly != (mode == RegistrationModeFirstOwner) {
			t.Fatalf("mode %v, provider sign-up: pickup %+v, identity %+v, firstOnly %t", mode, provider.lastPickup, provider.lastIdentity, provider.firstOnly)
		}
	}
}

func TestRegistrationServiceAutoProvisionOwnerAccountSuccess(t *testing.T) {
	service, store := newRegistrationServiceForTest(stubRegistrationFixture{
		userID:       88,
		storeErr:     nil,
		recoveryCode: "OVUM-ABCD-1234-EFGH",
	})

	user, err := service.AutoProvisionOwnerAccount(context.Background(), "owner@example.com", registrationServiceTestIdentity, registrationServiceTestNow)
	if err != nil {
		t.Fatalf("AutoProvisionOwnerAccount() unexpected error: %v", err)
	}
	if user.ID != 88 {
		t.Fatalf("expected user id 88, got %d", user.ID)
	}
	if !store.called || store.lastPersisted.ID != 88 {
		t.Fatalf("expected the store to persist provisioned user 88")
	}
}

// TestFirstOwnerRegistrationNeedsTheSetupCode: while no account exists, the
// first web sign-up is refused without this server's code, before any password
// work; the other modes and a provider sign-up never ask for it.
func TestFirstOwnerRegistrationNeedsTheSetupCode(t *testing.T) {
	ctx := context.Background()
	register := func(mode RegistrationMode, key []byte, users int64, code string) (*stubRegistrationAuthService, *stubRegistrationStore, error) {
		auth := &stubRegistrationAuthService{user: models.User{ID: 1, Email: "owner@example.com"}, recoveryCode: "OVUM-ABCD-1234-EFGH"}
		store := &stubRegistrationStore{users: users}
		_, _, err := NewRegistrationService(auth, store, mode, key).RegisterOwnerAccount(ctx, "owner@example.com", "StrongPass1", "StrongPass1", code, registrationServiceTestNow, "", registrationServiceTestPickup)
		return auth, store, err
	}
	otherCode, err := security.SetupCode([]byte("the key of another server"))
	if err != nil {
		t.Fatalf("SetupCode: %v", err)
	}

	for name, code := range map[string]string{"no code": "", "a wrong code": "AAAA-AAAA-AAAA-AAAA", "another server's code": otherCode} {
		auth, store, err := register(RegistrationModeFirstOwner, registrationServiceTestKey, 0, code)
		if !errors.Is(err, ErrAuthSetupCodeInvalid) {
			t.Errorf("%s: want ErrAuthSetupCodeInvalid, got %v", name, err)
		}
		if auth.called || store.called {
			t.Errorf("%s: the refusal must come before the password hash and the insert", name)
		}
	}
	if _, store, err := register(RegistrationModeFirstOwner, registrationServiceTestKey, 0, registrationServiceTestSetupCode); err != nil || !store.firstOnly {
		t.Errorf("the right code: err %v, empty-instance insert %t", err, store.firstOnly)
	}
	if _, _, err := register(RegistrationModeFirstOwner, registrationServiceTestKey, 1, ""); !errors.Is(err, ErrAuthRegistrationDisabled) {
		t.Errorf("with an account the answer stays closed registration, got %v", err)
	}
	if _, _, err := register(RegistrationModeFirstOwner, nil, 0, ""); !errors.Is(err, ErrAuthSetupCodeInvalid) {
		t.Errorf("a service without a key must refuse, got %v", err)
	}
	if _, _, err := register(RegistrationModeOpen, registrationServiceTestKey, 0, ""); err != nil {
		t.Errorf("open sign-up must not ask for a code, got %v", err)
	}
}

var registrationServiceTestKey = []byte("registration-service-test-key")

var registrationServiceTestSetupCode = func() string {
	code, err := security.SetupCode(registrationServiceTestKey)
	if err != nil {
		panic(err)
	}
	return code
}()

var registrationServiceTestNow = time.Date(2026, time.March, 2, 12, 0, 0, 0, time.UTC)

var registrationServiceTestIdentity = models.OIDCIdentity{Issuer: "https://id.example.com", Subject: "first-sign-in"}

var registrationServiceTestPickup = models.RegisterPickupToken{Nonce: "test-nonce", ExpiresAt: registrationServiceTestNow.Add(5 * time.Minute)}

type stubRegistrationFixture struct {
	userID       uint
	storeErr     error
	recoveryCode string
}

func newRegistrationServiceForTest(fixture stubRegistrationFixture) (*RegistrationService, *stubRegistrationStore) {
	auth := &stubRegistrationAuthService{
		user:         models.User{ID: fixture.userID, Email: "owner@example.com"},
		recoveryCode: fixture.recoveryCode,
	}
	store := &stubRegistrationStore{err: fixture.storeErr}
	return NewRegistrationService(auth, store, RegistrationModeOpen, registrationServiceTestKey), store
}

func TestRegistrationServiceAutoProvisionOwnerAccountErrorBranches(t *testing.T) {
	// cause is what the operator's log says after "account creation failed: ";
	// empty for a refusal that leaves no line.
	cases := []struct {
		name     string
		mode     RegistrationMode
		authErr  error
		storeErr error
		want     error
		cause    string
	}{
		{name: "closed registration refuses provisioning", mode: RegistrationModeClosed, want: ErrAuthRegistrationDisabled},
		{name: "owner build failure maps to register failed", mode: RegistrationModeOpen, authErr: errors.New("build broke"), want: ErrAuthRegisterFailed},
		{name: "duplicate email maps to email exists", mode: RegistrationModeOpen, storeErr: stubRegistrationUniqueConstraintError{}, want: ErrAuthEmailExists},
		{name: "held identity is not a taken address", mode: RegistrationModeOpen, storeErr: stubRegistrationIdentityError{}, want: ErrRegistrationIdentity, cause: "unique constraint violation"},
		{name: "symptom seed failure maps to seed error", mode: RegistrationModeOpen, storeErr: stubRegistrationSeedWriteError{}, want: ErrRegistrationSeedSymptoms, cause: "symptom seed write failed: database or disk is full"},
		{name: "generic persistence failure maps to register failed", mode: RegistrationModeOpen, storeErr: fmt.Errorf("insert: %w", errors.New("db down")), want: ErrAuthRegisterFailed, cause: "insert: db down"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			out := captureBudgetRefusalLog(t)
			defer func() {
				const line = "account creation failed: "
				if testCase.cause == "" {
					if strings.Contains(out.String(), line) {
						t.Errorf("a refusal that needs no cause logged one: %q", out.String())
					}
					return
				}
				if !strings.HasSuffix(out.String(), line+testCase.cause+"\n") {
					t.Errorf("log = %q, want the cause %q", out.String(), testCase.cause)
				}
			}()
			auth := &stubRegistrationAuthService{
				user: models.User{ID: 7, Email: "owner@example.com"},
				err:  testCase.authErr,
			}
			store := &stubRegistrationStore{err: testCase.storeErr}
			service := NewRegistrationService(auth, store, testCase.mode, registrationServiceTestKey)

			_, err := service.AutoProvisionOwnerAccount(context.Background(), "owner@example.com", registrationServiceTestIdentity, registrationServiceTestNow)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("expected %v, got %v", testCase.want, err)
			}
			if testCase.mode == RegistrationModeClosed && (auth.oidcCalled || store.called) {
				t.Fatalf("closed mode must refuse before building or persisting anything")
			}
		})
	}
}

// TestBuildOIDCOwnerUserShape pins the security-relevant shape of an
// auto-provisioned OIDC owner: no local password hash, local auth disabled,
// no recovery hash, owner role with cycle defaults, and session version 1.
func TestBuildOIDCOwnerUserShape(t *testing.T) {
	auth := NewAuthService(nil)

	user, err := auth.BuildOIDCOwnerUser("owner@example.com", registrationServiceTestNow)
	if err != nil {
		t.Fatalf("BuildOIDCOwnerUser() unexpected error: %v", err)
	}
	if user.PasswordHash != "" || user.RecoveryCodeHash != "" {
		t.Fatalf("OIDC-provisioned owner must carry no local secrets, got hash=%q recovery=%q", user.PasswordHash, user.RecoveryCodeHash)
	}
	if user.LocalAuthEnabled {
		t.Fatalf("OIDC-provisioned owner must have local auth disabled")
	}
	if user.Role != models.RoleOwner || user.AuthSessionVersion != 1 {
		t.Fatalf("expected owner role with session version 1, got role=%q sv=%d", user.Role, user.AuthSessionVersion)
	}
	if user.CycleLength != models.DefaultCycleLength || user.PeriodLength != models.DefaultPeriodLength {
		t.Fatalf("expected default cycle settings on provisioning")
	}
	if user.AutoPeriodFill != models.DefaultAutoPeriodFill {
		t.Fatalf("expected auto-period-fill %t on provisioning, got %t", models.DefaultAutoPeriodFill, user.AutoPeriodFill)
	}
	if !user.CreatedAt.Equal(registrationServiceTestNow) {
		t.Fatalf("expected explicit createdAt to be preserved, got %s", user.CreatedAt)
	}

	zeroTime, err := auth.BuildOIDCOwnerUser("owner@example.com", time.Time{})
	if err != nil {
		t.Fatalf("BuildOIDCOwnerUser(zero) unexpected error: %v", err)
	}
	if zeroTime.CreatedAt.IsZero() {
		t.Fatalf("zero createdAt must default to a real timestamp")
	}
}
