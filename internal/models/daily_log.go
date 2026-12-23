package models

import (
	"time"

	"gorm.io/gorm"
)

const (
	FlowNone     = "none"
	FlowSpotting = "spotting"
	FlowLight    = "light"
	FlowMedium   = "medium"
	FlowHeavy    = "heavy"

	SexActivityNone        = "none"
	SexActivityProtected   = "protected"
	SexActivityUnprotected = "unprotected"

	CervicalMucusNone     = "none"
	CervicalMucusDry      = "dry"
	CervicalMucusMoist    = "moist"
	CervicalMucusCreamy   = "creamy"
	CervicalMucusEggWhite = "eggwhite"

	// Cervical mucus as two observations (051); cervical_mucus is derived from
	// the pair on every write. "none" is nothing felt / nothing seen.
	MucusSensationNone  = "none"
	MucusSensationDry   = "dry"
	MucusSensationMoist = "moist"
	MucusSensationWet   = "wet"

	MucusAppearanceNone     = "none"
	MucusAppearanceCreamy   = "creamy"
	MucusAppearanceStretchy = "stretchy"

	PregnancyTestNone     = "none"
	PregnancyTestNegative = "negative"
	PregnancyTestPositive = "positive"

	LHTestNone     = "none"
	LHTestNegative = "negative"
	LHTestPositive = "positive"

	// BBT measurement sites (050). The empty site means "not recorded".
	BBTSiteNone     = ""
	BBTSiteOral     = "oral"
	BBTSiteVaginal  = "vaginal"
	BBTSiteRectal   = "rectal"
	BBTSiteAxillary = "axillary"
)

type DailyLog struct {
	ID              uint      `gorm:"primaryKey"`
	UserID          uint      `gorm:"not null;uniqueIndex:uidx_user_date"`
	Date            time.Time `gorm:"type:date;not null;uniqueIndex:uidx_user_date"`
	IsPeriod        bool      `gorm:"not null;default:false"`
	CycleStart      bool      `gorm:"column:cycle_start;not null;default:false"`
	IsUncertain     bool      `gorm:"column:is_uncertain;not null;default:false"`
	Flow            string    `gorm:"not null;default:none"`
	Mood            int       `gorm:"not null;default:0"`
	SexActivity     string    `gorm:"column:sex_activity;not null;default:none"`
	BBT             *float64  `gorm:"column:bbt"`
	BBTExcluded     bool      `gorm:"column:bbt_excluded;not null;default:false"`    // owner leaves the reading out of shift detection (049); false without a reading
	BBTTimeMinutes  *int      `gorm:"column:bbt_time_minutes"`                       // local minute of day 0..1439 the reading was taken (050); nil when not recorded
	BBTSite         string    `gorm:"column:bbt_site;not null;default:''"`           // one of the BBTSite* values (050); "" when not recorded
	NewThermometer  bool      `gorm:"column:new_thermometer;not null;default:false"` // first reading on a new thermometer (050); false without a reading
	CervicalMucus   string    `gorm:"column:cervical_mucus;not null;default:none"`   // derived from the pair below (051)
	MucusSensation  string    `gorm:"column:mucus_sensation;not null;default:none"`  // one of the MucusSensation* values (051)
	MucusAppearance string    `gorm:"column:mucus_appearance;not null;default:none"` // one of the MucusAppearance* values (051)
	PregnancyTest   string    `gorm:"column:pregnancy_test;not null;default:none"`
	LHTest          string    `gorm:"column:lh_test;not null;default:none"`
	CycleFactorKeys []string  `gorm:"column:cycle_factor_keys;serializer:json"`
	SymptomIDs      []uint    `gorm:"serializer:json"`
	Notes           string
	// AutoFilled is the period auto-fill's provenance mark (WEB-282): true on a
	// day a fill wrote, false once the owner writes the day or import creates
	// it, nil on rows that predate migration 042. Never exported.
	AutoFilled *bool `gorm:"column:auto_filled"`
	CreatedAt  time.Time
	UpdatedAt  time.Time

	// HasSpottingSymptom is read-time context, never persisted: the owner's
	// built-in "Spotting" symptom is among SymptomIDs. A symptom is a per-owner
	// catalog row, so only the repository that loads the day can resolve it; the
	// cycle-boundary rule reads the flag to tell a spotting-only day from a
	// bleeding day without a catalog lookup of its own.
	HasSpottingSymptom bool `gorm:"-"`

	// NoteLeftOut is read-time context, never persisted: the day has a note, and
	// the history read that loaded it left the text out, so Notes is empty. Such
	// a value is for reading only; DailyLogRepository.Save refuses it.
	NoteLeftOut bool `gorm:"-"`
}

// MaxStoredDaysPerOwner bounds the days one account stores: about 54 years of
// daily entries. Pages read an account's whole history at once, so without a
// bound one account could take the server's memory.
const MaxStoredDaysPerOwner = 20000

func (logEntry *DailyLog) BeforeSave(*gorm.DB) error {
	if logEntry.CycleFactorKeys == nil {
		logEntry.CycleFactorKeys = []string{}
	}
	if !logEntry.Date.IsZero() {
		year, month, day := logEntry.Date.Date()
		logEntry.Date = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	return nil
}
