package cli

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) newPermissionsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "permissions", Short: "Grant or reset browser permissions"}
	cmd.PersistentFlags().String("browser-context", "", "apply to this isolated browser context (default: connected browser's default context)")
	cmd.AddCommand(a.newPermissionsSetCommand("grant", "Grant browser permissions for an origin"))
	cmd.AddCommand(a.newPermissionsSetCommand("set", "Set browser permission state for an origin"))
	cmd.AddCommand(a.newPermissionsResetCommand())
	return cmd
}

func (a *app) newPermissionsSetCommand(action, short string) *cobra.Command {
	var origin, setting string
	example := "  cdp permissions " + action + " notifications --origin https://example.com --browser-context CONTEXT_ID --json"
	if action == "set" {
		example += " --setting denied"
	}
	cmd := &cobra.Command{
		Use:     action + " <permission>...",
		Short:   short,
		Example: example,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, err := permissionContext(cmd)
			if err != nil {
				return err
			}
			normalizedOrigin, err := normalizePermissionOrigin(origin)
			if err != nil {
				return err
			}
			normalizedSetting, err := normalizePermissionSetting(setting)
			if err != nil {
				return err
			}
			permissions, err := normalizePermissionNames(args)
			if err != nil {
				return err
			}

			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			report, err := a.permissionsSetReport(ctx, action, permissions, normalizedOrigin, normalizedSetting, scope)
			if err != nil {
				return err
			}
			human := fmt.Sprintf("set permissions\t%s\t%s", normalizedSetting, strings.Join(permissions, ","))
			if action == "grant" {
				human = fmt.Sprintf("granted permissions\t%s", strings.Join(permissions, ","))
			}
			return a.render(ctx, human, report)
		},
	}
	cmd.Flags().StringVar(&origin, "origin", "", "HTTP(S) origin for the override, for example https://example.com")
	if action == "set" {
		cmd.Flags().StringVar(&setting, "setting", "", "permission setting: granted, denied, or prompt")
	} else {
		setting = "granted"
	}
	return cmd
}

func (a *app) newPermissionsResetCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "reset",
		Short:   "Reset browser permission overrides",
		Example: "  cdp permissions reset --browser-context CONTEXT_ID --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			scope, err := permissionContext(cmd)
			if err != nil {
				return err
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, err := a.daemonRuntimeClient(ctx)
			if err != nil {
				return commandError("connection_not_configured", "connection", err.Error(), ExitConnection, a.connectionRemediationCommands())
			}
			if err := client.Call(ctx, "Browser.resetPermissions", scope.params(), nil); err != nil {
				return commandError("connection_failed", "connection", fmt.Sprintf("reset permissions: %v", err), ExitConnection, []string{"cdp protocol describe Browser.resetPermissions --json", "cdp doctor --json"})
			}
			report := map[string]any{
				"ok": true,
				"permissions": scope.report(map[string]any{
					"action":            "reset",
					"method":            "Browser.resetPermissions",
					"reset_all_origins": true,
				}),
				"next_commands": []string{"cdp permissions grant notifications --origin https://example.com" + scope.flag() + " --json"},
			}
			return a.render(ctx, "permissions reset", report)
		},
	}
}

func (a *app) permissionsSetReport(ctx context.Context, action string, permissions []string, origin, setting string, scope permissionScope) (map[string]any, error) {
	client, err := a.daemonRuntimeClient(ctx)
	if err != nil {
		return nil, commandError("connection_not_configured", "connection", err.Error(), ExitConnection, a.connectionRemediationCommands())
	}
	reset := "cdp permissions reset" + scope.flag() + " --json"
	rows := make([]map[string]any, 0, len(permissions))
	params := scope.params()
	params["setting"] = setting
	params["origin"] = origin
	for _, permission := range permissions {
		params["permission"] = map[string]any{"name": permission}
		if err := client.Call(ctx, "Browser.setPermission", params, nil); err != nil {
			return nil, commandError("connection_failed", "connection", fmt.Sprintf("set permission %s=%s for %s: %v", permission, setting, origin, err), ExitConnection, []string{"cdp protocol describe Browser.setPermission --json", reset})
		}
		rows = append(rows, map[string]any{
			"name":    permission,
			"setting": setting,
			"origin":  origin,
			"method":  "Browser.setPermission",
		})
	}
	return map[string]any{
		"ok": true,
		"permissions": scope.report(map[string]any{
			"action":        action,
			"origin":        origin,
			"setting":       setting,
			"permissions":   rows,
			"reset_command": reset,
		}),
		"next_commands": []string{reset, "cdp protocol describe Browser.setPermission --json"},
	}, nil
}

type permissionScope string

func permissionContext(cmd *cobra.Command) (permissionScope, error) {
	flag := cmd.Flag("browser-context")
	id := strings.TrimSpace(flag.Value.String())
	if flag.Changed && id == "" {
		return "", commandError("usage", "usage", "--browser-context requires a nonempty isolated context ID", ExitUsage, []string{"cdp permissions --help"})
	}
	return permissionScope(id), nil
}

func (scope permissionScope) params() map[string]any {
	params := map[string]any{}
	if scope != "" {
		params["browserContextId"] = string(scope)
	}
	return params
}

func (scope permissionScope) flag() string {
	if scope == "" {
		return ""
	}
	return " --browser-context " + shellQuote(string(scope))
}

func (scope permissionScope) report(fields map[string]any) map[string]any {
	fields["browser_scoped"] = scope == ""
	if scope == "" {
		fields["warnings"] = []string{
			"permissions are browser/profile scoped; prefer --browser-mode headless for disposable automation",
			"cdp permissions reset clears permission overrides for all origins in the selected browser runtime",
		}
	} else {
		fields["browser_context_id"] = string(scope)
		fields["warnings"] = []string{"cdp permissions reset clears permission overrides for all origins in the selected isolated context"}
	}
	return fields
}

func normalizePermissionOrigin(raw string) (string, error) {
	origin := strings.TrimSpace(raw)
	if origin == "" {
		return "", commandError("usage", "usage", "--origin is required", ExitUsage, []string{"cdp permissions grant notifications --origin https://example.com --json"})
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", commandError("usage", "usage", "--origin must be an absolute HTTP(S) origin", ExitUsage, []string{"cdp permissions grant geolocation --origin https://example.com --json"})
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", commandError("usage", "usage", "--origin must use http or https", ExitUsage, []string{"cdp permissions grant notifications --origin https://example.com --json"})
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func normalizePermissionSetting(raw string) (string, error) {
	setting := strings.ToLower(strings.TrimSpace(raw))
	switch setting {
	case "granted", "denied", "prompt":
		return setting, nil
	default:
		return "", commandError("usage", "usage", "--setting must be granted, denied, or prompt", ExitUsage, []string{"cdp permissions set notifications --setting denied --origin https://example.com --json"})
	}
}

func normalizePermissionNames(args []string) ([]string, error) {
	permissions := make([]string, 0, len(args))
	for _, arg := range args {
		permission := strings.TrimSpace(arg)
		if permission == "" {
			continue
		}
		permissions = append(permissions, permission)
	}
	if len(permissions) == 0 {
		return nil, commandError("usage", "usage", "at least one permission is required", ExitUsage, []string{"cdp permissions grant notifications --origin https://example.com --json"})
	}
	return permissions, nil
}
