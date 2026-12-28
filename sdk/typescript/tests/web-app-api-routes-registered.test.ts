import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';
import ts from 'typescript';

/**
 * Every AIM API route the web app's own code requests is a route the backend
 * registers.
 *
 * tests/source-dashboard-addresses.test.ts holds that the dashboard pages the
 * SDKs and the backend send a user to exist in the web app; this is the other
 * direction: what the dashboard asks of the server is something the server
 * has. A dashboard page that calls a route the server does not register fails
 * for the user in front of it.
 *
 * THE WEB APP'S ROUTES. The tracked TypeScript and JavaScript source under
 * apps/web is read with the TypeScript parser (nothing is built or run):
 * tests (tests/, __tests__/, *.test.*, *.spec.*, the vitest and playwright
 * set-up), scripts/ (the UX sweep and smoke drivers, which answer every
 * request from their own mocks), node_modules, build output (.next, out,
 * build, dist, coverage) and generated declarations (*.d.ts) are left out.
 * Every string literal, template literal and `+` concatenation of strings is
 * read as one text, each interpolated or concatenated part standing for one
 * path parameter. A route is a path in that text under /api/v1 that starts
 * the text or follows a host, a placeholder, a space or a quote (so
 * https://opena2a.org/docs/api/rest is no route); its query and fragment are
 * dropped, and so is a part joined straight onto the end of the last written
 * segment (`/api/v1/a2a/tasks${query}`, where the code builds the query
 * string); a part anywhere else in a segment makes the segment a parameter.
 * A path that ends in / is a prefix the code matches against, and a
 * path with * is a proxy pattern (next.config.ts); neither is a request.
 * Comments and JSX text are not read.
 *
 * THE METHOD. Where the code shows the method, the backend must register that
 * method: a method word just before the path in the same text
 * ("POST /api/v1/agents/:id/verify", `curl -X GET "${apiUrl}/api/v1/..."`),
 * a `method: "X"` in the options object passed beside the path
 * (request(path, { method: "POST" }), fetch(url, { method: "PATCH" })), or a
 * `method: "X"` beside a `path:` in the same object (lib/api-documentation.ts).
 * A request call that names no method sends a GET (request(path), fetch(url),
 * or options with no `method` and nothing spread in), so the backend must
 * register GET. A path held in a variable takes the method of the request
 * calls of the same function that are passed the variable, where they agree.
 * Where none shows, any method the backend registers for the path will do.
 *
 * THE BACKEND'S ROUTES are read from the Go source of apps/backend/cmd/server,
 * the package that mounts every route the server serves, as
 * tests/root-markdown-http-routes.test.ts reads them; that reader is repeated
 * here (the file exports nothing, and importing a test file would run its
 * tests a second time). A path parameter of the web app matches a :param, an
 * optional :param? or a wildcard of the backend; a written segment must be
 * equal.
 *
 * KNOWN_GAPS lists the routes the web app requests and the backend does not
 * register today, each with the web app's file and the route. The web app and
 * the backend are left as they are; the list is the hand-over. An unlisted gap
 * fails, and so does a listed one that is no longer a gap.
 */

/** A route the web app requests that the backend does not register. Remove the entry when it is mended. */
interface Gap {
  /** The web app's file, relative to the repository's root. */
  file: string;
  /** Method and path as the web app shows them (ANY where it shows no method); every parameter is written :param. */
  route: string;
  reason: string;
}

/** Routes the web app requests today that the backend does not register. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/mcp-servers/:param/rotate-credentials',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/mcp-servers/:param/health',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/mcp-servers/:param/logs',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/mcp-servers/:param/suspend',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/mcp-servers/:param/reactivate',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/mcp-servers/:param/credentials',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/api-keys/:param/usage',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/detection/scan',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/detection/history',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/detection/auto-register',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/detection/unregistered',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/sdk-tokens',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/sdk-tokens',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'DELETE /api/v1/sdk-tokens/:param',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/sdk/docs',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/alerts/unacknowledged',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'DELETE /api/v1/admin/alerts/:param',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/security/scan',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/security/reports',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/security-policies/:param/violations',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/users/:param',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/admin/users/:param/reset-password',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/compliance',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/compliance/audit-logs',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/compliance/access-reviews',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/compliance/data-retention',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/admin/compliance/export',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/compliance/violations',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/admin/compliance/certifications',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/admin/compliance/automated-check',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/sdk-api/agents',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/sdk-api/agents/:param/capabilities',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/sdk-api/agents/:param/alerts',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/sdk-api/agents/:param/activities',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/analytics/trust-scores',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'GET /api/v1/analytics/agents/summary',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api-documentation.ts',
    route: 'POST /api/v1/analytics/reports/generate',
    reason: 'the API reference page lists it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'GET /api/v1/oauth/:param/login',
    reason: 'the /api/v1/oauth group of the backend registers only /token and the device grant',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'GET /api/v1/verifications',
    reason: 'the backend registers the path only for POST; the list is GET /api/v1/admin/verifications/pending',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'POST /api/v1/verifications/:param/approve',
    reason: 'the backend registers it only as POST /api/v1/admin/verifications/:id/approve',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'POST /api/v1/verifications/:param/deny',
    reason: 'the backend registers it only as POST /api/v1/admin/verifications/:id/deny',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'POST /api/v1/agents/:param/detection/report',
    reason: 'the dashboard API client requests it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'GET /api/v1/compliance/data-retention',
    reason: 'the dashboard API client requests it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'GET /api/v1/compliance/violations',
    reason: 'the dashboard API client requests it; the backend registers no such route',
  },
  {
    file: 'apps/web/lib/api.ts',
    route: 'POST /api/v1/compliance/remediate/:param',
    reason: 'the dashboard API client requests it; the backend registers no such route',
  },
];

const SDK_ROOT = join(__dirname, '..');
const REPO_ROOT = join(SDK_ROOT, '..', '..');
const SERVER_DIR = join(REPO_ROOT, 'apps', 'backend', 'cmd', 'server');
const SERVER_DIR_REL = 'apps/backend/cmd/server';

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'] as const;

// --- The route table, read from the Go source (as in tests/docs-api-routes.test.ts) ---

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


// --- The routes the web app requests ---

interface WebRoute {
  file: string;
  /** The line (1-based) the text holding the route starts on. */
  line: number;
  /** Upper-case method, or ANY where the code shows none. */
  method: string;
  /** The path, query and fragment dropped, every parameter written :param. */
  path: string;
}

/** Stands for one interpolated or concatenated part of a text. */
const HOLE = '\uE000';

/** The characters a path is written with (a placeholder may be :x, {x} or <x>). */
const PATH_CHARS = /[A-Za-z0-9_.~:{}<>%*\uE000/-]/;
const METHOD_BEFORE = new RegExp(String.raw`\b(${METHODS.join('|')})\b[\s"'\x60]*(?:https?:\/\/[^\s\/"'\x60]+|localhost:\d+|\uE000)?$`);
const HOST_BEFORE = /(?:https?:\/\/[^\s/"'`]+|localhost:\d+)$/;
const PLACEHOLDER_SEGMENT = /^(?::\w+\??|\{[^}]*\}|<[^>]+>)$/;

/** The paths under /api/v1 a text holds, with the method the text shows before each. */
function pathsIn(text: string): { path: string; method: string | null }[] {
  const out: { path: string; method: string | null }[] = [];
  for (let at = text.indexOf('/api/v1'); at >= 0; at = text.indexOf('/api/v1', at + 1)) {
    const before = text.slice(0, at);
    const prev = before.slice(-1);
    if (!(before === '' || /[\s"'`(=\uE000]/.test(prev) || HOST_BEFORE.test(before))) continue;
    let end = at;
    while (end < text.length && PATH_CHARS.test(text[end])) end++;
    let raw = text.slice(at, end).replace(/[.,;:]+$/, '');
    if (raw.includes('*') || raw.endsWith('/') || raw === '/api/v1') continue;
    // A part joined straight onto the last written segment (`/agents${query}`) is a query the code built, not a segment.
    raw = raw.replace(/([^/\uE000])\uE000+$/, '$1');
    raw = raw
      .split('/')
      .map((s) => (s.includes(HOLE) || PLACEHOLDER_SEGMENT.test(s) ? ':param' : s))
      .join('/');
    if (!/^\/api\/v1\//.test(raw)) continue;
    const m = before.match(METHOD_BEFORE);
    out.push({ path: raw, method: m ? m[1] : null });
  }
  return out;
}

/** The name of a property, when it is written plainly. */
function propName(name: ts.PropertyName): string | null {
  return ts.isIdentifier(name) || ts.isStringLiteral(name) ? name.text : null;
}

/** The string a `method` property of an object literal holds, upper-cased, or null. */
function methodProperty(obj: ts.ObjectLiteralExpression): string | null {
  for (const p of obj.properties) {
    if (ts.isPropertyAssignment(p) && propName(p.name) === 'method') {
      const v = p.initializer;
      if (ts.isStringLiteral(v) || ts.isNoSubstitutionTemplateLiteral(v)) return v.text.toUpperCase();
    }
  }
  return null;
}

/** Whether a call sends a request: the client's request helper (request(path, options)) or fetch(url, options). */
function isRequestCall(call: ts.CallExpression): boolean {
  const callee = call.expression;
  const name = ts.isIdentifier(callee) ? callee.text : ts.isPropertyAccessExpression(callee) ? callee.name.text : null;
  return name === 'request' || name === 'fetch';
}

/** The method a call shows for the path it is passed: its options' `method`, or GET where a request call names none. */
function methodOfCall(call: ts.CallExpression): string | null {
  const options = call.arguments[1];
  if (options && ts.isObjectLiteralExpression(options)) {
    const shown = methodProperty(options);
    if (shown !== null) return shown;
    // A `method` not written as a string, or options spread in, may set another method.
    const open = options.properties.some((p) => ts.isSpreadAssignment(p) || (p.name !== undefined && propName(p.name) === 'method'));
    return isRequestCall(call) && !open ? 'GET' : null;
  }
  return isRequestCall(call) && options === undefined ? 'GET' : null;
}

/** Whether an expression is the name, or a text one of whose parts is the name. */
function holdsName(expr: ts.Expression, name: string): boolean {
  if (ts.isIdentifier(expr)) return expr.text === name;
  if (ts.isParenthesizedExpression(expr) || ts.isAsExpression(expr)) return holdsName(expr.expression, name);
  if (ts.isTemplateExpression(expr)) return expr.templateSpans.some((s) => holdsName(s.expression, name));
  if (isPlus(expr)) return holdsName(expr.left, name) || holdsName(expr.right, name);
  return false;
}

/** The one method the request calls of a function show for a path held in a variable of it; null where none or more than one. */
function methodOfVariable(decl: ts.VariableDeclaration): string | null {
  if (!ts.isIdentifier(decl.name)) return null;
  const name = decl.name.text;
  let scope: ts.Node = decl;
  while (scope.parent && !ts.isFunctionLike(scope)) scope = scope.parent;
  if (!ts.isFunctionLike(scope)) return null;
  const shown = new Set<string | null>();
  const visit = (node: ts.Node) => {
    if (ts.isCallExpression(node) && isRequestCall(node) && node.arguments.length > 0 && holdsName(node.arguments[0], name)) {
      shown.add(methodOfCall(node));
    }
    ts.forEachChild(node, visit);
  };
  visit(scope);
  return shown.size === 1 ? [...shown][0] : null;
}

/**
 * The method the code beside a path's expression shows: the options of the call it is passed to (GET where a request
 * call names none), the request calls its variable is passed to, or its object's `method`.
 */
function methodBeside(expr: ts.Node): string | null {
  let node = expr;
  // A path that is one branch of a condition is used where the condition is.
  const wraps = (p: ts.Node) =>
    ts.isParenthesizedExpression(p) || ts.isAsExpression(p) || (ts.isConditionalExpression(p) && p.condition !== node);
  while (node.parent && wraps(node.parent)) node = node.parent;
  const parent = node.parent;
  if (parent && ts.isCallExpression(parent) && parent.arguments[0] === node) return methodOfCall(parent);
  if (parent && ts.isVariableDeclaration(parent) && parent.initializer === node) return methodOfVariable(parent);
  if (parent && ts.isPropertyAssignment(parent) && parent.initializer === node && ts.isObjectLiteralExpression(parent.parent)) {
    return methodProperty(parent.parent);
  }
  return null;
}

const isPlus = (n: ts.Node): n is ts.BinaryExpression =>
  ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.PlusToken;

/** A string expression as one text, each part that is not written out standing as HOLE; null when it holds no string. */
function flatten(node: ts.Expression, used: Set<ts.Node>): string | null {
  used.add(node);
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (ts.isTemplateExpression(node)) return node.head.text + node.templateSpans.map((s) => HOLE + s.literal.text).join('');
  if (ts.isParenthesizedExpression(node)) return flatten(node.expression, used);
  if (isPlus(node)) {
    const left = flatten(node.left, used);
    const right = flatten(node.right, used);
    if (left === null && right === null) return null;
    return (left ?? HOLE) + (right ?? HOLE);
  }
  return null;
}

/** The AIM API routes one source file of the web app requests. */
function webRoutes(file: string, source: string): WebRoute[] {
  const kind = /\.tsx$/.test(file) ? ts.ScriptKind.TSX : /\.jsx$/.test(file) ? ts.ScriptKind.JSX : /\.(m|c)?js$/.test(file) ? ts.ScriptKind.JS : ts.ScriptKind.TS;
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, kind);
  const out: WebRoute[] = [];
  const used = new Set<ts.Node>();
  const visit = (node: ts.Node) => {
    const stringy =
      ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateExpression(node) || isPlus(node);
    if (stringy && !used.has(node)) {
      const text = flatten(node as ts.Expression, used);
      if (text !== null && text.includes('/api/v1')) {
        const beside = methodBeside(node);
        const line = sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
        for (const p of pathsIn(text)) out.push({ file, line, method: p.method ?? beside ?? 'ANY', path: p.path });
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return out;
}

/** Folders and files of apps/web that are not the web app's own running source. */
const LEFT_OUT = [
  /(^|\/)(node_modules|\.next|out|build|dist|coverage|tests?|__tests__|scripts)\//,
  /\.(test|spec)\.[cm]?[jt]sx?$/,
  /\.d\.ts$/,
  /(^|\/)(vitest|playwright)\.(config|setup)\.[cm]?[jt]s$/,
];

/** The web app's tracked source files this test reads, relative to the repository's root. */
function webFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'apps/web'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => /\.[cm]?[jt]sx?$/.test(p))
    .filter((p) => !LEFT_OUT.some((re) => re.test(p.slice('apps/web/'.length))))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

// --- Matching ---

function segments(path: string): string[] {
  return path.replace(/\/+$/, '').split('/');
}

/** Whether a registered path's segments take the web app's: :param matches one segment, a wildcard the rest. */
function routeMatches(route: string[], web: string[]): boolean {
  for (let i = 0; i < route.length; i++) {
    const r = route[i];
    if (r === '*') return web.length >= i;
    if (r === '+') return web.length > i && web[i] !== '';
    if (i >= web.length) return r.startsWith(':') && r.endsWith('?') && i === route.length - 1;
    const w = web[i];
    if (r.startsWith(':')) {
      if (w === '') return false;
      continue;
    }
    if (w === ':param' || r !== w) return false;
  }
  return route.length === web.length;
}

/** Whether the table registers the method (any, for ANY) and path the web app requests. */
function isRegistered(routes: readonly Registration[], method: string, path: string): boolean {
  const want = segments(path);
  return routes.some((r) => (method === 'ANY' || r.method === method || r.method === 'ALL') && routeMatches(segments(r.path), want));
}

const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;
const keyOf = (file: string, route: string) => `${file}\0${route}`;

/** The gaps among the web app's routes, and how they compare with the list. */
function checkGaps(found: readonly WebRoute[], routes: readonly Registration[], gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route)));
  const requested = new Set(found.map((w) => keyOf(w.file, routeOf(w))));
  const missing = new Map<string, WebRoute>();
  for (const w of found) {
    if (!isRegistered(routes, w.method, w.path)) {
      const key = keyOf(w.file, routeOf(w));
      if (!missing.has(key)) missing.set(key, w);
    }
  }
  return {
    gaps: [...missing.values()],
    unlisted: [...missing.entries()].filter(([k]) => !listed.has(k)).map(([, w]) => `${w.file}:${w.line} ${routeOf(w)}`),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route)))
      .map((g) => `${g.file} ${g.route}` + (requested.has(keyOf(g.file, g.route)) ? ' (now registered)' : ' (no longer requested by the file)')),
  };
}

describe('API routes the web app requests are routes the backend registers', () => {
  const table = readRouteTable();
  const files = webFiles();
  const found = files.flatMap((f) => webRoutes(f, readFileSync(join(REPO_ROOT, f), 'utf8')));

  it('reads the web app source and the backend routes, and finds routes in both', () => {
    for (const u of table.unresolved) {
      console.log(`unresolved registration: ${u.file}:${u.line} in ${u.func}: ${u.call} (${u.why})`);
    }
    console.log(`${files.length} web app files read, ${found.length} routes found, ${table.routes.length} registrations read`);
    expect(files).toContain('apps/web/lib/api.ts');
    expect(files.filter((f) => /\/(node_modules|tests?|\.next)\/|\.test\.|\.d\.ts$/.test(f))).toEqual([]);
    expect(found.length).toBeGreaterThan(0);
    expect(found.some((w) => w.file === 'apps/web/lib/api.ts')).toBe(true);
    expect(table.routes.length).toBeGreaterThan(0);
    expect(table.routes.length).toBeGreaterThan(200);
  });

  it('every route the web app requests is registered, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(found, table.routes, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} route(s) the backend does not register:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a file, a route and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^apps\/web\//);
      expect(g.route).toMatch(new RegExp(`^(?:ANY|${METHODS.join('|')}) /api/v1/`));
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a made-up route as a gap, and a listed route that is registered as stale', () => {
    const made: WebRoute[] = [{ file: 'apps/web/lib/x.ts', line: 1, method: 'GET', path: '/api/v1/no-such-route-for-this-test' }];
    const result = checkGaps(made, table.routes, []);
    expect(result.gaps.map(routeOf)).toEqual(['GET /api/v1/no-such-route-for-this-test']);
    expect(result.unlisted).toEqual(['apps/web/lib/x.ts:1 GET /api/v1/no-such-route-for-this-test']);
    expect(
      checkGaps(made, table.routes, [{ file: 'apps/web/lib/x.ts', route: 'GET /api/v1/no-such-route-for-this-test', reason: 'test' }]),
    ).toMatchObject({ unlisted: [], stale: [] });
    const registered: WebRoute[] = [{ file: 'apps/web/lib/x.ts', line: 1, method: 'GET', path: '/api/v1/agents' }];
    expect(checkGaps(registered, table.routes, [{ file: 'apps/web/lib/x.ts', route: 'GET /api/v1/agents', reason: 'test' }]).stale).toEqual([
      'apps/web/lib/x.ts GET /api/v1/agents (now registered)',
    ]);
  });

  it('reads routes from literals, templates and concatenations, with the method the code shows', () => {
    const src = [
      'const a = this.request(`/api/v1/agents/${id}/sdk?lang=${l}`, { method: "POST" });',
      'const b = fetch("/api/v1/agents/" + id + "/keys", {',
      '  method: "put",',
      '});',
      'const c = { method: "DELETE", path: "/api/v1/tags/:id" };',
      'const d = `curl -X GET "${apiUrl}/api/v1/mcp-servers/${x}" \\\\`;',
      "const e = 'An agent is suspended through POST /api/v1/agents/:id/suspend, or by policy.';",
      'const f = this.request(path);',
      'const g = "/api/v1/agents";',
      '// fetch("/api/v1/commented-out")',
      'const q = this.request(`/api/v1/a2a/tasks${query}`);',
      'const h = ["/api/v1/public/", "/api/v1/:path*", "https://opena2a.org/docs/api/rest", "https://aim.example.com/api/v1/health/x"];',
      'async function v(c) { const url = c ? `/api/v1/tags?category=${c}` : "/api/v1/tags"; return this.request(url); }',
      'async function w() { const p = "/api/v1/auth/delete-account"; await fetch(`${base}${p}`, { method: "POST" }); return this.request(p, { method: "POST" }, true); }',
      'async function x() { const p = "/api/v1/agents"; await fetch(base + p); return this.request(p, { method: "POST" }); }',
      'const i = fetch("/api/v1/agents", { ...options });',
      'const j = fetch("/api/v1/agents", { headers });',
    ].join('\n');
    expect(webRoutes('apps/web/lib/x.tsx', src).map((w) => `${w.line} ${routeOf(w)}`)).toEqual([
      '1 POST /api/v1/agents/:param/sdk',
      '2 PUT /api/v1/agents/:param/keys',
      '5 DELETE /api/v1/tags/:param',
      '6 GET /api/v1/mcp-servers/:param',
      '7 POST /api/v1/agents/:param/suspend',
      '9 ANY /api/v1/agents',
      '11 GET /api/v1/a2a/tasks',
      '12 ANY /api/v1/health/x',
      '13 GET /api/v1/tags',
      '13 GET /api/v1/tags',
      '14 POST /api/v1/auth/delete-account',
      '15 ANY /api/v1/agents',
      '16 ANY /api/v1/agents',
      '17 GET /api/v1/agents',
    ]);
  });

  it('matches the web app path shape against registered parameters and methods', () => {
    const routes: Registration[] = [
      { method: 'GET', path: '/api/v1/agents/:id', file: 'x.go', line: 1 },
      { method: 'POST', path: '/api/v1/agents/:id/verify', file: 'x.go', line: 2 },
      { method: 'ALL', path: '/api/v1/proxy/*', file: 'x.go', line: 3 },
    ];
    expect(isRegistered(routes, 'GET', '/api/v1/agents/:param')).toBe(true);
    expect(isRegistered(routes, 'ANY', '/api/v1/agents/:param')).toBe(true);
    expect(isRegistered(routes, 'DELETE', '/api/v1/agents/:param')).toBe(false);
    expect(isRegistered(routes, 'GET', '/api/v1/agents/:param/verify')).toBe(false);
    expect(isRegistered(routes, 'POST', '/api/v1/agents/:param/verify')).toBe(true);
    expect(isRegistered(routes, 'GET', '/api/v1/agents/:param/verify/x')).toBe(false);
    expect(isRegistered(routes, 'PATCH', '/api/v1/proxy/a/b')).toBe(true);
    expect(isRegistered(routes, 'GET', '/api/v1/:param')).toBe(false);
  });
});
