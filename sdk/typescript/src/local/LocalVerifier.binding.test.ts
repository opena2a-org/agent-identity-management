/**
 * What a valid credential is held to beyond its own signatures: the agent it was
 * issued to, the ML-DSA-65 signature its issuer is known to make, and keys that
 * each belong to one of several trusted issuers. Every credential here is signed
 * for real and goes through the shared verifier.
 */
import { describe, it, expect } from 'vitest';
import * as crypto from 'node:crypto';
import { canonicalPayload, canonicalPayloadV11 } from '@opena2a/atx-verify';
import type { Atx } from '@opena2a/atx-verify';
import { LocalVerifier, type LocalVerificationConfig } from './LocalVerifier';
import { ConfigurationError } from '../exceptions';
import { generateMLDSAKeyPair, signMLDSA } from '../crypto/pqc';

const ISSUER_A = 'did:opena2a:issuer-A';
const ISSUER_B = 'did:opena2a:issuer-B';
const now = () => new Date('2026-06-15T00:00:00Z');

function genKey(): { privateKey: crypto.KeyObject; rawHex: string } {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const spki = publicKey.export({ type: 'spki', format: 'der' }) as Buffer;
  return { privateKey, rawHex: spki.subarray(spki.length - 32).toString('hex') };
}

async function issue(
  ed: crypto.KeyObject,
  overrides: Partial<Atx> = {},
  mldsaSecretKey?: Uint8Array,
): Promise<Atx> {
  const atx: Atx = {
    atcVersion: '1.1',
    agentId: 'agent-123',
    agentDid: 'did:opena2a:agent-123',
    version: '1.0.0',
    contentHash: 'sha256:abc123',
    issuerDid: ISSUER_A,
    trustLevel: 3,
    trustScore: 87.5,
    issuedAt: '2026-06-01T00:00:00Z',
    expiresAt: '2026-06-30T00:00:00Z',
    capabilities: ['file:read'],
    signatures: [],
    ...overrides,
  };
  const payload = atx.atcVersion === '1.1' ? canonicalPayloadV11(atx) : canonicalPayload(atx);
  const signatures = [
    { algorithm: 'Ed25519', keyId: 'k1', value: crypto.sign(null, payload, ed).toString('base64') },
  ];
  if (mldsaSecretKey) {
    const value = Buffer.from(await signMLDSA('ML-DSA-65', mldsaSecretKey, payload)).toString('base64');
    signatures.push({ algorithm: 'ML-DSA-65', keyId: 'k1-pqc', value });
  }
  return { ...atx, signatures };
}

function withoutMldsa(atx: Atx): Atx {
  return { ...atx, signatures: atx.signatures.filter((s) => s.algorithm !== 'ML-DSA-65') };
}

describe('LocalVerifier.authorize holds a credential to the expected subject', () => {
  async function setup() {
    const { privateKey, rawHex } = genKey();
    const verifier = new LocalVerifier({
      trustedIssuers: [ISSUER_A],
      publicKeys: [{ algorithm: 'Ed25519', publicKeyHex: rawHex }],
      now,
    });
    return { atx: await issue(privateKey), verifier };
  }

  it('refuses a credential whose agentId is not expectedAgentId, from an object and from raw text', async () => {
    const { atx, verifier } = await setup();

    for (const credential of [atx, JSON.stringify(atx)]) {
      const refused = await verifier.authorize(credential, { action: 'file:read', expectedAgentId: 'agent-456' });
      expect(refused.actionAllowed).toBe(false);
      expect(refused.verified).toBe(false);
      expect(refused.capabilities).toEqual([]);
      expect(refused.denialReason).toBe(
        'credential was issued to agent "agent-123", not to the expected agent "agent-456"',
      );
      const own = await verifier.authorize(credential, { action: 'file:read', expectedAgentId: 'agent-123' });
      expect(own.actionAllowed).toBe(true);
    }
  });

  it('refuses a credential whose agentDid is not expectedAgentDid, also when its agentId matches', async () => {
    const { atx, verifier } = await setup();
    const expected = { action: 'file:read', expectedAgentId: 'agent-123' };

    const refused = await verifier.authorize(atx, { ...expected, expectedAgentDid: 'did:opena2a:agent-456' });
    expect(refused.actionAllowed).toBe(false);
    expect(refused.verified).toBe(false);
    expect(refused.denialReason).toContain('did:opena2a:agent-456');

    const own = await verifier.authorize(atx, { ...expected, expectedAgentDid: 'did:opena2a:agent-123' });
    expect(own.actionAllowed).toBe(true);
  });

  it('compares an empty or null expected value instead of reading it as unset', async () => {
    const { atx, verifier } = await setup();
    for (const value of ['', null] as string[]) {
      const byId = await verifier.authorize(atx, { action: 'file:read', expectedAgentId: value });
      const byDid = await verifier.authorize(atx, { action: 'file:read', expectedAgentDid: value });
      expect([byId.actionAllowed, byDid.actionAllowed]).toEqual([false, false]);
    }
  });
});

describe('LocalVerifier requireMldsa', () => {
  it.each(['1.0', '1.1'])(
    'refuses a v%s hybrid credential whose ML-DSA-65 entry was removed, by default',
    async (atcVersion) => {
      const ed = genKey();
      const pq = await generateMLDSAKeyPair('ML-DSA-65');
      const hybrid = await issue(ed.privateKey, { atcVersion }, pq.privateKey);
      const config: LocalVerificationConfig = {
        trustedIssuers: [ISSUER_A],
        publicKeys: [
          { algorithm: 'Ed25519', publicKeyHex: ed.rawHex },
          { algorithm: 'ML-DSA-65', publicKeyHex: Buffer.from(pq.publicKey).toString('hex') },
        ],
        now,
      };
      const verifier = new LocalVerifier(config);

      const stripped = await verifier.verifyCredential(withoutMldsa(hybrid));
      expect(stripped.valid).toBe(false);
      expect(stripped.rejectCategory).toBe('SIGNATURE_INVALID');
      expect(stripped.reason).toContain('carries no ML-DSA-65 signature and one is required');

      expect((await verifier.verifyCredential(hybrid)).valid).toBe(true);
      // The explicit opt-out is the only way back to Ed25519 alone.
      const optedOut = new LocalVerifier({ ...config, requireMldsa: false });
      expect((await optedOut.verifyCredential(withoutMldsa(hybrid))).valid).toBe(true);
    },
  );

  it('requires it of the issuer that has an ML-DSA-65 anchor and not of one that has none', async () => {
    const edA = genKey();
    const edB = genKey();
    const pqA = await generateMLDSAKeyPair('ML-DSA-65');
    const verifier = new LocalVerifier({
      trustedIssuers: [ISSUER_A, ISSUER_B],
      publicKeys: [
        { algorithm: 'Ed25519', publicKeyHex: edA.rawHex, keyId: `${ISSUER_A}#key-1` },
        { algorithm: 'ML-DSA-65', publicKeyHex: Buffer.from(pqA.publicKey).toString('hex'), keyId: `${ISSUER_A}#pqc` },
        { algorithm: 'Ed25519', publicKeyHex: edB.rawHex, keyId: `${ISSUER_B}#key-1` },
      ],
      now,
    });

    const fromA = await verifier.verifyCredential(await issue(edA.privateKey));
    const fromB = await verifier.verifyCredential(await issue(edB.privateKey, { issuerDid: ISSUER_B }));

    expect(fromA.valid).toBe(false);
    expect(fromB.valid).toBe(true);
  });

  it('true requires an ML-DSA-65 signature where no ML-DSA-65 anchor is configured', async () => {
    const ed = genKey();
    const verifier = new LocalVerifier({
      trustedIssuers: [ISSUER_A],
      publicKeys: [{ algorithm: 'Ed25519', publicKeyHex: ed.rawHex }],
      requireMldsa: true,
      now,
    });
    const result = await verifier.verifyCredential(await issue(ed.privateKey));
    expect(result.valid).toBe(false);
    expect(result.rejectCategory).toBe('SIGNATURE_INVALID');
  });

  it('refuses a requireMldsa that is not a boolean at construction', () => {
    const requireMldsa = 'false' as unknown as boolean;
    expect(() => new LocalVerifier({ trustedIssuers: [ISSUER_A], publicKeys: [], requireMldsa })).toThrow(
      ConfigurationError,
    );
  });
});

describe('LocalVerifier with more than one trusted issuer', () => {
  it.each([undefined, '', 'key-1', ISSUER_A, '#key-1'])(
    'refuses a key whose keyId (%s) names no controller at construction',
    (keyId) => {
      const publicKeys = [
        { algorithm: 'Ed25519', publicKeyHex: genKey().rawHex, keyId: `${ISSUER_A}#key-1` },
        { algorithm: 'Ed25519', publicKeyHex: genKey().rawHex, keyId },
      ];
      const construct = () => new LocalVerifier({ trustedIssuers: [ISSUER_A, ISSUER_B], publicKeys });
      expect(construct).toThrow(ConfigurationError);
      expect(construct).toThrow(/names no controller/);

      // One trusted issuer, listed once or twice, leaves no other to sign for.
      expect(() => new LocalVerifier({ trustedIssuers: [ISSUER_A], publicKeys })).not.toThrow();
      expect(() => new LocalVerifier({ trustedIssuers: [ISSUER_A, ISSUER_A], publicKeys })).not.toThrow();
      // With a controller on each key, two issuers are fine.
      publicKeys[1].keyId = `${ISSUER_B}#key-1`;
      expect(() => new LocalVerifier({ trustedIssuers: [ISSUER_A, ISSUER_B], publicKeys })).not.toThrow();
    },
  );
});
