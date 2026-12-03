export type Metrics = Record<string, number | null>;
export type Spread = [number, number, number, number, number];
export type ArchetypeRound = {
  plen: number | null;
  alen: number | null;
  d: number | null;
  wait: number | null;
  dSpread: Spread | null;
  waitSpread: Spread | null;
  ask: number;
  sub: number;
  plan: number;
  comp: number;
  you: number;
  agent: number;
};
export type ArchetypeSignal = {
  key: string;
  label: string;
  value: number | null;
  pull: number | null;
  toward: string;
  weight: number;
  reason?: string;
};
export type ArchetypeAxis = {
  pair: string;
  first: string;
  second: string;
  letter: string;
  score: number | null;
  strength: number | null;
  borderline: boolean;
  signals: ArchetypeSignal[];
};
export type ArchetypeGroup = {
  sessions: number;
  metrics: Metrics;
  rounds: ArchetypeRound[];
  milestones: Record<string, { share: number | null; at: number | null }>;
  ambti: { code: string; name: string; description: string; axes: ArchetypeAxis[] };
};
export type ArchetypeResponse = {
  partial: boolean;
  sources: { sourceId: string; label: string; state: string }[];
  window: { since: number; until: number };
  unstableBelow: number;
  coverage: {
    listed: number;
    outsideWindow: number;
    automation: number;
    workers: number;
    mirrors: number;
    noRecord: number;
    forkCopies: number;
    tooSmall: number;
    kept: number;
    smallRule: { maxRounds: number; maxActiveMin: number };
  };
  groups: Record<string, ArchetypeGroup>;
};
export const percent = (value: number | null | undefined) =>
  value == null ? 'n/a' : `${Math.round(value * 100)}%`;
export const count = (value: number | null | undefined) =>
  value == null ? 'n/a' : new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 }).format(value);
export function minutes(value: number | null | undefined): string {
  if (value == null) return 'not recorded';
  if (value < 1) return `${Math.round(value * 60)}s`;
  if (value < 60) return `${count(value)}m`;
  return `${Math.floor(value / 60)}h ${Math.round(value % 60)}m`;
}
export function signalValue(key: string, value: number | null): string {
  if (value == null) return 'n/a';
  if (key === 'browser') return value > 0 ? `≥${Math.floor(value * 100)}%` : 'n/a';
  if (key === 'turnTime') return minutes(value);
  return ['depth', 'reposPerDay', 'rounds', 'testRunsPerRound'].includes(key) ? count(value) : percent(value);
}
export function seeded(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state += 0x6d2b79f5;
    let t = Math.imul(state ^ (state >>> 15), 1 | state);
    t ^= t + Math.imul(t ^ (t >>> 7), 61 | t);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
export function draw(spread: Spread | null, random: () => number): number | null {
  if (spread == null) return null;
  const p = 0.1 + random() * 0.8;
  const quantiles = [0.1, 0.25, 0.5, 0.75, 0.9];
  const i = Math.min(3, quantiles.findIndex((q) => q >= p) - 1);
  const index = Math.max(0, i);
  return (
    spread[index] +
    ((spread[index + 1] - spread[index]) * (p - quantiles[index])) / (quantiles[index + 1] - quantiles[index])
  );
}
export type ReplayAction = {
  key: string;
  label: string;
  share: number;
  base: string;
  round: number;
  placement: 'recorded' | 'command' | 'random';
  at: number | null;
};
export function replay(group: ArchetypeGroup, seed: number) {
  const random = seeded(seed);
  const m = group.metrics;
  let clock = 0;
  const rounds = group.rounds.map((round) => {
    const work = draw(round.dSpread, random);
    const wait = draw(round.waitSpread, random);
    const start = clock;
    clock += (work ?? 0) + (wait ?? 0);
    const scale =
      work != null && m.turnTime != null && m.turnTime > 0
        ? Math.max(0.25, Math.min(3, work / m.turnTime))
        : 1;
    return {
      ...round,
      work,
      waitDraw: wait,
      clock: start,
      tools: m.toolsPerPrompt == null ? null : Math.round(m.toolsPerPrompt * scale),
      tests: m.testRunsPerRound == null ? null : m.testRunsPerRound * scale,
    };
  });
  const weightedRound = (weight: (round: ArchetypeRound) => number) => {
    const weights = group.rounds.map(weight);
    const total = weights.reduce((sum, value) => sum + value, 0);
    let point = random() * total;
    for (let i = 0; i < group.rounds.length; i++) {
      point -= weights[i];
      if (point < 0) return i;
    }
    return Math.floor(random() * rounds.length);
  };
  const actions: ReplayAction[] = [];
  for (const [key, label, className, recorded] of [
    ['withEdits', 'Edits files', null, null],
    ['editedTested', 'Tests the edits', 'testBuild', null],
    ['browser', 'Checks in a browser', 'browser', null],
    ['closed', 'Commits or opens a PR', 'commit', null],
    ['withPR', 'Opens a pull request', 'pr', null],
    ['withSkill', 'Loads a skill', null, null],
    ['withAsk', 'Asks you', null, 'ask'],
    ['withSub', 'Spawns a subagent', null, 'sub'],
    ['compacted', 'Compacts context', null, 'comp'],
  ] as const) {
    const share = m[key];
    if (
      share == null ||
      share <= 0.5 ||
      (key === 'editedTested' && (m.withEdits == null || m.withEdits <= 0.5))
    )
      continue;
    const milestone =
      className === 'commit' && group.milestones.commit?.at == null
        ? group.milestones.pr
        : className == null
          ? null
          : group.milestones[className];
    const at = milestone?.at ?? null;
    const round =
      recorded != null
        ? weightedRound((round) => round[recorded])
        : at == null
          ? Math.floor(random() * rounds.length)
          : Math.min(rounds.length - 1, Math.floor(at * rounds.length));
    actions.push({
      key,
      label,
      share,
      base: key === 'editedTested' ? 'of editing sessions' : 'of sessions that record this',
      round,
      placement: recorded ? 'recorded' : className ? 'command' : 'random',
      at,
    });
  }
  const decisions = Math.round(m.keyDecisionsPerSession ?? 0);
  const decisionRounds = Array.from({ length: decisions }, () =>
    weightedRound((round) => round.you + round.agent),
  );
  const you = (m.decisions ?? 0) >= 5 && m.youShare != null ? Math.round(decisions * m.youShare) : null;
  return {
    rounds,
    actions,
    decisions,
    decisionRounds,
    you,
    lanes: Math.floor(m.depth ?? 0),
    repos: Math.round(m.reposPerDay ?? 0),
  };
}

export const archetypeQuotes: Record<string, string> = {
  INTJ: 'First, the architecture.',
  INTP: 'But what if we tried…',
  ENTJ: 'You take the API. I’ll steer.',
  ENTP: 'I have two better ideas.',
  INFJ: 'Let’s remember why we’re here.',
  INFP: 'There’s something good in this.',
  ENFJ: 'We can build this together.',
  ENFP: 'Ooh. What’s over there?',
  ISTJ: 'One thing at a time. Correctly.',
  ISFJ: 'I’ve got your edge cases.',
  ESTJ: 'All right. Let’s ship it.',
  ESFJ: 'Quick check-in. Need anything?',
  ISTP: 'Hand me the tiny wrench.',
  ISFP: 'A little more like this.',
  ESTP: 'Let’s see if it works.',
  ESFP: 'Wait until you see this.',
};

export function archetypeMarkdown(group: ArchetypeGroup, label = 'All agents'): string {
  const type = group.ambti;
  const axes = type.axes.map((axis) => {
    if (axis.strength == null || axis.letter === '?')
      return `- ${axis.pair[0]}/${axis.pair[1]}: not recorded`;
    const name = axis.letter === axis.pair[0] ? axis.first : axis.second;
    return `- **${axis.letter} — ${name}:** ${percent(axis.strength)}${axis.borderline ? ' (borderline)' : ''}`;
  });
  const quote = archetypeQuotes[type.code];
  return [
    `# AMBTI: ${type.code} — ${type.name}`,
    '',
    'Agent Management Behavior Type Indicator',
    '',
    ...(quote ? [`> “${quote}”`, ''] : []),
    type.description,
    '',
    `${label} · ${group.sessions} sessions`,
    '',
    ...axes,
    '',
    'Measured by [coSlash (open-source)](https://github.com/centauri-ai/coslash)',
  ].join('\n');
}

export const MAX_REPLAY_MS = 30_000;

export function replaySchedule(model: ReturnType<typeof replay>) {
  const duration = Math.min(MAX_REPLAY_MS, Math.max(6000, model.rounds.length * 3000));
  const workWeights = model.rounds.map((round) => Math.max(0, round.work ?? 1));
  const waitWeights = model.rounds.map((round, i) =>
    i < model.rounds.length - 1 ? Math.max(0, round.waitDraw ?? 0) : 0,
  );
  const weightTotal = [...workWeights, ...waitWeights].reduce((sum, value) => sum + value, 0);
  const eventCount = model.rounds.reduce(
    (sum, round, i) =>
      sum +
      3 +
      model.actions.filter((a) => a.round === i).length +
      Number(model.decisionRounds.includes(i)) +
      Number(i < model.rounds.length - 1 && round.waitDraw != null),
    1,
  );
  const available = duration - 200 - 250;
  const beat = Math.min(220, (available * 0.35) / eventCount);
  const weightedBudget = available - beat * eventCount;
  let at = 200;
  const steps: { at: number }[] = [];
  const add = (delay: number) => {
    at += delay;
    steps.push({ at });
    return steps.length - 1;
  };
  const rounds = model.rounds.map((round, i) => {
    const prompt = add(beat);
    const work = add(beat);
    const workDuration =
      weightTotal > 0
        ? (weightedBudget * workWeights[i]) / weightTotal
        : weightedBudget / Math.max(1, model.rounds.length);
    const waitDuration = weightTotal > 0 ? (weightedBudget * waitWeights[i]) / weightTotal : 0;
    at += workDuration;
    const actions = Object.fromEntries(
      model.actions.filter((action) => action.round === i).map((action) => [action.key, add(beat)]),
    );
    const reply = add(beat);
    const decisions = model.decisionRounds.includes(i) ? add(beat) : null;
    const wait = i < model.rounds.length - 1 && round.waitDraw != null ? add(beat) : null;
    at += waitDuration;
    return {
      prompt,
      work,
      actions,
      reply,
      decisions,
      wait,
      workDuration,
      waitDuration,
      toolDelay: workDuration / Math.max(1, Math.min(round.tools ?? 0, 120)),
    };
  });
  return { steps, rounds, finale: add(beat), duration };
}
