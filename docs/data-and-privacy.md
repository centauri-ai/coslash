# Data and privacy

coSlash runs locally, but agent transcripts can contain prompts, source code, command output, credentials, and other secrets. Review these boundaries before use.

## Local access

Local computes session archetypes and usage patterns on the device from existing parsed data; the archetype makes no model calls or uploads and returns only aggregates and lengths.

coSlash reads, but does not modify:

- Claude Code, Codex, and OpenCode transcripts and their local session metadata.
- Codex rollouts under `~/.codex/sessions` and
  `~/.codex/archived_sessions`, plus matching names from
  `~/.codex/session_index.jsonl`. If a member exists in both rollout trees, the
  active copy is used.
- Cursor IDE and CLI transcripts plus their local read-only metadata stores:
  `~/.cursor/projects`, `~/.cursor/chats`, `~/.cursor/ai-tracking`, and
  the platform's Cursor global-storage directory (`~/Library/Application Support/Cursor/User/globalStorage`
  on macOS or `%APPDATA%\Cursor\User\globalStorage` on Windows).
- Local Pi schema-3 transcripts under `~/.pi/agent/sessions`, configured session roots, and exact paths retained by the managed runtime integration. Pi remote collection is unsupported.
- Local Grok Build transcripts and session metadata under `GROK_HOME/sessions`
  (default `~/.grok/sessions`). Grok remote collection is unsupported.
- Local Antigravity CLI (`agy`) sessions under `~/.gemini/antigravity-cli`:
  the `conversation_summaries.db` index (opened read-only),
  `brain/<id>/.system_generated/logs/transcript_full.jsonl` transcripts, and
  `presence/<id>.lock` metadata for liveness. Per-conversation
  `conversations/<id>.db` files are never opened. `agy` remote collection is
  unsupported.
- Recorded working directories and Git metadata used for branch and change summaries.
- Local process information used to identify live sessions.

On macOS, background enrichment does not open project files in Desktop, Documents, Downloads, iCloud Drive, or mounted volumes. Transcript discovery and sync continue, but repository and file timestamp details may use fallback values or be absent for those sessions.

`COSLASH_HOME` sets the storage root and defaults to `~/.coslash`:

| Path | Contents |
| --- | --- |
| `settings.json` | Synthesis, appearance, and terminal preferences. |
| `token` | Access token for the current server process. |
| `search/` | Derived local full-text index, including bounded prompt text and existing synthesis decisions. Stop Local and delete this directory to rebuild it on next startup. |
| `summaries/` | Cached synthesis results. |
| `synthesis-accounting/costs.sqlite` | Local synthesis round and invocation history, including session identity, source revision, time, outcome, vendor, model, token totals, and reported or estimated cost. No prompts, transcripts, or raw CLI output. |
| `synthesis/` | Temporary synthesis files and isolated CLI data. |
| `sys-prompts/` | Temporary handoffs for fresh sessions. |
| `pi-runtime/` and `pi-history/` | Private process identity, session IDs, exact transcript paths, runtime state, and retained discovery evidence. |
| `remotes/<source-id>/snapshot.json` | Legacy normalized remote session cards. |
| `remotes/<source-id>/snapshot-v2.json` and `snapshot-v2.previous.json` | Current and previous atomic remote generations. They contain normalized facts and complete supported Claude and Codex parsed records, including prompts, commands, working directories, subagent detail, edited-file paths, and file-change bodies. They do not contain raw transcript rows. |
| `session-backups/prepared/` | Verified, private session-family bundles retained locally while a V4 sync can resume. |
| `fingerprints/v1/<agent>/` | The local parse cache: one private file per local transcript, Cursor session or OpenCode family holding the parsed summary already produced for the board (prompts, commands, working directories, edited-file paths and file-change bodies), keyed by file size and modification time so an unchanged source is never parsed twice. It holds no raw transcript rows. Deleting the directory is always safe; `discovery-cursor.json` beside it records where a streamed discovery pass stopped. `COSLASH_SCALE_IMPORT=0` disables the cache. |
| `repositories.json` | The canonical origin remote last read for each working directory, keyed by the local path, or by remote source ID and path for an SSH host. It keeps a session in its repository after its worktree is removed or its folder cannot be probed. |
| `worktrees.sqlite` | Source-scoped clone and checkout IDs, Git administrative directories, session working directories, historical repository associations, observed checkout names and HEADs, and availability. Removing a linked checkout keeps its session history. |
| `sync-v4/queue.json` | Private v4 installation ID, session metadata, content hashes, pending upload IDs and progress. This ID survives device re-pairing. |

coSlash restricts storage to the current account (`0700`/`0600` modes on
macOS and a protected current-user ACL on Windows). Programs running as that
same account can still read it.

The managed Pi extension is installed under `PI_CODING_AGENT_DIR/extensions` (default `~/.pi/agent/extensions`). Installation preserves settings and other extensions and refuses unmanaged replacement. Restart Pi to activate updates. Removing its runtime/history directories removes retained evidence; removing the managed extension disables reliable Pi live status. Transcript paths remain backend-only and are excluded from public session JSON. Personal V4 sync includes Pi branch context and accounting. Legacy snapshot exports and SSH collection still exclude Pi.

## Optional SSH/SFTP access and helper installation

When a remote machine is added, the system `ssh` client uses the saved
OpenSSH alias or simple `user@host` destination and requests SFTP. If SSH needs
interactive authentication, the user explicitly completes its native Terminal
prompt; credentials and prompt text never enter coSlash. The setup action
explicitly authorizes the first optional collector-helper installation. coSlash
verifies the embedded helper's digest and platform before uploading a versioned
executable to `~/.coslash/helpers/<version>/coslash-helper`, owned by the SSH
user with mode `0700`. Later coSlash releases may automatically replace only
that previously verified helper. The helper has no root or network access, reads
only the fixed allowlist below, and streams bounded normalized facts back to the
local machine. No path, command, prompt, transcript row, cache, or handoff supplied by
the local machine can choose files the helper opens.

Builds without authenticated embedded helper assets disable the install action
explicitly. They continue using SFTP and never upload an unverified helper.

Both collection paths may read these paths beneath the SSH user's home:

- `.claude/projects`, `.claude/sessions`, and `.claude/jobs`;
- `.codex/sessions`, `.codex/archived_sessions`, and
  `.codex/session_index.jsonl`;
- for Claude liveness, a numeric `/proc/<pid>` entry only to validate a PID
  already present in Claude metadata;
- for Codex liveness, the list of rollout files that local Codex processes have
  open, from `lsof -a -c codex -Fn`. The SFTP fallback filters this list on the
  remote host so only Codex rollout file paths cross SSH. It does not contact the
  network;
- for up to 64 session directories per SSH refresh, Git's origin, current HEAD,
  checkout root, common directory and worktree registration. Local verifies a
  linked checkout through Git's reciprocal registration and uses filesystem
  identity to distinguish clones and replacements. The raw origin crosses SSH
  transiently. Local stores its canonical form. A directory can be outside the
  remote home. The filesystem probe preserves the session's recorded branch.

The SFTP interface has no write, delete, rename, or chmod operation. It rejects
symlinks and canonical paths outside the allowlist. Current ceilings are 32 MiB
per file, 128 MiB per refresh, 2,000 candidate files per agent, 10,000 directory
entries, depth 16, and three minutes per refresh. Raw transcript bytes stay in
bounded local memory only while parsing. For the supported Codex path, complete
parsed product data—including prompts, commands, edited-file paths, working
directories, subagent detail, and file-change bodies—is transferred and cached
locally so exact detail remains available after restart or an SSH outage. Claude
parsed exact details now cross SSH into the private local cache just like Codex;
raw transcript rows do not. Exact-detail caching, synthesis, and V4 sync are
separate capabilities. The versioned local session-family producer remains as
input to V4 sync; Local's manual V3 complete-backup share flow has been removed.
The cache excludes raw transcript rows, SSH configuration, coSlash credentials,
sockets, and environment values.

The local web app requests inspector data by opaque source, agent, session, and
revision identities. A supported remote revision is a SHA-256 fingerprint of
the complete parsed record. A local revision is a SHA-256 fingerprint of parsed
transcript content. It excludes separately refreshed process, repository, Git,
filesystem, review, synthesis, and subagent-status fields that the inspector
overlays or loads separately. It also excludes collection-time activity used
only when a source has no usable timestamp. File-change bodies are requested
only by opaque change IDs that the collector verifies belong to the selected
revision; display paths and change IDs are never treated as files to open.

## Outbound data

The collector does not upload session data just because it reads a local
transcript. When a paired device's Hub policy allows it, personal V4 sync sends
session data to Hub; the per-computer pause stops uploads and retries. Local no
longer offers the manual V3 complete-backup Share to Hub action. A
separately authorized remote MCP agent may read Hub sessions. If you enable
synthesis, it passes a bounded set of facts
to your selected local CLI. These facts can include prompts, recaps, todos,
filenames, commands, and commit text. Supported CLIs are Claude Code, Codex,
OpenCode, Cursor, Pi, and Grok Build. The CLI uses its existing authentication.
The selected provider's settings and terms apply. New cached summaries also hold
short quotes from the supplied timeline as decision evidence. These structured
decisions and quotes stay local; they are not added to portable records or the
backup spool's four-field synthesis artifact.

OpenCode has no ephemeral mode, so coSlash points each run at its own scratch database under `~/.coslash/synthesis`, discarded once the run ends. Synthesis runs never enter your own OpenCode history.

Cursor synthesis uses read-only ask mode. coSlash also disables file, shell, write, web, and MCP tools for the run. Each run uses a temporary data directory under `~/.coslash/synthesis`. coSlash removes the directory after the run. At startup, coSlash removes abandoned synthesis directories that are more than one hour old. Synthesis chats do not enter your Cursor history.

Grok synthesis denies all agent tools and runs from an isolated temporary
directory under `COSLASH_HOME/synthesis`. It retains your existing login by
copying `auth.json` into a private temporary Grok home on Windows and linking
it on macOS. The temporary home and prompt are removed after the run; synthesis
sessions do not enter your normal Grok history.

On macOS, coSlash runs Grok reviews inside its own kernel sandbox. The review
can read the selected worktree, required system runtime files, and the Grok
login. It can write only its private scratch directory. Provider requests and
the system DNS resolver are allowed; other Unix sockets are blocked. Grok runs
from scratch so project hooks, plugins, and MCP configuration are not loaded.
If the sandbox cannot apply, the review fails. Scratch files are removed when
the review ends.

**Grok reviews on Windows.**

A local Grok review sends session context and a Git change snapshot to Grok
Build and lets it read files to investigate the changes. coSlash restricts the
available tools to file reads, directory listing, and search. On Windows,
Grok's sandbox does not enforce a filesystem boundary: a review can read files
outside the selected worktree that your Windows account can access. Those
contents can then be sent to the Grok provider, including if repository text
induces the agent to read them despite its instructions. Review only trusted
repositories with Grok on Windows. Tool restrictions do not guarantee that
outside files remain inaccessible.

Resume and Start fresh launch your installed agent CLI. Its later network and data behavior is governed by that tool.

Sending a session to Cursor CLI copies its handoff and optional task to the system clipboard before opening Cursor. Clipboard history tools and cross-device clipboard sync may retain that content. Paste it into the new Cursor session, then clear the clipboard if needed.

Linux sends pass the canonical handoff and explicit task to Claude Code or Codex
through stdin, with inherited instructions, hooks, plugins, and MCP disabled.
Access defaults to read-only; `coslash send ... --access workspace-write`
permits edits within the source working directory. The result returns directly
to the caller without coSlash storing task logs. The agent's normal transcript
still follows ordinary collection and sync policy. Interrupted tasks may leave
edits behind.
Service logs record failure stages and exit/deadline causes, without raw agent
output or stderr. Long responses are returned with a truncation marker; total
stream volume does not by itself mean the task failed.

Remote Hub MCP is an optional agent connection. The agent sends tool questions
and arguments directly to the Hub MCP endpoint after browser OAuth approval;
coSlash Local does not copy the bearer token into its settings or process
arguments. Each agent manages its own credential storage. Disconnect or switch
the connection in that agent to clear its local OAuth credential; the Hub
checks access on each tool request and denies revoked access.

Pairing a device authorizes personal V4 background sync of local Codex, Claude,
OpenCode, Cursor, Grok, Pi, and Antigravity CLI (`agy`) sessions under the Hub
policy and Local settings.
Eligible activity can upload without a separate preview or approval for each
session. Sync starts by default after pairing or startup with a stored
credential, but uploads require a compatible Hub import plan.
Pi uploads contain one parsed session record per native session. Fork ancestors
remain private capture evidence. Missing or unverifiable ancestry leaves
accounting unavailable; it does not turn inherited usage into new spending.
Runtime process IDs, heartbeat records, and transcript evidence paths remain
local. A verified selected branch can change the uploaded record even when
the transcript itself has not changed.
The first check-in advertises sync capabilities and reports the
normalized Local version, install channel, operating system, and content-free
queue state. A new owner's default Hub policy (version 0) is enough to start.
When the paired Hub supports device diagnostics, subsequent check-ins can also
report the operating-system account name, standard home-relative source roots,
their availability, and aggregate plan selection and defer counts to the device
owner. These diagnostics do not include session names, identifiers or text.
Each check-in reports which agents this install has sessions for. It sends
recent session metadata before content. With a compatible Hub policy, the
default plan is recent activity from the last three days, capped at 30
sessions; older activity is not uploaded automatically. After compatible Hub
and Local versions are available, a user can explicitly start a 30-day,
60-day, or all-history import for one device from Hub Settings. Finite cutoffs
are fixed when the run starts. After completion Local returns to live activity
and does not catch up sessions created while it was offline. The Hub check-in
supplies the current pause, device-off and leave-out policy; if
check-in fails or the policy becomes stale, upload stops. A Hub `device_revoked`
response removes the stored credential and marks this computer disconnected.
`COSLASH_V4_SYNC=0` disables Local auto-sync and stops advertising `sync-v4`;
`COSLASH_SYNC_POLICY=0` stops advertising `sync-policy/1`. Both default on.
`COSLASH_SYNC_METERED=1` and
`COSLASH_SYNC_OFFLINE=1` stop uploads locally. On macOS, low battery uses
`pmset`; on Linux, metered NetworkManager connections and discharging battery
levels are checked when available. On Windows, Local checks native power status
and the preferred Internet connection's WinRT cost: metered, roaming, data-limit
and background-data restrictions pause uploads. Battery below 20% pauses uploads
when running off AC; desktops without a battery and computers on AC keep syncing.
An unavailable connection, unknown network cost or unknown battery state off AC
pauses uploads until the next successful check. The hidden Windows PowerShell
probe has a ten-second timeout (other platforms keep two seconds), and successful
network cost checks are reused for up to 15 seconds between upload guards.
`COSLASH_SYNC_BATTERY_PERCENT` is a local
override for testing. The per-computer pause setting also stops uploads and
retries until resumed. Local has no manual complete-backup action that bypasses
this pause; automatic personal sync does not enable team sharing.

Hub-led device setup sends Local an opaque, expiring launch intent through the
`coslash:` app handoff. Local claims that intent with Hub, then uses the
existing device-authorization poll and saves the returned device credential in
the OS keychain on macOS and Windows, or a private file on Linux.
The browser does not receive the device code,
device credential, or Local API access token. The initial check-in contains
device version, install channel, operating system, capabilities, and empty
content-free queue state; it does not upload a session or enable team sharing.
Hub manages device and sync policy; Local also offers a per-computer pause.

## Hub sync

New session transfer from Local uses personal V4 sync under the paired device's
Hub policy and Local sync settings. Pairing does not authorize workspace
sharing. Personal sync does not create a workspace share link.

V4 uploads contain only parsed session-record artifacts from the verified
local bundle. Separate raw transcript, metadata, exact-change-body,
enrichment, and synthesis artifacts remain in the private local spool.
Parsed records can still contain prompts, commands, source snippets, working
directories, and derived synthesis. Local does not scan these records for
secrets. File-edit paths are sanitized, but that does not redact record
contents. See [the sync consent decision](decisions/personal-hub-sync-consent.md).

Session metadata names the working folder: home-relative (`~/…`) inside the
home folder, and the full path outside it.

This client change removes Local's V3 complete-backup preview and upload path.
It does not change Hub V3 routes, stored backups, revisions, chunks, existing
workspace links, or their current URLs. No V3 data migration or deletion takes
place. The V3 server path remains a compatibility dependency until an owner
chooses a migration or sunset policy and the supported Local-client rollout
window has elapsed.

The local session-family producer and private spool remain in use by V4 sync.
V3 requests and payloads are not redirected to a V4 endpoint.

A session keeps its recorded canonical repository and its verified checkout
associations. Directories without Git evidence remain folders. Local retains
the original working directory when Git moves or removes a linked checkout.

When both sides advertise `worktreeLabels`, Local sends location updates for
eligible local sessions already listed in the personal Hub. Updates include the
recorded directory, verified root, canonical repository, checkout ID and label,
current HEAD, observation time and verification status. Historical associations
can arrive in order after the transcript has synced. The same pause and
leave-out rules apply. SSH session locations stay in Local's library. Team
sharing uses the separately reviewed copy and its permitted display labels.

The library card for an SSH session carries the canonical origin remote when
`git remote get-url origin` succeeds on that host, and its live status from the
Claude or Codex liveness probe listed above. A missing or failed probe shows the
session as Inactive. The portable record itself still omits the origin. If no
bounded repository identity is available, the upload uses the disclosed
working-directory basename and marks the repository local-only; the review
shows that exact fallback before approval.
The source-aware session response may carry a recorded remote working-directory path when no repository identity is available; the library displays it relative to a recognizable home directory when possible, and it remains display metadata rather than raw transcript content.

## Local server

coSlash listens on IPv4 loopback and protects API requests with a new access
token on every start. It rejects unexpected hosts, origins, and cross-site
browser requests. The token is stored in `~/.coslash/token` with current-user
permissions, so other processes running as the same account can still read it
and access coSlash. Do not proxy or forward the port.

## Control and removal

Synthesis is off until you enable and save it in Settings. Disable it there to stop new requests, then delete `~/.coslash/summaries` to remove cached results.

Synthesis accounting starts when the local database is first created. Earlier
summaries have unknown spend, and missing usage or pricing leaves cost coverage
partial or unknown. coSlash prefers a CLI-reported cost when present, including
zero, and otherwise estimates from reported model tokens and local prices.
Neither amount is a vendor invoice. Accounting stays local; it is not added to
portable session revisions, backups, Hub shares, or remote snapshots.

Deleting `summaries/` removes cached results but retains accounting history.
To remove that history, quit coSlash and separately delete
`synthesis-accounting/`. This resets the tracking start on the next launch and
cannot recover earlier spend. If an accounting write may have been lost, the
current process returns an unavailable error (HTTP 503) for cost reads. If the
V2 `accounting_incomplete` marker was stored, that error persists after restart.
Without the marker, a failed invocation-completion write can instead recover
as unknown usage; lost spend cannot be reconstructed. If the accounting store
cannot open at startup, sessions and cached summaries remain available while
cost reads return HTTP 503. An existing zero-byte database can be initialized
as a new store, so startup cannot detect every loss of prior history.

Disabling a remote machine stops refreshes and hides its cards but retains its
normalized last-good cache and any optional helper; it does not change Linux.
**Remove** deletes the local host configuration and cache even if the host is
offline. If cache deletion fails, Local retries it at startup, on each check-in,
and during daily maintenance until it succeeds. Cached data remains locally
until deletion succeeds.
Hub removal attempts to uninstall the helper after saving removal locally.
If uninstall fails, the host stays removed, but the helper can remain on Linux.
Local remove-only leaves the helper installed.

To remove all coSlash data, quit coSlash and delete `~/.coslash` (or your `COSLASH_HOME`). `coslash doctor --json` and **Copy diagnostics** exclude transcript contents, prompts, and session names. The CLI report includes the configured Hub origin, device name and ID, and content-free sync failure codes.

Local search retains up to 8 KiB of prompt/question text per digest entry and
128 KiB per session in the parse cache and search index. This enrichment is
excluded from portable exports and synthesis inputs. SSH search uses only text
already stored in full parsed records and indexes it only from a complete live
view. Search itself makes no model or network requests.
