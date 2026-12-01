# `session-backup/v1`

`session-backup/v1` is the additive, storage-neutral contract for one complete
logical session-family backup. It does not add raw bytes to
`full-session-record/v1`, change that record's revision, or reinterpret the
existing snapshot and parsed-record upload contracts.

The backup unit is one visible card: its root session and every recursively
attributed child that contributes to the card. The root is member ordinal 0;
children follow in deterministic depth-first order with siblings sorted by
`memberId`. An associated child is not another shared revision. A child that
cannot be associated and appears as its own card is the root of a separate
backup.

## Producer and artifact inventory

Complete backup v1 supports local Codex, SSH Codex, local Claude, local
OpenCode, local Cursor IDE/CLI, local Grok, local Pi, and local Antigravity (`agy`). Claude SSH, OpenCode SSH,
Cursor SSH, Grok SSH, Pi SSH, and Antigravity SSH must surface the blocking code
`complete_backup_unsupported`; they must not fall back to a metadata-only
success. The table below specifies the Codex inputs.

Local Pi represents exactly one independently visible header-ID root. Its exact
JSONL and up to 256 fork ancestors are private `raw-transcript` artifacts owned
by that root. Ancestors never become members or subagent parents. The root has
one parsed record and enrichment, plus exact changes and revision-matched
synthesis when present. Stable incomplete tails and unavailable ancestry retain
useful detail with `detailsIncomplete` and truthful nullable accounting. Invalid
root data or changing bytes, identity, inputs, or effective context selection
block publication. Runtime registry files, process identity, heartbeat and
original evidence paths never enter curated records. V4 selects only parsed
records; raw evidence stays in the private Local spool.

The [local source and transport proof matrix](local-source-transport-proof-v1.md)
records per-source evidence, build gaps, and the v4 compatibility boundary.

| Kind | Source bytes | Local Codex | SSH Codex | Completeness rule |
| --- | --- | --- | --- | --- |
| `raw-transcript` | Exact rollout JSONL for each family member under `.codex/sessions` or `.codex/archived_sessions` | Read every discovered family rollout from both trees | Read every discovered family rollout from both trees during freeze | Exactly one per discovered rollout; an absent, unreadable, malformed, or changing discovered file blocks completion |
| `raw-sidecar` | Every exactly attributed `session_index.jsonl` row whose `id` is a family member or hidden guardian | Project matching rows when the file exists | Project matching rows when the file exists | Preserve repeated matching rows verbatim in one member sidecar; malformed, unidentifiable, unreadable, or over-bound row data blocks completion because it might belong to a member |
| `raw-metadata-rows` | Not a Codex v1 input | Prohibited | Prohibited | Codex v1 has no shared SQLite artifact; `session_index.jsonl` is its only shared metadata source |
| `parsed-session-record` | Canonical `full-session-record/v1` | Required for every represented member | Same | Exactly one per declared member; it must match source, agent, member identity, lineage, and revision |
| `exact-change-body` | Exact UTF-8 body keyed by the parsed record's change ID | Present for every parsed change | Same | Bytes must equal the body in the referenced parsed record |
| `session-enrichment` | Canonical [`enrichment.schema.json`](enrichment.schema.json) document containing only repository identity, repository-local-only state, filesystem fallback branch, Git drift, and last-edit time | Required per represented member | Required from the remote cached/frozen overlay | Capture all five fields, using JSON `null` for absent nullable values |
| `synthesis` | Canonical [`synthesis.schema.json`](synthesis.schema.json) persisted cache record: `agent`, `sessionId`, `mtime`, `model`, `generatedAt`, and `synthesis` | Present when persisted for the frozen revision | Present when persisted for the frozen revision | `mtime` must equal the member's `synthesisRevisionMs`; parsed synthesis, when present, must equal the cache record's synthesis object |

Codex's guardian (auto-review) subagent rollouts are hidden from the product,
so they have no card, member, or parsed record. Each is still a discovered
family rollout: its exact bytes are a `raw-transcript` artifact of the nearest
represented ancestor it reviewed and count toward that member's source
revision. Any exactly attributed `session_index.jsonl` rows for a guardian
are retained verbatim in a separate `raw-sidecar` artifact of that same ancestor and count
toward its source revision. The guardian ID distinguishes its sidecar from the
ancestor's own sidecar; guardian names never become ancestor metadata. The
rollout's own header and the parser must agree that it is hidden; otherwise
completion is blocked.

The fixture includes every Codex v1 input kind, root and child parsed records,
two exact change bodies, both enrichment branches, and a persisted synthesis
record. It deliberately contains no invented Codex database. No credentials,
absolute user paths, private transcripts, or customer identities are present.

Local Claude uses the same parsed-record, exact-change, enrichment, and
revision-matched synthesis artifacts. Its `raw-transcript` artifacts retain
every selected root, subagent, and workflow-agent JSONL byte. Its
`raw-sidecar` artifacts retain present subagent `.meta.json`, workflow state
JSON, workflow journal JSONL inputs, and the `tool-results/<name>` files that a
Bash command output names, all consumed by the parser. A tool-result file is a
`text/plain` sidecar of the member whose transcript names it. Only a file in the
session's own `tool-results` directory counts. A file that cannot be read or
that changes during capture blocks completion. An absent file stays absent. A
link, special file, or oversize file is refused and reads as absent, so its
command output is the preview text. It has no
`raw-metadata-rows` database input. A skipped discovery path, malformed or
changing selected transcript or sidecar, or changing sidecar presence blocks
completion; an absent optional sidecar remains absent. Claude SSH remains
unsupported until its remote input allowlist and complete capture are proven.

For SSH, these inputs are reachable only through the existing allowlist:
`.codex/sessions`, `.codex/archived_sessions`, and
`.codex/session_index.jsonl`. A producer must not infer or open another remote
Codex path.

**Cursor producer handoff:** `cursor-complete-local/v1`. Local Cursor uses
`agent=cursor` and requires `raw-transcript` plus
`raw-metadata-rows` for every member. IDE rows come from the attributed
`composerHeaders` and `cursorDiskKV` entries in `state.vscdb`, with matching
conversation search and tracking rows when present. CLI rows come from the
single per-session chat store whose `meta` agent ID matches the transcript;
its exact `meta.json` is a `raw-sidecar`. Whole database files and unrelated
rows are excluded. The parsed record's `entrypoint` is `cursor-ide` or
`cursor-cli`. The former supports opening a workspace, never exact chat
resume; the latter supports exact CLI chat resume. An ambiguous entrypoint or
an absent, changing, or unattributable required source blocks completion.
Cursor SSH collection remains unsupported until the relay path proves its
allowlist and frozen source.
Cursor manifests require `session-backup-db-rows/v1` in `requiredVersions`;
Codex manifests continue to require only the original two versions.

Local Grok has file-backed `raw-transcript` (`updates.jsonl`) and `raw-sidecar`
artifacts (`summary.json` and present parser inputs). These include usage and
signals, plan files, `goal/state.json`, prompt and plan-mode flags, compaction
checkpoints, and subagent metadata/output. All candidate checkpoints and
verified recursive family members are retained. Empty subagent directories
needed for structured spawn recovery are preserved while freezing. Per-member
source revisions bind their directory presence as well as file names and bytes.
External non-child classification retains the exact referenced summary as a
root-owned `raw-sidecar`, without importing that session or its transcript.
The parser revalidates this proof from frozen bytes and reads no vendor-home
liveness metadata.
Auth, configuration, search/cache databases and redundant conversation copies
are excluded. Missing required, malformed present, unsafe, ambiguous or changing
inputs block completion and retain the prior verified bundle. Grok has no
`raw-metadata-rows` input or database projection version; SSH is unsupported.

Local Antigravity (`agent=agy`) requires one `raw-metadata-rows` index-row
projection (`sourceKey=agy-index-row`) from `conversation_summaries.db` and one
`raw-transcript` JSONL (`sourceKey=agy-transcript`) for every family member, and
requires `session-backup-db-rows/v1` in `requiredVersions`. `raw-sidecar`
artifacts, per-conversation databases (`conversations/*.db`),
`brain/**/.user_uploaded`, `implicit/`, `log/`, and SSH sources are prohibited.

## Canonical manifest and identity

[`schema.json`](schema.json) is the language-neutral manifest shape and
[`database-rows.schema.json`](database-rows.schema.json) defines the generic
attributed shared-database projection used by OpenCode, Cursor IDE and CLI, and Antigravity.
[`enrichment.schema.json`](enrichment.schema.json) and
[`synthesis.schema.json`](synthesis.schema.json) pin the two processed
documents. Canonical bytes are
UTF-8 JSON produced by the field order in the schema/Go structs, with no
insignificant whitespace, BOM, or trailing newline. Arrays use these orders:

- `requiredVersions`: ascending byte order;
- `members`: root first, then deterministic depth-first family order;
- `artifacts`: member ordinal, kind, then logical name;
- `artifactCounts`: kind in ascending byte order.

Every artifact has a unique traversal-free relative `logicalName`, member
provenance, `source`, `kind`, stable `sourceKey`, media type, `identity`
encoding, exact byte length, and lowercase SHA-256. Artifact contents may
retain exact local values, including paths; logical names may not contain an
absolute path, backslash, empty component, `.` component, or `..` component.

`completeBackupSha256` is the one family revision identity. Compute it as the
lowercase SHA-256 of the canonical manifest with that field set to the empty
string. Because the preimage contains ordered membership, per-member source
revisions, and every artifact length/hash, any membership or artifact change
invalidates approval. `source.sourceRevision` identifies the producer's frozen
source snapshot; `producer` records collector and parser provenance;
`repository` records stable repository identity without requiring an absolute
filesystem path. A session with no working folder, such as a Cursor chat in an
empty window, records `{"canonical": "", "vcs": "none"}`; every other session
names a Git repository with `"vcs": "git"`.

Canonical object member order is normative:

- Manifest: `schemaVersion`, `canonicalVersion`, `requiredVersions`, `source`,
  `repository`, `producer`, `family`, `members`, `artifacts`, `summary`,
  `captureProblems`, `completeBackupSha256`.
- Source: `kind`, `sourceId`, `agent`, `sourceRevision`; repository:
  `canonical`, `vcs`; producer: `name`, `version`, `parserVersion`; family:
  `familyId`, `rootMemberId`.
- Member: `ordinal`, `memberId`, `parentMemberId`, `sourceRevision`,
  `synthesisRevisionMs`.
- Artifact: `ordinal`, `logicalName`, `memberId`, `source`, `kind`,
  `sourceKey`, `mediaType`, `encoding`, `byteLength`, `sha256`.
- Summary: `artifactCount`, `artifactCounts`, `totalBytes`; artifact count:
  `kind`, `count`; capture problem: `code`, `memberId`, `kind`, `retryable`.
- Enrichment: `repository`, `repositoryLocalOnly`,
  `filesystemFallbackBranch`, `git`, `lastEditAtMs`; Git drift: `baseBranch`,
  `ahead`, `behind`.
- Synthesis record: `agent`, `sessionId`, `mtime`, `model`, `generatedAt`,
  `synthesis`; synthesis: `goals`, `outcome`, `keyDecisions`, `nextStep`.
- Database projection: `schemaVersion`, `database`, `tables`; table: `name`,
  `columns`, `rows`; row: `memberId`, `values`; value: `type`, `value`.

Strings use JSON double quotes. Escape quotation mark and reverse solidus as
`\"` and `\\`; use `\b`, `\f`, `\n`, `\r`, and `\t` for those controls and
lowercase `\u00xx` for remaining U+0000 through U+001F controls. Encode other
valid Unicode directly as UTF-8 except `<`, `>`, `&`, U+2028, and U+2029,
which are `\u003c`, `\u003e`, `\u0026`, `\u2028`, and `\u2029`. Integers use
the shortest base-10 form; booleans and null use lowercase JSON literals.

`summary` gives bounded review data: total artifacts, counts by kind, and total
bytes. The top-level `completeBackupSha256` field carries the complete hash.
Preparation may carry a `CaptureProblem`, but a
completed canonical manifest requires `captureProblems` to be empty. An
unavailable, unreadable, unstable, un-attributable, or expected-but-missing
artifact is therefore a visible blocker, never an omission.

Stable blocker codes are `complete_backup_unsupported`,
`artifact_unavailable`, `artifact_unreadable`, `artifact_unstable`,
`artifact_unattributable`, and `artifact_invalid`. `memberId` and `kind` scope
the problem without copying raw content into UI/error telemetry; `retryable`
drives retry affordance. A producer may serialize this draft review state, but
must not assign a complete hash or present it as a verified manifest.

Required semantic versions are closed for v1. Consumers reject a version they
do not understand rather than guessing. `requiredVersions` is sorted and must
contain both `full-session-record/v1` and `session-backup/v1`. OpenCode,
Cursor, and Antigravity also require `session-backup-db-rows/v1`; Codex, Claude and Grok prohibit it.
This
is exercised by the published unknown-version fixture.

The canonical manifest is limited to 64 MiB and 100,000 members and artifacts.
Each artifact is limited to 512 MiB, and all declared artifacts together are
limited to 4 GiB. Consumers must reject these bounds before allocating artifact
buffers and may stream artifacts that do not require semantic decoding.

## Shared metadata databases

Codex v1 has no shared SQLite input and no allowed database label, table, or
attribution column. Its only shared metadata source is
`.codex/session_index.jsonl`, represented as `raw-sidecar`. The generic format
below remains defined and separately tested so a future producer can name an
allowed database and attribution rule without copying whole database files;
it is not permission for HS-02 to open a Codex database locally or over SSH.

Local OpenCode uses the `opencode` database label. For each family member the
producer projects its selected `session` or `session_v2` row, rows with the
member's `session_id`, and rows whose `message_id` joins an attributed message.
It retains all source columns and SQLite storage classes, including fields the
parser does not yet interpret. The projection and parsed record come from one
read transaction; a database write during preparation blocks completion. SSH
OpenCode remains unsupported until the SSH source relay is connected.

Shared databases are projected, not copied. `session-backup-db-rows/v1` has a
stable database label and tables sorted by name. Columns retain source schema
order. Each selected row has the manifest member ID used for attribution and
one typed value per column; rows are sorted by their canonical JSON bytes.

SQLite values serialize as follows:

| Storage class | `type` | `value` |
| --- | --- | --- |
| NULL | `null` | empty string |
| INTEGER | `integer` | shortest signed base-10 integer |
| REAL | `real` | 16 lowercase hexadecimal digits containing the big-endian IEEE-754 binary64 bits |
| TEXT | `text` | exact UTF-8 text |
| BLOB | `blob` | canonical padded RFC 4648 base64 |

A TEXT value or a BLOB's base64 text may use up to 64 MiB, the bound of the
whole projection document, so a large attributed value is carried exactly.

The producer selects rows with the source's authoritative session key inside a
read transaction, assigns each row to exactly one family member, and freezes
the database revision with the other source inputs. A row attributed to a
member outside the artifact's member is invalid. Whole-database copies,
unrelated rows, ambiguous rows, and partial query results block completion.

## Fixtures and verifier

Generate byte-identical public fixtures:

```sh
go generate ./sessionbackup/v1
```

Verify a bundle without client-internal session types:

```sh
go run ./sessionbackup/v1/cmd/verify ./sessionbackup/v1/testdata/fixtures/valid/family
```

The verifier checks canonical shape and hash, exact length/hash of every blob,
parsed-record provenance and parent linkage, exact change-body equality,
canonical enrichment and persisted synthesis shape, synthesis revision and
content binding, undeclared files, and traversal names. Published invalid
fixtures cover a missing or duplicate artifact, wrong size, wrong hash, unsafe
name, and unknown required version. Tests additionally reject cross-session
generic database rows and delete and mutate every valid artifact one at a
time.

## Aggregate measurement and configurable limits

A future local/SSH capture and retry-spool implementation will finalize this
manifest from streamed artifact length/hash evidence, then verify retained
bytes without changing the canonical contract.

Exact completed bundles can be measured without printing content, paths,
source IDs, repository IDs, session IDs, or artifact names:

```sh
go run ./sessionbackup/v1/cmd/measure --collector-version <commit> <bundle-dir>...
```

Before the producer is available, the approved local Codex corpus lower bound
can be measured from both `.codex/sessions` and `.codex/archived_sessions`
with the same privacy property. The command emits the aggregate report but
exits nonzero if any discovered input is unreadable:

```sh
go run ./sessionbackup/v1/cmd/measure-codex-source --collector-version <commit>
```

Raw-source evidence is a lower bound because a complete bundle also carries
parsed records, exact changes, enrichment, and synthesis. Operational
per-backup, chunk, and workspace limits are discovery/configuration values, not
manifest constants. The checked-in contract therefore validates integrity and
ordering without silently truncating a bundle at an operational threshold.

On 2026-09-22, the approved local Codex corpus measurement at collector commit
`4a41ab2c870f644d08cfdcf330f18e42b0cb4d30` reported only these aggregates:
687 families, 1,026 raw artifacts, zero unreadable artifacts, 3,012,306,081
total raw bytes, family p50 1,519,483 bytes, p95 15,323,010 bytes, p99
39,774,130 bytes, maximum family 190,894,559 bytes, and maximum artifact
163,420,007 bytes. No content or identity was recorded.

Initial runtime recommendations are a 1 GiB per-backup limit, 4 MiB upload
chunks, and a 50 GiB workspace capacity. The per-backup limit is 5.6 times the
observed maximum raw-family lower bound, leaving room for parsed and processed
artifacts; a 4 MiB chunk keeps the largest observed raw artifact near 40 chunks
and a limit-sized backup at 256 chunks; the workspace recommendation is over
16 times the measured raw corpus so immutable revisions and processed
artifacts have headroom. HS-02 should rerun exact completed-bundle measurement
and tune these advertised values if its complete p99/maximum evidence requires
it. Exceeding any configured value rejects the whole backup before completion.
