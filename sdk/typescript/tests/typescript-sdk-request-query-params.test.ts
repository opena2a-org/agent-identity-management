import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';
import * as ts from 'typescript';

/**
 * Every query parameter the TypeScript SDK's shipped code sends to the AIM
 * backend is one the handler of that route reads.
 *
 * tests/backend-route-path-params.test.ts holds the like for path parameters,
 * and tests/query-params-sdks-examples.test.ts reads every sender's text for
 * /api/v1 paths. This one reads the TypeScript SDK alone, by its syntax tree,
 * and goes from each request to the one handler its route names: a filter or a
 * limit passed through the SDK that the handler never reads gets the
 * unfiltered answer with no error. The tests it follows export nothing (and
 * importing a test file would run its tests a second time), so the readers it
 * needs are written here.
 *
 * THE REQUESTS. The tracked .ts files under sdk/typescript/src, without
 * *.test.ts and *.d.ts, parsed with the TypeScript compiler; comments are not
 * read. A request with a query string is
 *   1. a string, a template literal or a + chain of them that writes a URL or
 *      a path, a ? and then name= or an expression (module string constants
 *      such as A2A_BASE_PATH are put in);
 *   2. a call to fetch, request, get, post ... that is handed an object with a
 *      params, searchParams, query or qs member;
 *   3. a `new URLSearchParams(...)` or a `.searchParams.set(...)` that neither
 *      of the above accounts for.
 * The names are those written before = after ? or &; an expression that
 * stands for the whole query (`?${query}`, `?${params}`) is followed to the
 * text or the URLSearchParams it is set from in the same function: the keys
 * of its object, and the names of its .set() and .append() calls. The method
 * is the one written beside the path (request('GET', path)), the `method` of
 * the options, or the one `method` the client method the path is handed to
 * (this.get(path)) sends.
 *
 * NOT THE AIM BACKEND. Left out, counted and printed with the reason: a URL
 * with a host written in it, a URL that starts with an expression other than
 * the client's config.baseUrl (another agent's address, a registry, a token
 * endpoint), a path that is neither under /api/ nor one the backend
 * registers, and a URLSearchParams sent as a request body.
 *
 * THE ROUTE AND THE READS. Method and path are matched to the routes
 * apps/backend/cmd/server registers (a path parameter matches any one
 * segment), and the route's handler expression is followed to its function
 * under apps/backend/internal/interfaces/http/handlers. The reads are
 * c.Query("name"), fiber.Query[T](c, "name"), c.Bind().Query(&v) and
 * c.QueryParser(&v) (the struct's `query` names, matched without regard to
 * case) in the handler and in the functions it hands its fiber.Ctx to (a name
 * passed as an argument is followed). Middleware is not the handler and is
 * not counted.
 *
 * KNOWN_GAPS lists the parameters sent today that the handler does not read,
 * each with the SDK file, the route and the parameter. The SDK and the backend
 * are left as they are. An unlisted gap fails, and so does a listed one that
 * is no longer found. A request whose method, path, names, route or handler
 * cannot be read is unresolved: counted, printed, and held against
 * KNOWN_UNRESOLVED in the same way, so none is dropped silently. Floors on the
 * requests and parameters resolved keep the test from passing by finding
 * nothing. Nothing is run and nothing is sent.
 */

/** A query parameter the SDK sends and the route's handler does not read. Remove the entry when it is mended. */
interface Gap {
  /** The SDK file, relative to the repository's root. */
  file: string;
  /** Method and path as the backend registers the route. */
  route: string;
  /** The query parameter's name. */
  param: string;
  /** What the caller gets instead. For the reader; not matched. */
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [];

/** Requests that cannot be resolved today, as the check words them (without the line). */
const KNOWN_UNRESOLVED: readonly string[] = [];

/** A little under what is resolved today, so the test cannot pass by finding nothing. */
const MIN_REQUESTS_RESOLVED = 8;
const MIN_PARAMETERS_RESOLVED = 15;

const REPO_ROOT = join(__dirname, '..', '..', '..');
const SDK_SRC = 'sdk/typescript/src';
const HANDLERS_DIR = 'apps/backend/internal/interfaces/http/handlers/';

function trackedFiles(...pathspecs: string[]): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', ...pathspecs], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p !== '' && existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

/** The SDK's shipped source: no test files, no declarations, no build output. */
function shippedFiles(): string[] {
  return trackedFiles(SDK_SRC).filter((p) => /\.ts$/.test(p) && !/\.(?:test|spec|d)\.ts$/.test(p) && !/(^|\/)(node_modules|dist|build)\//.test(p));
}

// --- The requests the SDK's source sends with a query string ---

const HTTP_METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'];
/** Names of the calls that send a request. */
const SENDERS = new Set(['fetch', 'request', 'get', 'post', 'put', 'patch', 'delete', 'send']);
/** Members of a request's options that a client turns into a query string. */
const QUERY_OPTIONS = new Set(['params', 'searchParams', 'query', 'qs']);

/** A piece of a text expression: literal text, or an expression whose value is not written. */
type Part = string | ts.Expression;

interface SdkRequest {
  file: string;
  line: number;
  /** Upper-case method, or null when it cannot be read. */
  method: string | null;
  /** The path without host and query, an expression's segment written :param; null when it cannot be read. */
  path: string | null;
  /** The query parameters' names, each once. */
  names: string[];
  /** What could not be read of the request. */
  unresolved: string[];
  /** Why the request goes to another host than the AIM backend, or null. */
  otherHost: string | null;
}

interface LeftOut {
  file: string;
  line: number;
  why: string;
}

interface Names {
  names: Set<string>;
  unresolved: string[];
  depth: number;
}

const HOLE = '\u0001';
const shape = (parts: readonly Part[]) => parts.map((p) => (typeof p === 'string' ? p : HOLE)).join('');

/** The requests with a query string one source file sends, and what is left out of them at sight. */
function sdkRequests(file: string, source: string): { requests: SdkRequest[]; leftOut: LeftOut[] } {
  const sf = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const requests: SdkRequest[] = [];
  const leftOut: LeftOut[] = [];
  /** URLSearchParams expressions a request accounts for. */
  const consumed = new Set<ts.Node>();
  const lineOf = (node: ts.Node) => sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
  const textOf = (node: ts.Node) => node.getText(sf).replace(/\s+/g, ' ');

  /** The module's string constants. */
  const consts = new Map<string, string>();
  for (const st of sf.statements) {
    if (!ts.isVariableStatement(st)) continue;
    for (const d of st.declarationList.declarations) {
      const init = d.initializer;
      if (ts.isIdentifier(d.name) && init && (ts.isStringLiteral(init) || ts.isNoSubstitutionTemplateLiteral(init))) consts.set(d.name.text, init.text);
    }
  }

  const unwrap = (e: ts.Expression): ts.Expression =>
    ts.isParenthesizedExpression(e) || ts.isAsExpression(e) || ts.isNonNullExpression(e) ? unwrap(e.expression) : e;
  const isPlus = (n: ts.Node): n is ts.BinaryExpression => ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.PlusToken;

  /** A text expression as its pieces: literal text, and the expressions between. */
  const textParts = (node: ts.Expression): Part[] => {
    const e = unwrap(node);
    if (ts.isStringLiteral(e) || ts.isNoSubstitutionTemplateLiteral(e)) return e.text === '' ? [] : [e.text];
    if (ts.isTemplateExpression(e)) {
      const out: Part[] = e.head.text === '' ? [] : [e.head.text];
      for (const span of e.templateSpans) {
        out.push(...textParts(span.expression));
        if (span.literal.text !== '') out.push(span.literal.text);
      }
      return out;
    }
    if (isPlus(e)) return [...textParts(e.left), ...textParts(e.right)];
    if (ts.isIdentifier(e) && consts.has(e.text)) return [consts.get(e.text)!];
    return [e];
  };
  const isText = (parts: readonly Part[]) => parts.some((p) => typeof p === 'string');

  /** The function a node stands in, or the file. */
  const scopeOf = (node: ts.Node): ts.Node => {
    for (let p = node.parent; p; p = p.parent) if (ts.isFunctionLike(p)) return p;
    return sf;
  };
  const walk = (node: ts.Node, each: (n: ts.Node) => void) => {
    each(node);
    ts.forEachChild(node, (child) => walk(child, each));
  };
  /** The declaration of a variable in the function the identifier stands in, or one around it. */
  const declarationOf = (id: ts.Identifier): ts.VariableDeclaration | null => {
    for (let scope = scopeOf(id); ; scope = scopeOf(scope)) {
      let found: ts.VariableDeclaration | null = null;
      walk(scope, (n) => {
        if (!found && ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.name.text === id.text) found = n;
      });
      if (found || scope === sf) return found;
    }
  };

  const isSearchParams = (e: ts.Node): e is ts.NewExpression =>
    ts.isNewExpression(e) && ts.isIdentifier(e.expression) && e.expression.text === 'URLSearchParams';

  /** Adds the names a query string's pieces write. */
  const queryNames = (parts: readonly Part[], into: Names): void => {
    const pieces: Part[][] = [[]];
    for (const p of parts) {
      if (typeof p !== 'string') {
        pieces[pieces.length - 1].push(p);
        continue;
      }
      p.replace(/#.*$/, '')
        .split('&')
        .forEach((bit, i) => {
          if (i > 0) pieces.push([]);
          if (bit !== '') pieces[pieces.length - 1].push(bit);
        });
    }
    for (const piece of pieces) {
      const first = piece[0];
      if (first === undefined) continue;
      if (typeof first === 'string') {
        const eq = first.indexOf('=');
        if (eq < 0 && piece.length > 1) into.unresolved.push(`a parameter's name is built from ${textOf(piece[1] as ts.Expression)}`);
        else into.names.add(decodeURIComponent((eq < 0 ? first : first.slice(0, eq)).replace(/\+/g, ' ')));
      } else if (piece.length === 1) {
        follow(first, into);
      } else {
        into.unresolved.push(`a parameter's name is built from ${textOf(first)}`);
      }
    }
  };

  /** Adds the names the argument of `new URLSearchParams(...)`, or a params object, holds. */
  const initNames = (arg: ts.Expression | undefined, into: Names): void => {
    if (!arg) return;
    const e = unwrap(arg);
    if (ts.isObjectLiteralExpression(e)) {
      for (const p of e.properties) {
        const name = (ts.isPropertyAssignment(p) || ts.isShorthandPropertyAssignment(p)) && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name)) ? p.name.text : null;
        if (name !== null) into.names.add(name);
        else into.unresolved.push(`a parameter's name comes from ${textOf(p)}`);
      }
    } else if (ts.isArrayLiteralExpression(e)) {
      for (const pair of e.elements) {
        const key = ts.isArrayLiteralExpression(pair) ? pair.elements[0] : undefined;
        if (key && ts.isStringLiteral(key)) into.names.add(key.text);
        else into.unresolved.push(`a parameter's name comes from ${textOf(pair)}`);
      }
    } else if (isText(textParts(e))) {
      queryNames(textParts(e), into);
    } else {
      follow(e, into);
    }
  };

  /** Adds the names of a query an expression stands for: a text or a URLSearchParams set in the same function. */
  const follow = (expr: ts.Expression, into: Names): void => {
    const e = unwrap(expr);
    if (++into.depth > 8) {
      into.unresolved.push(`the query is ${textOf(e)}, which cannot be followed`);
      return;
    }
    if (ts.isCallExpression(e)) {
      const callee = e.expression;
      if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'toString' && e.arguments.length === 0) return follow(callee.expression, into);
      if (ts.isIdentifier(callee) && callee.text === 'String' && e.arguments.length === 1) return follow(e.arguments[0], into);
    }
    if (isSearchParams(e)) {
      consumed.add(e);
      return initNames(e.arguments?.[0], into);
    }
    if (ts.isObjectLiteralExpression(e)) return initNames(e, into);
    if (ts.isIdentifier(e)) {
      const declared = declarationOf(e);
      const init = declared?.initializer && unwrap(declared.initializer);
      if (init && isSearchParams(init)) {
        consumed.add(init);
        initNames(init.arguments?.[0], into);
        walk(scopeOf(declared!), (n) => {
          if (!ts.isCallExpression(n) || !ts.isPropertyAccessExpression(n.expression)) return;
          const { expression: target, name } = n.expression;
          if (!ts.isIdentifier(target) || target.text !== e.text || !['set', 'append'].includes(name.text)) return;
          const key = n.arguments[0];
          if (key && (ts.isStringLiteral(key) || ts.isNoSubstitutionTemplateLiteral(key))) into.names.add(key.text);
          else into.unresolved.push(`a parameter's name comes from ${textOf(n)}`);
        });
        return;
      }
      if (init && ts.isObjectLiteralExpression(init)) return initNames(init, into);
      if (init && isText(textParts(init))) return queryNames(textParts(init), into);
      into.unresolved.push(`the query is ${e.text}, which is not set to a text or a URLSearchParams in the function`);
      return;
    }
    into.unresolved.push(`the query is ${textOf(e)}, which cannot be followed`);
  };

  /** The call a URL expression is handed to: directly, inside a longer URL, or through a variable. */
  const sendCall = (node: ts.Node, depth = 0): ts.CallExpression | null => {
    let cur = node;
    for (let p = cur.parent; p && depth < 8; cur = p, p = p.parent) {
      if (ts.isCallExpression(p) && p.arguments.includes(cur as ts.Expression)) return p;
      if (ts.isVariableDeclaration(p) && p.initializer === cur && ts.isIdentifier(p.name)) {
        const name = p.name;
        let found: ts.CallExpression | null = null;
        walk(scopeOf(p), (n) => {
          if (!found && ts.isIdentifier(n) && n.text === name.text && n !== name) found = sendCall(n, depth + 1);
        });
        return found;
      }
      const through =
        ts.isParenthesizedExpression(p) || ts.isConditionalExpression(p) || ts.isAsExpression(p) || ts.isNonNullExpression(p) ||
        ts.isTemplateSpan(p) || ts.isTemplateExpression(p) || isPlus(p) || ts.isPropertyAssignment(p) || ts.isObjectLiteralExpression(p);
      if (!through) return null;
    }
    return null;
  };

  const calleeName = (call: ts.CallExpression): string | null => {
    const callee = unwrap(call.expression);
    return ts.isIdentifier(callee) ? callee.text : ts.isPropertyAccessExpression(callee) ? callee.name.text : null;
  };

  /** The `method` members written as a literal under a node. */
  const methodMembers = (node: ts.Node): string[] => {
    const out: string[] = [];
    walk(node, (n) => {
      if (ts.isPropertyAssignment(n) && ts.isIdentifier(n.name) && n.name.text === 'method' && ts.isStringLiteral(n.initializer)) out.push(n.initializer.text.toUpperCase());
    });
    return [...new Set(out)];
  };

  /** The method of the request a call sends, or null. */
  const methodOf = (call: ts.CallExpression): string | null => {
    for (const arg of call.arguments) {
      if (ts.isStringLiteral(arg) && HTTP_METHODS.includes(arg.text.toUpperCase())) return arg.text.toUpperCase();
    }
    const options = call.arguments.filter(ts.isObjectLiteralExpression);
    for (const o of options) {
      const member = o.properties.find((p) => p.name && ts.isIdentifier(p.name) && p.name.text === 'method');
      if (member) return ts.isPropertyAssignment(member) && ts.isStringLiteral(member.initializer) ? member.initializer.text.toUpperCase() : null;
    }
    const name = calleeName(call);
    if (name === 'fetch') return call.arguments.length === 1 || options.length > 0 ? 'GET' : null;
    // A method of the file's own client: the one method its requests are sent with.
    let sent: string[] | null = null;
    walk(sf, (n) => {
      if ((ts.isMethodDeclaration(n) || ts.isFunctionDeclaration(n)) && n.name && ts.isIdentifier(n.name) && n.name.text === name) sent = [...(sent ?? []), ...methodMembers(n)];
    });
    const methods = [...new Set(sent ?? [])];
    return methods.length === 1 ? methods[0] : null;
  };

  /** Records a request: the pieces of its URL before the query, and its names. */
  const add = (node: ts.Node, before: readonly Part[], call: ts.CallExpression | null, names: (into: Names) => void): void => {
    const into: Names = { names: new Set(), unresolved: [], depth: 0 };
    names(into);
    let parts = [...before];
    // A URL kept in a variable of the function: read its text.
    const only = parts.length === 1 && typeof parts[0] !== 'string' ? unwrap(parts[0]) : null;
    if (only && ts.isIdentifier(only)) {
      const init = declarationOf(only)?.initializer;
      if (init && isText(textParts(init))) parts = textParts(init);
    }
    let rest = shape(parts);
    let otherHost: string | null = null;
    const host = /^https?:\/\/([^/]*)/.exec(rest);
    if (host) {
      otherHost = `its URL names the host ${host[1].includes(HOLE) ? 'by an expression' : host[1]}, not the AIM backend`;
      rest = rest.slice(host[0].length);
    } else if (rest.startsWith(HOLE) && rest.length > 1) {
      const base = unwrap(parts[0] as ts.Expression);
      const from = (ts.isIdentifier(base) && declarationOf(base)?.initializer) || base;
      if (!/\bconfig\.baseUrl$/.test(from.getText(sf).replace(/\s+/g, ''))) {
        otherHost = `its URL starts with ${textOf(base)}, which is not the AIM client's config.baseUrl`;
      }
      rest = rest.slice(1);
    }
    const segments = rest.split('/');
    const readable = rest.startsWith('/') && segments.some((s) => s !== '' && !s.includes(HOLE));
    const path = readable ? segments.map((s) => (s.includes(HOLE) ? ':param' : s)).join('/').replace(/(.)\/+$/, '$1') : null;
    if (path === null) into.unresolved.unshift(`the path is ${before.length === 0 ? 'not written with the query' : `${before.map((p) => (typeof p === 'string' ? p : `\${${textOf(p)}}`)).join('')}, which cannot be read`}`);
    const method = call ? methodOf(call) : null;
    if (method === null) into.unresolved.unshift(call ? `the method ${textOf(call.expression)} sends cannot be read` : 'the call that sends it cannot be found');
    requests.push({ file, line: lineOf(node), method, path, names: [...into.names], unresolved: into.unresolved, otherHost });
  };

  /** Whether a node is part of a longer text expression, which is read as a whole. */
  const inText = (node: ts.Node): boolean => {
    const p = node.parent;
    if (!p) return false;
    if (ts.isTemplateSpan(p) || isPlus(p)) return true;
    return (ts.isParenthesizedExpression(p) || ts.isAsExpression(p) || ts.isNonNullExpression(p)) && inText(p);
  };

  walk(sf, (node) => {
    // 1. A URL written with its query string.
    if ((ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateExpression(node) || isPlus(node)) && !inText(node)) {
      const parts = textParts(node);
      const at = parts.findIndex((p) => typeof p === 'string' && p.includes('?'));
      if (at < 0) return;
      const text = parts[at] as string;
      const mark = text.indexOf('?');
      const before = [...parts.slice(0, at), text.slice(0, mark)].filter((p) => p !== '');
      const after = [text.slice(mark + 1), ...parts.slice(at + 1)].filter((p) => p !== '');
      if (!/^(?:(?:\u0001|https?:\/\/|\/)\S*)?$/.test(shape(before)) || !new RegExp(`^(?:${HOLE}|[\\w.\\-[\\]%]+=)`).test(shape(after))) return;
      add(node, before, sendCall(node), (into) => queryNames(after, into));
      return;
    }
    if (!ts.isCallExpression(node)) return;
    // 2. A request handed its query as a member of its options.
    if (SENDERS.has(calleeName(node) ?? '')) {
      for (const options of node.arguments.filter(ts.isObjectLiteralExpression)) {
        const member = options.properties.find(
          (p): p is ts.PropertyAssignment => ts.isPropertyAssignment(p) && ts.isIdentifier(p.name) && QUERY_OPTIONS.has(p.name.text),
        );
        if (!member) continue;
        const url = node.arguments.map(textParts).find(isText) ?? [];
        const mark = shape(url).indexOf('?');
        add(node, mark < 0 ? url : url.slice(0, url.findIndex((p) => typeof p === 'string' && p.includes('?'))), node, (into) => follow(member.initializer, into));
      }
    }
    // 3. A query set on a URL object.
    const callee = node.expression;
    if (
      ts.isPropertyAccessExpression(callee) && ['set', 'append'].includes(callee.name.text) &&
      ts.isPropertyAccessExpression(callee.expression) && callee.expression.name.text === 'searchParams'
    ) {
      const key = node.arguments[0];
      requests.push({
        file, line: lineOf(node), method: null, path: null,
        names: key && ts.isStringLiteral(key) ? [key.text] : [],
        unresolved: [`${textOf(callee)} sets a query on a URL object, whose path is not followed`],
        otherHost: null,
      });
    }
  });

  // 3. A URLSearchParams no request above accounts for.
  walk(sf, (node) => {
    if (!isSearchParams(node) || consumed.has(node)) return;
    const holder = node.parent;
    if (ts.isPropertyAssignment(holder) && ts.isIdentifier(holder.name) && holder.name.text === 'body') {
      leftOut.push({ file, line: lineOf(node), why: 'a URLSearchParams sent as the request body (a form), not as a query string' });
      return;
    }
    const into: Names = { names: new Set(), unresolved: [], depth: 0 };
    initNames(node.arguments?.[0], into);
    requests.push({
      file, line: lineOf(node), method: null, path: null, names: [...into.names],
      unresolved: ['a URLSearchParams whose way into a URL cannot be followed', ...into.unresolved],
      otherHost: null,
    });
  });

  return { requests, leftOut };
}

// --- The Go source (as in tests/markdown-curl-query-params.test.ts) ---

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
  /** The file it is written in, relative to the repository's root. */
  file: string;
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

function goFunctions(pkg: string, text: string, file: string): GoFunc[] {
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
      file,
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
  private readonly sources = new Map<string, { file: string; src: string }[]>();
  private readonly packages = new Map<string, GoPackage>();

  /** The Go files' source by path; the routes are read from package main. */
  constructor(files: ReadonlyMap<string, string>) {
    for (const [file, src] of files) {
      const name = /^package\s+(\w+)/m.exec(src)?.[1] ?? '';
      this.sources.set(name, [...(this.sources.get(name) ?? []), { file, src }]);
    }
    const main = this.pkg('main');
    this.routes = main ? registeredRoutes(main.texts, [...main.funcs.values()]).routes : [];
  }

  private pkg(name: string): GoPackage | null {
    const known = this.packages.get(name);
    if (known) return known;
    const sources = this.sources.get(name);
    if (!sources) return null;
    const texts = sources.map((s) => blankComments(s.src));
    const funcs = texts.flatMap((t, i) => goFunctions(name, t, sources[i].file)).map((f): [string, GoFunc] => [f.name, f]);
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
      type = type && this.fieldType(type, field)?.replace(/^\*/, '');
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

  /** The type of a field of a struct of package main. */
  private fieldType(struct: string, field: string): string | null {
    const body = this.structBody('main', struct);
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
    if (parts.length > 2) return null;
    if (parts.length === 2 && parts[0] === f.receiverName) key = `${f.receiverType}.${parts[1]}`;
    else if (parts.length === 2) [home, key] = parts;
    const func = this.pkg(home)?.funcs.get(key);
    return func ? { pkg: home, func } : null;
  }

  /** What the handler and the helpers it hands its context to read of the query string. */
  reads(handler: GoFunc): Reads {
    const out: Reads = { names: new Set(), bound: new Set(), unknown: [] };
    this.collect(handler.pkg, handler, new Map(), out, new Set());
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
  /** Requests with a query string to the AIM backend, the unresolved included. */
  requests: number;
  /** Requests whose method, path, route and handler were all found. */
  resolved: number;
  /** Parameters compared with what the handler reads. */
  parameters: number;
  /** One line for each resolved request, for the output. */
  checked: string[];
  gaps: { id: string; text: string }[];
  unresolved: { id: string; text: string }[];
  leftOut: LeftOut[];
}

const gapId = (g: { file: string; route: string; param: string }) => `${g.file} ${g.route} ?${g.param}`;

function check(requests: readonly SdkRequest[], leftOut: readonly LeftOut[], backend: Backend): Findings {
  const out: Findings = { requests: 0, resolved: 0, parameters: 0, checked: [], gaps: [], unresolved: [], leftOut: [...leftOut] };
  for (const request of requests) {
    const { file, line, method, path } = request;
    const route = method && path ? backend.match(method, path) : null;
    if (request.otherHost) {
      out.leftOut.push({ file, line, why: request.otherHost });
      continue;
    }
    // Another server's endpoint: neither under /api/ nor registered by the backend.
    if (method && path && !route && !path.startsWith('/api/')) {
      out.leftOut.push({ file, line, why: `its path ${path} is neither under /api/ nor one the backend registers` });
      continue;
    }
    out.requests++;
    const where = `${file} ${method ?? '(method?)'} ${path ?? '(path?)'}`;
    const unresolved = (why: string) => out.unresolved.push({ id: `${where}: ${why}`, text: `${file}:${line} ${method ?? '(method?)'} ${path ?? '(path?)'}: ${why}` });
    request.unresolved.forEach(unresolved);
    if (!method || !path) continue;
    if (!route) {
      unresolved('the method and path match no route the backend registers');
      continue;
    }
    const handler = backend.handler(route.handler, route.func);
    if (!handler) {
      unresolved(`the handler ${route.handler} cannot be followed to a function`);
      continue;
    }
    if (!handler.file.startsWith(HANDLERS_DIR)) {
      unresolved(`the handler ${route.handler} is ${handler.name} in ${handler.file}, not under ${HANDLERS_DIR}`);
      continue;
    }
    const reads = backend.reads(handler);
    out.resolved++;
    out.checked.push(`${file}:${line} ${method} ${route.path} ?${request.names.join('&')} -> ${handler.name}`);
    for (const param of request.names) {
      if (reads.names.has(param) || reads.bound.has(param.toLowerCase())) out.parameters++;
      else if (reads.unknown.length > 0) unresolved(`?${param} cannot be decided: ${reads.unknown.join('; ')}`);
      else {
        out.parameters++;
        const id = gapId({ file, route: `${method} ${route.path}`, param });
        if (!out.gaps.some((g) => g.id === id)) out.gaps.push({ id, text: `${id} (line ${line}) is not read by ${handler.name} in ${handler.file}` });
      }
    }
  }
  return out;
}

/** What is found and not listed, and what is listed and no longer found. */
function compareWithList(found: readonly { id: string; text: string }[], listed: readonly string[]): { unlisted: string[]; stale: string[] } {
  return {
    unlisted: found.filter((f) => !listed.includes(f.id)).map((f) => f.text),
    stale: listed.filter((id) => !found.some((f) => f.id === id)).map((id) => `${id}: no longer found; remove the entry`),
  };
}

const NONE = { unlisted: [], stale: [] };

describe('the SDK query parameter checker, on a made-up client and backend', () => {
  const server = new Backend(
    new Map([
      [
        'apps/backend/cmd/server/main.go',
        `package main
type Handlers struct {
	Thing *handlers.ThingHandler
}
func mount(app *fiber.App, h *Handlers) {
	v1 := app.Group("/api/v1")
	things := v1.Group("/things")
	things.Use(middleware.Tenant())
	things.Get("/:id/parts", middleware.Trace("trace"), h.Thing.List)
	v1.Get("/others", h.Thing.List)
	v1.Get("/byhand", h.Thing.ByHand)
	v1.Get("/inline", inline)
}
func inline(c fiber.Ctx) error { return nil }
func main() {
	app := fiber.New()
	h := newHandlers()
	mount(app, h)
	app.Get("/.well-known/card", h.Thing.List)
}
func newHandlers() *Handlers { return &Handlers{} }
`,
      ],
      [
        `${HANDLERS_DIR}thing.go`,
        `package handlers
type Filter struct {
	Status string \`query:"status"\`
	Sort   string
}
func page(c fiber.Ctx, name string) string { return c.Query(name) }
func (h *ThingHandler) List(c fiber.Ctx) error {
	var f Filter
	_ = c.Bind().Query(&f)
	_ = c.Query("q", "all") // c.Query("commented")
	_ = page(c, "limit")
	_ = h.db.Query("select")
	return nil
}
func (h *ThingHandler) ByHand(c fiber.Ctx) error {
	_ = c.Queries()
	return nil
}
`,
      ],
      [
        'apps/backend/internal/interfaces/http/middleware/m.go',
        `package middleware
func Tenant() fiber.Handler {
	return func(c fiber.Ctx) error { _ = c.Query("tenant"); return c.Next() }
}
func Trace(prefix string) fiber.Handler {
	return func(c fiber.Ctx) error { _ = c.Query("trace"); return c.Next() }
}
`,
      ],
    ]),
  );
  /** A made-up client: `body` holds its methods. */
  const client = (body: string) => `const BASE = '/api/v1/things';
export class Client {
${body}
  private async get(path: string) {
    const baseUrl = (this.aim as unknown as { config: { baseUrl: string } }).config.baseUrl;
    return fetch(\`\${baseUrl}\${path}\`, { method: 'GET' });
  }
  private async remove(path: string) {
    return fetch(\`\${this.config.baseUrl}\${path}\`, { method: 'DELETE' });
  }
}
`;
  const run = (body: string) => {
    const read = sdkRequests('sdk/made-up.ts', client(body));
    return check(read.requests, read.leftOut, server);
  };
  const unread = (body: string) => run(body).gaps.map((g) => g.id.slice(g.id.indexOf('?') + 1));

  it('reports a planted parameter by file, route and name', () => {
    const found = run('  // `/api/v1/others?commented=1`\n  list(id: string, n = 5) { return this.get(`${BASE}/${id}/parts?limit=${n}&colour=red`); }');
    expect(found.gaps.map((g) => g.text)).toEqual([
      `sdk/made-up.ts GET /api/v1/things/:id/parts ?colour (line 4) is not read by ThingHandler.List in ${HANDLERS_DIR}thing.go`,
    ]);
    expect([found.requests, found.resolved, found.parameters, found.unresolved, found.leftOut]).toEqual([1, 1, 2, [], []]);
    const id = found.gaps[0].id;
    expect(compareWithList(found.gaps, []).unlisted).toHaveLength(1);
    expect(compareWithList(found.gaps, [id])).toEqual(NONE);
    expect(compareWithList([], [id]).stale).toHaveLength(1);
  });

  it('reads the names of a URL, a query text, a URLSearchParams and a params object', () => {
    expect(unread('  a(q: string) { return this.get(`/api/v1/others?q=${encodeURIComponent(q)}&status=x&SORT=y&limit=1`); }')).toEqual([]);
    expect(unread("  a(q: string) { return this.host.request('GET', '/api/v1/others?q=' + q + '&page=' + 2); }")).toEqual(['page']);
    expect(unread('  a(q: string) { const query = `q=${q}&page=2`; return this.get(`/api/v1/others?${query}`); }')).toEqual(['page']);
    expect(unread("  a(q: string) { return this.host.request('GET', `/api/v1/others?${new URLSearchParams({ q, 'page': '2' })}`); }")).toEqual(['page']);
    expect(
      unread("  a(q: string, s?: string) {\n    const params = new URLSearchParams({ q });\n    if (s) params.set('since', s);\n    params.append('limit', '1');\n    const path = s ? `/api/v1/others?${params.toString()}` : '/api/v1/others';\n    return this.get(path);\n  }"),
    ).toEqual(['since']);
    expect(unread("  a(q: string) { return this.http.get('/api/v1/others', { params: { q, page: 2 } }); }")).toEqual(['page']);
  });

  it('counts the reads of the handler and its helpers, not those of the middleware', () => {
    expect(unread('  a() { return this.get(`${BASE}/1/parts?q=a&limit=1&tenant=t&trace=1&commented=1&name=n`); }')).toEqual(['tenant', 'trace', 'commented', 'name']);
    expect(unread("  a() { return fetch(`${this.config.baseUrl}/.well-known/card?q=a&tenant=t`); }")).toEqual(['tenant']);
  });

  it('leaves out, with the reason, what is not sent to the AIM backend', () => {
    const why = (body: string) => {
      const found = run(body);
      expect([found.requests, found.gaps, found.unresolved]).toEqual([0, [], []]);
      return found.leftOut.map((l) => l.why).join();
    };
    expect(why('  a(id: string) { return fetch(`https://provider.example.com/authorize?client_id=${id}`); }')).toContain('names the host provider.example.com');
    expect(why('  a(agentUrl: string) { return fetch(`${agentUrl}/api/v1/tasks?limit=5`); }')).toContain('starts with agentUrl');
    expect(why("  a() { const baseUrl = resolveRegistryUrl(); return fetch(`${baseUrl}/api/v1/x?y=1`); }")).toContain('starts with baseUrl');
    expect(why("  a() { return this.sidecar.request('GET', '/metrics?format=json'); }")).toContain('neither under /api/ nor one the backend registers');
    expect(why("  a(t: string) { return fetch(t, { method: 'POST', body: new URLSearchParams({ grant_type: 'x' }) }); }")).toContain('request body');
    expect(run("  a() { return this.get('/api/v1/others'); }\n  b() { return 'Did it work? yes=1'; }")).toMatchObject({ requests: 0, leftOut: [] });
  });

  it('counts as unresolved what it cannot read, and never drops it', () => {
    const unresolved = (body: string) => {
      const found = run(body);
      expect([found.requests, found.gaps]).toEqual([1, []]);
      return found.unresolved.map((u) => u.id).join();
    };
    expect(unresolved('  a() { return this.get(`/api/v1/nowhere?a=1`); }')).toContain('GET /api/v1/nowhere: the method and path match no route');
    expect(unresolved('  a() { return this.remove(`/api/v1/others?q=1`); }')).toContain('DELETE /api/v1/others: the method and path match no route');
    expect(unresolved('  a() { return this.get(`/api/v1/byhand?a=1`); }')).toContain('?a cannot be decided: ThingHandler.ByHand reads the query string by hand');
    expect(unresolved('  a() { return this.get(`/api/v1/inline?a=1`); }')).toContain(`not under ${HANDLERS_DIR}`);
    expect(unresolved('  a(query: string) { return this.get(`/api/v1/others?${query}`); }')).toContain('the query is query, which is not set');
    expect(unresolved('  a(name: string) { return this.get(`/api/v1/others?${name}=1`); }')).toContain("a parameter's name is built from name");
    expect(unresolved('  a(o: object) { return this.get(`/api/v1/others?${new URLSearchParams({ ...o })}`); }')).toContain("a parameter's name comes from ...o");
    expect(unresolved('  a(path: string) { return this.get(`${path}?q=1`); }')).toContain('(path?): the path is ${path}, which cannot be read');
    expect(unresolved('  a(m: string) { return this.host.call(m, `/api/v1/others?q=1`); }')).toContain('(method?) /api/v1/others: the method this.host.call sends cannot be read');
    expect(unresolved("  a(u: URL) { u.searchParams.set('q', '1'); return u; }")).toContain('sets a query on a URL object');
    expect(unresolved("  a(q: string) { const p = new URLSearchParams({ q }); return this.build(p); }")).toContain('a URLSearchParams whose way into a URL cannot be followed');
    expect(unresolved("  a(n: number) { let path = '/api/v1/others'; path += '?limit=' + n; return this.get(path); }")).toContain('the path is not written with the query');
  });
});

describe("the query parameters the TypeScript SDK's requests send are ones the backend's handlers read", () => {
  const files = shippedFiles();
  const read = files.map((f) => sdkRequests(f, readFileSync(join(REPO_ROOT, f), 'utf8')));
  const goFiles = trackedFiles('apps/backend/cmd/server', 'apps/backend/internal').filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'));
  const backend = new Backend(new Map(goFiles.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const found = check(read.flatMap((r) => r.requests), read.flatMap((r) => r.leftOut), backend);

  it('finds requests with a query string and resolves them to routes and handlers', () => {
    const list = (title: string, lines: readonly string[]) => (lines.length === 0 ? [] : [title, ...lines.map((l) => `  ${l}`)]);
    console.log(
      [
        `${files.length} shipped TypeScript SDK files, ${found.requests} requests to the AIM backend with a query string, ` +
          `${found.resolved} requests checked against their handler, ${found.parameters} query parameters checked, ` +
          `${found.gaps.length} gaps (${KNOWN_GAPS.length} listed), ${found.unresolved.length} unresolved, ` +
          `${found.leftOut.length} left out as not sent to the AIM backend`,
        ...list('checked:', found.checked),
        ...list('gaps:', found.gaps.map((g) => g.text)),
        ...list('unresolved:', found.unresolved.map((u) => u.text)),
        ...list('left out:', found.leftOut.map((l) => `${l.file}:${l.line} ${l.why}`)),
      ].join('\n'),
    );
    expect(files.length).toBeGreaterThan(0);
    expect(found.resolved).toBeGreaterThanOrEqual(MIN_REQUESTS_RESOLVED);
    expect(found.parameters).toBeGreaterThanOrEqual(MIN_PARAMETERS_RESOLVED);
  });

  it('lists each gap once, with a one-line reason, and each unresolved request once', () => {
    const ids = KNOWN_GAPS.map(gapId);
    expect(ids.filter((id, i) => ids.indexOf(id) !== i)).toEqual([]);
    expect(KNOWN_GAPS.filter((g) => g.reason.trim() === '' || g.reason.includes('\n'))).toEqual([]);
    expect(KNOWN_UNRESOLVED.filter((id, i) => KNOWN_UNRESOLVED.indexOf(id) !== i)).toEqual([]);
  });

  it('every parameter sent is read by its handler, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.gaps, KNOWN_GAPS.map(gapId))).toEqual(NONE);
  });

  it('every request is resolved, except the listed ones, and no listed one is stale', () => {
    expect(compareWithList(found.unresolved, KNOWN_UNRESOLVED)).toEqual(NONE);
  });
});
