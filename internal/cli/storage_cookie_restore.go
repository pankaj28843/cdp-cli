package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

type cookieRestore struct {
	origin string
	url    *url.URL
	writes map[string]map[string]any
}

func decodeCookieRestore(data []byte) (cookieRestore, error) {
	var file struct {
		OK       bool `json:"ok"`
		Snapshot struct {
			Origin  string           `json:"origin"`
			URL     string           `json:"url"`
			Cookies []map[string]any `json:"cookies"`
		} `json:"snapshot"`
		Storage struct {
			Include []string            `json:"include"`
			Redact  string              `json:"redact"`
			Errors  []map[string]string `json:"collector_errors"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return cookieRestore{}, fmt.Errorf("decode cookie snapshot: %w", err)
	}
	if !file.OK || file.Storage.Redact != "none" || !slices.Contains(file.Storage.Include, "cookies") || slices.ContainsFunc(file.Storage.Errors, func(e map[string]string) bool { return e["collector"] == "cookies" }) {
		return cookieRestore{}, fmt.Errorf("Export another snapshot with --include cookies --redact none and confirm cookie collection succeeded")
	}
	scope, err := url.Parse(file.Snapshot.URL)
	if err != nil || scope.User != nil || scope.Hostname() == "" || (scope.Scheme != "http" && scope.Scheme != "https") || originForURL(scope.String()) != file.Snapshot.Origin {
		return cookieRestore{}, fmt.Errorf("Export cookies again from an HTTP or HTTPS page with a snapshot URL on the captured origin")
	}
	scope.RawQuery, scope.Fragment, scope.RawFragment, scope.ForceQuery = "", "", "", false
	restore := cookieRestore{origin: file.Snapshot.Origin, url: scope, writes: make(map[string]map[string]any, len(file.Snapshot.Cookies))}
	for _, cookie := range file.Snapshot.Cookies {
		key, params, err := restore.cookieParams(cookie)
		if err != nil {
			return cookieRestore{}, err
		}
		if _, exists := restore.writes[key]; exists {
			return cookieRestore{}, fmt.Errorf("Snapshot has duplicate cookie identities. Export a fresh snapshot")
		}
		if expires, ok := params["expires"].(float64); ok && expires <= float64(time.Now().Unix()) {
			return cookieRestore{}, fmt.Errorf("Snapshot contains expired cookies. Export a fresh snapshot before retrying")
		}
		restore.writes[key] = params
	}
	return restore, nil
}

func (r cookieRestore) cookieParams(cookie map[string]any) (string, map[string]any, error) {
	name, nameOK := cookie["name"].(string)
	value, valueOK := cookie["value"].(string)
	domain, _ := cookie["domain"].(string)
	path, _ := cookie["path"].(string)
	host := r.url.Hostname()
	domainCookie := strings.HasPrefix(domain, ".")
	domainMatches := domain == host || (domainCookie && strings.HasSuffix("."+host, domain))
	scopePath := r.url.EscapedPath()
	if scopePath == "" {
		scopePath = "/"
	}
	pathMatches := path == scopePath || strings.HasPrefix(scopePath, strings.TrimSuffix(path, "/")+"/")
	if !nameOK || !valueOK || domain == "" || !domainMatches || !strings.HasPrefix(path, "/") || !pathMatches {
		return "", nil, fmt.Errorf("Cookie fields do not match the snapshot URL. Capture a fresh snapshot on the intended page")
	}
	if cookie["partitionKeyOpaque"] == true {
		return "", nil, fmt.Errorf("Chrome cannot recreate an opaque cookie partition. Use a snapshot from a top-level page with an ordinary cookie partition")
	}
	identity, err := json.Marshal([]any{name, domain, path, cookie["partitionKey"]})
	if err != nil {
		return "", nil, err
	}
	source := *r.url
	switch cookie["sourceScheme"] {
	case "Secure":
		source.Scheme = "https"
	case "NonSecure":
		source.Scheme = "http"
	}
	if port, ok := cookie["sourcePort"].(float64); ok && port > 0 && port <= 65535 {
		source.Host = net.JoinHostPort(host, strconv.Itoa(int(port)))
	}
	params := map[string]any{"name": name, "value": value, "url": source.String(), "path": path}
	if domainCookie {
		params["domain"] = domain
	}
	for _, field := range []string{"secure", "httpOnly", "sameSite", "priority", "sourceScheme", "sourcePort", "partitionKey"} {
		if value := cookie[field]; value != nil {
			params[field] = value
		}
	}
	if expires, ok := cookie["expires"].(float64); ok && expires >= 0 && cookie["session"] != true {
		params["expires"] = expires
	}
	return string(identity), params, nil
}

func (r cookieRestore) removals(ctx context.Context, session *cdp.PageSession) ([]map[string]any, error) {
	cookies, err := getStorageCookies(ctx, session, r.url.String())
	if err != nil {
		return nil, err
	}
	var removals []map[string]any
	for _, cookie := range cookies {
		key, params, err := r.cookieParams(cookie)
		if err != nil {
			return nil, err
		}
		if _, keep := r.writes[key]; !keep {
			params["expires"] = 1
			removals = append(removals, params)
		}
	}
	return removals, nil
}

func setRestoreCookie(ctx context.Context, session *cdp.PageSession, params map[string]any) bool {
	var result struct {
		Success bool `json:"success"`
	}
	return execSessionJSON(ctx, session, "Network.setCookie", params, &result) == nil && result.Success
}

func cookieRestoreFailed(report map[string]any) error {
	report["ok"] = false
	return commandErrorWithData("cookie_restore_failed", "check_failed", "Chrome did not confirm a cookie change. Compare the destination cookies with the snapshot and check all applied and removed counts before retrying.", ExitCheckFailed, []string{"cdp storage cookies list --help"}, report)
}
