package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func (a *app) newWorkflowConsoleErrorsCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	var targetIndex int
	var dryRun bool
	var wait time.Duration
	var limit int
	cmd := &cobra.Command{
		Use:     "console-errors",
		Short:   "Summarize console errors and warnings",
		Example: "  cdp workflow console-errors --dry-run --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
				return err
			}
			if wait < 0 || limit < 0 {
				return commandError("usage", "usage", "--wait and --limit must be non-negative", ExitUsage, []string{"cdp workflow console-errors --wait 2s --json"})
			}
			if dryRun {
				return a.renderDiagnosticPlan(cmd, "", targetIndex, wait, []string{"Runtime.enable", "Log.enable"}, []string{"Summarize console errors and warnings"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			ctx, commands := withDiagnosticCommandLog(ctx)
			client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			messages, truncated, err := collectConsoleMessages(ctx, client, session.SessionID, wait, limit, true, nil)
			if err != nil {
				return commandError(
					"connection_failed",
					"connection",
					fmt.Sprintf("capture console errors target %s: %v", target.TargetID, err),
					ExitConnection,
					[]string{"cdp pages --json", "cdp doctor --json"},
				)
			}
			lines := consoleMessageLines(messages)
			_ = session.Close(ctx)
			report := map[string]any{
				"ok":       true,
				"target":   pageRow(target),
				"messages": messages,
				"workflow": map[string]any{
					"name":      "console-errors",
					"count":     len(messages),
					"wait":      durationString(wait),
					"limit":     limit,
					"truncated": truncated,
					"next_commands": []string{
						"cdp console --errors --wait 2s --json",
						"cdp screenshot --out tmp/page.png --json",
					},
				},
			}
			report["executed_commands"] = commands.snapshot()
			addWorkflowTargetIndex(report, targetIndex)
			return a.render(ctx, strings.Join(lines, "\n"), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the planned operations without connecting to Chrome")
	cmd.Flags().DurationVar(&wait, "wait", time.Second, "how long to collect console/log events")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum number of messages to return; use 0 for no limit")
	return cmd
}

func (a *app) newWorkflowNetworkFailuresCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	var targetIndex int
	var dryRun bool
	var wait time.Duration
	var limit int
	cmd := &cobra.Command{
		Use:     "network-failures",
		Short:   "Summarize failed and HTTP error network requests",
		Example: "  cdp workflow network-failures --dry-run --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
				return err
			}
			if wait < 0 || limit < 0 {
				return commandError("usage", "usage", "--wait and --limit must be non-negative", ExitUsage, []string{"cdp workflow network-failures --wait 2s --json"})
			}
			if dryRun {
				return a.renderDiagnosticPlan(cmd, "", targetIndex, wait, []string{"Network.enable"}, []string{"Summarize failed requests"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			ctx, commands := withDiagnosticCommandLog(ctx)
			client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			requests, truncated, err := collectNetworkRequests(ctx, client, session.SessionID, wait, limit, true)
			if err != nil {
				return commandError(
					"connection_failed",
					"connection",
					fmt.Sprintf("capture network failures target %s: %v", target.TargetID, err),
					ExitConnection,
					[]string{"cdp pages --json", "cdp doctor --json"},
				)
			}
			lines := networkRequestLines(requests)
			_ = session.Close(ctx)
			report := map[string]any{
				"ok":       true,
				"target":   pageRow(target),
				"requests": requests,
				"workflow": map[string]any{
					"name":      "network-failures",
					"count":     len(requests),
					"wait":      durationString(wait),
					"limit":     limit,
					"truncated": truncated,
					"next_commands": []string{
						"cdp network --failed --wait 2s --json",
						"cdp workflow console-errors --wait 2s --json",
					},
				},
			}
			report["executed_commands"] = commands.snapshot()
			addWorkflowTargetIndex(report, targetIndex)
			return a.render(ctx, strings.Join(lines, "\n"), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the planned operations without connecting to Chrome")
	cmd.Flags().DurationVar(&wait, "wait", time.Second, "how long to collect network events")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum number of requests to return; use 0 for no limit")
	return cmd
}
