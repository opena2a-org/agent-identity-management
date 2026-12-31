/**
 * Types of scripts/generate-sbom.mjs, so that tests/package-sbom.test.ts can
 * import it under `npm run typecheck` (tsconfig.test.json does not read .mjs).
 */

export interface SbomHash {
  alg: string;
  content: string;
}

export interface SbomComponent {
  type: 'library';
  'bom-ref': string;
  name: string;
  version: string;
  purl: string;
  scope?: 'required' | 'optional';
  hashes?: SbomHash[];
}

export interface SbomDocument {
  $schema: string;
  bomFormat: 'CycloneDX';
  specVersion: string;
  version: number;
  metadata: { component: SbomComponent };
  components: SbomComponent[];
}

/** The fields of a package.json the generator reads. */
export interface SbomPackageJson {
  name: string;
  version: string;
}

/** One entry of the `packages` map of a package-lock.json. */
export interface SbomLockEntry {
  name?: string;
  version?: string;
  integrity?: string;
  dev?: boolean;
  optional?: boolean;
  devOptional?: boolean;
  peer?: boolean;
  link?: boolean;
  extraneous?: boolean;
}

/** The fields of a package-lock.json the generator reads. */
export interface SbomLockFile {
  lockfileVersion?: number;
  packages?: Record<string, SbomLockEntry>;
}

export const SBOM_FILE: string;
export const SPEC_VERSION: string;
export function purl(name: string, version: string): string;
export function buildSbom(pkg: SbomPackageJson, lock: SbomLockFile): SbomDocument;
export function serializeSbom(document: SbomDocument): string;
export function writeSbom(packageRoot: string): string;
