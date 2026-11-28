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

// createWebAuthnContext uses a dedicated transport to keep Chrome's lifetime
// for the imported context tied to its in-memory credential registry.
// The daemon must supply a transport to a browser reserved for this feature.
func createWebAuthnContext(ctx, lifetime context.Context, client *cdp.Client, registry *webauthn.Registry) (*webAuthnTargets, error) {
	var created struct{ BrowserContextID string }
	if err := client.Call(ctx, "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, &created); err != nil {
		client.CloseNormal()
		return nil, err
	}
	if created.BrowserContextID == "" {
		client.CloseNormal()
		return nil, errors.New("Chrome returned no WebAuthn browser context ID")
	}
	runCtx, stop := context.WithCancel(lifetime)
	targets := &webAuthnTargets{client: client, contextID: created.BrowserContextID, registry: registry}
	ready := make(chan error, 1)
	go func() {
		defer stop()
		defer client.CloseNormal()
		_ = targets.run(runCtx, client, ready)
	}()
	select {
	case err := <-ready:
		if err == nil && ctx.Err() == nil && runCtx.Err() == nil {
			return targets, nil
		}
		stop()
		return nil, errors.Join(err, ctx.Err(), runCtx.Err())
	case <-runCtx.Done():
		return nil, runCtx.Err()
	case <-ctx.Done():
		stop()
		return nil, ctx.Err()
	}
}

// webAuthnContexts owns the single debugger supervisor for a reserved runtime.
type webAuthnContexts struct {
	lifetime context.Context
	endpoint string
	mu       sync.Mutex
	targets  *webAuthnTargets
	client   *cdp.Client
}

func (m *webAuthnContexts) create(ctx context.Context, records []json.RawMessage) (string, error) {
	registry, err := webauthn.ParsePlaywright(records)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil {
		select {
		case <-m.client.Done():
		default:
			return "", errors.New("dispose the active virtual WebAuthn context before creating another")
		}
	}
	client, err := cdp.Dial(ctx, m.endpoint)
	if err != nil {
		return "", err
	}
	targets, err := createWebAuthnContext(ctx, m.lifetime, client, registry)
	if err != nil {
		return "", err
	}
	m.targets, m.client = targets, client
	return targets.contextID, nil
}

func (m *webAuthnContexts) release(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.targets != nil && id == m.targets.contextID {
		_ = m.client.CloseNormal()
		m.targets, m.client = nil, nil
	}
}

// createTarget stages navigation after the credential adapter is installed.
func (m *webAuthnContexts) createTarget(ctx context.Context, client cdp.CommandClient, raw json.RawMessage, result *json.RawMessage) error {
	var params map[string]json.RawMessage
	if err := json.Unmarshal(raw, &params); err != nil {
		return client.Call(ctx, "Target.createTarget", raw, result)
	}
	var id, url string
	_ = json.Unmarshal(params["browserContextId"], &id)
	_ = json.Unmarshal(params["url"], &url)
	m.mu.Lock()
	targets, supervisor := m.targets, m.client
	m.mu.Unlock()
	if targets == nil || id != targets.contextID || url == "" || url == "about:blank" {
		return client.Call(ctx, "Target.createTarget", raw, result)
	}

	params["url"] = json.RawMessage(`"about:blank"`)
	if err := client.Call(ctx, "Target.createTarget", params, result); err != nil {
		return err
	}
	var created struct{ TargetID string }
	if err := json.Unmarshal(*result, &created); err != nil || created.TargetID == "" {
		return errors.New("Chrome returned no target ID for the virtual WebAuthn page")
	}
	err := navigateWebAuthnTarget(ctx, targets, supervisor, created.TargetID, url)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultLeaseCleanupTimeout)
		defer cancel()
		return errors.Join(err, closeOwnedTarget(cleanup, client, created.TargetID))
	}
	return nil
}

func navigateWebAuthnTarget(ctx context.Context, targets *webAuthnTargets, supervisor *cdp.Client, targetID, url string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if session, ok := targets.readyPages.Load(targetID); ok {
			var result struct{ ErrorText string }
			if err := supervisor.CallSession(ctx, session.(string), "Page.navigate", map[string]any{"url": url}, &result); err != nil {
				return err
			}
			if result.ErrorText != "" {
				return errors.New(result.ErrorText)
			}
			return nil
		}
		select {
		case <-supervisor.Done():
			return errors.New("virtual WebAuthn supervisor disconnected before page initialization")
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *webAuthnContexts) export(id string) ([]webauthn.PlaywrightCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.targets != nil && id == m.targets.contextID {
		select {
		case <-m.client.Done():
		default:
			return m.targets.registry.ExportPlaywright()
		}
	}
	return nil, errors.New("virtual WebAuthn credentials are unavailable for this browser context")
}
