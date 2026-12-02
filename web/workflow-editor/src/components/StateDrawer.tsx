import { useId } from 'react';
import type { StateNodeData, StateType } from '../types/workflow';
import type { StateFlowNode } from '../serializer/serializer';
import { IdField } from './IdField';

export interface StateDrawerProps {
  node: StateFlowNode;
  isInitial: boolean;
  takenIds: Set<string>;
  readOnly?: boolean;
  onRename: (oldId: string, newId: string) => void;
  onChange: (id: string, patch: Partial<StateNodeData>) => void;
  onMakeInitial: (id: string) => void;
  onDelete: (id: string) => void;
  onClose: () => void;
}

const CATEGORY_SUGGESTIONS = ['TODO', 'IN_PROGRESS', 'DONE'];

export function StateDrawer({
  node,
  isInitial,
  takenIds,
  readOnly,
  onRename,
  onChange,
  onMakeInitial,
  onDelete,
  onClose,
}: StateDrawerProps) {
  const uid = useId();
  const { data } = node;
  return (
    <section className="wfe-drawer" aria-label="State properties" data-testid="state-drawer">
      <header className="wfe-drawer__header">
        <div>
          <div className="wfe-drawer__kicker">State</div>
          <h3 className="wfe-drawer__title">{data.label || node.id}</h3>
        </div>
        <button type="button" className="wfe-btn wfe-btn--icon" onClick={onClose} aria-label="Close">
          ×
        </button>
      </header>
      <div className="wfe-drawer__body">
        <div className="wfe-field">
          <label className="wfe-label" htmlFor={`${uid}-id`}>
            ID
          </label>
          <IdField
            id={`${uid}-id`}
            value={node.id}
            taken={takenIds}
            disabled={readOnly}
            onCommit={(next) => onRename(node.id, next)}
          />
          <span className="wfe-hint">Renaming updates connected transitions and the initial state.</span>
        </div>
        <label className="wfe-field" htmlFor={`${uid}-label`}>
          <span className="wfe-label">Label</span>
          <input
            id={`${uid}-label`}
            className="wfe-input"
            value={data.label}
            disabled={readOnly}
            onChange={(e) => onChange(node.id, { label: e.target.value })}
          />
        </label>
        <label className="wfe-field" htmlFor={`${uid}-type`}>
          <span className="wfe-label">Type</span>
          <select
            id={`${uid}-type`}
            className="wfe-input"
            value={data.type}
            disabled={readOnly}
            onChange={(e) => onChange(node.id, { type: e.target.value as StateType })}
          >
            <option value="INITIAL">INITIAL</option>
            <option value="INTERMEDIATE">INTERMEDIATE</option>
            <option value="FINAL">FINAL</option>
          </select>
        </label>
        <label className="wfe-field" htmlFor={`${uid}-category`}>
          <span className="wfe-label">Category</span>
          <input
            id={`${uid}-category`}
            className="wfe-input"
            value={data.category ?? ''}
            list={`${uid}-categories`}
            disabled={readOnly}
            placeholder="e.g. TODO, IN_PROGRESS, DONE"
            onChange={(e) => onChange(node.id, { category: e.target.value === '' ? undefined : e.target.value })}
          />
          <datalist id={`${uid}-categories`}>
            {CATEGORY_SUGGESTIONS.map((c) => (
              <option key={c} value={c} />
            ))}
          </datalist>
        </label>
        <div className="wfe-field">
          <span className="wfe-label">Initial state</span>
          {isInitial ? (
            <span className="wfe-muted">This is the workflow's initial state.</span>
          ) : (
            <button
              type="button"
              className="wfe-btn wfe-btn--small"
              disabled={readOnly}
              onClick={() => onMakeInitial(node.id)}
            >
              Make initial state
            </button>
          )}
        </div>
      </div>
      {readOnly ? null : (
        <footer className="wfe-drawer__footer">
          <button type="button" className="wfe-btn wfe-btn--danger" onClick={() => onDelete(node.id)}>
            Delete state
          </button>
        </footer>
      )}
    </section>
  );
}
