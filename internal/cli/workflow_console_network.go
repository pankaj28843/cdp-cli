package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/artifacts"
	"github.com/spf13/cobra"
)

func (a *app) newWorkflowConsoleErrorsCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	var targetIndex int
	var dryRun bool
	var wait, since time.Duration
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
			if wait < 0 || since < 0 || limit < 0 {
				return commandError("usage", "usage", "--wait, --since, and --limit must be non-negative", ExitUsage, []string{"cdp workflow console-errors --wait 2s --json"})
			}
			if dryRun {
				actions := []string{"Summarize console errors and warnings"}
				if since > 0 {
					actions[0] += " since " + durationString(since) + " before collection"
				}
				return a.renderDiagnosticPlan(cmd, "", targetIndex, wait, []string{"Runtime.enable", "Log.enable"}, actions)
			}
			var notBefore time.Time
			if since > 0 {
				notBefore = time.Now().Add(-since)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			ctx, commands := withDiagnosticCommandLog(ctx)
			client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			messages, truncated, err := collectConsoleMessages(ctx, client, session.SessionID, wait, limit, true, nil, notBefore)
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
			if since > 0 {
				report["since"] = durationString(since)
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
	cmd.Flags().DurationVar(&since, "since", 0, "include errors and warnings from this duration before collection, within Chrome’s retained history")
	return cmd
}

func (a *app) newWorkflowNetworkFailuresCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	var targetIndex int
	var dryRun, includeResponseBodies bool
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
				actions := []string{"Summarize failed requests"}
				if includeResponseBodies {
					actions = append(actions, "Network.getResponseBody", "Write bounded HTTP error bodies to a private temporary directory")
				}
				return a.renderDiagnosticPlan(cmd, "", targetIndex, wait, []string{"Network.enable"}, actions)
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
			if includeResponseBodies {
				const bodyCountLimit, bodySizeLimit = 20, 256 * 1024
				records := make([]networkCaptureRecord, 0, bodyCountLimit)
				attempted := 0
				for _, request := range requests {
					if attempted == bodyCountLimit || ctx.Err() != nil {
						break
					}
					if request.Status < 400 {
						continue
					}
					attempted++
					record := networkCaptureRecord{ID: request.ID, URL: request.URL, MimeType: request.MimeType}
					_ = enrichResponseBody(ctx, client, session.SessionID, &record, bodySizeLimit)
					if record.Body != nil && record.Body.Text != "" {
						records = append(records, record)
					}
				}
				report["body_artifacts"] = []map[string]any{}
				if len(records) > 0 {
					dir, err := os.MkdirTemp("", "cdp-network-bodies-")
					if err != nil {
						return fmt.Errorf("create private response body directory: %w", err)
					}
					safety := artifacts.NewRedactor(artifacts.ModeNone).Metadata(true, "Response bodies may contain private data. Keep these files local.")
					bodies, _, err := writeNetworkBodyArtifacts(dir, records, bodyCountLimit, safety)
					if err != nil {
						_ = os.RemoveAll(dir)
						return err
					}
					report["body_artifacts"] = bodies
					for _, body := range bodies {
						lines = append(lines, fmt.Sprintf("Response body %s: %s", body["request_id"], body["path"]))
					}
				}
			}
			_ = session.Close(ctx)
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
	cmd.Flags().BoolVar(&includeResponseBodies, "include-response-bodies", false, "save up to 20 HTTP error bodies as private temporary files (256 KiB each)")
	return cmd
}
