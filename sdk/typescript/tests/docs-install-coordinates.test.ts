import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every Maven coordinate and npm package the documents tell a reader to
 * install is one the manifests of this repository name. The step before an
 * import is the dependency the reader adds; a wrong group, artifact, package
 * name or version fails at the reader's first command.
 *
 * Read, at test time and without changing them: README.md, every tracked .md
 * file under docs/, sdk/java/README.md and sdk/typescript/README.md;
 * sdk/java/pom.xml for the Java SDK's own groupId, artifactId and version; and
 * every package.json git tracks (node_modules left out) for its name and
 * version.
 *
 * Judged:
 *
 *   1. Java. Every `<dependency>` block in a fenced code block, and every
 *      Gradle coordinate string group:artifact:version on a dependency line of
 *      a fenced block. When its groupId or its artifactId is the Java SDK's
 *      own, all three must equal those of sdk/java/pom.xml. A dependency of
 *      another project is not judged.
 *   2. npm. Every package named after `npm install`, `npm i`, `npm add`,
 *      `pnpm add` or `yarn add` in a fenced block or a code span, flags
 *      skipped and an @version suffix split off. A package in the @opena2a
 *      scope must be the name of a tracked package.json or stand on
 *      PUBLISHED_ELSEWHERE; where a version is shown for a package of this
 *      repository it must equal that manifest's version. Other scopes and
 *      unscoped packages are not judged.
 *
 * `pip install` lines are left alone.
 *
 * KNOWN_GAPS lists what failed when this test was added. An unlisted failure
 * fails the test, and so does a listed gap that no longer is one, so the list
 * only shrinks.
 */

interface Gap {
  /** The page that shows it, from the repository root. */
  page: string;
  /** The coordinate or package as the page shows it. */
  shown: string;
  /** What the manifest says instead. */
  manifest: string;
}

/** Coordinates and packages that fail today; remove an entry when its page is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  // When this test was added every coordinate and package the pages show
  // matched a manifest or PUBLISHED_ELSEWHERE, so the list is empty.
];

/** Packages in the @opena2a scope that no package.json of this repository names, each with why. */
const PUBLISHED_ELSEWHERE: Readonly<Record<string, string>> = {
  '@opena2a/aim-core':
    'local mode; built and published from packages/aim-core of opena2a-org/opena2a ' +
    '(docs/verifying-packages.md names its release workflow there)',
};

const JUDGED_SCOPE = '@opena2a/';

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAGE_FILES = new Set(['README.md', 'sdk/java/README.md', 'sdk/typescript/README.md']);
const PAGE_DIR = 'docs/';
const POM = 'sdk/java/pom.xml';

// ---------------------------------------------------------------------------
// Manifests
// ---------------------------------------------------------------------------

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

function git(args: string[]): string[] {
  return execFileSync('git', args, { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

function trackedPages(): string[] {
  return git(['ls-files', '-z', '--cached', '--', '*.md'])
    .filter((p) => PAGE_FILES.has(p) || p.startsWith(PAGE_DIR))
    .filter((p) => !p.split('/').includes('node_modules'))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

function trackedNpmManifests(): NpmManifest[] {
  return git(['ls-files', '-z', '--cached', '--', 'package.json', '*/package.json'])
    .filter((p) => !p.split('/').includes('node_modules'))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort()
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
// Extraction from a page's text
// ---------------------------------------------------------------------------

interface CodeText {
  /** 1-based line of the page where the text starts. */
  line: number;
  text: string;
}

/** The fenced code blocks of a page, each as one text with its first content line. */
export function fencedBlocks(markdown: string): CodeText[] {
  const out: CodeText[] = [];
  const lines = markdown.split(/\r?\n/);
  let open: { char: string; length: number; start: number; body: string[] } | null = null;
  lines.forEach((text, i) => {
    const fence = text.match(/^\s*(`{3,}|~{3,})\s*([^\s`]*)/);
    if (open) {
      if (fence && fence[1][0] === open.char && fence[1].length >= open.length && fence[2] === '') {
        out.push({ line: open.start, text: open.body.join('\n') });
        open = null;
        return;
      }
      open.body.push(text);
    } else if (fence) {
      open = { char: fence[1][0], length: fence[1].length, start: i + 2, body: [] };
    }
  });
  if (open !== null) {
    const last: { start: number; body: string[] } = open;
    out.push({ line: last.start, text: last.body.join('\n') });
  }
  return out;
}

/** The inline code spans of a page, outside its fenced blocks. */
export function codeSpans(markdown: string): CodeText[] {
  const out: CodeText[] = [];
  const lines = markdown.split(/\r?\n/);
  let open: { char: string; length: number } | null = null;
  lines.forEach((text, i) => {
    const fence = text.match(/^\s*(`{3,}|~{3,})\s*([^\s`]*)/);
    if (open) {
      if (fence && fence[1][0] === open.char && fence[1].length >= open.length && fence[2] === '') open = null;
      return;
    }
    if (fence) {
      open = { char: fence[1][0], length: fence[1].length };
      return;
    }
    for (const m of text.matchAll(/(`+)([^`]+?)\1(?!`)/g)) out.push({ line: i + 1, text: m[2] });
  });
  return out;
}

export interface MavenCoordinate {
  line: number;
  groupId: string;
  artifactId: string;
  /** Undefined when the block shows no version. */
  version: string | undefined;
  shown: string;
}

const GRADLE_CONFIGURATIONS =
  'implementation|api|compileOnly|runtimeOnly|testImplementation|testCompileOnly|testRuntimeOnly|' +
  'annotationProcessor|kapt|compile|testCompile|runtime|testRuntime|classpath';

function lineOf(block: CodeText, offset: number): number {
  return block.line + block.text.slice(0, offset).split('\n').length - 1;
}

/** Maven `<dependency>` blocks and Gradle dependency strings in a page's fenced blocks. */
export function mavenCoordinates(markdown: string): MavenCoordinate[] {
  const out: MavenCoordinate[] = [];
  for (const block of fencedBlocks(markdown)) {
    const text = block.text.replace(/<!--[\s\S]*?-->/g, (c) => c.replace(/[^\n]/g, ' '));
    for (const m of text.matchAll(/<dependency>([\s\S]*?)<\/dependency>/g)) {
      const tag = (name: string): string | undefined =>
        m[1].match(new RegExp(`<${name}>\\s*([^<]*?)\\s*</${name}>`))?.[1];
      const groupId = tag('groupId') ?? '';
      const artifactId = tag('artifactId') ?? '';
      const version = tag('version');
      out.push({
        line: lineOf(block, m.index ?? 0),
        groupId,
        artifactId,
        version,
        shown: [groupId, artifactId, version].filter((s) => s !== undefined).join(':'),
      });
    }
    const configuration = new RegExp(`(^|[^\\w.])(${GRADLE_CONFIGURATIONS})\\b\\s*[("']`);
    text.split('\n').forEach((lineText, i) => {
      if (!configuration.test(lineText)) return;
      for (const m of lineText.matchAll(/(["'])([\w.-]+):([\w.-]+):([^:"'\s]+)(?::[^"'\s]*)?\1/g)) {
        out.push({
          line: block.line + i,
          groupId: m[2],
          artifactId: m[3],
          version: m[4],
          shown: `${m[2]}:${m[3]}:${m[4]}`,
        });
      }
    });
  }
  return out;
}

export interface NpmPackage {
  line: number;
  name: string;
  /** Undefined when no @version suffix is shown. */
  version: string | undefined;
  shown: string;
}

const INSTALL_COMMAND = /(?:^|[\s;&|(`$])(?:npm\s+(?:install|i|add)|pnpm\s+add|yarn\s+add)(?=\s|$)/g;

/** Split `name@version` or `@scope/name@version` into its name and version. */
export function splitVersion(spec: string): { name: string; version: string | undefined } {
  const at = spec.indexOf('@', spec.startsWith('@') ? 1 : 0);
  if (at <= 0) return { name: spec, version: undefined };
  return { name: spec.slice(0, at), version: spec.slice(at + 1) };
}

function packagesInCommandText(code: CodeText): NpmPackage[] {
  const out: NpmPackage[] = [];
  // A trailing backslash continues the command on the next line.
  const lines = code.text.split('\n');
  const joined: CodeText[] = [];
  for (let i = 0; i < lines.length; i++) {
    const start = i;
    let text = lines[i];
    while (/\\\s*$/.test(text) && i + 1 < lines.length) text = text.replace(/\\\s*$/, ' ') + lines[++i];
    joined.push({ line: code.line + start, text });
  }
  for (const { line, text } of joined) {
    for (const m of text.matchAll(INSTALL_COMMAND)) {
      const rest = text.slice((m.index ?? 0) + m[0].length);
      const args = rest.split(/&&|\|\||[;|#`)]/)[0];
      for (const raw of args.trim().split(/\s+/)) {
        const token = raw.replace(/^["']|["']$/g, '');
        if (token === '' || token.startsWith('-')) continue;
        const { name, version } = splitVersion(token);
        out.push({ line, name, version, shown: token });
      }
    }
  }
  return out;
}

/** Packages named after an npm, pnpm or yarn install command in a page's fenced blocks and code spans. */
export function npmPackages(markdown: string): NpmPackage[] {
  return [...fencedBlocks(markdown), ...codeSpans(markdown)]
    .flatMap(packagesInCommandText)
    .sort((a, b) => a.line - b.line);
}

// ---------------------------------------------------------------------------
// Judging
// ---------------------------------------------------------------------------

export interface Finding extends Gap {
  line: number;
}

/** The coordinates and packages of one page that no manifest names. */
export function installGaps(
  page: string,
  markdown: string,
  pom: MavenProject,
  manifests: readonly NpmManifest[],
  publishedElsewhere: Readonly<Record<string, string>> = PUBLISHED_ELSEWHERE,
): Finding[] {
  const out: Finding[] = [];
  const own = `${pom.groupId}:${pom.artifactId}:${pom.version}`;
  for (const c of mavenCoordinates(markdown)) {
    if (c.groupId !== pom.groupId && c.artifactId !== pom.artifactId) continue;
    if (c.groupId === pom.groupId && c.artifactId === pom.artifactId && c.version === pom.version) continue;
    out.push({ page, line: c.line, shown: c.shown, manifest: `${POM} is ${own}` });
  }
  const byName = new Map(manifests.map((m) => [m.name, m]));
  for (const p of npmPackages(markdown)) {
    if (!p.name.startsWith(JUDGED_SCOPE)) continue;
    const manifest = byName.get(p.name);
    if (!manifest) {
      if (Object.prototype.hasOwnProperty.call(publishedElsewhere, p.name)) continue;
      out.push({
        page,
        line: p.line,
        shown: p.shown,
        manifest: `no tracked package.json is named ${p.name} (${JUDGED_SCOPE.slice(0, -1)} packages here: ${
          manifests.filter((m) => m.name.startsWith(JUDGED_SCOPE)).map((m) => m.name).join(', ') || 'none'
        })`,
      });
      continue;
    }
    if (p.version !== undefined && p.version !== manifest.version) {
      out.push({
        page,
        line: p.line,
        shown: p.shown,
        manifest: `${manifest.file} is ${manifest.name}@${manifest.version ?? '(no version)'}`,
      });
    }
  }
  return out;
}

const key = (g: { page: string; shown: string }): string => `${g.page} ${g.shown}`;

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('docs install coordinates', () => {
  const pom = pomProject(readFileSync(join(REPO_ROOT, POM), 'utf8'));
  const manifests = trackedNpmManifests();
  const pages = trackedPages().map((page) => ({ page, markdown: readFileSync(join(REPO_ROOT, page), 'utf8') }));
  const findings = pages.flatMap(({ page, markdown }) => installGaps(page, markdown, pom, manifests));

  it('reads the Java SDK and the TypeScript SDK from their manifests', () => {
    expect(pom.artifactId).toBe('aim-sdk');
    expect(pom.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(manifests.map((m) => m.name)).toContain('@opena2a/aim-sdk');
    expect(manifests.some((m) => m.file.split('/').includes('node_modules'))).toBe(false);
    for (const page of ['README.md', 'sdk/java/README.md', 'sdk/typescript/README.md']) {
      expect(pages.map((p) => p.page)).toContain(page);
    }
    expect(pages.some((p) => p.page.startsWith('docs/'))).toBe(true);
  });

  it('reports a coordinate no manifest names', () => {
    const page = [
      '# Made-up page',
      '',
      '```xml',
      '<dependency>',
      `    <groupId>${pom.groupId}</groupId>`,
      `    <artifactId>${pom.artifactId}</artifactId>`,
      `    <version>${pom.version}</version>`,
      '</dependency>',
      '<dependency>',
      `    <groupId>${pom.groupId}</groupId>`,
      '    <artifactId>aim-sdk-invented</artifactId>',
      `    <version>${pom.version}</version>`,
      '</dependency>',
      '```',
    ].join('\n');
    expect(installGaps('made-up.md', page, pom, manifests)).toEqual([
      {
        page: 'made-up.md',
        line: 9,
        shown: `${pom.groupId}:aim-sdk-invented:${pom.version}`,
        manifest: `${POM} is ${pom.groupId}:${pom.artifactId}:${pom.version}`,
      },
    ]);
  });

  it('reads Gradle strings, npm flags and version suffixes, and leaves other projects alone', () => {
    const sdk = manifests.find((m) => m.name === '@opena2a/aim-sdk')!;
    const page = [
      '```kotlin',
      'dependencies {',
      `    implementation("${pom.groupId}:${pom.artifactId}:${pom.version}")`,
      `    implementation '${pom.groupId}:${pom.artifactId}:0.0.0-wrong'`,
      '    implementation("com.example:other:9.9.9")',
      '}',
      '```',
      '',
      '```bash',
      `npm install --save-exact @opena2a/aim-sdk@${sdk.version} left-pad @other/pkg@1.0.0`,
      'pnpm add -D @opena2a/aim-sdk@0.0.0-wrong && echo done',
      'pip install aim-sdk',
      '```',
      '',
      'Run `yarn add @opena2a/aim-core` or `npm i @opena2a/not-a-package`.',
    ].join('\n');
    expect(npmPackages(page).map((p) => [p.name, p.version])).toEqual([
      ['@opena2a/aim-sdk', sdk.version],
      ['left-pad', undefined],
      ['@other/pkg', '1.0.0'],
      ['@opena2a/aim-sdk', '0.0.0-wrong'],
      ['@opena2a/aim-core', undefined],
      ['@opena2a/not-a-package', undefined],
    ]);
    expect(installGaps('made-up.md', page, pom, manifests).map((f) => [f.line, f.shown])).toEqual([
      [4, `${pom.groupId}:${pom.artifactId}:0.0.0-wrong`],
      [11, '@opena2a/aim-sdk@0.0.0-wrong'],
      [15, '@opena2a/not-a-package'],
    ]);
  });

  it('finds the install steps the pages show', () => {
    const maven = pages.flatMap(({ markdown }) => mavenCoordinates(markdown));
    const npm = pages.flatMap(({ markdown }) => npmPackages(markdown));
    expect(maven.some((c) => c.groupId === pom.groupId && c.artifactId === pom.artifactId)).toBe(true);
    expect(npm.some((p) => p.name === '@opena2a/aim-sdk')).toBe(true);
  });

  it('every package on the published-elsewhere list is named by no tracked package.json and has a reason', () => {
    for (const [name, reason] of Object.entries(PUBLISHED_ELSEWHERE)) {
      expect(name.startsWith(JUDGED_SCOPE), name).toBe(true);
      expect(manifests.map((m) => m.name), name).not.toContain(name);
      expect(reason.trim().length, name).toBeGreaterThan(0);
    }
  });

  it('every install coordinate the README and docs show matches a manifest or is a listed gap', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = findings
      .filter((f) => !listed.has(key(f)))
      .map((f) => `${f.page}:${f.line}: ${f.shown} (${f.manifest})`);
    expect(unlisted, 'install steps that no manifest names').toEqual([]);
  });

  it('no listed gap has been mended', () => {
    const found = new Set(findings.map(key));
    const mended = KNOWN_GAPS.filter((g) => !found.has(key(g))).map((g) => `${g.page}: ${g.shown}`);
    expect(mended, 'listed gaps that are no longer gaps; remove them from KNOWN_GAPS').toEqual([]);
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
  });
});
