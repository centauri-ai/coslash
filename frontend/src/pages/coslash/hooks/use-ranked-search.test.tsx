// @vitest-environment jsdom
import { act, useEffect } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { apiFetch } from '@/pages/coslash/lib/api';
import { useRankedSearch } from './use-ranked-search';

vi.mock('@/pages/coslash/lib/api', () => ({ apiFetch: vi.fn() }));

const fetch = vi.mocked(apiFetch);
let root: Root | undefined;
let current: ReturnType<typeof useRankedSearch>;
function Probe({ query }: { query: string }) {
  const state = useRankedSearch(query);
  useEffect(() => {
    current = state;
  }, [state]);
  return null;
}
async function render(query: string) {
  if (!root) {
    root = createRoot(document.createElement('div'));
  }
  await act(async () => root!.render(<Probe query={query} />));
}
async function tick(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}
function response(body: unknown) {
  return { ok: true, json: async () => body } as Response;
}
const results = { sessions: [], decisions: [], truncated: false };
afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  vi.useRealTimers();
  vi.resetAllMocks();
});

describe('ranked search', () => {
  it('polls building and runs the current query once ready without an edit', async () => {
    vi.useFakeTimers();
    fetch
      .mockResolvedValueOnce(response({ state: 'building' }))
      .mockResolvedValueOnce(response({ state: 'ready' }))
      .mockResolvedValueOnce(response(results));
    await render('merge queue');
    await tick(250);
    expect(current.state).toBe('building');
    await tick(5000);
    expect(current.results).toEqual(results);
    expect(fetch.mock.calls[2][0]).toContain('q=merge%20queue');
  });
  it('ignores a stale response and cancels polling on clear', async () => {
    vi.useFakeTimers();
    let resolve!: (response: Response) => void;
    fetch.mockResolvedValueOnce(response({ state: 'ready' })).mockImplementationOnce(
      () =>
        new Promise((r) => {
          resolve = r;
        }),
    );
    await render('old');
    await tick(250);
    fetch.mockResolvedValueOnce(response({ state: 'ready' })).mockResolvedValueOnce(response(results));
    await render('new');
    await tick(250);
    await act(async () => resolve(response({ ...results, truncated: true })));
    expect(current.results?.truncated).toBe(false);
    fetch.mockResolvedValueOnce(response({ state: 'building' }));
    await render('');
    await tick(0);
    const calls = fetch.mock.calls.length;
    await tick(15000);
    expect(fetch).toHaveBeenCalledTimes(calls);
  });
  it('does not request ranked results for a worktree-only filter', async () => {
    vi.useFakeTimers();
    fetch.mockResolvedValueOnce(response({ state: 'ready' }));
    await render('worktree:quiet-raven');
    await tick(5000);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch.mock.calls[0][0]).toBe('/api/search/status');
    expect(current.results).toBeNull();
  });
  it('reports failures and retries the search', async () => {
    vi.useFakeTimers();
    fetch
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(response({ state: 'ready' }))
      .mockResolvedValueOnce(response(results));
    await render('queue');
    await tick(250);
    expect(current.state).toBe('unavailable');
    await tick(5000);
    expect(current.results).toEqual(results);
  });
});

it('exposes all-history parsed counts and polls until five are indexed without a query', async () => {
  vi.useFakeTimers();
  fetch
    .mockResolvedValueOnce(response({ state: 'ready', indexed: 4 }))
    .mockResolvedValueOnce(response({ state: 'ready', indexed: 5 }));
  await render('');
  await tick(0);
  expect(current.parsedCount).toBe(4);
  await tick(5000);
  expect(current.parsedCount).toBe(5);
  const calls = fetch.mock.calls.length;
  await tick(15000);
  expect(fetch).toHaveBeenCalledTimes(calls);
  expect(fetch.mock.calls.every(([path]) => path === '/api/search/status')).toBe(true);
});
it('recovers the parsed count after a failed status read', async () => {
  vi.useFakeTimers();
  fetch
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce(response({ state: 'ready', indexed: 8 }));
  await render('');
  await tick(0);
  expect(current.parsedCount).toBeNull();
  await tick(5000);
  expect(current.parsedCount).toBe(8);
});

it('does not let an obsolete status read replace the parsed count', async () => {
  vi.useFakeTimers();
  let resolve!: (value: Response) => void;
  fetch.mockImplementationOnce(
    () =>
      new Promise<Response>((done) => {
        resolve = done;
      }),
  );
  await render('old');
  await tick(250);
  fetch
    .mockResolvedValueOnce(response({ state: 'ready', indexed: 7 }))
    .mockResolvedValueOnce(response(results));
  await render('new');
  await tick(250);
  await act(async () => resolve(response({ state: 'ready', indexed: 1 })));
  expect(current.parsedCount).toBe(7);
});

it('counts parsed sessions even when some have not been indexed', async () => {
  vi.useFakeTimers();
  fetch.mockResolvedValueOnce(response({ state: 'ready', indexed: 3, total: 8 }));
  await render('');
  await tick(0);
  expect(current.parsedCount).toBe(8);
});
