import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, posix, relative, resolve, sep } from 'path';

/**
 * The Python, Node.js and Java versions the Markdown tells a reader to have,
 * and the runtime images the Dockerfiles and compose files use, meet the
 * minimum the package they belong to declares.
 *
 * Declared minimums (the truth):
 *  - Python: requires-python in a pyproject.toml, python_requires in a
 *    setup.py or setup.cfg (today sdk/python/setup.py);
 *  - Node.js: engines.node of a package.json (today the root and
 *    sdk/typescript); the minimum of a range is the lowest version it admits;
 *  - Java: maven.compiler.release, the compiler plugin's <release>, or
 *    maven.compiler.target / source of a pom.xml (today sdk/java and the
 *    a2a-multi-agent-demo example).
 *
 * Places read:
 *  1. Markdown in the root folder, docs/, sdk/, apps/, examples/,
 *     infrastructure/ and tests/. A statement is "Python 3.9+",
 *     "**Python**: 3.9+", "Python >= 3.9", "Node.js 20 or later",
 *     "Java 17 or higher", "Python 3.8 (minimum)", "requires Node.js 20",
 *     "Node version (need 18+)", "node --version  # Should be 22+". Its
 *     minimum is compared with the nearest enclosing package that declares
 *     one for that language; Markdown outside every such package is compared
 *     with the SDK of the language under sdk/. Change logs (CHANGELOG*.md and
 *     docs/releases/) are left out: they record what other files said, not
 *     what to install.
 *  2. FROM lines of Dockerfiles and image: lines of compose files that use a
 *     python, node, eclipse-temurin, openjdk or maven image with a version
 *     tag. The file is matched to the package whose manifest it copies (a
 *     manifest file, or a folder holding one), else to the nearest package
 *     folder of that language it lives in, not climbing to the repository
 *     root from a subfolder. The image must meet that package's minimum (its
 *     own, or the nearest enclosing declaration, as for Markdown). An image
 *     that matches no package, or whose package has no declared minimum, is
 *     left out and counted; the count is printed.
 *
 * Go is not read here: scripts/check-go-toolchain.sh holds it.
 *
 * KNOWN_GAPS lists the disagreements of the tree when this test was added;
 * an unlisted one fails, a listed one that is gone fails, and so does
 * collecting fewer statements than FLOOR. Files are only read.
 */

type Lang = 'python' | 'node' | 'java';

interface Gap {
  file: string;
  line: number;
  lang: Lang;
  stated: string;
  declared: string;
}

/** Disagreements found when this test was added. */
const KNOWN_GAPS: readonly Gap[] = [
  // Root package.json declares engines.node ">=20.0.0".
  { file: 'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md', line: 233, lang: 'node', stated: '18', declared: '20.0.0' },
  { file: 'docs/specs/card-attestation-v2.md', line: 26, lang: 'node', stated: '18', declared: '20.0.0' },
  { file: 'docs/use-cases/embed-in-my-app.md', line: 4, lang: 'node', stated: '18', declared: '20.0.0' },
  { file: 'docs/use-cases/register-my-agent.md', line: 4, lang: 'node', stated: '18', declared: '20.0.0' },
];

/** Markdown statements plus judged images collected when this test was added. */
const FLOOR = 44;

const REPO_ROOT = resolve(__dirname, '..', '..', '..');

const LEFT_OUT_DIRS = new Set([
  'node_modules', 'venv', 'env', 'ENV', '__pycache__', 'site-packages',
  'dist', 'build', 'out', 'target', 'coverage', '.next', 'vendor', '.venv',
]);

const rel = (p: string) => relative(REPO_ROOT, p).split(sep).join('/');

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name);
    const st = lstatSync(path);
    if (st.isSymbolicLink()) continue;
    if (st.isDirectory()) {
      if (name === '.git' || LEFT_OUT_DIRS.has(name) || name.endsWith('.egg-info') || existsSync(join(path, 'pyvenv.cfg'))) continue;
      walk(path, out);
    } else if (st.isFile()) {
      out.push(path);
    }
  }
  return out;
}

// ---- versions ----

function nums(v: string): number[] {
  const m = /^[vV]?(\d+(?:\.\d+)*)/.exec(v.trim());
  return m ? m[1].split('.').map(Number) : [];
}
function cmpNums(a: number[], b: number[]): number {
  const n = Math.max(a.length, b.length);
  for (let i = 0; i < n; i++) {
    const d = (a[i] ?? 0) - (b[i] ?? 0);
    if (d) return d < 0 ? -1 : 1;
  }
  return 0;
}
const show = (v: number[]) => v.join('.');

/** Java 1.8 is Java 8. */
const javaNums = (v: string) => {
  const n = nums(v);
  return n[0] === 1 && n.length > 1 ? n.slice(1) : n;
};

/** Lowest version a Python specifier set admits (the largest lower bound). */
function pythonMinimum(spec: string): number[] | undefined {
  let best: number[] | undefined;
  for (const clause of spec.split(',')) {
    const m = /^\s*(>=|~=|==|>)\s*(\d+(?:\.\d+)*)/.exec(clause);
    if (!m) continue;
    const v = nums(m[2]);
    if (!best || cmpNums(v, best) > 0) best = v;
  }
  return best;
}

/** Lowest version an npm engines range admits: the least lower bound over its || alternatives. */
function nodeMinimum(range: string): number[] | undefined {
  let best: number[] | undefined;
  for (const alt of range.split('||')) {
    const a = alt.trim().replace(/(>=|<=|>|<|=|\^|~)\s+/g, '$1');
    if (a === '' || a === '*') return [0, 0, 0];
    let low: number[] = [0, 0, 0];
    for (const c of a.split(/\s+/)) {
      const m = /^(\^|~|>=|>|=)?[vV]?(\d+(?:\.\d+){0,2})(?:\.[xX*])*$/.exec(c);
      if (!m) continue;
      const v = [...nums(m[2]), 0, 0].slice(0, 3);
      if (m[1] === '>') v[2] += 1;
      if (cmpNums(v, low) > 0) low = v;
    }
    if (!best || cmpNums(low, best) < 0) best = low;
  }
  return best;
}

/** Java release a pom.xml compiles for. */
function javaMinimum(pom: string): number[] | undefined {
  const pick = (re: RegExp) => {
    const v = re.exec(pom)?.[1];
    return v && /^\d/.test(v) ? javaNums(v) : undefined;
  };
  return (
    pick(/<maven\.compiler\.release>\s*([^<\s]+)\s*</) ??
    pick(/<artifactId>maven-compiler-plugin<\/artifactId>[\s\S]*?<release>\s*([^<\s]+)\s*</) ??
    pick(/<maven\.compiler\.target>\s*([^<\s]+)\s*</) ??
    pick(/<maven\.compiler\.source>\s*([^<\s]+)\s*</) ??
    pick(/<artifactId>maven-compiler-plugin<\/artifactId>[\s\S]*?<target>\s*([^<\s]+)\s*</)
  );
}

// ---- declared minimums, by package folder ----

const MANIFESTS: Record<Lang, (b: string) => boolean> = {
  python: (b) => b === 'pyproject.toml' || b === 'setup.py' || b === 'setup.cfg' || /^requirements.*\.txt$/.test(b),
  node: (b) => b === 'package.json',
  java: (b) => b === 'pom.xml' || /^build\.gradle(\.kts)?$/.test(b),
};

function declaredIn(lang: Lang, file: string, src: string): number[] | undefined {
  const b = basename(file);
  if (lang === 'python') {
    if (b === 'pyproject.toml') {
      const m = /^\s*requires-python\s*=\s*["']([^"']+)["']/m.exec(src);
      return m ? pythonMinimum(m[1]) : undefined;
    }
    if (b === 'setup.py') {
      const m = /python_requires\s*=\s*["']([^"']+)["']/.exec(src);
      return m ? pythonMinimum(m[1]) : undefined;
    }
    if (b === 'setup.cfg') {
      const m = /^\s*python_requires\s*=\s*(.+)$/m.exec(src);
      return m ? pythonMinimum(m[1]) : undefined;
    }
    return undefined;
  }
  if (lang === 'node') {
    if (b !== 'package.json') return undefined;
    try {
      const r = JSON.parse(src)?.engines?.node;
      return typeof r === 'string' ? nodeMinimum(r) : undefined;
    } catch {
      return undefined;
    }
  }
  return b === 'pom.xml' ? javaMinimum(src) : undefined;
}

const all = walk(REPO_ROOT);

/** folder (repo-relative, '' for the root) -> lang -> { manifest, minimum } */
const declared = new Map<string, Partial<Record<Lang, { manifest: string; min: number[] }>>>();
/** folders holding a manifest of a language, declared or not */
const packageDirs: Record<Lang, Set<string>> = { python: new Set(), node: new Set(), java: new Set() };

for (const f of all) {
  const b = basename(f);
  for (const lang of ['python', 'node', 'java'] as Lang[]) {
    if (!MANIFESTS[lang](b)) continue;
    const dir = rel(dirname(f));
    packageDirs[lang].add(dir);
    const min = declaredIn(lang, f, readFileSync(f, 'utf8'));
    if (min) declared.set(dir, { ...declared.get(dir), [lang]: { manifest: rel(f), min } });
  }
}

const SDK_DIR: Record<Lang, string> = { python: 'sdk/python', node: 'sdk/typescript', java: 'sdk/java' };

const ancestors = (dir: string) => {
  const out: string[] = [];
  let d = dir;
  for (;;) {
    out.push(d);
    if (d === '') return out;
    d = posix.dirname(d) === '.' ? '' : posix.dirname(d);
  }
};

/** The nearest enclosing declaration of `lang` at or above `dir`, else the SDK's. */
function minimumFor(lang: Lang, dir: string, sdkFallback: boolean): { manifest: string; min: number[] } | undefined {
  for (const d of ancestors(dir)) {
    const hit = declared.get(d)?.[lang];
    if (hit) return hit;
  }
  return sdkFallback ? declared.get(SDK_DIR[lang])?.[lang] : undefined;
}

// ---- Markdown statements ----

const LANG = String.raw`(Python|Node(?:\.js|JS)?|Java|(?:Open)?JDK)`;
const VERSION = String.raw`(\d+(?:\.\d+){0,2})`;
const LATER = String.raw`(?:\s*\+|\s+or\s+(?:a\s+)?(?:later|higher|newer|above|greater)\b|\s+and\s+(?:up|above|later|higher|newer)\b|\s*\(minimum\))`;
const GLUE = String.raw`(?:\s+version)?[\s*:|]*`;
// "Python 3.9+", "**Node.js**: 20 or later", "Java 17 or higher", "Python 3.8 (minimum)"
const STATED_LATER = new RegExp(String.raw`\b${LANG}\b${GLUE}v?${VERSION}(?=${LATER})`, 'gi');
// "Python >= 3.9", "Node.js ≥ 20"
const STATED_AT_LEAST = new RegExp(String.raw`\b${LANG}\b${GLUE}(?:>=|≥)\s*v?${VERSION}`, 'gi');
// "Node version (need 18+)", "node --version  # Should be 22+", "Python: at least 3.9"
const STATED_NEED = new RegExp(
  String.raw`\b${LANG}\b[^\d\n]{0,24}?\b(?:needs?|requires?|required|should\s+be|must\s+be|at\s+least|minimum(?:\s+of)?)\s*:?\s*(?:>=|≥)?\s*v?${VERSION}`,
  'gi',
);
// "requires Node.js 20", "needs Python 3.9", "at least Java 17"
const NEED_STATED = new RegExp(
  String.raw`\b(?:needs?|requires?|required|at\s+least|minimum(?:\s+of)?)\s+${LANG}\b${GLUE}v?${VERSION}`,
  'gi',
);

const langOf = (word: string): Lang => {
  const w = word.toLowerCase();
  return w === 'python' ? 'python' : w.startsWith('node') ? 'node' : 'java';
};

interface Statement {
  line: number;
  lang: Lang;
  stated: string;
}

function statementsIn(src: string): Statement[] {
  const seen = new Set<string>();
  const out: Statement[] = [];
  src.split(/\r?\n/).forEach((text, i) => {
    for (const re of [STATED_LATER, STATED_AT_LEAST, STATED_NEED, NEED_STATED]) {
      for (const m of text.matchAll(re)) {
        const s: Statement = { line: i + 1, lang: langOf(m[1]), stated: m[2] };
        const k = `${s.line} ${s.lang} ${s.stated}`;
        if (!seen.has(k)) {
          seen.add(k);
          out.push(s);
        }
      }
    }
  });
  return out;
}

const statedNums = (lang: Lang, v: string) => (lang === 'java' ? javaNums(v) : nums(v));

// ---- images ----

interface Image {
  lang: Lang;
  version: string;
}

/** The runtime version of a python, node or Java image reference, if its tag names one. */
function readImage(ref: string): Image | undefined {
  const noDigest = ref.split('@')[0];
  const slash = noDigest.lastIndexOf('/');
  const colon = noDigest.lastIndexOf(':');
  if (colon <= slash) return undefined;
  const name = noDigest.slice(slash + 1, colon).toLowerCase();
  const tag = noDigest.slice(colon + 1);
  if (tag.includes('$')) return undefined;
  if (name === 'python' || name === 'node' || name === 'eclipse-temurin' || name === 'openjdk') {
    const v = /^v?(\d+(?:\.\d+){0,2})(?![\d])/.exec(tag)?.[1];
    if (!v) return undefined;
    return { lang: name === 'python' ? 'python' : name === 'node' ? 'node' : 'java', version: v };
  }
  if (name === 'maven') {
    const v = /(?:eclipse-temurin|temurin|openjdk|amazoncorretto|corretto|sapmachine|ibm-semeru|ibmjava)-?(\d+(?:\.\d+)*)/i.exec(tag)?.[1];
    return v ? { lang: 'java', version: v } : undefined;
  }
  return undefined;
}

/** Image references a Dockerfile's FROM lines or a compose file's image: lines name, with their lines. */
function imageRefs(src: string, compose: boolean): Array<{ line: number; ref: string }> {
  const out: Array<{ line: number; ref: string }> = [];
  src.split(/\r?\n/).forEach((text, i) => {
    const m = compose
      ? /^\s*-?\s*image:\s*["']?([^\s"'#]+)/.exec(text)
      : /^\s*FROM\s+(?:--\S+\s+)*([^\s#]+)/i.exec(text);
    if (m) out.push({ line: i + 1, ref: m[1] });
  });
  return out;
}

/** Manifest files or folders a Dockerfile copies, as repo-relative paths that exist. */
function copiedPaths(src: string, fileDir: string, exists: (p: string) => boolean): string[] {
  const out: string[] = [];
  for (const m of src.matchAll(/^\s*(?:COPY|ADD)\s+(.+)$/gim)) {
    const words = m[1].trim().split(/\s+/).filter((w) => !w.startsWith('--'));
    if (/--from=/.test(m[1]) || words.length < 2) continue;
    for (const w of words.slice(0, -1)) {
      const p = w.replace(/^\.\//, '').replace(/\/+$/, '');
      for (const cand of [posix.join(fileDir, p), p]) {
        if (cand && !cand.startsWith('..') && exists(cand)) out.push(cand);
      }
    }
  }
  return out;
}

const repoExists = (p: string) => existsSync(join(REPO_ROOT, p));
const repoIsDir = (p: string) => repoExists(p) && statSync(join(REPO_ROOT, p)).isDirectory();

/** The package folder a Dockerfile or compose file builds for `lang`, or undefined. */
function packageOf(
  lang: Lang,
  file: string,
  src: string,
  compose: boolean,
  dirs: Set<string>,
  exists: (p: string) => boolean,
  isDir: (p: string) => boolean,
): string | undefined {
  const fileDir = posix.dirname(file) === '.' ? '' : posix.dirname(file);
  if (!compose) {
    for (const p of copiedPaths(src, fileDir, exists)) {
      if (MANIFESTS[lang](posix.basename(p)) && !isDir(p)) return posix.dirname(p) === '.' ? '' : posix.dirname(p);
      if (isDir(p) && dirs.has(p)) return p;
    }
  }
  for (const d of ancestors(fileDir)) {
    if (d === '' && fileDir !== '') break;
    if (dirs.has(d)) return d;
  }
  return undefined;
}

const isDockerfile = (b: string) => /^Dockerfile(\..+)?$/.test(b) || /\.Dockerfile$/i.test(b) || /^Containerfile$/.test(b);
const isCompose = (b: string) => /^(docker-)?compose(\..+)?\.ya?ml$/.test(b);

// ---- collection ----

interface Found extends Gap {
  ok: boolean;
}
const found: Found[] = [];
const leftOut: string[] = [];
const MD_ROOTS = ['docs/', 'sdk/', 'apps/', 'examples/', 'infrastructure/', 'tests/'];
const isHistory = (file: string) => /^CHANGELOG.*\.md$/i.test(basename(file)) || file.startsWith('docs/releases/');
let markdownFiles = 0;

for (const f of all) {
  const file = rel(f);
  const b = basename(f);
  if (/\.(md|markdown)$/i.test(b)) {
    if (!(file === b || MD_ROOTS.some((r) => file.startsWith(r))) || isHistory(file)) continue;
    markdownFiles++;
    const dir = posix.dirname(file) === '.' ? '' : posix.dirname(file);
    for (const s of statementsIn(readFileSync(f, 'utf8'))) {
      const decl = minimumFor(s.lang, dir, true);
      if (!decl) continue;
      const ok = cmpNums(statedNums(s.lang, s.stated), decl.min) >= 0;
      found.push({ file, line: s.line, lang: s.lang, stated: s.stated, declared: show(decl.min), ok });
    }
    continue;
  }
  const compose = isCompose(b);
  if (!compose && !isDockerfile(b)) continue;
  const src = readFileSync(f, 'utf8');
  for (const { line, ref } of imageRefs(src, compose)) {
    const img = readImage(ref);
    if (!img) continue;
    const pkg = packageOf(img.lang, file, src, compose, packageDirs[img.lang], repoExists, repoIsDir);
    const decl = pkg === undefined ? undefined : minimumFor(img.lang, pkg, false);
    if (!decl) {
      leftOut.push(`${file}:${line} ${ref}${pkg === undefined ? ' (no package)' : ` (${pkg} declares no ${img.lang} minimum)`}`);
      continue;
    }
    const have = statedNums(img.lang, img.version);
    // A tag like node:20 follows the newest 20.x, so it is compared at the precision it gives.
    const ok = cmpNums(have, decl.min.slice(0, have.length)) >= 0;
    found.push({ file, line, lang: img.lang, stated: img.version, declared: show(decl.min), ok });
  }
}

console.log(`runtime-version-claims: ${leftOut.length} runtime image(s) matched to no package with a declared minimum, left out${leftOut.length ? `: ${leftOut.join('; ')}` : ''}`);

const key = (g: Gap) => `${g.file}:${g.line} ${g.lang} ${g.stated} (declared ${g.declared})`;

describe('runtime versions the Markdown and images name', () => {
  it('reads a declared minimum for each language', () => {
    expect(show(minimumFor('python', 'sdk/python', false)?.min ?? [])).toMatch(/^3\.\d+/);
    expect(show(minimumFor('node', '', false)?.min ?? [])).toMatch(/^\d+\.\d+\.\d+$/);
    expect(show(minimumFor('node', 'sdk/typescript', false)?.min ?? [])).toMatch(/^\d+\.\d+\.\d+$/);
    expect(show(minimumFor('java', 'sdk/java', false)?.min ?? [])).toMatch(/^\d+$/);
  });

  it('reads declared minimums from the forms manifests use', () => {
    expect(pythonMinimum('>=3.9')).toEqual([3, 9]);
    expect(pythonMinimum('>=3.8,<3.15')).toEqual([3, 8]);
    expect(pythonMinimum('~=3.10')).toEqual([3, 10]);
    expect(nodeMinimum('>=20.0.0')).toEqual([20, 0, 0]);
    expect(nodeMinimum('^20.19.0 || >=22.12.0')).toEqual([20, 19, 0]);
    expect(nodeMinimum('18 || 20 || >=22')).toEqual([18, 0, 0]);
    expect(nodeMinimum('>=16 <21')).toEqual([16, 0, 0]);
    expect(javaMinimum('<properties><maven.compiler.release>21</maven.compiler.release></properties>')).toEqual([21]);
    expect(javaMinimum('<maven.compiler.source>1.8</maven.compiler.source><maven.compiler.target>1.8</maven.compiler.target>')).toEqual([8]);
    expect(javaMinimum('<plugin><artifactId>maven-compiler-plugin</artifactId><configuration><release>17</release></configuration></plugin>')).toEqual([17]);
    expect(declaredIn('python', 'setup.cfg', '[options]\npython_requires = >=3.10\n')).toEqual([3, 10]);
    expect(declaredIn('python', 'pyproject.toml', '[project]\nrequires-python = ">=3.11"\n')).toEqual([3, 11]);
  });

  it('reads the statement forms the Markdown uses', () => {
    const read = (t: string) => statementsIn(t).map((s) => `${s.lang} ${s.stated}`);
    expect(read('- Python 3.8+')).toEqual(['python 3.8']);
    expect(read('- **Python** 3.8+ ([Install](https://python.org/))')).toEqual(['python 3.8']);
    expect(read('Python >= 3.9  # Minimum supported version')).toEqual(['python 3.9']);
    expect(read('- Python 3.8 (minimum)')).toEqual(['python 3.8']);
    expect(read('Install Node.js 20 or later.')).toEqual(['node 20']);
    expect(read('- **Node.js**: 20.19+ or 22.13+')).toEqual(['node 20.19']);
    expect(read('Requires Node.js 20.19 or a later 20.x release, or Node.js 22.12 or later.')).toEqual(['node 20.19', 'node 22.12']);
    expect(read('# Check Node version (need 18+)')).toEqual(['node 18']);
    expect(read('node --version  # Should be 22+')).toEqual(['node 22']);
    expect(read('**Prerequisites:** Node.js 18+ or Python 3.9+')).toEqual(['node 18', 'python 3.9']);
    expect(read('- Java 17 or higher')).toEqual(['java 17']);
    expect(read('- JDK 21+')).toEqual(['java 21']);
    expect(read('This needs Java 11.')).toEqual(['java 11']);
    expect(read('Prerequisites: Docker, Go 1.25+, Python 3.x and `python3 -m venv`')).toEqual([]);
    expect(statedNums('java', '1.8')).toEqual([8]);
  });

  it('reads the runtime version of an image tag', () => {
    expect(readImage('node:20-alpine')).toEqual({ lang: 'node', version: '20' });
    expect(readImage('node:22-alpine3.21@sha256:af80')).toEqual({ lang: 'node', version: '22' });
    expect(readImage('python:3.11-slim')).toEqual({ lang: 'python', version: '3.11' });
    expect(readImage('docker.io/library/python:3.12.4-bookworm')).toEqual({ lang: 'python', version: '3.12.4' });
    expect(readImage('eclipse-temurin:17-jre')).toEqual({ lang: 'java', version: '17' });
    expect(readImage('openjdk:21-jdk-slim')).toEqual({ lang: 'java', version: '21' });
    expect(readImage('maven:3.9-eclipse-temurin-17')).toEqual({ lang: 'java', version: '17' });
    expect(readImage('maven:3.9')).toBeUndefined();
    expect(readImage('node:lts-alpine')).toBeUndefined();
    expect(readImage('node')).toBeUndefined();
    expect(readImage('python:${PY}')).toBeUndefined();
    expect(readImage('golang:1.26.8-alpine')).toBeUndefined();
    expect(imageRefs('FROM --platform=$BUILDPLATFORM node:20-alpine AS deps\nFROM base\n', false)).toEqual([
      { line: 1, ref: 'node:20-alpine' },
      { line: 2, ref: 'base' },
    ]);
    expect(imageRefs('services:\n  web:\n    image: "python:3.11"\n', true)).toEqual([{ line: 3, ref: 'python:3.11' }]);
  });

  it('matches a Dockerfile to the package it builds, and leaves out one it cannot', () => {
    const files = new Set(['apps/web/package.json', 'tools/py/requirements.txt']);
    const dirs = new Set(['apps/web', 'tools/py', '']);
    const exists = (p: string) => files.has(p) || dirs.has(p);
    const isDir = (p: string) => dirs.has(p);
    const of = (file: string, src: string, compose = false) => packageOf('node', file, src, compose, dirs, exists, isDir);
    expect(of('infrastructure/docker/Dockerfile.frontend', 'FROM node:22\nCOPY apps/web/package.json apps/web/package-lock.json ./\n')).toBe('apps/web');
    expect(of('infrastructure/docker/Dockerfile.frontend', 'FROM node:22\nCOPY apps/web/ ./\n')).toBe('apps/web');
    expect(of('apps/web/Dockerfile', 'FROM node:22\nCOPY package.json ./\n')).toBe('apps/web');
    // The Dockerfile's own folder is tried before the repository root.
    expect(packageOf('node', 'apps/web/Dockerfile', 'COPY package.json ./\n', false, dirs, (p) => exists(p) || p === 'package.json', isDir)).toBe('apps/web');
    expect(of('infrastructure/docker/Dockerfile.tool', 'FROM node:22\nCOPY --from=base /app ./\n')).toBeUndefined();
    expect(of('infrastructure/compose.yml', '', true)).toBeUndefined();
    expect(of('Dockerfile', 'FROM node:22\n')).toBe('');
    expect(packageOf('python', 'tools/py/sub/Dockerfile', 'FROM python:3.12\n', false, new Set(['tools/py']), exists, isDir)).toBe('tools/py');
  });

  it('collects at least the floor of statements and images', () => {
    expect(markdownFiles).toBeGreaterThan(50);
    for (const lang of ['python', 'node', 'java'] as Lang[]) {
      expect(found.filter((f) => f.lang === lang).length, lang).toBeGreaterThan(0);
    }
    expect(found.length).toBeGreaterThanOrEqual(FLOOR);
  });

  it('has no disagreement that is not listed', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = found.filter((f) => !f.ok).map(key).filter((k) => !listed.has(k));
    expect(unlisted).toEqual([]);
  });

  it('lists no disagreement that is gone', () => {
    const now = new Set(found.filter((f) => !f.ok).map(key));
    const gone = KNOWN_GAPS.map(key).filter((k) => !now.has(k));
    expect(gone).toEqual([]);
  });
});
