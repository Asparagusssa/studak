package models

// BotScreen stores navigation only; profile cards and match messages never enter it.
type BotScreen struct {
	Channel    string `gorm:"primaryKey;size:16"`
	ExternalID int64  `gorm:"primaryKey"`
	Reference  string `gorm:"type:text;not null"`
}
