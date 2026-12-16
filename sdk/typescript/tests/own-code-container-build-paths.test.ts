import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join, posix } from 'path';
import { load } from 'js-yaml';

/**
 * Every path the compose files and Dockerfiles build, copy and mount from is
 * in the tree.
 *
 * Read: docker-compose.yml and docker-compose.quickstart.yml at the root, any
 * compose file under infrastructure/, and the Dockerfiles those files build
 * from. Per service: build context, build dockerfile, each env_file entry, and
 * the host side of each bind mount written as ./ or ../ relative. Per
 * Dockerfile with a context named by a compose file: each COPY / ADD source
 * that is not --from=... and not a URL, resolved against that context; a
 * source with * matches when at least one file matches. .dockerignore is not
 * judged. Nothing is started; files are only read.
 *
 * KNOWN_GAPS lists a missing path with file, line and why. A missing path not
 * listed fails, and so does a listed path that now exists.
 */

const ROOT = join(__dirname, '..', '..', '..');

interface Gap {
  file: string;
  line: number;
  path: string;
  why: string;
}

const KNOWN_GAPS: Gap[] = [];

interface Ref {
  file: string; // repo-relative file naming the path
  line: number;
  path: string; // repo-relative, normalised
  glob: boolean;
}

function walk(dir: string, out: string[], skip: Set<string>): void {
  for (const name of readdirSync(dir)) {
    if (skip.has(name)) continue;
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) walk(full, out, skip);
    else out.push(full);
  }
}

function findComposeFiles(root: string): string[] {
  const found = ['docker-compose.yml', 'docker-compose.quickstart.yml'].filter((f) =>
    existsSync(join(root, f)),
  );
  const infra = join(root, 'infrastructure');
  if (existsSync(infra)) {
    const all: string[] = [];
    walk(infra, all, new Set(['node_modules', '.git']));
    for (const f of all) {
      const rel = f.slice(root.length + 1).split('\\').join('/');
      if (/(^|\/)(docker-)?compose[^/]*\.ya?ml$/.test(rel)) found.push(rel);
    }
  }
  return found;
}

function lineOf(text: string, needle: string): number {
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    if (!/^\s*#/.test(lines[i]) && lines[i].includes(needle)) return i + 1;
  }
  return 1;
}

function norm(base: string, p: string): string {
  const n = posix.normalize(posix.join(base, p));
  return n.length > 1 && n.endsWith('/') ? n.slice(0, -1) : n;
}

interface ComposeRead {
  refs: Ref[];
  builds: { context: string; dockerfile: string }[]; // repo-relative
}

function readCompose(file: string, text: string): ComposeRead {
  const refs: Ref[] = [];
  const builds: ComposeRead['builds'] = [];
  const dir = posix.dirname(file) === '.' ? '' : posix.dirname(file);
  const doc = load(text) as { services?: Record<string, any> } | null;
  const add = (p: string) =>
    refs.push({ file, line: lineOf(text, p), path: norm(dir, p), glob: false });
  for (const svc of Object.values(doc?.services ?? {})) {
    if (!svc || typeof svc !== 'object') continue;
    const b = svc.build;
    if (b !== undefined && b !== null) {
      const context = typeof b === 'string' ? b : (b.context ?? '.');
      add(context);
      const ctxPath = norm(dir, context);
      const df = typeof b === 'object' && b.dockerfile ? String(b.dockerfile) : 'Dockerfile';
      const dfPath = norm(ctxPath, df);
      refs.push({ file, line: lineOf(text, df), path: dfPath, glob: false });
      builds.push({ context: ctxPath, dockerfile: dfPath });
    }
    let envFiles = svc.env_file;
    if (typeof envFiles === 'string') envFiles = [envFiles];
    if (Array.isArray(envFiles)) {
      for (const e of envFiles) {
        const p = typeof e === 'string' ? e : e?.path;
        if (typeof p === 'string') add(p);
      }
    }
    if (Array.isArray(svc.volumes)) {
      for (const v of svc.volumes) {
        const src = typeof v === 'string' ? v.split(':')[0] : v?.type === 'bind' ? v.source : '';
        if (typeof src === 'string' && /^\.\.?\//.test(src)) add(src);
      }
    }
  }
  return { refs, builds };
}

function readDockerfile(file: string, text: string, context: string): Ref[] {
  const refs: Ref[] = [];
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    let line = lines[i];
    const start = i + 1;
    while (/\\\s*$/.test(line) && i + 1 < lines.length) {
      line = line.replace(/\\\s*$/, ' ') + lines[++i];
    }
    const m = /^\s*(COPY|ADD)\s+(.*)$/i.exec(line);
    if (!m) continue;
    let args = m[2].trim();
    if (args.startsWith('[')) continue; // JSON form: not read
    const toks = args.split(/\s+/);
    let fromStage = false;
    const rest: string[] = [];
    for (const t of toks) {
      if (t.startsWith('--')) {
        if (/^--from=/.test(t)) fromStage = true;
        continue;
      }
      rest.push(t);
    }
    if (fromStage || rest.length < 2) continue;
    for (const src of rest.slice(0, -1)) {
      if (/^[a-z][a-z0-9+.-]*:\/\//i.test(src) || src.startsWith('$')) continue;
      refs.push({ file, line: start, path: norm(context, src), glob: src.includes('*') });
    }
  }
  return refs;
}

function globToRegExp(g: string): RegExp {
  const esc = g
    .split('*')
    .map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&'))
    .join('[^/]*');
  return new RegExp('^' + esc + '(/.*)?$');
}

function exists(root: string, ref: Ref, files: string[]): boolean {
  if (!ref.glob) return existsSync(join(root, ref.path));
  const re = globToRegExp(ref.path);
  return files.some((f) => re.test(f));
}

function listTree(root: string): string[] {
  const all: string[] = [];
  walk(root, all, new Set(['node_modules', '.git', '.venv']));
  return all.map((f) => f.slice(root.length + 1).split('\\').join('/'));
}

function missing(root: string, refs: Ref[], files: string[]): Ref[] {
  return refs.filter((r) => !exists(root, r, files));
}

describe('container build paths', () => {
  const tree = listTree(ROOT);
  const refs: Ref[] = [];
  for (const cf of findComposeFiles(ROOT)) {
    const text = readFileSync(join(ROOT, cf), 'utf8');
    const { refs: r, builds } = readCompose(cf, text);
    refs.push(...r);
    const seen = new Set<string>();
    for (const b of builds) {
      const key = b.context + '|' + b.dockerfile;
      if (seen.has(key) || !existsSync(join(ROOT, b.dockerfile))) continue;
      seen.add(key);
      refs.push(...readDockerfile(b.dockerfile, readFileSync(join(ROOT, b.dockerfile), 'utf8'), b.context));
    }
  }

  it('examines at least a floor of paths', () => {
    expect(refs.length).toBeGreaterThanOrEqual(15);
  });

  it('every path exists, or is a listed gap', () => {
    const listed = (r: { file: string; line: number; path: string }) =>
      KNOWN_GAPS.some((g) => g.file === r.file && g.line === r.line && g.path === r.path);
    const unlisted = missing(ROOT, refs, tree)
      .filter((r) => !listed(r))
      .map((r) => `${r.file}:${r.line} ${r.path}`);
    expect(unlisted).toEqual([]);
  });

  it('no listed gap exists now', () => {
    const stale = KNOWN_GAPS.filter((g) =>
      exists(ROOT, { file: g.file, line: g.line, path: g.path, glob: g.path.includes('*') }, tree),
    ).map((g) => `${g.file}:${g.line} ${g.path}`);
    expect(stale).toEqual([]);
    for (const g of KNOWN_GAPS) expect(g.why.length).toBeGreaterThan(10);
  });

  it('reads a small sample and reports its missing path', () => {
    const compose = [
      'services:',
      '  app:',
      '    build:',
      '      context: ./ctx',
      '      dockerfile: Dockerfile',
      '    env_file:',
      '      - ./here.env',
      '    volumes:',
      '      - ./here.env:/x',
      '      - ./gone/dir:/y',
      '      - named:/z',
      '',
    ].join('\n');
    const r = readCompose('sample/docker-compose.yml', compose);
    expect(r.builds).toEqual([{ context: 'sample/ctx', dockerfile: 'sample/ctx/Dockerfile' }]);
    expect(r.refs.map((x) => x.path)).toEqual([
      'sample/ctx',
      'sample/ctx/Dockerfile',
      'sample/here.env',
      'sample/here.env',
      'sample/gone/dir',
    ]);
    expect(r.refs[4].line).toBe(10);
    const df = [
      'FROM a AS b',
      'COPY src/a.txt src/*.cfg ./',
      'COPY --from=b /x /y',
      'ADD https://example.com/f /f',
      'COPY nothing/ /n',
      '',
    ].join('\n');
    const d = readDockerfile('sample/ctx/Dockerfile', df, 'sample/ctx');
    expect(d.map((x) => x.path)).toEqual([
      'sample/ctx/src/a.txt',
      'sample/ctx/src/*.cfg',
      'sample/ctx/nothing',
    ]);
    const files = ['sample/ctx/Dockerfile', 'sample/ctx/src/a.txt', 'sample/ctx/src/b.cfg', 'sample/here.env'];
    const all = [...r.refs, ...d];
    const globOnly = all.filter((x) => x.glob);
    expect(globOnly).toHaveLength(1);
    const absent = all.filter((x) => !x.glob && !files.includes(x.path) && x.path !== 'sample/ctx');
    expect(absent.map((x) => x.path)).toEqual(['sample/gone/dir', 'sample/ctx/nothing']);
  });
});
