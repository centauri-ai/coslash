// Package agy reads Antigravity CLI (agy) and Antigravity Desktop sessions for coSlash Local.
//
// Antigravity stores each conversation under ~/.gemini/antigravity-cli (CLI) and
// ~/.gemini/antigravity (Desktop), or a single $AGY_HOME override used by tests:
//
//   - conversation_summaries.db: SQLite (WAL) index with one row per
//     conversation: workspace URIs, parent conversation, agent name, battle
//     group, status. The row is a placeholder while agy runs and can stay
//     RUNNING after a kill, so it is never used for liveness or change
//     detection.
//   - brain/<id>/.system_generated/logs/transcript_full.jsonl: one JSON line
//     per finished step. This is the only content source. Output tokens
//     already include thinking; agy 1.5.20 adds a per-line model.
//   - presence/<id>.lock: kept forever; agy holds a flock on it only while the
//     conversation runs.
//   - conversations/<id>.db: protobuf trajectories. Never opened.
//
// The package only reads. Opening the WAL index may create SQLite -wal/-shm
// side files, as with the OpenCode reader; existing files are never modified.
package agy
