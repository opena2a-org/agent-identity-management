import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every install command or coordinate the product itself shows a user names a
 * package, extra and version the manifests of this repository define: the
 * hints the SDKs print (`pip install "aim-sdk[pqc]"`), the text the backend
 * returns (the generated SDK instructions' `<dependency>` block) and the
 * snippets the web app displays (`npm install @opena2a/aim-sdk`). A hint that
 * names a package or an extra that does not exist costs a new user their first
 * minutes.
 *
 * Read as text, and only read: the non-test source under sdk/python,
 * sdk/typescript/src, sdk/java/src/main, apps/backend and apps/web, that is
 * every .py, .ts, .tsx, .js, .jsx, .mjs, .cjs, .go and .java file found by
 * walking those folders, with installed packages, build output, virtual
 * environments and test files (test folders, testdata, *_test.go, *.test.*,
 * *.spec.*, test_*.py, conftest.py, Go test-helper packages, test runner
 * configs) left out. Comments are blanked out first, so what is read is the
 * string literals (Python docstrings among them), the JSX text and the code;
 * the walk uses the file system alone, so the test runs no program, no git,
 * and needs nothing but Node.
 *
 * Manifests: sdk/python/setup.py (the Python package's name, its
 * extras_require keys, and its version, from sdk/python/VERSION when setup.py
 * reads it from there), sdk/java/pom.xml (the Java SDK's groupId, artifactId and
 * version) and every package.json in the repository outside installed packages
 * and build output (each one's name and version).
 *
 * Collected and judged:
 *
 *   1. pip. Every requirement after `pip install` / `pip3 install`, flags
 *      skipped (with the argument of -e, -r, -c and the like), paths left out.
 *      When its name, normalised as pip does, is the Python package's own or
 *      starts with it and a dash, the name must be the package's, each extra
 *      in [brackets] must be a key of extras_require, and an `==` pin must
 *      equal the manifest's version.
 *   2. npm. Every package after `npm install`, `npm i`, `npm add`, `yarn add`,
 *      `pnpm add` or `pnpm install`, flags skipped and an @version suffix split
 *      off. A package in the @opena2a scope must be the name of a package.json
 *      here or stand on PUBLISHED_ELSEWHERE; a version shown for a package of
 *      this repository must equal that manifest's version.
 *   3. Maven and Gradle. Every `<dependency>` block, every Gradle dependency
 *      string group:artifact[:version] after a configuration such as
 *      `implementation`, and every `-Dartifact=` coordinate. When its groupId or
 *      artifactId is the Java SDK's own, both must equal sdk/java/pom.xml's, and
 *      a literal version must equal the pom's. A version the code builds at run
 *      time (`" + version + "`, `${...}`) is not judged.
 *
 * The version rule is that of tests/docs-root-tests-apps-install-coordinates.test.ts
 * (task 3004): a version that is shown must equal the manifest's. A package
 * whose manifest is not in this repository (third-party packages such as
 * `mcp` or `@noble/post-quantum`) is not judged. `npx` runs are not install
 * commands and are left alone.
 *
 * KNOWN_GAPS lists what failed when this test was added, each entry with the
 * file, the coordinate as shown and one line saying why. An unlisted mismatch
 * fails the test, and so does a listed entry that no longer is a mismatch, so
 * the list stays true. Entries are keyed by file and coordinate, not line, so
 * an edit elsewhere in the file does not move them.
 */

interface KnownGap {
  /** The source file, from the repository root. */
  file: string;
  /** The coordinate as the file shows it. */
  shown: string;
  /** One line saying why it does not match a manifest. */
  reason: string;
}

/** Mismatches found today; remove an entry when its file is mended. */
const KNOWN_GAPS: readonly KnownGap[] = [
  // When this test was added every install command or coordinate of this
  // repository's own packages in the source matched its manifest, so the list
  // is empty.
];

/** Packages in the @opena2a scope that no package.json of this repository names, each with why. */
const PUBLISHED_ELSEWHERE: Readonly<Record<string, string>> = {
  '@opena2a/aim-core':
    'local mode; built and published from packages/aim-core of opena2a-org/opena2a ' +
    '(docs/verifying-packages.md names its release workflow there)',
};

const NPM_SCOPE = '@opena2a/';

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SOURCE_ROOTS = ['sdk/python', 'sdk/typescript/src', 'sdk/java/src/main', 'apps/backend', 'apps/web'];
const SETUP_PY = 'sdk/python/setup.py';
const POM = 'sdk/java/pom.xml';

// ---------------------------------------------------------------------------
// Which files are read
// ---------------------------------------------------------------------------

const SOURCE_FILE = /\.(py|ts|tsx|js|jsx|mjs|cjs|go|java)$/;

/** Folders of installed packages, build output and environments, never walked. */
const LEFT_OUT_DIRS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  '.next',
  '.turbo',
  'coverage',
  'target',
  '.venv',
  'venv',
  '__pycache__',
  '.pytest_cache',
  '.mypy_cache',
  '.ruff_cache',
  '.git',
]);

/** Folders that hold tests or their fixtures. */
const TEST_DIRS = new Set(['test', 'tests', '__tests__', '__mocks__', 'testdata', 'e2e', 'fixtures']);

/** Whether a path, from the repository root, is a test file or lies in a test folder. */
export function isTestPath(path: string): boolean {
  const parts = path.split('/');
  const base = parts[parts.length - 1];
  const dirs = parts.slice(0, -1);
  if (dirs.some((d) => TEST_DIRS.has(d))) return true;
  // Go test-helper packages: httptest-style folders such as smtptest or vaultkvtest.
  if (base.endsWith('.go') && dirs.length > 0 && /test$/.test(dirs[dirs.length - 1])) return true;
  return (
    /_test\.go$/.test(base) ||
    /^test_helpers?\.go$/.test(base) ||
    /\.(test|spec)\.[cm]?[jt]sx?$/.test(base) ||
    /^test_.*\.py$/.test(base) ||
    /_test\.py$/.test(base) ||
    base === 'conftest.py' ||
    /^(vitest|jest|playwright)\.(config|setup)\.[cm]?[jt]s$/.test(base)
  );
}

/** Whether a path, from the repository root, is one of the source files this test reads. */
export function isReadSource(path: string): boolean {
  const parts = path.split('/');
  if (!SOURCE_ROOTS.some((root) => path.startsWith(`${root}/`))) return false;
  if (parts.some((p) => LEFT_OUT_DIRS.has(p) || p.endsWith('.egg-info'))) return false;
  return SOURCE_FILE.test(path) && !path.endsWith('.d.ts') && !isTestPath(path);
}

/** Every file under a folder of the repository, left-out folders not entered, as sorted root-relative paths. */
function walk(relDir: string): string[] {
  const abs = join(REPO_ROOT, relDir);
  if (!existsSync(abs)) return [];
  const out: string[] = [];
  for (const entry of readdirSync(abs, { withFileTypes: true })) {
    const rel = relDir === '' ? entry.name : `${relDir}/${entry.name}`;
    if (entry.isDirectory()) {
      if (LEFT_OUT_DIRS.has(entry.name) || entry.name.endsWith('.egg-info')) continue;
      out.push(...walk(rel));
    } else if (entry.isFile()) {
      out.push(rel);
    }
  }
  return out.sort();
}

// ---------------------------------------------------------------------------
// Manifests
// ---------------------------------------------------------------------------

export interface PythonPackage {
  name: string;
  version: string;
  extras: string[];
}

export interface MavenProject {
  groupId: string;
  artifactId: string;
  version: string;
}

export interface NpmManifest {
  file: string;
  name: string;
  version: string | undefined;
}

/** PEP 503 normalisation: case folded, runs of -, _ and . made one dash. */
export function normalisePython(name: string): string {
  return name.toLowerCase().replace(/[-_.]+/g, '-');
}

/** The name, version and extras setup.py declares; `versionFile` is the text of a VERSION file beside it. */
export function setupPyPackage(setupPy: string, versionFile: string | undefined): PythonPackage {
  const code = blankComments(setupPy, 'py');
  const name = code.match(/\bname\s*=\s*["']([^"']+)["']/)?.[1];
  if (!name) throw new Error('setup.py has no literal name=');
  const literalVersion = code.match(/\bversion\s*=\s*["']([^"']+)["']/)?.[1];
  const version = literalVersion ?? versionFile?.trim();
  if (!version) throw new Error('setup.py has no literal version= and there is no VERSION file');
  const start = code.search(/\bextras_require\s*=\s*\{/);
  const extras: string[] = [];
  if (start >= 0) {
    const open = code.indexOf('{', start);
    let depth = 0;
    let end = open;
    for (let i = open; i < code.length; i++) {
      if ('{[('.includes(code[i])) depth++;
      else if ('}])'.includes(code[i])) depth--;
      if (depth === 0) {
        end = i;
        break;
      }
    }
    // Keys at the top level of the dict only: depth 1 inside it.
    let d = 0;
    const body = code.slice(open, end + 1);
    for (let i = 0; i < body.length; i++) {
      const c = body[i];
      if ('{[('.includes(c)) d++;
      else if ('}])'.includes(c)) d--;
      else if (c === '"' || c === "'") {
        const m = body.slice(i).match(/^(["'])([A-Za-z0-9._-]+)\1\s*:/);
        if (m && d === 1) extras.push(m[2]);
        const close = body.indexOf(c, i + 1);
        if (close > i) i = close;
      }
    }
  }
  return { name, version, extras };
}

/** The project's own groupId, artifactId and version from a pom.xml's text. */
export function pomProject(xml: string): MavenProject {
  const own = xml
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/<parent>[\s\S]*?<\/parent>/g, '')
    .replace(/<dependencyManagement>[\s\S]*?<\/dependencyManagement>/g, '')
    .replace(/<dependencies>[\s\S]*?<\/dependencies>/g, '')
    .replace(/<build>[\s\S]*?<\/build>/g, '')
    .replace(/<profiles>[\s\S]*?<\/profiles>/g, '')
    .replace(/<reporting>[\s\S]*?<\/reporting>/g, '');
  const tag = (name: string): string => {
    const m = own.match(new RegExp(`<${name}>\\s*([^<]*?)\\s*</${name}>`));
    if (!m) throw new Error(`pom.xml has no project <${name}>`);
    return m[1];
  };
  return { groupId: tag('groupId'), artifactId: tag('artifactId'), version: tag('version') };
}

/** Every package.json in the repository outside installed packages and build output, with a name. */
function npmManifests(): NpmManifest[] {
  return walk('')
    .filter((p) => p === 'package.json' || p.endsWith('/package.json'))
    .flatMap((file) => {
      const json = JSON.parse(readFileSync(join(REPO_ROOT, file), 'utf8')) as {
        name?: unknown;
        version?: unknown;
      };
      if (typeof json.name !== 'string') return [];
      return [{ file, name: json.name, version: typeof json.version === 'string' ? json.version : undefined }];
    });
}

// ---------------------------------------------------------------------------
// Comments out, strings and displayed text kept
// ---------------------------------------------------------------------------

export type Lang = 'py' | 'go' | 'java' | 'js';

export function langOf(path: string): Lang {
  if (path.endsWith('.py')) return 'py';
  if (path.endsWith('.go')) return 'go';
  if (path.endsWith('.java')) return 'java';
  return 'js';
}

/**
 * The text with every comment's characters made spaces (newlines kept, so
 * offsets and lines stay), and string literals, Python docstrings, JSX text and
 * code left as they are. A small lexer: it knows each language's quotes, its
 * escapes and its comment marks, and no more.
 */
export function blankComments(text: string, lang: Lang): string {
  const out = text.split('');
  const blank = (from: number, to: number): void => {
    for (let k = from; k < to; k++) if (out[k] !== '\n') out[k] = ' ';
  };
  const n = text.length;
  let i = 0;
  while (i < n) {
    const c = text[i];
    const two = text.slice(i, i + 2);
    const three = text.slice(i, i + 3);
    // Comments.
    if (lang === 'py' && c === '#') {
      const end = text.indexOf('\n', i);
      blank(i, end < 0 ? n : end);
      i = end < 0 ? n : end;
      continue;
    }
    if (lang !== 'py' && two === '//') {
      const end = text.indexOf('\n', i);
      blank(i, end < 0 ? n : end);
      i = end < 0 ? n : end;
      continue;
    }
    if (lang !== 'py' && two === '/*') {
      const end = text.indexOf('*/', i + 2);
      const stop = end < 0 ? n : end + 2;
      blank(i, stop);
      i = stop;
      continue;
    }
    // Triple-quoted strings: Python's both quotes, Java's text blocks.
    if ((lang === 'py' && (three === '"""' || three === "'''")) || (lang === 'java' && three === '"""')) {
      let j = i + 3;
      while (j < n && text.slice(j, j + 3) !== three) j += text[j] === '\\' ? 2 : 1;
      i = Math.min(n, j + 3);
      continue;
    }
    // Multi-line strings: JS template literals (escapes) and Go raw strings (none).
    if (c === '`' && (lang === 'js' || lang === 'go')) {
      let j = i + 1;
      while (j < n && text[j] !== '`') j += lang === 'js' && text[j] === '\\' ? 2 : 1;
      i = Math.min(n, j + 1);
      continue;
    }
    // One-line strings and character literals.
    if (c === '"' || c === "'") {
      let j = i + 1;
      while (j < n && text[j] !== c && text[j] !== '\n') j += text[j] === '\\' ? 2 : 1;
      i = Math.min(n, j + 1);
      continue;
    }
    i++;
  }
  return out.join('');
}

// ---------------------------------------------------------------------------
// Collection
// ---------------------------------------------------------------------------

export type Coordinate =
  | { kind: 'pip'; line: number; shown: string; name: string; extras: string[]; op: string | undefined; version: string | undefined }
  | { kind: 'npm'; line: number; shown: string; name: string; version: string | undefined }
  | { kind: 'maven'; line: number; shown: string; groupId: string; artifactId: string; version: string | undefined };

function lineAt(text: string, offset: number): number {
  let line = 1;
  for (let k = 0; k < offset; k++) if (text.charCodeAt(k) === 10) line++;
  return line;
}

/** Flags of pip and npm that take the next word as their argument. */
const FLAGS_WITH_ARGUMENT = new Set([
  '-e',
  '--editable',
  '-r',
  '--requirement',
  '-c',
  '--constraint',
  '-t',
  '--target',
  '-i',
  '--index-url',
  '--extra-index-url',
  '-f',
  '--find-links',
  '--prefix',
  '--root',
  '--registry',
  '--tag',
]);

/**
 * What ends a command's word: quotes, code and the markup around it. A `<` ends
 * it only where a tag opens (`</code>`), not in a specifier such as `<=2`.
 */
const WORD_END = /["'`(){}$|;&\\,]|<(?=[/A-Za-z!])/;

/**
 * The words after an install command, up to the end of the command: the end
 * of the line, an escaped newline in a string (`\n`), a shell operator or the
 * close of the string, tag or code span around it. Flags are dropped (with the
 * word a flag takes), and so are paths and archives; the first word that is no
 * package name ends the list.
 */
function commandWords(rest: string): string[] {
  const line = rest.split(/\n|\\n|\\r|&&|\|\|/)[0];
  const words: string[] = [];
  const raw = line.trim().split(/\s+/);
  for (let k = 0; k < raw.length; k++) {
    let word = raw[k].replace(/^["'`]+/, '');
    const cut = word.search(WORD_END);
    const last = cut >= 0;
    if (last) word = word.slice(0, cut);
    word = word.replace(/[.,:!?]+$/, '');
    if (word === '' && !last && raw[k] !== '') continue;
    if (word === '') break;
    if (word.startsWith('-')) {
      if (FLAGS_WITH_ARGUMENT.has(word) && !last) k++;
      if (last) break;
      continue;
    }
    const isPath =
      word.startsWith('.') || word.startsWith('~') || word.includes('/') && !word.startsWith('@') ||
      word.includes('://') || /\.(whl|zip|tgz|tar\.gz)$/.test(word);
    if (!isPath) words.push(word);
    if (last) break;
  }
  return words;
}

const PIP_COMMAND = /(?<![\w-])pip3?\s+install(?![\w-])/g;
const NPM_COMMAND = /(?<![\w-])(?:npm\s+(?:install|i|add)|yarn\s+(?:global\s+)?add|pnpm\s+(?:add|install|i))(?![\w-])/g;
const PIP_REQUIREMENT = /^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)(?:\[([^\]]*)\])?(?:(===|==|~=|!=|<=|>=|<|>)(.+))?$/;
const NPM_PACKAGE = /^(?:@[a-z0-9][a-z0-9._~-]*\/)?[a-z0-9][a-z0-9._~-]*(?:@.+)?$/i;

/** Split `name@version` or `@scope/name@version` into its name and version. */
export function splitVersion(spec: string): { name: string; version: string | undefined } {
  const at = spec.indexOf('@', spec.startsWith('@') ? 1 : 0);
  if (at <= 0) return { name: spec, version: undefined };
  return { name: spec.slice(0, at), version: spec.slice(at + 1) };
}

const GRADLE_CONFIGURATIONS =
  'implementation|api|compileOnly|runtimeOnly|testImplementation|testCompileOnly|testRuntimeOnly|' +
  'annotationProcessor|kapt|compile|testCompile|runtime|testRuntime|classpath';

/** Every install command's package and every Maven or Gradle coordinate in a source file's text. */
export function coordinates(source: string, lang: Lang): Coordinate[] {
  const text = blankComments(source, lang);
  const out: Coordinate[] = [];
  for (const m of text.matchAll(PIP_COMMAND)) {
    const at = (m.index ?? 0) + m[0].length;
    for (const word of commandWords(text.slice(at))) {
      const r = word.match(PIP_REQUIREMENT);
      if (!r) break;
      out.push({
        kind: 'pip',
        line: lineAt(text, m.index ?? 0),
        shown: word,
        name: r[1],
        extras: r[2] === undefined ? [] : r[2].split(',').map((e) => e.trim()).filter((e) => e !== ''),
        op: r[3],
        version: r[4],
      });
    }
  }
  for (const m of text.matchAll(NPM_COMMAND)) {
    const at = (m.index ?? 0) + m[0].length;
    for (const word of commandWords(text.slice(at))) {
      if (!NPM_PACKAGE.test(word)) break;
      const { name, version } = splitVersion(word);
      out.push({ kind: 'npm', line: lineAt(text, m.index ?? 0), shown: word, name, version });
    }
  }
  for (const m of text.matchAll(/<dependency>([\s\S]*?)<\/dependency>/g)) {
    const tag = (name: string): string | undefined =>
      m[1].match(new RegExp(`<${name}>\\s*([^<]*?)\\s*</${name}>`))?.[1];
    const groupId = tag('groupId') ?? '';
    const artifactId = tag('artifactId') ?? '';
    const version = tag('version');
    out.push({
      kind: 'maven',
      line: lineAt(text, m.index ?? 0),
      shown: [groupId, artifactId, version].filter((s) => s !== undefined).join(':'),
      groupId,
      artifactId,
      version,
    });
  }
  const gradle = new RegExp(
    `(?:(?<![\\w.])(?:${GRADLE_CONFIGURATIONS})\\s*\\(?\\s*|-Dartifact=)\\\\?(["']?)([\\w.-]+):([\\w.-]+)(?::([^:"'\\s\\\\)]+))?`,
    'g',
  );
  for (const m of text.matchAll(gradle)) {
    if (!m[1] && !m[0].includes('-Dartifact=')) continue;
    out.push({
      kind: 'maven',
      line: lineAt(text, m.index ?? 0),
      shown: [m[2], m[3], m[4]].filter((s) => s !== undefined).join(':'),
      groupId: m[2],
      artifactId: m[3],
      version: m[4],
    });
  }
  return out.sort((a, b) => a.line - b.line);
}

// ---------------------------------------------------------------------------
// Judging
// ---------------------------------------------------------------------------

export interface Manifests {
  python: PythonPackage;
  pom: MavenProject;
  npm: readonly NpmManifest[];
}

/** Whether a coordinate names a package whose manifest is in this repository. */
export function isOwn(c: Coordinate, m: Manifests): boolean {
  if (c.kind === 'pip') {
    const own = normalisePython(m.python.name);
    const name = normalisePython(c.name);
    return name === own || name.startsWith(`${own}-`);
  }
  if (c.kind === 'npm') return c.name.startsWith(NPM_SCOPE) || m.npm.some((p) => p.name === c.name);
  return c.groupId === m.pom.groupId || c.artifactId === m.pom.artifactId;
}

/** A version the code builds when it runs, not one the text states. */
const COMPUTED_VERSION = /["'+$`{}\\]|^\s*$/;

/** Why a coordinate of this repository's own packages does not match its manifest, or undefined when it does. */
export function mismatch(c: Coordinate, m: Manifests): string | undefined {
  if (!isOwn(c, m)) return undefined;
  if (c.kind === 'pip') {
    const p = m.python;
    if (normalisePython(c.name) !== normalisePython(p.name)) {
      return `${SETUP_PY} names the package ${p.name}, not ${c.name}`;
    }
    const missing = c.extras.filter((e) => !p.extras.some((x) => normalisePython(x) === normalisePython(e)));
    if (missing.length > 0) {
      return `${SETUP_PY} declares no extra ${missing.join(', ')} (extras: ${p.extras.join(', ')})`;
    }
    if ((c.op === '==' || c.op === '===') && c.version !== undefined && c.version !== p.version) {
      return `${SETUP_PY} is ${p.name} ${p.version}`;
    }
    return undefined;
  }
  if (c.kind === 'npm') {
    const manifest = m.npm.find((p) => p.name === c.name);
    if (!manifest) {
      if (PUBLISHED_ELSEWHERE[c.name] !== undefined) return undefined;
      return `no package.json in this repository is named ${c.name}`;
    }
    if (c.version !== undefined && c.version !== manifest.version) {
      return `${manifest.file} is ${manifest.name}@${manifest.version ?? '(no version)'}`;
    }
    return undefined;
  }
  const own = `${m.pom.groupId}:${m.pom.artifactId}:${m.pom.version}`;
  if (c.groupId !== m.pom.groupId || c.artifactId !== m.pom.artifactId) return `${POM} is ${own}`;
  if (c.version !== undefined && !COMPUTED_VERSION.test(c.version) && c.version !== m.pom.version) {
    return `${POM} is ${own}`;
  }
  return undefined;
}

export interface Finding {
  file: string;
  line: number;
  shown: string;
  why: string;
}

/** The coordinates of the given files, how many are this repository's own, and the mismatches. */
export function judgeFiles(
  files: ReadonlyArray<{ file: string; text: string }>,
  m: Manifests,
): { found: Array<Coordinate & { file: string }>; own: number; findings: Finding[] } {
  const found: Array<Coordinate & { file: string }> = [];
  const findings: Finding[] = [];
  let own = 0;
  for (const { file, text } of files) {
    for (const c of coordinates(text, langOf(file))) {
      found.push({ ...c, file });
      if (isOwn(c, m)) own++;
      const why = mismatch(c, m);
      if (why !== undefined) findings.push({ file, line: c.line, shown: c.shown, why });
    }
  }
  return { found, own, findings };
}

const key = (g: { file: string; shown: string }): string => `${g.file}: ${g.shown}`;

/** The findings no entry lists, and the entries no finding matches any more. */
export function compareWithList(
  findings: readonly Finding[],
  known: readonly KnownGap[],
): { unlisted: string[]; stale: string[] } {
  const listed = new Set(known.map(key));
  const found = new Set(findings.map(key));
  return {
    unlisted: findings.filter((f) => !listed.has(key(f))).map((f) => `${f.file}:${f.line}: ${f.shown} (${f.why})`),
    stale: known.filter((g) => !found.has(key(g))).map((g) => `${key(g)} (listed as: ${g.reason})`),
  };
}

// ---------------------------------------------------------------------------
// The test
// ---------------------------------------------------------------------------

describe('install commands and coordinates the SDKs, backend and web app show', () => {
  const versionFile = join(REPO_ROOT, 'sdk/python/VERSION');
  const manifests: Manifests = {
    python: setupPyPackage(
      readFileSync(join(REPO_ROOT, SETUP_PY), 'utf8'),
      existsSync(versionFile) ? readFileSync(versionFile, 'utf8') : undefined,
    ),
    pom: pomProject(readFileSync(join(REPO_ROOT, POM), 'utf8')),
    npm: npmManifests(),
  };
  const files = SOURCE_ROOTS.flatMap(walk).filter(isReadSource);
  const sources = files.map((file) => ({ file, text: readFileSync(join(REPO_ROOT, file), 'utf8') }));
  const judged = judgeFiles(sources, manifests);

  it('reads the non-test source of every folder and the Python, Java and npm manifests', () => {
    for (const root of SOURCE_ROOTS) expect(files.some((f) => f.startsWith(`${root}/`)), root).toBe(true);
    expect(files.filter((f) => isTestPath(f))).toEqual([]);
    expect(files.filter((f) => f.split('/').some((p) => LEFT_OUT_DIRS.has(p) || p.endsWith('.egg-info')))).toEqual([]);
    expect(manifests.python.name).toBe('aim-sdk');
    expect(manifests.python.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(manifests.python.extras).toEqual(expect.arrayContaining(['rich', 'pqc', 'mcp']));
    expect(manifests.pom.artifactId).toBe('aim-sdk');
    expect(manifests.pom.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(manifests.npm.map((p) => p.name)).toContain('@opena2a/aim-sdk');
    expect(manifests.npm.some((p) => p.file.split('/').includes('node_modules'))).toBe(false);
    console.log(
      `source-install-coordinates: ${files.length} files, ${judged.found.length} install coordinates ` +
        `(${judged.own} of this repository's packages) checked, ${KNOWN_GAPS.length} listed`,
    );
  });

  it('finds install coordinates in the source, this repository\'s own packages among them', () => {
    expect(judged.found.length).toBeGreaterThan(0);
    expect(judged.own).toBeGreaterThan(0);
    const kinds = new Set(judged.found.filter((c) => isOwn(c, manifests)).map((c) => c.kind));
    expect([...kinds].sort()).toEqual(['maven', 'npm', 'pip']);
  });

  it('leaves out test files, installed packages and build output', () => {
    expect(
      [
        'sdk/python/aim_sdk/crypto/pqc.py',
        'sdk/python/tests/test_cli.py',
        'sdk/python/test_sdk_comprehensive.py',
        'sdk/python/aim_sdk.egg-info/setup.py',
        'sdk/python/.venv/lib/x.py',
        'sdk/typescript/src/crypto/pqc.ts',
        'sdk/typescript/src/crypto/agent-request.test.ts',
        'sdk/typescript/src/types.d.ts',
        'sdk/typescript/tests/x.ts',
        'sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java',
        'sdk/java/src/test/java/org/opena2a/aim/AIMClientTest.java',
        'apps/backend/internal/interfaces/http/handlers/sdk_handler.go',
        'apps/backend/internal/interfaces/http/handlers/sdk_handler_test.go',
        'apps/backend/internal/infrastructure/email/smtptest/server.go',
        'apps/backend/cmd/server/testdata/webhook_signature_example.py',
        'apps/web/lib/sdk-tabs.ts',
        'apps/web/node_modules/pkg/index.js',
        'apps/web/.next/server/page.js',
        'apps/web/routing.test.ts',
        'apps/web/vitest.config.ts',
        'apps/web/app/dashboard/sdk/page.tsx',
        'apps/web/README.md',
        'docs/demo/browser/app.js',
      ].filter(isReadSource),
    ).toEqual([
      'sdk/python/aim_sdk/crypto/pqc.py',
      'sdk/typescript/src/crypto/pqc.ts',
      'sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java',
      'apps/backend/internal/interfaces/http/handlers/sdk_handler.go',
      'apps/web/lib/sdk-tabs.ts',
      'apps/web/app/dashboard/sdk/page.tsx',
    ]);
  });

  it('reads strings, docstrings and JSX text, and leaves comments out', () => {
    const py = [
      '"""Install: pip install aim-sdk[pqc]"""',
      '# pip install aim-sdk[commented]',
      'msg = "Install with: pip install mcp"  # pip install aim-sdk[trailing]',
      "x = '#'; y = 'pip install \"aim-sdk[rich]\"'",
    ].join('\n');
    expect(coordinates(py, 'py').map((c) => [c.line, c.shown])).toEqual([
      [1, 'aim-sdk[pqc]'],
      [3, 'mcp'],
      [4, 'aim-sdk[rich]'],
    ]);
    const go = [
      '// pip install aim-sdk[commented]',
      'return `## Install',
      '// pip install aim-sdk[inraw]',
      '` + "```bash\\n   pip install -e .\\n   ```" + `',
      '` + "<dependency>\\n <groupId>org.opena2a</groupId>\\n <artifactId>aim-sdk</artifactId>\\n <version>" + version + "</version>\\n</dependency>"',
      '/* npm install @opena2a/commented */',
    ].join('\n');
    expect(coordinates(go, 'go').map((c) => [c.line, c.kind, c.shown])).toEqual([
      [3, 'pip', 'aim-sdk[inraw]'],
      [5, 'maven', 'org.opena2a:aim-sdk:" + version + "'],
    ]);
    const tsx = [
      '{/* pip install aim-sdk[commented] */}',
      'The supported path is <code className="font-mono">pip install aim-sdk</code>.',
      "install: (o) => (o ? `pip install aim-sdk && aim-sdk login --url ${o}` : 'pip install \"aim-sdk[rich]\" && x'),",
      "install: () => 'npm install --save-exact @opena2a/aim-sdk@1.4.0 express',",
      "'Install it with: npm install @noble/post-quantum'",
      'implementation("org.opena2a:aim-sdk:1.0.0")',
      'mvn dependency:get -Dartifact=org.opena2a:aim-sdk:9.9.9',
      'Run `pip install aim-sdk` or `yarn add @opena2a/aim-sdk`.',
    ].join('\n');
    expect(coordinates(tsx, 'js').map((c) => [c.line, c.kind, c.shown])).toEqual([
      [2, 'pip', 'aim-sdk'],
      [3, 'pip', 'aim-sdk'],
      [3, 'pip', 'aim-sdk[rich]'],
      [4, 'npm', '@opena2a/aim-sdk@1.4.0'],
      [4, 'npm', 'express'],
      [5, 'npm', '@noble/post-quantum'],
      [6, 'maven', 'org.opena2a:aim-sdk:1.0.0'],
      [7, 'maven', 'org.opena2a:aim-sdk:9.9.9'],
      [8, 'pip', 'aim-sdk'],
      [8, 'npm', '@opena2a/aim-sdk'],
    ]);
  });

  it('skips flags, paths and computed words after an install command', () => {
    const py = [
      'print("  3. Extract and install: pip install -e aim-sdk-python/")',
      "raise E(f\"Install with: pip install {' '.join(missing)}\")",
      '"""**MANUAL MODE** (pip install):"""',
      'print("pip install -r requirements.txt ./dist/aim_sdk-2.0.3-py3-none-any.whl")',
      'print("pip install --upgrade aim_sdk==2.0.3 requests>=2")',
    ].join('\n');
    expect(coordinates(py, 'py').map((c) => [c.line, c.shown])).toEqual([
      [5, 'aim_sdk==2.0.3'],
      [5, 'requests>=2'],
    ]);
  });

  it('reports a wrong package, extra, version or coordinate of this repository', () => {
    const { python, pom } = manifests;
    const sdk = manifests.npm.find((p) => p.name === '@opena2a/aim-sdk')!;
    const text = [
      `print("pip install aim-sdk[nope] aim-sdk-python aim-sdk==0.0.0-wrong aim-sdk==${python.version} aim-sdk>=0.1 mcp")`,
      `print("npm install @opena2a/not-a-package @opena2a/aim-sdk@0.0.0-wrong @opena2a/aim-sdk@${sdk.version} @opena2a/aim-core left-pad")`,
      `print("<dependency><groupId>${pom.groupId}</groupId><artifactId>${pom.artifactId}</artifactId><version>0.0.0-wrong</version></dependency>")`,
      `print("<dependency><groupId>com.example</groupId><artifactId>${pom.artifactId}</artifactId></dependency>")`,
      `print("<dependency><groupId>com.example</groupId><artifactId>other</artifactId><version>1</version></dependency>")`,
      `print("implementation('${pom.groupId}:${pom.artifactId}:${pom.version}')")`,
    ].join('\n');
    const made = judgeFiles([{ file: 'sdk/python/aim_sdk/made_up.py', text }], manifests);
    expect(made.found).toHaveLength(15);
    expect(made.own).toBe(12);
    expect(compareWithList(made.findings, []).unlisted.map((u) => u.replace(/ \(.*$/, ''))).toEqual([
      'sdk/python/aim_sdk/made_up.py:1: aim-sdk[nope]',
      'sdk/python/aim_sdk/made_up.py:1: aim-sdk-python',
      'sdk/python/aim_sdk/made_up.py:1: aim-sdk==0.0.0-wrong',
      'sdk/python/aim_sdk/made_up.py:2: @opena2a/not-a-package',
      'sdk/python/aim_sdk/made_up.py:2: @opena2a/aim-sdk@0.0.0-wrong',
      `sdk/python/aim_sdk/made_up.py:3: ${pom.groupId}:${pom.artifactId}:0.0.0-wrong`,
      `sdk/python/aim_sdk/made_up.py:4: com.example:${pom.artifactId}`,
    ]);
  });

  it('fails on an unlisted mismatch and on a listed entry that no longer is one', () => {
    const finding: Finding = {
      file: 'apps/web/lib/made-up.ts',
      line: 3,
      shown: 'aim-sdk[nope]',
      why: 'setup.py declares no extra nope',
    };
    const entry: KnownGap = { file: finding.file, shown: finding.shown, reason: 'no such extra' };
    expect(compareWithList([finding], [entry])).toEqual({ unlisted: [], stale: [] });
    expect(compareWithList([{ ...finding, line: 40 }], [entry])).toEqual({ unlisted: [], stale: [] });
    expect(compareWithList([finding], []).unlisted).toEqual([
      'apps/web/lib/made-up.ts:3: aim-sdk[nope] (setup.py declares no extra nope)',
    ]);
    expect(compareWithList([], [entry]).stale).toEqual([
      'apps/web/lib/made-up.ts: aim-sdk[nope] (listed as: no such extra)',
    ]);
  });

  it('every listed gap names a file that is read, a coordinate and a one-line reason, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(files, key(g)).toContain(g.file);
      expect(g.shown.trim().length, key(g)).toBeGreaterThan(0);
      expect(g.reason.trim().length, key(g)).toBeGreaterThan(0);
      expect(g.reason.includes('\n'), key(g)).toBe(false);
    }
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
  });

  it('every install coordinate the source shows matches a manifest or is a listed gap', () => {
    const { unlisted } = compareWithList(judged.findings, KNOWN_GAPS);
    expect(unlisted, 'install coordinates no manifest names; mend the source or list them in KNOWN_GAPS').toEqual([]);
  });

  it('no listed gap matches a manifest now or has gone', () => {
    const { stale } = compareWithList(judged.findings, KNOWN_GAPS);
    expect(stale, 'listed gaps no longer found; remove or update them in KNOWN_GAPS').toEqual([]);
  });
});
