package maxbot

import (
	"fmt"
	"path/filepath"
	"studak/internal/models"
	"testing"
	"time"
)

func TestCleanupWebhookEventsKeepsCurrentReceipts(t *testing.T) {
	db, err := testDB(filepath.Join(t.TempDir(), "cleanup.db"))
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	events := make([]models.MaxWebhookEvent, 0, 1010)
	for i := range 1005 {
		events = append(events, models.MaxWebhookEvent{Key: fmt.Sprintf("old-%d", i), CreatedAt: old})
	}
	events = append(events, models.MaxWebhookEvent{Key: "current-card", CreatedAt: time.Now()})
	if err := db.CreateInBatches(events, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := CleanupWebhookEvents(db); err != nil {
		t.Fatal(err)
	}
	var retained []models.MaxWebhookEvent
	if err := db.Find(&retained).Error; err != nil {
		t.Fatal(err)
	}
	if len(retained) != 1 || retained[0].Key != "current-card" {
		t.Fatal("cleanup lost current receipt or left expired batches")
	}
}
