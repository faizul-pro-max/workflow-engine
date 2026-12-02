import { useId } from 'react';
import type { DefinitionBase, StateFlowNode } from '../serializer/serializer';

export interface WorkflowPanelProps {
  base: DefinitionBase;
  nodes: StateFlowNode[];
  transitionCount: number;
  readOnly?: boolean;
  onChange: (patch: Partial<DefinitionBase>) => void;
}

/** Workflow-level properties, shown when nothing is selected. */
export function WorkflowPanel({ base, nodes, transitionCount, readOnly, onChange }: WorkflowPanelProps) {
  const uid = useId();
  return (
    <section className="wfe-drawer" aria-label="Workflow properties" data-testid="workflow-panel">
      <header className="wfe-drawer__header">
        <div>
          <div className="wfe-drawer__kicker">Workflow</div>
          <h3 className="wfe-drawer__title">{base.name || base.workflow_id || 'Untitled workflow'}</h3>
        </div>
      </header>
      <div className="wfe-drawer__body">
        <label className="wfe-field" htmlFor={`${uid}-wid`}>
          <span className="wfe-label">Workflow ID</span>
          <input
            id={`${uid}-wid`}
            className="wfe-input wfe-input--mono"
            value={base.workflow_id}
            disabled={readOnly}
            onChange={(e) => onChange({ workflow_id: e.target.value })}
          />
        </label>
        <label className="wfe-field" htmlFor={`${uid}-name`}>
          <span className="wfe-label">Name</span>
          <input
            id={`${uid}-name`}
            className="wfe-input"
            value={base.name ?? ''}
            disabled={readOnly}
            onChange={(e) => onChange({ name: e.target.value === '' ? undefined : e.target.value })}
          />
        </label>
        <label className="wfe-field" htmlFor={`${uid}-tenant`}>
          <span className="wfe-label">Tenant ID</span>
          <input
            id={`${uid}-tenant`}
            className="wfe-input wfe-input--mono"
            value={base.tenant_id ?? ''}
            disabled={readOnly}
            placeholder="(optional; must match X-Tenant-ID)"
            onChange={(e) => onChange({ tenant_id: e.target.value === '' ? undefined : e.target.value })}
          />
        </label>
        <label className="wfe-field" htmlFor={`${uid}-initial`}>
          <span className="wfe-label">Initial state</span>
          <select
            id={`${uid}-initial`}
            className="wfe-input"
            value={base.initial_state}
            disabled={readOnly}
            onChange={(e) => onChange({ initial_state: e.target.value })}
          >
            {nodes.some((n) => n.id === base.initial_state) ? null : (
              <option value={base.initial_state}>{base.initial_state || '(none)'}</option>
            )}
            {nodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.data.label || n.id} ({n.data.type})
              </option>
            ))}
          </select>
        </label>
        <dl className="wfe-stats">
          <div>
            <dt>Version</dt>
            <dd>{base.version || '(unpublished)'}</dd>
          </div>
          <div>
            <dt>States</dt>
            <dd>{nodes.length}</dd>
          </div>
          <div>
            <dt>Transitions</dt>
            <dd>{transitionCount}</dd>
          </div>
        </dl>
        <div className="wfe-help">
          <strong>Tips</strong>
          <ul>
            <li>Drag from a state's right handle to another state to add a transition.</li>
            <li>Click a state or transition label to edit it.</li>
            <li>Select an element and press Backspace to delete it.</li>
          </ul>
        </div>
      </div>
    </section>
  );
}
