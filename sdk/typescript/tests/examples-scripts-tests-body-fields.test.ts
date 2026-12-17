import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every top-level JSON field the code under examples/, scripts/ and tests/
 * sends to an AIM API route is one the backend handler of that route reads.
 *
 * outside-code-api-routes.test.ts holds that the routes this code requests are
 * registered. This follows it from the route to the body: an example that
 * sends a field the handler never reads is a claim that does not deliver, and
 * the server drops the field with no error. The same contract is held for the
 * web app by web-request-body-fields.test.ts and for the SDKs by
 * sdk-request-body-fields.test.ts. Source is read as text only; nothing is
 * built, run or requested. The tests share no code: what is needed of the
 * route table and of the handlers is copied here.
 *
 * THE SENDERS. The tracked Python, shell, JavaScript and TypeScript files under
 * examples/, docs/examples/, scripts/, tests/ and infrastructure/scripts/ are
 * read. A request is
 *   - Python: requests.post/put/patch/delete or session.post/... with a
 *     `json=` body (a dict literal, a name assigned a dict literal earlier in
 *     the file, or json.dumps of one), or a `_make_request(method=, endpoint=,
 *     data=)` call of an SDK client;
 *   - shell: a curl command with -d/--data/--data-raw/--data-binary/--json whose
 *     body is a JSON object literal (a variable assigned one literal is
 *     followed), or the aim_backend_post_json helper of scripts/lib/aim-backend.sh
 *     whose body file is written by a printf of a JSON literal;
 *   - JavaScript and TypeScript: fetch/axios-style calls with a `body:
 *     JSON.stringify({...})` or `data: {...}`.
 * Its address must hold /api/v1 after the file's constants (Python upper-case
 * constants, shell variables assigned one literal) are put in place; an
 * interpolated part is one path segment of any value.
 *
 * THE BACKEND'S FIELDS. The handler registered for the route is found in the
 * route table read from apps/backend/cmd/server, and must be a method under
 * apps/backend/internal/interfaces/http/handlers. The names it reads are the
 * json names of the struct the body is parsed into (c.Bind().JSON, c.Body,
 * c.BodyParser; embedded structs followed) or the literal keys read from a
 * parsed map. A helper handed the context is followed. Names match as
 * encoding/json matches them, ignoring case. A body the handler parses with
 * utils.UnmarshalFlexibleJSON (directly, or through a helper it hands the
 * bytes to) has every snake_case key turned into camelCase first, so a sent
 * key is compared as the key that parser hands on.
 *
 * NOT CHECKED. A request to an AIM API route with a JSON body that cannot be
 * read (built at run time, a spread, a file) or whose route or handler cannot
 * be read is counted and printed with its file, line and reason. It is never
 * passed silently. The test asserts that the checked requests number at least
 * CHECKED_FLOOR.
 *
 * KNOWN_GAPS lists the mismatches found today, one per file, route and field.
 * An unlisted mismatch fails, and so does a listed one that no longer is one,
 * so the list can only shrink. The test mends nothing.
 */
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



// --- The requests the code under examples/, scripts/ and tests/ sends ---

const SURFACE = ['examples', 'docs/examples', 'scripts', 'tests', 'infrastructure/scripts'];
const HANDLERS_DIR = 'apps/backend/internal/interfaces/http/handlers/';

/** Stands for one interpolated part of a text. */
const HOLE = '\uE000';

class CannotRead extends Error {}

/** A request with a JSON body whose top-level fields are written out. */
interface SentBody {
  file: string;
  line: number;
  /** Upper-case method. */
  method: string;
  /** The path from /api/v1, every interpolated segment written :param. */
  path: string;
  fields: string[];
}

/** A request to an AIM API route with a JSON body that cannot be checked. */
interface NotChecked {
  file: string;
  line: number;
  why: string;
}

/** The tracked files of the surface that are code the reader knows, relative to the repository root. */
function surfaceFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', ...SURFACE], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => /\.(py|sh|mjs|cjs|js|jsx|ts|tsx)$/.test(p) || /(^|\/)Makefile$/.test(p))
    .filter((p) => !/(^|\/)node_modules\//.test(p) && !p.startsWith('scripts/testdata/'))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}

/** The path under /api/v1 an address text holds, with each interpolated segment :param; null where there is none. */
function apiPath(text: string): string | null {
  const at = text.indexOf('/api/v1/');
  if (at < 0) return null;
  let raw = text.slice(at).split(/[?#\s"'`]/)[0];
  raw = raw.replace(/([^/\uE000])\uE000+$/, '$1');
  const segs = raw.split('/').map((s) => (s.includes(HOLE) ? ':param' : s));
  return segs.join('/').replace(/\/+$/, '');
}

/** The top-level keys of a JSON object text (as JSON, with holes allowed inside values); throws CannotRead where it is not an object. */
function jsonKeys(text: string): string[] {
  const t = text.trim();
  if (!t.startsWith('{')) throw new CannotRead('the body is not a JSON object literal');
  const keys: string[] = [];
  let depth = 0;
  for (let i = 0; i < t.length; i++) {
    const c = t[i];
    if (c === '"') {
      let j = i + 1;
      while (j < t.length && t[j] !== '"') j += t[j] === '\\' ? 2 : 1;
      const str = t.slice(i + 1, j);
      if (depth === 1 && /^\s*:/.test(t.slice(j + 1))) keys.push(str);
      i = j;
    } else if (c === '{' || c === '[') depth++;
    else if (c === '}' || c === ']') depth--;
  }
  if (keys.length === 0) throw new CannotRead('the JSON body names no field');
  return keys;
}

// ---- Python ----

/** The source with comments and triple-quoted strings blanked to spaces; strings and newlines kept. */
function blankPython(src: string): string {
  const out = src.split('');
  let i = 0;
  const blank = (from: number, to: number) => {
    for (let k = from; k < to && k < out.length; k++) if (src[k] !== '\n') out[k] = ' ';
  };
  while (i < src.length) {
    const c = src[i];
    if ((c === '"' || c === "'") && src.startsWith(c.repeat(3), i)) {
      const end = src.indexOf(c.repeat(3), i + 3);
      const stop = end < 0 ? src.length : end + 3;
      blank(i, stop);
      i = stop;
    } else if (c === '"' || c === "'") {
      i++;
      while (i < src.length && src[i] !== c && src[i] !== '\n') i += src[i] === '\\' ? 2 : 1;
      i++;
    } else if (c === '#') {
      const end = src.indexOf('\n', i);
      const stop = end < 0 ? src.length : end;
      blank(i, stop);
      i = stop;
    } else i++;
  }
  return out.join('');
}

/** The string a Python literal expression holds (f-string fields become HOLE, adjacent literals join); null where it is not a literal. */
function pyString(expr: string, consts: Map<string, string>, depth = 0): string | null {
  const e = expr.trim();
  if (depth > 4) return null;
  let m: RegExpMatchArray | null;
  if ((m = e.match(/^[rbuRBU]?(f?)(["'])((?:(?!\2)[^\\\n]|\\.)*)\2$/i))) {
    return m[3].replace(/\{[^{}]*\}/g, (field) => {
      const inner = field.slice(1, -1).trim();
      return /^\w+$/.test(inner) && consts.has(inner) && m![1] ? consts.get(inner)! : HOLE;
    });
  }
  if (/^\w+$/.test(e) && consts.has(e)) return consts.get(e)!;
  return null;
}

/** The file's constants: names assigned one string literal at the left margin or inside a function, last one wins is not assumed: a name assigned two different literals is dropped. */
function pyConstants(text: string): Map<string, string> {
  const seen = new Map<string, string | null>();
  const empty = new Map<string, string>();
  for (const m of text.matchAll(/^[ \t]*([A-Za-z_]\w*)\s*=\s*(f?["'][^\n]*)$/gm)) {
    const v = pyString(m[2], empty);
    if (v === null) continue;
    seen.set(m[1], seen.has(m[1]) && seen.get(m[1]) !== v ? null : v);
  }
  const out = new Map<string, string>();
  for (const [k, v] of seen) if (v !== null && /^[A-Z][A-Z0-9_]*$/.test(k)) out.set(k, v);
  return out;
}

/** Keyword arguments (name=value) and positional arguments of a call's argument list. */
function pyArgs(args: string[]): { positional: string[]; named: Map<string, string> } {
  const positional: string[] = [];
  const named = new Map<string, string>();
  for (const a of args) {
    const m = a.match(/^([A-Za-z_]\w*)\s*=(?!=)\s*([\s\S]*)$/);
    if (m) named.set(m[1], m[2]);
    else positional.push(a);
  }
  return { positional, named };
}

/** The top-level keys of a Python dict literal's text; throws CannotRead where they are not all written out. */
function pyDictKeys(literal: string): string[] {
  const t = literal.trim();
  if (!t.startsWith('{') || closeOf(t, 0) !== t.length) throw new CannotRead('the body is not a dict literal');
  const keys: string[] = [];
  for (const piece of splitTop(t.slice(1, -1))) {
    if (piece.startsWith('**')) throw new CannotRead('the body spreads another mapping (**)');
    const m = piece.match(/^(["'])((?:(?!\1)[^\\\n]|\\.)*)\1\s*:/);
    if (!m) throw new CannotRead('a key of the body is not a plain string');
    keys.push(m[2]);
  }
  if (keys.length === 0) throw new CannotRead('the body is an empty dict');
  return keys;
}

/** The value a name was last assigned before `before`, when that is a literal dict; throws CannotRead otherwise. */
function pyNamedDict(text: string, name: string, before: number): string {
  let found = -1;
  for (const m of text.matchAll(new RegExp(String.raw`^[ \t]*${name}\s*=\s*(?=\{)`, 'gm'))) {
    if (m.index! < before) found = m.index! + m[0].length;
  }
  if (found < 0) throw new CannotRead(`${name} is not assigned a dict literal before the request`);
  return text.slice(found, closeOf(text, found));
}

function pySenders(file: string, source: string): { sent: SentBody[]; notChecked: NotChecked[] } {
  const text = blankPython(source);
  const consts = pyConstants(text);
  const sent: SentBody[] = [];
  const notChecked: NotChecked[] = [];
  const callRe = /(?<![\w])((?:[A-Za-z_]\w*\.)*)(post|put|patch|delete|request|_make_request)\(/g;
  for (const m of text.matchAll(callRe)) {
    const verb = m[2];
    const receiver = m[1].replace(/\.$/, '');
    if (verb === 'request' && receiver !== 'requests' && !receiver.endsWith('session')) continue;
    if (verb !== 'request' && verb !== '_make_request' && !receiver) continue;
    const open = m.index! + m[0].length - 1;
    const { positional, named } = pyArgs(callArgs(text, open));
    const line = lineAt(text, m.index!);

    let method: string | null = null;
    let address: string | undefined;
    let bodyExpr: string | undefined;
    if (verb === '_make_request') {
      const v = named.get('method') ?? positional[0];
      method = v ? (pyString(v, consts)?.toUpperCase() ?? null) : null;
      address = named.get('endpoint') ?? positional[1];
      bodyExpr = named.get('data') ?? named.get('json');
    } else if (verb === 'request') {
      const v = named.get('method') ?? positional[0];
      method = v ? (pyString(v, consts)?.toUpperCase() ?? null) : null;
      address = named.get('url') ?? positional[1];
      bodyExpr = named.get('json');
    } else {
      method = verb.toUpperCase();
      address = named.get('url') ?? positional[0];
      bodyExpr = named.get('json');
    }
    if (!address || bodyExpr === undefined) continue;

    // The address: a literal, or a name assigned a literal earlier in the file.
    let addr = pyString(address, consts);
    if (addr === null && /^\w+$/.test(address)) {
      let last: string | null = null;
      for (const a of text.matchAll(new RegExp(String.raw`^[ \t]*${address}\s*=\s*([^\n]+)$`, 'gm'))) {
        if (a.index! < m.index!) last = pyString(a[1], consts);
      }
      addr = last;
    }
    const path = addr === null ? null : apiPath(addr);
    if (path === null) {
      if (addr === null && /api\/v1|API_URL|BASE_URL|aim_url/i.test(address)) {
        notChecked.push({ file, line, why: `${method ?? '?'} request with a JSON body: the address ${address.slice(0, 60)} is not a literal the reader can follow` });
      }
      continue;
    }
    if (!method) {
      notChecked.push({ file, line, why: `${path}: the method is not shown` });
      continue;
    }
    try {
      let expr = bodyExpr.trim();
      const dumps = expr.match(/^json\.dumps\(/);
      if (dumps) expr = callArgs(expr, expr.indexOf('(', 0))[0] ?? '';
      const literal = /^\w+$/.test(expr) ? pyNamedDict(text, expr, m.index!) : expr;
      sent.push({ file, line, method, path, fields: [...new Set(pyDictKeys(literal))] });
    } catch (e) {
      if (!(e instanceof CannotRead)) throw e;
      notChecked.push({ file, line, why: `${method} ${path}: ${e.message}` });
    }
  }
  return { sent, notChecked };
}

// ---- Shell ----

/** The text with each backslash-newline joined, and a table to turn an offset back into a line. */
function joinContinuations(src: string): { text: string; lineOf(at: number): number } {
  const starts: number[] = [];
  let text = '';
  let line = 1;
  for (let i = 0; i < src.length; i++) {
    if (src[i] === '\\' && src[i + 1] === '\n') {
      i++;
      line++;
      text += ' ';
      starts.push(line);
      continue;
    }
    text += src[i];
    starts.push(line);
    if (src[i] === '\n') line++;
  }
  return { text, lineOf: (at) => starts[Math.min(at, starts.length - 1)] ?? 1 };
}

/** Shell variables assigned one literal value at a line's start, as NAME="text" or NAME='text' or NAME=text. */
function shellConstants(text: string): Map<string, string> {
  const seen = new Map<string, string | null>();
  for (const m of text.matchAll(/^[ \t]*(?:export\s+|readonly\s+|local\s+)?([A-Za-z_]\w*)=("([^"\n`$]*)"|'([^'\n]*)'|([^\s"'`$;|&()]+))[ \t]*(?:#.*)?$/gm)) {
    const v = m[3] ?? m[4] ?? m[5] ?? '';
    seen.set(m[1], seen.has(m[1]) && seen.get(m[1]) !== v ? null : v);
  }
  const out = new Map<string, string>();
  for (const [k, v] of seen) if (v !== null) out.set(k, v);
  return out;
}

/** Puts a shell word's variables in place: known constants as written, anything else HOLE. */
function expandShell(s: string, vars: Map<string, string>): string {
  return s
    .replace(/\$\{(\w+)(?::[-+=?][^}]*)?\}|\$(\w+)/g, (_all, a, b) => vars.get(a ?? b) ?? HOLE)
    .replace(/\$\([^()]*\)/g, HOLE);
}

/** The words of a shell command from `start`, quotes removed, to the end of its line (outside quotes) or to a pipe, `;`, `&&`, `)` or `}`. */
function shellWords(text: string, start: number, vars: Map<string, string>): string[] {
  const words: string[] = [];
  let word = '';
  let has = false;
  let i = start;
  const push = () => {
    if (has) words.push(word);
    word = '';
    has = false;
  };
  for (; i < text.length; i++) {
    const c = text[i];
    if (c === "'") {
      const end = text.indexOf("'", i + 1);
      const stop = end < 0 ? text.length : end;
      word += text.slice(i + 1, stop);
      has = true;
      i = stop;
    } else if (c === '"') {
      let j = i + 1;
      let raw = '';
      while (j < text.length && text[j] !== '"') {
        if (text[j] === '\\' && j + 1 < text.length) {
          raw += text[j + 1];
          j += 2;
        } else if (text[j] === '$' && text[j + 1] === '(') {
          const end = closeOf(text, j + 1);
          raw += HOLE;
          j = end;
        } else raw += text[j++];
      }
      word += expandShell(raw, vars);
      has = true;
      i = j;
    } else if (c === '$' && text[i + 1] === '(') {
      const end = closeOf(text, i + 1);
      word += HOLE;
      has = true;
      i = end - 1;
    } else if (c === '$') {
      const m = text.slice(i).match(/^\$\{(\w+)[^}]*\}|^\$(\w+)/);
      if (m) {
        word += vars.get(m[1] ?? m[2]) ?? HOLE;
        has = true;
        i += m[0].length - 1;
      } else word += c;
    } else if (c === '\n' || c === ';' || c === '|' || c === '&' || c === ')' || c === '}') {
      break;
    } else if (/\s/.test(c)) push();
    else {
      if (c === '\\' && i + 1 < text.length) i++;
      word += text[i];
      has = true;
    }
  }
  push();
  return words;
}

function shellSenders(file: string, source: string): { sent: SentBody[]; notChecked: NotChecked[] } {
  const { text, lineOf } = joinContinuations(source);
  // Comment lines are blanked, so a curl in a comment is not a request.
  const code = text.replace(/^[ \t]*#.*$/gm, (c) => ' '.repeat(c.length));
  const vars = shellConstants(code);
  const sent: SentBody[] = [];
  const notChecked: NotChecked[] = [];

  for (const m of code.matchAll(/(?<![\w./-])curl(?=[ \t])/g)) {
    const words = shellWords(code, m.index! + 4, vars);
    const line = lineOf(m.index!);
    const urlWord = words.find((w) => /^(?:https?:\/\/|[\uE000$\w.-]*\/)/.test(w) && w.includes('/api/v1/'));
    if (!urlWord) continue;
    const path = apiPath(urlWord);
    if (!path) continue;
    let method: string | null = null;
    let data: string | undefined;
    let dataOption = false;
    for (let k = 0; k < words.length; k++) {
      const w = words[k];
      if (w === '-X' || w === '--request') method = (words[++k] ?? '').toUpperCase();
      else if (/^-X./.test(w)) method = w.slice(2).toUpperCase();
      else if (/^(?:-d|--data|--data-raw|--data-binary|--data-ascii|--data-urlencode|--json)$/.test(w)) {
        dataOption = true;
        data = words[++k];
      } else if (w === '-I' || w === '--head') method = method ?? 'HEAD';
      else if (w === '-G' || w === '--get') method = 'GET';
    }
    if (!dataOption) continue;
    method = method ?? 'POST';
    if (data === undefined || data.startsWith('@')) {
      notChecked.push({ file, line, why: `${method} ${path}: the body is read from a file at run time` });
      continue;
    }
    try {
      if (data.includes(HOLE) && !data.trim().startsWith('{')) throw new CannotRead('the body is built at run time');
      sent.push({ file, line, method, path, fields: [...new Set(jsonKeys(data))] });
    } catch (e) {
      if (!(e instanceof CannotRead)) throw e;
      notChecked.push({ file, line, why: `${method} ${path}: ${e.message}` });
    }
  }

  // scripts/lib/aim-backend.sh's helper: aim_backend_post_json PATH BODY_FILE ..., the file written by a printf of a JSON literal.
  for (const m of code.matchAll(/\baim_backend_post_json\s+(\/api\/v1\/\S+)\s+"\$(\w+)\/([\w.-]+)"/g)) {
    const line = lineOf(m.index!);
    const path = apiPath(m[1]);
    if (!path) continue;
    let literal: string | null = null;
    const writeRe = new RegExp(String.raw`printf\s+'(\{[^']*\})'[^\n]*>\s*"\$${m[2]}/${m[3].replace(/\./g, '\\.')}"`, 'g');
    for (const w of code.matchAll(writeRe)) if (w.index! < m.index!) literal = w[1];
    try {
      if (literal === null) throw new CannotRead(`${m[3]} is not written by a printf of a JSON literal`);
      sent.push({ file, line, method: 'POST', path, fields: [...new Set(jsonKeys(literal))] });
    } catch (e) {
      if (!(e instanceof CannotRead)) throw e;
      notChecked.push({ file, line, why: `POST ${path}: ${e.message}` });
    }
  }
  return { sent, notChecked };
}

// ---- JavaScript and TypeScript ----

function jsSenders(file: string, source: string): { sent: SentBody[]; notChecked: NotChecked[] } {
  const text = blankComments(source);
  const sent: SentBody[] = [];
  const notChecked: NotChecked[] = [];
  const methodOf = (opts: string, fallback: string | null) => opts.match(/\bmethod\s*:\s*['"`](\w+)['"`]/)?.[1].toUpperCase() ?? fallback;
  for (const m of text.matchAll(/(?<![\w.])(fetch|(?:axios|got|http|https|client|api)\.(?:post|put|patch|delete|request)|axios)\(/g)) {
    const open = m.index! + m[0].length - 1;
    const args = callArgs(text, open);
    const line = lineAt(text, m.index!);
    const addr = args[0] ?? '';
    const flat = addr.replace(/^[`'"]|[`'"]$/g, '').replace(/\$\{[^}]*\}/g, HOLE);
    const path = apiPath(flat);
    if (!path) continue;
    const verb = m[1].match(/\.(post|put|patch|delete)$/)?.[1].toUpperCase() ?? null;
    const opts = verb ? (args[2] ?? '') : (args[1] ?? '');
    const dataExpr = verb ? args[1] : undefined;
    const stringified = opts.match(/\bbody\s*:\s*JSON\.stringify\(/);
    const method = methodOf(opts, verb ?? (stringified ? 'POST' : null));
    if (!stringified && dataExpr === undefined) continue;
    const bodyText = stringified ? callArgs(opts, stringified.index! + stringified[0].length - 1)[0] ?? '' : dataExpr!;
    if (!method) {
      notChecked.push({ file, line, why: `${path}: the method is not shown` });
      continue;
    }
    const keys = bodyText.trim().startsWith('{') ? splitTop(bodyText.trim().slice(1, -1)).map((p) => p.match(/^(?:(\w+)|(["'])(.*?)\2)\s*(?::|,|$)/)) : null;
    if (!keys || keys.length === 0 || keys.some((k) => !k)) {
      notChecked.push({ file, line, why: `${method} ${path}: the body is built at run time` });
      continue;
    }
    sent.push({ file, line, method, path, fields: [...new Set(keys.map((k) => k![1] ?? k![3]))] });
  }
  return { sent, notChecked };
}

/** Every request with a JSON body the surface sends to an AIM API route. */
function readSenders(files: string[]): { sent: SentBody[]; notChecked: NotChecked[] } {
  const sent: SentBody[] = [];
  const notChecked: NotChecked[] = [];
  for (const f of files) {
    const source = readFileSync(join(REPO_ROOT, f), 'utf8');
    const r = f.endsWith('.py') ? pySenders(f, source) : /\.(sh)$|Makefile$/.test(f) ? shellSenders(f, source) : jsSenders(f, source);
    sent.push(...r.sent);
    notChecked.push(...r.notChecked);
  }
  return { sent, notChecked };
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

/** The non-test Go files of apps/backend, tracked, relative to the repository's root. */
function backendFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'apps/backend'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.endsWith('.go') && !p.endsWith('_test.go'))
    .filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile())
    .sort();
}


// --- The JSON fields the backend's handlers read ---

const CTX_TYPE = /^\*?fiber\.Ctx$/;
const GO_NAME = '[A-Za-z_]\\w*';

/**
 * What a handler reads of the body: the field names, or why that cannot be
 * said. `flexible` marks a body parsed by utils.UnmarshalFlexibleJSON, which
 * turns every snake_case key into camelCase before the struct reads it.
 */
type BodyReads = { fields: Set<string>; flexible: boolean } | { why: string };

/** The body parser that rewrites keys before the struct reads them. */
const FLEXIBLE_PARSE = /\bUnmarshalFlexibleJSON\(/;

/** The key UnmarshalFlexibleJSON hands on for a key (snakeToCamel in apps/backend/internal/infrastructure/utils/json.go). */
function snakeToCamel(key: string): string {
  if (!key.includes('_')) return key;
  return key
    .split('_')
    .map((p, i) => (i > 0 && p.length > 0 ? p[0].toUpperCase() + p.slice(1) : p))
    .join('');
}

interface BackendBodies {
  readsOf(handler: string | null): BodyReads;
  contextFunctions: number;
}

/** The type declarations of the package sources by name: a struct's `{ ... }` text, or the rest of the line. */
function goTypes(texts: Iterable<string>): Map<string, string[]> {
  const out = new Map<string, string[]>();
  const put = (name: string, def: string) => out.set(name, [...(out.get(name) ?? []), def]);
  for (const t of texts) {
    for (const m of t.matchAll(new RegExp(String.raw`^type\s+(${GO_NAME})\s+(?=\S)`, 'gm'))) {
      const rest = t.slice(m.index! + m[0].length);
      if (rest.startsWith('struct')) {
        const open = m.index! + m[0].length + rest.indexOf('{');
        put(m[1], t.slice(open, closeOf(t, open)));
      } else if (!rest.startsWith('(')) put(m[1], rest.split('\n')[0].trim());
    }
    for (const b of t.matchAll(/^type\s*\(/gm)) {
      const end = closeOf(t, b.index! + b[0].length - 1);
      const block = t.slice(b.index! + b[0].length, end - 1);
      for (const m of block.matchAll(new RegExp(String.raw`^\t(${GO_NAME})\s+struct\s*\{`, 'gm'))) {
        const open = m.index! + m[0].length - 1;
        put(m[1], block.slice(open, closeOf(block, open)));
      }
    }
  }
  return out;
}

/** The json names of a struct's text (`{ ... }`), following embedded structs of the package. */
function structJsonNames(struct: string, types: Map<string, string[]>, seen: Set<string> = new Set()): string[] {
  const inner = struct.slice(struct.indexOf('{') + 1, struct.lastIndexOf('}'));
  const logical: string[] = [];
  let current = '';
  let depth = 0;
  for (const line of inner.split('\n')) {
    current += (current ? ' ' : '') + line.trim();
    for (const ch of line.replace(/`[^`]*`|"(?:[^"\\]|\\.)*"/g, '')) {
      if (ch === '{') depth++;
      else if (ch === '}') depth--;
    }
    if (depth <= 0) {
      if (current) logical.push(current);
      current = '';
    }
  }
  const names: string[] = [];
  for (const entry of logical) {
    const tag = entry.match(/`[^`]*\bjson:"([^"]*)"[^`]*`\s*$/)?.[1];
    const tagName = tag === undefined ? undefined : tag.split(',')[0];
    if (tagName === '-' && tag === '-') continue;
    const embedded = entry.match(/^\*?([\w.]+)\s*(?:`[^`]*`)?$/);
    if (embedded && !tagName) {
      const bare = embedded[1].split('.').pop()!;
      if (seen.has(bare)) continue;
      seen.add(bare);
      const defs = types.get(bare) ?? [];
      if (defs.length !== 1 || !defs[0].startsWith('{')) throw new CannotRead(`the embedded type ${bare} is not one struct of the backend`);
      names.push(...structJsonNames(defs[0], types, seen));
      continue;
    }
    const head = entry.match(new RegExp(String.raw`^(${GO_NAME}(?:\s*,\s*${GO_NAME})*)\s+\S`));
    if (!head) continue;
    if (tagName) names.push(tagName);
    else for (const n of head[1].split(',')) names.push(n.trim());
  }
  return names;
}

/** The body-reading parts of the backend's Go source, from its files' source keyed by path. */
function backendBodiesFrom(sources: Map<string, string>): BackendBodies {
  const texts = new Map([...sources].map(([f, src]) => [f, blankComments(src)]));
  const funcs = [...texts].flatMap(([f, t]) => goFunctions(f, t));
  const types = goTypes(texts.values());
  const ctxFuncs = funcs.filter((f) => f.params.some((p) => CTX_TYPE.test(p.type)));
  const bare = (f: GoFunc) => f.name.split('.').pop()!;
  const byBare = new Map<string, GoFunc[]>();
  for (const f of ctxFuncs) byBare.set(bare(f), [...(byBare.get(bare(f)) ?? []), f]);
  // A function that hands the bytes it is given to UnmarshalFlexibleJSON parses as flexibly as a direct call.
  const flexibleHelpers = new Set(
    funcs
      .filter((f) => f.params.some((p) => p.type === '[]byte' && new RegExp(String.raw`\bUnmarshalFlexibleJSON\(\s*${p.name}\b`).test(f.body)))
      .map(bare),
  );
  const parsesFlexibly = (stmt: string) =>
    FLEXIBLE_PARSE.test(stmt) || [...stmt.matchAll(new RegExp(String.raw`(?<![\w])(${GO_NAME})\(`, 'g'))].some((m) => flexibleHelpers.has(m[1]));

  /** The field names of the value a variable holds in a function body. */
  const namesOfVariable = (body: string, v: string): string[] => {
    const inline = body.match(new RegExp(String.raw`\bvar\s+${v}\s+struct\s*\{`));
    if (inline) return structJsonNames(body.slice(inline.index! + inline[0].length - 1, closeOf(body, inline.index! + inline[0].length - 1)), types);
    const isMap = new RegExp(String.raw`\bvar\s+${v}\s+map\[`).test(body) || new RegExp(String.raw`\b${v}\s*:?=\s*(?:make\()?map\[`).test(body);
    if (isMap) return [...body.matchAll(new RegExp(String.raw`\b${v}\["((?:[^"\\]|\\.)*)"\]`, 'g'))].map((m) => m[1]);
    const named =
      body.match(new RegExp(String.raw`\bvar\s+${v}\s+\*?(?:[a-z]\w*\.)?(${GO_NAME})\b`)) ??
      body.match(new RegExp(String.raw`\b${v}\s*:?=\s*&?(?:[a-z]\w*\.)?(${GO_NAME})\s*\{`)) ??
      body.match(new RegExp(String.raw`\b${v}\s*:?=\s*new\((?:[a-z]\w*\.)?(${GO_NAME})\)`));
    if (!named) throw new CannotRead(`the type of ${v} is not written in the handler`);
    // A type declared inside the handler is the one its own variable has.
    const local = body.match(new RegExp(String.raw`\btype\s+${named[1]}\s+struct\s*\{`));
    if (local) return structJsonNames(body.slice(local.index! + local[0].length - 1, closeOf(body, local.index! + local[0].length - 1)), types);
    const defs = types.get(named[1]) ?? [];
    if (defs.length === 0) throw new CannotRead(`the type ${named[1]} is not declared in the backend`);
    if (new Set(defs).size > 1) throw new CannotRead(`the type name ${named[1]} is declared more than once`);
    if (!defs[0].startsWith('{')) throw new CannotRead(`the type ${named[1]} is not a struct`);
    return structJsonNames(defs[0], types);
  };

  interface Found {
    fields: Set<string>;
    reads: number;
    /** How many of `reads` go through utils.UnmarshalFlexibleJSON. */
    flexibleReads: number;
    why: string[];
    /** Indexes of this function's parameters the body is read into, each with whether it is read through UnmarshalFlexibleJSON. */
    intoParams: Map<number, boolean>;
  }
  const memo = new Map<GoFunc, Found>();
  const reads = (f: GoFunc, stack: Set<GoFunc>): Found => {
    const known = memo.get(f);
    if (known) return known;
    const out: Found = { fields: new Set(), reads: 0, flexibleReads: 0, why: [], intoParams: new Map() };
    if (stack.has(f)) return out;
    stack.add(f);
    const ctxNames = f.params.filter((p) => CTX_TYPE.test(p.type)).map((p) => p.name);
    const take = (v: string, flexible: boolean) => {
      const at = f.params.findIndex((p) => p.name === v);
      if (at >= 0) {
        out.intoParams.set(at, flexible || (out.intoParams.get(at) ?? false));
        return;
      }
      out.reads++;
      if (flexible) out.flexibleReads++;
      try {
        for (const n of namesOfVariable(f.body, v)) out.fields.add(n);
      } catch (e) {
        if (!(e instanceof CannotRead)) throw e;
        out.why.push(e.message);
      }
    };
    for (const c of ctxNames) {
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.(?:Bind\(\)\.(?:JSON|Body)|BodyParser)\(\s*&?(${GO_NAME})`, 'g'))) take(m[1], false);
      for (const m of f.body.matchAll(new RegExp(String.raw`\b${c}\.Body\(\)`, 'g'))) {
        const from = f.body.lastIndexOf('\n', m.index!) + 1;
        const to = f.body.indexOf('\n', m.index!);
        const stmt = f.body.slice(from, to < 0 ? undefined : to);
        const target = stmt.match(new RegExp(String.raw`&(${GO_NAME})\b`));
        if (target) take(target[1], parsesFlexibly(stmt));
        else if (!/\blen\(/.test(stmt)) {
          out.reads++;
          out.why.push(`${c}.Body() is read without a target the reader can follow`);
        }
      }
      // A helper that is handed the context reads the body for this function.
      for (const m of f.body.matchAll(new RegExp(String.raw`(?<![\w])((?:${GO_NAME}\.)*)(${GO_NAME})\(`, 'g'))) {
        if (m[1] === `${c}.` || m[2] === 'func') continue;
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        if (!args.includes(c)) continue;
        for (const g of byBare.get(m[2]) ?? []) {
          if (g === f) continue;
          const r = reads(g, stack);
          out.reads += r.reads;
          out.flexibleReads += r.flexibleReads;
          for (const n of r.fields) out.fields.add(n);
          out.why.push(...r.why);
          for (const [i, flexible] of r.intoParams) {
            const arg = (args[i] ?? '').replace(/^&/, '');
            if (/^\w+$/.test(arg)) take(arg, flexible);
            else out.why.push(`${bare(g)} reads the body into an argument the reader cannot follow`);
          }
        }
      }
    }
    stack.delete(f);
    memo.set(f, out);
    return out;
  };

  return {
    contextFunctions: ctxFuncs.length,
    readsOf(handler) {
      if (!handler || !/^[\w.]+$/.test(handler) || !handler.includes('.')) return { why: 'the route table does not name a handler method' };
      const parts = handler.split('.');
      const method = parts[parts.length - 1];
      const field = parts.length > 2 ? parts[parts.length - 2] : '';
      let candidates = (byBare.get(method) ?? []).filter((f) => f.receiverType);
      if (candidates.length > 1 && field) {
        const named = candidates.filter((f) => f.receiverType!.toLowerCase().startsWith(field.toLowerCase()));
        if (named.length > 0) candidates = named;
      }
      if (candidates.length !== 1) return { why: `${handler} does not name exactly one handler method` };
      if (!candidates[0].file.startsWith(HANDLERS_DIR)) return { why: `${handler} is not under ${HANDLERS_DIR}` };
      const r = reads(candidates[0], new Set());
      if (r.why.length > 0) return { why: `${handler}: ${r.why[0]}` };
      if (r.reads === 0) return { why: `${handler} reads no body the reader recognises` };
      if (r.flexibleReads > 0 && r.flexibleReads < r.reads) return { why: `${handler} reads the body both through UnmarshalFlexibleJSON and through plain json tags` };
      return { fields: r.fields, flexible: r.flexibleReads > 0 };
    },
  };
}

// --- Comparing ---

const lower = (s: string) => s.toLowerCase();
const keyOf = (file: string, route: string, field: string) => `${file}\0${route}\0${field}`;
const routeOf = (w: { method: string; path: string }) => `${w.method} ${w.path}`;

interface Judgement {
  judged: { sent: SentBody; unread: string[] }[];
  notChecked: NotChecked[];
}

/** Judges each request: the fields it sends that no handler of its route reads. */
function judge(bodies: readonly SentBody[], earlier: readonly NotChecked[], routes: readonly Registration[], backend: BackendBodies): Judgement {
  const judged: Judgement['judged'] = [];
  const notChecked = [...earlier];
  for (const sent of bodies) {
    const matched = routes.filter((r) => (r.method === sent.method || r.method === 'ALL') && routeMatches(segments(r.path), segments(sent.path)));
    if (matched.length === 0) {
      notChecked.push({ file: sent.file, line: sent.line, why: `${routeOf(sent)}: no registered route matches` });
      continue;
    }
    const reads = matched.map((r) => backend.readsOf(r.handler));
    const bad = reads.find((r) => 'why' in r);
    if (bad && 'why' in bad) {
      notChecked.push({ file: sent.file, line: sent.line, why: `${routeOf(sent)}: ${bad.why}` });
      continue;
    }
    // A field is read when one handler of the route reads it under the key that handler's parser hands on.
    const readBy = (f: string) => reads.some((r) => 'fields' in r && [...r.fields].map(lower).includes(lower(r.flexible ? snakeToCamel(f) : f)));
    judged.push({ sent, unread: sent.fields.filter((f) => !readBy(f)) });
  }
  return { judged, notChecked };
}

interface Gap {
  /** The sender's file, relative to the repository's root. */
  file: string;
  /** The line the request is written on when it was listed; the check goes by file, route and field. */
  line: number;
  /** Method and path as the sender shows them; every interpolated segment is written :param. */
  route: string;
  /** The field's name as the sender writes it. */
  field: string;
  /** What a user meets. */
  reason: string;
}

function checkGaps(result: Judgement, gaps: readonly Gap[]) {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.route, g.field)));
  const sent = new Set(result.judged.flatMap((j) => j.sent.fields.map((f) => keyOf(j.sent.file, routeOf(j.sent), f))));
  const missing = new Map<string, string>();
  for (const j of result.judged) {
    for (const f of j.unread) missing.set(keyOf(j.sent.file, routeOf(j.sent), f), `${j.sent.file}:${j.sent.line} ${routeOf(j.sent)} field ${f}`);
  }
  return {
    unlisted: [...missing].filter(([k]) => !listed.has(k)).map(([, v]) => v),
    stale: gaps
      .filter((g) => !missing.has(keyOf(g.file, g.route, g.field)))
      .map((g) => `${g.file} ${g.route} field ${g.field}` + (sent.has(keyOf(g.file, g.route, g.field)) ? ' (now read by the handler)' : ' (no longer sent, or no longer checked)')),
  };
}

/** The fewest requests the reader must check; set from what it finds today. */
const CHECKED_FLOOR = 19;

/** Fields the code sends today that the handler of the route does not read. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'examples/a2a-multi-agent-demo/python/analysis_agent.py',
    line: 45,
    route: 'POST /api/v1/agents',
    field: 'organizationId',
    reason: 'the agent create handler reads no organizationId (the organisation comes from the caller token), so the agent is created in the caller organisation whatever the example sends',
  },
  {
    file: 'scripts/test_a2a_e2e.py',
    line: 286,
    route: 'POST /api/v1/agents',
    field: 'organizationId',
    reason: 'the agent create handler reads no organizationId (the organisation comes from the caller token), so the agent is created in the caller organisation whatever the example sends (the second agent request at line 306 sends it too)',
  },
  {
    file: 'scripts/test_a2a_e2e.py',
    line: 473,
    route: 'POST /api/v1/a2a/consent',
    field: 'expiresAt',
    reason: 'the consent grant handler reads no expiresAt, so the 30-day expiry the script sends is dropped and the consent does not expire as written',
  },
  {
    file: 'tests/e2e/test_drift_e2e.py',
    line: 47,
    route: 'POST /api/v1/agents',
    field: 'rate_limit',
    reason: 'the agent create handler turns rate_limit into rateLimit (UnmarshalFlexibleJSON) and its request struct has no rateLimit, so the value the script sends is dropped and the agent gets the server default',
  },
  {
    file: 'tests/e2e/test_drift_e2e.py',
    line: 47,
    route: 'POST /api/v1/agents',
    field: 'status',
    reason: 'the agent create handler request struct has no status, so the status the script sends is dropped and the agent gets the status the server gives a new agent',
  },
];

describe('JSON body fields the examples, scripts and tests send are ones the backend reads', () => {
  const table = readRouteTable();
  const files = surfaceFiles();
  const senders = readSenders(files);
  const backend = backendBodiesFrom(new Map(backendFiles().map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const result = judge(senders.sent, senders.notChecked, table.routes, backend);

  it('checks a number of requests above the floor, and names those it could not check', () => {
    console.log(`${files.length} files read; ${result.judged.length} requests with a JSON body checked, ${result.notChecked.length} not checked`);
    for (const u of result.notChecked) console.log(`  not checked: ${u.file}:${u.line} ${u.why}`);
    for (const j of result.judged) for (const f of j.unread) console.log(`  GAP ${j.sent.file}:${j.sent.line} ${routeOf(j.sent)} ${f}`);
    expect(files).toContain('scripts/test_a2a_e2e.py');
    expect(files).toContain('tests/scripts/test_auto_verification.sh');
    expect(backend.contextFunctions).toBeGreaterThan(0);
    expect(result.judged.length).toBeGreaterThan(0);
    expect(result.judged.length).toBeGreaterThanOrEqual(CHECKED_FLOOR);
  });

  it('reads the Python, shell and helper senders, each kind at least once', () => {
    const seen = (re: RegExp) => result.judged.filter((j) => re.test(j.sent.file)).length;
    expect(seen(/\.py$/)).toBeGreaterThan(0);
    expect(seen(/\.sh$/)).toBeGreaterThan(0);
    expect(result.judged.some((j) => j.sent.file === 'scripts/lib/aim-backend.sh')).toBe(true);
  });

  it('every field a request sends is read by its handler, apart from the listed gaps, and no listed gap is stale', () => {
    const { unlisted, stale } = checkGaps(result, KNOWN_GAPS);
    const report: string[] = [];
    if (unlisted.length > 0) report.push(`${unlisted.length} JSON field(s) sent that the handler does not read:`, ...unlisted.map((u) => `  ${u}`));
    if (stale.length > 0) report.push(`${stale.length} KNOWN_GAPS entr(y/ies) no longer a gap; remove them from the list:`, ...stale.map((s) => `  ${s}`));
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });

  it('gives every listed gap a file, a line, a route, a field and a one-line reason, once', () => {
    const keys = KNOWN_GAPS.map((g) => keyOf(g.file, g.route, g.field));
    expect(new Set(keys).size).toBe(keys.length);
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/^(?:examples|docs\/examples|scripts|tests|infrastructure\/scripts)\//);
      expect(g.line).toBeGreaterThan(0);
      expect(g.route).toMatch(new RegExp(`^(?:${METHODS.join('|')}) /api/v1/`));
      expect(g.field.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reports a made-up field the handler does not read', () => {
    const made: SentBody[] = [{ file: 'examples/x.py', line: 3, method: 'POST', path: '/api/v1/public/login', fields: ['email', 'no_such_field_for_this_test'] }];
    const r = judge(made, [], table.routes, backend);
    expect(r.judged).toHaveLength(1);
    expect(r.judged[0].unread).toEqual(['no_such_field_for_this_test']);
  });

  it('reads a snake_case key sent to a handler that parses with utils.UnmarshalFlexibleJSON as the camelCase key it becomes', () => {
    // agent_handler.go CreateAgent and UpdateAgent turn display_name into displayName before the struct reads it.
    const fields = ['display_name', 'agent_type', 'talks_to', 'repository_url', 'documentation_url', 'public_key', 'rate_limit', 'status'];
    const made: SentBody[] = [
      { file: 'tests/x.py', line: 1, method: 'POST', path: '/api/v1/agents', fields },
      { file: 'tests/x.py', line: 2, method: 'PUT', path: '/api/v1/agents/:param', fields },
    ];
    const r = judge(made, [], table.routes, backend);
    expect(r.notChecked).toEqual([]);
    expect(r.judged.map((j) => j.unread)).toEqual([
      ['rate_limit', 'status'],
      ['rate_limit', 'status'],
    ]);
  });

  it('keeps a snake_case key unread where the handler decodes with plain json tags', () => {
    const go = (parse: string) =>
      new Map([
        [
          `${HANDLERS_DIR}x_handler.go`,
          `package handlers\n\ntype XRequest struct {\n\tDisplayName string \`json:"displayName"\`\n}\n\nfunc (h *XHandler) Make(c fiber.Ctx) error {\n\tvar req XRequest\n\tif err := ${parse}; err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n`,
        ],
      ]);
    const plain = backendBodiesFrom(go('json.Unmarshal(c.Body(), &req)')).readsOf('h.x.Make');
    const flexible = backendBodiesFrom(go('utils.UnmarshalFlexibleJSON(c.Body(), &req)')).readsOf('h.x.Make');
    expect(plain).toEqual({ fields: new Set(['displayName']), flexible: false });
    expect(flexible).toEqual({ fields: new Set(['displayName']), flexible: true });
    const routes: Registration[] = [{ method: 'POST', path: '/api/v1/x', handler: 'h.x.Make', file: 'x.go', line: 1 }];
    const sent: SentBody[] = [{ file: 'tests/x.py', line: 1, method: 'POST', path: '/api/v1/x', fields: ['display_name', 'displayName'] }];
    expect(judge(sent, [], routes, backendBodiesFrom(go('json.Unmarshal(c.Body(), &req)'))).judged[0].unread).toEqual(['display_name']);
    expect(judge(sent, [], routes, backendBodiesFrom(go('utils.UnmarshalFlexibleJSON(c.Body(), &req)'))).judged[0].unread).toEqual([]);
  });

  it('reads the senders it is built for from small samples', () => {
    const py = pySenders('examples/x.py', 'B = "http://h/api/v1"\nbody = {"a": 1, "b": 2}\nrequests.post(f"{B}/agents/{i}/x", json=body)\nrequests.put(url, json={**extra})\n');
    expect(py.sent).toEqual([{ file: 'examples/x.py', line: 3, method: 'POST', path: '/api/v1/agents/:param/x', fields: ['a', 'b'] }]);
    const sh = shellSenders('scripts/x.sh', "curl -s -X PUT \"$U/api/v1/a/$ID\" \\\n  -d '{\"k\": [1], \"n\": {\"inner\": 1}}'\ncurl -s \"$U/api/v1/b\" -d \"$RUNTIME\"\n");
    expect(sh.sent.map((s) => [s.method, s.path, s.fields])).toEqual([['PUT', '/api/v1/a/:param', ['k', 'n']]]);
    expect(sh.notChecked).toHaveLength(1);
  });
});
