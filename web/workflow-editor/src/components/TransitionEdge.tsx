import { memo } from 'react';
import {
  BaseEdge,
  EdgeLabelRenderer,
  getBezierPath,
  useStore,
  type EdgeProps,
  type ReactFlowState,
} from '@xyflow/react';
import type { TransitionFlowEdge } from '../serializer/serializer';

const PARALLEL_SPACING = 46;
const LOOP_HEIGHT = 110;
const LOOP_STEP = 46;

/**
 * Position of this edge among all edges connecting the same (unordered) pair of
 * nodes. Returned as a primitive string so the selector only re-renders this
 * edge when its own slot changes, not on every edge-array update.
 */
function useParallelSlot(id: string, source: string, target: string): { index: number; count: number } {
  const slot = useStore((s: ReactFlowState) => {
    let index = 0;
    let count = 0;
    for (const e of s.edges) {
      const same =
        source === target
          ? e.source === source && e.target === target
          : (e.source === source && e.target === target) || (e.source === target && e.target === source);
      if (!same) continue;
      if (e.id === id) index = count;
      count++;
    }
    return `${index}/${count}`;
  });
  const [index, count] = slot.split('/').map(Number) as [number, number];
  return { index, count };
}

function TransitionEdgeComponent(props: EdgeProps<TransitionFlowEdge>) {
  const { id, source, target, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, selected, markerEnd, style } = props;
  const { index, count } = useParallelSlot(id, source, target);

  let path: string;
  let labelX: number;
  let labelY: number;

  if (source === target) {
    // Self-loop: an arc above the node from the right (source) handle to the left (target) handle.
    const h = LOOP_HEIGHT + index * LOOP_STEP;
    const spread = 50 + index * 14;
    path = `M ${sourceX},${sourceY} C ${sourceX + spread},${sourceY - h} ${targetX - spread},${targetY - h} ${targetX},${targetY}`;
    labelX = (sourceX + targetX) / 2;
    labelY = (sourceY + targetY) / 2 - h * 0.75;
  } else if (count <= 1) {
    [path, labelX, labelY] = getBezierPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition });
  } else {
    // Parallel edges: quadratic curves whose control points are offset
    // perpendicular to the canonical (sorted) direction of the node pair, so A->B
    // and B->A edges fan out consistently instead of overlapping.
    const offset = (index - (count - 1) / 2) * PARALLEL_SPACING * 2;
    const canonicalForward = source < target;
    const dx = targetX - sourceX;
    const dy = targetY - sourceY;
    const len = Math.hypot(dx, dy) || 1;
    let nx = -dy / len;
    let ny = dx / len;
    if (!canonicalForward) {
      nx = -nx;
      ny = -ny;
    }
    const mx = (sourceX + targetX) / 2;
    const my = (sourceY + targetY) / 2;
    const cx = mx + nx * offset;
    const cy = my + ny * offset;
    path = `M ${sourceX},${sourceY} Q ${cx},${cy} ${targetX},${targetY}`;
    // Point on the quadratic curve at t = 0.5.
    labelX = 0.25 * sourceX + 0.5 * cx + 0.25 * targetX;
    labelY = 0.25 * sourceY + 0.5 * cy + 0.25 * targetY;
  }

  const approval = data?.approval_config;
  const hasGuard = Boolean(data?.guard_expression && data.guard_expression.trim() !== '');
  let approvalBadge: string | null = null;
  if (approval?.required) {
    const strategy = approval.strategy || 'ANY_ONE';
    const n =
      strategy === 'QUORUM' ? approval.min_approvals : strategy === 'ALL' ? approval.eligible_count : undefined;
    approvalBadge = `approval: ${strategy}${n ? ` ${n}` : ''}`;
  }

  return (
    <>
      <BaseEdge
        id={id}
        path={path}
        markerEnd={markerEnd}
        style={style}
        interactionWidth={22}
        className={selected ? 'wfe-edge is-selected' : 'wfe-edge'}
      />
      <EdgeLabelRenderer>
        <div
          className={`wfe-edge-label nodrag nopan${selected ? ' is-selected' : ''}`}
          style={{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }}
          data-testid={`edge-label-${id}`}
          data-edge-id={id}
        >
          <div className="wfe-edge-label__name">{data?.name || <em>unnamed</em>}</div>
          {approvalBadge || hasGuard ? (
            <div className="wfe-edge-label__badges">
              {approvalBadge ? <span className="wfe-chip wfe-chip--approval">{approvalBadge}</span> : null}
              {hasGuard ? (
                <span className="wfe-chip wfe-chip--guard" title={data?.guard_expression}>
                  guard
                </span>
              ) : null}
            </div>
          ) : null}
        </div>
      </EdgeLabelRenderer>
    </>
  );
}

export const TransitionEdge = memo(TransitionEdgeComponent);
TransitionEdge.displayName = 'TransitionEdge';
