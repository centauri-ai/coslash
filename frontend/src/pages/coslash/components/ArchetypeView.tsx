import { useState } from 'react';
import { ArrowLeft, Fingerprint, ShieldCheck } from 'lucide-react';
import { cn } from '@/lib/utils';
import { AmbtiCard } from '@/pages/coslash/components/AmbtiCard';
import { ArchetypeContext } from '@/pages/coslash/components/ArchetypeContext';
import type { ArchetypeHelpActions } from '@/pages/coslash/components/ArchetypeDecisionHelp';
import { ArchetypeLoading } from '@/pages/coslash/components/ArchetypeLoading';
import { ArchetypeReplay } from '@/pages/coslash/components/ArchetypeReplay';
import { useArchetype } from '@/pages/coslash/hooks/use-archetype';
import type { ArchetypeResponse } from '@/pages/coslash/lib/archetype';
import { getVendor } from '@/pages/coslash/lib/session';

export function ArchetypeResults({
  data,
  seed = 1,
  onSettings,
  onBrowseSessions,
}: { data: ArchetypeResponse; seed?: number } & ArchetypeHelpActions) {
  const [selected, setSelected] = useState('all');
  const active = data.groups[selected] ? selected : 'all';
  const group = data.groups[active];
  const c = data.coverage;
  return (
    <div className="@container">
      <div className="flex flex-wrap items-center justify-between gap-3 pb-3">
        <p className="text-coslash-muted text-xs">
          <strong className="text-coslash-ink font-semibold">{group.sessions} sessions</strong> ·{' '}
          {active === 'all' ? 'All agents' : getVendor(active).label} ·{' '}
          {new Date(data.window.since).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })}–
          {new Date(data.window.until).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })}
        </p>
        <div
          role="tablist"
          aria-label="Agent groups"
          className="border-coslash-line bg-coslash-surface flex flex-wrap gap-1 rounded-lg border p-1"
        >
          {Object.entries(data.groups).map(([key, g]) => (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={active === key}
              onClick={() => setSelected(key)}
              className={cn(
                'focus-visible:ring-coslash-accent cursor-pointer rounded-md px-3 py-1.5 text-xs focus-visible:ring-2',
                {
                  'bg-coslash-accent text-brand-foreground font-semibold': active === key,
                  'text-coslash-muted hover:bg-coslash-soft': active !== key,
                },
              )}
            >
              {key === 'all' ? 'All' : getVendor(key).label}
              <span className="pl-1.5 font-mono text-[10px]">{g.sessions}</span>
            </button>
          ))}
        </div>
      </div>
      {group.sessions === 0 ? (
        <div className="border-coslash-line bg-coslash-surface rounded-xl border p-8 text-center">
          <Fingerprint className="text-info-fg mx-auto size-8" />
          <h2 className="pt-4 text-lg font-semibold">Your AMBTI is still taking shape</h2>
          <p className="text-coslash-muted pt-2 text-sm">
            No qualifying sessions in this window. Try a wider window or return after a longer session.
          </p>
        </div>
      ) : (
        <>
          <div
            className="grid items-start gap-5 @4xl:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)]"
            data-archetype-layout
          >
            <div className="min-w-0 space-y-5">
              <AmbtiCard
                key={active}
                onSettings={onSettings}
                onBrowseSessions={onBrowseSessions}
                group={group}
                label={active === 'all' ? 'All agents' : getVendor(active).label}
              />
              <ArchetypeContext group={group} />
              <div className="border-coslash-line bg-coslash-surface text-coslash-muted rounded-xl border p-5 text-[11px] leading-relaxed">
                <p className="text-coslash-ink flex items-center gap-2 text-xs font-semibold">
                  <ShieldCheck className="text-success-fg size-4" />
                  How it’s measured
                </p>
                <p className="pt-3">
                  Each round combines a prompt, agent work, and a reply. Sessions are aligned to the median
                  round count; lengths and timing come from the recorded digest.
                </p>
                <p className="pt-2">
                  Computed on this device. No model calls or uploads. Browser activity includes recognized
                  commands, inline scripts, and Claude/Codex browser tools. Detection is incomplete, so it
                  does not affect T/F.
                </p>
                <details className="border-coslash-line mt-3 border-t pt-3">
                  <summary className="text-coslash-ink focus-visible:ring-coslash-accent cursor-pointer rounded font-medium focus-visible:ring-2">
                    Coverage & limitations · {c.kept} of {c.listed} listed sessions
                  </summary>
                  <div className="space-y-2 pt-3">
                    <p>
                      Excluded: {c.outsideWindow} outside the prompt window or without a timed prompt;{' '}
                      {c.automation} automated; {c.workers} agent workers; {c.mirrors} SSH mirrors;{' '}
                      {c.noRecord} missing full records; {c.forkCopies} fork/resume copies; {c.tooSmall} quick
                      sessions (at most {c.smallRule.maxRounds} rounds and under {c.smallRule.maxActiveMin}{' '}
                      active minutes).
                    </p>
                    <p>
                      Compressed Codex history is not included. Follow-up prompt lengths may be capped at 280
                      characters. Remote worker markers and local cited decisions are not carried by portable
                      records.
                    </p>
                  </div>
                </details>
              </div>
            </div>
            <ArchetypeReplay key={active} group={group} seed={seed} />
          </div>
        </>
      )}
    </div>
  );
}
export function ArchetypeView({ onBack, onSettings }: { onBack: () => void; onSettings?: () => void }) {
  const [windowDays, setWindowDays] = useState(14);
  const [seed] = useState(() => Math.floor(Math.random() * 0xffffffff));
  const { state, retry } = useArchetype(windowDays);
  return (
    <div className="text-coslash-ink min-h-0 flex-1 overflow-y-auto p-4 sm:px-6" data-archetype-scroll>
      <div className="w-full pb-8">
        <div className="grid gap-2 pb-3 sm:grid-cols-[auto_minmax(0,1fr)_auto] sm:items-center sm:gap-4">
          <button
            type="button"
            onClick={onBack}
            className="text-coslash-muted hover:text-coslash-ink focus-visible:ring-coslash-accent flex cursor-pointer items-center gap-2 rounded-lg py-2 text-xs focus-visible:ring-2"
          >
            <ArrowLeft className="size-3" />
            Back to sessions
          </button>
          <h1 className="text-base font-semibold tracking-tight sm:text-lg">
            Agent Management Behavior Type Indicator
          </h1>
          <label className="text-coslash-muted flex items-center gap-2 text-xs">
            Window
            <select
              aria-label="AMBTI window"
              value={windowDays}
              onChange={(e) => setWindowDays(Number(e.target.value))}
              className="border-coslash-line bg-coslash-surface text-coslash-ink rounded-lg border p-2 text-xs"
            >
              {[7, 14, 30, 45, 90].map((days) => (
                <option key={days} value={days}>
                  Past {days} days
                </option>
              ))}
            </select>
          </label>
        </div>
        {state.status === 'loading' && <ArchetypeLoading />}
        {state.status === 'error' && <ArchetypeLoading error={state.message} onRetry={retry} />}
        {state.status === 'ready' && (
          <ArchetypeResults data={state.data} seed={seed} onSettings={onSettings} onBrowseSessions={onBack} />
        )}
      </div>
    </div>
  );
}
