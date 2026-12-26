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

// settleShownMember settles one member of a save: it says in write whether the
// member is written, keeps the first refusal in refused, and returns the value
// the row holds after the save.
func settleShownMember[T comparable](write *bool, refused *error, base *T, sent T, stored T) T {
	written, err := settleShownSetting(base, sent, stored)
	if err != nil && *refused == nil {
		*refused = err
	}
	*write = written
	if !written {
		return stored
	}
	return sent
}
