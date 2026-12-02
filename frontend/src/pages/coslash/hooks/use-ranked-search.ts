import { useEffect, useState } from 'react';
import { apiFetch } from '@/pages/coslash/lib/api';
import { searchParts, type SearchResults } from '@/pages/coslash/lib/search';

export function useRankedSearch(query: string, knownSessionCount = 0) {
  const [parsedCount, setParsedCount] = useState<number | null>(null);
  const active = searchParts(query).content !== '';
  const [state, setState] = useState<{ query: string; state: string; results: SearchResults | null }>({
    query: '',
    state: 'checking',
    results: null,
  });
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function run() {
      try {
        const response = await apiFetch('/api/search/status', { signal: controller.signal });
        if (!response.ok) throw new Error('Search unavailable');
        const status = (await response.json()) as { state: string; total?: number; indexed?: number };
        if (controller.signal.aborted) return;
        const count = status.total ?? status.indexed;
        if (count != null && Number.isInteger(count) && count >= 0) setParsedCount(count);
        setState({ query, state: status.state, results: null });
        if (!active) {
          if (count != null && count < 5 && knownSessionCount < 5) timer = setTimeout(run, 5000);
          return;
        }
        if (status.state !== 'ready') {
          timer = setTimeout(run, 5000);
          return;
        }
        const result = await apiFetch(`/api/search?q=${encodeURIComponent(query)}`, {
          signal: controller.signal,
        });
        if (!result.ok) throw new Error('Search failed');
        const results = (await result.json()) as SearchResults;
        if (!controller.signal.aborted) setState({ query, state: 'ready', results });
      } catch {
        if (!controller.signal.aborted) {
          setState({ query, state: 'unavailable', results: null });
          if (active || knownSessionCount < 5) timer = setTimeout(run, 5000);
        }
      }
    }
    timer = setTimeout(run, active ? 250 : 0);
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [query, active, knownSessionCount]);
  return { ...(state.query === query ? state : { query, state: 'checking', results: null }), parsedCount };
}
