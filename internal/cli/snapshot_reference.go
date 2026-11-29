package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

const snapshotObjectGroup = "cdp-snapshot-element"

func validateSnapshotReferenceOptions(cmd *cobra.Command, targetID string, first bool) error {
	for _, flag := range []string{"nth", "by", "role", "exact", "include-hidden", "test-id-attr"} {
		if cmd.Flags().Changed(flag) {
			targetID = ""
			break
		}
	}
	if targetID == "" || first {
		return commandError("invalid_snapshot_reference_options", "usage", "--snapshot-ref requires --target. For a frame reference, also pass its --frame. Omit locator flags.", ExitUsage, []string{"cdp " + cmd.Name() + " --help"})
	}
	return nil
}

func staleSnapshotReference() error {
	return commandError("stale_snapshot_reference", "check_failed",
		"The snapshot element is no longer available in this document. Take a fresh snapshot.",
		ExitCheckFailed, []string{"cdp a11y snapshot --target <target-id> --refs --json"})
}

func resolveSnapshotElement(ctx context.Context, session *cdp.PageSession, targetID, frameID string, contextID int, ref string) (string, int, error) {
	parts := strings.Split(ref, ":")
	if (len(parts) != 3 && len(parts) != 4) || parts[0] == "" || parts[len(parts)-2] == "" {
		return "", 0, commandError("invalid_snapshot_reference", "usage", "Pass a reference from a11y snapshot --refs.", ExitUsage, []string{"cdp a11y snapshot --refs --json"})
	}
	scope := targetID
	if frameID != "" {
		scope += ":" + frameID
	}
	node, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || node <= 0 || strings.Join(parts[:len(parts)-2], ":") != scope {
		return "", 0, staleSnapshotReference()
	}
	loader, err := snapshotLoaderID(ctx, session, frameID)
	if err != nil {
		return "", 0, err
	}
	if loader != parts[len(parts)-2] {
		return "", 0, staleSnapshotReference()
	}
	var resolved struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	params := map[string]any{"backendNodeId": node, "objectGroup": snapshotObjectGroup}
	if contextID != 0 {
		params["executionContextId"] = contextID
	}
	if err := execSessionJSON(ctx, session, "DOM.resolveNode", params, &resolved); err != nil || resolved.Object.ID == "" {
		return "", 0, staleSnapshotReference()
	}
	return resolved.Object.ID, node, nil
}

const snapshotElementFocusedJS = "document.hasFocus() && this.getRootNode().activeElement === this"

func resolveInputElement(ctx context.Context, session *cdp.PageSession, contextID int, targetID, frameID, query string, opts locatorActionOptions, action string, snapshotRef bool) (string, *locatorFindResult, string, error) {
	if snapshotRef {
		objectID, _, err := resolveSnapshotElement(ctx, session, targetID, frameID, contextID, query)
		return query, nil, objectID, err
	}
	selector, locator, err := resolveActionSelectorInContext(ctx, session, contextID, query, opts, action)
	return selector, locator, "", err
}

func inputElementEvaluator(ctx context.Context, session *cdp.PageSession, contextID int, objectID string, inFrame bool) func(string, string, any) error {
	return func(expression, operation string, out any) error {
		if objectID != "" {
			return evaluateSnapshotElement(ctx, session, objectID, expression, inFrame, out)
		}
		return evaluateJSONValueInContext(ctx, session, contextID, expression, operation, out)
	}
}

func actionElementsJS(bound bool) string {
	if bound {
		return "[this]"
	}
	return "Array.from(document.querySelectorAll(selector))"
}

func evaluateSnapshotElement(ctx context.Context, session *cdp.PageSession, objectID, expression string, inFrame bool, out any) error {
	return callSnapshotObject(ctx, session, objectID, `function(){
		if (!(this instanceof Element) || !this.isConnected || this.ownerDocument !== document || (`+strconv.FormatBool(!inFrame)+` && window !== window.top)) return null;
		return `+expression+`;
	}`, out)
}

// Confirm each shadow host is hit in its enclosing root before testing its contents.
const elementHitTestJS = `(el, x, y) => {
	const root = el.getRootNode();
	if (root === document) return document.elementFromPoint(x, y);
	if (!(root instanceof ShadowRoot)) return null;
	let host = root.host;
	for (let parent = host.getRootNode(); ; parent = host.getRootNode()) {
		if (parent.elementFromPoint(x, y) !== host) return null;
		if (parent === document) break;
		host = parent.host;
	}
	return root.elementFromPoint(x, y);
}`

func callSnapshotObject(ctx context.Context, session *cdp.PageSession, objectID, function string, out any) error {
	var reply struct {
		Result cdp.RuntimeObject `json:"result"`
	}
	err := execSessionJSON(ctx, session, "Runtime.callFunctionOn", map[string]any{
		"objectId": objectID, "functionDeclaration": function, "returnByValue": true, "awaitPromise": true,
	}, &reply)
	if err != nil {
		return targetStageError(ctx, session.TargetID, "execution_context", "operate on snapshot element", err, nil)
	}
	if len(reply.Result.Value) == 0 || bytes.Equal(reply.Result.Value, []byte("null")) {
		return staleSnapshotReference()
	}
	return json.Unmarshal(reply.Result.Value, out)
}

func checkSnapshotClickPoint(ctx context.Context, session *cdp.PageSession, objectID string, x, y float64) error {
	var hit bool
	err := callSnapshotObject(ctx, session, objectID, fmt.Sprintf(`function(){
		if (!this.isConnected) return null;
		return this.contains((`+elementHitTestJS+`)(this, %g, %g));
	}`, x, y), &hit)
	if err != nil {
		return err
	}
	if !hit {
		return commandError("snapshot_click_point_blocked", "check_failed",
			"The mouse point no longer hits the snapshot element. Inspect the current page.", ExitCheckFailed,
			[]string{"cdp a11y snapshot --target <target-id> --refs --json"})
	}
	return nil
}
