package maxbot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

func (c *Client) EditGalleryContext(ctx context.Context, message Message, rows [][]Button, photo map[string]string) error {
	if message.Body.Mid == "" {
		return fmt.Errorf("missing MAX gallery reference")
	}
	attachments := []any{map[string]any{"type": "image", "payload": photo}}
	if len(rows) > 0 {
		attachments = append(attachments, map[string]any{"type": "inline_keyboard", "payload": map[string]any{"buttons": rows}})
	}
	raw, _ := json.Marshal(map[string]any{"text": message.Body.Text, "attachments": attachments, "notify": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.base()+"/messages?message_id="+url.QueryEscape(message.Body.Mid), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.Token)
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}
