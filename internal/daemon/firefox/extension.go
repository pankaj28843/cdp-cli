package firefox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type ExtensionProofRequest struct {
	Geckodriver string `json:"geckodriver"`
	Firefox     string `json:"firefox,omitempty"`
	Extension   string `json:"extension"`
	URL         string `json:"url"`
	Expect      string `json:"expect"`
	Console     string `json:"console"`
	Screenshot  string `json:"screenshot"`
}

type ExtensionProofResult struct {
	OK                   bool   `json:"ok"`
	ExtensionID          string `json:"extension_id"`
	NativeActionVerified bool   `json:"native_action_verified"`
	ConsoleMatched       bool   `json:"console_matched"`
	ExtensionRemoved     bool   `json:"extension_removed"`
	ScreenshotPath       string `json:"screenshot_path"`
}

// ProveExtension exercises one temporary add-on in a fresh Firefox profile.
func ProveExtension(ctx context.Context, request ExtensionProofRequest) (ExtensionProofResult, error) {
	var result ExtensionProofResult
	page, err := url.Parse(request.URL)
	if err != nil || (page.Scheme != "http" && page.Scheme != "https") || page.Host == "" || page.User != nil {
		return result, errors.New("extension proof requires an HTTP or HTTPS page URL")
	}
	if request.Extension == "" || request.Expect == "" || request.Console == "" || request.Screenshot == "" {
		return result, errors.New("extension path, expected page expression, console marker, and screenshot path are required")
	}
	extension, err := filepath.Abs(request.Extension)
	if err != nil {
		return result, err
	}
	info, err := os.Stat(extension)
	if err != nil {
		return result, fmt.Errorf("read the temporary Firefox extension: %w", err)
	}
	extensionType := "path"
	if info.Mode().IsRegular() {
		extensionType = "archivePath"
	} else if !info.IsDir() {
		return result, errors.New("temporary Firefox add-on must be a directory or archive")
	}
	var screenshot []byte
	err = ownSession(ctx, request.Geckodriver, request.Firefox, func(s *session) error {
		var tree struct {
			Contexts []struct {
				ID string `json:"context"`
			} `json:"contexts"`
		}
		if err := s.bidi(ctx, "browsingContext.getTree", map[string]int{"maxDepth": 0}, &tree); err != nil {
			return err
		}
		if len(tree.Contexts) != 1 || tree.Contexts[0].ID == "" {
			return errors.New("owned Firefox did not start with one unambiguous page")
		}
		pageID := tree.Contexts[0].ID
		if err := s.bidi(ctx, "browsingContext.navigate", map[string]string{
			"context": pageID, "url": request.URL, "wait": "complete",
		}, nil); err != nil {
			return err
		}
		var installed struct {
			ID string `json:"extension"`
		}
		if err := s.bidi(ctx, "webExtension.install", map[string]any{
			"extensionData": map[string]string{"type": extensionType, "path": extension},
		}, &installed); err != nil {
			return err
		}
		if installed.ID == "" {
			return errors.New("Firefox omitted the installed extension ID")
		}
		result.ExtensionID = installed.ID
		if err := s.bidi(ctx, "session.subscribe", map[string]any{
			"events": []string{"log.entryAdded"}, "contexts": []string{pageID},
		}, nil); err != nil {
			return err
		}
		s.onEvent = func(method string, params json.RawMessage) {
			if method != "log.entryAdded" {
				return
			}
			var event struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Context string `json:"context"`
				} `json:"source"`
			}
			if json.Unmarshal(params, &event) == nil && event.Type == "console" &&
				event.Source.Context == pageID && event.Text == request.Console {
				result.ConsoleMatched = true
			}
		}
		matched, err := s.evaluate(ctx, pageID, request.Expect)
		if err != nil {
			return err
		}
		if matched || result.ConsoleMatched {
			return errors.New("extension action proof was already present before the native action")
		}
		if err := s.clickExtension(ctx, installed.ID); err != nil {
			return err
		}
		if err := poll(ctx, func() (bool, error) {
			matched, err := s.evaluate(ctx, pageID, request.Expect)
			return matched && result.ConsoleMatched, err
		}); err != nil {
			return fmt.Errorf("observe extension action and console proof: %w", err)
		}
		result.NativeActionVerified = true
		var capture struct {
			Data []byte `json:"data"`
		}
		if err := s.bidi(ctx, "browsingContext.captureScreenshot", map[string]string{"context": pageID}, &capture); err != nil {
			return err
		}
		if !bytes.HasPrefix(capture.Data, []byte("\x89PNG\r\n\x1a\n")) {
			return errors.New("Firefox did not return a PNG screenshot")
		}
		screenshot = capture.Data
		if err := s.bidi(ctx, "webExtension.uninstall", map[string]string{"extension": installed.ID}, nil); err != nil {
			return err
		}
		var remaining struct {
			Extensions []struct {
				ID string `json:"id"`
			} `json:"extensions"`
		}
		if err := s.bidi(ctx, "webExtension.moz:listExtensions", map[string]any{}, &remaining); err != nil {
			return err
		}
		for _, extension := range remaining.Extensions {
			if extension.ID == installed.ID {
				return errors.New("Firefox still lists the temporary extension after uninstall")
			}
		}
		result.ExtensionRemoved = true
		return nil
	})
	if err != nil {
		return result, err
	}
	if err := publishScreenshot(request.Screenshot, screenshot); err != nil {
		return result, fmt.Errorf("publish Firefox screenshot: %w", err)
	}
	result.OK, result.ScreenshotPath = true, request.Screenshot
	return result, nil
}

func (s *session) evaluate(ctx context.Context, pageID, expression string) (bool, error) {
	var evaluation struct {
		Type   string `json:"type"`
		Result struct {
			Type  string `json:"type"`
			Value bool   `json:"value"`
		} `json:"result"`
	}
	err := s.bidi(ctx, "script.evaluate", map[string]any{
		"expression": expression, "awaitPromise": false, "target": map[string]string{"context": pageID},
	}, &evaluation)
	if err == nil && (evaluation.Type != "success" || evaluation.Result.Type != "boolean") {
		err = errors.New("expected page expression must evaluate to a boolean")
	}
	return evaluation.Result.Value, err
}

func (s *session) clickExtension(ctx context.Context, id string) error {
	if err := s.classic(ctx, http.MethodPost, s.route("/moz/context"), map[string]string{"context": "chrome"}, nil); err != nil {
		return err
	}
	execute := func(script string, args []any, result any) error {
		return s.classic(ctx, http.MethodPost, s.route("/execute/sync"), map[string]any{"script": script, "args": args}, result)
	}
	if err := execute("document.getElementById('unified-extensions-button').click()", []any{}, nil); err != nil {
		return err
	}
	const key = "element-6066-11e4-a52e-4f735466cecf"
	var element map[string]string
	if err := poll(ctx, func() (bool, error) {
		err := execute(`return Array.from(document.querySelectorAll('.unified-extensions-item-action-button'))
			.find(button => button.dataset.extensionid === arguments[0]) ?? null`, []any{id}, &element)
		return element[key] != "", err
	}); err != nil {
		return fmt.Errorf("find the exact extension toolbar action: %w", err)
	}
	return s.classic(ctx, http.MethodPost, s.route("/element/"+url.PathEscape(element[key])+"/click"), map[string]any{}, nil)
}

func poll(ctx context.Context, observe func() (bool, error)) error {
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		ready, err := observe()
		if ready || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("timed out waiting for Firefox proof")
		case <-tick.C:
		}
	}
}

func publishScreenshot(path string, image []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".firefox-proof-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(image)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}
