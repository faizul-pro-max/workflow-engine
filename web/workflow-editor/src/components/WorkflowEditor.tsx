import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react';
import {
  Background,
  BackgroundVariant,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
  useEdgesState,
  useNodesState,
  useReactFlow,
  type Connection,
  type EdgeTypes,
  type IsValidConnection,
  type NodeTypes,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import './editor.css';

import type { DefinitionIssue, StateNodeData, TransitionEdgeData, WorkflowDefinition } from '../types/workflow';
import {
  autoLayoutNodes,
  compact,
  createTransitionEdge,
  definitionToGraph,
  graphToDefinition,
  renameInBase,
  renameState,
  stateToNode,
  uniqueId,
  type DefinitionBase,
  type StateFlowNode,
  type TransitionFlowEdge,
} from '../serializer/serializer';
import { checkDefinition, issueTarget, type IssueTarget } from '../serializer/graphChecks';
import {
  ApiError,
  BackendUnavailableError,
  createApiClient,
  describeError,
  issuesFromApiError,
} from '../api/client';
import type { CelValidator } from '../hooks/useCelValidation';
import { StateNode } from './StateNode';
import { TransitionEdge } from './TransitionEdge';
import { StateDrawer } from './StateDrawer';
import { TransitionDrawer } from './TransitionDrawer';
import { WorkflowPanel } from './WorkflowPanel';
import { Toolbar, type ToolbarProps } from './Toolbar';
import { IssuesPanel, type PanelIssue } from './IssuesPanel';

export interface WorkflowEditorProps {
  /** Definition to edit. When the host passes a different definition, the graph is reloaded. */
  definition?: WorkflowDefinition;
  /** Called after every committed change (not during drags) with the definition and client-side issues. */
  onChange?: (def: WorkflowDefinition, issues: DefinitionIssue[]) => void;
  /**
   * Called by the Publish button after client (and, if reachable, server) validation passes.
   * When omitted, the editor publishes itself via the REST API (new version, or create on 404).
   */
  onPublish?: (def: WorkflowDefinition) => Promise<void> | void;
  /** Base URL of the workflow engine REST API. Default '' (same origin). */
  apiBaseUrl?: string;
  /** Optional bearer token for the REST API. */
  apiToken?: string;
  /** Optional X-Tenant-ID header for the REST API. */
  tenantId?: string;
  /** Custom CEL validator; defaults to POST {apiBaseUrl}/v1/cel/validate. */
  celValidator?: CelValidator;
  readOnly?: boolean;
  height?: number | string;
  className?: string;
}

const nodeTypes: NodeTypes = { state: StateNode };
const edgeTypes: EdgeTypes = { transition: TransitionEdge };

export const STARTER_DEFINITION: WorkflowDefinition = {
  workflow_id: 'new_workflow',
  name: 'New Workflow',
  version: 0,
  initial_state: 'draft',
  states: [
    { id: 'draft', label: 'Draft', type: 'INITIAL', category: 'TODO' },
    { id: 'done', label: 'Done', type: 'FINAL', category: 'DONE' },
  ],
  transitions: [],
};

type Status = ToolbarProps['status'];
interface ServerResult {
  issues: PanelIssue[];
  forJson: string;
}

function serialize(nodes: StateFlowNode[], edges: TransitionFlowEdge[], base: DefinitionBase): string {
  return JSON.stringify(graphToDefinition(nodes, edges, base));
}

function withTargets(issues: DefinitionIssue[], def: WorkflowDefinition, source: PanelIssue['source']): PanelIssue[] {
  return issues.map((i) => ({ ...i, source, target: issueTarget(i, def) }));
}

function EditorInner(props: WorkflowEditorProps) {
  const { definition, onChange, onPublish, apiBaseUrl = '', apiToken, tenantId, readOnly = false } = props;
  const rf = useReactFlow<StateFlowNode, TransitionFlowEdge>();

  const initial = useMemo(() => definitionToGraph(definition ?? STARTER_DEFINITION), []); // first render only; later prop changes go through load()
  const [nodes, setNodes, onNodesChange] = useNodesState<StateFlowNode>(initial.nodes);
  const [edges, setEdges, onEdgesChange] = useEdgesState<TransitionFlowEdge>(initial.edges);
  const [base, setBase] = useState<DefinitionBase>(initial.base);
  const [server, setServer] = useState<ServerResult | null>(null);
  const [serverUnavailable, setServerUnavailable] = useState(false);
  const [status, setStatus] = useState<Status>(null);
  const [validating, setValidating] = useState(false);
  const [publishing, setPublishing] = useState(false);

  // The definition object last received from the host, and the JSON last emitted via onChange.
  const prevDefinitionRef = useRef(definition);
  const lastEmittedRef = useRef<string>(serialize(initial.nodes, initial.edges, initial.base));
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  const wrapperRef = useRef<HTMLDivElement>(null);

  const client = useMemo(
    () => createApiClient({ baseUrl: apiBaseUrl, token: apiToken, tenantId }),
    [apiBaseUrl, apiToken, tenantId],
  );
  const defaultCelValidator = useCallback<CelValidator>((expr, signal) => client.validateCel(expr, signal), [client]);
  const celValidator = props.celValidator ?? defaultCelValidator;

  const load = useCallback(
    (def: WorkflowDefinition) => {
      const g = definitionToGraph(def);
      setNodes(g.nodes);
      setEdges(g.edges);
      setBase(g.base);
      setServer(null);
      setServerUnavailable(false);
      lastEmittedRef.current = serialize(g.nodes, g.edges, g.base);
      requestAnimationFrame(() => void rf.fitView({ padding: 0.2, duration: 200 }));
    },
    [rf, setNodes, setEdges],
  );

  // Reload when the host passes a new definition object, unless it merely echoes what we emitted.
  useEffect(() => {
    if (definition === prevDefinitionRef.current) return;
    prevDefinitionRef.current = definition;
    if (!definition || JSON.stringify(definition) === lastEmittedRef.current) return;
    load(definition);
  }, [definition, load]);

  const currentDef = useMemo(() => graphToDefinition(nodes, edges, base), [nodes, edges, base]);
  const defJson = useMemo(() => JSON.stringify(currentDef), [currentDef]);
  const clientIssues = useMemo(() => checkDefinition(currentDef), [currentDef]);
  const dragging = nodes.some((n) => n.dragging);

  // Emit onChange for committed changes only (skip intermediate drag frames).
  useEffect(() => {
    if (dragging || defJson === lastEmittedRef.current) return;
    lastEmittedRef.current = defJson;
    onChangeRef.current?.(currentDef, clientIssues);
  }, [defJson, dragging, currentDef, clientIssues]);

  const serverFresh = server !== null && server.forJson === defJson;
  const panelIssues = useMemo<PanelIssue[]>(() => {
    const client = withTargets(clientIssues, currentDef, 'client');
    if (!serverFresh || !server) return client;
    const seen = new Set(server.issues.map((i) => `${i.path}|${i.code}`));
    return [...server.issues, ...client.filter((i) => !seen.has(`${i.path}|${i.code}`))];
  }, [clientIssues, currentDef, server, serverFresh]);
  const errorCount = panelIssues.filter((i) => i.severity === 'error').length;
  const warningCount = panelIssues.length - errorCount;
  const serverState = serverUnavailable ? 'unavailable' : server ? (serverFresh ? 'fresh' : 'stale') : 'none';

  // ----- selection -------------------------------------------------------------------------
  const selectedNodes = nodes.filter((n) => n.selected);
  const selectedEdges = edges.filter((e) => e.selected);
  const selectedNode = selectedNodes.length === 1 && selectedEdges.length === 0 ? selectedNodes[0] : undefined;
  const selectedEdge = selectedEdges.length === 1 && selectedNodes.length === 0 ? selectedEdges[0] : undefined;

  const select = useCallback(
    (target: IssueTarget | null, focus = false) => {
      setNodes((ns) =>
        ns.map((n) => {
          const sel = target?.kind === 'node' && n.id === target.id;
          return Boolean(n.selected) === sel ? n : { ...n, selected: sel };
        }),
      );
      setEdges((es) =>
        es.map((e) => {
          const sel = target?.kind === 'edge' && e.id === target.id;
          return Boolean(e.selected) === sel ? e : { ...e, selected: sel };
        }),
      );
      if (focus && target) {
        let ids: string[] = [target.id];
        if (target.kind === 'edge') {
          const e = rf.getEdge(target.id);
          ids = e ? [e.source, e.target] : [];
        }
        if (ids.length > 0) void rf.fitView({ nodes: ids.map((id) => ({ id })), duration: 300, maxZoom: 1.2, padding: 0.4 });
      }
    },
    [rf, setNodes, setEdges],
  );

  // Clicking an edge label (rendered in HTML, outside the SVG edge) selects the edge.
  const onWrapperClick = useCallback(
    (e: ReactMouseEvent<HTMLDivElement>) => {
      const el = (e.target as HTMLElement).closest?.('[data-edge-id]');
      const id = el?.getAttribute('data-edge-id');
      if (id) select({ kind: 'edge', id });
    },
    [select],
  );

  // ----- graph mutations -------------------------------------------------------------------
  const isValidConnection = useCallback<IsValidConnection<TransitionFlowEdge>>(
    (c) => rf.getNode(c.source)?.data.type !== 'FINAL',
    [rf],
  );

  const onConnect = useCallback(
    (c: Connection) => {
      if (readOnly) return;
      const source = rf.getNode(c.source);
      const target = rf.getNode(c.target);
      if (!source || !target) return;
      const edge = createTransitionEdge(source, target, rf.getEdges().map((e) => e.id));
      setNodes((ns) => ns.map((n) => (n.selected ? { ...n, selected: false } : n)));
      setEdges((es) => [...es.map((e) => (e.selected ? { ...e, selected: false } : e)), { ...edge, selected: true }]);
    },
    [readOnly, rf, setNodes, setEdges],
  );

  const addState = useCallback(() => {
    const rect = wrapperRef.current?.querySelector('.react-flow')?.getBoundingClientRect();
    const center = rect
      ? rf.screenToFlowPosition({ x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 })
      : { x: 0, y: 0 };
    const id = uniqueId('new_state', nodes.map((n) => n.id));
    const first = nodes.length === 0;
    const node = stateToNode(
      { id, label: 'New State', type: first ? 'INITIAL' : 'INTERMEDIATE' },
      { x: Math.round(center.x - 90 + (nodes.length % 5) * 12), y: Math.round(center.y - 35 + (nodes.length % 5) * 12) },
    );
    setNodes((ns) => [...ns.map((n) => (n.selected ? { ...n, selected: false } : n)), { ...node, selected: true }]);
    setEdges((es) => es.map((e) => (e.selected ? { ...e, selected: false } : e)));
    if (first) setBase((b) => ({ ...b, initial_state: id }));
  }, [nodes, rf, setNodes, setEdges]);

  const autoLayout = useCallback(() => {
    setNodes((ns) => autoLayoutNodes(ns, edges, base.initial_state));
    requestAnimationFrame(() => void rf.fitView({ padding: 0.2, duration: 300 }));
  }, [edges, base.initial_state, rf, setNodes]);

  const updateState = useCallback(
    (id: string, patch: Partial<StateNodeData>) => {
      setNodes((ns) => ns.map((n) => (n.id === id ? { ...n, data: compact({ ...n.data, ...patch }) } : n)));
      if (patch.type === 'INITIAL' && !nodes.some((n) => n.id !== id && n.data.type === 'INITIAL')) {
        setBase((b) => ({ ...b, initial_state: id }));
      }
    },
    [nodes, setNodes],
  );

  const renameStateId = useCallback(
    (oldId: string, newId: string) => {
      const r = renameState(nodes, edges, oldId, newId);
      setNodes(r.nodes);
      setEdges(r.edges);
      setBase((b) => renameInBase(b, oldId, newId));
    },
    [nodes, edges, setNodes, setEdges],
  );

  const makeInitial = useCallback(
    (id: string) => {
      setNodes((ns) =>
        ns.map((n) => {
          if (n.id === id) return { ...n, data: { ...n.data, type: 'INITIAL' } };
          if (n.data.type === 'INITIAL') return { ...n, data: { ...n.data, type: 'INTERMEDIATE' } };
          return n;
        }),
      );
      setBase((b) => ({ ...b, initial_state: id }));
    },
    [setNodes],
  );

  const updateTransition = useCallback(
    (id: string, data: TransitionEdgeData) => setEdges((es) => es.map((e) => (e.id === id ? { ...e, data } : e))),
    [setEdges],
  );
  const renameTransition = useCallback(
    (oldId: string, newId: string) => setEdges((es) => es.map((e) => (e.id === oldId ? { ...e, id: newId } : e))),
    [setEdges],
  );
  const reconnect = useCallback(
    (id: string, from: string, to: string) =>
      setEdges((es) => es.map((e) => (e.id === id ? { ...e, source: from, target: to } : e))),
    [setEdges],
  );
  const deleteNode = useCallback((id: string) => void rf.deleteElements({ nodes: [{ id }] }), [rf]);
  const deleteEdge = useCallback((id: string) => void rf.deleteElements({ edges: [{ id }] }), [rf]);

  const importDefinition = useCallback(
    (def: WorkflowDefinition) => {
      load(def);
      setStatus({ kind: 'info', text: `Imported ${def.workflow_id || 'workflow'}` });
    },
    [load],
  );

  const exportDefinition = useCallback(() => {
    const json = JSON.stringify(currentDef, null, 2);
    if (typeof URL.createObjectURL !== 'function') return;
    const url = URL.createObjectURL(new Blob([json], { type: 'application/json' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = `${currentDef.workflow_id || 'workflow'}.json`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }, [currentDef]);

  // ----- server validation / publish -------------------------------------------------------
  const validateOnServer = useCallback(
    async (def: WorkflowDefinition, json: string): Promise<'valid' | 'invalid' | 'unavailable'> => {
      try {
        const res = await client.validateDefinition(def);
        setServer({ issues: withTargets(res.issues, def, 'server'), forJson: json });
        setServerUnavailable(false);
        return res.valid ? 'valid' : 'invalid';
      } catch (err) {
        setServerUnavailable(true);
        if (!(err instanceof BackendUnavailableError)) {
          setStatus({ kind: 'error', text: `Validation failed: ${describeError(err)}` });
        }
        return 'unavailable';
      }
    },
    [client],
  );

  const validate = useCallback(async () => {
    setValidating(true);
    const result = await validateOnServer(currentDef, defJson);
    setValidating(false);
    const clientErrors = clientIssues.filter((i) => i.severity === 'error').length;
    if (result === 'valid') setStatus({ kind: 'success', text: 'Definition is valid' });
    else if (result === 'invalid') setStatus({ kind: 'error', text: 'Server validation found errors' });
    else
      setStatus((s) =>
        s?.kind === 'error' && s.text.startsWith('Validation failed')
          ? s
          : {
              kind: 'warning',
              text: `Validation unavailable (backend unreachable). Client checks: ${clientErrors} error(s).`,
            },
      );
  }, [validateOnServer, currentDef, defJson, clientIssues]);

  const publish = useCallback(async () => {
    const def = currentDef;
    const clientErrors = clientIssues.filter((i) => i.severity === 'error').length;
    if (clientErrors > 0) {
      setStatus({ kind: 'error', text: `Cannot publish: fix ${clientErrors} error(s) first` });
      return;
    }
    setPublishing(true);
    try {
      const v = await validateOnServer(def, defJson);
      if (v === 'invalid') {
        setStatus({ kind: 'error', text: 'Cannot publish: server validation found errors' });
        return;
      }
      if (onPublish) {
        await onPublish(def);
        setStatus({ kind: 'success', text: v === 'unavailable' ? 'Published (server validation unavailable)' : 'Published' });
      } else {
        const stored = await client.publish(def);
        setBase((b) => compact({ ...b, version: stored.version, created_at: stored.created_at }));
        setStatus({ kind: 'success', text: `Published version ${stored.version}` });
      }
    } catch (err) {
      const details = issuesFromApiError(err);
      if (details.length > 0) setServer({ issues: withTargets(details, def, 'server'), forJson: defJson });
      const text =
        err instanceof BackendUnavailableError
          ? 'Publish failed: workflow engine unreachable'
          : `Publish failed: ${describeError(err)}`;
      setStatus({ kind: 'error', text });
      if (!(err instanceof ApiError) && !(err instanceof BackendUnavailableError)) console.error(err);
    } finally {
      setPublishing(false);
    }
  }, [currentDef, defJson, clientIssues, validateOnServer, onPublish, client]);

  // ----- derived props for drawers ---------------------------------------------------------
  const stateOptions = useMemo(
    () => nodes.map((n) => ({ id: n.id, label: n.data.label, type: String(n.data.type) })),
    [nodes],
  );
  const nodeIds = useMemo(() => new Set(nodes.map((n) => n.id)), [nodes]);
  const edgeIds = useMemo(() => new Set(edges.map((e) => e.id)), [edges]);
  const roleSuggestions = useMemo(
    () => [...new Set(edges.flatMap((e) => e.data?.allowed_roles ?? []))].sort(),
    [edges],
  );

  let sidebar;
  if (selectedNode) {
    sidebar = (
      <StateDrawer
        key={`n-${selectedNode.id}`}
        node={selectedNode}
        isInitial={base.initial_state === selectedNode.id}
        takenIds={nodeIds}
        readOnly={readOnly}
        onRename={renameStateId}
        onChange={updateState}
        onMakeInitial={makeInitial}
        onDelete={deleteNode}
        onClose={() => select(null)}
      />
    );
  } else if (selectedEdge) {
    sidebar = (
      <TransitionDrawer
        key={`e-${selectedEdge.id}`}
        edge={selectedEdge}
        states={stateOptions}
        takenIds={edgeIds}
        roleSuggestions={roleSuggestions}
        celValidator={celValidator}
        readOnly={readOnly}
        onRename={renameTransition}
        onChange={updateTransition}
        onReconnect={reconnect}
        onDelete={deleteEdge}
        onClose={() => select(null)}
      />
    );
  } else {
    sidebar = (
      <WorkflowPanel
        base={base}
        nodes={nodes}
        transitionCount={edges.length}
        readOnly={readOnly}
        onChange={(patch) => setBase((b) => compact({ ...b, ...patch }))}
      />
    );
  }

  const height = props.height ?? 640;
  return (
    <div
      ref={wrapperRef}
      className={`wfe-root${props.className ? ` ${props.className}` : ''}`}
      style={{ height: typeof height === 'number' ? `${height}px` : height }}
      data-testid="workflow-editor"
    >
      <Toolbar
        title={base.name || base.workflow_id || 'Untitled workflow'}
        readOnly={readOnly}
        validating={validating}
        publishing={publishing}
        errorCount={errorCount}
        warningCount={warningCount}
        status={status}
        onAddState={addState}
        onAutoLayout={autoLayout}
        onImport={importDefinition}
        onExport={exportDefinition}
        onValidate={() => void validate()}
        onPublish={() => void publish()}
      />
      <div className="wfe-main">
        <div className="wfe-canvas" onClick={onWrapperClick}>
          <ReactFlow<StateFlowNode, TransitionFlowEdge>
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            edgeTypes={edgeTypes}
            onNodesChange={onNodesChange}
            onEdgesChange={onEdgesChange}
            onConnect={onConnect}
            isValidConnection={isValidConnection}
            nodesDraggable={!readOnly}
            nodesConnectable={!readOnly}
            edgesReconnectable={false}
            deleteKeyCode={readOnly ? null : ['Backspace', 'Delete']}
            fitView
            fitViewOptions={{ padding: 0.2 }}
            minZoom={0.2}
            maxZoom={2}
          >
            <Background variant={BackgroundVariant.Dots} gap={18} size={1} />
            <Controls showInteractive={!readOnly} />
            <MiniMap pannable zoomable nodeClassName={(n) => `wfe-minimap-${String(n.data?.type ?? '').toLowerCase()}`} />
          </ReactFlow>
        </div>
        <aside className="wfe-sidebar">{sidebar}</aside>
      </div>
      <IssuesPanel issues={panelIssues} serverState={serverState} onSelect={(t) => select(t, true)} />
    </div>
  );
}

/** Embeddable visual workflow editor. */
export function WorkflowEditor(props: WorkflowEditorProps) {
  return (
    <ReactFlowProvider>
      <EditorInner {...props} />
    </ReactFlowProvider>
  );
}
