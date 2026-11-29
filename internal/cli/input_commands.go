package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/artifacts"
	"github.com/pankaj28843/cdp-cli/internal/browserflow"
	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

type clickNetworkWait struct {
	kind     string
	criteria networkWaitCriteria
	redact   string
	redactor *artifacts.Redactor
}

func (w clickNetworkWait) collect(ctx context.Context, client browserEventClient, session *cdp.PageSession, target cdp.TargetInfo, started time.Time, timeout time.Duration) (map[string]any, bool, error) {
	observation, err := collectNetworkEvent(ctx, client, session.SessionID, w.kind, w.criteria)
	report := networkWaitReport(w.kind, w.criteria, observation, time.Since(started), timeout, w.redact, w.redactor)
	report["target"] = pageRow(target)
	return report, observation.Matched, err
}

type clickResult struct {
	URL        string       `json:"url"`
	Title      string       `json:"title"`
	Selector   string       `json:"selector"`
	Count      int          `json:"count"`
	Clicked    bool         `json:"clicked"`
	Trial      bool         `json:"trial,omitempty"`
	Force      bool         `json:"force,omitempty"`
	Strategy   string       `json:"strategy,omitempty"`
	X          float64      `json:"x,omitempty"`
	Y          float64      `json:"y,omitempty"`
	Rect       snapshotRect `json:"rect,omitempty"`
	Verified   *bool        `json:"verified,omitempty"`
	TargetID   string       `json:"target_id,omitempty"`
	FinalURL   string       `json:"final_url,omitempty"`
	FinalTitle string       `json:"final_title,omitempty"`
	Error      *evalError   `json:"error,omitempty"`

	FormSubmit    bool                 `json:"form_submit,omitempty"`
	FormPreflight *formSubmitPreflight `json:"form_preflight,omitempty"`
}

type formSubmitPreflight struct {
	Ready           bool `json:"ready"`
	SameOrigin      bool `json:"same_origin"`
	Post            bool `json:"post"`
	HiddenToken     bool `json:"hidden_token_present"`
	FormDataMatches bool `json:"form_data_matches"`
}

type fillResult struct {
	URL      string     `json:"url"`
	Title    string     `json:"title"`
	Selector string     `json:"selector"`
	Count    int        `json:"count"`
	Filled   bool       `json:"filled"`
	Trial    bool       `json:"trial,omitempty"`
	Force    bool       `json:"force,omitempty"`
	Verified *bool      `json:"verified,omitempty"`
	Value    string     `json:"value"`
	Previous string     `json:"previous"`
	Error    *evalError `json:"error,omitempty"`
}

type locatorActionOptions struct {
	Position      int
	By            string
	Role          string
	TestIDAttr    string
	Exact         bool
	IncludeHidden bool
	Limit         int
}

type typeResult struct {
	URL      string     `json:"url"`
	Title    string     `json:"title"`
	Selector string     `json:"selector"`
	Count    int        `json:"count"`
	Typing   bool       `json:"typing"`
	Trial    bool       `json:"trial,omitempty"`
	Force    bool       `json:"force,omitempty"`
	Typed    string     `json:"typed"`
	Previous string     `json:"previous"`
	Value    string     `json:"value,omitempty"`
	Kind     string     `json:"kind,omitempty"`
	Strategy string     `json:"strategy,omitempty"`
	Verified *bool      `json:"verified,omitempty"`
	Error    *evalError `json:"error,omitempty"`
}

type pressResult struct {
	URL        string     `json:"url"`
	Title      string     `json:"title"`
	Selector   string     `json:"selector"`
	Key        string     `json:"key"`
	Count      int        `json:"count"`
	Dispatched bool       `json:"dispatched"`
	Trial      bool       `json:"trial,omitempty"`
	Verified   *bool      `json:"verified,omitempty"`
	Error      *evalError `json:"error,omitempty"`
}

type hoverResult struct {
	URL      string     `json:"url"`
	Title    string     `json:"title"`
	Selector string     `json:"selector"`
	Count    int        `json:"count"`
	Hovered  bool       `json:"hovered"`
	Trial    bool       `json:"trial,omitempty"`
	Force    bool       `json:"force,omitempty"`
	X        float64    `json:"x"`
	Y        float64    `json:"y"`
	Error    *evalError `json:"error,omitempty"`
}

type dragResult struct {
	URL      string     `json:"url"`
	Title    string     `json:"title"`
	Selector string     `json:"selector"`
	Count    int        `json:"count"`
	Dragged  bool       `json:"dragged"`
	Trial    bool       `json:"trial,omitempty"`
	Force    bool       `json:"force,omitempty"`
	DeltaX   int        `json:"delta_x"`
	DeltaY   int        `json:"delta_y"`
	StartX   float64    `json:"start_x"`
	StartY   float64    `json:"start_y"`
	EndX     float64    `json:"end_x"`
	EndY     float64    `json:"end_y"`
	Error    *evalError `json:"error,omitempty"`
}

type frameTreeResponse struct {
	FrameTree *frameTreeNode `json:"frameTree"`
}

type frameTreeNode struct {
	Frame       *frameInfo      `json:"frame"`
	ChildFrames []frameTreeNode `json:"childFrames"`
}

type frameInfo struct {
	LoaderID       string `json:"loaderId"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	URL            string `json:"url"`
	SecurityOrigin string `json:"securityOrigin"`
	MimeType       string `json:"mimeType"`
}

type frameSummary struct {
	FrameID        string `json:"frame_id"`
	Name           string `json:"name"`
	URL            string `json:"url"`
	SecurityOrigin string `json:"security_origin"`
	MimeType       string `json:"mime_type"`
	ParentID       string `json:"parent_id"`
	ChildCount     int    `json:"child_count"`
}

func (a *app) newClickCommand() *cobra.Command {
	var targetID, frameID string
	var targetIndex int
	var urlContains string
	var titleContains string
	var strategy, formTokenName string
	var locatorOpts locatorActionOptions
	var selection locatorPositionFlags
	var snapshotRef bool
	var activate bool
	var waitText string
	var waitSelector string
	var waitURL string
	var waitURLContains string
	var waitPopup bool
	var waitPopupURL string
	var waitPopupTitle string
	var waitDownload bool
	var waitDownloadURL string
	var waitDownloadFilename string
	var waitDownloadState string
	var waitDownloadDir string
	var waitDownloadRedact string
	var waitDialog bool
	var waitDialogType string
	var waitDialogMessage string
	var waitDialogMessageContains string
	var waitDialogAction string
	var waitDialogPromptText string
	var waitDialogRedact string
	var waitFileChooser bool
	var waitFileChooserMode string
	var waitRequest bool
	var waitRequestURL string
	var waitRequestMatchURL string
	var waitRequestMethod string
	var waitRequestResourceType string
	var waitRequestRedact string
	var waitResponse bool
	var waitResponseURL string
	var waitResponseMatchURL string
	var waitResponseMethod string
	var waitResponseResourceType string
	var waitResponseStatus int
	var waitResponseStatusMin int
	var waitResponseStatusMax int
	var waitResponseRedact string
	var diagnosticsOut string
	var poll time.Duration
	var trial bool
	var force bool
	cmd := &cobra.Command{
		Use:     "click <selector-or-locator>",
		Example: "  cdp click <reference> --snapshot-ref --target <target-id> --json\n  cdp click <reference> --snapshot-ref --target <target-id> --frame <frame-id> --json",
		Short:   "Click the first matching element by CSS selector or strict locator",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
				return err
			}
			strategy = strings.ToLower(strings.TrimSpace(strategy))
			if strategy == "" {
				strategy = "auto"
			}
			if strategy != "auto" && strategy != "dom" && strategy != "raw-input" {
				return commandError("usage", "usage", "--strategy must be auto, dom, or raw-input", ExitUsage, []string{"cdp click main --strategy raw-input --json"})
			}
			if cmd.Flags().Changed("form-submit-token") {
				if strings.TrimSpace(formTokenName) == "" || strategy == "dom" {
					return commandError("usage", "usage", "--form-submit-token requires a hidden input name and browser mouse events", ExitUsage, nil)
				}
				strategy = "raw-input"
			}
			stateWaitCount := 0
			if strings.TrimSpace(waitText) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitSelector) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURL) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURLContains) != "" {
				stateWaitCount++
			}
			if stateWaitCount > 1 {
				return commandError("usage", "usage", "use only one state wait mode: --wait-text, --wait-selector, --wait-url, or --wait-url-contains", ExitUsage, []string{"cdp click button --wait-url-contains /results --json"})
			}
			waitPopup = waitPopup || strings.TrimSpace(waitPopupURL) != "" || strings.TrimSpace(waitPopupTitle) != ""
			waitDownload = waitDownload || cmd.Flags().Changed("wait-download-url") || cmd.Flags().Changed("wait-download-filename") || cmd.Flags().Changed("wait-download-state") || cmd.Flags().Changed("download-dir") || cmd.Flags().Changed("wait-download-redact")
			waitDialog = waitDialog || cmd.Flags().Changed("wait-dialog-type") || cmd.Flags().Changed("wait-dialog-message") || cmd.Flags().Changed("wait-dialog-message-contains") || cmd.Flags().Changed("wait-dialog-action") || cmd.Flags().Changed("wait-dialog-prompt-text") || cmd.Flags().Changed("wait-dialog-redact")
			waitFileChooser = waitFileChooser || cmd.Flags().Changed("wait-file-chooser-mode")
			waitRequest = waitRequest || cmd.Flags().Changed("wait-request-url") || cmd.Flags().Changed("wait-request-match-url") || cmd.Flags().Changed("wait-request-method") || cmd.Flags().Changed("wait-request-resource-type") || cmd.Flags().Changed("wait-request-redact")
			waitResponse = waitResponse || cmd.Flags().Changed("wait-response-url") || cmd.Flags().Changed("wait-response-match-url") || cmd.Flags().Changed("wait-response-method") || cmd.Flags().Changed("wait-response-resource-type") || cmd.Flags().Changed("wait-response-status") || cmd.Flags().Changed("wait-response-status-min") || cmd.Flags().Changed("wait-response-status-max") || cmd.Flags().Changed("wait-response-redact")
			waitModeCount := 0
			if stateWaitCount > 0 {
				waitModeCount++
			}
			if waitPopup {
				waitModeCount++
			}
			if waitDownload {
				waitModeCount++
			}
			if waitDialog {
				waitModeCount++
			}
			if waitFileChooser {
				waitModeCount++
			}
			if waitRequest {
				waitModeCount++
			}
			if waitResponse {
				waitModeCount++
			}
			if waitModeCount > 1 {
				return commandError("usage", "usage", "use only one click wait mode: --wait-popup, --wait-download, --wait-dialog, --wait-file-chooser, --wait-request, --wait-response, --wait-text, --wait-selector, --wait-url, or --wait-url-contains", ExitUsage, []string{"cdp click 'Sign in' --by role --role link --wait-popup --json"})
			}
			if poll <= 0 {
				return commandError("usage", "usage", "--poll must be positive", ExitUsage, []string{"cdp click button --wait-text Done --poll 250ms --json"})
			}
			if trial && stateWaitCount > 0 {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use state wait flags", ExitUsage, []string{"cdp click 'Search' --by role --role button --wait-url-contains /results --json"})
			}
			if trial && waitPopup {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use --wait-popup", ExitUsage, []string{"cdp click 'Sign in' --by role --role link --wait-popup --json"})
			}
			if trial && waitDownload {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use --wait-download", ExitUsage, []string{"cdp click 'Download' --by role --role link --wait-download --json"})
			}
			if trial && waitDialog {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use --wait-dialog", ExitUsage, []string{"cdp click 'Delete' --by role --role button --wait-dialog --json"})
			}
			if trial && waitFileChooser {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use --wait-file-chooser", ExitUsage, []string{"cdp click 'Upload' --by label --wait-file-chooser --json"})
			}
			if trial && waitRequest {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use --wait-request", ExitUsage, []string{"cdp click 'Save' --by role --role button --wait-request --json"})
			}
			if trial && waitResponse {
				return commandError("usage", "usage", "--trial does not dispatch a click, so it cannot use --wait-response", ExitUsage, []string{"cdp click 'Save' --by role --role button --wait-response --json"})
			}
			if trial && strings.TrimSpace(diagnosticsOut) != "" {
				return commandError("usage", "usage", "--trial returns actionability diagnostics inline; omit --diagnostics-out", ExitUsage, []string{"cdp click 'Search' --by role --role button --trial --json"})
			}
			if err := selection.normalize(cmd, &locatorOpts); err != nil {
				return err
			}

			if snapshotRef {
				if err := validateSnapshotReferenceOptions(cmd, targetID, selection.first); err != nil {
					return err
				}
			}

			stateWaitCriteria := actionWaitCriteria{Text: waitText, Selector: waitSelector, URL: waitURL, URLContains: waitURLContains}
			if frameID != "" {
				if targetID == "" {
					return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, []string{"cdp click --help"})
				}
				if strategy == "dom" {
					return commandError("usage", "usage", "--frame requires browser mouse events and supports --trial, state waits, and popup, download, dialog, file chooser, request, or response waits", ExitUsage, []string{"cdp click --help"})
				}
			}

			var network clickNetworkWait
			if waitRequest || waitResponse {
				if waitRequest {
					network.kind = networkWaitKindRequest
					network.criteria = networkWaitCriteria{
						URL:          waitRequestURL,
						URLContains:  waitRequestMatchURL,
						Method:       waitRequestMethod,
						ResourceType: waitRequestResourceType,
					}
					network.redact = waitRequestRedact
				} else {
					network.kind = networkWaitKindResponse
					network.criteria = networkWaitCriteria{
						URL:          waitResponseURL,
						URLContains:  waitResponseMatchURL,
						Method:       waitResponseMethod,
						ResourceType: waitResponseResourceType,
						Status:       waitResponseStatus,
						StatusMin:    waitResponseStatusMin,
						StatusMax:    waitResponseStatusMax,
						StatusSet:    cmd.Flags().Changed("wait-response-status"),
						StatusMinSet: cmd.Flags().Changed("wait-response-status-min"),
						StatusMaxSet: cmd.Flags().Changed("wait-response-status-max"),
					}
					network.redact = waitResponseRedact
				}
				if err := normalizeNetworkWaitCriteria(&network.criteria); err != nil {
					return err
				}
				redactor, err := networkWaitRedactor(network.redact)
				if err != nil {
					return err
				}
				network.redactor = redactor
			}

			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			if frameID != "" && target.TargetID != targetID {
				return targetNotFound("--frame requires an exact page --target")
			}

			if activate {
				if err := cdp.ActivateTargetWithClient(ctx, client, target.TargetID); err != nil {
					return commandError("connection_failed", "connection", fmt.Sprintf("activate target %s: %v", target.TargetID, err), ExitConnection, []string{"cdp page activate --json"})
				}
			}

			var writeDiagnostics func(map[string]any, string, clickResult) error
			if strings.TrimSpace(diagnosticsOut) != "" {
				writeDiagnostics = func(report map[string]any, selector string, click clickResult) error {
					return writeClickDiagnostics(diagnosticsOut, selector, strategy, activate, force, stateWaitCriteria, a.clickTimeout(), click, report)
				}
			}

			var popupCriteria popupWaitCriteria
			if waitPopup {
				popupCriteria = popupWaitCriteria{
					OpenerID: target.TargetID, OpenerFrameID: frameID,
					URLContains: strings.TrimSpace(waitPopupURL),
					Title:       strings.TrimSpace(waitPopupTitle),
				}
			}

			var download *clickDownloadWait
			if waitDownload {
				explicitDownloadDir := strings.TrimSpace(waitDownloadDir)
				download = &clickDownloadWait{opts: downloadWaitOptions{
					Criteria: downloadWaitCriteria{
						URLContains:      strings.TrimSpace(waitDownloadURL),
						FilenameContains: strings.TrimSpace(waitDownloadFilename),
						State:            strings.TrimSpace(waitDownloadState),
						FrameID:          frameID,
					},
					DownloadDir:               explicitDownloadDir,
					Redact:                    waitDownloadRedact,
					FinalizeSuggestedFilename: explicitDownloadDir != "",
				}}
				if err := a.normalizeDownloadWaitOptions(&download.opts); err != nil {
					return err
				}
				download.redactor, err = networkWaitRedactor(download.opts.Redact)
				if err != nil {
					return err
				}
			}

			var fileChooser *fileChooserWaitCriteria
			if waitFileChooser {
				fileChooser = &fileChooserWaitCriteria{Mode: waitFileChooserMode, FrameID: frameID}
				if err := normalizeFileChooserWaitCriteria(fileChooser); err != nil {
					return err
				}
			}

			var dialog *dialogWaitOptions
			if waitDialog {
				dialog = &dialogWaitOptions{
					Criteria: dialogWaitCriteria{
						FrameID:         frameID,
						Type:            waitDialogType,
						Message:         waitDialogMessage,
						MessageContains: waitDialogMessageContains,
					},
					Action:     waitDialogAction,
					PromptText: waitDialogPromptText,
					Redact:     waitDialogRedact,
				}
				if err := normalizeDialogWaitOptions(dialog); err != nil {
					return err
				}
			}

			if frameID != "" {
				return a.runFrameClick(ctx, client, session, target, targetID, frameID, args[0], locatorOpts, snapshotRef, trial, force, poll, stateWaitCriteria, network, popupCriteria, download, fileChooser, dialog, formTokenName, writeDiagnostics)
			}

			selector := args[0]
			var locator *locatorFindResult
			var snapshotObject string
			if snapshotRef {
				snapshotObject, _, err = resolveSnapshotElement(ctx, session, session.TargetID, "", 0, args[0])
				if snapshotObject != "" {
					defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": snapshotObjectGroup}, nil)
				}
			} else {
				selector, locator, err = resolveActionSelector(ctx, session, args[0], locatorOpts, "click")
			}
			if err != nil {
				return err
			}

			probe := func() (actionabilityResult, error) {
				if snapshotObject == "" {
					return evaluateActionabilityWithStrategy(ctx, session, selector, "click", strategy)
				}
				var result actionabilityResult
				err := evaluateSnapshotElement(ctx, session, snapshotObject, actionabilityExpressionForElement(selector, "click", strategy, true), false, &result)
				return result, err
			}
			actionability, err := probe()
			if err != nil {
				return err
			}
			if actionability.Error != nil {
				return invalidSelectorError(selector, actionability.Error, "cdp click main --trial --json")
			}
			prepareActionability(&actionability, "click", trial, force)
			bindSemanticLocatorIdentity(&actionability, locator)
			var autoScroll *scrollResult
			if !trial && shouldAutoScrollBeforePointerAction("click", actionability) {
				var scrolled scrollResult
				if snapshotObject == "" {
					scrolled, err = autoScrollPointerTarget(ctx, session, selector)
				} else {
					err = evaluateSnapshotElement(ctx, session, snapshotObject, scrollExpressionForElement(selector, "center", "nearest", true, true), false, &scrolled)
				}
				if err != nil {
					return err
				}
				autoScroll = &scrolled
				if semanticLocatorNeedsIdentityBinding(locator) {
					autoScroll.Selector = args[0]
				}
				if scrolled.Error == nil && scrolled.After.InViewport {
					actionability, err = probe()
					if err != nil {
						return err
					}
					if actionability.Error != nil {
						return invalidSelectorError(selector, actionability.Error, "cdp click main --trial --json")
					}
					prepareActionability(&actionability, "click", trial, force)
					bindSemanticLocatorIdentity(&actionability, locator)
				}
			}
			if trial {
				evidenceSelector := publicActionSelector(args[0], selector, locator)
				actionability.Selector = evidenceSelector
				result := clickResult{
					URL:      actionability.URL,
					Title:    actionability.Title,
					Selector: evidenceSelector,
					Count:    actionability.Count,
					Clicked:  false,
					Trial:    true,
					Force:    force,
					Strategy: strategy,
					X:        actionability.Point.X,
					Y:        actionability.Point.Y,
					Rect:     actionability.Rect,
				}
				report := map[string]any{
					"ok":            actionability.Actionable,
					"action":        "trial",
					"target":        pageRow(target),
					"before_target": pageRow(target),
					"after_target":  pageRow(target),
					"final_target":  pageRow(target),
					"page_state":    clickPageState(target, target),
					"click":         result,
					"actionability": actionability,
				}
				if locator != nil {
					report["locator"] = locator
					if !semanticLocatorNeedsIdentityBinding(locator) {
						report["resolved_selector"] = selector
					}
				}
				if !actionability.Actionable {
					return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("click", evidenceSelector, actionability), ExitCheckFailed, actionabilityRemediations("click", args[0], evidenceSelector, locatorOpts), report)
				}
				return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, evidenceSelector), report)
			}
			if !actionability.Actionable {
				return blockedClickActionabilityError(target, selector, args[0], strategy, force, locatorOpts, locator, actionability, autoScroll)
			}

			var popupBaseline []popupWaitTarget
			var popupReport map[string]any
			var popupErr error
			var downloadReport map[string]any
			var downloadErr error
			var dialogReport map[string]any
			var dialogErr error
			var fileChooserReport map[string]any
			var fileChooserErr error
			var networkReport map[string]any
			var networkErr error
			if waitPopup {
				var cleanup func()
				popupBaseline, cleanup, err = armClickPopupWait(ctx, client, popupCriteria)
				if err != nil {
					return err
				}
				defer cleanup()
			}

			if download != nil {
				cleanup, err := download.arm(ctx, client, target.TargetID)
				if err != nil {
					return err
				}
				defer cleanup()
			}

			if fileChooser != nil {
				cleanup, err := armClickFileChooserWait(ctx, client, session.SessionID, target.TargetID)
				if err != nil {
					return err
				}
				defer cleanup()
			}
			if waitRequest || waitResponse {
				if err := setupNetworkEventWait(ctx, client, session.SessionID); err != nil {
					return commandError("connection_failed", "connection", fmt.Sprintf("click %s wait target %s: %v", network.kind, target.TargetID, err), ExitConnection, []string{"cdp pages --json", "cdp doctor --json"})
				}
				if _, err := client.DrainEvents(ctx); err != nil {
					return commandError("connection_failed", "connection", fmt.Sprintf("click %s wait target %s: %v", network.kind, target.TargetID, err), ExitConnection, []string{"cdp pages --json", "cdp doctor --json"})
				}
			}

			if dialog != nil {
				if err := armClickDialogWait(ctx, client, session, *dialog); err != nil {
					return err
				}
			}

			if semanticLocatorNeedsIdentityBinding(locator) {
				actionability, err = probe()
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp click main --trial --json")
				}
				prepareActionability(&actionability, "click", false, force)
				bindSemanticLocatorIdentity(&actionability, locator)
				backendNodeID, identityErr := queryBackendNodeID(ctx, session, selector)
				bindSemanticBackendIdentity(&actionability, locator, backendNodeID, identityErr)
				if !actionability.Actionable {
					return blockedClickActionabilityError(target, selector, args[0], strategy, force, locatorOpts, locator, actionability, autoScroll)
				}
			}

			clickStrategy := strategy
			if (waitPopup || waitDownload || waitDialog || waitFileChooser || waitRequest || waitResponse) && clickStrategy == "auto" {
				clickStrategy = "raw-input"
			}
			eventWaitStart := time.Now()
			var runClick func(context.Context, func(context.Context) error) error
			if dialog != nil {
				runClick = func(ctx context.Context, dispatch func(context.Context) error) error {
					var err error
					dialogReport, dialogErr, err = clickWithDialogWait(ctx, client, session, *dialog, a.effectiveNetworkWaitTimeout(), dispatch)
					return err
				}
			}
			result, err := performClickWithDispatch(ctx, session, selector, clickStrategy, formTokenName, snapshotObject, runClick)
			if err != nil {
				return err
			}
			result.Force = force
			if result.Error != nil {
				return invalidSelectorError(publicActionSelector(args[0], selector, locator), result.Error, "cdp click main --json")
			}
			if result.FormPreflight != nil && !result.FormPreflight.Ready {
				return commandErrorWithData("form_preflight_failed", "check_failed", "form preflight failed before click dispatch", ExitCheckFailed, nil, map[string]any{"form_preflight": result.FormPreflight})
			}
			if dialogReport != nil && dialogReport["ok"] == true {
				result.Clicked = true
			}
			if !result.Clicked && dialogErr == nil {
				evidenceSelector := publicActionSelector(args[0], selector, locator)
				return commandError(
					"invalid_selector",
					"usage",
					fmt.Sprintf("no matching element found for selector %q", evidenceSelector),
					ExitUsage,
					[]string{"cdp click main --json"},
				)
			}
			evidenceSelector := publicActionSelector(args[0], selector, locator)
			result.Selector = evidenceSelector
			actionability.Selector = evidenceSelector

			verified := true
			var verification *waitResult
			if stateWaitCriteria.Has() {
				wait, err := waitForActionVerification(ctx, session, poll, stateWaitCriteria)
				if err != nil {
					return err
				}
				verification = &wait
				verified = wait.Matched
				if !verified && clickStrategy == "auto" && !result.FormSubmit && snapshotObject == "" {
					fallback, err := performClick(ctx, session, selector, "raw-input", "")
					if err != nil {
						return err
					}
					if fallback.Error != nil {
						return invalidSelectorError(selector, fallback.Error, "cdp click main --strategy raw-input --json")
					}
					result = fallback
					wait, err = waitForActionVerification(ctx, session, poll, stateWaitCriteria)
					if err != nil {
						return err
					}
					verification = &wait
					verified = wait.Matched
				}
				result.Verified = &verified
			}
			if waitPopup {
				observation, err := collectPopupEvent(ctx, client, popupBaseline, popupCriteria)
				popupReport = popupWaitReport(observation, popupCriteria, target, time.Since(eventWaitStart), a.effectiveNetworkWaitTimeout(), len(popupBaseline))
				verified = observation.Matched
				result.Verified = &verified
				if err != nil {
					popupErr = err
				}
			}
			if download != nil {
				downloadReport, verified, downloadErr = download.collect(ctx, client, target, eventWaitStart, a.effectiveNetworkWaitTimeout())
				result.Verified = &verified
			}
			if dialogReport != nil {
				verified = dialogReport["ok"] == true && dialogErr == nil
				result.Verified = &verified
			}
			if fileChooser != nil {
				observation, err := collectFileChooserEvent(ctx, client, session.SessionID, *fileChooser)
				fileChooserReport = fileChooserWaitReport(observation, *fileChooser, time.Since(eventWaitStart), a.effectiveNetworkWaitTimeout())
				fileChooserReport["target"] = pageRow(target)
				verified = observation.Matched
				result.Verified = &verified
				if err != nil {
					fileChooserErr = err
				}
			}
			if network.kind != "" {
				networkReport, verified, networkErr = network.collect(ctx, client, session, target, eventWaitStart, a.effectiveNetworkWaitTimeout())
				result.Verified = &verified
			}

			finalTarget, refreshErr := refreshedClickTarget(ctx, client, target)
			urlChanged := target.URL != finalTarget.URL
			if verification != nil && verification.Kind == "url" {
				redactActionURLs(&target.URL, &finalTarget.URL, &result.URL, &actionability.URL)
			}
			pageState := clickPageState(target, finalTarget)
			pageState["url_changed"] = urlChanged
			result.TargetID = finalTarget.TargetID
			result.FinalURL = finalTarget.URL
			result.FinalTitle = finalTarget.Title

			report := map[string]any{
				"ok":            verified,
				"action":        "clicked",
				"target":        pageRow(finalTarget),
				"before_target": pageRow(target),
				"after_target":  pageRow(finalTarget),
				"final_target":  pageRow(finalTarget),
				"page_state":    pageState,
				"click":         result,
				"actionability": actionability,
			}
			if targetIndex > 0 {
				report["target_index"] = targetIndex
			}
			if locator != nil {
				report["locator"] = locator
				if !semanticLocatorNeedsIdentityBinding(locator) {
					report["resolved_selector"] = selector
				}
			}
			if autoScroll != nil {
				report["auto_scroll"] = autoScroll
			}
			if refreshErr != nil {
				report["target_refresh"] = map[string]any{
					"ok":        false,
					"target_id": target.TargetID,
					"error":     refreshErr.Error(),
				}
			}
			if verification != nil {
				report["verification"] = verification
			}
			if popupReport != nil {
				addPopupWaitToClickReport(report, popupReport)
			}
			if downloadReport != nil {
				addDownloadWaitToClickReport(report, downloadReport)
			}
			if dialogReport != nil {
				addDialogWaitToClickReport(report, dialogReport)
			}
			if fileChooserReport != nil {
				addFileChooserWaitToClickReport(report, fileChooserReport)
			}
			if networkReport != nil {
				addNetworkWaitToClickReport(report, network.kind, networkReport)
			}
			if writeDiagnostics != nil {
				if err := writeDiagnostics(report, evidenceSelector, result); err != nil {
					return err
				}
			}
			if popupErr != nil {
				return popupWaitError(ctx, target.TargetID, popupCriteria, report, popupErr)
			}
			if downloadErr != nil {
				return downloadWaitError(ctx, target.TargetID, download.opts, report, downloadErr)
			}
			if dialogErr != nil {
				return dialogWaitError(ctx, target.TargetID, *dialog, report, dialogErr)
			}
			if fileChooserErr != nil {
				return fileChooserWaitError(ctx, target.TargetID, *fileChooser, report, fileChooserErr)
			}
			if networkErr != nil {
				return networkWaitError(ctx, target.TargetID, network.kind, network.criteria, report, networkErr)
			}
			human := fmt.Sprintf("clicked\t%s\t%s", target.TargetID, result.Selector)
			if waitPopup {
				human = fmt.Sprintf("clicked-popup\t%s\t%s", target.TargetID, result.Selector)
			}
			if waitDownload {
				human = fmt.Sprintf("clicked-download\t%s\t%s", target.TargetID, result.Selector)
			}
			if waitDialog {
				human = fmt.Sprintf("clicked-dialog\t%s\t%s", target.TargetID, result.Selector)
			}
			if waitFileChooser {
				human = fmt.Sprintf("clicked-file-chooser\t%s\t%s", target.TargetID, result.Selector)
			}
			if waitRequest {
				human = fmt.Sprintf("clicked-request\t%s\t%s", target.TargetID, result.Selector)
			}
			if waitResponse {
				human = fmt.Sprintf("clicked-response\t%s\t%s", target.TargetID, result.Selector)
			}
			if strings.TrimSpace(waitURL) != "" || strings.TrimSpace(waitURLContains) != "" {
				human = fmt.Sprintf("clicked-url\t%s\t%s", target.TargetID, result.Selector)
			}
			if !verified {
				human = fmt.Sprintf("click-unverified\t%s\t%s", target.TargetID, result.Selector)
			}
			return a.render(ctx, human, report)
		},
	}
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target, also scopes state and network waits")
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&strategy, "strategy", "auto", "auto uses a DOM click by default and browser mouse events for event waits. dom uses element.click(). raw-input sends browser mouse events")
	cmd.Flags().StringVar(&formTokenName, "form-submit-token", "", "use browser mouse events after boolean-only same-origin POST preflight with the named hidden input")
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&snapshotRef, "snapshot-ref", false, "use a reference from a11y snapshot --refs for a click")
	selection.bind(cmd)
	cmd.Flags().BoolVar(&activate, "activate", false, "bring the target page to the foreground before clicking")
	cmd.Flags().StringVar(&waitText, "wait-text", "", "verify by waiting until visible page text contains this string")
	cmd.Flags().StringVar(&waitSelector, "wait-selector", "", "verify by waiting until this CSS selector matches")
	cmd.Flags().StringVar(&waitURL, "wait-url", "", "verify by waiting until the page or selected frame URL exactly matches this URL")
	cmd.Flags().StringVar(&waitURLContains, "wait-url-contains", "", "verify by waiting until the page or selected frame URL contains this string")
	cmd.Flags().BoolVar(&waitPopup, "wait-popup", false, "wait for a popup or new tab opened by this click")
	cmd.Flags().StringVar(&waitPopupURL, "wait-popup-url", "", "substring that the popup URL must contain; implies --wait-popup")
	cmd.Flags().StringVar(&waitPopupTitle, "wait-popup-title", "", "substring that the popup title must contain; implies --wait-popup")
	cmd.Flags().BoolVar(&waitDownload, "wait-download", false, "wait for a browser download started by this click")
	cmd.Flags().StringVar(&waitDownloadURL, "wait-download-url", "", "substring that the download URL must contain; implies --wait-download")
	cmd.Flags().StringVar(&waitDownloadFilename, "wait-download-filename", "", "substring that the suggested filename must contain; implies --wait-download")
	cmd.Flags().StringVar(&waitDownloadState, "wait-download-state", "completed", "download wait state when --wait-download is used: started or completed")
	cmd.Flags().StringVar(&waitDownloadDir, "download-dir", "", "directory where Chrome should save downloaded files; implies --wait-download")
	cmd.Flags().StringVar(&waitDownloadRedact, "wait-download-redact", "safe", "redaction preset for returned download URL: safe or none")
	cmd.Flags().BoolVar(&waitDialog, "wait-dialog", false, "wait for a JavaScript dialog opened by this click")
	cmd.Flags().StringVar(&waitDialogType, "wait-dialog-type", "", "dialog type to match: alert, confirm, prompt, or beforeunload; implies --wait-dialog")
	cmd.Flags().StringVar(&waitDialogMessage, "wait-dialog-message", "", "exact dialog message to match; implies --wait-dialog")
	cmd.Flags().StringVar(&waitDialogMessageContains, "wait-dialog-message-contains", "", "substring that the dialog message must contain; implies --wait-dialog")
	cmd.Flags().StringVar(&waitDialogAction, "wait-dialog-action", "none", "handle the matched dialog when --wait-dialog is used: none, accept, or dismiss")
	cmd.Flags().StringVar(&waitDialogPromptText, "wait-dialog-prompt-text", "", "prompt text to send when --wait-dialog-action accept handles a prompt dialog")
	cmd.Flags().StringVar(&waitDialogRedact, "wait-dialog-redact", "safe", "redaction preset for returned dialog URL: safe or none")
	cmd.Flags().BoolVar(&waitFileChooser, "wait-file-chooser", false, "wait for a file chooser opened by this click")
	cmd.Flags().StringVar(&waitFileChooserMode, "wait-file-chooser-mode", "", "file chooser mode to match: selectSingle/single or selectMultiple/multiple; implies --wait-file-chooser")
	cmd.Flags().BoolVar(&waitRequest, "wait-request", false, "wait for a matching network request triggered by this click")
	cmd.Flags().StringVar(&waitRequestURL, "wait-request-url", "", "exact request URL to match; implies --wait-request")
	cmd.Flags().StringVar(&waitRequestMatchURL, "wait-request-match-url", "", "substring that the request URL must contain; implies --wait-request")
	cmd.Flags().StringVar(&waitRequestMethod, "wait-request-method", "", "HTTP method to match, such as GET or POST; implies --wait-request")
	cmd.Flags().StringVar(&waitRequestResourceType, "wait-request-resource-type", "", "CDP resource type to match, such as Document, Fetch, XHR, or Script; implies --wait-request")
	cmd.Flags().StringVar(&waitRequestRedact, "wait-request-redact", "safe", "redaction preset for returned request URL: safe or none; implies --wait-request")
	cmd.Flags().BoolVar(&waitResponse, "wait-response", false, "wait for a matching network response triggered by this click")
	cmd.Flags().StringVar(&waitResponseURL, "wait-response-url", "", "exact response URL to match; implies --wait-response")
	cmd.Flags().StringVar(&waitResponseMatchURL, "wait-response-match-url", "", "substring that the response URL must contain; implies --wait-response")
	cmd.Flags().StringVar(&waitResponseMethod, "wait-response-method", "", "HTTP method of the request to match when it was observed; implies --wait-response")
	cmd.Flags().StringVar(&waitResponseResourceType, "wait-response-resource-type", "", "CDP resource type to match, such as Document, Fetch, XHR, or Script; implies --wait-response")
	cmd.Flags().IntVar(&waitResponseStatus, "wait-response-status", 0, "exact HTTP status to match; implies --wait-response")
	cmd.Flags().IntVar(&waitResponseStatusMin, "wait-response-status-min", 0, "minimum HTTP status to match; implies --wait-response")
	cmd.Flags().IntVar(&waitResponseStatusMax, "wait-response-status-max", 0, "maximum HTTP status to match; implies --wait-response")
	cmd.Flags().StringVar(&waitResponseRedact, "wait-response-redact", "safe", "redaction preset for returned response URL: safe or none; implies --wait-response")
	cmd.Flags().StringVar(&diagnosticsOut, "diagnostics-out", "", "optional path for privacy-preserving click diagnostics JSON")
	cmd.Flags().DurationVar(&poll, "poll", 250*time.Millisecond, "poll interval while waiting for verification")
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without dispatching the click")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential click actionability checks and record skipped checks in JSON")
	return cmd
}

func performClick(ctx context.Context, session *cdp.PageSession, selector, strategy, formTokenName string) (clickResult, error) {
	return performClickWithDispatch(ctx, session, selector, strategy, formTokenName, "", nil)
}

func performClickWithDispatch(ctx context.Context, session *cdp.PageSession, selector, strategy, formTokenName, snapshotObject string, run func(context.Context, func(context.Context) error) error) (clickResult, error) {
	if run == nil {
		run = func(ctx context.Context, dispatch func(context.Context) error) error { return dispatch(ctx) }
	}
	evaluate := func(ctx context.Context, expression, label string, out *clickResult) error {
		if snapshotObject == "" {
			return evaluateJSONValue(ctx, session, expression, label, out)
		}
		return evaluateSnapshotElement(ctx, session, snapshotObject, expression, false, out)
	}

	if strategy == "auto" || strategy == "dom" {
		var result clickResult
		if err := run(ctx, func(ctx context.Context) error {
			return evaluate(ctx, clickExpressionForElement(selector, snapshotObject != ""), "click", &result)
		}); err != nil {
			return clickResult{}, err
		}
		result.Strategy = "dom"
		return result, nil
	}
	var result clickResult
	if err := evaluate(ctx, rawClickPointExpressionForElement(selector, formTokenName, snapshotObject != ""), "click point", &result); err != nil {
		return clickResult{}, err
	}
	if result.Error != nil || !result.Clicked {
		return result, nil
	}
	if err := run(ctx, func(ctx context.Context) error {
		var beforePress func(context.Context) error
		if snapshotObject != "" {
			beforePress = func(ctx context.Context) error {
				return checkSnapshotClickPoint(ctx, session, snapshotObject, result.X, result.Y)
			}
		}
		return dispatchMouseClick(ctx, session, result.X, result.Y, true, beforePress)
	}); err != nil {
		return clickResult{}, err
	}
	result.Strategy = "raw-input"
	return result, nil
}

func blockedClickActionabilityError(
	target cdp.TargetInfo,
	selector string,
	query string,
	strategy string,
	force bool,
	locatorOpts locatorActionOptions,
	locator *locatorFindResult,
	actionability actionabilityResult,
	autoScroll *scrollResult,
) error {
	evidenceSelector := publicActionSelector(query, selector, locator)
	actionability.Selector = evidenceSelector
	result := clickResult{
		URL:      actionability.URL,
		Title:    actionability.Title,
		Selector: evidenceSelector,
		Count:    actionability.Count,
		Clicked:  false,
		Force:    force,
		Strategy: strategy,
		X:        actionability.Point.X,
		Y:        actionability.Point.Y,
		Rect:     actionability.Rect,
	}
	report := map[string]any{
		"ok":            false,
		"action":        "blocked",
		"target":        pageRow(target),
		"before_target": pageRow(target),
		"after_target":  pageRow(target),
		"final_target":  pageRow(target),
		"page_state":    clickPageState(target, target),
		"click":         result,
		"actionability": actionability,
	}
	if locator != nil {
		report["locator"] = locator
		if !semanticLocatorNeedsIdentityBinding(locator) {
			report["resolved_selector"] = selector
		}
	}
	if autoScroll != nil {
		report["auto_scroll"] = autoScroll
	}
	return commandErrorWithData(
		"actionability_failed",
		"check_failed",
		actionabilityFailureMessage("click", evidenceSelector, actionability),
		ExitCheckFailed,
		actionabilityRemediations("click", query, evidenceSelector, locatorOpts),
		report,
	)
}

func dispatchRawMouseClick(ctx context.Context, session *cdp.PageSession, x, y float64) error {
	return dispatchMouseClick(ctx, session, x, y, true, nil)
}

func dispatchMouseClick(ctx context.Context, session *cdp.PageSession, x, y float64, move bool, beforePress func(context.Context) error) error {
	events := []map[string]any{
		{"type": "mouseMoved", "x": x, "y": y, "button": "none"},
		{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1},
		{"type": "mouseReleased", "x": x, "y": y, "button": "left", "buttons": 0, "clickCount": 1},
	}
	if !move {
		events = events[1:]
	}
	for _, event := range events {
		if beforePress != nil && event["type"] == "mousePressed" {
			if err := beforePress(ctx); err != nil {
				return err
			}
		}
		params, _ := json.Marshal(event)
		if _, err := session.Exec(ctx, "Input.dispatchMouseEvent", params); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("dispatch raw mouse event target %s: %v", session.TargetID, err), ExitConnection, []string{"cdp protocol exec Input.dispatchMouseEvent --params '{\"type\":\"mousePressed\",\"x\":100,\"y\":100,\"button\":\"left\",\"buttons\":1,\"clickCount\":1}' --json"})
		}
	}
	return nil
}

func addLocatorActionFlags(cmd *cobra.Command, opts *locatorActionOptions) {
	cmd.Flags().StringVar(&opts.By, "by", "css", "locator strategy before action/assertion: css, role, text, label, placeholder, alt, title, or test-id")
	cmd.Flags().StringVar(&opts.Role, "role", "", "ARIA role to match when --by role is used")
	cmd.Flags().StringVar(&opts.TestIDAttr, "test-id-attr", "data-testid", "attribute name for --by test-id")
	cmd.Flags().BoolVar(&opts.Exact, "exact", false, "require exact normalized text/name/attribute match for locator actions/assertions")
	cmd.Flags().BoolVar(&opts.IncludeHidden, "include-hidden", false, "include hidden locator matches before action/assertion")
	cmd.Flags().IntVar(&opts.Limit, "locator-limit", 20, "maximum locator matches to inspect before action/assertion")
}

type locatorPositionFlags struct {
	first bool
	nth   int
}

func (f *locatorPositionFlags) bind(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.first, "first", false, "explicitly select the first locator match")
	cmd.Flags().IntVar(&f.nth, "nth", 0, "explicitly select a zero-based locator match")
}

func (f locatorPositionFlags) normalize(cmd *cobra.Command, opts *locatorActionOptions) error {
	if cmd.Flags().Changed("nth") {
		if f.first || f.nth < 0 || f.nth >= opts.Limit {
			return commandError("usage", "usage", "--nth must be nonnegative, below --locator-limit, and used without --first", ExitUsage, []string{"cdp " + cmd.Name() + " --help"})
		}
		opts.Position = f.nth + 1
	}
	if f.first {
		opts.Position = 1
	}
	return normalizeLocatorActionOptions(opts)
}

func normalizeLocatorActionOptions(opts *locatorActionOptions) error {
	opts.By = normalizeLocatorStrategy(opts.By)
	opts.Role = strings.TrimSpace(opts.Role)
	opts.TestIDAttr = strings.TrimSpace(opts.TestIDAttr)
	return validateLocatorFindOptions(opts.By, opts.Role, opts.TestIDAttr, opts.Limit)
}

func resolveActionSelector(ctx context.Context, session *cdp.PageSession, query string, opts locatorActionOptions, action string) (string, *locatorFindResult, error) {
	return resolveActionSelectorInContext(ctx, session, 0, query, opts, action)
}

func resolveActionSelectorInContext(ctx context.Context, session *cdp.PageSession, contextID int, query string, opts locatorActionOptions, action string) (string, *locatorFindResult, error) {
	if opts.By == "css" && opts.Position == 0 {
		return query, nil, nil
	}

	var result locatorFindResult
	if err := evaluateJSONValueInContext(ctx, session, contextID, locatorFindExpression(opts.By, query, opts.Role, opts.Exact, opts.IncludeHidden || opts.By == "css", opts.TestIDAttr, opts.Limit), "locator action", &result); err != nil {
		return "", nil, err
	}
	if result.Error != nil {
		return "", &result, commandError(
			"invalid_locator",
			"usage",
			fmt.Sprintf("%s locator %s %q: %s", action, opts.By, query, result.Error.Message),
			ExitUsage,
			locatorActionRemediations(action, query, opts),
		)
	}
	if result.Count == 0 {
		return "", &result, commandError(
			"locator_not_found",
			"usage",
			fmt.Sprintf("%s locator %s %q matched no elements", action, opts.By, query),
			ExitUsage,
			locatorActionRemediations(action, query, opts),
		)
	}
	if opts.Position > 0 {
		if opts.Position > result.Count || opts.Position > len(result.Matches) {
			return "", &result, commandError("locator_position_out_of_range", "usage",
				fmt.Sprintf("%s locator %s %q matched %d elements, cannot select index %d", action, opts.By, query, result.Count, opts.Position-1),
				ExitUsage, locatorActionRemediations(action, query, opts))
		}
		result.Matches = result.Matches[opts.Position-1 : opts.Position]
		result.Returned = 1
	} else if result.Count != 1 || len(result.Matches) != 1 {
		return "", &result, commandError(
			"ambiguous_locator",
			"usage",
			fmt.Sprintf("%s locator %s %q matched %d elements; refine the locator before acting", action, opts.By, query, result.Count),
			ExitUsage,
			locatorActionRemediations(action, query, opts),
		)
	}

	match := result.Matches[0]
	selector := strings.TrimSpace(match.SelectorHint)
	if selector == "" || match.SelectorAmbiguous {
		selector = strings.TrimSpace(match.ResolvedNodeSelector)
	}
	if selector == "" {
		return "", &result, commandError(
			"ambiguous_locator",
			"usage",
			fmt.Sprintf("%s locator %s %q matched one element but did not preserve a unique resolved-node selector", action, opts.By, query),
			ExitUsage,
			[]string{locatorActionFindCommand(query, opts), "cdp snapshot --selector body --json"},
		)
	}
	if contextID != 0 || semanticLocatorNeedsIdentityBinding(&result) {
		backendNodeID, backendErr := actionBackendNodeID(ctx, session, contextID, selector)
		if backendErr != nil || backendNodeID == 0 {
			return "", &result, commandError(
				"locator_identity_unavailable",
				"check_failed",
				fmt.Sprintf("%s locator %s %q matched one element but its DOM identity could not be bound", action, opts.By, query),
				ExitCheckFailed,
				[]string{locatorActionFindCommand(query, opts), "cdp doctor --json"},
			)
		}
		result.Matches[0].ResolvedBackendNodeID = backendNodeID
	}
	return selector, &result, nil
}

func publicActionSelector(query, selector string, locator *locatorFindResult) string {
	if semanticLocatorNeedsIdentityBinding(locator) {
		return query
	}
	return selector
}

func queryBackendNodeID(ctx context.Context, session *cdp.PageSession, selector string) (int, error) {
	var doc struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := execSessionJSON(ctx, session, "DOM.getDocument", map[string]any{"depth": 0, "pierce": true}, &doc); err != nil || doc.Root.NodeID == 0 {
		if err != nil {
			return 0, fmt.Errorf("get DOM document: %w", err)
		}
		return 0, fmt.Errorf("get DOM document: missing root node")
	}
	var query struct {
		NodeID int `json:"nodeId"`
	}
	if err := execSessionJSON(ctx, session, "DOM.querySelector", map[string]any{"nodeId": doc.Root.NodeID, "selector": selector}, &query); err != nil || query.NodeID == 0 {
		if err != nil {
			return 0, fmt.Errorf("resolve DOM node: %w", err)
		}
		return 0, fmt.Errorf("resolve DOM node: no match")
	}
	var described struct {
		Node struct {
			BackendNodeID int `json:"backendNodeId"`
		} `json:"node"`
	}
	if err := execSessionJSON(ctx, session, "DOM.describeNode", map[string]any{"nodeId": query.NodeID}, &described); err != nil || described.Node.BackendNodeID == 0 {
		if err != nil {
			return 0, fmt.Errorf("describe DOM node: %w", err)
		}
		return 0, fmt.Errorf("describe DOM node: missing backend identity")
	}
	return described.Node.BackendNodeID, nil
}

func locatorActionRemediations(action, query string, opts locatorActionOptions) []string {
	example := "cdp " + action + " " + shellQuote(query)
	switch action {
	case "press":
		example = "cdp press Enter " + shellQuote(query)
	case "fill", "type":
		example += " <value>"
	case "select":
		example += " <value>"
	case "drag":
		example += " 10 20"
	case "assert value", "assert text":
		example += " <expected>"
	}
	example += " --by " + opts.By
	if opts.By == "role" {
		example += " --role " + shellQuote(opts.Role)
	}
	if opts.Exact {
		example += " --exact"
	}
	if opts.IncludeHidden {
		example += " --include-hidden"
	}
	if opts.By == "test-id" && opts.TestIDAttr != "data-testid" {
		example += " --test-id-attr " + shellQuote(opts.TestIDAttr)
	}
	return []string{locatorActionFindCommand(query, opts), example + " --json"}
}

func locatorActionFindCommand(query string, opts locatorActionOptions) string {
	command := "cdp locator find " + shellQuote(query) + " --by " + opts.By
	if opts.By == "role" {
		command += " --role " + shellQuote(opts.Role)
	}
	if opts.Exact {
		command += " --exact"
	}
	if opts.IncludeHidden {
		command += " --include-hidden"
	}
	if opts.By == "test-id" && opts.TestIDAttr != "data-testid" {
		command += " --test-id-attr " + shellQuote(opts.TestIDAttr)
	}
	return command + " --json"
}

type actionWaitCriteria struct {
	Text        string
	Selector    string
	URL         string
	URLContains string
}

func (c actionWaitCriteria) Has() bool {
	return strings.TrimSpace(c.Text) != "" ||
		strings.TrimSpace(c.Selector) != "" ||
		strings.TrimSpace(c.URL) != "" ||
		strings.TrimSpace(c.URLContains) != ""
}

func waitForClickVerification(ctx context.Context, session *cdp.PageSession, poll time.Duration, waitText, waitSelector string) (waitResult, error) {
	return waitForActionVerification(ctx, session, poll, actionWaitCriteria{Text: waitText, Selector: waitSelector})
}

func waitForActionVerification(ctx context.Context, session *cdp.PageSession, poll time.Duration, criteria actionWaitCriteria) (waitResult, error) {
	return pollActionVerification(ctx, poll, criteria, func(ctx context.Context, expression, label string, result *waitResult) error {
		return evaluateJSONValue(ctx, session, expression, label, result)
	})
}

func pollActionVerification(ctx context.Context, poll time.Duration, criteria actionWaitCriteria, evaluate func(context.Context, string, string, *waitResult) error) (reported waitResult, err error) {
	defer func() {
		if reported.Kind == "url" {
			reported.originalURL = reported.URL
			reported.redactURL()
		}
	}()

	start := time.Now()
	kind := "text"
	value := strings.TrimSpace(criteria.Text)
	label := "wait text"
	expression := func() string { return waitTextExpression(value) }
	if strings.TrimSpace(criteria.Selector) != "" {
		kind = "selector"
		value = strings.TrimSpace(criteria.Selector)
		label = "wait selector"
		expression = func() string { return waitSelectorExpression(value) }
	} else if strings.TrimSpace(criteria.URL) != "" {
		kind = "url"
		value = strings.TrimSpace(criteria.URL)
		label = "wait url"
		expression = func() string { return waitURLExpression(value, false) }
	} else if strings.TrimSpace(criteria.URLContains) != "" {
		kind = "url"
		value = strings.TrimSpace(criteria.URLContains)
		label = "wait url"
		expression = func() string { return waitURLExpression(value, true) }
	}
	last := waitResult{Kind: kind, PollInterval: poll.String()}
	switch kind {
	case "text":
		last.Needle = value
	case "selector":
		last.Selector = value
	case "url":
		last.Needle = value
	}
	for {
		select {
		case <-ctx.Done():
			last.ElapsedMS = time.Since(start).Milliseconds()
			return last, nil
		default:
		}

		var result waitResult
		if err := evaluate(ctx, expression(), label, &result); err != nil {
			if clickVerificationTimedOut(ctx, err) {
				last.ElapsedMS = time.Since(start).Milliseconds()
				last.PollInterval = poll.String()
				return last, nil
			}
			return waitResult{}, err
		}
		result.ElapsedMS = time.Since(start).Milliseconds()
		result.PollInterval = poll.String()
		last = result
		if result.Matched || result.Error != nil {
			return result, nil
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			last.ElapsedMS = time.Since(start).Milliseconds()
			last.PollInterval = poll.String()
			return last, nil
		case <-timer.C:
		}
	}
}

func clickVerificationTimedOut(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	var commandErr *CommandError
	if !errors.As(err, &commandErr) {
		return false
	}
	if commandErr.ExitCode == ExitTimeout {
		return true
	}
	return commandErr.Code == "connection_failed" && strings.Contains(strings.ToLower(commandErr.Message), "timeout")
}

func refreshedClickTarget(ctx context.Context, client cdp.CommandClient, before cdp.TargetInfo) (cdp.TargetInfo, error) {
	if strings.TrimSpace(before.TargetID) == "" {
		return before, nil
	}
	after, err := cdp.TargetInfoWithClient(ctx, client, before.TargetID)
	if err != nil {
		return before, err
	}
	if strings.TrimSpace(after.TargetID) == "" {
		return before, nil
	}
	return after, nil
}

func redactActionURLs(urls ...*string) {
	redactor := artifacts.NewRedactor(artifacts.ModeSafe)
	for _, url := range urls {
		*url = redactor.URL(*url, "url")
	}
}

func clickPageState(before, after cdp.TargetInfo) map[string]any {
	return map[string]any{
		"before":        pageRow(before),
		"after":         pageRow(after),
		"final":         pageRow(after),
		"same_target":   before.TargetID == after.TargetID,
		"url_changed":   before.URL != after.URL,
		"title_changed": before.Title != after.Title,
	}
}

func addPopupWaitToClickReport(report map[string]any, popupReport map[string]any) {
	if report == nil || popupReport == nil {
		return
	}
	if wait, ok := popupReport["wait"]; ok {
		report["popup_wait"] = wait
	}
	if popup, ok := popupReport["popup"]; ok {
		report["popup"] = popup
	}
	if lastEvent, ok := popupReport["last_event"]; ok {
		report["last_popup_event"] = lastEvent
	}
	if nextCommands, ok := popupReport["next_commands"]; ok {
		report["next_commands"] = nextCommands
	}
}

func addDownloadWaitToClickReport(report map[string]any, downloadReport map[string]any) {
	if report == nil || downloadReport == nil {
		return
	}
	if wait, ok := downloadReport["wait"]; ok {
		report["download_wait"] = wait
	}
	if event, ok := downloadReport["event"]; ok {
		report["download_event"] = event
	}
	if progress, ok := downloadReport["progress"]; ok {
		report["download_progress"] = progress
	}
	if download, ok := downloadReport["download"]; ok {
		report["download"] = download
	}
	if lastEvent, ok := downloadReport["last_event"]; ok {
		report["last_download_event"] = lastEvent
	}
	if nextCommands, ok := downloadReport["next_commands"]; ok {
		report["next_commands"] = nextCommands
	}
}

func addDialogWaitToClickReport(report map[string]any, dialogReport map[string]any) {
	if report == nil || dialogReport == nil {
		return
	}
	if wait, ok := dialogReport["wait"]; ok {
		report["dialog_wait"] = wait
	}
	if dialog, ok := dialogReport["dialog"]; ok {
		report["dialog"] = dialog
	}
	if lastEvent, ok := dialogReport["last_event"]; ok {
		report["last_dialog_event"] = lastEvent
	}
	if nextCommands, ok := dialogReport["next_commands"]; ok {
		report["next_commands"] = nextCommands
	}
}

func addFileChooserWaitToClickReport(report map[string]any, fileChooserReport map[string]any) {
	if report == nil || fileChooserReport == nil {
		return
	}
	if wait, ok := fileChooserReport["wait"]; ok {
		report["file_chooser_wait"] = wait
	}
	if chooser, ok := fileChooserReport["file_chooser"]; ok {
		report["file_chooser"] = chooser
	}
	if lastEvent, ok := fileChooserReport["last_event"]; ok {
		report["last_file_chooser_event"] = lastEvent
	}
	if nextCommands, ok := fileChooserReport["next_commands"]; ok {
		report["next_commands"] = nextCommands
	}
}

func addNetworkWaitToClickReport(report map[string]any, kind string, networkReport map[string]any) {
	if report == nil || networkReport == nil {
		return
	}
	prefix := ""
	switch kind {
	case networkWaitKindRequest:
		prefix = "request"
	case networkWaitKindResponse:
		prefix = "response"
	default:
		return
	}
	if wait, ok := networkReport["wait"]; ok {
		report[prefix+"_wait"] = wait
	}
	if event, ok := networkReport["event"]; ok {
		report[prefix] = event
	}
	if lastEvent, ok := networkReport["last_event"]; ok {
		report["last_"+prefix+"_event"] = lastEvent
	}
}

func (a *app) clickTimeout() time.Duration {
	if a.opts.timeout > 0 {
		return a.opts.timeout
	}
	return 10 * time.Second
}

func writeClickDiagnostics(path, selector, requestedStrategy string, activate, force bool, criteria actionWaitCriteria, timeout time.Duration, click clickResult, report map[string]any) error {
	diagnostics := map[string]any{
		"selector":           selector,
		"requested_strategy": requestedStrategy,
		"strategy":           click.Strategy,
		"activated":          activate,
		"force":              force,
		"timeout":            timeout.String(),
		"click": map[string]any{
			"clicked": click.Clicked,
			"count":   click.Count,
			"rect":    click.Rect,
			"x":       click.X,
			"y":       click.Y,
		},
	}
	if click.FormPreflight != nil {
		diagnostics["form_preflight"] = click.FormPreflight
	}
	if strings.TrimSpace(criteria.Text) != "" {
		diagnostics["wait"] = map[string]any{"kind": "text", "needle": criteria.Text}
	} else if strings.TrimSpace(criteria.Selector) != "" {
		diagnostics["wait"] = map[string]any{"kind": "selector", "selector": criteria.Selector}
	} else if strings.TrimSpace(criteria.URL) != "" || strings.TrimSpace(criteria.URLContains) != "" {
		condition, needle := "exact", criteria.URL
		if strings.TrimSpace(needle) == "" {
			condition, needle = "contains", criteria.URLContains
		}
		if verification, ok := report["verification"].(*waitResult); ok {
			needle = verification.Needle
		} else {
			needle = artifacts.NewRedactor(artifacts.ModeSafe).URL(needle, "needle")
		}
		diagnostics["wait"] = map[string]any{"kind": "url", "condition": condition, "needle": needle}
	}
	for _, key := range []string{
		"target", "before_target", "after_target", "page_state",
		"parent_target_id", "frame_id", "actionability", "auto_scroll", "verification",
		"popup", "popup_wait", "last_popup_event",
		"download", "download_wait", "download_event", "download_progress", "last_download_event",
		"dialog", "dialog_wait", "last_dialog_event",
		"file_chooser", "file_chooser_wait", "last_file_chooser_event",
		"request", "request_wait", "last_request_event", "response", "response_wait", "last_response_event",
		"next_commands",
	} {
		if value, ok := report[key]; ok {
			diagnostics[key] = value
		}
	}
	b, err := json.MarshalIndent(diagnostics, "", "  ")
	if err != nil {
		return commandError("internal", "internal", fmt.Sprintf("marshal click diagnostics: %v", err), ExitInternal, []string{"cdp click button --diagnostics-out tmp/click.local.json --json"})
	}
	data := append(b, '\n')
	writtenPath, err := writeArtifactFile(path, data)
	if err != nil {
		return err
	}
	artifact := map[string]any{"type": "click-diagnostics", "path": writtenPath, "bytes": len(data)}
	report["diagnostics"], report["artifact"], report["artifacts"] = diagnostics, artifact, []map[string]any{artifact}
	return nil
}

func addInputTargetIndexFlag(cmd *cobra.Command) {
	cmd.Flags().Int("target-index", 0, "select a 1-based page target index")
}

func inputTargetIndex(cmd *cobra.Command, targetID, urlContains, titleContains string) (int, error) {
	targetIndex, err := cmd.Flags().GetInt("target-index")
	if err != nil {
		return 0, err
	}
	if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
		return 0, err
	}
	return targetIndex, nil
}

func addInputTargetIndexEvidence(report map[string]any, targetIndex int) {
	if targetIndex > 0 {
		report["target_index"] = targetIndex
	}
}

func (a *app) newFillCommand() *cobra.Command {
	var targetID, frameID string
	var urlContains string
	var titleContains string
	var locatorOpts locatorActionOptions
	var selection locatorPositionFlags
	var trial, snapshotRef bool
	var force bool
	var waitText string
	var waitSelector string
	var waitURL string
	var waitURLContains string
	var poll time.Duration
	cmd := &cobra.Command{
		Use:     "fill <selector-or-locator> <value>",
		Short:   "Set a form control value by CSS selector, strict locator, or snapshot reference",
		Example: "  cdp fill <ref> Alice --snapshot-ref --target <target-id> --json",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if err := selection.normalize(cmd, &locatorOpts); err != nil {
				return err
			}
			if snapshotRef {
				if err := validateSnapshotReferenceOptions(cmd, targetID, selection.first); err != nil {
					return err
				}
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, []string{"cdp fill --help"})
			}
			criteria := actionWaitCriteria{Text: waitText, Selector: waitSelector, URL: waitURL, URLContains: waitURLContains}
			stateWaitCount := 0
			if strings.TrimSpace(waitText) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitSelector) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURL) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURLContains) != "" {
				stateWaitCount++
			}
			if stateWaitCount > 1 {
				return commandError("usage", "usage", "use only one fill wait mode: --wait-text, --wait-selector, --wait-url, or --wait-url-contains", ExitUsage, []string{"cdp fill 'Search' query --by label --wait-url-contains /results --json"})
			}
			if poll <= 0 {
				return commandError("usage", "usage", "--poll must be positive", ExitUsage, []string{"cdp fill 'Search' query --by label --wait-text Results --poll 250ms --json"})
			}
			if trial && stateWaitCount > 0 {
				return commandError("usage", "usage", "--trial does not change the page, so it cannot use fill wait flags", ExitUsage, []string{"cdp fill 'Search' query --by label --wait-url-contains /results --json"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)

			fill := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				if snapshotRef {
					defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": snapshotObjectGroup}, nil)
				}
				selector, locator, objectID, err := resolveInputElement(ctx, session, contextID, target.TargetID, frameID, args[0], locatorOpts, "fill", snapshotRef)
				if err != nil {
					return err
				}

				evaluate := inputElementEvaluator(ctx, session, contextID, objectID, frameID != "")
				var actionability actionabilityResult
				if err := evaluate(actionabilityExpressionForElement(selector, "fill", "", snapshotRef), "actionability", &actionability); err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp fill input.email example@example.com --trial --json")
				}
				prepareActionability(&actionability, "fill", trial, force)
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if frameID != "" {
					report["parent_target_id"], report["frame_id"] = target.TargetID, frameID
				}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if trial || !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"] = actionability.Actionable, action
					report["fill"] = fillResult{URL: actionability.URL, Title: actionability.Title, Selector: selector, Count: actionability.Count, Trial: trial, Force: force, Value: args[1]}
					if !actionability.Actionable {
						return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("fill", selector, actionability), ExitCheckFailed, actionabilityRemediations("fill", args[0], selector, locatorOpts), report)
					}
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}
				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}

				var result fillResult
				if err := evaluate(fillExpression(selector, args[1], snapshotRef), "fill", &result); err != nil {
					return err
				}
				result.Force = force
				if result.Error != nil {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("fill %q: %s", selector, result.Error.Message),
						ExitUsage,
						[]string{"cdp fill input.email example@example.com --json"},
					)
				}
				if !result.Filled {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("no editable element found for selector %q", selector),
						ExitUsage,
						[]string{"cdp fill #name Alice --json"},
					)
				}
				verified := true
				if criteria.Has() {
					var wait waitResult
					var err error
					if frameID == "" {
						wait, err = waitForActionVerification(ctx, root, poll, criteria)
					} else {
						wait, err = waitForFrameActionVerification(ctx, client, root, target.TargetID, frameID, poll, criteria)
					}
					if err != nil {
						return err
					}
					verified = wait.Matched
					result.Verified = &verified
					report["verification"] = wait
					if wait.Kind == "url" && strings.TrimSpace(wait.URL) != "" {
						result.URL = wait.URL
						result.Title = wait.Title
						if frameID == "" {
							target.URL = wait.URL
							if strings.TrimSpace(wait.Title) != "" {
								target.Title = wait.Title
							}
							report["target"] = pageRow(target)
						}
					}
				}
				report["ok"], report["action"], report["fill"] = verified, "filled", result
				human := fmt.Sprintf("filled\t%s\t%s", target.TargetID, result.Selector)
				if !verified {
					human = fmt.Sprintf("fill-unverified\t%s\t%s", target.TargetID, result.Selector)
				}
				return a.render(ctx, human, report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, fill)
			}
			return fill(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target, also scopes verification waits")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	selection.bind(cmd)
	cmd.Flags().BoolVar(&snapshotRef, "snapshot-ref", false, "use a reference from a11y snapshot --refs")
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without changing the value")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential fill actionability checks and record skipped checks in JSON")
	cmd.Flags().StringVar(&waitText, "wait-text", "", "verify by waiting until visible page text contains this string")
	cmd.Flags().StringVar(&waitSelector, "wait-selector", "", "verify by waiting until this CSS selector matches")
	cmd.Flags().StringVar(&waitURL, "wait-url", "", "verify by waiting until the page URL exactly matches this value")
	cmd.Flags().StringVar(&waitURLContains, "wait-url-contains", "", "verify by waiting until the page URL contains this string")
	cmd.Flags().DurationVar(&poll, "poll", 250*time.Millisecond, "poll interval while waiting for verification")
	return cmd
}

func (a *app) newTypeCommand() *cobra.Command {
	var targetID, frameID string
	var urlContains string
	var titleContains string
	var strategy string
	var locatorOpts locatorActionOptions
	var selection locatorPositionFlags
	var trial, snapshotRef bool
	var force bool
	var waitText string
	var waitSelector string
	var waitURL string
	var waitURLContains string
	var poll time.Duration
	cmd := &cobra.Command{
		Use:     "type <selector-or-locator> <text>",
		Short:   "Type text into an editable element by CSS selector, strict locator, or snapshot reference",
		Example: "  cdp type <ref> hello --snapshot-ref --target <target-id> --json",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			strategy = strings.ToLower(strings.TrimSpace(strategy))
			if strategy == "" {
				strategy = "auto"
			}
			if strategy != "auto" && strategy != "dom" && strategy != "insert-text" {
				return commandError("usage", "usage", "--strategy must be auto, dom, or insert-text", ExitUsage, []string{"cdp type '[contenteditable=true]' hello --strategy auto --json"})
			}
			if err := selection.normalize(cmd, &locatorOpts); err != nil {
				return err
			}
			if snapshotRef {
				if err := validateSnapshotReferenceOptions(cmd, targetID, selection.first); err != nil {
					return err
				}
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, []string{"cdp type --help"})
			}
			criteria := actionWaitCriteria{Text: waitText, Selector: waitSelector, URL: waitURL, URLContains: waitURLContains}
			stateWaitCount := 0
			if strings.TrimSpace(waitText) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitSelector) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURL) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURLContains) != "" {
				stateWaitCount++
			}
			if stateWaitCount > 1 {
				return commandError("usage", "usage", "use only one type wait mode: --wait-text, --wait-selector, --wait-url, or --wait-url-contains", ExitUsage, []string{"cdp type 'Search' query --by label --wait-url-contains /results --json"})
			}
			if poll <= 0 {
				return commandError("usage", "usage", "--poll must be positive", ExitUsage, []string{"cdp type 'Search' query --by label --wait-text Results --poll 250ms --json"})
			}
			if trial && stateWaitCount > 0 {
				return commandError("usage", "usage", "--trial does not change the page, so it cannot use type wait flags", ExitUsage, []string{"cdp type 'Search' query --by label --wait-url-contains /results --json"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)

			typeInFrame := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				if snapshotRef {
					defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": snapshotObjectGroup}, nil)
				}
				selector, locator, objectID, err := resolveInputElement(ctx, session, contextID, target.TargetID, frameID, args[0], locatorOpts, "type", snapshotRef)
				if err != nil {
					return err
				}
				evaluate := inputElementEvaluator(ctx, session, contextID, objectID, frameID != "")
				var actionability actionabilityResult
				if err := evaluate(actionabilityExpressionForElement(selector, "type", "", snapshotRef), "actionability", &actionability); err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp type input.email example@example.com --trial --json")
				}
				prepareActionability(&actionability, "type", trial, force)
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if frameID != "" {
					report["parent_target_id"], report["frame_id"] = target.TargetID, frameID
				}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if trial || !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"] = actionability.Actionable, action
					report["type"] = typeResult{URL: actionability.URL, Title: actionability.Title, Selector: selector, Count: actionability.Count, Trial: trial, Force: force, Typed: args[1], Strategy: strategy}
					if !actionability.Actionable {
						return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("type", selector, actionability), ExitCheckFailed, actionabilityRemediations("type", args[0], selector, locatorOpts), report)
					}
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}
				checkFrame := func() error {
					return verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries)
				}
				if frameID != "" {
					if err := checkFrame(); err != nil {
						return err
					}
				}
				result, err := performTextInputInContext(ctx, root, session, contextID, selector, args[1], strategy, objectID, checkFrame)
				if err != nil {
					return err
				}
				result.Force = force
				if result.Error != nil {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("type %q: %s", selector, result.Error.Message),
						ExitUsage,
						[]string{"cdp type input.email example@example.com --json"},
					)
				}
				if !result.Typing {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("no editable element found for selector %q", selector),
						ExitUsage,
						[]string{"cdp type #name Alice --json"},
					)
				}
				verified := true
				if criteria.Has() {
					var wait waitResult
					var err error
					if frameID == "" {
						wait, err = waitForActionVerification(ctx, root, poll, criteria)
					} else {
						wait, err = waitForFrameActionVerification(ctx, client, root, target.TargetID, frameID, poll, criteria)
					}
					if err != nil {
						return err
					}
					verified = wait.Matched
					result.Verified = &verified
					report["verification"] = wait
					if wait.Kind == "url" && strings.TrimSpace(wait.URL) != "" {
						result.URL = wait.URL
						result.Title = wait.Title
						if frameID == "" {
							target.URL = wait.URL
							if strings.TrimSpace(wait.Title) != "" {
								target.Title = wait.Title
							}
							report["target"] = pageRow(target)
						}
					}
				}
				report["ok"], report["action"], report["type"] = verified, "typed", result
				human := fmt.Sprintf("typed\t%s\t%s", target.TargetID, result.Selector)
				if !verified {
					human = fmt.Sprintf("type-unverified\t%s\t%s", target.TargetID, result.Selector)
				}
				return a.render(ctx, human, report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, typeInFrame)
			}
			return typeInFrame(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target, also scopes verification waits")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&strategy, "strategy", "auto", "text input strategy: auto, dom, or insert-text")
	addLocatorActionFlags(cmd, &locatorOpts)
	selection.bind(cmd)
	cmd.Flags().BoolVar(&snapshotRef, "snapshot-ref", false, "use a reference from a11y snapshot --refs")
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without typing text")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential type actionability checks and record skipped checks in JSON")
	cmd.Flags().StringVar(&waitText, "wait-text", "", "verify by waiting until visible page text contains this string")
	cmd.Flags().StringVar(&waitSelector, "wait-selector", "", "verify by waiting until this CSS selector matches")
	cmd.Flags().StringVar(&waitURL, "wait-url", "", "verify by waiting until the page URL exactly matches this value")
	cmd.Flags().StringVar(&waitURLContains, "wait-url-contains", "", "verify by waiting until the page URL contains this string")
	cmd.Flags().DurationVar(&poll, "poll", 250*time.Millisecond, "poll interval while waiting for verification")
	return cmd
}

func (a *app) newInsertTextCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	cmd := &cobra.Command{
		Use:   "insert-text <selector> <text>",
		Short: "Insert text through the browser input pipeline",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			result, err := performTextInput(ctx, session, args[0], args[1], "insert-text")
			if err != nil {
				return err
			}
			if result.Error != nil {
				return commandError("invalid_selector", "usage", fmt.Sprintf("insert-text %q: %s", args[0], result.Error.Message), ExitUsage, []string{"cdp insert-text '[contenteditable=true]' hello --json"})
			}
			if !result.Typing {
				return commandError("invalid_selector", "usage", fmt.Sprintf("no editable element found for selector %q", args[0]), ExitUsage, []string{"cdp insert-text '[contenteditable=true]' hello --json"})
			}
			report := map[string]any{
				"ok":          true,
				"action":      "inserted_text",
				"target":      pageRow(target),
				"insert_text": result,
			}
			addInputTargetIndexEvidence(report, targetIndex)
			return a.render(ctx, fmt.Sprintf("inserted-text\t%s\t%s", target.TargetID, result.Selector), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	return cmd
}

func performTextInput(ctx context.Context, session *cdp.PageSession, selector, text, strategy string) (typeResult, error) {
	return performTextInputInContext(ctx, session, session, 0, selector, text, strategy, "", nil)
}

func performTextInputInContext(ctx context.Context, root, session *cdp.PageSession, contextID int, selector, text, strategy, objectID string, checkFrame func() error) (typeResult, error) {
	bound := objectID != ""
	evaluate := inputElementEvaluator(ctx, session, contextID, objectID, contextID != 0)
	var result typeResult
	if err := evaluate(typeExpression(selector, text, strategy, bound), "type", &result); err != nil {
		return typeResult{}, err
	}
	if result.Error != nil || !result.Typing || result.Strategy != "insert-text" {
		return result, nil
	}
	if contextID != 0 {
		if err := checkFrame(); err != nil {
			return typeResult{}, err
		}
	}
	if contextID != 0 || bound {
		var focused bool
		expression := fmt.Sprintf("document.hasFocus() && document.activeElement === document.querySelector(%s)", jsStringLiteral(selector))
		if bound {
			expression = snapshotElementFocusedJS
		}
		if err := evaluate(expression, "verify text input focus", &focused); err != nil {
			return typeResult{}, err
		}
		if !focused {
			return typeResult{}, commandError("actionability_failed", "check_failed", "the target element lost focus before text insertion", ExitCheckFailed, nil)
		}
	}
	params, _ := json.Marshal(map[string]any{"text": text})
	if _, err := root.Exec(ctx, "Input.insertText", params); err != nil {
		return typeResult{}, commandError("connection_failed", "connection", fmt.Sprintf("insert text target %s: %v", root.TargetID, err), ExitConnection, []string{"cdp protocol exec Input.insertText --params '{\"text\":\"hello\"}' --json"})
	}
	if err := evaluate(insertedTextResultExpression(selector, text, result.Previous, result.Kind, result.Count, bound), "insert-text", &result); err != nil {
		return typeResult{}, err
	}
	return result, nil
}

var navigationKeys = map[string]struct {
	key        string
	virtualKey int
}{
	"arrowleft": {"ArrowLeft", 37}, "arrowup": {"ArrowUp", 38},
	"arrowright": {"ArrowRight", 39}, "arrowdown": {"ArrowDown", 40},
	"home": {"Home", 36}, "end": {"End", 35},
	"pageup": {"PageUp", 33}, "pagedown": {"PageDown", 34},
	"escape": {"Escape", 27},
}

var keyModifiers = map[string]int{"alt": 1, "control": 2, "ctrl": 2, "meta": 4, "shift": 8}

func parseNavigationKey(input string) (string, int, int, error) {
	if strings.TrimSpace(input) == "+" {
		return "", 0, 0, nil
	}
	parts := strings.Split(strings.ToLower(strings.TrimSpace(input)), "+")
	key := navigationKeys[strings.TrimSpace(parts[len(parts)-1])]
	if key.virtualKey == 0 && len(parts) > 1 {
		return "", 0, 0, fmt.Errorf("unsupported modified key %q", input)
	}
	var modifiers int
	for _, part := range parts[:len(parts)-1] {
		mask := keyModifiers[strings.TrimSpace(part)]
		if mask == 0 || modifiers&mask != 0 {
			return "", 0, 0, fmt.Errorf("invalid or repeated modifier %q", part)
		}
		modifiers |= mask
	}
	return key.key, key.virtualKey, modifiers, nil
}

func (a *app) newPressCommand() *cobra.Command {
	var targetID, frameID string
	var urlContains string
	var titleContains string
	var selector string
	var locatorOpts locatorActionOptions
	var trial, snapshotRef bool
	var waitText string
	var waitSelector string
	var waitURL string
	var waitURLContains string
	var poll time.Duration
	cmd := &cobra.Command{
		Use:     "press <key> [selector-or-locator]",
		Short:   "Press a key on the focused element or a resolved selector, locator, or snapshot reference",
		Long:    "Press a key on the focused element or a resolved selector, locator, or snapshot reference. Arrow keys, Home, End, PageUp, PageDown, and Escape use browser input and support Alt, Control (Ctrl), Meta, and Shift.",
		Example: "cdp press Control+Shift+End --selector '#editor' --json\n  cdp press Enter '#control' --target <page-id> --frame <frame-id> --json\n  cdp press Enter <ref> --snapshot-ref --target <target-id> --json",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			nativeKey, virtualKey, modifiers, err := parseNavigationKey(args[0])
			if err != nil {
				return commandError("invalid_key", "usage", err.Error(), ExitUsage, []string{"cdp press Control+Shift+End --selector '#editor' --json"})
			}
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			if snapshotRef {
				if err := validateSnapshotReferenceOptions(cmd, targetID, false); err != nil {
					return err
				}
				if cmd.Flags().Changed("selector") || len(args) != 2 || strings.TrimSpace(args[1]) == "" {
					return commandError("invalid_snapshot_reference_options", "usage", "Pass the snapshot reference positionally after the key.", ExitUsage, []string{"cdp press --help"})
				}
			}
			if selector != "" && len(args) == 2 {
				return commandError("conflicting_selector", "usage", "use either positional selector-or-locator or --selector, not both", ExitUsage, []string{"cdp press Enter 'Search' --by label --json", "cdp press Enter --selector 'input[name=\"q\"]' --json"})
			}
			if selector != "" && locatorOpts.By != "css" {
				return commandError("conflicting_selector", "usage", "--selector is CSS-only; pass the locator query positionally when using --by", ExitUsage, []string{"cdp press Enter 'Search' --by label --json"})
			}
			query := strings.TrimSpace(selector)
			if len(args) == 2 {
				query = strings.TrimSpace(args[1])
			}
			if locatorOpts.By != "css" && query == "" {
				return commandError("missing_locator_query", "usage", "press with --by requires a selector-or-locator argument after the key", ExitUsage, []string{"cdp press Enter 'Search' --by label --json"})
			}
			if trial && query == "" {
				return commandError("missing_selector", "usage", "press --trial requires a selector or locator query", ExitUsage, []string{"cdp press Enter 'Search' --by label --trial --json"})
			}
			stateWaitCount := 0
			if strings.TrimSpace(waitText) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitSelector) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURL) != "" {
				stateWaitCount++
			}
			if strings.TrimSpace(waitURLContains) != "" {
				stateWaitCount++
			}
			if stateWaitCount > 1 {
				return commandError("usage", "usage", "use only one press wait mode: --wait-text, --wait-selector, --wait-url, or --wait-url-contains", ExitUsage, []string{"cdp press Enter 'Search' --by label --wait-url-contains /results --json"})
			}
			if poll <= 0 {
				return commandError("usage", "usage", "--poll must be positive", ExitUsage, []string{"cdp press Enter --selector input --wait-text Done --poll 250ms --json"})
			}
			if trial && stateWaitCount > 0 {
				return commandError("usage", "usage", "--trial does not dispatch key events, so it cannot use press wait flags", ExitUsage, []string{"cdp press Enter 'Search' --by label --wait-url-contains /results --json"})
			}

			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)
			run := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				resolvedSelector := query
				var locator *locatorFindResult
				var objectID string
				if snapshotRef {
					defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": snapshotObjectGroup}, nil)
				}
				if query != "" {
					resolvedSelector, locator, objectID, err = resolveInputElement(ctx, session, contextID, target.TargetID, frameID, query, locatorOpts, "press", snapshotRef)
					if err != nil {
						return err
					}
				}

				evaluate := inputElementEvaluator(ctx, session, contextID, objectID, frameID != "")
				report := map[string]any{"target": pageRow(target)}
				if locator != nil {
					report["locator"] = locator
				}
				if frameID != "" {
					report["frame_id"] = frameID
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if resolvedSelector != "" {
					var checks actionabilityResult
					if err := evaluate(actionabilityExpressionForElement(resolvedSelector, "press", "", snapshotRef), "actionability", &checks); err != nil {
						return err
					}
					prepareActionability(&checks, "press", trial, false)
					report["actionability"], report["resolved_selector"] = checks, resolvedSelector
					if trial || !checks.Actionable {
						result := pressResult{
							URL: checks.URL, Title: checks.Title, Selector: resolvedSelector,
							Key: args[0], Count: checks.Count, Trial: trial,
						}
						action := "blocked"
						if trial {
							action = "trial"
						}
						report["ok"], report["action"], report["press"] = checks.Actionable, action, result
						if !checks.Actionable {
							return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("press", resolvedSelector, checks), ExitCheckFailed, actionabilityRemediations("press", query, resolvedSelector, locatorOpts), report)
						}
						return a.render(ctx, fmt.Sprintf("press-trial\t%s\t%q", target.TargetID, result.Key), report)
					}
				}
				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}

				var result pressResult
				if strings.EqualFold(strings.TrimSpace(args[0]), "Enter") {
					nativeKey, virtualKey = "Enter", 13
				}
				if nativeKey != "" {
					var err error
					dispatchSelector := resolvedSelector
					var focus browserflow.KeyFocus
					if snapshotRef {
						expression := `(() => {
							this.focus();
							return {focused: this.isConnected && !this.matches("iframe, frame, object, embed") && ` + snapshotElementFocusedJS + `, url: location.href, title: document.title};
						})()`
						if err := evaluate(expression, "focus snapshot element", &focus); err != nil {
							return err
						}
						if !focus.Focused {
							return commandErrorWithData("input_target_not_focused", "check_failed", "The snapshot element did not retain focus before key dispatch.", ExitCheckFailed, nil, report)
						}
						dispatchSelector = ""
					} else if frameID != "" {
						focus, err = browserflow.FocusKeyTarget(ctx, session, contextID, resolvedSelector)
						if err != nil {
							return commandErrorWithData("input_target_not_focused", "check_failed", err.Error(), ExitCheckFailed, nil, report)
						}
						dispatchSelector = ""
					}
					result, err = nativePress(ctx, root, target, dispatchSelector, args[0], nativeKey, virtualKey, modifiers)
					if err != nil {
						return err
					}
					result.Selector = resolvedSelector
					if frameID != "" || snapshotRef {
						result.URL, result.Title = focus.URL, focus.Title
					}
				} else {
					if err := evaluate(pressExpression(args[0], resolvedSelector, snapshotRef), "press", &result); err != nil {
						return err
					}
					if result.Error != nil {
						return commandError(
							"invalid_selector",
							"usage",
							fmt.Sprintf("press %q: %s", args[0], result.Error.Message),
							ExitUsage,
							[]string{"cdp press Enter --selector 'input[name=\"q\"]' --json"},
						)
					}
					if !result.Dispatched {
						return commandError(
							"invalid_selector",
							"usage",
							fmt.Sprintf("no target found for keypress %q", args[0]),
							ExitUsage,
							[]string{"cdp press Enter --selector 'body' --json"},
						)
					}
				}
				verified := true
				var verification *waitResult
				if stateWaitCount > 0 {
					criteria := actionWaitCriteria{
						Text:        waitText,
						Selector:    waitSelector,
						URL:         waitURL,
						URLContains: waitURLContains,
					}
					var wait waitResult
					var err error
					if frameID == "" {
						wait, err = waitForActionVerification(ctx, session, poll, criteria)
					} else {
						wait, err = waitForFrameActionVerification(ctx, client, root, target.TargetID, frameID, poll, criteria)
					}
					if err != nil {
						return err
					}
					verified = wait.Matched
					result.Verified = &verified
					verification = &wait
					if wait.Kind == "url" && strings.TrimSpace(wait.URL) != "" {
						result.URL = wait.URL
						result.Title = wait.Title
						if frameID == "" {
							target.URL = wait.URL
							if strings.TrimSpace(wait.Title) != "" {
								target.Title = wait.Title
							}
							report["target"] = pageRow(target)
						}
					}
				}
				report["ok"], report["action"], report["press"] = verified, "pressed", result
				if verification != nil {
					report["verification"] = verification
				}
				human := fmt.Sprintf("pressed\t%s\t%q", target.TargetID, result.Key)
				if !verified {
					human = fmt.Sprintf("press-unverified\t%s\t%q", target.TargetID, result.Key)
				}
				return a.render(ctx, human, report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, run)
			}
			return run(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&selector, "selector", "", "optional selector to focus before pressing the key")
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&snapshotRef, "snapshot-ref", false, "use a reference from a11y snapshot --refs")
	cmd.Flags().BoolVar(&trial, "trial", false, "resolve selector/locator and report press target evidence without dispatching keyboard events")
	cmd.Flags().StringVar(&waitText, "wait-text", "", "verify by waiting until visible page text contains this string")
	cmd.Flags().StringVar(&waitSelector, "wait-selector", "", "verify by waiting until this CSS selector matches")
	cmd.Flags().StringVar(&waitURL, "wait-url", "", "verify by waiting until the page URL exactly matches this value")
	cmd.Flags().StringVar(&waitURLContains, "wait-url-contains", "", "verify by waiting until the page URL contains this string")
	cmd.Flags().DurationVar(&poll, "poll", 250*time.Millisecond, "poll interval while waiting for verification")
	return cmd
}

func (a *app) newHoverCommand() *cobra.Command {
	var targetID, frameID string
	var urlContains string
	var titleContains string
	var locatorOpts locatorActionOptions
	var trial, snapshotRef bool
	var force bool
	cmd := &cobra.Command{
		Use:     "hover <selector-or-locator>",
		Short:   "Dispatch hover events by CSS selector, strict locator, or snapshot reference",
		Example: "  cdp hover <ref> --snapshot-ref --target <target-id> --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			if snapshotRef {
				if err := validateSnapshotReferenceOptions(cmd, targetID, false); err != nil {
					return err
				}
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, []string{"cdp hover --help"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)

			run := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				if snapshotRef {
					defer execSessionJSON(ctx, session, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": snapshotObjectGroup}, nil)
				}
				selector, locator, objectID, err := resolveInputElement(ctx, session, contextID, target.TargetID, frameID, args[0], locatorOpts, "hover", snapshotRef)
				if err != nil {
					return err
				}

				evaluate := inputElementEvaluator(ctx, session, contextID, objectID, frameID != "")
				probe := func() (actionabilityResult, error) {
					var result actionabilityResult
					err := evaluate(actionabilityExpressionForElement(selector, "hover", "", snapshotRef), "actionability", &result)
					return result, err
				}
				actionability, err := probe()
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp hover 'button.primary' --trial --json")
				}
				prepareActionability(&actionability, "hover", trial, force)
				var autoScroll *scrollResult
				if !trial && shouldAutoScrollBeforePointerAction("hover", actionability) {
					scrolled := scrollResult{Block: "center", Inline: "nearest"}
					if err := evaluate(scrollExpressionForElement(selector, "center", "nearest", true, snapshotRef), "auto-scroll", &scrolled); err != nil {
						return err
					}
					autoScroll = &scrolled
					if scrolled.Error == nil && scrolled.After.InViewport {
						actionability, err = probe()
						if err != nil {
							return err
						}
						if actionability.Error != nil {
							return invalidSelectorError(selector, actionability.Error, "cdp hover 'button.primary' --trial --json")
						}
						prepareActionability(&actionability, "hover", trial, force)
					}
				}
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if frameID != "" {
					report["parent_target_id"], report["frame_id"] = target.TargetID, frameID
				}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				if autoScroll != nil {
					report["auto_scroll"] = autoScroll
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if trial || !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"] = actionability.Actionable, action
					report["hover"] = hoverResult{URL: actionability.URL, Title: actionability.Title, Selector: selector, Count: actionability.Count, Trial: trial, Force: force, X: actionability.Point.X, Y: actionability.Point.Y}
					if !actionability.Actionable {
						return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("hover", selector, actionability), ExitCheckFailed, actionabilityRemediations("hover", args[0], selector, locatorOpts), report)
					}
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}
				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}

				var result hoverResult
				if err := evaluate(hoverExpression(selector, snapshotRef), "hover", &result); err != nil {
					return err
				}
				result.Force = force
				if result.Error != nil {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("hover %q: %s", selector, result.Error.Message),
						ExitUsage,
						[]string{"cdp hover 'button.primary' --json"},
					)
				}
				if !result.Hovered {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("no matching element found for selector %q", args[0]),
						ExitUsage,
						[]string{"cdp hover 'button.primary' --json"},
					)
				}
				report["ok"], report["action"], report["hover"] = true, "hovered", result
				return a.render(ctx, fmt.Sprintf("hovered\t%s\t%s", target.TargetID, result.Selector), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, run)
			}
			return run(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&snapshotRef, "snapshot-ref", false, "use a reference from a11y snapshot --refs")
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without dispatching hover events")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential hover actionability checks and record skipped checks in JSON")
	return cmd
}

func (a *app) newDragCommand() *cobra.Command {
	var targetID, frameID string
	var urlContains string
	var titleContains string
	var locatorOpts locatorActionOptions
	var trial bool
	var force bool
	cmd := &cobra.Command{
		Use:   "drag <selector-or-locator> <dx> <dy>",
		Short: "Drag the first matching element by a delta using CSS selector or strict locator",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, []string{"cdp drag --help"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			dx, err := strconv.Atoi(strings.TrimSpace(args[1]))
			if err != nil {
				return commandError("invalid_argument", "usage", "dx must be an integer", ExitUsage, []string{"cdp drag '.node' 10 20 --json"})
			}
			dy, err := strconv.Atoi(strings.TrimSpace(args[2]))
			if err != nil {
				return commandError("invalid_argument", "usage", "dy must be an integer", ExitUsage, []string{"cdp drag '.node' 10 20 --json"})
			}

			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)

			run := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				selector, locator, err := resolveActionSelectorInContext(ctx, session, contextID, args[0], locatorOpts, "drag")
				if err != nil {
					return err
				}
				actionability, err := evaluateActionabilityInContext(ctx, session, contextID, selector, "drag", "")
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp drag '#drag-me' 10 20 --trial --json")
				}
				prepareActionability(&actionability, "drag", trial, force)
				var autoScroll *scrollResult
				if !trial && shouldAutoScrollBeforePointerAction("drag", actionability) {
					scrolled, err := autoScrollPointerTargetInContext(ctx, session, contextID, selector)
					if err != nil {
						return err
					}
					autoScroll = &scrolled
					if scrolled.Error == nil && scrolled.After.InViewport {
						actionability, err = evaluateActionabilityInContext(ctx, session, contextID, selector, "drag", "")
						if err != nil {
							return err
						}
						if actionability.Error != nil {
							return invalidSelectorError(selector, actionability.Error, "cdp drag '#drag-me' 10 20 --trial --json")
						}
						prepareActionability(&actionability, "drag", trial, force)
					}
				}
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if frameID != "" {
					report["parent_target_id"], report["frame_id"] = target.TargetID, frameID
				}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				if autoScroll != nil {
					report["auto_scroll"] = autoScroll
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if trial || !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"] = actionability.Actionable, action
					report["drag"] = dragResult{URL: actionability.URL, Title: actionability.Title, Selector: selector, Count: actionability.Count, Trial: trial, Force: force, DeltaX: dx, DeltaY: dy, StartX: actionability.Point.X, StartY: actionability.Point.Y, EndX: actionability.Point.X + float64(dx), EndY: actionability.Point.Y + float64(dy)}
					if !actionability.Actionable {
						return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("drag", selector, actionability), ExitCheckFailed, actionabilityRemediations("drag", args[0], selector, locatorOpts), report)
					}
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}
				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}

				var result dragResult
				if err := evaluateJSONValueInContext(ctx, session, contextID, dragExpression(selector, dx, dy), "drag", &result); err != nil {
					return err
				}
				result.Force = force
				if result.Error != nil {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("drag %q: %s", selector, result.Error.Message),
						ExitUsage,
						[]string{"cdp drag '#drag-me' 10 20 --json"},
					)
				}
				if !result.Dragged {
					return commandError(
						"invalid_selector",
						"usage",
						fmt.Sprintf("no matching element found for selector %q", args[0]),
						ExitUsage,
						[]string{"cdp drag '#drag-me' 10 20 --json"},
					)
				}
				report["ok"], report["action"], report["drag"] = true, "dragged", result
				return a.render(ctx, fmt.Sprintf("dragged\t%s\t%s", target.TargetID, result.Selector), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, run)
			}
			return run(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without dispatching drag events")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential drag actionability checks and record skipped checks in JSON")
	return cmd
}

func nativePress(ctx context.Context, session *cdp.PageSession, target cdp.TargetInfo, selector, key, nativeKey string, virtualKey, modifiers int) (pressResult, error) {
	outcome, err := browserflow.PressNativeKey(ctx, session, selector, nativeKey, virtualKey, modifiers)
	if err != nil {
		switch outcome.Dispatch {
		case browserflow.DispatchPerformed:
			return pressResult{}, commandError("input_dispatch_performed", "completion", fmt.Sprintf("%s was sent to target %s, but key-up confirmation failed: %v; do not retry blindly", key, target.TargetID, err), ExitCheckFailed, []string{"inspect the target state before retrying"})
		case browserflow.DispatchUnknown:
			return pressResult{}, commandError("input_dispatch_unknown", "completion", fmt.Sprintf("%s dispatch to target %s has an ambiguous outcome: %v; do not retry blindly", key, target.TargetID, err), ExitCheckFailed, []string{"inspect the target state before retrying"})
		case browserflow.DispatchNotPerformed:
			return pressResult{}, commandError("input_target_not_focused", "check_failed", fmt.Sprintf("%s was not dispatched because the target could not be focused on %s: %v", key, target.TargetID, err), ExitCheckFailed, []string{"cdp assert focused " + shellQuote(selector) + " --json", "inspect the target state before retrying"})
		default:
			return pressResult{}, commandError("input_dispatch_failed", "connection", fmt.Sprintf("dispatch %s on target %s: %v", key, target.TargetID, err), ExitConnection, []string{"cdp pages --browser-mode headed --json"})
		}
	}
	return pressResult{
		URL:        target.URL,
		Title:      target.Title,
		Selector:   selector,
		Key:        key,
		Count:      1,
		Dispatched: outcome.Dispatch == browserflow.DispatchPerformed,
	}, nil
}
