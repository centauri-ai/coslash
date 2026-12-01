# Local v4 sync contract

**Identity:** `local-sync-v4/v2`. The wire producer is the verified
`session-backup/v1` spool. The Hub consumer is `sync-v4/v2` at server
integration SHA `b39c4e942c9f1c8ed9bc78cc835c773c630f7685`.
The additive Local check-in and command consumer is `local-device-v4/1`, pinned
to server `device-v4/2` at `e52bf98faa2b584a4ff0947358d1d7a84f2206cc`.

The Local check-in advertises `pr-creation/v1`. Once Hub echoes it, Codex family uploads include confirmed creator evidence in PR links. A capability change requeues Codex families with PR links. Older Hubs receive the compatible record with `created` omitted.

The scheduler discovers local Codex, Claude, OpenCode, Cursor IDE/CLI, Grok,
Pi, and Antigravity (`agy`) families. A source exporter may join
this queue only after it produces a complete, verified family through `sessionbackupproducer`; parsed cards alone
are ineligible. SSH relay discovery and the remaining vendor exporters have
separate owners. A Cursor card without an unambiguous IDE or CLI entrypoint is
ineligible. The install ID belongs to
the private v4 queue, independently of the paired credential. A credential or
Hub change clears upload and completion state while retaining the install ID.

`update-v1` accepts an authenticated Hub command containing only an attempt
ID, stable target version and admission deadline. The paired queue records
the attempt before the updater begins, reports progress through a dedicated
device-authenticated update receipt endpoint and
retains it across restart or lost responses. After admission, expiry does not
cancel the attempt. An explicit update does not change auto-update or sync
preferences; unsupported installation channels report failure. The Hub
verifies completion from a fresh check-in rather than a command result alone.
Receipt reporting does not run uploads or consume policy or other commands.

For each family, the queue records the content revision, frozen bundle identity,
server upload ID, wire manifest and accepted revision. A change to the parsed
content revision schedules a fresh capture even when activity time is equal.
On process restart or import-plan version change, Local re-lists the selected
families, including locally completed entries. A `session_deleted` failure blocks
listing and upload retries until activity or the source revision changes.
Under the bounded default plan,
rows outside frozen catch-up remain eligible after restart only when their
activity is at or after the persisted plan start; a source revision change
alone does not promote older pre-existing history to live updates. After a
completed backfill, the live-only plan retains revision-only eligibility for
previously imported rows. A Hub `existing` result confirms stored content;
`listed` means the card has no accepted revision, so Local clears its cached
completion markers and schedules the upload again.
For Claude, one source-tree metadata scan also notices raw transcript and parser
sidecar changes that leave the parsed card unchanged; the producer verifies
the exact bytes before upload.
For Grok, the queue hashes the verified family's complete producer input list,
including recursive usage and optional input presence. Streamed discovery passes
its verified family references unchanged, including independent fork context.
Streamed discovery parses only selected families and keeps discovery activity
separate from source revision. Before resuming queued Grok uploads on a discovery
refresh, Local also verifies queued sources omitted from the selected window.
A grandchild update can change the family source revision while the canonical root record stays unchanged. Forks retain their local origin
lineage and enter the queue as independent verified roots.
A source-hash failure blocks only that family. Healthy families and later
batches continue. The private queue retains prior pending captures until a fresh
source hash succeeds, including after restart or a Hub retry. A Hub retry clears
its prior failure outcome and wakes discovery before the command can settle.
If the source cannot be rediscovered within the active window, the retry fails
with `unreadable_source` and retains the last verified capture.
After completed streamed discovery, one complete source scan per agent also
checks already synced Codex and Claude families absent from discovery.
When no source files remain, Local removes the queue entry and schedules its
private bundle for local cleanup. It sends no Hub deletion request, so an
accepted Hub revision remains stored. Incomplete scans and read failures do
not prove absence. A capture that independently confirms absence has the same
local cleanup behavior.
Existing failure codes and logs report the blocked source. No empty source hash admits a root.
Pi discovery and queued-source verification share one source plan and runtime
snapshot per refresh. `sessionbackupproducer.PiSourceSnapshot` derives the
selected card and source revision from the same frozen `pi.SessionInputs`; the
queue does not duplicate the producer's frozen-byte and effective-selection
revision algorithm. Eligibility, import-window and session-cap checks precede
that expensive work. Recorded Pi activity, rather than file mtime, decides the
import window. Pi bypasses the mtime parse cache and discovery cursor shortcut
because a selected leaf can change without transcript writes. Heartbeats and
runtime modality do not change the source revision. Previously imported
live-only rows remain eligible for selection-only revisions, including when an
agreeing owner ends.
Before resuming a queued Pi capture on a discovery refresh, Local verifies its
current source. Failure blocks listing and transfer while retaining the last
verified capture. Preparation must match the queued source revision before
upload. Each native Pi session is an independent root; ancestor transcripts
remain local evidence. Stable incomplete tails and unverifiable provenance can
produce useful records with incomplete detail or unavailable accounting;
malformed or unstable inputs retain the last good capture.
Grok and Pi metadata sum all five counters with checked integer addition. An
unrepresentable total uses the compatible Hub's existing zero sentinel for
unavailable metadata. Individual canonical counters and upload eligibility stay
unchanged. Accepted parsed content remains authoritative for known zero.
Grok and Pi inventory and uploads require a Hub that accepts their agent values
and optional unattributed accounting. Deploy compatible check-in validation and readers before
selecting this Local build.
Without the Hub's `scale-import/v1` capability, recent families (activity in the newest 72 hours) are ordered first. Their
metadata creates run before their bytes. Older families drain newest first
after recent work has been attempted; a failed recent item does not indefinitely
block history. A restart reopens the verified spool and reconciles the Hub's
missing-chunk list before sending bytes. A signed direct PUT is preferred;
the authenticated proxy is the fallback when direct storage responds with a
failure. The client confirms sent chunks in batches of up to 50 chunks and
8 MiB, and treats only a completed status with an accepted revision ID as
locally done.

With `config.importPlan` delivered under `sync-policy/1` or `scale-import/v1`,
the device waits for the plan before creating uploads or listing sessions. The
plan does not require the optional scale capability when sync policy is enabled.
plan's window and history choice set the scope. The default plan is recent
`3d` activity capped at 30 sessions; it does not start an extended backfill.
Hub Settings can explicitly start a per-device 30-day, 60-day, or all-history
import. Local receives all three choices as one-time `backfill: true`,
`history: false` plans; `window: "all"` removes the activity cutoff only for
that explicitly requested backfill. Finite
cutoffs are anchored to the plan start, and zero session caps mean unlimited
for an explicit backfill. Legacy `history: true` plans retain their
continuing-history behavior. For a bounded plan, Local selects the
newest eligible families, applies the per-agent limit, then applies the overall
`maxSessions` limit; older families remain local. The stat-only
inventory still covers the device, while discovery parses only families within
the requested window. Streamed discovery parses eight newest families per
yield, publishes the first available metadata immediately, then publishes
further metadata in groups of about 50. Warm start selects in-window sessions
within its time budget, one completed session at a time. The first selection is
at most 25 MiB. Local lists remaining metadata in batches of at most 50 before
transferring window content, with non-Cursor sources first and newest first
within that ordering; history content transfers newest first. When a
`list-batch` 207 response carries `Retry-After`, Local waits at least that long
(capped at 15 minutes) before the next idle listing, while any local session
change bypasses the hold immediately. Cursor source
preparation has a bounded attempt and retries with backoff after a timeout. A
`prioritize` command moves a
listed session to the front, including a history session while history is
paused. Live sources send a changed revision after two minutes without a change,
when the session ends, or after a maximum ten-minute hold. A capture made at the
hold limit finishes even if the source changes; newer changes remain pending.
If a capped preparation finds unstable source data, Local retries up to three
attempts at least 20 seconds apart. After three failures it waits for two
minutes of quiet and records a local `cap_unstable` diagnostic count; it never
publishes an unverified family.
After a one-time backfill completes,
Hub restores the default recent plan. Local does not start another catch-up; it
syncs activity observed since the current Local process started, so sessions
created while Local was offline are not uploaded by the default live plan. The
Local check-in includes the `d60` inventory bucket only after the Hub advertises
`scale-import/v1`. Deploy the Hub schema that accepts `d60` and `backfill`
before releasing this Local version, and keep the Hub's import-plan feature
gate closed until compatible clients are available. The chunk path starts with two PUT
workers per upload and adapts up to four, reducing concurrency after throttling.
It confirms only chunks the Hub marked missing; old Hubs retain serial transfer.
Check-in refreshes on phase changes and a
coalesced progress heartbeat runs about every eight seconds during active
import, including slow transfers. A heartbeat carries in-progress command
stages; the normal pass handles policy and queued commands. Outside active
import, consent refreshes before a batch once it is four minutes old.
`COSLASH_SCALE_IMPORT=0` disables the new path.

The queue's outer `version` remains 1 so the previous Local can still read
its old fields and ignore new fields. `scaleVersion: 1` identifies the additive
plan and listing state. During a capped upload the old fields retain the
bundle's source identity, while the newer observed state is stored separately;
an older Local can therefore resume or abandon that bundle without marking
newer source content as sent.

Each upload carries only the family's parsed-session-record artifacts, one per
member; raw source, exact-change-body, enrichment, and synthesis artifacts stay
in the verified local spool and are not transferred. The manifest supports
1–4,096 records, each with at most 256 chunks of 8 MiB, and at most 8,192
chunks in total. Older queued manifests that include non-record artifacts have
their open Hub upload aborted before Local replaces them with a curated upload.
The spool manifest is decoded once per pass, not once per chunk.

The queue is private (`0700` directory and `0600` file, or current-user ACL on
Windows) and updated by sync plus atomic rename. Check-in reports
`queue.firstSync` as fallback for server events. A failed check-in, stale policy,
Hub pause, device-off, local metered hint, or low battery stops new writes.
An explicit update attempt also persists its helper handoff state. Normal sync
starts after runtime readiness is acquired; completion is reported only after
the replacement helper has committed to keeping the target, or has exited
without a rollback. A missing marker or marker write failure does not leave a
healthy replacement offline. Completion uses the existing `done` receipt,
and the journal is retained until an update-aware Hub acknowledges it.
While content is paused or off, helper confirmation wakes a control-only
check-in; a bounded poll retries a lost completion response without changing
upload retry deadlines.
On Windows, native power status supplies the battery percentage only off AC;
below 20% pauses writes. A batteryless desktop or known AC power is exempt.
A hidden, cancellable Windows PowerShell process queries WinRT for the preferred
Internet connection's cost, with a ten-second budget to allow cold startup.
Metered, roaming, data-limit or restricted background-data connections stop
writes; unavailable or unknown cost and unknown off-AC battery state also stop
writes. Successful network probes are reused for 15 seconds so chunk and session
guards do not each launch PowerShell. Power and explicit environment overrides
are checked on every guard; a connection change can take up to 15 seconds to
affect the next guard. No connection name or address is read or reported.
After the Hub advertises `scale-import/v1`, check-in also reports
`queue.import` with the scheduler's phase, counts, bytes, current transfer,
progress timestamps, measured rate quantiles and wait reason. During the
inventory phase, `listed` counts files seen so far. Current queue keys and
source paths never enter that payload. Fewer than six valid rate samples, or
measurements older than two minutes, leave `rate` null. The Hub computes ETA
from a stable rate after its own minimum transfer window.
The current transfer may include its server-issued session ID after listing.
The actionable queue also reports a `queuePositions` map from server-issued
session IDs to scheduler positions, including priority and pause decisions;
parked and not-yet-ready work has no position. The map is omitted if more
than 10,000 actionable entries exist. The private source key is never sent.

Explicit Hub commands use the Local sync lifecycle context and their own timeout.
Routine inventory or policy wake-ups can restart a sync pass without interrupting
an SSH test or connector install. Shutdown and device revocation still cancel
commands. A canceled command reports `command_cancelled`, preserving the cause
when helper status would otherwise describe a transport timeout.
An unsolicited inventory update waits for an active sync pass to finish before
starting discovery; a Hub-requested inventory can interrupt the pass.

The command wait request continues while Local runs, including during an
upload, a pause, and a failed pass. A changed policy or queued command wakes
check-in promptly. Retryable session failures wait 1, 5, 15, then 60 minutes
between attempts; failures parked for the same source stay parked.
Permanent Hub 4xx check-in rejections back off for 1, 2, 4, 8, 16, 32, then
60 minutes. A successful check-in resets that delay; other check-in errors
continue to use their existing heartbeat, credential, and `Retry-After`
policies.
An `idempotency_conflict` parks the failing revision so check-ins cannot loop
on it; a source change or Local version update can release it. The worker
continues with other queued sessions.
Leave-outs are checked locally and at Hub create/finalize. Raw paths and
transcript text never enter sync logs.

Local discovery reads cache-compatible local sources through the parse cache
(`fingerprints/v1`, `internal/syncv4/fingerprints.go`): one private file per
transcript, Cursor session or OpenCode family under
`$COSLASH_HOME/fingerprints/v1/<agent>/`, keyed by the source identity, its
size and modification time, and the owning exporter's parser version
(`claude.ParserVersion`, `codex.ParserVersion`, `cursor.ParserVersion`,
`opencode.ParserVersion`). Bumping one exporter's version invalidates only its
entries. Entries are written by temporary file and rename, a file that fails
to decode is a miss that the next parse overwrites, and the inventory loop
prunes entries whose source is gone. Before each pass Local takes a stat-only
inventory of the vendor roots (`internal/inventory`, rules in its package
documentation) and records it in the queue file. The check-in reports it as
`queue.inventory` (`scale-contracts/v1`) only after the Hub has listed
`scale-import/v1` in its response `capabilities`; Local advertises the same
capability in its request. `COSLASH_SCALE_IMPORT=0` turns the cache, the
inventory and the capability off and restores full-parse discovery. Streamed
discovery (`inventory.Discover`) yields whole families newest first in
batches and persists a cursor (`discovery-cursor.json`) after each batch so a
restart resumes below it and revisits families that changed since the
pass began. Pi always revisits its planned sources. Before stat-only inventory,
startup resolves Pi settings, runtime roots, project roots, and header identities
through Pi's existing planner. Inventory only stats the resulting selected paths;
it does not read session contents or run a second discovery scanner.
OpenCode inventory stats the configured database path, including `OPENCODE_DB`
overrides and the standard XDG path when no override is set. A custom path
discoverable only by invoking the OpenCode CLI is omitted because that lookup
could read content. Discovery still reads the database through the normal
exporter.
When Hub leave-out rules are set, the stat-only walker cannot prove which
source files belong to an excluded repository or working directory. Local
therefore reports zero window buckets while those rules are set; aggregate
file and byte counts remain device totals.

With bilateral `worktreeLabels` support, list-batch also refreshes the checkout
associations of already listed or synced local sessions. Each location update
has a positive monotonic per-session version. Local reuses it for retries.
Updating Git evidence preserves the content revision and applies the current
sync policy and leave-outs before transmission. The location projection is
owner-only and is independent of portable records.

After Hub advertises `local-sync-diagnostics/v1`, check-ins may include the
process account name, standard home-relative Claude and Codex root states,
and selected, deleted and quiet counts for the current frozen plan. Root
states come from the scheduled inventory walk; missing scans are unknown.
Discovery and eligibility totals and cap reasons are unknown because the
retained queue and resumed or filtered discovery cannot prove them. The
payload contains no session identifiers or transcript content.
If a previously capable Hub rejects a check-in as invalid, Local retries once
without diagnostics; the retry still requires a valid policy response.

Check-in also carries the sync log (`log`, at most 200 lines for the Tier4 Hub,
or 500 after the Hub advertises `scale-import/v1`, oldest first)
that the Hub shows on the device page and on a failed session's card. Each
unsent line stays in the queue across restarts until the Hub accepts it or its
29-day Hub retention window expires, even when more than one batch accumulates.
Each failure the queue records adds one `error` line with a code from the Hub's
closed set, the Hub session ID once the session has one, and fixed text keyed
by the code, which the Hub replaces with its own. Preparation problems map by
their first capture problem: unstable to `transcript_changed_during_read`;
invalid, unattributable or unsupported to `malformed_artifact`; otherwise
`unreadable_source`. Hub `not_found` maps to `upload_expired`,
`request_too_large` to `too_large`, and other unknown errors to
`server_error`. Back-pressure (`rate_limited`), leave-outs, sessions deleted
in the Hub, superseded or aborted uploads and a spool Local rebuilds add no
line. The same code for the same Hub session is logged once until the session
syncs or the Hub asks for a retry, and unsent lines without a session collapse
to one per code. Unsent lines leave the queue only after a check-in succeeds;
lines older than 29 days are dropped. If the Hub refuses a log batch as invalid,
Local checks in without it so sync can continue, keeps the refused lines, and
retries them after one minute. A binding change drops unsent lines.

Exhausting the warm-start budget yields with the entry pending, including when
preparation was estimating its size; it does not park the source or report
malformed content. Expiry of the planned pass budget during preparation also
yields without recording a failure. A planned source-preparation deadline
schedules the normal retry backoff and reports `unreadable_source`. Both paths can retry unchanged
input without a Hub retry command. Owner cancellation stops work without
recording a content failure; genuinely invalid capture problems remain parked.

The v4 worker starts by default, including before pairing, so Hub can start
sync without a Local restart. It never uploads until a Hub advertising
`scale-import/v1` supplies an import plan; the Local pause setting still wins.
`COSLASH_V4_SYNC=0` disables the Local scheduler and stops advertising
`sync-v4`; `COSLASH_SYNC_POLICY=0` stops advertising `sync-policy/1`.
Both switches default on. The server's separate v4 upload flag and device
policy also control whether it accepts uploads. A 409 `sync_paused` or
`device_sync_off` clears transient failure and backoff state and leaves the
worker idle until the Hub policy version changes. A `space_full` create
refusal records that session's failure, ends the planned pass, and holds new
upload creates for the whole device for the Hub's `Retry-After`, or one hour
without it. Open uploads keep transferring; an explicit Local or Hub retry
clears the in-memory hold. `device_revoked` removes the
stored credential and stops the sync loop. Local's V3 complete-backup preview
and upload flow is retired; existing Hub backups and workspace links remain.
See [the sync consent decision](../../../docs/decisions/personal-hub-sync-consent.md).
`COSLASH_SCALE_IMPORT=0` disables the additive import and command progress
payloads while retaining the command wait fix.
The Local settings `syncPaused` switch wins over Hub pause/off and stops new
uploads and retry commands on this computer. The current Hub policy version,
manual update guidance and command-ID journal share the private queue file.
Commands are marked before execution; an interrupted command reports failure
after restart and is not launched again while its journal ID is retained.
Check-in acknowledges bounded result codes, then removes the result while
retaining the ID for deduplication. The journal retains at most 1,000
acknowledged IDs for up to seven days and keeps unacknowledged results until
the Hub accepts them. A retry command reports `landed` only after its revision is
accepted by the Hub.
The update prompt offers an HTTPS download for manual replacement. The OS
keychain credential and private install ID are not removed by replacing Local.
Owner-readable detail and artifact proof after server completion belongs to
IC-1; the current device credential has no v4 owner-read route. Live SSH,
metered-platform coverage and 500-session completion belong to
G-local-network and frozen-candidate validation.

A queued Codex root found only as `.jsonl.zst` reports `compressed_source`.
Local identifies it by the rollout filename and leaves the archive untouched.
The failure stays parked until Local rediscovers the plain transcript, the
Local version changes, or a retry is requested. Folder exclusions still apply.
