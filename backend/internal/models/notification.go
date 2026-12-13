package models

import "time"

// Notification is a temporary delivery task; successful tasks are deleted.
type Notification struct {
	ID          uint      `gorm:"primaryKey"`
	Key         string    `gorm:"size:128;uniqueIndex;not null"`
	Channel     string    `gorm:"size:16;not null;index:idx_notifications_ready,priority:1"`
	Kind        string    `gorm:"size:16;not null"`
	RecipientID uint      `gorm:"not null;index"`
	Recipient   *User     `gorm:"foreignKey:RecipientID;constraint:OnDelete:CASCADE"`
	ReactionID  *uint     `gorm:"index"`
	Reaction    *Like     `gorm:"foreignKey:ReactionID;constraint:OnDelete:CASCADE"`
	PeerID      *uint     `gorm:"index"`
	Peer        *User     `gorm:"foreignKey:PeerID;constraint:OnDelete:CASCADE"`
	Data        string    `gorm:"type:text;not null;default:''"`
	AvailableAt time.Time `gorm:"not null;index:idx_notifications_ready,priority:3"`
	LeaseUntil  *time.Time
	LeaseToken  string `gorm:"size:36;not null;default:''"`
	Attempts    int    `gorm:"not null;default:0"`
	Dead        bool   `gorm:"not null;default:false;index:idx_notifications_ready,priority:2"`
	LastError   string `gorm:"size:64;not null;default:''"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
