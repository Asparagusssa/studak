package outbound

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Transport spaces production API calls globally and per destination. Requests
// to test servers use the injected transport without production delays.
type Transport struct {
	Base    http.RoundTripper
	Host    string
	PerChat time.Duration
	mu      sync.Mutex
	next    time.Time
	chats   map[string]time.Time
	calls   uint
}

func (t *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if r.URL.Hostname() != t.Host {
		return base.RoundTrip(r)
	}
	chat := r.URL.Query().Get("user_id")
	if chat == "" {
		chat = r.URL.Query().Get("chat_id")
	}
	if chat == "" && r.GetBody != nil {
		body, err := r.GetBody()
		if err == nil {
			var payload struct {
				ChatID json.RawMessage `json:"chat_id"`
			}
			_ = json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&payload)
			_ = body.Close()
			chat = string(payload.ChatID)
		}
	}

	newMessage := r.Method == http.MethodPost && (r.URL.Path == "/messages" || strings.HasSuffix(r.URL.Path, "/sendMessage") || strings.HasSuffix(r.URL.Path, "/sendPhoto"))
	if !newMessage {
		chat = ""
	}
	for {
		now := time.Now()
		t.mu.Lock()
		if t.chats == nil {
			t.chats = make(map[string]time.Time)
		}
		delay := time.Until(t.next)
		if chat != "" {
			delay = max(delay, time.Until(t.chats[chat]))
		}
		if delay <= 0 {
			t.next = now.Add(time.Second / 25)
			if chat != "" {
				t.chats[chat] = now.Add(t.PerChat)
			}
			t.calls++
			if t.calls%100 == 0 {
				for key, until := range t.chats {
					if until.Before(now.Add(-5 * time.Minute)) {
						delete(t.chats, key)
					}
				}
			}
			t.mu.Unlock()
			break
		}
		t.mu.Unlock()
		if err := Wait(r.Context(), delay); err != nil {
			return nil, err
		}
	}

	return base.RoundTrip(r)
}
func Wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func RetryDelay(header string, seconds int) time.Duration {
	delay := time.Duration(seconds) * time.Second
	if n, err := strconv.Atoi(strings.TrimSpace(header)); err == nil {
		delay = max(delay, time.Duration(n)*time.Second)
	} else if at, err := http.ParseTime(header); err == nil {
		delay = max(delay, time.Until(at))
	}
	return max(0, delay)
}

// RetrySoon bounds synchronous retries; longer waits belong in the durable queue.
func RetrySoon(ctx context.Context, delay time.Duration, attempt int) bool {
	if attempt >= 1 || delay <= 0 || delay > 2*time.Second {
		return false
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < delay+time.Second {
		return false
	}
	return Wait(ctx, delay) == nil
}
