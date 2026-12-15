package maxbot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"studak/internal/bots/outbound"
	"time"
)

const defaultAPI = "https://platform-api2.max.ru"

type Button struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Payload string `json:"payload,omitempty"`
	URL     string `json:"url,omitempty"`
}

func CallbackButton(text, payload string) Button {
	return Button{Type: "callback", Text: text, Payload: payload}
}

type Client struct {
	Token   string
	BaseURL string
	HTTP    *http.Client
}

func NewClient(token string) *Client {
	httpClient := NewHTTPClient(20 * time.Second)
	httpClient.Transport = &outbound.Transport{Base: httpClient.Transport, Host: "platform-api2.max.ru", PerChat: 500 * time.Millisecond}
	return &Client{
		Token:   strings.TrimSpace(token),
		BaseURL: defaultAPI,
		HTTP:    httpClient,
	}
}

func (c *Client) Send(userID int64, text string, keyboard [][]Button) error {
	return c.SendContext(context.Background(), userID, text, keyboard)
}

func (c *Client) SendContext(ctx context.Context, userID int64, text string, keyboard [][]Button) error {
	return c.sendMessage(ctx, userID, text, keyboard, nil)
}

func (c *Client) SendPhotoContext(ctx context.Context, userID int64, text string, keyboard [][]Button, photo map[string]string) error {
	return c.sendMessage(ctx, userID, text, keyboard, photo)
}

func (c *Client) sendMessage(ctx context.Context, userID int64, text string, keyboard [][]Button, photo map[string]string) error {
	if c == nil || c.Token == "" {
		return fmt.Errorf("max token is empty")
	}
	if userID <= 0 {
		return fmt.Errorf("invalid MAX user_id")
	}
	body := map[string]any{"text": text}
	attachments := make([]any, 0, 2)
	if len(photo) > 0 {
		attachments = append(attachments, map[string]any{"type": "image", "payload": photo})
	}
	if len(keyboard) > 0 {
		attachments = append(attachments, map[string]any{
			"type":    "inline_keyboard",
			"payload": map[string]any{"buttons": keyboard},
		})
	}
	if len(attachments) > 0 {
		body["attachments"] = attachments
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	endpoint := c.base() + "/messages?user_id=" + strconv.FormatInt(userID, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.Token)
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *Client) AnswerCallback(callbackID, notification string) error {
	return c.AnswerCallbackContext(context.Background(), callbackID, notification)
}

func (c *Client) AnswerCallbackContext(ctx context.Context, callbackID, notification string) error {
	if c == nil || c.Token == "" || strings.TrimSpace(callbackID) == "" {
		return nil
	}
	payload := map[string]any{}
	if notification != "" {
		payload["notification"] = notification
	}
	raw, _ := json.Marshal(payload)
	endpoint := c.base() + "/answers?callback_id=" + url.QueryEscape(callbackID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.Token)
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

type apiError struct {
	Method, Path, Code string
	Status             int
	Delay              time.Duration
}

func (e *apiError) RetryAfter() time.Duration { return e.Delay }
func (e *apiError) Permanent() bool {
	return !strings.HasPrefix(e.Code, "attachment.") && (e.Status == 400 || e.Status == 401 || e.Status == 403 || e.Status == 404)
}
func (e *apiError) PhotoUnavailable() bool {
	return strings.HasPrefix(e.Code, "attachment.") || e.Status == http.StatusUnsupportedMediaType
}

func (e *apiError) Error() string {
	return fmt.Sprintf("max API %s %s: HTTP %d %s", e.Method, e.Path, e.Status, e.Code)
}

func (c *Client) do(req *http.Request) error { return c.doResult(req, nil) }
func (c *Client) doResult(req *http.Request, output any) error {
	ctx, cancel := context.WithTimeout(req.Context(), 20*time.Second)
	defer cancel()
	req = req.Clone(ctx)
	if req.Body != nil {
		defer req.Body.Close()
	}

	for attempt := 0; ; attempt++ {
		current := req.Clone(req.Context())
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return err
			}
			current.Body = body
		}
		resp, err := c.HTTP.Do(current)
		if err != nil {
			return err
		}
		var result struct {
			Success    *bool           `json:"success"`
			Code       string          `json:"code"`
			RetryAfter int             `json:"retry_after"`
			Message    json.RawMessage `json:"message"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result)
		_ = resp.Body.Close()
		if err != nil && resp.StatusCode < 300 {
			return fmt.Errorf("max API %s: invalid JSON response", req.URL.Path)
		}
		if resp.StatusCode < 300 && result.Code == "" && (result.Success == nil || *result.Success) {
			if output != nil {
				return json.Unmarshal(result.Message, output)
			}
			return nil
		}
		delay := outbound.RetryDelay(resp.Header.Get("Retry-After"), result.RetryAfter)
		status := resp.StatusCode
		if result.Code == "too.many.requests" || result.Code == "rate.limit" || (result.Code != "" && delay > 0) {
			status = 429
		}
		if status == 429 && delay <= 0 {
			delay = time.Second
		}
		if status == 429 && outbound.RetrySoon(req.Context(), delay, attempt) {
			continue
		}
		return &apiError{Method: req.Method, Path: req.URL.Path, Status: status, Code: result.Code, Delay: delay}
	}
}

func (c *Client) EditButtonsContext(ctx context.Context, message Message, rows [][]Button) error {
	return c.editCard(ctx, message, rows, "")
}
func (c *Client) MarkCardContext(ctx context.Context, message Message, rows [][]Button, verdict string) error {
	if strings.TrimSpace(message.Body.Text) == "" {
		return fmt.Errorf("MAX card text unavailable; refusing to overwrite history")
	}
	return c.editCard(ctx, message, rows, verdict)
}
func (c *Client) editCard(ctx context.Context, message Message, rows [][]Button, verdict string) error {
	if message.Body.Mid == "" {
		return fmt.Errorf("missing MAX message reference")
	}
	attachments := make([]any, 0, 2)
	for _, a := range message.Body.Attachments {
		if a.Type != "image" {
			continue
		}
		var photo struct {
			Token string `json:"token"`
			URL   string `json:"url"`
		}
		if err := json.Unmarshal(a.Payload, &photo); err != nil {
			return err
		}
		payload := map[string]string{}
		if photo.Token != "" {
			payload["token"] = photo.Token
		} else if photo.URL != "" {
			payload["url"] = photo.URL
		} else {
			return fmt.Errorf("cannot preserve MAX photo attachment")
		}
		attachments = append(attachments, map[string]any{"type": "image", "payload": payload})
	}
	if len(rows) > 0 {
		attachments = append(attachments, map[string]any{"type": "inline_keyboard", "payload": map[string]any{"buttons": rows}})
	}
	body := map[string]any{"attachments": attachments}
	if verdict != "" {
		body["text"] = message.Body.Text + "\n\nТвоя оценка: " + verdict
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.base()+"/messages?message_id="+url.QueryEscape(message.Body.Mid), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.Token)
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *Client) base() string {
	if c != nil && c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultAPI
}
