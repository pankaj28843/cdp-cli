# cdp-cli Agent Guide

cdp is an agent-oriented Chrome DevTools Protocol CLI. It keeps browser
ownership, target discovery, connection state, and cleanup behind a local
daemon so commands stay small, inspectable, and safe to compose.

This guide is bundled with the installed binary. Use cdp guide --path when a
tool should read it as a file, or cdp guide --json when a structured result is
more convenient.

## First contact

Start with the command contract and runtime health:

    cdp --help
    cdp describe --json
    cdp doctor --json
    cdp browser mode get --json
    cdp --browser-mode headless daemon status --json

Use --browser-mode headed for an existing user-approved Chrome session and
--browser-mode headless for the managed unattended runtime. Browser-facing
commands go through the daemon; do not open a separate page WebSocket or ask a
human to approve a headed prompt during an unattended run.

For a new managed headless launch, `daemon keepalive` accepts a bounded
source-compatible profile through `--fingerprint-profile <path>` (or private
config key `browser.headless.fingerprint_profile`). It applies only user agent,
window size, language, and the child Chrome timezone; platform/vendor are
compatibility-only and no JavaScript navigator surface is rewritten. A healthy
running browser is reused unchanged, so stop it explicitly before changing the
launch profile. Public JSON reports only whether the profile was applied and
the effective field names, never its path or values.
If the owned Chrome launcher exits before CDP readiness, startup fails
immediately with its exit code and a small escaped stderr prefix instead of
waiting out the readiness timeout; retries remain bounded.

## Recover a ChatGPT ask in the headed browser

Use the same signed-in headed browser, connection, and state directory as the
ask. Keep the original receipt and any page lists or extracts in an owner-only
directory outside the repository. Set `umask 077` before saving them. Resume
inspection on the exact target using the full ID from the journal or receipt.

    cdp workflow agent chatgpt job-status RUN_ID --json
    cdp --browser-mode headed pages --url-contains https://chatgpt.com/ --limit 0 --json

If target acquisition failed at `planned` with `not_submitted`, `retry_safe`
is true, and the receipt and journal show no target or Send, check that the
existing headed connection is reachable. With no earlier unresolved attempt,
one authorized request can begin in a new owned tab:

    cdp --browser-mode headed open https://chatgpt.com/ --created-by chatgpt-recovery --run-id MANUAL_RUN_ID --json

Save `.page.id` and use it for all following operations. Observe the live
composer and the signed-in `Chat` surface before using input. Require an empty
composer with no turns or attachments. Preserve a restored or unknown draft.
Select the requested model, thinking setting, and tool using the visible
controls. Check the exact prompt and each attachment after preparation and
before one authorized Send. `cdp eval --target` can check DOM state, and
`cdp click --target FULL_TARGET_ID --trial SELECTOR` can check a control before
dispatch. Keep any private prompt input or readback out of shared logs.

For `chatgpt_attachment_observation_incomplete` or an uncertain preparation or
Send, keep the journaled tab open. A count of zero workflow Send inputs leaves
the upload or draft state unresolved. Read the exact tab without editing the
composer, reattaching files, clicking Retry, or sending again. Compare the
rendered user turn with the original request privately. Wait on the known
conversation or observe whether image pixels are ready even if the workflow
is still waiting. If several turns are visible, compare the full prompt in its
user bubble with the original and use only the image in that same virtualized
turn. This probe reports only a count of decoded image previews:

    cdp --browser-mode headed eval '[...document.querySelectorAll("[data-response-body] [data-image-preview-tile][data-web-image-tile] button[data-testid=generated-image-preview] img")].filter(i=>i.complete&&i.naturalWidth>0&&i.naturalHeight>0&&i.alt.startsWith("Generated image")).length' --target FULL_TARGET_ID --jq '.result.value'

Once the exact conversation, matching user turn and terminal generated image
are established, use the original-image export. An image-only result can carry
empty text. `ok: true` with `state: incomplete` after acknowledgement preserves
the existing conversation for recovery. It does not certify a completed image.
The ask samples its already open tab at the configured observation interval.
Ordinary provider-read pacing leaves these passive samples available to each
job, and an active provider cooldown still stops observation. A deferred direct
read can still be recovered through the headed viewer once the exact image is
terminal. The viewer export requires one user turn, one assistant turn and one
terminal generated image.

    cdp --browser-mode headed workflow agent chatgpt conversations download-attachments CONVERSATION_ID --native-image --output-dir "$PRIVATE_DIR/original" --json >"$PRIVATE_DIR/image.json"

Verify the successful item, manifest, image dimensions and file SHA-256. If
the viewer workflow cannot run, use the image viewer's Download control on
the exact owned conversation and verify the original file privately. A screenshot
or rendition URL cannot establish original-file recovery. A manual viewer
download alone cannot serve as a native export receipt for reconciliation.

After verifying the requested answer and original, confirm the owner authorized
closure and that the full target ID and conversation still match. Close only
that target and confirm `target_gone`. For a completed workflow ask with a
native export receipt, reconcile the original ask, image, and close receipts:

    cdp --browser-mode headed page close --target FULL_TARGET_ID --wait-gone --json >"$PRIVATE_DIR/close.json"
    cdp --browser-mode headed workflow agent chatgpt reconcile-cleanup --receipt "$PRIVATE_DIR/ask.json" --image-receipt "$PRIVATE_DIR/image.json" --close-receipt "$PRIVATE_DIR/close.json" --out "$PRIVATE_DIR/reconciled.json" --json

## Sense, act, verify

Sense the page before acting, choose the narrowest command, then sense again to
prove the result. A successful command return is not proof that the page
changed.

    cdp pages --json
    cdp locator find Save --by text --json
    cdp click Save --strategy auto --wait-text Saved --json
    cdp snapshot --selector body --limit 50 --json

Prefer stable semantic locators and exact target IDs, unique ID prefixes, or
URL/title filters. Pass exactly one selector mode; it must identify exactly one
target. `cdp pages --json` publishes the full `id` plus a copy-ready uppercase
eight-character `short_id`; target prefixes are case-insensitive. Page rows also
publish the 1-based `index` accepted by `--target-index`. That page-only order
is ascending full target ID, so Chrome response permutations do not remap an
unchanged page set, and pages JSON reports `index_order` as
`target_id_ascending`. Opening or closing a page can still renumber the set;
prefer an exact/short ID or unique URL/title selector for durable follow-up.
Ambiguous and not-found selector errors expose
bounded full and short candidate/available IDs plus page indexes under `.data`,
so an exact retry remains possible when short IDs collide; they never include
page URLs or titles. Plain target errors render that same bounded evidence as
index/short/full-ID recovery rows without changing JSON messages. Plain
`cdp pages` rows show index, short ID, full ID, URL,
and quoted title for direct copy/paste. Plain `cdp targets` also includes each
target's type and URL; raw protocol ID/URL/title/type filters combine and must
leave one match. Use
--target-index only when page-only ordering is the intended contract. For a
visible split control whose center point is not the hit target, explicit
--strategy dom may use measured related pointer-event pseudo-element evidence;
an unrelated overlay remains blocked, including with --force. auto and
raw-input keep their trusted-input requirements.

The same explicit 1-based page selector works across direct lifecycle commands:
`page select`, `page reload`, `page back`, `page forward`, `page activate`, and
`page close`. It is mutually exclusive with each command's ID, URL, title, or
positional selector, and invalid or out-of-range values fail before mutation:

    cdp page select --target-index 2 --json
    cdp page reload --target-index 2 --json
    cdp page activate --target-index 2 --json

Top-level `open` uses the same selector when navigating an existing page. Use
`--new-tab=false` for strict indexed navigation, or combine the index with
`--reuse` to reuse that exact page. An indexed `open` never silently falls
back to another page or creates a new tab when the explicit page is missing:

    cdp open https://example.com --background --created-by example-task --json
    cdp pages --created-by example-task --limit 0 --json
    printf 'document.title' | cdp eval --stdin --isolated --target <id> --json
    cdp open https://example.com --new-tab=false --target-index 2 --json
    cdp open https://example.com --reuse --target-index 2 --budget-summary --json

Ordinary screenshots use the same page-only selector. The selected target is
reported as `.target` and `.target_index`, while image bytes remain a local
artifact path. With `--navigate`, an indexed screenshot navigates that existing
page; without a target selector, the historical `--navigate` behavior still
creates a new tab:

    cdp screenshot --target-index 2 --out tmp/page.png --json
    cdp screenshot --target-index 2 --navigate 'https://example.com' --wait 2s --out tmp/page.png --json

`screenshot render` creates a workflow-owned page for a local HTML artifact.
It settles exact-target cleanup before releasing the attached session and adds
metadata-only `.cleanup` evidence to JSON. A cleanup failure is typed and
retains the primary render or artifact error under `.data.primary_error`:

    cdp screenshot render ./diagram.html --out tmp/diagram.png --wait-for 'window.__rendered' --json

Page-bound storage commands use the same mutually exclusive, 1-based page
selector. This includes Web Storage, cookies, IndexedDB, Cache Storage, and
Service Workers; workers do not consume page indexes. Cookie `--url` is the
cookie scope and may be combined with `--target-index`, while `--target`,
`--url-contains`, and `--title-contains` cannot be combined with it:

    cdp storage list --target-index 2 --include localStorage,sessionStorage --json
    cdp storage cookies list --target-index 2 --url 'https://example.com' --json
    cdp storage indexeddb dump app settings --target-index 2 --page-size 100 --json
    cdp storage cache list --target-index 2 --cache app-cache --json
    cdp storage cache list --target-index 2 --bucket app-data --json
    cdp storage service-workers list --target-index 2 --json

Cache commands accept `--bucket` to select an existing named bucket on the
page. Use `storage list --include buckets` to find names. With a bucket
selected, `storage cache clear --all` clears only that bucket’s caches.
To capture a named bucket cache, pass `--cache-bucket NAME` with
`--cache-name NAME --redact none` to snapshot or export. Restore and import
use the bucket recorded in the snapshot. The bucket must already exist on
the destination origin.

IndexedDB record commands accept `--bucket NAME`. Use `--indexeddb-bucket NAME`
with `--indexeddb-database` and `--indexeddb-store` to capture a named bucket
store in a native snapshot. Restore uses the bucket recorded in the dump and
requires that the bucket, database, and store exist.

Use `storage indexeddb dump --structured` or `storage snapshot
--indexeddb-structured` for supported structured values such as dates, BigInt,
binary data, maps, sets, sparse arrays, cyclic objects, Blobs, and Files.
Check `structured_lossless` before restoring. The dump omits fields it cannot
encode, including fields that would exceed the 8 MiB total Blob and File byte
budget per dump. Restore rejects incomplete encodings.

The existing-page workflows use that same page-only selector:

    cdp workflow action-capture --target-index 2 --action press:Enter --selector 'input[name=q]' --json
    cdp workflow console-errors --target-index 2 --wait 2s --json
    cdp workflow network-failures --target-index 2 --wait 2s --json
    cdp workflow submit-search 'Search' 'agentic engineering' --submit none --target-index 2 --json

Workers do not consume indexes. Each workflow rejects an index combined with
an explicit target, URL filter, or title filter before attaching, and reports
the selected index as `target_index` in JSON.

Indexed storage reports add `.target_index` without copying storage values into
selector evidence. Snapshot artifacts retain their existing redaction controls;
IndexedDB dump artifacts retain their local-record warning. `storage diff` only
compares two artifact paths and intentionally has no browser target selector.

Browser-backed `stop-state classify` uses the same page-only 1-based selector:

    cdp stop-state classify --target-index 2 --json

Supplying `--text`, `--title`, or `--url` keeps classification browser-free;
an explicit `--target-index` is rejected for those offline inputs rather than
being ignored. Indexed page classification reports `.target` and
`.target_index` while retaining the existing bounded stop-state summary.

Wait on an observable condition rather than a fixed sleep:

    cdp wait selector main --timeout 10s --json
    cdp wait text Ready --timeout 10s --json
    cdp wait load-state domcontentloaded --json

For a longer observation session, start one daemon-backed event stream and
redirect its JSONL output to an owner-local file. Then use the browser-free
event waiter; it reads history from a byte offset and also wakes when a
complete record is appended. The returned offset is the cursor for the next
wait, so an event is not matched twice:

    cdp events stream --target-index 1 --match Page.loadEventFired,Network.loadingFailed --json > tmp/events.jsonl &
    cdp events wait --file tmp/events.jsonl --method Page.loadEventFired --timeout 20s --json
    cdp events wait --file tmp/events.jsonl --from-offset 123 --method Network.loadingFailed --contains /api/ --print-offset --json
    cdp events interactions --target-index 1 --match click,scroll --duration 30s --max-events 50 --json > tmp/interactions.jsonl
    cdp events tap --target-index 1 --match Page.loadEventFired,Network.loadingFailed --duration 10s --max-events 50 --json

Persistent interaction observers use the same daemon-registration check and
read-only 15-second, two-strike exact-session heartbeat as event streams. A
definitive runtime replacement or repeated session failure emits a stopped
record with metadata-only liveness evidence instead of polling indefinitely.

The stream and tap collectors keep the historical defaults of Page, Network,
Runtime, and Log. Their --enable flag also accepts other target-scoped CDP
domains using protocol spelling, for example DOM or Performance:

Both collectors accept the same mutually exclusive, 1-based page
`--target-index` selector. The bounded tap reports the selected value in
`.tap.target_index`; omit it to keep using target ID, URL, or title selectors.

    cdp events stream --enable DOM,Performance --match DOM.documentUpdated,Performance.metrics --json
    printf '+DOM.documentUpdated\n' | cdp events stream --enable page --json

Each generic domain is enabled as Domain.enable on the exact attached target
session. Browser-scoped domains, invalid identifiers, and domains that do not
expose an enable method fail explicitly; they are never reported as active.
Use cdp protocol domains --json and cdp protocol describe Domain.event --json
to confirm the live browser surface before relying on a less common domain.

Use repeated `--method` flags for any-of method matching and repeated `--contains`
flags for all-of line matching. cdp events wait accepts cdp-cli stream records
and raw CDP event records, ignores incomplete final lines until their newline,
and never opens a browser connection. It is a bounded blocking wait, not a
harness-level Monitor interrupt; subscribe to failure events as well as the
success event you expect.

For the interaction causes ordinary CDP events miss, use the source-inspired
binding bridge:

    cdp events interactions --target <target-id> --match click --max-events 1 --json

The observer attaches through the daemon, registers a unique `Runtime` binding,
installs a guarded listener for the current document and future documents, and
emits `ready`, `interaction`, and `stopped` JSONL records. Supported kinds are
`click`, `scroll`, `selectionchange`, and `keydown`; `--match` filters them.
The result is intentionally sanitized: it includes only event kind and safe
metadata such as coordinates, modifiers, scroll position, selection state, and
coarse target metadata. It never returns selection text, key values, input
values, HTML, cookies, screenshots, or raw page-controlled binding payloads.
Use `--duration`, `--max-events`, or the global `--timeout` to bound it. The
observer removes current listeners, the future-document script, and the
binding before detaching.

## JSON and errors

Use --json for automation and --jq for a narrow projection. Inspect the schema
before writing durable orchestration:

    cdp schema click --json
    cdp click Submit --json | jq '{ok,action,click,actionability}'

Errors have stable codes, classes, messages, and remediation commands. Read
the exact failed check and state before retrying. Plain errors append up to ten
terminal-safe `Next steps:` from the same effective remediation policy; JSON
and JQ retain the structured `remediation_commands` array. Preserve page
artifacts as paths; do not put screenshots, page text, cookies, headers,
tokens, or traces into shared logs or committed fixtures.

Plain target-selection errors list at most ten safe target IDs and append a
count-only `... N more targets omitted` row when the compatible set was larger.
Use the following discovery next step to inspect the complete current list.

## Observation and raw CDP

Use cdp events stream for bounded JSONL observation with isolated event
subscriptions. Use cdp protocol search, cdp protocol examples, and cdp
protocol exec when a focused CDP escape hatch is more appropriate than a
high-level wrapper. The daemon remains the browser boundary for both paths.
Add `--validate` to reject unknown methods, browser/target scope mismatches,
missing required parameters, and unknown parameters against the selected
protocol before attachment or execution. Protocol discovery follows the live
browser by default; add `--official` for browser-free online discovery from the
official browser+JavaScript tip-of-tree schema. `protocol exec --validate
--official` uses that schema for validation, while execution still requires the
daemon. Plain `protocol describe` includes an actionable typed parameter and
return signature. Omit `--validate` for intentionally permissive raw CDP.

`protocol describe` and `protocol compat` report `runtime_verified: false`.
In compatibility output, `available` means the path exists in the selected schema.
To check the running Chrome PWA handler, execute the read-only
`PWA.getOsAppState` with the exact manifest ID in browser scope.

```sh
cdp --browser-mode headed protocol exec PWA.getOsAppState \
  --params '{"manifestId":"https://example.com/"}' --json
```

Protocol code `-32601` means the handler is unavailable in that scope. In
headed Chrome, an operator can use **Install page as app** on the owned page
for an eligible site, then launch the matching app through `chrome://apps`.
Confirm its exact manifest ID in `chrome://web-app-internals`. Run the following
command for the exact launched target and confirm `.result.value == true`.

```sh
cdp --browser-mode headed eval 'matchMedia("(display-mode: standalone)").matches' \
  --target '<launched-app-target-id>' --json
```

See [Chromium Web Apps](https://chromium.googlesource.com/chromium/src/+/main/docs/webapps/)
for Chrome's native entry points.

The source-compatible discovery spelling is also available: `cdp help` lists
domains, `cdp help Page` lists Page commands and events, and `cdp help
Page.navigate` prints a typed parameter/return signature. Add `--official` for
browser-free online discovery; use the global `--connection <name>` to select
a named cdp connection. Argument-free plain help falls back to normal command
help when no daemon schema is available.
For target-scoped raw execution, `--target-index N` selects the 1-based page
target order used by `cdp pages`; it is mutually exclusive with
`--target`, `--url-contains`, `--title-contains`, and
`--target-type`. Omit it to preserve browser-scoped execution, or use the
other selectors when a non-page target is intended:

    cdp protocol exec Runtime.evaluate --target-index 2 --params '{"expression":"document.title","returnByValue":true}' --json

For compatibility with the source chrome-agent one-shot syntax, protocol exec
also accepts one optional positional JSON object after the method. The
--params flag remains canonical; do not supply both forms. Both forms pass the
same valid-JSON/object-shape checks before any browser or target setup:

    cdp protocol exec Runtime.evaluate '{"expression":"document.title","returnByValue":true}' --target-index 2 --json

The source-compatible root shorthand is also available. It routes
`cdp Domain.method [JSON_PARAMS]` through the same daemon-backed protocol exec
path, so target selectors and validation flags remain available:

    cdp Runtime.evaluate '{"expression":"document.title","returnByValue":true}' --target-index 2 --json

The raw one-shot selector spellings `--target-id` and `--url` are source-
compatible aliases for `--target` and `--url-contains`; use only one spelling
from each pair. `--target-index` remains explicit and is not inferred from a
numeric `protocol exec --target` value.

The root bare one-shot form follows the source selector rule for short numeric
values: `cdp --target 2 Runtime.evaluate ...` selects page index 2, while
`--target-id 2` forces ID-prefix matching. Direct `protocol exec --target`
keeps its established ID/prefix meaning.

The source-compatible `--target-id` and `--url` aliases also apply to the
daemon-backed persistent attach equivalents `events stream` and `events
interactions`, and to `page close` (the target-aware stop equivalent). Use
only one spelling from each pair. On those three commands only, a short
all-digit bare `--target N` follows the source rule and selects the 1-based
page index; use `--target-id N` when the numeric value is an ID prefix. `page
close` keeps its existing settled close behavior and the event commands keep
exact-session filtering.

`cdp page close --target-index N` uses the same page-only order for a bounded
disposable-tab close. It is mutually exclusive with `--target`,
`--url-contains`, and `--title-contains` on the close command:

    cdp page close --target-index 2 --wait-gone --json

The same explicit page selector is available on the core observation commands
`eval`, `observe`, `text`, `html`, and `snapshot`. A successful indexed result
includes `target_index` and the resolved `target`; the index remains 1-based
and worker targets are excluded just as they are from `cdp pages`:

    cdp eval 'document.title' --target-index 2 --json
    cdp observe --target-index 2 --json
    cdp text body --target-index 2 --json
    cdp html body --target-index 2 --json
    cdp snapshot --selector body --target-index 2 --json

Each command rejects `--target-index` together with `--target`,
`--url-contains`, or `--title-contains`; zero, negative, and out-of-range
indexes fail before page attachment.

The same explicit page selector is available on the read-only inspection
commands `frames`, `locator find`, `dom query`, `css inspect`, `layout
overflow`, and `a11y tree`, `a11y find`, `a11y node`, and `a11y snapshot`.
Successful indexed reports include `target_index` beside the resolved target;
the same invalid, conflicting, and out-of-range checks happen before
inspection:

    cdp frames --target-index 2 --json
    cdp locator find Save --target-index 2 --json
    cdp dom query button --target-index 2 --json
    cdp css inspect main --target-index 2 --json
    cdp layout overflow --target-index 2 --json
    cdp a11y tree --target-index 2 --json
    cdp a11y snapshot --target-index 2 --json

Performance and memory diagnostics use the same page-only selector:
`perf summary`, `memory counters`, and `memory heap-snapshot`. The heap
snapshot command keeps its existing local artifact-only output contract:

    cdp perf summary --target-index 2 --duration 5s --json
    cdp memory counters --target-index 2 --json
    cdp memory heap-snapshot --target-index 2 --out tmp/page.heapsnapshot --json

Bounded console and network observers use the same page-only selector:
`console`, `network`, `network capture`, and `network websocket`. Successful
indexed reports include `target_index` beside the resolved target. Network
artifacts retain their existing local-output and redaction rules; selecting a
target by index does not broaden what is captured or persisted:

    cdp console --target-index 2 --wait 2s --json
    cdp network --target-index 2 --wait 2s --json
    cdp network capture --target-index 2 --redact safe --wait 20s --json
    cdp network websocket --target-index 2 --redact safe --wait 20s --json

These observers reject zero, negative, out-of-range, and selector-conflicting
indexes before page attachment, and the index follows the page-only order
shown by `cdp pages`, excluding workers and other non-page targets.

The bounded network controls use the same page-only selector. `network block`
clears its URL rules and disables Network on exit; `network mock` releases every
paused request before disabling Fetch, including fail-open cleanup after an
action error. An indexed control reports `.target_index` but does not create,
close, or persist a page, and rule summaries never include mock bodies or
header values:

    cdp network block --target-index 2 --pattern '*://*/analytics/*' --duration 10s --json
    cdp network mock --target-index 2 --rule '{"url_pattern":"*://*/api/config","status":200,"body":"{\"enabled\":true}","max_matches":1}' --duration 10s --json

These controls reject zero, negative, out-of-range, and selector-conflicting
indexes before Network/Fetch interception is enabled. Workers do not consume
indexes; use `--target`, `--url-contains`, or `--title-contains` when an
explicit non-index selector is more appropriate.

Event-oriented waits use the same page-only selector for `request`, `response`,
`network-idle`, `dialog`, `file-chooser`, `popup`, and `download`. Indexed
success reports include `target_index` beside the resolved target:

    cdp wait response --target-index 2 --match-url /api --status 200 --json
    cdp wait dialog --target-index 2 --type confirm --action dismiss --json

For popup and download waits, the index selects the opener or triggering page;
Target and Browser events remain browser-scoped, so keep the existing URL,
title, filename, or state criteria when more than one page may produce an event.
Zero, negative, out-of-range, and selector-conflicting values fail before
attachment or event waiting.

Page-condition waits (`text`, `selector`, `url`, `locator`, `eval`, and
`load-state`) accept the same page-only selector. Indexed success reports
include `target_index` beside the resolved target, while eval keeps its
existing retry, stop-state, and attempt-artifact behavior:

    cdp wait text Ready --target-index 2 --json
    cdp wait eval 'window.__rendered === true' --target-index 2 --json
    cdp wait load-state load --target-index 2 --json

The index is validated before attachment and follows the page order shown by
`cdp pages`; zero, negative, out-of-range, and selector-conflicting values
remain typed usage or target-selection errors.

The full assertion family accepts the same page-only selector: `assert value`,
`text`, `url`, `title`, `count`, `attribute`, `class`, `focused`, `css`,
`role`, `name`, `aria-snapshot`, `attached`, `detached`, `visible`, `hidden`,
`in-viewport`, `enabled`, `disabled`, `editable`, `readonly`, `checked`,
`unchecked`, and `indeterminate`. An indexed report includes `target_index`
beside the selected page target and retains the assertion's locator, polling,
retry, and bounded failure diagnostics:

    cdp assert text Ready --target-index 2 --timeout 5s --json
    cdp assert checked 'Subscribe to newsletter' --by label --target-index 2 --json

The assertion index is mutually exclusive with `--target`, `--url-contains`,
and `--title-contains`; invalid and out-of-range values fail before page
attachment.

The text and keyboard actions `fill`, `type`, `insert-text`, and `press` also
accept the same mutually exclusive page-only selector. The selected page is
resolved before actionability checks or input dispatch, and indexed success or
bounded actionability failure data includes `target_index`:

    cdp fill <ref> Aarhus --snapshot-ref --target <target-id> --json
    cdp fill 'Search' Aarhus --by label --target-index 2 --json
    cdp type 'Search' Aarhus --by label --target-index 2 --json
    cdp insert-text '[contenteditable=true]' hello --target-index 2 --json
    cdp press Enter --selector 'input[name=q]' --target-index 2 --json

These commands retain their existing locator, trusted-input, mutation, wait,
and cleanup behavior. Zero, negative, out-of-range, and selector-conflicting
indexes fail before page attachment; worker targets do not change the page
order.

Control-state and selection actions `focus`, `clear`, `check`, `uncheck`, and
`select` use the same mutually exclusive, page-only `--target-index`. Indexed
reports include `target_index` while preserving the commands' existing
mutation, locator, actionability, trial, auto-scroll, verification, and cleanup
contracts:

    cdp focus 'input[name=email]' --target-index 2 --json
    cdp clear 'input[name=email]' --target-index 2 --json
    cdp check 'Subscribe to newsletter' --by label --target-index 2 --json
    cdp uncheck 'Subscribe to newsletter' --by label --target-index 2 --json
    cdp select Plan pro --by label --target-index 2 --json

Zero, negative, out-of-range, and selector-conflicting indexes fail before page
attachment or form-control mutation; worker targets do not change page order.

Local file actions use the same page-only selector. `file` resolves an
`input[type=file]` and assigns a local path; detached `file chooser` accepts
either `--target` or `--target-index` to identify the page that emitted the
target-scoped backend node. Indexed success and bounded failure reports include
`target_index`, while path/basename/count metadata is retained and file
contents remain omitted:

    cdp file 'Upload file' tmp/upload.txt --by label --target-index 2 --json
    cdp file chooser 247 tmp/first.epub tmp/second.epub --target-index 2 --json

On `file`, the index is mutually exclusive with `--target`, `--url-contains`,
and `--title-contains`; on `file chooser`, it is mutually exclusive with
`--target`. Invalid, conflicting, and out-of-range indexes fail before page
attachment or file mutation, and workers do not change page order.

Form inspection uses the same page-only selector. `form values` lists visible
controls (or all controls with `--include-hidden`), while `form get` returns
one CSS-selected control. Indexed reports include `target_index`; invalid,
conflicting, and out-of-range indexes fail before page attachment:

    cdp form values --target-index 2 --json
    cdp form get 'input[name=email]' --target-index 2 --json

The index is mutually exclusive with `--target`, `--url-contains`, and
`--title-contains`, and workers do not change page order. Stable output
contracts are available with `cdp schema form-values --json` and
`cdp schema form-get --json`.

Direct dialog handling uses the same page-only selector. Without `--wait`,
`dialog accept` and `dialog dismiss` handle a dialog already owned by the
attached session. For an agent workflow that must wait for a dialog, start the
action command first so observation and handling stay on one session:

    cdp dialog accept --wait --type prompt --prompt-text yes --target-index 2 --json
    cdp dialog dismiss --wait --type confirm --target-index 2 --json

The index is mutually exclusive with `--target`, `--url-contains`, and
`--title-contains`. `--message` and `--message-contains` further filter
wait-mode events. Invalid selectors fail before page attachment or dialog
mutation, and the report includes `target_index` when an index is supplied.
The command's `--wait` mode is session-safe; a detached `wait dialog` followed
by a new action command cannot assume ownership of the pending dialog. Both
wait entry points release their attached session with an independent bounded
cleanup context after success, failure, cancellation, or timeout; they never
close the caller-owned page.

Pointer and viewport actions `hover`, `drag`, and `scroll` accept the same
mutually exclusive page-only selector. Indexed reports include
`target_index` beside the selected page while preserving pointer actionability,
offscreen auto-scroll, trial, dispatch, alignment, and viewport evidence:

    cdp hover 'Save changes' --by role --role button --target-index 2 --json
    cdp drag '.draggable' 10 20 --target-index 2 --json
    cdp scroll '#results' --target-index 2 --block center --json

`hover` and `drag` retain visible/stable/hit-test checks, optional `--trial`
and `--force` behavior, and bounded auto-scroll re-check. `scroll` retains its
attached/stable checks and non-mutating `--trial` mode. Invalid or
selector-conflicting indexes fail before page attachment or pointer/scroll
mutation; worker targets do not change page order.

## Browser contexts and state

Choose `--browser-mode headed` for the approved default Chrome profile or
`--browser-mode headless` for the daemon-managed profile. Tabs within each
browser can share profile state. Use exact target IDs for per-page emulation and
sessionStorage operations.

| Capability | cdp support | Scope |
| --- | --- | --- |
| Isolated contexts | Raw CDP create/list/dispose and `open --browser-context CONTEXT_ID` | Use the same daemon for the whole context lifecycle. Opened pages persist across CLI invocations. Dispose only contexts you created. |
| Reuse signed-in state | Approved headed profile or explicit headless `browser profile seed --strategy copy-default` | Seeding replaces the managed profile and restarts its browser if running. Copied credentials can depend on platform encryption. Profile status reports metadata. |
| Capture and compare storage | `storage snapshot` and `storage diff` | Unredacted snapshots can include credentials in files and command output. `storage snapshot` includes raw values by default. `storage export` redacts stored values by default. Both accept `--redact safe` or `--redact none`. |
| Restore Web Storage | `storage restore localStorage` or `storage restore sessionStorage` | Exact target and matching origin. Preview by default, merge with `--apply`, or remove uncaptured keys with `--replace --apply`. Use `--replace` alone to preview removals. |
| Portable storage state | `storage export --redact none --out` and `storage restore --only` | Restore Web Storage, URL-scoped cookies, exported IndexedDB records, and exported named caches to a matching origin. IndexedDB records and cache responses need explicit export options. Keep unredacted files private. Use `storage import --only localStorage --playwright-origin ORIGIN` for one origin in a Playwright state file. Use `storage import --only cookies --playwright-url URL` for unpartitioned cookies matching an explicit URL. Select `localStorage,cookies` to include localStorage from the URL origin. Use `storage export --format playwright --target PAGE_ID --redact none --out state.json` to write one page’s localStorage and URL-scoped cookies to a private Playwright file. |
| Permissions | `permissions set`, `permissions grant`, `permissions reset` | Origin-specific overrides in the connected browser's default context or the isolated context selected by `--browser-context CONTEXT_ID`. Reset affects all origins in the selected context. |
| Playwright context state | `storage import --new-context` | Playwright-format export can add all IndexedDB databases for the selected origin with `--indexeddb` or one complete database with `--indexeddb-database NAME`. Increase the per-store `--indexeddb-limit` if needed. Export preserves JSON and supported Playwright encodings, including dates, regular expressions, big integers, typed arrays, fixed-length ArrayBuffers, and shared references and cycles in plain objects, dense arrays, maps, and sets. Export fails if a value cannot round-trip through the Playwright format. Use `storage indexeddb restore --playwright-database NAME` to preview creating the database from the destination page’s origin in a Playwright file. Apply in a fresh context to create the schema and records together. Existing databases can receive native cdp restore for an explicitly selected store. Add OPFS files and directories with `storage export --format playwright --opfs --redact none --out state.json`. Preview restoring them with `storage import --only opfs --playwright-origin ORIGIN --target PAGE_ID --from state.json` and apply to an empty destination with `--apply`. OPFS transfers support up to 500 entries and 8 MiB of file data. Use the dedicated headless runtime described below for virtual WebAuthn credentials. |
| Viewport and viewport presets | `emulate viewport`, including `--preset` | Target device metrics. Set user agent separately for device testing. |
| Locale, timezone, color scheme, user agent, geolocation | Matching `emulate` subcommands | Target emulation. See the cleanup command in the result. |
| Offline, network and CPU throttling | `emulate network` and `emulate cpu` | Target emulation. See the cleanup command in the result. |

Create a context on a browser that supports `Target.createBrowserContext`:

```sh
context_id=$(cdp protocol exec Target.createBrowserContext --json | jq -er '.result.browserContextId')
cdp open https://example.com --browser-context "$context_id" --json
cdp protocol exec Browser.setPermission --params "$(jq -nc --arg id "$context_id" '{browserContextId:$id,permission:{name:"notifications"},setting:"granted",origin:"https://example.com"}')" --json
cdp protocol exec Browser.resetPermissions --params "$(jq -nc --arg id "$context_id" '{browserContextId:$id}')" --json
cdp protocol exec Target.disposeBrowserContext --params "$(jq -nc --arg id "$context_id" '{browserContextId:$id}')" --json
```

Preview a Playwright file with `storage import --new-context --from state.json`.
Add `--apply` to restore cookies and every listed origin into a fresh isolated
context. Use the returned `browser_context_id` with `open --browser-context`.
The preview validates file metadata without launching Chrome. Chrome validates
IndexedDB contents and storage constraints during application. An application
failure disposes the new context. Context transfers preserve Chromium
partitioned cookies, including the cross-site ancestor flag. Preview validates
virtual WebAuthn credential records without printing them. To apply a state
with credentials, start a dedicated managed headless daemon in a separate
state directory:
```bash
CDP_DAEMON_VIRTUAL_WEBAUTHN=1 cdp --state-dir ./webauthn-runtime --browser-mode headless daemon keepalive --repair
cdp --state-dir ./webauthn-runtime --browser-mode headless storage import --new-context --from state.json --apply
```
Use the same state directory and browser mode for subsequent commands.
This runtime reserves target supervision for WebAuthn and supports one
virtual WebAuthn context at a time. Dispose it before importing another.
Daemon disconnect disposes the context and releases the in-memory registry.
To preserve the current credential counters in a private context export, add
`--webauthn` to the Playwright export command below.

Export the cookies and storage in an isolated context with
`storage export --format playwright --browser-context CONTEXT_ID --redact none
--out state.json`. For contexts created through the current daemon connection,
export includes top-level HTTP(S) origins the daemon observed, including
observations from closed tabs. Pass a repeatable `--origin https://example.com`
to select an exact set or include an origin outside the daemon's observation.
Add `--indexeddb` or `--opfs` to include those backends for each selected origin.
The export writes a private file.

Use the page ID from `open` in subsequent commands. Disposing the context
closes its pages and clears its isolated state.

## Target-scoped emulation

All direct emulation commands use the same mutually exclusive, page-only
`--target-index`: `viewport`, `clear`, `media`, `color-scheme`, `user-agent`,
`geolocation`, `timezone`, `locale`, `cpu`, and `network`. The 1-based index
follows the page order shown by `cdp pages`, excludes workers, and is resolved
before attachment. Indexed reports include `target_index` beside the selected
page while retaining each command's existing CDP payload, same-session
verification, cleanup command, and best-effort clear behavior:

    cdp emulate viewport --preset mobile --target-index 2 --json
    cdp emulate media --prefers-color-scheme dark --target-index 2 --json
    cdp emulate timezone --timezone-id UTC --target-index 2 --json
    cdp emulate locale --locale de-DE --target-index 2 --json
    cdp emulate cpu --rate 2 --target-index 2 --json
    cdp emulate network --preset slow-3g --target-index 2 --json
    cdp emulate clear --target-index 2 --json

The index cannot be combined with `--target`, `--url-contains`, or
`--title-contains`. Invalid, conflicting, and out-of-range values fail before
page attachment or emulation mutation; use the cleanup command in an indexed
report when a later command must address the same exact page.

## Page-load existing-page selection

`workflow page-load --target-index N` selects an existing page using the
1-based page order shown by `cdp pages`; workers and other non-page targets do
not consume indexes. The selected index is reported as `target_index` beside
the metadata-only target row. Zero, negative, out-of-range, and conflicting
index values fail before attachment or collector enablement:

    cdp workflow page-load --target-index 2 --wait 10s --json
    cdp workflow page-load https://example.com --target-index 2 --wait 10s --json

The index is mutually exclusive with `--target`, `--url-contains`, and
`--title-contains`. A positional URL without an existing-page selector keeps
the existing workflow-owned `about:blank` creation and navigation behavior;
adding an explicit index selects an existing page and preserves the current
positional-URL navigation behavior. Collector bounds, reload/cache policy,
storage-key privacy, content-state classification, and artifact paths are
unchanged.

## Diagnostic workflow existing-page selection

`workflow verify`, `workflow perf`, and `workflow a11y` accept
`--target-index N` to inspect an existing page using the 1-based page order
shown by `cdp pages`; workers and other non-page targets do not consume
indexes. The positional URL is optional only when an explicit index is
provided:

    cdp workflow verify --target-index 2 --wait 2s --json
    cdp workflow perf --target-index 2 --wait 5s --trace tmp/perf.json --json
    cdp workflow a11y --target-index 2 --wait 5s --json
    cdp workflow verify https://example.com --target-index 2 --wait 2s --json

With no URL, the selected page is observed in place. With a URL, the selected
page is navigated before collection. Both forms preserve the caller-owned
page and add `target_index` to JSON evidence. Without an index, a URL remains
required and keeps the workflow-owned disposable-page behavior. Invalid and
out-of-range indexes fail before attachment or collector/trace setup.

Use `--dry-run` with `workflow verify`, `workflow perf`, `workflow a11y`,
`workflow console-errors`, or `workflow network-failures` to preview the
ordered browser operations and local output steps without opening Chrome
or writing an artifact. Live JSON reports include `executed_commands` with the CDP
methods attempted, including session cleanup. The log contains method names only.

## Responsive-audit existing-page selection

`workflow responsive-audit --target-index N` reuses an existing page for each
configured viewport. The index is 1-based, follows the page order shown by
`cdp pages`, and excludes workers and other non-page targets. The positional
URL is optional with an explicit index:

    cdp workflow responsive-audit --target-index 2 --viewports desktop,mobile --include layout --wait 0s --json
    cdp workflow responsive-audit https://example.com --target-index 2 --viewports desktop,mobile --json

Without a URL, the workflow uses the selected page's current URL. With a URL,
it navigates that same caller-owned page before each viewport pass. Indexed
reports include `target_index` and the resolved target; the caller-owned page
is never closed. URL-only invocation retains the workflow-owned disposable
page behavior and closes the created page after the audit. Emulation cleanup,
collector bounds, and screenshot artifact references are unchanged. Invalid
and out-of-range indexes fail before attachment.

## Rendered-extract existing-page selection

`workflow rendered-extract --target-index N` selects an existing page using
the 1-based page order shown by `cdp pages`; workers and other non-page targets
do not consume indexes. The selected index is reported as `target_index` beside
the metadata-only target row, and an indexed extraction reuses the caller-owned
page without closing it:

    cdp workflow rendered-extract --target-index 2 --wait 10s --settle 0s --json
    cdp workflow rendered-extract https://example.com --target-index 2 --out-dir tmp/rendered-indexed --json

The index is mutually exclusive with `--target`, `--url-contains`, and
`--title-contains`; invalid, conflicting, and out-of-range values fail before
attachment. A positional URL without an existing-page selector keeps the
workflow-owned `about:blank` creation and cleanup behavior. Adding an explicit
index selects an existing page, preserves positional-URL navigation, and
retains caller-owned cleanup semantics.

## Debug-bundle existing-page selection

`workflow debug-bundle --target-index N` selects an existing page using the
1-based page order shown by `cdp pages`; workers and other non-page targets do
not consume indexes. The selected index is reported as `target_index`, and the
bundle keeps the selected caller-owned page in place while retaining its
default cache-bypassing reload behavior:

    cdp workflow debug-bundle --target-index 2 --since 5s --out-dir tmp/debug-bundle --json
    cdp workflow debug-bundle --target-index 2 --reload=false --ignore-cache=false --json

The index is mutually exclusive with `--target`, `--url-contains`, and
`--title-contains`, and cannot be combined with workflow-created `--url`.
Invalid, conflicting, and out-of-range values fail before attachment or
collector/artifact work. Without an index, `--url` retains its existing
workflow-owned creation and navigation behavior; indexed existing-page output
retains the current redaction and artifact-reference controls.

## Lifecycle and safety

Keep created tabs attributable with task/run metadata and close disposable
targets after verification. Use cdp page cleanup --json for a dry-run and a
narrow, explicit filter before any close operation. Check daemon health and
resource budgets before parallel work.

URL-owned collectors settle their disposable page on success and error exits:
`workflow feeds`, `workflow visible-posts`, the main `workflow hacker-news`
workflow, `workflow hacker-news collect`, `workflow reddit collect/posts`,
`workflow x collect`, `workflow linkedin collect`, and `workflow arxiv collect`.
Cleanup is bounded and restricted to the exact page each command created;
`--keep-open` is the explicit debugging lease for the workflows that expose it.
A failed collection remains the primary error even if cleanup also reports a
problem, while successful source-collection JSON reports its cleanup outcome.

Rendered extraction, Google Maps directions, and YouTube cookie workflows use
the same exact-target cleanup guard. Their cleanup result reports bounded
attempt and `target_gone` evidence, and `closed` is true only after the target
has disappeared from target listing. Cleanup runs before attached-session
release on fallback exits; caller-owned rendered-extract pages remain retained.

Provider workflows must report capability and authentication uncertainty
explicitly. Do not capture or replay credentials outside the repository's
documented owner-only provider contracts. CAPTCHA solving, token replay, and
challenge bypass are not general browser capabilities; stop or report an
explicit handoff when a genuine challenge is encountered.

## Installed-build proof

When validating behavior users will run, install the exact checkout and use
the binary from PATH:

    make verify
    make install
    cdp version --json
    make e2e-installed

For browser-facing changes, also run the synthetic installed browser loop. A
managed build should report its commit, verification state, and clean/dirty
source state so the tested binary is unambiguous.

### Headed approval while macOS is locked

Headed Auto Heal skips repair when the screen is locked, the session is
inactive, the lid is closed, or native desktop state cannot be determined.
The JSON result uses `state: environment_unavailable`, `action: skipped`,
and an `environment.reason` such as `screen_locked` or `lid_closed`.
Headless repair does not require an unlocked desktop.

The headed auto-connect daemon checks desktop availability before every
WebSocket connection attempt. Unanswered heartbeat calls leave a live approved
transport intact; a terminal transport failure can still require reconnection.
An HTTP 401 or 403 approval rejection stops that daemon’s automatic retry loop.
A later scheduled repair can recover after the desktop becomes available and
the existing post-wake cooldown has elapsed.

Use passive diagnostics while unattended:

```bash
cdp --browser-mode headed daemon status --json
cdp --browser-mode headed daemon keepalive --auto-connect --probe passive --json
```

### Export a stored answer as Markdown

ChatGPT, Claude, and Grok conversation detail preserve provider text on
successful HTTP reads. Check the read mode before exporting, since rendered fallback can
return visible text with formatting removed.

```bash
(umask 077
 set -o pipefail
 cdp workflow agent chatgpt conversations detail CONVERSATION_ID --fresh --json |
   jq -ej 'select(.ok and .data.read_mode == "observed_stable_http" and .data.completion_state == "terminal") | .data.text | select(length > 0)' > answer.md)
```

Use `claude` or `grok` in place of `chatgpt` to export those providers’ stored answers.

For ChatGPT or Claude, add `--turns` to export visible user and assistant text from the
stored active branch, in order. The field is available when the stored branch
can be read and verified. It excludes attachments and tool messages.

```bash
(umask 077
 set -o pipefail
 cdp workflow agent chatgpt conversations detail CONVERSATION_ID --fresh --turns --json |
   jq -er 'select(.ok and .data.turns) | .data.turns[] | "## \(.role)\n\n\(.text)\n"' > conversation.md)
```

For Gemini, opt in to the terminal answer's native Copy control. The daemon
captures its text on the owned read tab without submitting a prompt.

```bash
(umask 077
 set -o pipefail
 cdp workflow agent gemini conversations detail CONVERSATION_ID --markdown --json |
   jq -ej 'select(.ok and .data.metadata.source == "intercepted_copy_answer") | .data.text' > answer.md)
```

### Provider conversation read cache

`workflow agent <provider> conversations list` and `detail` share an owner-only
disk cache across CLI processes. Successful lists and completed details expire
30 seconds after capture. Identical concurrent reads share one provider call.
Pagination, conversation identity, provider auth state, runtime/configuration,
and build identity select separate cache entries. Ask, research, continue,
delete, and auth refresh invalidate that provider's entries, including uncertain
failures. `await` and internal terminal polling always read fresh.

Use `conversations list --fresh` or `conversations detail <id> --fresh` to force
a provider read outside a rate-limit cooldown. A failed fresh read removes the
previous cached success. Hits
report `evidence.read_mode=cache` and `evidence.cache` with `captured_at`, `age_ms`,
`ttl_seconds=30`, and `source_run_id`; this invocation opens no browser target.
Caches contain private conversation content, are restricted to the owner, and
are bounded to 64 entries/16 MiB per provider. Expired entries are pruned on the
next read. This reduces duplicate calls; new queries and explicit fresh reads
still consume provider capacity.

Conversation list/detail rate-limit errors impose a shared cooldown in the same
provider/auth/profile/configuration scope. A future provider `retry_at` is
honored; otherwise the cooldown lasts 30 seconds. During that window, including
with `--fresh`, another cache miss returns the typed error with `retry_at` and
`evidence.read_mode=rate_limit_cooldown` without requesting the provider. Existing
valid success hits can still be served. Content mutations do not bypass the
cooldown; other errors are not reused. This suppresses repeated requests after
a rate limit, but cannot guarantee provider quota availability.

ChatGPT conversation await also honors the rate-limit retry time, including its
five-minute estimate when the provider omits a usable retry header. If the retry
time is beyond the command deadline, await returns the rate-limit error without
issuing another read. It does not shorten that cooldown to fit the deadline.

Gemini Ask, detail, and await certify terminal text only after the last answer exposes idle content and an enabled Copy control, and two consecutive exact snapshots agree. Growing, unconfirmed, or interrupted readback stays incomplete with the same conversation locator; use its returned await command rather than sending the prompt again.

### Pre-arm one owned authentication popup

Use `network auth --popup-prearm --target <owned-root> --origin https://example.test
--username-env SITE_USER --password-env SITE_PASSWORD --ready-file <private-path>
--duration 2m --json` before the application's login click. Wait for the exclusive
mode-0600 readiness file. This one-use `window.open` hook opens a new blank child,
pauses only the declared root, proves child ownership, enables Fetch, then resumes
normal navigation. It never uses browser-wide auto-attach. Existing named windows
are not reused. The hook must be installed after the root's final navigation and
requires ordinary same-origin `window.open` semantics; `noopener`/`noreferrer`,
blocked popups, navigation away, and ambiguous children fail closed. Do not combine
with `--reload`. Cleanup restores the hook, disables owned interception/debugging,
and detaches sessions; it closes only an unarmed child created by its own hook.
SIGINT and SIGTERM interrupt an idle collector immediately, then run bounded
cleanup. The readiness file is removed, and retained root and armed child tabs
remain usable for subsequent requests. Cancellation returns an error envelope
whose `data.cleanup_complete` reports whether cleanup succeeded.
The report counts interception actions, not successful application login. MFA
remains a human action; do not reload, resend, or retry when its number appears.
