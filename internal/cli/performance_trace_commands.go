package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/daemon"
	"github.com/spf13/cobra"
)

func (a *app) newPerfTraceCommand() *cobra.Command {
	var ttl time.Duration
	var out, redact string
	var maxBytes int
	trace := &cobra.Command{Use: "trace", Short: "Record a browser-wide Chrome performance trace across commands"}
	start := &cobra.Command{
		Use: "start", Args: cobra.NoArgs,
		Short:   "Start a browser-wide recording and return its trace ID",
		Example: "  cdp perf trace start --expires-in 2m --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if ttl < time.Second || ttl > 30*time.Minute {
				return commandError("usage", "usage", "--expires-in must be between 1 second and 30 minutes", ExitUsage, nil)
			}
			ctx, cancel := a.commandContextWithDefault(cmd, 10*time.Second)
			defer cancel()
			client, err := a.daemonRuntimeClient(ctx)
			if err != nil {
				return err
			}
			var result struct {
				ID string `json:"trace_id"`
			}
			if err := client.Call(ctx, daemon.RPCMethodStartPerformanceTrace, map[string]any{"ttl_ms": ttl.Milliseconds(), "trace": performanceTraceParams()}, &result); err != nil {
				return err
			}
			return a.render(ctx, result.ID, map[string]any{"ok": true, "trace_id": result.ID, "expires_in_ms": ttl.Milliseconds()})
		},
	}
	start.Flags().DurationVar(&ttl, "expires-in", 2*time.Minute, "discard the recording after this duration")
	stop := &cobra.Command{
		Use: "stop <trace-id>", Args: cobra.ExactArgs(1),
		Short:   "Stop a recording and save its trace locally",
		Example: "  cdp perf trace stop <trace-id> --out trace.json --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			redact = strings.ToLower(strings.TrimSpace(redact))
			if strings.TrimSpace(out) == "" || maxBytes <= 0 || maxBytes > 64*1024*1024 || (redact != "safe" && redact != "headers" && redact != "none") {
				return commandError("usage", "usage", "specify --out, --max-bytes between 1 and 67108864, and --redact safe, headers, or none", ExitUsage, nil)
			}
			ctx, cancel := a.commandContextWithDefault(cmd, 30*time.Second)
			defer cancel()
			client, err := a.daemonRuntimeClient(ctx)
			if err != nil {
				return err
			}
			id := args[0]
			if err := client.CallSession(ctx, id, daemon.RPCMethodStopPerformanceTrace, nil, nil); err != nil {
				return err
			}
			defer func() {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cleanupCancel()
				_ = client.CallSession(cleanupCtx, id, daemon.RPCMethodReleasePerformanceTrace, nil, nil)
			}()
			handle, err := waitForTraceStream(ctx, func(ctx context.Context) (cdp.Event, error) {
				return client.ReadSessionEvent(ctx, id)
			}, id)
			if err != nil {
				return err
			}
			result, err := writePerformanceTrace(ctx, client, id, handle, out, redact, maxBytes)
			if err != nil {
				return err
			}
			return a.render(ctx, fmt.Sprintf("trace\t%s", result.Artifact["path"]), map[string]any{"ok": true, "trace_id": id, "trace": result})
		},
	}
	stop.Flags().StringVar(&out, "out", "", "destination for the trace JSON artifact")
	stop.Flags().StringVar(&redact, "redact", "safe", "artifact redaction: safe, headers, or none")
	stop.Flags().IntVar(&maxBytes, "max-bytes", 16*1024*1024, "maximum trace bytes to read (up to 64 MiB)")
	trace.AddCommand(start, stop)
	return trace
}
