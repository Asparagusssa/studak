package crud

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"studak/internal/models"
)

// AssessmentCandidate revalidates a saved card against current filters and moderation.
func AssessmentCandidate(db *gorm.DB, owner, peer uint, inbox, excludeAnswered bool) (*models.User, error) {
	if err := requireDatingStarted(db); err != nil {
		return nil, err
	}
	viewer, err := profileViewer(db, owner)
	if err != nil {
		return nil, err
	}
	if viewer.Paused {
		return nil, ErrProfilePaused
	}
	var q *gorm.DB
	if inbox {
		q = incomingCandidates(db, viewer, excludeAnswered)
	} else {
		q, err = feedCandidates(db, viewer, excludeAnswered)
		if err != nil {
			return nil, err
		}
	}
	var user models.User
	result := q.Preload("MyUniversity").Where("users.id = ?", peer).Limit(1).Find(&user)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrNoProfiles
	}
	return &user, nil
}

func incomingCandidates(db *gorm.DB, viewer *models.User, excludeAnswered bool) *gorm.DB {
	q := eligibleProfiles(excludeRecentMatches(excludeBlocked(db.Model(&models.User{}), viewer.ID), viewer.ID), viewer).
		Where("users.id <> ? AND users.paused = ?", viewer.ID, false).
		Joins("JOIN likes AS incoming ON incoming.from_user_id = users.id").
		Where("incoming.to_user_id = ? AND incoming.is_like = ? AND incoming.is_mutual = ?", viewer.ID, true, false)
	if excludeAnswered {
		q = q.Where("users.id NOT IN (?)", excludedReactions(db, viewer.ID))
	}
	return q
}

func IncomingLikeCount(db *gorm.DB, owner uint) (int64, error) {
	viewer, err := profileViewer(db, owner)
	if err != nil {
		return 0, err
	}
	var n int64
	err = incomingCandidates(db, viewer, true).Count(&n).Error
	return n, err
}

// UndoSkip removes only the exact last skip belonging to this authenticated session.
// Like and match rows are never deleted by undo.
func UndoSkip(db *gorm.DB, owner, sessionID uint, token, messageData string) (*models.BotSession, error) {
	var saved models.BotSession
	err := db.Transaction(func(tx *gorm.DB) error {
		if token == "" {
			return ErrNotFound
		}
		// Read IDs first, then use the same user-pair -> session lock order as reactions.
		if err := tx.Where("id = ? AND user_id = ? AND undo_token = ?", sessionID, owner, token).First(&saved).Error; err != nil {
			return wrapNotFound(err)
		}
		if saved.UndoReactionID == nil {
			return ErrNotFound
		}
		var reaction models.Like
		if err := tx.Where("id = ? AND from_user_id = ? AND is_like = ? AND is_mutual = ?", *saved.UndoReactionID, owner, false, false).First(&reaction).Error; err != nil {
			return wrapNotFound(err)
		}
		if _, err := lockUserPair(tx, owner, reaction.ToUserID); err != nil {
			return err
		}
		var locked models.BotSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND undo_token = ? AND undo_reaction_id = ?", sessionID, owner, token, reaction.ID).First(&locked).Error; err != nil {
			return wrapNotFound(err)
		}
		if !reaction.UpdatedAt.After(tx.NowFunc().Add(-SkippedProfileCooldown)) {
			return ErrNotFound
		}
		if _, err := AssessmentCandidate(tx, owner, reaction.ToUserID, locked.UndoInbox, false); err != nil {
			return err
		}
		deleted := tx.Where("id = ? AND from_user_id = ? AND is_like = ? AND is_mutual = ? AND updated_at = ?", reaction.ID, owner, false, false, reaction.UpdatedAt).Delete(&models.Like{})
		if deleted.Error != nil {
			return deleted.Error
		}
		if deleted.RowsAffected != 1 {
			return ErrNotFound
		}
		if messageData != "" {
			if err := EnqueueNotification(tx, models.Notification{Key: UndoNotificationKey(locked.Channel, owner, token), Channel: locked.Channel, Kind: "buttons", RecipientID: owner, Data: messageData}); err != nil {
				return err
			}
		}
		saved = locked
		saved.FeedPeerID = &reaction.ToUserID
		saved.FeedInbox = saved.UndoInbox
		saved.FeedMessage = ""
		saved.UndoReactionID = nil
		saved.UndoToken = ""
		saved.UndoInbox = false
		saved.UndoMessage = ""
		return tx.Model(&saved).Select("feed_peer_id", "feed_inbox", "feed_message", "undo_reaction_id", "undo_token", "undo_inbox", "undo_message").Updates(&saved).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return &saved, err
}

func UndoNotificationKey(channel string, owner uint, token string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("undo:%s:%d:%s", channel, owner, token)))
	return fmt.Sprintf("undo_buttons:%x", sum[:])
}
