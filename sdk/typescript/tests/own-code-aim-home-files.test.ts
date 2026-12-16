import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative, resolve, sep } from 'path';

/**
 * Files the repository's own code puts under the home directory's AIM folder
 * are files the SDKs use.
 *
 * The SDKs keep the agent's keys and the sign-in under ~/.aim. The dashboard's
 * text, the backend's messages, the examples and the scripts tell a user where
 * those files are, or read them directly. A name there that no SDK writes or
 * reads sends the user to a file that does not exist.
 * markdown-home-dir-files.test.ts holds this for the Markdown; this test holds
 * it for the code and its messages.
 *
 * What it reads (it only reads; it runs nothing and touches no home directory):
 *
 *   - apps/web: the web app's source, not its tests, not node_modules and not
 *     build output;
 *   - apps/backend: the Go source, not its `_test.go` files;
 *   - examples/, scripts/, tests/ and infrastructure/: every text file.
 *
 * Markdown is left to the other test, and the SDKs' own source is what the
 * names are held against, so neither is read here.
 *
 * In those files it takes every path written literally under the AIM home
 * folder in the forms `~/.aim/<name>`, `$HOME/.aim/<name>` and
 * `${HOME}/.aim/<name>`. The folder alone (`~/.aim`, `~/.aim/`) is not judged.
 * A segment that is a placeholder (`<name>`, `{name}`, `${NAME}`, `$NAME`, `*`)
 * is a wildcard; the fixed text around a placeholder (`.json` in
 * `<agent-name>.json`) is judged.
 *
 * The names the SDKs use are read from the SDKs' source the way
 * markdown-home-dir-files.test.ts reads it (the Python package under
 * sdk/python, sdk/java/src/main and sdk/typescript/src, without their tests
 * and examples): every run of name characters (letters, digits, `_`, `-`,
 * `.`) in that text is a name. Each fixed piece of a path must be one of them.
 *
 * KNOWN_GAPS lists the pieces no SDK uses that the tree holds today (file,
 * line, path, piece, reason). A piece missing from the list fails the test, and
 * so does an entry that no longer matches, so the list can only shrink.
 */

const ROOT = resolve(__dirname, '..', '..', '..');
const SKIP_DIRS = new Set([
  'node_modules', '.venv', 'venv', '.git', 'dist', 'build', '.next', 'out', 'coverage', 'target', '__pycache__',
  '.turbo', '.cache', 'storybook-static', 'playwright-report', 'test-results',
]);

// The SDKs' source, as markdown-home-dir-files.test.ts reads it.
const SDK_SOURCE_DIRS = ['sdk/python', 'sdk/java/src/main', 'sdk/typescript/src'];
const SDK_SOURCE_EXT = /\.(py|java|ts|tsx|js|mjs|cjs|kt|properties|json|ya?ml)$/;
const SDK_TEST_DIR_NAMES = new Set(['tests', 'test', '__tests__', 'examples', 'docs']);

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

function sdkSourceText(): string {
  const parts: string[] = [];
  for (const d of SDK_SOURCE_DIRS) {
    const files = walk(
      join(ROOT, d),
      (n, isDir) =>
        isDir
          ? !SDK_TEST_DIR_NAMES.has(n) && !n.endsWith('.egg-info')
          : SDK_SOURCE_EXT.test(n) && !/^test_|\.test\.|\.spec\./.test(n) && n !== 'package.json' && n !== 'package-lock.json',
    );
    for (const f of files) parts.push(readFileSync(f, 'utf8'));
  }
  return parts.join('\n');
}

/** Every run of name characters in a text: the names an SDK's source holds. */
export function namesIn(text: string): Set<string> {
  const out = new Set<string>();
  for (const m of text.matchAll(/[A-Za-z0-9_.\-]+/g)) {
    if (/[A-Za-z]/.test(m[0])) out.add(m[0]);
  }
  return out;
}

// The repository's own code: what the test judges.
const MARKDOWN = /\.(md|markdown|mdx)$/i;
const WEB_SOURCE_EXT = /\.(ts|tsx|js|jsx|mjs|cjs|json|css|html)$/;
const WEB_TEST_DIR_NAMES = new Set(['tests', 'test', '__tests__', '__mocks__', 'e2e', 'fixtures']);
const WEB_TEST_FILE = /\.(test|spec)\.[^.]+$/;
const LOCK_FILES = new Set(['package-lock.json', 'pnpm-lock.yaml', 'yarn.lock', 'go.sum']);

function ownCodeFiles(): string[] {
  const files: string[] = [];
  files.push(
    ...walk(join(ROOT, 'apps/web'), (n, isDir) =>
      isDir ? !WEB_TEST_DIR_NAMES.has(n) : WEB_SOURCE_EXT.test(n) && !WEB_TEST_FILE.test(n) && !LOCK_FILES.has(n),
    ),
  );
  files.push(...walk(join(ROOT, 'apps/backend'), (n, isDir) => isDir || (n.endsWith('.go') && !n.endsWith('_test.go'))));
  for (const d of ['examples', 'scripts', 'tests', 'infrastructure']) {
    files.push(...walk(join(ROOT, d), (n, isDir) => isDir || (!MARKDOWN.test(n) && !LOCK_FILES.has(n))));
  }
  return files;
}

/** The text of a file, or null for a binary file. */
function readText(p: string): string | null {
  const buf = readFileSync(p);
  if (buf.includes(0)) return null;
  return buf.toString('utf8');
}

const HOME_AIM = /(?<![\w./$])(?:~|\$HOME\b|\$\{HOME\})\/\.aim((?:\/[^\s`"'|,;()[\]\\]+)+)/g;

export interface Found {
  line: number;
  path: string;
  segments: string[];
}

/** Drops a closing brace that has no opening brace before it in the text. */
function dropUnbalancedBraces(s: string): string {
  let out = s;
  const count = (c: string) => out.split(c).length - 1;
  while (out.endsWith('}') && count('}') > count('{')) out = out.slice(0, -1);
  return out;
}

/** Paths a text writes under the home directory's AIM folder, with their line. */
export function findHomeAimPaths(text: string): Found[] {
  const out: Found[] = [];
  text.split(/\r?\n/).forEach((line, i) => {
    for (const m of line.matchAll(HOME_AIM)) {
      let rest = m[1];
      for (;;) {
        const next = dropUnbalancedBraces(rest.replace(/[.:!?>]+$/, ''));
        if (next === rest) break;
        rest = next;
      }
      const segments = rest.split('/').filter((s) => s.length > 0);
      if (segments.length === 0) continue;
      out.push({ line: i + 1, path: `~/.aim/${segments.join('/')}`, segments });
    }
  });
  return out;
}

const PLACEHOLDER = /<[^>]*>|\$\{[^}]*\}|\{[^}]*\}|\$\w+|%\w+%|\*/g;

/** Fixed pieces of a segment: the text around placeholders. Empty for a pure wildcard. */
export function fixedPieces(segment: string): string[] {
  return segment.split(PLACEHOLDER).filter((p) => p.length > 0);
}

/** Pieces of a path that are not names the SDKs use. */
export function unknownPieces(f: Found, sdkNames: Set<string>): string[] {
  return f.segments.flatMap(fixedPieces).filter((p) => !sdkNames.has(p));
}

describe('Own code AIM home files: reader', () => {
  const SAMPLE_SDK = [
    'SDK_CREDENTIALS_FILE = AIM_DIR / "sdk_credentials.json"',
    'creds = Path.home() / ".aim" / "agents" / f"{name}.json"',
  ].join('\n');
  const SAMPLE_CODE = [
    'const hint = "Loads ~/.aim/sdk_credentials.json first";',
    'FILE="${AIM_FILE:-${HOME}/.aim/sdk_credentials.json}"',
    'rm -f $HOME/.aim/agents/${AGENT}.json ~/.aim/agents/<agent-name>.json',
    "cp x ~/.aim/ && ls ~/.aim && echo '~/.aim/nowhere.json'",
    'see /app/.aim/x.json, ~/.aimx/y and foo~/.aim/z.json',
  ].join('\n');

  it('collects the tilde, $HOME and ${HOME} forms with their line', () => {
    expect(findHomeAimPaths(SAMPLE_CODE).map((f) => [f.line, f.path])).toEqual([
      [1, '~/.aim/sdk_credentials.json'],
      [2, '~/.aim/sdk_credentials.json'],
      [3, '~/.aim/agents/${AGENT}.json'],
      [3, '~/.aim/agents/<agent-name>.json'],
      [4, '~/.aim/nowhere.json'],
    ]);
  });

  it('leaves the folder alone and other folders out', () => {
    expect(findHomeAimPaths('~/.aim\n~/.aim/\n"~/.aim/"\n/app/.aim/x.json\n~/.aimx/y\n')).toEqual([]);
  });

  it('treats placeholders as wildcards', () => {
    expect(fixedPieces('<name>')).toEqual([]);
    expect(fixedPieces('{name}')).toEqual([]);
    expect(fixedPieces('${NAME}')).toEqual([]);
    expect(fixedPieces('$NAME')).toEqual([]);
    expect(fixedPieces('<name>.json')).toEqual(['.json']);
    expect(fixedPieces('temp_{name}_creds.json')).toEqual(['temp_', '_creds.json']);
  });

  it('derives names from SDK source and reports the one unknown name', () => {
    const names = namesIn(SAMPLE_SDK);
    expect(names.has('sdk_credentials.json')).toBe(true);
    expect(names.has('agents')).toBe(true);
    expect(names.has('.json')).toBe(true);
    const unknown = findHomeAimPaths(SAMPLE_CODE)
      .map((f) => ({ path: f.path, pieces: unknownPieces(f, names) }))
      .filter((u) => u.pieces.length > 0);
    expect(unknown).toEqual([{ path: '~/.aim/nowhere.json', pieces: ['nowhere.json'] }]);
  });
});

interface Gap {
  file: string;
  line: number;
  path: string;
  piece: string;
  reason: string;
}

const KNOWN_GAPS: Gap[] = [
  {
    file: 'examples/flight-search-agent/prep-stage.sh',
    line: 59,
    path: '~/.aim/temp_validation_creds.encrypted',
    piece: 'temp_validation_creds.encrypted',
    reason: 'the Python SDK names temp_validation_creds.json, and no SDK source writes this .encrypted name out, so the script removes a file no SDK is shown to write',
  },
  {
    file: 'examples/flight-search-agent/reset-demo.sh',
    line: 10,
    path: '~/.aim/agents/flight-search-agent.json',
    piece: 'flight-search-agent.json',
    reason: 'the script names an agent file by a concrete agent name; no SDK source names that file name',
  },
];

const key = (file: string, line: number, path: string, piece: string) => `${file}:${line}:${path}:${piece}`;

describe('Own code AIM home files: repository', () => {
  const sdkNames = namesIn(sdkSourceText());
  const all: { file: string; line: number; path: string }[] = [];
  const actual: { file: string; line: number; path: string; piece: string }[] = [];
  let filesRead = 0;
  for (const p of ownCodeFiles()) {
    const text = readText(p);
    if (text === null) continue;
    filesRead++;
    const file = relative(ROOT, p).split(sep).join('/');
    for (const f of findHomeAimPaths(text)) {
      all.push({ file, line: f.line, path: f.path });
      for (const piece of unknownPieces(f, sdkNames)) actual.push({ file, line: f.line, path: f.path, piece });
    }
  }

  it('reads the own code and derives the SDK names', () => {
    expect(filesRead).toBeGreaterThan(500);
    expect(sdkNames.size).toBeGreaterThan(10000);
    for (const n of ['sdk_credentials.json', 'credentials.json', 'agents', 'capabilities.json', '.json']) {
      expect(sdkNames.has(n), n).toBe(true);
    }
  });

  it('examines at least the paths it held when written', () => {
    expect(all.length).toBeGreaterThanOrEqual(12);
  });

  it('has every name no SDK uses listed with a reason', () => {
    const known = new Set(KNOWN_GAPS.map((g) => key(g.file, g.line, g.path, g.piece)));
    expect(actual.filter((a) => !known.has(key(a.file, a.line, a.path, a.piece)))).toEqual([]);
  });

  it('lists no entry that has stopped matching', () => {
    const found = new Set(actual.map((a) => key(a.file, a.line, a.path, a.piece)));
    expect(KNOWN_GAPS.filter((g) => !found.has(key(g.file, g.line, g.path, g.piece)))).toEqual([]);
  });

  it('gives every listed gap a reason', () => {
    expect(KNOWN_GAPS.every((g) => g.reason.length > 0)).toBe(true);
  });
});
