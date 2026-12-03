# AMBTI: how you work with agents

[coSlash](../README.md) turns your coding-agent history into a picture of your working habits: a replay of your typical session, your **AMBTI (Agent Management Behavior Type Indicator)**, and the signals behind each result. Use it to explore how you delegate, check work, and move between projects.

The result describes recorded usage, not personality or ability. There is no best type. A different project, agent, or time window can produce a different result.

![AMBTI result card with its character and four dimensions, then a replay of a typical session](media/ambti.gif)

## Open AMBTI

1. [Install coSlash](install.md) and let it parse at least five sessions.
2. Select **AMBTI** in the session header. Eligibility uses available history, regardless of the session list's date filter.
3. Choose a window of **7, 14, 30, 45, or 90 days**, then compare **All** agents with an individual agent group.
4. Select a dimension to expand its signals; the first dimension starts open. Replay the typical session or copy the selected group's result as Markdown.

The default window is 14 days. Five parsed sessions unlock the page, but some may be excluded from the calculation; an unlocked page can still have no qualifying sessions. Returning to the session list or reloading preserves your ordinary session view.

## Read your AMBTI

Each letter describes one dimension of your recorded work:

| Dimension | First pole | Second pole |
| --- | --- | --- |
| E / I | **Ensemble:** more concurrent sessions and movement between repositories | **Immersed:** more focused, sustained sessions |
| S / N | **Shipper:** more recorded edits, commits, and pull requests | **Navigator:** less delivery activity recorded in the window |
| T / F | **Test-led:** more recorded tests and builds | **Feel-led:** fewer of those checks recorded |
| J / P | **Judge:** more human decisions and frequent guidance | **Patron:** more room for agents to work between interventions |

The percentage is the strength of the selected pole in the scoring formula, not a confidence estimate. A star marks a signal with double weight. **Borderline** means the score is within three percentage points of the midpoint. **Unrecorded** (`?`) means the entire dimension lacks usable signals.

Each complete type has a companion character, shown on the type card and beside your prompts in the replay. Ensemble (E) characters have companion bots; immersed (I) characters work solo. Purple, green, blue, and yellow distinguish the four type families. An incomplete type uses a neutral bot instead.

### The 16 types

Names are shorthand for combinations of the four dimensions. Read the underlying signals before drawing conclusions from a name.

![The 16 AMBTI types. Analysts: INTJ The Architect, immerse yourself in a line of work, test its foundations, and steer key choices; INTP The Logician, explore deeply with an agent, test ideas, and allow the design to evolve; ENTJ The Commander, direct several lines of exploration and use evidence to choose the next move; ENTP The Debater, explore across agents, test competing approaches, and leave the route open. Diplomats: INFJ The Advocate, stay immersed in the problem and guide the agent with a strong sense of direction; INFP The Mediator, give a focused agent room to explore and shape what comes next; ENFJ The Protagonist, guide an agent ensemble through ideas with a clear human point of view; ENFP The Campaigner, send agents into several ideas and follow promising possibilities. Sentinels: ISTJ The Logistician, work deeply with an agent, verify details, and guide delivery; ISFJ The Defender, stay close to one agent and steadily guide its work toward a useful result; ESTJ The Executive, coordinate an agent fleet, check the work, and drive delivery; ESFJ The Consul, keep several agents moving toward delivery with frequent human guidance. Explorers: ISTP The Virtuoso, give one agent room to build, using checks to keep the result grounded; ISFP The Adventurer, settle into a focused build and let the agent find a practical path; ESTP The Entrepreneur, run agents in parallel, experiment through checks, and leave room to deliver; ESFP The Entertainer, juggle agents, trust visible progress, and let implementation find its rhythm.](media/ambti-characters.png)

If any dimension is unavailable, the card is named **Still taking shape** instead.

## How the metrics are calculated

Calculations use qualifying sessions in the selected window and agent group. A **round** starts with a timestamped user prompt and ends at the latest recorded non-prompt event in that turn. A round without a usable end time has unknown timing.

Unless stated otherwise, a session percentage uses only sessions whose agent parser supports that activity. An unsupported activity is unknown; a supported activity with no recorded occurrence counts as zero. Medians use linear interpolation between adjacent sorted observations.

### Signals that determine the letters

The last column shows **low / neutral / high** values used to scale each signal. They are fixed scoring choices, not population benchmarks. Percentages refer to qualifying sessions unless another denominator is stated.

| Signal | Calculation | Pull and weight | Low / neutral / high |
| --- | --- | --- | --- |
| Sessions at once | Average daily peak: on each calendar day with at least 30 minutes of running time, the most sessions running together for at least 5 minutes in total. A session runs from a prompt to its last recorded activity in that round, including any wait for your answer to its question. | E, double | 1 / 1.5 / 3 |
| Repos per day | Mean distinct repositories per active calendar day, including each day crossed by a timed round. | E | 1 / 2 / 5 |
| Sessions with subagents | Sessions with at least one recorded subagent ÷ sessions supporting subagents. | E | 0% / 15% / 100% |
| Sessions compacted | Sessions with at least one compaction ÷ sessions supporting compactions. | I | 0% / 25% / 100% |
| Sessions with a commit or PR | Sessions with a parsed commit or pull-request creation ÷ sessions supporting commands. | S, double | 0% / 50% / 100% |
| Sessions with edits | Sessions with recorded file edits ÷ sessions supporting edits. | S | 0% / 50% / 100% |
| Editing sessions tested | Editing sessions with a recognized test/build command ÷ editing sessions supporting commands. | T, double | 0% / 50% / 100% |
| Test/build runs per round | Recognized test/build command entries ÷ total rounds in sessions supporting commands. | T | 0 / 0.5 / 3 |
| Sessions with recorded browser activity | Sessions with recognized browser activity ÷ all qualifying sessions; shown as a lower bound, or unavailable when nothing is detected. | Excluded from scoring | Not applicable |
| Decisions made by you | Human-attributed cited decisions ÷ all cited decisions; omitted below five decisions. | J, double | 0% / 50% / 100% |
| Agent minutes per round | Median duration across all timed rounds. | P | 0 / 2 / 10 minutes |
| Rounds per session | Median number of timestamped prompt rounds per session. | J | 0 / 6 / 20 |
| Sessions asking you | Sessions with a recorded question event ÷ sessions supporting questions. | J | 0% / 20% / 100% |
| Sessions using skills | Sessions with at least one recorded skill ÷ sessions supporting skills. | J | 0% / 30% / 100% |

For each signal, the low value maps to 0, neutral to 0.5, and high to 1, with linear interpolation on either side and values outside the range clamped. Compaction and agent-minutes signals reverse that scale because they pull toward the second pole. The dimension score is the weighted mean of available scoring signals; the browser observation is displayed separately and has no scoring weight. A score of at least 0.5 selects the first letter; otherwise it selects the second. Strength is the larger of the score and its complement.

For example, a daily peak of two sessions at once maps to 0.67 toward E: neutral is 1.5 sessions, and the upper endpoint is three. Its double weight makes it twice as influential as each other available E/I signal.

Expand **J / P** and select **About this signal** to see how decision attribution is calculated, along with optional synthesis setup instructions and shortcuts to Settings and your sessions. This explanation remains available after enough decisions have been collected. Enable synthesis by choice, open substantial local sessions in the selected window, and let their summaries finish before reopening AMBTI. The threshold is five cited decisions across the selected group, not five sessions or five human decisions.

### Timing, activity, and cost

| Metric | Calculation |
| --- | --- |
| Active time | Median of each timed session's summed round durations. This is recorded elapsed work time, not CPU time. |
| Wall time | Median elapsed time from the first prompt to the latest round event, for sessions with timed activity. |
| Reply gap | Median gap between a timed round's end and the next prompt; negative gaps and gaps over two hours are excluded. |
| Tool calls per prompt | Median of each supported session's total tool calls divided by its round count. |
| Files per editing session | Median count of recorded file-edit entries among sessions with edits. |
| Decisions per session | Total cited decisions divided by qualifying sessions. Only decisions with checked citations and evidence count. |
| Same-repo overlap | Share of sessions with timed activity that overlap another agent's session in the same repository. |
| Handoffs | Number of timed sessions followed within 30 minutes by another agent's session in the same repository; each originating session counts at most once. This infers proximity, not an explicit handoff action. |
| Session cost | Median known session cost, including recorded subagent costs. A session is excluded from cost calculations if its own cost or any subagent cost is unknown. |
| Cost at the 75th percentile | Interpolated 75th percentile of the same known session costs. |
| First milestone | Median relative position of the first matching command entry among sessions containing that milestone: `(entry index + 0.5) / command count`, using a zero-based index. |

Repository grouping uses the final component of a repository URL or working directory, with recognized worktree paths collapsed. Separate repositories with the same final name can therefore be grouped together. Calendar-day calculations use the collector's timezone.

Test/build recognition includes common test, build, lint, and type-check commands. Browser recognition includes supported shell commands, recorded inline Node/Python scripts with browser imports and operations, and recognized Claude/Codex MCP browser calls (including Codex code-mode calls). It does not execute code or open current script files to infer historical activity. Opaque scripts, npm aliases, and unsupported tool formats can hide browser use, so this is a lower bound and is excluded from T/F scoring. A missing match means unknown usage, not zero use. One recorded command entry counts at most once per class, even if it contains several matching commands. Recorded commands indicate attempts; these metrics do not establish that checks passed or changes shipped.

## What the replay represents

The replay is a **composite**, not a recording of a particular session. Sessions are aligned to the rounded median round count. Each position uses median prompt/reply lengths and sampled work/reply-gap durations from the 10th–90th percentile range. Text is represented by bars; no prompt or reply text appears.

Tool counts scale with sampled work time. Actions appear when more than half of eligible sessions record them. Their placement uses command positions or recorded round activity where available; other actions are placed randomly and marked with dashed borders. Decisions use their recorded distribution across rounds, with human attribution shown only when at least five cited decisions are available.

Playback lasts at most 30 seconds. Longer work spans and reply gaps receive proportionally more time. **Replay** generates another sample, **Show all** reveals the whole session immediately, and reduced-motion preferences also reveal everything immediately. Automatic scrolling stops when you scroll or interact outside the replay.

## Coverage and privacy

The window selects sessions by their first timestamped prompt. The calculation excludes automated entrypoints, locally marked agent workers, known SSH mirrors, duplicate fork/resume families, missing full records, and quick sessions with at most two rounds and under two active minutes. Untimed sessions are not excluded merely for lacking a duration. Fork/resume collapse is scoped to the same source and agent, retaining the longest session with the same opening timestamp.

Open **Coverage & limitations** to inspect exclusions. Parser capabilities differ between agents. Compressed Codex history is not included; follow-up prompt lengths may be capped at 280 characters unless a truncation marker records the omitted length. Remote records do not carry local worker or browser-tool markers or cited synthesis decisions; recognized browser commands can still be counted. Small samples and missing signals can change the result substantially.

Archetype calculation runs on your device with **no model calls or uploads**. It can use existing cited decisions from optional [AI synthesis](synthesis.md), but opening this page does not run synthesis. The API returns aggregates, lengths, and fixed descriptions rather than transcript text, commands, paths, or diffs. **Copy results** writes the selected group's type, character quote, description, session count, and dimension scores to your clipboard as Markdown; it does not publish it.

See [data and privacy](data-and-privacy.md) for coSlash's broader data handling, and [the archetype decision](decisions/on-device-session-archetype.md) for implementation constraints. The [calculation code](../collector/internal/archetype/) and [replay model](../frontend/src/pages/coslash/lib/archetype.ts) are the source of truth for the current formulas.
