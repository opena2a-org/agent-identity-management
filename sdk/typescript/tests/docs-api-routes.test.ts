import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every HTTP route README.md and the pages under docs/ show is one the backend
 * registers.
 *
 * A reader who copies `POST /api/v1/agents/:id/trust-score/recalculate` or a
 * curl command from the documents and gets a 404 has been told about a route
 * the server does not have. This is the API counterpart of the docs tests for
 * the SDK imports (docs-python-imports, docs-typescript-imports,
 * docs-java-imports).
 *
 * Documents: README.md and every tracked Markdown file under docs/. In each,
 * a logical line (a curl command's `\` continuations joined) gives a route
 * when it holds
 *
 *   - a method (GET, POST, PUT, PATCH, DELETE) followed by a path starting
 *     with /api/, with backticks, asterisks, a table's `|` or a host between
 *     them: `POST /api/v1/agents`, `| GET | /api/v1/tags |`;
 *   - a curl command with a URL whose path starts with /api/: its method is
 *     the one -X or --request names, else POST when it sends data, else GET.
 *
 * A host, a query string and a fragment are dropped; a trailing slash is
 * ignored.
 *
 * Route table: read as text, with no server and no database, from the
 * server's package, the non-test .go files of apps/backend/cmd/server. The
 * reader follows the router values through the source: `fiber.New()` is the
 * root, `x := y.Group("/p")` adds a prefix, a package function given a router
 * takes the prefixes of every caller's argument, a wrapper type with its own
 * Get/Post methods (bindAgentRoutes, holdAgentRoutes) keeps its group's
 * prefix, and string constants are evaluated. The SDK routes, mounted in a
 * loop over sdkAPIRouteTable, are read from that table. A registration whose
 * prefix or path cannot be resolved is printed by name and file:line.
 *
 * Matching: a parameter segment of a route (`:id`, `:id?`) matches any doc
 * segment, a `*` or `+` matches the rest; a placeholder in the docs (`:id`,
 * `{id}`, `<id>`, `$ID`, `${ID}`, `{{id}}`) matches only a parameter. A
 * sample value (an id, a name) matches a parameter or the same literal.
 *
 * KNOWN_GAPS lists the routes the documents showed and the backend did not
 * register when this test was added, each with its file and a reason. An
 * unlisted gap fails, and so does a listed one that is no longer a gap (the
 * route is registered now, or the document no longer shows it), so the list
 * only shrinks.
 */

/** A route a document shows that the backend does not register. Remove the entry when it is mended. */
interface Gap {
  file: string;
  /** Method and path as the document shows them, host and query dropped: `GET /api/v1/x/:id`. */
  route: string;
  reason: string;
}

/**
 * The routes to mend (or, for another service's route, to tell apart from
 * the backend's), each with its file and reason. The documents' other routes
 * were registered when this test was added.
 */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'docs/testing/release-smoke.md',
    route: 'GET /api/health',
    reason: "Grafana's readiness probe in the smoke stack's table, not an AIM backend route; the page does not say whose path it is",
  },
];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const SERVER_DIR = join(REPO_ROOT, 'apps', 'backend', 'cmd', 'server');
const SERVER_DIR_REL = 'apps/backend/cmd/server';

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'] as const;

// --- The route table, read from the Go source ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
  file: string;
  line: number;
}

interface Unresolved {
  file: string;
  line: number;
  func: string;
  call: string;
  why: string;
}

interface GoFunc {
  file: string;
  /** The function's name, or Type.method for a method. */
  name: string;
  receiverType: string | null;
  params: { name: string; type: string }[];
  results: string;
  body: string;
  /** Offset of the body in the file's text, for line numbers. */
  bodyAt: number;
  text: string;
}

/** The source with every comment blanked to spaces; strings, runes and newlines kept. */
function blankComments(src: string): string {
  const out = src.split('');
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c && src[i] !== '\n') i += src[i] === '\\' ? 2 : 1;
      i++;
    } else if (c === '`') {
      i = src.indexOf('`', i + 1);
      i = i < 0 ? src.length : i + 1;
    } else if (c === '/' && src[i + 1] === '/') {
      while (i < src.length && src[i] !== '\n') out[i++] = ' ';
    } else if (c === '/' && src[i + 1] === '*') {
      const end = src.indexOf('*/', i + 2);
      const stop = end < 0 ? src.length : end + 2;
      for (; i < stop; i++) if (src[i] !== '\n') out[i] = ' ';
    } else {
      i++;
    }
  }
  return out.join('');
}

/** Index just past the bracket that closes the one at `open`, skipping strings and runes. */
function closeOf(text: string, open: number): number {
  const pairs: Record<string, string> = { '(': ')', '{': '}', '[': ']' };
  const stack: string[] = [];
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '`') {
      i = text.indexOf('`', i + 1);
      if (i < 0) return text.length;
    } else if (pairs[c]) {
      stack.push(pairs[c]);
    } else if (c === ')' || c === '}' || c === ']') {
      stack.pop();
      if (stack.length === 0) return i + 1;
    }
  }
  return text.length;
}

/** The top-level comma-separated pieces of an argument list's inside. */
function splitTop(text: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"' || c === "'") {
      i++;
      while (i < text.length && text[i] !== c && text[i] !== '\n') i += text[i] === '\\' ? 2 : 1;
    } else if (c === '`') {
      i = text.indexOf('`', i + 1);
      if (i < 0) break;
    } else if ('({['.includes(c)) depth++;
    else if (')}]'.includes(c)) depth--;
    else if (c === ',' && depth === 0) {
      out.push(text.slice(start, i).trim());
      start = i + 1;
    }
  }
  const last = text.slice(start).trim();
  if (last) out.push(last);
  return out;
}

/** The arguments of the call whose `(` is at `open`. */
function callArgs(text: string, open: number): string[] {
  return splitTop(text.slice(open + 1, closeOf(text, open) - 1));
}

function lineAt(text: string, at: number): number {
  let n = 1;
  for (let i = 0; i < at && i < text.length; i++) if (text[i] === '\n') n++;
  return n;
}

function goFunctions(file: string, text: string): GoFunc[] {
  const out: GoFunc[] = [];
  const head = /^func\s+(?:\(\s*\w+\s+\*?(\w+)\s*\)\s*)?(\w+)\s*\(/gm;
  for (let m = head.exec(text); m; m = head.exec(text)) {
    const open = m.index + m[0].length - 1;
    const paramsEnd = closeOf(text, open);
    let depth = 0;
    let bodyOpen = -1;
    for (let i = paramsEnd; i < text.length; i++) {
      if (text[i] === '(') depth++;
      else if (text[i] === ')') depth--;
      else if (text[i] === '{' && depth === 0) {
        bodyOpen = i;
        break;
      }
    }
    if (bodyOpen < 0) continue;
    const bodyEnd = closeOf(text, bodyOpen);
    const pieces = splitTop(text.slice(open + 1, paramsEnd - 1));
    const params: { name: string; type: string }[] = [];
    let pendingType = '';
    for (let k = pieces.length - 1; k >= 0; k--) {
      const p = pieces[k].match(/^(\w+)\s+(.+)$/);
      if (p) {
        pendingType = p[2].trim();
        params.unshift({ name: p[1], type: pendingType });
      } else {
        params.unshift({ name: pieces[k], type: pendingType });
      }
    }
    const receiverType = m[1] ?? null;
    out.push({
      file,
      name: receiverType ? `${receiverType}.${m[2]}` : m[2],
      receiverType,
      params,
      results: text.slice(paramsEnd, bodyOpen).trim(),
      body: text.slice(bodyOpen, bodyEnd),
      bodyAt: bodyOpen,
      text,
    });
  }
  return out;
}

const ROUTER_TYPE = /^(?:\*?fiber\.(?:App|Group)|fiber\.Router)$/;
const REGISTER_METHODS = ['Get', 'Post', 'Put', 'Patch', 'Delete', 'Head', 'Options', 'All', 'Add'];

/** The package's string constants, evaluated (a constant may concatenate others). */
function goStringConstants(texts: string[]): Map<string, string> {
  const raw = new Map<string, string>();
  const take = (body: string) => {
    for (const line of body.split('\n')) {
      const m = line.match(/^\s*(\w+)(?:\s+string)?\s*=\s*(.+?)\s*$/);
      if (m) raw.set(m[1], m[2]);
    }
  };
  for (const text of texts) {
    for (const m of text.matchAll(/^const\s*\(([\s\S]*?)^\)/gm)) take(m[1]);
    for (const m of text.matchAll(/^const\s+(\w+(?:\s+string)?\s*=.*)$/gm)) take(m[1]);
  }
  const out = new Map<string, string>();
  for (let changed = true; changed; ) {
    changed = false;
    for (const [name, expr] of raw) {
      if (out.has(name)) continue;
      const v = evalString(expr, out);
      if (v !== null) {
        out.set(name, v);
        changed = true;
      }
    }
  }
  return out;
}

/** A Go string expression of literals and known constants joined by +, or null. */
function evalString(expr: string, consts: Map<string, string>): string | null {
  let out = '';
  for (const part of expr.split('+').map((p) => p.trim())) {
    let m: RegExpMatchArray | null;
    if ((m = part.match(/^"((?:[^"\\]|\\.)*)"$/))) out += m[1].replace(/\\(.)/g, '$1');
    else if ((m = part.match(/^`([^`]*)`$/))) out += m[1];
    else if (consts.has(part)) out += consts.get(part)!;
    else return null;
  }
  return out;
}

/**
 * Table-driven registrations: a function that mounts routes in a loop over a
 * table; the table function's entries give each method and path, with the
 * base path in front.
 */
const TABLE_DRIVEN = [{ registrar: 'mountSDKAPIRoutes', table: 'sdkAPIRouteTable', base: 'sdkAPIBasePath' }];

interface RouteTable {
  routes: Registration[];
  unresolved: Unresolved[];
}

/** The routes the Go package in `dir` registers, read as text. */
function readRouteTable(dir: string = SERVER_DIR, dirRel: string = SERVER_DIR_REL): RouteTable {
  const files = readdirSync(dir)
    .filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))
    .sort();
  return routeTableFrom(new Map(files.map((f) => [`${dirRel}/${f}`, readFileSync(join(dir, f), 'utf8')])));
}

/** The routes a Go package registers, from its files' source keyed by path. */
function routeTableFrom(sources: Map<string, string>): RouteTable {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const consts = goStringConstants([...texts.values()]);
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const byName = new Map(funcs.filter((f) => !f.receiverType).map((f) => [f.name, f]));

  // A wrapper type: a type of the package with its own Get or Post method.
  const wrapperTypes = new Set(
    funcs.filter((f) => f.receiverType && /\.(Get|Post)$/.test(f.name)).map((f) => f.receiverType!),
  );
  const wrapperFactories = new Set(
    funcs.filter((f) => !f.receiverType && wrapperTypes.has(f.results)).map((f) => f.name),
  );
  const routerParamFuncs = funcs.filter((f) => !f.receiverType && f.params.some((p) => ROUTER_TYPE.test(p.type)));

  /** Prefixes each function's router parameters receive from its callers. */
  const paramPrefixes = new Map<string, Map<string, Set<string>>>();
  for (const f of routerParamFuncs) {
    paramPrefixes.set(f.name, new Map(f.params.filter((p) => ROUTER_TYPE.test(p.type)).map((p) => [p.name, new Set<string>()])));
  }

  const join2 = (prefixes: Set<string>, path: string) => new Set([...prefixes].map((p) => p + path));

  /** The router variables of one function and their prefixes, as far as they resolve now. */
  const environment = (f: GoFunc, unresolved: Unresolved[] | null) => {
    const env = new Map<string, Set<string>>();
    for (const [name, set] of paramPrefixes.get(f.name) ?? []) env.set(name, new Set(set));
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*fiber\.New\(/g)) env.set(m[1], new Set(['']));
    const assigns = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(/g)];
    const wrapped = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)].filter((m) => wrapperFactories.has(m[2]));
    const reported = new Set<number>();
    for (let changed = true; changed; ) {
      changed = false;
      for (const m of assigns) {
        const base = env.get(m[2]);
        if (!base || env.has(m[1])) continue;
        const arg = callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '';
        const path = evalString(arg, consts);
        if (path === null) {
          if (reported.has(m.index!)) continue;
          reported.add(m.index!);
          unresolved?.push({ file: f.file, line: lineAt(f.text, f.bodyAt + m.index!), func: f.name, call: `${m[1]} := ${m[2]}.Group(${arg})`, why: 'the group prefix is not a constant string' });
          continue;
        }
        env.set(m[1], join2(base, path));
        changed = true;
      }
      for (const m of wrapped) {
        if (env.has(m[1])) continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        const router = args.find((a) => env.has(a));
        if (router) {
          env.set(m[1], new Set(env.get(router)!));
          changed = true;
        }
      }
    }
    return env;
  };

  // Propagate the prefixes from callers to router parameters until nothing changes.
  for (let changed = true; changed; ) {
    changed = false;
    for (const f of funcs) {
      const env = environment(f, null);
      for (const g of routerParamFuncs) {
        if (g === f) continue;
        for (const m of f.body.matchAll(new RegExp(`(?<![.\\w])${g.name}\\(`, 'g'))) {
          const args = callArgs(f.body, m.index! + m[0].length - 1);
          g.params.forEach((p, i) => {
            if (!ROUTER_TYPE.test(p.type)) return;
            const from = env.get((args[i] ?? '').trim());
            const to = paramPrefixes.get(g.name)!.get(p.name)!;
            for (const prefix of from ?? []) {
              if (!to.has(prefix)) {
                to.add(prefix);
                changed = true;
              }
            }
          });
        }
      }
    }
  }

  const routes: Registration[] = [];
  const unresolved: Unresolved[] = [];
  const tableRegistrars = new Map(TABLE_DRIVEN.map((t) => [t.registrar, t]));
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');

  for (const f of funcs) {
    const env = environment(f, unresolved);
    const table = tableRegistrars.get(f.name);
    let tableRead = false;
    for (const m of f.body.matchAll(callRe)) {
      const receiver = m[1];
      const method = m[2];
      const open = m.index! + m[0].length - 1;
      const args = callArgs(f.body, open);
      const line = lineAt(f.text, f.bodyAt + m.index!);
      const call = `${receiver}.${method}(${args.slice(0, method === 'Add' ? 2 : 1).join(', ')}, …)`;
      const pathArg = (method === 'Add' ? args[1] : args[0]) ?? '';
      const path = evalString(pathArg, consts);
      const prefixes = env.get(receiver);

      if (!prefixes) {
        // A forwarding call inside a wrapper type's method: its routes are read where the wrapper is used.
        if (f.receiverType && wrapperTypes.has(f.receiverType)) continue;
        // Not a router we know: a header read, an HTTP client. Report it only if it looks like a route.
        if (path !== null && path.startsWith('/')) {
          unresolved.push({ file: f.file, line, func: f.name, call, why: `${receiver} is not a router the reader could follow` });
        }
        continue;
      }
      if (prefixes.size === 0) {
        unresolved.push({ file: f.file, line, func: f.name, call, why: `no caller passes ${receiver} a router with a known prefix` });
        continue;
      }
      let methods: string[];
      if (method === 'Add') {
        const list = (args[0] ?? '').match(/^\[\]string\{(.*)\}$/s);
        const names = list ? splitTop(list[1]).map((a) => (a.match(/^http\.Method(\w+)$/) ? a.slice(11).toUpperCase() : evalString(a, consts))) : null;
        if (!names || names.some((n) => n === null)) {
          unresolved.push({ file: f.file, line, func: f.name, call, why: 'the methods are not constant' });
          continue;
        }
        methods = names as string[];
      } else {
        methods = [method.toUpperCase()];
      }
      if (path === null) {
        if (table) {
          tableRead = true;
          continue;
        }
        unresolved.push({ file: f.file, line, func: f.name, call, why: 'the path is not a constant string' });
        continue;
      }
      for (const prefix of prefixes) {
        for (const verb of methods) routes.push({ method: verb, path: prefix + path, file: f.file, line });
      }
    }

    if (table && tableRead) {
      const tableFunc = byName.get(table.table);
      const base = consts.get(table.base);
      const prefixes = [...(paramPrefixes.get(f.name)?.values() ?? [])].flatMap((s) => [...s]);
      if (!tableFunc || base === undefined || prefixes.length === 0) {
        unresolved.push({ file: f.file, line: lineAt(f.text, f.bodyAt), func: f.name, call: `${table.table}()`, why: 'the route table, its base path or its router could not be read' });
        continue;
      }
      const entries = [...tableFunc.body.matchAll(/Method:\s*http\.Method(\w+)\s*,\s*Path:\s*([^,}\n]+)/g)];
      const methodCount = [...tableFunc.body.matchAll(/\bMethod:/g)].length;
      if (entries.length !== methodCount) {
        unresolved.push({ file: tableFunc.file, line: lineAt(tableFunc.text, tableFunc.bodyAt), func: tableFunc.name, call: `${table.table}()`, why: `${methodCount - entries.length} of its ${methodCount} entries are not written as Method: http.MethodX, Path: …` });
      }
      for (const e of entries) {
        const line = lineAt(tableFunc.text, tableFunc.bodyAt + e.index!);
        const path = evalString(e[2].trim(), consts);
        if (path === null) {
          unresolved.push({ file: tableFunc.file, line, func: tableFunc.name, call: `Path: ${e[2].trim()}`, why: 'the path is not a constant string' });
          continue;
        }
        for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, file: tableFunc.file, line });
      }
    }
  }
  return { routes, unresolved };
}

// --- The routes the documents show ---

interface DocRoute {
  file: string;
  line: number;
  method: string;
  /** The path with host, query and fragment dropped and no trailing slash. */
  path: string;
}

const PATH = String.raw`\/api\/(?:[A-Za-z0-9_.~{}$:%-]|<[A-Za-z0-9_-]+>|\/)*`;
const HOST = String.raw`(?:https?:\/\/[^\s\/\x60'"]+|\$\{?\w+\}?|localhost:\d+)`;
const METHOD_PATH = new RegExp(String.raw`\b(${METHODS.join('|')})\b[\x60*\s|]*(?:${HOST})?(${PATH})`, 'g');
const CURL_URL = new RegExp(`${HOST}(${PATH})`, 'g');
const CURL_METHOD = new RegExp(String.raw`(?:\s-X\s*|\s--request[\s=])['"]?(${METHODS.join('|')})\b`);
const CURL_DATA = /\s(?:-d|--data(?:-raw|-binary|-urlencode)?|-F|--form|--json)[\s=]/;

function cleanPath(p: string): string {
  return p.replace(/[.,;:]+$/, '').replace(/\/+$/, '');
}

/** The routes a Markdown document shows, with the line each starts on. */
function docRoutes(file: string, markdown: string): DocRoute[] {
  const out: DocRoute[] = [];
  const lines = markdown.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const start = i;
    let line = lines[i];
    while (/\\\s*$/.test(line) && i + 1 < lines.length) line = line.replace(/\\\s*$/, ' ') + lines[++i];

    const seen = new Set<string>();
    const add = (method: string, raw: string, at: number) => {
      const path = cleanPath(raw);
      if (path === '/api' || path === '/api/v1') return;
      const key = `${at}\0${method}\0${path}`;
      if (seen.has(key)) return;
      seen.add(key);
      out.push({ file, line: start + 1, method, path });
    };
    const covered = new Set<number>();
    for (const m of line.matchAll(METHOD_PATH)) {
      const at = m.index! + m[0].length - m[2].length;
      covered.add(at);
      add(m[1], m[2], at);
    }
    const curl = line.search(/(?<![\w-])curl\s/);
    if (curl >= 0) {
      const command = line.slice(curl);
      const named = command.match(CURL_METHOD);
      const method = named ? named[1] : CURL_DATA.test(command) ? 'POST' : 'GET';
      for (const m of command.matchAll(CURL_URL)) {
        const at = curl + m.index! + m[0].length - m[1].length;
        if (!covered.has(at)) add(method, m[1], at);
      }
    }
  }
  return out;
}

// --- Matching ---

const DOC_PLACEHOLDER = /^(?:\{.*\}|<[^>]+>|:\w+|\$\{?\w+\}?)$/;

function segments(path: string): string[] {
  return path.replace(/\/+$/, '').split('/');
}

function routeMatches(route: string[], doc: string[]): boolean {
  for (let i = 0; i < route.length; i++) {
    const r = route[i];
    if (r === '*') return doc.length >= i;
    if (r === '+') return doc.length > i && doc[i] !== '';
    if (i >= doc.length) return r.startsWith(':') && r.endsWith('?') && i === route.length - 1;
    const d = doc[i];
    if (r.startsWith(':')) {
      if (d === '') return false;
      continue;
    }
    if (DOC_PLACEHOLDER.test(d) || r !== d) return false;
  }
  return route.length === doc.length;
}

/** Whether the table registers the method and path a document shows. */
function isRegistered(routes: readonly Registration[], method: string, path: string): boolean {
  const want = segments(path);
  return routes.some((r) => (r.method === method || r.method === 'ALL') && routeMatches(segments(r.path), want));
}

const routeOf = (d: { method: string; path: string }) => `${d.method} ${d.path}`;
const keyOf = (file: string, route: string) => `${file}\0${route}`;

/** The gaps among the documents' routes, and how they compare with the list. */
function checkGaps(found: readonly DocRoute[], routes: readonly Registration[], gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route)));
  const shown = new Set(found.map((d) => keyOf(d.file, routeOf(d))));
  const missing = new Map<string, DocRoute>();
  for (const d of found) {
    if (!isRegistered(routes, d.method, d.path)) {
      const key = keyOf(d.file, routeOf(d));
      if (!missing.has(key)) missing.set(key, d);
    }
  }
  return {
    gaps: [...missing.values()],
    unlisted: [...missing.entries()].filter(([k]) => !listed.has(k)).map(([, d]) => `${d.file}:${d.line} ${routeOf(d)}`),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route)))
      .map((g) => `${g.file} ${g.route}` + (shown.has(keyOf(g.file, g.route)) ? ' (now registered)' : ' (no longer in the document)')),
  };
}

function documents(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'README.md', 'docs/*.md', 'docs/**/*.md'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p === 'README.md' || (p.startsWith('docs/') && p.endsWith('.md')))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

describe('HTTP routes in README.md and docs/', () => {
  const table = readRouteTable();
  const files = documents();
  const found = files.flatMap((f) => docRoutes(f, readFileSync(join(REPO_ROOT, f), 'utf8')));

  it('reads the route table from the backend source and prints what it could not resolve', () => {
    for (const u of table.unresolved) {
      console.log(`unresolved registration: ${u.file}:${u.line} in ${u.func}: ${u.call} (${u.why})`);
    }
    console.log(`route table: ${table.routes.length} registrations read, ${table.unresolved.length} unresolved`);
    expect(table.routes.length).toBeGreaterThan(200);
    // Spot checks across the ways routes are registered: a nested group, a
    // wrapper over a group, a function given the /api/v1 router, the bare
    // app, and the SDK table.
    expect(isRegistered(table.routes, 'GET', '/api/v1/agents/:id')).toBe(true);
    expect(isRegistered(table.routes, 'POST', '/api/v1/agents/:id/trust-score/recalculate')).toBe(true);
    expect(isRegistered(table.routes, 'GET', '/api/v1/pam/tiers')).toBe(true);
    expect(isRegistered(table.routes, 'POST', '/api/v1/onboarding/bootstrap-tokens/exchange')).toBe(true);
    expect(isRegistered(table.routes, 'GET', '/api/v1/status')).toBe(true);
    expect(isRegistered(table.routes, 'POST', '/api/v1/sdk-api/agents/:id/heartbeat')).toBe(true);
  });

  it('resolves groups, constants and router parameters, and reports what it cannot resolve', () => {
    const src = [
      'package main',
      'const base = "/api/v1"',
      'const (',
      '\tpingPath = "/ping"',
      ')',
      'func main() {',
      '\tapp := fiber.New()',
      '\tv1 := app.Group(base)',
      '\tmount(v1)',
      '\t// v1.Get("/commented-out", h)',
      '\tv1.Get(dynamicPath(), h)',
      '\tx := app.Group(prefixFromEnv)',
      '}',
      'func mount(r fiber.Router) {',
      '\tg := r.Group("/things")',
      '\tg.Get("/:id", h)',
      '\tr.Post(pingPath, h)',
      '\tr.Add([]string{http.MethodPut}, "/items/:id", h)',
      '}',
      'func orphan(r fiber.Router) {',
      '\tr.Delete("/never", h)',
      '}',
    ].join('\n');
    const { routes, unresolved } = routeTableFrom(new Map([['main.go', src]]));
    expect(routes.map((r) => `${r.method} ${r.path}`).sort()).toEqual([
      'GET /api/v1/things/:id',
      'POST /api/v1/ping',
      'PUT /api/v1/items/:id',
    ]);
    expect(unresolved.map((u) => `${u.func}: ${u.call}`).sort()).toEqual([
      'main: v1.Get(dynamicPath(), …)',
      'main: x := app.Group(prefixFromEnv)',
      'orphan: r.Delete("/never", …)',
    ]);
  });

  it('finds routes in README.md and the pages under docs/', () => {
    expect(files).toContain('README.md');
    expect(files.some((f) => f.startsWith('docs/'))).toBe(true);
    expect(found.length).toBeGreaterThan(100);
  });

  it('every route the documents show is registered, apart from the listed gaps', () => {
    const { unlisted } = checkGaps(found, table.routes, KNOWN_GAPS);
    expect(unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(checkGaps(found, table.routes, KNOWN_GAPS).stale).toEqual([]);
  });

  it('a made-up route is reported as a gap', () => {
    const made = [{ file: 'x.md', line: 1, method: 'DELETE', path: '/api/v1/no-such-route' }];
    const result = checkGaps(made, table.routes, []);
    expect(result.gaps.map(routeOf)).toEqual(['DELETE /api/v1/no-such-route']);
    expect(result.unlisted).toEqual(['x.md:1 DELETE /api/v1/no-such-route']);
  });

  it('matches parameters by any name or a sample value, and a method only to its own route', () => {
    const r = table.routes;
    for (const p of ['/api/v1/agents/:id', '/api/v1/agents/{id}', '/api/v1/agents/<agent-id>', '/api/v1/agents/${AGENT_ID}', '/api/v1/agents/3f2a-77']) {
      expect(isRegistered(r, 'GET', p), p).toBe(true);
    }
    expect(isRegistered(r, 'PATCH', '/api/v1/agents/:id')).toBe(false);
    expect(isRegistered(r, 'GET', '/api/v1/{group}/:id')).toBe(false);
  });

  it('reads a method before a path, and the method and URL of a curl command', () => {
    const md = [
      'Call `POST /api/v1/agents/:id/verify` to verify.',
      '| GET | `/api/v1/tags?limit=5` |',
      'curl -s https://aim.example.com/api/v1/agents/abc/ \\',
      '  -H "Authorization: Bearer $T"',
      'curl -X DELETE "$AIM_URL/api/v1/webhooks/{id}"',
      "curl http://localhost:8080/api/v1/public/login -d '{}'",
      'The prefix /api/v1 is not a route, nor is api/v1/x without a method.',
    ].join('\n');
    expect(docRoutes('d.md', md).map((d) => [d.line, routeOf(d)])).toEqual([
      [1, 'POST /api/v1/agents/:id/verify'],
      [2, 'GET /api/v1/tags'],
      [3, 'GET /api/v1/agents/abc'],
      [5, 'DELETE /api/v1/webhooks/{id}'],
      [6, 'POST /api/v1/public/login'],
    ]);
  });

  it('fails an unlisted gap and a stale listing', () => {
    const one = [{ file: 'x.md', line: 3, method: 'GET', path: '/api/v1/nope' }];
    expect(checkGaps(one, table.routes, []).unlisted).toHaveLength(1);
    expect(checkGaps(one, table.routes, [{ file: 'x.md', route: 'GET /api/v1/nope', reason: 'test' }])).toMatchObject({ unlisted: [], stale: [] });
    const fine = [{ file: 'x.md', line: 3, method: 'GET', path: '/api/v1/agents' }];
    expect(checkGaps(fine, table.routes, [{ file: 'x.md', route: 'GET /api/v1/agents', reason: 'test' }]).stale).toEqual(['x.md GET /api/v1/agents (now registered)']);
  });
});
