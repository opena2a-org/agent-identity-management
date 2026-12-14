import { describe, it, expect, beforeAll } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every method the Python code of the repository's Markdown calls on an
 * aim_sdk object is one the Python SDK's source defines.
 *
 * tests/docs-python-syntax.test.ts and its siblings compile the Python blocks,
 * and tests/markdown-python-imports.test.ts holds that the names they import
 * from aim_sdk exist. Neither sees `agent.perform_action(...)` once the SDK
 * renames or drops perform_action: the import still resolves, the block still
 * compiles, and a reader who copies it meets an AttributeError on the first
 * call. tests/docs-java-calls.test.ts does this for the Java SDK; this test
 * does it for Python. It reads, and never changes, the Markdown and the SDK.
 *
 * - Pages: every Markdown file (.md, .markdown, .mdx) git tracks, with
 *   node_modules, virtual environments, build output and tool state left out
 *   at any depth (LEFT_OUT_DIRS, and any folder whose name starts with a dot).
 * - Blocks: fenced code blocks (``` or ~~~) tagged python or py. When the
 *   opening fence stands indented (a block inside a list item), up to that
 *   many leading spaces are removed from each line, as the block renders.
 *   A page's blocks are read in order, and what one block binds holds in the
 *   blocks after it, as a reader running the page's steps in one session has.
 * - SDK names: the names a block binds with `from aim_sdk[.x] import a [as b]`
 *   and the module names it binds with `import aim_sdk[.x] [as m]`.
 * - SDK objects: a name assigned (`=`, `: T =`, or `with ... as name`) the
 *   result of a call to an SDK name, perhaps through an attribute and perhaps
 *   awaited: `agent = secure("x")`, `client = AIMClient.from_credentials("x")`,
 *   `async with AIMClient(...) as client`. Assigning anything else to the name
 *   later drops it.
 * - Calls: `obj.method(` and the decorator `@obj.method` on such an object or
 *   on an SDK name itself (`AIMClient.from_credentials(`), and
 *   `aim_sdk.name(` on the package. The tokens are read with a small
 *   tokenizer that knows strings, comments, brackets and line continuations,
 *   so text in a string or a comment is never read as a call, and
 *   `self.agent.x(` is not a call on `agent`.
 * - Resolving, by reading sdk/python/aim_sdk as text (its test folders,
 *   test_*.py, *_test.py and conftest.py left out; nothing is run or
 *   imported): a call resolves when its method name is defined somewhere in
 *   that source as a function or method (`def`, `async def`, so a property
 *   too), a class, or a class attribute (an assignment or annotation in a
 *   class body). `aim_sdk.name(` resolves too when aim_sdk/__init__.py binds
 *   the name at its top level (its TYPE_CHECKING imports included). The
 *   receiver's class is not checked: a method of the same name on another
 *   class counts, so this test catches a method no class has.
 * - Built-in values: an SDK function may return a dict, a list or a string,
 *   and `caps.items()` on its result is no SDK method. A method of a built-in
 *   type (BUILTIN_METHODS) resolves when the object came from a call to a
 *   function the SDK defines with that type in its return annotation
 *   (`-> Dict[str, List[str]]` gives dict and list). An unannotated function
 *   gives none, so `agent.get(...)` on what `secure(...)` returned still has
 *   to be an SDK method.
 *
 * KNOWN_GAPS lists the calls that did not resolve when this test was added,
 * by Markdown file, receiver and method. An unlisted unresolved call fails,
 * and so does a listed one that now resolves or is gone, so the list only
 * shrinks. No page and no SDK file is changed here: a wrong call is listed, to
 * be mended in its page or in the SDK.
 */

interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The name the method is called on, as the page writes it. */
  receiver: string;
  /** The method called. */
  method: string;
}

/**
 * Calls the SDK source does not define today; remove an entry when its page or
 * the SDK is mended. When this test was added, all 169 calls on SDK names and
 * objects in the Python blocks of 28 pages resolved, so the list is empty; the
 * checker's own cases below exercise a listed entry.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SDK_PACKAGE_DIR = join(REPO_ROOT, 'sdk', 'python', 'aim_sdk');
const PACKAGE = 'aim_sdk';
const MARKDOWN = /\.(md|markdown|mdx)$/i;
/** Folder names that hold dependencies, build output or tool state, at any depth. */
const LEFT_OUT_DIRS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  'coverage',
  'target',
  'venv',
  'env',
  'site-packages',
  'vendor',
  'third_party',
  '__pycache__',
]);
const PYTHON_TAGS = new Set(['python', 'py']);

/** The public methods of the built-in types an SDK function's return annotation can name. */
const BUILTIN_METHODS: ReadonlyMap<string, ReadonlySet<string>> = new Map([
  ['dict', new Set(['clear', 'copy', 'fromkeys', 'get', 'items', 'keys', 'pop', 'popitem', 'setdefault', 'update', 'values'])],
  ['list', new Set(['append', 'clear', 'copy', 'count', 'extend', 'index', 'insert', 'pop', 'remove', 'reverse', 'sort'])],
  ['tuple', new Set(['count', 'index'])],
  [
    'set',
    new Set([
      'add', 'clear', 'copy', 'difference', 'difference_update', 'discard', 'intersection', 'intersection_update',
      'isdisjoint', 'issubset', 'issuperset', 'pop', 'remove', 'symmetric_difference', 'symmetric_difference_update',
      'union', 'update',
    ]),
  ],
  [
    'str',
    new Set([
      'capitalize', 'casefold', 'center', 'count', 'encode', 'endswith', 'expandtabs', 'find', 'format', 'format_map',
      'index', 'isalnum', 'isalpha', 'isascii', 'isdecimal', 'isdigit', 'isidentifier', 'islower', 'isnumeric',
      'isprintable', 'isspace', 'istitle', 'isupper', 'join', 'ljust', 'lower', 'lstrip', 'partition', 'removeprefix',
      'removesuffix', 'replace', 'rfind', 'rindex', 'rjust', 'rpartition', 'rsplit', 'rstrip', 'split', 'splitlines',
      'startswith', 'strip', 'swapcase', 'title', 'translate', 'upper', 'zfill',
    ]),
  ],
]);
/** The names a return annotation writes for a built-in type, and the type they mean. */
const ANNOTATION_TYPES: ReadonlyMap<string, string> = new Map([
  ['dict', 'dict'], ['Dict', 'dict'], ['Mapping', 'dict'], ['MutableMapping', 'dict'],
  ['list', 'list'], ['List', 'list'], ['Sequence', 'list'],
  ['tuple', 'tuple'], ['Tuple', 'tuple'],
  ['set', 'set'], ['Set', 'set'], ['frozenset', 'set'], ['FrozenSet', 'set'],
  ['str', 'str'],
]);

// --- The pages ---

/** The tracked Markdown pages this test reads, relative to the repository's root. */
function markdownPages(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', '*.md', '*.markdown', '*.mdx'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && MARKDOWN.test(p))
    .filter((p) => !p.split('/').slice(0, -1).some((d) => d.startsWith('.') || LEFT_OUT_DIRS.has(d) || d.endsWith('.egg-info')))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && lstatSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

interface CodeBlock {
  /** 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

/** The fenced code blocks of `markdown` tagged python or py. */
function pythonBlocks(markdown: string): CodeBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: CodeBlock[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (open) {
      const close = /^(\s*)(`{3,}|~{3,})\s*$/.exec(line);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        if (PYTHON_TAGS.has(open.tag)) {
          const indent = open.indent;
          const code = lines
            .slice(open.start + 1, i)
            .map((l) => {
              const lead = /^ */.exec(l)![0].length;
              return l.slice(Math.min(lead, indent));
            })
            .join('\n');
          blocks.push({ firstLine: open.start + 2, code });
        }
        open = null;
      }
      continue;
    }
    const fence = /^( *)(`{3,}|~{3,})\s*([^\s`{,]*)/.exec(line);
    if (fence) {
      open = { char: fence[2][0], length: fence[2].length, indent: fence[1].length, tag: fence[3].toLowerCase(), start: i };
    }
  }
  return blocks;
}

// --- Python source, read as tokens ---

interface Token {
  kind: 'name' | 'op' | 'str' | 'num';
  /** The name, the operator, the number, or a string's content without prefix and quotes. */
  text: string;
  /** 0-based line in the source the token starts on. */
  line: number;
}

/** A logical line: the tokens up to a newline outside brackets, with the column its first token starts at. */
interface LogicalLine {
  indent: number;
  tokens: Token[];
}

const OPERATORS = [
  '**=', '//=', '>>=', '<<=', '...',
  '->', '==', '!=', '<=', '>=', ':=', '+=', '-=', '*=', '/=', '%=', '&=', '|=', '^=', '@=', '**', '//', '<<', '>>',
];
const NAME = /[\p{L}_][\p{L}\p{N}_]*/uy;
const STRING_PREFIX = /(?:[rRbBuUfFtT]{1,2})?(?=['"])/y;
const NUMBER = /(?:[0-9][0-9A-Za-z_.]*|\.[0-9][0-9A-Za-z_]*)/y;

function stickyMatch(re: RegExp, text: string, at: number): string | null {
  re.lastIndex = at;
  const m = re.exec(text);
  return m ? m[0] : null;
}

/** The logical lines of Python source. Tolerant: an unterminated string ends at its line's end. */
function logicalLines(code: string): LogicalLine[] {
  const out: LogicalLine[] = [];
  let tokens: Token[] = [];
  let indent = 0;
  let depth = 0;
  let line = 0;
  let lineStart = 0;
  let i = 0;
  const column = (at: number) => {
    let col = 0;
    for (let k = lineStart; k < at; k++) col = code[k] === '\t' ? col + 8 - (col % 8) : col + 1;
    return col;
  };
  const push = (kind: Token['kind'], text: string, at: number, tokenLine: number) => {
    if (tokens.length === 0) indent = column(at);
    tokens.push({ kind, text, line: tokenLine });
  };
  const flush = () => {
    if (tokens.length > 0) out.push({ indent, tokens });
    tokens = [];
    depth = 0;
  };
  while (i < code.length) {
    const c = code[i];
    if (c === '\n') {
      i++;
      line++;
      lineStart = i;
      if (depth === 0) flush();
      continue;
    }
    if (c === ' ' || c === '\t' || c === '\r' || c === '\f') {
      i++;
      continue;
    }
    if (c === '#') {
      while (i < code.length && code[i] !== '\n') i++;
      continue;
    }
    if (c === '\\' && (code[i + 1] === '\n' || (code[i + 1] === '\r' && code[i + 2] === '\n'))) {
      i += code[i + 1] === '\n' ? 2 : 3;
      line++;
      lineStart = i;
      continue;
    }
    const prefix = stickyMatch(STRING_PREFIX, code, i);
    if (prefix !== null) {
      const start = i;
      const startLine = line;
      const quote = code[i + prefix.length];
      const triple = code.startsWith(quote.repeat(3), i + prefix.length);
      let j = i + prefix.length + (triple ? 3 : 1);
      const contentStart = j;
      let contentEnd = -1;
      while (j < code.length) {
        const d = code[j];
        if (d === '\\') {
          if (code[j + 1] === '\n') {
            line++;
            lineStart = j + 2;
          }
          j += 2;
        } else if (triple && code.startsWith(quote.repeat(3), j)) {
          contentEnd = j;
          j += 3;
          break;
        } else if (!triple && d === quote) {
          contentEnd = j;
          j += 1;
          break;
        } else if (!triple && d === '\n') {
          break;
        } else {
          if (d === '\n') {
            line++;
            lineStart = j + 1;
          }
          j++;
        }
      }
      if (contentEnd < 0) contentEnd = Math.min(j, code.length);
      const savedLineStart = lineStart;
      if (tokens.length === 0) lineStart = code.lastIndexOf('\n', start - 1) + 1;
      push('str', code.slice(contentStart, contentEnd), start, startLine);
      lineStart = savedLineStart;
      i = j;
      continue;
    }
    const name = stickyMatch(NAME, code, i);
    if (name !== null) {
      push('name', name, i, line);
      i += name.length;
      continue;
    }
    const op = OPERATORS.find((o) => code.startsWith(o, i));
    if (op) {
      push('op', op, i, line);
      i += op.length;
      continue;
    }
    const num = stickyMatch(NUMBER, code, i);
    if (num !== null) {
      push('num', num, i, line);
      i += num.length;
      continue;
    }
    if ('([{'.includes(c)) depth++;
    if (')]}'.includes(c)) depth = Math.max(0, depth - 1);
    push('op', c, i, line);
    i++;
  }
  flush();
  return out;
}

const COMPOUND = new Set(['if', 'elif', 'else', 'while', 'for', 'try', 'except', 'finally', 'with', 'def', 'class', 'async']);

interface Statement {
  tokens: Token[];
  /** A compound statement's header, its colon taken off. */
  header: boolean;
}

const isOp = (t: Token | undefined, text: string) => t !== undefined && t.kind === 'op' && t.text === text;
const isName = (t: Token | undefined, text?: string) =>
  t !== undefined && t.kind === 'name' && (text === undefined || t.text === text);

/** A logical line's statements: split at `;` and after a compound header's colon. */
function statements(ll: LogicalLine): Statement[] {
  const out: Statement[] = [];
  let cur: Token[] = [];
  let depth = 0;
  for (const t of ll.tokens) {
    if (t.kind === 'op' && '([{'.includes(t.text)) depth++;
    if (t.kind === 'op' && ')]}'.includes(t.text)) depth = Math.max(0, depth - 1);
    if (depth === 0 && isOp(t, ';')) {
      if (cur.length > 0) out.push({ tokens: cur, header: false });
      cur = [];
      continue;
    }
    if (depth === 0 && isOp(t, ':') && cur.length > 0 && cur[0].kind === 'name' && COMPOUND.has(cur[0].text)) {
      out.push({ tokens: cur, header: true });
      cur = [];
      continue;
    }
    cur.push(t);
  }
  if (cur.length > 0) out.push({ tokens: cur, header: false });
  return out;
}

/** Split tokens at depth-0 occurrences of an operator. */
function splitAt(tokens: readonly Token[], op: string): Token[][] {
  const parts: Token[][] = [[]];
  let depth = 0;
  for (const t of tokens) {
    if (t.kind === 'op' && '([{'.includes(t.text)) depth++;
    if (t.kind === 'op' && ')]}'.includes(t.text)) depth = Math.max(0, depth - 1);
    if (depth === 0 && isOp(t, op)) parts.push([]);
    else parts[parts.length - 1].push(t);
  }
  return parts;
}

/** A dotted name at the start of tokens, and how many tokens it took. */
function dottedName(tokens: readonly Token[], from: number): { parts: string[]; end: number } {
  const parts: string[] = [];
  let k = from;
  while (isName(tokens[k])) {
    parts.push(tokens[k].text);
    if (!isOp(tokens[k + 1], '.')) {
      k++;
      break;
    }
    k += 2;
  }
  return { parts, end: k };
}

type ParsedImport =
  | { kind: 'import'; modules: { parts: string[]; boundAs: string }[] }
  | { kind: 'from'; dots: number; parts: string[]; names: { name: string; boundAs: string }[] };

/** What an import statement imports, or null when the statement is not an import. */
function parseImport(tokens: readonly Token[]): ParsedImport | null {
  if (isName(tokens[0], 'import')) {
    const modules = splitAt(tokens.slice(1), ',').flatMap((part) => {
      const { parts, end } = dottedName(part, 0);
      if (parts.length === 0) return [];
      // `import a.b.c` binds `a`; `import a.b.c as m` binds `m` to a.b.c.
      const alias = isName(part[end], 'as') && isName(part[end + 1]) ? part[end + 1].text : parts[0];
      return [{ parts, boundAs: alias }];
    });
    return { kind: 'import', modules };
  }
  if (isName(tokens[0], 'from')) {
    let k = 1;
    let dots = 0;
    while (isOp(tokens[k], '.') || isOp(tokens[k], '...')) {
      dots += tokens[k].text.length;
      k++;
    }
    const { parts, end } = dottedName(tokens, k);
    if (!isName(tokens[end], 'import')) return null;
    const rest = tokens.slice(end + 1).filter((t) => !isOp(t, '(') && !isOp(t, ')'));
    const names = splitAt(rest, ',').flatMap((part) => {
      if (isOp(part[0], '*')) return [{ name: '*', boundAs: '*' }];
      if (!isName(part[0])) return [];
      const alias = isName(part[1], 'as') && isName(part[2]) ? part[2].text : part[0].text;
      return [{ name: part[0].text, boundAs: alias }];
    });
    return { kind: 'from', dots, parts, names };
  }
  return null;
}

/** The names an assignment target binds: names, starred names, and tuples or lists of them. */
function targetNames(tokens: readonly Token[]): string[] {
  const names: string[] = [];
  for (let part of splitAt(tokens, ',')) {
    if (isOp(part[0], '*')) part = part.slice(1);
    if (part.length === 1 && isName(part[0])) {
      names.push(part[0].text);
    } else if (
      part.length >= 2 &&
      ((isOp(part[0], '(') && isOp(part[part.length - 1], ')')) || (isOp(part[0], '[') && isOp(part[part.length - 1], ']')))
    ) {
      names.push(...targetNames(part.slice(1, -1)));
    }
  }
  return names;
}

const isDefHeader = (t: readonly Token[]) => isName(t[0], 'def') || (isName(t[0], 'async') && isName(t[1], 'def'));

// --- The SDK's source: the names it defines ---

/** What the SDK's source defines, read as text. */
interface SdkIndex {
  /** Names defined as a function or method (so a property too), a class, or a class attribute, in any module. */
  members: Set<string>;
  /** Names aim_sdk/__init__.py binds at its top level. */
  packageNames: Set<string>;
  /** For each def name, the built-in types its return annotations name, across every def of that name. */
  returns: Map<string, Set<string>>;
}

/**
 * The built-in types the return annotation of a def header names as the value
 * returned: the outer type, seen through `Optional[...]`, `Union[...]` and
 * `|`, so `-> Optional[Dict[str, List[str]]]` gives dict alone.
 */
function returnTypes(header: readonly Token[]): string[] {
  const arrow = header.findIndex((t) => isOp(t, '->'));
  if (arrow < 0) return [];
  const types: string[] = [];
  /** For each open bracket, whether its contents are still the returned value (it follows Optional or Union). */
  const open: boolean[] = [];
  const annotation = header.slice(arrow + 1);
  annotation.forEach((t, k) => {
    if (t.kind === 'op' && '([{'.includes(t.text)) {
      const prev = annotation[k - 1];
      open.push(isName(prev, 'Optional') || isName(prev, 'Union'));
    } else if (t.kind === 'op' && ')]}'.includes(t.text)) {
      open.pop();
    } else if (isName(t) && open.every((x) => x) && ANNOTATION_TYPES.has(t.text)) {
      types.push(ANNOTATION_TYPES.get(t.text)!);
    }
  });
  return types;
}

/** The names Python source defines (every def and class at any depth, and the attributes of class bodies), adding the defs' return types to `returns`. */
function definedNames(source: string, returns: Map<string, Set<string>>): Set<string> {
  const names = new Set<string>();
  /** The def and class headers whose bodies enclose the current line, innermost last. */
  const scopes: { indent: number; kind: 'def' | 'class' }[] = [];
  for (const ll of logicalLines(source)) {
    while (scopes.length > 0 && ll.indent <= scopes[scopes.length - 1].indent) scopes.pop();
    let inClassBody = scopes.length > 0 && scopes[scopes.length - 1].kind === 'class';
    for (const st of statements(ll)) {
      const t = st.tokens;
      if (st.header) {
        if (isDefHeader(t)) {
          const n = isName(t[0], 'async') ? t[2] : t[1];
          if (isName(n)) {
            names.add(n.text);
            if (!returns.has(n.text)) returns.set(n.text, new Set());
            for (const type of returnTypes(t)) returns.get(n.text)!.add(type);
          }
          scopes.push({ indent: ll.indent, kind: 'def' });
          inClassBody = false;
        } else if (isName(t[0], 'class')) {
          if (isName(t[1])) names.add(t[1].text);
          scopes.push({ indent: ll.indent, kind: 'class' });
          inClassBody = true;
        }
        continue;
      }
      if (!inClassBody) continue;
      // A class attribute: `name = ...`, `a = b = ...`, `name: T [= ...]`.
      if (isName(t[0]) && isOp(t[1], ':')) {
        names.add(t[0].text);
        continue;
      }
      for (const target of splitAt(t, '=').slice(0, -1)) targetNames(target).forEach((n) => names.add(n));
    }
  }
  return names;
}

/** The names Python source binds at its top level: defs, classes, assignments and imports, TYPE_CHECKING blocks included. */
function topLevelNames(source: string): Set<string> {
  const names = new Set<string>();
  const scopes: number[] = [];
  for (const ll of logicalLines(source)) {
    while (scopes.length > 0 && ll.indent <= scopes[scopes.length - 1]) scopes.pop();
    let inBody = scopes.length > 0;
    for (const st of statements(ll)) {
      const t = st.tokens;
      if (!inBody) {
        const imp = parseImport(t);
        if (imp?.kind === 'import') imp.modules.forEach((m) => names.add(m.boundAs));
        else if (imp?.kind === 'from') imp.names.forEach((n) => n.boundAs !== '*' && names.add(n.boundAs));
        else if (st.header && isDefHeader(t)) {
          const n = isName(t[0], 'async') ? t[2] : t[1];
          if (isName(n)) names.add(n.text);
        } else if (st.header && isName(t[0], 'class') && isName(t[1])) names.add(t[1].text);
        else if (!st.header && isName(t[0]) && isOp(t[1], ':')) names.add(t[0].text);
        else if (!st.header) for (const target of splitAt(t, '=').slice(0, -1)) targetNames(target).forEach((n) => names.add(n));
      }
      if (st.header && (isDefHeader(t) || isName(t[0], 'class'))) {
        if (!inBody || scopes[scopes.length - 1] !== ll.indent) scopes.push(ll.indent);
        inBody = true;
      }
    }
  }
  return names;
}

const isTestPath = (name: string) => name === 'tests' || name === 'test' || /^test_.*\.py$|_test\.py$|^conftest\.py$/.test(name);

/** The .py files under `dir`, at any depth, test folders and files and caches left out. */
function pythonFiles(dir: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir).sort()) {
    const full = join(dir, name);
    const st = lstatSync(full);
    if (name.startsWith('.') || LEFT_OUT_DIRS.has(name) || isTestPath(name)) continue;
    if (st.isDirectory()) out.push(...pythonFiles(full));
    else if (st.isFile() && name.endsWith('.py')) out.push(full);
  }
  return out;
}

/** Builds an index from module sources: `init` is aim_sdk/__init__.py, `modules` every module of the package. */
function sdkIndex(init: string, modules: readonly string[]): SdkIndex {
  const members = new Set<string>();
  const returns = new Map<string, Set<string>>();
  for (const source of modules) for (const n of definedNames(source, returns)) members.add(n);
  return { members, packageNames: topLevelNames(init), returns };
}

function diskIndex(): SdkIndex {
  const files = pythonFiles(SDK_PACKAGE_DIR);
  return sdkIndex(
    readFileSync(join(SDK_PACKAGE_DIR, '__init__.py'), 'utf8'),
    files.map((f) => readFileSync(f, 'utf8'))
  );
}

// --- The pages' calls on SDK objects ---

interface SdkCall {
  file: string;
  /** 1-based line of the method name in the file; for the report only. */
  line: number;
  /** The name the method is called on, as the page writes it. */
  receiver: string;
  method: string;
  /** `module` for `aim_sdk.name(` on the package (or an alias of it); `member` otherwise. */
  kind: 'module' | 'member';
  /** For a call on an object, the name of the function whose call returned it (`secure` for `secure("x")`). */
  producer: string | null;
}

/** What a page's blocks have bound so far. */
interface Scope {
  /** Names bound by `from aim_sdk[.x] import ...`. */
  sdkNames: Set<string>;
  /** Names bound to the package aim_sdk itself (`import aim_sdk`, `import aim_sdk as a`). */
  packageAliases: Set<string>;
  /** Names bound to a submodule (`import aim_sdk.x as m`). */
  moduleAliases: Set<string>;
  /** Names bound to an object an SDK call returned, with the name of the function called. */
  objects: Map<string, string>;
}

const newScope = (): Scope => ({ sdkNames: new Set(), packageAliases: new Set(), moduleAliases: new Set(), objects: new Map() });

/** Whether `name` is something this test reads calls on. */
const isSdkReceiver = (s: Scope, name: string) =>
  s.sdkNames.has(name) || s.packageAliases.has(name) || s.moduleAliases.has(name) || s.objects.has(name);

/** The function called, when tokens are a call to an SDK name, perhaps awaited and through attributes: `[await] N(.a)*(`; else null. */
function sdkCallee(tokens: readonly Token[], s: Scope): string | null {
  let k = 0;
  if (isName(tokens[k], 'await')) k++;
  if (!isName(tokens[k]) || !isSdkReceiver(s, tokens[k].text)) return null;
  const { parts, end } = dottedName(tokens, k);
  if (!isOp(tokens[end], '(')) return null;
  // The call's closing bracket must end the expression: `secure("x").client` is not the agent.
  let depth = 0;
  for (let j = end; j < tokens.length; j++) {
    if (isOp(tokens[j], '(') || isOp(tokens[j], '[') || isOp(tokens[j], '{')) depth++;
    if (isOp(tokens[j], ')') || isOp(tokens[j], ']') || isOp(tokens[j], '}')) depth--;
    if (depth === 0) return j === tokens.length - 1 ? parts[parts.length - 1] : null;
  }
  return null;
}

/** Updates the scope for what one statement binds. */
function bindStatement(st: Statement, s: Scope): void {
  const t = st.tokens;
  const forget = (n: string) => {
    s.sdkNames.delete(n);
    s.packageAliases.delete(n);
    s.moduleAliases.delete(n);
    s.objects.delete(n);
  };
  const imp = parseImport(t);
  if (imp?.kind === 'import') {
    for (const m of imp.modules) {
      forget(m.boundAs);
      if (m.parts[0] !== PACKAGE) continue;
      if (m.boundAs === PACKAGE || m.parts.length === 1) s.packageAliases.add(m.boundAs);
      else s.moduleAliases.add(m.boundAs);
    }
    return;
  }
  if (imp?.kind === 'from') {
    const fromSdk = imp.dots === 0 && imp.parts[0] === PACKAGE;
    for (const n of imp.names) {
      if (n.boundAs === '*') continue;
      forget(n.boundAs);
      if (fromSdk) s.sdkNames.add(n.boundAs);
    }
    return;
  }
  if (st.header) {
    const rest = isName(t[0], 'async') ? t.slice(1) : t;
    if (isName(rest[0], 'with')) {
      for (const item of splitAt(rest.slice(1), ',')) {
        const asAt = item.findIndex((x) => isName(x, 'as'));
        if (asAt < 0) continue;
        const targets = targetNames(item.slice(asAt + 1));
        const callee = sdkCallee(item.slice(0, asAt), s);
        for (const n of targets) {
          forget(n);
          if (callee !== null && targets.length === 1) s.objects.set(n, callee);
        }
      }
    } else if (isName(rest[0], 'for')) {
      const inAt = rest.findIndex((x, k) => k > 0 && isName(x, 'in'));
      if (inAt > 0) targetNames(rest.slice(1, inAt)).forEach(forget);
    } else if (isDefHeader(t) || isName(t[0], 'class')) {
      const n = isName(t[0], 'async') ? t[2] : t[1];
      if (isName(n)) forget(n.text);
    }
    return;
  }
  // `name: T = value` or `name: T`
  if (isName(t[0]) && isOp(t[1], ':')) {
    const eq = t.findIndex((x) => isOp(x, '='));
    forget(t[0].text);
    const callee = eq > 0 ? sdkCallee(t.slice(eq + 1), s) : null;
    if (callee !== null) s.objects.set(t[0].text, callee);
    return;
  }
  const parts = splitAt(t, '=');
  if (parts.length < 2) return;
  const value = parts[parts.length - 1];
  const callee = sdkCallee(value, s);
  for (const target of parts.slice(0, -1)) {
    const names = targetNames(target);
    for (const n of names) {
      forget(n);
      if (callee !== null && names.length === 1 && target.length === 1) s.objects.set(n, callee);
    }
  }
}

/** The calls one statement makes on SDK names and objects. */
function callsIn(st: Statement, s: Scope, file: string, firstLine: number): SdkCall[] {
  const t = st.tokens;
  const found: SdkCall[] = [];
  for (let k = 0; k + 2 < t.length; k++) {
    const recv = t[k];
    if (!isName(recv) || !isSdkReceiver(s, recv.text) || !isOp(t[k + 1], '.') || !isName(t[k + 2])) continue;
    if (k > 0 && isOp(t[k - 1], '.')) continue; // `self.agent.x(` is not a call on `agent`
    const decorator = k === 1 && isOp(t[0], '@');
    if (!decorator && !isOp(t[k + 3], '(')) continue;
    const method = t[k + 2];
    found.push({
      file,
      line: firstLine + method.line,
      receiver: recv.text,
      method: method.text,
      kind: s.packageAliases.has(recv.text) ? 'module' : 'member',
      producer: s.objects.get(recv.text) ?? null,
    });
  }
  return found;
}

/** Every call on an SDK name or object in the Python blocks of a Markdown page, its blocks read in order. */
function sdkCalls(file: string, markdown: string): SdkCall[] {
  const scope = newScope();
  const found: SdkCall[] = [];
  for (const block of pythonBlocks(markdown)) {
    for (const ll of logicalLines(block.code)) {
      for (const st of statements(ll)) {
        found.push(...callsIn(st, scope, file, block.firstLine));
        bindStatement(st, scope);
      }
    }
  }
  return found;
}

interface Broken extends SdkCall {
  reason: string;
}

/** Why a call does not resolve, or null when it does. */
function unresolvedReason(call: SdkCall, index: SdkIndex): string | null {
  if (index.members.has(call.method)) return null;
  if (call.producer !== null) {
    for (const type of index.returns.get(call.producer) ?? []) if (BUILTIN_METHODS.get(type)?.has(call.method)) return null;
  }
  if (call.kind === 'module') {
    if (index.packageNames.has(call.method)) return null;
    return `aim_sdk/__init__.py binds no ${call.method}, and sdk/python/aim_sdk defines no function, class or class attribute of that name`;
  }
  return `sdk/python/aim_sdk defines no function, method, property, class or class attribute named ${call.method}`;
}

function checkPage(file: string, text: string, index: SdkIndex): Broken[] {
  const broken: Broken[] = [];
  for (const call of sdkCalls(file, text)) {
    const reason = unresolvedReason(call, index);
    if (reason !== null) broken.push({ ...call, reason });
  }
  return broken;
}

function gapKey(g: Pick<Gap, 'file' | 'receiver' | 'method'>): string {
  return `${g.file}: ${g.receiver}.${g.method}`;
}

function describeBroken(b: Broken): string {
  return `${b.file}:${b.line}: ${b.receiver}.${b.method}: ${b.reason}`;
}

/** The unresolved calls the list does not name, and the list's entries that resolve now or are gone. */
function compareWithList(broken: readonly Broken[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(gapKey));
  const stillBroken = new Set(broken.map(gapKey));
  return {
    unlisted: broken.filter((b) => !listed.has(gapKey(b))).map(describeBroken),
    mended: list.map(gapKey).filter((key) => !stillBroken.has(key)),
  };
}

describe('the Markdown Python SDK method checker', () => {
  const fakeIndex = sdkIndex(
    [
      'from typing import TYPE_CHECKING',
      'if TYPE_CHECKING:',
      '    from .client import AIMClient, register_agent',
      '    secure = register_agent',
      'def __getattr__(name):',
      '    inner_local = 1',
    ].join('\n'),
    [
      [
        '"""',
        'def in_docstring(): pass',
        '"""',
        '# def in_comment(): pass',
        'class AIMClient:',
        '    DEFAULT_TIMEOUT: int = 30',
        '    retries = backoff = 3',
        '    @property',
        '    def secrets(self):',
        '        local_value = 1',
        '        return local_value',
        '    async def perform_action(self, capability):',
        '        def wrapper(): pass',
        '        return wrapper',
        '    @classmethod',
        '    def from_credentials(cls, name): pass',
        'def register_agent(name):',
        '    return AIMClient()',
        'def discover(names) -> Optional[Dict[str, List[str]]]:',
        '    return {}',
        'MODULE_CONSTANT = 1',
      ].join('\n'),
    ]
  );
  const md = (code: string, tag = 'python') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${code}\n\`\`\`\n`;
  const calls = (doc: string) => sdkCalls('made-up.md', doc).map((c) => `${c.line} ${c.receiver}.${c.method}`);
  const unresolved = (doc: string) => checkPage('made-up.md', doc, fakeIndex).map((b) => `${b.line} ${b.receiver}.${b.method}`);

  it('reads the defs at any depth, classes and class attributes, and leaves out locals, module constants, docstrings and comments', () => {
    const { members, packageNames } = fakeIndex;
    for (const name of ['AIMClient', 'DEFAULT_TIMEOUT', 'retries', 'backoff', 'secrets', 'perform_action', 'wrapper', 'from_credentials', 'register_agent']) {
      expect(members, name).toContain(name);
    }
    for (const name of ['in_docstring', 'in_comment', 'local_value', 'MODULE_CONSTANT', 'inner_local']) {
      expect(members, name).not.toContain(name);
    }
    for (const name of ['TYPE_CHECKING', 'AIMClient', 'register_agent', 'secure', '__getattr__']) {
      expect(packageNames, name).toContain(name);
    }
    expect(packageNames).not.toContain('inner_local');
  });

  it('reports a made-up method called on an object a call to an SDK name returned', () => {
    const doc = md(
      [
        'from aim_sdk import secure',
        'agent = secure("x")',
        '@agent.perform_action(capability="db:read")',
        'def read(): pass',
        'agent.no_such_method(1)',
      ].join('\n')
    );
    expect(calls(doc)).toEqual(['8 agent.perform_action', '10 agent.no_such_method']);
    expect(checkPage('made-up.md', doc, fakeIndex).map(describeBroken)).toEqual([
      'made-up.md:10: agent.no_such_method: sdk/python/aim_sdk defines no function, method, property, class or class attribute named no_such_method',
    ]);
  });

  it('follows aliases, attribute calls, await, annotations, with-as and earlier blocks of the same page', () => {
    const doc =
      md(['import aim_sdk as aim', 'from aim_sdk import AIMClient as Client', 'client: Client = Client.from_credentials("x")'].join('\n')) +
      '\nProse.\n\n' +
      md(
        [
          'client.missing_one()',
          'other = await aim.secure("y")',
          'other.missing_two()',
          'async with Client(url) as c, open("f") as fh:',
          '    c.missing_three(); fh.read()',
          'aim.missing_four()',
          'aim.secure("z").missing_five()',
        ].join('\n')
      );
    expect(calls(doc)).toEqual([
      '8 Client.from_credentials',
      '18 client.missing_one',
      '19 aim.secure',
      '20 other.missing_two',
      '22 c.missing_three',
      '23 aim.missing_four',
      '24 aim.secure',
    ]);
    expect(unresolved(doc)).toEqual(['18 client.missing_one', '20 other.missing_two', '22 c.missing_three', '23 aim.missing_four']);
  });

  it('resolves a built-in method only on what a function annotated to return that type gave', () => {
    const doc = md(
      [
        'from aim_sdk import secure',
        'from aim_sdk.detection import discover',
        'caps = discover(["fs"])',
        'caps.items(); caps.append(1); caps.upper()',
        'agent = secure("x")',
        'agent.items()',
      ].join('\n')
    );
    expect(fakeIndex.returns.get('discover')).toEqual(new Set(['dict']));
    expect(unresolved(doc)).toEqual(['9 caps.append', '9 caps.upper', '11 agent.items']);
  });

  it('resolves aim_sdk.name( on the package through the names its __init__ binds', () => {
    const doc = md(['import aim_sdk', 'aim_sdk.secure("x")', 'aim_sdk.AIMClient()', 'aim_sdk.nothing()'].join('\n'));
    expect(checkPage('made-up.md', doc, fakeIndex).map(describeBroken)).toEqual([
      'made-up.md:9: aim_sdk.nothing: aim_sdk/__init__.py binds no nothing, and sdk/python/aim_sdk defines no function, class or class attribute of that name',
    ]);
  });

  it('ignores rebound names, other packages, attributes of attributes, strings, comments and other languages', () => {
    const doc =
      md(
        [
          'from aim_sdk import secure',
          'from other import Thing',
          'agent = secure("x")',
          'agent.client.no_such_a()',
          'self.agent.no_such_b()',
          'thing = Thing()',
          'thing.no_such_c()',
          'part = secure("x").client',
          'part.no_such_d()',
          '# agent.no_such_e()',
          'text = "agent.no_such_f()"',
          'agent.no_such_g',
          'agent = Thing()',
          'agent.no_such_h()',
        ].join('\n')
      ) +
      '\n```bash\npython -c "agent.no_such_i()"\n```\n' +
      '\n```\nagent.no_such_j()\n```\n';
    expect(calls(doc)).toEqual([]);
  });

  it('reads py blocks and indented fences', () => {
    const doc =
      md(['from aim_sdk import secure', 'agent = secure("x")'].join('\n'), 'py') +
      '\n1. A step:\n\n   ```python\n   agent.no_such_method()\n   ```\n';
    expect(unresolved(doc)).toEqual(['13 agent.no_such_method']);
  });

  it('tolerates a listed gap, and reports an unlisted one and a listed one that resolves', () => {
    const doc = md(['from aim_sdk import secure', 'agent = secure("x")', 'agent.no_such_listed()', 'agent.no_such_unlisted()'].join('\n'));
    const list: Gap[] = [
      { file: 'made-up.md', receiver: 'agent', method: 'no_such_listed' },
      { file: 'made-up.md', receiver: 'agent', method: 'perform_action' },
    ];
    expect(compareWithList(checkPage('made-up.md', doc, fakeIndex), list)).toEqual({
      unlisted: [
        'made-up.md:9: agent.no_such_unlisted: sdk/python/aim_sdk defines no function, method, property, class or class attribute named no_such_unlisted',
      ],
      mended: ['made-up.md: agent.perform_action'],
    });
  });
});

describe("the Markdown's Python calls only methods the Python SDK defines", () => {
  const pages: string[] = [];
  const calls: SdkCall[] = [];
  const broken: Broken[] = [];
  let index: SdkIndex;

  beforeAll(() => {
    index = diskIndex();
    pages.push(...markdownPages());
    for (const file of pages) {
      const text = readFileSync(join(REPO_ROOT, file), 'utf8');
      calls.push(...sdkCalls(file, text));
      broken.push(...checkPage(file, text, index));
    }
  });

  it('reads the tracked Markdown across the repository, and none from a dependency folder', () => {
    expect(pages).toContain('README.md');
    for (const dir of ['docs/', 'examples/', 'sdk/python/']) expect(pages.some((p) => p.startsWith(dir)), dir).toBe(true);
    expect(pages.filter((p) => p.split('/').some((d) => d === 'node_modules' || d === '.venv' || d === '.git'))).toEqual([]);
  });

  it("finds the README's `agent.perform_action`, and it resolves", () => {
    const found = calls.filter((c) => c.file === 'README.md' && c.receiver === 'agent' && c.method === 'perform_action');
    expect(found.length).toBeGreaterThan(0);
    expect(broken.filter((b) => b.file === 'README.md' && b.method === 'perform_action')).toEqual([]);
  });

  it('reports a made-up method on the README-style agent against the real SDK source', () => {
    const doc = '```python\nfrom aim_sdk import secure\nagent = secure("x")\nagent.perform_action_that_does_not_exist()\n```\n';
    expect(checkPage('made-up.md', doc, index).map((b) => `${b.line} ${b.receiver}.${b.method}`)).toEqual([
      '4 agent.perform_action_that_does_not_exist',
    ]);
  });

  it('has no unresolved call beyond KNOWN_GAPS', () => {
    expect(compareWithList(broken, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only calls that still do not resolve', () => {
    const { mended } = compareWithList(broken, KNOWN_GAPS);
    expect(mended, 'these calls resolve now or are gone: remove them from KNOWN_GAPS').toEqual([]);
  });
});
