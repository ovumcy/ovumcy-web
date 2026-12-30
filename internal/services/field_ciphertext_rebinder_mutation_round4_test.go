package services

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// Every row the pass could not bind is still pending, whatever kept it.
func TestMR4EveryKindOfUnboundRowIsPending(t *testing.T) {
	outcome := FieldRebindOutcome{Unreadable: 1, Raced: 10, Refused: 100, Transplanted: 1000, Duplicated: 10000}
	if got := outcome.Pending(); got != 11111 {
		t.Fatalf("Pending() = %d, want 11111: one digit for each kind", got)
	}
}

// The budget is the number of bindings tried, and a search it cut short says so.
func TestMR4TheSearchForAForeignBindingStopsAtItsBudget(t *testing.T) {
	const ownerID uint = 7
	key := []byte("test-secret-key-32-bytes-padding!")
	columns := FieldCiphertextColumns()
	// Tried last: the row's own binding is skipped, so its position is the
	// number of bindings the search has to try.
	last := columns[len(columns)-1]
	value, err := security.EncryptField("moved here", key, last.AAD(ownerID))
	if err != nil {
		t.Fatalf("EncryptField: %v", err)
	}
	row := models.FieldCiphertextRow{RowKey: "7", OwnerID: ownerID, Value: value}
	rebinder := NewFieldCiphertextRebinder(nil, key)

	for budget, want := range map[int]struct{ found, exhausted bool }{
		len(columns) - 2: {exhausted: true},
		len(columns) - 1: {found: true},
	} {
		scan := &columnScan{owners: []uint{ownerID}, probesLeft: budget}
		if found, exhausted := rebinder.boundToAnotherAccount(columns[0], row, scan); found != want.found || exhausted != want.exhausted {
			t.Errorf("budget %d: found = %t, exhausted = %t; want %t, %t", budget, found, exhausted, want.found, want.exhausted)
		}
	}
}
