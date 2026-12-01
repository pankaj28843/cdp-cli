// Package transcriptionservice renders native service-manager artifacts
// for the cdp transcription API. It deliberately contains no process-control
// code so the CLI can test rendering without starting launchd or systemd.
package transcriptionservice

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/transcriptionapi"
)

type Platform string

const (
	PlatformMacOS Platform = "macos"
	PlatformLinux Platform = "linux"

	LaunchAgentLabel   = "dev.pankaj.cdp.transcription"
	SystemdUnitName    = "cdp-transcription.service"
	SystemServiceUser  = "cdp"
	SystemServiceGroup = "cdp"
	SystemServiceHome  = "/var/lib/cdp-cli"
)

// Scope identifies whether a native service belongs to the logged-in user or
// to the machine. System scope is intentionally Linux-only; it is used for
// unattended servers where the API must start before a user session exists.
type Scope string

const (
	ScopeUser   Scope = "user"
	ScopeSystem Scope = "system"
)

type Config struct {
	BinaryPath                 string
	StateDir                   string
	Address                    string
	HTTPAddress                string
	Provider                   string
	AllowedProviders           []string
	BrowserMode                string
	BrowserURL                 string
	Display                    string
	XAuthority                 string
	AllowOverBudget            bool
	LocalBaseURL               string
	LocalRealtimeBaseURL       string
	LocalAPIKey                string
	OpenAIAPIKey               string
	MaxAudioBytes              int64
	AuthRefreshMode            transcriptionapi.AuthRefreshMode
	ExternalAuthRefreshCommand string
	AuthRefreshInterval        time.Duration
	AuthRefreshOffset          time.Duration
	AuthRefreshAPIEnabled      bool
	AuthRefreshRequestMinAge   time.Duration
	// AuthRefreshEnabled is retained for renderer compatibility; the positive
	// interval is the authoritative enablement switch.
	AuthRefreshEnabled bool
	FixtureDir         string
	ProbeInterval      time.Duration
	PersistAudio       bool
	TLSCertFile        string
	TLSKeyFile         string
	Path               string
}

type Paths struct {
	Scope        Scope
	LaunchAgent  string
	SystemdUnit  string
	Environment  string
	LogDirectory string
}

type Artifact struct {
	Path string
	Data []byte
	Mode os.FileMode
}

func CurrentPlatform() (Platform, error) {
	switch runtime.GOOS {
	case "darwin":
		return PlatformMacOS, nil
	case "linux":
		return PlatformLinux, nil
	default:
		return "", fmt.Errorf("transcription user service is unsupported on %s", runtime.GOOS)
	}
}

func PathsForHome(home string) (Paths, error) {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("resolve home directory for transcription service: %w", err)
		}
	}
	home = filepath.Clean(home)
	return Paths{
		Scope:        ScopeUser,
		LaunchAgent:  filepath.Join(home, "Library", "LaunchAgents", LaunchAgentLabel+".plist"),
		SystemdUnit:  filepath.Join(home, ".config", "systemd", "user", SystemdUnitName),
		Environment:  filepath.Join(home, ".config", "cdp-cli", "transcription.env"),
		LogDirectory: filepath.Join(home, ".cdp-cli", "logs"),
	}, nil
}

// PathsForSystem returns the fixed Linux system-service locations. Keeping
// these paths in the renderer prevents the CLI and deployment scripts from
// drifting apart. Callers must still reject this scope on macOS.
func PathsForSystem() Paths {
	return Paths{
		Scope:        ScopeSystem,
		SystemdUnit:  filepath.Join(string(filepath.Separator), "etc", "systemd", "system", SystemdUnitName),
		Environment:  filepath.Join(string(filepath.Separator), "etc", "cdp-cli", "transcription.env"),
		LogDirectory: filepath.Join(string(filepath.Separator), "var", "log", "cdp-cli"),
	}
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.BinaryPath) == "" {
		return fmt.Errorf("transcription service binary path is required")
	}
	if strings.TrimSpace(c.StateDir) == "" {
		return fmt.Errorf("transcription service state directory is required")
	}
	if strings.TrimSpace(c.Address) == "" {
		return fmt.Errorf("transcription service listen address is required")
	}
	if strings.TrimSpace(c.HTTPAddress) == strings.TrimSpace(c.Address) && strings.TrimSpace(c.HTTPAddress) != "" {
		return fmt.Errorf("transcription service HTTP address must differ from the primary address")
	}
	if strings.TrimSpace(c.Provider) == "" {
		return fmt.Errorf("transcription service provider is required")
	}
	if c.MaxAudioBytes <= 0 {
		return fmt.Errorf("transcription service max audio bytes must be positive")
	}
	if c.AuthRefreshInterval < 0 {
		return fmt.Errorf("transcription service auth refresh interval must be zero or positive")
	}
	if err := c.AuthRefreshMode.Validate(c.AuthRefreshInterval); err != nil {
		return fmt.Errorf("transcription service %w", err)
	}
	if strings.TrimSpace(c.ExternalAuthRefreshCommand) != "" && !filepath.IsAbs(strings.TrimSpace(c.ExternalAuthRefreshCommand)) {
		return fmt.Errorf("transcription service external auth refresh command must be an absolute path")
	}
	mode, _ := transcriptionapi.ParseAuthRefreshMode(string(c.AuthRefreshMode))
	if c.AuthRefreshAPIEnabled && mode != transcriptionapi.AuthRefreshModeLocal {
		return fmt.Errorf("transcription service auth refresh API requires local auth ownership")
	}
	if c.AuthRefreshAPIEnabled && c.AuthRefreshRequestMinAge <= 0 {
		return fmt.Errorf("transcription service auth refresh API minimum age must be positive")
	}
	if c.AuthRefreshOffset < 0 || (c.AuthRefreshInterval == 0 && c.AuthRefreshOffset != 0) || (c.AuthRefreshInterval > 0 && c.AuthRefreshOffset >= c.AuthRefreshInterval) {
		return fmt.Errorf("transcription service auth refresh offset must be non-negative and shorter than its interval")
	}
	if c.ProbeInterval < 0 {
		return fmt.Errorf("transcription service probe interval must be zero or positive")
	}
	if (strings.TrimSpace(c.TLSCertFile) == "") != (strings.TrimSpace(c.TLSKeyFile) == "") {
		return fmt.Errorf("transcription service TLS certificate and key must be provided together")
	}
	return nil
}

func (c Config) Environment() map[string]string {
	authRefreshMode, _ := transcriptionapi.ParseAuthRefreshMode(string(c.AuthRefreshMode))
	environment := map[string]string{
		"CDP_STATE_DIR":                                   c.StateDir,
		"CDP_TRANSCRIPTION_ADDRESS":                       c.Address,
		"CDP_TRANSCRIPTION_HTTP_ADDRESS":                  c.HTTPAddress,
		"CDP_TRANSCRIPTION_PROVIDER":                      c.Provider,
		"CDP_TRANSCRIPTION_PROVIDERS":                     strings.Join(c.AllowedProviders, ","),
		"CDP_BROWSER_MODE":                                c.BrowserMode,
		"CDP_BROWSER_URL":                                 c.BrowserURL,
		"CDP_ALLOW_OVER_BUDGET":                           strconv.FormatBool(c.AllowOverBudget),
		"CDP_TRANSCRIPTION_LOCAL_BASE_URL":                c.LocalBaseURL,
		"CDP_TRANSCRIPTION_LOCAL_REALTIME_BASE_URL":       c.LocalRealtimeBaseURL,
		"CDP_TRANSCRIPTION_LOCAL_API_KEY":                 c.LocalAPIKey,
		"CDP_TRANSCRIPTION_OPENAI_API_KEY":                c.OpenAIAPIKey,
		"CDP_TRANSCRIPTION_MAX_AUDIO_BYTES":               strconv.FormatInt(c.MaxAudioBytes, 10),
		"CDP_TRANSCRIPTION_AUTH_REFRESH_MODE":             string(authRefreshMode),
		"CDP_TRANSCRIPTION_EXTERNAL_AUTH_REFRESH_COMMAND": c.ExternalAuthRefreshCommand,
		"CDP_TRANSCRIPTION_AUTH_REFRESH_INTERVAL":         c.AuthRefreshInterval.String(),
		"CDP_TRANSCRIPTION_AUTH_REFRESH_OFFSET":           c.AuthRefreshOffset.String(),
		"CDP_TRANSCRIPTION_AUTH_REFRESH_API_ENABLED":      strconv.FormatBool(c.AuthRefreshAPIEnabled),
		"CDP_TRANSCRIPTION_AUTH_REFRESH_REQUEST_MIN_AGE":  c.AuthRefreshRequestMinAge.String(),
		// The interval is the source of truth. Deriving this compatibility
		// marker prevents a stale generated plist from disabling lifecycle
		// repair while retaining the field for callers of the renderer.
		"CDP_TRANSCRIPTION_AUTH_REFRESH_ENABLED": strconv.FormatBool(c.AuthRefreshInterval > 0),
		"CDP_TRANSCRIPTION_FIXTURE_DIR":          c.FixtureDir,
		"CDP_TRANSCRIPTION_PROBE_INTERVAL":       c.ProbeInterval.String(),
		"CDP_TRANSCRIPTION_PERSIST_AUDIO":        strconv.FormatBool(c.PersistAudio),
		"CDP_TRANSCRIPTION_TLS_CERT":             c.TLSCertFile,
		"CDP_TRANSCRIPTION_TLS_KEY":              c.TLSKeyFile,
	}
	if strings.TrimSpace(c.Display) != "" {
		environment["DISPLAY"] = c.Display
	}
	if strings.TrimSpace(c.XAuthority) != "" {
		environment["XAUTHORITY"] = c.XAuthority
	}
	if strings.TrimSpace(c.Path) != "" {
		environment["PATH"] = c.Path
	}
	return environment
}

func Render(platform Platform, c Config, paths Paths) ([]Artifact, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	environment := c.Environment()
	switch platform {
	case PlatformMacOS:
		data, err := renderLaunchAgent(c, environment, paths)
		if err != nil {
			return nil, err
		}
		return []Artifact{{Path: paths.LaunchAgent, Data: data, Mode: 0o600}}, nil
	case PlatformLinux:
		unit, err := renderSystemdUnit(c, paths)
		if err != nil {
			return nil, err
		}
		env := renderEnvironmentFile(environment)
		environmentMode := os.FileMode(0o600)
		if paths.Scope == ScopeSystem {
			environmentMode = 0o640
		}
		return []Artifact{
			{Path: paths.SystemdUnit, Data: unit, Mode: 0o644},
			{Path: paths.Environment, Data: env, Mode: environmentMode},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported transcription service platform %q", platform)
	}
}

func renderLaunchAgent(c Config, environment map[string]string, paths Paths) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	plistKeyString(&b, "Label", LaunchAgentLabel)
	b.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	for _, argument := range []string{c.BinaryPath, "transcription", "serve"} {
		b.WriteString("    <string>")
		xmlEscape(&b, argument)
		b.WriteString("</string>\n")
	}
	b.WriteString("  </array>\n")
	b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
	keys := sortedKeys(environment)
	for _, key := range keys {
		plistKeyString(&b, key, environment[key])
	}
	b.WriteString("  </dict>\n")
	plistKeyString(&b, "WorkingDirectory", c.StateDir)
	b.WriteString("  <key>RunAtLoad</key>\n  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n  <true/>\n")
	b.WriteString("  <key>ThrottleInterval</key>\n  <integer>5</integer>\n")
	b.WriteString("  <key>ProcessType</key>\n  <string>Interactive</string>\n")
	plistKeyString(&b, "StandardOutPath", filepath.Join(paths.LogDirectory, "transcription.log"))
	plistKeyString(&b, "StandardErrorPath", filepath.Join(paths.LogDirectory, "transcription.error.log"))
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

func renderSystemdUnit(c Config, paths Paths) ([]byte, error) {
	if strings.TrimSpace(paths.Environment) == "" {
		return nil, fmt.Errorf("systemd environment path is required")
	}
	var b bytes.Buffer
	b.WriteString("[Unit]\n")
	b.WriteString("Description=cdp provider-neutral transcription API\n")
	if paths.Scope == ScopeSystem {
		b.WriteString("After=network-online.target\nWants=network-online.target\n\n")
	} else {
		b.WriteString("After=default.target\n\n")
	}
	b.WriteString("[Service]\n")
	if paths.Scope == ScopeSystem {
		b.WriteString("User=" + SystemServiceUser + "\n")
		b.WriteString("Group=" + SystemServiceGroup + "\n")
		b.WriteString("Environment=HOME=" + SystemServiceHome + "\n")
		b.WriteString("Environment=XDG_CONFIG_HOME=" + filepath.Join(SystemServiceHome, ".config") + "\n")
	}
	b.WriteString("ExecStart=")
	b.WriteString(systemdQuote(c.BinaryPath))
	b.WriteString(" transcription serve\n")
	// The optional-file marker must be directly adjacent to the absolute path.
	// Quoting either side makes systemd treat the marker or quote as part of the
	// path and ignore the environment file.
	b.WriteString("EnvironmentFile=-")
	b.WriteString(paths.Environment)
	// The transcription endpoint is an always-on dependency in both scopes.
	b.WriteString("\nRestart=always\n")
	b.WriteString("RestartSec=2\n")
	b.WriteString("KillSignal=SIGINT\nTimeoutStopSec=10\nUMask=0077\n")
	b.WriteString("NoNewPrivileges=true\nPrivateTmp=true\n\n")
	if paths.Scope == ScopeSystem {
		b.WriteString("[Install]\nWantedBy=multi-user.target\n")
	} else {
		b.WriteString("[Install]\nWantedBy=default.target\n")
	}
	return b.Bytes(), nil
}

func renderEnvironmentFile(environment map[string]string) []byte {
	var b bytes.Buffer
	for _, key := range sortedKeys(environment) {
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(systemdQuote(environment[key]))
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func plistKeyString(b *bytes.Buffer, key, value string) {
	b.WriteString("  <key>")
	xmlEscape(b, key)
	b.WriteString("</key>\n  <string>")
	xmlEscape(b, value)
	b.WriteString("</string>\n")
}

func xmlEscape(b *bytes.Buffer, value string) {
	_ = xml.EscapeText(b, []byte(value))
}

func systemdQuote(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	return `"` + value + `"`
}
