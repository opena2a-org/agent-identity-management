import { describe, it, expect, beforeAll } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, relative, resolve } from 'path';
import * as ts from 'typescript';

/**
 * What the documents' TypeScript code blocks do with the SDK fits the SDK's
 * own types.
 *
 * tests/docs-typescript-imports.test.ts holds that every name a block imports
 * from the SDK exists, and tests/readme-local-mode.test.ts runs the README's
 * local mode blocks. Neither says whether a method, an argument count or an
 * option a block shows is one the SDK has. This test reads, and never changes,
 * every fenced code block tagged `ts` or `typescript` in the root README.md, in
 * sdk/typescript/README.md and in the tracked Markdown files under docs/ and
 * examples/. It keeps the blocks that import from the SDK (a static import, an
 * `export ... from`, a dynamic `import()` or a `require()`) by the package name
 * or one of the subpaths package.json's "exports" declares.
 *
 * With the compiler API of the `typescript` package that `npm run typecheck`
 * uses, it builds ONE program holding each kept block as its own module (and
 * the made-up blocks of the checker's own cases beside them), with the package
 * name and each declared subpath resolved to the source file under src/ that
 * the subpath's built "types" file is compiled from, and tsconfig.json's
 * compiler options. Then it collects each block's diagnostics.
 *
 * Counted are only the diagnostics that say a documented use does not fit the
 * SDK's types (COUNTED_CODES):
 *
 *   TS2339  Property 'x' does not exist on type 'T'.
 *   TS2551  Property 'x' does not exist on type 'T'. Did you mean 'y'?
 *   TS2576  Property 'x' does not exist on type 'T'. Did you mean to access the static member?
 *             - a member the type does not have;
 *   TS2554  Expected n arguments, but got m.
 *   TS2555  Expected at least n arguments, but got m.
 *   TS2575  No overload expects n arguments ...
 *             - a wrong number of arguments;
 *   TS2353  Object literal may only specify known properties, and 'x' does not exist in type 'T'.
 *   TS2561  Object literal may only specify known properties, but 'x' does not exist in type 'T'. Did you mean ...?
 *   TS2559  Type 'A' has no properties in common with type 'T'.
 *             - an option an options object does not take.
 *
 * A diagnostic whose own code is another one (TS2769 "No overload matches this
 * call", TS2345 "Argument of type ... is not assignable") is counted when its
 * message chain holds one of these codes, as it does when an overloaded call is
 * given an option it does not take.
 *
 * Not counted is what a fragment causes by itself, since a block shows a step
 * and not a whole program: a name the block never declares (TS2304, TS2552,
 * TS2593; a property read off such a name gives no further diagnostic, the
 * name being of the error type), a module other than the SDK that is not
 * installed here (TS2307), a top-level await, a value declared and never read
 * (TS6133, TS6196, TS6198), and syntax a placeholder breaks (TS1xxx). Nor are
 * the import diagnostics (TS2305, TS2614, TS2724): the import test holds those.
 *
 * KNOWN_GAPS lists each counted diagnostic found when this test was added, one
 * entry per document, block and message. An unlisted counted diagnostic fails,
 * and so does a listed entry that no longer occurs or whose block is gone, so
 * the list only shrinks. Mend a document or the SDK, then remove its entry.
 */

interface KnownGap {
  /** Repository-relative path of the Markdown file. */
  doc: string;
  /** 1-based position of the block among the document's `ts` and `typescript` blocks. */
  block: number;
  /** The diagnostic, as `TS<code> <message>`. */
  message: string;
  why: string;
}

const KNOWN_GAPS: readonly KnownGap[] = [
  {
    doc: 'sdk/typescript/README.md',
    block: 2,
    message:
      "TS2339 Property 'aim' does not exist on type 'Request<{}, any, any, ParsedQs, Record<string, any>>'.",
    why:
      'The Express Integration block reads `req.aim` in a plain Express handler. The SDK types the field ' +
      'only on its own `AIMRequest` interface (src/integrations/express.ts) and does not augment Express\'s ' +
      '`Request`, so the handler as written does not compile under strict TypeScript.',
  },
];

const COUNTED_CODES: ReadonlySet<number> = new Set([2339, 2551, 2576, 2554, 2555, 2575, 2353, 2561, 2559]);

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');

/** The files and folders the walk reads. */
const WALK_FILES = new Set(['README.md', 'sdk/typescript/README.md']);
const WALK_DIRS = ['docs/', 'examples/'];
/** Path segments that mark dependencies, build output or vendored code. */
const LEFT_OUT_SEGMENTS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  '.next',
  'coverage',
  'vendor',
  'vendored',
  'third_party',
  'third-party',
  '.venv',
  'venv',
  'site-packages',
]);
const CODE_TAGS = new Set(['ts', 'typescript']);
/** Where the compiler is told the blocks live, so imports of other packages resolve from this package's node_modules. Nothing is written there. */
const BLOCK_DIR = join(SDK_ROOT, '.docs-typescript-typecheck');
/** The document name the checker's own made-up blocks carry. */
const MADE_UP_DOC = 'made-up.md';

interface CodeBlock {
  /** 1-based position among the document's `ts` and `typescript` blocks. */
  ordinal: number;
  /** 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

interface KeptBlock extends CodeBlock {
  doc: string;
  /** The virtual file name the compiler sees. */
  fileName: string;
}

interface Finding {
  doc: string;
  block: number;
  /** 1-based line in the Markdown file. */
  line: number;
  code: number;
  message: string;
  counted: boolean;
}

/** The fenced code blocks of `markdown` tagged `ts` or `typescript`. */
function codeBlocks(markdown: string): CodeBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: CodeBlock[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (open) {
      const close = line.match(/^(\s*)(`{3,}|~{3,})\s*$/);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        if (CODE_TAGS.has(open.tag)) {
          const indent = open.indent;
          const code = lines
            .slice(open.start + 1, i)
            .map((l) => (l.slice(0, indent).trim() === '' ? l.slice(indent) : l))
            .join('\n');
          blocks.push({ ordinal: blocks.length + 1, firstLine: open.start + 2, code });
        }
        open = null;
      }
      continue;
    }
    const fence = line.match(/^(\s*)(`{3,}|~{3,})\s*([^\s`{]*)/);
    if (fence) {
      open = {
        char: fence[2][0],
        length: fence[2].length,
        indent: fence[1].length,
        tag: fence[3].toLowerCase(),
        start: i,
      };
    }
  }
  return blocks;
}

/** Whether a block imports, re-exports or requires one of `specifiers`. */
function importsFrom(code: string, specifiers: ReadonlySet<string>): boolean {
  const sf = ts.createSourceFile('block.ts', code, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
  let found = false;
  const visit = (node: ts.Node): void => {
    if (found) return;
    let specifier: ts.Expression | undefined;
    if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) specifier = node.moduleSpecifier;
    else if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference)) {
      specifier = node.moduleReference.expression;
    } else if (
      ts.isCallExpression(node) &&
      (node.expression.kind === ts.SyntaxKind.ImportKeyword ||
        (ts.isIdentifier(node.expression) && node.expression.text === 'require'))
    ) {
      specifier = node.arguments[0];
    }
    if (specifier && ts.isStringLiteralLike(specifier) && specifiers.has(specifier.text)) {
      found = true;
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return found;
}

// --- The SDK: its name, and each declared specifier's source file ---

/** The first target path in an exports value, preferring the `types` condition. */
function targetOf(value: unknown): string | null {
  if (typeof value === 'string') return value;
  if (Array.isArray(value)) {
    for (const v of value) {
      const t = targetOf(v);
      if (t) return t;
    }
    return null;
  }
  if (value && typeof value === 'object') {
    const record = value as Record<string, unknown>;
    if ('types' in record) {
      const t = targetOf(record.types);
      if (t) return t;
    }
    for (const v of Object.values(record)) {
      const t = targetOf(v);
      if (t) return t;
    }
  }
  return null;
}

/** The source file a built target stands for: outDir/x.d.ts (or .js, .mjs, .cjs) to rootDir/x.ts; a .json target is itself. */
function sourceOf(target: string, options: ts.CompilerOptions): string | null {
  const abs = resolve(SDK_ROOT, target);
  if (/\.json$/.test(abs)) return existsSync(abs) ? abs : null;
  if (!options.outDir || !options.rootDir) return null;
  const rel = relative(options.outDir, abs);
  if (rel.startsWith('..')) return null;
  const stem = rel.replace(/\.d\.[cm]?ts$|\.[cm]?js$/, '');
  const candidate = join(options.rootDir, `${stem}.ts`);
  return existsSync(candidate) ? candidate : null;
}

interface Sdk {
  packageName: string;
  /** Each specifier package.json declares (`@opena2a/aim-sdk`, `@opena2a/aim-sdk/arp`) to its source file. */
  sources: ReadonlyMap<string, string>;
  options: ts.CompilerOptions;
}

function readSdk(): Sdk {
  const pkg = JSON.parse(readFileSync(join(SDK_ROOT, 'package.json'), 'utf8')) as { name: string; exports: unknown };
  const configPath = join(SDK_ROOT, 'tsconfig.json');
  const config = ts.readConfigFile(configPath, ts.sys.readFile);
  if (config.error) throw new Error(ts.flattenDiagnosticMessageText(config.error.messageText, '\n'));
  const options = ts.parseJsonConfigFileContent(config.config, ts.sys, SDK_ROOT, undefined, configPath).options;

  const field = pkg.exports;
  const map: Record<string, unknown> =
    field && typeof field === 'object' && !Array.isArray(field) && Object.keys(field).every((k) => k.startsWith('.'))
      ? (field as Record<string, unknown>)
      : { '.': field };
  const sources = new Map<string, string>();
  for (const [key, value] of Object.entries(map)) {
    if (key.includes('*')) throw new Error(`exports pattern ${key} is not supported by this test; extend it`);
    const target = targetOf(value);
    const source = target ? sourceOf(target, options) : null;
    if (!source) throw new Error(`exports ${key} -> ${String(target)} maps to no source file`);
    sources.set(key === '.' ? pkg.name : `${pkg.name}${key.slice(1)}`, source);
  }
  return { packageName: pkg.name, sources, options };
}

// --- The documents ---

function trackedMarkdown(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', '*.md'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0)
    .filter((p) => WALK_FILES.has(p) || WALK_DIRS.some((d) => p.startsWith(d)))
    .filter((p) => !p.split('/').some((segment) => LEFT_OUT_SEGMENTS.has(segment)))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

/** The blocks of one document that import from the SDK. */
function keptBlocks(doc: string, markdown: string, specifiers: ReadonlySet<string>): KeptBlock[] {
  return codeBlocks(markdown)
    .filter((b) => importsFrom(b.code, specifiers))
    .map((b) => ({ ...b, doc, fileName: join(BLOCK_DIR, `${doc.replace(/[^A-Za-z0-9]/g, '_')}_block${b.ordinal}.ts`) }));
}

// --- The one program ---

/** Every code in a diagnostic's message chain, its own first. */
function chainCodes(diagnostic: ts.Diagnostic): number[] {
  const codes = [diagnostic.code];
  const walk = (chain: string | ts.DiagnosticMessageChain | undefined): void => {
    if (!chain || typeof chain === 'string') return;
    codes.push(chain.code);
    for (const next of chain.next ?? []) walk(next);
  };
  if (typeof diagnostic.messageText !== 'string') for (const next of diagnostic.messageText.next ?? []) walk(next);
  return codes;
}

/** Type-checks every block in one program and returns each block's diagnostics. */
function typecheck(blocks: readonly KeptBlock[], sdk: Sdk): Finding[] {
  const options: ts.CompilerOptions = {
    ...sdk.options,
    noEmit: true,
    declaration: false,
    declarationMap: false,
    sourceMap: false,
    rootDir: undefined,
    outDir: undefined,
    types: ['node'],
    typeRoots: [join(SDK_ROOT, 'node_modules', '@types')],
    moduleDetection: ts.ModuleDetectionKind.Force,
    paths: Object.fromEntries([...sdk.sources].map(([specifier, file]) => [specifier, [file]])),
  };
  const virtual = new Map(blocks.map((b) => [b.fileName, b.code]));
  const host = ts.createCompilerHost(options, true);
  const { getSourceFile, fileExists, readFile } = host;
  host.fileExists = (f) => virtual.has(f) || fileExists.call(host, f);
  host.readFile = (f) => virtual.get(f) ?? readFile.call(host, f);
  host.getSourceFile = (f, languageVersion, onError, shouldCreate) => {
    const code = virtual.get(f);
    return code !== undefined
      ? ts.createSourceFile(f, code, languageVersion, true, ts.ScriptKind.TS)
      : getSourceFile.call(host, f, languageVersion, onError, shouldCreate);
  };
  const program = ts.createProgram([...virtual.keys()], options, host);

  const findings: Finding[] = [];
  for (const block of blocks) {
    const sf = program.getSourceFile(block.fileName);
    if (!sf) throw new Error(`the compiler read no module for ${block.doc} block ${block.ordinal}`);
    for (const d of [...program.getSyntacticDiagnostics(sf), ...program.getSemanticDiagnostics(sf)]) {
      const { line } = sf.getLineAndCharacterOfPosition(d.start ?? 0);
      findings.push({
        doc: block.doc,
        block: block.ordinal,
        line: block.firstLine + line,
        code: d.code,
        message: `TS${d.code} ${ts.flattenDiagnosticMessageText(d.messageText, ' ')}`,
        counted: chainCodes(d).some((c) => COUNTED_CODES.has(c)),
      });
    }
  }
  return findings;
}

function gapKey(g: { doc: string; block: number; message: string }): string {
  return `${g.doc} block ${g.block}: ${g.message}`;
}

/** The counted findings the list does not hold, and the list's entries that no longer occur or whose block is gone. */
function compareWithList(
  findings: readonly Finding[],
  blocks: readonly KeptBlock[],
  list: readonly KnownGap[]
): { unlisted: string[]; stale: string[] } {
  const counted = findings.filter((f) => f.counted);
  const listed = new Set(list.map(gapKey));
  const found = new Set(counted.map(gapKey));
  const unlisted = [
    ...new Set(counted.filter((f) => !listed.has(gapKey(f))).map((f) => `${gapKey(f)} (line ${f.line})`)),
  ];
  const stale = list
    .filter((g) => !found.has(gapKey(g)))
    .map((g) =>
      blocks.some((b) => b.doc === g.doc && b.ordinal === g.block)
        ? `${gapKey(g)}: no longer occurs`
        : `${gapKey(g)}: the block is gone or no longer imports the SDK`
    );
  return { unlisted, stale };
}

// --- The run: the documents' blocks and the made-up ones, in one program ---

let sdk: Sdk;
let docBlocks: KeptBlock[] = [];
let findings: Finding[] = [];

/** The made-up blocks of the checker's own cases, by name; built once the package name is read. */
const madeUp = new Map<string, KeptBlock>();

function madeUpBlocks(pkg: string): Record<string, string> {
  return {
    'calls a method the client does not have': [
      `import { AIMClient } from '${pkg}';`,
      `const client = new AIMClient({ baseUrl: 'https://aim.example.com' });`,
      `await client.verifyEverything('read:data');`,
    ].join('\n'),
    'gives a wrong number of arguments and an option the options object does not take': [
      `import { AIMClient } from '${pkg}';`,
      `import { verifyAction } from '${pkg}/express';`,
      `const client = new AIMClient({ baseUrl: 'https://aim.example.com', retryForever: true });`,
      `await client.getTrustScore('agent-1');`,
      `verifyAction('data:write', { resource: '/data' }, 'extra');`,
    ].join('\n'),
    'uses the SDK correctly': [
      `import { AIMClient, type VerifyActionOptions } from '${pkg}';`,
      `const client = new AIMClient({ baseUrl: 'https://aim.example.com', timeout: 5000 });`,
      `const options: VerifyActionOptions = { action: 'read:data', resource: '/data', context: { why: 'demo' } };`,
      `const result = await client.verifyAction(options);`,
      `console.log(result, await client.getTrustScore(), client.isAuthenticated());`,
    ].join('\n'),
    'is a fragment: an undeclared name, a top-level await and an unused value': [
      `import { AIMClient } from '${pkg}';`,
      `const unused = new AIMClient();`,
      `await client.methodOfAnUndeclaredName(1, 2, 3);`,
      `undeclaredHelper({ anything: true });`,
    ].join('\n'),
  };
}

beforeAll(() => {
  sdk = readSdk();
  const specifiers = new Set(sdk.sources.keys());
  for (const doc of trackedMarkdown()) {
    docBlocks.push(...keptBlocks(doc, readFileSync(join(REPO_ROOT, doc), 'utf8'), specifiers));
  }
  let ordinal = 0;
  for (const [name, code] of Object.entries(madeUpBlocks(sdk.packageName))) {
    ordinal += 1;
    madeUp.set(name, {
      doc: MADE_UP_DOC,
      ordinal,
      firstLine: 1,
      code,
      fileName: join(BLOCK_DIR, `made_up_block${ordinal}.ts`),
    });
  }
  findings = typecheck([...docBlocks, ...madeUp.values()], sdk);
}, 60_000);

function findingsOf(name: string): Finding[] {
  const block = madeUp.get(name);
  if (!block) throw new Error(`no made-up block named ${name}`);
  return findings.filter((f) => f.doc === MADE_UP_DOC && f.block === block.ordinal);
}

describe('the TypeScript usage checker', () => {
  it('reports a call to a method the SDK client does not have', () => {
    expect(findingsOf('calls a method the client does not have').filter((f) => f.counted).map((f) => f.message)).toEqual([
      "TS2339 Property 'verifyEverything' does not exist on type 'AIMClient'.",
    ]);
  });

  it('reports a wrong argument count and an option the options object does not take, on a subpath too', () => {
    const counted = findingsOf('gives a wrong number of arguments and an option the options object does not take')
      .filter((f) => f.counted)
      .map((f) => f.code)
      .sort();
    expect(counted).toEqual([2353, 2554, 2554]);
  });

  it('reports nothing at all for a block that uses the SDK correctly', () => {
    expect(findingsOf('uses the SDK correctly').map((f) => f.message)).toEqual([]);
  });

  it('does not count what a fragment causes by itself', () => {
    const all = findingsOf('is a fragment: an undeclared name, a top-level await and an unused value');
    expect(all.map((f) => f.code).sort()).toEqual([2304, 2304, 6133]);
    expect(all.filter((f) => f.counted)).toEqual([]);
  });

  it('keeps only the blocks that import from the SDK, by its name and its declared subpaths', () => {
    const specifiers = new Set(sdk.sources.keys());
    const doc = [
      '```typescript',
      `import { AIMClient } from '${sdk.packageName}';`,
      '```',
      '```ts',
      `const { guard } = await import('${sdk.packageName}/arp');`,
      '```',
      '```typescript',
      `import { thing } from '${sdk.packageName}-other';`,
      `import { other } from '${sdk.packageName}/no-such-subpath';`,
      '```',
      '```js',
      `import { AIMClient } from '${sdk.packageName}';`,
      '```',
    ].join('\n');
    expect(keptBlocks('x.md', doc, specifiers).map((b) => [b.ordinal, b.firstLine])).toEqual([
      [1, 2],
      [2, 5],
    ]);
  });

  it('tolerates a listed gap, and reports an unlisted one, a listed one that no longer occurs and one whose block is gone', () => {
    const name = 'gives a wrong number of arguments and an option the options object does not take';
    const block = madeUp.get(name)!;
    const own = findingsOf(name).filter((f) => f.counted);
    const listedFinding = own.find((f) => f.code === 2353)!;
    const list: KnownGap[] = [
      { doc: MADE_UP_DOC, block: block.ordinal, message: listedFinding.message, why: 'listed, still occurs' },
      { doc: MADE_UP_DOC, block: block.ordinal, message: 'TS2339 mended long ago', why: 'listed, no longer occurs' },
      { doc: MADE_UP_DOC, block: 99, message: 'TS2339 anything', why: 'listed, block gone' },
    ];
    const { unlisted, stale } = compareWithList(own, [...madeUp.values()], list);
    expect(unlisted).toHaveLength(2);
    expect(unlisted.every((u) => u.includes('TS2554'))).toBe(true);
    expect(stale).toEqual([
      `${MADE_UP_DOC} block ${block.ordinal}: TS2339 mended long ago: no longer occurs`,
      `${MADE_UP_DOC} block 99: TS2339 anything: the block is gone or no longer imports the SDK`,
    ]);
  });
});

describe("the documents' TypeScript blocks use the SDK as its types allow", () => {
  it('reads blocks that import the SDK from the README of the SDK and from docs/', () => {
    const docs = new Set(docBlocks.map((b) => b.doc));
    expect(docs.has('sdk/typescript/README.md')).toBe(true);
    expect([...docs].some((d) => d.startsWith('docs/'))).toBe(true);
    // The package resolved to its source: no kept block fails to find it.
    const unresolved = findings.filter(
      (f) => f.doc !== MADE_UP_DOC && f.code === 2307 && f.message.includes(`'${sdk.packageName}`)
    );
    expect(unresolved).toEqual([]);
  });

  it('has no counted diagnostic beyond KNOWN_GAPS', () => {
    const docFindings = findings.filter((f) => f.doc !== MADE_UP_DOC);
    expect(compareWithList(docFindings, docBlocks, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only diagnostics that still occur, in blocks that are still there', () => {
    const docFindings = findings.filter((f) => f.doc !== MADE_UP_DOC);
    const { stale } = compareWithList(docFindings, docBlocks, KNOWN_GAPS);
    expect(stale, 'remove these entries from KNOWN_GAPS').toEqual([]);
  });

  it('lists each gap once, with a reason', () => {
    const keys = KNOWN_GAPS.map(gapKey);
    expect(new Set(keys).size).toBe(keys.length);
    expect(KNOWN_GAPS.filter((g) => g.why.trim() === '')).toEqual([]);
  });
});
