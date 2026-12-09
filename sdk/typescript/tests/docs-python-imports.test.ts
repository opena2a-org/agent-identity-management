import { describe, it, expect, beforeAll } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every name the documents' and examples' Python code imports from aim_sdk is
 * one the package binds.
 *
 * The README's quick start leads with the Python SDK, and none of the Python
 * in the documents is run: a snippet whose import the package does not bind
 * fails with an ImportError on its first line for whoever pastes it. This is
 * the Python counterpart of tests/docs-typescript-imports.test.ts.
 *
 * The test reads, without changing them, the fenced code blocks tagged python,
 * py, python3 or py3 of the root README.md and of every tracked Markdown file
 * under docs/ and examples/, and every tracked .py file under examples/. In
 * them it finds every import of the SDK, at any depth:
 *
 *   from aim_sdk import a, b as c        (also in parentheses over several lines)
 *   from aim_sdk.module import x
 *   import aim_sdk.module [as m]
 *
 * and resolves each one statically against the source of the aim_sdk package
 * under sdk/python. No Python interpreter and no server is started; the source
 * is read with a small tokenizer that knows strings, comments, brackets and
 * line continuations, so text in a docstring or a comment is never read as
 * code. Then:
 *
 *   P1  the module named exists: `aim_sdk.a.b` is aim_sdk/a/b/__init__.py or
 *       aim_sdk/a/b.py (names compared exactly, whatever the file system's
 *       case rule), and every package on the way is a package;
 *   P2  each imported name is bound at module level by that module's source:
 *       by an import (TYPE_CHECKING blocks included), a def, a class, an
 *       assignment (plain, annotated, augmented, tuple or walrus), a for or
 *       with target, or a string listed in `__all__`; or the module is a
 *       package and the name is one of its submodules, which Python imports on
 *       `from package import name`. A def or class body binds nothing at
 *       module level.
 *
 * A failure names the file, the line of the imported name in it, the module
 * and the name. KNOWN_GAPS lists the imports that did not resolve when this
 * test was added: a listed import may stay broken, an unlisted one fails, and
 * a listed one that no longer exists at that file and line fails, so the list
 * only shrinks.
 */

/** An import that did not resolve when this test was added. Remove the entry when its document is mended. */
interface Gap {
  file: string;
  line: number;
  module: string;
  /** The imported name; null for `import aim_sdk.module`. */
  name: string | null;
}

/**
 * The imports to mend, each with its file, line, module and name. When this
 * test was added, every SDK import in the files it reads resolved, so the list
 * is empty; the checker's own cases below exercise a listed entry.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const PYTHON_ROOT = join(REPO_ROOT, 'sdk', 'python');
const PACKAGE = 'aim_sdk';

const WALK_FILES = new Set(['README.md']);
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
  '__pycache__',
]);
const PYTHON_TAGS = new Set(['python', 'py', 'python3', 'py3']);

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
      if (tokens.length === 0) {
        // The indent of a line that opens with a string is measured on the line it opens on.
        lineStart = code.lastIndexOf('\n', start - 1) + 1;
      }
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

/** What an import statement imports, or null when the statement is not an import. */
function parseImport(tokens: readonly Token[]):
  | { kind: 'import'; modules: { parts: string[]; boundAs: string; line: number }[] }
  | { kind: 'from'; dots: number; parts: string[]; names: ImportedName[] }
  | null {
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

/** The names a statement at module level binds. */
function statementBindings(st: Statement): string[] {
  const t = st.tokens;
  const names: string[] = [];
  // Walrus anywhere binds in the enclosing scope.
  for (let k = 1; k < t.length; k++) if (isOp(t[k], ':=') && isName(t[k - 1])) names.push(t[k - 1].text);

  const imp = parseImport(t);
  if (imp?.kind === 'import') return [...names, ...imp.modules.map((m) => m.boundAs)];
  if (imp?.kind === 'from') return [...names, ...imp.names.filter((n) => n.name !== '*').map((n) => n.boundAs)];

  if (st.header) {
    if (isName(t[0], 'def') || isName(t[0], 'class')) return isName(t[1]) ? [t[1].text] : names;
    if (isName(t[0], 'async') && isName(t[1], 'def')) return isName(t[2]) ? [t[2].text] : names;
    const rest = isName(t[0], 'async') ? t.slice(1) : t;
    if (isName(rest[0], 'for')) {
      const inAt = rest.findIndex((x, k) => k > 0 && isName(x, 'in'));
      if (inAt > 0) names.push(...targetNames(rest.slice(1, inAt)));
    } else if (isName(rest[0], 'with')) {
      for (const item of splitAt(rest.slice(1), ',')) {
        const asAt = item.findIndex((x) => isName(x, 'as'));
        if (asAt >= 0) names.push(...targetNames(item.slice(asAt + 1)));
      }
    }
    return names;
  }

  // __all__ = [...], __all__ += [...], __all__.extend([...]), __all__.append('x')
  if (isName(t[0], '__all__')) {
    names.push(...t.filter((x) => x.kind === 'str').map((x) => x.text));
  }

  if (isName(t[0]) && t[1] && t[1].kind === 'op' && AUGMENTED.has(t[1].text)) {
    names.push(t[0].text);
    return names;
  }
  const parts = splitAt(t, '=');
  // An annotated name, with or without a value: `x: int` or `x: int = 1`.
  if (isName(t[0]) && isOp(t[1], ':')) {
    names.push(t[0].text);
    return names;
  }
  for (const target of parts.slice(0, -1)) names.push(...targetNames(target));
  return names;
}

/** The names Python source binds at module level. */
function moduleBindings(source: string): Set<string> {
  const bound = new Set<string>();
  /** Indents of the def and class headers whose bodies enclose the current line. */
  const scopes: number[] = [];
  for (const ll of logicalLines(source)) {
    while (scopes.length > 0 && ll.indent <= scopes[scopes.length - 1]) scopes.pop();
    let inBody = scopes.length > 0;
    for (const st of statements(ll)) {
      if (!inBody) for (const n of statementBindings(st)) bound.add(n);
      const t = st.tokens;
      if (st.header && (isName(t[0], 'def') || isName(t[0], 'class') || (isName(t[0], 'async') && isName(t[1], 'def')))) {
        if (!inBody || scopes[scopes.length - 1] !== ll.indent) scopes.push(ll.indent);
        inBody = true;
      }
    }
  }
  return bound;
}

// --- The documents' imports of the SDK ---

interface SdkImport {
  file: string;
  /** 1-based line of the imported name (or of the module, for `import aim_sdk.x`) in the file. */
  line: number;
  /** The module imported from, `aim_sdk` or `aim_sdk.x.y`. */
  module: string;
  /** The imported name, `*` for a star import, null for `import aim_sdk.x`. */
  name: string | null;
}

interface Broken extends SdkImport {
  reason: string;
}

/** Every SDK import in Python source; `firstLine` is the 1-based line its first line has in the file. */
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
        for (const n of imp.names) {
          found.push({ file, line: firstLine + n.line, module: imp.parts.join('.'), name: n.name });
        }
      }
    }
  }
  return found;
}

interface CodeBlock {
  /** 1-based line of the block's first code line in the Markdown file. */
  firstLine: number;
  code: string;
}

/** The fenced code blocks of `markdown` tagged as Python. */
function pythonBlocks(markdown: string): CodeBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: CodeBlock[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number } | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (open) {
      const close = line.match(/^(\s*)(`{3,}|~{3,})\s*$/);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        if (PYTHON_TAGS.has(open.tag)) {
          const indent = open.indent;
          const code = lines
            .slice(open.start + 1, i)
            .map((l) => (l.slice(0, indent).trim() === '' ? l.slice(indent) : l))
            .join('\n');
          blocks.push({ firstLine: open.start + 2, code });
        }
        open = null;
      }
      continue;
    }
    const fence = line.match(/^(\s*)(`{3,}|~{3,})\s*([^\s`{]*)/);
    if (fence) {
      open = { char: fence[2][0], length: fence[2].length, indent: fence[1].length, tag: fence[3].toLowerCase(), start: i };
    }
  }
  return blocks;
}

/** Every SDK import in a file: a Markdown file's Python blocks, or a whole .py file. */
function sdkImports(file: string, text: string): SdkImport[] {
  if (file.endsWith('.py')) return sdkImportsInCode(file, text, 1);
  return pythonBlocks(text).flatMap((b) => sdkImportsInCode(file, b.code, b.firstLine));
}

// --- The package, read from its source ---

interface ModuleSource {
  source: string;
  isPackage: boolean;
}

/** Reads the module at a dotted path (`['aim_sdk', 'crypto', 'pqc']`), or null when there is none. */
type ReadModule = (path: readonly string[]) => ModuleSource | null;

/** A reader of the modules under a directory on disk; names are compared exactly, whatever the file system. */
function diskReader(root: string): ReadModule {
  const listings = new Map<string, Set<string>>();
  const entries = (dir: string): Set<string> => {
    let listing = listings.get(dir);
    if (!listing) {
      listing = new Set(existsSync(dir) && statSync(dir).isDirectory() ? readdirSync(dir) : []);
      listings.set(dir, listing);
    }
    return listing;
  };
  return (path) => {
    const dir = join(root, ...path.slice(0, -1));
    const last = path[path.length - 1];
    if (!/^[\p{L}_][\p{L}\p{N}_]*$/u.test(last)) return null;
    const here = entries(dir);
    const pkg = join(dir, last);
    if (here.has(last) && statSync(pkg).isDirectory()) {
      if (entries(pkg).has('__init__.py')) return { source: readFileSync(join(pkg, '__init__.py'), 'utf8'), isPackage: true };
    }
    if (here.has(`${last}.py`)) return { source: readFileSync(join(dir, `${last}.py`), 'utf8'), isPackage: false };
    // A directory without __init__.py is a namespace package.
    if (here.has(last) && statSync(pkg).isDirectory()) return { source: '', isPackage: true };
    return null;
  };
}

/** Resolves imports against a package's source, caching what it reads. */
function resolver(read: ReadModule): (imp: SdkImport) => string | null {
  const modules = new Map<string, ModuleSource | null>();
  const bindings = new Map<string, Set<string>>();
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
  return (imp) => {
    const path = imp.module.split('.');
    const mod = find(path);
    if (!mod) return `there is no module ${imp.module} in sdk/python`;
    if (imp.name === null || imp.name === '*') return null;
    if (!bindings.has(imp.module)) bindings.set(imp.module, moduleBindings(mod.source));
    if (bindings.get(imp.module)!.has(imp.name)) return null;
    if (mod.isPackage && find([...path, imp.name])) return null;
    return `${imp.module} binds no name ${imp.name} and has no submodule of that name`;
  };
}

function checkFile(file: string, text: string, resolve: (imp: SdkImport) => string | null): Broken[] {
  const broken: Broken[] = [];
  for (const imp of sdkImports(file, text)) {
    const reason = resolve(imp);
    if (reason !== null) broken.push({ ...imp, reason });
  }
  return broken;
}

function gapKey(g: Gap | SdkImport): string {
  return `${g.file}:${g.line}: ${g.name ?? '(module)'} from ${g.module}`;
}

function describeBroken(b: Broken): string {
  return `${b.file}:${b.line} imports ${b.name ?? '(module)'} from ${b.module}: ${b.reason}`;
}

/** The broken imports the list does not name, and the list's entries that are no longer broken. */
function compareWithList(broken: readonly Broken[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(gapKey));
  const stillBroken = new Set(broken.map(gapKey));
  return {
    unlisted: broken.filter((b) => !listed.has(gapKey(b))).map(describeBroken),
    mended: list.map(gapKey).filter((key) => !stillBroken.has(key)),
  };
}

function trackedFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'README.md', 'docs', 'examples'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0)
    .filter(
      (p) =>
        (WALK_FILES.has(p) || WALK_DIRS.some((d) => p.startsWith(d))) &&
        (p.endsWith('.md') || (p.startsWith('examples/') && p.endsWith('.py')))
    )
    .filter((p) => !p.split('/').some((segment) => LEFT_OUT_SEGMENTS.has(segment)))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

describe('the Python import checker', () => {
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
        'if (walrus := 3): pass',
        "__all__ = ['OnlyInAll', \"\"\"AlsoInAll\"\"\"]",
        'value = \\',
        '    3',
        'TOP = 1',
      ].join('\n'),
    },
    'aim_sdk.client': { isPackage: false, source: 'class AIMClient: pass\ndef register_agent(): pass\n' },
    'aim_sdk.sub': { isPackage: true, source: 'from .inner import x\n' },
    'aim_sdk.sub.inner': { isPackage: false, source: 'x = 1\n' },
  };
  const resolve = resolver((path) => fakePackage[path.join('.')] ?? null);
  const md = (code: string, tag = 'python') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${code}\n\`\`\`\n`;

  it('reads the names a module binds and leaves out function and class bodies, docstrings and comments', () => {
    const bound = moduleBindings(fakePackage.aim_sdk.source);
    for (const name of ['TYPE_CHECKING', 'AIMClient', 'secure', '_os', 'json', 'helper', 'Thing', 'VERSION', 'first', 'second', 'rest', 'walrus', 'OnlyInAll', 'AlsoInAll', 'value', 'TOP']) {
      expect(bound, name).toContain(name);
    }
    for (const name of ['InDocstring', 'InComment', 'InFunction', 'InClass', 'register_agent']) {
      expect(bound, name).not.toContain(name);
    }
  });

  it('reports a name the module does not bind, with its file, line, module and name, across a parenthesised import', () => {
    const doc = md(['from aim_sdk import (', '    AIMClient,', '    NoSuchName as Renamed,', '    secure,', ')'].join('\n'));
    expect(sdkImports('made-up.md', doc).map((i) => `${i.line} ${i.name}`)).toEqual(['7 AIMClient', '8 NoSuchName', '9 secure']);
    expect(checkFile('made-up.md', doc, resolve).map(describeBroken)).toEqual([
      'made-up.md:8 imports NoSuchName from aim_sdk: aim_sdk binds no name NoSuchName and has no submodule of that name',
    ]);
  });

  it('resolves submodules and the names they bind, and reports a missing module', () => {
    const doc = md(
      [
        'import aim_sdk',
        'import aim_sdk.sub.inner as inner, aim_sdk.missing',
        'from aim_sdk import sub, client',
        'from aim_sdk.sub import x, inner, nothing',
        'from aim_sdk.client import AIMClient',
        'from aim_sdk.nowhere import y',
        'import aim_sdk.client.deeper',
      ].join('\n')
    );
    expect(checkFile('made-up.md', doc, resolve).map((b) => `${b.line} ${b.module} ${b.name}`)).toEqual([
      '7 aim_sdk.missing null',
      '9 aim_sdk.sub nothing',
      '11 aim_sdk.nowhere y',
      '12 aim_sdk.client.deeper null',
    ]);
  });

  it('reads whole .py files, imports nested in blocks, and statements after a semicolon or a colon', () => {
    const py = ['try:', '    from aim_sdk import NoSuchA', 'except ImportError: from aim_sdk import NoSuchB', 'import sys; import aim_sdk.nope'].join('\n');
    expect(checkFile('made-up.py', py, resolve).map((b) => `${b.line} ${b.name ?? b.module}`)).toEqual([
      '2 NoSuchA',
      '3 NoSuchB',
      '4 aim_sdk.nope',
    ]);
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
      '\n```typescript\nimport { NoSuch } from "aim_sdk";\n```\n';
    expect(sdkImports('made-up.md', doc)).toEqual([]);
  });

  it('tolerates a listed gap, and reports an unlisted one and a listed one that is mended', () => {
    const doc = md('from aim_sdk import NoSuchListed\nfrom aim_sdk import NoSuchUnlisted');
    const broken = checkFile('made-up.md', doc, resolve);
    const list: Gap[] = [
      { file: 'made-up.md', line: 6, module: 'aim_sdk', name: 'NoSuchListed' },
      { file: 'made-up.md', line: 9, module: 'aim_sdk', name: 'AIMClient' },
    ];
    expect(compareWithList(broken, list)).toEqual({
      unlisted: ['made-up.md:7 imports NoSuchUnlisted from aim_sdk: aim_sdk binds no name NoSuchUnlisted and has no submodule of that name'],
      mended: ['made-up.md:9: AIMClient from aim_sdk'],
    });
  });
});

describe("the documents' and examples' Python imports only names aim_sdk binds", () => {
  const imports: SdkImport[] = [];
  const broken: Broken[] = [];

  beforeAll(() => {
    const resolve = resolver(diskReader(PYTHON_ROOT));
    for (const file of trackedFiles()) {
      const text = readFileSync(join(REPO_ROOT, file), 'utf8');
      imports.push(...sdkImports(file, text));
      broken.push(...checkFile(file, text, resolve));
    }
  });

  it('reads the package source under sdk/python', () => {
    const top = diskReader(PYTHON_ROOT)([PACKAGE]);
    expect(top?.isPackage).toBe(true);
    expect(moduleBindings(top!.source)).toContain('secure');
  });

  it('finds SDK imports both in Markdown and in the .py files under examples/', () => {
    expect(imports.length).toBeGreaterThan(0);
    expect(imports.some((i) => i.file.endsWith('.md'))).toBe(true);
    expect(imports.some((i) => i.file.endsWith('.py'))).toBe(true);
  });

  it('has no unresolved import beyond KNOWN_GAPS', () => {
    expect(compareWithList(broken, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only imports that still do not resolve', () => {
    const { mended } = compareWithList(broken, KNOWN_GAPS);
    expect(mended, 'these imports resolve now or moved: remove or update them in KNOWN_GAPS').toEqual([]);
  });
});
