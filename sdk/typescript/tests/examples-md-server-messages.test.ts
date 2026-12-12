import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * The server messages the Markdown under examples/, sdk/ and infrastructure/
 * quotes are text the backend source holds.
 *
 * tests/docs-server-messages.test.ts does this for README.md and the pages
 * under docs/. A reader who meets an error and searches an example's or an
 * SDK's README for its words should find there the words the server sends,
 * so this test carries the same rule to that Markdown. Neither test exports a
 * helper (and importing a test file would run its tests a second time), so the
 * rules are restated here:
 *
 * - Pages (from tests/examples-md-json-blocks.test.ts and
 *   tests/outer-markdown-python.test.ts): every Markdown file git tracks, or
 *   would track, under the three folders, so ignored node_modules, build
 *   output and virtual environments are never read; a path through
 *   node_modules, dist, build, a virtual environment or a vendored folder is
 *   also left out by name.
 * - Matching (from tests/docs-server-messages.test.ts): a message is held when
 *   a file under apps/backend that is not a test has the same literal text:
 *   Go source other than `_test.go`, or SQL (migrations and seeds). Folders of
 *   tests and test data are not searched, and neither is internal/sdkgen, the
 *   source of the Python SDK the server generates. A message that is one bare
 *   identifier must appear quoted, as a Go or SQL string literal.
 * - Quoted messages (from tests/docs-server-messages.test.ts): a message a
 *   page quotes in a code span or in quotation marks as the server's. QUOTED
 *   names those found by reading the pages, as that test does. Because a list
 *   kept by hand cannot see a new quote, the pages are also scanned for the
 *   three forms a server's answer is quoted in (whitespace, line breaks
 *   included, read as one space):
 *     1. the string value of an `"error"`, `"message"` or `"detail"` member
 *        of a JSON body, in a code span or a code block;
 *     2. a code span that follows an HTTP error status (4xx or 5xx, bare, in
 *        its own code span or after `HTTP`), or a code span that opens with
 *        one (`403 Action denied`): the text of that answer;
 *     3. a code span that follows `answer`, `refuse`, `respond` or `reject`
 *        (any form, with `with`, `as`, `the`, `that` and the like between)
 *        and reads as a sentence: it opens with a capital letter and has more
 *        than one word.
 *   A scanned span that is a method and a path (a route, which
 *   tests/outer-markdown-routes.test.ts checks) or a header line
 *   (`Retry-After: 5`) is not a message, and neither is the `...` placeholder.
 *
 * KNOWN_GAPS lists, by file and message, the quoted messages the backend did
 * not hold when this test was added, each with where the text does come from.
 * An unlisted gap fails, naming its file and message, and so does a listed gap
 * that its page no longer quotes or that the backend now holds, so the list
 * only shrinks. The pages and the backend are read and never changed here.
 */

interface Quoted {
  /** The Markdown file, from the repository's root, that quotes the message. */
  file: string;
  message: string;
}

interface Gap extends Quoted {
  /** Where the message the page quotes does come from. */
  source: string;
}

const PY_README = 'sdk/python/README.md';
const PY_CHANGELOG = 'sdk/python/CHANGELOG.md';
const MCP_DEMO = 'examples/mcp-server-demo/README.md';

/** Messages found by reading the pages, which the scan does not reach. */
const QUOTED: readonly Quoted[] = [
  // The alert a pending agent's call raises in monitoring mode.
  { file: PY_README, message: 'Unverified Agent Action (Monitoring Mode)' },
  // The workload enrolment refusal's reason codes.
  { file: PY_README, message: 'audience' },
  { file: PY_README, message: 'no_rule' },
  { file: PY_README, message: 'replayed' },
  // The refusal a strict-mode organization gives a pending agent.
  { file: PY_CHANGELOG, message: 'Agent not verified - all actions denied' },
  // The mcp-server-demo's Verify step against a loopback address.
  { file: MCP_DEMO, message: 'Verification failed: server is unreachable' },
];

/**
 * The quoted messages to mend, or to tell apart from the server's. Remove an
 * entry when its page no longer quotes it or the backend holds it.
 */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'examples/README.md',
    message: 'Authentication failed',
    source: 'the Python SDK\'s AuthenticationError text, "Authentication failed - invalid agent credentials" (sdk/python/aim_sdk/client.py), not the server\'s',
  },
  {
    file: 'examples/flight-search-agent/README.md',
    message: 'Authentication failed',
    source: 'the Python SDK\'s AuthenticationError text, "Authentication failed - invalid agent credentials" (sdk/python/aim_sdk/client.py), not the server\'s',
  },
  {
    file: MCP_DEMO,
    message: 'URL hostname "localhost" is not allowed',
    source: 'the server\'s URL check says "URL hostname is not allowed (loopback or unspecified address)" (apps/backend/internal/infrastructure/utils/url_validator.go) and names no hostname',
  },
  {
    file: 'sdk/typescript/CHANGELOG.md',
    message: "Error: cannot save the agent's key file in <folder> (EACCES); the token has not been used.",
    source: 'printed by the TypeScript SDK\'s init command (sdk/typescript/src/cli/init.ts) with the folder filled in, before any request; not the server\'s',
  },
  {
    file: 'sdk/typescript/CHANGELOG.md',
    message: 'Unknown command: init',
    source: 'printed by the published TypeScript SDK 1.3.1\'s CLI, which has no init command; not the server\'s',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const BACKEND = join(REPO_ROOT, 'apps', 'backend');
const FOLDERS = ['examples/', 'sdk/', 'infrastructure/'];
/** As tests/outer-markdown-python.test.ts leaves them out. */
const EXCLUDED_DIRS = new Set([
  'node_modules',
  'dist',
  'build',
  'out',
  'target',
  '.venv',
  'venv',
  'env',
  '.tox',
  'site-packages',
  'vendor',
  'third_party',
  '__pycache__',
]);

function markdownPages(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter(
      (p) =>
        p.length > 0 &&
        FOLDERS.some((f) => p.startsWith(f)) &&
        /\.md$/i.test(p) &&
        !p
          .split('/')
          .slice(0, -1)
          .some((d) => EXCLUDED_DIRS.has(d)) &&
        existsSync(join(REPO_ROOT, p)),
    )
    .sort();
}

// --- The backend's source, as tests/docs-server-messages.test.ts reads it ---

/** Folders of tests, test data and generated SDK source; not searched. */
const SKIPPED_DIRS = new Set(['node_modules', 'vendor', '.git', 'testdata', 'tests', 'testutil', 'sdkgen']);

interface SourceFile {
  path: string;
  text: string;
}

function backendSources(): SourceFile[] {
  const out: SourceFile[] = [];
  const walk = (dir: string): void => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name);
      if (entry.isDirectory()) {
        if (!SKIPPED_DIRS.has(entry.name)) walk(full);
      } else if (entry.isFile()) {
        const isGo = entry.name.endsWith('.go') && !entry.name.endsWith('_test.go');
        const isSql = entry.name.endsWith('.sql');
        if (isGo || isSql) {
          out.push({ path: full.slice(REPO_ROOT.length + 1).split('\\').join('/'), text: readFileSync(full, 'utf8') });
        }
      }
    }
  };
  walk(BACKEND);
  return out;
}

const SOURCES = backendSources();

/** The forms a message must take in the backend's source to count as held. */
function heldForms(message: string): string[] {
  if (/^[A-Za-z_]+$/.test(message)) {
    return ['"', "'", '`'].map((q) => `${q}${message}${q}`);
  }
  return [message];
}

/** The backend files that hold the message literally. */
function holders(message: string): string[] {
  const forms = heldForms(message);
  return SOURCES.filter((f) => forms.some((form) => f.text.includes(form))).map((f) => f.path);
}

// --- The scan for quoted server answers ---

/** A page's text with every run of whitespace, line breaks included, read as one space. */
const flatten = (markdown: string): string => markdown.replace(/\s+/g, ' ');

/** Form 1: the string value of an error, message or detail member of a JSON body. */
const JSON_MEMBER = /"(?:error|message|detail)"\s*:\s*"((?:[^"\\]|\\.)*)"/g;
/** Form 2: a code span after an HTTP error status. */
const AFTER_STATUS = /(?:\bHTTP\s+|`)?\b[45]\d\d\b`?\s+(?:with\s+)?`(?!\{)([^`]+)`/g;
/** Form 2: a code span that opens with an HTTP error status. */
const OPENS_WITH_STATUS = /`[45]\d\d\s+(?!\{)([^`]+)`/g;
/** Form 3: a sentence in a code span after answer, refuse, respond or reject. */
const AFTER_VERB =
  /\b(?:answer(?:s|ed)?|refuse[sd]?|respond(?:s|ed)?|reject(?:s|ed)?)\b(?:\s+(?:it|that|this|the|a|an|its|with|as|by|second|first|refresh|request|call))*\s+`([A-Z][^`]*\s[^`]*)`/g;

const ROUTE = /^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+\//;
const HEADER = /^[A-Za-z]+(?:-[A-Za-z]+)+:\s/;

/** The server messages a page quotes in the scanned forms, each once. */
function scannedMessages(markdown: string): string[] {
  const text = flatten(markdown);
  const found = new Set<string>();
  for (const m of text.matchAll(JSON_MEMBER)) {
    let value: string;
    try {
      value = JSON.parse(`"${m[1]}"`) as string;
    } catch {
      value = m[1];
    }
    found.add(value.trim());
  }
  for (const re of [AFTER_STATUS, OPENS_WITH_STATUS, AFTER_VERB]) {
    for (const m of text.matchAll(re)) found.add(m[1].trim());
  }
  return [...found].filter((s) => s.length > 0 && s !== '...' && !ROUTE.test(s) && !HEADER.test(s));
}

const key = (q: Quoted): string => `${q.file}\u0000${q.message}`;
const show = (q: Quoted): string => `${q.file}: "${q.message}"`;

/** The scanned messages that are gaps the list does not name, and the list's gaps that are no longer gaps. */
function compareWithList(
  pages: ReadonlyMap<string, string>,
  scanned: readonly Quoted[],
  list: readonly Gap[],
  held: (message: string) => string[],
): { unlisted: string[]; mended: string[] } {
  const listed = new Set(list.map(key));
  const unlisted = scanned
    .filter((q) => !listed.has(key(q)) && held(q.message).length === 0)
    .map((q) => `${show(q)} is quoted as a server message, but no backend file holds it`);
  const mended: string[] = [];
  for (const g of list) {
    const text = pages.get(g.file);
    if (text === undefined) {
      mended.push(`${g.file}: the page is gone; remove the gap`);
      continue;
    }
    if (!flatten(text).includes(flatten(g.message))) {
      mended.push(`${show(g)} is no longer quoted; remove the gap`);
    }
    const found = held(g.message);
    if (found.length > 0) {
      mended.push(`${show(g)} is now held by ${found.join(', ')}; remove the gap`);
    }
  }
  return { unlisted, mended };
}

const WHERE = 'apps/backend: Go source other than _test.go and SQL files, outside testdata/, tests/, testutil/ and internal/sdkgen/';

describe('the server message scan', () => {
  it('finds the three forms in a made-up page and leaves routes, headers, placeholders and SDK names out', () => {
    const page = [
      'The refresh was answered `401` `{"error":"Invalid or expired refresh token"}`.',
      'A missing tag made the route answer 400 `Invalid tag ID format`, and the',
      'second was `403 Action denied`. A pending agent is refused with `Agent not',
      'verified - all actions denied`.',
      '```json',
      '{ "message": "...", "detail": "Agent not found" }',
      '```',
      'It answers `GET /health` and `HTTP 503` with `Retry-After: 5`; an SDK refuses with',
      '`ConfigurationError`, and the server answered as `replayed`.',
    ].join('\n');
    expect(scannedMessages(page).sort()).toEqual(
      [
        'Action denied',
        'Agent not found',
        'Agent not verified - all actions denied',
        'Invalid or expired refresh token',
        'Invalid tag ID format',
      ].sort(),
    );
  });

  it('holds a bare identifier only as a quoted string literal', () => {
    expect(heldForms('expired')).toEqual(['"expired"', "'expired'", '`expired`']);
    expect(heldForms('Agent not found')).toEqual(['Agent not found']);
  });

  it('reports an unlisted gap, and a listed gap that is no longer quoted or is now held', () => {
    const pages = new Map([['made-up.md', 'Answered 404 `No such thing`, and 400 `Held text`.']]);
    const held = (m: string): string[] => (m === 'Held text' ? ['apps/backend/x.go'] : []);
    const scanned = scannedMessages(pages.get('made-up.md') ?? '').map((message) => ({ file: 'made-up.md', message }));
    expect(compareWithList(pages, scanned, [], held)).toEqual({
      unlisted: ['made-up.md: "No such thing" is quoted as a server message, but no backend file holds it'],
      mended: [],
    });
    expect(
      compareWithList(
        pages,
        scanned,
        [
          { file: 'made-up.md', message: 'No such thing', source: 'x' },
          { file: 'made-up.md', message: 'Held text', source: 'x' },
          { file: 'made-up.md', message: 'Gone text', source: 'x' },
          { file: 'gone.md', message: 'Any', source: 'x' },
        ],
        held,
      ),
    ).toEqual({
      unlisted: [],
      mended: [
        'made-up.md: "Held text" is now held by apps/backend/x.go; remove the gap',
        'made-up.md: "Gone text" is no longer quoted; remove the gap',
        'gone.md: the page is gone; remove the gap',
      ],
    });
  });
});

describe('server messages the examples, sdk and infrastructure Markdown quote', () => {
  const files = markdownPages();
  const pages = new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')] as const));
  const scanned: Quoted[] = files.flatMap((file) =>
    scannedMessages(pages.get(file) ?? '').map((message) => ({ file, message })),
  );

  it('reads backend source files', () => {
    expect(SOURCES.length).toBeGreaterThan(100);
    expect(SOURCES.some((f) => f.path.startsWith('apps/backend/migrations/'))).toBe(true);
  });

  it('visits Markdown in each of examples/, sdk/ and infrastructure/, and finds messages to check', () => {
    for (const folder of FOLDERS) {
      expect(
        files.filter((f) => f.startsWith(folder)).length,
        `no Markdown file read under ${folder}`,
      ).toBeGreaterThan(0);
    }
    expect(scanned.length).toBeGreaterThan(0);
    console.log(
      `server messages: ${scanned.length} scanned and ${QUOTED.length} listed in ${files.length} pages; gaps listed: ${KNOWN_GAPS.length}`,
    );
  });

  it('lists each file and message once', () => {
    const keys = [...QUOTED, ...KNOWN_GAPS].map(key);
    expect(
      keys.filter((k, i) => keys.indexOf(k) !== i).map((k) => k.replace('\u0000', ': ')),
      'listed more than once, as an entry or a gap',
    ).toEqual([]);
  });

  it('every listed message is still quoted by its page and held by the backend', () => {
    const failures: string[] = [];
    for (const q of QUOTED) {
      const text = pages.get(q.file);
      if (text === undefined) {
        failures.push(`${q.file}: the page is not read`);
        continue;
      }
      if (!flatten(text).includes(q.message)) {
        failures.push(`${show(q)} is no longer quoted; remove the entry or follow the page's new wording`);
      }
      if (holders(q.message).length === 0) {
        failures.push(
          `${show(q)} is held by no backend file (searched ${WHERE}` +
            `${heldForms(q.message).length > 1 ? ', as a quoted string literal' : ''})`,
        );
      }
    }
    expect(failures).toEqual([]);
  });

  it('has no quoted server message the backend does not hold beyond KNOWN_GAPS', () => {
    expect(compareWithList(pages, scanned, KNOWN_GAPS, holders).unlisted, `searched ${WHERE}`).toEqual([]);
  });

  it('lists in KNOWN_GAPS only messages that are still quoted and still not held', () => {
    for (const g of KNOWN_GAPS) expect(g.source.length, `${show(g)} names no source`).toBeGreaterThan(0);
    expect(compareWithList(pages, scanned, KNOWN_GAPS, holders).mended).toEqual([]);
  });
});
