import { describe, expect, it, vi } from 'vitest';
import customs from '../fixtures/customs_clearance.json';
import type { WorkflowDefinition } from '../types/workflow';
import { ApiError, BackendUnavailableError, createApiClient, issuesFromApiError } from './client';

const def = customs as WorkflowDefinition;
const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

describe('api client', () => {
  it('sends base URL, bearer token and tenant header', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(json({ valid: true, issues: [] }));
    const client = createApiClient({ baseUrl: 'http://wf.local/', token: 'secret', tenantId: 'acme', fetchImpl });
    await expect(client.validateCel('true')).resolves.toEqual({ valid: true, issues: [] });
    const [url, init] = fetchImpl.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('http://wf.local/v1/cel/validate');
    expect(init.method).toBe('POST');
    expect(init.headers).toMatchObject({
      Authorization: 'Bearer secret',
      'X-Tenant-ID': 'acme',
      'Content-Type': 'application/json',
    });
    expect(JSON.parse(String(init.body))).toEqual({ expression: 'true' });
  });

  it('omits auth headers when not configured', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(json(def));
    await createApiClient({ fetchImpl }).getWorkflow('wf a');
    const [url, init] = fetchImpl.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/v1/workflows/wf%20a');
    expect(init.headers).not.toHaveProperty('Authorization');
    expect(init.headers).not.toHaveProperty('X-Tenant-ID');
  });

  it('maps the error envelope to ApiError', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(
      json(
        {
          error: {
            code: 'INVALID_DEFINITION',
            message: 'invalid workflow definition',
            details: [{ path: 'states', code: 'NO_FINAL_STATE', message: 'no final', severity: 'error' }],
          },
        },
        400,
      ),
    );
    const err = await createApiClient({ fetchImpl })
      .createWorkflow(def)
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 400, code: 'INVALID_DEFINITION' });
    expect(issuesFromApiError(err)).toEqual([
      { path: 'states', code: 'NO_FINAL_STATE', message: 'no final', severity: 'error' },
    ]);
  });

  it.each([
    ['network failure', () => Promise.reject(new TypeError('Failed to fetch'))],
    ['gateway error', () => Promise.resolve(new Response('Bad Gateway', { status: 502 }))],
    ['non-JSON 200', () => Promise.resolve(new Response('<html></html>', { status: 200 }))],
    ['non-JSON 404 (no API behind the proxy)', () => Promise.resolve(new Response('Not Found', { status: 404 }))],
  ])('treats %s as backend unavailable', async (_name, impl) => {
    const client = createApiClient({ fetchImpl: vi.fn(impl) as unknown as typeof fetch });
    await expect(client.validateDefinition(def)).rejects.toBeInstanceOf(BackendUnavailableError);
  });

  it('publish posts a new version and falls back to create on 404', async () => {
    const fetchImpl = vi
      .fn()
      .mockResolvedValueOnce(json({ error: { code: 'NOT_FOUND', message: 'not found' } }, 404))
      .mockResolvedValueOnce(json({ ...def, version: 1 }, 201));
    const stored = await createApiClient({ fetchImpl }).publish(def);
    expect(stored.version).toBe(1);
    expect(fetchImpl.mock.calls.map((c) => c[0])).toEqual([
      '/v1/workflows/wf_customs_clearance/versions',
      '/v1/workflows',
    ]);
  });

  it('publish does not fall back on other errors', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(json({ error: { code: 'UNAUTHORIZED', message: 'nope' } }, 401));
    await expect(createApiClient({ fetchImpl }).publish(def)).rejects.toMatchObject({ code: 'UNAUTHORIZED' });
    expect(fetchImpl).toHaveBeenCalledTimes(1);
  });
});
