package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

func (a *app) newStorageRestoreCommand() *cobra.Command {
	var targetID, path string
	var only []string
	var apply, replace bool
	cmd := &cobra.Command{
		Use:     "restore [localStorage|sessionStorage]",
		Aliases: []string{"import"},
		Short:   "Preview or restore application storage into an exact page target",
		Example: "  cdp storage restore localStorage --target PAGE_ID --from snapshot.local.json --json\n  cdp storage restore --only localStorage,sessionStorage --target PAGE_ID --from snapshot.local.json --json",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			names := args
			if cmd.Flags().Changed("only") {
				if len(args) != 0 || len(only) == 0 {
					return commandError("usage", "usage", "Select Web Storage with either a positional backend or --only localStorage,sessionStorage.", ExitUsage, []string{"cdp storage restore --help"})
				}
				names = only
			}
			if len(names) == 0 {
				return commandError("usage", "usage", "Select localStorage or sessionStorage, or pass --only localStorage,sessionStorage.", ExitUsage, []string{"cdp storage restore --help"})
			}
			var backends []webStorageBackend
			for _, name := range names {
				backend, err := normalizeWebStorageBackend(name)
				if err != nil {
					return err
				}
				if !slices.Contains(backends, backend) {
					backends = append(backends, backend)
				}
			}
			targetID = strings.TrimSpace(targetID)
			if targetID == "" || path == "" {
				return commandError("usage", "usage", "storage restore requires --from and an exact --target ID", ExitUsage, []string{"cdp storage restore --help"})
			}
			origin, areas, err := readWebStorageRestore(path, backends)
			if err != nil {
				return commandError("invalid_storage_snapshot", "usage", err.Error(), ExitUsage, []string{"cdp storage snapshot --help"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, _, contextID, err := a.attachStorageRestore(ctx, targetID)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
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
			var result struct {
				OriginMatches    bool `json:"origin_matches"`
				Applied          int  `json:"applied"`
				Removed          int  `json:"removed"`
				RemoveCandidates int  `json:"remove_candidates"`
				Failed           bool `json:"failed"`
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
				selected := make([]string, 0, len(backends))
				for _, backend := range backends {
					selected = append(selected, backend.Output)
				}
				report["backends"] = selected
			}
			if !result.OriginMatches {
				return commandErrorWithData("storage_origin_mismatch", "check_failed", "Choose a destination page on "+origin+" and retry with its exact --target ID.", ExitCheckFailed, []string{"cdp pages --json"}, report)
			}
			if result.Failed {
				return commandErrorWithData("storage_restore_failed", "check_failed", "Check the applied and removed counts before retrying. If the destination is out of quota, free space and retry with the same snapshot.", ExitCheckFailed, []string{"cdp storage list --help"}, report)
			}
			human := fmt.Sprintf("storage restore applied %d of %d entries", result.Applied, total)
			if replace {
				human += fmt.Sprintf(", removed %d of %d extra entries", result.Removed, result.RemoveCandidates)
			}
			return a.render(ctx, human, report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "exact destination page target ID")
	cmd.Flags().StringVar(&path, "from", "", "unredacted cdp storage snapshot file")
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the restore (default is preview)")
	cmd.Flags().BoolVar(&replace, "replace", false, "remove destination keys absent from the snapshot after captured writes succeed")
	cmd.Flags().StringSliceVar(&only, "only", nil, "comma-separated Web Storage backends to restore")
	indexedDB := a.newStorageIndexedDBRestoreCommand()
	indexedDB.Use = "indexeddb"
	indexedDB.Example = "  cdp storage restore indexeddb --target PAGE_ID --from snapshot.local.json --apply --json"
	cmd.AddCommand(indexedDB)
	return cmd
}

type storageRestoreEntry struct {
	Key   *string `json:"key"`
	Value *string `json:"value"`
}

func readWebStorageRestore(path string, backends []webStorageBackend) (string, map[string][]storageRestoreEntry, error) {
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
		seen := make(map[string]bool, len(area.Entries))
		for _, entry := range area.Entries {
			if entry.Key == nil || entry.Value == nil || seen[*entry.Key] {
				return "", nil, fmt.Errorf("snapshot has a missing or duplicate %s key or value", backend.Output)
			}
			seen[*entry.Key] = true
		}
		areas[backend.JSName] = area.Entries
	}
	return origin, areas, nil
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
