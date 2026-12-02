import { useId, useState, type ClipboardEvent, type KeyboardEvent } from 'react';

export interface RolesInputProps {
  value: string[];
  onChange: (roles: string[]) => void;
  suggestions?: string[];
  disabled?: boolean;
  id?: string;
  invalid?: boolean;
}

function addRoles(current: string[], raw: string): string[] {
  const next = [...current];
  for (const part of raw.split(/[,\s]+/)) {
    const role = part.trim();
    if (role && !next.includes(role)) next.push(role);
  }
  return next;
}

/** Tag input for allowed_roles: Enter, comma, Tab or blur commits; Backspace on empty removes the last tag. */
export function RolesInput({ value, onChange, suggestions = [], disabled, id, invalid }: RolesInputProps) {
  const [draft, setDraft] = useState('');
  const listId = useId();

  const commit = () => {
    if (!draft.trim()) return;
    onChange(addRoles(value, draft));
    setDraft('');
  };

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' || e.key === ',' || (e.key === 'Tab' && draft.trim())) {
      e.preventDefault();
      commit();
    } else if (e.key === 'Backspace' && draft === '' && value.length > 0) {
      onChange(value.slice(0, -1));
    }
  };

  const onPaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const text = e.clipboardData.getData('text');
    if (/[,\s]/.test(text)) {
      e.preventDefault();
      onChange(addRoles(value, draft + text));
      setDraft('');
    }
  };

  const remaining = suggestions.filter((s) => !value.includes(s));

  return (
    <div className={`wfe-tags${disabled ? ' is-disabled' : ''}${invalid ? ' is-invalid' : ''}`}>
      {value.map((role) => (
        <span className="wfe-tag" key={role}>
          {role}
          {disabled ? null : (
            <button
              type="button"
              className="wfe-tag__remove"
              aria-label={`Remove role ${role}`}
              onClick={() => onChange(value.filter((r) => r !== role))}
            >
              ×
            </button>
          )}
        </span>
      ))}
      {disabled ? null : (
        <input
          id={id}
          className="wfe-tags__input"
          value={draft}
          list={remaining.length > 0 ? listId : undefined}
          placeholder={value.length === 0 ? 'Add role and press Enter' : ''}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={onKeyDown}
          onPaste={onPaste}
          onBlur={commit}
          aria-label="Add allowed role"
        />
      )}
      {remaining.length > 0 ? (
        <datalist id={listId}>
          {remaining.map((s) => (
            <option key={s} value={s} />
          ))}
        </datalist>
      ) : null}
    </div>
  );
}
