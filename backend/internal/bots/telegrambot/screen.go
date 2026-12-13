package telegrambot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"studak/internal/bots/maxbot"
)

func screenMessageID(mid string) int64 {
	id, _ := strconv.ParseInt(mid, 10, 64)
	return id
}

func (c *Client) screenCall(ctx context.Context, method string, body map[string]any, photo bool) (string, error) {
	var response struct {
		ID int64 `json:"message_id"`
	}
	if err := c.callResult(ctx, method, body, photo, &response); err != nil {
		return "", err
	}
	if response.ID <= 0 {
		return "", errors.New("Telegram missing message ID")
	}
	return strconv.FormatInt(response.ID, 10), nil
}
func (c *Client) removeScreenMessage(ctx context.Context, id int64, mid string) error {
	if mid == "" {
		return nil
	}
	err := c.call(ctx, "deleteMessage", map[string]any{"chat_id": id, "message_id": screenMessageID(mid)}, false)
	var failure *apiError
	if errors.As(err, &failure) && failure.Missing {
		return nil
	}
	return err
}

// releaseScreenMessage retires old controls when Telegram's deletion deadline passed.
func (c *Client) releaseScreenMessage(ctx context.Context, id int64, mid string, photo bool) error {
	err := c.removeScreenMessage(ctx, id, mid)
	var failure *apiError
	if !errors.As(err, &failure) || !failure.DeleteDenied {
		return err
	}
	body := map[string]any{"chat_id": id, "message_id": screenMessageID(mid), "reply_markup": keyboard(nil)}
	method := "editMessageText"
	if photo {
		method = "editMessageCaption"
		body["caption"] = "Меню перенесено ниже ↓"
	} else {
		body["text"] = "Меню перенесено ниже ↓"
	}
	return c.call(ctx, method, body, false)
}

func (c *Client) UpdateScreenContext(ctx context.Context, id int64, previous maxbot.ScreenReference, text string, rows [][]maxbot.Button, photo map[string]string) (maxbot.ScreenReference, error) {
	source := photo["token"]
	if source == "" {
		source = photo["url"]
	}
	hasPhoto := source != ""
	// Telegram counts UTF-16 units; a long profile keeps both its photo and full text.
	long := hasPhoto && len(utf16.Encode([]rune(text))) > 1024
	caption := text
	if long {
		caption = ""
	}
	markup := keyboard(rows)
	if previous.ID != "" && ((previous.Photo && !hasPhoto) || (previous.ExtraID != "") != long || previous.Refresh) {
		if err := c.releaseScreenMessage(ctx, id, previous.ExtraID, false); err != nil {
			return previous, err
		}
		if err := c.releaseScreenMessage(ctx, id, previous.ID, previous.Photo); err != nil {
			return previous, err
		}
		previous = maxbot.ScreenReference{}
	}
	current := previous
	if current.ID != "" {
		body := map[string]any{"chat_id": id, "message_id": screenMessageID(current.ID), "reply_markup": markup}
		method := "editMessageText"
		if hasPhoto {
			method = "editMessageMedia"
			body["media"] = map[string]any{"type": "photo", "media": source, "caption": caption}
			if long {
				body["reply_markup"] = keyboard(maxbot.GalleryRows(rows))
			}
		} else {
			body["text"] = text
		}
		err := c.call(ctx, method, body, hasPhoto)
		var failure *apiError
		if errors.As(err, &failure) && failure.Missing {
			if err := c.releaseScreenMessage(ctx, id, current.ExtraID, false); err != nil {
				return current, err
			}
			current = maxbot.ScreenReference{}
		} else if err != nil {
			return current, err
		} else {
			current.Photo = hasPhoto
		}
	}
	if current.ID == "" {
		body := map[string]any{"chat_id": id, "text": text, "reply_markup": markup}
		method := "sendMessage"
		if hasPhoto {
			method = "sendPhoto"
			delete(body, "text")
			body["photo"] = source
			body["caption"] = caption
			if long {
				body["reply_markup"] = keyboard(maxbot.GalleryRows(rows))
			}
		}
		mid, err := c.screenCall(ctx, method, body, hasPhoto)
		if err != nil {
			return current, err
		}
		current = maxbot.ScreenReference{ID: mid, Photo: hasPhoto}
	}
	if long {
		body := map[string]any{"chat_id": id, "text": text, "reply_markup": keyboard(withoutGalleryRows(rows))}
		if current.ExtraID != "" {
			body["message_id"] = screenMessageID(current.ExtraID)
			err := c.call(ctx, "editMessageText", body, false)
			var failure *apiError
			if errors.As(err, &failure) && failure.Missing {
				current.ExtraID = ""
			} else if err != nil {
				return current, err
			}
		}
		if current.ExtraID == "" {
			delete(body, "message_id")
			mid, err := c.screenCall(ctx, "sendMessage", body, false)
			if err != nil {
				// Keep navigation retryable without leaving a photo orphan behind.
				_ = c.removeScreenMessage(ctx, id, current.ID)
				return maxbot.ScreenReference{}, err
			}
			current.ExtraID = mid
		}
	}
	return current, nil
}

func (c *Client) MarkCardContext(ctx context.Context, message maxbot.Message, rows [][]maxbot.Button, verdict string) error {
	var chat, id int64
	if _, err := fmt.Sscanf(message.Body.Mid, "tg:%d:%d", &chat, &id); err != nil || chat <= 0 || id <= 0 {
		return errors.New("invalid Telegram message reference")
	}
	if strings.TrimSpace(message.Body.Text) == "" {
		return c.EditButtonsContext(ctx, message, append([][]maxbot.Button{{maxbot.CallbackButton(verdict, "rated:done")}}, rows...))
	}
	text := message.Body.Text + "\n\nТвоя оценка: " + verdict
	body := map[string]any{"chat_id": chat, "message_id": id, "reply_markup": keyboard(rows)}
	method := "editMessageText"
	if maxbot.MessageHasPhoto(message) {
		method = "editMessageCaption"
		// Keep the entire original caption when the annotation would exceed its limit.
		if len(utf16.Encode([]rune(text))) > 1024 {
			return c.EditButtonsContext(ctx, message, append([][]maxbot.Button{{maxbot.CallbackButton(verdict, "rated:done")}}, rows...))
		}
		body["caption"] = text
	} else {
		body["text"] = text
	}
	return c.call(ctx, method, body, false)
}

var _ maxbot.ScreenMessenger = (*Client)(nil)

func withoutGalleryRows(rows [][]maxbot.Button) [][]maxbot.Button {
	out := [][]maxbot.Button{}
	for _, row := range rows {
		gallery := false
		for _, b := range row {
			if strings.HasPrefix(b.Payload, "gallery:") {
				gallery = true
			}
		}
		if !gallery {
			out = append(out, row)
		}
	}
	return out
}
