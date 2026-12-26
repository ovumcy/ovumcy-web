package services

import "errors"

// ErrSettingsChangedSinceShown refuses a save that changes a setting whose
// stored value is neither the one the page showed nor the one it asks for.
// Nothing of that save is written.
var ErrSettingsChangedSinceShown = errors.New("settings changed since they were shown")

// settleShownSetting decides whether a value a settings save sent is written.
// base is what the page showed for it, nil when the caller does not say: the
// value is then written as sent. A value the page did not change is left as
// stored, and one changed both on the page and since it was shown is refused.
// All three values must be normalized alike by the caller.
func settleShownSetting[T comparable](base *T, sent T, stored T) (bool, error) {
	if base == nil {
		return true, nil
	}
	if sent == *base {
		return false, nil
	}
	if stored != *base && stored != sent {
		return false, ErrSettingsChangedSinceShown
	}
	return true, nil
}

// shownSettings settles the members of one save, collecting the columns that
// are written and remembering the first refusal.
type shownSettings struct {
	columns map[string]any
	err     error
}

// settleShownColumn settles one member into its column and returns the value
// the row holds after the save.
func settleShownColumn[T comparable](settings *shownSettings, column string, base *T, sent T, stored T) T {
	write, err := settleShownSetting(base, sent, stored)
	if err != nil && settings.err == nil {
		settings.err = err
	}
	if !write {
		return stored
	}
	settings.columns[column] = sent
	return sent
}
