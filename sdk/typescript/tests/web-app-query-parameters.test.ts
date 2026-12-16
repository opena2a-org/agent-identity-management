import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';
import ts from 'typescript';

/**
 * Every query parameter the web app's own code sends on a request to the AIM
 * API is one the backend's handlers read.
 *
 * tests/web-app-api-routes-registered.test.ts holds that every route the web
 * app requests is a route the backend registers. A route that exists can still
 * ignore what the page sends: a filter, a search box, a sort order or a page
 * number whose query parameter the server never reads does nothing, and the
 * user sees a dashboard control that does not work. This is that test for the
 * query.
 *
 * THE WEB APP'S PARAMETERS. The tracked TypeScript and JavaScript source under
 * apps/web is read with the TypeScript parser (nothing is built or run), the
 * same files and the same way as the routes test: tests, scripts/,
 * node_modules, build output and declarations are left out, and a request
 * address is a text that holds a path under /api/v1 (literal, template or `+`
 * concatenation; comments and JSX text are not read). A parameter is
 * collected, as far as it can be read statically, when it is
 *   1. written in the request address after ? or & (`/api/v1/x?limit=${n}`);
 *   2. written so in a string appended to a variable that holds a request
 *      address (`let url = "/api/v1/x"; url += "&status=" + s`);
 *   3. set, appended or given as a key on a `new URLSearchParams(...)` that
 *      ends up in a request address: the object is written into the address,
 *      or into a variable the address is built from, in the same function
 *      (`new URLSearchParams()` then `.set("k", v)` / `.append("k", v)`, or
 *      `new URLSearchParams({ k: v })`);
 *   4. a key of a `params` object literal in the options handed with a request
 *      address to the request helper or to fetch (`request(path, { params: { k: v } })`).
 * A key that is not a literal, and a URLSearchParams that never reaches a
 * request address (the sign-in page's own address, say), is not collected.
 * Links to dashboard pages (`/dashboard/agents?register=1`) are no request to
 * the API and have no /api/v1 path, so they are not read.
 *
 * THE BACKEND'S PARAMETERS. The Go source under apps/backend (not *_test.go)
 * is read as text, comments blanked. The ways the handlers read a query
 * parameter, found by reading them, and recognised here:
 *   a. `c.Query("name")` and `c.Query("name", "default")` on a fiber.Ctx;
 *   b. a helper that takes the name as an argument and reads it with
 *      `c.Query(thatArgument)` (ParseDays, ParseWeeks, ParseMonths in
 *      handlers/pagination.go, auditCountParam in handlers/secrets_handler.go):
 *      the name is the literal at that argument of each call;
 *   c. a helper that reads fixed names itself (ParsePagination and
 *      ParsePaginationWithDefaults read limit and offset): its names count for
 *      every function that calls it with the context;
 *   d. `c.Bind().Query(&v)` and `c.QueryParser(&v)` binding into a struct: the
 *      names are the `query:"name"` tags of v's struct type, written in the
 *      function (`var v struct {...}`) or declared as a type of the package.
 * Not recognised, on purpose: `c.FormValue(...)` (fiber reads the form body,
 * not the query), and the loop over `c.Request().URI().QueryArgs()` in
 * handlers/bootstrap_token_handler.go (it looks for secrets in the query to
 * refuse and revoke them; it reads no parameter) and the raw query string
 * middleware/cache.go keys the cache on.
 *
 * THE COMPARISONS. The routes are read as in the routes test, and each
 * registration now also keeps the handler it names (the call's last argument).
 *   - PER ROUTE: where the web app's route (method and path, as in the routes
 *     test) matches registrations, and every one of them names a handler that
 *     is a method of a handler type taking a fiber.Ctx (`h.Admin.ListUsers`,
 *     found by its method name, and by the type's name where several types
 *     have the method), the parameter must be read by one of those handlers,
 *     with the helpers they call (a, b, c, d, followed through calls that pass
 *     the context on).
 *   - AGAINST ALL NAMES: where the route cannot be matched to a handler (no
 *     registration matches it, the registration names a function literal or a
 *     function that is not a method, or the route table builds the call), the
 *     name must be one that any code of the backend reads from a query.
 *
 * KNOWN_GAPS lists the parameters the web app sends today that the backend
 * does not read, each with the web app's file and line (where it was found
 * when listed), the route, the parameter and a sentence. The web app and the
 * backend are left as they are; the list is the hand-over. An unlisted gap
 * fails, and so does a listed one that is no longer a gap (the parameter is
 * read now, or the web app no longer sends it), so the list cannot go stale.
 */

/** A query parameter the web app sends and the backend does not read. Remove the entry when it is mended. */
interface Gap {
  /** The web app's file, relative to the repository's root. */
  file: string;
  /** The line the parameter is written on when it was listed; the check goes by file, route and parameter. */
  line: number;
  /** Method and path as the web app shows them (ANY where it shows no method); every path parameter is written :param. */
  route: string;
  /** The query parameter's name. */
  param: string;
  reason: string;
}

/** Query parameters the web app sends today that the backend does not read. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'apps/web/lib/api.ts',
    line: 1531,
    route: 'ANY /api/v1/admin/users',
    param: 'limit',
    reason: 'the user list sends the page, but AdminHandler.ListUsers reads no query parameter, so every page is the same list',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 1531,
    route: 'ANY /api/v1/admin/users',
    param: 'offset',
    reason: 'the user list sends the page, but AdminHandler.ListUsers reads no query parameter, so every page is the same list',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 2166,
    route: 'ANY /api/v1/verifications',
    param: 'limit',
    reason: 'the only handler registered for this path is POST CreateVerification, which reads no query parameter',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 2166,
    route: 'ANY /api/v1/verifications',
    param: 'offset',
    reason: 'the only handler registered for this path is POST CreateVerification, which reads no query parameter',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 2373,
    route: 'ANY /api/v1/mcp-servers',
    param: 'limit',
    reason: 'the MCP server list sends the page, but MCPHandler.ListMCPServers reads no query parameter',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 2373,
    route: 'ANY /api/v1/mcp-servers',
    param: 'offset',
    reason: 'the MCP server list sends the page, but MCPHandler.ListMCPServers reads no query parameter',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3782,
    route: 'ANY /api/v1/a2a/skills/search',
    param: 'tags',
    reason: 'SearchSkills reads q and limit only, so the tag filter of the skill search does nothing',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3926,
    route: 'ANY /api/v1/a2a/consent/check',
    param: 'purpose',
    reason: 'CheckConsent reads userId, grantorAgentId, recipientAgentId and scope; the purpose the page sends is ignored',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3926,
    route: 'ANY /api/v1/a2a/consent/check',
    param: 'dataType',
    reason: 'CheckConsent reads userId, grantorAgentId, recipientAgentId and scope; the dataType the page sends is ignored',
  },
  {
    file: 'apps/web/lib/api.ts',
    line: 3058,
    route: 'ANY /api/v1/admin/capability-requests',
    param: 'agentId',
    reason: 'ListCapabilityRequests reads agent_id, not agentId, so the agent filter of the capability requests does nothing',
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
  /** The handler expression last in the call (h.Admin.ListUsers), or null where the route table builds the call. */
  handler: string | null;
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

/** The handler a registration call names: its last argument after the path (and methods for Add). */
function handlerOf(method: string, args: string[]): string | null {
  const first = method === 'Add' ? 2 : 1;
  return args.length > first ? args[args.length - 1].trim() : null;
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
        for (const verb of methods) routes.push({ method: verb, path: prefix + path, handler: handlerOf(method, args), file: f.file, line });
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
        for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler: null, file: tableFunc.file, line });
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
function pathsIn(text: string): { path: string; method: string | null; query: string }[] {
  const out: { path: string; method: string | null; query: string }[] = [];
  for (let at = text.indexOf('/api/v1'); at >= 0; at = text.indexOf('/api/v1', at + 1)) {
    const before = text.slice(0, at);
    const prev = before.slice(-1);
    if (!(before === '' || /[\s"'`(=\uE000]/.test(prev) || HOST_BEFORE.test(before))) continue;
    let end = at;
    while (end < text.length && PATH_CHARS.test(text[end])) end++;
    // The query is what follows a ? straight after the path, up to a fragment, a space or a quote.
    const query = text[end] === '?' ? text.slice(end + 1).split(/[#\s"'`]/)[0] : '';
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
    out.push({ path: raw, method: m ? m[1] : null, query });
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

/** The method the code beside a path's expression shows: the options of the call it is passed to, or its object's `method`. */
function methodBeside(expr: ts.Node): string | null {
  let node = expr;
  while (node.parent && (ts.isParenthesizedExpression(node.parent) || ts.isAsExpression(node.parent))) node = node.parent;
  const parent = node.parent;
  if (parent && ts.isCallExpression(parent) && parent.arguments[0] === node) {
    const options = parent.arguments[1];
    if (options && ts.isObjectLiteralExpression(options)) return methodProperty(options);
  }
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

// --- The query parameters the backend reads ---

interface Reads {
  /** Names read with a literal. */
  names: Set<string>;
  /** Indexes of this function's parameters read as names (`c.Query(name)`). */
  nameParams: Set<number>;
}

interface BackendReads {
  /** The names the handler named by a registration's handler expression reads, or null where it cannot be matched to one. */
  readsOf(handler: string | null): Set<string> | null;
  /** Every name any code of the backend reads from a query. */
  all: Set<string>;
  /** How many functions take a fiber.Ctx. */
  contextFunctions: number;
}

const CTX_TYPE = /^\*?fiber\.Ctx$/;
const GO_NAME = '[A-Za-z_]\\w*';

/** The `query:"name"` tags in a struct's text. */
function queryTags(text: string): string[] {
  return [...text.matchAll(/`[^`]*\bquery:"([^",]+)[^"]*"[^`]*`/g)].map((m) => m[1]);
}

/** The text of the struct type a variable is declared as in a function body, or of the package's type of that name; '' when not found. */
function structOf(body: string, variable: string, packageTypes: Map<string, string>): string {
  const inline = body.match(new RegExp(String.raw`\bvar\s+${variable}\s+struct\s*\{`));
  if (inline) return body.slice(inline.index!, closeOf(body, inline.index! + inline[0].length - 1));
  const named =
    body.match(new RegExp(String.raw`\bvar\s+${variable}\s+\*?(${GO_NAME})\b`)) ??
    body.match(new RegExp(String.raw`\b${variable}\s*:=\s*&?(${GO_NAME})\s*\{`)) ??
    body.match(new RegExp(String.raw`\b${variable}\s*:=\s*new\((${GO_NAME})\)`));
  return named ? (packageTypes.get(named[1]) ?? '') : '';
}

/** The query parameters the backend's Go source reads, from its files' source keyed by path. */
function backendReadsFrom(sources: Map<string, string>): BackendReads {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const packageTypes = new Map<string, string>();
  for (const t of texts.values()) {
    for (const m of t.matchAll(new RegExp(String.raw`^type\s+(${GO_NAME})\s+struct\s*\{`, 'gm'))) {
      packageTypes.set(m[1], t.slice(m.index!, closeOf(t, m.index! + m[0].length - 1)));
    }
  }
  const ctxFuncs = funcs.filter((f) => f.params.some((p) => CTX_TYPE.test(p.type)));
  const bare = (f: GoFunc) => f.name.split('.').pop()!;
  const byBare = new Map<string, GoFunc[]>();
  for (const f of ctxFuncs) byBare.set(bare(f), [...(byBare.get(bare(f)) ?? []), f]);

  const memo = new Map<GoFunc, Reads>();
  const reads = (f: GoFunc, stack: Set<GoFunc>): Reads => {
    const known = memo.get(f);
    if (known) return known;
    const out: Reads = { names: new Set(), nameParams: new Set() };
    if (stack.has(f)) return out;
    stack.add(f);
    const ctxNames = f.params.filter((p) => CTX_TYPE.test(p.type)).map((p) => p.name);
    for (const c of ctxNames) {
      // a: c.Query("name"); b: c.Query(parameter)
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.Query\(\s*("(?:[^"\\]|\\.)*"|${GO_NAME})`, 'g'))) {
        if (m[1].startsWith('"')) out.names.add(m[1].slice(1, -1));
        else {
          const at = f.params.findIndex((p) => p.name === m[1]);
          if (at >= 0) out.nameParams.add(at);
        }
      }
      // d: c.Bind().Query(&v), c.QueryParser(&v)
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.(?:Bind\(\)\.Query|QueryParser)\(\s*&?(${GO_NAME})`, 'g'))) {
        for (const tag of queryTags(structOf(f.body, m[1], packageTypes))) out.names.add(tag);
      }
      // c: a helper that reads names itself; b: a helper that reads the name it is given.
      for (const m of f.body.matchAll(new RegExp(String.raw`(?<![\w])((?:${GO_NAME}\.)*)(${GO_NAME})\(`, 'g'))) {
        if (m[1] === `${c}.` || m[2] === 'func') continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        if (!args.includes(c)) continue;
        for (const g of byBare.get(m[2]) ?? []) {
          if (g === f) continue;
          const r = reads(g, stack);
          for (const n of r.names) out.names.add(n);
          for (const i of r.nameParams) {
            const arg = args[i] ?? '';
            const lit = arg.match(/^"((?:[^"\\]|\\.)*)"$/);
            if (lit) out.names.add(lit[1]);
            else {
              const own = f.params.findIndex((p) => p.name === arg);
              if (own >= 0) out.nameParams.add(own);
            }
          }
        }
      }
    }
    stack.delete(f);
    memo.set(f, out);
    return out;
  };

  const all = new Set<string>();
  for (const f of ctxFuncs) for (const n of reads(f, new Set()).names) all.add(n);
  // Reads inside function literals (handlers written in the route file) and calls of the name-taking helpers anywhere.
  const nameHelpers = ctxFuncs.map((f) => ({ f, at: [...reads(f, new Set()).nameParams] })).filter((h) => h.at.length > 0);
  for (const t of texts.values()) {
    for (const m of t.matchAll(new RegExp(String.raw`\b(?:c|ctx)\.Query\(\s*"((?:[^"\\]|\\.)*)"`, 'g'))) all.add(m[1]);
    for (const h of nameHelpers) {
      for (const m of t.matchAll(new RegExp(String.raw`(?<![\w])(?:${GO_NAME}\.)*${bare(h.f)}\(`, 'g'))) {
        const args = callArgs(t, m.index! + m[0].length - 1);
        for (const i of h.at) {
          const lit = (args[i] ?? '').match(/^"((?:[^"\\]|\\.)*)"$/);
          if (lit) all.add(lit[1]);
        }
      }
    }
  }

  return {
    all,
    contextFunctions: ctxFuncs.length,
    readsOf(handler) {
      if (!handler || !/^[\w.]+$/.test(handler) || !handler.includes('.')) return null;
      const parts = handler.split('.');
      const method = parts[parts.length - 1];
      const field = parts.length > 2 ? parts[parts.length - 2] : '';
      let candidates = (byBare.get(method) ?? []).filter((f) => f.receiverType);
      if (candidates.length > 1 && field) {
        const named = candidates.filter((f) => f.receiverType!.toLowerCase().startsWith(field.toLowerCase()));
        if (named.length > 0) candidates = named;
      }
      if (candidates.length !== 1) return null;
      return reads(candidates[0], new Set()).names;
    },
  };
}

/** The non-test Go files of apps/backend, tracked, relative to the repository's root. */
function backendFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'apps/backend'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.endsWith('.go') && !p.endsWith('_test.go'))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

// --- The query parameters the web app sends ---

interface WebParam extends WebRoute {
  /** The query parameter's name. */
  name: string;
}

const PARAM_NAME = /^[A-Za-z_][\w.\-[\]]*$/;

/** The parameter names a query string (or a `&name=…` fragment) writes out; a part with a placeholder in its name is skipped. */
function namesInQuery(query: string): string[] {
  const out: string[] = [];
  for (const piece of query.replace(/^[?&]/, '').split('&')) {
    const eq = piece.indexOf('=');
    const name = eq < 0 ? '' : piece.slice(0, eq);
    if (PARAM_NAME.test(name)) out.push(name);
  }
  return out;
}

const isFunctionLike = (n: ts.Node) =>
  ts.isFunctionDeclaration(n) || ts.isMethodDeclaration(n) || ts.isArrowFunction(n) || ts.isFunctionExpression(n) || ts.isConstructorDeclaration(n);

/** The expressions of a text that are not written out (the template spans, the non-string operands of a +). */
function holeExpressions(node: ts.Expression): ts.Expression[] {
  if (ts.isTemplateExpression(node)) return node.templateSpans.map((s) => s.expression);
  if (ts.isParenthesizedExpression(node)) return holeExpressions(node.expression);
  if (isPlus(node)) {
    const side = (n: ts.Expression) => (flatten(n, new Set()) === null ? [n] : holeExpressions(n));
    return [...side(node.left), ...side(node.right)];
  }
  return [];
}

const mentions = (node: ts.Node, names: Set<string>): boolean =>
  (ts.isIdentifier(node) && names.has(node.text)) || ts.forEachChild(node, (c) => (mentions(c, names) ? true : undefined)) === true;

/** The AIM API query parameters one source file of the web app sends. */
function webParams(file: string, source: string): WebParam[] {
  const kind = /\.tsx$/.test(file) ? ts.ScriptKind.TSX : /\.jsx$/.test(file) ? ts.ScriptKind.JSX : /\.(m|c)?js$/.test(file) ? ts.ScriptKind.JS : ts.ScriptKind.TS;
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, kind);
  const out: WebParam[] = [];
  const lineOf = (n: ts.Node) => sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1;
  const add = (at: ts.Node, route: { path: string; method: string | null }, beside: string | null, names: string[]) => {
    for (const name of names) out.push({ file, line: lineOf(at), method: route.method ?? beside ?? 'ANY', path: route.path, name });
  };
  const textOf = (node: ts.Expression): string | null => (flatten(node, new Set()) ?? null);
  const scopeOf = (n: ts.Node): ts.Node => {
    for (let p = n.parent; p; p = p.parent) if (isFunctionLike(p) || ts.isSourceFile(p)) return p;
    return sf;
  };

  // 1: the address's own query. Collected with the strings read as in the routes test.
  const used = new Set<ts.Node>();
  const addressVars = new Map<ts.Node, Map<string, { path: string; method: string | null }[]>>();
  const visit = (node: ts.Node) => {
    const stringy = ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateExpression(node) || isPlus(node);
    if (stringy && !used.has(node)) {
      const text = flatten(node as ts.Expression, used);
      if (text !== null && text.includes('/api/v1')) {
        const beside = methodBeside(node);
        for (const p of pathsIn(text)) add(node, p, beside, namesInQuery(p.query));
      }
    }
    // 2: `let url = "/api/v1/x"` and a later `url += "&k=…"`.
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      const routes: { path: string; method: string | null }[] = [];
      const collect = (n: ts.Node) => {
        if ((ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n) || ts.isTemplateExpression(n) || isPlus(n))) {
          const text = flatten(n as ts.Expression, new Set());
          if (text !== null && text.includes('/api/v1')) {
            routes.push(...pathsIn(text).map((p) => ({ path: p.path, method: p.method ?? methodBeside(n) })));
            return;
          }
        }
        ts.forEachChild(n, collect);
      };
      collect(node.initializer);
      if (routes.length > 0) {
        const scope = scopeOf(node);
        const vars = addressVars.get(scope) ?? new Map();
        vars.set(node.name.text, routes);
        addressVars.set(scope, vars);
      }
    }
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusEqualsToken && ts.isIdentifier(node.left)) {
      for (let scope: ts.Node | undefined = scopeOf(node); scope; scope = ts.isSourceFile(scope) ? undefined : scopeOf(scope)) {
        const routes = addressVars.get(scope)?.get(node.left.text);
        if (!routes) continue;
        const text = textOf(node.right);
        if (text !== null) for (const r of routes) add(node, r, null, namesInQuery(text));
        break;
      }
    }
    // 4: request(path, { params: { k: v } })
    if (ts.isCallExpression(node) && node.arguments.length >= 2 && ts.isObjectLiteralExpression(node.arguments[1])) {
      const text = textOf(node.arguments[0]);
      if (text !== null && text.includes('/api/v1')) {
        for (const prop of node.arguments[1].properties) {
          if (ts.isPropertyAssignment(prop) && propName(prop.name) === 'params' && ts.isObjectLiteralExpression(prop.initializer)) {
            const keys = prop.initializer.properties.flatMap((p) => ((ts.isPropertyAssignment(p) || ts.isShorthandPropertyAssignment(p)) && propName(p.name) ? [propName(p.name)!] : []));
            for (const r of pathsIn(text)) add(prop, r, methodProperty(node.arguments[1]), keys);
          }
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);

  // 3: a URLSearchParams that ends up in a request address.
  const searchParamsScopes = new Map<ts.Node, Map<string, { key: string; at: ts.Node }[]>>();
  const scan = (node: ts.Node) => {
    if (
      ts.isVariableDeclaration(node) &&
      ts.isIdentifier(node.name) &&
      node.initializer &&
      ts.isNewExpression(node.initializer) &&
      ts.isIdentifier(node.initializer.expression) &&
      node.initializer.expression.text === 'URLSearchParams'
    ) {
      const keys: { key: string; at: ts.Node }[] = [];
      const init = node.initializer.arguments?.[0];
      if (init && ts.isObjectLiteralExpression(init)) {
        for (const p of init.properties) {
          const k = (ts.isPropertyAssignment(p) || ts.isShorthandPropertyAssignment(p)) && propName(p.name);
          if (k) keys.push({ key: k, at: p });
        }
      }
      const scope = scopeOf(node);
      const variable = node.name.text;
      const calls = (n: ts.Node) => {
        if (
          ts.isCallExpression(n) &&
          ts.isPropertyAccessExpression(n.expression) &&
          ts.isIdentifier(n.expression.expression) &&
          n.expression.expression.text === variable &&
          ['set', 'append'].includes(n.expression.name.text)
        ) {
          const a = n.arguments[0];
          if (a && (ts.isStringLiteral(a) || ts.isNoSubstitutionTemplateLiteral(a)) && PARAM_NAME.test(a.text)) keys.push({ key: a.text, at: n });
        }
        ts.forEachChild(n, calls);
      };
      calls(scope);
      const vars = searchParamsScopes.get(scope) ?? new Map();
      vars.set(variable, keys);
      searchParamsScopes.set(scope, vars);
    }
    ts.forEachChild(node, scan);
  };
  scan(sf);
  for (const [scope, vars] of searchParamsScopes) {
    for (const [variable, keys] of vars) {
      // The variable and every variable of the function built from it (`const suffix = q.toString() ? `?${q}` : ""`).
      const carriers = new Set([variable]);
      for (let grew = true; grew; ) {
        grew = false;
        const walk = (n: ts.Node) => {
          if (ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.initializer && !carriers.has(n.name.text) && mentions(n.initializer, carriers)) {
            carriers.add(n.name.text);
            grew = true;
          }
          ts.forEachChild(n, walk);
        };
        walk(scope);
      }
      const requests = (n: ts.Node, seen: Set<ts.Node>) => {
        const stringy = ts.isTemplateExpression(n) || isPlus(n);
        if (stringy && !seen.has(n)) {
          const text = flatten(n as ts.Expression, seen);
          if (text !== null && text.includes('/api/v1') && holeExpressions(n as ts.Expression).some((e) => mentions(e, carriers))) {
            const beside = methodBeside(n);
            for (const p of pathsIn(text)) for (const k of keys) add(k.at, p, beside, [k.key]);
          }
        }
        ts.forEachChild(n, (c) => requests(c, seen));
      };
      requests(scope, new Set());
    }
  }

  // One entry per file, route and parameter.
  const seen = new Set<string>();
  return out.filter((p) => {
    const key = `${p.method} ${p.path}\0${p.name}`;
    return seen.has(key) ? false : (seen.add(key), true);
  });
}

// --- Comparing ---

const keyOf = (file: string, route: string, param: string) => `${file}\0${route}\0${param}`;
const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;

/** Whether the registration is one the web app's method and path address. */
function addresses(r: Registration, method: string, path: string): boolean {
  return (method === 'ANY' || r.method === method || r.method === 'ALL') && routeMatches(segments(r.path), segments(path));
}

interface Verdict {
  param: WebParam;
  /** How the parameter was compared. */
  how: 'per route' | 'against all names';
  read: boolean;
}

/** Whether each parameter the web app sends is read, per route where its route matches handlers and against all names where not. */
function compare(found: readonly WebParam[], routes: readonly Registration[], backend: BackendReads): Verdict[] {
  return found.map((param) => {
    const matched = routes.filter((r) => addresses(r, param.method, param.path));
    const handlers = matched.map((r) => backend.readsOf(r.handler));
    if (matched.length > 0 && handlers.every((h) => h !== null)) {
      return { param, how: 'per route', read: handlers.some((h) => h!.has(param.name)) };
    }
    return { param, how: 'against all names', read: backend.all.has(param.name) };
  });
}

/** The unread parameters among the web app's, and how they compare with the list. */
function checkGaps(found: readonly WebParam[], routes: readonly Registration[], backend: BackendReads, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route, g.param)));
  const sent = new Set(found.map((p) => keyOf(p.file, routeOf(p), p.name)));
  const missing = new Map<string, WebParam>();
  for (const v of compare(found, routes, backend)) {
    if (!v.read) missing.set(keyOf(v.param.file, routeOf(v.param), v.param.name), v.param);
  }
  return {
    gaps: [...missing.values()],
    unlisted: [...missing.entries()].filter(([k]) => !listed.has(k)).map(([, p]) => `${p.file}:${p.line} ${routeOf(p)} ?${p.name}`),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route, g.param)))
      .map((g) => `${g.file} ${g.route} ?${g.param}` + (sent.has(keyOf(g.file, g.route, g.param)) ? ' (now read by the backend)' : ' (no longer sent by the file)')),
  };
}


describe('query parameters the web app sends are ones the backend reads', () => {
  const table = readRouteTable();
  const files = webFiles();
  const found = files.flatMap((f) => webParams(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const backendSources = new Map(backendFiles().map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')]));
  const backend = backendReadsFrom(backendSources);

  it('reads the web app source and the backend source, and finds parameters in both', () => {
    const verdicts = compare(found, table.routes, backend);
    const perRoute = verdicts.filter((v) => v.how === 'per route').length;
    console.log(
      `${files.length} web app files read, ${found.length} query parameters found (${perRoute} compared per route, ${verdicts.length - perRoute} against all names); ` +
        `${backendSources.size} backend files read, ${backend.contextFunctions} functions with a context, ${backend.all.size} names read`,
    );
    expect(files).toContain('apps/web/lib/api.ts');
    expect(files.filter((f) => /\/(node_modules|tests?|\.next)\/|\.test\.|\.d\.ts$/.test(f))).toEqual([]);
    expect(found.length).toBeGreaterThan(0);
    expect(found.some((p) => p.file === 'apps/web/lib/api.ts' && p.name === 'limit')).toBe(true);
    expect(backend.all.size).toBeGreaterThan(0);
    expect(backend.all.has('limit') && backend.all.has('offset')).toBe(true);
    expect(perRoute).toBeGreaterThan(0);
  });

  it('every query parameter the web app sends is read by the backend, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(found, table.routes, backend, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} query parameter(s) the backend does not read:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a file, a line, a route, a parameter and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.param));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^apps\/web\//);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:ANY|${METHODS.join('|')}) /api/v1/`));
      expect(g.param).toMatch(PARAM_NAME);
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a made-up parameter the backend does not read, per route and against all names', () => {
    const made: WebParam[] = [{ file: 'apps/web/lib/x.ts', line: 7, method: 'GET', path: '/api/v1/agents', name: 'no_such_query_parameter_for_this_test' }];
    const result = checkGaps(made, table.routes, backend, []);
    expect(compare(made, table.routes, backend)[0]).toMatchObject({ how: 'per route', read: false });
    expect(result.unlisted).toEqual(['apps/web/lib/x.ts:7 GET /api/v1/agents ?no_such_query_parameter_for_this_test']);
    const unmatched: WebParam[] = [{ ...made[0], path: '/api/v1/no-such-route-for-this-test' }];
    expect(compare(unmatched, table.routes, backend)[0]).toMatchObject({ how: 'against all names', read: false });
    expect(checkGaps(unmatched, table.routes, backend, []).unlisted).toHaveLength(1);
    // Listed, it passes; a listed parameter that is read is stale.
    const gap = { file: 'apps/web/lib/x.ts', line: 7, route: 'GET /api/v1/agents', param: made[0].name, reason: 'test' };
    expect(checkGaps(made, table.routes, backend, [gap])).toMatchObject({ unlisted: [], stale: [] });
    const read: WebParam[] = [{ ...made[0], name: 'limit' }];
    expect(checkGaps(read, table.routes, backend, [{ ...gap, param: 'limit' }]).stale).toEqual(['apps/web/lib/x.ts GET /api/v1/agents ?limit (now read by the backend)']);
  });

  it('compares per route: a name some other handler reads is not read by this one', () => {
    const other = [...backend.all].find((n) => !(backend.readsOf('h.Agent.ListAgents') ?? new Set()).has(n))!;
    expect(other).toBeDefined();
    const sent: WebParam[] = [{ file: 'apps/web/lib/x.ts', line: 1, method: 'GET', path: '/api/v1/agents', name: other }];
    expect(compare(sent, table.routes, backend)[0]).toMatchObject({ how: 'per route', read: false });
  });

  it('reads the names Go handlers read: c.Query, helpers, struct bindings', () => {
    const go = new Map([
      [
        'h.go',
        [
          'package handlers',
          'type listFilter struct {',
          '\tStatus string `query:"status"`',
          '\tSkip   int    `query:"skip,omitempty"`',
          '}',
          'func (h *WidgetHandler) List(c fiber.Ctx) error {',
          '\tq := c.Query("q")',
          '\tsort := c.Query("sort", "name")',
          '\tp := ParsePagination(c)',
          '\tdays := ParseDays(c, "window", 7, 90)',
          '\t// c.Query("commented")',
          '\tvar f listFilter',
          '\tif err := c.Bind().Query(&f); err != nil { return err }',
          '\trows, _ := h.db.Query("select 1")',
          '\treturn nil',
          '}',
          'func (h *GadgetHandler) List(c fiber.Ctx) error {',
          '\tvar r struct {',
          '\t\tFrom string `query:"from"`',
          '\t}',
          '\t_ = c.QueryParser(&r)',
          '\treturn nil',
          '}',
          'func (h *GadgetHandler) Other(c fiber.Ctx) error { return nil }',
          'func ParsePagination(c fiber.Ctx) int { _ = c.Query("limit"); _ = c.Query("offset"); return 0 }',
          'func ParseDays(c fiber.Ctx, paramName string, d, m int) int { return len(c.Query(paramName)) }',
          'func tokensIn(c fiber.Ctx) { for k := range c.Request().URI().QueryArgs().All() { _ = k } }',
        ].join('\n'),
      ],
    ]);
    const reads = backendReadsFrom(go);
    expect([...reads.readsOf('h.Widget.List')!].sort()).toEqual(['limit', 'offset', 'q', 'skip', 'sort', 'status', 'window']);
    expect([...reads.readsOf('h.Gadget.List')!]).toEqual(['from']);
    expect(reads.readsOf('h.Gadget.Other')).toEqual(new Set());
    expect(reads.readsOf('h.Nothing.Missing')).toBeNull();
    expect(reads.readsOf(null)).toBeNull();
    expect(reads.readsOf('func(c fiber.Ctx) error { return nil }')).toBeNull();
    expect([...reads.all].sort()).toEqual(['from', 'limit', 'offset', 'q', 'skip', 'sort', 'status', 'window']);
  });

  it('reads parameters from addresses, a variable address, URLSearchParams and a params object', () => {
    const src = [
      'class C {',
      '  a(id, n) { return this.request(`/api/v1/agents/${id}/alerts?limit=${n}&offset=${n}`); }',
      '  b(s) {',
      '    let url = `/api/v1/admin/alerts?limit=1`;',
      '    if (s) url += `&status=${s}`;',
      '    return this.request(url);',
      '  }',
      '  c(p) {',
      '    const query = new URLSearchParams();',
      '    if (p.page) query.set("page", String(p.page));',
      '    query.append("search_field", p.f);',
      '    const suffix = query.toString() ? `?${query.toString()}` : "";',
      '    return this.request(`/api/v1/admin/verifications/pending${suffix}`);',
      '  }',
      '  d(f) {',
      '    const q = new URLSearchParams({ framework: f, format: "csv" });',
      '    return fetch(`${this.baseURL}/api/v1/compliance/export?${q.toString()}`, { method: "GET" });',
      '  }',
      '  e() { return this.request("/api/v1/tags", { params: { category: 1, kind } }); }',
      '  f() { const own = new URLSearchParams(); own.set("organization", "x"); return `/auth/login?${own.toString()}`; }',
      '  g() { return "/dashboard/agents?register=1"; }',
      '}',
    ].join('\n');
    expect(webParams('apps/web/lib/x.ts', src).map((p) => `${p.line} ${routeOf(p)} ?${p.name}`)).toEqual([
      '2 ANY /api/v1/agents/:param/alerts ?limit',
      '2 ANY /api/v1/agents/:param/alerts ?offset',
      '4 ANY /api/v1/admin/alerts ?limit',
      '5 ANY /api/v1/admin/alerts ?status',
      '19 ANY /api/v1/tags ?category',
      '19 ANY /api/v1/tags ?kind',
      '10 ANY /api/v1/admin/verifications/pending ?page',
      '11 ANY /api/v1/admin/verifications/pending ?search_field',
      '16 GET /api/v1/compliance/export ?framework',
      '16 GET /api/v1/compliance/export ?format',
    ]);
  });
});
