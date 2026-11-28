package chatgpt

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/testsupport"
)

type nativeDownloadEvents struct {
	EventClient
	events []cdp.Event
}

func (c *nativeDownloadEvents) ReadEvent(context.Context) (cdp.Event, error) {
	if len(c.events) == 0 {
		return cdp.Event{}, io.EOF
	}
	event := c.events[0]
	c.events = c.events[1:]
	return event, nil
}

func TestNativeImageDownloadMatchesExactFrameAndGUID(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "owned"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	client := &nativeDownloadEvents{events: []cdp.Event{
		{Method: "Browser.downloadWillBegin", Params: []byte(`{"frameId":"other","guid":"foreign"}`)},
		{Method: "Browser.downloadProgress", Params: []byte(`{"guid":"foreign","state":"completed"}`)},
		{Method: "Browser.downloadWillBegin", Params: []byte(`{"frameId":"exact","guid":"owned"}`)},
		{Method: "Browser.downloadProgress", Params: []byte(`{"guid":"unrelated","state":"canceled"}`)},
		{Method: "Browser.downloadProgress", Params: []byte(`{"guid":"owned","state":"completed","filePath":"/untrusted"}`)},
	}}
	got, err := readNativeImageDownload(context.Background(), client, "exact", dir, 8)
	if err != nil || string(got.Content) != "original" {
		t.Fatalf("download = %+v, %v", got, err)
	}
	if _, err := readNativeImageFile(context.Background(), filepath.Join(dir, "owned"), 7); err == nil {
		t.Fatal("download exceeding the limit was accepted")
	}
}

type nativeImageBrowser struct {
	*testsupport.Browser
	nativeDownloadEvents
	original []byte
	restored bool
}

func (b *nativeImageBrowser) ReadEvent(ctx context.Context) (cdp.Event, error) {
	return b.nativeDownloadEvents.ReadEvent(ctx)
}

func (b *nativeImageBrowser) DrainEvents(context.Context) ([]cdp.Event, error) { return nil, nil }

func (b *nativeImageBrowser) Call(ctx context.Context, method string, params any, result any) error {
	if method != "Browser.setDownloadBehavior" {
		return b.Browser.Call(ctx, method, params, result)
	}
	options := params.(map[string]any)
	if options["behavior"] == "default" {
		b.restored = true
		return nil
	}
	return os.WriteFile(filepath.Join(options["downloadPath"].(string), "owned"), b.original, 0600)
}

func (b *nativeImageBrowser) CallSession(ctx context.Context, session, method string, params any, result any) error {
	if method == "Page.getFrameTree" {
		return json.Unmarshal([]byte(`{"frameTree":{"frame":{"id":"exact","url":"https://chatgpt.com/c/conversation-safe"}}}`), result)
	}
	return b.Browser.CallSession(ctx, session, method, params, result)
}

func TestNativeImageAttachmentPublishesOriginalAndClosesRecoveryTab(t *testing.T) {
	browser := &nativeImageBrowser{Browser: testsupport.NewBrowser("unrelated"), original: syntheticPNG(t, 4, 3)}
	browser.events = []cdp.Event{
		{Method: "Browser.downloadWillBegin", Params: []byte(`{"frameId":"exact","guid":"owned"}`)},
		{Method: "Browser.downloadProgress", Params: []byte(`{"guid":"owned","state":"completed"}`)},
	}
	browser.Evaluate = func(expression string, _ *testsupport.Browser) (any, error) {
		if strings.Contains(expression, "elementFromPoint") {
			return map[string]any{"ready": true, "x": 20, "y": 20}, nil
		}
		return renderedObservation{
			RouteMatches: true, ConversationID: "conversation-safe", UserMessageCount: 1,
			AssistantCount: 1, GeneratedImageCount: 1, GeneratedImageReady: true,
		}, nil
	}
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), browser)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(localAttachmentTestDir(t), "export")
	result := DownloadAttachments(context.Background(), AttachmentBatchConfig{
		ReadConfig: ReadConfig{BrowserConfig: &BrowserConfig{Client: browser, Engine: engine, Journal: journal}},
		OutputDir:  output, NativeImage: true,
	}, "conversation-safe")
	data, ok := result.Data.(AttachmentBatchData)
	if !result.OK || !result.Cleanup.TargetClosed || !browser.restored ||
		!ok || data.Status != attachmentBatchComplete || len(data.Items) != 1 ||
		data.Items[0].Source != nativeImageReadMode || len(data.Items[0].SHA256) != 64 {
		t.Fatalf("native recovery result = %+v", result)
	}
	_, _, _, _, _, _, targets := browser.Snapshot()
	if len(targets) != 1 || targets["unrelated"].TargetID != "unrelated" {
		t.Fatalf("remaining targets = %+v", targets)
	}
}
