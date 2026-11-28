package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

func (a *app) newWorkflowFormSmokeCommand() *cobra.Command {
	const example = "cdp workflow form-smoke --url https://example.com/login --json"
	var rawURL, selector, outPath string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "form-smoke",
		Short:   "Check submit control actionability on a disposable page",
		Long:    "Open a disposable page and check whether it has one actionable form submit control. Reads control state without supplying input or submitting.",
		Example: "  " + example + "\n  " + example + " --dry-run",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			requested, err := url.Parse(rawURL)
			if err != nil || requested.Hostname() == "" || requested.User != nil || (requested.Scheme != "https" && requested.Scheme != "http") || selector == "" {
				return commandError("usage", "usage", "form-smoke requires an HTTP(S) --url and a nonempty --submit-selector", ExitUsage, []string{example})
			}
			plan := []string{
				"cdp open " + shellQuote(rawURL) + " --json",
				"cdp wait load-state domcontentloaded --target '<owned-id>' --json",
				"cdp click " + shellQuote(selector) + " --target '<owned-id>' --trial --json",
				"cdp page close --target '<owned-id>' --json",
			}
			report := map[string]any{"ok": true, "dry_run": dryRun, "workflow": "form-smoke", "source_commands": plan}
			if dryRun {
				return a.render(cmd.Context(), strings.Join(plan, "\n"), report)
			}

			ctx, cancel := a.commandContextWithDefault(cmd, 30*time.Second)
			defer cancel()
			ctx, commands := withDiagnosticCommandLog(ctx)
			client, closeClient, err := a.browserEventCDPClient(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = closeClient(context.Background()) }()
			target, _, err := a.selectOrCreateDiagnosticPage(ctx, client, rawURL, "form-smoke", 0)
			if err != nil {
				return err
			}
			cleanupGuard := &renderedExtractCleanupGuard{client: client, targetID: target.TargetID, owned: true}
			defer func() { retErr = diagnosticWorkflowErrorWithCleanup("form-smoke", retErr, cleanupGuard.cleanup()) }()
			session, err := cdp.AttachToTargetWithClient(ctx, client, target.TargetID, nil)
			if err != nil {
				return targetStageError(ctx, target.TargetID, "attach", "form-smoke attach", err, []string{"cdp pages --json"})
			}
			defer closeRenderedExtractSession(session, nil)
			if _, err := session.Navigate(ctx, rawURL); err != nil {
				return targetStageError(ctx, target.TargetID, "navigate", "form-smoke navigation", err, []string{example})
			}
			if _, err := waitForLoadStateCondition(ctx, session, 250*time.Millisecond, "domcontentloaded"); err != nil {
				return err
			}
			check, err := evaluateActionabilityWithStrategy(ctx, session, selector, "click", "auto")
			if err != nil {
				return err
			}
			if check.Error != nil {
				return invalidSelectorError(selector, check.Error, example)
			}
			prepareActionability(&check, "click", true, false)
			target.URL, target.Title = check.URL, check.Title
			cleanup := cleanupGuard.cleanup()
			closeRenderedExtractSession(session, nil)
			report["executed_commands"] = commands.snapshot()
			if cleanup.Error != "" {
				return diagnosticWorkflowErrorWithCleanup("form-smoke", nil, cleanup)
			}
			report["ok"] = check.Count == 1 && check.Actionable
			report["target"] = pageRow(target)
			report["actionability"] = check
			report["cleanup"] = cleanup
			next := []string{"cdp workflow verify " + shellQuote(rawURL) + " --json"}
			report["next_commands"] = next
			if outPath != "" {
				path := filepath.Clean(outPath)
				report["artifact"] = map[string]any{"path": path, "type": "workflow-form-smoke"}
				data, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					return fmt.Errorf("marshal form-smoke report: %w", err)
				}
				if err := writeLocalFileAtomic(path, append(data, '\n'), 0o600); err != nil {
					return fmt.Errorf("write form-smoke report: %w", err)
				}
			}
			if check.Count > 1 {
				return commandErrorWithData("ambiguous_submit_control", "check_failed", "submit selector matched multiple controls; refine --submit-selector", ExitCheckFailed, next, report)
			}
			if !check.Actionable {
				return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("click", selector, check), ExitCheckFailed, next, report)
			}
			return a.render(ctx, fmt.Sprintf("form-smoke\t%s\tactionable submit control", target.TargetID), report)
		},
	}
	cmd.Flags().StringVar(&rawURL, "url", "", "HTTP(S) page URL to load in a disposable tab")
	cmd.Flags().StringVar(&selector, "submit-selector", "form button:not([type]), form button[type=submit], form input[type=submit], form input[type=image]", "CSS selector for the expected submit control")
	cmd.Flags().StringVar(&outPath, "out", "", "optional local JSON evidence path")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the command sequence without opening a page")
	return cmd
}
