import { describe, it, expect } from 'vitest';
import { spawnSync } from 'child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import { join } from 'path';
import { pathToFileURL } from 'url';

/**
 * The TypeScript README's local mode code blocks run as written, with no server.
 *
 * The root README's "What you can do" list says a visitor can check
 * capabilities and keep an audit log with no server, and links a section of
 * sdk/typescript/README.md for it. This file reads both READMEs at run time,
 * finds that section by the anchor the root README links, and runs every
 * fenced TypeScript or JavaScript block in it in a child `node` process, as a
 * developer would paste it into a project holding this package's
 * dependencies. Two things about a block change, and nothing else:
 *
 *   - this package's own import name (`@opena2a/aim-sdk` and the subpaths its
 *     package.json exports) resolves to the source under src/, not to dist/;
 *   - HOME, and the data directories that follow it, point at a scratch
 *     directory that is removed afterwards. The child runs in that directory
 *     too, so a relative write lands there and not in the repository.
 *
 * Any other import resolves from this package's node_modules, as it would in
 * the developer's project. Where the section states an outcome (the files the
 * example writes, the one audit line, the capability that is allowed), a
 * block that runs is held to it.
 *
 * A block that does not run here is named in KNOWN_FAILURES with the error it
 * gives. Its entry fails the test once the block runs, or gives another error,
 * so the list stays true.
 */

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const ROOT_README = join(REPO_ROOT, 'README.md');
const SDK_README = join(SDK_ROOT, 'README.md');
const OWN_PACKAGE_JSON = join(SDK_ROOT, 'package.json');

interface KnownFailure {
  /** 1-based position of the block among the section's TypeScript and JavaScript blocks. */
  block: number;
  /** The block's first line, so an entry cannot drift onto another block. */
  firstLine: string;
  /** Text the block's error output holds. */
  error: string;
  why: string;
}

const KNOWN_FAILURES: KnownFailure[] = [
  {
    block: 1,
    firstLine: 'import { AIMCore } from "@opena2a/aim-core";',
    error: "Cannot find package '@opena2a/aim-core'",
    why:
      '@opena2a/aim-core is published from another repository and is not a dependency of this package, ' +
      'so the import stops the block here. Run by hand in an empty directory after ' +
      '`npm install @opena2a/aim-core@0.2.0` (2026-12-09), the block exits 0 and writes identity.json and ' +
      'one audit.jsonl line whose result is "allowed" under ~/.opena2a/aim-core/.',
  },
];

/** The anchor the root README's "no server" line links in sdk/typescript/README.md. */
function linkedAnchor(rootReadme: string): string | undefined {
  const line = rootReadme.split('\n').find((l) => /with no server/.test(l) && l.includes('sdk/typescript/README.md#'));
  return line ? /\]\(sdk\/typescript\/README\.md#([^)\s]+)\)/.exec(line)?.[1] : undefined;
}

/** The anchor GitHub gives a heading. */
function slugOf(heading: string): string {
  return heading
    .replace(/`+/g, '')
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N}\p{Pc} -]/gu, '')
    .replace(/ /g, '-');
}

/** The lines of the section whose heading has `anchor`, up to the next heading of its level or higher. */
function sectionLines(text: string, anchor: string): string[] {
  const lines = text.split(/\r?\n/);
  let inFence = false;
  let start = -1;
  let level = 0;
  for (let i = 0; i < lines.length; i++) {
    if (/^\s*(```|~~~)/.test(lines[i])) inFence = !inFence;
    if (inFence) continue;
    const heading = /^(#{1,6})\s+(.*?)\s*#*\s*$/.exec(lines[i]);
    if (!heading) continue;
    if (start === -1) {
      if (slugOf(heading[2]) === anchor) {
        start = i;
        level = heading[1].length;
      }
    } else if (heading[1].length <= level) {
      return lines.slice(start, i);
    }
  }
  return start === -1 ? [] : lines.slice(start);
}

interface Block {
  /** 1-based position among the section's TypeScript and JavaScript blocks. */
  index: number;
  lang: string;
  code: string;
}

const RUNNABLE_LANGS = new Set(['typescript', 'ts', 'tsx', 'javascript', 'js', 'mjs']);

/** Every fenced TypeScript or JavaScript block in the section's lines. */
function codeBlocks(lines: string[]): Block[] {
  const blocks: Block[] = [];
  for (let i = 0; i < lines.length; i++) {
    const open = /^\s*```\s*([\w-]*)/.exec(lines[i]);
    if (!open) continue;
    const end = lines.findIndex((l, j) => j > i && /^\s*```\s*$/.test(l));
    const close = end === -1 ? lines.length : end;
    const lang = open[1].toLowerCase();
    if (RUNNABLE_LANGS.has(lang)) {
      blocks.push({ index: blocks.length + 1, lang, code: lines.slice(i + 1, close).join('\n') + '\n' });
    }
    i = close;
  }
  return blocks;
}

/** This package's import names, from its package.json exports, each mapped to the file under src/ it is built from. */
function ownImports(): Record<string, string> {
  const pkg = JSON.parse(readFileSync(OWN_PACKAGE_JSON, 'utf-8')) as {
    name: string;
    exports: Record<string, string | { types?: string }>;
  };
  const map: Record<string, string> = {};
  for (const [subpath, target] of Object.entries(pkg.exports)) {
    const types = typeof target === 'object' ? target.types : undefined;
    if (!types) continue;
    const source = join(SDK_ROOT, types.replace(/^\.\/dist\//, 'src/').replace(/\.d\.ts$/, '.ts'));
    if (!existsSync(source)) continue;
    map[subpath === '.' ? pkg.name : `${pkg.name}${subpath.slice(1)}`] = source;
  }
  return map;
}

/**
 * Module hooks for the child: this package's import names resolve to src/,
 * relative imports between source files find their `.ts` file, any other bare
 * import from the block resolves from this package's root, and every `.ts`
 * file is transpiled with the package's own `typescript`.
 */
function hooksSource(own: Record<string, string>, blockFile: string): string {
  return `
import { existsSync, readFileSync, statSync } from 'node:fs';
import { createRequire } from 'node:module';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const OWN = ${JSON.stringify(own)};
const SDK_PARENT = ${JSON.stringify(pathToFileURL(OWN_PACKAGE_JSON).href)};
const BLOCK = ${JSON.stringify(pathToFileURL(blockFile).href)};
const ts = createRequire(${JSON.stringify(OWN_PACKAGE_JSON)})('typescript');

const isFile = (p) => existsSync(p) && statSync(p).isFile();

export async function resolve(specifier, context, next) {
  if (Object.prototype.hasOwnProperty.call(OWN, specifier)) {
    return { url: pathToFileURL(OWN[specifier]).href, shortCircuit: true };
  }
  const parent = context.parentURL;
  if (parent && parent.startsWith('file:') && parent.endsWith('.ts') && /^\\.\\.?\\//.test(specifier)) {
    const base = fileURLToPath(new URL(specifier, parent));
    for (const candidate of [base, base.replace(/\\.js$/, '.ts'), base + '.ts', join(base, 'index.ts')]) {
      if (isFile(candidate)) return { url: pathToFileURL(candidate).href, shortCircuit: true };
    }
  }
  if (parent === BLOCK && !/^(\\.|\\/|[a-z]+:)/.test(specifier)) {
    return next(specifier, { ...context, parentURL: SDK_PARENT });
  }
  return next(specifier, context);
}

export async function load(url, context, next) {
  if (url.startsWith('file:') && url.endsWith('.ts')) {
    const fileName = fileURLToPath(url);
    const { outputText } = ts.transpileModule(readFileSync(fileName, 'utf-8'), {
      fileName,
      compilerOptions: {
        module: ts.ModuleKind.ESNext,
        target: ts.ScriptTarget.ES2022,
        esModuleInterop: true,
        isolatedModules: true,
      },
    });
    return { format: 'module', source: outputText, shortCircuit: true };
  }
  return next(url, context);
}
`;
}

interface Run {
  status: number | null;
  output: string;
  /** Every file the block left under its home, relative to it. */
  homeFiles: string[];
  readHome(relativePath: string): string;
}

function listFiles(dir: string, prefix = ''): string[] {
  if (!existsSync(dir)) return [];
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) =>
    entry.isDirectory()
      ? listFiles(join(dir, entry.name), `${prefix}${entry.name}/`)
      : [`${prefix}${entry.name}`],
  );
}

/** Runs a block's code in a child `node`, with its home in a scratch directory, and removes that directory. */
function runBlock(code: string, lang: string, check: (run: Run) => void): void {
  const scratch = mkdtempSync(join(tmpdir(), 'readme-local-mode-'));
  try {
    const home = join(scratch, 'home');
    mkdirSync(home);
    const blockFile = join(scratch, /^(javascript|js|mjs)$/.test(lang) ? 'block.mjs' : 'block.ts');
    writeFileSync(blockFile, code);
    writeFileSync(join(scratch, 'hooks.mjs'), hooksSource(ownImports(), blockFile));
    writeFileSync(
      join(scratch, 'register.mjs'),
      "import { register } from 'node:module';\nregister('./hooks.mjs', import.meta.url);\n",
    );
    const result = spawnSync(
      process.execPath,
      ['--import', pathToFileURL(join(scratch, 'register.mjs')).href, blockFile],
      {
        cwd: scratch,
        encoding: 'utf-8',
        timeout: 60_000,
        env: {
          PATH: process.env.PATH ?? '',
          HOME: home,
          USERPROFILE: home,
          XDG_CONFIG_HOME: join(home, '.config'),
          XDG_DATA_HOME: join(home, '.local', 'share'),
          XDG_STATE_HOME: join(home, '.local', 'state'),
          XDG_CACHE_HOME: join(home, '.cache'),
          TMPDIR: scratch,
          NODE_NO_WARNINGS: '1',
        },
      },
    );
    check({
      status: result.status,
      output: `${result.stdout ?? ''}${result.stderr ?? ''}${result.error ? String(result.error) : ''}`,
      homeFiles: listFiles(home).sort(),
      readHome: (relativePath) => readFileSync(join(home, relativePath), 'utf-8'),
    });
  } finally {
    rmSync(scratch, { recursive: true, force: true });
  }
}

const anchor = linkedAnchor(readFileSync(ROOT_README, 'utf-8'));
const section = anchor ? sectionLines(readFileSync(SDK_README, 'utf-8'), anchor) : [];
const prose = section.join('\n');
const blocks = codeBlocks(section);

/**
 * The outcomes the section states for its example, read from its prose and
 * the example's comments: the files it writes and the directory under the
 * home they land in, how many audit lines, and the capability that is allowed.
 */
function statedOutcomes(): { dir: string; files: string[]; auditLines: number; allowed: string } {
  const writes = /writes `([^`]+)` and (one|\d+) `([^`]+)` lines? under `~\/([^`]+?)\/?`/.exec(prose);
  const allowed = blocks
    .map((b) => /checkCapability\("([^"]+)"\);\s*\/\/\s*true\b/.exec(b.code)?.[1])
    .find((c): c is string => c !== undefined);
  if (!writes || !allowed) {
    throw new Error(
      'the local mode section no longer states, in the words this test reads, the files its example writes ' +
        'and the capability it allows: update statedOutcomes() to read what it says now',
    );
  }
  return {
    dir: writes[4],
    files: [writes[1], writes[3]],
    auditLines: writes[2] === 'one' ? 1 : Number(writes[2]),
    allowed,
  };
}

function assertStatedOutcomes(run: Run): void {
  const stated = statedOutcomes();
  for (const file of stated.files) {
    expect(run.homeFiles, `the example writes ${file} under ~/${stated.dir}/`).toContain(`${stated.dir}/${file}`);
  }
  const auditFile = stated.files.find((f) => f.endsWith('.jsonl')) ?? stated.files[1];
  const auditLines = run.readHome(`${stated.dir}/${auditFile}`).split('\n').filter((l) => l.trim() !== '');
  expect(auditLines, `the example writes ${stated.auditLines} ${auditFile} line(s)`).toHaveLength(stated.auditLines);
  const entry = JSON.parse(auditLines[0]) as { action?: string; result?: string };
  expect(entry.action, 'the audit line records the capability the example checked').toBe(stated.allowed);
  expect(entry.result, `checkCapability("${stated.allowed}") is allowed, as the example's comment says`).toBe(
    'allowed',
  );
}

describe('the TypeScript README local mode section', () => {
  it('is the section the root README links for checking capabilities with no server, and holds code blocks', () => {
    expect(anchor, 'the root README links sdk/typescript/README.md# from its "with no server" line').toBeDefined();
    expect(section.length, `sdk/typescript/README.md has a heading with the anchor #${anchor}`).toBeGreaterThan(0);
    expect(blocks.length, 'the section holds a TypeScript or JavaScript code block').toBeGreaterThan(0);
  });

  it('every known failure names a block the section holds, by its first line', () => {
    for (const known of KNOWN_FAILURES) {
      const block = blocks.find((b) => b.index === known.block);
      expect(block, `KNOWN_FAILURES names block ${known.block}, which the section does not hold`).toBeDefined();
      expect(block?.code.split('\n')[0], `block ${known.block} opens as KNOWN_FAILURES says`).toBe(known.firstLine);
    }
  });

  it.each(blocks.map((b) => ({ index: b.index, block: b })))(
    'block $index runs as written, or gives the error KNOWN_FAILURES names for it',
    ({ block }) => {
      const known = KNOWN_FAILURES.find((k) => k.block === block.index);
      runBlock(block.code, block.lang, (run) => {
        if (known) {
          expect(
            run.status,
            `block ${block.index} now exits 0: remove it from KNOWN_FAILURES so its stated outcomes are checked`,
          ).not.toBe(0);
          expect(run.output, `block ${block.index} fails with another error than KNOWN_FAILURES names`).toContain(
            known.error,
          );
          return;
        }
        expect(run.status, `block ${block.index} exits 0; it printed:\n${run.output}`).toBe(0);
        if (/\bcheckCapability\(/.test(block.code)) assertStatedOutcomes(run);
      });
    },
    60_000,
  );
});

describe('the block runner', () => {
  it("resolves this package's import name to src/ and keeps the block's home in a scratch directory", () => {
    const code = [
      "import { AIMClient } from '@opena2a/aim-sdk';",
      "import { homedir } from 'node:os';",
      "import { mkdirSync, writeFileSync } from 'node:fs';",
      "import { join } from 'node:path';",
      'const dir: string = join(homedir(), ".runner-probe");',
      'mkdirSync(dir, { recursive: true });',
      'writeFileSync(join(dir, "seen.txt"), typeof AIMClient);',
      '',
    ].join('\n');
    runBlock(code, 'typescript', (run) => {
      expect(run.status, run.output).toBe(0);
      expect(run.homeFiles).toEqual(['.runner-probe/seen.txt']);
      expect(run.readHome('.runner-probe/seen.txt')).toBe('function');
    });
  }, 60_000);

  it('gives the error a missing package gives, not one of its own', () => {
    const code = "import { nothing } from '@opena2a/no-such-package-for-readme-runner';\nconsole.log(nothing);\n";
    runBlock(code, 'typescript', (run) => {
      expect(run.status).not.toBe(0);
      expect(run.output).toContain("Cannot find package '@opena2a/no-such-package-for-readme-runner'");
    });
  }, 60_000);

  it('holds a run to the outcomes the section states', () => {
    const stated = statedOutcomes();
    const auditFile = stated.files.find((f) => f.endsWith('.jsonl')) ?? stated.files[1];
    const line = (result: string) => JSON.stringify({ action: stated.allowed, result });
    const fake = (audit: string): Run => ({
      status: 0,
      output: '',
      homeFiles: stated.files.map((f) => `${stated.dir}/${f}`),
      readHome: (p) => (p.endsWith(auditFile) ? audit : '{}'),
    });
    expect(() => assertStatedOutcomes(fake(`${line('allowed')}\n`))).not.toThrow();
    expect(() => assertStatedOutcomes(fake(`${line('denied')}\n`))).toThrow();
    expect(() => assertStatedOutcomes(fake(`${line('allowed')}\n${line('allowed')}\n`))).toThrow();
    expect(() => assertStatedOutcomes({ ...fake(`${line('allowed')}\n`), homeFiles: [] })).toThrow();
  });
});
