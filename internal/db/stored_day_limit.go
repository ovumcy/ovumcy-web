package db

import (
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// requireRoomForDays refuses with models.ErrStoredDayLimit when adding more day
// rows would take userID past models.MaxStoredDaysPerOwner. It locks the owner
// row first, so inside a transaction two inserts of one account cannot both
// count the same free place: on PostgreSQL the read is SELECT … FOR UPDATE, and
// on SQLite the write transaction itself (BEGIN IMMEDIATE) keeps others out.
func requireRoomForDays(database *gorm.DB, userID uint, adding int) error {
	if userID == 0 {
		return ErrDailyLogOwnerRequired
	}
	var owners []models.User
	if err := database.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Select("id").Where("id = ?", userID).Find(&owners).Error; err != nil {
		return err
	}
	var stored int64
	if err := database.Model(&models.DailyLog{}).Where("user_id = ?", userID).Count(&stored).Error; err != nil {
		return err
	}
	if stored+int64(adding) > models.MaxStoredDaysPerOwner {
		return models.ErrStoredDayLimit
	}
	return nil
}

// createPeriodDayIfRoom inserts a day that Settings or onboarding derives from
// the owner's period start. At the day limit it writes nothing: the start
// itself is a users column and is saved either way.
func createPeriodDayIfRoom(tx *gorm.DB, entry *models.DailyLog) error {
	err := requireRoomForDays(tx, entry.UserID, 1)
	if errors.Is(err, models.ErrStoredDayLimit) {
		return nil
	}
	if err != nil {
		return err
	}
	return tx.Create(entry).Error
}
