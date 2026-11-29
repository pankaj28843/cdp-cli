package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

const (
	RPCMethodStartPerformanceTrace   = "Daemon.startPerformanceTrace"
	RPCMethodStopPerformanceTrace    = "Daemon.stopPerformanceTrace"
	RPCMethodReleasePerformanceTrace = "Daemon.releasePerformanceTrace"
)

type performanceTrace struct {
	mu    sync.Mutex
	id    string
	ended bool
	timer *time.Timer
}

func (t *performanceTrace) start(ctx context.Context, client cdp.CommandClient, params json.RawMessage) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.id != "" {
		return "", errors.New("a managed trace is active in this daemon; stop it with its trace ID or wait for expiry")
	}
	var request struct {
		TTLMillis int64           `json:"ttl_ms"`
		Trace     json.RawMessage `json:"trace"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return "", err
	}
	if request.TTLMillis < 1000 || request.TTLMillis > 1800000 {
		return "", errors.New("trace expiry must be between 1 second and 30 minutes")
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := client.Call(ctx, "Target.attachToBrowserTarget", nil, &attached); err != nil {
		return "", err
	}
	id := attached.SessionID
	if id == "" {
		return "", errors.New("Chrome returned an empty browser session ID")
	}
	t.id = id
	t.ended = false
	if err := client.CallSession(ctx, id, "Tracing.start", request.Trace, nil); err != nil {
		t.detach(client)
		return "", err
	}
	t.expireAfter(client, time.Duration(request.TTLMillis)*time.Millisecond)
	return id, nil
}

func (t *performanceTrace) stop(ctx context.Context, client cdp.CommandClient, id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if id == "" || t.id != id || t.ended {
		return errors.New("trace ID is stale, expired, already stopped, or belongs to another daemon")
	}
	if err := client.CallSession(ctx, id, "Tracing.end", nil, nil); err != nil {
		return err
	}
	t.ended = true
	t.expireAfter(client, time.Minute)
	return nil
}

func (t *performanceTrace) release(client cdp.CommandClient, id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if id != "" && t.id == id && t.ended {
		t.detach(client)
	}
}

func (t *performanceTrace) expireAfter(client cdp.CommandClient, duration time.Duration) {
	if t.timer != nil {
		t.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(duration, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.timer == timer {
			t.detach(client)
		}
	})
	t.timer = timer
}

// detach only affects the session that owns this recording.
func (t *performanceTrace) detach(client cdp.CommandClient) {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = client.Call(ctx, "Target.detachFromTarget", map[string]string{"sessionId": t.id}, nil)
	t.id = ""
}
