import { memo } from 'react';
import { Handle, Position, type NodeProps } from '@xyflow/react';
import type { StateFlowNode } from '../serializer/serializer';

const TYPE_LABEL: Record<string, string> = {
  INITIAL: 'Initial',
  INTERMEDIATE: 'Intermediate',
  FINAL: 'Final',
};

/**
 * Canvas node for a StateSpec. Target handle on the left, source handle on the
 * right. FINAL states have no source handle (no outgoing transitions allowed).
 */
function StateNodeComponent({ id, data, selected, isConnectable }: NodeProps<StateFlowNode>) {
  const type = String(data.type);
  const isFinal = type === 'FINAL';
  const typeClass = `wfe-type-${type.toLowerCase()}`;
  return (
    <div
      className={`wfe-state-node ${typeClass}${selected ? ' is-selected' : ''}`}
      data-testid={`state-node-${id}`}
      title={id}
    >
      <Handle type="target" position={Position.Left} className="wfe-handle" isConnectable={isConnectable} />
      <div className="wfe-state-node__header">
        <span className={`wfe-badge ${typeClass}`}>{TYPE_LABEL[type] ?? type}</span>
        {data.category ? <span className="wfe-state-node__category">{data.category}</span> : null}
      </div>
      <div className="wfe-state-node__label">{data.label || <em>Untitled</em>}</div>
      <div className="wfe-state-node__id">{id}</div>
      {isFinal ? null : (
        <Handle type="source" position={Position.Right} className="wfe-handle" isConnectable={isConnectable} />
      )}
    </div>
  );
}

export const StateNode = memo(StateNodeComponent);
StateNode.displayName = 'StateNode';
