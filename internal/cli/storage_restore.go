package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) newStorageRestoreCommand() *cobra.Command {
	var targetID, path string
	var apply bool
	cmd := &cobra.Command{
		Use:   "restore <localStorage|sessionStorage>",
		Short: "Preview or merge a local Web Storage snapshot into an exact target",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			backend, err := normalizeWebStorageBackend(args[0])
			if err != nil {
				return err
			}
			targetID = strings.TrimSpace(targetID)
			if targetID == "" || path == "" {
				return commandError("usage", "usage", "storage restore requires --from and an exact --target ID", ExitUsage, nil)
			}
			origin, entries, err := readWebStorageRestore(path, backend)
			if err != nil {
				return commandError("invalid_storage_snapshot", "usage", err.Error(), ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, target, err := a.attachPageSession(ctx, targetID, "", "")
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			if target.TargetID != targetID {
				return targetNotFound("storage restore requires the exact page target ID")
			}
			var frames frameTreeResponse
			if err := execSessionJSON(ctx, session, "Page.getFrameTree", map[string]any{}, &frames); err != nil {
				return targetStageError(ctx, targetID, "frame_tree", "storage restore", err, nil)
			}
			if frames.FrameTree == nil || frames.FrameTree.Frame == nil || frames.FrameTree.Frame.ID == "" {
				return targetNotFound("storage restore could not identify the main frame")
			}
			contextID, err := createIsolatedWorld(ctx, session, frames.FrameTree.Frame.ID)
			if err != nil {
				return targetStageError(ctx, targetID, "execution_context", "storage restore", err, nil)
			}
			pending := entries[:0]
			if apply {
				pending = entries
			}
			input, err := json.Marshal(pending)
			if err != nil {
				return err
			}
			expression := fmt.Sprintf(`(() => {
				if (location.origin !== %s) return {origin_matches: false, applied: 0};
				let applied = 0;
				try {
					const storage = window.%s;
					for (const {key, value} of %s) {
						storage.setItem(key, value);
						applied++;
					}
					return {origin_matches: true, applied};
				} catch {
					return {origin_matches: true, applied, failed: true};
				}
			})()`, jsStringLiteral(origin), backend.JSName, input)
			var result struct {
				OriginMatches bool `json:"origin_matches"`
				Applied       int  `json:"applied"`
				Failed        bool `json:"failed"`
			}
			if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "storage restore", &result); err != nil {
				return err
			}
			report := map[string]any{
				"ok": result.OriginMatches && !result.Failed, "target_id": targetID,
				"origin": origin, "backend": backend.Output, "dry_run": !apply,
				"entries": len(entries), "applied": result.Applied,
			}
			if !result.OriginMatches {
				return commandErrorWithData("storage_origin_mismatch", "check_failed", "page origin differs from the snapshot origin", ExitCheckFailed, nil, report)
			}
			if result.Failed {
				return commandErrorWithData("storage_restore_failed", "check_failed", "browser rejected a Web Storage operation", ExitCheckFailed, nil, report)
			}
			return a.render(ctx, fmt.Sprintf("storage restore applied %d of %d entries", result.Applied, len(entries)), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "exact destination page target ID")
	cmd.Flags().StringVar(&path, "from", "", "unredacted cdp storage snapshot file")
	cmd.Flags().BoolVar(&apply, "apply", false, "write captured keys to the selected backend (default is preview)")
	return cmd
}

type storageRestoreEntry struct {
	Key   *string `json:"key"`
	Value *string `json:"value"`
}

func readWebStorageRestore(path string, backend webStorageBackend) (string, []storageRestoreEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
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
	if !file.OK || file.Storage.Redact != "none" || !slices.Contains(file.Storage.Include, backend.Output) {
		return "", nil, fmt.Errorf("restore requires an unredacted storage snapshot that includes %s", backend.Output)
	}
	origin := file.Snapshot.Origin
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") {
		return "", nil, fmt.Errorf("restore requires an HTTP or HTTPS origin")
	}
	area := file.Snapshot.LocalStorage
	if backend.Output == "sessionStorage" {
		area = file.Snapshot.SessionStorage
	}
	if area.Error != "" || area.Entries == nil || area.Count != len(area.Entries) {
		return "", nil, fmt.Errorf("snapshot has incomplete %s entries", backend.Output)
	}
	seen := make(map[string]bool, len(area.Entries))
	for _, entry := range area.Entries {
		if entry.Key == nil || entry.Value == nil || seen[*entry.Key] {
			return "", nil, fmt.Errorf("snapshot has a missing or duplicate %s key or value", backend.Output)
		}
		seen[*entry.Key] = true
	}
	return origin, area.Entries, nil
}
