package telegrambot

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegram429RetriesWithSameBody(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if len(bodies) == 1 {
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	c := NewClient("123:fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	if err := c.SendContext(t.Context(), 1, "Привет", nil); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], "Привет") {
		t.Fatal("429 retry lost or changed message")
	}
}
func TestTelegramLongRetryDelayDoesNotBlockWebhook(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(429)
		_, _ = io.WriteString(w, "rate limited")
	}))
	defer server.Close()
	c := NewClient("123:fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.SendContext(ctx, 1, "text", nil)
	var failure *apiError
	if !errors.As(err, &failure) || failure.RetryAfter() != 30*time.Second || calls != 1 || time.Since(start) > time.Second {
		t.Fatalf("long retry not deferred: %v", err)
	}
}
func TestTelegramUnchangedKeyboardIsSuccessful(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`)
	}))
	defer server.Close()
	c := NewClient("123:fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	if err := c.call(t.Context(), "editMessageReplyMarkup", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}
}
