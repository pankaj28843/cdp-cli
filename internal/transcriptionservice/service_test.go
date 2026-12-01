package transcriptionservice

import (
	"strings"
	"testing"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/transcriptionapi"
)

func testConfig() Config {
	config := Config{
		BinaryPath:           "/Users/test/.local/bin/cdp",
		StateDir:             "/Users/test/.cdp-cli",
		Address:              "[::]:28765",
		HTTPAddress:          "[::]:28766",
		Provider:             "chatgpt-web",
		AllowedProviders:     []string{"chatgpt-web"},
		BrowserMode:          "headed",
		BrowserURL:           "http://localhost:9223",
		Display:              ":0",
		XAuthority:           "/Users/test/.Xauthority",
		AllowOverBudget:      true,
		LocalBaseURL:         "http://example.test:9000/v1",
		LocalRealtimeBaseURL: "ws://example.test:9001/v1",
		LocalAPIKey:          "local-key",
		OpenAIAPIKey:         "synthetic-openai-key",
		MaxAudioBytes:        512 << 20,
		AuthRefreshInterval:  10 * time.Minute,
		AuthRefreshOffset:    4 * time.Minute,
		FixtureDir:           "/synthetic-user/cdp-fixtures",
		ProbeInterval:        5 * time.Minute,
		Path:                 "/opt/homebrew/bin:/usr/bin:/bin",
	}
	return config
}

func TestOpenAIAPIKeyLivesOnlyInOwnerEnvironment(t *testing.T) {
	paths, err := PathsForHome("/synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := Render(PlatformLinux, testConfig(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(artifacts[0].Data), "synthetic-openai-key") {
		t.Fatal("API key leaked into service unit")
	}
	if !strings.Contains(string(artifacts[1].Data), "CDP_TRANSCRIPTION_OPENAI_API_KEY") || !strings.Contains(string(artifacts[1].Data), "synthetic-openai-key") {
		t.Fatal("owner environment omitted API credential")
	}
	if artifacts[1].Mode != 0o600 {
		t.Fatal("API environment is not owner-only")
	}
}

func TestRenderLaunchAgentIsOwnerScopedAndRestartable(t *testing.T) {
	paths, err := PathsForHome("/Users/test")
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := Render(PlatformMacOS, testConfig(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || artifacts[0].Path != paths.LaunchAgent {
		t.Fatalf("artifacts = %+v, want one LaunchAgent artifact", artifacts)
	}
	text := string(artifacts[0].Data)
	for _, want := range []string{
		"dev.pankaj.cdp.transcription",
		"/Users/test/.local/bin/cdp",
		"[::]:28765",
		"CDP_TRANSCRIPTION_HTTP_ADDRESS",
		"[::]:28766",
		"CDP_TRANSCRIPTION_PROVIDERS",
		"chatgpt-web",
		"CDP_TRANSCRIPTION_FIXTURE_DIR",
		"/synthetic-user/cdp-fixtures",
		"CDP_TRANSCRIPTION_PROBE_INTERVAL",
		"5m0s",
		"CDP_BROWSER_MODE",
		"headed",
		"CDP_BROWSER_URL",
		"http://localhost:9223",
		"DISPLAY",
		":0",
		"XAUTHORITY",
		"/Users/test/.Xauthority",
		"<key>RunAtLoad</key>",
		"<key>KeepAlive</key>",
		"transcription.error.log",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("LaunchAgent missing %q:\n%s", want, text)
		}
	}
	if artifacts[0].Mode != 0o600 {
		t.Fatalf("LaunchAgent mode = %o, want 600", artifacts[0].Mode)
	}
}

func TestRenderSystemdUnitSeparatesOwnerOnlyEnvironment(t *testing.T) {
	paths, err := PathsForHome("/synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := Render(PlatformLinux, testConfig(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 2 {
		t.Fatalf("artifact count = %d, want 2", len(artifacts))
	}
	unit := string(artifacts[0].Data)
	environment := string(artifacts[1].Data)
	for _, want := range []string{
		"ExecStart=\"/Users/test/.local/bin/cdp\" transcription serve",
		"EnvironmentFile=-" + paths.Environment,
		"Restart=always",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("systemd unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(environment, "CDP_TRANSCRIPTION_API_TOKEN") {
		t.Fatalf("environment file contains removed bearer-token configuration: %s", environment)
	}
	for _, want := range []string{
		`CDP_TRANSCRIPTION_PROVIDERS="chatgpt-web"`,
		`CDP_TRANSCRIPTION_AUTH_REFRESH_MODE="local"`,
		`CDP_TRANSCRIPTION_AUTH_REFRESH_ENABLED="true"`,
		`CDP_TRANSCRIPTION_AUTH_REFRESH_OFFSET="4m0s"`,
		`CDP_TRANSCRIPTION_PROBE_INTERVAL="5m0s"`,
		`CDP_TRANSCRIPTION_FIXTURE_DIR="/synthetic-user/cdp-fixtures"`,
		`CDP_BROWSER_MODE="headed"`,
		`CDP_BROWSER_URL="http://localhost:9223"`,
		`CDP_ALLOW_OVER_BUDGET="true"`,
		`DISPLAY=":0"`,
		`XAUTHORITY="/Users/test/.Xauthority"`,
	} {
		if !strings.Contains(environment, want) {
			t.Fatalf("environment file missing %q: %s", want, environment)
		}
	}
	if artifacts[1].Mode != 0o600 {
		t.Fatalf("environment mode = %o, want 600", artifacts[1].Mode)
	}
}

func TestExternalAuthModeRequiresAndRendersDisabledLocalRefresh(t *testing.T) {
	paths, err := PathsForHome("/synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	config := testConfig()
	config.AuthRefreshMode = transcriptionapi.AuthRefreshModeExternal
	if err := config.Validate(); err == nil {
		t.Fatal("external auth owner accepted a local refresh schedule")
	}
	config.AuthRefreshInterval = 0
	config.AuthRefreshOffset = 0
	artifacts, err := Render(PlatformLinux, config, paths)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(artifacts[1].Data), `CDP_TRANSCRIPTION_AUTH_REFRESH_MODE="external"`) {
		t.Fatalf("environment file omitted external auth ownership: %s", artifacts[1].Data)
	}
}

func TestRenderDisablesAuthRefreshOnlyWithZeroInterval(t *testing.T) {
	paths, err := PathsForHome("/synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	config := testConfig()
	config.AuthRefreshInterval = 0
	config.AuthRefreshOffset = 0
	config.AuthRefreshEnabled = true
	artifacts, err := Render(PlatformLinux, config, paths)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(artifacts[1].Data), `CDP_TRANSCRIPTION_AUTH_REFRESH_ENABLED="false"`) {
		t.Fatalf("environment file did not honor zero auth refresh interval: %s", artifacts[1].Data)
	}
}

func TestValidateRejectsAuthRefreshOffsetWithoutSchedule(t *testing.T) {
	config := testConfig()
	config.AuthRefreshInterval = 0
	config.AuthRefreshOffset = time.Minute
	if err := config.Validate(); err == nil {
		t.Fatal("nonzero auth refresh offset without a recurring schedule was accepted")
	}
}

func TestRenderPropagatesTLSFilesToNativeServiceEnvironment(t *testing.T) {
	paths, err := PathsForHome("/synthetic-user")
	if err != nil {
		t.Fatal(err)
	}
	config := testConfig()
	config.TLSCertFile = "/synthetic-user/.cdp-cli/tls/transcription.crt"
	config.TLSKeyFile = "/synthetic-user/.cdp-cli/tls/transcription.key"

	macArtifacts, err := Render(PlatformMacOS, config, paths)
	if err != nil {
		t.Fatal(err)
	}
	macText := string(macArtifacts[0].Data)
	for _, want := range []string{config.TLSCertFile, config.TLSKeyFile, "CDP_TRANSCRIPTION_TLS_CERT", "CDP_TRANSCRIPTION_TLS_KEY"} {
		if !strings.Contains(macText, want) {
			t.Fatalf("LaunchAgent missing TLS value %q:\n%s", want, macText)
		}
	}

	linuxArtifacts, err := Render(PlatformLinux, config, paths)
	if err != nil {
		t.Fatal(err)
	}
	linuxEnvironment := string(linuxArtifacts[1].Data)
	for _, want := range []string{`CDP_TRANSCRIPTION_TLS_CERT="` + config.TLSCertFile + `"`, `CDP_TRANSCRIPTION_TLS_KEY="` + config.TLSKeyFile + `"`} {
		if !strings.Contains(linuxEnvironment, want) {
			t.Fatalf("systemd environment missing TLS value %q:\n%s", want, linuxEnvironment)
		}
	}
}

func TestRenderSystemLinuxServiceUsesSystemScopeAndRestartAlways(t *testing.T) {
	paths := PathsForSystem()
	artifacts, err := Render(PlatformLinux, testConfig(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 2 {
		t.Fatalf("artifact count = %d, want 2", len(artifacts))
	}
	unit := string(artifacts[0].Data)
	for _, want := range []string{
		"After=network-online.target",
		"User=cdp",
		"Group=cdp",
		"Environment=HOME=/var/lib/cdp-cli",
		"Environment=XDG_CONFIG_HOME=/var/lib/cdp-cli/.config",
		"Restart=always",
		"WantedBy=multi-user.target",
		"/etc/cdp-cli/transcription.env",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("system service unit missing %q:\n%s", want, unit)
		}
	}
	if artifacts[0].Path != "/etc/systemd/system/cdp-transcription.service" {
		t.Fatalf("unit path = %q, want system unit path", artifacts[0].Path)
	}
	if artifacts[1].Path != "/etc/cdp-cli/transcription.env" {
		t.Fatalf("environment path = %q, want system environment path", artifacts[1].Path)
	}
	if artifacts[1].Mode != 0o640 {
		t.Fatalf("system environment mode = %o, want 640", artifacts[1].Mode)
	}
}
