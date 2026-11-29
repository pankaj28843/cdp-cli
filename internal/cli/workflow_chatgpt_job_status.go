package cli

import (
	"errors"
	"fmt"

	"github.com/pankaj28843/cdp-cli/internal/browserflow"
	"github.com/pankaj28843/cdp-cli/internal/webagent"
	"github.com/spf13/cobra"
)

const chatgptJobStatusSchema = "chatgpt-job-status/v1"

type chatgptJobStatus struct {
	SchemaVersion  string                   `json:"schema_version"`
	RunID          string                   `json:"run_id"`
	Operation      string                   `json:"operation"`
	Phase          browserflow.Phase        `json:"phase"`
	Dispatch       browserflow.Dispatch     `json:"dispatch,omitempty"`
	ActionAttempts int                      `json:"action_attempt_count"`
	ConversationID string                   `json:"conversation_id,omitempty"`
	TargetID       string                   `json:"target_id,omitempty"`
	Cleanup        browserflow.CleanupState `json:"cleanup"`
	RetryAt        string                   `json:"retry_at,omitempty"`
	UpdatedAt      string                   `json:"updated_at"`
}

func (a *app) newWorkflowAgentChatGPTJobStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "job-status RUN_ID",
		Short:   "Inspect one ChatGPT job from its local journal",
		Long:    "Read the last persisted dispatch, conversation, and cleanup evidence for an exact run ID. This command uses only local state.",
		Example: "  cdp workflow agent chatgpt job-status RUN_ID --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			state, err := a.stateStore()
			if err != nil {
				return err
			}
			journal, err := browserflow.NewFileJournal(state.Dir)
			if err != nil {
				return err
			}
			if _, err := journal.Path(args[0]); err != nil {
				return commandError("chatgpt_invalid_run_id", "usage", "Supply the run ID from the ChatGPT job receipt.", ExitUsage, nil)
			}
			record, err := journal.Load(cmd.Context(), args[0])
			if errors.Is(err, browserflow.ErrRunNotFound) || err == nil && record.Provider != string(webagent.ProviderChatGPT) {
				return commandError("chatgpt_job_not_found", "usage", "No ChatGPT job was found for that run ID in this state directory.", ExitUsage, nil)
			}
			if err != nil {
				return commandError("chatgpt_job_status_unavailable", "internal", "The saved ChatGPT job could not be read.", ExitInternal, nil)
			}
			data := chatgptJobStatus{
				SchemaVersion: chatgptJobStatusSchema, RunID: record.RunID, Operation: record.Operation,
				Phase: record.Phase, Dispatch: record.Dispatch, ActionAttempts: record.ActionAttemptCount,
				ConversationID: record.ConversationID, TargetID: record.TargetID, Cleanup: record.Cleanup,
				RetryAt: record.RetryAt, UpdatedAt: record.UpdatedAt,
			}
			return a.render(cmd.Context(), fmt.Sprintf("ChatGPT job %s was last recorded as %s", data.RunID, data.Phase), data)
		},
	}
}
