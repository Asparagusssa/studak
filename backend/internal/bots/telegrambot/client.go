package telegrambot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"studak/internal/bots/maxbot"
	"studak/internal/bots/outbound"
)

type Client struct {
	Token   string
	BaseURL string
	HTTP    *http.Client
}

func NewClient(token string) *Client {
	return &Client{
		Token: strings.TrimSpace(token), BaseURL: "https://api.telegram.org",
		HTTP: &http.Client{Transport: &outbound.Transport{Host: "api.telegram.org", PerChat: time.Second}, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

type button struct {
	Text  string `json:"text"`
	Data  string `json:"callback_data,omitempty"`
	URL   string `json:"url,omitempty"`
	Style string `json:"style"`
}

func buttonStyle(payload string) string {
	kind, action, _ := strings.Cut(payload, ":")
	switch kind {
	case "like", "like_back", "pref_done", "publish", "contact_confirm":
		return "success"
	case "interest", "photos":
		if action == "done" {
			return "success"
		}
	case "name":
		if action == "use" {
			return "success"
		}
	case "wizard":
		if action == "keep_photo" {
			return "success"
		}
	case "block", "more":
		return "danger"
	case "privacy":
		action, _, _ = strings.Cut(action, ":")
		switch action {
		case "delete", "confirm_delete", "block":
			return "danger"
		case "resume", "unblock":
			return "success"
		}
	}
	return "primary"
}

func keyboard(rows [][]maxbot.Button) map[string]any {
	result := make([][]button, 0, len(rows))
	for _, row := range rows {
		buttons := make([]button, 0, len(row))
		for _, b := range row {
			buttons = append(buttons, button{Text: b.Text, Data: b.Payload, URL: b.URL, Style: buttonStyle(b.Payload)})
		}
		result = append(result, buttons)
	}
	return map[string]any{"inline_keyboard": result}
}

func (c *Client) SendContext(ctx context.Context, id int64, text string, rows [][]maxbot.Button) error {
	body := map[string]any{"chat_id": id, "text": text}
	if len(rows) > 0 {
		body["reply_markup"] = keyboard(rows)
	}
	return c.call(ctx, "sendMessage", body, false)
}

func (c *Client) SendPhotoContext(ctx context.Context, id int64, text string, rows [][]maxbot.Button, photo map[string]string) error {
	source := photo["token"]
	if source == "" {
		source = photo["url"]
	}
	if source == "" {
		return c.SendContext(ctx, id, text, rows)
	}
	body := map[string]any{"chat_id": id, "photo": source}
	if len(rows) > 0 {
		body["reply_markup"] = keyboard(rows)
	}
	// Telegram captions are limited to 1024 characters, message text to 4096.
	// Keep a long description intact as a second message with the same actions.
	long := utf8.RuneCountInString(text) > 1024
	if !long {
		body["caption"] = text
	} else {
		delete(body, "reply_markup")
	}
	if err := c.call(ctx, "sendPhoto", body, true); err != nil {
		return err
	}
	if long {
		return c.SendContext(ctx, id, text, rows)
	}
	return nil
}

func (c *Client) AnswerCallbackContext(ctx context.Context, id, text string) error {
	if id == "" {
		return nil
	}
	return c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text}, false)
}

type apiError struct {
	Method       string
	Status       int
	Photo        bool
	Delay        time.Duration
	Missing      bool
	DeleteDenied bool
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Telegram API %s: HTTP/API %d", e.Method, e.Status)
}
func (e *apiError) RetryAfter() time.Duration { return e.Delay }
func (e *apiError) Permanent() bool {
	return e.Status == 400 || e.Status == 401 || e.Status == 403 || e.Status == 404
}
func (e *apiError) PhotoUnavailable() bool { return e.Photo && e.Status == http.StatusBadRequest }

func (c *Client) call(ctx context.Context, method string, body any, photo bool) error {
	return c.callResult(ctx, method, body, photo, nil)
}
func (c *Client) callResult(ctx context.Context, method string, body any, photo bool, output any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if c == nil || c.Token == "" {
		return errors.New("Telegram token is empty")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/bot"+c.Token+"/"+method, bytes.NewReader(raw))
		if err != nil {
			return errors.New("Telegram request configuration error")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return errors.New("Telegram connection failed")
		}
		var result struct {
			OK          bool            `json:"ok"`
			Code        int             `json:"error_code"`
			Description string          `json:"description"`
			Result      json.RawMessage `json:"result"`
			Parameters  struct {
				RetryAfter int `json:"retry_after"`
			} `json:"parameters"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result)
		_ = resp.Body.Close()
		if err != nil && resp.StatusCode < 300 {
			return errors.New("Telegram invalid JSON response")
		}
		if resp.StatusCode < 300 && result.OK {
			if output != nil {
				return json.Unmarshal(result.Result, output)
			}
			return nil
		}
		code := resp.StatusCode
		if result.Code != 0 {
			code = result.Code
		}
		if strings.HasPrefix(method, "editMessage") && code == 400 && strings.Contains(strings.ToLower(result.Description), "message is not modified") {
			return nil
		}
		delay := outbound.RetryDelay(resp.Header.Get("Retry-After"), result.Parameters.RetryAfter)
		if code == 429 && delay <= 0 {
			delay = time.Second
		}
		if code == 429 && outbound.RetrySoon(ctx, delay, attempt) {
			continue
		}
		return &apiError{Method: method, Status: code, Photo: photo, Delay: delay, DeleteDenied: code == 400 && strings.Contains(result.Description, "message can't be deleted"), Missing: code == 400 && (strings.Contains(result.Description, "message to edit not found") || strings.Contains(result.Description, "message can't be edited") || strings.Contains(result.Description, "message to delete not found"))}
	}
}

// EditButtonsContext changes controls without replacing the photo or caption.
func (c *Client) EditButtonsContext(ctx context.Context, message maxbot.Message, rows [][]maxbot.Button) error {
	var chat, id int64
	if _, err := fmt.Sscanf(message.Body.Mid, "tg:%d:%d", &chat, &id); err != nil || chat <= 0 || id <= 0 {
		return errors.New("invalid Telegram message reference")
	}
	return c.call(ctx, "editMessageReplyMarkup", map[string]any{"chat_id": chat, "message_id": id, "reply_markup": keyboard(rows)}, false)
}

var _ maxbot.Messenger = (*Client)(nil)
