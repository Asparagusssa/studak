package models

import "time"

// Report is visible only to administrators of its messenger.
type Report struct {
	ID         uint   `gorm:"primaryKey"`
	Channel    string `gorm:"size:16;not null;index:idx_reports_queue,priority:1"`
	ReporterID *uint  `gorm:"uniqueIndex:idx_reports_open_pair,priority:1,where:status = 'open'"`
	Reporter   *User  `gorm:"foreignKey:ReporterID;constraint:OnDelete:SET NULL"`
	TargetID   *uint  `gorm:"uniqueIndex:idx_reports_open_pair,priority:2,where:status = 'open'"`
	Target     *User  `gorm:"foreignKey:TargetID;constraint:OnDelete:SET NULL"`
	Reason     string `gorm:"size:32;not null"`
	Details    string `gorm:"size:1000;not null;default:''"`
	Status     string `gorm:"size:16;not null;default:open;index:idx_reports_queue,priority:2"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}
