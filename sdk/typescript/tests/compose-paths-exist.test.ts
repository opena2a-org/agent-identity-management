import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Every path a compose file names on the host side exists in the tree.
 *
 * The repository's check never runs docker compose, so a build context, a
 * Dockerfile, an env file or a mounted configuration file that was moved or
 * renamed breaks only when a person follows the self-hosted path. Docker makes
 * an empty folder in place of a missing bind-mounted file, so the service
 * starts and then fails in a way that is hard to read. This test reads the
 * compose files as YAML text only; it starts no container and runs no docker
 * command.
 *
 * COMPOSE FILES. docker-compose.yml and docker-compose.quickstart.yml at the
 * root, and every docker-compose*.yml / compose*.yml (and .yaml) under
 * infrastructure/, examples/, apps/ and tests/, never under node_modules or
 * another dependency or build folder (SKIP_DIRS).
 *
 * PATHS, per service, resolved from the compose file's own folder:
 *   - build: the context folder (short and long form), and the dockerfile
 *     resolved from the context (Dockerfile when none is named). A context
 *     that is a URL is not a tree path and is left out; a dockerfile_inline
 *     names no file.
 *   - env_file: each file named (string, list, long form with path). An entry
 *     marked required: false is not a gap.
 *   - volumes: the host side of each bind mount, short form whose host side is
 *     . or .. or begins with ./ or ../, and long form of type bind whose
 *     source is not absolute. Named volumes and absolute host paths such as
 *     /var/run/docker.sock are not tree paths and are left out.
 * and the top-level configs and secrets that name a file.
 *
 * A path written with ${VAR:-default} or ${VAR-default} is checked with its
 * default; $$ is an escaped dollar. A path that cannot be resolved without a
 * value is not checkable: NOT_CHECKABLE lists each one with why.
 *
 * KNOWN_GAPS lists a path that does not exist today, with why. The test fails
 * on a missing path that is not listed, and on a listed entry that now exists
 * (or is no longer named), so the list cannot go stale. NOT_CHECKABLE is held
 * the same way.
 */

const ROOT = join(__dirname, '..', '..', '..');

const ROOT_COMPOSE = ['docker-compose.yml', 'docker-compose.quickstart.yml'];
const SCAN_DIRS = ['infrastructure', 'examples', 'apps', 'tests'];
const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;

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

type Kind = 'build context' | 'dockerfile' | 'env_file' | 'bind mount' | 'config file' | 'secret file';

interface Entry {
  compose: string; // repository-relative compose file
  kind: Kind;
  written: string; // the path as the compose file writes it
  why: string;
}

/**
 * Paths the compose files name that the tree does not have today. None: every
 * build context, Dockerfile and mounted file the root, quickstart and otel-demo
 * compose files name is tracked. Add an entry only with the reason the path is
 * absent (for example the script that writes it), and remove it when mended.
 */
const KNOWN_GAPS: Entry[] = [];

/**
 * Paths that cannot be resolved without a value a user sets. None today: no
 * compose file writes a host path with a variable that has no default.
 */
const NOT_CHECKABLE: Entry[] = [];

// ---------------------------------------------------------------------------

interface Ref {
  compose: string;
  service: string; // service name, or `configs.<name>` / `secrets.<name>`
  kind: Kind;
  written: string;
  path: string | null; // repository-relative, normalised; null when not checkable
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

function findComposeFiles(root: string): string[] {
  const found = ROOT_COMPOSE.filter((f) => existsSync(join(root, f)));
  for (const d of SCAN_DIRS) {
    const top = join(root, d);
    if (!existsSync(top)) continue;
    const all: string[] = [];
    walk(top, all);
    for (const f of all) {
      const rel = f.slice(root.length + 1).split('\\').join('/');
      if (COMPOSE_NAME.test(posix.basename(rel))) found.push(rel);
    }
  }
  return found.sort();
}

/**
 * The value of a compose string after interpolation, reading ${VAR:-x} and
 * ${VAR-x} as their default and $$ as $. Null when a variable has no default.
 */
function interpolate(text: string): string | null {
  let out = '';
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c !== '$') {
      out += c;
      i++;
      continue;
    }
    const next = text[i + 1];
    if (next === '$') {
      out += '$';
      i += 2;
      continue;
    }
    if (next === '{') {
      let depth = 1;
      let j = i + 2;
      while (j < text.length && depth > 0) {
        if (text[j] === '$' && text[j + 1] === '{') {
          depth++;
          j += 2;
          continue;
        }
        if (text[j] === '}') depth--;
        j++;
      }
      if (depth > 0) return null;
      const body = text.slice(i + 2, j - 1);
      const m = /^[A-Za-z_][A-Za-z0-9_]*(:?-)([\s\S]*)$/.exec(body);
      if (!m) return null; // no default: ${VAR}, ${VAR:?msg}, ${VAR:+x}
      const inner = interpolate(m[2]);
      if (inner === null) return null;
      out += inner;
      i = j;
      continue;
    }
    if (/[A-Za-z_]/.test(next ?? '')) return null; // bare $VAR
    out += c;
    i++;
  }
  return out;
}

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

function norm(base: string, p: string): string {
  const n = posix.normalize(base ? posix.join(base, p) : p);
  if (n === '' || n === './') return '.';
  return n.length > 1 && n.endsWith('/') ? n.slice(0, -1) : n;
}

const isRelativeHost = (p: string) => p === '.' || p === '..' || /^\.\.?\//.test(p);
const isUrlContext = (p: string) => /^[a-z][a-z0-9+.-]*:\/\//i.test(p) || /^git@/.test(p) || /^github\.com\//.test(p);

type Obj = Record<string, unknown>;
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);

function readCompose(file: string, text: string): Ref[] {
  const refs: Ref[] = [];
  const dir = posix.dirname(file) === '.' ? '' : posix.dirname(file);
  const doc = load(text);
  if (!isObj(doc)) return refs;

  const push = (service: string, kind: Kind, written: string, base: string | null) => {
    const value = interpolate(written);
    const path = value === null || base === null ? null : norm(base, value);
    refs.push({ compose: file, service, kind, written, path });
    return { value, path };
  };

  const services = isObj(doc.services) ? doc.services : {};
  for (const [name, svc] of Object.entries(services)) {
    if (!isObj(svc)) continue;

    const b = svc.build;
    if (typeof b === 'string' || isObj(b)) {
      const contextWritten = typeof b === 'string' ? b : typeof b.context === 'string' ? b.context : '.';
      const contextValue = interpolate(contextWritten);
      if (contextValue === null || !isUrlContext(contextValue)) {
        const { path: ctx } = push(name, 'build context', contextWritten, dir);
        const inline = isObj(b) && b.dockerfile_inline !== undefined;
        if (!inline) {
          const df = isObj(b) && typeof b.dockerfile === 'string' ? b.dockerfile : 'Dockerfile';
          const dfValue = interpolate(df);
          // An absolute dockerfile is read as it stands; a relative one from the context.
          if (dfValue !== null && dfValue.startsWith('/')) {
            refs.push({ compose: file, service: name, kind: 'dockerfile', written: df, path: null });
          } else {
            push(name, 'dockerfile', df, ctx);
          }
        }
      }
    }

    const envRaw = svc.env_file;
    const envList: unknown[] = typeof envRaw === 'string' ? [envRaw] : Array.isArray(envRaw) ? envRaw : [];
    for (const e of envList) {
      if (typeof e === 'string') push(name, 'env_file', e, dir);
      else if (isObj(e) && typeof e.path === 'string') {
        const req = e.required;
        if (req === false || req === 'false') continue;
        push(name, 'env_file', e.path, dir);
      }
    }

    if (Array.isArray(svc.volumes)) {
      for (const v of svc.volumes) {
        if (typeof v === 'string') {
          const at = hostSeparator(v);
          if (at < 0) continue; // anonymous volume: container path only
          const host = v.slice(0, at);
          const value = interpolate(host);
          if (value === null) {
            refs.push({ compose: file, service: name, kind: 'bind mount', written: host, path: null });
          } else if (isRelativeHost(value)) {
            push(name, 'bind mount', host, dir);
          }
          // Otherwise a named volume or an absolute or home path: not a tree path.
        } else if (isObj(v) && v.type === 'bind' && typeof v.source === 'string') {
          const value = interpolate(v.source);
          if (value === null) {
            refs.push({ compose: file, service: name, kind: 'bind mount', written: v.source, path: null });
          } else if (!value.startsWith('/') && !value.startsWith('~')) {
            push(name, 'bind mount', v.source, dir);
          }
        }
      }
    }
  }

  for (const [section, kind] of [
    ['configs', 'config file'],
    ['secrets', 'secret file'],
  ] as const) {
    const top = doc[section];
    if (!isObj(top)) continue;
    for (const [name, def] of Object.entries(top)) {
      if (!isObj(def) || typeof def.file !== 'string') continue;
      const value = interpolate(def.file);
      if (value !== null && value.startsWith('/')) continue; // absolute: not a tree path
      push(`${section}.${name}`, kind, def.file, dir);
    }
  }

  return refs;
}

const key = (e: { compose: string; kind: Kind; written: string }) => `${e.compose} | ${e.kind} | ${e.written}`;

describe('build contexts, Dockerfiles, env files and bind mounts the compose files name exist in the tree, gaps listed', () => {
  const composeFiles = findComposeFiles(ROOT);
  const refs: Ref[] = [];
  for (const cf of composeFiles) refs.push(...readCompose(cf, readFileSync(join(ROOT, cf), 'utf8')));

  it('finds the compose files and reads paths from them', () => {
    expect(composeFiles.length).toBeGreaterThanOrEqual(2);
    for (const f of ROOT_COMPOSE) expect(composeFiles).toContain(f);
    expect(composeFiles.some((f) => f.includes('node_modules'))).toBe(false);
    const checked = refs.filter((r) => r.path !== null);
    expect(checked.filter((r) => r.kind === 'build context').length).toBeGreaterThanOrEqual(1);
    expect(checked.filter((r) => r.kind === 'bind mount' || r.kind === 'env_file').length).toBeGreaterThanOrEqual(1);
  });

  it('every path a compose file names exists, apart from the listed gaps, and each listed gap is still a gap', () => {
    const missing = new Map<string, Ref>();
    for (const r of refs) if (r.path !== null && !existsSync(join(ROOT, r.path))) missing.set(key(r), r);
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = [...missing.values()]
      .filter((r) => !listed.has(key(r)))
      .map((r) => `${r.compose} ${r.service} ${r.kind}: ${r.written} (${r.path})`)
      .sort();
    const stale = KNOWN_GAPS.filter((g) => !missing.has(key(g))).map(key).sort();
    expect(unlisted, 'paths a compose file names that the tree does not have').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that exist now or are no longer named; remove them').toEqual([]);
    for (const g of [...KNOWN_GAPS, ...NOT_CHECKABLE]) expect(g.why.trim().length).toBeGreaterThan(10);
  });

  it('every path that needs a value to resolve is listed as not checkable, and each listed one still is', () => {
    const found = new Set(refs.filter((r) => r.path === null).map(key));
    const listed = new Set(NOT_CHECKABLE.map(key));
    expect([...found].filter((k) => !listed.has(k)).sort(), 'paths that cannot be resolved without a value').toEqual([]);
    expect([...listed].filter((k) => !found.has(k)).sort(), 'NOT_CHECKABLE entries that are now resolvable or gone').toEqual([]);
  });

  it('reads every form of build, env_file, volume, config and secret in a sample', () => {
    const sample = [
      'services:',
      '  short:',
      '    build: ./ctx',
      '    env_file: .env',
      '    volumes:',
      '      - ./conf/app.yml:/etc/app.yml:ro',
      '      - ../shared:/shared',
      '      - .:/src',
      '      - named:/data',
      '      - /var/run/docker.sock:/var/run/docker.sock',
      '      - /anonymous',
      '      - ${CONF_DIR:-./conf}:/conf',
      '      - ${NO_DEFAULT}:/x',
      '  long:',
      '    build:',
      '      context: ${CTX:-.}',
      '      dockerfile: docker/Dockerfile.app',
      '    env_file:',
      '      - a.env',
      '      - path: ./b.env',
      '      - path: ./optional.env',
      '        required: false',
      '    volumes:',
      '      - type: bind',
      '        source: ./long',
      '        target: /long',
      '      - type: bind',
      '        source: /abs',
      '        target: /abs',
      '      - type: volume',
      '        source: data',
      '        target: /data',
      '  inline:',
      '    build:',
      '      context: sub',
      '      dockerfile_inline: FROM scratch',
      '  remote:',
      '    build: https://github.com/example/repo.git',
      'configs:',
      '  c:',
      '    file: ./configs/c.yml',
      '  e:',
      '    external: true',
      'secrets:',
      '  s:',
      '    file: ./secrets/s.txt',
      '  v:',
      '    environment: TOKEN',
      '',
    ].join('\n');
    const got = readCompose('deploy/x/docker-compose.yml', sample).map((r) => `${r.service} ${r.kind} ${r.path ?? `not checkable: ${r.written}`}`);
    expect(got).toEqual([
      'short build context deploy/x/ctx',
      'short dockerfile deploy/x/ctx/Dockerfile',
      'short env_file deploy/x/.env',
      'short bind mount deploy/x/conf/app.yml',
      'short bind mount deploy/shared',
      'short bind mount deploy/x',
      'short bind mount deploy/x/conf',
      'short bind mount not checkable: ${NO_DEFAULT}',
      'long build context deploy/x',
      'long dockerfile deploy/x/docker/Dockerfile.app',
      'long env_file deploy/x/a.env',
      'long env_file deploy/x/b.env',
      'long bind mount deploy/x/long',
      'inline build context deploy/x/sub',
      'configs.c config file deploy/x/configs/c.yml',
      'secrets.s secret file deploy/x/secrets/s.txt',
    ]);
    const root = readCompose('docker-compose.yml', 'services:\n  a:\n    build: .\n    volumes: ["./m:/m"]\n');
    expect(root.map((r) => r.path)).toEqual(['.', 'Dockerfile', 'm']);
  });

  it('interpolation reads defaults, escapes and unset variables', () => {
    expect(interpolate('./plain')).toBe('./plain');
    expect(interpolate('${A:-./x}/y')).toBe('./x/y');
    expect(interpolate('${A-./x}')).toBe('./x');
    expect(interpolate('${A:-${B:-./nested}}')).toBe('./nested');
    expect(interpolate('$$HOME/x')).toBe('$HOME/x');
    expect(interpolate('${A}')).toBeNull();
    expect(interpolate('$A/x')).toBeNull();
    expect(interpolate('${A:?set it}')).toBeNull();
    expect(interpolate('${A:-${B}}')).toBeNull();
  });
});
