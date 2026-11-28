package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) newStorageIndexedDBRestoreCommand() *cobra.Command {
	var targetID, path string
	var apply, replace bool
	cmd := &cobra.Command{
		Use:     "restore",
		Short:   "Preview or restore an IndexedDB dump into an existing store",
		Long:    "Restore a JSON-lossless IndexedDB dump into the named database and store on a matching origin. Apply merges records in one transaction. Replace clears the store in the same transaction and requires a complete dump.",
		Example: "  cdp storage indexeddb restore --target PAGE_ID --from records.local.json --apply --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			targetID = strings.TrimSpace(targetID)
			if targetID == "" || path == "" {
				return commandError("usage", "usage", "IndexedDB restore requires --from and an exact --target ID", ExitUsage, nil)
			}
			dump, err := readIndexedDBRestore(path, replace)
			if err != nil {
				return commandError("invalid_indexeddb_dump", "usage", err.Error(), ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, target, contextID, err := a.attachStorageRestore(ctx, targetID)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			var result struct {
				Failure  string `json:"failure"`
				Existing int    `json:"existing"`
			}
			expression, err := indexedDBRestoreExpression(dump, apply, replace)
			if err != nil {
				return err
			}
			if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "indexeddb restore", &result); err != nil {
				return err
			}
			applied := 0
			if apply && result.Failure == "" {
				applied = dump.Count
			}
			report := map[string]any{"ok": result.Failure == "", "target": pageRow(target), "storage": map[string]any{
				"operation": "restore", "origin": dump.Origin, "database": dump.Database, "store": dump.Store,
				"dry_run": !apply, "replace": replace, "count": dump.Count, "applied": applied, "existing": result.Existing,
			}}
			switch result.Failure {
			case "":
				return a.render(ctx, fmt.Sprintf("indexeddb restore applied %d of %d records", applied, dump.Count), report)
			case "origin":
				return commandErrorWithData("storage_origin_mismatch", "check_failed", "page origin differs from the dump origin", ExitCheckFailed, nil, report)
			case "store":
				return commandErrorWithData("indexeddb_store_unavailable", "check_failed", "destination database or object store is unavailable", ExitCheckFailed, nil, report)
			default:
				return commandErrorWithData("indexeddb_restore_aborted", "check_failed", "IndexedDB transaction aborted; check stored keys, store key path, and index constraints", ExitCheckFailed, nil, report)
			}
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "exact destination page target ID")
	cmd.Flags().StringVar(&path, "from", "", "JSON artifact from storage indexeddb dump")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the restore (default is preview)")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace the destination records using a complete dump")
	return cmd
}

func readIndexedDBRestore(path string, replace bool) (indexedDBOperationResult, error) {
	var file struct {
		OK      bool                     `json:"ok"`
		Storage indexedDBOperationResult `json:"storage"`
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return file.Storage, err
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return file.Storage, fmt.Errorf("decode IndexedDB dump: %w", err)
	}
	dump := file.Storage
	if !file.OK || dump.Operation != "dump" || dump.JSONLossless == nil || !*dump.JSONLossless ||
		dump.Database == "" || dump.Store == "" || dump.Count != len(dump.Records) ||
		(!strings.HasPrefix(dump.Origin, "https://") && !strings.HasPrefix(dump.Origin, "http://")) {
		return dump, fmt.Errorf("restore requires a JSON-lossless IndexedDB dump with an HTTP or HTTPS origin")
	}
	if replace && (dump.HasMore || dump.NextCursor != "" || dump.Cursor != "" || dump.Offset != 0) {
		return dump, fmt.Errorf("replacement requires a complete dump; start from the beginning and increase --limit")
	}
	for _, record := range dump.Records {
		if len(record.Key) == 0 || len(record.Value) == 0 {
			return dump, fmt.Errorf("restore requires both a key and a value for every record")
		}
	}
	return dump, nil
}

func indexedDBRestoreExpression(dump indexedDBOperationResult, apply, replace bool) (string, error) {
	rows := dump.Records
	if !apply {
		rows = nil
	}
	input, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(async () => {
  if (location.origin !== %s) return {failure: "origin"};
  %s
  const storeName = %s;
  const apply = %t;
  const replace = %t;
  let db;
  try {
    db = await openDB(%s);
    ensureStore(db, storeName);
  } catch {
    db?.close();
    return {failure: "store"};
  }
  try {
    const transaction = db.transaction(storeName, apply ? "readwrite" : "readonly");
    const done = new Promise(resolve => {
      transaction.oncomplete = () => resolve(true);
      transaction.onabort = () => resolve(false);
    });
    const store = transaction.objectStore(storeName);
    const count = store.count();
    try {
      if (apply) {
        if (replace) store.clear();
        for (const {key, value} of (JSON.parse(%s) || [])) {
          const request = store.keyPath === null ? store.put(value, key) : store.put(value);
          request.onsuccess = () => {
            try {
              if (indexedDB.cmp(request.result, key) !== 0) transaction.abort();
            } catch {
              transaction.abort();
            }
          };
        }
      }
    } catch {
      transaction.abort();
    }
    if (!(await done)) return {failure: "aborted"};
    return {existing: count.result};
  } finally {
    db.close();
  }
})()`, jsStringLiteral(dump.Origin), indexedDBOperationHelpers(), jsStringLiteral(dump.Store), apply, replace,
		jsStringLiteral(dump.Database), jsStringLiteral(string(input))), nil
}
