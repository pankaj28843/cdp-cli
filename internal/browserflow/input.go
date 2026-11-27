package browserflow

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

// InsertText performs reversible composer preparation inside an already owned
// exact target. The caller must verify the resulting editor value before
// crossing the irreversible dispatch boundary.
func InsertText(ctx context.Context, session *cdp.PageSession, text string) error {
	if session == nil {
		return fmt.Errorf("page session is required")
	}
	params, err := json.Marshal(map[string]any{"text": text})
	if err != nil {
		return fmt.Errorf("marshal text insertion")
	}
	if _, err := session.Exec(ctx, "Input.insertText", params); err != nil {
		return fmt.Errorf("prepare exact-target text input")
	}
	return nil
}

// PressEnter dispatches one logical Enter action. Any keyDown transport error
// is ambiguous because Chrome may have received it. Once keyDown succeeds the
// action is performed even if best-effort keyUp fails.
func PressEnter(ctx context.Context, session *cdp.PageSession) (DispatchOutcome, error) {
	// The DOM key/code pair avoids routing repeated provider Enter events
	// through native menu machinery in headless Chrome on macOS.
	return pressKey(ctx, session, "", "Enter", "", 0, 0)
}

// PressEscape dismisses one reversible browser control such as a menu. It uses
// the same tri-state transport classification as other raw input helpers so
// callers can observe the resulting page state after an ambiguous key event.
func PressEscape(
	ctx context.Context,
	session *cdp.PageSession,
) (DispatchOutcome, error) {
	if session == nil {
		return DispatchOutcome{Dispatch: DispatchNotPerformed},
			fmt.Errorf("page session is required")
	}
	keyDown := json.RawMessage(
		`{"type":"rawKeyDown","key":"Escape","code":"Escape","windowsVirtualKeyCode":27,"nativeVirtualKeyCode":27}`,
	)
	if _, err := session.Exec(ctx, "Input.dispatchKeyEvent", keyDown); err != nil {
		return DispatchOutcome{
			Dispatch:          DispatchUnknown,
			RawInputAttempted: true,
		}, fmt.Errorf("Escape keyDown outcome is ambiguous")
	}
	keyUp := json.RawMessage(
		`{"type":"keyUp","key":"Escape","code":"Escape","windowsVirtualKeyCode":27,"nativeVirtualKeyCode":27}`,
	)
	if _, err := session.Exec(ctx, "Input.dispatchKeyEvent", keyUp); err != nil {
		return DispatchOutcome{
			Dispatch:          DispatchPerformed,
			RawInputAttempted: true,
		}, fmt.Errorf("Escape keyUp confirmation failed after keyDown")
	}
	return DispatchOutcome{
		Dispatch:          DispatchPerformed,
		RawInputAttempted: true,
	}, nil
}

// PressEnterOnSelector focuses one provider-validated DOM control and dispatches
// one logical browser-level Enter action. The focus evaluation is reversible,
// so any failure before keyDown is explicitly not performed. Any keyDown
// transport error is ambiguous because Chrome may already have received it.
func PressEnterOnSelector(
	ctx context.Context,
	session *cdp.PageSession,
	selector string,
) (DispatchOutcome, error) {
	if strings.TrimSpace(selector) == "" {
		return DispatchOutcome{Dispatch: DispatchNotPerformed}, fmt.Errorf("selector is required")
	}
	return pressKey(ctx, session, selector, "Enter", "", 0, 0)
}

// PressNativeKey sends browser input for CLI navigation and default actions.
func PressNativeKey(ctx context.Context, session *cdp.PageSession, selector, key string, virtualKey, modifiers int) (DispatchOutcome, error) {
	// Carriage return lets Chrome run the default action of a focused button.
	text := ""
	if key == "Enter" {
		text = "\r"
	}
	return pressKey(ctx, session, selector, key, text, virtualKey, modifiers)
}

func pressKey(ctx context.Context, session *cdp.PageSession, selector, key, text string, virtualKey, modifiers int) (DispatchOutcome, error) {
	if session == nil {
		return DispatchOutcome{Dispatch: DispatchNotPerformed}, fmt.Errorf("page session is required")
	}
	if selector = strings.TrimSpace(selector); selector != "" {
		if _, err := FocusKeyTarget(ctx, session, 0, selector); err != nil {
			return DispatchOutcome{Dispatch: DispatchNotPerformed}, err
		}
	}

	event := struct {
		Type       string `json:"type"`
		Key        string `json:"key"`
		Code       string `json:"code"`
		Text       string `json:"text,omitempty"`
		VirtualKey int    `json:"windowsVirtualKeyCode,omitempty"`
		Modifiers  int    `json:"modifiers,omitempty"`
	}{Type: "keyDown", Key: key, Code: key, Text: text, VirtualKey: virtualKey, Modifiers: modifiers}
	if virtualKey != 0 && text == "" {
		event.Type = "rawKeyDown"
	}
	down, _ := json.Marshal(event)
	if _, err := session.Exec(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return DispatchOutcome{Dispatch: DispatchUnknown, RawInputAttempted: true}, fmt.Errorf("%s keyDown outcome is ambiguous", key)
	}
	event.Type, event.Text = "keyUp", ""
	up, _ := json.Marshal(event)
	if _, err := session.Exec(ctx, "Input.dispatchKeyEvent", up); err != nil {
		return DispatchOutcome{Dispatch: DispatchPerformed, RawInputAttempted: true}, fmt.Errorf("%s keyUp confirmation failed after keyDown", key)
	}
	return DispatchOutcome{Dispatch: DispatchPerformed, RawInputAttempted: true}, nil
}

// FocusKeyTarget proves focus in the selected document before browser key input.
func FocusKeyTarget(ctx context.Context, session *cdp.PageSession, contextID int, selector string) (KeyFocus, error) {
	var result KeyFocus
	encodedSelector, err := json.Marshal(selector)
	if err != nil {
		return result, fmt.Errorf("encode selector")
	}
	focusExpression := fmt.Sprintf(`(() => {
	  const selector = %s;
	  const inFrame = %t;
	  const evidence = target => ({
	    target_found: !!target,
	    focused: !!target && document.activeElement === target &&
	      (!inFrame || (document.hasFocus() && !target.matches("iframe, frame, object, embed"))),
	    url: location.href, title: document.title,
	  });
	  if (!selector) {
	    return evidence(document.activeElement);
	  }
	  let elements;
	  try {
	    elements = Array.from(document.querySelectorAll(selector));
	  } catch (_) {
	    return {target_found: false, focused: false};
	  }
	  if (elements.length !== 1) {
	    return {target_found: false, focused: false};
	  }
	  const target = elements[0];
	  target.focus();
	  return evidence(target);
	})()`, encodedSelector, contextID != 0)
	evaluated, err := session.EvaluateInContext(ctx, focusExpression, true, contextID)
	if err != nil || evaluated.Exception != nil || len(evaluated.Object.Value) == 0 {
		return result, fmt.Errorf("exact selector could not be focused before key dispatch")
	}
	if err := json.Unmarshal(evaluated.Object.Value, &result); err != nil {
		return result, fmt.Errorf("exact selector focus could not be verified before key dispatch")
	}
	if !result.TargetFound || !result.Focused {
		return result, fmt.Errorf("exact selector was not focused before key dispatch")
	}
	return result, nil
}

type KeyFocus struct {
	TargetFound bool   `json:"target_found"`
	Focused     bool   `json:"focused"`
	URL         string `json:"url"`
	Title       string `json:"title"`
}

// ClickPoint dispatches one logical raw-input mouse click at an already
// provider-validated point. Mouse movement failure is proven not performed;
// transport failure at or after mousePressed is ambiguous and must not be
// retried across an irreversible boundary.
func ClickPoint(
	ctx context.Context,
	session *cdp.PageSession,
	x float64,
	y float64,
) (DispatchOutcome, error) {
	if session == nil {
		return DispatchOutcome{Dispatch: DispatchNotPerformed}, fmt.Errorf("page session is required")
	}
	if math.IsNaN(x) || math.IsNaN(y) ||
		math.IsInf(x, 0) || math.IsInf(y, 0) ||
		x < 0 || y < 0 {
		return DispatchOutcome{Dispatch: DispatchNotPerformed}, fmt.Errorf("click point is invalid")
	}
	events := []struct {
		params map[string]any
		raw    bool
	}{
		{
			params: map[string]any{
				"type": "mouseMoved", "x": x, "y": y, "button": "none",
			},
		},
		{
			params: map[string]any{
				"type": "mousePressed", "x": x, "y": y, "button": "left",
				"buttons": 1, "clickCount": 1,
			},
			raw: true,
		},
		{
			params: map[string]any{
				"type": "mouseReleased", "x": x, "y": y, "button": "left",
				"buttons": 0, "clickCount": 1,
			},
			raw: true,
		},
	}
	rawAttempted := false
	for _, event := range events {
		params, err := json.Marshal(event.params)
		if err != nil {
			return DispatchOutcome{Dispatch: DispatchNotPerformed}, fmt.Errorf("marshal mouse click")
		}
		if event.raw {
			rawAttempted = true
		}
		if _, err := session.Exec(ctx, "Input.dispatchMouseEvent", params); err != nil {
			if !rawAttempted {
				return DispatchOutcome{Dispatch: DispatchNotPerformed}, fmt.Errorf("mouse click was not performed")
			}
			return DispatchOutcome{
				Dispatch:          DispatchUnknown,
				RawInputAttempted: true,
			}, fmt.Errorf("mouse click outcome is ambiguous")
		}
	}
	return DispatchOutcome{Dispatch: DispatchPerformed, RawInputAttempted: true}, nil
}

// ClearFocusedComposer selects and deletes text in an owned, already focused
// composer. The caller must prove ownership before calling and observe a stable
// blank editor afterward. Any transport failure may have changed the draft.
func ClearFocusedComposer(ctx context.Context, session *cdp.PageSession) error {
	if session == nil {
		return fmt.Errorf("page session is required")
	}
	for _, params := range []map[string]any{
		{"type": "keyDown", "key": "a", "code": "KeyA", "modifiers": 2, "windowsVirtualKeyCode": 65},
		{"type": "keyUp", "key": "a", "code": "KeyA", "modifiers": 2, "windowsVirtualKeyCode": 65},
		{"type": "keyDown", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8},
		{"type": "keyUp", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8},
	} {
		raw, _ := json.Marshal(params)
		if _, err := session.Exec(ctx, "Input.dispatchKeyEvent", raw); err != nil {
			return fmt.Errorf("clear focused composer outcome is ambiguous: %w", err)
		}
	}
	return nil
}
