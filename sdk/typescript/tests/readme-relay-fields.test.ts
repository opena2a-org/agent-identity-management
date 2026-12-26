import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * The SDK READMEs list the fields of a shared indicator.
 *
 * The causal-denial relay of each SDK posts one JSON body per indicator. Each
 * README says what that body holds field by field, so a reader deciding
 * whether to turn sharing on can see what leaves the machine. The READMEs
 * used to sum the body up in one adjective and, in the Python one, list five
 * of its thirteen fields.
 *
 * The cells read the keys out of the relay sources, so a key added to a relay
 * and not to its README fails here.
 *
 *   C1  each relay source yields a body literal and its keys;
 *   C2  each README's causal-denial section names, in code marks, every key
 *       its own relay posts;
 *   C3  the lines that describe the shared indicator hold none of the summary
 *       words listed in SUMMARY_WORDS;
 *   C4  the key reader and the two predicates, run on small literals: a key
 *       added to a relay is collected, a README that leaves it out is
 *       refused, and a summary word is found across a line break.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const read = (path: string): string => readFileSync(join(REPO_ROOT, path), 'utf-8');

const TS_README = 'sdk/typescript/README.md';
const PY_README = 'sdk/python/README.md';
const TS_RELAY = 'sdk/typescript/src/telemetry/relay.ts';
const PY_RELAY = 'sdk/python/aim_sdk/telemetry/relay.py';

const SUMMARY_WORDS = [
  'anonymous',
  'anonymized',
  'prevents',
  'guarantees',
  'compliant',
  'identifies no one',
  'sees nothing sensitive',
];

type Language = 'typescript' | 'python';

/**
 * The keys a relay source puts in the body it posts: the keys of the `body`
 * literal, and every `body.key = ...` or `body["key"] = ...` that follows.
 * Throws when the literal is missing, or when the body is filled in a way
 * this reader cannot list (a spread, `Object.assign`, `update`).
 */
function relayBodyKeys(source: string, language: Language): string[] {
  const lines = source.split(/\r?\n/);
  const open =
    language === 'typescript' ? /^(\s*)(?:const|let)\s+body\b[^=]*=\s*\{\s*$/ : /^(\s*)body\s*=\s*\{\s*$/;
  const start = lines.findIndex((line) => open.test(line));
  if (start === -1) throw new Error('no `body = {` literal found');
  const indent = open.exec(lines[start])![1];
  const close = language === 'typescript' ? `${indent}};` : `${indent}}`;
  const end = lines.findIndex((line, index) => index > start && line === close);
  if (end === -1) throw new Error('the `body = {` literal is not closed');

  const keys: string[] = [];
  const entry =
    language === 'typescript' ? /^\s*(?:([A-Za-z_$][\w$]*)|['"]([^'"]+)['"])\s*[:,]/ : /^\s*['"]([^'"]+)['"]\s*:/;
  for (const line of lines.slice(start + 1, end)) {
    if (/^\s*(?:\/\/|#|$)/.test(line)) continue;
    if (/^\s*(?:\.\.\.|\*\*)/.test(line)) throw new Error(`the body literal spreads another value: ${line.trim()}`);
    const match = entry.exec(line);
    if (!match) throw new Error(`unreadable line in the body literal: ${line.trim()}`);
    keys.push(match[1] ?? match[2]);
  }

  const rest = lines.slice(end + 1).join('\n');
  if (/Object\.assign\(\s*body\b|\bbody\.update\(/.test(rest)) {
    throw new Error('the body is filled by Object.assign or update, which this reader cannot list');
  }
  const assigned = /\bbody(?:\.([A-Za-z_$][\w$]*)|\[\s*['"]([^'"]+)['"]\s*\])\s*=(?!=)/g;
  for (const match of rest.matchAll(assigned)) keys.push(match[1] ?? match[2]);

  return [...new Set(keys)];
}

/** The causal-denial section of a README: its heading line to the next `## ` heading. */
function causalDenialSection(readme: string): string {
  const lines = readme.split(/\r?\n/);
  const start = lines.findIndex((line) => /^## causal-denial telemetry\b/i.test(line));
  if (start === -1) return '';
  const next = lines.findIndex((line, index) => index > start && /^## /.test(line));
  return lines.slice(start, next === -1 ? lines.length : next).join('\n');
}

/** A section with its fenced code blocks removed. */
function prose(section: string): string {
  return section.replace(/^```[\s\S]*?^```[^\n]*$/gm, '');
}

/** The keys a README section does not name in code marks outside a code block. */
function keysNotNamed(section: string, keys: string[]): string[] {
  const text = prose(section);
  return keys.filter((key) => !text.includes(`\`${key}\``));
}

/** The blank-line-separated blocks of a section that contain `anchor`, wherever their lines break. */
function blocksWith(section: string, anchor: string): string[] {
  return section.split(/\n\s*\n/).filter((block) => block.replace(/\s+/g, ' ').includes(anchor));
}

/** The lines of a section that contain `anchor`. */
function linesWith(section: string, anchor: string): string[] {
  return section.split(/\r?\n/).filter((line) => line.includes(anchor));
}

/** The summary words a text holds, ignoring case and line breaks. */
function summaryWordsIn(text: string): string[] {
  const flat = text.toLowerCase().replace(/\s+/g, ' ');
  return SUMMARY_WORDS.filter((word) => flat.includes(word));
}

const relays: { readme: string; relay: string; language: Language }[] = [
  { readme: TS_README, relay: TS_RELAY, language: 'typescript' },
  { readme: PY_README, relay: PY_RELAY, language: 'python' },
];

/** The lines of each README that describe the shared indicator. */
const describingText: { readme: string; what: string; find: (section: string) => string[] }[] = [
  {
    readme: TS_README,
    what: 'the paragraph on the correlated record and the shared indicator',
    find: (section) => blocksWith(section, '**correlated record**'),
  },
  {
    readme: TS_README,
    what: 'the Share step of the two opt-ins',
    find: (section) => blocksWith(section, 'reduces local records to'),
  },
  {
    readme: TS_README,
    what: 'the "stage 2" comment of the example',
    find: (section) => linesWith(section, 'stage 2:'),
  },
  {
    readme: PY_README,
    what: 'the "stage 2" comment of the example',
    find: (section) => linesWith(section, 'stage 2:'),
  },
  {
    readme: PY_README,
    what: 'the "Two tiers" paragraph',
    find: (section) => blocksWith(section, '**Two tiers, by design.**'),
  },
];

describe('SDK READMEs list the fields of a shared indicator', () => {
  it.each(relays)('C1: $relay yields the keys of the body it posts', ({ relay, language }) => {
    const keys = relayBodyKeys(read(relay), language);
    expect(keys.length, `${relay}: no keys read from the body literal`).toBeGreaterThan(0);
    expect(keys, `${relay}: the body no longer carries sensorToken, so the reader may be on the wrong literal`).toContain(
      'sensorToken',
    );
  });

  it.each(relays)('C2: $readme names every key $relay posts', ({ readme, relay, language }) => {
    const section = causalDenialSection(read(readme));
    expect(section, `${readme}: no "## Causal-denial telemetry" section`).not.toBe('');
    const keys = relayBodyKeys(read(relay), language);
    expect(
      keysNotNamed(section, keys),
      `${readme}: the causal-denial section must name, in code marks, each key ${relay} puts in the body`,
    ).toEqual([]);
  });

  it.each(describingText)('C3: $readme, $what, holds no summary word', ({ readme, what, find }) => {
    const found = find(causalDenialSection(read(readme)));
    expect(found.length, `${readme}: ${what} was not found`).toBeGreaterThan(0);
    for (const text of found) {
      expect(summaryWordsIn(text), `${readme}: ${what} must say what is sent, field by field:\n${text}`).toEqual([]);
    }
  });

  it('C4: an added key is collected, a README without it is refused, a summary word is found', () => {
    const tsSource = [
      '    const body: Record<string, unknown> = {',
      '      schemaVersion: VERSION,',
      "      'sensorToken': indicator.sensorToken,",
      '    };',
      '    if (this.packageVersion) body.packageVersion = this.packageVersion;',
      "    body['region'] = indicator.region;",
      '    if (body.packageVersion === undefined) return;',
    ].join('\n');
    expect(relayBodyKeys(tsSource, 'typescript')).toEqual(['schemaVersion', 'sensorToken', 'packageVersion', 'region']);

    const pySource = [
      '        body = {',
      '            "schemaVersion": VERSION,',
      '            "sensorToken": indicator.sensor_token,',
      '        }',
      '        if self._package_version:',
      '            body["packageVersion"] = self._package_version',
      '        body["region"] = indicator.region',
    ].join('\n');
    expect(relayBodyKeys(pySource, 'python')).toEqual(['schemaVersion', 'sensorToken', 'packageVersion', 'region']);

    expect(() => relayBodyKeys('const body = {\n  ...indicator,\n};\n', 'typescript')).toThrow(/spreads/);
    expect(() => relayBodyKeys('body = {\n    **fields,\n}\n', 'python')).toThrow(/spreads/);
    expect(() => relayBodyKeys('const payload = {};\n', 'typescript')).toThrow(/no `body = \{` literal/);

    const section = [
      '## Causal-denial telemetry (opt-in)',
      '',
      'Its fields are `schemaVersion`, `sensorToken` and, when set, `packageVersion`.',
      '',
      '```typescript',
      'relay: { region: `eu` } // `region`',
      '```',
    ].join('\n');
    const keys = ['schemaVersion', 'sensorToken', 'packageVersion', 'region'];
    expect(keysNotNamed(section, keys)).toEqual(['region']);
    expect(keysNotNamed(`${section}\n\nIt also carries \`region\`.`, keys)).toEqual([]);
    expect(keysNotNamed(section.replace('`sensorToken`', 'sensorToken'), keys)).toEqual(['sensorToken', 'region']);

    expect(summaryWordsIn('only an Anonymized indicator, which identifies no\none')).toEqual([
      'anonymized',
      'identifies no one',
    ]);
    expect(summaryWordsIn('only a shared indicator is uploaded')).toEqual([]);
  });
});
