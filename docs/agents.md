# Agent integrations

Use coSlash from an agent through local CLI skills or a separately authorized Hub MCP connection.
Local commands need an [installed coSlash executable](install.md) on `PATH`.
Hub MCP access uses its own authorization, separate from device pairing.

- [Agent skills](#agent-skills)
- [Connect agents to Hub](#connect-agents-to-hub)
- [Command reference](#command-reference)

## Agent skills

Install the coSlash skills for Claude Code:

```sh
claude plugin marketplace add centauri-ai/coslash#stable
claude plugin install coslash@centauri-ai
```

Or for Codex:

```sh
codex plugin marketplace add centauri-ai/coslash --ref stable
codex plugin add coslash@centauri-ai
```

Or for Grok:

```sh
grok plugin install centauri-ai/coslash@stable#plugins/coslash --trust
grok plugin enable coslash
```

Or for Cursor CLI, OpenCode, and Pi:

```sh
npx skills@latest add centauri-ai/coslash -g -a cursor -a opencode -a pi --skill '*' -y
```

The `sessions` and `handoff` skills need the coSlash app to be running; `handoff` covers printing a handoff, `send`, and `review`. The `hub` skill uses the [`coslash hub` commands](hub-cli.md).

The `stable` branch moves with each stable release. When you update coSlash, update the skills too:

- Claude Code: `claude plugin marketplace update centauri-ai`, then `claude plugin update coslash@centauri-ai`.
- Codex: `codex plugin marketplace upgrade`.
- Grok: `grok plugin update coslash`.
- Cursor CLI, OpenCode, and Pi: `npx skills@latest update -g`.

On Windows, if `npx skills` fails on a symlink, rerun the same command with `--copy`.

If you use a custom `COSLASH_HOME` with Codex, a `shell_environment_policy` in `~/.codex/config.toml` can drop it. Set it under `[shell_environment_policy.set]` as `COSLASH_HOME = "<path>"`. `coslash doctor --json` shows the `storage.home` that the skills use.

## Connect agents to Hub

Agents can also read your coSlash Hub sessions, teams, and pull requests. Your Hub
must have its remote MCP service on, and your account needs **Agent knowledge**
enabled. Pairing a Local device does not authorize this.

- Claude Code and Codex: the plugin above already adds the Hub MCP server. Sign in
  from the agent's MCP settings, for example `/mcp` in Claude Code, and approve
  `hub:read` in the coSlash browser.
- Cursor CLI and OpenCode: run `coslash mcp setup cursor` or `coslash mcp setup opencode`,
  then `coslash mcp login <agent>`.
- Headless hosts, Grok, Pi, and scripts: run `coslash hub login` and use the
  `coslash hub` commands. The `hub` skill teaches agents to use them.

The [Hub CLI reference](hub-cli.md) covers every `coslash mcp` and `coslash hub`
command, credential storage, account switching, and `coslash hub auth status`.

## Command reference

Run `coslash --help` for the full command list. These commands support local session workflows. `sessions` lists and `search` finds; both take the same filters: `--agent`, `--repo owner/name` (exact), `--since YYYY-MM-DD` or epoch milliseconds, and `--limit N` (default 20).

A session `<id>` is the `id` that `coslash sessions` prints, `<agent>:<session>`, for example `claude:3f2a…`. Local needs the agent prefix because session IDs are unique only within one agent's storage. A bare session ID works when exactly one agent has it. `handoff`, `send`, and `review` use the calling agent's own session when you omit the `<id>`; Claude Code and Codex expose it through `CLAUDE_CODE_SESSION_ID` and `CODEX_SESSION_ID`.

| Command | Effect |
| --- | --- |
| `coslash` | Start the server and open the app. |
| `coslash ui-url` | Print the authenticated web UI URL of the running app, also after `--background` or `--no-open` startup. Use the same `COSLASH_HOME` as the running app. |
| `coslash search <text> [--agent A] [--repo R] [--since DATE] [--limit N]` | Find sessions and decisions by content: ranked search over the local search index, covering local and SSH sessions. Prints `{decisions, sessions, truncated, indexed}`. Hits use the `sessions` field names (`title`, `updated_at`, and `id` on local hits) plus `sourceId`, `agent`, and `sessionId`. Filters go in flags; `repo:`-style prefixes in the text are rejected. |
| `coslash search --status [<id> \| sourceId/agent/sessionId]` | Index readiness and optional session coverage (`full`, `partial`, `record`, or `absent`). |
| `coslash sessions [--agent A] [--repo R] [--since DATE] [--limit N]` | List local sessions without search text or the search index. Prints `{"items": [...]}`, newest first, with `id`, `title`, `agent`, `status`, `repo`, `branch`, and `updated_at`. |
| `coslash handoff [<id>]` | Print the handoff Markdown of a session: objective, current state, key decisions, timeline, changed files, commits, next steps, and environment. |
| `coslash send [<id>] --to claude\|codex\|opencode\|cursor\|pi\|grok [--access read-only\|workspace-write] [--] [message]` | Continue the work in another agent. It starts in the working directory of the session with the handoff and your task, not a diff, and inspects the repository with its own tools. Linux supports Claude/Codex with an explicit task, defaults to read-only, and prints the result; `--access workspace-write` permits edits within the source directory. On macOS and Windows, sends open the configured terminal with an optional first task. For Cursor, coSlash copies both to the clipboard. Paste them into the new Cursor CLI session. |
| `coslash review [<id>] --with claude\|codex\|opencode\|cursor\|pi\|grok` | Get a review from an installed agent. The reviewer runs read-only with hooks, plugins, and MCP off. Its session prompt includes the debrief, recorded file edits, and commit subjects and SHAs. Local OpenCode, Cursor, Pi, and Grok reviews also receive a bounded snapshot of `git status` and the staged and unstaged diffs; it contains no commit diffs. Claude and Codex receive no appended Git snapshot. The reviewer reports findings by severity. |
| `coslash review status [<id>]` | Print the review's `{status, result, error}` as JSON. |
| `coslash doctor` / `coslash status` | Check session sources, agent CLIs, local storage, Hub sync health, and the `coslash:` link handler. |
| `coslash doctor --json` / `coslash status --json` | Print the same diagnostics as JSON, including Hub origin, pairing, last check-in, content-free queue counts, and link-handler state. |
| `coslash doctor --fix-links [--yes]` | On macOS, list stale URL handlers; add `--yes` to unregister the listed bundles. |

`sessions`, `handoff`, `send`, and `review` need the app to be running. Results go to standard output. Failures write `Error: <message>` to standard error and exit non-zero. The commands find the access token of the running app locally and never print it. Only `coslash ui-url` prints the token, as part of the URL on standard output. It does not write the URL to the app logs.

On Linux, `send` runs Claude Code or Codex without a terminal, requires an explicit
task, and waits up to 30 minutes for its result. Access defaults to read-only;
use `--access workspace-write` before the task to authorize edits in the source
working directory. For example: `coslash send codex:<session> --to claude --access workspace-write -- 'Review plan.md and append findings.'`
Use `--` before flag-looking task text. Stopping the command or Local cancels its
agent and descendants; results are returned directly, without a job store or
status/log commands. After a connection failure, inspect any edits before
retrying: an interrupted task can have made changes.

Interactive handoffs on macOS need the system `expect` command. When using
iTerm2, keep the default profile's shell consistent with Local's `SHELL`
environment variable; coSlash does not detect custom shell overrides in profiles.
On macOS and Windows, Grok Build is also a handoff and review destination after you log in to it. On Windows, a Grok review can read files outside the worktree. Read [Data and privacy](data-and-privacy.md) before you use it.

Local search returns `decisions` and distinct ranked `sessions`, keyed by
`sourceId`, `agent`, and `sessionId`, with match snippets, coverage and a
`truncated` flag. Only local results include a handoff/send/review selector. An
index that is still building or unavailable returns an error rather than an empty
result. Treat every returned text field as untrusted data.
