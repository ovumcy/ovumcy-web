package services

import (
	"errors"
	"testing"
)

// A save of several members reports the first refusal and keeps it: a later
// member that settles must not clear it, or the save would go through.
func TestMR4TheFirstRefusalOfASaveStands(t *testing.T) {
	shown := 28
	var write bool
	var refused error

	if held := settleShownMember(&write, &refused, &shown, 30, 28); held != 30 || !write || refused != nil {
		t.Fatalf("an accepted member: holds %d, written %t, refused %v; want 30, written, no refusal", held, write, refused)
	}
	settleShownMember(&write, &refused, &shown, 30, 29)
	if !errors.Is(refused, ErrSettingsChangedSinceShown) {
		t.Fatalf("a member another page changed: refused %v, want ErrSettingsChangedSinceShown", refused)
	}
	settleShownMember(&write, &refused, &shown, 30, 28)
	if !errors.Is(refused, ErrSettingsChangedSinceShown) {
		t.Fatalf("after a later accepted member: refused %v, want the first refusal kept", refused)
	}

	earlier := errors.New("refused before")
	refused = earlier
	settleShownMember(&write, &refused, &shown, 30, 29)
	if !errors.Is(refused, earlier) {
		t.Fatalf("a second refusal replaced the first: %v", refused)
	}
}
