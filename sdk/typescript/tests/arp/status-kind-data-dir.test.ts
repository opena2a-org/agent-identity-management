import { describe, it, expect, afterEach } from 'vitest';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { AgentRuntimeProtection } from '../../src/arp/index';

let tmp: string;
afterEach(() => fs.rmSync(tmp, { recursive: true, force: true }));

function make(extra: Record<string, unknown> = {}) {
  tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'arp-kind-'));
  const dataDir = path.join(tmp, 'nested', 'arp');
  const arp = new AgentRuntimeProtection({
    agentName: 'kind-test',
    dataDir,
    monitors: {
      process: { enabled: false },
      network: { enabled: false },
      filesystem: { enabled: true, watchPaths: [tmp] },
    },
    intelligence: { enabled: false, runtimeTwin: { enabled: false } },
    ...extra,
  } as never);
  return { arp, dataDir };
}

describe('getStatus kind and data directory', () => {
  it('creates the data dir in start(), not at construction', async () => {
    const { arp, dataDir } = make();
    expect(fs.existsSync(dataDir)).toBe(false);
    await arp.start();
    try {
      expect(fs.statSync(dataDir).isDirectory()).toBe(true);
    } finally {
      await arp.stop();
    }
  });

  it('gives each monitor a kind', () => {
    const { arp } = make({
      interceptors: { process: { enabled: true }, network: { enabled: true, allowedHosts: [] } },
      aiLayer: { prompt: { enabled: true } },
    });
    const monitors = arp.getStatus().monitors;
    expect(monitors.map((m) => [m.type, m.kind])).toEqual([
      ['filesystem', 'monitor'],
      ['process', 'interceptor'],
      ['network', 'interceptor'],
      ['prompt', 'interceptor'],
    ]);
  });
});
