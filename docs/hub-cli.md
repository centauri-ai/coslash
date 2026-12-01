# Hub CLI

coSlash Local has two command groups for your coSlash Hub account. `coslash mcp`
connects an agent's own MCP client to Hub. `coslash hub` lets the Local CLI use Hub
itself, for headless hosts, agents without remote MCP support, and scripts. For which
one to use, see [Connect agents to Hub](agents.md#connect-agents-to-hub).

- [Connect an agent's MCP client](#connect-an-agents-mcp-client)
- [Log in from the CLI](#log-in-from-the-cli)
- [Hub commands](#hub-commands)
- [Check the connection](#check-the-connection)
- [Credential lock](#credential-lock)

## Connect an agent's MCP client

When your Hub has enabled its remote MCP service and your account has **Agent
knowledge** enabled, configure an installed agent with `coslash mcp setup
claude|codex|cursor|opencode`. Choose one agent name per command. Then run
`coslash mcp login <agent>` and approve its `hub:read` access in the coSlash
browser. The endpoint is `https://mcp.hub.coslash.io/mcp`; use
`--url <https://host/mcp>` on `setup` only for another deployment. Pairing a
Local device does not authorize MCP.
OpenCode setup preserves an existing `opencode.jsonc`, including comments and
other servers.

The agent stores its own OAuth credential. To switch Hub accounts for Claude
Code, Codex, or OpenCode, run `coslash mcp switch <agent>`, change the account
in the coSlash browser, then run `coslash mcp login <agent>`. For Cursor,
disconnect coSlash in Cursor's MCP settings first, change the browser account,
and run `coslash mcp login cursor`; Cursor's CLI does not expose MCP credential
logout. Existing tokens also stop working when the Hub revokes access or turns
off Agent knowledge. Ask the agent to use a `coslash.*` tool to confirm that
the intended account can read the expected sessions.

## Log in from the CLI

On a headless host, `coslash hub login --hub <MCP URL>` connects the Local CLI
with device-code authorization. Copy the MCP URL from Hub Settings → Coding
agents. It requests `hub:read` by default. Repeat
`--scope SCOPE` to request additional access, for example
`coslash hub login --scope hub:write --scope hub:share`; review the requested
scopes in Hub before the CLI stores its separate Hub credential.

On macOS, the CLI stores its encryption key in Keychain and the encrypted
credential in a private `0600` file under `$COSLASH_HOME/hub-credentials`.

## Hub commands

These commands mirror the local ones and need `coslash hub login` first:
`coslash hub sessions [--agent A] [--repo R] [--limit N] [--space S]` lists sessions
without search text, `coslash hub search <text> [--limit N] [--space S]` searches
session content (Hub search does not filter by agent or repo yet), and
`coslash hub handoff <id> [--space S]` prints a handoff. `--space` defaults to your
own sessions. `coslash hub tools` prints every tool schema, and
`coslash hub call <tool> '<json>'` calls any tool; all of these print JSON except
`handoff`.

## Check the connection

`coslash hub auth status [--json]` checks the saved connection without starting a
login. It sends an authenticated MCP `ping`, refreshing an expired token first.
It reports the Hub URL, the scopes Hub granted, the token expiry, and, when the
grant includes `hub:read`, the account ID, name and email. A login saved by an
older coslash shows unknown scopes until its next token refresh. Reading the
credential can still show an OS Keychain or Credential Manager prompt.

| Exit | `status` | Next step |
| --- | --- | --- |
| 0 | `authenticated` | None. `identity_status` is `available`, `insufficient_scope` (no `hub:read`) or `unavailable` (the account read failed after a successful ping). |
| 1 | `error` | The Hub rejected the request or returned an invalid response; see `error_code`. |
| 2 | (no output) | Fix the command arguments. |
| 3 | `login_required` | Run `recovery_command`, for example `coslash hub login --hub https://hub.example.test/mcp`. |
| 4 | `unreachable` | Check the network and rerun the status command. Do not log in again. |
| 5 | `credential_error` | The credential store is unreadable or a refreshed token could not be saved; follow `recovery_command`. For `invalid_lock_file`, delete `hub-credentials/agent-access.lock` while no coslash command runs; it is under `$COSLASH_HOME` on Linux and under `~/.coslash` on macOS and Windows, whatever `COSLASH_HOME` is. |
| 6 | `busy` | Another coslash command holds the credentials or the connection changed; rerun the status command. |

`--json` prints exactly one object with the fields `status`, `hub_url`,
`scopes`, `expires_at`, `account`, `identity_status`, `error_code` and
`recovery_command`. `scopes` is `null` when unknown and `[]` when Hub granted no
scopes. Status never prints tokens or deletes credentials.

## Credential lock

Hub CLI commands that share a credential store take a file lock before they
read, refresh or save it, so concurrent commands rotate a refresh token only
once. Update every coslash binary that uses the same credentials: an older
binary ignores the lock, and a refresh token replayed by two processes makes
Hub revoke the login.
