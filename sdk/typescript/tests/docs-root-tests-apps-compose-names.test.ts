import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Checks that each compose file, service and localhost port the Markdown at the repository's root
 * (all but README.md) and the Markdown under tests/ and apps/ names is defined by a repository
 * compose file (a port under apps/ may be the page's own program's). To mend a gap, fix the page or
 * compose file and remove its KNOWN_GAPS entry; stale entries fail.
 *
 * tests/docs-compose-names.test.ts holds README.md and docs/ to this, and
 * tests/outer-markdown-compose.test.ts the examples, SDK and infrastructure Markdown; this test
 * carries the rules of the latter to the pages contributors, operators and testers start, restart
 * and reach services from: CONTRIBUTING.md, HARDENING.md, tests/README.md and the Markdown under
 * apps/. That file's reader is repeated here as it stands (importing a test file would run its
 * tests a second time); only the set of pages differs.
 *
 * Documents: the tracked Markdown at the root other than README.md and under tests/ and apps/,
 * node_modules and build output left out, the set of tests/root-markdown-http-routes.test.ts,
 * tests/root-markdown-language-versions.test.ts and tests/docs-root-tests-apps-shell-syntax.test.ts.
 *
 * What is judged:
 *   (a) Compose files. Every value of -f / --file of a `docker compose` or `docker-compose`
 *       command (in a code block or a code span), and every other compose file name a code block
 *       or code span shows (`docker-compose.yml`, `compose.yaml`, `x/docker-compose.dev.yml`),
 *       exists. A relative name is resolved against the page's own folder and against the
 *       repository's root, and for a command also against the folders an earlier `cd` of the
 *       same block moved into.
 *   (b) Services. For the subcommands that take service names (up, logs, exec, run, restart,
 *       stop, start, build, pull, rm, kill), each service named is a key under `services:` of
 *       the compose files the command addresses: its -f files, else the compose file Compose
 *       finds from the folder the command runs in, looking upward to the root as Compose does.
 *       Before any `cd` a command may run in the page's folder or the root; the first that leads
 *       to a compose file is taken. For exec and run only the first positional argument is a
 *       service.
 *   (c) Ports. Every `localhost:<port>` and `127.0.0.1:<port>` a page shows, in code or prose,
 *       is a host port some compose file of the repository publishes under `ports:` (a
 *       `${NAME:-default}` form counts as its default). A port that is not is still no claim
 *       about compose when it belongs to the page's own program, by this rule: a file git
 *       tracks under the page's folder that is neither Markdown nor a test (isTestFile) sets it,
 *       as an address (`localhost:5151`, `127.0.0.1:5151`, `0.0.0.0:5151`) or as a port setting
 *       (`port=5151`, `PORT: 5151`, `"port": 5151`). A root page never takes this rule.
 *
 * Nothing is started: no container, no docker program, no network. Files are read, never changed.
 */

type GapKind = 'compose-file' | 'service' | 'port';

interface Gap {
  /** The page, relative to the repository's root. */
  page: string;
  kind: GapKind;
  /** The file path, service name or port number as the page writes it. */
  name: string;
}

interface KnownGap extends Gap {
  reason: string;
}

/**
 * What failed these rules when this test was added, each with why. The pages are held by other
 * open tasks, so they are listed here and not mended.
 */
const KNOWN_GAPS: readonly KnownGap[] = [
  { page: 'CHANGELOG.md', kind: 'compose-file', name: 'docker-compose.monitoring.yml', reason: 'an entry recording that pages once told readers to start this file; no compose file of that name exists' },
  { page: 'CHANGELOG.md', kind: 'compose-file', name: 'docker-compose.prod.yml', reason: 'an entry recording that pages once told readers to start this file; no compose file of that name exists' },
  { page: 'CHANGELOG.md', kind: 'port', name: '13900', reason: 'a dashboard opened on another host port in a measurement; no compose file publishes it' },
  { page: 'CHANGELOG.md', kind: 'port', name: '18080', reason: 'a self-hosted API on a port other than 8080 in a measurement of the SDKs; no compose file publishes it' },
  { page: 'CHANGELOG.md', kind: 'port', name: '18081', reason: 'an AIM_BACKEND_PORT override and a stand-in API in measurements; the compose default is 8080' },
  { page: 'CHANGELOG.md', kind: 'port', name: '18082', reason: 'an AIM_BACKEND_PORT override and a stand-in API in measurements; the compose default is 8080' },
  { page: 'CHANGELOG.md', kind: 'port', name: '18888', reason: 'a reverse proxy in front of the stack in a measurement; no compose file publishes it' },
  { page: 'CHANGELOG.md', kind: 'port', name: '18999', reason: 'an AIM_API_URL on a port other than 8080 in a measurement; no compose file publishes it' },
  { page: 'CHANGELOG.md', kind: 'port', name: '8081', reason: 'a second stack started with AIM_BACKEND_PORT=8081 in a measurement; the compose default is 8080' },
  { page: 'CHANGELOG.md', kind: 'port', name: '9464', reason: 'the metrics listener the backend opens on loopback; no compose file publishes it' },
  { page: 'CHANGELOG.md', kind: 'service', name: 'aim-backend', reason: 'a container name, quoted from the wrong commands an entry records as mended; the service is backend' },
  { page: 'CHANGELOG.md', kind: 'service', name: 'aim-frontend', reason: 'a container name, quoted from the wrong command an entry records as mended; the service is frontend' },
  { page: 'CHANGELOG.md', kind: 'service', name: 'aim-postgres', reason: 'a container name, quoted from the wrong command an entry records as mended; the service is postgres' },
  { page: 'CHANGELOG.md', kind: 'service', name: 'aim-redis', reason: 'a container name, quoted from the wrong command an entry records as mended; the service is redis' },
  { page: 'CHANGELOG.md', kind: 'service', name: 'identity-backend', reason: 'an old container name, quoted from the wrong command an entry records as mended; the service is backend' },
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;
const DEFAULT_COMPOSE_NAMES = ['compose.yaml', 'compose.yml', 'docker-compose.yml', 'docker-compose.yaml'];
/** A compose file's name, with an optional folder: `docker-compose.yml`, `../../docker-compose.quickstart.yml`. */
const COMPOSE_NAME = /(?<![\w$<>{}/.-])((?:\.{1,2}\/|[\w-][\w.-]*\/)*(?:docker-)?compose(?:[.-][\w-]+)*\.ya?ml)(?![\w.-])/g;

// ---------------------------------------------------------------------------
// Reading a page (after tests/docs-compose-names.test.ts).
// ---------------------------------------------------------------------------

/** The fenced code blocks of a Markdown text, each as its lines, and the text outside them. */
export function splitPage(markdown: string): { blocks: string[][]; prose: string[] } {
  const blocks: string[][] = [];
  const prose: string[] = [];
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
    else prose.push(line);
  }
  return { blocks, prose };
}

/** The inline code spans of the text outside the fenced blocks. */
export function codeSpans(prose: string[]): string[] {
  const spans: string[] = [];
  for (const m of prose.join('\n').matchAll(/(`+)(?!`)([\s\S]+?)(?<!`)\1(?!`)/g)) spans.push(m[2].replace(/\n/g, ' ').trim());
  return spans;
}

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
    if (c === ';' || c === '|' || (c === '&' && !/[<>]$/.test(word))) {
      endCommand();
      continue;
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
  /**
   * The folders, relative to the root ('' for the root), the command may run in, most likely
   * first; null when an earlier `cd` left the folder unknown.
   */
  cwds: string[] | null;
  /** Every folder an earlier `cd` of the block moved into, relative to the root. */
  cdDirs: string[];
  subcommand: string | null;
  /** The service names the command names (empty for subcommands that take none). */
  services: string[];
  /** The command as written, for messages. */
  text: string;
}

/** Whether `rel` (relative to the root, '' for the root) is a folder. */
export type IsDir = (rel: string) => boolean;

function words2command(words: string[], cwds: string[] | null, cdDirs: string[]): ComposeCommand | null {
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
  return { files, cwds: cwds === null ? null : [...cwds], cdDirs: [...cdDirs], subcommand, services, text: words.join(' ') };
}

/**
 * Every `docker compose` / `docker-compose` command of a page, in its fenced code blocks and its
 * code spans. A block starts in the page's folder or the root (`pageDir` first); a `cd` moves
 * each of those it can.
 */
export function composeCommands(markdown: string, pageDir: string, isDir: IsDir): ComposeCommand[] {
  const out: ComposeCommand[] = [];
  const { blocks, prose } = splitPage(markdown);
  const start = pageDir ? [pageDir, ''] : [''];
  const units: string[][] = [...blocks.map(logicalLines), ...codeSpans(prose).map((s) => [s])];
  for (const lines of units) {
    let cwds: string[] | null = [...start];
    const cdDirs: string[] = [];
    for (const line of lines) {
      for (const words of shellCommands(line)) {
        if (words[0] === 'cd') {
          const target = words[1];
          if (cwds === null || target === undefined || /^[~/$<]/.test(target) || target === '-') {
            cwds = null;
            continue;
          }
          const next: string[] = [];
          for (const c of cwds) {
            const n = posix.normalize(posix.join(c, target)).replace(/\/$/, '');
            const dir = n === '.' ? '' : n;
            if (!dir.startsWith('..') && isDir(dir) && !next.includes(dir)) next.push(dir);
          }
          cwds = next.length ? next : null;
          for (const d of next) if (d && !cdDirs.includes(d)) cdDirs.push(d);
          continue;
        }
        const cmd = words2command(words, cwds, cdDirs);
        if (cmd) out.push(cmd);
      }
    }
  }
  return out;
}

/** Every compose file name a page shows in a code block or a code span (placeholders and absolute paths left out). */
export function composeFileNames(markdown: string): string[] {
  const { blocks, prose } = splitPage(markdown);
  const texts = [...blocks.map((b) => b.join('\n')), ...codeSpans(prose)];
  const names: string[] = [];
  for (const t of texts) for (const m of t.matchAll(COMPOSE_NAME)) if (!names.includes(m[1])) names.push(m[1]);
  return names;
}

/** Every `localhost:<port>` and `127.0.0.1:<port>` of a page, code and prose alike. */
export function pagePorts(markdown: string): number[] {
  const ports: number[] = [];
  for (const m of markdown.matchAll(/(?<![\w.])(?:localhost|127\.0\.0\.1):(\d{1,5})(?!\d)/g)) ports.push(Number(m[1]));
  return ports;
}

/** Whether a source or configuration text sets `port`, as an address or as a port setting. */
export function setsPort(text: string, port: number): boolean {
  const p = String(port);
  const address = new RegExp(`(?<![\\w.])(?:localhost|127\\.0\\.0\\.1|0\\.0\\.0\\.0):${p}(?!\\d)`);
  const setting = new RegExp(`\\bport['"]?\\s*[:=]\\s*['"]?${p}(?!\\d)`, 'i');
  return address.test(text) || setting.test(text);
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
  /** Host ports the repository's compose files publish. */
  publishedPorts: Set<number>;
  /** Whether a non-Markdown file git tracks under `dir` sets `port` (rule (c)). */
  ownProgramPort: (dir: string, port: number) => boolean;
}

/** The repository file a relative name means, tried from each base in turn; null when none. */
function resolveName(name: string, bases: string[], ctx: JudgeContext): string | null {
  if (/^[~/$<]/.test(name)) return null;
  for (const base of bases) {
    const rel = posix.normalize(posix.join(base, name));
    if (!rel.startsWith('..') && ctx.isFile(rel)) return rel;
  }
  return null;
}

/** The compose file Compose finds from `dir`: its own, else the nearest folder above that has one. */
function composeFileFrom(dir: string, ctx: JudgeContext): string | null {
  let d = dir;
  for (;;) {
    for (const n of DEFAULT_COMPOSE_NAMES) {
      const rel = d ? posix.join(d, n) : n;
      if (ctx.isFile(rel)) return rel;
    }
    if (!d) return null;
    const up = posix.dirname(d);
    d = up === '.' ? '' : up;
  }
}

/** The gaps of one page. */
export function judgePage(page: string, markdown: string, ctx: JudgeContext): Gap[] {
  const gaps: Gap[] = [];
  const pageDir = posix.dirname(page) === '.' ? '' : posix.dirname(page);
  const seen = new Set<string>();
  const add = (g: Gap) => {
    const k = gapKey(g);
    if (!seen.has(k)) {
      seen.add(k);
      gaps.push(g);
    }
  };
  const commands = composeCommands(markdown, pageDir, ctx.isDir);
  const flagFiles = new Set<string>();
  for (const cmd of commands) {
    const bases = [...(cmd.cwds ?? []), ...cmd.cdDirs, pageDir, ''];
    const resolved: string[] = [];
    let missing = false;
    for (const f of cmd.files) {
      flagFiles.add(f);
      const rel = resolveName(f, bases, ctx);
      if (rel === null) {
        add({ page, kind: 'compose-file', name: f });
        missing = true;
      } else {
        resolved.push(rel);
      }
    }
    if (missing || cmd.services.length === 0) continue;
    let files = resolved;
    if (!files.length) {
      const found = (cmd.cwds ?? ['']).map((d) => composeFileFrom(d, ctx)).find((f) => f !== null);
      files = [found ?? 'docker-compose.yml'];
    }
    const defined = new Set<string>();
    for (const f of files) for (const s of ctx.compose(f)?.services ?? []) defined.add(s);
    for (const s of cmd.services) if (!defined.has(s)) add({ page, kind: 'service', name: s });
  }
  for (const name of composeFileNames(markdown)) {
    if (flagFiles.has(name)) continue; // judged above, with the block's `cd`s
    if (resolveName(name, [pageDir, ''], ctx) === null) add({ page, kind: 'compose-file', name });
  }
  for (const p of pagePorts(markdown)) {
    if (!ctx.publishedPorts.has(p) && !ctx.ownProgramPort(pageDir, p)) add({ page, kind: 'port', name: String(p) });
  }
  return gaps;
}

const gapKey = (g: Gap) => `${g.page} ${g.kind} ${g.name}`;

// ---------------------------------------------------------------------------
// The repository.
// ---------------------------------------------------------------------------

const tracked = execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 256 * 1024 * 1024 })
  .split('\0')
  .filter((f) => f.length > 0);

const pages = tracked
  .filter(
    (p) =>
      /\.(md|markdown|mdx)$/i.test(p) &&
      p !== 'README.md' &&
      (!p.includes('/') || /^(?:tests|apps)\//.test(p)) &&
      !LEFT_OUT_DIR.test(p) &&
      isFile(p),
  )
  .filter((p, i, all) => all.indexOf(p) === i)
  .sort();
const composeFiles = tracked.filter((f) => /(^|\/)(docker-)?compose(\.[\w-]+)*\.ya?ml$/.test(f)).sort();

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

const publishedPorts = new Set<number>();
for (const f of composeFiles) for (const p of repoCompose(f)?.ports ?? []) publishedPorts.add(p);

/** A test, not the program: a file under a tests/, test/ or __tests__/ folder, or named *.test.*, *.spec.*, *_test.*, test_*.py or *Test.java. */
export function isTestFile(rel: string): boolean {
  const base = posix.basename(rel);
  return (
    /(^|\/)(tests?|__tests__)\//.test(rel) ||
    /\.(test|spec)\.[^.]+$/.test(base) ||
    /_test\.[^.]+$/.test(base) ||
    /^test_.*\.py$/.test(base) ||
    /Tests?\.java$/.test(base)
  );
}

const folderTexts = new Map<string, string[]>();
/** The texts of the non-Markdown, non-test files git tracks under `dir`, read once per folder. */
function sourcesUnder(dir: string): string[] {
  if (!folderTexts.has(dir)) {
    const texts: string[] = [];
    for (const f of tracked) {
      if (dir && !f.startsWith(`${dir}/`)) continue;
      if (/\.(md|markdown)$/i.test(f) || isTestFile(f)) continue;
      try {
        if (statSync(join(REPO_ROOT, f)).size > 2 * 1024 * 1024) continue;
        texts.push(readFileSync(join(REPO_ROOT, f), 'utf8'));
      } catch {
        // a file git lists but the checkout lacks
      }
    }
    folderTexts.set(dir, texts);
  }
  return folderTexts.get(dir)!;
}

const repoContext: JudgeContext = {
  isFile,
  isDir,
  compose: repoCompose,
  publishedPorts,
  // The root is no program's own folder: a root page never takes this rule.
  ownProgramPort: (dir, port) => dir !== '' && sourcesUnder(dir).some((t) => setsPort(t, port)),
};

const pageTexts = new Map(pages.map((p) => [p, readFileSync(join(REPO_ROOT, p), 'utf8')]));
const foundGaps: Gap[] = [];
for (const [page, text] of pageTexts) foundGaps.push(...judgePage(page, text, repoContext));
const foundKeys = new Set(foundGaps.map(gapKey));

describe('compose files, services and ports the root, tests/ and apps/ Markdown name', () => {
  it('reports a missing compose file, an undefined service and an unpublished port of a made-up page', () => {
    const invented = ['aim', 'nowhere', 'service', '7731'].join('-');
    const page = [
      '# Made-up page',
      '',
      '```bash',
      'docker compose up -d postgres ' + invented,
      'docker compose -f ../../docker-compose.yml logs -f --tail 50 backend',
      'docker compose -f missing-compose.yml up -d',
      'cd ../..',
      'docker compose exec -T postgres psql -U postgres -c "SELECT 1"',
      '```',
      '',
      'Start it with `docker compose up -d frontend`, edit `compose.override.yml`, and open',
      'http://localhost:3000, http://localhost:5151 and http://localhost:3999.',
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
      isDir: (rel) => ['', 'apps', 'apps/demo'].includes(rel),
      compose: (rel) => (rel === 'docker-compose.yml' ? madeUp : null),
      publishedPorts: madeUp.ports,
      ownProgramPort: (dir, port) => dir === 'apps/demo' && port === 5151,
    };
    const gaps = judgePage('apps/demo/README.md', page, ctx);
    expect(gaps.filter((g) => g.kind === 'service').map((g) => g.name)).toEqual([invented]);
    expect(gaps.filter((g) => g.kind === 'compose-file').map((g) => g.name)).toEqual(['missing-compose.yml', 'compose.override.yml']);
    expect(gaps.filter((g) => g.kind === 'port').map((g) => g.name)).toEqual(['3999']);
  });

  it('reports nothing for a true compose file, service and port, and a made-up one against the repository', () => {
    const truePage = [
      '```bash',
      'docker compose -f docker-compose.yml up -d postgres redis backend',
      'docker compose logs -f backend',
      '```',
      '',
      'The API answers on http://localhost:8080.',
    ].join('\n');
    expect(judgePage('CONTRIBUTING.md', truePage, repoContext)).toEqual([]);
    const madeUp = ['aim', 'nowhere'].join('-');
    const falsePage = ['```bash', `docker compose -f ${madeUp}.compose.yml up -d`, `docker compose restart ${madeUp}`, '```'].join('\n');
    expect(judgePage('CONTRIBUTING.md', falsePage, repoContext).map(gapKey)).toEqual([
      `CONTRIBUTING.md compose-file ${madeUp}.compose.yml`,
      `CONTRIBUTING.md service ${madeUp}`,
    ]);
  });

  it('reads the commands, compose names and ports of a page', () => {
    const page = [
      '```bash',
      'cd apps/backend/deployments/otel-demo',
      'docker compose -f docker-compose.yml up -d otel-collector',
      'docker compose run --rm -e A=1 bootstrap ./aim-server migrate',
      'docker-compose logs backend --tail 100 > out.log 2>&1',
      'docker compose restart <service>',
      '```',
      '',
      'Or run `docker compose -f ../docker-compose.quickstart.yml up -d backend` here.',
    ].join('\n');
    const dirs = ['', 'apps', 'apps/backend', 'apps/backend/deployments', 'apps/backend/deployments/otel-demo', 'examples', 'examples/x'];
    const cmds = composeCommands(page, 'examples/x', (rel) => dirs.includes(rel));
    expect(cmds.map((c) => [c.subcommand, c.files, c.services])).toEqual([
      ['up', ['docker-compose.yml'], ['otel-collector']],
      ['run', [], ['bootstrap']],
      ['logs', [], ['backend']],
      ['restart', [], []],
      ['up', ['../docker-compose.quickstart.yml'], ['backend']],
    ]);
    expect(cmds[0].cwds).toEqual(['apps/backend/deployments/otel-demo']);
    expect(cmds[4].cwds).toEqual(['examples/x', '']);
    expect(composeFileNames(page)).toEqual(['docker-compose.yml', '../docker-compose.quickstart.yml']);
    expect(composeFileNames('`docker compose -f $FILE up`, `~/x/compose.yml`, `<your>/compose.yml`, `compose.yamlx`')).toEqual([]);
    expect(pagePorts('a `localhost:8080`, http://127.0.0.1:9464/metrics, localhost:<PORT>, 10.0.0.1:80')).toEqual([8080, 9464]);
    expect(setsPort("app.run(host='0.0.0.0', port=5151)", 5151)).toBe(true);
    expect(setsPort('const url = "http://localhost:47011";', 47011)).toBe(true);
    expect(setsPort('"port": 18080', 18080)).toBe(true);
    expect(setsPort('timeout = 51510', 5151)).toBe(false);
    expect(hostPort('127.0.0.1:${X:-5432}:5432')).toBe(5432);
    expect(hostPort('${X:-8080}:8080')).toBe(8080);
    expect(hostPort('3000')).toBeNull();
    expect(hostPort({ target: 80, published: '8088' })).toBe(8088);
  });

  it('reads the compose files and the root, tests/ and apps/ Markdown', () => {
    expect(composeFiles).toContain('docker-compose.yml');
    for (const f of composeFiles) expect(repoCompose(f)?.services.size ?? 0, f).toBeGreaterThan(0);
    expect(publishedPorts.has(8080)).toBe(true);
    for (const doc of ['CONTRIBUTING.md', 'HARDENING.md', 'tests/README.md']) expect(pages).toContain(doc);
    expect(pages.some((p) => p.startsWith('apps/'))).toBe(true);
    expect(pages).not.toContain('README.md');
    expect(pages.filter((p) => LEFT_OUT_DIR.test(p) || p.split('/').includes('node_modules'))).toEqual([]);
    const commands = pages.reduce((n, p) => n + composeCommands(pageTexts.get(p)!, posix.dirname(p), isDir).length, 0);
    expect(commands).toBeGreaterThan(5);
    console.log(`docs-root-tests-apps-compose-names: ${pages.length} pages, ${commands} compose commands, ${foundGaps.length} gaps found, ${KNOWN_GAPS.length} listed`);
  });

  it('every compose file, service and port named is defined or is a listed gap', () => {
    const listed = new Set(KNOWN_GAPS.map(gapKey));
    const unlisted = foundGaps.filter((g) => !listed.has(gapKey(g))).map(gapKey).sort();
    expect(unlisted, 'not defined by the compose files: mend the page or the compose file, or list it in KNOWN_GAPS with a reason').toEqual([]);
  });

  it('no listed gap has been mended, and each has a reason', () => {
    const mended = KNOWN_GAPS.filter((g) => !foundKeys.has(gapKey(g))).map(gapKey);
    expect(mended, 'these are no longer gaps: remove them from KNOWN_GAPS').toEqual([]);
    expect(new Set(KNOWN_GAPS.map(gapKey)).size).toBe(KNOWN_GAPS.length);
    for (const g of KNOWN_GAPS) expect(g.reason.trim().length, gapKey(g)).toBeGreaterThan(0);
  });
});
