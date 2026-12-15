import { describe, it, expect, beforeAll } from 'vitest';
import { spawnSync } from 'child_process';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every method the Python files outside the Python SDK call on an aim_sdk
 * object is one the Python SDK's source defines.
 *
 * tests/python-files-outside-sdk.test.ts holds that these files compile and
 * import only names aim_sdk has, and tests/markdown-python-sdk-methods.test.ts
 * holds the method calls of the Markdown's Python blocks. An imported name can
 * exist while a method called on it does not: the file still compiles and its
 * imports still resolve, and whoever runs it meets an AttributeError. This
 * test holds the files a user runs directly. It reads, and never changes,
 * those files and the SDK; no Python is run or imported.
 *
 * - Files: every .py file git tracks (`git ls-files`, so .venv, node_modules
 *   and other untracked folders never enter) outside sdk/python.
 * - Reading: as tests/markdown-python-sdk-methods.test.ts reads a page,
 *   whose helpers (copied below, since neither test file exports any) are a
 *   small tokenizer that knows strings, comments, brackets and line
 *   continuations. A file is read as one run of statements in order, at any
 *   depth, and what a statement binds holds in the statements after it.
 * - Traced receivers: only what the file itself shows comes from aim_sdk: a
 *   name bound by `from aim_sdk[.x] import a [as b]`, the module (`import
 *   aim_sdk [as m]`), and a name assigned (`=`, `: T =`, `with ... as`) the
 *   result of a call to such a name, perhaps awaited and through an attribute
 *   (`agent = secure("x")`, `c = AIMClient.from_credentials("x")`). Assigning
 *   anything else to the name later drops it. A call on any other receiver
 *   (`self.client.x(`, a parameter, a result of a call on an object) is left
 *   out, never guessed.
 * - Resolving: a call resolves when its method name is defined somewhere in
 *   sdk/python/aim_sdk (test folders and files left out) as a function,
 *   method, property, class or class attribute; `aim_sdk.name(` also when
 *   aim_sdk/__init__.py binds the name. The receiver's class is not checked.
 *   A method of a built-in type resolves on what a function the SDK
 *   annotates to return that type gave.
 *
 * KNOWN_GAPS lists the calls that did not resolve when this test was added,
 * by file, receiver and method, with one line on what is wrong. An unlisted
 * miss fails the test, naming file, line and method, and so does a listed one
 * that now resolves or is gone, so the list only shrinks. No file is mended
 * here.
 */

interface Gap {
  /** The .py file, relative to the repository's root. */
  file: string;
  /** The name the method is called on, as the file writes it. */
  receiver: string;
  /** The method called. */
  method: string;
  /** What is wrong. */
  reason: string;
}

/**
 * Calls the SDK source does not define today; remove an entry when its file or
 * the SDK is mended. When this test was added, all 27 traced calls in 10 files
 * resolved, so the list is empty; the checker's own cases below exercise a
 * listed entry.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SDK_PACKAGE_DIR = join(REPO_ROOT, 'sdk', 'python', 'aim_sdk');
const PACKAGE = 'aim_sdk';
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

// --- The files' calls on SDK objects ---

interface SdkCall {
  file: string;
  /** 1-based line of the method name in the file; for the report only. */
  line: number;
  /** The name the method is called on, as the file writes it. */
  receiver: string;
  method: string;
  /** `module` for `aim_sdk.name(` on the package (or an alias of it); `member` otherwise. */
  kind: 'module' | 'member';
  /** For a call on an object, the name of the function whose call returned it (`secure` for `secure("x")`). */
  producer: string | null;
}

/** What a file has bound so far. */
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

/** Every call on an SDK name or object in a Python file, its statements read in order. */
function sdkCalls(file: string, source: string): SdkCall[] {
  const scope = newScope();
  const found: SdkCall[] = [];
  for (const ll of logicalLines(source)) {
    for (const st of statements(ll)) {
      found.push(...callsIn(st, scope, file, 1));
      bindStatement(st, scope);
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

function checkFile(file: string, text: string, index: SdkIndex): Broken[] {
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

// --- The files ---

/** The .py files git tracks outside sdk/python, relative to the repository's root. */
function trackedPythonFiles(): string[] {
  const result = spawnSync('git', ['ls-files', '-z', '--cached', '--', '*.py'], {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    maxBuffer: 256 * 1024 * 1024,
  });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`git ls-files exited ${result.status}: ${result.stderr}`);
  return result.stdout
    .split('\0')
    .filter((f) => f !== '' && !f.startsWith('sdk/python/'))
    .filter((f) => !f.split('/').slice(0, -1).some((d) => d.startsWith('.') || LEFT_OUT_DIRS.has(d) || d.endsWith('.egg-info')))
    .filter((f) => existsSync(join(REPO_ROOT, f)) && lstatSync(join(REPO_ROOT, f)).isFile())
    .sort();
}

describe('the checker of Python files', () => {
  const index = sdkIndex(
    ['from .client import register_agent', 'secure = register_agent'].join('\n'),
    ['class AIMClient:\n    def perform_action(self): ...\n    @classmethod\n    def from_credentials(cls): ...\n\ndef register_agent(): ...']
  );

  it('reports a made-up method on an object a traced call returned, with file, line and method', () => {
    const src = 'from aim_sdk import secure\nagent = secure("x")\nagent.perform_action()\nagent.nope()\n';
    expect(checkFile('x.py', src, index).map(describeBroken)).toEqual([
      'x.py:4: agent.nope: sdk/python/aim_sdk defines no function, method, property, class or class attribute named nope',
    ]);
  });

  it('leaves out receivers it cannot trace', () => {
    const src = [
      'from aim_sdk import AIMClient',
      'def f(client):',
      '    client.nope()',
      'class A:',
      '    def g(self):',
      '        self.client.nope()',
      'x = other()',
      'x.nope()',
      'c = AIMClient.from_credentials("a")',
      'c = something_else()',
      'c.nope()',
      '',
    ].join('\n');
    expect(sdkCalls('x.py', src).map((c) => `${c.receiver}.${c.method}`)).toEqual(['AIMClient.from_credentials']);
  });

  it('tolerates a listed gap, and reports an unlisted one and a listed one that resolves', () => {
    const src = 'from aim_sdk import secure\nagent = secure("x")\nagent.nope()\n';
    const broken = checkFile('x.py', src, index);
    const gap = { file: 'x.py', receiver: 'agent', method: 'nope', reason: 'test' };
    expect(compareWithList(broken, [gap])).toEqual({ unlisted: [], mended: [] });
    expect(compareWithList(broken, []).unlisted).toHaveLength(1);
    expect(compareWithList([], [gap]).mended).toEqual(['x.py: agent.nope']);
  });
});

describe('the Python files outside the SDK call only methods the Python SDK defines', () => {
  const files: string[] = [];
  const calls: SdkCall[] = [];
  const broken: Broken[] = [];

  beforeAll(() => {
    const index = diskIndex();
    files.push(...trackedPythonFiles());
    for (const file of files) {
      const text = readFileSync(join(REPO_ROOT, file), 'utf8');
      calls.push(...sdkCalls(file, text));
      broken.push(...checkFile(file, text, index));
    }
  });

  it('reads the tracked Python files outside sdk/python, and none from a dependency folder', () => {
    expect(files.length).toBeGreaterThan(0);
    expect(files.filter((f) => f.startsWith('sdk/python/'))).toEqual([]);
    expect(files.filter((f) => f.split('/').some((d) => d === 'node_modules' || d === '.venv'))).toEqual([]);
  });

  it('examines at least one traced call', () => {
    expect(calls.length).toBeGreaterThan(0);
  });

  it('has no unresolved call beyond KNOWN_GAPS', () => {
    expect(compareWithList(broken, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only calls that still do not resolve', () => {
    const { mended } = compareWithList(broken, KNOWN_GAPS);
    expect(mended, 'these calls resolve now or are gone: remove them from KNOWN_GAPS').toEqual([]);
  });
});
