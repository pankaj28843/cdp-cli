package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/daemon"
	"github.com/pankaj28843/cdp-cli/internal/webauthn"
	"github.com/spf13/cobra"
)

type playwrightContextOrigin struct {
	Origin       string
	LocalStorage []struct{ Name, Value *string }
	IndexedDB    []json.RawMessage
	OPFS         []playwrightOPFSEntry
}

func (a *app) restorePlaywrightContext(cmd *cobra.Command, path string, apply bool) error {
	origins, cookies, credentials, err := readPlaywrightContext(path)
	if err != nil {
		return commandError("invalid_playwright_state", "usage", err.Error(), ExitUsage, []string{"cdp storage import --help"})
	}
	report := map[string]any{"ok": true, "dry_run": !apply, "origin_count": len(origins), "cookie_count": len(cookies)}
	if !apply {
		return a.render(cmd.Context(), fmt.Sprintf("Playwright state contains %d origins and %d cookies", len(origins), len(cookies)), report)
	}
	ctx, cancel := a.browserCommandContext(cmd)
	defer cancel()
	id, err := a.applyPlaywrightContext(ctx, origins, cookies, credentials)
	if err != nil {
		return err
	}
	report["browser_context_id"] = id
	return a.render(ctx, id, report)
}

func readPlaywrightContext(path string) ([]playwrightContextOrigin, []map[string]any, []json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, err
	}
	var state struct {
		Origins     []playwrightContextOrigin
		Cookies     []map[string]any
		Credentials []json.RawMessage
	}
	if json.Unmarshal(data, &state) != nil || state.Origins == nil || state.Cookies == nil {
		return nil, nil, nil, fmt.Errorf("Playwright state needs origins and cookies arrays")
	}
	if _, err := webauthn.ParsePlaywright(state.Credentials); err != nil {
		return nil, nil, nil, err
	}
	seen := map[string]bool{}
	for _, entry := range state.Origins {
		origin, err := url.Parse(entry.Origin)
		if err != nil || origin.User != nil || origin.Hostname() == "" || (origin.Scheme != "http" && origin.Scheme != "https") ||
			origin.Scheme+"://"+origin.Host != entry.Origin || seen[entry.Origin] || entry.LocalStorage == nil {
			return nil, nil, nil, fmt.Errorf("each origin must be unique, use HTTP(S), and include a localStorage array")
		}
		seen[entry.Origin] = true
		entries := make([]storageRestoreEntry, 0, len(entry.LocalStorage))
		for _, item := range entry.LocalStorage {
			entries = append(entries, storageRestoreEntry{Key: item.Name, Value: item.Value})
		}
		if err := validateStorageRestoreEntries(entries, "localStorage"); err != nil {
			return nil, nil, nil, err
		}
		databases := map[string]bool{}
		for _, raw := range entry.IndexedDB {
			var database struct {
				Name    *string
				Version int64
				Stores  []json.RawMessage
			}
			if json.Unmarshal(raw, &database) != nil || database.Name == nil ||
				database.Version < 1 || database.Version > (1<<53)-1 || database.Stores == nil || databases[*database.Name] {
				return nil, nil, nil, fmt.Errorf("Playwright state contains invalid or duplicate IndexedDB metadata")
			}
			databases[*database.Name] = true
		}
		if entry.OPFS != nil {
			if err := validatePlaywrightOPFS(entry.OPFS); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	clear(seen)
	cookies := make([]map[string]any, 0, len(state.Cookies))
	for _, cookie := range state.Cookies {
		domain, _ := cookie["domain"].(string)
		path, _ := cookie["path"].(string)
		scheme := "http"
		if cookie["secure"] == true {
			scheme = "https"
		}
		scope := &url.URL{Scheme: scheme, Host: strings.TrimPrefix(domain, "."), Path: path, RawPath: path}
		if scope.Hostname() == "" {
			return nil, nil, nil, fmt.Errorf("Playwright state contains a cookie without a valid domain")
		}
		if key := cookie["partitionKey"]; key != nil {
			site, ok := key.(string)
			parsed, parseErr := url.Parse(site)
			if !ok || parseErr != nil || parsed.Hostname() == "" ||
				(parsed.Scheme != "http" && parsed.Scheme != "https") ||
				parsed.User != nil || parsed.Port() != "" || parsed.Path != "" ||
				parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(site, "#") ||
				cookie["secure"] != true {
				return nil, nil, nil, fmt.Errorf("Playwright partitioned cookies need a schemeful site and secure: true")
			}
			crossSite := true
			if ancestor := cookie["_crHasCrossSiteAncestor"]; ancestor != nil {
				crossSite, ok = ancestor.(bool)
				if !ok {
					return nil, nil, nil, fmt.Errorf("Playwright partitioned cookie _crHasCrossSiteAncestor must be a boolean")
				}
			}
			cookie["partitionKey"] = map[string]any{"topLevelSite": site, "hasCrossSiteAncestor": crossSite}
		}
		restore, err := prepareCookieRestore(scope, []map[string]any{cookie})
		if err != nil {
			return nil, nil, nil, err
		}
		for key, params := range restore.writes {
			if seen[key] {
				return nil, nil, nil, fmt.Errorf("Playwright state repeats a cookie identity")
			}
			seen[key] = true
			cookies = append(cookies, params)
		}
	}
	return state.Origins, cookies, state.Credentials, nil
}

func (a *app) applyPlaywrightContext(ctx context.Context, origins []playwrightContextOrigin, cookies []map[string]any, credentials []json.RawMessage) (id string, err error) {
	client, closeClient, err := a.browserEventCDPClient(ctx)
	if err != nil {
		return "", err
	}
	cleanup := func(action func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return action(ctx)
	}
	defer func() { err = errors.Join(err, cleanup(closeClient)) }()
	var created struct{ BrowserContextID string }
	method, createParams := "Target.createBrowserContext", any(nil)
	if len(credentials) > 0 {
		method, createParams = daemon.RPCMethodCreateWebAuthnContext, credentials
	}
	if err := client.Call(ctx, method, createParams, &created); err != nil {
		return "", err
	}
	params := map[string]any{"browserContextId": created.BrowserContextID}
	defer func() {
		if err != nil {
			err = errors.Join(err, cleanup(func(ctx context.Context) error {
				return client.Call(ctx, "Target.disposeBrowserContext", params, nil)
			}))
		}
	}()
	if len(cookies) > 0 {
		if err := client.Call(ctx, "Storage.setCookies", map[string]any{"browserContextId": created.BrowserContextID, "cookies": cookies}, nil); err != nil {
			return "", err
		}
	}
	if len(origins) > 0 {
		if err := withStorageContextPage(ctx, client, created.BrowserContextID, func(client browserEventClient, session *cdp.PageSession) error {
			for _, entry := range origins {
				if err := restorePlaywrightContextOrigin(ctx, client, session, entry); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return "", err
		}
	}
	return created.BrowserContextID, nil
}

func restorePlaywrightContextOrigin(ctx context.Context, client browserEventClient, session *cdp.PageSession, entry playwrightContextOrigin) error {
	if err := navigateStorageOrigin(ctx, client, session, entry.Origin); err != nil {
		return err
	}
	evaluate := func(expression, operation string) error {
		var result struct{ Failure string }
		if err := evaluateJSONValueInContext(ctx, session, 0, expression, operation, &result); err != nil {
			return err
		}
		if result.Failure != "" {
			return fmt.Errorf("%s failed (%s)", operation, result.Failure)
		}
		return nil
	}
	data, err := json.Marshal(entry.LocalStorage)
	if err != nil {
		return err
	}
	expression := fmt.Sprintf(`(() => {
		if (location.origin !== %s) return {failure: "origin"};
		for (const {Name, Value} of JSON.parse(%s)) localStorage.setItem(Name, Value);
		return {};
	})()`, jsStringLiteral(entry.Origin), jsStringLiteral(string(data)))
	if err := evaluate(expression, "Playwright localStorage restore"); err != nil {
		return err
	}
	for _, database := range entry.IndexedDB {
		expression := fmt.Sprintf(playwrightIndexedDBRestoreScript, jsStringLiteral(entry.Origin), jsStringLiteral(string(database)), true, playwrightIndexedDBTypes+playwrightIndexedDBDecode)
		if err := evaluate(expression, "Playwright IndexedDB restore"); err != nil {
			return err
		}
	}
	if entry.OPFS != nil {
		data, err := json.Marshal(entry.OPFS)
		if err != nil {
			return err
		}
		expression := fmt.Sprintf(playwrightOPFSRestoreExpression, jsStringLiteral(entry.Origin), jsStringLiteral(string(data)), true)
		return evaluate(expression, "Playwright OPFS restore")
	}
	return nil
}
