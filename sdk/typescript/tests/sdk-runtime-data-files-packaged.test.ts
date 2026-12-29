import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, posix, resolve } from 'path';
import * as ts from 'typescript';

/**
 * Data files the SDKs' shipped code reads from its own package are files the
 * manifests package.
 *
 * sdk-manifest-packaged-files.test.ts looks from the manifests' side (what they
 * list exists) and manifest-packaged-entry-points.test.ts holds that entry
 * points lie inside what is packaged. This looks from the code's side: a JSON,
 * template or other data file the shipped code opens beside itself passes every
 * run in the tree, where the file is present, and fails only for a person who
 * installed the published package. Reads the tree only (no build, no install,
 * no network).
 *
 *   1. TypeScript (sdk/typescript/src, tests aside), parsed with the compiler:
 *      paths built from __dirname, __filename or import.meta.url, resolved
 *      against every output folder tsup.config.ts writes to, must exist and be
 *      inside package.json "files"; a relative import or require of a non-code
 *      file is bundled by esbuild, so it must exist in the tree.
 *   2. Python (the packages setup.py ships, tests aside): paths built from
 *      __file__, pkgutil.get_data and importlib.resources, against the sdist
 *      MANIFEST.in and setup.py build, and against the wheel (package files,
 *      package_data, include_package_data).
 *   3. Java (sdk/java/src/main/java): names passed to getResource,
 *      getResourceAsStream and their ClassLoader forms, against the resource
 *      folders pom.xml declares (src/main/resources by default).
 *
 * Every occurrence of those forms is either resolved to a file or listed in
 * NOT_RESOLVED with the reason; a resolved file that is not a file of the
 * package is listed in NOT_PACKAGE_FILES. A read whose file is missing or not
 * packaged is a gap: KNOWN_GAPS lists today's, and a new gap fails, as does a
 * listed gap that no longer exists. Paths under the home directory, the working
 * directory or a temporary directory are not built from these forms and are
 * not read here.
 */

const REPO = resolve(__dirname, '..', '..', '..');

type Sdk = 'typescript' | 'python' | 'java';
const SDKS: Sdk[] = ['typescript', 'python', 'java'];

/** Files keyed by path from the repository root, posix separators. */
interface Tree {
  files: Set<string>;
  read(path: string): string;
}

interface Occurrence {
  sdk: Sdk;
  file: string;
  line: number;
  text: string;
}

interface Reference extends Occurrence {
  /** Where the file is at run time; several when the module may land in several output folders. */
  targets: string[];
  inTree: boolean;
  /** Inside what the manifest packages (the sdist for Python). */
  packaged: boolean;
  /** Python only: installed by the wheel too. */
  installed: boolean;
}

interface Analysis {
  references: Reference[];
  unresolved: Occurrence[];
}

interface Gap {
  sdk: Sdk;
  file: string;
  line: number;
  target: string;
  reason: 'not in the tree' | 'not packaged';
}

// ---------------------------------------------------------------------------
// Lists. Entries match by file and the text of the line, never by line number,
// so an edit above an entry does not break it; the line is reported.
// ---------------------------------------------------------------------------

/** Occurrences that build no path to a file of the package. */
const NOT_RESOLVED: { sdk: Sdk; file: string; contains: string; reason: string }[] = [
  {
    sdk: 'typescript',
    file: 'sdk/typescript/src/arp/node-require.ts',
    contains: 'createRequire(import.meta.url)',
    reason:
      'the base of createRequire; nodeRequire loads only module specifiers (builtins and js-yaml), and a relative nodeRequire would be listed here as an occurrence',
  },
  {
    sdk: 'python',
    file: 'sdk/python/aim_sdk/credentials.py',
    contains: 'Path(aim_sdk.__file__).parent.parent',
    reason:
      'the folder above the installed package, searched for per-user .aim/sdk_credentials.json and .aim/credentials.json that a dashboard SDK download adds; git-ignored (**/.aim/) and not files of the published package',
  },
  {
    sdk: 'python',
    file: 'sdk/python/aim_sdk/security_logging.py',
    contains: '__file__,',
    reason: 'passed to logging makeRecord as the record\'s pathname; opens no file',
  },
  {
    sdk: 'python',
    file: 'sdk/python/aim_sdk/capability_detection.py',
    contains: "hasattr(caller_module, '__file__')",
    reason: 'the calling module\'s file, not a file of this package',
  },
  {
    sdk: 'python',
    file: 'sdk/python/aim_sdk/capability_detection.py',
    contains: 'caller_module.__file__',
    reason: 'the calling module\'s file, not a file of this package',
  },
  {
    sdk: 'python',
    file: 'sdk/python/aim_sdk/_child_start/sitecustomize.py',
    contains: 'here = os.path.dirname(__file__)',
    reason: 'the module\'s own folder, compared with the entries of sys.path and PYTHONPATH to take it out; opens no file',
  },
  {
    sdk: 'python',
    file: 'sdk/python/aim_sdk/run_command.py',
    contains: '"_child_start")',
    reason: 'the folder of the subpackage aim_sdk._child_start, whose modules are packaged as every module is; not a data file',
  },
];

/** Resolved names that are not files of the package and must not be packaged. */
const NOT_PACKAGE_FILES: { sdk: Sdk; file: string; target: string; reason: string }[] = [
  {
    sdk: 'java',
    file: 'sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java',
    target: 'sdk/java/src/main/resources/.aim/sdk_credentials.json',
    reason:
      'per-user SDK credentials a deployment embeds on its own classpath (ClassLoader.getResource looks across it); shipping one in the published jar would ship a secret',
  },
];

/**
 * Python reads the sdist carries but the wheel does not install, each with a
 * fallback when the file is absent.
 */
const BESIDE_THE_PACKAGE: { file: string; target: string; reason: string }[] = [
  ...['client.py', '__init__.py', 'security_logging.py', 'cli.py'].map((name) => ({
    file: `sdk/python/aim_sdk/${name}`,
    target: 'sdk/python/VERSION',
    reason:
      'VERSION sits beside the package: MANIFEST.in puts it in the sdist and no wheel installs a file outside a package; the read falls back to importlib.metadata, and cli.py takes the absence as the sign of a published install',
  })),
];

/** Reads whose file is missing or not packaged on today's tree. None. */
const KNOWN_GAPS: { sdk: Sdk; file: string; line: number; target: string; reason: Gap['reason'] }[] = [];

// ---------------------------------------------------------------------------
// Shared helpers
// ---------------------------------------------------------------------------

function lineOf(text: string, index: number): number {
  let n = 1;
  for (let i = 0; i < index && i < text.length; i++) if (text.charCodeAt(i) === 10) n++;
  return n;
}

function lineText(text: string, line: number): string {
  return (text.split('\n')[line - 1] ?? '').trim();
}

function unquote(lit: string): string {
  return lit.slice(1, -1);
}

/** fnmatch where `*` and `?` stay within one path segment. */
function segmentGlob(pattern: string): RegExp {
  const re = pattern.replace(/[.+^${}()|\\]/g, '\\$&').replace(/\*/g, '[^/]*').replace(/\?/g, '[^/]');
  return new RegExp(`^${re}$`);
}

/** fnmatch where `*` matches anything, for dotted package names. */
function nameGlob(pattern: string): RegExp {
  const re = pattern.replace(/[.+^${}()|\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.');
  return new RegExp(`^${re}$`);
}

const NON_DATA = /\.(?:[cm]?[jt]sx?|py|java)$/;

function isTestPath(path: string): boolean {
  return (
    /(?:^|\/)(?:tests?|__tests__|fixtures|examples)\//.test(path) ||
    /\.test\.[cm]?[jt]s$|\.spec\.[cm]?[jt]s$/.test(path) ||
    /(?:^|\/)(?:test_[^/]*|[^/]*_test|conftest)\.py$/.test(path)
  );
}

/** Blanks comments (keeping newlines and string literals) so line numbers hold. */
function blankComments(text: string, lang: 'python' | 'java'): string {
  let out = '';
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (lang === 'python' && (text.startsWith('"""', i) || text.startsWith("'''", i))) {
      const q = text.slice(i, i + 3);
      const end = text.indexOf(q, i + 3);
      const stop = end < 0 ? text.length : end + 3;
      out += text.slice(i, stop);
      i = stop;
    } else if (c === '"' || c === "'") {
      let j = i + 1;
      while (j < text.length && text[j] !== c && text[j] !== '\n') j += text[j] === '\\' ? 2 : 1;
      out += text.slice(i, j + 1);
      i = j + 1;
    } else if ((lang === 'python' && c === '#') || (lang === 'java' && text.startsWith('//', i))) {
      while (i < text.length && text[i] !== '\n') {
        out += ' ';
        i++;
      }
    } else if (lang === 'java' && text.startsWith('/*', i)) {
      const end = text.indexOf('*/', i + 2);
      const stop = end < 0 ? text.length : end + 2;
      out += text.slice(i, stop).replace(/[^\n]/g, ' ');
      i = stop;
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

function filesUnder(tree: Tree, dir: string): string[] {
  return [...tree.files].filter((f) => f.startsWith(dir + '/')).sort();
}

// ---------------------------------------------------------------------------
// TypeScript
// ---------------------------------------------------------------------------

const TS_ROOT = 'sdk/typescript';

function tsOutputDirs(tree: Tree): string[] {
  const config = tree.read(`${TS_ROOT}/tsup.config.ts`);
  const outDir = config.match(/outDir:\s*['"]([^'"]+)['"]/)?.[1] ?? 'dist';
  const entry = config.match(/entry:\s*\{([\s\S]*?)\}/)?.[1] ?? '';
  const dirs = new Set([posix.join(TS_ROOT, outDir)]);
  for (const m of entry.matchAll(/(?:['"]([^'"]+)['"]|([A-Za-z_$][\w$]*))\s*:/g)) {
    dirs.add(posix.join(TS_ROOT, outDir, posix.dirname(m[1] ?? m[2])));
  }
  return [...dirs].sort();
}

function tsPackaged(tree: Tree, target: string): boolean {
  if (!target.startsWith(TS_ROOT + '/')) return false;
  const rel = target.slice(TS_ROOT.length + 1);
  if (/^(?:package\.json|README[^/]*|LICEN[CS]E[^/]*)$/i.test(rel)) return true;
  const files: string[] = JSON.parse(tree.read(`${TS_ROOT}/package.json`)).files ?? [];
  return files.some((e) => {
    const entry = e.replace(/^\.\//, '').replace(/\/$/, '');
    return rel === entry || rel.startsWith(entry + '/') || segmentGlob(entry).test(rel);
  });
}

function analyseTypescript(tree: Tree): Analysis {
  const references: Reference[] = [];
  const unresolved: Occurrence[] = [];
  const outDirs = tsOutputDirs(tree);
  const sources = filesUnder(tree, `${TS_ROOT}/src`).filter((f) => /\.[cm]?tsx?$/.test(f) && !isTestPath(f));

  for (const file of sources) {
    const text = tree.read(file);
    const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    const at = (node: ts.Node) => {
      const line = sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
      return { sdk: 'typescript' as const, file, line, text: lineText(text, line) };
    };
    const literals = (args: readonly ts.Expression[]) =>
      args.every((a) => ts.isStringLiteralLike(a)) ? args.map((a) => (a as ts.StringLiteralLike).text) : null;
    const calleeName = (call: ts.CallExpression) =>
      ts.isIdentifier(call.expression)
        ? call.expression.text
        : ts.isPropertyAccessExpression(call.expression)
          ? call.expression.name.text
          : '';
    const fileUrl = (n: ts.Node) =>
      ts.isPropertyAccessExpression(n) && ts.isMetaProperty(n.expression) && n.name.text === 'url';
    /** The module's folder at run time, when `n` is an expression for it. */
    const isModuleDir = (n: ts.Node): boolean => {
      if (ts.isIdentifier(n) && n.text === '__dirname') return true;
      if (ts.isCallExpression(n) && calleeName(n) === 'dirname' && n.arguments.length === 1) {
        const a = n.arguments[0];
        if (ts.isIdentifier(a) && a.text === '__filename') return true;
        if (ts.isCallExpression(a) && calleeName(a) === 'fileURLToPath' && a.arguments.length === 1 && fileUrl(a.arguments[0])) return true;
      }
      return false;
    };
    const addRuntime = (node: ts.Node, segments: string[]) => {
      const targets = outDirs.map((d) => posix.normalize(posix.join(d, ...segments)));
      if (targets.some((t) => NON_DATA.test(t))) {
        unresolved.push(at(node));
        return;
      }
      references.push({
        ...at(node),
        targets,
        // tsup copies no data file into its output, so only a target outside it can exist.
        inTree: targets.every((t) => tree.files.has(t)),
        packaged: targets.every((t) => tsPackaged(tree, t)),
        installed: true,
      });
    };
    const resolveOccurrence = (node: ts.Node): boolean => {
      // join(__dirname, 'a', 'b') / resolve(dirname(fileURLToPath(import.meta.url)), ...)
      // The folder expression is the occurrence itself (__dirname), its parent
      // (dirname(__filename)) or its grandparent (dirname(fileURLToPath(import.meta.url))).
      const dirNode = [node, node.parent, node.parent?.parent].find((n): n is ts.Node => !!n && isModuleDir(n));
      if (dirNode && dirNode.parent && ts.isCallExpression(dirNode.parent)) {
        const call = dirNode.parent;
        const segs = literals(call.arguments.slice(1));
        if (['join', 'resolve'].includes(calleeName(call)) && call.arguments[0] === dirNode && segs) {
          addRuntime(node, segs);
          return true;
        }
      }
      // new URL('a/b.json', import.meta.url)
      const parent = node.parent;
      if (fileUrl(node) && parent && ts.isNewExpression(parent) && ts.isIdentifier(parent.expression) && parent.expression.text === 'URL') {
        const args = parent.arguments ?? [];
        if (args.length === 2 && args[1] === node && ts.isStringLiteralLike(args[0])) {
          addRuntime(node, [args[0].text]);
          return true;
        }
      }
      return false;
    };
    const bundled = (node: ts.Node, spec: string) => {
      if (!spec.startsWith('.') || !/\.[^/.]+$/.test(spec) || NON_DATA.test(spec)) return;
      const target = posix.normalize(posix.join(posix.dirname(file), spec));
      // esbuild inlines a statically imported data file into the bundle.
      references.push({ ...at(node), targets: [target], inTree: tree.files.has(target), packaged: true, installed: true });
    };

    const visit = (node: ts.Node) => {
      if (ts.isIdentifier(node) && (node.text === '__dirname' || node.text === '__filename')) {
        const p = node.parent;
        const isName = (ts.isPropertyAccessExpression(p) && p.name === node) || (ts.isVariableDeclaration(p) && p.name === node);
        if (!isName && !resolveOccurrence(node)) unresolved.push(at(node));
      } else if (fileUrl(node)) {
        if (!resolveOccurrence(node)) unresolved.push(at(node));
      } else if ((ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) && node.moduleSpecifier && ts.isStringLiteralLike(node.moduleSpecifier)) {
        bundled(node, node.moduleSpecifier.text);
      } else if (ts.isCallExpression(node) && node.arguments.length >= 1 && ts.isStringLiteralLike(node.arguments[0])) {
        const spec = node.arguments[0].text;
        const name = node.expression.kind === ts.SyntaxKind.ImportKeyword ? 'import' : calleeName(node);
        if (name === 'require' || name === 'import') bundled(node, spec);
        // nodeRequire is outside esbuild's view: a relative one resolves at run time.
        if (name === 'nodeRequire' && spec.startsWith('.')) unresolved.push(at(node));
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }
  return { references, unresolved };
}

// ---------------------------------------------------------------------------
// Python
// ---------------------------------------------------------------------------

const PY_ROOT = 'sdk/python';

interface PythonPackaging {
  packageDirs: Set<string>;
  sdist(path: string): boolean;
  wheel(path: string): boolean;
}

function pythonPackaging(tree: Tree): PythonPackaging {
  const setup = tree.files.has(`${PY_ROOT}/setup.py`) ? tree.read(`${PY_ROOT}/setup.py`) : '';
  const all = filesUnder(tree, PY_ROOT);
  const rel = (p: string) => p.slice(PY_ROOT.length + 1);

  // Packages: packages=[...] as written, or find_packages(exclude=[...]).
  const packageDirs = new Set<string>();
  const explicit = setup.match(/packages\s*=\s*\[([^\]]*)\]/);
  if (explicit) {
    for (const m of explicit[1].matchAll(/["']([\w.]+)["']/g)) packageDirs.add(`${PY_ROOT}/${m[1].replace(/\./g, '/')}`);
  } else if (/find_packages\s*\(/.test(setup)) {
    const exclude = [...(setup.match(/find_packages\s*\(\s*exclude\s*=\s*\[([^\]]*)\]/)?.[1] ?? '').matchAll(/["']([^"']+)["']/g)].map((m) => nameGlob(m[1]));
    const inits = new Set(all.filter((f) => f.endsWith('/__init__.py')).map((f) => posix.dirname(f)));
    for (const dir of inits) {
      const parts = rel(dir + '/x').split('/').slice(0, -1);
      let ok = true;
      for (let i = 1; i < parts.length; i++) if (!inits.has(`${PY_ROOT}/${parts.slice(0, i).join('/')}`)) ok = false;
      if (ok && !exclude.some((re) => re.test(parts.join('.')))) packageDirs.add(dir);
    }
  }

  // MANIFEST.in, in order.
  const manifest = new Set<string>();
  const manifestText = tree.files.has(`${PY_ROOT}/MANIFEST.in`) ? tree.read(`${PY_ROOT}/MANIFEST.in`) : '';
  for (const raw of manifestText.split('\n')) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    const [cmd, ...args] = line.split(/\s+/);
    const base = (f: string) => posix.basename(f);
    const under = (dir: string) => (f: string) => rel(f).startsWith(dir.replace(/\/$/, '') + '/');
    let pick: (f: string) => boolean = () => false;
    if (cmd === 'include' || cmd === 'exclude') pick = (f) => args.some((a) => segmentGlob(a).test(rel(f)));
    else if (cmd === 'recursive-include' || cmd === 'recursive-exclude') pick = (f) => under(args[0])(f) && args.slice(1).some((a) => segmentGlob(a).test(base(f)));
    else if (cmd === 'global-include' || cmd === 'global-exclude') pick = (f) => args.some((a) => segmentGlob(a).test(base(f)));
    else if (cmd === 'graft' || cmd === 'prune') pick = (f) => args.some((a) => under(a)(f));
    const add = ['include', 'recursive-include', 'global-include', 'graft'].includes(cmd);
    for (const f of all) if (pick(f)) (add ? manifest.add(f) : manifest.delete(f));
  }

  // package_data={'pkg': ['glob', ...]} and include_package_data=True.
  const packageData: { dir: string; glob: RegExp }[] = [];
  const pd = setup.match(/package_data\s*=\s*\{([\s\S]*?)\}/)?.[1] ?? '';
  for (const m of pd.matchAll(/["']([\w.]*)["']\s*:\s*\[([^\]]*)\]/g)) {
    const dirs = m[1] ? [`${PY_ROOT}/${m[1].replace(/\./g, '/')}`] : [...packageDirs];
    for (const g of m[2].matchAll(/["']([^"']+)["']/g)) for (const dir of dirs) packageData.push({ dir, glob: segmentGlob(g[1]) });
  }
  const includePackageData = /include_package_data\s*=\s*True/.test(setup);

  const inPackage = (p: string) => packageDirs.has(posix.dirname(p)) || [...packageDirs].some((d) => p.startsWith(d + '/'));
  const byPackageData = (p: string) => packageData.some(({ dir, glob }) => p.startsWith(dir + '/') && glob.test(p.slice(dir.length + 1)));
  const wheel = (p: string) =>
    inPackage(p) && ((packageDirs.has(posix.dirname(p)) && p.endsWith('.py')) || byPackageData(p) || (includePackageData && manifest.has(p)));
  const sdist = (p: string) => manifest.has(p) || wheel(p) || p === `${PY_ROOT}/setup.py`;
  return { packageDirs, sdist, wheel };
}

function analysePython(tree: Tree): Analysis {
  const references: Reference[] = [];
  const unresolved: Occurrence[] = [];
  const packaging = pythonPackaging(tree);
  const sources = [...packaging.packageDirs]
    .flatMap((d) => [...tree.files].filter((f) => posix.dirname(f) === d && f.endsWith('.py')))
    .filter((f) => !isTestPath(f.slice(PY_ROOT.length + 1)))
    .sort();
  const STR = String.raw`(?:"[^"\n]*"|'[^'\n]*')`;
  const joinDir = new RegExp(String.raw`(?:[\w.]*\.)?path\.join\(\s*(?:[\w.]*\.)?path\.dirname\(\s*__file__\s*\)((?:\s*,\s*${STR})+)\s*\)`);
  const pathParent = new RegExp(String.raw`Path\(\s*__file__\s*\)(?:\.resolve\(\))?((?:\.parent)+)((?:\s*/\s*${STR})+)`);
  const getData = new RegExp(String.raw`get_data\(\s*(${STR})\s*,\s*(${STR})\s*\)`);
  const resFiles = new RegExp(String.raw`files\(\s*(${STR})\s*\)((?:\s*(?:/|\.joinpath\()\s*${STR}\)?)+)`);
  const RESOURCE_MODULE = /\b(?:importlib\.resources|importlib_resources|pkgutil|pkg_resources)\b/;

  for (const file of sources) {
    const text = blankComments(tree.read(file), 'python');
    const importedNames = new Set<string>();
    for (const m of text.matchAll(/^\s*from\s+(?:importlib\.resources|importlib_resources|pkgutil|pkg_resources)\s+import\s+([\w\s,()]+)/gm)) {
      for (const n of m[1].split(/[\s,()]+/)) if (n && n !== 'as') importedNames.add(n);
    }
    const lines = text.split('\n');
    lines.forEach((raw, idx) => {
      const line = idx + 1;
      const isImport = /^\s*(?:import|from)\s/.test(raw);
      const callsImported = [...importedNames].some((n) => new RegExp(`\\b${n}\\s*\\(`).test(raw));
      const mentions = /\b__file__\b/.test(raw) || (!isImport && (RESOURCE_MODULE.test(raw) || callsImported));
      if (!mentions) return;
      const at = { sdk: 'python' as const, file, line, text: raw.trim() };
      let target: string | null = null;
      let m: RegExpMatchArray | null;
      const dir = posix.dirname(file);
      const strs = (s: string) => [...s.matchAll(new RegExp(STR, 'g'))].map((x) => unquote(x[0]));
      if ((m = raw.match(joinDir))) target = posix.normalize(posix.join(dir, ...strs(m[1])));
      else if ((m = raw.match(pathParent))) {
        const ups = m[1].split('.parent').length - 2;
        target = posix.normalize(posix.join(dir, ...Array(ups).fill('..'), ...strs(m[2])));
      } else if ((m = raw.match(getData))) target = posix.join(PY_ROOT, unquote(m[1]).replace(/\./g, '/'), unquote(m[2]));
      else if ((m = raw.match(resFiles))) target = posix.join(PY_ROOT, unquote(m[1]).replace(/\./g, '/'), ...strs(m[2]));
      if (!target || NON_DATA.test(target)) {
        unresolved.push(at);
        return;
      }
      references.push({
        ...at,
        targets: [target],
        inTree: tree.files.has(target),
        packaged: packaging.sdist(target),
        installed: packaging.wheel(target),
      });
    });
  }
  return { references, unresolved };
}

// ---------------------------------------------------------------------------
// Java
// ---------------------------------------------------------------------------

const JAVA_ROOT = 'sdk/java';

function javaResourceDirs(tree: Tree): string[] {
  const pom = tree.files.has(`${JAVA_ROOT}/pom.xml`) ? tree.read(`${JAVA_ROOT}/pom.xml`) : '';
  const block = pom.match(/<resources>([\s\S]*?)<\/resources>/)?.[1];
  const dirs = block ? [...block.matchAll(/<directory>\s*([^<]+?)\s*<\/directory>/g)].map((m) => m[1].replace(/^\$\{(?:project\.)?basedir\}\//, '')) : [];
  return (dirs.length ? dirs : ['src/main/resources']).map((d) => posix.join(JAVA_ROOT, d));
}

function analyseJava(tree: Tree): Analysis {
  const references: Reference[] = [];
  const unresolved: Occurrence[] = [];
  const resourceDirs = javaResourceDirs(tree);
  const sources = filesUnder(tree, `${JAVA_ROOT}/src/main/java`).filter((f) => f.endsWith('.java'));
  for (const file of sources) {
    const original = tree.read(file);
    const text = blankComments(original, 'java');
    const pkg = text.match(/^\s*package\s+([\w.]+)\s*;/m)?.[1] ?? '';
    const constants = new Map<string, string>();
    for (const m of text.matchAll(/\b(?:static\s+final|final\s+static)\s+String\s+(\w+)\s*=\s*"((?:[^"\\]|\\.)*)"\s*;/g)) constants.set(m[1], m[2]);
    for (const m of text.matchAll(/\.(getResource|getResourceAsStream|getSystemResource|getSystemResourceAsStream)\s*\(/g)) {
      // The argument text, to the matching parenthesis.
      let depth = 1;
      let j = m.index! + m[0].length;
      const start = j;
      while (j < text.length && depth > 0) {
        if (text[j] === '(') depth++;
        else if (text[j] === ')') depth--;
        else if (text[j] === '"') while (++j < text.length && text[j] !== '"') if (text[j] === '\\') j++;
        j++;
      }
      const arg = text.slice(start, j - 1).trim();
      if (!arg) continue; // a getter such as SecurityEvent.getResource()
      const line = lineOf(text, m.index!);
      const at = { sdk: 'java' as const, file, line, text: lineText(original, line) };
      let name = '';
      let ok = true;
      for (const part of arg.split('+').map((p) => p.trim())) {
        if (/^"(?:[^"\\]|\\.)*"$/.test(part)) name += unquote(part);
        else if (constants.has(part)) name += constants.get(part);
        else ok = false;
      }
      if (!ok) {
        unresolved.push(at);
        continue;
      }
      const receiver = text.slice(0, m.index!).replace(/\s+$/, '');
      const absolute = m[1].startsWith('getSystem') || /getClassLoader\(\s*\)$/.test(receiver) || name.startsWith('/');
      const resource = absolute ? name.replace(/^\//, '') : posix.join(pkg.replace(/\./g, '/'), name);
      const targets = resourceDirs.map((d) => posix.join(d, resource));
      const found = targets.filter((t) => tree.files.has(t));
      references.push({ ...at, targets: found.length ? found : targets, inTree: found.length > 0, packaged: true, installed: true });
    }
  }
  return { references, unresolved };
}

// ---------------------------------------------------------------------------
// The check
// ---------------------------------------------------------------------------

function analyse(tree: Tree): Record<Sdk, Analysis> {
  return { typescript: analyseTypescript(tree), python: analysePython(tree), java: analyseJava(tree) };
}

function isNotPackageFile(r: Reference): boolean {
  return NOT_PACKAGE_FILES.some((e) => e.sdk === r.sdk && e.file === r.file && r.targets.includes(e.target));
}

function gapsOf(references: Reference[], skip: (r: Reference) => boolean = () => false): Gap[] {
  const gaps: Gap[] = [];
  for (const r of references) {
    if (skip(r)) continue;
    const base = { sdk: r.sdk, file: r.file, line: r.line, target: r.targets.join(' | ') };
    if (!r.inTree) gaps.push({ ...base, reason: 'not in the tree' });
    else if (!r.packaged) gaps.push({ ...base, reason: 'not packaged' });
  }
  return gaps;
}

const gapKey = (g: { sdk: Sdk; file: string; target: string; reason: string }) => `${g.sdk} ${g.file} -> ${g.target}: ${g.reason}`;

function treeFromDisk(): Tree {
  const files = new Set<string>();
  const skipNames = new Set(['node_modules', '.git', '__pycache__', '.venv', 'venv', '.pytest_cache']);
  const skipPaths = new Set(['sdk/typescript/dist', 'sdk/python/build', 'sdk/python/dist', 'sdk/java/target']);
  const walk = (rel: string) => {
    for (const name of readdirSync(join(REPO, rel))) {
      const child = `${rel}/${name}`;
      if (skipNames.has(name) || skipPaths.has(child)) continue;
      let isDir = false;
      try {
        isDir = statSync(join(REPO, child)).isDirectory();
      } catch {
        continue;
      }
      if (isDir) walk(child);
      else files.add(child);
    }
  };
  walk('sdk');
  return { files, read: (p) => readFileSync(join(REPO, p), 'utf8') };
}

function treeFromMap(contents: Record<string, string>): Tree {
  return { files: new Set(Object.keys(contents)), read: (p) => contents[p] ?? '' };
}

describe('data files the SDKs\' shipped code reads from its own package', () => {
  const tree = treeFromDisk();
  const result = analyse(tree);
  const all = SDKS.flatMap((s) => result[s].references);
  const gaps = gapsOf(all, isNotPackageFile);

  it('reports the references checked per SDK and the gaps by file and line', () => {
    for (const sdk of SDKS) {
      const { references, unresolved } = result[sdk];
      const excluded = references.filter(isNotPackageFile).length;
      console.log(`${sdk}: ${references.length - excluded} reference(s) checked, ${excluded} not a package file, ${unresolved.length} occurrence(s) listed as not resolved`);
      for (const r of references) console.log(`  ${r.file}:${r.line} -> ${r.targets.join(' | ')}`);
    }
    for (const g of gaps) console.log(`  gap: ${g.file}:${g.line} -> ${g.target} (${g.reason})`);
    // The SDKs' shipped code reads at least one file of its own distribution;
    // with none, this test would check nothing.
    expect(all.filter((r) => !isNotPackageFile(r)).length).toBeGreaterThan(0);
  });

  it('Python packaging is read from setup.py and MANIFEST.in only', () => {
    // pyproject.toml or setup.cfg would add package-data rules this checker does not read.
    expect([`${PY_ROOT}/pyproject.toml`, `${PY_ROOT}/setup.cfg`].filter((f) => tree.files.has(f))).toEqual([]);
    expect(tree.files.has(`${PY_ROOT}/setup.py`)).toBe(true);
  });

  it('every occurrence that resolves to no file is listed with the reason', () => {
    const occurrences = SDKS.flatMap((s) => result[s].unresolved);
    const unlisted = occurrences
      .filter((o) => !NOT_RESOLVED.some((e) => e.sdk === o.sdk && e.file === o.file && o.text.includes(e.contains)))
      .map((o) => `${o.file}:${o.line}: ${o.text}`);
    expect(unlisted).toEqual([]);
    const stale = NOT_RESOLVED.filter((e) => !occurrences.some((o) => e.sdk === o.sdk && e.file === o.file && o.text.includes(e.contains))).map((e) => `${e.file}: ${e.contains}`);
    expect(stale).toEqual([]);
  });

  it('every listed non-package file is still read, and none is packaged', () => {
    for (const e of NOT_PACKAGE_FILES) {
      const refs = result[e.sdk].references.filter((r) => r.file === e.file && r.targets.includes(e.target));
      expect(refs.length, `${e.file} -> ${e.target}`).toBeGreaterThan(0);
      expect(tree.files.has(e.target), `${e.target} is in the tree`).toBe(false);
    }
  });

  it('every Python read the wheel does not install is listed, and each listing still holds', () => {
    const beside = result.python.references.filter((r) => r.packaged && !r.installed);
    const unlisted = beside.filter((r) => !BESIDE_THE_PACKAGE.some((e) => e.file === r.file && r.targets.includes(e.target))).map((r) => `${r.file}:${r.line} -> ${r.targets[0]}`);
    expect(unlisted).toEqual([]);
    const stale = BESIDE_THE_PACKAGE.filter((e) => !beside.some((r) => e.file === r.file && r.targets.includes(e.target))).map((e) => `${e.file} -> ${e.target}`);
    expect(stale).toEqual([]);
  });

  it('every file read is in the tree and packaged, known gaps aside', () => {
    const known = new Set(KNOWN_GAPS.map(gapKey));
    expect(gaps.filter((g) => !known.has(gapKey(g))).map((g) => `${g.file}:${g.line} -> ${g.target} (${g.reason})`)).toEqual([]);
  });

  it('every known gap still exists', () => {
    const found = new Set(gaps.map(gapKey));
    expect(KNOWN_GAPS.filter((g) => !found.has(gapKey(g))).map((g) => `${g.file}:${g.line} -> ${g.target} (${g.reason})`)).toEqual([]);
  });

  describe('the checker on made-up trees in memory', () => {
    const pySetup = 'from setuptools import setup, find_packages\nsetup(name="p", packages=find_packages(exclude=["tests"]))\n';
    const pyLoader = 'import os\n\nPATTERNS = os.path.join(os.path.dirname(__file__), "data", "patterns.json")\n';
    const pyTree = (setup: string) =>
      treeFromMap({
        'sdk/python/setup.py': setup,
        'sdk/python/MANIFEST.in': 'include README.md\nrecursive-include pkg *.py\n',
        'sdk/python/README.md': '',
        'sdk/python/pkg/__init__.py': '',
        'sdk/python/pkg/loader.py': pyLoader,
        'sdk/python/pkg/data/patterns.json': '{}',
      });

    it('reports a Python data file read beside the module that the manifest leaves out', () => {
      const r = analysePython(pyTree(pySetup));
      expect(r.unresolved).toEqual([]);
      expect(gapsOf(r.references)).toEqual([
        { sdk: 'python', file: 'sdk/python/pkg/loader.py', line: 3, target: 'sdk/python/pkg/data/patterns.json', reason: 'not packaged' },
      ]);
    });

    it('passes the same Python read once package_data carries the file', () => {
      const r = analysePython(pyTree(pySetup.replace(')\n', ', package_data={"pkg": ["data/*.json"]})\n')));
      expect(r.references.length).toBe(1);
      expect(r.references[0].installed).toBe(true);
      expect(gapsOf(r.references)).toEqual([]);
    });

    it('reports a TypeScript data file read through __dirname that tsup never writes to its output', () => {
      const r = analyseTypescript(
        treeFromMap({
          'sdk/typescript/tsup.config.ts': "export default { entry: { index: 'src/index.ts' } };",
          'sdk/typescript/package.json': JSON.stringify({ files: ['dist'] }),
          'sdk/typescript/src/index.ts': "import { join } from 'path';\nexport const RULES = join(__dirname, 'rules.json');\n",
          'sdk/typescript/src/rules.json': '[]',
        }),
      );
      expect(gapsOf(r.references)).toEqual([
        { sdk: 'typescript', file: 'sdk/typescript/src/index.ts', line: 2, target: 'sdk/typescript/dist/rules.json', reason: 'not in the tree' },
      ]);
    });

    it('reports a Java resource that is not under the resource folder', () => {
      const r = analyseJava(
        treeFromMap({
          'sdk/java/pom.xml': '<project></project>',
          'sdk/java/src/main/java/a/B.java':
            'package a;\nclass B {\n  static final String NAME = "patterns.txt";\n  Object o = B.class.getResourceAsStream("/" + NAME);\n  String s = this.getResource();\n}\n',
        }),
      );
      expect(gapsOf(r.references)).toEqual([
        { sdk: 'java', file: 'sdk/java/src/main/java/a/B.java', line: 4, target: 'sdk/java/src/main/resources/patterns.txt', reason: 'not in the tree' },
      ]);
    });
  });
});
