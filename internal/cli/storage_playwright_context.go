package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/daemon"
)

// navigateStorageOrigin supplies a blank document without contacting the
// origin. Use it only in a disposable target owned by the storage operation.
func navigateStorageOrigin(ctx context.Context, client browserEventClient, session *cdp.PageSession, origin string) error {
	id := session.SessionID
	if err := client.CallSession(ctx, id, "Network.setBypassServiceWorker", map[string]any{"bypass": true}, nil); err != nil {
		return err
	}
	if err := client.CallSession(ctx, id, "Fetch.enable", map[string]any{}, nil); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	url := origin + "/"
	intercepted := make(chan error, 1)
	go func() {
		err := fulfillStorageDocument(ctx, client, id, url)
		intercepted <- err
		if err != nil {
			cancel()
		}
	}()
	var navigation struct {
		ErrorText string
	}
	navigationErr := client.CallSession(ctx, id, "Page.navigate", map[string]any{"url": url}, &navigation)
	if navigationErr != nil || navigation.ErrorText != "" {
		cancel()
	}
	if err := <-intercepted; err != nil {
		return fmt.Errorf("intercept storage document: %w", err)
	}
	if navigationErr != nil {
		return fmt.Errorf("navigate storage document: %w", navigationErr)
	}
	if navigation.ErrorText != "" {
		return fmt.Errorf("navigate storage document: %s", navigation.ErrorText)
	}

	// Page.navigate can return while the previous document is still current.
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var current string
		err := evaluateJSONValueInContext(ctx, session, 0, "location.origin", "verify storage origin", &current)
		if err == nil && current == origin {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for storage origin: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func fulfillStorageDocument(ctx context.Context, client browserEventClient, sessionID, url string) error {
	for {
		event, err := client.ReadEvent(ctx)
		if err != nil {
			return err
		}
		if event.Method != "Fetch.requestPaused" || event.SessionID != sessionID {
			continue
		}
		var paused struct {
			RequestID    string
			ResourceType string
			Request      struct {
				URL string
			}
		}
		if err := json.Unmarshal(event.Params, &paused); err != nil {
			return err
		}
		if paused.ResourceType != "Document" || !strings.EqualFold(paused.Request.URL, url) {
			if err := client.CallSession(ctx, sessionID, "Fetch.failRequest", map[string]any{"requestId": paused.RequestID, "errorReason": "BlockedByClient"}, nil); err != nil {
				return err
			}
			continue
		}
		return client.CallSession(ctx, sessionID, "Fetch.fulfillRequest", map[string]any{
			"requestId":    paused.RequestID,
			"responseCode": 200,
			"responseHeaders": []map[string]string{
				{"name": "Content-Type", "value": "text/html"},
				{"name": "Cache-Control", "value": "no-store"},
			},
		}, nil)
	}
}

// withStorageContextPage holds the selected daemon connection for the
// operation and closes the exact disposable page before returning.
func (a *app) withStorageContextPage(ctx context.Context, contextID string, transfer func(browserEventClient, *cdp.PageSession) error) (err error) {
	client, closeClient, err := a.browserEventCDPClient(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err = errors.Join(err, closeClient(cleanup))
	}()

	return withStorageContextPage(ctx, client, contextID, transfer)
}

func withStorageContextPage(ctx context.Context, client browserEventClient, contextID string, transfer func(browserEventClient, *cdp.PageSession) error) (err error) {
	targetID, err := cdp.CreateTargetInContext(ctx, client, "about:blank", contextID)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err = errors.Join(err, cdp.CloseTargetWithClient(cleanup, client, targetID))
	}()
	target, err := cdp.TargetInfoWithClient(ctx, client, targetID)
	if err != nil {
		return err
	}
	if target.Type != "page" || target.BrowserContextID != contextID {
		return fmt.Errorf("storage page is outside the selected browser context")
	}
	session, err := cdp.AttachToTargetWithClient(ctx, client, targetID, nil)
	if err != nil {
		return err
	}
	return transfer(client, session)
}

func (a *app) exportPlaywrightContext(ctx context.Context, contextID string, origins []string, out string, limit int, indexedDB, opfs, webAuthn bool) error {
	selected := make([]string, 0, len(origins))
	seen := map[string]bool{}
	for _, raw := range origins {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.User != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
			(parsed.Path != "" && parsed.Path != "/") || parsed.ForceQuery || parsed.RawQuery != "" || parsed.Fragment != "" {
			return commandError("usage", "usage", "--origin must be an HTTP(S) origin without credentials, path, query, or fragment.", ExitUsage, []string{"cdp storage export --help"})
		}
		host := strings.ToLower(parsed.Host)
		if port := parsed.Port(); (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
			host = strings.TrimSuffix(host, ":"+port)
		}
		origin := parsed.Scheme + "://" + host
		if !seen[origin] {
			selected = append(selected, origin)
			seen[origin] = true
		}
	}

	entries := make([]map[string]any, 0, len(selected))
	var cookies []map[string]any
	var credentials json.RawMessage
	err := a.withStorageContextPage(ctx, contextID, func(client browserEventClient, session *cdp.PageSession) error {
		if len(origins) == 0 {
			if err := client.Call(ctx, daemon.RPCMethodContextOrigins, map[string]string{"browserContextId": contextID}, &selected); err != nil {
				return commandError("context_origins_unavailable", "capability", "Observed origin history is unavailable for this context. Pass --origin explicitly.", ExitCheckFailed, []string{"cdp storage export --help"})
			}
		}
		var result struct {
			Cookies []map[string]any
		}
		if err := client.Call(ctx, "Storage.getCookies", map[string]any{"browserContextId": contextID}, &result); err != nil {
			return err
		}
		var err error
		cookies, err = playwrightCookies(result.Cookies)
		if err != nil {
			return err
		}
		var unsupported *cdp.ProtocolError
		err = client.Call(ctx, daemon.RPCMethodIgnoreContextRead, map[string]string{"browserContextId": contextID, "targetId": session.TargetID}, nil)
		if err != nil && (!errors.As(err, &unsupported) || unsupported.Code != -32601) {
			return err
		}
		for _, origin := range selected {
			if err := navigateStorageOrigin(ctx, client, session, origin); err != nil {
				return err
			}
			snapshot, err := collectWebStorageSnapshot(ctx, session)
			if err != nil {
				return err
			}
			if snapshot.Origin != origin {
				return fmt.Errorf("page origin changed during storage capture")
			}
			state, err := playwrightStorageState(snapshot, nil)
			if err != nil {
				return err
			}
			entry := state["origins"].([]map[string]any)[0]
			if err := collectPlaywrightOriginExtras(ctx, session, entry, origin, "", limit, indexedDB, opfs); err != nil {
				return err
			}
			entries = append(entries, entry)
		}
		if webAuthn {
			return client.Call(ctx, daemon.RPCMethodExportWebAuthnContext, map[string]string{"browserContextId": contextID}, &credentials)
		}
		return nil
	})
	if err != nil {
		return err
	}
	state := map[string]any{"cookies": cookies, "origins": entries}
	if webAuthn {
		state["credentials"] = credentials
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := writeLocalFileAtomic(out, data, 0o600); err != nil {
		return err
	}
	return a.render(ctx, fmt.Sprintf("playwright-storage-state\torigins:%d\tcookies:%d", len(entries), len(cookies)), map[string]any{
		"ok":       true,
		"storage":  map[string]any{"format": "playwright", "origin_count": len(entries), "cookie_count": len(cookies)},
		"artifact": map[string]any{"type": "playwright-storage-state", "path": out, "bytes": len(data)},
	})
}
