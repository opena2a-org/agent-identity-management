import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { basename, join, relative, resolve, sep } from 'path';

/**
 * What the tree tells a user to install is what the SDKs declare.
 *
 * - Python extras: the distribution name is read from sdk/python/setup.py
 *   (`name=`), the declared extras from its `extras_require` keys. Every
 *   Markdown file, script (.sh, .bash, Makefile), Dockerfile and requirements
 *   file of the tree is scanned for the distribution written with bracketed
 *   extras (`aim-sdk[rich]`, quoted or not, with or without a version
 *   specifier) and for the path forms that install the SDK from the tree
 *   (`./sdk/python[rich]`, `-e sdk/python[dev,mcp]`). Each extra named must be
 *   declared, compared the way pip does (case-insensitive, runs of `-`, `_`
 *   and `.` equal). A bare `.[x]` is not read: it names whatever folder the
 *   reader is in.
 * - Java coordinates: groupId and artifactId are read from sdk/java/pom.xml.
 *   In Markdown, each Maven `<dependency>` snippet and each Gradle coordinate
 *   string (`'group:artifact:version'`) carrying either name must carry both,
 *   spelled as the pom spells them.
 *
 * Files are read as text only: no network, no pip, npm or Maven. Dependency,
 * virtual-environment and build folders are left out. KNOWN_GAPS lists the
 * gaps of the tree today; an unlisted gap fails, and so does a listed entry
 * that is no longer a gap.
 */

interface Gap {
  file: string;
  line: number;
  named: string;
}

/** The gaps found when this test was added: none. */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = resolve(__dirname, '..', '..', '..');

const LEFT_OUT_DIRS = new Set([
  'node_modules', 'venv', 'env', 'ENV', '__pycache__', 'site-packages',
  'dist', 'build', 'out', 'target', 'coverage', '.next', 'vendor',
]);

function rel(path: string): string {
  return relative(REPO_ROOT, path).split(sep).join('/');
}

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

function normalise(name: string): string {
  return name.trim().toLowerCase().replace(/[-_.]+/g, '-');
}

const isMarkdown = (p: string) => /\.(md|markdown)$/i.test(p);
const isInstructionFile = (p: string) => {
  const b = basename(p);
  return (
    isMarkdown(p) ||
    /\.(sh|bash)$/.test(b) ||
    b === 'Makefile' ||
    /^Dockerfile/.test(b) || /\.dockerfile$/i.test(b) ||
    /^requirements.*\.(txt|in)$/.test(b)
  );
};

const files = walk(REPO_ROOT).filter(isInstructionFile);
const text = new Map(files.map((f) => [f, readFileSync(f, 'utf8')]));

function lineOf(src: string, index: number): number {
  return src.slice(0, index).split('\n').length;
}

// ---- manifests ----

const setupPy = readFileSync(join(REPO_ROOT, 'sdk/python/setup.py'), 'utf8');
const distribution = /\bname\s*=\s*["']([^"']+)["']/.exec(setupPy)![1];
const extrasBlock = (() => {
  const start = setupPy.indexOf('extras_require');
  const open = setupPy.indexOf('{', start);
  let depth = 0;
  for (let i = open; i < setupPy.length; i++) {
    if (setupPy[i] === '{') depth++;
    else if (setupPy[i] === '}' && --depth === 0) return setupPy.slice(open + 1, i);
  }
  throw new Error('extras_require not closed');
})();
// Top-level keys: a quoted name followed by a colon and an opening bracket.
const declaredExtras = new Set(
  [...extrasBlock.matchAll(/^\s{0,12}["']([^"']+)["']\s*:\s*\[/gm)].map((m) => normalise(m[1])),
);

const pom = readFileSync(join(REPO_ROOT, 'sdk/java/pom.xml'), 'utf8');
const pomHead = pom.replace(/<parent>[\s\S]*?<\/parent>/, '');
const pomGroup = /<groupId>\s*([^<\s]+)\s*<\/groupId>/.exec(pomHead)![1];
const pomArtifact = /<artifactId>\s*([^<\s]+)\s*<\/artifactId>/.exec(pomHead)![1];

// ---- scans ----

interface Instruction extends Gap {
  ok: boolean;
}

function scanPython(): Instruction[] {
  const out: Instruction[] = [];
  const nameRe = distribution.split(/[-_.]/).join('[-_.]');
  const re = new RegExp(
    `(?<![\\w.-])(?:${nameRe}|(?:\\.{1,2}/|[\\w./~$-]*/)?sdk/python/?)\\s*\\[([^\\]\\n]*)\\]`,
    'gi',
  );
  for (const [file, src] of text) {
    for (const m of src.matchAll(re)) {
      const extras = m[1].split(',').map((e) => e.trim()).filter(Boolean);
      if (extras.length === 0) continue;
      // The name form must read as a requirement, not as a command or file name
      // (`aim-sdk --version`): a bracket straight after the name is what is matched.
      for (const extra of extras) {
        out.push({
          file: rel(file),
          line: lineOf(src, m.index!),
          named: `${m[0].replace(/\s*\[.*$/, '')}[${extra}]`,
          ok: declaredExtras.has(normalise(extra)),
        });
      }
    }
  }
  return out;
}

function scanJava(): Instruction[] {
  const out: Instruction[] = [];
  for (const [file, src] of text) {
    if (!isMarkdown(file)) continue;
    for (const m of src.matchAll(/<dependency>([\s\S]*?)<\/dependency>/g)) {
      const g = /<groupId>\s*([^<]*?)\s*<\/groupId>/.exec(m[1])?.[1];
      const a = /<artifactId>\s*([^<]*?)\s*<\/artifactId>/.exec(m[1])?.[1];
      const gOk = g === pomGroup;
      const aOk = a === pomArtifact;
      if (gOk || aOk) {
        out.push({ file: rel(file), line: lineOf(src, m.index!), named: `${g ?? ''}:${a ?? ''}`, ok: gOk && aOk });
      }
    }
    for (const m of src.matchAll(/(['"])([^'":\s<>]+):([^'":\s<>]+)(?::[^'":\s<>]*)?\1/g)) {
      const gOk = m[2] === pomGroup;
      const aOk = m[3] === pomArtifact;
      if (gOk || aOk) {
        out.push({ file: rel(file), line: lineOf(src, m.index!), named: `${m[2]}:${m[3]}`, ok: gOk && aOk });
      }
    }
  }
  return out;
}

const key = (g: Gap) => `${g.file}:${g.line} ${g.named}`;

describe('install instructions name what the SDKs declare', () => {
  const python = scanPython();
  const java = scanJava();
  const gaps = [...python, ...java].filter((i) => !i.ok);

  it('reads the manifests', () => {
    expect(distribution).toBe('aim-sdk');
    expect(declaredExtras.has('rich')).toBe(true);
    expect(declaredExtras.has('dev')).toBe(true);
    expect(declaredExtras.has('mcp')).toBe(true);
    expect(pomGroup).toBeTruthy();
    expect(pomArtifact).toBeTruthy();
  });

  it('finds the README pip install "aim-sdk[rich]" among the instructions', () => {
    const readme = readFileSync(join(REPO_ROOT, 'README.md'), 'utf8');
    expect(readme).toContain('pip install "aim-sdk[rich]"');
    expect(python.some((i) => i.file === 'README.md' && i.named === 'aim-sdk[rich]' && i.ok)).toBe(true);
  });

  it('finds the SDK-from-tree path form with extras', () => {
    expect(python.some((i) => /sdk\/python\[rich\]$/.test(i.named))).toBe(true);
  });

  it('finds the Java SDK Maven snippet in the README of sdk/java', () => {
    expect(java.some((i) => i.file === 'sdk/java/README.md' && i.ok)).toBe(true);
  });

  it('every gap is listed', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    expect(gaps.map(key).filter((k) => !listed.has(k))).toEqual([]);
  });

  it('every listed gap is still a gap', () => {
    const found = new Set(gaps.map(key));
    expect(KNOWN_GAPS.map(key).filter((k) => !found.has(k))).toEqual([]);
  });
});
