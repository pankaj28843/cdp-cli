package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

func (a *app) newStorageRestoreCommand() *cobra.Command {
	var targetID, path, playwrightOrigin, playwrightURL string
	var only []string
	var apply, replace, newContext bool
	cmd := &cobra.Command{
		Use:     "restore [localStorage|sessionStorage]",
		Aliases: []string{"import"},
		Short:   "Preview or restore storage, or import Playwright state into a new context",
		Long:    "Restore selected backends from an unredacted snapshot into an exact same-origin page. Export IndexedDB records with storage export --redact none --indexeddb-database and --indexeddb-store. IndexedDB commits first in its own transaction, followed by Web Storage, cookies, and Cache Storage. Cache replacement clears the selected named cache before repopulating it. If a later operation fails, check the reported counts before retrying. Cookie replacement uses the snapshot URL scope or the explicit --playwright-url scope.",
		Example: "  cdp storage import --new-context --from state.local.json --apply --json\n  cdp storage restore localStorage --target PAGE_ID --from snapshot.local.json --json\n  cdp storage restore --only cache --target PAGE_ID --from snapshot.local.json --json\n  cdp storage import --only localStorage --playwright-origin https://example.test --target PAGE_ID --from state.local.json --json\n  cdp storage import --only localStorage,cookies --playwright-url https://example.test/app --target PAGE_ID --from state.local.json --json\n  cdp storage import --only opfs --playwright-origin https://example.test --target PAGE_ID --from state.local.json --json",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if newContext {
				if path == "" || len(args) != 0 || cmd.Flags().Changed("only") || targetID != "" || playwrightOrigin != "" || playwrightURL != "" || replace {
					return commandError("usage", "usage", "Use storage import --new-context --from FILE with optional --apply.", ExitUsage, []string{"cdp storage import --help"})
				}
				return a.restorePlaywrightContext(cmd, path, apply)
			}
			names := args
			if cmd.Flags().Changed("only") {
				if len(args) != 0 || len(only) == 0 {
					return commandError("usage", "usage", "Select one positional backend or pass --only localStorage,sessionStorage,indexeddb.", ExitUsage, []string{"cdp storage restore --help"})
				}
				names = only
			}
			if len(names) == 0 {
				return commandError("usage", "usage", "Select a backend such as localStorage, or pass --only localStorage,sessionStorage,indexeddb.", ExitUsage, []string{"cdp storage restore --help"})
			}
			var backends []webStorageBackend
			var includeIndexedDB, includeCookies, includeCache, includeOPFS bool
			for _, name := range names {
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "opfs":
					includeOPFS = true
					continue
				case "cache", "cachestorage", "cache_storage":
					includeCache = true
					continue
				case "cookies":
					includeCookies = true
					continue
				case "indexeddb":
					includeIndexedDB = true
					continue
				}
				backend, err := normalizeWebStorageBackend(name)
				if err != nil {
					return commandError("usage", "usage", "Select localStorage, sessionStorage, indexeddb, cookies, cache, or opfs.", ExitUsage, []string{"cdp storage restore --help"})
				}
				if !slices.Contains(backends, backend) {
					backends = append(backends, backend)
				}
			}
			if includeOPFS && (len(names) != 1 || playwrightOrigin == "" || cmd.Flags().Changed("playwright-url") || replace) {
				return commandError("usage", "usage", "Use --only opfs with --playwright-origin and an empty destination. Omit --replace.", ExitUsage, []string{"cdp storage import --help"})
			}
			var playwrightScope *url.URL
			if cmd.Flags().Changed("playwright-url") {
				if cmd.Flags().Changed("playwright-origin") || !includeCookies || includeIndexedDB || includeCache || len(backends) > 1 || (len(backends) == 1 && backends[0].JSName != "localStorage") {
					return commandError("usage", "usage", "Use --playwright-url with --only cookies or --only localStorage,cookies. Omit --playwright-origin.", ExitUsage, []string{"cdp storage import --help"})
				}
				u, err := url.Parse(playwrightURL)
				if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.ForceQuery || strings.Contains(playwrightURL, "#") {
					return commandError("usage", "usage", "Pass an HTTP or HTTPS cookie scope URL with no query or fragment to --playwright-url.", ExitUsage, []string{"cdp storage import --help"})
				}
				playwrightScope = u
			}
			if cmd.Flags().Changed("playwright-origin") {
				if !includeOPFS && (len(names) != 1 || len(backends) != 1 || backends[0].JSName != "localStorage") {
					return commandError("usage", "usage", "Select only localStorage or opfs with --playwright-origin.", ExitUsage, []string{"cdp storage import --help"})
				}
				u, err := url.Parse(playwrightOrigin)
				if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Scheme+"://"+u.Host != playwrightOrigin {
					return commandError("usage", "usage", "Pass an HTTP or HTTPS origin without a path, query, or fragment to --playwright-origin.", ExitUsage, []string{"cdp storage import --help"})
				}
			}
			targetID = strings.TrimSpace(targetID)
			if targetID == "" || path == "" {
				return commandError("usage", "usage", "storage restore requires --from and an exact --target ID", ExitUsage, []string{"cdp storage restore --help"})
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return commandError("invalid_storage_snapshot", "usage", err.Error(), ExitUsage, []string{"cdp storage snapshot --help"})
			}
			if includeOPFS {
				return a.restorePlaywrightOPFS(cmd, data, playwrightOrigin, targetID, apply)
			}
			origin := playwrightOrigin
			if playwrightScope != nil {
				origin = originForURL(playwrightScope.String())
			}
			var areas map[string][]storageRestoreEntry
			if len(backends) > 0 {
				if origin != "" {
					areas, err = decodePlaywrightLocalStorage(data, origin)
				} else {
					origin, areas, err = decodeWebStorageRestore(data, backends)
				}
				if err != nil {
					return commandError("invalid_storage_snapshot", "usage", err.Error(), ExitUsage, []string{"cdp storage snapshot --help"})
				}
			}
			var dump indexedDBOperationResult
			var indexedDBExpression string
			if includeIndexedDB {
				dump, err = decodeIndexedDBRestore(data, replace)
				if err != nil {
					return invalidIndexedDBDump(err)
				}
				if origin != "" && origin != dump.Origin {
					return invalidIndexedDBDump(fmt.Errorf("IndexedDB and Web Storage origins differ. Export both from one page and retry"))
				}
				origin = dump.Origin
				indexedDBExpression, err = indexedDBRestoreExpression(dump, apply, replace)
				if err != nil {
					return err
				}
			}
			var cookies cookieRestore
			if includeCookies {
				if playwrightScope != nil {
					cookies, err = decodePlaywrightCookies(data, playwrightScope)
				} else {
					cookies, err = decodeCookieRestore(data)
				}
				if err != nil {
					return commandError("invalid_storage_snapshot", "usage", err.Error(), ExitUsage, []string{"cdp storage export --help"})
				}
				if origin != "" && origin != cookies.origin {
					return commandError("invalid_storage_snapshot", "usage", "Cookie and storage origins differ. Export all selected backends from the same page.", ExitUsage, []string{"cdp storage export --help"})
				}
				origin = cookies.origin
			}
			var cache cacheRestoreDump
			if includeCache {
				cache, err = decodeCacheRestore(data)
				if err != nil {
					return commandError("invalid_cache_dump", "usage", err.Error(), ExitUsage, []string{"cdp storage export --help"})
				}
				if origin != "" && origin != cache.Origin {
					return commandError("invalid_cache_dump", "usage", "Cache and storage origins differ. Export all selected backends from the same page.", ExitUsage, []string{"cdp storage export --help"})
				}
				origin = cache.Origin
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, _, contextID, err := a.attachStorageRestore(ctx, targetID)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			var cookieRemovals []map[string]any
			if includeCookies && replace {
				var sameOrigin bool
				if err := evaluateJSONValueInContext(ctx, session, contextID, "location.origin === "+jsStringLiteral(origin), "storage restore", &sameOrigin); err != nil {
					return err
				}
				if sameOrigin {
					cookieRemovals, err = cookies.removals(ctx, session, playwrightScope != nil)
					if err != nil {
						return commandError("cookie_restore_inventory_failed", "check_failed", "Could not prepare cookie replacement. Check the destination cookies before retrying in preview mode.", ExitCheckFailed, []string{"cdp storage cookies list --help"})
					}
				}
			}
			pending := make(map[string][]storageRestoreEntry, len(backends))
			total := 0
			for _, backend := range backends {
				entries := areas[backend.JSName]
				total += len(entries)
				pending[backend.JSName] = entries[:0]
				if apply {
					pending[backend.JSName] = entries
				} else if replace {
					keys := make([]storageRestoreEntry, len(entries))
					for i, entry := range entries {
						keys[i].Key = entry.Key
					}
					pending[backend.JSName] = keys
				}
			}
			input, err := json.Marshal(pending)
			if err != nil {
				return err
			}
			expression := fmt.Sprintf(`(() => {
				if (location.origin !== %s) return {origin_matches: false, applied: 0};
				let applied = 0, removed = 0, remove_candidates = 0;
				try {
					for (const [name, entries] of Object.entries(%s)) {
						const storage = window[name];
						let extra = [];
						if (%t) {
							const captured = new Set(entries.map(({key}) => key));
							extra = Object.keys(storage).filter(key => !captured.has(key));
							remove_candidates += extra.length;
						}
						if (%t) {
							for (const {key, value} of entries) {
								storage.setItem(key, value);
								applied++;
							}
							for (const key of extra) {
								storage.removeItem(key);
								removed++;
							}
						}
					}
					return {origin_matches: true, applied, removed, remove_candidates};
				} catch {
					return {origin_matches: true, applied, removed, remove_candidates, failed: true};
				}
			})()`, jsStringLiteral(origin), input, replace, apply)
			if includeIndexedDB {
				expression = fmt.Sprintf(`(async () => {
					const indexeddb = await %s;
					if (indexeddb.failure) return {indexeddb};
					return {...%s, indexeddb};
				})()`, indexedDBExpression, expression)
			}
			var result struct {
				OriginMatches    bool                   `json:"origin_matches"`
				Applied          int                    `json:"applied"`
				Removed          int                    `json:"removed"`
				RemoveCandidates int                    `json:"remove_candidates"`
				Failed           bool                   `json:"failed"`
				IndexedDB        indexedDBRestoreResult `json:"indexeddb"`
			}
			if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "storage restore", &result); err != nil {
				return err
			}
			report := map[string]any{
				"ok": result.OriginMatches && !result.Failed, "target_id": targetID,
				"origin": origin, "dry_run": !apply,
				"entries": total, "applied": result.Applied, "removed": result.Removed,
				"remove_candidates": result.RemoveCandidates,
			}
			if len(backends) == 1 && !cmd.Flags().Changed("only") {
				report["backend"] = backends[0].Output
			} else {
				selected := make([]string, 0, len(names))
				for _, backend := range backends {
					selected = append(selected, backend.Output)
				}
				if includeIndexedDB {
					selected = append(selected, "indexeddb")
				}
				if includeCookies {
					selected = append(selected, "cookies")
				}
				if includeCache {
					selected = append(selected, "cache")
				}
				report["backends"] = selected
			}
			if includeIndexedDB {
				report["indexeddb"] = result.IndexedDB.report(dump, apply, replace)
				if err := result.IndexedDB.err(origin, report); err != nil {
					return err
				}
			}
			if !result.OriginMatches {
				return commandErrorWithData("storage_origin_mismatch", "check_failed", "Choose a destination page on "+origin+" and retry with its exact --target ID.", ExitCheckFailed, []string{"cdp pages --json"}, report)
			}
			if result.Failed {
				return commandErrorWithData("storage_restore_failed", "check_failed", "Check the applied and removed counts, including any committed IndexedDB records, before retrying. If the destination is out of quota, free space and retry with the same snapshot.", ExitCheckFailed, []string{"cdp storage list --help"}, report)
			}
			human := fmt.Sprintf("storage restore applied %d of %d Web Storage entries", result.Applied, total)
			if includeIndexedDB {
				human += fmt.Sprintf(", applied %d of %d IndexedDB records", result.IndexedDB.applied(dump, apply), dump.Count)
			}
			if replace {
				human += fmt.Sprintf(", removed %d of %d extra entries", result.Removed, result.RemoveCandidates)
			}
			if includeCookies {
				cookieReport := map[string]any{"count": len(cookies.writes), "applied": 0, "remove_candidates": len(cookieRemovals), "removed": 0}
				report["cookies"] = cookieReport
				if apply {
					keys := make([]string, 0, len(cookies.writes))
					for key := range cookies.writes {
						keys = append(keys, key)
					}
					slices.Sort(keys)
					for i, key := range keys {
						if !setRestoreCookie(ctx, session, cookies.writes[key]) {
							return cookieRestoreFailed(report)
						}
						cookieReport["applied"] = i + 1
					}
					for i, params := range cookieRemovals {
						if !setRestoreCookie(ctx, session, params) {
							return cookieRestoreFailed(report)
						}
						cookieReport["removed"] = i + 1
					}
				}
				human += fmt.Sprintf(", applied %d of %d cookies", cookieReport["applied"], len(cookies.writes))
			}
			if includeCache {
				var restored cacheRestoreResult
				if err := evaluateJSONValueInContext(ctx, session, contextID, cacheRestoreExpression(cache, apply, replace), "cache restore", &restored); err != nil {
					return err
				}
				restored.Bucket = cache.Bucket
				report["cache"] = restored
				if restored.Failure != "" {
					report["ok"] = false
					message := "Inspect the named cache with cdp storage cache list. Check cache.applied and cache.cleared before retrying, since a failed restore can leave partial changes."
					switch restored.Failure {
					case "origin":
						message = "The target navigated to a different origin. Select a page on the snapshot origin and preview again without --apply."
					case "storage_bucket_unavailable", "storage_bucket_missing":
						message = "The snapshot requires an existing named storage bucket. Check cdp storage list --include buckets on the destination page and preview again."
					case "invalid_entry":
						message = "An entry cannot be restored. Export a fresh snapshot with cdp storage export --redact none --cache-name NAME and preview again without --apply."
					}
					return commandErrorWithData("cache_restore_failed", "check_failed", message, ExitCheckFailed, []string{"cdp storage cache list --help", "cdp storage export --help"}, report)
				}
				human += fmt.Sprintf(", applied %d of %d cache entries", restored.Applied, restored.Count)
			}
			return a.render(ctx, human, report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "exact destination page target ID")
	cmd.Flags().StringVar(&path, "from", "", "unredacted cdp snapshot or Playwright storage state file")
	cmd.Flags().StringVar(&playwrightOrigin, "playwright-origin", "", "import localStorage or OPFS for this HTTP(S) origin from a Playwright storage-state file")
	cmd.Flags().StringVar(&playwrightURL, "playwright-url", "", "import cookies for this HTTP(S) URL from a Playwright state file")
	cmd.Flags().BoolVar(&newContext, "new-context", false, "restore a Playwright state into a new isolated browser context")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the restore (default is preview)")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace selected storage, requiring a complete IndexedDB dump and using the selected URL for cookie scope")
	cmd.Flags().StringSliceVar(&only, "only", nil, "comma-separated backends to restore: localStorage, sessionStorage, indexeddb, cookies, cache, opfs")
	indexedDB := a.newStorageIndexedDBRestoreCommand()
	indexedDB.Use = "indexeddb"
	indexedDB.Example = "  cdp storage restore indexeddb --target PAGE_ID --from snapshot.local.json --apply --json"
	cmd.AddCommand(indexedDB)
	cmd.AddCommand(a.newStorageServiceWorkerRestoreCommand())
	return cmd
}

type storageRestoreEntry struct {
	Key   *string `json:"key"`
	Value *string `json:"value"`
}

func decodeWebStorageRestore(data []byte, backends []webStorageBackend) (string, map[string][]storageRestoreEntry, error) {
	type areaSnapshot struct {
		Count   int                   `json:"count"`
		Entries []storageRestoreEntry `json:"entries"`
		Error   string                `json:"error"`
	}
	var file struct {
		OK       bool `json:"ok"`
		Snapshot struct {
			Origin         string       `json:"origin"`
			LocalStorage   areaSnapshot `json:"local_storage"`
			SessionStorage areaSnapshot `json:"session_storage"`
		} `json:"snapshot"`
		Storage struct {
			Include []string `json:"include"`
			Redact  string   `json:"redact"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return "", nil, fmt.Errorf("decode storage snapshot: %w", err)
	}
	origin := file.Snapshot.Origin
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") {
		return "", nil, fmt.Errorf("restore requires an HTTP or HTTPS origin")
	}
	areas := make(map[string][]storageRestoreEntry, len(backends))
	for _, backend := range backends {
		if !file.OK || file.Storage.Redact != "none" || !slices.Contains(file.Storage.Include, backend.Output) {
			return "", nil, fmt.Errorf("restore requires an unredacted storage snapshot that includes %s", backend.Output)
		}
		area := file.Snapshot.LocalStorage
		if backend.Output == "sessionStorage" {
			area = file.Snapshot.SessionStorage
		}
		if area.Error != "" || area.Entries == nil || area.Count != len(area.Entries) {
			return "", nil, fmt.Errorf("snapshot has incomplete %s entries", backend.Output)
		}
		if err := validateStorageRestoreEntries(area.Entries, backend.Output); err != nil {
			return "", nil, err
		}
		areas[backend.JSName] = area.Entries
	}
	return origin, areas, nil
}

func decodePlaywrightLocalStorage(data []byte, origin string) (map[string][]storageRestoreEntry, error) {
	var file struct {
		Origins []struct {
			Origin       string `json:"origin"`
			LocalStorage []struct {
				Name  *string `json:"name"`
				Value *string `json:"value"`
			} `json:"localStorage"`
		} `json:"origins"`
	}
	if json.Unmarshal(data, &file) != nil {
		return nil, fmt.Errorf("Cannot read Playwright storage state. Export a fresh JSON file with browserContext.storageState()")
	}
	var entries []storageRestoreEntry
	for _, item := range file.Origins {
		if item.Origin != origin {
			continue
		}
		if entries != nil || item.LocalStorage == nil {
			return nil, fmt.Errorf("Playwright state must have exactly one localStorage array for the selected origin")
		}
		entries = make([]storageRestoreEntry, 0, len(item.LocalStorage))
		for _, entry := range item.LocalStorage {
			entries = append(entries, storageRestoreEntry{Key: entry.Name, Value: entry.Value})
		}
	}
	if entries == nil {
		return nil, fmt.Errorf("Selected origin is absent from Playwright state. Use an origin in the file that matches the destination page")
	}
	if err := validateStorageRestoreEntries(entries, "localStorage"); err != nil {
		return nil, err
	}
	return map[string][]storageRestoreEntry{"localStorage": entries}, nil
}

func validateStorageRestoreEntries(entries []storageRestoreEntry, backend string) error {
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Key == nil || entry.Value == nil || seen[*entry.Key] {
			return fmt.Errorf("snapshot has a missing or duplicate %s key or value", backend)
		}
		seen[*entry.Key] = true
	}
	return nil
}

func (a *app) attachStorageRestore(ctx context.Context, targetID string) (*cdp.PageSession, cdp.TargetInfo, int, error) {
	session, target, err := a.attachPageSession(ctx, targetID, "", "")
	if err != nil {
		return nil, target, 0, err
	}
	attached := false
	defer func() {
		if !attached {
			session.Close(ctx)
		}
	}()
	if target.TargetID != targetID {
		return nil, target, 0, targetNotFound("storage restore requires the exact page target ID")
	}
	var frames frameTreeResponse
	if err := execSessionJSON(ctx, session, "Page.getFrameTree", map[string]any{}, &frames); err != nil {
		return nil, target, 0, targetStageError(ctx, targetID, "frame_tree", "storage restore", err, nil)
	}
	if frames.FrameTree == nil || frames.FrameTree.Frame == nil || frames.FrameTree.Frame.ID == "" {
		return nil, target, 0, targetNotFound("storage restore could not identify the main frame")
	}
	contextID, err := createIsolatedWorld(ctx, session, frames.FrameTree.Frame.ID)
	if err != nil {
		return nil, target, 0, targetStageError(ctx, targetID, "execution_context", "storage restore", err, nil)
	}
	attached = true
	return session, target, contextID, nil
}
