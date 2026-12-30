package cli

import (
	"github.com/pankaj28843/cdp-cli/internal/webagent"
	"github.com/pankaj28843/cdp-cli/internal/webagent/chatgpt"
)

func chatgptOperatorRecovery(result *webagent.Result, human string) string {
	if result.Operation != webagent.OperationAsk && result.Operation != webagent.OperationConversationsContinue {
		return human
	}
	const pages = "cdp --browser-mode headed pages --json"
	const jobStatus = "cdp workflow agent chatgpt job-status RUN_ID --json"
	const guide = "cdp guide"
	const nativeImage = "cdp --browser-mode headed workflow agent chatgpt conversations download-attachments CONVERSATION_ID --native-image --output-dir NEW_PRIVATE_DIR --json"

	var guidance string
	var commands []string
	if result.Error == nil {
		data, ok := result.Data.(chatgpt.AskData)
		if ok && result.OK && result.Conversation != nil && result.Conversation.ID != "" {
			switch {
			case result.State == webagent.StateTerminal && data.OutputKind == "image":
				guidance = "The generated image is the answer. For one terminal image, use conversation.id in the native export command, verify the original, then follow the guide for exact-tab cleanup."
				commands = []string{nativeImage, guide}
			case result.State == webagent.StateIncomplete && (data.Tool == chatgpt.ToolCreateImage || data.Tool == chatgpt.ToolVisualize):
				guidance = "ChatGPT acknowledged the request. Preserve the exact tab and do not resend."
				commands = []string{jobStatus, guide}
				if _, readBlocked := data.Metadata["rendered_read_error"]; !readBlocked {
					guidance += " If you verify one terminal generated image on the matching turn, use conversation.id to export the original through the headed viewer."
					commands = []string{nativeImage, jobStatus, guide}
				}
			}
		}
	} else {
		switch result.Error.Code {
		case "chatgpt_browser_start_failed", "chatgpt_browser_unavailable":
			if result.Stage == webagent.StagePlanned && result.Evidence.Target == nil && result.Error.RetrySafe {
				guidance = "Check the existing signed-in headed connection. If reachable, follow the guide for an owned manual tab after checking that no earlier attempt is unresolved."
				commands = []string{pages, guide}
			}
		case "chatgpt_attachment_assignment_unknown", "chatgpt_attachment_observation_incomplete", "chatgpt_preparation_submission_unknown":
			guidance = "Preserve the exact tab and inspect it read-only. Zero workflow Send input does not establish that attachment or submission state is safe to repeat. Do not submit again, reattach files, or close the tab while the state is uncertain."
			commands = []string{jobStatus, pages, guide}
		default:
			if result.Action != nil && result.Action.Dispatch == webagent.DispatchUnknown && result.Cleanup.State == webagent.CleanupPending {
				guidance = "Read the exact job journal and preserve the tab for read-only reconciliation. Do not resend or reattach."
				commands = []string{jobStatus, pages, guide}
			}
		}
	}
	if guidance == "" {
		return human
	}
	if result.Error != nil {
		failure := *result.Error
		failure.Message += " " + guidance
		result.Error = &failure
	}
	result.NextCommands = append(result.NextCommands, commands...)
	if len(commands) > 0 {
		guidance += "\n" + commands[0]
	}
	return human + "\n" + guidance
}
