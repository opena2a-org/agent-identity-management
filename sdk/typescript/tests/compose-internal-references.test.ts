import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Services, volumes, networks and build stages the compose files refer to are
 * defined (gaps listed).
 *
 * The repository's check never runs docker, so a service, volume, network or
 * build stage that was renamed on one side and not the other is first met by a
 * user whose `docker compose up` (or image build) stops with an error. This
 * test reads the compose files as YAML and the Dockerfiles as text only; it
 * starts no container and runs no docker command.
 *
 * COMPOSE FILES. Every docker-compose*.yml / compose*.yml (and .yaml) in the
 * tree, found by walking it, never under node_modules or another dependency or
 * build folder (SKIP_DIRS). The root docker-compose.yml and
 * docker-compose.quickstart.yml must be among them.
 *
 * REFERENCES, per service of a compose file:
 *   - service: each name under depends_on (list and map form), links
 *     ("name" or "name:alias"), volumes_from ("name" or "name:ro"; a
 *     "container:<id>" entry is not a service) and network_mode
 *     "service:<name>" is a service the same file defines.
 *   - volume: each named volume the service mounts, short form "name:/path"
 *     and long form with type: volume and a source, is declared under the
 *     file's top-level volumes. A source that starts with ., / or ~ or a
 *     variable is a bind mount and is left to compose-paths-exist.test.ts; a
 *     mount with no source is anonymous.
 *   - network: each network the service joins (list and map form) is declared
 *     under the file's top-level networks; `default` needs no declaration.
 *   - build target: build.target names a stage (`FROM ... AS <name>`) of the
 *     Dockerfile the service builds (dockerfile resolved from the context,
 *     Dockerfile when none is named; dockerfile_inline read as it stands). A
 *     target whose Dockerfile is absent or a URL context is a gap too.
 *
 * DOCKERFILES. Every file named Dockerfile, Dockerfile.*, *.Dockerfile or
 * Containerfile in the same walk. Each `COPY --from=<name>` whose name is not
 * a number (a stage index) and not an image reference (it holds /, : or @)
 * names a stage defined by an earlier FROM ... AS of the same Dockerfile.
 * A name written with a variable cannot be read and is left out.
 *
 * KNOWN_GAPS lists each reference that is not defined today, with the file,
 * the service (or the Dockerfile's stage) and the missing name. The test fails
 * on a gap that is not listed and on a listed gap that no longer exists, so the
 * list stays true. The test also fails when it finds no compose file or no
 * reference to check.
 */

const ROOT = join(__dirname, '..', '..', '..');

const ROOT_COMPOSE = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;
const DOCKERFILE_NAME = /^(?:Dockerfile(?:\.[\w.-]+)?|[\w.-]+\.Dockerfile|Containerfile)$/;

const SKIP_DIRS = new Set([
  '.git',
  'node_modules',
  '.next',
  'out',
  'build',
  'dist',
  'coverage',
  '.turbo',
  '.venv',
  'venv',
  '.tox',
  '__pycache__',
  '.pytest_cache',
  '.mypy_cache',
  'vendor',
  'target',
  'playwright-report',
  'test-results',
]);

type Kind = 'service' | 'volume' | 'network' | 'build target' | 'copy --from';

interface Gap {
  file: string; // repository-relative compose file or Dockerfile
  service: string; // compose service, or `stage <name>` of a Dockerfile
  kind: Kind;
  name: string; // the name that is not defined
}

/**
 * References that are not defined today. None: every service, named volume and
 * network the root, quickstart, otel-demo and docs/demo/stack compose files
 * refer to is defined in the same file, no compose file names a build.target,
 * and every COPY --from of the Dockerfiles names an earlier stage. Add an
 * entry only for a gap left to another task, and remove it when mended.
 */
const KNOWN_GAPS: Gap[] = [];

// ---------------------------------------------------------------------------

interface Ref extends Gap {
  via: string; // where it was read: depends_on, links, volumes, ...
  defined: boolean;
}

function walk(dir: string, out: string[]): void {
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const full = join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue; // dangling link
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

/** Index of the first ':' outside ${...}, or -1. */
function hostSeparator(spec: string): number {
  let depth = 0;
  for (let i = 0; i < spec.length; i++) {
    if (spec[i] === '$' && spec[i + 1] === '{') {
      depth++;
      i++;
      continue;
    }
    if (spec[i] === '}' && depth > 0) {
      depth--;
      continue;
    }
    if (spec[i] === ':' && depth === 0) return i;
  }
  return -1;
}

/** A mount source that is a bind mount (path or variable), not a named volume. */
const isBindSource = (s: string) => /^[./~$]/.test(s) || /^[A-Za-z]:[\\/]/.test(s);

// ---- Dockerfiles -------------------------------------------------------------

interface Instr {
  op: string;
  args: string;
  line: number;
}

function instructions(text: string): Instr[] {
  const raw = text.split('\n');
  const out: Instr[] = [];
  let cur: Instr | null = null;
  raw.forEach((l, idx) => {
    const t = l.trim();
    if (!cur && (t === '' || t.startsWith('#'))) return;
    if (cur && t.startsWith('#')) return;
    const cont = /\\\s*$/.test(l);
    const body = l.replace(/\\\s*$/, '').trim();
    if (cur) cur.args += ' ' + body;
    else {
      const m = /^(\w+)\s*(.*)$/.exec(body);
      if (!m) return;
      cur = { op: m[1].toUpperCase(), args: m[2], line: idx + 1 };
    }
    if (!cont) {
      out.push(cur);
      cur = null;
    }
  });
  if (cur) out.push(cur);
  return out;
}

interface CopyFrom {
  stage: string; // the stage the COPY is in: its name, or its index
  from: string; // as written, lower-cased
  earlier: string[]; // stage names defined before this COPY's stage, and by it
}

function readDockerfile(text: string): { stages: string[]; copies: CopyFrom[] } {
  const stages: string[] = []; // name of each stage, or '' when unnamed
  const copies: CopyFrom[] = [];
  for (const i of instructions(text)) {
    if (i.op === 'FROM') {
      const m = /^(?:--\S+\s+)*\S+(?:\s+AS\s+(\S+))?/i.exec(i.args);
      stages.push(m && m[1] ? m[1].toLowerCase() : '');
      continue;
    }
    if (i.op !== 'COPY' || stages.length === 0) continue;
    let rest = i.args.trim();
    for (;;) {
      const f = /^--(\w[\w-]*)(?:=(\S+))?\s*/.exec(rest);
      if (!f) break;
      if (f[1] === 'from' && f[2] !== undefined) {
        const here = stages.length - 1;
        copies.push({
          stage: stages[here] || String(here),
          from: f[2].replace(/^["']|["']$/g, '').toLowerCase(),
          // A COPY --from names a stage before its own; its own stage is not a source.
          earlier: stages.slice(0, here).filter(Boolean),
        });
      }
      rest = rest.slice(f[0].length);
    }
  }
  return { stages: stages.filter(Boolean), copies };
}

/** A --from value that the check leaves out: a stage index, an image or a variable. */
function copyFromKind(from: string): 'index' | 'image' | 'variable' | 'stage' {
  if (/^\d+$/.test(from)) return 'index';
  if (from.includes('$')) return 'variable';
  if (/[/:@]/.test(from)) return 'image';
  return 'stage';
}

function dockerfileRefs(file: string, text: string): Ref[] {
  const refs: Ref[] = [];
  for (const c of readDockerfile(text).copies) {
    if (copyFromKind(c.from) !== 'stage') continue;
    refs.push({
      file,
      service: `stage ${c.stage}`,
      kind: 'copy --from',
      name: c.from,
      via: 'COPY --from',
      defined: c.earlier.includes(c.from),
    });
  }
  return refs;
}

// ---- compose -----------------------------------------------------------------

const isUrlContext = (p: string) => /^[a-z][a-z0-9+.-]*:\/\//i.test(p) || /^git@/.test(p) || /^github\.com\//.test(p);

function norm(base: string, p: string): string {
  const n = posix.normalize(base ? posix.join(base, p) : p);
  if (n === '' || n === './') return '.';
  return n.length > 1 && n.endsWith('/') ? n.slice(0, -1) : n;
}

/**
 * The references of one compose file. `readFile` returns a repository-relative
 * file's text, or null when it does not exist.
 */
function composeRefs(file: string, text: string, readFile: (rel: string) => string | null): Ref[] {
  const refs: Ref[] = [];
  const doc = load(text);
  if (!isObj(doc)) return refs;
  const dir = posix.dirname(file) === '.' ? '' : posix.dirname(file);

  const services = isObj(doc.services) ? doc.services : {};
  const serviceNames = new Set(Object.keys(services));
  const volumeNames = new Set(isObj(doc.volumes) ? Object.keys(doc.volumes) : []);
  const networkNames = new Set(isObj(doc.networks) ? Object.keys(doc.networks) : []);

  for (const [svcName, svc] of Object.entries(services)) {
    if (!isObj(svc)) continue;
    const add = (kind: Kind, name: string, via: string, defined: boolean) =>
      refs.push({ file, service: svcName, kind, name, via, defined });
    const service = (name: string, via: string) => add('service', name, via, serviceNames.has(name));

    // depends_on: list or map
    const dep = svc.depends_on;
    if (Array.isArray(dep)) for (const d of dep) if (typeof d === 'string') service(d, 'depends_on');
    if (isObj(dep)) for (const d of Object.keys(dep)) service(d, 'depends_on');

    // links: "name" or "name:alias"
    if (Array.isArray(svc.links)) {
      for (const l of svc.links) if (typeof l === 'string') service(l.split(':')[0], 'links');
    }

    // volumes_from: "name", "name:ro", "service:name:ro", "container:id" (not a service)
    if (Array.isArray(svc.volumes_from)) {
      for (const v of svc.volumes_from) {
        if (typeof v !== 'string') continue;
        const parts = v.split(':');
        if (parts[0] === 'container') continue;
        service(parts[0] === 'service' ? parts[1] ?? '' : parts[0], 'volumes_from');
      }
    }

    // network_mode: "service:<name>"
    if (typeof svc.network_mode === 'string') {
      const m = /^service:(.+)$/.exec(svc.network_mode);
      if (m) service(m[1], 'network_mode');
    }

    // named volumes
    if (Array.isArray(svc.volumes)) {
      for (const v of svc.volumes) {
        let source: string | null = null;
        if (typeof v === 'string') {
          const at = hostSeparator(v);
          if (at > 0) source = v.slice(0, at);
        } else if (isObj(v) && v.type === 'volume' && typeof v.source === 'string' && v.source !== '') {
          source = v.source;
        }
        if (source === null || isBindSource(source)) continue;
        add('volume', source, 'volumes', volumeNames.has(source));
      }
    }

    // networks: list or map
    const nets = svc.networks;
    const netList = Array.isArray(nets) ? nets.filter((n): n is string => typeof n === 'string') : isObj(nets) ? Object.keys(nets) : [];
    for (const n of netList) {
      if (n === 'default') continue;
      add('network', n, 'networks', networkNames.has(n));
    }

    // build.target
    const b = svc.build;
    if (isObj(b) && typeof b.target === 'string') {
      const target = b.target;
      let dockerText: string | null = null;
      if (typeof b.dockerfile_inline === 'string') dockerText = b.dockerfile_inline;
      else {
        const ctx = typeof b.context === 'string' ? b.context : '.';
        if (!isUrlContext(ctx)) {
          const df = typeof b.dockerfile === 'string' ? b.dockerfile : 'Dockerfile';
          dockerText = df.startsWith('/') ? null : readFile(norm(norm(dir, ctx), df));
        }
      }
      const stages = dockerText === null ? [] : readDockerfile(dockerText).stages;
      add('build target', target, 'build.target', stages.includes(target.toLowerCase()));
    }
  }
  return refs;
}

const key = (g: Gap) => `${g.file} | ${g.service} | ${g.kind} | ${g.name}`;

const readTreeFile = (rel: string): string | null => {
  const full = join(ROOT, rel);
  return existsSync(full) && statSync(full).isFile() ? readFileSync(full, 'utf8') : null;
};

describe('services, volumes, networks and build stages the compose files refer to are defined, gaps listed', () => {
  const tree = listTree(ROOT);
  const composeFiles = tree.filter((f) => COMPOSE_NAME.test(posix.basename(f)));
  const dockerfiles = tree.filter((f) => DOCKERFILE_NAME.test(posix.basename(f)));
  const refs: Ref[] = [];
  for (const cf of composeFiles) refs.push(...composeRefs(cf, readFileSync(join(ROOT, cf), 'utf8'), readTreeFile));
  for (const df of dockerfiles) refs.push(...dockerfileRefs(df, readFileSync(join(ROOT, df), 'utf8')));

  it('finds the compose files and Dockerfiles and reads references from them', () => {
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    expect(composeFiles.some((f) => f.split('/').includes('node_modules'))).toBe(false);
    expect(dockerfiles.length).toBeGreaterThanOrEqual(1);
    expect(refs.length).toBeGreaterThan(0);
    const count = (kind: Kind) => refs.filter((r) => r.kind === kind).length;
    expect(count('service'), 'service references (depends_on, links, volumes_from, network_mode)').toBeGreaterThan(0);
    expect(count('volume'), 'named volume references').toBeGreaterThan(0);
    expect(count('network'), 'network references').toBeGreaterThan(0);
    expect(count('copy --from'), 'COPY --from stage references').toBeGreaterThan(0);
  });

  it('every referenced service, volume, network and stage is defined, apart from the listed gaps, and each listed gap is still a gap', () => {
    const missing = new Map<string, Ref>();
    for (const r of refs) if (!r.defined) missing.set(key(r), r);
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = [...missing.values()]
      .filter((r) => !listed.has(key(r)))
      .map((r) => `${key(r)} (from ${r.via})`)
      .sort();
    const stale = KNOWN_GAPS.filter((g) => !missing.has(key(g))).map(key).sort();
    expect(unlisted, 'references to a service, volume, network or stage that is not defined').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that are defined now or no longer referred to; remove them').toEqual([]);
  });

  it('reads every form of service, volume, network and build target reference in a sample', () => {
    const files: Record<string, string> = {
      'deploy/x/ctx/Dockerfile': 'FROM node:22 AS base\nFROM base AS Runner\n',
      'deploy/x/Dockerfile.alt': 'FROM alpine\n',
    };
    const sample = [
      'services:',
      '  db:',
      '    image: postgres',
      '    volumes:',
      '      - data:/var/lib/data',
      '      - ./conf:/conf',
      '      - ../up:/up',
      '      - /abs:/abs',
      '      - ~/home:/home',
      '      - ${DIR}:/dir',
      '      - /anonymous',
      '      - lost:/lost:ro',
      '      - type: volume',
      '        source: longvol',
      '        target: /long',
      '      - type: volume',
      '        target: /anon',
      '      - type: bind',
      '        source: ./b',
      '        target: /b',
      '    networks: [net, default, nonet]',
      '  app:',
      '    build:',
      '      context: ./ctx',
      '      target: runner',
      '    depends_on: [db, ghost]',
      '    links: ["db:database", "gone"]',
      '    volumes_from: ["db:ro", "container:abc", "service:vanished"]',
      '    networks:',
      '      net:',
      '        aliases: [a]',
      '      other:',
      '  side:',
      '    build:',
      '      context: .',
      '      dockerfile: Dockerfile.alt',
      '      target: nostage',
      '    network_mode: "service:app"',
      '    depends_on:',
      '      app:',
      '        condition: service_healthy',
      '      nobody:',
      '        condition: service_started',
      '  inline:',
      '    build:',
      '      dockerfile_inline: "FROM scratch AS tiny"',
      '      target: tiny',
      '  nofile:',
      '    build:',
      '      context: ./absent',
      '      target: any',
      '  host:',
      '    network_mode: host',
      'volumes:',
      '  data:',
      '  longvol:',
      'networks:',
      '  net:',
      '',
    ].join('\n');
    const got = composeRefs('deploy/x/docker-compose.yml', sample, (rel) => files[rel] ?? null).map(
      (r) => `${r.service} ${r.kind} ${r.name} ${r.defined ? 'ok' : 'MISSING'}`,
    );
    expect(got).toEqual([
      'db volume data ok',
      'db volume lost MISSING',
      'db volume longvol ok',
      'db network net ok',
      'db network nonet MISSING',
      'app service db ok',
      'app service ghost MISSING',
      'app service db ok',
      'app service gone MISSING',
      'app service db ok',
      'app service vanished MISSING',
      'app network net ok',
      'app network other MISSING',
      'app build target runner ok',
      'side service app ok',
      'side service nobody MISSING',
      'side service app ok',
      'side build target nostage MISSING',
      'inline build target tiny ok',
      'nofile build target any MISSING',
    ]);
  });

  it('reads COPY --from in a sample Dockerfile', () => {
    const text = [
      '# comment',
      'ARG IMG=alpine',
      'FROM node:22 AS deps',
      'COPY --from=later /x /x',
      'FROM deps AS Builder',
      'COPY --from=deps /a /a',
      'COPY --chown=1:1 \\',
      '  --from=deps /b /b',
      'COPY --from=builder /self /self',
      'FROM alpine',
      'COPY --from=builder /c /c',
      'COPY --from=0 /d /d',
      'COPY --from=nginx:latest /e /e',
      'COPY --from=ghcr.io/org/img /f /f',
      'COPY --from=${IMG} /g /g',
      'COPY --from=renamed /h /h',
      'ADD --from=whatever /i /i',
      '',
    ].join('\n');
    const got = dockerfileRefs('Dockerfile', text).map((r) => `${r.service} ${r.name} ${r.defined ? 'ok' : 'MISSING'}`);
    expect(got).toEqual([
      'stage deps later MISSING',
      'stage builder deps ok',
      'stage builder deps ok',
      'stage builder builder MISSING',
      'stage 2 builder ok',
      'stage 2 renamed MISSING',
    ]);
    expect(readDockerfile(text).stages).toEqual(['deps', 'builder']);
    expect(['0', 'nginx:latest', 'ghcr.io/org/img', '${img}', 'builder'].map(copyFromKind)).toEqual([
      'index',
      'image',
      'image',
      'variable',
      'stage',
    ]);
  });
});
