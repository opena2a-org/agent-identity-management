import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, dirname, join, posix } from 'path';
import { load } from 'js-yaml';
import * as ts from 'typescript';

/**
 * NEXT_PUBLIC_ variables the compose files give the web app at run time also
 * reach its build, or reach the browser by a run-time path the tree shows
 * (gaps listed).
 *
 * next build writes the value of each process.env.NEXT_PUBLIC_* reference into
 * the bundle. A value handed to the dashboard's container only at run time (the
 * service's `environment:` or `env_file:`) changes nothing in the browser unless
 * something carries it there when the container runs. A self-hoster who edits
 * such a setting sees no effect. The test reads files only: no network, no
 * docker.
 *
 * WHICH SERVICES: every service of every compose file in the tree
 * (docker-compose*.yml, compose*.yml) that builds the web app (its Dockerfile
 * copies apps/web and runs the build) or runs the web app's image: an image
 * repository a compose file builds from such a Dockerfile. `${VAR}` in `image:`
 * is resolved from the env files beside the compose file (images.env beside
 * docs/demo/stack/compose.yml, .env.example and .env.quickstart beside the root
 * compose files). A service that receives a NEXT_PUBLIC_ variable but is not
 * recognised as the web app, and a service whose image does not resolve, fail
 * the test, so no service is passed over unread.
 *
 * WHICH NAMES: each NEXT_PUBLIC_ key of the service's `environment:` (list and
 * map form) and of the files its `env_file:` names (a `.env` the tree does not
 * ship is read from the env files shipped beside the compose file).
 *
 * ASSERTED, for each name, one of:
 *  (a) the service passes it under `build.args` and the Dockerfile it builds
 *      declares that ARG in the stage that runs the build, before the build;
 *  (b) the tree shows a run-time path to the browser for the code the service
 *      runs: an ENTRYPOINT/CMD script of the image's Dockerfile, copied from the
 *      tree, that names the variable and rewrites files in place; or web app
 *      code that reads the variable in a form next build does not inline (a
 *      lookup through a constant, a property of an object other than
 *      process.env, a destructuring of process.env) inside a function that a
 *      server-rendered file of apps/web/app calls with process.env while
 *      rendering on each request (headers(), cookies(), connection(),
 *      noStore(), or `dynamic = 'force-dynamic'`).
 * The tree's code is the code of an image the tree builds, or of a moving tag
 * of it (`latest`); it is not the code of an image pinned by digest, which is a
 * fixed build of some earlier revision, so such a service satisfies neither.
 *
 * KNOWN_GAPS lists each name that has neither, with its file, service and
 * reason. The test fails on an unlisted gap, on a listed gap that no longer
 * exists, and on a run that checked no name.
 */

const ROOT = join(__dirname, '..', '..', '..');
const WEB = 'apps/web';
const ROOT_COMPOSE = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;
const PREFIX = 'NEXT_PUBLIC_';

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv',
  'venv', '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target',
  'playwright-report', 'test-results',
]);

interface Gap {
  file: string; // repository-relative compose file
  service: string; // the web app's service
  variable: string; // the NEXT_PUBLIC_ name it is given at run time
  why: string;
}

/** Run-time-only NEXT_PUBLIC_ settings the tree has today. */
const KNOWN_GAPS: Gap[] = [
  {
    file: 'docs/demo/stack/compose.yml',
    service: 'frontend',
    variable: 'NEXT_PUBLIC_API_URL',
    why: 'runs ${AIM_DASHBOARD_IMAGE}, pinned by digest in images.env (revision dcb7f5b) with no build section, so neither a build arg nor the tree\'s run-time reader (apps/web/lib/runtime-config.ts) is shown to reach that image',
  },
];

// ---------------------------------------------------------------------------

type Obj = Record<string, any>;

const rel = (f: string) => f.slice(ROOT.length + 1).split('\\').join('/');
const read = (r: string) => readFileSync(join(ROOT, r), 'utf8');
const exists = (r: string) => existsSync(join(ROOT, r)) && statSync(join(ROOT, r)).isFile();

function walk(dir: string, out: string[]): void {
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const full = join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue;
    }
    if (st.isDirectory()) walk(full, out);
    else if (st.isFile()) out.push(full);
  }
}

const tree: string[] = [];
walk(ROOT, tree);
const composeFiles = tree.filter((f) => COMPOSE_NAME.test(basename(f))).map(rel).sort();

/** Compose interpolation: ${VAR}, $VAR, ${VAR:-d}, ${VAR-d}, ${VAR:?m}, ${VAR?m}; undefined when unresolved. */
function interpolate(s: string, vars: Record<string, string>): string | undefined {
  let unresolved = false;
  let prev: string;
  let out = s;
  do {
    prev = out;
    out = out.replace(/\$\{(\w+)(?:(:?[-?])([^${}]*))?\}|\$(\w+)/g, (_, a, op, arg, b) => {
      const name = a ?? b;
      const v = vars[name];
      if (v !== undefined && !(op?.startsWith(':') && v === '')) return v;
      if (op === ':-' || op === '-') return arg;
      unresolved = true;
      return '';
    });
  } while (out !== prev && /\$\{/.test(out));
  return unresolved ? undefined : out;
}

function parseEnvFile(text: string): Record<string, string> {
  const vars: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const m = /^\s*(?:export\s+)?(\w+)=(.*)$/.exec(line);
    if (m) vars[m[1]] = m[2].trim().replace(/^(['"])(.*)\1$/, '$2');
  }
  return vars;
}

/** The env files the tree ships beside a compose file: *.env, .env.<name> (not a bare .env). */
function envFilesBeside(file: string): string[] {
  const dir = dirname(file);
  return readdirSync(join(ROOT, dir))
    .filter((n) => (/^[^.][\w.-]*\.env$/.test(n) || /^\.env\.[\w.-]+$/.test(n)) && exists(posix.join(dir, n)))
    .map((n) => posix.join(dir, n))
    .sort();
}

const imageRepo = (image: string) => image.replace(/@sha256:[0-9a-f]+$/, '').replace(/:[\w.-]+$/, '');

// ---------------------------------------------------------------------------
// Dockerfiles

interface Instr {
  op: string;
  args: string;
  stage: number;
}

function instructions(text: string): Instr[] {
  const out: Instr[] = [];
  const joined = text.replace(/\\\r?\n/g, ' ');
  let stage = -1;
  for (const raw of joined.split('\n')) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    const m = /^(\w+)\s*(.*)$/.exec(line);
    if (!m) continue;
    const op = m[1].toUpperCase();
    if (op === 'FROM') stage++;
    out.push({ op, args: m[2], stage });
  }
  return out;
}

const BUILD_STEP = /\b(?:npm|pnpm|yarn)\s+(?:run\s+)?build\b|\bnext\s+build\b/;

interface WebDockerfile {
  path: string;
  instrs: Instr[];
  buildIndex: number; // index of the RUN that builds the web app
}

/** The Dockerfile when it copies apps/web and runs the build; null otherwise. */
function webDockerfile(path: string): WebDockerfile | null {
  if (!exists(path)) return null;
  const instrs = instructions(read(path));
  const copiesWeb = instrs.some((i) => (i.op === 'COPY' || i.op === 'ADD') && /(?:^|\s)\.?\/?apps\/web(?:\/|\s|$)/.test(i.args));
  const buildIndex = instrs.findIndex((i) => i.op === 'RUN' && BUILD_STEP.test(i.args));
  return copiesWeb && buildIndex >= 0 ? { path, instrs, buildIndex } : null;
}

/** ARG <name> declared in the build step's stage before the build step. */
function declaresArgBeforeBuild(df: WebDockerfile, name: string): boolean {
  const stage = df.instrs[df.buildIndex].stage;
  return df.instrs
    .slice(0, df.buildIndex)
    .some((i) => i.op === 'ARG' && i.stage === stage && i.args.split(/\s+/).some((a) => a.split('=')[0] === name));
}

/** Words of an exec-form or shell-form ENTRYPOINT/CMD. */
function commandWords(args: string): string[] {
  const t = args.trim();
  if (t.startsWith('[')) {
    try {
      return (JSON.parse(t) as unknown[]).map(String);
    } catch {
      /* shell form below */
    }
  }
  return t.split(/\s+/);
}

/**
 * Names an ENTRYPOINT/CMD script of the final stage rewrites into the built
 * files: a script copied from the build context that names the variable and
 * edits files in place.
 */
function entrypointRewrites(df: WebDockerfile, context: string): Set<string> {
  const names = new Set<string>();
  const last = Math.max(...df.instrs.map((i) => i.stage));
  const finalStage = df.instrs.filter((i) => i.stage === last);
  const copies: Array<{ src: string[]; dest: string }> = [];
  for (const i of finalStage) {
    if ((i.op !== 'COPY' && i.op !== 'ADD') || /--from=/.test(i.args)) continue;
    const words = i.args.split(/\s+/).filter((w) => !w.startsWith('--'));
    if (words.length < 2) continue;
    copies.push({ src: words.slice(0, -1), dest: words[words.length - 1] });
  }
  for (const i of finalStage) {
    if (i.op !== 'ENTRYPOINT' && i.op !== 'CMD') continue;
    for (const word of commandWords(i.args)) {
      if (!word.includes('/') && !/\.(?:sh|mjs|js|cjs)$/.test(word)) continue;
      for (const c of copies) {
        for (const src of c.src) {
          const target = c.dest.endsWith('/') ? posix.join(c.dest, basename(src)) : c.dest;
          const matches = target === word || posix.join('/app', target) === word || basename(target) === basename(word);
          if (!matches) continue;
          const path = posix.normalize(posix.join(context, src));
          if (!exists(path)) continue;
          const text = read(path);
          if (!/\bsed\s+(?:-\w*\s+)*-i|\benvsubst\b|\bperl\s+-p?i|writeFileSync|writeFile\(/.test(text)) continue;
          for (const m of text.matchAll(/\bNEXT_PUBLIC_\w+/g)) names.add(m[0]);
        }
      }
    }
  }
  return names;
}

// ---------------------------------------------------------------------------
// The web app's code: NEXT_PUBLIC_ names it reads in a form next build does not
// inline, inside a function a server-rendered page calls with process.env while
// rendering on each request.

const isProcessEnv = (e: ts.Expression): boolean =>
  ts.isPropertyAccessExpression(e) && e.name.text === 'env' && ts.isIdentifier(e.expression) && e.expression.text === 'process';

interface ModuleFacts {
  stringConsts: Map<string, string>; // const NAME = "NEXT_PUBLIC_..."
  reads: Map<string, Set<string>>; // enclosing top-level function -> names read without inlining ('' at module level)
  calls: Map<string, Set<string>>; // enclosing top-level function -> identifiers it calls
  exported: Set<string>;
  imports: Map<string, { from: string; name: string }>; // local name -> module specifier and exported name
  envCalls: string[]; // identifiers called with process.env as an argument
  requestTime: boolean; // renders on each request
  client: boolean; // 'use client'
}

function topLevelName(node: ts.Node): string {
  let cur: ts.Node | undefined = node;
  let name = '';
  while (cur && cur.parent && !ts.isSourceFile(cur.parent)) cur = cur.parent;
  if (!cur) return name;
  if (ts.isFunctionDeclaration(cur) && cur.name) name = cur.name.text;
  else if (ts.isVariableStatement(cur)) {
    const d = cur.declarationList.declarations[0];
    if (d && ts.isIdentifier(d.name)) name = d.name.text;
  } else if (ts.isExportAssignment(cur)) name = 'default';
  return name;
}

function moduleFacts(source: string, fileName: string): ModuleFacts {
  const sf = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true, fileName.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
  const f: ModuleFacts = {
    stringConsts: new Map(),
    reads: new Map(),
    calls: new Map(),
    exported: new Set(),
    imports: new Map(),
    envCalls: [],
    requestTime: false,
    client: false,
  };
  const first = sf.statements[0];
  f.client = !!first && ts.isExpressionStatement(first) && ts.isStringLiteral(first.expression) && first.expression.text === 'use client';
  const add = (m: Map<string, Set<string>>, k: string, v: string) => {
    if (!m.has(k)) m.set(k, new Set());
    m.get(k)!.add(v);
  };

  for (const st of sf.statements) {
    const isExported = ts.canHaveModifiers(st) && (ts.getModifiers(st) ?? []).some((m) => m.kind === ts.SyntaxKind.ExportKeyword);
    if (ts.isFunctionDeclaration(st) && st.name && isExported) {
      f.exported.add((ts.getCombinedModifierFlags(st) & ts.ModifierFlags.Default) !== 0 ? 'default' : st.name.text);
      if ((ts.getCombinedModifierFlags(st) & ts.ModifierFlags.Default) !== 0) f.exported.add(st.name.text);
    }
    if (ts.isVariableStatement(st)) {
      for (const d of st.declarationList.declarations) {
        if (!ts.isIdentifier(d.name)) continue;
        if (isExported) f.exported.add(d.name.text);
        if (d.initializer && ts.isStringLiteralLike(d.initializer) && d.initializer.text.startsWith(PREFIX)) f.stringConsts.set(d.name.text, d.initializer.text);
        if (isExported && d.name.text === 'dynamic' && d.initializer && ts.isStringLiteralLike(d.initializer) && d.initializer.text === 'force-dynamic') f.requestTime = true;
        if (isExported && d.name.text === 'revalidate' && d.initializer && ts.isNumericLiteral(d.initializer) && d.initializer.text === '0') f.requestTime = true;
      }
    }
    if (ts.isExportAssignment(st)) f.exported.add('default');
    if (ts.isImportDeclaration(st) && ts.isStringLiteral(st.moduleSpecifier) && st.importClause) {
      const from = st.moduleSpecifier.text;
      const c = st.importClause;
      if (c.name) f.imports.set(c.name.text, { from, name: 'default' });
      if (c.namedBindings && ts.isNamedImports(c.namedBindings)) {
        for (const el of c.namedBindings.elements) f.imports.set(el.name.text, { from, name: (el.propertyName ?? el.name).text });
      }
    }
  }

  const keyName = (e: ts.Expression): string | undefined => {
    if (ts.isStringLiteralLike(e)) return e.text;
    if (ts.isIdentifier(e)) return f.stringConsts.get(e.text) ?? (f.imports.has(e.text) ? `@import:${e.text}` : undefined);
    return undefined;
  };

  const visit = (n: ts.Node): void => {
    const owner = () => topLevelName(n);
    if (ts.isElementAccessExpression(n)) {
      const key = keyName(n.argumentExpression);
      // process.env['NEXT_PUBLIC_X'] is inlined; a lookup through a constant, or on another object, is not.
      if (key && (!isProcessEnv(n.expression) || !ts.isStringLiteralLike(n.argumentExpression))) add(f.reads, owner(), key);
    } else if (ts.isPropertyAccessExpression(n) && n.name.text.startsWith(PREFIX) && !isProcessEnv(n.expression)) {
      add(f.reads, owner(), n.name.text);
    } else if (ts.isVariableDeclaration(n) && ts.isObjectBindingPattern(n.name) && n.initializer && isProcessEnv(n.initializer)) {
      for (const el of n.name.elements) {
        const k = (el.propertyName && ts.isIdentifier(el.propertyName) ? el.propertyName : el.name) as ts.Node;
        if (ts.isIdentifier(k) && k.text.startsWith(PREFIX)) add(f.reads, owner(), k.text);
      }
    } else if (ts.isCallExpression(n)) {
      const callee = n.expression;
      const id = ts.isIdentifier(callee) ? callee.text : undefined;
      if (id) {
        add(f.calls, owner(), id);
        if (n.arguments.some((a) => isProcessEnv(a))) f.envCalls.push(id);
        const imp = f.imports.get(id);
        if (imp && imp.from === 'next/headers' && ['headers', 'cookies', 'draftMode'].includes(imp.name)) f.requestTime = true;
        if (imp && imp.from === 'next/server' && imp.name === 'connection') f.requestTime = true;
        if (imp && imp.from === 'next/cache' && ['unstable_noStore', 'noStore'].includes(imp.name)) f.requestTime = true;
      }
    }
    ts.forEachChild(n, visit);
  };
  visit(sf);
  return f;
}

const SOURCE = /\.(?:ts|tsx|js|jsx|mjs)$/;
const NOT_APP = /(?:^|\/)(?:tests?|__tests__|e2e|scripts)\/|\.(?:test|spec)\.[\w]+$|\.d\.ts$/;
const webSources = tree.map(rel).filter((r) => r.startsWith(`${WEB}/`) && SOURCE.test(r) && !NOT_APP.test(r.slice(WEB.length + 1)));
const facts = new Map(webSources.map((r) => [r, moduleFacts(read(r), r)]));

function resolveImport(from: string, spec: string): string | undefined {
  let base: string;
  if (spec.startsWith('@/')) base = posix.join(WEB, spec.slice(2));
  else if (spec.startsWith('.')) base = posix.normalize(posix.join(dirname(from), spec));
  else return undefined;
  for (const cand of [base, ...['.ts', '.tsx', '.js', '.jsx', '.mjs'].map((e) => base + e), ...['ts', 'tsx', 'js'].map((e) => `${base}/index.${e}`)]) {
    if (facts.has(cand)) return cand;
  }
  return undefined;
}

/** Names a module's function reads without inlining, through the functions it calls, in its module or imported. */
function namesReadBy(file: string, fn: string, seen = new Set<string>()): Set<string> {
  const key = `${file}#${fn}`;
  const out = new Set<string>();
  if (seen.has(key)) return out;
  seen.add(key);
  const f = facts.get(file);
  if (!f) return out;
  const imp = f.imports.get(fn);
  if (imp) {
    const target = resolveImport(file, imp.from);
    if (target) for (const n of namesReadBy(target, imp.name, seen)) out.add(n);
    return out;
  }
  for (const raw of f.reads.get(fn) ?? []) {
    if (raw.startsWith('@import:')) {
      // a constant imported from another module
      const local = raw.slice('@import:'.length);
      const i = f.imports.get(local)!;
      const target = resolveImport(file, i.from);
      const value = target ? facts.get(target)!.stringConsts.get(i.name) : undefined;
      if (value) out.add(value);
    } else out.add(raw);
  }
  for (const callee of f.calls.get(fn) ?? []) if (callee !== fn) for (const n of namesReadBy(file, callee, seen)) out.add(n);
  return out;
}

const SERVER_ENTRY = /^apps\/web\/(?:src\/)?app\/(?:.*\/)?(?:layout|page|template|default|route)\.(?:ts|tsx|js|jsx)$/;

/** NEXT_PUBLIC_ name -> server-rendered files that read it at request time and serve it. */
const servedAtRunTime = new Map<string, string[]>();
for (const [file, f] of facts) {
  if (!SERVER_ENTRY.test(file) || f.client || !f.requestTime) continue;
  const names = new Set<string>();
  for (const fn of f.envCalls) for (const n of namesReadBy(file, fn)) names.add(n);
  // reads in the page's own functions (a destructuring of process.env, a lookup through a constant)
  for (const owner of f.reads.keys()) for (const n of namesReadBy(file, owner)) names.add(n);
  for (const n of names) {
    if (!n.startsWith(PREFIX)) continue;
    if (!servedAtRunTime.has(n)) servedAtRunTime.set(n, []);
    servedAtRunTime.get(n)!.push(file);
  }
}

// ---------------------------------------------------------------------------
// The compose files

interface WebService {
  file: string;
  service: string;
  image?: string; // resolved image reference
  dockerfile?: WebDockerfile; // the Dockerfile it builds, or the one the tree builds its image from
  context?: string;
  builds: boolean;
  buildArgs: Set<string>;
  runtime: Map<string, string>; // NEXT_PUBLIC_ name -> where the service is given it
}

const parsed = composeFiles.map((file) => ({ file, doc: (load(read(file)) ?? {}) as Obj }));
const varsOf = new Map(parsed.map(({ file }) => {
  const vars: Record<string, string> = {};
  for (const e of envFilesBeside(file)) Object.assign(vars, parseEnvFile(read(e)));
  return [file, vars] as const;
}));

function buildOf(file: string, svc: Obj): { context: string; dockerfile: string } | null {
  const b = svc.build;
  if (!b) return null;
  const vars = varsOf.get(file)!;
  const ctxRaw = typeof b === 'string' ? b : b.context ?? '.';
  const context = posix.normalize(posix.join(dirname(file), interpolate(String(ctxRaw), vars) ?? String(ctxRaw)));
  const dfRaw = typeof b === 'object' && b.dockerfile ? String(b.dockerfile) : 'Dockerfile';
  return { context, dockerfile: posix.normalize(posix.join(context, interpolate(dfRaw, vars) ?? dfRaw)) };
}

function argNames(svc: Obj): Set<string> {
  const args = svc.build && typeof svc.build === 'object' ? svc.build.args : undefined;
  const out = new Set<string>();
  if (Array.isArray(args)) for (const a of args) out.add(String(a).split('=')[0].trim());
  else if (args && typeof args === 'object') for (const k of Object.keys(args)) out.add(k);
  return out;
}

/** NEXT_PUBLIC_ names a service is given at run time, with where. */
function runtimeNames(file: string, svc: Obj): Map<string, string> {
  const out = new Map<string, string>();
  const env = svc.environment;
  if (Array.isArray(env)) {
    for (const e of env) {
      const k = String(e).split('=')[0].trim();
      if (k.startsWith(PREFIX)) out.set(k, 'environment');
    }
  } else if (env && typeof env === 'object') {
    for (const k of Object.keys(env)) if (k.startsWith(PREFIX)) out.set(k, 'environment');
  }
  const files = svc.env_file === undefined ? [] : Array.isArray(svc.env_file) ? svc.env_file : [svc.env_file];
  for (const ef of files) {
    const p = typeof ef === 'object' && ef ? String(ef.path) : String(ef);
    const path = posix.normalize(posix.join(dirname(file), p));
    // A .env the tree does not ship is made from the env files shipped beside the compose file.
    const sources = exists(path) ? [path] : envFilesBeside(file);
    for (const s of sources) for (const k of Object.keys(parseEnvFile(read(s)))) if (k.startsWith(PREFIX)) out.set(k, `env_file ${s}`);
  }
  return out;
}

// Image repositories the tree builds from a web Dockerfile.
const webImages = new Map<string, { dockerfile: WebDockerfile; context: string }>();
for (const { file, doc } of parsed) {
  for (const svc of Object.values((doc.services ?? {}) as Obj)) {
    const b = buildOf(file, svc ?? {});
    const df = b && webDockerfile(b.dockerfile);
    const image = svc?.image ? interpolate(String(svc.image), varsOf.get(file)!) : undefined;
    if (df && image) webImages.set(imageRepo(image), { dockerfile: df, context: b!.context });
  }
}

const services: WebService[] = [];
const unresolvedImages: string[] = [];
const unrecognised: string[] = [];
for (const { file, doc } of parsed) {
  for (const [service, raw] of Object.entries((doc.services ?? {}) as Obj)) {
    const svc = (raw ?? {}) as Obj;
    const b = buildOf(file, svc);
    const image = svc.image ? interpolate(String(svc.image), varsOf.get(file)!) : undefined;
    if (svc.image && image === undefined) unresolvedImages.push(`${file} ${service}: ${svc.image}`);
    let dockerfile = b ? webDockerfile(b.dockerfile) ?? undefined : undefined;
    let context = b?.context;
    if (!b && image && webImages.has(imageRepo(image))) ({ dockerfile, context } = webImages.get(imageRepo(image))!);
    const runtime = runtimeNames(file, svc);
    if (!dockerfile) {
      if (runtime.size > 0) unrecognised.push(`${file} ${service}: ${[...runtime.keys()].join(', ')} (image ${svc.image ?? 'none'}, build ${b?.dockerfile ?? 'none'})`);
      continue;
    }
    services.push({ file, service, image, dockerfile, context, builds: !!b, buildArgs: argNames(svc), runtime });
  }
}

// ---------------------------------------------------------------------------

interface Checked {
  file: string;
  service: string;
  variable: string;
  how: string;
}

const checked: Checked[] = [];
const found: Gap[] = [];
for (const s of services) {
  for (const [name, where] of s.runtime) {
    const df = s.dockerfile!;
    const viaBuild = s.builds && s.buildArgs.has(name) && declaresArgBeforeBuild(df, name);
    const pinned = !s.builds && !!s.image && /@sha256:[0-9a-f]+$/.test(s.image);
    let how: string | undefined;
    if (viaBuild) how = `build arg declared in ${df.path} before the build`;
    else if (!pinned && entrypointRewrites(df, s.context!).has(name)) how = `entrypoint of ${df.path} rewrites the built files`;
    else if (!pinned && servedAtRunTime.has(name)) how = `read at request time by ${servedAtRunTime.get(name)!.join(', ')}`;
    checked.push({ file: s.file, service: s.service, variable: name, how: how ?? 'gap' });
    if (how) continue;
    const parts: string[] = [`given in ${where}`];
    if (!s.builds) parts.push(`no build section (image ${s.image})`);
    else if (!s.buildArgs.has(name)) parts.push('not passed under build.args');
    else parts.push(`${df.path} declares no ARG ${name} before the build`);
    parts.push(pinned ? 'the image is pinned by digest, so the tree\'s code is not shown to be its code' : 'the tree shows no run-time path to the browser');
    found.push({ file: s.file, service: s.service, variable: name, why: parts.join('; ') });
  }
}

const gapKey = (g: { file: string; service: string; variable: string }) => `${g.file} | ${g.service} | ${g.variable}`;

describe('NEXT_PUBLIC_ variables the compose files set at run time also reach the web app\'s build', () => {
  it('finds the web app\'s services in the compose files and checks at least one name', () => {
    console.log(`web services: ${services.map((s) => `${s.file} ${s.service}`).join('; ')}`);
    for (const c of checked) console.log(`  ${c.file} ${c.service} ${c.variable}: ${c.how}`);
    for (const f of ROOT_COMPOSE) {
      expect(composeFiles).toContain(f);
      expect(services.some((s) => s.file === f), `a web app service in ${f}`).toBe(true);
    }
    expect(webImages.size, 'an image the compose files build from a web Dockerfile').toBeGreaterThan(0);
    expect(checked.length).toBeGreaterThan(0);
  });

  it('passes over no service that is given a NEXT_PUBLIC_ variable, and resolves every image', () => {
    expect(unrecognised, 'services given NEXT_PUBLIC_ variables that are not recognised as the web app').toEqual([]);
    expect(unresolvedImages, 'images the env files beside the compose file do not resolve').toEqual([]);
  });

  it('tells inlined reads from run-time reads', () => {
    const f = moduleFacts(
      [
        'const A = "NEXT_PUBLIC_A";',
        'export function inlined() { return process.env.NEXT_PUBLIC_B ?? process.env["NEXT_PUBLIC_C"]; }',
        'export function constant(env: Record<string, string>) { return env[A]; }',
        'export function property(env: { NEXT_PUBLIC_D?: string }) { return env.NEXT_PUBLIC_D; }',
        'export function destructured() { const { NEXT_PUBLIC_E } = process.env; return NEXT_PUBLIC_E; }',
      ].join('\n'),
      'x.ts',
    );
    expect(f.reads.get('inlined')).toBeUndefined();
    expect([...(f.reads.get('constant') ?? [])]).toEqual(['NEXT_PUBLIC_A']);
    expect([...(f.reads.get('property') ?? [])]).toEqual(['NEXT_PUBLIC_D']);
    expect([...(f.reads.get('destructured') ?? [])]).toEqual(['NEXT_PUBLIC_E']);
  });

  it('the gaps are exactly the listed ones', () => {
    const listed = KNOWN_GAPS.map(gapKey);
    const unlisted = found.filter((g) => !listed.includes(gapKey(g))).map((g) => `${gapKey(g)}: ${g.why}`);
    expect(unlisted, 'NEXT_PUBLIC_ settings given to the web app at run time only').toEqual([]);
    const gone = KNOWN_GAPS.filter((g) => !found.some((f) => gapKey(f) === gapKey(g))).map(gapKey);
    expect(gone, 'listed gaps that no longer exist').toEqual([]);
  });
});
