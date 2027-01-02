import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Files the Markdown puts under the home directory's AIM folder
 * (`~/.aim/<something>`, `$HOME/.aim/<something>`, `%USERPROFILE%\.aim\...`)
 * are files the source of at least one SDK names. The test only reads files:
 * it never imports or runs SDK code and writes nothing to the real home
 * directory. A segment that is a placeholder (`<name>`, `{name}`, a shell
 * variable) is a wildcard and is not checked. KNOWN_GAPS lists the mismatches
 * the tree holds today (Markdown file, line, path), so the list can only shrink.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const SKIP_DIRS = new Set(['node_modules', '.venv', 'venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__']);
const SDK_SOURCE_DIRS = ['sdk/python', 'sdk/java/src/main', 'sdk/typescript/src'];
const SDK_SOURCE_EXT = /\.(py|java|ts|tsx|js|mjs|cjs|kt|properties|json|ya?ml)$/;
const TEST_DIR_NAMES = new Set(['tests', 'test', '__tests__', 'examples', 'docs']);

function walk(dir: string, accept: (name: string, isDir: boolean) => boolean, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const p = join(dir, name);
    const isDir = statSync(p).isDirectory();
    if (!accept(name, isDir)) continue;
    if (isDir) walk(p, accept, out);
    else out.push(p);
  }
  return out;
}

const markdownFiles = () => walk(ROOT, (n, d) => d || /\.(md|markdown)$/i.test(n));

function sdkSourceText(): string {
  const parts: string[] = [];
  for (const d of SDK_SOURCE_DIRS) {
    const base = join(ROOT, d);
    const files = walk(
      base,
      (n, isDir) =>
        isDir ? !TEST_DIR_NAMES.has(n) && !n.endsWith('.egg-info') : SDK_SOURCE_EXT.test(n) && !/^test_|\.test\.|\.spec\./.test(n) && n !== 'package.json' && n !== 'package-lock.json',
    );
    for (const f of files) parts.push(readFileSync(f, 'utf8'));
  }
  return parts.join('\n');
}

const HOME = String.raw`(?:~|\$\{?HOME\}?|\$\{?USERPROFILE\}?|%USERPROFILE%|%HOMEPATH%|\$env:USERPROFILE|\$env:HOME)`;
const HOME_AIM = new RegExp(String.raw`(?<![\w.\-/])${HOME}[\\/]+\.aim((?:[\\/]+[^\s\`"'|,;()\[\]]+)+)`, 'g');

export interface Found {
  line: number;
  path: string;
  segments: string[];
}

const isWildcard = (s: string) => /^(?:<[^>]*>|\{[^}]*\}|\$\{?\w+\}?|%\w+%|\*)$/.test(s);

/** Paths a Markdown text writes under the home directory's AIM folder. */
export function findHomeAimPaths(text: string): Found[] {
  const out: Found[] = [];
  text.split(/\r?\n/).forEach((line, i) => {
    for (const m of line.matchAll(HOME_AIM)) {
      const rest = m[1].replace(/[.:!?>]+$/, '');
      const segments = rest.split(/[\\/]+/).filter((s) => s.length > 0);
      if (segments.length === 0) continue;
      out.push({ line: i + 1, path: `~/.aim/${segments.join('/')}`, segments });
    }
  });
  return out;
}

/** Fixed pieces of a segment: the text around placeholders. Empty for a pure wildcard. */
function fixedPieces(segment: string): string[] {
  if (isWildcard(segment)) return [];
  return segment.split(/<[^>]*>|\{[^}]*\}|\$\{?\w+\}?|\*/).filter((p) => p.length > 0);
}

/** Pieces of the path no SDK source names. */
export function unnamedPieces(f: Found, source: string): string[] {
  return f.segments.flatMap(fixedPieces).filter((p) => !source.includes(p));
}

describe('Markdown home dir files: reader', () => {
  it('collects tilde, $HOME and Windows-style paths with their line', () => {
    const t = 'x\nsee `~/.aim/a.json`.\n$HOME/.aim/agents/<name>.json and %USERPROFILE%\\.aim\\b.json\n';
    expect(findHomeAimPaths(t).map((f) => [f.line, f.path])).toEqual([
      [2, '~/.aim/a.json'],
      [3, '~/.aim/agents/<name>.json'],
      [3, '~/.aim/b.json'],
    ]);
  });
  it('ignores the folder alone and other folders', () => {
    expect(findHomeAimPaths('~/.aim\n~/.aim/\n/app/.aim/x.json\n~/.aimx/y\n')).toEqual([]);
  });
  it('treats placeholders as wildcards', () => {
    expect(fixedPieces('<name>')).toEqual([]);
    expect(fixedPieces('{name}')).toEqual([]);
    expect(fixedPieces('$NAME')).toEqual([]);
    expect(fixedPieces('<name>.json')).toEqual(['.json']);
  });
  it('reports a piece the source does not name', () => {
    const f = findHomeAimPaths('~/.aim/known.json ~/.aim/nope.json')[0];
    expect(unnamedPieces(f, 'x = "known.json"')).toEqual([]);
    expect(unnamedPieces(findHomeAimPaths('~/.aim/nope.json')[0], 'x = "known.json"')).toEqual(['nope.json']);
  });
});

interface Gap {
  file: string;
  line: number;
  path: string;
  reason: string;
}

const KNOWN_GAPS: Gap[] = [
  { file: 'docs/examples/database-agent.md', line: 103, path: '~/.aim/agents/database-agent.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'docs/examples/flight-tracker.md', line: 35, path: '~/.aim/agents/flight-tracker.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'docs/examples/weather-agent.md', line: 32, path: '~/.aim/agents/weather-agent.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'docs/integrations/crewai.md', line: 99, path: '~/.aim/agents/research-crew.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'docs/integrations/crewai.md', line: 624, path: '~/.aim/agents/research-crew.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'docs/sdk/authentication.md', line: 432, path: '~/.aim/agents/production-agent.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'docs/sdk/authentication.md', line: 439, path: '~/.aim/agents/production-agent.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'sdk/python/CHANGELOG.md', line: 929, path: '~/.aim/agents/______evil-py.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
  { file: 'sdk/typescript/CHANGELOG.md', line: 1033, path: '~/.aim/agents/______evil.json', reason: 'the page names an agent file by a concrete agent name; no SDK source names that file name' },
];

const key = (file: string, line: number, path: string) => `${file}:${line}:${path}`;

describe('Markdown home dir files: repository', () => {
  const source = sdkSourceText();
  const all: { file: string; line: number; path: string }[] = [];
  const actual: { file: string; line: number; path: string }[] = [];
  for (const p of markdownFiles()) {
    const file = relative(ROOT, p).split(sep).join('/');
    for (const f of findHomeAimPaths(readFileSync(p, 'utf8'))) {
      all.push({ file, line: f.line, path: f.path });
      if (unnamedPieces(f, source).length > 0) actual.push({ file, line: f.line, path: f.path });
    }
  }

  it('collects at least one path under ~/.aim from the Markdown', () => {
    expect(all.length).toBeGreaterThan(0);
  });

  it('has every mismatch listed with a reason', () => {
    const known = new Set(KNOWN_GAPS.map((g) => key(g.file, g.line, g.path)));
    expect(actual.filter((a) => !known.has(key(a.file, a.line, a.path)))).toEqual([]);
  });

  it('lists no entry that has stopped matching', () => {
    const found = new Set(actual.map((a) => key(a.file, a.line, a.path)));
    expect(KNOWN_GAPS.filter((g) => !found.has(key(g.file, g.line, g.path)))).toEqual([]);
  });

  it('gives every listed gap a reason', () => {
    expect(KNOWN_GAPS.every((g) => g.reason.length > 0)).toBe(true);
  });
});
