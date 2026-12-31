#!/usr/bin/env node
/**
 * Writes sbom.cdx.json at the package root: a CycloneDX JSON list of the
 * packages an install of this SDK brings, read from package.json and
 * package-lock.json. Node built-ins only.
 *
 * Usage:
 *   node scripts/generate-sbom.mjs
 *
 * package.json runs it on `prepack`, so the archive `npm pack` and
 * `npm publish` build holds the list; the file is named in the `files` field
 * because npm leaves a git-ignored file out of the archive otherwise.
 *
 * Which lock entries become components (the `packages` map of a lock file of
 * version 2 or 3):
 *
 *   - no flag            kept, scope "required": a runtime dependency.
 *   - `dev`              left out: the entry is reached only through
 *                        devDependencies, and an install of the published
 *                        package brings none of those. An optional dependency
 *                        of a dev dependency carries `dev` and `optional`
 *                        together and is left out the same way.
 *   - `optional`         kept, scope "optional": reached only through
 *                        optionalDependencies of a runtime dependency. npm
 *                        installs it where the platform allows it.
 *   - `devOptional`      kept, scope "optional": reached both through a dev
 *                        dependency and through an optional dependency of a
 *                        runtime one, so it is not dev only.
 *   - `peer`             kept: reached only through a peer dependency that is
 *                        not marked optional, which npm 7 and later install
 *                        with the package. Scope "required", or "optional"
 *                        when the entry is `optional` as well. The SDK's own
 *                        peers (express, fastify) are optional peers: npm does
 *                        not install them with the SDK, and the lock holds
 *                        them only as dev dependencies, so they are left out
 *                        by the `dev` rule.
 *   - `link`             left out: a link has no version of its own; the
 *                        entry it points at is read like any other.
 *   - `extraneous`       left out: not part of any install.
 *
 * A package the lock holds at more than one path with the same name and
 * version is one component, "required" when any of its entries is.
 *
 * The output is deterministic: the same package.json and lock file give the
 * same bytes. Components are sorted by purl in code-unit order, and the
 * document has no timestamp and no serial number.
 *
 * tests/package-sbom.test.ts holds the document against the tree's lock file.
 */

import { readFileSync, realpathSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

/** Name of the file written at the package root. */
export const SBOM_FILE = 'sbom.cdx.json';

/** CycloneDX specification version of the document. */
export const SPEC_VERSION = '1.5';

const HASH_ALGORITHMS = new Map([
  ['sha1', 'SHA-1'],
  ['sha256', 'SHA-256'],
  ['sha384', 'SHA-384'],
  ['sha512', 'SHA-512'],
]);

/**
 * Package URL of an npm package. The purl specification percent-encodes the
 * `@` of a scope, so `@noble/ed25519` 2.3.0 is `pkg:npm/%40noble/ed25519@2.3.0`.
 */
export function purl(name, version) {
  const encodedName = name.split('/').map(encodeURIComponent).join('/');
  return `pkg:npm/${encodedName}@${encodeURIComponent(version)}`;
}

/** The package name of a lock entry: its `name` (an alias has one), else the path after the last node_modules/. */
function entryName(path, entry) {
  if (typeof entry.name === 'string' && entry.name !== '') return entry.name;
  const marker = 'node_modules/';
  const at = path.lastIndexOf(marker);
  return at === -1 ? '' : path.slice(at + marker.length);
}

/** CycloneDX hashes of a lock entry's `integrity` (`sha512-<base64>`, space separated when several). */
function hashes(integrity) {
  if (typeof integrity !== 'string') return [];
  const out = [];
  for (const part of integrity.trim().split(/\s+/)) {
    const dash = part.indexOf('-');
    if (dash === -1) continue;
    const alg = HASH_ALGORITHMS.get(part.slice(0, dash));
    if (!alg) continue;
    const content = Buffer.from(part.slice(dash + 1).split('?')[0], 'base64').toString('hex');
    if (content !== '') out.push({ alg, content });
  }
  return out.sort((a, b) => (a.alg < b.alg ? -1 : a.alg > b.alg ? 1 : 0));
}

/**
 * Builds the CycloneDX document from a parsed package.json and a parsed
 * package-lock.json. Reads nothing else: no file, no clock, no random source.
 */
export function buildSbom(pkg, lock) {
  if (!pkg || typeof pkg.name !== 'string' || typeof pkg.version !== 'string') {
    throw new Error('package.json has no name or no version');
  }
  if (!lock || typeof lock.packages !== 'object' || lock.packages === null) {
    throw new Error(
      'the lock file has no "packages" map (lockfileVersion 2 or 3 is needed; this one says ' +
        `${JSON.stringify(lock?.lockfileVersion)})`,
    );
  }

  const byPurl = new Map();
  for (const [path, entry] of Object.entries(lock.packages)) {
    if (path === '') continue; // the package itself: metadata.component
    if (entry.dev === true || entry.link === true || entry.extraneous === true) continue;
    const name = entryName(path, entry);
    if (name === '' || typeof entry.version !== 'string' || entry.version === '') {
      throw new Error(`lock entry ${JSON.stringify(path)} has no name or no version`);
    }
    const ref = purl(name, entry.version);
    const scope = entry.optional === true || entry.devOptional === true ? 'optional' : 'required';
    const seen = byPurl.get(ref);
    if (seen) {
      if (scope === 'required') seen.scope = 'required';
      continue;
    }
    const component = {
      type: 'library',
      'bom-ref': ref,
      name,
      version: entry.version,
      scope,
      purl: ref,
    };
    const entryHashes = hashes(entry.integrity);
    if (entryHashes.length > 0) component.hashes = entryHashes;
    byPurl.set(ref, component);
  }

  const components = [...byPurl.values()].sort((a, b) => (a.purl < b.purl ? -1 : a.purl > b.purl ? 1 : 0));
  const rootRef = purl(pkg.name, pkg.version);

  return {
    $schema: `http://cyclonedx.org/schema/bom-${SPEC_VERSION}.schema.json`,
    bomFormat: 'CycloneDX',
    specVersion: SPEC_VERSION,
    version: 1,
    metadata: {
      component: {
        type: 'library',
        'bom-ref': rootRef,
        name: pkg.name,
        version: pkg.version,
        purl: rootRef,
      },
    },
    components,
  };
}

/** The bytes written to sbom.cdx.json for a document. */
export function serializeSbom(document) {
  return `${JSON.stringify(document, null, 2)}\n`;
}

/**
 * Reads package.json and package-lock.json in `packageRoot`, writes
 * sbom.cdx.json there and returns the path written.
 */
export function writeSbom(packageRoot) {
  const pkg = JSON.parse(readFileSync(join(packageRoot, 'package.json'), 'utf8'));
  const lock = JSON.parse(readFileSync(join(packageRoot, 'package-lock.json'), 'utf8'));
  const target = join(packageRoot, SBOM_FILE);
  writeFileSync(target, serializeSbom(buildSbom(pkg, lock)));
  return target;
}

function isMain() {
  if (!process.argv[1]) return false;
  try {
    return realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url));
  } catch {
    return false;
  }
}

if (isMain()) {
  try {
    // Nothing on standard output: `npm pack --json` prints its own JSON there.
    writeSbom(join(dirname(fileURLToPath(import.meta.url)), '..'));
  } catch (err) {
    console.error(`generate-sbom: ${err instanceof Error ? err.message : String(err)}`);
    process.exit(1);
  }
}
