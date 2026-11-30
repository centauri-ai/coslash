# agy fixtures (agy-fixtures/v2)

Synthetic agy sessions for the `agy` vendor tests. Every conversation was created
for testing (scratch repositories, synthetic prompts); none are working
sessions. Paths are anonymised to `/home/dev/...`.

Each scenario directory is a fake HOME:

- `home/.gemini/antigravity-cli/conversation_summaries.db` — index rows for the
  scenario only (WAL mode, committed without `-wal`/`-shm`).
- `home/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl`.
- `expected.json` — ground truth derived with the parsing rules in
  `build_fixtures.py` (the reference implementation of the agy-04 rules).
  Token totals match agy's own `--output-format stream-json` results for every
  scenario that has one.

Conversation databases (`conversations/<id>.db`) are deliberately absent: the
vendor never opens them.

| Scenario | agy | What it covers |
| --- | --- | --- |
| v153-simple | 1.5.3 | one-line reply; model only in settings text |
| v153-read-edit | 1.5.3 | read + edit; settings-text model |
| v1520-parallel-cancel | 1.5.20 | three parallel tool calls, one cancelled after an error |
| v1520-resume | 1.5.20 | two user turns via `--conversation`; system message; EOF leftover call |
| v1520-denied-command | 1.5.20 | command denied in headless mode |
| v1520-subagent | 1.5.20 | root + child conversation (`invoke_subagent`, `agent_name`) |
| v1520-killed-placeholder | 1.5.20 | SIGKILL mid-run: placeholder index row, one-line transcript |
| v1520-sandbox-like | 1.5.20 | Canvas sandbox staging (ADC auth) |
| v1520-symlink-source | 1.5.20 | store written through a symlinked data dir (tests create the symlink) |
| v1520-edit-loop | 1.5.20 | repeated edits and a new file |
| v1520-long | 1.5.20 | 87 tool calls, 41 edits (79 KB transcript) |
| v1520-tool-error | 1.5.20 | tool error result |
| synthetic-error-message | 1.5.20 (hand-built) | PLANNER_RESPONSE ERROR + ERROR_MESSAGE |
| synthetic-battle | 1.5.20 (hand-built) | two candidates sharing `battle_id` |
| synthetic-background-task | 1.5.20 (hand-built) | GENERIC RUNNING background task |
| synthetic-placeholder-complete | 1.5.20 (hand-built) | placeholder index row with a complete transcript |

Regenerate (sources are kept outside the repository):

    python3 -I build_fixtures.py --sources <sources-dir> --out .
    python3 -I build_fixtures.py --out . --check

File hashes (sha256, first 16 hex):

| File | sha256 |
| --- | --- |
| `synthetic-background-task/expected.json` | `ba24fd9782be1b45` |
| `synthetic-background-task/home/.gemini/antigravity-cli/brain/5ca1ab1e-0000-4000-8000-000000000005/.system_generated/logs/transcript_full.jsonl` | `738c8ef74171cc15` |
| `synthetic-background-task/home/.gemini/antigravity-cli/conversation_summaries.db` | `b864814664e39266` |
| `synthetic-battle/expected.json` | `2190be9858b5d152` |
| `synthetic-battle/home/.gemini/antigravity-cli/brain/5ca1ab1e-0000-4000-8000-000000000002/.system_generated/logs/transcript_full.jsonl` | `b705862c07e00217` |
| `synthetic-battle/home/.gemini/antigravity-cli/brain/5ca1ab1e-0000-4000-8000-000000000003/.system_generated/logs/transcript_full.jsonl` | `7e5490cd443fb0a5` |
| `synthetic-battle/home/.gemini/antigravity-cli/conversation_summaries.db` | `d4091e9cea4e14a8` |
| `synthetic-error-message/expected.json` | `46f0ab4539a48067` |
| `synthetic-error-message/home/.gemini/antigravity-cli/brain/5ca1ab1e-0000-4000-8000-000000000001/.system_generated/logs/transcript_full.jsonl` | `8d686d17b8779883` |
| `synthetic-error-message/home/.gemini/antigravity-cli/conversation_summaries.db` | `aec7910773fcd593` |
| `synthetic-placeholder-complete/expected.json` | `0d5a1c0f6cb8ee40` |
| `synthetic-placeholder-complete/home/.gemini/antigravity-cli/brain/5ca1ab1e-0000-4000-8000-000000000004/.system_generated/logs/transcript_full.jsonl` | `25b80b1ce70424c0` |
| `synthetic-placeholder-complete/home/.gemini/antigravity-cli/conversation_summaries.db` | `618e363d9cdb36fc` |
| `v1520-denied-command/expected.json` | `de45af4c722ff779` |
| `v1520-denied-command/home/.gemini/antigravity-cli/brain/b27beadf-02f7-4ad0-87f8-e023b24f9916/.system_generated/logs/transcript_full.jsonl` | `51477f3aeeec612e` |
| `v1520-denied-command/home/.gemini/antigravity-cli/conversation_summaries.db` | `2958ba647dab5f5b` |
| `v1520-edit-loop/expected.json` | `78717a0eb92a974a` |
| `v1520-edit-loop/home/.gemini/antigravity-cli/brain/b8cf72a2-fb1a-4e7b-8054-1ce95489e659/.system_generated/logs/transcript_full.jsonl` | `4b6debc8f11a7ddd` |
| `v1520-edit-loop/home/.gemini/antigravity-cli/conversation_summaries.db` | `fdbf7aef8d0f7f3e` |
| `v1520-killed-placeholder/expected.json` | `b1f7c32395fc6305` |
| `v1520-killed-placeholder/home/.gemini/antigravity-cli/brain/d0267da4-52f0-4a03-b95c-5fb247c0a09a/.system_generated/logs/transcript_full.jsonl` | `fd7585c4da18e19f` |
| `v1520-killed-placeholder/home/.gemini/antigravity-cli/conversation_summaries.db` | `3e099e7ea8af58ad` |
| `v1520-long/expected.json` | `3fbc8b8f6b0afc9a` |
| `v1520-long/home/.gemini/antigravity-cli/brain/58b9062b-d95e-4701-b3c5-fd92a81bb46e/.system_generated/logs/transcript_full.jsonl` | `604a1322dd61b1e4` |
| `v1520-long/home/.gemini/antigravity-cli/conversation_summaries.db` | `ed8ce2affcfea8cf` |
| `v1520-parallel-cancel/expected.json` | `aa112291b3afaa51` |
| `v1520-parallel-cancel/home/.gemini/antigravity-cli/brain/dc655c35-b101-4607-a2e5-acb4c06839d0/.system_generated/logs/transcript_full.jsonl` | `8ff68c62fabb5039` |
| `v1520-parallel-cancel/home/.gemini/antigravity-cli/conversation_summaries.db` | `ed4219af69223f31` |
| `v1520-resume/expected.json` | `3560500c2408ff09` |
| `v1520-resume/home/.gemini/antigravity-cli/brain/201e1d6a-c524-402b-9403-46a638a97158/.system_generated/logs/transcript_full.jsonl` | `e012d4f28898b390` |
| `v1520-resume/home/.gemini/antigravity-cli/conversation_summaries.db` | `7af5a4262618fbc7` |
| `v1520-sandbox-like/expected.json` | `a37a139c9eaf2f12` |
| `v1520-sandbox-like/home/.gemini/antigravity-cli/brain/5fc08f55-c6c8-428e-bfe0-9a8022540eeb/.system_generated/logs/transcript_full.jsonl` | `7b2843d77d05af5a` |
| `v1520-sandbox-like/home/.gemini/antigravity-cli/conversation_summaries.db` | `39795e1f72af0c6c` |
| `v1520-subagent/expected.json` | `7e09ede05c445574` |
| `v1520-subagent/home/.gemini/antigravity-cli/brain/0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b/.system_generated/logs/transcript_full.jsonl` | `8f51b2a244c130d9` |
| `v1520-subagent/home/.gemini/antigravity-cli/brain/99ca62ba-35cf-42e2-b6e4-c03b494061e9/.system_generated/logs/transcript_full.jsonl` | `5f719ef9594e3d26` |
| `v1520-subagent/home/.gemini/antigravity-cli/conversation_summaries.db` | `3b62ecb7fbb0c109` |
| `v1520-symlink-source/expected.json` | `88103bc126c3e5dd` |
| `v1520-symlink-source/home/.gemini/antigravity-cli/brain/d762e45b-8a4f-4429-b176-7708ade365ce/.system_generated/logs/transcript_full.jsonl` | `569c5e5d8a3dcc0e` |
| `v1520-symlink-source/home/.gemini/antigravity-cli/conversation_summaries.db` | `0e0dc8c006c11bf1` |
| `v1520-tool-error/expected.json` | `b7445c5e67e828de` |
| `v1520-tool-error/home/.gemini/antigravity-cli/brain/74e47b0c-4de6-4365-953f-5f1fd50a2182/.system_generated/logs/transcript_full.jsonl` | `7cbfdb75c085df6c` |
| `v1520-tool-error/home/.gemini/antigravity-cli/conversation_summaries.db` | `af4210eb1245854d` |
| `v153-read-edit/expected.json` | `a8950575d88fdc6d` |
| `v153-read-edit/home/.gemini/antigravity-cli/brain/2887aa4e-efec-4196-85df-33f7c7850efd/.system_generated/logs/transcript_full.jsonl` | `1dd6381c0e1d5461` |
| `v153-read-edit/home/.gemini/antigravity-cli/conversation_summaries.db` | `a3b7fcceb933a5f6` |
| `v153-simple/expected.json` | `40b25558748adb0c` |
| `v153-simple/home/.gemini/antigravity-cli/brain/c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b/.system_generated/logs/transcript_full.jsonl` | `c61e6aa64958663e` |
| `v153-simple/home/.gemini/antigravity-cli/conversation_summaries.db` | `e6ff9758c4ea6332` |
