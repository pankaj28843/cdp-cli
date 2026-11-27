package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/artifacts"
	"github.com/pankaj28843/cdp-cli/internal/browser"
	"github.com/pankaj28843/cdp-cli/internal/config"
	"github.com/pankaj28843/cdp-cli/internal/daemon"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type commandInfo struct {
	Name     string        `json:"name"`
	Use      string        `json:"use"`
	Short    string        `json:"short,omitempty"`
	Aliases  []string      `json:"aliases,omitempty"`
	Examples []string      `json:"examples,omitempty"`
	Flags    []flagInfo    `json:"flags,omitempty"`
	Children []commandInfo `json:"children,omitempty"`
}

type flagInfo struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default,omitempty"`
	Usage     string `json:"usage"`
}

func (a *app) newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print verifiable build provenance",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContext(cmd)
			defer cancel()

			build := normalizedBuildInfo(a.build)
			return a.render(ctx, buildVersionText(build), build)
		},
	}
}

func buildVersionText(build BuildInfo) string {
	return fmt.Sprintf("cdp %s (%s build; commit %s; date %s; source %s)", build.Version, build.Provenance, build.Commit, build.Date, build.SourceState)
}

var (
	semanticVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)
	fullCommitPattern      = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

func normalizedBuildInfo(build BuildInfo) BuildInfo {
	build.Version = strings.TrimSpace(build.Version)
	build.Commit = strings.TrimSpace(build.Commit)
	build.Date = strings.TrimSpace(build.Date)
	if build.Version == "" {
		build.Version = "dev"
	}
	if build.Commit == "" {
		build.Commit = "unknown"
	}
	if build.Date == "" {
		build.Date = "unknown"
	}
	_, dateErr := time.Parse(time.RFC3339, build.Date)
	valid := semanticVersionPattern.MatchString(build.Version) && fullCommitPattern.MatchString(build.Commit) && dateErr == nil
	if build.Verified && valid {
		build.Provenance = "managed"
		build.SourceState = "clean"
		if build.Dirty {
			build.SourceState = "dirty"
		}
		return build
	}
	build.Verified = false
	build.Provenance = "unverified"
	build.SourceState = "unverified"
	return build
}

func (a *app) newDescribeCommand() *cobra.Command {
	var commandPath string
	cmd := &cobra.Command{
		Use:   "describe",
		Short: "Describe the command tree as JSON for agents",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContext(cmd)
			defer cancel()

			target := a.root
			if commandPath != "" {
				var err error
				target, err = findCommand(a.root, commandPath)
				if err != nil {
					return err
				}
			}

			data := map[string]any{
				"ok":       true,
				"commands": describeCommand(target),
				"globals":  visiblePersistentFlagNames(a.root),
			}
			return a.render(ctx, "Use --json to print the command tree.", data)
		},
	}
	cmd.Flags().StringVar(&commandPath, "command", "", "describe one command path, such as 'daemon status'")
	return cmd
}

func visiblePersistentFlagNames(root *cobra.Command) []string {
	names := []string{}
	if root == nil {
		return names
	}
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if !flag.Hidden {
			names = append(names, "--"+flag.Name)
		}
	})
	sort.Strings(names)
	return names
}

func (a *app) newDoctorCommand() *cobra.Command {
	var checkName string
	var capabilities bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Run local readiness checks",
		Long:  "Run readiness checks for the CLI, selected browser connection, and daemon path.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if capabilities {
				ctx, cancel := a.commandContext(cmd)
				defer cancel()
				rows := capabilityCatalog()
				readiness := agentReadiness(rows)
				lines := make([]string, 0, len(rows))
				for _, row := range rows {
					lines = append(lines, fmt.Sprintf("%s\t%s", capabilityString(row, "name"), capabilityString(row, "status")))
				}
				return a.render(ctx, strings.Join(lines, "\n"), map[string]any{
					"ok":              true,
					"capabilities":    rows,
					"agent_readiness": readiness,
					"bootstrap_path":  readiness["bootstrap_path"],
					"next_commands":   readiness["next_commands"],
				})
			}

			probeCtx, probeCancel := a.browserCommandContext(cmd)
			defer probeCancel()

			probe, err := a.browserProbe(probeCtx)
			if err != nil {
				return commandError(
					"invalid_browser_url",
					"usage",
					err.Error(),
					ExitUsage,
					[]string{"cdp doctor --browser-url <browser-url> --json"},
				)
			}
			browserStatus := browserDoctorStatus(a.opts.autoConnect, &probe)
			statusCtx, statusCancel := a.browserCommandContext(cmd)
			defer statusCancel()
			daemonStatus := a.daemonStatus(statusCtx, probe)
			processesByMode := a.daemonProcessesByMode(statusCtx)
			daemonCheckStatus := daemonDoctorStatus(daemonStatus.State)
			browserMessage := probe.Message
			browserRemediation := probe.RemediationCommands
			browserDetails := any(probe)
			daemonHealth := healthMap(daemonStatus.Health)
			if daemonStatus.State == "running" && doctorStatusFromHealth(daemonHealth) == "pass" {
				browserStatus = "pass"
				browserMessage = "selected-mode daemon is healthy; browser commands use the daemon runtime"
				browserRemediation = daemonStatus.NextCommands
				browserDetails = daemonStatus
			} else if a.opts.autoConnect && daemonStatus.State == "running" {
				browserStatus = "pass"
				browserMessage = "daemon keepalive process is running; active browser probing was skipped"
				browserRemediation = daemonStatus.NextCommands
				browserDetails = daemonStatus
			}
			checks := []map[string]any{
				{"name": "cli", "status": "pass", "message": "command scaffold is installed"},
				{
					"name":              "daemon",
					"status":            daemonCheckStatus,
					"state":             daemonStatus.State,
					"message":           daemonStatus.Message,
					"connection_mode":   daemonStatus.ConnectionMode,
					"processes_by_mode": processesByMode,
					"details":           daemonStatus,
				},
			}
			checks = append(checks, map[string]any{
				"name":                 "browser_debug_endpoint",
				"status":               browserStatus,
				"message":              browserMessage,
				"connection_mode":      a.connectionMode(),
				"requires_user_allow":  a.opts.autoConnect,
				"default_profile_flow": a.opts.autoConnect,
				"details":              browserDetails,
				"remediation_commands": browserRemediation,
			})
			if checkName == "" || checkName == "browser-health" || checkName == "browser-budget" {
				health := healthMap(daemonStatus.Health)
				if checkName == "" || checkName == "browser-health" {
					checks = append(checks, map[string]any{
						"name":            "browser-health",
						"status":          doctorStatusFromHealth(health),
						"state":           fmt.Sprint(health["state"]),
						"message":         browserHealthMessage(health),
						"connection_mode": a.connectionMode(),
						"details":         health,
						"next_commands":   safeDiagnosticCommands(),
					})
				}
				if checkName == "" || checkName == "browser-budget" {
					checks = append(checks, map[string]any{
						"name":            "browser-budget",
						"status":          doctorStatusFromBudgetHealth(health),
						"state":           fmt.Sprint(health["state"]),
						"message":         browserBudgetMessage(health),
						"connection_mode": a.connectionMode(),
						"details":         health["resource_budget"],
						"health":          health,
						"next_commands":   []string{"cdp pages --json", "cdp page cleanup --workflow-created --close --json"},
					})
				}
			}
			if checkName == "" || checkName == "scheduled-tasks" {
				checks = append(checks, a.scheduledTasksDoctorCheck(statusCtx))
			}
			if checkName == "" || checkName == "headless-security" {
				checks = append(checks, a.headlessSecurityDoctorCheck(statusCtx))
			}
			if checkName != "" {
				checks = filterChecksByName(checks, checkName)
				if len(checks) == 0 {
					return commandError(
						"unknown_check",
						"usage",
						fmt.Sprintf("unknown doctor check %q", checkName),
						ExitUsage,
						[]string{"cdp doctor --json", "cdp doctor --check daemon --json"},
					)
				}
			}

			data := map[string]any{
				"ok":     checksOK(checks),
				"checks": checks,
			}
			human := fmt.Sprintf("cli: pass\ndaemon: %s\nbrowser: %s", daemonStatus.State, browserStatus)
			return a.render(statusCtx, human, data)
		},
	}
	cmd.Flags().StringVar(&checkName, "check", "", "only return one check by name")
	cmd.Flags().BoolVar(&capabilities, "capabilities", false, "report implemented and planned capability areas without probing Chrome")
	return cmd
}

func capabilityCatalog() []map[string]any {
	return []map[string]any{
		capabilityRow("connection", "implemented", "connection, daemon, doctor", []string{"cdp connection current --json", "cdp daemon status --json"}, []string{"cdp doctor --json"}),
		capabilityRow("target_discovery", "implemented", "targets, pages", []string{"cdp targets --json", "cdp pages --json"}, []string{"cdp doctor --check browser-budget --json"}),
		capabilityRow("page_control", "implemented", "page reload/back/forward/activate/close, open", []string{"cdp page select --url-contains example --json", "cdp page reload --target <target-id> --json"}, []string{"cdp pages --json"}),
		capabilityRow("page_inspection", "implemented", "eval, observe, text, html, snapshot, dom query, css inspect, layout overflow", []string{"cdp snapshot --json", "cdp eval 'document.title' --json", "cdp observe --help"}, []string{"cdp text body --json"}),
		capabilityRow("artifacts", "implemented", "screenshot", []string{"cdp screenshot --out tmp/page.png --json"}, []string{"cdp workflow debug-bundle --out-dir tmp/debug-bundle --json"}),
		capabilityRow("console", "implemented", "console, workflow console-errors", []string{"cdp console --errors --wait 1s --json"}, []string{"cdp workflow console-errors --wait 1s --json"}),
		capabilityRow("network", "implemented", "network, workflow network-failures", []string{"cdp network --wait 1s --json"}, []string{"cdp workflow network-failures --wait 1s --json"}),
		capabilityRow("storage", "implemented", "storage list/get/set/delete/clear/snapshot/diff, storage cookies", []string{"cdp storage list --json", "cdp storage snapshot --json"}, []string{"cdp storage cookies list --json"}),
		capabilityRow("raw_protocol", "implemented", "protocol metadata/domains/search/describe/exec", []string{"cdp protocol metadata --json", "cdp protocol search screenshot --json"}, []string{"cdp protocol exec Browser.getVersion --json"}),
		capabilityRow("input_automation", "implemented", "click, fill, select, check, uncheck, type, press, hover, drag", []string{"cdp form values --json"}, []string{"cdp click <selector> --json"}),
		capabilityRow("accessibility", "implemented", "a11y tree/find/node, workflow a11y", []string{"cdp a11y tree --json", "cdp a11y find --role button --json"}, []string{"cdp workflow a11y 'https://example.com' --json"}),
		capabilityRow("performance", "implemented", "perf summary, workflow perf, workflow page-load metrics", []string{"cdp perf summary --duration 1s --json"}, []string{"cdp workflow perf 'https://example.com' --wait 1s --trace tmp/perf.local.json --json"}),
		capabilityRow("memory", "implemented", "memory counters, heap snapshot artifact", []string{"cdp memory counters --json"}, []string{"cdp memory heap-snapshot --out tmp/heap.heapsnapshot --json"}),
		capabilityRow("advanced_storage", "implemented", "storage indexeddb, storage cache, storage service-workers", []string{"cdp storage indexeddb list --json", "cdp storage cache list --json", "cdp storage service-workers list --json"}, []string{"cdp storage snapshot --json"}),
		capabilityRow("emulation", "implemented", "viewport, media, color-scheme, permissions, user-agent, geolocation, timezone, locale, CPU throttling, network throttling, responsive audit", []string{"cdp emulate viewport --help", "cdp emulate media --help", "cdp emulate color-scheme --help", "cdp permissions grant --help", "cdp permissions set --help", "cdp permissions reset --help", "cdp emulate user-agent --help", "cdp emulate geolocation --help", "cdp emulate timezone --help", "cdp emulate locale --help", "cdp emulate cpu --help", "cdp emulate network --help"}, []string{"cdp workflow responsive-audit 'https://example.com' --json", "cdp emulate network --preset slow-3g --json"}),
	}
}

func capabilityRow(name, status, commands string, verifyCommands, evidenceCommands []string) map[string]any {
	return map[string]any{
		"name":              name,
		"status":            status,
		"commands":          commands,
		"verify_commands":   verifyCommands,
		"evidence_commands": evidenceCommands,
	}
}

func capabilityString(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func agentReadiness(capabilities []map[string]any) map[string]any {
	implemented := 0
	planned := 0
	for _, capability := range capabilities {
		switch capabilityString(capability, "status") {
		case "implemented":
			implemented++
		case "planned":
			planned++
		}
	}
	bootstrapPath := agentBootstrapPath()
	return map[string]any{
		"status":         "ready",
		"mode":           "daemon_first_cli",
		"implemented":    implemented,
		"planned":        planned,
		"safe_default":   "passive diagnostics avoid active Chrome approval prompts unless --active-browser-probe is supplied",
		"bootstrap_path": bootstrapPath,
		"next_commands":  bootstrapPath["validate_commands"],
		"browser_commands": []string{
			"cdp pages --json",
			"cdp open https://example.com --json",
			"cdp snapshot --json",
			"cdp workflow debug-bundle --out-dir tmp/debug-bundle --json",
		},
	}
}

func agentBootstrapPath() map[string]any {
	return map[string]any{
		"setup_commands": []string{
			"cdp --help",
			"cdp version --json",
			"cdp describe --json",
			"cdp doctor --capabilities --json",
		},
		"validate_commands": []string{
			"cdp doctor --json",
			"cdp daemon status --json",
			"cdp doctor --check daemon --json",
			"cdp doctor --check scheduled-tasks --json",
			"cdp doctor --check headless-security --json",
			"cdp doctor --check browser-health --json",
			"cdp daemon health --json",
			"cdp cron status --json",
			"cdp pages --json",
		},
		"recover_commands": []string{
			"cdp daemon status --json",
			"cdp doctor --check daemon --json",
			"cdp doctor --check headless-security --json",
			"cdp doctor --check browser-health --json",
			"cdp daemon health --json",
			"cdp daemon logs --tail 50 --json",
			"cdp cron diff --json",
		},
		"stop_signals": []string{
			"human_required",
			"agent_should_stop",
			"permission_pending",
			"unhealthy",
		},
	}
}

type crontabSummary struct {
	EntryCount                                  int
	HasDaemonKeepalive                          bool
	HasHeadedDaemonKeepalive                    bool
	HasHeadlessDaemonKeepalive                  bool
	HasPagesPollingKeepalive                    bool
	HasHeadedPagesPolling                       bool
	HasHeadlessPagesPolling                     bool
	PagesPollingCount                           int
	HasPageCleanup                              bool
	HasModeExplicitPageCleanup                  bool
	HasAmbiguousPageCleanup                     bool
	HasUnflockedCDPTask                         bool
	ExpectedManagedTaskIDs                      []string
	InstalledManagedTaskIDs                     []string
	MissingManagedTaskIDs                       []string
	StaleManagedTaskIDs                         []string
	BlockedManagedTaskIDs                       []string
	HasManagedProcessSweep                      bool
	HasHeadlessLaunchWithoutManagedProcessSweep bool
	TaskStatuses                                []cronTaskStatus
}

func (a *app) scheduledTasksDoctorCheck(ctx context.Context) map[string]any {
	output, err := readUserCrontab(ctx)
	available := !isCrontabMissing(err)
	outputTruncated := errors.Is(err, errExternalProcessOutputTooLarge)
	parsedOutput := output
	if outputTruncated {
		// A partial crontab is not a trustworthy basis for task classification.
		parsedOutput = ""
	}
	summary := summarizeCrontab(parsedOutput)
	check := scheduledTasksStatusForSummary(available, err, summary)
	details, _ := check["details"].(map[string]any)
	if details == nil {
		return check
	}
	store, storeErr := a.stateStore()
	if storeErr != nil {
		return check
	}
	details["last_run_artifacts"] = cronLastRunArtifacts(store.Dir)
	details["last_cleanup"] = loadArtifactRetentionSummary(store.Dir)
	details["command_output_truncated"] = outputTruncated
	policyOpts := defaultCronRenderOptions()
	if cfg, cfgErr := config.Load(a.opts.config); cfgErr == nil {
		if cfg.Artifacts.Retention > 0 {
			policyOpts.ArtifactRetention = cfg.Artifacts.Retention
		}
		if cfg.Artifacts.MaxLogSizeBytes > 0 {
			policyOpts.MaxLogSizeBytes = cfg.Artifacts.MaxLogSizeBytes
			policyOpts.MaxLogSize = artifacts.FormatByteSize(cfg.Artifacts.MaxLogSizeBytes)
		}
	}
	details["artifact_policy"] = cronArtifactPolicy(policyOpts)
	effectiveTasks := managedCronTasks(policyOpts)
	effectiveStatuses := cronTaskStatuses(extractCronManagedBlock(parsedOutput).Entries, effectiveTasks)
	details["expected_managed_task_ids"] = cronTaskIDs(effectiveTasks)
	details["installed_managed_task_ids"] = cronTaskIDsByStatus(effectiveStatuses, "installed", "stale", "blocked")
	details["missing_managed_task_ids"] = cronTaskIDsByStatus(effectiveStatuses, "missing")
	details["stale_managed_task_ids"] = cronTaskIDsByStatus(effectiveStatuses, "stale")
	details["blocked_managed_task_ids"] = cronTaskIDsByStatus(effectiveStatuses, "blocked")
	details["tasks"] = cronTaskStatusSliceOrEmpty(effectiveStatuses)
	installedBlock := extractCronManagedBlock(parsedOutput)
	matchesCurrentPolicy := installedBlock.Installed && normalizeCronBlock(installedBlock.Text) == normalizeCronBlock(managedCronBlock(policyOpts))
	details["matches_current_policy"] = matchesCurrentPolicy
	if installedBlock.Installed && !matchesCurrentPolicy && check["status"] == "pass" {
		check["status"] = "warn"
		check["message"] = "cdp managed cron block does not match the current retention and task policy"
	}
	if lifecycle, lifecycleErr := browser.ReconcileManagedProcesses(ctx, store.Dir, browser.ManagedProcessReconcileOptions{ReadOnly: true}); lifecycleErr == nil {
		details["managed_processes"] = lifecycle
	} else {
		details["managed_processes"] = map[string]any{"checked": true, "state": "error", "reason": lifecycleErr.Error()}
	}
	return check
}

func scheduledTasksStatusForSummary(available bool, err error, summary crontabSummary) map[string]any {
	status := "pass"
	message := "user crontab includes cdp daemon keepalive"
	if !available {
		status = "pending"
		message = "crontab command is not available on PATH"
	} else if errors.Is(err, errExternalProcessOutputTooLarge) {
		status = "warn"
		message = "current user crontab could not be inspected because command output exceeded the safety bound"
	} else if err != nil && summary.EntryCount == 0 {
		status = "pending"
		message = "current user crontab has no cdp entries"
	} else if summary.HasPagesPollingKeepalive {
		status = "warn"
		message = "current user crontab uses cdp pages polling; install managed daemon keepalive instead"
	} else if !summary.HasDaemonKeepalive {
		if summary.EntryCount == 0 {
			status = "pending"
			message = "current user crontab has no cdp entries"
		} else {
			status = "warn"
			message = "current user crontab has cdp entries but no daemon keepalive task"
		}
	} else if summary.HasHeadlessLaunchWithoutManagedProcessSweep {
		status = "warn"
		message = "current user crontab has launch-capable headless tasks without managed process sweep"
	} else if !summary.HasPageCleanup {
		status = "warn"
		message = "current user crontab has cdp daemon keepalive but no page cleanup task"
	} else if summary.HasAmbiguousPageCleanup {
		status = "warn"
		message = "current user crontab has page cleanup task without explicit browser mode"
	} else if summary.HasUnflockedCDPTask {
		status = "warn"
		message = "current user crontab has cdp daemon or cleanup tasks without exclusive locking"
	} else {
		message = "user crontab includes exclusively locked cdp daemon maintenance/keepalive and mode-explicit cleanup"
	}
	return map[string]any{
		"name":    "scheduled-tasks",
		"status":  status,
		"message": message,
		"details": map[string]any{
			"source":                                            "crontab -l",
			"user_level":                                        true,
			"crontab_available":                                 available,
			"command_output_truncated":                          errors.Is(err, errExternalProcessOutputTooLarge),
			"cdp_entries_count":                                 summary.EntryCount,
			"has_daemon_keepalive":                              summary.HasDaemonKeepalive,
			"has_headed_daemon_keepalive":                       summary.HasHeadedDaemonKeepalive,
			"has_headless_daemon_keepalive":                     summary.HasHeadlessDaemonKeepalive,
			"has_pages_polling_keepalive":                       summary.HasPagesPollingKeepalive,
			"has_headed_pages_polling":                          summary.HasHeadedPagesPolling,
			"has_headless_pages_polling":                        summary.HasHeadlessPagesPolling,
			"pages_polling_count":                               summary.PagesPollingCount,
			"has_page_cleanup":                                  summary.HasPageCleanup,
			"has_mode_explicit_page_cleanup":                    summary.HasModeExplicitPageCleanup,
			"has_ambiguous_page_cleanup":                        summary.HasAmbiguousPageCleanup,
			"has_unflocked_cdp_task":                            summary.HasUnflockedCDPTask,
			"expected_managed_task_ids":                         stringSliceOrEmpty(summary.ExpectedManagedTaskIDs),
			"installed_managed_task_ids":                        stringSliceOrEmpty(summary.InstalledManagedTaskIDs),
			"missing_managed_task_ids":                          stringSliceOrEmpty(summary.MissingManagedTaskIDs),
			"stale_managed_task_ids":                            stringSliceOrEmpty(summary.StaleManagedTaskIDs),
			"blocked_managed_task_ids":                          stringSliceOrEmpty(summary.BlockedManagedTaskIDs),
			"tasks":                                             cronTaskStatusSliceOrEmpty(summary.TaskStatuses),
			"has_managed_process_sweep":                         summary.HasManagedProcessSweep,
			"has_headless_launch_without_managed_process_sweep": summary.HasHeadlessLaunchWithoutManagedProcessSweep,
		},
		"next_commands": []string{
			"cdp cron status --json",
			"cdp cron diff --json",
			"cdp cron install --json",
			"cdp --browser-mode headless daemon maintenance --dry-run --json",
			"cdp cron remove --json",
			"cdp doctor --check scheduled-tasks --json",
		},
	}
}

func summarizeCrontab(text string) crontabSummary {
	var summary crontabSummary
	tasks := managedCronTasks(defaultCronRenderOptions())
	taskStatuses := cronTaskStatuses(extractCronManagedBlock(text).Entries, tasks)
	summary.TaskStatuses = taskStatuses
	summary.ExpectedManagedTaskIDs = cronTaskIDs(tasks)
	summary.InstalledManagedTaskIDs = cronTaskIDsByStatus(taskStatuses, "installed", "stale", "blocked")
	summary.MissingManagedTaskIDs = cronTaskIDsByStatus(taskStatuses, "missing")
	summary.StaleManagedTaskIDs = cronTaskIDsByStatus(taskStatuses, "stale")
	summary.BlockedManagedTaskIDs = cronTaskIDsByStatus(taskStatuses, "blocked")
	for _, taskStatus := range taskStatuses {
		if taskStatus.Installed {
			switch taskStatus.ID {
			case cronTaskHeadedDaemonKeepalive:
				summary.HasDaemonKeepalive = true
				summary.HasHeadedDaemonKeepalive = true
			case cronTaskHeadlessMaintenance:
				summary.HasDaemonKeepalive = true
				summary.HasHeadlessDaemonKeepalive = true
				summary.HasPageCleanup = true
				summary.HasModeExplicitPageCleanup = true
			}
		}
		if taskStatus.RequiresManagedProcessSweep && taskStatus.ManagedProcessSweepInstalled {
			summary.HasManagedProcessSweep = true
		}
		if taskStatus.Status == "blocked" {
			summary.HasHeadlessLaunchWithoutManagedProcessSweep = true
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.Contains(line, "grep cdp") {
			continue
		}
		if !strings.Contains(line, "cdp ") && !strings.HasSuffix(line, "/cdp") {
			continue
		}
		summary.EntryCount++
		mode := scheduledTaskBrowserMode(line)
		if strings.Contains(line, cronManagedProcessSweepFlag) {
			summary.HasManagedProcessSweep = true
		}
		if scheduledTaskContainsCDPCommand(line, "cron", "heal", "headed") {
			summary.HasDaemonKeepalive = true
			if !scheduledTaskUsesFlock(line) {
				summary.HasUnflockedCDPTask = true
			}
			summary.HasHeadedDaemonKeepalive = true
		}
		if scheduledTaskContainsCDPCommand(line, "daemon", "maintenance") {
			summary.HasDaemonKeepalive = true
			summary.HasPageCleanup = true
			summary.HasManagedProcessSweep = true
			if !scheduledTaskUsesFlock(line) {
				summary.HasUnflockedCDPTask = true
			}
			if mode == "headless" {
				summary.HasHeadlessDaemonKeepalive = true
				summary.HasModeExplicitPageCleanup = true
			} else {
				summary.HasAmbiguousPageCleanup = true
			}
		}
		if scheduledTaskContainsCDPCommand(line, "daemon", "keepalive") {
			summary.HasDaemonKeepalive = true
			if !scheduledTaskUsesFlock(line) {
				summary.HasUnflockedCDPTask = true
			}
			switch mode {
			case "headed":
				summary.HasHeadedDaemonKeepalive = true
			case "headless":
				summary.HasHeadlessDaemonKeepalive = true
			}
			if mode == "headless" && !strings.Contains(line, cronManagedProcessSweepFlag) {
				summary.HasHeadlessLaunchWithoutManagedProcessSweep = true
			}
		}
		if scheduledTaskContainsCDPCommand(line, "daemon", "health-check") {
			if mode == "headless" && !strings.Contains(line, cronManagedProcessSweepFlag) {
				summary.HasHeadlessLaunchWithoutManagedProcessSweep = true
			}
		}
		if scheduledTaskContainsCDPCommand(line, "pages") {
			summary.HasPagesPollingKeepalive = true
			summary.PagesPollingCount++
			if !scheduledTaskUsesFlock(line) {
				summary.HasUnflockedCDPTask = true
			}
			switch mode {
			case "headed":
				summary.HasHeadedPagesPolling = true
			case "headless":
				summary.HasHeadlessPagesPolling = true
			}
		}
		if scheduledTaskContainsCDPCommand(line, "page", "cleanup") {
			summary.HasPageCleanup = true
			if !scheduledTaskUsesFlock(line) {
				summary.HasUnflockedCDPTask = true
			}
			if mode == "" {
				summary.HasAmbiguousPageCleanup = true
			} else {
				summary.HasModeExplicitPageCleanup = true
			}
		}
	}
	return summary
}

func scheduledTaskContainsCDPCommand(line string, words ...string) bool {
	fields := strings.Fields(line)
	seenCDP := false
	for _, field := range fields {
		if field == "cdp" || strings.HasSuffix(field, "/cdp") {
			seenCDP = true
			break
		}
	}
	if !seenCDP {
		return false
	}
	return strings.Contains(line, strings.Join(words, " "))
}

func scheduledTaskUsesFlock(line string) bool {
	if scheduledTaskContainsCDPCommand(line, "cron", "run") {
		return true
	}
	fields := strings.Fields(line)
	for _, field := range fields {
		if field == "flock" || strings.HasSuffix(field, "/flock") {
			return true
		}
	}
	return false
}

func scheduledTaskBrowserMode(line string) string {
	fields := strings.Fields(line)
	for i, field := range fields {
		field = strings.Trim(field, "'\"")
		if strings.HasPrefix(field, "CDP_BROWSER_MODE=") {
			return normalizeScheduledTaskBrowserMode(strings.TrimPrefix(field, "CDP_BROWSER_MODE="))
		}
		if strings.HasPrefix(field, "--browser-mode=") {
			return normalizeScheduledTaskBrowserMode(strings.TrimPrefix(field, "--browser-mode="))
		}
		if strings.HasPrefix(field, "--browserMode=") {
			return normalizeScheduledTaskBrowserMode(strings.TrimPrefix(field, "--browserMode="))
		}
		if (field == "--browser-mode" || field == "--browserMode") && i+1 < len(fields) {
			return normalizeScheduledTaskBrowserMode(fields[i+1])
		}
	}
	return ""
}

func normalizeScheduledTaskBrowserMode(value string) string {
	value = strings.Trim(strings.TrimSpace(value), "'\"")
	if value == "headed" || value == "headless" {
		return value
	}
	return ""
}

type headlessSecurityDetails struct {
	ProfileDir             string   `json:"profile_dir"`
	MetadataPath           string   `json:"metadata_path"`
	RuntimePath            string   `json:"runtime_path"`
	ProfileExists          bool     `json:"profile_exists"`
	MetadataExists         bool     `json:"metadata_exists"`
	RuntimeExists          bool     `json:"runtime_exists"`
	ProfileOwnerOnly       bool     `json:"profile_owner_only"`
	MetadataOwnerOnly      bool     `json:"metadata_owner_only"`
	RuntimeOwnerOnly       bool     `json:"runtime_owner_only"`
	LoopbackEndpoint       bool     `json:"loopback_endpoint"`
	ManagedProfileSelected bool     `json:"managed_profile_selected"`
	ModeMatches            bool     `json:"mode_matches"`
	SeedStrategy           string   `json:"seed_strategy,omitempty"`
	DebuggingPort          string   `json:"debugging_port,omitempty"`
	Reasons                []string `json:"reasons,omitempty"`
}

func (a *app) headlessSecurityDoctorCheck(ctx context.Context) map[string]any {
	store, err := a.stateStore()
	if err != nil {
		return headlessSecurityCheck("fail", "state directory is unavailable", headlessSecurityDetails{Reasons: []string{err.Error()}})
	}
	details := headlessSecurityDetails{
		ProfileDir:   browser.ManagedProfileDir(store.Dir),
		MetadataPath: browser.ManagedMetadataPath(store.Dir),
		RuntimePath:  daemon.RuntimePathForMode(store.Dir, "headless"),
	}
	profileInfo, profileExists, profileErr := statPath(details.ProfileDir)
	metadataInfo, metadataExists, metadataErr := statPath(details.MetadataPath)
	runtimeInfo, runtimeExists, runtimeErr := statPath(details.RuntimePath)
	details.ProfileExists = profileExists
	details.MetadataExists = metadataExists
	details.RuntimeExists = runtimeExists
	details.ProfileOwnerOnly = profileExists && ownerOnlyMode(profileInfo, 0o700)
	details.MetadataOwnerOnly = metadataExists && ownerOnlyMode(metadataInfo, 0o600)
	details.RuntimeOwnerOnly = runtimeExists && ownerOnlyMode(runtimeInfo, 0o600)

	if profileErr != nil {
		details.Reasons = append(details.Reasons, "profile_stat_failed")
	}
	if metadataErr != nil {
		details.Reasons = append(details.Reasons, "metadata_stat_failed")
	}
	if runtimeErr != nil {
		details.Reasons = append(details.Reasons, "runtime_stat_failed")
	}
	metadata, hasMetadata, err := browser.LoadManagedMetadata(store.Dir)
	if err != nil {
		details.Reasons = append(details.Reasons, "metadata_unreadable")
	} else if hasMetadata {
		details.ModeMatches = metadata.BrowserMode == "headless"
		details.ManagedProfileSelected = filepath.Clean(metadata.UserDataDir) == filepath.Clean(details.ProfileDir)
		details.SeedStrategy = metadata.ProfileSeedStrategy
		details.DebuggingPort = metadata.DebuggingPort
		details.LoopbackEndpoint = validLoopbackPort(metadata.DebuggingPort)
		if !details.ModeMatches {
			details.Reasons = append(details.Reasons, "metadata_browser_mode_mismatch")
		}
		if !details.ManagedProfileSelected {
			details.Reasons = append(details.Reasons, "metadata_user_data_dir_not_managed")
		}
		if !browser.SupportedProfileSeedStrategy(metadata.ProfileSeedStrategy) {
			details.Reasons = append(details.Reasons, "metadata_seed_strategy_unsupported")
		}
		if strings.TrimSpace(metadata.DebuggingPort) != "" && !details.LoopbackEndpoint {
			details.Reasons = append(details.Reasons, "debugging_port_not_loopback")
		}
	} else {
		details.Reasons = append(details.Reasons, "managed_metadata_missing")
	}

	runtime, hasRuntime, err := daemon.LoadRuntimeForMode(ctx, store.Dir, "headless")
	if err != nil {
		details.Reasons = append(details.Reasons, "runtime_unreadable")
	} else if hasRuntime {
		if strings.TrimSpace(runtime.BrowserMode) != "" && runtime.BrowserMode != "headless" {
			details.Reasons = append(details.Reasons, "runtime_browser_mode_mismatch")
		}
		if strings.TrimSpace(runtime.UserDataDir) != "" && filepath.Clean(runtime.UserDataDir) != filepath.Clean(details.ProfileDir) {
			details.Reasons = append(details.Reasons, "runtime_user_data_dir_not_managed")
		}
	}

	if profileErr != nil || metadataErr != nil || runtimeErr != nil || err != nil {
		return headlessSecurityCheck("fail", "headless security state could not be inspected", details)
	}
	if !profileExists && !metadataExists && !runtimeExists {
		return headlessSecurityCheck("pending", "managed headless runtime has not been seeded or started", details)
	}
	if (profileExists && !details.ProfileOwnerOnly) || (metadataExists && !details.MetadataOwnerOnly) || (runtimeExists && !details.RuntimeOwnerOnly) {
		return headlessSecurityCheck("fail", "managed headless files are not owner-only", details)
	}
	if hasMetadata && (!details.ModeMatches || !details.ManagedProfileSelected || !browser.SupportedProfileSeedStrategy(details.SeedStrategy) || (strings.TrimSpace(details.DebuggingPort) != "" && !details.LoopbackEndpoint)) {
		return headlessSecurityCheck("fail", "managed headless metadata violates security invariants", details)
	}
	if len(details.Reasons) > 0 {
		return headlessSecurityCheck("warn", "managed headless security metadata is incomplete", details)
	}
	return headlessSecurityCheck("pass", "managed headless profile and runtime metadata are owner-only and loopback-scoped", details)
}

func headlessSecurityCheck(status, message string, details headlessSecurityDetails) map[string]any {
	return map[string]any{
		"name":          "headless-security",
		"status":        status,
		"message":       message,
		"browser_mode":  "headless",
		"details":       details,
		"next_commands": headlessSecurityCommands(),
	}
}

func headlessSecurityCommands() []string {
	return []string{
		"cdp --browser-mode headless browser profile status --json",
		"cdp --browser-mode headless browser profile seed --strategy managed --json",
		"cdp --browser-mode headless browser profile seed --strategy copy-default --if-older-than 6h --json",
		"cdp --browser-mode headless daemon status --json",
		"cdp --browser-mode headless daemon keepalive --repair --json",
	}
}

func statPath(path string) (os.FileInfo, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return info, true, nil
}

func ownerOnlyMode(info os.FileInfo, want os.FileMode) bool {
	if info == nil {
		return false
	}
	return info.Mode().Perm() == want
}

func validLoopbackPort(port string) bool {
	port = strings.TrimSpace(port)
	if port == "" {
		return true
	}
	return browser.ValidateLoopbackEndpoint("ws://127.0.0.1:"+port+"/devtools/browser/check") == nil
}

func filterChecksByName(checks []map[string]any, name string) []map[string]any {
	filtered := make([]map[string]any, 0, len(checks))
	for _, check := range checks {
		if check["name"] == name {
			filtered = append(filtered, check)
		}
	}
	return filtered
}

func browserDoctorStatus(autoConnect bool, probe *browser.ProbeResult) string {
	switch probe.State {
	case "cdp_available":
		return "pass"
	case "not_configured", "permission_pending", "active_probe_skipped":
		return "pending"
	case "listening_not_cdp", "missing_browser_websocket", "invalid_response":
		if autoConnect && probe.State == "listening_not_cdp" {
			probe.Message = "auto-connect endpoint is listening, but a CDP session is not established yet"
			return "pending"
		}
		return "warn"
	case "stale_state":
		return "warn"
	default:
		return "fail"
	}
}

func daemonDoctorStatus(state string) string {
	switch state {
	case "connected", "running":
		return "pass"
	case "not_running", "permission_pending", "passive":
		return "pending"
	case "chrome_unavailable", "disconnected", "stale_state":
		return "warn"
	default:
		return "pending"
	}
}

func healthMap(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{"state": "unknown", "reasons": []string{"health_unavailable"}}
}

func doctorStatusFromHealth(health map[string]any) string {
	switch fmt.Sprint(health["state"]) {
	case "healthy":
		return "pass"
	case "permission_pending", "passive_no_process", "not_running", "unknown":
		return "pending"
	default:
		return "warn"
	}
}

func doctorStatusFromBudgetHealth(health map[string]any) string {
	if health["resource_budget"] == nil {
		return "pending"
	}
	if health["tabs_over_budget"] == true || health["windows_over_budget"] == true || health["renderer_processes_over_budget"] == true {
		return "warn"
	}
	if intFromAny(health["max_renderer_processes"]) > 0 && health["renderer_count_known"] != true {
		return "warn"
	}
	return "pass"
}

func browserHealthMessage(health map[string]any) string {
	state := fmt.Sprint(health["state"])
	reasons := toStringSlice(health["reasons"])
	if len(reasons) == 0 {
		return "browser health is " + state
	}
	return fmt.Sprintf("browser health is %s: %s", state, strings.Join(reasons, ", "))
}

func browserBudgetMessage(health map[string]any) string {
	if health["resource_budget"] == nil {
		return "browser budget is unavailable until a daemon runtime is running"
	}
	message := fmt.Sprintf("browser budget: %v/%v tabs, %v/%v windows", health["tab_count"], health["max_tabs"], health["window_count"], health["max_windows"])
	maxRenderers := intFromAny(health["max_renderer_processes"])
	if maxRenderers > 0 {
		rendererCount := "unknown"
		if health["renderer_count_known"] == true {
			rendererCount = fmt.Sprint(health["renderer_process_count"])
		}
		message += fmt.Sprintf(", %s/%d renderer processes", rendererCount, maxRenderers)
	}
	return message
}

func checksOK(checks []map[string]any) bool {
	for _, check := range checks {
		if check["status"] == "fail" {
			return false
		}
	}
	return true
}

func (a *app) newExplainErrorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "explain-error [code]",
		Short: "Explain stable cdp error codes and recovery commands",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContext(cmd)
			defer cancel()

			if len(args) == 1 {
				info, ok := findErrorInfo(args[0])
				if !ok {
					return commandError(
						"unknown_error_code",
						"usage",
						fmt.Sprintf("unknown error code %q", args[0]),
						ExitUsage,
						[]string{"cdp explain-error --json", "cdp explain-error not_implemented --json"},
					)
				}
				human := fmt.Sprintf("%s: %s\n%s", info.Code, info.Message, info.Meaning)
				return a.render(ctx, human, map[string]any{"ok": true, "error": info})
			}

			catalog := errorCatalog()
			var lines []string
			for _, info := range catalog {
				lines = append(lines, fmt.Sprintf("%s (%d): %s", info.Code, info.ExitCode, info.Message))
			}
			return a.render(ctx, strings.Join(lines, "\n"), map[string]any{"ok": true, "errors": catalog})
		},
	}
}

func (a *app) newExitCodesCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "exit-codes",
		Short: "Print stable process exit codes",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContext(cmd)
			defer cancel()

			catalog := errorCatalog()
			var lines []string
			lines = append(lines, fmt.Sprintf("%d: ok", ExitOK))
			for _, info := range catalog {
				lines = append(lines, fmt.Sprintf("%d: %s", info.ExitCode, info.Code))
			}

			data := map[string]any{
				"ok": true,
				"exit_codes": append([]map[string]any{{
					"code":    ExitOK,
					"name":    "ok",
					"meaning": "the command completed successfully",
				}}, exitCodeRows(catalog)...),
			}
			return a.render(ctx, strings.Join(lines, "\n"), data)
		},
	}
}

func exitCodeRows(catalog []errorInfo) []map[string]any {
	rows := make([]map[string]any, 0, len(catalog))
	for _, info := range catalog {
		rows = append(rows, map[string]any{
			"code":      info.ExitCode,
			"name":      info.Code,
			"err_class": info.Class,
			"meaning":   info.Meaning,
		})
	}
	return rows
}

func (a *app) newSchemaCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "schema [name]",
		Short:   "Print stable JSON output schemas",
		Long:    "Print stable JSON output schemas for machine-readable command results. Use a named schema before writing a jq query; omit the name to list schemas.",
		Example: "  cdp schema workflow-x-collect --json\n  cdp workflow x collect 'https://x.com/karpathy/status/2079610838143623371' --jq '.records[] | {handle, body}'",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := a.commandContext(cmd)
			defer cancel()

			catalog := schemaCatalog()
			if len(args) == 1 {
				schema, ok := catalog[args[0]]
				if !ok {
					return commandError(
						"unknown_schema",
						"usage",
						fmt.Sprintf("unknown schema %q", args[0]),
						ExitUsage,
						[]string{"cdp schema --json", "cdp describe --json"},
					)
				}
				return a.render(ctx, fmt.Sprintf("%s: %s", schema.Name, schema.Description), map[string]any{"ok": true, "schema": schema})
			}

			names := schemaNames()
			return a.render(ctx, strings.Join(names, "\n"), map[string]any{"ok": true, "schemas": names})
		},
	}
}
