package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/sourcecollect/linkedin"
	"github.com/spf13/cobra"
)

func (a *app) newWorkflowLinkedInCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "linkedin", Short: "Collect LinkedIn source-native records", Long: "Collect a LinkedIn activity discussion or company posts from a validated URL. Plain output is detailed Markdown; use --json or --jq for structured processing."}
	var limit int
	var wait time.Duration
	collect := &cobra.Command{Use: "collect <linkedin-url>", Short: "Collect normalized records from a discovered LinkedIn URL", Long: "Collect a validated LinkedIn activity or company-posts URL. Plain stdout is detailed Markdown; --json and --jq preserve source-normalized fields.", Example: "  cdp workflow linkedin collect 'https://www.linkedin.com/posts/example-activity-123/' > activity.md\n  cdp workflow linkedin collect 'https://www.linkedin.com/company/example/posts/' --jq '.records[] | .body'\n  cdp schema workflow-linkedin-collect --json", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		request, err := linkedin.Parse(args[0])
		if err != nil {
			return commandError("invalid_linkedin_url", "usage", err.Error(), ExitUsage, nil)
		}
		if limit < 1 || limit > 500 {
			return commandError("invalid_limit", "usage", "--limit must be between 1 and 500", ExitUsage, nil)
		}
		ctx, cancel := a.commandContextWithDefault(cmd, max(wait+15*time.Second, 30*time.Second))
		defer cancel()
		client, closeClient, err := a.browserCDPClient(ctx)
		if err != nil {
			return commandError("connection_not_configured", "connection", err.Error(), ExitConnection, a.connectionRemediationCommands())
		}
		targetID, err := a.createWorkflowPageTarget(ctx, client, request.URL, "linkedin-collect")
		if err != nil {
			_ = closeClient(ctx)
			return err
		}
		closeWorkflowPage := a.workflowPageCloser(client, targetID, request.URL, false)
		session, err := cdp.AttachToTargetWithClient(ctx, client, targetID, closeClient)
		if err != nil {
			_, _ = closeWorkflowPage()
			_ = closeClient(ctx)
			return commandError("connection_failed", "connection", fmt.Sprintf("attach LinkedIn target: %v", err), ExitConnection, nil)
		}
		defer session.Close(ctx)
		defer func() { _, _ = closeWorkflowPage() }()
		if _, err := session.Navigate(ctx, request.URL); err != nil {
			return commandError("linkedin_navigation_failed", "connection", err.Error(), ExitConnection, nil)
		}
		readiness, err := waitForRenderedExtractReadiness(ctx, session, "article", wait, 0, "useful-content", 1, 1)
		if err != nil {
			return err
		}
		final, err := linkedin.ValidateFinalURL(request, readiness.URL)
		if err != nil {
			return commandError("linkedin_identity_changed", "check_failed", err.Error(), ExitCheckFailed, nil)
		}
		page, err := collectVisibleLinkedInRecords(ctx, session, final, limit, nil)
		if err != nil {
			return err
		}
		records, decodeRejections := page.Records, page.DecodeRejections
		status, reason := "partial", "currently_visible_only"
		interactions := 0
		if final.Kind == linkedin.KindActivityThread {
			expansion, expansionErr := expandRenderedExtractDiscussion(ctx, session, renderedExtractContentPlan{Profile: renderedExtractContentProfileLinkedIn})
			if expansionErr != nil {
				return expansionErr
			}
			interactions = expansion.Interactions
			var verifiedRoot linkedin.Record
			for _, record := range records {
				if record.Kind == linkedin.RecordActivity {
					verifiedRoot = record
					break
				}
			}
			next, err := collectVisibleLinkedInRecords(ctx, session, final, limit, &verifiedRoot)
			var collectionError *CommandError
			if err == nil {
				records = mergeLinkedInRecords(records, next.Records, limit)
				decodeRejections = max(decodeRejections, next.DecodeRejections)
			} else if expansion.Status == "exhausted" || (errors.As(err, &collectionError) && collectionError.Code == "invalid_linkedin_collection") {
				return err
			}
			if decodeRejections > 0 {
				reason = "unverified_comment_identity"
			} else if expansion.Status == "exhausted" {
				status, reason = "exhausted", ""
			} else {
				reason = "discussion_" + expansion.Status
			}
		}
		if final.Kind == linkedin.KindCompanyPosts && wait > 0 && len(records) < limit {
			var traversalErr error
			records, status, reason, traversalErr = collectLinkedInCompanyFeed(ctx, session, final, records, limit, wait)
			if traversalErr != nil {
				return traversalErr
			}
		}
		if len(records) >= limit {
			if status != "exhausted" && decodeRejections == 0 {
				reason = "requested_limit_without_exhaustion_proof"
			}
		}
		closed, closeError := closeWorkflowPage()
		if closeError != "" {
			return commandError("linkedin_cleanup_failed", "cleanup", closeError, ExitCheckFailed, nil)
		}
		observed, missing := linkedInRecordKinds(records, final.Kind)
		continuation := "company_feed"
		if final.Kind == linkedin.KindActivityThread {
			continuation = "discussion_" + status
		}
		coverage := dynamicSourceCoverage(observed, missing, status, reason, continuation, "", status != "exhausted" && status != "ceiling")
		coverage.DecodeRejections = decodeRejections
		workflow := map[string]any{"name": "linkedin-collect", "count": len(records), "limit": limit, "status": status, "partial_reason": reason, "interactions": interactions, "discussion_interactions": interactions, "created_page": true, "closed": closed, "close_error": closeError}
		return a.render(ctx, linkedInCollectionMarkdown(final.URL, final.Kind, records, workflow, coverage), map[string]any{"ok": true, "request": final, "kind": final.Kind, "records": records, "coverage": coverage, "workflow": workflow})
	}}
	collect.Flags().IntVar(&limit, "limit", 100, "maximum source-native records to collect (1-500)")
	collect.Flags().DurationVar(&wait, "wait", 10*time.Second, "how long to wait for visible LinkedIn source records")
	cmd.AddCommand(collect)
	return cmd
}

func collectVisibleLinkedInRecords(ctx context.Context, session *cdp.PageSession, request linkedin.Request, limit int, root *linkedin.Record) (linkedin.RecordPage, error) {
	var expression string
	var decode func(linkedin.Request, json.RawMessage) (linkedin.RecordPage, error)
	switch request.Kind {
	case linkedin.KindActivityThread:
		expression, decode = linkedin.ThreadExpression(request, limit), linkedin.DecodeThreadPage
		if root != nil {
			decode = func(request linkedin.Request, raw json.RawMessage) (linkedin.RecordPage, error) {
				return linkedin.DecodeExpandedThreadPage(request, raw, *root)
			}
		}
	case linkedin.KindCompanyPosts:
		expression, decode = linkedin.CompanyExpression(request, limit), linkedin.DecodeCompanyPage
	default:
		return linkedin.RecordPage{}, commandError("unsupported_linkedin_kind", "internal", "unsupported LinkedIn collector kind", ExitInternal, nil)
	}
	result, err := session.Evaluate(ctx, expression, true)
	if err != nil || result.Exception != nil {
		return linkedin.RecordPage{}, commandError("linkedin_collection_failed", "runtime", "LinkedIn collection expression failed", ExitCheckFailed, nil)
	}
	page, err := decode(request, result.Object.Value)
	if err != nil {
		return linkedin.RecordPage{}, commandError("invalid_linkedin_collection", "check_failed", err.Error(), ExitCheckFailed, nil)
	}
	return page, nil
}

func mergeLinkedInRecords(first, later []linkedin.Record, limit int) []linkedin.Record {
	seen := make(map[string]struct{}, len(first)+len(later))
	merged := make([]linkedin.Record, 0, min(limit, len(first)+len(later)))
	for _, records := range [][]linkedin.Record{first, later} {
		for _, record := range records {
			if len(merged) >= limit {
				return merged
			}
			if _, exists := seen[record.ID]; exists {
				continue
			}
			seen[record.ID] = struct{}{}
			merged = append(merged, record)
		}
	}
	return merged
}

func collectLinkedInCompanyFeed(ctx context.Context, session *cdp.PageSession, request linkedin.Request, initial []linkedin.Record, limit int, wait time.Duration) ([]linkedin.Record, string, string, error) {
	traversal := linkedin.NewTraversal()
	records, deadline := initial, time.Now().Add(wait)
	for round := 0; round < 100; round++ {
		var progress struct {
			TerminalExtent int `json:"terminal_extent"`
		}
		if err := evaluateJSONValue(ctx, session, linkedin.ProgressExpression(), "LinkedIn company pagination", &progress); err != nil {
			return records, "partial", "pagination_evidence_failed", err
		}
		ids := make([]string, 0, len(records))
		for _, record := range records {
			ids = append(ids, record.ID)
		}
		observation := traversal.Observe(linkedin.Page{ActivityIDs: ids, TerminalExtent: progress.TerminalExtent}, false, true)
		if len(records) >= limit {
			return records, "partial", "requested_limit_without_exhaustion_proof", nil
		}
		if observation.Exhausted {
			return records, "exhausted", "", nil
		}
		if time.Now().After(deadline) {
			return records, "partial", "pagination_wait_expired", nil
		}
		if _, err := session.Evaluate(ctx, "window.scrollTo(0, document.body.scrollHeight)", true); err != nil {
			return records, "partial", "scroll_failed", nil
		}
		select {
		case <-ctx.Done():
			return records, "partial", "timeout", commandError("timeout", "timeout", ctx.Err().Error(), ExitTimeout, nil)
		case <-time.After(500 * time.Millisecond):
		}
		next, err := collectVisibleLinkedInRecords(ctx, session, request, limit, nil)
		if err != nil {
			return records, "partial", "collection_failed", err
		}
		records = mergeLinkedInRecords(records, next.Records, limit)
	}
	return records, "partial", "pagination_round_limit", nil
}

func linkedInRecordKinds(records []linkedin.Record, kind linkedin.Kind) (observed, possiblyMissing []string) {
	seen := map[linkedin.RecordKind]bool{}
	for _, record := range records {
		seen[record.Kind] = true
	}
	possible := []linkedin.RecordKind{linkedin.RecordActivity}
	if kind == linkedin.KindActivityThread {
		possible = append(possible, linkedin.RecordComment)
	}
	for _, recordKind := range possible {
		if seen[recordKind] {
			observed = append(observed, string(recordKind))
		} else {
			possiblyMissing = append(possiblyMissing, string(recordKind))
		}
	}
	return observed, possiblyMissing
}
