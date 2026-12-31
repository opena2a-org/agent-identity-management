import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every class the Java code of the repository's Markdown imports from the Java
 * SDK is one the sources under sdk/java/src/main/java have.
 *
 * The repository's check builds no Java, so a snippet that imports a class the
 * SDK renamed, moved or never had is met first by the reader who copies it.
 * tests/docs-java-quick-start.test.ts holds the quick start of
 * sdk/java/README.md to the root README and the build file, and
 * tests/docs-java-imports.test.ts resolves the imports of README.md, docs/,
 * sdk/java/ and examples/ with the SDK's package written in the test. This
 * test reads every tracked Markdown file and takes the package from the
 * sources. It reads files only; no Java runs.
 *
 * - Pages: every file `git ls-files` names whose name ends in .md, .markdown
 *   or .mdx, at any depth. None is left out today; LEFT_OUT is where a page
 *   that should not be read is named, with the reason.
 * - Blocks: fenced code blocks (``` or ~~~) whose info string opens with
 *   `java`, in any letter case (`java`, `Java`, `java title="x"`, `{.java}`).
 *   A fence may stand indented in a list item or behind `>` in a quotation.
 * - Imports: each `import [static] a.b.C;` or `import a.b.*;` of a Java block
 *   whose name is the SDK's base package or lies below it. Comments and the
 *   text of string literals are blanked first, so an import that is commented
 *   out or quoted is not read. The base package is the longest package prefix
 *   that every `package` declaration under sdk/java/src/main/java shares.
 * - Resolving, against the sources, names compared in exact letter case:
 *     `import a.b.C;`           the file a/b/C.java exists;
 *     `import a.b.C.Inner;`     C.java declares, in the body of C, a nested
 *                               class, interface, enum, record or annotation
 *                               type named Inner (and so on for deeper names);
 *     `import a.b.*;`           the folder a/b holds at least one .java file
 *                               (or a.b names a type as above, whose nested
 *                               types Java lets a snippet import this way);
 *     `import static a.b.C.m;`  C.java exists and C declares a member named
 *                               m: a field, a method, an enum constant or a
 *                               nested type;
 *     `import static a.b.C.*;`  C.java exists and declares C.
 *   Members are read from the text of the type's own body. A member a type
 *   inherits is not found there, and neither `public` nor `static` is
 *   checked: this test answers whether the name exists, not whether javac
 *   would accept the import.
 *
 * KNOWN_GAPS lists the imports that did not resolve when this test was added.
 * An unlisted gap fails the test, and so does a listed gap that is no longer
 * one, so the list only shrinks. No page is mended here: a wrong import is
 * listed, to be mended in its page.
 */

interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The 1-based line of the import in that file. */
  line: number;
  /** What stands between `import` and `;`: `a.b.C`, `a.b.*` or `static a.b.C.m`. */
  name: string;
  /** One sentence saying what is wrong. */
  reason: string;
}

/**
 * The imports to mend. When this test was added it read 124 Markdown files,
 * 45 Java blocks and 37 imports from the SDK's package, and every import
 * resolved, so the list is empty; the checker's own cases below exercise a
 * listed entry.
 */
const KNOWN_GAPS: readonly Gap[] = [];

/**
 * Markdown files this test does not read, each with the reason. Empty: no
 * tracked page is left out. The changelogs and the release notes are read as
 * well; they hold no Java block today, and one added there would be offered
 * to a reader like any other.
 */
const LEFT_OUT: readonly { file: string; reason: string }[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const JAVA_SOURCES = 'sdk/java/src/main/java';
const MARKDOWN = /\.(md|markdown|mdx)$/i;

// --- The pages ---

/** The tracked Markdown files, relative to the repository's root, LEFT_OUT aside. */
function trackedMarkdown(): string[] {
  const leftOut = new Set(LEFT_OUT.map((entry) => entry.file));
  return trackedFiles()
    .filter((path) => MARKDOWN.test(path) && !leftOut.has(path))
    .filter((path) => lstatSync(join(REPO_ROOT, path), { throwIfNoEntry: false })?.isFile() === true)
    .sort();
}

function trackedFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((path) => path.length > 0);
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
 * `source` with its comments, string literals, text blocks and character
 * literals replaced by spaces, line breaks kept, so that every remaining
 * character stands where it stood and is code.
 */
function blankJava(source: string): string {
  const out: string[] = [];
  const length = source.length;
  let codeFrom = 0;
  let i = 0;
  const blank = (to: number) => {
    out.push(source.slice(codeFrom, i), source.slice(i, to).replace(/[^\r\n]/g, ' '));
    i = to;
    codeFrom = to;
  };
  while (i < length) {
    const char = source[i];
    if (char === '/' && source[i + 1] === '/') {
      const end = source.indexOf('\n', i);
      blank(end < 0 ? length : end);
    } else if (char === '/' && source[i + 1] === '*') {
      const end = source.indexOf('*/', i + 2);
      blank(end < 0 ? length : end + 2);
    } else if (source.startsWith('"""', i)) {
      let end = i + 3;
      while (end < length && !source.startsWith('"""', end)) end += source[end] === '\\' ? 2 : 1;
      blank(Math.min(length, end + 3));
    } else if (char === '"' || char === "'") {
      let end = i + 1;
      while (end < length && source[end] !== char && source[end] !== '\n') end += source[end] === '\\' ? 2 : 1;
      blank(Math.min(length, source[end] === char ? end + 1 : end));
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
}

function tokenize(blanked: string): Token[] {
  const tokens: Token[] = [];
  for (const match of blanked.matchAll(/[A-Za-z_$][\w$]*|\d[\w.]*|\S/g)) {
    tokens.push({ text: match[0], word: /^[A-Za-z_$]/.test(match[0]) });
  }
  return tokens;
}

/** A type a Java file declares: its nested types, and the names of all its members. */
interface TypeNode {
  name: string;
  kind: string;
  types: TypeNode[];
  /** Fields, methods, enum constants and nested types the body declares. */
  members: Set<string>;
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

/** Reads the type declared at `at` into `parent`; returns the index after its body. */
function parseType(tokens: Token[], at: number, parent: TypeNode): number {
  const node: TypeNode = { name: tokens[at + 1].text, kind: tokens[at].text, types: [], members: new Set() };
  parent.types.push(node);
  parent.members.add(node.name);
  let i = at + 2;
  // To the body: past type parameters, a record's header, and the extends, implements and permits lists.
  while (i < tokens.length && tokens[i].text !== '{' && tokens[i].text !== ';') {
    i = tokens[i].text === '(' ? skipBalanced(tokens, i) : i + 1;
  }
  return tokens[i]?.text === '{' ? parseBody(tokens, i + 1, node) : i;
}

/** Reads an enum's constants, from the first token of its body; returns the index after them. */
function parseEnumConstants(tokens: Token[], from: number, node: TypeNode): number {
  let i = from;
  while (i < tokens.length) {
    while (tokens[i]?.text === '@') i = skipAnnotation(tokens, i);
    if (!tokens[i]?.word) break;
    node.members.add(tokens[i].text);
    i++;
    if (tokens[i]?.text === '(') i = skipBalanced(tokens, i);
    if (tokens[i]?.text === '{') i = skipBalanced(tokens, i);
    if (tokens[i]?.text !== ',') break;
    i++;
  }
  return i;
}

/**
 * Reads the members of `node` from the first token of its body, and returns
 * the index after the brace that closes the body. Method bodies, initializers
 * and annotation arguments are stepped over, so a local variable or a class
 * declared inside a method is not taken for a member.
 */
function parseBody(tokens: Token[], from: number, node: TypeNode): number {
  let i = node.kind === 'enum' ? parseEnumConstants(tokens, from, node) : from;
  // The depth of `<...>` in a declaration: `Map<String, Integer> counts` declares counts, not String.
  let angle = 0;
  while (i < tokens.length) {
    const { text, word } = tokens[i];
    if (text === '}') return i + 1;
    if (text === ';') {
      angle = 0;
      i++;
    } else if (OPENERS.has(text)) {
      i = skipBalanced(tokens, i);
    } else if (text === '@' && tokens[i + 1]?.text !== 'interface') {
      i = skipAnnotation(tokens, i);
    } else if (opensType(tokens, i)) {
      i = parseType(tokens, i, node);
      angle = 0;
    } else if (text === '<') {
      angle++;
      i++;
    } else if (text === '>') {
      angle = Math.max(0, angle - 1);
      i++;
    } else if (word && angle === 0) {
      let next = i + 1;
      while (tokens[next]?.text === '[' && tokens[next + 1]?.text === ']') next += 2;
      const after = tokens[next]?.text;
      if (after === '(' && next === i + 1) {
        // A method; a constructor carries the type's own name and is not a member to import.
        if (text !== node.name) node.members.add(text);
        i = skipBalanced(tokens, next);
        // Past a throws list or an annotation element's default, to the body or the semicolon.
        while (i < tokens.length && !['{', ';', '}'].includes(tokens[i].text)) i++;
      } else if (after === '=') {
        node.members.add(text);
        i = next + 1;
        // Past the initializer, to the next declarator or the end of the declaration.
        while (i < tokens.length && ![';', ',', '}'].includes(tokens[i].text)) {
          i = OPENERS.has(tokens[i].text) ? skipBalanced(tokens, i) : i + 1;
        }
        if (tokens[i]?.text === ',') i++;
      } else if (after === ';' || after === ',') {
        node.members.add(text);
        i = next;
        if (after === ',') i++;
      } else {
        i++;
      }
    } else {
      i++;
    }
  }
  return i;
}

/** The types a Java file declares at its top level, each with its nested types and members. */
function outline(source: string): TypeNode[] {
  const tokens = tokenize(blankJava(source));
  const file: TypeNode = { name: '', kind: 'file', types: [], members: new Set() };
  let i = 0;
  while (i < tokens.length) i = parseBody(tokens, i, file);
  return file.types;
}

/** The package a Java file declares, or null for the default package. */
function declaredPackage(source: string): string | null {
  const match = /(?:^|[;\s])package\s+([A-Za-z_$][\w$]*(?:\s*\.\s*[A-Za-z_$][\w$]*)*)\s*;/.exec(blankJava(source));
  return match ? match[1].replace(/\s+/g, '') : null;
}

// --- The SDK's sources ---

/** The .java files of a source root: `a/b/C.java` to its text. */
type Sources = ReadonlyMap<string, string>;

interface Sdk {
  sources: Sources;
  /** Each package that holds at least one .java file, as `a.b`, with the names of its files less `.java`. */
  packages: Map<string, Set<string>>;
  /** The longest package prefix every `package` declaration of the sources shares. */
  basePackage: string;
  outlines: Map<string, TypeNode[]>;
}

/** The .java files under `dir`, read with fs; names come from the directory listing, so their letter case is exact. */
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

/** The packages the sources declare, each with the files that declare it. */
function declaredPackages(sources: Sources): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const [path, text] of sources) {
    const name = declaredPackage(text) ?? '';
    out.set(name, [...(out.get(name) ?? []), path]);
  }
  return out;
}

/** The longest run of leading segments all of `packages` share: `a.b` for `a.b.c` and `a.b.d.e`. */
function sharedPrefix(packages: string[]): string {
  if (packages.length === 0) return '';
  let shared = packages[0].split('.');
  for (const name of packages.slice(1)) {
    const parts = name.split('.');
    let same = 0;
    while (same < shared.length && same < parts.length && shared[same] === parts[same]) same++;
    shared = shared.slice(0, same);
  }
  return shared.join('.');
}

function sdkFrom(sources: Sources): Sdk {
  const packages = new Map<string, Set<string>>();
  for (const path of sources.keys()) {
    const parts = path.split('/');
    const file = parts.pop()!;
    const name = parts.join('.');
    if (!packages.has(name)) packages.set(name, new Set());
    packages.get(name)!.add(file.slice(0, -'.java'.length));
  }
  return { sources, packages, basePackage: sharedPrefix([...declaredPackages(sources).keys()]), outlines: new Map() };
}

function outlineOf(sdk: Sdk, path: string): TypeNode[] {
  if (!sdk.outlines.has(path)) sdk.outlines.set(path, outline(sdk.sources.get(path)!));
  return sdk.outlines.get(path)!;
}

// --- The imports of a page ---

interface JavaImport {
  file: string;
  line: number;
  /** What stands between `import` and `;`, with single spaces: `a.b.C`, `a.b.*`, `static a.b.C.m`. */
  name: string;
  isStatic: boolean;
  wildcard: boolean;
  /** The dotted name's segments, the `*` of a wildcard aside. */
  parts: string[];
}

const IMPORT = /(?<![\w$.])import\s+(static\s+)?([A-Za-z_$][\w$]*(?:\s*\.\s*[A-Za-z_$][\w$]*)*)(\s*\.\s*\*)?/g;

/** The Java blocks of a page, and their imports of `basePackage` or of a name below it. */
function sdkImports(file: string, markdown: string, basePackage: string): { blocks: number; imports: JavaImport[] } {
  const blocks = javaBlocks(markdown);
  const imports: JavaImport[] = [];
  for (const block of blocks) {
    const code = blankJava(block.code);
    for (const match of code.matchAll(IMPORT)) {
      const dotted = match[2].replace(/\s+/g, '');
      if (dotted !== basePackage && !dotted.startsWith(basePackage + '.')) continue;
      const isStatic = match[1] !== undefined;
      const wildcard = match[3] !== undefined;
      imports.push({
        file,
        line: block.firstLine + code.slice(0, match.index).split('\n').length - 1,
        name: (isStatic ? 'static ' : '') + dotted + (wildcard ? '.*' : ''),
        isStatic,
        wildcard,
        parts: dotted.split('.'),
      });
    }
  }
  return { blocks: blocks.length, imports };
}

// --- Resolving ---

/** The type `parts` names, or a sentence saying why the sources have none. */
function resolveType(sdk: Sdk, parts: string[]): { node: TypeNode | null; path: string; problem?: undefined } | { problem: string } {
  // The first segment that is a file of the package before it: `a.b.C.Inner` is C.java of a.b, then Inner.
  let at = -1;
  for (let k = 0; k < parts.length && at < 0; k++) {
    if (sdk.packages.get(parts.slice(0, k).join('.'))?.has(parts[k])) at = k;
  }
  if (at < 0) {
    // The deepest folder on the way that exists, to say what is missing in it.
    let deep = 0;
    const isFolder = (name: string) => [...sdk.packages.keys()].some((p) => p === name || p.startsWith(name + '.'));
    while (deep < parts.length - 1 && isFolder(parts.slice(0, deep + 1).join('.'))) deep++;
    const folder = [JAVA_SOURCES, ...parts.slice(0, deep)].join('/');
    const simple = parts[parts.length - 1];
    const elsewhere = [...sdk.packages].filter(([, files]) => files.has(simple)).map(([name]) => name);
    const hint = elsewhere.length > 0 ? `; the SDK has ${simple} in ${elsewhere.join(' and ')}` : '';
    return { problem: `${folder} has no ${parts[deep]}.java${deep < parts.length - 1 ? ` and no folder ${parts[deep]}` : ''}${hint}` };
  }
  const path = parts.slice(0, at + 1).join('/') + '.java';
  if (at === parts.length - 1) {
    return { node: outlineOf(sdk, path).find((type) => type.name === parts[at]) ?? null, path };
  }
  let node = outlineOf(sdk, path).find((type) => type.name === parts[at]);
  for (let k = at + 1; node && k < parts.length; k++) node = node.types.find((type) => type.name === parts[k]);
  if (!node) {
    return {
      problem: `${JAVA_SOURCES}/${path} declares no nested class, interface, enum or record ${parts.slice(at).join('.')}`,
    };
  }
  return { node, path };
}

/** Null when the import resolves against the sources, else a sentence saying what is wrong. */
function problemOf(sdk: Sdk, imp: JavaImport): string | null {
  if (imp.wildcard && !imp.isStatic) {
    if (sdk.packages.has(imp.parts.join('.'))) return null;
    if (resolveType(sdk, imp.parts).problem === undefined) return null;
    return `${JAVA_SOURCES} has no folder ${imp.parts.join('/')} with a .java file in it`;
  }
  if (!imp.isStatic) return resolveType(sdk, imp.parts).problem ?? null;
  const typeParts = imp.wildcard ? imp.parts : imp.parts.slice(0, -1);
  if (typeParts.length === 0) return 'a static import names a class and a member of it';
  const type = resolveType(sdk, typeParts);
  if (type.problem !== undefined) return type.problem;
  if (type.node === null) return `${JAVA_SOURCES}/${type.path} declares no type ${typeParts[typeParts.length - 1]}`;
  const member = imp.parts[imp.parts.length - 1];
  if (imp.wildcard || type.node.members.has(member)) return null;
  return `${JAVA_SOURCES}/${type.path} declares no member ${member} in ${type.node.name}`;
}

// --- The check ---

interface Found {
  file: string;
  line: number;
  name: string;
  problem: string;
}

interface Report {
  files: number;
  blocks: number;
  imports: number;
  /** Every import that does not resolve. */
  gaps: Found[];
  /** Gaps that KNOWN_GAPS does not list. */
  unlisted: string[];
  /** Entries of KNOWN_GAPS that are no gap any more. */
  stale: string[];
}

const keyOf = (entry: { file: string; line: number; name: string }) => `${entry.file}\0${entry.line}\0${entry.name}`;

/** Reads the Java imports of `pages`, resolves them against `sdk` and compares the gaps with `known`. */
function check(pages: readonly { file: string; text: string }[], sdk: Sdk, known: readonly Gap[]): Report {
  let blocks = 0;
  const imports: JavaImport[] = [];
  for (const page of pages) {
    const read = sdkImports(page.file, page.text, sdk.basePackage);
    blocks += read.blocks;
    imports.push(...read.imports);
  }
  const gaps: Found[] = [];
  for (const imp of imports) {
    const problem = problemOf(sdk, imp);
    if (problem !== null) gaps.push({ file: imp.file, line: imp.line, name: imp.name, problem });
  }
  const listed = new Set(known.map(keyOf));
  const gapKeys = new Set(gaps.map(keyOf));
  const importKeys = new Set(imports.map(keyOf));
  const unlistedGaps = gaps.filter((gap) => !listed.has(keyOf(gap)));
  return {
    files: pages.length,
    blocks,
    imports: imports.length,
    gaps,
    unlisted: unlistedGaps.map((gap) => `${gap.file}:${gap.line} import ${gap.name}: ${gap.problem}`),
    stale: known
      .filter((entry) => !gapKeys.has(keyOf(entry)))
      .map((entry) => {
        const moved = unlistedGaps.find((gap) => gap.file === entry.file && gap.name === entry.name);
        const why = importKeys.has(keyOf(entry))
          ? 'now resolves: remove the entry'
          : moved
            ? `the import is at line ${moved.line} now: change the entry's line`
            : 'no such import at that line: remove the entry';
        return `${entry.file}:${entry.line} import ${entry.name} (${why})`;
      }),
  };
}

// --- A small SDK and a small page for the checker's own cases ---

const TINY_SDK = sdkFrom(
  new Map([
    [
      'com/tiny/sdk/Client.java',
      [
        'package com.tiny.sdk;',
        '',
        '/** class Ghost is only named in a comment. */',
        'public class Client {',
        '    public static final int LIMIT = 3, RETRIES = 2;',
        '    private final java.util.Map<String, Integer> counts = new java.util.HashMap<String, Integer>(LIMIT, extra);',
        '    String note = "enum Fake { A } static void faked() {}";',
        '    static int[] sizes, widths[];',
        '',
        '    public Client(String name) {}',
        '',
        '    @Deprecated(since = "1")',
        '    public static <T extends Comparable<T>> Client create(T name) throws java.io.IOException, IllegalStateException {',
        '        int local = 1;',
        '        class Local {}',
        '        return null;',
        '    }',
        '',
        '    public enum Mode {',
        '        FAST,',
        '        @Deprecated SLOW("s") { void tune() {} };',
        '        private String label;',
        '        Mode() {}',
        '        Mode(String s) { label = s; }',
        '    }',
        '',
        '    public static class Builder {',
        '        public record Options(int depth) {}',
        '        public Builder name(String n) { return this; }',
        '    }',
        '',
        '    public interface Hook { void run(); }',
        '',
        '    public @interface Marked { String[] value() default {}; }',
        '}',
        '',
      ].join('\n'),
    ],
    [
      'com/tiny/sdk/util/Text.java',
      'package com.tiny.sdk.util;\n\npublic final class Text {\n    public static String trim(String s) { return s.trim(); }\n}\n',
    ],
  ]),
);

const TINY_PAGE = [
  '# A page', //                                           1
  '', //                                                   2
  '```java', //                                            3
  'import com.tiny.sdk.Client;', //                        4
  '// import com.tiny.sdk.Commented;', //                  5
  'import static com.tiny.sdk.Client.create;', //          6
  'import java.util.List;', //                             7
  'import com.tinyx.Other;', //                            8
  'String s = "import com.tiny.sdk.InString;";', //        9
  '/* import com.tiny.sdk.InBlockComment; */', //         10
  'import com.tiny.sdk.Missing;', //                      11
  '```', //                                               12
  '', //                                                  13
  '```python', //                                         14
  'import com.tiny.sdk.NotJava', //                       15
  '```', //                                               16
  '', //                                                  17
  '- an item', //                                         18
  '', //                                                  19
  '    ~~~Java title="Nested.java"', //                   20
  '    import com.tiny.sdk.util.*;', //                   21
  '    ```', //                                           22
  '    import com.tiny.sdk.Client.Mode;', //              23
  '    ~~~', //                                           24
  '', //                                                  25
  '> ```java', //                                         26
  '> import static com.tiny.sdk.Client.vanished;', //     27
  '> ```', //                                             28
  '', //                                                  29
  '```javascript', //                                     30
  "import com.tiny.sdk.Js;", //                           31
  '```', //                                               32
  '', //                                                  33
  '````markdown', //                                      34
  '```java', //                                           35
  'import com.tiny.sdk.InsideAnotherBlock;', //           36
  '```', //                                               37
  '````', //                                              38
  '', //                                                  39
  '```{.java}', //                                        40
  'import com.tiny.sdk.none.*;', //                       41
].join('\n');

/** The problem of one import line against the small SDK, or null when it resolves. */
function tinyProblem(line: string): string | null {
  const { imports } = sdkImports('page.md', ['```java', line, '```'].join('\n'), TINY_SDK.basePackage);
  expect(imports, line).toHaveLength(1);
  return problemOf(TINY_SDK, imports[0]);
}

describe("the Java SDK imports in the Markdown's Java code", () => {
  const sdk = sdkFrom(readSources(join(REPO_ROOT, ...JAVA_SOURCES.split('/'))));
  const pages = trackedMarkdown().map((file) => ({ file, text: readFileSync(join(REPO_ROOT, file), 'utf8') }));
  const report = check(pages, sdk, KNOWN_GAPS);

  it("takes the SDK's base package from the package declarations of its sources", () => {
    expect(sdk.sources.size).toBeGreaterThan(0);
    // A base package of one segment (`org`) or none would take in imports of other libraries.
    expect(sdk.basePackage.split('.').length, `base package "${sdk.basePackage}"`).toBeGreaterThanOrEqual(2);
    expect(sdk.basePackage).toMatch(/^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)+$/);
    // `import a.b.C;` is looked up as a/b/C.java, which holds only while each file sits in its package's folder.
    const misplaced: string[] = [];
    for (const [name, files] of declaredPackages(sdk.sources)) {
      for (const path of files) {
        if (path.split('/').slice(0, -1).join('.') !== name) misplaced.push(`${path} declares package ${name}`);
      }
    }
    expect(misplaced).toEqual([]);
  });

  it('reads every tracked Markdown file, and finds Java blocks and imports from the SDK in them', () => {
    const files = pages.map((page) => page.file);
    for (const file of ['README.md', 'sdk/java/README.md']) expect(files).toContain(file);
    for (const folder of ['docs/', 'examples/', 'sdk/', 'apps/']) {
      expect(files.some((file) => file.startsWith(folder)), `a Markdown file under ${folder}`).toBe(true);
    }
    expect(report.files).toBe(files.length);
    expect(report.blocks).toBeGreaterThan(0);
    expect(report.imports).toBeGreaterThan(0);
    // At least one import is held by a file of the sources, so the lookup is not failing for all of them.
    expect(report.imports).toBeGreaterThan(report.gaps.length);
  });

  it('resolves every import against the sources, apart from the listed gaps', () => {
    expect(report.unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(report.stale).toEqual([]);
  });

  it('lists each gap once, with a sentence saying what is wrong, and leaves out only tracked pages with a reason', () => {
    expect(new Set(KNOWN_GAPS.map(keyOf)).size).toBe(KNOWN_GAPS.length);
    for (const gap of KNOWN_GAPS) {
      expect(gap.reason.trim(), keyOf(gap).replace(/\0/g, ' ')).toMatch(/\S.*\.$/);
    }
    const tracked = new Set(trackedFiles());
    for (const entry of LEFT_OUT) {
      expect(tracked.has(entry.file), `${entry.file} is a tracked file`).toBe(true);
      expect(entry.reason.trim(), entry.file).not.toBe('');
    }
  });

  it('reports a page that imports a class the SDK does not have, and passes one it has', () => {
    const [somePackage, itsFiles] = [...sdk.packages].find(([name]) => name.startsWith(sdk.basePackage + '.'))!;
    const real = `${somePackage}.${[...itsFiles][0]}`;
    const missing = `${somePackage}.NoSuchClassInTheSdk`;
    const page = ['Use it:', '', '```java', `import ${real};`, `import ${missing};`, '```', ''].join('\n');
    const result = check([{ file: 'page.md', text: page }], sdk, []);
    expect([result.files, result.blocks, result.imports]).toEqual([1, 1, 2]);
    expect(result.gaps.map((gap) => [gap.file, gap.line, gap.name])).toEqual([['page.md', 5, missing]]);
    expect(result.unlisted).toHaveLength(1);
    expect(result.unlisted[0]).toContain(`page.md:5 import ${missing}: `);
    expect(result.unlisted[0]).toContain('has no NoSuchClassInTheSdk.java');
  });

  describe('the checker, on a small SDK and a small page', () => {
    it('takes the base package the package declarations share', () => {
      expect(TINY_SDK.basePackage).toBe('com.tiny.sdk');
      expect(sharedPrefix(['a.b.c', 'a.b.d.e', 'a.b'])).toBe('a.b');
      expect(sharedPrefix(['a.bc', 'a.b'])).toBe('a');
      expect(sharedPrefix(['a.b', 'c.d'])).toBe('');
      expect(declaredPackage('// package not.this;\n@Tagged\npackage a . b;\nclass C {}')).toBe('a.b');
      expect(declaredPackage('class C {}')).toBeNull();
    });

    it('reads the imports of the SDK in Java blocks only, with their lines, comments and strings aside', () => {
      const read = sdkImports('page.md', TINY_PAGE, TINY_SDK.basePackage);
      expect(read.blocks).toBe(4);
      expect(read.imports.map((imp) => [imp.line, imp.name])).toEqual([
        [4, 'com.tiny.sdk.Client'],
        [6, 'static com.tiny.sdk.Client.create'],
        [11, 'com.tiny.sdk.Missing'],
        [21, 'com.tiny.sdk.util.*'],
        [23, 'com.tiny.sdk.Client.Mode'],
        [27, 'static com.tiny.sdk.Client.vanished'],
        [41, 'com.tiny.sdk.none.*'],
      ]);
    });

    it('reports the imports of the small page that do not resolve', () => {
      const result = check([{ file: 'page.md', text: TINY_PAGE }], TINY_SDK, []);
      expect(result.gaps).toEqual([
        { file: 'page.md', line: 11, name: 'com.tiny.sdk.Missing', problem: `${JAVA_SOURCES}/com/tiny/sdk has no Missing.java` },
        {
          file: 'page.md',
          line: 27,
          name: 'static com.tiny.sdk.Client.vanished',
          problem: `${JAVA_SOURCES}/com/tiny/sdk/Client.java declares no member vanished in Client`,
        },
        {
          file: 'page.md',
          line: 41,
          name: 'com.tiny.sdk.none.*',
          problem: `${JAVA_SOURCES} has no folder com/tiny/sdk/none with a .java file in it`,
        },
      ]);
      expect(result.unlisted).toHaveLength(3);
      expect(result.stale).toEqual([]);
    });

    it('needs the file of an imported class, in exact letter case', () => {
      expect(tinyProblem('import com.tiny.sdk.Client;')).toBeNull();
      expect(tinyProblem('import com.tiny.sdk.util.Text;')).toBeNull();
      expect(tinyProblem('import com . tiny . sdk . Client ;')).toBeNull();
      expect(tinyProblem('import com.tiny.sdk.client;')).toContain('has no client.java');
      expect(tinyProblem('import com.tiny.sdk.Text;')).toBe(
        `${JAVA_SOURCES}/com/tiny/sdk has no Text.java; the SDK has Text in com.tiny.sdk.util`,
      );
      expect(tinyProblem('import com.tiny.sdk.nowhere.Text;')).toContain('com/tiny/sdk has no nowhere.java and no folder nowhere');
      // An import without its semicolon is still an import a reader copies.
      expect(tinyProblem('import com.tiny.sdk.Missing')).toContain('has no Missing.java');
    });

    it('needs a nested type to be declared in the body of the class before it', () => {
      for (const name of ['Mode', 'Builder', 'Hook', 'Marked', 'Builder.Options']) {
        expect(tinyProblem(`import com.tiny.sdk.Client.${name};`), name).toBeNull();
      }
      // Named in a comment or a string, declared one level deeper or in a method, a field, a method: none is a nested type.
      for (const name of ['Ghost', 'Fake', 'Options', 'Local', 'LIMIT', 'create', 'Mode.FAST', 'Builder.Hook']) {
        expect(tinyProblem(`import com.tiny.sdk.Client.${name};`), name).toBe(
          `${JAVA_SOURCES}/com/tiny/sdk/Client.java declares no nested class, interface, enum or record Client.${name}`,
        );
      }
      expect(tinyProblem('import com.tiny.sdk.Missing.Inner;')).toContain('has no Missing.java');
    });

    it('needs the folder of a wildcard import to hold a .java file', () => {
      expect(tinyProblem('import com.tiny.sdk.*;')).toBeNull();
      expect(tinyProblem('import com.tiny.sdk.util.*;')).toBeNull();
      // The nested types of a class can be imported the same way.
      expect(tinyProblem('import com.tiny.sdk.Client.*;')).toBeNull();
      expect(tinyProblem('import com.tiny.sdk.Util.*;')).toContain('has no folder com/tiny/sdk/Util with a .java file in it');
      expect(tinyProblem('import com.tiny.sdk.util.text.*;')).toContain('has no folder com/tiny/sdk/util/text');
      // com/tiny is a folder of the sources, but it holds folders only.
      const bare: JavaImport = { file: 'page.md', line: 1, name: 'com.tiny.*', isStatic: false, wildcard: true, parts: ['com', 'tiny'] };
      expect(problemOf(TINY_SDK, bare)).toBe(`${JAVA_SOURCES} has no folder com/tiny with a .java file in it`);
    });

    it('needs the class of a static import to exist and to declare the member', () => {
      const members = ['create', 'LIMIT', 'RETRIES', 'counts', 'note', 'sizes', 'widths', 'Mode', 'Builder', 'Hook', 'Marked'];
      for (const name of [...members, 'Mode.FAST', 'Mode.SLOW', 'Mode.label', 'Builder.name', 'Builder.Options', 'Marked.value']) {
        expect(tinyProblem(`import static com.tiny.sdk.Client.${name};`), name).toBeNull();
      }
      expect(tinyProblem('import static com.tiny.sdk.util.Text.trim;')).toBeNull();
      expect(tinyProblem('import static com.tiny.sdk.Client.*;')).toBeNull();
      expect(tinyProblem('import static com.tiny.sdk.Client.Mode.*;')).toBeNull();
      // A constructor, a local, a parameter, a type that is only used, text in a string or a comment: none is a member.
      const absent = ['Client', 'local', 'Local', 'name', 'extra', 'faked', 'Fake', 'Ghost', 'String', 'Integer', 'T'];
      for (const name of [...absent, 'IllegalStateException', 'IOException', 'Deprecated', 'since', 'tune', 'A']) {
        expect(tinyProblem(`import static com.tiny.sdk.Client.${name};`), name).toBe(
          `${JAVA_SOURCES}/com/tiny/sdk/Client.java declares no member ${name} in Client`,
        );
      }
      expect(tinyProblem('import static com.tiny.sdk.Client.Mode.Mode;')).toContain('declares no member Mode in Mode');
      expect(tinyProblem('import static com.tiny.sdk.Client.Mode.s;')).toContain('declares no member s in Mode');
      expect(tinyProblem('import static com.tiny.sdk.Missing.member;')).toContain('has no Missing.java');
      expect(tinyProblem('import static com.tiny.sdk.Missing.*;')).toContain('has no Missing.java');
      expect(tinyProblem('import static com.tiny.sdk.Client.Missing.member;')).toContain('declares no nested class');
    });

    it('fails an unlisted gap, passes a listed one, and fails a listed gap that is gone', () => {
      const page = { file: 'page.md', text: TINY_PAGE };
      const entry = (line: number, name: string): Gap => ({ file: 'page.md', line, name, reason: 'The small SDK has no such name.' });
      const all = [entry(11, 'com.tiny.sdk.Missing'), entry(27, 'static com.tiny.sdk.Client.vanished'), entry(41, 'com.tiny.sdk.none.*')];
      expect(check([page], TINY_SDK, all)).toMatchObject({ unlisted: [], stale: [] });

      const oneShort = check([page], TINY_SDK, all.slice(1));
      expect(oneShort.unlisted).toEqual([`page.md:11 import com.tiny.sdk.Missing: ${JAVA_SOURCES}/com/tiny/sdk has no Missing.java`]);
      expect(oneShort.stale).toEqual([]);

      const mended = check([page], TINY_SDK, [...all, entry(4, 'com.tiny.sdk.Client')]);
      expect(mended.unlisted).toEqual([]);
      expect(mended.stale).toEqual(['page.md:4 import com.tiny.sdk.Client (now resolves: remove the entry)']);

      const gone = check([page], TINY_SDK, [...all, entry(8, 'com.tiny.sdk.Removed')]);
      expect(gone.stale).toEqual(['page.md:8 import com.tiny.sdk.Removed (no such import at that line: remove the entry)']);

      const moved = check([page], TINY_SDK, [entry(9, 'com.tiny.sdk.Missing'), ...all.slice(1)]);
      expect(moved.unlisted).toHaveLength(1);
      expect(moved.stale).toEqual(["page.md:9 import com.tiny.sdk.Missing (the import is at line 11 now: change the entry's line)"]);
    });
  });
});
