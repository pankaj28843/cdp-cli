package daemon

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/webauthn"
)

const webAuthnBindingName = "__cdpVirtualWebAuthn"

type webAuthnWorld struct {
	Origin   string
	UniqueID string
	AuxData  struct {
		IsDefault bool
		FrameID   string
	}
}

// webAuthnBinding handles events serially on an owned CDP session.
// ownsFrame must verify the frame remains in the isolated context and is
// same-origin with its ancestors before a request can use restored credentials.
type webAuthnBinding struct {
	sessionID string
	registry  *webauthn.Registry
	worlds    map[int]webAuthnWorld
	ownsFrame func(context.Context, string, string) bool
}

//go:embed webauthn.js
var webAuthnScript string

// install prepares a paused target before the caller resumes it.
func (b *webAuthnBinding) install(ctx context.Context, client cdp.CommandClient) error {
	for _, step := range []struct {
		method string
		params any
	}{
		{"Page.enable", nil},
		{"Runtime.enable", nil},
		{"Runtime.addBinding", map[string]any{"name": webAuthnBindingName}},
		{"Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": webAuthnScript, "runImmediately": true}},
	} {
		if err := client.CallSession(ctx, b.sessionID, step.method, step.params, nil); err != nil {
			return fmt.Errorf("install virtual WebAuthn binding: %s failed", step.method)
		}
	}
	return nil
}

func (b *webAuthnBinding) handle(ctx context.Context, client cdp.CommandClient, event cdp.Event) error {
	if event.SessionID != b.sessionID {
		return nil
	}
	switch event.Method {
	case "Runtime.executionContextCreated":
		var params struct {
			Context struct {
				webAuthnWorld
				ID int
			}
		}
		if json.Unmarshal(event.Params, &params) == nil {
			delete(b.worlds, params.Context.ID)
			if params.Context.ID == 0 || !params.Context.isValid() {
				return nil
			}
			if b.worlds == nil {
				b.worlds = make(map[int]webAuthnWorld)
			}
			b.worlds[params.Context.ID] = params.Context.webAuthnWorld
		}
	case "Runtime.executionContextDestroyed":
		var params struct{ ExecutionContextID int }
		if json.Unmarshal(event.Params, &params) == nil {
			delete(b.worlds, params.ExecutionContextID)
		}
	case "Runtime.executionContextsCleared":
		clear(b.worlds)
	case "Runtime.bindingCalled":
		return b.respond(ctx, client, event.Params)
	}
	return nil
}

func (w webAuthnWorld) isValid() bool {
	return w.UniqueID != "" && w.AuxData.IsDefault && w.AuxData.FrameID != ""
}

func (b *webAuthnBinding) respond(ctx context.Context, client cdp.CommandClient, raw json.RawMessage) error {
	var params struct {
		Name, Payload      string
		ExecutionContextID int
	}
	if json.Unmarshal(raw, &params) != nil || params.Name != webAuthnBindingName || len(params.Payload) > 64<<10 {
		return nil
	}
	world, found := b.worlds[params.ExecutionContextID]
	if !found {
		return nil
	}
	var request struct {
		ID         uint64
		RPID       string
		Challenge  string
		AllowedIDs []string
	}
	if json.Unmarshal([]byte(params.Payload), &request) != nil || request.ID == 0 {
		return nil
	}
	var assertion *webauthn.Assertion
	origin, err := url.Parse(world.Origin)
	if err == nil && (origin.Scheme == "https" || origin.Scheme == "http" && origin.Hostname() == "localhost") &&
		origin.Hostname() != "" &&
		origin.User == nil && world.Origin == origin.Scheme+"://"+origin.Host &&
		b.ownsFrame(ctx, world.AuxData.FrameID, world.Origin) {
		rpID := request.RPID
		if rpID == "" {
			rpID = origin.Hostname()
		}
		challenge, err := base64.RawURLEncoding.Strict().DecodeString(request.Challenge)
		if rpID == origin.Hostname() && err == nil && len(challenge) > 0 {
			result, err := b.registry.Assert(rpID, world.Origin, request.Challenge, request.AllowedIDs)
			if err == nil {
				assertion = &result
			}
		}
	}

	response, err := json.Marshal(struct {
		ID        uint64              `json:"id"`
		Assertion *webauthn.Assertion `json:"assertion"`
	}{request.ID, assertion})
	if err != nil {
		return err
	}
	return client.CallSession(ctx, b.sessionID, "Runtime.evaluate", map[string]any{
		"uniqueContextId": world.UniqueID,
		"expression":      "globalThis.__cdpVirtualWebAuthnResolve?.(" + string(response) + ")",
	}, nil)
}
