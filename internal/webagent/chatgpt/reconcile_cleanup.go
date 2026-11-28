package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/browserflow"
	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/webagent"
)

// ReconcileCleanup verifies an independently closed target and returns a new
// receipt. The browser interaction is limited to listing targets.
func ReconcileCleanup(ctx context.Context, client cdp.CommandClient, journal browserflow.Journal, askPath, closePath string) ([]byte, error) {
	original, err := readOwnedAskReceipt(askPath)
	if err != nil {
		return nil, fmt.Errorf("read original ask receipt: %w", err)
	}
	var ask ownedAskReceipt
	if err := json.Unmarshal(original, &ask); err != nil {
		return nil, errors.New("original ask receipt must contain valid JSON")
	}
	record, err := ask.loadOneSendRecord(ctx, journal)
	if err != nil {
		return nil, err
	}
	if !ask.OK || ask.Error != nil || ask.State != webagent.StateTerminal ||
		ask.Stage != webagent.StageObserveTerminal || ask.Conversation == nil ||
		ask.Conversation.ID == "" || ask.Conversation.ID != record.ConversationID ||
		ask.Cleanup.State != webagent.CleanupPending || ask.Cleanup.TargetClosed ||
		ask.Evidence.Target.Closed || strings.TrimSpace(ask.Data.Text) == "" ||
		ask.Data.OutputKind == "image" || isImageTool(ask.Data.Tool) {
		return nil, errors.New("provide the original completed text ask receipt with pending cleanup and matching journal conversation")
	}
	closed := record.Phase == browserflow.PhaseClosed && record.Cleanup == browserflow.CleanupClosed
	if !closed && (record.Cleanup != browserflow.CleanupPending ||
		(record.Phase != browserflow.PhaseTerminal && record.Phase != browserflow.PhaseCleanupPending)) {
		return nil, errors.New("ask journal must show terminal output and pending or completed cleanup")
	}

	proof, err := readOwnedAskReceipt(closePath)
	if err != nil {
		return nil, fmt.Errorf("read exact page close receipt: %w", err)
	}
	var closeReceipt struct {
		OK         bool   `json:"ok"`
		Action     string `json:"action"`
		Closed     bool   `json:"closed"`
		TargetGone bool   `json:"target_gone"`
		WaitGone   bool   `json:"wait_gone"`
		Target     struct {
			ID string `json:"id"`
		} `json:"target"`
	}
	if err := json.Unmarshal(proof, &closeReceipt); err != nil ||
		!closeReceipt.OK || closeReceipt.Action != "closed" || !closeReceipt.Closed ||
		!closeReceipt.TargetGone || !closeReceipt.WaitGone || closeReceipt.Target.ID != record.TargetID {
		return nil, errors.New("provide the successful page close JSON receipt with target_gone=true for the exact ask target")
	}

	targets, err := cdp.ListTargetsWithClient(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("verify target absence on the original browser connection: %w", err)
	}
	for _, target := range targets {
		if target.TargetID == record.TargetID {
			return nil, errors.New("ask target is still open on the selected connection; verify the original connection and close the exact target before retrying")
		}
	}

	if !closed {
		if record.Phase != browserflow.PhaseCleanupPending {
			record.Phase = browserflow.PhaseCleanupPending
			record.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			if err := journal.Save(ctx, record); err != nil {
				return nil, fmt.Errorf("persist pending cleanup; retry with the same receipts: %w", err)
			}
		}
		record.Phase = browserflow.PhaseClosed
		record.Cleanup = browserflow.CleanupClosed
		record.LastErrorClass = ""
		record.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := journal.Save(ctx, record); err != nil {
			return nil, fmt.Errorf("persist verified cleanup; retry with the same receipts: %w", err)
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(original, &fields); err != nil {
		return nil, err
	}
	ask.Evidence.Target.Closed = true
	ask.Cleanup.State = webagent.CleanupClosed
	ask.Cleanup.TargetClosed = true
	ask.Cleanup.TargetPollObserved = true
	ask.Cleanup.CloseProof = "exact_target_absent_after_verified_page_close"
	ask.Cleanup.FailurePhase = ""
	fields["stage"] = json.RawMessage(`"closed"`)
	fields["cleanup"], _ = json.Marshal(ask.Cleanup)
	fields["evidence"], _ = json.Marshal(ask.Evidence)
	return json.MarshalIndent(fields, "", "  ")
}
