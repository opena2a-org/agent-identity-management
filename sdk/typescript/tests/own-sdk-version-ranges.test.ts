import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { basename, join, relative, resolve, sep } from 'path';

/**
 * A version or range the tree puts on one of its own SDKs is one the SDK's
 * manifest satisfies.
 *
 * Declared versions: the Python SDK's sdk/python/VERSION (the file setup.py
 * reads), sdk/java/pom.xml's own <version>, sdk/typescript/package.json's
 * "version". Distribution names come from setup.py `name=`, the pom's
 * groupId/artifactId and package.json "name".
 *
 * Places read:
 *  1. examples/ and docs/examples/: requirements*.txt, pyproject.toml,
 *     package.json, pom.xml, *.gradle, *.gradle.kts.
 *  2. The same file kinds under apps/ and tests/, where they name an SDK.
 *  3. Markdown anywhere in the tree: `pip install` lines and requirement
 *     lines with a specifier, Maven <dependency> blocks with a <version>,
 *     Gradle/inline `group:artifact:version` coordinates, and
 *     `npm|pnpm|yarn install|add name@range`.
 * A mention with no version is not judged. A Maven systemPath jar named
 * aim-sdk-<version>.jar is read as a pin as well.
 *
 * Versions are compared by small functions below (PEP 440 specifiers, Maven
 * versions and soft requirements, npm ranges); nothing is installed and no
 * network is used. KNOWN_GAPS lists the gaps of the tree today; an unlisted
 * gap fails, a listed entry that is no longer a gap fails, and so does
 * collecting fewer ranges than FLOOR.
 */

interface Gap {
  file: string;
  line: number;
  range: string;
  declared: string;
}

/**
 * Gaps found when this test was added: none. The two listed since are records of platform
 * 2.0.0, which was released while the Java SDK's source stated 1.0.0. Each says what that
 * release held, a record is not edited, and the listing holds each line to 1.0.0 as before.
 */
const KNOWN_GAPS: readonly Gap[] = [
  { file: 'CHANGELOG.md', line: 1120, range: '1.0.0', declared: '2.0.0' },
  { file: 'docs/releases/platform-v2.0.0.md', line: 702, range: '1.0.0', declared: '2.0.0' },
];

/** Ranges collected when this test was added. */
const FLOOR = 13;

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

const lineOf = (src: string, index: number) => src.slice(0, index).split('\n').length;

// ---- declared versions ----

const setupPy = readFileSync(join(REPO_ROOT, 'sdk/python/setup.py'), 'utf8');
const pyName = /\bname\s*=\s*["']([^"']+)["']/.exec(setupPy)![1];
const pyVersion = readFileSync(join(REPO_ROOT, 'sdk/python/VERSION'), 'utf8').trim();

const pom = readFileSync(join(REPO_ROOT, 'sdk/java/pom.xml'), 'utf8');
const pomHead = pom.replace(/<parent>[\s\S]*?<\/parent>/, '');
const pomTag = (t: string) => new RegExp(`<${t}>\\s*([^<\\s]+)\\s*</${t}>`).exec(pomHead)![1];
const javaGroup = pomTag('groupId');
const javaArtifact = pomTag('artifactId');
const javaVersion = pomTag('version');

const tsPkg = JSON.parse(readFileSync(join(REPO_ROOT, 'sdk/typescript/package.json'), 'utf8'));
const tsName: string = tsPkg.name;
const tsVersion: string = tsPkg.version;

const normPy = (n: string) => n.trim().toLowerCase().replace(/[-_.]+/g, '-');

// ---- version comparison ----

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
const hasPre = (v: string) => /^[vV]?\d+(?:\.\d+)*[-.]?(a|b|c|rc|alpha|beta|dev|pre|snapshot|m)\d*/i.test(v.trim());

/** Does a PEP 440 specifier set (comma separated) admit version v? */
function pipSatisfies(v: string, spec: string): boolean {
  const have = nums(v);
  return spec.split(',').map((s) => s.trim()).filter(Boolean).every((clause) => {
    const m = /^(===|==|!=|~=|>=|<=|>|<)\s*(.+)$/.exec(clause);
    if (!m) return false;
    const [, op, want] = m;
    if (want.endsWith('.*')) {
      const w = nums(want.slice(0, -2));
      const eq = w.every((x, i) => (have[i] ?? 0) === x);
      return op === '!=' ? !eq : eq;
    }
    const w = nums(want);
    const c = cmpNums(have, w);
    switch (op) {
      case '==': case '===': return c === 0;
      case '!=': return c !== 0;
      case '>=': return c >= 0;
      case '<=': return c <= 0;
      case '>': return c > 0;
      case '<': return c < 0;
      case '~=': {
        const upper = w.slice(0, -1);
        upper[upper.length - 1] += 1;
        return c >= 0 && cmpNums(have, upper) < 0;
      }
    }
    return false;
  });
}

/** Maven: a bare version is a soft requirement (satisfied by the declared one only if equal); [a,b) forms are ranges. */
function mavenSatisfies(v: string, spec: string): boolean {
  const have = nums(v);
  const s = spec.trim();
  if (!/^[[(]/.test(s)) return cmpNums(have, nums(s)) === 0 && hasPre(s) === hasPre(v);
  return s.split(/,(?=\s*[[(])/).some((part) => {
    const m = /^\s*([[(])\s*([^,\]\)]*)\s*(?:(,)\s*([^,\]\)]*))?\s*([\])])\s*$/.exec(part);
    if (!m) return false;
    const [, lo, a, comma, b, hi] = m;
    if (!comma) return cmpNums(have, nums(a)) === 0;
    if (a && (lo === '[' ? cmpNums(have, nums(a)) < 0 : cmpNums(have, nums(a)) <= 0)) return false;
    if (b && (hi === ']' ? cmpNums(have, nums(b)) > 0 : cmpNums(have, nums(b)) >= 0)) return false;
    return true;
  });
}

/** npm range: ^ ~ x-ranges, comparators, hyphen ranges, ||. */
function npmSatisfies(v: string, range: string): boolean {
  const have = nums(v);
  const r = range.trim();
  if (r === '' || r === '*' || r === 'latest') return true;
  return r.split('||').some((alt) => {
    let a = alt.trim();
    const hy = /^(\S+)\s+-\s+(\S+)$/.exec(a);
    if (hy) a = `>=${hy[1]} <=${hy[2]}`;
    a = a.replace(/(>=|<=|>|<|=|\^|~)\s+/g, '$1');
    return a.split(/\s+/).filter(Boolean).every((c) => {
      const m = /^(\^|~|>=|<=|>|<|=)?[vV]?(\d+|[xX*])?(?:\.(\d+|[xX*]))?(?:\.(\d+|[xX*]))?/.exec(c);
      if (!m) return false;
      const op = m[1] ?? '';
      const parts = [m[2], m[3], m[4]];
      const wild = (p?: string) => p === undefined || /^[xX*]$/.test(p);
      if (wild(parts[0])) return true;
      const w = parts.filter((p) => !wild(p)).map(Number);
      const full = [...w, 0, 0, 0].slice(0, 3);
      if (op === '' || op === '=') return w.every((x, i) => have[i] === x);
      if (op === '>=') return cmpNums(have, full) >= 0;
      if (op === '<=') return w.length === 3 ? cmpNums(have, full) <= 0 : cmpNums(have.slice(0, w.length), w) <= 0;
      if (op === '>') return w.length === 3 ? cmpNums(have, full) > 0 : cmpNums(have.slice(0, w.length), w) > 0;
      if (op === '<') return cmpNums(have, full) < 0;
      let upper: number[];
      if (op === '~') upper = w.length === 1 ? [w[0] + 1, 0, 0] : [w[0], w[1] + 1, 0];
      else upper = w[0] > 0 || w.length === 1 ? [w[0] + 1, 0, 0] : w[1] > 0 || w.length === 2 ? [0, w[1] + 1, 0] : [0, 0, w[2] + 1];
      return cmpNums(have, full) >= 0 && cmpNums(have, upper) < 0;
    });
  });
}

// ---- collection ----

interface Found extends Gap {
  ok: boolean;
}
const found: Found[] = [];

function record(file: string, src: string, index: number, range: string, declared: string, ok: boolean) {
  found.push({ file, line: lineOf(src, index), range, declared, ok });
}

const all = walk(REPO_ROOT);
const inDir = (f: string, dirs: string[]) => dirs.some((d) => rel(f).startsWith(d));
const isDepFile = (f: string) => {
  const b = basename(f);
  return /^requirements.*\.(txt|in)$/.test(b) || b === 'pyproject.toml' || b === 'package.json' || b === 'pom.xml' || /\.gradle(\.kts)?$/.test(b);
};
const isMd = (f: string) => /\.(md|markdown)$/i.test(f);

const PY_SPEC = String.raw`((?:===|==|!=|~=|>=|<=|>|<)\s*\d[0-9A-Za-z.*+!_-]*(?:\s*,\s*(?:===|==|!=|~=|>=|<=|>|<)\s*\d[0-9A-Za-z.*+!_-]*)*)`;
const pyNameRe = pyName.split(/[-_.]/).join('[-_.]');
const pyReqRe = new RegExp(String.raw`(?<![\w.-])${pyNameRe}(?:\[[^\]]*\])?\s*${PY_SPEC}`, 'gi');

function scanPython(file: string, src: string) {
  for (const m of src.matchAll(pyReqRe)) {
    if (normPy(m[0].slice(0, pyName.length)) !== normPy(pyName)) continue;
    record(file, src, m.index!, m[1].replace(/\s+/g, ''), pyVersion, pipSatisfies(pyVersion, m[1]));
  }
}

function scanMaven(file: string, src: string) {
  for (const m of src.matchAll(/<dependency>([\s\S]*?)<\/dependency>/g)) {
    const body = m[1];
    const g = /<groupId>\s*([^<\s]+)/.exec(body)?.[1];
    const a = /<artifactId>\s*([^<\s]+)/.exec(body)?.[1];
    if (g !== javaGroup || a !== javaArtifact) continue;
    const v = /<version>\s*([^<]+?)\s*<\/version>/.exec(body)?.[1];
    if (v && !v.includes('${')) record(file, src, m.index!, v, javaVersion, mavenSatisfies(javaVersion, v));
    const jar = new RegExp(`${javaArtifact}-(\\d[\\w.-]*?)\\.jar`).exec(body)?.[1];
    if (jar) record(file, src, m.index!, jar, javaVersion, mavenSatisfies(javaVersion, jar));
  }
}

function scanGradleCoordinates(file: string, src: string) {
  const re = new RegExp(`${javaGroup.replace(/\./g, '\\.')}:${javaArtifact}:([^\\s'"\`)]+)`, 'g');
  for (const m of src.matchAll(re)) {
    const v = m[1].replace(/[.,;:]+$/, '');
    if (v.includes('$')) continue;
    record(file, src, m.index!, v, javaVersion, mavenSatisfies(javaVersion, v));
  }
}

function scanNpmPackageJson(file: string, src: string) {
  let json: any;
  try { json = JSON.parse(src); } catch { return; }
  for (const key of ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies']) {
    const r = json[key]?.[tsName];
    if (typeof r !== 'string' || /^(file|link|workspace|git|https?):/.test(r)) continue;
    const idx = src.indexOf(`"${tsName}"`);
    record(file, src, idx < 0 ? 0 : idx, r, tsVersion, npmSatisfies(tsVersion, r));
  }
}

function scanNpmText(file: string, src: string) {
  const esc = tsName.replace(/[/.]/g, '\\$&');
  const re = new RegExp(String.raw`(?<![\w@/.-])${esc}@([^\s'"\`)<,;]+)`, 'g');
  for (const m of src.matchAll(re)) {
    const r = m[1].replace(/[.]+$/, '');
    record(file, src, m.index!, r, tsVersion, npmSatisfies(tsVersion, r));
  }
}

for (const f of all) {
  const src = isMd(f) || isDepFile(f) ? readFileSync(f, 'utf8') : null;
  if (src === null) continue;
  const b = basename(f);
  const file = rel(f);
  if (isMd(f)) {
    scanPython(file, src);
    scanMaven(file, src);
    scanGradleCoordinates(file, src);
    scanNpmText(file, src);
    continue;
  }
  const exampleSide = inDir(f, ['examples/', 'docs/examples/']);
  const appSide = inDir(f, ['apps/', 'tests/']);
  if (!exampleSide && !appSide) continue;
  if (/^requirements.*\.(txt|in)$/.test(b) || b === 'pyproject.toml') scanPython(file, src);
  else if (b === 'package.json') scanNpmPackageJson(file, src);
  else if (b === 'pom.xml') scanMaven(file, src);
  else { scanGradleCoordinates(file, src); }
}

const key = (g: Gap) => `${g.file}:${g.line} ${g.range} (declared ${g.declared})`;

describe('own SDK version ranges', () => {
  it('reads the declared versions', () => {
    expect(pyVersion).toMatch(/^\d+\.\d+\.\d+/);
    expect(javaVersion).toMatch(/^\d+\.\d+\.\d+/);
    expect(tsVersion).toMatch(/^\d+\.\d+\.\d+/);
  });

  it('compares versions the way pip, Maven and npm do', () => {
    expect(pipSatisfies('2.0.3', '>=2.0,<3')).toBe(true);
    expect(pipSatisfies('2.0.3', '==1.1.0')).toBe(false);
    expect(pipSatisfies('2.0.3', '~=2.0.1')).toBe(true);
    expect(pipSatisfies('2.0.3', '==2.0.*')).toBe(true);
    expect(mavenSatisfies('1.0.0', '1.0.0')).toBe(true);
    expect(mavenSatisfies('1.0.0', '[1.0,2.0)')).toBe(true);
    expect(mavenSatisfies('1.0.0', '[1.1,)')).toBe(false);
    expect(npmSatisfies('1.4.0', '^1.2.0')).toBe(true);
    expect(npmSatisfies('1.4.0', '~1.3.0')).toBe(false);
    expect(npmSatisfies('0.4.0', '^0.3.0')).toBe(false);
    expect(npmSatisfies('1.4.0', '>=1 <2 || 3.x')).toBe(true);
  });

  it('collects at least the floor of ranges', () => {
    expect(found.length).toBeGreaterThanOrEqual(FLOOR);
  });

  it('has no gap that is not listed', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = found.filter((f) => !f.ok).map(key).filter((k) => !listed.has(k));
    expect(unlisted).toEqual([]);
  });

  it('lists no gap that is gone', () => {
    const now = new Set(found.filter((f) => !f.ok).map(key));
    const gone = KNOWN_GAPS.map(key).filter((k) => !now.has(k));
    expect(gone).toEqual([]);
  });
});
