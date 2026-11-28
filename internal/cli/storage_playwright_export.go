package cli

import (
	"fmt"
	"strings"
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

// Capture the schema and records under the same readonly transaction so an
// upgrade or concurrent write cannot split the database across snapshots.
func playwrightIndexedDBExpression(database string, limit int) string {
	return fmt.Sprintf(`(async () => {
  %s
  %s
  const db = await openDB(%s);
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
          if (!isJSONLossless(value) || (primaryKeys && !isJSONLossless(key))) {
            throw new Error("IndexedDB records contain values or keys unsupported by this exporter");
          }
          const record = value === null ? {valueEncoded: {v: "null"}} : {value};
          if (primaryKeys) record.key = key;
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
    return {origin: location.origin, database: {name: db.name, version: db.version, stores}};
  } finally {
    db.close();
  }
})()`, indexedDBOperationHelpers(), indexedDBJSONLossless, jsStringLiteral(database), limit, limit, limit)
}
