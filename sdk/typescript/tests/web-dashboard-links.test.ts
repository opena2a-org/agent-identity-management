import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';
import ts from 'typescript';

/**
 * Every in-app link in the web app's source points to a page the web app has.
 *
 * tests/web-app-internal-links.test.ts reads the same source as text and holds
 * the addresses written straight into an href or a router call. This test reads
 * it with the TypeScript parser, so it also follows an address held in a
 * constant or chosen by a condition, reads the link tables whose property is
 * not called href, honours the redirects and rewrites, names the line, and
 * says which targets it could not read. Nothing is built, run or requested.
 *
 * WHAT EXISTS
 *   - A page: a page.(tsx|ts|jsx|js) under apps/web/app. A route group "(name)"
 *     and a slot "@name" drop out of the path, "[id]" matches any one segment,
 *     "[...rest]" one or more, "[[...rest]]" none or more. A "_private" folder
 *     holds no page. A route handler (route.ts) is not a page.
 *   - A redirect or rewrite that next.config.ts, or a file it imports, writes as
 *     an object with a `source` and a `destination`, when the destination is a
 *     page or leaves the web app. A source that holds a regular expression is
 *     not matched; it is printed with the unread targets.
 *   - A file under apps/web/public.
 *
 * WHAT IS A TARGET, in the tracked source under apps/web, tests aside
 *   - the `href` attribute of any element, and a property called `href` or
 *     ending in `Href` in an object literal or an attribute;
 *   - each value of a navigation entry's `hrefByRole`;
 *   - the properties in LINK_TABLE_PROPERTIES, which hold addresses that a
 *     Link or a router call opens under another name;
 *   - the first argument of push and replace on the router, of redirect and
 *     permanentRedirect, of location.assign, location.replace and window.open,
 *     and what is assigned to a `.href`.
 * Both branches of a condition are read, and a `const` is followed to its value,
 * through an import too. Each `${...}` that is not such a constant, and a
 * `{name}` the code fills in later, is a wildcard within one segment. The query
 * string and the fragment are cut off.
 *
 * LEFT OUT: addresses under /api (tests/web-app-api-routes-registered.test.ts
 * holds those), external addresses, and "?..." or "#..." on the page itself.
 *
 * NOT READ: a target that comes from a parameter, a property, a call or a
 * variable that changes. Each is counted and printed by file and line.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const WEB = 'apps/web/';

interface Gap {
  file: string;
  target: string;
  reason: string;
}

/**
 * The links that match no page today, each with its file and target. Mending
 * them is separate work: the list is the hand-over. An unlisted broken link
 * fails, and so does an entry that is no longer broken, so the list only shrinks.
 */
const KNOWN_GAPS: Gap[] = [
  {
    file: 'apps/web/components/modals/threat-detail-modal.tsx',
    target: '/dashboard/settings',
    reason: 'A recommendation\'s "Take action" link opens a settings page the web app does not have.',
  },
  {
    file: 'apps/web/hooks/useAuth.ts',
    target: '/login',
    reason: 'Not a page but a route handler (app/login/route.ts) that forwards to /auth/login, the page to name here.',
  },
];

/**
 * Properties other than href that hold an address a link opens: `link` in
 * components/modals/threat-detail-modal.tsx, `actionUrl` in
 * app/dashboard/compliance/page.tsx, `to` in components/route-gate.tsx.
 */
const LINK_TABLE_PROPERTIES = new Set(['link', 'actionUrl', 'to']);

/** Stands for a part of an address that the source does not write out. */
const HOLE = '\uE000';

/** The files read, by path relative to apps/web. A file under public/ needs no text. */
type Tree = Map<string, string>;

// --- Paths and what they match ---

type Segment = { kind: 'text'; text: string } | { kind: 'one' } | { kind: 'rest'; min: 0 | 1 };

const segmentsOf = (path: string): string[] => path.split('/').filter((s) => s !== '');

/** The path a page file serves, or null when the file is no page. */
function pagePath(file: string): Segment[] | null {
  if (!/^app\/(?:.*\/)?page\.(?:tsx|ts|jsx|js)$/.test(file)) return null;
  const folders = file.split('/').slice(1, -1);
  if (folders.some((f) => f.startsWith('_') || /^\(\.+\)/.test(f))) return null;
  return folders
    .filter((f) => !/^\(.*\)$/.test(f) && !f.startsWith('@'))
    .map((f): Segment => {
      if (/^\[\[\.\.\..+\]\]$/.test(f)) return { kind: 'rest', min: 0 };
      if (/^\[\.\.\..+\]$/.test(f)) return { kind: 'rest', min: 1 };
      if (/^\[.+\]$/.test(f)) return { kind: 'one' };
      return { kind: 'text', text: f };
    });
}

/** The path a redirect's or rewrite's source matches, or null when it holds a regular expression. */
function sourcePath(source: string): Segment[] | null {
  if (/[()\uE000]/.test(source)) return null;
  const out: Segment[] = [];
  for (const segment of segmentsOf(source)) {
    if (!segment.includes(':')) out.push({ kind: 'text', text: segment });
    else if (/^:\w+$/.test(segment)) out.push({ kind: 'one' });
    else if (/^:\w+[*+]$/.test(segment)) out.push({ kind: 'rest', min: segment.endsWith('+') ? 1 : 0 });
    else return null;
  }
  return out;
}

const escaped = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** Whether a target's segments are ones the path serves; a hole stands for any text within its segment. */
function matches(target: string[], path: Segment[]): boolean {
  if (path.length === 0) return target.length === 0;
  const [first, ...others] = path;
  if (first.kind === 'rest') return target.length >= first.min;
  if (target.length === 0) return false;
  if (first.kind === 'text' && !new RegExp(`^${target[0].split(HOLE).map(escaped).join('.*')}$`).test(first.text)) return false;
  return matches(target.slice(1), others);
}

// --- Reading an expression as addresses ---

/** What an expression can be: a text (with holes), nothing (undefined, null, false), or something not written out. */
type Value = { text: string } | 'nothing' | 'unread';

const isFunctionLike = (n: ts.Node): n is ts.FunctionLikeDeclaration =>
  ts.isFunctionDeclaration(n) || ts.isMethodDeclaration(n) || ts.isArrowFunction(n) || ts.isFunctionExpression(n) || ts.isConstructorDeclaration(n);

const bindsName = (binding: ts.BindingName, name: string): boolean =>
  ts.isIdentifier(binding)
    ? binding.text === name
    : binding.elements.some((e) => ts.isBindingElement(e) && bindsName(e.name, name));

class Source {
  private readonly parsed = new Map<string, ts.SourceFile>();

  constructor(private readonly tree: Tree) {}

  file(path: string): ts.SourceFile {
    let file = this.parsed.get(path);
    if (!file) {
      const kind = /x$/.test(path) ? ts.ScriptKind.TSX : /\.[cm]?js$/.test(path) ? ts.ScriptKind.JS : ts.ScriptKind.TS;
      file = ts.createSourceFile(path, this.tree.get(path)!, ts.ScriptTarget.Latest, true, kind);
      this.parsed.set(path, file);
    }
    return file;
  }

  /** The file of the tree an import names, or null for a package. */
  imported(from: string, specifier: string): string | null {
    const base = specifier.startsWith('@/')
      ? specifier.slice(2)
      : specifier.startsWith('.')
        ? posix.normalize(posix.join(posix.dirname(from), specifier))
        : null;
    if (base === null) return null;
    return ['', '.ts', '.tsx', '.js', '.jsx', '.mjs', '/index.ts', '/index.tsx'].map((end) => base + end).find((p) => this.tree.has(p)) ?? null;
  }

  /** The value a name stands for where it is used: a const's initializer, followed through an import; null for anything else. */
  private constant(name: string, from: ts.Node): ts.Expression | null {
    for (let scope: ts.Node | undefined = from.parent; scope; scope = scope.parent) {
      if (isFunctionLike(scope) && scope.parameters.some((p) => bindsName(p.name, name))) return null;
      const lists: ts.VariableDeclarationList[] = [];
      if (ts.isSourceFile(scope) || ts.isBlock(scope) || ts.isCaseOrDefaultClause(scope)) {
        for (const s of scope.statements) if (ts.isVariableStatement(s)) lists.push(s.declarationList);
      } else if (ts.isForStatement(scope) || ts.isForOfStatement(scope) || ts.isForInStatement(scope)) {
        if (scope.initializer && ts.isVariableDeclarationList(scope.initializer)) lists.push(scope.initializer);
      }
      for (const list of lists) {
        const found = list.declarations.find((d) => bindsName(d.name, name));
        if (found) return ts.isIdentifier(found.name) && list.flags & ts.NodeFlags.Const ? (found.initializer ?? null) : null;
      }
      if (!ts.isSourceFile(scope)) continue;
      for (const s of scope.statements) {
        if (!ts.isImportDeclaration(s) || !ts.isStringLiteral(s.moduleSpecifier)) continue;
        const bindings = s.importClause?.namedBindings;
        if (!bindings || !ts.isNamedImports(bindings)) continue;
        const element = bindings.elements.find((e) => e.name.text === name);
        const path = element && this.imported(scope.fileName, s.moduleSpecifier.text);
        if (!element || !path) continue;
        const exported = (element.propertyName ?? element.name).text;
        for (const t of this.file(path).statements) {
          if (!ts.isVariableStatement(t) || !(t.declarationList.flags & ts.NodeFlags.Const)) continue;
          const found = t.declarationList.declarations.find((d) => ts.isIdentifier(d.name) && d.name.text === exported);
          if (found) return found.initializer ?? null;
        }
      }
    }
    return null;
  }

  values(node: ts.Expression, seen: ts.Node[] = []): Value[] {
    if (seen.includes(node)) return ['unread'];
    const read = (n: ts.Expression) => this.values(n, [...seen, node]);
    /** One text for a part of a longer text: a hole, unless the part has a single written value. */
    const part = (n: ts.Expression): string => {
      const all = read(n);
      return all.length === 1 && typeof all[0] === 'object' ? all[0].text : HOLE;
    };
    if (ts.isStringLiteralLike(node)) return [{ text: node.text }];
    if (ts.isTemplateExpression(node)) {
      return [{ text: node.head.text + node.templateSpans.map((s) => part(s.expression) + s.literal.text).join('') }];
    }
    if (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) || ts.isNonNullExpression(node) || ts.isSatisfiesExpression(node)) {
      return read(node.expression);
    }
    if (ts.isConditionalExpression(node)) return [...read(node.whenTrue), ...read(node.whenFalse)];
    if (ts.isBinaryExpression(node)) {
      const operator = node.operatorToken.kind;
      if (operator === ts.SyntaxKind.PlusToken) return [{ text: part(node.left) + part(node.right) }];
      if (operator === ts.SyntaxKind.BarBarToken || operator === ts.SyntaxKind.QuestionQuestionToken) {
        return [...read(node.left), ...read(node.right)];
      }
      if (operator === ts.SyntaxKind.AmpersandAmpersandToken) return read(node.right);
      return ['unread'];
    }
    if (node.kind === ts.SyntaxKind.NullKeyword || node.kind === ts.SyntaxKind.FalseKeyword) return ['nothing'];
    if (ts.isIdentifier(node)) {
      if (node.text === 'undefined') return ['nothing'];
      const constant = this.constant(node.text, node);
      return constant ? read(constant) : ['unread'];
    }
    if (ts.isObjectLiteralExpression(node)) {
      // The address object next/link and the router take: { pathname, query }.
      const pathname = node.properties.find((p) => p.name && propertyName(p.name) === 'pathname');
      return pathname && ts.isPropertyAssignment(pathname) ? read(pathname.initializer) : ['unread'];
    }
    return ['unread'];
  }
}

function propertyName(name: ts.PropertyName | ts.JsxAttributeName): string | null {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return name.text;
  return null;
}

// --- The places that name a target ---

const isHref = (name: string | null) => name !== null && (name === 'href' || name.endsWith('Href'));
const isLinkName = (name: string | null) => isHref(name) || (name !== null && LINK_TABLE_PROPERTIES.has(name));

/** Whether the expression is a location: `location`, `window.location`, `document.location`. */
const isLocation = (n: ts.Expression): boolean =>
  (ts.isIdentifier(n) && n.text === 'location') || (ts.isPropertyAccessExpression(n) && n.name.text === 'location');

const isUseRouter = (n: ts.Node | undefined): boolean =>
  n !== undefined && ts.isCallExpression(n) && ts.isIdentifier(n.expression) && n.expression.text === 'useRouter';

/** Every expression of a file that names a target; `null` for a link whose href can only come from a spread. */
function sites(file: ts.SourceFile): { node: ts.Node; expression: ts.Expression | null }[] {
  const out: { node: ts.Node; expression: ts.Expression | null }[] = [];
  const add = (expression: ts.Expression) => out.push({ node: expression, expression });
  const routers = new Set(['router']);
  const routerCalls = new Set<string>();

  const findRouters = (n: ts.Node): void => {
    if (ts.isVariableDeclaration(n) && isUseRouter(n.initializer)) {
      if (ts.isIdentifier(n.name)) routers.add(n.name.text);
      else if (ts.isObjectBindingPattern(n.name)) {
        for (const e of n.name.elements) {
          const from = (e.propertyName ?? e.name).getText(file);
          if (ts.isIdentifier(e.name) && (from === 'push' || from === 'replace')) routerCalls.add(e.name.text);
        }
      }
    }
    ts.forEachChild(n, findRouters);
  };
  findRouters(file);

  const opensAddress = (callee: ts.Expression): boolean => {
    if (ts.isIdentifier(callee)) return callee.text === 'redirect' || callee.text === 'permanentRedirect' || routerCalls.has(callee.text);
    if (!ts.isPropertyAccessExpression(callee)) return false;
    const method = callee.name.text;
    const on = callee.expression;
    if (method === 'push' || method === 'replace') {
      if ((ts.isIdentifier(on) && routers.has(on.text)) || isUseRouter(on)) return true;
    }
    if ((method === 'assign' || method === 'replace') && isLocation(on)) return true;
    if (method === 'open') return ts.isIdentifier(on) && on.text === 'window';
    return method === 'redirect' && ts.isIdentifier(on) && /Response$/.test(on.text);
  };

  const visit = (n: ts.Node): void => {
    if (ts.isJsxAttribute(n) && isLinkName(propertyName(n.name)) && n.initializer) {
      if (ts.isStringLiteral(n.initializer)) add(n.initializer);
      else if (ts.isJsxExpression(n.initializer) && n.initializer.expression) add(n.initializer.expression);
    } else if ((ts.isJsxOpeningElement(n) || ts.isJsxSelfClosingElement(n)) && /^(?:a|Link)$/.test(n.tagName.getText(file))) {
      const attributes = n.attributes.properties;
      const written = attributes.some((a) => ts.isJsxAttribute(a) && propertyName(a.name) === 'href');
      if (!written && attributes.some(ts.isJsxSpreadAttribute)) out.push({ node: n, expression: null });
    } else if (ts.isPropertyAssignment(n)) {
      const name = propertyName(n.name);
      if (name === 'hrefByRole' && ts.isObjectLiteralExpression(n.initializer)) {
        for (const p of n.initializer.properties) if (ts.isPropertyAssignment(p)) add(p.initializer);
      } else if (isLinkName(name) && !ts.isObjectLiteralExpression(n.initializer)) {
        // `link: { label, href }` is no address; its own href is read on the way down.
        add(n.initializer);
      }
    } else if (ts.isShorthandPropertyAssignment(n) && isLinkName(n.name.text)) {
      add(n.name);
    } else if (ts.isCallExpression(n) && opensAddress(n.expression) && n.arguments.length > 0) {
      add(n.arguments[0]);
    } else if (ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const to = n.left;
      if (isLocation(to) || (ts.isPropertyAccessExpression(to) && to.name.text === 'href')) add(n.right);
    }
    ts.forEachChild(n, visit);
  };
  visit(file);
  return out;
}

// --- The check ---

interface Place {
  file: string;
  line: number;
  /** The path as compared, with `${}` for a wildcard; for an unread target, the source text. */
  target: string;
}

interface Report {
  pages: number;
  /** Every place that names a target, whatever became of it. */
  sites: Place[];
  checked: Place[];
  leftOut: Place[];
  unread: Place[];
  broken: Place[];
}

const NOT_APP_SOURCE = /(?:^|\/)(?:tests?|__tests__|e2e|node_modules|public)\/|\.(?:test|spec)\.|\.d\.ts$|^(?:vitest|playwright)\./;

/** Reads the tree and holds every in-app target it names to what exists. */
function checkLinks(tree: Tree): Report {
  const source = new Source(tree);
  const files = [...tree.keys()].filter((f) => /\.(?:[jt]sx?|[cm]js)$/.test(f) && !NOT_APP_SOURCE.test(f)).sort();
  const pages = files.map(pagePath).filter((p): p is Segment[] => p !== null);
  const publicFiles = new Set([...tree.keys()].filter((f) => f.startsWith('public/')).map((f) => f.slice('public'.length)));
  const report: Report = { pages: pages.length, sites: [], checked: [], leftOut: [], unread: [], broken: [] };
  const place = (path: string, node: ts.Node, target: string): Place => {
    const file = source.file(path);
    return { file: WEB + path, line: file.getLineAndCharacterOfPosition(node.getStart(file)).line + 1, target };
  };
  const readable = (n: ts.Node) => n.getText().replace(/\s+/g, ' ').slice(0, 80);

  // The redirects and rewrites, from the Next configuration and the files it imports.
  const rules: Segment[][] = [];
  const config = files.find((f) => /^next\.config\.(?:ts|mjs|js)$/.test(f));
  const configFiles = config
    ? [config, ...source.file(config).statements.flatMap((s) => {
        const path = ts.isImportDeclaration(s) && ts.isStringLiteral(s.moduleSpecifier) && source.imported(config, s.moduleSpecifier.text);
        return path ? [path] : [];
      })]
    : [];
  for (const path of configFiles) {
    const visit = (n: ts.Node): void => {
      if (ts.isObjectLiteralExpression(n)) {
        // A row mapped from another (`{ source, destination, permanent }`) is shorthand: the row itself is read where it is written.
        const value = (name: string) =>
          n.properties.flatMap((p) => (ts.isPropertyAssignment(p) && propertyName(p.name) === name ? source.values(p.initializer) : []))[0];
        const from = value('source');
        const to = value('destination');
        if (from !== undefined && to !== undefined) {
          const pattern = typeof from === 'object' ? sourcePath(from.text) : null;
          if (!pattern || typeof to !== 'object') report.unread.push(place(path, n, readable(n)));
          else {
            const destination = segmentsOf(to.text.split(/[?#]/)[0].replace(/:\w+[*+?]?/g, HOLE));
            if (!to.text.startsWith('/') || pages.some((p) => matches(destination, p))) rules.push(pattern);
          }
        }
      }
      ts.forEachChild(n, visit);
    };
    visit(source.file(path));
  }

  for (const path of files) {
    for (const { node, expression } of sites(source.file(path))) {
      report.sites.push(place(path, node, readable(node)));
      for (const value of expression ? source.values(expression) : (['unread'] as Value[])) {
        // An address that opens with a hole may be of any host, so it is not read.
        if (value === 'unread' || (typeof value === 'object' && value.text.startsWith(HOLE))) {
          report.unread.push(place(path, node, readable(node)));
          continue;
        }
        const text = value === 'nothing' ? '' : value.text.replace(/\{\w+\}/g, HOLE);
        const address = text.split(/[?#]/)[0];
        const target = place(path, node, address.split(HOLE).join('${}'));
        if (!address.startsWith('/') || address.startsWith('//') || address === '/api' || address.startsWith('/api/')) {
          report.leftOut.push(target);
          continue;
        }
        report.checked.push(target);
        const segments = segmentsOf(address);
        const exists = publicFiles.has(address) || [...pages, ...rules].some((p) => matches(segments, p));
        if (!exists) report.broken.push(target);
      }
    }
  }
  return report;
}

const show = (p: Place) => `${p.file}:${p.line} ${p.target}`;
const key = (g: { file: string; target: string }) => `${g.file} ${g.target}`;

/** The tracked files under apps/web, by path relative to it. */
function webTree(): Tree {
  const tree: Tree = new Map();
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--', 'apps/web'], { cwd: REPO_ROOT, maxBuffer: 64 * 1024 * 1024 });
  for (const path of listed.toString('utf8').split('\0')) {
    if (path === '' || !existsSync(join(REPO_ROOT, path))) continue;
    const file = path.slice(WEB.length);
    if (file.startsWith('public/')) tree.set(file, '');
    else if (/\.(?:[jt]sx?|[cm]js)$/.test(file)) tree.set(file, readFileSync(join(REPO_ROOT, path), 'utf8'));
  }
  return tree;
}

describe('in-app links of the web dashboard', () => {
  const report = checkLinks(webTree());

  it('reads the pages and the links (an empty scan cannot pass)', () => {
    expect(report.pages).toBeGreaterThanOrEqual(30);
    expect(report.checked.length).toBeGreaterThanOrEqual(100);
    for (const file of ['lib/navigation.ts', 'lib/hub-tabs.ts', 'components/modals/threat-detail-modal.tsx', 'app/dashboard/compliance/page.tsx']) {
      expect(report.checked.some((p) => p.file === WEB + file), file).toBe(true);
    }
  });

  it('points every link at a page that exists, apart from the listed gaps', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = report.broken.filter((p) => !listed.has(key(p))).map(show);
    expect(unlisted, `links to no page:\n${unlisted.join('\n')}`).toEqual([]);
  });

  it('lists only gaps that are still broken', () => {
    const broken = new Set(report.broken.map(key));
    const mended = KNOWN_GAPS.map(key).filter((k) => !broken.has(k));
    expect(mended, `no longer broken, take them off KNOWN_GAPS:\n${mended.join('\n')}`).toEqual([]);
    expect(new Set(KNOWN_GAPS.map(key)).size).toBe(KNOWN_GAPS.length);
  });

  it('counts and prints every target it could not read', () => {
    const { unread, checked, leftOut } = report;
    const at = (p: Place) => `${p.file}:${p.line}`;
    const accounted = new Set([...checked, ...leftOut, ...unread].map(at));
    expect(report.sites.filter((p) => !accounted.has(at(p))).map(show), 'targets dropped without a word').toEqual([]);
    console.log(
      `Dashboard links: ${checked.length} checked, ${leftOut.length} left out (external, /api, same page or none), ` +
        `${unread.length} not read statically:\n${unread.map((p) => `  ${show(p)}`).join('\n')}`,
    );
  });
});

describe('the link check on a small example', () => {
  const example = (files: Record<string, string>): Report =>
    checkLinks(
      new Map(
        Object.entries({
          'app/page.tsx': '',
          'app/(main)/agents/[id]/page.tsx': '',
          'app/docs/[...path]/page.tsx': '',
          'app/shop/[[...path]]/page.tsx': '',
          'app/alias/route.ts': '',
          'public/logo.svg': '',
          ...files,
        }),
      ),
    );
  const broken = (code: string, more: Record<string, string> = {}) =>
    example({ ...more, 'components/a.tsx': code }).broken.map((p) => `${p.file}:${p.line} ${p.target}`);

  it('reports a link to a missing page and accepts a link to a dynamic page', () => {
    expect(broken('const a = (\n  <Link href="/missing?tab=1#top">x</Link>\n);')).toEqual(['apps/web/components/a.tsx:2 /missing']);
    expect(broken('const a = <Link href={`/agents/${agent.id}?tab=1`}>x</Link>;')).toEqual([]);
    expect(broken('const a = <Link href="/agents/7">x</Link>;')).toEqual([]);
  });

  it('matches groups, catch-all segments and public files as the router does', () => {
    const links = (...targets: string[]) => broken(targets.map((t) => `redirect("${t}");`).join('\n')).map((b) => b.split(' ')[1]);
    expect(links('/', '/docs/a', '/docs/a/b', '/shop', '/shop/a/b', '/logo.svg')).toEqual([]);
    expect(links('/docs', '/main/agents/7', '/agents', '/agents/7/edit', '/alias', '/logo.png')).toEqual([
      '/docs', '/main/agents/7', '/agents', '/agents/7/edit', '/alias', '/logo.png',
    ]);
  });

  it('honours a redirect to a page and a rewrite that leaves the app, and no other', () => {
    const config = {
      'next.config.ts': 'import { MOVES } from "./lib/moves";\nconst r = [{ source: "/health/:path*", destination: `${backend}/health/:path*` }];',
      'lib/moves.ts': 'export const MOVES = [{ source: "/old/:id", destination: "/agents/:id" }, { source: "/gone", destination: "/nowhere" }];',
    };
    expect(broken('redirect("/old/7"); redirect("/health/live"); redirect("/gone");', config)).toEqual(['apps/web/components/a.tsx:1 /gone']);
    expect(broken('redirect("/old/7");')).toEqual(['apps/web/components/a.tsx:1 /old/7']);
  });

  it('reads router calls, conditions, constants and link tables', () => {
    const lib = { 'lib/paths.ts': 'export const USERS = "/users";' };
    const code = [
      'import { USERS } from "@/lib/paths";',
      'const nav = useRouter(); const { push } = useRouter();',
      'nav.push("/b1"); push("/b2"); router.replace(ok ? "/b3" : "/");',
      'const a = <a href={USERS}>x</a>;',
      'const t = [{ link: "/b4/{id}" }, { actionUrl: "/b5" }, { hrefByRole: { admin: "/b6" } }];',
      'window.location.href = "/b7";',
      'list.push("/not-a-link"); text.replace("/not", "/a-link");',
    ].join('\n');
    expect(broken(code, lib).map((b) => b.split(' ')[1])).toEqual(['/b1', '/b2', '/b3', '/users', '/b4/${}', '/b5', '/b6', '/b7']);
  });

  it('leaves out /api and external addresses, and reports what it cannot read', () => {
    const code = 'redirect("/api/v1/x"); redirect("https://example.com/x"); redirect("//example.com");\nrouter.push(next);\nconst a = <a {...rest}>x</a>;\nredirect(`${origin}/x`);';
    const { broken: none, checked, leftOut, unread } = example({ 'components/a.tsx': code });
    expect(none).toEqual([]);
    expect(checked).toEqual([]);
    expect(leftOut.length).toBe(3);
    expect(unread.map((p) => p.line)).toEqual([2, 3, 4]);
  });
});
