#!/usr/bin/env bash
set -euo pipefail
trap 'if [[ $- == *e* ]]; then echo "Demo gate failed at line ${LINENO}" >&2; fi' ERR

binary="${1:-$(command -v cdp)}"
chrome="${CDP_E2E_CHROME:-$(command -v google-chrome || command -v chromium || command -v chromium-browser || true)}"

if [[ ! -x "$binary" ]]; then
  echo "missing executable: $binary" >&2
  exit 2
fi
if [[ -z "$chrome" || ! -x "$chrome" ]]; then
  echo "missing chrome executable; set CDP_E2E_CHROME" >&2
  exit 2
fi

state_dir="$(mktemp -d)"
config_dir="$state_dir/config"
export XDG_CONFIG_HOME="$config_dir"
# Exercise browser lifecycle rather than the shared host's current load.
# Resource-budget rejection is covered by dedicated policy tests.
mkdir -p "$config_dir/cdp-cli"
printf '%s\n' '{"browser":{"resource_budget":{"min_free_memory_mb":1,"min_free_disk_mb":1,"max_load_per_cpu":999999}}}' >"$config_dir/cdp-cli/config.json"
app_log="$state_dir/demo-app.log"
chrome_log="$state_dir/chrome.log"
app_pid=""
chrome_pid=""
app_url=""
managed_state=""
managed_stop_verification_state=""
stream_pid=""
generic_stream_pid=""
interaction_pid=""
future_interaction_pid=""
dialog_wait_pid=""
network_block_pid=""
network_mock_pid=""

require_artifact() {
  local path=$1
  if [[ ! -e "$path" ]]; then
    echo "missing artifact: $path" >&2
    return 2
  fi
  if [[ ! -s "$path" ]]; then
    echo "empty artifact: $path" >&2
    return 2
  fi
}

extract_demo_url() {
  local source_file=$1
  local line
  if [[ ! -e "$source_file" ]]; then
    return 1
  fi
  while IFS= read -r line; do
    line="${line//$'\r'/}"
    if [[ "$line" =~ ^[[:space:]]*(https?://[^[:space:]]+)[[:space:]]*$ ]]; then
      printf '%s\n' "${BASH_REMATCH[1]}"
      return 0
    fi
  done <"$source_file"
  return 1
}

cleanup() {
	if [[ -n "$managed_state" ]]; then
		"$binary" --browser-mode headless daemon stop --force-managed --state-dir "$managed_state" --json >/dev/null 2>&1 || true
	fi
	if [[ -n "$managed_stop_verification_state" ]]; then
		"$binary" --browser-mode headless daemon stop --force-managed --state-dir "$managed_stop_verification_state" --json >/dev/null 2>&1 || true
	fi
  if [[ -n "$stream_pid" ]]; then
    kill "$stream_pid" 2>/dev/null || true
    wait "$stream_pid" 2>/dev/null || true
  fi
  if [[ -n "$generic_stream_pid" ]]; then
    kill "$generic_stream_pid" 2>/dev/null || true
    wait "$generic_stream_pid" 2>/dev/null || true
  fi
  if [[ -n "$interaction_pid" ]]; then
    kill "$interaction_pid" 2>/dev/null || true
    wait "$interaction_pid" 2>/dev/null || true
  fi
  if [[ -n "$future_interaction_pid" ]]; then
    kill "$future_interaction_pid" 2>/dev/null || true
    wait "$future_interaction_pid" 2>/dev/null || true
  fi
  if [[ -n "$dialog_wait_pid" ]]; then
    kill "$dialog_wait_pid" 2>/dev/null || true
    wait "$dialog_wait_pid" 2>/dev/null || true
  fi
  if [[ -n "$network_block_pid" ]]; then
    kill "$network_block_pid" 2>/dev/null || true
    wait "$network_block_pid" 2>/dev/null || true
  fi
  if [[ -n "$network_mock_pid" ]]; then
    kill "$network_mock_pid" 2>/dev/null || true
    wait "$network_mock_pid" 2>/dev/null || true
  fi
  if [[ -n "$chrome_pid" ]]; then
    "$binary" daemon stop --state-dir "$state_dir/cdp-state" --json >/dev/null 2>&1 || true
    kill "$chrome_pid" 2>/dev/null || true
    wait "$chrome_pid" 2>/dev/null || true
  fi
  if [[ -n "$app_pid" ]]; then
    kill "$app_pid" 2>/dev/null || true
    wait "$app_pid" 2>/dev/null || true
  fi
  for _ in {1..20}; do
    rm -rf "$state_dir" 2>/dev/null && return
    sleep 0.1
  done
  rm -rf "$state_dir" 2>/dev/null || true
}
trap cleanup EXIT

python3 scripts/demo_app.py 0 >"$app_log" 2>&1 &
app_pid=$!
for _ in {1..60}; do
  if app_url="$(extract_demo_url "$app_log")"; then
    break
  fi
  if ! kill -0 "$app_pid" 2>/dev/null; then
    echo "demo app exited before publishing URL" >&2
    sed -n '1,80p' "$app_log" >&2
    exit 1
  fi
  sleep 0.1
done
if [[ -z "$app_url" ]]; then
  echo "demo app did not start" >&2
  sed -n '1,80p' "$app_log" >&2
  exit 1
fi

managed_stop_verification_state="$state_dir/stop-check"
managed_fingerprint_profile="$state_dir/synthetic-fingerprint.json"
cat >"$managed_fingerprint_profile" <<'JSON'
{
  "userAgent": "SyntheticCdpManaged/1.0",
  "platform": "SyntheticPlatform",
  "vendor": "SyntheticVendor",
  "language": "da-DK",
  "timezone": "Europe/Copenhagen",
  "viewport": {"width": 1280, "height": 800}
}
JSON
chmod 600 "$managed_fingerprint_profile"
"$binary" --browser-mode headless --fingerprint-profile "$managed_fingerprint_profile" daemon keepalive --repair --force --chrome-command "$chrome" --state-dir "$managed_stop_verification_state" --json \
  | jq -e '.ok == true and (.state == "started" or .state == "repaired" or .state == "healthy") and .chrome.managed_browser.fingerprint_profile_applied == true and (.chrome.managed_browser.fingerprint_profile_fields == ["language","timezone","user_agent","viewport"]) and ([.. | strings | select(contains("SyntheticCdpManaged/1.0"))] | length == 0) and ([.. | strings | select(contains("synthetic-fingerprint.json"))] | length == 0)' >/dev/null
managed_fingerprint_eval="$("$binary" --browser-mode headless eval '(() => ({userAgent:navigator.userAgent,width:window.innerWidth,height:window.innerHeight,language:navigator.language,timezone:Intl.DateTimeFormat().resolvedOptions().timeZone,webdriverOwn:Object.prototype.hasOwnProperty.call(navigator,"webdriver"),platformNative:Object.getOwnPropertyDescriptor(Navigator.prototype,"platform").get.toString().includes("[native code]"),vendorNative:Object.getOwnPropertyDescriptor(Navigator.prototype,"vendor").get.toString().includes("[native code]"),chromeType:typeof window.chrome}))()' --state-dir "$managed_stop_verification_state" --json)"
if ! jq -e '.ok == true and .result.value.userAgent == "SyntheticCdpManaged/1.0" and .result.value.width == 1280 and .result.value.height > 600 and .result.value.language == "da-DK" and .result.value.timezone == "Europe/Copenhagen" and .result.value.webdriverOwn == false and .result.value.platformNative == true and .result.value.vendorNative == true and .result.value.chromeType == "object"' >/dev/null <<<"$managed_fingerprint_eval"; then
  printf 'managed fingerprint live assertion failed:\n%s\n' "$managed_fingerprint_eval" >&2
  exit 1
fi
printf '{' >"$state_dir/invalid-fingerprint.json"
"$binary" --browser-mode headless --fingerprint-profile "$state_dir/invalid-fingerprint.json" daemon keepalive --repair --chrome-command "$chrome" --state-dir "$managed_stop_verification_state" --json \
  | jq -e '.ok == true and .state == "healthy"' >/dev/null
"$binary" --browser-mode headless eval 'navigator.userAgent' --state-dir "$managed_stop_verification_state" --json \
  | jq -e '.ok == true and .result.value == "SyntheticCdpManaged/1.0"' >/dev/null
managed_stop_verification_output="$("$binary" --browser-mode headless daemon stop --state-dir "$managed_stop_verification_state" --json)"
jq -e '
  .ok == true and
  .managed_browser_stopped == true and
  .managed_browser.stopped == true and
  ((.managed_browser.remaining_pids // []) | length == 0) and
  (.managed_browser.safety_checks | index("shutdown_process_tree_verified")) and
  (.managed_browser.safety_checks | index("debugging_endpoint_unreachable"))
' <<<"$managed_stop_verification_output" >/dev/null

managed_state="$state_dir/managed-cdp-state"
for _ in {1..10}; do
  "$binary" --browser-mode headless daemon keepalive --repair --force --chrome-command "$chrome" --state-dir "$managed_state" --json \
    | jq -e '.ok == true and (.state == "started" or .state == "repaired" or .state == "healthy")' >/dev/null
  "$binary" --browser-mode headless daemon stop --force-managed --state-dir "$managed_state" --json \
    | jq -e '.ok == true and .stopped == true' >/dev/null
done
"$binary" --browser-mode headless daemon keepalive --repair --force --managed-process-sweep --chrome-command "$chrome" --state-dir "$managed_state" --json \
  | jq -e '.ok == true and (.state == "started" or .state == "repaired" or .state == "healthy") and .health.managed_process_sweep.historical_processes.live_probes_attempted == 0 and .health.managed_process_sweep.compacted_count >= 1 and .health.managed_process_sweep.registered_count == 8' >/dev/null
"$binary" --browser-mode headless daemon health --state-dir "$managed_state" --json \
  | jq -e '.ok == true and .health.state == "healthy" and .health.usable == true and .health.managed_processes.historical_processes.live_probes_attempted == 0' >/dev/null
"$binary" --browser-mode headless daemon health-check --managed-process-sweep --require-healthy --chrome-command "$chrome" --state-dir "$managed_state" --json \
  | jq -e '.ok == true and .state == "healthy" and .usable == true and .managed_process_sweep.state == "healthy" and .cleanup.attempted == true and .cleanup.closed == true and .cleanup.target_gone == true' >/dev/null
"$binary" --browser-mode headless daemon stop --force-managed --state-dir "$managed_state" --json >/dev/null

"$chrome" \
  --headless=new \
  --disable-gpu \
  --no-first-run \
  --no-default-browser-check \
  --user-data-dir="$state_dir/chrome-profile" \
  --remote-debugging-port=0 \
  --remote-debugging-address=127.0.0.1 \
  "$app_url" >"$chrome_log" 2>&1 &
chrome_pid=$!

browser_url=""
for _ in {1..100}; do
  if [[ -f "$state_dir/chrome-profile/DevToolsActivePort" ]]; then
    read -r port < "$state_dir/chrome-profile/DevToolsActivePort"
    port="${port//$'\r'/}"
    if [[ "$port" =~ ^[0-9]+$ ]]; then
      browser_url="http://127.0.0.1:$port"
      break
    fi
  fi
  if ! kill -0 "$chrome_pid" 2>/dev/null; then
    echo "chrome exited before DevToolsActivePort became available" >&2
    sed -n '1,80p' "$chrome_log" >&2
    exit 1
  fi
  sleep 0.1
done
if [[ -z "$browser_url" ]]; then
  echo "Chrome did not expose DevToolsActivePort" >&2
  exit 1
fi

"$binary" doctor --browser-url "$browser_url" --json \
  | jq -e '.checks[] | select(.name == "browser_debug_endpoint" and .status == "pass")' >/dev/null
"$binary" daemon start --browser-url "$browser_url" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .daemon.state == "running"' >/dev/null
trace_id="$("$binary" perf trace start --state-dir "$state_dir/cdp-state" --json | jq -er '.trace_id')"
if "$binary" perf trace stop wrong-id --out "$state_dir/wrong-trace.json" --state-dir "$state_dir/cdp-state" --json >/dev/null 2>&1; then
  echo "wrong trace ID was accepted" >&2
  exit 1
fi
"$binary" perf trace stop "$trace_id" --out "$state_dir/perf-trace.json" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$trace_id" '.ok and .trace_id == $id and .trace.artifact.bytes > 0' >/dev/null
jq -e '.traceEvents | length > 0' "$state_dir/perf-trace.json" >/dev/null
expired_id="$("$binary" perf trace start --expires-in 1s --state-dir "$state_dir/cdp-state" --json | jq -er '.trace_id')"
sleep 1.1
new_trace_id="$("$binary" perf trace start --timeout 30s --state-dir "$state_dir/cdp-state" --json | jq -er '.trace_id')"
if "$binary" perf trace stop "$expired_id" --out "$state_dir/expired-trace.json" --state-dir "$state_dir/cdp-state" --json >/dev/null 2>&1; then
  echo "expired trace ID was accepted" >&2
  exit 1
fi
"$binary" perf trace stop "$new_trace_id" --out "$state_dir/new-trace.json" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok' >/dev/null
preflight_readiness_output="$("$binary" browser preflight --open-readiness --open-url "$app_url?preflight-readiness=1" --state-dir "$state_dir/cdp-state" --json)"
jq -e '.ok == true and .readiness.ok == true and .readiness.cleanup.attempted == true and .readiness.cleanup.closed == true and .readiness.cleanup.target_gone == true and (.readiness.cleanup.target_id | length > 0)' <<<"$preflight_readiness_output" >/dev/null
set +e
marker_headless_output="$("$binary" --browser-mode headless browser marker enable --name demo-marker --state-dir "$state_dir/cdp-state" --json)"
marker_headless_code=$?
set -e
if [[ "$marker_headless_code" -ne 2 ]]; then
  echo "installed headless marker guard exit code: $marker_headless_code" >&2
  printf '%s\n' "$marker_headless_output" >&2
  exit 1
fi
jq -e '.ok == false and .code == "invalid_browser_mode" and (.message | contains("headed"))' <<<"$marker_headless_output" >/dev/null
"$binary" daemon keepalive --browser-url "$browser_url" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .state == "healthy" and .action == "none"' >/dev/null
"$binary" daemon logs --state-dir "$state_dir/cdp-state" --tail 20 --json \
  | jq -e '.ok == true and (.entries[] | select(.event == "rpc_listening"))' >/dev/null
"$binary" targets --retry transient --max-attempts 2 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .retry_policy == "transient" and .attempt_count == 1 and .attempts[0].ok == true and (.targets | type == "array") and all(.targets[]; .short_id | type == "string" and length > 0 and length <= 8 and . == ascii_upcase)' >/dev/null
"$binary" pages --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg url "$app_url/" '.ok == true and (.pages[] | select(.url == $url and (.index | type == "number" and . > 0) and (.short_id | type == "string" and length > 0 and length <= 8 and . == ascii_upcase)))' >/dev/null
"$binary" pages --retry transient --max-attempts 2 --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg url "$app_url/" '.ok == true and .retry_policy == "transient" and .attempt_count == 1 and .attempts[0].ok == true and (.pages[] | select(.url == $url))' >/dev/null
set +e
# Allow target attachment before exercising the evaluation deadline under host load.
eval_timeout_output="$("$binary" eval 'new Promise(resolve => setTimeout(() => resolve(document.title), 15000))' --await-promise --timeout 3s --state-dir "$state_dir/cdp-state" --json)"
eval_timeout_code=$?
set -e
if [[ "$eval_timeout_code" -ne 5 ]]; then
  echo "installed eval timeout exit code: $eval_timeout_code" >&2
  printf '%s\n' "$eval_timeout_output" >&2
  exit 1
fi
jq -e '.ok == false and .code == "timeout" and .err_class == "timeout" and .data.stage == "execution_context" and (.data.target_id | length > 0)' <<<"$eval_timeout_output" >/dev/null
"$binary" eval 'document.title' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .result.value == "cdp-cli demo app"' >/dev/null
"$binary" pages --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg url "$app_url/" '.ok == true and (.pages[] | select(.url == $url))' >/dev/null
"$binary" page select --url-contains "$app_url" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .selected_page.target_id == .target.id' >/dev/null
collector_pages_json="$("$binary" pages --state-dir "$state_dir/cdp-state" --json)"
collector_target_id="$(jq -r --arg url "$app_url/" '.pages[] | select(.url == $url) | .id' <<<"$collector_pages_json" | head -n 1)"
collector_target_short_id_upper="$(jq -r --arg url "$app_url/" '.pages[] | select(.url == $url) | .short_id' <<<"$collector_pages_json" | head -n 1)"
collector_target_short_id="$(jq -r --arg url "$app_url/" '.pages[] | select(.url == $url) | .short_id | ascii_downcase' <<<"$collector_pages_json" | head -n 1)"
collector_target_index="$(jq -r --arg id "$collector_target_id" '.pages[] | select(.id == $id) | .index' <<<"$collector_pages_json")"
collector_pages_human="$("$binary" pages --state-dir "$state_dir/cdp-state")"
printf -v collector_expected_human '[%s]\t%s\t%s\t%s\t"%s"' "$collector_target_index" "$collector_target_short_id_upper" "$collector_target_id" "$app_url/" "cdp-cli demo app"
grep -Fqx "$collector_expected_human" <<<"$collector_pages_human"
collector_targets_human="$("$binary" targets --state-dir "$state_dir/cdp-state")"
printf -v collector_expected_target_human '%s\t%s\t%s\t%s\t"%s"' "$collector_target_short_id_upper" "$collector_target_id" "page" "$app_url/" "cdp-cli demo app"
grep -Fqx "$collector_expected_target_human" <<<"$collector_targets_human"
protocol_exec_help="$("$binary" protocol exec --help)"
grep -Fq 'filter targets by URL substring; combines with ID/title/type filters and must leave one target' <<<"$protocol_exec_help"
grep -Fq 'filter targets by title substring; combines with ID/URL/type filters and must leave one target' <<<"$protocol_exec_help"
set +e
target_not_found_output="$("$binary" eval 'document.title' --target definitely-missing --state-dir "$state_dir/cdp-state" --json)"
target_not_found_code=$?
set -e
if [[ "$target_not_found_code" -ne 2 ]]; then
  echo "installed target-not-found exit code: $target_not_found_code" >&2
  echo "$target_not_found_output" >&2
  exit 1
fi
jq -e --arg target "$collector_target_id" --arg short "$collector_target_short_id" --argjson index "$collector_target_index" '
  .ok == false and .code == "target_not_found" and
  (.data.available_count >= 1) and
  (.data.available_ids | index($target) != null) and
  (.data.available_short_ids | index(($short | ascii_upcase)) != null) and
  (.data.available_indexes | index($index) != null) and
  (.data.available_truncated | type == "boolean") and
  ((.data | has("url")) | not) and ((.data | has("title")) | not)
' <<<"$target_not_found_output" >/dev/null
collector_ready_root="$state_dir/collector-ready"
collector_ready_file="$collector_ready_root/console.ready.json"
collector_output="$state_dir/collector-console.json"
mkdir -m 700 "$collector_ready_root"
"$binary" console --target "$collector_target_short_id" --wait 3s --ready-file "$collector_ready_file" --state-dir "$state_dir/cdp-state" --json >"$collector_output" &
collector_pid=$!
for _ in {1..100}; do
  [[ -s "$collector_ready_file" ]] && break
  if ! kill -0 "$collector_pid" 2>/dev/null; then
    echo "collector exited before readiness" >&2
    wait "$collector_pid"
    exit 1
  fi
  sleep 0.05
done
jq -e --arg target "$collector_target_id" '.schema_version == "cdp-collector-readiness/v1" and .state == "ready" and .target_id == $target and .session_bound == true and .collector_pid > 0 and .ready_monotonic_ns > 0 and (.enabled_domains | sort == ["Log","Runtime"]) and (has("url") | not) and (has("headers") | not) and (has("cookies") | not)' "$collector_ready_file" >/dev/null
"$binary" eval "window.setTimeout(() => { throw new Error('ready-collector-exception') }, 0); true" --target "$collector_target_short_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
wait "$collector_pid"
jq -e '.ok == true and (.messages[] | select(.type == "exception" and (.text | contains("ready-collector-exception"))))' "$collector_output" >/dev/null
if [[ -e "$collector_ready_file" ]]; then
  echo "collector readiness artifact remained after collector exit" >&2
  exit 1
fi
stream_ready_root="$state_dir/stream-ready"
stream_ready_file="$stream_ready_root/events.ready.json"
stream_output="$state_dir/events-stream.jsonl"
mkdir -m 700 "$stream_ready_root"
"$binary" events stream --target "$collector_target_id" --enable runtime --match Runtime.consoleAPICalled --duration 2s --ready-file "$stream_ready_file" --state-dir "$state_dir/cdp-state" --json < <(sleep 5) >"$stream_output" &
stream_pid=$!
for _ in {1..100}; do
  [[ -s "$stream_ready_file" ]] && break
  if ! kill -0 "$stream_pid" 2>/dev/null; then
    echo "event stream exited before readiness" >&2
    sed -n '1,80p' "$stream_output" >&2 || true
    wait "$stream_pid"
    exit 1
  fi
  sleep 0.05
done
jq -e --arg target "$collector_target_id" '.schema_version == "cdp-collector-readiness/v1" and .state == "ready" and .target_id == $target and .session_bound == true and (.enabled_domains | sort == ["runtime"])' "$stream_ready_file" >/dev/null
"$binary" eval "console.error('stream-synthetic-marker')" --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
wait "$stream_pid"
stream_pid=""
jq -s -e --arg target "$collector_target_id" '
  ([.[] | select(.type == "ready" and .target.id == $target and .stream.session_bound == true)] | length) == 1 and
  ([.[] | select(.type == "event" and .event.method == "Runtime.consoleAPICalled" and (.event.sessionId | type == "string" and length > 0) and (.event.params.args[0].value == "stream-synthetic-marker"))] | length) == 1 and
  ([.[] | select(.type == "stopped" and .reason == "duration" and .event_count >= 1 and .truncated == false)] | length) == 1
' "$stream_output" >/dev/null
if [[ -e "$stream_ready_file" ]]; then
  echo "event stream readiness artifact remained after stream exit" >&2
  exit 1
fi
generic_stream_ready_root="$state_dir/generic-stream-ready"
generic_stream_ready_file="$generic_stream_ready_root/events.ready.json"
generic_stream_output="$state_dir/events-stream-generic-domain.jsonl"
mkdir -m 700 "$generic_stream_ready_root"
"$binary" events stream --target "$collector_target_id" --enable DOM --match DOM.documentUpdated --duration 3s --max-events 1 --ready-file "$generic_stream_ready_file" --state-dir "$state_dir/cdp-state" --json < <(sleep 5) >"$generic_stream_output" &
generic_stream_pid=$!
for _ in {1..100}; do
  [[ -s "$generic_stream_ready_file" ]] && break
  if ! kill -0 "$generic_stream_pid" 2>/dev/null; then
    echo "generic-domain event stream exited before readiness" >&2
    sed -n '1,80p' "$generic_stream_output" >&2 || true
    wait "$generic_stream_pid"
    exit 1
  fi
  sleep 0.05
done
jq -e --arg target "$collector_target_id" '.schema_version == "cdp-collector-readiness/v1" and .state == "ready" and .target_id == $target and .session_bound == true and (.enabled_domains | sort == ["DOM"])' "$generic_stream_ready_file" >/dev/null
"$binary" page reload --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "reloaded"' >/dev/null
wait "$generic_stream_pid"
generic_stream_pid=""
jq -s -e --arg target "$collector_target_id" '
  ([.[] | select(.type == "ready" and .target.id == $target and .stream.session_bound == true and (.stream.enabled_domains | sort == ["DOM"]))] | length) == 1 and
  ([.[] | select(.type == "event" and .event.method == "DOM.documentUpdated" and (.event.sessionId | type == "string" and length > 0))] | length) >= 1 and
  ([.[] | select(.type == "stopped" and .reason == "max_events" and .event_count == 1 and .truncated == true)] | length) == 1
' "$generic_stream_output" >/dev/null
if [[ -e "$generic_stream_ready_file" ]]; then
  echo "generic-domain event stream readiness artifact remained after stream exit" >&2
  exit 1
fi
interaction_ready_root="$state_dir/interaction-ready"
interaction_ready_file="$interaction_ready_root/interactions.ready.json"
interaction_output="$state_dir/events-interactions.jsonl"
mkdir -m 700 "$interaction_ready_root"
"$binary" events interactions --target "$collector_target_id" --match click --max-events 1 --duration 5s --ready-file "$interaction_ready_file" --state-dir "$state_dir/cdp-state" --json >"$interaction_output" &
interaction_pid=$!
for _ in {1..100}; do
  [[ -s "$interaction_ready_file" ]] && break
  if ! kill -0 "$interaction_pid" 2>/dev/null; then
    echo "interaction observer exited before readiness" >&2
    sed -n '1,80p' "$interaction_output" >&2 || true
    wait "$interaction_pid"
    exit 1
  fi
  sleep 0.05
done
jq -e --arg target "$collector_target_id" '.schema_version == "cdp-collector-readiness/v1" and .state == "ready" and .target_id == $target and .session_bound == true and (.enabled_domains | sort == ["page","runtime"]) and (has("url") | not) and (has("headers") | not) and (has("cookies") | not)' "$interaction_ready_file" >/dev/null
"$binary" click "Click target" --by role --role button --strategy raw-input --force --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "clicked"' >/dev/null
wait "$interaction_pid"
interaction_pid=""
jq -s -e --arg target "$collector_target_id" '
  ([.[] | select(.type == "ready" and .target.id == $target and .observer.sanitized_payload == true and .observer.current_document_installed == true and .observer.future_documents_installed == true)] | length) == 1 and
  ([.[] | select(.type == "interaction" and .interaction.type == "click" and .event.method == "Runtime.bindingCalled" and ((.interaction | has("text")) | not) and ((.interaction | has("value")) | not) and ((.interaction | has("key")) | not))] | length) == 1 and
  ([.[] | select(.type == "stopped" and .reason == "max_events" and .cleanup.current_document_removed == true and .cleanup.future_document_removed == true and .cleanup.binding_removed == true)] | length) == 1
' "$interaction_output" >/dev/null
if [[ -e "$interaction_ready_file" ]]; then
  echo "interaction observer readiness artifact remained after observer exit" >&2
  exit 1
fi
future_interaction_ready_root="$state_dir/future-interaction-ready"
future_interaction_ready_file="$future_interaction_ready_root/interactions.ready.json"
future_interaction_output="$state_dir/events-interactions-future.jsonl"
mkdir -m 700 "$future_interaction_ready_root"
"$binary" events interactions --target "$collector_target_id" --match click --max-events 1 --duration 8s --ready-file "$future_interaction_ready_file" --state-dir "$state_dir/cdp-state" --json >"$future_interaction_output" &
future_interaction_pid=$!
for _ in {1..100}; do
  [[ -s "$future_interaction_ready_file" ]] && break
  if ! kill -0 "$future_interaction_pid" 2>/dev/null; then
    echo "future-document interaction observer exited before readiness" >&2
    sed -n '1,80p' "$future_interaction_output" >&2 || true
    wait "$future_interaction_pid"
    exit 1
  fi
  sleep 0.05
done
"$binary" page reload --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "reloaded"' >/dev/null
"$binary" click "Click target" --by role --role button --strategy raw-input --force --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "clicked"' >/dev/null
wait "$future_interaction_pid"
future_interaction_pid=""
jq -s -e --arg target "$collector_target_id" '
  ([.[] | select(.type == "ready" and .target.id == $target and .observer.future_documents_installed == true)] | length) == 1 and
  ([.[] | select(.type == "interaction" and .interaction.type == "click" and .event.method == "Runtime.bindingCalled")] | length) == 1 and
  ([.[] | select(.type == "stopped" and .reason == "max_events" and .cleanup.current_document_removed == true and .cleanup.future_document_removed == true and .cleanup.binding_removed == true)] | length) == 1
' "$future_interaction_output" >/dev/null
if [[ -e "$future_interaction_ready_file" ]]; then
  echo "future-document interaction readiness artifact remained after observer exit" >&2
  exit 1
fi
reuse_open_output="$("$binary" open "$app_url?cdp_reused=1" --reuse --url-contains "$app_url" --budget-summary --state-dir "$state_dir/cdp-state" --json)"
jq -e '.ok == true and .action == "reused" and .reused == true and .created == false and .reuse.matched == true and .tab_budget.policy == "reuse_url_contains" and .tab_budget.cleanup_status == "skipped_reused_tab" and .tab_budget.managed_tab_created == false and (.tab_budget.before.tab_count >= 1) and (.tab_budget.after.tab_count == .tab_budget.before.tab_count)' <<<"$reuse_open_output" >/dev/null
task_open_output="$("$binary" open "$app_url?cdp_task_owned=1" --background --created-by demo-background --run-id demo-run --task-id demo-child --root-task-id demo-root --parent-task-id demo-root --state-dir "$state_dir/cdp-state" --json)"
jq -e '.ok == true and .run_id == "demo-run" and .task_id == "demo-child" and .root_task_id == "demo-root" and .parent_task_id == "demo-root" and .created_by == "demo-background" and (.target_task_ids[.page.id] == "demo-child")' <<<"$task_open_output" >/dev/null
task_target_id="$(jq -r '.page.id' <<<"$task_open_output")"
"$binary" pages --created-by demo-background --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$task_target_id" '.ok and [.pages[].id] == [$id]' >/dev/null
printf 'document.visibilityState' | "$binary" eval --stdin --isolated --target "$task_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .result.value == "hidden"' >/dev/null
"$binary" page cleanup --root-task-id demo-root --idle-for 0s --close --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$task_target_id" '.ok == true and .cleanup.task_scope == true and .cleanup.root_task_id == "demo-root" and .cleanup.closed_count == 1 and (.cleanup.target_task_ids[$id] == "demo-child") and (.closed[] | select(.target.targetId == $id and .task_id == "demo-child"))' >/dev/null
"$binary" pages --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$task_target_id" '.ok == true and all(.pages[]; .id != $id)' >/dev/null
"$binary" wait text "Ready from demo app" --state-dir "$state_dir/cdp-state" --timeout 5s --json \
  | jq -e '.ok == true and .wait.matched == true' >/dev/null
# Drive the transition by observation count, independent of CLI startup time.
"$binary" eval '(() => {
  let observations = 0;
  Object.defineProperty(window, "__cdpDemoSemanticState", {
    configurable: true,
    get: () => ++observations < 3 ?
      {terminalCondition: "loading", rowCount: 0, ready: false} :
      {terminalCondition: "fare_rows", rowCount: 3, ready: true}
  });
  return window.__cdpDemoSemanticState;
})()' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .result.value.terminalCondition == "loading"' >/dev/null
semantic_dir="$state_dir/semantic-readiness"
"$binary" wait eval 'window.__cdpDemoSemanticState' --ready-expr 'value.terminalCondition === "fare_rows"' --retry transient --max-attempts 2 --poll 50ms --timeout 10s --out-dir "$semantic_dir" --artifact-prefix demo-stage --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg dir "$semantic_dir" '.ok == true and .retry_policy == "transient" and .attempt_count == 1 and .attempts[0].ok == true and .wait.kind == "eval" and .wait.ready == true and .wait.matched == true and .wait.ready_expression == "value.terminalCondition === \"fare_rows\"" and .wait.last_value.terminalCondition == "fare_rows" and .wait.last_value.rowCount == 3 and .wait.attempt_count >= 2 and (.wait.attempts | length) == .wait.attempt_count and (.wait.artifacts | length) == .wait.attempt_count and (.artifacts | length) == .wait.attempt_count and (.wait.artifacts[0].path | startswith($dir))' >/dev/null
require_artifact "$semantic_dir/demo-stage-attempt-01.json"
set +e
semantic_timeout_output="$("$binary" wait eval 'window.__cdpDemoNeverReady()' --ready-expr 'value.terminalCondition === "fare_rows"' --poll 100ms --timeout 3s --state-dir "$state_dir/cdp-state" --json)"
semantic_timeout_code=$?
set -e
if [[ "$semantic_timeout_code" -ne 5 ]]; then
  echo "wait eval semantic timeout exit code: $semantic_timeout_code" >&2
  printf '%s\n' "$semantic_timeout_output" >&2
  exit 1
fi
jq -e '.ok == false and .code == "timeout" and .data.wait.kind == "eval" and .data.wait.ready == false and .data.wait.matched == false and .data.wait.last_value.terminalCondition == "loading" and .data.wait.attempt_count >= 1 and .data.wait.evidence.ready == false' <<<"$semantic_timeout_output" >/dev/null
form_smoke_path="$state_dir/form-smoke.json"
"$binary" workflow form-smoke --url "$app_url/form-smoke" --out "$form_smoke_path" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg path "$form_smoke_path" '.ok == true and .dry_run == false and .actionability.trial == true and .actionability.actionable == true and .actionability.count == 1 and .cleanup.target_gone == true and .cleanup.target_id == .target.id and .artifact.path == $path and (.executed_commands | (index("Page.navigate") < index("Target.closeTarget")) and last == "Target.detachFromTarget")' >/dev/null
jq -e '(. | tostring | contains("synthetic-secret") | not) and .cleanup.target_gone == true' "$form_smoke_path" >/dev/null
set +e
form_smoke_ambiguous="$("$binary" workflow form-smoke --url "$app_url/form-smoke" --submit-selector 'form input, form button' --out "$form_smoke_path" --state-dir "$state_dir/cdp-state" --json)"
form_smoke_status=$?
set -e
test "$form_smoke_status" -eq 1
jq -e '.ok == false and .code == "ambiguous_submit_control" and .data.cleanup.target_gone == true' <<<"$form_smoke_ambiguous" >/dev/null
jq -e '.ok == false and .actionability.count > 1 and .cleanup.target_gone == true' "$form_smoke_path" >/dev/null
stop_url="$app_url/stop-login"
"$binary" open "$stop_url" --reuse --url-contains "$app_url" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg url "$stop_url" '.ok == true and .reused == true and .created == false and (.page.url | contains($url))' >/dev/null
set +e
stop_state_wait_output="$("$binary" wait eval '({ready:false})' --ready-field ready --classify-stop-state --poll 100ms --timeout 2s --state-dir "$state_dir/cdp-state" --json)"
stop_state_wait_code=$?
set -e
if [[ "$stop_state_wait_code" -ne 1 ]]; then
  echo "wait eval stop-state exit code: $stop_state_wait_code" >&2
  printf '%s\n' "$stop_state_wait_output" >&2
  exit 1
fi
jq -e '.ok == false and .code == "stop_state" and .stop_state == "login_required" and .stop_state_class == "auth" and .agent_should_stop == true and .human_required == true and .data.wait.kind == "eval" and .data.wait.matched == false and .data.stop_state_result.stop_state == "login_required" and (.next_commands | any(contains("daemon status"))) and (.remediation_commands | any(contains("daemon status")))' <<<"$stop_state_wait_output" >/dev/null
stop_state_target_id="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg url "$stop_url" '([.pages[] | select(.url == $url)][0].id) | select(type == "string" and length > 0)')"
submit_blocked_output="$state_dir/submit-blocked.json"
"$binary" workflow submit-search "Missing search field" synthetic --by label --target "$stop_state_target_id" --state-dir "$state_dir/cdp-state" --json >"$submit_blocked_output" || test "$?" -eq 1
jq -e --arg id "$stop_state_target_id" '.ok == false and .code == "stop_state" and .stop_state == "login_required" and .agent_should_stop == true and .data.stage == "input_actionability" and .data.target.id == $id' "$submit_blocked_output" >/dev/null
stop_state_target_index="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg id "$stop_state_target_id" '([.pages[].id] | index($id)) as $index | if $index == null then empty else $index + 1 end')"
stop_state_index_report="$state_dir/stop-state-target-index.json"
"$binary" stop-state classify --target-index "$stop_state_target_index" --state-dir "$state_dir/cdp-state" --json >"$stop_state_index_report"
jq -e --arg id "$stop_state_target_id" --argjson index "$stop_state_target_index" '.ok == true and .status == "blocked" and .stop_state == "login_required" and .target.id == $id and .target_index == $index and .input.text_present == true and (.input.text_bytes > 0) and (.target | has("text") | not)' "$stop_state_index_report" >/dev/null
"$binary" open "$app_url" --reuse --url-contains "$app_url" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg url "$app_url" '.ok == true and .reused == true and .created == false and (.page.url | contains($url))' >/dev/null
"$binary" assert url "$app_url" --mode contains --state-dir "$state_dir/cdp-state" --timeout 2s --poll 100ms --out "$state_dir/url-assertion.json" --json \
  | jq -e --arg url "$app_url" '.ok == true and .assertion.field == "url" and .assertion.passed == true and (.assertion.actual | contains($url)) and (.assertion.url | contains($url)) and .assertion.title == "cdp-cli demo app" and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and (.target.url | contains($url))' >/dev/null
jq -e '.assertion == "url" and .matched and .attempts > 0 and (has("actual") or has("expected") or has("url") or has("title") | not)' "$state_dir/url-assertion.json" >/dev/null
# Match the original URL while reporting only redacted diagnostics.
"$binary" eval 'history.replaceState(null, "", "?api_key=synthetic-url-secret&view=demo#access_token=synthetic-url-fragment")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" assert url 'synthetic-url-secret' --mode contains --state-dir "$state_dir/cdp-state" --timeout 2s --json >"$state_dir/url-redaction.json"
jq -e '.matched and (.actual | contains("view=demo")) and .actual == .assertion.url and .actual == .target.url' "$state_dir/url-redaction.json" >/dev/null
url_status=0
"$binary" assert url "$app_url?token=synthetic-url-mismatch" --mode exact --state-dir "$state_dir/cdp-state" --timeout 500ms --poll 100ms --json >"$state_dir/url-redaction-timeout.json" || url_status=$?
test "$url_status" -eq 5
jq -e '.code == "timeout" and .data.diff.reason == "different" and (.data.diff | has("expected_snippet") or has("actual_snippet") | not)' "$state_dir/url-redaction-timeout.json" >/dev/null
"$binary" wait url 'synthetic-url-fragment' --state-dir "$state_dir/cdp-state" --timeout 2s --json >"$state_dir/url-redaction-wait.json"
jq -e '.wait.matched and .wait.url == .target.url and .wait.url == .wait.evidence.url and .wait.needle == .wait.evidence.needle' "$state_dir/url-redaction-wait.json" >/dev/null
"$binary" wait load-state load --state-dir "$state_dir/cdp-state" --timeout 2s --json >"$state_dir/url-redaction-load-state.json"
jq -e '.wait.matched and .wait.url == .target.url and (.wait.url | contains("view=demo"))' "$state_dir/url-redaction-load-state.json" >/dev/null
url_status=0
"$binary" wait url "$app_url?token=synthetic-url-mismatch" --mode exact --state-dir "$state_dir/cdp-state" --timeout 500ms --poll 100ms --json >"$state_dir/url-redaction-wait-timeout.json" || url_status=$?
test "$url_status" -eq 5
jq -e '.code == "timeout" and .data.wait.matched == false and .data.wait.condition == "exact" and (.data.wait.url | contains("view=demo")) and (.remediation_commands | index("cdp wait url --help")) != null' "$state_dir/url-redaction-wait-timeout.json" >/dev/null
if rg -q 'synthetic-url-(secret|fragment|mismatch)' "$state_dir/url-redaction"*.json; then
  exit 1
fi
"$binary" eval 'history.replaceState(null, "", location.pathname)' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" wait url "$app_url" --mode contains --state-dir "$state_dir/cdp-state" --timeout 2s --poll 100ms --json \
  | jq -e --arg url "$app_url" '.ok == true and .wait.kind == "url" and .wait.condition == "contains" and .wait.matched == true and .wait.needle == $url and (.wait.url | contains($url)) and .wait.title == "cdp-cli demo app" and .wait.poll_interval == "100ms" and .wait.evidence.condition == "contains" and (.target.url | contains($url))' >/dev/null
"$binary" assert title "cdp-cli demo app" --mode exact --state-dir "$state_dir/cdp-state" --timeout 2s --poll 100ms --json \
  | jq -e --arg url "$app_url" '.ok == true and .assertion.field == "title" and .assertion.passed == true and .assertion.actual == "cdp-cli demo app" and .assertion.title == "cdp-cli demo app" and (.assertion.url | contains($url)) and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .target.title == "cdp-cli demo app"' >/dev/null
title_status=0
"$binary" assert title 'Absent synthetic title' --mode exact --state-dir "$state_dir/cdp-state" --timeout 500ms --poll 100ms --out "$state_dir/title-assertion.json" --json >"$state_dir/title-assertion-result.json" || title_status=$?
test "$title_status" -eq 5
jq -e --arg path "$state_dir/title-assertion.json" '.code == "timeout" and .data.artifact.path == $path and .data.artifact.type == "assert-title"' "$state_dir/title-assertion-result.json" >/dev/null
jq -e '.assertion == "title" and (.matched | not) and .attempts > 0 and (.diff | has("expected_length") and (has("expected_snippet") or has("actual_snippet") | not))' "$state_dir/title-assertion.json" >/dev/null
"$binary" emulate timezone --timezone-id UTC --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .emulation.timezone.timezone_id == "UTC" and .emulation.timezone.observed_timezone == "UTC" and .emulation.timezone.verified == true and (.emulation.cleanup_command | contains("cdp emulate clear"))' >/dev/null
"$binary" emulate locale --locale de-DE --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .emulation.locale.locale == "de-DE" and .emulation.locale.observed_locale == "de-DE" and .emulation.locale.verified == true and (.emulation.cleanup_command | contains("cdp emulate clear"))' >/dev/null
"$binary" emulate color-scheme --scheme dark --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .emulation.color_scheme.scheme == "dark" and .emulation.color_scheme.observed_scheme == "dark" and .emulation.color_scheme.verified == true and (.emulation.cleanup_command | contains("cdp emulate clear"))' >/dev/null
"$binary" emulate clear --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and (.emulation.cleared_overrides | index("timezone")) and (.emulation.cleared_overrides | index("locale")) and (.emulation.cleared_overrides | index("media"))' >/dev/null
app_origin="${app_url%/}"
"$binary" permissions grant notifications --origin "$app_origin" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg origin "$app_origin" '.ok == true and .permissions.action == "grant" and .permissions.origin == $origin and .permissions.browser_scoped == true and (.permissions.permissions[] | select(.name == "notifications" and .setting == "granted" and .method == "Browser.setPermission")) and (.permissions.reset_command | contains("permissions reset"))' >/dev/null
"$binary" permissions set notifications --setting denied --origin "$app_origin" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg origin "$app_origin" '.ok == true and .permissions.action == "set" and .permissions.origin == $origin and .permissions.setting == "denied" and (.permissions.permissions[] | select(.name == "notifications" and .setting == "denied" and .method == "Browser.setPermission")) and (.permissions.reset_command | contains("permissions reset"))' >/dev/null
"$binary" permissions reset --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .permissions.action == "reset" and .permissions.method == "Browser.resetPermissions" and .permissions.browser_scoped == true and .permissions.reset_all_origins == true' >/dev/null
"$binary" workflow page-load --target-index 1 --reload --state-dir "$state_dir/cdp-state" --wait 1s --out "$state_dir/page-load.local.json" --json \
  | jq -e --arg path "$state_dir/page-load.local.json" '.ok == true and .target_index == 1 and .workflow.name == "page-load" and .workflow.trigger == "reload" and .artifact.path == $path and .content_state.class == "content" and .content_state.actionable == true and (.storage.local_storage_keys | type == "array") and (.performance.count | type == "number")' >/dev/null
require_artifact "$state_dir/page-load.local.json"
"$binary" text main --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and (.text.text | contains("CDP CLI Demo Ready"))' >/dev/null
"$binary" a11y snapshot --selector body --depth 5 --limit 80 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .snapshot.selector == "body" and .snapshot.source == "cdp-accessibility-tree" and .snapshot.line_count >= 1 and (.snapshot.lines | length) == .snapshot.line_count and (.snapshot.text | contains("Click target")) and (.text | contains("button"))' >/dev/null
snapshot_refs="$("$binary" a11y snapshot --refs --depth 5 --limit 80 --state-dir "$state_dir/cdp-state" --json)"
snapshot_ref="$(jq -er '. as $snapshot | ($snapshot.lines | to_entries[] | select(.value | contains("- button \"Click target\"")) | (.key + 1 | tostring)) as $line | $snapshot.references[$line]' <<<"$snapshot_refs")"
snapshot_target="$(jq -er '.target.id' <<<"$snapshot_refs")"
"$binary" click "$snapshot_ref" --snapshot-ref --target "$snapshot_target" --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .click.trial == true and .click.clicked == false' >/dev/null
"$binary" assert aria-snapshot --expected '- button "Click target"' --selector body --depth 5 --limit 80 --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/aria-pass.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.selector == "body" and .assertion.mode == "contains" and .assertion.expected == "- button \"Click target\"" and (.assertion.actual_lines | index("- button \"Click target\"")) and .assertion.line_count == .snapshot.line_count and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms"' >/dev/null
jq -e '.matched == true and .attempts >= 1 and .actual_line_count >= 1 and (has("diff") | not)' "$state_dir/aria-pass.json" >/dev/null
aria_timeout_status=0
"$binary" assert aria-snapshot --expected '- button "Absent synthetic marker"' --selector body --timeout 500ms --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/aria-timeout.json" --json >"$state_dir/aria-timeout-result.json" || aria_timeout_status=$?
test "$aria_timeout_status" -ne 0
jq -e --arg path "$state_dir/aria-timeout.json" '.code == "timeout" and .data.artifact.path == $path and .data.assertion.passed == false' "$state_dir/aria-timeout-result.json" >/dev/null
jq -e '.matched == false and .attempts >= 1 and .diff.expected_index == 0 and (.diff | has("expected_line") or has("actual_line") | not) and (has("snapshot") | not)' "$state_dir/aria-timeout.json" >/dev/null
"$binary" locator find "Agent input" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .locator.strict == true and .locator.matches[0].selector_hint == "input#agent-input" and any(.next_commands[]; contains("cdp fill"))' >/dev/null
"$binary" locator find "Click target" --by role --role button --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .locator.strict == true and .locator.matches[0].role == "button" and .locator.matches[0].name == "Click target" and .locator.matches[0].selector_hint == "button#action"' >/dev/null
"$binary" locator find "#unnamed-password" --by css --include-hidden --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .locator.strict == true and (.locator.matches[0] | has("name") | not)' >/dev/null
# Native button text supplies the name when a tooltip is also present.
"$binary" eval 'document.body.insertAdjacentHTML("beforeend", "<button id=locator-tooltip-demo title=Tooltip>Visible button name</button>")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" locator find "Visible button name" --by role --role button --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.strict and .locator.matches[0].selector_hint == "button#locator-tooltip-demo"' >/dev/null
"$binary" eval 'document.querySelector("#locator-tooltip-demo").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
# An explicit ARIA button also takes its name from its contents before title.
"$binary" eval 'document.body.insertAdjacentHTML("beforeend", "<div id=locator-aria-tooltip-demo role=button title=Tooltip>Visible ARIA button name</div>")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" locator find 'Visible ARIA button name' --by role --role button --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.strict and .locator.matches[0].selector_hint == "div#locator-aria-tooltip-demo"' >/dev/null
"$binary" eval 'document.querySelector("#locator-aria-tooltip-demo").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null

"$binary" eval 'document.body.insertAdjacentHTML("beforeend", "<a id=locator-link-tooltip-demo href=# title=Tooltip>Visible link name</a>")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" locator find 'Visible link name' --by role --role link --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.strict and .locator.matches[0].selector_hint == "a#locator-link-tooltip-demo"' >/dev/null
"$binary" eval 'document.querySelector("#locator-link-tooltip-demo").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
# Image submit controls expose their alt text as a button name.
"$binary" eval 'document.body.insertAdjacentHTML("beforeend", "<input id=locator-image-submit type=image alt=Continue>")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" locator find "Continue" --by role --role button --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.strict and .locator.matches[0].selector_hint == "input#locator-image-submit"' >/dev/null
"$binary" observe --selector '#locator-image-submit' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and (.interactive | length == 1 and .[0].role == "button" and .[0].name == "Continue")' >/dev/null
"$binary" eval 'document.querySelector("#locator-image-submit").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
# Referenced labels contribute their ARIA name, text, and image alternative in order.
"$binary" eval 'document.body.insertAdjacentHTML("beforeend", String.raw`<div id="locator-self-label-demo"><span id="locator-resource-name">Synthetic document</span><img id="locator-resource-image" alt="attachment"><button id="locator-self-label" aria-label="Remove" aria-labelledby="locator-self-label locator-resource-name locator-resource-image">Icon</button></div>`)' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" a11y snapshot --selector '#locator-self-label' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.snapshot.lines | index("- button \"Remove Synthetic document attachment\"") != null' >/dev/null
"$binary" locator find "Remove Synthetic document attachment" --by role --role button --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.count == 1 and .locator.matches[0].selector_hint == "button#locator-self-label"' >/dev/null
"$binary" eval 'document.querySelector("#locator-self-label-demo").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
# Explicit ARIA names take precedence over the native label.
"$binary" eval 'document.body.insertAdjacentHTML("beforeend", String.raw`<div id="locator-label-demo"><label for="locator-named-input">Native demo</label><span id="locator-referenced-label">Referenced demo</span><input id="locator-named-input" aria-label="ARIA demo" aria-labelledby="locator-referenced-label"></div>`)' --state-dir "$state_dir/cdp-state" --json >/dev/null
fill_snapshot_ref="$("$binary" a11y snapshot --selector '#locator-named-input' --refs --target "$snapshot_target" --state-dir "$state_dir/cdp-state" --json \
  | jq -er '.references["1"]')"
"$binary" fill "$fill_snapshot_ref" synthetic-fill --snapshot-ref --target "$snapshot_target" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .fill.filled and .fill.value == "synthetic-fill"' >/dev/null
"$binary" type "$fill_snapshot_ref" --snapshot-ref --target "$snapshot_target" --state-dir "$state_dir/cdp-state" --json -- -typed \
  | jq -e '.ok and .type.strategy == "dom" and .type.value == "synthetic-fill-typed"' >/dev/null
"$binary" eval '(() => { const input = document.querySelector("#locator-named-input"); const replacement = input.cloneNode(); replacement.value = ""; input.replaceWith(replacement); })()' --target "$snapshot_target" --state-dir "$state_dir/cdp-state" --json >/dev/null
if "$binary" fill "$fill_snapshot_ref" stale-fill --snapshot-ref --target "$snapshot_target" --state-dir "$state_dir/cdp-state" --json >"$state_dir/stale-fill.json"; then
  exit 1
fi
jq -e '.code == "stale_snapshot_reference"' "$state_dir/stale-fill.json" >/dev/null
"$binary" form get '#locator-named-input' --target "$snapshot_target" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .control.value == ""' >/dev/null
"$binary" locator find "Referenced demo" --by label --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.strict and .locator.matches[0].selector_hint == "input#locator-named-input"' >/dev/null
"$binary" locator find "Native demo" --by label --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.count == 0' >/dev/null
"$binary" eval 'document.querySelector("#locator-referenced-label").remove(); document.querySelector("#locator-label-demo").insertAdjacentHTML("beforeend", "<input id=observe-password-demo type=password value=synthetic-marker>")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" observe --selector '#locator-named-input,#observe-password-demo' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and (.interactive | length == 2 and .[0].name == "ARIA demo" and (.[1].name // "") == "")' >/dev/null
"$binary" eval 'document.querySelector("#locator-named-input").ariaLabelledByElements = [document.querySelector("label[for=locator-named-input]")]' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" locator find "Native demo" --by label --exact --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.strict and .locator.matches[0].selector_hint == "input#locator-named-input"' >/dev/null
"$binary" eval 'document.querySelector("#locator-label-demo").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
# Semantic and CSS positions select the requested DOM node.
"$binary" eval 'const group = document.createElement("div"); group.id = "locator-position-demo"; for (let i = 0; i < 2; i++) { const button = document.createElement("button"); button.textContent = "Position demo"; button.onclick = () => group.dataset.selected = String(i); group.append(button); } document.body.prepend(group); true' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" click "Position demo" --by role --role button --exact --nth 2 --state-dir "$state_dir/cdp-state" --json >"$state_dir/locator-position-error.json" || test "$?" -eq 2
jq -e '.ok == false and .code == "locator_position_out_of_range"' "$state_dir/locator-position-error.json" >/dev/null
"$binary" eval 'document.querySelector("#locator-position-demo").hasAttribute("data-selected")' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.result.value == false' >/dev/null
"$binary" click "Position demo" --by role --role button --exact --first --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .click.clicked and .locator.count == 2 and .locator.returned == 1 and .locator.matches[0].index == 0' >/dev/null
"$binary" assert attribute "#locator-position-demo" data-selected 0 --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" click "#locator-position-demo button" --nth 1 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .click.clicked and .locator.count == 2 and .locator.matches[0].index == 1' >/dev/null
"$binary" assert attribute "#locator-position-demo" data-selected 1 --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" eval 'document.querySelector("#locator-position-demo").innerHTML = String.raw`<input aria-label="Position input"><input aria-label="Position input">`; true' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" fill "Position input" synthetic --by label --exact --nth 1 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.count == 2 and .locator.matches[0].index == 1' >/dev/null
"$binary" type "Position input" ' typed' --by label --exact --nth 1 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .locator.count == 2 and .locator.matches[0].index == 1' >/dev/null
"$binary" eval 'Array.from(document.querySelectorAll("#locator-position-demo input"), input => input.value)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.result.value == ["", "synthetic typed"]' >/dev/null
"$binary" eval 'document.querySelector("#locator-position-demo").remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" assert count "Click target" 1 --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.expected == 1 and .assertion.actual == 1 and .assertion.count == 1 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.count == 1 and .locator.strict == true' >/dev/null
jq -e '.assertion == "count" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" eval 'document.querySelector("#action").setAttribute("data-api-key", "synthetic-attribute-secret")' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" assert attribute '#action' data-api-key synthetic-attribute-secret --timeout 2s --state-dir "$state_dir/cdp-state" --json >"$state_dir/attribute-redaction.json"
jq -e '.matched and .actual == "<redacted>" and .expected == .actual and .assertion.actual == .actual' "$state_dir/attribute-redaction.json" >/dev/null
if rg -q 'synthetic-attribute-secret' "$state_dir/attribute-redaction.json"; then
  exit 1
fi
"$binary" assert attribute "Click target" id action --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.selector == "button#action" and .assertion.attribute == "id" and .assertion.attribute_present == true and .assertion.expected == "action" and .assertion.actual == "action" and .assertion.mode == "exact" and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action"' >/dev/null
jq -e '.assertion == "attribute" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" assert class article card --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.selector == "article" and .assertion.class_name == "card" and .assertion.expected == "card" and .assertion.has_class == true and .assertion.matching_count == 1 and .assertion.count == 1 and (.assertion.items[0].class_list | index("card")) and .assertion.poll_interval == "100ms"' >/dev/null
jq -e '.assertion == "class" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" wait locator "Agent input" --by label --strict --state-dir "$state_dir/cdp-state" --timeout 5s --json \
  | jq -e '.ok == true and .wait.kind == "locator" and .wait.matched == true and .wait.strict == true and .locator.strict == true and .wait.resolved_selector == "input#agent-input"' >/dev/null
"$binary" fill "Agent input" "locator filled value" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "filled" and .locator.strict == true and .resolved_selector == "input#agent-input" and .fill.selector == "input#agent-input" and .fill.value == "locator filled value" and .actionability.actionable == true and .actionability.checks.editable.passed == true' >/dev/null
"$binary" assert value "Agent input" "locator filled value" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "input#agent-input" and .assertion.selector == "input#agent-input"' >/dev/null
jq -e '.assertion == "value" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
# Validation must run even when a locator never resolves.
for mode in bogus regex; do
  assert_status=0
  "$binary" assert value 'Absent synthetic field' '[' --by label --mode "$mode" --timeout 500ms --state-dir "$state_dir/cdp-state" --json >"$state_dir/assert-invalid-mode.json" || assert_status=$?
  test "$assert_status" -eq 2
  code=invalid_assert_mode
  if [[ "$mode" == regex ]]; then code=invalid_regex; fi
  jq -e --arg code "$code" '.code == $code' "$state_dir/assert-invalid-mode.json" >/dev/null
done
"$binary" assert focused "Agent input" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.focused == true and .assertion.focused_count == 1 and .assertion.active_selector == "input#agent-input" and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "input#agent-input" and .assertion.selector == "input#agent-input"' >/dev/null
jq -e '.assertion == "focused" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" assert css "Click target" background-color "rgb(20, 92, 160)" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.selector == "button#action" and .assertion.property == "background-color" and .assertion.expected == "rgb(20, 92, 160)" and .assertion.actual == "rgb(20, 92, 160)" and .assertion.mode == "exact" and .assertion.count == 1 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action"' >/dev/null
jq -e '.assertion == "css" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" assert role "Click target" button --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.field == "role" and .assertion.expected == "button" and .assertion.actual == "button" and .assertion.count == 1 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action"' >/dev/null
jq -e '.assertion == "role" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" assert name "Click target" "Click target" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.field == "name" and .assertion.expected == "Click target" and .assertion.actual == "Click target" and .assertion.mode == "exact" and .assertion.count == 1 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action"' >/dev/null
jq -e '.assertion == "name" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" fill "Agent input" "trial should not write" --by label --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .fill.trial == true and .fill.filled == false and .locator.strict == true and .resolved_selector == "input#agent-input" and .actionability.trial == true and .actionability.actionable == true and .actionability.checks.visible.passed == true and .actionability.checks.enabled.passed == true and .actionability.checks.editable.passed == true' >/dev/null
"$binary" assert value "Agent input" "locator filled value" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .assertion.actual == "locator filled value"' >/dev/null
"$binary" fill "#hidden-agent-input" "forced hidden value" --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "filled" and .fill.force == true and .fill.filled == true and .actionability.force == true and .actionability.actionable == true and (.actionability.skipped_checks | index("visible")) and .actionability.checks.visible.required == false and .actionability.checks.visible.skipped == true and .actionability.checks.visible.passed == false and .actionability.checks.editable.passed == true' >/dev/null
"$binary" assert value "#hidden-agent-input" "forced hidden value" --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .assertion.actual == "forced hidden value"' >/dev/null
"$binary" eval 'const input = document.createElement("input"); input.id = "attribute-hidden"; input.type = "hidden"; input.value = "synthetic-password"; document.body.append(input)' --state-dir "$state_dir/cdp-state" --json >/dev/null
for selector in '#unnamed-password' '#attribute-hidden'; do
  "$binary" assert attribute "$selector" value synthetic-password --timeout 2s --state-dir "$state_dir/cdp-state" --json \
    | jq -e '.matched and .expected == "<redacted>" and .actual == .expected and .assertion.actual == .actual' >/dev/null
done
for expected in synthetic-password synthetic-mismatch; do
  value_status=0
  "$binary" assert value '#unnamed-password' "$expected" --timeout 500ms --poll 100ms --state-dir "$state_dir/cdp-state" --json >"$state_dir/password-assertion.json" || value_status=$?
  if [[ "$expected" == synthetic-password ]]; then
    test "$value_status" -eq 0
    jq -e '.matched and .expected == "[redacted]" and .actual == "[redacted]" and .assertion.control.value == "[redacted]"' "$state_dir/password-assertion.json" >/dev/null
  else
    test "$value_status" -eq 5
    jq -e '.code == "timeout" and .data.diff.reason == "different" and .data.actual == "[redacted]" and (.data.diff | has("expected_snippet") or has("actual_snippet") | not)' "$state_dir/password-assertion.json" >/dev/null
  fi
  if rg -q 'synthetic-(password|mismatch)' "$state_dir/password-assertion.json"; then
    exit 1
  fi
done
"$binary" select "Plan" pro --by label --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .select.trial == true and .select.selected == false and .select.value == "pro" and .locator.strict == true and .resolved_selector == "select#plan" and .actionability.trial == true and .actionability.actionable == true and .actionability.checks.visible.passed == true and .actionability.checks.enabled.passed == true and ((.actionability.required_checks | index("stable")) == null) and ((.actionability.required_checks | index("receives_events")) == null)' >/dev/null
"$binary" select "Plan" pro --by label --wait-text "Plan selected: pro" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "selected" and .select.selected == true and .select.verified == true and .select.value == "pro" and .select.previous == "free" and .select.matched_by == "value" and (.select.selected_values | index("pro")) and .verification.kind == "text" and .verification.needle == "Plan selected: pro" and .verification.matched == true and .locator.strict == true and .resolved_selector == "select#plan" and .actionability.actionable == true and .actionability.checks.visible.passed == true and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" assert value "Plan" pro --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "select#plan" and .assertion.actual == "pro"' >/dev/null
"$binary" select "#hidden-plan" pro --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "selected" and .select.force == true and .select.selected == true and .select.value == "pro" and .actionability.force == true and .actionability.actionable == true and (.actionability.skipped_checks | index("visible")) and .actionability.checks.visible.required == false and .actionability.checks.visible.skipped == true and .actionability.checks.visible.passed == false and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" eval 'document.querySelector("#subscribe").scrollIntoView({block:"center"})' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
if ! check_trial_output="$("$binary" check "Subscribe" --by role --role checkbox --trial --state-dir "$state_dir/cdp-state" --json)"; then
  printf '%s\n' "$check_trial_output" >&2
  exit 1
fi
if ! jq -e '.ok == true and .action == "trial" and .check.trial == true and .check.checked == false and .check.desired_checked == true and .check.changed == false and ((.check.already // false) == false) and .locator.strict == true and .resolved_selector == "input#subscribe" and .actionability.trial == true and .actionability.actionable == true and .actionability.checks.visible.passed == true and .actionability.checks.stable.passed == true and .actionability.checks.receives_events.passed == true and .actionability.checks.enabled.passed == true' <<<"$check_trial_output" >/dev/null; then
  printf '%s\n' "$check_trial_output" >&2
  exit 1
fi
"$binary" check "Subscribe to newsletter" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "checked" and .check.checked == true and .check.desired_checked == true and .check.previous_checked == false and .check.changed == true and .check.type == "checkbox" and .check.role == "checkbox" and .locator.strict == true and .resolved_selector == "input#subscribe" and .actionability.actionable == true and .actionability.checks.receives_events.passed == true and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" assert checked "Subscribe to newsletter" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/checked-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.checked == true and .assertion.unchecked == false and .assertion.checked_count == 1 and .assertion.unchecked_count == 0 and .assertion.unsupported_count == 0 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "input#subscribe" and .assertion.items[0].role == "checkbox"' >/dev/null
jq -e '.assertion == "checked" and .matched and .checked_count == 1 and (has("selector") or has("items") | not)' "$state_dir/checked-evidence.json" >/dev/null
"$binary" uncheck "Subscribe to newsletter" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "unchecked" and .uncheck.checked == false and .uncheck.desired_checked == false and .uncheck.previous_checked == true and .uncheck.changed == true and .uncheck.type == "checkbox" and .uncheck.role == "checkbox" and .locator.strict == true and .resolved_selector == "input#subscribe" and .actionability.actionable == true and .actionability.checks.receives_events.passed == true and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" assert unchecked "Subscribe to newsletter" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.checked == false and .assertion.unchecked == true and .assertion.checked_count == 0 and .assertion.unchecked_count == 1 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "input#subscribe"' >/dev/null
"$binary" assert indeterminate "Partial selection" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.indeterminate == true and .assertion.indeterminate_count == 1 and .assertion.checked_count == 0 and .assertion.unchecked_count == 0 and .assertion.unsupported_count == 0 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "input#partial-selection" and .assertion.items[0].indeterminate == true' >/dev/null
"$binary" check "#covered-checkbox" --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "checked" and .check.checked == true and .check.force == true and .check.changed == true and .actionability.force == true and .actionability.actionable == true and (.actionability.skipped_checks | index("receives_events")) and .actionability.checks.receives_events.required == false and .actionability.checks.receives_events.skipped == true and .actionability.checks.receives_events.passed == false and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" assert checked "#covered-checkbox" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.checked == true and .assertion.checked_count == 1 and .assertion.unsupported_count == 0 and .assertion.items[0].id == "covered-checkbox" and .assertion.items[0].type == "checkbox"' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" check "Below fold checkbox" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "checked" and .check.checked == true and .check.desired_checked == true and .check.previous_checked == false and .check.changed == true and .locator.strict == true and .resolved_selector == "input#below-fold-checkbox" and .auto_scroll.before.in_viewport == false and .auto_scroll.after.in_viewport == true and .auto_scroll.changed == true and .actionability.actionable == true and .actionability.checks.receives_events.passed == true and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" uncheck "Below fold checkbox" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "unchecked" and .uncheck.checked == false and .uncheck.desired_checked == false and .uncheck.previous_checked == true and .uncheck.changed == true and .locator.strict == true and .resolved_selector == "input#below-fold-checkbox" and .auto_scroll.before.in_viewport == false and .auto_scroll.after.in_viewport == true and .auto_scroll.changed == true and .actionability.actionable == true and .actionability.checks.receives_events.passed == true and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" assert text "Click target" "Click target" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action" and .assertion.selector == "button#action" and .assertion.actual == "Click target"' >/dev/null
jq -e '.assertion == "text" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
text_status=0
"$binary" assert text "#action" "Absent synthetic text" --mode exact --timeout 500ms --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json >"$state_dir/text-result.json" || text_status=$?
test "$text_status" -eq 5
jq -e '.code == "timeout" and .data.artifact.type == "assert-text" and .data.matched == false and .data.elapsed_ms >= 450 and .data.expected == "Absent synthetic text" and .data.actual == .data.assertion.actual and .data.diff == .data.assertion.diff and .data.diff.reason == "different"' "$state_dir/text-result.json" >/dev/null
jq -e '.assertion == "text" and (.matched | not) and .count == 1 and (.diff | has("expected_length") and (has("expected_snippet") or has("actual_snippet") | not))' "$state_dir/locator-evidence.json" >/dev/null
"$binary" assert visible "Click target" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/visible-evidence.json" --json \
  | jq -e '.ok == true and .matched == true and .elapsed_ms >= .assertion.elapsed_ms and .expected == "visible" and .actual == "visible" and has("diff") and .diff == null and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action" and .assertion.selector == "button#action" and .assertion.visible == true and .assertion.visible_count == 1' >/dev/null
jq -e '.assertion == "visible" and .matched and .visible_count == 1 and (has("selector") or has("items") | not)' "$state_dir/visible-evidence.json" >/dev/null
hidden_status=0
"$binary" assert hidden "Click target" --by role --role button --timeout 500ms --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/hidden-evidence.json" --json >"$state_dir/hidden-result.json" || hidden_status=$?
test "$hidden_status" -eq 5
jq -e '.code == "timeout" and .data.artifact.type == "assert-hidden"' "$state_dir/hidden-result.json" >/dev/null
jq -e '.assertion == "hidden" and (.matched | not) and .visible_count == 1 and .attempts > 0 and (has("selector") or has("items") | not)' "$state_dir/hidden-evidence.json" >/dev/null
"$binary" assert hidden "Dismiss" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#dismiss" and .assertion.selector == "button#dismiss" and .assertion.hidden == true and .assertion.visible_count == 0 and .assertion.hidden_count == 1' >/dev/null
"$binary" assert attached "Click target" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action" and .assertion.selector == "button#action" and .assertion.attached == true and .assertion.detached == false and .assertion.count == 1 and .assertion.items[0].role == "button"' >/dev/null
"$binary" assert detached "#not-present" --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/detached-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .assertion.selector == "#not-present" and .assertion.attached == false and .assertion.detached == true and .assertion.count == 0' >/dev/null
jq -e '.assertion == "detached" and .matched and .count == 0 and .detached and (has("selector") or has("items") | not)' "$state_dir/detached-evidence.json" >/dev/null
attached_status=0
"$binary" assert attached "#not-present" --timeout 500ms --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/attached-evidence.json" --json >"$state_dir/attached-result.json" || attached_status=$?
test "$attached_status" -eq 5
jq -e '.code == "timeout" and .data.artifact.type == "assert-attached"' "$state_dir/attached-result.json" >/dev/null
jq -e '.assertion == "attached" and (.matched | not) and .count == 0 and .attempts > 0 and (has("selector") or has("items") | not)' "$state_dir/attached-evidence.json" >/dev/null
"$binary" assert enabled "Click target" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/enabled-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#action" and .assertion.selector == "button#action" and .assertion.enabled == true and .assertion.enabled_count == 1 and .assertion.disabled_count == 0' >/dev/null
jq -e '.assertion == "enabled" and .matched and .enabled_count == 1 and (has("selector") or has("items") | not)' "$state_dir/enabled-evidence.json" >/dev/null
"$binary" assert disabled "Disabled target" --by role --role button --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#disabled-action" and .assertion.selector == "button#disabled-action" and .assertion.disabled == true and .assertion.enabled_count == 0 and .assertion.disabled_count == 1 and (.assertion.items[0].disabled_reason | index("native_disabled"))' >/dev/null
"$binary" assert editable "Agent input" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "input#agent-input" and .assertion.selector == "input#agent-input" and .assertion.editable == true and .assertion.editable_count == 1 and .assertion.read_only_count == 0 and .assertion.disabled_count == 0' >/dev/null
"$binary" assert readonly "Read-only notes" --by label --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/readonly-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "textarea#readonly-notes" and .assertion.selector == "textarea#readonly-notes" and .assertion.read_only == true and .assertion.editable_count == 0 and .assertion.read_only_count == 1 and (.assertion.items[0].read_only_reason | index("native_readonly"))' >/dev/null
jq -e '.assertion == "readonly" and .matched and .read_only_count == 1 and (has("selector") or has("items") | not)' "$state_dir/readonly-evidence.json" >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" click "Click target" --by role --role button --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "clicked" and .locator.strict == true and .resolved_selector == "button#action" and .click.selector == "button#action" and .page_state.same_target == true and .actionability.actionable == true and .actionability.checks.receives_events.passed == true' >/dev/null
"$binary" click "Click target" --by role --role button --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .click.trial == true and .click.clicked == false and .locator.strict == true and .resolved_selector == "button#action" and .actionability.trial == true and .actionability.actionable == true and .actionability.checks.visible.passed == true and .actionability.checks.stable.passed == true and .actionability.checks.receives_events.passed == true and .actionability.checks.enabled.passed == true' >/dev/null
"$binary" click "#covered-action" --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "clicked" and .click.force == true and .click.clicked == true and .actionability.force == true and .actionability.actionable == true and (.actionability.skipped_checks | index("receives_events")) and .actionability.checks.receives_events.required == false and .actionability.checks.receives_events.skipped == true and .actionability.checks.receives_events.passed == false and .actionability.checks.enabled.passed == true' >/dev/null
hydrated_dir="$state_dir/rendered-extract-hydrated"
hydrated_report="$state_dir/rendered-extract-hydrated.json"
"$binary" eval '(() => { const main = document.querySelector("main"); main.innerHTML = "<p>Loading</p>"; setTimeout(() => { main.innerHTML = "<article><h1>Hydrated extraction marker</h1><p>The delayed application content now contains enough meaningful words to satisfy every configured extraction quality threshold.</p><p>This second sentence proves the workflow waited for hydrated content and then observed a full stable interval before capture.</p></article>"; }, 800); return true; })()' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .result.value == true' >/dev/null
"$binary" workflow rendered-extract --target-index 1 --selector main --state-dir "$state_dir/cdp-state" --out-dir "$hydrated_dir" --min-visible-words 12 --min-markdown-words 12 --min-html-chars 64 --wait 5s --settle 1s --json >"$hydrated_report"
jq -e --arg dir "$hydrated_dir" '
  .ok == true and
  .workflow.created_page == false and
  .workflow.reused_page == true and
  .target_index == 1 and
  .workflow.closed == false and
  .readiness.thresholds_met == true and
  .readiness.content_settled_seen == true and
  .readiness.outcome == "settled" and
  .readiness.settle == "1s" and
  (.readiness.settled_for | type == "string" and . != "0s") and
  .readiness.poll_count >= 3 and
  .readiness.capture_consistency_checked == true and
  .readiness.capture_consistent == true and
  .quality.passed == true and
  .artifacts.visible_txt == ($dir + "/visible.txt")
' "$hydrated_report" >/dev/null
require_artifact "$hydrated_dir/visible.txt"
grep -F "Hydrated extraction marker" "$hydrated_dir/visible.txt" >/dev/null
rendered_dir="$state_dir/rendered-extract"
"$binary" workflow rendered-extract "$app_url" --state-dir "$state_dir/cdp-state" --out-dir "$rendered_dir" --wait 5s --json \
  | jq -e --arg dir "$rendered_dir" '.ok == true and .workflow.name == "rendered-extract" and .readiness.navigated_from_about_blank == true and .readiness.thresholds_met == true and .readiness.content_settled_seen == true and .readiness.outcome == "settled" and .readiness.capture_consistency_checked == true and .readiness.capture_consistent == true and .target.url != "about:blank" and .quality.passed == true and .quality.visible_word_count > 5 and .quality.html_length > 64 and .artifacts.visible_txt == ($dir + "/visible.txt") and .artifacts.markdown == ($dir + "/page.md") and .artifacts.links_json == ($dir + "/links.json")' >/dev/null
require_artifact "$rendered_dir/visible.txt"
require_artifact "$rendered_dir/html.json"
require_artifact "$rendered_dir/page.md"
require_artifact "$rendered_dir/links.json"
rendered_baseline_tabs="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq '.pages | length')"
rendered_reuse_dir="$state_dir/rendered-extract-reuse"
"$binary" workflow rendered-extract --url-contains "$app_url" --reload --state-dir "$state_dir/cdp-state" --out-dir "$rendered_reuse_dir" --wait 5s --json \
  | jq -e '.ok == true and .workflow.trigger == "reload" and .workflow.created_page == false and .workflow.reused_page == true and .workflow.reloaded == true and .workflow.closed == false and .workflow.cleanup.skipped == true and .workflow.cleanup.reason == "caller_owned"' >/dev/null
rendered_after_reuse_tabs="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq '.pages | length')"
test "$rendered_after_reuse_tabs" -eq "$rendered_baseline_tabs"
rendered_blocked_out="$state_dir/rendered-extract-not-a-directory"
printf 'synthetic fixture\n' >"$rendered_blocked_out"
rendered_failure_json="$state_dir/rendered-extract-failure.json"
set +e
"$binary" workflow rendered-extract "$app_url" --state-dir "$state_dir/cdp-state" --out-dir "$rendered_blocked_out" --wait 1s --settle 0s --json >"$rendered_failure_json"
rendered_failure_code=$?
set -e
test "$rendered_failure_code" -eq 10
jq -e '.ok == false and .code == "artifact_write_failed"' "$rendered_failure_json" >/dev/null
rendered_after_failure_tabs="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq '.pages | length')"
test "$rendered_after_failure_tabs" -eq "$rendered_baseline_tabs"
"$binary" snapshot --selector article --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .snapshot.selector == "article" and (.snapshot.items | length >= 1)' >/dev/null
"$binary" snapshot --selector "#missing-empty-fixture" --diagnose-empty --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .snapshot.count == 0 and (.warnings | length >= 1) and .diagnostics.selector_matched == false and .diagnostics.document_ready_state != "" and (.diagnostics.suggested_commands | length >= 1)' >/dev/null
"$binary" html "#missing-empty-fixture" --diagnose-empty --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .html.count == 0 and (.warnings | length >= 1) and .diagnostics.selector_match_count == 0 and (.diagnostics.possible_causes | index("selector_matched_zero"))' >/dev/null
"$binary" click "#action" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "clicked" and .click.clicked == true and .click.selector == "#action" and .target.url == .after_target.url and .final_target.url == .after_target.url and .page_state.same_target == true and .page_state.url_changed == false and .actionability.actionable == true' >/dev/null
"$binary" workflow action-capture --target-index 1 --action click:#action --state-dir "$state_dir/cdp-state" --wait-before 0s --wait-after 250ms --json \
  | jq -e '.ok == true and .workflow.include == ["console", "network", "websocket"] and .final_target.id == .target.id and (has("dom") or has("text") | not)' >/dev/null
# Keep the fixture on the owned demo page and prevent actual submissions.
"$binary" eval '(() => {
  const form = document.createElement("form");
  form.method = "post";
  form.innerHTML = `<input name="user" required value="synthetic-user"><input name="password" type="password" required value="synthetic-password"><input name="nonce" type="hidden" value="synthetic-token"><button id="login-submit"><span>Submit synthetic login</span></button>`;
  document.body.prepend(form);
  window.demoSubmitEvents = [];
  window.demoSubmitCount = 0;
  let hydrating = true;
  form.addEventListener("formdata", event => { if (hydrating) event.formData.set("user", "synthetic-stale"); });
  document.querySelector("#login-submit").addEventListener("click", event => window.demoSubmitEvents.push(event.isTrusted));
  form.addEventListener("submit", event => { event.preventDefault(); window.demoSubmitCount += 1; });
  window.finishDemoHydration = () => { hydrating = false; };
  return true;
})()' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" click "#login-submit" --form-submit-token nonce --state-dir "$state_dir/cdp-state" --json >"$state_dir/form-preflight.json" || test "$?" -eq 1
jq -e '.code == "form_preflight_failed" and (.data.form_preflight == {ready:false,same_origin:true,post:true,hidden_token_present:true,form_data_matches:false})' "$state_dir/form-preflight.json" >/dev/null
"$binary" eval 'window.finishDemoHydration()' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" click "#login-submit span" --timeout 2s --wait-text "Missing result for synthetic login" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == false and .click.strategy == "dom" and .click.form_submit and .click.verified == false' >/dev/null
"$binary" click "#login-submit" --form-submit-token nonce --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .click.strategy == "raw-input" and (.click.form_preflight == {ready:true,same_origin:true,post:true,hidden_token_present:true,form_data_matches:true})' >/dev/null
"$binary" wait eval 'JSON.stringify(window.demoSubmitEvents) === "[false,true]" && window.demoSubmitCount === 2' --timeout 2s --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" eval 'document.querySelector("#login-submit").form.remove()' --state-dir "$state_dir/cdp-state" --json >/dev/null
action_capture_dir="$state_dir/action-capture"
mkdir -p "$action_capture_dir"
"$binary" workflow action-capture --target-index 1 --action click:#action --state-dir "$state_dir/cdp-state" --wait-before 0s --wait-after 250ms --include network,console,dom,text,a11y --evidence-out-dir "$action_capture_dir" --json \
  | jq -e --arg before "$action_capture_dir/action-capture.before.text.json" --arg after "$action_capture_dir/action-capture.after.dom.json" --arg before_a11y "$action_capture_dir/action-capture.before.a11y.json" --arg after_a11y "$action_capture_dir/action-capture.after.a11y.json" --arg network "$action_capture_dir/action-capture.action.network.json" --arg console "$action_capture_dir/action-capture.action.console.json" --arg manifest "$action_capture_dir/action-capture.manifest.json" '.ok == true and .target_index == 1 and .workflow.name == "action-capture" and .action.type == "click" and .evidence.artifact_count == 9 and .evidence.before.text.artifact.path == $before and .evidence.after.dom.artifact.path == $after and .evidence.before.a11y.artifact.path == $before_a11y and .evidence.after.a11y.artifact.path == $after_a11y and .evidence.events.network.artifact.path == $network and .evidence.events.console.artifact.path == $console and .evidence.manifest.artifact.path == $manifest and .evidence.manifest.referenced_artifact_count == 8 and (.artifacts | length >= 9) and (has("dom") or has("text") | not)' >/dev/null
require_artifact "$action_capture_dir/action-capture.before.text.json"
require_artifact "$action_capture_dir/action-capture.before.dom.json"
require_artifact "$action_capture_dir/action-capture.before.a11y.json"
require_artifact "$action_capture_dir/action-capture.after.text.json"
require_artifact "$action_capture_dir/action-capture.after.dom.json"
require_artifact "$action_capture_dir/action-capture.after.a11y.json"
require_artifact "$action_capture_dir/action-capture.action.network.json"
require_artifact "$action_capture_dir/action-capture.action.console.json"
require_artifact "$action_capture_dir/action-capture.manifest.json"
"$binary" workflow console-errors --target-index 1 --wait 250ms --limit 1 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .target_index == 1 and .target.id != "" and .workflow.name == "console-errors" and .workflow.count == (.messages | length)' >/dev/null
console_history_page="$("$binary" open 'data:text/html,<title>Console history probe</title>' --new-tab --state-dir "$state_dir/cdp-state" --json | jq -er '.page.id')"
console_history_args=(--target "$console_history_page" --state-dir "$state_dir/cdp-state" --json)
"$binary" eval 'console.error("old synthetic console error"); true' "${console_history_args[@]}" >/dev/null
sleep 4
"$binary" eval 'console.warn("recent synthetic console warning"); true' "${console_history_args[@]}" >/dev/null
"$binary" workflow console-errors --wait 0s "${console_history_args[@]}" \
  | jq -e '[.messages[].text] | index("old synthetic console error") != null' >/dev/null
"$binary" workflow console-errors --since 3s --wait 0s --limit 1 "${console_history_args[@]}" \
  | jq -e '.ok and .since == "3s" and (.workflow.truncated | not) and [.messages[].text] == ["recent synthetic console warning"]' >/dev/null
"$binary" page close "${console_history_args[@]}" | jq -e '.target_gone' >/dev/null
"$binary" workflow network-failures --target-index 1 --wait 250ms --limit 1 --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .target_index == 1 and .target.id != "" and .workflow.name == "network-failures" and .workflow.count == (.requests | length)' >/dev/null
"$binary" fill "#agent-input" "filled value" --wait-text "Suggestion ready: filled value" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "filled" and .fill.filled == true and .fill.verified == true and .fill.value == "filled value" and .verification.kind == "text" and .verification.needle == "Suggestion ready: filled value" and .verification.matched == true and .actionability.actionable == true' >/dev/null
"$binary" type "#agent-input" " plus typed" --wait-text "Suggestion ready: filled value plus typed" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "typed" and .type.typing == true and .type.verified == true and .type.typed == " plus typed" and .verification.kind == "text" and .verification.needle == "Suggestion ready: filled value plus typed" and .verification.matched == true' >/dev/null
"$binary" press Enter "Agent input" --by label --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .press.trial == true and .press.dispatched == false and .locator.strict == true and .resolved_selector == "input#agent-input" and .actionability.actionable == true and .actionability.required_checks == ["attached"] and .actionability.checks.attached.passed == true and .actionability.checks.visible.required == false' >/dev/null
"$binary" press Enter "Agent input" --by label --wait-text "Submitted from press" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "pressed" and .press.dispatched == true and .press.key == "Enter" and .press.verified == true and .press.selector == "input#agent-input" and .verification.kind == "text" and .verification.needle == "Submitted from press" and .verification.matched == true and .locator.strict == true and .resolved_selector == "input#agent-input" and .actionability.actionable == true and .actionability.required_checks == ["attached"]' >/dev/null
"$binary" press Enter --selector "#agent-input" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "pressed" and .press.dispatched == true and .press.key == "Enter"' >/dev/null
# Check browser default selection behavior and the absence of printable keypress.
"$binary" eval '(() => { const editor = document.createElement("textarea"); editor.id = "native-key-editor"; editor.value = "alpha beta"; editor.style.cssText = "position: fixed; top: 0; left: 0"; document.body.append(editor); editor.focus({preventScroll: true}); editor.setSelectionRange(0, 5); window.nativeKeyEvents = []; for (const type of ["keydown", "keypress", "keyup"]) editor.addEventListener(type, event => window.nativeKeyEvents.push([event.type, event.key, event.isTrusted])); })()' --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" press ArrowRight --selector "#native-key-editor" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.press.dispatched == true' >/dev/null
"$binary" eval '(() => { const editor = document.querySelector("#native-key-editor"); return [editor.value, editor.selectionStart, editor.selectionEnd, window.nativeKeyEvents]; })()' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.result.value == ["alpha beta", 5, 5, [["keydown", "ArrowRight", true], ["keyup", "ArrowRight", true]]]' >/dev/null
# On macOS, Control+Shift+End emits events without extending the selection.
# Select the final word of this single-line fixture using its native shortcut.
extend_selection=Control+Shift+End
if [[ "$(uname -s)" == Darwin ]]; then
  extend_selection=Alt+Shift+ArrowRight
fi
"$binary" press "$extend_selection" --selector "#native-key-editor" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.press.dispatched == true' >/dev/null
"$binary" eval '(() => { const editor = document.querySelector("#native-key-editor"); const selection = [editor.value, editor.selectionStart, editor.selectionEnd]; editor.remove(); return selection; })()' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.result.value == ["alpha beta", 5, 10]' >/dev/null
"$binary" hover "Click target" --by role --role button --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .resolved_selector == "button#action" and .hover.trial == true and .hover.hovered == false and .actionability.actionable == true and ((.actionability.required_checks | index("enabled")) == null)' >/dev/null
"$binary" hover "Click target" --by role --role button --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "hovered" and .resolved_selector == "button#action" and .hover.hovered == true and .hover.count >= 1 and .actionability.actionable == true' >/dev/null
"$binary" hover "#covered-action" --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "hovered" and .hover.hovered == true and .hover.force == true and .actionability.force == true and (.actionability.skipped_checks | index("receives_events")) and .actionability.checks.receives_events.skipped == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" hover "scroll-target" --by test-id --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "hovered" and .resolved_selector == "button#scroll-target" and .hover.hovered == true and .auto_scroll.before.in_viewport == false and .auto_scroll.after.in_viewport == true and .auto_scroll.changed == true and .actionability.actionable == true and .actionability.checks.receives_events.passed == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" drag "scroll-target" 8 12 --by test-id --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "dragged" and .resolved_selector == "button#scroll-target" and .drag.dragged == true and .drag.delta_x == 8 and .drag.delta_y == 12 and .auto_scroll.before.in_viewport == false and .auto_scroll.after.in_viewport == true and .auto_scroll.changed == true and .actionability.actionable == true and .actionability.checks.receives_events.passed == true' >/dev/null
"$binary" eval 'document.querySelector("#drag-target").scrollIntoView({block:"center"})' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" drag "drag-target" 8 12 --by test-id --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .resolved_selector == "div#drag-target" and .drag.trial == true and .drag.dragged == false and .drag.delta_x == 8 and .drag.delta_y == 12 and .actionability.actionable == true and ((.actionability.required_checks | index("enabled")) == null)' >/dev/null
"$binary" drag "drag-target" 8 12 --by test-id --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "dragged" and .resolved_selector == "div#drag-target" and .drag.dragged == true and .drag.delta_x == 8 and .drag.delta_y == 12 and .actionability.actionable == true' >/dev/null
"$binary" drag "#covered-action" 8 12 --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "dragged" and .drag.dragged == true and .drag.force == true and .actionability.force == true and (.actionability.skipped_checks | index("receives_events")) and .actionability.checks.receives_events.skipped == true' >/dev/null
upload_file="$state_dir/upload.txt"
printf 'synthetic upload\n' >"$upload_file"
"$binary" file "Upload file" "$upload_file" --by label --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .file.accepted == true and .file.file_set == false and .file.trial == true and .file.file_name == "upload.txt" and .file.content_omitted == true and .locator.strict == true and .resolved_selector == "input#upload-file" and .actionability.trial == true and .actionability.actionable == true and .actionability.required_checks == ["attached"] and .actionability.checks.attached.passed == true and .actionability.checks.visible.required == false' >/dev/null
"$binary" file "Upload file" "$upload_file" --by label --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "file_set" and .file.accepted == true and .file.file_set == true and ((.file.trial // false) == false) and .file.file_name == "upload.txt" and .file.content_omitted == true and .locator.strict == true and .resolved_selector == "input#upload-file" and .actionability.actionable == true and .actionability.required_checks == ["attached"]' >/dev/null
"$binary" file "#hidden-upload" "$upload_file" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "file_set" and .file.file_set == true and .actionability.actionable == true and .actionability.checks.visible.required == false and .actionability.checks.visible.skipped == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" click "scroll-target" --by test-id --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "clicked" and .resolved_selector == "button#scroll-target" and .click.clicked == true and .auto_scroll.before.in_viewport == false and .auto_scroll.after.in_viewport == true and .auto_scroll.changed == true and .actionability.actionable == true and .actionability.checks.receives_events.passed == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" scroll "scroll-target" --by test-id --trial --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "trial" and .scroll.trial == true and .scroll.scrolled == false and .scroll.changed == false and .scroll.before.in_viewport == false and .scroll.after.in_viewport == false and .locator.strict == true and .resolved_selector == "button#scroll-target" and .actionability.actionable == true and .actionability.required_checks == ["attached","stable"] and .actionability.checks.stable.passed == true and .actionability.checks.visible.required == false and .actionability.checks.in_viewport.required == false' >/dev/null
"$binary" scroll "scroll-target" --by test-id --block center --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "scrolled" and .scroll.scrolled == true and .scroll.changed == true and .scroll.before.in_viewport == false and .scroll.after.in_viewport == true and .scroll.block == "center" and .scroll.inline == "nearest" and .locator.strict == true and .resolved_selector == "button#scroll-target" and .actionability.actionable == true and .actionability.required_checks == ["attached","stable"]' >/dev/null
"$binary" assert in-viewport "scroll-target" --by test-id --timeout 2s --poll 100ms --state-dir "$state_dir/cdp-state" --out "$state_dir/locator-evidence.json" --json \
  | jq -e '.ok == true and .assertion.passed == true and .assertion.in_viewport == true and .assertion.in_viewport_count == 1 and .assertion.out_of_viewport_count == 0 and .assertion.attempts >= 1 and .assertion.poll_interval == "100ms" and .locator.strict == true and .resolved_selector == "button#scroll-target"' >/dev/null
jq -e '.assertion == "in-viewport" and .matched and .count > 0 and .attempts > 0 and (has("selector") or has("items") or has("expected") or has("actual") | not)' "$state_dir/locator-evidence.json" >/dev/null
"$binary" frames --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and (.frames | length >= 1)' >/dev/null
frame_state="$state_dir/cdp-state"
frame_parent="$("$binary" open "$app_url/popup?frame-parent" --state-dir "$frame_state" --json | jq -er '.page.id')"
"$binary" wait eval 'document.querySelector("h1")?.textContent === "Popup target ready"' --target "$frame_parent" --state-dir "$frame_state" --timeout 10s --json >/dev/null
frame_url="${app_url/127.0.0.1/localhost}/popup?frame-child"
frame_src="$(jq -nc --arg url "$frame_url" '$url')"
"$binary" eval "new Promise(resolve => { const frame = document.createElement('iframe'); frame.onload = resolve; frame.src = $frame_src; document.body.append(frame); }).then(() => true)" --target "$frame_parent" --state-dir "$frame_state" --json >/dev/null
frame_id=""
for _ in {1..20}; do
  if frame_id="$("$binary" targets --type iframe --state-dir "$frame_state" --json | jq -er --arg url "$frame_url" '.targets[] | select(.url == $url) | .id')"; then
    break
  fi
  sleep 0.1
done
test -n "$frame_id"
frame_path="$state_dir/frame-text.txt"
"$binary" text h1 --target "$frame_parent" --frame "$frame_id" --out "$frame_path" --state-dir "$frame_state" --json \
  | jq -e --arg parent "$frame_parent" --arg id "$frame_id" --arg path "$frame_path" '.ok and .parent_target_id == $parent and .frame_id == $id and .path == $path and .count == 1 and (has("text") | not)' >/dev/null
test "$(cat "$frame_path")" = 'Popup target ready'
if "$binary" text h1 --target "$collector_target_id" --frame "$frame_id" --out "$state_dir/foreign-frame.txt" --state-dir "$frame_state" --json >"$state_dir/frame-error.json"; then
  exit 1
fi
jq -e '.ok == false and .data.stage == "frame_owner"' "$state_dir/frame-error.json" >/dev/null
test ! -e "$state_dir/foreign-frame.txt"
"$binary" locator find 'Popup target ready' --by role --role heading --exact --target "$frame_parent" --frame "$frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg parent "$frame_parent" --arg id "$frame_id" '.ok and .parent_target_id == $parent and .frame_id == $id and .locator.count == 1 and .matches[0].name == "Popup target ready" and any(.next_commands[]; startswith("cdp click ") and contains("--by role") and contains($parent) and contains($id))' >/dev/null
nested_url="$frame_url-nested"
nested_source="$(jq -nc --arg url "$nested_url" '{expression:("new Promise(resolve => { const frame = document.createElement(\"iframe\"); frame.style = \"position:fixed;top:4px;left:4px;z-index:10000\"; frame.onload = () => resolve(true); frame.src = "+($url | tojson)+"; document.body.append(frame); })"),awaitPromise:true,returnByValue:true}')"
"$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params "$nested_source" --state-dir "$frame_state" --json \
  | jq -e '.result.result.value == true' >/dev/null
nested_frame_id="$("$binary" protocol exec Page.getFrameTree --target "$frame_id" --target-type iframe --state-dir "$frame_state" --json \
  | jq -er --arg url "$nested_url" '.result.frameTree.childFrames[] | select(.frame.url == $url) | .frame.id')"
"$binary" locator find 'Popup target ready' --by role --role heading --exact --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg parent "$frame_parent" --arg id "$nested_frame_id" '.ok and .parent_target_id == $parent and .frame_id == $id and .locator.count == 1' >/dev/null
if "$binary" locator find 'Popup target ready' --by role --role heading --target "$collector_target_id" --frame "$nested_frame_id" --state-dir "$frame_state" --json >"$state_dir/foreign-frame-locator.json"; then
  exit 1
fi
jq -e '.ok == false and .data.stage == "frame_owner"' "$state_dir/foreign-frame-locator.json" >/dev/null
frame_button='(() => { const button = document.createElement("button"); button.id = "owned-click"; button.innerHTML = "<span>Owned click</span>"; button.onclick = event => { window.ownedClicks = (window.ownedClicks || 0) + 1; window.ownedClickTrusted = event.isTrusted; setTimeout(() => button.dataset.done = "yes", 100); }; document.body.prepend(button); return true; })()'
frame_world="$("$binary" protocol exec Page.createIsolatedWorld --target "$frame_id" --target-type iframe --params "$(jq -nc --arg id "$nested_frame_id" '{frameId:$id}')" --state-dir "$frame_state" --json | jq -er '.result.executionContextId')"
frame_eval() {
  "$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params "$(jq -nc --arg expression "$1" --argjson contextId "$frame_world" '{expression:$expression,contextId:$contextId,returnByValue:true}')" --state-dir "$frame_state" --json
}
frame_eval '(() => { const button = document.createElement("button"); button.textContent = "Snapshot frame probe"; button.id = "snapshot-frame-probe"; button.onclick = event => button.dataset.trusted = String(event.isTrusted); button.onmouseenter = () => button.dataset.hovered = "yes"; document.body.prepend(button); return true; })()' | jq -e '.result.result.value' >/dev/null
frame_snapshot_ref="$("$binary" a11y snapshot --frame "$nested_frame_id" --target "$frame_parent" --refs --state-dir "$frame_state" --json \
  | jq -er --arg frame "$nested_frame_id" 'select(.ok and .frame_id == $frame) | . as $report | .references | to_entries[] | select($report.lines[(.key | tonumber) - 1] | contains("Snapshot frame probe")) | .value')"
"$binary" hover "$frame_snapshot_ref" --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .hover.hovered' >/dev/null
frame_eval 'document.querySelector("#snapshot-frame-probe").dataset.hovered === "yes"' | jq -e '.result.result.value' >/dev/null
"$binary" click "$frame_snapshot_ref" --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .click.clicked' >/dev/null
frame_eval '(() => { const button = document.querySelector("#snapshot-frame-probe"); if (button.dataset.trusted !== "true") return false; button.replaceWith(button.cloneNode(true)); return true; })()' | jq -e '.result.result.value' >/dev/null
if "$binary" click "$frame_snapshot_ref" --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json >"$state_dir/stale-frame-snapshot.json"; then
  exit 1
fi
jq -e '.code == "stale_snapshot_reference"' "$state_dir/stale-frame-snapshot.json" >/dev/null
if "$binary" hover "$frame_snapshot_ref" --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json >"$state_dir/stale-frame-hover.json"; then
  exit 1
fi
jq -e '.code == "stale_snapshot_reference"' "$state_dir/stale-frame-hover.json" >/dev/null
frame_eval 'document.querySelector("#snapshot-frame-probe").remove(); true' | jq -e '.result.result.value' >/dev/null
frame_field='(() => { const field = document.createElement("input"); field.id = "owned-fill"; field.setAttribute("aria-label", "Owned field"); field.value = "untouched"; field.oninput = () => field.dataset.filled = "yes"; document.body.prepend(field); return true; })()'
"$binary" eval "$frame_field" --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
frame_eval "${frame_field/untouched/nested-only}" | jq -e '.result.result.value' >/dev/null
"$binary" locator find 'Owned field' --by label --exact --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg scope " --target $frame_parent --frame $nested_frame_id" '.next_commands | length == 2 and (.[0] | startswith("cdp fill ")) and (.[1] | startswith("cdp click ")) and all(.[]; contains("--by label --exact") and endswith($scope))' >/dev/null
"$binary" form values --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and any(.controls[]; .value == "nested-only") and all(.controls[]; .value != "untouched")' >/dev/null
"$binary" form get '#owned-fill' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .control.value == "nested-only"' >/dev/null
if "$binary" form values --target "$collector_target_id" --frame "$nested_frame_id" --state-dir "$frame_state" --json >"$state_dir/foreign-frame-form.json"; then
  exit 1
fi
jq -e '.ok == false and .data.stage == "frame_owner"' "$state_dir/foreign-frame-form.json" >/dev/null
frame_fill_ref="$("$binary" a11y snapshot --selector '#owned-fill' --frame "$nested_frame_id" --target "$frame_parent" --refs --state-dir "$frame_state" --json \
  | jq -er '.references["1"]')"
"$binary" fill "$frame_fill_ref" nested-snapshot --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .fill.previous == "nested-only" and .fill.value == "nested-snapshot"' >/dev/null
"$binary" form get '#owned-fill' --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e '.control.value == "untouched"' >/dev/null
frame_eval 'document.querySelector("#owned-fill").setSelectionRange(0, 99); true' | jq -e '.result.result.value' >/dev/null
"$binary" type "$frame_fill_ref" native-snapshot --strategy insert-text --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .type.strategy == "insert-text" and .type.value == "native-snapshot"' >/dev/null
frame_eval '(() => { const field = document.querySelector("#owned-fill"); field.onkeydown = event => field.dataset.keyEvidence = event.key + ":" + event.isTrusted; return true; })()' | jq -e '.result.result.value' >/dev/null
for key in ArrowLeft x; do
  "$binary" press "$key" "$frame_fill_ref" --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json \
    | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .press.dispatched' >/dev/null
  expected="x:false"
  if [[ "$key" == ArrowLeft ]]; then expected="ArrowLeft:true"; fi
  frame_eval "document.querySelector('#owned-fill').dataset.keyEvidence" | jq -e --arg expected "$expected" '.result.result.value == $expected' >/dev/null
done
frame_eval '(() => { const field = document.querySelector("#owned-fill"); const other = document.createElement("input"); document.body.append(other); other.focus(); field.onfocus = () => other.focus(); return true; })()' | jq -e '.result.result.value' >/dev/null
if "$binary" press ArrowLeft "$frame_fill_ref" --snapshot-ref --frame "$nested_frame_id" --target "$frame_parent" --state-dir "$frame_state" --json >"$state_dir/focus-lost-press.json"; then
  exit 1
fi
jq -e '.code == "input_target_not_focused"' "$state_dir/focus-lost-press.json" >/dev/null
frame_eval 'document.querySelector("#owned-fill").remove(); true' | jq -e '.result.result.value' >/dev/null
if "$binary" wait locator 'Owned field' --by label --strict --target "$frame_parent" --frame "$nested_frame_id" --timeout 3s --state-dir "$frame_state" --json >"$state_dir/frame-locator-timeout.json"; then
  exit 1
fi
if ! jq -e --arg frame "$nested_frame_id" '.code == "timeout" and .data.frame_id == $frame and .data.locator.count == 0' "$state_dir/frame-locator-timeout.json" >/dev/null; then
  jq -c '{code, frame_id: .data.frame_id, locator_count: .data.locator.count}' "$state_dir/frame-locator-timeout.json" >&2
  exit 1
fi
frame_eval "setTimeout(() => { $frame_field }, 500); true" | jq -e '.result.result.value' >/dev/null
"$binary" wait locator 'Owned field' --by label --strict --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .wait.matched and .locator.count == 1' >/dev/null
"$binary" fill 'Owned field' trial --by label --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .fill.trial and (.fill.filled | not)' >/dev/null
"$binary" fill 'Owned field' synthetic --by label --target "$frame_parent" --frame "$nested_frame_id" --wait-selector '[data-filled=yes]' --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" --arg parent "$frame_parent" '.ok and .frame_id == $frame and .parent_target_id == $parent and .fill.previous == "untouched" and .fill.filled and .fill.verified and .verification.matched' >/dev/null
frame_eval 'document.querySelector("#owned-fill").value' | jq -e '.result.result.value == "synthetic"' >/dev/null
frame_editor='(() => { const editor = document.createElement("div"); editor.id = "owned-editor"; editor.contentEditable = "true"; editor.setAttribute("role", "textbox"); editor.setAttribute("aria-label", "Owned editor"); editor.innerHTML = "<strong>Untouched</strong>"; editor.oninput = () => editor.dataset.edited = "yes"; document.body.append(editor); return true; })()'
"$binary" eval "$frame_editor" --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
frame_eval "$frame_editor" | jq -e '.result.result.value' >/dev/null
"$binary" fill 'Owned editor' '<em>plain text</em>' --by role --role textbox --exact --target "$frame_parent" --frame "$nested_frame_id" --wait-selector '#owned-editor[data-edited=yes]' --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .fill.previous == "Untouched" and .fill.value == "<em>plain text</em>" and .fill.verified' >/dev/null
frame_eval 'document.querySelector("#owned-editor").childElementCount === 0' | jq -e '.result.result.value' >/dev/null
"$binary" eval 'document.querySelector("#owned-editor strong").textContent' --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e '.result.value == "Untouched"' >/dev/null
"$binary" eval 'document.querySelector("#owned-fill").value' --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e '.result.value == "untouched"' >/dev/null
frame_eval '(() => { const field = document.querySelector("#owned-fill"); field.oninput = event => field.dataset.trusted = String(event.isTrusted); return true; })()' | jq -e '.result.result.value' >/dev/null
"$binary" type 'Owned field' ' typed' --by label --strategy insert-text --target "$frame_parent" --frame "$nested_frame_id" --wait-selector '[data-trusted=true]' --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .type.strategy == "insert-text" and .type.previous == "synthetic" and .type.verified and .verification.matched' >/dev/null
"$binary" eval 'document.querySelector("#owned-fill").value' --target "$frame_parent" --state-dir "$frame_state" --json \
  | jq -e '.result.value == "untouched"' >/dev/null
"$binary" focus '#owned-fill' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .focus.focused' >/dev/null
"$binary" clear '#owned-fill' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .clear.cleared' >/dev/null
frame_eval 'document.activeElement.id === "owned-fill" && document.activeElement.value === ""' | jq -e '.result.result.value' >/dev/null
"$binary" eval 'document.querySelector("#owned-fill").value === "untouched"' --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
frame_keys='(() => { const field = document.querySelector("#owned-fill"); field.onkeydown = event => field.dataset.keys = (field.dataset.keys || "") + event.key + ":" + event.isTrusted + ";"; return true; })()'
frame_eval "$frame_keys" | jq -e '.result.result.value' >/dev/null
"$binary" eval "$frame_keys" --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
"$binary" focus '#owned-fill' --target "$frame_parent" --state-dir "$frame_state" --json >/dev/null
if "$binary" press ArrowUp --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json >"$state_dir/frame-unfocused-press.json"; then
  exit 1
fi
jq -e '.code == "input_target_not_focused"' "$state_dir/frame-unfocused-press.json" >/dev/null
"$binary" press ArrowDown 'Owned field' --by label --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e '.ok and .press.trial and (.press.dispatched | not)' >/dev/null
"$binary" press ArrowDown 'Owned field' --by label --wait-selector '[data-keys="ArrowDown:true;"]' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .press.dispatched and .verification.matched' >/dev/null
"$binary" press ArrowUp --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e '.ok and .press.dispatched' >/dev/null
"$binary" press k '#owned-fill' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e '.ok and .press.dispatched' >/dev/null
frame_eval 'document.querySelector("#owned-fill").dataset.keys === "ArrowDown:true;ArrowUp:true;k:false;"' | jq -e '.result.result.value' >/dev/null
"$binary" eval 'document.querySelector("#owned-fill").dataset.keys === undefined' --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
frame_eval 'const control = document.createElement("button"); control.dataset.testid = "owned-scroll"; control.style.marginTop = "150vh"; document.body.append(control); true' | jq -e '.result.result.value' >/dev/null
"$binary" scroll owned-scroll --by test-id --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e '.ok and .scroll.trial and (.scroll.after.in_viewport | not)' >/dev/null
"$binary" scroll owned-scroll --by test-id --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .scroll.after.in_viewport' >/dev/null
frame_eval 'document.querySelector("[data-testid=owned-scroll]").remove(); window.scrollTo(0, 0); true' | jq -e '.result.result.value' >/dev/null
frame_controls='(() => { const check = document.createElement("input"); check.type = "checkbox"; check.id = "owned-check"; const select = document.createElement("select"); select.id = "owned-select"; select.innerHTML = "<option>first</option><option>second</option>"; select.onchange = () => select.dataset.changed = "yes"; document.body.prepend(check, select); return true; })()'
frame_eval "$frame_controls" | jq -e '.result.result.value' >/dev/null
"$binary" eval "$frame_controls" --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
"$binary" check '#owned-check' --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e '.ok and .check.trial and (.check.checked | not)' >/dev/null
"$binary" check '#owned-check' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .check.checked' >/dev/null
"$binary" uncheck '#owned-check' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e '.ok and (.uncheck.checked | not)' >/dev/null
"$binary" select '#owned-select' second --target "$frame_parent" --frame "$nested_frame_id" --wait-selector '[data-changed=yes]' --state-dir "$frame_state" --json | jq -e '.ok and .select.selected and .select.verified and .verification.matched' >/dev/null
"$binary" eval 'document.querySelector("#owned-check").checked === false && document.querySelector("#owned-select").value === "first"' --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
frame_pointer='(() => { const button = document.createElement("button"); button.id = "owned-pointer"; button.textContent = "Owned pointer"; button.onmousemove = () => button.dataset.hovered = "yes"; button.onmouseup = event => button.dataset.dragged = String(event.clientX); document.body.prepend(button); return true; })()'
frame_eval "$frame_pointer" | jq -e '.result.result.value' >/dev/null
"$binary" eval "$frame_pointer" --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
"$binary" hover '#owned-pointer' --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e '.ok and .hover.trial and (.hover.hovered | not)' >/dev/null
frame_eval 'document.querySelector("#owned-pointer").dataset.hovered === undefined' | jq -e '.result.result.value' >/dev/null
"$binary" hover '#owned-pointer' --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .hover.hovered' >/dev/null
"$binary" drag '#owned-pointer' 10 20 --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .drag.dragged and .drag.end_x == (.drag.start_x + 10)' >/dev/null
frame_eval 'document.querySelector("#owned-pointer").matches("[data-hovered=yes][data-dragged]")' | jq -e '.result.result.value' >/dev/null
"$binary" eval 'document.querySelector("#owned-pointer").matches(":not([data-hovered]):not([data-dragged])")' --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
frame_eval "$frame_button" | jq -e '.result.result.value == true' >/dev/null
"$binary" click 'Owned click' --by role --role button --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e '.ok and .click.trial and (.click.clicked | not)' >/dev/null
frame_eval 'window.ownedClicks === undefined' | jq -e '.result.result.value == true' >/dev/null
frame_diagnostics="$state_dir/frame-click-diagnostics.json"
"$binary" click 'Owned click' --by role --role button --target "$frame_parent" --frame "$nested_frame_id" --wait-selector '[data-done=yes]' --diagnostics-out "$frame_diagnostics" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" --arg path "$frame_diagnostics" '.ok and .frame_id == $frame and .click.clicked and .click.strategy == "raw-input" and .click.verified and .verification.matched and .artifact.path == $path and .diagnostics.frame_id == $frame' >/dev/null
jq -e --arg frame "$nested_frame_id" --arg parent "$frame_parent" '.frame_id == $frame and .parent_target_id == $parent and .selector == .actionability.selector and .wait.selector == "[data-done=yes]" and .verification.matched' "$frame_diagnostics" >/dev/null
frame_eval 'window.ownedClicks === 1 && window.ownedClickTrusted === true' | jq -e '.result.result.value == true' >/dev/null
frame_parent_listener='window.addEventListener("message", event => { if (event.data === "frame-network-parent") fetch("/api/fail?frame-network=parent").then(response => { window.frameNetworkStatus = response.status; }); }); true'
"$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params "$(jq -nc --arg expression "$frame_parent_listener" '{expression:$expression,returnByValue:true}')" --state-dir "$frame_state" --json \
  | jq -e '.result.result.value == true' >/dev/null
frame_eval 'document.querySelector("#owned-click").onclick = () => parent.postMessage("frame-network-parent", location.origin); true' \
  | jq -e '.result.result.value == true' >/dev/null
if "$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-response-match-url 'frame-network=parent' --diagnostics-out "$state_dir/frame-network-diagnostics.json" --timeout 2s --state-dir "$frame_state" --json >"$state_dir/frame-network-mismatch.json"; then
  exit 1
fi
jq -e '.code == "timeout" and .data.click.clicked and (.data.click.verified | not) and .data.response_wait.observed_count == 0' "$state_dir/frame-network-mismatch.json" >/dev/null
jq -e --arg frame "$nested_frame_id" '.click.clicked and .response_wait.criteria.frame_id == $frame and .response_wait.matched == false' "$state_dir/frame-network-diagnostics.json" >/dev/null
"$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params '{"expression":"window.frameNetworkStatus","returnByValue":true}' --state-dir "$frame_state" --json \
  | jq -e '.result.result.value == 503' >/dev/null
frame_eval 'document.querySelector("#owned-click").onclick = () => fetch("/api/fail?frame-network=leaf"); true' \
  | jq -e '.result.result.value == true' >/dev/null
"$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-request-match-url 'frame-network=leaf' --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .click.verified and .request_wait.criteria.frame_id == $frame and .request.method == "GET"' >/dev/null
"$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-response-match-url 'frame-network=leaf' --wait-response-method GET --wait-response-status 503 --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .click.verified and .response_wait.criteria.frame_id == $frame and .response.status == 503' >/dev/null
frame_eval '(() => {
  const form = document.createElement("form");
  form.method = "post";
  form.innerHTML = "<input name=user required value=synthetic-user><input name=nonce type=hidden value=synthetic-token><button id=frame-submit>Submit fixture</button>";
  form.onformdata = event => event.formData.set("user", "synthetic-stale");
  form.onsubmit = event => { event.preventDefault(); window.frameSubmits = (window.frameSubmits || 0) + 1; };
  form.querySelector("button").onclick = event => { window.frameSubmitTrusted = event.isTrusted; };
  document.body.prepend(form);
  return true;
})()' | jq -e '.result.result.value == true' >/dev/null
if "$binary" click '#frame-submit' --target "$frame_parent" --frame "$nested_frame_id" --form-submit-token nonce --state-dir "$frame_state" --json >"$state_dir/frame-form-preflight.json"; then
  exit 1
fi
jq -e --arg frame "$nested_frame_id" '.code == "form_preflight_failed" and .data.frame_id == $frame and .data.form_preflight == {ready:false,same_origin:true,post:true,hidden_token_present:true,form_data_matches:false}' "$state_dir/frame-form-preflight.json" >/dev/null
frame_eval 'document.querySelector("#frame-submit").form.onformdata = null; window.frameSubmits === undefined && window.frameSubmitTrusted === undefined' | jq -e '.result.result.value == true' >/dev/null
"$binary" click '#frame-submit' --target "$frame_parent" --frame "$nested_frame_id" --form-submit-token nonce --state-dir "$frame_state" --json \
  | jq -e '.ok and .click.strategy == "raw-input" and .click.form_preflight == {ready:true,same_origin:true,post:true,hidden_token_present:true,form_data_matches:true}' >/dev/null
frame_eval 'window.frameSubmits === 1 && window.frameSubmitTrusted === true' | jq -e '.result.result.value == true' >/dev/null
frame_popup_url="$app_url/popup?frame-popup=exact"
frame_popup_literal="$(jq -nc --arg url "$frame_popup_url" '$url')"
frame_popup_listener="window.addEventListener('message', event => { if (event.data === 'frame-popup') window.open($frame_popup_literal); }); true"
"$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params "$(jq -nc --arg expression "$frame_popup_listener" '{expression:$expression,returnByValue:true}')" --state-dir "$frame_state" --json \
  | jq -e '.result.result.value == true' >/dev/null
frame_eval 'document.querySelector("#owned-click").onclick = () => parent.postMessage("frame-popup", location.origin); true' \
  | jq -e '.result.result.value == true' >/dev/null
if "$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-popup-url 'frame-popup=exact' --timeout 2s --state-dir "$frame_state" --json >"$state_dir/frame-popup-timeout.json"; then
  exit 1
fi
jq -e --arg frame "$nested_frame_id" '.code == "timeout" and .data.click.clicked and .data.click.verified == false and .data.popup_wait.criteria.opener_frame_id == $frame and .data.popup_wait.observed_count == 0' "$state_dir/frame-popup-timeout.json" >/dev/null
wrong_frame_popup=""
for ((attempt = 0; attempt < 20; attempt++)); do
  wrong_frame_popup="$("$binary" protocol exec Target.getTargets --state-dir "$frame_state" --json \
    | jq -r --arg url "$frame_popup_url" --arg frame "$frame_id" '.result.targetInfos[] | select(.url == $url and .openerFrameId == $frame) | .targetId')"
  [[ -n "$wrong_frame_popup" ]] && break
  sleep 0.1
done
if [[ -z "$wrong_frame_popup" ]]; then
  echo "Fixture popup did not appear with the parent iframe as opener after the nested iframe click" >&2
  exit 1
fi
frame_eval "document.querySelector('#owned-click').onclick = () => window.open($frame_popup_literal); true" \
  | jq -e '.result.result.value == true' >/dev/null
# The deliberately mismatched popup can make the fixture tab inactive.
# Keep it open for the attribution check but return input to the opener.
"$binary" page activate --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.ok' >/dev/null
owned_frame_popup="$("$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-popup-url 'frame-popup=exact' --state-dir "$frame_state" --json \
  | jq -er --arg frame "$nested_frame_id" --arg wrong "$wrong_frame_popup" 'select(.ok and .click.verified and .popup.target.opener_frame_id == $frame and .popup.target.id != $wrong) | .popup.target.id')"
for popup_target in "$wrong_frame_popup" "$owned_frame_popup"; do
  "$binary" page close --target "$popup_target" --state-dir "$frame_state" --json | jq -e '.target_gone' >/dev/null
done
frame_download_literal="$(jq -nc --arg url "$app_url/download/report.txt" '$url')"
frame_download_listener="window.addEventListener('message', event => { if (event.data === 'frame-download') location.href = $frame_download_literal; }); true"
"$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params "$(jq -nc --arg expression "$frame_download_listener" '{expression:$expression,returnByValue:true}')" --state-dir "$frame_state" --json \
  | jq -e '.result.result.value == true' >/dev/null
frame_eval 'document.querySelector("#owned-click").onclick = () => parent.postMessage("frame-download", location.origin); true' \
  | jq -e '.result.result.value == true' >/dev/null
if "$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-download-url /download/report.txt --download-dir "$state_dir/wrong-downloads" --timeout 2s --state-dir "$frame_state" --json >"$state_dir/frame-download-timeout.json"; then
  exit 1
fi
jq -e --arg frame "$nested_frame_id" '.code == "timeout" and .data.click.clicked and .data.click.verified == false and .data.download_wait.criteria.frame_id == $frame and .data.download_wait.event_count > 0 and .data.download_wait.observed_count == 0 and .data.last_download_event == null' "$state_dir/frame-download-timeout.json" >/dev/null
frame_eval "document.querySelector('#owned-click').onclick = () => { location.href = $frame_download_literal; }; true" \
  | jq -e '.result.result.value == true' >/dev/null
"$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-download-url /download/report.txt --download-dir "$state_dir/frame-downloads" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .click.verified and .download_wait.matched and .download.frame_id == $frame and .download.state == "completed"' >/dev/null
test -s "$state_dir/frame-downloads/report.txt"
frame_eval 'const input = document.createElement("input"); input.type = "file"; input.id = "owned-upload"; document.body.prepend(input); true' \
  | jq -e '.result.result.value == true' >/dev/null
frame_chooser_result="$state_dir/frame-chooser.json"
"$binary" click '#owned-upload' --target "$frame_parent" --frame "$nested_frame_id" --wait-file-chooser-mode single --state-dir "$frame_state" --json >"$frame_chooser_result"
frame_chooser_node="$(jq -er --arg frame "$nested_frame_id" 'select(.ok and .click.verified and .file_chooser_wait.criteria.frame_id == $frame and .file_chooser.frame_id == $frame and .file_chooser.mode == "selectSingle") | .file_chooser.backend_node_id | select(. > 0)' "$frame_chooser_result")"
printf '%s\n' 'synthetic frame upload' >"$state_dir/frame-upload.txt"
if "$binary" file chooser "$frame_chooser_node" "$state_dir/frame-upload.txt" --target "$frame_parent" --frame "$frame_id" --state-dir "$frame_state" --json >"$state_dir/wrong-frame-assign.json"; then
  exit 1
fi
frame_eval 'document.querySelector("#owned-upload").files.length' | jq -e '.result.result.value == 0' >/dev/null
"$binary" file chooser "$frame_chooser_node" "$state_dir/frame-upload.txt" --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .file_chooser.files_set' >/dev/null
frame_eval 'document.querySelector("#owned-upload").files[0]?.name' | jq -e '.result.result.value == "frame-upload.txt"' >/dev/null
"$binary" eval 'const upload = document.createElement("input"); upload.type = "file"; upload.id = "owned-upload"; document.body.prepend(upload); true' --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value' >/dev/null
printf '%s\n' 'synthetic direct upload' >"$state_dir/frame-direct.txt"
"$binary" file '#owned-upload' "$state_dir/frame-direct.txt" --trial --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .file.accepted and .file.trial and (.file.file_set | not)' >/dev/null
frame_eval 'document.querySelector("#owned-upload").files[0]?.name == "frame-upload.txt"' | jq -e '.result.result.value' >/dev/null
"$binary" file '#owned-upload' "$state_dir/frame-direct.txt" --target "$frame_parent" --frame "$nested_frame_id" --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .frame_id == $frame and .file.file_set and .file.content_omitted' >/dev/null
frame_eval 'document.querySelector("#owned-upload").files[0]?.name == "frame-direct.txt"' | jq -e '.result.result.value' >/dev/null
"$binary" eval 'document.querySelector("#owned-upload").files.length' --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.result.value == 0' >/dev/null
frame_chooser_listener='const input = document.createElement("input"); input.type = "file"; document.body.append(input); window.addEventListener("message", event => { if (event.data === "frame-chooser") input.click(); }); true'
"$binary" protocol exec Runtime.evaluate --target "$frame_id" --target-type iframe --params "$(jq -nc --arg expression "$frame_chooser_listener" '{expression:$expression,returnByValue:true}')" --state-dir "$frame_state" --json \
  | jq -e '.result.result.value == true' >/dev/null
frame_eval 'document.querySelector("#owned-click").onclick = () => parent.postMessage("frame-chooser", location.origin); true' \
  | jq -e '.result.result.value == true' >/dev/null
if "$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-file-chooser --timeout 2s --state-dir "$frame_state" --json >"$state_dir/frame-chooser-timeout.json"; then
  exit 1
fi
jq -e --arg frame "$nested_frame_id" '.code == "timeout" and .data.click.clicked and .data.click.verified == false and .data.file_chooser_wait.criteria.frame_id == $frame and .data.file_chooser_wait.event_count == 1 and .data.file_chooser_wait.observed_count == 0 and .data.last_file_chooser_event == null' "$state_dir/frame-chooser-timeout.json" >/dev/null
frame_eval 'document.querySelector("#owned-click").onclick = () => { document.body.dataset.dialogResult = prompt("synthetic nested prompt"); }; true' \
  | jq -e '.result.result.value == true' >/dev/null
"$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-dialog-type prompt --wait-dialog-action accept --wait-dialog-prompt-text fixture --timeout 5s --state-dir "$frame_state" --json \
  | jq -e --arg frame "$nested_frame_id" '.ok and .click.verified and .dialog_wait.criteria.frame_id == $frame and .dialog.frame_id == $frame and .dialog.handled and .dialog.accepted and .dialog.prompt_text_supplied' >/dev/null
frame_eval 'document.body.dataset.dialogResult' | jq -e '.result.result.value == "fixture"' >/dev/null
navigated_frame_url="$app_url/popup?api_key=synthetic-frame-secret&frame-click=verified"
navigated_frame_literal="$(jq -nc --arg url "$navigated_frame_url" '$url')"
frame_eval "document.querySelector('#owned-click').onclick = () => { location.href = $navigated_frame_literal; }; true" \
  | jq -e '.result.result.value == true' >/dev/null
"$binary" click '#owned-click' --target "$frame_parent" --frame "$nested_frame_id" --wait-url-contains synthetic-frame-secret --diagnostics-out "$state_dir/frame-url.json" --state-dir "$frame_state" --json \
  | jq -e '.ok and .click.verified and .verification.matched and .verification.needle == "<redacted>" and (.verification.url | contains("frame-click=verified")) and .target.url != .verification.url and (tostring | contains("synthetic-frame-secret") | not)' >/dev/null
jq -e '.wait.needle == "<redacted>" and (tostring | contains("synthetic-frame-secret") | not)' "$state_dir/frame-url.json" >/dev/null
"$binary" page close --target "$frame_parent" --state-dir "$frame_state" --json | jq -e '.target_gone' >/dev/null
"$binary" dom query button --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and (.nodes | length >= 1)' >/dev/null
"$binary" css inspect main --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .inspect.found == true' >/dev/null
"$binary" layout overflow --state-dir "$state_dir/cdp-state" --selector '.overflow' --json \
  | jq -e '.ok == true and (.items | length >= 1)' >/dev/null
"$binary" console --state-dir "$state_dir/cdp-state" --errors --wait 250ms --json \
  | jq -e '.ok == true and (.messages[] | select(.text | contains("synthetic demo error")))' >/dev/null
probe_id="$(date +%s%N)"
network_output="$state_dir/network.json"
"$binary" network --state-dir "$state_dir/cdp-state" --failed --wait 5s --json >"$network_output" &
network_pid=$!
sleep 0.5
"$binary" eval "fetch('$app_url/api/fail?probe=$probe_id').then(r => r.status)" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value == 503' >/dev/null
wait "$network_pid"
require_artifact "$network_output"
jq -e --arg probe "$probe_id" '.ok == true and (.requests[] | select((.url | contains($probe)) and .status == 503))' "$network_output" >/dev/null
failure_body_output="$state_dir/network-failure-bodies.json"
TMPDIR="$state_dir" "$binary" workflow network-failures --include-response-bodies --wait 3s --state-dir "$state_dir/cdp-state" --json >"$failure_body_output" &
failure_body_pid=$!
sleep 0.5
"$binary" eval "Promise.all([fetch('$app_url/api/ok'), fetch('$app_url/api/fail?body=$probe_id')]).then(rs => Promise.all(rs.map(r => r.text())))" --state-dir "$state_dir/cdp-state" --await-promise --json >/dev/null
wait "$failure_body_pid"
failure_body_path="$(jq -er --arg probe "$probe_id" '.body_artifacts | select(length == 1) | .[0] | select((.url | endswith($probe)) and (.safety.shareable == false)) | .path' "$failure_body_output")"
jq -e '.ok == false' "$failure_body_path" >/dev/null
network_control_target_id="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg url "$app_url" '([.pages[] | select(.url | startswith($url))][0].id) | select(type == "string" and length > 0)')"
network_control_target_index="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg id "$network_control_target_id" '([.pages[].id] | index($id)) as $index | if $index == null then empty else $index + 1 end')"
network_block_probe="$(date +%s%N)"
network_block_output="$state_dir/network-block-target-index.json"
"$binary" network block --target-index "$network_control_target_index" --pattern '*://*/api/block-control*' --duration 2s --state-dir "$state_dir/cdp-state" --json >"$network_block_output" &
network_block_pid=$!
sleep 0.3
"$binary" eval "fetch('$app_url/api/block-control?probe=$network_block_probe').then(() => 'unexpected').catch(() => 'blocked')" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value == "blocked"' >/dev/null
wait "$network_block_pid"
network_block_pid=""
jq -e --arg id "$network_control_target_id" --argjson index "$network_control_target_index" '.ok == true and .target.id == $id and .target_index == $index and .matched_count >= 1 and .cleanup.complete == true and .cleanup.blocked_urls_cleared == true and .cleanup.network_disabled == true' "$network_block_output" >/dev/null
mock_rule='{"url_pattern":"*://*/api/mock-control*","method":"GET","status":200,"headers":{"Content-Type":"application/json"},"body":"{\"mocked\":true}","max_matches":1}'
network_mock_probe="$(date +%s%N)"
network_mock_output="$state_dir/network-mock-target-index.json"
"$binary" network mock --target-index "$network_control_target_index" --rule "$mock_rule" --duration 2s --state-dir "$state_dir/cdp-state" --json >"$network_mock_output" &
network_mock_pid=$!
sleep 0.3
"$binary" eval "fetch('$app_url/api/mock-control?probe=$network_mock_probe').then(r => r.json())" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value.mocked == true' >/dev/null
wait "$network_mock_pid"
network_mock_pid=""
if ! jq -e --arg id "$network_control_target_id" --argjson index "$network_control_target_index" '.ok == true and .target.id == $id and .target_index == $index and .matched_count == 1 and .actions.fulfilled == 1 and .cleanup.complete == true and .cleanup.fetch_disabled == true and (.cleanup.pending_released // 0) == 0' "$network_mock_output" >/dev/null; then
  echo "indexed network mock assertion failed:" >&2
  sed -n '1,160p' "$network_mock_output" >&2
  exit 1
fi
if rg -q '"mocked":true' "$network_mock_output"; then
  echo "network mock metadata leaked the synthetic response body" >&2
  exit 1
fi
request_probe="$(date +%s%N)"
wait_request_output="$state_dir/wait-request.json"
"$binary" wait request --match-url "$request_probe" --method GET --resource-type Fetch --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_request_output" &
wait_request_pid=$!
sleep 0.2
"$binary" eval "fetch('$app_url/api/ok?wait_request=$request_probe').then(r => r.status)" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value == 200' >/dev/null
wait "$wait_request_pid"
require_artifact "$wait_request_output"
jq -e --arg probe "$request_probe" '.ok == true and .wait.kind == "request" and .wait.matched == true and .wait.criteria.url_contains == $probe and .wait.criteria.method == "GET" and .event.cdp_method == "Network.requestWillBeSent" and .event.method == "GET" and (.event.url | contains($probe)) and .event.resource_type == "Fetch" and .wait.evidence.bounded == true and .wait.evidence.headers == false and .wait.evidence.bodies == false' "$wait_request_output" >/dev/null
response_probe="$(date +%s%N)"
wait_response_output="$state_dir/wait-response.json"
"$binary" wait response --match-url "$response_probe" --method GET --status 200 --resource-type Fetch --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_response_output" &
wait_response_pid=$!
sleep 0.2
"$binary" eval "fetch('$app_url/api/ok?wait_response=$response_probe').then(r => r.status)" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value == 200' >/dev/null
wait "$wait_response_pid"
require_artifact "$wait_response_output"
jq -e --arg probe "$response_probe" '.ok == true and .wait.kind == "response" and .wait.matched == true and .wait.criteria.url_contains == $probe and .wait.criteria.method == "GET" and .wait.criteria.status == 200 and .event.cdp_method == "Network.responseReceived" and .event.method == "GET" and .event.status == 200 and (.event.url | contains($probe)) and .event.resource_type == "Fetch" and .wait.evidence.bounded == true and .wait.evidence.headers == false and .wait.evidence.bodies == false' "$wait_response_output" >/dev/null
click_request_probe="$(date +%s%N)"
"$binary" eval "window.__cdpClickRequestProbe = '$click_request_probe'" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" click "Send request" --by role --role button --wait-request --wait-request-match-url "$click_request_probe" --wait-request-method GET --wait-request-resource-type Fetch --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$click_request_probe" '.ok == true and .action == "clicked" and .click.clicked == true and .click.strategy == "raw-input" and .click.verified == true and .request_wait.kind == "request" and .request_wait.matched == true and .request_wait.criteria.url_contains == $probe and .request_wait.criteria.method == "GET" and .request.cdp_method == "Network.requestWillBeSent" and .request.method == "GET" and (.request.url | contains($probe)) and .request.resource_type == "Fetch" and .request_wait.evidence.bounded == true and .request_wait.evidence.headers == false and .request_wait.evidence.bodies == false' >/dev/null
click_response_probe="$(date +%s%N)"
"$binary" eval "window.__cdpClickResponseProbe = '$click_response_probe'" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" click "Save via API" --by role --role button --wait-response --wait-response-match-url "$click_response_probe" --wait-response-method GET --wait-response-status 200 --wait-response-resource-type Fetch --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$click_response_probe" '.ok == true and .action == "clicked" and .click.clicked == true and .click.strategy == "raw-input" and .click.verified == true and .response_wait.kind == "response" and .response_wait.matched == true and .response_wait.criteria.url_contains == $probe and .response_wait.criteria.method == "GET" and .response_wait.criteria.status == 200 and .response.cdp_method == "Network.responseReceived" and .response.method == "GET" and .response.status == 200 and (.response.url | contains($probe)) and .response.resource_type == "Fetch" and .response_wait.evidence.bounded == true and .response_wait.evidence.headers == false and .response_wait.evidence.bodies == false' >/dev/null
mismatch_probe="$(date +%s%N)"
"$binary" eval "window.__cdpClickResponseProbe = '$mismatch_probe'" --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" click "Save via API" --by role --role button --wait-response-match-url "$mismatch_probe" --wait-response-method GET --wait-response-status 200 --wait-response-resource-type XHR --timeout 2s --state-dir "$state_dir/cdp-state" --json >"$state_dir/response-mismatch.json" || test "$?" -eq 5
jq -e --arg probe "$mismatch_probe" '.code == "timeout" and .data.click.clicked and any(.data.response_wait.candidates[]; (.url | contains($probe)) and .status == 200 and .resource_type == "Fetch" and .mismatches == ["resource_type"])' "$state_dir/response-mismatch.json" >/dev/null
submit_search_response_probe="$(date +%s%N)"
"$binary" eval "window.__cdpClickResponseProbe = '$submit_search_response_probe'" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" workflow submit-search "Agent input" "workflow-response" --by label --suggestion "Save via API" --suggestion-by role --suggestion-role button --submit none --wait-response --wait-response-match-url "$submit_search_response_probe" --wait-response-method GET --wait-response-status 200 --wait-response-resource-type Fetch --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$submit_search_response_probe" '.ok == true and .action == "submit_search" and .workflow.name == "submit-search" and .workflow.suggestion_requested == true and .workflow.suggestion_selected == true and .workflow.submit == "none" and .workflow.wait_requested == true and .workflow.verified == true and .fill.filled == true and .fill.verified == true and .suggestion.strict == true and .suggestion.matches[0].selector_hint == "button#response-action" and .suggestion_selector == "button#response-action" and .suggestion_click.clicked == true and .suggestion_click.verified == true and .response_wait.kind == "response" and .response_wait.matched == true and .response_wait.criteria.url_contains == $probe and .response_wait.criteria.method == "GET" and .response_wait.criteria.status == 200 and .response.cdp_method == "Network.responseReceived" and .response.method == "GET" and .response.status == 200 and (.response.url | contains($probe)) and .response.resource_type == "Fetch" and .response_wait.evidence.bounded == true and .response_wait.evidence.headers == false and .response_wait.evidence.bodies == false' >/dev/null
click_url_probe="$(date +%s%N)"
"$binary" eval "window.__cdpClickURLProbe = '$click_url_probe'; document.querySelector('#url-action').addEventListener('click', () => { const url = new URL(location.href); url.searchParams.set('api_key', 'synthetic-click-secret'); history.replaceState({}, '', url); }, { once: true })" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" click "Change URL" --by role --role button --wait-url-contains synthetic-click-secret --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$click_url_probe" '.ok == true and .action == "clicked" and .click.clicked == true and .click.verified == true and .verification.kind == "url" and .verification.condition == "contains" and .verification.needle == "<redacted>" and (.verification.url | contains($probe)) and .page_state.url_changed == true and (.final_target.url | contains($probe)) and (tostring | contains("synthetic-click-secret") | not)' >/dev/null
press_url_probe="$(date +%s%N)"
"$binary" eval "window.__cdpPressURLProbe = '$press_url_probe'; document.querySelector('#agent-input').addEventListener('keydown', event => { if (event.key === 'Enter') history.pushState({}, '', '/press-url?press_wait_url=' + window.__cdpPressURLProbe); }, { once: true })" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" press Enter "Agent input" --by label --wait-url-contains "$press_url_probe" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$press_url_probe" '.ok == true and .action == "pressed" and .press.dispatched == true and .press.verified == true and .verification.kind == "url" and .verification.condition == "contains" and .verification.needle == $probe and (.verification.url | contains($probe)) and (.target.url | contains($probe)) and (.press.url | contains($probe))' >/dev/null
type_url_probe="$(date +%s%N)"
"$binary" eval "window.__cdpTypeURLProbe = '$type_url_probe'; document.querySelector('#agent-input').addEventListener('input', () => { history.pushState({}, '', '/type-url?type_wait_url=' + window.__cdpTypeURLProbe); }, { once: true })" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" type "Agent input" "url" --by label --wait-url-contains "$type_url_probe" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$type_url_probe" '.ok == true and .action == "typed" and .type.typing == true and .type.verified == true and .verification.kind == "url" and .verification.condition == "contains" and .verification.needle == $probe and (.verification.url | contains($probe)) and (.target.url | contains($probe)) and (.type.url | contains($probe))' >/dev/null
fill_url_probe="$(date +%s%N)"
"$binary" eval "window.__cdpFillURLProbe = '$fill_url_probe'; document.querySelector('#agent-input').addEventListener('input', () => { history.pushState({}, '', '/fill-url?fill_wait_url=' + window.__cdpFillURLProbe); }, { once: true })" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" fill "Agent input" "fill-url" --by label --wait-url-contains "$fill_url_probe" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$fill_url_probe" '.ok == true and .action == "filled" and .fill.filled == true and .fill.verified == true and .verification.kind == "url" and .verification.condition == "contains" and .verification.needle == $probe and (.verification.url | contains($probe)) and (.target.url | contains($probe)) and (.fill.url | contains($probe))' >/dev/null
submit_search_probe="$(date +%s%N)"
"$binary" eval "window.__cdpSubmitSearchProbe = '$submit_search_probe'; document.querySelector('#agent-input').addEventListener('keydown', event => { if (event.key === 'Enter') history.pushState({}, '', '/submit-search?submit_search=' + window.__cdpSubmitSearchProbe); }, { once: true })" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" workflow submit-search "Agent input" "workflow-query" --by label --wait-url-contains "$submit_search_probe" --target-index 1 --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$submit_search_probe" '.ok == true and .target_index == 1 and .action == "submit_search" and .workflow.name == "submit-search" and .workflow.input_mode == "fill" and .workflow.submit == "enter" and .workflow.verified == true and .input.selector == "input#agent-input" and .input.query == "workflow-query" and .fill.filled == true and .fill.verified == true and .press.dispatched == true and .press.verified == true and .verification.kind == "url" and .verification.condition == "contains" and .verification.needle == $probe and (.verification.url | contains($probe)) and .page_state.same_target == true and .page_state.url_changed == true and (.final_target.url | contains($probe))' >/dev/null
suggestion_probe="$(date +%s%N)"
"$binary" eval "window.__cdpSuggestionProbe = '$suggestion_probe'; document.querySelector('#agent-input').addEventListener('input', () => setTimeout(() => { const option = document.createElement('button'); option.id = 'delayed-suggestion'; option.textContent = 'Delayed suggestion'; option.onclick = () => history.pushState({}, '', '/suggestion?selected=' + window.__cdpSuggestionProbe); document.querySelector('#agent-input').after(option); }, 450), { once: true })" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" workflow submit-search "Agent input" "workflow-suggestion" --by label --suggestion "Delayed suggestion" --suggestion-by role --suggestion-role button --submit none --wait-url-contains "$suggestion_probe" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg probe "$suggestion_probe" '.ok == true and .action == "submit_search" and .workflow.name == "submit-search" and .workflow.suggestion_requested == true and .workflow.suggestion_selected == true and .workflow.submit == "none" and .suggestion.strict == true and .suggestion.matches[0].selector_hint == "button#delayed-suggestion" and .suggestion_selector == "button#delayed-suggestion" and .suggestion_click.clicked == true and .suggestion_click.verified == true and .verification.kind == "url" and .verification.needle == $probe and (.final_target.url | contains($probe))' >/dev/null
"$binary" workflow submit-search "Agent input" "workflow-load-state" --by label --submit none --wait-load-state domcontentloaded --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .workflow.name == "submit-search" and .workflow.wait_requested == true and .workflow.verified == true and .fill.filled == true and .fill.verified == true and .verification.kind == "load-state" and .verification.state == "domcontentloaded" and (.verification.ready_state == "interactive" or .verification.ready_state == "complete") and .verification.matched == true' >/dev/null
idle_probe="$(date +%s%N)"
wait_idle_output="$state_dir/wait-network-idle.json"
# Keep traffic active while the observer attaches, then let it become idle.
# Consume each body so Chrome emits the complete request lifecycle.
"$binary" eval "(() => { const request = () => fetch('$app_url/api/ok?wait_idle=$idle_probe').then(async r => { await r.arrayBuffer(); return r.status; }); const timer = setInterval(request, 100); setTimeout(() => clearInterval(timer), 2000); return request(); })()" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value == 200' >/dev/null
"$binary" wait network-idle --idle 500ms --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_idle_output"
require_artifact "$wait_idle_output"
jq -e '.ok == true and .wait.kind == "network-idle" and .wait.matched == true and .wait.idle == "500ms" and .wait.in_flight_count == 0 and .wait.request_count >= 1 and .wait.completed_count >= 1 and .wait.evidence.bounded == true and .wait.evidence.headers == false and .wait.evidence.bodies == false and (.wait.warnings[] | contains("quiescence signal"))' "$wait_idle_output" >/dev/null || {
  echo "network-idle assertion failed; observed wait metadata:" >&2
  jq '{ok, wait: (.wait | {kind, matched, idle, in_flight_count, request_count, completed_count, evidence, warnings})}' "$wait_idle_output" >&2
  exit 1
}
wait_file_chooser_output="$state_dir/wait-file-chooser.json"
"$binary" wait file-chooser --mode single --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_file_chooser_output" &
wait_file_chooser_pid=$!
sleep 0.2
"$binary" click "Upload file" --by label --strategy raw-input --state-dir "$state_dir/cdp-state" --force --json \
  | jq -e '.ok == true and .action == "clicked" and .click.strategy == "raw-input"' >/dev/null
wait "$wait_file_chooser_pid"
require_artifact "$wait_file_chooser_output"
jq -e '.ok == true and .wait.kind == "file-chooser" and .wait.matched == true and .wait.criteria.mode == "selectSingle" and .wait.intercepted == true and .wait.evidence.bounded == true and .wait.evidence.headers == false and .wait.evidence.bodies == false and .file_chooser.cdp_method == "Page.fileChooserOpened" and .file_chooser.mode == "selectSingle" and .file_chooser.multiple == false and (.next_commands | any(contains("cdp file")))' "$wait_file_chooser_output" >/dev/null
wait_popup_output="$state_dir/wait-popup.json"
"$binary" wait popup --match-url /popup --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_popup_output" &
wait_popup_pid=$!
sleep 0.2
"$binary" click "Open popup" --by role --role button --strategy raw-input --state-dir "$state_dir/cdp-state" --force --json \
  | jq -e '.ok == true and .action == "clicked" and .click.strategy == "raw-input"' >/dev/null
wait "$wait_popup_pid"
require_artifact "$wait_popup_output"
jq -e '.ok == true and .wait.kind == "popup" and .wait.matched == true and .wait.criteria.url_contains == "/popup" and .wait.evidence.bounded == true and .wait.evidence.headers == false and .wait.evidence.bodies == false and (.popup.target.url | contains("/popup")) and (.popup.cdp_method == "Target.targetCreated" or .popup.cdp_method == "Target.targetInfoChanged") and (.next_commands | any(contains("cdp page select --target")))' "$wait_popup_output" >/dev/null
popup_target="$(jq -r '.popup.target.id' "$wait_popup_output")"
"$binary" page close --target "$popup_target" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "closed"' >/dev/null
wait_download_output="$state_dir/wait-download.json"
"$binary" wait download --match-url /download/report.txt --filename-contains report.txt --download-dir "$state_dir/downloads" --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_download_output" &
wait_download_pid=$!
sleep 0.2
"$binary" click "Download report" --by role --role button --strategy raw-input --state-dir "$state_dir/cdp-state" --force --json \
  | jq -e '.ok == true and .action == "clicked" and .click.strategy == "raw-input"' >/dev/null
wait "$wait_download_pid"
require_artifact "$wait_download_output"
jq -e '.ok == true and .wait.kind == "download" and .wait.matched == true and .wait.criteria.url_contains == "/download/report.txt" and .wait.criteria.filename_contains == "report.txt" and .wait.criteria.state == "completed" and .wait.evidence.bounded == true and .wait.evidence.headers == false and .wait.evidence.bodies == false and .download.suggested_filename == "report.txt" and .download.completed == true and .download.received_bytes > 0 and .event.cdp_method == "Browser.downloadWillBegin" and .progress.cdp_method == "Browser.downloadProgress" and (.next_commands | any(contains("ls -lah")))' "$wait_download_output" >/dev/null
download_file="$(jq -r '.download.file_path // empty' "$wait_download_output")"
if [[ -n "$download_file" ]]; then
  require_artifact "$download_file"
fi
capture_output="$state_dir/network-capture.json"
capture_artifact="$state_dir/network-capture.local.json"
capture_har="$state_dir/network-capture.har"
capture_body_dir="$state_dir/network-bodies"
"$binary" network capture --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --reload --wait 2s --redact safe --out "$capture_artifact" --har-out "$capture_har" --body-out-dir "$capture_body_dir" --body-artifact-limit 10 --json >"$capture_output"
require_artifact "$capture_output"
require_artifact "$capture_artifact"
require_artifact "$capture_har"
test -d "$capture_body_dir"
test -n "$(find "$capture_body_dir" -type f -print -quit)"
jq -e --arg path "$capture_artifact" --arg har "$capture_har" '.ok == true and .output_mode == "artifact_only" and (has("requests") | not) and .artifact.path == $path and .har.path == $har and .capture.output_mode == "artifact_only" and .capture.trigger == "reload" and .capture.artifact_safety.shareable == true and .body_artifact_count >= 1' "$capture_output" >/dev/null
jq -e '.ok == true and .output_mode == "artifact_only" and .capture.trigger == "reload" and .capture.artifact_safety.shareable == true and (.body_artifacts | length > 0) and (.requests[] | select((.url | contains("/api/ok")) and .body.text and (.body.text | contains("\"ok\"")) and (.body.text | contains("demo-network-secret") | not)))' "$capture_artifact" >/dev/null
if rg -q 'demo-network-secret' "$capture_output" "$capture_artifact" "$capture_har" "$capture_body_dir"; then
  echo "safe network evidence leaked the synthetic secret" >&2
  exit 1
fi
"$binary" storage list --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and (.storage.local_storage.entries[] | select(.key == "feature" and .value == "enabled")) and (.storage.session_storage.keys | index("nonce")) and (.storage.cookies | length >= 1)' >/dev/null
"$binary" storage set localStorage feature disabled --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.backend == "localStorage" and .storage.value == "disabled"' >/dev/null
"$binary" storage get localStorage feature --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.found == true and .storage.value == "disabled"' >/dev/null
playwright_state="$state_dir/playwright.local.json"
jq -n --arg origin "$app_url" '{cookies: [], origins: [{origin: "https://other.example", localStorage: [{name:"other", value:"ignored"}]}, {origin: $origin, localStorage: [{name:"feature", value:"fixture-private"}]}]}' >"$playwright_state"
playwright_import=(storage import --only localStorage --playwright-origin "$app_url" --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --from "$playwright_state" --json)
"$binary" "${playwright_import[@]}" | jq -e '.ok and .dry_run and .entries == 1 and .applied == 0' >/dev/null
"$binary" storage get localStorage feature --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json | jq -e '.storage.value == "disabled"' >/dev/null
if "$binary" "${playwright_import[@]}" --playwright-origin https://other.example --apply >"$state_dir/playwright-rejected.json"; then
  exit 1
fi
jq -e '.code == "storage_origin_mismatch"' "$state_dir/playwright-rejected.json" >/dev/null
"$binary" "${playwright_import[@]}" --apply | jq -e '.ok and .applied == 1 and (tostring | contains("fixture-private") | not)' >/dev/null
"$binary" storage get localStorage feature --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json | jq -e '.storage.value == "fixture-private"' >/dev/null
"$binary" storage get localStorage other --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json | jq -e '.ok and ((.storage.found // false) == false)' >/dev/null
"$binary" storage set localStorage feature disabled --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json >/dev/null
storage_restore_source="$state_dir/storage-restore.local.json"
"$binary" storage snapshot --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --include localStorage --out "$storage_restore_source" --json >/dev/null
"$binary" storage set localStorage restore-extra extra --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json >/dev/null
"$binary" storage set localStorage feature changed --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json >/dev/null
"$binary" storage restore localStorage --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --from "$storage_restore_source" --json \
  | jq -e '.ok and .dry_run and .entries > 0 and .applied == 0' >/dev/null
"$binary" storage get localStorage feature --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json \
  | jq -e '.storage.value == "changed"' >/dev/null
"$binary" eval 'window.fixtureSetItem = Storage.prototype.setItem; Storage.prototype.setItem = () => { throw new Error("fixture override") }; true' --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" storage restore localStorage --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --from "$storage_restore_source" --apply --json \
  | jq -e '.ok and (.dry_run | not) and .applied == .entries and .applied > 0' >/dev/null
"$binary" eval 'Storage.prototype.setItem = window.fixtureSetItem; true' --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" storage get localStorage feature --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json \
  | jq -e '.storage.value == "disabled"' >/dev/null
"$binary" storage restore localStorage --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --from "$storage_restore_source" --replace --json \
  | jq -e '.ok and .dry_run and .remove_candidates == 1 and .removed == 0 and .applied == 0' >/dev/null
"$binary" storage get localStorage restore-extra --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json \
  | jq -e '.storage.found and .storage.value == "extra"' >/dev/null
"$binary" storage restore localStorage --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --from "$storage_restore_source" --replace --apply --json \
  | jq -e '.ok and (.dry_run | not) and .remove_candidates == 1 and .removed == 1 and .applied == .entries' >/dev/null
"$binary" storage get localStorage restore-extra --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json \
  | jq -e '.ok and ((.storage.found // false) == false)' >/dev/null
"$binary" storage set localStorage debug_bundle_sentinel preserved --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json >/dev/null
"$binary" storage indexeddb put cdp-demo-db settings debug-bundle-sentinel '{"preserved":true}' --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json >/dev/null
"$binary" storage cookies set --state-dir "$state_dir/cdp-state" --url "$app_url" --name debug_bundle_sentinel --value preserved --json >/dev/null
bootstrap_before="$(python3 -c 'import json,sys,urllib.request; print(json.load(urllib.request.urlopen(sys.argv[1]))["count"])' "$app_url/api/bootstrap-count")"
for run in 1 2; do
  "$binary" workflow debug-bundle --state-dir "$state_dir/cdp-state" --target-index 1 --since 1s --json \
    | jq -e '.ok == true and .target_index == 1 and .workflow.trigger == "reload" and .workflow.reloaded == true and .workflow.ignore_cache == true and .workflow.cache_policy == "bypass_http_cache"' >/dev/null
done
bootstrap_after="$(python3 -c 'import json,sys,urllib.request; print(json.load(urllib.request.urlopen(sys.argv[1]))["count"])' "$app_url/api/bootstrap-count")"
if [[ "$bootstrap_after" -ne $((bootstrap_before + 2)) ]]; then
  echo "debug-bundle cache bypass did not refetch bootstrap: before=$bootstrap_before after=$bootstrap_after" >&2
  exit 1
fi
"$binary" storage get localStorage debug_bundle_sentinel --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.value == "preserved"' >/dev/null
"$binary" storage indexeddb get cdp-demo-db settings debug-bundle-sentinel --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.value.preserved == true' >/dev/null
"$binary" storage list --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and (.storage.cookies[] | select(.name == "debug_bundle_sentinel" and .value == "preserved"))' >/dev/null
"$binary" storage cookies delete --state-dir "$state_dir/cdp-state" --url "$app_url" --name debug_bundle_sentinel --json >/dev/null
"$binary" storage delete sessionStorage nonce --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.backend == "sessionStorage" and .storage.found == true' >/dev/null
"$binary" storage cookies set --state-dir "$state_dir/cdp-state" --url "$app_url" --name cdp_demo --value enabled --json \
  | jq -e '.ok == true and .cookie.name == "cdp_demo"' >/dev/null
"$binary" storage cookies delete --state-dir "$state_dir/cdp-state" --url "$app_url" --name cdp_demo --json \
  | jq -e '.ok == true and .cookie.name == "cdp_demo"' >/dev/null
"$binary" wait eval 'document.querySelector("main")?.dataset.ready === "true"' --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --timeout 10s --json >/dev/null
"$binary" storage snapshot --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --include localStorage,sessionStorage,cookies,indexeddb,cache,serviceWorkers,quota --redact safe --out "$state_dir/storage.local.json" --json \
  | jq -e --arg path "$state_dir/storage.local.json" --arg scope "$app_url/" '.ok == true and .artifact.path == $path and .storage.redact == "safe" and (.snapshot.local_storage.entries[] | select(.key == "feature" and .value == "<redacted>")) and (.snapshot.indexeddb[] | select(.name == "cdp-demo-db" and (.stores[] | select(.name == "settings")))) and (.snapshot.cache_storage[] | select(.name == "cdp-demo-cache")) and (.snapshot.service_workers[] | select(.scope_url == $scope))' >/dev/null
web_snapshot="$state_dir/storage-combined.local.json"
"$binary" storage export --redact none --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --include localStorage,sessionStorage --out "$web_snapshot" --json >/dev/null
for backend in localStorage sessionStorage; do
  "$binary" storage set "$backend" restore-extra temporary --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
done
combined_restore=(storage import --only localStorage,sessionStorage --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --from "$web_snapshot" --replace --json)
"$binary" "${combined_restore[@]}" | jq -e '.ok and .dry_run and .backends == ["localStorage","sessionStorage"] and .applied == 0 and .remove_candidates == 2' >/dev/null
"$binary" "${combined_restore[@]}" --apply | jq -e '.ok and .applied == .entries and .removed == 2' >/dev/null
require_artifact "$state_dir/storage.local.json"
if "$binary" storage restore localStorage --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --from "$state_dir/storage.local.json" --apply --json >"$state_dir/storage-restore-rejected.json"; then
  exit 1
fi
jq -e '.code == "invalid_storage_snapshot"' "$state_dir/storage-restore-rejected.json" >/dev/null
if "$binary" storage indexeddb dump cdp-demo-missing-db settings --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json >/dev/null; then
  echo "IndexedDB dump unexpectedly opened a missing database" >&2
  exit 1
fi
if ! "$binary" storage indexeddb list --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok and all(.storage.databases[]; .name != "cdp-demo-missing-db") and any(.storage.databases[]; .name == "cdp-demo-db" and any(.stores[]; .name == "settings" and .count >= 1))' >/dev/null; then
  echo "IndexedDB dump changed the fixture database inventory" >&2
  exit 1
fi
"$binary" storage indexeddb get cdp-demo-db settings feature --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.found == true and .storage.value.enabled == true' >/dev/null
"$binary" storage indexeddb put cdp-demo-db settings agent null --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.created == true and .storage.value_source == "inline"' >/dev/null
playwright_idb=(storage export --format playwright --redact none --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --indexeddb-database cdp-demo-db --json)
if "$binary" "${playwright_idb[@]}" --indexeddb-limit 1 --out "$state_dir/truncated-idb.json" >"$state_dir/truncated-idb-result.json"; then
  echo "Playwright export accepted a truncated IndexedDB store" >&2
  exit 1
fi
test ! -e "$state_dir/truncated-idb.json"
"$binary" "${playwright_idb[@]}" --out "$state_dir/playwright-idb.json" \
  | jq -e '.ok and (has("snapshot") | not)' >/dev/null
jq -e '.origins[0].indexedDB[0] | .name == "cdp-demo-db" and .version == 1 and any(.stores[]; .name == "settings" and any(.records[]; .key == "agent" and .valueEncoded.v == "null"))' "$state_dir/playwright-idb.json" >/dev/null
"$binary" eval 'new Promise((resolve, reject) => {
  const request = indexedDB.open("cdp-second-db", 2);
  request.onupgradeneeded = () => request.result.createObjectStore("empty");
  request.onsuccess = () => { request.result.close(); resolve(true); };
  request.onerror = () => reject(request.error);
})' --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json | jq -e '.result.value == true' >/dev/null
"$binary" storage export --format playwright --indexeddb --redact none --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --out "$state_dir/playwright-all-idb.json" --json >/dev/null
jq -e '.origins[0].indexedDB | any(.[]; .name == "cdp-demo-db" and any(.stores[]; .name == "settings" and (.records | length > 0))) and any(.[]; .name == "cdp-second-db" and .version == 2 and any(.stores[]; .name == "empty" and .records == []))' "$state_dir/playwright-all-idb.json" >/dev/null
"$binary" storage indexeddb dump cdp-demo-db settings --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --out "$state_dir/indexeddb-dump.local.json" --json >/dev/null
jq -e '.ok and .storage.json_lossless == true and any(.storage.records[]; .key == "agent" and has("value") and .value == null)' "$state_dir/indexeddb-dump.local.json" >/dev/null
"$binary" storage export --redact none --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --include localStorage,sessionStorage --indexeddb-database cdp-demo-db --indexeddb-store settings --out "$state_dir/indexeddb-snapshot.local.json" --json >/dev/null
jq -e '.ok and .snapshot.indexeddb_dump.json_lossless and any(.snapshot.indexeddb_dump.records[]; .key == "agent" and .value == null)' "$state_dir/indexeddb-snapshot.local.json" >/dev/null
"$binary" storage snapshot --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --include localStorage --indexeddb-database cdp-demo-db --indexeddb-store settings --indexeddb-limit 1 --json \
  | jq -e '.snapshot.indexeddb_dump | .count == 1 and .has_more' >/dev/null
typed_cursor_scope=(--state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json)
"$binary" eval 'new Promise((resolve, reject) => {
  const open = indexedDB.open("cdp-typed-cursor");
  open.onupgradeneeded = () => {
    const store = open.result.createObjectStore("keys");
    store.put("infinite", Infinity);
    store.put("date", new Date(0));
    store.put("string", "fixture");
    store.put("binary", new Uint8Array([0, 255]));
    store.put("compound", [new Date(0), new Uint8Array([0, 255])]);
    store.put("last", [new Date(0), new Uint8Array([1])]);
  };
  open.onerror = () => reject(open.error);
  open.onsuccess = () => { open.result.close(); resolve(true); };
})' "${typed_cursor_scope[@]}" | jq -e '.result.value == true' >/dev/null
typed_cursor=
for typed_value in infinite date string binary compound last; do
  typed_page="$("$binary" storage indexeddb dump cdp-typed-cursor keys "${typed_cursor_scope[@]}" --page-size 1 --cursor "$typed_cursor")"
  jq -e --arg value "$typed_value" '.storage.records | map(.value) == [$value]' <<<"$typed_page" >/dev/null
  typed_cursor="$(jq -r '.storage.next_cursor // ""' <<<"$typed_page")"
done
[[ -z "$typed_cursor" ]]
write_non_json='new Promise((resolve, reject) => {
  const open = indexedDB.open("cdp-demo-db");
  open.onerror = () => reject(open.error);
  open.onsuccess = () => {
    const db = open.result;
    const tx = db.transaction("settings", "readwrite");
    tx.oncomplete = () => { db.close(); resolve(true); };
    tx.onerror = () => { db.close(); reject(tx.error); };
    const store = tx.objectStore("settings");
    store.put(new Map([["key", "value"]]), "non-json");
    store.put({large: 1n, bytes: new Uint8Array([0, 255])}, "bigint");
    store.put("date-key", new Date(1234));
    const cyclic = {};
    cyclic.self = cyclic;
    store.put(cyclic, "cyclic");
  };
})'
"$binary" eval "$write_non_json" --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --await-promise --json \
  | jq -e '.ok and .result.value == true' >/dev/null
"$binary" storage indexeddb dump cdp-demo-db settings --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok and .storage.json_lossless == false and ([.storage.records[] | select(has("value") | not) | .key] == ["bigint", "cyclic", "non-json"]) and any(.storage.records[]; .key == "agent" and has("value") and .value == null)' >/dev/null
# Preserve a hole, an explicit undefined entry, and a self-reference in one array.
"$binary" eval 'new Promise((resolve, reject) => {
  const open = indexedDB.open("cdp-demo-db");
  open.onerror = () => reject(open.error);
  open.onsuccess = () => {
    const db = open.result;
    const tx = db.transaction("settings", "readwrite");
    tx.oncomplete = () => { db.close(); resolve(true); };
    tx.onabort = () => { db.close(); reject(tx.error); };
    const array = new Array(4);
    array[1] = undefined;
    array.self = array;
    array.file = new File([new Uint8Array([0, 255])], "demo.bin", {type: "application/octet-stream", lastModified: 123});
    array[2] = array.file;
    array.blob = new Blob(["demo"], {type: "text/plain"});
    tx.objectStore("settings").put(array, "sparse");
  };
})' --await-promise --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json | jq -e '.result.value == true' >/dev/null
structured_scope=(--target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json)
structured_dump=(storage indexeddb dump cdp-demo-db settings --structured "${structured_scope[@]}")
"$binary" "${structured_dump[@]}" | jq -e '.storage.encoding == "structured-v1" and .storage.structured_lossless and (.storage.json_lossless | not)' >/dev/null
"$binary" storage snapshot --indexeddb-database cdp-demo-db --indexeddb-store settings --indexeddb-structured --out "$state_dir/structured.local.json" "${structured_scope[@]}" | jq -e '.snapshot.indexeddb_dump.structured_lossless' >/dev/null
"$binary" storage indexeddb clear cdp-demo-db settings "${structured_scope[@]}" >/dev/null
structured_restore=(storage import --only indexeddb --from "$state_dir/structured.local.json" --replace "${structured_scope[@]}")
"$binary" "${structured_restore[@]}" | jq -e '.dry_run and .indexeddb.applied == 0' >/dev/null
"$binary" "${structured_dump[@]}" | jq -e '.storage.count == 0' >/dev/null
"$binary" "${structured_restore[@]}" --apply | jq -e '.indexeddb.applied > 0' >/dev/null
"$binary" "${structured_dump[@]}" | jq -e --slurpfile original "$state_dir/structured.local.json" '.storage.structured_lossless and .storage.records == $original[0].snapshot.indexeddb_dump.records' >/dev/null
"$binary" eval 'new Promise((resolve, reject) => {
  const open = indexedDB.open("cdp-demo-db");
  open.onerror = () => reject(open.error);
  open.onsuccess = () => {
    const db = open.result;
    const request = db.transaction("settings").objectStore("settings").get("sparse");
    request.onerror = () => { db.close(); reject(request.error); };
    request.onsuccess = () => {
      const value = request.result;
      db.close();
      resolve(value.length === 4 && !(0 in value) && (1 in value) && value[1] === undefined && !(3 in value) && value.self === value
        && value.file instanceof File && value.file === value[2] && value.file.name === "demo.bin"
        && value.file.type === "application/octet-stream" && value.file.lastModified === 123 && value.file.size === 2
        && value.blob instanceof Blob && !(value.blob instanceof File) && value.blob.type === "text/plain" && value.blob.size === 4);
    };
  };
})' --await-promise "${structured_scope[@]}" | jq -e '.result.value == true' >/dev/null
jq '.snapshot.indexeddb_dump.records[-1].value = {"unknown":true}' "$state_dir/structured.local.json" >"$state_dir/structured-invalid.local.json"
if "$binary" "${structured_restore[@]}" --from "$state_dir/structured-invalid.local.json" --apply >"$state_dir/structured-invalid.json"; then
  exit 1
fi
jq -e '.code == "indexeddb_restore_aborted" and .data.indexeddb.applied == 0' "$state_dir/structured-invalid.json" >/dev/null
"$binary" "${structured_dump[@]}" | jq -e --slurpfile original "$state_dir/structured.local.json" '.storage.records == $original[0].snapshot.indexeddb_dump.records' >/dev/null
"$binary" storage indexeddb delete cdp-demo-db settings agent --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.deleted == true' >/dev/null
"$binary" storage indexeddb clear cdp-demo-db settings --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.cleared >= 1' >/dev/null
indexeddb_restore=(storage indexeddb restore --target "$collector_target_id" --from "$state_dir/indexeddb-dump.local.json" --state-dir "$state_dir/cdp-state" --json)
"$binary" "${indexeddb_restore[@]}" | jq -e '.ok and .storage.dry_run and .storage.applied == 0' >/dev/null
"$binary" storage indexeddb put cdp-demo-db settings restore-sentinel true --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json >/dev/null
jq -e '.storage.records += [{"key":null,"value":1}] | .storage.count += 1' "$state_dir/indexeddb-dump.local.json" >"$state_dir/indexeddb-invalid.local.json"
if "$binary" "${indexeddb_restore[@]}" --from "$state_dir/indexeddb-invalid.local.json" --replace --apply >"$state_dir/indexeddb-aborted.json"; then
  exit 1
fi
jq -e '.code == "indexeddb_restore_aborted" and .data.storage.applied == 0 and (.message | contains("rolled back")) and .remediation_commands[0] == "cdp storage indexeddb list --help"' "$state_dir/indexeddb-aborted.json" >/dev/null
"$binary" storage indexeddb dump cdp-demo-db settings --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json \
  | jq -e '.ok and .storage.count == 1 and .storage.records[0].key == "restore-sentinel"' >/dev/null
for backend in localStorage sessionStorage; do
  "$binary" storage set "$backend" restore-extra temporary --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
done
combined_restore=(storage import --only localStorage,sessionStorage,indexeddb --target "$collector_target_id" --from "$state_dir/indexeddb-snapshot.local.json" --state-dir "$state_dir/cdp-state" --replace --json)
"$binary" "${combined_restore[@]}" | jq -e '.ok and .dry_run and .applied == 0 and .indexeddb.applied == 0 and .indexeddb.existing == 1 and .remove_candidates == 2' >/dev/null
jq '.snapshot.indexeddb_dump.records += [{"key":null,"value":1}] | .snapshot.indexeddb_dump.count += 1' "$state_dir/indexeddb-snapshot.local.json" >"$state_dir/mixed-invalid.local.json"
if "$binary" "${combined_restore[@]}" --from "$state_dir/mixed-invalid.local.json" --apply >"$state_dir/mixed-aborted.json"; then
  exit 1
fi
jq -e '.code == "indexeddb_restore_aborted" and .data.applied == 0 and .data.indexeddb.applied == 0' "$state_dir/mixed-aborted.json" >/dev/null
for backend in localStorage sessionStorage; do
  "$binary" storage get "$backend" restore-extra --target "$collector_target_id" --state-dir "$state_dir/cdp-state" --json \
    | jq -e '.storage.value == "temporary"' >/dev/null
done
"$binary" "${combined_restore[@]}" --apply | jq -e '.ok and .applied == .entries and .removed == 2 and .indexeddb.applied > 0 and .backends == ["localStorage","sessionStorage","indexeddb"]' >/dev/null
"$binary" storage indexeddb dump cdp-demo-db settings --state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json \
  | jq -e '.ok and all(.storage.records[]; .key != "restore-sentinel") and any(.storage.records[]; .key == "agent" and has("value") and .value == null)' >/dev/null
cookie_scope=(--state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json)
jq --arg host 127.0.0.1 '.cookies = [
  {name:"playwright-cookie", value:"playwright-cookie-fixture", domain:$host, path:"/", expires:-1, httpOnly:true, secure:false, sameSite:"Lax"},
  {name:"wrong-path", value:"ignored", domain:$host, path:"/other"},
  {name:"wrong-domain", value:"ignored", domain:"other.example", path:"/"}
]' "$playwright_state" >"$state_dir/playwright-cookies.json"
playwright_cookies=(storage import --only localStorage,cookies "${cookie_scope[@]}" --playwright-url "$app_url" --from "$state_dir/playwright-cookies.json")
"$binary" "${playwright_cookies[@]}" | jq -e '.ok and .dry_run and .cookies.count == 1 and .cookies.applied == 0 and (tostring | contains("playwright-cookie-fixture") | not)' >/dev/null
"$binary" storage cookies list "${cookie_scope[@]}" | jq -e 'all(.cookies[]; .name != "playwright-cookie")' >/dev/null
"$binary" "${playwright_cookies[@]}" --apply | jq -e '.ok and .applied == 1 and .cookies.applied == 1 and (tostring | contains("playwright-cookie-fixture") | not)' >/dev/null
"$binary" storage cookies list "${cookie_scope[@]}" | jq -e 'any(.cookies[]; .name == "playwright-cookie" and .value == "playwright-cookie-fixture" and .httpOnly)' >/dev/null
playwright_export="$state_dir/playwright-export.json"
"$binary" storage export --format playwright --redact none "${cookie_scope[@]}" --out "$playwright_export" \
  | jq -e '.ok and .artifact.type == "playwright-storage-state" and (has("snapshot") | not) and (tostring | contains("fixture-private") | not)' >/dev/null
jq -e --arg origin "$app_url" '.origins | length == 1 and first.origin == $origin and any(first.localStorage[]; .name == "feature" and .value == "fixture-private")' "$playwright_export" >/dev/null
"$binary" storage cookies set "${cookie_scope[@]}" --name playwright-cookie --value modified >/dev/null
"$binary" storage import --only cookies "${cookie_scope[@]}" --playwright-url "$app_url" --from "$playwright_export" --apply | jq -e '.ok and .cookies.applied > 0' >/dev/null
"$binary" storage cookies list "${cookie_scope[@]}" | jq -e 'any(.cookies[]; .name == "playwright-cookie" and .value == "playwright-cookie-fixture" and .httpOnly)' >/dev/null
"$binary" storage cookies set "${cookie_scope[@]}" --name restore-feature --value captured --http-only --same-site Lax >/dev/null
"$binary" storage export --redact none "${cookie_scope[@]}" --include cookies --indexeddb-database cdp-demo-db --indexeddb-store settings --out "$state_dir/cookie-snapshot.local.json" >/dev/null
"$binary" storage cookies set "${cookie_scope[@]}" --name restore-feature --value modified >/dev/null
"$binary" storage cookies set "${cookie_scope[@]}" --name restore-extra --value remove >/dev/null
"$binary" storage cookies set "${cookie_scope[@]}" --name restore-other --value keep --path /other >/dev/null
cookie_restore=(storage import --only cookies,indexeddb "${cookie_scope[@]}" --from "$state_dir/cookie-snapshot.local.json" --replace)
"$binary" "${cookie_restore[@]}" | jq -e '.ok and .dry_run and .cookies.applied == 0 and .cookies.remove_candidates == 1' >/dev/null
"$binary" "${cookie_restore[@]}" --apply | jq -e '.ok and .cookies.applied >= 1 and .cookies.removed == 1 and .indexeddb.applied > 0' >/dev/null
"$binary" storage cookies list "${cookie_scope[@]}" | jq -e 'any(.cookies[]; .name == "restore-feature" and .value == "captured" and .httpOnly and .sameSite == "Lax") and all(.cookies[]; .name != "restore-extra")' >/dev/null
"$binary" storage cookies list "${cookie_scope[@]}" --url "$app_url/other" | jq -e 'any(.cookies[]; .name == "restore-other" and .value == "keep")' >/dev/null
"$binary" storage cache list --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and (.storage.caches[] | select(.name == "cdp-demo-cache" and (.requests[] | select(.url | contains("/api/cached")))))' >/dev/null
"$binary" storage cache get cdp-demo-cache "$app_url/api/cached" --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.found == true and .storage.response.content_type == "application/json" and (.storage.body.text | contains("\"cached\":true"))' >/dev/null
cache_scope=(--state-dir "$state_dir/cdp-state" --target "$collector_target_id" --json)
"$binary" eval 'caches.open("cdp-demo-cache").then(c => c.put(new Request(location.origin + "/binary", {headers: {"x-fixture": "v1"}}), new Response(new Uint8Array([0, 255, 42]), {status: 201, headers: {"x-fixture": "saved", "Vary": "x-fixture"}})))' "${cache_scope[@]}" >/dev/null
"$binary" storage list --include buckets "${cache_scope[@]}" | jq -e '.storage.buckets == []' >/dev/null
"$binary" eval 'navigator.storageBuckets.open("fixture-bucket").then(bucket => bucket.name)' "${cache_scope[@]}" >/dev/null
"$binary" storage list --include buckets "${cache_scope[@]}" | jq -e '.storage.buckets == ["fixture-bucket"]' >/dev/null
"$binary" storage export --include buckets "${cache_scope[@]}" | jq -e '.snapshot.buckets == ["fixture-bucket"]' >/dev/null
if "$binary" storage cache list --bucket missing-bucket "${cache_scope[@]}" >"$state_dir/cache-bucket-error.json"; then
  echo "missing storage bucket was accepted" >&2
  exit 1
fi
jq -e '.code == "storage_bucket_missing"' "$state_dir/cache-bucket-error.json" >/dev/null
"$binary" storage cache put cdp-demo-cache "$app_url/bucket-only" bucket-value --bucket fixture-bucket "${cache_scope[@]}" >/dev/null
"$binary" storage cache get cdp-demo-cache "$app_url/bucket-only" --bucket fixture-bucket "${cache_scope[@]}" | jq -e '.storage.bucket == "fixture-bucket" and .storage.body.text == "bucket-value"' >/dev/null
"$binary" storage cache list --bucket fixture-bucket "${cache_scope[@]}" | jq -e '.storage.request_count == 1' >/dev/null
bucket_snapshot="$state_dir/cache-bucket.local.json"
"$binary" storage export --redact none --cache-name cdp-demo-cache --cache-bucket fixture-bucket --out "$bucket_snapshot" "${cache_scope[@]}" | jq -e '.snapshot.cache_dump | .bucket == "fixture-bucket" and .complete and .count == 1' >/dev/null
"$binary" storage export --redact none --cache-name cdp-demo-cache --cache-bucket missing-bucket "${cache_scope[@]}" | jq -e '.snapshot.cache_dump | .complete == false and .reason == "storage_bucket_missing"' >/dev/null
"$binary" storage cache delete cdp-demo-cache "$app_url/bucket-only" --bucket fixture-bucket "${cache_scope[@]}" | jq -e '.storage.deleted' >/dev/null
"$binary" storage cache clear --all --bucket fixture-bucket "${cache_scope[@]}" | jq -e '.storage.cleared == ["cdp-demo-cache"]' >/dev/null
"$binary" storage cache list "${cache_scope[@]}" | jq -e 'any(.storage.caches[]; .name == "cdp-demo-cache")' >/dev/null
"$binary" storage list --include buckets "${cache_scope[@]}" | jq -e '.storage.buckets == ["fixture-bucket"]' >/dev/null
bucket_restore=(storage import --only cache "${cache_scope[@]}" --from "$bucket_snapshot" --replace)
"$binary" "${bucket_restore[@]}" | jq -e '.dry_run and .cache.bucket == "fixture-bucket" and .cache.applied == 0' >/dev/null
"$binary" storage cache get cdp-demo-cache "$app_url/bucket-only" --bucket fixture-bucket "${cache_scope[@]}" | jq -e '.storage.found != true' >/dev/null
jq '.snapshot.cache_dump.bucket = "missing-bucket"' "$bucket_snapshot" >"$state_dir/cache-missing-bucket.local.json"
if "$binary" storage import --only cache "${cache_scope[@]}" --from "$state_dir/cache-missing-bucket.local.json" --apply >"$state_dir/cache-bucket-restore-error.json"; then
  echo "restore accepted a missing storage bucket" >&2
  exit 1
fi
jq -e '.code == "cache_restore_failed" and .data.cache.failure == "storage_bucket_missing" and .data.cache.applied == 0' "$state_dir/cache-bucket-restore-error.json" >/dev/null
"$binary" "${bucket_restore[@]}" --apply | jq -e '.cache.bucket == "fixture-bucket" and .cache.applied == 1' >/dev/null
"$binary" storage cache get cdp-demo-cache "$app_url/bucket-only" --bucket fixture-bucket "${cache_scope[@]}" | jq -e '.storage.body.text == "bucket-value"' >/dev/null
"$binary" storage cache get cdp-demo-cache "$app_url/bucket-only" "${cache_scope[@]}" | jq -e '.storage.found != true' >/dev/null
indexed_bucket_scope=(--bucket fixture-bucket "${cache_scope[@]}")
"$binary" eval '(async () => {const bucket = await navigator.storageBuckets.open("fixture-bucket"); await new Promise((resolve, reject) => {const request = bucket.indexedDB.open("cdp-demo-db", 1); request.onupgradeneeded = () => request.result.createObjectStore("settings"); request.onsuccess = () => {request.result.close(); resolve(true);}; request.onerror = () => reject(request.error);});})()' --await-promise "${cache_scope[@]}" >/dev/null
"$binary" storage indexeddb list "${indexed_bucket_scope[@]}" | jq -e '.storage.bucket == "fixture-bucket" and any(.storage.databases[]; .name == "cdp-demo-db")' >/dev/null
"$binary" storage indexeddb put cdp-demo-db settings bucket-only '{"preserved":true}' "${indexed_bucket_scope[@]}" | jq -e '.storage.created' >/dev/null
"$binary" storage indexeddb get cdp-demo-db settings bucket-only "${indexed_bucket_scope[@]}" | jq -e '.storage.value.preserved' >/dev/null
"$binary" storage indexeddb dump cdp-demo-db settings "${indexed_bucket_scope[@]}" | jq -e '.storage.bucket == "fixture-bucket" and .storage.records[0].key == "bucket-only"' >/dev/null
"$binary" storage export --redact none --indexeddb-database cdp-demo-db --indexeddb-store settings --indexeddb-bucket fixture-bucket --out "$state_dir/indexeddb-bucket.local.json" "${cache_scope[@]}" | jq -e '.snapshot.indexeddb_dump.bucket == "fixture-bucket"' >/dev/null
"$binary" storage indexeddb delete cdp-demo-db settings bucket-only "${indexed_bucket_scope[@]}" | jq -e '.storage.deleted' >/dev/null
indexed_bucket_restore=(storage import --only indexeddb "${cache_scope[@]}" --from "$state_dir/indexeddb-bucket.local.json" --replace)
"$binary" "${indexed_bucket_restore[@]}" | jq -e '.indexeddb.bucket == "fixture-bucket" and .indexeddb.applied == 0' >/dev/null
"$binary" "${indexed_bucket_restore[@]}" --apply | jq -e '.indexeddb.applied == 1' >/dev/null
"$binary" storage indexeddb get cdp-demo-db settings bucket-only "${indexed_bucket_scope[@]}" | jq -e '.storage.value.preserved' >/dev/null
"$binary" storage indexeddb get cdp-demo-db settings bucket-only "${cache_scope[@]}" | jq -e '.storage.found != true' >/dev/null
"$binary" storage indexeddb clear cdp-demo-db settings "${indexed_bucket_scope[@]}" | jq -e '.storage.cleared == 1' >/dev/null
cache_snapshot="$state_dir/cache-snapshot.local.json"
"$binary" storage export --redact none "${cache_scope[@]}" --include cache --cache-name cdp-demo-cache --out "$cache_snapshot" | jq -e '.snapshot.cache_dump.complete and any(.snapshot.cache_dump.entries[]; .body == "AP8q")' >/dev/null
"$binary" storage export --redact none "${cache_scope[@]}" --include cache --cache-name cdp-demo-cache --cache-max-bytes 1 --out "$state_dir/cache-partial.local.json" | jq -e '.snapshot.cache_dump | .complete == false and .reason == "byte_limit"' >/dev/null
"$binary" storage cache put keep-cache "$app_url/untouched" keep "${cache_scope[@]}" >/dev/null
"$binary" storage cache put cdp-demo-cache "$app_url/extra-cache-entry" delete "${cache_scope[@]}" >/dev/null
if "$binary" storage import --only cache "${cache_scope[@]}" --from "$state_dir/cache-partial.local.json" --replace --apply >"$state_dir/cache-rejected.json"; then
  echo "partial cache snapshot was accepted" >&2
  exit 1
fi
jq -e '.code == "invalid_cache_dump" and (.message | contains("snapshot.cache_dump.reason"))' "$state_dir/cache-rejected.json" >/dev/null
jq '.snapshot.cache_dump.entries[0].body = "!"' "$cache_snapshot" >"$state_dir/cache-invalid.local.json"
if "$binary" storage import --only cache "${cache_scope[@]}" --from "$state_dir/cache-invalid.local.json" --replace --apply >"$state_dir/cache-invalid.json"; then
  echo "invalid cache entry was accepted" >&2
  exit 1
fi
jq -e '.code == "cache_restore_failed" and .data.cache.failure == "invalid_entry" and .data.cache.applied == 0 and .data.cache.cleared == false and (.message | contains("preview again without --apply"))' "$state_dir/cache-invalid.json" >/dev/null
cache_restore=(storage import --only cache "${cache_scope[@]}" --from "$cache_snapshot" --replace)
"$binary" "${cache_restore[@]}" | jq -e '.ok and .dry_run and .cache.applied == 0 and .cache.cleared == false' >/dev/null
"$binary" "${cache_restore[@]}" --apply | jq -e '.ok and .cache.applied == .cache.count and .cache.cleared' >/dev/null
"$binary" storage cache list "${cache_scope[@]}" | jq -e 'any(.storage.caches[]; .name == "keep-cache") and all(.storage.caches[].requests[]; (.url | endswith("/extra-cache-entry") | not))' >/dev/null
"$binary" eval 'caches.open("cdp-demo-cache").then(async c => { const r = await c.match(new Request(location.origin + "/binary", {headers: {"x-fixture": "v1"}})); return [r.status, r.headers.get("x-fixture"), ...new Uint8Array(await r.arrayBuffer())]; })' "${cache_scope[@]}" | jq -e '.result.value == [201,"saved",0,255,42]' >/dev/null
"$binary" storage cache put cdp-demo-cache "$app_url/api/agent" '{"agent":true}' --content-type application/json --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.found == true and .storage.created == true and .storage.body_source == "inline"' >/dev/null
"$binary" storage cache delete cdp-demo-cache "$app_url/api/agent" --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and .storage.deleted == true' >/dev/null
"$binary" storage cache clear cdp-demo-cache --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e '.ok == true and (.storage.cleared | index("cdp-demo-cache"))' >/dev/null
"$binary" storage service-workers list --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e --arg scope "$app_url/" '.ok == true and (.storage.registrations[] | select(.scope_url == $scope))' >/dev/null
"$binary" storage export --redact none --include service-workers --out "$state_dir/workers.local.json" "${cache_scope[@]}" \
  | jq -e --arg script "$app_url/sw.js" 'any(.snapshot.service_workers[]; .active.script_url == $script)' >/dev/null
"$binary" storage service-workers unregister --scope "$app_url/" --state-dir "$state_dir/cdp-state" --url-contains "$app_url" --json \
  | jq -e --arg scope "$app_url/" '.ok == true and .storage.found == true and (.storage.unregistered[] | select(.scope_url == $scope and .result == true))' >/dev/null
jq --arg scope "$app_url/" '(.snapshot.service_workers[] | select(.scope_url == $scope) | .active.script_url) = "https://example.test/sw.js"' "$state_dir/workers.local.json" >"$state_dir/workers-wrong-origin.local.json"
if "$binary" storage restore service-workers --scope "$app_url/" --type classic --from "$state_dir/workers-wrong-origin.local.json" "${cache_scope[@]}" --apply >"$state_dir/worker-rejected.json"; then
  echo "cross-origin service worker was accepted" >&2
  exit 1
fi
jq -e '.code == "service_worker_origin_mismatch" and (.message | contains("Preview again without --apply"))' "$state_dir/worker-rejected.json" >/dev/null
worker_restore=(storage restore service-workers --scope "$app_url/" --type classic --from "$state_dir/workers.local.json" "${cache_scope[@]}")
"$binary" "${worker_restore[@]}" | jq -e '.ok and .dry_run and (.applied | not)' >/dev/null
"$binary" storage service-workers list "${cache_scope[@]}" | jq -e '.storage.count == 0' >/dev/null
"$binary" "${worker_restore[@]}" --apply | jq -e --arg script "$app_url/sw.js" '.ok and .applied and .script_url == $script' >/dev/null
"$binary" storage service-workers list "${cache_scope[@]}" | jq -e --arg scope "$app_url/" 'any(.storage.registrations[]; .scope_url == $scope)' >/dev/null
"$binary" screenshot --state-dir "$state_dir/cdp-state" --out "$state_dir/demo.png" --json \
  | jq -e --arg path "$state_dir/demo.png" '.ok == true and .screenshot.path == $path and .screenshot.bytes > 0' >/dev/null
require_artifact "$state_dir/demo.png"
mkdir -p "$state_dir/debug-bundle"
debug_bundle_report="$state_dir/debug-bundle.json"
"$binary" workflow debug-bundle --state-dir "$state_dir/cdp-state" --url "$app_url?token=demo-secret" --since 2s --out-dir "$state_dir/debug-bundle" --run-id demo-run --task-id demo-debug-bundle --stage demo-debug --keep-open --json >"$debug_bundle_report"
jq -e --arg path "$state_dir/debug-bundle/debug-bundle.bundle.json" '.ok == true and .artifact.path == $path and .workflow.name == "debug-bundle" and .workflow.trigger == "navigate" and .workflow.reloaded == false and .workflow.ignore_cache == true and .workflow.cache_policy == "bypass_http_cache" and .workflow.request_count >= 1 and .workflow.message_count >= 1 and (.bundle.schema_version == "cdp-evidence-bundle/v1") and .bundle.default_json == "artifact_references" and (.bundle.public_safe_artifacts >= 1) and (.bundle.local_only_artifacts >= 1) and (.bundle.commands[0].task_id == "demo-debug-bundle") and (.bundle.commands[0].artifact_path == $path) and (.bundle.stages[0].name == "demo-debug") and (has("requests") | not) and (.artifacts | length >= 8) and (.artifact_list[] | select(.type == "workflow-debug-bundle-command-log" and .classification == "public_safe"))' "$debug_bundle_report" >/dev/null
debug_bundle_target_id="$(jq -er '.target.id | select(length > 0)' "$debug_bundle_report")"
require_artifact "$state_dir/debug-bundle/debug-bundle.bundle.json"
require_artifact "$state_dir/debug-bundle/debug-bundle.command-log.jsonl"
require_artifact "$state_dir/debug-bundle/debug-bundle.stage-log.json"
protocol_shot_report="$state_dir/protocol-shot.json"
if ! "$binary" protocol exec Page.captureScreenshot --target "$debug_bundle_target_id" --params '{"format":"png"}' --save "$state_dir/protocol-shot.png" --state-dir "$state_dir/cdp-state" --json >"$protocol_shot_report"; then
  echo "protocol screenshot command failed:" >&2
  sed -n '1,120p' "$protocol_shot_report" >&2
  exit 1
fi
if ! jq -e --arg path "$state_dir/protocol-shot.png" '.ok == true and .artifact.path == $path and .artifact.bytes > 0 and .result.data.omitted == true' "$protocol_shot_report" >/dev/null; then
  echo "protocol screenshot assertion failed:" >&2
  sed -n '1,120p' "$protocol_shot_report" >&2
  exit 1
fi
require_artifact "$state_dir/protocol-shot.png"
protocol_index_open_output="$("$binary" open "$app_url?protocol-index=1" --new-tab --run-id demo-run --task-id protocol-index --root-task-id protocol-index --state-dir "$state_dir/cdp-state" --json)"
protocol_index_target_id="$(jq -er '.page.id | select(length > 0)' <<<"$protocol_index_open_output")"
duplicate_selection_open_output="$("$binary" open "$app_url?protocol-index=2" --new-tab --run-id demo-run --task-id duplicate-selection --root-task-id duplicate-selection --state-dir "$state_dir/cdp-state" --json)"
duplicate_selection_target_id="$(jq -er '.page.id | select(length > 0)' <<<"$duplicate_selection_open_output")"
for duplicate_target_id in "$protocol_index_target_id" "$duplicate_selection_target_id"; do
  "$binary" assert title 'cdp-cli demo app' --target "$duplicate_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
done
selection_pages_json="$("$binary" pages --state-dir "$state_dir/cdp-state" --json)"
protocol_index_short_id="$(jq -er --arg id "$protocol_index_target_id" '.pages[] | select(.id == $id) | .short_id' <<<"$selection_pages_json")"
duplicate_selection_short_id="$(jq -er --arg id "$duplicate_selection_target_id" '.pages[] | select(.id == $id) | .short_id' <<<"$selection_pages_json")"
protocol_index_candidate_index="$(jq -er --arg id "$protocol_index_target_id" '.pages[] | select(.id == $id) | .index' <<<"$selection_pages_json")"
duplicate_selection_candidate_index="$(jq -er --arg id "$duplicate_selection_target_id" '.pages[] | select(.id == $id) | .index' <<<"$selection_pages_json")"
for selector_flag in --url-contains --title-contains; do
  selector_value="protocol-index="
  if [[ "$selector_flag" == "--title-contains" ]]; then
    selector_value="cdp-cli demo app"
  fi
  set +e
  ambiguous_selector_output="$("$binary" eval 'document.title' "$selector_flag" "$selector_value" --state-dir "$state_dir/cdp-state" --json)"
  ambiguous_selector_code=$?
  set -e
  if [[ "$ambiguous_selector_code" -ne 2 ]]; then
    echo "installed duplicate-page selector exit code ($selector_flag): $ambiguous_selector_code" >&2
    echo "$ambiguous_selector_output" >&2
    exit 1
  fi
  jq -e --arg first_id "$protocol_index_target_id" --arg second_id "$duplicate_selection_target_id" --arg first "$protocol_index_short_id" --arg second "$duplicate_selection_short_id" --argjson first_index "$protocol_index_candidate_index" --argjson second_index "$duplicate_selection_candidate_index" '
    .ok == false and .code == "ambiguous_target" and
    (.data.candidate_count >= 2) and
    (.data.candidate_ids | index($first_id) != null) and
    (.data.candidate_ids | index($second_id) != null) and
    (.data.candidate_short_ids | index($first) != null) and
    (.data.candidate_short_ids | index($second) != null) and
    (.data.candidate_indexes | index($first_index) != null) and
    (.data.candidate_indexes | index($second_index) != null) and
    (.data.candidate_truncated | type == "boolean") and
    ((.data | has("url")) | not) and ((.data | has("title")) | not)
  ' <<<"$ambiguous_selector_output" >/dev/null
done
set +e
plain_ambiguous_output="$("$binary" eval 'document.title' --url-contains 'protocol-index=' --state-dir "$state_dir/cdp-state" 2>&1)"
plain_ambiguous_code=$?
set -e
if [[ "$plain_ambiguous_code" -ne 2 ]]; then
  echo "installed plain duplicate-page selector exit code: $plain_ambiguous_code" >&2
  echo "$plain_ambiguous_output" >&2
  exit 1
fi
grep -Fq 'Candidate targets:' <<<"$plain_ambiguous_output"
grep -Fq "$protocol_index_target_id" <<<"$plain_ambiguous_output"
grep -Fq "$duplicate_selection_target_id" <<<"$plain_ambiguous_output"
if grep -Fq 'cdp-cli demo app' <<<"$plain_ambiguous_output" || grep -Fq 'http://' <<<"$plain_ambiguous_output"; then
  echo "installed plain target recovery exposed page title or URL" >&2
  echo "$plain_ambiguous_output" >&2
  exit 1
fi
set +e
selector_conflict_output="$("$binary" eval 'window.__cdpSelectorConflictExecuted = true' --target "$protocol_index_target_id" --url-contains 'protocol-index=1' --state-dir "$state_dir/cdp-state" --json)"
selector_conflict_code=$?
set -e
if [[ "$selector_conflict_code" -ne 2 ]]; then
  echo "installed selector-conflict exit code: $selector_conflict_code" >&2
  echo "$selector_conflict_output" >&2
  exit 1
fi
jq -e '.ok == false and .code == "invalid_target_selector" and (.message | contains("only one"))' <<<"$selector_conflict_output" >/dev/null
"$binary" eval 'window.__cdpSelectorConflictExecuted === undefined' --target "$protocol_index_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .result.value == true' >/dev/null
"$binary" page close --target "$duplicate_selection_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .target_gone == true' >/dev/null
protocol_index="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg id "$protocol_index_target_id" '.pages[] | select(.id == $id) | .index')"
test "$protocol_index" -gt 0
diagnostic_page_count_before="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
diagnostic_verify_index_report="$state_dir/workflow-verify-target-index.json"
"$binary" workflow verify --target-index "$protocol_index" --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$diagnostic_verify_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .workflow.trigger == "observe" and .workflow.requested_url == "" and (.workflow.collector_errors | length == 0)' "$diagnostic_verify_index_report" >/dev/null
diagnostic_a11y_index_report="$state_dir/workflow-a11y-target-index.json"
"$binary" workflow a11y --target-index "$protocol_index" --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$diagnostic_a11y_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .workflow.requested_url == "" and (.workflow.collector_errors | length == 0)' "$diagnostic_a11y_index_report" >/dev/null
diagnostic_a11y_interactive=(workflow a11y --interactive-only --target-index "$protocol_index" --wait 0s --state-dir "$state_dir/cdp-state" --json)
"$binary" "${diagnostic_a11y_interactive[@]}" >"$state_dir/workflow-a11y-interactive-before.json"
"$binary" eval 'document.body.insertAdjacentHTML("beforeend", "<section id=a11y-synthetic-probe><h1>First</h1><h4>Skipped</h4><img width=10 height=10><button></button><button disabled></button><button hidden></button><button aria-label=Named></button></section>"); true' --target "$protocol_index_target_id" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok and .result.value' >/dev/null
"$binary" "${diagnostic_a11y_interactive[@]}" \
  | jq -e --slurpfile before "$state_dir/workflow-a11y-interactive-before.json" '.ok and .a11y.interactive_only and .a11y.images_without_alt == 0 and .a11y.heading_skips == 0 and .a11y.form_controls_without_name == ($before[0].a11y.form_controls_without_name + 1) and .workflow.issue_count == ($before[0].workflow.issue_count + 1)' >/dev/null
"$binary" eval 'document.querySelector("#a11y-synthetic-probe").remove(); true' --target "$protocol_index_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
diagnostic_perf_index_trace="$state_dir/workflow-perf-target-index.json"
diagnostic_perf_index_report="$state_dir/workflow-perf-target-index-report.json"
"$binary" workflow perf --target-index "$protocol_index" --wait 0s --trace "$diagnostic_perf_index_trace" --state-dir "$state_dir/cdp-state" --json >"$diagnostic_perf_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" --arg path "$diagnostic_perf_index_trace" '.ok == true and .target.id == $id and .target_index == $index and .workflow.requested_url == "" and .trace.stream.closed == true and .artifact.path == $path' "$diagnostic_perf_index_report" >/dev/null
require_artifact "$diagnostic_perf_index_trace"
diagnostic_page_count_after_observe="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$diagnostic_page_count_after_observe" -eq "$diagnostic_page_count_before"
diagnostic_navigation_url="$app_url?diagnostic-indexed-navigation=1"
diagnostic_navigation_report="$state_dir/workflow-verify-target-index-navigation.json"
"$binary" workflow verify "$diagnostic_navigation_url" --target-index "$protocol_index" --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$diagnostic_navigation_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" --arg url "$diagnostic_navigation_url" '.ok == true and .target.id == $id and .target_index == $index and .target.url == $url and .workflow.trigger == "navigate" and .workflow.requested_url == $url' "$diagnostic_navigation_report" >/dev/null
diagnostic_page_count_after_navigation="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$diagnostic_page_count_after_navigation" -eq "$diagnostic_page_count_before"
responsive_url_only_report="$state_dir/workflow-responsive-url-only.json"
responsive_url_only_before="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
"$binary" workflow responsive-audit "$app_url?responsive-created=1" --viewports desktop --include layout --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$responsive_url_only_report"
jq -e '.ok == true and (.workflow.url | startswith("http://127.0.0.1:")) and (.results | length == 1) and .workflow.emulation_cleared == true and .cleanup.attempted == true and .cleanup.closed == true and .cleanup.target_gone == true and .workflow.cleanup.closed == true' "$responsive_url_only_report" >/dev/null
responsive_url_only_after="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$responsive_url_only_after" -eq "$responsive_url_only_before"
responsive_index_report="$state_dir/workflow-responsive-target-index.json"
responsive_index_before="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
responsive_index="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg id "$protocol_index_target_id" '([.pages[].id] | index($id)) as $index | if $index == null then empty else $index + 1 end')"
test "$responsive_index" -gt 0
"$binary" workflow responsive-audit --target-index "$responsive_index" --viewports desktop --include layout --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$responsive_index_report"
if ! jq -e --arg id "$protocol_index_target_id" --argjson index "$responsive_index" '.ok == true and .target.id == $id and .target_index == $index and (.workflow.url | startswith("http://127.0.0.1:")) and (.results | length == 1) and .workflow.emulation_cleared == true and .cleanup.skipped == true and .cleanup.reason == "caller_owned" and .workflow.cleanup.reason == "caller_owned"' "$responsive_index_report" >/dev/null; then
  echo "responsive indexed cleanup assertion failed:" >&2
  jq --arg id "$protocol_index_target_id" --argjson index "$responsive_index" '{ok: (.ok == true), target: (.target.id == $id), target_index: (.target_index == $index), loopback_url: (.workflow.url | startswith("http://127.0.0.1:")), result_count: (.results | length == 1), emulation_cleared: (.workflow.emulation_cleared == true), cleanup_skipped: (.cleanup.skipped == true), cleanup_reason: .cleanup.reason, workflow_cleanup_reason: .workflow.cleanup.reason}' "$responsive_index_report" >&2
  sed -n '1,160p' "$responsive_index_report" >&2
  exit 1
fi
responsive_index_after="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$responsive_index_after" -eq "$responsive_index_before"
responsive_navigation_url="$app_url?responsive-indexed-navigation=1"
responsive_navigation_report="$state_dir/workflow-responsive-target-index-navigation.json"
responsive_navigation_before="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
responsive_navigation_index="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg id "$protocol_index_target_id" '([.pages[].id] | index($id)) as $index | if $index == null then empty else $index + 1 end')"
test "$responsive_navigation_index" -gt 0
"$binary" workflow responsive-audit "$responsive_navigation_url" --target-index "$responsive_navigation_index" --viewports desktop --include layout --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$responsive_navigation_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$responsive_navigation_index" --arg url "$responsive_navigation_url" '.ok == true and .target.id == $id and .target_index == $index and .target.url == $url and .workflow.url == $url and (.results | length == 1) and .workflow.emulation_cleared == true and .cleanup.skipped == true and .cleanup.reason == "caller_owned"' "$responsive_navigation_report" >/dev/null
responsive_navigation_after="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$responsive_navigation_after" -eq "$responsive_navigation_before"
protocol_index="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg id "$protocol_index_target_id" '([.pages[].id] | index($id)) as $index | if $index == null then empty else $index + 1 end')"
test "$protocol_index" -gt 0
storage_index_report="$state_dir/storage-target-index.json"
"$binary" storage list --target-index "$protocol_index" --include localStorage,sessionStorage,cookies --state-dir "$state_dir/cdp-state" --json >"$storage_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.storage.local_storage | has("entries")) and (.storage.session_storage | has("keys"))' "$storage_index_report" >/dev/null
"$binary" storage set localStorage indexed_target yes --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.value == "yes"' >/dev/null
"$binary" storage get localStorage indexed_target --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.value == "yes"' >/dev/null
"$binary" storage delete localStorage indexed_target --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index' >/dev/null
"$binary" storage cookies list --target-index "$protocol_index" --url "$app_url" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.url | type == "string")' >/dev/null
"$binary" storage cookies set --target-index "$protocol_index" --url "$app_url" --name indexed_target --value yes --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .cookie.name == "indexed_target"' >/dev/null
"$binary" storage cookies delete --target-index "$protocol_index" --url "$app_url" --name indexed_target --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .cookie.name == "indexed_target"' >/dev/null
storage_index_snapshot="$state_dir/storage-target-index-snapshot.json"
"$binary" storage snapshot --target-index "$protocol_index" --include localStorage --redact safe --out "$storage_index_snapshot" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" --arg path "$storage_index_snapshot" '.ok == true and .target.id == $id and .target_index == $index and .artifact.path == $path and .storage.redact == "safe"' >/dev/null
require_artifact "$storage_index_snapshot"
"$binary" storage indexeddb list --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.storage.databases | type == "array")' >/dev/null
"$binary" storage indexeddb get cdp-demo-db settings feature --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.found == true' >/dev/null
"$binary" storage indexeddb put cdp-demo-db settings indexed-target '{"from":"target-index"}' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.value_source == "inline"' >/dev/null
"$binary" storage indexeddb delete cdp-demo-db settings indexed-target --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.deleted == true' >/dev/null
"$binary" storage cache list --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.storage.caches | type == "array")' >/dev/null
"$binary" storage cache get cdp-demo-cache "$app_url/api/cached" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.found == true' >/dev/null
"$binary" storage cache put cdp-demo-cache "$app_url/api/indexed-target" '{"from":"target-index"}' --content-type application/json --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.body_source == "inline"' >/dev/null
"$binary" storage cache delete cdp-demo-cache "$app_url/api/indexed-target" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .storage.deleted == true' >/dev/null
"$binary" storage service-workers list --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.storage.registrations | type == "array")' >/dev/null
indexed_file_trial_report="$state_dir/file-target-index-trial.json"
"$binary" file "#upload-file" "$upload_file" --target-index "$protocol_index" --trial --state-dir "$state_dir/cdp-state" --json >"$indexed_file_trial_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .file.accepted == true and .file.file_set == false and .file.trial == true and .file.content_omitted == true and .actionability.actionable == true' "$indexed_file_trial_report" >/dev/null
indexed_file_report="$state_dir/file-target-index.json"
"$binary" file "#upload-file" "$upload_file" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$indexed_file_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "file_set" and .target.id == $id and .target_index == $index and .file.accepted == true and .file.file_set == true and .file.content_omitted == true' "$indexed_file_report" >/dev/null
indexed_chooser_wait_output="$state_dir/file-chooser-target-index-wait.json"
"$binary" wait file-chooser --target-index "$protocol_index" --mode single --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$indexed_chooser_wait_output" &
indexed_chooser_wait_pid=$!
sleep 0.2
"$binary" click "Upload file" --by label --strategy raw-input --target-index "$protocol_index" --force --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "clicked" and .target.id == $id and .target_index == $index and .click.strategy == "raw-input"' >/dev/null
wait "$indexed_chooser_wait_pid"
require_artifact "$indexed_chooser_wait_output"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .wait.kind == "file-chooser" and .wait.matched == true and .file_chooser.backend_node_id > 0' "$indexed_chooser_wait_output" >/dev/null
indexed_chooser_backend_node_id="$(jq -er '.file_chooser.backend_node_id | select(. > 0)' "$indexed_chooser_wait_output")"
indexed_chooser_trial_report="$state_dir/file-chooser-target-index-trial.json"
"$binary" file chooser "$indexed_chooser_backend_node_id" "$upload_file" --target-index "$protocol_index" --trial --state-dir "$state_dir/cdp-state" --json >"$indexed_chooser_trial_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .file_chooser.backend_node_id > 0 and .file_chooser.file_count == 1 and .file_chooser.files_set == false and .file_chooser.trial == true and .file_chooser.content_omitted == true' "$indexed_chooser_trial_report" >/dev/null
indexed_form_values_report="$state_dir/form-values-target-index.json"
"$binary" form values --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$indexed_form_values_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .form.count >= 1 and (.controls | length >= 1)' "$indexed_form_values_report" >/dev/null
indexed_form_get_report="$state_dir/form-get-target-index.json"
"$binary" form get "#agent-input" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$indexed_form_get_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .form.selector == "#agent-input" and .control.selector_hint == "input#agent-input"' "$indexed_form_get_report" >/dev/null
indexed_dialog_prompt_eval_report="$state_dir/dialog-prompt-eval.json"
indexed_dialog_prompt_wait_report="$state_dir/dialog-prompt-wait.json"
"$binary" wait dialog --target-index "$protocol_index" --type prompt --action accept --prompt-text yes --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$indexed_dialog_prompt_wait_report" &
indexed_dialog_prompt_wait_pid=$!
dialog_wait_pid="$indexed_dialog_prompt_wait_pid"
sleep 0.2
"$binary" eval 'window.setTimeout(() => window.prompt("Indexed prompt"), 500); true' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$indexed_dialog_prompt_eval_report"
jq -e '.ok == true and .result.value == true' "$indexed_dialog_prompt_eval_report" >/dev/null
wait "$indexed_dialog_prompt_wait_pid"
dialog_wait_pid=""
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .dialog.action == "accept" and .dialog.accepted == true and .dialog.prompt_text_supplied == true' "$indexed_dialog_prompt_wait_report" >/dev/null
indexed_dialog_confirm_eval_report="$state_dir/dialog-confirm-eval.json"
indexed_dialog_confirm_wait_report="$state_dir/dialog-confirm-wait.json"
"$binary" wait dialog --target-index "$protocol_index" --type confirm --action dismiss --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$indexed_dialog_confirm_wait_report" &
indexed_dialog_confirm_wait_pid=$!
dialog_wait_pid="$indexed_dialog_confirm_wait_pid"
sleep 0.2
"$binary" eval 'window.setTimeout(() => window.confirm("Indexed confirm"), 500); true' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$indexed_dialog_confirm_eval_report"
jq -e '.ok == true and .result.value == true' "$indexed_dialog_confirm_eval_report" >/dev/null
wait "$indexed_dialog_confirm_wait_pid"
dialog_wait_pid=""
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .dialog.action == "dismiss" and .dialog.accepted == false and .dialog.prompt_text_supplied == false' "$indexed_dialog_confirm_wait_report" >/dev/null
indexed_direct_dialog_prompt_report="$state_dir/dialog-direct-prompt.json"
"$binary" dialog accept --wait --target-index "$protocol_index" --type prompt --message "Indexed direct prompt" --prompt-text yes --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$indexed_direct_dialog_prompt_report" &
indexed_direct_dialog_prompt_pid=$!
dialog_wait_pid="$indexed_direct_dialog_prompt_pid"
sleep 0.2
"$binary" eval 'window.setTimeout(() => window.prompt("Indexed direct prompt"), 500); true' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$state_dir/dialog-direct-prompt-eval.json"
wait "$indexed_direct_dialog_prompt_pid"
dialog_wait_pid=""
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .wait.matched == true and .dialog.action == "accept" and .dialog.accepted == true and .dialog.handled == true and .dialog.prompt_text_supplied == true' "$indexed_direct_dialog_prompt_report" >/dev/null
indexed_direct_dialog_confirm_report="$state_dir/dialog-direct-confirm.json"
"$binary" dialog dismiss --wait --target-index "$protocol_index" --type confirm --message-contains "Indexed direct confirm" --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$indexed_direct_dialog_confirm_report" &
indexed_direct_dialog_confirm_pid=$!
dialog_wait_pid="$indexed_direct_dialog_confirm_pid"
sleep 0.2
"$binary" eval 'window.setTimeout(() => window.confirm("Indexed direct confirm"), 500); true' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$state_dir/dialog-direct-confirm-eval.json"
wait "$indexed_direct_dialog_confirm_pid"
dialog_wait_pid=""
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .wait.matched == true and .dialog.action == "dismiss" and .dialog.accepted == false and .dialog.handled == true and .dialog.prompt_text_supplied == false' "$indexed_direct_dialog_confirm_report" >/dev/null
# Enter activates the focused submit button through Chrome's default action.
"$binary" eval '(() => { const owner = document.createElement("button"); owner.id = "native-enter-owner"; owner.style.position = "fixed"; const dialog = document.createElement("dialog"); dialog.id = "native-enter-dialog"; dialog.innerHTML = "<form method=dialog><button id=native-enter-cancel value=cancel>Cancel</button></form>"; document.body.append(owner, dialog); owner.focus({preventScroll: true}); dialog.showModal(); })()' --target "$protocol_index_target_id" --state-dir "$state_dir/cdp-state" --json >/dev/null
"$binary" press Enter --selector "#native-enter-cancel" --wait-selector "#native-enter-dialog:not([open])" --target "$protocol_index_target_id" --state-dir "$state_dir/cdp-state" --json\
  | jq -e '.ok and .press.dispatched and .press.verified' >/dev/null
"$binary" eval '(() => { const dialog = document.querySelector("#native-enter-dialog"); const owner = document.querySelector("#native-enter-owner"); const state = [dialog.returnValue, document.activeElement === owner]; dialog.remove(); owner.remove(); return state; })()' --target "$protocol_index_target_id" --state-dir "$state_dir/cdp-state" --json\
  | jq -e '.result.value == ["cancel", true]' >/dev/null
emulation_index_report="$state_dir/emulation-target-index.json"
"$binary" emulate viewport --preset mobile --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.viewport.width == 390 and .emulation.viewport.height == 844' "$emulation_index_report" >/dev/null
"$binary" screenshot --width 390 --height 650 --dpr 3 --target "$protocol_index_target_id" --out "$state_dir/custom-viewport.png" --state-dir "$state_dir/cdp-state" --json >"$state_dir/custom-viewport.json"
jq -e '.ok == true and .screenshot.viewport.width == 390 and .screenshot.viewport.height == 650 and .screenshot.viewport.observed.inner_width == 390 and .screenshot.viewport.observed.inner_height == 650 and .screenshot.viewport.observed.device_pixel_ratio == 3 and .screenshot.raster == {width: 1170, height: 1950}' "$state_dir/custom-viewport.json" >/dev/null
python3 -c 'import struct, sys; data = open(sys.argv[1], "rb").read(24); assert data[12:16] == b"IHDR" and struct.unpack(">II", data[16:24]) == (1170, 1950)' "$state_dir/custom-viewport.png"
"$binary" emulate clear --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.cleared == true and (.emulation.cleared_overrides | index("viewport"))' "$emulation_index_report" >/dev/null
"$binary" emulate media --prefers-color-scheme dark --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.media_features[0].name == "prefers-color-scheme" and .emulation.media_features[0].value == "dark"' "$emulation_index_report" >/dev/null
"$binary" emulate color-scheme --scheme light --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.color_scheme.scheme == "light"' "$emulation_index_report" >/dev/null
"$binary" emulate user-agent --user-agent 'SyntheticCdpCliAgent/1.0' --platform Synthetic --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.user_agent == "SyntheticCdpCliAgent/1.0" and .emulation.platform == "Synthetic"' "$emulation_index_report" >/dev/null
"$binary" emulate geolocation --latitude 55 --longitude 12 --accuracy 50 --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.geolocation.latitude == 55 and .emulation.geolocation.longitude == 12 and .emulation.geolocation.accuracy == 50' "$emulation_index_report" >/dev/null
"$binary" emulate timezone --timezone-id UTC --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.timezone.timezone_id == "UTC" and (.emulation.timezone.verified == true or (.emulation.timezone.observed_timezone | type == "string"))' "$emulation_index_report" >/dev/null
"$binary" emulate locale --locale de-DE --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.locale.locale == "de-DE" and (.emulation.locale.verified == true or (.emulation.locale.observed_locale | type == "string"))' "$emulation_index_report" >/dev/null
"$binary" emulate cpu --rate 2 --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.cpu.rate == 2' "$emulation_index_report" >/dev/null
"$binary" emulate network --preset fast-3g --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.preset == "fast-3g" and .emulation.network.latency > 0' "$emulation_index_report" >/dev/null
"$binary" emulate clear --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$emulation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .emulation.cleared == true and (.emulation.cleared_overrides | index("network"))' "$emulation_index_report" >/dev/null
protocol_index_report="$state_dir/protocol-target-index.json"
"$binary" protocol exec Runtime.evaluate --target-index "$protocol_index" --params '{"expression":"document.title","returnByValue":true}' --state-dir "$state_dir/cdp-state" --json >"$protocol_index_report"
jq -e --arg id "$protocol_index_target_id" '.ok == true and .scope == "target" and .target.id == $id and (.session_id | type == "string" and length > 0) and .method == "Runtime.evaluate"' "$protocol_index_report" >/dev/null
core_observation_index_report="$state_dir/core-observation-target-index.json"
"$binary" snapshot --selector body --limit 1 --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$core_observation_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .snapshot.selector == "body" and (.items | length >= 1)' "$core_observation_index_report" >/dev/null
page_inspection_index_report="$state_dir/page-inspection-target-index.json"
"$binary" frames --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$page_inspection_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.frames | length >= 1)' "$page_inspection_index_report" >/dev/null
performance_memory_index_report="$state_dir/performance-memory-target-index.json"
"$binary" perf summary --target-index "$protocol_index" --duration 0s --state-dir "$state_dir/cdp-state" --json >"$performance_memory_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.metrics.count | type == "number")' "$performance_memory_index_report" >/dev/null
screenshot_index_report="$state_dir/screenshot-target-index.json"
screenshot_index_path="$state_dir/screenshot-target-index.png"
"$binary" screenshot --target-index "$protocol_index" --out "$screenshot_index_path" --state-dir "$state_dir/cdp-state" --json >"$screenshot_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" --arg path "$screenshot_index_path" '.ok == true and .target.id == $id and .target_index == $index and .screenshot.path == $path and .screenshot.bytes > 0' "$screenshot_index_report" >/dev/null
require_artifact "$screenshot_index_path"
console_index_report="$state_dir/console-target-index.json"
"$binary" console --target-index "$protocol_index" --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$console_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.console.count | type == "number")' "$console_index_report" >/dev/null
network_index_report="$state_dir/network-target-index.json"
"$binary" network --target-index "$protocol_index" --wait 0s --limit 1 --state-dir "$state_dir/cdp-state" --json >"$network_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and (.network.count | type == "number")' "$network_index_report" >/dev/null
wait_index_probe="$(date +%s%N)"
wait_index_report="$state_dir/wait-response-target-index.json"
"$binary" wait response --target-index "$protocol_index" --match-url "wait-index=$wait_index_probe" --method GET --status 200 --resource-type Fetch --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_index_report" &
wait_index_pid=$!
sleep 0.3
"$binary" eval "fetch('$app_url/api/ok?wait-index=$wait_index_probe').then(r => r.status)" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --await-promise --json \
  | jq -e '.ok == true and .result.value == 200' >/dev/null
wait "$wait_index_pid"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" --arg probe "wait-index=$wait_index_probe" '.ok == true and .target.id == $id and .target_index == $index and .wait.kind == "response" and .wait.matched == true and (.event.url | contains($probe)) and .event.cdp_method == "Network.responseReceived" and .event.status == 200' "$wait_index_report" >/dev/null
wait_condition_index_report="$state_dir/wait-eval-target-index.json"
"$binary" eval "window.__cdpWaitTargetIndexReady = true" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .result.value == true' >/dev/null
"$binary" wait eval 'window.__cdpWaitTargetIndexReady === true' --target-index "$protocol_index" --timeout 5s --state-dir "$state_dir/cdp-state" --json >"$wait_condition_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .wait.kind == "eval" and .wait.expression == "window.__cdpWaitTargetIndexReady === true" and .wait.matched == true and .wait.ready == true' "$wait_condition_index_report" >/dev/null
assertion_index_report="$state_dir/assertion-target-index.json"
"$binary" assert title "cdp-cli demo app" --mode exact --target-index "$protocol_index" --timeout 5s --poll 100ms --state-dir "$state_dir/cdp-state" --json >"$assertion_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .assertion.field == "title" and .assertion.passed == true' "$assertion_index_report" >/dev/null
input_index_report="$state_dir/input-target-index.json"
"$binary" fill "#agent-input" "indexed input" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$input_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "filled" and .target.id == $id and .target_index == $index and .fill.selector == "#agent-input" and .fill.filled == true and .actionability.actionable == true' "$input_index_report" >/dev/null
"$binary" assert value "#agent-input" "indexed input" --target-index "$protocol_index" --timeout 5s --poll 100ms --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .assertion.passed == true and .assertion.actual == "indexed input"' >/dev/null
control_selection_index_report="$state_dir/control-selection-target-index.json"
"$binary" focus "#agent-input" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$control_selection_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .focus.selector == "#agent-input" and .focus.focused == true' "$control_selection_index_report" >/dev/null
"$binary" clear "#agent-input" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$control_selection_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .clear.selector == "#agent-input" and .clear.cleared == true and .clear.value == ""' "$control_selection_index_report" >/dev/null
"$binary" fill "#agent-input" "indexed input" --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .target_index == $index and .fill.filled == true' >/dev/null
"$binary" eval 'document.querySelector("#subscribe").scrollIntoView({block:"center"})' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
"$binary" check "Subscribe to newsletter" --by label --trial --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .check.trial == true and .check.changed == false and .actionability.actionable == true' >/dev/null
"$binary" uncheck "Subscribe to newsletter" --by label --trial --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .uncheck.trial == true and .uncheck.changed == false and .actionability.actionable == true' >/dev/null
"$binary" select "Plan" pro --by label --trial --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .select.trial == true and .select.selected == false and .actionability.actionable == true' >/dev/null
"$binary" eval 'window.scrollTo(0, 0)' --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true' >/dev/null
pointer_scroll_index_report="$state_dir/pointer-scroll-target-index.json"
"$binary" hover "Click target" --by role --role button --trial --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json >"$pointer_scroll_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .hover.trial == true and .hover.hovered == false and .actionability.actionable == true' "$pointer_scroll_index_report" >/dev/null
"$binary" drag "Click target" 8 12 --by role --role button --trial --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .drag.trial == true and .drag.dragged == false and .drag.delta_x == 8 and .drag.delta_y == 12 and .actionability.actionable == true' >/dev/null
"$binary" scroll "scroll-target" --by test-id --trial --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .action == "trial" and .target.id == $id and .target_index == $index and .scroll.trial == true and .scroll.scrolled == false and .scroll.changed == false and .actionability.actionable == true' >/dev/null
event_tap_index_report="$state_dir/event-tap-target-index.json"
"$binary" events tap --target-index "$protocol_index" --enable page --match Page.loadEventFired --duration 1s --max-events 1 --state-dir "$state_dir/cdp-state" --json >"$event_tap_index_report"
jq -e --arg id "$protocol_index_target_id" --argjson index "$protocol_index" '.ok == true and .target.id == $id and .tap.target_index == $index and .tap.session_bound == true' "$event_tap_index_report" >/dev/null
"$binary" page close --target-index "$protocol_index" --state-dir "$state_dir/cdp-state" --json \
  | jq -e --arg id "$protocol_index_target_id" '.ok == true and .action == "closed" and .target.id == $id and .target_gone == true' >/dev/null

workflow_cleanup_baseline="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
workflow_cleanup_feeds_url="$app_url?workflow-cleanup-feeds=1"
set +e
workflow_cleanup_feeds_output="$("$binary" workflow feeds "$workflow_cleanup_feeds_url" --wait-load 0s --state-dir "$state_dir/cdp-state" --json)"
workflow_cleanup_feeds_code=$?
set -e
if [[ "$workflow_cleanup_feeds_code" -eq 0 ]]; then
  echo "workflow feeds unexpectedly succeeded for empty-feed cleanup fixture" >&2
  exit 1
fi
jq -e '.ok == false and .code == "feed_not_found"' <<<"$workflow_cleanup_feeds_output" >/dev/null
workflow_cleanup_after_feeds="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$workflow_cleanup_after_feeds" -eq "$workflow_cleanup_baseline"

workflow_cleanup_visible_url="$app_url?workflow-cleanup-visible=1"
set +e
workflow_cleanup_visible_output="$("$binary" workflow visible-posts "$workflow_cleanup_visible_url" --selector 'article[data-cdp-never]' --wait 0s --state-dir "$state_dir/cdp-state" --json)"
workflow_cleanup_visible_code=$?
set -e
if [[ "$workflow_cleanup_visible_code" -eq 0 ]]; then
  echo "workflow visible-posts unexpectedly succeeded for empty-selector cleanup fixture" >&2
  exit 1
fi
jq -e '.ok == false and .code == "no_visible_posts"' <<<"$workflow_cleanup_visible_output" >/dev/null
workflow_cleanup_after_visible="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$workflow_cleanup_after_visible" -eq "$workflow_cleanup_baseline"

workflow_cleanup_hn_url="$app_url?workflow-cleanup-hacker-news=1"
set +e
workflow_cleanup_hn_output="$("$binary" workflow hacker-news "$workflow_cleanup_hn_url" --wait 0s --state-dir "$state_dir/cdp-state" --json)"
workflow_cleanup_hn_code=$?
set -e
if [[ "$workflow_cleanup_hn_code" -eq 0 ]]; then
  echo "workflow hacker-news unexpectedly succeeded for empty-story cleanup fixture" >&2
  exit 1
fi
jq -e '.ok == false and .code == "no_visible_posts"' <<<"$workflow_cleanup_hn_output" >/dev/null
workflow_cleanup_after_hn="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$workflow_cleanup_after_hn" -eq "$workflow_cleanup_baseline"

workflow_cleanup_keep_open_url="$app_url?workflow-cleanup-keep-open=1"
set +e
workflow_cleanup_keep_open_output="$("$binary" workflow feeds "$workflow_cleanup_keep_open_url" --wait-load 0s --keep-open --state-dir "$state_dir/cdp-state" --json)"
workflow_cleanup_keep_open_code=$?
set -e
if [[ "$workflow_cleanup_keep_open_code" -eq 0 ]]; then
  echo "workflow feeds unexpectedly succeeded for keep-open cleanup fixture" >&2
  exit 1
fi
jq -e '.ok == false and .code == "feed_not_found"' <<<"$workflow_cleanup_keep_open_output" >/dev/null
workflow_cleanup_keep_open_target="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er --arg marker 'workflow-cleanup-keep-open' '.pages[] | select(.url | contains($marker)) | .id' | head -n 1)"
test -n "$workflow_cleanup_keep_open_target"
workflow_cleanup_keep_open_pages="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$workflow_cleanup_keep_open_pages" -eq $((workflow_cleanup_baseline + 1))
"$binary" page close --target "$workflow_cleanup_keep_open_target" --state-dir "$state_dir/cdp-state" --json \
  | jq -e '.ok == true and .action == "closed" and .target_gone == true' >/dev/null
workflow_cleanup_after_keep_open="$("$binary" pages --state-dir "$state_dir/cdp-state" --json | jq -er '.pages | length')"
test "$workflow_cleanup_after_keep_open" -eq "$workflow_cleanup_baseline"

context_cdp=("$binary" --state-dir "$state_dir/cdp-state" --json)
isolated_context=$("${context_cdp[@]}" protocol exec Target.createBrowserContext | jq -er '.result.browserContextId')
isolated_page=$("${context_cdp[@]}" open "$app_url" --browser-context "$isolated_context" | jq -er --arg context "$isolated_context" 'select(.ok and .page.browser_context_id == $context) | .page.id')
"${context_cdp[@]}" protocol exec Target.getTargetInfo --params "$(jq -nc --arg target "$isolated_page" '{targetId:$target}')" \
  | jq -e --arg context "$isolated_context" '.result.targetInfo.browserContextId == $context' >/dev/null
"${context_cdp[@]}" wait eval 'document.querySelector("main")?.dataset.ready === "true"' --target "$isolated_page" --timeout 10s >/dev/null
permission_state='navigator.permissions.query({name:"notifications"}).then(permission => permission.state)'
default_permission_before=$("${context_cdp[@]}" eval "$permission_state" --target "$collector_target_id" | jq -er '.result.value')
isolated_permission_before=$("${context_cdp[@]}" eval "$permission_state" --target "$isolated_page" | jq -er '.result.value')
"${context_cdp[@]}" permissions grant notifications --origin "$app_origin" --browser-context "$isolated_context" \
  | jq -e --arg context "$isolated_context" '.ok and (.permissions.browser_scoped | not) and .permissions.browser_context_id == $context and (.permissions.reset_command | contains($context))' >/dev/null
"${context_cdp[@]}" eval "$permission_state" --target "$isolated_page" | jq -e '.result.value == "granted"' >/dev/null
"${context_cdp[@]}" eval "$permission_state" --target "$collector_target_id" | jq -e --arg expected "$default_permission_before" '.result.value == $expected' >/dev/null
"${context_cdp[@]}" permissions reset --browser-context "$isolated_context" \
  | jq -e --arg context "$isolated_context" '.ok and .permissions.browser_context_id == $context' >/dev/null
"${context_cdp[@]}" eval "$permission_state" --target "$isolated_page" | jq -e --arg expected "$isolated_permission_before" '.result.value == $expected' >/dev/null
"${context_cdp[@]}" storage set localStorage isolatedContextProbe owned --target "$isolated_page" | jq -e '.ok' >/dev/null
"${context_cdp[@]}" eval 'localStorage.getItem("isolatedContextProbe") === null' --target "$collector_target_id" | jq -e '.result.value == true' >/dev/null
context_second_origin="${app_url/127.0.0.1/localhost}"
context_second_page=$("${context_cdp[@]}" open "$context_second_origin" --browser-context "$isolated_context" | jq -er '.page.id')
"${context_cdp[@]}" wait eval 'document.querySelector("main")?.dataset.ready === "true"' --target "$context_second_page" --timeout 10s >/dev/null
"${context_cdp[@]}" storage set localStorage contextSecondProbe second --target "$context_second_page" | jq -e '.ok' >/dev/null
"${context_cdp[@]}" protocol exec Page.navigate --target "$context_second_page" --params "$(jq -nc --arg url "${app_url/http:/https:}" '{url:$url}')" \
  | jq -e '.ok and (.result.errorText | startswith("net::ERR_"))' >/dev/null
"${context_cdp[@]}" page close --target "$context_second_page" | jq -e '.target_gone' >/dev/null
"${context_cdp[@]}" storage export --format playwright --browser-context "$isolated_context" --redact none --out "$state_dir/observed-origins.json" \
  | jq -e '.ok and .storage.origin_count == 2' >/dev/null
jq -e 'any(.origins[].localStorage[]; .name == "isolatedContextProbe" and .value == "owned") and any(.origins[].localStorage[]; .name == "contextSecondProbe" and .value == "second")' "$state_dir/observed-origins.json" >/dev/null
"${context_cdp[@]}" eval 'document.cookie = "context-probe=isolated"; true' --target "$isolated_page" | jq -e '.result.value == true' >/dev/null
"${context_cdp[@]}" eval 'document.cookie = "context-probe=default"; true' --target "$collector_target_id" | jq -e '.result.value == true' >/dev/null
"${context_cdp[@]}" eval 'new Promise((resolve, reject) => {
  const request = indexedDB.open("cdp-complex");
  request.onupgradeneeded = () => {
    const shared = {bytes: new Uint8Array([0, 255, 128]), bigint: 12345678901234567890n};
    const record = {left: shared, right: shared, pattern: /stored/gi, negativeZero: -0, missing: undefined};
    record.self = record;
    record.map = new Map([[shared, record]]);
    record.set = new Set([shared, record.map]);
    record.set.add(record.set);
    record.buffer = new Uint8Array([0, 255, 128]).buffer;
    request.result.createObjectStore("records").add(record, new Date("2025-01-01T00:00:00Z"));
  };
  request.onerror = () => reject(request.error);
  request.onsuccess = () => { request.result.close(); resolve(true); };
})' --target "$collector_target_id" | jq -e '.result.value == true' >/dev/null
complex_idb=(storage export --format playwright --indexeddb-database cdp-complex --redact none)
"${context_cdp[@]}" "${complex_idb[@]}" --target "$collector_target_id" --out "$state_dir/complex-idb.json" | jq -e '.ok' >/dev/null
jq -e '
  .origins[0].indexedDB[0].stores[0].records[0].valueEncoded.o
  | any(.[]; .k == "map" and (.v.m | type) == "array")
    and any(.[]; .k == "set" and (.v.s | type) == "array")
    and any(.[]; .k == "buffer" and .v.ab.b == "AP+A")
' "$state_dir/complex-idb.json" >/dev/null
"${context_cdp[@]}" storage indexeddb restore --playwright-database cdp-complex --from "$state_dir/complex-idb.json" --target "$isolated_page" --apply \
  | jq -e '.ok and .storage.applied == 1' >/dev/null
"${context_cdp[@]}" eval 'new Promise((resolve, reject) => {
  const request = indexedDB.open("cdp-complex");
  request.onerror = () => reject(request.error);
  request.onsuccess = () => {
    const db = request.result;
    const read = db.transaction("records").objectStore("records").get(new Date("2025-01-01T00:00:00Z"));
    read.onerror = () => reject(read.error);
    read.onsuccess = () => {
      db.close();
      const r = read.result;
      resolve(r === r?.self && r.left === r.right && r.left.bytes instanceof Uint8Array &&
        r.left.bytes[1] === 255 && r.left.bigint === 12345678901234567890n &&
        String(r.pattern) === "/stored/gi" && Object.is(r.negativeZero, -0) &&
        Object.hasOwn(r, "missing") && r.missing === undefined &&
        r.map instanceof Map && r.map.get(r.left) === r &&
        r.set instanceof Set && r.set.size === 3 && r.set.has(r.set) && r.set.has(r.map) && r.set.has(r.left) &&
        r.buffer instanceof ArrayBuffer && String(new Uint8Array(r.buffer)) === "0,255,128");
    };
  };
})' --target "$isolated_page" | jq -e '.result.value == true' >/dev/null
jq '.origins[0].indexedDB[0] |= (.name = "cdp-demo-restored" | .stores[0].records += [{keyEncoded: {n: 0}, valueEncoded: {b: false}}])' "$state_dir/playwright-idb.json" >"$state_dir/playwright-idb-import.json"
idb_import=(storage indexeddb restore --target "$isolated_page" --from "$state_dir/playwright-idb-import.json" --playwright-database cdp-demo-restored)
"${context_cdp[@]}" "${idb_import[@]}" | jq -e '.ok and .storage.dry_run and .storage.count > 1 and .storage.applied == 0' >/dev/null
jq '.origins[0].indexedDB[0].stores[0].records |= . + [.[0]]' "$state_dir/playwright-idb-import.json" >"$state_dir/playwright-idb-duplicate.json"
if "${context_cdp[@]}" "${idb_import[@]}" --from "$state_dir/playwright-idb-duplicate.json" --apply >"$state_dir/playwright-idb-rollback.json"; then
  echo "Playwright import accepted duplicate primary keys" >&2
  exit 1
fi
jq -e '.code == "playwright_indexeddb_aborted"' "$state_dir/playwright-idb-rollback.json" >/dev/null
"${context_cdp[@]}" storage indexeddb list --target "$isolated_page" \
  | jq -e 'all((.storage.databases // [])[]; .name != "cdp-demo-restored")' >/dev/null
"${context_cdp[@]}" "${idb_import[@]}" --apply | jq -e '.ok and .storage.applied == .storage.count' >/dev/null
"${context_cdp[@]}" storage indexeddb get cdp-demo-restored settings agent --target "$isolated_page" \
  | jq -e '.ok and .storage.found and .storage.value == null' >/dev/null
"${context_cdp[@]}" storage indexeddb get cdp-demo-restored settings 0 --key-json --target "$isolated_page" \
  | jq -e '.ok and .storage.found and .storage.value == false' >/dev/null
if "${context_cdp[@]}" "${idb_import[@]}" --apply >"$state_dir/playwright-idb-existing.json"; then
  echo "Playwright import accepted an existing IndexedDB database" >&2
  exit 1
fi
jq -e '.code == "playwright_indexeddb_exists"' "$state_dir/playwright-idb-existing.json" >/dev/null
"${context_cdp[@]}" eval '(async () => {
  const root = await navigator.storage.getDirectory();
  const dir = await root.getDirectoryHandle("nested", {create: true});
  const file = await (await dir.getFileHandle("binary", {create: true})).createWritable();
  await file.write(new Uint8Array([0, 255, 128, 42]));
  await file.close();
  await root.getDirectoryHandle("empty", {create: true});
})()' --target "$collector_target_id" | jq -e '.ok' >/dev/null
opfs_export=(storage export --format playwright --opfs --redact none)
"${context_cdp[@]}" "${opfs_export[@]}" --target "$collector_target_id" --out "$state_dir/playwright-opfs.json" | jq -e '.ok' >/dev/null
opfs_origin=$(jq -er '.origins[0].origin' "$state_dir/playwright-opfs.json")
opfs_import=(storage import --only opfs --playwright-origin "$opfs_origin" --target "$isolated_page" --from "$state_dir/playwright-opfs.json")
"${context_cdp[@]}" "${opfs_import[@]}" | jq -e '.ok and .dry_run and .opfs.count == 3 and .opfs.applied == 0' >/dev/null
"${context_cdp[@]}" "${opfs_import[@]}" --apply | jq -e '.ok and .opfs.applied == 3' >/dev/null
"${context_cdp[@]}" "${opfs_export[@]}" --target "$isolated_page" --out "$state_dir/playwright-opfs-restored.json" | jq -e '.ok' >/dev/null
jq -es '.[0].origins[0].opfs == .[1].origins[0].opfs and any(.[1].origins[0].opfs[]; .base64 == "AP+AKg==")' "$state_dir/playwright-opfs.json" "$state_dir/playwright-opfs-restored.json" >/dev/null
if "${context_cdp[@]}" "${opfs_import[@]}" --apply >"$state_dir/playwright-opfs-existing.json"; then
  echo "Playwright import accepted a nonempty OPFS destination" >&2
  exit 1
fi
jq -e '.code == "playwright_opfs_destination_not_empty"' "$state_dir/playwright-opfs-existing.json" >/dev/null
"${context_cdp[@]}" protocol exec Storage.setCookies --params "$(jq -nc --arg ctx "$isolated_context" --arg url "$app_url" '{
  browserContextId: $ctx,
  cookies: [false, true] | map({name: "partition-probe", value: "synthetic", url: $url, secure: true,
    partitionKey: {topLevelSite: "https://example.test", hasCrossSiteAncestor: .}})
}')" | jq -e '.ok' >/dev/null
"${context_cdp[@]}" storage export --format playwright --browser-context "$isolated_context" --origin "$app_url" --origin "$context_second_origin" --indexeddb --opfs --redact none --out "$state_dir/context-state.json" \
  | jq -e '.ok and .storage.origin_count == 2 and (has("snapshot") | not)' >/dev/null
jq -e '.origins | length == 2 and any(.[0].localStorage[]; .name == "isolatedContextProbe" and .value == "owned") and any(.[1].localStorage[]; .name == "contextSecondProbe" and .value == "second")' "$state_dir/context-state.json" >/dev/null
jq -e '.origins[0] | any(.indexedDB[]; .name == "cdp-complex") and any(.opfs[]; .path == "nested/binary" and .base64 == "AP+AKg==")' "$state_dir/context-state.json" >/dev/null
jq -e '[.cookies[] | select(.name == "context-probe") | .value] == ["isolated"]' "$state_dir/context-state.json" >/dev/null
jq -e '[.cookies[] | select(.name == "partition-probe" and .partitionKey == "https://example.test") | ._crHasCrossSiteAncestor] | sort == [false, true]' "$state_dir/context-state.json" >/dev/null
"${context_cdp[@]}" targets --type page --limit 0 | jq -e --arg context "$isolated_context" --arg page "$isolated_page" '[.targets[] | select(.browser_context_id == $context) | .id] == [$page]' >/dev/null
restored_context=$("${context_cdp[@]}" storage import --new-context --from "$state_dir/context-state.json" --apply | jq -er '.browser_context_id')
"${context_cdp[@]}" targets --type page --limit 0 | jq -e --arg context "$restored_context" '[.targets[] | select(.browser_context_id == $context)] == []' >/dev/null
"${context_cdp[@]}" storage export --format playwright --browser-context "$restored_context" --origin "$app_url" --origin "$context_second_origin" --indexeddb --opfs --redact none --out "$state_dir/restored-state.json" >/dev/null
diff -u <(jq -S . "$state_dir/context-state.json") <(jq -S . "$state_dir/restored-state.json")
"${context_cdp[@]}" protocol exec Target.disposeBrowserContext --params "$(jq -nc --arg id "$restored_context" '{browserContextId:$id}')" | jq -e '.ok' >/dev/null
# Chromium omits default ports from committed origins and request URLs.
"${context_cdp[@]}" storage export --format playwright --browser-context "$isolated_context" --origin https://storage.invalid:443 --origin https://storage.invalid --redact none --out "$state_dir/default-port-state.json" \
  | jq -e '.ok and .storage.origin_count == 1' >/dev/null
jq -e '[.origins[].origin] == ["https://storage.invalid"]' "$state_dir/default-port-state.json" >/dev/null
"${context_cdp[@]}" storage export --format playwright --browser-context "$isolated_context" --redact none --out "$state_dir/observed-origins-after-read.json" \
  | jq -e '.ok and .storage.origin_count == 2' >/dev/null
context_list_before=$("${context_cdp[@]}" protocol exec Target.getBrowserContexts | jq -c '.result.browserContextIds | sort')
jq '.origins[1].indexedDB = [{"name":"invalid","version":1,"stores":[{"name":"data","indexes":[],"records":[{}]}]}]' "$state_dir/context-state.json" >"$state_dir/invalid-context-state.json"
if "${context_cdp[@]}" storage import --new-context --from "$state_dir/invalid-context-state.json" --apply >"$state_dir/invalid-context-result.json"; then
  exit 1
fi
jq -e '.ok == false and (has("browser_context_id") | not)' "$state_dir/invalid-context-result.json" >/dev/null
context_list_after=$("${context_cdp[@]}" protocol exec Target.getBrowserContexts | jq -c '.result.browserContextIds | sort')
test "$context_list_before" = "$context_list_after"
"${context_cdp[@]}" protocol exec Target.disposeBrowserContext --params "$(jq -nc --arg context "$isolated_context" '{browserContextId:$context}')" | jq -e '.ok' >/dev/null
"${context_cdp[@]}" pages | jq -e --arg target "$isolated_page" --arg default "$collector_target_id" 'all(.pages[]; .id != $target) and any(.pages[]; .id == $default)' >/dev/null

if [[ -n "${CDP_E2E_REAL_BUNDLE_URL:-}" ]]; then
  real_bundle_dir="$state_dir/real-bundle"
  real_bundle_path="$real_bundle_dir/debug-bundle.bundle.json"
  mkdir -p "$real_bundle_dir"
  "$binary" workflow debug-bundle --state-dir "$state_dir/cdp-state" --url "${CDP_E2E_REAL_BUNDLE_URL}" --since 2s --out-dir "$real_bundle_dir" --json \
    | jq -e --arg path "$real_bundle_path" '.ok == true and .artifact.path == $path and .workflow.name == "debug-bundle"' >/dev/null
  require_artifact "$real_bundle_path"
fi

python3 scripts/e2e_http_auth.py "$binary"
printf 'demo e2e passed: %s\n' "$app_url"
