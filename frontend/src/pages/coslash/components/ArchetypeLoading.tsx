import { Fingerprint, RotateCcw } from 'lucide-react';
import { cn } from '@/lib/utils';
import { AmbtiHero } from '@/pages/coslash/components/AmbtiCard';
import { SkeletonText } from '@/pages/coslash/components/ArchetypeReplay';
import './archetype-loading.css';

const dimensions = [
  { pair: 'E / I', first: 'Ensemble', second: 'Immersed' },
  { pair: 'S / N', first: 'Shipper', second: 'Navigator' },
  { pair: 'T / F', first: 'Test-led', second: 'Feel-led' },
  { pair: 'J / P', first: 'Judge', second: 'Patron' },
];
function Skeleton({ className }: { className: string }) {
  return <div className={cn('bg-coslash-line rounded', className)} />;
}
function RunningCoslash() {
  return (
    <svg viewBox="0 0 60 64" className="size-8" fill="none" aria-hidden="true">
      <g className="archetype-runner-body">
        <path
          d="M42 7c5 1 7 5 4 10L27 51c-3 5-9 6-12 2-2-3 0-6 2-10l20-33c1-2 3-3 5-3Z"
          fill="currentColor"
        />
        <path
          className="archetype-runner-leg-a"
          d="m20 51-3 7"
          stroke="currentColor"
          strokeWidth="4"
          strokeLinecap="round"
        />
        <path
          className="archetype-runner-leg-b"
          d="m25 52 2 6"
          stroke="currentColor"
          strokeWidth="4"
          strokeLinecap="round"
        />
        <circle cx="38" cy="24" r="6.3" fill="var(--coslash-surface)" />
        <circle cx="39.7" cy="24.8" r="2.3" fill="currentColor" />
      </g>
    </svg>
  );
}

export function ArchetypeLoading({ error, onRetry }: { error?: string; onRetry?: () => void }) {
  return (
    <div className="@container" aria-busy={!error}>
      <div className="flex flex-wrap items-center justify-between gap-3 pb-3" aria-hidden="true">
        <Skeleton className="h-3 w-48" />
        <Skeleton className="h-8 w-36" />
      </div>
      {error ? (
        <div role="alert" className="space-y-3 py-3 text-sm">
          <p>{error}</p>
          <button
            type="button"
            onClick={onRetry}
            className="bg-coslash-soft focus-visible:ring-coslash-accent flex cursor-pointer items-center gap-2 rounded-lg p-2 text-xs focus-visible:ring-2"
          >
            <RotateCcw className="size-3" />
            Retry
          </button>
        </div>
      ) : (
        <p role="status" className="text-coslash-muted py-3 text-xs">
          Finding the patterns in your sessions…
        </p>
      )}
      <div
        className="grid items-start gap-5 @4xl:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)]"
        data-archetype-layout
        data-archetype-loading
      >
        <div
          className="border-coslash-line bg-coslash-surface @container/ambti min-w-0 overflow-hidden rounded-2xl border"
          data-archetype-type
        >
          <div className="flex items-center justify-between gap-3 px-4 pt-4">
            <p className="text-coslash-muted flex items-center gap-2 text-xs font-semibold">
              <Fingerprint className="size-4" /> Your AMBTI type
            </p>
            <Skeleton className="size-8" />
          </div>
          <div aria-hidden="true">
            <AmbtiHero className="bg-coslash-soft" art={<Skeleton className="size-40 rounded-full" />}>
              <div className="flex flex-col items-center gap-3 @min-[35rem]/ambti:items-start">
                <Skeleton className="h-12 w-40" />
                <Skeleton className="h-6 w-48 max-w-full" />
                <Skeleton className="h-3 w-40" />
                <Skeleton className="h-3 w-60 max-w-full" />
                <Skeleton className="h-3 w-48 max-w-full" />
              </div>
            </AmbtiHero>
            <div className="px-4 pb-2">
              {dimensions.map((dimension, i) => (
                <div
                  key={dimension.pair}
                  className="border-coslash-line border-b py-3 last:border-0"
                  data-loading-axis={dimension.pair}
                >
                  <div className="text-coslash-muted grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_1rem] items-center gap-2 text-xs">
                    <span>
                      {dimension.pair[0]} {dimension.first}
                    </span>
                    <Skeleton className="h-6 w-14 rounded-full" />
                    <span className="text-right">
                      {dimension.second} {dimension.pair.at(-1)}
                    </span>
                    <Skeleton className="size-4" />
                  </div>
                  <div className="relative h-8 overflow-hidden">
                    <div className="bg-coslash-soft absolute inset-x-0 top-6 h-2 rounded-full" />
                    <div
                      className={cn('archetype-runner text-coslash-muted absolute inset-x-0 top-0 h-8', {
                        'archetype-runner-paused': !!error,
                      })}
                      style={{ animationDelay: `-${i * 0.65}s` }}
                    >
                      <RunningCoslash />
                    </div>
                  </div>
                  {i === 0 && (
                    <div className="pt-3">
                      <div className="bg-coslash-soft space-y-3 rounded-xl p-3">
                        {[0, 1, 2, 3].map((j) => (
                          <div
                            key={j}
                            className="grid grid-cols-[3rem_minmax(0,1fr)_3rem] items-center gap-x-2 gap-y-2"
                            data-loading-signal
                          >
                            <Skeleton className="h-3 w-8" />
                            <Skeleton className="h-3 w-full" />
                            <Skeleton className="h-1.5 w-full" />
                            <Skeleton className="col-span-2 col-start-2 h-2 w-3/4" />
                          </div>
                        ))}
                      </div>
                    </div>
                  )}
                </div>
              ))}
            </div>
            <div className="border-coslash-line space-y-3 border-t px-4 py-3">
              <Skeleton className="h-3 w-48" />
              <Skeleton className="h-2 w-full" />
            </div>
          </div>
        </div>
        <div
          className="border-coslash-line bg-coslash-surface min-w-0 rounded-xl border p-4 sm:p-5"
          data-archetype-replay
        >
          <h2 className="text-sm font-semibold">Your median session</h2>
          <div aria-hidden="true" className="space-y-6">
            <div className="border-coslash-line flex gap-5 border-y py-3">
              {[0, 1, 2].map((i) => (
                <div key={i} className="flex-1 space-y-2">
                  <Skeleton className="h-2 w-3/4" />
                  <Skeleton className="h-4 w-1/3" />
                </div>
              ))}
            </div>
            {[0, 1, 2].map((round) => (
              <div key={round} className="grid grid-cols-[2.5rem_minmax(0,1fr)] gap-3">
                <div className="border-coslash-line flex flex-col items-end gap-2 border-r-2 pt-2 pr-2">
                  <Skeleton className="h-2 w-6" />
                  <Skeleton className="h-2 w-3" />
                </div>
                <div className="flex min-w-0 flex-col gap-4">
                  <div className="flex items-start justify-end gap-2">
                    <SkeletonText length={180} label="Your prompt" prompt loading />
                    <Skeleton className="size-8 shrink-0 rounded-full" />
                  </div>
                  <div className="border-success space-y-3 border-l-2 py-1 pl-3">
                    <Skeleton className="h-2 w-3/4" />
                    <div className="flex gap-1">
                      {Array.from({ length: 12 }, (_, i) => (
                        <Skeleton key={i} className="size-2" />
                      ))}
                    </div>
                  </div>
                  <SkeletonText length={1360} label="Agent reply" loading />
                  <Skeleton className="h-2 w-2/3" />
                </div>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
