package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/artifacts"
)

type directReadBusy struct{ next time.Time }

func (e *directReadBusy) Error() string { return "ChatGPT direct read interval is active" }

const DirectReadStatusSchemaVersion = "chatgpt-direct-read-status/v1"

type DirectReadStatus struct {
	SchemaVersion string     `json:"schema_version"`
	LastReadAt    *time.Time `json:"last_read_at,omitempty"`
	NextReadAt    *time.Time `json:"next_read_at,omitempty"`
	IntervalMS    int64      `json:"interval_ms,omitempty"`
	ThrottleUntil *time.Time `json:"throttle_until,omitempty"`
}

func (s *Store) directReadBudgetPath() string {
	return filepath.Join(filepath.Dir(s.templatePath), "next-direct-read")
}

func (s *Store) DirectReadStatus() (DirectReadStatus, error) {
	return loadDirectReadStatus(s.directReadBudgetPath())
}

func loadDirectReadStatus(path string) (DirectReadStatus, error) {
	status := DirectReadStatus{SchemaVersion: DirectReadStatusSchemaVersion}
	data, err := artifacts.ReadOwnerOnlyFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	if legacy, err := time.Parse(time.RFC3339Nano, string(data)); err == nil {
		status.NextReadAt = &legacy
		return status, nil
	}
	if err := json.Unmarshal(data, &status); err != nil {
		return status, err
	}
	if status.SchemaVersion != DirectReadStatusSchemaVersion || status.NextReadAt == nil || status.LastReadAt == nil || status.IntervalMS <= 0 {
		return status, errors.New("invalid ChatGPT direct read state")
	}
	return status, nil
}

// reserveDirectRead holds the lock through response headers so another reader
// cannot reserve a slot before a provider cooldown has been persisted.
func reserveDirectRead(ctx context.Context, config ReadConfig) (*artifacts.OwnerOnlyFileLock, string, error) {
	path := config.Store.directReadBudgetPath()
	for {
		lock, err := artifacts.AcquireOwnerOnlyFileLock(ctx, path+".lock")
		if err != nil {
			return nil, "", err
		}
		now := nowForRead(config)
		status, err := loadDirectReadStatus(path)
		var delay time.Duration
		if status.NextReadAt != nil {
			delay = status.NextReadAt.Sub(now)
		}
		sameReadFallback := config.browserFallbackSlot != nil && status.LastReadAt != nil &&
			status.LastReadAt.Equal(*config.browserFallbackSlot) &&
			(status.ThrottleUntil == nil || !status.ThrottleUntil.After(now))
		if err == nil && (delay <= 0 || sameReadFallback) {
			err = ctx.Err()
			if err == nil {
				last, next := now.UTC(), now.Add(config.MinAwaitInterval).UTC()
				err = saveDirectReadStatus(path, DirectReadStatus{
					SchemaVersion: DirectReadStatusSchemaVersion,
					LastReadAt:    &last, NextReadAt: &next,
					IntervalMS: config.MinAwaitInterval.Milliseconds(),
				})
			}
			if err == nil {
				return lock, path, nil
			}
		}
		lock.Release()
		if err != nil {
			return nil, "", err
		}
		if !config.WaitForReadBudget {
			return nil, "", &directReadBusy{next: *status.NextReadAt}
		}
		if err := waitReadDelay(ctx, config, delay); err != nil {
			return nil, "", err
		}
	}
}

func beginReadObservation(ctx context.Context, config ReadConfig) (*artifacts.OwnerOnlyFileLock, string, *readFailure) {
	if config.MinAwaitInterval <= 0 || config.Store == nil {
		return nil, "", nil
	}
	lock, path, err := reserveDirectRead(ctx, config)
	if err == nil {
		return lock, path, nil
	}
	var busy *directReadBusy
	if errors.As(err, &busy) {
		return nil, "", &readFailure{
			code: "chatgpt_direct_read_deferred", errClass: "timeout",
			message: "ChatGPT read is deferred by the shared observation budget. Retry at retry_at.",
			retryAt: busy.next,
		}
	}
	return nil, "", internalReadFailure("ChatGPT read budget is unavailable")
}

func saveDirectReadStatus(path string, status DirectReadStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return artifacts.WriteOwnerOnlyFileAtomic(path, data)
}

func persistDirectReadCooldown(path string, observedAt, retryAt time.Time) error {
	status, err := loadDirectReadStatus(path)
	if err != nil {
		return err
	}
	if status.NextReadAt == nil || status.LastReadAt == nil {
		return errors.New("ChatGPT direct read reservation is missing")
	}
	until := retryAt.UTC()
	status.ThrottleUntil = &until
	next := observedAt.Add(time.Duration(status.IntervalMS) * time.Millisecond).UTC()
	if until.After(next) {
		next = until
	}
	if next.After(*status.NextReadAt) {
		status.NextReadAt = &next
	}
	return saveDirectReadStatus(path, status)
}
