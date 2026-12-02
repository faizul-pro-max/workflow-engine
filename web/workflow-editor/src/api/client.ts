import type {
  ApiErrorBody,
  CelValidationResult,
  DefinitionIssue,
  WorkflowDefinition,
} from '../types/workflow';

export interface ApiClientOptions {
  /** Base URL of the workflow engine, e.g. "https://wf.example.com". Default '' (same origin). */
  baseUrl?: string;
  /** Optional bearer token sent as `Authorization: Bearer <token>`. */
  token?: string;
  /** Optional tenant sent as `X-Tenant-ID`. */
  tenantId?: string;
  /** Request timeout in milliseconds (default 10 000). */
  timeoutMs?: number;
  /** Injectable fetch (tests, custom transports). Defaults to globalThis.fetch. */
  fetchImpl?: typeof fetch;
}

/** The server answered with a structured (or at least HTTP) error. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details?: unknown[];
  constructor(status: number, code: string, message: string, details?: unknown[]) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

/**
 * The backend could not be reached or did not answer like the workflow engine
 * (network failure, timeout, gateway error, non-JSON body). Editors treat this
 * as "validation unavailable" and keep working offline.
 */
export class BackendUnavailableError extends Error {
  constructor(message = 'workflow engine is unreachable') {
    super(message);
    this.name = 'BackendUnavailableError';
  }
}

export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException
    ? err.name === 'AbortError'
    : typeof err === 'object' && err !== null && (err as { name?: string }).name === 'AbortError';
}

export interface DefinitionValidationResult {
  valid: boolean;
  issues: DefinitionIssue[];
}

export interface WorkflowApiClient {
  validateCel(expression: string, signal?: AbortSignal): Promise<CelValidationResult>;
  validateDefinition(def: WorkflowDefinition, signal?: AbortSignal): Promise<DefinitionValidationResult>;
  getWorkflow(workflowId: string, signal?: AbortSignal): Promise<WorkflowDefinition>;
  getWorkflowVersion(workflowId: string, version: number, signal?: AbortSignal): Promise<WorkflowDefinition>;
  createWorkflow(def: WorkflowDefinition): Promise<WorkflowDefinition>;
  publishVersion(def: WorkflowDefinition): Promise<WorkflowDefinition>;
  /** POST /v1/workflows/{id}/versions, falling back to POST /v1/workflows on 404 (first publish). */
  publish(def: WorkflowDefinition): Promise<WorkflowDefinition>;
}

const GATEWAY_STATUSES = new Set([502, 503, 504]);

export function createApiClient(options: ApiClientOptions = {}): WorkflowApiClient {
  const baseUrl = (options.baseUrl ?? '').replace(/\/+$/, '');
  const timeoutMs = options.timeoutMs ?? 10_000;

  async function request<T>(method: 'GET' | 'POST', path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    const doFetch = options.fetchImpl ?? globalThis.fetch;
    if (typeof doFetch !== 'function') throw new BackendUnavailableError('fetch is not available');

    const headers: Record<string, string> = { Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (options.token) headers.Authorization = `Bearer ${options.token}`;
    if (options.tenantId) headers['X-Tenant-ID'] = options.tenantId;

    // Combine the caller's signal with a timeout.
    const ctrl = new AbortController();
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      ctrl.abort();
    }, timeoutMs);
    const onAbort = () => ctrl.abort();
    if (signal) {
      if (signal.aborted) ctrl.abort();
      else signal.addEventListener('abort', onAbort, { once: true });
    }

    let res: Response;
    try {
      res = await doFetch(`${baseUrl}${path}`, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: ctrl.signal,
      });
    } catch (err) {
      if (timedOut) throw new BackendUnavailableError('request to the workflow engine timed out');
      if (isAbortError(err)) throw err;
      throw new BackendUnavailableError();
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener('abort', onAbort);
    }

    const text = await res.text();
    let parsed: unknown;
    try {
      parsed = text === '' ? undefined : JSON.parse(text);
    } catch {
      parsed = undefined;
    }

    if (res.ok) {
      if (parsed === undefined) throw new BackendUnavailableError('unexpected non-JSON response from the workflow engine');
      return parsed as T;
    }
    const errBody = (parsed as ApiErrorBody | undefined)?.error;
    if (!errBody || typeof errBody.code !== 'string') {
      // Not the engine's error envelope: proxy/gateway error or something that is not our API.
      if (GATEWAY_STATUSES.has(res.status) || parsed === undefined) {
        throw new BackendUnavailableError(`workflow engine unavailable (HTTP ${res.status})`);
      }
      throw new ApiError(res.status, 'HTTP_ERROR', `HTTP ${res.status}`);
    }
    throw new ApiError(res.status, errBody.code, errBody.message, errBody.details);
  }

  const enc = encodeURIComponent;

  const client: WorkflowApiClient = {
    validateCel: (expression, signal) =>
      request<CelValidationResult>('POST', '/v1/cel/validate', { expression }, signal).then((r) => ({
        valid: Boolean(r.valid),
        issues: Array.isArray(r.issues) ? r.issues : [],
      })),
    validateDefinition: (def, signal) =>
      request<DefinitionValidationResult>('POST', '/v1/workflows/validate', def, signal).then((r) => ({
        valid: Boolean(r.valid),
        issues: Array.isArray(r.issues) ? r.issues : [],
      })),
    getWorkflow: (id, signal) => request('GET', `/v1/workflows/${enc(id)}`, undefined, signal),
    getWorkflowVersion: (id, version, signal) =>
      request('GET', `/v1/workflows/${enc(id)}/versions/${version}`, undefined, signal),
    createWorkflow: (def) => request('POST', '/v1/workflows', def),
    publishVersion: (def) => request('POST', `/v1/workflows/${enc(def.workflow_id)}/versions`, def),
    async publish(def) {
      try {
        return await client.publishVersion(def);
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) return client.createWorkflow(def);
        throw err;
      }
    },
  };
  return client;
}

/** Converts INVALID_DEFINITION error details into definition issues (best effort). */
export function issuesFromApiError(err: unknown): DefinitionIssue[] {
  if (!(err instanceof ApiError) || !Array.isArray(err.details)) return [];
  return err.details
    .filter((d): d is Record<string, unknown> => typeof d === 'object' && d !== null)
    .map((d) => ({
      path: typeof d.path === 'string' ? d.path : '',
      code: typeof d.code === 'string' ? d.code : err.code,
      message: typeof d.message === 'string' ? d.message : err.message,
      severity: d.severity === 'warning' ? 'warning' : 'error',
    }));
}

export function describeError(err: unknown): string {
  if (err instanceof ApiError) return `${err.code}: ${err.message}`;
  if (err instanceof Error) return err.message;
  return String(err);
}
