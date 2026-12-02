import { useEffect, useState } from 'react';
import type { PostActionSpec } from '../types/workflow';
import { POST_ACTION_TYPES } from '../serializer/graphChecks';

export interface PostActionsEditorProps {
  value: PostActionSpec[];
  onChange: (actions: PostActionSpec[]) => void;
  disabled?: boolean;
}

function ConfigField({
  value,
  onChange,
  disabled,
}: {
  value: Record<string, unknown> | undefined;
  onChange: (cfg: Record<string, unknown> | undefined) => void;
  disabled?: boolean;
}) {
  const serialized = value ? JSON.stringify(value, null, 2) : '';
  const [text, setText] = useState(serialized);
  const [error, setError] = useState<string | null>(null);

  // Re-sync when the value changes from outside (e.g. another row removed).
  useEffect(() => {
    setText(serialized);
    setError(null);
  }, [serialized]);

  const commit = () => {
    const t = text.trim();
    if (t === '') {
      setError(null);
      onChange(undefined);
      return;
    }
    try {
      const parsed: unknown = JSON.parse(t);
      if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
        setError('config must be a JSON object');
        return;
      }
      setError(null);
      onChange(parsed as Record<string, unknown>);
    } catch (e) {
      setError(e instanceof Error ? e.message : 'invalid JSON');
    }
  };

  return (
    <>
      <textarea
        className={`wfe-input wfe-input--mono${error ? ' is-invalid' : ''}`}
        rows={2}
        value={text}
        disabled={disabled}
        placeholder='config (JSON object), e.g. {"channel": "ops"}'
        onChange={(e) => setText(e.target.value)}
        onBlur={commit}
        aria-label="Post action config"
      />
      {error ? <div className="wfe-field-error">{error}</div> : null}
    </>
  );
}

/** Editor for transition post_actions: type, target (logical event type) and JSON config. */
export function PostActionsEditor({ value, onChange, disabled }: PostActionsEditorProps) {
  const update = (i: number, patch: Partial<PostActionSpec>) => {
    onChange(
      value.map((a, j) => {
        if (j !== i) return a;
        const next: PostActionSpec = { ...a, ...patch };
        for (const k of Object.keys(patch) as (keyof PostActionSpec)[]) {
          if (next[k] === undefined || next[k] === '') delete next[k];
        }
        return next;
      }),
    );
  };

  return (
    <div className="wfe-post-actions">
      {value.length === 0 ? <div className="wfe-muted">No post actions. The lifecycle event is always emitted.</div> : null}
      {value.map((action, i) => {
        const known = (POST_ACTION_TYPES as readonly string[]).includes(action.type);
        return (
          <div className="wfe-post-action" key={i}>
            <div className="wfe-row">
              <select
                className="wfe-input wfe-input--narrow"
                value={action.type}
                disabled={disabled}
                onChange={(e) => update(i, { type: e.target.value })}
                aria-label="Post action type"
              >
                {POST_ACTION_TYPES.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
                {known ? null : <option value={action.type}>{action.type} (unsupported)</option>}
              </select>
              <input
                className="wfe-input"
                value={action.target ?? ''}
                disabled={disabled}
                placeholder="workflow.transition.completed"
                onChange={(e) => update(i, { target: e.target.value })}
                aria-label="Post action target"
              />
              {disabled ? null : (
                <button
                  type="button"
                  className="wfe-btn wfe-btn--icon"
                  aria-label="Remove post action"
                  title="Remove"
                  onClick={() => onChange(value.filter((_, j) => j !== i))}
                >
                  ×
                </button>
              )}
            </div>
            <ConfigField value={action.config} disabled={disabled} onChange={(config) => update(i, { config })} />
          </div>
        );
      })}
      {disabled ? null : (
        <button
          type="button"
          className="wfe-btn wfe-btn--small"
          onClick={() => onChange([...value, { type: 'WEBHOOK', target: 'workflow.transition.completed' }])}
        >
          + Add post action
        </button>
      )}
    </div>
  );
}
