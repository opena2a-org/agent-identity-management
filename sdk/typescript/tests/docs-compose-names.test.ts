import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Every compose file, service and localhost port that README.md and the
 * Markdown pages under docs/ name is one the compose files define.
 *
 * The pages lead a new user through a self-hosted stack with `docker compose`
 * commands and localhost addresses. A renamed service, a moved compose file or
 * a changed published port leaves those first steps wrong; this test says so.
 *
 * What is judged:
 *   (a) In fenced code blocks, for each command that runs `docker compose` or
 *       `docker-compose`, every value of -f / --file is a file that exists,
 *       resolved from the repository's root or from the folder of an earlier
 *       `cd <folder>` in the same block.
 *   (b) For the subcommands that take service names (up, logs, exec, run,
 *       restart, stop, start, build, pull, rm, kill), each service named is a
 *       key under `services:` of the compose files the command names. With no
 *       -f, that is docker-compose.yml at the root, or the compose file of the
 *       folder an earlier `cd` in the block moved into when that folder has
 *       one (Compose reads the file of the folder it runs in). For exec and run
 *       only the first positional argument is a service; flags and their
 *       values are never services.
 *   (c) Every `localhost:<port>` and `127.0.0.1:<port>` a page shows, in code
 *       or prose, is a host port one of the root compose files publishes under
 *       `ports:` (a `${NAME:-default}` form counts as its default), or is on
 *       PORT_EXCEPTIONS with what serves it.
 *
 * KNOWN_GAPS lists what fails today, each with the page that names it. A new
 * gap that is not listed fails, and so does a listed gap that is no longer
 * one, so the list can only shrink. The pages and compose files are read at
 * test time and never changed.
 */

type GapKind = 'compose-file' | 'service' | 'port';

interface Gap {
  /** The page, relative to the repository's root, that names it. */
  page: string;
  kind: GapKind;
  /** The file path, service name or port number as the page writes it. */
  name: string;
}

interface KnownGap extends Gap {
  reason: string;
}

/** A localhost port a page names that something other than the compose stack serves. */
interface PortException {
  page: string;
  port: number;
  servedBy: string;
}

const KNOWN_GAPS: readonly KnownGap[] = [
  { page: 'docs/use-cases/fleet-governance.md', kind: 'service', name: 'aim-server', reason: 'the service of a compose file the page has the reader write; the repository compose files name it backend' },
];

const PORT_EXCEPTIONS: readonly PortException[] = [
  { page: 'docs/DEPLOYMENT.md', port: 3001, servedBy: 'the dashboard of a second quick-start stack started with AIM_FRONTEND_PORT=3001' },
  { page: 'docs/DEPLOYMENT.md', port: 8081, servedBy: 'the API of a second quick-start stack started with AIM_BACKEND_PORT=8081' },
  { page: 'docs/DEPLOYMENT.md', port: 9464, servedBy: 'the backend metrics listener (METRICS_LISTEN_ADDR), inside the backend container' },
  { page: 'docs/DEPLOYMENT.md', port: 4317, servedBy: 'an OpenTelemetry collector, the default OTLP/gRPC endpoint of the backend' },
  { page: 'docs/guides/INSTALLATION.md', port: 9464, servedBy: 'the backend metrics listener (METRICS_LISTEN_ADDR) of a backend run on the host' },
  { page: 'docs/releases/platform-v1.1.0.md', port: 9464, servedBy: 'the backend metrics listener (METRICS_LISTEN_ADDR)' },
  { page: 'docs/server-features.md', port: 47200, servedBy: 'the NanoMind daemon (FGA_DAEMON_URL default)' },
  { page: 'docs/testing/release-smoke.md', port: 3737, servedBy: 'the standalone dashboard build the smoke script starts with PORT=3737' },
  { page: 'docs/integrations/mcp.md', port: 3001, servedBy: 'an example MCP server the reader runs' },
  { page: 'docs/sdk/java.md', port: 3001, servedBy: 'an example MCP server the reader runs' },
  { page: 'docs/guides/A2A.md', port: 8000, servedBy: 'an example agent / MCP server the reader runs' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const ROOT_COMPOSE_FILES = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const DEFAULT_COMPOSE_NAMES = ['compose.yaml', 'compose.yml', 'docker-compose.yml', 'docker-compose.yaml'];
const LEFT_OUT = new Set(['node_modules', '.git', 'dist', 'build', '.next', 'vendor']);

// ---------------------------------------------------------------------------
// Extraction: pure functions on strings.
// ---------------------------------------------------------------------------

/** The fenced code blocks of a Markdown text, each as its lines. */
export function codeBlocks(markdown: string): string[][] {
  const blocks: string[][] = [];
  let fence: { ch: string; len: number } | null = null;
  let current: string[] = [];
  for (const line of markdown.split(/\r?\n/)) {
    const f = /^\s*(`{3,}|~{3,})/.exec(line);
    if (f) {
      if (fence === null) {
        fence = { ch: f[1][0], len: f[1].length };
        current = [];
        continue;
      }
      if (f[1][0] === fence.ch && f[1].length >= fence.len && line.trim() === f[1]) {
        blocks.push(current);
        fence = null;
        continue;
      }
    }
    if (fence !== null) current.push(line);
  }
  return blocks;
}

const OPERATORS = new Set(['&&', '||', ';', '|', '&']);

/** Splits one shell line into commands, each a list of words. Quotes are honoured; `#` starts a comment. */
export function shellCommands(line: string): string[][] {
  const commands: string[][] = [];
  let words: string[] = [];
  let word = '';
  let inWord = false;
  let quote: string | null = null;
  const endWord = () => {
    if (inWord) words.push(word);
    word = '';
    inWord = false;
  };
  const endCommand = () => {
    endWord();
    if (words.length) commands.push(words);
    words = [];
  };
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quote) {
      if (c === quote) quote = null;
      else word += c;
      continue;
    }
    if (c === '"' || c === "'") {
      quote = c;
      inWord = true;
      continue;
    }
    if (/\s/.test(c)) {
      endWord();
      continue;
    }
    if (c === '#' && !inWord) break;
    const two = line.slice(i, i + 2);
    if (two === '&&' || two === '||') {
      endCommand();
      i++;
      continue;
    }
    if ((c === ';' || c === '|' || c === '&') && !(c === '&' && /[<>]$/.test(word))) {
      if (OPERATORS.has(c)) {
        endCommand();
        continue;
      }
    }
    if ((c === '(' || c === ')') && !inWord) {
      endCommand();
      continue;
    }
    word += c;
    inWord = true;
  }
  endCommand();
  return commands;
}

/** The lines of a code block with `\` continuations joined and a leading `$ ` prompt removed. */
function logicalLines(block: string[]): string[] {
  const out: string[] = [];
  let pending = '';
  for (const raw of block) {
    const line = raw.replace(/^\s*\$\s+/, '');
    if (/\\\s*$/.test(line)) {
      pending += line.replace(/\\\s*$/, ' ');
      continue;
    }
    out.push(pending + line);
    pending = '';
  }
  if (pending) out.push(pending);
  return out;
}

const SERVICE_SUBCOMMANDS = new Set(['up', 'logs', 'exec', 'run', 'restart', 'stop', 'start', 'build', 'pull', 'rm', 'kill']);

/** Global options of `docker compose` that take a value. */
const GLOBAL_VALUE_FLAGS = new Set(['-f', '--file', '-p', '--project-name', '--profile', '--env-file', '--project-directory', '--ansi', '--progress', '--parallel']);

/** Options that take a value, per subcommand. Every other option is a switch. */
const SUBCOMMAND_VALUE_FLAGS: Record<string, readonly string[]> = {
  up: ['--scale', '-t', '--timeout', '--wait-timeout', '--exit-code-from', '--attach', '--no-attach', '--pull'],
  logs: ['--tail', '-n', '--since', '--until', '--index'],
  exec: ['-u', '--user', '-w', '--workdir', '-e', '--env', '--index'],
  run: ['-e', '--env', '--env-from-file', '-u', '--user', '-w', '--workdir', '--name', '-p', '--publish', '-v', '--volume', '--entrypoint', '-l', '--label', '--cap-add', '--cap-drop', '--pull'],
  restart: ['-t', '--timeout'],
  stop: ['-t', '--timeout'],
  start: ['--wait-timeout'],
  build: ['--build-arg', '--progress', '--ssh', '-m', '--memory', '--builder'],
  pull: ['--policy'],
  rm: [],
  kill: ['-s', '--signal'],
};

export interface ComposeCommand {
  /** The values of -f / --file, as written. */
  files: string[];
  /** The folders, relative to the root, of the earlier `cd`s of the block that exist. */
  cdDirs: string[];
  /** The folder the block is in when the command runs, relative to the root; null when unknown. */
  cwd: string | null;
  subcommand: string | null;
  /** The service names the command names (empty for subcommands that take none). */
  services: string[];
  /** The command as written, for messages. */
  text: string;
}

/** Whether `rel` (relative to the root, '' for the root) is a folder. */
export type IsDir = (rel: string) => boolean;

function words2command(words: string[], cdDirs: string[], cwd: string | null): ComposeCommand | null {
  let i = 0;
  while (i < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[i]) || words[i] === 'sudo')) i++;
  if (words[i] === 'docker' && words[i + 1] === 'compose') i += 2;
  else if (words[i] === 'docker-compose') i += 1;
  else return null;
  const files: string[] = [];
  let subcommand: string | null = null;
  for (; i < words.length; i++) {
    const w = words[i];
    if (!w.startsWith('-')) {
      subcommand = w;
      i++;
      break;
    }
    const eq = w.indexOf('=');
    const flag = eq > 0 ? w.slice(0, eq) : w;
    if (GLOBAL_VALUE_FLAGS.has(flag)) {
      const value = eq > 0 ? w.slice(eq + 1) : words[++i];
      if ((flag === '-f' || flag === '--file') && value !== undefined) files.push(value);
    }
  }
  const services: string[] = [];
  if (subcommand && SERVICE_SUBCOMMANDS.has(subcommand)) {
    const valueFlags = new Set(SUBCOMMAND_VALUE_FLAGS[subcommand]);
    const firstOnly = subcommand === 'exec' || subcommand === 'run';
    for (; i < words.length; i++) {
      const w = words[i];
      if (/^\d*[<>]/.test(w)) break; // a redirection ends the arguments
      if (w.startsWith('-')) {
        if (!w.includes('=') && valueFlags.has(w)) i++;
        continue;
      }
      if (/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(w)) services.push(w);
      // anything else (`<service>`, `$SERVICE`, `[name]`) is a placeholder, not a name
      if (firstOnly) break;
    }
  }
  return { files, cdDirs: [...cdDirs], cwd, subcommand, services, text: words.join(' ') };
}

/** Every `docker compose` / `docker-compose` command in the fenced code blocks of a page. */
export function composeCommands(markdown: string, isDir: IsDir): ComposeCommand[] {
  const out: ComposeCommand[] = [];
  for (const block of codeBlocks(markdown)) {
    const cdDirs: string[] = [];
    let cwd: string | null = '';
    for (const line of logicalLines(block)) {
      for (const words of shellCommands(line)) {
        if (words[0] === 'cd') {
          const target = words[1];
          if (target === undefined || /^[~/$]/.test(target) || target === '-') {
            cwd = null;
            continue;
          }
          const next: string = posix.normalize(posix.join(cwd ?? '', target)).replace(/\/$/, '');
          const dir: string = next === '.' ? '' : next;
          if (cwd !== null && !dir.startsWith('..') && isDir(dir)) {
            cwd = dir;
            if (dir) cdDirs.push(dir);
          } else {
            cwd = null;
          }
          continue;
        }
        const cmd = words2command(words, cdDirs, cwd);
        if (cmd) out.push(cmd);
      }
    }
  }
  return out;
}

/** Every `localhost:<port>` and `127.0.0.1:<port>` of a page, code and prose alike. */
export function pagePorts(markdown: string): number[] {
  const ports: number[] = [];
  for (const m of markdown.matchAll(/(?<![\w.])(?:localhost|127\.0\.0\.1):(\d{1,5})(?!\d)/g)) ports.push(Number(m[1]));
  return ports;
}

export interface ComposeInfo {
  services: Set<string>;
  /** Host ports published under `ports:`. */
  ports: Set<number>;
}

/** `${NAME:-default}` and `${NAME-default}` become the default; `${NAME}` with none stays unresolved. */
function substituteDefaults(value: string): string {
  return value.replace(/\$\{[A-Za-z_][A-Za-z0-9_]*(?::?-([^}]*))?\}/g, (whole, def: string | undefined) => (def === undefined ? whole : def));
}

/** The host port of one `ports:` entry, or null when it publishes none fixed. */
export function hostPort(entry: unknown): number | null {
  if (typeof entry === 'number') return null; // container port only: a random host port
  if (entry && typeof entry === 'object') {
    const published = (entry as Record<string, unknown>).published;
    if (published === undefined || published === null) return null;
    const n = Number(substituteDefaults(String(published)));
    return Number.isInteger(n) && n > 0 ? n : null;
  }
  if (typeof entry !== 'string') return null;
  const spec = substituteDefaults(entry).replace(/\/(tcp|udp|sctp)$/, '');
  const parts = spec.split(':');
  let host: string | undefined;
  if (parts.length === 3) host = parts[1];
  else if (parts.length === 2) host = parts[0];
  else return null;
  const n = Number(host);
  return Number.isInteger(n) && n > 0 ? n : null;
}

/** The services and published host ports of a compose text. */
export function parseCompose(text: string): ComposeInfo {
  const doc = load(text) as Record<string, unknown> | null;
  const services = new Set<string>();
  const ports = new Set<number>();
  const svc = doc && typeof doc === 'object' ? doc.services : undefined;
  if (svc && typeof svc === 'object') {
    for (const [name, body] of Object.entries(svc as Record<string, unknown>)) {
      services.add(name);
      const list = body && typeof body === 'object' ? (body as Record<string, unknown>).ports : undefined;
      if (Array.isArray(list)) {
        for (const e of list) {
          const p = hostPort(e);
          if (p !== null) ports.add(p);
        }
      }
    }
  }
  return { services, ports };
}

// ---------------------------------------------------------------------------
// The judge.
// ---------------------------------------------------------------------------

export interface JudgeContext {
  isFile: (rel: string) => boolean;
  isDir: IsDir;
  /** The parsed compose file at `rel`, or null when it cannot be read. */
  compose: (rel: string) => ComposeInfo | null;
  /** Host ports the root compose files publish. */
  publishedPorts: Set<number>;
  /** Ports this page may name that something else serves. */
  exceptedPorts: Set<number>;
}

function resolveFile(file: string, cmd: ComposeCommand, ctx: JudgeContext): string | null {
  if (/^[~/$]/.test(file)) return null;
  for (const base of ['', ...cmd.cdDirs]) {
    const rel = posix.normalize(posix.join(base, file));
    if (!rel.startsWith('..') && ctx.isFile(rel)) return rel;
  }
  return null;
}

function defaultComposeFile(cmd: ComposeCommand, ctx: JudgeContext): string {
  if (cmd.cwd) {
    for (const n of DEFAULT_COMPOSE_NAMES) {
      const rel = posix.join(cmd.cwd, n);
      if (ctx.isFile(rel)) return rel;
    }
  }
  return 'docker-compose.yml';
}

/** The gaps of one page. */
export function judgePage(page: string, markdown: string, ctx: JudgeContext): Gap[] {
  const gaps: Gap[] = [];
  for (const cmd of composeCommands(markdown, ctx.isDir)) {
    const resolved: string[] = [];
    let missing = false;
    for (const f of cmd.files) {
      const rel = resolveFile(f, cmd, ctx);
      if (rel === null) {
        gaps.push({ page, kind: 'compose-file', name: f });
        missing = true;
      } else {
        resolved.push(rel);
      }
    }
    if (missing || cmd.services.length === 0) continue;
    const files = resolved.length ? resolved : [defaultComposeFile(cmd, ctx)];
    const defined = new Set<string>();
    for (const f of files) for (const s of ctx.compose(f)?.services ?? []) defined.add(s);
    for (const s of cmd.services) if (!defined.has(s)) gaps.push({ page, kind: 'service', name: s });
  }
  for (const p of pagePorts(markdown)) {
    if (!ctx.publishedPorts.has(p) && !ctx.exceptedPorts.has(p)) gaps.push({ page, kind: 'port', name: String(p) });
  }
  return gaps;
}

const gapKey = (g: Gap) => `${g.page} ${g.kind} ${g.name}`;

// ---------------------------------------------------------------------------
// The repository.
// ---------------------------------------------------------------------------

function markdownPages(): string[] {
  const pages: string[] = [];
  const walk = (rel: string) => {
    for (const e of readdirSync(join(REPO_ROOT, rel), { withFileTypes: true })) {
      if (LEFT_OUT.has(e.name)) continue;
      const child = posix.join(rel, e.name);
      if (e.isDirectory()) walk(child);
      else if (e.isFile() && /\.md$/i.test(e.name)) pages.push(child);
    }
  };
  walk('docs');
  return ['README.md', ...pages.sort()];
}

function isFile(rel: string): boolean {
  try {
    return statSync(join(REPO_ROOT, rel)).isFile();
  } catch {
    return false;
  }
}

function isDir(rel: string): boolean {
  try {
    return statSync(join(REPO_ROOT, rel)).isDirectory();
  } catch {
    return false;
  }
}

const composeCache = new Map<string, ComposeInfo | null>();
function repoCompose(rel: string): ComposeInfo | null {
  if (!composeCache.has(rel)) {
    let info: ComposeInfo | null = null;
    try {
      info = parseCompose(readFileSync(join(REPO_ROOT, rel), 'utf8'));
    } catch {
      info = null;
    }
    composeCache.set(rel, info);
  }
  return composeCache.get(rel)!;
}

const pages = markdownPages();
const pageTexts = new Map(pages.filter((p) => existsSync(join(REPO_ROOT, p))).map((p) => [p, readFileSync(join(REPO_ROOT, p), 'utf8')]));

const publishedPorts = new Set<number>();
for (const f of ROOT_COMPOSE_FILES) for (const p of repoCompose(f)?.ports ?? []) publishedPorts.add(p);

function repoContext(page: string): JudgeContext {
  return {
    isFile,
    isDir,
    compose: repoCompose,
    publishedPorts,
    exceptedPorts: new Set(PORT_EXCEPTIONS.filter((e) => e.page === page).map((e) => e.port)),
  };
}

const foundGaps: Gap[] = [];
for (const [page, text] of pageTexts) foundGaps.push(...judgePage(page, text, repoContext(page)));
const foundKeys = new Set(foundGaps.map(gapKey));

describe('compose files, services and ports the README and docs name', () => {
  it('reports a service no compose file defines', () => {
    const invented = ['aim', 'nowhere', 'service', '7731'].join('-');
    const page = [
      '# Made-up page',
      '',
      '```bash',
      'docker compose up -d postgres ' + invented,
      'docker compose logs -f --tail 50 backend',
      'docker compose exec -T postgres psql -U postgres -c "SELECT 1"',
      'docker compose -f missing-compose.yml up -d',
      '```',
      '',
      'Open http://localhost:3000 and http://localhost:3999.',
    ].join('\n');
    const composeText = [
      'services:',
      '  postgres:',
      '    image: postgres:16',
      '    ports:',
      '      - "127.0.0.1:${PG_PORT:-5432}:5432"',
      '  backend:',
      '    image: example/backend',
      '  frontend:',
      '    image: example/frontend',
      '    ports:',
      '      - "${WEB_PORT:-3000}:3000"',
    ].join('\n');
    const madeUp = parseCompose(composeText);
    expect([...madeUp.services].sort()).toEqual(['backend', 'frontend', 'postgres']);
    expect([...madeUp.ports].sort()).toEqual([3000, 5432]);
    const ctx: JudgeContext = {
      isFile: (rel) => rel === 'docker-compose.yml',
      isDir: (rel) => rel === '',
      compose: (rel) => (rel === 'docker-compose.yml' ? madeUp : null),
      publishedPorts: madeUp.ports,
      exceptedPorts: new Set(),
    };
    const gaps = judgePage('docs/made-up.md', page, ctx);
    expect(gaps.filter((g) => g.kind === 'service').map((g) => g.name)).toEqual([invented]);
    expect(gaps.filter((g) => g.kind === 'compose-file').map((g) => g.name)).toEqual(['missing-compose.yml']);
    expect(gaps.filter((g) => g.kind === 'port').map((g) => g.name)).toEqual(['3999']);
  });

  it('reads the commands, services and ports of a page', () => {
    const page = [
      '```bash',
      'cd apps/backend/deployments/otel-demo',
      'docker compose -f docker-compose.yml up -d collector',
      'docker compose run --rm -e A=1 bootstrap ./aim-server migrate',
      'docker-compose logs backend --tail 100 > out.log 2>&1',
      'docker compose restart <service>',
      '```',
    ].join('\n');
    const cmds = composeCommands(page, (rel) => rel === 'apps/backend/deployments/otel-demo' || rel === 'apps' || rel === '');
    expect(cmds.map((c) => [c.subcommand, c.files, c.services])).toEqual([
      ['up', ['docker-compose.yml'], ['collector']],
      ['run', [], ['bootstrap']],
      ['logs', [], ['backend']],
      ['restart', [], []],
    ]);
    expect(cmds[0].cdDirs).toEqual(['apps/backend/deployments/otel-demo']);
    expect(pagePorts('a `localhost:8080`, http://127.0.0.1:9464/metrics, localhost:<PORT>, 10.0.0.1:80')).toEqual([8080, 9464]);
    expect(hostPort('127.0.0.1:${X:-5432}:5432')).toBe(5432);
    expect(hostPort('${X:-8080}:8080')).toBe(8080);
    expect(hostPort('3000')).toBeNull();
    expect(hostPort({ target: 80, published: '8088' })).toBe(8088);
  });

  it('reads the root compose files and the pages', () => {
    for (const f of ROOT_COMPOSE_FILES) expect(repoCompose(f)?.services.size ?? 0, f).toBeGreaterThan(0);
    expect(repoCompose('docker-compose.yml')?.services.has('backend')).toBe(true);
    expect(publishedPorts.has(8080)).toBe(true);
    expect(pageTexts.has('README.md')).toBe(true);
    expect(pageTexts.size).toBeGreaterThan(10);
    const commands = [...pageTexts.values()].reduce((n, t) => n + composeCommands(t, isDir).length, 0);
    expect(commands).toBeGreaterThan(10);
  });

  it('every compose file, service and port the README and docs name is defined or is a listed gap', () => {
    const listed = new Set(KNOWN_GAPS.map(gapKey));
    const unlisted = [...foundKeys].filter((k) => !listed.has(k)).sort();
    expect(unlisted, 'not defined by the compose files: mend the page, or list it in KNOWN_GAPS (or PORT_EXCEPTIONS with what serves it)').toEqual([]);
  });

  it('no listed gap has been mended', () => {
    const mended = KNOWN_GAPS.filter((g) => !foundKeys.has(gapKey(g))).map(gapKey);
    expect(mended, 'these are no longer gaps: remove them from KNOWN_GAPS').toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length, gapKey(g)).toBeGreaterThan(0);
  });

  it('every port exception is still named by its page and not published by the compose files', () => {
    const stale = PORT_EXCEPTIONS.filter((e) => {
      const text = pageTexts.get(e.page);
      return text === undefined || !pagePorts(text).includes(e.port) || publishedPorts.has(e.port);
    }).map((e) => `${e.page} ${e.port}`);
    expect(stale, 'remove these from PORT_EXCEPTIONS').toEqual([]);
    for (const e of PORT_EXCEPTIONS) expect(e.servedBy.trim().length, `${e.page} ${e.port}`).toBeGreaterThan(0);
  });
});
