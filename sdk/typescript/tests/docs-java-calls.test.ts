import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join } from 'path';

/**
 * The methods the documents' Java code calls on Java SDK classes are methods
 * the SDK's source declares. docs-java-imports.test.ts holds that the classes
 * a block imports exist; this test goes one step further, to the calls made on
 * them. Nothing in the repository's check builds Java, so the calls are read
 * from the text and looked up in sdk/java/src/main/java/org/opena2a/aim.
 *
 * Read (never changed): README.md and every tracked Markdown file under docs/,
 * sdk/java/ and examples/ (vendored and build folders left out). In each
 * fenced block tagged java, the classes the block imports from the SDK are
 * collected (a class import, or every class of a package for a wildcard
 * import). Comments and string literals are blanked first. Then three kinds of
 * call are tied to one of those classes by text alone:
 *
 *   - a static call            `ClassName.method(`
 *   - a constructor call       `new ClassName(`
 *   - a call on a variable     `name.method(`, where the same block declares
 *                              `name` with that class as its written type
 *                              (a local, a field, a parameter, a for-each
 *                              variable).
 *
 * A method call passes when the class's source file, or an SDK class it
 * extends or implements, declares a method of that name (methods every
 * Object, enum or record has, and those of a few JDK supertypes such as
 * Throwable and AutoCloseable, count as declared). A constructor call passes
 * when the class can be constructed from outside: a class, not abstract, with
 * a public constructor or none declared.
 *
 * Not judged, and counted in the line the test prints: calls chained on a
 * returned value, calls on a variable declared with `var` or not declared in
 * the block, calls on a name the block declares with two different SDK types,
 * calls on non-SDK types, and calls whose class extends a JDK or third-party
 * type this test cannot read when the SDK source does not declare the method.
 *
 * KNOWN_GAPS lists the calls that failed when this test was added, by
 * document, class and method. An unlisted failure fails the test, and so does
 * a listed gap that no longer fails, so the list only shrinks. The test also
 * fails if it finds no java block importing the SDK or judges no call.
 */

interface Gap {
  file: string;
  className: string;
  /** The method name, or `new` for a constructor call. */
  method: string;
}

/** Calls the SDK source does not declare today; remove an entry when its document or the SDK is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  // AIMClient declares no builder(); its builder is reached as `new AIMClient.Builder()`.
  { file: 'docs/use-cases/fleet-governance.md', className: 'AIMClient', method: 'builder' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const JAVA_SRC = join(REPO_ROOT, 'sdk', 'java', 'src', 'main', 'java');
const ROOT_PACKAGE = 'org.opena2a.aim';
const SDK_ROOT = join(JAVA_SRC, ...ROOT_PACKAGE.split('.'));
const WALK_FILES = new Set(['README.md']);
const WALK_DIRS = ['docs/', 'sdk/java/', 'examples/'];
const LEFT_OUT_SEGMENTS = new Set([
  'node_modules', 'dist', 'build', 'out', 'target', '.next', 'coverage',
  'vendor', 'vendored', 'third_party', 'third-party', '.venv', 'venv', '.gradle',
]);

/** Methods every class has from java.lang.Object. */
const OBJECT_METHODS = new Set(['equals', 'hashCode', 'toString', 'getClass', 'notify', 'notifyAll', 'wait']);
/** Methods every enum has from java.lang.Enum. */
const ENUM_METHODS = new Set(['values', 'valueOf', 'name', 'ordinal', 'compareTo', 'getDeclaringClass', 'describeConstable']);
const THROWABLE_METHODS = [
  'getMessage', 'getLocalizedMessage', 'getCause', 'initCause', 'printStackTrace', 'getStackTrace',
  'setStackTrace', 'fillInStackTrace', 'addSuppressed', 'getSuppressed',
];
/** JDK supertypes the SDK extends or implements, with the methods they give; any other outside supertype is unreadable. */
const KNOWN_JDK_SUPERTYPES: ReadonlyMap<string, readonly string[]> = new Map([
  ['Throwable', THROWABLE_METHODS],
  ['Exception', THROWABLE_METHODS],
  ['RuntimeException', THROWABLE_METHODS],
  ['Error', THROWABLE_METHODS],
  ['IllegalArgumentException', THROWABLE_METHODS],
  ['IllegalStateException', THROWABLE_METHODS],
  ['AutoCloseable', ['close']],
  ['Closeable', ['close']],
]);
const NOT_A_TYPE = new Set(['return', 'new', 'throw', 'else', 'case', 'yield', 'assert', 'do', 'await', 'instanceof']);

export interface JavaBlock {
  file: string;
  /** The document line of the block's first line of code. */
  firstLine: number;
  /** The block's code with comments and string literals blanked out. */
  code: string;
}

interface Call {
  file: string;
  line: number;
  className: string;
  method: string;
  verdict: Verdict;
}

export type Verdict = 'declared' | 'missing' | 'unknown';

function trackedMarkdown(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', '*.md'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0)
    .filter((p) => WALK_FILES.has(p) || WALK_DIRS.some((d) => p.startsWith(d)))
    .filter((p) => !p.split('/').some((s) => LEFT_OUT_SEGMENTS.has(s)))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

/**
 * Java text with comments and string, text-block and char literals replaced by
 * spaces; newlines are kept so offsets still map to the same lines.
 */
export function blank(src: string): string {
  const out: string[] = [];
  const keep = (c: string) => (c === '\n' ? '\n' : ' ');
  let i = 0;
  const n = src.length;
  const skipTo = (stop: number) => {
    for (; i < stop; i++) out.push(keep(src[i]));
  };
  while (i < n) {
    const c = src[i];
    if (c === '/' && src[i + 1] === '/') {
      const end = src.indexOf('\n', i);
      skipTo(end < 0 ? n : end);
    } else if (c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      skipTo(end < 0 ? n : end + 2);
    } else if (src.startsWith('"""', i)) {
      const end = src.indexOf('"""', i + 3);
      skipTo(end < 0 ? n : end + 3);
    } else if (c === '"' || c === "'") {
      let j = i + 1;
      while (j < n && src[j] !== c && src[j] !== '\n') j += src[j] === '\\' ? 2 : 1;
      skipTo(Math.min(n, src[j] === c ? j + 1 : j));
    } else {
      out.push(c);
      i++;
    }
  }
  return out.join('');
}

/** The java-tagged fenced blocks of a document. */
export function javaBlocks(file: string, markdown: string): JavaBlock[] {
  const out: JavaBlock[] = [];
  const lines = markdown.split(/\r?\n/);
  let open: { char: string; length: number; java: boolean; start: number; body: string[] } | null = null;
  lines.forEach((text, i) => {
    const fence = text.match(/^\s*(`{3,}|~{3,})\s*([^\s`{]*)/);
    if (open) {
      if (fence && fence[1][0] === open.char && fence[1].length >= open.length && fence[2] === '') {
        if (open.java) out.push({ file, firstLine: open.start, code: blank(open.body.join('\n')) });
        open = null;
        return;
      }
      open.body.push(text);
    } else if (fence) {
      open = { char: fence[1][0], length: fence[1].length, java: fence[2].toLowerCase() === 'java', start: i + 2, body: [] };
    }
  });
  return out;
}

const sourceCache = new Map<string, string | null>();
function source(path: string): string | null {
  if (!sourceCache.has(path)) {
    sourceCache.set(path, existsSync(path) && statSync(path).isFile() ? blank(readFileSync(path, 'utf8')) : null);
  }
  return sourceCache.get(path)!;
}

function javaFilesIn(dir: string): string[] {
  if (!existsSync(dir) || !statSync(dir).isDirectory()) return [];
  return readdirSync(dir).filter((f) => f.endsWith('.java')).map((f) => join(dir, f));
}

/**
 * The SDK classes a block imports, simple name to source file. A nested-class
 * import maps to its outer class's file; a wildcard import of a package maps
 * every class file in it. Static imports bring no class name into use.
 */
function importedClasses(code: string, root: string = JAVA_SRC): Map<string, string> {
  const out = new Map<string, string>();
  for (const m of code.matchAll(/^\s*import\s+(static\s+)?([\w.]+?)(\.\*)?\s*;/gm)) {
    if (m[1]) continue;
    const name = m[2];
    if (name !== ROOT_PACKAGE && !name.startsWith(ROOT_PACKAGE + '.')) continue;
    const parts = name.split('.');
    if (m[3]) {
      for (const f of javaFilesIn(join(root, ...parts))) out.set(basename(f, '.java'), f);
      continue;
    }
    for (let k = parts.length - 1; k >= 0; k--) {
      const path = join(root, ...parts.slice(0, k), parts[k] + '.java');
      if (source(path) !== null) {
        out.set(parts[parts.length - 1], path);
        break;
      }
    }
  }
  return out;
}

const escape = (s: string) => s.replace(/[$]/g, '\\$');

/** Whether the source declares a method of that name (a type, then the name, then `(`). */
function declaresMethod(src: string, method: string): boolean {
  // The type ends in a word (`void`, `T`), a `>` (`Map<K, V>`) or a `]` (`String[]`).
  const re = new RegExp(`(?:(?<![\\w$.])([\\w$]+)|[>\\]])\\s+${escape(method)}\\s*\\(`, 'g');
  for (const m of src.matchAll(re)) {
    if (m[1] === undefined || !NOT_A_TYPE.has(m[1])) return true;
  }
  return false;
}

/** The header of the declaration of `className` in its file: kind, modifiers and supertypes. */
function typeHeader(src: string, className: string): { kind: string; modifiers: string; supertypes: string[]; recordComponents: string } | null {
  const re = new RegExp(`((?:\\b(?:public|protected|private|abstract|final|static|sealed|non-sealed|strictfp)\\s+)*)(class|interface|enum|record|@interface)\\s+${escape(className)}\\b`);
  const m = re.exec(src);
  if (!m) return null;
  let rest = src.slice(m.index + m[0].length);
  rest = rest.slice(0, rest.indexOf('{') < 0 ? rest.length : rest.indexOf('{'));
  // Drop type parameters and arguments, innermost first.
  let prev = '';
  while (prev !== rest) {
    prev = rest;
    rest = rest.replace(/<[^<>]*>/g, '');
  }
  let recordComponents = '';
  if (m[2] === 'record') {
    const close = rest.indexOf(')');
    recordComponents = rest.slice(rest.indexOf('(') + 1, close < 0 ? rest.length : close);
    rest = close < 0 ? '' : rest.slice(close + 1);
  }
  const supertypes: string[] = [];
  for (const clause of rest.matchAll(/\b(extends|implements)\s+([\w$.,\s]+?)(?=\b(?:extends|implements|permits)\b|$)/g)) {
    supertypes.push(...clause[2].split(',').map((s) => s.trim()).filter((s) => s.length > 0));
  }
  return { kind: m[2], modifiers: m[1], supertypes, recordComponents };
}

/** The SDK source file of a type named in an SDK file, or null when it is outside the SDK. */
function resolveType(fromFile: string, src: string, name: string, root: string): string | null {
  if (name.startsWith(ROOT_PACKAGE + '.')) {
    const parts = name.split('.');
    for (let k = parts.length - 1; k >= 0; k--) {
      const path = join(root, ...parts.slice(0, k), parts[k] + '.java');
      if (source(path) !== null) return path;
    }
    return null;
  }
  const first = name.split('.')[0];
  for (const m of src.matchAll(/^\s*import\s+([\w.]+)\s*;/gm)) {
    if (m[1].split('.').pop() === first) return resolveType(fromFile, src, m[1], root);
  }
  const samePackage = join(dirname(fromFile), first + '.java');
  if (source(samePackage) !== null) return samePackage;
  for (const m of src.matchAll(/^\s*import\s+([\w.]+)\.\*\s*;/gm)) {
    if (!m[1].startsWith(ROOT_PACKAGE)) continue;
    const path = join(root, ...m[1].split('.'), first + '.java');
    if (source(path) !== null) return path;
  }
  return null;
}

/** Whether the class in `file`, or an SDK supertype, declares the method. */
export function methodVerdict(file: string, className: string, method: string, root: string = JAVA_SRC, seen = new Set<string>()): Verdict {
  const src = source(file);
  if (src === null || seen.has(file)) return 'unknown';
  seen.add(file);
  if (OBJECT_METHODS.has(method) || declaresMethod(src, method)) return 'declared';
  const header = typeHeader(src, className);
  if (header === null) return 'unknown';
  if (header.kind === 'enum' && ENUM_METHODS.has(method)) return 'declared';
  if (header.kind === 'record' && new RegExp(`\\b${escape(method)}\\s*(,|$)`).test(header.recordComponents.trim())) return 'declared';
  let unknown = false;
  for (const sup of header.supertypes) {
    const supFile = resolveType(file, src, sup, root);
    const simple = sup.split('.').pop()!;
    if (supFile !== null) {
      const v = methodVerdict(supFile, simple, method, root, seen);
      if (v === 'declared') return 'declared';
      if (v === 'unknown') unknown = true;
    } else {
      const known = KNOWN_JDK_SUPERTYPES.get(simple);
      if (known === undefined) unknown = true;
      else if (known.includes(method)) return 'declared';
    }
  }
  return unknown ? 'unknown' : 'missing';
}

/** Whether code outside the SDK can write `new ClassName(...)`. */
export function constructorVerdict(file: string, className: string): Verdict {
  const src = source(file);
  if (src === null) return 'unknown';
  const header = typeHeader(src, className);
  if (header === null) return 'unknown';
  if (header.kind !== 'class' && header.kind !== 'record') return 'missing';
  if (/\babstract\b/.test(header.modifiers)) return 'missing';
  const ctors: boolean[] = [];
  for (const m of src.matchAll(new RegExp(`(?<![\\w$.@])${escape(className)}\\s*\\(`, 'g'))) {
    const before = src.slice(0, m.index);
    if (/\bnew\s*$/.test(before)) continue;
    const start = Math.max(before.lastIndexOf(';'), before.lastIndexOf('{'), before.lastIndexOf('}'));
    ctors.push(/\bpublic\b/.test(before.slice(start + 1)));
  }
  return ctors.length === 0 || ctors.some((p) => p) ? 'declared' : 'missing';
}

const lineOf = (code: string, offset: number) => code.slice(0, offset).split('\n').length - 1;

/** The calls of a block tied to an SDK class, judged; and how many calls it left unjudged. */
function judgeBlock(block: JavaBlock, root: string = JAVA_SRC): { imported: number; calls: Call[]; unjudged: number } {
  const { code } = block;
  const classes = importedClasses(code, root);
  const calls: Call[] = [];
  const judgedAt = new Set<number>();
  const add = (offset: number, className: string, method: string, verdict: Verdict) => {
    if (verdict === 'unknown') return;
    judgedAt.add(offset);
    calls.push({ file: block.file, line: block.firstLine + lineOf(code, offset), className, method, verdict });
  };

  const declared = new Map<string, Set<string>>();
  for (const [cls, file] of classes) {
    const c = escape(cls);
    for (const m of code.matchAll(new RegExp(`(?<![\\w$.])${c}\\s*\\.\\s*([A-Za-z_$][\\w$]*)\\s*\\(`, 'g'))) {
      if (/\bnew\s*$/.test(code.slice(0, m.index))) continue;
      add(m.index + m[0].lastIndexOf(m[1]), cls, m[1], methodVerdict(file, cls, m[1], root));
    }
    for (const m of code.matchAll(new RegExp(`(?<![\\w$.])new\\s+${c}\\s*(?:<[^<>()]*>)?\\s*\\(`, 'g'))) {
      add(m.index, cls, 'new', constructorVerdict(file, cls));
    }
    for (const m of code.matchAll(new RegExp(`(?<![\\w$.])${c}\\s+([A-Za-z_$][\\w$]*)\\s*(?=[=;,):])`, 'g'))) {
      if (NOT_A_TYPE.has(m[1])) continue;
      if (!declared.has(m[1])) declared.set(m[1], new Set());
      declared.get(m[1])!.add(cls);
    }
  }
  for (const [name, types] of declared) {
    if (types.size !== 1) continue;
    const cls = [...types][0];
    const file = classes.get(cls)!;
    for (const m of code.matchAll(new RegExp(`(?<![\\w$.])${escape(name)}\\s*\\.\\s*([A-Za-z_$][\\w$]*)\\s*\\(`, 'g'))) {
      add(m.index + m[0].lastIndexOf(m[1]), cls, m[1], methodVerdict(file, cls, m[1], root));
    }
  }

  let unjudged = 0;
  for (const m of code.matchAll(/\.\s*([A-Za-z_$][\w$]*)\s*\(/g)) {
    if (!judgedAt.has(m.index + m[0].indexOf(m[1]))) unjudged++;
  }
  for (const m of code.matchAll(/(?<![\w$.])new\s+[\w$.]+\s*(?:<[^<>()]*>)?\s*\(/g)) {
    if (!judgedAt.has(m.index)) unjudged++;
  }
  return { imported: classes.size, calls, unjudged };
}

const keyOf = (g: { file: string; className: string; method: string }) => `${g.file}\0${g.className}\0${g.method}`;
const describeGap = (g: { file: string; className: string; method: string }) =>
  `${g.file}: ${g.className}${g.method === 'new' ? ' constructor (new)' : '.' + g.method + '()'}`;

function check(calls: Call[], gaps: readonly Gap[]) {
  const listed = new Set(gaps.map(keyOf));
  const missing = calls.filter((c) => c.verdict === 'missing');
  const missingKeys = new Set(missing.map(keyOf));
  const unlisted = [...new Set(missing.filter((c) => !listed.has(keyOf(c))).map((c) => `${describeGap(c)} (line ${c.line})`))];
  const stale = gaps.filter((g) => !missingKeys.has(keyOf(g))).map((g) => `${describeGap(g)} (no longer fails)`);
  return { unlisted, stale };
}

describe('Java calls on SDK classes in the documents', () => {
  const blocks = trackedMarkdown().flatMap((f) => javaBlocks(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const judged = blocks.map((b) => judgeBlock(b)).filter((r) => r.imported > 0);
  const calls = judged.flatMap((r) => r.calls);
  const unjudged = judged.reduce((n, r) => n + r.unjudged, 0);
  console.log(
    `docs-java-calls: ${judged.length} java blocks import the SDK; ${calls.length} calls judged ` +
      `(${calls.filter((c) => c.verdict === 'missing').length} not declared); ${unjudged} calls left unjudged`,
  );

  it('finds java blocks that import the SDK, and judges at least one call', () => {
    expect(existsSync(SDK_ROOT)).toBe(true);
    expect(judged.length).toBeGreaterThan(0);
    expect(calls.length).toBeGreaterThan(0);
  });

  it('finds every judged call declared in the SDK source, apart from the listed gaps', () => {
    expect(check(calls, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that no longer fails', () => {
    expect(check(calls, KNOWN_GAPS).stale).toEqual([]);
  });

  it('ties static, constructor and typed-variable calls to imported classes, and leaves the rest unjudged', () => {
    const md = [
      '```java',
      'import org.opena2a.aim.client.AIMClient;',
      'import org.opena2a.aim.security.RiskDetector;',
      '',
      'AIMClient agent = AIMClient.secure("a.noSuchCall()");',
      'agent.performAction("x", "y", () -> null); // agent.alsoNoSuchCall()',
      'agent.noSuchMethod();',
      'AIMClient.noSuchFactory();',
      'var other = AIMClient.secure("b");',
      'other.noSuchMethodEither();',
      'RiskDetector.getInstance().noSuchChained();',
      'new RiskDetector();',
      '```',
      '```python',
      'AIMClient.notJava()',
      '```',
    ].join('\n');
    const blocksRead = javaBlocks('d.md', md);
    expect(blocksRead).toHaveLength(1);
    const r = judgeBlock(blocksRead[0]);
    expect(r.calls.map((c) => [c.line, c.className, c.method, c.verdict])).toEqual([
      [5, 'AIMClient', 'secure', 'declared'],
      [8, 'AIMClient', 'noSuchFactory', 'missing'],
      [9, 'AIMClient', 'secure', 'declared'],
      [11, 'RiskDetector', 'getInstance', 'declared'],
      [12, 'RiskDetector', 'new', 'missing'],
      [6, 'AIMClient', 'performAction', 'declared'],
      [7, 'AIMClient', 'noSuchMethod', 'missing'],
    ]);
    // other.noSuchMethodEither() (var) and .noSuchChained() (chained)
    expect(r.unjudged).toBe(2);
  });

  it('finds inherited methods in SDK supertypes and in known JDK supertypes', () => {
    const exceptions = join(SDK_ROOT, 'exceptions');
    expect(methodVerdict(join(exceptions, 'ActionDeniedException.java'), 'ActionDeniedException', 'getMessage')).toBe('declared');
    expect(methodVerdict(join(exceptions, 'ActionDeniedException.java'), 'ActionDeniedException', 'noSuchMethod')).toBe('missing');
    expect(methodVerdict(join(SDK_ROOT, 'client', 'AIMClient.java'), 'AIMClient', 'close')).toBe('declared');
    expect(methodVerdict(join(SDK_ROOT, 'client', 'AgentType.java'), 'AgentType', 'valueOf')).toBe('declared');
    expect(methodVerdict(join(SDK_ROOT, 'atx', 'AtxSignature.java'), 'AtxSignature', 'keyId')).toBe('declared');
  });

  it('blanks comments and string literals but keeps lines', () => {
    const code = 'a("x.y(") // b.c()\n/* d.e() */ f.g(\'h\');';
    const b = blank(code);
    expect(b.split('\n')).toHaveLength(2);
    expect(b).not.toMatch(/[ybcdeh]/);
    expect(b).toMatch(/f\.g\(/);
  });

  it('fails an unlisted gap and a stale listing', () => {
    const one: Call[] = [{ file: 'x.md', line: 1, className: 'AIMClient', method: 'nope', verdict: 'missing' }];
    expect(check(one, []).unlisted).toHaveLength(1);
    expect(check(one, [{ file: 'x.md', className: 'AIMClient', method: 'nope' }])).toEqual({ unlisted: [], stale: [] });
    const fine: Call[] = [{ file: 'x.md', line: 1, className: 'AIMClient', method: 'secure', verdict: 'declared' }];
    expect(check(fine, [{ file: 'x.md', className: 'AIMClient', method: 'secure' }]).stale).toHaveLength(1);
  });
});
