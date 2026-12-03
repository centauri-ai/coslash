# Sandbox collector

`coslash-sandbox` collects coding-agent sessions from a short-lived Linux
sandbox, such as an Agent Canvas card or an E2B, Modal or Daytona sandbox. It
has two uses:

- **Upload to Hub** (`start`, `flush`, `status`). The sandbox uploads its
  sessions to its owner's personal space in Hub. No device is paired and no
  browser opens.
- **Export for a launcher** (`export`). The sandbox writes a local bundle, and
  the launcher delivers it.

## Build

Build from `collector/`:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/coslash-sandbox ./cmd/coslash-sandbox
```

## Upload to Hub

### 1. Enroll the sandbox

The owner's signed-in agent calls the coSlash MCP tool
`coslash_enroll_sandbox`. It needs `hub:write` and the account's agent access
switch, and its arguments are:

- `label`: a distinct name for each sandbox;
- `agent`: optional, for example `codex`;
- `provider`: optional, for example `canvas`;
- `ttl_minutes`: optional, default 120, at most 1440.

It returns a single-use enrollment code (`csl_ec_…`) that is valid for 10
minutes, and the Hub URL. The agent passes both to the sandbox, for example
in the sandbox task's instructions. The code is not a credential; it only
works once.

### 2. Start

In the sandbox:

```sh
coslash-sandbox start --hub https://hub.coslash.io --code csl_ec_… --workspace /workspace
```

`start` exchanges the code for a run credential. It saves the credential in a
private state file, mode `0600`, under `$XDG_STATE_HOME/coslash-sandbox` (or
`--state DIR`). It never prints the credential or passes it on a command line.
It then starts a background process that uploads every `--interval` (default
`1m`, range 15s to 10m) until the run ends. It prints one JSON line with
`runId`, `agent`, `expiresAt` and the state directory. To keep the code off the
command line too, set `COSLASH_SANDBOX_CODE` instead of `--code`.

- **Agent.** The run's agent comes from enrollment. Pass `--agent` if the
  enrollment named none. The supported agent IDs are `codex`, `claude`,
  `cursor`, `opencode`, `grok`, `pi` and `agy`.
- **Store.** Local reads the agent's normal store under the home directory,
  such as `~/.codex`. When `CODEX_HOME` or `CLAUDE_CONFIG_DIR` names a
  `.codex` or `.claude` directory, for example Canvas's `/workspace/.codex`,
  `start` uses its parent as the home. Otherwise, pass `--home DIR`.
- **Workspace.** Only sessions that started inside `--workspace` (default: the
  current directory) upload. A family with any member outside it is left out.
- **Foreground mode.** `--stream=false` claims the run without the background
  process. `flush` then does all uploading. Windows supports only this mode.

### 3. Flush before the sandbox ends

```sh
coslash-sandbox flush --final
```

`flush --final` performs these steps:

1. It stops the background upload.
2. It uploads every new or changed session.
3. It waits, up to `--timeout` (default `2m`, at most `10m`), until Hub has
   published each one. While Hub reports that it is temporarily unavailable,
   it retries with backoff and honors `Retry-After`.
4. Once Hub has every exported session, it ends the run on Hub and deletes
   the run credential. Hub then rejects the credential at once instead of at
   the run's expiry.

It prints one JSON line with these fields:

- `exported`, `uploaded`, `unchanged`, `finalizing`, `failed`, `skipped`,
  `excluded`: counts for this flush;
- `accepted`: every session Hub has published for the run;
- `complete`: Hub has every session the export produced;
- `ended`: the run is over and the credential is gone.

The exit status is `0` when the flush is complete and nothing was skipped.

It is `3` in two cases:

- **Upload not finished.** Hub failed an upload or is still publishing one
  (`complete` is `false`). The run and its credential are kept, so
  `flush --final` can be run again.
- **Sessions left out.** The export skipped a session it could not read, or
  hit a size or count limit (`skipped` above `0` or `limited`). Another flush
  cannot fix these, so `--final` still ends the run.

It is `1` on an error and `2` on incorrect usage.

`flush` without `--final` uploads and waits in the same way but keeps the run
going. `status` prints the run, whether the background upload is running, and
how many sessions Hub has published, without the credential.

### What Hub enforces

The run credential can only create and complete uploads for its own run, and
it expires with the run. The owner can end it early with
`coslash_revoke_sandbox`. Hub files each session under a key derived from the
run, so a run cannot overwrite a session from a device or another run. The
owner's sync pause and leave-out rules apply.

When Hub rejects the credential, the collector reports
`run credential rejected (revoked or expired)`. It then deletes the credential
and marks the run ended, which `status` shows. The background upload stops.

## Export for a launcher

`coslash-sandbox export` writes parsed session families to a local bundle for
a launcher. A launcher can call it while an agent is running and again after
it exits.

Run from the launcher-provisioned environment for one sandbox allocation.

- **Inputs.** Use a fresh agent store, the agent's normal Local store layout,
  and a trusted output parent. Supply only volume and environment overrides
  that the launcher has assigned to this run.
- **Store resolution.** The command uses the same vendor store resolution as
  coSlash Local. For a Canvas Codex run whose store is `/workspace/.codex`,
  run the collector with `/workspace` as its effective home.

```sh
mkdir -p /workspace/.capture
coslash-sandbox export \
  --run-id 490ead5d-39a0-4748-b83d-481122768c3b \
  --agent codex \
  --workspace /workspace \
  --output /workspace/.capture/checkpoint-001
```

Use a fresh output directory for each attempt. `--timeout` defaults to 30s and
accepts a maximum of 2m. Each agent requires readable, compatible session data
in the guest. Checkpoint availability depends on when the agent writes
consistent, complete-enough data for its Local adapter.

### Read the result

Stdout prints one JSON report with the number of exported, skipped and
excluded families and a `limited` boolean.

| Exit | Meaning |
| --- | --- |
| `0` | Discovery and export finished, possibly with zero eligible sessions. |
| `3` | The output contains the verified families that fit, with skips or a limit hit. |
| `1` | The export failed. |
| `2` | Incorrect command usage. |

The output bundle is ready to consume when `manifest.json` exists.

- **Manifest.** It uses `coslash-sandbox-export/v1` and identifies the run and
  agent. For each family it gives the ID, the v4 session metadata, the v4
  upload manifest and a list of parsed record files in artifact-ordinal order.
- **Integrity.** File digests and lengths refer to the bytes on disk. The
  launcher's delivery code must verify those bytes before upload.

### Limits and privacy

- Only parsed records leave the private preparation spool.
- The bundle contains at most 32 attempted families and 128 MiB of parsed
  artifacts.
- Families with a root outside the approved workspace are excluded. A captured
  member with an explicit working directory outside that workspace excludes
  the entire family.
- The records can contain prompts, commands and tool output. Keep the export
  private and remove it when the launcher no longer needs it. `start` and
  `flush` write their exports inside the state directory and remove each one
  after uploading.
