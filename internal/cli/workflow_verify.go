package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

func (a *app) newWorkflowVerifyCommand() *cobra.Command {
	var wait time.Duration
	var limit int
	var outPath string
	var targetIndex int
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "verify [url]",
		Short:   "Inspect a page and collect basic verification evidence",
		Long:    "Inspect a page and collect basic verification evidence. URL-only runs own one disposable page and report bounded exact-target cleanup; --target-index runs retain the caller-owned page.",
		Example: "  cdp workflow verify https://example.test --dry-run --json",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			if wait < 0 {
				return commandError("usage", "usage", "--wait must be non-negative", ExitUsage, []string{"cdp workflow verify 'https://example.com' --wait 2s --json"})
			}
			if limit < 0 {
				return commandError("usage", "usage", "--limit must be non-negative", ExitUsage, []string{"cdp workflow verify 'https://example.com' --limit 50 --json"})
			}
			rawURL, err := diagnosticWorkflowURL(cmd, args, targetIndex, "cdp workflow verify 'https://example.com' --json")
			if err != nil {
				return err
			}
			if dryRun {
				var publish []string
				if outPath != "" {
					publish = []string{"Write verification report to " + shellQuote(outPath)}
				}
				return a.renderDiagnosticPlan(cmd, rawURL, targetIndex, wait, []string{"Runtime.enable", "Log.enable", "Network.enable"}, []string{"Summarize console errors and failed requests"}, publish...)
			}
			fallback := wait + 10*time.Second
			if fallback < 30*time.Second {
				fallback = 30 * time.Second
			}
			ctx, cancel := a.commandContextWithDefault(cmd, fallback)
			defer cancel()
			ctx, commands := withDiagnosticCommandLog(ctx)

			client, closeClient, err := a.browserEventCDPClient(ctx)
			if err != nil {
				return commandError(
					"connection_not_configured",
					"connection",
					err.Error(),
					ExitConnection,
					a.connectionRemediationCommands(),
				)
			}
			closeClientOnce := idempotentContextCloser(closeClient)
			defer func() { _ = closeClientOnce(context.Background()) }()
			target, createdPage, err := a.selectOrCreateDiagnosticPage(ctx, client, rawURL, "verify", targetIndex)
			if err != nil {
				return err
			}
			cleanupGuard := &renderedExtractCleanupGuard{client: client, targetID: target.TargetID, owned: createdPage}

			session, err := cdp.AttachToTargetWithClient(ctx, client, target.TargetID, closeClientOnce)
			if err != nil {
				cleanup := cleanupGuard.cleanup()
				primary := commandError(
					"connection_failed",
					"connection",
					fmt.Sprintf("attach target %s: %v", target.TargetID, err),
					ExitConnection,
					[]string{"cdp pages --json", "cdp doctor --json"},
				)
				closeRenderedExtractSession(nil, closeClientOnce)
				return diagnosticWorkflowErrorWithCleanup("verify", primary, cleanup)
			}
			defer closeRenderedExtractSession(session, nil)
			defer func() {
				retErr = diagnosticWorkflowErrorWithCleanup("verify", retErr, cleanupGuard.cleanup())
			}()

			includeSet := map[string]bool{"console": true, "network": true}
			collectorErrors := enablePageLoadCollectors(ctx, client, session.SessionID, includeSet)
			trigger := "observe"
			if rawURL != "" {
				_, err = session.Navigate(ctx, rawURL)
				if err != nil {
					collectorErrors = append(collectorErrors, collectorError("navigation", err))
				} else {
					target.URL = rawURL
					trigger = "navigate"
				}
			}

			requests, requestsTruncated, messages, messagesTruncated, err := collectPageLoadEvents(ctx, client, session.SessionID, wait, limit, includeSet)
			if err != nil {
				collectorErrors = append(collectorErrors, collectorError("events", err))
			}
			failedRequests := make([]networkRequest, 0, len(requests))
			for _, request := range requests {
				if requestFailed(request) {
					failedRequests = append(failedRequests, request)
				}
			}
			errorMessages := make([]consoleMessage, 0, len(messages))
			for _, message := range messages {
				if keepConsoleMessage(message, true, nil) {
					errorMessages = append(errorMessages, message)
				}
			}
			for i := range errorMessages {
				errorMessages[i].ID = i
			}
			requests = failedRequests
			messages = errorMessages

			cleanup := cleanupGuard.cleanup()
			closeRenderedExtractSession(session, nil)
			report := map[string]any{
				"ok":       true,
				"target":   pageRow(target),
				"cleanup":  cleanup,
				"requests": requests,
				"messages": messages,
				"workflow": map[string]any{
					"name":               "verify",
					"created_page":       createdPage,
					"trigger":            trigger,
					"requested_url":      rawURL,
					"wait":               durationString(wait),
					"limit":              limit,
					"request_count":      len(requests),
					"message_count":      len(messages),
					"requests_truncated": requestsTruncated,
					"messages_truncated": messagesTruncated,
					"collector_errors":   collectorErrors,
					"partial":            len(collectorErrors) > 0,
					"next_commands": []string{
						fmt.Sprintf("cdp console --target %s --errors --wait 2s --json", target.TargetID),
						fmt.Sprintf("cdp network --target %s --failed --wait 2s --json", target.TargetID),
					},
				},
			}
			report["executed_commands"] = commands.snapshot()
			addWorkflowTargetIndex(report, targetIndex)
			var artifactErr error
			if strings.TrimSpace(outPath) != "" {
				b, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					artifactErr = commandError("internal", "internal", fmt.Sprintf("marshal verify report: %v", err), ExitInternal, []string{"cdp workflow verify --json"})
				} else {
					writtenPath, writeErr := writeArtifactFile(outPath, append(b, '\n'))
					if writeErr != nil {
						artifactErr = writeErr
					} else {
						report["artifact"] = map[string]any{"type": "workflow-verify", "path": writtenPath, "bytes": len(b) + 1}
						report["artifacts"] = []map[string]any{{"type": "workflow-verify", "path": writtenPath, "bytes": len(b) + 1}}
					}
				}
			}
			if artifactErr != nil || cleanup.Error != "" {
				return diagnosticWorkflowErrorWithCleanup("verify", artifactErr, cleanup)
			}

			displayURL := rawURL
			if displayURL == "" {
				displayURL = target.URL
			}
			human := fmt.Sprintf("verify\t%s\t%d failed requests\t%d errors", displayURL, len(requests), len(messages))
			return a.render(ctx, human, report)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the planned operations without connecting to Chrome")
	cmd.Flags().DurationVar(&wait, "wait", 5*time.Second, "how long to collect evidence after navigation")
	cmd.Flags().IntVar(&limit, "limit", 100, "maximum number of events to return; use 0 for no limit")
	cmd.Flags().StringVar(&outPath, "out", "", "optional path for the JSON verification report artifact")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "use the 1-based existing page index; workers do not consume indexes")
	return cmd
}
