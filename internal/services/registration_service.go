package services

import (
	"context"
	"errors"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

var (
	// ErrAuthSetupCodeInvalid: the first sign-up carried no setup code, or not
	// this server's.
	ErrAuthSetupCodeInvalid = errors.New("auth setup code missing or wrong")

	ErrRegistrationSeedSymptoms = errors.New("registration seed symptoms failed")
	// ErrRegistrationPickup: the grant that shows the recovery code could not be
	// stored, so the account was not created either.
	ErrRegistrationPickup = errors.New("registration pickup could not be stored")
)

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
	// CreateUserWithSymptomsAndPickup also stores the grant that shows the new
	// account its recovery code, in the same transaction; firstOnly applies
	// CreateFirstUserWithSymptoms's check.
	CreateUserWithSymptomsAndPickup(ctx context.Context, user *models.User, symptoms []models.SymptomType, pickup models.RegisterPickupToken, firstOnly bool) error
	CountUsers(ctx context.Context) (int64, error)
}

type RegistrationService struct {
	auth      RegistrationAuthService
	store     RegistrationPersistence
	mode      RegistrationMode
	secretKey []byte
}

// NewRegistrationService takes the server's key for the setup code of the first
// account; under first-owner a service without one refuses every web sign-up.
func NewRegistrationService(auth RegistrationAuthService, store RegistrationPersistence, mode RegistrationMode, secretKey []byte) *RegistrationService {
	return &RegistrationService{
		auth:      auth,
		store:     store,
		mode:      mode,
		secretKey: secretKey,
	}
}

// SetupCodeRequired reports whether an accepted web sign-up must also carry the
// setup code: first-owner accepts only the first account, so there it always does.
func (service *RegistrationService) SetupCodeRequired() bool {
	return service.mode == RegistrationModeFirstOwner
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
// first sign-ups cannot both land. pickup is nil where no recovery code is
// shown (a provider sign-up).
func (service *RegistrationService) createAccount(ctx context.Context, user *models.User, pickup *models.RegisterPickupToken) error {
	symptoms := BuiltinSymptomRecordsForUser(0)
	firstOnly := service.mode == RegistrationModeFirstOwner
	var err error
	switch {
	case pickup != nil:
		err = service.store.CreateUserWithSymptomsAndPickup(ctx, user, symptoms, *pickup, firstOnly)
	case firstOnly:
		err = service.store.CreateFirstUserWithSymptoms(ctx, user, symptoms)
	default:
		err = service.store.CreateUserWithSymptoms(ctx, user, symptoms)
	}
	if isRegistrationAccountsExistError(err) {
		return ErrAuthRegistrationDisabled
	}
	if isRegistrationPickupIssueError(err) {
		return ErrRegistrationPickup
	}
	return err
}

// RegisterOwnerAccount creates the account of a web sign-up. pickup is the grant
// that will show the returned recovery code: it is stored with the account, and
// an account whose grant cannot be stored is not created. setupCode is read only
// where SetupCodeRequired says so, and is judged before any password work.
func (service *RegistrationService) RegisterOwnerAccount(ctx context.Context, email string, rawPassword string, confirmPassword string, setupCode string, createdAt time.Time, language string, pickup models.RegisterPickupToken) (models.User, string, error) {
	if !service.RegistrationOpen(ctx) {
		return models.User{}, "", ErrAuthRegistrationDisabled
	}
	if service.SetupCodeRequired() && !security.SetupCodeMatches(service.secretKey, setupCode) {
		return models.User{}, "", ErrAuthSetupCodeInvalid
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

	if err := service.createAccount(ctx, &user, &pickup); err != nil {
		if errors.Is(err, ErrAuthRegistrationDisabled) || errors.Is(err, ErrRegistrationPickup) {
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

	if err := service.createAccount(ctx, &user, nil); err != nil {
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

type registrationPickupIssueError interface {
	RegisterPickupIssueFailure() bool
}

func isRegistrationPickupIssueError(err error) bool {
	var pickupErr registrationPickupIssueError
	return errors.As(err, &pickupErr)
}

type registrationSymptomSeedError interface {
	SymptomSeedFailure() bool
}

func isRegistrationSymptomSeedError(err error) bool {
	var seedErr registrationSymptomSeedError
	return errors.As(err, &seedErr)
}
