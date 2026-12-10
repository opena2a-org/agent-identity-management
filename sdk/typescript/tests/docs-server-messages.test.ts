import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * The server messages the README and the docs quote word for word are text
 * the backend source still holds.
 *
 * A reader who meets a refusal, an alert or a policy name searches the
 * documents for it. When the server renames one, the documents' quote goes
 * stale without anyone seeing it. Each entry of QUOTED names a document and a
 * message that document quotes, in a code span or in quotation marks, from
 * README.md, docs/quick-start.md, docs/server-features.md and the pages under
 * docs/troubleshooting/ and docs/use-cases/. For each entry:
 *   1. the document still has the text;
 *   2. a file under apps/backend that is not a test has the same literal text:
 *      Go source other than `_test.go`, or SQL (migrations and seeds).
 *      Folders of tests and test data are not searched, and neither is
 *      internal/sdkgen, which holds the source of the Python SDK the server
 *      generates: a message found only there is the SDK's, not the server's.
 *      A message that is one bare identifier (a reason code, a policy type)
 *      must appear quoted, as a Go or SQL string literal, so that `expired`
 *      is not found inside `expired_at`.
 *
 * KNOWN_GAPS lists the quoted messages the backend does not hold literally,
 * each with where the text does come from: built from parts at run time,
 * printed by an SDK or an example, or held by nothing. A gap must still be
 * quoted by its document and still be absent from the backend, so the list
 * stays true: a gap that is fixed has to leave the list and become an entry.
 *
 * The documents are read and never changed here.
 */

interface Quoted {
  /** The document, from the repository's root, that quotes the message. */
  doc: string;
  message: string;
}

interface Gap extends Quoted {
  /** Where the message the document quotes does come from. */
  source: string;
}

const README = 'README.md';
const QUICK_START = 'docs/quick-start.md';
const SERVER_FEATURES = 'docs/server-features.md';
const TS_README = 'docs/troubleshooting/README.md';
const TS_AUTH = 'docs/troubleshooting/authentication.md';
const UC_ENFORCE = 'docs/use-cases/enforce-capabilities.md';
const UC_ENROL = 'docs/use-cases/enrol-a-workload.md';
const UC_EMBED = 'docs/use-cases/embed-in-my-app.md';

const QUOTED: readonly Quoted[] = [
  // README.md, Quick start: the alert, the refusal and the two policy names.
  { doc: README, message: 'Unverified Agent Action (Monitoring Mode)' },
  { doc: README, message: 'Agent not verified - all actions denied' },
  { doc: README, message: 'Capability Violation Detection' },
  { doc: README, message: 'default_policy' },
  { doc: README, message: 'Capability violation blocked by security policy' },

  // docs/quick-start.md: the same alert, refusal and policy names.
  { doc: QUICK_START, message: 'Unverified Agent Action (Monitoring Mode)' },
  { doc: QUICK_START, message: 'Agent not verified - all actions denied' },
  { doc: QUICK_START, message: 'Capability Violation Detection' },
  { doc: QUICK_START, message: 'default_policy' },
  { doc: QUICK_START, message: 'Token revocation disabled (no Redis configured)' },
  { doc: QUICK_START, message: 'Token revocation disabled (Redis unavailable)' },
  { doc: QUICK_START, message: 'Agent not found' },

  // docs/server-features.md: the built-in policy type, the revocation list's
  // answer before it is built, its log line's fixed parts and its reasons.
  { doc: SERVER_FEATURES, message: 'trust_score_low' },
  { doc: SERVER_FEATURES, message: 'The signed revocation list is not built yet' },
  { doc: SERVER_FEATURES, message: "Issuer revocation list: over the list client's bound (" },
  { doc: SERVER_FEATURES, message: 'It is served whole.' },
  { doc: SERVER_FEATURES, message: 'overReaderBound' },
  { doc: SERVER_FEATURES, message: 'noList' },

  // docs/troubleshooting/: refusals the server answers with, and log lines.
  { doc: TS_README, message: 'Invalid email or password' },
  { doc: TS_AUTH, message: 'Invalid signature' },
  { doc: TS_AUTH, message: 'Agent is not permitted to authenticate (status: ' },
  { doc: TS_AUTH, message: 'Refresh: denylist write failed for jti ' },
  { doc: TS_AUTH, message: 'the presented refresh token was returned unchanged' },

  // docs/use-cases/: the review refusal and the workload enrolment refusals.
  { doc: UC_ENFORCE, message: 'pending_human_review' },
  { doc: UC_ENROL, message: 'enrolment refused' },
  { doc: UC_ENROL, message: 'token_invalid' },
  { doc: UC_ENROL, message: 'no_rule' },
  { doc: UC_ENROL, message: 'signature' },
  { doc: UC_ENROL, message: 'audience' },
  { doc: UC_ENROL, message: 'expired' },
  { doc: UC_ENROL, message: 'not_yet_valid' },
  { doc: UC_ENROL, message: 'tenant' },
  { doc: UC_ENROL, message: 'claims' },
  { doc: UC_ENROL, message: 'ambiguous_rule' },
  { doc: UC_ENROL, message: 'proof' },
  { doc: UC_ENROL, message: 'name_taken' },
  { doc: UC_ENROL, message: 'agent_not_active' },
  { doc: UC_ENROL, message: 'replayed' },
  { doc: UC_ENROL, message: 'not_configured' },
];

const KNOWN_GAPS: readonly Gap[] = [
  // README.md and docs/quick-start.md: the captured denial and the PyPI line.
  { doc: README, message: "Agent does not have permission for capability 'db:write' (allowed: [db:read])", source: 'built by fmt.Sprintf in apps/backend/internal/application/agent_service.go from the capability and the agent\'s grants; the fixed prefix is checked above' },
  { doc: README, message: "Capability 'db:write' pending admin approval (strict mode)", source: 'printed by the Python SDK (sdk/python/aim_sdk/client.py, console.info with the capability filled in), not by the server' },
  { doc: README, message: "AIM denied 'db:write'", source: 'the Python SDK\'s ActionDeniedError text (sdk/python/aim_sdk/enforcement.py), not the server\'s' },
  { doc: QUICK_START, message: 'Token rotated successfully', source: 'printed by the Python SDK (sdk/python/aim_sdk/oauth.py) on a rotated refresh token, not by the server' },
  { doc: QUICK_START, message: 'Critical action attempted', source: 'an illustrative alert in a code comment; the server raises no alert of this title' },
  { doc: QUICK_START, message: 'No recent history of this action', source: 'an illustrative alert in a code comment; the server raises no alert of this title' },
  { doc: QUICK_START, message: 'Trust score: 0.95 → 0.12 (SUSPICIOUS!)', source: 'an illustrative alert in a code comment; the server\'s trust alerts are titled "Trust Score Drop Detected for" and "Critical Trust Score Drop for"' },
  { doc: QUICK_START, message: 'Connection refused', source: 'the client\'s operating system error when nothing listens on the backend\'s port' },
  { doc: QUICK_START, message: 'Invalid private key', source: 'the Python SDK\'s "Invalid private key length" and "Invalid private key format" errors (sdk/python/aim_sdk/client.py), not the server\'s' },

  // docs/server-features.md: the log line with its counts in place of (...).
  { doc: SERVER_FEATURES, message: "Issuer revocation list: over the list client's bound (...). It is served whole.", source: 'printed by log.Printf in apps/backend/internal/application/issuer_revocation_list.go with the counts and bounds in place of (...); both fixed parts are checked above' },

  // docs/troubleshooting/: errors the pages show that no server code sends.
  { doc: TS_README, message: 'Token Expired', source: 'the page\'s "Authentication Failed: Token Expired" error is printed by no SDK or server code in this repository' },
  { doc: TS_README, message: 'Your SDK credentials have expired due to token rotation (security policy).', source: 'printed by no SDK or server code in this repository' },
  { doc: TS_README, message: 'Invalid credentials format', source: 'the page\'s "Authentication Failed: Invalid credentials format" error is printed by no SDK or server code in this repository' },
  { doc: TS_README, message: 'Verification error: Authentication failed', source: 'printed by the flight search example (examples/flight-search-agent/flight_agent.py, "Verification error: {e}") with the exception text; the server sends neither part' },
  { doc: TS_README, message: 'Connection refused (localhost:8080)', source: 'the client\'s operating system error when nothing listens on the backend\'s port' },
  { doc: TS_README, message: 'Failed to connect to PostgreSQL', source: 'the server logs "Failed to connect to database:" (apps/backend/cmd/server/main.go), not this text' },
  { doc: TS_README, message: "CORS policy: No 'Access-Control-Allow-Origin' header", source: 'printed by the browser, not by the server' },
  { doc: TS_README, message: 'jwt: signature is invalid', source: 'the JWT library the server uses (github.com/golang-jwt/jwt/v5) says "token signature is invalid"; no code in the repository prefixes it with "jwt: "' },
  { doc: TS_README, message: 'redis connection timeout', source: 'the Redis client\'s error wording, not text the server holds' },
  { doc: TS_AUTH, message: 'Token Expired', source: 'the page\'s "Authentication Failed: Token Expired" error is printed by no SDK or server code in this repository' },
  { doc: TS_AUTH, message: 'Invalid credentials format', source: 'printed by no SDK or server code in this repository' },
  { doc: TS_AUTH, message: 'Your agent credentials appear to be invalid or corrupted.', source: 'printed by no SDK or server code in this repository' },
  { doc: TS_AUTH, message: 'Request signature verification failed.', source: 'printed by no SDK or server code in this repository; the server answers "Invalid signature", checked above' },
  { doc: TS_AUTH, message: 'Signature Verification Failed', source: 'a heading naming the error; the server answers "Invalid signature", checked above' },
  { doc: TS_AUTH, message: 'Access Token Expired', source: 'a heading naming the error; the page\'s "Warning: Access token expired" is printed by no SDK or server code in this repository' },
  { doc: TS_AUTH, message: 'Access token expired', source: 'printed by no SDK or server code in this repository' },
  { doc: TS_AUTH, message: 'Agent is not permitted to authenticate (status: revoked)', source: 'built in apps/backend/internal/domain/agent.go from the fixed prefix (checked above) and the agent\'s status' },
  { doc: TS_AUTH, message: 'Token rotated successfully', source: 'printed by the Python SDK (sdk/python/aim_sdk/oauth.py), not by the server' },

  // docs/use-cases/: output the example code prints itself.
  { doc: UC_ENFORCE, message: 'network:fetch is denied by policy', source: 'printed by the example\'s own print and console.log, not by the server' },
  { doc: UC_EMBED, message: 'Delete operation blocked by policy', source: 'printed by the example\'s own print and console.log, not by the server' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const BACKEND = join(REPO_ROOT, 'apps', 'backend');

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

const docCache = new Map<string, string | null>();
function docText(doc: string): string | null {
  if (!docCache.has(doc)) {
    const full = join(REPO_ROOT, doc);
    docCache.set(doc, existsSync(full) ? readFileSync(full, 'utf8') : null);
  }
  return docCache.get(doc) ?? null;
}

const WHERE = 'apps/backend: Go source other than _test.go and SQL files, outside testdata/, tests/, testutil/ and internal/sdkgen/';

describe('server messages the README and docs quote', () => {
  it('reads backend source files', () => {
    expect(SOURCES.length).toBeGreaterThan(100);
    expect(SOURCES.some((f) => f.path.startsWith('apps/backend/migrations/'))).toBe(true);
  });

  it('holds the README quick start\'s four messages as entries or gaps', () => {
    const named = new Set([...QUOTED, ...KNOWN_GAPS].filter((q) => q.doc === README).map((q) => q.message));
    for (const message of [
      'Unverified Agent Action (Monitoring Mode)',
      'Agent not verified - all actions denied',
      'Capability Violation Detection',
      'default_policy',
    ]) {
      expect(named.has(message), message).toBe(true);
    }
  });

  it('lists each document and message once', () => {
    const seen = new Set<string>();
    const repeats: string[] = [];
    for (const q of [...QUOTED, ...KNOWN_GAPS]) {
      const key = `${q.doc}\u0000${q.message}`;
      if (seen.has(key)) repeats.push(`${q.doc}: ${q.message}`);
      seen.add(key);
    }
    expect(repeats, 'listed more than once, as an entry or a gap').toEqual([]);
  });

  it('every quoted message is still in its document and held by the backend', () => {
    const failures: string[] = [];
    for (const { doc, message } of QUOTED) {
      const text = docText(doc);
      if (text === null) {
        failures.push(`${doc}: the document does not exist`);
        continue;
      }
      if (!text.includes(message)) {
        failures.push(`${doc}: no longer quotes "${message}"; remove the entry or follow the document's new wording`);
      }
      if (holders(message).length === 0) {
        failures.push(
          `${doc} quotes "${message}", but no backend file holds it (searched ${WHERE}` +
            `${heldForms(message).length > 1 ? ', as a quoted string literal' : ''})`,
        );
      }
    }
    expect(failures).toEqual([]);
  });

  it('every listed gap is still quoted and still not held by the backend', () => {
    const failures: string[] = [];
    for (const { doc, message, source } of KNOWN_GAPS) {
      expect(source.length, `${doc}: "${message}" names no source`).toBeGreaterThan(0);
      const text = docText(doc);
      if (text === null) {
        failures.push(`${doc}: the document does not exist`);
        continue;
      }
      if (!text.includes(message)) {
        failures.push(`${doc}: no longer quotes "${message}"; remove the gap`);
      }
      const found = holders(message);
      if (found.length > 0) {
        failures.push(`${doc}: "${message}" is now held by ${found.join(', ')}; move it from KNOWN_GAPS to QUOTED`);
      }
    }
    expect(failures).toEqual([]);
  });
});
