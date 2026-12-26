/**
 * A capability manifest is accepted only when it is signed by a key the
 * caller trusts, for the agent the caller names, inside a stated lifetime.
 *
 * The manifest sets the agent's tier ceiling and comply envelope. The loader
 * used to check its signature under the public keys written in the manifest
 * itself, so a file signed with any key, naming that key, loaded as verified
 * for whichever agent read it, for ever if it gave no expiresAt.
 */

import { beforeAll, describe, expect, it } from 'vitest';
import yaml from 'js-yaml';

import {
  CapabilityManifestError,
  parseCapabilityManifest,
  parseTrustedManifestKeys,
  type CapabilityManifestVerifyOptions,
} from '../../../src/arp/crypto/manifest-loader';
import {
  FIXTURE_AGENT_ID,
  fixtureSigner,
  otherSigner,
  type TestSigner,
} from '../helpers/manifest-signing';

let trusted: TestSigner;
let stranger: TestSigner;

beforeAll(async () => {
  trusted = await fixtureSigner();
  stranger = await otherSigner();
});

function options(
  over: Partial<CapabilityManifestVerifyOptions> = {},
): CapabilityManifestVerifyOptions {
  return { trustedKeys: [trusted.publicKey], expectedAgentId: FIXTURE_AGENT_ID, ...over };
}

/** The code the loader refuses with, or 'LOADED' when it does not refuse. */
async function outcome(
  text: string,
  opts: CapabilityManifestVerifyOptions | undefined,
): Promise<string> {
  try {
    await parseCapabilityManifest(text, opts as CapabilityManifestVerifyOptions);
    return 'LOADED';
  } catch (err) {
    expect(err).toBeInstanceOf(CapabilityManifestError);
    return (err as CapabilityManifestError).code;
  }
}

function iso(offsetMs: number): string {
  return new Date(Date.now() + offsetMs).toISOString();
}

const MINUTE = 60 * 1000;
const DAY = 24 * 60 * MINUTE;

describe('capability manifest: the signer must be a key the caller trusts', () => {
  it('refuses a correctly self-signed manifest from an untrusted key, and loads it once that key is trusted', async () => {
    // Signed properly, by its own key, which it names: the privileged tier
    // for this agent. Under the keys in the file this verifies.
    const selfSigned = await stranger.sign({ tier: 'privileged' });

    expect(await outcome(selfSigned, options())).toBe('SIGNER_UNTRUSTED');

    const loaded = await parseCapabilityManifest(
      selfSigned,
      options({ trustedKeys: [trusted.publicKey, stranger.publicKey] }),
    );
    expect(loaded.tier).toBe('privileged');
    expect(loaded.ed25519PublicKey).toBe(stranger.publicKey.ed25519PublicKey);

    // Writing the trusted signer's keys into the file does not help: naming
    // a trusted key is not enough, the signature is checked under it.
    const forged = yaml.load(selfSigned) as Record<string, unknown>;
    forged.ed25519PublicKey = trusted.publicKey.ed25519PublicKey;
    forged.mldsa65PublicKey = trusted.publicKey.mldsaPublicKey;
    expect(await outcome(yaml.dump(forged, { lineWidth: 200 }), options())).toBe('SIGNATURE_INVALID');
  });

  it('refuses with a typed error when no trusted key is given, and never falls back to the keys in the file', async () => {
    const good = await trusted.sign();
    expect(await outcome(good, options({ trustedKeys: [] }))).toBe('TRUSTED_KEY_MISSING');
    expect(await outcome(good, undefined)).toBe('TRUSTED_KEY_MISSING');
    expect(
      await outcome(good, { expectedAgentId: FIXTURE_AGENT_ID } as CapabilityManifestVerifyOptions),
    ).toBe('TRUSTED_KEY_MISSING');
    // Even text that is not a manifest at all gets the same answer first.
    expect(await outcome('not: a manifest', options({ trustedKeys: [] }))).toBe('TRUSTED_KEY_MISSING');
  });

  it('refuses a manifest that pairs one trusted half with an untrusted half', async () => {
    const mixed = yaml.load(await stranger.sign()) as Record<string, unknown>;
    mixed.ed25519PublicKey = trusted.publicKey.ed25519PublicKey;
    expect(await outcome(yaml.dump(mixed, { lineWidth: 200 }), options())).toBe('SIGNER_UNTRUSTED');
  });

  it('refuses a trusted key that is not an Ed25519+ML-DSA-65 key', async () => {
    const good = await trusted.sign();
    const wrongVariant = { ...trusted.publicKey, algorithm: 'Ed25519+ML-DSA-44', mldsaVariant: 'ML-DSA-44' };
    expect(
      await outcome(good, options({ trustedKeys: [wrongVariant as never] })),
    ).toBe('TRUSTED_KEY_INVALID');
    const short = { ...trusted.publicKey, ed25519PublicKey: 'AAAA' };
    expect(await outcome(good, options({ trustedKeys: [short] }))).toBe('TRUSTED_KEY_INVALID');
  });
});

describe('capability manifest: it must be for this agent', () => {
  it('refuses a manifest a trusted signer issued to another agent', async () => {
    const forOther = await trusted.sign({ agentId: 'some-other-agent', tier: 'privileged' });
    expect(await outcome(forOther, options())).toBe('AGENT_MISMATCH');
    // The same manifest is that other agent's to load.
    expect(await outcome(forOther, options({ expectedAgentId: 'some-other-agent' }))).toBe('LOADED');
  });

  it('refuses when no expected agent is given', async () => {
    const good = await trusted.sign();
    expect(await outcome(good, options({ expectedAgentId: '' }))).toBe('EXPECTED_AGENT_MISSING');
    // A caller the type checker does not hold can leave the member out altogether.
    const noExpectedAgent: Partial<CapabilityManifestVerifyOptions> = { trustedKeys: [trusted.publicKey] };
    expect(await outcome(good, noExpectedAgent as CapabilityManifestVerifyOptions)).toBe('EXPECTED_AGENT_MISSING');
  });
});

describe('capability manifest: it must have a lifetime', () => {
  it('refuses a manifest with no expiresAt unless a maximum age is stated', async () => {
    const noExpiry = await trusted.sign({ issuedAt: iso(-DAY), expiresAt: null });
    expect(await outcome(noExpiry, options())).toBe('EXPIRY_MISSING');
    expect(await outcome(noExpiry, options({ maxAgeMs: 7 * DAY }))).toBe('LOADED');
  });

  it('counts the maximum age from the signed issuedAt', async () => {
    const noExpiry = await trusted.sign({ issuedAt: iso(-8 * DAY), expiresAt: null });
    expect(await outcome(noExpiry, options({ maxAgeMs: 7 * DAY }))).toBe('EXPIRED');
    // The maximum age also ends a manifest whose own expiresAt is later.
    const longLived = await trusted.sign({ issuedAt: iso(-8 * DAY) });
    expect(await outcome(longLived, options({ maxAgeMs: 7 * DAY }))).toBe('EXPIRED');
  });

  it('refuses an issuedAt in the future beyond the clock skew', async () => {
    const future = await trusted.sign({ issuedAt: iso(DAY) });
    expect(await outcome(future, options())).toBe('NOT_YET_VALID');
    // A future issuedAt does not buy a later end under a maximum age either.
    const futureNoExpiry = await trusted.sign({ issuedAt: iso(DAY), expiresAt: null });
    expect(await outcome(futureNoExpiry, options({ maxAgeMs: 7 * DAY }))).toBe('NOT_YET_VALID');
    // Inside the skew it loads.
    const slightlyAhead = await trusted.sign({ issuedAt: iso(MINUTE) });
    expect(await outcome(slightlyAhead, options())).toBe('LOADED');
    expect(await outcome(slightlyAhead, options({ clockSkewMs: 0 }))).toBe('NOT_YET_VALID');
  });

  it('refuses a maximum age that is not a positive number', async () => {
    const good = await trusted.sign();
    for (const maxAgeMs of [0, -1, Number.NaN, Number.POSITIVE_INFINITY, '86400000' as never]) {
      expect(await outcome(good, options({ maxAgeMs }))).toBe('OPTIONS_INVALID');
    }
  });
});

describe('parseTrustedManifestKeys', () => {
  it('reads a key, a list, JSON text and base64 of JSON text', () => {
    const key = trusted.publicKey;
    expect(parseTrustedManifestKeys(undefined)).toEqual([]);
    expect(parseTrustedManifestKeys('')).toEqual([]);
    expect(parseTrustedManifestKeys(key)).toEqual([key]);
    expect(parseTrustedManifestKeys([key, stranger.publicKey])).toEqual([key, stranger.publicKey]);
    expect(parseTrustedManifestKeys(JSON.stringify(key))).toEqual([key]);
    expect(parseTrustedManifestKeys(JSON.stringify([key]))).toEqual([key]);
    expect(
      parseTrustedManifestKeys(Buffer.from(JSON.stringify([key])).toString('base64')),
    ).toEqual([key]);
  });

  it('throws a typed error for text that is not a key setting', () => {
    for (const bad of ['}{ not json', '42', 'true']) {
      let code = 'NO_THROW';
      try {
        parseTrustedManifestKeys(bad);
      } catch (err) {
        code = (err as CapabilityManifestError).code;
      }
      expect(code).toBe('TRUSTED_KEY_INVALID');
    }
  });
});
