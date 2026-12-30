package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/webagent"
	"github.com/pankaj28843/cdp-cli/internal/webagent/chatgpt"
)

func TestChatGPTAttachmentBatchCommandIsDiscoverable(t *testing.T) {
	root := (&app{out: &bytes.Buffer{}, err: &bytes.Buffer{}}).newRoot()
	command, _, err := root.Find([]string{
		"workflow", "agent", "chatgpt", "conversations",
		"download-attachments",
	})
	if err != nil || command == nil {
		t.Fatalf("download-attachments command not found: %v", err)
	}
	if command.Flag("output-dir") == nil ||
		!strings.Contains(command.Use, "CONVERSATION_ID") ||
		!strings.Contains(command.Long, "never overwritten") {
		t.Fatalf("attachment batch command = %+v", command)
	}
}

func TestChatGPTOperatorRecoveryPreservesDispatchAndPointsToExactJob(t *testing.T) {
	for _, tc := range []struct {
		code     string
		class    string
		wantNext string
		wantHint string
	}{
		{"chatgpt_browser_start_failed", "connection", "cdp --browser-mode headed pages --json", "no earlier attempt is unresolved"},
		{"chatgpt_attachment_observation_incomplete", "completion", "cdp workflow agent chatgpt job-status RUN_ID --json", "Do not submit again, reattach files, or close the tab"},
		{"chatgpt_preparation_submission_unknown", "completion", "cdp workflow agent chatgpt job-status RUN_ID --json", "Preserve the exact tab and inspect it read-only"},
		{"chatgpt_send_dispatch_unknown", "completion", "cdp workflow agent chatgpt job-status RUN_ID --json", "Do not resend or reattach"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			var out bytes.Buffer
			a := &app{out: &out, opts: options{json: true}}
			result := chatgpt.UnavailableOperation("test-build", webagent.OperationAsk, tc.code, tc.class, "Synthetic failure")
			if tc.class == "completion" {
				result.Error.RetrySafe = false
				result.Stage = webagent.StageAttached
				result.Evidence.Target = &webagent.TargetEvidence{TargetID: "synthetic-owned-id", Owned: true, Created: true}
				result.Evidence.BrowserMode = "headed"
				result.Cleanup = webagent.CleanupEvidence{State: webagent.CleanupPending, Required: true, TargetID: "synthetic-owned-id"}
			}
			if tc.code == "chatgpt_send_dispatch_unknown" {
				result.Stage = webagent.StageActionDispatched
				result.Action = &webagent.ActionEvidence{Dispatch: webagent.DispatchUnknown, AttemptCount: 1, RawInputCount: 1, PendingPersisted: true}
			}
			if err := a.renderWebAgentResult(context.Background(), "chatgpt ask", result); !errors.As(err, new(*renderedResultExit)) {
				t.Fatalf("expected rendered operation failure, got %v", err)
			}
			var got webagent.Result
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Error == nil || got.Error.Code != tc.code || got.Error.RetrySafe != result.Error.RetrySafe ||
				!strings.Contains(got.Error.Message, tc.wantHint) || !slices.Contains(got.NextCommands, tc.wantNext) {
				t.Fatalf("unexpected rendered result: %+v", got)
			}
			if (got.Action == nil) != (result.Action == nil) || (got.Action != nil && *got.Action != *result.Action) ||
				got.Cleanup != result.Cleanup || strings.Contains(strings.Join(got.NextCommands, " "), "synthetic-owned-id") {
				t.Fatalf("recovery changed dispatch/cleanup or copied target evidence into commands: %+v", got)
			}
		})
	}
}

func TestChatGPTTerminalImageOffersOriginalExportBeforeAnyClosure(t *testing.T) {
	result := webagent.NewMetadataResult(webagent.ProviderChatGPT, webagent.OperationAsk,
		chatgpt.AskData{OutputKind: "image", CompletionState: "terminal"}, "test-build", []string{"cdp workflow agent chatgpt conversations detail synthetic-id --json"})
	result.State = webagent.StateTerminal
	result.Conversation = &webagent.ConversationRef{ID: "synthetic-id"}
	human := chatgptOperatorRecovery(&result, "chatgpt ask: terminal")
	if !strings.Contains(human, "The generated image is the answer") || len(result.NextCommands) < 2 ||
		!strings.HasSuffix(result.NextCommands[0], "detail synthetic-id --json") ||
		!strings.Contains(result.NextCommands[1], "download-attachments CONVERSATION_ID --native-image") ||
		strings.Contains(strings.Join(result.NextCommands, " "), "page close") {
		t.Fatalf("human=%q next_commands=%v", human, result.NextCommands)
	}
}

func TestChatGPTIncompleteImageOnlyOffersReadRecovery(t *testing.T) {
	const await = "cdp workflow agent chatgpt conversations await synthetic-id --json"
	for _, rateLimited := range []bool{false, true} {
		data := chatgpt.AskData{Tool: chatgpt.ToolCreateImage, CompletionState: "incomplete", Metadata: map[string]any{}}
		if rateLimited {
			data.Metadata["rendered_read_error"] = "chatgpt_rate_limited"
		}
		result := webagent.NewMetadataResult(webagent.ProviderChatGPT, webagent.OperationAsk, data, "test-build", []string{await})
		result.State = webagent.StateIncomplete
		result.Conversation = &webagent.ConversationRef{ID: "synthetic-id"}
		human := chatgptOperatorRecovery(&result, "chatgpt ask: incomplete")
		commands := strings.Join(result.NextCommands, " ")
		if !strings.Contains(human, "do not resend") || result.NextCommands[0] != await ||
			!strings.Contains(commands, "job-status RUN_ID") || strings.Contains(commands, "page close") ||
			strings.Contains(commands, "--native-image") == rateLimited {
			t.Fatalf("rate limited = %t, human = %q, next_commands = %v", rateLimited, human, result.NextCommands)
		}
	}
}

func TestChatGPTResearchExportCommandIsDiscoverable(t *testing.T) {
	root := (&app{out: &bytes.Buffer{}, err: &bytes.Buffer{}}).newRoot()
	command, _, err := root.Find([]string{
		"workflow", "agent", "chatgpt", "conversations",
		"export-research",
	})
	if err != nil || command == nil {
		t.Fatalf("export-research command not found: %v", err)
	}
	if command.Flag("output") == nil || command.Flag("overwrite") == nil ||
		!strings.Contains(command.Use, "CONVERSATION_ID") ||
		!strings.Contains(command.Long, "isolated frame world") {
		t.Fatalf("research export command = %+v", command)
	}
}

func TestSelectHeadedProviderRuntimeOverridesAmbientDefaultOnly(t *testing.T) {
	t.Run("ambient default", func(t *testing.T) {
		a := &app{opts: options{}}
		a.newRoot()
		t.Setenv("CDP_BROWSER_MODE", "headless")
		if !a.selectHeadedProviderRuntime() {
			t.Fatal("ambient headless default was not overridden")
		}
		if got := a.browserModeName(); got != "headed" {
			t.Fatalf("provider browser mode = %q, want headed", got)
		}
	})

	t.Run("explicit headless", func(t *testing.T) {
		a := &app{opts: options{}}
		root := a.newRoot()
		if err := root.PersistentFlags().Set("browser-mode", "headless"); err != nil {
			t.Fatalf("set browser mode: %v", err)
		}
		if a.selectHeadedProviderRuntime() {
			t.Fatal("explicit headless mode was silently overridden")
		}
	})
}

func TestHeadedProviderRepairIgnoresForeignBrowserBudget(t *testing.T) {
	a := &app{opts: options{}}
	for _, operation := range []webagent.Operation{
		webagent.OperationTranscribe,
		webagent.OperationAuthRefresh,
		webagent.OperationCapabilities,
	} {
		if !a.headedProviderRepairMayUseOwnedTarget(operation) {
			t.Fatalf("operation %q should use an owned target even when foreign tabs are over budget", operation)
		}
	}
	if a.headedProviderRepairMayUseOwnedTarget(webagent.OperationAsk) {
		t.Fatal("ordinary ask operation should retain the global budget guard")
	}
	a.opts.allowOverBudget = true
	if !a.headedProviderRepairMayUseOwnedTarget(webagent.OperationAsk) {
		t.Fatal("explicit allow-over-budget override was ignored")
	}
}

func TestRenderWebAgentFailurePreservesEnvelopeAndNonzeroExit(t *testing.T) {
	var out bytes.Buffer
	a := &app{
		out:  &out,
		err:  &bytes.Buffer{},
		opts: options{json: true},
	}
	result := webagent.Result{
		OK:            false,
		SchemaVersion: webagent.OperationSchemaVersion,
		Provider:      webagent.ProviderClaude,
		Operation:     webagent.OperationDoctor,
		State:         webagent.StateFailed,
		Stage:         webagent.StagePlanned,
		Error: &webagent.OperationError{
			Code:      "claude_auth_missing",
			ErrClass:  "auth",
			Message:   "Claude auth evidence is missing",
			RetrySafe: true,
		},
		Data: map[string]any{"auth_state": "missing"},
		Evidence: webagent.Evidence{
			RunID:       "wa-render-failure",
			BuildCommit: "abc123",
			BrowserMode: "none",
			ReadMode:    "local_metadata",
		},
		Cleanup:      webagent.CleanupEvidence{State: webagent.CleanupNotRequired},
		NextCommands: []string{"cdp workflow agent claude auth refresh --json"},
	}

	err := a.renderWebAgentResult(context.Background(), "Claude auth missing", result)
	var rendered *renderedResultExit
	if !errors.As(err, &rendered) {
		t.Fatalf("render error = %v, want renderedResultExit", err)
	}
	if rendered.ExitCode != ExitPermission {
		t.Fatalf("exit code = %d, want %d", rendered.ExitCode, ExitPermission)
	}
	var got webagent.Result
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode rendered result: %v\n%s", err, out.String())
	}
	if got.OK || got.Error == nil || got.Error.Code != "claude_auth_missing" {
		t.Fatalf("rendered result = %+v", got)
	}
	if got.Error.Message != result.Error.Message || len(got.NextCommands) != 1 {
		t.Fatalf("auth guidance changed: %+v", got)
	}

	out.Reset()
	result.Operation = webagent.OperationAsk
	result.Error = &webagent.OperationError{
		Code: "claude_composer_changed", ErrClass: "provider", Message: "Claude composer changed",
	}
	if err := a.renderWebAgentResult(context.Background(), "Claude composer changed", result); !errors.As(err, &rendered) {
		t.Fatalf("render error = %v, want renderedResultExit", err)
	}
	got = webagent.Result{}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error == nil || got.Error.Code != result.Error.Code || got.Error.RetrySafe ||
		!strings.Contains(got.Error.Message, "$manage-feature-request") ||
		!strings.Contains(got.Error.Message, "unknown submission") {
		t.Fatalf("workflow error = %+v", got.Error)
	}
	for _, command := range []string{"cdp --help", "cdp eval --help", "cdp protocol exec --help"} {
		if !slices.Contains(got.NextCommands, command) {
			t.Errorf("missing %q from %v", command, got.NextCommands)
		}
	}

	out.Reset()
	result.PreserveOperationFailure()
	result.Error = &webagent.OperationError{
		Code: "claude_exact_target_cleanup_failed", ErrClass: "cleanup", Message: "Exact target cleanup failed",
	}
	if err := a.renderWebAgentResult(context.Background(), "Exact target cleanup failed", result); !errors.As(err, &rendered) {
		t.Fatalf("render error = %v, want renderedResultExit", err)
	}
	got = webagent.Result{}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error == nil || got.Error.Code != result.Error.Code || got.Error.RetrySafe ||
		got.Evidence.OperationFailure == nil || *got.Evidence.OperationFailure != *result.Evidence.OperationFailure ||
		!strings.HasPrefix(got.Error.Message, result.Error.Message) ||
		!slices.Contains(got.NextCommands, "cdp protocol --help") {
		t.Fatalf("cleanup failure lost its primary error or workflow recovery: %+v", got)
	}

	out.Reset()
	result.Provider = webagent.ProviderChatGPT
	result.Stage = webagent.StageActionDispatched
	result.Evidence.OperationFailure = nil
	result.Evidence.BrowserMode = "headed"
	result.Evidence.Target = &webagent.TargetEvidence{TargetID: "pending-page", Owned: true, Created: true}
	result.Action = &webagent.ActionEvidence{Dispatch: webagent.DispatchPerformed, AttemptCount: 1, RawInputCount: 1, PendingPersisted: true}
	result.Cleanup = webagent.CleanupEvidence{State: webagent.CleanupPending, TargetID: "pending-page", Required: true}
	result.Error = &webagent.OperationError{
		Code: "chatgpt_submission_identity_unproven", ErrClass: "completion", Message: "Submission identity unproved",
	}
	result.NextCommands = []string{}
	if err := a.renderWebAgentResult(context.Background(), "Submission identity unproved", result); !errors.As(err, &rendered) {
		t.Fatalf("render error = %v, want renderedResultExit", err)
	}
	got = webagent.Result{}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error == nil || got.Error.RetrySafe ||
		!strings.Contains(got.Error.Message, "evidence.target.target_id") ||
		!strings.Contains(got.Error.Message, "$dev-browser") ||
		!slices.Contains(got.NextCommands, "cdp protocol --help") {
		t.Fatalf("submission identity failure lacks safe inspection guidance: %+v", got)
	}

}

func TestRenderWebAgentResultPreservesAttachmentOnlyChatGPTDetail(
	t *testing.T,
) {
	var out bytes.Buffer
	a := &app{
		out:  &out,
		err:  &bytes.Buffer{},
		opts: options{json: true},
	}
	result := webagent.Result{
		OK:            true,
		SchemaVersion: webagent.OperationSchemaVersion,
		Provider:      webagent.ProviderChatGPT,
		Operation:     webagent.OperationConversationsDetail,
		State:         webagent.StateTerminal,
		Stage:         webagent.StageObserveTerminal,
		Data: chatgpt.ConversationDetailData{
			SchemaVersion:  chatgpt.ConversationDetailSchemaVersion,
			StatusCode:     200,
			ConversationID: "conversation-image-only",
			Attachments: []chatgpt.ConversationAttachment{
				{
					Kind:      "image",
					Alt:       "Generated high-resolution image",
					Source:    "sediment://file_generated_image",
					SizeBytes: 2457600,
					Width:     1536,
					Height:    1024,
				},
			},
			CompletionState: "terminal",
			ReadMode:        "candidate_http",
			Metadata:        map[string]any{},
		},
		Evidence: webagent.Evidence{
			RunID:       "wa-render-attachment-only",
			BuildCommit: "test-commit",
			BrowserMode: "none",
			ReadMode:    "candidate_http",
		},
		Cleanup:      webagent.CleanupEvidence{State: webagent.CleanupNotRequired},
		NextCommands: []string{},
	}

	if err := a.renderWebAgentResult(
		context.Background(),
		"chatgpt conversation detail: terminal",
		result,
	); err != nil {
		t.Fatalf("render attachment-only detail: %v", err)
	}
	var rendered struct {
		Data struct {
			Text        string                           `json:"text"`
			Attachments []chatgpt.ConversationAttachment `json:"attachments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &rendered); err != nil {
		t.Fatalf("decode rendered detail: %v\n%s", err, out.String())
	}
	if rendered.Data.Text != "" ||
		len(rendered.Data.Attachments) != 1 ||
		rendered.Data.Attachments[0].Source !=
			"sediment://file_generated_image" ||
		rendered.Data.Attachments[0].Width != 1536 ||
		rendered.Data.Attachments[0].Height != 1024 {
		t.Fatalf("rendered detail = %+v", rendered.Data)
	}
}

func TestChatGPTImageContinuationIsDiscoverable(t *testing.T) {
	root := (&app{out: &bytes.Buffer{}, err: &bytes.Buffer{}}).newRoot()
	command, _, err := root.Find([]string{"workflow", "agent", "chatgpt", "ask"})
	if err != nil || command == nil || command.Flag("conversation") == nil || command.Flag("tool") == nil {
		t.Fatalf("image continuation flags unavailable: %v", err)
	}
	if !strings.Contains(command.Long, "--conversation ID") {
		t.Fatal("continuation help missing")
	}
}

func TestChatGPTContinuationDoesNotSilentlyDropNewFiles(t *testing.T) {
	command := (&app{out: &bytes.Buffer{}, err: &bytes.Buffer{}}).newWorkflowAgentChatGPTAskCommand()
	command.SetContext(context.Background())
	for key, value := range map[string]string{"conversation": "example-id", "tool": "create-image", "file": "missing.png"} {
		if err := command.Flags().Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	err := command.RunE(command, []string{"draw"})
	if err == nil || !strings.Contains(err.Error(), "--conversation does not support new --file uploads") {
		t.Fatalf("expected pre-browser usage failure: %v", err)
	}
}
