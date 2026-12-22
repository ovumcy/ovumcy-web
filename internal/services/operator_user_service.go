package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

var (
	ErrOperatorUserEmailRequired = errors.New("operator user email is required")
	ErrOperatorUserEmailInvalid  = errors.New("operator user email is invalid")
	ErrOperatorUserNotFound      = errors.New("operator user not found")
	ErrOperatorUserListFailed    = errors.New("operator user list failed")
	ErrOperatorUserLookupFailed  = errors.New("operator user lookup failed")
	ErrOperatorUserDeleteFailed  = errors.New("operator user delete failed")
	ErrOperatorUserPasswordWeak  = errors.New("operator user password too weak")
	// ErrOperatorUserPasswordTooLong is the bcrypt byte-limit refusal.
	ErrOperatorUserPasswordTooLong = errors.New("operator user password too long")
	// ErrOperatorUserPasswordTooCommon is the common-password refusal (OVW-012).
	ErrOperatorUserPasswordTooCommon = errors.New("operator user password too common")
	ErrOperatorUserCreateFailed      = errors.New("operator user create failed")
	ErrOperatorUserEmailExists       = errors.New("operator user email already exists")
	ErrOperatorUserIDRequired        = errors.New("operator user id is required")
	ErrOperatorUserSetEmailFailed    = errors.New("operator user set-email failed")
	// ErrOperatorUserChangedUnderRepair is the compare-and-set refusal: the row
	// no longer carries the address the operator was shown, so the repair would
	// be overwriting a change it never saw.
	ErrOperatorUserChangedUnderRepair = errors.New("operator user changed under repair")
)

type OperatorUserRepository interface {
	ListOperatorUserSummaries(ctx context.Context) ([]models.OperatorUserSummary, error)
	// FindAllByNormalizedEmail is read only through resolveUniqueUserByEmail.
	FindAllByNormalizedEmail(ctx context.Context, email string) ([]models.User, error)
	FindByIDOptional(ctx context.Context, userID uint) (models.User, bool, error)
	ExistsByNormalizedEmail(ctx context.Context, email string) (bool, error)
	ExistsByNormalizedEmailExcludingUser(ctx context.Context, email string, excludeUserID uint) (bool, error)
	SetUserEmailByIDAndRevokeSessions(ctx context.Context, userID uint, fromEmail string, toEmail string) (bool, error)
	DeleteAccountAndRelatedData(ctx context.Context, userID uint) error
	CreateUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType) error
}

// OperatorOwnerBuilder builds the owner account record (password hash, recovery
// code, role, session version, cycle defaults) shared with web registration, so
// a CLI-provisioned owner has the exact same shape as a browser-registered one.
type OperatorOwnerBuilder interface {
	BuildOwnerUserWithRecovery(email string, rawPassword string, localSignInEnabled bool, createdAt time.Time) (models.User, string, error)
}

type OperatorUserService struct {
	users   OperatorUserRepository
	builder OperatorOwnerBuilder
}

func NewOperatorUserService(users OperatorUserRepository, builder OperatorOwnerBuilder) *OperatorUserService {
	return &OperatorUserService{users: users, builder: builder}
}

func (service *OperatorUserService) ListUsers(ctx context.Context) ([]models.OperatorUserSummary, error) {
	users, err := service.users.ListOperatorUserSummaries(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOperatorUserListFailed, err)
	}
	return users, nil
}

func (service *OperatorUserService) GetUserByEmail(ctx context.Context, email string) (models.OperatorUserSummary, error) {
	normalizedEmail, err := normalizeOperatorUserEmail(email)
	if err != nil {
		return models.OperatorUserSummary{}, err
	}

	user, found, lookupErr := resolveUniqueUserByEmail(ctx, service.users, normalizedEmail)
	if lookupErr != nil {
		var ambiguous *AmbiguousEmailError
		if errors.As(lookupErr, &ambiguous) {
			return models.OperatorUserSummary{}, lookupErr
		}
		return models.OperatorUserSummary{}, fmt.Errorf("%w: %v", ErrOperatorUserLookupFailed, lookupErr)
	}
	if !found {
		return models.OperatorUserSummary{}, ErrOperatorUserNotFound
	}

	return operatorUserSummaryFromUser(user), nil
}

// GetUserByID addresses an account by the id printed by `users list`, which is
// the only handle that reaches EVERY row. An address does not: a row the strict
// NormalizeAuthEmail rule refuses — the decorated legacy forms the boot repair
// leaves standing (AuthEmailRenormalizer) — cannot be passed to any
// email-taking command at all, and its bare address resolves a DIFFERENT
// account, the one that won the repair.
func (service *OperatorUserService) GetUserByID(ctx context.Context, userID uint) (models.OperatorUserSummary, error) {
	if userID == 0 {
		return models.OperatorUserSummary{}, ErrOperatorUserIDRequired
	}

	user, found, err := service.users.FindByIDOptional(ctx, userID)
	if err != nil {
		return models.OperatorUserSummary{}, fmt.Errorf("%w: %v", ErrOperatorUserLookupFailed, err)
	}
	if !found {
		return models.OperatorUserSummary{}, ErrOperatorUserNotFound
	}

	return operatorUserSummaryFromUser(user), nil
}

func (service *OperatorUserService) DeleteUserByEmail(ctx context.Context, email string) (models.OperatorUserSummary, error) {
	userSummary, err := service.GetUserByEmail(ctx, email)
	if err != nil {
		return models.OperatorUserSummary{}, err
	}

	return service.deleteUser(ctx, userSummary)
}

func (service *OperatorUserService) DeleteUserByID(ctx context.Context, userID uint) (models.OperatorUserSummary, error) {
	userSummary, err := service.GetUserByID(ctx, userID)
	if err != nil {
		return models.OperatorUserSummary{}, err
	}

	return service.deleteUser(ctx, userSummary)
}

func (service *OperatorUserService) deleteUser(ctx context.Context, userSummary models.OperatorUserSummary) (models.OperatorUserSummary, error) {
	if deleteErr := service.users.DeleteAccountAndRelatedData(ctx, userSummary.ID); deleteErr != nil {
		// %w on both: the delete advances the calendar-feed restore fence
		// inside its own transaction, so deleteErr may be the fence's refusal
		// or its half-advanced outcome, which the operator CLI classifies with
		// errors.Is/errors.As — a %v here would flatten it into text.
		return models.OperatorUserSummary{}, fmt.Errorf("%w: %w", ErrOperatorUserDeleteFailed, deleteErr)
	}

	return userSummary, nil
}

// SetEmailByID re-homes one account to a new address. It is the repair path for
// an account the boot-time email renormalizer had to leave locked out — a
// duplicate mailbox or a value it could not reduce to an addr-spec — and it
// exists because deleting such a row is not a repair: the account's whole
// health history goes with it.
//
// The new address is validated by the SAME strict rule a later login input is
// normalized under, so the repair cannot store an identity no sign-in can
// reproduce. Uniqueness is checked here for a legible refusal and decided by
// the unique index underneath, which is what makes a concurrent create safe.
// The write bumps auth_session_version: the address is the login identity.
//
// beforeWrite, when set, runs once every refusal above the write has passed and
// immediately before it; its error refuses the write. The CLI passes the
// operator fence gate there, so a no-op or a refused address advances nothing.
//
// Both summaries are returned — the row as it stood and as it now stands — so
// the caller can show the operator exactly which account moved and from what.
func (service *OperatorUserService) SetEmailByID(ctx context.Context, userID uint, email string, beforeWrite func(context.Context) error) (models.OperatorUserSummary, models.OperatorUserSummary, error) {
	before, err := service.GetUserByID(ctx, userID)
	if err != nil {
		return models.OperatorUserSummary{}, models.OperatorUserSummary{}, err
	}

	normalizedEmail, err := normalizeOperatorUserEmail(email)
	if err != nil {
		return models.OperatorUserSummary{}, models.OperatorUserSummary{}, err
	}

	// A re-run with the address the row already carries is a no-op, not a
	// repair, and it must not reach the write: that write bumps
	// auth_session_version, so a scripted retry would sign the owner out of the
	// session they had just signed into. Byte equality, deliberately: a stored
	// value that only differs in case IS a repair and must go through.
	if normalizedEmail == before.Email {
		return before, before, nil
	}

	taken, err := service.users.ExistsByNormalizedEmailExcludingUser(ctx, normalizedEmail, userID)
	if err != nil {
		return models.OperatorUserSummary{}, models.OperatorUserSummary{}, fmt.Errorf("%w: %v", ErrOperatorUserLookupFailed, err)
	}
	if taken {
		return models.OperatorUserSummary{}, models.OperatorUserSummary{}, ErrOperatorUserEmailExists
	}

	if beforeWrite != nil {
		if err := beforeWrite(ctx); err != nil {
			return models.OperatorUserSummary{}, models.OperatorUserSummary{}, err
		}
	}
	changed, err := service.users.SetUserEmailByIDAndRevokeSessions(ctx, userID, before.Email, normalizedEmail)
	if err != nil {
		// A half-advanced fence arrives joined to the write's own failure, a
		// lost unique-index race included; mapping that race to a bare
		// ErrOperatorUserEmailExists would hide that the fence file moved.
		if isRegistrationUniqueConstraintError(err) && !errors.Is(err, ErrCalendarFeedFenceHalfAdvanced) {
			return models.OperatorUserSummary{}, models.OperatorUserSummary{}, ErrOperatorUserEmailExists
		}
		// %w on both, for the reason deleteUser gives: the re-home advances
		// the restore fence inside its own transaction.
		return models.OperatorUserSummary{}, models.OperatorUserSummary{}, fmt.Errorf("%w: %w", ErrOperatorUserSetEmailFailed, err)
	}
	if !changed {
		return models.OperatorUserSummary{}, models.OperatorUserSummary{}, ErrOperatorUserChangedUnderRepair
	}

	after := before
	after.Email = normalizedEmail
	return before, after, nil
}

// CreateOwner provisions an owner account from the operator CLI. It mirrors the
// web registration shape (bcrypt password hash, recovery code, role,
// AuthSessionVersion, cycle defaults, built-in symptoms) but bypasses the
// registration-mode gate because it is a local operator action, not a public
// surface. Multiple independent owners may coexist on one instance (household
// self-hosting); the only uniqueness constraint is the email address, and each
// owner's data stays isolated by user_id. The onboarding baseline (last period
// start, cycle defaults) is intentionally left for the owner to complete on
// first sign-in — health data must not flow through provisioning. The recovery
// code is returned for the caller to surface; the CLI prints it only on explicit
// opt-in so it cannot leak into install logs. With localSignInEnabled false
// (OIDC_LOGIN_MODE=oidc_only) none is minted and the code returned is empty.
//
// beforeWrite, when set, runs once every refusal above the insert has passed and
// immediately before it; its error refuses the creation. The CLI passes the
// operator fence gate there: the creation advances the restore fence like a
// revocation does (WEB-538), so a weak password or a malformed address advances
// nothing.
func (service *OperatorUserService) CreateOwner(ctx context.Context, email string, rawPassword string, localSignInEnabled bool, now time.Time, beforeWrite func(context.Context) error) (models.OperatorUserSummary, string, error) {
	normalizedEmail, err := normalizeOperatorUserEmail(email)
	if err != nil {
		return models.OperatorUserSummary{}, "", err
	}
	if err := ValidatePasswordStrength(rawPassword, normalizedEmail); err != nil {
		switch {
		case errors.Is(err, ErrPasswordTooLong):
			return models.OperatorUserSummary{}, "", ErrOperatorUserPasswordTooLong
		case errors.Is(err, ErrPasswordTooCommon):
			return models.OperatorUserSummary{}, "", ErrOperatorUserPasswordTooCommon
		default:
			return models.OperatorUserSummary{}, "", ErrOperatorUserPasswordWeak
		}
	}

	user, recoveryCode, err := service.builder.BuildOwnerUserWithRecovery(normalizedEmail, rawPassword, localSignInEnabled, now)
	if err != nil {
		return models.OperatorUserSummary{}, "", fmt.Errorf("%w: %v", ErrOperatorUserCreateFailed, err)
	}

	// An address already taken is answered before beforeWrite, so a
	// --skip-if-exists re-run needs no fence and advances none. The unique email
	// index stays the authoritative guard: a duplicate from a concurrent create
	// is rejected by the insert. Account count is intentionally not gated, so a
	// household can hold several owners.
	exists, err := service.users.ExistsByNormalizedEmail(ctx, normalizedEmail)
	if err != nil {
		return models.OperatorUserSummary{}, "", fmt.Errorf("%w: %v", ErrOperatorUserCreateFailed, err)
	}
	if exists {
		return models.OperatorUserSummary{}, "", ErrOperatorUserEmailExists
	}
	if beforeWrite != nil {
		if err := beforeWrite(ctx); err != nil {
			return models.OperatorUserSummary{}, "", err
		}
	}
	if err := service.users.CreateUserWithSymptoms(ctx, &user, BuiltinSymptomRecordsForUser(0)); err != nil {
		if isRegistrationUniqueConstraintError(err) {
			return models.OperatorUserSummary{}, "", ErrOperatorUserEmailExists
		}
		// %w on both: the CLI tells a half-advanced fence from a refusal by the chain.
		return models.OperatorUserSummary{}, "", fmt.Errorf("%w: %w", ErrOperatorUserCreateFailed, err)
	}

	return operatorUserSummaryFromUser(user), recoveryCode, nil
}

func normalizeOperatorUserEmail(email string) (string, error) {
	trimmedRaw := strings.TrimSpace(email)
	if trimmedRaw == "" {
		return "", ErrOperatorUserEmailRequired
	}

	normalized := NormalizeAuthEmail(trimmedRaw)
	if normalized == "" {
		return "", ErrOperatorUserEmailInvalid
	}
	return normalized, nil
}

func operatorUserSummaryFromUser(user models.User) models.OperatorUserSummary {
	return models.OperatorUserSummary{
		ID:                  user.ID,
		DisplayName:         user.DisplayName,
		Email:               user.Email,
		Role:                user.Role,
		OnboardingCompleted: user.OnboardingCompleted,
		CreatedAt:           user.CreatedAt,
	}
}
