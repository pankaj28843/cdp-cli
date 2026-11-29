package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

// projectFramePoint maps normalized iframe viewport coordinates through the
// owner's content quad, using the perspective implied by all four corners.
func projectFramePoint(quad [8]float64, u, v float64) (float64, float64, bool) {
	if !(u >= 0 && u < 1 && v >= 0 && v < 1) {
		return 0, 0, false
	}
	var turn float64
	for i := 0; i < len(quad); i += 2 {
		j, k := (i+2)%len(quad), (i+4)%len(quad)
		cross := (quad[j]-quad[i])*(quad[k+1]-quad[j+1]) - (quad[j+1]-quad[i+1])*(quad[k]-quad[j])
		if cross == 0 || math.IsNaN(cross) || math.IsInf(cross, 0) || (i > 0 && (turn > 0) != (cross > 0)) {
			return 0, 0, false
		}
		turn = cross
	}

	x0, y0, x1, y1 := quad[0], quad[1], quad[2], quad[3]
	x2, y2, x3, y3 := quad[4], quad[5], quad[6], quad[7]
	dx1, dx2, dx3 := x1-x2, x3-x2, (x0-x1)+(x2-x3)
	dy1, dy2, dy3 := y1-y2, y3-y2, (y0-y1)+(y2-y3)
	det := dx1*dy2 - dx2*dy1
	g, h := (dx3*dy2-dx2*dy3)/det, (dx1*dy3-dx3*dy1)/det
	w := 1 + g*u + h*v
	if !(w > 0) {
		return 0, 0, false
	}
	x := x0 + ((1+g)*(x1-x0)*u+(1+h)*(x3-x0)*v)/w
	y := y0 + ((1+g)*(y1-y0)*u+(1+h)*(y3-y0)*v)/w
	return x, y, !math.IsNaN(x) && !math.IsNaN(y) && !math.IsInf(x, 0) && !math.IsInf(y, 0)
}

func (a *app) runFrameClick(ctx context.Context, client browserEventClient, root *cdp.PageSession, target cdp.TargetInfo, parentID, frameID, query string, opts locatorActionOptions, snapshotRef, trial, force bool, poll time.Duration, criteria actionWaitCriteria, network clickNetworkWait, popup popupWaitCriteria, download *clickDownloadWait, fileChooser *fileChooserWaitCriteria, dialog *dialogWaitOptions, formTokenName string, writeDiagnostics func(map[string]any, string, clickResult) error) error {
	return withExactFrame(ctx, client, root, parentID, frameID, func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
		selector := query
		var locator *locatorFindResult
		var objectID string
		var node int
		var err error
		if snapshotRef {
			objectID, node, err = resolveSnapshotElement(ctx, session, parentID, frameID, contextID, query)
			if objectID != "" {
				defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": snapshotObjectGroup}, nil)
			}
		} else {
			selector, locator, err = resolveActionSelectorInContext(ctx, session, contextID, query, opts, "click")
		}
		if err != nil {
			return err
		}
		evaluate := func(expression, stage string, out any) error {
			if snapshotRef {
				return evaluateSnapshotElement(ctx, session, objectID, expression, true, out)
			}
			return evaluateJSONValueInContext(ctx, session, contextID, expression, stage, out)
		}
		var actionability actionabilityResult
		probe := func() error {
			return evaluate(actionabilityExpressionForElement(selector, "click", "raw-input", snapshotRef), "click actionability", &actionability)
		}
		if err := probe(); err != nil {
			return err
		}
		if actionability.Error != nil {
			return invalidSelectorError(selector, actionability.Error, "cdp click --help")
		}
		prepareActionability(&actionability, "click", trial, force)
		bindSemanticLocatorIdentity(&actionability, locator)
		if !trial && shouldAutoScrollBeforePointerAction("click", actionability) {
			var scroll scrollResult
			if err := evaluate(scrollExpressionForElement(selector, "center", "nearest", true, snapshotRef), "auto-scroll", &scroll); err != nil {
				return err
			}
			if err := probe(); err != nil {
				return err
			}
			prepareActionability(&actionability, "click", trial, force)
			bindSemanticLocatorIdentity(&actionability, locator)
		}
		evidenceSelector := publicActionSelector(query, selector, locator)
		actionability.Selector = evidenceSelector
		report := map[string]any{
			"ok": false, "action": "blocked", "target": pageRow(target), "parent_target_id": parentID, "frame_id": frameID,
			"actionability": actionability,
		}
		if locator != nil {
			report["locator"] = locator
			if !semanticLocatorNeedsIdentityBinding(locator) {
				report["resolved_selector"] = selector
			}
		}
		blocked := func(message string) error {
			return commandErrorWithData("actionability_failed", "check_failed", message, ExitCheckFailed,
				actionabilityRemediations("click", query, evidenceSelector, opts), report)
		}
		if !actionability.Actionable {
			return blocked(actionabilityFailureMessage("click", evidenceSelector, actionability))
		}

		if !snapshotRef {
			node, err = actionBackendNodeID(ctx, session, contextID, selector)
			if err != nil {
				return blocked("could not bind the element in the requested frame")
			}
		}
		if locator != nil && locator.Matches[0].ResolvedBackendNodeID != node {
			return blocked("the locator resolved to a different element before click dispatch")
		}
		var preflight *formSubmitPreflight
		if !trial && formTokenName != "" {
			var evidence formSubmitPreflight
			if err := evaluate(formSubmitPreflightExpressionForElement(selector, formTokenName, snapshotRef), "form preflight", &evidence); err != nil {
				return err
			}
			if !evidence.Ready {
				report["form_preflight"] = evidence
				return commandErrorWithData("form_preflight_failed", "check_failed", "form preflight failed before click dispatch", ExitCheckFailed, nil, report)
			}
			preflight = &evidence
		}
		x, y, err := frameClickPoint(ctx, session, frameID, contextID, node, boundaries)
		if err != nil {
			return blocked(err.Error())
		}
		if network.kind != "" {
			if err := setupNetworkEventWait(ctx, client, session.SessionID); err != nil {
				return frameInspectionError(parentID, frameID, "network_enable", err)
			}
			if _, err := client.DrainSessionEvents(ctx, session.SessionID); err != nil {
				return frameInspectionError(parentID, frameID, "network_baseline", err)
			}
		}
		var popupBaseline []popupWaitTarget
		if popup.OpenerFrameID != "" {
			var cleanup func()
			popupBaseline, cleanup, err = armClickPopupWait(ctx, client, popup)
			if err != nil {
				return err
			}
			defer cleanup()
		}

		if download != nil {
			cleanup, err := download.arm(ctx, client, parentID)
			if err != nil {
				return err
			}
			defer cleanup()
		}

		if fileChooser != nil {
			cleanup, err := armClickFileChooserWait(ctx, client, session.SessionID, parentID)
			if err != nil {
				return err
			}
			defer cleanup()
		}

		if dialog != nil {
			if err := armClickDialogWait(ctx, client, root, *dialog); err != nil {
				return err
			}
		}

		if err := verifyFrameBoundaries(ctx, parentID, frameID, boundaries); err != nil {
			return err
		}
		// A reload can preserve the frame owner but invalidate the isolated
		// world. Recheck the exact node in that world before sending input.
		if snapshotRef {
			var attached bool
			if err := evaluate("true", "verify snapshot element", &attached); err != nil {
				return err
			}
			x, y, err = frameClickPoint(ctx, session, frameID, contextID, node, boundaries)
			if err != nil {
				return blocked(err.Error())
			}
		} else if current, err := actionBackendNodeID(ctx, session, contextID, selector); err != nil || current != node {
			return blocked("the document or element changed before click dispatch")
		}
		started := time.Now()
		action := "trial"
		var dialogReport map[string]any
		var dialogErr error
		if !trial {
			dispatch := func(ctx context.Context) error {
				return dispatchMouseClick(ctx, root, x, y, false, nil)
			}
			var err error
			if dialog != nil {
				dialogReport, dialogErr, err = clickWithDialogWait(ctx, client, root, *dialog, a.effectiveNetworkWaitTimeout(), dispatch)
			} else {
				err = dispatch(ctx)
			}
			if err != nil {
				return err
			}
			action = "clicked"
		}
		click := clickResult{
			URL: actionability.URL, Title: actionability.Title, Selector: evidenceSelector,
			Count: actionability.Count, Clicked: !trial, Trial: trial, Force: force,
			Strategy: "raw-input", X: x, Y: y, Rect: actionability.Rect, FormPreflight: preflight,
		}
		verified := true
		if dialogReport != nil {
			verified = dialogReport["ok"] == true && dialogErr == nil
			click.Verified = &verified
			addDialogWaitToClickReport(report, dialogReport)
		}
		if criteria.Has() {
			// The click can replace the frame document or move it to another renderer.
			wait, err := waitForFrameActionVerification(ctx, client, root, parentID, frameID, poll, criteria)
			if err != nil {
				return err
			}
			verified = wait.Matched
			click.Verified = &verified
			report["verification"] = &wait
		}
		var networkErr error
		if network.kind != "" {
			network.criteria.FrameID = frameID
			var wait map[string]any
			wait, verified, networkErr = network.collect(ctx, client, session, target, started, a.effectiveNetworkWaitTimeout())
			addNetworkWaitToClickReport(report, network.kind, wait)
			click.Verified = &verified
		}
		var popupErr error
		if popup.OpenerFrameID != "" {
			observation, err := collectPopupEvent(ctx, client, popupBaseline, popup)
			popupErr, verified = err, observation.Matched
			addPopupWaitToClickReport(report, popupWaitReport(observation, popup, target, time.Since(started), a.effectiveNetworkWaitTimeout(), len(popupBaseline)))
			click.Verified = &verified
		}

		var downloadErr error
		if download != nil {
			var wait map[string]any
			wait, verified, downloadErr = download.collect(ctx, client, target, started, a.effectiveNetworkWaitTimeout())
			addDownloadWaitToClickReport(report, wait)
			click.Verified = &verified
		}

		var fileChooserErr error
		if fileChooser != nil {
			observation, err := collectFileChooserEvent(ctx, client, session.SessionID, *fileChooser)
			fileChooserErr, verified = err, observation.Matched
			wait := fileChooserWaitReport(observation, *fileChooser, time.Since(started), a.effectiveNetworkWaitTimeout())
			if observation.Event != nil && observation.Event.BackendNodeID > 0 {
				wait["next_commands"] = []string{fmt.Sprintf("cdp file chooser %d tmp/upload.txt --target %s --frame %s --json", observation.Event.BackendNodeID, shellQuote(parentID), shellQuote(frameID))}
			}
			addFileChooserWaitToClickReport(report, wait)
			click.Verified = &verified
		}

		after := target
		if !trial {
			after, _ = refreshedClickTarget(ctx, client, target)
		}
		urlChanged := target.URL != after.URL
		if wait, ok := report["verification"].(*waitResult); ok && wait.Kind == "url" {
			redactActionURLs(&target.URL, &after.URL, &click.URL, &actionability.URL)
			report["actionability"] = actionability
		}
		pageState := clickPageState(target, after)
		pageState["url_changed"] = urlChanged
		report["ok"], report["action"] = verified, action
		report["target"], report["before_target"] = pageRow(after), pageRow(target)
		report["after_target"], report["final_target"] = pageRow(after), pageRow(after)
		report["page_state"] = pageState
		report["click"] = click
		if writeDiagnostics != nil {
			if err := writeDiagnostics(report, evidenceSelector, click); err != nil {
				return err
			}
		}
		if networkErr != nil {
			return networkWaitError(ctx, parentID, network.kind, network.criteria, report, networkErr)
		}
		if popupErr != nil {
			return popupWaitError(ctx, parentID, popup, report, popupErr)
		}
		if downloadErr != nil {
			return downloadWaitError(ctx, parentID, download.opts, report, downloadErr)
		}
		if fileChooserErr != nil {
			return fileChooserWaitError(ctx, parentID, *fileChooser, report, fileChooserErr)
		}

		if dialogErr != nil {
			return dialogWaitError(ctx, parentID, *dialog, report, dialogErr)
		}
		if !verified {
			action = "click-unverified"
		} else if popup.OpenerFrameID != "" {
			action = "clicked-popup"
		} else if download != nil {
			action = "clicked-download"
		} else if dialog != nil {
			action = "clicked-dialog"
		} else if fileChooser != nil {
			action = "clicked-file-chooser"
		}
		return a.render(ctx, fmt.Sprintf("%s\t%s\t%s", action, frameID, evidenceSelector), report)
	})
}

func actionBackendNodeID(ctx context.Context, session *cdp.PageSession, contextID int, selector string) (int, error) {
	if contextID == 0 {
		return queryBackendNodeID(ctx, session, selector)
	}
	quoted, _ := json.Marshal(selector)
	objectID, err := frameActionObject(ctx, session, contextID, "document.querySelector("+string(quoted)+")")
	if err != nil {
		return 0, err
	}
	defer execSessionJSON(ctx, session, "Runtime.releaseObject", map[string]any{"objectId": objectID}, nil)
	var description struct {
		Node struct {
			BackendID int `json:"backendNodeId"`
		} `json:"node"`
	}
	if err := execSessionJSON(ctx, session, "DOM.describeNode", map[string]any{"objectId": objectID}, &description); err != nil || description.Node.BackendID == 0 {
		return 0, fmt.Errorf("could not resolve the browser identity of the frame element")
	}
	return description.Node.BackendID, nil
}

func frameActionObject(ctx context.Context, session *cdp.PageSession, contextID int, expression string) (string, error) {
	var result struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if err := execSessionJSON(ctx, session, "Runtime.evaluate", map[string]any{
		"contextId": contextID, "expression": expression,
	}, &result); err != nil || result.Result.ObjectID == "" {
		return "", fmt.Errorf("could not resolve a node in the requested execution context")
	}
	return result.Result.ObjectID, nil
}

func frameClickPoint(ctx context.Context, session *cdp.PageSession, frameID string, contextID, node int, boundaries []frameBoundary) (float64, float64, error) {
	quad, err := frameNodeQuad(ctx, session, int64(node), false)
	if err != nil {
		return 0, 0, err
	}
	x, y, ok := projectFramePoint(quad, .5, .5)
	if !ok {
		return 0, 0, fmt.Errorf("the frame element has no usable click geometry")
	}
	hit, hitFrame := frameHit(ctx, session, x, y)
	if hitFrame != frameID || hit == 0 || (hit != int64(node) && !frameHitIsDescendant(ctx, session, contextID, int64(node), hit)) {
		return 0, 0, fmt.Errorf("the frame element is obscured at the click point")
	}
	for i := len(boundaries) - 1; i >= 0; i-- {
		boundary := boundaries[i]
		if boundary.parent == session {
			continue
		}
		var viewport struct{ Width, Height float64 }
		if err := evaluateJSONValue(ctx, session, "({width:innerWidth,height:innerHeight})", "iframe viewport", &viewport); err != nil {
			return 0, 0, err
		}
		quad, err := frameNodeQuad(ctx, boundary.parent, boundary.owner, true)
		if err != nil {
			return 0, 0, err
		}
		x, y, ok = projectFramePoint(quad, x/viewport.Width, y/viewport.Height)
		if !ok {
			return 0, 0, fmt.Errorf("the frame click point is outside the visible viewport")
		}
		if hit, _ := frameHit(ctx, boundary.parent, x, y); hit != boundary.owner {
			return 0, 0, fmt.Errorf("an ancestor iframe is obscured at the click point")
		}
		session = boundary.parent
	}
	return x, y, nil
}

func frameNodeQuad(ctx context.Context, session *cdp.PageSession, node int64, content bool) ([8]float64, error) {
	var box struct {
		Model struct {
			Border, Content []float64
		} `json:"model"`
	}
	if err := execSessionJSON(ctx, session, "DOM.getBoxModel", map[string]any{"backendNodeId": node}, &box); err != nil {
		return [8]float64{}, err
	}
	quad := box.Model.Border
	if content {
		quad = box.Model.Content
	}
	if len(quad) != 8 {
		return [8]float64{}, fmt.Errorf("the browser did not return the frame quad")
	}
	return [8]float64(quad), nil
}

func frameHit(ctx context.Context, session *cdp.PageSession, x, y float64) (int64, string) {
	var hit struct {
		BackendID int64  `json:"backendNodeId"`
		FrameID   string `json:"frameId"`
	}
	if err := execSessionJSON(ctx, session, "DOM.getNodeForLocation", map[string]any{"x": math.Floor(x), "y": math.Floor(y)}, &hit); err != nil {
		return 0, ""
	}
	return hit.BackendID, hit.FrameID
}

func frameHitIsDescendant(ctx context.Context, session *cdp.PageSession, contextID int, node, hit int64) bool {
	resolve := func(backendID int64) string {
		var result struct {
			Object struct {
				ID string `json:"objectId"`
			} `json:"object"`
		}
		if err := execSessionJSON(ctx, session, "DOM.resolveNode", map[string]any{
			"backendNodeId": backendID, "executionContextId": contextID, "objectGroup": "cdp-frame-hit",
		}, &result); err != nil {
			return ""
		}
		return result.Object.ID
	}
	defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": "cdp-frame-hit"}, nil)
	nodeObject, hitObject := resolve(node), resolve(hit)
	if nodeObject == "" || hitObject == "" {
		return false
	}
	var result struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	err := execSessionJSON(ctx, session, "Runtime.callFunctionOn", map[string]any{
		"objectId": nodeObject, "functionDeclaration": "function(hit){return this.contains(hit)}",
		"arguments": []map[string]string{{"objectId": hitObject}}, "returnByValue": true,
	}, &result)
	return err == nil && result.Result.Value
}

func waitForFrameActionVerification(ctx context.Context, client cdp.CommandClient, root *cdp.PageSession, parentID, frameID string, poll time.Duration, criteria actionWaitCriteria) (waitResult, error) {
	return pollActionVerification(ctx, poll, criteria, func(ctx context.Context, expression, label string, result *waitResult) error {
		return retryFrameRead(ctx, poll, func() error {
			*result = waitResult{}
			return evaluateExactChildFrame(ctx, client, root, parentID, frameID, expression, label, result)
		})
	})
}

func retryFrameRead(ctx context.Context, poll time.Duration, read func() error) error {
	for {
		err := read()
		// Chromium can report a missing frame while moving it between targets.
		if !retryableTransientCommandError(ctx, err) && (err == nil || !strings.Contains(err.Error(), "No frame for given id found")) {
			return err
		}
		if err := sleepForRetryBackoff(ctx, poll, 1); err != nil {
			return err
		}
	}
}
