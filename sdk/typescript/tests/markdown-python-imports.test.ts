import { describe, it, expect, beforeAll } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every name the Python code of the repository's Markdown imports from aim_sdk
 * is one the Python SDK's source defines.
 *
 * The Python blocks of the Markdown are compiled by
 * tests/docs-python-syntax.test.ts (README.md and docs/),
 * tests/outer-markdown-python.test.ts (examples/, sdk/ and infrastructure/) and
 * tests/docs-root-python-blocks.test.ts (the other root pages, tests/ and
 * apps/), which proves their syntax only. tests/docs-python-imports.test.ts
 * resolves the imports of README.md, docs/ and examples/. This test resolves
 * the imports of the union of the three groups, so a reader who copies
 * `from aim_sdk import secure` from any page meets no ImportError.
 *
 * - Pages: the Markdown files (.md, .markdown, .mdx) at the repository's root
 *   and, at any depth, under docs/, examples/, sdk/, infrastructure/, tests/
 *   and apps/. Folders of dependencies, build output and tool state are left
 *   out by name (node_modules, .git, .venv, dist, build and the others in
 *   LEFT_OUT_DIRS, and any folder whose name starts with a dot); a symbolic
 *   link is not followed. The files are walked with fs: no process is started.
 * - Blocks: fenced code blocks (``` or ~~~) tagged python or py. When the
 *   opening fence stands indented (a block inside a list item), up to that
 *   many leading spaces are removed from each line, as the block renders.
 * - Imports: `from aim_sdk import a, b as c` (also parenthesised over several
 *   lines), `from aim_sdk.x.y import n` and `import aim_sdk.x.y [as m]`,
 *   found at any depth in a block with a small tokenizer that knows strings,
 *   comments, brackets and line continuations, so text in a string or a
 *   comment is never read as an import.
 * - Resolving, by reading sdk/python/aim_sdk as text: the module must be a
 *   file (x.py) or a package (x/__init__.py) there, every package on the way
 *   a package, names compared exactly. Each imported name must be bound at
 *   the module's top level: by a def, a class, an assignment, an import
 *   (TYPE_CHECKING blocks included), a for or with target, or a string listed
 *   in `__all__`; or be a submodule of the package; or come in through a
 *   `from .x import *` (or `from aim_sdk.x import *`) the module makes, which
 *   is followed (the target's `__all__` when it has one, else its public
 *   names). A name that is not found in a module that defines a module-level
 *   `__getattr__` cannot be decided by reading the text, and is reported as
 *   such.
 *
 * KNOWN_GAPS lists the imports that did not resolve when this test was added,
 * by Markdown file, module and name, with a short reason (for the reader; not
 * matched). An unlisted unresolved import fails, and so does a listed one
 * that now resolves or is gone, so the list only shrinks. No page and no SDK
 * file is changed here: a wrong import is listed, to be mended in its page.
 */

interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The module imported from: `aim_sdk` or `aim_sdk.x.y`. */
  module: string;
  /** The imported name; null for `import aim_sdk.x.y`. */
  name: string | null;
  /** Why it does not resolve. */
  reason: string;
}

/**
 * The imports to mend. When this test was added, all 273 SDK imports in the
 * Python blocks of the 108 pages it reads resolved (none needed the
 * module-level `__getattr__` of aim_sdk, aim_sdk.cli or aim_sdk.telemetry), so
 * the list is empty; the checker's own cases below exercise a listed entry.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PYTHON_ROOT = join(REPO_ROOT, 'sdk', 'python');
const PACKAGE = 'aim_sdk';
const WALK_DIRS = ['docs', 'examples', 'sdk', 'infrastructure', 'tests', 'apps'];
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

// --- Walking the pages ---

function markdownUnder(dir: string, rel: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir).sort()) {
    const full = join(dir, name);
    const r = `${rel}/${name}`;
    const st = lstatSync(full);
    if (st.isDirectory()) {
      if (name.startsWith('.') || LEFT_OUT_DIRS.has(name) || name.endsWith('.egg-info')) continue;
      out.push(...markdownUnder(full, r));
    } else if (st.isFile() && MARKDOWN.test(name)) {
      out.push(r);
    }
  }
  return out;
}

/** The Markdown pages this test reads, relative to the repository's root. */
function markdownPages(): string[] {
  const pages: string[] = [];
  for (const name of readdirSync(REPO_ROOT).sort()) {
    const st = lstatSync(join(REPO_ROOT, name));
    if (st.isFile() && MARKDOWN.test(name)) pages.push(name);
  }
  for (const dir of WALK_DIRS) {
    const full = join(REPO_ROOT, dir);
    if (existsSync(full) && lstatSync(full).isDirectory()) pages.push(...markdownUnder(full, dir));
  }
  return pages.sort();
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

interface ImportedName {
  /** The name as the module binds it; `*` for a star import. */
  name: string;
  /** The name this statement binds. */
  boundAs: string;
  line: number;
}

type ParsedImport =
  | { kind: 'import'; modules: { parts: string[]; boundAs: string; line: number }[] }
  | { kind: 'from'; dots: number; parts: string[]; names: ImportedName[] };

/** What an import statement imports, or null when the statement is not an import. */
function parseImport(tokens: readonly Token[]): ParsedImport | null {
  if (isName(tokens[0], 'import')) {
    const modules = splitAt(tokens.slice(1), ',').flatMap((part) => {
      const { parts, end } = dottedName(part, 0);
      if (parts.length === 0) return [];
      const alias = isName(part[end], 'as') && isName(part[end + 1]) ? part[end + 1].text : parts[0];
      return [{ parts, boundAs: alias, line: part[0].line }];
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
    const names = splitAt(rest, ',').flatMap((part): ImportedName[] => {
      if (isOp(part[0], '*')) return [{ name: '*', boundAs: '*', line: part[0].line }];
      if (!isName(part[0])) return [];
      const alias = isName(part[1], 'as') && isName(part[2]) ? part[2].text : part[0].text;
      return [{ name: part[0].text, boundAs: alias, line: part[0].line }];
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

const AUGMENTED = new Set(['+=', '-=', '*=', '/=', '//=', '%=', '**=', '>>=', '<<=', '&=', '|=', '^=', '@=']);

/** What a module's top level shows: the names it binds, its `__all__`, and the modules it star-imports. */
interface ModuleFacts {
  bound: Set<string>;
  /** The strings listed in `__all__`, or null when the module has none. */
  all: Set<string> | null;
  /** `from X import *` at top level: relative dots (0 for absolute) and the dotted name. */
  starImports: { dots: number; parts: string[] }[];
}

/** Adds what one top-level statement binds to `facts`. */
function addStatement(st: Statement, facts: ModuleFacts): void {
  const t = st.tokens;
  const bind = (n: string) => facts.bound.add(n);
  for (let k = 1; k < t.length; k++) if (isOp(t[k], ':=') && isName(t[k - 1])) bind(t[k - 1].text);

  const imp = parseImport(t);
  if (imp?.kind === 'import') {
    imp.modules.forEach((m) => bind(m.boundAs));
    return;
  }
  if (imp?.kind === 'from') {
    for (const n of imp.names) {
      if (n.name === '*') facts.starImports.push({ dots: imp.dots, parts: imp.parts });
      else bind(n.boundAs);
    }
    return;
  }

  if (st.header) {
    if (isName(t[0], 'def') || isName(t[0], 'class')) {
      if (isName(t[1])) bind(t[1].text);
      return;
    }
    if (isName(t[0], 'async') && isName(t[1], 'def')) {
      if (isName(t[2])) bind(t[2].text);
      return;
    }
    const rest = isName(t[0], 'async') ? t.slice(1) : t;
    if (isName(rest[0], 'for')) {
      const inAt = rest.findIndex((x, k) => k > 0 && isName(x, 'in'));
      if (inAt > 0) targetNames(rest.slice(1, inAt)).forEach(bind);
    } else if (isName(rest[0], 'with')) {
      for (const item of splitAt(rest.slice(1), ',')) {
        const asAt = item.findIndex((x) => isName(x, 'as'));
        if (asAt >= 0) targetNames(item.slice(asAt + 1)).forEach(bind);
      }
    }
    return;
  }

  // __all__ = [...], __all__ += [...], __all__.extend([...]), __all__.append('x')
  if (isName(t[0], '__all__')) {
    facts.all ??= new Set();
    for (const x of t) if (x.kind === 'str') facts.all.add(x.text);
  }

  if (isName(t[0]) && t[1] && t[1].kind === 'op' && AUGMENTED.has(t[1].text)) {
    bind(t[0].text);
    return;
  }
  if (isName(t[0]) && isOp(t[1], ':')) {
    bind(t[0].text);
    return;
  }
  for (const target of splitAt(t, '=').slice(0, -1)) targetNames(target).forEach(bind);
}

/** What Python source binds at its top level. A def or class body binds nothing there. */
function moduleFacts(source: string): ModuleFacts {
  const facts: ModuleFacts = { bound: new Set(), all: null, starImports: [] };
  /** Indents of the def and class headers whose bodies enclose the current line. */
  const scopes: number[] = [];
  for (const ll of logicalLines(source)) {
    while (scopes.length > 0 && ll.indent <= scopes[scopes.length - 1]) scopes.pop();
    let inBody = scopes.length > 0;
    for (const st of statements(ll)) {
      if (!inBody) addStatement(st, facts);
      const t = st.tokens;
      if (st.header && (isName(t[0], 'def') || isName(t[0], 'class') || (isName(t[0], 'async') && isName(t[1], 'def')))) {
        if (!inBody || scopes[scopes.length - 1] !== ll.indent) scopes.push(ll.indent);
        inBody = true;
      }
    }
  }
  if (facts.all) for (const n of facts.all) facts.bound.add(n);
  return facts;
}

// --- The pages' imports of the SDK ---

interface SdkImport {
  file: string;
  /** 1-based line of the imported name (or of the module, for `import aim_sdk.x`) in the file; for the report only. */
  line: number;
  /** The module imported from, `aim_sdk` or `aim_sdk.x.y`. */
  module: string;
  /** The imported name, `*` for a star import, null for `import aim_sdk.x`. */
  name: string | null;
}

interface Broken extends SdkImport {
  reason: string;
}

/** Every SDK import in Python code; `firstLine` is the 1-based line its first line has in the file. */
function sdkImportsInCode(file: string, code: string, firstLine: number): SdkImport[] {
  const found: SdkImport[] = [];
  for (const ll of logicalLines(code)) {
    for (const st of statements(ll)) {
      const imp = parseImport(st.tokens);
      if (imp?.kind === 'import') {
        for (const m of imp.modules) {
          if (m.parts[0] === PACKAGE) found.push({ file, line: firstLine + m.line, module: m.parts.join('.'), name: null });
        }
      } else if (imp?.kind === 'from' && imp.dots === 0 && imp.parts[0] === PACKAGE) {
        for (const n of imp.names) found.push({ file, line: firstLine + n.line, module: imp.parts.join('.'), name: n.name });
      }
    }
  }
  return found;
}

/** Every SDK import in the Python blocks of a Markdown page. */
function sdkImports(file: string, markdown: string): SdkImport[] {
  return pythonBlocks(markdown).flatMap((b) => sdkImportsInCode(file, b.code, b.firstLine));
}

// --- The package, read from its source ---

interface ModuleSource {
  source: string;
  isPackage: boolean;
}

/** Reads the module at a dotted path (`['aim_sdk', 'crypto']`), or null when there is none. */
type ReadModule = (path: readonly string[]) => ModuleSource | null;

/** A reader of the modules under a directory on disk; names are compared exactly, whatever the file system. */
function diskReader(root: string): ReadModule {
  const listings = new Map<string, Set<string>>();
  const entries = (dir: string): Set<string> => {
    let listing = listings.get(dir);
    if (!listing) {
      listing = new Set(existsSync(dir) && lstatSync(dir).isDirectory() ? readdirSync(dir) : []);
      listings.set(dir, listing);
    }
    return listing;
  };
  return (path) => {
    const last = path[path.length - 1];
    if (!/^[\p{L}_][\p{L}\p{N}_]*$/u.test(last)) return null;
    const dir = join(root, ...path.slice(0, -1));
    const here = entries(dir);
    const pkg = join(dir, last);
    const isDir = here.has(last) && lstatSync(pkg).isDirectory();
    if (isDir && entries(pkg).has('__init__.py')) {
      return { source: readFileSync(join(pkg, '__init__.py'), 'utf8'), isPackage: true };
    }
    if (here.has(`${last}.py`)) return { source: readFileSync(join(dir, `${last}.py`), 'utf8'), isPackage: false };
    // A folder without __init__.py is a namespace package.
    if (isDir) return { source: '', isPackage: true };
    return null;
  };
}

/** Resolves imports against a package's source, caching what it reads. Returns null when an import resolves, else why not. */
function resolver(read: ReadModule): (imp: SdkImport) => string | null {
  const modules = new Map<string, ModuleSource | null>();
  const facts = new Map<string, ModuleFacts>();
  const find = (path: readonly string[]): ModuleSource | null => {
    const key = path.join('.');
    if (!modules.has(key)) {
      let mod: ModuleSource | null = null;
      const parent = path.length > 1 ? find(path.slice(0, -1)) : null;
      if (path.length === 1 || parent?.isPackage) mod = read(path);
      modules.set(key, mod);
    }
    return modules.get(key)!;
  };
  const factsOf = (path: readonly string[], mod: ModuleSource): ModuleFacts => {
    const key = path.join('.');
    if (!facts.has(key)) facts.set(key, moduleFacts(mod.source));
    return facts.get(key)!;
  };
  /** The module a star import names, as a dotted path, or null when it is outside the package. */
  const starTarget = (path: readonly string[], isPackage: boolean, dots: number, parts: string[]): string[] | null => {
    if (dots === 0) return parts[0] === PACKAGE ? parts : null;
    const base = isPackage ? [...path] : path.slice(0, -1);
    const up = base.slice(0, base.length - (dots - 1));
    if (up.length === 0) return null;
    return [...up, ...parts];
  };
  /** Whether a module's top level binds `name`, following its star imports. */
  const binds = (path: readonly string[], name: string, seen: Set<string>): boolean => {
    const key = path.join('.');
    if (seen.has(key)) return false;
    seen.add(key);
    const mod = find(path);
    if (!mod) return false;
    const f = factsOf(path, mod);
    if (f.bound.has(name)) return true;
    for (const star of f.starImports) {
      const target = starTarget(path, mod.isPackage, star.dots, star.parts);
      if (!target) continue;
      const targetMod = find(target);
      if (!targetMod) continue;
      const tf = factsOf(target, targetMod);
      if (tf.all ? !tf.all.has(name) : name.startsWith('_')) continue;
      if (binds(target, name, seen) || (targetMod.isPackage && find([...target, name]))) return true;
    }
    return false;
  };
  return (imp) => {
    const path = imp.module.split('.');
    const mod = find(path);
    if (!mod) return `there is no module ${imp.module} in sdk/python`;
    if (imp.name === null || imp.name === '*') return null;
    if (binds(path, imp.name, new Set())) return null;
    if (mod.isPackage && find([...path, imp.name])) return null;
    if (factsOf(path, mod).bound.has('__getattr__')) {
      return `${imp.module} does not bind ${imp.name}, and its module-level __getattr__ cannot be decided by reading the text`;
    }
    return `${imp.module} binds no name ${imp.name} and has no submodule of that name`;
  };
}

function checkPage(file: string, text: string, resolve: (imp: SdkImport) => string | null): Broken[] {
  const broken: Broken[] = [];
  for (const imp of sdkImports(file, text)) {
    const reason = resolve(imp);
    if (reason !== null) broken.push({ ...imp, reason });
  }
  return broken;
}

function gapKey(g: Pick<Gap, 'file' | 'module' | 'name'>): string {
  return g.name === null ? `${g.file}: import ${g.module}` : `${g.file}: from ${g.module} import ${g.name}`;
}

function describeBroken(b: Broken): string {
  return `${b.file}:${b.line}: ${gapKey(b).slice(b.file.length + 2)}: ${b.reason}`;
}

/** The unresolved imports the list does not name, and the list's entries that resolve now or are gone. */
function compareWithList(broken: readonly Broken[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(gapKey));
  const stillBroken = new Set(broken.map(gapKey));
  return {
    unlisted: broken.filter((b) => !listed.has(gapKey(b))).map(describeBroken),
    mended: list.map(gapKey).filter((key) => !stillBroken.has(key)),
  };
}

describe('the Markdown Python import checker', () => {
  const fakePackage: Record<string, ModuleSource> = {
    aim_sdk: {
      isPackage: true,
      source: [
        '"""',
        'from aim_sdk import InDocstring',
        '"""',
        '# from .client import InComment',
        'from typing import TYPE_CHECKING',
        'if TYPE_CHECKING:',
        '    from .client import (',
        '        AIMClient,',
        '        register_agent as secure,',
        '    )',
        'import os as _os, json',
        'def helper():',
        '    InFunction = 1',
        '    return InFunction',
        'class Thing:',
        '    InClass = 2',
        'try:',
        '    VERSION: str = "1"',
        'except Exception:',
        '    first, (second, *rest) = 1, (2, 3)',
        "__all__ = ['OnlyInAll']",
        'from .starred import *',
        'TOP = 1',
      ].join('\n'),
    },
    'aim_sdk.client': { isPackage: false, source: 'class AIMClient: pass\ndef register_agent(): pass\n' },
    'aim_sdk.starred': { isPackage: false, source: 'Public = 1\n_private = 2\nfrom aim_sdk.deeper import *\n' },
    'aim_sdk.deeper': { isPackage: false, source: "__all__ = ['Listed']\nListed = 1\nUnlisted = 2\n" },
    'aim_sdk.lazy': { isPackage: false, source: 'def __getattr__(name):\n    return name\n' },
    'aim_sdk.sub': { isPackage: true, source: '' },
    'aim_sdk.sub.inner': { isPackage: false, source: 'x = 1\n' },
  };
  const resolve = resolver((path) => fakePackage[path.join('.')] ?? null);
  const md = (code: string, tag = 'python') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${code}\n\`\`\`\n`;
  const unresolved = (doc: string) => checkPage('made-up.md', doc, resolve).map((b) => `${b.line} ${gapKey(b).slice(12)}`);

  it('reads the names a module binds and leaves out function and class bodies, docstrings and comments', () => {
    const { bound, all, starImports } = moduleFacts(fakePackage.aim_sdk.source);
    for (const name of ['TYPE_CHECKING', 'AIMClient', 'secure', '_os', 'json', 'helper', 'Thing', 'VERSION', 'first', 'second', 'rest', 'OnlyInAll', 'TOP']) {
      expect(bound, name).toContain(name);
    }
    for (const name of ['InDocstring', 'InComment', 'InFunction', 'InClass', 'register_agent']) {
      expect(bound, name).not.toContain(name);
    }
    expect([...(all ?? [])]).toEqual(['OnlyInAll']);
    expect(starImports).toEqual([{ dots: 1, parts: ['starred'] }]);
  });

  it('reads the parenthesised, many-line form and aliases, and reports the name that does not resolve', () => {
    const doc = md(['from aim_sdk import (', '    AIMClient,', '    NoSuchName as Renamed,', '    secure,', ')'].join('\n'));
    expect(sdkImports('made-up.md', doc).map((i) => `${i.line} ${i.name}`)).toEqual(['7 AIMClient', '8 NoSuchName', '9 secure']);
    expect(checkPage('made-up.md', doc, resolve).map(describeBroken)).toEqual([
      'made-up.md:8: from aim_sdk import NoSuchName: aim_sdk binds no name NoSuchName and has no submodule of that name',
    ]);
  });

  it('resolves submodules, follows star imports and their __all__, and reports a missing module', () => {
    const doc = md(
      [
        'import aim_sdk',
        'import aim_sdk.sub.inner as inner, aim_sdk.missing',
        'from aim_sdk import sub, client, Public, Listed, _private, Unlisted',
        'from aim_sdk.sub import inner, nothing',
        'from aim_sdk.nowhere import y',
        'import aim_sdk.client.deeper',
      ].join('\n')
    );
    expect(unresolved(doc)).toEqual([
      '7 import aim_sdk.missing',
      '8 from aim_sdk import _private',
      '8 from aim_sdk import Unlisted',
      '9 from aim_sdk.sub import nothing',
      '10 from aim_sdk.nowhere import y',
      '11 import aim_sdk.client.deeper',
    ]);
  });

  it('says a name behind a module-level __getattr__ cannot be decided', () => {
    expect(checkPage('made-up.md', md('from aim_sdk.lazy import Anything'), resolve).map((b) => b.reason)).toEqual([
      'aim_sdk.lazy does not bind Anything, and its module-level __getattr__ cannot be decided by reading the text',
    ]);
  });

  it('reads py blocks and indented fences, and imports nested in blocks or after a semicolon or a colon', () => {
    const doc =
      md(['try:', '    from aim_sdk import NoSuchA', 'except ImportError: from aim_sdk import NoSuchB'].join('\n'), 'py') +
      '\n1. A step:\n\n   ```python\n   import sys; import aim_sdk.nope\n   ```\n';
    expect(unresolved(doc)).toEqual(['7 from aim_sdk import NoSuchA', '8 from aim_sdk import NoSuchB', '14 import aim_sdk.nope']);
  });

  it('ignores other packages, relative imports, strings, comments and blocks in other languages', () => {
    const doc =
      md(
        [
          'from aim_sdk_extra import NoSuch',
          'from other import aim_sdk',
          'from .aim_sdk import NoSuch',
          '# from aim_sdk import NoSuch',
          'text = "from aim_sdk import NoSuch"',
          'raise ValueError() from aim_sdk',
        ].join('\n')
      ) +
      '\n```bash\npython -c "from aim_sdk import NoSuch"\n```\n' +
      '\n```\nfrom aim_sdk import NoSuch\n```\n';
    expect(sdkImports('made-up.md', doc)).toEqual([]);
  });

  it('tolerates a listed gap, and reports an unlisted one and a listed one that resolves', () => {
    const broken = checkPage('made-up.md', md('from aim_sdk import NoSuchListed\nfrom aim_sdk import NoSuchUnlisted'), resolve);
    const list: Gap[] = [
      { file: 'made-up.md', module: 'aim_sdk', name: 'NoSuchListed', reason: 'made up' },
      { file: 'made-up.md', module: 'aim_sdk', name: 'AIMClient', reason: 'made up' },
    ];
    expect(compareWithList(broken, list)).toEqual({
      unlisted: ['made-up.md:7: from aim_sdk import NoSuchUnlisted: aim_sdk binds no name NoSuchUnlisted and has no submodule of that name'],
      mended: ['made-up.md: from aim_sdk import AIMClient'],
    });
  });
});

describe("the Markdown's Python imports only names aim_sdk defines", () => {
  const pages: string[] = [];
  const imports: SdkImport[] = [];
  const broken: Broken[] = [];

  beforeAll(() => {
    const resolve = resolver(diskReader(PYTHON_ROOT));
    pages.push(...markdownPages());
    for (const file of pages) {
      const text = readFileSync(join(REPO_ROOT, file), 'utf8');
      imports.push(...sdkImports(file, text));
      broken.push(...checkPage(file, text, resolve));
    }
  });

  it('reads the Markdown of the root and of every folder of the three groups, and none from a dependency folder', () => {
    expect(pages).toContain('README.md');
    expect(pages).toContain('CONTRIBUTING.md');
    for (const dir of WALK_DIRS) expect(pages.some((p) => p.startsWith(`${dir}/`)), dir).toBe(true);
    expect(pages.filter((p) => p.split('/').some((d) => d === 'node_modules' || d === '.venv' || d === '.git'))).toEqual([]);
  });

  it("finds the README's `from aim_sdk import secure`, and it resolves", () => {
    const secure = imports.filter((i) => i.file === 'README.md' && i.module === PACKAGE && i.name === 'secure');
    expect(secure.length).toBeGreaterThan(0);
    expect(broken.filter((b) => b.file === 'README.md' && b.module === PACKAGE && b.name === 'secure')).toEqual([]);
  });

  it('has no unresolved import beyond KNOWN_GAPS', () => {
    expect(compareWithList(broken, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only imports that still do not resolve', () => {
    const { mended } = compareWithList(broken, KNOWN_GAPS);
    expect(mended, 'these imports resolve now or are gone: remove them from KNOWN_GAPS').toEqual([]);
  });
});
