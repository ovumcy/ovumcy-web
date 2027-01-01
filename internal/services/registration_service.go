package services

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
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
	// ErrRegistrationIdentity: the provider identity the account was created for
	// could not be stored, so the account was not created either.
	ErrRegistrationIdentity = errors.New("registration identity could not be stored")
)

type RegistrationAuthService interface {
	RegisterOwner(ctx context.Context, email string, rawPassword string, confirmPassword string, createdAt time.Time) (models.User, string, error)
	BuildOIDCOwnerUser(email string, createdAt time.Time) (models.User, error)
}

type RegistrationPersistence interface {
	// CreateUserWithSymptomsAndPickup creates the account of a web sign-up and
	// the grant that shows it its recovery code in one transaction. firstOnly
	// inserts only while no account exists, checked in that transaction, and
	// returns an error carrying AccountsAlreadyExist() otherwise.
	CreateUserWithSymptomsAndPickup(ctx context.Context, user *models.User, symptoms []models.SymptomType, pickup models.RegisterPickupToken, firstOnly bool) error
	// CreateUserWithSymptomsAndIdentity creates the account of a first provider
	// sign-in and that identity in one transaction, bound to the new account
	// whatever owner identity names; firstOnly as above.
	CreateUserWithSymptomsAndIdentity(ctx context.Context, user *models.User, symptoms []models.SymptomType, identity models.OIDCIdentity, firstOnly bool) error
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

// createAccount is the insert behind both sign-up paths; create is the store's
// write for the path. Under first-owner the empty-instance check runs inside
// the insert's transaction, so two racing first sign-ups cannot both land.
//
// The sentinel returned here is all the person and the audit line get, so a
// refusal that is a failure, not an answer to the request, leaves its cause in
// the operator's log.
func (service *RegistrationService) createAccount(create func(symptoms []models.SymptomType, firstOnly bool) error) error {
	err := create(BuiltinSymptomRecordsForUser(0), service.mode == RegistrationModeFirstOwner)
	if err == nil {
		return nil
	}
	if isRegistrationAccountsExistError(err) {
		return ErrAuthRegistrationDisabled
	}
	refusal := accountCreationRefusal(err)
	if !errors.Is(refusal, ErrAuthEmailExists) {
		log.Printf("account creation failed: %s", logsafe.Error(accountCreationCause(err)))
	}
	return refusal
}

// accountCreationCause spells out an error with what it wraps: the store's marks
// say which write failed and keep the database's own reason behind Unwrap.
func accountCreationCause(err error) error {
	text := err.Error()
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(inner) {
		if !strings.Contains(text, inner.Error()) {
			text += ": " + inner.Error()
		}
	}
	return errors.New(text)
}

func accountCreationRefusal(err error) error {
	switch {
	case isRegistrationPickupIssueError(err):
		return ErrRegistrationPickup
	// Before the uniqueness check: an identity another account already holds is
	// not a taken address.
	case isRegistrationIdentityLinkError(err):
		return ErrRegistrationIdentity
	case isRegistrationUniqueConstraintError(err):
		return ErrAuthEmailExists
	case isRegistrationSymptomSeedError(err):
		return ErrRegistrationSeedSymptoms
	}
	return ErrAuthRegisterFailed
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

	if err := service.createAccount(func(symptoms []models.SymptomType, firstOnly bool) error {
		return service.store.CreateUserWithSymptomsAndPickup(ctx, &user, symptoms, pickup, firstOnly)
	}); err != nil {
		return models.User{}, "", err
	}

	return user, recoveryCode, nil
}

// AutoProvisionOwnerAccount creates the account of a first provider sign-in
// together with the identity that signs it in: an account whose identity cannot
// be stored is not created, because it would hold the address and refuse the
// person it belongs to.
func (service *RegistrationService) AutoProvisionOwnerAccount(ctx context.Context, email string, identity models.OIDCIdentity, createdAt time.Time) (models.User, error) {
	if !service.RegistrationOpen(ctx) {
		return models.User{}, ErrAuthRegistrationDisabled
	}

	user, err := service.auth.BuildOIDCOwnerUser(email, createdAt)
	if err != nil {
		return models.User{}, ErrAuthRegisterFailed
	}

	if err := service.createAccount(func(symptoms []models.SymptomType, firstOnly bool) error {
		return service.store.CreateUserWithSymptomsAndIdentity(ctx, &user, symptoms, identity, firstOnly)
	}); err != nil {
		return models.User{}, err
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

type registrationIdentityLinkError interface {
	OIDCIdentityLinkFailure() bool
}

func isRegistrationIdentityLinkError(err error) bool {
	var linkErr registrationIdentityLinkError
	return errors.As(err, &linkErr)
}

type registrationSymptomSeedError interface {
	SymptomSeedFailure() bool
}

func isRegistrationSymptomSeedError(err error) bool {
	var seedErr registrationSymptomSeedError
	return errors.As(err, &seedErr)
}
