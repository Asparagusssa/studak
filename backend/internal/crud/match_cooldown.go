package crud

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"studak/internal/models"
)

const matchedProfileCooldown = 14 * 24 * time.Hour

func saveMatchCooldown(tx *gorm.DB, a, b uint) error {
	pair := models.MatchCooldown{FirstUserID: min(a, b), SecondUserID: max(a, b), ExpiresAt: tx.NowFunc().Add(matchedProfileCooldown)}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "first_user_id"}, {Name: "second_user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"expires_at"}),
	}).Create(&pair).Error
}

func matchCoolingDown(db *gorm.DB, a, b uint) (bool, error) {
	var count int64
	err := db.Model(&models.MatchCooldown{}).
		Where("first_user_id = ? AND second_user_id = ? AND expires_at > ?", min(a, b), max(a, b), db.NowFunc()).
		Count(&count).Error
	return count > 0, err
}

func excludeRecentMatches(db *gorm.DB, viewer uint) *gorm.DB {
	return db.Where(`NOT EXISTS (
		SELECT 1 FROM match_cooldowns AS matched
		WHERE matched.expires_at > ? AND (
			(matched.first_user_id = ? AND matched.second_user_id = users.id) OR
			(matched.second_user_id = ? AND matched.first_user_id = users.id)
		)
	)`, db.NowFunc(), viewer, viewer)
}

func PurgeExpiredMatchCooldowns(db *gorm.DB) error {
	return db.Where("expires_at <= ?", db.NowFunc()).Delete(&models.MatchCooldown{}).Error
}
