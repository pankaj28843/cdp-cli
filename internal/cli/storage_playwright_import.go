package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) restorePlaywrightDatabase(cmd *cobra.Command, targetID string, data []byte, name string, apply bool) error {
	var state struct {
		Origins []struct {
			Origin    string
			IndexedDB []json.RawMessage
		}
	}
	if json.Unmarshal(data, &state) != nil || state.Origins == nil {
		return invalidIndexedDBDump(fmt.Errorf("Select a Playwright state file with an origins array."))
	}
	candidates := make(map[string]json.RawMessage)
	for _, entry := range state.Origins {
		for _, raw := range entry.IndexedDB {
			var database struct{ Name string }
			if json.Unmarshal(raw, &database) == nil && database.Name == name {
				if candidates[entry.Origin] != nil {
					return invalidIndexedDBDump(fmt.Errorf("The Playwright state repeats the database for one origin. Export a fresh file."))
				}
				candidates[entry.Origin] = raw
			}
		}
	}
	ctx, cancel := a.browserCommandContext(cmd)
	defer cancel()
	session, _, contextID, err := a.attachStorageRestore(ctx, targetID)
	if err != nil {
		return err
	}
	defer session.Close(ctx)
	var origin string
	if err := evaluateJSONValueInContext(ctx, session, contextID, "location.origin", "Playwright IndexedDB origin", &origin); err != nil {
		return err
	}
	database := candidates[origin]
	if database == nil {
		return invalidIndexedDBDump(fmt.Errorf("The selected database is missing for the destination origin. Check the database name and page."))
	}
	var result struct {
		Failure string
		Count   int
	}
	expression := fmt.Sprintf(playwrightIndexedDBRestoreScript, jsStringLiteral(origin), jsStringLiteral(string(database)), apply)
	if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "Playwright IndexedDB restore", &result); err != nil {
		return err
	}
	applied := 0
	if apply && result.Failure == "" {
		applied = result.Count
	}
	report := map[string]any{
		"ok": result.Failure == "", "target_id": targetID,
		"storage": map[string]any{"operation": "restore", "format": "playwright", "database": name,
			"dry_run": !apply, "count": result.Count, "applied": applied},
	}
	if result.Failure != "" {
		messages := map[string]string{
			"origin":  "Choose a destination page on the recorded HTTP or HTTPS origin and check the database name.",
			"exists":  "The database already exists. Select a fresh destination browser context and preview again.",
			"invalid": "The selected database has an invalid schema or encoded records beyond JSON values.",
			"aborted": "Database creation did not commit. Check the schema, primary keys, and unique indexes before retrying.",
		}
		return commandErrorWithData("playwright_indexeddb_"+result.Failure, "check_failed", messages[result.Failure], ExitCheckFailed,
			[]string{"cdp storage indexeddb restore --help"}, report)
	}
	return a.render(ctx, fmt.Sprintf("indexeddb restore applied %d of %d records", applied, result.Count), report)
}

const playwrightIndexedDBRestoreScript = `(async () => {
  if (location.origin !== %s || !/^https?:\/\//.test(location.origin)) return {failure: "origin"};
  const db = JSON.parse(%s);
  const apply = %t;
  const own = Object.hasOwn;
  const keyPath = (item) => item.keyPathArray ?? item.keyPath;
  const decode = (record, field) => {
    const encodedField = field + "Encoded";
    if (own(record, field)) {
      if (own(record, encodedField)) throw 0;
      return record[field];
    }
    const encoded = record[encodedField];
    if (!encoded || Object.keys(encoded).length !== 1) throw 0;
    if (encoded.v === "null") return null;
    if (typeof encoded.b === "boolean") return encoded.b;
    if (typeof encoded.n === "number") return encoded.n;
    if (typeof encoded.s === "string") return encoded.s;
    throw 0;
  };
  let count = 0;
  try {
    if (!Number.isSafeInteger(db.version) || db.version < 1 || !Array.isArray(db.stores)) throw 0;
    for (const store of db.stores) {
      if (typeof store.name !== "string" || !Array.isArray(store.indexes) || !Array.isArray(store.records)) throw 0;
      const inline = keyPath(store) !== undefined;
      for (const record of store.records) {
        if (inline) {
          if (own(record, "key") || own(record, "keyEncoded")) throw 0;
        } else {
          record.key = decode(record, "key");
        }
        record.value = decode(record, "value");
        count++;
      }
    }
  } catch {
    return {failure: "invalid"};
  }
  if ((await indexedDB.databases()).some(({name}) => name === db.name)) return {failure: "exists", count};
  if (!apply) return {count};
  return await new Promise((resolve) => {
    let failure = "";
    let created = false;
    const request = indexedDB.open(db.name, db.version);
    request.onblocked = () => { failure = "exists"; resolve({failure, count}); };
    request.onerror = () => resolve({failure: failure || "aborted", count});
    request.onsuccess = () => {
      request.result.close();
      resolve(created ? {count} : {failure: "exists", count});
    };
    request.onupgradeneeded = (event) => {
      const tx = request.transaction;
      if (failure || event.oldVersion !== 0) {
        failure = "exists";
        tx.abort();
        return;
      }
      created = true;
      try {
        for (const store of db.stores) {
          const destination = request.result.createObjectStore(store.name, {keyPath: keyPath(store), autoIncrement: store.autoIncrement});
          for (const index of store.indexes) {
            destination.createIndex(index.name, keyPath(index), {unique: index.unique, multiEntry: index.multiEntry});
          }
          for (const record of store.records) {
            if (own(record, "key")) destination.add(record.value, record.key);
            else destination.add(record.value);
          }
        }
      } catch {
        tx.abort();
      }
    };
  });
})()`
