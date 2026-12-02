import type { StateSpec, TransitionSpec } from '../types/workflow';

export const LAYOUT_COLUMN_WIDTH = 260;
export const LAYOUT_ROW_HEIGHT = 140;

export interface XY {
  x: number;
  y: number;
}

/**
 * Deterministic layered layout (no external layout library).
 *
 * States are assigned a column by BFS depth from the initial state, following
 * `from -> to` edges plus `from -> approval_config.reject_state` edges (the same
 * graph the backend uses for reachability). Within a column, states keep their
 * discovery order and are centred vertically around y = 0. States that are not
 * reachable from the initial state are placed in one extra column on the right.
 */
export function computeLayout(
  states: Pick<StateSpec, 'id'>[],
  transitions: Pick<TransitionSpec, 'from' | 'to' | 'approval_config'>[],
  initialState: string,
): Record<string, XY> {
  const ids = states.map((s) => s.id);
  const known = new Set(ids);
  const adjacency = new Map<string, string[]>();
  for (const id of ids) adjacency.set(id, []);
  for (const t of transitions) {
    const out = adjacency.get(t.from);
    if (!out) continue;
    if (known.has(t.to)) out.push(t.to);
    const reject = t.approval_config?.reject_state;
    if (reject && known.has(reject)) out.push(reject);
  }

  const depth = new Map<string, number>();
  const order: string[] = [];
  // Start from the initial state; if it does not exist fall back to the first INITIAL-like
  // entry (the first state), so a broken definition still gets a readable layout.
  const root = known.has(initialState) ? initialState : ids[0];
  if (root !== undefined) {
    depth.set(root, 0);
    const queue = [root];
    while (queue.length > 0) {
      const cur = queue.shift() as string;
      order.push(cur);
      const d = depth.get(cur) ?? 0;
      for (const next of adjacency.get(cur) ?? []) {
        if (!depth.has(next)) {
          depth.set(next, d + 1);
          queue.push(next);
        }
      }
    }
  }

  const maxDepth = Math.max(-1, ...depth.values());
  for (const id of ids) {
    if (!depth.has(id)) {
      depth.set(id, maxDepth + 1);
      order.push(id);
    }
  }

  const columns = new Map<number, string[]>();
  for (const id of order) {
    const d = depth.get(id) ?? 0;
    const col = columns.get(d) ?? [];
    col.push(id);
    columns.set(d, col);
  }

  const result: Record<string, XY> = {};
  for (const [d, col] of columns) {
    col.forEach((id, row) => {
      result[id] = {
        x: d * LAYOUT_COLUMN_WIDTH,
        y: Math.round((row - (col.length - 1) / 2) * LAYOUT_ROW_HEIGHT),
      };
    });
  }
  return result;
}
