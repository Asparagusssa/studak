package telegrambot

import (
	"context"
	"errors"
	"fmt"
	"studak/internal/bots/maxbot"
)

func (c *Client) EditGalleryContext(ctx context.Context, message maxbot.Message, rows [][]maxbot.Button, photo map[string]string) error {
	var chat, id int64
	if _, err := fmt.Sscanf(message.Body.Mid, "tg:%d:%d", &chat, &id); err != nil || chat <= 0 || id <= 0 {
		return errors.New("invalid Telegram gallery reference")
	}
	source := photo["token"]
	if source == "" {
		source = photo["url"]
	}
	return c.call(ctx, "editMessageMedia", map[string]any{"chat_id": chat, "message_id": id, "media": map[string]any{"type": "photo", "media": source, "caption": message.Body.Text}, "reply_markup": keyboard(rows)}, true)
}
