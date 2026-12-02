import { useEffect, useMemo, useState } from 'react';
import type { CelIssue, CelValidationResult } from '../types/workflow';
import { celHeuristic } from './celHeuristic';
import { describeError, isAbortError } from '../api/client';

export type CelValidator = (expression: string, signal?: AbortSignal) => Promise<CelValidationResult>;
export type CelStatus = 'idle' | 'checking' | 'valid' | 'invalid' | 'unavailable';

export interface CelValidationState {
  status: CelStatus;
  /** Issues reported by the authoritative validator (backend). */
  issues: CelIssue[];
  /** Instant client-side warnings (always computed, shown as warnings only). */
  heuristic: CelIssue[];
  /** Reason when status === 'unavailable'. */
  reason?: string;
}

const CACHE_SIZE = 100;

/** Tiny LRU cache built on Map insertion order. */
export class LruCache<K, V> {
  private readonly map = new Map<K, V>();
  constructor(private readonly max: number) {}
  get(key: K): V | undefined {
    const v = this.map.get(key);
    if (v !== undefined) {
      this.map.delete(key);
      this.map.set(key, v);
    }
    return v;
  }
  set(key: K, value: V): void {
    this.map.delete(key);
    this.map.set(key, value);
    while (this.map.size > this.max) {
      const oldest = this.map.keys().next();
      if (oldest.done) break;
      this.map.delete(oldest.value);
    }
  }
  get size(): number {
    return this.map.size;
  }
}

// One cache per validator function, so different backends never share results.
const caches = new WeakMap<CelValidator, LruCache<string, CelValidationResult>>();
function cacheFor(v: CelValidator): LruCache<string, CelValidationResult> {
  let c = caches.get(v);
  if (!c) {
    c = new LruCache(CACHE_SIZE);
    caches.set(v, c);
  }
  return c;
}

/**
 * Live CEL validation: debounced (default 400 ms), aborts in-flight requests when
 * the expression changes, caches results (LRU) and degrades to
 * status 'unavailable' when the backend cannot be reached.
 */
export function useCelValidation(
  expression: string,
  validator: CelValidator | undefined,
  debounceMs = 400,
): CelValidationState {
  const trimmed = expression.trim();
  const heuristic = useMemo(() => (trimmed ? celHeuristic(expression) : []), [expression, trimmed]);
  const [remote, setRemote] = useState<Omit<CelValidationState, 'heuristic'>>({ status: 'idle', issues: [] });

  useEffect(() => {
    if (!trimmed) {
      setRemote({ status: 'idle', issues: [] });
      return;
    }
    if (!validator) {
      setRemote({ status: 'unavailable', issues: [], reason: 'no validator configured' });
      return;
    }
    const cache = cacheFor(validator);
    const hit = cache.get(trimmed);
    if (hit) {
      setRemote({ status: hit.valid ? 'valid' : 'invalid', issues: hit.issues });
      return;
    }
    setRemote((prev) => ({ status: 'checking', issues: prev.issues }));
    const ctrl = new AbortController();
    const timer = setTimeout(() => {
      validator(trimmed, ctrl.signal).then(
        (res) => {
          if (ctrl.signal.aborted) return;
          cache.set(trimmed, res);
          setRemote({ status: res.valid ? 'valid' : 'invalid', issues: res.issues ?? [] });
        },
        (err: unknown) => {
          if (ctrl.signal.aborted || isAbortError(err)) return;
          setRemote({ status: 'unavailable', issues: [], reason: describeError(err) });
        },
      );
    }, debounceMs);
    return () => {
      clearTimeout(timer);
      ctrl.abort();
    };
  }, [trimmed, validator, debounceMs]);

  return { ...remote, heuristic };
}
