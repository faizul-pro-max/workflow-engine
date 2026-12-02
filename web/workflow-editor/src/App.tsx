import { useCallback, useMemo, useState } from 'react';
import { WorkflowEditor } from './components/WorkflowEditor';
import { ApiError, createApiClient, describeError } from './api/client';
import type { DefinitionIssue, WorkflowDefinition } from './types/workflow';
import customs from './fixtures/customs_clearance.json';

const fixture = customs as WorkflowDefinition;

/**
 * Demo host page. It shows how a SaaS admin screen embeds <WorkflowEditor/>:
 * it owns the definition, loads it from the engine and publishes new versions.
 * In dev, Vite proxies /v1 to http://localhost:8080.
 */
export function App() {
  const [apiBaseUrl, setApiBaseUrl] = useState('');
  const [token, setToken] = useState('');
  const [tenant, setTenant] = useState('');
  const [workflowId, setWorkflowId] = useState(fixture.workflow_id);
  const [definition, setDefinition] = useState<WorkflowDefinition>(fixture);
  const [issues, setIssues] = useState<DefinitionIssue[]>([]);
  const [message, setMessage] = useState<{ kind: 'ok' | 'error' | 'info'; text: string } | null>(null);
  const [dirty, setDirty] = useState(false);

  const client = useMemo(
    () => createApiClient({ baseUrl: apiBaseUrl, token: token || undefined, tenantId: tenant || undefined }),
    [apiBaseUrl, token, tenant],
  );

  const load = useCallback(async () => {
    setMessage({ kind: 'info', text: `Loading ${workflowId}…` });
    try {
      const def = await client.getWorkflow(workflowId.trim());
      setDefinition(def);
      setDirty(false);
      setMessage({ kind: 'ok', text: `Loaded ${def.workflow_id} v${def.version}` });
    } catch (err) {
      setMessage({ kind: 'error', text: `Load failed: ${describeError(err)}` });
    }
  }, [client, workflowId]);

  // Publish: new version, or create the workflow when it does not exist yet (404).
  const publish = useCallback(
    async (def: WorkflowDefinition) => {
      let stored: WorkflowDefinition;
      try {
        stored = await client.publishVersion(def);
      } catch (err) {
        if (!(err instanceof ApiError && err.status === 404)) throw err;
        stored = await client.createWorkflow(def);
      }
      setDefinition(stored);
      setDirty(false);
      setMessage({ kind: 'ok', text: `Published ${stored.workflow_id} version ${stored.version}` });
    },
    [client],
  );

  const errors = issues.filter((i) => i.severity === 'error').length;

  return (
    <div className="app">
      <header className="app__header">
        <div className="app__brand">
          <span className="app__logo" aria-hidden="true" />
          <div>
            <h1>Workflow Designer</h1>
            <p>Visual Workflow &amp; Approval Engine</p>
          </div>
        </div>
        <form
          className="app__controls"
          onSubmit={(e) => {
            e.preventDefault();
            void load();
          }}
        >
          <label>
            Workflow ID
            <input value={workflowId} onChange={(e) => setWorkflowId(e.target.value)} />
          </label>
          <button type="submit">Load from server</button>
          <button
            type="button"
            onClick={() => {
              setDefinition({ ...fixture });
              setDirty(false);
              setMessage({ kind: 'info', text: 'Loaded bundled customs clearance example' });
            }}
          >
            Load example
          </button>
          <details className="app__settings">
            <summary>API settings</summary>
            <label>
              Base URL
              <input value={apiBaseUrl} placeholder="(same origin / dev proxy)" onChange={(e) => setApiBaseUrl(e.target.value)} />
            </label>
            <label>
              Bearer token
              <input value={token} type="password" onChange={(e) => setToken(e.target.value)} />
            </label>
            <label>
              Tenant ID
              <input value={tenant} onChange={(e) => setTenant(e.target.value)} />
            </label>
          </details>
        </form>
      </header>
      <div className="app__statusbar">
        {message ? <span className={`app__msg app__msg--${message.kind}`}>{message.text}</span> : <span />}
        <span className="app__meta">
          {dirty ? 'Unsaved changes' : 'No local changes'} · {errors} client error(s)
        </span>
      </div>
      <main className="app__editor">
        <WorkflowEditor
          definition={definition}
          apiBaseUrl={apiBaseUrl}
          apiToken={token || undefined}
          tenantId={tenant || undefined}
          height="100%"
          onChange={(_def, iss) => {
            setIssues(iss);
            setDirty(true);
          }}
          onPublish={publish}
        />
      </main>
    </div>
  );
}
