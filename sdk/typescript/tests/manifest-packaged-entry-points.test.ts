import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, normalize, relative, resolve } from 'path';

/**
 * The entry points the SDKs' manifests declare are inside what the manifests
 * package.
 *
 * manifest-entry-points-resolve.test.ts holds that the declared entry points
 * resolve to source that exists. Source that exists can still be left out of
 * the package a user installs, when the manifest's own packaging rules do not
 * include it. Only reads the tree (no build, no pack, no network).
 *
 *   1. sdk/typescript/package.json: every target of main, module, types, bin
 *      and exports must lie inside the "files" list, and must not be removed
 *      by .npmignore where one is present.
 *   2. sdk/python (setup.py, and pyproject.toml / setup.cfg / MANIFEST.in
 *      where present): the module of every console script and entry point
 *      lies inside the packages the configuration discovers or names; every
 *      non-Python file the shipped code opens relative to its own __file__
 *      lies inside a package directory and is declared as package data.
 *   3. sdk/java/pom.xml: a main class named by the build lies inside
 *      src/main/java; resource and source directories it names are the ones
 *      the build packages (src/main/java, src/main/resources).
 *
 * KNOWN_GAPS lists mismatches present today. A mismatch not listed fails; a
 * listed gap that no longer exists fails too.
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

const KNOWN_GAPS: Gap[] = [
  {
    manifest: 'sdk/python/setup.py',
    entry: 'aim_sdk/client.py opens ../VERSION',
    reason: 'VERSION sits beside setup.py, outside every package, so the wheel does not carry it.',
  },
  {
    manifest: 'sdk/python/setup.py',
    entry: 'aim_sdk/__init__.py opens ../VERSION',
    reason: 'VERSION sits beside setup.py, outside every package, so the wheel does not carry it.',
  },
  {
    manifest: 'sdk/python/setup.py',
    entry: 'aim_sdk/cli.py opens ../VERSION',
    reason: 'VERSION sits beside setup.py, outside every package, so the wheel does not carry it.',
  },
  {
    manifest: 'sdk/python/setup.py',
    entry: 'aim_sdk/security_logging.py opens ../VERSION',
    reason: 'VERSION sits beside setup.py, outside every package, so the wheel does not carry it.',
  },
];

const key = (g: { manifest: string; entry: string }) => `${g.manifest} | ${g.entry}`;

interface Mismatch {
  manifest: string;
  entry: string;
}

function read(p: string): string {
  return readFileSync(p, 'utf8');
}

function rel(p: string): string {
  return relative(REPO, p).split('\\').join('/');
}

// ---- 1. the TypeScript SDK ------------------------------------------------

function collectTargets(v: unknown, field: string, out: { field: string; target: string }[]) {
  if (typeof v === 'string') out.push({ field, target: v });
  else if (Array.isArray(v)) v.forEach((x) => collectTargets(x, field, out));
  else if (v && typeof v === 'object') {
    for (const [k, x] of Object.entries(v)) {
      collectTargets(x, field === 'exports' || k.startsWith('.') ? field : field, out);
    }
  }
}

function globToRegex(glob: string): RegExp {
  let re = '';
  for (let i = 0; i < glob.length; i++) {
    const c = glob[i];
    if (c === '*') {
      if (glob[i + 1] === '*') {
        i++;
        if (glob[i + 1] === '/') i++;
        re += '(?:.*/)?';
        // `**` alone at the end matches everything below
        if (i === glob.length - 1) re += '.*';
      } else re += '[^/]*';
    } else if (c === '?') re += '[^/]';
    else re += c.replace(/[.+^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp(`^${re}$`);
}

/** Does an .npmignore (gitignore syntax, simple subset) exclude the path? */
function npmignored(path: string, patterns: string[]): boolean {
  let ignored = false;
  const parts = path.split('/');
  for (const raw of patterns) {
    let p = raw.trim();
    if (!p || p.startsWith('#')) continue;
    const negate = p.startsWith('!');
    if (negate) p = p.slice(1);
    const anchored = p.includes('/') && !p.endsWith('/') ? true : p.replace(/\/$/, '').includes('/');
    p = p.replace(/^\//, '').replace(/\/$/, '');
    const re = globToRegex(p);
    let hit = false;
    for (let i = 1; i <= parts.length; i++) {
      const sub = parts.slice(0, i).join('/');
      if (re.test(sub) || (!anchored && re.test(parts[i - 1]))) hit = true;
    }
    if (hit) ignored = !negate;
  }
  return ignored;
}

function tsMismatches(): { checked: number; found: Mismatch[] } {
  const manifest = 'sdk/typescript/package.json';
  const pkg = JSON.parse(read(join(TS, 'package.json')));
  const targets: { field: string; target: string }[] = [];
  for (const f of ['main', 'module', 'types']) if (pkg[f]) targets.push({ field: f, target: pkg[f] });
  if (typeof pkg.bin === 'string') targets.push({ field: 'bin', target: pkg.bin });
  else for (const [n, t] of Object.entries(pkg.bin ?? {})) targets.push({ field: `bin.${n}`, target: t as string });
  collectTargets(pkg.exports, 'exports', targets);

  const files: string[] | undefined = pkg.files;
  const npmignorePath = join(TS, '.npmignore');
  const ignores = existsSync(npmignorePath) ? read(npmignorePath).split(/\r?\n/) : [];
  const alwaysIn = ['package.json'];

  const found: Mismatch[] = [];
  for (const { field, target } of targets) {
    if (!target.startsWith('./') && !/^[\w@]/.test(target)) continue;
    const p = normalize(target).split('\\').join('/').replace(/^\.\//, '');
    let inside = alwaysIn.includes(p);
    if (!inside) {
      if (!files) inside = true;
      else {
        inside = files.some((f) => {
          const entry = normalize(f).split('\\').join('/').replace(/^\.\//, '').replace(/\/+$/, '');
          return globToRegex(entry).test(p) || p.startsWith(entry + '/') ||
            [...Array(p.split('/').length)].some((_, i) =>
              globToRegex(entry).test(p.split('/').slice(0, i + 1).join('/')));
        });
      }
    }
    const entry = `${field} -> ${target}`;
    if (!inside) found.push({ manifest, entry: `${entry} is outside "files"` });
    else if (ignores.length && !alwaysIn.includes(p) && npmignored(p, ignores)) {
      found.push({ manifest, entry: `${entry} is removed by .npmignore` });
    }
  }
  return { checked: targets.length, found };
}

// ---- 2. the Python SDK ----------------------------------------------------

function walk(dir: string, out: string[] = []): string[] {
  for (const n of readdirSync(dir)) {
    if (n === '__pycache__' || n.startsWith('.')) continue;
    const p = join(dir, n);
    if (statSync(p).isDirectory()) walk(p, out);
    else out.push(p);
  }
  return out;
}

function pyMismatches(): { checkedScripts: number; checkedData: number; found: Mismatch[] } {
  const found: Mismatch[] = [];
  const setupPy = read(join(PY, 'setup.py'));
  const manifest = 'sdk/python/setup.py';
  const extra = ['pyproject.toml', 'setup.cfg']
    .filter((f) => existsSync(join(PY, f)))
    .map((f) => read(join(PY, f)))
    .join('\n');
  const config = setupPy + '\n' + extra;
  const manifestIn = existsSync(join(PY, 'MANIFEST.in')) ? read(join(PY, 'MANIFEST.in')) : '';

  // Packages: find_packages(exclude=[...]) = every folder with __init__.py
  // outside the excluded names; or an explicit packages=[...] list.
  const all = walk(PY).map((p) => relative(PY, p).split('\\').join('/'));
  const dirsWithInit = all.filter((f) => f.endsWith('/__init__.py') || f === '__init__.py')
    .map((f) => dirname(f)).map((d) => (d === '.' ? '' : d));
  let packages: string[];
  const fp = /find_packages\(([^)]*)\)/.exec(setupPy);
  if (fp) {
    const ex = [...(/exclude\s*=\s*\[([^\]]*)\]/.exec(fp[1])?.[1] ?? '').matchAll(/["']([^"']+)["']/g)].map((m) => m[1]);
    const exRes = ex.map(globToRegex);
    packages = dirsWithInit
      .filter((d) => d !== '' && !d.split('/').some((s) => s === '') )
      .map((d) => d.replace(/\//g, '.'))
      .filter((n) => !exRes.some((r) => r.test(n)));
  } else {
    const m = /packages\s*=\s*\[([^\]]*)\]/.exec(config);
    packages = [...(m?.[1] ?? '').matchAll(/["']([^"']+)["']/g)].map((x) => x[1]);
  }
  // a package is only discovered when all its parents are
  packages = packages.filter((n) => n.split('.').every((_, i, a) => packages.includes(a.slice(0, i + 1).join('.'))));
  const pkgDirs = packages.map((n) => n.replace(/\./g, '/'));

  // 2a. console scripts and entry points
  const eps = [...setupPy.matchAll(/["']([\w.-]+)\s*=\s*([\w.]+):([\w.]+)["']/g)];
  for (const m of eps) {
    const mod = m[2];
    const inside = packages.some((p) => mod === p || mod.startsWith(p + '.'));
    const file = join(PY, mod.replace(/\./g, '/'));
    const exists = existsSync(file + '.py') || existsSync(join(file, '__init__.py'));
    if (!inside || !exists) {
      found.push({ manifest, entry: `${m[1]}=${mod}:${m[3]} module is outside the packages` });
    }
  }

  // 2b. non-Python files opened relative to __file__
  const declaredData = /package_data\s*=|include_package_data\s*=\s*True/.test(config);
  let checkedData = 0;
  for (const f of all.filter((x) => x.startsWith('aim_sdk/') && x.endsWith('.py'))) {
    const lines = read(join(PY, f)).split('\n');
    lines.forEach((line, i) => {
      if (!line.includes('__file__') || /^\s*#/.test(line)) return;
      const stmt = lines.slice(i, i + 3).join(' ');
      // a search for a file the user creates (.aim/...) is not package data
      if (stmt.includes('.aim')) return;
      const lits = [...stmt.matchAll(/["']([^"'\s]+)["']/g)].map((m) => m[1]);
      const data = lits.find((l) => /^VERSION$|^[\w.-]+\.(json|txt|ya?ml|md|cfg|ini|toml|pem|html|csv)$/.test(l));
      if (!data) return;
      const parentCalls = (stmt.match(/\.parent/g) ?? []).length;
      const up = lits.filter((l) => l === '..').length + Math.max(0, parentCalls - 1);
      const resolved = normalize(join(dirname(f), ...Array(up).fill('..'), data)).split('\\').join('/');
      checkedData++;
      const insidePkg = pkgDirs.some((d) => resolved.startsWith(d + '/'));
      const declared =
        declaredData &&
        (/package_data/.test(config) ? true : new RegExp(`(recursive-)?include\\s+(aim_sdk\\s+)?.*${data.replace('.', '\\.')}`).test(manifestIn));
      if (!insidePkg || !declared) {
        found.push({ manifest, entry: `${f} opens ${up ? '../'.repeat(up) : ''}${data}` });
      }
    });
  }
  return { checkedScripts: eps.length, checkedData, found };
}

// ---- 3. the Java SDK ------------------------------------------------------

function javaMismatches(): { checked: number; found: Mismatch[] } {
  const manifest = 'sdk/java/pom.xml';
  const pom = read(join(JAVA, 'pom.xml')).replace(/<!--[\s\S]*?-->/g, '');
  const found: Mismatch[] = [];
  let checked = 0;
  const srcMain = join(JAVA, 'src', 'main');
  const javaDirs = [join(srcMain, 'java')];
  const resDirs = [join(srcMain, 'resources')];
  for (const m of pom.matchAll(/<sourceDirectory>([^<]+)<\/sourceDirectory>/g)) {
    checked++;
    const d = resolve(JAVA, m[1].replace('${project.basedir}', '.'));
    if (!javaDirs.includes(d)) found.push({ manifest, entry: `sourceDirectory ${m[1]} is not src/main/java` });
  }
  for (const m of pom.matchAll(/<resource>[\s\S]*?<directory>([^<]+)<\/directory>[\s\S]*?<\/resource>/g)) {
    checked++;
    const d = resolve(JAVA, m[1].replace('${project.basedir}', '.'));
    if (!resDirs.includes(d)) found.push({ manifest, entry: `resource directory ${m[1]} is not src/main/resources` });
  }
  for (const m of pom.matchAll(/<(?:mainClass|Main-Class)>([^<]+)<\/(?:mainClass|Main-Class)>/g)) {
    checked++;
    const f = join(javaDirs[0], ...m[1].split('.')) + '.java';
    if (!existsSync(f)) found.push({ manifest, entry: `main class ${m[1]} is not under src/main/java` });
  }
  for (const m of pom.matchAll(/<(?:include|file|resource)>([^<>]*\.(?:properties|xml|json|txt|ya?ml))<\/(?:include|file|resource)>/g)) {
    checked++;
    if (!existsSync(join(resDirs[0], m[1]))) {
      found.push({ manifest, entry: `resource file ${m[1]} is not under src/main/resources` });
    }
  }
  return { checked, found };
}

// ---- the checks -----------------------------------------------------------

describe('manifest entry points are inside what the manifests package', () => {
  const ts = tsMismatches();
  const py = pyMismatches();
  const java = javaMismatches();
  const found = [...ts.found, ...py.found, ...java.found];

  it('the TypeScript SDK package.json limits what it packages and has targets', () => {
    const pkg = JSON.parse(read(join(TS, 'package.json')));
    expect(Array.isArray(pkg.files)).toBe(true);
    expect(ts.checked).toBeGreaterThan(10);
  });

  it('the Python SDK discovers packages and declares entry points', () => {
    expect(py.checkedScripts).toBeGreaterThan(0);
    expect(py.checkedData).toBeGreaterThan(0);
  });

  it('the Java pom names nothing outside src/main/java and src/main/resources', () => {
    expect(java.found).toEqual([]);
    expect(existsSync(join(JAVA, 'src', 'main', 'java'))).toBe(true);
  });

  it('every mismatch is a listed gap', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = found.map(key).filter((k) => !listed.has(k));
    expect(unlisted).toEqual([]);
  });

  it('every listed gap still exists', () => {
    const present = new Set(found.map(key));
    const gone = KNOWN_GAPS.map(key).filter((k) => !present.has(k));
    expect(gone).toEqual([]);
  });

  it('every listed gap has a reason and no duplicates', () => {
    for (const g of KNOWN_GAPS) expect(g.reason.length).toBeGreaterThan(10);
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
  });

  it('manifest paths in the gap list exist', () => {
    for (const g of KNOWN_GAPS) expect(existsSync(join(REPO, g.manifest))).toBe(true);
    expect(rel(TS)).toBe('sdk/typescript');
  });
});
