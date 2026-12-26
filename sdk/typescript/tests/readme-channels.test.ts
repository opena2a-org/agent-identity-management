import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The root README used to say the SDKs send only to the AIM server. Four
 * channels under sdk/typescript/src post to the OpenA2A Registry once they are
 * turned on: the causal-denial relay (telemetry/relay.ts), signature reports
 * (arp/telemetry/signature/wire.ts), runtime event reports
 * (arp/telemetry/gtin.ts) and fleet gradients
 * (arp/intelligence/runtime-twin.ts). The relay and the runtime reports carry
 * sensorToken; a signature report carries sensorId and publicKey. The model
 * layer (L2) sends event content to the service its adapter names.
 *
 * SECURITY.md cites GetDataRetentionStatus by file and line. The line it cited
 * was not the line the function starts on.
 *
 * These tests hold the README to naming each channel and each identifier, hold
 * both texts to saying what is sent instead of a claim about it, and hold the
 * cited line to the Go file.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const GO_FILE = 'apps/backend/internal/application/compliance_service.go';

/** Words a text about what is sent may not use in place of the fields. */
const BANNED = [
  'anonymous',
  'anonymized',
  'prevents',
  'guarantees',
  'compliant',
  'identifies no one',
  'sees nothing sensitive',
];

function lines(file: string): string[] {
  return readFileSync(join(REPO_ROOT, file), 'utf8').split('\n');
}

/** The one line of `file` that holds `marker`, and its index. */
function onlyLineWith(file: string, marker: string): { text: string; index: number } {
  const found = lines(file)
    .map((text, index) => ({ text, index }))
    .filter(({ text }) => text.includes(marker));
  expect(found, `${file}: lines holding "${marker}"`).toHaveLength(1);
  return found[0];
}

/**
 * The README's words on where the SDKs send: the paragraphs from the one that
 * links the three SDK READMEs to the next heading.
 */
function readmeText(): string {
  const all = lines('README.md');
  const start = onlyLineWith('README.md', "Each SDK's README:").index;
  const length = all.slice(start).findIndex((line) => line.startsWith('#'));
  expect(length, 'README.md: a heading after the SDK paragraphs').toBeGreaterThan(0);
  return all.slice(start, start + length).join('\n');
}

function bannedIn(text: string): string[] {
  const lower = text.toLowerCase();
  return BANNED.filter((word) => lower.includes(word));
}

describe('what the SDKs send, as the root documents say it', () => {
  const retentionRow = (): string => onlyLineWith('SECURITY.md', '| CC6.8 Data Retention |').text;

  it('README names the four Registry channels', () => {
    const text = readmeText();
    expect(text).toContain('Four channels post to the OpenA2A Registry');
    for (const channel of [
      'causal-denial relay',
      'signature reports',
      'runtime event reports',
      'fleet gradients',
    ]) {
      expect(text, channel).toContain(channel);
    }
  });

  it('README names the identifier each report carries, and the model layer', () => {
    const text = readmeText();
    for (const name of ['sensor token', 'sensor id', 'public key', 'L2']) {
      expect(text, name).toContain(name);
    }
  });

  it('neither text uses a banned word', () => {
    expect(bannedIn(readmeText())).toEqual([]);
    expect(bannedIn(retentionRow())).toEqual([]);
  });

  it('SECURITY.md cites the line where GetDataRetentionStatus starts', () => {
    const starts = lines(GO_FILE)
      .map((line, i) => ({ line, number: i + 1 }))
      .filter(({ line }) => /^func \(\w+ \*ComplianceService\) GetDataRetentionStatus\(/.test(line))
      .map(({ number }) => number);
    expect(starts, `${GO_FILE}: where GetDataRetentionStatus starts`).toHaveLength(1);

    const cited = [...retentionRow().matchAll(/compliance_service\.go:(\d+)/g)].map((m) => Number(m[1]));
    expect(cited).toEqual(starts);
  });
});
