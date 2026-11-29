package chatgpt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDirectReadBudgetSurvivesNewStoreAndShorterInterval(t *testing.T) {
	root := t.TempDir()
	first, err := NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	requests := make(chan struct{}, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests <- struct{}{}
		w.Header().Set("Retry-After", "900")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	config := ReadConfig{Store: first, MinAwaitInterval: 2 * time.Minute, Now: func() time.Time { return now }}
	read := func(ctx context.Context) *readFailure {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, failure := doChatGPTRequest(config, request)
		return failure
	}
	ctx := context.Background()
	initial := read(ctx)
	if initial == nil || initial.code != "chatgpt_rate_limited" || !initial.retryAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("unexpected initial response: %+v", initial)
	}
	status, err := second.DirectReadStatus()
	if err != nil || status.LastReadAt == nil || !status.LastReadAt.Equal(now) ||
		status.NextReadAt == nil || !status.NextReadAt.Equal(initial.retryAt) ||
		status.ThrottleUntil == nil || !status.ThrottleUntil.Equal(initial.retryAt) ||
		status.IntervalMS != 120000 || len(requests) != 1 {
		t.Fatalf("local status: %+v, error = %v, requests = %d", status, err, len(requests))
	}
	config.Store = second
	config.MinAwaitInterval = 20 * time.Second
	now = now.Add(2 * time.Minute)
	blocked := read(ctx)
	if blocked == nil || blocked.code != "chatgpt_direct_read_deferred" || !blocked.retryAt.Equal(initial.retryAt) {
		t.Fatalf("unexpected deferred response: %+v", blocked)
	}
	config.WaitForReadBudget = true
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if read(canceled) == nil || len(requests) != 1 {
		t.Fatal("a deferred or canceled reader reached the provider")
	}
	config.Wait = func(_ context.Context, delay time.Duration) error {
		if delay != 13*time.Minute {
			t.Fatalf("shared cooldown wait = %v", delay)
		}
		now = now.Add(delay)
		return nil
	}
	if result := read(ctx); result == nil || result.code != "chatgpt_rate_limited" || len(requests) != 2 {
		t.Fatalf("read after cooldown: %+v, requests = %d", result, len(requests))
	}
}

func TestBrowserFallbackSharesDirectReadSlotAndCooldown(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	c := ReadConfig{
		Store: store, MinAwaitInterval: 2 * time.Minute,
		Now: func() time.Time { return now }, browserFallbackSlot: new(time.Time),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, failure := doChatGPTRequest(c, req); failure == nil || failure.statusCode != http.StatusForbidden {
		t.Fatalf("direct read = %+v", failure)
	}

	now = now.Add(time.Second)
	lock, path, failure := beginReadObservation(ctx, c)
	if failure != nil {
		t.Fatalf("browser fallback = %+v", failure)
	}
	retryAt := now.Add(15 * time.Minute)
	failure = finishBrowserReadObservation(c, path, &readFailure{
		statusCode: http.StatusTooManyRequests, retryAt: retryAt,
	})
	lock.Release()
	if failure.statusCode != http.StatusTooManyRequests {
		t.Fatalf("browser read failure = %+v", failure)
	}
	if _, failure := doChatGPTRequest(c, req); failure == nil || !failure.retryAt.Equal(retryAt) {
		t.Fatalf("direct read should inherit browser cooldown: %+v", failure)
	}
}
