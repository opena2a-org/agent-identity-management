import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every path parameter a backend handler reads is one its route declares.
 *
 * Fiber's c.Params("agent_id") answers "" on a route written /agents/:id. The
 * handler then answers wrongly for every caller, and go build, go vet and a
 * handler test that mounts its own route do not see it. This test reads the Go
 * source under apps/backend as text and compares the two. Nothing is run and
 * nothing is sent. The readers it shares with
 * tests/markdown-curl-body-fields.test.ts are repeated here, since importing a
 * test file would run its tests a second time.
 *
 * THE ROUTES. The calls that register a route on a fiber app, group or router,
 * whether or not anything calls the function they stand in, with the prefixes of the groups they stand in, the routes registered through
 * agentBoundRouter, and the entries of the SDK API's route table. The names a
 * path declares are read as fiber v3 reads them: :name, :name?, :name<int>, and
 * * and +, which are read as *1, *2 and +1, +2. Names match whatever their case,
 * as fiber's do unless its CaseSensitive setting is on.
 *
 * THE HANDLER. The last argument of the registration, followed to its function:
 * a method of a handler struct, a field that carries one, an inline function, a
 * function that returns a handler, or a handler another function wraps. A
 * handler on several routes is checked against each. The middleware in front of
 * the handler is not checked.
 *
 * THE READS. c.Params("name") and fiber.Params[T](c, "name") in the handler's
 * body, its closures included.
 *
 * MISMATCHES lists the reads of today that the route does not declare, and
 * CANNOT_TELL what this test cannot decide: a name that is not written as text,
 * a read in a helper the handler hands its fiber.Ctx to, a call, a handler or a
 * registration that cannot be followed. In both an unlisted finding fails, and
 * so does an entry that no longer applies, so the lists only shrink. The
 * backend is left as it is; the lists are the hand-over.
 */

/** A path parameter a handler reads and its route does not declare. */
interface Mismatch {
  /** Method and full path, as registered. */
  route: string;
  /** Type.Method of the handler. */
  handler: string;
  /** The name the handler asks for. */
  param: string;
  /** For the reader; not matched. */
  reason: string;
}

/** Something about a route that this test cannot decide. */
interface Undecided {
  /** Method and full path, as registered. */
  route: string;
  /** Type.Method of the handler. */
  handler: string;
  /** What was found, in the words of the failure message. */
  found: string;
  /** For the reader; not matched. */
  reason: string;
}

const MISMATCHES: readonly Mismatch[] = [
  {
    route: 'GET /api/v1/a2a/consensus/:agentId/:skillId',
    handler: 'A2AHandler.GetConsensusStatus',
    param: 'id',
    reason: 'the handler serves two routes and asks for id only when agentId is empty; this route declares agentId',
  },
  {
    route: 'GET /api/v1/a2a/agents/:id/skills/:skillId/consensus',
    handler: 'A2AHandler.GetConsensusStatus',
    param: 'agentId',
    reason: 'the handler serves two routes and asks for agentId first, then for the id this route declares',
  },
];

const CANNOT_TELL: readonly Undecided[] = [
  {
    route: 'GET /api/v1/agents/:id/trust-score',
    handler: 'AgentHandler.GetAgentTrustScore',
    found: 'read in the helper TrustScoreHandler.GetTrustScore: c.Params("id")',
    reason: 'passes the request on to the trust score handler, which reads the agent; the route declares id',
  },
  {
    route: 'GET /api/v1/agents/:id/trust-score/history',
    handler: 'AgentHandler.GetAgentTrustScoreHistory',
    found: 'read in the helper TrustScoreHandler.GetTrustScoreHistory: c.Params("id")',
    reason: 'passes the request on to the trust score handler, which reads the agent; the route declares id',
  },
  {
    route: 'POST /api/v1/agents/:id/trust-score/recalculate',
    handler: 'AgentHandler.RecalculateAgentTrustScore',
    found: 'read in the helper TrustScoreHandler.CalculateTrustScore: c.Params("id")',
    reason: 'passes the request on to the trust score handler, which reads the agent; the route declares id',
  },
  {
    route: 'GET /api/v1/alert-channels/:id',
    handler: 'AlertChannelHandler.GetAlertChannel',
    found: 'read in the helper AlertChannelHandler.loadChannel: c.Params("id")',
    reason: 'the helper loads the channel for each of its handlers; the route declares id',
  },
  {
    route: 'PUT /api/v1/alert-channels/:id',
    handler: 'AlertChannelHandler.UpdateAlertChannel',
    found: 'read in the helper AlertChannelHandler.loadChannel: c.Params("id")',
    reason: 'the helper loads the channel for each of its handlers; the route declares id',
  },
  {
    route: 'DELETE /api/v1/alert-channels/:id',
    handler: 'AlertChannelHandler.DeleteAlertChannel',
    found: 'read in the helper AlertChannelHandler.loadChannel: c.Params("id")',
    reason: 'the helper loads the channel for each of its handlers; the route declares id',
  },
  {
    route: 'POST /api/v1/alert-channels/:id/test',
    handler: 'AlertChannelHandler.TestAlertChannel',
    found: 'read in the helper AlertChannelHandler.loadChannel: c.Params("id")',
    reason: 'the helper loads the channel for each of its handlers; the route declares id',
  },
  {
    route: 'GET /api/v1/verifications/:id',
    handler: 'VerificationHandler.GetVerification',
    found: 'read in the helper parseVerificationIDParam: c.Params("id")',
    reason: 'the helper parses the verification id for each of its handlers; the route declares id',
  },
  {
    route: 'GET /api/v1/pam/approvals/:id',
    handler: 'PAMHandler.GetApproval',
    found: 'read in the helper PAMHandler.loadApproval: c.Params("id")',
    reason: 'the helper loads the approval request for each of its handlers; the route declares id',
  },
  {
    route: 'POST /api/v1/pam/approvals/:id/decision',
    handler: 'PAMHandler.DecideApproval',
    found: 'read in the helper PAMHandler.loadApproval: c.Params("id")',
    reason: 'the helper loads the approval request for each of its handlers; the route declares id',
  },
  {
    route: 'POST /api/v1/pam/emergencies/:id/extend',
    handler: 'PAMHandler.ExtendEmergency',
    found: 'read in the helper PAMHandler.loadEmergency: c.Params("id")',
    reason: 'the helper loads the declaration for each of its handlers; the route declares id',
  },
  {
    route: 'POST /api/v1/pam/emergencies/:id/revoke',
    handler: 'PAMHandler.RevokeEmergency',
    found: 'read in the helper PAMHandler.loadEmergency: c.Params("id")',
    reason: 'the helper loads the declaration for each of its handlers; the route declares id',
  },
  {
    route: 'POST /api/v1/pam/campaigns/:id/decisions',
    handler: 'PAMHandler.RecordCertificationDecision',
    found: 'read in the helper PAMHandler.loadCampaign: c.Params("id")',
    reason: 'the helper loads the campaign for each of its handlers; the route declares id',
  },
  {
    route: 'GET /api/v1/pam/campaigns/:id/decisions',
    handler: 'PAMHandler.ListCertificationDecisions',
    found: 'read in the helper PAMHandler.loadCampaign: c.Params("id")',
    reason: 'the helper loads the campaign for each of its handlers; the route declares id',
  },
  {
    route: 'GET /api/v1/sdk-api/verifications/:id',
    handler: 'VerificationHandler.GetVerificationSDK',
    found: 'read in the helper parseVerificationIDParam: c.Params("id")',
    reason: 'the helper parses the verification id for each of its handlers; the route declares id',
  },
  {
    route: 'POST /api/v1/sdk-api/verifications/:id/execution-status',
    handler: 'VerificationHandler.UpdateExecutionStatus',
    found: 'read in the helper parseVerificationIDParam: c.Params("id")',
    reason: 'the helper parses the verification id for each of its handlers; the route declares id',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const BACKEND = 'apps/backend/';
/** The module path in apps/backend/go.mod, in front of the folder in an import. */
const MODULE = 'github.com/opena2a-org/agent-identity-management/apps/backend/';

/** The backend's Go files without its tests, by path under apps/backend. */
function backendSources(): Map<string, string> {
  const files = execFileSync('git', ['ls-files', '-z', '--cached', '--', BACKEND], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.endsWith('.go') && !p.endsWith('_test.go') && !p.includes('/testdata/'))
    .filter((p) => existsSync(join(REPO_ROOT, p)));
  return new Map(files.map((p) => [p.slice(BACKEND.length), readFileSync(join(REPO_ROOT, p), 'utf8')]));
}

// --- The Go source (as in tests/markdown-curl-body-fields.test.ts) ---

interface GoFile {
  /** The folder, which is what an import names. */
  dir: string;
  /** The source, comments blanked. */
  text: string;
  /** The folders of the backend's packages it imports, by the name it uses for them. */
  imports: Map<string, string>;
}

interface GoFunc {
  file: GoFile;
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

/** The pieces between the bracket at `open` and the one that closes it. */
function insideOf(text: string, open: number): string[] {
  return splitTop(text.slice(open + 1, closeOf(text, open) - 1));
}

/** Every call written in a Go text, with its name and its arguments. */
function calls(text: string): { name: string; args: string[] }[] {
  return [...text.matchAll(/(?<![\w.)])([A-Za-z_]\w*(?:\.\w+)*)(?:\[[^\]\n]*\])?\(/g)]
    .filter((m) => m[1] !== 'func')
    .map((m) => ({ name: m[1], args: insideOf(text, m.index! + m[0].length - 1) }));
}

/** The function whose parameter list opens at `open`, or null where it has no body. */
function readFunction(file: GoFile, name: string, receiver: { type: string; name: string } | null, text: string, open: number): GoFunc | null {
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
  if (bodyOpen < 0) return null;
  const params: { name: string; type: string }[] = [];
  let pendingType = '';
  for (const piece of insideOf(text, open).reverse()) {
    const p = piece.match(/^(\w+)\s+([\s\S]+)$/);
    if (p) pendingType = p[2].trim();
    params.unshift({ name: p ? p[1] : piece, type: pendingType });
  }
  return {
    file,
    name: receiver ? `${receiver.type}.${name}` : name,
    receiverType: receiver?.type ?? null,
    receiverName: receiver?.name ?? null,
    params,
    results: text.slice(paramsEnd, bodyOpen).trim(),
    body: text.slice(bodyOpen, closeOf(text, bodyOpen)),
  };
}

function goFunctions(file: GoFile): GoFunc[] {
  const head = /^func\s+(?:\(\s*(?:(\w+)\s+)?\*?(\w+)(?:\[[^\]\n]*\])?\s*\)\s*)?(\w+)\s*(?:\[[^\]\n]*\])?\(/gm;
  return [...file.text.matchAll(head)].flatMap(
    (m) => readFunction(file, m[3], m[2] ? { type: m[2], name: m[1] ?? '' } : null, file.text, m.index! + m[0].length - 1) ?? [],
  );
}

/** A package's string constants, evaluated (a constant may concatenate others). */
function goStringConstants(texts: readonly string[]): Map<string, string> {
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
      const v = out.has(name) ? null : evalString(expr, out);
      if (v === null) continue;
      out.set(name, v);
      changed = true;
    }
  }
  return out;
}

/** A Go string expression of literals and known constants joined by +, or null. */
function evalString(expr: string, consts: ReadonlyMap<string, string>): string | null {
  let out = '';
  // A literal may hold a +, which is a placeholder in a path.
  for (const part of expr.match(/"(?:[^"\\]|\\.)*"|`[^`]*`|[^+"`]+|\+/g) ?? ['']) {
    const text = part.trim();
    let m: RegExpMatchArray | null;
    if (text === '+' || (text === '' && expr.trim() !== '')) continue;
    if ((m = text.match(/^"((?:[^"\\]|\\.)*)"$/))) out += m[1].replace(/\\(.)/g, '$1');
    else if ((m = text.match(/^`([^`]*)`$/))) out += m[1];
    else if (consts.has(text)) out += consts.get(text)!;
    else return null;
  }
  return out;
}

// --- The names a route's path declares (as parseRoute in fiber v3's path.go) ---

function declaredParams(path: string): string[] {
  const names: string[] = [];
  let stars = 0;
  let pluses = 0;
  for (let i = 0; i < path.length; i++) {
    if (path[i] === '\\') i++;
    else if (path[i] === '*') names.push(`*${++stars}`);
    else if (path[i] === '+') names.push(`+${++pluses}`);
    else if (path[i] === ':') {
      const name = /^[^?:\\/.<-]*/.exec(path.slice(i + 1))![0];
      i += name.length;
      if (path[i + 1] === '<') {
        // A constraint may hold any of the characters that end a name.
        const end = /[^\\]>/.exec(path.slice(i + 1));
        i = end ? i + 1 + end.index + 1 : path.length;
      }
      if (name) names.push(name);
    }
  }
  return names;
}

/** The name fiber looks up for the one a handler asks for. */
const lookedUp = (name: string) => (name === '*' || name === '+' ? `${name}1` : name).toLowerCase();

const declares = (path: string, name: string) => declaredParams(path).some((p) => p.toLowerCase() === lookedUp(name));

// --- The routes ---

interface Registration {
  /** Upper-case method, or ALL for fiber's All(). */
  method: string;
  path: string;
  /** The handler's expression, the call's last argument. */
  handler: string;
  /** The function the expression stands in. */
  func: GoFunc;
}

/** A registration whose path cannot be read: the call as written and why. */
interface Unread {
  call: string;
  func: GoFunc;
  why: string;
}

/** A read of a path parameter: its name, or null where the name is not written as text. */
interface ParamRead {
  name: string | null;
  text: string;
}

const APP_TYPE = /^\*?fiber\.App$/;
const ROUTER_TYPE = /^(?:\*?fiber\.(?:App|Group)|fiber\.Router)$/;
const REGISTERS = /\.(Get|Post|Put|Patch|Delete|Head|Options|Connect|Trace|All|Add|Mount|Route|RouteChain)\(/g;
/** Ways to register routes that the backend does not use and this test does not read. */
const NOT_READ = ['Mount', 'Route', 'RouteChain'];

/**
 * Table-driven registrations: a function that mounts routes in a loop over a
 * table; the table function's entries give each method and path, with the
 * base path in front.
 */
const TABLE_DRIVEN = [{ registrar: 'mountSDKAPIRoutes', table: 'sdkAPIRouteTable', base: 'sdkAPIBasePath' }];

interface GoPackage {
  files: GoFile[];
  funcs: GoFunc[];
  byName: Map<string, GoFunc>;
  consts: Map<string, string>;
}

class Backend {
  readonly routes: Registration[] = [];
  readonly unread: Unread[] = [];
  readonly packages = new Map<string, GoPackage>();

  /** The Go files' source, by path under apps/backend. */
  constructor(sources: ReadonlyMap<string, string>) {
    for (const [path, src] of sources) {
      const text = blankComments(src);
      const dir = path.replace(/\/?[^/]*$/, '');
      const imports = new Map<string, string>();
      for (const m of text.split(/^(?:func|type|var|const)\b/m)[0].matchAll(/(?:(\w+)[ \t]+)?"([^"\n]+)"/g)) {
        if (!m[2].startsWith(MODULE)) continue;
        const alias = m[1] === 'import' ? undefined : m[1];
        imports.set(alias ?? m[2].replace(/^.*\//, ''), m[2].slice(MODULE.length));
      }
      const file = { dir, text, imports };
      const pkg: GoPackage = this.packages.get(dir) ?? { files: [], funcs: [], byName: new Map(), consts: new Map() };
      pkg.files.push(file);
      for (const f of goFunctions(file)) {
        pkg.funcs.push(f);
        pkg.byName.set(f.name, f);
      }
      this.packages.set(dir, pkg);
    }
    for (const pkg of this.packages.values()) {
      pkg.consts = goStringConstants(pkg.files.map((f) => f.text));
      if (pkg.files.some((f) => /\bfiber\./.test(f.text))) this.readRoutes(pkg);
    }
  }

  private readRoutes(pkg: GoPackage): void {
    const { funcs, consts } = pkg;
    // A wrapper type: a type of the package with its own Get, Post or like method that takes handlers.
    const wrapperTypes = new Set(
      funcs
        .filter((f) => f.receiverType && /\.(Get|Post|Put|Patch|Delete|All)$/.test(f.name) && f.params.some((p) => /fiber\.Handler$/.test(p.type)))
        .map((f) => f.receiverType!),
    );
    const wrapperFactories = new Set(funcs.filter((f) => !f.receiverType && wrapperTypes.has(f.results)).map((f) => f.name));

    /** Prefixes each function's router parameters receive: none for an app, the callers' for a group. */
    const paramPrefixes = new Map<GoFunc, Map<string, Set<string>>>();
    for (const f of funcs) {
      const routers = f.params.filter((p) => ROUTER_TYPE.test(p.type));
      if (routers.length > 0) {
        paramPrefixes.set(f, new Map(routers.map((p) => [p.name, new Set(APP_TYPE.test(p.type) ? [''] : [])])));
      }
    }

    /** The router variables of one function and their prefixes, as far as they resolve now. */
    const environment = (f: GoFunc) => {
      const env = new Map<string, Set<string>>();
      for (const [name, set] of paramPrefixes.get(f) ?? []) env.set(name, new Set(set));
      for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*fiber\.New\(/g)) env.set(m[1], new Set(['']));
      const groups = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\.Group\(/g)];
      const wrapped = [...f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)\(/g)].filter((m) => wrapperFactories.has(m[2]));
      for (let changed = true; changed; ) {
        changed = false;
        for (const m of [...groups, ...wrapped]) {
          if (env.has(m[1])) continue;
          const args = insideOf(f.body, m.index! + m[0].length - 1);
          const group = groups.includes(m);
          const from = env.get(group ? m[2] : (args.find((a) => env.has(a)) ?? ''));
          const path = group ? evalString(args[0] ?? '', consts) : '';
          if (!from || path === null) continue;
          env.set(m[1], new Set([...from].map((p) => p + path)));
          changed = true;
        }
      }
      return env;
    };

    // Propagate the prefixes from callers to router parameters until nothing changes.
    for (let changed = true; changed; ) {
      changed = false;
      for (const f of funcs) {
        if (!/fiber\./.test(f.params.map((p) => p.type).join() + f.body)) continue;
        const env = environment(f);
        for (const [g, prefixes] of paramPrefixes) {
          if (g === f || g.receiverType) continue;
          for (const m of f.body.matchAll(new RegExp(`(?<![.\\w])${g.name}\\(`, 'g'))) {
            const args = insideOf(f.body, m.index! + m[0].length - 1);
            g.params.forEach((p, i) => {
              const to = prefixes.get(p.name);
              for (const prefix of (to && env.get(args[i] ?? '')) ?? []) {
                if (to!.has(prefix)) continue;
                to!.add(prefix);
                changed = true;
              }
            });
          }
        }
      }
    }

    const push = (method: string, path: string, handler: string, func: GoFunc) =>
      this.routes.push({ method, path: path.replace(/(.)\/$/, '$1'), handler, func });

    for (const f of funcs) {
      const table = TABLE_DRIVEN.find((t) => t.registrar === f.name);
      if (table) {
        const prefixes = [...(paramPrefixes.get(f)?.values() ?? [])].flatMap((s) => [...s]);
        const entries = pkg.byName.get(table.table);
        const base = consts.get(table.base);
        const open = entries ? /\breturn\s*\[\]\w+\{/.exec(entries.body) : null;
        if (!entries || !open || base === undefined || prefixes.length === 0) {
          this.unread.push({ call: `${table.table}()`, func: f, why: 'the route table cannot be read' });
          continue;
        }
        for (const entry of insideOf(entries.body, open.index + open[0].length - 1)) {
          const fields = new Map(insideOf(entry, entry.indexOf('{')).flatMap((p) => {
            const m = /^(\w+):\s*([\s\S]+)$/.exec(p);
            return m ? [[m[1], m[2]] as const] : [];
          }));
          const method = /^http\.Method(\w+)$/.exec(fields.get('Method') ?? '')?.[1];
          const path = evalString(fields.get('Path') ?? '', consts);
          const handler = fields.get('Handler');
          if (!method || path === null || !handler) {
            this.unread.push({ call: entry.replace(/\s+/g, ' '), func: entries, why: 'the entry of the route table cannot be read' });
          } else {
            for (const prefix of prefixes) push(method.toUpperCase(), prefix + base + path, handler, entries);
          }
        }
        continue;
      }

      // A wrapper registers what its callers hand it; the routes are read at the calls of the wrapper.
      if (f.receiverType && wrapperTypes.has(f.receiverType)) continue;

      const env = environment(f);
      for (const m of f.body.matchAll(REGISTERS)) {
        const receiver = /(?<![\w.)\]])[A-Za-z_][\w.]*$/.exec(f.body.slice(0, m.index!))?.[0] ?? '';
        const args = insideOf(f.body, m.index! + m[0].length - 1);
        const add = m[1] === 'Add';
        const path = evalString((add ? args[1] : args[0]) ?? '', consts);
        const known = env.get(receiver);
        const typed = known ? null : this.typeOf(receiver, f);
        const router = known !== undefined || (typed !== null && ROUTER_TYPE.test(typed.type));
        // Many types have a Get or an Add: another receiver counts when its call is written as a route is.
        if (!router && !(path?.startsWith('/') && args.length > 1)) continue;
        const methods = add
          ? [...(args[0] ?? '').matchAll(/(?:http|fiber)\.Method(\w+)|"([A-Z]+)"/g)].map((a) => (a[1] ?? a[2]).toUpperCase())
          : [m[1].toUpperCase()];
        const why = NOT_READ.includes(m[1])
          ? `${m[1]} is not a registration this test reads`
          : path === null
            ? 'the path is not written as text'
            : !known?.size
              ? 'the group it is registered on cannot be found'
              : methods.length === 0
                ? 'the method is not written as text'
                : null;
        if (why) {
          this.unread.push({ call: `${receiver}${m[0]}${(add ? args.slice(0, 2) : args.slice(0, 1)).join(', ')})`, func: f, why });
          continue;
        }
        for (const prefix of known!) for (const method of methods) push(method, prefix + path, args[args.length - 1], f);
      }
    }
  }

  // --- From a route to its handler's function ---

  /** The package folder and name a type names, seen from `file`. */
  private named(file: GoFile, type: string): { dir: string; name: string } | null {
    const m = /^\*?(?:(\w+)\.)?(\w+)$/.exec(type);
    if (!m) return null;
    const dir = m[1] ? file.imports.get(m[1]) : file.dir;
    return dir === undefined ? null : { dir, name: m[2] };
  }

  /** The type of a selector such as h.Agent: a parameter, the receiver or a variable of `within`, then fields. */
  private typeOf(selector: string, within: GoFunc): { file: GoFile; type: string } | null {
    const [first, ...fields] = selector.split('.');
    const start =
      first !== '' && first === within.receiverName ? within.receiverType! : within.params.find((p) => p.name === first)?.type;
    let at: { file: GoFile; type: string } | null = start ? { file: within.file, type: start } : null;
    if (!start && /^\w+$/.test(first)) {
      // A variable set once to what one function returns.
      const set = [...within.body.matchAll(new RegExp(`(?<![\\w.,] *)${first}\\s*:=\\s*(\\w+)\\(`, 'g'))];
      const made = set.length === 1 ? this.packages.get(within.file.dir)?.byName.get(set[0][1]) : undefined;
      if (made && /^\*?[\w.]+$/.test(made.results)) at = { file: made.file, type: made.results };
    }
    for (const field of fields) {
      const home = at && this.named(at.file, at.type);
      at = null;
      for (const file of (home && this.packages.get(home.dir)?.files) ?? []) {
        const struct = new RegExp(`^type\\s+${home!.name}\\s+struct\\s*\\{`, 'm').exec(file.text);
        if (!struct) continue;
        const open = struct.index + struct[0].length - 1;
        const type = new RegExp(`^\\s*(?:\\w+\\s*,\\s*)*${field}(?:\\s*,\\s*\\w+)*[ \\t]+(\\*?[\\w.]+)`, 'm').exec(
          file.text.slice(open + 1, closeOf(file.text, open) - 1),
        )?.[1];
        if (type) at = { file, type };
      }
    }
    return at;
  }

  /** The function or method a name such as f, pkg.F or h.Agent.GetAgent stands for in `within`. */
  private callee(name: string, within: GoFunc): GoFunc | null {
    const cut = name.lastIndexOf('.');
    if (cut < 0) return this.packages.get(within.file.dir)?.byName.get(name) ?? null;
    const [before, last] = [name.slice(0, cut), name.slice(cut + 1)];
    const type = this.typeOf(before, within);
    const home = type && this.named(type.file, type.type);
    if (home) return this.packages.get(home.dir)?.byName.get(`${home.name}.${last}`) ?? null;
    const dir = within.file.imports.get(before);
    return (dir !== undefined && this.packages.get(dir)?.byName.get(last)) || null;
  }

  /** The functions a handler expression of `within` stands for: more than one for a wrapper; none when it cannot be followed. */
  handlers(expr: string, within: GoFunc, depth = 0): GoFunc[] {
    if (depth > 8) return [];
    const again = (e: string, w: GoFunc) => this.handlers(e, w, depth + 1);
    const inline = /^func\s*\(/.exec(expr);
    if (inline) return [readFunction(within.file, 'inline function', null, expr, inline[0].length - 1) ?? []].flat();

    const call = /^([\w.]+)\(/.exec(expr);
    if (call) {
      const open = call[0].length - 1;
      const close = closeOf(expr, open);
      // A method of a converted value: T(x).method(...).
      const method = /^\.(\w+)\(/.exec(expr.slice(close));
      if (method) {
        const converted = this.packages.get(within.file.dir)!.byName.get(`${call[1]}.${method[1]}`);
        return converted ? [converted] : [];
      }
      const made = this.callee(call[1], within);
      if (!made || close !== expr.length) return [];
      const wrapped = insideOf(expr, open).filter((_, i) => /^(?:fiber\.Handler|func\(\s*(?:\w+\s+)?fiber\.Ctx\s*\)\s*error)$/.test(made.params[i]?.type ?? ''));
      const inner = wrapped.map((a) => again(a, within));
      return inner.some((fs) => fs.length === 0) ? [] : [...inner.flat(), made];
    }

    if (!/^[\w.]+$/.test(expr)) return [];
    const direct = this.callee(expr, within);
    if (direct) return [direct];
    const pkg = this.packages.get(within.file.dir)!;
    const found: GoFunc[] = [];
    const cut = expr.lastIndexOf('.');
    if (cut < 0) {
      // A parameter: what the package's callers pass.
      const at = within.params.findIndex((p) => p.name === expr);
      if (at < 0 || within.receiverType) return [];
      for (const f of pkg.funcs) {
        for (const m of f.body.matchAll(new RegExp(`(?<![.\\w])${within.name}\\(`, 'g'))) {
          found.push(...again(insideOf(f.body, m.index! + m[0].length - 1)[at] ?? '', f));
        }
      }
    } else {
      // A field of a struct of handlers: what the package fills it with.
      const type = this.typeOf(expr.slice(0, cut), within);
      const home = type && this.named(type.file, type.type);
      if (!home || home.dir !== within.file.dir) return [];
      for (const f of pkg.funcs) {
        for (const m of f.body.matchAll(new RegExp(`(?<![.\\w])${home.name}\\{`, 'g'))) {
          for (const piece of insideOf(f.body, m.index! + m[0].length - 1)) {
            const field = /^(\w+):\s*([\s\S]+)$/.exec(piece);
            if (field?.[1] === expr.slice(cut + 1)) found.push(...again(field[2], f));
          }
        }
      }
    }
    return [...new Set(found)];
  }

  // --- What a function reads ---

  /** The names the function and its closures have for the request's fiber.Ctx. */
  private contexts(f: GoFunc): Set<string> {
    const names = new Set(f.params.filter((p) => p.type === 'fiber.Ctx').map((p) => p.name));
    for (const m of f.body.matchAll(/\b(\w+)\s+fiber\.Ctx\b/g)) names.add(m[1]);
    for (const m of f.body.matchAll(/\b(\w+)\s*:?=\s*(\w+)[ \t]*(?=[\n;])/g)) if (names.has(m[2])) names.add(m[1]);
    return names;
  }

  /** The path parameters read in the function's own body. */
  reads(f: GoFunc): ParamRead[] {
    const contexts = this.contexts(f);
    const { consts } = this.packages.get(f.file.dir)!;
    const out: ParamRead[] = [];
    const named = (expr: string | undefined, text: string) => out.push({ name: evalString(expr ?? '', consts), text });
    for (const m of f.body.matchAll(/(?<![\w.])(\w+)\s*\.\s*Params\b(\[[^\]\n]*\])?(\()?/g)) {
      const args = m[3] ? insideOf(f.body, m.index! + m[0].length - 1) : null;
      const generic = m[1] === 'fiber';
      if (!generic && !contexts.has(m[1])) continue;
      if (args) named(args[generic ? 1 : 0], `${m[1]}.Params(${args.join(', ')})`);
      else out.push({ name: null, text: `${m[1]}.Params without a call` });
    }
    for (const m of f.body.matchAll(/(?<![\w.])(\w+)\.Bind\(\)(?:\.\w+\(\))*\.(URI|All)\(/g)) {
      if (contexts.has(m[1])) out.push({ name: null, text: `${m[1]}.Bind().${m[2]}` });
    }
    return out;
  }

  /**
   * The functions `f` hands its fiber.Ctx to, or takes its handler from, and
   * the calls that cannot be followed. For a method of a value whose type is
   * not read, every method of that name in the package counts.
   */
  helpers(f: GoFunc): { followed: GoFunc[]; lost: string[] } {
    const contexts = this.contexts(f);
    const followed: GoFunc[] = [];
    const lost: string[] = [];
    // A closure is part of the body it stands in.
    const closures = new Set([...f.body.matchAll(/\b(\w+)\s*:?=\s*func\s*\(/g)].map((m) => m[1]));
    for (const call of calls(f.body)) {
      const handed = call.args.some((a) => contexts.has(a));
      const next = this.callee(call.name, f);
      if (next) {
        if (handed || next.results === 'fiber.Handler') followed.push(next);
        continue;
      }
      if (!handed || call.name === 'fiber.Params' || closures.has(call.name)) continue;
      const [value, method, ...more] = call.name.split('.');
      const named =
        method && more.length === 0 && !this.typeOf(value, f) && !f.file.imports.has(value)
          ? this.packages.get(f.file.dir)!.funcs.filter((g) => g.name.endsWith(`.${method}`) && this.contexts(g).size > 0)
          : [];
      if (named.length > 0) followed.push(...named);
      else lost.push(call.name);
    }
    return { followed: [...new Set(followed)], lost: [...new Set(lost)] };
  }
}

// --- The check ---

interface Finding {
  id: string;
  text: string;
}

interface Findings {
  /** Routes whose path declares a parameter. */
  withParams: number;
  /** Reads in a handler's body that were compared with a route. */
  compared: { route: string; handler: string; name: string }[];
  mismatches: Finding[];
  undecided: Finding[];
}

const mismatchId = (m: { route: string; handler: string; param: string }) => `${m.route} (${m.handler}) "${m.param}"`;
const undecidedId = (u: { route: string; handler: string; found: string }) => `${u.route} (${u.handler}): ${u.found}`;

function check(backend: Backend): Findings {
  const out: Findings = { withParams: 0, compared: [], mismatches: [], undecided: [] };
  const add = (to: Finding[], finding: Finding) => {
    if (!to.some((f) => f.id === finding.id)) to.push(finding);
  };
  const cannotTell = (route: string, handler: string, found: string) => {
    const id = undecidedId({ route, handler, found });
    add(out.undecided, { id, text: id });
  };
  for (const u of backend.unread) cannotTell(u.call, u.func.name, u.why);
  for (const r of backend.routes) {
    const route = `${r.method} ${r.path}`;
    const declared = declaredParams(r.path);
    if (declared.length > 0) out.withParams++;
    const handlers = backend.handlers(r.handler, r.func);
    if (handlers.length === 0) cannotTell(route, r.handler.replace(/\s+/g, ' '), 'the handler cannot be followed to a function');
    for (const handler of handlers) {
      for (const read of backend.reads(handler)) {
        if (read.name === null) {
          cannotTell(route, handler.name, `the name is not written as text: ${read.text}`);
          continue;
        }
        out.compared.push({ route, handler: handler.name, name: read.name });
        if (declares(r.path, read.name)) continue;
        const id = mismatchId({ route, handler: handler.name, param: read.name });
        add(out.mismatches, { id, text: `${id} is read, and the route declares ${declared.join(', ') || 'no parameter'}` });
      }
      const seen = new Set([handler]);
      for (const f of seen) {
        const { followed, lost } = backend.helpers(f);
        // The handler a wrapper calls is one of `handlers` and is checked there.
        const wrapped = f === handler && handlers.length > 1 ? handler.params.map((p) => p.name) : [];
        for (const name of lost.filter((n) => !wrapped.includes(n))) cannotTell(route, handler.name, `${f.name} hands the request to ${name}, which cannot be followed`);
        for (const helper of followed) {
          if (seen.has(helper)) continue;
          seen.add(helper);
          for (const read of backend.reads(helper)) cannotTell(route, handler.name, `read in the helper ${helper.name}: ${read.text}`);
        }
      }
    }
  }
  return out;
}

/** The findings a list does not name, and the list's entries that are no longer found. */
function compareWithList(found: readonly Finding[], listed: readonly string[]): { unlisted: string[]; stale: string[] } {
  return {
    unlisted: found.filter((f) => !listed.includes(f.id)).map((f) => f.text),
    stale: listed.filter((id) => !found.some((f) => f.id === id)).map((id) => `${id}: no longer found; remove the entry`),
  };
}

const NONE = { unlisted: [], stale: [] };

describe('the path parameter checker, on a made-up backend', () => {
  /** A server whose mount function and handler methods are given as Go text. */
  const backend = (mount: string, handlers: string, more = '') =>
    new Backend(
      new Map([
        [
          'cmd/server/main.go',
          `package main

import (
	"github.com/gofiber/fiber/v3"

	"${MODULE}internal/handlers"
	mw "${MODULE}internal/middleware"
)

const toolsPath = "/tools" + "/:tool_id"

type Handlers struct {
	Thing *handlers.ThingHandler // the things
}
func newHandlers() *Handlers {
	return &Handlers{}
}
func main() {
	app := fiber.New()
	h := newHandlers()
	app.Get("/.well-known/things", h.Thing.List)
	mount(app.Group("/unread"), h)
	v1 := app.Group("/api/v1")
	mount(v1, h)
}
func mount(v1 fiber.Router, h *Handlers) {
	things := v1.Group("/things")
	things.Use(mw.Auth())
${mount}
}
${more}
`,
        ],
        [
          'internal/handlers/thing.go',
          `package handlers

type ThingHandler struct {
	audit Auditor
}
func (h *ThingHandler) List(c fiber.Ctx) error {
	return c.JSON(nil)
}
${handlers}
`,
        ],
        [
          'internal/middleware/auth.go',
          `package middleware
func Auth() fiber.Handler {
	return func(c fiber.Ctx) error { return c.Next() }
}
func Deferred(next fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error { return next(c) }
}
`,
        ],
      ]),
    );
  const method = (name: string, body: string) => `func (h *ThingHandler) ${name}(c fiber.Ctx) error {\n\t${body}\n}`;
  const texts = (findings: readonly Finding[]) => findings.map((f) => f.text);

  it('reports a planted mismatch, by route, handler and parameter, and only on the route that has it', () => {
    const found = check(
      backend(
        `	things.Get("/", h.Thing.List)
	things.Get("/:id", mw.Auth(), h.Thing.Get)
	things.Get("/by-key/:thing_id", mw.Auth(), h.Thing.Get)
	// things.Get("/:other", h.Thing.Get)`,
        method('Get', '// c.Params("comment")\n\treturn c.JSON(c.Params("id"))'),
      ),
    );
    expect(texts(found.mismatches)).toEqual([
      'GET /api/v1/things/by-key/:thing_id (ThingHandler.Get) "id" is read, and the route declares thing_id',
    ]);
    expect(found.undecided).toEqual([]);
    expect(found.withParams).toBe(2);
    expect(found.compared).toHaveLength(2);

    const id = found.mismatches[0].id;
    expect(compareWithList(found.mismatches, []).unlisted).toHaveLength(1);
    expect(compareWithList(found.mismatches, [id])).toEqual(NONE);
    expect(compareWithList([], [id]).stale).toHaveLength(1);
  });

  it('follows the ways a route is registered and a parameter is read', () => {
    const found = check(
      backend(
        `	bound := bind(things)
	bound.Put("/:a", h.Thing.Bad)
	things.Add([]string{http.MethodPatch, "DELETE"}, toolsPath, h.Thing.Bad)
	things.All("/inline/:b", func(ctx fiber.Ctx) error { return ctx.SendString(ctx.Params("bad")) })
	things.Get("/deferred/:c", mw.Deferred(h.Thing.Bad))
	things.Get("/made/:d", newStatus(h))
	mountOne(things, h.Thing.Bad)
	mountDeps(things, deps{Show: h.Thing.Bad})
	mountSDKAPIRoutes(fiber.New(), sdkAPIRouteTable(deps{Show: h.Thing.Bad}))`,
        method('Bad', 'load := func() string { return fiber.Params[string](c, badName) }\n\treturn c.SendString(load())') +
          '\nconst badName = "bad"',
        `type bound struct {
	group fiber.Router
}
func bind(group fiber.Router) bound {
	return bound{group: group}
}
func (r bound) Put(path string, handlers ...fiber.Handler) {
	r.group.Add([]string{http.MethodPut}, path, handlers[0])
}
type deps struct {
	Show fiber.Handler
}
func mountOne(r fiber.Router, one fiber.Handler) {
	r.Post("/one/:e", one)
}
func mountDeps(r fiber.Router, d deps) {
	r.Post("/deps/:f", d.Show)
}
func newStatus(h *Handlers) fiber.Handler {
	return func(c fiber.Ctx) error { return c.SendString(c.Params("bad", "none")) }
}
const sdkAPIBasePath = "/sdk"
func sdkAPIRouteTable(h deps) []sdkAPIRoute {
	return []sdkAPIRoute{
		{Method: http.MethodGet, Path: "/table/:g", Handler: h.Show},
	}
}
func mountSDKAPIRoutes(app *fiber.App, table []sdkAPIRoute) {
	for _, route := range table {
		app.Get(route.Path, route.Handler)
	}
}`,
      ),
    );
    expect(found.mismatches.map((m) => m.id).sort()).toEqual([
      'ALL /api/v1/things/inline/:b (inline function) "bad"',
      'DELETE /api/v1/things/tools/:tool_id (ThingHandler.Bad) "bad"',
      'GET /api/v1/things/deferred/:c (ThingHandler.Bad) "bad"',
      'GET /api/v1/things/made/:d (newStatus) "bad"',
      'GET /sdk/table/:g (ThingHandler.Bad) "bad"',
      'PATCH /api/v1/things/tools/:tool_id (ThingHandler.Bad) "bad"',
      'POST /api/v1/things/deps/:f (ThingHandler.Bad) "bad"',
      'POST /api/v1/things/one/:e (ThingHandler.Bad) "bad"',
      'PUT /api/v1/things/:a (ThingHandler.Bad) "bad"',
    ]);
    expect(found.undecided).toEqual([]);
  });

  it('puts what it cannot decide in the other list', () => {
    const found = check(
      backend(
        `	things.Get("/a/:id", h.Thing.Variable)
	things.Get("/b/:id", h.Thing.Helped)
	things.Get("/c/:id", h.Thing.Handed)
	things.Get("/d/:id", h.Thing.Bound)
	things.Get("/e/:id", h.Thing.Missing)
	things.Get("/f/"+suffix(), h.Thing.List)
	elsewhere().Get("/g/:id", h.Thing.List)
	things.Route("/h/:id").Get(h.Thing.List)`,
        [
          method('Variable', 'name := pick()\n\treturn c.JSON(c.Params(name))'),
          method('Helped', 'return h.load(c)'),
          method('Handed', 'h.audit.Record(c)\n\treturn nil'),
          method('Bound', 'return c.Bind().URI(&req)'),
          'func (h *ThingHandler) load(ctx fiber.Ctx) error {\n\treturn finish(ctx)\n}',
          'func finish(c fiber.Ctx) error {\n\treturn c.JSON(c.Params("nope"))\n}',
        ].join('\n'),
      ),
    );
    expect(found.mismatches).toEqual([]);
    expect(texts(found.undecided).sort()).toEqual([
      '.Get("/g/:id") (mount): the group it is registered on cannot be found',
      'GET /api/v1/things/a/:id (ThingHandler.Variable): the name is not written as text: c.Params(name)',
      'GET /api/v1/things/b/:id (ThingHandler.Helped): read in the helper finish: c.Params("nope")',
      'GET /api/v1/things/c/:id (ThingHandler.Handed): ThingHandler.Handed hands the request to h.audit.Record, which cannot be followed',
      'GET /api/v1/things/d/:id (ThingHandler.Bound): the name is not written as text: c.Bind().URI',
      'GET /api/v1/things/e/:id (h.Thing.Missing): the handler cannot be followed to a function',
      'things.Get("/f/"+suffix()) (mount): the path is not written as text',
      'things.Route("/h/:id") (mount): Route is not a registration this test reads',
    ]);
  });

  it('reads the placeholders of a path as fiber does', () => {
    expect(declaredParams('/api/v1/agents')).toEqual([]);
    expect(declaredParams('/a/:id/b/:sub_id?')).toEqual(['id', 'sub_id']);
    expect(declaredParams('/flights/:from-:to.:ext')).toEqual(['from', 'to', 'ext']);
    expect(declaredParams('/a/:id<int;range(1,5)>/:day<regex(\\d{2}/:x)>?/:last')).toEqual(['id', 'day', 'last']);
    expect(declaredParams('/a\\:verb/*/+/*')).toEqual(['*1', '+1', '*2']);
    expect(declares('/did/*', '*') && declares('/did/*', '*1') && declares('/a/:agentId', 'agentid')).toBe(true);
    expect(declares('/did/*', '*2') || declares('/a/:id', 'agent_id') || declares('/a/:id', '')).toBe(false);
  });
});

describe('the path parameters the handlers of the backend read are ones their routes declare', () => {
  const sources = backendSources();
  const backend = new Backend(sources);
  const found = check(backend);

  it('finds routes with a path parameter and handlers that read one', () => {
    console.log(
      `${backend.routes.length} routes, ${found.withParams} with a path parameter; ${found.compared.length} reads in ` +
        `${new Set(found.compared.map((c) => c.handler)).size} handlers compared, ` +
        `${found.mismatches.length} mismatches, ${found.undecided.length} not decided`,
    );
    expect(found.withParams).toBeGreaterThan(0);
    expect(found.compared.length).toBeGreaterThan(0);
  });

  it('the backend leaves the case of a parameter name out of the match, as this test does', () => {
    expect([...sources].filter(([, src]) => /\bCaseSensitive:\s*true/.test(blankComments(src))).map(([path]) => path)).toEqual([]);
  });

  it('the lists name each finding once and give each a reason', () => {
    const ids = [...MISMATCHES.map(mismatchId), ...CANNOT_TELL.map(undecidedId)];
    expect(ids.filter((id, i) => ids.indexOf(id) !== i)).toEqual([]);
    expect([...MISMATCHES, ...CANNOT_TELL].filter((e) => e.reason.trim() === '')).toEqual([]);
  });

  it('every parameter read is one the route declares, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.mismatches, MISMATCHES.map(mismatchId))).toEqual(NONE);
  });

  it('every route can be decided, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.undecided, CANNOT_TELL.map(undecidedId))).toEqual(NONE);
  });
});
