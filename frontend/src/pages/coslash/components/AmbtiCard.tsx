import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Check, ChevronDown, Copy, Fingerprint, Star } from 'lucide-react';
import { cn } from '@/lib/utils';
import { ArchetypeCharacter } from '@/pages/coslash/components/ArchetypeCharacter';
import {
  ArchetypeDecisionHelp,
  type ArchetypeHelpActions,
} from '@/pages/coslash/components/ArchetypeDecisionHelp';
import {
  archetypeMarkdown,
  archetypeQuotes,
  percent,
  signalValue,
  type ArchetypeGroup,
} from '@/pages/coslash/lib/archetype';

export function AmbtiHero({
  art,
  children,
  className,
}: {
  art: ReactNode;
  children: ReactNode;
  className: string;
}) {
  return (
    <div className="p-3">
      <div
        className={cn(
          'grid items-center justify-items-center gap-2 rounded-2xl p-4 text-center @min-[35rem]/ambti:grid-cols-[10rem_minmax(0,1fr)] @min-[35rem]/ambti:gap-5 @min-[35rem]/ambti:text-left',
          className,
        )}
        data-ambti-hero
      >
        {art}
        <div className="w-full min-w-0">{children}</div>
      </div>
    </div>
  );
}

export function AmbtiCard({
  group,
  label = 'All agents',
  onSettings,
  onBrowseSessions,
}: { group: ArchetypeGroup; label?: string } & ArchetypeHelpActions) {
  const type = group.ambti;
  const quote = archetypeQuotes[type.code];
  const colors = !/^[EI][SN][TF][JP]$/.test(type.code)
    ? { text: 'text-coslash-muted', surface: 'bg-coslash-soft', fill: 'bg-coslash-muted' }
    : type.code[1] === 'N'
      ? type.code[2] === 'T'
        ? { text: 'text-pi', surface: 'bg-pi-bg', fill: 'bg-pi' }
        : { text: 'text-success-fg', surface: 'bg-success-bg', fill: 'bg-success' }
      : type.code[3] === 'J'
        ? { text: 'text-subagent', surface: 'bg-subagent-bg', fill: 'bg-subagent' }
        : { text: 'text-warning-fg', surface: 'bg-warning-bg', fill: 'bg-warning' };
  const markdown = archetypeMarkdown(group, label);
  const [copy, setCopy] = useState<{ text: string; status: 'copying' | 'copied' | 'error' } | null>(null);
  const attempt = useRef(0);
  const status = copy?.text === markdown ? copy.status : null;
  useEffect(
    () => () => {
      attempt.current++;
    },
    [],
  );
  useEffect(() => {
    if (copy?.status !== 'copied') return;
    const timer = window.setTimeout(() => setCopy(null), 2000);
    return () => window.clearTimeout(timer);
  }, [copy]);
  const copyResults = async () => {
    const current = ++attempt.current;
    setCopy({ text: markdown, status: 'copying' });
    try {
      await navigator.clipboard.writeText(markdown);
      if (attempt.current === current) setCopy({ text: markdown, status: 'copied' });
    } catch {
      if (attempt.current === current) setCopy({ text: markdown, status: 'error' });
    }
  };
  return (
    <div
      className="border-coslash-line bg-coslash-surface @container/ambti min-w-0 overflow-hidden rounded-2xl border"
      data-archetype-type
    >
      <div className="flex items-center justify-between gap-3 px-4 pt-4">
        <p className="text-coslash-muted flex min-w-0 items-center gap-2 text-xs font-semibold">
          <Fingerprint className={cn('size-4 shrink-0', colors.text)} />
          Your AMBTI type
        </p>
        <button
          type="button"
          onClick={() => void copyResults()}
          disabled={status === 'copying'}
          aria-label="Copy AMBTI results as Markdown"
          title={status === 'copied' ? 'Copied' : 'Copy results as Markdown'}
          className="text-coslash-muted hover:bg-coslash-soft focus-visible:ring-coslash-accent border-coslash-line grid size-8 shrink-0 cursor-pointer place-items-center rounded-lg border focus-visible:ring-2 disabled:opacity-50"
        >
          {status === 'copied' ? <Check className="text-success-fg size-4" /> : <Copy className="size-4" />}
        </button>
      </div>
      {status === 'copied' && (
        <p role="status" className="sr-only">
          Copied to clipboard
        </p>
      )}
      {status === 'error' && (
        <p role="alert" className="text-danger-fg px-4 pt-2 text-xs">
          Could not copy. Allow clipboard access and try again.
        </p>
      )}
      <AmbtiHero className={colors.surface} art={<ArchetypeCharacter code={type.code} className="size-40" />}>
        <div
          className={cn('text-5xl font-extrabold tracking-wide', colors.text)}
          aria-label={`Type ${type.code}`}
        >
          {type.code}
        </div>
        <h2 className="pt-2 text-2xl font-bold tracking-tight">{type.name}</h2>
        {quote && <p className="pt-2 text-sm font-medium italic">“{quote}”</p>}
        <p className="text-coslash-muted pt-2 text-sm leading-relaxed">{type.description}</p>
      </AmbtiHero>
      <div className="px-4 pb-2">
        {type.axes.map((axis, i) => {
          const position = axis.score == null ? null : (1 - axis.score) * 100;
          return (
            <details
              key={`${type.code}-${axis.pair}`}
              open={i === 0}
              className="border-coslash-line group/axis border-b last:border-0"
            >
              <summary className="focus-visible:ring-coslash-accent cursor-pointer list-none space-y-3 rounded py-3 focus-visible:ring-2 [&::-webkit-details-marker]:hidden">
                <span className="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_1rem] items-center gap-2 text-xs">
                  <span className={cn('text-coslash-muted', { [colors.text]: axis.letter === axis.pair[0] })}>
                    <b>{axis.pair[0]}</b> {axis.first}
                  </span>
                  <span
                    className={cn(
                      'rounded-full px-2 py-1 font-mono text-xs font-semibold',
                      colors.surface,
                      colors.text,
                    )}
                  >
                    {axis.score == null ? 'Unrecorded' : `${axis.letter} ${percent(axis.strength)}`}
                  </span>
                  <span
                    className={cn('text-coslash-muted text-right', {
                      [colors.text]: axis.letter === axis.pair[1],
                    })}
                  >
                    {axis.second} <b>{axis.pair[1]}</b>
                  </span>
                  <ChevronDown
                    className="text-coslash-muted size-4 group-open/axis:rotate-180"
                    aria-hidden="true"
                  />
                </span>
                <span className="bg-coslash-soft relative block h-2 rounded-full" aria-hidden="true">
                  {position != null && (
                    <>
                      <span
                        className={cn('absolute inset-y-0 rounded-full', colors.fill)}
                        style={{ left: `${Math.min(position, 50)}%`, width: `${Math.abs(position - 50)}%` }}
                      />
                      <span
                        className={cn(
                          'border-coslash-surface absolute top-1/2 size-4 -translate-x-1/2 -translate-y-1/2 rounded-full border-2',
                          colors.fill,
                        )}
                        style={{ left: `${Math.max(2, Math.min(98, position))}%` }}
                      />
                    </>
                  )}
                  <span className="bg-coslash-muted absolute -top-1 left-1/2 h-4 w-px" />
                </span>
                {axis.borderline && (
                  <span className="text-coslash-muted block text-[11px]">
                    Borderline · within 3 points of 50%
                  </span>
                )}
              </summary>
              <div className="pb-3">
                <div className="bg-coslash-soft space-y-3 rounded-xl p-3">
                  {axis.signals.map((signal) => {
                    const width = signal.pull == null ? 0 : Math.abs(signal.pull - 0.5) * 100;
                    const left = signal.pull != null && signal.pull >= 0.5 ? 50 - width : 50;
                    return (
                      <div
                        key={signal.key}
                        className="grid grid-cols-[3rem_minmax(0,1fr)_3rem] items-center gap-x-2 gap-y-1 text-xs"
                      >
                        <span
                          className={cn('font-mono font-semibold', {
                            [colors.text]: !signal.reason,
                            'text-coslash-muted': !!signal.reason,
                          })}
                        >
                          {signal.reason && signal.key !== 'browser'
                            ? 'n/a'
                            : signalValue(signal.key, signal.value)}
                        </span>
                        <span
                          className={cn('flex flex-wrap items-center gap-1', {
                            'text-coslash-muted': !!signal.reason,
                          })}
                        >
                          {signal.label}
                          {signal.weight === 2 && (
                            <Star
                              className={cn('size-3 shrink-0', colors.text)}
                              aria-label="Defining signal, double weight"
                            />
                          )}
                        </span>
                        <span className="bg-coslash-surface relative h-1.5 rounded-full" aria-hidden="true">
                          <span
                            className={cn('absolute inset-y-0 rounded-full', colors.fill)}
                            style={{ left: `${left}%`, width: `${width}%` }}
                          />
                          <span className="bg-coslash-muted absolute -top-0.5 left-1/2 h-2.5 w-px" />
                        </span>
                        <div className="text-coslash-muted col-span-2 col-start-2 text-[11px]">
                          <p>
                            {signal.reason
                              ? signal.key === 'browser'
                                ? signal.reason
                                : `n/a · ${signal.reason}`
                              : signal.pull === 0.5
                                ? 'Neutral point'
                                : `${percent(Math.max(signal.pull!, 1 - signal.pull!))} toward ${signal.pull! > 0.5 ? axis.pair[0] : axis.pair[1]}`}
                          </p>
                          {signal.key === 'youShare' && (
                            <ArchetypeDecisionHelp
                              onSettings={onSettings}
                              onBrowseSessions={onBrowseSessions}
                            />
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            </details>
          );
        })}
      </div>
      <div className="border-coslash-line text-coslash-muted space-y-2 border-t px-4 py-3 text-[11px] leading-relaxed">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span>
            Based on {group.sessions} sessions · {label}
          </span>
          <span className="flex items-center gap-1">
            <Star className="size-3" aria-hidden="true" /> Starred signals count double in their dimension.
          </span>
        </div>
        <p>
          Usage patterns, not personality. Neutral points are judgment calls; unavailable signals are left
          out.
        </p>
      </div>
    </div>
  );
}
