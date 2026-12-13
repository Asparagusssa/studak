package maxbot

import (
	"context"
	"encoding/json"
	"fmt"
	"gorm.io/gorm/clause"
	"studak/internal/models"
)

// ScreenReference contains only messages owned by navigation, never feed/history IDs.
type ScreenReference struct {
	ID      string `json:"id"`
	Refresh bool   `json:"-"`
	Photo   bool   `json:"photo,omitempty"`
	ExtraID string `json:"extra_id,omitempty"`
}
type ScreenMessenger interface {
	UpdateScreenContext(context.Context, int64, ScreenReference, string, [][]Button, map[string]string) (ScreenReference, error)
}

func (b *Bot) sendScreen(id int64, text string, rows [][]Button, photo map[string]string) error {
	editor, ok := b.transport().(ScreenMessenger)
	if !ok {
		if len(photo) > 0 {
			return b.transport().SendPhotoContext(b.context(), id, text, rows, photo)
		}
		return b.sendHistory(id, text, rows)
	}
	var stored models.BotScreen
	err := b.DB.Where("channel = ? AND external_id = ?", b.channel(), id).Limit(1).Find(&stored).Error
	if err != nil {
		return err
	}
	var previous ScreenReference
	if stored.Reference != "" {
		if err := json.Unmarshal([]byte(stored.Reference), &previous); err != nil {
			return err
		}
	}
	// Reopening navigation from a historical card or a command brings the sole
	// menu back to the bottom. Internal navigation edits the same message.
	previous.Refresh = b.screenReanchor
	if b.callbackMessage != nil && b.callbackMessage.Body.Mid != "" && previous.ID != "" {
		main, extra := previous.ID, previous.ExtraID
		if b.channel() == "telegram" {
			main = fmt.Sprintf("tg:%d:%s", id, main)
			extra = fmt.Sprintf("tg:%d:%s", id, extra)
		}
		clicked := b.callbackMessage.Body.Mid
		if clicked != main && clicked != extra {
			previous.Refresh = true
		}
	}
	reference, err := editor.UpdateScreenContext(b.context(), id, previous, text, rows, photo)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(reference)
	if err != nil {
		return err
	}
	stored = models.BotScreen{Channel: b.channel(), ExternalID: id, Reference: string(raw)}
	return b.DB.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "channel"}, {Name: "external_id"}}, DoUpdates: clause.AssignmentColumns([]string{"reference"})}).Create(&stored).Error
}
func (b *Bot) sendHistory(id int64, text string, rows [][]Button) error {
	return b.transport().SendContext(b.context(), id, text, rows)
}
