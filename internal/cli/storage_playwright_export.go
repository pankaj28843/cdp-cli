package cli

import "strings"

func playwrightStorageState(snapshot storageSnapshot, collectorErrors []map[string]string) (map[string]any, error) {
	retry := []string{"cdp storage export --help", "cdp pages --json"}
	if snapshot.LocalStorage.Error != "" || len(collectorErrors) != 0 ||
		(!strings.HasPrefix(snapshot.Origin, "http://") && !strings.HasPrefix(snapshot.Origin, "https://")) {
		return nil, commandError("storage_export_incomplete", "check_failed", "Select an HTTP or HTTPS page where localStorage and cookies can both be read, then retry.", ExitCheckFailed, retry)
	}
	localStorage := make([]map[string]string, 0, len(snapshot.LocalStorage.Entries))
	for _, entry := range snapshot.LocalStorage.Entries {
		localStorage = append(localStorage, map[string]string{"name": entry.Key, "value": entry.Value})
	}
	cookies := make([]map[string]any, 0, len(snapshot.Cookies))
	for _, cookie := range snapshot.Cookies {
		if cookie["partitionKey"] != nil || cookie["partitionKeyOpaque"] == true {
			return nil, commandError("storage_export_incomplete", "check_failed", "Use --format cdp to export cookies with Chromium partition metadata.", ExitCheckFailed, retry)
		}
		exported := map[string]any{"expires": -1, "sameSite": "Lax"}
		for _, field := range []string{"name", "value", "domain", "path", "httpOnly", "secure", "sameSite", "expires"} {
			if value := cookie[field]; value != nil {
				exported[field] = value
			}
		}
		cookies = append(cookies, exported)
	}
	return map[string]any{
		"cookies": cookies,
		"origins": []map[string]any{{"origin": snapshot.Origin, "localStorage": localStorage}},
	}, nil
}
