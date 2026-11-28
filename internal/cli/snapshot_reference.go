package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

func staleSnapshotReference() error {
	return commandError("stale_snapshot_reference", "check_failed",
		"The snapshot element is no longer available in this document. Take a fresh snapshot.",
		ExitCheckFailed, []string{"cdp a11y snapshot --target <target-id> --refs --json"})
}

func resolveSnapshotClick(ctx context.Context, session *cdp.PageSession, ref string) (string, error) {
	parts := strings.Split(ref, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", commandError("invalid_snapshot_reference", "usage", "Pass a reference from a11y snapshot --refs.", ExitUsage, []string{"cdp a11y snapshot --refs --json"})
	}
	node, err := strconv.Atoi(parts[2])
	if err != nil || node <= 0 || parts[0] != session.TargetID {
		return "", staleSnapshotReference()
	}
	loader, err := snapshotLoaderID(ctx, session)
	if err != nil {
		return "", err
	}
	if loader != parts[1] {
		return "", staleSnapshotReference()
	}
	var resolved struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	if err := execSessionJSON(ctx, session, "DOM.resolveNode", map[string]any{"backendNodeId": node, "objectGroup": "cdp-snapshot-click"}, &resolved); err != nil || resolved.Object.ID == "" {
		return "", staleSnapshotReference()
	}
	return resolved.Object.ID, nil
}

func actionElementsJS(bound bool) string {
	if bound {
		return "[this]"
	}
	return "Array.from(document.querySelectorAll(selector))"
}

func evaluateSnapshotElement(ctx context.Context, session *cdp.PageSession, objectID, expression string, out any) error {
	return callSnapshotObject(ctx, session, objectID, `function(){
		if (!(this instanceof Element) || !this.isConnected || this.ownerDocument !== document || window !== window.top) return null;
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
