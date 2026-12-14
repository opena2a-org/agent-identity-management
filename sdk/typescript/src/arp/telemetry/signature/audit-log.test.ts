/**
 * Every condition of the audit log reader's record check has a test that fails
 * when the condition is turned around. The check is not exported, so the tests
 * go through `readAuditLog` over a log file in a temporary folder.
 */

import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import { join } from 'path';
import { readAuditLog } from './audit-log';

let home: string;
let savedHome: string | undefined;

const FIELDS = ['ts', 'phase', 'techniqueId', 'severity', 'outcome'] as const;

function record(phase = 'sent'): Record<string, unknown> {
  return {
    ts: '2026-09-27T00:00:00.000Z',
    phase,
    endpoint: 'https://registry.example/api/v1/telemetry/signatures',
    body: '{}',
    behavioralHash: 'h',
    techniqueId: 'T-0001',
    severity: 'high',
    outcome: 'blocked',
  };
}

function writeLog(content: string): void {
  mkdirSync(home, { recursive: true });
  writeFileSync(join(home, 'telemetry-audit.log'), content);
}

async function expectCounted(line: string): Promise<void> {
  writeLog(line + '\n');
  const read = await readAuditLog(100);
  expect(read.records).toEqual([]);
  expect(read.unparseable).toBe(1);
  expect(read.readError).toBeUndefined();
}

beforeEach(() => {
  home = join(mkdtempSync(join(tmpdir(), 'aim-arp-audit-log-')), 'opena2a-home');
  savedHome = process.env.OPENA2A_HOME;
  process.env.OPENA2A_HOME = home;
});

afterEach(() => {
  if (savedHome === undefined) delete process.env.OPENA2A_HOME;
  else process.env.OPENA2A_HOME = savedHome;
  rmSync(join(home, '..'), { recursive: true, force: true });
});

describe('readAuditLog record check', () => {
  describe('a line that is JSON but not an object', () => {
    it.each([
      ['null', 'null'],
      ['a number', '42'],
      ['a string', '"sent"'],
      ['true', 'true'],
      ['an array', '[1,2]'],
      ['an array of records', JSON.stringify([record()])],
    ])('counts %s and returns no record', async (_name, line) => {
      await expectCounted(line);
    });
  });

  describe('required fields', () => {
    it.each(FIELDS)('counts a line that lacks %s', async (field) => {
      const rec = record();
      delete rec[field];
      await expectCounted(JSON.stringify(rec));
    });

    it.each(FIELDS)('counts a line that holds %s as a number', async (field) => {
      await expectCounted(JSON.stringify({ ...record(), [field]: 7 }));
    });
  });

  it('counts a line whose phase is a string outside the five', async () => {
    await expectCounted(JSON.stringify(record('unknown')));
  });

  it('returns one whole line for each of the five phases, in the order written', async () => {
    const phases = ['queued', 'sent', 'buffered', 'failed', 'dropped'];
    writeLog(phases.map((p) => JSON.stringify(record(p))).join('\n') + '\n');
    const read = await readAuditLog(100);
    expect(read.unparseable).toBe(0);
    expect(read.records).toEqual(phases.map((p) => record(p)));
  });
});
