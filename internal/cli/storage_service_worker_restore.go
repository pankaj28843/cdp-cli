package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func (a *app) newStorageServiceWorkerRestoreCommand() *cobra.Command {
	var path, target, scope, workerType string
	var apply bool
	cmd := &cobra.Command{
		Use: "service-workers", Short: "Preview or restore one captured service worker registration",
		Long:    "Register the captured active worker's current script at the saved scope on the same origin. Chrome does not expose the saved script type, so specify classic or module. The script must still be served at its original URL. Registration does not wait for activation.",
		Example: "  cdp storage restore service-workers --from snapshot.local.json --target PAGE_ID --scope https://example.com/ --type classic --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			help := []string{"cdp storage restore service-workers --help"}
			if path == "" || target == "" || scope == "" || (workerType != "classic" && workerType != "module") {
				return commandError("usage", "usage", "Pass --from, --target, --scope, and --type classic or module.", ExitUsage, help)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return commandError("invalid_service_worker_snapshot", "usage", err.Error(), ExitUsage, help)
			}
			var file struct {
				Snapshot storageSnapshot `json:"snapshot"`
				Storage  struct {
					Redact string `json:"redact"`
				} `json:"storage"`
			}
			var registration *serviceWorkerRegistration
			if json.Unmarshal(data, &file) == nil && file.Storage.Redact == "none" && file.Snapshot.Origin != "" {
				for i := range file.Snapshot.ServiceWorkers {
					row := &file.Snapshot.ServiceWorkers[i]
					if row.ScopeURL == scope {
						registration = row
						break
					}
				}
			}
			if registration == nil || registration.Active == nil || registration.Active.ScriptURL == "" {
				return commandError("invalid_service_worker_snapshot", "usage", "Export with cdp storage export --include service-workers --redact none after the selected scope has an active worker.", ExitUsage, []string{"cdp storage export --help"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, _, contextID, err := a.attachStorageRestore(ctx, target)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			script := registration.Active.ScriptURL
			expression := fmt.Sprintf(`(async () => {
				const origin = %s, scopeURL = %s, scriptURL = %s;
				if (!URL.canParse(scopeURL) || !URL.canParse(scriptURL)) return "origin_mismatch";
				const scope = new URL(scopeURL), script = new URL(scriptURL);
				if (location.origin !== origin || scope.origin !== origin || script.origin !== origin) return "origin_mismatch";
				if (!["https:", "http:"].includes(scope.protocol) || script.protocol !== scope.protocol) return "origin_mismatch";
				if (!navigator.serviceWorker) return "unavailable";
				if (%t) {
					try {
						await navigator.serviceWorker.register(script.href, {scope: scope.href, type: %s, updateViaCache: %s || "imports"});
					} catch {
						return "registration_rejected";
					}
				}
				return "";
			})()`, jsStringLiteral(file.Snapshot.Origin), jsStringLiteral(scope), jsStringLiteral(script), apply, jsStringLiteral(workerType), jsStringLiteral(registration.UpdateViaCache))
			var failure string
			if err := evaluateJSONValueInContext(ctx, session, contextID, expression, "service worker restore", &failure); err != nil {
				return err
			}
			if failure != "" {
				message := "Check that the target, saved scope, and saved script use the same origin. Preview again without --apply."
				switch failure {
				case "unavailable":
					message = "Select a secure page on the saved origin with service workers enabled and preview again."
				case "registration_rejected":
					message = "Chrome rejected registration. Check that the saved script is served at its original URL with a JavaScript MIME type, that --type matches, and that the server permits the saved scope."
				}
				return commandError("service_worker_"+failure, "check_failed", message, ExitCheckFailed, []string{"cdp storage service-workers list --help"})
			}
			return a.render(ctx, fmt.Sprintf("service-workers\tscope=%s applied=%t", scope, apply), map[string]any{
				"ok": true, "dry_run": !apply, "applied": apply, "scope_url": scope, "script_url": script, "type": workerType,
			})
		},
	}
	cmd.Flags().StringVar(&path, "from", "", "unredacted storage snapshot file")
	cmd.Flags().StringVar(&target, "target", "", "exact destination page target ID")
	cmd.Flags().StringVar(&scope, "scope", "", "exact registration scope URL saved in the snapshot")
	cmd.Flags().StringVar(&workerType, "type", "", "script type: classic or module")
	cmd.Flags().BoolVar(&apply, "apply", false, "register the worker (default is preview)")
	return cmd
}
