import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, resolve } from 'path';

/**
 * Files the SDKs' manifests list for packaging exist in the tree or are build
 * outputs.
 *
 * manifest-packaged-entry-points.test.ts holds that the declared entry points
 * lie inside what the manifests package; this holds the other direction: each
 * file, folder or glob a manifest lists for packaging is really there. Only
 * reads the tree (no build, no pack, no network).
 *
 *   1. sdk/typescript/package.json "files": each entry matches a path in the
 *      tree, or is the output folder tsup.config.ts / tsconfig.json writes to,
 *      or is the file the `prepack` script writes (scripts/generate-sbom.mjs).
 *   2. sdk/python: MANIFEST.in, setup.py (readme, licence, VERSION files it
 *      reads, package_data, license_file(s)), pyproject.toml and setup.cfg
 *      where present.
 *   3. sdk/java/pom.xml: resources, licence files and other files it names.
 *
 * KNOWN_GAPS lists unmatched entries present today. An unmatched entry not
 * listed fails; a listed gap that no longer exists fails too.
 */

const REPO = resolve(__dirname, '..', '..', '..');
const TS = join(REPO, 'sdk', 'typescript');
const PY = join(REPO, 'sdk', 'python');
const JAVA = join(REPO, 'sdk', 'java');

interface Gap {
  manifest: string;
  entry: string;
  reason: string;
}

// Unmatched entries on today's tree. None: every entry the manifests list
// exists or is a build output.
const KNOWN_GAPS: Gap[] = [];

interface Entry {
  manifest: string;
  entry: string;
  /** Directory the entry is relative to. */
  base: string;
}

const SKIP_DIRS = new Set(['node_modules', '.git', '__pycache__', '.venv']);

function walk(dir: string, prefix = ''): string[] {
  const out: string[] = [];
  let names: string[];
  try {
    names = readdirSync(dir);
  } catch {
    return out;
  }
  for (const name of names) {
    if (SKIP_DIRS.has(name)) continue;
    const rel = prefix ? `${prefix}/${name}` : name;
    out.push(rel);
    let isDir = false;
    try {
      isDir = statSync(join(dir, name)).isDirectory();
    } catch {
      /* dangling link */
    }
    if (isDir) out.push(...walk(join(dir, name), rel));
  }
  return out;
}

function globToRegExp(glob: string): RegExp {
  let re = '';
  for (let i = 0; i < glob.length; i++) {
    const c = glob[i];
    if (c === '*') {
      if (glob[i + 1] === '*') {
        i++;
        if (glob[i + 1] === '/') {
          i++;
          re += '(?:.*/)?';
        } else re += '.*';
      } else re += '[^/]*';
    } else if (c === '?') re += '[^/]';
    else re += c.replace(/[.+^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp(`^${re}$`);
}

const treeCache = new Map<string, string[]>();
function tree(base: string): string[] {
  if (!treeCache.has(base)) treeCache.set(base, walk(base));
  return treeCache.get(base)!;
}

function matches(base: string, pattern: string): boolean {
  const p = pattern.replace(/^\.\//, '').replace(/\/+$/, '');
  if (!/[*?]/.test(p)) return existsSync(join(base, p));
  const re = globToRegExp(p);
  return tree(base).some((f) => re.test(f));
}

/** Output folders the TypeScript SDK's own build configuration writes to. */
function tsBuildOutputs(): Set<string> {
  const outs = new Set<string>();
  const tsup = readFileSync(join(TS, 'tsup.config.ts'), 'utf8');
  const m = tsup.match(/\boutDir\s*:\s*['"]([^'"]+)['"]/);
  // tsup writes to dist unless outDir says otherwise; clean: true empties it.
  outs.add((m ? m[1] : 'dist').replace(/^\.\//, '').replace(/\/+$/, ''));
  const tsconfig = join(TS, 'tsconfig.json');
  if (existsSync(tsconfig)) {
    const o = readFileSync(tsconfig, 'utf8').match(/"outDir"\s*:\s*"([^"]+)"/);
    if (o && /tsup|tsc/.test(JSON.stringify(JSON.parse(readFileSync(join(TS, 'package.json'), 'utf8')).scripts))) {
      outs.add(o[1].replace(/^\.\//, '').replace(/\/+$/, ''));
    }
  }
  for (const out of tsPrepackOutputs()) outs.add(out);
  return outs;
}

/**
 * Files the `prepack` script of the TypeScript SDK writes before npm builds
 * the archive. scripts/generate-sbom.mjs writes the file its SBOM_FILE names;
 * that file is git-ignored, so a clean checkout does not have it.
 */
function tsPrepackOutputs(): Set<string> {
  const outs = new Set<string>();
  const scripts = JSON.parse(readFileSync(join(TS, 'package.json'), 'utf8')).scripts ?? {};
  const steps = String(scripts.prepack ?? '')
    .split('&&')
    .map((step) => step.trim().split(/\s+/).join(' '));
  const generator = join(TS, 'scripts', 'generate-sbom.mjs');
  if (steps.includes('node scripts/generate-sbom.mjs') && existsSync(generator)) {
    const m = readFileSync(generator, 'utf8').match(/^export const SBOM_FILE = '([^']+)';$/m);
    if (m) outs.add(m[1]);
  }
  return outs;
}

function tsEntries(): Entry[] {
  const pkg = JSON.parse(readFileSync(join(TS, 'package.json'), 'utf8'));
  return ((pkg.files ?? []) as string[])
    .filter((f) => !f.startsWith('!'))
    .map((entry) => ({ manifest: 'sdk/typescript/package.json', entry, base: TS }));
}

function pyEntries(): Entry[] {
  const out: Entry[] = [];
  const add = (manifest: string, entry: string) => out.push({ manifest, entry, base: PY });

  const mi = join(PY, 'MANIFEST.in');
  if (existsSync(mi)) {
    const lines = readFileSync(mi, 'utf8')
      .split('\n')
      .map((l) => l.replace(/#.*/, '').trim())
      .filter(Boolean);
    for (const line of lines) {
      const [cmd, ...args] = line.split(/\s+/);
      if (cmd === 'include') args.forEach((a) => add('sdk/python/MANIFEST.in', a));
      else if (cmd === 'recursive-include') {
        const [dir, ...pats] = args;
        pats.forEach((p) => add('sdk/python/MANIFEST.in', `${dir}/**/${p}`));
      } else if (cmd === 'graft') args.forEach((a) => add('sdk/python/MANIFEST.in', `${a}/**`));
      else if (cmd === 'global-include') args.forEach((a) => add('sdk/python/MANIFEST.in', `**/${a}`));
    }
  }

  const setupPy = join(PY, 'setup.py');
  if (existsSync(setupPy)) {
    const src = readFileSync(setupPy, 'utf8');
    for (const m of src.matchAll(/\bopen\(\s*(?:os\.path\.join\([^,]+,\s*)?["']([^"']+)["']/g)) {
      add('sdk/python/setup.py', m[1]);
    }
    for (const m of src.matchAll(/\blicense_files?\s*=\s*\[?\s*["']([^"']+)["']/g)) {
      add('sdk/python/setup.py', m[1]);
    }
  }

  const cfg = join(PY, 'setup.cfg');
  if (existsSync(cfg)) {
    const src = readFileSync(cfg, 'utf8');
    for (const m of src.matchAll(/^(?:license_files?|long_description)\s*=\s*(?:file:\s*)?(.+)$/gm)) {
      m[1].split(',').forEach((p) => p.trim() && !/\s/.test(p.trim()) && add('sdk/python/setup.cfg', p.trim()));
    }
  }

  const pyproject = join(PY, 'pyproject.toml');
  if (existsSync(pyproject)) {
    const src = readFileSync(pyproject, 'utf8');
    for (const m of src.matchAll(/\b(?:readme|license-files?|license)\s*=\s*(?:\{\s*file\s*=\s*)?"([^"]+)"/g)) {
      // A licence name such as "Apache-2.0" is not a path.
      if (/\.(md|rst|txt)$|\//.test(m[1]) || /^LICEN[CS]E/.test(m[1])) add('sdk/python/pyproject.toml', m[1]);
    }
  }
  return out;
}

function javaEntries(): Entry[] {
  const pom = readFileSync(join(JAVA, 'pom.xml'), 'utf8').replace(/<!--[\s\S]*?-->/g, '');
  const out: Entry[] = [];
  const add = (entry: string) => out.push({ manifest: 'sdk/java/pom.xml', entry, base: JAVA });
  for (const m of pom.matchAll(/<(?:directory|sourceDirectory|testSourceDirectory|descriptor|file|licenseFile)>([^<]+)</g)) {
    if (m[1].includes('${')) continue;
    add(m[1].trim());
  }
  return out;
}

function unmatched(): Gap[] {
  const outputs = tsBuildOutputs();
  const all = [...tsEntries(), ...pyEntries(), ...javaEntries()];
  const seen = new Set<string>();
  const result: Gap[] = [];
  for (const e of all) {
    const key = `${e.manifest}\0${e.entry}`;
    if (seen.has(key)) continue;
    seen.add(key);
    if (matches(e.base, e.entry)) continue;
    if (e.manifest.endsWith('typescript/package.json') && outputs.has(e.entry.replace(/\/+$/, ''))) continue;
    result.push({ manifest: e.manifest, entry: e.entry, reason: '' });
  }
  return result;
}

const k = (g: { manifest: string; entry: string }) => `${g.manifest}: ${g.entry}`;

describe('files the SDKs\' manifests list for packaging', () => {
  it('the manifests list something for packaging', () => {
    expect(tsEntries().length).toBeGreaterThan(0);
    expect(pyEntries().length).toBeGreaterThan(0);
  });

  it('dist is a build output of the TypeScript build configuration', () => {
    expect(tsBuildOutputs().has('dist')).toBe(true);
  });

  it('sbom.cdx.json is what the prepack script writes', () => {
    expect([...tsPrepackOutputs()]).toEqual(['sbom.cdx.json']);
  });

  it('every listed entry matches a file in the tree or is a build output', () => {
    const known = new Set(KNOWN_GAPS.map(k));
    const fresh = unmatched().filter((g) => !known.has(k(g)));
    expect(fresh.map(k)).toEqual([]);
  });

  it('every known gap is still unmatched, and says what is missing', () => {
    const now = new Set(unmatched().map(k));
    expect(KNOWN_GAPS.filter((g) => !now.has(k(g))).map(k)).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.reason.length).toBeGreaterThan(0);
  });
});
