package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/pankaj28843/cdp-cli/internal/browserflow"
	"github.com/pankaj28843/cdp-cli/internal/webagent/chatgpt"
)

func (a *app) newWorkflowAgentChatGPTReconcileCleanupCommand() *cobra.Command {
	var receiptPath, closePath, imagePath, outputPath string
	cmd := &cobra.Command{
		Use:   "reconcile-cleanup",
		Short: "Reconcile a completed ChatGPT ask after verified exact-tab closure",
		Long: "Reconcile a completed ChatGPT ask after verified exact-tab closure. " +
			"For an image ask, first export the original with conversations download-attachments --native-image --json " +
			"and save that output in an owner-only file. Then close the original ask tab with page close --wait-gone, " +
			"save its owner-only close receipt, and pass both receipts to this command.",
		Example: "  cdp --browser-mode headed workflow agent chatgpt reconcile-cleanup --receipt ask.json --close-receipt close.json --out reconciled.json --json\n" +
			"  cdp --browser-mode headed workflow agent chatgpt reconcile-cleanup --receipt ask.json --close-receipt close.json --image-receipt image.json --out reconciled.json --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContext(cmd)
			defer cancel()
			if a.browserModeName() != "headed" {
				return fmt.Errorf("select the original headed browser connection with --browser-mode headed")
			}
			store, err := a.stateStore()
			if err != nil {
				return err
			}
			journal, err := browserflow.NewFileJournal(store.Dir)
			if err != nil {
				return err
			}
			out, err := os.CreateTemp(filepath.Dir(outputPath), ".chatgpt-reconciled-*")
			if err != nil {
				return fmt.Errorf("prepare owner-only output file: %w", err)
			}
			defer os.Remove(out.Name())
			defer out.Close()

			client, err := a.daemonRuntimeClient(ctx)
			if err != nil {
				return err
			}
			data, err := chatgpt.ReconcileCleanup(ctx, client, journal, receiptPath, closePath, imagePath)
			if err != nil {
				return err
			}
			if _, err := out.Write(append(data, '\n')); err != nil {
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			if err := os.Link(out.Name(), outputPath); err != nil {
				return fmt.Errorf("publish reconciled receipt; retry with a new --out path: %w", err)
			}
			return a.render(ctx, "Reconciled ChatGPT cleanup receipt written to "+outputPath,
				map[string]any{"ok": true, "receipt_path": outputPath})
		},
	}
	cmd.Flags().StringVar(&receiptPath, "receipt", "", "Owner-only original ask JSON receipt")
	cmd.Flags().StringVar(&closePath, "close-receipt", "", "Owner-only page close JSON receipt for the exact target")
	cmd.Flags().StringVar(&imagePath, "image-receipt", "", "Owner-only native image export JSON, required for image asks")
	cmd.Flags().StringVar(&outputPath, "out", "", "New path for the owner-only reconciled ask receipt")
	for _, flag := range []string{"receipt", "close-receipt", "out"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}
