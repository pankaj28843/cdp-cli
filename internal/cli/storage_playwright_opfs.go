package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

type playwrightOPFSEntry struct {
	Path   string  `json:"path"`
	Type   string  `json:"type"`
	Base64 *string `json:"base64,omitempty"`
}

func decodePlaywrightOPFS(data []byte, origin string) ([]playwrightOPFSEntry, error) {
	var state struct {
		Origins []struct {
			Origin string
			OPFS   []playwrightOPFSEntry
		}
	}
	var entries []playwrightOPFSEntry
	if json.Unmarshal(data, &state) != nil {
		return nil, fmt.Errorf("Cannot read Playwright storage state.")
	}
	for _, item := range state.Origins {
		if item.Origin == origin {
			if entries != nil || item.OPFS == nil {
				return nil, fmt.Errorf("Playwright state needs exactly one OPFS array for the selected origin.")
			}
			entries = item.OPFS
		}
	}
	return entries, validatePlaywrightOPFS(entries)
}

func validatePlaywrightOPFS(entries []playwrightOPFSEntry) error {
	if entries == nil || len(entries) > 500 {
		return fmt.Errorf("Playwright state needs an OPFS array with up to 500 entries for the selected origin.")
	}
	paths := make(map[string]string, len(entries))
	total := 0
	for _, entry := range entries {
		for _, part := range strings.Split(entry.Path, "/") {
			if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\\x00") {
				return fmt.Errorf("Playwright OPFS contains an invalid path.")
			}
		}
		if paths[entry.Path] != "" {
			return fmt.Errorf("Playwright OPFS contains a duplicate path.")
		}
		paths[entry.Path] = entry.Type
		switch entry.Type {
		case "file":
			if entry.Base64 != nil && len(*entry.Base64) <= base64.StdEncoding.EncodedLen(8*1024*1024-total) {
				if content, err := base64.StdEncoding.Strict().DecodeString(*entry.Base64); err == nil && len(content) <= 8*1024*1024-total {
					total += len(content)
					continue
				}
			}
		case "directory":
			if entry.Base64 == nil {
				continue
			}
		}
		return fmt.Errorf("Playwright OPFS contains an invalid entry or exceeds 8 MiB.")
	}
	for _, entry := range entries {
		parent := entry.Path
		for {
			slash := strings.LastIndexByte(parent, '/')
			if slash < 0 {
				break
			}
			parent = parent[:slash]
			if paths[parent] == "file" {
				return fmt.Errorf("Playwright OPFS contains a file used as a directory.")
			}
		}
	}
	return nil
}

const playwrightOPFSExpression = `(async () => {
  const entries = [];
  let fileBytes = 0;
  const pending = [[await navigator.storage.getDirectory(), ""]];
  while (pending.length) {
    const [directory, parent] = pending.pop();
    for await (const [name, handle] of directory.entries()) {
      if (entries.length >= 500) throw new Error("OPFS export exceeds 500 entries");
      const path = parent + name;
      if (handle.kind === "directory") {
        entries.push({path, type: "directory"});
        pending.push([handle, path + "/"]);
        continue;
      }
      const file = await handle.getFile();
      fileBytes += file.size;
      if (fileBytes > 8 * 1024 * 1024) throw new Error("OPFS export exceeds 8 MiB");
      const bytes = new Uint8Array(await file.arrayBuffer());
      let binary = "";
      for (let offset = 0; offset < bytes.length; offset += 8192) {
        binary += String.fromCharCode(...bytes.subarray(offset, offset + 8192));
      }
      entries.push({path, type: "file", base64: btoa(binary)});
    }
  }
  entries.sort((a, b) => a.path < b.path ? -1 : a.path > b.path ? 1 : 0);
  return {origin: location.origin, entries};
})()`

func (a *app) restorePlaywrightOPFS(cmd *cobra.Command, data []byte, origin, targetID string, apply bool) error {
	entries, err := decodePlaywrightOPFS(data, origin)
	if err != nil {
		return commandError("invalid_playwright_opfs", "usage", err.Error(), ExitUsage, []string{"cdp storage import --help"})
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	ctx, cancel := a.browserCommandContext(cmd)
	defer cancel()
	session, _, contextID, err := a.attachStorageRestore(ctx, targetID)
	if err != nil {
		return err
	}
	defer session.Close(ctx)
	var result struct {
		Applied int
		Failure string
	}
	expression := fmt.Sprintf(playwrightOPFSRestoreExpression, jsStringLiteral(origin), jsStringLiteral(string(encoded)), apply)
	if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "Playwright OPFS restore", &result); err != nil {
		return err
	}
	report := map[string]any{
		"ok": result.Failure == "", "target_id": targetID, "origin": origin,
		"backends": []string{"opfs"}, "dry_run": !apply, "entries": 0, "applied": 0,
		"remove_candidates": 0, "removed": 0,
		"opfs": map[string]int{"count": len(entries), "applied": result.Applied},
	}
	switch result.Failure {
	case "origin":
		return commandErrorWithData("storage_origin_mismatch", "check_failed", "Select a destination on the requested origin.", ExitCheckFailed, []string{"cdp pages --json"}, report)
	case "nonempty":
		return commandErrorWithData("playwright_opfs_destination_not_empty", "check_failed", "Choose a fresh isolated context with an empty origin private filesystem.", ExitCheckFailed, []string{"cdp open --help"}, report)
	case "":
		return a.render(ctx, fmt.Sprintf("storage restore applied %d of %d OPFS entries", result.Applied, len(entries)), report)
	default:
		return commandErrorWithData("playwright_opfs_restore_failed", "check_failed", "OPFS restore stopped. Check the applied count and retry in a fresh isolated context.", ExitCheckFailed, []string{"cdp storage import --help"}, report)
	}
}

const playwrightOPFSRestoreExpression = `(async () => {
  const result = {applied: 0, failure: ""};
  if (location.origin !== %s) return {...result, failure: "origin"};
  const entries = JSON.parse(%s);
  const apply = %t;
  try {
    return await navigator.locks.request("cdp-playwright-opfs-restore", async () => {
      const root = await navigator.storage.getDirectory();
      if (!(await root.entries().next()).done) return {...result, failure: "nonempty"};
      if (!apply) return result;
      for (const entry of entries) {
        const parts = entry.path.split("/");
        const name = parts.pop();
        let directory = root;
        for (const part of parts) directory = await directory.getDirectoryHandle(part, {create: true});
        if (entry.type === "directory") {
          await directory.getDirectoryHandle(name, {create: true});
        } else {
          const handle = await directory.getFileHandle(name, {create: true});
          const writer = await handle.createWritable();
          try {
            await writer.write(Uint8Array.from(atob(entry.base64), c => c.charCodeAt(0)));
            await writer.close();
          } catch (error) {
            await writer.abort().catch(() => {});
            throw error;
          }
        }
        result.applied++;
      }
      return result;
    });
  } catch {
    return {...result, failure: "write"};
  }
})()`
