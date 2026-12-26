/**
 * The proxy verifies its capability manifest under the signer keys it was
 * configured to trust, for the agent it runs as.
 *
 * With a manifest path set and no trusted key, the proxy refuses to start:
 * there is nothing to verify the manifest against, and the keys inside the
 * manifest file are never the fallback. A manifest signed by a key that is
 * not trusted, or for another agent, puts the proxy in its deny-all state.
 */

import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';

import { ARPProxy, type ARPProxyDeps } from '../../../src/arp/proxy/server';
import { EventEngine } from '../../../src/arp/engine/event-engine';
import { CapabilityManifestError } from '../../../src/arp/crypto/manifest-loader';
import { loadConfig } from '../../../src/arp/config/loader';
import type { ManifestRejectionLog, ProxyConfig } from '../../../src/arp/types';
import {
  FIXTURE_AGENT_ID,
  fixtureSigner,
  otherSigner,
  type TestSigner,
} from '../helpers/manifest-signing';

const HAPPY_MANIFEST = path.join(
  __dirname,
  '..',
  '..',
  '..',
  'test',
  'fixtures',
  'capability-manifests',
  'happy.yaml',
);

let trusted: TestSigner;
let stranger: TestSigner;
let proxy: ARPProxy | undefined;
const tmpDirs: string[] = [];

beforeAll(async () => {
  trusted = await fixtureSigner();
  stranger = await otherSigner();
});

afterEach(async () => {
  if (proxy) {
    await proxy.stop().catch(() => {});
    proxy = undefined;
  }
  for (const dir of tmpDirs.splice(0)) {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

function tmpFile(name: string, content: string): string {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'arp-manifest-trust-'));
  tmpDirs.push(dir);
  const file = path.join(dir, name);
  fs.writeFileSync(file, content, 'utf8');
  return file;
}

interface Built {
  proxy: ARPProxy;
  rejections: ManifestRejectionLog[];
}

function build(
  config: Partial<ProxyConfig>,
  deps: Partial<ARPProxyDeps> = { agentName: FIXTURE_AGENT_ID },
): Built {
  const rejections: ManifestRejectionLog[] = [];
  const built = new ARPProxy(
    { port: 0, upstreams: [], ...config },
    {
      engine: new EventEngine({ agentName: 'engine-agent', rules: [] }),
      onManifestRejection: (entry) => rejections.push(entry),
      ...deps,
    },
  );
  proxy = built;
  return { proxy: built, rejections };
}

/** The error start() rejects with, or null when it starts. */
async function startError(p: ARPProxy): Promise<unknown> {
  try {
    await p.start();
    return null;
  } catch (err) {
    return err;
  }
}

/** Whether the proxy holds a listening server. */
function isListening(p: ARPProxy): boolean {
  return (p as unknown as { server: { listening: boolean } | null }).server?.listening === true;
}

describe('ARPProxy: a manifest path needs a trusted signer key', () => {
  it('refuses to start, with a message naming the setting, when no trusted key is configured', async () => {
    // A valid, correctly signed manifest. Without a trusted key it still
    // must not load: its own keys are all there is to check it against.
    const built = build({ manifestPath: HAPPY_MANIFEST });
    const err = await startError(built.proxy);

    expect(err).toBeInstanceOf(CapabilityManifestError);
    expect((err as CapabilityManifestError).code).toBe('TRUSTED_KEY_MISSING');
    const message = (err as Error).message;
    expect(message).toContain('ARP proxy not started');
    expect(message).toContain('proxy.manifestTrustedKeys');
    expect(message).toContain('ARP_MANIFEST_TRUSTED_KEYS');
    expect(isListening(built.proxy)).toBe(false);
    expect(built.proxy.getManifest()).toBeNull();
  });

  it('refuses to start when the trusted key setting is empty or cannot be read', async () => {
    for (const manifestTrustedKeys of ['', [], '}{ not json', 'bm90IGpzb24=']) {
      const built = build({ manifestPath: HAPPY_MANIFEST, manifestTrustedKeys });
      const err = await startError(built.proxy);
      expect(err, JSON.stringify(manifestTrustedKeys)).toBeInstanceOf(CapabilityManifestError);
      expect(['TRUSTED_KEY_MISSING', 'TRUSTED_KEY_INVALID']).toContain(
        (err as CapabilityManifestError).code,
      );
      expect(isListening(built.proxy)).toBe(false);
    }
    // A key of the wrong algorithm is not a manifest signer key.
    const wrong = { ...trusted.publicKey, algorithm: 'Ed25519+ML-DSA-44' as const };
    const built = build({ manifestPath: HAPPY_MANIFEST, manifestTrustedKeys: [wrong] });
    const err = await startError(built.proxy);
    expect((err as CapabilityManifestError).code).toBe('TRUSTED_KEY_INVALID');
    // No key material in the message.
    expect((err as Error).message).not.toContain(trusted.publicKey.ed25519PublicKey);
    expect(isListening(built.proxy)).toBe(false);
  });

  it('refuses to start when it has no agent name to hold the manifest to', async () => {
    const built = build(
      { manifestPath: HAPPY_MANIFEST, manifestTrustedKeys: [trusted.publicKey] },
      {},
    );
    const err = await startError(built.proxy);
    expect(err).toBeInstanceOf(CapabilityManifestError);
    expect((err as CapabilityManifestError).code).toBe('EXPECTED_AGENT_MISSING');
    expect((err as Error).message).toContain('agentName');
    expect(isListening(built.proxy)).toBe(false);
  });

  it('refuses to start on a maximum age that is not a positive number', async () => {
    const built = build({
      manifestPath: HAPPY_MANIFEST,
      manifestTrustedKeys: [trusted.publicKey],
      manifestMaxAgeMs: -1,
    });
    const err = await startError(built.proxy);
    expect((err as CapabilityManifestError).code).toBe('OPTIONS_INVALID');
    expect((err as Error).message).toContain('proxy.manifestMaxAgeMs');
    expect(isListening(built.proxy)).toBe(false);
  });
});

describe('ARPProxy: the manifest is verified under the configured keys, for the configured agent', () => {
  it('denies all traffic for a correctly self-signed manifest whose key is not trusted', async () => {
    // Whoever can write the manifest file signs a privileged manifest for
    // this agent with a key of their own and names that key in the file.
    const selfSigned = tmpFile('manifest.yaml', await stranger.sign({ tier: 'privileged' }));
    const built = build({ manifestPath: selfSigned, manifestTrustedKeys: [trusted.publicKey] });
    await built.proxy.start();

    expect(built.proxy.isManifestRejected()).toBe(true);
    expect(built.proxy.getManifest()).toBeNull();
    expect(built.rejections.map((r) => r.code)).toEqual(['SIGNER_UNTRUSTED']);
  });

  it('takes the trusted keys as JSON text, and loads only a manifest one of them signed', async () => {
    const selfSigned = tmpFile('manifest.yaml', await stranger.sign());
    const asEnvText = (keys: unknown): string =>
      Buffer.from(JSON.stringify(keys)).toString('base64');

    const refused = build({
      manifestPath: selfSigned,
      manifestTrustedKeys: JSON.stringify(trusted.publicKey),
    });
    await refused.proxy.start();
    expect(refused.rejections.map((r) => r.code)).toEqual(['SIGNER_UNTRUSTED']);
    await refused.proxy.stop();

    const accepted = build({
      manifestPath: selfSigned,
      manifestTrustedKeys: asEnvText([trusted.publicKey, stranger.publicKey]),
    });
    await accepted.proxy.start();
    expect(accepted.proxy.isManifestRejected()).toBe(false);
    expect(accepted.proxy.getManifest()?.agentId).toBe(FIXTURE_AGENT_ID);
  });

  it('denies all traffic for a manifest a trusted signer issued to another agent', async () => {
    const built = build(
      { manifestPath: HAPPY_MANIFEST, manifestTrustedKeys: [trusted.publicKey] },
      { agentName: 'a-different-agent' },
    );
    await built.proxy.start();

    expect(built.proxy.isManifestRejected()).toBe(true);
    expect(built.proxy.getManifest()).toBeNull();
    expect(built.rejections.map((r) => r.code)).toEqual(['AGENT_MISMATCH']);
  });

  it('denies all traffic for a manifest with no expiresAt unless proxy.manifestMaxAgeMs is set', async () => {
    const issuedAt = new Date(Date.now() - 60 * 60 * 1000).toISOString();
    const noExpiry = tmpFile('manifest.yaml', await trusted.sign({ issuedAt, expiresAt: null }));

    const refused = build({ manifestPath: noExpiry, manifestTrustedKeys: [trusted.publicKey] });
    await refused.proxy.start();
    expect(refused.rejections.map((r) => r.code)).toEqual(['EXPIRY_MISSING']);
    await refused.proxy.stop();

    const accepted = build({
      manifestPath: noExpiry,
      manifestTrustedKeys: [trusted.publicKey],
      manifestMaxAgeMs: 24 * 60 * 60 * 1000,
    });
    await accepted.proxy.start();
    expect(accepted.proxy.isManifestRejected()).toBe(false);
  });
});

describe('loadConfig: ARP_MANIFEST_TRUSTED_KEYS', () => {
  const saved = process.env.ARP_MANIFEST_TRUSTED_KEYS;

  afterEach(() => {
    if (saved === undefined) delete process.env.ARP_MANIFEST_TRUSTED_KEYS;
    else process.env.ARP_MANIFEST_TRUSTED_KEYS = saved;
  });

  function configFile(proxy: Record<string, unknown> | undefined): string {
    return tmpFile(
      'arp.json',
      JSON.stringify({ agentName: FIXTURE_AGENT_ID, ...(proxy ? { proxy } : {}) }),
    );
  }

  it('fills proxy.manifestTrustedKeys from the environment when the config names none', () => {
    const fromEnv = JSON.stringify([trusted.publicKey]);
    process.env.ARP_MANIFEST_TRUSTED_KEYS = fromEnv;

    const config = loadConfig(configFile({ port: 0, upstreams: [], manifestPath: HAPPY_MANIFEST }));
    expect(config.proxy?.manifestTrustedKeys).toBe(fromEnv);

    // The config's own setting wins over the environment.
    const explicit = loadConfig(
      configFile({ port: 0, upstreams: [], manifestTrustedKeys: [stranger.publicKey] }),
    );
    expect(explicit.proxy?.manifestTrustedKeys).toEqual([stranger.publicKey]);

    // No proxy section: nothing is made up.
    expect(loadConfig(configFile(undefined)).proxy).toBeUndefined();
  });
});
