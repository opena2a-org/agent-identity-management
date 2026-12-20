import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, posix, resolve } from 'path';

/**
 * Every path a Dockerfile copies from the build context exists, and the web
 * images carry apps/web/public (gaps listed).
 *
 * The repository's check builds no image, so a COPY of a path that was moved or
 * renamed, or a final stage that leaves out the public folder, would pass the
 * check and show up as a failed build or as missing logos and icons on a
 * self-hosted dashboard. This test reads files as text only; it builds no
 * image, starts no container and runs no docker command.
 *
 * DOCKERFILES. Every tracked file named Dockerfile or Dockerfile.* (never under
 * node_modules).
 *
 * CONTEXT. The build context of a Dockerfile is the one a compose file's build
 * section gives for it (read from the compose file). For a Dockerfile no
 * compose file builds, it is the one the docker build command of a script or
 * workflow of the tree gives (CONTEXT_FROM_COMMANDS names the file and the
 * text that shows it), and the repository root when none names it
 * (CONTEXT_FALLBACK). The test records, beside each Dockerfile, the context it
 * used and where it read it from.
 *
 * FIRST ASSERTION. Each COPY / ADD source that has no --from and is not a URL
 * exists under the context. A source with a wildcard must match at least one
 * file or folder.
 *
 * SECOND ASSERTION. For each Dockerfile that builds apps/web (it copies
 * apps/web or something under it from the context), the final stage receives
 * the web app's public folder: a COPY that names it, from the context or from
 * a stage, or a COPY of the whole application folder that contains it.
 *
 * GAPS. COPY_SOURCE_GAPS and WEB_PUBLIC_GAPS list what is missing today, each
 * with one line saying why. The test fails on a gap not listed and on a listed
 * entry that is no longer a gap.
 *
 * OUT OF SCOPE. The effect of .dockerignore on a source, and sources given by
 * a build argument with no default (those are skipped).
 */

const repoRoot = resolve(__dirname, '..', '..', '..');

const NAME = /(^|\/)Dockerfile(\.[^/]*)?$/;

const dockerfiles = execFileSync('git', ['ls-files'], { cwd: repoRoot, encoding: 'utf8', maxBuffer: 1 << 26 })
  .split('\n')
  .filter((f) => f && NAME.test(f) && !f.split('/').includes('node_modules'))
  .sort();

const composeFiles = execFileSync('git', ['ls-files'], { cwd: repoRoot, encoding: 'utf8', maxBuffer: 1 << 26 })
  .split('\n')
  .filter((f) => /(^|\/)(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/.test(f) && !f.split('/').includes('node_modules'))
  .sort();

interface Ctx {
  context: string; // repository-relative folder
  from: string; // where it was read
}

// Dockerfiles no compose file builds, whose context a docker build command of
// the tree gives. `evidence` must still be in `file`.
const CONTEXT_FROM_COMMANDS: Record<string, Ctx & { file: string; evidence: string[] }> = {};

// A Dockerfile no compose file and no docker build command of the tree names
// is built from the repository root.
const CONTEXT_FALLBACK = 'repository root (no compose file or docker build command of the tree names this Dockerfile)';

// Dockerfiles that copy nothing from the context, by design.
const NO_CONTEXT_COPY = ['docs/demo/terminal/Dockerfile'];

// "<Dockerfile> :: <source as written>" -> why it is missing.
const COPY_SOURCE_GAPS: Record<string, string> = {};

// "<Dockerfile>" -> why its final stage lacks apps/web/public.
const WEB_PUBLIC_GAPS: Record<string, string> = {};

// ---- compose ---------------------------------------------------------------

function indentOf(l: string): number {
  return l.length - l.trimStart().length;
}

function composeBuilds(file: string): { dockerfile: string; ctx: Ctx }[] {
  const lines = readFileSync(join(repoRoot, file), 'utf8').split('\n').map((l) => l.replace(/\s+#.*$/, '').replace(/^\s*#.*$/, ''));
  const out: { dockerfile: string; ctx: Ctx }[] = [];
  const unq = (s: string) => s.trim().replace(/^["']|["']$/g, '');
  for (let i = 0; i < lines.length; i++) {
    const m = /^(\s*)build:\s*(.*)$/.exec(lines[i]);
    if (!m) continue;
    let context = '';
    let dockerfile = 'Dockerfile';
    if (m[2].trim()) context = unq(m[2]);
    else {
      for (let j = i + 1; j < lines.length; j++) {
        if (!lines[j].trim()) continue;
        if (indentOf(lines[j]) <= m[1].length) break;
        const k = /^\s*(context|dockerfile):\s*(\S.*)$/.exec(lines[j]);
        if (k && k[1] === 'context') context = unq(k[2]);
        if (k && k[1] === 'dockerfile') dockerfile = unq(k[2]);
      }
    }
    if (!context) continue;
    const ctxDir = posix.normalize(posix.join(dirname(file), context));
    out.push({
      dockerfile: posix.normalize(posix.join(ctxDir, dockerfile)),
      ctx: { context: ctxDir === '.' ? '' : ctxDir, from: `${file} (build.context: ${context})` },
    });
  }
  return out;
}

const contexts = new Map<string, Ctx>();
for (const f of composeFiles) {
  for (const b of composeBuilds(f)) if (!contexts.has(b.dockerfile)) contexts.set(b.dockerfile, b.ctx);
}
for (const [df, c] of Object.entries(CONTEXT_FROM_COMMANDS)) if (!contexts.has(df)) contexts.set(df, c);

function contextOf(df: string): Ctx {
  return contexts.get(df) ?? { context: '', from: CONTEXT_FALLBACK };
}

// ---- Dockerfile parsing ------------------------------------------------------

interface Instr {
  op: string;
  args: string;
  line: number;
}

function instructions(file: string): Instr[] {
  const raw = readFileSync(join(repoRoot, file), 'utf8').split('\n');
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
  return out;
}

interface Copy {
  line: number;
  op: string;
  from?: string;
  sources: string[];
  dest: string;
}

interface Stage {
  name: string;
  base: string;
  copies: Copy[];
  webRoots: string[]; // absolute dirs holding the whole apps/web folder
  workdirAtEnd: string;
}

function subst(s: string, vars: Map<string, string>): string | null {
  let bad = false;
  const r = s.replace(/\$\{(\w+)(?::?-([^}]*))?\}|\$(\w+)/g, (_m, a, d, b) => {
    const n = a ?? b;
    if (vars.has(n)) return vars.get(n)!;
    if (d !== undefined) return d;
    bad = true;
    return '';
  });
  return bad ? null : r;
}

function parse(file: string, ctxDir: string) {
  const ins = instructions(file);
  const global = new Map<string, string>();
  const stages: Stage[] = [];
  let st: Stage | null = null;
  let vars = global;
  let wd = '/';
  let skipped = 0;
  for (const i of ins) {
    if (i.op === 'ARG') {
      const m = /^(\w+)(?:=(.*))?$/.exec(i.args.trim());
      if (m && m[2] !== undefined) vars.set(m[1], m[2].replace(/^["']|["']$/g, ''));
      continue;
    }
    if (i.op === 'FROM') {
      const m = /^(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?/i.exec(i.args)!;
      const base = (subst(m[1], global) ?? m[1]).toLowerCase();
      const parent = stages.find((s) => s.name === base);
      st = { name: (m[2] ?? String(stages.length)).toLowerCase(), base, copies: [], webRoots: parent ? [...parent.webRoots] : [], workdirAtEnd: '/' };
      wd = parent ? parent.workdirAtEnd : '/';
      stages.push(st);
      vars = new Map(global);
      continue;
    }
    if (!st) continue;
    if (i.op === 'WORKDIR') {
      wd = i.args.startsWith('/') ? posix.normalize(i.args.trim()) : posix.join(wd, i.args.trim());
      st.workdirAtEnd = wd;
      continue;
    }
    if (i.op !== 'COPY' && i.op !== 'ADD') continue;
    let rest = i.args.trim();
    let from: string | undefined;
    for (;;) {
      const f = /^--(\w[\w-]*)(?:=(\S+))?\s*/.exec(rest);
      if (!f) break;
      if (f[1] === 'from') from = (f[2] ?? '').toLowerCase();
      rest = rest.slice(f[0].length);
    }
    let parts: string[];
    if (rest.startsWith('[')) parts = JSON.parse(rest);
    else parts = rest.split(/\s+/).filter(Boolean);
    const dest = subst(parts[parts.length - 1], vars) ?? parts[parts.length - 1];
    const srcs: string[] = [];
    for (const p of parts.slice(0, -1)) {
      const s = subst(p, vars);
      if (s === null) skipped++;
      else srcs.push(s);
    }
    const absDest = dest.startsWith('/') ? posix.normalize(dest) : posix.join(wd, dest);
    st.copies.push({ line: i.line, op: i.op, from, sources: srcs, dest: absDest });
    if (!from) {
      for (const s of srcs) {
        if (posix.normalize(posix.join(ctxDir, s)).replace(/\/$/, '') === 'apps/web') st.webRoots.push(absDest);
      }
    }
  }
  return { stages, skipped };
}

// ---- globbing ----------------------------------------------------------------

function globToRe(seg: string): RegExp {
  let re = '';
  for (let k = 0; k < seg.length; k++) {
    const c = seg[k];
    if (c === '*') re += '[^/]*';
    else if (c === '?') re += '[^/]';
    else if (c === '[') {
      const e = seg.indexOf(']', k);
      if (e < 0) re += '\\[';
      else {
        re += '[' + seg.slice(k + 1, e).replace(/^\^/, '^') + ']';
        k = e;
      }
    } else re += c.replace(/[.+^${}()|\\]/g, '\\$&');
  }
  return new RegExp('^' + re + '$');
}

function matches(base: string, segs: string[]): boolean {
  if (segs.length === 0) return existsSync(base);
  if (!existsSync(base) || !statSync(base).isDirectory()) return false;
  const [head, ...tail] = segs;
  if (!/[*?[]/.test(head)) return matches(join(base, head), tail);
  const re = globToRe(head);
  return readdirSync(base).some((n) => re.test(n) && matches(join(base, n), tail));
}

function sourceExists(ctxDir: string, src: string): boolean {
  const rel = posix.normalize(posix.join(ctxDir || '.', src));
  const segs = rel.split('/').filter((s) => s && s !== '.');
  return matches(repoRoot, segs);
}

// ---- scan --------------------------------------------------------------------

interface Row {
  df: string;
  ctx: Ctx;
  checked: number;
  missing: string[];
  isWeb: boolean;
  webPublic: boolean | null;
  contextLog: string;
}

const isUrl = (s: string) => /^[a-z][a-z0-9+.-]*:\/\//i.test(s) || /^git@/.test(s);

function scan(df: string): Row {
  const ctx = contextOf(df);
  const { stages } = parse(df, ctx.context);
  let checked = 0;
  const missing: string[] = [];
  let isWeb = false;
  for (const s of stages) {
    for (const c of s.copies) {
      if (c.from !== undefined) continue;
      for (const src of c.sources) {
        if (c.op === 'ADD' && isUrl(src)) continue;
        checked++;
        if (!sourceExists(ctx.context, src)) missing.push(src);
        const p = posix.normalize(posix.join(ctx.context || '.', src)).replace(/\/$/, '');
        if (p === 'apps/web' || p.startsWith('apps/web/')) isWeb = true;
      }
    }
  }
  let webPublic: boolean | null = null;
  if (isWeb) {
    const fin = stages[stages.length - 1];
    const byName = new Map(stages.map((s) => [s.name, s]));
    const pubPath = (root: string) => posix.join(root, 'public');
    webPublic = fin.copies.some((c) => {
      if (c.from === undefined) {
        return c.sources.some((src) => {
          const p = posix.normalize(posix.join(ctx.context || '.', src)).replace(/\/$/, '');
          return p === 'apps/web' || p === 'apps/web/public';
        });
      }
      const from = byName.get(c.from);
      if (!from) return false;
      return c.sources.some((src) => {
        const a = posix.normalize(src.startsWith('/') ? src : posix.join('/', src));
        return from.webRoots.some((r) => a === pubPath(r) || a === posix.normalize(r));
      });
    }) || fin.webRoots.length > 0;
  }
  return { df, ctx, checked, missing, isWeb, webPublic, contextLog: `${df}: context "${ctx.context || '.'}" read from ${ctx.from}` };
}

const rows = dockerfiles.map(scan);

describe('Dockerfile COPY sources exist and web images carry public/ (gaps listed)', () => {
  it('finds the Dockerfiles, a context copy in each, and a web image', () => {
    expect(dockerfiles.length).toBeGreaterThanOrEqual(3);
    for (const r of rows) {
      if (NO_CONTEXT_COPY.includes(r.df)) expect(r.checked, `${r.df} is listed as copying nothing`).toBe(0);
      else expect(r.checked, `${r.df}: no context copy checked`).toBeGreaterThanOrEqual(1);
    }
    expect(rows.some((r) => r.isWeb)).toBe(true);
  });

  it('records the context each Dockerfile used and where it was read', () => {
    for (const r of rows) expect(r.contextLog).toMatch(/context ".*" read from \S/);
    for (const [df, c] of Object.entries(CONTEXT_FROM_COMMANDS)) {
      const text = readFileSync(join(repoRoot, c.file), 'utf8');
      for (const e of c.evidence) expect(text, `${c.file} must still contain ${e}`).toContain(e);
      expect(dockerfiles).toContain(df);
    }
    // A fallback is honest only while no compose file builds the Dockerfile.
    for (const r of rows) {
      if (r.ctx.from === CONTEXT_FALLBACK) expect(contexts.has(r.df)).toBe(false);
    }
  });

  it('every COPY/ADD source from the build context exists, apart from the listed gaps', () => {
    const found = rows.flatMap((r) => r.missing.map((m) => `${r.df} :: ${m}`));
    const unlisted = found.filter((k) => !(k in COPY_SOURCE_GAPS));
    const stale = Object.keys(COPY_SOURCE_GAPS).filter((k) => !found.includes(k));
    expect(unlisted, 'sources missing under their build context and not listed').toEqual([]);
    expect(stale, 'COPY_SOURCE_GAPS entries that are no longer gaps; remove them').toEqual([]);
    for (const why of Object.values(COPY_SOURCE_GAPS)) expect(why.trim()).not.toBe('');
  });

  it("the final stage of each web image receives the web app's public folder, apart from the listed gaps", () => {
    const found = rows.filter((r) => r.isWeb && !r.webPublic).map((r) => r.df);
    const unlisted = found.filter((k) => !(k in WEB_PUBLIC_GAPS));
    const stale = Object.keys(WEB_PUBLIC_GAPS).filter((k) => !found.includes(k));
    expect(unlisted, 'web images whose final stage lacks apps/web/public and not listed').toEqual([]);
    expect(stale, 'WEB_PUBLIC_GAPS entries that are no longer gaps; remove them').toEqual([]);
    for (const why of Object.values(WEB_PUBLIC_GAPS)) expect(why.trim()).not.toBe('');
  });
});
