package maxbot

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMax429RetriesAndKeepsRequestBody(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if len(bodies) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"code":"too.many.requests"}`)
			return
		}
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	defer server.Close()
	c := NewClient("fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	if err := c.SendContext(t.Context(), 1, "Привет", nil); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] {
		t.Fatal("retry changed body")
	}
}
func TestMaxLongRateLimitIsReturnedForQueue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Retry-After", "30"); w.WriteHeader(429) }))
	defer server.Close()
	c := NewClient("fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	start := time.Now()
	err := c.SendContext(t.Context(), 1, "text", nil)
	var failure *apiError
	if !errors.As(err, &failure) || failure.RetryAfter() != 30*time.Second || time.Since(start) > time.Second {
		t.Fatalf("wrong rate-limit error: %v", err)
	}
}
func TestMaxEditingControlsPreservesPhoto(t *testing.T) {
	var method string
	var body map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	defer server.Close()
	c := NewClient("fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	message := Message{Body: Body{Mid: "max-message", Attachments: []Attachment{{Type: "image", Payload: json.RawMessage(`{"token":"keep-photo-token","url":"https://example.org/photo"}`)}}}}
	if err := c.EditButtonsContext(t.Context(), message, [][]Button{{CallbackButton("В меню", "menu:home")}}); err != nil {
		t.Fatal(err)
	}
	raw := string(body["attachments"])
	if method != "PUT" || !strings.Contains(raw, "keep-photo-token") || !strings.Contains(raw, "inline_keyboard") || strings.Contains(raw, "like:") {
		t.Fatalf("photo removed or reactions remained: %s", raw)
	}
	if _, ok := body["text"]; ok {
		t.Fatal("editing controls overwrote caption")
	}
}

func TestMaxErrorBodyWithHTTP200IsNotAcknowledgedAsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"code":"too.many.requests","retry_after":30}`)
	}))
	defer server.Close()
	c := NewClient("fake")
	c.BaseURL, c.HTTP = server.URL, server.Client()
	err := c.SendContext(t.Context(), 1, "text", nil)
	var failure *apiError
	if !errors.As(err, &failure) || failure.Status != 429 || failure.RetryAfter() != 30*time.Second {
		t.Fatalf("MAX error body was treated as successful delivery: %v", err)
	}
}
