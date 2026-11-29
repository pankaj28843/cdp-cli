package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

type cacheRestoreDump struct {
	Origin   string          `json:"origin"`
	Bucket   string          `json:"bucket,omitempty"`
	Name     string          `json:"name"`
	Entries  json.RawMessage `json:"entries"`
	Count    int             `json:"count"`
	Complete bool            `json:"complete"`
	Reason   string          `json:"reason,omitempty"`
}

func cacheCaptureExpression(name, bucket string, limit int) string {
	return fmt.Sprintf(`(async () => {
		const name = %s;
		const result = {origin: location.origin, name, count: 0, entries: [], complete: false};
		%s
		if (!(await caches.keys()).includes(name)) return {...result, reason: "cache_missing"};
		const cache = await caches.open(name);
		const requests = await cache.keys();
		if (requests.length > 500) return {...result, reason: "entry_limit"};
		let budget = %d;
		const responses = await cache.matchAll();
		if (responses.length !== requests.length) return {...result, reason: "cache_changed"};
		for (const [index, request] of requests.entries()) {
			const response = responses[index];
			if (!response || response.status < 200 || response.status > 599 || response.status === 206) {
				return {...result, reason: "unportable_response"};
			}
			if (response.headers.get("vary")?.split(",").some(value => value.trim() === "*")) return {...result, reason: "unportable_response"};
			const body = response.body?.getReader();
			const chunks = [];
			if (body) {
				while (true) {
					const {done, value} = await body.read();
					if (done) break;
					budget -= value.length;
					if (budget < 0) {
						body.cancel().catch(() => {});
						return {...result, reason: "byte_limit"};
					}
					for (let i = 0; i < value.length; i += 8192) {
						chunks.push(String.fromCharCode(...value.subarray(i, i + 8192)));
					}
				}
			}
			result.entries.push({
				url: request.url, request_headers: [...request.headers],
				status: response.status, status_text: response.statusText,
				response_headers: [...response.headers], body: body ? btoa(chunks.join("")) : null
			});
			result.count++;
		}
		result.complete = true;
		return result;
	})()`, jsStringLiteral(name), storageBucketBinding(bucket, "caches", "{...result, reason}"), limit)
}

func decodeCacheRestore(data []byte) (cacheRestoreDump, error) {
	var file struct {
		OK       bool `json:"ok"`
		Snapshot struct {
			Origin string           `json:"origin"`
			Cache  cacheRestoreDump `json:"cache_dump"`
		} `json:"snapshot"`
		Storage struct {
			Redact string `json:"redact"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return cacheRestoreDump{}, err
	}
	dump := file.Snapshot.Cache
	var rows []map[string]json.RawMessage
	if !file.OK || file.Storage.Redact != "none" || !dump.Complete || dump.Origin != file.Snapshot.Origin ||
		(!strings.HasPrefix(dump.Origin, "http://") && !strings.HasPrefix(dump.Origin, "https://")) ||
		dump.Name == "" || json.Unmarshal(dump.Entries, &rows) != nil || rows == nil || len(rows) != dump.Count {
		return dump, fmt.Errorf("Capture a complete unredacted cache with cdp storage export --redact none --cache-name NAME. Check snapshot.cache_dump.reason for omitted entries")
	}
	for _, row := range rows {
		for _, field := range []string{"url", "request_headers", "status", "status_text", "response_headers", "body"} {
			if len(row[field]) == 0 {
				return dump, fmt.Errorf("Cache dump has missing entry fields. Export the cache again")
			}
		}
	}
	return dump, nil
}

type cacheRestoreResult struct {
	Bucket           string `json:"bucket,omitempty"`
	Failure          string `json:"failure,omitempty"`
	Count            int    `json:"count"`
	Applied          int    `json:"applied"`
	RemoveCandidates int    `json:"remove_candidates"`
	Cleared          bool   `json:"cleared"`
}

func cacheRestoreExpression(dump cacheRestoreDump, apply, replace bool) string {
	return fmt.Sprintf(`(async () => {
		const name = %s;
		const result = {count: %d, applied: 0, remove_candidates: 0, cleared: false};
		if (location.origin !== %s) return {...result, failure: "origin"};
		let rows;
		try {
			rows = JSON.parse(%s).map(row => {
				const request = new Request(row.url, {headers: row.request_headers});
				if (!["http:", "https:"].includes(new URL(request.url).protocol)) throw new Error();
				const body = row.body === null ? null : Uint8Array.from(atob(row.body), c => c.charCodeAt(0));
				const response = new Response(body, {status: row.status, statusText: row.status_text, headers: row.response_headers});
				if (response.status === 206 || response.headers.get("vary")?.split(",").some(value => value.trim() === "*")) throw new Error();
				return {request, response};
			});
		} catch {
			return {...result, failure: "invalid_entry"};
		}
		try {
			%s
			const exists = (await caches.keys()).includes(name);
			if (%t && exists) {
				const old = await caches.open(name);
				result.remove_candidates = (await old.keys()).length;
				if (%t) result.cleared = await caches.delete(name);
			}
			if (%t) {
				const cache = await caches.open(name);
				for (const {request, response} of rows) {
					await cache.put(request, response);
					result.applied++;
				}
			}
			return result;
		} catch {
			return {...result, failure: "write_or_inventory"};
		}
	})()`, jsStringLiteral(dump.Name), dump.Count, jsStringLiteral(dump.Origin), jsStringLiteral(string(dump.Entries)), storageBucketBinding(dump.Bucket, "caches", "{...result, failure: reason}"), replace, apply, apply)
}

func diffCacheDumps(left, right storageSnapshot) (*storageAreaDiff, string) {
	before, after := left.CacheDump, right.CacheDump
	if before == nil || after == nil || left.Origin != right.Origin ||
		before.Origin != left.Origin || after.Origin != right.Origin ||
		before.Name != after.Name || before.Bucket != after.Bucket {
		return nil, "Export both snapshots on the same origin with matching --cache-name and --cache-bucket."
	}
	for _, dump := range []*cacheRestoreDump{before, after} {
		if !dump.Complete {
			if dump.Reason == "byte_limit" {
				return nil, "Export the cache again with a larger --cache-max-bytes before comparing entries."
			}
			return nil, fmt.Sprintf("Cache export is incomplete (%s). Check snapshot.cache_dump.reason and export complete captures before comparing entries.", dump.Reason)
		}
	}
	leftValues, rightValues := cacheEntryHashes(before), cacheEntryHashes(after)
	if leftValues == nil || rightValues == nil {
		return nil, "Cache entries are malformed. Export both snapshots again with cdp storage export --redact none --cache-name NAME."
	}
	diff := diffStringMaps(leftValues, rightValues)
	return &diff, ""
}

func cacheEntryHashes(dump *cacheRestoreDump) map[string]string {
	var entries []map[string]json.RawMessage
	if dump.Origin == "" || dump.Name == "" || json.Unmarshal(dump.Entries, &entries) != nil ||
		entries == nil || len(entries) != dump.Count {
		return nil
	}
	byURL := make(map[string][]map[string]json.RawMessage)
	for _, entry := range entries {
		var url string
		if json.Unmarshal(entry["url"], &url) != nil || url == "" {
			return nil
		}
		// Retain the order of variants sharing a URL, which affects Cache.match.
		byURL[url] = append(byURL[url], entry)
	}
	hashes := make(map[string]string, len(byURL))
	for url, variants := range byURL {
		data, _ := json.Marshal(variants)
		hashes[url] = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	}
	return hashes
}
