package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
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
// A row that opens under neither format (a wrong SECRET_KEY, a tampered value)
// is left byte for byte as it was.
//
// With a previous key (WithPreviousSecretKey), a row bound under it is already
// bound, and the duplicate count and the transplant search see it. A legacy
// value only the previous key opens is counted and left: nothing at boot shows
// that the current key is not mistyped, and such a value must not end up under
// a key nobody keeps. `ovumcy reencrypt-fields` converts it with
// ConvertPreviousKeyValues, once the server has started with that key.
//
// Limit, stated plainly: the unbound format carries no account, so a legacy
// ciphertext that was MOVED (not copied) from one account's row into another's
// cannot be told from the second account's own value, and is bound to the row
// it sits in. What is detected: a legacy value whose plaintext another row
// also holds (bound or not, in any encoding: a copy) is refused in every
// legacy row, and a value that opens under another account's binding, in this
// column or another, is reported as moved, never as a key problem. A legacy
// value MOVED out of its source row stays undetectable. No completion marker
// is recorded: a marker would not stop a writer of the database (who can delete
// it) and would lock a restored pre-binding backup out of its own two-factor
// secrets; the data-keyed pass writes nothing once every row is bound, so a
// restore re-arms nothing beyond what the restored rows legitimately were.
type FieldCiphertextRebinder struct {
	store             FieldCiphertextStore
	secretKey         []byte
	previousSecretKey []byte
	// convertPrevious lets the pass convert a legacy value that only the
	// previous key opens.
	convertPrevious bool
	batchSize       int
	// probeBudget caps the opens one column spends naming the account a
	// stray ciphertext is bound to.
	probeBudget int
	// digestKey is derived from secretKey at the start of Run.
	digestKey []byte
}

// WithPreviousSecretKey lets the pass read values sealed under the key rotated
// away from. Nothing is sealed with it. Empty is no previous key.
func (rebinder *FieldCiphertextRebinder) WithPreviousSecretKey(previousSecretKey []byte) *FieldCiphertextRebinder {
	rebinder.previousSecretKey = previousSecretKey
	return rebinder
}

// ConvertPreviousKeyValues also converts the legacy values only the previous
// key opens. The boot pass must not use it.
func (rebinder *FieldCiphertextRebinder) ConvertPreviousKeyValues() *FieldCiphertextRebinder {
	rebinder.convertPrevious = true
	return rebinder
}

// open reads a bound value under the current key, or the previous one.
func (rebinder *FieldCiphertextRebinder) open(value string, aad []byte) (string, error) {
	return security.DecryptFieldWithPrevious(value, rebinder.secretKey, rebinder.previousSecretKey, aad)
}

// openLegacy reads an unbound value under the current key, or the previous one.
// underPrevious says that only the previous key opened it.
func (rebinder *FieldCiphertextRebinder) openLegacy(value string) (plaintext string, underPrevious bool, err error) {
	plaintext, err = security.OpenLegacyUnboundField(value, rebinder.secretKey)
	if err != nil && len(rebinder.previousSecretKey) > 0 {
		plaintext, err = security.OpenLegacyUnboundField(value, rebinder.previousSecretKey)
		return plaintext, err == nil, err
	}
	return plaintext, false, err
}

// CountNeedingPreviousKey is the number of stored values that open under the
// previous key and not under the current one: what still needs that key. An
// unbound value the pass left or refused counts too. It writes nothing.
func (rebinder *FieldCiphertextRebinder) CountNeedingPreviousKey(ctx context.Context) (int, error) {
	if len(rebinder.previousSecretKey) == 0 {
		return 0, nil
	}
	count := 0
	for _, column := range FieldCiphertextColumns() {
		afterKey := ""
		for {
			rows, err := rebinder.store.ListFieldCiphertexts(ctx, column.Name, afterKey, rebinder.batchSize)
			if err != nil {
				return 0, fmt.Errorf("field ciphertext rebinder: %s: %w", column.Name, err)
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				if rebinder.needsPreviousKey(column, row) {
					count++
				}
			}
			afterKey = rows[len(rows)-1].RowKey
		}
	}
	return count, nil
}

func (rebinder *FieldCiphertextRebinder) needsPreviousKey(column FieldCiphertextColumn, row models.FieldCiphertextRow) bool {
	aad := column.AAD(row.OwnerID)
	if security.FieldOpensUnder(row.Value, rebinder.secretKey, aad) {
		return false
	}
	if _, err := rebinder.open(row.Value, aad); err == nil {
		return true
	}
	if column.LegacyPlaintext == nil {
		return false
	}
	_, underPrevious, _ := rebinder.openLegacy(row.Value)
	return underPrevious
}

// FieldCiphertextStore is the storage side of the rebinder.
type FieldCiphertextStore interface {
	// ListFieldCiphertexts returns up to limit non-empty ciphertexts of column
	// with a key after afterKey, in key order.
	ListFieldCiphertexts(ctx context.Context, column string, afterKey string, limit int) ([]models.FieldCiphertextRow, error)
	// ReplaceFieldCiphertextCAS swaps the row's ciphertext for newValue only
	// while it still equals row.Value; false means another write won.
	ReplaceFieldCiphertextCAS(ctx context.Context, column string, row models.FieldCiphertextRow, newValue string) (bool, error)
	// ListUserIDs returns up to limit account ids greater than afterID, in id
	// order: every account, whether or not it holds a ciphertext, so a value
	// moved out of an emptied row can still be traced to its owner.
	ListUserIDs(ctx context.Context, afterID uint, limit int) ([]uint, error)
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
// row key, owner id, ciphertext or plaintext (the pass logs an owner id per
// refused row separately).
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
	// Transplanted rows hold a ciphertext bound to another account of this
	// instance, in this column or another: it opens under that binding, so the
	// key is healthy and the value was moved here (backup or database
	// tampering). Left untouched. A value sealed under an account since deleted
	// has no binding to find and stays Unreadable or Refused.
	Transplanted int
	// Duplicated rows hold a legacy (unbound) ciphertext whose plaintext
	// another row also holds, bound or not, in any encoding: one copy was moved
	// in from another account, and the unbound format cannot say which. Left
	// untouched.
	Duplicated int
	// AwaitingReencrypt rows hold a legacy value that only the previous key
	// opens. The boot pass leaves them for `ovumcy reencrypt-fields`, and the
	// reader refuses them until then.
	AwaitingReencrypt int
	// ProbesExhausted counts unclassified rows whose search for a foreign
	// binding stopped at the probe budget: they are in Unreadable or Refused,
	// and a transplant among them may have gone unnoticed.
	ProbesExhausted int
}

// Pending is the number of rows this pass could not leave bound, without the
// ones it leaves for `ovumcy reencrypt-fields`.
func (outcome FieldRebindOutcome) Pending() int {
	return outcome.Unreadable + outcome.Raced + outcome.Refused + outcome.Transplanted + outcome.Duplicated
}

const fieldRebindBatchSize = 100

// fieldRebindProbeBudget caps the AEAD opens one column spends looking for the
// account a stray ciphertext is bound to, so a wrong SECRET_KEY over a large
// instance (every row unreadable) cannot turn the pass quadratic.
const fieldRebindProbeBudget = 100000

// plaintextDigest is a truncated keyed digest of a decrypted value. It lives
// only in memory for the length of one pass (16 bytes per row that opens) and
// is never logged; without the key it names nothing.
type plaintextDigest [16]byte

// columnScan is what one read-only walk over a column learns before any row is
// rewritten: every account of the instance, and how many rows (bound or
// legacy) hold each plaintext.
type columnScan struct {
	owners         []uint
	plaintextCount map[plaintextDigest]int
	probesLeft     int
}

func NewFieldCiphertextRebinder(store FieldCiphertextStore, secretKey []byte) *FieldCiphertextRebinder {
	return &FieldCiphertextRebinder{store: store, secretKey: secretKey, batchSize: fieldRebindBatchSize, probeBudget: fieldRebindProbeBudget}
}

func (rebinder *FieldCiphertextRebinder) digestOf(plaintext string) plaintextDigest {
	mac := hmac.New(sha256.New, rebinder.digestKey)
	mac.Write([]byte(plaintext))
	var digest plaintextDigest
	copy(digest[:], mac.Sum(nil))
	return digest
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
	digestKey, err := security.DeriveTokenSigningKey(rebinder.secretKey, security.FieldRebindDigestKeyLabel)
	if err != nil {
		return nil, fmt.Errorf("field ciphertext rebinder: %w", err) // codecov:ignore -- the key was checked non-empty above
	}
	rebinder.digestKey = digestKey
	owners, err := rebinder.listOwners(ctx)
	if err != nil {
		return nil, fmt.Errorf("field ciphertext rebinder: %w", err)
	}
	outcomes := make([]FieldRebindOutcome, 0, len(FieldCiphertextColumns()))
	for _, column := range FieldCiphertextColumns() {
		outcome, err := rebinder.runColumn(ctx, column, owners)
		outcomes = append(outcomes, outcome)
		if err != nil {
			return outcomes, fmt.Errorf("field ciphertext rebinder: %s: %w", column.Name, err)
		}
	}
	return outcomes, nil
}

// listOwners returns the id of every account of the instance, once per pass.
func (rebinder *FieldCiphertextRebinder) listOwners(ctx context.Context) ([]uint, error) {
	var owners []uint
	afterID := uint(0)
	for {
		ids, err := rebinder.store.ListUserIDs(ctx, afterID, rebinder.batchSize)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return owners, nil
		}
		owners = append(owners, ids...)
		afterID = ids[len(ids)-1]
	}
}

// scanColumn walks the column once without writing, counting the plaintext of
// every row that opens. A column with no legacy opener has no duplicate to
// find, so it is not walked at all. The walk is cheap on a converted instance:
// each row opens bound once.
func (rebinder *FieldCiphertextRebinder) scanColumn(ctx context.Context, column FieldCiphertextColumn, owners []uint) (*columnScan, error) {
	scan := &columnScan{owners: owners, plaintextCount: map[plaintextDigest]int{}, probesLeft: rebinder.probeBudget}
	if column.LegacyPlaintext == nil {
		return scan, nil
	}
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
			// Count the PLAINTEXT of every row that opens, bound or legacy, so a
			// legacy copy planted beside an already converted original counts
			// twice, and two encodings of one ciphertext (the base64 decoder
			// ignores newlines and trailing bits) are still one value.
			if plaintext, err := rebinder.open(row.Value, column.AAD(row.OwnerID)); err == nil {
				scan.plaintextCount[rebinder.digestOf(plaintext)]++
				continue
			}
			if plaintext, _, err := rebinder.openLegacy(row.Value); err == nil {
				scan.plaintextCount[rebinder.digestOf(plaintext)]++
			}
		}
		afterKey = rows[len(rows)-1].RowKey
	}
}

// boundToAnotherAccount reports whether value opens under a binding other than
// the one of the row it sits in: any account's binding, in this column or in
// any other encrypted column (a value moved to another account, or into a
// column that does not bind it, with its source row since emptied). The second
// result is true when the probe budget ran out before every binding was tried.
func (rebinder *FieldCiphertextRebinder) boundToAnotherAccount(column FieldCiphertextColumn, row models.FieldCiphertextRow, scan *columnScan) (found bool, exhausted bool) {
	columns := FieldCiphertextColumns()
	for _, owner := range scan.owners {
		for _, other := range columns {
			if owner == row.OwnerID && other.Name == column.Name {
				continue
			}
			if scan.probesLeft <= 0 {
				return false, true
			}
			scan.probesLeft--
			if _, err := rebinder.open(row.Value, other.AAD(owner)); err == nil {
				return true, false
			}
		}
	}
	return false, false
}

func (rebinder *FieldCiphertextRebinder) runColumn(ctx context.Context, column FieldCiphertextColumn, owners []uint) (FieldRebindOutcome, error) {
	outcome := FieldRebindOutcome{Column: column.Name}
	scan, err := rebinder.scanColumn(ctx, column, owners)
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

// noteIfTransplanted counts a row whose value opens under another binding and
// logs its owner id (an id only, never a value). A probe cut short by the
// budget is counted apart, so an unclassified row is not mistaken for a
// key problem that was fully ruled out.
func (rebinder *FieldCiphertextRebinder) noteIfTransplanted(column FieldCiphertextColumn, row models.FieldCiphertextRow, scan *columnScan, outcome *FieldRebindOutcome) bool {
	found, exhausted := rebinder.boundToAnotherAccount(column, row, scan)
	if exhausted {
		outcome.ProbesExhausted++
		log.Printf("field rebind: %s row not fully searched for another account's binding (probe budget spent), owner id=%d", column.Name, row.OwnerID)
	}
	if !found {
		return false
	}
	outcome.Transplanted++
	log.Printf("field rebind: %s NOT converted, value bound to another account or column (possible transplant), owner id=%d", column.Name, row.OwnerID)
	return true
}

func (rebinder *FieldCiphertextRebinder) rebindRow(ctx context.Context, column FieldCiphertextColumn, row models.FieldCiphertextRow, scan *columnScan, outcome *FieldRebindOutcome) error {
	aad := column.AAD(row.OwnerID)
	if bound, err := rebinder.open(row.Value, aad); err == nil {
		outcome.AlreadyBound++
		// The bound holder of a secret a legacy row also holds is as much a
		// party to the copy as that row, and the operator clears both.
		if column.LegacyPlaintext != nil && scan.plaintextCount[rebinder.digestOf(bound)] > 1 {
			log.Printf("field rebind: %s value also held by another row, owner id=%d", column.Name, row.OwnerID)
		}
		return nil
	}
	if column.LegacyPlaintext == nil {
		if rebinder.noteIfTransplanted(column, row, scan, outcome) {
			return nil
		}
		outcome.Refused++
		return nil
	}
	plaintext, underPrevious, err := rebinder.openLegacy(row.Value)
	if err != nil || row.OwnerID == 0 {
		if rebinder.noteIfTransplanted(column, row, scan, outcome) {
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
	// plaintext (bound or not, whatever its encoding). Sealing either copy to
	// the row it sits in would launder the transplant into a valid binding, so
	// every legacy copy is left as it is.
	if scan.plaintextCount[rebinder.digestOf(plaintext)] > 1 {
		outcome.Duplicated++
		log.Printf("field rebind: %s NOT converted, legacy value shared by several accounts, owner id=%d", column.Name, row.OwnerID)
		return nil
	}
	if underPrevious && !rebinder.convertPrevious {
		outcome.AwaitingReencrypt++
		return nil
	}
	bound, err := security.EncryptField(plaintext, rebinder.secretKey, aad)
	if err != nil {
		outcome.Unreadable++ // codecov:ignore -- defensive: a non-empty key and aad make EncryptField fail only on a crypto/rand error
		return nil
	}
	if reopened, err := rebinder.open(bound, aad); err != nil || reopened != plaintext {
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
