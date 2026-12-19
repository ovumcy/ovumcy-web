package services

import (
	"context"
	"encoding/base32"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// FieldCiphertextRebinder is the boot-time conversion of field ciphertext
// sealed WITHOUT context binding (the format early releases wrote) into
// ciphertext bound to its own field and account. Until a row is converted the
// normal read path refuses it (security.DecryptField has no unbound fallback),
// so this pass is the one place that opens the legacy format.
//
// It is keyed on the DATA, never on a recorded flag: every boot walks every
// non-empty ciphertext and skips the rows that already open with their
// binding, so a backup restored later with legacy rows is converted on the
// next start, and an interrupted pass simply continues. Each row is replaced
// by a compare-and-set on the exact ciphertext that was read, so a concurrent
// write is never clobbered and a converted row is never wrapped twice (a
// bound value does not open as legacy, so it is skipped before any write).
// A row that opens under neither format (a wrong or rotated SECRET_KEY, a
// tampered value) is left byte for byte as it was.
type FieldCiphertextRebinder struct {
	store     FieldCiphertextStore
	secretKey []byte
	batchSize int
}

// FieldCiphertextStore is the storage side of the rebinder.
type FieldCiphertextStore interface {
	// ListFieldCiphertexts returns up to limit non-empty ciphertexts of column
	// with a key after afterKey, in key order.
	ListFieldCiphertexts(ctx context.Context, column string, afterKey string, limit int) ([]models.FieldCiphertextRow, error)
	// ReplaceFieldCiphertextCAS swaps the row's ciphertext for newValue only
	// while it still equals row.Value; false means another write won.
	ReplaceFieldCiphertextCAS(ctx context.Context, column string, row models.FieldCiphertextRow, newValue string) (bool, error)
}

// FieldCiphertextColumn names one encrypted column and the aad function its
// writer binds with: the same function its reader passes to DecryptField.
type FieldCiphertextColumn struct {
	Name string
	AAD  func(ownerID uint) []byte
	// LegacyPlaintext accepts a value opened in the unbound format only when it
	// has the shape this column stores. An unbound value carries no field or
	// account, so without it a ciphertext moved in from another column would be
	// sealed as this column's own. nil: no release wrote this column unbound,
	// so such a value is never opened and the reader keeps refusing it.
	LegacyPlaintext func(plaintext string) bool
}

// FieldCiphertextColumns is every column that stores security.EncryptField
// output. A source scan (TestEveryEncryptFieldCallSiteIsCoveredByTheRebinder)
// derives the set of aad functions from the EncryptField call sites and fails
// when one is missing here.
func FieldCiphertextColumns() []FieldCiphertextColumn {
	return []FieldCiphertextColumn{
		{Name: models.FieldColumnTOTPSecret, AAD: aadForTOTPSecret, LegacyPlaintext: legacyTOTPSecretShape},
		{Name: models.FieldColumnWebhookURL, AAD: aadForWebhookURL, LegacyPlaintext: legacyWebhookURLShape},
		// Sealed with its owner binding from its first sealed release.
		{Name: models.FieldColumnOIDCLogoutIDTokenHint, AAD: oidcLogoutIDTokenHintAAD},
	}
}

// legacyTOTPSecretShape: an unpadded base32 seed of at least 80 bits, what
// every release's enrolment generated.
func legacyTOTPSecretShape(plaintext string) bool {
	decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(plaintext, "="))
	return err == nil && len(decoded) >= 10
}

// legacyWebhookURLShape: an absolute http(s) URL with a host on one line. It
// tells an endpoint from a TOTP seed or a token; the delivery path applies the
// full endpoint policy as before.
func legacyWebhookURLShape(plaintext string) bool {
	if strings.ContainsAny(plaintext, "\r\n") {
		return false
	}
	parsed, err := url.Parse(plaintext)
	if err != nil || parsed.Host == "" {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return scheme == "http" || scheme == "https"
}

// FieldRebindOutcome counts what one pass did to one column. It carries no
// row key, owner id, ciphertext or plaintext.
type FieldRebindOutcome struct {
	Column       string
	Rewritten    int
	AlreadyBound int
	// Unreadable rows open under neither format and were left untouched.
	Unreadable int
	// Raced rows changed between the read and the write; the newer value won.
	Raced int
	// Refused rows are unbound but hold nothing this column could have held
	// unbound; they were left untouched and the reader keeps refusing them.
	Refused int
}

// Pending is the number of rows this pass could not leave bound.
func (outcome FieldRebindOutcome) Pending() int {
	return outcome.Unreadable + outcome.Raced + outcome.Refused
}

const fieldRebindBatchSize = 100

func NewFieldCiphertextRebinder(store FieldCiphertextStore, secretKey []byte) *FieldCiphertextRebinder {
	return &FieldCiphertextRebinder{store: store, secretKey: secretKey, batchSize: fieldRebindBatchSize}
}

// Run converts every legacy row of every column. A storage error ends the
// pass at once; what was already rewritten stays rewritten and the next boot
// continues from the data.
func (rebinder *FieldCiphertextRebinder) Run(ctx context.Context) ([]FieldRebindOutcome, error) {
	if rebinder == nil || rebinder.store == nil {
		return nil, errors.New("field ciphertext rebinder: store is required")
	}
	if len(rebinder.secretKey) == 0 {
		return nil, errors.New("field ciphertext rebinder: secret key is required")
	}
	outcomes := make([]FieldRebindOutcome, 0, len(FieldCiphertextColumns()))
	for _, column := range FieldCiphertextColumns() {
		outcome, err := rebinder.runColumn(ctx, column)
		outcomes = append(outcomes, outcome)
		if err != nil {
			return outcomes, fmt.Errorf("field ciphertext rebinder: %s: %w", column.Name, err)
		}
	}
	return outcomes, nil
}

func (rebinder *FieldCiphertextRebinder) runColumn(ctx context.Context, column FieldCiphertextColumn) (FieldRebindOutcome, error) {
	outcome := FieldRebindOutcome{Column: column.Name}
	afterKey := ""
	for {
		rows, err := rebinder.store.ListFieldCiphertexts(ctx, column.Name, afterKey, rebinder.batchSize)
		if err != nil {
			return outcome, err
		}
		if len(rows) == 0 {
			return outcome, nil
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return outcome, err
			}
			if err := rebinder.rebindRow(ctx, column, row, &outcome); err != nil {
				return outcome, err
			}
		}
		afterKey = rows[len(rows)-1].RowKey
	}
}

func (rebinder *FieldCiphertextRebinder) rebindRow(ctx context.Context, column FieldCiphertextColumn, row models.FieldCiphertextRow, outcome *FieldRebindOutcome) error {
	aad := column.AAD(row.OwnerID)
	if _, err := security.DecryptField(row.Value, rebinder.secretKey, aad); err == nil {
		outcome.AlreadyBound++
		return nil
	}
	if column.LegacyPlaintext == nil {
		outcome.Refused++
		return nil
	}
	plaintext, err := security.OpenLegacyUnboundField(row.Value, rebinder.secretKey)
	if err != nil || row.OwnerID == 0 {
		outcome.Unreadable++
		return nil
	}
	if !column.LegacyPlaintext(plaintext) {
		outcome.Refused++
		return nil
	}
	bound, err := security.EncryptField(plaintext, rebinder.secretKey, aad)
	if err != nil {
		outcome.Unreadable++ // codecov:ignore -- defensive: a non-empty key and aad make EncryptField fail only on a crypto/rand error
		return nil
	}
	if reopened, err := security.DecryptField(bound, rebinder.secretKey, aad); err != nil || reopened != plaintext {
		outcome.Unreadable++ // codecov:ignore -- defensive: a value just sealed under this key and aad always reopens
		return nil
	}
	applied, err := rebinder.store.ReplaceFieldCiphertextCAS(ctx, column.Name, row, bound)
	if err != nil {
		return err
	}
	if !applied {
		outcome.Raced++
		return nil
	}
	outcome.Rewritten++
	return nil
}
