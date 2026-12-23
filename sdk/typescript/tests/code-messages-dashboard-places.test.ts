import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * The dashboard labels and pages that the backend's and the SDKs' own messages
 * name are ones the web app has.
 *
 * docs-navigation-labels.test.ts holds the README and the docs to this. The
 * product makes the same promise in its messages: a denial ends "grant it to
 * this agent in the AIM dashboard under Agents", and `aim-sdk login` opens the
 * dashboard's /device page. source-dashboard-menu-names.test.ts and
 * source-dashboard-addresses.test.ts each read part of those messages; this
 * test reads labels and paths together, with wider rules: a path joined to the
 * dashboard's address counts whatever its first segment is (/settings/sdk), and
 * so do a control the user is told to click, a "(X)" of one name and "the X
 * dashboard". Files are only read; no server is started.
 *
 * WHAT IS READ. The .go files of apps/backend, the .py files of sdk/python, the
 * .java files of sdk/java and the .ts files of sdk/typescript/src. Test files,
 * test data, scripts/ folders (helpers in neither the wheel nor the SDK
 * download), vendored folders, build output and files with a "Code generated
 * ... DO NOT EDIT" header are left out. A message is a string literal; literals joined by
 * "+" (in Python also by white space) are one message. Whatever is put in at
 * run time (an operand of "+", an f-string or template substitution, a printf
 * argument, a Go template field) stands in the message as {expression}.
 * Comments and Python docstrings are no messages. A message is read line by
 * line.
 *
 * RULE (a), LABELS. A name starts with a capital letter or stands in quotes. A
 * line tells the user to go to the names in:
 *
 *   1. what follows "dashboard": "dashboard under A", "dashboard: A, then B",
 *      "dashboard (A, B)", "dashboard > A". A parenthesis that ends in "mode"
 *      describes the dashboard ("OAuth mode") and names no place.
 *   2. "under A in the dashboard" (also in, on, at, from, via, open, to), and
 *      "the dashboard's A page".
 *   3. "the A dashboard" ("the AIM dashboard" is the dashboard itself), and
 *      "the A page", "tab", "section", "menu" or "screen" on a line that speaks
 *      of the dashboard.
 *   4. a chain "A → B", "A -> B", "A > B" or "A, then B" when the line speaks of
 *      the dashboard, a sidebar or a menu, when A is a navigation label, when
 *      "go to", "navigate to", "open", "click", "visit", "from", "under", "in",
 *      "at", "via" or "see" stands before A, or when the chain is the whole
 *      line. The dashboard or an address as the first link is dropped. A name
 *      with an underscore is an identifier ("AND expires_at > NOW()"), no label.
 *   5. "go to A" or "navigate to A".
 *   6. "click A", "press A" or "select A", when A is quoted or the line speaks
 *      of the dashboard. A is a control, not a place in the navigation.
 *
 * As in docs-navigation-labels.test.ts, whose reader of the web app is copied
 * here (it exports nothing), the first name of 1 to 5 must be a navigation
 * label: an entry of the sidebar, a tab of the mobile tab bar or, here also, a
 * hub tab. A later name, and the name of 6, must be a text literal of the web
 * app: a string literal or JSX text of apps/web/app, apps/web/components or the
 * hub tabs module. Case and runs of white space are ignored.
 *
 * RULE (b), PAGE PATHS. A path in a message is a web page's path when
 *
 *   1. it is joined to the dashboard's address: an expression named for the
 *      dashboard or the frontend ({dashboardUrl}/settings/sdk), or the origin
 *      http://localhost:3000 or https://aim.opena2a.org; or
 *   2. its first segment is a top folder of apps/web/app (or auth, dashboard or
 *      device, should that folder go) and it starts the message ("/device"), or
 *      is joined to any other address; or
 *   3. it is a /dashboard or /device path in a sentence, or any path the word
 *      "page" stands before; or
 *   4. it is joined to any address in a line that says "visit", "browse" or
 *      "open" before it ("visit: {.AIMURL}/docs").
 *
 * A path under /api is not a page, and neither is the argument of a route
 * registration or of a match on a request path (public.Post("/login", ...)). A
 * path has a page when a page file of apps/web/app matches it ([x] is any one
 * segment, a (group) folder adds none; query and fragment are ignored),
 * directly or through one redirect of apps/web/lib/redirects.ts.
 *
 * Mismatches of today are in KNOWN_GAPS; they are listed, not mended. The test
 * fails on a mismatch that is not listed and on an entry that is none any more.
 */

/** A message that names a place the dashboard does not have, kept until it is mended. */
interface Gap {
  /** The source file, relative to the repository's root. */
  file: string;
  /** The part of the message that names the place; what is put in at run time is written {expression}. */
  message: string;
  /** What the web app lacks: each label it does not show, or the path it has no page for. */
  missing: string[];
  /** Why, in one line. */
  reason: string;
}

const CLIENT_JAVA = 'sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java';
const CREDENTIALS_JAVA = 'sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java';
const COMPLIANCE_GO = 'apps/backend/internal/application/compliance_service.go';
const NO_SETTINGS = 'the navigation has no Settings entry and the web app no text SDK Downloads; the SDK is under Developers, then SDK & docs';

/** One entry for each message; remove it when the message, or the web app, is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: CLIENT_JAVA,
    message: 'download the SDK credentials from the AIM dashboard (Settings, SDK Downloads)',
    missing: ['Settings', 'SDK Downloads'],
    reason: NO_SETTINGS,
  },
  {
    file: CLIENT_JAVA,
    message: 'Download the SDK from your AIM dashboard (Settings -> SDK Downloads)',
    missing: ['Settings', 'SDK Downloads'],
    reason: NO_SETTINGS,
  },
  {
    file: CLIENT_JAVA,
    message: 'Re-download from AIM dashboard (Settings -> SDK Downloads)',
    missing: ['Settings', 'SDK Downloads'],
    reason: NO_SETTINGS,
  },
  {
    file: CREDENTIALS_JAVA, // printSdkCredentialsNotFoundError
    message: '2. Go to Settings -> SDK Downloads',
    missing: ['Settings', 'SDK Downloads'],
    reason: NO_SETTINGS,
  },
  {
    file: CREDENTIALS_JAVA, // printWrongCredentialTypeError
    message: '2. Go to Settings -> SDK Downloads',
    missing: ['Settings', 'SDK Downloads'],
    reason: NO_SETTINGS,
  },
  {
    file: 'sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java',
    message: 'Try downloading a fresh SDK from: {dashboardUrl}/settings/sdk',
    missing: ['/settings/sdk'],
    reason: 'apps/web/app has no settings folder; the SDK download page is /dashboard/sdk',
  },
  {
    file: 'sdk/python/aim_sdk/client.py',
    message: 'a key from POST /api/v1/api-keys (dashboard: API keys)',
    missing: ['API keys'],
    reason: 'no navigation entry or tab is called API keys; it is a section of the page under Developers, then Credentials',
  },
  {
    file: 'sdk/python/aim_sdk/demo.py',
    message: 'via Dashboard > Security Policies',
    missing: ['Security Policies'],
    reason: 'no navigation entry or tab is called Security Policies; the page is under Security, then Policies',
  },
  {
    file: COMPLIANCE_GO, // the first of the two checks that link to it
    message: '/dashboard/monitoring',
    missing: ['/dashboard/monitoring'],
    reason: 'the action link of a compliance check; apps/web/app/dashboard has no monitoring page',
  },
  {
    file: COMPLIANCE_GO, // the second
    message: '/dashboard/monitoring',
    missing: ['/dashboard/monitoring'],
    reason: 'the action link of a compliance check; apps/web/app/dashboard has no monitoring page',
  },
  {
    file: 'apps/backend/internal/sdkgen/python_generator.go',
    message: 'For complete documentation, visit: {.AIMURL}/docs',
    missing: ['/docs'],
    reason: 'the README of a generated agent SDK; neither the web app nor the backend serves a page at /docs',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const WEB = 'apps/web';
const APP_DIR = `${WEB}/app`;
const SIDEBAR = `${WEB}/components/sidebar.tsx`;
const MOBILE_TAB_BAR = `${WEB}/components/mobile-tab-bar.tsx`;
const REDIRECTS = `${WEB}/lib/redirects.ts`;

function read(path: string): string {
  return readFileSync(join(REPO_ROOT, path), 'utf8');
}

/** The files under a folder of the repository that a filter keeps; a folder is entered when the filter keeps "folder/". */
function filesUnder(dir: string, keep: (path: string) => boolean): string[] {
  const out: string[] = [];
  const walk = (rel: string) => {
    for (const entry of readdirSync(join(REPO_ROOT, rel), { withFileTypes: true })) {
      const next = `${rel}/${entry.name}`;
      if (entry.isDirectory() && keep(`${next}/`)) walk(next);
      else if (entry.isFile() && keep(next)) out.push(next);
    }
  };
  walk(dir);
  return out.sort();
}

// ---------------------------------------------------------------- the source files

type Lang = 'py' | 'ts' | 'java' | 'go';

const SOURCES: readonly { root: string; lang: Lang }[] = [
  { root: 'apps/backend', lang: 'go' },
  { root: 'sdk/python', lang: 'py' },
  { root: 'sdk/java', lang: 'java' },
  { root: 'sdk/typescript/src', lang: 'ts' },
];
const LEFT_OUT_DIR =
  /\/(?:node_modules|vendor|dist|build|out|coverage|target|venv|site-packages|testdata|tests?|__tests__|__pycache__|scripts|[^/]*\.egg-info|\.[^/]+)\/$/;
const LEFT_OUT_FILE =
  /\/(?:test_[^/]*\.py|[^/]*_test\.(?:py|go)|conftest\.py|[^/]*\.(?:test|spec|d)\.ts|[^/]*_pb2(?:_grpc)?\.py|[^/]*\.pb\.go)$/;
const GENERATED = /^(?:\/\/|#|\/\*) ?Code generated .*DO NOT EDIT/m;

const isShipped = (path: string, lang: Lang) =>
  path.endsWith('/') ? !LEFT_OUT_DIR.test(path) : path.endsWith(`.${lang}`) && !LEFT_OUT_FILE.test(path);

// ---------------------------------------------------------------- the messages

interface Literal {
  start: number;
  end: number;
  text: string;
}

/** One message; what is put in at run time stands in it as ⟦expression⟧. */
interface Message {
  line: number;
  text: string;
  /** The code just before the message. */
  before: string;
}

const decode = (raw: string) =>
  raw.replace(/\\(?:\r?\n|(.))/g, (_all, c?: string) => (c === undefined ? '' : c === 'n' ? '\n' : c === 't' ? '\t' : c));

/** The string literals of a source text, and the text with its comments blanked. */
function literalsOf(src: string, lang: Lang): { literals: Literal[]; code: string } {
  const literals: Literal[] = [];
  const comments: [number, number][] = [];
  const n = src.length;
  let depth = 0;
  const closing = (from: number, quote: string, escapes: boolean, multiline: boolean): number => {
    for (let k = from; k < n; k += 1) {
      if (escapes && src[k] === '\\') k += 1;
      else if (src.startsWith(quote, k)) return k;
      else if (!multiline && src[k] === '\n') return k;
    }
    return n;
  };
  /** Reads code from i to the end, or to the "}" that closes a template substitution, and returns where it stopped. */
  const scan = (from: number, inSubstitution: boolean): number => {
    let i = from;
    let braces = 0;
    let last = ''; // the last characters of code, a run of white space as one
    while (i < n) {
      const c = src[i];
      const lineComment = lang === 'py' ? c === '#' : src.startsWith('//', i);
      if (lineComment || (lang !== 'py' && src.startsWith('/*', i))) {
        const close = lineComment ? src.indexOf('\n', i) : src.indexOf('*/', i + 2);
        const end = close < 0 ? n : lineComment ? close : close + 2;
        comments.push([i, end]);
        i = end;
        continue;
      }
      if (lang === 'ts' && c === '/' && /(?:^|[(,=:[!&|?{};+*%<>~^-]|\breturn) ?$/.test(last)) {
        const regex = /^\/(?:\\.|\[(?:\\.|[^\]\\\n])*\]|[^/\\\n[])+\//.exec(src.slice(i, i + 2000));
        if (regex) {
          i += regex[0].length;
          last = 'r';
          continue;
        }
      }
      if (c === '"' || c === "'" || (c === '`' && (lang === 'go' || lang === 'ts'))) {
        if (c === "'" && (lang === 'go' || lang === 'java')) {
          i = closing(i + 1, "'", true, false) + 1; // one character, no message
          last = 'c';
          continue;
        }
        if (c === '`' && lang === 'ts') {
          let text = '';
          let k = i + 1;
          while (k < n && src[k] !== '`') {
            if (src.startsWith('${', k)) {
              const end = scan(k + 2, true);
              text += `⟦${src.slice(k + 2, end)}⟧`;
              k = end + 1;
            } else {
              const step = src[k] === '\\' ? 2 : 1;
              text += decode(src.slice(k, k + step));
              k += step;
            }
          }
          literals.push({ start: i, end: k + 1, text });
          i = k + 1;
          last = '"';
          continue;
        }
        const triple = lang !== 'go' && lang !== 'ts' && src.startsWith(c.repeat(3), i);
        const quote = triple ? c.repeat(3) : c;
        const prefix = lang === 'py' ? (/(?<!\w)[rbuf]{1,2}$/i.exec(src.slice(Math.max(0, i - 3), i))?.[0] ?? '') : '';
        const bodyAt = i + quote.length;
        const close = closing(bodyAt, quote, c !== '`', triple || c === '`');
        const end = Math.min(n, src.startsWith(quote, close) ? close + quote.length : close);
        const start = i - prefix.length;
        const lineAt = src.lastIndexOf('\n', start - 1) + 1;
        const isDocstring =
          lang === 'py' &&
          depth === 0 &&
          /^\s*$/.test(src.slice(lineAt, start)) &&
          !/\\\s*$/.test(src.slice(0, lineAt).slice(-4)) &&
          /^[ \t]*(?:#.*)?(?:\r?\n|$)/.test(src.slice(end, end + 200));
        let text = src.slice(bodyAt, close);
        if (c !== '`' && !/r/i.test(prefix)) text = decode(text);
        if (/f/i.test(prefix)) {
          text = text.replace(/\{\{|\}\}|\{([^{}]*(?:\{[^{}]*\}[^{}]*)*)\}/g, (all, expr?: string) => (expr === undefined ? all[0] : `⟦${expr}⟧`));
        }
        if (lang === 'go') text = text.replace(/\{\{-?\s*(\.[\w.]+)\s*-?\}\}/g, '⟦$1⟧');
        if (!isDocstring) literals.push({ start, end, text });
        i = end;
        last = '"';
        continue;
      }
      if ('([{'.includes(c)) {
        depth += 1;
        braces += 1;
      } else if (')]}'.includes(c)) {
        if (inSubstitution && c === '}' && braces === 0) return i;
        depth = Math.max(0, depth - 1);
        braces -= 1;
      }
      if (!/\s/.test(c)) last = (last + c).slice(-9);
      else if (last !== '' && !last.endsWith(' ')) last += ' ';
      i += 1;
    }
    return n;
  };
  scan(0, false);
  let code = '';
  let at = 0;
  for (const [from, to] of comments.sort((a, b) => a[0] - b[0])) {
    if (from < at) continue;
    code += src.slice(at, from) + src.slice(from, to).replace(/[^\n]/g, ' ');
    at = to;
  }
  return { literals: literals.sort((a, b) => a.start - b.start), code: code + src.slice(at) };
}

/** An operand of "+": a name, a field, an index or a call, parentheses nested once. */
const PARENS = String.raw`\((?:[^()]|\([^()]*\))*\)`;
const OPERAND = String.raw`(?:[\w.$]|\[[^\][]*\]|${PARENS})+`;
const OPERAND_BEFORE = new RegExp(String.raw`(?<![\w.$)\]])(${OPERAND})\s*\+\s*$`);
const OPERAND_AFTER = new RegExp(String.raw`^\s*\+\s*(${OPERAND})`);
const OPERAND_BETWEEN = new RegExp(String.raw`^\s*\+\s*(${OPERAND})\s*\+\s*$`);
const VERB = /%(?:%|n|[-+ #0]*\d*(?:\.\d+)?[a-zA-Z])/g;

/** The arguments that follow a format string: "…", a, b) or "…".formatted(a, b). */
function formatArguments(code: string, end: number): string[] {
  const head = /^\s*(?:,|\.formatted\()/.exec(code.slice(end, end + 40));
  if (!head) return [];
  const args = [''];
  let depth = 0;
  let quote = '';
  for (const c of code.slice(end + head[0].length, end + 2000)) {
    if (quote) quote = c === quote ? '' : quote;
    else if ('"\'`'.includes(c)) quote = c;
    else if ('([{'.includes(c)) depth += 1;
    else if (')]}'.includes(c)) depth -= 1;
    if (depth < 0) break;
    if (c === ',' && depth === 0 && !quote) args.push('');
    else args[args.length - 1] += c;
  }
  return args.map((a) => a.trim());
}

/** The messages of a source text, by the rule at the top of the file. */
function messagesOf(src: string, lang: Lang): Message[] {
  const { literals, code } = literalsOf(src, lang);
  const out: Message[] = [];
  let k = 0;
  let line = 1;
  let lineAt = 0;
  while (k < literals.length) {
    const first = literals[k];
    let { text, end } = first;
    k += 1;
    while (k < literals.length && literals[k].start >= end) {
      const gap = code.slice(end, literals[k].start);
      if (gap.length > 300) break;
      const operand = OPERAND_BETWEEN.exec(gap);
      if (operand) text += `⟦${operand[1]}⟧`;
      else if (!/^\s*\+\s*$/.test(gap) && !(lang === 'py' && /^[\s\\]*$/.test(gap))) break;
      text += literals[k].text;
      end = literals[k].end;
      k += 1;
    }
    const before = code.slice(Math.max(0, first.start - 200), first.start);
    const lead = /\+\s*$/.test(before) ? OPERAND_BEFORE.exec(before) : null;
    if (lead) text = `⟦${lead[1]}⟧${text}`;
    const tail = OPERAND_AFTER.exec(code.slice(end, end + 200));
    if (tail) text += `⟦${tail[1]}⟧`;
    if (/%/.test(text)) {
      const args = formatArguments(code, end);
      text = text.replace(VERB, (verb) => (verb === '%%' || verb === '%n' || args.length === 0 ? verb : `⟦${args.shift()}⟧`));
    }
    for (; lineAt < first.start; lineAt += 1) if (src[lineAt] === '\n') line += 1;
    out.push({ line, text, before });
  }
  return out;
}

// ---------------------------------------------------------------- the web app's text (from docs-navigation-labels.test.ts)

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

/** The text of the array or object a module exports under a name. */
function exportedValue(source: string, name: string, from: string): string {
  const start = source.search(new RegExp(`export\\s+const\\s+${name}\\b`));
  if (start < 0) throw new Error(`${from} no longer exports ${name}`);
  const length = source.slice(start).search(/\n[\]}];/);
  return source.slice(start, length < 0 ? undefined : start + length);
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

/** The string literals of a source text, each kind of quote scanned on its own. */
function stringLiterals(source: string): string[] {
  const out: string[] = [];
  for (const kind of [/"((?:[^"\\\n]|\\.)*)"/g, /'((?:[^'\\\n]|\\.)*)'/g, /`((?:[^`\\$]|\\.)*)`/g]) {
    for (const m of source.matchAll(kind)) out.push(m[1]);
  }
  return out;
}

/** What the web app has; the labels and the texts are normalized. */
interface WebApp {
  labels: Set<string>;
  texts: Set<string>;
  /** Its page files, relative to apps/web/app. */
  pages: string[];
  moves: { source: string; destination: string }[];
}

function realWebApp(): WebApp {
  const sidebar = read(SIDEBAR);
  const mobileTabBar = read(MOBILE_TAB_BAR);
  const navigation = importedModule(sidebar, 'navigationBase', SIDEBAR);
  const hubTabs = importedModule(sidebar, 'HUB_TABS', SIDEBAR);
  const labels = [
    ...nameFields(exportedValue(read(navigation), 'navigationBase', navigation)),
    ...nameFields(exportedValue(read(hubTabs), 'HUB_TABS', hubTabs)),
    ...nameFields(mobileTabBar),
    ...jsxTexts(mobileTabBar),
  ];
  const isSource = (p: string) =>
    p.endsWith('/') ? !/\/(?:node_modules|__tests__)\/$/.test(p) : /\.(?:tsx?|jsx?|mdx)$/.test(p) && !/\.(?:test|spec)\.[jt]sx?$/.test(p);
  const files = [...filesUnder(APP_DIR, isSource), ...filesUnder(`${WEB}/components`, isSource), hubTabs];
  const texts = files.map(read).flatMap((s) => [...stringLiterals(s), ...jsxTexts(s)]);
  return {
    labels: new Set(labels.map(norm)),
    texts: new Set(texts.map(norm)),
    pages: files.filter((f) => /\/page\.(?:tsx?|jsx?|mdx)$/.test(f)).map((f) => f.slice(APP_DIR.length + 1)),
    moves: [...read(REDIRECTS).matchAll(/source:\s*"([^"]+)",\s*destination:\s*"([^"]+)"/g)].map((m) => ({ source: m[1], destination: m[2] })),
  };
}

// ---------------------------------------------------------------- (a) labels

/** The names a stretch of a message sends the user through; `control` when it is one to click. */
interface Labels {
  names: string[];
  control: boolean;
}

const JOINT = /\s*(?:→|->)\s*|\s+>\s+|,?\s+then\s+/;
const NAME_START = /^["“'‘]?[A-Z]/;
const SPEAKS_OF_DASHBOARD = /(?<![/\w-])dashboard\b|\bsidebar\b|\bmenus?\b/i;
const KIND = '(?:page|tab|section|menu|screen)';
/** Words in capitals, as "JIT Requests" or "SDK & Docs". */
const CAPITALS = String.raw`[A-Z][\w-]*(?:\s+(?:&\s+)?[A-Z][\w-]*)*`;
const QUOTED = String.raw`"[^"]+"|“[^”]+”|'[^']+'|‘[^’]+’`;

/** Words that end a name when no label holds them. */
const AFTER_NAME = `(?:and|or|to|for|if|when|in|on|with|before|after|${KIND})`;

/**
 * The name a stretch starts with: a quoted one whole, else all up to a stop or
 * a word of AFTER_NAME, which a label of the web app may hold. "Security
 * Policies" is never cut to the label "Security".
 */
function nameAt(stretch: string, app: WebApp): string {
  const s = stretch.trim();
  const quoted = new RegExp(`^(?:${QUOTED})`).exec(s);
  if (quoted) return quoted[0].slice(1, -1).trim();
  const upToStop = s.split(/\s*[(),.;!?|⟦<"“]|:(?!\s+[A-Z])|\s+[-–—]+\s/)[0].trim();
  const ends = [...upToStop.matchAll(new RegExp(String.raw`\s+${AFTER_NAME}\b`, 'g'))].map((m) => m.index as number);
  const runs = [upToStop, ...ends.reverse().map((end) => upToStop.slice(0, end))];
  return runs.find((run) => app.labels.has(norm(run)) || app.texts.has(norm(run))) ?? runs[runs.length - 1];
}

/** The names of a list such as "A, then B", "A → B" or "A, B", up to the first that is no name. */
function namesIn(list: string, app: WebApp): string[] {
  const names: string[] = [];
  for (const part of list.split(new RegExp(`${JOINT.source}|,\\s+`))) {
    if (!NAME_START.test(part.trim())) break;
    names.push(nameAt(part, app));
    if (/[.;!?]\s/.test(part)) break; // the sentence ends in this part
  }
  return names;
}

/** The chain "A → B" of a line (4 of the rule), or none. */
function chainIn(line: string, app: WebApp): string[] {
  const parts = line.replace(/^\s*(?:[-*+•]|\d+[.)])\s+/, '').split(JOINT);
  if (parts.length < 2) return [];
  if (/dashboard["')\]]*$/i.test(parts[0]) || /(?:https?:\/\/\S*|⟦[^⟧]*(?:dashboard|url|origin)[^⟧]*⟧)$/i.test(parts[0])) return namesIn(parts.slice(1).join(' → '), app);
  // the first name ends its part: the longest run of last words that is a label and no word in capitals
  // stands before it, else what follows a stop or a preposition
  const words = parts[0].trim().split(/\s+/);
  const at = words.findIndex(
    (_w, i) =>
      app.labels.has(norm(words.slice(i).join(' ').replace(/^["“'‘([]+|["”'’]+$/g, ''))) &&
      (i === 0 || !/^[A-Z]\S*[^\s:.,;(]$/.test(words[i - 1]) || /^(?:Open|Click|Visit|From|Under|In|At|Via|See)$/.test(words[i - 1])),
  );
  const cut = /^(.*(?:[(:.,;]\s*|\b(?:go to|navigate to|open|click|visit|from|under|in|at|via|see)\s+(?:the\s+)?))(.*)$/i.exec(parts[0].trim());
  const first = (at >= 0 ? words.slice(at).join(' ') : cut ? cut[2] : parts[0]).trim().replace(/^["“'‘([]+|["”'’]+$/g, '');
  const sent = cut !== null && /\b(?:go to|navigate to|open|click|visit|from|under|in|at|via|see)\s+(?:the\s+)?$/i.test(cut[1]);
  if (!NAME_START.test(first) || /[_⟦]/.test(first) || first.split(/\s+/).length > 3) return [];
  if (at < 0 && !sent && !SPEAKS_OF_DASHBOARD.test(line) && first !== parts[0].trim()) return [];
  const later = namesIn(parts.slice(1).join(' → '), app);
  return later.length === 0 ? [] : [first, ...later];
}

/** The labels one line of a message sends the user to, by rule (a). */
function labelsIn(line: string, app: WebApp): Labels[] {
  const places: string[][] = [];
  // 1. what follows "dashboard"
  for (const m of line.matchAll(/\bdashboard(?:\s*\(([^)]+)\)|(?::\s*|,?\s+(?:under|in|at|on|via)\s+(?:the\s+)?|\s*(?:→|->)\s*|\s+>\s+)(.+))/gi)) {
    if (m[1] === undefined) places.push(namesIn(m[2], app));
    else if (!/\bmode$/i.test(m[1])) places.push(namesIn(m[1], app));
  }
  // 2. "under A in the dashboard", "the dashboard's A page"
  const under = String.raw`\b(?:under|in|on|at|from|via|open|to)\s+(?:the\s+)?((?:${QUOTED}|[A-Z])[^.,;:!?()]*?)(?:\s+${KIND})?\s+(?:in|on|of)\s+(?:the|your)\s+(?:AIM\s+)?dashboard\b`;
  for (const m of line.matchAll(new RegExp(under, 'g'))) places.push(namesIn(m[1], app));
  for (const m of line.matchAll(new RegExp(String.raw`\bdashboard's\s+(${QUOTED}|${CAPITALS})`, 'g'))) places.push(namesIn(m[1], app));
  // 3. "the A dashboard", "the A page"
  const kinds = SPEAKS_OF_DASHBOARD.test(line) ? `(?:dashboard|${KIND})` : 'dashboard';
  for (const m of line.matchAll(new RegExp(String.raw`\b(?:[Tt]he|[Yy]our)\s+(${QUOTED}|${CAPITALS})\s+${kinds}\b`, 'g'))) {
    const name = m[1].replace(/^AIM\b\s*/, '');
    if (name !== '') places.push([name.replace(/^["“'‘]|["”'’]$/g, '')]);
  }
  // 4. chains
  places.push(chainIn(line, app));
  // 5. "go to A"
  for (const m of line.matchAll(/\b(?:[Gg]o|[Nn]avigate) to (?:the )?(["“'‘]?[A-Z].*)/g)) places.push(namesIn(m[1].split(JOINT)[0], app).slice(0, 1));
  // 6. "click A"
  const controls: string[][] = [];
  for (const m of line.matchAll(new RegExp(String.raw`\b(?:[Cc]lick|[Pp]ress|[Ss]elect)(?:\s+on)?(?:\s+the)?\s+(${QUOTED}|${CAPITALS})`, 'g'))) {
    if (!/^\w/.test(m[1]) || SPEAKS_OF_DASHBOARD.test(line)) controls.push([m[1].replace(/^["“'‘]|["”'’]$/g, '')]);
  }
  const isDashboard = (names: string[]) => names.length === 1 && /^(?:aim )?dashboard$/i.test(names[0]);
  const out: Labels[] = [];
  // one instruction read by two wordings is one: the longer reading stays
  const key = (names: string[]) => `\0${names.map(norm).join('\0')}\0`;
  for (const names of places.filter((p) => p.length > 0 && !isDashboard(p)).sort((a, b) => b.length - a.length)) {
    if (!out.some((o) => key(o.names).includes(key(names)))) out.push({ names, control: false });
  }
  for (const names of controls) if (!out.some((o) => key(o.names).includes(key(names)))) out.push({ names, control: true });
  return out;
}

function isShown(app: WebApp, name: string): boolean {
  const n = norm(name);
  if (app.texts.has(n) || app.labels.has(n)) return true;
  const setting = /^(.+?):\s*(.+)$/.exec(n); // a control and its value
  if (setting && app.texts.has(setting[1]) && app.texts.has(setting[2])) return true;
  const kind = /^(.+?)\s+(?:tab|page|section|button|menu)$/.exec(n);
  return kind !== null && app.texts.has(kind[1]);
}

/** The names of an instruction the web app lacks. */
function missingNames(app: WebApp, { names, control }: Labels): string[] {
  return names.filter((name, i) => (i === 0 && !control ? !app.labels.has(norm(name)) : !isShown(app, name)));
}

// ---------------------------------------------------------------- (b) page paths

const ROUTE_OR_MATCH =
  /\b(?:Get|Post|Put|Patch|Delete|Group|Use|All|Handle|HandleFunc|contains|startsWith|endsWith|startswith|endswith|equals|HasPrefix|HasSuffix|Contains|TrimPrefix|TrimSuffix)\(\s*$/;
const DASHBOARD_BASE = /(?:^|[^a-z])(?:dashboard|frontend)$|(?:dashboard|frontend)_?(?:url|uri|origin|base|host|address)/i;
const DASHBOARD_ORIGIN = /^https?:\/\/(?:localhost:3000|127\.0\.0\.1:3000|aim\.opena2a\.org)$/;
const PATH_IN_LINE = /(⟦[^⟧]*⟧|https?:\/\/[^\s/"'`⟦]+)?((?:\/(?:[\w.~%:-]|⟦[^⟧]*⟧)+)+)/g;

/** The first segments of the web app's pages; the three the messages use stay in when their folder is gone. */
const topFolders = (app: WebApp) => new Set(['auth', 'dashboard', 'device', ...app.pages.filter((p) => p.includes('/')).map((p) => p.split('/')[0])]);

/** The web page paths of one line of a message, by rule (b); a segment put in at run time is written {x}. */
function pathsIn(line: string, startsMessage: boolean, app: WebApp): string[] {
  const tops = topFolders(app);
  const out: string[] = [];
  for (const m of line.matchAll(PATH_IN_LINE)) {
    const head = line.slice(0, m.index);
    const base = m[1];
    const first = m[2].split('/')[1].replace(/[.:]+$/, '');
    if (first === 'api') continue;
    let isPage: boolean;
    if (base === undefined) {
      if (/[\w.~⟧/<-]$/.test(head)) continue; // the middle of another path, or "and/or"
      isPage = (head === '' && startsMessage && tops.has(first)) || /^(?:dashboard|device)$/.test(first) || /\bpage:?\s+["'`(]?$/.test(head);
    } else {
      const expression = base.startsWith('⟦');
      isPage =
        (expression ? DASHBOARD_BASE.test(base.slice(1, -1)) : DASHBOARD_ORIGIN.test(base)) ||
        (expression && !/[\w/-]$/.test(head) && (tops.has(first) || /\b(?:visit|browse|open)\b[^.]*$/i.test(head)));
    }
    if (isPage) out.push(m[2].replace(/⟦[^⟧]*⟧/g, '{x}').replace(/[.:]+$/, ''));
  }
  return out;
}

/** Whether a page file, or a redirect to one, answers a path. */
function hasPage(app: WebApp, path: string): boolean {
  const isServed = (p: string) =>
    app.pages.some((page) => {
      const folders = page.split('/').slice(0, -1);
      if (folders.some((f) => f.startsWith('_'))) return false;
      const pattern = folders.map((f) => {
        if (/^\(.*\)$|^@/.test(f)) return '';
        if (/^\[\[\.\.\./.test(f)) return '(?:/[^/]+)*';
        if (/^\[\.\.\./.test(f)) return '(?:/[^/]+)+';
        return /^\[/.test(f) ? '/[^/]+' : `/${f.replace(/[.$+]/g, '\\$&')}`;
      });
      return new RegExp(`^${pattern.join('')}/?$`).test(p);
    });
  return (
    isServed(path) ||
    app.moves.some((move) => new RegExp(`^${move.source.replace(/:\w+/g, '[^/]+')}/?$`).test(path) && isServed(move.destination.replace(/:\w+/g, 'x')))
  );
}

// ---------------------------------------------------------------- the check

/** One place a message names. */
interface Place {
  file: string;
  line: number;
  /** The line of the message, for the reader. */
  message: string;
  kind: 'label' | 'path';
  /** The labels in order, or the one path. */
  names: string[];
  /** Those the web app does not have. */
  missing: string[];
}

function placesIn(file: string, src: string, lang: Lang, app: WebApp): Place[] {
  const out: Place[] = [];
  for (const { line, text, before } of messagesOf(src, lang)) {
    text.split(/\r?\n/).forEach((part, index) => {
      const place = { file, line, message: part.trim().replace(/⟦/g, '{').replace(/⟧/g, '}') };
      for (const found of labelsIn(part, app)) out.push({ ...place, kind: 'label', names: found.names, missing: missingNames(app, found) });
      if (ROUTE_OR_MATCH.test(before)) return;
      for (const path of pathsIn(part, index === 0, app)) out.push({ ...place, kind: 'path', names: [path], missing: hasPage(app, path) ? [] : [path] });
    });
  }
  return out;
}

/** The mismatches the list does not hold, and the entries that match none; one entry holds one mismatch. */
function check(places: Place[], gaps: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const left = [...gaps];
  const unlisted: string[] = [];
  for (const p of places.filter((q) => q.missing.length > 0)) {
    const at = left.findIndex((g) => g.file === p.file && p.message.includes(g.message) && g.missing.join('\0') === p.missing.join('\0'));
    if (at >= 0) left.splice(at, 1);
    else unlisted.push(`${p.file}:${p.line} "${p.message}": the web app has no ${p.kind} ${p.missing.map((m) => `"${m}"`).join(', ')}`);
  }
  return { unlisted, stale: left.map((g) => `${g.file} "${g.message}": ${g.missing.join(', ')}`) };
}

// ---------------------------------------------------------------- tests

describe("dashboard places the backend's and the SDKs' messages name", () => {
  const app = realWebApp();
  const files = SOURCES.flatMap(({ root, lang }) =>
    filesUnder(root, (p) => isShipped(p, lang))
      .map((file) => ({ file, lang, src: read(file) }))
      .filter(({ src }) => !GENERATED.test(src.slice(0, 2000))),
  );
  const places = files.flatMap(({ file, src, lang }) => placesIn(file, src, lang, app));

  const names = (kind: Place['kind'], file: string) => places.filter((p) => p.kind === kind && p.file === file).map((p) => p.names.join(' → '));

  /** A small web app for the tests of the rules. */
  const small: WebApp = {
    labels: new Set(['agents', 'security', 'developers', 'jit requests']),
    texts: new Set(['sdk & docs', 'policies', 'global enforcement mode', 'strict', 'export abom']),
    pages: ['page.tsx', 'device/page.tsx', 'auth/login/page.tsx', 'dashboard/(admin)/users/page.tsx', 'dashboard/agents/[id]/page.tsx', 'dashboard/guide/[...slug]/page.mdx'],
    moves: [{ source: '/dashboard/old/:id', destination: '/dashboard/agents/:id' }],
  };
  const labels = (line: string) => labelsIn(line, small).map((l) => l.names.join(' → '));

  it('reads the shipped source of the backend and the three SDKs, and the web app', () => {
    for (const { root, lang } of SOURCES) expect(files.filter((f) => f.file.startsWith(`${root}/`) && f.lang === lang).length, root).toBeGreaterThan(10);
    expect(files.filter(({ file }) => /_test\.go$|\.test\.ts$|\/(?:tests?|testdata|scripts|node_modules)\//.test(file))).toEqual([]);
    expect([...app.labels]).toEqual(expect.arrayContaining(['agents', 'developers', 'sdk & docs', 'menu']));
    expect(app.pages.length).toBeGreaterThan(20);
    expect(app.moves.length).toBeGreaterThan(0);
  });

  it('finds labels and page paths, among them the two the README speaks of', () => {
    expect(places.some((p) => p.kind === 'label' && p.missing.length === 0)).toBe(true);
    expect(places.some((p) => p.kind === 'path' && p.missing.length === 0)).toBe(true);
    expect(names('label', 'sdk/python/aim_sdk/enforcement.py')).toContain('Agents');
    expect(names('path', 'apps/backend/internal/application/device_auth_service.go')).toContain('/device');
    expect(names('path', 'sdk/python/aim_sdk/cli.py')).toContain('/device');
    expect(names('path', 'sdk/typescript/src/cli/init.ts')).toContain('/dashboard/agents/{x}');
  });

  it('finds every label and page path in the web app, apart from the listed gaps', () => {
    expect(check(places, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is none any more', () => {
    expect(check(places, KNOWN_GAPS).stale).toEqual([]);
  });

  it('takes API routes for no page', () => {
    const paths = places.filter((p) => p.kind === 'path');
    expect(paths.filter((p) => p.names[0].startsWith('/api') || p.names[0] === '/auth/refresh')).toEqual([]);
    expect(paths.filter((p) => p.file === 'apps/backend/cmd/server/main.go')).toEqual([]);
  });

  it('collects labels by each wording of rule (a)', () => {
    // 1
    expect(labels('grant it to this agent in the AIM dashboard under Agents. If not, check')).toEqual(['Agents']);
    expect(labels('from the AIM dashboard (Settings, SDK Downloads), or set AIM_REFRESH_TOKEN')).toEqual(['Settings → SDK Downloads']);
    expect(labels('from your AIM dashboard (Developers, then SDK & docs), or sign in')).toEqual(['Developers → SDK & docs']);
    expect(labels('a key from the API (dashboard: API keys). A revoked key')).toEqual(['API keys']);
    expect(labels('Change it in the dashboard (Settings).')).toEqual(['Settings']);
    expect(labels('or via Dashboard > Security Policies')).toEqual(['Security Policies']);
    expect(labels('Download the SDK from the AIM dashboard (OAuth mode), or')).toEqual([]);
    // 2 and 3
    expect(labels('Verify it under Agents in the dashboard.')).toEqual(['Agents']);
    expect(labels('Approve or deny in the JIT Requests dashboard.')).toEqual(['JIT Requests']);
    expect(labels('Open the "Trust Rules" page of the dashboard.')).toEqual(['Trust Rules']);
    expect(labels('Look in the dashboard under Security settings.')).toEqual(['Security settings']);
    expect(labels('Look in the dashboard under Security to see more.')).toEqual(['Security']);
    expect(labels('Watch your AIM dashboard update')).toEqual([]);
    // 4 and 5
    expect(labels('You can create one manually from Developers → Credentials.')).toEqual(['Developers → Credentials']);
    expect(labels('  2. Go to Settings -> SDK Downloads')).toEqual(['Settings → SDK Downloads']);
    expect(labels('     Integrations, then Credentials')).toEqual(['Integrations → Credentials']);
    expect(labels('Look in Trusted Agents → Rules')).toEqual(['Trusted Agents → Rules']);
    expect(labels('Open Agents → Rules')).toEqual(['Agents → Rules']);
    expect(labels('Go to Webhooks and add one')).toEqual(['Webhooks']);
    expect(labels('delete it in the dashboard, then run aim-sdk init again')).toEqual([]);
    expect(labels('Trust score updated: ⟦a⟧ → ⟦b⟧')).toEqual([]);
    expect(labels('AND expires_at > NOW()')).toEqual([]);
    // 6
    expect(labelsIn("Click 'Export ABOM' for full JSON", small)).toEqual([{ names: ['Export ABOM'], control: true }]);
    expect(labels('Click Export')).toEqual([]);
  });

  it('holds a first name to the navigation and a later one, or a control, to the text shown', () => {
    const missing = (line: string) => labelsIn(line, small).flatMap((l) => missingNames(small, l));
    expect(missing('Go to Security → Policies → Global Enforcement Mode: Strict')).toEqual([]);
    expect(missing('Go to Policies')).toEqual(['Policies']);
    expect(missing('Go to Security → Rules')).toEqual(['Rules']);
    expect(missing("Click 'Export ABOM'")).toEqual([]);
    expect(missing("Click 'Export SBOM'")).toEqual(['Export SBOM']);
  });

  it('collects page paths by rule (b)', () => {
    const go = [
      '// "/dashboard/in-a-comment"',
      'public.Post("/login", h); v1.Group("/dashboard")',
      'link := fmt.Sprintf("%s/auth/login?token=%s", frontendURL, t)',
      'x := base + "/device"',
      'm := fmt.Sprintf("exchange it at /auth/refresh, or open /dashboard/agents/%s now.", id)',
      'n := "Check the server is reachable: " + aimURL + "/health"',
      'o := strings.TrimRight(s.frontendURL, "/") + "/reports/" + id',
      'p := "see http://localhost:3000/help and https://example.com/help"',
      'q := `Docs, visit: {{.AIMURL}}/docs`',
      'r := dashboardURL + "/api/v1/agents"',
    ].join('\n');
    const pathsOf = (src: string, lang: Lang) =>
      placesIn('x', src, lang, small)
        .filter((p) => p.kind === 'path')
        .map((p) => `${p.line} ${p.names[0]}`);
    expect(pathsOf(go, 'go')).toEqual(['3 /auth/login', '4 /device', '5 /dashboard/agents/{x}', '7 /reports/{x}', '8 /help', '9 /docs']);
    const py = ['def f():', '    """/dashboard/doc"""', '    print(f"{ctx.dashboard_url}/dashboard/agents/{a[0]}")'].join('\n');
    expect(pathsOf(py, 'py')).toEqual(['3 /dashboard/agents/{x}']);
    expect(pathsOf('err(`Open ${dashboard}/settings/${f("x")}.`);', 'ts')).toEqual(['1 /settings/{x}']);
    const java = ['out("""', '  A: %s/keys', '  B: %s/keys', '""".formatted(dashboardUrl, aimUrl));'].join('\n');
    expect(pathsOf(java, 'java')).toEqual(['1 /keys']);
  });

  it('joins the literals of one message, comments left out', () => {
    const texts = (src: string, lang: Lang) => messagesOf(src, lang).map((m) => m.text);
    const py = ['raise X(', '  f"in the AIM dashboard "  # why', '  "under {A}s"', ')', 'print("b")'].join('\n');
    expect(texts(py, 'py')).toEqual(['in the AIM dashboard under {A}s', 'b']);
    expect(texts('log("a " // "no"\n  + "b" + c.d(1) + "e");', 'java')).toEqual(['a b⟦c.d(1)⟧e']);
    expect(texts('const r = /"\'/; const q = a / 2; say("x");', 'ts')).toEqual(['x']);
  });

  it('matches a path to a page: groups, dynamic segments and redirects', () => {
    for (const path of ['/dashboard/users', '/dashboard/agents/{x}', '/dashboard/guide/a/b', '/dashboard/old/7', '/device']) expect(hasPage(small, path), path).toBe(true);
    for (const path of ['/dashboard/guide', '/dashboard/(admin)/users', '/settings/sdk', '/dashboard/agents/7/keys']) expect(hasPage(small, path), path).toBe(false);
  });

  it('fails a mismatch that is not listed and an entry that is none any more', () => {
    const found = placesIn('x.ts', 'a("Go to Settings"); b("Go to Settings"); c("/dashboard/gone")', 'ts', small);
    const settings: Gap = { file: 'x.ts', message: 'Go to Settings', missing: ['Settings'], reason: 'listed' };
    const gone: Gap = { file: 'x.ts', message: '/dashboard/gone', missing: ['/dashboard/gone'], reason: 'listed' };
    expect(check(found, [settings, settings, gone])).toEqual({ unlisted: [], stale: [] });
    expect(check(found, [settings]).unlisted).toEqual([
      'x.ts:1 "Go to Settings": the web app has no label "Settings"',
      'x.ts:1 "/dashboard/gone": the web app has no path "/dashboard/gone"',
    ]);
    expect(check([], [gone]).stale).toEqual(['x.ts "/dashboard/gone": /dashboard/gone']);
  });
});
