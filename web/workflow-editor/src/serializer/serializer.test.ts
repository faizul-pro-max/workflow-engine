import { describe, expect, it } from 'vitest';
import customs from '../fixtures/customs_clearance.json';
import type { WorkflowDefinition } from '../types/workflow';
import {
  autoLayoutNodes,
  createTransitionEdge,
  definitionToGraph,
  graphToDefinition,
  parseDefinitionJson,
  renameInBase,
  renameState,
} from './serializer';
import { computeLayout, LAYOUT_COLUMN_WIDTH, LAYOUT_ROW_HEIGHT } from './layout';

const fixture = customs as WorkflowDefinition;
const clone = <T,>(v: T): T => structuredClone(v);

function stripPositions(def: WorkflowDefinition): WorkflowDefinition {
  return {
    ...def,
    states: def.states.map((s) => {
      if (!s.meta) return s;
      const { position: _p, ...rest } = s.meta;
      const { meta: _m, ...state } = s;
      return Object.keys(rest).length > 0 ? { ...state, meta: rest } : state;
    }),
  };
}

function roundTrip(def: WorkflowDefinition): WorkflowDefinition {
  const g = definitionToGraph(def);
  return graphToDefinition(g.nodes, g.edges, g.base);
}

describe('serializer round-trip', () => {
  it('reproduces the customs fixture losslessly (ignoring added meta.position)', () => {
    const out = roundTrip(clone(fixture));
    expect(stripPositions(out)).toStrictEqual(fixture);
    // also identical as canonical JSON (no undefined keys, no extra keys)
    expect(JSON.parse(JSON.stringify(stripPositions(out)))).toStrictEqual(fixture);
  });

  it('is idempotent: a second round trip is identical to the first', () => {
    const once = roundTrip(clone(fixture));
    expect(roundTrip(clone(once))).toStrictEqual(once);
  });

  it('maps states to nodes and transitions to edges', () => {
    const g = definitionToGraph(clone(fixture));
    expect(g.nodes.map((n) => n.id)).toEqual(['draft', 'pending_check', 'approved', 'rejected']);
    expect(g.nodes.every((n) => n.type === 'state')).toBe(true);
    const approve = g.edges.find((e) => e.id === 'tr_approve');
    expect(approve).toMatchObject({ source: 'pending_check', target: 'approved', type: 'transition' });
    expect(approve?.data).not.toHaveProperty('id');
    expect(approve?.data).not.toHaveProperty('from');
    expect(approve?.data?.approval_config).toEqual(fixture.transitions[1]?.approval_config);
  });

  it('auto-lays out states without positions (BFS columns from the initial state)', () => {
    const g = definitionToGraph(clone(fixture));
    const pos = Object.fromEntries(g.nodes.map((n) => [n.id, n.position]));
    expect(pos.draft).toEqual({ x: 0, y: 0 });
    expect(pos.pending_check).toEqual({ x: LAYOUT_COLUMN_WIDTH, y: 0 });
    expect(pos.approved?.x).toBe(2 * LAYOUT_COLUMN_WIDTH);
    expect(pos.rejected?.x).toBe(2 * LAYOUT_COLUMN_WIDTH);
    expect(Math.abs((pos.rejected?.y ?? 0) - (pos.approved?.y ?? 0))).toBe(LAYOUT_ROW_HEIGHT);
  });

  it('keeps stored positions and other meta keys, rounding positions on export', () => {
    const def = clone(fixture);
    def.states[0]!.meta = { position: { x: 12, y: -40 }, color: 'teal' };
    def.states.slice(1).forEach((s, i) => (s.meta = { position: { x: 300 + i * 10, y: 50 } }));
    const g = definitionToGraph(def);
    expect(g.nodes[0]?.position).toEqual({ x: 12, y: -40 });
    expect(g.nodes[0]?.data.meta).toEqual({ color: 'teal' });

    g.nodes[0]!.position = { x: 101.6, y: 19.2 };
    const out = graphToDefinition(g.nodes, g.edges, g.base);
    expect(out.states[0]?.meta).toEqual({ color: 'teal', position: { x: 102, y: 19 } });
    expect(out.states[1]?.meta?.position).toEqual({ x: 300, y: 50 });
  });

  it('preserves definition-level fields and unknown extra keys', () => {
    const def = { ...clone(fixture), tenant_id: 't1', created_at: '2026-01-01T00:00:00Z' };
    (def.transitions[0] as unknown as Record<string, unknown>).x_custom = 42;
    const out = roundTrip(def);
    expect(out.tenant_id).toBe('t1');
    expect(out.created_at).toBe('2026-01-01T00:00:00Z');
    expect((out.transitions[0] as unknown as Record<string, unknown>).x_custom).toBe(42);
  });
});

describe('graph edits', () => {
  it('renaming a state id propagates to edges, reject_state and initial_state', () => {
    const g = definitionToGraph(clone(fixture));
    const r1 = renameState(g.nodes, g.edges, 'pending_check', 'review');
    const r2 = renameState(r1.nodes, r1.edges, 'rejected', 'declined');
    const r3 = renameState(r2.nodes, r2.edges, 'draft', 'start');
    const base = renameInBase(g.base, 'draft', 'start');
    const out = graphToDefinition(r3.nodes, r3.edges, base);
    expect(out.initial_state).toBe('start');
    expect(out.states.map((s) => s.id)).toEqual(['start', 'review', 'approved', 'declined']);
    expect(out.transitions[0]).toMatchObject({ from: 'start', to: 'review' });
    expect(out.transitions[1]).toMatchObject({ from: 'review', to: 'approved' });
    expect(out.transitions[1]?.approval_config.reject_state).toBe('declined');
  });

  it('creates new transitions with unique ids and default fields', () => {
    const g = definitionToGraph(clone(fixture));
    const [draft, pending] = g.nodes;
    const e1 = createTransitionEdge(draft!, pending!, g.edges.map((e) => e.id));
    expect(e1.id).toBe('tr_draft_pending_check');
    const e2 = createTransitionEdge(draft!, pending!, [...g.edges.map((e) => e.id), e1.id]);
    expect(e2.id).toBe('tr_draft_pending_check_2');
    const e3 = createTransitionEdge(draft!, pending!, [e1.id, e2.id]);
    expect(e3.id).toBe('tr_draft_pending_check_3');
    expect(e1.data).toEqual({
      name: 'Draft → Pending Checker',
      allowed_roles: [],
      approval_config: { required: false },
    });
  });

  it('auto-layout places unreachable states in an extra column', () => {
    const layout = computeLayout(
      [{ id: 'a' }, { id: 'b' }, { id: 'orphan' }],
      [{ from: 'a', to: 'b', approval_config: { required: false } }],
      'a',
    );
    expect(layout.a).toEqual({ x: 0, y: 0 });
    expect(layout.b).toEqual({ x: LAYOUT_COLUMN_WIDTH, y: 0 });
    expect(layout.orphan).toEqual({ x: 2 * LAYOUT_COLUMN_WIDTH, y: 0 });
  });

  it('autoLayoutNodes re-positions existing nodes', () => {
    const g = definitionToGraph(clone(fixture));
    const moved = g.nodes.map((n) => ({ ...n, position: { x: 999, y: 999 } }));
    const laid = autoLayoutNodes(moved, g.edges, 'draft');
    expect(laid.map((n) => n.position)).toEqual(g.nodes.map((n) => n.position));
  });
});

describe('parseDefinitionJson', () => {
  it('accepts the fixture', () => {
    expect(parseDefinitionJson(JSON.stringify(fixture))).toStrictEqual(fixture);
  });
  it('rejects malformed input', () => {
    expect(() => parseDefinitionJson('{')).toThrow(/Invalid JSON/);
    expect(() => parseDefinitionJson('[]')).toThrow(/JSON object/);
    expect(() => parseDefinitionJson('{"states": 1}')).toThrow(/states/);
    expect(() => parseDefinitionJson('{"states": [], "transitions": [{"id": "x"}]}')).toThrow(/transitions\[0\]/);
  });
  it('fills defaults for missing transition fields', () => {
    const def = parseDefinitionJson('{"states": [], "transitions": [{"id": "t", "from": "a", "to": "b"}]}');
    expect(def.transitions[0]).toMatchObject({ allowed_roles: [], approval_config: { required: false } });
  });
});
