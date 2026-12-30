import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';
import * as ts from 'typescript';

/**
 * Every query parameter the TypeScript SDK's shipped code sends to the AIM
 * backend is one the handler of that route reads.
 *
 * WHAT THIS ADDS. tests/query-params-sdks-examples.test.ts holds the like for
 * all the SDKs, the examples and the scripts: it reads their source as text,
 * and pairs a parameter with the nearest /api/v1 line. This file reads the
 * TypeScript SDK alone, by its syntax tree: a URL is put together from the
 * expression handed to the call that sends it, through the variables, the
 * branches and the later += that build it, and each request is compared with
 * the one handler its method and path reach. What it cannot read it counts.
 * The tests it follows export nothing (and importing a test file would run its
 * tests a second time), so the readers it needs are written here.
 *
 * THE REQUESTS. The tracked .ts files under sdk/typescript/src, without
 * *.test.ts and *.d.ts, parsed with the TypeScript compiler; comments are not
 * read. Every string, template literal and + chain is followed to the call it
 * is handed to, directly or through a variable, and the call's whole argument
 * is read there:
 *   - a template nested in a template, both sides of `a ? b : c`, `a || b` and
 *     `a ?? b`, and the right side of `a && b`, wherever they stand;
 *   - a variable's text, with what later `v += ...` and `v = v + ...` add;
 *   - a written list joined with .join('&'), with what .push() adds to it;
 *   - a URLSearchParams (its object, its .set() and .append() calls) and an
 *     object of parameters (its members, and those assigned later);
 *   - the params, searchParams, query or qs member of the options handed to
 *     the call, written `params: x` or `params`.
 * The method is the one written beside the path (request('GET', path)), the
 * `method` of the options, or the one `method` the file's own client method
 * (this.get(path)) sends.
 *
 * THE AIM BACKEND is a path with no host, or one behind the client's
 * config.baseUrl, behind the sign-in command's aimUrl, or behind a field that
 * a class fills from a constructor argument every `new` in the SDK gives the
 * config.baseUrl (OAuthTokenManager's this.baseUrl). Left out, counted and
 * printed with the reason: a URL with a host written in it, a URL behind
 * another address whose path the backend does not register (another agent, a
 * registry), a path that is neither under /api/ nor registered, a
 * URLSearchParams sent as a request body, and a text only logged, encoded or
 * thrown: every use of the variable that holds it is one of these. A use that
 * may send it, or that cannot be read (new URL(url, base), return url), is
 * counted instead, as a request or as unresolved.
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
 * is no longer found. A request whose method, address, path, names, route or
 * handler cannot be read is unresolved: counted, printed, and held against
 * KNOWN_UNRESOLVED in the same way. So is an expression that may add
 * parameters and cannot be read: one after a parameter's value
 * (`?q=${q}${more}`), at the end of a path's segment (`/tasks${query}`), or
 * handed to a GET beside its path (get(path, options)). An expression that is
 * a whole segment, or a whole value, stands for one. A path that ends with
 * such an expression is counted wherever it stands: handed to a call that
 * sends it or to another call, inside new URL(...), returned by a helper
 * (return `${BASE}/tasks${query}`), kept in a variable, a field or a member;
 * and, handed to fetch, to the file's own client or to new URL(...), also
 * where it does not start with a slash. A URL object and a helper's result are
 * not followed to the call that sends them: a URL inside new URL(...), and one
 * a helper returns, is counted where it is written, as unresolved, its call
 * not found. Only logged or thrown, it is left out with that reason. A text
 * with a query that does not start as a path (new URL('api/v1/x?a=1', base))
 * is counted too, whether or not a call that sends it is found. Only words
 * ('Did it work? yes=1') and a regular expression's source ('(?:a|b)') are no
 * request, and only where they neither start as a path nor are handed to a
 * sending call.
 * Floors on the requests and parameters resolved keep the test from passing by
 * finding nothing. Nothing is run and nothing is sent.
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
/** Members of a request's options that a client turns into a query string. */
const QUERY_OPTIONS = new Set(['params', 'searchParams', 'query', 'qs']);
/** Members of a request's options that hold its URL. */
const URL_OPTIONS = new Set(['url', 'uri', 'path', 'href', 'endpoint']);
/** Calls that send nothing: a URL handed to one of them only is not a request. */
const NOT_SENDERS = new Set(['log', 'debug', 'info', 'warn', 'error', 'stringify', 'encodeURIComponent', 'out', 'err']);
/** Members of a text that answer a question about it and give no text: a use of a URL through one of them sends nothing. */
const TEXT_TESTS = new Set(['length', 'includes', 'startsWith', 'endsWith', 'indexOf']);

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
  /** An address the URL starts with that is not known to be the AIM backend's, or null. */
  address: string | null;
}

interface LeftOut {
  file: string;
  line: number;
  why: string;
}

/** Query parameter names, and what could not be read of them. */
class Names {
  readonly names = new Set<string>();
  readonly unresolved = new Set<string>();
  /** The `new URLSearchParams(...)` expressions they were read from. */
  readonly made = new Set<ts.Node>();

  add(other: Names): void {
    other.names.forEach((n) => this.names.add(n));
    other.unresolved.forEach((u) => this.unresolved.add(u));
    other.made.forEach((m) => this.made.add(m));
  }
}

/** A piece of a text: literal text, an expression whose value is not written, one of several texts, or a whole query. */
type Part = string | { hole: ts.Expression } | { either: Part[][] } | { query: Names };

/** One URL a text can be, with every parameter name it can carry. */
interface Form {
  /** The expression the URL starts with. */
  base: ts.Expression | null;
  path: string;
  /** Whether a ? follows the path. */
  asked: boolean;
  /** The expression the path ends with, straight after other text of its last segment. */
  tail: ts.Expression | null;
  /** Whether a blank stands where a parameter's name would: the mark of words, not of a URL. */
  blank: boolean;
  /** Whether its ? opens a group, as in (?:a|b): the mark of a regular expression's source, not of a URL. */
  group: boolean;
  query: Names;
}

/** Where the reading of a text stands. `lost`: in a parameter whose name could not be read. */
interface State {
  base: ts.Expression | null;
  path: string;
  tail: ts.Expression | null;
  mode: 'path' | 'name' | 'value' | 'lost' | 'end';
  name: string;
  /** Whether the value has begun. */
  filled: boolean;
}

/** The call an expression is handed to. */
interface Sink {
  expr: ts.Expression;
  call: ts.CallExpression | null;
  /** The member of the call's options it is, if it is one. */
  member: string | null;
}

const HOLE = '\u0001';
const NAME = /^[\w.\-[\]%]+$/;
/** What stands where a parameter's name does, whether it can be read as one or not ($top, a:b). */
const WRITTEN = '[^\\s&=#?<>]+';

const parse = (file: string, source: string) => ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);

function walk(node: ts.Node, each: (n: ts.Node) => void): void {
  each(node);
  ts.forEachChild(node, (child) => walk(child, each));
}

function unwrap(e: ts.Expression): ts.Expression {
  return ts.isParenthesizedExpression(e) || ts.isAsExpression(e) || ts.isNonNullExpression(e) || ts.isSatisfiesExpression(e) || ts.isTypeAssertionExpression(e)
    ? unwrap(e.expression)
    : e;
}

const isWrapper = (n: ts.Node) =>
  ts.isParenthesizedExpression(n) || ts.isAsExpression(n) || ts.isNonNullExpression(n) || ts.isSatisfiesExpression(n) || ts.isTypeAssertionExpression(n);
const textOf = (node: ts.Node) => node.getText().replace(/\s+/g, ' ');
const isLiteralText = (n: ts.Node): n is ts.StringLiteral | ts.NoSubstitutionTemplateLiteral => ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n);
const isBinary = (n: ts.Node, ...kinds: ts.SyntaxKind[]): n is ts.BinaryExpression => ts.isBinaryExpression(n) && kinds.includes(n.operatorToken.kind);
const isPlus = (n: ts.Node): n is ts.BinaryExpression => isBinary(n, ts.SyntaxKind.PlusToken);
const isOr = (n: ts.Node): n is ts.BinaryExpression => isBinary(n, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken);
const isAnd = (n: ts.Node): n is ts.BinaryExpression => isBinary(n, ts.SyntaxKind.AmpersandAmpersandToken);
const isAppend = (n: ts.Node): n is ts.BinaryExpression => isBinary(n, ts.SyntaxKind.PlusEqualsToken);
const isWrite = (n: ts.Node): n is ts.BinaryExpression =>
  isBinary(n, ts.SyntaxKind.EqualsToken, ts.SyntaxKind.PlusEqualsToken, ts.SyntaxKind.BarBarEqualsToken, ts.SyntaxKind.QuestionQuestionEqualsToken);
const isNothing = (n: ts.Node) => n.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(n) && n.text === 'undefined');
const isUrlObject = (n: ts.Node): n is ts.NewExpression => ts.isNewExpression(n) && ts.isIdentifier(n.expression) && n.expression.text === 'URL';
const isSearchParams = (n: ts.Node): n is ts.NewExpression => ts.isNewExpression(n) && ts.isIdentifier(n.expression) && n.expression.text === 'URLSearchParams';

/** The name a call calls: f() and x.y.f() are both f. */
function calleeName(call: ts.CallExpression): string {
  const callee = unwrap(call.expression);
  return ts.isIdentifier(callee) ? callee.text : ts.isPropertyAccessExpression(callee) ? callee.name.text : '';
}

/** The text of a member's name, or null where it is computed. */
function memberName(name: ts.PropertyName): string | null {
  if (ts.isIdentifier(name) || isLiteralText(name) || ts.isNumericLiteral(name)) return name.text;
  return ts.isComputedPropertyName(name) && isLiteralText(name.expression) ? name.expression.text : null;
}

/** x.replace(/\/$/, '') and x.trim() are the address x. */
function addressOf(expr: ts.Expression): ts.Expression {
  const e = unwrap(expr);
  const callee = ts.isCallExpression(e) ? e.expression : null;
  return callee && ts.isPropertyAccessExpression(callee) && ['replace', 'trim'].includes(callee.name.text) ? addressOf(callee.expression) : e;
}

const isConfigBaseUrl = (e: ts.Expression) => /(?:^|\.)config\.baseUrl$/.test(e.getText().replace(/\s+/g, ''));

/** The fields, as Class.field, that hold the client's config.baseUrl because every `new Class(...)` is given it. */
function aimAddressFields(files: readonly ts.SourceFile[]): Set<string> {
  const made = new Map<string, ts.NewExpression[]>();
  for (const sf of files) {
    walk(sf, (n) => {
      if (ts.isNewExpression(n) && ts.isIdentifier(n.expression)) made.set(n.expression.text, [...(made.get(n.expression.text) ?? []), n]);
    });
  }
  const out = new Set<string>();
  for (const sf of files) {
    walk(sf, (n) => {
      if (!ts.isClassDeclaration(n) || !n.name) return;
      const name = n.name.text;
      const makers = made.get(name) ?? [];
      const body = n.members.filter(ts.isConstructorDeclaration).find((c) => c.body);
      if (!body || makers.length === 0) return;
      const given = body.parameters.map(
        (p, i) =>
          ts.isIdentifier(p.name) && makers.every((m) => m.arguments?.[i] !== undefined && isConfigBaseUrl(addressOf(m.arguments[i]))) ? p.name.text : null,
      );
      body.parameters.forEach((p, i) => {
        if (given[i] && ts.isParameterPropertyDeclaration(p, body)) out.add(`${name}.${given[i]}`);
      });
      walk(body.body!, (w) => {
        if (!isBinary(w, ts.SyntaxKind.EqualsToken) || !ts.isPropertyAccessExpression(w.left) || w.left.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
        const from = addressOf(w.right);
        if (ts.isIdentifier(from) && given.includes(from.text)) out.add(`${name}.${w.left.name.text}`);
      });
    });
  }
  return out;
}

/** The requests with a query string one source file sends, and what is left out of them at sight. */
function sdkRequests(sf: ts.SourceFile, aimFields: ReadonlySet<string>): { requests: SdkRequest[]; leftOut: LeftOut[] } {
  const file = sf.fileName;
  const requests: SdkRequest[] = [];
  const leftOut: LeftOut[] = [];
  /** URLSearchParams expressions a request accounts for. */
  const consumed = new Set<ts.Node>();
  /** URLSearchParams expressions read in a URL that is left out as not sent. */
  const unsent = new Set<ts.Node>();
  const lineOf = (node: ts.Node) => sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;

  // --- Variables ---

  /** Where a name is declared: a variable, or (null) something whose value is not written, and the node it is seen in. */
  interface Declared {
    at: ts.Node;
    variable: ts.VariableDeclaration | null;
    scope: ts.Node;
  }

  const binds = (name: ts.BindingName, text: string): boolean =>
    ts.isIdentifier(name) ? name.text === text : name.elements.some((e) => !ts.isOmittedExpression(e) && binds(e.name, text));

  /** The declaration an identifier refers to: the innermost one around it. */
  const declarationOf = (id: ts.Identifier): Declared | null => {
    for (let scope: ts.Node = id.parent; scope; scope = scope.parent) {
      const lists: ts.VariableDeclarationList[] = [];
      let loop = false;
      if (ts.isFunctionLike(scope)) {
        const p = scope.parameters.find((q) => binds(q.name, id.text));
        if (p) return { at: p, variable: null, scope };
      } else if (ts.isCatchClause(scope)) {
        if (scope.variableDeclaration && binds(scope.variableDeclaration.name, id.text)) return { at: scope, variable: null, scope };
      } else if (ts.isForStatement(scope) || ts.isForOfStatement(scope) || ts.isForInStatement(scope)) {
        loop = !ts.isForStatement(scope);
        if (scope.initializer && ts.isVariableDeclarationList(scope.initializer)) lists.push(scope.initializer);
      } else {
        const statements = ts.isBlock(scope) || ts.isSourceFile(scope) || ts.isModuleBlock(scope) ? scope.statements : ts.isCaseBlock(scope) ? scope.clauses.flatMap((c) => [...c.statements]) : [];
        for (const s of statements) if (ts.isVariableStatement(s)) lists.push(s.declarationList);
      }
      const d = lists.flatMap((l) => [...l.declarations]).find((v) => binds(v.name, id.text));
      if (d) return { at: d, variable: !loop && ts.isIdentifier(d.name) ? d : null, scope };
    }
    return null;
  };

  /** The other places a declared name is used in. */
  const usesOf = (name: string, declared: Declared): ts.Identifier[] => {
    const out: ts.Identifier[] = [];
    walk(declared.scope, (n) => {
      if (!ts.isIdentifier(n) || n.text !== name) return;
      const p = n.parent;
      if ((ts.isPropertyAccessExpression(p) || ts.isPropertyAssignment(p) || ts.isVariableDeclaration(p) || ts.isParameter(p)) && p.name === n) return;
      if (declarationOf(n)?.at === declared.at) out.push(n);
    });
    return out;
  };

  /** The values a variable is set to as a whole. */
  const valuesOf = (id: ts.Identifier, declared: Declared): ts.Expression[] => {
    const init = declared.variable?.initializer;
    const writes = usesOf(id.text, declared).flatMap((u) => {
      const p: ts.Node = u.parent;
      return isWrite(p) && p.operatorToken.kind !== ts.SyntaxKind.PlusEqualsToken && p.left === u ? [p.right] : [];
    });
    return [...(init ? [init] : []), ...writes];
  };

  // --- Texts ---

  /** Whether a text holds something written other than a number. */
  const hasText = (parts: readonly Part[]): boolean =>
    parts.some((p) => (typeof p === 'string' ? !/^\d+$/.test(p) : 'either' in p ? p.either.some(hasText) : 'query' in p));

  /** Whether an expression is a URLSearchParams, on any of its branches. */
  const holdsSearchParams = (expr: ts.Expression): boolean => {
    const e = unwrap(expr);
    if (ts.isConditionalExpression(e)) return holdsSearchParams(e.whenTrue) || holdsSearchParams(e.whenFalse);
    if (isBinary(e, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.AmpersandAmpersandToken)) return holdsSearchParams(e.left) || holdsSearchParams(e.right);
    return isSearchParams(e);
  };

  /** A text without the variable it starts with, or null where it does not start with it. */
  const withoutLead = (parts: readonly Part[], at: ts.Node): Part[] | null => {
    const [first, ...rest] = parts;
    if (first === undefined || typeof first === 'string') return null;
    if ('hole' in first) return ts.isIdentifier(first.hole) && declarationOf(first.hole)?.at === at ? rest : null;
    if (!('either' in first)) return null;
    const each = first.either.map((o) => withoutLead(o, at));
    return each.every((o): o is Part[] => o !== null) ? [{ either: each }, ...rest] : null;
  };

  const busy = new Set<ts.Node>();

  /** A variable's text: what it is set to, and what is added to it later. */
  const variableText = (id: ts.Identifier): Part[] => {
    const hole: Part[] = [{ hole: id }];
    const declared = declarationOf(id);
    if (!declared || busy.has(declared.at)) return hole;
    const values = valuesOf(id, declared);
    if (declared.variable && values.some(holdsSearchParams)) {
      const query = new Names();
      paramNames(id, query);
      return [{ query }];
    }
    busy.add(declared.at);
    const bases: Part[][] = declared.variable ? [] : [hole];
    const added: Part[] = [];
    for (const value of values) {
      const text = evaluate(value);
      const rest = value === declared.variable?.initializer ? null : withoutLead(text, declared.at);
      if (rest) added.push({ either: [[], rest] });
      else bases.push(text);
    }
    for (const use of usesOf(id.text, declared)) {
      if (isAppend(use.parent) && use.parent.left === use) added.push({ either: [[], evaluate(use.parent.right)] });
    }
    busy.delete(declared.at);
    const text: Part[] = [...(bases.length === 1 ? bases[0] : bases.length === 0 ? hole : [{ either: bases }]), ...added];
    return hasText(text) ? text : hole;
  };

  /** The text of `[a, b].join('&')`, or of a list variable filled with .push() and joined; null where the list is not written. */
  const joinedText = (call: ts.CallExpression): Part[] | null => {
    const callee = call.expression;
    const separator = call.arguments[0];
    if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'join' || !separator || !isLiteralText(separator)) return null;
    const list = unwrap(callee.expression);
    const items: { value: ts.Expression; always: boolean }[] = [];
    const take = (array: ts.Expression, always: boolean) => {
      const a = unwrap(array);
      if (!ts.isArrayLiteralExpression(a)) return false;
      a.elements.forEach((value) => items.push({ value, always }));
      return true;
    };
    if (ts.isIdentifier(list)) {
      const declared = declarationOf(list);
      const values = declared?.variable ? valuesOf(list, declared) : [];
      if (!declared || values.length === 0 || busy.has(declared.at) || !values.every((v) => take(v, values.length === 1))) return null;
      for (const use of usesOf(list.text, declared)) {
        const p = use.parent;
        if (ts.isPropertyAccessExpression(p) && p.name.text === 'push' && ts.isCallExpression(p.parent)) p.parent.arguments.forEach((value) => items.push({ value, always: false }));
        else if (ts.isCallExpression(p) && p.arguments.includes(use)) return null;
      }
    } else if (!take(list, true)) return null;
    if (items.some((i) => ts.isSpreadElement(i.value))) return null;
    return items.flatMap(({ value, always }, i): Part[] => {
      const text = [...(i > 0 ? [separator.text] : []), ...evaluate(value)];
      return always ? text : [{ either: [[], text] }];
    });
  };

  /** A text expression as its pieces. */
  const evaluate = (expr: ts.Expression): Part[] => {
    const e = unwrap(expr);
    if (isLiteralText(e) || ts.isNumericLiteral(e)) return e.text === '' ? [] : [e.text];
    if (isNothing(e)) return [];
    if (ts.isTemplateExpression(e)) {
      return [e.head.text, ...e.templateSpans.flatMap((s) => [...evaluate(s.expression), s.literal.text])].filter((p) => p !== '');
    }
    if (isPlus(e)) {
      const parts = [...evaluate(e.left), ...evaluate(e.right)];
      return hasText(parts) ? parts : [{ hole: e }];
    }
    if (ts.isConditionalExpression(e)) return [{ either: [evaluate(e.whenTrue), evaluate(e.whenFalse)] }];
    if (isAnd(e)) return [{ either: [[], evaluate(e.right)] }];
    if (isOr(e)) return [{ either: [evaluate(e.left), evaluate(e.right)] }];
    if (isSearchParams(e)) {
      const query = new Names();
      paramNames(e, query);
      return [{ query }];
    }
    if (ts.isIdentifier(e)) return variableText(e);
    if (ts.isCallExpression(e)) {
      const callee = e.expression;
      const same =
        ts.isPropertyAccessExpression(callee) && callee.name.text === 'toString' && e.arguments.length === 0
          ? callee.expression
          : ts.isIdentifier(callee) && callee.text === 'String' && e.arguments.length === 1
            ? e.arguments[0]
            : null;
      const parts = same ? evaluate(same) : [];
      if (hasText(parts)) return parts;
      const joined = joinedText(e);
      if (joined && hasText(joined)) return joined;
    }
    return [{ hole: e }];
  };

  // --- Objects of parameters ---

  const following = new Set<ts.Node>();

  /** Adds the names an object of parameters, a URLSearchParams or a query text holds. */
  const paramNames = (expr: ts.Expression, into: Names): void => {
    const e = unwrap(expr);
    const unread = (n: ts.Node) => into.unresolved.add(`a parameter's name comes from ${textOf(n)}`);
    if (isNothing(e) || e.kind === ts.SyntaxKind.FalseKeyword) return;
    if (ts.isConditionalExpression(e)) {
      paramNames(e.whenTrue, into);
      paramNames(e.whenFalse, into);
    } else if (isOr(e)) {
      paramNames(e.left, into);
      paramNames(e.right, into);
    } else if (isAnd(e)) {
      paramNames(e.right, into);
    } else if (isSearchParams(e)) {
      into.made.add(e);
      if (e.arguments?.[0]) paramNames(e.arguments[0], into);
    } else if (ts.isObjectLiteralExpression(e)) {
      for (const p of e.properties) {
        const name = ts.isPropertyAssignment(p) || ts.isShorthandPropertyAssignment(p) ? memberName(p.name) : null;
        if (name !== null) into.names.add(name);
        else if (ts.isSpreadAssignment(p)) paramNames(p.expression, into);
        else unread(p);
      }
    } else if (ts.isArrayLiteralExpression(e)) {
      for (const pair of e.elements) {
        const key = ts.isArrayLiteralExpression(pair) ? pair.elements[0] : undefined;
        if (key && isLiteralText(key)) into.names.add(key.text);
        else unread(pair);
      }
    } else if (ts.isIdentifier(e) && variableParams(e, into)) {
      return;
    } else {
      const parts = evaluate(e);
      if (!hasText(parts)) into.unresolved.add(`the query is ${textOf(e)}, whose names cannot be read`);
      else for (const form of formsOf(['?', ...parts])) into.add(form.query);
    }
  };

  /** Adds the names of a variable that holds an object or a URLSearchParams; false where it holds neither. */
  const variableParams = (id: ts.Identifier, into: Names): boolean => {
    const declared = declarationOf(id);
    if (!declared?.variable || following.has(declared.at)) return false;
    const values = valuesOf(id, declared);
    const isObject = (v: ts.Expression): boolean => {
      const e = unwrap(v);
      return ts.isObjectLiteralExpression(e) || ts.isArrayLiteralExpression(e) || (ts.isConditionalExpression(e) && (isObject(e.whenTrue) || isObject(e.whenFalse)));
    };
    if (!values.some((v) => isObject(v) || holdsSearchParams(v))) return false;
    following.add(declared.at);
    values.forEach((v) => paramNames(v, into));
    for (const use of usesOf(id.text, declared)) {
      const p = use.parent;
      const unread = (n: ts.Node) => into.unresolved.add(`a parameter's name comes from ${textOf(n)}`);
      if (ts.isPropertyAccessExpression(p) && p.expression === use) {
        const call = ts.isCallExpression(p.parent) && p.parent.expression === p ? p.parent : null;
        if (call && ['set', 'append', 'push'].includes(p.name.text)) {
          const key = call.arguments[0];
          if (key && isLiteralText(key) && p.name.text !== 'push') into.names.add(key.text);
          else unread(call);
        } else if (isWrite(p.parent) && p.parent.left === p) {
          into.names.add(p.name.text);
        }
      } else if (ts.isElementAccessExpression(p) && p.expression === use && isWrite(p.parent) && p.parent.left === p) {
        if (isLiteralText(p.argumentExpression)) into.names.add(p.argumentExpression.text);
        else unread(p.parent);
      } else if (ts.isCallExpression(p) && p.arguments.includes(use) && !['String', 'stringify', 'keys', 'entries', 'values', ...NOT_SENDERS].includes(calleeName(p))) {
        // Handed on whole: the function may add to it.
        unread(p);
      }
    }
    following.delete(declared.at);
    return true;
  };

  // --- From a text to the URLs it can be ---

  /** Whether an expression writes a further parameter (`&name=`) outside an encoded value. */
  const writesNames = (node: ts.Node): boolean => {
    if (ts.isCallExpression(node) && calleeName(node) === 'encodeURIComponent') return false;
    if ((isLiteralText(node) || ts.isTemplateHead(node) || ts.isTemplateMiddleOrTemplateTail(node)) && new RegExp(`&(?:${WRITTEN}=|$)`).test(node.text)) return true;
    let found = false;
    ts.forEachChild(node, (child) => {
      found = found || writesNames(child);
    });
    return found;
  };
  const isEncoded = (expr: ts.Expression) => {
    const e = unwrap(expr);
    return ts.isNumericLiteral(e) || (ts.isCallExpression(e) && calleeName(e) === 'encodeURIComponent');
  };

  /** Every URL a text can be, with all the names it can carry. */
  const formsOf = (parts: readonly Part[]): Form[] => {
    const forms = new Map<string, Form>();
    const formOf = (s: State): Form => {
      const key = `${s.base ? textOf(s.base) : ''} ${s.path}`;
      if (!forms.has(key)) forms.set(key, { base: s.base, path: s.path, asked: false, tail: null, blank: false, group: false, query: new Names() });
      return forms.get(key)!;
    };
    const commit = (s: State) => {
      if (s.name === '') return;
      const query = formOf(s).query;
      if (/\s/.test(s.name)) formOf(s).blank = true;
      if (NAME.test(s.name) && !/%(?![0-9a-f]{2})/i.test(s.name)) query.names.add(decodeURIComponent(s.name));
      else query.unresolved.add(`${JSON.stringify(s.name)} is not a parameter's name`);
    };
    const literal = (from: State, text: string): State => {
      const s = { ...from };
      for (let rest = text; rest !== '' && s.mode !== 'end'; ) {
        const at = rest.search(s.mode === 'path' ? /[?#]/ : s.mode === 'name' ? /[=&#]/ : /[&#]/);
        const bit = at < 0 ? rest : rest.slice(0, at);
        const stop = at < 0 ? '' : rest[at];
        rest = at < 0 ? '' : rest.slice(at + 1);
        if (s.mode === 'path') {
          s.path += bit;
          if (bit !== '') s.tail = null;
        } else if (s.mode === 'name') {
          s.name += bit;
          if (stop !== '') commit(s);
        } else if (bit !== '') {
          s.filled = true;
        }
        if (stop === '') continue;
        if (stop === '?') {
          formOf(s).asked = true;
          if (s.path.endsWith('(') && /^[:=!<]/.test(rest)) formOf(s).group = true;
        }
        else if (stop === '#' && s.mode === 'path') formOf(s).tail = s.tail;
        s.mode = stop === '#' ? 'end' : stop === '=' ? 'value' : 'name';
        s.name = '';
        s.filled = false;
      }
      return s;
    };
    const hole = (from: State, expr: ts.Expression): State => {
      const s = { ...from };
      const unread = (why: string) => formOf(s).query.unresolved.add(why);
      if (s.mode === 'path') {
        if (s.path === '' && !s.base) return { ...s, base: expr };
        return { ...s, path: s.path + HOLE, tail: s.path === '' || s.path.endsWith('/') || isEncoded(expr) ? null : expr };
      }
      if (s.mode === 'name') {
        if (s.name === '') paramNames(expr, formOf(s).query);
        else unread(`a parameter's name is built from ${textOf(expr)}`);
        return { ...s, mode: 'lost', name: '' };
      }
      if (s.mode === 'value') {
        if (s.filled ? !isEncoded(expr) : writesNames(expr)) unread(`${textOf(expr)}, in a parameter's value, may add parameters`);
        s.filled = true;
      }
      return s;
    };
    const step = (states: readonly State[], part: Part): State[] => {
      let next: State[];
      if (typeof part === 'string') next = states.map((s) => literal(s, part));
      else if ('hole' in part) next = states.map((s) => hole(s, part.hole));
      else if ('either' in part) next = part.either.flatMap((option) => option.reduce(step, [...states]));
      else {
        next = states.map((s) => {
          const query = formOf(s).query;
          query.add(part.query);
          if (s.mode !== 'name' || s.name !== '') query.unresolved.add('a URLSearchParams is put in a URL without a ? or & before it');
          return { ...s, mode: 'value', name: '', filled: true };
        });
      }
      const seen = new Map(next.map((s) => [JSON.stringify([s.base && textOf(s.base), s.path, s.tail && textOf(s.tail), s.mode, s.name, s.filled]), s]));
      return [...seen.values()];
    };
    const start: State = { base: null, path: '', tail: null, mode: 'path', name: '', filled: false };
    for (const s of parts.reduce(step, [start])) {
      if (s.mode === 'name') commit(s);
      const form = formOf(s);
      if (s.mode === 'path') form.tail ??= s.tail;
    }
    return [...forms.values()];
  };

  // --- From a text to the calls it is handed to ---

  /** The longest text expression a node is part of, or null where its value goes no further. */
  const wholeText = (node: ts.Expression): ts.Expression | null => {
    const p = node.parent;
    if (ts.isTemplateSpan(p)) return wholeText(p.parent);
    if (isPlus(p) || isOr(p) || isWrapper(p)) return wholeText(p as ts.Expression);
    if (isAnd(p)) return p.right === node ? wholeText(p) : null;
    if (ts.isConditionalExpression(p)) return p.condition === node ? null : wholeText(p);
    // A test of the text gives none of it on: if (url), !url, url === other, typeof url.
    if (ts.isIfStatement(p) || ts.isWhileStatement(p) || ts.isDoStatement(p) || ts.isTypeOfExpression(p)) return null;
    if (ts.isPrefixUnaryExpression(p) && p.operator === ts.SyntaxKind.ExclamationToken) return null;
    if (isBinary(p, ts.SyntaxKind.EqualsEqualsEqualsToken, ts.SyntaxKind.ExclamationEqualsEqualsToken, ts.SyntaxKind.EqualsEqualsToken, ts.SyntaxKind.ExclamationEqualsToken)) return null;
    if (ts.isPropertyAccessExpression(p) && p.name.text === 'toString' && ts.isCallExpression(p.parent)) return wholeText(p.parent);
    if (ts.isCallExpression(p) && ts.isIdentifier(p.expression) && p.expression.text === 'String') return wholeText(p);
    if (ts.isArrayLiteralExpression(p) && ts.isPropertyAccessExpression(p.parent) && ts.isCallExpression(p.parent.parent) && joinedText(p.parent.parent)) return wholeText(p.parent.parent);
    return node;
  };

  /** The logged, encoded or thrown uses of a text that another use of it may send: they are not left out. */
  const yielded = new Set<ts.Node>();

  /** Whether a text that ends up there is known not to be sent: it is logged, encoded or thrown. */
  const isSilent = ({ expr, call }: Sink): boolean =>
    call ? NOT_SENDERS.has(calleeName(call)) : ts.isNewExpression(expr.parent) && /Error$/.test(textOf(expr.parent.expression));

  /**
   * Where a text ends up: the calls it is handed to, or itself where none is found. Every use of a variable that holds
   * it is one place: a use that is no call's argument (new URL(url, base), return url, this.url = url, url.trim())
   * stands for itself, and is counted where it is read. A use known not to send the text gives way only to a use that
   * is not known so, so a text is left out as not sent only where every use of it is known not to send it. A text
   * written back to the variable it is read from (path = path + '&a=1') is that variable's, and has no place of its own.
   */
  const sinksOf = (node: ts.Expression, seen: ReadonlySet<ts.Node> = new Set()): Sink[] => {
    const expr = wholeText(node);
    if (!expr) return [];
    const p = expr.parent;
    const alone: Sink[] = [{ expr, call: null, member: null }];
    if (ts.isCallExpression(p) && p.arguments.includes(expr)) return [{ expr, call: p, member: null }];
    if ((ts.isPropertyAssignment(p) && p.initializer === expr) || ts.isShorthandPropertyAssignment(p)) {
      const holder = p.parent.parent;
      const call = ts.isCallExpression(holder) && holder.arguments.includes(p.parent) ? holder : null;
      return [{ expr, call, member: memberName(p.name) }];
    }
    const name = ts.isVariableDeclaration(p) && p.initializer === expr ? p.name : isWrite(p) && p.right === expr ? p.left : null;
    if (!name || !ts.isIdentifier(name)) return alone;
    const declared = declarationOf(name);
    if (!declared) return alone;
    if (seen.has(declared.at)) return [];
    const further = usesOf(name.text, declared)
      .filter((u) => !(isWrite(u.parent) && u.parent.left === u) && !(ts.isPropertyAccessExpression(u.parent) && TEXT_TESTS.has(u.parent.name.text)))
      .flatMap((u) => sinksOf(u, new Set([...seen, declared.at])));
    // The variable, with all that is added to it, stands for the text: once, where it is declared.
    const own = (ts.isVariableDeclaration(declared.at) || ts.isParameter(declared.at)) && ts.isIdentifier(declared.at.name) ? declared.at.name : name;
    if (further.length === 0) return [{ expr: own, call: null, member: null }];
    const open = further.filter((s) => !isSilent(s));
    if (open.length > 0) further.forEach((s) => isSilent(s) && yielded.add(s.expr));
    return open.length > 0 ? open : further;
  };

  // --- The method and the address ---

  /** The method of the request a call sends, or null. */
  const methodOf = (call: ts.CallExpression): string | null => {
    for (const arg of call.arguments) {
      if (isLiteralText(arg) && HTTP_METHODS.includes(arg.text.toUpperCase())) return arg.text.toUpperCase();
    }
    const options = call.arguments.flatMap((a) => membersOf(a).members);
    const written = options.find((m) => m.name === 'method');
    if (written) {
      const text = evaluate(written.value);
      return text.length === 1 && typeof text[0] === 'string' ? text[0].toUpperCase() : null;
    }
    const name = calleeName(call);
    if (name === 'fetch') return call.arguments.length === 1 || options.length > 0 ? 'GET' : null;
    // A method of the file's own client: the one method its requests are sent with.
    const callee = unwrap(call.expression);
    const own = ts.isIdentifier(callee) || (ts.isPropertyAccessExpression(callee) && callee.expression.kind === ts.SyntaxKind.ThisKeyword);
    const sent = new Set<string>();
    let declared = false;
    walk(sf, (n) => {
      if (!own || !(ts.isMethodDeclaration(n) || ts.isFunctionDeclaration(n)) || !n.name || !ts.isIdentifier(n.name) || n.name.text !== name) return;
      declared = true;
      walk(n, (m) => {
        if (ts.isPropertyAssignment(m) && memberName(m.name) === 'method' && isLiteralText(m.initializer)) sent.add(m.initializer.text.toUpperCase());
      });
    });
    if (declared) return sent.size === 1 ? [...sent][0] : null;
    return !ts.isIdentifier(callee) && HTTP_METHODS.includes(name.toUpperCase()) ? name.toUpperCase() : null;
  };

  /** Whether an expression is the AIM backend's address. */
  const isAimAddress = (expr: ts.Expression, depth = 0): boolean => {
    const e = addressOf(expr);
    if (isConfigBaseUrl(e) || (ts.isIdentifier(e) && e.text === 'aimUrl')) return true;
    if (ts.isPropertyAccessExpression(e) && e.expression.kind === ts.SyntaxKind.ThisKeyword) {
      for (let p: ts.Node = e.parent; p; p = p.parent) if (ts.isClassLike(p)) return aimFields.has(`${p.name?.text}.${e.name.text}`);
    }
    const init = ts.isIdentifier(e) ? declarationOf(e)?.variable?.initializer : undefined;
    return init !== undefined && depth < 8 && isAimAddress(init, depth + 1);
  };

  // --- The requests ---

  const add = (node: ts.Node, form: Form, call: ts.CallExpression | null, options: Names | null): void => {
    const names = new Names();
    names.add(form.query);
    if (options) names.add(options);
    names.made.forEach((m) => consumed.add(m));
    const unresolved = [...names.unresolved];
    let rest = form.path;
    let otherHost: string | null = null;
    let address: string | null = null;
    const host = form.base ? null : /^https?:\/\/([^/]*)/.exec(rest);
    if (host) {
      otherHost = `its URL names the host ${host[1].includes(HOLE) ? 'by an expression' : host[1]}, not the AIM backend`;
      rest = rest.slice(host[0].length);
    } else if (form.base && rest !== '' && !isAimAddress(form.base)) {
      address = textOf(form.base);
    }
    const segments = rest.split('/');
    const readable = rest.startsWith('/') && segments.some((s) => s !== '' && !s.includes(HOLE));
    const path = readable ? segments.map((s) => (s.includes(HOLE) ? ':param' : s)).join('/').replace(/(.)\/+$/, '$1') : null;
    if (path === null) {
      const shown = `${form.base ? `\${${textOf(form.base)}}` : ''}${form.path.split(HOLE).join('${...}')}`;
      unresolved.unshift(shown === '' ? 'the path is not written with the query' : `the path is ${shown}, which cannot be read`);
    }
    const method = call ? methodOf(call) : null;
    if (method === null) unresolved.unshift(call ? `the method ${textOf(call.expression)} sends cannot be read` : 'the call that sends it cannot be found');
    requests.push({ file, line: lineOf(node), method, path, names: [...names.names], unresolved, otherHost, address });
  };

  /** The members of an object literal, or of a variable that is set to one; and whether some cannot be read. */
  function membersOf(expr: ts.Expression): { members: { name: string; value: ts.Expression }[]; unread: string[] } {
    const e = unwrap(expr);
    const out: { members: { name: string; value: ts.Expression }[]; unread: string[] } = { members: [], unread: [] };
    const take = (other: ts.Expression) => {
      const { members, unread } = membersOf(other);
      out.members.push(...members);
      out.unread.push(...unread);
    };
    if (ts.isIdentifier(e)) {
      const declared = declarationOf(e);
      if (!declared?.variable || following.has(declared.at)) return out;
      following.add(declared.at);
      valuesOf(e, declared).forEach(take);
      for (const use of usesOf(e.text, declared)) {
        const p = use.parent;
        if (ts.isPropertyAccessExpression(p) && p.expression === use && isWrite(p.parent) && p.parent.left === p) out.members.push({ name: p.name.text, value: p.parent.right });
        else if (ts.isElementAccessExpression(p) && p.expression === use && isWrite(p.parent) && p.parent.left === p) {
          if (isLiteralText(p.argumentExpression)) out.members.push({ name: p.argumentExpression.text, value: p.parent.right });
          else out.unread.push(textOf(p.parent));
        } else if (ts.isCallExpression(p) && calleeName(p) === 'assign' && p.arguments[0] === use) out.unread.push(textOf(p));
      }
      following.delete(declared.at);
    } else if (ts.isConditionalExpression(e)) {
      take(e.whenTrue);
      take(e.whenFalse);
    } else if (isAnd(e)) {
      take(e.right);
    } else if (ts.isObjectLiteralExpression(e)) {
      for (const p of e.properties) {
        const name = p.name ? memberName(p.name) : null;
        if (ts.isSpreadAssignment(p)) {
          const before = out.members.length;
          take(p.expression);
          if (out.members.length === before) out.unread.push(textOf(p));
        } else if (name !== null && ts.isPropertyAssignment(p)) out.members.push({ name, value: p.initializer });
        else if (name !== null && ts.isShorthandPropertyAssignment(p)) out.members.push({ name, value: p.name });
        // A getter or a method: its value is not written.
        else if (name !== null && ts.isIdentifier(p.name!)) out.members.push({ name, value: p.name });
      }
    }
    return out;
  }

  /** The names in the query members of a call's options, or null where it is handed none. */
  const optionNames = (call: ts.CallExpression): Names | null => {
    const members = call.arguments.flatMap((a) => membersOf(a).members).filter((m) => QUERY_OPTIONS.has(m.name));
    if (members.length === 0) return null;
    const names = new Names();
    members.forEach((m) => paramNames(m.value, names));
    return names;
  };

  const isUrl = (form: Form) => !/\s/.test(form.path) && (form.path === '' ? form.base !== null || form.asked : form.path.startsWith('/') || (!form.base && /^https?:\/\//.test(form.path)));
  const sends = (call: ts.CallExpression) => ['fetch', 'request', 'send'].includes(calleeName(call)) || methodOf(call) !== null;

  /** Whether a call is fetch, or one of the file's own functions or methods that sends a request. */
  const isClient = (call: ts.CallExpression): boolean => {
    const callee = unwrap(call.expression);
    const name = calleeName(call);
    if (name === 'fetch') return true;
    if (!ts.isIdentifier(callee) && !(ts.isPropertyAccessExpression(callee) && callee.expression.kind === ts.SyntaxKind.ThisKeyword)) return false;
    let declared = false;
    walk(sf, (n) => {
      declared = declared || ((ts.isMethodDeclaration(n) || ts.isFunctionDeclaration(n)) && n.name !== undefined && ts.isIdentifier(n.name) && n.name.text === name);
    });
    return declared && methodOf(call) !== null;
  };

  const sinks = new Map<ts.Node, Sink>();
  walk(sf, (node) => {
    if (isLiteralText(node) || ts.isTemplateExpression(node)) sinksOf(node).forEach((s) => sinks.set(s.expr, s));
  });

  /** Calls whose query options a request accounts for. */
  const answered = new Set<ts.CallExpression>();
  for (const { expr, call, member } of sinks.values()) {
    if (yielded.has(expr)) continue;
    const forms = formsOf(evaluate(expr));
    const options = call && (member === null || URL_OPTIONS.has(member)) ? optionNames(call) : null;
    const silent = isSilent({ expr, call, member });
    const withPath = call !== null && member === null && call.arguments.some((a) => a !== expr && formsOf(evaluate(a)).some((f) => f.path.startsWith('/')));
    for (const form of forms) {
      const asked = form.asked && (form.query.names.size > 0 || form.query.unresolved.size > 0);
      const url = isUrl(form);
      const node = expr.parent && ts.isShorthandPropertyAssignment(expr.parent) && call ? call : expr;
      const count = (why?: string) => {
        if (why) form.query.unresolved.add(why);
        if (silent) {
          form.query.made.forEach((m) => unsent.add(m));
          leftOut.push({ file, line: lineOf(node), why: 'a URL that is logged, encoded or thrown, not sent' });
        } else add(node, form, call, options);
      };
      // Words with a ? in them, such as 'Did it work? yes=1', and a regular expression's source, such as '(?:a|b)': a
      // blank in the path or where a name would stand, or a ? that opens a group, in a text that does not start as a
      // path and is not handed to a call that sends it. A name that cannot be read otherwise ($top, a:b) is counted
      // with its request, as unresolved.
      // Handed, as it stands, to fetch, to the file's own client or to new URL(...): a URL even where it does not start
      // as a path. A call known as a sender by its name alone (get, delete) may be a Map's, and its key is no URL.
      const handed = call !== null ? member === null && isClient(call) : isUrlObject(expr.parent) && expr.parent.arguments?.[0] === expr;
      const words = (form.blank || form.group || /\s/.test(form.path)) && !/^(?:\/|https?:\/\/)/.test(form.path) && !(call !== null && sends(call));
      if (options && url && (form.path !== '' || form.base)) {
        answered.add(call!);
        count();
      } else if (asked && url && !words) count();
      // A URL that does not start as a path, whether or not a call that sends it is found (new URL('api/v1/x?a=1',
      // base)): its query is read, its path cannot be, and it is counted.
      else if (asked && !words) count();
      else if (form.asked) continue;
      else if (new RegExp(`^[^\\s<>]*&${WRITTEN}=`).test(form.path)) {
        if (member === 'body') leftOut.push({ file, line: lineOf(node), why: 'a form written as the request body, not a query string' });
        else count(`${JSON.stringify(form.path.split(HOLE).join('${...}'))} writes parameters, and the URL it is added to cannot be found`);
      } else if (withPath && new RegExp(`^${WRITTEN}=`).test(form.path)) {
        count(`${JSON.stringify(form.path.split(HOLE).join('${...}'))} is handed beside the path, and may be its query`);
      } else if (form.tail && !words && (url ? /\/[\w.-]/.test(form.path) : handed && /[\w.-]/.test(form.path))) {
        // A path that ends with an expression that cannot be read, wherever it stands: handed to a call that sends it
        // or to another call, inside new URL(...), returned by a helper, kept in a field.
        count(`the path ends with ${textOf(form.tail)}, which may hold a query`);
      } else if (url && form.query.made.size > 0) count();
    }
  }

  walk(sf, (node) => {
    // A request handed its query in its options, whose URL no text above gives.
    if (ts.isCallExpression(node) && !answered.has(node) && !NOT_SENDERS.has(calleeName(node)) && sends(node)) {
      const options = optionNames(node);
      const members = node.arguments.flatMap((a) => membersOf(a).members);
      const at = members.find((m) => URL_OPTIONS.has(m.name))?.value ?? node.arguments.find((a) => membersOf(a).members.length === 0 && !(isLiteralText(a) && HTTP_METHODS.includes(a.text.toUpperCase())));
      const forms = at ? formsOf(evaluate(at)) : formsOf([]);
      if (options) forms.forEach((form) => add(node, form, node, options));
      else if (calleeName(node) !== 'fetch' && methodOf(node) === 'GET' && forms.some((f) => f.path.startsWith('/'))) {
        // A GET has no body: what is handed to it beside the path may hold a query.
        const isOpaque = (a: ts.Expression) => {
          const e = unwrap(a);
          return a !== at && !isNothing(e) && !hasText(evaluate(e)) && !ts.isObjectLiteralExpression(e) && membersOf(e).members.length === 0;
        };
        const unread = node.arguments.flatMap((a) => (isOpaque(a) ? [textOf(a)] : membersOf(a).unread));
        for (const form of unread.length > 0 ? forms : []) {
          form.query.unresolved.add(`it is handed ${unread.join(', ')}, which may hold a query`);
          add(node, form, node, null);
        }
      }
    }
    // A query joined to a path in a list that is not written.
    if (ts.isCallExpression(node) && calleeName(node) === 'join' && node.arguments[0] && isLiteralText(node.arguments[0]) && node.arguments[0].text === '?' && !joinedText(node)) {
      requests.push({ file, line: lineOf(node), method: null, path: null, names: [], unresolved: [`${textOf(node)} joins a query to a path, and its list cannot be read`], otherHost: null, address: null });
    }
    // A query set on a URL object.
    const target = ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression) && ['set', 'append'].includes(node.expression.name.text) ? node.expression.expression : null;
    const search = isWrite(node) && ts.isPropertyAccessExpression(node.left) && node.left.name.text === 'search' ? node.left : null;
    if ((target && ts.isPropertyAccessExpression(target) && target.name.text === 'searchParams') || search) {
      const key = ts.isCallExpression(node) ? node.arguments[0] : undefined;
      requests.push({
        file, line: lineOf(node), method: null, path: null, names: key && isLiteralText(key) ? [key.text] : [],
        unresolved: [`${textOf(search ?? (node as ts.CallExpression).expression)} sets a query on a URL object, whose path is not followed`],
        otherHost: null, address: null,
      });
    }
  });

  // A URLSearchParams no request above accounts for.
  walk(sf, (node) => {
    if (!isSearchParams(node) || consumed.has(node)) return;
    const isBody = (n: ts.Node) => {
      const holder = n.parent;
      return (ts.isPropertyAssignment(holder) || ts.isShorthandPropertyAssignment(holder)) && memberName(holder.name) === 'body';
    };
    const holder = node.parent;
    const declared = ts.isVariableDeclaration(holder) && ts.isIdentifier(holder.name) ? declarationOf(holder.name) : null;
    const uses = declared ? usesOf((holder as ts.VariableDeclaration & { name: ts.Identifier }).name.text, declared) : [];
    const handed = uses.filter((u) => !(ts.isPropertyAccessExpression(u.parent) && ['set', 'append'].includes(u.parent.name.text)));
    if (isBody(node) || (handed.length > 0 && handed.every((u) => isBody(wholeText(u) ?? u)))) {
      leftOut.push({ file, line: lineOf(node), why: 'a URLSearchParams sent as the request body (a form), not as a query string' });
      return;
    }
    // One read in a URL that is left out goes with it only where every use of it is known not to send it.
    if (unsent.has(node) && handed.every((u) => isBody(wholeText(u) ?? u) || sinksOf(u).every(isSilent))) return;
    const names = new Names();
    paramNames(node, names);
    requests.push({
      file, line: lineOf(node), method: null, path: null, names: [...names.names],
      unresolved: ['a URLSearchParams whose way into a URL cannot be followed', ...names.unresolved],
      otherHost: null, address: null,
    });
  });

  return { requests, leftOut };
}

/** The requests of a set of source files, by path. */
function readSdk(sources: ReadonlyMap<string, string>): { requests: SdkRequest[]; leftOut: LeftOut[] } {
  const files = [...sources].map(([file, source]) => parse(file, source));
  const aimFields = aimAddressFields(files);
  const read = files.map((sf) => sdkRequests(sf, aimFields));
  return { requests: read.flatMap((r) => r.requests), leftOut: read.flatMap((r) => r.leftOut) };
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
): Registration[] {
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

  const routes: Registration[] = [];
  const callRe = new RegExp(`([\\w.]+)\\.(${REGISTER_METHODS.join('|')})\\(`, 'g');
  for (const f of funcs) {
    const env = environment(f);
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
        for (const method of methods) routes.push({ method, path: prefix + path, handler: args[args.length - 1], func: f });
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
      for (const prefix of prefixes) routes.push({ method: e[1].toUpperCase(), path: prefix + base + path, handler, func: tableFunc });
    }
  }
  return routes;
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
    this.routes = main ? registeredRoutes(main.texts, [...main.funcs.values()]) : [];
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
    for (const call of calls(f.body)) {
      if (!call.args.some((a) => ctxs.has(a)) || call.name.startsWith('fiber.')) continue;
      const next = this.callee(pkg, f, call.name);
      if (!next) {
        out.unknown.push(`${f.name} hands its context to ${call.name}, which cannot be followed`);
        continue;
      }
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
  /** Requests whose method, path, names, route and handler were all read. */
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
    if (request.address) {
      const registered = path !== null && (method ? route !== null : HTTP_METHODS.some((m) => backend.match(m, path)));
      if (path && !registered && /(?:url|uri|host|address|endpoint|origin|server|base)$/i.test(request.address)) {
        out.leftOut.push({ file, line, why: `its URL starts with ${request.address}, which is not the AIM client's config.baseUrl, and the backend does not register ${path}` });
        continue;
      }
      request.unresolved.push(`its URL starts with ${request.address}, which the source does not show to be the AIM backend's address`);
    }
    // Another server's endpoint: neither under /api/ nor registered by the backend.
    else if (method && path && !route && !path.startsWith('/api/')) {
      out.leftOut.push({ file, line, why: `its path ${path} is neither under /api/ nor one the backend registers` });
      continue;
    }
    out.requests++;
    const where = `${file} ${method ?? '(method?)'} ${path ?? '(path?)'}`;
    const unresolved = (why: string) => out.unresolved.push({ id: `${where}: ${why}`, text: `${file}:${line} ${method ?? '(method?)'} ${path ?? '(path?)'}: ${why}` });
    request.unresolved.forEach(unresolved);
    if (!method || !path || request.address) continue;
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
    if (request.unresolved.length === 0) out.resolved++;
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
    const read = readSdk(new Map([['sdk/made-up.ts', client(body)]]));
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

  it('reads the names of templates nested anywhere in the URL', () => {
    expect(unread("  a(q: string, c?: string) { return this.get(`/api/v1/others?q=${q}${c ? `&cursor=${c}` : ''}`); }")).toEqual(['cursor']);
    expect(unread("  a(q: string, c?: string, d?: string) { return this.get(`/api/v1/others?q=${q}${c ? `&cursor=${c}${d ? `&deep=${d}` : '&flat=1'}` : ''}&last=1`); }")).toEqual(['cursor', 'deep', 'flat', 'last']);
    expect(unread("  a(q?: string) { return this.get(`/api/v1/others${q ? `?word=${q}` : ''}`); }")).toEqual(['word']);
    expect(unread("  a(q: string, c?: string) { const more = c ? `&cursor=${c}` : ''; return this.get(`/api/v1/others?q=${q}${more}`); }")).toEqual(['cursor']);
    expect(unread('  a(q: string, c?: string) { return this.get(`/api/v1/others?q=${q || `x&cursor=${c}`}`); }')).toEqual(['cursor']);
    expect(unread("  a(q: string, c?: string) { return this.get('/api/v1/others?q=' + q + (c && '&cursor=' + c)); }")).toEqual(['cursor']);
    expect(unread("  a(q: string) { return this.get(['/api/v1/others', `page=${q}`].join('?')); }")).toEqual(['page']);
    expect(unread("  a(q: string) { const parts = ['q=1']; if (q) parts.push(`page=${q}`); return this.get(`/api/v1/others?${parts.join('&')}`); }")).toEqual(['page']);
    // An expression that may add parameters and is not written is unresolved.
    expect(run('  a(q: string, more: string) { return this.get(`/api/v1/others?q=${q}${more}`); }').unresolved.map((u) => u.id)).toEqual([
      "sdk/made-up.ts GET /api/v1/others: more, in a parameter's value, may add parameters",
    ]);
    expect(run('  a(q: string, t: string[]) { return this.get(`/api/v1/others?q=${join(q, t.map((x) => `a&tag=${x}`))}`); }').unresolved.map((u) => u.id).join()).toContain('may add parameters');
  });

  it('reads what a later += or assignment adds to a path', () => {
    const later = (first: string, then: string) => `  a(q: string, c?: string) {\n    let path = ${first};\n    if (c) ${then};\n    return this.get(path);\n  }`;
    expect(unread(later('`/api/v1/others?q=${q}`', 'path += `&cursor=${c}`'))).toEqual(['cursor']);
    expect(unread(later('`/api/v1/others?q=${q}`', "path += '&cursor=' + c + '&page=1'"))).toEqual(['cursor', 'page']);
    expect(unread(later('`/api/v1/others?q=${q}`', 'path = `${path}&cursor=${c}`'))).toEqual(['cursor']);
    expect(unread(later('`/api/v1/others?q=${q}`', "path = path + '&cursor=' + c"))).toEqual(['cursor']);
    expect(unread(later("'/api/v1/others'", "path += '?cursor=' + c"))).toEqual(['cursor']);
    expect(run(later('`/api/v1/others?q=${q}`', 'path += `&cursor=${c}`'))).toMatchObject({ requests: 1, resolved: 1, parameters: 2, unresolved: [] });
    // Where the text it is added to is not written, or what is added is not.
    expect(run(later('`/api/v1/others?q=${q}`', 'path += c')).unresolved.map((u) => u.id).join()).toContain('c, in a parameter\'s value, may add parameters');
    expect(run("  a(path: string) { path += '&cursor=1'; return this.get(path); }")).toMatchObject({ requests: 1, resolved: 0, leftOut: [] });
    expect(run("  a(path: string) { path += '&cursor=1'; return this.get(path); }").unresolved.map((u) => u.id).join()).toContain('"&cursor=1" writes parameters, and the URL it is added to cannot be found');
    expect(run("  a(url: URL) { url.href += '&cursor=1'; return url; }").unresolved.length).toBeGreaterThan(0);
  });

  it('reads the query members of the options, written in full or in short', () => {
    expect(unread("  a(q: string) { const params = { q, page: 2 }; return this.http.get('/api/v1/others', { params }); }")).toEqual(['page']);
    expect(unread("  a(q: string) { const query = { q, page: 2 }; return this.host.request('GET', '/api/v1/others', { query }); }")).toEqual(['page']);
    expect(unread("  a(q: string) { const params = new URLSearchParams({ q }); params.set('page', '2'); return this.http.get('/api/v1/others', { params }); }")).toEqual(['page']);
    expect(unread("  a(q: string) { const params: Record<string, string> = { q }; params.page = '2'; params['size'] = '3'; return this.http.get('/api/v1/others', { params }); }")).toEqual(['page', 'size']);
    expect(unread("  a(q: string) { const params = { q, page: 2 }; const options = { params }; return this.http.get('/api/v1/others?colour=red', options); }")).toEqual(['colour', 'page']);
    expect(unread("  a(q: string) { const options: Options = {}; options['params'] = { q, page: 2 }; return this.http.get('/api/v1/others', options); }")).toEqual(['page']);
    for (const member of ['params', 'query']) {
      const found = run(`  a(${member}: Record<string, string>) { return this.http.get('/api/v1/others', { ${member} }); }`);
      expect([found.requests, found.unresolved.map((u) => u.id)]).toEqual([1, [`sdk/made-up.ts GET /api/v1/others: the query is ${member}, whose names cannot be read`]]);
    }
    expect(run('  a(path: string, q: string) { const params = { q }; return this.http.get(path, { params }); }').unresolved.map((u) => u.id).join()).toContain('the path is ${path}, which cannot be read');
  });

  it("counts a class's own base address as the AIM backend's where the client hands it its config.baseUrl", () => {
    const manager = (field: string, made: string) => {
      const read = readSdk(
        new Map([
          ['sdk/oauth.ts', `export class OAuthTokenManager {\n  private readonly baseUrl: string;\n  constructor(baseUrl: string, registry: string) {\n    this.baseUrl = baseUrl.replace(/\\/$/, '');\n    this.registry = registry;\n  }\n  acquire() {\n    const tokenEndpoint = \`\${this.${field}}/api/v1/others?q=1&page=2\`;\n    return fetch(tokenEndpoint, { method: 'GET' });\n  }\n}`],
          ['sdk/client.ts', `export class Client {\n  token() { return ${made}; }\n}`],
        ]),
      );
      return check(read.requests, read.leftOut, server);
    };
    const found = manager('baseUrl', "new OAuthTokenManager(this.config.baseUrl, 'https://registry.example.com')");
    expect([found.requests, found.resolved, found.leftOut, found.unresolved, found.gaps.map((g) => g.id)]).toEqual([1, 1, [], [], ['sdk/oauth.ts GET /api/v1/others ?page']]);
    // Another field, or a class made with another address, is not shown to be the backend.
    for (const other of [manager('registry', "new OAuthTokenManager(this.config.baseUrl, 'x')"), manager('baseUrl', "new OAuthTokenManager(this.other, 'x')")]) {
      expect([other.requests, other.resolved, other.unresolved.length, other.leftOut]).toEqual([1, 0, 1, []]);
    }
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
    expect(unresolved('  a(query: string) { return this.get(`/api/v1/others?${query}`); }')).toContain('the query is query, whose names cannot be read');
    expect(unresolved('  a(name: string) { return this.get(`/api/v1/others?${name}=1`); }')).toContain('the query is name, whose names cannot be read');
    expect(unresolved('  a(o: object) { return this.get(`/api/v1/others?${new URLSearchParams({ ...o })}`); }')).toContain('the query is o, whose names cannot be read');
    expect(unresolved('  a(path: string) { return this.get(`${path}?q=1`); }')).toContain('(path?): the path is ${path}, which cannot be read');
    expect(unresolved('  a(m: string) { return this.host.call(m, `/api/v1/others?q=1`); }')).toContain('(method?) /api/v1/others: the method this.host.call sends cannot be read');
    expect(unresolved("  a(u: URL) { u.searchParams.set('q', '1'); return u; }")).toContain('sets a query on a URL object');
    expect(unresolved("  a(q: string) { const p = new URLSearchParams({ q }); return this.build(p); }")).toContain('a URLSearchParams whose way into a URL cannot be followed');
    expect(unresolved('  a(more: string) { return this.get(`/api/v1/others${more}`); }')).toContain('the path ends with more, which may hold a query');
    expect(unresolved('  a(o: Options) { return this.http.get(`/api/v1/others`, { ...o }); }')).toContain('it is handed ...o, which may hold a query');
    expect(unresolved("  a(options: Options) { return this.http.get('/api/v1/others', options); }")).toContain('it is handed options, which may hold a query');
    expect(unresolved("  a(parts: string[]) { return this.get(parts.join('?')); }")).toContain("parts.join('?') joins a query to a path");
    expect(unresolved("  a(u: URL) { u.search = this.text; return u; }")).toContain('u.search sets a query on a URL object');
    expect(unresolved('  a(id: string) { return `/api/v1/others?q=${id}`; }')).toContain('the call that sends it cannot be found');
    expect(unresolved('  a(root: string) { return fetch(`${root}/others?q=1`); }')).toContain('its URL starts with root, which the source does not show');
    expect(unresolved('  a(agentUrl: string) { return fetch(`${agentUrl}/api/v1/others?q=1`); }')).toContain('its URL starts with agentUrl, which the source does not show');
    // A URL written without a leading slash, handed to no call that sends it.
    const bare = [
      "  a() { return fetch(new URL('api/v1/others?limit=5', this.config.baseUrl)); }",
      "  a() { return fetch(new URL('api/v1/others?flag', this.config.baseUrl)); }",
      "  a() { const url = new URL('api/v1/others?limit=5&$top=1', this.config.baseUrl); return fetch(url); }",
      "  a(q: string) { return fetch(new URL(`api/v1/others?limit=${q}`, this.config.baseUrl)); }",
    ];
    for (const body of bare) expect([body, unresolved(body)]).toEqual([body, expect.stringContaining('(path?): the path is api/v1/others, which cannot be read')]);
    expect(unresolved('  a(a: string, b: string) { return fetch(new URL(`${a}${b}?limit=5`)); }')).toContain('the path is ${a}${...}, which cannot be read');
    // A blank in the path, where the text starts as a path or is handed to a call that sends it.
    expect(unresolved("  a() { return this.get('/api/v1/my others?limit=5'); }")).toContain('GET /api/v1/my others: the method and path match no route');
    expect(unresolved("  a() { return new URL('/api/v1/my others?limit=5', this.config.baseUrl); }")).toContain('the call that sends it cannot be found');
    expect(unresolved("  a() { return fetch('api/v1/my others?limit=5'); }")).toContain('the path is api/v1/my others, which cannot be read');
  });

  it('leaves a URL out as not sent only where every use of it is known not to send it', () => {
    const LOGGED = { why: 'a URL that is logged, encoded or thrown, not sent' };
    const LOST = 'sdk/made-up.ts (method?) /api/v1/others: the call that sends it cannot be found';
    const use = (...then: string[]) => run(`  a(q: string) {\n    let url = \`/api/v1/others?q=\${q}&page=2\`;\n${then.map((t) => `    ${t};\n`).join('')}  }`);
    // Only logged, encoded or thrown.
    expect(use('console.log(url)')).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED] });
    expect(use('if (url.length > 9) console.log(url)', 'throw new Error(url)')).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED, LOGGED] });
    expect(use('const to = encodeURIComponent(url)', 'console.log(to)')).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED] });
    // Logged, and used as well where the call that sends it cannot be read: counted, whichever comes first.
    const others = [
      'return fetch(new URL(url, this.config.baseUrl))',
      'return url',
      'this.url = url',
      'return fetch(url.trim())',
      'return { url }',
      'const later = url; return later',
      'return [url]',
    ];
    for (const other of others) {
      const orders = other.startsWith('return') ? [['console.log(url)', other]] : [['console.log(url)', other], [other, 'console.log(url)']];
      for (const then of orders) {
        const found = use(...then);
        expect([then, found.requests, found.resolved, found.unresolved.map((u) => u.id), found.leftOut]).toEqual([then, 1, 0, [LOST], []]);
      }
    }
    expect(use('this.url = url', 'console.log(url)', 'throw new Error(url)')).toMatchObject({ requests: 1, resolved: 0, unresolved: [{ id: LOST }], leftOut: [] });
    // Logged, and handed to a call that sends it: read as that request, and compared.
    const sent = use('console.log(url)', 'return this.get(url)');
    expect([sent.requests, sent.resolved, sent.gaps.map((g) => g.id), sent.unresolved, sent.leftOut]).toEqual([1, 1, ['sdk/made-up.ts GET /api/v1/others ?page'], [], []]);
    // Sent, and used as well where the call that sends it cannot be read: both are counted.
    expect(use('this.url = url', 'return this.get(url)')).toMatchObject({ requests: 2, resolved: 1, unresolved: [{ id: LOST }], leftOut: [] });
    // Logged inside another text, and returned.
    for (const logged of ['console.log(`${url}`)', "console.log(q ? url : '')", 'console.log(`GET ${url}`)']) {
      expect([logged, use(logged, 'return url')]).toEqual([logged, expect.objectContaining({ requests: 1, resolved: 0, unresolved: [expect.objectContaining({ id: LOST })], leftOut: [] })]);
    }
    // A test of the URL sends nothing, and a text written back to its own variable is read with that variable.
    expect(use('if (!url) return', "if (url === '' || typeof url !== 'string') return", 'console.log(url)')).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED] });
    expect(use('if (!url) return', "url = url + '&size=1'", 'console.log(url)', 'return this.get(url)')).toMatchObject({ requests: 1, resolved: 1, unresolved: [], leftOut: [] });
    expect(use("url = url + '&size=1'")).toMatchObject({ requests: 1, resolved: 0, unresolved: [{ id: LOST }], leftOut: [] });
    expect(use("url = url + '&size=1'", 'console.log(url)', 'return fetch(new URL(url, this.config.baseUrl))')).toMatchObject({ requests: 1, resolved: 0, unresolved: [{ id: LOST }], leftOut: [] });
    // A URLSearchParams in a logged URL, alone and handed on as well.
    const params = (then: string) => run(`  a(q: string) { const p = new URLSearchParams({ q }); console.log(\`/api/v1/others?\${p}\`); ${then} }`);
    expect(params('')).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED] });
    expect(params("if (q) p.set('page', '2');")).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED] });
    for (const then of ['return this.build(p);', 'return p;', 'this.params = p;']) {
      const found = params(then);
      expect([then, found.requests, found.resolved, found.unresolved.map((u) => u.id).join()]).toEqual([then, 1, 0, expect.stringContaining('a URLSearchParams whose way into a URL cannot be followed')]);
    }
    expect(run("  a(q: string) { console.log(`/api/v1/others?${new URLSearchParams({ q })}`); }")).toMatchObject({ requests: 0, unresolved: [], leftOut: [LOGGED] });
  });

  describe('a path that ends with an expression it cannot read is counted wherever it stands, and never dropped', () => {
    const LOST = 'the call that sends it cannot be found';
    const TAIL = 'the path ends with query, which may hold a query';
    const NO_PATH = 'the path is api/v1/others${...}, which cannot be read';
    /** Requests, requests resolved, gaps, what is left out, and what is unresolved (without the file). */
    const counted = (body: string) => {
      const found = run(body);
      return [found.requests, found.resolved, found.gaps, found.leftOut.map((l) => l.why), found.unresolved.map((u) => u.id.replace('sdk/made-up.ts ', ''))];
    };
    const once = (where: string, ...why: string[]) => [1, 0, [], [], why.map((w) => `${where}: ${w}`)];

    // The URL object is not followed to the call it is handed to, so the call is not found.
    it('inside new URL(...) handed to a call that sends it', () => {
      const inUrl = [
        '  a(query: string) { return fetch(new URL(`/api/v1/others${query}`, this.config.baseUrl)); }',
        '  a(query: string) { const url = new URL(`/api/v1/others${query}`, this.config.baseUrl); return fetch(url); }',
        '  a(query: string) { const path = `/api/v1/others${query}`; return fetch(new URL(path, this.config.baseUrl)); }',
        '  a(query: string) { return fetch(new URL(`${this.config.baseUrl}/api/v1/others${query}`)); }',
        "  a(query: string) { return this.host.request('GET', new URL('/api/v1/others' + query, this.config.baseUrl)); }",
      ];
      for (const body of inUrl) expect([body, ...counted(body)]).toEqual([body, ...once('(method?) /api/v1/:param', LOST, TAIL)]);
      // The same where the text does not start with a slash.
      expect(counted('  a(query: string) { return fetch(new URL(`api/v1/others${query}`, this.config.baseUrl)); }')).toEqual(once('(method?) (path?)', LOST, NO_PATH, TAIL));
    });

    // The helper is not followed to the call its result is handed to, so the call is not found.
    it('returned by a helper whose result is handed to a call that sends it', () => {
      const helper = (returns: string) => `  private listPath(query: string) { ${returns} }\n  list(q: string) { return this.get(this.listPath(q)); }`;
      expect(counted(helper('return `${BASE}/tasks${query}`;'))).toEqual(once('(method?) /api/v1/things/:param', LOST, TAIL));
      expect(counted(helper('const path = `${BASE}/tasks${query}`; return path;'))).toEqual(once('(method?) /api/v1/things/:param', LOST, TAIL));
      expect(counted(helper("return BASE + '/tasks' + query;"))).toEqual(once('(method?) /api/v1/things/:param', LOST, TAIL));
      expect(counted('  list(q: string) { const listPath = (query: string) => `${BASE}/tasks${query}`; return this.get(listPath(q)); }')).toEqual(once('(method?) /api/v1/things/:param', LOST, TAIL));
      // A helper whose path starts with an address that cannot be read.
      const behind = counted(helper('return `${this.prefix}/tasks${query}`;'));
      expect(behind.slice(0, 4)).toEqual([1, 0, [], []]);
      expect(behind[4]).toEqual(expect.arrayContaining([`(method?) (path?): ${LOST}`, `(method?) (path?): ${TAIL}`]));
    });

    it('handed to a call that is not known to send it, kept in a field, written as a member, or written without a leading slash', () => {
      expect(counted('  a(query: string) { return this.build(`/api/v1/others${query}`); }')).toEqual(once('(method?) /api/v1/:param', 'the method this.build sends cannot be read', TAIL));
      expect(counted('  a(query: string) { this.path = `/api/v1/others${query}`; }')).toEqual(once('(method?) /api/v1/:param', LOST, TAIL));
      expect(counted('  a(query: string) { return { url: `/api/v1/others${query}` }; }')).toEqual(once('(method?) /api/v1/:param', LOST, TAIL));
      // Without a leading slash, where it is handed to fetch or to the file's own client.
      expect(counted('  a(query: string) { return fetch(`api/v1/others${query}`); }')).toEqual(once('GET (path?)', NO_PATH, TAIL));
      expect(counted('  a(query: string) { return this.get(`api/v1/others${query}`); }')).toEqual(once('GET (path?)', NO_PATH, TAIL));
    });

    it('is read where the expression is written, left out where it is only logged or thrown, and no request where it is no path', () => {
      // Where the expression can be read, the request is counted with the names read; the call is still not found.
      const read = "const query = c ? `?cursor=${c}` : '';";
      expect(counted(`  a(c?: string) { ${read} return fetch(new URL(\`/api/v1/others\${query}\`, this.config.baseUrl)); }`)).toEqual(once('(method?) /api/v1/others', LOST));
      expect(counted(`  private listPath(c?: string) { ${read} return \`/api/v1/others\${query}\`; }\n  list(q: string) { return this.get(this.listPath(q)); }`)).toEqual(once('(method?) /api/v1/others', LOST));
      const sent = run(`  a(c?: string) { ${read} return this.get(\`/api/v1/others\${query}\`); }`);
      expect([sent.requests, sent.resolved, sent.gaps.map((g) => g.id), sent.unresolved]).toEqual([1, 1, ['sdk/made-up.ts GET /api/v1/others ?cursor'], []]);

      // Only logged or thrown, it is left out with the reason.
      for (const silent of ['console.log(`/api/v1/others${query}`)', 'throw new Error(`/api/v1/others${query}`)']) {
        expect([silent, ...counted(`  a(query: string) { ${silent}; }`)]).toEqual([silent, 0, 0, [], ['a URL that is logged, encoded or thrown, not sent'], []]);
      }
      // No request: an expression that is a whole segment or is encoded, the key of a Map, and words.
      const none = [
        '  a(id: string) { return fetch(new URL(`/api/v1/others/${id}`, this.config.baseUrl)); }',
        '  a(id: string) { return fetch(new URL(`/api/v1/others/x${encodeURIComponent(id)}`, this.config.baseUrl)); }',
        '  a(id: string) { this.cache.delete(`tamper:${id}:x${id}`); return this.cache.get(`thing-${id}`); }',
        '  a(id: string) { return `Hello ${id}, see /docs${id}`; }',
      ];
      for (const body of none) expect([body, ...counted(body)]).toEqual([body, 0, 0, [], [], []]);
    });
  });

  it('counts a request with a name it cannot read as unresolved, and still compares the names it can read', () => {
    const others = (method: string, name: string) => `sdk/made-up.ts ${method} /api/v1/others: ${JSON.stringify(name)} is not a parameter's name`;
    const cases: [string, string, string][] = [
      ["  a() { return this.get('/api/v1/others?$top=5&q=1&page=2'); }", '$top', 'GET'],
      ['  a(x: string) { return this.get(`/api/v1/others?q=${x}&a:b=${x}&page=2`); }', 'a:b', 'GET'],
      ['  a() { return this.get(`/api/v1/others?%zz=5&q=1&page=2`); }', '%zz', 'GET'],
      ['  a(n: number) { const query = `$top=${n}&page=1`; return this.get(`/api/v1/others?${query}`); }', '$top', 'GET'],
      ["  a(q: string) { let path = `/api/v1/others?page=${q}`; if (q) path += '&$top=5'; return this.get(path); }", '$top', 'GET'],
      ['  a() { return fetch(`${this.config.baseUrl}/api/v1/others?$top=5&page=2`); }', '$top', 'GET'],
      ["  a() { return this.host.request('GET', '/api/v1/others?my name=1&page=2'); }", 'my name', 'GET'],
    ];
    for (const [body, name, method] of cases) {
      const found = run(body);
      expect([body, found.requests, found.resolved, unread(body), found.unresolved.map((u) => u.id), found.leftOut]).toEqual([body, 1, 0, ['page'], [others(method, name)], []]);
    }
    // Where no call sends it, it is counted all the same.
    expect(run('  a(id: string) { return `/api/v1/others?$top=${id}`; }')).toMatchObject({
      requests: 1,
      resolved: 0,
      unresolved: [{ id: 'sdk/made-up.ts (method?) /api/v1/others: the call that sends it cannot be found' }, { id: others('(method?)', '$top') }],
    });
    // The same where the name is written in a text added to a path that is not written, in a text handed beside the
    // path, or inside an expression that is a parameter's value.
    const added = run("  a(path: string) { path += '&$top=5'; return this.get(path); }");
    expect(added).toMatchObject({ requests: 1, resolved: 0, leftOut: [] });
    expect(added.unresolved.map((u) => u.id).join()).toContain('"&$top=5" writes parameters, and the URL it is added to cannot be found');
    const beside = run("  a() { return this.http.get('/api/v1/others', 'a:b=1'); }");
    expect(beside).toMatchObject({ requests: 1, resolved: 0, leftOut: [] });
    expect(beside.unresolved.map((u) => u.id).join()).toContain('"a:b=1" is handed beside the path, and may be its query');
    const inside = run('  a(q: string, t: string[]) { return this.get(`/api/v1/others?q=${join(q, t.map((x) => `a&$tag=${x}`))}`); }');
    expect(inside).toMatchObject({ resolved: 0, leftOut: [] });
    expect(inside.unresolved.map((u) => u.id)).toContain("sdk/made-up.ts GET /api/v1/others: join(q, t.map((x) => `a&$tag=${x}`)), in a parameter's value, may add parameters");
    // Words with a ? in them are no request, nor is a regular expression's source; a URL that is only logged is left
    // out with the reason.
    expect(run('  a(q: string) { return this.rl.question(`${q}? (y/n)`); }\n  b() { return `Is it $top? a:b`; }')).toMatchObject({ requests: 0, unresolved: [], leftOut: [] });
    expect(run("  a() { return 'Did it work?yes=1'; }\n  b(q: string) { return new Error(`No such thing?${q}`); }")).toMatchObject({ requests: 0, unresolved: [], leftOut: [] });
    for (const source of ['`^${stop}:\\\\s*((?:-.+\\\\n?)*)`', '`(?:(?!${stop}).)*?`', "'x(?=a|b)'", "'x(?!a|b)'", "'x(?<n>a|b)'", "'(?:mcp|tool)' + stop"]) {
      expect([source, run(`  a(stop: string) { return new RegExp(${source}); }\n  b(stop: string) { return ${source}; }`)]).toEqual([source, expect.objectContaining({ requests: 0, unresolved: [], leftOut: [] })]);
    }
    expect(run("  a() { console.log('api/v1/others?limit=1'); }")).toMatchObject({ requests: 0, unresolved: [], leftOut: [{ why: 'a URL that is logged, encoded or thrown, not sent' }] });
    expect(run("  a() { console.log('/api/v1/others?$top=1'); }")).toMatchObject({ requests: 0, unresolved: [], leftOut: [{ why: 'a URL that is logged, encoded or thrown, not sent' }] });
  });
});

describe("the query parameters the TypeScript SDK's requests send are ones the backend's handlers read", () => {
  const files = shippedFiles();
  const read = readSdk(new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const goFiles = trackedFiles('apps/backend/cmd/server', 'apps/backend/internal').filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'));
  const backend = new Backend(new Map(goFiles.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')])));
  const found = check(read.requests, read.leftOut, backend);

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
