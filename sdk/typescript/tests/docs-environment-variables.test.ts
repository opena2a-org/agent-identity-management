import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every environment variable the env example files and the docs offer to a
 * user is one some code reads from the environment.
 *
 * A variable that is documented and that nothing reads is a setting that
 * silently does nothing. docs-env-vars.test.ts looks for each name as a word
 * anywhere in the tree, so a test file, a comment or a compose file that only
 * mentions a name passes there. This file asks for a read.
 *
 * Offered names come from three places:
 *   (a) the keys of .env.example and .env.quickstart, commented-out keys
 *       included. Only the keys are read; no value is kept or printed;
 *   (b) in README.md and the Markdown under docs/, assignments inside fenced
 *       code blocks: `NAME=value`, `export NAME=value` and `-e NAME=value`;
 *   (c) in the same Markdown, inline code that is wholly an upper-case name
 *       with at least one underscore.
 *
 * A name is read when non-test source reads it from the environment:
 *   - Go under apps/backend (os.Getenv, os.LookupEnv, the getEnv helpers and
 *     an injected getenv), tests left out;
 *   - the dashboard under apps/web (process.env), tests left out;
 *   - the Python SDK's package, sdk/python/aim_sdk (os.environ, os.getenv, a
 *     helper that reads the environment with its own parameter, and a variable
 *     bound to os.environ in the same function);
 *   - the TypeScript SDK's source, sdk/typescript/src (process.env), tests
 *     left out;
 *   - a script under scripts/ ($NAME in shell, process.env, os.environ), its
 *     test scripts and test data left out.
 * Comments do not read, and neither does a line that sets a variable or only
 * mentions its name. A constant that holds a name counts when a read passes
 * the constant, and a name built at run time from such a constant or from a
 * literal that ends in `_` counts by its start.
 *
 * Three lists hold what is offered and is not read that way:
 *   - READ_OUTSIDE_SOURCE: the name takes effect through a program that is not
 *     this repository's source. A compose file hands it to a third-party
 *     image, as a variable of the image or as the host port the image's port
 *     is published at; each such entry names the file and the image, and the
 *     test checks that the image's service in that file still names it. The
 *     few entries with no file are read by a program the server is built
 *     with or run beside, which the entry names;
 *   - NOT_SETTINGS: the name is not an environment variable the docs offer
 *     as a setting: an inline-code name that is no environment variable at
 *     all, or a shell variable a fenced snippet sets for its own later lines.
 *     One line says what each is;
 *   - KNOWN_GAPS: today's gaps, each with the file that offers it. The trees
 *     above are the only readers: a gap whose name something else in the
 *     repository reads says so in its note.
 * A gap that no list holds fails. An entry of any list that is no longer
 * offered, or is now read, fails, so the lists can only shrink.
 */

/**
 * The three lists write each name in lower case, and the two functions here
 * give it its upper case back. docs-env-vars.test.ts takes a name written in
 * upper case in any file under sdk/ as read, this file included: a name
 * listed here as it is spelt would turn that test's own listed gaps stale.
 */
const WRITTEN_NAMES: string[] = [];

function asListed<T extends { name: string }>(entries: readonly T[]): readonly T[] {
  return entries.map((e) => {
    WRITTEN_NAMES.push(e.name);
    return { ...e, name: e.name.toUpperCase() };
  });
}

function asListedKeys(entries: Readonly<Record<string, string>>): Readonly<Record<string, string>> {
  WRITTEN_NAMES.push(...Object.keys(entries));
  return Object.fromEntries(Object.entries(entries).map(([name, what]) => [name.toUpperCase(), what]));
}

interface Outside {
  name: string;
  /** The compose file or Dockerfile that hands the name over. Absent when no file of the repository does. */
  file?: string;
  /** The third-party image that reads it, as the file names it; without a file, the program that reads it. */
  image: string;
}

const READ_OUTSIDE_SOURCE: readonly Outside[] = asListed([
  { name: 'aim_elasticsearch_port', file: 'docker-compose.yml', image: 'docker.elastic.co/elasticsearch/elasticsearch' },
  { name: 'aim_elasticsearch_transport_port', file: 'docker-compose.yml', image: 'docker.elastic.co/elasticsearch/elasticsearch' },
  { name: 'aim_grafana_port', file: 'docker-compose.yml', image: 'grafana/grafana' },
  { name: 'aim_loki_port', file: 'docker-compose.yml', image: 'grafana/loki' },
  { name: 'aim_minio_console_port', file: 'docker-compose.yml', image: 'minio/minio' },
  { name: 'aim_minio_port', file: 'docker-compose.yml', image: 'minio/minio' },
  { name: 'aim_nats_monitor_port', file: 'docker-compose.yml', image: 'nats' },
  { name: 'aim_nats_port', file: 'docker-compose.yml', image: 'nats' },
  { name: 'aim_prometheus_port', file: 'docker-compose.yml', image: 'prom/prometheus' },
  { name: 'gf_security_admin_password', file: 'docker-compose.yml', image: 'grafana/grafana' },
  { name: 'grafana_admin_password', file: 'docker-compose.yml', image: 'grafana/grafana' },
  { name: 'grafana_admin_user', file: 'docker-compose.yml', image: 'grafana/grafana' },
  // Not a third-party image: Compose hands it to the dashboard's own image as NEXT_PUBLIC_API_URL, which apps/web reads.
  { name: 'frontend_api_url', file: 'docker-compose.yml', image: 'ghcr.io/opena2a-org/aim-dashboard' },
  { name: 'gogc', image: 'the Go runtime of the server binary' },
  { name: 'gomaxprocs', image: 'the Go runtime of the server binary' },
  { name: 'pgpassword', image: 'psql, and lib/pq, the Postgres driver the server is built with' },
]);

/** Said of a name a fenced snippet assigns and then uses as `$NAME`; the test checks each offering file does. */
const SHELL_VARIABLE = 'shell variable the snippet sets for its own later lines';

/** name -> one line saying what it is. */
const NOT_SETTINGS: Readonly<Record<string, string>> = asListedKeys({
  admin_token: SHELL_VARIABLE,
  agent_id: SHELL_VARIABLE,
  agent_response: SHELL_VARIABLE,
  api_key: SHELL_VARIABLE,
  api_url: SHELL_VARIABLE,
  backup_dir: SHELL_VARIABLE,
  challenge_expired: 'an error code of the agent identity challenge answer',
  deny_attribute: 'an outcome of the authorize answer',
  deny_chain: 'an outcome of the authorize answer',
  deny_context: 'an outcome of the authorize answer',
  https_proxy: 'an environment variable named only to say outgoing requests ignore it',
  http_proxy: 'an environment variable named only to say outgoing requests ignore it',
  input_needed: 'a state of an A2A task',
  lifetime_too_long: 'a reason of the credential check answer',
  manifest_unknown: 'an error code of a Docker registry, quoted for withdrawn image tags',
  mcp_id: SHELL_VARIABLE,
  nonce_replay: 'an error code of the agent identity challenge answer',
  not_a_credential: 'a reason of the credential check answer',
  not_yet_valid: 'a reason of the credential check answer',
  parse_error: 'an error code of the agent identity challenge answer, and a reason of the credential check',
  revocation_unknown: 'a reason of the credential check answer',
  revoked_agent: 'a violation the A2A security check lists',
  second_signature_missing: 'a reason of the credential check answer',
  signature_invalid: 'an error code of the agent identity challenge answer, and a reason of the credential check',
  timestamp: SHELL_VARIABLE,
  token: SHELL_VARIABLE,
  unsupported_version: 'a reason of the credential check answer',
  untrusted_issuer: 'a reason of the credential check answer',
  untrusted_key: 'an error code of the agent identity challenge answer',
  v: SHELL_VARIABLE,
  workload_enroll: 'the common start of the WORKLOAD_ENROLL_ variables, which name the lines of an .env file',
  x: SHELL_VARIABLE,
});

interface Gap {
  name: string;
  /** The file that offers the variable. */
  file: string;
  /** What reads the name outside the trees this test takes as readers, when something does. */
  note?: string;
}

const KNOWN_GAPS: readonly Gap[] = asListed([
  { name: 'aim_client_id', file: 'docs/sdk/java.md', note: 'the Java SDK under sdk/java reads it' },
  { name: 'aim_client_secret', file: 'docs/sdk/java.md', note: 'the Java SDK under sdk/java reads it' },
  { name: 'aim_env', file: 'docs/troubleshooting/authentication.md' },
  { name: 'aim_refresh_token', file: 'docs/sdk/java.md', note: 'the Java SDK under sdk/java reads it' },
  { name: 'aim_sdk_spec', file: 'docs/testing/release-smoke.md', note: 'sdk/typescript/scripts/release-smoke.sh reads it' },
  { name: 'aim_sdk_token_id', file: 'docs/sdk/java.md', note: 'the Java SDK under sdk/java reads it' },
  { name: 'aim_smoke_base_url', file: 'docs/testing/release-smoke.md', note: 'sdk/typescript/scripts/release-smoke.sh reads it' },
  { name: 'backend_url', file: 'docs/guides/QUICK_START.md', note: 'only the backend integration tests read it' },
  { name: 'database_ssl_mode', file: 'docs/guides/INSTALLATION.md' },
  { name: 'demo_forbidden_file', file: 'docs/demo/README.md', note: 'docs/demo/render.sh and docs/demo/lib/lint.mjs read it' },
  { name: 'elasticsearch_url', file: 'docs/DEPLOYMENT.md' },
  { name: 'enable_alerts', file: 'docs/DEPLOYMENT.md' },
  { name: 'enable_audit_logging', file: 'docs/DEPLOYMENT.md' },
  { name: 'enable_compliance_reports', file: 'docs/DEPLOYMENT.md' },
  { name: 'enable_cors', file: 'docs/guides/INSTALLATION.md' },
  { name: 'enable_webhooks', file: 'docs/DEPLOYMENT.md' },
  { name: 'flightaware_api_key', file: 'docs/examples/flight-tracker.md', note: "a third-party service's key, read by the example agent the page shows" },
  { name: 'initial_admin_email', file: 'docs/guides/BOOTSTRAP_GUIDE.md' },
  { name: 'initial_admin_password', file: 'docs/guides/BOOTSTRAP_GUIDE.md' },
  { name: 'initial_org_name', file: 'docs/guides/BOOTSTRAP_GUIDE.md' },
  { name: 'loki_enabled', file: 'docs/DEPLOYMENT.md' },
  { name: 'minio_access_key', file: 'docs/DEPLOYMENT.md' },
  { name: 'minio_bucket', file: 'docs/DEPLOYMENT.md' },
  { name: 'minio_endpoint', file: 'docs/DEPLOYMENT.md' },
  { name: 'minio_secret_key', file: 'docs/DEPLOYMENT.md' },
  { name: 'minio_use_ssl', file: 'docs/DEPLOYMENT.md' },
  { name: 'nats_url', file: 'docs/DEPLOYMENT.md' },
  { name: 'openweather_api_key', file: 'docs/examples/weather-agent.md', note: "a third-party service's key, read by the example agent the page shows" },
  { name: 'prometheus_enabled', file: 'docs/DEPLOYMENT.md' },
  { name: 'rate_limit_enabled', file: 'docs/DEPLOYMENT.md' },
  { name: 'rate_limit_requests_per_minute', file: 'docs/DEPLOYMENT.md' },
  { name: 'redis_tls_enabled', file: 'docs/guides/INSTALLATION.md' },
  { name: 'redis_url', file: 'docs/DEPLOYMENT.md' },
  { name: 'serper_api_key', file: 'docs/integrations/crewai.md', note: "a third-party service's key, read by the example agent the page shows" },
  { name: 'test_admin_password', file: 'docs/guides/QUICK_START.md', note: 'only the backend integration tests read it' },
  { name: 'test_base_url', file: 'docs/guides/QUICK_START.md', note: 'only the backend integration tests read it' },
  { name: 'tls_cert_file', file: 'docs/guides/INSTALLATION.md' },
  { name: 'tls_enabled', file: 'docs/guides/INSTALLATION.md' },
  { name: 'tls_key_file', file: 'docs/guides/INSTALLATION.md' },
  { name: 'token_rotation_enabled', file: 'docs/troubleshooting/authentication.md' },
  { name: 'trust_score_min_high', file: 'docs/DEPLOYMENT.md' },
  { name: 'trust_score_min_low', file: 'docs/DEPLOYMENT.md' },
  { name: 'trust_score_min_medium', file: 'docs/DEPLOYMENT.md' },
]);

const REPO_ROOT = join(__dirname, '..', '..', '..');
const ENV_FILES = ['.env.example', '.env.quickstart'];
const LEFT_OUT = new Set([
  'node_modules', 'dist', 'build', 'out', '.next', 'coverage', 'vendor',
  '.venv', 'venv', '__pycache__', 'target', '.git', '.turbo', 'site-packages',
]);
const MAX_BYTES = 2_000_000;

function repoFiles(): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  }).toString('utf8');
  return out
    .split('\0')
    .filter((f) => f && !f.split('/').some((s) => LEFT_OUT.has(s)) && existsSync(join(REPO_ROOT, f)));
}

function readText(file: string): string | null {
  const p = join(REPO_ROOT, file);
  try {
    if (statSync(p).size > MAX_BYTES) return null;
    const text = readFileSync(p, 'utf8');
    return text.includes('\0') ? null : text;
  } catch {
    return null;
  }
}

// ---------------------------------------------------------------------------
// The names offered
// ---------------------------------------------------------------------------

const ENV_NAME = '[A-Z][A-Z0-9_]*';

/** The keys of an env example file, `# NAME=` keys included. Values are dropped here. */
function envFileKeys(text: string): string[] {
  const keys: string[] = [];
  for (const line of text.split(/\r?\n/)) {
    const m = new RegExp(`^\\s*#?\\s*(?:export\\s+)?(${ENV_NAME})=`).exec(line);
    if (m) keys.push(m[1]);
  }
  return keys;
}

/** The names a Markdown text offers: assignments in fenced blocks, and inline-code names. */
function markdownNames(text: string): { assigned: string[]; inline: string[] } {
  const assigned: string[] = [];
  const inline: string[] = [];
  let fence: string | null = null;
  for (const line of text.split(/\r?\n/)) {
    const f = /^\s*(```+|~~~+)/.exec(line);
    if (f) {
      if (fence === null) fence = f[1][0];
      else if (f[1][0] === fence) fence = null;
      continue;
    }
    if (fence !== null) {
      const m = new RegExp(`^\\s*(?:\\$\\s+)?(?:export\\s+)?(${ENV_NAME})=`).exec(line);
      if (m) assigned.push(m[1]);
      for (const e of line.matchAll(new RegExp(`(?:^|\\s)-e\\s+["']?(${ENV_NAME})=`, 'g'))) assigned.push(e[1]);
    } else {
      for (const c of line.matchAll(/`([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)`/g)) inline.push(c[1]);
    }
  }
  return { assigned, inline };
}

function isOfferingMarkdown(file: string): boolean {
  return /\.(md|mdx|markdown)$/i.test(file) && (file === 'README.md' || file.startsWith('docs/'));
}

interface Offered {
  /** name -> the files that offer it. */
  all: Map<string, Set<string>>;
  /** The names some Markdown file offers as inline code. */
  inline: Set<string>;
}

function collectOffered(files: string[]): Offered {
  const all = new Map<string, Set<string>>();
  const inline = new Set<string>();
  const add = (name: string, file: string) => {
    if (!all.has(name)) all.set(name, new Set());
    all.get(name)!.add(file);
  };
  for (const f of ENV_FILES) {
    const t = readText(f);
    if (t !== null) envFileKeys(t).forEach((n) => add(n, f));
  }
  for (const f of files) {
    if (!isOfferingMarkdown(f)) continue;
    const t = readText(f);
    if (t === null) continue;
    const names = markdownNames(t);
    names.assigned.forEach((n) => add(n, f));
    names.inline.forEach((n) => {
      add(n, f);
      inline.add(n);
    });
  }
  return { all, inline };
}

// ---------------------------------------------------------------------------
// The names read
// ---------------------------------------------------------------------------

type Language = 'go' | 'js' | 'python' | 'shell';

function isTestPath(file: string): boolean {
  const base = file.slice(file.lastIndexOf('/') + 1);
  return (
    /(^|\/)(tests?|__tests__|__mocks__|e2e|testdata|fixtures)\//.test(file) ||
    /_test\.go$/.test(base) ||
    /\.(test|spec)\.[cm]?[jt]sx?$/.test(base) ||
    /^(test[-_]|conftest\.py$)/.test(base) ||
    /_test\.py$/.test(base) ||
    /^(playwright|vitest|jest)\.config\./.test(base)
  );
}

/** The language a file is read as when it is non-test source of a reader tree, else null. */
function readerLanguage(file: string): Language | null {
  if (isTestPath(file)) return null;
  const js = /\.[cm]?[jt]sx?$/.test(file);
  if (file.startsWith('apps/backend/')) return file.endsWith('.go') ? 'go' : null;
  if (file.startsWith('apps/web/')) return js ? 'js' : null;
  if (file.startsWith('sdk/python/aim_sdk/')) return file.endsWith('.py') ? 'python' : null;
  if (file.startsWith('sdk/typescript/src/')) return js ? 'js' : null;
  if (file.startsWith('scripts/')) {
    if (file.endsWith('.sh')) return 'shell';
    if (file.endsWith('.py')) return 'python';
    if (js) return 'js';
  }
  return null;
}

/** The text without its whole-line comments and block comments. */
function withoutComments(text: string, language: Language): string {
  let t = text;
  if (language === 'go' || language === 'js') t = t.replace(/\/\*[\s\S]*?\*\//g, '');
  const comment = language === 'go' || language === 'js' ? /^\s*\/\// : /^\s*#/;
  return t
    .split(/\r?\n/)
    .filter((line) => !comment.test(line))
    .join('\n');
}

const NAME_OR_IDENT = `(?:["'\`](${ENV_NAME})["'\`]|([A-Za-z_][A-Za-z0-9_.]*))`;

/**
 * Where a language reads the environment. Each pattern ends at the name read:
 * group 1 is a quoted name, group 2 an identifier that holds one.
 */
function readingPatterns(text: string, language: Exclude<Language, 'shell'>): RegExp[] {
  if (language === 'go') {
    const patterns = [
      // os.Getenv(NAME), os.LookupEnv(NAME), getEnv(NAME, ...), getEnvAsInt(NAME, ...), an injected getenv(NAME)
      new RegExp(`(?:\\b[gG]et[eE]nv[A-Za-z]*|\\bLookupEnv)\\(\\s*${NAME_OR_IDENT}`, 'g'),
      // helper(getenv, NAME, ...): the helper reads NAME through the getenv it is given
      new RegExp(`\\(\\s*getenv\\s*,\\s*${NAME_OR_IDENT}`, 'g'),
    ];
    // lookup(NAME) where lookup is os.LookupEnv, or a lookupFunc the caller hands it in as.
    if (/\b(?:LookupEnv|lookupFunc)\b/.test(text)) patterns.push(new RegExp(`\\blookup\\(\\s*${NAME_OR_IDENT}`, 'g'));
    // An extension's section reader (ext/config Reader) reads the name it is given.
    if (/\bconfig\.Reader\b/.test(text)) patterns.push(new RegExp(`\\b[a-z][A-Za-z0-9_]*\\.(?:String|Int|Duration)\\(\\s*${NAME_OR_IDENT}`, 'g'));
    return patterns;
  }
  if (language === 'python') {
    return [
      new RegExp(`\\b(?:environ\\.get|environ\\.pop|getenv)\\(\\s*${NAME_OR_IDENT}`, 'g'),
      new RegExp(`\\benviron\\[\\s*${NAME_OR_IDENT}\\s*\\](?!\\s*=[^=])`, 'g'),
      new RegExp(`${NAME_OR_IDENT}\\s+(?:not\\s+)?in\\s+(?:os\\.)?environ\\b`, 'g'),
    ];
  }
  return [
    new RegExp(`\\bprocess\\.env\\.(${ENV_NAME})\\b(?!\\s*=[^=])`, 'g'),
    new RegExp(`\\bprocess\\.env\\[\\s*${NAME_OR_IDENT}\\s*\\](?!\\s*=[^=])`, 'g'),
  ];
}

// Python reads the environment in two more forms: through a helper, and through
// a variable bound to os.environ. Both are found by reading the source.

const PYTHON_STRING = `"(?:\\\\.|[^"\\\\\\n])*"|'(?:\\\\.|[^'\\\\\\n])*'`;

/** Python text without its comments, and with its triple-quoted strings emptied. Line breaks stay. */
function pythonCode(text: string): string {
  const skipped = new RegExp(`("""|''')[\\s\\S]*?\\1|${PYTHON_STRING}|#[^\\n]*`, 'g');
  return text.replace(/\r\n/g, '\n').replace(skipped, (s: string, triple?: string) => {
    if (triple) return `""${s.replace(/[^\n]/g, '')}`;
    return s.startsWith('#') ? '' : s;
  });
}

/** The code split at a character, where that stands outside every string and bracket. */
function splitOutside(code: string, at: ',' | '\n'): string[] {
  const parts = [''];
  let depth = 0;
  for (const [t] of code.matchAll(new RegExp(`${PYTHON_STRING}|[\\s\\S]`, 'g'))) {
    if ('([{'.includes(t)) depth++;
    else if (')]}'.includes(t)) depth--;
    if (t === at && depth <= 0) parts.push('');
    else parts[parts.length - 1] += t;
  }
  return parts;
}

/** What stands between the bracket at `open` and the one that closes it. */
function insideBrackets(code: string, open: number): string {
  let depth = 0;
  let inside = '';
  for (const [t] of code.slice(open).matchAll(new RegExp(`${PYTHON_STRING}|[\\s\\S]`, 'g'))) {
    if ('([{'.includes(t)) depth++;
    else if (')]}'.includes(t) && --depth === 0) return inside.slice(1);
    inside += t;
  }
  return '';
}

interface PythonFunction {
  name: string;
  /** Its first parameter is self or cls, so it is called as `self.name(...)`. */
  method: boolean;
  /** The parameters a call can pass by position, self and cls left out. */
  positional: string[];
  keywordOnly: string[];
  /** The function's own code: the functions defined inside it are left out. */
  body: string;
}

function pythonFunctions(code: string): PythonFunction[] {
  const spans = [...code.matchAll(/^([ \t]*)(?:async[ \t]+)?def[ \t]+(\w+)[ \t]*\(/gm)].map((m) => {
    const open = m.index! + m[0].length - 1;
    const header = insideBrackets(code, open);
    const from = open + header.length + 2;
    // The body ends before the first line indented no deeper than the def.
    const length = code.slice(from).search(new RegExp(`\\n(?!${m[1]}[ \\t])[ \\t]*\\S`));
    return { name: m[2], header, start: m.index!, from, to: length < 0 ? code.length : from + length };
  });
  return spans.map(({ name, header, from, to }) => {
    const params = splitOutside(header, ',').map((p) => p.trim().replace(/\s*[:=][\s\S]*$/, '')).filter((p) => p && p !== '/');
    const method = params[0] === 'self' || params[0] === 'cls';
    if (method) params.shift();
    const star = params.findIndex((p) => p.startsWith('*'));
    let body = code.slice(from, to);
    for (const inner of spans) if (inner.start >= from && inner.to <= to) body = body.replace(code.slice(inner.start, inner.to), () => '');
    return {
      name,
      method,
      positional: star < 0 ? params : params.slice(0, star),
      keywordOnly: star < 0 ? [] : params.slice(star).filter((p) => !p.startsWith('*')),
      body,
    };
  });
}

const PYTHON_ENVIRON = '(?:_?os\\.)?environ';

/**
 * Whether the value of an expression can be os.environ itself or a copy of it:
 * `os.environ if env is None else env`, `dict(os.environ)`. A value taken out
 * of it, `os.environ["NAME"]`, is not, and neither is what another call returns.
 */
function isEnvironMapping(expression: string): boolean {
  let e = expression.replace(new RegExp(PYTHON_STRING, 'g'), '""').replace(/\.copy\(\s*\)/g, '');
  for (let before = ''; before !== e; ) {
    before = e;
    e = e.replace(/([\w.]*)(\s*)\(([^()]*)\)(\s*[.[])?/g, (_, callee: string, space: string, inside: string, after?: string) => {
      if (after || !/^(?:dict|if|else|and|or|)$/.test(callee)) return `_${after ?? ''}`;
      return `${callee}${space}{${inside}}`;
    });
  }
  return new RegExp(`(?<![\\w.])(?<!\\bin\\s+)${PYTHON_ENVIRON}\\b(?!\\s*[.[])`).test(e);
}

/** The variables a function's own code binds to os.environ. */
function boundToEnviron(body: string): string[] {
  if (!/\benviron\b/.test(body)) return [];
  return splitOutside(body, '\n').flatMap((statement) => {
    const m = /^\s*([A-Za-z_]\w*)\s*(?::[^=]+)?=(?!=)([\s\S]*)$/.exec(statement);
    return m && isEnvironMapping(m[2]) ? [m[1]] : [];
  });
}

/** `mapping.get(NAME)`, `mapping[NAME]` and `NAME in mapping`; not a line that sets or deletes the key. */
function mappingReads(mapping: string, name: string): RegExp[] {
  return [
    new RegExp(`(?<![\\w.])${mapping}\\.get\\(\\s*${name}\\s*[,)]`, 'g'),
    new RegExp(`(?<![\\w.])(?<!\\bdel\\s+)${mapping}\\[\\s*${name}\\s*\\](?!\\s*=[^=])`, 'g'),
    new RegExp(`(?<![\\w.])(?<!\\bfor\\s+)${name}\\s+(?:not\\s+)?in\\s+${mapping}\\b(?!\\s*[.([])`, 'g'),
  ];
}

/** A function that reads the environment with one of its own parameters. */
interface PythonHelper {
  name: string;
  method: boolean;
  param: string;
  /** The place of the parameter in a call, or -1 when it is passed by keyword only. */
  at: number;
}

function pythonHelpers(functions: PythonFunction[]): PythonHelper[] {
  const readsWith = ({ body }: PythonFunction, param: string) =>
    // A parameter given another value first is not what the caller passed.
    !new RegExp(`^\\s*${param}\\s*(?::[^=\\n]+)?=(?!=)`, 'm').test(body) &&
    [
      new RegExp(`(?<![\\w.])(?:_?os\\.)?getenv\\(\\s*${param}\\s*[,)]`),
      ...[PYTHON_ENVIRON, ...boundToEnviron(body)].flatMap((mapping) => mappingReads(mapping, param)),
    ].some((read) => read.test(body));
  const found = functions
    .filter((f) => /\b(?:environ|getenv)\b/.test(f.body))
    .flatMap((f) =>
      [...f.positional, ...f.keywordOnly]
        .filter((param) => readsWith(f, param))
        .map((param) => ({ of: f, helper: { name: f.name, method: f.method, param, at: f.positional.indexOf(param) } })),
    );
  // Where a file defines the name more than once, each definition has to read with that parameter.
  return found
    .filter(({ helper: h }) => functions.every((f) => f.name !== h.name || f.method !== h.method || found.some((o) => o.of === f && o.helper.param === h.param)))
    .map(({ helper }) => helper);
}

/** The helpers a Python file takes from other files with `from module import helper`, by the name it gives them. */
function importedHelpers(file: string, text: string, helpers: ReadonlyMap<string, PythonHelper[]>): PythonHelper[] {
  const found: PythonHelper[] = [];
  for (const m of pythonCode(text).matchAll(/\bfrom\s+(\.*)([\w.]*)\s+import\s+(?:\(([^)]*)\)|([^\n]+))/g)) {
    // One dot is the file's own folder, each further dot the folder above.
    const folder = file.split('/').slice(0, -Math.max(m[1].length, 1));
    const module = [...(m[1] ? folder : []), ...m[2].split('.').filter(Boolean)].join('/');
    const isModule = (f: string) => [`${module}.py`, `${module}/__init__.py`].some((p) => (m[1] ? f === p : `/${f}`.endsWith(`/${p}`)));
    const names = (m[3] ?? m[4]).split(',').map((n) => n.trim().split(/\s+as\s+/));
    for (const [definedIn, defined] of helpers) {
      if (!isModule(definedIn)) continue;
      for (const [name, alias] of names) found.push(...defined.filter((h) => !h.method && h.name === name).map((h) => ({ ...h, name: alias ?? name })));
    }
  }
  return found;
}

/** The reads of the two forms in one Python text: group 1 is a quoted name, group 2 an identifier that holds one. */
function pythonFormReads(text: string, imported: readonly PythonHelper[]): RegExpMatchArray[] {
  const code = pythonCode(text);
  const functions = pythonFunctions(code);
  const found: RegExpMatchArray[] = [];
  for (const { body } of functions) {
    for (const mapping of boundToEnviron(body)) {
      for (const read of mappingReads(mapping, NAME_OR_IDENT)) found.push(...body.matchAll(read));
    }
  }
  // A function the file defines itself is the one its calls reach, not an imported one of the same name.
  const helpers = [...pythonHelpers(functions), ...imported.filter((h) => !functions.some((f) => !f.method && f.name === h.name))];
  for (const h of helpers) {
    for (const call of code.matchAll(new RegExp(`(?<![\\w.])(?<!\\bdef\\s+)${h.method ? '(?:self|cls)\\.' : ''}${h.name}\\(`, 'g'))) {
      const args = splitOutside(insideBrackets(code, call.index! + call[0].length - 1), ',').map((a) => a.trim());
      const keyword = new RegExp(`^${h.param}\\s*=(?!=)\\s*`);
      const byKeyword = args.find((a) => keyword.test(a));
      const byPlace = h.at >= 0 && !args.slice(0, h.at + 1).some((a) => /^\*|^\w+\s*=(?!=)/.test(a)) ? args[h.at] : undefined;
      const name = new RegExp(`^${NAME_OR_IDENT}$`).exec(byKeyword?.replace(keyword, '') ?? byPlace ?? '');
      if (name) found.push(name);
    }
  }
  return found;
}

interface Reads {
  /** Names read from the environment. */
  names: Set<string>;
  /** Prefixes of names a reader composes, as `"AIM_SIGNING_KEY_" + purpose`. */
  prefixes: Set<string>;
}

/** A constant that holds a name, or the start of one: `ident = "NAME"`, `ident: "NAME"`, `ident := "NAME_" + x`. */
interface Constant {
  ident: string;
  value: string;
  /** The name is the start of a longer one: the literal ends in `_`, or `ident + "_"` is built from it. */
  prefix: boolean;
}

interface SourceReads {
  /** Names the text reads from the environment by a quoted name. */
  names: string[];
  /** Identifiers the text reads from the environment by: the last part of `pkg.Ident`. */
  idents: string[];
  constants: Constant[];
}

/** What one source text reads from the environment. Comments read nothing. `imported`: the helpers a Python text imports. */
function readsOfSource(text: string, language: Language, imported: readonly PythonHelper[] = []): SourceReads {
  const code = withoutComments(text, language);
  const names: string[] = [];
  const idents: string[] = [];
  const constants: Constant[] = [];
  if (language === 'shell') {
    const assigned = new Set<string>();
    // NAME=..., local NAME=..., for NAME in ..., read NAME: the script gives NAME its value.
    const sets = [
      `(?:^|[;&|(]|\\b(?:local|readonly|declare|export)\\s)\\s*(${ENV_NAME})=`,
      `\\bfor\\s+(${ENV_NAME})\\s+in\\b`,
      `\\bread\\s+(?:-[A-Za-z]+\\s+)*(${ENV_NAME})\\b`,
    ];
    for (const set of sets) for (const m of code.matchAll(new RegExp(set, 'gm'))) assigned.add(m[1]);
    // ${NAME:-default}, ${NAME:?message} and the like take the value from the environment.
    for (const m of code.matchAll(new RegExp(`\\$\\{(${ENV_NAME}):?[-=?+]`, 'g'))) names.push(m[1]);
    // $NAME and ${NAME} read the environment when the script never sets NAME itself.
    for (const m of code.matchAll(new RegExp(`\\$(?:\\{(${ENV_NAME})\\}|(${ENV_NAME})\\b)`, 'g'))) {
      const name = m[1] ?? m[2];
      if (!assigned.has(name)) names.push(name);
    }
    return { names, idents, constants };
  }
  const found = readingPatterns(code, language).flatMap((pattern): RegExpMatchArray[] => [...code.matchAll(pattern)]);
  if (language === 'python') found.push(...pythonFormReads(text, imported));
  for (const m of found) {
    if (m[1]) names.push(m[1]);
    else if (m[2]) idents.push(m[2].slice(m[2].lastIndexOf('.') + 1));
  }
  if (language === 'js') {
    for (const m of code.matchAll(/\{([^{}]*)\}\s*=\s*process\.env\b/g)) names.push(...(m[1].match(new RegExp(`\\b${ENV_NAME}\\b`, 'g')) ?? []));
  }
  const constant = new RegExp(`\\b([A-Za-z_][A-Za-z0-9_]*)\\s*(?::\\s*[A-Za-z_.]+\\s*)?(?::?=|:)\\s*["'\`](${ENV_NAME})["'\`]`, 'g');
  for (const m of code.matchAll(constant)) {
    const built = new RegExp(`\\b${m[1]}\\s*\\+\\s*["'\`]_["'\`]`).test(code);
    constants.push({ ident: m[1], value: m[2], prefix: m[2].endsWith('_') });
    if (built) constants.push({ ident: m[1], value: `${m[2]}_`, prefix: true });
  }
  return { names, idents, constants };
}

/** An identifier long enough to be one constant's own name across the files of a language. */
const OWN_NAME_LENGTH = 8;

function collectReads(files: string[]): Reads {
  const reads: Reads = { names: new Set(), prefixes: new Set() };
  const take = (c: Constant) => (c.prefix ? reads.prefixes : reads.names).add(c.value);
  const across = new Map<Language, { idents: Set<string>; constants: Constant[] }>();
  const helpers = new Map<string, PythonHelper[]>();
  for (const f of files) {
    if (readerLanguage(f) !== 'python') continue;
    const defined = pythonHelpers(pythonFunctions(pythonCode(readText(f) ?? '')));
    if (defined.length > 0) helpers.set(f, defined);
  }
  for (const f of files) {
    const language = readerLanguage(f);
    if (language === null) continue;
    const t = readText(f);
    if (t === null) continue;
    const found = readsOfSource(t, language, language === 'python' ? importedHelpers(f, t, helpers) : []);
    found.names.forEach((n) => reads.names.add(n));
    // A constant read by its identifier in the file that defines it.
    const here = new Set(found.idents);
    for (const c of found.constants) if (here.has(c.ident)) take(c);
    if (!across.has(language)) across.set(language, { idents: new Set(), constants: [] });
    found.idents.forEach((i) => across.get(language)!.idents.add(i));
    across.get(language)!.constants.push(...found.constants);
  }
  // A constant defined in one file and read by its identifier in another of the same language.
  for (const { idents, constants } of across.values()) {
    for (const c of constants) if (c.ident.length >= OWN_NAME_LENGTH && idents.has(c.ident)) take(c);
  }
  return reads;
}

function isRead(name: string, reads: Reads): boolean {
  if (reads.names.has(name)) return true;
  for (const p of reads.prefixes) if (name.startsWith(p) && name.length > p.length) return true;
  return false;
}

/** The comparison: the names, among those offered, that nothing reads. */
function unread(offered: Iterable<string>, reads: Reads): string[] {
  return [...offered].filter((n) => !isRead(n, reads)).sort();
}

// ---------------------------------------------------------------------------
// The names a compose file or Dockerfile hands to a third-party image
// ---------------------------------------------------------------------------

/** Text without its `#` comments, whole-line or after a space. */
function withoutHashComments(text: string): string {
  return text
    .split(/\r?\n/)
    .map((line) => line.replace(/(^|\s)#.*$/, '$1'))
    .join('\n');
}

/**
 * Whether the file names the variable where it names the image: in the image's
 * service of a compose file, or anywhere in a Dockerfile. Comments do not count.
 */
function handsOver(file: string, name: string, image: string, text: string | null = readText(file)): boolean {
  if (text === null) return false;
  const t = withoutHashComments(text);
  const word = new RegExp(`(^|[^A-Za-z0-9_])${name}([^A-Za-z0-9_]|$)`);
  if (!/\.ya?ml$/.test(file)) return t.includes(image) && word.test(t);
  // A compose service is a block that starts at a two-space key.
  const services = t.split(/\n(?= {2}[A-Za-z0-9_.-]+:[ \t]*\n)/);
  return services.some((b) => b.split('\n').some((l) => /^\s*image:/.test(l) && l.includes(image)) && word.test(b));
}

// ---------------------------------------------------------------------------

const files = repoFiles();
const offered = collectOffered(files);
const reads = collectReads(files);
const pair = (file: string, name: string) => `${file} ${name}`;

describe('environment variables the env example files and the docs offer', () => {
  it('reports a made-up name that nothing reads', () => {
    const made = ['AIM', 'NOTHING', 'READS', 'THIS', '5040'].join('_');
    expect(isRead(made, reads)).toBe(false);
    expect(unread([made, 'JWT_SECRET'], reads)).toEqual([made]);
    // The collectors see it where it is offered, and the readers where it is read.
    const fenced = ['```bash', `export ${made}=1`, `docker run -e ${made}_TOO=1 image`, '```'].join('\n');
    expect(markdownNames(fenced).assigned).toEqual([made, `${made}_TOO`]);
    expect(markdownNames(`Set \`${made}\` first.`).inline).toEqual([made]);
    expect(envFileKeys(`${made}=1\n# ${made}_TOO=2\n`)).toEqual([made, `${made}_TOO`]);
    // A comment, a test's Setenv and a bare mention read nothing; a read does.
    const notRead = `// os.Getenv("${made}")\nos.Setenv("${made}", "1")\nvar hint = "set ${made}"`;
    expect(readsOfSource(notRead, 'go').names).toEqual([]);
    expect(readsOfSource(`v := os.Getenv("${made}")`, 'go').names).toEqual([made]);
    expect(readsOfSource(`const v = process.env.${made};`, 'js').names).toEqual([made]);
    expect(readsOfSource(`v = os.environ.get("${made}")`, 'python').names).toEqual([made]);
    expect(readsOfSource(`echo "\${${made}:-none}"`, 'shell').names).toEqual([made]);
    expect(readsOfSource(`${made}=1\necho "$${made}"`, 'shell').names).toEqual([]);
    // A constant that holds the name is read where a read passes the constant.
    const held = readsOfSource(`const madeUpEnv = "${made}"\nfunc f() string { return os.Getenv(madeUpEnv) }`, 'go');
    expect(held.idents).toEqual(['madeUpEnv']);
    expect(held.constants).toEqual([{ ident: 'madeUpEnv', value: made, prefix: false }]);
  });

  const madeUp = ['AIM', 'MADE', 'UP', '5084'].join('_');
  const python = (...lines: string[]) => readsOfSource(lines.join('\n'), 'python');

  it('reads a name a Python file passes to a helper that reads the environment with its parameter', () => {
    const helper = ['def _flag(name: str, default: bool = False) -> bool:', '    """Say whether it is set."""', '    raw = os.environ.get(name)', '    return default if raw is None else raw == "1"', ''];
    expect(python(...helper, `on = _flag("${madeUp}", default=True)`).names).toEqual([madeUp]);
    expect(python(...helper, `on = _flag(default=True, name="${madeUp}")`).names).toEqual([madeUp]);
    // The other ways a helper reads, a parameter that is not the first, and a method.
    expect(python('def _text(name):', '    return os.getenv(name, "")', `v = _text("${madeUp}")`).names).toEqual([madeUp]);
    expect(python('def _must(name):', '    return os.environ[name]', `v = _must("${madeUp}")`).names).toEqual([madeUp]);
    expect(python('def _or(default, name):', '    return os.environ.get(name) or default', `v = _or("${madeUp}_NOT", "${madeUp}")`).names).toEqual([madeUp]);
    expect(python('class A:', '    def _text(self, name):', '        return os.getenv(name)', '    def b(self):', `        return self._text("${madeUp}")`).names).toEqual([madeUp]);
    // A constant that holds the name.
    const held = python(...helper, `MADE_UP_ENV = "${madeUp}"`, 'on = _flag(MADE_UP_ENV)');
    expect(held.idents).toContain('MADE_UP_ENV');
    expect(held.constants).toContainEqual({ ident: 'MADE_UP_ENV', value: madeUp, prefix: false });
    // A helper another file defines is one where it is imported from that file, and only there.
    const helpers = new Map([['pkg/flags.py', pythonHelpers(pythonFunctions(pythonCode(helper.join('\n'))))]]);
    const caller = (from: string) => `from ${from} import _flag as flag\non = flag("${madeUp}")`;
    const inPkg = (text: string) => readsOfSource(text, 'python', importedHelpers('pkg/caller.py', text, helpers)).names;
    expect(inPkg(caller('.flags'))).toEqual([madeUp]);
    expect(inPkg(caller('pkg.flags'))).toEqual([madeUp]);
    expect(inPkg(caller('.other'))).toEqual([]);
  });

  it('reads a name a Python function takes from a variable it binds to os.environ', () => {
    const bound = (...lines: string[]) => python('def f(env=None):', '    source = os.environ if env is None else env', ...lines.map((l) => `    ${l}`));
    expect(bound(`return source.get("${madeUp}")`).names).toEqual([madeUp]);
    expect(bound(`return source["${madeUp}"]`).names).toEqual([madeUp]);
    expect(bound(`return "${madeUp}" in source`).names).toEqual([madeUp]);
    expect(python('def f():', '    env = dict(os.environ)', `    return env.get("${madeUp}")`).names).toEqual([madeUp]);
    const held = python(`ENV_VAR = "${madeUp}"`, 'def f(env=None):', '    source = os.environ if env is None else env', '    return source.get(ENV_VAR)');
    expect(held.idents).toEqual(['ENV_VAR']);
    expect(held.constants).toEqual([{ ident: 'ENV_VAR', value: madeUp, prefix: false }]);
    // Setting or deleting the key reads nothing.
    expect(bound(`source["${madeUp}"] = "1"`, `del source["${madeUp}"]`).names).toEqual([]);
  });

  it('takes no name from a Python mapping that is not bound to os.environ', () => {
    expect(python('def f(settings):', `    return settings.get("${madeUp}")`).names).toEqual([]);
    expect(python('def f():', '    source = {}', `    return source.get("${madeUp}") or source["${madeUp}"] or "${madeUp}" in source`).names).toEqual([]);
    // Bound in another function, or bound to a value taken out of os.environ.
    expect(python('def f():', '    source = os.environ', '    return source', 'def g(source):', `    return source.get("${madeUp}")`).names).toEqual([]);
    expect(python('def f():', '    raw = os.environ.get(key, "")', `    return "${madeUp}" in raw`).names).toEqual([]);
    expect(python('def f():', '    found = load(os.environ)', `    return found.get("${madeUp}")`).names).toEqual([]);
    // An argument named so in a call is no assignment.
    expect(python('def f(env):', '    run(', '        env=os.environ,', '    )', `    return env.get("${madeUp}")`).names).toEqual([]);
  });

  it('takes no name from a call to a Python function that does not read the environment with it', () => {
    expect(python('def _flag(name, default):', '    return default', `on = _flag("${madeUp}", False)`).names).toEqual([]);
    // It reads the environment, and with another name than the one passed.
    expect(python('def _flag(name):', '    return os.environ.get(OTHER) == name', `on = _flag("${madeUp}")`).names).toEqual([]);
    expect(python('def _flag(name):', '    name = other()', '    return os.environ.get(name)', `on = _flag("${madeUp}")`).names).toEqual([]);
    expect(python('def _flag(name, default):', '    return os.environ.get(name) or default', `on = _flag(other(), "${madeUp}")`).names).toEqual([]);
    // Only a comment or a docstring says it reads.
    expect(python('def _flag(name):', '    """os.environ.get(name)"""', '    return None  # os.environ.get(name)', `on = _flag("${madeUp}")`).names).toEqual([]);
    // The function of that name is another object's.
    expect(python('def _flag(name):', '    return os.environ.get(name)', `on = other._flag("${madeUp}")`).names).toEqual([]);
  });

  it('reads the three settings the Python SDK reads through a helper and a bound mapping', () => {
    const source = (file: string) => readsOfSource(readText(file) ?? '', 'python');
    const logging = source('sdk/python/aim_sdk/security_logging.py');
    expect(logging.names).toEqual(expect.arrayContaining(['AIM_SECURITY_LOG_STDOUT', 'AIM_SECURITY_LOGGING_ENABLED']));
    const strict = source('sdk/python/aim_sdk/strict_mode.py');
    expect(strict.idents).toContain('ENV_VAR');
    expect(strict.constants).toContainEqual({ ident: 'ENV_VAR', value: 'AIM_STRICT_MODE', prefix: false });
    for (const name of ['AIM_SECURITY_LOG_STDOUT', 'AIM_SECURITY_LOGGING_ENABLED', 'AIM_STRICT_MODE']) expect(reads.names.has(name), name).toBe(true);
  });

  it('collects TRUST_REEVALUATION_INTERVAL from the README', () => {
    expect(offered.all.get('TRUST_REEVALUATION_INTERVAL')?.has('README.md')).toBe(true);
    expect(isRead('TRUST_REEVALUATION_INTERVAL', reads)).toBe(true);
  });

  it('collects the keys of both env example files', () => {
    for (const f of ENV_FILES) {
      const keys = [...offered.all].filter(([, where]) => where.has(f)).map(([n]) => n);
      expect(keys, f).toContain('JWT_SECRET');
    }
  });

  it('has no offered name that nothing reads beyond the lists', () => {
    const outside = new Set(READ_OUTSIDE_SOURCE.map((o) => o.name));
    const listed = new Set(KNOWN_GAPS.map((g) => pair(g.file, g.name)));
    const gaps: string[] = [];
    for (const name of unread(offered.all.keys(), reads)) {
      if (outside.has(name) || name in NOT_SETTINGS) continue;
      for (const f of offered.all.get(name)!) if (!listed.has(pair(f, name))) gaps.push(pair(f, name));
    }
    expect(gaps.sort(), 'offered and read by no source: mend the file that offers it, or list the gap in KNOWN_GAPS').toEqual([]);
  });

  it('writes every listed name in lower case', () => {
    expect(WRITTEN_NAMES.length).toBe(READ_OUTSIDE_SOURCE.length + Object.keys(NOT_SETTINGS).length + KNOWN_GAPS.length);
    expect(WRITTEN_NAMES.filter((n) => n !== n.toLowerCase())).toEqual([]);
  });

  it('lists in KNOWN_GAPS only names still offered there and still read by nothing', () => {
    const stale = KNOWN_GAPS.filter((g) => !offered.all.get(g.name)?.has(g.file) || isRead(g.name, reads)).map((g) => pair(g.file, g.name));
    expect(stale, 'read now, or no longer offered there: remove them from KNOWN_GAPS').toEqual([]);
    for (const g of KNOWN_GAPS) if (g.note !== undefined) expect(g.note.trim().length, g.name).toBeGreaterThan(0);
    const twice = KNOWN_GAPS.filter((g) => READ_OUTSIDE_SOURCE.some((o) => o.name === g.name) || g.name in NOT_SETTINGS).map((g) => g.name);
    expect(twice, 'a gap is in one list only').toEqual([]);
  });

  it('lists in READ_OUTSIDE_SOURCE only names a file still hands to the image named', () => {
    const stale = READ_OUTSIDE_SOURCE.filter((o) => !offered.all.has(o.name) || isRead(o.name, reads)).map((o) => o.name);
    expect(stale, 'read by source now, or no longer offered: remove them from READ_OUTSIDE_SOURCE').toEqual([]);
    const notHanded = READ_OUTSIDE_SOURCE.filter((o) => o.file !== undefined && !handsOver(o.file, o.name, o.image)).map((o) => pair(o.file!, o.name));
    expect(notHanded, 'the file does not hand this name to that image').toEqual([]);
    for (const o of READ_OUTSIDE_SOURCE) expect(o.image.trim().length, o.name).toBeGreaterThan(0);
    // The check itself: a name in another service, or only in a comment, is not handed over.
    const compose = ['services:', '  cache:', '    image: redis:7-alpine', '    # CACHE_SECRET here is a comment', '    environment:', '      - REDIS_ARGS=${CACHE_ARGS:-}', '  web:', '    image: nginx:1', '    environment:', '      - WEB_ONLY=1', ''].join('\n');
    expect(handsOver('compose.yml', 'CACHE_ARGS', 'redis', compose)).toBe(true);
    expect(handsOver('compose.yml', 'WEB_ONLY', 'redis', compose)).toBe(false);
    expect(handsOver('compose.yml', 'CACHE_SECRET', 'redis', compose)).toBe(false);
  });

  it('lists in NOT_SETTINGS only names still offered, each with one line', () => {
    const entries = Object.entries(NOT_SETTINGS);
    const stale = entries.filter(([n]) => !offered.all.has(n) || isRead(n, reads)).map(([n]) => n);
    expect(stale, 'no longer offered, or read now: remove them').toEqual([]);
    // A name that is no environment variable at all is one the docs write as inline code.
    const notInline = entries.filter(([n, what]) => what !== SHELL_VARIABLE && !offered.inline.has(n)).map(([n]) => n);
    expect(notInline, 'not inline code in the docs').toEqual([]);
    // A snippet's shell variable is used as $NAME in every file that assigns it, and no env example file offers it.
    const notShell = entries
      .filter(([, what]) => what === SHELL_VARIABLE)
      .flatMap(([n]) => [...(offered.all.get(n) ?? [])].filter((f) => ENV_FILES.includes(f) || !new RegExp(`\\$(?:\\{${n}\\}|${n}\\b)`).test(readText(f) ?? '')).map((f) => pair(f, n)));
    expect(notShell, 'the file sets this name and never uses it as $NAME').toEqual([]);
    for (const [name, what] of Object.entries(NOT_SETTINGS)) {
      expect(what.trim().length, name).toBeGreaterThan(0);
      expect(what, name).not.toContain('\n');
    }
  });
});
