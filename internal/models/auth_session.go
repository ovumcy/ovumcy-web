package models

import "time"

// AuthSession is one row of the signed-in-devices registry (migration 055).
//
// SIDHash is the SHA-256 of the session id carried inside the sealed auth
// cookie, never the id itself. RevokedAt is a tombstone: a revoked session stays
// refused until its token expires, and a cookie issued before the table existed
// is registered on first sight, which a plain delete would undo.
type AuthSession struct {
	SIDHash        string     `gorm:"column:sid_hash;primaryKey"`
	UserID         uint       `gorm:"column:user_id;not null"`
	SessionVersion int        `gorm:"column:session_version;not null"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null"`
	LastSeenAt     time.Time  `gorm:"column:last_seen_at;not null"`
	ExpiresAt      time.Time  `gorm:"column:expires_at;not null"`
	Remembered     bool       `gorm:"column:remembered;not null"`
	RevokedAt      *time.Time `gorm:"column:revoked_at"`
}

func (AuthSession) TableName() string {
	return "auth_sessions"
}
