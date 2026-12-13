package outbound

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPerChatWaitDoesNotBlockAnotherChat(t *testing.T) {
	start := time.Now()
	var mu sync.Mutex
	times := map[string][]time.Duration{}
	transport := &Transport{Host: "api.test", PerChat: 200 * time.Millisecond, Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		key := r.URL.Query().Get("user_id")
		times[key] = append(times[key], time.Since(start))
		mu.Unlock()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
	})}
	call := func(id string) {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://api.test/messages?user_id="+id, nil)
		resp, err := transport.RoundTrip(req)
		if err != nil {
			t.Error(err)
			return
		}
		_ = resp.Body.Close()
	}
	call("1")
	var wg sync.WaitGroup
	wg.Go(func() { call("1") })
	wg.Go(func() { call("2") })
	wg.Wait()
	if len(times["1"]) != 2 || len(times["2"]) != 1 {
		t.Fatal("missing requests")
	}
	if times["1"][1]-times["1"][0] < 190*time.Millisecond {
		t.Fatal("per-chat interval violated")
	}
	if times["2"][0] >= 180*time.Millisecond {
		t.Fatal("one chat's wait blocked another chat")
	}
}
func TestRetryDelayAndCancellation(t *testing.T) {
	if RetryDelay("3", 1) != 3*time.Second {
		t.Fatal("Retry-After header ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if Wait(ctx, time.Second) == nil {
		t.Fatal("wait ignored cancellation")
	}
	if RetrySoon(context.Background(), 30*time.Second, 0) {
		t.Fatal("long server delay blocked synchronous request")
	}
}
