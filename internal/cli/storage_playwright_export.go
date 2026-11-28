package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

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
	cookies, err := playwrightCookies(snapshot.Cookies)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"cookies": cookies,
		"origins": []map[string]any{{"origin": snapshot.Origin, "localStorage": localStorage}},
	}, nil
}

// Capture the schema and records under the same readonly transaction so an
// upgrade or concurrent write cannot split the database across snapshots.
func playwrightIndexedDBExpression(database string, limit int) string {
	return fmt.Sprintf(`(async () => {
  %s
  %s
  %s
  const capture = async (name) => {
    const db = await openDB(name);
    try {
      const stores = [];
      const names = Array.from(db.objectStoreNames);
      if (names.length) {
        const tx = db.transaction(names, "readonly");
        const pending = names.map(async (name) => {
          const store = tx.objectStore(name);
          const keys = store.keyPath === null ? requestPromise(store.getAllKeys(undefined, %d + 1)) : null;
          const [values, primaryKeys] = await Promise.all([requestPromise(store.getAll(undefined, %d + 1)), keys]);
          if (values.length > %d) throw new Error("IndexedDB store exceeds the export limit");
          const records = values.map((value, i) => {
            const key = primaryKeys?.[i];
            const record = isJSONLossless(value) && value !== null ? {value} : {valueEncoded: encode(value)};
            if (primaryKeys) {
              if (isJSONLossless(key)) record.key = key;
              else record.keyEncoded = encode(key);
            }
            return record;
          });
          const keyPath = (path) => Array.isArray(path) ? {keyPathArray: path} : path === null ? {} : {keyPath: path};
          const indexes = Array.from(store.indexNames, (indexName) => {
            const index = store.index(indexName);
            return {name: index.name, unique: index.unique, multiEntry: index.multiEntry, ...keyPath(index.keyPath)};
          });
          return {name, autoIncrement: store.autoIncrement, ...keyPath(store.keyPath), indexes, records};
        });
        const [captured] = await Promise.all([Promise.all(pending), transactionDone(tx)]);
        stores.push(...captured);
      }
      return {name: db.name, version: db.version, stores};
    } finally {
      db.close();
    }
  };
  const selected = %s;
  const names = selected ? [selected] : (await indexedDB.databases()).map(db => db.name).sort();
  const databases = [];
  for (const name of names) databases.push(await capture(name));
  return {origin: location.origin, databases};
})()`, indexedDBOperationHelpers(), indexedDBJSONLossless, playwrightIndexedDBTypes+playwrightIndexedDBEncode, limit, limit, limit, jsStringLiteral(database))
}

func collectPlaywrightOriginExtras(ctx context.Context, session *cdp.PageSession, entry map[string]any, origin, database string, indexedDBLimit int, allDatabases, opfs bool) error {
	if database != "" || allDatabases {
		var captured struct {
			Origin    string
			Databases json.RawMessage
		}
		if err := evaluateJSONValueInContext(ctx, session, 0, playwrightIndexedDBExpression(database, indexedDBLimit), "Playwright IndexedDB export", &captured); err != nil {
			return err
		}
		if captured.Origin != origin {
			return commandError("storage_origin_mismatch", "check_failed", "Page origin changed during storage capture. Select the intended page and retry.", ExitCheckFailed, []string{"cdp pages --json"})
		}
		entry["indexedDB"] = captured.Databases
	}
	if opfs {
		var captured struct {
			Origin  string
			Entries json.RawMessage
		}
		if err := evaluateJSONValueInContext(ctx, session, 0, playwrightOPFSExpression, "Playwright OPFS export", &captured); err != nil {
			return err
		}
		if captured.Origin != origin {
			return commandError("storage_origin_mismatch", "check_failed", "Page origin changed during storage capture. Select the intended page and retry.", ExitCheckFailed, []string{"cdp pages --json"})
		}
		entry["opfs"] = captured.Entries
	}
	return nil
}

func playwrightCookies(source []map[string]any) ([]map[string]any, error) {
	cookies := make([]map[string]any, 0, len(source))
	for _, cookie := range source {
		if cookie["partitionKeyOpaque"] == true {
			return nil, commandError("storage_export_incomplete", "check_failed", "Use --format cdp to capture opaque Chromium cookie partitions.", ExitCheckFailed, []string{"cdp storage export --help"})
		}
		exported := map[string]any{"expires": -1, "sameSite": "Lax"}
		for _, field := range []string{"name", "value", "domain", "path", "httpOnly", "secure", "sameSite", "expires"} {
			if value := cookie[field]; value != nil {
				exported[field] = value
			}
		}
		if partition, ok := cookie["partitionKey"].(map[string]any); ok {
			exported["partitionKey"] = partition["topLevelSite"]
			exported["_crHasCrossSiteAncestor"] = partition["hasCrossSiteAncestor"]
		}
		cookies = append(cookies, exported)
	}
	return cookies, nil
}
