package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

type bindingTestClient struct {
	cdp.CommandClient
	evaluate func(string, string, map[string]any) error
}

func (c bindingTestClient) CallSession(_ context.Context, session, method string, params any, _ any) error {
	values, _ := params.(map[string]any)
	return c.evaluate(session, method, values)
}

func TestWebAuthnBindingUsesBrowserOriginAndExactExecutionWorld(t *testing.T) {
	ctx := context.Background()
	ownedChecks, responses := 0, 0
	handler := webAuthnBinding{
		sessionID: "owned",
		ownsFrame: func(_ context.Context, frame, origin string) bool {
			ownedChecks++
			if frame != "frame" || origin != "https://actual.test" {
				t.Fatalf("ownership check used unverified values %q %q", frame, origin)
			}
			return true
		},
	}
	client := bindingTestClient{evaluate: func(session, method string, params map[string]any) error {
		responses++
		if session != "owned" || method != "Runtime.evaluate" || params["uniqueContextId"] != "unique-world" ||
			params["expression"] != "globalThis.__cdpVirtualWebAuthnResolve?.({\"id\":1,\"assertion\":null})" {
			t.Fatalf("unexpected binding reply: %s %s %v", session, method, params)
		}
		return nil
	}}
	send := func(session, method, params string) {
		t.Helper()
		if err := handler.handle(ctx, client, cdp.Event{SessionID: session, Method: method, Params: json.RawMessage(params)}); err != nil {
			t.Fatal(err)
		}
	}
	const world = `{"context":{"id":7,"uniqueId":"unique-world","origin":"https://actual.test","auxData":{"isDefault":true,"frameId":"frame"}}}`
	const request = `{"name":"__cdpVirtualWebAuthn","executionContextId":7,"payload":"{\"id\":1,\"origin\":\"https://spoof.test\",\"rpId\":\"spoof.test\",\"challenge\":\"YQ\"}"}`
	send("foreign", "Runtime.executionContextCreated", world)
	send("owned", "Runtime.bindingCalled", request)
	send("owned", "Runtime.executionContextCreated", world)
	send("foreign", "Runtime.bindingCalled", request)
	send("owned", "Runtime.bindingCalled", request)
	send("owned", "Runtime.executionContextDestroyed", `{"executionContextId":7}`)
	send("owned", "Runtime.bindingCalled", request)
	if ownedChecks != 1 || responses != 1 {
		t.Fatalf("ownership checks=%d responses=%d, want one each", ownedChecks, responses)
	}
}

func TestWebAuthnBindingInstallsBeforeResume(t *testing.T) {
	handler := webAuthnBinding{sessionID: "owned"}
	methods := []string{"Page.enable", "Runtime.enable", "Runtime.addBinding", "Page.addScriptToEvaluateOnNewDocument"}
	step := 0
	client := bindingTestClient{evaluate: func(session, method string, params map[string]any) error {
		if session != "owned" || step >= len(methods) || method != methods[step] {
			t.Fatalf("unexpected install step %d: %s %s", step, session, method)
		}
		if method == "Runtime.addBinding" && params["name"] != webAuthnBindingName {
			t.Fatal("incorrect binding name")
		}
		if method == "Page.addScriptToEvaluateOnNewDocument" && (params["source"] == "" || params["runImmediately"] != true) {
			t.Fatal("missing immediate document initialization")
		}
		step++
		return nil
	}}
	if err := handler.install(context.Background(), client); err != nil {
		t.Fatal(err)
	}
	if step != len(methods) {
		t.Fatalf("ran %d install steps, want %d", step, len(methods))
	}
}
