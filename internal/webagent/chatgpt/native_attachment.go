package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/browserflow"
	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/webagent"
)

func readNativeImageDownload(ctx context.Context, client EventClient, frameID, directory string, maxBytes int64) (attachmentPayload, error) {
	if frameID == "" {
		return attachmentPayload{}, errors.New("native image download requires an exact frame")
	}
	var guid string
	for {
		event, err := client.ReadEvent(ctx)
		if err != nil {
			return attachmentPayload{}, err
		}
		download, ok := cdp.ParseBrowserDownloadEvent(event)
		if !ok {
			continue
		}
		if download.Kind == "will-begin" && download.FrameID == frameID {
			if guid != "" || !filepath.IsLocal(download.GUID) || filepath.Base(download.GUID) != download.GUID {
				return attachmentPayload{}, errors.New("native image download identity is ambiguous or invalid")
			}
			guid = download.GUID
		}
		if download.Kind != "progress" || guid == "" || download.GUID != guid {
			continue
		}
		switch download.State {
		case "canceled":
			return attachmentPayload{}, errors.New("native image download was canceled")
		case "completed":
			return readNativeImageFile(ctx, filepath.Join(directory, guid), maxBytes)
		}
	}
}

func readNativeImageFile(ctx context.Context, path string, maxBytes int64) (attachmentPayload, error) {
	expected, err := cdp.WaitForCompletedDownloadFile(ctx, path)
	if err != nil || expected.Size() < 1 || expected.Size() > maxBytes {
		return attachmentPayload{}, errors.New("native image download file is missing or exceeds the byte limit")
	}
	file, err := os.Open(path)
	if err != nil {
		return attachmentPayload{}, errors.New("could not open the native image download")
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(expected, actual) {
		return attachmentPayload{}, errors.New("native image download file changed before read")
	}
	content, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(content)) != expected.Size() {
		return attachmentPayload{}, errors.New("native image download file changed during read")
	}
	return attachmentPayload{Content: content}, nil
}

func clickNativeImageControl(ctx context.Context, session *cdp.PageSession, conversationID string, viewerOpen bool) error {
	path, _ := json.Marshal("/c/" + conversationID)
	selector := `[data-conversation-role="assistant"] img[alt^="Generated image"],` +
		`[data-chatgpt-search-message-ids] [data-testid="generated-image-gallery"] img[alt^="Generated image"],` +
		`[data-virtualized-turn] [data-talvt-turn-state="complete"] [data-turn-transcript] [data-response-body] [data-image-preview-tile][data-web-image-tile] button[data-testid="generated-image-preview"] img[alt^="Generated image"]`
	if viewerOpen {
		selector = `[role="dialog"] button[aria-label="Download"]`
	}
	encodedSelector, _ := json.Marshal(selector)
	var point struct {
		Ready bool    `json:"ready"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}
	expectDialog, _ := json.Marshal(viewerOpen)
	_, err := pollUntil(ctx, 5*time.Second, 0, func() (bool, error) {
		point.Ready = false
		err := evaluateInto(ctx, session, `(() => {
		  if (location.origin !== 'https://chatgpt.com' || location.pathname !== `+string(path)+`) return {};
		  const visible = e => e.getClientRects().length > 0;
		  const dialogs = [...document.querySelectorAll('[role="dialog"]')].filter(visible);
		  if (dialogs.length !== (`+string(expectDialog)+` ? 1 : 0)) return {};
		  const matches = [...document.querySelectorAll(`+string(encodedSelector)+`)].filter(visible);
		  if (matches.length !== 1) return {};
		  const e = matches[0], r = e.getBoundingClientRect();
		  const x = r.left + r.width / 2, y = r.top + r.height / 2;
		  const hit = document.elementFromPoint(x, y);
		  return {ready: Boolean(hit && (hit === e || e.contains(hit)) && !e.disabled &&
		    e.getAttribute('aria-disabled') !== 'true'), x, y};
		})()`, &point)
		return point.Ready, err
	})
	if err != nil || !point.Ready {
		return errors.New("native image control is not uniquely actionable on the exact conversation")
	}
	outcome, err := browserflow.ClickPoint(ctx, session, point.X, point.Y)
	if err != nil || outcome.Dispatch != browserflow.DispatchPerformed {
		return errors.New("native image control click was not confirmed")
	}
	return nil
}

const nativeImageReadMode = "headed_browser_native_image"

func downloadNativeImage(ctx context.Context, config AttachmentBatchConfig, runID, conversationID string, initial AttachmentBatchData) webagent.Result {
	browser, failure := resolveBrowserFallback(ctx, config.ReadConfig)
	if failure != nil {
		return attachmentBatchFailureResult(runID, config.BuildCommit, webagent.StagePlanned, nativeImageReadMode,
			failure.code, failure.errClass, failure.message, initial)
	}
	initial.ReadMode = nativeImageReadMode
	result := runOwned(ctx, *browser, runID, webagent.OperationAttachmentsDownload, "", "about:blank", nativeImageReadMode, initial,
		func(lease *browserflow.Lease, target *webagent.TargetEvidence, cleanup webagent.CleanupEvidence) webagent.Result {
			fail := func(class, message string, data AttachmentBatchData) webagent.Result {
				return operationFailure(runID, config.BuildCommit, webagent.OperationAttachmentsDownload,
					webagent.StageObserveTerminal, nativeImageReadMode, target, cleanup,
					"chatgpt_native_image_recovery_failed", class, message, data, nil)
			}
			session := lease.Session()
			if err := preparePage(ctx, browser.Client, session, Origin+"/c/"+conversationID); err != nil {
				return fail("connection", "Could not open the exact conversation for native image recovery", initial)
			}
			if err := lease.MarkPrepared(ctx); err != nil {
				return fail("internal", "Could not persist native image recovery preparation", initial)
			}
			var seen renderedObservation
			_, err := pollUntil(ctx, 30*time.Second, 0, func() (bool, error) {
				err := observeRendered(ctx, session, &seen)
				return seen.RouteMatches && seen.ConversationID == conversationID && !seen.Streaming &&
					seen.UserMessageCount == 1 && seen.AssistantCount == 1 &&
					seen.GeneratedImageCount == 1 && seen.GeneratedImageReady, err
			})
			if err != nil {
				return fail("provider", "The exact conversation did not show one terminal generated image", initial)
			}
			limits := defaultAttachmentBatchLimits()
			payload, err := downloadNativeImagePayload(ctx, browser.Client, session, conversationID, limits.MaxItemBytes)
			if err != nil {
				return fail("provider", err.Error(), initial)
			}
			data, err := exportAttachmentCandidates(ctx, config.OutputDir,
				[]ConversationAttachment{{Kind: "image", Source: nativeImageReadMode}}, false,
				attachmentResolverFunc(func(context.Context, ConversationAttachment, int64) (attachmentPayload, *attachmentItemFailure) {
					return payload, nil
				}), limits)
			if err != nil {
				return fail("filesystem", "Could not publish the native image and manifest", initial)
			}
			data.ReadMode = nativeImageReadMode
			if data.SucceededCount != 1 {
				return fail("provider", "Native download bytes did not pass original image verification", data)
			}
			if err := lease.MarkTerminalWithPostcondition(ctx, nativeImageRecoveryProof(conversationID, data.Items[0].SHA256)); err != nil {
				return fail("internal", "Could not persist native image recovery completion", data)
			}
			result := operationSuccess(runID, config.BuildCommit, webagent.OperationAttachmentsDownload,
				webagent.StageObserveTerminal, nativeImageReadMode, target, cleanup, data, nil)
			result.State = webagent.StateTerminal
			return result
		})
	return sanitizeAttachmentTargetEvidence(result)
}

func nativeImageRecoveryProof(conversationID, imageSHA256 string) string {
	return nativeImageReadMode + ":" + fingerprintPrompt(conversationID+"\x00"+imageSHA256)
}

func downloadNativeImagePayload(ctx context.Context, client EventClient, session *cdp.PageSession, conversationID string, maxBytes int64) (attachmentPayload, error) {
	drainer, ok := client.(interface {
		EventClient
		DrainEvents(context.Context) ([]cdp.Event, error)
	})
	if !ok {
		return attachmentPayload{}, errors.New("native image recovery requires browser download events")
	}
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID  string `json:"id"`
				URL string `json:"url"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	raw, err := session.Exec(ctx, "Page.getFrameTree", nil)
	if err != nil || json.Unmarshal(raw, &tree) != nil || tree.FrameTree.Frame.ID == "" ||
		tree.FrameTree.Frame.URL != Origin+"/c/"+conversationID {
		return attachmentPayload{}, errors.New("could not verify the exact native download frame")
	}
	if err := clickNativeImageControl(ctx, session, conversationID, false); err != nil {
		return attachmentPayload{}, err
	}
	dir, err := os.MkdirTemp("", "cdp-native-image-")
	if err != nil {
		return attachmentPayload{}, errors.New("could not allocate a private native download directory")
	}
	defer os.RemoveAll(dir)
	restore, err := cdp.ArmBrowserDownload(ctx, drainer, dir)
	if err != nil {
		return attachmentPayload{}, errors.New("could not arm native image download")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = restore(cleanup)
	}()
	if err := clickNativeImageControl(ctx, session, conversationID, true); err != nil {
		return attachmentPayload{}, err
	}
	downloadCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	payload, err := readNativeImageDownload(downloadCtx, client, tree.FrameTree.Frame.ID, dir, maxBytes)
	if err != nil {
		return attachmentPayload{}, errors.New("the exact browser frame did not complete a verified native image download")
	}
	return payload, nil
}
