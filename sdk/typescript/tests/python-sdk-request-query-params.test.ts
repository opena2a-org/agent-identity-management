import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every query parameter the shipped Python SDK (sdk/python/aim_sdk) sends to
 * the AIM backend is one the handler of that very route reads.
 *
 * A limit, a filter or a time range the handler never reads comes back as
 * unfiltered data with no error. tests/query-params-sdks-examples.test.ts reads
 * the same senders by line, but where it cannot follow a route to its handler
 * (the /api/v1/sdk-api table) it accepts a name that any handler of the backend
 * reads. Here each parameter is held against its own route's handler, and what
 * cannot be told is listed by name. The tests this one follows export nothing
 * (and importing a test file would run its tests a second time), so the Go
 * readers are repeated from tests/markdown-curl-query-params.test.ts.
 *
 * THE REQUESTS. Every call of _make_request, of a verb or request() on requests,
 * a session or a connection, and of urlopen. Comments and docstrings are not
 * code and are not read. _make_request itself only passes on its caller's
 * method and endpoint, so its callers are read in its place.
 *
 * THE URL AND THE NAMES. The URL is worked out from string literals, f-strings,
 * +, +=, .format(), local variables, module constants and functions of the same
 * file. Anything else is a hole: it may stand for the server's address, one
 * whole path segment or a value, never for a part of a segment or for a name.
 * The names come from the text after ?, from urlencode(...) and "&".join(...),
 * and from params=, through dicts, lists of pairs and what is added to them.
 *
 * THE READS. As in tests/markdown-curl-query-params.test.ts: the handler, the
 * functions it hands its fiber.Ctx to (also through a handler kept in a field),
 * and the route's middleware. Where the context goes to a function that cannot
 * be followed, a name not found is undecided, not a gap.
 *
 * KNOWN_GAPS lists what is sent and not read, UNRESOLVED the requests that
 * cannot be told from the source, and OTHER_SERVERS the requests that do not go
 * to the AIM backend. Each list must match what is found exactly, so none can go
 * stale. The SDK and the backend are left as they are. Nothing is run or sent.
 */

/** A query parameter the SDK sends and the route's handler does not read. */
interface Gap {
  /** The query parameter's name. */
  param: string;
  /** Method and path; a path parameter is written :param. */
  route: string;
  /** The SDK file, relative to the repository's root. */
  file: string;
  /** The function that sends it, with its class. */
  func: string;
  /** For the reader; not matched. */
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  {
    param: 'limit',
    route: 'GET /api/v1/sdk-api/agents/:param/mcp-servers',
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    func: 'list_mcp_servers',
    reason: 'MCPHandler.ListMCPServers reads no query parameter, so the caller gets every MCP server of the organization whatever limit it gives',
  },
  {
    param: 'offset',
    route: 'GET /api/v1/sdk-api/agents/:param/mcp-servers',
    file: 'sdk/python/aim_sdk/integrations/mcp/registration.py',
    func: 'list_mcp_servers',
    reason: 'MCPHandler.ListMCPServers reads no query parameter, so every page a caller asks for is the whole list again',
  },
];

/** A request of the SDK, by where it is written. */
interface Listed {
  file: string;
  func: string;
  /** The call and its URL argument as written, or the query text no request was found for. */
  request: string;
  /** For the reader; not matched. */
  reason: string;
}

/** Requests whose path, method or parameter names cannot be told from the source; one entry each. */
const UNRESOLVED: readonly Listed[] = [
  {
    file: 'sdk/python/aim_sdk/cli.py',
    func: '_probe_failure',
    request: 'requests.get(aim_url)',
    reason: 'asks the address the user gave whether a server answers; the whole URL is the argument aim_url',
  },
  {
    file: 'sdk/python/aim_sdk/demo.py',
    func: '_unreachable_reason',
    request: 'requests.get(aim_url)',
    reason: 'asks the address the user gave whether a server answers; the whole URL is the argument aim_url',
  },
];

/** Requests to servers other than the AIM backend. */
const OTHER_SERVERS: readonly Listed[] = [
  {
    file: 'sdk/python/aim_sdk/grant_client.py',
    func: 'BrokerClient.grant',
    request: 'conn.request("/grant")',
    reason: 'goes to the credential broker, over its Unix socket or http_url',
  },
  {
    file: 'sdk/python/aim_sdk/telemetry/relay.py',
    func: '_default_transport',
    request: 'requests.post(url)',
    reason: 'goes to the OpenA2A Registry, DEFAULT_REGISTRY_URL unless another registry is set',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SDK_DIR = 'sdk/python/aim_sdk';

function trackedFiles(...pathspecs: string[]): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', ...pathspecs], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p !== '' && existsSync(join(REPO_ROOT, p)))
    .sort();
}

// --- The Python source ---

/** Stands in the mask for every character of a string. */
const S = '\u0001';
/** In a worked-out text: a value the source does not tell. */
const HOLE = '\uE000';
/** In a worked-out text: query parameter names the source does not tell. */
const NAMES = '\uE001';

interface PyString {
  start: number;
  end: number;
  /** Lower-cased prefix: '', f, r, b, rb ... */
  prefix: string;
  body: string;
}

/** A text of the same length with comments blanked and strings filled with S, and the strings. */
function scanPython(src: string): { mask: string; strings: PyString[] } {
  const out = src.split('');
  const strings: PyString[] = [];
  const opening = /([rRbBfFuU]{0,2})("""|'''|"|')/y;
  for (let i = 0; i < src.length; ) {
    if (src[i] === '#') {
      while (i < src.length && src[i] !== '\n') out[i++] = ' ';
      continue;
    }
    opening.lastIndex = i;
    const m = /\w/.test(src[i - 1] ?? '') && /\w/.test(src[i]) ? null : opening.exec(src);
    if (!m) {
      i++;
      continue;
    }
    const from = i + m[0].length;
    let end = from;
    while (end < src.length && !src.startsWith(m[2], end)) end += src[end] === '\\' ? 2 : 1;
    const stop = Math.min(end + m[2].length, src.length);
    strings.push({ start: i, end: stop, prefix: m[1].toLowerCase(), body: src.slice(from, end) });
    out.fill(S, i, stop);
    i = stop;
  }
  return { mask: out.join(''), strings };
}

/** Index just past the bracket that closes the one at `open`, in a mask. */
function closeInMask(mask: string, open: number): number {
  let depth = 0;
  for (let i = open; i < mask.length; i++) {
    if ('([{'.includes(mask[i])) depth++;
    else if (')]}'.includes(mask[i]) && --depth === 0) return i + 1;
  }
  return mask.length;
}

/** The mask with everything inside brackets blanked, so that a search finds only the top level. */
function topLevel(mask: string): string {
  let depth = 0;
  return [...mask]
    .map((c) => {
      if (')]}'.includes(c)) depth--;
      const keep = depth === 0;
      if ('([{'.includes(c)) depth++;
      return keep || c === '\n' ? c : ' ';
    })
    .join('');
}

/** The pieces of an expression between the matches of `at` on its top level. */
function splitPython(expr: string, at: RegExp): string[] {
  const top = topLevel(scanPython(expr).mask);
  const out: string[] = [];
  let from = 0;
  for (const m of top.matchAll(at)) {
    out.push(expr.slice(from, m.index!));
    from = m.index! + m[0].length;
  }
  out.push(expr.slice(from));
  return out.map((p) => p.trim());
}

const splitCommas = (expr: string) => splitPython(expr, /,/g).filter((p) => p !== '');

/** The expression without comments, blank edges and the brackets around all of it. */
function bare(expr: string): string {
  const { mask } = scanPython(expr);
  const text = [...expr].map((c, i) => (mask[i] === ' ' && c !== ' ' ? ' ' : c)).join('').trim();
  const inner = scanPython(text).mask;
  if (inner[0] !== '(' || closeInMask(inner, 0) !== inner.length) return text;
  return splitPython(text.slice(1, -1), /,/g).length === 1 ? bare(text.slice(1, -1)) : text;
}

interface Statement {
  start: number;
  end: number;
  indent: number;
  /** The innermost function the statement stands in, or null at the module's level. */
  func: PyFunc | null;
}

interface PyFunc {
  /** With its class and the function around it: AIMClient.list_agents. */
  name: string;
  params: string[];
  parent: PyFunc | null;
  start: number;
  end: number;
}

class PyFile {
  readonly mask: string;
  readonly statements: Statement[] = [];
  readonly funcs: PyFunc[] = [];

  constructor(
    readonly file: string,
    readonly src: string,
  ) {
    this.mask = scanPython(src).mask;
    this.readStatements();
    this.readFunctions();
  }

  private readStatements(): void {
    let depth = 0;
    let start = 0;
    for (let i = 0; i <= this.mask.length; i++) {
      const c = this.mask[i] ?? '\n';
      if ('([{'.includes(c)) depth++;
      else if (')]}'.includes(c)) depth--;
      else if (c === '\n' && ((depth === 0 && this.mask[i - 1] !== '\\') || i === this.mask.length)) {
        const text = this.mask.slice(start, i);
        const indent = text.length - text.trimStart().length;
        if (text.trim() !== '') this.statements.push({ start: start + indent, end: i, indent, func: null });
        start = i + 1;
      }
    }
  }

  private readFunctions(): void {
    const open: { name: string; indent: number; func: PyFunc | null }[] = [];
    const close = (indent: number, end: number) => {
      while (open.length > 0 && open[open.length - 1].indent >= indent) {
        const func = open.pop()!.func;
        if (func) func.end = end;
      }
    };
    for (const s of this.statements) {
      close(s.indent, s.start);
      const parent = [...open].reverse().find((o) => o.func)?.func ?? null;
      s.func = parent;
      const m = /^(?:(class)|(?:async\s+)?def)\s+(\w+)/.exec(this.mask.slice(s.start, s.end));
      if (!m) continue;
      const name = [...open.map((o) => o.name), m[2]].join('.');
      let func: PyFunc | null = null;
      if (!m[1]) {
        const at = this.mask.indexOf('(', s.start);
        const params = splitCommas(this.src.slice(at + 1, closeInMask(this.mask, at) - 1)).flatMap((p) => /^\**(\w+)/.exec(bare(p))?.[1] ?? []);
        func = { name, params, parent, start: s.start, end: this.src.length };
        this.funcs.push(func);
      }
      open.push({ name: m[2], indent: s.indent, func });
    }
  }

  statementAt(offset: number): Statement {
    return this.statements.find((s) => s.start <= offset && offset < s.end)!;
  }

  text(s: Statement): string {
    return this.src.slice(s.start, s.end);
  }
}

// --- The value of a Python expression, as far as the source tells it ---

/** Where an expression stands: names are looked up from here. */
interface Place {
  func: PyFunc | null;
  at: number;
  /** Loop variables of a comprehension, with the expressions they stand for in one round. */
  bound?: ReadonlyMap<string, string>;
}

/** What a name was given before a place: the expressions, and whether something else may have set it. */
interface Given {
  /** Each `=` with the `+=` and the additions that follow it. */
  values: { expr: string; place: Place; more: { kind: string; key: string; expr: string; place: Place }[] }[];
  /** A parameter, a loop variable or a name bound in some other way may be what it holds. */
  other: boolean;
}

/** More values of one expression than this are not told apart. */
const MOST = 64;
const DEEPEST = 25;

class Evaluator {
  /** Starts of the statements that took part in a request. */
  readonly used = new Set<number>();

  constructor(private readonly py: PyFile) {}

  private given(name: string, place: Place): Given | null {
    for (let func = place.func; ; func = func!.parent) {
      const own = func === place.func;
      // A function around this one may set the name after defining it, so all of that function counts.
      const before = this.py.statements.filter((s) => s.func === func && (!own || func === null || s.end <= place.at));
      const out: Given = { values: [], other: func?.params.includes(name) ?? false };
      let found = out.other;
      before.forEach((s, i) => {
        const mask = this.py.mask.slice(s.start, s.end);
        const text = this.py.text(s);
        const at = { func, at: s.start };
        // Every statement up to the place stands in the same block or deeper: this one always ran, and ran last.
        const settles = (own || func === null) && before.slice(i).every((later) => later.indent >= s.indent) && this.indentAt(place) >= s.indent;
        const add = (kind: string, key: string, expr: string) => {
          this.used.add(s.start);
          for (const v of out.values) v.more.push({ kind, key, expr, place: at });
        };
        let m: RegExpExecArray | null;
        if ((m = new RegExp(`^${name}\\s*(?::[^=]+)?=(?!=)`).exec(mask))) {
          if (settles) Object.assign(out, { values: [], other: false });
          this.used.add(s.start);
          out.values.push({ expr: text.slice(m[0].length), place: at, more: [] });
          found = true;
        } else if ((m = new RegExp(`^${name}\\s*\\+=`).exec(mask))) {
          add('+=', '', text.slice(m[0].length));
        } else if ((m = new RegExp(`^${name}\\[`).exec(mask))) {
          const end = closeInMask(mask, m[0].length - 1);
          if (/^\s*=(?!=)/.test(mask.slice(end))) add('key', text.slice(m[0].length, end - 1), '');
        } else if ((m = new RegExp(`^${name}\\.(append|extend|update|setdefault|insert)\\(`).exec(mask))) {
          add(m[1], '', text.slice(m[0].length, closeInMask(mask, m[0].length - 1) - 1));
        } else if (new RegExp(`^(?:async\\s+)?for\\s[^:]*\\b${name}\\b[^:]*\\sin\\s|\\bas\\s+${name}\\b|\\b${name}\\s*:=|^(?:[\\w.\\s()*]+,)*[\\s(*]*${name}\\s*(?:\\)\\s*)?(?:,[\\w.\\s,()*]*)?=(?!=)`).test(mask)) {
          out.other = found = true;
        }
      });
      if (found) return out;
      if (func === null) return null;
    }
  }

  private indentAt(place: Place): number {
    return this.py.statements.find((s) => s.start <= place.at && place.at < s.end)?.indent ?? 0;
  }

  /** The texts an expression may stand for, HOLE and NAMES for what is not told. */
  texts(source: string, place: Place, depth = 0): string[] {
    const expr = bare(source);
    if (depth > DEEPEST || expr === '') return [HOLE];
    const next = (e: string, p: Place = place) => this.texts(e, p, depth + 1);
    const choices = this.choices(expr);
    if (choices) return unique(choices.flatMap((c) => next(c)));
    const sum = splitPython(expr, /\+/g);
    if (sum.length > 1) return product(sum.map((p) => next(p)));

    const { mask, strings } = scanPython(expr);
    if (strings.length > 0 && new RegExp(`^[${S}\\s\\\\]*$`).test(mask)) {
      return product(strings.map((s) => this.literal(s, place, depth)));
    }
    if (/^\w+$/.test(expr) && !/^\d|^(?:None|True|False)$/.test(expr)) {
      const bound = place.bound?.get(expr);
      if (bound !== undefined) return next(bound, { ...place, bound: undefined });
      const given = this.given(expr, place);
      if (!given) return [HOLE];
      const values = given.values.flatMap((v) => {
        const whole = [next(v.expr, v.place), ...v.more.map((a) => (a.kind === '+=' ? next(a.expr, a.place) : [HOLE]))];
        return product(whole);
      });
      return unique([...values, ...(given.other || values.length === 0 ? [HOLE] : [])]);
    }
    const call = this.lastCall(expr, mask);
    if (!call) return [HOLE];
    if (/^(?:\w+\.)*urlencode$/.test(call.callee)) return [this.names(splitCommas(call.args)[0] ?? '', place, depth + 1).map((n) => (n === NAMES ? n : `${n}=${HOLE}`)).join('&')];
    if (call.callee.endsWith('.format')) return next(call.callee.slice(0, -'.format'.length)).map((t) => t.replace(/\{[^{}]*\}/g, HOLE));
    if (call.callee.endsWith('.join')) {
      const glue = next(call.callee.slice(0, -'.join'.length));
      return glue.length === 1 && glue[0] === '&' ? [this.elements(call.args, place, depth + 1).join('&')] : [HOLE];
    }
    // A function of this file: what it returns.
    const named = /^(?:(self|cls)\.)?(\w+)$/.exec(call.callee);
    const owner = named?.[1] ? this.classOf(place.func) : '';
    const func = named && this.py.funcs.find((f) => f.name === `${owner}${named[2]}`);
    if (!func) return [HOLE];
    const returns = this.py.statements.filter((s) => s.func === func && /^return\b/.test(this.py.text(s)));
    returns.forEach((s) => this.used.add(s.start));
    return returns.length === 0 ? [HOLE] : unique(returns.flatMap((s) => next(this.py.text(s).slice('return'.length), { func, at: s.start })));
  }

  /** `Client.` for a method of Client, '' for a function. */
  private classOf(func: PyFunc | null): string {
    let outer = func;
    while (outer?.parent) outer = outer.parent;
    return outer ? outer.name.slice(0, outer.name.lastIndexOf('.') + 1) : '';
  }

  /** The sides of `a if c else b` and of `a or b`, or null. */
  private choices(expr: string): string[] | null {
    const either = splitPython(expr, /\bif\b|\belse\b/g);
    if (either.length >= 3 && !/\bfor\b/.test(topLevel(scanPython(expr).mask))) return [either[0], expr.slice(expr.length - either.slice(2).join(' else ').length)];
    const or = splitPython(expr, /\bor\b/g);
    return or.length > 1 ? or : null;
  }

  /** The callee and arguments when the whole expression is one call. */
  private lastCall(expr: string, mask: string): { callee: string; args: string } | null {
    if (!mask.endsWith(')')) return null;
    for (let i = mask.indexOf('('); i >= 0; i = mask.indexOf('(', closeInMask(mask, i))) {
      if (closeInMask(mask, i) === mask.length) return i === 0 ? null : { callee: expr.slice(0, i).trim(), args: expr.slice(i + 1, -1) };
    }
    return null;
  }

  private literal(s: PyString, place: Place, depth: number): string[] {
    const plain = (t: string) => (s.prefix.includes('r') ? t : t.replace(/\\\n/g, '').replace(/\\(.)/g, '$1'));
    if (!s.prefix.includes('f')) return [plain(s.body)];
    const parts: string[][] = [];
    for (let i = 0, from = 0; i <= s.body.length; i++) {
      const c = s.body[i];
      if ((c === '{' || c === '}') && s.body[i + 1] === c) {
        parts.push([plain(s.body.slice(from, i + 1))]);
        from = ++i + 1;
      } else if (c === '{' || i === s.body.length) {
        parts.push([plain(s.body.slice(from, i))]);
        if (c !== '{') break;
        const end = closeInMask(scanPython(s.body.slice(i)).mask, 0) + i;
        const inside = s.body.slice(i + 1, end - 1);
        // A conversion or a format (!r, :04d) makes the value something else.
        parts.push(splitPython(inside, /!(?!=)|:/g).length > 1 ? [HOLE] : this.texts(inside, place, depth + 1));
        from = end;
        i = end - 1;
      }
    }
    return product(parts);
  }

  /** The keys of a dict, of a list of pairs or of a query text; NAMES for those not told. */
  names(source: string, place: Place, depth = 0): string[] {
    const expr = bare(source);
    if (depth > DEEPEST) return [NAMES];
    const next = (e: string, p: Place = place) => this.names(e, p, depth + 1);
    if (expr === 'None' || expr === '') return [];
    const choices = this.choices(expr);
    if (choices) return unique(choices.flatMap((c) => next(c)));
    const { mask } = scanPython(expr);
    const key = (e: string, p: Place) => this.texts(e, p, depth + 1).map((t) => (/^[\w.\-[\]]+$/.test(t) ? t : NAMES));
    const whole = '([{'.includes(mask[0]) && closeInMask(mask, 0) === mask.length;
    if (whole && /\bfor\b/.test(topLevel(mask.slice(1, -1)))) return [NAMES];
    if (whole && mask[0] === '{') {
      return unique(
        splitCommas(expr.slice(1, -1)).flatMap((entry) => {
          if (entry.startsWith('**')) return next(entry.slice(2));
          const [k, ...value] = splitPython(entry, /:/g);
          return value.length > 0 ? key(k, place) : [NAMES];
        }),
      );
    }
    const pair = (e: string, p: Place) => {
      const inner = bare(e);
      const m = scanPython(inner).mask;
      const parts = '(['.includes(m[0]) && closeInMask(m, 0) === m.length ? splitCommas(inner.slice(1, -1)) : [];
      return parts.length === 2 ? key(parts[0], p) : [NAMES];
    };
    if (whole) return unique(splitCommas(expr.slice(1, -1)).flatMap((e) => pair(e, place)));
    if (/^dict\(/.test(expr) && closeInMask(mask, 4) === mask.length) {
      return unique(
        splitCommas(expr.slice(5, -1)).flatMap((a) => {
          const keyword = /^(\w+)\s*=(?!=)/.exec(a);
          return keyword ? [keyword[1]] : next(a.replace(/^\*\*/, ''));
        }),
      );
    }
    if (/^[A-Za-z_]\w*$/.test(expr)) {
      const given = this.given(expr, place);
      if (!given || given.other || given.values.length === 0) return [NAMES];
      return unique(
        given.values.flatMap((v) => [
          ...next(v.expr, v.place),
          ...v.more.flatMap((a) => {
            if (a.kind === 'key') return key(a.key, a.place);
            if (a.kind === 'append') return pair(a.expr, a.place);
            if (a.kind === 'setdefault') return key(splitCommas(a.expr)[0] ?? '', a.place);
            if (a.kind === 'insert') return [NAMES];
            return next(a.kind === 'update' && /^\w+\s*=(?!=)/.test(a.expr) ? `dict(${a.expr})` : a.expr, a.place);
          }),
        ]),
      );
    }
    return [NAMES];
  }

  /** The texts a list of query pieces holds, for "&".join(...). */
  private elements(source: string, place: Place, depth: number): string[] {
    const expr = bare(source);
    if (depth > DEEPEST) return [NAMES];
    const { mask } = scanPython(expr);
    if (/^[A-Za-z_]\w*$/.test(expr)) {
      const given = this.given(expr, place);
      if (!given || given.other || given.values.length === 0) return [NAMES];
      return given.values.flatMap((v) => [
        ...this.elements(v.expr, v.place, depth + 1),
        ...v.more.flatMap((a) => {
          if (a.kind === 'append') return this.texts(a.expr, a.place, depth + 1);
          return a.kind === '+=' || a.kind === 'extend' ? this.elements(a.expr, a.place, depth + 1) : [NAMES];
        }),
      ]);
    }
    const whole = '(['.includes(mask[0]) && closeInMask(mask, 0) === mask.length;
    const inside = whole ? expr.slice(1, -1) : expr;
    const [element, loop, ...rest] = splitPython(inside, /\bfor\b/g);
    if (loop === undefined) return whole ? splitCommas(inside).flatMap((e) => this.texts(e, place, depth + 1)) : [NAMES];
    // f"{name}={value}" for name, value in (("limit", limit), ("offset", offset)) if value is not None
    const [targets, rows] = splitPython(loop, /\bin\b|\bif\b/g);
    const table = bare(rows ?? '');
    const tableMask = scanPython(table).mask;
    if (rest.length > 0 || !'(['.includes(tableMask[0] ?? ' ') || closeInMask(tableMask, 0) !== tableMask.length) return [NAMES];
    const variables = splitCommas(bare(targets).replace(/^\((.*)\)$/s, '$1'));
    return splitCommas(table.slice(1, -1)).flatMap((row) => {
      const cells = variables.length === 1 ? [row] : splitCommas(bare(row).slice(1, -1));
      if (cells.length !== variables.length) return [NAMES];
      return this.texts(element, { ...place, bound: new Map(variables.map((v, i) => [v, cells[i]])) }, depth + 1);
    });
  }
}

const unique = (items: readonly string[]) => [...new Set(items)];

/** Every way to put one text of each part after another. */
function product(parts: readonly string[][]): string[] {
  let out = [''];
  for (const part of parts) {
    out = unique(out.flatMap((head) => part.map((tail) => head + tail)));
    if (out.length > MOST) return [NAMES];
  }
  return out;
}

// --- The requests ---

/** A request of the SDK, or a query text no request was found for. */
interface Sent {
  file: string;
  func: string;
  /** The call and its URL argument as written. */
  request: string;
  /** Method, path and parameter names of each form the request may take. */
  forms: { method: string; path: string; names: string[] }[];
  /** Why the request cannot be told, or null. */
  why: string | null;
}

const VERBS = ['get', 'post', 'put', 'patch', 'delete', 'head', 'options'];
const HTTP_CLIENT = /(?:^|\.)(?:requests|httpx|aiohttp|_?session|_?http|_?http_client|_?conn|_?connection)$/;
const MAKES_CLIENT = String.raw`(?:requests\.[Ss]ession|httpx\.(?:Async)?Client|aiohttp\.ClientSession|(?:\w+\.)*\w*HTTPS?Connection)\(`;
const WRAPPER = '_make_request';

/** Method, path and names of a worked-out URL, or why they cannot be told. */
function readUrl(method: string, url: string, extra: readonly string[]): Sent['forms'][number] | string {
  // The server's address in front: self.aim_url, aim_url.rstrip("/").
  const text = url.replace(new RegExp(`^${HOLE}+(?=/|$)`), '');
  if (text === '') return 'the whole URL is a value the source does not tell';
  const cut = text.indexOf('?');
  const path = (cut < 0 ? text : text.slice(0, cut)).replace(/(.)\/$/, '$1');
  if (!/^\/(?:api|\.well-known)\//.test(path)) return 'the URL is not the server address and a path of the AIM API';
  const segments = path.split('/').map((s) => (s === HOLE ? ':param' : s));
  if (segments.some((s) => s.includes(HOLE) || s.includes(NAMES))) return 'a path segment is only partly told';
  const pieces = cut < 0 ? [] : text.slice(cut + 1).split('#')[0].split(/[?&]/).filter((p) => p !== '');
  const names = [...pieces.map((p) => /^([\w.\-[\]]+)=/.exec(p)?.[1] ?? NAMES), ...extra];
  if (names.includes(NAMES)) return 'the names of its query parameters are not told';
  if (!/^[A-Z]+$/.test(method)) return 'the method is not told';
  return { method, path: segments.join('/'), names: unique(names) };
}

/** Every request a file of the SDK makes. */
function requestsOf(file: string, src: string): Sent[] {
  const py = new PyFile(file, src);
  const evaluator = new Evaluator(py);
  const out: Sent[] = [];
  const clients = new Set(
    [...py.mask.matchAll(new RegExp(`([\\w.]+)\\s*(?::[^=\\n]+)?=\\s*${MAKES_CLIENT}|\\b${MAKES_CLIENT}[^\\n]*\\)\\s+as\\s+(\\w+)|\\bimport\\s+(?:requests|httpx)\\s+as\\s+(\\w+)`, 'g'))].map((m) => m[1] ?? m[2] ?? m[3]),
  );
  const callRe = new RegExp(`(?<![\\w.])((?:\\w+(?:\\(\\))?\\.)*)(${[WRAPPER, 'request', 'urlopen', ...VERBS].join('|')})\\s*\\(`, 'g');

  for (const m of py.mask.matchAll(callRe)) {
    const receiver = m[1].replace(/\.$/, '');
    const statement = py.statementAt(m.index!);
    if (/^(?:async\s+)?def\s/.test(py.text(statement))) continue;
    if (m[2] !== WRAPPER && m[2] !== 'urlopen' && !HTTP_CLIENT.test(receiver) && !clients.has(receiver)) continue;
    evaluator.used.add(statement.start);

    const open = m.index! + m[0].length - 1;
    const args = splitCommas(src.slice(open + 1, closeInMask(py.mask, open) - 1)).map(bare);
    const keywords = new Map(args.flatMap((a): [string, string][] => {
      const k = /^(\w+)\s*=(?!=)/.exec(a);
      return k ? [[k[1], a.slice(k[0].length).trim()]] : [];
    }));
    const positional = args.filter((a) => !/^\w+\s*=(?!=)/.test(a) && !a.startsWith('*'));
    const methodFirst = m[2] === WRAPPER || m[2] === 'request';
    const url = keywords.get('url') ?? keywords.get('endpoint') ?? positional[methodFirst ? (keywords.has('method') ? 0 : 1) : 0];
    const verb = methodFirst ? (keywords.get('method') ?? positional[0]) : null;
    const place: Place = { func: statement.func, at: statement.start };
    const sent: Sent = { file, func: place.func?.name ?? '<module>', request: `${receiver ? `${receiver}.` : ''}${m[2]}(${(url ?? '').replace(/\s+/g, ' ')})`, forms: [], why: null };

    const urls = url === undefined ? [HOLE] : evaluator.texts(url, place);
    const query = keywords.get('params');
    // Inside the wrapper: the URL is the server's address and its own endpoint, which its callers give.
    if (place.func?.name.split('.').pop() === WRAPPER && urls.every((u) => new RegExp(`^${HOLE}+$`).test(u)) && (query === undefined || place.func.params.includes(query))) continue;
    out.push(sent);

    if (args.some((a) => a.startsWith('*'))) sent.why = 'its arguments are unpacked from a value';
    const extra = query === undefined ? [] : evaluator.names(query, place);
    const methods = verb === null ? [m[2] === 'urlopen' ? (keywords.has('data') || positional.length > 1 ? 'POST' : 'GET') : m[2].toUpperCase()] : evaluator.texts(verb ?? '', place).map((t) => t.toUpperCase());
    for (const method of methods) {
      for (const u of urls) {
        const form = readUrl(method, u, extra);
        if (typeof form === 'string') sent.why ??= form;
        else sent.forms.push(form);
      }
    }
  }

  // Query text that no request above took up is named, not passed over.
  for (const s of py.statements) {
    const text = py.text(s);
    const mask = py.mask.slice(s.start, s.end);
    if (evaluator.used.has(s.start) || new RegExp(`^[${S}\\s]*$`).test(mask) || /^(?:from|import|def|async\s+def)\s/.test(text)) continue;
    const literal = scanPython(text).strings.some((q) => /[?&][A-Za-z_][\w.-]*=/.test(q.body));
    if (!literal && !/\burlencode\s*\(/.test(mask)) continue;
    out.push({ file, func: s.func?.name ?? '<module>', request: text.replace(/\s+/g, ' ').trim(), forms: [], why: 'no request was found that sends this query text' });
  }
  return out;
}

// --- The Go source (as in tests/web-app-api-routes-registered.test.ts) ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
  /** The handler's expression, the call's last argument. */
  handler: string;
  /** The function the expression stands in. */
  func: GoFunc;
  /** Middleware written on the registration, or added by the router it is registered on. */
  middleware: { expr: string; within: GoFunc }[];
}

interface GoFunc {
  /** The name of its package. */
  pkg: string;
  /** The function's name, or Type.method for a method. */
  name: string;
  receiverType: string | null;
  receiverName: string | null;
  params: { name: string; type: string }[];
  results: string;
  body: string;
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

function goFunctions(pkg: string, text: string): GoFunc[] {
  const out: GoFunc[] = [];
  const head = /^func\s+(?:\(\s*(\w+)\s+\*?(\w+)\s*\)\s*)?(\w+)\s*(?:\[[^\]\n]*\])?\(/gm;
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
    const receiverType = m[2] ?? null;
    out.push({
      pkg,
      name: receiverType ? `${receiverType}.${m[3]}` : m[3],
      receiverType,
      receiverName: m[1] ?? null,
      params,
      results: text.slice(paramsEnd, bodyOpen).trim(),
      body: text.slice(bodyOpen, bodyEnd),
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

/** The routes a Go package registers, from its files' source (comments blanked) and its functions. */
function registeredRoutes(
  texts: readonly string[],
  funcs: readonly GoFunc[],
): { routes: Registration[]; uses: Use[] } {
  const consts = goStringConstants([...texts]);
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
  const environment = (f: GoFunc) => {
    const env = new Map<string, Set<string>>();
    for (const [name, set] of paramPrefixes.get(f.name) ?? []) env.set(name, new Set(set));
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*fiber\.New\(/g)) env.set(m[1], new Set(['']));
    const assigns = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(/g)];
    const wrapped = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)].filter((m) => wrapperFactories.has(m[2]));
    for (let changed = true; changed; ) {
      changed = false;
      for (const m of assigns) {
        const base = env.get(m[2]);
        if (!base || env.has(m[1])) continue;
        const arg = callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '';
        const path = evalString(arg, consts);
        if (path === null) continue;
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
      const env = environment(f);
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

  const uses: Use[] = [];
  const routes: Registration[] = [];
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');
  for (const f of funcs) {
    const env = environment(f);
    for (const m of f.body.matchAll(/\b(\w+)\.Use\(/g)) {
      const args = callArgs(f.body, m.index! + m[0].length - 1);
      const path = evalString(args[0] ?? '', consts);
      for (const prefix of env.get(m[1]) ?? []) {
        for (const expr of path === null ? args : args.slice(1)) uses.push({ prefix: prefix + (path ?? ''), expr, within: f });
      }
    }
    // A router made by a wrapper adds the middleware its type's methods name.
    const added = new Map<string, { expr: string; within: GoFunc }[]>();
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)) {
      const type = wrapperFactories.has(m[2]) ? byName.get(m[2])!.results : null;
      if (!type) continue;
      const methods = funcs.filter((g) => g.receiverType === type);
      added.set(
        m[1],
        methods.flatMap((g) => calls(g.body).filter((c) => c.name.startsWith('middleware.')).map((c) => ({ expr: `${c.name}()`, within: g }))),
      );
    }
    for (const m of f.body.matchAll(callRe)) {
      const prefixes = env.get(m[1]);
      if (!prefixes) continue;
      const args = callArgs(f.body, m.index! + m[0].length - 1);
      const add = m[2] === 'Add';
      const path = evalString((add ? args[1] : args[0]) ?? '', consts);
      if (path === null) continue;
      const methods = add
        ? [...(args[0] ?? '').matchAll(/http\.Method(\w+)|"([A-Z]+)"/g)].map((a) => (a[1] ?? a[2]).toUpperCase())
        : [m[2].toUpperCase()];
      for (const prefix of prefixes) {
        const inline = args.slice(add ? 2 : 1, -1).map((expr) => ({ expr, within: f }));
        const middleware = [...inline, ...(added.get(m[1]) ?? [])];
        for (const method of methods) routes.push({ method, path: prefix + path, handler: args[args.length - 1], func: f, middleware });
      }
    }

    const table = TABLE_DRIVEN.find((t) => t.registrar === f.name);
    const tableFunc = table && byName.get(table.table);
    const base = table && consts.get(table.base);
    if (!tableFunc || base === undefined) continue;
    const prefixes = [...(paramPrefixes.get(f.name)?.values() ?? [])].flatMap((s) => [...s]);
    for (const e of tableFunc.body.matchAll(/\{\s*Method:\s*http\.Method(\w+)\s*,\s*Path:\s*([^,}\n]+)/g)) {
      const entry = splitTop(tableFunc.body.slice(e.index! + 1, closeOf(tableFunc.body, e.index!) - 1));
      const handler = entry.flatMap((p) => /^Handler:\s*(.+)$/s.exec(p)?.[1] ?? [])[0];
      const path = evalString(e[2].trim(), consts);
      if (path === null || !handler) continue;
      for (const prefix of prefixes) {
        const middleware = entry.flatMap((p) => calls(p).filter((c) => c.name.startsWith('middleware.')).map((c) => ({ expr: `${c.name}()`, within: tableFunc })));
        routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler, func: tableFunc, middleware });
      }
    }
  }
  return { routes, uses };
}

/** Every call written in a Go text, with its name, its arguments and its span. */
function calls(text: string): { name: string; args: string[]; at: number; end: number }[] {
  return [...text.matchAll(/(?<![\w.)])([A-Za-z_]\w*(?:\.\w+)*)(?:\[[^\]\n]*\])?\(/g)]
    .filter((m) => m[1] !== 'func')
    .map((m) => {
      const open = m.index! + m[0].length - 1;
      return { name: m[1], args: callArgs(text, open), at: m.index!, end: closeOf(text, open) };
    });
}

/** The text between the brace at `open` and the one that closes it. */
function insideBraces(text: string, open: number): string {
  return text.slice(open + 1, closeOf(text, open) - 1);
}

/** The field declarations of a struct's inside, one text each. */
function fieldDeclarations(body: string): string[] {
  const out: string[] = [];
  let start = 0;
  for (let i = 0; i <= body.length; i++) {
    if (i === body.length || body[i] === '\n' || body[i] === ';') {
      const text = body.slice(start, i).trim();
      if (text) out.push(text);
      start = i + 1;
    } else if (body[i] === '`') {
      const end = body.indexOf('`', i + 1);
      i = end < 0 ? body.length - 1 : end;
    } else if ('({['.includes(body[i])) {
      i = closeOf(body, i) - 1;
    }
  }
  return out;
}

// --- From a route to the query parameters its request is read for ---

/** A Use() call: middleware for every route under the prefix. */
interface Use {
  prefix: string;
  expr: string;
  within: GoFunc;
}

interface GoPackage {
  texts: string[];
  funcs: Map<string, GoFunc>;
}

/** What is read of the query string. */
interface Reads {
  /** Names read as written. */
  names: Set<string>;
  /** Names of bound struct fields, lower-cased: the binder ignores case. */
  bound: Set<string>;
  /** Reads whose names this test cannot tell. */
  unknown: string[];
}

class Backend {
  readonly routes: Registration[];
  private readonly uses: Use[];
  private readonly sources = new Map<string, string[]>();
  private readonly packages = new Map<string, GoPackage>();

  /** The Go files' source by path; the routes are read from package main. */
  constructor(files: ReadonlyMap<string, string>) {
    for (const src of files.values()) {
      const name = /^package\s+(\w+)/m.exec(src)?.[1] ?? '';
      this.sources.set(name, [...(this.sources.get(name) ?? []), src]);
    }
    const main = this.pkg('main');
    const registered = main ? registeredRoutes(main.texts, [...main.funcs.values()]) : { routes: [], uses: [] };
    this.routes = registered.routes;
    this.uses = registered.uses;
  }

  private pkg(name: string): GoPackage | null {
    const known = this.packages.get(name);
    if (known) return known;
    const sources = this.sources.get(name);
    if (!sources) return null;
    const texts = sources.map(blankComments);
    const funcs = texts.flatMap((t) => goFunctions(name, t)).map((f): [string, GoFunc] => [f.name, f]);
    const read = { texts, funcs: new Map(funcs) };
    this.packages.set(name, read);
    return read;
  }

  /** The route a request reaches: the match with the most written segments. */
  match(method: string, path: string): Registration | null {
    const asked = path.split('/');
    const matches = this.routes
      .filter((r) => r.method === method || r.method === 'ALL')
      .map((route) => ({ route, segments: route.path.replace(/(.)\/$/, '$1').split('/') }))
      .filter(
        ({ segments }) =>
          segments.length === asked.length && segments.every((s, i) => (s.startsWith(':') ? asked[i] !== '' : s === asked[i])),
      )
      .map(({ route, segments }) => ({ route, written: segments.filter((s) => !s.startsWith(':')).length }));
    return matches.sort((a, b) => b.written - a.written)[0]?.route ?? null;
  }

  /** The function a handler expression of package main stands for. */
  handler(expr: string, within: GoFunc): GoFunc | null {
    const main = this.pkg('main')!;
    // A middleware that wraps the handler: DeferBearerRequests(h.X.Y).
    const wrapped = /^[\w.]+\(([\w.]+)\)$/.exec(expr);
    if (wrapped) return this.handler(wrapped[1], within);
    const parts = expr.split('.');
    if (parts.length === 1) return main.funcs.get(expr) ?? null;
    // A parameter of the registering function, or a local it fills from a call, as main() does.
    const made = new RegExp(`\\b${parts[0]}\\s*:=\\s*(\\w+)\\(`).exec(within.body)?.[1];
    let type = (within.params.find((p) => p.name === parts[0])?.type ?? main.funcs.get(made ?? '')?.results)?.replace(/^\*/, '');
    for (const field of parts.slice(1, -1)) {
      type = type && this.fieldType('main', type, field)?.replace(/^\*/, '');
    }
    if (!type) return null;
    const last = parts[parts.length - 1];
    const [pkg, name] = type.includes('.') ? type.split('.') : ['main', type];
    const method = this.pkg(pkg)?.funcs.get(`${name}.${last}`);
    if (method || pkg !== 'main') return method ?? null;
    // A field of a struct of handlers: find what the package fills it with.
    for (const f of main.funcs.values()) {
      for (const m of f.body.matchAll(new RegExp(`\\b${name}\\{`, 'g'))) {
        const open = m.index! + m[0].length - 1;
        const value = splitTop(f.body.slice(open + 1, closeOf(f.body, open) - 1))
          .flatMap((p) => /^(\w+):\s*([\w.]+)$/.exec(p) ?? [])
          .join('\n');
        const filled = new RegExp(`^${last}\\n([\\w.]+)$`, 'm').exec(value);
        const found = filled && this.handler(filled[1], f);
        if (found) return found;
      }
    }
    return null;
  }

  /** The type of a field of a struct of a package. */
  private fieldType(pkg: string, struct: string, field: string): string | null {
    const body = this.structBody(pkg, struct);
    return body === null ? null : (new RegExp(`^\\s*${field}\\s+(\\*?[\\w.]+)`, 'm').exec(body)?.[1] ?? null);
  }

  /** The inside of a struct type's braces: declared once in the package, or null. */
  private structBody(pkg: string, name: string): string | null {
    const found = (this.pkg(pkg)?.texts ?? []).flatMap((t) =>
      [...t.matchAll(new RegExp(`^type\\s+${name}\\s+struct\\s*\\{`, 'gm'))].map((m) => insideBraces(t, m.index! + m[0].length - 1)),
    );
    return found.length === 1 ? found[0] : null;
  }

  /** The function of the backend a call in `f` names, or null. */
  private callee(pkg: string, f: GoFunc, name: string): { pkg: string; func: GoFunc } | null {
    const parts = name.split('.');
    let home = pkg;
    let key = name;
    if (parts.length === 3 && parts[0] === f.receiverName && f.receiverType) {
      // A handler kept in a field of this one: h.trustScoreHandler.GetTrustScoreHistory(c).
      const type = this.fieldType(pkg, f.receiverType, parts[1])?.replace(/^\*/, '').split('.');
      if (!type) return null;
      home = type.length > 1 ? type[0] : pkg;
      key = `${type[type.length - 1]}.${parts[2]}`;
    } else if (parts.length > 2) return null;
    else if (parts.length === 2 && parts[0] === f.receiverName) key = `${f.receiverType}.${parts[1]}`;
    else if (parts.length === 2) [home, key] = parts;
    const func = this.pkg(home)?.funcs.get(key);
    return func ? { pkg: home, func } : null;
  }

  /** What the handler, its helpers and the route's middleware read; null when the handler cannot be followed. */
  reads(route: Registration): Reads | null {
    const out: Reads = { names: new Set(), bound: new Set(), unknown: [] };
    const handler = this.handler(route.handler, route.func);
    if (!handler) return null;
    const seen = new Set<string>();
    this.collect(handler.pkg, handler, new Map(), out, seen);
    const under = this.uses.filter((u) => u.prefix === '' || route.path === u.prefix || route.path.startsWith(`${u.prefix.replace(/\/$/, '')}/`));
    for (const { expr, within } of [...route.middleware, ...under]) {
      const name = /^([\w.]+?)(?:\(.*\))?$/s.exec(expr)?.[1];
      const found = name ? this.callee(within.pkg, within, name) : null;
      if (found) this.collect(found.pkg, found.func, new Map(), out, seen);
    }
    return out;
  }

  /** Adds the query reads of `f`; `values` holds the string arguments its caller wrote. */
  private collect(pkg: string, f: GoFunc, values: ReadonlyMap<string, string>, out: Reads, seen: Set<string>): void {
    const key = `${pkg}.${f.name} ${JSON.stringify([...values])}`;
    if (seen.has(key)) return;
    seen.add(key);
    // The function's own fiber.Ctx, and those of the closures it returns.
    const ctxs = new Set([
      ...f.params.filter((p) => p.type === 'fiber.Ctx').map((p) => p.name),
      ...[...f.body.matchAll(/\b(\w+)\s+fiber\.Ctx\b/g)].map((m) => m[1]),
    ]);
    const all = calls(f.body);
    const valueOf = (expr: string) => values.get(expr) ?? evalString(expr, goStringConstants(this.pkg(pkg)?.texts ?? []));
    const read = (expr: string) => {
      const name = valueOf(expr);
      if (name === null) out.unknown.push(`${f.name} reads a query parameter named ${expr}`);
      else out.names.add(name);
    };
    for (const ctx of ctxs) {
      for (const m of f.body.matchAll(new RegExp(`(?<![\\w.])${ctx}\\.Query\\(`, 'g'))) {
        read(callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '');
      }
      for (const m of f.body.matchAll(/\bfiber\.Query(?:\[[^\]\n]*\])?\(/g)) {
        const args = callArgs(f.body, m.index! + m[0].length - 1);
        if (args[0] === ctx) read(args[1] ?? '');
      }
      const binds = new RegExp(`(?<![\\w.])${ctx}\\.(?:Bind\\(\\)(?:\\.\\w+\\(\\))*\\.Query|QueryParser)\\(`, 'g');
      for (const m of f.body.matchAll(binds)) {
        this.bindInto(pkg, f, callArgs(f.body, m.index! + m[0].length - 1)[0] ?? '', m.index!, out);
      }
      if (new RegExp(`(?<![\\w.])${ctx}\\.(?:Queries\\(|Request\\(\\)\\.URI\\(\\)\\.(?:QueryArgs|QueryString)\\()`).test(f.body)) {
        out.unknown.push(`${f.name} reads the query string by hand`);
      }
    }
    for (const call of all) {
      const handed = call.args.some((a) => ctxs.has(a));
      const next = this.callee(pkg, f, call.name);
      if (!next && handed && !call.name.startsWith('fiber.')) out.unknown.push(`${f.name} hands its context to ${call.name}, which cannot be followed`);
      // A middleware factory may build on another one, which is given no context here.
      if (!next || (!handed && next.func.results !== 'fiber.Handler')) continue;
      const passed = new Map<string, string>();
      next.func.params.forEach((p, i) => {
        const value = valueOf(call.args[i] ?? '');
        if (value !== null) passed.set(p.name, value);
      });
      this.collect(next.pkg, next.func, passed, out, seen);
    }
  }

  /** Adds the names a binding into `target` (an argument such as &req) of `f`, at offset `at`, reads. */
  private bindInto(pkg: string, f: GoFunc, target: string, at: number, out: Reads): void {
    const variable = /^&?(\w+)$/.exec(target)?.[1] ?? '';
    const before = f.body.slice(0, at);
    const declared = [...before.matchAll(new RegExp(`\\bvar\\s+${variable}\\s+|\\b${variable}\\s*:=\\s*(?:&|new\\()?`, 'g'))].pop();
    const type = declared ? f.body.slice(declared.index! + declared[0].length) : '';
    const inline = /^struct\s*\{/.exec(type);
    let body: string | null = null;
    if (inline) {
      body = insideBraces(type, inline[0].length - 1);
    } else {
      const named = /^(?:(\w+)\.)?(\w+)(?![\w.[])/.exec(type);
      if (named) {
        const local = named[1] ? null : new RegExp(`\\btype\\s+${named[2]}\\s+struct\\s*\\{`).exec(before);
        body = local ? insideBraces(before, local.index + local[0].length - 1) : this.structBody(named[1] ?? pkg, named[2]);
      }
    }
    if (body === null) {
      out.unknown.push(`${f.name} binds the query into ${target}, whose fields cannot be read`);
      return;
    }
    for (const declaration of fieldDeclarations(body)) {
      const tagged = /`([^`]*)`$/.exec(declaration);
      const tag = tagged && /(?:^|\s)query:"([^"]*)"/.exec(tagged[1])?.[1].split(',')[0];
      if (tag === '-') continue;
      if (tag) {
        out.bound.add(tag.toLowerCase());
        continue;
      }
      const rest = (tagged ? declaration.slice(0, tagged.index) : declaration).trim();
      const fields = /^(\w+(?:\s*,\s*\w+)*)\s/.exec(rest)?.[1];
      if (!fields) out.unknown.push(`${f.name} binds the query into a struct that embeds ${rest}`);
      for (const field of (fields ?? '').split(/\s*,\s*/)) if (/^[A-Z]/.test(field)) out.bound.add(field.toLowerCase());
    }
  }
}

// --- The check ---

interface Findings {
  requests: number;
  /** Requests whose method, path and names are told. */
  told: number;
  /** Parameters held against their route's handler. */
  held: string[];
  gaps: { id: string; text: string }[];
  unresolved: { id: string; text: string }[];
  /** The requests to other servers, as listed. */
  elsewhere: string[];
}

const gapId = (g: { file: string; func: string; route: string; param: string }) => `${g.file} ${g.func} ${g.route} ?${g.param}`;
const requestId = (r: { file: string; func: string; request: string }) => `${r.file} ${r.func} ${r.request}`;

function check(sent: readonly Sent[], backend: Backend, otherServers: readonly string[]): Findings {
  const out: Findings = { requests: 0, told: 0, held: [], gaps: [], unresolved: [], elsewhere: [] };
  for (const request of sent) {
    const id = requestId(request);
    if (otherServers.includes(id)) {
      out.elsewhere.push(id);
      continue;
    }
    out.requests++;
    let why = request.why;
    for (const form of request.forms) {
      const route = `${form.method} ${form.path}`;
      const registered = form.names.length > 0 ? backend.match(form.method, form.path) : null;
      const reads = registered && backend.reads(registered);
      for (const param of form.names) {
        const gap = gapId({ ...request, route, param });
        const report = (text: string) => {
          if (!out.gaps.some((g) => g.id === gap)) out.gaps.push({ id: gap, text: `${gap} ${text}` });
        };
        if (!registered) report('is sent to a path no route is registered for');
        else if (!reads) why ??= `the handler ${registered.handler} cannot be followed to a function`;
        else if (reads.names.has(param) || reads.bound.has(param.toLowerCase())) out.held.push(gap);
        else if (reads.unknown.length > 0) why ??= `whether ?${param} is read cannot be told: ${reads.unknown.join('; ')}`;
        else {
          out.held.push(gap);
          report('is not read by the handler of the route');
        }
      }
    }
    if (why === null) out.told++;
    else out.unresolved.push({ id, text: `${id}: ${why}` });
  }
  return out;
}

/** What is found and not listed, and what is listed and not found; an entry stands for one finding. */
function compareWithList(found: readonly { id: string; text: string }[], listed: readonly string[]): { unlisted: string[]; stale: string[] } {
  const left = [...listed];
  const unlisted = found.filter(({ id }) => {
    const at = left.indexOf(id);
    if (at >= 0) left.splice(at, 1);
    return at < 0;
  });
  return { unlisted: unlisted.map((f) => f.text), stale: left.map((id) => `${id}: no longer found; remove the entry`) };
}

const NONE = { unlisted: [], stale: [] };

describe('the Python SDK query parameter checker, on a made-up module and backend', () => {
  const server = new Backend(
    new Map([
      [
        'server/main.go',
        `package main
type Handlers struct {
	Thing *handlers.ThingHandler
}
type sdkAPIHandlers struct {
	ListThings fiber.Handler
}
const sdkAPIBasePath = "/api/v1/sdk-api"
func sdkAPIRouteTable(h sdkAPIHandlers) []sdkAPIRoute {
	return []sdkAPIRoute{
		{Method: http.MethodGet, Path: "/things", Handler: h.ListThings},
	}
}
func mountSDKAPIRoutes(app *fiber.App) {
}
func mount(app *fiber.App, h *Handlers) {
	v1 := app.Group("/api/v1")
	v1.Get("/things/:id/parts", h.Thing.Parts)
	v1.Get("/byhand", h.Thing.ByHand)
	v1.Get("/lost", h.Nobody.Knows)
	v1.Get("/kept", h.Thing.Kept)
	v1.Get("/handed", h.Thing.Handed)
}
func main() {
	app := fiber.New()
	h := newHandlers()
	mount(app, h)
	mountSDKAPIRoutes(app)
	_ = sdkAPIHandlers{
		ListThings: h.Thing.List,
	}
}
func newHandlers() *Handlers { return &Handlers{} }
`,
      ],
      [
        'handlers/thing.go',
        `package handlers
type ThingHandler struct {
	other *OtherHandler
}
func (h *ThingHandler) Kept(c fiber.Ctx) error { return h.other.List(c) }
func (h *OtherHandler) List(c fiber.Ctx) error { _ = c.Query("limit"); return nil }
func (h *ThingHandler) Handed(c fiber.Ctx) error { return h.serve(c) }
func (h *ThingHandler) Parts(c fiber.Ctx) error {
	_ = c.Query("limit") + c.Query("offset") + c.Query("status")
	return nil
}
func (h *ThingHandler) List(c fiber.Ctx) error { return nil }
func (h *ThingHandler) ByHand(c fiber.Ctx) error {
	_ = c.Queries()
	return nil
}
`,
      ],
    ]),
  );
  const parts = '/api/v1/things/:param/parts';
  /** The body of a function `send` of a module, read as the SDK's files are. */
  const module = (...body: string[]) => requestsOf('m.py', ['ROUTE = "/api/v1/things/{id}/parts"', 'def send(self, tid, limit=None, given=None):', ...body.map((l) => `    ${l}`)].join('\n'));
  const forms = (...body: string[]) => module(...body).flatMap((r) => (r.why ? [r.why] : r.forms.map((f) => `${f.method} ${f.path} ${f.names.join(',')}`)));

  it('reads the names of a query written in the URL', () => {
    expect(forms('self._make_request("GET", f"/api/v1/things/{tid}/parts?limit={limit}&offset={0}")')).toEqual([`GET ${parts} limit,offset`]);
    expect(forms('url = f"{self.aim_url}" + ROUTE.format(id=tid) + "?status=" + given', 'requests.post(url, json={})')).toEqual([`POST ${parts} status`]);
    expect(forms(`endpoint = f"/api/v1/things/{tid}/parts"`, 'if limit:', '    endpoint += f"?limit={limit}"', 'return self._make_request(method="GET", endpoint=endpoint)')).toEqual([`GET ${parts} limit`]);
    expect(forms(`path = "/api/v1/a?x=1" if limit else "/api/v1/b?y=1"`, 'self.session.get(self.aim_url + path)')).toEqual(['GET /api/v1/a x', 'GET /api/v1/b y']);
  });

  it('reads the names of dicts, lists of pairs, urlencode and join', () => {
    const call = 'requests.get(f"{url}/api/v1/things", params=params, timeout=3)';
    expect(forms('params = {"limit": limit, **{"offset": 0}}', 'if given:', '    params["status"] = given', call)).toEqual(['GET /api/v1/things limit,offset,status']);
    expect(forms('params = dict(limit=1)', 'params.update({"offset": 0})', 'params.setdefault("status", 1)', call)).toEqual(['GET /api/v1/things limit,offset,status']);
    expect(forms('pairs = [("limit", min(limit, 100))]', 'pairs.append(("status", given))', 'q = urlencode(pairs)', 'self._make_request("GET", f"/api/v1/things?{q}")')).toEqual(['GET /api/v1/things limit,status']);
    expect(forms(`self._make_request("GET", f"/api/v1/things?{urlencode({'limit': limit})}")`)).toEqual(['GET /api/v1/things limit']);
    expect(
      forms('query = [', '    f"{name}={value}"  # a pair', '    for name, value in (("limit", limit), ("offset", 0))', '    if value is not None', ']', 'path = "/api/v1/things"', 'if query:', '    path += "?" + "&".join(query)', 'self._make_request("GET", path)'),
    ).toEqual(['GET /api/v1/things limit,offset']);
    expect(forms('q = "a=1"', 'q = "b=1"', 'self._make_request("GET", f"/api/v1/things?{q}")')).toEqual(['GET /api/v1/things b']);
  });

  it('names a request it cannot tell instead of guessing', () => {
    const names = 'the names of its query parameters are not told';
    expect(forms('self._make_request("GET", f"/api/v1/things?{given}")')).toEqual([names]);
    expect(forms('requests.get(f"{url}/api/v1/things", params=given)')).toEqual([names]);
    expect(forms('if limit:', '    given = {"limit": limit}', 'requests.get(f"{url}/api/v1/things", params=given)')).toEqual([names]);
    expect(forms('params = {}', 'params[given] = 1', 'requests.get(f"{url}/api/v1/things", params=params)')).toEqual([names]);
    expect(forms('requests.get(given)')).toEqual(['the whole URL is a value the source does not tell']);
    expect(forms('self._make_request("GET", f"/api/v1/things{given}")')).toEqual(['a path segment is only partly told']);
    expect(forms('self._make_request(given, "/api/v1/things?limit=1")')).toEqual(['the method is not told']);
    expect(forms('requests.get(*given)')).toHaveLength(1);
    expect(forms('query = urlencode({"limit": 1})', 'other(query)')).toEqual(['no request was found that sends this query text']);
  });

  it('leaves out comments, docstrings, other calls and the wrapper that passes its endpoint on', () => {
    expect(forms('"""requests.get("/api/v1/things?limit=1")"""', '# requests.get("/api/v1/things?limit=1")', 'given.get("limit")')).toEqual([]);
    const wrapper = ['class Client:', '    def _make_request(self, method, endpoint):', '        url = f"{self.aim_url}{endpoint}"', '        return self.session.request(method=method, url=url)'];
    expect(requestsOf('m.py', wrapper.join('\n'))).toEqual([]);
    expect(requestsOf('m.py', wrapper.join('\n').replace('{endpoint}', '{endpoint}?tenant=1'))).toHaveLength(1);
  });

  it('holds each parameter against the handler of its own route', () => {
    const run = (endpoint: string) => check(module(`self._make_request("GET", ${endpoint})`), server, []);
    const found = run('f"/api/v1/things/{tid}/parts?limit=1&colour=red"');
    expect(found.gaps.map((g) => g.text)).toEqual([`m.py send GET ${parts} ?colour is not read by the handler of the route`]);
    expect(found.held).toHaveLength(2);
    const id = gapId({ file: 'm.py', func: 'send', route: `GET ${parts}`, param: 'colour' });
    expect(compareWithList(found.gaps, [])).toEqual({ unlisted: [found.gaps[0].text], stale: [] });
    expect(compareWithList(found.gaps, [id])).toEqual(NONE);
    expect(compareWithList([], [id]).stale).toHaveLength(1);
    expect(compareWithList([...found.gaps, ...found.gaps], [id]).unlisted).toHaveLength(1);
    // limit is read by another handler, not by this one.
    expect(run('"/api/v1/sdk-api/things?limit=1"').gaps).toHaveLength(1);
    expect(run('"/api/v1/nowhere?limit=1"').gaps[0].text).toContain('no route is registered');
    expect(run('"/api/v1/byhand?limit=1"').unresolved[0].text).toContain('reads the query string by hand');
    expect(run('"/api/v1/kept?limit=1&offset=2"').gaps.map((g) => g.id)).toEqual(['m.py send GET /api/v1/kept ?offset']);
    expect(run('"/api/v1/handed?limit=1"').unresolved[0].text).toContain('hands its context to h.serve');
    expect(run('"/api/v1/lost?limit=1"').unresolved[0].text).toContain('cannot be followed');
  });
});

describe('the query parameters the Python SDK sends are ones the backend reads on that route', () => {
  const files = trackedFiles(SDK_DIR).filter((f) => f.endsWith('.py'));
  const sent = files.flatMap((f) => requestsOf(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const goFiles = trackedFiles('apps/backend/cmd/server', 'apps/backend/internal').filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'));
  const backend = new Backend(new Map(goFiles.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const found = check(sent, backend, OTHER_SERVERS.map(requestId));

  it('resolves requests of the SDK and holds their parameters against handlers', () => {
    console.log(
      `${files.length} Python files, ${found.requests} requests to the AIM backend, ${found.told} told, ${found.held.length} query parameters held against a handler, ` +
        `${found.gaps.length} gaps, ${found.unresolved.length} unresolved, ${found.elsewhere.length} requests to other servers`,
    );
    expect(found.told).toBeGreaterThan(0);
    expect(found.held.length).toBeGreaterThan(0);
  });

  it('every parameter sent is read, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.gaps, KNOWN_GAPS.map(gapId))).toEqual(NONE);
  });

  it('every request that cannot be resolved is listed, and no listed one is stale', () => {
    expect(compareWithList(found.unresolved, UNRESOLVED.map(requestId))).toEqual(NONE);
  });

  it('every request listed as going to another server is still made', () => {
    expect(compareWithList(found.elsewhere.map((id) => ({ id, text: id })), OTHER_SERVERS.map(requestId))).toEqual(NONE);
  });

  it('gives every listed entry a one-line reason', () => {
    for (const { reason } of [...KNOWN_GAPS, ...UNRESOLVED, ...OTHER_SERVERS]) expect(reason).toMatch(/^\S.*$/);
  });
});
