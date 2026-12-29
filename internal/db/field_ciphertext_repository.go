package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// ErrFieldCiphertextColumnUnknown is returned for a column name the
// repository does not hold field ciphertext in.
var ErrFieldCiphertextColumnUnknown = errors.New("db: unknown field ciphertext column")

// FieldCiphertextRepository reads and compare-and-set rewrites the ciphertext
// columns (models.FieldColumn*) for the boot-time rebinder and
// `ovumcy reencrypt-fields`.
type FieldCiphertextRepository struct {
	database *gorm.DB
	users    *UserRepository
}

func NewFieldCiphertextRepository(database *gorm.DB) *FieldCiphertextRepository {
	return &FieldCiphertextRepository{database: database, users: NewUserRepository(database)}
}

type fieldCiphertextScan struct {
	RowKey  string
	OwnerID uint
	Value   string
}

// ListFieldCiphertexts returns up to limit rows of column whose ciphertext is
// non-empty and whose key sorts after afterKey ("" starts the walk), in key
// order. Empty values are not ciphertext and are never returned.
func (repo *FieldCiphertextRepository) ListFieldCiphertexts(ctx context.Context, column string, afterKey string, limit int) ([]models.FieldCiphertextRow, error) {
	if limit <= 0 {
		limit = 100
	}
	var scanned []fieldCiphertextScan
	query := repo.database.WithContext(ctx)
	switch column {
	case models.FieldColumnTOTPSecret, models.FieldColumnWebhookURL:
		after := uint64(0)
		if afterKey != "" {
			parsed, err := strconv.ParseUint(afterKey, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("db: field ciphertext cursor: %w", err)
			}
			after = parsed
		}
		valueColumn := "totp_secret"
		if column == models.FieldColumnWebhookURL {
			valueColumn = "webhook_url"
		}
		err := query.Model(&models.User{}).
			Select("CAST(id AS TEXT) AS row_key, id AS owner_id, "+valueColumn+" AS value").
			Where("id > ? AND "+valueColumn+" != ''", after).
			Order("id ASC").Limit(limit).Scan(&scanned).Error
		if err != nil {
			return nil, err
		}
	case models.FieldColumnOIDCLogoutIDTokenHint:
		// An owner that is not a positive number is read as 0, "no owner", which
		// every caller leaves untouched. Read as stored, it would fail the scan
		// and with it the whole batch. The equality is there because SQLite casts a
		// value by its leading number: '7x' and 2.5 would name accounts 7 and 2.
		// The key is compared as text because SQLite sorts one stored as a blob
		// after every text key: the cursor would never pass it, and the walk would
		// not end.
		err := query.Model(&models.OIDCLogoutState{}).
			Select("CAST(session_id AS TEXT) AS row_key, CASE WHEN user_id = CAST(user_id AS BIGINT) AND CAST(user_id AS BIGINT) > 0 THEN CAST(user_id AS BIGINT) ELSE 0 END AS owner_id, id_token_hint AS value").
			Where("CAST(session_id AS TEXT) > ? AND id_token_hint != ''", afterKey).
			Order("CAST(session_id AS TEXT) ASC").Limit(limit).Scan(&scanned).Error
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrFieldCiphertextColumnUnknown
	}

	rows := make([]models.FieldCiphertextRow, 0, len(scanned))
	for _, row := range scanned {
		rows = append(rows, models.FieldCiphertextRow(row))
	}
	return rows, nil
}

// ListUserIDs returns up to limit account ids greater than afterID in id
// order, including accounts that hold no ciphertext.
func (repo *FieldCiphertextRepository) ListUserIDs(ctx context.Context, afterID uint, limit int) ([]uint, error) {
	if limit <= 0 {
		limit = 100
	}
	var ids []uint
	err := repo.database.WithContext(ctx).Model(&models.User{}).
		Where("id > ?", afterID).Order("id ASC").Limit(limit).Pluck("id", &ids).Error
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// ReplaceFieldCiphertextCAS swaps row's ciphertext for newValue only while the
// column still holds exactly row.Value, and reports whether it did. A write
// that changed the value in between (a re-enrollment or a disable) wins and the replacement is dropped: (false, nil) is a normal
// outcome, the error is a database failure. The write touches the ciphertext
// column alone: no session version, no other posture column.
func (repo *FieldCiphertextRepository) ReplaceFieldCiphertextCAS(ctx context.Context, column string, row models.FieldCiphertextRow, newValue string) (bool, error) {
	switch column {
	case models.FieldColumnTOTPSecret:
		return repo.users.UpgradeTOTPSecretCiphertextCAS(ctx, row.OwnerID, row.Value, newValue)
	case models.FieldColumnOIDCLogoutIDTokenHint:
		if row.OwnerID == 0 {
			return false, ErrOIDCLogoutStateUnattributed
		}
		result := repo.database.WithContext(ctx).Model(&models.OIDCLogoutState{}).
			Where("session_id = ? AND user_id = ? AND id_token_hint = ?", row.RowKey, row.OwnerID, row.Value).
			UpdateColumn("id_token_hint", newValue)
		if result.Error != nil {
			return false, result.Error
		}
		return result.RowsAffected == 1, nil
	case models.FieldColumnWebhookURL:
		return repo.users.ReencryptWebhookURLCiphertextCAS(ctx, row.OwnerID, row.Value, newValue)
	default:
		return false, ErrFieldCiphertextColumnUnknown
	}
}
