// @vitest-environment jsdom
import { act } from 'react';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { TooltipProvider } from '@/components/ui/tooltip';
import { AmbtiButton } from '@/pages/coslash/components/AmbtiButton';
import { AmbtiCard } from '@/pages/coslash/components/AmbtiCard';
import { ArchetypeReplay } from '@/pages/coslash/components/ArchetypeReplay';
import { ArchetypeResults, ArchetypeView } from '@/pages/coslash/components/ArchetypeView';
import { CoslashHeader } from '@/pages/coslash/components/session-list/CoslashHeader';
import {
  archetypeMarkdown,
  archetypeQuotes,
  draw,
  MAX_REPLAY_MS,
  replay,
  replaySchedule,
  seeded,
  type ArchetypeGroup,
  type ArchetypeResponse,
  type Metrics,
} from '@/pages/coslash/lib/archetype';
import sharedGroups from '../../../../../collector/internal/archetype/testdata/groups.json';

const groups = sharedGroups as unknown as Record<string, ArchetypeGroup>;
const local = { sourceId: 'local', label: 'Local Mac', state: 'ok' };
const response = (all: ArchetypeGroup, extra: Partial<ArchetypeResponse> = {}): ArchetypeResponse => ({
  partial: false,
  sources: [local],
  window: { since: 1794873600000, until: 1796083200000 },
  unstableBelow: 5,
  coverage: {
    listed: 20,
    outsideWindow: 1,
    automation: 1,
    workers: 2,
    mirrors: 1,
    noRecord: 0,
    forkCopies: 2,
    tooSmall: 1,
    kept: 12,
    smallRule: { maxRounds: 2, maxActiveMin: 2 },
  },
  ...extra,
  groups: { all, ...extra.groups },
});
// Replay reads only metrics, rounds and milestones, so these variants need no Go rescoring.
const withMetrics = (group: ArchetypeGroup, metrics: Metrics) => ({
  ...group,
  metrics: { ...group.metrics, ...metrics },
});
const oneRound = { ...groups.ESTJ, rounds: groups.ESTJ.rounds.slice(0, 1) };
const simulations: Record<string, ArchetypeResponse> = {
  ...Object.fromEntries(Object.entries(groups).map(([name, group]) => [name, response(group)])),
  'one round': response(oneRound),
  'no sessions': response({ ...groups.INTJ, sessions: 0, rounds: [] }),
  'one session': response({ ...groups.INTJ, sessions: 1 }),
  'unstable': response({ ...groups.INTJ, sessions: 4 }),
  'partial': response(groups.INTJ, {
    partial: true,
    sources: [local, { sourceId: 'ssh-1', label: 'SSH', state: 'connecting' }],
  }),
  'missing positions': response({
    ...groups.ESTJ,
    milestones: Object.fromEntries(
      Object.entries(groups.ESTJ.milestones).map(([key, value]) => [key, { ...value, at: null }]),
    ),
  }),
  'quiet': response(
    withMetrics(groups.ESTJ, {
      toolsPerPrompt: 0,
      testRunsPerRound: 0,
      decisions: 0,
      keyDecisionsPerSession: 0,
      depth: 1.9,
      reposPerDay: 1,
    }),
  ),
  'two lanes': response(withMetrics(groups.ESTJ, { depth: 2 })),
  'busy': response(
    withMetrics(groups.ESTJ, {
      toolsPerPrompt: 60,
      testRunsPerRound: 3,
      keyDecisionsPerSession: 8,
      depth: 5.4,
      reposPerDay: 6,
    }),
  ),
};
function startPlayback() {
  vi.useFakeTimers();
  vi.setSystemTime(0);
  vi.spyOn(performance, 'now').mockImplementation(() => Date.now());
  vi.stubGlobal(
    'matchMedia',
    vi.fn(() => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() })),
  );
}
beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal(
    'matchMedia',
    vi.fn(() => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() })),
  );
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it.each(Object.entries(simulations))('renders shared simulation %s', (_name, data) => {
  const { container } = render(<ArchetypeResults data={data} seed={123} />);
  const group = data.groups.all;
  const model = replay(group, 123);
  if (group.sessions > 0) {
    expect(screen.getByLabelText(`Type ${group.ambti.code}`)).toBeTruthy();
    expect(screen.getByText(group.ambti.name)).toBeTruthy();
    expect(screen.getByText(group.ambti.description)).toBeTruthy();
    const layout = container.querySelector('[data-archetype-layout]')!;
    expect(layout.firstElementChild?.querySelector('[data-archetype-type]')).toBeTruthy();
    expect(layout.lastElementChild?.hasAttribute('data-archetype-replay')).toBe(true);
    const quote = archetypeQuotes[group.ambti.code];
    if (quote) expect(screen.getByText(`“${quote}”`)).toBeTruthy();
    const characters = container.querySelectorAll<HTMLImageElement>('img[src^="/archetypes/"]');
    if (group.ambti.code.includes('?')) {
      expect(characters).toHaveLength(0);
    } else {
      expect(characters).toHaveLength(group.rounds.length + 1);
      for (const character of characters) {
        expect(character.getAttribute('src')).toBe(`/archetypes/${group.ambti.code}.svg`);
        expect(character.alt).toBe('');
      }
      expect(container.querySelector('[data-archetype-type] img')?.classList.contains('size-40')).toBe(true);
      expect(container.querySelector('[data-transcript] img')?.classList.contains('size-8')).toBe(true);
      for (const avatar of container.querySelectorAll('[data-transcript] img')) {
        const bubble = avatar.parentElement?.previousElementSibling;
        expect(bubble?.textContent).toContain('Your prompt');
        expect(bubble?.textContent).not.toContain('Agent reply');
        expect(bubble?.querySelector('img')).toBeNull();
        expect(avatar.parentElement?.classList.contains('rounded-full')).toBe(true);
      }
    }
    expect(container.querySelectorAll('[data-round]').length).toBe(group.rounds.length);
    expect(container.querySelectorAll('[data-lane]').length).toBe(model.lanes >= 2 ? model.lanes : 0);
    expect(container.querySelectorAll('[data-repo]').length).toBe(model.repos);
    expect(container.querySelectorAll('[data-decision]').length).toBe(model.decisions);
    expect(
      [...container.querySelectorAll('[data-action]')].map((el) => el.getAttribute('data-action')).sort(),
    ).toEqual(model.actions.map((a) => a.key).sort());
    for (const action of model.actions)
      expect(
        container.querySelector(`[data-action="${action.key}"]`)?.classList.contains('border-dashed'),
      ).toBe(action.placement === 'random');
    for (const axis of group.ambti.axes) {
      if (axis.borderline) expect(container.textContent).toContain('Borderline');
      for (const signal of axis.signals)
        if (signal.reason)
          expect(container.textContent).toContain(
            signal.key === 'browser' ? signal.reason : `n/a · ${signal.reason}`,
          );
    }
  }
  expect(container.textContent).not.toMatch(/NaN|undefined|null|Infinity/);
  expect(container.textContent).not.toContain('Unstable results');
  expect(container.textContent).not.toContain('Partial data');
  expect(container.querySelector('[role=alert]')).toBeNull();
});
it('uses deterministic draws and action thresholds', () => {
  const group = groups.ESTJ;
  expect(replay(group, 8)).toEqual(replay(group, 8));
  expect(replay(group, 8)).not.toEqual(replay(group, 9));
  expect(draw([1, 2, 3, 4, 5], () => 0)).toBe(1);
  expect(draw([1, 2, 3, 4, 5], () => 0.5)).toBe(3);
  expect(draw(null, seeded(1))).toBeNull();
  for (const key of [
    'withEdits',
    'editedTested',
    'browser',
    'closed',
    'withPR',
    'withSkill',
    'withAsk',
    'withSub',
    'compacted',
  ]) {
    for (const [share, shown] of [
      [0.49, false],
      [0.51, true],
    ] as const) {
      const shared = withMetrics(group, { withEdits: 0.8, [key]: share });
      expect(replay(shared, 1).actions.some((a) => a.key === key)).toBe(shown);
    }
  }
});
it('retries a failed page request and ignores an obsolete window response', async () => {
  let oldResolve!: (response: Response) => void;
  const fetch = vi
    .fn()
    .mockRejectedValueOnce(new Error('Temporarily unavailable'))
    .mockImplementationOnce(
      () =>
        new Promise<Response>((resolve) => {
          oldResolve = resolve;
        }),
    )
    .mockResolvedValue({ ok: true, json: async () => response(groups.ESTJ) });
  vi.stubGlobal('fetch', fetch);
  const onBack = vi.fn();
  render(<ArchetypeView onBack={onBack} />);
  await screen.findByRole('alert');
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
  fireEvent.change(screen.getByRole('combobox', { name: 'AMBTI window' }), { target: { value: '30' } });
  await screen.findByLabelText('Type ESTJ');
  await act(async () => oldResolve({ ok: true, json: async () => response(groups.INTJ) } as Response));
  expect(screen.queryByLabelText('Type INTJ')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Back to sessions' }));
  expect(onBack).toHaveBeenCalledOnce();
});

it('opens a transient archetype view and returns to the previous session view', async () => {
  const { CoslashLayout } = await import('@/pages/coslash/components/CoslashLayout');
  const { buildReviewIndex } = await import('@/pages/coslash/lib/review');
  const { DEFAULT_SESSION_VIEW_PREFERENCES, saveSessionViewPreferences, loadSessionViewPreferences } =
    await import('@/pages/coslash/lib/session-view-preferences');
  saveSessionViewPreferences({ ...DEFAULT_SESSION_VIEW_PREFERENCES, view: 'insights' });
  const fetch = vi.fn().mockImplementation(async (path: string) => ({
    ok: true,
    json: async () =>
      path.includes('/search/status') ? { state: 'ready', indexed: 5 } : response(groups.ESTJ),
  }));
  vi.stubGlobal('fetch', fetch);
  const changed = vi.fn();
  const props = {
    sessions: [],
    reviewIndex: buildReviewIndex([]),
    latestHandoffs: new Map(),
    onOpenHandoffTarget: () => {},
    machines: [],
    banner: <div role="alert">Session data needs attention</div>,
    range: 'all' as const,
    onRangeChange: () => {},
    onViewChange: changed,
    selectedSessionKey: null,
    onSelectSession: () => {},
    diagnostics: null,
    onSettings: () => {},
    theme: 'light' as const,
    onThemeChange: () => {},
    themeDisabled: false,
    onRetry: () => {},
    onRetrySessions: () => {},
    retrying: false,
    isLoading: false,
    loadError: null,
    synthesisCostVersion: null,
    reviewerOptions: [],
    remoteReviewerOptions: [],
    canRetryRemoteReviewers: false,
    onRetryRemoteReviewers: () => {},
    onReviewStarted: () => {},
  };
  const view = render(<CoslashLayout {...props} />);
  const button = screen.getByRole('button', { name: 'Open your AMBTI' });
  expect(fetch.mock.calls.filter(([path]) => String(path).includes('/archetype'))).toHaveLength(0);
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(button);
  await screen.findByLabelText('Type ESTJ');
  expect(screen.queryByText('Session data needs attention')).toBeNull();
  expect(button.getAttribute('aria-pressed')).toBe('true');
  expect(changed).toHaveBeenLastCalledWith('archetype');
  expect(loadSessionViewPreferences().view).toBe('insights');
  fireEvent.click(screen.getByRole('button', { name: 'Back to sessions' }));
  expect(changed).toHaveBeenLastCalledWith('insights');
  expect(screen.getByText('Session data needs attention')).toBeTruthy();
  expect(button.getAttribute('aria-pressed')).toBe('false');
  view.unmount();
  render(<CoslashLayout {...props} />);
  expect(screen.queryByRole('heading', { name: 'Agent Management Behavior Type Indicator' })).toBeNull();
  sessionStorage.clear();
});

it('reveals prompt, work and reply in sequence and can show all immediately', async () => {
  startPlayback();
  const data = response(oneRound);
  const schedule = replaySchedule(replay(data.groups.all, 1));
  const timing = schedule.rounds[0];
  const view = render(<ArchetypeResults data={data} seed={1} />);
  const { container } = view;
  const round = container.querySelector<HTMLElement>('[data-round="1"]')!;
  expect(round.hidden).toBe(true);
  await act(async () => vi.advanceTimersByTime(schedule.steps[timing.prompt].at));
  expect(round.hidden).toBe(false);
  expect(screen.getByText('Agent at work').closest('[hidden]')).toBeTruthy();
  await act(async () =>
    vi.advanceTimersByTime(schedule.steps[timing.work].at - schedule.steps[timing.prompt].at),
  );
  expect(screen.getByText('Agent at work').closest('[hidden]')).toBeNull();
  expect(screen.getByText(/Agent reply/).closest('[hidden]')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
  expect(screen.getByText(/Agent reply/).closest('[hidden]')).toBeNull();
  const changed = response(groups.ESTJ);
  view.rerender(<ArchetypeResults data={changed} seed={1} />);
  expect(container.querySelector<HTMLElement>('[data-round="1"]')!.hidden).toBe(true);
  const next = replaySchedule(replay(changed.groups.all, 1));
  await act(async () => vi.advanceTimersByTime(next.steps[next.rounds[0].prompt].at));
  expect(container.querySelector<HTMLElement>('[data-round="1"]')!.hidden).toBe(false);
  expect(container.querySelector<HTMLElement>('[data-round="6"]')!.hidden).toBe(true);
});

it('keeps coverage compact and updates the combined type code when changing agents', () => {
  const data = response(groups.INTJ, { groups: { codex: groups.INTP } });
  const { container } = render(<ArchetypeResults data={data} seed={123} />);
  expect(screen.getByLabelText(`Type ${data.groups.all.ambti.code}`).textContent).toBe(
    data.groups.all.ambti.code,
  );
  const details = screen.getByText(/Coverage & limitations/).closest('details')!;
  expect(details.open).toBe(false);
  fireEvent.click(screen.getByText(/Coverage & limitations/));
  expect(details.open).toBe(true);
  fireEvent.click(screen.getByRole('tab', { name: /Codex/ }));
  expect(screen.getByLabelText('Type INTP')).toBeTruthy();
  expect(screen.getByRole('heading', { name: 'What the shape says' })).toBeTruthy();
  expect(container.querySelectorAll('[data-archetype-type] details')).toHaveLength(4);
  expect(container.querySelector('[data-archetype-type] img')?.getAttribute('src')).toBe(
    '/archetypes/INTP.svg',
  );
});

const headerProps = {
  machines: [],
  diagnostics: null,
  onSettings: () => {},
  theme: 'light' as const,
  onThemeChange: () => {},
  themeDisabled: false,
  onRetry: () => {},
  retrying: false,
};
it.each([0, 4, 5])(
  'gates the neutral header button at %i parsed sessions without requesting AMBTI',
  async (parsedSessions) => {
    const fetch = vi.fn();
    vi.stubGlobal('fetch', fetch);
    const onClick = vi.fn();
    render(
      <TooltipProvider>
        <CoslashHeader
          {...headerProps}
          leading={<AmbtiButton parsedSessions={parsedSessions} pressed={false} onClick={onClick} />}
        />
      </TooltipProvider>,
    );
    const button = screen.getByRole('button', { name: 'Open your AMBTI' }) as HTMLButtonElement;
    expect(button.textContent).toBe('AMBTI');
    expect(button.getAttribute('aria-pressed')).toBe('false');
    expect(button.className).toContain('focus-visible:ring-2');
    expect(button.disabled).toBe(parsedSessions < 5);
    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledTimes(parsedSessions < 5 ? 0 : 1);
    expect(fetch).not.toHaveBeenCalled();
    const target = parsedSessions < 5 ? button.parentElement! : button;
    fireEvent.focus(target);
    const tip = await screen.findByRole('tooltip');
    expect(tip.textContent).toContain(
      parsedSessions < 5 ? 'ready once coSlash has parsed at least 5 sessions' : 'Check your AMBTI',
    );
  },
);
it('keeps the loading hero, four runners, and first dimension signals during calculation', async () => {
  const fetch = vi.fn().mockImplementation(() => new Promise(() => {}));
  vi.stubGlobal('fetch', fetch);
  const { container } = render(<ArchetypeView onBack={() => {}} />);
  expect(screen.getByRole('status').textContent).toContain('Finding the patterns');
  expect(container.querySelectorAll('[data-archetype-replay]')).toHaveLength(1);
  expect(container.querySelectorAll('[data-archetype-type]')).toHaveLength(1);
  expect(container.querySelectorAll('[data-loading-axis]')).toHaveLength(4);
  expect(container.querySelectorAll('[data-loading-signal]')).toHaveLength(4);
  expect(container.querySelectorAll('.archetype-runner')).toHaveLength(4);
  expect(container.querySelector('[data-archetype-loading] [data-ambti-hero]')).toBeTruthy();
  expect(
    container
      .querySelector('[data-archetype-loading]')
      ?.firstElementChild?.hasAttribute('data-archetype-type'),
  ).toBe(true);
  fireEvent.change(screen.getByRole('combobox', { name: 'AMBTI window' }), { target: { value: '30' } });
  expect(container.querySelectorAll('[data-loading-signal]')).toHaveLength(4);
});

it('can suppress the shared machine data banner without hiding header controls', () => {
  const props = {
    ...headerProps,
    machines: [{ sourceId: 'ssh', label: 'SSH', state: 'error' as const, complete: false }],
  };
  const view = render(<CoslashHeader {...props} showMachineBanner={false} />);
  expect(screen.queryByRole('alert')).toBeNull();
  expect(screen.getByRole('button', { name: 'Settings' })).toBeTruthy();
  view.rerender(<CoslashHeader {...props} showMachineBanner />);
  expect(screen.getByRole('alert')).toBeTruthy();
});

it('fits the replay into its budget while preserving relative work and gap durations', () => {
  const model = replay(groups.ESTJ, 123);
  model.actions = [];
  model.decisionRounds = [];
  model.rounds = [
    { ...model.rounds[0], work: 10, waitDraw: 5 },
    { ...model.rounds[1], work: 1, waitDraw: null },
  ];
  const schedule = replaySchedule(model);
  expect(schedule.rounds[0].workDuration / schedule.rounds[1].workDuration).toBeCloseTo(10);
  expect(schedule.rounds[0].waitDuration / schedule.rounds[1].workDuration).toBeCloseTo(5);
  expect(schedule.rounds[1].wait).toBeNull();
  for (const n of [1, 6, 20]) {
    model.rounds = Array.from({ length: n }, () => ({
      ...model.rounds[0],
      tools: 120,
      work: 100,
      waitDraw: 120,
    }));
    const result = replaySchedule(model);
    expect(result.steps[result.finale].at + 250).toBeLessThanOrEqual(MAX_REPLAY_MS + 0.001);
    expect(result.steps.every((step, i, steps) => i === 0 || step.at > steps[i - 1].at)).toBe(true);
    expect(result.rounds[0].toolDelay * 120).toBeCloseTo(result.rounds[0].workDuration);
  }
  model.rounds = [{ ...model.rounds[0], tools: 0, work: 0, waitDraw: null }];
  expect(replaySchedule(model).steps.every((step) => Number.isFinite(step.at))).toBe(true);
});
it('copies the card quote and score summary with the selected scope and exact attribution', async () => {
  let resolve!: () => void;
  const writeText = vi.fn(
    (_text: string) =>
      new Promise<void>((done) => {
        resolve = done;
      }),
  );
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  const group = groups.INTJ;
  render(<AmbtiCard group={group} label="Codex" />);
  const button = screen.getByRole('button', { name: 'Copy AMBTI results as Markdown' }) as HTMLButtonElement;
  fireEvent.click(button);
  expect(button.disabled).toBe(true);
  expect(screen.queryByText('Copied to clipboard')).toBeNull();
  const markdown = writeText.mock.calls[0][0];
  expect(markdown).toBe(archetypeMarkdown(group, 'Codex'));
  expect(markdown).toContain('# AMBTI: INTJ — The Architect');
  expect(markdown).toContain('> “First, the architecture.”');
  expect(markdown).not.toContain('###');
  expect(markdown).not.toContain('double weight');
  expect(markdown).not.toContain('Usage patterns');
  expect(markdown).toContain(`Codex · ${group.sessions} sessions`);
  expect(markdown.split('\n').at(-1)).toBe(
    'Measured by [coSlash (open-source)](https://github.com/centauri-ai/coslash)',
  );
  await act(async () => resolve());
  expect(screen.getByRole('status').textContent).toBe('Copied to clipboard');
  expect(button.disabled).toBe(false);
  const missing = archetypeMarkdown(groups['axis-unavailable']);
  expect(missing).toContain('- T/F: not recorded');
  expect(missing).not.toContain('> “');
  expect(archetypeMarkdown(groups['borderline-EI'])).toContain('(borderline)');
});
it('allows retry after clipboard failure and ignores a previous result completion', async () => {
  let reject!: (error: Error) => void;
  const writeText = vi
    .fn()
    .mockRejectedValueOnce(new Error('denied'))
    .mockImplementationOnce(
      () =>
        new Promise<void>((_, fail) => {
          reject = fail;
        }),
    )
    .mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  const view = render(<AmbtiCard group={groups.INTJ} />);
  const button = screen.getByRole('button', { name: 'Copy AMBTI results as Markdown' });
  fireEvent.click(button);
  await screen.findByRole('alert');
  fireEvent.click(button);
  view.rerender(<AmbtiCard group={groups.ESTJ} />);
  fireEvent.click(button);
  await screen.findByText('Copied to clipboard');
  await act(async () => reject(new Error('old request')));
  expect(screen.queryByRole('alert')).toBeNull();
  expect(writeText.mock.calls[2][0]).toContain('ESTJ');
});

it('follows new steps until the user scrolls or focuses outside the replay', async () => {
  startPlayback();
  const schedule = replaySchedule(replay(oneRound, 1));
  const timing = schedule.rounds[0];
  const { container } = render(
    <div data-archetype-scroll>
      <ArchetypeReplay group={oneRound} />
      <button>Other action</button>
    </div>,
  );
  const page = container.querySelector<HTMLElement>('[data-archetype-scroll]')!;
  Object.defineProperty(page, 'clientHeight', { value: 600 });
  page.getBoundingClientRect = () => ({ bottom: 600 }) as DOMRect;
  const scroll = vi.fn();
  const placeSteps = () =>
    container.querySelectorAll<HTMLElement>('[data-replay-step]').forEach((el) => {
      el.getBoundingClientRect = () => ({ bottom: 900 }) as DOMRect;
      el.scrollIntoView = scroll;
    });
  placeSteps();
  await act(async () => vi.advanceTimersByTime(schedule.steps[timing.prompt].at));
  expect(scroll).toHaveBeenCalledTimes(1);
  fireEvent.wheel(page);
  await act(async () =>
    vi.advanceTimersByTime(schedule.steps[timing.work].at - schedule.steps[timing.prompt].at),
  );
  expect(scroll).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByRole('button', { name: 'Replay' }));
  placeSteps();
  await act(async () => vi.advanceTimersByTime(schedule.steps[timing.prompt].at));
  expect(scroll).toHaveBeenCalledTimes(2);
  fireEvent.focusIn(screen.getByRole('button', { name: 'Other action' }));
  await act(async () =>
    vi.advanceTimersByTime(schedule.steps[timing.work].at - schedule.steps[timing.prompt].at),
  );
  expect(scroll).toHaveBeenCalledTimes(2);
});

it.each(['settings', 'sessions'] as const)(
  'explains missing decisions and opens %s only on request',
  async (destination) => {
    const onSettings = vi.fn();
    const onBrowseSessions = vi.fn();
    const fetch = vi.fn();
    vi.stubGlobal('fetch', fetch);
    render(
      <AmbtiCard
        group={groups['left-out-decisions']}
        onSettings={onSettings}
        onBrowseSessions={onBrowseSessions}
      />,
    );
    const help = screen.getByRole('button', { name: 'About this signal', hidden: true });
    help.closest('details')!.open = true;
    fireEvent.click(help);
    expect(screen.getByRole('dialog').textContent).toContain('five cited decisions');
    expect(screen.getByRole('dialog').textContent).toContain('local sessions');
    expect(screen.getByRole('dialog').textContent).toContain('paid models can incur charges');
    expect(fetch).not.toHaveBeenCalled();
    expect(onSettings).not.toHaveBeenCalled();
    expect(onBrowseSessions).not.toHaveBeenCalled();
    fireEvent.click(
      screen.getByRole('button', { name: destination === 'settings' ? 'Open Settings' : 'Browse sessions' }),
    );
    await waitFor(() =>
      expect(destination === 'settings' ? onSettings : onBrowseSessions).toHaveBeenCalledTimes(1),
    );
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(destination === 'settings' ? onBrowseSessions : onSettings).not.toHaveBeenCalled();
  },
);

it('keeps the explanation accessible when decision evidence is available', () => {
  render(<AmbtiCard group={groups.ESTJ} />);
  const help = screen.getByRole('button', { name: 'About this signal', hidden: true });
  help.closest('details')!.open = true;
  fireEvent.click(help);
  expect(screen.getByRole('dialog').textContent).toContain('divided by all cited decisions');
  expect(screen.getByRole('dialog').textContent).toContain('50% share is neutral');
  expect(screen.getByRole('dialog').textContent).toContain('To add decision evidence');
});

it('states each signal lean as the strength toward its letter', () => {
  const group = structuredClone(groups.ESTJ);
  const [delivery, edits] = group.ambti.axes[1].signals;
  edits.pull = 0.5;
  delivery.value = 0;
  delivery.pull = 0;
  render(<AmbtiCard group={group} />);
  expect(screen.getByText('100% toward N')).toBeTruthy();
  expect(screen.getByText('Neutral point')).toBeTruthy();
  expect(screen.getAllByText('75% toward T')).toHaveLength(2);
});
it('starts with the first dimension expanded and preserves unknown scores without a marker', () => {
  const { container } = render(<AmbtiCard group={groups['axis-unavailable']} />);
  const axes = container.querySelectorAll('details');
  expect([...axes].map((axis) => axis.open)).toEqual([true, false, false, false]);
  expect(axes[2].querySelector('summary')?.textContent).toContain('Unrecorded');
  expect(axes[2].querySelector('summary [style]')).toBeNull();
  expect(screen.getByLabelText(`Type ${groups['axis-unavailable'].ambti.code}`)).toBeTruthy();
});

it('shows observed browser activity as a lower bound without a directional lean', () => {
  const group = structuredClone(groups.ESTJ);
  const browser = group.ambti.axes[2].signals.find((signal) => signal.key === 'browser')!;
  browser.value = 0.23;
  const { container } = render(<AmbtiCard group={group} />);
  expect(screen.getByText('≥23%')).toBeTruthy();
  expect(container.textContent).toContain('browser detection is incomplete');
  expect(browser.pull).toBeNull();
  expect(group.ambti.axes[1].signals.map((signal) => signal.key)).toEqual(['closed', 'withEdits']);
});
