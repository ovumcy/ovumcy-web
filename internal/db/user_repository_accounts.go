package db

import (
	"context"
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

func (repo *UserRepository) CountUsers(ctx context.Context) (int64, error) {
	var count int64
	if err := repo.database.WithContext(ctx).Model(&models.User{}).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (repo *UserRepository) ListOperatorUserSummaries(ctx context.Context) ([]models.OperatorUserSummary, error) {
	summaries := make([]models.OperatorUserSummary, 0)
	if err := repo.database.WithContext(ctx).
		Model(&models.User{}).
		Select("id", "display_name", "email", "role", "onboarding_completed", "created_at").
		Order("created_at ASC").
		Order("id ASC").
		Find(&summaries).Error; err != nil {
		return nil, err
	}
	return summaries, nil
}

func (repo *UserRepository) FindByID(ctx context.Context, userID uint) (models.User, error) {
	var user models.User
	if err := repo.database.WithContext(ctx).First(&user, userID).Error; err != nil {
		return models.User{}, err
	}
	return user, nil
}

func (repo *UserRepository) FindByIDOptional(ctx context.Context, userID uint) (models.User, bool, error) {
	var user models.User
	if err := repo.database.WithContext(ctx).First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.User{}, false, nil
		}
		return models.User{}, false, err
	}
	return user, true, nil
}

// FindAllByNormalizedEmail is the ONLY row-returning lookup by email this
// repository offers. It returns every matching row, ordered by id, because a
// database without idx_users_email_normalized can hold more than one row on
// one mailbox — the migration refuses to build the index over duplicates, so
// only an index dropped or restored away outside the app leaves that state —
// and a single-row lookup would hand back whichever row the query reached
// first. There is deliberately no single-row variant: every caller resolves
// through services.resolveUniqueUserByEmail, which refuses an ambiguous match
// (email_lookup_ambiguity_guard_test.go in internal/services keeps it so).
func (repo *UserRepository) FindAllByNormalizedEmail(ctx context.Context, email string) ([]models.User, error) {
	var users []models.User
	if err := repo.database.WithContext(ctx).
		Where("lower(trim(email)) = ?", email).
		Order("id ASC").
		Find(&users).Error; err != nil {
		return nil, err
	}
	return users, nil
}

func (repo *UserRepository) ExistsByNormalizedEmail(ctx context.Context, email string) (bool, error) {
	var matched int64
	if err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("lower(trim(email)) = ?", email).
		Count(&matched).Error; err != nil {
		return false, err
	}
	return matched > 0, nil
}

// ExistsByNormalizedEmailExcludingUser reports whether any user OTHER than
// excludeUserID already answers to the normalized email. The boot-time email
// renormalizer needs the self-exclusion: rewriting a row whose stored value
// differs from the canonical form only by case or whitespace would otherwise
// see the row itself as the "conflict" and skip the repair.
func (repo *UserRepository) ExistsByNormalizedEmailExcludingUser(ctx context.Context, email string, excludeUserID uint) (bool, error) {
	var count int64
	err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("lower(trim(email)) = ? AND id != ?", email, excludeUserID).
		Count(&count).Error
	return count > 0, err
}

// RenormalizeUserEmail rewrites one user's stored email to its canonical form
// under a compare-and-set on the previous value: if the row changed between
// the read and this write, zero rows match and the caller sees changed=false
// instead of clobbering a concurrent update. It deliberately does not bump
// auth_session_version — the mailbox identity is unchanged, only its stored
// spelling; this is a repair, not a credential rotation.
func (repo *UserRepository) RenormalizeUserEmail(ctx context.Context, userID uint, fromEmail string, toEmail string) (bool, error) {
	result := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND email = ?", userID, fromEmail).
		Update("email", toEmail)
	return result.RowsAffected == 1, result.Error
}

// SetUserEmailByIDAndRevokeSessions re-homes ONE account to a new address, and
// unlike RenormalizeUserEmail above it DOES bump auth_session_version, in the
// same statement: the stored email is the login identity — the value both
// AuthenticateCredentials and the OIDC email match resolve an account by — so
// changing it is a change to the account's security posture, and no cookie
// issued against the old identity may keep resolving.
//
// The CAS on the previous value is what makes it safe to run against an
// instance that is up: fromEmail is the exact string the operator was shown by
// `users list`, so a row that moved between that listing and this write matches
// zero rows and the caller reports a conflict instead of overwriting whatever
// stands there now. Uniqueness is not decided here — the unique index on
// lower(trim(email)) is, and its violation surfaces as the error.
//
// It deliberately leaves the calendar-feed columns alone. Re-homing an address
// is a repair of a locked-out account, not a compromise event, so it follows
// the routine-password-change arm of the force-rotate rule: the feed capability
// belongs to the account, not to the address, and the owner keeps the manual
// rotate control.
func (repo *UserRepository) SetUserEmailByIDAndRevokeSessions(ctx context.Context, userID uint, fromEmail string, toEmail string) (bool, error) {
	// A zero id re-homes nothing, and the fence advanced for it would record a
	// revocation that never happened.
	if err := requireUserOwnerID(userID); err != nil {
		return false, err
	}
	var rehomed bool
	err := repo.advanceCalendarFeedFenceOrRefuse(ctx, userID, func(tx *gorm.DB) error {
		result := tx.Model(&models.User{}).
			Where("id = ? AND email = ?", userID, fromEmail).
			Updates(map[string]any{
				"email":                toEmail,
				"auth_session_version": gorm.Expr("auth_session_version + 1"),
			})
		if result.Error != nil {
			return classifyUniqueConstraintError(result.Error, "users.email")
		}
		rehomed = result.RowsAffected == 1
		return nil
	})
	if err != nil {
		return false, err
	}
	return rehomed, nil
}

// requireOwnerRole is the persistence half of the owner-role-only boundary, and
// it runs on both account-creating methods below — the only two writes in this
// package that put a role into the users table.
//
// The column's CHECK still admits 'partner', a role the product does not have:
// no constant declares it, no handler or template reads it, and narrowing the
// constraint would mean rebuilding the users table on SQLite, which has no
// ALTER for a CHECK. That rebuild would DROP the account table, and with
// foreign_keys=ON a DROP TABLE fires every ON DELETE CASCADE hanging off it, so
// the migration that tightened one unused constant would delete every day log
// on the instance. The value is therefore refused where it is written instead
// of where it is stored, which is also the only place any current caller can
// reach: containment used to be web-policy only
// (`docs/SECURITY_INVARIANTS.md` → the owner-role-only privacy boundary), and a
// row carrying another role would be accepted by the database and then read by
// code written on the assumption that owner is the only role.
//
// An empty role is the one value that is not a rejection: it means "take the
// column default", which is owner. It is written out explicitly so the row
// never depends on the gorm tag and the migration default agreeing.
func requireOwnerRole(user *models.User) error {
	if user == nil {
		return ErrUnsupportedUserRole
	}
	if user.Role == "" {
		user.Role = models.RoleOwner
		return nil
	}
	if user.Role != models.RoleOwner {
		return ErrUnsupportedUserRole
	}
	return nil
}

// Create and CreateUserWithSymptoms are the only writes that insert a users
// row, and both advance the restore fence before the insert (WEB-538). A row
// created after a backup is invisible to the restore that drops it, and the
// id counter returns to the backup's value, so the next account reuses the
// id at the default session version: a restore the fence never saw would let
// the first account's cookie resolve as the second owner. The advance is the
// refusing form, as for every session writer: a fence volume that stays
// unwritable refuses the creation as an ordinary failure, with the file and
// the database marker both untouched (WEB-464).
func (repo *UserRepository) Create(ctx context.Context, user *models.User) error {
	if err := requireOwnerRole(user); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, newAccountOwnerID, func(tx *gorm.DB) error {
		return classifyUserCreateError(tx.Create(user).Error)
	})
}

// AccountsExistError refuses a firstOnly creation on an instance that already
// holds an account.
type AccountsExistError struct{}

func (AccountsExistError) Error() string              { return "an account already exists" }
func (AccountsExistError) AccountsAlreadyExist() bool { return true }

func (repo *UserRepository) CreateUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType) error {
	return repo.createUserWithSymptoms(ctx, user, symptoms, false, nil)
}

// CreateUserWithSymptomsAndPickup creates the account of a web sign-up together
// with the register-pickup grant that will show its recovery code: an account
// whose grant could not be stored would exist with a code nobody has seen, so
// neither is written without the other. pickup names the nonce and the expiry;
// the owner is the account created here. firstOnly creates on an empty instance
// only (requireNoAccountsTx).
func (repo *UserRepository) CreateUserWithSymptomsAndPickup(ctx context.Context, user *models.User, symptoms []models.SymptomType, pickup models.RegisterPickupToken, firstOnly bool) error {
	return repo.createUserWithSymptoms(ctx, user, symptoms, firstOnly, func(tx *gorm.DB) error {
		if err := issueRegisterPickupTokenTx(tx, pickup.Nonce, user.ID, pickup.ExpiresAt); err != nil {
			return &RegisterPickupIssueError{Err: err}
		}
		return nil
	})
}

// CreateUserWithSymptomsAndIdentity creates the account of a first provider
// sign-in together with the identity that signs it in: an account without one
// would hold the address and refuse the person it was made for, so neither is
// written without the other. The identity's owner is the account created here,
// never one the caller names, so this write cannot bind an existing account.
// firstOnly as in CreateUserWithSymptomsAndPickup.
func (repo *UserRepository) CreateUserWithSymptomsAndIdentity(ctx context.Context, user *models.User, symptoms []models.SymptomType, identity models.OIDCIdentity, firstOnly bool) error {
	return repo.createUserWithSymptoms(ctx, user, symptoms, firstOnly, func(tx *gorm.DB) error {
		identity.UserID = user.ID
		if err := classifyOIDCIdentityCreateError(tx.Create(&identity).Error); err != nil {
			return &OIDCIdentityLinkError{Err: err}
		}
		return nil
	})
}

// requireNoAccountsTx refuses unless the instance holds no account. It shares
// the insert's transaction: SQLite write transactions open with BEGIN
// IMMEDIATE, and on Postgres a self-conflicting table lock serializes two
// racing first sign-ups, so only one can land.
func requireNoAccountsTx(tx *gorm.DB) error {
	var lockErr error
	if tx.Name() == string(DriverPostgres) {
		lockErr = tx.Exec("LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE").Error
	}
	var count int64
	if err := errors.Join(lockErr, tx.Model(&models.User{}).Count(&count).Error); err != nil {
		return err
	}
	if count != 0 {
		return AccountsExistError{}
	}
	return nil
}

// createUserWithSymptoms inserts the account and its seed symptoms in one
// transaction. companion, when given, writes in that transaction what the
// account must not exist without, once user.ID is assigned.
func (repo *UserRepository) createUserWithSymptoms(ctx context.Context, user *models.User, symptoms []models.SymptomType, firstOnly bool, companion func(tx *gorm.DB) error) error {
	if err := requireOwnerRole(user); err != nil {
		return err
	}
	return repo.advanceCalendarFeedFenceOrRefuse(ctx, newAccountOwnerID, func(tx *gorm.DB) error {
		if firstOnly {
			if err := requireNoAccountsTx(tx); err != nil {
				return err
			}
		}
		if err := classifyUserCreateError(tx.Create(user).Error); err != nil {
			return err
		}
		if companion != nil {
			if err := companion(tx); err != nil {
				return err
			}
		}
		if len(symptoms) == 0 {
			return nil
		}

		prepared := make([]models.SymptomType, len(symptoms))
		copy(prepared, symptoms)
		for index := range prepared {
			prepared[index].UserID = user.ID
		}

		// The seed rows go in through this transaction's own handle rather
		// than through SymptomRepository, so they are held to the same owner
		// check its inserts are: the id stamped above comes from the insert
		// one statement earlier, and a row that ended up with a zero owner
		// would be unreachable by every owner-scoped read and by account
		// erasure.
		// codecov:ignore:start -- no test can drive this arm: user.ID is
		// assigned by the insert one statement earlier in this same
		// transaction, so prepared never carries a zero owner while that
		// insert succeeds, and the function returns before here when it does
		// not. The check is written for the refactor that moves, reorders or
		// re-sources that insert, and the ordering is pinned by
		// TestUserRepositoryCreateUserWithSymptomsChecksSeedOwnersInSource.
		if err := requireSymptomOwners(prepared); err != nil {
			return &SymptomSeedError{Err: err}
		}
		// codecov:ignore:end

		if err := tx.Create(&prepared).Error; err != nil {
			return &SymptomSeedError{Err: err}
		}
		return nil
	})
}
