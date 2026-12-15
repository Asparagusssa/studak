package crud

import (
	"errors"
	"gorm.io/gorm"
	"studak/internal/models"
	"time"
)

// DeliverPendingMatch leases tasks in short transactions, sends outside the
// transaction, then acknowledges each recipient independently.
func DeliverPendingMatch(db *gorm.DB, a, b uint, send func(*models.User, *models.User) error) error {
	var actor models.User
	if err := db.First(&actor, a).Error; err != nil {
		return wrapNotFound(err)
	}
	for _, recipientID := range []uint{a, b} {
		job, err := claimNotification(db, actor.Platform(), "kind = ? AND recipient_id = ? AND peer_id = ?", "match", recipientID, func() uint {
			if recipientID == a {
				return b
			}
			return a
		}())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		recipient, peer, err := NotificationUsers(db, job)
		if errors.Is(err, ErrNotFound) {
			if err := DiscardNotification(db, job); err != nil {
				return err
			}
			continue
		}
		if err == nil {
			err = send(recipient, peer)
		}
		if err != nil {
			delay := time.Second
			permanent := false
			var policy interface {
				RetryAfter() time.Duration
				Permanent() bool
			}
			if errors.As(err, &policy) {
				delay = max(delay, policy.RetryAfter())
				permanent = policy.Permanent()
			}
			_ = RetryNotification(db, job, delay, permanent)
			return err
		}
		if err := AckNotification(db, job); err != nil {
			return err
		}
	}
	return nil
}
func PendingMatches(db *gorm.DB, channel string) ([]models.Like, error) {
	var rows []models.Like
	err := db.Table("likes").Select("likes.*").Joins("JOIN notifications ON notifications.recipient_id = likes.from_user_id AND notifications.peer_id = likes.to_user_id").Where("notifications.kind = ? AND notifications.channel = ? AND likes.is_mutual = ? AND likes.match_notified = ?", "match", channel, true, false).Order("likes.id").Scan(&rows).Error
	return rows, err
}
