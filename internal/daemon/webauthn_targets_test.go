package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

type webAuthnTargetTestClient struct {
	bindingTestClient
	calls *[]string
}

func (c webAuthnTargetTestClient) Call(ctx context.Context, method string, params any, _ any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	*c.calls = append(*c.calls, params.(map[string]any)["sessionId"].(string)+":"+method)
	return nil
}

func TestWebAuthnTargetsResumeAndScopeAttachments(t *testing.T) {
	failure := errors.New("setup failed")
	var calls []string
	targets := webAuthnTargets{contextID: "owned", client: webAuthnTargetTestClient{
		calls: &calls,
		bindingTestClient: bindingTestClient{evaluate: func(session, method string, _ map[string]any) error {
			calls = append(calls, session+":"+method)
			if session == "broken" && method == "Target.setAutoAttach" {
				return failure
			}
			return nil
		}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	attach := func(parent, session, kind, browserContext string) error {
		t.Helper()
		params, err := json.Marshal(map[string]any{
			"sessionId": session, "waitingForDebugger": true,
			"targetInfo": cdp.TargetInfo{Type: kind, BrowserContextID: browserContext},
		})
		if err != nil {
			t.Fatal(err)
		}
		return targets.handle(ctx, cdp.Event{SessionID: parent, Method: "Target.attachedToTarget", Params: params})
	}
	for _, tc := range []struct {
		parent, session, kind, browserContext string
		owned, broken                         bool
	}{
		{"", "foreign", "page", "other", false, false},
		{"", "root", "page", "owned", true, false},
		{"root", "child", "iframe", "", true, false},
		{"root", "mismatch", "iframe", "other", false, false},
		{"foreign", "untrusted", "iframe", "", false, false},
		{"", "broken", "page", "owned", true, true},
	} {
		calls = nil
		err := attach(tc.parent, tc.session, tc.kind, tc.browserContext)
		if tc.broken && !errors.Is(err, failure) || !tc.broken && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.session, err)
		}
		var expected []string
		if tc.owned {
			for _, method := range []string{"Page.enable", "Runtime.enable", "Runtime.addBinding", "Page.addScriptToEvaluateOnNewDocument", "Target.setAutoAttach"} {
				expected = append(expected, tc.session+":"+method)
			}
		}
		expected = append(expected, tc.session+":Runtime.runIfWaitingForDebugger")
		if !tc.owned || tc.broken {
			expected = append(expected, tc.session+":Target.detachFromTarget")
		}
		if !slices.Equal(calls, expected) || (targets.sessions[tc.session].webAuthnBinding != nil) != (tc.owned && !tc.broken) {
			t.Fatalf("%s: calls %v, want %v, sessions %v", tc.session, calls, expected, targets.sessions)
		}
	}
	err := targets.handle(ctx, cdp.Event{Method: "Target.detachedFromTarget", Params: json.RawMessage(`{"sessionId":"child"}`)})
	if err != nil || targets.sessions["child"].webAuthnBinding != nil {
		t.Fatalf("detached session is still registered: %v", err)
	}
}

type webAuthnFrameTestClient struct {
	cdp.CommandClient
	trees map[string]string
}

func (c webAuthnFrameTestClient) CallSession(_ context.Context, session, method string, _, result any) error {
	if method != "Page.getFrameTree" {
		return errors.New("unexpected command")
	}
	return json.Unmarshal([]byte(c.trees[session]), result)
}

func TestWebAuthnTargetsRequireSameOriginAncestry(t *testing.T) {
	const origin = "https://example.test"
	trees := map[string]string{
		"page":    `{"frameTree":{"frame":{"id":"root","securityOrigin":"https://example.test"},"childFrames":[{"frame":{"id":"same","securityOrigin":"https://example.test"}},{"frame":{"id":"cross","securityOrigin":"https://other.test"},"childFrames":[{"frame":{"id":"nested","securityOrigin":"https://example.test"}}]}]}}`,
		"same":    `{"frameTree":{"frame":{"id":"separate","parentId":"same","securityOrigin":"https://example.test"}}}`,
		"cross":   `{"frameTree":{"frame":{"id":"separate","parentId":"cross","securityOrigin":"https://example.test"}}}`,
		"unknown": `{"frameTree":{"frame":{"id":"separate","securityOrigin":"https://example.test"}}}`,
	}
	targets := webAuthnTargets{
		client: webAuthnFrameTestClient{trees: trees},
		sessions: map[string]webAuthnTarget{
			"page": {}, "same": {parent: "page"}, "cross": {parent: "page"}, "unknown": {parent: "page"},
		},
	}
	for _, tc := range []struct {
		session, frame string
		want           bool
	}{
		{"page", "root", true},
		{"page", "same", true},
		{"page", "nested", false},
		{"same", "separate", true},
		{"cross", "separate", false},
		{"unknown", "separate", false},
		{"foreign", "root", false},
	} {
		if got := targets.ownsFrame(context.Background(), tc.session, tc.frame, origin); got != tc.want {
			t.Errorf("ownsFrame(%q, %q) = %t, want %t", tc.session, tc.frame, got, tc.want)
		}
	}
	delete(targets.sessions, "page")
	if targets.ownsFrame(context.Background(), "same", "separate", origin) {
		t.Fatal("accepted iframe with a detached ancestor")
	}
}

func TestWebAuthnContextProcessesAttachmentsAndReleasesAutoAttach(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	commands := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var request struct {
				ID     int
				Method string
				Params struct{ AutoAttach, DisposeOnDetach bool }
			}
			if wsjson.Read(ctx, conn, &request) != nil {
				return
			}
			commands <- request.Method
			if request.Params.AutoAttach {
				event := cdp.Event{Method: "Target.attachedToTarget", Params: json.RawMessage(
					`{"sessionId":"foreign","targetInfo":{"type":"page","browserContextId":"other"},"waitingForDebugger":true}`)}
				if wsjson.Write(ctx, conn, event) != nil {
					return
				}
			}
			result := map[string]any{}
			if request.Method == "Target.createBrowserContext" && request.Params.DisposeOnDetach {
				result["browserContextId"] = "owned"
			}
			if wsjson.Write(ctx, conn, map[string]any{"id": request.ID, "result": result}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	client, err := cdp.Dial(ctx, strings.Replace(server.URL, "http", "ws", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseNormal()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	targets, err := createWebAuthnContext(ctx, runCtx, client, nil)
	if err != nil || targets.contextID != "owned" {
		t.Fatalf("create credential context: %v", err)
	}
	expect := func(want string) {
		t.Helper()
		select {
		case method := <-commands:
			if method != want {
				t.Fatalf("got %s, want %s", method, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	expect("Target.createBrowserContext")
	expect("Target.setAutoAttach")
	expect("Runtime.runIfWaitingForDebugger")
	expect("Target.detachFromTarget")
	stop()
	expect("Target.setAutoAttach")
	select {
	case <-client.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
