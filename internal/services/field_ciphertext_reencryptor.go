package services

import (
	"context"
	"errors"
	"fmt"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// FieldCiphertextReencryptor rewrites every stored field value that is not
// already in the current form under the current key: it opens the value, seals
// it under the current key, reopens that and compares, and replaces the row by
// compare-and-set on the exact value read. It is keyed on the data, so an
// interrupted run is continued by running it again and a finished one writes
// nothing. A value that opens under neither key is left byte for byte. It never
// opens the unbound format: the boot rebinder is the one place that does.
type FieldCiphertextReencryptor struct {
	store             FieldCiphertextStore
	secretKey         []byte
	previousSecretKey []byte
	batchSize         int
}

// FieldReencryptOutcome counts what one run did to one column.
type FieldReencryptOutcome struct {
	Column    string
	Rewritten int
	// AlreadyCurrent values name the current key and open under it.
	AlreadyCurrent int
	// Unopened values open under no configured key with their row's binding.
	Unopened int
	// Raced rows changed or went away between the read and the write.
	Raced int
}

// Pending is the number of rows the run could not rewrite.
func (outcome FieldReencryptOutcome) Pending() int {
	return outcome.Unopened + outcome.Raced
}

func NewFieldCiphertextReencryptor(store FieldCiphertextStore, secretKey []byte) *FieldCiphertextReencryptor {
	return &FieldCiphertextReencryptor{store: store, secretKey: secretKey, batchSize: fieldRebindBatchSize}
}

// WithPreviousSecretKey is the key being rotated away from. It is only read
// with. Empty is no previous key.
func (reencryptor *FieldCiphertextReencryptor) WithPreviousSecretKey(previousSecretKey []byte) *FieldCiphertextReencryptor {
	reencryptor.previousSecretKey = previousSecretKey
	return reencryptor
}

// Run walks every encrypted column. A storage error ends it at once; the
// outcomes returned with it say what was rewritten before.
func (reencryptor *FieldCiphertextReencryptor) Run(ctx context.Context) ([]FieldReencryptOutcome, error) {
	if reencryptor == nil || reencryptor.store == nil {
		return nil, errors.New("field ciphertext reencryptor: store is required")
	}
	if len(reencryptor.secretKey) == 0 {
		return nil, errors.New("field ciphertext reencryptor: secret key is required")
	}
	outcomes := make([]FieldReencryptOutcome, 0, len(FieldCiphertextColumns()))
	for _, column := range FieldCiphertextColumns() {
		outcome, err := reencryptor.runColumn(ctx, column)
		outcomes = append(outcomes, outcome)
		if err != nil {
			return outcomes, fmt.Errorf("field ciphertext reencryptor: %s: %w", column.Name, err)
		}
	}
	return outcomes, nil
}

func (reencryptor *FieldCiphertextReencryptor) runColumn(ctx context.Context, column FieldCiphertextColumn) (FieldReencryptOutcome, error) {
	outcome := FieldReencryptOutcome{Column: column.Name}
	afterKey := ""
	for {
		rows, err := reencryptor.store.ListFieldCiphertexts(ctx, column.Name, afterKey, reencryptor.batchSize)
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
			if err := reencryptor.rewriteRow(ctx, column, row, &outcome); err != nil {
				return outcome, err
			}
		}
		afterKey = rows[len(rows)-1].RowKey
	}
}

func (reencryptor *FieldCiphertextReencryptor) rewriteRow(ctx context.Context, column FieldCiphertextColumn, row models.FieldCiphertextRow, outcome *FieldReencryptOutcome) error {
	aad := column.AAD(row.OwnerID)
	plaintext, err := security.DecryptFieldWithPrevious(row.Value, reencryptor.secretKey, reencryptor.previousSecretKey, aad)
	if err != nil || row.OwnerID == 0 {
		outcome.Unopened++
		return nil
	}
	if security.FieldSealedUnder(row.Value, reencryptor.secretKey) {
		outcome.AlreadyCurrent++
		return nil
	}
	sealed, err := security.EncryptField(plaintext, reencryptor.secretKey, aad)
	if err != nil {
		return err // codecov:ignore -- defensive: a non-empty key and aad make EncryptField fail only on a crypto/rand error
	}
	if reopened, err := security.DecryptFieldWithPrevious(sealed, reencryptor.secretKey, reencryptor.previousSecretKey, aad); err != nil || reopened != plaintext {
		return errors.New("a resealed value did not reopen; nothing was written for it") // codecov:ignore -- defensive: a value just sealed under this key and aad always reopens
	}
	applied, err := reencryptor.store.ReplaceFieldCiphertextCAS(ctx, column.Name, row, sealed)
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
