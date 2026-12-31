import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every method the Java code of the repository's Markdown calls on a class of
 * the Java SDK is a method that class has in sdk/java/src/main/java.
 *
 * The repository's check runs no Maven and no JVM, so a snippet that calls a
 * method the SDK renamed or never had is met first by the reader who copies
 * it. tests/markdown-java-imports.test.ts holds the classes the snippets
 * import; this test holds the methods they call. tests/docs-java-calls.test.ts
 * judges the calls of the blocks that import the SDK, in README.md, docs/,
 * sdk/java/ and examples/; this test also reads the blocks that import
 * nothing, in every tracked page, takes a variable from `var x = new ...`,
 * and says of each gap what is wrong. It reads files only.
 *
 * - Pages: the set tests/markdown-java-imports.test.ts reads: every file
 *   `git ls-files` names whose name ends in .md, .markdown or .mdx. That takes
 *   in README.md, sdk/java/README.md and the pages under docs/ and examples/.
 * - Blocks: fenced code blocks (``` or ~~~) whose info string opens with
 *   `java`, in any letter case. Comments are blanked and the text of string
 *   literals is emptied first, so a call in either is not read.
 * - An SDK class: a class, interface, enum or record declared under
 *   sdk/java/src/main/java, top-level or nested. A block names one by its
 *   simple name (`AIMClient`), through a nested name (`AIMClient.Builder`) or
 *   in full (`org.opena2a.aim.client.AIMClient`). A simple name is not taken
 *   for the SDK's when the block imports that name from another package, when
 *   the block declares a type of that name itself, or when two SDK packages
 *   have a class of that name and no import of the block picks one.
 * - Judged calls, `x.method(`, where the block itself shows the class of x:
 *     a static call           `SdkClass.method(`;
 *     a typed variable        `x.method(`, where the block declares x with an
 *                             SDK class as its written type: a local, a
 *                             field, a parameter, a for-each or a catch
 *                             variable;
 *     a variable from `new`   `x.method(`, where the block has
 *                             `var x = new SdkClass(...);` or assigns
 *                             `x = new SdkClass(...);` and gives x no type.
 *   A declaration holds to the end of its braces; a parameter, a catch, a
 *   for-each and a lambda variable to the end of the body that follows. A
 *   name that two declarations in scope give two types, or that `var` takes
 *   from anything but `new SdkClass(...);`, is not judged.
 * - Not judged, counted and printed by reason: a call on the value another
 *   call or a `new` expression returns (`new AIMClient.Builder().name(`), on
 *   a field or a constant (`AgentType.CLAUDE.name(`), on a variable the block
 *   does not show to be of an SDK class, on a class that is not the SDK's, and
 *   a call to a method the SDK class does not declare when the class inherits
 *   from a type outside sdk/java that this test cannot read. A call with no
 *   receiver (`run(`) and a constructor (`new AIMClient(`) are not calls on x
 *   and are not counted.
 * - A method exists, names compared only (no argument types, no `static`):
 *     the class's body declares a method of that name that is not `private`;
 *     a type it extends or implements inside sdk/java does, at any depth;
 *     it is a method every object has (OBJECT_METHODS), every enum has
 *     (ENUM_METHODS), or the accessor of a record's component;
 *     a JDK type it extends or implements, at any depth, gives it and
 *     JDK_SUPERTYPES lists that type's methods.
 * - Annotations that generate methods: the sources use none. No file under
 *   sdk/java/src/main/java imports Lombok (@Data, @Getter, @Setter, @Builder,
 *   @Value, @With), AutoValue or Immutables; the annotations they do use
 *   (@JsonProperty, @JsonCreator, @JsonIgnoreProperties, @Override, ...) add
 *   no method. The only generated methods are the accessors of the records'
 *   components, which Java itself generates and which are counted above. A
 *   test below fails the day a generating annotation is imported, so that its
 *   names are taught to this test before a call to one is reported as a gap.
 *
 * KNOWN_GAPS lists the calls to a method the class lacks. An unlisted gap
 * fails the test, and so does a listed entry that is no longer a gap, so the
 * list only shrinks. No Markdown and no SDK source is mended here: the list is
 * the record of what later work must mend.
 */

interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The SDK class in full: package, then the class, then any nested class. */
  className: string;
  method: string;
  /** One line saying what is wrong. */
  reason: string;
}

/** The calls to mend. Remove an entry when its page or the SDK is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'docs/use-cases/fleet-governance.md',
    className: 'org.opena2a.aim.client.AIMClient',
    method: 'builder',
    reason: 'AIMClient declares no builder(); its builder is the nested class, reached as `new AIMClient.Builder()`.',
  },
];

/** Markdown files this test does not read, each with the reason. Empty: no tracked page is left out. */
const LEFT_OUT: readonly { file: string; reason: string }[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const JAVA_SOURCES = 'sdk/java/src/main/java';
const MARKDOWN = /\.(md|markdown|mdx)$/i;

/** The public methods of java.lang.Object, which every object, interface value, record and enum has. */
const OBJECT_METHODS: ReadonlySet<string> = new Set(['equals', 'hashCode', 'toString', 'getClass', 'notify', 'notifyAll', 'wait']);
/** The methods every enum has from java.lang.Enum and from the compiler (`values`, `valueOf`). */
const ENUM_METHODS: ReadonlySet<string> = new Set([
  'values', 'valueOf', 'name', 'ordinal', 'compareTo', 'getDeclaringClass', 'describeConstable',
]);
const THROWABLE_METHODS = [
  'getMessage', 'getLocalizedMessage', 'getCause', 'initCause', 'printStackTrace', 'getStackTrace',
  'setStackTrace', 'fillInStackTrace', 'addSuppressed', 'getSuppressed',
];
/**
 * JDK types the SDK's classes extend or implement, by simple name, with the
 * public methods they give. A supertype outside sdk/java that is not here is
 * one this test cannot read: a call the SDK class does not declare is then not
 * judged, and is counted under `outside supertype`.
 */
const JDK_SUPERTYPES: ReadonlyMap<string, readonly string[]> = new Map([
  ['Throwable', THROWABLE_METHODS],
  ['Exception', THROWABLE_METHODS],
  ['RuntimeException', THROWABLE_METHODS],
  ['IllegalArgumentException', THROWABLE_METHODS],
  ['IllegalStateException', THROWABLE_METHODS],
  ['Error', THROWABLE_METHODS],
  ['AutoCloseable', ['close']],
  ['Closeable', ['close']],
  ['Runnable', ['run']],
  ['Serializable', []],
  ['Cloneable', []],
]);
/** Packages whose annotations generate methods at build time. The sources import none of them. */
const GENERATING_PACKAGES = ['lombok', 'com.google.auto.value', 'org.immutables'];

// --- The pages ---

function trackedFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((path) => path.length > 0);
}

/** The tracked Markdown files, relative to the repository's root, LEFT_OUT aside. */
function trackedMarkdown(): string[] {
  const leftOut = new Set(LEFT_OUT.map((entry) => entry.file));
  return trackedFiles()
    .filter((path) => MARKDOWN.test(path) && !leftOut.has(path))
    .filter((path) => lstatSync(join(REPO_ROOT, path), { throwIfNoEntry: false })?.isFile() === true)
    .sort();
}

interface JavaBlock {
  /** The 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

/** The first word of a fence's info string, lower-cased: `java` for `Java title="x"` and for `{.java}`. */
function fenceTag(info: string): string {
  const word = info.split(/[\s,;:={}]+/).find((part) => part.length > 0) ?? '';
  return word.replace(/^\./, '').toLowerCase();
}

/** The fenced code blocks of `markdown` marked as Java. A fence left open runs to the end of the file. */
function javaBlocks(markdown: string): JavaBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: JavaBlock[] = [];
  let open: { char: string; length: number; java: boolean; quoted: boolean; firstLine: number; code: string[] } | null = null;
  const close = () => {
    if (open?.java) blocks.push({ firstLine: open.firstLine, code: open.code.join('\n') });
    open = null;
  };
  lines.forEach((text, index) => {
    const fence = /^([ \t]*(?:>[ \t]?)*)[ \t]*(`{3,}|~{3,})(.*)$/.exec(text);
    if (open) {
      if (fence && fence[2][0] === open.char && fence[2].length >= open.length && fence[3].trim() === '') {
        close();
        return;
      }
      open.code.push(open.quoted ? text.replace(/^[ \t]*(?:>[ \t]?)+/, '') : text);
      return;
    }
    if (!fence) return;
    const info = fence[3].trim();
    // A backtick fence's info string holds no backtick: ```` ```java``` ```` on one line is inline code.
    if (fence[2][0] === '`' && info.includes('`')) return;
    open = {
      char: fence[2][0],
      length: fence[2].length,
      java: fenceTag(info) === 'java',
      quoted: fence[1].includes('>'),
      firstLine: index + 2,
      code: [],
    };
  });
  close();
  return blocks;
}

// --- Reading Java as text ---

/**
 * `source` with its comments replaced by spaces and the text of its string,
 * text-block and character literals replaced by spaces between their quotes.
 * Line breaks are kept, so every remaining character stands where it stood.
 * The quotes stay, so `"a".trim()` is still a call on a literal and not on
 * whatever name stands before the literal.
 */
function blankJava(source: string): string {
  const out: string[] = [];
  const length = source.length;
  let codeFrom = 0;
  let i = 0;
  const blank = (to: number, keep: number) => {
    const from = Math.min(to, i + keep);
    const until = Math.max(from, to - keep);
    out.push(source.slice(codeFrom, from), source.slice(from, until).replace(/[^\r\n]/g, ' '), source.slice(until, to));
    i = to;
    codeFrom = to;
  };
  while (i < length) {
    const char = source[i];
    if (char === '/' && source[i + 1] === '/') {
      const end = source.indexOf('\n', i);
      blank(end < 0 ? length : end, 0);
    } else if (char === '/' && source[i + 1] === '*') {
      const end = source.indexOf('*/', i + 2);
      blank(end < 0 ? length : end + 2, 0);
    } else if (source.startsWith('"""', i)) {
      let end = i + 3;
      while (end < length && !source.startsWith('"""', end)) end += source[end] === '\\' ? 2 : 1;
      blank(Math.min(length, end + 3), 1);
    } else if (char === '"' || char === "'") {
      let end = i + 1;
      while (end < length && source[end] !== char && source[end] !== '\n') end += source[end] === '\\' ? 2 : 1;
      if (source[end] === char) {
        blank(end + 1, 1);
      } else {
        // A literal left open on its line: its text goes, and a quote closes it.
        blank(Math.min(length, end), 1);
        out.push(char);
      }
    } else {
      i++;
    }
  }
  out.push(source.slice(codeFrom));
  return out.join('');
}

interface Token {
  text: string;
  /** Whether the token is a name or a keyword, as opposed to a number or punctuation. */
  word: boolean;
  /** The 0-based line of the token in the text it was read from. */
  line: number;
}

function tokenize(blanked: string): Token[] {
  const tokens: Token[] = [];
  let line = 0;
  let counted = 0;
  for (const match of blanked.matchAll(/[A-Za-z_$][\w$]*|\d[\w.]*|->|\S/g)) {
    for (; counted < match.index; counted++) if (blanked[counted] === '\n') line++;
    tokens.push({ text: match[0], word: /^[A-Za-z_$]/.test(match[0]), line });
  }
  return tokens;
}

/** A type the SDK's sources declare. */
interface TypeNode {
  name: string;
  /** `class`, `interface`, `enum` or `record`; an annotation type reads as `interface`. */
  kind: string;
  /** The package, the class and any nested class: `a.b.C.Inner`. */
  qualified: string;
  /** The source file, relative to the source root: `a/b/C.java`. */
  path: string;
  outer: TypeNode | null;
  types: TypeNode[];
  /** The methods the body declares that are not `private`, and a record's accessors. */
  methods: Set<string>;
  /** The methods the body declares as `private` and in no other way. */
  privateMethods: Set<string>;
  /** The names after `extends` and `implements`, type arguments dropped: `AIMException`, `java.io.Closeable`. */
  supertypes: string[];
}

const OPENERS = new Set(['(', '{', '[']);
const CLOSERS = new Set([')', '}', ']']);

/** The index after the bracket that closes the one at `at`. */
function skipBalanced(tokens: Token[], at: number): number {
  let depth = 0;
  let i = at;
  do {
    if (OPENERS.has(tokens[i].text)) depth++;
    else if (CLOSERS.has(tokens[i].text)) depth--;
    i++;
  } while (depth > 0 && i < tokens.length);
  return i;
}

/** The index after the `>` that closes the `<` at `at`, or `at` when it closes nowhere before a `;` or a brace. */
function skipAngles(tokens: Token[], at: number): number {
  let depth = 0;
  for (let i = at; i < tokens.length; i++) {
    const text = tokens[i].text;
    if (text === '<') depth++;
    else if (text === '>') {
      depth--;
      if (depth === 0) return i + 1;
    } else if (text === ';' || text === '{' || text === '}' || text === '(' || text === ')' || text === '=') return at;
  }
  return at;
}

/** The index after the annotation whose `@` is at `at`, its arguments included. */
function skipAnnotation(tokens: Token[], at: number): number {
  let i = at + 1;
  if (tokens[i]?.word) i++;
  while (tokens[i]?.text === '.' && tokens[i + 1]?.word) i += 2;
  return tokens[i]?.text === '(' ? skipBalanced(tokens, i) : i;
}

/** Whether the token at `at` opens a type declaration: `class X`, `interface X`, `enum X` or `record X(`. */
function opensType(tokens: Token[], at: number): boolean {
  const text = tokens[at].text;
  if (!tokens[at + 1]?.word) return false;
  if (text === 'class' || text === 'interface' || text === 'enum') return tokens[at - 1]?.text !== '.';
  // `record` is a keyword only where a record is declared: `record Point(` or `record Pair<`.
  return text === 'record' && (tokens[at + 2]?.text === '(' || tokens[at + 2]?.text === '<');
}

interface FileScope {
  path: string;
  packageName: string;
}

/** Reads the type declared at `at` into `parent` (or into `top` for a top-level type); returns the index after its body. */
function parseType(tokens: Token[], at: number, parent: TypeNode | null, top: TypeNode[], scope: FileScope): number {
  const name = tokens[at + 1].text;
  const node: TypeNode = {
    name,
    kind: tokens[at].text,
    qualified: parent ? `${parent.qualified}.${name}` : scope.packageName === '' ? name : `${scope.packageName}.${name}`,
    path: scope.path,
    outer: parent,
    types: [],
    methods: new Set(),
    privateMethods: new Set(),
    supertypes: [],
  };
  (parent ? parent.types : top).push(node);
  let i = at + 2;
  let angle = 0;
  let inSupertypes = false;
  // To the body: type parameters, a record's header, and the extends, implements and permits lists.
  while (i < tokens.length && tokens[i].text !== '{' && tokens[i].text !== ';') {
    const { text, word } = tokens[i];
    if (text === '(') {
      const end = skipBalanced(tokens, i);
      // A record's components: the name before each `,` and before the `)`, outside type arguments.
      if (node.kind === 'record' && angle === 0) {
        let inner = 0;
        for (let k = i + 1; k < end - 1; k++) {
          if (tokens[k].text === '<') inner++;
          else if (tokens[k].text === '>') inner = Math.max(0, inner - 1);
          else if (tokens[k].text === '@') k = skipAnnotation(tokens, k) - 1;
          else if (inner === 0 && tokens[k].word && (tokens[k + 1].text === ',' || k + 1 === end - 1)) node.methods.add(tokens[k].text);
        }
      }
      i = end;
      continue;
    }
    if (text === '<') angle++;
    else if (text === '>') angle = Math.max(0, angle - 1);
    else if (angle === 0 && (text === 'extends' || text === 'implements')) inSupertypes = true;
    else if (angle === 0 && text === 'permits') inSupertypes = false;
    else if (angle === 0 && inSupertypes && word && tokens[i - 1].text !== '.') {
      let dotted = text;
      while (tokens[i + 1]?.text === '.' && tokens[i + 2]?.word) {
        dotted += '.' + tokens[i + 2].text;
        i += 2;
      }
      node.supertypes.push(dotted);
    }
    i++;
  }
  return tokens[i]?.text === '{' ? parseBody(tokens, i + 1, node, top, scope) : i;
}

/** The index after an enum's constants, from the first token of its body. */
function skipEnumConstants(tokens: Token[], from: number): number {
  let i = from;
  while (i < tokens.length) {
    while (tokens[i]?.text === '@') i = skipAnnotation(tokens, i);
    if (!tokens[i]?.word) break;
    i++;
    if (tokens[i]?.text === '(') i = skipBalanced(tokens, i);
    if (tokens[i]?.text === '{') i = skipBalanced(tokens, i);
    if (tokens[i]?.text !== ',') break;
    i++;
  }
  return i;
}

/**
 * Reads the methods and nested types of `node` (of the file, when `node` is
 * null) from the first token of the body, and returns the index after the
 * brace that closes it. Method bodies, initializers and annotation arguments
 * are stepped over, so a call or a class inside a method is not taken for a
 * member.
 */
function parseBody(tokens: Token[], from: number, node: TypeNode | null, top: TypeNode[], scope: FileScope): number {
  let i = node?.kind === 'enum' ? skipEnumConstants(tokens, from) : from;
  // The depth of `<...>` in a declaration, and whether the declaration being read carries `private`.
  let angle = 0;
  let isPrivate = false;
  while (i < tokens.length) {
    const { text, word } = tokens[i];
    if (text === '}') return i + 1;
    if (text === ';') {
      angle = 0;
      isPrivate = false;
      i++;
    } else if (OPENERS.has(text)) {
      i = skipBalanced(tokens, i);
      if (text === '{') {
        angle = 0;
        isPrivate = false;
      }
    } else if (text === '@' && tokens[i + 1]?.text !== 'interface') {
      i = skipAnnotation(tokens, i);
    } else if (opensType(tokens, i)) {
      i = parseType(tokens, i, node, top, scope);
      angle = 0;
      isPrivate = false;
    } else if (text === '<') {
      angle++;
      i++;
    } else if (text === '>') {
      angle = Math.max(0, angle - 1);
      i++;
    } else if (word && angle === 0) {
      if (text === 'private') isPrivate = true;
      const after = tokens[i + 1]?.text;
      if (after === '(') {
        // A method; a constructor carries the type's own name and is no method.
        if (node && text !== node.name) (isPrivate ? node.privateMethods : node.methods).add(text);
        i = skipBalanced(tokens, i + 1);
        // Past a throws list or an annotation element's default, to the body or the semicolon.
        while (i < tokens.length && !['{', ';', '}'].includes(tokens[i].text)) i++;
      } else if (after === '=') {
        // A field's initializer, to the end of the declaration: a lambda or a call in it is no member.
        i += 2;
        while (i < tokens.length && tokens[i].text !== ';' && tokens[i].text !== '}') {
          i = OPENERS.has(tokens[i].text) ? skipBalanced(tokens, i) : i + 1;
        }
      } else {
        i++;
      }
    } else {
      i++;
    }
  }
  return i;
}

// --- The SDK's sources ---

interface SourceFile {
  packageName: string;
  /** `import a.b.C;` as `a.b.C`, `import a.b.*;` as `a.b.*`; static imports aside. */
  imports: string[];
  types: TypeNode[];
}

interface Sdk {
  files: Map<string, SourceFile>;
  /** Every type by its full name, nested types included. */
  byQualified: Map<string, TypeNode>;
  /** The top-level types by simple name; two packages may share one. */
  bySimple: Map<string, TypeNode[]>;
  packages: Set<string>;
}

const IMPORT = /(?<![\w$.])import\s+(static\s+)?([A-Za-z_$][\w$]*(?:\s*\.\s*[A-Za-z_$][\w$]*)*)(\s*\.\s*\*)?/g;

/** The imports of blanked Java text that are not static, a wildcard one as `a.b.*`. */
function importsOf(blanked: string): string[] {
  const out: string[] = [];
  for (const match of blanked.matchAll(IMPORT)) {
    if (match[1] === undefined) out.push(match[2].replace(/\s+/g, '') + (match[3] !== undefined ? '.*' : ''));
  }
  return out;
}

/** The .java files under `dir`, read with fs: `a/b/C.java` to its text. */
function readSources(dir: string, prefix = ''): Map<string, string> {
  const out = new Map<string, string>();
  for (const name of readdirSync(dir).sort()) {
    const full = join(dir, name);
    const stat = lstatSync(full);
    if (stat.isDirectory()) {
      for (const [path, text] of readSources(full, `${prefix}${name}/`)) out.set(path, text);
    } else if (stat.isFile() && name.endsWith('.java')) {
      out.set(prefix + name, readFileSync(full, 'utf8'));
    }
  }
  return out;
}

function sdkFrom(sources: ReadonlyMap<string, string>): Sdk {
  const sdk: Sdk = { files: new Map(), byQualified: new Map(), bySimple: new Map(), packages: new Set() };
  for (const [path, text] of sources) {
    const blanked = blankJava(text);
    const declared = /(?:^|[;\s])package\s+([A-Za-z_$][\w$]*(?:\s*\.\s*[A-Za-z_$][\w$]*)*)\s*;/.exec(blanked);
    const packageName = declared ? declared[1].replace(/\s+/g, '') : '';
    const tokens = tokenize(blanked);
    const types: TypeNode[] = [];
    let i = 0;
    while (i < tokens.length) i = parseBody(tokens, i, null, types, { path, packageName });
    sdk.files.set(path, { packageName, imports: importsOf(blanked), types });
    sdk.packages.add(packageName);
    const index = (node: TypeNode) => {
      sdk.byQualified.set(node.qualified, node);
      node.types.forEach(index);
    };
    for (const node of types) {
      index(node);
      sdk.bySimple.set(node.name, [...(sdk.bySimple.get(node.name) ?? []), node]);
    }
  }
  return sdk;
}

/** The type `dotted` names where the sources write it in `from`'s file, or null when it is outside the SDK. */
function resolveInSource(sdk: Sdk, from: TypeNode, dotted: string): TypeNode | null {
  const full = sdk.byQualified.get(dotted);
  if (full) return full;
  const [first, ...rest] = dotted.split('.');
  const file = sdk.files.get(from.path)!;
  let start: TypeNode | undefined;
  // A nested type of the class or of a class around it, then an import, the package, a wildcard import.
  for (let around: TypeNode | null = from; around && !start; around = around.outer) {
    start = around.name === first ? around : around.types.find((type) => type.name === first);
  }
  if (!start) {
    const named = file.imports.find((name) => name.endsWith('.' + first));
    if (named) {
      start = sdk.byQualified.get(named);
      if (!start) return null;
    }
  }
  start ??= sdk.byQualified.get(file.packageName === '' ? first : `${file.packageName}.${first}`);
  if (!start) {
    for (const name of file.imports) {
      if (name.endsWith('.*')) start ??= sdk.byQualified.get(`${name.slice(0, -2)}.${first}`);
    }
  }
  for (const segment of rest) start = start?.types.find((type) => type.name === segment);
  return start ?? null;
}

/** `has` when the class has the method, `lacks` when it has not, `unreadable` when a supertype outside sdk/java might give it. */
type Verdict = 'has' | 'lacks' | 'unreadable';

function verdictOf(sdk: Sdk, node: TypeNode, method: string, seen = new Set<TypeNode>()): Verdict {
  if (seen.has(node)) return 'lacks';
  seen.add(node);
  if (node.methods.has(method) || OBJECT_METHODS.has(method)) return 'has';
  if (node.kind === 'enum' && ENUM_METHODS.has(method)) return 'has';
  let unreadable = false;
  for (const name of node.supertypes) {
    const supertype = resolveInSource(sdk, node, name);
    if (supertype) {
      const verdict = verdictOf(sdk, supertype, method, seen);
      if (verdict === 'has') return 'has';
      if (verdict === 'unreadable') unreadable = true;
    } else {
      const given = JDK_SUPERTYPES.get(name.split('.').pop()!);
      if (given === undefined) unreadable = true;
      else if (given.includes(method)) return 'has';
    }
  }
  return unreadable ? 'unreadable' : 'lacks';
}

/** The supertypes outside sdk/java that JDK_SUPERTYPES does not list, each with the SDK types that name it. */
function unreadSupertypes(sdk: Sdk): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const node of sdk.byQualified.values()) {
    for (const name of node.supertypes) {
      if (resolveInSource(sdk, node, name) || JDK_SUPERTYPES.has(name.split('.').pop()!)) continue;
      out.set(name, [...(out.get(name) ?? []), node.qualified]);
    }
  }
  return out;
}

// --- The calls of a block ---

type Unjudged = 'chained' | 'member of a value' | 'variable of unknown class' | 'not an SDK class' | 'outside supertype';

interface Call {
  file: string;
  /** The 1-based line of the method's name in the Markdown file. */
  line: number;
  className: string;
  method: string;
  how: 'static' | 'typed variable' | 'variable from new';
  verdict: 'has' | 'lacks';
}

/** Words that stand before a name without being its type. */
const NOT_A_TYPE = new Set([
  'return', 'new', 'throw', 'else', 'case', 'yield', 'assert', 'do', 'instanceof', 'package', 'import', 'goto',
  'break', 'continue', 'this', 'super', 'extends', 'implements', 'throws', 'class', 'interface', 'enum', 'record',
  'public', 'protected', 'private', 'static', 'final', 'abstract', 'synchronized', 'default',
]);
const NOT_A_NAME = new Set(['this', 'super', 'null', 'true', 'false', 'new', 'return', 'instanceof', 'class']);
/** A typed name is a declaration when one of these follows it. */
const AFTER_DECLARED = new Set(['=', ';', ',', ')', ':']);
/** A statement may open after one of these. */
const BEFORE_STATEMENT = new Set([';', '{', '}', ')', 'else', 'do', '->']);

/** What a name the block uses stands for: an SDK type, or null with whether an SDK name was ruled out. */
interface BlockNames {
  /** Simple name to the SDK type an import of the block gives it, or to null for an import from elsewhere. */
  imported: Map<string, TypeNode | null>;
  /** SDK packages the block imports with a wildcard. */
  wildcards: Set<string>;
  /** Types the block declares itself. */
  declared: Set<string>;
}

function namesOf(sdk: Sdk, blanked: string, tokens: Token[]): BlockNames {
  const names: BlockNames = { imported: new Map(), wildcards: new Set(), declared: new Set() };
  for (const name of importsOf(blanked)) {
    if (name.endsWith('.*')) {
      if (sdk.packages.has(name.slice(0, -2))) names.wildcards.add(name.slice(0, -2));
    } else {
      names.imported.set(name.split('.').pop()!, sdk.byQualified.get(name) ?? null);
    }
  }
  tokens.forEach((token, i) => {
    if (token.word && opensType(tokens, i)) names.declared.add(tokens[i + 1].text);
  });
  return names;
}

/**
 * The SDK type the dotted name that opens at `at` stands for, and the index
 * after the name: `AIMClient`, `AIMClient.Builder`,
 * `org.opena2a.aim.client.AIMClient`. Null when the name is not an SDK type's.
 */
function typeAt(sdk: Sdk, names: BlockNames, tokens: Token[], at: number): { node: TypeNode; end: number } | null {
  if (!tokens[at]?.word || tokens[at - 1]?.text === '.') return null;
  const first = tokens[at].text;
  let node: TypeNode | null | undefined;
  let end = at + 1;
  if (names.imported.has(first)) {
    node = names.imported.get(first);
  } else if (names.declared.has(first)) {
    node = null;
  } else {
    const candidates = sdk.bySimple.get(first) ?? [];
    const picked = candidates.length > 1 ? candidates.filter((type) => names.wildcards.has(packageOf(type))) : candidates;
    node = picked.length === 1 ? picked[0] : null;
    if (candidates.length === 0) {
      // In full: the longest run of segments that is a package of the sources, then the class.
      let dotted = first;
      let k = at;
      while (!node && tokens[k + 1]?.text === '.' && tokens[k + 2]?.word) {
        dotted += '.' + tokens[k + 2].text;
        k += 2;
        const full = sdk.byQualified.get(dotted);
        if (full && full.outer === null) {
          node = full;
          end = k + 1;
        }
      }
    }
  }
  if (!node) return null;
  while (tokens[end]?.text === '.' && tokens[end + 1]?.word) {
    const nested: TypeNode | undefined = node.types.find((type) => type.name === tokens[end + 1].text);
    if (!nested) break;
    node = nested;
    end += 2;
  }
  return { node, end };
}

const packageOf = (node: TypeNode): string => {
  let top = node;
  while (top.outer) top = top.outer;
  return top.qualified.slice(0, Math.max(0, top.qualified.length - top.name.length - 1));
};

/** The index after `new SdkClass(...)` when the `new` at `at` builds an SDK class and nothing is chained on it. */
function newOfSdk(sdk: Sdk, names: BlockNames, tokens: Token[], at: number): { node: TypeNode; end: number } | null {
  if (tokens[at]?.text !== 'new') return null;
  const type = typeAt(sdk, names, tokens, at + 1);
  if (!type) return null;
  let end = type.end;
  if (tokens[end]?.text === '<') end = skipAngles(tokens, end);
  if (tokens[end]?.text !== '(') return null;
  end = skipBalanced(tokens, end);
  // `new Builder().build()` is the value build() returns; `new Hook() { ... }` is a class of its own.
  return tokens[end]?.text === ';' || end === tokens.length ? { node: type.node, end } : null;
}

interface Declared {
  name: string;
  /** What the declaration says the name is: `sdk:` and a class's full name, or anything else. */
  key: string;
  isVar: boolean;
  /** The tokens the declared name is in scope for: from the declaration to the end of its braces. */
  from: number;
  to: number;
}

type ClassOf = (name: string, at: number) => { node: TypeNode; how: Call['how'] } | null | undefined;

/**
 * The class of each variable the block types. The function it returns gives,
 * for a name used at token `at`: the SDK type, when every declaration of the
 * name in scope there gives the same one; null when they do not, or give no
 * SDK type; undefined when the block declares no such name. A declaration is
 * in scope to the end of its braces; a parameter, a catch, a for-each and a
 * lambda variable to the end of the body that follows. A name used where no
 * declaration of it is in scope (a field declared further down) is held to
 * all the block's declarations of it.
 */
function variablesOf(sdk: Sdk, names: BlockNames, tokens: Token[]): ClassOf {
  // The bracket each token stands in, and where each bracket closes.
  const enclosing: number[] = [];
  const closes = new Map<number, number>();
  const stack: number[] = [];
  tokens.forEach((token, i) => {
    if (CLOSERS.has(token.text) && stack.length > 0) closes.set(stack.pop()!, i);
    enclosing.push(stack.length > 0 ? stack[stack.length - 1] : -1);
    if (OPENERS.has(token.text)) stack.push(i);
  });
  const scopeEnd = (at: number): number => {
    const opener = enclosing[at];
    if (opener < 0 || tokens[opener].text === '[') return tokens.length;
    if (tokens[opener].text === '{') return closes.get(opener) ?? tokens.length;
    // In parentheses: to the end of the body or the statement after them.
    let k = (closes.get(opener) ?? tokens.length) + 1;
    while (k < tokens.length && !['{', ';', '}', ')', ']'].includes(tokens[k].text)) {
      k = tokens[k].text === '(' || tokens[k].text === '[' ? skipBalanced(tokens, k) : k + 1;
    }
    return tokens[k]?.text === '{' ? (closes.get(k) ?? tokens.length) : k;
  };

  const nodes = new Map<string, TypeNode>();
  const sdkKey = (node: TypeNode) => {
    nodes.set(`sdk:${node.qualified}`, node);
    return `sdk:${node.qualified}`;
  };
  // What each declaration says, by the index of the declared name's token.
  const written = new Map<number, { key: string; isVar: boolean }>();
  const fromNew = new Map<string, Set<string>>();
  tokens.forEach((token, i) => {
    if (!token.word) return;
    // `SdkClass name`, `SdkClass<T> name`: the written type is the SDK's.
    const type = tokens[i - 1]?.text === 'new' ? null : typeAt(sdk, names, tokens, i);
    if (type) {
      let at = type.end;
      if (tokens[at]?.text === '<') at = skipAngles(tokens, at);
      if (tokens[at]?.word && !NOT_A_NAME.has(tokens[at].text) && AFTER_DECLARED.has(tokens[at + 1]?.text ?? '')) {
        written.set(at, { key: sdkKey(type.node), isVar: false });
      }
    }
    if (NOT_A_NAME.has(token.text)) return;
    if (!AFTER_DECLARED.has(tokens[i + 1]?.text ?? '')) {
      // A lambda's parameter has no written type: `x -> ...`.
      if (tokens[i + 1]?.text === '->' && !written.has(i)) written.set(i, { key: 'lambda', isVar: false });
      return;
    }
    const before = tokens[i - 1];
    if (before?.text === 'var') {
      const built = tokens[i + 1].text === '=' ? newOfSdk(sdk, names, tokens, i + 2) : null;
      written.set(i, { key: built ? sdkKey(built.node) : 'var', isVar: true });
    } else if (before && ((before.word && !NOT_A_TYPE.has(before.text)) || before.text === '>' || before.text === ']' || before.text === '...')) {
      // Any other written type: `String name`, `List<String> name`, `int[] name`.
      if (!written.has(i)) written.set(i, { key: `other:${before.text}`, isVar: false });
    } else if (tokens[i + 1].text === '=' && (before === undefined || BEFORE_STATEMENT.has(before.text) || (before.text === '.' && tokens[i - 2]?.text === 'this'))) {
      // `name = new SdkClass(...);` with no type before the name.
      const built = newOfSdk(sdk, names, tokens, i + 2);
      if (built) fromNew.set(token.text, new Set([...(fromNew.get(token.text) ?? []), sdkKey(built.node)]));
    }
  });
  // The untyped parameters of a lambda written `(a, b) -> ...`.
  tokens.forEach((token, i) => {
    if (token.text !== '->' || tokens[i - 1]?.text !== ')') return;
    for (let k = i - 2; k >= 0 && tokens[k].text !== '('; k--) {
      if (tokens[k].word && !written.has(k)) written.set(k, { key: 'lambda', isVar: false });
      else if (!tokens[k].word && tokens[k].text !== ',') break;
    }
  });
  const declared = new Map<string, Declared[]>();
  for (const [at, { key, isVar }] of written) {
    const name = tokens[at].text;
    declared.set(name, [...(declared.get(name) ?? []), { name, key, isVar, from: at, to: scopeEnd(at) }]);
  }
  return (name, at) => {
    const all = declared.get(name);
    if (all === undefined) {
      const said = fromNew.get(name);
      if (said === undefined) return undefined;
      const only = said.size === 1 ? nodes.get([...said][0]) : undefined;
      return only ? { node: only, how: 'variable from new' } : null;
    }
    const inScope = all.filter((entry) => entry.from <= at && at < entry.to);
    const held = inScope.length > 0 ? inScope : all;
    const only = new Set(held.map((entry) => entry.key)).size === 1 ? nodes.get(held[0].key) : undefined;
    return only ? { node: only, how: held[0].isVar ? 'variable from new' : 'typed variable' } : null;
  };
}

interface BlockReading {
  calls: Call[];
  /** The calls `x.method(` of the block that were not judged, by reason. */
  unjudged: Record<Unjudged, number>;
}

const noneUnjudged = (): Record<Unjudged, number> => ({
  chained: 0,
  'member of a value': 0,
  'variable of unknown class': 0,
  'not an SDK class': 0,
  'outside supertype': 0,
});

/** The calls `x.method(` of one Java block, judged where the block shows the class of x. */
function readBlock(sdk: Sdk, file: string, block: JavaBlock): BlockReading {
  const blanked = blankJava(block.code);
  const tokens = tokenize(blanked);
  const names = namesOf(sdk, blanked, tokens);
  const classOf = variablesOf(sdk, names, tokens);
  const reading: BlockReading = { calls: [], unjudged: noneUnjudged() };
  for (let dot = 1; dot < tokens.length - 2; dot++) {
    if (tokens[dot].text !== '.' || !tokens[dot + 1].word || tokens[dot + 2].text !== '(') continue;
    // The dotted name before the call: `client`, `this.client`, `AIMClient.Builder`, `a.b.C`.
    let start = dot;
    while (start >= 1 && tokens[start - 1].word && (start === dot || tokens[start].text === '.')) {
      start--;
      if (tokens[start - 1]?.text !== '.') break;
      start--;
    }
    const chain = tokens.slice(start, dot).filter((token) => token.word).map((token) => token.text);
    // `new A.B(` is a constructor, not a call on x.
    if (tokens[start - 1]?.text === 'new') continue;
    const method = tokens[dot + 1].text;
    const judge = (node: TypeNode, how: Call['how']) => {
      const verdict = verdictOf(sdk, node, method);
      if (verdict === 'unreadable') reading.unjudged['outside supertype']++;
      else reading.calls.push({ file, line: block.firstLine + tokens[dot + 1].line, className: node.qualified, method, how, verdict });
    };
    if (chain.length === 0 || tokens[start - 1]?.text === '.') {
      // On what a call, a `new`, an index or a literal gives: `a.b().c(`, `new A().c(`, `"x".c(`.
      reading.unjudged.chained++;
      continue;
    }
    const name = chain[0] === 'this' && chain.length === 2 ? chain[1] : chain.length === 1 ? chain[0] : null;
    const variable = name === null ? undefined : classOf(name, dot);
    if (variable !== undefined) {
      if (variable) judge(variable.node, variable.how);
      else reading.unjudged['variable of unknown class']++;
      continue;
    }
    const type = typeAt(sdk, names, tokens, start);
    if (type && type.end === dot) judge(type.node, 'static');
    else if (type) reading.unjudged['member of a value']++;
    else if (name !== null && /^[a-z_$]/.test(name)) reading.unjudged['variable of unknown class']++;
    else if (chain.length > 1 && /^[a-z_$]/.test(chain[0]) && !sdk.packages.has(chain.slice(0, -1).join('.'))) reading.unjudged['member of a value']++;
    else reading.unjudged['not an SDK class']++;
  }
  return reading;
}

// --- The check ---

interface Report {
  files: number;
  blocks: number;
  calls: Call[];
  unjudged: Record<Unjudged, number>;
  /** The judged calls to a method the class lacks. */
  gaps: Call[];
  /** Gaps that the list does not name. */
  unlisted: string[];
  /** Entries of the list that are no gap any more. */
  stale: string[];
}

const keyOf = (entry: { file: string; className: string; method: string }) => `${entry.file}\0${entry.className}\0${entry.method}`;

/** Reads the Java blocks of `pages`, judges their calls against `sdk` and compares the gaps with `known`. */
function check(pages: readonly { file: string; text: string }[], sdk: Sdk, known: readonly Gap[]): Report {
  let blocks = 0;
  const calls: Call[] = [];
  const unjudged = noneUnjudged();
  for (const page of pages) {
    for (const block of javaBlocks(page.text)) {
      blocks++;
      const reading = readBlock(sdk, page.file, block);
      calls.push(...reading.calls);
      for (const reason of Object.keys(unjudged) as Unjudged[]) unjudged[reason] += reading.unjudged[reason];
    }
  }
  const gaps = calls.filter((call) => call.verdict === 'lacks');
  const listed = new Set(known.map(keyOf));
  const gapKeys = new Set(gaps.map(keyOf));
  const callKeys = new Set(calls.map(keyOf));
  const unlisted = new Map<string, string>();
  for (const gap of gaps) {
    if (listed.has(keyOf(gap)) || unlisted.has(keyOf(gap))) continue;
    const node = sdk.byQualified.get(gap.className)!;
    const hidden = node.privateMethods.has(gap.method) ? ` (it declares ${gap.method} as private)` : '';
    unlisted.set(
      keyOf(gap),
      `${gap.file}:${gap.line} ${gap.className}.${gap.method}(: ${JAVA_SOURCES}/${node.path} declares no method ${gap.method} ` +
        `in ${node.name}, and no type it extends or implements does${hidden}`,
    );
  }
  return {
    files: pages.length,
    blocks,
    calls,
    unjudged,
    gaps,
    unlisted: [...unlisted.values()],
    stale: known
      .filter((entry) => !gapKeys.has(keyOf(entry)))
      .map((entry) => {
        const why = callKeys.has(keyOf(entry)) ? 'the class has the method now' : 'the page makes no such call now';
        return `${entry.file} ${entry.className}.${entry.method}( (${why}: remove the entry)`;
      }),
  };
}

const total = (unjudged: Record<Unjudged, number>) => Object.values(unjudged).reduce((sum, count) => sum + count, 0);

// --- A small SDK and a small page for the checker's own cases ---

const TINY_SDK = sdkFrom(
  new Map([
    [
      'com/tiny/sdk/Client.java',
      [
        'package com.tiny.sdk;',
        '',
        'import com.tiny.sdk.errors.TinyException;',
        'import java.util.function.Supplier;',
        '',
        '/** void ghost() is only named in a comment. */',
        'public class Client extends Base implements AutoCloseable, Comparable<Client> {',
        '    private final Supplier<String> lazy = () -> hidden("faked()");',
        '    String note = "void quoted() {}";',
        '',
        '    public Client(String name) {}',
        '',
        '    @Deprecated(since = "1")',
        '    public static <T extends Comparable<T>> Client create(T name) throws java.io.IOException {',
        '        local(1);',
        '        return null;',
        '    }',
        '',
        '    public void send(String text) { helper(text); }',
        '    private void helper(String text) {}',
        '    private static String hidden(String text) { return text; }',
        '    void overloaded() {}',
        '    private void overloaded(int n) {}',
        '    @Override public void close() {}',
        '',
        '    public enum Mode {',
        '        FAST, SLOW("s") { void tune() {} };',
        '        Mode() {}',
        '        Mode(String s) {}',
        '        public String label() { return ""; }',
        '    }',
        '',
        '    public static class Builder {',
        '        public Builder name(String n) { return this; }',
        '        public Client build() { return null; }',
        '    }',
        '',
        '    public interface Hook extends Named { void run(); }',
        '    public interface Named { String title(); }',
        '    public record Point(int x, java.util.Map<String, Integer> tags) { public int sum() { return x; } }',
        '    public static class Failed extends TinyException {}',
        '    public static class Odd extends com.other.Thing { public void own() {} }',
        '}',
        '',
      ].join('\n'),
    ],
    ['com/tiny/sdk/Base.java', 'package com.tiny.sdk;\n\nabstract class Base {\n    public String id() { return ""; }\n    private void secret() {}\n}\n'],
    [
      'com/tiny/sdk/errors/TinyException.java',
      'package com.tiny.sdk.errors;\n\npublic class TinyException extends RuntimeException {\n    public int code() { return 1; }\n}\n',
    ],
    ['com/tiny/sdk/a/Level.java', 'package com.tiny.sdk.a;\n\npublic enum Level { LOW; public int rank() { return 0; } }\n'],
    ['com/tiny/sdk/b/Level.java', 'package com.tiny.sdk.b;\n\npublic enum Level { HIGH; public int weight() { return 0; } }\n'],
  ]),
);

const tinyType = (name: string) => TINY_SDK.byQualified.get(`com.tiny.sdk.${name}`)!;

/** The calls of a Java block of `lines` against the small SDK, as `line Class.method how verdict`, and the unjudged counts. */
function tinyRead(lines: string[]): { calls: string[]; unjudged: Record<Unjudged, number> } {
  const report = check([{ file: 'page.md', text: ['```java', ...lines, '```'].join('\n') }], TINY_SDK, []);
  return {
    calls: report.calls.map((call) => `${call.line} ${call.className.replace('com.tiny.sdk.', '')}.${call.method} ${call.how} ${call.verdict}`),
    unjudged: report.unjudged,
  };
}

describe("the methods the Markdown's Java code calls on Java SDK classes", () => {
  const sources = readSources(join(REPO_ROOT, ...JAVA_SOURCES.split('/')));
  const sdk = sdkFrom(sources);
  const pages = trackedMarkdown().map((file) => ({ file, text: readFileSync(join(REPO_ROOT, file), 'utf8') }));
  const report = check(pages, sdk, KNOWN_GAPS);

  it('reads the classes of the Java SDK and their methods from sdk/java/src/main/java', () => {
    expect(sources.size).toBeGreaterThan(0);
    // `a.b.C` is looked up by package and name, which holds only while each file sits in its package's folder
    // and declares the type it is named after.
    for (const [path, file] of sdk.files) {
      expect(path.split('/').slice(0, -1).join('.'), path).toBe(file.packageName);
      if (path.endsWith('/package-info.java')) continue;
      const named = path.slice(0, -'.java'.length).split('/').join('.');
      expect(sdk.byQualified.get(named)?.path, `${path} declares ${named}`).toBe(path);
    }
    const withMethods = [...sdk.byQualified.values()].filter((node) => node.methods.size > 0);
    expect(withMethods.length).toBeGreaterThan(sdk.byQualified.size / 2);
  });

  it('finds no annotation that generates methods in the SDK sources', () => {
    // The day one is imported, teach verdictOf the names it generates before trusting a gap on such a class.
    const generating: string[] = [];
    for (const [path, text] of sources) {
      for (const match of blankJava(text).matchAll(IMPORT)) {
        const name = match[2].replace(/\s+/g, '');
        if (GENERATING_PACKAGES.some((prefix) => name === prefix || name.startsWith(prefix + '.'))) generating.push(`${path}: import ${name}`);
      }
      // Written in full, without an import: `@lombok.Getter`.
      for (const match of blankJava(text).matchAll(/@\s*((?:lombok|com\s*\.\s*google\s*\.\s*auto\s*\.\s*value|org\s*\.\s*immutables)\s*\.\s*[\w$.\s]*[\w$])/g)) {
        generating.push(`${path}: @${match[1].replace(/\s+/g, '')}`);
      }
    }
    expect(generating).toEqual([]);
  });

  it('reads every tracked Markdown file, finds Java blocks in them and judges calls on SDK classes', () => {
    const files = pages.map((page) => page.file);
    for (const file of ['README.md', 'sdk/java/README.md']) expect(files).toContain(file);
    for (const folder of ['docs/', 'examples/']) {
      expect(files.some((file) => file.startsWith(folder)), `a Markdown file under ${folder}`).toBe(true);
    }
    const byHow = (how: Call['how']) => report.calls.filter((call) => call.how === how).length;
    console.log(
      `markdown-java-sdk-members: ${report.files} Markdown files read, ${report.blocks} Java blocks; ` +
        `${report.calls.length} calls judged (${byHow('static')} static, ${byHow('typed variable')} on a typed variable, ` +
        `${byHow('variable from new')} on a variable from new), ${report.gaps.length} of them to a method the class lacks; ` +
        `${total(report.unjudged)} calls not judged (` +
        (Object.keys(report.unjudged) as Unjudged[]).map((reason) => `${reason}: ${report.unjudged[reason]}`).join(', ') +
        `); supertypes outside sdk/java that are not read: ${[...unreadSupertypes(sdk).keys()].sort().join(', ') || 'none'}`,
    );
    expect(report.files).toBe(files.length);
    expect(report.blocks).toBeGreaterThan(0);
    expect(report.calls.length).toBeGreaterThan(0);
    // At least one judged call is to a method its class has, so the lookup is not failing for all of them.
    expect(report.calls.length).toBeGreaterThan(report.gaps.length);
  });

  it('finds every judged call to be to a method its class has, apart from the listed gaps', () => {
    expect(report.unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(report.stale).toEqual([]);
  });

  it('lists each gap once, on a class of the SDK, with a line saying what is wrong', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
    for (const gap of KNOWN_GAPS) {
      expect(sdk.byQualified.has(gap.className), `${gap.className} is a class of the SDK, named in full`).toBe(true);
      expect(gap.reason.trim(), keyOf(gap).replace(/\0/g, ' ')).toMatch(/^\S.*\.$/);
    }
    const tracked = new Set(trackedFiles());
    for (const entry of LEFT_OUT) {
      expect(tracked.has(entry.file), `${entry.file} is a tracked file`).toBe(true);
      expect(entry.reason.trim(), entry.file).not.toBe('');
    }
  });

  it('passes a call to a real method of a real SDK class in a sample, and reports a call to a method it lacks', () => {
    // A class whose simple name one package alone has, with a method of its own; taken from the sources, so a rename moves with it.
    const real = [...sdk.byQualified.values()]
      .filter((node) => node.outer === null && node.kind === 'class' && sdk.bySimple.get(node.name)!.length === 1)
      .filter((node) => node.supertypes.length === 0 && node.methods.size > 0)
      .sort((a, b) => a.qualified.localeCompare(b.qualified))[0];
    expect(real, 'a top-level class of the SDK with a method').toBeDefined();
    const method = [...real.methods].sort()[0];
    const missing = 'noSuchMethodInTheSdk';
    expect(real.methods.has(missing)).toBe(false);
    const page = [
      'Use it:', //                                         1
      '', //                                                2
      '```java', //                                         3
      `import ${real.qualified};`, //                       4
      '', //                                                5
      `${real.name} thing = Things.make();`, //             6
      `thing.${method}();`, //                              7
      `thing.${missing}();`, //                             8
      `${real.name}.${method}();`, //                       9
      `${real.name}.${missing}();`, //                     10
      '```',
      '',
    ].join('\n');
    const result = check([{ file: 'page.md', text: page }], sdk, []);
    expect([result.files, result.blocks]).toEqual([1, 1]);
    expect(result.calls.map((call) => [call.line, call.className, call.method, call.how, call.verdict])).toEqual([
      [7, real.qualified, method, 'typed variable', 'has'],
      [8, real.qualified, missing, 'typed variable', 'lacks'],
      [9, real.qualified, method, 'static', 'has'],
      [10, real.qualified, missing, 'static', 'lacks'],
    ]);
    // Things.make( is a call on a class that is not the SDK's.
    expect(result.unjudged).toEqual({ ...noneUnjudged(), 'not an SDK class': 1 });
    // The two calls to the missing method are one gap: the same page, class and method.
    expect(result.unlisted).toHaveLength(1);
    expect(result.unlisted[0]).toContain(`page.md:8 ${real.qualified}.${missing}(: ${JAVA_SOURCES}/${real.path} declares no method ${missing}`);
    expect(result.stale).toEqual([]);
    const listed = check([{ file: 'page.md', text: page }], sdk, [
      { file: 'page.md', className: real.qualified, method: missing, reason: 'The class has no such method.' },
      { file: 'page.md', className: real.qualified, method, reason: 'The class has this one.' },
    ]);
    expect(listed.unlisted).toEqual([]);
    expect(listed.stale).toEqual([`page.md ${real.qualified}.${method}( (the class has the method now: remove the entry)`]);
  });

  describe('the checker, on a small SDK and small blocks', () => {
    it('reads the methods a class declares that are not private, and nothing from comments, strings or bodies', () => {
      expect([...tinyType('Client').methods].sort()).toEqual(['close', 'create', 'overloaded', 'send']);
      expect([...tinyType('Client').privateMethods].sort()).toEqual(['helper', 'hidden', 'overloaded']);
      expect(tinyType('Client').supertypes).toEqual(['Base', 'AutoCloseable', 'Comparable']);
      expect(tinyType('Client').types.map((type) => `${type.kind} ${type.name}`)).toEqual([
        'enum Mode', 'class Builder', 'interface Hook', 'interface Named', 'record Point', 'class Failed', 'class Odd',
      ]);
      expect([...tinyType('Client.Mode').methods]).toEqual(['label']);
      expect([...tinyType('Client.Point').methods].sort()).toEqual(['sum', 'tags', 'x']);
      expect(tinyType('Client.Odd').supertypes).toEqual(['com.other.Thing']);
      expect(TINY_SDK.bySimple.get('Level')).toHaveLength(2);
    });

    it('finds a method in the class, in a type it extends or implements in the SDK, or among those every object, enum or record has', () => {
      const verdict = (type: string, method: string) => verdictOf(TINY_SDK, tinyType(type), method);
      for (const method of ['send', 'create', 'close', 'overloaded', 'id', 'toString', 'equals', 'hashCode', 'getClass']) {
        expect(verdict('Client', method), method).toBe('has');
      }
      // Private in the class, private in the supertype, a constructor, a nested class's, an enum's, a name in a comment or a string.
      // Comparable is a supertype this test does not read, so what Client lacks is not judged.
      for (const method of ['helper', 'hidden', 'secret', 'Client', 'build', 'values', 'ghost', 'quoted', 'faked', 'local']) {
        expect(verdict('Client', method), method).toBe('unreadable');
      }
      expect(verdict('Base', 'id')).toBe('has');
      expect(verdict('Base', 'secret')).toBe('lacks');
      expect(verdict('Base', 'send')).toBe('lacks');
      for (const method of ['label', 'values', 'valueOf', 'name', 'ordinal', 'compareTo', 'toString']) {
        expect(verdict('Client.Mode', method), method).toBe('has');
      }
      expect(verdict('Client.Mode', 'tune')).toBe('lacks');
      expect(verdict('Client.Mode', 'send')).toBe('lacks');
      for (const method of ['x', 'tags', 'sum', 'equals']) expect(verdict('Client.Point', method), method).toBe('has');
      for (const method of ['y', 'String', 'Integer', 'name']) expect(verdict('Client.Point', method), method).toBe('lacks');
      expect(verdict('Client.Hook', 'run')).toBe('has');
      expect(verdict('Client.Hook', 'title')).toBe('has');
      expect(verdict('Client.Hook', 'stop')).toBe('lacks');
      // Through an import of the SDK, then a JDK supertype whose methods are listed.
      expect(verdict('Client.Failed', 'code')).toBe('has');
      expect(verdict('Client.Failed', 'getMessage')).toBe('has');
      expect(verdict('Client.Failed', 'getMassage')).toBe('lacks');
      // A supertype outside the SDK that this test cannot read.
      expect(verdict('Client.Odd', 'own')).toBe('has');
      expect(verdict('Client.Odd', 'inherited')).toBe('unreadable');
      expect([...unreadSupertypes(TINY_SDK).keys()].sort()).toEqual(['Comparable', 'com.other.Thing']);
    });

    it('judges a static call on an SDK class, by its simple, nested or full name', () => {
      const read = tinyRead([
        'Base.id();', //                                      2
        'Base.send();', //                                    3
        'Client.Builder.name("Base.inString()");', //         4
        'Client.Builder.vanished(); // Base.inComment()', //  5
        'com.tiny.sdk.Base.gone();', //                       6
        'com.tiny.sdk.errors.TinyException.code();', //       7
        'Client.Mode.FAST.label();', //                       8
        'Other.id();', //                                     9
        'x.Base.id();', //                                   10
        'new Client.Builder();', //                          11
        'Base . secret ( );', //                             12
      ]);
      expect(read.calls).toEqual([
        '2 Base.id static has',
        '3 Base.send static lacks',
        '4 Client.Builder.name static has',
        '5 Client.Builder.vanished static lacks',
        '6 Base.gone static lacks',
        '7 errors.TinyException.code static has',
        '12 Base.secret static lacks',
      ]);
      expect(read.unjudged).toEqual({ ...noneUnjudged(), 'member of a value': 2, 'not an SDK class': 1 });
    });

    it('judges a call on a variable the block declares with an SDK class as its written type', () => {
      const read = tinyRead([
        'Base base = Bases.one();', //                                 2
        'base.id();', //                                               3
        'base.send();', //                                             4
        'void run(Client.Builder builder, final Base other) throws Exception {', // 5
        '    builder.name("x").build();', //                           6
        '    other.nope();', //                                        7
        '    this.field.id();', //                                     8
        '}', //                                                        9
        'private Base field;', //                                     10
        'for (Client.Mode mode : modes) mode.ordinal();', //          11
        'try { } catch (TinyException e) { e.getMessage(); e.code(); e.cod(); }', // 12
        'com.tiny.sdk.Base full = null;', //                          13
        'full.missing();', //                                         14
        'unknown.id();', //                                           15
        'Base[] many = all();', //                                    16
        'many.clone();', //                                           17
        'Client.Point<String> point;', //                             18
        'point.tags();', //                                           19
      ]);
      expect(read.calls).toEqual([
        '3 Base.id typed variable has',
        '4 Base.send typed variable lacks',
        '6 Client.Builder.name typed variable has',
        '7 Base.nope typed variable lacks',
        '8 Base.id typed variable has',
        '11 Client.Mode.ordinal typed variable has',
        // TinyException is not imported; it is still the one class of that name the SDK has.
        '12 errors.TinyException.getMessage typed variable has',
        '12 errors.TinyException.code typed variable has',
        '12 errors.TinyException.cod typed variable lacks',
        '14 Base.missing typed variable lacks',
        '19 Client.Point.tags typed variable has',
      ]);
      // Bases is no class of the SDK, .build( is chained, unknown and many are not shown to be of an SDK class; all( has no x.
      expect(read.unjudged).toEqual({ ...noneUnjudged(), chained: 1, 'variable of unknown class': 2, 'not an SDK class': 1 });
    });

    it('holds a name to the declarations in scope where it is used, and leaves a name with two types alone', () => {
      // Each catch variable is its own: the block is not one scope.
      const caught = tinyRead([
        'try {', //                                                    2
        '    run();', //                                               3
        '} catch (TinyException e) {', //                              4
        '    log(e.code(), e.cod());', //                              5
        '} catch (Client.Failed e) {', //                              6
        '    log(e.code(), e.getCause(), e.cod());', //                7
        '} catch (IllegalStateException | Client.Failed e) {', //      8
        '    e.code();', //                                            9
        '} catch (Exception e) {', //                                 10
        '    e.nope();', //                                           11
        '}', //                                                       12
        'e.nope();', //                                               13
      ]);
      expect(caught.calls).toEqual([
        '5 errors.TinyException.code typed variable has',
        '5 errors.TinyException.cod typed variable lacks',
        '7 Client.Failed.code typed variable has',
        '7 Client.Failed.getCause typed variable has',
        '7 Client.Failed.cod typed variable lacks',
        // A multi-catch is held to the class written before the variable: what that class lacks, the variable lacks.
        '9 Client.Failed.code typed variable has',
      ]);
      // In the last catch e is an Exception; after the try, e is one of four things.
      expect(caught.unjudged).toEqual({ ...noneUnjudged(), 'variable of unknown class': 2 });

      const methods = tinyRead([
        'void one(Base thing) { thing.nope(); }', //    2
        'void two(String thing) { thing.trim(); }', //  3
        'void three() { thing.nope(); }', //            4
      ]);
      expect(methods.calls).toEqual(['2 Base.nope typed variable lacks']);
      expect(methods.unjudged).toEqual({ ...noneUnjudged(), 'variable of unknown class': 2 });

      const twice = tinyRead(['Base thing = a();', 'thing.nope();', 'String thing = b();', 'thing.trim();']);
      expect(twice.calls).toEqual(['3 Base.nope typed variable lacks']);
      expect(twice.unjudged).toEqual({ ...noneUnjudged(), 'variable of unknown class': 1 });

      const lambda = tinyRead(['Base item = a();', 'list.forEach(item -> item.nope());', 'run((left, right) -> left.nope());', 'item.nope();']);
      expect(lambda.calls).toEqual(['5 Base.nope typed variable lacks']);
      // list.forEach(, item inside the lambda (two things there), left.
      expect(lambda.unjudged).toEqual({ ...noneUnjudged(), 'variable of unknown class': 3 });

      const array = tinyRead(['Base[] many = all();', 'many.nope();', 'void run(Base... rest) { rest.nope(); }']);
      expect(array.calls).toEqual([]);
    });

    it('judges a call on a variable assigned from `new SdkClass(`, and not one assigned from anything else', () => {
      const read = tinyRead([
        'var builder = new Client.Builder();', //            2
        'builder.name("x");', //                             3
        'builder.title();', //                               4
        'var client = new Client.Builder().build();', //     5
        'client.nope();', //                                 6
        'var made = Client.create("x");', //                 7
        'made.nope();', //                                   8
        'field = new Client("x");', //                       9
        'field.send("y");', //                              10
        'this.field.sent();', //                            11
        'Object held = new Client("x");', //                12
        'held.send("y");', //                               13
        'Hook hook = new Hook() { };', //                   14
        'other = new Client("a");', //                      15
        'other = new Client.Builder();', //                 16
        'other.nope();', //                                 17
      ]);
      expect(read.calls).toEqual([
        '3 Client.Builder.name variable from new has',
        '4 Client.Builder.title variable from new lacks',
        '7 Client.create static has',
        '10 Client.send variable from new has',
        // Client implements Comparable, which this test does not read: field.sent( is not judged.
      ]);
      expect(read.unjudged).toEqual({ ...noneUnjudged(), chained: 1, 'variable of unknown class': 4, 'outside supertype': 1 });
    });

    it('does not take a name for an SDK class when the block imports or declares it, or two packages have it', () => {
      expect(tinyRead(['import org.elsewhere.Base;', 'Base.nope();', 'Base b = x();', 'b.nope();']).calls).toEqual([]);
      expect(tinyRead(['class Base { }', 'Base.nope();']).calls).toEqual([]);
      expect(tinyRead(['import com.tiny.sdk.Base;', 'Base.nope();']).calls).toEqual(['3 Base.nope static lacks']);
      expect(tinyRead(['import com.tiny.sdk.Client.Builder;', 'Builder.nope();']).calls).toEqual(['3 Client.Builder.nope static lacks']);
      // Builder alone, with no import, is not a top-level class of the SDK.
      expect(tinyRead(['Builder.nope();']).calls).toEqual([]);
      const ambiguous = tinyRead(['Level.rank();', 'Level level = x();', 'level.weight();']);
      expect(ambiguous.calls).toEqual([]);
      expect(ambiguous.unjudged).toEqual({ ...noneUnjudged(), 'variable of unknown class': 1, 'not an SDK class': 1 });
      expect(tinyRead(['import com.tiny.sdk.b.Level;', 'Level.rank();', 'Level.weight();']).calls).toEqual([
        '3 b.Level.rank static lacks',
        '4 b.Level.weight static has',
      ]);
      expect(tinyRead(['import com.tiny.sdk.a.*;', 'Level.rank();', 'Level.weight();']).calls).toEqual([
        '3 a.Level.rank static has',
        '4 a.Level.weight static lacks',
      ]);
    });

    it('reads Java blocks only, and gives each call the line it stands on in the page', () => {
      const page = [
        '# A page', //                             1
        '```python', //                            2
        'Base.nope()', //                          3
        '```', //                                  4
        '- an item', //                            5
        '    ~~~Java title="A.java"', //           6
        '    /* Base.inComment(); */', //          7
        '    Base', //                             8
        '        .nope();', //                     9
        '    ~~~', //                             10
        '> ```java', //                           11
        '> Base.id();', //                        12
        '> ```', //                               13
        '````markdown', //                        14
        '```java', //                             15
        'Base.inAnotherBlock();', //              16
        '```', //                                 17
        '````', //                                18
        '```{.java}', //                          19
        'String s = """', //                      20
        '    Base.inTextBlock();', //             21
        '    """;', //                            22
        'Base.atTheEnd();', //                    23
      ].join('\n');
      const result = check([{ file: 'page.md', text: page }], TINY_SDK, []);
      expect(result.blocks).toBe(3);
      expect(result.calls.map((call) => [call.line, call.method, call.verdict])).toEqual([
        [9, 'nope', 'lacks'],
        [12, 'id', 'has'],
        [23, 'atTheEnd', 'lacks'],
      ]);
    });

    it('fails an unlisted gap, passes a listed one, and fails a listed entry that is no longer a gap', () => {
      const page = { file: 'page.md', text: ['```java', 'Base.id();', 'Base.nope();', 'Base.nope();', 'Client.Mode.tune();', '```'].join('\n') };
      const entry = (className: string, method: string): Gap => ({
        file: 'page.md',
        className: `com.tiny.sdk.${className}`,
        method,
        reason: 'The small SDK has no such method.',
      });
      const all = [entry('Base', 'nope'), entry('Client.Mode', 'tune')];
      expect(check([page], TINY_SDK, all)).toMatchObject({ unlisted: [], stale: [] });

      const oneShort = check([page], TINY_SDK, all.slice(1));
      expect(oneShort.unlisted).toEqual([
        `page.md:3 com.tiny.sdk.Base.nope(: ${JAVA_SOURCES}/com/tiny/sdk/Base.java declares no method nope in Base, and no type it extends or implements does`,
      ]);
      expect(oneShort.stale).toEqual([]);

      const hidden = check([{ file: 'page.md', text: '```java\nBase.secret();\n```' }], TINY_SDK, []);
      expect(hidden.unlisted[0]).toContain('(it declares secret as private)');

      const mended = check([page], TINY_SDK, [...all, entry('Base', 'id')]);
      expect(mended.unlisted).toEqual([]);
      expect(mended.stale).toEqual(['page.md com.tiny.sdk.Base.id( (the class has the method now: remove the entry)']);

      const gone = check([page], TINY_SDK, [...all, entry('Base', 'removed')]);
      expect(gone.stale).toEqual(['page.md com.tiny.sdk.Base.removed( (the page makes no such call now: remove the entry)']);

      // The same call in another page is another gap.
      const elsewhere = check([page, { ...page, file: 'other.md' }], TINY_SDK, all);
      expect(elsewhere.unlisted).toHaveLength(2);
      expect(elsewhere.unlisted[0]).toContain('other.md:3 ');
    });
  });
});
