import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Programs the compose healthchecks run are present in the images those
 * services use (gaps listed).
 *
 * A healthcheck that runs curl in an image without curl leaves the container
 * unhealthy for ever, and every service that waits on it never starts. This
 * test reads the compose files as YAML and the Dockerfiles as text only; it
 * starts no container and runs no docker command.
 *
 * COMPOSE FILES: every docker-compose*.yml / compose*.yml (and .yaml) in the
 * tree, found by walking it as compose-internal-references.test.ts does.
 *
 * PROGRAM: for each service with a healthcheck, the test is read in its CMD
 * form (the word after CMD), CMD-SHELL form and plain string form. In a shell
 * form the first word of each command joined by ||, &&, ; or | is a program
 * (leading VAR=value words and shell builtins such as exit are not).
 *
 * IMAGE: a service with a build is checked against the final stage of the
 * Dockerfile it builds. A service on a published image of this repository
 * (PUBLISHED_FROM_DOCKERFILE) is checked against the Dockerfile that image is
 * built from. Any other published image is checked against IMAGE_FAMILIES.
 * In a Dockerfile stage the program is present when a RUN installs it (apk
 * add, apt-get install and the like), a COPY/ADD puts it in, or the stage's
 * base (an earlier stage, followed; or an image in IMAGE_FAMILIES) carries it.
 *
 * Missing programs are listed in KNOWN_GAPS; cases that cannot be decided
 * are listed in UNDECIDED. The test fails on an unlisted case and on a listed
 * case that no longer exists.
 */

const ROOT = join(__dirname, '..', '..', '..');

const ROOT_COMPOSE = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;
const DOCKERFILE_NAME = /^(?:Dockerfile(?:\.[\w.-]+)?|[\w.-]+\.Dockerfile|Containerfile)$/;

const SKIP_DIRS = new Set([
  '.git', 'node_modules', '.next', 'out', 'build', 'dist', 'coverage', '.turbo', '.venv',
  'venv', '.tox', '__pycache__', '.pytest_cache', '.mypy_cache', 'vendor', 'target',
  'playwright-report', 'test-results',
]);

/** Published images of this repository and the Dockerfile each is built from. */
const PUBLISHED_FROM_DOCKERFILE: Record<string, string> = {
  // docker-compose.yml builds aim-server from this file under the same image name
  'ghcr.io/opena2a-org/aim-server': 'infrastructure/docker/Dockerfile.backend',
  // docker-compose.yml builds aim-dashboard from this file under the same image name
  'ghcr.io/opena2a-org/aim-dashboard': 'infrastructure/docker/Dockerfile.frontend',
};

interface Family {
  name: string;
  match: RegExp; // against "<image path>:<tag>" without registry-less digest
  programs: string[];
  note: string; // what the entry rests on
}

/** What each published image family carries; only the families the tree uses. */
const IMAGE_FAMILIES: Family[] = [
  // Alpine ships busybox, whose applets include wget and nc but not curl
  { name: 'alpine', match: /^alpine(:|$)/, programs: ['wget', 'nc', 'sh'], note: 'busybox applets' },
  // timescaledb is the postgres image plus the extension; postgres client tools are installed
  { name: 'timescaledb', match: /^timescale\/timescaledb(:|$)/, programs: ['pg_isready', 'psql', 'sh'], note: 'postgres tools' },
  // the redis image installs the server package with redis-cli beside redis-server
  { name: 'redis', match: /^redis(:|$)/, programs: ['redis-cli', 'sh'], note: 'redis-cli' },
  // the elasticsearch image is a UBI/Ubuntu base on which curl is installed for its own tooling
  { name: 'elasticsearch', match: /^elastic(?:search)?\/elasticsearch(:|$)|\/elasticsearch\/elasticsearch(:|$)/, programs: ['curl', 'sh'], note: 'curl' },
  // minio images dropped curl and wget from their minimal base; only mc and minio are shipped
  { name: 'minio', match: /^minio\/minio(:|$)/, programs: ['mc', 'minio', 'sh'], note: 'no curl, no wget' },
  // nats:*-alpine is an alpine base, so busybox wget is there
  { name: 'nats-alpine', match: /^nats:[^:]*alpine/, programs: ['wget', 'nc', 'sh'], note: 'alpine busybox' },
  // prom/prometheus is built on a busybox base image, which has wget
  { name: 'prometheus', match: /^prom\/prometheus(:|$)/, programs: ['wget', 'nc', 'sh'], note: 'busybox base' },
  // grafana/grafana default tag is alpine based, so busybox wget is there
  { name: 'grafana', match: /^grafana\/grafana(:|$)/, programs: ['wget', 'nc', 'sh'], note: 'alpine base' },
  // grafana/loki is built on an alpine base, so busybox wget is there
  { name: 'loki', match: /^grafana\/loki(:|$)/, programs: ['wget', 'nc', 'sh'], note: 'alpine base' },
];

/** Dockerfile base images the stage walk knows: same table, keyed by image name. */
const BUILTINS = new Set([
  'exit', 'true', 'false', 'test', '[', '[[', 'echo', ':', 'cd', 'set', 'export', 'if', 'then', 'fi',
  'while', 'do', 'done', 'for', 'case', 'esac', '!', '{', '}', '(', ')',
]);

const PACKAGE_FOR: Record<string, string[]> = {
  pg_isready: ['postgresql-client', 'postgresql-client-common'],
  psql: ['postgresql-client'],
  'redis-cli': ['redis', 'redis-tools'],
  nc: ['netcat-openbsd', 'netcat', 'netcat-traditional', 'busybox-extras'],
};

interface Finding {
  file: string;
  service: string;
  program: string;
  why: string;
}

/** Real gaps today. */
const KNOWN_GAPS: Finding[] = [
  {
    file: 'docker-compose.yml',
    service: 'minio',
    program: 'curl',
    why: 'the minio/minio image carries no curl (or wget), so the healthcheck never succeeds; use mc ready or a base image with curl',
  },
];

/** Cases the test cannot decide today. */
const UNDECIDED: Finding[] = [
  ...['postgres', 'redis', 'backend', 'frontend'].map((service) => ({
    file: 'docs/demo/stack/compose.yml',
    service,
    program: { postgres: 'pg_isready', redis: 'redis-cli', backend: 'wget', frontend: 'wget' }[service] as string,
    why: 'the image is a ${VARIABLE} chosen at run time, so its contents cannot be read',
  })),
];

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

// ---- healthcheck programs -----------------------------------------------------

export function shellPrograms(cmd: string): string[] {
  const out: string[] = [];
  for (const part of cmd.split(/\|\||&&|;|\||\n/)) {
    const words = part.trim().split(/\s+/).filter(Boolean);
    while (words.length && /^[A-Za-z_]\w*=/.test(words[0])) words.shift();
    if (!words.length) continue;
    const w = words[0].replace(/^["'(]+|["')]+$/g, '');
    if (!w || BUILTINS.has(w)) continue;
    out.push(w);
  }
  return out;
}

export function healthcheckPrograms(test: unknown): string[] {
  if (typeof test === 'string') return shellPrograms(test);
  if (!Array.isArray(test) || test.length === 0) return [];
  const [head, ...rest] = test.map(String);
  if (head === 'NONE') return [];
  if (head === 'CMD') return rest.length ? [rest[0]] : [];
  if (head === 'CMD-SHELL') return shellPrograms(rest.join(' '));
  return [];
}

// ---- Dockerfiles ----------------------------------------------------------------

interface Instr {
  op: string;
  args: string;
}
interface Stage {
  base: string;
  name: string;
  instrs: Instr[];
}

function parseDockerfile(text: string): Stage[] {
  const stages: Stage[] = [];
  let cur: Instr | null = null;
  const push = (i: Instr) => {
    if (i.op === 'FROM') {
      const m = /^(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?/i.exec(i.args.trim());
      stages.push({ base: m ? m[1] : '', name: m && m[2] ? m[2].toLowerCase() : '', instrs: [] });
    } else if (stages.length) stages[stages.length - 1].instrs.push(i);
  };
  for (const l of text.split('\n')) {
    const t = l.trim();
    if (t.startsWith('#') || (!cur && t === '')) continue;
    const cont = /\\\s*$/.test(l);
    const body = l.replace(/\\\s*$/, '').trim();
    if (cur) cur.args += ' ' + body;
    else {
      const m = /^(\w+)\s*(.*)$/.exec(body);
      if (!m) continue;
      cur = { op: m[1].toUpperCase(), args: m[2] };
    }
    if (!cont) {
      push(cur);
      cur = null;
    }
  }
  if (cur) push(cur);
  return stages;
}

const imageKey = (ref: string) => ref.replace(/@sha256:\w+$/, '').replace(/^(?:[\w.-]+\.[\w.-]+(?::\d+)?|localhost)\//, (m) => (m.startsWith('docker.io') ? '' : m));

function familyOf(ref: string): Family | undefined {
  const key = ref.replace(/@sha256:\w+$/, '');
  const noReg = key.replace(/^docker\.io\//, '');
  return IMAGE_FAMILIES.find((f) => f.match.test(noReg) || f.match.test(key));
}

type Verdict = { kind: 'present' } | { kind: 'missing'; why: string } | { kind: 'undecided'; why: string };

function installs(args: string, program: string): boolean {
  if (!/\b(?:apk\s+(?:--?\S+\s+)*add|apt-get\s+(?:-\S+\s+)*install|apt\s+(?:-\S+\s+)*install|yum\s+(?:-\S+\s+)*install|dnf\s+(?:-\S+\s+)*install|microdnf\s+(?:-\S+\s+)*install)\b/.test(args)) return false;
  const pk = new Set([program, ...(PACKAGE_FOR[program] ?? [])]);
  return args.split(/[\s&;|]+/).some((w) => pk.has(w));
}

function copiesIn(i: Instr, program: string): boolean {
  if (i.op !== 'COPY' && i.op !== 'ADD') return false;
  const words = i.args.split(/\s+/).filter((w) => !w.startsWith('--'));
  if (words.length < 2) return false;
  const dest = words[words.length - 1];
  const srcs = words.slice(0, -1);
  if (posix.basename(dest) === program) return true;
  if (!dest.endsWith('/') && !/^(?:\.\/?|\/?(?:usr\/(?:local\/)?)?s?bin\/?)$/.test(dest)) return false;
  return srcs.some((s) => posix.basename(s) === program);
}

function stageVerdict(stages: Stage[], idx: number, program: string, seen = new Set<number>()): Verdict {
  if (seen.has(idx)) return { kind: 'undecided', why: 'stage loop' };
  seen.add(idx);
  const st = stages[idx];
  for (const i of st.instrs) {
    if (i.op === 'RUN' && installs(i.args, program)) return { kind: 'present' };
    if (copiesIn(i, program)) return { kind: 'present' };
  }
  const base = st.base.toLowerCase();
  const prev = stages.findIndex((s, n) => n < idx && s.name !== '' && s.name === base);
  if (prev >= 0) return stageVerdict(stages, prev, program, seen);
  if (/\$/.test(base)) return { kind: 'undecided', why: `the base image ${st.base} is a variable` };
  if (base === 'scratch') return { kind: 'missing', why: 'the stage is built FROM scratch and does not install or copy it' };
  const fam = familyOf(st.base);
  if (!fam) return { kind: 'undecided', why: `the base image ${st.base.replace(/@sha256:\w+$/, '')} is not in the image table and the stage does not install or copy ${program}` };
  if (fam.programs.includes(program)) return { kind: 'present' };
  return { kind: 'missing', why: `the final stage is on ${fam.name} (${fam.note}), which does not carry it, and does not install or copy it` };
}

// ---- analysis ---------------------------------------------------------------------

export function analyse(
  composeFiles: { file: string; text: string }[],
  readFile: (path: string) => string | undefined,
): { gaps: Finding[]; undecided: Finding[]; checked: number } {
  const gaps: Finding[] = [];
  const undecided: Finding[] = [];
  let checked = 0;
  for (const { file, text } of composeFiles) {
    let doc: unknown;
    try {
      doc = load(text);
    } catch {
      continue;
    }
    if (!isObj(doc) || !isObj(doc.services)) continue;
    const dir = posix.dirname(file);
    for (const [service, raw] of Object.entries(doc.services)) {
      if (!isObj(raw) || !isObj(raw.healthcheck)) continue;
      const progs = healthcheckPrograms(raw.healthcheck.test);
      for (const program of progs) {
        checked++;
        const add = (list: Finding[], why: string) => list.push({ file, service, program, why });
        const build = typeof raw.build === 'string' ? { context: raw.build } : isObj(raw.build) ? raw.build : undefined;
        const image = typeof raw.image === 'string' ? raw.image : '';
        let dockerfilePath: string | undefined;
        let dockerfileText: string | undefined;
        if (build) {
          if (typeof build.dockerfile_inline === 'string') dockerfileText = build.dockerfile_inline;
          else {
            const ctx = typeof build.context === 'string' ? build.context : '.';
            if (/^[a-z]+:\/\//.test(ctx) || /\$/.test(ctx + String(build.dockerfile ?? ''))) {
              add(undecided, 'the build context or Dockerfile name is a URL or a variable');
              continue;
            }
            dockerfilePath = posix.normalize(posix.join(dir, ctx, typeof build.dockerfile === 'string' ? build.dockerfile : 'Dockerfile'));
          }
        } else if (image) {
          const pub = Object.keys(PUBLISHED_FROM_DOCKERFILE).find((k) => image === k || image.startsWith(k + ':'));
          if (pub) dockerfilePath = PUBLISHED_FROM_DOCKERFILE[pub];
          else if (/\$/.test(image)) {
            add(undecided, 'the image is a ${VARIABLE} chosen at run time, so its contents cannot be read');
            continue;
          } else {
            const fam = familyOf(image);
            if (!fam) add(undecided, `the image ${image} is not in the image table`);
            else if (!fam.programs.includes(program)) add(gaps, `the image ${image} (${fam.name}: ${fam.note}) does not carry it`);
            continue;
          }
        } else {
          add(undecided, 'the service names neither an image nor a build');
          continue;
        }
        if (dockerfileText === undefined) {
          dockerfileText = dockerfilePath ? readFile(dockerfilePath) : undefined;
          if (dockerfileText === undefined) {
            add(undecided, `the Dockerfile ${dockerfilePath} is not in the tree`);
            continue;
          }
        }
        const stages = parseDockerfile(dockerfileText);
        if (!stages.length) {
          add(undecided, 'the Dockerfile has no FROM');
          continue;
        }
        const v = stageVerdict(stages, stages.length - 1, program);
        if (v.kind === 'missing') add(gaps, v.why);
        else if (v.kind === 'undecided') add(undecided, v.why);
      }
    }
  }
  return { gaps, undecided, checked };
}

const keyOf = (f: Finding) => `${f.file} :: ${f.service} :: ${f.program}`;

// ---------------------------------------------------------------------------------

describe('compose healthcheck programs are in the images', () => {
  const tree = listTree(ROOT);
  const composeFiles = tree.filter((f) => COMPOSE_NAME.test(posix.basename(f)));
  const result = analyse(
    composeFiles.map((file) => ({ file, text: readFileSync(join(ROOT, file), 'utf8') })),
    (p) => (existsSync(join(ROOT, p)) && DOCKERFILE_NAME.test(posix.basename(p)) ? readFileSync(join(ROOT, p), 'utf8') : undefined),
  );

  it('finds the root compose files and healthchecks to check', () => {
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    expect(result.checked).toBeGreaterThan(0);
  });

  it('has no gap beyond the known ones, and every known gap still exists', () => {
    expect(result.gaps.map(keyOf).sort()).toEqual(KNOWN_GAPS.map(keyOf).sort());
  });

  it('has no undecided case beyond the pinned ones, and every pinned one still exists', () => {
    expect(result.undecided.map(keyOf).sort()).toEqual(UNDECIDED.map(keyOf).sort());
  });

  it('gives every listed case a reason', () => {
    for (const f of [...KNOWN_GAPS, ...UNDECIDED]) expect(f.why.length).toBeGreaterThan(10);
  });

  it('reads the healthcheck test forms', () => {
    expect(healthcheckPrograms(['CMD', 'redis-cli', 'ping'])).toEqual(['redis-cli']);
    expect(healthcheckPrograms(['CMD-SHELL', 'curl -f http://x || exit 1'])).toEqual(['curl']);
    expect(healthcheckPrograms('wget -q x && nc -z y; pg_isready')).toEqual(['wget', 'nc', 'pg_isready']);
    expect(healthcheckPrograms(['NONE'])).toEqual([]);
  });

  describe('self-check', () => {
    const compose = `
services:
  web:
    build: .
    healthcheck:
      test: ["CMD-SHELL", "curl -f http://localhost/ || exit 1"]
`;
    const run = (dockerfile: string) => analyse([{ file: 'compose.yml', text: compose }], (p) => (p === 'Dockerfile' ? dockerfile : undefined));

    it('flags a program the final stage does not carry', () => {
      const r = run('FROM alpine:3.21\nRUN apk add --no-cache ca-certificates\n');
      expect(r.gaps.map(keyOf)).toEqual(['compose.yml :: web :: curl']);
      expect(r.undecided).toEqual([]);
    });

    it('does not flag a program the final stage installs', () => {
      const r = run('FROM alpine:3.21\nRUN apk add --no-cache \\\n  curl ca-certificates\n');
      expect(r.gaps).toEqual([]);
      expect(r.undecided).toEqual([]);
    });

    it('does not take an install from an earlier stage that is not the final one', () => {
      const r = run('FROM alpine:3.21 AS b\nRUN apk add curl\nFROM alpine:3.21\n');
      expect(r.gaps.map(keyOf)).toEqual(['compose.yml :: web :: curl']);
    });

    it('lists an unknown base image as undecided, not as passing', () => {
      const r = run('FROM example.org/mystery:1\n');
      expect(r.gaps).toEqual([]);
      expect(r.undecided.map(keyOf)).toEqual(['compose.yml :: web :: curl']);
    });
  });
});
