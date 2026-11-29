package chatgpt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/artifacts"
)

type directReadBusy struct{ next time.Time }

func (e *directReadBusy) Error() string { return "ChatGPT direct read interval is active" }

// reserveDirectRead holds the lock through response headers so another reader
// cannot reserve a slot before a provider cooldown has been persisted.
func reserveDirectRead(ctx context.Context, config ReadConfig) (*artifacts.OwnerOnlyFileLock, string, error) {
	path := filepath.Join(filepath.Dir(config.Store.templatePath), "next-direct-read")
	for {
		lock, err := artifacts.AcquireOwnerOnlyFileLock(ctx, path+".lock")
		if err != nil {
			return nil, "", err
		}
		now := nowForRead(config)
		data, err := artifacts.ReadOwnerOnlyFile(path)
		var next time.Time
		if err == nil {
			next, err = time.Parse(time.RFC3339Nano, string(data))
		} else if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		delay := next.Sub(now)
		if err == nil && delay <= 0 {
			err = ctx.Err()
			if err == nil {
				err = persistDirectReadTime(path, now.Add(config.MinAwaitInterval))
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
			return nil, "", &directReadBusy{next: next}
		}
		if err := waitReadDelay(ctx, config, delay); err != nil {
			return nil, "", err
		}
	}
}

func persistDirectReadTime(path string, next time.Time) error {
	return artifacts.WriteOwnerOnlyFileAtomic(path, []byte(next.UTC().Format(time.RFC3339Nano)))
}
