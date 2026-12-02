import { useCelValidation, type CelValidator } from '../hooks/useCelValidation';

export interface GuardExpressionInputProps {
  value: string;
  onChange: (expr: string) => void;
  validator?: CelValidator;
  disabled?: boolean;
  id?: string;
}

const STATUS_TEXT = {
  idle: 'No guard: transition is always allowed',
  checking: 'Checking…',
  valid: 'Valid CEL expression',
  invalid: 'Invalid expression',
  unavailable: 'Server validation unavailable',
} as const;

/** Monospace CEL editor with live, debounced server-side validation and an offline heuristic. */
export function GuardExpressionInput({ value, onChange, validator, disabled, id }: GuardExpressionInputProps) {
  const { status, issues, heuristic, reason } = useCelValidation(value, validator);
  const showHeuristic = heuristic.length > 0 && status !== 'invalid';

  return (
    <div className="wfe-guard">
      <textarea
        id={id}
        className={`wfe-input wfe-input--mono${status === 'invalid' ? ' is-invalid' : ''}`}
        value={value}
        rows={3}
        spellCheck={false}
        placeholder='e.g. doc.has_invoice == true && invoice.amount <= 100000'
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
      />
      <div className={`wfe-guard__status wfe-guard__status--${status}`} role="status" data-testid="cel-status">
        <span className="wfe-dot" aria-hidden="true" />
        {STATUS_TEXT[status]}
        {status === 'unavailable' && reason ? <span className="wfe-muted"> ({reason})</span> : null}
      </div>
      {status === 'invalid' && issues.length > 0 ? (
        <ul className="wfe-guard__issues">
          {issues.map((iss, i) => (
            <li key={i} className="wfe-guard__issue is-error">
              {iss.line ? <code>{`${iss.line}:${iss.column ?? 0}`}</code> : null} {iss.message}
            </li>
          ))}
        </ul>
      ) : null}
      {showHeuristic ? (
        <ul className="wfe-guard__issues">
          {heuristic.map((iss, i) => (
            <li key={i} className="wfe-guard__issue is-warning">
              {iss.line ? <code>{`${iss.line}:${iss.column ?? 0}`}</code> : null} {iss.message}
            </li>
          ))}
        </ul>
      ) : null}
      <div className="wfe-hint">
        Variables: <code>doc</code>, <code>invoice</code>, <code>actor</code> (<code>id</code>, <code>roles</code>),{' '}
        <code>ctx</code>. Must evaluate to bool.
      </div>
    </div>
  );
}
