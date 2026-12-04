# Antigravity

Code: `collector/internal/vendors/agy/`. The package reads local Antigravity CLI (`agy`) and Antigravity Desktop sessions from disk. SSH remote collection and launching, resuming, reviewing, or synthesizing with `agy` are out of scope.

## Storage

- Store roots are `~/.gemini/antigravity-cli` (CLI, `entrypoint: "agy"`) and `~/.gemini/antigravity` (Desktop, `entrypoint: "agy-desktop"`), resolved from `HOME` (or `USERPROFILE` on Windows). `agy` itself has no `AGY_HOME` environment variable; `$AGY_HOME` is a coSlash-only override for tests and isolated stores and restricts scanning to that single directory (`entrypoint: "agy"`). Symlinked store directories are followed. Observed: `agy` 1.5.3 and 1.5.20, 2026-11-30; Antigravity Desktop, 2026-12-03.
- Both CLI and Desktop stores share the same on-disk layout (`conversation_summaries.db`, `brain/<id>/.system_generated/logs/transcript_full.jsonl`, `presence/<id>.lock`) and JSONL step schema. Observed: Antigravity Desktop, 2026-12-03.
- Files on disk per store:
  - `conversation_summaries.db` (shared WAL SQLite index).
  - `brain/<id>/.system_generated/logs/transcript_full.jsonl` (complete mirror transcript).
  - `presence/<id>.lock` (liveness lock file).
  - `conversations/<id>.db` (per-conversation protobuf SQLite database, >= 416 KiB, embedding full request context including private paths) — **never** opened or read.
- Only `conversation_summaries.db` and `brain/<id>/.system_generated/logs/transcript_full.jsonl` are read for session data, plus `presence/<id>.lock` metadata for liveness.
- `chunks/transcript_full/*.jsonl` (~100 KiB rotation chunks) concatenate identically to `transcript_full.jsonl`, and tool spill files `steps/<n>/output.txt` are already embedded inside the JSONL lines, so only `transcript_full.jsonl` is read. Observed: `agy` 1.5.20, 2026-11-30.
- Headless `--output-format stream-json` output is never used as ground truth: `result.usage` is cumulative across resumes and parent streams omit subagent steps. Observed: `agy` 1.5.20, 2026-11-30.
- Existing `agy` files are never modified. `conversation_summaries.db` is opened via `readOnlyDSN` (`mode=ro`, `_query_only=1`, busy timeout; never `immutable=1`, which ignores WAL writes). Opening a WAL SQLite database in `mode=ro` may create `-wal`/`-shm` sidecars on `conversation_summaries.db` that persist after close; sidecars on the index DB are accepted (same compromise as OpenCode, see `docs/vendors/opencode.md`), while `conversations/*.db` are never opened. Observed: `agy` 1.5.3 and 1.5.20, 2026-12-01.
- Index schema columns are probed at runtime. Missing required columns report `"unsupported agy store; update agy or coSlash"` in source health without failing the overall collector run. A conversation without `transcript_full.jsonl` is skipped and counted in diagnostics rather than uploaded index-only (`fullsessionrecord` rejects incomplete details), and one malformed conversation never fails the scan.

## Format quirks

- `conversation_summaries.db` `title` was empty in every observed CLI row (57/57), while Antigravity Desktop rows may populate `title`; session titles come from the first user request and fall back to `row.Title` only when the first user request is empty. Observed: `agy` 1.5.3 and 1.5.20, 2026-11-30; Antigravity Desktop, 2026-12-03.
- While a session runs, its index row can be a placeholder (`step_count = 0`, `last_modified_time = 0001-01-01 00:00:00+00:00`), can stay `RUNNING` after a kill and later reset to `IDLE` with zero values, and can remain a placeholder even when `transcript_full.jsonl` is complete. Never use the index for fingerprinting, liveness, or counts; fingerprint `transcript_full.jsonl` directly. Observed: `agy` 1.5.20, 2026-11-30.
- User input text is wrapped in `<USER_REQUEST>`, `<ADDITIONAL_METADATA>`, and `<USER_SETTINGS_CHANGE>` tags. The parser strips those wrappers to extract the user prompt and mines a fallback model from `USER_SETTINGS_CHANGE` text (for example `... to Gemini 4 Carbon (Medium)`). Observed: `agy` 1.5.3 and 1.5.20, 2026-11-30.
- `agy` 1.5.3 vs 1.5.20 differences: in 1.5.20, `PLANNER_RESPONSE` lines carry `model` with an effort suffix (for example `gemini-4-carbon-medium`, present on 1,552/1,556 observed calls) and free-text `thinking`. In 1.5.3, `PLANNER_RESPONSE` lines lack both `model` and `thinking`, and the model appears only in the first `USER_INPUT` `USER_SETTINGS_CHANGE` block. `thinking` text is never emitted into digests, titles, or commands. Observed: `agy` 1.5.3 and 1.5.20, 2026-11-30 to 2026-12-01.
- Record types and statuses observed in 1.5.20: `USER_INPUT`, `PLANNER_RESPONSE` (`DONE`, `ERROR` with `error`), `GENERIC` (`DONE`, `ERROR`, and `RUNNING` for background tasks `"task id ..."`), `SYSTEM_MESSAGE` (including mid-conversation), and `ERROR_MESSAGE` (`source: SYSTEM` for API errors). Unknown step types are counted without creating digest entries; partial trailing lines are ignored. Observed: `agy` 1.5.20, 2026-12-01.
- JSONL lines are written as steps finish; cancelled steps and any in-flight step at a kill are absent from the file. Unpaired tool calls are marked cancelled if a later planner or user line exists, or in-flight at EOF while the session is live. Parallel tool calls in one `PLANNER_RESPONSE` line receive results in order and pair via a FIFO queue. Observed: `agy` 1.5.20, 2026-11-30.
- Subagents are child conversations (`parent_conversation_id`, `nesting_depth`, `agent_name` in the index) whose transcript begins with `SYSTEM_MESSAGE`. The parent's `invoke_subagent` arguments are `Prompt`, `Role`, and `TypeName` (`TypeName == child agent_name`), providing the child title. Observed: `agy` 1.5.20, 2026-11-30.
- Battle candidates share `battle_id` in the index and travel in one family with their root; `winning_conversation_id` is not exposed as a battle winner flag. Observed: `agy` 1.5.20, 2026-12-01.

## Tokens, model, and cost

- `output_tokens` already **includes** thinking tokens (verified across 1,246/1,246 calls where total generation tokens equal prompt plus `output_tokens`, matching stream-json `total = input + output`). `OutputTokens` equals `output_tokens` directly; never add thinking tokens. Observed: `agy` 1.5.20, 2026-12-01.
- `normalizeModel` strips trailing `-low`, `-medium`, `-high`, and `-xhigh` effort suffixes. Per-call model attribution uses normalized `callUsage.Model` (1.5.20), else `transcript.SettingsModel` (1.5.3), else `agy-unknown`.
- Per-call tokens populate `ModelTokens[model]` with `InputTokens = input`, `OutputTokens = output`, `CacheReadInputTokens = cacheRead`, and cache creation `0`.
- Cost is estimated via `session.AttachCost` against `gemini/gemini-4-{carbon,argon,neon,hydrogen}` entries in `models.json` after normalizing bare `gemini-*` IDs with the `gemini/` prefix; unpriced or `agy-unknown` models record tokens and populate `UnpricedModels`.
- `TokensUnavailable`, `CostUnavailable`, `DetailsIncomplete`, and `UnattributedTokens` are never set on `agy` sessions (`fullsessionrecord` rejects them for non-Pi/Grok agents).

## Liveness

- `presence/<id>.lock` files are never deleted; `agy` holds an `flock` on the lock file only while running. Observed: `agy` 1.5.3 and 1.5.20, 2026-11-30.
- On Linux, liveness reads `/proc/locks` without ever acquiring a lock itself and matches held `FLOCK` entries (`FLOCK ... <maj>:<min>:<inode>`, where `maj:min` are hexadecimal) by device and inode against `presence/<id>.lock`.
- On other operating systems, liveness falls back to recent `transcript_full.jsonl` activity.

## Resume and launch

- Launch, resume, review, directed handoff destination, and synthesis backend execution are unsupported for `agy` (`agent: "agy"`, label `Antigravity`, badge `AG`; see `docs/decisions/personal-hub-sync-consent.md` for Hub sync). Local UI hides launch and resume controls on `agy` sessions while keeping `Copy handoff`, and CLI commands accept `agy:<session>` only as a read-only source.
