package models

import "time"

// StaffGrant is keyed by messenger identity, independently of a dating profile.
// Revocation keeps the row with an empty role so audit references remain stable.
type StaffGrant struct {
	Channel    string `gorm:"size:16;primaryKey"`
	ExternalID int64  `gorm:"primaryKey"`
	Role       string `gorm:"size:16;not null"`
	UpdatedAt  time.Time
}

// StaffPolicyLock serializes role changes with privileged mutations.
type StaffPolicyLock struct {
	ID uint `gorm:"primaryKey"`
}

type StaffAudit struct {
	ID               uint   `gorm:"primaryKey"`
	ActorChannel     string `gorm:"size:16;not null"`
	ActorExternalID  int64  `gorm:"not null"`
	TargetChannel    string `gorm:"size:16;not null"`
	TargetExternalID int64  `gorm:"not null"`
	PreviousRole     string `gorm:"size:16;not null"`
	NewRole          string `gorm:"size:16;not null"`
	CreatedAt        time.Time
}
