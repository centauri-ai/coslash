# Claude Code

Code: `collector/internal/vendors/claude/`. This package reads Claude Code CLI, background, Desktop, and Dynamic Workflow transcripts from `~/.claude`.

## Storage

- Root transcripts are `~/.claude/projects/<cwd-slug>/<session-uuid>.jsonl`. The slug is lossy, so `cwd` comes from the rows, not from the directory name.
- Task and Agent subagents are `<cwd-slug>/<root-uuid>/subagents/agent-<id>.jsonl`. Each one has an `agent-<id>.meta.json` beside it with `description`, `agentType`, and `toolUseId`.
- Dynamic Workflow agents are `<root-uuid>/subagents/workflows/<run-id>/agent-<id>.jsonl`. The same run directory also holds `journal.jsonl` and other non-agent JSONL files, which discovery must skip.
- The workflow state file is in a different tree: `<root-uuid>/workflows/<run-id>.json`, not under `subagents/`. Labels and lifecycle come from its `workflowProgress`, keyed by `agentId`.
- Live state is in `~/.claude/sessions/*.json` (each file names a `pid`, which coSlash validates). Background jobs are in `~/.claude/jobs/<id>/state.json`.
- Claude Desktop titles are outside `~/.claude`: `<UserConfigDir>/Claude/claude-code-sessions/<a>/<b>/*.json`, joined by `cliSessionId`. This is `~/Library/Application Support` on macOS and `%APPDATA%` on Windows (`metadata_test.go` `TestLoadMetadataUsesUserConfigDirectory`).
- Claude Desktop SSH workspaces leave a Mac-side mirror at `projects/ssh-<uuid>/<uuid>.jsonl`. The same session also exists on the SSH host.
- On Windows, the same session UUID can occur under two project slugs. coSlash keeps the root with the newest mtime. If the mtimes are equal, it keeps the lexically first path (`TestParseFilesDeduplicatesRootsBySessionID`).

## Format quirks

- Claude Desktop worktree opening prompts can be content arrays with an image, an injected `<system-reminder>` text block, then the user's text. The first text block is therefore not necessarily the user's prompt; later prompts can still be plain strings. Evidence supplied for this parser change: vendor version unknown, 2026-11-04 (`TestWorktreeOpeningPromptStartsTimeline`). Prompt recovery changes parsed content, so `ParserVersion` moved to `claude-7`.
- Background re-home: Claude Code copies a terminal session to a new file with a new session UUID 30 s to 3 min after start. The copy keeps every row `uuid`, `message.id`, and `timestamp`, and adds `sessionKind: "bg"`. Without a fix, one conversation shows as two cards. Observed: 2.1.233 to 2.1.234, 2026-08-18, c2e572d5.
- `sessionKind: "bg"` alone does not identify a copy. Some sessions are background from birth and share no rows with other files. The real signal is row-uuid containment plus the `bg` tag on the successor. Observed: 2.1.234, 2026-08-18, c2e572d5.
- Containment must use only rows that carry `message`. The predecessor can keep a trailing `system`/`informational` row that the copy never takes, so all-row containment fails. Observed: unknown, 2026-08-28, c2e572d5.
- Equal conversation-row sets must also collapse. This occurs when the copy lands before the next turn, or when its only new turn has no usage. coSlash orders equal sets by total row count. Observed: unknown, 2026-08-28, c2e572d5.
- A re-home supersedes only the closest root that it contains. If it took every contained root, it would remove the ancestor of a deliberate `claude --resume` branch. Observed: unknown, 2026-08-28, c2e572d5.
- The re-home does not copy the `subagents/` directory. Child transcripts stay keyed to the old UUID, so coSlash re-points them to the surviving root. The survivor copied the `tool_use` rows, so spawn keys still match. Observed: unknown, 2026-08-31, a8a7beb7.
- Tradeoff: if a future Claude Code version stops writing the `bg` tag on re-homes, duplicate cards come back. Observed: unknown, 2026-08-28, c2e572d5.
- Fork and resume copies repeat the parent rows verbatim, usage included. Token ownership goes to the upstream file by `message.id` containment, then file birthtime, then id count. An unresolved tie keeps full usage on both sides, so the failure mode is over-count, never under-count (`fork.go`). Observed: unknown, 2026-07-31, 10d4b6ab.
- File birthtime exists only on darwin `Stat_t`. Other platforms fall back to mtime for fork ordering. Observed: n/a, 2026-08-04, 121adb2a.
- Streamed assistant rows repeat the same `message.id` with usage. coSlash counts usage once per id. Rows with model `<synthetic>` carry no billable usage and are skipped. Observed: unknown, 2026-07-31, 10d4b6ab.
- Usage can report cache writes as tiered `cache_creation.ephemeral_1h/5m` or only as an untiered `cache_creation_input_tokens` total. coSlash adds the untiered remainder to the 5 m bucket (`types.go` `untieredCacheCreation`). Observed: unknown, 2026-07-31, 10d4b6ab.
- An interrupted turn has no end marker. Claude Code injects a user row that starts with `[Request interrupted by user`, and coSlash uses it to close the turn. Observed: unknown, 2026-07-31, 10d4b6ab.
- `stop_reason` values `tool_use` and `pause_turn` do not end a turn. Any other assistant `stop_reason` ends it and supplies the recap text. Observed: unknown, 2026-07-31, 10d4b6ab.
- A `pr-link` row is written also for a PR that the session only viewed or pushed to, so it is ignored. A created PR is a non-error `tool_result` of a `Bash` call that matches `session.IsPullRequestCreate`, or of a tool named `mcp__<server>__create_pull_request`, with the URL in the result content. A subagent transcript is its own session, and its links merge into every ancestor during composition. Observed: unknown, 2026-10-26, `TestPullRequestLinksComeFromSuccessfulCreates`.
- PR links change the parsed content, so `ParserVersion` moved to `claude-5`.
- A user prompt can start with a `<system-reminder>` block and then continue with the actual request in the same string or text block. coSlash removes complete leading reminder blocks and keeps the request; reminder-only, unclosed, meta, and compaction messages remain excluded. Observed: 2.1.317, 2026-11-05 (`TestReminderPrefixedPromptRetainsAssistantRecap`). `ParserVersion` is `claude-8` so earlier cached sessions are reparsed; corrected parsed-content revisions let eligible sessions sync again without a transcript edit.
- A subagent transcript opens mid-turn. Its task prompt is a meta row, so coSlash starts every child in turn. A forked skill has no other prompt row. Observed: unknown, 2026-08-07, b9107999.
- `gitBranch` is `HEAD` on a detached checkout. coSlash ignores that value and keeps the last real branch. Observed: unknown, 2026-07-31, 10d4b6ab.
- Dynamic Workflow agent `.meta.json` files have only `agentType: "workflow-subagent"` and `spawnDepth`. They have no `description` or `toolUseId`, so names must come from the workflow state file. Observed: 2.1.220, 2026-07-29, 10d4b6ab.
- The workflow state file is written once when the run stops. A run killed mid-flight leaves its agents on `state: "progress"` forever. coSlash reports such agents as aborted when the run has a `durationMs` (`workflow.go`). Observed: unknown, 2026-07-29, 10d4b6ab.
- An approved `ExitPlanMode` result carries the plan in `toolUseResult.plan` and the plan file in `filePath`. That `filePath` is not a code edit. Rejected exits carry no plan. Observed: unknown, 2026-09-23, 6683e2d9.
- `toolUseResult.type` is a string only for some tools; `Write` uses `create` or `update`. The `Artifact` tool writes an object there (`url`, `release`, optional `latest`). coSlash reads an object-valued `type` as empty, so it is valid and never marks a created file; other non-string values are invalid (`TestArtifactResultTypeObjectIsValidAndNotAnEdit`, `TestUnsupportedToolResultTypeShapesAreInvalid`). Observed: 2.1.309, 2026-11-03.
- Waiting on a tool permission prompt comes from Claude Code itself: it writes `status: "waiting"` to `~/.claude/sessions/*.json`. Only an unanswered `AskUserQuestion` comes from the transcript. Observed: unknown, 2026-08-18, 5f9b7ff0.
- A live session file with `status: "idle"` and a `statusUpdatedAt` older than 1 hour is ignored, even when the pid is alive (`metadata.go` `idleStatusTTL`). The reason is not recorded. Observed: unknown, 2026-07-31, 10d4b6ab.
- A Claude Desktop SSH session appears twice: once from the Mac-side mirror and once from the SSH host. coSlash marks the mirror only when the directory is `ssh-<uuid>` and the file is `<uuid>.jsonl` with a valid UUID. The list hides the mirror only when the matching SSH card exists. Observed: unknown, 2026-09-28, ab523a36.
- The mirror flag must survive root deduplication. If an ordinary root with the same UUID wins the mtime tie-break, it keeps the mirror identity (`TestCollectPreservesDesktopSSHMirrorIdentityAcrossDuplicateRoots`). Observed: unknown, 2026-10-02, 8c77ed5c.

## Command outputs

- A `tool_use` block with `input.command` pairs with the `tool_result` block whose `tool_use_id` equals its `id`. The result `content` is a string or an array of text blocks, and an `is_error` result is still an output. A command without a result has no output. Subagent transcripts use the same pairing, so subagent commands carry outputs too. `CommandLog.NoteCall` and `AttachOutput` hold the pairing, and `session.TruncateOutput` applies the 16 KiB cap. Observed: 2.1.309, 2026-10-23.
- A large result is not inline. Claude Code saves the full text to `<session-dir>/tool-results/<id>.txt` and the `tool_result` content becomes `<persisted-output>\nOutput too large (36.1KB). Full output saved to: <absolute path>\n\nPreview (first 2KB):\n<preview>\n...\n</persisted-output>`. The path uses the home directory of the machine that ran Claude Code. Observed: 2.1.309, 2026-10-23. Subagent transcripts were not observed to use it; coSlash resolves their wrappers in the parent session's `tool-results` directory.
- coSlash ignores the directory prefix of that path and accepts only `<this session's directory name>/tool-results/<plain name>`. The output is then the file's text, cut by the 16 KiB rule (`persisted.go`). A refused, link, or unreadable file gives the preview text with the header line dropped, and a wrapper of unknown shape loses its `Full output saved to:` line, so the absolute path never enters a record. A parse that used a preview is not stored in the parse cache. The complete backup freezes each referenced file as a `text/plain` raw sidecar, and `LocalSourceRevisions` fingerprints the `tool-results` directory.
- Command outputs change the parsed content, so `ParserVersion` moved to `claude-3`. Cached parses from earlier versions have no outputs or only the wrapper.

## Skills

- Native `Skill` calls name the skill in `input.skill`. Successful `tool_result` blocks join by `tool_use_id`; `toolUseResult.success: false` also rejects a load. The launch acknowledgement is not the instruction body. Following `isMeta` user rows link through `sourceToolUseID` and begin with `Base directory for this skill: <directory>`. coSlash keeps the captured text after that header and its separating blank line. Evidence supplied for this parser change: vendor version unknown, 2026-10-27 (`TestSkillsNativeCapturedBodies`).
- Direct slash commands use the next skill instruction meta row as load evidence. Forked skill children can start with that row alone; their fallback name comes from its base directory, and their skills remain on the child session. Existing prompt and lineage handling stays in effect (`TestSkillsSlashAndForkedChild`).
- Successful `Read` calls on `SKILL.md` use captured `toolUseResult.file.content` when present, otherwise the captured result with Read line-number prefixes removed. Bash recognition is deliberately limited to a standalone `cat` of one `SKILL.md` path, optionally quoted or preceded by `--`. Listings, writes, mentions, failed calls and unfinished calls are not loads. Compound shell commands are not interpreted. A persisted-output wrapper without inline file content records unknown content as an empty string; coSlash never opens the current skill file to reconstruct history (`TestSkillsCapturedFileReads`, `TestSkillsIgnoreUnsuccessfulAndNonLoads`).
- Skills retain observation order and deduplicate only exact name/content pairs through `session.SkillLog`. A later body with the same name remains a separate entry. The same parser serves frozen sources, child transcripts and the parse cache (`TestSkillsBackupFamilyAndCache`). `ParserVersion` is `claude-6` for this change.

## Resume and launch

- Resume is `claude --resume <uuid>`. Start fresh passes the handoff with `--append-system-prompt-file <path>` and never with `--resume`.
- Claude Code turns transcript saving off when it inherits `CLAUDE_CODE_CHILD_SESSION`. A session launched from an app that started inside Claude Code then never appears in coSlash. Launches remove the marker list in `agentexec/env.go`, and the interactive command also runs `unset CLAUDE_CODE_CHILD_SESSION`. Observed: 2.1.284, 2026-09-28, ab8ead40, 199b4013.
- Remove markers by exact name, never by prefix. `CLAUDE_CODE_USE_FOUNDRY` and credential variables share the `CLAUDE_CODE_` prefix (ab8ead40).
- `CLAUDE_CODE_MESSAGING_TOKEN` is a token for the parent session. This is a second reason to keep it out of launched agents (ab8ead40).
- On SSH hosts, a non-interactive SSH command does not read `.bashrc`. Remote launches prepend `$HOME/.local/bin` to `PATH` and source `~/.agent-keys.sh` when it exists. Observed: unknown, 2026-09-22, 60375cea.
- Synthesis uses `-p --tools "" --safe-mode --no-session-persistence` (`synthesis/runner.go`). `--no-session-persistence` keeps synthesis runs out of `~/.claude/projects`, so they do not show as sessions.
- Review uses `--permission-mode plan --safe-mode --restricted --strict-mcp-config --tools Read,Glob,Grep` (`launch/launch.go`).
- Linux sends use print/stream-JSON with safe/restricted mode, strict empty MCP configuration, `dontAsk`, and no permission prompt handler. Read-only exposes Read/Glob/Grep; explicit workspace-write adds Edit/Write. Claude Code 2.1.308 was verified to append Markdown findings and return a session UUID on Linux amd64, 2026-11-10. A local mock provider also verified that restricted Write allows an inside-directory file, denies outside-directory and symlink-escape files, and cannot write with the read-only tool set. The blanket Edit/Write allowlist does not override the restricted directory boundary. Result `permission_denials` override a nominal success (`launch/headless.go`). See the [restricted-mode contract](https://code.claude.com/docs/en/cli-reference).

## Open questions

- SSH Claude sessions have no full-session records, so the inspector shows only the bounded summary. Only Codex has complete remote records today.
- It is not known if a launched Claude uses an inherited `CLAUDE_CODE_SESSION_ID` for its own tools.
- It is not known why Claude Code leaves idle live session files with a live pid, which is the case the 1-hour TTL handles.
- The compaction seed keeps only sections 1, 7, 8, and 9 of the compact summary (`seed.go`). The source of that numbering is not recorded.

## Agent-launched root workers

Claude Desktop worker transcript rows can carry both `isSidechain: true` and a nonempty top-level `agentId` (vendor version unknown; supplied transcript analysis, 2026-12-01). Local marks these as `AgentWorker` only when both occur on the same row. The flag survives the Claude parse cache and cloning, remains outside portable records and revisions, and lets the on-device archetype exclude workers without hiding ordinary session cards (`TestWorkerRequiresSidechainAndAgentID`). `ParserVersion` is `claude-10`.

## Local browser analytics

Recognized MCP browser operations contribute a local `BrowserUse` marker; prompts, quoted examples, comments, web searches, and tool discovery do not. The marker is cached separately from API JSON and excluded from portable revisions. Native call fixtures use vendor version unknown, 2026-12-01; see the browser tests beside the parser. Browser operations are observed attempts, not proof that a check succeeded.
