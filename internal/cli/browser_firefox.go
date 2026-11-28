package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/daemon/firefox"
	"github.com/pankaj28843/cdp-cli/internal/processgroup"
	"github.com/spf13/cobra"
)

const internalFirefoxProofCommand = "--internal-firefox-extension-proof"

type firefoxWorkerResult struct {
	Result firefox.ExtensionProofResult `json:"result"`
	Error  string                       `json:"error,omitempty"`
}

func executeFirefoxProofWorker(ctx context.Context, input io.Reader, output io.Writer) int {
	var request firefox.ExtensionProofRequest
	if err := json.NewDecoder(io.LimitReader(input, 64<<10)).Decode(&request); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := firefox.ProveExtension(ctx, request)
	reply := firefoxWorkerResult{Result: result}
	if err != nil {
		reply.Error = err.Error()
	}
	if err := json.NewEncoder(output).Encode(reply); err != nil {
		return 1
	}
	return 0
}

func runFirefoxProofWorker(ctx context.Context, request firefox.ExtensionProofRequest) (firefoxWorkerResult, error) {
	var reply firefoxWorkerResult
	binary, err := os.Executable()
	if err != nil {
		return reply, err
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return reply, err
	}
	var output bytes.Buffer
	command, err := processgroup.StartWithOptions(binary, []string{internalFirefoxProofCommand}, processgroup.Options{
		Stdin: bytes.NewReader(raw), Stdout: &output,
	})
	if err != nil {
		return reply, err
	}
	wait := make(chan error, 1)
	go func() { wait <- command.Wait() }()
	select {
	case err = <-wait:
	case <-ctx.Done():
		_ = command.Process.Signal(os.Interrupt)
		grace := time.NewTimer(20 * time.Second)
		defer grace.Stop()
		select {
		case <-wait:
		case <-grace.C:
			processgroup.Terminate(command)
			<-wait
		}
		return reply, ctx.Err()
	}
	if err != nil {
		return reply, fmt.Errorf("Firefox proof daemon worker exited: %w", err)
	}
	if err := json.Unmarshal(output.Bytes(), &reply); err != nil {
		return reply, fmt.Errorf("decode Firefox proof daemon result: %w", err)
	}
	return reply, nil
}

func (a *app) newBrowserFirefoxExtensionProofCommand() *cobra.Command {
	var request firefox.ExtensionProofRequest
	cmd := &cobra.Command{
		Use:     "firefox-extension-proof",
		Short:   "Prove a Firefox add-on action in a temporary browser profile",
		Long:    "Install a temporary Firefox add-on, click its native toolbar action, and verify a page and console marker. The local daemon worker captures a PNG, removes the exact add-on, and ends the isolated Firefox session.",
		Example: "  cdp browser firefox-extension-proof --extension ./addon --url https://example.test --expect 'document.body.dataset.ready === \"yes\"' --console addon-ready --screenshot proof.png --timeout 1m --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContextWithDefault(cmd, time.Minute)
			defer cancel()
			reply, err := runFirefoxProofWorker(ctx, request)
			if err != nil {
				return err
			}
			if reply.Error != "" {
				return commandError("firefox_extension_proof_failed", "browser", reply.Error, ExitCheckFailed,
					[]string{"cdp browser firefox-extension-proof --help"})
			}
			return a.render(ctx, "Firefox extension action, console marker, screenshot, and uninstall verified.", reply.Result)
		},
	}
	cmd.Flags().StringVar(&request.Geckodriver, "geckodriver", "geckodriver", "Geckodriver executable")
	cmd.Flags().StringVar(&request.Firefox, "firefox", "", "Explicit Firefox executable")
	cmd.Flags().StringVar(&request.Extension, "extension", "", "Local temporary add-on directory or archive")
	cmd.Flags().StringVar(&request.URL, "url", "", "Page to open in the isolated Firefox profile")
	cmd.Flags().StringVar(&request.Expect, "expect", "", "Boolean page expression expected to become true after the native action")
	cmd.Flags().StringVar(&request.Console, "console", "", "Exact console marker emitted by the action in that page")
	cmd.Flags().StringVar(&request.Screenshot, "screenshot", "", "Owner-only PNG output path")
	for _, flag := range []string{"extension", "url", "expect", "console", "screenshot"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}
