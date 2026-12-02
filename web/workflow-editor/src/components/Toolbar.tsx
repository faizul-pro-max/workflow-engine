import { useRef, useState } from 'react';
import type { WorkflowDefinition } from '../types/workflow';
import { parseDefinitionJson } from '../serializer/serializer';

export interface ToolbarProps {
  title: string;
  readOnly?: boolean;
  validating?: boolean;
  publishing?: boolean;
  errorCount: number;
  warningCount: number;
  status?: { kind: 'info' | 'success' | 'error' | 'warning'; text: string } | null;
  onAddState: () => void;
  onAutoLayout: () => void;
  onImport: (def: WorkflowDefinition) => void;
  onExport: () => void;
  onValidate: () => void;
  onPublish: () => void;
}

export function Toolbar(props: ToolbarProps) {
  const { readOnly, validating, publishing, errorCount, warningCount, status } = props;
  const fileRef = useRef<HTMLInputElement>(null);
  const [pasteOpen, setPasteOpen] = useState(false);
  const [pasteText, setPasteText] = useState('');
  const [importError, setImportError] = useState<string | null>(null);

  const importText = (text: string): boolean => {
    try {
      props.onImport(parseDefinitionJson(text));
      setImportError(null);
      return true;
    } catch (e) {
      setImportError(e instanceof Error ? e.message : String(e));
      return false;
    }
  };

  return (
    <div className="wfe-toolbar" role="toolbar" aria-label="Workflow editor toolbar">
      <div className="wfe-toolbar__title" title={props.title}>
        {props.title}
      </div>
      <div className="wfe-toolbar__group">
        {readOnly ? null : (
          <button type="button" className="wfe-btn" onClick={props.onAddState}>
            + Add state
          </button>
        )}
        {readOnly ? null : (
          <button type="button" className="wfe-btn" onClick={props.onAutoLayout}>
            Auto-layout
          </button>
        )}
      </div>
      <div className="wfe-toolbar__group">
        {readOnly ? null : (
          <>
            <button type="button" className="wfe-btn" onClick={() => fileRef.current?.click()}>
              Import file
            </button>
            <button
              type="button"
              className="wfe-btn"
              onClick={() => {
                setImportError(null);
                setPasteOpen(true);
              }}
            >
              Paste JSON
            </button>
            <input
              ref={fileRef}
              type="file"
              accept="application/json,.json"
              hidden
              data-testid="import-file"
              onChange={async (e) => {
                const file = e.target.files?.[0];
                e.target.value = '';
                if (file) importText(await file.text());
              }}
            />
          </>
        )}
        <button type="button" className="wfe-btn" onClick={props.onExport}>
          Export JSON
        </button>
      </div>
      <div className="wfe-toolbar__spacer" />
      <div className="wfe-toolbar__counts" aria-live="polite">
        <span className={`wfe-count ${errorCount > 0 ? 'is-error' : 'is-ok'}`}>{errorCount} errors</span>
        <span className={`wfe-count ${warningCount > 0 ? 'is-warning' : 'is-ok'}`}>{warningCount} warnings</span>
      </div>
      {status ? (
        <div className={`wfe-status wfe-status--${status.kind}`} role="status" data-testid="editor-status">
          {status.text}
        </div>
      ) : null}
      <div className="wfe-toolbar__group">
        <button type="button" className="wfe-btn" onClick={props.onValidate} disabled={validating}>
          {validating ? 'Validating…' : 'Validate'}
        </button>
        {readOnly ? null : (
          <button type="button" className="wfe-btn wfe-btn--primary" onClick={props.onPublish} disabled={publishing}>
            {publishing ? 'Publishing…' : 'Publish'}
          </button>
        )}
      </div>
      {importError && !pasteOpen ? (
        <div className="wfe-toolbar__error" role="alert">
          Import failed: {importError}
          <button type="button" className="wfe-btn wfe-btn--icon" onClick={() => setImportError(null)} aria-label="Dismiss">
            ×
          </button>
        </div>
      ) : null}
      {pasteOpen ? (
        <div className="wfe-modal" role="dialog" aria-label="Import workflow JSON">
          <div className="wfe-modal__panel">
            <h3>Import workflow JSON</h3>
            <p className="wfe-muted">Paste a WorkflowDefinition. This replaces the current graph.</p>
            <textarea
              className="wfe-input wfe-input--mono"
              rows={16}
              value={pasteText}
              onChange={(e) => setPasteText(e.target.value)}
              aria-label="Workflow JSON"
            />
            {importError ? <div className="wfe-field-error">{importError}</div> : null}
            <div className="wfe-modal__actions">
              <button type="button" className="wfe-btn" onClick={() => setPasteOpen(false)}>
                Cancel
              </button>
              <button
                type="button"
                className="wfe-btn wfe-btn--primary"
                onClick={() => {
                  if (importText(pasteText)) {
                    setPasteOpen(false);
                    setPasteText('');
                  }
                }}
              >
                Import
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
