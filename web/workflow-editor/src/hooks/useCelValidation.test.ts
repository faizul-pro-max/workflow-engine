import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createApiClient } from '../api/client';
import { LruCache, useCelValidation, type CelValidator } from './useCelValidation';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

/** A fetch mock that records calls and their abort signals and resolves on demand. */
function controllableFetch() {
  const calls: { body: { expression: string }; signal: AbortSignal; resolve: (r: Response) => void }[] = [];
  const fetchImpl = vi.fn((_url: RequestInfo | URL, init?: RequestInit) => {
    return new Promise<Response>((resolve, reject) => {
      const signal = init?.signal as AbortSignal;
      signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
      calls.push({ body: JSON.parse(String(init?.body)), signal, resolve });
    });
  });
  return { calls, fetchImpl: fetchImpl as unknown as typeof fetch };
}

describe('useCelValidation', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('is idle for an empty expression and never calls the validator', () => {
    const validator = vi.fn<CelValidator>();
    const { result } = renderHook(() => useCelValidation('   ', validator));
    expect(result.current.status).toBe('idle');
    act(() => vi.advanceTimersByTime(1000));
    expect(validator).not.toHaveBeenCalled();
  });

  it('debounces (400 ms) and aborts the in-flight request when the expression changes', async () => {
    const { calls, fetchImpl } = controllableFetch();
    const client = createApiClient({ fetchImpl });
    const validator: CelValidator = (e, s) => client.validateCel(e, s);

    const { result, rerender } = renderHook(({ expr }) => useCelValidation(expr, validator), {
      initialProps: { expr: 'doc.a' },
    });
    expect(result.current.status).toBe('checking');

    // typing quickly: only the last expression is sent
    act(() => vi.advanceTimersByTime(200));
    rerender({ expr: 'doc.a ==' });
    act(() => vi.advanceTimersByTime(399));
    expect(calls).toHaveLength(0);
    act(() => vi.advanceTimersByTime(1));
    expect(calls).toHaveLength(1);
    expect(calls[0]?.body).toEqual({ expression: 'doc.a ==' });
    // heuristic is instant
    expect(result.current.heuristic[0]?.message).toMatch(/==/);

    // a new edit aborts the in-flight request
    rerender({ expr: 'doc.a == true' });
    expect(calls[0]?.signal.aborted).toBe(true);
    act(() => vi.advanceTimersByTime(400));
    expect(calls).toHaveLength(2);

    await act(async () => {
      calls[1]?.resolve(jsonResponse({ valid: true, issues: [] }));
      await vi.runAllTimersAsync();
    });
    expect(result.current.status).toBe('valid');
    expect(result.current.issues).toEqual([]);
  });

  it('reports invalid with line/column issues and caches results', async () => {
    const validator = vi.fn<CelValidator>().mockResolvedValue({
      valid: false,
      issues: [{ message: "Syntax error: mismatched input '<EOF>'", line: 1, column: 18 }],
    });
    const { result, rerender } = renderHook(({ expr }) => useCelValidation(expr, validator), {
      initialProps: { expr: 'doc.has_invoice ==' },
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(400);
    });
    expect(result.current.status).toBe('invalid');
    expect(result.current.issues[0]).toMatchObject({ line: 1, column: 18 });

    rerender({ expr: 'x' });
    rerender({ expr: 'doc.has_invoice ==' });
    expect(result.current.status).toBe('invalid'); // served from cache, no debounce
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(validator).toHaveBeenCalledTimes(1); // 'x' was debounced away; the original came from the cache
  });

  it('degrades to "unavailable" when the backend is unreachable', async () => {
    const fetchImpl = vi.fn().mockRejectedValue(new TypeError('Failed to fetch')) as unknown as typeof fetch;
    const client = createApiClient({ fetchImpl });
    const validator: CelValidator = (e, s) => client.validateCel(e, s);
    const { result } = renderHook(() => useCelValidation('doc.ok == true', validator));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(400);
    });
    expect(result.current.status).toBe('unavailable');
    expect(result.current.reason).toMatch(/unreachable/);
  });
});

describe('LruCache', () => {
  it('evicts the least recently used entry', () => {
    const c = new LruCache<string, number>(2);
    c.set('a', 1);
    c.set('b', 2);
    c.get('a');
    c.set('c', 3);
    expect(c.get('b')).toBeUndefined();
    expect(c.get('a')).toBe(1);
    expect(c.get('c')).toBe(3);
    expect(c.size).toBe(2);
  });
});
