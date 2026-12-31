/**
 * The archive npm builds from sdk/typescript holds a CycloneDX list of the
 * packages an install of the SDK brings.
 *
 * scripts/generate-sbom.mjs builds the list from package.json and
 * package-lock.json and writes sbom.cdx.json; package.json runs it on
 * `prepack` and names the file in `files`, because the file is git-ignored
 * and npm leaves a git-ignored file out of the archive otherwise. The workflow
 * that publishes the SDK runs `npm ci` and `npm publish` with lifecycle
 * scripts on, so `prepack` runs there and the file is not committed.
 *
 * This file does not run `npm pack`: it holds the document the generator
 * builds for the tree's own lock file, the wiring in package.json, and the
 * dev-only rule on a small lock object. The lock entries are read here on
 * their own, not through the generator's helpers.
 */
import { describe, it, expect, afterAll } from 'vitest';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import {
  SBOM_FILE,
  buildSbom,
  serializeSbom,
  writeSbom,
  type SbomLockEntry,
  type SbomLockFile,
} from '../scripts/generate-sbom.mjs';

const PKG_ROOT = path.join(__dirname, '..');

interface PackageJson {
  name: string;
  version: string;
  files?: string[];
  scripts?: Record<string, string>;
  dependencies?: Record<string, string>;
  devDependencies?: Record<string, string>;
}

const pkg = JSON.parse(fs.readFileSync(path.join(PKG_ROOT, 'package.json'), 'utf8')) as PackageJson;
const lock = JSON.parse(fs.readFileSync(path.join(PKG_ROOT, 'package-lock.json'), 'utf8')) as SbomLockFile;

/** `pkg:npm/name@version`, the `@` of a scope percent-encoded as the purl specification asks. */
function expectedPurl(name: string, version: string): string {
  return `pkg:npm/${name.replace(/^@/, '%40')}@${version}`;
}

interface LockPackage {
  path: string;
  name: string;
  version: string;
  devOnly: boolean;
}

/** Every dependency entry of a lock file's `packages` map (the root entry "" is the package itself). */
function lockPackages(file: SbomLockFile): LockPackage[] {
  const out: LockPackage[] = [];
  for (const [entryPath, entry] of Object.entries(file.packages ?? {}) as [string, SbomLockEntry][]) {
    if (entryPath === '' || entry.link === true || entry.extraneous === true) continue;
    const name = entry.name ?? entryPath.slice(entryPath.lastIndexOf('node_modules/') + 'node_modules/'.length);
    out.push({ path: entryPath, name, version: String(entry.version), devOnly: entry.dev === true });
  }
  return out;
}

const tempDirs: string[] = [];
afterAll(() => {
  for (const dir of tempDirs) fs.rmSync(dir, { recursive: true, force: true });
});

describe('the CycloneDX document built from the tree\'s own lock file', () => {
  const document = buildSbom(pkg, lock);
  const entries = lockPackages(lock);
  const runtime = entries.filter((e) => !e.devOnly);
  const devOnly = entries.filter((e) => e.devOnly);

  it('is CycloneDX JSON with a specVersion and names the package in metadata.component', () => {
    expect(document.bomFormat).toBe('CycloneDX');
    expect(document.specVersion).toMatch(/^1\.\d+$/);
    expect(document.metadata.component.name).toBe(pkg.name);
    expect(document.metadata.component.name).toBe('@opena2a/aim-sdk');
    expect(document.metadata.component.purl).toBe(expectedPurl(pkg.name, pkg.version));
  });

  it('metadata.component has the version package.json has', () => {
    expect(pkg.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(document.metadata.component.version).toBe(pkg.version);
  });

  it('every component has a name, a version and a purl of the form pkg:npm/name@version', () => {
    expect(document.components.length).toBeGreaterThan(0);
    for (const component of document.components) {
      expect(component.name, JSON.stringify(component)).not.toBe('');
      expect(component.version, JSON.stringify(component)).not.toBe('');
      expect(component.purl).toBe(expectedPurl(component.name, component.version));
    }
  });

  it('the lock file has runtime entries and dev-only entries to tell apart', () => {
    expect(lock.lockfileVersion).toBeGreaterThanOrEqual(2);
    expect(runtime.length).toBeGreaterThan(0);
    expect(devOnly.length).toBeGreaterThan(0);
  });

  it('every lock entry that is not dev only is a component with the lock\'s version', () => {
    const versionsByName = new Map<string, Set<string>>();
    for (const component of document.components) {
      if (!versionsByName.has(component.name)) versionsByName.set(component.name, new Set());
      versionsByName.get(component.name)!.add(component.version);
    }
    const missing = runtime
      .filter((e) => !versionsByName.get(e.name)?.has(e.version))
      .map((e) => `${e.path} ${e.version}`);
    expect(missing).toEqual([]);
  });

  it('every dependency package.json declares is a component, and no devDependency is one', () => {
    const names = new Set(document.components.map((c) => c.name));
    const declared = Object.keys(pkg.dependencies ?? {});
    expect(declared.length).toBeGreaterThan(0);
    expect(declared.filter((name) => !names.has(name))).toEqual([]);
    const dev = Object.keys(pkg.devDependencies ?? {}).filter((name) => !declared.includes(name));
    expect(dev.length).toBeGreaterThan(0);
    expect(dev.filter((name) => names.has(name))).toEqual([]);
  });

  it('no dev-only lock entry is a component', () => {
    // A package the lock holds twice with one name and version, once dev only
    // and once not, is a component for the entry that is not dev only.
    const runtimePurls = new Set(runtime.map((e) => expectedPurl(e.name, e.version)));
    const componentPurls = new Set(document.components.map((c) => c.purl));
    const leaked = devOnly
      .filter((e) => !runtimePurls.has(expectedPurl(e.name, e.version)))
      .filter((e) => componentPurls.has(expectedPurl(e.name, e.version)))
      .map((e) => `${e.path} ${e.version}`);
    expect(leaked).toEqual([]);
  });

  it('the components are exactly the entries that are not dev only, each once', () => {
    const expected = [...new Set(runtime.map((e) => expectedPurl(e.name, e.version)))].sort();
    expect(document.components.map((c) => c.purl).sort()).toEqual(expected);
  });

  it('the components are sorted by purl', () => {
    const purls = document.components.map((c) => c.purl);
    const sorted = [...purls].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
    expect(purls).toEqual(sorted);
  });

  it('the same lock file gives the same bytes, with no clock time and no serial number', () => {
    const bytes = serializeSbom(document);
    expect(serializeSbom(buildSbom(pkg, lock))).toBe(bytes);

    // The order of the lock's entries does not reach the output.
    const reversed: SbomLockFile = {
      ...lock,
      packages: Object.fromEntries(Object.entries(lock.packages ?? {}).reverse()),
    };
    expect(serializeSbom(buildSbom(pkg, reversed))).toBe(bytes);

    const parsed = JSON.parse(bytes) as Record<string, unknown> & { metadata: Record<string, unknown> };
    expect(parsed).not.toHaveProperty('serialNumber');
    expect(parsed.metadata).not.toHaveProperty('timestamp');
    expect(bytes).not.toMatch(/urn:uuid:/);
    expect(bytes).not.toMatch(/\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/);
    expect(bytes.endsWith('\n')).toBe(true);
  });
});

describe('package.json puts the list in the archive', () => {
  it('runs the generator on prepack', () => {
    const prepack = String(pkg.scripts?.prepack ?? '');
    const steps = prepack.split('&&').map((step) => step.trim().split(/\s+/).join(' '));
    expect(steps, `prepack script: ${prepack}`).toContain('node scripts/generate-sbom.mjs');
    expect(fs.existsSync(path.join(PKG_ROOT, 'scripts', 'generate-sbom.mjs'))).toBe(true);
  });

  it('does not leave sbom.cdx.json out of the archive', () => {
    expect(SBOM_FILE).toBe('sbom.cdx.json');
    // The file is git-ignored, and without a .npmignore npm reads .gitignore:
    // only a `files` entry that names the file puts it in the archive.
    const files = pkg.files ?? [];
    expect(files).toContain(SBOM_FILE);
    expect(files.filter((f) => f.startsWith('!') && /sbom|\.json|\*/.test(f))).toEqual([]);
    const npmignore = path.join(PKG_ROOT, '.npmignore');
    if (fs.existsSync(npmignore)) {
      const lines = fs.readFileSync(npmignore, 'utf8').split('\n').map((l) => l.trim());
      expect(lines.filter((l) => /sbom|\*\.json/.test(l) && !l.startsWith('#') && !l.startsWith('!'))).toEqual([]);
    }
  });

  it('the generated file is kept out of git by the package\'s own .gitignore', () => {
    const lines = fs.readFileSync(path.join(PKG_ROOT, '.gitignore'), 'utf8').split('\n').map((l) => l.trim());
    expect(lines).toContain(SBOM_FILE);
  });

  it('the generator writes sbom.cdx.json beside the package.json and lock file it reads', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aim-sdk-sbom-'));
    tempDirs.push(dir);
    fs.copyFileSync(path.join(PKG_ROOT, 'package.json'), path.join(dir, 'package.json'));
    fs.copyFileSync(path.join(PKG_ROOT, 'package-lock.json'), path.join(dir, 'package-lock.json'));

    const written = writeSbom(dir);
    expect(written).toBe(path.join(dir, 'sbom.cdx.json'));
    expect(fs.readFileSync(written, 'utf8')).toBe(serializeSbom(buildSbom(pkg, lock)));
  });
});

describe('a small lock object held in memory', () => {
  const smallPkg = { name: '@example/tool', version: '2.0.1' };
  const smallLock: SbomLockFile = {
    lockfileVersion: 3,
    packages: {
      '': { name: '@example/tool', version: '2.0.1' },
      'node_modules/zeta': { version: '1.2.3' },
      'node_modules/@scope/alpha': {
        version: '0.4.0',
        integrity: `sha512-${Buffer.from('alpha').toString('base64')}`,
      },
      'node_modules/builder': { version: '9.9.9', dev: true },
      'node_modules/builder-native': { version: '9.9.8', dev: true, optional: true },
      'node_modules/fsevents': { version: '2.3.3', optional: true },
      'node_modules/shared': { version: '3.0.0', devOptional: true },
      'node_modules/needed-peer': { version: '4.0.0', peer: true },
      'node_modules/alias': { name: 'real-name', version: '5.0.0' },
      'node_modules/zeta/node_modules/nested': { version: '6.0.0' },
      'node_modules/builder/node_modules/zeta': { version: '1.2.3', dev: true },
      'node_modules/workspace-link': { link: true },
      'node_modules/left-behind': { version: '7.0.0', extraneous: true },
    },
  };
  const document = buildSbom(smallPkg, smallLock);
  const byName = new Map(document.components.map((c) => [c.name, c]));

  it('leaves a dev-only package out and keeps a runtime one', () => {
    expect(byName.has('builder')).toBe(false);
    expect(byName.has('builder-native')).toBe(false);
    expect(byName.get('zeta')).toMatchObject({
      name: 'zeta',
      version: '1.2.3',
      purl: 'pkg:npm/zeta@1.2.3',
    });
  });

  it('lists the components sorted, each once, the nested and the aliased among them', () => {
    expect(document.components.map((c) => c.purl)).toEqual([
      'pkg:npm/%40scope/alpha@0.4.0',
      'pkg:npm/fsevents@2.3.3',
      'pkg:npm/needed-peer@4.0.0',
      'pkg:npm/nested@6.0.0',
      'pkg:npm/real-name@5.0.0',
      'pkg:npm/shared@3.0.0',
      'pkg:npm/zeta@1.2.3',
    ]);
  });

  it('marks optional entries as optional and keeps a peer entry as required', () => {
    expect(byName.get('fsevents')?.scope).toBe('optional');
    expect(byName.get('shared')?.scope).toBe('optional');
    expect(byName.get('needed-peer')?.scope).toBe('required');
    expect(byName.get('zeta')?.scope).toBe('required');
  });

  it('carries the lock\'s integrity as a hash', () => {
    expect(byName.get('@scope/alpha')?.hashes).toEqual([
      { alg: 'SHA-512', content: Buffer.from('alpha').toString('hex') },
    ]);
    expect(byName.get('zeta')?.hashes).toBeUndefined();
  });

  it('names the package in metadata.component and not among the components', () => {
    expect(document.metadata.component).toMatchObject({
      name: '@example/tool',
      version: '2.0.1',
      purl: 'pkg:npm/%40example/tool@2.0.1',
    });
    expect(byName.has('@example/tool')).toBe(false);
  });

  it('refuses a lock file without a packages map, and a runtime entry without a version', () => {
    expect(() => buildSbom(smallPkg, { lockfileVersion: 1 })).toThrow(/packages/);
    expect(() =>
      buildSbom(smallPkg, { lockfileVersion: 3, packages: { 'node_modules/broken': {} } }),
    ).toThrow(/node_modules\/broken/);
  });
});
