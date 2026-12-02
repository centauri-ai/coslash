import { useEffect, useState } from 'react';
import { apiFetch } from '@/pages/coslash/lib/api';
import type { ArchetypeResponse } from '@/pages/coslash/lib/archetype';

type State =
  { status: 'loading' } | { status: 'error'; message: string } | { status: 'ready'; data: ArchetypeResponse };
export function useArchetype(window: number) {
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ window: number; attempt: number; state: State } | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    const publish = (state: State) => {
      if (!controller.signal.aborted) setResult({ window, attempt, state });
    };
    void (async () => {
      try {
        const response = await apiFetch(`/api/insights/archetype?window=${window}`, {
          signal: controller.signal,
        });
        if (!response.ok) throw new Error('Could not load your AMBTI. Please retry.');
        const data = (await response.json()) as ArchetypeResponse;
        publish({ status: 'ready', data });
      } catch (error) {
        publish({
          status: 'error',
          message: error instanceof Error ? error.message : 'Could not load your AMBTI.',
        });
      }
    })();
    return () => controller.abort();
  }, [window, attempt]);
  const state: State =
    result?.window === window && result.attempt === attempt ? result.state : { status: 'loading' };
  return { state, retry: () => setAttempt((value) => value + 1) };
}
