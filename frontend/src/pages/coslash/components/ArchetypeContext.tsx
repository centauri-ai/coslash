import { Coins, GitCompareArrows, Lightbulb, Timer } from 'lucide-react';
import { count, minutes, percent, type ArchetypeGroup } from '@/pages/coslash/lib/archetype';

export function ArchetypeContext({ group }: { group: ArchetypeGroup }) {
  const m = group.metrics;
  const currency = (value: number) =>
    new Intl.NumberFormat(undefined, { style: 'currency', currency: 'USD', maximumFractionDigits: 2 }).format(
      value,
    );
  return (
    <div className="border-coslash-line bg-coslash-surface rounded-xl border p-5">
      <h2 className="flex items-center gap-2 text-sm font-semibold">
        <Lightbulb className="text-warning-fg size-4" />
        What the shape says
      </h2>
      <div className="space-y-4 pt-4 text-xs leading-relaxed">
        <div className="flex gap-3">
          <Timer className="text-info-fg mt-0.5 size-4 shrink-0" />
          <div>
            <p className="font-semibold">The working rhythm</p>
            <p className="text-coslash-muted pt-1">
              {m.active == null || m.wall == null || m.turnTime == null
                ? 'Timing isn’t recorded for these sessions.'
                : `${minutes(m.active)} of agent work in a typical ${minutes(m.wall)} session. A round takes ${minutes(m.turnTime)}.${m.replyGap == null ? '' : ` Your reply gap is ${minutes(m.replyGap)}.`}`}
            </p>
          </div>
        </div>
        {m.withEdits != null && (
          <div className="flex gap-3">
            <GitCompareArrows className="text-success-fg mt-0.5 size-4 shrink-0" />
            <div>
              <p className="font-semibold">From edits to evidence</p>
              <p className="text-coslash-muted pt-1">
                {percent(m.withEdits)} of sessions edit files
                {m.filesPerEditingSession == null
                  ? '.'
                  : `, with ${count(m.filesPerEditingSession)} files at the median.`}{' '}
                {m.editedTested == null
                  ? 'Checks aren’t recorded for these editing sessions.'
                  : `${percent(m.editedTested)} of editing sessions run a test or build.`}
              </p>
            </div>
          </div>
        )}
        {m.cost != null && (
          <div className="flex gap-3">
            <Coins className="text-pi mt-0.5 size-4 shrink-0" />
            <div>
              <p className="font-semibold">What a session costs</p>
              <p className="text-coslash-muted pt-1">
                {currency(m.cost)} at the median
                {m.costP75 == null ? '.' : `; ${currency(m.costP75)} at the 75th percentile.`} Estimates
                include recorded subagent costs.
              </p>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
