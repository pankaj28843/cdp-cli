package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/webauthn"
)

// webAuthnTargets consumes events from an exclusive auto-attach owner.
// A single worker must call handle in protocol order.
type webAuthnTargets struct {
	client     cdp.CommandClient
	contextID  string
	registry   *webauthn.Registry
	sessions   map[string]webAuthnTarget
	readyPages sync.Map // target ID to initialized session ID
}

type webAuthnTarget struct {
	*webAuthnBinding
	parent   string
	targetID string
}

func (t *webAuthnTargets) handle(ctx context.Context, event cdp.Event) error {
	switch event.Method {
	case "Target.attachedToTarget":
		var attachment struct {
			SessionID          string
			TargetInfo         cdp.TargetInfo
			WaitingForDebugger bool
		}
		if err := json.Unmarshal(event.Params, &attachment); err != nil {
			return err
		}
		if attachment.SessionID == "" {
			return errors.New("auto-attached target has no session ID")
		}
		info := attachment.TargetInfo
		_, hasParent := t.sessions[event.SessionID]
		ownedPage := event.SessionID == "" && info.Type == "page" && t.contextID != "" && info.BrowserContextID == t.contextID
		ownedFrame := hasParent && info.Type == "iframe" && (info.BrowserContextID == "" || info.BrowserContextID == t.contextID)
		if err := t.initialize(ctx, event.SessionID, attachment.SessionID, ownedPage || ownedFrame, attachment.WaitingForDebugger); err != nil {
			return err
		}
		if ownedPage {
			target := t.sessions[attachment.SessionID]
			target.targetID = info.TargetID
			t.sessions[attachment.SessionID] = target
			t.readyPages.Store(info.TargetID, attachment.SessionID)
		}
	case "Target.detachedFromTarget":
		var attachment struct{ SessionID string }
		if err := json.Unmarshal(event.Params, &attachment); err != nil {
			return err
		}
		t.readyPages.Delete(t.sessions[attachment.SessionID].targetID)
		delete(t.sessions, attachment.SessionID)
	default:
		if binding, ok := t.sessions[event.SessionID]; ok {
			return binding.handle(ctx, t.client, event)
		}
	}
	return nil
}

func (t *webAuthnTargets) initialize(ctx context.Context, parent, session string, owned, paused bool) error {
	var setupErr error
	if owned {
		binding := &webAuthnBinding{
			sessionID: session,
			registry:  t.registry,
			ownsFrame: func(ctx context.Context, frame, origin string) bool {
				return t.ownsFrame(ctx, session, frame, origin)
			},
		}
		setupErr = binding.install(ctx, t.client)
		if setupErr == nil {
			setupErr = t.client.CallSession(ctx, session, "Target.setAutoAttach", map[string]any{
				"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
			}, nil)
		}
		if setupErr == nil {
			if t.sessions == nil {
				t.sessions = make(map[string]webAuthnTarget)
			}
			t.sessions[session] = webAuthnTarget{webAuthnBinding: binding, parent: parent}
		}
	}

	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var resumeErr error
	if paused {
		resumeErr = t.client.CallSession(cleanup, session, "Runtime.runIfWaitingForDebugger", nil, nil)
	}
	if !owned || setupErr != nil || resumeErr != nil {
		delete(t.sessions, session)
		return errors.Join(setupErr, resumeErr, t.client.Call(cleanup, "Target.detachFromTarget", map[string]any{"sessionId": session}, nil))
	}
	return nil
}

type webAuthnFrameTree struct {
	Frame struct {
		ID             string
		ParentID       string
		SecurityOrigin string
	}
	ChildFrames []webAuthnFrameTree
}

func (t *webAuthnTargets) ownsFrame(ctx context.Context, session, frame, origin string) bool {
	for session != "" && frame != "" {
		target, ok := t.sessions[session]
		if !ok {
			return false
		}
		var result struct{ FrameTree webAuthnFrameTree }
		if err := t.client.CallSession(ctx, session, "Page.getFrameTree", nil, &result); err != nil ||
			!result.FrameTree.containsSameOrigin(frame, origin) {
			return false
		}
		session, frame = target.parent, result.FrameTree.Frame.ParentID
		// Root frames have no parent. A missing parent for an iframe is
		// ambiguous, so do not sign.
		if session == "" || frame == "" {
			return session == "" && frame == ""
		}
	}
	return false
}

func (tree webAuthnFrameTree) containsSameOrigin(frame, origin string) bool {
	if tree.Frame.SecurityOrigin != origin {
		return false
	}
	if tree.Frame.ID == frame {
		return true
	}
	for _, child := range tree.ChildFrames {
		if child.containsSameOrigin(frame, origin) {
			return true
		}
	}
	return false
}

// run owns browser-wide auto-attach for the lifetime of a dedicated transport.
// It must run only on an isolated browser, without the window marker.
func (t *webAuthnTargets) run(ctx context.Context, client *cdp.Client, ready chan<- error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	events := make(chan cdp.Event, 256)
	for _, method := range []string{
		"Target.attachedToTarget", "Target.detachedFromTarget",
		"Runtime.executionContextCreated", "Runtime.executionContextDestroyed",
		"Runtime.executionContextsCleared", "Runtime.bindingCalled",
	} {
		defer client.SubscribeEvent(method, func(event cdp.Event) bool {
			select {
			case events <- event:
			default:
				cancel(errors.New("virtual WebAuthn event queue overflow"))
			}
			return true
		})()
	}

	setAutoAttach := func(ctx context.Context, enabled bool) error {
		return client.Call(ctx, "Target.setAutoAttach", map[string]any{
			"autoAttach": enabled, "waitForDebuggerOnStart": enabled, "flatten": true,
			"filter": []map[string]any{{"type": "page"}, {"exclude": true}},
		}, nil)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if err := setAutoAttach(cleanup, false); err != nil {
			// Closing the exclusive transport releases its debugger holds.
			client.CloseNormal()
		}
	}()

	setup, stop := context.WithTimeout(ctx, 3*time.Second)
	err := setAutoAttach(setup, true)
	stop()
	select {
	case ready <- err:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-client.Done():
			return errors.New("virtual WebAuthn browser disconnected")
		case event := <-events:
			step, stop := context.WithTimeout(ctx, 3*time.Second)
			err := t.handle(step, event)
			stop()
			if err != nil {
				return err
			}
		}
	}
}
