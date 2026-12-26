/**
 * Test helper: sign capability manifests with a deterministic hybrid key.
 *
 * `fixtureSigner()` is the key the checked-in fixtures under
 * `test/fixtures/capability-manifests/` are signed with (Ed25519 private key
 * 32 bytes of 0x01, ML-DSA-65 keygen seed 32 bytes of 0x02; see
 * `src/arp/crypto/manifest-loader.test.ts`). Test key material only.
 */

import * as ed25519 from '@noble/ed25519';
import { ml_dsa65 } from '@noble/post-quantum/ml-dsa';
import yaml from 'js-yaml';

import {
  MANIFEST_SIGNATURE_ALGORITHM,
  MANIFEST_VERSION,
  canonicalizeManifestPayload,
} from '../../../src/arp/crypto/manifest-loader';
import type { EncodedHybridPublicKey } from '../../../src/arp/crypto/types';

/** The agent the checked-in fixtures are signed for. */
export const FIXTURE_AGENT_ID = 'fixture-agent';

export interface ManifestFields {
  agentId?: string;
  tier?: string;
  issuedAt?: string;
  /** `null` leaves expiresAt out of the manifest. */
  expiresAt?: string | null;
}

export interface TestSigner {
  /** The signer's public key, in the form a caller lists as trusted. */
  publicKey: EncodedHybridPublicKey;
  /** A signed manifest as YAML text, naming this signer's keys. */
  sign(fields?: ManifestFields): Promise<string>;
}

function toBase64(bytes: Uint8Array): string {
  return Buffer.from(bytes).toString('base64');
}

/** A signer whose keys come from the two fill bytes. */
export async function testSigner(edFill: number, mldsaFill: number): Promise<TestSigner> {
  const edPrivKey = new Uint8Array(32).fill(edFill);
  const edPubKey = await ed25519.getPublicKeyAsync(edPrivKey);
  const mldsaKeys = ml_dsa65.keygen(new Uint8Array(32).fill(mldsaFill));

  const publicKey: EncodedHybridPublicKey = {
    algorithm: MANIFEST_SIGNATURE_ALGORITHM,
    ed25519PublicKey: toBase64(edPubKey),
    mldsaPublicKey: toBase64(mldsaKeys.publicKey),
    mldsaVariant: 'ML-DSA-65',
  };

  async function sign(fields: ManifestFields = {}): Promise<string> {
    const expiresAt =
      fields.expiresAt === undefined ? '2099-01-01T00:00:00.000Z' : fields.expiresAt;
    const payload: Record<string, unknown> = {
      version: MANIFEST_VERSION,
      agentId: fields.agentId ?? FIXTURE_AGENT_ID,
      tier: fields.tier ?? 'execute',
      comply: {
        permitted_classes: ['code-generation', 'documentation'],
        prohibited_classes: ['credential-access'],
        on_violation: 'deny',
      },
      issuedAt: fields.issuedAt ?? '2026-04-13T00:00:00.000Z',
      ...(expiresAt === null ? {} : { expiresAt }),
      ed25519PublicKey: publicKey.ed25519PublicKey,
      mldsa65PublicKey: publicKey.mldsaPublicKey,
    };
    const canonical = canonicalizeManifestPayload(payload);
    const edSig = await ed25519.signAsync(canonical, edPrivKey);
    const mldsaSig = ml_dsa65.sign(mldsaKeys.secretKey, canonical);
    return yaml.dump(
      {
        ...payload,
        signature: {
          alg: MANIFEST_SIGNATURE_ALGORITHM,
          ed25519Sig: toBase64(edSig),
          mldsaSig: toBase64(mldsaSig),
          ts: 1712880000000,
        },
      },
      { lineWidth: 200, noRefs: true },
    );
  }

  return { publicKey, sign };
}

/** The signer of the checked-in fixtures. */
export function fixtureSigner(): Promise<TestSigner> {
  return testSigner(0x01, 0x02);
}

/** A second key pair: a signer nobody was told to trust. */
export function otherSigner(): Promise<TestSigner> {
  return testSigner(0x0a, 0x0b);
}
