package models

import "time"

// Operator action outcomes. A command that stopped before it changed anything
// is refused, one whose write was attempted and did not complete is failed.
const (
	OperatorActionOutcomeOK      = "ok"
	OperatorActionOutcomeRefused = "refused"
	OperatorActionOutcomeFailed  = "failed"
)

// OperatorAction is one row of the operator journal (migration 054): a
// state-changing CLI command, recorded in the database it changed so the server
// can report it at its next start.
//
// It holds no personal data and no value an operator typed. TargetUserID has no
// foreign key, so the row outlives the account it names. Flags is the list of
// option NAMES the command ran with (for example "--full"), never a value.
type OperatorAction struct {
	ID           uint       `gorm:"primaryKey"`
	OccurredAt   time.Time  `gorm:"column:occurred_at;not null"`
	Command      string     `gorm:"column:command;not null"`
	TargetUserID *uint      `gorm:"column:target_user_id"`
	Outcome      string     `gorm:"column:outcome;not null"`
	Flags        string     `gorm:"column:flags;not null"`
	ReportedAt   *time.Time `gorm:"column:reported_at"`
}

// TableName pins the table name the migration created.
func (OperatorAction) TableName() string {
	return "operator_actions"
}
