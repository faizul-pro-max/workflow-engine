import { useId } from 'react';
import type { ApprovalConfig, ApprovalStrategy, TransitionEdgeData } from '../types/workflow';
import type { TransitionFlowEdge } from '../serializer/serializer';
import type { CelValidator } from '../hooks/useCelValidation';
import { IdField } from './IdField';
import { RolesInput } from './RolesInput';
import { GuardExpressionInput } from './GuardExpressionInput';
import { PostActionsEditor } from './PostActionsEditor';

export interface StateOption {
  id: string;
  label: string;
  type: string;
}

export interface TransitionDrawerProps {
  edge: TransitionFlowEdge;
  states: StateOption[];
  takenIds: Set<string>;
  roleSuggestions: string[];
  celValidator?: CelValidator;
  readOnly?: boolean;
  onRename: (oldId: string, newId: string) => void;
  onChange: (id: string, data: TransitionEdgeData) => void;
  onReconnect: (id: string, from: string, to: string) => void;
  onDelete: (id: string) => void;
  onClose: () => void;
}

const EMPTY_DATA: TransitionEdgeData = { name: '', allowed_roles: [], approval_config: { required: false } };

function parseCount(v: string): number | undefined {
  if (v.trim() === '') return undefined;
  const n = Math.floor(Number(v));
  return Number.isFinite(n) ? n : undefined;
}

/** Form mapped 1:1 to TransitionSpec. */
export function TransitionDrawer({
  edge,
  states,
  takenIds,
  roleSuggestions,
  celValidator,
  readOnly,
  onRename,
  onChange,
  onReconnect,
  onDelete,
  onClose,
}: TransitionDrawerProps) {
  const uid = useId();
  const data = edge.data ?? EMPTY_DATA;
  const ac: ApprovalConfig = data.approval_config ?? { required: false };

  const set = (patch: Partial<TransitionEdgeData>) => {
    const next = { ...data, ...patch } as TransitionEdgeData;
    for (const k of Object.keys(patch)) {
      if ((next as Record<string, unknown>)[k] === undefined) delete (next as Record<string, unknown>)[k];
    }
    onChange(edge.id, next);
  };
  const setApproval = (patch: Partial<ApprovalConfig>) => {
    const next: ApprovalConfig = { ...ac, ...patch };
    for (const k of Object.keys(patch) as (keyof ApprovalConfig)[]) {
      if (next[k] === undefined) delete next[k];
    }
    set({ approval_config: next });
  };
  const toggleRequired = (required: boolean) => {
    if (required) {
      setApproval({ required: true });
    } else {
      // Drop approval-only fields (they would be ignored and trigger APPROVAL_FIELDS_IGNORED);
      // prevent_self_approval is kept because it also applies to non-approval transitions.
      set({
        approval_config: ac.prevent_self_approval
          ? { required: false, prevent_self_approval: true }
          : { required: false },
      });
    }
  };

  const strategy = ac.strategy ?? '';
  const fromState = states.find((s) => s.id === edge.source);

  return (
    <section className="wfe-drawer" aria-label="Transition properties" data-testid="transition-drawer">
      <header className="wfe-drawer__header">
        <div>
          <div className="wfe-drawer__kicker">Transition</div>
          <h3 className="wfe-drawer__title">{data.name || edge.id}</h3>
        </div>
        <button type="button" className="wfe-btn wfe-btn--icon" onClick={onClose} aria-label="Close">
          ×
        </button>
      </header>
      <div className="wfe-drawer__body">
        <label className="wfe-field" htmlFor={`${uid}-id`}>
          <span className="wfe-label">ID</span>
          <IdField
            id={`${uid}-id`}
            value={edge.id}
            taken={takenIds}
            disabled={readOnly}
            onCommit={(next) => onRename(edge.id, next)}
          />
        </label>
        <label className="wfe-field" htmlFor={`${uid}-name`}>
          <span className="wfe-label">Name</span>
          <input
            id={`${uid}-name`}
            className="wfe-input"
            value={data.name}
            disabled={readOnly}
            onChange={(e) => set({ name: e.target.value })}
          />
        </label>
        <div className="wfe-row">
          <label className="wfe-field" htmlFor={`${uid}-from`}>
            <span className="wfe-label">From</span>
            <select
              id={`${uid}-from`}
              className="wfe-input"
              value={edge.source}
              disabled={readOnly}
              onChange={(e) => onReconnect(edge.id, e.target.value, edge.target)}
            >
              {states.map((s) => (
                <option key={s.id} value={s.id} disabled={s.type === 'FINAL'}>
                  {s.label || s.id}
                </option>
              ))}
            </select>
          </label>
          <label className="wfe-field" htmlFor={`${uid}-to`}>
            <span className="wfe-label">To</span>
            <select
              id={`${uid}-to`}
              className="wfe-input"
              value={edge.target}
              disabled={readOnly}
              onChange={(e) => onReconnect(edge.id, edge.source, e.target.value)}
            >
              {states.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.label || s.id}
                </option>
              ))}
            </select>
          </label>
        </div>
        {fromState?.type === 'FINAL' ? (
          <div className="wfe-field-error">Transitions cannot leave a FINAL state.</div>
        ) : null}

        <div className="wfe-field">
          <label className="wfe-label" htmlFor={`${uid}-roles`}>
            Allowed roles
          </label>
          <RolesInput
            id={`${uid}-roles`}
            value={data.allowed_roles ?? []}
            suggestions={roleSuggestions}
            disabled={readOnly}
            invalid={(data.allowed_roles ?? []).length === 0}
            onChange={(roles) => set({ allowed_roles: roles })}
          />
          {(data.allowed_roles ?? []).length === 0 ? (
            <div className="wfe-field-error">At least one role is required.</div>
          ) : null}
        </div>

        <div className="wfe-field">
          <label className="wfe-label" htmlFor={`${uid}-guard`}>
            Guard expression (CEL)
          </label>
          <GuardExpressionInput
            id={`${uid}-guard`}
            value={data.guard_expression ?? ''}
            validator={celValidator}
            disabled={readOnly}
            onChange={(expr) => set({ guard_expression: expr === '' ? undefined : expr })}
          />
        </div>

        <fieldset className="wfe-fieldset">
          <legend>Approval</legend>
          <label className="wfe-check">
            <input
              type="checkbox"
              checked={ac.required}
              disabled={readOnly}
              onChange={(e) => toggleRequired(e.target.checked)}
            />
            Requires approval (maker-checker)
          </label>
          {ac.required ? (
            <>
              <label className="wfe-field" htmlFor={`${uid}-strategy`}>
                <span className="wfe-label">Strategy</span>
                <select
                  id={`${uid}-strategy`}
                  className="wfe-input"
                  value={strategy}
                  disabled={readOnly}
                  onChange={(e) => {
                    const s = e.target.value as ApprovalStrategy | '';
                    setApproval({
                      strategy: s === '' ? undefined : s,
                      min_approvals: s === 'QUORUM' ? (ac.min_approvals ?? 2) : undefined,
                      eligible_count: s === 'ALL' ? (ac.eligible_count ?? 1) : undefined,
                    });
                  }}
                >
                  <option value="">ANY_ONE (default)</option>
                  <option value="ANY_ONE">ANY_ONE: first approval wins</option>
                  <option value="QUORUM">QUORUM: N approvals</option>
                  <option value="ALL">ALL: every eligible approver</option>
                </select>
              </label>
              {strategy === 'QUORUM' ? (
                <label className="wfe-field" htmlFor={`${uid}-min`}>
                  <span className="wfe-label">Minimum approvals</span>
                  <input
                    id={`${uid}-min`}
                    type="number"
                    min={1}
                    className={`wfe-input wfe-input--narrow${(ac.min_approvals ?? 0) >= 1 ? '' : ' is-invalid'}`}
                    value={ac.min_approvals ?? ''}
                    disabled={readOnly}
                    onChange={(e) => setApproval({ min_approvals: parseCount(e.target.value) })}
                  />
                </label>
              ) : null}
              {strategy === 'ALL' ? (
                <label className="wfe-field" htmlFor={`${uid}-eligible`}>
                  <span className="wfe-label">Eligible approvers (count)</span>
                  <input
                    id={`${uid}-eligible`}
                    type="number"
                    min={1}
                    className={`wfe-input wfe-input--narrow${(ac.eligible_count ?? 0) >= 1 ? '' : ' is-invalid'}`}
                    value={ac.eligible_count ?? ''}
                    disabled={readOnly}
                    onChange={(e) => setApproval({ eligible_count: parseCount(e.target.value) })}
                  />
                </label>
              ) : null}
              <label className="wfe-field" htmlFor={`${uid}-reject`}>
                <span className="wfe-label">On reject, move to</span>
                <select
                  id={`${uid}-reject`}
                  className="wfe-input"
                  value={ac.reject_state ?? ''}
                  disabled={readOnly}
                  onChange={(e) => setApproval({ reject_state: e.target.value === '' ? undefined : e.target.value })}
                >
                  <option value="">(stay in current state)</option>
                  {states.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.label || s.id}
                    </option>
                  ))}
                  {ac.reject_state && !states.some((s) => s.id === ac.reject_state) ? (
                    <option value={ac.reject_state}>{ac.reject_state} (unknown)</option>
                  ) : null}
                </select>
              </label>
            </>
          ) : null}
          <label className="wfe-check">
            <input
              type="checkbox"
              checked={Boolean(ac.prevent_self_approval)}
              disabled={readOnly}
              onChange={(e) => setApproval({ prevent_self_approval: e.target.checked ? true : undefined })}
            />
            Prevent self-approval (creator cannot act)
          </label>
        </fieldset>

        <fieldset className="wfe-fieldset">
          <legend>Post actions</legend>
          <PostActionsEditor
            value={data.post_actions ?? []}
            disabled={readOnly}
            onChange={(actions) => set({ post_actions: actions.length > 0 ? actions : undefined })}
          />
        </fieldset>
      </div>
      {readOnly ? null : (
        <footer className="wfe-drawer__footer">
          <button type="button" className="wfe-btn wfe-btn--danger" onClick={() => onDelete(edge.id)}>
            Delete transition
          </button>
        </footer>
      )}
    </section>
  );
}
