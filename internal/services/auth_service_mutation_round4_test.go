package services

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// The table holds a hash for each cost below the current one and no other: a
// hash at the current cost would double the work of every start for nothing.
func TestMR4TheTimingTableHoldsOnlyTheCostsBelowTheCurrentOne(t *testing.T) {
	if got, want := len(timingTopUpHashesByCost), passwordHashCost-bcrypt.MinCost; got != want {
		t.Errorf("the table holds %d hashes, want %d", got, want)
	}
	for cost := bcrypt.MinCost; cost < passwordHashCost; cost++ {
		if _, ok := timingTopUpHashesByCost[cost]; !ok {
			t.Errorf("the table has no hash of cost %d", cost)
		}
	}
}
