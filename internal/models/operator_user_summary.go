package models

import "time"

type OperatorUserSummary struct {
	ID                  uint
	DisplayName         string
	Email               string
	Role                string
	OnboardingCompleted bool
	CreatedAt           time.Time
}

// SameAccount reports whether user is the account this summary was read from,
// as an operator was shown it: the id with the same address, role and creation
// time. The creation time tells two accounts apart that held one id in turn, as
// a restored backup makes possible. The rest of the row is the owner's to change.
func (summary OperatorUserSummary) SameAccount(user User) bool {
	return summary.ID != 0 &&
		summary.ID == user.ID &&
		summary.Email == user.Email &&
		summary.Role == user.Role &&
		summary.CreatedAt.Equal(user.CreatedAt)
}
