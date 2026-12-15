package crud

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"studak/internal/models"
)

func EnqueueNotification(db *gorm.DB, job models.Notification) error {
	if job.AvailableAt.IsZero() {
		job.AvailableAt = db.NowFunc()
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&job).Error
}
func enqueueMutualNotifications(tx *gorm.DB, a, b uint, channel string) error {
	var pair []models.Like
	if err := tx.Where("((from_user_id = ? AND to_user_id = ?) OR (from_user_id = ? AND to_user_id = ?)) AND is_mutual = ? AND is_like = ?", a, b, b, a, true, true).Find(&pair).Error; err != nil {
		return err
	}
	for _, reaction := range pair {
		if reaction.MatchNotified {
			continue
		}
		peer := reaction.ToUserID
		if err := EnqueueNotification(tx, models.Notification{Key: fmt.Sprintf("match:%d", reaction.ID), Kind: "match", Channel: channel, RecipientID: reaction.FromUserID, PeerID: &peer, ReactionID: &reaction.ID}); err != nil {
			return err
		}
	}
	return nil
}
func claimNotification(db *gorm.DB, channel string, query string, args ...any) (*models.Notification, error) {
	var job models.Notification
	err := db.Transaction(func(tx *gorm.DB) error {
		now := tx.NowFunc()
		q := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("channel = ? AND dead = ? AND available_at <= ? AND (lease_until IS NULL OR lease_until < ?)", channel, false, now, now)
		if query != "" {
			q = q.Where(query, args...)
		}
		selected := q.Order("available_at, id").Limit(1).Find(&job)
		if selected.Error != nil {
			return selected.Error
		}
		if selected.RowsAffected == 0 {
			return ErrNotFound
		}
		until := now.Add(time.Minute)
		token := uuid.NewString()
		result := tx.Model(&models.Notification{}).Where("id = ? AND (lease_until IS NULL OR lease_until < ?)", job.ID, now).Updates(map[string]any{"lease_until": until, "lease_token": token, "attempts": gorm.Expr("attempts + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrNotFound
		}
		job.LeaseToken = token
		job.LeaseUntil = &until
		job.Attempts++
		return nil
	})
	return &job, err
}
func ClaimNextNotification(db *gorm.DB, channel string) (*models.Notification, error) {
	return claimNotification(db, channel, "")
}
func ClaimNotificationKey(db *gorm.DB, channel, key string) (*models.Notification, error) {
	return claimNotification(db, channel, "key = ?", key)
}

// NotificationUsers validates current moderation and mutuality immediately
// before delivery. No SQL transaction or row lock spans the network request.
func NotificationUsers(db *gorm.DB, job *models.Notification) (*models.User, *models.User, error) {
	var recipient models.User
	if err := db.First(&recipient, job.RecipientID).Error; err != nil {
		return nil, nil, wrapNotFound(err)
	}
	if recipient.Banned || recipient.Platform() != job.Channel {
		return nil, nil, ErrNotFound
	}
	if job.Kind == "buttons" {
		return &recipient, nil, nil
	}
	if err := requireDatingStarted(db); err != nil {
		return nil, nil, err
	}
	if job.Kind == "launch" {
		return &recipient, nil, nil
	}
	if job.PeerID == nil {
		return nil, nil, ErrNotFound
	}
	var peer models.User
	if err := db.First(&peer, *job.PeerID).Error; err != nil {
		return nil, nil, wrapNotFound(err)
	}
	if peer.Banned || peer.Platform() != recipient.Platform() || !StudentPoolPairAllowed(&recipient, &peer) {
		return nil, nil, ErrNotFound
	}
	blocked, err := IsPairBlocked(db, recipient.ID, peer.ID)
	if err != nil {
		return nil, nil, err
	}
	if blocked {
		return nil, nil, ErrNotFound
	}
	var count int64
	if job.Kind == "match" {
		if job.ReactionID == nil || !StudentPoolPairAllowed(&recipient, &peer) {
			return nil, nil, ErrNotFound
		}
		err = db.Model(&models.Like{}).Where("likes.id = ?", *job.ReactionID).Where("from_user_id = ? AND to_user_id = ? AND is_like = ? AND is_mutual = ? AND match_notified = ?", recipient.ID, peer.ID, true, true, false).Where("EXISTS (SELECT 1 FROM likes AS reverse_like WHERE reverse_like.from_user_id = ? AND reverse_like.to_user_id = ? AND reverse_like.is_like = ? AND reverse_like.is_mutual = ?)", peer.ID, recipient.ID, true, true).Count(&count).Error
	} else {
		if job.ReactionID == nil {
			return nil, nil, ErrNotFound
		}
		err = incomingCandidates(db, &recipient, true).Where("users.id = ? AND incoming.id = ?", peer.ID, *job.ReactionID).Count(&count).Error
	}
	if err != nil {
		return nil, nil, err
	}
	if count == 0 {
		return nil, nil, ErrNotFound
	}
	return &recipient, &peer, nil
}
func AckNotification(db *gorm.DB, job *models.Notification) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if job.Kind == "match" && job.PeerID != nil {
			if _, err := lockUserPair(tx, job.RecipientID, *job.PeerID); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		result := tx.Where("id = ? AND lease_token = ?", job.ID, job.LeaseToken).Delete(&models.Notification{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return nil
		}
		if job.Kind != "match" || job.PeerID == nil || job.ReactionID == nil {
			return nil
		}
		a, b := job.RecipientID, *job.PeerID
		updated := tx.Model(&models.Like{}).Where("id = ? AND from_user_id = ? AND to_user_id = ? AND is_like = ? AND is_mutual = ? AND match_notified = ?", *job.ReactionID, a, b, true, true, false).Update("match_notified", true)
		if updated.Error != nil || updated.RowsAffected == 0 {
			return updated.Error
		}
		var delivered int64
		pair := tx.Model(&models.Like{}).Where("((from_user_id = ? AND to_user_id = ?) OR (from_user_id = ? AND to_user_id = ?)) AND is_like = ? AND is_mutual = ?", a, b, b, a, true, true)
		if err := pair.Session(&gorm.Session{}).Where("match_notified = ?", true).Count(&delivered).Error; err != nil {
			return err
		}
		if delivered == 2 {
			if err := saveMatchCooldown(tx, a, b); err != nil {
				return err
			}
			if err := pair.Delete(&models.Like{}).Error; err != nil {
				return err
			}
			return tx.Where("kind = ? AND ((recipient_id = ? AND peer_id = ?) OR (recipient_id = ? AND peer_id = ?))", "match", a, b, b, a).Delete(&models.Notification{}).Error
		}
		return nil
	})
}
func DiscardNotification(db *gorm.DB, job *models.Notification) error {
	if job.Kind != "match" || job.PeerID == nil || job.ReactionID == nil {
		return db.Where("id = ? AND lease_token = ?", job.ID, job.LeaseToken).Delete(&models.Notification{}).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockUserPair(tx, job.RecipientID, *job.PeerID); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		result := tx.Where("id = ? AND lease_token = ?", job.ID, job.LeaseToken).Delete(&models.Notification{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return nil
		}
		var count int64
		if err := tx.Model(&models.Like{}).Where("id = ? AND is_mutual = ?", *job.ReactionID, true).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		a, b := job.RecipientID, *job.PeerID
		if err := tx.Where("is_mutual = ? AND ((from_user_id = ? AND to_user_id = ?) OR (from_user_id = ? AND to_user_id = ?))", true, a, b, b, a).Delete(&models.Like{}).Error; err != nil {
			return err
		}
		return deletePairNotifications(tx, a, b)
	})
}

func RetryNotification(db *gorm.DB, job *models.Notification, delay time.Duration, permanent bool) error {
	exponent := min(job.Attempts, 9)
	delay = max(delay, time.Duration(1<<exponent)*time.Second)
	return db.Model(&models.Notification{}).Where("id = ? AND lease_token = ?", job.ID, job.LeaseToken).Updates(map[string]any{"available_at": db.NowFunc().Add(delay), "lease_until": nil, "lease_token": "", "dead": permanent, "last_error": "delivery_failed"}).Error
}
func ReviveNotifications(db *gorm.DB, userID uint) error {
	return db.Model(&models.Notification{}).Where("recipient_id = ? AND dead = ?", userID, true).Updates(map[string]any{"dead": false, "attempts": 0, "available_at": db.NowFunc(), "lease_until": nil, "lease_token": ""}).Error
}
func deletePairNotifications(tx *gorm.DB, a, b uint) error {
	return tx.Where("peer_id IS NOT NULL AND ((recipient_id = ? AND peer_id = ?) OR (recipient_id = ? AND peer_id = ?))", a, b, b, a).Delete(&models.Notification{}).Error
}

// ReactToCard atomically consumes a card receipt together with its reaction.
// Receipts contain only a hash of a message reference, not a match history.
func ReactToCard(db *gorm.DB, from, to uint, like, inbox bool, receipt, data string) (*LikeResult, error) {
	if receipt == "" {
		return ReactOnce(db, from, to, like, inbox)
	}
	var result *LikeResult
	err := db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockUserPair(tx, from, to); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&models.MaxWebhookEvent{}).Where("key = ?", receipt).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrCardProcessed
		}
		var err error
		result, err = ReactOnce(tx, from, to, like, inbox)
		if err != nil {
			return err
		}
		if err := tx.Create(&models.MaxWebhookEvent{Key: receipt}).Error; err != nil {
			return err
		}
		var actor models.User
		if err := tx.First(&actor, from).Error; err != nil {
			return err
		}
		peer := to
		return EnqueueNotification(tx, models.Notification{Key: "buttons:" + receipt, Kind: "buttons", Channel: actor.Platform(), RecipientID: from, PeerID: &peer, Data: data})
	})
	return result, err
}

// CleanupDeadNotifications bounds retention of tasks for unreachable accounts.
func CleanupDeadNotifications(db *gorm.DB) error {
	cutoff := db.NowFunc().Add(-7 * 24 * time.Hour)
	for {
		var jobs []models.Notification
		if err := db.Where("dead = ? AND updated_at < ?", true, cutoff).Order("updated_at, id").Limit(1000).Find(&jobs).Error; err != nil {
			return err
		}
		if len(jobs) == 0 {
			return nil
		}
		for _, job := range jobs {
			if err := db.Transaction(func(tx *gorm.DB) error {
				if job.Kind == "match" && job.PeerID != nil {
					if _, err := lockUserPair(tx, job.RecipientID, *job.PeerID); err != nil && !errors.Is(err, ErrNotFound) {
						return err
					}
				}
				var current models.Notification
				err := tx.Where("id = ? AND dead = ? AND updated_at < ?", job.ID, true, cutoff).Take(&current).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				if job.Kind == "match" && job.PeerID != nil {
					a, b := job.RecipientID, *job.PeerID
					if err := tx.Where("is_mutual = ? AND ((from_user_id = ? AND to_user_id = ?) OR (from_user_id = ? AND to_user_id = ?))", true, a, b, b, a).Delete(&models.Like{}).Error; err != nil {
						return err
					}
					return deletePairNotifications(tx, a, b)
				}
				return tx.Delete(&current).Error
			}); err != nil {
				return err
			}
		}
		if len(jobs) < 1000 {
			return nil
		}
	}
}
