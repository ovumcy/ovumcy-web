package services

import (
	"context"
	"encoding/base32"
	"errors"
	"fmt"
	"log"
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
//
// Limit, stated plainly: the unbound format carries no account, so a legacy
// ciphertext that was MOVED (not copied) from one account's row into another's
// cannot be told from the second account's own value, and is bound to the row
// it sits in. What is detected: a legacy value held byte for byte by more than
// one row (a copy) is refused in every row, and a value bound to another
// account is reported as moved, never as a key problem. No completion marker
// is recorded: a marker would not stop a writer of the database (who can delete
// it) and would lock a restored pre-binding backup out of its own two-factor
// secrets; the data-keyed pass writes nothing once every row is bound, so a
// restore re-arms nothing beyond what the restored rows legitimately were.
type FieldCiphertextRebinder struct {
	store     FieldCiphertextStore
	secretKey []byte
	batchSize int
	// probeBudget caps the opens one column spends naming the account a
	// stray ciphertext is bound to.
	probeBudget int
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
		// Sealed with its owner binding from its first sealed release.
		{Name: models.FieldColumnWebhookURL, AAD: aadForWebhookURL},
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
	// unbound; they were left untouched and the reader keeps refusing them. A
	// column with no legacy opener never opens the unbound format, so there a
	// value sealed under another key also lands here, not in Unreadable.
	Refused int
	// Transplanted rows hold a ciphertext bound to ANOTHER account of this
	// instance: it opens under that account's binding, so the key is healthy and
	// the value was moved here (backup or database tampering). Left untouched.
	Transplanted int
	// Duplicated rows hold a legacy (unbound) ciphertext that another row holds
	// byte for byte: one copy was moved in from another account, and the
	// unbound format cannot say which. Left untouched.
	Duplicated int
}

// Pending is the number of rows this pass could not leave bound.
func (outcome FieldRebindOutcome) Pending() int {
	return outcome.Unreadable + outcome.Raced + outcome.Refused + outcome.Transplanted + outcome.Duplicated
}

const fieldRebindBatchSize = 100

// fieldRebindProbeBudget caps the AEAD opens one column spends looking for the
// account a stray ciphertext is bound to, so a wrong SECRET_KEY over a large
// instance (every row unreadable) cannot turn the pass quadratic.
const fieldRebindProbeBudget = 100000

// columnScan is what one read-only walk over a column learns before any row is
// rewritten: the accounts holding a value, and which unbound values occur more
// than once.
type columnScan struct {
	owners      []uint
	legacyCount map[string]int
	probesLeft  int
}

func NewFieldCiphertextRebinder(store FieldCiphertextStore, secretKey []byte) *FieldCiphertextRebinder {
	return &FieldCiphertextRebinder{store: store, secretKey: secretKey, batchSize: fieldRebindBatchSize, probeBudget: fieldRebindProbeBudget}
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

// scanColumn walks the column once without writing. It is cheap on a converted
// instance: every row opens bound and nothing is counted.
func (rebinder *FieldCiphertextRebinder) scanColumn(ctx context.Context, column FieldCiphertextColumn) (*columnScan, error) {
	scan := &columnScan{legacyCount: map[string]int{}, probesLeft: rebinder.probeBudget}
	seen := map[uint]bool{}
	afterKey := ""
	for {
		rows, err := rebinder.store.ListFieldCiphertexts(ctx, column.Name, afterKey, rebinder.batchSize)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return scan, nil
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if row.OwnerID != 0 && !seen[row.OwnerID] {
				seen[row.OwnerID] = true
				scan.owners = append(scan.owners, row.OwnerID)
			}
			if column.LegacyPlaintext == nil || row.OwnerID == 0 {
				continue
			}
			if _, err := security.DecryptField(row.Value, rebinder.secretKey, column.AAD(row.OwnerID)); err == nil {
				continue
			}
			if _, err := security.OpenLegacyUnboundField(row.Value, rebinder.secretKey); err == nil {
				scan.legacyCount[row.Value]++
			}
		}
		afterKey = rows[len(rows)-1].RowKey
	}
}

// boundToAnotherAccount reports whether value opens under the binding of any
// other account that holds a row in the column.
func (rebinder *FieldCiphertextRebinder) boundToAnotherAccount(column FieldCiphertextColumn, row models.FieldCiphertextRow, scan *columnScan) bool {
	for _, owner := range scan.owners {
		if owner == row.OwnerID {
			continue
		}
		if scan.probesLeft <= 0 {
			return false
		}
		scan.probesLeft--
		if _, err := security.DecryptField(row.Value, rebinder.secretKey, column.AAD(owner)); err == nil {
			return true
		}
	}
	return false
}

func (rebinder *FieldCiphertextRebinder) runColumn(ctx context.Context, column FieldCiphertextColumn) (FieldRebindOutcome, error) {
	outcome := FieldRebindOutcome{Column: column.Name}
	scan, err := rebinder.scanColumn(ctx, column)
	if err != nil {
		return outcome, err
	}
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
			if err := rebinder.rebindRow(ctx, column, row, scan, &outcome); err != nil {
				return outcome, err
			}
		}
		afterKey = rows[len(rows)-1].RowKey
	}
}

func (rebinder *FieldCiphertextRebinder) rebindRow(ctx context.Context, column FieldCiphertextColumn, row models.FieldCiphertextRow, scan *columnScan, outcome *FieldRebindOutcome) error {
	aad := column.AAD(row.OwnerID)
	if _, err := security.DecryptField(row.Value, rebinder.secretKey, aad); err == nil {
		outcome.AlreadyBound++
		return nil
	}
	if column.LegacyPlaintext == nil {
		if rebinder.boundToAnotherAccount(column, row, scan) {
			outcome.Transplanted++
			return nil
		}
		outcome.Refused++
		return nil
	}
	plaintext, err := security.OpenLegacyUnboundField(row.Value, rebinder.secretKey)
	if err != nil || row.OwnerID == 0 {
		if rebinder.boundToAnotherAccount(column, row, scan) {
			outcome.Transplanted++
			return nil
		}
		outcome.Unreadable++
		return nil
	}
	if !column.LegacyPlaintext(plaintext) {
		outcome.Refused++
		return nil
	}
	// An unbound ciphertext names no account, so a value that sits in one row
	// can be told from a transplant only when a second row holds the same
	// bytes. Sealing either copy to the row it sits in would launder the
	// transplant into a valid binding, so every copy is left as it is.
	if scan.legacyCount[row.Value] > 1 {
		outcome.Duplicated++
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
	log.Printf("field rebind: %s rebound to its owner, owner id=%d", column.Name, row.OwnerID)
	return nil
}
