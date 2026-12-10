import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync, statSync } from 'fs';
import { basename, join, relative } from 'path';

/**
 * Every environment variable the env example files and the documents tell a
 * reader to set is one that something in the repository reads.
 *
 * A setting that is documented and read by nothing fails silently: the server
 * starts and the setting does nothing. Names are collected from:
 *   1. every key of .env.example and .env.quickstart at the root (commented
 *      `# NAME=value` lines included, since they tell the reader to set it);
 *   2. in README.md and every Markdown file under docs/, each line of a fenced
 *      code block of the form `NAME=value` (with or without `export `), and
 *      each `-e NAME=` of a docker command;
 *   3. in the same Markdown files, each code span that is exactly one
 *      upper-case name with at least one underscore.
 *
 * A name is read when it appears as a whole word in a file that is neither
 * Markdown nor an env file, under apps/, sdk/, infrastructure/ or scripts/, or
 * in a compose file at the repository's root. This file is left out. Folders
 * of installed or built files are not searched. Files only are read.
 *
 * KNOWN_GAPS lists today's gaps: a name nothing reads is a failure unless
 * listed; a listed name that is now read, or no longer named in its file, is a
 * failure, so the list stays true.
 */

interface Gap {
  /** The file that names the variable. */
  file: string;
  name: string;
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
  { file: 'docs/DEPLOYMENT.md', name: 'ELASTICSEARCH_URL', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'ENABLE_ALERTS', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'ENABLE_AUDIT_LOGGING', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'ENABLE_COMPLIANCE_REPORTS', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'ENABLE_WEBHOOKS', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'LOKI_ENABLED', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'MANIFEST_UNKNOWN', reason: 'a Docker registry error code quoted in the guide, not a setting' },
  { file: 'docs/DEPLOYMENT.md', name: 'MINIO_ACCESS_KEY', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'MINIO_BUCKET', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'MINIO_ENDPOINT', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'MINIO_SECRET_KEY', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'MINIO_USE_SSL', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'NATS_URL', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'PROMETHEUS_ENABLED', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'RATE_LIMIT_ENABLED', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'RATE_LIMIT_REQUESTS_PER_MINUTE', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'TRUST_SCORE_MIN_HIGH', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'TRUST_SCORE_MIN_LOW', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/DEPLOYMENT.md', name: 'TRUST_SCORE_MIN_MEDIUM', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/demo/README.md', name: 'DEMO_FORBIDDEN_FILE', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/examples/flight-tracker.md', name: 'FLIGHTAWARE_API_KEY', reason: 'a third-party service key for the example agent, not an AIM setting' },
  { file: 'docs/examples/weather-agent.md', name: 'OPENWEATHER_API_KEY', reason: 'a third-party service key for the example agent, not an AIM setting' },
  { file: 'docs/guides/BOOTSTRAP_GUIDE.md', name: 'INITIAL_ADMIN_EMAIL', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/BOOTSTRAP_GUIDE.md', name: 'INITIAL_ADMIN_PASSWORD', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/BOOTSTRAP_GUIDE.md', name: 'INITIAL_ORG_NAME', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/INSTALLATION.md', name: 'BACKUP_DIR', reason: 'a shell variable of the guide backup script, not an AIM setting' },
  { file: 'docs/guides/INSTALLATION.md', name: 'DATABASE_SSL_MODE', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/INSTALLATION.md', name: 'ENABLE_CORS', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/INSTALLATION.md', name: 'GOMAXPROCS', reason: 'Go runtime variable, read by the Go runtime and not by this repository' },
  { file: 'docs/guides/INSTALLATION.md', name: 'REDIS_TLS_ENABLED', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/INSTALLATION.md', name: 'TLS_CERT_FILE', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/INSTALLATION.md', name: 'TLS_ENABLED', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/guides/INSTALLATION.md', name: 'TLS_KEY_FILE', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/integrations/crewai.md', name: 'SERPER_API_KEY', reason: 'a third-party service key for the example agent, not an AIM setting' },
  { file: 'docs/troubleshooting/README.md', name: 'GOGC', reason: 'Go runtime variable, read by the Go runtime and not by this repository' },
  { file: 'docs/troubleshooting/authentication.md', name: 'AIM_ENV', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/troubleshooting/authentication.md', name: 'TOKEN_ROTATION_ENABLED', reason: 'documented as a setting, but no code, script or compose file reads it' },
  { file: 'docs/tutorials/api-quickstart.md', name: 'AGENT_RESPONSE', reason: 'a shell variable of the tutorial script, not an AIM setting' },
  { file: 'docs/tutorials/api-quickstart.md', name: 'MCP_ID', reason: 'a shell variable of the tutorial script, not an AIM setting' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const THIS_FILE = relative(REPO_ROOT, __filename).split('\\').join('/');
const LEFT_OUT = new Set([
  'node_modules', 'dist', 'build', 'out', '.next', 'coverage', 'vendor',
  '.venv', 'venv', 'env', '__pycache__', 'target', '.git', '.turbo', 'site-packages',
]);
const SEARCH_DIRS = ['apps/', 'sdk/', 'infrastructure/', 'scripts/'];
const MAX_BYTES = 2_000_000;

function tracked(): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  }).toString('utf8');
  return out.split('\0').filter((f) => f && existsSync(join(REPO_ROOT, f)));
}

function leftOut(file: string): boolean {
  return file.split('/').some((s) => LEFT_OUT.has(s));
}

function isMarkdown(file: string): boolean {
  return /\.(md|mdx|markdown)$/i.test(file);
}

function isEnvFile(file: string): boolean {
  const b = basename(file);
  return b === '.env' || b.startsWith('.env.') || b.endsWith('.env') || /\.env\.[\w.-]+$/.test(b);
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

const NAME = '[A-Za-z_][A-Za-z0-9_]*';

/** The names of one env example file: every `NAME=` key, commented or not. */
function envFileNames(text: string): string[] {
  const names: string[] = [];
  for (const line of text.split(/\r?\n/)) {
    const m = new RegExp(`^\\s*#?\\s*(?:export\\s+)?(${NAME})=`).exec(line);
    if (m && /^[A-Z][A-Z0-9_]*$/.test(m[1])) names.push(m[1]);
  }
  return names;
}

/** The names a Markdown file tells a reader to set. */
function markdownNames(text: string): string[] {
  const names: string[] = [];
  let fence: string | null = null;
  for (const line of text.split(/\r?\n/)) {
    const f = /^\s*(```+|~~~+)/.exec(line);
    if (f) {
      if (fence === null) fence = f[1][0];
      else if (f[1][0] === fence) fence = null;
      continue;
    }
    if (fence !== null) {
      const m = new RegExp(`^\\s*(?:export\\s+)?(${NAME})=`).exec(line);
      if (m && /^[A-Z][A-Z0-9_]*$/.test(m[1])) names.push(m[1]);
      for (const e of line.matchAll(new RegExp(`(?:^|\\s)-e\\s+["']?(${NAME})=`, 'g'))) {
        if (/^[A-Z][A-Z0-9_]*$/.test(e[1])) names.push(e[1]);
      }
    } else {
      for (const c of line.matchAll(/`([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)`/g)) names.push(c[1]);
    }
  }
  return names;
}

/** name -> files that name it. */
function collectNames(files: string[]): Map<string, Set<string>> {
  const found = new Map<string, Set<string>>();
  const add = (name: string, file: string) => {
    if (!found.has(name)) found.set(name, new Set());
    found.get(name)!.add(file);
  };
  for (const f of ['.env.example', '.env.quickstart']) {
    const t = existsSync(join(REPO_ROOT, f)) ? readText(f) : null;
    if (t) envFileNames(t).forEach((n) => add(n, f));
  }
  for (const f of files) {
    if (!isMarkdown(f) || leftOut(f)) continue;
    if (f !== 'README.md' && !f.startsWith('docs/')) continue;
    const t = readText(f);
    if (t) markdownNames(t).forEach((n) => add(n, f));
  }
  return found;
}

/** Every whole word of every file that can read a variable. */
function readerWords(files: string[]): Set<string> {
  const words = new Set<string>();
  for (const f of files) {
    if (f === THIS_FILE || leftOut(f) || isMarkdown(f) || isEnvFile(f)) continue;
    const inDirs = SEARCH_DIRS.some((d) => f.startsWith(d));
    const rootCompose = !f.includes('/') && /^(docker-)?compose.*\.ya?ml$/.test(f);
    if (!inDirs && !rootCompose) continue;
    const t = readText(f);
    if (t) for (const w of t.match(/[A-Za-z0-9_]+/g) ?? []) words.add(w);
  }
  return words;
}

/** The checker: the names, among those given, that nothing reads. */
function unread(names: Iterable<string>, words: Set<string>): string[] {
  return [...names].filter((n) => !words.has(n)).sort();
}

const files = tracked();
const named = collectNames(files);
const words = readerWords(files);
const key = (file: string, name: string) => `${file} ${name}`;

describe('environment variables named by the env examples and the docs', () => {
  it('a made-up variable is reported as a gap', () => {
    const made = ['AIM_NOTHING_READS', 'THIS_VARIABLE_9431'].join('_');
    expect(unread([made, 'PATH_NOT_A_GAP_X'], new Set(['PATH_NOT_A_GAP_X']))).toEqual([made]);
    expect(words.has(made)).toBe(false);
  });

  it('collects names from the env examples and the documents', () => {
    expect(named.has('JWT_SECRET')).toBe(true);
    expect(named.size).toBeGreaterThan(5);
  });

  it('has no name that nothing reads beyond KNOWN_GAPS', () => {
    const listed = new Set(KNOWN_GAPS.map((g) => key(g.file, g.name)));
    const missing: string[] = [];
    for (const [name, where] of named) {
      if (words.has(name)) continue;
      for (const f of where) if (!listed.has(key(f, name))) missing.push(key(f, name));
    }
    expect(missing.sort(), 'read by nothing: mend the document or list it in KNOWN_GAPS').toEqual([]);
  });

  it('lists in KNOWN_GAPS only names still named and still read by nothing', () => {
    const stale = KNOWN_GAPS.filter((g) => !named.get(g.name)?.has(g.file) || words.has(g.name)).map((g) => key(g.file, g.name));
    expect(stale, 'these are read now or no longer named there: remove them from KNOWN_GAPS').toEqual([]);
  });

  it('gives every listed gap a one-line reason', () => {
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length, key(g.file, g.name)).toBeGreaterThan(0);
  });
});
