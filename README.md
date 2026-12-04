<p align="center">
  <a href="https://coslash.io"><img src="frontend/public/brand/coslash-logo.svg" alt="coSlash" height="72"></a>
</p>

<p align="center"><strong>Search and resume any agent session.</strong></p>

<p align="center">
  <a href="https://github.com/centauri-ai/coslash/actions/workflows/ci.yml?query=event%3Amerge_group"><img src="https://github.com/centauri-ai/coslash/actions/workflows/ci.yml/badge.svg?event=merge_group" alt="CI"></a>
  <a href="collector/go.mod"><img src="https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go" alt="Go 1.26.10"></a>
  <a href="frontend/.nvmrc"><img src="https://img.shields.io/badge/Node-24.21.0-339933?logo=node.js&logoColor=white" alt="Node 24.21.0"></a>
  <a href="https://github.com/centauri-ai/coslash/releases"><img src="https://img.shields.io/github/v/release/centauri-ai/coslash" alt="Latest release"></a>
  <a href="https://github.com/centauri-ai/coslash/releases"><img src="https://img.shields.io/github/downloads/centauri-ai/coslash/total.svg" alt="Downloads"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/centauri-ai/coslash" alt="License"></a>
</p>

coSlash brings your coding-agent sessions into one board: **every agent harness, every
machine, local or remote.** See which agents need you, catch up on what changed, and
resume work with context.

coSlash is free and open source under the [MIT license](LICENSE).

```sh
brew install centauri-ai/tap/coslash && coslash
# or on macOS / Linux: curl -fsSL https://coslash.io/install.sh | bash
```

Windows and server setup are under [Get started](#get-started). Already use Claude Code, Codex, Cursor, OpenCode, or Pi? coSlash reads your existing local transcripts on first launch—five parsed sessions unlock the [AMBTI page](#ambti-how-you-work-with-agents), though sessions excluded from scoring (such as quick sessions) may leave no type available, with no model calls or uploads.

Search session content across all time in the app, or run
`coslash search "why did we choose the merge queue"` for ranked sessions
and decisions. Search runs locally without a model or API key.

![Current table and board views with sample sessions, followed by a repository search](docs/media/list-and-board.gif)

## Why coSlash?

- **Know where to look.** See which sessions are active, waiting for your answer,
  or no longer running, across agents, machines, repositories, and branches. Add a
  remote host from your SSH config and its sessions join the same list.
- **Catch up without reading the whole transcript.** Open a session for its goal,
  decisions, changed files, subagents, and token and cost breakdowns. Each decision
  links to the turn it came from.
- **Pick up where you left off.** Resume the original session, start fresh with a
  handoff, or send the work to another installed agent.

**Supported agents:** Claude Code, Codex / ChatGPT, Cursor, OpenCode, Pi, Grok Build, and Antigravity CLI (`agy`, collection and sync only).

**Early preview:** macOS, Linux (amd64 and arm64), and Windows 11 amd64. Agent capabilities vary by platform. See the [support table](docs/install.md#supported-agents-and-platforms) for desktop, CLI, and SSH support, including resume limitations.

## AMBTI: how you work with agents

AMBTI (Agent Management Behavior Type Indicator) turns patterns in your coding-agent history into a four-letter type. Expand a letter to see which measurements put you there, or replay a composite of your typical session.

![AMBTI result card with its character and four dimensions, then a replay of a typical session](docs/media/ambti.gif)

Already have sessions from a supported agent? Install coSlash Local and open AMBTI—it reads your existing local transcripts on first launch (five parsed sessions unlock the page, though sessions excluded from scoring, such as quick sessions, may leave no type available, with no model calls or uploads). See [how each dimension is calculated](docs/session-archetype.md), or share your four-letter type in [Discussions](https://github.com/centauri-ai/coslash/discussions/699).

## Get started

coSlash needs no account, Go, or Node installation.

**macOS / Linux**

```sh
curl -fsSL https://coslash.io/install.sh | bash
```

**macOS (Homebrew)**

```sh
brew install centauri-ai/tap/coslash && coslash
```

**Windows**

```powershell
irm https://coslash.io/install.ps1 | iex
```

After the script installer finishes, run the startup command it prints (`coslash` on macOS and Linux).
coSlash opens its local UI in your browser.
See the [installation guide](docs/install.md) for headless servers, release archives, and updates.

coSlash needs at least one session from a supported agent.
If no sessions appear, take one turn in an agent inside a repository,
or run `coslash doctor` for diagnostics.
See [troubleshooting](docs/troubleshooting.md) for setup errors.

## Use it from your agent or terminal

Install the plugin so Claude Code or Codex can find past work and hand it off:

```sh
claude plugin marketplace add centauri-ai/coslash#stable && claude plugin install coslash@centauri-ai
```

```sh
codex plugin marketplace add centauri-ai/coslash --ref stable && codex plugin add coslash@centauri-ai
```

For other agents, see [agent skills](docs/agents.md#agent-skills). The same commands
work in any terminal while coSlash runs:

```sh
coslash search "why did we choose the merge queue"   # ranked sessions and decisions
coslash sessions --agent codex --limit 5             # recent Codex sessions
coslash handoff claude:<session-id>                  # print a session's handoff
coslash send claude:<session-id> --to codex -- "Finish the open items"
coslash review claude:<session-id> --with codex      # read-only review of the session
```

`send` gives the other agent the handoff and your task, and it works in the session's
repository with its own tools. `review` gives a read-only reviewer the session context
and repository access. Its prompt includes recorded file edits and commit references.
Local OpenCode, Cursor, Pi, and Grok reviews also get a bounded snapshot of status and
staged and unstaged diffs; it has no commit diffs. Claude Code and Codex get no appended
Git snapshot. See the [command reference](docs/agents.md#command-reference) for details.
Inside Claude Code or Codex, leave out the session ID to use the current session, for
example `coslash send --to codex -- "Finish the open items"`.

## Your data

coSlash needs no account and uses no telemetry.
It reads transcripts without changing them.

AI synthesis is off by default. If you enable it, coSlash sends derived session facts
through your chosen agent CLI and its account. Paid models can incur charges.
See [data and privacy](docs/data-and-privacy.md) for what leaves your machine,
local storage, and removal controls.

## More

- [Installation, updates, and uninstall](docs/install.md)
- [Agent skills and CLI commands](docs/agents.md)
- [Hub CLI and agent connections to Hub](docs/hub-cli.md)
- [AMBTI: types, replay, and metrics](docs/session-archetype.md)
- [AI synthesis and model options](docs/synthesis.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Contributing and source builds](CONTRIBUTING.md)
- [Security policy](SECURITY.md) · [MIT license](LICENSE)

Bug reports are welcome through [Issues](https://github.com/centauri-ai/coslash/issues).
Redact transcripts, prompts, and private paths before posting.
See [Contributing](CONTRIBUTING.md) for source builds and the contribution policy. If AMBTI or session search surprised you, give the repository a ⭐ and share your four-letter type in [Discussions](https://github.com/centauri-ai/coslash/discussions/699).
