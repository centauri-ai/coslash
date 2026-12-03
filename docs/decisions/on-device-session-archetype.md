# Session archetypes are on-device derived analytics

- Status: Accepted
- Date: 2026-12-01
- Source: `collector/internal/archetype`, `TestArchetypeGuardMethodsAndRevisionCache`, `TestSharedGroups`

## Decision

Local computes AMBTI from parsed sessions without model calls or uploads. The guarded endpoint returns aggregate values, lengths and fixed descriptions, never prompt, command, path or diff text. Analytics and worker flags stay outside portable records and session revisions. The header is a neutral entry point; only the page fetches and reveals the result.

Filters exclude automation, agent-launched workers, duplicate families and quick sessions using session size, not any scored behavior. Family collapse is scoped by source and harness before comparing opening prompt timestamps: unrelated machines must not collapse on a timestamp coincidence. Missing parser capabilities and untimed rounds remain unknown rather than becoming zero; a completely unavailable axis has no inferred letter.

## Why

The result describes management behavior rather than personality. Sparse data, partial SSH coverage and fixed neutral points can materially change a result. The page shows those limitations and every signal's contribution so users can inspect that judgment.

## Consequences

- Local synthesis contributes only cite-checked decisions. Portable SSH records do not carry structured decision evidence or the local Claude worker flag; the coverage note makes that limitation explicit.
- The endpoint reuses a text-free snapshot from successful local session lists, merging narrower windows without dropping older coverage. It recollects after one minute without an observation. Superseded list attempts cannot replace a newer snapshot; detail revisions and local overlays still invalidate the aggregate memo (`TestArchetypeSnapshotCoverageExpiryAndSupersededPublication`).
- S/N uses delivery (commit or PR) and edits. PRs are not scored again as a separate signal (`TestPRHasNoSeparateShippingWeight`).
- Sessions at once averages each day's peak instead of time-weighted concurrency, so a long solo session cannot hide parallel work (`TestDepthAveragesDailyPeaks`). Claude question digests carry the answer time, so a wait for an answer counts as running and can raise that day's peak.
- Browser activity is a lower bound of sessions with recognized commands, recorded inline browser scripts, or native/code-mode browser calls in Claude and Codex. Opaque script files, package aliases, and other harness tool formats can hide activity. The browser signal never contributes to T/F; no match is unknown, not zero usage (`TestBrowserObservationsAreLowerBoundsNotScoringEvidence`). Local browser markers survive parse caching and cloning but stay outside portable records and revisions. Remote records can contribute recognized commands only.
- Compressed Codex history remains excluded until compressed rollout parsing lands independently. Follow-up lengths remain capped unless a counted marker is present.
- OpenCode, Grok and Pi currently parse skills too; capability rules follow the parsers rather than a historical harness assumption (`internal/archetype/availability.go`).
- Archetype names currently follow the 16Personalities naming set; `internal/archetype/names.go` owns the replaceable table.
- The archetype view is transient. Reload returns to the last ordinary session view.
- Replay pacing follows prompt, work, individual tool markers, actions, reply, decisions and reply gap. Work spans and reply gaps share the playback budget proportionally, with short holds for readability and a 30-second maximum. It follows the growing page until the user scrolls or interacts elsewhere; reduced motion and Show all reveal everything immediately (`Archetype.test.tsx`). The card's copy action writes only the selected group's aggregate result to the clipboard as Markdown, with attribution to the GitHub repository; it does not publish or upload it.
- The neutral header button becomes available after five parsed sessions across the available history, using the existing search index count plus the currently loaded sessions as a lower bound. Date filters do not restrict eligibility. The page computes from available data without source-health or small-sample banners; coverage remains expandable. Loading preserves both columns and uses a reduced-motion-aware mascot on each dimension's track.
- `internal/archetype/testdata/groups.json` holds Go-scored groups that the frontend tests render. Regenerate it with `go test ./internal/archetype -run TestSharedGroups -update` from `collector/`.
