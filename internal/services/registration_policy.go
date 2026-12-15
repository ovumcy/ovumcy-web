package services

import (
	"errors"
	"fmt"
	"strings"
)

var ErrAuthRegistrationDisabled = errors.New("auth registration disabled")

type RegistrationMode string

const (
	RegistrationModeOpen   RegistrationMode = "open"
	RegistrationModeClosed RegistrationMode = "closed"
	// RegistrationModeFirstOwner is the unset default: web sign-up creates the
	// instance's first account and closes once any account exists. Keeping it
	// open for later sign-ups takes an explicit REGISTRATION_MODE=open.
	RegistrationModeFirstOwner RegistrationMode = "first-owner"
)

func ParseRegistrationMode(raw string) (RegistrationMode, error) {
	mode := RegistrationMode(strings.ToLower(strings.TrimSpace(raw)))
	if mode == "" {
		return RegistrationModeFirstOwner, nil
	}
	if err := mode.Validate(); err != nil {
		return "", err
	}
	return mode, nil
}

func (mode RegistrationMode) Validate() error {
	switch mode {
	case RegistrationModeOpen, RegistrationModeClosed, RegistrationModeFirstOwner:
		return nil
	default:
		return fmt.Errorf("REGISTRATION_MODE must be one of: first-owner (the default when unset), open, closed")
	}
}

// IsOpen reports the explicit opt-in to sign-ups beyond the first account.
func (mode RegistrationMode) IsOpen() bool {
	return mode == RegistrationModeOpen
}
