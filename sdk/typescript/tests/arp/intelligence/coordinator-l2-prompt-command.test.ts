import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import type { ARPConfig, ARPEvent, IntelligenceConfig } from '../../../src/arp/types';

/**
 * An L2 prompt holds no more than the first 100 characters of a command line, and
 * the values of credential-shaped arguments in it (`--token=`, `--password`,
 * `Authorization:`) are masked, in `event.data.command` and in `event.description`.
 *
 * The prompts are read where they leave: a stub adapter records every prompt
 * `assess` is given, for a single-event call, a batched call and an AI-layer event.
 */

const stub = vi.hoisted(() => {
  const state = { prompts: [] as string[] };
  const adapter = {
    name: 'stub',
    async assess(prompt: string): Promise<{ content: string; inputTokens: number; outputTokens: number; model: string }> {
      state.prompts.push(prompt);
      return {
        content: 'CONSISTENT: YES\nCONFIDENCE: 0.9\nREASONING: fine\nACTION: ALLOW\n1: ALLOW — fine\n2: ALLOW — fine',
        inputTokens: 150,
        outputTokens: 50,
        model: 'stub',
      };
    },
    estimateCost(inputTokens: number, outputTokens: number): number {
      return (inputTokens + outputTokens) / 100000;
    },
    async healthCheck(): Promise<boolean> {
      return true;
    },
  };
  return { state, adapter };
});

vi.mock('../../../src/arp/intelligence/adapters', () => ({
  createAdapter: () => stub.adapter,
}));

import {
  IntelligenceCoordinator,
  commandForL2,
  maskCredentialArgsForL2,
  L2_COMMAND_MAX_CHARS,
} from '../../../src/arp/intelligence/coordinator';

const TOKEN = 'tok' + 'CANARY' + '1a2b3c';
const PASSWORD = 'pw' + 'CANARY' + '4d5e6f';
const BEARER = 'bearer' + 'CANARY' + '7a8b9c';
/** Text placed past the hundredth character of the command line. */
const TAIL = 'TAIL' + 'CANARY' + 'past100';

/** A command line of more than 100 characters, with three credentials in its first 100. */
const COMMAND =
  `deploy --token=${TOKEN} --password ${PASSWORD} -H "Authorization: Bearer ${BEARER}" `.padEnd(120, 'x') +
  ` --target ${TAIL}`;

function config(intelligence: IntelligenceConfig = {}): ARPConfig {
  return {
    agentName: 'test-agent',
    intelligence: {
      enabled: true,
      adapter: 'anthropic',
      budgetUsd: 100,
      maxCallsPerHour: 20,
      enableBatching: false,
      ...intelligence,
    },
  };
}

/**
 * A process event with the full command in data, and in its description as well, which
 * the process monitor cuts to 100 characters but another event source need not.
 */
function processEvent(id: string, command: string = COMMAND): ARPEvent {
  return {
    id,
    timestamp: new Date().toISOString(),
    source: 'process',
    category: 'anomaly',
    severity: 'high',
    description: `New child process: PID 4242 — ${command}`,
    data: { pid: 4242, command, user: 'agent' },
    classifiedBy: 'L0-rules',
  };
}

function expectNoCommandSecrets(prompt: string): void {
  for (const secret of [TOKEN, PASSWORD, BEARER, TAIL]) {
    expect(prompt).not.toContain(secret);
  }
}

describe('command lines and credential arguments in an L2 prompt', () => {
  let dataDir: string;

  beforeEach(() => {
    dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'coord-l2-prompt-command-'));
    stub.state.prompts = [];
  });

  afterEach(() => {
    fs.rmSync(dataDir, { recursive: true, force: true });
  });

  it('cuts a command line to its first 100 characters and masks its credential arguments', () => {
    expect(COMMAND.indexOf(TAIL)).toBeGreaterThan(L2_COMMAND_MAX_CHARS);

    const cut = commandForL2(COMMAND);
    expect(cut.length).toBeLessThanOrEqual(L2_COMMAND_MAX_CHARS);
    expect(COMMAND.slice(0, L2_COMMAND_MAX_CHARS).startsWith(cut.split('***')[0])).toBe(true);
    expect(cut).toContain('--token=***');
    expect(cut).toContain('--password ***');
    expect(cut).toContain('Authorization: Bearer ***');
    expectNoCommandSecrets(cut);
  });

  it('masks every credential-shaped argument form it names', () => {
    expect(maskCredentialArgsForL2('cli --token=abc123 run')).toBe('cli --token=*** run');
    expect(maskCredentialArgsForL2('cli --token abc123 run')).toBe('cli --token *** run');
    expect(maskCredentialArgsForL2('mysql --password=s3cr3t -u root')).toBe('mysql --password=*** -u root');
    expect(maskCredentialArgsForL2("mysql --password 's3 cr3t' -u root")).toBe('mysql --password *** -u root');
    expect(maskCredentialArgsForL2('svc --api-key=k1 --db-password=p1')).toBe('svc --api-key=*** --db-password=***');
    expect(maskCredentialArgsForL2('curl -H "Authorization: Bearer abc.def" https://x'))
      .toBe('curl -H "Authorization: Bearer ***" https://x');
    expect(maskCredentialArgsForL2('curl -H authorization:abc123 https://x'))
      .toBe('curl -H authorization:*** https://x');
    expect(maskCredentialArgsForL2('ls -la /tmp')).toBe('ls -la /tmp');
  });

  it('sends a single-event prompt with no credential and nothing past the hundredth character', async () => {
    const coord = new IntelligenceCoordinator(config(), dataDir);
    await coord.analyze(processEvent('evt-single'));
    await coord.stop();

    expect(stub.state.prompts).toHaveLength(1);
    const [prompt] = stub.state.prompts;
    // Positive control: the event reached the prompt.
    expect(prompt).toContain('New child process: PID 4242');
    expect(prompt).toContain('--token=***');
    expectNoCommandSecrets(prompt);
  });

  it('sends a batch prompt with credentials masked in every event description', async () => {
    const coord = new IntelligenceCoordinator(
      config({ enableBatching: true, batchWindowMs: 3600000 }),
      dataDir,
    );
    await coord.analyze(processEvent('evt-batch-1'));
    await coord.analyze(processEvent('evt-batch-2', `curl -H "Authorization: Bearer ${BEARER}" https://example.test`));
    await coord.stop();

    expect(stub.state.prompts).toHaveLength(1);
    const [prompt] = stub.state.prompts;
    expect(prompt).toContain('BATCH SECURITY ASSESSMENT');
    expect(prompt).toContain('--password ***');
    expect(prompt).toContain('Authorization: Bearer ***');
    expectNoCommandSecrets(prompt);
  });

  it('masks credential arguments in an AI-layer event description', async () => {
    const coord = new IntelligenceCoordinator(config(), dataDir);
    await coord.analyze({
      id: 'evt-mcp',
      timestamp: new Date().toISOString(),
      source: 'mcp-protocol',
      category: 'threat',
      severity: 'high',
      description: `MCP tool call shell with ${COMMAND}`,
      data: { patternId: 'MCP-001', patternCategory: 'command-injection', toolName: 'shell', matchedText: COMMAND },
      classifiedBy: 'L0-rules',
    });
    await coord.stop();

    expect(stub.state.prompts).toHaveLength(1);
    const [prompt] = stub.state.prompts;
    expect(prompt).toContain('AI-LAYER THREAT ASSESSMENT');
    expect(prompt).toContain('--token=***');
    for (const secret of [TOKEN, PASSWORD, BEARER]) {
      expect(prompt).not.toContain(secret);
    }
  });
});
