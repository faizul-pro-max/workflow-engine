import { useState } from 'react';
import type { DefinitionIssue } from '../types/workflow';
import type { IssueTarget } from '../serializer/graphChecks';

export interface PanelIssue extends DefinitionIssue {
  source: 'client' | 'server';
  target?: IssueTarget;
}

export interface IssuesPanelProps {
  issues: PanelIssue[];
  serverState: 'none' | 'fresh' | 'stale' | 'unavailable';
  onSelect: (target: IssueTarget) => void;
}

export function IssuesPanel({ issues, serverState, onSelect }: IssuesPanelProps) {
  const [open, setOpen] = useState(true);
  const errors = issues.filter((i) => i.severity === 'error').length;
  const warnings = issues.length - errors;

  let serverNote: string;
  switch (serverState) {
    case 'fresh':
      serverNote = 'Server validation up to date';
      break;
    case 'stale':
      serverNote = 'Server results may be out of date: validate again';
      break;
    case 'unavailable':
      serverNote = 'Server validation unavailable: showing client-side checks only';
      break;
    default:
      serverNote = 'Client-side checks (click Validate for full server validation incl. CEL)';
  }

  return (
    <section className={`wfe-issues${open ? ' is-open' : ''}`} aria-label="Issues" data-testid="issues-panel">
      <button type="button" className="wfe-issues__header" onClick={() => setOpen((o) => !o)} aria-expanded={open}>
        <span className="wfe-issues__caret">{open ? '▾' : '▸'}</span>
        <strong>Issues</strong>
        <span className={`wfe-count ${errors > 0 ? 'is-error' : 'is-ok'}`}>{errors} errors</span>
        <span className={`wfe-count ${warnings > 0 ? 'is-warning' : 'is-ok'}`}>{warnings} warnings</span>
        <span className={`wfe-issues__note wfe-issues__note--${serverState}`}>{serverNote}</span>
      </button>
      {open ? (
        issues.length === 0 ? (
          <div className="wfe-issues__empty">No issues found.</div>
        ) : (
          <ul className="wfe-issues__list">
            {issues.map((iss, idx) => (
              <li key={`${iss.source}-${idx}`}>
                <button
                  type="button"
                  className={`wfe-issue is-${iss.severity}`}
                  disabled={!iss.target}
                  onClick={() => iss.target && onSelect(iss.target)}
                  title={iss.target ? 'Select element' : undefined}
                >
                  <span className={`wfe-issue__sev is-${iss.severity}`}>{iss.severity}</span>
                  <code className="wfe-issue__code">{iss.code}</code>
                  <span className="wfe-issue__msg">{iss.message}</span>
                  <code className="wfe-issue__path">{iss.path}</code>
                  <span className="wfe-issue__src">{iss.source}</span>
                </button>
              </li>
            ))}
          </ul>
        )
      ) : null}
    </section>
  );
}
