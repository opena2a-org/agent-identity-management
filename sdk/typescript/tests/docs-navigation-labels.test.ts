import { describe, it, expect, vi } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * The dashboard menu names the README and the docs tell a reader to click are
 * names the web app shows.
 *
 * The README's quick start has an administrator verify an agent "under Agents
 * in the dashboard" and set strict mode at "Security, then Policies, Global
 * Enforcement Mode: Strict"; the guides send readers through "Developers → SDK
 * & docs" and the like. A name the dashboard no longer shows leaves a reader
 * looking for a button that is not there. docs-dashboard-pages.test.ts holds
 * the page addresses the documents name; this test holds the menu names.
 *
 * Collection rule. Read README.md and every tracked Markdown file under docs/,
 * skipping fenced code blocks. On each line, inline code spans are blanked and
 * links, bold and italic markup are reduced to their text. A navigation path is
 * two or more names joined by "→", "->", " > " or ", then ". The first name is
 * the longest run of trailing words of the text before the first joint that is
 * a navigation label, or else the words after the last "(", ":", "." or "to",
 * "at", "under", "in", "open"; a first name that is a place, not a menu (the
 * word "dashboard" or a URL), is dropped, and the path is what follows it. A
 * later name is its segment, a quoted name taken whole, cut at the first "(",
 * ")", ",", ".", ";", ":", "!" or "?". The path is collected when the line
 * speaks of the dashboard, the sidebar or a menu, or when its first name is a
 * navigation label. Two paths are added from the README by their wording:
 * "under X in the dashboard" (the path X) and "(dashboard: A, then B, C)" (the
 * path A → B → C).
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
 * A path that does not hold is a gap. Today's gaps are listed in KNOWN_GAPS,
 * each with its document, the line it was on when listed, the path and one
 * line of reason; gaps are listed here, not mended. The test fails on a gap
 * that is not listed, naming the document, the line and the name not found. A
 * listed gap that now holds or is gone only prints a warning, since open tasks
 * are changing these names. The web app's files are read only; no server, no
 * browser and no network.
 */

/** A navigation path a document names that does not hold today, kept until it is mended. */
interface Gap {
  /** The Markdown file, relative to the repository's root. */
  file: string;
  /** The line the path was on when the entry was written (for the reader; entries match by file and path). */
  line: number;
  /** The path's names joined by " → ", as the test collects them. */
  path: string;
  /** Why it does not hold, in one line. */
  reason: string;
}

/** Navigation paths that do not hold today; remove an entry when its document is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'docs/DEMO_SCRIPT_ECHOLEAK.md',
    line: 183,
    path: 'Agent → Activity tab',
    reason: 'the navigation entry is "Agents", and the path skips choosing the agent whose page holds its activity',
  },
  {
    file: 'docs/DEMO_SCRIPT_ECHOLEAK.md',
    line: 238,
    path: 'Agent → Violations tab',
    reason: 'the navigation entry is "Agents"; Violations is a tab of Security, or the agent page reached through Agents',
  },
  {
    file: 'docs/DEMO_SCRIPT_ECHOLEAK.md',
    line: 246,
    path: 'Administration → Alerts',
    reason: 'the navigation has no Administration entry; Alerts is a tab of Security',
  },
  {
    file: 'docs/api/direct-api-usage.md',
    line: 23,
    path: 'Settings → API Keys',
    reason: 'the navigation has no Settings entry; API keys are under Developers, then Credentials',
  },
  {
    file: 'docs/api/direct-api-usage.md',
    line: 760,
    path: 'Settings → API Keys',
    reason: 'the navigation has no Settings entry; API keys are under Developers, then Credentials',
  },
  {
    file: 'docs/integrations/mcp.md',
    line: 492,
    path: 'Dashboard notification → Admin reviews the alert',
    reason: 'a numbered flow of events the rule collects because the line names the dashboard, not a menu path',
  },
  {
    file: 'docs/quick-start.md',
    line: 628,
    path: 'Agents → your agent → its activity',
    reason: '"its activity" is prose; the agent page labels that section "Recent activity"',
  },
  {
    file: 'docs/tutorials/README.md',
    line: 75,
    path: 'Dashboard Walkthrough → Navigate UI and manage agents visually',
    reason: 'a tutorial link and what it teaches, collected because the line names the dashboard, not a menu path',
  },
  {
    file: 'docs/tutorials/dashboard-walkthrough.md',
    line: 95,
    path: 'Agents → Click agent → Verify',
    reason: '"Click agent" is an instruction, not a name the dashboard shows',
  },
  {
    file: 'docs/tutorials/sdk-quickstart.md',
    line: 147,
    path: 'Agents → See your registered agent with trust score',
    reason: 'a description of what the Agents page shows, written after an arrow, not a menu name',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const WEB = 'apps/web';
const SIDEBAR = `${WEB}/components/sidebar.tsx`;
const MOBILE_TAB_BAR = `${WEB}/components/mobile-tab-bar.tsx`;
const LITERAL_DIRS = [`${WEB}/app`, `${WEB}/components`];

// ---------------------------------------------------------------- the repository

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

/** README.md and every tracked Markdown file under docs/. */
function markdownFiles(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', 'README.md', 'docs/*.md'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)))
    .sort();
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

/** The README's two wordings: "under X in the dashboard" and "(dashboard: A, then B, C)". */
function readmeInstructions(text: string): string[][] {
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
    const instructions = file === 'README.md' ? readmeInstructions(text) : [];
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
const keyOf = (file: string, path: string) => `${file}\0${path}`;

/** The failing paths the list does not hold, and the listed gaps that no longer fail. */
function check(app: WebApp, found: NavPath[], gaps: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const listed = new Set(gaps.map((g) => keyOf(g.file, g.path)));
  const failing = new Set<string>();
  const unlisted: string[] = [];
  for (const p of found) {
    const missing = missingName(app, p);
    if (missing === null) continue;
    failing.add(keyOf(p.file, joined(p)));
    if (!listed.has(keyOf(p.file, joined(p)))) {
      const where = missing === p.names[0] ? 'is not a navigation label' : 'is not a text literal of the web app';
      unlisted.push(`${p.file}:${p.line} "${joined(p)}": "${missing}" ${where}`);
    }
  }
  const stale = gaps
    .filter((g) => !failing.has(keyOf(g.file, g.path)))
    .map((g) => `${g.file}:${g.line} "${g.path}"`);
  return { unlisted, stale };
}

// ---------------------------------------------------------------- tests

describe('dashboard menu names in the README and docs', () => {
  const app = realWebApp();
  const found = markdownFiles().flatMap((f) => navigationPaths(f, read(f), app.labels));

  it('reads the navigation labels from the sidebar and the mobile tab bar', () => {
    expect(app.labelList).toEqual(expect.arrayContaining(['Overview', 'Agents', 'Security', 'Developers', 'Menu']));
    expect(app.sourceCount).toBeGreaterThan(50);
    expect(app.literals.has('policies')).toBe(true);
  });

  it("collects the README's two dashboard instructions", () => {
    const readme = found.filter((p) => p.file === 'README.md').map(joined);
    expect(readme).toContain('Agents');
    expect(readme).toContain('Security → Policies → Global Enforcement Mode: Strict');
    expect(found.length).toBeGreaterThan(10);
  });

  it('finds every name a path names in the web app, apart from the listed gaps', () => {
    const { unlisted, stale } = check(app, found, KNOWN_GAPS);
    for (const s of stale) {
      console.warn(`docs-navigation-labels: listed gap no longer fails, remove it from KNOWN_GAPS: ${s}`);
    }
    expect(unlisted).toEqual([]);
  });

  it('gives every listed gap a file, a line, a path and a one-line reason, once', () => {
    for (const g of KNOWN_GAPS) {
      expect(g.file).toMatch(/\.md$/);
      expect(g.line).toBeGreaterThan(0);
      expect(g.path.trim()).not.toBe('');
      expect(g.reason.trim()).not.toBe('');
      expect(g.reason).not.toContain('\n');
    }
    expect(new Set(KNOWN_GAPS.map((g) => `${g.line}\0${keyOf(g.file, g.path)}`)).size).toBe(KNOWN_GAPS.length);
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
    ]);
    const readme = 'Strict mode (dashboard: Security, then Policies, Global Enforcement Mode: Strict); an admin verifies it under Agents in the dashboard.';
    expect(navigationPaths('README.md', readme, labels).map(joined)).toEqual([
      'Agents',
      'Security → Policies → Global Enforcement Mode: Strict',
    ]);
  });

  it('fails an unlisted path whose name the web app does not show, and only warns on a stale entry', () => {
    const synthetic = webAppFrom(
      ['Agents', 'Security'],
      ['const t = [{ name: "Policies" }];', '<h3>Global Enforcement Mode</h3>{x ? "STRICT" : "MONITORING"}<b>Violations</b>'],
    );
    const ok: NavPath = { file: 'x.md', line: 1, names: ['Security', 'Policies', 'Global Enforcement Mode: Strict'] };
    const records: NavPath = { file: 'x.md', line: 2, names: ['Agents', 'weather-agent', 'Violations tab'] };
    const renamed: NavPath = { file: 'x.md', line: 3, names: ['Settings', 'Policies'] };
    const missing: NavPath = { file: 'x.md', line: 4, names: ['Security', 'Rules'] };
    expect(check(synthetic, [ok, records], []).unlisted).toEqual([]);
    expect(check(synthetic, [renamed, missing], []).unlisted).toEqual([
      'x.md:3 "Settings → Policies": "Settings" is not a navigation label',
      'x.md:4 "Security → Rules": "Rules" is not a text literal of the web app',
    ]);
    const listed: Gap = { file: 'x.md', line: 9, path: 'Security → Rules', reason: 'listed' };
    expect(check(synthetic, [missing], [listed])).toEqual({ unlisted: [], stale: [] });
    expect(check(synthetic, [ok], [listed])).toEqual({ unlisted: [], stale: ['x.md:9 "Security → Rules"'] });
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      for (const s of check(synthetic, [ok], [listed]).stale) console.warn(s);
      expect(warn).toHaveBeenCalledTimes(1);
    } finally {
      warn.mockRestore();
    }
  });
});
