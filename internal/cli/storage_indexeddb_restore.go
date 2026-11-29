package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) newStorageIndexedDBRestoreCommand() *cobra.Command {
	var targetID, path, playwrightDatabase string
	var apply, replace bool
	cmd := &cobra.Command{
		Use:     "restore",
		Short:   "Preview or restore an IndexedDB dump or Playwright database",
		Long:    "Restore a lossless JSON or structured IndexedDB dump into the named database and store on a matching origin. Apply merges records in one transaction. Replace clears the store in the same transaction and requires a complete dump.",
		Example: "  cdp storage indexeddb restore --target PAGE_ID --from records.local.json --apply --json\n  cdp storage indexeddb restore --target PAGE_ID --from state.local.json --playwright-database app --apply --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			targetID = strings.TrimSpace(targetID)
			if targetID == "" || path == "" {
				return commandError("usage", "usage", "IndexedDB restore requires --from and an exact --target ID", ExitUsage, []string{"cdp storage indexeddb restore --help"})
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return invalidIndexedDBDump(err)
			}
			if cmd.Flags().Changed("playwright-database") {
				if replace {
					return invalidIndexedDBDump(fmt.Errorf("Playwright restore creates a new database. Omit --replace and select a fresh destination context."))
				}
				return a.restorePlaywrightDatabase(cmd, targetID, data, playwrightDatabase, apply)
			}
			dump, err := decodeIndexedDBRestore(data, replace)
			if err != nil {
				return invalidIndexedDBDump(err)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, target, contextID, err := a.attachStorageRestore(ctx, targetID)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			var result indexedDBRestoreResult
			expression, err := indexedDBRestoreExpression(dump, apply, replace)
			if err != nil {
				return err
			}
			if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "indexeddb restore", &result); err != nil {
				return err
			}
			report := map[string]any{"ok": result.Failure == "", "target": pageRow(target), "storage": result.report(dump, apply, replace)}
			if err := result.err(dump.Origin, report); err != nil {
				return err
			}
			return a.render(ctx, fmt.Sprintf("indexeddb restore applied %d of %d records", result.applied(dump, apply), dump.Count), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "exact destination page target ID")
	cmd.Flags().StringVar(&path, "from", "", "JSON artifact from storage indexeddb dump or a snapshot with IndexedDB records")
	cmd.Flags().StringVar(&playwrightDatabase, "playwright-database", "", "create this database from the destination origin in a Playwright state file")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the restore (default is preview)")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace the destination records using a complete dump")
	return cmd
}

type indexedDBRestoreResult struct {
	Failure  string `json:"failure"`
	Existing int    `json:"existing"`
}

func (r indexedDBRestoreResult) applied(dump indexedDBOperationResult, apply bool) int {
	if apply && r.Failure == "" {
		return dump.Count
	}
	return 0
}

func (r indexedDBRestoreResult) report(dump indexedDBOperationResult, apply, replace bool) map[string]any {
	report := map[string]any{
		"operation": "restore", "origin": dump.Origin, "database": dump.Database, "store": dump.Store,
		"dry_run": !apply, "replace": replace, "count": dump.Count, "applied": r.applied(dump, apply), "existing": r.Existing,
	}
	if dump.Bucket != "" {
		report["bucket"] = dump.Bucket
	}
	return report
}

func (r indexedDBRestoreResult) err(origin string, report map[string]any) error {
	switch r.Failure {
	case "":
		return nil
	case "origin":
		return commandErrorWithData("storage_origin_mismatch", "check_failed", "Choose a destination page on "+origin+" and retry with its exact --target ID.", ExitCheckFailed, []string{"cdp pages --json"}, report)
	case "storage_bucket_unavailable", "storage_bucket_missing":
		return commandErrorWithData(r.Failure, "check_failed", "The dump requires an existing named storage bucket. Check cdp storage list --include buckets on the destination page and preview again.", ExitCheckFailed, []string{"cdp storage list --include buckets --target TARGET_ID --json"}, report)
	case "store":
		return commandErrorWithData("indexeddb_store_unavailable", "check_failed", "Open the destination app and let it initialize the database and store before retrying in preview mode.", ExitCheckFailed, []string{"cdp storage indexeddb list --help"}, report)
	default:
		return commandErrorWithData("indexeddb_restore_aborted", "check_failed", "The transaction rolled back. Check that the dump keys match the destination store key path and that the records satisfy its unique indexes before retrying.", ExitCheckFailed, []string{"cdp storage indexeddb list --help"}, report)
	}
}

func invalidIndexedDBDump(err error) error {
	return commandError("invalid_indexeddb_dump", "usage", err.Error(), ExitUsage, []string{"cdp storage indexeddb dump --help"})
}

func decodeIndexedDBRestore(data []byte, replace bool) (indexedDBOperationResult, error) {
	var file struct {
		OK      bool `json:"ok"`
		Storage struct {
			indexedDBOperationResult
			Redact string `json:"redact"`
		} `json:"storage"`
		Snapshot struct {
			Origin string                    `json:"origin"`
			Dump   *indexedDBOperationResult `json:"indexeddb_dump"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return file.Storage.indexedDBOperationResult, fmt.Errorf("decode IndexedDB dump: %w", err)
	}
	dump := file.Storage.indexedDBOperationResult
	if file.Snapshot.Dump != nil {
		dump = *file.Snapshot.Dump
		if file.Storage.Redact != "none" {
			return dump, fmt.Errorf("capture the snapshot again with --redact none before restoring IndexedDB records")
		}
		if dump.Origin != file.Snapshot.Origin {
			return dump, fmt.Errorf("IndexedDB dump origin differs from its snapshot origin")
		}
	}
	if !file.OK || dump.Operation != "dump" || !dump.lossless() ||
		dump.Database == "" || dump.Store == "" || dump.Count != len(dump.Records) ||
		(!strings.HasPrefix(dump.Origin, "https://") && !strings.HasPrefix(dump.Origin, "http://")) {
		return dump, fmt.Errorf("Capture a fresh dump from an HTTP or HTTPS page with both keys and values. Check that json_lossless or structured_lossless is true. Use --structured to capture supported non-JSON values.")
	}
	if replace && !dump.complete() {
		return dump, fmt.Errorf("capture a complete artifact with cdp storage indexeddb dump using a larger --limit and no --cursor or --offset, then retry --replace")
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
	codec, decode := "", "item => item"
	if dump.Encoding == indexedDBStructuredEncoding {
		codec, decode = playwrightIndexedDBTypes+playwrightIndexedDBDecode, "item => decodePlaywrightValue(item, true)"
	}
	return fmt.Sprintf(`(async () => {
  if (location.origin !== %s) return {failure: "origin"};
  %s
  %s
  const decode = %s;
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
        for (const row of (JSON.parse(%s) || [])) {
          const key = decode(row.key);
          const value = decode(row.value);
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
})()`, jsStringLiteral(dump.Origin), storageBucketBinding(dump.Bucket, "indexedDB", "{failure: reason}")+indexedDBOperationHelpers(), codec, decode, jsStringLiteral(dump.Store), apply, replace,
		jsStringLiteral(dump.Database), jsStringLiteral(string(input))), nil
}
