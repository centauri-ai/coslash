# Implementation notes

This file holds context that the source tree does not show: who owns what, which layer can do what, and which shortcuts are deliberate. For the decisions behind these rules, read [`docs/decisions/README.md`](decisions/README.md). Do not copy a compromise below as a pattern for new code.

## Source layout

Package and directory level only. Each line names what the unit owns.

### Collector commands (`collector/cmd`)

- `coslash` - the local binary: HTTP server, API routes, CLI subcommands (`sessions`, `send`, `review`, `doctor`, and more), startup, token, and runtime discovery.
- `coslash-helper` - the Linux SSH collection helper entry point. It is embedded in release builds.
- `coslash-sandbox` - the [sandbox collector](sandbox.md). It uploads a short-lived sandbox's sessions to Hub with a run credential, or exports them for a launcher, and reuses Local capture and v4 packaging.
- `synthetic-home` - a test tool that generates a synthetic agent home for integration and scale runs. It is never part of a release build.

### Collector internal packages (`collector/internal`)

- `archetype` - pure on-device usage profiles and AMBTI scoring. `classes.go` owns the shell-command classification table; MCP browser tools remain outside this signal.
- `agentexec` - child-process environment for launched agents, including removal of parent session markers and Windows shims.
- `atomicfile` - file replacement that a reader or a crash sees as either the old or the complete new content.
- `backgroundexec` - child processes without a console window when Local runs detached on Windows.
- `collector` - local session collection across all vendor packages and composition with remote facts.
- `diagnostics` - content-free readiness checks for `coslash doctor` and the diagnostics dialog.
- `directedhandoff` - store and state tracking for a handoff addressed to a target session.
- `fullsessionexport` - client envelope for the additive full-session v2 upload.
- `fullsessionrecord` - adapter from the private parser model to the public `full-session-record/v1`.
- `grokcli` - Grok CLI location and private Grok home preparation.
- `handoff` - canonical Markdown context passed between agent sessions.
- `httpsec` - the loopback request guard and security headers.
- `inventory` - the stat-only inventory of local agent roots that feeds the pairing summary and the sync discovery plan.
- `hubclient` - Hub discovery, pairing, destination, upload, status, and credential storage.
- `launch` - terminal launches (resume, start fresh, send) and headless review processes per OS.
- `machineid` - the platform machine ID that Local sends to Hub when it pairs and checks in.
- `remote` - the Mac side of SSH collection: manager, helper lifecycle, SFTP fallback, cache, and health.
- `remotefacts` - transport-independent remote family facts used by composition.
- `remotehelper` - the Linux-side collector logic that the helper runs.
- `remoteinstall` - one-time helper activation on the remote host.
- `remoteprotocol` - the bounded NDJSON collection protocol and its validation.
- `review` - review requests, keys, and prompt construction for local and remote reviews.
- `session` - the private session model, exact detail, local revisions, and file-change IDs.
- `sessionbackupproducer` - frozen complete Codex backups and restart-safe spools.
- `sessionexport` - allow-listed mapping from the private model to `session-snapshot/v1`.
- `settings` - `settings.json` schema, validation, defaults, and SSH destination parsing.
- `syncv4` - personal Hub sync: discovery, the durable upload queue, transfer, check-in, and Hub commands. The contract is in its `README.md`.
- `synthesis` - synthesis scheduling, prompt construction, CLI runners, results, and cost accounting.
- `vendors` - shared source scanning, plus one subpackage per agent: `claude`, `codex`, `cursor`, `grok`, `opencode`, `pi`. Each subpackage owns read-only parsing, discovery, and liveness for that agent. Vendor behavior notes are in [`docs/vendors/`](vendors/).
- `web` - serves the frontend assets embedded in the binary.
- `windowsprivate`, `winfolders`, `winprocess` - Windows-only private file access, known folders, and process queries.
- `windowstest` - Windows ACL helpers for tests.

### Collector public contracts

- `collector/snapshot/v1` - `session-snapshot/v1`, the metadata-only portable record.
- `collector/fullsession/v1` - `full-session-record/v1`, one complete parsed revision.
- `collector/sessionbackup/v1` - `session-backup/v1`, one complete logical family backup.
- `collector/scripts` - smoke tests, branch install scripts, the source version script, the Windows helper scripts, and the model price table filter.

### Frontend (`frontend/src`)

- `components/ui` - shared UI primitives (Radix and shadcn based).
- `lib` - app-wide helpers (theme, class names).
- `pages/coslash` - the coSlash app: `components` for views and dialogs, `features/sync` for Hub sync status, `hooks` for data loading, and `lib` for product logic (identity, grouping, search, API client).
- `styles` - base stylesheet and design tokens.

### Plugins (`plugins/coslash`)

- The Claude Code and Codex plugin manifests, the remote Hub MCP server in `.mcp.json`, and the `skills` (`handoff`, `hub`, `sessions`). The skills call the `coslash` CLI.

## Boundary rules

Area rules are in [`collector/AGENTS.md`](../collector/AGENTS.md) and [`frontend/AGENTS.md`](../frontend/AGENTS.md). The rules below cover the boundaries between layers.

- Vendor packages only read agent data. They never repair, migrate, or write vendor files. The Pi parser avoids the Pi loader for this reason. The exceptions are the managed OpenCode plugin and Pi extension, which coSlash installs into vendor configuration directories.
- `session.Session` is not a wire type. Data that leaves the process for Hub or for a portable record goes through `sessionexport`, `fullsessionrecord`, or `sessionbackupproducer`. The Hub client never parses transcripts and never re-serializes reviewed bytes.
- The collector enforces privacy, eligibility, and consent. The frontend shows API-owned labels and states. It never decides what is safe to share.
- The Mac owns settings, cache, composition, and health for remote sources. The helper keeps nothing between runs. `remotefacts` stays separate from the SSH protocol so composition does not depend on the transport.
- `cmd/coslash` is the only place that registers HTTP routes. Every route goes through `httpsec`.
- Windows-only system calls stay in the `win*` and `windowsprivate` packages or in `_windows.go` files.
- Plugin skills parse the output of the `coslash` CLI. A change to CLI output or flags is a contract change for the skills.
- Every load, refresh, save, migration and delete of the Hub agent CLI credential runs under the lock in `collector/cmd/coslash/hub_auth_lock.go`. Hub revokes a token family when a refresh token is replayed. Browser approval polling stays outside the lock. A login saves only if no later login or logout advanced the lock file's revision. `coslash hub auth status --json` and its exit codes are a CLI contract ([`docs/hub-cli.md`](hub-cli.md)).

## Intentional compromises

Each item names the trigger that justifies a real fix.

- **Oversized handoffs drop only the timeline.** When a handoff exceeds 64 KiB, coSlash omits the timeline. Other oversized sections still fail at launch (`ponytail:` comment in `collector/internal/handoff` and `frontend/src/pages/coslash/lib/handoff.ts`, 741b3a39). Upgrade trigger: a report of a handoff that still fails after timeline omission.
- **Local Codex handoffs reach Codex through argv.** The local launch expands the handoff file into `-c developer_instructions=...` on macOS and Windows. The remote fix (27a5495d) moved remote launches to a private profile file and did not change local launches. The JSON-encoded handoff can be several times the 64 KiB input limit. Upgrade trigger: a failed large local Codex handoff, or a need to hide handoffs from other local users. The remote profile-file approach in `collector/internal/launch` is the reference fix.
- **One SSH source.** The first release supports one remote host. Upgrade trigger: a confirmed need for more than one remote host. [`docs/current-product-baseline.md`](current-product-baseline.md) lists this as deferred.
- **SSH destination is an alias or `user@host` only.** Ports, IPv6, and ProxyJump stay in the SSH configuration of the user (comment in `collector/internal/settings`). Upgrade trigger: users who cannot express a host in their SSH configuration.
- **Portable snapshot v1 is metadata-only.** Titles, summaries, digests, todos, and commit subjects stay on the device until a separately reviewed product contract adds safe derived fields (comment in `collector/internal/sessionexport`, eb6e2ca5).
- **Complete backup v1 supports Codex over local and SSH, plus local Claude, OpenCode, Cursor, Grok, and Pi.** Unsupported source/agent pairs return `complete_backup_unsupported` (`collector/internal/sessionbackupproducer/README.md`). Pi forks are independent roots; ancestor transcripts remain private evidence. Personal V4 sync sends only parsed records ([`docs/data-and-privacy.md`](data-and-privacy.md)).
- **Legacy routes and caches remain.** `GET /api/hub/full-session-preview`, `POST /api/hub/full-session-shares`, the path-based `/api/diff` form, and `remotes/<source-id>/snapshot.json` stay for older clients ([`docs/current-product-baseline.md`](current-product-baseline.md)). The normal UI does not use them.
- **Claude fork usage ties keep usage on both sides.** When ownership of forked rows cannot be resolved, coSlash counts the usage twice instead of dropping tokens (comment in `collector/internal/vendors/claude`). Upgrade trigger: Claude Code records fork ownership.
- **Untested Pi releases stay enabled.** Diagnostics warn for a stable Pi release that is not in the tested list, but runtime integration and launch continue (`collector/internal/diagnostics`). Add a release to the list after a regression pass on that release.
- **Remote removal works offline.** Remove deletes local configuration and cache even when the host is offline. Hub removal attempts a bounded helper uninstall after committing removal; Local remove-only leaves the helper installed ([`docs/data-and-privacy.md`](data-and-privacy.md)).
- **Grok reviews on Windows have no filesystem boundary.** The Grok sandbox does not enforce one on Windows. coSlash restricts tools and warns the user ([`docs/data-and-privacy.md`](data-and-privacy.md)). Upgrade trigger: a Grok release that enforces the sandbox on Windows.
- **A Hub CLI crash after token rotation can require a new login.** If coslash stops after Hub rotates the refresh token but before the new token is saved, the saved refresh token is already spent. `coslash hub auth status` reports `login_required` or `save_failed`. Upgrade trigger: reports of repeated logins after interrupted commands. Do not weaken Hub replay detection to hide this.
- **Accounting loss is not always detectable.** An existing zero-byte accounting database initializes as a new store without an unavailable response ([`docs/current-product-baseline.md`](current-product-baseline.md)).
