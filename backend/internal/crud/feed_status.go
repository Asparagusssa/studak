package crud

import (
	"errors"
	"gorm.io/gorm"
	"studak/internal/models"
	"time"
)

type FeedStatus struct {
	Matching     int64
	NextSkipEnds *time.Time
}

// GetFeedStatus diagnoses only a currently empty feed, using the same filters.
func GetFeedStatus(db *gorm.DB, userID uint) (FeedStatus, error) {
	var status FeedStatus
	me, err := profileViewer(db, userID)
	if err != nil {
		return status, err
	}
	query, err := feedCandidates(db, me, false)
	if errors.Is(err, ErrNoProfiles) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	if err := query.Session(&gorm.Session{}).Count(&status.Matching).Error; err != nil {
		return status, err
	}
	if status.Matching == 0 {
		return status, nil
	}
	ids := query.Session(&gorm.Session{}).Select("users.id")
	var skip models.Like
	err = db.Where("from_user_id = ? AND is_like = ? AND updated_at > ? AND to_user_id IN (?)", userID, false, db.NowFunc().Add(-SkippedProfileCooldown), ids).Order("updated_at, id").Take(&skip).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	until := skip.UpdatedAt.Add(SkippedProfileCooldown)
	status.NextSkipEnds = &until
	return status, nil
}
