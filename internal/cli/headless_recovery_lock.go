package cli

import (
	"context"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/daemon"
)

const (
	headlessMaintenanceLockName = "daemon-maintenance-headless"
	headlessHealthCheckLockName = "daemon-health-check-headless"
	launchLockBlockingRecovery  = "launch_lock_blocking_recovery"
	staleLaunchLock             = "stale_launch_lock"
	headlessRepairStuckAfter    = 10 * time.Minute
)

type recoveryLockReport struct {
	daemon.LockMetadata
	AgeSeconds      int64  `json:"age_seconds"`
	PhaseAgeSeconds int64  `json:"phase_age_seconds"`
	OwnerRunning    *bool  `json:"owner_running,omitempty"`
	Classification  string `json:"classification,omitempty"`
}

func daemonKeepaliveLockName(browserMode, connectionMode, connectionName string) string {
	return "daemon-keepalive-" + browserMode + "-" + connectionMode + "-" + connectionName
}

func reportRecoveryLock(info daemon.LockInfo, now time.Time) recoveryLockReport {
	age := func(value string) time.Duration {
		when, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return 0
		}
		return max(0, now.Sub(when))
	}
	phaseAge := age(info.ModifiedAt)
	report := recoveryLockReport{
		LockMetadata: info.Metadata, AgeSeconds: int64(age(info.Metadata.StartedAt).Seconds()),
		PhaseAgeSeconds: int64(phaseAge.Seconds()), OwnerRunning: info.OwnerRunning,
	}
	switch info.Metadata.Phase {
	case "launching_managed_chrome", "starting_daemon_from_stale_runtime_endpoint", "starting_daemon", "repairing_daemon", "repairing", "force_cleaning_managed_headless":
	default:
		return report
	}
	switch {
	case info.StaleReason == "owner_process_not_running" || info.StaleReason == "owner_process_identity_mismatch" || info.StaleReason == "lease_expired":
		report.Classification = staleLaunchLock
	case phaseAge >= headlessRepairStuckAfter:
		report.Classification = "repair_stuck"
	default:
		report.Classification = launchLockBlockingRecovery
	}
	return report
}

func (a *app) addHeadlessRecoveryLockHealth(ctx context.Context, health map[string]any) {
	store, err := a.stateStore()
	if err != nil {
		return
	}
	names := []string{
		daemonKeepaliveLockName("headless", a.connectionMode(), a.connectionStateName(ctx)),
		headlessMaintenanceLockName,
		headlessHealthCheckLockName,
	}
	var selected recoveryLockReport
	for _, name := range names {
		info, err := daemon.InspectNamedLock(ctx, store.Dir, name, 0)
		if err != nil || !info.Exists {
			continue
		}
		report := reportRecoveryLock(info, time.Now())
		if report.Classification == "" {
			continue
		}
		stale := report.Classification == staleLaunchLock
		selectedStale := selected.Classification == staleLaunchLock
		if selected.Classification == "" || (selectedStale && !stale) ||
			(stale == selectedStale && report.PhaseAgeSeconds > selected.PhaseAgeSeconds) {
			selected = report
		}
	}
	if selected.Classification == "" {
		return
	}
	health["recovery_lock"] = selected
	health["code"] = selected.Classification
	health["reasons"] = appendStringReasons(health["reasons"], selected.Classification)
	next := []string{"cdp --browser-mode headless daemon health --json"}
	if selected.Classification != launchLockBlockingRecovery {
		next = []string{
			"cdp --browser-mode headless daemon logs --tail 50 --json",
			"cdp --browser-mode headless daemon status --json",
		}
	}
	health["next_commands"] = next
}
