import { useEffect, useState } from 'react';
import { ID_PATTERN } from '../serializer/graphChecks';

export interface IdFieldProps {
  id?: string;
  value: string;
  taken: Set<string>;
  disabled?: boolean;
  onCommit: (next: string) => void;
}

/** Id input that only commits on blur/Enter, and only when the new id is valid and unique. */
export function IdField({ id, value, taken, disabled, onCommit }: IdFieldProps) {
  const [draft, setDraft] = useState(value);
  useEffect(() => setDraft(value), [value]);

  const trimmed = draft.trim();
  let error: string | null = null;
  if (trimmed !== value) {
    if (!ID_PATTERN.test(trimmed)) error = 'Use 1-128 characters: letters, digits, _ . -';
    else if (taken.has(trimmed)) error = `"${trimmed}" is already used`;
  }

  const commit = () => {
    if (trimmed === value) return;
    if (error) {
      setDraft(value);
      return;
    }
    onCommit(trimmed);
  };

  return (
    <>
      <input
        id={id}
        className={`wfe-input wfe-input--mono${error ? ' is-invalid' : ''}`}
        value={draft}
        disabled={disabled}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === 'Enter') commit();
          if (e.key === 'Escape') setDraft(value);
        }}
      />
      {error ? <div className="wfe-field-error">{error}</div> : null}
    </>
  );
}
