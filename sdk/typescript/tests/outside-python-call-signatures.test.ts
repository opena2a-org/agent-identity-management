import { describe, it, expect, beforeAll } from 'vitest';
import { spawnSync } from 'child_process';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every call the Python files outside the Python SDK make to a function, a
 * class or a method of aim_sdk fits the signature the SDK's source gives it.
 *
 * tests/outside-python-aim-sdk-methods.test.ts holds that the methods these
 * files call exist; a method that exists can still be called wrongly, and
 * whoever runs the file then meets a TypeError. This test reads, and never
 * changes, those files and the SDK; no Python is run or imported.
 *
 * - Files: every .py file git tracks outside sdk/python, as the test above
 *   finds them, read with the same small tokenizer (copied below, since no
 *   test file exports any helper). A file is read as one run of statements in
 *   order, at any depth.
 * - Traced calls: `N(` where N is a name bound by `from aim_sdk[.x] import N
 *   [as M]`, `aim_sdk.N(` and `module.N(` through an alias of the package or
 *   a submodule, `Class.method(` of an imported class (class and static
 *   methods only), and `obj.method(` where obj was assigned the result of
 *   calling an SDK class, or an SDK function whose return annotation names an
 *   SDK class. Assigning anything else to the name drops it.
 * - Definitions: a function or class defined at the top level of a module of
 *   sdk/python/aim_sdk (test files left out), under a name defined once; a
 *   class's constructor is its own __init__, or the fields of a @dataclass
 *   with no base class; a method is one defined in the class's own body
 *   once, with no decorator but classmethod, staticmethod, abstractmethod
 *   and the context-manager ones. A call to anything else is left alone.
 * - Compared: every keyword is a parameter the definition names, the
 *   positional arguments are not more than it takes, no parameter is given
 *   twice, and every parameter without a default is given. A call spreading
 *   *args or **kwargs is left alone altogether, and a definition taking *args
 *   (for the positional count) or **kwargs (for the keywords) is not held to
 *   that part.
 *
 * KNOWN_GAPS lists the calls that did not fit when this test was added. An
 * unlisted misfit fails the test, and so does a listed gap that no longer is
 * one, so the list only shrinks. No file is mended here.
 */

interface Gap {
  /** The .py file, relative to the repository's root. */
  file: string;
  /** 1-based line of the call's name. */
  line: number;
  /** The call, as `callee(...)`. */
  call: string;
  /** What does not fit. */
  reason: string;
}

/**
 * Calls that do not fit today, each with file, line, call and what does not
 * fit. When this test was added it examined 44 calls in 14 files and all
 * fitted, so the list is empty; the checker's own cases below exercise a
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

// --- Python source, read as tokens (as tests/outside-python-aim-sdk-methods.test.ts reads it) ---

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

// --- The SDK's source: the signatures it defines ---

interface Param {
  name: string;
  kind: 'pos' | 'posonly' | 'kwonly' | 'var' | 'varkw';
  hasDefault: boolean;
}

interface FuncDef {
  name: string;
  params: Param[];
  /** Decorator names; `?` for one that is a call or not a plain name. */
  decorators: string[];
  /** The class a return annotation names (`-> X`, `-> "X"`, `-> Optional[X]`), or null. */
  returns: string | null;
}

interface ClassDef {
  name: string;
  hasBases: boolean;
  dataclass: { kwOnly: boolean } | null;
  fields: Param[];
  methods: Map<string, FuncDef[]>;
}

interface SdkIndex {
  functions: Map<string, FuncDef[]>;
  classes: Map<string, ClassDef[]>;
  /** Names aim_sdk/__init__.py gives to another name (`secure = register_agent`). */
  aliases: Map<string, string>;
}

/** The parameters a def header takes. */
function parseParams(header: readonly Token[]): Param[] {
  const open = header.findIndex((t) => isOp(t, '('));
  if (open < 0) return [];
  let depth = 0;
  let close = header.length;
  for (let k = open; k < header.length; k++) {
    if (isOp(header[k], '(') || isOp(header[k], '[') || isOp(header[k], '{')) depth++;
    if (isOp(header[k], ')') || isOp(header[k], ']') || isOp(header[k], '}')) depth--;
    if (depth === 0) {
      close = k;
      break;
    }
  }
  const parts = splitAt(header.slice(open + 1, close), ',').filter((p) => p.length > 0);
  const params: Param[] = [];
  let afterStar = false;
  for (const part of parts) {
    if (isOp(part[0], '/')) {
      for (const p of params) if (p.kind === 'pos') p.kind = 'posonly';
      continue;
    }
    if (isOp(part[0], '*') && part.length === 1) {
      afterStar = true;
      continue;
    }
    if (isOp(part[0], '*') && isName(part[1])) {
      params.push({ name: part[1].text, kind: 'var', hasDefault: false });
      afterStar = true;
      continue;
    }
    if (isOp(part[0], '**') && isName(part[1])) {
      params.push({ name: part[1].text, kind: 'varkw', hasDefault: false });
      continue;
    }
    if (isName(part[0])) {
      params.push({
        name: part[0].text,
        kind: afterStar ? 'kwonly' : 'pos',
        hasDefault: splitAt(part, '=').length > 1,
      });
    }
  }
  return params;
}

/** The class name a def header's return annotation gives, when it is one name or Optional of one. */
function returnClass(header: readonly Token[]): string | null {
  const arrow = header.findIndex((t) => isOp(t, '->'));
  if (arrow < 0) return null;
  let ann = header.slice(arrow + 1);
  if (isName(ann[0], 'Optional') && isOp(ann[1], '[') && isOp(ann[ann.length - 1], ']')) ann = ann.slice(2, -1);
  if (ann.length === 1 && (isName(ann[0]) || ann[0].kind === 'str')) return ann[0].text.replace(/^['"]|['"]$/g, '');
  return null;
}

/** The decorator a statement spells: its dotted name's last part, or `?`. */
function decoratorName(tokens: readonly Token[]): string {
  const { parts, end } = dottedName(tokens, 1);
  return parts.length > 0 && end >= tokens.length ? parts[parts.length - 1] : '?';
}

const add = <V>(map: Map<string, V[]>, key: string, value: V) => map.set(key, [...(map.get(key) ?? []), value]);

/** Reads the top-level functions and classes of module sources, and the aliases of the package's __init__. */
function sdkIndex(init: string, modules: readonly string[]): SdkIndex {
  const functions = new Map<string, FuncDef[]>();
  const classes = new Map<string, ClassDef[]>();
  for (const source of modules) {
    /** Enclosing headers, innermost last; `cls` is set for a top-level class's own body. */
    const scopes: { indent: number; cls: ClassDef | null }[] = [];
    let decorators: string[] = [];
    for (const ll of logicalLines(source)) {
      while (scopes.length > 0 && ll.indent <= scopes[scopes.length - 1].indent) scopes.pop();
      const top = scopes[scopes.length - 1];
      const inClass = scopes.length === 1 && top.cls !== null && ll.indent > top.indent ? top.cls : null;
      for (const st of statements(ll)) {
        const t = st.tokens;
        if (isOp(t[0], '@')) {
          decorators.push(decoratorName(t));
          continue;
        }
        if (st.header && isDefHeader(t)) {
          const n = isName(t[0], 'async') ? t[2] : t[1];
          const def: FuncDef = { name: n?.text ?? '', params: parseParams(t), decorators, returns: returnClass(t) };
          if (isName(n)) {
            if (scopes.length === 0) add(functions, n.text, def);
            else if (inClass) add(inClass.methods, n.text, def);
          }
          scopes.push({ indent: ll.indent, cls: null });
        } else if (st.header && isName(t[0], 'class') && isName(t[1])) {
          let cls: ClassDef | null = null;
          if (scopes.length === 0) {
            const dc = decorators.includes('dataclass');
            cls = {
              name: t[1].text,
              hasBases: isOp(t[2], '(') && !isOp(t[3], ')'),
              dataclass: dc ? { kwOnly: false } : null,
              fields: [],
              methods: new Map(),
            };
            add(classes, cls.name, cls);
          }
          scopes.push({ indent: ll.indent, cls });
        } else if (st.header) {
          scopes.push({ indent: ll.indent, cls: null });
        } else if (inClass && isName(t[0]) && isOp(t[1], ':') && !t.some((x) => isName(x, 'ClassVar'))) {
          inClass.fields.push({ name: t[0].text, kind: 'pos', hasDefault: t.some((x) => isOp(x, '=')) });
        }
        decorators = [];
      }
    }
  }
  const aliases = new Map<string, string>();
  for (const ll of logicalLines(init)) {
    for (const st of statements(ll)) {
      const t = st.tokens;
      if (ll.indent === 0 && isName(t[0]) && isOp(t[1], '=') && isName(t[2]) && t.length === 3) aliases.set(t[0].text, t[2].text);
      if (ll.indent === 0 && isName(t[0], '_ALIASES')) {
        // `_ALIASES = {"secure": ("client", "register_agent")}` names the target as the tuple's last string.
        const strs = t.filter((x) => x.kind === 'str').map((x) => x.text);
        for (let k = 0; k + 2 < strs.length; k += 3) aliases.set(strs[k], strs[k + 2]);
      }
    }
  }
  return { functions, classes, aliases };
}

function diskIndex(): SdkIndex {
  const files = pythonFiles(SDK_PACKAGE_DIR);
  return sdkIndex(
    readFileSync(join(SDK_PACKAGE_DIR, '__init__.py'), 'utf8'),
    files.map((f) => readFileSync(f, 'utf8'))
  );
}

// --- Resolving a call to a signature ---

interface Signature {
  /** What the definition is called, for the report. */
  label: string;
  params: Param[];
}

const KEEPS_SIGNATURE = new Set(['classmethod', 'staticmethod', 'abstractmethod', 'contextmanager', 'asynccontextmanager']);

/** A def's signature with its first parameter dropped when the call binds it, or null when the def is not one to compare against. */
function signatureOf(label: string, defs: readonly FuncDef[] | undefined, via: 'instance' | 'class' | 'plain'): Signature | null {
  if (!defs || defs.length !== 1) return null;
  const [def] = defs;
  if (!def.decorators.every((d) => KEEPS_SIGNATURE.has(d))) return null;
  const isClassMethod = def.decorators.includes('classmethod');
  const isStatic = def.decorators.includes('staticmethod');
  let params = def.params;
  if (via !== 'plain') {
    if (via === 'class' && !isClassMethod && !isStatic) return null; // an unbound method: its first argument is the instance
    if (!isStatic) params = params.slice(1);
  }
  return { label, params };
}

/** The signature a class's constructor takes, or null when it is not read from the source. */
function constructorOf(defs: readonly ClassDef[] | undefined): Signature | null {
  if (!defs || defs.length !== 1) return null;
  const [cls] = defs;
  const init = signatureOf(`${cls.name}(...)`, cls.methods.get('__init__'), 'instance');
  if (init) return init;
  if (cls.methods.has('__init__') || cls.methods.has('__new__')) return null;
  if (cls.dataclass && !cls.hasBases) return { label: `${cls.name}(...)`, params: cls.fields };
  return null;
}

/** The name an SDK name stands for in the SDK's source (`secure` is `register_agent`). */
function resolveName(index: SdkIndex, name: string): string {
  return index.functions.has(name) || index.classes.has(name) ? name : index.aliases.get(name) ?? name;
}

/** The signature a call to the SDK's top-level `name` takes, the class it returns an instance of, and whether it is a class. */
function resolveCallable(index: SdkIndex, rawName: string): { sig: Signature | null; makes: string | null } {
  const name = resolveName(index, rawName);
  const isFunc = index.functions.has(name);
  const isClass = index.classes.has(name);
  if (isFunc === isClass) return { sig: null, makes: null }; // unknown, or defined as both
  if (isClass) return { sig: constructorOf(index.classes.get(name)), makes: index.classes.get(name)!.length === 1 ? name : null };
  const defs = index.functions.get(name)!;
  const returns = defs.length === 1 ? defs[0].returns : null;
  return { sig: signatureOf(`${name}()`, defs, 'plain'), makes: returns !== null && index.classes.get(returns)?.length === 1 ? returns : null };
}

// --- Comparing a call with a signature ---

interface Arg {
  kind: 'positional' | 'keyword' | 'star' | 'starstar';
  /** The keyword's name. */
  name: string;
}

/** The problems a call has against a signature; none for a call that spreads. */
function compareCall(sig: Signature, args: readonly Arg[]): string[] {
  if (args.some((a) => a.kind === 'star' || a.kind === 'starstar')) return [];
  const problems: string[] = [];
  const positional = args.filter((a) => a.kind === 'positional').length;
  const slots = sig.params.filter((p) => p.kind === 'pos' || p.kind === 'posonly');
  const takesVar = sig.params.some((p) => p.kind === 'var');
  const takesKw = sig.params.some((p) => p.kind === 'varkw');
  if (!takesVar && positional > slots.length) {
    problems.push(`passes ${positional} positional argument${positional === 1 ? '' : 's'}, ${sig.label} takes ${slots.length}`);
  }
  const given = new Set(slots.slice(0, positional).map((p) => p.name));
  for (const a of args) {
    if (a.kind !== 'keyword') continue;
    const named = sig.params.find((p) => p.name === a.name && (p.kind === 'pos' || p.kind === 'kwonly'));
    if (!named) {
      if (!takesKw) problems.push(`passes the keyword ${a.name}, which ${sig.label} does not take`);
    } else if (given.has(a.name)) {
      problems.push(`gives ${a.name} twice, by position and by keyword`);
    } else {
      given.add(a.name);
    }
  }
  for (const p of sig.params) {
    if ((p.kind === 'pos' || p.kind === 'posonly' || p.kind === 'kwonly') && !p.hasDefault && !given.has(p.name)) {
      problems.push(`leaves out ${p.name}, which ${sig.label} requires`);
    }
  }
  return problems;
}

// --- The files' calls ---

interface Scope {
  /** Names bound by `from aim_sdk[.x] import N [as M]`: M to N. */
  sdkNames: Map<string, string>;
  /** Names bound to aim_sdk itself or one of its submodules. */
  modules: Set<string>;
  /** Names assigned an SDK class's instance: the name to the class. */
  objects: Map<string, string>;
}

interface Examined {
  file: string;
  /** 1-based line of the callee's last name. */
  line: number;
  call: string;
  problems: string[];
}

/** What a statement assigns to a single name, perhaps `x: T = ...` or `with ... as x`: the value's tokens. */
function bindings(st: Statement): { names: string[]; value: Token[] | null } {
  const t = st.tokens;
  if (st.header) {
    const rest = isName(t[0], 'async') ? t.slice(1) : t;
    if (isName(rest[0], 'with')) {
      const names: string[] = [];
      let value: Token[] | null = null;
      for (const item of splitAt(rest.slice(1), ',')) {
        const asAt = item.findIndex((x) => isName(x, 'as'));
        if (asAt < 0) continue;
        const ns = targetNames(item.slice(asAt + 1));
        names.push(...ns);
        if (ns.length === 1) value = item.slice(0, asAt);
      }
      return { names, value: names.length === 1 ? value : null };
    }
    if (isName(rest[0], 'for')) {
      const inAt = rest.findIndex((x, k) => k > 0 && isName(x, 'in'));
      return { names: inAt > 0 ? targetNames(rest.slice(1, inAt)) : [], value: null };
    }
    if (isDefHeader(t) || isName(t[0], 'class')) {
      const n = isName(t[0], 'async') ? t[2] : t[1];
      return { names: isName(n) ? [n.text] : [], value: null };
    }
    return { names: [], value: null };
  }
  if (isName(t[0]) && isOp(t[1], ':')) {
    const eq = t.findIndex((x) => isOp(x, '='));
    return { names: [t[0].text], value: eq > 0 ? t.slice(eq + 1) : null };
  }
  const parts = splitAt(t, '=');
  if (parts.length < 2) return { names: [], value: null };
  const names = parts.slice(0, -1).flatMap(targetNames);
  const single = parts.length === 2 && parts[0].length === 1 && isName(parts[0][0]);
  return { names, value: single ? parts[1] : null };
}

/** The tokens inside the brackets opened at `open`, and the index of the closing one. */
function bracketed(t: readonly Token[], open: number): { inside: Token[]; close: number } {
  let depth = 0;
  for (let k = open; k < t.length; k++) {
    if (isOp(t[k], '(') || isOp(t[k], '[') || isOp(t[k], '{')) depth++;
    if (isOp(t[k], ')') || isOp(t[k], ']') || isOp(t[k], '}')) depth--;
    if (depth === 0) return { inside: t.slice(open + 1, k), close: k };
  }
  return { inside: t.slice(open + 1), close: t.length };
}

function parseArgs(inside: readonly Token[]): Arg[] {
  return splitAt(inside, ',')
    .filter((p) => p.length > 0)
    .map((p): Arg => {
      if (isOp(p[0], '**')) return { kind: 'starstar', name: '' };
      if (isOp(p[0], '*')) return { kind: 'star', name: '' };
      if (isName(p[0]) && isOp(p[1], '=')) return { kind: 'keyword', name: p[0].text };
      return { kind: 'positional', name: '' };
    });
}

/** The call a statement's tokens are in full (`[await] f(...)`), as `{callee chain}`, or null. */
function wholeCall(t: readonly Token[]): string[] | null {
  let k = isName(t[0], 'await') ? 1 : 0;
  const { parts, end } = dottedName(t, k);
  if (parts.length === 0 || !isOp(t[end], '(')) return null;
  return bracketed(t, end).close === t.length - 1 ? parts : null;
}

/** Resolves a callee chain to the signature it calls, and the class it makes an object of. */
function resolveChain(chain: readonly string[], s: Scope, index: SdkIndex): { sig: Signature | null; makes: string | null } {
  const none = { sig: null, makes: null };
  const root = chain[0];
  if (s.modules.has(root)) return chain.length >= 2 ? resolveCallable(index, chain[chain.length - 1]) : none;
  if (s.sdkNames.has(root)) {
    const name = s.sdkNames.get(root)!;
    if (chain.length === 1) return resolveCallable(index, name);
    if (chain.length === 2) {
      const cls = index.classes.get(resolveName(index, name));
      if (!cls || cls.length !== 1) return none;
      const methods = cls[0].methods.get(chain[1]);
      return { sig: signatureOf(`${cls[0].name}.${chain[1]}()`, methods, 'class'), makes: null };
    }
    return none;
  }
  const cls = s.objects.get(root);
  if (cls !== undefined && chain.length === 2) {
    const def = index.classes.get(cls)?.[0];
    return { sig: def ? signatureOf(`${cls}.${chain[1]}()`, def.methods.get(chain[1]), 'instance') : null, makes: null };
  }
  return none;
}

/** Every traced call in a file with what is wrong with it, its statements read in order. */
function examineFile(file: string, source: string, index: SdkIndex): Examined[] {
  const s: Scope = { sdkNames: new Map(), modules: new Set(), objects: new Map() };
  const out: Examined[] = [];
  const forget = (n: string) => {
    s.sdkNames.delete(n);
    s.modules.delete(n);
    s.objects.delete(n);
  };
  for (const ll of logicalLines(source)) {
    for (const st of statements(ll)) {
      const t = st.tokens;
      // The calls the statement makes.
      for (let k = 0; k + 1 < t.length; k++) {
        if (!isName(t[k]) || !isOp(t[k + 1], '(')) continue;
        if (isName(t[k - 1], 'def') || isName(t[k - 1], 'class')) continue;
        let start = k;
        while (isOp(t[start - 1], '.') && isName(t[start - 2])) start -= 2;
        if (isOp(t[start - 1], '.')) continue; // the callee hangs off something that is not a plain name
        const chain: string[] = [];
        for (let j = start; j <= k; j += 2) chain.push(t[j].text);
        const { sig } = resolveChain(chain, s, index);
        if (!sig) continue;
        const args = parseArgs(bracketed(t, k + 1).inside);
        out.push({ file, line: t[k].line + 1, call: `${chain.join('.')}(...)`, problems: compareCall(sig, args) });
      }
      // What the statement binds.
      const imp = parseImport(t);
      if (imp?.kind === 'import') {
        for (const m of imp.modules) {
          forget(m.boundAs);
          if (m.parts[0] === PACKAGE) s.modules.add(m.boundAs);
        }
        continue;
      }
      if (imp?.kind === 'from') {
        const fromSdk = imp.dots === 0 && imp.parts[0] === PACKAGE;
        for (const n of imp.names) {
          if (n.boundAs === '*') continue;
          forget(n.boundAs);
          if (fromSdk) s.sdkNames.set(n.boundAs, n.name);
        }
        continue;
      }
      const { names, value } = bindings(st);
      names.forEach(forget);
      // A def's parameters hide what the file bound under the same names outside it.
      if (st.header && isDefHeader(t)) parseParams(t).forEach((p) => forget(p.name));
      const chain = value ? wholeCall(value) : null;
      if (chain && names.length === 1) {
        const { makes } = resolveChain(chain, s, index);
        if (makes) s.objects.set(names[0], makes);
      }
    }
  }
  return out;
}

const misfits = (examined: readonly Examined[]) => examined.filter((e) => e.problems.length > 0);
const gapKey = (g: Pick<Gap, 'file' | 'line' | 'call'>) => `${g.file}:${g.line}: ${g.call}`;
const describe1 = (e: Examined) => `${gapKey(e)}: ${e.problems.join('; ')}`;

/** The misfits the list does not name, and the list's entries that are no misfit now. */
function compareWithList(examined: readonly Examined[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const bad = misfits(examined);
  const listed = new Set(list.map(gapKey));
  const still = new Set(bad.map(gapKey));
  return {
    unlisted: bad.filter((e) => !listed.has(gapKey(e))).map(describe1),
    mended: list.map(gapKey).filter((k) => !still.has(k)),
  };
}

// --- The checks ---

describe('the comparison of a call with a signature', () => {
  const index = sdkIndex(
    'secure = register_agent',
    [
      [
        'class AIMClient:',
        '    def __init__(self, a, b=1, *, c): ...',
        '    def act(self, x, y=None): ...',
        '    @classmethod',
        '    def make(cls, name, **kw): ...',
        'def register_agent(name, *args, flag=False): ...',
      ].join('\n'),
    ]
  );
  const run = (src: string) => examineFile('x.py', `from aim_sdk import AIMClient, secure\n${src}\n`, index);

  it('reports a keyword the definition does not name', () => {
    const [e] = run('c = AIMClient(1, c=2, nope=3)');
    expect(e.problems).toEqual(['passes the keyword nope, which AIMClient(...) does not take']);
  });

  it('reports a required argument left out, and too many positional arguments', () => {
    expect(run('AIMClient(1)')[0].problems).toEqual(['leaves out c, which AIMClient(...) requires']);
    expect(run('AIMClient(1, 2, 3, c=1)')[0].problems).toEqual(['passes 3 positional arguments, AIMClient(...) takes 2']);
  });

  it('follows an object to its class, and a class method through its name', () => {
    const found = run('c = AIMClient(1, c=1)\nc.act(1, 2, 3)\nAIMClient.make("n", anything=1)\nAIMClient.make()');
    expect(found.map((e) => e.problems)).toEqual([
      [],
      ['passes 3 positional arguments, AIMClient.act() takes 2'],
      [],
      ['leaves out name, which AIMClient.make() requires'],
    ]);
  });

  it('leaves alone spreads, *args and **kwargs of the definition, and what it cannot resolve', () => {
    expect(run('AIMClient(*a)\nAIMClient(**k)\nsecure("n", 1, 2, 3, flag=True)\nother(1)\nx.AIMClient(1)').flatMap((e) => e.problems)).toEqual([]);
    expect(run('secure("n", flag=1, bad=2)')[0].problems).toEqual(['passes the keyword bad, which register_agent() does not take']);
  });

  it('tolerates a listed gap, and reports an unlisted one and a listed one that fits', () => {
    const found = run('AIMClient(1)');
    const gap = { file: 'x.py', line: 2, call: 'AIMClient(...)', reason: 'test' };
    expect(compareWithList(found, [gap])).toEqual({ unlisted: [], mended: [] });
    expect(compareWithList(found, []).unlisted).toHaveLength(1);
    expect(compareWithList([], [gap]).mended).toEqual(['x.py:2: AIMClient(...)']);
  });
});

describe('the Python files outside the SDK call the Python SDK as its signatures allow', () => {
  const files: string[] = [];
  const examined: Examined[] = [];

  beforeAll(() => {
    const index = diskIndex();
    files.push(...trackedPythonFiles());
    for (const file of files) examined.push(...examineFile(file, readFileSync(join(REPO_ROOT, file), 'utf8'), index));
  });

  it('reads the tracked Python files outside sdk/python', () => {
    expect(files.length).toBeGreaterThan(0);
    expect(files.filter((f) => f.startsWith('sdk/python/'))).toEqual([]);
  });

  it('examines at least one call', () => {
    expect(examined.length).toBeGreaterThan(0);
  });

  it('has no misfit beyond KNOWN_GAPS', () => {
    expect(compareWithList(examined, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only calls that still do not fit', () => {
    const { mended } = compareWithList(examined, KNOWN_GAPS);
    expect(mended, 'these calls fit now or are gone: remove them from KNOWN_GAPS').toEqual([]);
  });
});
