import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, relative, resolve } from 'path';

/**
 * The entry points the SDKs' and apps' manifests declare resolve to source
 * that exists.
 *
 * markdown-npm-names-declared.test.ts holds that what the Markdown names is
 * declared in package.json; this holds the next link: what the manifests
 * declare points at something. Only reads the tree (no build, no network).
 *
 *   1. sdk/typescript/package.json: main, module, types, bin and every
 *      condition of exports. A target under the tsconfig outDir is mapped to
 *      its source under rootDir (x.js, x.mjs, x.cjs, x.d.ts -> x.ts or x.tsx)
 *      and that must exist; any other target must exist as written. Plain
 *      paths of `files` that are not build output must exist; the file the
 *      `prepack` script writes (sbom.cdx.json) resolves to its generator.
 *   2. sdk/python: each console script / entry point `module:function` names a
 *      module file under sdk/python that defines the name at top level.
 *   3. sdk/java/pom.xml: each main class a plugin configuration names exists
 *      as a .java file under src/main/java.
 *   4. Root and apps/web package.json: main and bin targets exist; each
 *      workspaces entry of the root matches a folder with a package.json.
 *
 * KNOWN_GAPS lists declarations that do not resolve today. A gap not listed
 * fails; a listed gap that now resolves fails too.
 */

const REPO = resolve(__dirname, '..', '..', '..');
const TS = join(REPO, 'sdk', 'typescript');
const PY = join(REPO, 'sdk', 'python');
const POM = join(REPO, 'sdk', 'java', 'pom.xml');

interface Gap {
  manifest: string;
  field: string;
  target: string;
}

const KNOWN_GAPS: Gap[] = [];

const EXPECTED_COUNTS = {
  'sdk/typescript/package.json': 24,
  'sdk/python': 1,
  'sdk/java/pom.xml': 0,
  'package.json': 0,
  'apps/web/package.json': 0,
  'package.json workspaces': 2,
};

const key = (g: Gap) => `${g.manifest} | ${g.field} | ${g.target}`;

function readJson(p: string): any {
  return JSON.parse(readFileSync(p, 'utf8'));
}

function rel(p: string): string {
  return relative(REPO, p).split('\\').join('/');
}

function stripDot(p: string): string {
  return p.replace(/^\.\//, '').replace(/\/+$/, '');
}

interface Decl {
  manifest: string;
  field: string;
  target: string;
  ok: boolean;
}

// ---- 1. the TypeScript SDK ------------------------------------------------

function tsDecls(): Decl[] {
  const manifest = 'sdk/typescript/package.json';
  const pkg = readJson(join(TS, 'package.json'));
  const tsconfig = JSON.parse(
    // tsconfig.json is plain JSON in this SDK (no comments).
    readFileSync(join(TS, 'tsconfig.json'), 'utf8'),
  );
  const outDir = stripDot(tsconfig.compilerOptions.outDir);
  const rootDir = stripDot(tsconfig.compilerOptions.rootDir);

  const resolves = (target: string): boolean => {
    const t = stripDot(target);
    if (t === outDir || t.startsWith(outDir + '/')) {
      const inner = t.slice(outDir.length + 1);
      const base = inner.replace(/\.d\.[cm]?ts$|\.[cm]?js$/, '');
      if (base === inner) return false;
      return ['.ts', '.tsx'].some((e) => existsSync(join(TS, rootDir, base + e)));
    }
    return existsSync(join(TS, t));
  };

  const out: Decl[] = [];
  const add = (field: string, target: unknown) => {
    if (typeof target !== 'string') return;
    out.push({ manifest, field, target, ok: resolves(target) });
  };
  for (const f of ['main', 'module', 'types']) add(f, pkg[f]);
  if (typeof pkg.bin === 'string') add('bin', pkg.bin);
  else for (const [k, v] of Object.entries(pkg.bin ?? {})) add(`bin.${k}`, v);

  const walk = (field: string, v: unknown) => {
    if (typeof v === 'string') add(field, v);
    else if (v && typeof v === 'object')
      for (const [k, c] of Object.entries(v)) walk(`${field}.${k}`, c);
  };
  walk('exports', pkg.exports);

  // The file scripts/generate-sbom.mjs writes on `prepack` is git-ignored, so
  // a clean checkout does not have it. Like a target under outDir, it resolves
  // to its source: the generator, which the prepack script has to run.
  const generator = join(TS, 'scripts', 'generate-sbom.mjs');
  const prepackSteps = String(pkg.scripts?.prepack ?? '')
    .split('&&')
    .map((step: string) => step.trim().split(/\s+/).join(' '));
  const written =
    prepackSteps.includes('node scripts/generate-sbom.mjs') && existsSync(generator)
      ? readFileSync(generator, 'utf8').match(/^export const SBOM_FILE = '([^']+)';$/m)?.[1]
      : undefined;

  for (const f of pkg.files ?? []) {
    const p = stripDot(f);
    if (/[*?!{}]/.test(p)) continue;
    if (p === outDir || p.startsWith(outDir + '/')) continue;
    out.push({ manifest, field: 'files', target: f, ok: p === written || existsSync(join(TS, p)) });
  }
  return out;
}

// ---- 2. the Python SDK ----------------------------------------------------

function pyDecls(): Decl[] {
  const specs: { manifest: string; field: string; spec: string }[] = [];
  const text = (n: string) => readFileSync(join(PY, n), 'utf8');
  if (existsSync(join(PY, 'pyproject.toml'))) {
    const t = text('pyproject.toml');
    const re = /^\[(project\.scripts|project\.entry-points\.[^\]]+|tool\.poetry\.scripts)\]\s*\n((?:(?!\[).*\n?)*)/gm;
    for (const m of t.matchAll(re))
      for (const l of m[2].matchAll(/^\s*[\w.-]+\s*=\s*["']([^"']+)["']/gm))
        specs.push({ manifest: 'sdk/python/pyproject.toml', field: m[1], spec: l[1] });
  }
  if (existsSync(join(PY, 'setup.cfg'))) {
    const t = text('setup.cfg');
    const m = t.match(/^\[options\.entry_points\]\s*\n((?:(?!\[).*\n?)*)/m);
    if (m)
      for (const l of m[1].matchAll(/^\s+[\w.-]+\s*=\s*([\w.]+:[\w.]+)/gm))
        specs.push({ manifest: 'sdk/python/setup.cfg', field: 'entry_points', spec: l[1] });
  }
  if (existsSync(join(PY, 'setup.py'))) {
    const t = text('setup.py');
    const m = t.match(/entry_points\s*=\s*\{([\s\S]*?)\n\s*\}/);
    if (m)
      for (const l of m[1].matchAll(/["'][\w.-]+\s*=\s*([\w.]+:[\w.]+)(?:\s*\[[^\]]*\])?["']/g))
        specs.push({ manifest: 'sdk/python/setup.py', field: 'entry_points', spec: l[1] });
  }
  return specs.map(({ manifest, field, spec }) => {
    const [mod, name] = spec.split(':');
    const base = join(PY, ...mod.split('.'));
    const file = existsSync(base + '.py') ? base + '.py' : join(base, '__init__.py');
    let ok = false;
    if (existsSync(file)) {
      const src = readFileSync(file, 'utf8');
      const n = name.split('.')[0];
      ok = new RegExp(
        `^(?:(?:async\\s+)?def|class)\\s+${n}\\b|^${n}\\s*(?::[^=\\n]+)?=|^from\\s+\\S+\\s+import\\s+.*\\b${n}\\b|^import\\s+.*\\b${n}\\b`,
        'm',
      ).test(src);
    }
    return { manifest, field, target: spec, ok };
  });
}

// ---- 3. the Java SDK ------------------------------------------------------

function javaDecls(): Decl[] {
  const xml = readFileSync(POM, 'utf8').replace(/<!--[\s\S]*?-->/g, '');
  const out: Decl[] = [];
  const re = /<(mainClass|main\.class|start-class|exec\.mainClass)>\s*([^<\s]+)\s*<\//g;
  for (const m of xml.matchAll(re)) {
    const file = join(dirname(POM), 'src', 'main', 'java', ...m[2].split('.')) + '.java';
    out.push({ manifest: 'sdk/java/pom.xml', field: m[1], target: m[2], ok: existsSync(file) });
  }
  return out;
}

// ---- 4. root and web ------------------------------------------------------

function appDecls(): { decls: Decl[]; workspaces: Decl[] } {
  const decls: Decl[] = [];
  const workspaces: Decl[] = [];
  for (const dir of [REPO, join(REPO, 'apps', 'web')]) {
    const manifest = rel(join(dir, 'package.json'));
    const pkg = readJson(join(dir, 'package.json'));
    const add = (field: string, t: unknown) => {
      if (typeof t === 'string')
        decls.push({ manifest, field, target: t, ok: existsSync(join(dir, stripDot(t))) });
    };
    add('main', pkg.main);
    if (typeof pkg.bin === 'string') add('bin', pkg.bin);
    else for (const [k, v] of Object.entries(pkg.bin ?? {})) add(`bin.${k}`, v);
    if (dir === REPO) {
      const ws = Array.isArray(pkg.workspaces) ? pkg.workspaces : pkg.workspaces?.packages ?? [];
      for (const w of ws as string[]) {
        const p = stripDot(w);
        let folders: string[];
        if (p.endsWith('/*')) {
          const parent = join(dir, p.slice(0, -2));
          folders = existsSync(parent)
            ? readdirSync(parent)
                .map((n) => join(parent, n))
                .filter((f) => statSync(f).isDirectory())
            : [];
        } else folders = [join(dir, p)];
        workspaces.push({
          manifest,
          field: 'workspaces',
          target: w,
          ok: folders.some((f) => existsSync(join(f, 'package.json'))),
        });
      }
    }
  }
  return { decls, workspaces };
}

describe('manifest entry points resolve to source that exists', () => {
  const app = appDecls();
  const groups: Record<string, Decl[]> = {
    'sdk/typescript/package.json': tsDecls(),
    'sdk/python': pyDecls(),
    'sdk/java/pom.xml': javaDecls(),
    'package.json': app.decls.filter((d) => d.manifest === 'package.json'),
    'apps/web/package.json': app.decls.filter((d) => d.manifest === 'apps/web/package.json'),
    'package.json workspaces': app.workspaces,
  };

  for (const [name, expected] of Object.entries(EXPECTED_COUNTS)) {
    it(`reads ${expected} declarations from ${name}`, () => {
      expect(groups[name].length).toBe(expected);
    });
  }

  const all = Object.values(groups).flat();

  it('every declaration resolves, except the known gaps', () => {
    const known = new Set(KNOWN_GAPS.map(key));
    const unlisted = all.filter((d) => !d.ok && !known.has(key(d))).map(key);
    expect(unlisted, 'declarations that point at nothing and are not listed').toEqual([]);
  });

  it('every known gap is still a gap', () => {
    const resolved = new Set(all.filter((d) => d.ok).map(key));
    const mended = KNOWN_GAPS.map(key).filter((k) => resolved.has(k));
    expect(mended, 'listed gaps that now resolve; remove them from KNOWN_GAPS').toEqual([]);
    const seen = new Set(all.map(key));
    expect(KNOWN_GAPS.map(key).filter((k) => !seen.has(k)), 'listed gaps no longer declared').toEqual([]);
  });
});
