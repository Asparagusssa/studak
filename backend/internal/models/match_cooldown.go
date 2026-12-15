package models

import "time"

type MatchCooldown struct {
	FirstUserID  uint      `gorm:"primaryKey;autoIncrement:false" json:"-"`
	SecondUserID uint      `gorm:"primaryKey;autoIncrement:false;index;check:chk_match_cooldowns_pair,first_user_id < second_user_id" json:"-"`
	ExpiresAt    time.Time `gorm:"not null;index" json:"-"`
	FirstUser    *User     `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	SecondUser   *User     `gorm:"constraint:OnDelete:CASCADE" json:"-"`
}
