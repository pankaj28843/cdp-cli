package chatgpt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	*authenticatedReadBrowser
	nativeDownloadEvents
	original []byte
	armed    bool
	restored bool
}

func (b *nativeImageBrowser) ReadEvent(ctx context.Context) (cdp.Event, error) {
	if !b.armed {
		return b.authenticatedReadBrowser.ReadEvent(ctx)
	}
	return b.nativeDownloadEvents.ReadEvent(ctx)
}

func (b *nativeImageBrowser) DrainEvents(context.Context) ([]cdp.Event, error) { return nil, nil }

func (b *nativeImageBrowser) Call(ctx context.Context, method string, params any, result any) error {
	if method != "Browser.setDownloadBehavior" {
		return b.authenticatedReadBrowser.Call(ctx, method, params, result)
	}
	options := params.(map[string]any)
	if options["behavior"] == "default" {
		b.restored = true
		return nil
	}
	b.armed = true
	return os.WriteFile(filepath.Join(options["downloadPath"].(string), "owned"), b.original, 0600)
}

func (b *nativeImageBrowser) CallSession(ctx context.Context, session, method string, params any, result any) error {
	if method == "Page.getFrameTree" {
		return json.Unmarshal([]byte(`{"frameTree":{"frame":{"id":"exact","url":"https://chatgpt.com/c/conversation-safe"}}}`), result)
	}
	return b.authenticatedReadBrowser.CallSession(ctx, session, method, params, result)
}

func TestNativeImageAttachmentPublishesOriginalAndClosesRecoveryTab(t *testing.T) {
	for _, mode := range []string{"explicit", "canonical-incomplete", "browser-not-found"} {
		t.Run(mode, func(t *testing.T) { testNativeImageRecovery(t, mode) })
	}
}

func testNativeImageRecovery(t *testing.T, mode string) {
	browser := &nativeImageBrowser{authenticatedReadBrowser: newAuthenticatedReadBrowser(nil), original: syntheticPNG(t, 4, 3)}
	browser.nativeDownloadEvents.events = []cdp.Event{
		{Method: "Browser.downloadWillBegin", Params: []byte(`{"frameId":"exact","guid":"owned"}`)},
		{Method: "Browser.downloadProgress", Params: []byte(`{"guid":"owned","state":"completed"}`)},
	}
	browser.Evaluate = func(expression string, _ *testsupport.Browser) (any, error) {
		switch {
		case strings.Contains(expression, "signed_in:"):
			return map[string]any{"signed_in": true}, nil
		case strings.Contains(expression, "/backend-api/conversation/conversation-safe"):
			return map[string]any{"status_code": http.StatusNotFound}, nil
		case strings.Contains(expression, "elementFromPoint"):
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
	now := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	client := fixedHTTPClient(http.StatusOK, `{"conversation_id":"conversation-safe","mapping":{}}`)
	if mode == "browser-not-found" {
		client = fixedHTTPClient(http.StatusUnauthorized, "")
	}
	result := DownloadAttachments(context.Background(), AttachmentBatchConfig{
		ReadConfig: ReadConfig{
			Store: newReadTestStore(t, now), Now: func() time.Time { return now },
			HTTPClient:    client,
			BrowserConfig: &BrowserConfig{Client: browser, Engine: engine, Journal: journal},
		},
		OutputDir: output, NativeImage: mode == "explicit",
	}, "conversation-safe")
	data, ok := result.Data.(AttachmentBatchData)
	if !result.OK || !result.Cleanup.TargetClosed || !browser.restored ||
		!ok || data.Status != attachmentBatchComplete || len(data.Items) != 1 ||
		data.Items[0].Source != nativeImageReadMode || len(data.Items[0].SHA256) != 64 {
		t.Fatalf("native recovery result = %+v", result)
	}
	record, err := journal.Load(context.Background(), result.Evidence.RunID)
	if err != nil || record.Postcondition != nativeImageRecoveryProof("conversation-safe", data.Items[0].SHA256) {
		t.Fatalf("native recovery lacks durable private proof: %v", err)
	}

	_, _, _, _, _, _, targets := browser.Snapshot()
	if len(targets) != 1 || targets["user-page"].TargetID != "user-page" {
		t.Fatalf("remaining targets = %+v", targets)
	}
	if mode == "explicit" {
		receipt, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		receiptPath := filepath.Join(output, "receipt.json")
		if err := os.WriteFile(receiptPath, receipt, 0600); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if err := verifyRecoveredImage(ctx, journal, "conversation-safe", receiptPath); err != nil {
			t.Fatal(err)
		}
		if err := verifyRecoveredImage(ctx, journal, "different-conversation", receiptPath); err == nil {
			t.Fatal("image proof accepted for a different conversation")
		}
		imagePath := filepath.Join(output, data.Items[0].FileName)
		if err := os.WriteFile(imagePath, syntheticPNG(t, 5, 3), 0600); err != nil {
			t.Fatal(err)
		}
		if err := verifyRecoveredImage(ctx, journal, "conversation-safe", receiptPath); err == nil {
			t.Fatal("image proof accepted after exported bytes changed")
		}
	}

}
