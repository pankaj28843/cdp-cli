package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

type actionabilityResult struct {
	URL            string                        `json:"url"`
	Title          string                        `json:"title"`
	Selector       string                        `json:"selector"`
	Action         string                        `json:"action"`
	Trial          bool                          `json:"trial"`
	Force          bool                          `json:"force"`
	Count          int                           `json:"count"`
	Actionable     bool                          `json:"actionable"`
	RequiredChecks []string                      `json:"required_checks"`
	SkippedChecks  []string                      `json:"skipped_checks,omitempty"`
	Checks         map[string]actionabilityCheck `json:"checks"`
	Target         actionabilityTarget           `json:"target"`
	Rect           snapshotRect                  `json:"rect"`
	Point          actionabilityPoint            `json:"point"`
	Error          *evalError                    `json:"error,omitempty"`
}

type actionabilityCheck struct {
	Required bool   `json:"required"`
	Passed   bool   `json:"passed"`
	Skipped  bool   `json:"skipped,omitempty"`
	Message  string `json:"message,omitempty"`
}

type actionabilityTarget struct {
	Tag             string `json:"tag,omitempty"`
	ID              string `json:"id,omitempty"`
	Type            string `json:"type,omitempty"`
	Role            string `json:"role,omitempty"`
	Name            string `json:"name,omitempty"`
	Enabled         bool   `json:"enabled"`
	Disabled        bool   `json:"disabled"`
	Editable        bool   `json:"editable"`
	ReadOnly        bool   `json:"read_only"`
	SupportsEditing bool   `json:"supports_editing"`
	ContentEditable bool   `json:"content_editable"`
}

type actionabilityPoint struct {
	X              float64                               `json:"x"`
	Y              float64                               `json:"y"`
	HitTag         string                                `json:"hit_tag,omitempty"`
	HitID          string                                `json:"hit_id,omitempty"`
	HitRole        string                                `json:"hit_role,omitempty"`
	TargetMatches  bool                                  `json:"target_matches"`
	HitPath        []actionabilityHit                    `json:"hit_path,omitempty"`
	PseudoElements map[string]actionabilityPseudoElement `json:"pseudo_elements,omitempty"`
}

func evaluateActionability(ctx context.Context, session *cdp.PageSession, selector, action string) (actionabilityResult, error) {
	return evaluateActionabilityWithStrategy(ctx, session, selector, action, "")
}

func evaluateActionabilityWithStrategy(ctx context.Context, session *cdp.PageSession, selector, action, strategy string) (actionabilityResult, error) {
	return evaluateActionabilityInContext(ctx, session, 0, selector, action, strategy)
}

func evaluateActionabilityInContext(ctx context.Context, session *cdp.PageSession, contextID int, selector, action, strategy string) (actionabilityResult, error) {
	var result actionabilityResult
	if err := evaluateJSONValueInContext(ctx, session, contextID, actionabilityExpressionWithStrategy(selector, action, strategy), "actionability", &result); err != nil {
		return actionabilityResult{}, err
	}
	result.Action = action
	return result, nil
}

func prepareActionability(result *actionabilityResult, action string, trial, force bool) {
	result.Action = action
	result.Trial = trial
	result.Force = force
	if force {
		applyForceActionabilitySkips(result, action)
		return
	}
	result.Actionable = actionabilityRequiredChecksPass(*result)
}

func bindSemanticLocatorIdentity(
	result *actionabilityResult,
	locator *locatorFindResult,
) {
	if result == nil || !semanticLocatorNeedsIdentityBinding(locator) {
		return
	}
	match := locator.Matches[0]
	passed := result.Count == 1 &&
		result.Target.Tag == match.Tag &&
		result.Target.Role == match.Role &&
		result.Target.Name == match.Name
	if match.ResolvedNodeID != "" {
		passed = passed && result.Target.ID == match.ResolvedNodeID
	}
	if result.Checks == nil {
		result.Checks = map[string]actionabilityCheck{}
	}
	message := ""
	if !passed {
		message = "resolved node no longer matches the selected locator result"
	}
	result.Checks["semantic_identity"] = actionabilityCheck{
		Required: true,
		Passed:   passed,
		Message:  message,
	}
	result.RequiredChecks = append(result.RequiredChecks, "semantic_identity")
	result.Actionable = result.Actionable && passed
}

func bindSemanticBackendIdentity(result *actionabilityResult, locator *locatorFindResult, actual int, lookupErr error) {
	if result == nil || !semanticLocatorNeedsIdentityBinding(locator) {
		return
	}
	expected := locator.Matches[0].ResolvedBackendNodeID
	passed := lookupErr == nil && expected > 0 && actual == expected
	message := ""
	if !passed {
		message = "resolved DOM node identity changed or could not be verified"
	}
	if result.Checks == nil {
		result.Checks = map[string]actionabilityCheck{}
	}
	result.Checks["semantic_backend_identity"] = actionabilityCheck{Required: true, Passed: passed, Message: message}
	result.RequiredChecks = append(result.RequiredChecks, "semantic_backend_identity")
	result.Actionable = result.Actionable && passed
}

func semanticLocatorNeedsIdentityBinding(locator *locatorFindResult) bool {
	if locator == nil || len(locator.Matches) != 1 {
		return false
	}
	match := locator.Matches[0]
	return locator.Count > 1 || match.SelectorAmbiguous || strings.TrimSpace(match.SelectorHint) == ""
}

func applyForceActionabilitySkips(result *actionabilityResult, action string) {
	if result.Checks == nil {
		result.Actionable = false
		return
	}
	skipSet := map[string]bool{}
	for _, name := range actionabilityForceSkippedChecks(action) {
		skipSet[name] = true
	}
	if len(skipSet) == 0 {
		result.Actionable = actionabilityRequiredChecksPass(*result)
		return
	}

	required := result.RequiredChecks[:0]
	result.SkippedChecks = result.SkippedChecks[:0]
	for _, name := range result.RequiredChecks {
		if !skipSet[name] {
			required = append(required, name)
			continue
		}
		check, ok := result.Checks[name]
		if !ok {
			continue
		}
		check.Required = false
		check.Skipped = true
		check.Message = forceSkippedMessage(check.Message)
		result.Checks[name] = check
		result.SkippedChecks = append(result.SkippedChecks, name)
	}
	result.RequiredChecks = required
	result.Actionable = actionabilityRequiredChecksPass(*result)
}

func actionabilityForceSkippedChecks(action string) []string {
	switch action {
	case "click", "hover", "drag", "check", "uncheck":
		return []string{"receives_events"}
	case "fill", "type", "select":
		return []string{"visible"}
	default:
		return nil
	}
}

func forceSkippedMessage(message string) string {
	message = strings.TrimSpace(message)
	if message == "" {
		return "skipped by --force"
	}
	return message + "; skipped by --force"
}

func actionabilityRequiredChecksPass(result actionabilityResult) bool {
	for _, name := range result.RequiredChecks {
		check, ok := result.Checks[name]
		if !ok || !check.Passed {
			return false
		}
	}
	return len(result.RequiredChecks) > 0
}

func actionabilityFailureMessage(action, selector string, result actionabilityResult) string {
	failed := failedActionabilityChecks(result)
	if len(failed) == 0 {
		return fmt.Sprintf("%s actionability failed for %q", action, selector)
	}
	return fmt.Sprintf("%s actionability failed for %q: %s", action, selector, strings.Join(failed, ", "))
}

func shouldAutoScrollBeforePointerAction(action string, result actionabilityResult) bool {
	switch action {
	case "click", "hover", "drag", "check", "uncheck":
	default:
		return false
	}
	if result.Actionable || result.Checks == nil {
		return false
	}
	inViewport, ok := result.Checks["in_viewport"]
	if !ok || inViewport.Passed {
		return false
	}
	requiredBeforeScroll := []string{"attached", "visible", "stable"}
	if action == "click" || action == "check" || action == "uncheck" {
		requiredBeforeScroll = append(requiredBeforeScroll, "enabled")
	}
	for _, name := range requiredBeforeScroll {
		check, ok := result.Checks[name]
		if !ok || !check.Passed {
			return false
		}
	}
	receives, ok := result.Checks["receives_events"]
	return ok && !receives.Passed
}

func autoScrollPointerTarget(ctx context.Context, session *cdp.PageSession, selector string) (scrollResult, error) {
	return autoScrollPointerTargetInContext(ctx, session, 0, selector)
}

func autoScrollPointerTargetInContext(ctx context.Context, session *cdp.PageSession, contextID int, selector string) (scrollResult, error) {
	var result scrollResult
	if err := evaluateJSONValueInContext(ctx, session, contextID, scrollExpression(selector, "center", "nearest", true), "auto-scroll", &result); err != nil {
		return scrollResult{}, err
	}
	result.Block = "center"
	result.Inline = "nearest"
	return result, nil
}

func failedActionabilityChecks(result actionabilityResult) []string {
	failed := make([]string, 0, len(result.RequiredChecks))
	for _, name := range result.RequiredChecks {
		check, ok := result.Checks[name]
		if !ok || !check.Passed {
			failed = append(failed, name)
		}
	}
	return failed
}

func actionabilityRemediations(action, query, selector string, opts locatorActionOptions) []string {
	commands := []string{locatorActionFindCommand(query, opts), "cdp dom query " + shellQuote(selector) + " --json"}
	if action == "fill" || action == "type" {
		commands = append(commands, "cdp assert editable "+shellQuote(selector)+" --json")
	} else if action == "hover" || action == "drag" || action == "scroll" {
		commands = append(commands, "cdp assert visible "+shellQuote(selector)+" --json", "cdp layout overflow --json")
	} else if action == "press" {
		commands = append(commands, "cdp assert count "+shellQuote(selector)+" 1 --json")
	} else if action == "file" {
		commands = append(commands, "cdp form values --json")
	} else {
		commands = append(commands, "cdp assert visible "+shellQuote(selector)+" --json", "cdp assert enabled "+shellQuote(selector)+" --json")
	}
	return commands
}

type actionabilityHit struct {
	Tag           string `json:"tag,omitempty"`
	ID            string `json:"id,omitempty"`
	Role          string `json:"role,omitempty"`
	PointerEvents string `json:"pointer_events,omitempty"`
}

type actionabilityPseudoElement struct {
	Present       bool         `json:"present"`
	Display       string       `json:"display,omitempty"`
	Visibility    string       `json:"visibility,omitempty"`
	Position      string       `json:"position,omitempty"`
	PointerEvents string       `json:"pointer_events,omitempty"`
	HasContent    bool         `json:"has_content"`
	HitMatches    bool         `json:"hit_matches"`
	Measured      bool         `json:"measured"`
	Rect          snapshotRect `json:"rect"`
}

func actionabilityExpression(selector, action string) string {
	return actionabilityExpressionWithStrategy(selector, action, "")
}

func actionabilityExpressionWithStrategy(selector, action, strategy string) string {
	return actionabilityExpressionForElement(selector, action, strategy, false)
}

func actionabilityExpressionForElement(selector, action, strategy string, bound bool) string {
	return fmt.Sprintf(`(() => {
  const marker = "__cdp_cli_actionability__";
  const selector = %s;
  const action = %s;
  const strategy = %s;
  const nativeDisabledTags = new Set(["button", "select", "input", "textarea", "option", "optgroup"]);
  const nativeEditableTags = new Set(["input", "textarea", "select"]);
  const ariaReadonlyRoles = new Set(["checkbox", "combobox", "grid", "gridcell", "listbox", "radiogroup", "searchbox", "slider", "spinbutton", "switch", "textbox", "treegrid"]);
  const norm = (value) => String(value || "").replace(/\s+/g, " ").trim();
  %s
  const roleOf = (el) => {
    const explicit = norm(el.getAttribute("role")).split(" ")[0];
    if (explicit) return explicit;
    const tag = el.tagName.toLowerCase();
    const type = String(el.getAttribute("type") || "").toLowerCase();
    if (tag === "button") return "button";
    if (tag === "a" && el.hasAttribute("href")) return "link";
    if (/^h[1-6]$/.test(tag)) return "heading";
    if (tag === "textarea") return "textbox";
    if (tag === "select") return el.multiple ? "listbox" : "combobox";
    if (tag === "input") {
      if (["button", "submit", "reset", "image"].includes(type)) return "button";
      if (type === "checkbox") return "checkbox";
      if (type === "radio") return "radio";
      if (type === "range") return "slider";
      if (type === "search") return "searchbox";
      return "textbox";
    }
    return "";
  };
  const cssNumber = (value) => {
    const number = Number.parseFloat(value);
    return Number.isFinite(number) ? number : null;
  };
  const pseudoGeometry = (el, pseudoName, baseRect) => {
    let style;
    try {
      style = getComputedStyle(el, pseudoName);
    } catch (_) {
      return { present: false, hit_matches: false, rect: { x: 0, y: 0, width: 0, height: 0 }, measured: false };
    }
    const width = cssNumber(style.width);
    const height = cssNumber(style.height);
    const left = cssNumber(style.left);
    const right = cssNumber(style.right);
    const top = cssNumber(style.top);
    const bottom = cssNumber(style.bottom);
    const hasContent = Boolean(style.content && style.content !== "none" && style.content !== '""');
    const present = style.display !== "none" && style.visibility !== "hidden" && (hasContent || (width !== null && height !== null && width > 0 && height > 0));
    let rect = { x: 0, y: 0, width: width || 0, height: height || 0 };
    let measured = false;
    if (present && width !== null && height !== null && (style.position === "absolute" || style.position === "fixed")) {
      const x = left !== null ? (style.position === "fixed" ? left : baseRect.x + left) : right !== null ? (style.position === "fixed" ? window.innerWidth - right - width : baseRect.x + baseRect.width - right - width) : null;
      const y = top !== null ? (style.position === "fixed" ? top : baseRect.y + top) : bottom !== null ? (style.position === "fixed" ? window.innerHeight - bottom - height : baseRect.y + baseRect.height - bottom - height) : null;
      if (x !== null && y !== null) {
        rect = { x, y, width, height };
        measured = true;
      }
    }
    return {
      present,
      display: style.display || "",
      visibility: style.visibility || "",
      position: style.position || "",
      pointer_events: style.pointerEvents || "",
      has_content: hasContent,
      hit_matches: false,
      rect,
      measured
    };
  };
  const disabledInfo = (el) => {
    const tag = el.tagName.toLowerCase();
    const nativeDisableable = nativeDisabledTags.has(tag);
    const nativeDisabled = nativeDisableable && el.hasAttribute("disabled");
    const fieldsetDisabled = nativeDisableable && Boolean(el.closest("fieldset[disabled]"));
    let ariaDisabled = false;
    for (let node = el; node && node.nodeType === Node.ELEMENT_NODE; node = node.parentElement) {
      if (String(node.getAttribute("aria-disabled") || "").toLowerCase() === "true") {
        ariaDisabled = true;
        break;
      }
    }
    return nativeDisabled || fieldsetDisabled || ariaDisabled;
  };
  const readOnlyInfo = (el, role) => {
    const tag = el.tagName.toLowerCase();
    const nativeEditable = nativeEditableTags.has(tag);
    const contentEditable = Boolean(el.isContentEditable);
    const supportsAriaReadonly = ariaReadonlyRoles.has(role);
    const supportsEditing = nativeEditable || contentEditable || supportsAriaReadonly;
    const nativeReadOnly = nativeEditable && el.hasAttribute("readonly");
    const ariaReadOnly = supportsAriaReadonly && String(el.getAttribute("aria-readonly") || "").toLowerCase() === "true";
    return { readOnly: nativeReadOnly || ariaReadOnly, supportsEditing, contentEditable };
  };
  const rectSnapshot = (el) => {
    const rect = el.getBoundingClientRect();
    return { x: rect.x, y: rect.y, width: rect.width, height: rect.height };
  };
  const sameRect = (a, b) => Math.abs(a.x - b.x) < 0.5 && Math.abs(a.y - b.y) < 0.5 && Math.abs(a.width - b.width) < 0.5 && Math.abs(a.height - b.height) < 0.5;
  const check = (required, passed, message) => {
    const out = { required: Boolean(required), passed: Boolean(passed) };
    if (!required) out.skipped = true;
    if (message) out.message = message;
    return out;
  };
  const requiredChecksFor = () => {
    if (action === "press") return ["attached"];
    if (action === "file") return ["attached"];
    if (action === "scroll") return ["attached", "stable"];
    if (action === "fill" || action === "type") return ["attached", "visible", "enabled", "editable"];
    if (action === "select") return ["attached", "visible", "enabled"];
    if (action === "hover" || action === "drag") return ["attached", "visible", "stable", "receives_events"];
    if (action === "click" && strategy === "dom") return ["attached", "visible", "stable", "dom_dispatch_safe", "enabled"];
    return ["attached", "visible", "stable", "receives_events", "enabled"];
  };
  const emptyChecks = () => {
    const requiredChecks = requiredChecksFor();
    const checks = {
      attached: check(true, false, "selector matched no elements"),
      visible: check(requiredChecks.includes("visible"), false, "no element to inspect"),
      stable: check(requiredChecks.includes("stable"), false, "no element to inspect"),
      receives_events: check(requiredChecks.includes("receives_events"), false, "no element to inspect"),
      dom_dispatch_safe: check(requiredChecks.includes("dom_dispatch_safe"), false, "no element to inspect"),
      enabled: check(requiredChecks.includes("enabled"), false, "no element to inspect"),
      editable: check(requiredChecks.includes("editable"), false, "no element to inspect"),
      in_viewport: check(false, false, "no element to inspect")
    };
    return { requiredChecks, checks };
  };
  let elements;
  try {
    elements = %s;
  } catch (error) {
    const empty = emptyChecks();
    return { url: location.href, title: document.title, selector, action, trial: false, count: 0, actionable: false, required_checks: empty.requiredChecks, checks: empty.checks, target: {}, rect: { x: 0, y: 0, width: 0, height: 0 }, point: { x: 0, y: 0, target_matches: false }, error: { name: error.name, message: error.message }, marker };
  }
  if (elements.length === 0) {
    const empty = emptyChecks();
    return { url: location.href, title: document.title, selector, action, trial: false, count: 0, actionable: false, required_checks: empty.requiredChecks, checks: empty.checks, target: {}, rect: { x: 0, y: 0, width: 0, height: 0 }, point: { x: 0, y: 0, target_matches: false }, marker };
  }
  const el = elements[0];
  const role = roleOf(el);
  const disabled = disabledInfo(el);
  const readonly = readOnlyInfo(el, role);
  const first = rectSnapshot(el);
  const readResult = (mid, liveRect) => {
    const rect = { x: liveRect.x, y: liveRect.y, width: liveRect.width, height: liveRect.height };
    const style = getComputedStyle(el);
    const hidden = Boolean(el.hidden || el.closest("[hidden]") || style.display === "none" || style.visibility === "hidden");
    const attached = Boolean(el.isConnected);
    const visible = attached && !hidden && rect.width > 0 && rect.height > 0;
    const stable = sameRect(first, mid) && sameRect(mid, rect);
    const inViewport = attached && rect.width > 0 && rect.height > 0 && liveRect.bottom >= 0 && liveRect.right >= 0 && liveRect.top <= window.innerHeight && liveRect.left <= window.innerWidth;
    const x = rect.x + rect.width / 2;
    const y = rect.y + rect.height / 2;
    const pointX = Math.min(Math.max(x, 0), Math.max(window.innerWidth - 1, 0));
    const pointY = Math.min(Math.max(y, 0), Math.max(window.innerHeight - 1, 0));
    const hitTest = %s;
    const hit = inViewport ? hitTest(el, pointX, pointY) : null;
    const targetMatches = Boolean(hit && (hit === el || el.contains(hit)));
    const hitPath = inViewport && typeof document.elementsFromPoint === "function" ? document.elementsFromPoint(pointX, pointY).slice(0, 8).map((node) => ({
      tag: node.tagName ? node.tagName.toLowerCase() : "",
      id: node.id || "",
      role: roleOf(node),
      pointer_events: getComputedStyle(node).pointerEvents || ""
    })) : [];
    const pseudoElements = {};
    for (const pseudoName of ["::before", "::after"]) {
      const key = pseudoName.slice(2);
      const pseudo = pseudoGeometry(el, pseudoName, rect);
      if (pseudo.measured && pseudo.rect.width > 0 && pseudo.rect.height > 0) {
        const pseudoX = pseudo.rect.x + pseudo.rect.width / 2;
        const pseudoY = pseudo.rect.y + pseudo.rect.height / 2;
        const pseudoHit = pseudoX >= 0 && pseudoY >= 0 && pseudoX < window.innerWidth && pseudoY < window.innerHeight ? hitTest(el, pseudoX, pseudoY) : null;
        pseudo.hit_matches = Boolean(pseudoHit && (pseudoHit === el || el.contains(pseudoHit)));
      }
      pseudoElements[key] = pseudo;
    }
    const relatedPseudoHit = Object.values(pseudoElements).some((pseudo) => pseudo.present && pseudo.pointer_events !== "none" && pseudo.hit_matches);
    const domDispatchSafe = targetMatches || (style.pointerEvents === "none" && relatedPseudoHit);
    const editable = readonly.supportsEditing && !disabled && !readonly.readOnly;
    const requiredChecks = requiredChecksFor();
    const checks = {
      attached: check(true, attached, attached ? "" : "element was detached during actionability checks"),
      visible: check(requiredChecks.includes("visible"), visible, visible ? "" : "element has empty box or hidden/display-none/visibility-hidden state"),
      stable: check(requiredChecks.includes("stable"), stable, stable ? "" : "bounding box changed across animation frames"),
      receives_events: check(requiredChecks.includes("receives_events"), targetMatches, targetMatches ? "" : "center point is not the hit target"),
      dom_dispatch_safe: check(requiredChecks.includes("dom_dispatch_safe"), domDispatchSafe, domDispatchSafe ? "" : "center point is not the target and no related pointer-events split hit was proven"),
      enabled: check(requiredChecks.includes("enabled"), !disabled, disabled ? "element is disabled" : ""),
      editable: check(requiredChecks.includes("editable"), editable, editable ? "" : "element is disabled, read-only, or does not support editing"),
      in_viewport: check(false, inViewport, inViewport ? "" : "element center is outside the viewport")
    };
    const actionable = requiredChecks.every((name) => checks[name] && checks[name].passed);
    return {
      url: location.href,
      title: document.title,
      selector,
      action,
      trial: false,
      count: elements.length,
      actionable,
      required_checks: requiredChecks,
      checks,
      target: {
        tag: el.tagName.toLowerCase(),
        id: el.id || "",
        type: el.getAttribute("type") || "",
        role,
        name: accessibleName(el).slice(0, 240),
        enabled: !disabled,
        disabled,
        editable,
        read_only: readonly.readOnly,
        supports_editing: readonly.supportsEditing,
        content_editable: readonly.contentEditable
      },
      rect,
      point: {
        x,
        y,
        hit_tag: hit ? hit.tagName.toLowerCase() : "",
        hit_id: hit ? hit.id || "" : "",
        hit_role: hit ? roleOf(hit) : "",
        target_matches: targetMatches,
        hit_path: hitPath,
        pseudo_elements: pseudoElements
      },
      marker
    };
  };
  // Key presses and file uploads only require attachment. Other actions use a
  // bounded frame-first sample so a suspended background tab cannot leave the
  // actionability promise pending until the command timeout.
  if (action === "press" || action === "file") return readResult(first, first);
  const nextLayoutSample = (callback) => {
    let settled = false;
    let timerID;
    let frameID;
    const finish = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timerID);
      if (frameID !== undefined && typeof cancelAnimationFrame === "function") cancelAnimationFrame(frameID);
      callback();
    };
    timerID = setTimeout(finish, 100);
    if (typeof requestAnimationFrame === "function") frameID = requestAnimationFrame(finish);
  };
  return new Promise((resolve) => {
    nextLayoutSample(() => {
      const mid = rectSnapshot(el);
      nextLayoutSample(() => resolve(readResult(mid, el.getBoundingClientRect())));
    });
  });
	})()`, jsStringLiteral(selector), jsStringLiteral(action), jsStringLiteral(strategy), accessibleNameHelpersJS(), actionElementsJS(bound), elementHitTestJS)
}
