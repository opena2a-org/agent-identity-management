import { describe, it, expect, beforeAll } from 'vitest';
import { spawnSync } from 'child_process';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * The Python files of the repository outside the Python SDK compile, and
 * import from aim_sdk only modules and names the SDK's source defines.
 *
 * tests/docs-python-syntax.test.ts and its siblings compile the Python blocks
 * of the Markdown, and tests/markdown-python-imports.test.ts resolves the
 * names those blocks import from aim_sdk. The .py files a reader runs, under
 * examples/, docs/, scripts/, tests/, infrastructure/ and apps/, are held by
 * neither, and the pytest step of the check runs only inside sdk/python: an
 * example that imports a name the SDK has since renamed fails first on a
 * user's machine. This test holds them. It reads, and never changes, those
 * files and the SDK.
 *
 * - Files: every .py file git tracks (`git ls-files`, so .venv,
 *   node_modules and other untracked folders never enter) outside
 *   sdk/python.
 * - Compiling: one python3 process (the first on PATH; the check puts
 *   .venv/bin there) reads every file and parses it in memory with
 *   ast.parse, as compile() does before it makes code. Nothing is imported or
 *   run, and python3 is started with -I (no user site, no environment
 *   variables, no current folder on sys.path) and -B (no .pyc written), so no
 *   file is written into the tree or the home directory.
 * - Imports: the same process walks each file's syntax tree, at any depth
 *   (inside functions, try blocks and `if __name__ == "__main__":` too), for
 *   `from aim_sdk[.x.y] import a, b as c` and `import aim_sdk[.x.y] [as m]`.
 *   A relative import, or one of a package whose name only starts with
 *   aim_sdk, is not the SDK's.
 * - Resolving, by the rule of tests/markdown-python-imports.test.ts, whose
 *   code is copied below because that test exports nothing: reading
 *   sdk/python/aim_sdk as text, the module must be a file (x.py) or a package
 *   (x/__init__.py) there, every package on the way a package, names
 *   compared exactly. Each imported name must be bound at the module's top
 *   level: by a def, a class, an assignment, an import (TYPE_CHECKING blocks
 *   included), a for or with target, or a string listed in `__all__`; or be a
 *   submodule of the package; or come in through a `from .x import *` (or
 *   `from aim_sdk.x import *`) the module makes, which is followed. A name not
 *   found in a module that defines a module-level `__getattr__` cannot be
 *   decided by reading the text, and is reported as such. Method calls on SDK
 *   objects are not checked here.
 *
 * KNOWN_GAPS lists the files that failed a check when this test was added,
 * each with what fails and a short reason (for the reader; not matched). An
 * unlisted failure fails the test, and so does a listed entry that no longer
 * fails or whose file is gone, so the list only shrinks. No file is mended
 * here: a file that does not compile or imports a missing name is listed, to
 * be mended in its own change.
 */

interface Gap {
  /** The .py file, relative to the repository's root. */
  file: string;
  /**
   * What fails: `compile` when the file does not parse, else the import that
   * does not resolve, written `from aim_sdk.x import Name` or `import aim_sdk.x`.
   */
  fails: string;
  /** Why it fails. */
  reason: string;
}

/**
 * The failures to mend. When this test was added, all 38 .py files git tracks
 * outside sdk/python compiled, and all 35 names that 14 of them import from
 * aim_sdk resolved (none needed the module-level `__getattr__` of aim_sdk,
 * aim_sdk.cli or aim_sdk.telemetry), so the list is empty; the checker's own
 * cases below exercise a listed entry.
 */
const KNOWN_GAPS: readonly Gap[] = [];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PYTHON_ROOT = join(REPO_ROOT, 'sdk', 'python');
const PACKAGE = 'aim_sdk';
/** A file the tree holds, so the list of files is never empty. */
const KNOWN_FILE = 'scripts/test_a2a_e2e.py';

// --- The files ---

/** The .py files git tracks outside sdk/python, relative to the repository's root. */
function pythonFiles(): string[] {
  const result = spawnSync('git', ['ls-files', '-z', '--', '*.py'], { cwd: REPO_ROOT, encoding: 'utf8' });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`git ls-files exited ${result.status}: ${result.stderr}`);
  return result.stdout
    .split('\0')
    .filter((f) => f !== '' && !f.startsWith('sdk/python/'))
    .sort();
}

// --- Compiling and reading imports, in one python3 process ---

/**
 * Reads a JSON list of `{file, source}` from stdin; `source` null means read
 * the file (as bytes, so a coding declaration holds) from the current folder.
 * Writes a JSON list of `{file, error, imports}`: error is null when the file
 * parses, and imports are the SDK imports of its syntax tree.
 */
const DRIVER = String.raw`
import ast, json, sys

PACKAGE = "aim_sdk"

def is_sdk(module):
    return module == PACKAGE or module.startswith(PACKAGE + ".")

def check(entry):
    file, source = entry["file"], entry["source"]
    try:
        if source is None:
            with open(file, "rb") as f:
                source = f.read()
        tree = ast.parse(source, filename=file)
    except SyntaxError as e:
        return {"file": file, "error": "%s: %s (line %s)" % (type(e).__name__, e.msg, e.lineno), "imports": []}
    except (ValueError, OSError) as e:
        return {"file": file, "error": "%s: %s" % (type(e).__name__, e), "imports": []}
    imports = []
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                if is_sdk(alias.name):
                    imports.append({"line": node.lineno, "module": alias.name, "name": None})
        elif isinstance(node, ast.ImportFrom):
            if node.level == 0 and node.module and is_sdk(node.module):
                for alias in node.names:
                    imports.append({"line": node.lineno, "module": node.module, "name": alias.name})
    imports.sort(key=lambda i: (i["line"], i["module"], i["name"] or ""))
    return {"file": file, "error": None, "imports": imports}

json.dump([check(e) for e in json.load(sys.stdin)], sys.stdout)
`;

interface SdkImport {
  /** 1-based line of the import statement; for the report only. */
  line: number;
  /** The module imported from, `aim_sdk` or `aim_sdk.x.y`. */
  module: string;
  /** The imported name, `*` for a star import, null for `import aim_sdk.x`. */
  name: string | null;
}

interface FileResult {
  file: string;
  /** Why the file does not parse, or null when it does. */
  error: string | null;
  imports: SdkImport[];
}

/** Parses the files in one python3 process; a null source reads the file from the repository's root. */
function parseAll(entries: readonly { file: string; source: string | null }[]): FileResult[] {
  const result = spawnSync('python3', ['-I', '-B', '-c', DRIVER], {
    cwd: REPO_ROOT,
    input: JSON.stringify(entries),
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`python3 exited ${result.status}: ${result.stderr}`);
  return JSON.parse(result.stdout) as FileResult[];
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

// --- Checking the files ---

interface Failure {
  file: string;
  /** As Gap.fails. */
  fails: string;
  /** Where and why, for the report. */
  detail: string;
}

function importText(imp: SdkImport): string {
  return imp.name === null ? `import ${imp.module}` : `from ${imp.module} import ${imp.name}`;
}

/** What fails in the parsed files: one entry for a file that does not compile, one for each import that does not resolve. */
function failures(results: readonly FileResult[], resolve: (imp: SdkImport) => string | null): Failure[] {
  const out: Failure[] = [];
  for (const r of results) {
    if (r.error !== null) {
      out.push({ file: r.file, fails: 'compile', detail: `${r.file}: does not compile: ${r.error}` });
      continue;
    }
    for (const imp of r.imports) {
      const reason = resolve(imp);
      if (reason !== null) out.push({ file: r.file, fails: importText(imp), detail: `${r.file}:${imp.line}: ${importText(imp)}: ${reason}` });
    }
  }
  return out;
}

const gapKey = (g: Pick<Gap, 'file' | 'fails'>) => `${g.file}: ${g.fails}`;

/** The failures the list does not name, and the list's entries that no longer fail or whose file is gone. */
function compareWithList(found: readonly Failure[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(gapKey));
  const stillFailing = new Set(found.map(gapKey));
  return {
    unlisted: found.filter((f) => !listed.has(gapKey(f))).map((f) => f.detail),
    mended: list.map(gapKey).filter((key) => !stillFailing.has(key)),
  };
}

describe('the Python file checker', () => {
  const fakePackage: Record<string, ModuleSource> = {
    aim_sdk: {
      isPackage: true,
      source: [
        'from typing import TYPE_CHECKING',
        'if TYPE_CHECKING:',
        '    from .client import AIMClient',
        'def secure(): pass',
        'from .starred import *',
      ].join('\n'),
    },
    'aim_sdk.client': { isPackage: false, source: 'class AIMClient: pass\n' },
    'aim_sdk.starred': { isPackage: false, source: 'Public = 1\n_private = 2\n' },
    'aim_sdk.lazy': { isPackage: false, source: 'def __getattr__(name):\n    return name\n' },
    'aim_sdk.sub': { isPackage: true, source: '' },
    'aim_sdk.sub.inner': { isPackage: false, source: 'x = 1\n' },
  };
  const resolve = resolver((path) => fakePackage[path.join('.')] ?? null);
  const sources: Record<string, string> = {
    'good.py': [
      'import os, aim_sdk',
      'from aim_sdk import (',
      '    AIMClient,',
      '    secure as s,',
      ')',
      'def main():',
      '    try:',
      '        from aim_sdk.sub import inner',
      '        import aim_sdk.sub.inner as i',
      '    except ImportError:',
      '        pass',
      'if __name__ == "__main__":',
      '    from aim_sdk import Public',
      '    main()',
    ].join('\n'),
    'broken-syntax.py': 'def f(:\n    pass\n',
    'bad-imports.py': [
      'from aim_sdk import NoSuchName, _private',
      'def f():',
      '    from aim_sdk.client import Missing',
      '    import aim_sdk.nowhere',
      'from aim_sdk.lazy import Anything',
      'from aim_sdk import *',
    ].join('\n'),
    'not-the-sdk.py': [
      'from aim_sdk_extra import NoSuch',
      'from other import aim_sdk',
      'from .aim_sdk import NoSuch',
      '# from aim_sdk import NoSuch',
      'text = "from aim_sdk import NoSuch"',
      'import aim_sdk_other.x',
    ].join('\n'),
  };
  let results: FileResult[] = [];

  beforeAll(() => {
    results = parseAll(Object.entries(sources).map(([file, source]) => ({ file, source })));
  });

  const resultOf = (file: string) => results.find((r) => r.file === file)!;

  it('reads SDK imports at any depth, in parentheses and with aliases, and they resolve', () => {
    expect(resultOf('good.py').error).toBeNull();
    expect(resultOf('good.py').imports.map((i) => `${i.line} ${importText(i)}`)).toEqual([
      '1 import aim_sdk',
      '2 from aim_sdk import AIMClient',
      '2 from aim_sdk import secure',
      '8 from aim_sdk.sub import inner',
      '9 import aim_sdk.sub.inner',
      '13 from aim_sdk import Public',
    ]);
    expect(failures([resultOf('good.py')], resolve)).toEqual([]);
  });

  it('reports a file that does not compile', () => {
    expect(failures([resultOf('broken-syntax.py')], resolve)).toEqual([
      expect.objectContaining({ file: 'broken-syntax.py', fails: 'compile', detail: expect.stringMatching(/^broken-syntax\.py: does not compile: SyntaxError: .*\(line 1\)$/) }),
    ]);
  });

  it('reports names and modules the SDK does not have, and a name behind __getattr__ as undecidable', () => {
    expect(failures([resultOf('bad-imports.py')], resolve).map((f) => f.detail)).toEqual([
      'bad-imports.py:1: from aim_sdk import NoSuchName: aim_sdk binds no name NoSuchName and has no submodule of that name',
      'bad-imports.py:1: from aim_sdk import _private: aim_sdk binds no name _private and has no submodule of that name',
      'bad-imports.py:3: from aim_sdk.client import Missing: aim_sdk.client binds no name Missing and has no submodule of that name',
      'bad-imports.py:4: import aim_sdk.nowhere: there is no module aim_sdk.nowhere in sdk/python',
      'bad-imports.py:5: from aim_sdk.lazy import Anything: aim_sdk.lazy does not bind Anything, and its module-level __getattr__ cannot be decided by reading the text',
    ]);
  });

  it('ignores other packages, relative imports, strings and comments', () => {
    expect(resultOf('not-the-sdk.py')).toEqual({ file: 'not-the-sdk.py', error: null, imports: [] });
  });

  it('tolerates a listed gap, and reports an unlisted one, a listed one that passes and one whose file is gone', () => {
    const found = failures([resultOf('broken-syntax.py'), resultOf('bad-imports.py')], resolve);
    const list: Gap[] = [
      { file: 'broken-syntax.py', fails: 'compile', reason: 'made up' },
      { file: 'bad-imports.py', fails: 'from aim_sdk import NoSuchName', reason: 'made up' },
      { file: 'bad-imports.py', fails: 'from aim_sdk import _private', reason: 'made up' },
      { file: 'bad-imports.py', fails: 'from aim_sdk.client import Missing', reason: 'made up' },
      { file: 'bad-imports.py', fails: 'import aim_sdk.nowhere', reason: 'made up' },
      { file: 'good.py', fails: 'from aim_sdk import AIMClient', reason: 'made up' },
      { file: 'gone.py', fails: 'compile', reason: 'made up' },
    ];
    expect(compareWithList(found, list)).toEqual({
      unlisted: [
        'bad-imports.py:5: from aim_sdk.lazy import Anything: aim_sdk.lazy does not bind Anything, and its module-level __getattr__ cannot be decided by reading the text',
      ],
      mended: ['good.py: from aim_sdk import AIMClient', 'gone.py: compile'],
    });
  });
});

describe('the Python files outside sdk/python compile and import only names aim_sdk defines', () => {
  let files: string[] = [];
  let results: FileResult[] = [];
  let found: Failure[] = [];

  beforeAll(() => {
    files = pythonFiles();
    results = parseAll(files.map((file) => ({ file, source: null })));
    found = failures(results, resolver(diskReader(PYTHON_ROOT)));
  });

  it(`finds the tracked Python files, ${KNOWN_FILE} among them, and none under sdk/python or a dependency folder`, () => {
    expect(files.length).toBeGreaterThan(0);
    expect(files).toContain(KNOWN_FILE);
    expect(files.filter((f) => f.startsWith('sdk/python/'))).toEqual([]);
    expect(files.filter((f) => f.split('/').some((d) => d === 'node_modules' || d === '.venv' || d === '.git'))).toEqual([]);
    expect(results.map((r) => r.file)).toEqual(files);
  });

  it(`reads the SDK imports of ${KNOWN_FILE}`, () => {
    const known = results.find((r) => r.file === KNOWN_FILE)!;
    expect(known.imports.map(importText)).toContain('from aim_sdk import AIMClient');
    expect(known.imports.map(importText)).toContain('from aim_sdk.a2a import A2AClient');
  });

  it('has no failure beyond KNOWN_GAPS', () => {
    expect(compareWithList(found, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists in KNOWN_GAPS only failures that still fail, in files that are still there', () => {
    const { mended } = compareWithList(found, KNOWN_GAPS);
    expect(mended, 'these entries pass now or their file is gone: remove them from KNOWN_GAPS').toEqual([]);
    for (const gap of KNOWN_GAPS) expect(existsSync(join(REPO_ROOT, gap.file)), gap.file).toBe(true);
  });
});
