package maxbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

func (c *Client) UpdateScreenContext(ctx context.Context, id int64, previous ScreenReference, text string, rows [][]Button, photo map[string]string) (ScreenReference, error) {
	if c == nil || c.Token == "" || id <= 0 {
		return previous, fmt.Errorf("invalid MAX screen destination")
	}
	attachments := make([]any, 0, 2)
	if len(photo) > 0 {
		attachments = append(attachments, map[string]any{"type": "image", "payload": photo})
	}
	if len(rows) > 0 {
		attachments = append(attachments, map[string]any{"type": "inline_keyboard", "payload": map[string]any{"buttons": rows}})
	}
	raw, _ := json.Marshal(map[string]any{"text": text, "attachments": attachments, "notify": false})
	call := func(method, endpoint string, output any) error {
		req, err := http.NewRequestWithContext(ctx, method, c.base()+endpoint, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", c.Token)
		req.Header.Set("Content-Type", "application/json")
		return c.doResult(req, output)
	}
	if previous.ID != "" && previous.Refresh {
		if err := call(http.MethodDelete, "/messages?message_id="+url.QueryEscape(previous.ID), nil); err != nil {
			var failure *apiError
			if !errors.As(err, &failure) || (failure.Code != "message.not.found" && failure.Status != 404) {
				return previous, err
			}
		}
		previous = ScreenReference{}
	}
	if previous.ID != "" {
		err := call(http.MethodPut, "/messages?message_id="+url.QueryEscape(previous.ID), nil)
		var failure *apiError
		if errors.As(err, &failure) && (failure.Code == "message.not.found" || failure.Status == 404) {
			previous = ScreenReference{}
		} else {
			previous.Photo = len(photo) > 0
			return previous, err
		}
	}
	var result Message
	if err := call(http.MethodPost, "/messages?user_id="+strconv.FormatInt(id, 10), &result); err != nil {
		return previous, err
	}
	if result.Body.Mid == "" {
		return previous, fmt.Errorf("MAX missing message ID")
	}
	return ScreenReference{ID: result.Body.Mid, Photo: len(photo) > 0}, nil
}

var _ ScreenMessenger = (*Client)(nil)
