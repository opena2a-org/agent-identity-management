import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * The dashboard menu names the Markdown under examples/, sdk/ and
 * infrastructure/ tells a reader to click are names the web app shows.
 *
 * tests/docs-navigation-labels.test.ts holds README.md and docs/ to this. An
 * example's or an SDK's README walks its reader through the dashboard too:
 * where to download an SDK, where to find a token, where to verify an agent. A
 * menu name the dashboard no longer shows leaves a new user looking for a
 * button that is not there. This test carries that file's rules to this
 * Markdown; its reader and its matching are repeated here unchanged (that file
 * exports nothing, and importing a test file would run its tests a second
 * time).
 *
 * Documents: the Markdown files (.md, .markdown, .mdx) git tracks under
 * examples/, sdk/ and infrastructure/, with node_modules and build output
 * (dist, build, out, .next, coverage, target, .venv, venv) left out at any
 * depth, as tests/examples-md-dashboard-pages.test.ts takes them.
 *
 * Collection rule. Fenced code blocks are skipped. On each line, inline code
 * spans are blanked and links, bold and italic markup are reduced to their
 * text. A navigation path is two or more names joined by "→", "->", " > " or
 * ", then ". The first name is the longest run of trailing words of the text
 * before the first joint that is a navigation label, or else the words after
 * the last "(", ":", "." or "to", "at", "under", "in", "open"; a first name
 * that is a place, not a menu (the word "dashboard" or a URL), is dropped, and
 * the path is what follows it. A later name is its segment, a quoted name taken
 * whole, cut at the first "(", ")", ",", ".", ";", ":", "!" or "?". The path is
 * collected when the line speaks of the dashboard, the sidebar or a menu, or
 * when its first name is a navigation label. The two wordings the landed test
 * reads from the README, "under X in the dashboard" (the path X) and
 * "(dashboard: A, then B, C)" (the path A → B → C), are read from every
 * document here, since each of these pages is a README of its own.
 *
 * Navigation labels are the `name` fields of the entries the sidebar
 * (apps/web/components/sidebar.tsx) renders, read from the module it imports
 * `navigationBase` from, and the tab names and button text of the mobile tab bar
 * (apps/web/components/mobile-tab-bar.tsx). Text literals are the string
 * literals and JSX text of the web app's source under apps/web/app and
 * apps/web/components (test files left out), plus the module the sidebar
 * imports its hub tabs (`HUB_TABS`) from, whose tab names the hub pages show.
 * Names compare without regard to case or runs of white space.
 *
 * A path holds when its first name is a navigation label and every later name
 * is a text literal. A later name also holds when it is "A: B" with A and B
 * each a text literal (a control and its value), when it ends in "tab", "page",
 * "section", "button" or "menu" and the rest is a text literal, or when it
 * stands for a record the dashboard lists rather than a label: a lower-case
 * hyphenated name (an agent the document registers, such as weather-agent), a
 * <placeholder>, or a name that starts with "your ".
 *
 * A path that does not hold is a gap. The gaps found when this test was added
 * are listed in KNOWN_GAPS, each with its Markdown file, the line it was on
 * when listed, the path, the name the web app does not show and one line of
 * reason; the documents are not mended here. The test fails on a gap that is
 * not listed, and on a listed gap that is no longer one, so the list can only
 * shrink. The web app's files are read only; no server, no browser and no
 * network.
 */

/** A navigation path a document names that does not hold today, kept until it is mended. */
interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The line the path was on when the entry was written (for the reader; entries match by file, path and name). */
  line: number;
  /** The path's names joined by " → ", as the test collects them. */
  path: string;
  /** The name of the path the web app does not show. */
  name: string;
  /** Why it does not hold, in one line. */
  reason: string;
}

/** Navigation paths that do not hold today; remove an entry when its document is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'examples/flight-search-agent/README.md',
    line: 23,
    path: 'Settings → SDK Download',
    name: 'Settings',
    reason: 'the navigation has no Settings entry; SDK downloads are under Developers, then SDK & docs',
  },
  {
    file: 'examples/langchain-crud-agent/README.md',
    line: 48,
    path: 'Settings → SDK Downloads → run the same command',
    name: 'Settings',
    reason: 'the navigation has no Settings entry; SDK downloads are under Developers, then SDK & docs',
  },
  {
    file: 'examples/mcp-server-demo/README.md',
    line: 50,
    path: "the environment → from the repository's → the default",
    name: 'the environment',
    reason: 'an order of port sources joined by "then", collected because the line names the dashboard, not a menu path',
  },
  {
    file: 'sdk/java/CHANGELOG.md',
    line: 127,
    path: 'Developers → Credentials" for SDK tokens',
    name: 'Credentials" for SDK tokens',
    reason: 'a quoted "Developers, then Credentials" read past its closing quote; the names themselves are shown',
  },
  {
    file: 'sdk/python/CHANGELOG.md',
    line: 1755,
    path: 'Settings → Security → Policies',
    name: 'Settings → Security → Policies',
    reason: 'the navigation has no Settings entry; Policies is a tab of Security',
  },
  {
    file: 'sdk/python/CHANGELOG.md',
    line: 2254,
    path: 'Settings → Security → Policies',
    name: 'Settings',
    reason: 'the navigation has no Settings entry; Policies is a tab of Security',
  },
  {
    file: 'sdk/python/README.md',
    line: 17,
    path: 'Agents → and Settings → Security → Policies',
    name: 'and Settings → Security → Policies',
    reason: 'the navigation has no Settings entry; Policies is a tab of Security',
  },
  {
    file: 'sdk/python/README.md',
    line: 59,
    path: 'Security → Policies → set Global Enforcement Mode to Strict',
    name: 'set Global Enforcement Mode to Strict',
    reason: 'an instruction written after "then", not a name; the control the Policies tab shows is Global Enforcement Mode',
  },
  {
    file: 'sdk/python/README.md',
    line: 161,
    path: 'dashboard Settings → Security → Policies',
    name: 'dashboard Settings',
    reason: 'the navigation has no Settings entry; Policies is a tab of Security',
  },
  {
    file: 'sdk/python/README.md',
    line: 449,
    path: 'API keys',
    name: 'API keys',
    reason: 'the navigation has no API keys entry; API keys are under Developers, then Credentials',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const WEB = 'apps/web';
const SIDEBAR = `${WEB}/components/sidebar.tsx`;
const MOBILE_TAB_BAR = `${WEB}/components/mobile-tab-bar.tsx`;
const LITERAL_DIRS = [`${WEB}/app`, `${WEB}/components`];
const FOLDERS = ['examples', 'sdk', 'infrastructure'];

// ---------------------------------------------------------------- the repository

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

const WALKED_ROOTS = /^(?:examples|sdk|infrastructure)\//;

/** Which of the given repository paths this test reads: Markdown under the three folders, dependency and build folders left out. */
function inScope(paths: string[]): string[] {
  return paths
    .filter((p) => WALKED_ROOTS.test(p) && /\.(md|markdown|mdx)$/i.test(p) && !LEFT_OUT_DIR.test(p))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

/** The tracked Markdown files under examples/, sdk/ and infrastructure/. */
function markdownFiles(): string[] {
  const tracked = execFileSync('git', ['ls-files', '-z', '--cached', '--', ...FOLDERS], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
  return inScope(tracked).filter((p) => existsSync(join(REPO_ROOT, p)));
}

/** Every source file under a folder of the repository, test files left out. */
function sourceFilesUnder(dir: string): string[] {
  const out: string[] = [];
  const walk = (rel: string) => {
    for (const entry of readdirSync(join(REPO_ROOT, rel))) {
      if (entry === 'node_modules' || entry === '__tests__') continue;
      const next = `${rel}/${entry}`;
      if (statSync(join(REPO_ROOT, next)).isDirectory()) walk(next);
      else if (/\.(tsx?|jsx?|mdx)$/.test(entry) && !/\.(test|spec)\.[jt]sx?$/.test(entry)) out.push(next);
    }
  };
  walk(dir);
  return out.sort();
}

// ---------------------------------------------------------------- the web app

/** The same text for comparison: lower case, entities decoded, white space collapsed. */
function norm(text: string): string {
  return text
    .replace(/&amp;/g, '&')
    .replace(/&apos;|&#39;/g, "'")
    .replace(/&quot;/g, '"')
    .replace(/\s+/g, ' ')
    .trim()
    .toLowerCase();
}

/** The repository path of the `@/` module a source file imports a name from. */
function importedModule(source: string, name: string, from: string): string {
  const m = new RegExp(`import\\s*\\{[^}]*\\b${name}\\b[^}]*\\}\\s*from\\s*["']@/([^"']+)["']`).exec(source);
  if (!m) throw new Error(`${from} no longer imports ${name} from an @/ module`);
  for (const ext of ['.ts', '.tsx', '/index.ts', '/index.tsx']) {
    const path = `${WEB}/${m[1]}${ext}`;
    if (existsSync(join(REPO_ROOT, path))) return path;
  }
  throw new Error(`${from} imports ${name} from @/${m[1]}, which is not a file of ${WEB}`);
}

/** The `name: "…"` fields of a source text. */
function nameFields(source: string): string[] {
  return [...source.matchAll(/\bname:\s*(["'`])([^"'`\n]+)\1/g)].map((m) => m[2]);
}

/** The text of the array a module exports under a name. */
function exportedArray(source: string, name: string, from: string): string {
  const start = source.search(new RegExp(`export\\s+const\\s+${name}\\b`));
  if (start < 0) throw new Error(`${from} no longer exports ${name}`);
  const end = source.indexOf('\n];', start);
  return source.slice(start, end < 0 ? undefined : end);
}

/** The navigation's labels, as written: the sidebar's entries and the mobile tab bar's tabs and button. */
function navigationLabels(mobileTabBar: string, navigationModule: string): string[] {
  const labels = new Set<string>(nameFields(exportedArray(navigationModule, 'navigationBase', 'the navigation module')));
  for (const n of nameFields(mobileTabBar)) labels.add(n);
  for (const t of jsxTexts(mobileTabBar)) labels.add(t);
  return [...labels].sort();
}

/** The JSX text runs of a source text, trimmed, that hold a letter. */
function jsxTexts(source: string): string[] {
  const out: string[] = [];
  for (const m of source.matchAll(/(?:>|\})([^<>{}]+)(?=<|\{)/g)) {
    const text = m[1].replace(/\s+/g, ' ').trim();
    if (/[A-Za-z]/.test(text) && !/[;=()]|=>|&&|\|\|/.test(text)) out.push(text);
  }
  return out;
}

/**
 * The string literals of a source text: each kind of quote scanned on its own,
 * so an apostrophe in JSX text or a template that spans lines cannot swallow a
 * literal of another kind (templates are taken without substitutions).
 */
function stringLiterals(source: string): string[] {
  const out: string[] = [];
  for (const kind of [/"((?:[^"\\\n]|\\.)*)"/g, /'((?:[^'\\\n]|\\.)*)'/g, /`((?:[^`\\$]|\\.)*)`/g]) {
    for (const m of source.matchAll(kind)) out.push(m[1]);
  }
  return out;
}

/** What the web app shows: its navigation labels and its text literals, compared normalized. */
interface WebApp {
  labels: Set<string>;
  literals: Set<string>;
}

function webAppFrom(labels: string[], sources: string[]): WebApp {
  const literals = new Set<string>();
  for (const s of sources) for (const t of [...stringLiterals(s), ...jsxTexts(s)]) literals.add(norm(t));
  return { labels: new Set(labels.map(norm)), literals };
}

function realWebApp(): WebApp & { labelList: string[]; sourceCount: number } {
  const sidebar = read(SIDEBAR);
  const mobileTabBar = read(MOBILE_TAB_BAR);
  const navigationModule = read(importedModule(sidebar, 'navigationBase', SIDEBAR));
  const hubTabsModule = importedModule(sidebar, 'HUB_TABS', SIDEBAR);
  const labelList = navigationLabels(mobileTabBar, navigationModule);
  const files = [...LITERAL_DIRS.flatMap(sourceFilesUnder), hubTabsModule];
  return { ...webAppFrom(labelList, files.map(read)), labelList, sourceCount: files.length };
}

// ---------------------------------------------------------------- the documents

/** One navigation path a document names. */
interface NavPath {
  file: string;
  line: number;
  names: string[];
}

const JOINT = /\s*(?:→|->|\s>\s|,\s+then\s+)\s*/;
const SPEAKS_OF_NAVIGATION = /(?<![/\w-])dashboard\b|\bsidebar\b|\bmenus?\b/i;
const TRIM = /^[\s"'“”‘’*_`]+|[\s"'“”‘’*_`]+$/g;

const unquote = (s: string) => s.replace(TRIM, '');

/** One line with code spans blanked, a list marker dropped, and links, bold and italic reduced to their text. */
function plainLine(text: string): string {
  return text
    .replace(/(`+)[\s\S]*?\1/g, ' ')
    .replace(/^\s*(?:[-*+]|\d+[.)])\s+/, '')
    .replace(/(!?\[[^\]]*?)\s*(?:→|->)\s*\]/g, '$1]')
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\*\*|__/g, '')
    .replace(/(^|\s)[*_]|[*_](?=\s|$|[.,;:)])/g, '$1');
}

/** Whether a first name is a place (the dashboard, a URL), not a menu. */
function isPlace(segment: string): boolean {
  const s = unquote(segment).replace(/[)\]]+$/, '');
  return /dashboard$/i.test(s) || /(?:^|\s|\()(?:https?:\/\/|localhost:)\S*$/i.test(s);
}

/**
 * The first name of a path: the longest trailing words that are a navigation
 * label, else the words after the last stop; null when those are none or more
 * than three (prose, not a name).
 */
function firstName(segment: string, labels: Set<string>): string | null {
  const words = segment.trim().split(/\s+/);
  for (let i = 0; i < words.length; i += 1) {
    const candidate = unquote(words.slice(i).join(' ').replace(/^[(\[:]+/, ''));
    if (labels.has(norm(candidate))) return candidate;
  }
  const afterPunct = segment.split(/[(),:.;]\s*/).pop() ?? segment;
  const name = unquote(afterPunct.split(/\b(?:to|at|under|in|open|Open)\s+/).pop() ?? afterPunct);
  const count = name.split(/\s+/).filter((w) => w.length > 0).length;
  return count === 0 || count > 3 ? null : name;
}

/** A later name: a quoted name whole, else the segment cut at the first stop. */
function laterName(segment: string): string {
  const s = segment.trim();
  const quoted = /^["“]([^"”]+)["”]/.exec(s);
  if (quoted) return quoted[1].trim();
  return unquote(s.split(/\s*[(),.;:!?|]/)[0]);
}

/** The navigation path one stretch of a Markdown line names, or null. */
function pathIn(stretch: string, line: string, labels: Set<string>): string[] | null {
  let parts = plainLine(stretch).split(JOINT);
  if (parts.length < 2) return null;
  if (isPlace(parts[0])) parts = parts.slice(1);
  if (parts.length < 2) return null;
  const first = firstName(parts[0], labels);
  if (first === null) return null;
  const names = [first, ...parts.slice(1).map(laterName)];
  if (names.some((n) => n === '')) return null;
  if (!SPEAKS_OF_NAVIGATION.test(line) && !labels.has(norm(names[0]))) return null;
  return names;
}

/** The navigation paths one Markdown line names, outside code: one a line, or one a cell of a table row. */
function pathsOnLine(text: string, labels: Set<string>): string[][] {
  const stretches = /^\s*\|/.test(text) ? text.split(/(?<!\\)\|/) : [text];
  return stretches.map((s) => pathIn(s, text, labels)).filter((p): p is string[] => p !== null);
}

/** The two wordings the landed test reads from the README: "under X in the dashboard" and "(dashboard: A, then B, C)". */
function dashboardInstructions(text: string): string[][] {
  const out: string[][] = [];
  const under = /\bunder ([A-Z][\w &]*?) in the dashboard\b/.exec(text);
  if (under) out.push([under[1]]);
  const colon = /\(dashboard: ([^)]+)\)/.exec(plainLine(text));
  if (colon) out.push(colon[1].split(/,\s+(?:then\s+)?/).map((n) => n.trim()));
  return out;
}

/** The navigation paths a Markdown file names, outside fenced blocks. */
function navigationPaths(file: string, markdown: string, labels: Set<string>): NavPath[] {
  const out: NavPath[] = [];
  let fence: { char: string; length: number } | null = null;
  markdown.split(/\r?\n/).forEach((text, index) => {
    const line = index + 1;
    const marker = /^\s{0,3}(`{3,}|~{3,})/.exec(text);
    if (fence) {
      if (marker && marker[1][0] === fence.char && marker[1].length >= fence.length && /^\s*(`+|~+)\s*$/.test(text)) {
        fence = null;
      }
      return;
    }
    if (marker) {
      fence = { char: marker[1][0], length: marker[1].length };
      return;
    }
    const instructions = dashboardInstructions(text);
    for (const names of instructions) out.push({ file, line, names });
    if (instructions.length > 0) return;
    for (const names of pathsOnLine(text, labels)) out.push({ file, line, names });
  });
  return out;
}

// ---------------------------------------------------------------- the check

/** Whether a later name stands for a record the dashboard lists rather than a label. */
function isRecordName(name: string): boolean {
  return /^[a-z0-9]+(?:-[a-z0-9]+)+$/.test(name) || /^<[^>]+>$/.test(name) || /^your\s/i.test(name);
}

function isLiteral(app: WebApp, name: string): boolean {
  const n = norm(name);
  if (app.literals.has(n)) return true;
  const control = /^(.+?):\s*(.+)$/.exec(n);
  if (control && app.literals.has(control[1]) && app.literals.has(control[2])) return true;
  const kind = /^(.+?)\s+(?:tab|page|section|button|menu)$/.exec(n);
  return kind !== null && app.literals.has(kind[1]);
}

/** The name of a path the web app does not show, or null when the path holds. */
function missingName(app: WebApp, path: NavPath): string | null {
  const [first, ...later] = path.names;
  if (!app.labels.has(norm(first))) return first;
  for (const name of later) if (!isRecordName(name) && !isLiteral(app, name)) return name;
  return null;
}

const joined = (p: { names: string[] }) => p.names.join(' → ');
const keyOf = (file: string, path: string, name: string) => `${file}\0${path}\0${name}`;

/**
 * The failing paths the list does not hold, and the listed gaps that no longer
 * fail. Entries match by file, path and missing name; a path named twice in a
 * document needs two entries, so each occurrence is held by one.
 */
function check(app: WebApp, found: NavPath[], gaps: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const open = new Map<string, Gap[]>();
  for (const g of gaps) {
    const k = keyOf(g.file, g.path, g.name);
    open.set(k, [...(open.get(k) ?? []), g]);
  }
  const unlisted: string[] = [];
  for (const p of found) {
    const missing = missingName(app, p);
    if (missing === null) continue;
    const entries = open.get(keyOf(p.file, joined(p), missing));
    if (entries && entries.length > 0) {
      entries.shift();
      continue;
    }
    const where = missing === p.names[0] ? 'is not a navigation label' : 'is not a text literal of the web app';
    unlisted.push(`${p.file}:${p.line} "${joined(p)}": "${missing}" ${where}`);
  }
  const stale = [...open.values()].flat().map((g) => `${g.file}:${g.line} "${g.path}": "${g.name}"`);
  return { unlisted, stale };
}

// ---------------------------------------------------------------- tests

describe('dashboard menu names in the examples, SDK and infrastructure Markdown', () => {
  const app = realWebApp();
  const files = markdownFiles();
  const found = files.flatMap((f) => navigationPaths(f, read(f), app.labels));

  it('reads the navigation labels from the sidebar and the mobile tab bar', () => {
    expect(app.labelList).toEqual(expect.arrayContaining(['Overview', 'Agents', 'Security', 'Developers', 'Menu']));
    expect(app.sourceCount).toBeGreaterThan(50);
    expect(app.literals.has('policies')).toBe(true);
  });

  it('finds menu names the documents tell a reader to click', () => {
    expect(found.length).toBeGreaterThan(0);
    expect(found.flatMap((p) => p.names).length).toBeGreaterThan(0);
    expect(found.some((p) => missingName(app, p) === null)).toBe(true);
  });

  it('finds every name a path names in the web app, apart from the listed gaps', () => {
    expect(check(app, found, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(check(app, found, KNOWN_GAPS).stale).toEqual([]);
  });

  it('gives every listed gap a file, a line, a path, the name not found and a one-line reason', () => {
    for (const g of KNOWN_GAPS) {
      expect(files).toContain(g.file);
      expect(g.line).toBeGreaterThan(0);
      expect(g.path).toContain(g.name);
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
  });

  it('reads only tracked Markdown under examples/, sdk/ and infrastructure/, dependency and build folders left out', () => {
    expect(files.length).toBeGreaterThan(0);
    expect(files).toContain('examples/README.md');
    expect(files).toContain('sdk/java/README.md');
    expect(files).toContain('infrastructure/README.md');
    expect(
      inScope([
        'README.md',
        'docs/a.md',
        'examples/a/README.md',
        'examples/a/notes.txt',
        'examples/a/node_modules/x/README.md',
        'sdk/typescript/dist/README.md',
        'sdk/python/.venv/lib/README.md',
        'sdk/java/target/README.md',
        'infrastructure/k8s/README.markdown',
        'sdk/x/page.mdx',
      ]),
    ).toEqual(['examples/a/README.md', 'infrastructure/k8s/README.markdown', 'sdk/x/page.mdx']);
  });

  it('collects paths by the rule and leaves out fences, code spans and prose arrows', () => {
    const labels = new Set(['agents', 'security', 'developers']);
    const md = [
      'In the dashboard: Developers → SDK & docs (`/dashboard/sdk`), click "Download Python SDK"', // 1
      'Navigate to: **Agents → weather-assistant → Overview**', // 2
      'Dashboard → **Agent → Activity** tab', // 3
      'Open http://localhost:3000 → Agents → flight-tracker', // 4
      'Check the badge under Security, then Policies, reads STRICT.', // 5
      '- **Instant feedback** → see actions verified live', // 6
      'Use `a -> b` and `c → d` in code.', // 7
      '**Beautiful dashboard** → real-time trust scores', // 8
      '1. Go to AIM Dashboard > Settings > API Keys', // 9
      'Verify it under Agents in the dashboard.', // 10
      '```text',
      'Dashboard → Agents → x',
      '```',
    ].join('\n');
    const got = navigationPaths('x.md', md, labels).map((p) => `${p.line} ${joined(p)}`);
    expect(got).toEqual([
      '1 Developers → SDK & docs',
      '2 Agents → weather-assistant → Overview',
      '3 Agent → Activity tab',
      '4 Agents → flight-tracker',
      '5 Security → Policies',
      '9 Settings → API Keys',
      '10 Agents',
    ]);
  });

  it('fails an unlisted gap and a listed entry that is no longer a gap', () => {
    const synthetic = webAppFrom(
      ['Agents', 'Security'],
      ['const t = [{ name: "Policies" }];', '<h3>Global Enforcement Mode</h3>{x ? "STRICT" : "MONITORING"}<b>Violations</b>'],
    );
    const ok: NavPath = { file: 'x.md', line: 1, names: ['Security', 'Policies', 'Global Enforcement Mode: Strict'] };
    const records: NavPath = { file: 'x.md', line: 2, names: ['Agents', 'weather-agent', 'Violations tab'] };
    const renamed: NavPath = { file: 'x.md', line: 3, names: ['Settings', 'Policies'] };
    const missing: NavPath = { file: 'x.md', line: 4, names: ['Security', 'Rules'] };
    expect(check(synthetic, [ok, records], [])).toEqual({ unlisted: [], stale: [] });
    expect(check(synthetic, [renamed, missing], []).unlisted).toEqual([
      'x.md:3 "Settings → Policies": "Settings" is not a navigation label',
      'x.md:4 "Security → Rules": "Rules" is not a text literal of the web app',
    ]);
    const listed: Gap = { file: 'x.md', line: 9, path: 'Security → Rules', name: 'Rules', reason: 'listed' };
    expect(check(synthetic, [missing], [listed])).toEqual({ unlisted: [], stale: [] });
    expect(check(synthetic, [ok], [listed])).toEqual({ unlisted: [], stale: ['x.md:9 "Security → Rules": "Rules"'] });
    expect(check(synthetic, [missing, { ...missing, line: 5 }], [listed]).unlisted).toEqual([
      'x.md:5 "Security → Rules": "Rules" is not a text literal of the web app',
    ]);
  });
});
