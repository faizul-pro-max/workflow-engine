import { MarkerType, type Edge, type Node } from '@xyflow/react';
import type {
  ApprovalConfig,
  StateNodeData,
  StateSpec,
  TransitionEdgeData,
  TransitionSpec,
  WorkflowDefinition,
} from '../types/workflow';
import { computeLayout, type XY } from './layout';

export type StateFlowNode = Node<StateNodeData, 'state'>;
export type TransitionFlowEdge = Edge<TransitionEdgeData, 'transition'>;

/** Definition-level fields that are not represented by nodes or edges. */
export type DefinitionBase = Pick<
  WorkflowDefinition,
  'workflow_id' | 'name' | 'tenant_id' | 'version' | 'initial_state'
> &
  Partial<Pick<WorkflowDefinition, 'created_at'>>;

export interface WorkflowGraph {
  nodes: StateFlowNode[];
  edges: TransitionFlowEdge[];
  base: DefinitionBase;
}

export const EDGE_MARKER = { type: MarkerType.ArrowClosed, width: 18, height: 18 } as const;

/** Returns a shallow copy of `obj` without keys whose value is `undefined`. */
export function compact<T extends object>(obj: T): T {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(obj)) {
    if (v !== undefined) out[k] = v;
  }
  return out as T;
}

function isXY(v: unknown): v is XY {
  return (
    typeof v === 'object' &&
    v !== null &&
    typeof (v as XY).x === 'number' &&
    typeof (v as XY).y === 'number' &&
    Number.isFinite((v as XY).x) &&
    Number.isFinite((v as XY).y)
  );
}

function stripPosition(meta: StateSpec['meta']): StateSpec['meta'] | undefined {
  if (!meta) return undefined;
  const { position: _position, ...rest } = meta;
  return Object.keys(rest).length > 0 ? rest : undefined;
}

export function stateToNode(state: StateSpec, position: XY): StateFlowNode {
  const { id, meta, ...rest } = state;
  const data = compact({ ...rest, meta: stripPosition(meta) }) as StateNodeData;
  return { id, type: 'state', position: { x: position.x, y: position.y }, data };
}

export function transitionToEdge(tr: TransitionSpec): TransitionFlowEdge {
  const { id, from, to, ...rest } = tr;
  return {
    id,
    source: from,
    target: to,
    type: 'transition',
    markerEnd: EDGE_MARKER,
    data: { ...rest } as TransitionEdgeData,
  };
}

/** Canonical WorkflowDefinition -> React Flow graph. */
export function definitionToGraph(def: WorkflowDefinition): WorkflowGraph {
  const states = def.states ?? [];
  const transitions = def.transitions ?? [];
  const needsLayout = states.some((s) => !isXY(s.meta?.position));
  const layout = needsLayout ? computeLayout(states, transitions, def.initial_state) : {};

  const nodes = states.map((s) => {
    const stored = s.meta?.position;
    const pos = isXY(stored) ? stored : (layout[s.id] ?? { x: 0, y: 0 });
    return stateToNode(s, pos);
  });
  const edges = transitions.map(transitionToEdge);
  const base = compact<DefinitionBase>({
    workflow_id: def.workflow_id,
    tenant_id: def.tenant_id,
    version: def.version,
    name: def.name,
    initial_state: def.initial_state,
    created_at: def.created_at,
  });
  return { nodes, edges, base };
}

export function nodeToState(node: Pick<StateFlowNode, 'id' | 'position' | 'data'>): StateSpec {
  const { label, type, category, meta, ...extra } = node.data;
  return compact({
    ...extra,
    id: node.id,
    label,
    type,
    category,
    meta: {
      ...(meta ?? {}),
      position: { x: Math.round(node.position.x), y: Math.round(node.position.y) },
    },
  }) as StateSpec;
}

function normalizeApproval(cfg: ApprovalConfig | undefined): ApprovalConfig {
  return compact({ ...(cfg ?? { required: false }), required: Boolean(cfg?.required) });
}

export function edgeToTransition(
  edge: Pick<TransitionFlowEdge, 'id' | 'source' | 'target' | 'data'>,
): TransitionSpec {
  const data = (edge.data ?? {}) as Partial<TransitionEdgeData>;
  const { name, allowed_roles, guard_expression, approval_config, post_actions, ...extra } = data;
  return compact({
    ...extra,
    id: edge.id,
    name: name ?? '',
    from: edge.source,
    to: edge.target,
    allowed_roles: [...(allowed_roles ?? [])],
    guard_expression,
    approval_config: normalizeApproval(approval_config),
    post_actions,
  }) as TransitionSpec;
}

/** React Flow graph -> canonical WorkflowDefinition (positions persisted in meta.position). */
export function graphToDefinition(
  nodes: Pick<StateFlowNode, 'id' | 'position' | 'data'>[],
  edges: Pick<TransitionFlowEdge, 'id' | 'source' | 'target' | 'data'>[],
  base: DefinitionBase,
): WorkflowDefinition {
  return compact<WorkflowDefinition>({
    workflow_id: base.workflow_id,
    tenant_id: base.tenant_id,
    version: base.version,
    name: base.name,
    initial_state: base.initial_state,
    states: nodes.map(nodeToState),
    transitions: edges.map(edgeToTransition),
    created_at: base.created_at,
  });
}

/** Returns `prefix`, or `prefix_2`, `prefix_3`, ... whichever is not in `taken`. */
export function uniqueId(prefix: string, taken: Iterable<string>): string {
  const set = new Set(taken);
  if (!set.has(prefix)) return prefix;
  for (let i = 2; ; i++) {
    const candidate = `${prefix}_${i}`;
    if (!set.has(candidate)) return candidate;
  }
}

/** Builds the edge created when the user connects `source` to `target` on the canvas. */
export function createTransitionEdge(
  source: StateFlowNode,
  target: StateFlowNode,
  existingEdgeIds: Iterable<string>,
): TransitionFlowEdge {
  const id = uniqueId(`tr_${source.id}_${target.id}`, existingEdgeIds);
  return transitionToEdge({
    id,
    name: `${source.data.label || source.id} → ${target.data.label || target.id}`,
    from: source.id,
    to: target.id,
    allowed_roles: [],
    approval_config: { required: false },
  });
}

/**
 * Renames a state id everywhere it is referenced in the graph: the node itself,
 * edge source/target and approval_config.reject_state. Callers update
 * `initial_state` separately (see renameInBase).
 */
export function renameState(
  nodes: StateFlowNode[],
  edges: TransitionFlowEdge[],
  oldId: string,
  newId: string,
): { nodes: StateFlowNode[]; edges: TransitionFlowEdge[] } {
  if (oldId === newId) return { nodes, edges };
  return {
    nodes: nodes.map((n) => (n.id === oldId ? { ...n, id: newId } : n)),
    edges: edges.map((e) => {
      const reject = e.data?.approval_config?.reject_state;
      if (e.source !== oldId && e.target !== oldId && reject !== oldId) return e;
      const next: TransitionFlowEdge = {
        ...e,
        source: e.source === oldId ? newId : e.source,
        target: e.target === oldId ? newId : e.target,
      };
      if (reject === oldId && e.data) {
        next.data = {
          ...e.data,
          approval_config: { ...e.data.approval_config, reject_state: newId },
        };
      }
      return next;
    }),
  };
}

export function renameInBase(base: DefinitionBase, oldId: string, newId: string): DefinitionBase {
  return base.initial_state === oldId ? { ...base, initial_state: newId } : base;
}

/** Re-applies the automatic layout to every node, keeping everything else intact. */
export function autoLayoutNodes(
  nodes: StateFlowNode[],
  edges: TransitionFlowEdge[],
  initialState: string,
): StateFlowNode[] {
  const layout = computeLayout(
    nodes,
    edges.map((e) => ({ from: e.source, to: e.target, approval_config: e.data?.approval_config ?? { required: false } })),
    initialState,
  );
  return nodes.map((n) => ({ ...n, position: layout[n.id] ?? n.position }));
}

/** Parses user-supplied JSON into a WorkflowDefinition, checking the basic shape. */
export function parseDefinitionJson(text: string): WorkflowDefinition {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch (e) {
    throw new Error(`Invalid JSON: ${e instanceof Error ? e.message : String(e)}`);
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    throw new Error('Expected a JSON object (WorkflowDefinition)');
  }
  const def = parsed as Partial<WorkflowDefinition>;
  if (!Array.isArray(def.states)) throw new Error('"states" must be an array');
  if (def.transitions !== undefined && !Array.isArray(def.transitions)) throw new Error('"transitions" must be an array');
  for (const [i, s] of def.states.entries()) {
    if (typeof s !== 'object' || s === null || typeof s.id !== 'string') throw new Error(`states[${i}] needs a string "id"`);
  }
  for (const [i, t] of (def.transitions ?? []).entries()) {
    if (typeof t !== 'object' || t === null || typeof t.id !== 'string' || typeof t.from !== 'string' || typeof t.to !== 'string') {
      throw new Error(`transitions[${i}] needs string "id", "from" and "to"`);
    }
  }
  return {
    ...def,
    workflow_id: typeof def.workflow_id === 'string' ? def.workflow_id : '',
    version: typeof def.version === 'number' ? def.version : 0,
    initial_state: typeof def.initial_state === 'string' ? def.initial_state : '',
    states: def.states,
    transitions: (def.transitions ?? []).map((t) => ({
      ...t,
      allowed_roles: Array.isArray(t.allowed_roles) ? t.allowed_roles : [],
      approval_config: t.approval_config ?? { required: false },
    })),
  } as WorkflowDefinition;
}
