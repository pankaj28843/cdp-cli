package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

func (a *app) newFramesCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	var targetIndex int
	cmd := &cobra.Command{
		Use:   "frames",
		Short: "List the page frame tree for the selected target",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
				return err
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			var result frameTreeResponse
			if err := execSessionJSON(ctx, session, "Page.getFrameTree", map[string]any{}, &result); err != nil {
				return commandError(
					"connection_failed",
					"connection",
					fmt.Sprintf("frames target %s: %v", session.TargetID, err),
					ExitConnection,
					[]string{"cdp frames --json"},
				)
			}
			frames := collectFrameSummaries(result.FrameTree, "")
			report := map[string]any{
				"ok":     true,
				"target": pageRow(target),
				"frames": frames,
			}
			if targetIndex > 0 {
				report["target_index"] = targetIndex
			}
			return a.render(ctx, fmt.Sprintf("frames\t%s\t%d", target.TargetID, len(frames)), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	return cmd
}

type textResult struct {
	URL      string     `json:"url"`
	Title    string     `json:"title"`
	Selector string     `json:"selector"`
	Count    int        `json:"count"`
	Text     string     `json:"text"`
	Items    []textItem `json:"items"`
	Error    *evalError `json:"error,omitempty"`
}

func extractFrameText(ctx context.Context, client cdp.CommandClient, parent *cdp.PageSession, target cdp.TargetInfo, parentID, frameID, outPath, selector string, limit, minChars int) (commandRetryResult, error) {
	result := commandRetryResult{Target: &target}
	var text textResult
	if err := evaluateExactChildFrame(ctx, client, parent, parentID, frameID, textExpression(selector, limit, minChars), "frame text", &text); err != nil {
		return result, err
	}
	if text.Error != nil {
		return result, invalidSelectorError(selector, text.Error, "cdp text --help")
	}
	writtenPath := filepath.Clean(outPath)
	if err := writeLocalFileAtomic(writtenPath, []byte(text.Text), 0o600); err != nil {
		return result, fmt.Errorf("write frame text: %w", err)
	}
	result.Human = writtenPath
	result.Data = map[string]any{
		"ok": true, "parent_target_id": parentID, "frame_id": frameID,
		"path": writtenPath, "count": text.Count,
	}
	return result, nil
}

type frameBoundary struct {
	parent *cdp.PageSession
	id     string
	owner  int64
}

func evaluateExactChildFrame(ctx context.Context, client cdp.CommandClient, parent *cdp.PageSession, parentID, frameID, expression, label string, out any) error {
	return withExactFrame(ctx, client, parent, parentID, frameID, func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
		if err := evaluateJSONValueInContext(ctx, session, contextID, expression, label, out); err != nil {
			return err
		}
		return verifyFrameBoundaries(ctx, parentID, frameID, boundaries)
	})
}

func verifyFrameBoundaries(ctx context.Context, parentID, frameID string, boundaries []frameBoundary) error {
	for i := len(boundaries) - 1; i >= 0; i-- {
		boundary := boundaries[i]
		if current, err := frameOwner(ctx, boundary.parent, boundary.id); current != boundary.owner {
			return frameInspectionError(parentID, frameID, "frame_owner", err)
		}
	}
	return nil
}

func withExactFrame(ctx context.Context, client cdp.CommandClient, parent *cdp.PageSession, parentID, frameID string, use func(*cdp.PageSession, int, []frameBoundary) error) error {
	if parent.TargetID != parentID {
		return targetNotFound("frame inspection requires the exact parent target ID")
	}

	open := func(boundaries []frameBoundary) error {
		return openOwnedFrame(ctx, client, parentID, frameID, boundaries, use)
	}
	owner, err := frameOwner(ctx, parent, frameID)
	if owner != 0 {
		return open([]frameBoundary{{parent, frameID, owner}})
	}
	if ctx.Err() != nil {
		return frameInspectionError(parentID, frameID, "frame_owner", ctx.Err())
	}

	// A page can inspect owners in its own renderer. Cross renderer
	// boundaries only through iframe targets verified by their parent.
	targets, listErr := cdp.ListTargetsWithClient(ctx, client)
	if listErr != nil {
		return frameInspectionError(parentID, frameID, "frame_owner", listErr)
	}
	children := make(map[string][]string)
	for _, target := range targets {
		if target.Type == "iframe" && target.ParentTargetID != "" {
			children[target.ParentTargetID] = append(children[target.ParentTargetID], target.TargetID)
		}
	}
	found, searchErr := visitNestedFrame(ctx, client, parent, frameID, children, nil, open)
	if found {
		return searchErr
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return frameInspectionError(parentID, frameID, "frame_owner", err)
}

func visitNestedFrame(ctx context.Context, client cdp.CommandClient, parent *cdp.PageSession, frameID string, children map[string][]string, ancestors []frameBoundary, open func([]frameBoundary) error) (bool, error) {
	branches := children[parent.TargetID]
	delete(children, parent.TargetID)
	for _, childID := range branches {
		if ctx.Err() != nil {
			break
		}
		owner, _ := frameOwner(ctx, parent, childID)
		if owner == 0 {
			continue
		}
		child, err := cdp.AttachToTargetWithClient(ctx, client, childID, nil)
		if err != nil {
			continue
		}
		path := append(ancestors, frameBoundary{parent, childID, owner})
		var found bool
		if leafOwner, _ := frameOwner(ctx, child, frameID); leafOwner != 0 {
			found, err = true, open(append(path, frameBoundary{child, frameID, leafOwner}))
		} else {
			found, err = visitNestedFrame(ctx, client, child, frameID, children, path, open)
		}
		child.Close(ctx)
		if found {
			return true, err
		}
	}
	return false, nil
}

func frameOwner(ctx context.Context, session *cdp.PageSession, frameID string) (int64, error) {
	var owner struct {
		BackendNodeID int64 `json:"backendNodeId"`
	}
	if err := execSessionJSON(ctx, session, "DOM.getFrameOwner", map[string]any{"frameId": frameID}, &owner); err != nil {
		return 0, err
	}
	return owner.BackendNodeID, nil
}

func openOwnedFrame(ctx context.Context, client cdp.CommandClient, parentID, frameID string, boundaries []frameBoundary, use func(*cdp.PageSession, int, []frameBoundary) error) error {
	session := boundaries[len(boundaries)-1].parent
	contextID, err := createIsolatedWorld(ctx, session, frameID)
	if err != nil && ctx.Err() == nil {
		// A cross-process iframe runs in its own target. Confirm the type
		// and exact identity before attaching to it.
		info, lookupErr := cdp.TargetInfoWithClient(ctx, client, frameID)
		if lookupErr == nil && info.TargetID == frameID && info.Type == "iframe" {
			session, err = cdp.AttachToTargetWithClient(ctx, client, frameID, nil)
			if err != nil {
				return frameInspectionError(parentID, frameID, "attach", err)
			}
			defer session.Close(ctx)
			contextID, err = createIsolatedWorld(ctx, session, frameID)
		}
	}
	if err != nil {
		return frameInspectionError(parentID, frameID, "execution_context", err)
	}
	return use(session, contextID, boundaries)
}

func createIsolatedWorld(ctx context.Context, session *cdp.PageSession, frameID string) (int, error) {
	var world struct {
		ContextID int `json:"executionContextId"`
	}
	err := execSessionJSON(ctx, session, "Page.createIsolatedWorld", map[string]any{"frameId": frameID}, &world)
	if err == nil && world.ContextID == 0 {
		err = fmt.Errorf("browser did not return an execution context")
	}
	return world.ContextID, err
}

func frameInspectionError(parentID, frameID, stage string, cause error) error {
	message := "could not verify the requested frame"
	if cause != nil {
		message = fmt.Sprintf("%s: %v", message, cause)
	}
	code, class, exit := "connection_failed", "connection", ExitConnection
	if errors.Is(cause, context.DeadlineExceeded) {
		code, class, exit = "timeout", "timeout", ExitTimeout
	}
	return commandErrorWithData(code, class, message, exit,
		[]string{"cdp frames --json"}, map[string]any{
			"partial": true, "parent_target_id": parentID, "frame_id": frameID, "stage": stage,
		})
}
