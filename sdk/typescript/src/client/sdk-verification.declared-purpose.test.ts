/**
 * A verification can state what the action is for. The declared purpose is
 * the agent's own statement: it is sent beside the signed message, in the
 * members the server reads, and a verification without it has the body it
 * always had.
 */

import { describe, it, expect } from 'vitest';
import { signVerificationRequest } from './sdk-verification';

// RFC 8032 test 1.
const SEED = 'nWGxne/9WmC6hEr0kuwsxERJxWl7MmkZcDusAxyuf2A=';
const credentials = { agentId: '6f1c2a52-9a1e-4c39-9d0c-2b3f5f4c7a10', privateKey: SEED };
const TIMESTAMP = '2026-12-27T12:00:00.000Z';
const PLANTED = '<script>alert("p")</script> %s %n {0} ${jndi:x}';

describe('declared purpose of a verification', () => {
  it('is absent from a verification that does not state one', async () => {
    const body = await signVerificationRequest(credentials, { capability: 'db:read', resource: 'customers' }, TIMESTAMP);
    expect(Object.keys(body).sort()).toEqual(
      ['agentId', 'capability', 'context', 'publicKey', 'resource', 'signature', 'timestamp'].sort()
    );
  });

  it('is sent unchanged, beside the signed message', async () => {
    const without = await signVerificationRequest(credentials, { capability: 'db:read', resource: 'customers' }, TIMESTAMP);
    const stated = await signVerificationRequest(
      credentials,
      { capability: 'db:read', resource: 'customers', declaredPurpose: PLANTED, purposeRef: 'task-42' },
      TIMESTAMP
    );
    expect(stated.declaredPurpose).toBe(PLANTED);
    expect(stated.purposeRef).toBe('task-42');
    // Ed25519 is deterministic: the same signature means the same signed message.
    expect(stated.signature).toBe(without.signature);
    expect({ ...stated, declaredPurpose: undefined, purposeRef: undefined }).toEqual({
      ...without,
      declaredPurpose: undefined,
      purposeRef: undefined,
    });
    expect(stated.context).toEqual({});
  });
});
