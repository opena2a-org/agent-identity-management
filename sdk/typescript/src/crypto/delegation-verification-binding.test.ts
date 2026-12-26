/**
 * What a delegation verifier may trust: the key, the signed bytes and the
 * values it reads.
 *
 * 1. The key. A delegation carries the public key its signature is checked
 *    against. That key proves nothing unless it is the key of the DID named as
 *    `delegator`, so every verifier that reads the key from the delegation
 *    refuses one whose key is not the delegator's.
 * 2. The signed bytes. They are built from the known fields of a delegation,
 *    each under one signed name. A key outside those fields, or a second key
 *    that maps to a signed name (`expires_at` beside `expiresAt`), is refused
 *    instead of entering the bytes.
 * 3. The values. The window, the parent's expiry and the link to the parent
 *    are read from what went into the signed bytes, once.
 *
 * D1 and D2 below were made by createDelegation() before the signed payload
 * was built from a fixed list of fields. Their bytes and signatures are written
 * out so that a change to the payload that would stop a delegation already
 * issued from verifying fails here.
 */
import { describe, it, expect } from 'vitest';
import * as ed from '@noble/ed25519';
import { generateKeyPair, type KeyPair } from './ed25519';
import {
  canonicalJSONDeep,
  createDelegation,
  delegationSignablePayload,
  publicKeyToDidKey,
  toBase64url,
  verifyDelegation,
  verifyDelegationChain,
  verifyDelegationSignature,
  verifyDelegatorIdentity,
  type Delegation,
} from './delegation';

// Inside the window of D1 and D2.
const NOW = '2026-03-01T00:00:00.000Z';
// After both have expired.
const AFTER_EXPIRY = '2030-01-01T00:00:00.000Z';
// Before either was created.
const BEFORE_CREATION = '2025-06-01T00:00:00.000Z';

const seed = (byte: number): Uint8Array => new Uint8Array(32).fill(byte);

async function keyPairOf(byte: number): Promise<KeyPair> {
  return { privateKey: seed(byte), publicKey: await ed.getPublicKeyAsync(seed(byte)) };
}

const ROOT_DID = 'did:key:z6Mkon3Necd6NkkyfoGoHxid2znGc59LU3K7mubaRcFbLfLX';
const AGENT_DID = 'did:key:z6Mko9hTggMwjSTEaJaPUfE6tqcy2xvU6BnNq3e3o8qVBiyH';
const LEAF_DID = 'did:key:z6MkvRXNYcE7MMduynWTgeKbDaT1iijDSC8pZqXZc8rHPrf2';

/** Root (seed 0x01) to agent (seed 0x02), no parentDelegation. */
const D1: Delegation = {
  delegator: ROOT_DID,
  delegate: AGENT_DID,
  scopes: ['search', 'memory.read'],
  createdAt: '2026-01-01T00:00:00.000Z',
  expiresAt: '2026-12-31T00:00:00.000Z',
  signature: 'RmnPVyT3PMAJfbQM9PyAWZARk97uyT7s0B9zZg2hAb6MscjYsjNiL0_0cNkPHMoH505a05_A3pvNOQw7yQ5VAA',
  publicKey: 'iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w',
};

/** Agent (seed 0x02) to leaf (seed 0x03), with parentDelegation. */
const D2: Delegation = {
  delegator: AGENT_DID,
  delegate: LEAF_DID,
  scopes: ['search'],
  createdAt: '2026-01-02T00:00:00.000Z',
  expiresAt: '2026-12-31T00:00:00.000Z',
  parentDelegation: 'del-root',
  signature: 'OUeswR0kI2KVOprLQ4GiZx-Oo-_DbHYzwqI7g6N6LLL9JymHY2dy4LZcM9YwPa3gHznsxQ6lXtn-AtCWGvNGDw',
  publicKey: 'gTl3Dqh9F19Wo1Rmw0x-zMuNipG07jeiXfYPW4_Js5Q',
};

const D1_BYTES =
  '{"created_at":"2026-01-01T00:00:00.000Z","delegate":"did:key:z6Mko9hTggMwjSTEaJaPUfE6tqcy2xvU6BnNq3e3o8qVBiyH","delegator":"did:key:z6Mkon3Necd6NkkyfoGoHxid2znGc59LU3K7mubaRcFbLfLX","expires_at":"2026-12-31T00:00:00.000Z","scopes":["search","memory.read"]}';
const D2_BYTES =
  '{"created_at":"2026-01-02T00:00:00.000Z","delegate":"did:key:z6MkvRXNYcE7MMduynWTgeKbDaT1iijDSC8pZqXZc8rHPrf2","delegator":"did:key:z6Mko9hTggMwjSTEaJaPUfE6tqcy2xvU6BnNq3e3o8qVBiyH","expires_at":"2026-12-31T00:00:00.000Z","parent_delegation":"del-root","scopes":["search"]}';

const text = (bytes: Uint8Array): string => new TextDecoder().decode(bytes);

/** A copy of `delegation` with more keys, typed as the verifiers take it. */
function withKeys(delegation: Delegation, keys: Record<string, unknown>): Delegation {
  return { ...structuredClone(delegation), ...keys } as Delegation;
}

/**
 * A delegation over exactly `signed`, the snake_case object that is signed,
 * with the signature of `signer` and `fields` as the object's own fields.
 * Built here, not with delegationSignablePayload(), so that it can sign bytes
 * that function refuses to produce.
 */
async function signedOver(
  signed: Record<string, unknown>,
  fields: Record<string, unknown>,
  signer: KeyPair,
): Promise<Delegation> {
  const bytes = new TextEncoder().encode(canonicalJSONDeep(signed));
  const signature = await ed.signAsync(bytes, signer.privateKey.slice(0, 32));
  return { ...fields, signature: toBase64url(signature), publicKey: toBase64url(signer.publicKey) } as unknown as Delegation;
}

/** A delegation that names `delegator` and is signed with `signer`'s key. */
async function forgedFor(delegator: string, signer: KeyPair): Promise<Delegation> {
  const fields = {
    delegator,
    delegate: publicKeyToDidKey(signer.publicKey),
    scopes: ['admin'],
    createdAt: '2026-01-01T00:00:00.000Z',
    expiresAt: '2026-12-31T00:00:00.000Z',
  };
  const signed = {
    delegator,
    delegate: fields.delegate,
    scopes: fields.scopes,
    created_at: fields.createdAt,
    expires_at: fields.expiresAt,
  };
  return signedOver(signed, fields, signer);
}

describe('A delegation verifies only under the key of its delegator', () => {
  it('verifyDelegation refuses a delegation signed with a fresh key that names another DID as delegator, verifies a genuine one, and refuses a tampered scope and an expired one', async () => {
    const fresh = await generateKeyPair();
    const forged = await forgedFor(ROOT_DID, fresh);
    // The signature is good for the key the object carries: only the missing
    // tie between that key and the delegator can refuse it.
    expect(await ed.verifyAsync(
      Buffer.from(forged.signature, 'base64url'),
      new TextEncoder().encode(canonicalJSONDeep({
        delegator: forged.delegator,
        delegate: forged.delegate,
        scopes: forged.scopes,
        created_at: forged.createdAt,
        expires_at: forged.expiresAt,
      })),
      fresh.publicKey,
    )).toBe(true);
    expect(verifyDelegatorIdentity(forged)).toBe(false);
    expect(await verifyDelegation(forged, { verifyAt: NOW })).toBe(false);

    // A genuine one still verifies, fixed and freshly made.
    expect(await verifyDelegation(D1, { verifyAt: NOW })).toBe(true);
    const made = await createDelegation({
      delegatorKeyPair: await generateKeyPair(),
      delegatePublicKey: fresh.publicKey,
      scopes: ['search'],
    });
    expect(await verifyDelegation(made)).toBe(true);

    // A tampered scope and an expired one are refused.
    expect(await verifyDelegation(withKeys(D1, { scopes: ['search', 'memory.read', 'admin'] }), { verifyAt: NOW })).toBe(false);
    expect(await verifyDelegation(D1, { verifyAt: AFTER_EXPIRY })).toBe(false);
  });

  it('verifyDelegationSignature refuses a delegation signed with a fresh key that names another DID as delegator, and accepts a genuine one after its expiry', async () => {
    const forged = await forgedFor(ROOT_DID, await generateKeyPair());
    expect(await verifyDelegationSignature(forged)).toBe(false);

    // Still no clock: D1 expired at the end of 2026 and its signature holds.
    expect(await verifyDelegationSignature(D1)).toBe(true);
    expect(await verifyDelegationSignature(D2)).toBe(true);
  });
});

describe('The signed payload is built from the known fields of a delegation', () => {
  it('fixes the bytes and the signatures of a delegation with and without parentDelegation and with the trust fields, and throws for an extra key instead of signing it', async () => {
    expect(text(delegationSignablePayload(D1))).toBe(D1_BYTES);
    expect(text(delegationSignablePayload(D2))).toBe(D2_BYTES);
    // trustAttenuation and minDelegatedTrust are the other optional fields of
    // the type. They are known and outside the signature: the bytes are the same.
    expect(text(delegationSignablePayload(withKeys(D2, { trustAttenuation: 0.5, minDelegatedTrust: 0.6 })))).toBe(D2_BYTES);
    // Neither signature nor publicKey has to be there, as when createDelegation() signs.
    const { signature: _signature, publicKey: _publicKey, ...unsigned } = D2;
    expect(text(delegationSignablePayload(unsigned))).toBe(D2_BYTES);
    // A field set to undefined is left out, as it was.
    expect(text(delegationSignablePayload(withKeys(D1, { parentDelegation: undefined })))).toBe(D1_BYTES);

    // The signatures createDelegation() made over those bytes still verify,
    // alone and as a chain, and it signs the same bytes for the same fields now.
    expect(await verifyDelegationSignature(D1)).toBe(true);
    expect(await verifyDelegationSignature(D2)).toBe(true);
    expect(await verifyDelegation(D1, { verifyAt: NOW })).toBe(true);
    expect(await verifyDelegation(D2, { verifyAt: NOW })).toBe(true);
    expect((await verifyDelegationChain([D1, D2], { verifyAt: NOW })).valid).toBe(true);
    const again = await createDelegation({
      delegatorKeyPair: await keyPairOf(2),
      delegatePublicKey: (await keyPairOf(3)).publicKey,
      scopes: ['search'],
      createdAt: D2.createdAt,
      expiresAt: D2.expiresAt,
      parentDelegation: 'del-root',
    });
    expect(again).toEqual(D2);

    // No other key can add to those bytes.
    expect(() => delegationSignablePayload(withKeys(D1, { note: 'x' }))).toThrow(/"note"/);
    expect(() => delegationSignablePayload(withKeys(D2, { parentDelegationId: 'del-root' }))).toThrow(/"parentDelegationId"/);
  });

  it('delegationSignablePayload throws for a key outside the known fields', () => {
    for (const key of ['note', 'expires_at', 'created_at', 'parent_delegation', 'Delegator', 'scope', 'public_key']) {
      const { expiresAt: _expiresAt, ...withoutExpiry } = D1;
      // Alone as well: a snake_case name is not a field of a delegation.
      expect(() => delegationSignablePayload({ ...withoutExpiry, [key]: 'x' } as unknown as Delegation), key).toThrow(`"${key}"`);
    }
    expect(() => delegationSignablePayload(null as unknown as Delegation)).toThrow();
    expect(() => delegationSignablePayload([] as unknown as Delegation)).toThrow();
  });

  it('delegationSignablePayload throws for two keys that map to one signed name', () => {
    const pairs: Array<[Delegation, string, string]> = [
      [D1, 'expiresAt', 'expires_at'],
      [D1, 'createdAt', 'created_at'],
      [D2, 'parentDelegation', 'parent_delegation'],
    ];
    for (const [delegation, field, signedName] of pairs) {
      const twice = withKeys(delegation, { [signedName]: (delegation as unknown as Record<string, unknown>)[field] });
      expect(() => delegationSignablePayload(twice), signedName).toThrow(
        `"${field}" and "${signedName}" both map to the signed name "${signedName}"`,
      );
      // In either order of the two keys.
      const { [field as keyof Delegation]: value, ...rest } = structuredClone(delegation);
      const reversed = { [signedName]: value, ...rest, [field]: value } as unknown as Delegation;
      expect(() => delegationSignablePayload(reversed), `${signedName} first`).toThrow(
        `"${field}" and "${signedName}" both map to the signed name "${signedName}"`,
      );
    }
  });

  it('every verifier refuses a delegation whose signature covers a key outside the known fields', async () => {
    const root = await keyPairOf(1);
    const fields = {
      delegator: ROOT_DID,
      delegate: AGENT_DID,
      scopes: ['search'],
      createdAt: '2026-01-01T00:00:00.000Z',
      expiresAt: '2026-12-31T00:00:00.000Z',
      note: 'x',
    };
    // Signed by the delegator, over bytes that hold the extra key.
    const signed = {
      delegator: fields.delegator,
      delegate: fields.delegate,
      scopes: fields.scopes,
      created_at: fields.createdAt,
      expires_at: fields.expiresAt,
      note: 'x',
    };
    const carrying = await signedOver(signed, fields, root);

    expect(await verifyDelegationSignature(carrying)).toBe(false);
    expect(await verifyDelegation(carrying, { verifyAt: NOW })).toBe(false);
    expect(verifyDelegatorIdentity(carrying)).toBe(false);
    const result = await verifyDelegationChain([carrying], { verifyAt: NOW });
    expect(result.valid).toBe(false);
    expect(result.results).toHaveLength(1);
    expect(result.results[0]).toMatchObject({ signatureValid: false, identityValid: false, scopeValid: false, temporalValid: false });
    expect(result.results[0].error).toContain('"note"');
  });
});

describe('The values a verifier checks are the ones that were signed', () => {
  // Each case moves a camelCase field of a signed delegation and leaves the
  // signed value under the snake_case name, where the signed bytes took it from.
  const moved: Array<{
    signedName: string;
    make: () => Delegation;
    parent?: Delegation;
    verifyAt: string;
    why: string;
  }> = [
    {
      signedName: 'expires_at',
      make: () => withKeys(D1, { expiresAt: '2036-01-01T00:00:00.000Z', expires_at: D1.expiresAt }),
      verifyAt: AFTER_EXPIRY,
      why: 'the signed expiry has passed',
    },
    {
      signedName: 'created_at',
      make: () => withKeys(D1, { createdAt: '2020-01-01T00:00:00.000Z', created_at: D1.createdAt }),
      verifyAt: BEFORE_CREATION,
      why: 'the signed start has not come',
    },
    {
      signedName: 'parent_delegation',
      make: () => withKeys(D2, { parentDelegation: 'del-other', parent_delegation: D2.parentDelegation }),
      parent: D1,
      verifyAt: NOW,
      why: 'the signed parent is another one',
    },
  ];

  for (const { signedName, make, parent, verifyAt, why } of moved) {
    it(`verifyDelegation, verifyDelegationSignature and verifyDelegationChain refuse an object with a moved field and the old value under ${signedName} (${why})`, async () => {
      expect(await verifyDelegation(make(), { verifyAt })).toBe(false);
      expect(await verifyDelegationSignature(make())).toBe(false);
      const chain = parent ? [parent, make()] : [make()];
      const result = await verifyDelegationChain(chain, { verifyAt });
      expect(result.valid).toBe(false);
      const last = result.results[result.results.length - 1];
      expect(last.signatureValid).toBe(false);
      expect(last.error).toContain(`"${signedName}"`);
    });
  }

  it('verifyDelegationChain refuses a chain of two objects that each move expiresAt and keep the old value under expires_at', async () => {
    const later = '2036-01-01T00:00:00.000Z';
    const chain = [
      withKeys(D1, { expiresAt: later, expires_at: D1.expiresAt }),
      withKeys(D2, { expiresAt: later, expires_at: D2.expiresAt }),
    ];
    const result = await verifyDelegationChain(chain, { verifyAt: AFTER_EXPIRY });
    expect(result.valid).toBe(false);
    expect(result.results).toHaveLength(2);
    for (const hop of result.results) {
      expect(hop).toMatchObject({ signatureValid: false, identityValid: false, scopeValid: false, temporalValid: false });
    }
  });

  it('verifyDelegationChain does not let a child outlive its parent by moving the parent\'s expiresAt', async () => {
    const agent = await keyPairOf(2);
    // Signed by the agent to run until 2036, ten years past the parent D1.
    const child = await createDelegation({
      delegatorKeyPair: agent,
      delegatePublicKey: (await keyPairOf(3)).publicKey,
      scopes: ['search'],
      createdAt: '2026-01-02T00:00:00.000Z',
      expiresAt: '2036-01-01T00:00:00.000Z',
      parentDelegation: 'del-root',
    });
    const parent = withKeys(D1, { expiresAt: '2036-01-01T00:00:00.000Z', expires_at: D1.expiresAt });
    const result = await verifyDelegationChain([parent, child], { verifyAt: AFTER_EXPIRY });
    expect(result.valid).toBe(false);
    expect(result.results[1].error).toBeDefined();
  });

  it('each field is read once: an expiresAt that answers later the second time it is read does not move the window', async () => {
    const answers = [D1.expiresAt, '2036-01-01T00:00:00.000Z'];
    let reads = 0;
    const shifting = (): Delegation => {
      reads = 0;
      const { expiresAt: _expiresAt, ...rest } = structuredClone(D1);
      // Defined last, so the fields are in the order createDelegation() gives them
      // apart from this one, which the sorted payload does not depend on.
      return Object.defineProperty({ ...rest }, 'expiresAt', {
        enumerable: true,
        get: () => answers[Math.min(reads++, 1)],
      }) as Delegation;
    };
    expect(await verifyDelegation(shifting(), { verifyAt: AFTER_EXPIRY })).toBe(false);
    expect((await verifyDelegationChain([shifting()], { verifyAt: AFTER_EXPIRY })).valid).toBe(false);
    // Inside the signed window it verifies: the first answer is the signed one.
    expect(await verifyDelegation(shifting(), { verifyAt: NOW })).toBe(true);
  });
});
