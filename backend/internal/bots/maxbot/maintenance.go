package maxbot

import (
	"context"
	"gorm.io/gorm"
	"studak/internal/crud"
	"studak/internal/logx"
	"studak/internal/models"
	"time"
)

// CleanupWebhookEvents deletes bounded batches rather than scanning old events
// during every message. Hashed processed-card receipts use the same retention.
func CleanupWebhookEvents(db *gorm.DB) error {
	for {
		var keys []string
		if err := db.Model(&models.MaxWebhookEvent{}).Where("created_at < ?", time.Now().Add(-7*24*time.Hour)).Order("created_at").Limit(1000).Pluck("key", &keys).Error; err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}
		if err := db.Where("key IN ?", keys).Delete(&models.MaxWebhookEvent{}).Error; err != nil {
			return err
		}
		if len(keys) < 1000 {
			return nil
		}
	}
}
func RunMaintenance(ctx context.Context, db *gorm.DB) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := CleanupWebhookEvents(db.WithContext(work))
		if err == nil {
			err = crud.CleanupDeadNotifications(db.WithContext(work))
		}
		if cleanupErr := crud.PurgeExpiredMatchCooldowns(db.WithContext(work)); cleanupErr != nil && ctx.Err() == nil {
			logx.Error("expired match cooldown cleanup", cleanupErr)
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			logx.Error("webhook cleanup failed", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
