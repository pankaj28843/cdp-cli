package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) newEvalCommand() *cobra.Command {
	var targetID string
	var urlContains string
	var titleContains string
	var targetIndex int
	var awaitPromise, stdin, isolated bool
	var retryOpts commandRetryOptions
	cmd := &cobra.Command{
		Use:     "eval [expression]",
		Example: "  cdp eval 'document.title' --json\n  printf 'document.title' | cdp eval --stdin --isolated --target <id> --json",
		Short:   "Evaluate JavaScript in a page target",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
				return err
			}
			expression, err := evalInput(args, stdin, cmd.InOrStdin())
			if err != nil {
				return err
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()

			result, retryReport, err := runCommandWithRetry(ctx, retryOpts, func(attemptCtx context.Context) (commandRetryResult, error) {
				session, target, err := a.attachPageSessionWithIndex(attemptCtx, targetID, urlContains, titleContains, targetIndex)
				if err != nil {
					if target.TargetID != "" {
						return commandRetryResult{Target: &target}, err
					}
					return commandRetryResult{}, err
				}
				defer session.Close(attemptCtx)

				contextID := 0
				if isolated {
					var frames frameTreeResponse
					if err := execSessionJSON(attemptCtx, session, "Page.getFrameTree", map[string]any{}, &frames); err != nil {
						return commandRetryResult{Target: &target}, targetStageError(attemptCtx, target.TargetID, "frame_tree", "evaluate", err, nil)
					}
					if frames.FrameTree == nil || frames.FrameTree.Frame == nil || frames.FrameTree.Frame.ID == "" {
						return commandRetryResult{Target: &target}, targetNotFound("missing main frame")
					}
					contextID, err = createIsolatedWorld(attemptCtx, session, frames.FrameTree.Frame.ID)
					if err != nil {
						return commandRetryResult{Target: &target}, targetStageError(attemptCtx, target.TargetID, "execution_context", "evaluate", err, nil)
					}
				}
				result, err := session.EvaluateInContext(attemptCtx, expression, awaitPromise, contextID)
				if err != nil {
					return commandRetryResult{Target: &target}, targetStageError(attemptCtx, target.TargetID, "execution_context", "evaluate", err,
						[]string{"cdp eval 'document.title' --timeout 15s --json", "cdp pages --json"})
				}
				if result.Exception != nil {
					return commandRetryResult{Target: &target}, commandError(
						"javascript_exception",
						"runtime",
						fmt.Sprintf("javascript exception: %s", result.Exception.Text),
						ExitCheckFailed,
						[]string{"cdp eval 'document.title' --json", "cdp pages --json"},
					)
				}
				human := string(result.Object.Value)
				if human == "" {
					human = result.Object.Description
				}
				data := map[string]any{
					"ok":     true,
					"target": pageRow(target),
					"result": result.Object,
				}
				if targetIndex > 0 {
					data["target_index"] = targetIndex
				}
				return commandRetryResult{
					Human:  human,
					Target: &target,
					Data:   data,
				}, nil
			})
			if err != nil {
				return err
			}
			attachCommandRetryReport(result.Data, retryReport)
			return a.render(ctx, result.Human, result.Data)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().BoolVar(&awaitPromise, "await-promise", true, "wait for promise results before returning")
	cmd.Flags().BoolVar(&stdin, "stdin", false, "read one expression from stdin (up to 1 MiB) instead of argv")
	cmd.Flags().BoolVar(&isolated, "isolated", false, "evaluate in an isolated main-frame world sharing the page DOM")
	addCommandRetryFlags(cmd, &retryOpts)
	return cmd
}

func evalInput(args []string, stdin bool, reader io.Reader) (string, error) {
	if !stdin && len(args) == 1 {
		return args[0], nil
	}
	if !stdin || len(args) != 0 {
		return "", commandError("usage", "usage", "provide one expression or --stdin", ExitUsage, []string{"cdp eval --help"})
	}
	const maxBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil || len(data) > maxBytes || strings.TrimSpace(string(data)) == "" {
		return "", commandError("invalid_expression", "usage", "expected a nonempty expression up to 1 MiB on stdin", ExitUsage, nil)
	}
	return string(data), nil
}
