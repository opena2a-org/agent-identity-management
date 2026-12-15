import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * The dashboard menu names the SDKs' and the backend's own messages send a user
 * to are names the web app shows.
 *
 * tests/docs-navigation-labels.test.ts, tests/examples-md-dashboard-menu-names.test.ts
 * and tests/docs-root-menu-names.test.ts hold the Markdown to this. The product
 * sends users through the dashboard too: a denial ends "grant it to this agent
 * in the AIM dashboard under Agents", a rejected token says where to download a
 * fresh SDK. A user who has just been refused and is sent to a menu entry that
 * is not there has nowhere to go. This test carries the Markdown tests' rules
 * to the string literals of the source; the web app's reader and the matching
 * are repeated here from tests/docs-root-menu-names.test.ts (that file exports
 * nothing, and importing a test file would run its tests a second time).
 *
 * Sources: the non-test source files (.py, .ts, .java, .go) found by walking
 * sdk/python, sdk/typescript/src, sdk/java/src/main and apps/backend on disk.
 * Test files (tests/ and test/ folders, __tests__, test_*.py, *_test.py,
 * conftest.py, *.test.ts, *.spec.ts, *_test.go), testdata, node_modules,
 * virtualenvs, caches, *.egg-info, hidden folders and build output folders are
 * left out. The test fails when it finds none.
 *
 * Messages. Each file is read as text by a small lexer of its language that
 * skips comments and yields its string literals (Python's prefixed, triple
 * quoted and f-strings, Java's text blocks, Go's raw strings, TypeScript's
 * templates, whose substitutions become "{…}"). A Python string that stands as
 * a statement of its own (a docstring) is documentation, like a comment, and
 * is left out. Literals joined only by white space (Python's implicit
 * concatenation), "+" or a line continuation are one message. A message is read
 * line by line.
 *
 * Collection rule, per line of a message. The wordings "under X in the
 * dashboard", "dashboard under X" (the path X), "(dashboard: A, then B)" and
 * "dashboard (A, B)" (the path A → B, two names or more) are read first; a line
 * that holds one is read for nothing else. Otherwise a navigation path is two
 * or more names joined by "→", "->", " > " or ", then ", as the Markdown tests
 * collect it: the first name is the longest run of trailing words before the
 * first joint that is a navigation label, or else the words after the last
 * "(", ":", "." or "to", "at", "under", "in", "open"; a first name that is a
 * place (the word "dashboard" or a URL) is dropped and the path is what follows
 * it, which here may be one name ("via Dashboard > X"). A later name is its
 * segment, a quoted name taken whole, cut at the first "(", ")", ",", ".", ";",
 * ":", "!" or "?". The path is collected when its line speaks of the dashboard,
 * the sidebar or a menu, tells the user to go somewhere ("go to", "navigate
 * to", "click", "open") or starts with a navigation label, and when its first
 * name starts with a capital letter (a menu name; "delete it, then run …" is a
 * sequence of steps).
 *
 * Navigation labels are the `name` fields of the entries the sidebar
 * (apps/web/components/sidebar.tsx) renders, read from the module it imports
 * `navigationBase` from, and the tab names and button text of the mobile tab bar
 * (apps/web/components/mobile-tab-bar.tsx). Text literals are the string
 * literals and JSX text of the web app's source under apps/web/app and
 * apps/web/components (test files left out), plus the module the sidebar
 * imports its hub tabs (`HUB_TABS`) from. Names compare without regard to case
 * or runs of white space.
 *
 * A path holds when its first name is a navigation label and every later name
 * is a text literal. A later name also holds when it is "A: B" with A and B
 * each a text literal, when it ends in "tab", "page", "section", "button" or
 * "menu" and the rest is a text literal, or when it stands for a record the
 * dashboard lists rather than a label: a lower-case hyphenated name, a
 * <placeholder>, or a name that starts with "your ".
 *
 * A path that does not hold is a gap. The gaps found when this test was added
 * are listed in KNOWN_GAPS, each with its source file, the line its message
 * starts on, the message's path, the name the web app does not show and one
 * line of reason; neither the messages nor the web app are changed here. The
 * test fails on a gap that is not listed, and on a listed gap that is no longer
 * one, so the list can only shrink. Files are only read: no program runs, no
 * Python, Java, Go, Docker, server, browser or network.
 */

/** A navigation path a message names that does not hold today, kept until it is mended. */
interface Gap {
  /** The source file, relative to the repository's root. */
  file: string;
  /** The line the message started on when the entry was written (for the reader; entries match by file, path and name). */
  line: number;
  /** The path's names joined by " → ", as the test collects them. */
  path: string;
  /** The name of the path the web app does not show. */
  name: string;
  /** Why it does not hold, in one line. */
  reason: string;
}

/** Navigation paths that do not hold today; remove an entry when its message is mended. */
const SETTINGS_REASON =
  'the sidebar has no Settings entry (it ships Organization until an OSS settings page exists); SDK downloads sit under Developers → SDK & docs';

const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java',
    line: 67,
    path: 'Settings → SDK Downloads',
    name: 'Settings',
    reason: SETTINGS_REASON,
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java',
    line: 404,
    path: 'Settings → SDK Downloads',
    name: 'Settings',
    reason: SETTINGS_REASON,
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java',
    line: 425,
    path: 'Settings → SDK Downloads',
    name: 'Settings',
    reason: SETTINGS_REASON,
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java',
    line: 875,
    path: 'Settings → SDK Downloads',
    name: 'Settings',
    reason: SETTINGS_REASON,
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java',
    line: 910,
    path: 'Settings → SDK Downloads',
    name: 'Settings',
    reason: SETTINGS_REASON,
  },
  {
    file: 'sdk/python/aim_sdk/client.py',
    line: 5684,
    path: 'API keys',
    name: 'API keys',
    reason: 'API keys is a section of Developers → Credentials, not a sidebar entry; the message names it as if it were',
  },
  {
    file: 'sdk/python/aim_sdk/demo.py',
    line: 628,
    path: 'Security Policies',
    name: 'Security Policies',
    reason: 'the sidebar has Security, whose tab is Policies; no entry is named Security Policies',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const WEB = 'apps/web';
const SIDEBAR = `${WEB}/components/sidebar.tsx`;
const MOBILE_TAB_BAR = `${WEB}/components/mobile-tab-bar.tsx`;
const LITERAL_DIRS = [`${WEB}/app`, `${WEB}/components`];
const SOURCE_ROOTS = ['sdk/python', 'sdk/typescript/src', 'sdk/java/src/main', 'apps/backend'];

// ---------------------------------------------------------------- the repository

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

/** Folders of installed packages, build output, caches and test data, at any depth. */
const LEFT_OUT_DIR =
  /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv|testdata|tests?|__tests__|__pycache__|[^/]*\.egg-info|\.[^/]+)\//;
/** Test files by name. */
const TEST_FILE = /(^|\/)(test_[^/]*\.py|[^/]*_test\.py|conftest\.py|[^/]*\.(test|spec)\.ts|[^/]*_test\.go)$/;

type Lang = 'py' | 'ts' | 'java' | 'go';

function langOf(path: string): Lang | null {
  const m = /\.(py|ts|java|go)$/.exec(path);
  if (!m || path.endsWith('.d.ts')) return null;
  return m[1] as Lang;
}

/** Which of the given repository paths this test reads: non-test source under the four roots. */
function inScope(paths: string[]): string[] {
  return paths
    .filter(
      (p) =>
        SOURCE_ROOTS.some((root) => p.startsWith(`${root}/`)) &&
        langOf(p) !== null &&
        !LEFT_OUT_DIR.test(p) &&
        !TEST_FILE.test(p),
    )
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

/**
 * The source files this test reads, found by walking the four roots on disk.
 * Left-out folders (see LEFT_OUT_DIR) are not entered, so a local virtualenv,
 * cache or build output is never read; symbolic links are not followed.
 */
function sourceFiles(): string[] {
  const out: string[] = [];
  const walk = (rel: string) => {
    for (const entry of readdirSync(join(REPO_ROOT, rel), { withFileTypes: true })) {
      const next = `${rel}/${entry.name}`;
      if (entry.isDirectory()) {
        if (!LEFT_OUT_DIR.test(`${next}/`)) walk(next);
      } else if (entry.isFile()) {
        out.push(next);
      }
    }
  };
  for (const root of SOURCE_ROOTS) {
    if (existsSync(join(REPO_ROOT, root))) walk(root);
  }
  return inScope(out);
}

/** Every source file under a folder of the web app, test files left out. */
function webFilesUnder(dir: string): string[] {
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
 * The string literals of a web app source text: each kind of quote scanned on
 * its own, so an apostrophe in JSX text or a template that spans lines cannot
 * swallow a literal of another kind (templates are taken without substitutions).
 */
function webStringLiterals(source: string): string[] {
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
  for (const s of sources) for (const t of [...webStringLiterals(s), ...jsxTexts(s)]) literals.add(norm(t));
  return { labels: new Set(labels.map(norm)), literals };
}

function realWebApp(): WebApp & { labelList: string[]; sourceCount: number } {
  const sidebar = read(SIDEBAR);
  const mobileTabBar = read(MOBILE_TAB_BAR);
  const navigationModule = read(importedModule(sidebar, 'navigationBase', SIDEBAR));
  const hubTabsModule = importedModule(sidebar, 'HUB_TABS', SIDEBAR);
  const labelList = navigationLabels(mobileTabBar, navigationModule);
  const files = [...LITERAL_DIRS.flatMap(webFilesUnder), hubTabsModule];
  return { ...webAppFrom(labelList, files.map(read)), labelList, sourceCount: files.length };
}

// ---------------------------------------------------------------- the source's messages

/** One string literal of a source file. */
interface Literal {
  /** The line it starts on. */
  line: number;
  /** Its text, common escapes decoded. */
  text: string;
  /** Whether it joins the literal before it into one message. */
  joins: boolean;
}

/** One message: adjacent literals joined. */
interface Message {
  line: number;
  text: string;
}

function decode(raw: string): string {
  return raw.replace(/\\(?:\r?\n|(.))/g, (_whole, c: string | undefined) => {
    if (c === undefined) return '';
    if (c === 'n') return '\n';
    if (c === 't') return '\t';
    return c;
  });
}

/**
 * The string literals of a source file, comments skipped. A literal joins the
 * one before it when only white space, "+" or a line continuation (and, in
 * Python, a string prefix) stand between them outside comments.
 */
function literalsOf(source: string, lang: Lang): Literal[] {
  const out: Literal[] = [];
  let i = 0;
  let line = 1;
  let gap = '';
  let broken = true;
  let depth = 0;
  const n = source.length;

  const advance = (to: number) => {
    for (let k = i; k < to && k < n; k += 1) if (source[k] === '\n') line += 1;
    i = to;
  };
  const push = (startLine: number, text: string, standalone: boolean) => {
    if (standalone) {
      broken = true;
      gap = '';
      return;
    }
    const between = lang === 'py' ? gap.replace(/(?<![A-Za-z0-9_])[rRbBuUfF]{1,2}$/, '') : gap;
    const joins = !broken && /^[\s+\\]*$/.test(between);
    out.push({ line: startLine, text, joins });
    broken = false;
    gap = '';
  };
  /** The end of a quoted literal opened at `from` by `quote`, escapes honored; single-line unless `multiline`. */
  const closeAt = (from: number, quote: string, escapes: boolean, multiline: boolean): number => {
    let k = from;
    while (k < n) {
      if (escapes && source[k] === '\\') {
        k += 2;
        continue;
      }
      if (source.startsWith(quote, k)) return k;
      if (!multiline && source[k] === '\n') return k;
      k += 1;
    }
    return n;
  };
  const prevSignificant = (): string => {
    const t = gap.replace(/\s+$/, '');
    if (t.length > 0) return t[t.length - 1];
    return broken ? '' : '"';
  };

  /** Lexes code until the end, or until the "}" that closes a template substitution. */
  const code = (inSubstitution: boolean) => {
    let braces = 0;
    while (i < n) {
      const c = source[i];
      const next = source[i + 1];
      // comments
      if (lang === 'py' ? c === '#' : c === '/' && next === '/') {
        const end = source.indexOf('\n', i);
        advance(end < 0 ? n : end);
        continue;
      }
      if (lang !== 'py' && c === '/' && next === '*') {
        const end = source.indexOf('*/', i + 2);
        advance(end < 0 ? n : end + 2);
        gap += ' ';
        continue;
      }
      // TypeScript regular expression literals
      if (lang === 'ts' && c === '/') {
        const before = prevSignificant();
        const word = /([A-Za-z_$]+)\s*$/.exec(gap)?.[1];
        if (before === '' || '(,=:[!&|?{};+-*%<>~^'.includes(before) || word === 'return' || word === 'typeof') {
          let k = i + 1;
          let inClass = false;
          while (k < n && source[k] !== '\n') {
            if (source[k] === '\\') k += 2;
            else if (source[k] === '[') (inClass = true), (k += 1);
            else if (source[k] === ']') (inClass = false), (k += 1);
            else if (source[k] === '/' && !inClass) break;
            else k += 1;
          }
          advance(k + 1);
          gap += 'r';
          continue;
        }
      }
      // strings
      if (c === '"' || c === "'" || c === '`') {
        const startLine = line;
        if (lang === 'py') {
          const triple = source.startsWith(c.repeat(3), i);
          const prefix = /(?<![A-Za-z0-9_])[rRbBuUfF]{1,2}$/.exec(gap)?.[0] ?? '';
          const raw = /r/i.test(prefix);
          const lineStart = source.lastIndexOf('\n', i - 1) + 1;
          const before = source.slice(lineStart, i - prefix.length);
          const standalone = triple && depth === 0 && before.trim() === '' && !/\\\s*$/.test(gap);
          const quote = triple ? c.repeat(3) : c;
          const start = i + quote.length;
          const end = closeAt(start, quote, true, triple);
          const body = source.slice(start, end);
          advance(Math.min(end + quote.length, n));
          push(startLine, raw ? body : decode(body), standalone);
          continue;
        }
        if (c === "'" && lang !== 'ts') {
          // a Java char or a Go rune: not a message
          const end = closeAt(i + 1, "'", true, false);
          advance(end + 1);
          gap += 'c';
          continue;
        }
        if (lang === 'java' && source.startsWith('"""', i)) {
          const end = closeAt(i + 3, '"""', true, true);
          const body = source.slice(i + 3, end).replace(/^[^\n]*\n/, '');
          advance(end + 3);
          const lines = body.split('\n');
          const indent = Math.min(
            ...lines.filter((l) => l.trim() !== '').map((l) => /^[ \t]*/.exec(l)?.[0].length ?? 0),
          );
          push(startLine, decode(lines.map((l) => l.slice(Number.isFinite(indent) ? indent : 0)).join('\n')), false);
          continue;
        }
        if (c === '`' && lang === 'go') {
          const end = closeAt(i + 1, '`', false, true);
          const body = source.slice(i + 1, end);
          advance(end + 1);
          push(startLine, body, false);
          continue;
        }
        if (c === '`' && lang === 'ts') {
          let text = '';
          i += 1;
          while (i < n && source[i] !== '`') {
            if (source[i] === '\\') {
              text += source.slice(i, i + 2);
              advance(i + 2);
            } else if (source.startsWith('${', i)) {
              advance(i + 2);
              const savedGap = gap;
              const savedBroken = broken;
              broken = true;
              gap = '';
              code(true);
              gap = savedGap;
              broken = savedBroken;
              advance(i + 1);
              text += '{…}';
            } else {
              text += source[i];
              advance(i + 1);
            }
          }
          advance(i + 1);
          push(startLine, decode(text), false);
          continue;
        }
        const end = closeAt(i + 1, c, true, false);
        const body = source.slice(i + 1, end);
        advance(end + 1);
        push(startLine, decode(body), false);
        continue;
      }
      if (c === '(' || c === '[' || c === '{') {
        depth += 1;
        braces += 1;
      } else if (c === ')' || c === ']' || c === '}') {
        depth = Math.max(0, depth - 1);
        if (inSubstitution && c === '}' && braces === 0) return;
        braces -= 1;
      }
      gap += c;
      advance(i + 1);
    }
  };
  code(false);
  return out;
}

/** The messages of a source file: adjacent literals joined. */
function messagesOf(source: string, lang: Lang): Message[] {
  const out: Message[] = [];
  for (const lit of literalsOf(source, lang)) {
    const last = out[out.length - 1];
    if (lit.joins && last) last.text += lit.text;
    else out.push({ line: lit.line, text: lit.text });
  }
  return out;
}

// ---------------------------------------------------------------- the paths

/** One navigation path a message names. */
interface NavPath {
  file: string;
  line: number;
  names: string[];
}

const JOINT = /\s*(?:→|->|\s>\s|,\s+then\s+)\s*/;
const SPEAKS_OF_NAVIGATION = /(?<![/\w-])dashboard\b|\bsidebar\b|\bmenus?\b|\b(?:go to|navigate to|click|open)\b/i;
const TRIM = /^[\s"'“”‘’*_`]+|[\s"'“”‘’*_`]+$/g;

const unquote = (s: string) => s.replace(TRIM, '');

/** One line with a list marker dropped. */
function plainLine(text: string): string {
  return text.replace(/^\s*(?:[-*+•]|\d+[.)])\s+/, '');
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
    const candidate = unquote(words.slice(i).join(' ').replace(/^[([:]+/, ''));
    if (labels.has(norm(candidate))) return candidate;
  }
  const afterPunct = segment.split(/[(),:.;]\s*/).pop() ?? segment;
  const name = unquote(afterPunct.split(/\b(?:to|at|under|in|open|Open|via)\s+/).pop() ?? afterPunct);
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

const MENU_NAME = /^[A-Z0-9]/;

/** The navigation path one line of a message names by joints, or null. */
function pathIn(line: string, labels: Set<string>): string[] | null {
  let parts = plainLine(line).split(JOINT);
  if (parts.length < 2) return null;
  const placed = isPlace(parts[0]);
  if (placed) parts = parts.slice(1);
  let names: string[];
  if (placed && parts.length === 1) {
    names = [laterName(parts[0])];
  } else {
    if (parts.length < 2) return null;
    const first = firstName(parts[0], labels);
    if (first === null) return null;
    names = [first, ...parts.slice(1).map(laterName)];
  }
  if (names.some((n) => n === '') || !MENU_NAME.test(names[0])) return null;
  if (!SPEAKS_OF_NAVIGATION.test(line) && !labels.has(norm(names[0]))) return null;
  return names;
}

const splitNames = (list: string) =>
  list
    .split(/,\s+(?:then\s+)?|\s*(?:→|->)\s*|\s>\s/)
    .map((s) => unquote(s.trim()))
    .filter((s) => s !== '');

/** The wordings that name a dashboard place outright: "under X in the dashboard", "dashboard under X", "(dashboard: A, then B)", "dashboard (A, B)". */
function dashboardInstructions(line: string): string[][] {
  const out: string[][] = [];
  const under = /\bunder ([A-Z][\w &]*?) in the dashboard\b/.exec(line);
  if (under) out.push([under[1]]);
  const underAfter = /\bdashboard,? under ([A-Z][^.,;:!?()]*?)(?=[.,;:!?()]|\s+(?:and|to|for|if|when)\s|$)/.exec(line);
  if (underAfter) out.push(splitNames(underAfter[1]));
  const colon = /\(dashboard: ([^)]+)\)/i.exec(line);
  if (colon) out.push(splitNames(colon[1]));
  const paren = /\bdashboard \(([^)]+)\)/i.exec(line);
  if (paren) {
    const names = splitNames(paren[1]);
    if (names.length >= 2 && names.every((n) => MENU_NAME.test(n))) out.push(names);
  }
  return out;
}

/** The navigation paths a source file's messages name. */
function navigationPaths(file: string, source: string, lang: Lang, labels: Set<string>): NavPath[] {
  const out: NavPath[] = [];
  for (const message of messagesOf(source, lang)) {
    for (const text of message.text.split(/\r?\n/)) {
      const instructions = dashboardInstructions(text);
      for (const names of instructions) out.push({ file, line: message.line, names });
      if (instructions.length > 0) continue;
      const names = pathIn(text, labels);
      if (names) out.push({ file, line: message.line, names });
    }
  }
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
 * file needs two entries, so each occurrence is held by one.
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

describe("dashboard menu names in the SDKs' and the backend's messages", () => {
  const app = realWebApp();
  const files = sourceFiles();
  const found = files.flatMap((f) => navigationPaths(f, read(f), langOf(f) as Lang, app.labels));

  it('reads the navigation labels from the sidebar and the mobile tab bar', () => {
    expect(app.labelList).toEqual(expect.arrayContaining(['Overview', 'Agents', 'Security', 'Developers', 'Menu']));
    expect(app.sourceCount).toBeGreaterThan(50);
    expect(app.literals.has('policies')).toBe(true);
  });

  it('finds menu names the messages send a user to', () => {
    expect(found.length).toBeGreaterThan(0);
    expect(found.some((p) => missingName(app, p) === null)).toBe(true);
    // The denial the README quotes: "grant it to this agent in the AIM dashboard under Agents".
    expect(found.some((p) => p.file === 'sdk/python/aim_sdk/enforcement.py' && joined(p) === 'Agents')).toBe(true);
    expect(
      found.some(
        (p) => p.file === 'apps/backend/internal/interfaces/http/handlers/agent_handler.go' && joined(p) === 'Developers → Credentials',
      ),
    ).toBe(true);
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

  it('only reads files: it imports no module that starts a program', () => {
    const own = readFileSync(__filename, 'utf8');
    const startsPrograms = /\b(?:from\s*|require\(\s*|import\(\s*)['"](?:node:)?(?:child_process|worker_threads|cluster)['"]/;
    expect(startsPrograms.exec(own)).toBeNull();
  });

  it('reads the non-test source under the SDKs and the backend, test files and test data left out', () => {
    for (const lang of ['py', 'ts', 'java', 'go']) {
      expect(files.some((f) => langOf(f) === lang)).toBe(true);
    }
    for (const f of ['sdk/python/aim_sdk/enforcement.py', 'sdk/typescript/src/cli/init.ts']) expect(files).toContain(f);
    expect(
      inScope([
        'sdk/python/aim_sdk/client.py',
        'sdk/python/tests/test_client.py',
        'sdk/python/aim_sdk/test_x.py',
        'sdk/python/conftest.py',
        'sdk/typescript/src/client/AIMClient.ts',
        'sdk/typescript/src/client/AIMClient.test.ts',
        'sdk/typescript/src/types.d.ts',
        'sdk/typescript/tests/x.test.ts',
        'sdk/java/src/main/java/A.java',
        'sdk/java/src/test/java/ATest.java',
        'apps/backend/cmd/server/main.go',
        'apps/backend/cmd/server/main_test.go',
        'apps/backend/testdata/x.go',
        'sdk/python/.venv/lib/python3.12/site-packages/x/y.py',
        'sdk/python/aim_sdk/__pycache__/client.py',
        'sdk/python/aim_sdk.egg-info/x.py',
        'sdk/python/build/lib/aim_sdk/client.py',
        'apps/backend/internal/infrastructure/email/templates/welcome.html',
        'apps/web/app/page.tsx',
        'examples/a.py',
      ]),
    ).toEqual([
      'apps/backend/cmd/server/main.go',
      'sdk/java/src/main/java/A.java',
      'sdk/python/aim_sdk/client.py',
      'sdk/typescript/src/client/AIMClient.ts',
    ]);
  });

  it('reads string literals, joining adjacent ones and leaving out comments and Python docstrings', () => {
    const py = [
      'def f():',
      '    """Docstring (dashboard: Ignored, then Away)."""',
      '    # a comment: Developers → Nowhere',
      '    raise X(',
      '        f"Grant it in the AIM dashboard "',
      "        f'under Agents. Then {x}.'",
      '    )',
      '    print(r"a\\n" "b")',
      '    print("c")',
    ].join('\n');
    expect(messagesOf(py, 'py')).toEqual([
      { line: 5, text: 'Grant it in the AIM dashboard under Agents. Then {x}.' },
      { line: 8, text: 'a\\nb' },
      { line: 9, text: 'c' },
    ]);
    const java = ['// "not this"', 'String s = "A, " + \'c\' + "B" + /* x */ "C";', 'String t = """', '    one', '      two', '    """;'].join('\n');
    expect(messagesOf(java, 'java').map((m) => m.text)).toEqual(['A, ', 'BC', 'one\n  two\n']);
    const go = ['x := "a\\tb" + `raw\\n', 'more` // "c"', "r := 'q'"].join('\n');
    expect(messagesOf(go, 'go').map((m) => m.text)).toEqual(['a\tbraw\\n\nmore']);
    const ts = ["const r = /\"[a-z]'/g;", 'const t = `go ${f("in")} on`;', "err('x' + 'y');"].join('\n');
    expect(messagesOf(ts, 'ts').map((m) => m.text)).toEqual(['in', 'go {…} on', 'xy']);
  });

  it('collects paths by the rule and leaves out steps, places and prose arrows', () => {
    const labels = new Set(['agents', 'security', 'developers']);
    const lines = [
      'To permit this capability, grant it to this agent in the AIM dashboard under Agents. If not, check', // 1
      'Download a fresh SDK from your AIM dashboard (Developers, then SDK & docs), or sign in', // 2
      'You can create one manually from Developers → Credentials.', // 3
      'a key from POST /api/v1/api-keys (dashboard: API keys). A revoked key', // 4
      'Re-download from AIM dashboard (Settings -> SDK Downloads).', // 5
      '  2. Go to Settings -> SDK Downloads', // 6
      'export AIM_STRICT_MODE=true or via Dashboard > Security Policies', // 7
      'delete it in the dashboard, then run aim-sdk init again', // 8
      'If the agent is listed in the dashboard, delete it, then run aim-sdk init again', // 9
      'Trust score updated: %.2f → %.2f', // 10
      'Download the SDK from the AIM dashboard (OAuth mode), or', // 11
      'Dashboard: %s/dashboard', // 12
      'Verify it under Agents in the dashboard.', // 13
    ];
    const source = lines.map((l) => JSON.stringify(l)).join(';\n');
    const got = navigationPaths('x.go', source, 'go', labels).map((p) => `${p.line} ${joined(p)}`);
    expect(got).toEqual([
      '1 Agents',
      '2 Developers → SDK & docs',
      '3 Developers → Credentials',
      '4 API keys',
      '5 Settings → SDK Downloads',
      '6 Settings → SDK Downloads',
      '7 Security Policies',
      '13 Agents',
    ]);
  });

  it('fails an unlisted gap and a listed entry that is no longer a gap', () => {
    const synthetic = webAppFrom(
      ['Agents', 'Security'],
      ['const t = [{ name: "Policies" }];', '<h3>Global Enforcement Mode</h3>{x ? "STRICT" : "MONITORING"}<b>Violations</b>'],
    );
    const ok: NavPath = { file: 'x.go', line: 1, names: ['Security', 'Policies', 'Global Enforcement Mode: Strict'] };
    const records: NavPath = { file: 'x.go', line: 2, names: ['Agents', 'weather-agent', 'Violations tab'] };
    const renamed: NavPath = { file: 'x.go', line: 3, names: ['Settings', 'Policies'] };
    const missing: NavPath = { file: 'x.go', line: 4, names: ['Security', 'Rules'] };
    expect(check(synthetic, [ok, records], [])).toEqual({ unlisted: [], stale: [] });
    expect(check(synthetic, [renamed, missing], []).unlisted).toEqual([
      'x.go:3 "Settings → Policies": "Settings" is not a navigation label',
      'x.go:4 "Security → Rules": "Rules" is not a text literal of the web app',
    ]);
    const listed: Gap = { file: 'x.go', line: 9, path: 'Security → Rules', name: 'Rules', reason: 'listed' };
    expect(check(synthetic, [missing], [listed])).toEqual({ unlisted: [], stale: [] });
    expect(check(synthetic, [ok], [listed])).toEqual({ unlisted: [], stale: ['x.go:9 "Security → Rules": "Rules"'] });
    expect(check(synthetic, [missing, { ...missing, line: 5 }], [listed]).unlisted).toEqual([
      'x.go:5 "Security → Rules": "Rules" is not a text literal of the web app',
    ]);
  });
});
