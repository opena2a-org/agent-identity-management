/**
 * A2AClient.verifyRequest sends the request the server reads.
 *
 * POST /api/v1/a2a/verify binds VerifyA2ARequestRequest: agentId, timestamp,
 * nonce, signature and requestHash. The client sent signature, publicKey,
 * timestamp, nonce, method, path and body, so the server looked up the zero
 * agent and answered 401 "agent not found" to every request. The request is
 * pinned in tests/fixtures/sdk_requests/a2a_verify_request.json, which the
 * backend's handler test POSTs to that route and the Java SDK's tests hold its
 * client to.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';
import { A2AClient } from './A2AClient';
import type { AIMClient } from '../client/AIMClient';

const SERVICE = join(
  __dirname, '..', '..', '..', '..', 'apps', 'backend', 'internal', 'application', 'a2a_service.go'
);
const FIXTURE = join(__dirname, '..', '..', 'tests', 'fixtures', 'sdk_requests', 'a2a_verify_request.json');

interface RequestFixture {
  method: string;
  path: string;
  body: { agentId: string; timestamp: number; nonce: string; signature: string; requestHash: string };
}

const readFixture = (): RequestFixture => JSON.parse(readFileSync(FIXTURE, 'utf8')) as RequestFixture;

describe('verifyRequest sends the request the server reads', () => {
  const mockFetch = vi.fn();
  let client: A2AClient;

  beforeEach(() => {
    mockFetch.mockReset();
    vi.stubGlobal('fetch', mockFetch);
    client = new A2AClient({
      config: { baseUrl: 'http://test.example.com' },
      getCredentials: vi.fn().mockReturnValue({ agentId: 'the-verifying-agent' }),
      getAccessToken: vi.fn().mockResolvedValue('test-access-token'),
    } as unknown as AIMClient);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const verify = ({ agentId, timestamp, nonce, signature, requestHash }: RequestFixture['body']) =>
    client.verifyRequest(agentId, timestamp, nonce, signature, requestHash);

  it('the server binds exactly the members the pinned request carries', () => {
    const declared = /type VerifyA2ARequestRequest struct \{([\s\S]*?)\n\}/.exec(readFileSync(SERVICE, 'utf8'));
    expect(declared, 'VerifyA2ARequestRequest is declared in a2a_service.go').not.toBeNull();
    const members = [...(declared?.[1] ?? '').matchAll(/`json:"(\w+)[,"]/g)].map((m) => m[1]);
    expect(members.sort()).toEqual(Object.keys(readFixture().body).sort());
  });

  it('the request is sent as the pinned request, and the verified agent is read', async () => {
    const fixture = readFixture();
    mockFetch.mockResolvedValueOnce({
      ok: true,
      json: () =>
        Promise.resolve({
          valid: true,
          agentId: fixture.body.agentId,
          agentName: 'billing-agent',
          trustScore: 0.8,
          capabilities: ['api:call'],
          attestationValid: false,
        }),
    } as Response);

    const result = await verify(fixture.body);

    expect(mockFetch).toHaveBeenCalledTimes(1);
    const [url, init] = mockFetch.mock.calls[0];
    expect(init?.method).toBe(fixture.method);
    expect(new URL(String(url)).pathname).toBe(fixture.path);
    expect(JSON.parse(init?.body as string)).toEqual(fixture.body);
    expect(result.valid).toBe(true);
    expect(result.agentId).toBe(fixture.body.agentId);
    expect(result.agentName).toBe('billing-agent');
  });

  it('a request the server refuses rejects', async () => {
    mockFetch.mockResolvedValueOnce({ ok: false, status: 401, statusText: 'Unauthorized' } as Response);

    await expect(verify(readFixture().body)).rejects.toThrow('401');
  });
});
