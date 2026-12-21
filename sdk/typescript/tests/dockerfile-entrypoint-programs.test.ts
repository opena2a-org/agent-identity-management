import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Programs the Dockerfiles' ENTRYPOINT, CMD and HEALTHCHECK run are in the
 * final stage (gaps listed).
 *
 * An ENTRYPOINT or CMD that names a binary or script the final stage never
 * receives gives an image that builds and then exits at once when it is run.
 * This test reads the tree as text only; it starts no container, runs no
 * docker command and uses no network.
 *
 * DOCKERFILES: every Dockerfile in the tree (found by walking it, as
 * compose-healthcheck-programs.test.ts does). The final stage's ENTRYPOINT,
 * CMD and HEALTHCHECK CMD are read in the JSON form and in the shell form.
 * A CMD behind an ENTRYPOINT is only arguments, so it names no program.
 *
 * PROGRAM: the first word of each command (shell form: of each command joined
 * by &&, ||, ; or |; `sh -c "..."` is read through), and, when that is an
 * interpreter such as node or python, the script it is given.
 *
 * HELD: a program is held by the final stage when
 *   - a COPY or ADD in the stage (or in an earlier stage the stage is FROM)
 *     puts it at that path, WORKDIR taken into account; a directory copied to
 *     a place above the path counts, as the directory's contents are not read;
 *   - a RUN installs a package of that name (apk add, apt-get install, ...);
 *   - the base image is known to carry it (BASE_IMAGES, with the reason).
 * A bare name is looked for in the usual PATH directories.
 *
 * COMPOSE: a service's `entrypoint`, or its `command` when the image has no
 * ENTRYPOINT of its own, replaces what the image starts and is checked the
 * same way against the image the service uses (its build, or the Dockerfile a
 * published image of this repository is built from). A bind mount of the
 * service puts the files under its target in the container, so a program
 * under a mount target is held (a mount whose source is a ${VARIABLE} is
 * taken as providing it). A command behind the ENTRYPOINT of an image from
 * outside the repository is arguments and is not read. A service whose image
 * is a ${VARIABLE} is not read.
 *
 * Programs found missing today are in KNOWN_GAPS. The test fails on a missing
 * program that is not listed and on a listed gap that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');

const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;
const DOCKERFILE_NAME = /^(?:Dockerfile(?:\.[\w.-]+)?|[\w.-]+\.Dockerfile|Containerfile)$/;

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv',
  'venv', '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target',
  'playwright-report', 'test-results',
]);

/** Published images of this repository and the Dockerfile each is built from. */
const PUBLISHED_FROM_DOCKERFILE: Record<string, string> = {
  'ghcr.io/opena2a-org/aim-server': 'infrastructure/docker/Dockerfile.backend',
  'ghcr.io/opena2a-org/aim-dashboard': 'infrastructure/docker/Dockerfile.frontend',
};

interface BaseImage {
  name: string;
  match: RegExp; // against the image reference without its digest
  programs: string[];
  entrypoint: boolean; // the image has an ENTRYPOINT of its own
  reason: string;
}

const BUSYBOX = ['sh', 'ash', 'busybox', 'wget', 'nc', 'cat', 'ls', 'env', 'sleep', 'tar', 'chown', 'mkdir'];

/** What each base image carries, and why. Only the images the tree uses. */
const BASE_IMAGES: BaseImage[] = [
  { name: 'alpine', match: /^alpine(:|$)/, programs: BUSYBOX, entrypoint: false, reason: 'alpine is busybox: its applets are sh, wget, nc and the like, but there is no node, curl or bash' },
  { name: 'playwright', match: /^mcr\.microsoft\.com\/playwright(:|$)/, programs: ['node', 'npm', 'npx', 'sh', 'bash'], entrypoint: false, reason: 'the Playwright image is Ubuntu with Node.js installed to run the Playwright package' },
  { name: 'hma-vhs', match: /^hma-vhs(:|$)/, programs: ['vhs', 'sh', 'bash'], entrypoint: false, reason: 'built locally from hackmyagent docs/vhs/docker (see docs/demo/README.md) as the VHS recorder image, Debian based' },
  { name: 'timescaledb', match: /^timescale\/timescaledb(:|$)/, programs: ['postgres', 'pg_isready', 'psql', 'sh'], entrypoint: true, reason: 'the postgres image with an extension; docker-entrypoint.sh starts it' },
  { name: 'redis', match: /^redis(:|$)/, programs: ['redis-server', 'redis-cli', 'sh'], entrypoint: true, reason: 'docker-entrypoint.sh starts redis-server' },
  { name: 'elasticsearch', match: /^docker\.elastic\.co\/elasticsearch\/elasticsearch(:|$)/, programs: ['sh', 'bash'], entrypoint: true, reason: 'the image starts elasticsearch through its own entrypoint' },
  { name: 'minio', match: /^minio\/minio(:|$)/, programs: ['minio', 'mc'], entrypoint: true, reason: 'the image entrypoint runs minio, arguments follow' },
  { name: 'nats', match: /^nats(:|$)/, programs: ['nats-server'], entrypoint: true, reason: 'the image entrypoint is nats-server' },
  { name: 'prometheus', match: /^prom\/prometheus(:|$)/, programs: ['prometheus', 'sh'], entrypoint: true, reason: 'the image entrypoint is /bin/prometheus' },
  { name: 'grafana', match: /^grafana\/grafana(:|$)/, programs: ['sh'], entrypoint: true, reason: 'the image entrypoint is /run.sh' },
  { name: 'loki', match: /^grafana\/loki(:|$)/, programs: ['loki'], entrypoint: true, reason: 'the image entrypoint is /usr/bin/loki' },
  { name: 'promtail', match: /^grafana\/promtail(:|$)/, programs: ['promtail'], entrypoint: true, reason: 'the image entrypoint is /usr/bin/promtail' },
  { name: 'tempo', match: /^grafana\/tempo(:|$)/, programs: ['tempo'], entrypoint: true, reason: 'the image entrypoint is /tempo' },
  { name: 'otel-collector', match: /^otel\/opentelemetry-collector-contrib(:|$)/, programs: ['otelcol-contrib'], entrypoint: true, reason: 'the image entrypoint is /otelcol-contrib' },
];

const PACKAGE_FOR: Record<string, string[]> = {
  pg_isready: ['postgresql-client', 'postgresql-client-common'],
  psql: ['postgresql-client'],
  'redis-cli': ['redis', 'redis-tools'],
  nc: ['netcat-openbsd', 'netcat', 'netcat-traditional', 'busybox-extras'],
  python3: ['python3'],
  python: ['python3', 'python'],
  pip: ['python3-pip'],
};

const INTERPRETERS = new Set(['node', 'nodejs', 'python', 'python3', 'sh', 'bash', 'ash', 'ruby', 'perl', 'deno', 'bun', 'tsx']);
const SHELLS = new Set(['sh', 'bash', 'ash']);
const BUILTINS = new Set([
  'exit', 'true', 'false', 'test', '[', '[[', 'echo', ':', 'cd', 'set', 'export', 'if', 'then', 'fi',
  'while', 'do', 'done', 'for', 'case', 'esac', '!', '{', '}', '(', ')', 'exec',
]);
const PATH_DIRS = ['/usr/local/sbin', '/usr/local/bin', '/usr/sbin', '/usr/bin', '/sbin', '/bin'];

interface Finding {
  file: string;
  line: number;
  program: string;
  why: string;
}

/** Real gaps today: none. An entry is { file, line, program, why } (why: one sentence). */
const KNOWN_GAPS: Finding[] = [];

// ---------------------------------------------------------------------------

function walk(dir: string, out: string[]): void {
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const full = join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue;
    }
    if (st.isDirectory()) walk(full, out);
    else if (st.isFile()) out.push(full);
  }
}

function listTree(root: string): string[] {
  const all: string[] = [];
  walk(root, all);
  return all.map((f) => f.slice(root.length + 1).split('\\').join('/')).sort();
}

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);

// ---- Dockerfile parsing -----------------------------------------------------------

interface Instr {
  op: string;
  args: string;
  line: number;
  workdir: string; // WORKDIR in force when the instruction runs
}
interface Stage {
  base: string;
  name: string;
  instrs: Instr[];
  workdir: string; // WORKDIR at the end of the stage
}

function expandArgs(s: string, args: Map<string, string>): string {
  return s.replace(/\$\{(\w+)(?::?-([^}]*))?\}|\$(\w+)/g, (m, a, d, b) => {
    const v = args.get(a ?? b);
    return v !== undefined && v !== '' ? v : d ?? m;
  });
}

export function parseDockerfile(text: string): Stage[] {
  const stages: Stage[] = [];
  const globalArgs = new Map<string, string>();
  let cur: Instr | null = null;
  const push = (i: Instr) => {
    if (i.op === 'ARG' && !stages.length) {
      const m = /^(\w+)=(.*)$/.exec(i.args.trim());
      if (m) globalArgs.set(m[1], m[2].replace(/^["']|["']$/g, ''));
      return;
    }
    if (i.op === 'FROM') {
      const m = /^(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?/i.exec(i.args.trim());
      const base = m ? expandArgs(m[1], globalArgs) : '';
      const prev = stages.findIndex((s) => s.name !== '' && s.name === base.toLowerCase());
      stages.push({ base, name: m && m[2] ? m[2].toLowerCase() : '', instrs: [], workdir: prev >= 0 ? stages[prev].workdir : '/' });
      return;
    }
    const st = stages[stages.length - 1];
    if (!st) return;
    i.workdir = st.workdir;
    if (i.op === 'WORKDIR') {
      const w = i.args.trim().replace(/^["']|["']$/g, '');
      st.workdir = posix.normalize(w.startsWith('/') ? w : posix.join(st.workdir, w));
    }
    st.instrs.push(i);
  };
  const lines = text.split('\n');
  let start = 0;
  lines.forEach((l, n) => {
    const t = l.trim();
    if (t.startsWith('#') || (!cur && t === '')) return;
    const cont = /\\\s*$/.test(l);
    const body = l.replace(/\\\s*$/, '').trim();
    if (cur) cur.args += ' ' + body;
    else {
      const m = /^(\w+)\s*(.*)$/.exec(body);
      if (!m) return;
      start = n + 1;
      cur = { op: m[1].toUpperCase(), args: m[2], line: start, workdir: '/' };
    }
    if (!cont) {
      push(cur);
      cur = null;
    }
  });
  if (cur) push(cur);
  return stages;
}

// ---- programs an instruction starts ---------------------------------------------

function jsonArray(s: string): string[] | undefined {
  const t = s.trim();
  if (!t.startsWith('[')) return undefined;
  try {
    const v = JSON.parse(t);
    return Array.isArray(v) && v.every((x) => typeof x === 'string') ? v : undefined;
  } catch {
    return undefined;
  }
}

function unquote(w: string): string {
  return w.replace(/^["'(]+|["')]+$/g, '');
}

/** Programs (and scripts given to interpreters) of one argv. */
function argvPrograms(argv: string[]): string[] {
  if (!argv.length) return [];
  const prog = argv[0];
  const base = posix.basename(prog);
  const out = [prog];
  if (SHELLS.has(base)) {
    const c = argv.indexOf('-c');
    if (c >= 0 && argv[c + 1] !== undefined) return [...out, ...shellPrograms(argv[c + 1])];
  }
  if (INTERPRETERS.has(base)) {
    const script = argv.slice(1).find((a) => !a.startsWith('-'));
    if (script) out.push(script.includes('/') ? script : `./${script}`); // a script is a path, not a PATH lookup
  }
  return out;
}

export function shellPrograms(cmd: string): string[] {
  const out: string[] = [];
  for (const part of cmd.split(/\|\||&&|;|\||\n/)) {
    const words = part.trim().split(/\s+/).filter(Boolean);
    while (words.length && (/^[A-Za-z_]\w*=/.test(words[0]) || words[0] === 'exec')) words.shift();
    if (!words.length) continue;
    const w = unquote(words[0]);
    if (!w || BUILTINS.has(w)) continue;
    out.push(...argvPrograms([w, ...words.slice(1).map(unquote)]));
  }
  return out;
}

/** The programs a command (JSON or shell form) starts. */
export function commandPrograms(args: string): string[] {
  const arr = jsonArray(args);
  return arr ? argvPrograms(arr) : shellPrograms(args);
}

interface Ref {
  line: number;
  program: string;
  from: string; // ENTRYPOINT, CMD or HEALTHCHECK
  workdir: string;
}

function stageRefs(st: Stage): Ref[] {
  const refs: Ref[] = [];
  const hasEntrypoint = st.instrs.some((i) => i.op === 'ENTRYPOINT' && !/^\[\s*\]$/.test(i.args.trim()));
  // only the last ENTRYPOINT and CMD of a stage count
  const last = (op: string) => [...st.instrs].reverse().find((i) => i.op === op);
  const take = (i: Instr | undefined, args: string) => {
    if (!i) return;
    for (const program of commandPrograms(args)) refs.push({ line: i.line, program, from: i.op, workdir: i.workdir });
  };
  take(last('ENTRYPOINT'), last('ENTRYPOINT')?.args ?? '');
  if (!hasEntrypoint) take(last('CMD'), last('CMD')?.args ?? '');
  const hc = last('HEALTHCHECK');
  if (hc) {
    const m = /^(?:--\S+\s+)*CMD\s+(.*)$/is.exec(hc.args.trim());
    if (m) take(hc, m[1]);
  }
  return refs;
}

// ---- is a program held by a stage ----------------------------------------------

function baseImageOf(ref: string): BaseImage | undefined {
  const key = ref.replace(/@sha256:\w+$/, '').replace(/^docker\.io\/(library\/)?/, '');
  return BASE_IMAGES.find((b) => b.match.test(key));
}

function installs(args: string, program: string): boolean {
  if (!/\b(?:apk\s+(?:--?\S+\s+)*add|apt-get\s+(?:-\S+\s+)*install|apt\s+(?:-\S+\s+)*install|yum\s+(?:-\S+\s+)*install|dnf\s+(?:-\S+\s+)*install|microdnf\s+(?:-\S+\s+)*install)\b/.test(args)) return false;
  const pk = new Set([program, ...(PACKAGE_FOR[program] ?? [])]);
  return args.split(/[\s&;|]+/).some((w) => pk.has(w));
}

function absolute(p: string, workdir: string): string {
  const n = posix.normalize(p.startsWith('/') ? p : posix.join(workdir, p));
  return n.length > 1 ? n.replace(/\/+$/, '') : n;
}

/** Does this COPY/ADD put a file at `path` (or a directory above it)? */
function copiesTo(i: Instr, path: string): boolean {
  if (i.op !== 'COPY' && i.op !== 'ADD') return false;
  const jarr = jsonArray(i.args);
  const words = (jarr ?? i.args.split(/\s+/)).filter((w) => w && !w.startsWith('--'));
  if (words.length < 2) return false;
  const destRaw = words[words.length - 1];
  const srcs = words.slice(0, -1);
  const dest = absolute(destRaw, i.workdir);
  const destIsDir = destRaw.endsWith('/') || destRaw === '.' || destRaw === '..' || srcs.length > 1;
  if (!destIsDir) {
    if (dest === path) return true;
    // a directory source copied to dest: contents are not read
    return path.startsWith(dest + '/') && srcs.some((s) => s.endsWith('/') || s === '.' || !/\.\w+$/.test(posix.basename(s)));
  }
  if (path === dest || path.startsWith(dest + '/')) {
    const rel = path.slice(dest.length + 1);
    // a file source lands at dest/basename; a directory source lands its contents in dest
    if (srcs.some((s) => posix.basename(s) === rel && !rel.includes('/'))) return true;
    return srcs.some((s) => s.endsWith('/') || s === '.' || s.endsWith('*') || !/\.\w+$/.test(posix.basename(s)) || rel.includes('/'));
  }
  return false;
}

type Verdict = { kind: 'held' } | { kind: 'missing'; why: string };

function stageHolds(stages: Stage[], idx: number, program: string, workdir: string, mounts: string[], seen = new Set<number>()): Verdict {
  const st = stages[idx];
  const isPath = program.includes('/');
  const paths = isPath ? [absolute(program, workdir)] : PATH_DIRS.map((d) => `${d}/${program}`);
  if (isPath && mounts.some((m) => paths[0] === m || paths[0].startsWith(m + '/'))) return { kind: 'held' };
  if (!isPath && mounts.some((m) => paths.some((p) => p === m || p.startsWith(m + '/')))) return { kind: 'held' };
  const name = posix.basename(program);
  for (const i of st.instrs) {
    if (i.op === 'RUN' && installs(i.args, name)) return { kind: 'held' };
    if (paths.some((p) => copiesTo(i, p))) return { kind: 'held' };
  }
  const base = st.base.toLowerCase();
  const prev = stages.findIndex((s, n) => n < idx && s.name !== '' && s.name === base);
  if (prev >= 0 && !seen.has(prev)) return stageHolds(stages, prev, program, workdir, mounts, new Set([...seen, idx]));
  if (base === 'scratch') return { kind: 'missing', why: `the stage is built FROM scratch and neither copies nor installs ${program}` };
  const img = baseImageOf(st.base);
  if (!img) return { kind: 'missing', why: `the base image ${st.base.replace(/@sha256:\w+$/, '')} is not in BASE_IMAGES and the stage neither copies nor installs ${program}` };
  if (!isPath && img.programs.includes(name)) return { kind: 'held' };
  if (isPath && PATH_DIRS.includes(posix.dirname(paths[0])) && img.programs.includes(name)) return { kind: 'held' };
  return { kind: 'missing', why: `the final stage is on ${img.name} (${img.reason}), which does not carry ${program}, and the stage neither copies nor installs it` };
}

// ---- analysis -------------------------------------------------------------------

export function analyseDockerfile(file: string, text: string): { findings: Finding[]; checked: number } {
  const stages = parseDockerfile(text);
  if (!stages.length) return { findings: [], checked: 0 };
  const idx = stages.length - 1;
  const findings: Finding[] = [];
  let checked = 0;
  for (const r of stageRefs(stages[idx])) {
    checked++;
    const v = stageHolds(stages, idx, r.program, r.workdir, []);
    if (v.kind === 'missing') findings.push({ file, line: r.line, program: r.program, why: `${r.from}: ${v.why}` });
  }
  return { findings, checked };
}

function mountTargets(volumes: unknown): string[] {
  const out: string[] = [];
  if (!Array.isArray(volumes)) return out;
  for (const v of volumes) {
    if (typeof v === 'string') {
      const parts = v.split(':');
      if (parts.length < 2) continue;
      const src = parts[0];
      if (/^(?:\.{1,2}\/|\/|\$|~)/.test(src)) out.push(posix.normalize(parts[1]));
    } else if (isObj(v) && v.type === 'bind' && typeof v.target === 'string') out.push(posix.normalize(v.target));
  }
  return out;
}

function listForm(v: unknown): string[] | undefined {
  if (Array.isArray(v)) return v.map(String);
  if (typeof v === 'string') return undefined;
  return undefined;
}

export function analyseCompose(
  file: string,
  text: string,
  readFile: (path: string) => string | undefined,
): { findings: Finding[]; checked: number } {
  const findings: Finding[] = [];
  let checked = 0;
  let doc: unknown;
  try {
    doc = load(text);
  } catch {
    return { findings, checked };
  }
  if (!isObj(doc) || !isObj(doc.services)) return { findings, checked };
  const dir = posix.dirname(file);
  const lines = text.split('\n');
  for (const [service, raw] of Object.entries(doc.services)) {
    if (!isObj(raw) || (raw.command === undefined && raw.entrypoint === undefined)) continue;
    const at = Math.max(1, lines.findIndex((l) => new RegExp(`^\\s{2}${service}:\\s*$`).test(l)) + 1);
    const lineOf = (key: string) => {
      for (let n = at; n < lines.length; n++) {
        if (n > at && /^\s{2}\S/.test(lines[n])) break;
        if (new RegExp(`^\\s{4}${key}:`).test(lines[n])) return n + 1;
      }
      return at;
    };
    const image = typeof raw.image === 'string' ? raw.image : '';
    const build = typeof raw.build === 'string' ? { context: raw.build } : isObj(raw.build) ? raw.build : undefined;
    const pub = Object.keys(PUBLISHED_FROM_DOCKERFILE).find((k) => image === k || image.startsWith(k + ':'));
    let stages: Stage[] | undefined;
    if (build && typeof build.context === 'string' && !/\$/.test(build.context + String(build.dockerfile ?? ''))) {
      const df = posix.normalize(posix.join(dir, build.context, typeof build.dockerfile === 'string' ? build.dockerfile : 'Dockerfile'));
      const t = readFile(df);
      if (t !== undefined) stages = parseDockerfile(t);
    } else if (pub) {
      const t = readFile(PUBLISHED_FROM_DOCKERFILE[pub]);
      if (t !== undefined) stages = parseDockerfile(t);
    } else if (/\$/.test(image) || (!image && !build)) {
      continue; // an image chosen at run time cannot be read
    }
    const mounts = mountTargets(raw.volumes);
    const ep = raw.entrypoint;
    const epArgv = listForm(ep);
    const keyOfWhat = ep !== undefined ? 'entrypoint' : 'command';
    let progs: string[];
    if (ep !== undefined) progs = epArgv ? argvPrograms(epArgv) : typeof ep === 'string' ? shellPrograms(ep) : [];
    else {
      const imageHasEntrypoint = stages
        ? stages[stages.length - 1].instrs.some((i) => i.op === 'ENTRYPOINT')
        : baseImageOf(image)?.entrypoint ?? false;
      if (imageHasEntrypoint) continue; // arguments to the image's own entrypoint
      const cmd = raw.command;
      progs = Array.isArray(cmd) ? argvPrograms(cmd.map(String)) : typeof cmd === 'string' ? shellPrograms(cmd) : [];
    }
    for (const program of progs) {
      checked++;
      const line = lineOf(keyOfWhat);
      const add = (why: string) => findings.push({ file, line, program, why: `${service} ${keyOfWhat}: ${why}` });
      if (stages) {
        const st = stages[stages.length - 1];
        const wd = typeof raw.working_dir === 'string' ? raw.working_dir : st.workdir;
        const v = stageHolds(stages, stages.length - 1, program, wd, mounts);
        if (v.kind === 'missing') add(v.why);
      } else if (build || pub) {
        add('the Dockerfile the service uses is not in the tree');
      } else {
        const img = baseImageOf(image);
        const name = posix.basename(program);
        const mounted = program.startsWith('/') && mounts.some((m) => program === m || program.startsWith(m + '/'));
        if (!mounted && !(img && img.programs.includes(name))) add(`the image ${image} is ${img ? `${img.name} (${img.reason}) and does not carry ${program}` : 'not in BASE_IMAGES'}`);
      }
    }
  }
  return { findings, checked };
}

const keyOf = (f: Finding) => `${f.file}:${f.line}:${f.program}`;

// ---------------------------------------------------------------------------------

describe('Dockerfile ENTRYPOINT, CMD and HEALTHCHECK programs are in the final stage', () => {
  const tree = listTree(ROOT);
  const dockerfiles = tree.filter((f) => DOCKERFILE_NAME.test(posix.basename(f)));
  const composeFiles = tree.filter((f) => COMPOSE_NAME.test(posix.basename(f)));
  const read = (p: string) => (existsSync(join(ROOT, p)) ? readFileSync(join(ROOT, p), 'utf8') : undefined);

  const findings: Finding[] = [];
  let checkedDockerfiles = 0;
  let checkedCompose = 0;
  for (const f of dockerfiles) {
    const r = analyseDockerfile(f, readFileSync(join(ROOT, f), 'utf8'));
    findings.push(...r.findings);
    checkedDockerfiles += r.checked;
  }
  for (const f of composeFiles) {
    const r = analyseCompose(f, readFileSync(join(ROOT, f), 'utf8'), (p) => (DOCKERFILE_NAME.test(posix.basename(p)) ? read(p) : undefined));
    findings.push(...r.findings);
    checkedCompose += r.checked;
  }

  it('finds the Dockerfiles, compose files and programs to check', () => {
    expect(dockerfiles).toContain('infrastructure/docker/Dockerfile.backend');
    expect(dockerfiles).toContain('infrastructure/docker/Dockerfile.frontend');
    expect(composeFiles).toContain('docker-compose.yml');
    expect(checkedDockerfiles).toBeGreaterThan(0);
    expect(checkedCompose).toBeGreaterThan(0);
  });

  it('has no missing program beyond the known gaps, and every known gap still exists', () => {
    expect(findings.map(keyOf).sort()).toEqual(KNOWN_GAPS.map(keyOf).sort());
  });

  it('gives every known gap a reason', () => {
    for (const g of KNOWN_GAPS) expect(g.why.length).toBeGreaterThan(10);
  });

  it('gives every base image in the table a reason and programs', () => {
    for (const b of BASE_IMAGES) {
      expect(b.reason.length).toBeGreaterThan(10);
      expect(b.programs.length).toBeGreaterThan(0);
    }
  });

  describe('self-check', () => {
    const run = (df: string) => analyseDockerfile('Dockerfile', df).findings.map((f) => `${f.line}:${f.program}`);

    it('reads the JSON and the shell form', () => {
      expect(commandPrograms('["node", "server.js"]')).toEqual(['node', './server.js']);
      expect(commandPrograms('node server.js')).toEqual(['node', './server.js']);
      expect(commandPrograms('["sh", "-c", "curl -f x || exit 1"]')).toEqual(['sh', 'curl']);
      expect(commandPrograms('wget -q x && nc -z y')).toEqual(['wget', 'nc']);
    });

    it('flags a script the final stage never receives', () => {
      expect(run('FROM alpine:3.21\nWORKDIR /app\nCMD ["./run"]\n')).toEqual(['3:./run']);
    });

    it('accepts a file copied in, with WORKDIR taken into account', () => {
      expect(run('FROM alpine:3.21\nWORKDIR /app\nCOPY bin/run ./\nCMD ["./run"]\n')).toEqual([]);
      expect(run('FROM alpine:3.21\nWORKDIR /app\nCOPY bin/run /app/run\nENTRYPOINT /app/run\n')).toEqual([]);
    });

    it('does not take a copy into an earlier stage that is not the final one', () => {
      expect(run('FROM alpine:3.21 AS b\nCOPY run /bin/run\nFROM alpine:3.21\nCMD ["run"]\n')).toEqual(['4:run']);
    });

    it('follows a final stage that is FROM an earlier one', () => {
      expect(run('FROM alpine:3.21 AS b\nCOPY run /bin/run\nFROM b\nCMD ["run"]\n')).toEqual([]);
    });

    it('accepts an installed package and a program of the base image', () => {
      expect(run('FROM alpine:3.21\nRUN apk add --no-cache \\\n  curl\nCMD ["curl", "x"]\n')).toEqual([]);
      expect(run('FROM alpine:3.21\nCMD ["sh", "-c", "wget x"]\n')).toEqual([]);
      expect(run('FROM alpine:3.21\nCMD ["node", "server.js"]\n')).toEqual(['2:node', '2:./server.js']);
    });

    it('reads a HEALTHCHECK and ignores a CMD behind an ENTRYPOINT', () => {
      expect(run('FROM alpine:3.21\nHEALTHCHECK --interval=5s CMD curl -f http://x\n')).toEqual(['2:curl']);
      expect(run('FROM alpine:3.21\nENTRYPOINT ["sh"]\nCMD ["--flag"]\n')).toEqual([]);
    });

    it('resolves an ARG base image and flags an unknown one', () => {
      expect(run('ARG B=alpine:3.21\nFROM ${B}\nCMD ["sh"]\n')).toEqual([]);
      expect(run('FROM example.org/mystery:1\nCMD ["x"]\n')).toEqual(['2:x']);
    });

    it('checks a compose command against its image, and honours mounts', () => {
      const df = (p: string) => (p === 'Dockerfile' ? 'FROM alpine:3.21\n' : undefined);
      const c = (extra: string) => analyseCompose('compose.yml', `services:\n  web:\n    build: .\n    command: ["node", "/work/a.mjs"]\n${extra}`, df).findings.map((f) => f.program);
      expect(c('')).toEqual(['node', '/work/a.mjs']);
      expect(c('    volumes:\n      - ./lib:/work:ro\n')).toEqual(['node']);
    });
  });
});
