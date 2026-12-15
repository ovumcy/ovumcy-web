package services

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var ErrRegistrationSeedSymptoms = errors.New("registration seed symptoms failed")

type RegistrationAuthService interface {
	RegisterOwner(ctx context.Context, email string, rawPassword string, confirmPassword string, createdAt time.Time) (models.User, string, error)
	BuildOIDCOwnerUser(email string, createdAt time.Time) (models.User, error)
}

type RegistrationPersistence interface {
	CreateUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType) error
	// CreateFirstUserWithSymptoms inserts only while no account exists, checked
	// in the insert's own transaction, and returns an error carrying
	// AccountsAlreadyExist() otherwise.
	CreateFirstUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType) error
	CountUsers(ctx context.Context) (int64, error)
}

type RegistrationService struct {
	auth  RegistrationAuthService
	store RegistrationPersistence
	mode  RegistrationMode
}

func NewRegistrationService(auth RegistrationAuthService, store RegistrationPersistence, mode RegistrationMode) *RegistrationService {
	return &RegistrationService{
		auth:  auth,
		store: store,
		mode:  mode,
	}
}

// RegistrationOpen reports whether a web sign-up would be accepted now. Under
// first-owner it reads the account count; a read fault answers closed.
func (service *RegistrationService) RegistrationOpen(ctx context.Context) bool {
	switch service.mode {
	case RegistrationModeOpen:
		return true
	case RegistrationModeFirstOwner:
		count, err := service.store.CountUsers(ctx)
		return err == nil && count == 0
	default:
		return false
	}
}

// createAccount is the insert behind both sign-up paths. Under first-owner the
// empty-instance check runs inside the insert's transaction, so two racing
// first sign-ups cannot both land.
func (service *RegistrationService) createAccount(ctx context.Context, user *models.User) error {
	symptoms := BuiltinSymptomRecordsForUser(0)
	if service.mode == RegistrationModeFirstOwner {
		err := service.store.CreateFirstUserWithSymptoms(ctx, user, symptoms)
		if isRegistrationAccountsExistError(err) {
			return ErrAuthRegistrationDisabled
		}
		return err
	}
	return service.store.CreateUserWithSymptoms(ctx, user, symptoms)
}

func (service *RegistrationService) RegisterOwnerAccount(ctx context.Context, email string, rawPassword string, confirmPassword string, createdAt time.Time, language string) (models.User, string, error) {
	if !service.RegistrationOpen(ctx) {
		return models.User{}, "", ErrAuthRegistrationDisabled
	}

	user, recoveryCode, err := service.auth.RegisterOwner(ctx, email, rawPassword, confirmPassword, createdAt)
	if err != nil {
		return models.User{}, "", err
	}
	// The language the owner picked on the registration page is stored in the
	// same insert as the account, so a sign-in before onboarding completes
	// renders in it. The caller passes "" unless the request named a supported
	// language; the credential and session fields are untouched.
	user.InterfaceLanguage = language

	if err := service.createAccount(ctx, &user); err != nil {
		if errors.Is(err, ErrAuthRegistrationDisabled) {
			return models.User{}, "", err
		}
		if isRegistrationUniqueConstraintError(err) {
			return models.User{}, "", ErrAuthEmailExists
		}
		if isRegistrationSymptomSeedError(err) {
			return models.User{}, "", ErrRegistrationSeedSymptoms
		}
		return models.User{}, "", ErrAuthRegisterFailed
	}

	return user, recoveryCode, nil
}

func (service *RegistrationService) AutoProvisionOwnerAccount(ctx context.Context, email string, createdAt time.Time) (models.User, error) {
	if !service.RegistrationOpen(ctx) {
		return models.User{}, ErrAuthRegistrationDisabled
	}

	user, err := service.auth.BuildOIDCOwnerUser(email, createdAt)
	if err != nil {
		return models.User{}, ErrAuthRegisterFailed
	}

	if err := service.createAccount(ctx, &user); err != nil {
		if errors.Is(err, ErrAuthRegistrationDisabled) {
			return models.User{}, err
		}
		if isRegistrationUniqueConstraintError(err) {
			return models.User{}, ErrAuthEmailExists
		}
		if isRegistrationSymptomSeedError(err) {
			return models.User{}, ErrRegistrationSeedSymptoms
		}
		return models.User{}, ErrAuthRegisterFailed
	}

	return user, nil
}

type registrationUniqueConstraintError interface {
	UniqueConstraint() string
}

func isRegistrationUniqueConstraintError(err error) bool {
	var uniqueErr registrationUniqueConstraintError
	return errors.As(err, &uniqueErr)
}

type registrationAccountsExistError interface {
	AccountsAlreadyExist() bool
}

func isRegistrationAccountsExistError(err error) bool {
	var existErr registrationAccountsExistError
	return errors.As(err, &existErr) && existErr.AccountsAlreadyExist()
}

type registrationSymptomSeedError interface {
	SymptomSeedFailure() bool
}

func isRegistrationSymptomSeedError(err error) bool {
	var seedErr registrationSymptomSeedError
	return errors.As(err, &seedErr)
}
