import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * The server messages the Markdown at the repository's root (all but
 * README.md) and under tests/ and apps/ quotes are text the backend source
 * holds.
 *
 * tests/docs-server-messages.test.ts does this for README.md and docs/, and
 * tests/examples-md-server-messages.test.ts for the examples, SDK and
 * infrastructure Markdown. The release notes, the contributor and operator
 * pages and the backend's own notes quote the server's answers too, and a
 * reader who searches them for an error they met should find the words the
 * server sends. This test carries the latter file's rules to this Markdown;
 * neither file exports a helper (and importing a test file would run its
 * tests a second time), so the rules are restated here:
 *
 * - Documents (from tests/root-markdown-http-routes.test.ts and
 *   tests/docs-root-tests-apps-dashboard-pages.test.ts): the tracked Markdown
 *   files (.md, .markdown, .mdx) at the root other than README.md and under
 *   tests/ and apps/, with node_modules and build output (dist, build, out,
 *   .next, coverage, target, .venv, venv) left out at any depth.
 * - Matching (from tests/examples-md-server-messages.test.ts): a message is
 *   held when a file under apps/backend that is not a test has the same
 *   literal text: Go source other than `_test.go`, or SQL (migrations and
 *   seeds). Folders of tests and test data are not searched, and neither is
 *   internal/sdkgen, the source of the Python SDK the server generates; the
 *   Markdown under apps/backend is never searched either. A message that is
 *   one bare identifier must appear quoted, as a Go or SQL string literal.
 * - Quoted messages (from tests/examples-md-server-messages.test.ts): the
 *   documents are scanned for the three forms a server's answer is quoted in
 *   (whitespace, line breaks included, read as one space):
 *     1. the string value of an `"error"`, `"message"` or `"detail"` member
 *        of a JSON body, in a code span or a code block;
 *     2. a code span that follows an HTTP error status (4xx or 5xx, bare, in
 *        its own code span or after `HTTP`), or a code span that opens with
 *        one (`403 Action denied`): the text of that answer;
 *     3. a code span that follows `answer`, `refuse`, `respond` or `reject`
 *        (any form, with `with`, `as`, `the`, `that` and the like between)
 *        and reads as a sentence: it opens with a capital letter and has more
 *        than one word.
 *   A scanned span that is a method and a path (a route) or a header line
 *   (`Retry-After: 5`) is not a message, and neither is the `...` placeholder.
 *   That test also keeps a hand list of messages found by reading its pages;
 *   this one relies on the scan alone.
 *
 * KNOWN_GAPS lists, by file and message, the quoted messages the backend did
 * not hold when this test was added, each with a short reason. An unlisted gap
 * fails, naming its file and message, and so does a listed gap that its
 * document no longer quotes or that the backend now holds, so the list only
 * shrinks. The documents and the backend are read and never changed here.
 */

interface Quoted {
  /** The Markdown file, from the repository's root, that quotes the message. */
  file: string;
  message: string;
}

interface Gap extends Quoted {
  /** Why the backend does not hold the message, in one line. */
  reason: string;
}

const CHANGELOG = 'CHANGELOG.md';

/**
 * The quoted messages to mend, or to tell apart from the server's. Remove an
 * entry when its document no longer quotes it or the backend holds it.
 */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: CHANGELOG,
    message: 'url must be a public http or https URL (refused address class: <class>)',
    reason: 'a placeholder: the server appends the class it refused to the fixed line (webhookURLRefusedClassMessage, webhook_handler.go)',
  },
  {
    file: CHANGELOG,
    message: 'limit must be an integer of 0 or more',
    reason: 'built at run time from the parameter\'s name and a fixed tail (secrets_handler.go), so the whole line is not one literal',
  },
  {
    file: CHANGELOG,
    message: 'offset must be an integer of 0 or more',
    reason: 'built at run time from the parameter\'s name and a fixed tail (secrets_handler.go), so the whole line is not one literal',
  },
  {
    file: CHANGELOG,
    message: 'secret must be at least 32 characters',
    reason: 'formatted with %d from MinWebhookSecretLength (webhook_service.go), so the number is not in the literal',
  },
  {
    file: CHANGELOG,
    message: 'secret must be at most 255 characters',
    reason: 'formatted with %d from MaxWebhookSecretLength (webhook_service.go), so the number is not in the literal',
  },
  {
    file: CHANGELOG,
    message: 'unknown field: <key>',
    reason: 'a placeholder: the server appends the refused key to "unknown field: " (webhook_handler.go)',
  },
  {
    file: CHANGELOG,
    message: 'unsupported event: <name>',
    reason: 'a placeholder: the server formats the refused event\'s name into "unsupported event: %s" (webhook_service.go)',
  },
  {
    file: CHANGELOG,
    message: 'Agent is in hybrid mode: sign the request with both Ed25519 and ML-DSA (X-Algorithm Ed25519+ML-DSA-44, Ed25519+ML-DSA-65 or Ed25519+ML-DSA-87)',
    reason: 'the server joins two Go string literals into this line (pqc_agent_auth.go), so no one literal holds it whole',
  },
  {
    file: CHANGELOG,
    message: 'Could not compute trust score',
    reason: 'the old 200 body an entry records; the server no longer sends it',
  },
  {
    file: CHANGELOG,
    message: 'Invalid SDK type \'<sdk>\'. Available SDKs: \'python\', \'java\'.',
    reason: 'a placeholder: the server formats the asked SDK type into the line with %s (sdk_handler.go)',
  },
  {
    file: CHANGELOG,
    message: '<fixed line>',
    reason: 'a placeholder an entry writes for the fixed server error line, not the line itself',
  },
  {
    file: CHANGELOG,
    message: '<parameter> must be UTF-8 text without a NUL character',
    reason: 'a placeholder: the server prefixes the parameter\'s name to a fixed tail (query_text.go)',
  },
  {
    file: CHANGELOG,
    message: '<reason>',
    reason: 'a placeholder an entry writes for the refusal\'s reason, which names the act that applies instead',
  },
  {
    file: CHANGELOG,
    message: 'Verification error:',
    reason: 'the prefix of an old denialReason an entry records, followed by the error; the server no longer sends it',
  },
  {
    file: CHANGELOG,
    message: '"code": "passwordChangeRequired"',
    reason: 'the scan takes the whole code span, member name included; the code itself is held (middleware/password_change.go)',
  },
  {
    file: CHANGELOG,
    message: 'https://mcp-server.example.com/mcp/v1/sse',
    reason: 'a URL a UI measurement entered, which the scan reads after the number 560; not a server message',
  },
  {
    file: CHANGELOG,
    message: 'name and url are required',
    reason: 'built at run time by joining the missing fields\' names (AgentRequestError.Message, agent_service.go)',
  },
  {
    file: CHANGELOG,
    message: 'scope must be UTF-8 text without a NUL character',
    reason: 'built at run time from the parameter\'s name and a fixed tail (query_text.go), so the whole line is not one literal',
  },
  {
    file: CHANGELOG,
    message: 'skillId must be UTF-8 text without a NUL character',
    reason: 'built at run time from the parameter\'s name and a fixed tail (query_text.go), so the whole line is not one literal',
  },
  {
    file: CHANGELOG,
    message: 'id must be UTF-8 text without a NUL character',
    reason: 'built at run time from the parameter\'s name and a fixed tail (query_text.go), so the whole line is not one literal',
  },
  {
    file: CHANGELOG,
    message: 'Allow: POST',
    reason: 'a response header, not a body message; the server sets it as a header name and a value',
  },
  {
    file: CHANGELOG,
    message: 'nonce must be 1 to 64 characters of UTF-8 text without a NUL character',
    reason: 'formatted with %d from MaxA2ANonceLength (a2a_service.go), so the number is not in the literal',
  },
  {
    file: CHANGELOG,
    message: 'Agent is not permitted to authenticate (status: suspended)',
    reason: 'built at run time with the agent\'s status filled in (domain/agent.go)',
  },
  {
    file: CHANGELOG,
    message: '"message": "Organization ID not found in context"',
    reason: 'the scan takes the whole code span, member name included; the message itself is held (handlers/context_helpers.go)',
  },
  {
    file: CHANGELOG,
    message: 'Bad Request',
    reason: 'the HTTP reason phrase of status 400, not a body message the server writes',
  },
  {
    file: CHANGELOG,
    message: 'Conflict',
    reason: 'the HTTP reason phrase of status 409, not a body message the server writes',
  },
  {
    file: CHANGELOG,
    message: 'Repository not found',
    reason: 'GitHub\'s answer to git ls-remote that an entry records, not this server\'s',
  },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const BACKEND = join(REPO_ROOT, 'apps', 'backend');

// --- The documents (the root, tests/ and apps/) ---

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

/** Which of the given repository paths this test reads: Markdown at the root (README.md left out) and under tests/ and apps/, dependency and build folders left out. */
function inScope(paths: string[]): string[] {
  return paths
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        p !== 'README.md' &&
        (!p.includes('/') || /^(?:tests|apps)\//.test(p)) &&
        !LEFT_OUT_DIR.test(p),
    )
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

/** The tracked Markdown files at the root and under tests/ and apps/. */
function markdownFiles(): string[] {
  const tracked = execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
  return inScope(tracked).filter((p) => existsSync(join(REPO_ROOT, p)) && statSync(join(REPO_ROOT, p)).isFile());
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
          { file: 'made-up.md', message: 'No such thing', reason: 'x' },
          { file: 'made-up.md', message: 'Held text', reason: 'x' },
          { file: 'made-up.md', message: 'Gone text', reason: 'x' },
          { file: 'gone.md', message: 'Any', reason: 'x' },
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

describe('server messages the root, tests and apps Markdown quote', () => {
  const files = markdownFiles();
  const pages = new Map(files.map((f) => [f, readFileSync(join(REPO_ROOT, f), 'utf8')] as const));
  const scanned: Quoted[] = files.flatMap((file) =>
    scannedMessages(pages.get(file) ?? '').map((message) => ({ file, message })),
  );

  it('reads backend source files', () => {
    expect(SOURCES.length).toBeGreaterThan(100);
    expect(SOURCES.some((f) => f.path.startsWith('apps/backend/migrations/'))).toBe(true);
    expect(SOURCES.some((f) => f.path.endsWith('.md'))).toBe(false);
  });

  it('reads only tracked Markdown at the root (README.md left out) and under tests/ and apps/, and finds messages to check', () => {
    expect(files.length, 'no Markdown file read').toBeGreaterThan(0);
    expect(files.some((f) => !f.includes('/')), 'no Markdown file read at the root').toBe(true);
    expect(files.some((f) => f.startsWith('apps/')), 'no Markdown file read under apps/').toBe(true);
    expect(files).not.toContain('README.md');
    for (const f of files) {
      expect(!f.includes('/') || /^(?:tests|apps)\//.test(f), `${f} is outside the root, tests/ and apps/`).toBe(true);
      expect(LEFT_OUT_DIR.test(f), `${f} is in a dependency or build folder`).toBe(false);
    }
    expect(scanned.length).toBeGreaterThan(0);
    console.log(`server messages: ${scanned.length} scanned in ${files.length} documents; gaps listed: ${KNOWN_GAPS.length}`);
  });

  it('leaves README.md, other folders and dependency and build folders out', () => {
    expect(
      inScope([
        'README.md',
        'CHANGELOG.md',
        'docs/guide.md',
        'examples/x/README.md',
        'tests/README.md',
        'apps/web/node_modules/pkg/README.md',
        'apps/backend/docs/notes.md',
        'apps/web/notes.txt',
      ]),
    ).toEqual(['CHANGELOG.md', 'apps/backend/docs/notes.md', 'tests/README.md']);
  });

  it('lists each file and message once, with a reason', () => {
    const keys = KNOWN_GAPS.map(key);
    expect(
      keys.filter((k, i) => keys.indexOf(k) !== i).map((k) => k.replace('\u0000', ': ')),
      'listed more than once',
    ).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length, `${show(g)} gives no reason`).toBeGreaterThan(0);
  });

  it('has no quoted server message the backend does not hold beyond KNOWN_GAPS', () => {
    expect(compareWithList(pages, scanned, KNOWN_GAPS, holders).unlisted, `searched ${WHERE}`).toEqual([]);
  });

  it('lists in KNOWN_GAPS only messages that are still quoted and still not held', () => {
    expect(compareWithList(pages, scanned, KNOWN_GAPS, holders).mended).toEqual([]);
  });
});
