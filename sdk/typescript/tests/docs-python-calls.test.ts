import { describe, it, expect, beforeAll } from 'vitest';
import { spawnSync } from 'child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'fs';
import { tmpdir } from 'os';
import { join } from 'path';

/**
 * The calls the documents' Python code makes on aim_sdk are calls the SDK
 * takes.
 *
 * The README's first step is Python code a reader pastes, and none of the
 * Python in the documents is run. tests/docs-python-imports.test.ts holds that
 * the names imported from aim_sdk exist; this test holds that what the code
 * then does with them is accepted: a keyword the callable does not take, or
 * more positional arguments than it has, is a TypeError met first by whoever
 * pastes the snippet.
 *
 * The test reads, without changing them, the fenced code blocks tagged python
 * or py (python3 and py3 too) of the root README.md and of every tracked
 * Markdown file under docs/, examples/ and sdk/python/. Each block goes, on
 * standard input, to one python3 process the test starts with the helper
 * below. The helper imports aim_sdk and inspects it; it calls nothing of the
 * SDK, and it runs with a fresh temporary directory as its home, so it writes
 * nothing into the user's. For each block it:
 *
 *   C1  removes common indentation and, when the block is an interactive
 *       session, keeps only the code after its `>>>` and `...` prompts; then
 *       parses it with the ast module (a failure is "does not parse");
 *   C2  finds the names the block imports from aim_sdk and its submodules,
 *       and imports each (a failure is "name not importable");
 *   C3  for every call on such a name, `secure("a", capabilities=[...])`, and
 *       on an attribute of one, `AIMClient.from_credentials(...)`, checks with
 *       inspect.signature that the callable takes each keyword passed
 *       ("unknown keyword") and at least as many positional arguments as are
 *       passed ("too many positional arguments"); **kwargs and *args take any;
 *   C4  for every attribute read on such a name, an enum member or a class
 *       method, checks that it exists ("missing attribute").
 *
 * The repository's check puts its .venv first on PATH, where python3 has
 * aim_sdk installed from sdk/python. A python3 that is missing, or an aim_sdk
 * it cannot import, fails the test with a message that says so.
 *
 * KNOWN_GAPS lists, one entry per document, block, name and kind, the gaps
 * found when this test was added. An unlisted gap fails, and a listed one that
 * no longer fails, or whose block is gone, fails too, so the list only
 * shrinks. Mend the document, then remove its entry.
 */

type GapKind =
  | 'does not parse'
  | 'unknown keyword'
  | 'too many positional arguments'
  | 'missing attribute'
  | 'name not importable';

/** A gap found when this test was added. Remove the entry when its document is mended. */
interface Gap {
  /** The document, from the repository root. */
  file: string;
  /** 1-based line of the block's opening fence in the document. */
  block: number;
  /** The name called, read or imported, as the block writes it; '' for a block that does not parse. */
  name: string;
  kind: GapKind;
}

/**
 * The gaps to mend, found when this test was added. Every call and attribute
 * read on aim_sdk in the blocks that parse was one the SDK takes; the gaps are
 * blocks Python cannot parse (a signature written as a call, a `...` among
 * arguments or dict items, an indented fragment, a formula with `×`), whose
 * calls go unchecked until they parse.
 */
const KNOWN_GAPS: readonly Gap[] = [
  { file: 'docs/integrations/crewai.md', block: 434, name: '', kind: 'does not parse' },
  { file: 'docs/integrations/langchain.md', block: 421, name: '', kind: 'does not parse' },
  { file: 'docs/integrations/mcp.md', block: 504, name: '', kind: 'does not parse' },
  { file: 'docs/sdk/authentication.md', block: 222, name: '', kind: 'does not parse' },
  { file: 'docs/sdk/python.md', block: 86, name: '', kind: 'does not parse' },
  { file: 'docs/sdk/trust-scoring.md', block: 27, name: '', kind: 'does not parse' },
  { file: 'sdk/python/CHANGELOG.md', block: 1832, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/CREWAI_INTEGRATION.md', block: 393, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/LANGCHAIN_INTEGRATION.md', block: 372, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 406, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 430, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 454, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 475, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 510, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 550, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/MCP_INTEGRATION.md', block: 693, name: '', kind: 'does not parse' },
  { file: 'sdk/python/docs/VERSIONING.md', block: 332, name: '', kind: 'does not parse' },
];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');

const WALK_FILES = new Set(['README.md']);
const WALK_DIRS = ['docs/', 'examples/', 'sdk/python/'];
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

/**
 * The helper python3 runs. It reads `[{"id": ..., "code": ...}, ...]` on
 * standard input and writes one JSON object on standard output.
 */
const HELPER = String.raw`
import ast
import importlib
import importlib.abc
import importlib.machinery
import inspect
import json
import sys
import textwrap
import types

P = inspect.Parameter
POSITIONAL = (P.POSITIONAL_ONLY, P.POSITIONAL_OR_KEYWORD)
KEYWORD = (P.POSITIONAL_OR_KEYWORD, P.KEYWORD_ONLY)


def source_of(code):
    """The block's code, dedented; an interactive session's prompt lines only.

    Returns the code and, for each of its lines, the 1-based line of the block it came from."""
    lines = textwrap.dedent(code).split("\n")
    if not any(line.startswith(">>>") for line in lines):
        return "\n".join(lines), list(range(1, len(lines) + 1))
    kept, origin = [], []
    for number, line in enumerate(lines, 1):
        for prompt in (">>>", "..."):
            if line.startswith(prompt) and (len(line) == 3 or line[3] == " "):
                kept.append(line[4:])
                origin.append(number)
                break
    return "\n".join(kept), origin


class _StandInMeta(type):
    def __getattr__(cls, name):
        if name.startswith("__"):
            raise AttributeError(name)
        return _stand_in_class(name, cls.__module__)

    def __getitem__(cls, item):
        return cls


class _StandInBase(metaclass=_StandInMeta):
    def __init__(self, *args, **kwargs):
        pass

    def __call__(self, *args, **kwargs):
        return args[0] if len(args) == 1 and callable(args[0]) and not kwargs else self

    def __getattr__(self, name):
        if name.startswith("__"):
            raise AttributeError(name)
        return _stand_in_class(name, type(self).__module__)


def _stand_in_class(name, module):
    return _StandInMeta(name, (_StandInBase,), {"__module__": module})


class _StandInModule(types.ModuleType):
    def __getattr__(self, name):
        if name.startswith("__"):
            raise AttributeError(name)
        return _stand_in_class(name, self.__name__)


class StandInFinder(importlib.abc.MetaPathFinder, importlib.abc.Loader):
    """Last on sys.meta_path: stands in for a third-party module that is not installed, while enabled.

    An optional framework an integration of the SDK imports (crewai, langchain_core) is a missing
    dependency of this machine, not a fault of the document; with a stand-in the integration
    imports, and its own callables are inspected as they are. aim_sdk itself is never stood in."""

    def __init__(self):
        self.enabled = False
        self.stood_in = set()

    def find_spec(self, fullname, path=None, target=None):
        if not self.enabled or fullname.split(".")[0] == "aim_sdk":
            return None
        return importlib.machinery.ModuleSpec(fullname, self, is_package=True)

    def create_module(self, spec):
        return _StandInModule(spec.name)

    def exec_module(self, module):
        module.__path__ = []
        self.stood_in.add(module.__name__.split(".")[0])


STAND_IN = StandInFinder()
sys.meta_path.append(STAND_IN)


def missing_third_party(exc):
    """Whether an import failed because a module outside aim_sdk is not installed."""
    seen = set()
    while exc is not None and id(exc) not in seen:
        seen.add(id(exc))
        if isinstance(exc, ModuleNotFoundError) and exc.name and exc.name.split(".")[0] != "aim_sdk":
            return True
        exc = exc.__cause__ or exc.__context__
    return False


def resolve_once(module, name):
    mod = importlib.import_module(module)
    try:
        return getattr(mod, name)
    except AttributeError:
        return importlib.import_module(module + "." + name)


def resolve(module, name=None):
    """The object a block imports: a name from a module, or the module itself when name is None."""
    attempt = (lambda: importlib.import_module(module)) if name is None else (lambda: resolve_once(module, name))
    try:
        return attempt()
    except Exception as exc:
        if not missing_third_party(exc):
            raise
    STAND_IN.enabled = True
    try:
        return attempt()
    finally:
        STAND_IN.enabled = False


def problem_text(exc):
    return type(exc).__name__ + ": " + str(exc).splitlines()[0] if str(exc) else type(exc).__name__


def check_call(obj, call):
    """The ways a call does not fit the callable's signature: (kind, detail) pairs."""
    try:
        sig = inspect.signature(obj)
    except (TypeError, ValueError):
        return []
    params = list(sig.parameters.values())
    kinds = {p.kind for p in params}
    out = []
    if P.VAR_POSITIONAL not in kinds and not any(isinstance(a, ast.Starred) for a in call.args):
        takes = sum(1 for p in params if p.kind in POSITIONAL)
        if len(call.args) > takes:
            out.append(("too many positional arguments", "%d passed, takes at most %d" % (len(call.args), takes)))
    if P.VAR_KEYWORD not in kinds:
        names = {p.name for p in params if p.kind in KEYWORD}
        for kw in call.keywords:
            if kw.arg is not None and kw.arg not in names:
                out.append(("unknown keyword", kw.arg))
    return out


def check_block(code):
    source, origin = source_of(code)
    line_of = lambda node: origin[node.lineno - 1] if 0 < node.lineno <= len(origin) else node.lineno
    findings = []
    counts = {"imports": 0, "calls": 0, "attributes": 0}
    try:
        tree = ast.parse(source)
    except SyntaxError as exc:
        line = origin[exc.lineno - 1] if exc.lineno and 0 < exc.lineno <= len(origin) else exc.lineno
        findings.append({"kind": "does not parse", "name": "", "detail": exc.msg, "line": line})
        return {"findings": findings, **counts}

    bound = {}
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom) and node.level == 0 and node.module and (node.module == "aim_sdk" or node.module.startswith("aim_sdk.")):
            for alias in node.names:
                if alias.name == "*":
                    continue
                counts["imports"] += 1
                try:
                    bound[alias.asname or alias.name] = resolve(node.module, alias.name)
                except Exception as exc:
                    findings.append({"kind": "name not importable", "name": alias.name, "detail": "from %s: %s" % (node.module, problem_text(exc)), "line": line_of(node)})
        elif isinstance(node, ast.Import):
            for alias in node.names:
                if alias.name != "aim_sdk" and not alias.name.startswith("aim_sdk."):
                    continue
                counts["imports"] += 1
                try:
                    mod = resolve(alias.name)
                except Exception as exc:
                    findings.append({"kind": "name not importable", "name": alias.name, "detail": problem_text(exc), "line": line_of(node)})
                    continue
                if alias.asname:
                    bound[alias.asname] = mod
                else:
                    bound["aim_sdk"] = resolve("aim_sdk")

    # Attributes read on an imported name: aim_sdk.secure, AgentType.LANGCHAIN, AIMClient.from_credentials.
    attributes = {}
    for node in ast.walk(tree):
        if isinstance(node, ast.Attribute) and isinstance(node.ctx, ast.Load) and isinstance(node.value, ast.Name) and node.value.id in bound:
            owner = bound[node.value.id]
            counts["attributes"] += 1
            try:
                attributes[node] = getattr(owner, node.attr)
            except Exception as exc:
                findings.append({"kind": "missing attribute", "name": node.value.id + "." + node.attr, "detail": problem_text(exc), "line": line_of(node)})

    # Calls on an imported name, or on an attribute of one.
    for node in ast.walk(tree):
        if not isinstance(node, ast.Call):
            continue
        func = node.func
        if isinstance(func, ast.Name) and func.id in bound:
            name, obj = func.id, bound[func.id]
        elif func in attributes:
            owner = bound[func.value.id]
            # A plain function looked up on a class is an unbound method: its self is passed by hand.
            if inspect.isclass(owner) and inspect.isfunction(inspect.getattr_static(owner, func.attr, None)):
                continue
            name, obj = func.value.id + "." + func.attr, attributes[func]
        else:
            continue
        if not callable(obj):
            continue
        counts["calls"] += 1
        for kind, detail in check_call(obj, node):
            findings.append({"kind": kind, "name": name, "detail": detail, "line": line_of(node)})
    return {"findings": findings, **counts}


def main():
    blocks = json.load(sys.stdin)
    try:
        import aim_sdk
    except Exception as exc:
        json.dump({"error": "python3 (%s) cannot import aim_sdk: %s" % (sys.executable, problem_text(exc))}, sys.stdout)
        return
    results = {}
    for block in blocks:
        try:
            results[block["id"]] = check_block(block["code"])
        except Exception as exc:
            results[block["id"]] = {"error": problem_text(exc)}
    json.dump({"error": None, "python": sys.executable, "sdk": aim_sdk.__file__, "stoodIn": sorted(STAND_IN.stood_in), "results": results}, sys.stdout)


main()
`;

// --- The documents' Python blocks ---

interface PythonBlock {
  file: string;
  /** 1-based line of the block's opening fence. */
  block: number;
  code: string;
}

/** The fenced code blocks of `markdown` tagged as Python. */
function pythonBlocks(file: string, markdown: string): PythonBlock[] {
  const lines = markdown.split(/\r?\n/);
  const blocks: PythonBlock[] = [];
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
          blocks.push({ file, block: open.start + 1, code });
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

function trackedDocuments(): string[] {
  const listed = spawnSync('git', ['ls-files', '-z', '--cached', '--', 'README.md', 'docs', 'examples', 'sdk/python'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  });
  if (listed.status !== 0) throw new Error(`git ls-files failed: ${listed.stderr?.toString() ?? listed.error}`);
  return listed.stdout
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0)
    .filter((p) => (WALK_FILES.has(p) || WALK_DIRS.some((d) => p.startsWith(d))) && p.endsWith('.md'))
    .filter((p) => !p.split('/').some((segment) => LEFT_OUT_SEGMENTS.has(segment)))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

// --- The helper, run ---

interface Finding {
  kind: GapKind;
  name: string;
  detail: string;
  /** 1-based line in the block's code. */
  line: number;
}

interface BlockResult {
  findings: Finding[];
  imports: number;
  calls: number;
  attributes: number;
}

interface Checked {
  python: string;
  sdk: string;
  /** The third-party modules the helper stood in for, as they are not installed. */
  stoodIn: string[];
  results: Map<PythonBlock, BlockResult>;
}

/** Runs the helper on the blocks; throws with a message that says what is missing when it cannot. */
function checkBlocks(blocks: readonly PythonBlock[]): Checked {
  const home = mkdtempSync(join(tmpdir(), 'docs-python-calls-'));
  try {
    const run = spawnSync('python3', ['-I', '-B', '-c', HELPER], {
      cwd: home,
      input: JSON.stringify(blocks.map((b, id) => ({ id: String(id), code: b.code }))),
      env: { ...process.env, HOME: home, USERPROFILE: home, PYTHONDONTWRITEBYTECODE: '1' },
      maxBuffer: 256 * 1024 * 1024,
      timeout: 120_000,
    });
    if (run.error) {
      const code = (run.error as NodeJS.ErrnoException).code;
      throw new Error(
        code === 'ENOENT'
          ? 'python3 is not on PATH: put the repository .venv first on PATH (export PATH="$PWD/.venv/bin:$PATH" in the repository root)'
          : `python3 could not be run: ${run.error.message}`
      );
    }
    if (run.status !== 0) {
      throw new Error(`python3 exited with ${run.status ?? run.signal}: ${run.stderr.toString()}`);
    }
    const out = JSON.parse(run.stdout.toString()) as
      | { error: string }
      | { error: null; python: string; sdk: string; stoodIn: string[]; results: Record<string, BlockResult | { error: string }> };
    if (out.error !== null) {
      throw new Error(`${out.error}; install it from sdk/python into the repository .venv and put .venv/bin first on PATH`);
    }
    const results = new Map<PythonBlock, BlockResult>();
    blocks.forEach((b, id) => {
      const r = out.results[String(id)];
      if (r === undefined) throw new Error(`the helper returned nothing for ${b.file} block at line ${b.block}`);
      if ('error' in r) throw new Error(`the helper failed on ${b.file} block at line ${b.block}: ${r.error}`);
      results.set(b, r);
    });
    return { python: out.python, sdk: out.sdk, stoodIn: out.stoodIn, results };
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
}

// --- Gaps, against the list ---

interface Found extends Gap {
  detail: string;
  /** 1-based line in the document. */
  line: number;
}

function found(checked: Checked): Found[] {
  const out: Found[] = [];
  for (const [b, r] of checked.results) {
    for (const f of r.findings) {
      out.push({ file: b.file, block: b.block, name: f.name, kind: f.kind, detail: f.detail, line: b.block + f.line });
    }
  }
  return out;
}

function gapKey(g: Gap): string {
  return `${g.file} block at line ${g.block}: ${g.name || '(block)'}: ${g.kind}`;
}

function describeFound(f: Found): string {
  return `${gapKey(f)} (line ${f.line}: ${f.detail})`;
}

/** The gaps the list does not name, and the list's entries that no longer fail or whose block is gone. */
function compareWithList(gaps: readonly Found[], list: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(gapKey));
  const still = new Set(gaps.map(gapKey));
  const seen = new Set<string>();
  const unlisted: string[] = [];
  for (const g of gaps) {
    const key = gapKey(g);
    if (listed.has(key) || seen.has(key)) continue;
    seen.add(key);
    unlisted.push(describeFound(g));
  }
  return { unlisted, mended: list.map(gapKey).filter((key) => !still.has(key)) };
}

/** The list as source text, to paste into KNOWN_GAPS. */
function asSource(gaps: readonly Found[]): string {
  const keys = new Set<string>();
  const lines: string[] = [];
  for (const g of gaps) {
    if (keys.has(gapKey(g))) continue;
    keys.add(gapKey(g));
    lines.push(`  { file: ${JSON.stringify(g.file)}, block: ${g.block}, name: ${JSON.stringify(g.name)}, kind: ${JSON.stringify(g.kind)} },`);
  }
  return lines.join('\n');
}

const md = (code: string, tag = 'python') => `# Title\n\nSome prose.\n\n\`\`\`${tag}\n${code}\n\`\`\`\n`;

describe('the Python call checker', () => {
  const made = (code: string, tag?: string) => pythonBlocks('made-up.md', md(code, tag));
  let checked: Checked;
  const blocks = {
    wrongKeyword: made('from aim_sdk import secure\n\nagent = secure("my-first-agent", no_such_keyword=True)'),
    noParse: made('from aim_sdk import secure\nagent = secure("my-first-agent"'),
    rightCall: made('from aim_sdk import secure\nagent = secure("my-first-agent", capabilities=["db:read"])'),
    tooMany: made('from aim_sdk import secure as s\ns(' + Array.from({ length: 40 }, (_, k) => String(k)).join(', ') + ')'),
    attributes: made('from aim_sdk import AgentType, AIMClient\nAgentType.LANGCHAIN\nAgentType.NO_SUCH_MEMBER\nAIMClient.no_such_method()'),
    notImportable: made('from aim_sdk import NoSuchName\nimport aim_sdk.no_such_module\nNoSuchName(x=1)'),
    session: made('    >>> from aim_sdk import secure\n    >>> agent = secure(\n    ...     "a", no_such_keyword=1)\n    <output not code>', 'py'),
    starred: made('from aim_sdk import secure\nargs = []\nkwargs = {}\nsecure(*args, **kwargs)'),
    moduleAttribute: made('import aim_sdk\naim_sdk.secure("a", no_such_keyword=1)\naim_sdk.no_such_name'),
  };

  beforeAll(() => {
    checked = checkBlocks(Object.values(blocks).flat());
  });

  const findings = (b: PythonBlock[]) => b.flatMap((x) => checked.results.get(x)!.findings.map((f) => `${f.line} ${f.kind} ${f.name}: ${f.detail}`));

  it('reads the block with its fence line and its code', () => {
    expect(blocks.wrongKeyword).toEqual([
      { file: 'made-up.md', block: 5, code: 'from aim_sdk import secure\n\nagent = secure("my-first-agent", no_such_keyword=True)' },
    ]);
  });

  it('reports a keyword secure() does not take', () => {
    expect(findings(blocks.wrongKeyword)).toEqual(['3 unknown keyword secure: no_such_keyword']);
  });

  it('reports a block that does not parse', () => {
    expect(findings(blocks.noParse).map((f) => f.replace(/:.*/, ''))).toEqual(['2 does not parse ']);
  });

  it('passes a call secure() takes', () => {
    expect(findings(blocks.rightCall)).toEqual([]);
    expect(checked.results.get(blocks.rightCall[0])!.calls).toBe(1);
  });

  it('reports too many positional arguments, through an alias', () => {
    expect(findings(blocks.tooMany).map((f) => f.replace(/:.*/, ''))).toEqual(['2 too many positional arguments s']);
  });

  it('reports a missing enum member and class attribute, and passes one that exists', () => {
    expect(findings(blocks.attributes).map((f) => f.replace(/:.*/, ''))).toEqual([
      '3 missing attribute AgentType.NO_SUCH_MEMBER',
      '4 missing attribute AIMClient.no_such_method',
    ]);
  });

  it('reports a name or module that cannot be imported, and checks nothing on it', () => {
    expect(findings(blocks.notImportable).map((f) => f.replace(/:.*/, ''))).toEqual([
      '1 name not importable NoSuchName',
      '2 name not importable aim_sdk.no_such_module',
    ]);
  });

  it('reads an interactive session by its prompt lines', () => {
    expect(findings(blocks.session)).toEqual(['2 unknown keyword secure: no_such_keyword']);
  });

  it('passes *args and **kwargs', () => {
    expect(findings(blocks.starred)).toEqual([]);
  });

  it('checks calls and reads on the module itself', () => {
    expect(findings(blocks.moduleAttribute).map((f) => f.replace(/:.*/, ''))).toEqual([
      '3 missing attribute aim_sdk.no_such_name',
      '2 unknown keyword aim_sdk.secure',
    ]);
  });

  it('tolerates a listed gap, and reports an unlisted one and a listed one that no longer fails', () => {
    const gaps = found({ ...checked, results: new Map([[blocks.wrongKeyword[0], checked.results.get(blocks.wrongKeyword[0])!], [blocks.noParse[0], checked.results.get(blocks.noParse[0])!]]) });
    const list: Gap[] = [
      { file: 'made-up.md', block: 5, name: 'secure', kind: 'unknown keyword' },
      { file: 'made-up.md', block: 5, name: 'AIMClient', kind: 'missing attribute' },
    ];
    const { unlisted, mended } = compareWithList(gaps, list);
    expect(unlisted.map((u) => u.replace(/ \(line.*/, ''))).toEqual(['made-up.md block at line 5: (block): does not parse']);
    expect(mended).toEqual(['made-up.md block at line 5: AIMClient: missing attribute']);
  });
});

describe("the documents' Python calls only what aim_sdk takes", () => {
  const blocks: PythonBlock[] = [];
  let checked: Checked;
  let gaps: Found[];

  beforeAll(() => {
    for (const file of trackedDocuments()) blocks.push(...pythonBlocks(file, readFileSync(join(REPO_ROOT, file), 'utf8')));
    checked = checkBlocks(blocks);
    gaps = found(checked);
  });

  it('reads Python blocks that import aim_sdk and call it', () => {
    expect(blocks.length).toBeGreaterThan(0);
    const results = [...checked.results.values()];
    expect(results.reduce((n, r) => n + r.imports, 0)).toBeGreaterThan(0);
    expect(results.reduce((n, r) => n + r.calls, 0)).toBeGreaterThan(0);
  });

  it('has no gap beyond KNOWN_GAPS', () => {
    const { unlisted } = compareWithList(gaps, KNOWN_GAPS);
    expect(unlisted, `python3 ${checked.python} with aim_sdk from ${checked.sdk}, standing in for ${checked.stoodIn.join(', ') || 'no module'}; every gap now:\n${asSource(gaps)}\n`).toEqual([]);
  });

  it('lists in KNOWN_GAPS only gaps that still fail', () => {
    const { mended } = compareWithList(gaps, KNOWN_GAPS);
    expect(mended, 'these entries no longer fail or their block is gone: remove them from KNOWN_GAPS').toEqual([]);
  });
});
