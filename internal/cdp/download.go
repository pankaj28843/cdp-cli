package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

type downloadEventDrainer interface {
	CommandClient
	DrainEvents(context.Context) ([]Event, error)
}

// ArmBrowserDownload enables GUID-named files and download events for this
// browser. Call the returned function to restore the default behavior.
func ArmBrowserDownload(ctx context.Context, client downloadEventDrainer, downloadDir string) (func(context.Context) error, error) {
	if _, err := client.DrainEvents(ctx); err != nil {
		return nil, err
	}
	params := map[string]any{
		"behavior":      "allowAndName",
		"downloadPath":  downloadDir,
		"eventsEnabled": true,
	}
	if err := client.Call(ctx, "Browser.setDownloadBehavior", params, nil); err != nil {
		return nil, err
	}
	teardown := func(teardownCtx context.Context) error {
		return client.Call(teardownCtx, "Browser.setDownloadBehavior", map[string]any{"behavior": "default", "eventsEnabled": false}, nil)
	}
	return teardown, nil
}

type BrowserDownloadEvent struct {
	Kind              string  `json:"kind"`
	GUID              string  `json:"guid"`
	URL               string  `json:"url,omitempty"`
	SuggestedFilename string  `json:"suggested_filename,omitempty"`
	FrameID           string  `json:"frame_id,omitempty"`
	State             string  `json:"state,omitempty"`
	TotalBytes        float64 `json:"total_bytes,omitempty"`
	ReceivedBytes     float64 `json:"received_bytes,omitempty"`
	FilePath          string  `json:"file_path,omitempty"`
	CDPMethod         string  `json:"cdp_method"`
}

func ParseBrowserDownloadEvent(event Event) (BrowserDownloadEvent, bool) {
	switch event.Method {
	case "Browser.downloadWillBegin":
		var params struct {
			FrameID           string `json:"frameId"`
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if err := json.Unmarshal(event.Params, &params); err != nil || params.GUID == "" {
			return BrowserDownloadEvent{}, false
		}
		return BrowserDownloadEvent{
			Kind:              "will-begin",
			GUID:              params.GUID,
			URL:               params.URL,
			SuggestedFilename: params.SuggestedFilename,
			FrameID:           params.FrameID,
			CDPMethod:         event.Method,
		}, true
	case "Browser.downloadProgress":
		var params struct {
			GUID          string  `json:"guid"`
			TotalBytes    float64 `json:"totalBytes"`
			ReceivedBytes float64 `json:"receivedBytes"`
			State         string  `json:"state"`
			FilePath      string  `json:"filePath"`
		}
		if err := json.Unmarshal(event.Params, &params); err != nil || params.GUID == "" {
			return BrowserDownloadEvent{}, false
		}
		return BrowserDownloadEvent{
			Kind:          "progress",
			GUID:          params.GUID,
			State:         params.State,
			TotalBytes:    params.TotalBytes,
			ReceivedBytes: params.ReceivedBytes,
			FilePath:      params.FilePath,
			CDPMethod:     event.Method,
		}, true
	default:
		return BrowserDownloadEvent{}, false
	}
}

const (
	downloadFinalizeVisibilityPoll = 10 * time.Millisecond
	downloadFinalizeVisibilityWait = 500 * time.Millisecond
)

// WaitForCompletedDownloadFile waits briefly for Chrome to publish the GUID file.
func WaitForCompletedDownloadFile(ctx context.Context, sourcePath string) (os.FileInfo, error) {
	deadline := time.NewTimer(downloadFinalizeVisibilityWait)
	defer deadline.Stop()
	poll := time.NewTicker(downloadFinalizeVisibilityPoll)
	defer poll.Stop()

	for {
		info, visible, err := completedDownloadFileInfo(sourcePath)
		if err != nil {
			return nil, err
		}
		if visible {
			return info, nil
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			info, visible, err := completedDownloadFileInfo(sourcePath)
			if err != nil {
				return nil, err
			}
			if visible {
				return info, nil
			}
			return nil, fmt.Errorf(
				"completed guid file did not become visible within %s",
				downloadFinalizeVisibilityWait,
			)
		case <-poll.C:
		}
	}
}

func completedDownloadFileInfo(sourcePath string) (os.FileInfo, bool, error) {
	info, err := os.Lstat(sourcePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("inspect guid file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("guid path is not a regular file")
	}
	return info, true, nil
}
