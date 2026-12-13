package models

import "time"

// Referral records one completed registration per messenger account, surviving
// removal and re-creation of an invitee's profile to prevent repeated credit.
type Referral struct {
	ID         uint   `gorm:"primaryKey"`
	Channel    string `gorm:"size:16;not null;uniqueIndex:idx_referral_account,priority:1"`
	ExternalID int64  `gorm:"not null;uniqueIndex:idx_referral_account,priority:2" json:"-"`
	ReferrerID *uint  `gorm:"index"`
	Referrer   *User  `gorm:"foreignKey:ReferrerID;constraint:OnDelete:SET NULL"`
	InviteeID  *uint  `gorm:"index"`
	Invitee    *User  `gorm:"foreignKey:InviteeID;constraint:OnDelete:SET NULL"`
	CreatedAt  time.Time
}
