import { useEffect, useMemo, useRef, useState } from 'react';
import { CheckCheck, Diamond, Folder, GitBranch, Layers, RotateCcw, Sparkles } from 'lucide-react';
import { cn } from '@/lib/utils';
import { ArchetypeCharacter } from '@/pages/coslash/components/ArchetypeCharacter';
import {
  count,
  MAX_REPLAY_MS,
  minutes,
  percent,
  replay,
  replaySchedule,
  type ArchetypeGroup,
  type Spread,
} from '@/pages/coslash/lib/archetype';
import './archetype-replay.css';

const actionColors: Record<string, string> = {
  withEdits: 'border-warning text-warning-fg bg-warning-bg',
  editedTested: 'border-success text-success-fg bg-success-bg',
  browser: 'border-info text-info-fg bg-info-bg',
  closed: 'border-success text-success-fg bg-success-bg',
  withPR: 'border-pi text-pi bg-pi-bg',
  withSkill: 'border-pi text-pi bg-pi-bg',
  withAsk: 'border-warning text-warning-fg bg-warning-bg',
  withSub: 'border-info text-info-fg bg-info-bg',
  compacted: 'border-warning text-warning-fg bg-warning-bg',
};
const milestones: Record<string, { label: string; color: string }> = {
  testBuild: { label: 'Test/build', color: 'bg-success' },
  browser: { label: 'Browser', color: 'bg-info' },
  commit: { label: 'Commit', color: 'bg-warning' },
  push: { label: 'Push', color: 'bg-coslash-muted' },
  pr: { label: 'PR', color: 'bg-pi' },
};
function typical(spread: Spread | null) {
  return spread == null ? 'timing not recorded' : `typical ${minutes(spread[1])}–${minutes(spread[3])}`;
}
export function SkeletonText({
  length,
  label,
  prompt = false,
  loading = false,
}: {
  length: number | null;
  label: string;
  prompt?: boolean;
  loading?: boolean;
}) {
  return (
    <div
      className={cn('min-w-0 rounded-lg border p-3', {
        'border-info bg-info-bg w-4/5 self-end': prompt,
        'border-coslash-line bg-coslash-surface w-[94%]': !prompt,
      })}
    >
      <p
        className={cn('flex flex-wrap items-baseline gap-x-2 gap-y-1 pb-2 text-xs font-semibold', {
          'text-info-fg': prompt,
          'text-success-fg': !prompt,
        })}
      >
        {label}
        <span className="text-coslash-muted font-mono text-[10px] font-normal">
          {!loading && (length == null ? 'length not recorded' : `~${count(Math.round(length))} characters`)}
        </span>
      </p>
      <div aria-hidden="true" className="space-y-1.5">
        {Array.from(
          { length: Math.max(1, Math.min(prompt ? 4 : 7, Math.ceil((length ?? 0) / (prompt ? 90 : 340)))) },
          (_, i) => (
            <div
              key={i}
              className={cn('h-1.5 rounded-full', { 'bg-info': prompt, 'bg-coslash-line': !prompt })}
              style={{ width: `${i === 0 ? 94 : 42 + ((i * 17) % 52)}%`, opacity: prompt ? 0.25 : 1 }}
            />
          ),
        )}
      </div>
    </div>
  );
}
export function ArchetypeReplay({ group, seed: initialSeed = 1 }: { group: ArchetypeGroup; seed?: number }) {
  const [seed, setSeed] = useState(initialSeed);
  const model = useMemo(() => replay(group, seed), [group, seed]);
  const schedule = useMemo(() => replaySchedule(model), [model]);
  const [playback, setPlayback] = useState({ model, step: -1, showAll: false });
  const [reduced, setReduced] = useState(
    () => typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches,
  );
  const root = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const started = useRef(0);
  const step = playback.model === model ? playback.step : -1;
  const showAll = reduced || (playback.model === model && playback.showAll);
  const revealed = (index: number | null) => index != null && (showAll || step >= index);
  useEffect(() => {
    const media = window.matchMedia('(prefers-reduced-motion: reduce)');
    const update = () => setReduced(media.matches);
    media.addEventListener('change', update);
    return () => media.removeEventListener('change', update);
  }, []);
  useEffect(() => {
    following.current = true;
    started.current = performance.now();
    const page = root.current?.closest('[data-archetype-scroll]');
    const stopFollowing = () => {
      following.current = false;
    };
    const stopForKey = (event: Event) => {
      if (
        ['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '].includes(
          (event as KeyboardEvent).key,
        )
      )
        stopFollowing();
    };
    const stopOutsideReplay = (event: Event) => {
      if (!root.current?.contains(event.target as Node)) stopFollowing();
    };
    page?.addEventListener('wheel', stopFollowing, { passive: true });
    page?.addEventListener('touchstart', stopFollowing, { passive: true });
    page?.addEventListener('keydown', stopForKey);
    page?.addEventListener('pointerdown', stopOutsideReplay);
    page?.addEventListener('focusin', stopOutsideReplay);
    return () => {
      page?.removeEventListener('wheel', stopFollowing);
      page?.removeEventListener('touchstart', stopFollowing);
      page?.removeEventListener('keydown', stopForKey);
      page?.removeEventListener('pointerdown', stopOutsideReplay);
      page?.removeEventListener('focusin', stopOutsideReplay);
    };
  }, [model]);
  useEffect(() => {
    if (showAll || step >= schedule.steps.length - 1) return;
    const next = step + 1;
    const delay = Math.max(0, schedule.steps[next].at - (performance.now() - started.current));
    const timer = window.setTimeout(() => {
      const elapsed = performance.now() - started.current;
      let due = next;
      while (due + 1 < schedule.steps.length && schedule.steps[due + 1].at <= elapsed) due++;
      setPlayback({ model, step: due, showAll: elapsed >= schedule.duration });
    }, delay);
    return () => window.clearTimeout(timer);
  }, [model, schedule, showAll, step]);
  useEffect(() => {
    if (showAll || step < 0 || !following.current) return;
    const page = root.current?.closest('[data-archetype-scroll]');
    const target = root.current?.querySelector<HTMLElement>(`[data-replay-step="${step}"]`);
    if (
      page &&
      target &&
      page.clientHeight > 0 &&
      target.getBoundingClientRect().bottom > page.getBoundingClientRect().bottom - 24
    )
      target.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  }, [showAll, step]);
  const m = group.metrics;
  return (
    <div
      ref={root}
      className={cn('border-coslash-line bg-coslash-surface min-w-0 rounded-xl border p-4 sm:p-5', {
        'archetype-replay-show-all': showAll,
      })}
      data-archetype-replay
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-sm font-semibold">
          The median session, replayed{' '}
          <span className="text-coslash-muted font-normal">({model.rounds.length} rounds)</span>
        </h2>
        <div className="flex gap-2">
          <button
            type="button"
            onClick={() => {
              setSeed((s) => s + 1);
              following.current = true;
            }}
            className="border-coslash-line hover:bg-coslash-soft focus-visible:ring-coslash-accent flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1.5 text-xs focus-visible:ring-2"
          >
            <RotateCcw className="size-3" />
            Replay
          </button>
          <button
            type="button"
            onClick={() => setPlayback({ model, step: schedule.finale, showAll: true })}
            className="border-coslash-line hover:bg-coslash-soft focus-visible:ring-coslash-accent flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1.5 text-xs focus-visible:ring-2"
          >
            <CheckCheck className="size-3" />
            Show all
          </button>
        </div>
      </div>
      <div className="text-coslash-muted space-y-2 py-3 text-[11px] leading-relaxed">
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          <span className="flex items-center gap-1.5">
            <span className="bg-coslash-muted size-2 rounded-sm" />
            One tool call
          </span>
          <span className="flex items-center gap-1.5">
            <span className="bg-success size-2 rounded-sm" />
            One test/build run
          </span>
          <span className="rounded-full border border-dashed px-2">Dashed = estimated round</span>
        </div>
        <p>
          Playback is compressed to at most {MAX_REPLAY_MS / 1000} seconds, keeping longer work spans and
          reply gaps longer. Actions appear when most eligible sessions take them.
        </p>
      </div>
      <div className="border-coslash-line mb-4 flex flex-wrap gap-x-5 gap-y-3 border-y py-3 text-[11px]">
        <div>
          <div className="text-coslash-muted flex items-center gap-1.5">
            <Layers className="text-info-fg size-3" />
            Sessions at once
          </div>
          <div className="flex items-center gap-2 pt-1">
            <strong className="font-mono text-sm">{count(m.depth)}</strong>
            {model.lanes >= 2 && (
              <div className="flex gap-1" aria-label={`${model.lanes} session lanes`}>
                {Array.from({ length: model.lanes }, (_, i) => (
                  <span key={i} data-lane className="bg-info h-3 w-1 rounded" />
                ))}
              </div>
            )}
          </div>
        </div>
        <div>
          <div className="text-coslash-muted flex items-center gap-1.5">
            <Folder className="text-warning-fg size-3" />
            Repos / workday
          </div>
          <div className="flex items-center gap-2 pt-1">
            <strong className="font-mono text-sm">{count(m.reposPerDay)}</strong>
            <span className="flex flex-wrap gap-1" aria-label={`${model.repos} repos`}>
              {Array.from({ length: model.repos }, (_, i) => (
                <span
                  key={i}
                  data-repo
                  className={cn('size-2 rounded-sm border', {
                    'border-info bg-info': i === 0,
                    'border-coslash-muted': i !== 0,
                  })}
                />
              ))}
            </span>
          </div>
        </div>
        <div>
          <div className="text-coslash-muted flex items-center gap-1.5">
            <Diamond className="text-pi size-3" />
            Decisions / session
          </div>
          <p className="pt-1 font-mono text-sm font-semibold">{count(m.keyDecisionsPerSession)}</p>
        </div>
      </div>
      <div role="region" aria-label="Median session replay" data-transcript>
        {model.rounds.map((round, i) => {
          const timing = schedule.rounds[i];
          const workHidden = !revealed(timing.work);
          const replyHidden = !revealed(timing.reply);
          const tools = Math.max(0, round.tools ?? 0);
          const tests = Math.min(tools, Math.max(0, Math.round(round.tests ?? 0)));
          const displayedTools = Math.min(tools, 120);
          const displayedTests = Math.min(tests, displayedTools);
          return (
            <div
              key={`${seed}-${i}`}
              hidden={!revealed(timing.prompt)}
              className={cn('grid grid-cols-[2.5rem_minmax(0,1fr)] gap-3', {
                hidden: !revealed(timing.prompt),
              })}
              data-round={i + 1}
            >
              <div className="border-coslash-line flex flex-col items-end gap-1 border-r-2 pt-2 pr-2 font-mono">
                <span className="text-[10px] font-semibold">+{minutes(round.clock)}</span>
                <span className="text-coslash-muted text-[10px]">R{i + 1}</span>
              </div>
              <div className="flex min-w-0 flex-col gap-3 pb-5">
                <div
                  className="archetype-replay-step flex scroll-mt-24 scroll-mb-6 items-start justify-end gap-2"
                  data-replay-step={timing.prompt}
                >
                  <SkeletonText length={round.plen} label="Your prompt" prompt />
                  <div className="bg-coslash-soft size-8 shrink-0 rounded-full">
                    <ArchetypeCharacter code={group.ambti.code} className="size-8" />
                  </div>
                </div>
                <div
                  hidden={workHidden}
                  data-replay-step={timing.work}
                  className="archetype-replay-step border-success scroll-mt-24 scroll-mb-6 border-l-2 py-1 pl-3"
                >
                  <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1 text-xs">
                    <span className="text-success-fg font-semibold">Agent at work</span>
                    <span className="text-success-fg font-mono font-semibold">{minutes(round.work)}</span>
                    <span className="text-coslash-muted font-mono text-[10px]">{typical(round.dSpread)}</span>
                  </div>
                  <p className="text-coslash-muted pt-1 font-mono text-[10px]">
                    {count(round.tools)} tool calls ·{' '}
                    {count(round.tests == null ? null : Math.round(round.tests))} test/build runs
                  </p>
                  <div
                    aria-label={`${count(round.tools)} tool calls, including ${count(round.tests == null ? null : Math.round(round.tests))} test/build runs`}
                    className="flex flex-wrap gap-1 pt-2"
                  >
                    {Array.from({ length: displayedTools }, (_, j) => (
                      <span
                        key={j}
                        data-tool
                        style={{ animationDelay: `${(j + 1) * timing.toolDelay}ms` }}
                        className={cn('archetype-replay-step size-2 rounded-sm', {
                          'bg-success': j >= displayedTools - displayedTests,
                          'bg-coslash-muted': j < displayedTools - displayedTests,
                        })}
                      />
                    ))}
                    {tools > 120 && (
                      <span className="text-coslash-muted font-mono text-[10px]">+{tools - 120}</span>
                    )}
                  </div>
                  <div className="flex flex-wrap gap-1.5 pt-2">
                    {model.actions
                      .filter((action) => action.round === i)
                      .map((action) => (
                        <div
                          key={action.key}
                          data-action={action.key}
                          data-replay-step={timing.actions[action.key]}
                          hidden={!revealed(timing.actions[action.key])}
                          className={cn(
                            'archetype-replay-step max-w-full scroll-mt-24 scroll-mb-6 rounded-full border px-2 py-1 text-[10px] leading-snug',
                            actionColors[action.key],
                            { 'border-dashed': action.placement === 'random' },
                          )}
                          title={`${percent(action.share)} ${action.base}${action.at == null ? '' : ` · first at ${percent(action.at)} of commands`}`}
                        >
                          <span>
                            {action.label}
                            {action.key === 'withEdits'
                              ? ` · ${count(m.filesPerEditingSession)} files`
                              : ''}{' '}
                            · {percent(action.share)} {action.base}
                          </span>
                        </div>
                      ))}
                  </div>
                </div>
                <div
                  hidden={replyHidden}
                  data-replay-step={timing.reply}
                  className={cn('archetype-replay-step flex scroll-mt-24 scroll-mb-6 flex-col gap-2', {
                    hidden: replyHidden,
                  })}
                >
                  <SkeletonText length={round.alen} label="Agent reply" />
                </div>
                <div
                  hidden={!revealed(timing.decisions)}
                  data-replay-step={timing.decisions ?? undefined}
                  className={cn('archetype-replay-step flex scroll-mt-24 scroll-mb-6 flex-wrap gap-2', {
                    hidden: !revealed(timing.decisions),
                  })}
                >
                  {model.decisionRounds.map((roundIndex, j) =>
                    roundIndex === i ? (
                      <span key={j} className="text-coslash-muted flex items-center gap-1 text-[10px]">
                        <Diamond
                          data-decision
                          className={cn('size-3', {
                            'fill-info text-info': model.you != null && j < model.you,
                            'text-success-fg': model.you == null || j >= model.you,
                          })}
                        />
                        {model.you == null
                          ? 'Decision · too few to say who'
                          : j < model.you
                            ? 'Your decision'
                            : 'Agent decision'}
                      </span>
                    ) : null,
                  )}
                </div>
                {timing.wait != null && (
                  <p
                    hidden={!revealed(timing.wait)}
                    data-replay-step={timing.wait}
                    className="archetype-replay-step text-coslash-muted scroll-mt-24 scroll-mb-6 font-mono text-[10px]"
                  >
                    You reply after {minutes(round.waitDraw)} · {typical(round.waitSpread)}
                  </p>
                )}
              </div>
            </div>
          );
        })}
        <div
          hidden={!revealed(schedule.finale)}
          data-replay-step={schedule.finale}
          className="archetype-replay-step border-coslash-line bg-coslash-soft scroll-mt-24 scroll-mb-6 space-y-3 rounded-lg border border-dashed p-4 text-xs"
        >
          <p className="flex items-center gap-2 font-semibold">
            <Sparkles className="text-pi size-4" />
            The session goes quiet
          </p>
          <p className="text-coslash-muted">
            <strong className="text-coslash-ink">{minutes(m.active)}</strong> active / {minutes(m.wall)} wall
            · {percent(m.sameRepo)} same-repo overlap · {count(m.handoffs)} handoffs
          </p>
          <p className="text-coslash-muted flex items-center gap-1.5 text-[11px]">
            <GitBranch className="size-3" />
            First milestones in the command stream
          </p>
          <div className="bg-coslash-line relative h-1 rounded-full">
            {Object.entries(group.milestones)
              .filter(([, v]) => v.at != null)
              .map(([key, v]) => (
                <span
                  key={key}
                  title={`${milestones[key]?.label ?? key} first at ${percent(v.at)} of commands`}
                  className={cn(
                    'border-coslash-surface absolute -top-1 size-3 -translate-x-1/2 rounded-full border-2',
                    milestones[key]?.color,
                  )}
                  style={{ left: `${(v.at ?? 0) * 100}%` }}
                />
              ))}
          </div>
          <div className="text-coslash-muted flex flex-wrap gap-x-3 gap-y-2 text-[10px]">
            {Object.entries(group.milestones).map(([key, v]) =>
              v.at != null ? (
                <span key={key} className="flex items-center gap-1">
                  <span className={cn('size-1.5 rounded-full', milestones[key]?.color)} />
                  {milestones[key]?.label ?? key} {percent(v.at)}
                </span>
              ) : null,
            )}
          </div>
        </div>
      </div>
      <p className="text-coslash-muted pt-3 text-[10px] leading-relaxed">
        A composite of your sessions, with prompts and replies represented only by length. Tool counts scale
        with work time; milestone positions come from command order.
      </p>
    </div>
  );
}
