package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/availability"
	"github.com/pankaj28843/cdp-cli/internal/browser"
	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/processgroup"
	"nhooyr.io/websocket"
)

const RuntimeFileName = "daemon.json"
const RuntimeSocketFileName = "daemon.sock"
const RuntimeLogFileName = "daemon.log"

const (
	RPCMethodIgnoreContextRead     = "Daemon.ignoreContextRead"
	RPCMethodContextOrigins        = "Daemon.contextOrigins"
	RPCMethodDrainEvents           = "Daemon.drainEvents"
	RPCMethodReadEvent             = "Daemon.readEvent"
	RPCMethodDrainSessionEvents    = "Daemon.drainSessionEvents"
	RPCMethodReadSessionEvent      = "Daemon.readSessionEvent"
	RPCMethodFetchProtocol         = "Daemon.fetchProtocol"
	RPCMethodBeginInvocationLease  = "Daemon.beginInvocationLease"
	RPCMethodRenewInvocationLease  = "Daemon.renewInvocationLease"
	RPCMethodEndInvocationLease    = "Daemon.endInvocationLease"
	RPCMethodMarkTargetDisposable  = "Daemon.markTargetDisposable"
	RPCMethodMarkTargetPersistent  = "Daemon.markTargetPersistent"
	RPCMethodEnableWindowMarker    = "Daemon.enableWindowMarker"
	RPCMethodDisableWindowMarker   = "Daemon.disableWindowMarker"
	RPCMethodExportWebAuthnContext = "Daemon.exportWebAuthnContext"
	RPCMethodCreateWebAuthnContext = "Daemon.createWebAuthnContext"
	RPCMethodWindowMarkerStatus    = "Daemon.windowMarkerStatus"
)

const rpcResponseWriteTimeout = 5 * time.Second

type Runtime struct {
	PID                    int                    `json:"pid"`
	StartedAt              string                 `json:"started_at"`
	BrowserMode            string                 `json:"browser_mode,omitempty"`
	ConnectionMode         string                 `json:"connection_mode"`
	ReconnectInterval      string                 `json:"reconnect_interval,omitempty"`
	SocketPath             string                 `json:"socket_path,omitempty"`
	LogPath                string                 `json:"log_path,omitempty"`
	Endpoint               string                 `json:"-"`
	ProcessStartTime       string                 `json:"-"`
	UserDataDir            string                 `json:"user_data_dir,omitempty"`
	ManagedBrowser         *browser.ManagedStatus `json:"managed_browser,omitempty"`
	ManagedProfilePath     string                 `json:"managed_profile_path,omitempty"`
	ProfileSeedStrategy    string                 `json:"profile_seed_strategy,omitempty"`
	ChromePID              int                    `json:"chrome_pid,omitempty"`
	ChromePort             string                 `json:"chrome_port,omitempty"`
	ChromeProcessStartTime string                 `json:"-"`
}

type KeepAliveMetadata struct {
	UserDataDir            string
	ManagedBrowser         *browser.ManagedStatus
	ManagedProfilePath     string
	ProfileSeedStrategy    string
	ChromePID              int
	ChromePort             string
	ChromeProcessStartTime string
}

type runtimeFile struct {
	PID                    int                    `json:"pid"`
	StartedAt              string                 `json:"started_at"`
	BrowserMode            string                 `json:"browser_mode,omitempty"`
	ConnectionMode         string                 `json:"connection_mode"`
	ReconnectInterval      string                 `json:"reconnect_interval,omitempty"`
	SocketPath             string                 `json:"socket_path,omitempty"`
	LogPath                string                 `json:"log_path,omitempty"`
	Endpoint               string                 `json:"endpoint,omitempty"`
	ProcessStartTime       string                 `json:"process_start_time,omitempty"`
	UserDataDir            string                 `json:"user_data_dir,omitempty"`
	ManagedBrowser         *browser.ManagedStatus `json:"managed_browser,omitempty"`
	ManagedProfilePath     string                 `json:"managed_profile_path,omitempty"`
	ProfileSeedStrategy    string                 `json:"profile_seed_strategy,omitempty"`
	ChromePID              int                    `json:"chrome_pid,omitempty"`
	ChromePort             string                 `json:"chrome_port,omitempty"`
	ChromeProcessStartTime string                 `json:"chrome_process_start_time,omitempty"`
}

type LogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Event   string `json:"event"`
	Message string `json:"message,omitempty"`
	PID     int    `json:"pid,omitempty"`
}

type RPCRequest struct {
	Method        string          `json:"method"`
	SessionID     string          `json:"session_id,omitempty"`
	OwnerID       string          `json:"owner_id,omitempty"`
	Params        json.RawMessage `json:"params,omitempty"`
	TimeoutMillis int64           `json:"timeout_ms,omitempty"`
}

type RPCResponse struct {
	OK            bool            `json:"ok"`
	Result        json.RawMessage `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
	ErrorEnvelope *RPCError       `json:"error_envelope,omitempty"`
}

type RPCError struct {
	Code            string `json:"code,omitempty"`
	Class           string `json:"class,omitempty"`
	Message         string `json:"message"`
	ProtocolCode    *int   `json:"protocol_code,omitempty"`
	ProtocolMethod  string `json:"protocol_method,omitempty"`
	ProtocolMessage string `json:"protocol_message,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return "daemon rpc call failed"
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	if strings.TrimSpace(e.Code) != "" {
		return e.Code
	}
	if strings.TrimSpace(e.Class) != "" {
		return e.Class
	}
	return "daemon rpc call failed"
}

type RuntimeClient struct {
	Runtime       Runtime
	LeaseID       string
	observeMethod func(string)
}

// WithMethodObserver returns a client that reports each attempted CDP method.
func (c RuntimeClient) WithMethodObserver(observe func(string)) RuntimeClient {
	c.observeMethod = observe
	return c
}

const (
	RuntimeProcessStateRunning             = "running"
	RuntimeProcessStateNotRunning          = "process_not_running"
	RuntimeProcessStateCanceled            = "process_check_canceled"
	RuntimeProcessStateIdentityMismatch    = "process_identity_mismatch"
	RuntimeProcessStateIdentityUnavailable = "process_identity_unavailable"
)

const runtimeProcessIdentityTimeout = time.Second

// RuntimeProcessCheck is the privacy-safe result of checking a persisted
// daemon runtime. The process-start token itself never leaves the private
// runtime file or this package's ownership checks.
type RuntimeProcessCheck struct {
	Running bool
	State   string
}

var runtimeProcessStartTime = processgroup.ProcessStartTime
var runtimeProcessRunning = ProcessRunningContext
var runtimeProcessInterrupt = func(process *os.Process) error { return process.Signal(os.Interrupt) }
var runtimeRemoveFile = removeRuntimeFile

func removeRuntimeFile(ctx context.Context, path string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Remove(path)
}

// IsInvocationLeaseUnsupported reports the compatibility error returned by a
// daemon created before invocation leases were added. A newer client can still
// make a bounded browser call through that daemon, but it cannot attribute or
// clean up targets through the lease protocol until the daemon is refreshed.
func IsInvocationLeaseUnsupported(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, strings.ToLower(RPCMethodBeginInvocationLease)) &&
		(strings.Contains(message, "-32601") || strings.Contains(message, "not found"))
}

// IsInvocationLeaseNotFound reports that a daemon has already reclaimed the
// invocation lease used by a client. Callers may use this to distinguish an
// ownership-lifecycle race from a browser or transport failure.
func IsInvocationLeaseNotFound(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "lease ") && strings.Contains(message, " was not found")
}

type holdOptions struct {
	trace                 *performanceTrace
	contextOrigins        *contextOrigins
	webAuthn              *webAuthnContexts
	checkDesktop          func(context.Context) availability.Result
	fetchProtocolFallback func(context.Context) (cdp.Protocol, error)
}

func defaultHoldOptions() holdOptions {
	return holdOptions{fetchProtocolFallback: cdp.FetchOfficialProtocol}
}

func RuntimePath(stateDir string) string {
	return RuntimePathForMode(stateDir, "headed")
}

func RuntimeSocketPath(stateDir string) string {
	return RuntimeSocketPathForMode(stateDir, "headed")
}

func RuntimeLogPath(stateDir string) string {
	return RuntimeLogPathForMode(stateDir, "headed")
}

func RuntimePathForMode(stateDir, browserMode string) string {
	if runtimeModeName(browserMode) == "headless" {
		return filepath.Join(stateDir, "headless", RuntimeFileName)
	}
	return filepath.Join(stateDir, RuntimeFileName)
}

func RuntimeSocketPathForMode(stateDir, browserMode string) string {
	if runtimeModeName(browserMode) == "headless" {
		return filepath.Join(stateDir, "headless", RuntimeSocketFileName)
	}
	return filepath.Join(stateDir, RuntimeSocketFileName)
}

func RuntimeLogPathForMode(stateDir, browserMode string) string {
	if runtimeModeName(browserMode) == "headless" {
		return filepath.Join(stateDir, "headless", RuntimeLogFileName)
	}
	return filepath.Join(stateDir, RuntimeLogFileName)
}

func runtimeModeName(browserMode string) string {
	if strings.EqualFold(strings.TrimSpace(browserMode), "headless") {
		return "headless"
	}
	return "headed"
}

func LoadRuntime(ctx context.Context, stateDir string) (Runtime, bool, error) {
	return LoadRuntimeForMode(ctx, stateDir, "headed")
}

func LoadRuntimeForMode(ctx context.Context, stateDir, browserMode string) (Runtime, bool, error) {
	select {
	case <-ctx.Done():
		return Runtime{}, false, ctx.Err()
	default:
	}

	b, err := os.ReadFile(RuntimePathForMode(stateDir, browserMode))
	if err != nil {
		if os.IsNotExist(err) {
			return Runtime{}, false, nil
		}
		return Runtime{}, false, fmt.Errorf("read daemon runtime state: %w", err)
	}
	var file runtimeFile
	if err := json.Unmarshal(b, &file); err != nil {
		return Runtime{}, false, fmt.Errorf("parse daemon runtime state: %w", err)
	}
	return runtimeFromFile(file), true, nil
}

func SaveRuntime(ctx context.Context, stateDir string, runtime Runtime) error {
	return SaveRuntimeForMode(ctx, stateDir, "headed", runtime)
}

func SaveRuntimeForMode(ctx context.Context, stateDir, browserMode string, runtime Runtime) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	runtimePath := RuntimePathForMode(stateDir, browserMode)
	if err := os.MkdirAll(filepath.Dir(runtimePath), 0o700); err != nil {
		return fmt.Errorf("create daemon state directory: %w", err)
	}
	if strings.TrimSpace(runtime.BrowserMode) == "" {
		runtime.BrowserMode = runtimeModeName(browserMode)
	}
	b, err := json.MarshalIndent(runtimeFileFromRuntime(runtime), "", "  ")
	if err != nil {
		return fmt.Errorf("marshal daemon runtime state: %w", err)
	}
	b = append(b, '\n')
	if err := writeFileAtomic(runtimePath, b, 0o600); err != nil {
		return fmt.Errorf("write daemon runtime state: %w", err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func runtimeFromFile(file runtimeFile) Runtime {
	return Runtime{
		PID:                    file.PID,
		StartedAt:              file.StartedAt,
		BrowserMode:            file.BrowserMode,
		ConnectionMode:         file.ConnectionMode,
		ReconnectInterval:      file.ReconnectInterval,
		SocketPath:             file.SocketPath,
		LogPath:                file.LogPath,
		Endpoint:               file.Endpoint,
		ProcessStartTime:       file.ProcessStartTime,
		UserDataDir:            file.UserDataDir,
		ManagedBrowser:         file.ManagedBrowser,
		ManagedProfilePath:     file.ManagedProfilePath,
		ProfileSeedStrategy:    file.ProfileSeedStrategy,
		ChromePID:              file.ChromePID,
		ChromePort:             file.ChromePort,
		ChromeProcessStartTime: file.ChromeProcessStartTime,
	}
}

func runtimeFileFromRuntime(runtime Runtime) runtimeFile {
	return runtimeFile{
		PID:                    runtime.PID,
		StartedAt:              runtime.StartedAt,
		BrowserMode:            runtime.BrowserMode,
		ConnectionMode:         runtime.ConnectionMode,
		ReconnectInterval:      runtime.ReconnectInterval,
		SocketPath:             runtime.SocketPath,
		LogPath:                runtime.LogPath,
		Endpoint:               runtime.Endpoint,
		ProcessStartTime:       runtime.ProcessStartTime,
		UserDataDir:            runtime.UserDataDir,
		ManagedBrowser:         runtime.ManagedBrowser,
		ManagedProfilePath:     runtime.ManagedProfilePath,
		ProfileSeedStrategy:    runtime.ProfileSeedStrategy,
		ChromePID:              runtime.ChromePID,
		ChromePort:             runtime.ChromePort,
		ChromeProcessStartTime: runtime.ChromeProcessStartTime,
	}
}

func ClearRuntime(ctx context.Context, stateDir string, pid int) error {
	return ClearRuntimeForMode(ctx, stateDir, "headed", pid)
}

func ClearRuntimeForMode(ctx context.Context, stateDir, browserMode string, pid int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runtime, ok, err := LoadRuntimeForMode(ctx, stateDir, browserMode)
	if err != nil || !ok {
		return err
	}
	if pid > 0 && runtime.PID != pid {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := runtimeRemoveFile(ctx, RuntimePathForMode(stateDir, browserMode)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove daemon runtime state: %w", err)
	}
	return nil
}

func RuntimeRunning(runtime Runtime) bool {
	return ProcessRunning(runtime.PID)
}

func ProcessRunning(pid int) bool {
	running, _ := ProcessRunningContext(context.Background(), pid)
	return running
}

// ProcessRunningContext performs the historical PID liveness check under the
// caller's context. It returns context cancellation separately from ordinary
// not-running evidence so read-only health callers cannot publish a result
// after their observation window has ended.
func ProcessRunningContext(ctx context.Context, pid int) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if pid <= 0 {
		return false, nil
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false, nil
	}
	if err := process.Signal(syscall.Signal(0)); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

// CheckRuntimeProcess verifies that the recorded daemon PID is live and, when
// a strong private process-start identity exists, that the same OS process
// still owns it. Legacy runtime records without an opaque identity remain
// compatible and use the historical PID-only check.
func CheckRuntimeProcess(ctx context.Context, runtime Runtime) RuntimeProcessCheck {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
	}
	running, livenessErr := runtimeProcessRunning(ctx, runtime.PID)
	if livenessErr != nil {
		if ctx.Err() != nil || errors.Is(livenessErr, context.Canceled) || errors.Is(livenessErr, context.DeadlineExceeded) {
			return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
		}
		return RuntimeProcessCheck{State: RuntimeProcessStateNotRunning}
	}
	if err := ctx.Err(); err != nil {
		return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
	}
	if !running {
		return RuntimeProcessCheck{State: RuntimeProcessStateNotRunning}
	}
	if !processgroup.IsStrongProcessStartIdentity(runtime.ProcessStartTime) {
		if err := ctx.Err(); err != nil {
			return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
		}
		return RuntimeProcessCheck{Running: true, State: RuntimeProcessStateRunning}
	}
	identityCtx, cancel := context.WithTimeout(ctx, runtimeProcessIdentityTimeout)
	actual, err := runtimeProcessStartTime(identityCtx, runtime.PID)
	cancel()
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
		}
		running, livenessErr = runtimeProcessRunning(ctx, runtime.PID)
		if livenessErr != nil {
			if ctx.Err() != nil || errors.Is(livenessErr, context.Canceled) || errors.Is(livenessErr, context.DeadlineExceeded) {
				return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
			}
			return RuntimeProcessCheck{State: RuntimeProcessStateNotRunning}
		}
		if !running {
			return RuntimeProcessCheck{State: RuntimeProcessStateNotRunning}
		}
		return RuntimeProcessCheck{State: RuntimeProcessStateIdentityUnavailable}
	}
	if err := ctx.Err(); err != nil {
		return RuntimeProcessCheck{State: RuntimeProcessStateCanceled}
	}
	if strings.TrimSpace(actual) != strings.TrimSpace(runtime.ProcessStartTime) {
		return RuntimeProcessCheck{State: RuntimeProcessStateIdentityMismatch}
	}
	return RuntimeProcessCheck{Running: true, State: RuntimeProcessStateRunning}
}

func runtimeProcessCheckError(ctx context.Context, action string, check RuntimeProcessCheck) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch check.State {
	case RuntimeProcessStateCanceled:
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("%s: daemon process check canceled", action)
	case RuntimeProcessStateIdentityMismatch:
		return fmt.Errorf("%s: daemon process identity mismatch", action)
	case RuntimeProcessStateIdentityUnavailable:
		return fmt.Errorf("%s: daemon process identity unavailable", action)
	default:
		return fmt.Errorf("%s: daemon process is not running", action)
	}
}

func clearRuntimeForModeIfCurrent(ctx context.Context, stateDir, browserMode string, expected Runtime) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	current, ok, err := LoadRuntimeForMode(ctx, stateDir, browserMode)
	if err != nil || !ok {
		return false, err
	}
	if current.PID != expected.PID || current.ProcessStartTime != expected.ProcessStartTime {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := runtimeRemoveFile(ctx, RuntimePathForMode(stateDir, browserMode)); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("remove daemon runtime state: %w", err)
	}
	return true, nil
}

func StartKeepAlive(ctx context.Context, executable, stateDir, endpoint, connectionMode, userDataDir string, reconnect time.Duration) (Runtime, bool, error) {
	return StartKeepAliveForMode(ctx, executable, stateDir, "headed", endpoint, connectionMode, userDataDir, reconnect)
}

func StartKeepAliveForMode(ctx context.Context, executable, stateDir, browserMode, endpoint, connectionMode, userDataDir string, reconnect time.Duration) (Runtime, bool, error) {
	return StartKeepAliveForModeWithMetadata(ctx, executable, stateDir, browserMode, endpoint, connectionMode, KeepAliveMetadata{UserDataDir: userDataDir}, reconnect)
}

func StartKeepAliveForModeWithMetadata(ctx context.Context, executable, stateDir, browserMode, endpoint, connectionMode string, metadata KeepAliveMetadata, reconnect time.Duration) (Runtime, bool, error) {
	if runtime, ok, err := LoadRuntimeForMode(ctx, stateDir, browserMode); err != nil {
		return Runtime{}, false, err
	} else if ok {
		processCheck := CheckRuntimeProcess(ctx, runtime)
		if processCheck.State == RuntimeProcessStateIdentityUnavailable {
			return Runtime{}, true, runtimeProcessCheckError(ctx, "verify existing daemon keepalive identity", processCheck)
		}
		if processCheck.State != RuntimeProcessStateNotRunning {
			if processCheck.Running && runtimeMatchesKeepAliveRequest(runtime, browserMode, endpoint, connectionMode, metadata, reconnect) {
				if RuntimeSocketReady(ctx, runtime) {
					return runtime, true, nil
				}
				if ready, waitErr := waitForRuntimeSocket(ctx, runtime); waitErr == nil {
					return ready, true, nil
				} else {
					return Runtime{}, true, fmt.Errorf("existing daemon keepalive did not become ready: %w", waitErr)
				}
			}
			if _, stopped, stopErr := StopRuntimeForMode(ctx, stateDir, browserMode); stopErr != nil {
				return Runtime{}, true, fmt.Errorf("stop mismatched daemon keepalive: %w", stopErr)
			} else if !stopped {
				current, currentOK, loadErr := LoadRuntimeForMode(ctx, stateDir, browserMode)
				if loadErr != nil {
					return Runtime{}, true, fmt.Errorf("check mismatched daemon keepalive state: %w", loadErr)
				}
				if currentOK {
					return Runtime{}, true, fmt.Errorf("mismatched daemon keepalive did not stop (pid %d remains recorded)", current.PID)
				}
			}
		}
	}

	socketPath := RuntimeSocketPathForMode(stateDir, browserMode)
	managedBrowser := ""
	if metadata.ManagedBrowser != nil {
		if b, err := json.Marshal(metadata.ManagedBrowser); err == nil {
			managedBrowser = string(b)
		}
	}
	env := append(os.Environ(),
		"CDP_DAEMON_HOLD_ENDPOINT="+endpoint,
		"CDP_DAEMON_STATE_DIR="+stateDir,
		"CDP_DAEMON_CONNECTION_MODE="+connectionMode,
		"CDP_DAEMON_RECONNECT="+reconnect.String(),
		"CDP_DAEMON_SOCKET="+socketPath,
		"CDP_DAEMON_BROWSER_MODE="+runtimeModeName(browserMode),
		"CDP_DAEMON_USER_DATA_DIR="+metadata.UserDataDir,
		"CDP_DAEMON_MANAGED_BROWSER="+managedBrowser,
		"CDP_DAEMON_MANAGED_PROFILE_PATH="+metadata.ManagedProfilePath,
		"CDP_DAEMON_PROFILE_SEED_STRATEGY="+metadata.ProfileSeedStrategy,
		"CDP_DAEMON_CHROME_PID="+strconv.Itoa(metadata.ChromePID),
		"CDP_DAEMON_CHROME_PORT="+metadata.ChromePort,
		"CDP_DAEMON_CHROME_PROCESS_START_TIME="+metadata.ChromeProcessStartTime,
	)
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return Runtime{}, false, fmt.Errorf("open null device: %w", err)
	}
	defer devNull.Close()
	cmd, err := processgroup.StartWithOptions(executable, []string{"daemon", "hold"}, processgroup.Options{
		Env:        env,
		Stdin:      devNull,
		Stdout:     devNull,
		Stderr:     devNull,
		NewSession: true,
	})
	if err != nil {
		return Runtime{}, false, fmt.Errorf("start daemon keepalive process: %w", err)
	}
	pid := cmd.Process.Pid

	runtime, err := waitForRuntimeForMode(ctx, stateDir, browserMode, pid)
	if err != nil {
		terminateDaemonKeepAliveLaunch(cmd)
		_ = ClearRuntimeForMode(context.Background(), stateDir, browserMode, pid)
		return Runtime{}, false, err
	}
	processgroup.Detach(cmd)
	return runtime, false, nil
}

func terminateDaemonKeepAliveLaunch(command *exec.Cmd) {
	processgroup.Terminate(command)
	_ = command.Wait()
}

func waitForRuntimeSocket(ctx context.Context, runtime Runtime) (Runtime, error) {
	for {
		processCheck := CheckRuntimeProcess(ctx, runtime)
		if processCheck.State == RuntimeProcessStateNotRunning {
			return Runtime{}, fmt.Errorf("daemon keepalive process exited")
		}
		if !processCheck.Running {
			return Runtime{}, runtimeProcessCheckError(ctx, "verify daemon keepalive identity", processCheck)
		}
		if RuntimeSocketReady(ctx, runtime) {
			return runtime, nil
		}
		select {
		case <-ctx.Done():
			return Runtime{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func runtimeMatchesKeepAliveRequest(runtime Runtime, browserMode, endpoint, connectionMode string, metadata KeepAliveMetadata, reconnect time.Duration) bool {
	if runtimeModeName(runtime.BrowserMode) != runtimeModeName(browserMode) {
		return false
	}
	if strings.TrimSpace(runtime.ConnectionMode) != strings.TrimSpace(connectionMode) {
		return false
	}
	if strings.TrimSpace(endpoint) != "" && strings.TrimSpace(runtime.Endpoint) != strings.TrimSpace(endpoint) {
		return false
	}
	if reconnect > 0 && runtime.ReconnectInterval != durationString(reconnect) {
		return false
	}
	if strings.TrimSpace(metadata.UserDataDir) != "" && runtime.UserDataDir != metadata.UserDataDir {
		return false
	}
	if strings.TrimSpace(metadata.ManagedProfilePath) != "" && runtime.ManagedProfilePath != metadata.ManagedProfilePath {
		return false
	}
	if strings.TrimSpace(metadata.ProfileSeedStrategy) != "" && runtime.ProfileSeedStrategy != metadata.ProfileSeedStrategy {
		return false
	}
	if metadata.ChromePID > 0 && runtime.ChromePID != metadata.ChromePID {
		return false
	}
	if strings.TrimSpace(metadata.ChromePort) != "" && runtime.ChromePort != metadata.ChromePort {
		return false
	}
	if strings.TrimSpace(metadata.ChromeProcessStartTime) != "" && runtime.ChromeProcessStartTime != metadata.ChromeProcessStartTime {
		return false
	}
	if metadata.ManagedBrowser != nil {
		if runtime.ManagedBrowser == nil {
			return false
		}
		if strings.TrimSpace(metadata.ManagedBrowser.DebuggingPort) != "" && runtime.ManagedBrowser.DebuggingPort != metadata.ManagedBrowser.DebuggingPort {
			return false
		}
		if strings.TrimSpace(metadata.ManagedBrowser.ProfileSeedStrategy) != "" && runtime.ManagedBrowser.ProfileSeedStrategy != metadata.ManagedBrowser.ProfileSeedStrategy {
			return false
		}
	}
	return true
}

func StopRuntime(ctx context.Context, stateDir string) (Runtime, bool, error) {
	return StopRuntimeForMode(ctx, stateDir, "headed")
}

func StopRuntimeForMode(ctx context.Context, stateDir, browserMode string) (Runtime, bool, error) {
	runtime, ok, err := LoadRuntimeForMode(ctx, stateDir, browserMode)
	if err != nil || !ok {
		return Runtime{}, false, err
	}
	processCheck := CheckRuntimeProcess(ctx, runtime)
	if processCheck.State == RuntimeProcessStateNotRunning {
		return runtime, false, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
	}
	if processCheck.State == RuntimeProcessStateIdentityMismatch {
		cleared, clearErr := clearRuntimeForModeIfCurrent(ctx, stateDir, browserMode, runtime)
		if clearErr != nil {
			return runtime, false, clearErr
		}
		if cleared {
			if removeErr := removeRuntimeSocket(ctx, runtime.SocketPath); removeErr != nil {
				return runtime, false, removeErr
			}
		}
		return runtime, false, nil
	}
	if !processCheck.Running {
		return runtime, false, runtimeProcessCheckError(ctx, "verify daemon process identity", processCheck)
	}
	processCheck = CheckRuntimeProcess(ctx, runtime)
	if processCheck.State == RuntimeProcessStateNotRunning {
		return runtime, false, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
	}
	if processCheck.State == RuntimeProcessStateIdentityMismatch {
		cleared, clearErr := clearRuntimeForModeIfCurrent(ctx, stateDir, browserMode, runtime)
		if clearErr != nil {
			return runtime, false, clearErr
		}
		if cleared {
			if removeErr := removeRuntimeSocket(ctx, runtime.SocketPath); removeErr != nil {
				return runtime, false, removeErr
			}
		}
		return runtime, false, nil
	}
	if !processCheck.Running && processCheck.State != RuntimeProcessStateNotRunning {
		return runtime, false, runtimeProcessCheckError(ctx, "verify daemon process identity before signaling", processCheck)
	}
	if err := ctx.Err(); err != nil {
		return runtime, false, err
	}
	process, err := os.FindProcess(runtime.PID)
	if err != nil {
		return runtime, false, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
	}
	if err := ctx.Err(); err != nil {
		return runtime, false, err
	}
	if err := runtimeProcessInterrupt(process); err != nil {
		processCheck = CheckRuntimeProcess(ctx, runtime)
		if processCheck.State == RuntimeProcessStateNotRunning || processCheck.State == RuntimeProcessStateIdentityMismatch {
			return runtime, true, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
		}
		if !processCheck.Running {
			return runtime, false, runtimeProcessCheckError(ctx, "verify daemon process identity before escalation", processCheck)
		}
		if killErr := processgroup.TerminatePID(runtime.PID); killErr != nil {
			return runtime, true, fmt.Errorf("stop daemon process: interrupt: %v; kill process group: %w", err, killErr)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		processCheck = CheckRuntimeProcess(ctx, runtime)
		if processCheck.State == RuntimeProcessStateNotRunning || processCheck.State == RuntimeProcessStateIdentityMismatch {
			return runtime, true, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
		}
		if !processCheck.Running {
			return runtime, false, runtimeProcessCheckError(ctx, "verify daemon process identity while stopping", processCheck)
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			return runtime, false, ctx.Err()
		case <-timer.C:
		}
	}
	processCheck = CheckRuntimeProcess(ctx, runtime)
	if processCheck.State == RuntimeProcessStateNotRunning || processCheck.State == RuntimeProcessStateIdentityMismatch {
		return runtime, true, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
	}
	if !processCheck.Running {
		return runtime, false, runtimeProcessCheckError(ctx, "verify daemon process identity before escalation", processCheck)
	}
	if err := processgroup.TerminatePID(runtime.PID); err != nil {
		return runtime, true, fmt.Errorf("kill daemon process group: %w", err)
	}
	return runtime, true, clearRuntimeForMode(ctx, stateDir, browserMode, runtime)
}

func clearRuntimeForMode(ctx context.Context, stateDir, browserMode string, expected Runtime) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cleared, err := clearRuntimeForModeIfCurrent(ctx, stateDir, browserMode, expected)
	if err != nil {
		return err
	}
	if cleared {
		if err := removeRuntimeSocket(ctx, expected.SocketPath); err != nil {
			return err
		}
	}
	return nil
}

func removeRuntimeSocket(ctx context.Context, path string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := runtimeRemoveFile(ctx, path); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func Hold(ctx context.Context, stateDir, endpoint, connectionMode string, reconnect time.Duration) error {
	return holdWithOptions(ctx, stateDir, endpoint, connectionMode, reconnect, defaultHoldOptions())
}

func holdWithOptions(ctx context.Context, stateDir, endpoint, connectionMode string, reconnect time.Duration, opts holdOptions) error {
	if opts.checkDesktop == nil {
		opts.checkDesktop = availability.CheckDesktop
	}
	if opts.fetchProtocolFallback == nil {
		opts.fetchProtocolFallback = cdp.FetchOfficialProtocol
	}
	if strings.TrimSpace(endpoint) == "" {
		return fmt.Errorf("daemon hold endpoint is required")
	}
	if strings.TrimSpace(stateDir) == "" {
		return fmt.Errorf("daemon hold state directory is required")
	}
	browserMode := runtimeModeName(os.Getenv("CDP_DAEMON_BROWSER_MODE"))
	pid := os.Getpid()
	defer ClearRuntimeForMode(context.Background(), stateDir, browserMode, pid)
	appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "hold_start", Message: "daemon hold process starting", PID: pid})

	socketPath := os.Getenv("CDP_DAEMON_SOCKET")
	if strings.TrimSpace(socketPath) == "" {
		socketPath = RuntimeSocketPathForMode(stateDir, browserMode)
	}

	for {
		if holdHasReplacementRuntime(ctx, stateDir, browserMode, pid) {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{
				Level:   "info",
				Event:   "hold_superseded",
				Message: "daemon hold retired after another runtime became current",
				PID:     pid,
			})
			return nil
		}
		if browserMode == "headed" && connectionMode == "auto_connect" {
			if desktop := opts.checkDesktop(ctx); !desktop.Allowed {
				appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "desktop_unavailable", Message: desktop.Reason, PID: pid})
				return fmt.Errorf("headed browser connection deferred: %s", desktop.Reason)
			}
		}
		client, err := cdp.Dial(ctx, endpoint)
		if err == nil {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "browser_connected", Message: "connected to browser endpoint", PID: pid})
			err = holdConnection(ctx, stateDir, socketPath, client, pid, connectionMode, reconnect, opts)
			if err != nil {
				appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "warn", Event: "hold_connection_ended", Message: err.Error(), PID: pid})
			}
			_ = ClearRuntimeForMode(context.Background(), stateDir, browserMode, pid)
		} else {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "warn", Event: "browser_dial_failed", Message: err.Error(), PID: pid})
		}
		var handshakeErr *cdp.HandshakeError
		if browserMode == "headed" && connectionMode == "auto_connect" &&
			errors.As(err, &handshakeErr) &&
			(handshakeErr.StatusCode == http.StatusForbidden || handshakeErr.StatusCode == http.StatusUnauthorized) {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "approval_rejected", Message: "headed approval rejected; automatic reconnect stopped", PID: pid})
			return err
		}
		if reconnect <= 0 {
			return err
		}
		select {
		case <-ctx.Done():
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "hold_stop", Message: ctx.Err().Error(), PID: pid})
			return ctx.Err()
		case <-time.After(reconnect):
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "reconnect_wait_elapsed", Message: "attempting browser reconnect", PID: pid})
		}
	}
}

func holdHasReplacementRuntime(ctx context.Context, stateDir, browserMode string, pid int) bool {
	runtime, ok, err := LoadRuntimeForMode(ctx, stateDir, browserMode)
	if err != nil || !ok || runtime.PID <= 0 || runtime.PID == pid {
		return false
	}
	if runtimeModeName(runtime.BrowserMode) != runtimeModeName(browserMode) {
		return false
	}
	return CheckRuntimeProcess(ctx, runtime).Running
}

func HoldFromEnv(ctx context.Context) error {
	reconnect, err := time.ParseDuration(os.Getenv("CDP_DAEMON_RECONNECT"))
	if err != nil && os.Getenv("CDP_DAEMON_RECONNECT") != "" {
		return fmt.Errorf("parse CDP_DAEMON_RECONNECT: %w", err)
	}
	return Hold(ctx, os.Getenv("CDP_DAEMON_STATE_DIR"), os.Getenv("CDP_DAEMON_HOLD_ENDPOINT"), os.Getenv("CDP_DAEMON_CONNECTION_MODE"), reconnect)
}

func (c RuntimeClient) Call(ctx context.Context, method string, params any, result any) error {
	return c.CallSession(ctx, "", method, params, result)
}

func (c RuntimeClient) CallSession(ctx context.Context, sessionID, method string, params any, result any) error {
	if c.observeMethod != nil {
		c.observeMethod(method)
	}
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, sessionID, method, params)
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`null`)
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return fmt.Errorf("decode daemon rpc response %s: %w", method, err)
	}
	return nil
}

func (c RuntimeClient) BeginLease(ctx context.Context, ttl time.Duration) (RuntimeClient, LeaseInfo, error) {
	params := map[string]any{}
	if ttl > 0 {
		params["ttl_ms"] = ttl.Milliseconds()
	}
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, "", "", RPCMethodBeginInvocationLease, params)
	if err != nil {
		return RuntimeClient{}, LeaseInfo{}, err
	}
	var info LeaseInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return RuntimeClient{}, LeaseInfo{}, fmt.Errorf("decode daemon invocation lease: %w", err)
	}
	if strings.TrimSpace(info.LeaseID) == "" {
		return RuntimeClient{}, LeaseInfo{}, fmt.Errorf("daemon returned an empty invocation lease id")
	}
	c.LeaseID = info.LeaseID
	return c, info, nil
}

func (c RuntimeClient) RenewLease(ctx context.Context, ttl time.Duration) (LeaseInfo, error) {
	if strings.TrimSpace(c.LeaseID) == "" {
		return LeaseInfo{}, fmt.Errorf("runtime client has no invocation lease")
	}
	params := map[string]any{}
	if ttl > 0 {
		params["ttl_ms"] = ttl.Milliseconds()
	}
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, "", RPCMethodRenewInvocationLease, params)
	if err != nil {
		return LeaseInfo{}, err
	}
	var info LeaseInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return LeaseInfo{}, fmt.Errorf("decode renewed daemon invocation lease: %w", err)
	}
	return info, nil
}

func (c RuntimeClient) EndLease(ctx context.Context) error {
	if strings.TrimSpace(c.LeaseID) == "" {
		return nil
	}
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, "", RPCMethodEndInvocationLease, nil)
	if err != nil {
		return err
	}
	var result LeaseEndResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("decode ended daemon invocation lease: %w", err)
	}
	return result.Error()
}

func (c RuntimeClient) MarkTargetDisposable(ctx context.Context, targetID string) error {
	return c.markTargetPolicy(ctx, RPCMethodMarkTargetDisposable, targetID)
}

func (c RuntimeClient) MarkTargetPersistent(ctx context.Context, targetID string) error {
	return c.markTargetPolicy(ctx, RPCMethodMarkTargetPersistent, targetID)
}

func (c RuntimeClient) markTargetPolicy(ctx context.Context, method, targetID string) error {
	if strings.TrimSpace(c.LeaseID) == "" {
		return nil
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return fmt.Errorf("target id is required")
	}
	_, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, "", method, map[string]any{"target_id": targetID})
	return err
}

func (c RuntimeClient) DrainEvents(ctx context.Context) ([]cdp.Event, error) {
	raw, err := CallRuntime(ctx, c.Runtime, "", RPCMethodDrainEvents, nil)
	if err != nil {
		return nil, err
	}
	var events []cdp.Event
	if len(raw) == 0 {
		return events, nil
	}
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, fmt.Errorf("decode daemon rpc response %s: %w", RPCMethodDrainEvents, err)
	}
	return events, nil
}

func (c RuntimeClient) ReadEvent(ctx context.Context) (cdp.Event, error) {
	raw, err := CallRuntime(ctx, c.Runtime, "", RPCMethodReadEvent, nil)
	if err != nil {
		return cdp.Event{}, err
	}
	var event cdp.Event
	if err := json.Unmarshal(raw, &event); err != nil {
		return cdp.Event{}, fmt.Errorf("decode daemon rpc response %s: %w", RPCMethodReadEvent, err)
	}
	return event, nil
}

func (c RuntimeClient) DrainSessionEvents(ctx context.Context, sessionID string) ([]cdp.Event, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("session id is required")
	}
	raw, err := CallRuntime(ctx, c.Runtime, sessionID, RPCMethodDrainSessionEvents, nil)
	if err != nil {
		return nil, err
	}
	var events []cdp.Event
	if len(raw) == 0 {
		return events, nil
	}
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, fmt.Errorf("decode daemon rpc response %s: %w", RPCMethodDrainSessionEvents, err)
	}
	return events, nil
}

func (c RuntimeClient) ReadSessionEvent(ctx context.Context, sessionID string) (cdp.Event, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return cdp.Event{}, fmt.Errorf("session id is required")
	}
	raw, err := CallRuntime(ctx, c.Runtime, sessionID, RPCMethodReadSessionEvent, nil)
	if err != nil {
		return cdp.Event{}, err
	}
	var event cdp.Event
	if err := json.Unmarshal(raw, &event); err != nil {
		return cdp.Event{}, fmt.Errorf("decode daemon rpc response %s: %w", RPCMethodReadSessionEvent, err)
	}
	return event, nil
}

func (c RuntimeClient) FetchProtocol(ctx context.Context) (cdp.Protocol, error) {
	raw, err := CallRuntime(ctx, c.Runtime, "", RPCMethodFetchProtocol, nil)
	if err != nil {
		return cdp.Protocol{}, err
	}
	var protocol cdp.Protocol
	if err := json.Unmarshal(raw, &protocol); err != nil {
		return cdp.Protocol{}, fmt.Errorf("decode daemon rpc response %s: %w", RPCMethodFetchProtocol, err)
	}
	return protocol, nil
}

func (c RuntimeClient) EnableWindowMarker(ctx context.Context, name string) (WindowMarkerStatus, error) {
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, "", RPCMethodEnableWindowMarker, map[string]any{"name": name})
	if err != nil {
		return WindowMarkerStatus{}, err
	}
	var status WindowMarkerStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return WindowMarkerStatus{}, fmt.Errorf("decode daemon window marker status: %w", err)
	}
	return status, nil
}

func (c RuntimeClient) DisableWindowMarker(ctx context.Context) (WindowMarkerStatus, error) {
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, "", RPCMethodDisableWindowMarker, nil)
	if err != nil {
		return WindowMarkerStatus{}, err
	}
	var status WindowMarkerStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return WindowMarkerStatus{}, fmt.Errorf("decode daemon window marker status: %w", err)
	}
	return status, nil
}

func (c RuntimeClient) WindowMarkerStatus(ctx context.Context) (WindowMarkerStatus, error) {
	raw, err := CallRuntimeWithOwner(ctx, c.Runtime, c.LeaseID, "", RPCMethodWindowMarkerStatus, nil)
	if err != nil {
		return WindowMarkerStatus{}, err
	}
	var status WindowMarkerStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return WindowMarkerStatus{}, fmt.Errorf("decode daemon window marker status: %w", err)
	}
	return status, nil
}

func CallRuntime(ctx context.Context, runtime Runtime, sessionID, method string, params any) (json.RawMessage, error) {
	return CallRuntimeWithOwner(ctx, runtime, "", sessionID, method, params)
}

func CallRuntimeWithOwner(ctx context.Context, runtime Runtime, ownerID, sessionID, method string, params any) (json.RawMessage, error) {
	if strings.TrimSpace(runtime.SocketPath) == "" {
		return nil, fmt.Errorf("daemon runtime does not expose an rpc socket; restart the daemon")
	}
	rawParams, err := marshalParams(params)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", runtime.SocketPath)
	if err != nil {
		return nil, fmt.Errorf("connect daemon rpc socket: %w", err)
	}
	defer conn.Close()
	// Deadlines alone do not interrupt a read when the caller cancels early.
	// Close only this RPC socket so collectors can run their session cleanup.
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	req := RPCRequest{
		Method:        method,
		SessionID:     sessionID,
		OwnerID:       strings.TrimSpace(ownerID),
		Params:        rawParams,
		TimeoutMillis: timeoutMillis(ctx),
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, context.DeadlineExceeded
		}
		return nil, fmt.Errorf("write daemon rpc request %s: %w", method, err)
	}
	var resp RPCResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, context.DeadlineExceeded
		}
		return nil, fmt.Errorf("read daemon rpc response %s: %w", method, err)
	}
	if !resp.OK {
		return nil, errorFromRPCResponse(resp)
	}
	return resp.Result, nil
}

func errorFromRPCResponse(resp RPCResponse) error {
	if resp.ErrorEnvelope != nil {
		rpcErr := *resp.ErrorEnvelope
		if strings.TrimSpace(rpcErr.Message) == "" {
			rpcErr.Message = resp.Error
		}
		if rpcErr.ProtocolCode != nil {
			return &cdp.ProtocolError{
				Method:  rpcErr.ProtocolMethod,
				Code:    *rpcErr.ProtocolCode,
				Message: rpcErr.ProtocolMessage,
			}
		}
		if err := rpcContextError(rpcErr.Code, rpcErr.Class, rpcErr.Error()); err != nil {
			return err
		}
		return &rpcErr
	}
	message := resp.Error
	if strings.TrimSpace(message) == "" {
		message = "daemon rpc call failed"
	}
	if err := rpcContextError("", "", message); err != nil {
		return err
	}
	return fmt.Errorf("%s", message)
}

func rpcContextError(code, class, message string) error {
	code = strings.ToLower(strings.TrimSpace(code))
	class = strings.ToLower(strings.TrimSpace(class))
	message = strings.ToLower(message)
	if code == "timeout" || class == "timeout" || strings.Contains(message, context.DeadlineExceeded.Error()) {
		return context.DeadlineExceeded
	}
	if code == "canceled" || code == "cancelled" || class == "canceled" || class == "cancelled" || strings.Contains(message, context.Canceled.Error()) {
		return context.Canceled
	}
	return nil
}

func RuntimeSocketReady(ctx context.Context, runtime Runtime) bool {
	if strings.TrimSpace(runtime.SocketPath) == "" {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(checkCtx, "unix", runtime.SocketPath)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func waitForRuntime(ctx context.Context, stateDir string, pid int) (Runtime, error) {
	return waitForRuntimeForMode(ctx, stateDir, "headed", pid)
}

func waitForRuntimeForMode(ctx context.Context, stateDir, browserMode string, pid int) (Runtime, error) {
	deadline := time.Now().Add(60 * time.Second)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	for time.Now().Before(deadline) {
		runtime, ok, err := LoadRuntimeForMode(ctx, stateDir, browserMode)
		if err != nil {
			return Runtime{}, err
		}
		if ok && runtime.PID == pid && CheckRuntimeProcess(ctx, runtime).Running && RuntimeSocketReady(ctx, runtime) {
			return runtime, nil
		}
		select {
		case <-ctx.Done():
			return Runtime{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	return Runtime{}, fmt.Errorf("daemon keepalive process did not become ready")
}

func holdConnection(ctx context.Context, stateDir, socketPath string, client *cdp.Client, pid int, connectionMode string, reconnect time.Duration, opts holdOptions) error {
	browserMode := runtimeModeName(os.Getenv("CDP_DAEMON_BROWSER_MODE"))
	listener, err := listenRuntimeSocket(socketPath)
	if err != nil {
		_ = client.Close(websocket.StatusInternalError, "rpc listen failed")
		appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "error", Event: "rpc_listen_failed", Message: err.Error(), PID: pid})
		return err
	}
	defer listener.Close()
	defer os.Remove(socketPath)
	leases, err := NewLeaseManager(context.Background(), stateDir, browserMode)
	if err != nil {
		_ = client.Close(websocket.StatusInternalError, "lease state read failed")
		appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "error", Event: "lease_state_read_failed", Message: err.Error(), PID: pid})
		return err
	}
	if result, reconcileErr := leases.ReconcileExpired(context.Background(), client); reconcileErr != nil {
		appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "warn", Event: "lease_reconcile_failed", Message: reconcileErr.Error(), PID: pid})
	} else if result.ExpiredLeaseCount > 0 || result.ClosedTargetCount > 0 || len(result.PendingTargetIDs) > 0 {
		appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "lease_reconciled", Message: fmt.Sprintf("expired_leases=%d closed_targets=%d pending_targets=%d", result.ExpiredLeaseCount, result.ClosedTargetCount, len(result.PendingTargetIDs)), PID: pid})
	}
	appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "rpc_listening", Message: "daemon rpc socket ready", PID: pid})

	processStartIdentity := ""
	identityCtx, identityCancel := context.WithTimeout(ctx, time.Second)
	if token, identityErr := processgroup.ProcessStartTime(identityCtx, pid); identityErr == nil {
		processStartIdentity = token
	}
	identityCancel()
	runtime := Runtime{
		PID:                    pid,
		StartedAt:              time.Now().UTC().Format(time.RFC3339),
		BrowserMode:            browserMode,
		ConnectionMode:         connectionMode,
		ReconnectInterval:      durationString(reconnect),
		SocketPath:             socketPath,
		LogPath:                RuntimeLogPathForMode(stateDir, browserMode),
		Endpoint:               client.Endpoint(),
		ProcessStartTime:       processStartIdentity,
		UserDataDir:            os.Getenv("CDP_DAEMON_USER_DATA_DIR"),
		ManagedBrowser:         managedBrowserFromEnv(),
		ManagedProfilePath:     os.Getenv("CDP_DAEMON_MANAGED_PROFILE_PATH"),
		ProfileSeedStrategy:    os.Getenv("CDP_DAEMON_PROFILE_SEED_STRATEGY"),
		ChromePID:              intEnv("CDP_DAEMON_CHROME_PID"),
		ChromePort:             os.Getenv("CDP_DAEMON_CHROME_PORT"),
		ChromeProcessStartTime: strings.TrimSpace(os.Getenv("CDP_DAEMON_CHROME_PROCESS_START_TIME")),
	}
	if err := SaveRuntimeForMode(ctx, stateDir, browserMode, runtime); err != nil {
		_ = client.Close(websocket.StatusInternalError, "state write failed")
		appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "error", Event: "runtime_write_failed", Message: err.Error(), PID: pid})
		return err
	}
	appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "runtime_saved", Message: "daemon runtime state saved", PID: pid})

	cycleCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	opts.trace = &performanceTrace{}
	opts.contextOrigins = &contextOrigins{
		lifetime: cycleCtx, client: client,
		origins: make(map[string]map[string]struct{}), pages: make(map[string]observedPage),
	}
	var marker *windowMarkerController
	if browserMode == "headless" && runtime.ManagedBrowser != nil && os.Getenv("CDP_DAEMON_VIRTUAL_WEBAUTHN") == "1" {
		opts.webAuthn = &webAuthnContexts{lifetime: cycleCtx, endpoint: client.Endpoint()}
	} else {
		marker = newWindowMarkerController(stateDir, browserMode, client)
		if err := marker.rehydrate(cycleCtx); err != nil {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "warn", Event: "window_marker_rehydrate_failed", Message: err.Error(), PID: pid})
		}
		defer func() {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer closeCancel()
			_ = marker.close(closeCtx)
		}()
	}
	go leases.Run(cycleCtx, client, func(result LeaseReconcileResult, reconcileErr error) {
		if reconcileErr != nil {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "warn", Event: "lease_reconcile_failed", Message: reconcileErr.Error(), PID: pid})
			return
		}
		if result.ExpiredLeaseCount > 0 || result.ClosedTargetCount > 0 || len(result.PendingTargetIDs) > 0 {
			appendLogForMode(context.Background(), stateDir, browserMode, LogEntry{Level: "info", Event: "lease_reconciled", Message: fmt.Sprintf("expired_leases=%d closed_targets=%d pending_targets=%d", result.ExpiredLeaseCount, result.ClosedTargetCount, len(result.PendingTargetIDs)), PID: pid})
		}
	})
	go serveRPC(cycleCtx, listener, client, opts, leases, marker)
	return keepAlive(cycleCtx, client, reconnect, browserMode == "headed" && connectionMode == "auto_connect")
}

func managedBrowserFromEnv() *browser.ManagedStatus {
	raw := strings.TrimSpace(os.Getenv("CDP_DAEMON_MANAGED_BROWSER"))
	if raw == "" {
		return nil
	}
	var status browser.ManagedStatus
	if err := json.Unmarshal([]byte(raw), &status); err != nil {
		return nil
	}
	return &status
}

func intEnv(key string) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return 0
	}
	return value
}

func listenRuntimeSocket(socketPath string) (net.Listener, error) {
	if strings.TrimSpace(socketPath) == "" {
		return nil, fmt.Errorf("daemon rpc socket path is required")
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return nil, fmt.Errorf("create daemon socket directory: %w", err)
	}
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen daemon rpc socket: %w", err)
	}
	_ = os.Chmod(socketPath, 0o600)
	return listener, nil
}

func serveRPC(ctx context.Context, listener net.Listener, client *cdp.Client, opts holdOptions, leases *LeaseManager, marker *windowMarkerController) {
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go handleRPC(ctx, conn, client, opts, leases, marker)
	}
}

type runtimeRPCClient interface {
	cdp.CommandClient
	Endpoint() string
	DrainEvents() []cdp.Event
	ReadEvent(context.Context) (cdp.Event, error)
	DrainSessionEvents(string) []cdp.Event
	ReadSessionEvent(context.Context, string) (cdp.Event, error)
}

func handleRPC(ctx context.Context, conn net.Conn, client runtimeRPCClient, opts holdOptions, leases *LeaseManager, marker *windowMarkerController) {
	defer conn.Close()
	var req RPCRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		_ = writeRPCResponse(ctx, conn, rpcErrorResponse("rpc_request_invalid", "usage", fmt.Sprintf("decode daemon rpc request: %v", err)))
		return
	}
	req.Method = strings.TrimSpace(req.Method)
	if req.Method == "" {
		_ = writeRPCResponse(ctx, conn, rpcErrorResponse("rpc_method_required", "usage", "daemon rpc method is required"))
		return
	}
	requestCtx, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	go cancelWhenRPCClientDisconnects(conn, cancelRequest)
	callCtx := requestCtx
	cancel := func() {}
	if req.TimeoutMillis > 0 {
		callCtx, cancel = context.WithTimeout(requestCtx, time.Duration(req.TimeoutMillis)*time.Millisecond)
	}
	defer cancel()
	ownerID := strings.TrimSpace(req.OwnerID)
	responseCtx := context.WithoutCancel(callCtx)

	switch req.Method {
	case RPCMethodBeginInvocationLease:
		var params struct {
			TTLMillis int64 `json:"ttl_ms"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("lease_params_invalid", "usage", err.Error()))
				return
			}
		}
		info, err := leases.Begin(callCtx, time.Duration(params.TTLMillis)*time.Millisecond)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("lease_begin_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, info)
		return
	case RPCMethodRenewInvocationLease:
		if ownerID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("lease_id_required", "usage", "invocation lease owner id is required"))
			return
		}
		var params struct {
			TTLMillis int64 `json:"ttl_ms"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("lease_params_invalid", "usage", err.Error()))
				return
			}
		}
		info, err := leases.Renew(callCtx, ownerID, time.Duration(params.TTLMillis)*time.Millisecond)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("lease_renew_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, info)
		return
	case RPCMethodEndInvocationLease:
		if ownerID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("lease_id_required", "usage", "invocation lease owner id is required"))
			return
		}
		result, err := endRPCInvocationLease(callCtx, leases, client, ownerID)
		if err != nil && result.LeaseID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("lease_end_failed", "lifecycle", err))
			return
		}
		if err != nil {
			result.LastError = err.Error()
		}
		writeRPCResult(responseCtx, conn, result)
		return
	case RPCMethodMarkTargetDisposable, RPCMethodMarkTargetPersistent:
		if ownerID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("lease_id_required", "usage", "invocation lease owner id is required"))
			return
		}
		var params struct {
			TargetID string `json:"target_id"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.TargetID) == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("target_id_required", "usage", "target id is required"))
			return
		}
		disposable := req.Method == RPCMethodMarkTargetDisposable
		if err := leases.SetTargetDisposable(callCtx, ownerID, params.TargetID, disposable); err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("lease_target_policy_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, map[string]any{"target_id": params.TargetID, "disposable": disposable})
		return
	case RPCMethodExportWebAuthnContext:
		var params struct{ BrowserContextID string }
		if opts.webAuthn == nil || json.Unmarshal(req.Params, &params) != nil || params.BrowserContextID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("webauthn_context_required", "usage", "select a browser context with restored virtual WebAuthn credentials"))
			return
		}
		records, err := opts.webAuthn.export(params.BrowserContextID)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("webauthn_context_export_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, records)
		return
	case RPCMethodCreateWebAuthnContext:
		if opts.webAuthn == nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("webauthn_runtime_required", "usage", "start a dedicated managed headless daemon with CDP_DAEMON_VIRTUAL_WEBAUTHN=1 and a separate --state-dir"))
			return
		}
		var records []json.RawMessage
		if json.Unmarshal(req.Params, &records) != nil || len(records) == 0 {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("webauthn_credentials_required", "usage", "virtual WebAuthn credentials are required"))
			return
		}
		id, err := opts.webAuthn.create(callCtx, records)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("webauthn_context_create_failed", "lifecycle", err))
			return
		}
		result, _ := json.Marshal(map[string]string{"browserContextId": id})
		if err := writeRPCResponse(responseCtx, conn, RPCResponse{OK: true, Result: result}); err != nil {
			opts.webAuthn.release(id)
		}
		return
	case RPCMethodEnableWindowMarker:
		if marker == nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("window_marker_unavailable", "lifecycle", "window marker controller is unavailable"))
			return
		}
		var params struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("window_marker_params_invalid", "usage", err.Error()))
			return
		}
		status, err := marker.Enable(callCtx, params.Name)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("window_marker_enable_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, status)
		return
	case RPCMethodDisableWindowMarker:
		if marker == nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("window_marker_unavailable", "lifecycle", "window marker controller is unavailable"))
			return
		}
		status, err := marker.Disable(callCtx)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("window_marker_disable_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, status)
		return
	case RPCMethodWindowMarkerStatus:
		if marker == nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("window_marker_unavailable", "lifecycle", "window marker controller is unavailable"))
			return
		}
		writeRPCResult(responseCtx, conn, marker.Status())
		return
	case RPCMethodIgnoreContextRead:
		var params struct{ BrowserContextID, TargetID string }
		if json.Unmarshal(req.Params, &params) != nil || params.BrowserContextID == "" || params.TargetID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("context_read_params_invalid", "usage", "An exact context and target ID are required."))
			return
		}
		if opts.contextOrigins != nil {
			opts.contextOrigins.ignoreRead(params.BrowserContextID, params.TargetID)
		}
		writeRPCResult(responseCtx, conn, struct{}{})
		return
	case RPCMethodContextOrigins:
		var params struct{ BrowserContextID string }
		if opts.contextOrigins == nil || json.Unmarshal(req.Params, &params) != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("context_origins_unavailable", "capability", "Origin history is unavailable. Pass --origin explicitly."))
			return
		}
		origins, err := opts.contextOrigins.list(params.BrowserContextID)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("context_origins_unavailable", "capability", err))
			return
		}
		writeRPCResult(responseCtx, conn, origins)
		return
	case RPCMethodDrainEvents:
		writeRPCResult(responseCtx, conn, client.DrainEvents())
		return
	case RPCMethodReadEvent:
		event, err := client.ReadEvent(callCtx)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("rpc_read_event_failed", "connection", err))
			return
		}
		writeRPCResult(responseCtx, conn, event)
		return
	case RPCMethodDrainSessionEvents:
		sessionID := strings.TrimSpace(req.SessionID)
		if sessionID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("session_id_required", "usage", "session id is required"))
			return
		}
		writeRPCResult(responseCtx, conn, client.DrainSessionEvents(sessionID))
		return
	case RPCMethodReadSessionEvent:
		sessionID := strings.TrimSpace(req.SessionID)
		if sessionID == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("session_id_required", "usage", "session id is required"))
			return
		}
		event, err := client.ReadSessionEvent(callCtx, sessionID)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("rpc_read_session_event_failed", "connection", err))
			return
		}
		writeRPCResult(responseCtx, conn, event)
		return
	case RPCMethodStartPerformanceTrace, RPCMethodStopPerformanceTrace, RPCMethodReleasePerformanceTrace:
		var result any
		var err error
		switch req.Method {
		case RPCMethodStartPerformanceTrace:
			var id string
			id, err = opts.trace.start(callCtx, client, req.Params)
			result = map[string]string{"trace_id": id}
		case RPCMethodStopPerformanceTrace:
			err = opts.trace.stop(callCtx, client, req.SessionID)
		case RPCMethodReleasePerformanceTrace:
			opts.trace.release(client, req.SessionID)
		}
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("performance_trace_failed", "lifecycle", err))
			return
		}
		writeRPCResult(responseCtx, conn, result)
		return
	case RPCMethodFetchProtocol:
		protocolURL, err := protocolURLFromEndpoint(client.Endpoint())
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("protocol_endpoint_invalid", "connection", err))
			return
		}
		protocol, err := cdp.FetchProtocol(callCtx, protocolURL)
		if err != nil {
			var httpErr cdp.ProtocolHTTPError
			if !errors.As(err, &httpErr) {
				_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("protocol_fetch_failed", "connection", err))
				return
			}
			protocol, err = opts.fetchProtocolFallback(callCtx)
			if err != nil {
				_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("protocol_fetch_failed", "connection", fmt.Sprintf("fetch protocol metadata: live endpoint returned %d; fallback failed: %v", httpErr.StatusCode, err)))
				return
			}
			protocol.Source = "daemon-fallback"
			writeRPCResult(responseCtx, conn, protocol)
			return
		}
		protocol.Source = "daemon"
		writeRPCResult(responseCtx, conn, protocol)
		return
	}

	var result json.RawMessage
	params := any(req.Params)
	if len(req.Params) == 0 {
		params = map[string]any{}
	}
	if ownerID != "" {
		finish, err := leases.beginCall(callCtx, ownerID)
		if err != nil {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("lease_touch_failed", "lifecycle", err))
			return
		}
		defer finish()
	}
	var err error
	if opts.webAuthn != nil && req.SessionID == "" && req.Method == "Target.createTarget" && len(req.Params) != 0 {
		err = opts.webAuthn.createTarget(callCtx, client, req.Params, &result)
	} else {
		err = client.CallSession(callCtx, req.SessionID, req.Method, params, &result)
	}
	if err != nil {
		// A request deadline may bound one observation inside a longer workflow.
		// Only explicit end or lease expiry owns whole-invocation cleanup.
		_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("rpc_call_failed", "connection", err))
		return
	}
	if opts.contextOrigins != nil && req.SessionID == "" && req.Method == "Target.createBrowserContext" {
		var created struct{ BrowserContextID string }
		if json.Unmarshal(result, &created) == nil && created.BrowserContextID != "" {
			// Raw context creation remains usable on Chrome versions that do
			// not support logical browser observer sessions.
			_ = opts.contextOrigins.track(callCtx, created.BrowserContextID)
		}
	}
	if req.SessionID == "" && req.Method == "Target.disposeBrowserContext" {
		var disposed struct{ BrowserContextID string }
		if json.Unmarshal(req.Params, &disposed) == nil {
			if opts.webAuthn != nil {
				opts.webAuthn.release(disposed.BrowserContextID)
			}
			if opts.contextOrigins != nil {
				opts.contextOrigins.release(disposed.BrowserContextID)
			}
		}
	}
	if ownerID != "" && req.Method == "Target.createTarget" {
		var created struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(result, &created); err != nil || strings.TrimSpace(created.TargetID) == "" {
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponse("lease_target_registration_failed", "lifecycle", "Target.createTarget returned no target id for lease registration"))
			return
		}
		if err := leases.RegisterTarget(callCtx, ownerID, LeaseTarget{TargetID: created.TargetID, TargetType: "page", Disposable: true}); err != nil {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), defaultLeaseCleanupTimeout)
			_ = closeOwnedTarget(cleanupCtx, client, created.TargetID)
			cleanupCancel()
			_ = writeRPCResponse(responseCtx, conn, rpcErrorResponseForError("lease_target_registration_failed", "lifecycle", err))
			return
		}
	}
	if ownerID != "" && req.Method == "Target.getTargets" && callCtx.Err() == nil {
		var listed struct {
			TargetInfos []cdp.TargetInfo `json:"targetInfos"`
		}
		if json.Unmarshal(result, &listed) == nil {
			_ = leases.ReconcileTargetSnapshot(callCtx, ownerID, listed.TargetInfos)
		}
	}
	if ownerID != "" && req.Method == "Target.closeTarget" && callCtx.Err() == nil {
		var params struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(req.Params, &params) == nil {
			// Target.closeTarget only acknowledges that Chrome accepted the
			// request. Release ownership only after an independent exact-target
			// lookup proves removal; otherwise the lease retry remains authoritative.
			info, infoErr := targetInfo(callCtx, client, params.TargetID)
			if (infoErr != nil && targetGoneError(infoErr)) ||
				(infoErr == nil && info.TargetID == "") {
				_ = leases.UnregisterTarget(callCtx, ownerID, params.TargetID)
			}
		}
	}
	_ = writeRPCResponse(responseCtx, conn, RPCResponse{OK: true, Result: result})
}

func endRPCInvocationLease(ctx context.Context, leases *LeaseManager, client cdp.CommandClient, ownerID string) (LeaseEndResult, error) {
	result, err := leases.End(ctx, client, ownerID)
	if err == nil || ctx == nil || ctx.Err() == nil {
		return result, err
	}
	return endRPCInvocationLeaseAfterCancellation(leases, client, ownerID)
}

func endRPCInvocationLeaseAfterCancellation(leases *LeaseManager, client cdp.CommandClient, ownerID string) (LeaseEndResult, error) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), defaultLeaseCleanupTimeout)
	defer cancel()
	return leases.End(cleanupCtx, client, ownerID)
}

func cancelWhenRPCClientDisconnects(conn net.Conn, cancel context.CancelFunc) {
	var probe [1]byte
	if _, err := conn.Read(probe[:]); err != nil {
		cancel()
	}
}

func writeRPCResponse(ctx context.Context, conn net.Conn, response RPCResponse) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Serialization can exceed the stalled-reader budget for large artifacts.
	// Start that budget only when the complete response is ready to write.
	encoded, err := json.Marshal(response)
	if err != nil {
		return fmt.Errorf("encode daemon rpc response: %w", err)
	}
	encoded = append(encoded, '\n')
	if err := ctx.Err(); err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, rpcResponseWriteTimeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		n, err := conn.Write(encoded)
		if err == nil && n != len(encoded) {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	select {
	case err := <-done:
		if ctxErr := writeCtx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	case <-writeCtx.Done():
		// Closing this exact RPC connection unblocks a peer that stopped
		// reading, while leaving the daemon's browser connection untouched.
		_ = conn.Close()
		<-done
		return writeCtx.Err()
	}
}

func writeRPCResult(ctx context.Context, conn net.Conn, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		_ = writeRPCResponse(ctx, conn, rpcErrorResponseForError("rpc_result_marshal_failed", "internal", err))
		return
	}
	_ = writeRPCResponse(ctx, conn, RPCResponse{OK: true, Result: raw})
}

func rpcErrorResponseForError(code, class string, err error) RPCResponse {
	if err == nil {
		return rpcErrorResponse(code, class, "daemon rpc call failed")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return rpcErrorResponse("timeout", "timeout", context.DeadlineExceeded.Error())
	}
	if errors.Is(err, context.Canceled) {
		return rpcErrorResponse("canceled", "canceled", context.Canceled.Error())
	}
	var protocolErr *cdp.ProtocolError
	if errors.As(err, &protocolErr) {
		protocolCode := protocolErr.Code
		response := rpcErrorResponse("cdp_command_failed", "protocol", protocolErr.Error())
		response.ErrorEnvelope.ProtocolCode = &protocolCode
		response.ErrorEnvelope.ProtocolMethod = protocolErr.Method
		response.ErrorEnvelope.ProtocolMessage = protocolErr.Message
		return response
	}
	return rpcErrorResponse(code, class, err.Error())
}

func rpcErrorResponse(code, class, message string) RPCResponse {
	if strings.TrimSpace(message) == "" {
		message = "daemon rpc call failed"
	}
	return RPCResponse{
		OK:    false,
		Error: message,
		ErrorEnvelope: &RPCError{
			Code:    code,
			Class:   class,
			Message: message,
		},
	}
}

func keepAlive(ctx context.Context, client *cdp.Client, reconnect time.Duration, preserveApprovedTransport bool) error {
	defer client.Close(websocket.StatusNormalClosure, "done")
	tick := 30 * time.Second
	if reconnect > 0 && reconnect < tick {
		tick = reconnect
	}
	if tick <= 0 {
		tick = 30 * time.Second
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	heartbeatFailures := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-client.Done():
			if err := client.Err(); err != nil {
				return fmt.Errorf("browser CDP transport ended: %w", err)
			}
			return fmt.Errorf("browser CDP transport ended")
		case <-ticker.C:
			var result json.RawMessage
			heartbeatCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := client.Call(heartbeatCtx, "Browser.getVersion", map[string]any{}, &result)
			cancel()
			if err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				if transportErr := client.Err(); transportErr != nil {
					return fmt.Errorf("browser heartbeat failed: %w", transportErr)
				}
				heartbeatFailures++
				if !preserveApprovedTransport && heartbeatFailures >= 3 {
					return fmt.Errorf("browser heartbeat failed %d consecutive times: %w", heartbeatFailures, err)
				}
				// A sleeping or locked desktop can leave Chrome unresponsive
				// without ending its approved transport. Only a terminal transport
				// error warrants replacing that connection (and another prompt).
				continue
			}
			heartbeatFailures = 0
		}
	}
}

func appendLog(ctx context.Context, stateDir string, entry LogEntry) {
	appendLogForMode(ctx, stateDir, "headed", entry)
}

func AppendLogForMode(ctx context.Context, stateDir, browserMode string, entry LogEntry) {
	appendLogForMode(ctx, stateDir, browserMode, entry)
}

func appendLogForMode(ctx context.Context, stateDir, browserMode string, entry LogEntry) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	select {
	case <-ctx.Done():
		return
	default:
	}
	if entry.Time == "" {
		entry.Time = time.Now().UTC().Format(time.RFC3339)
	}
	if entry.Level == "" {
		entry.Level = "info"
	}
	logPath := RuntimeLogPathForMode(stateDir, browserMode)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return
	}
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	_, _ = file.Write(append(b, '\n'))
}

func ReadLogs(ctx context.Context, stateDir string, tail int) ([]LogEntry, error) {
	return ReadLogsForMode(ctx, stateDir, "headed", tail)
}

func ReadLogsForMode(ctx context.Context, stateDir, browserMode string, tail int) ([]LogEntry, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	b, err := os.ReadFile(RuntimeLogPathForMode(stateDir, browserMode))
	if err != nil {
		if os.IsNotExist(err) {
			return []LogEntry{}, nil
		}
		return nil, fmt.Errorf("read daemon log: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) == 1 && strings.TrimSpace(lines[0]) == "" {
		lines = nil
	}
	if tail > 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	entries := make([]LogEntry, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry LogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			entries = append(entries, LogEntry{Level: "warn", Event: "unparseable_log_line", Message: line})
			continue
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func timeoutMillis(ctx context.Context) int64 {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 1
	}
	return remaining.Milliseconds()
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return json.RawMessage(`{}`), nil
	}
	switch typed := params.(type) {
	case json.RawMessage:
		if len(typed) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid(typed) {
			return nil, fmt.Errorf("daemon rpc params must be valid JSON")
		}
		return typed, nil
	case []byte:
		if len(typed) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid(typed) {
			return nil, fmt.Errorf("daemon rpc params must be valid JSON")
		}
		return json.RawMessage(typed), nil
	default:
		b, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("marshal daemon rpc params: %w", err)
		}
		return b, nil
	}
}

func protocolURLFromEndpoint(endpoint string) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("parse daemon browser endpoint: %w", err)
	}
	switch parsed.Scheme {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	default:
		return "", fmt.Errorf("daemon browser endpoint has unsupported scheme %q", parsed.Scheme)
	}
	parsed.Path = "/json/protocol"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func durationString(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return d.String()
}
