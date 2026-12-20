import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { dirname, join, posix, resolve } from 'path';

/**
 * Paths a Dockerfile copies from its build context are not excluded by the
 * context's ignore file (gaps listed).
 *
 * A path can exist in the tree and still never reach the image, because the
 * .dockerignore Docker applies leaves it out. The repository's check builds no
 * image, so this test reads files as text only; it runs no docker command.
 *
 * SOURCES. Every COPY / ADD source of every tracked Dockerfile (never under
 * node_modules) that has no --from and is not a URL. A source whose build
 * argument has no default is skipped.
 *
 * CONTEXT. As in dockerfile-copy-sources.test.ts: the compose build section
 * that names the Dockerfile, otherwise the repository root.
 *
 * IGNORE FILE. `<Dockerfile name>.dockerignore` beside the Dockerfile when it
 * exists, otherwise `.dockerignore` at the context root, otherwise none.
 *
 * MATCHING. Docker's rules: comment and blank lines are dropped, a leading or
 * trailing slash is removed, `*` and `?` do not cross `/`, `**` does, a `!`
 * line re-includes, and the last line that matches decides. A line matches a
 * path when it matches the path or one of its parent folders.
 *
 * GAPS. A plain file source is a gap when excluded. A source with a wildcard
 * is a gap when every file it matches in the tree is excluded. A folder source
 * is a gap when the folder is excluded and no later `!` line re-includes a
 * file under it. KNOWN_GAPS lists today's gaps; the test fails on a gap that
 * is not listed and on a listed gap that no longer exists.
 */

const repoRoot = resolve(__dirname, '..', '..', '..');

const tracked = execFileSync('git', ['ls-files'], { cwd: repoRoot, encoding: 'utf8', maxBuffer: 1 << 26 })
  .split('\n')
  .filter((f) => f && !f.split('/').includes('node_modules'));

const dockerfiles = tracked.filter((f) => /(^|\/)Dockerfile(\.[^/]*)?$/.test(f)).sort();
const composeFiles = tracked.filter((f) => /(^|\/)(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/.test(f)).sort();

// "<Dockerfile> :: <source as written> :: <ignore file>: <ignore line>"
// -> why it is accepted for now. None on today's tree.
const KNOWN_GAPS: Record<string, string> = {};

// ---- matcher -----------------------------------------------------------------

interface Rule {
  line: string;
  negate: boolean;
  re: RegExp;
}

function patternToRe(p: string): RegExp {
  let re = '';
  for (let i = 0; i < p.length; i++) {
    const c = p[i];
    if (c === '*') {
      if (p[i + 1] === '*') {
        i++;
        if (p[i + 1] === '/') {
          i++;
          re += '(?:.*/)?';
        } else re += '.*';
      } else re += '[^/]*';
    } else if (c === '?') re += '[^/]';
    else re += c.replace(/[.+^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp('^' + re + '$');
}

function parseIgnore(text: string): Rule[] {
  const rules: Rule[] = [];
  for (const raw of text.split('\n')) {
    let l = raw.trim();
    if (!l || l.startsWith('#')) continue;
    let negate = false;
    if (l.startsWith('!')) {
      negate = true;
      l = l.slice(1).trim();
    }
    const p = posix.normalize(l.replace(/^\/+/, '').replace(/\/+$/, ''));
    if (!p || p === '.') continue;
    rules.push({ line: raw.trim(), negate, re: patternToRe(p) });
  }
  return rules;
}

const parents = (path: string) => {
  const segs = path.split('/');
  return segs.map((_, i) => segs.slice(0, i + 1).join('/'));
};

/** Index of the rule that decides, and whether the path is excluded. */
function decide(rules: Rule[], path: string): { excluded: boolean; by: number } {
  const cand = parents(posix.normalize(path).replace(/\/+$/, ''));
  let excluded = false;
  let by = -1;
  rules.forEach((r, i) => {
    if (cand.some((c) => r.re.test(c))) {
      excluded = !r.negate;
      by = i;
    }
  });
  return { excluded, by };
}

/** Folder source: excluded, and no later `!` line re-includes a file under it. */
function dirExcluded(rules: Rule[], dir: string, files: string[]): { gap: boolean; by: number } {
  const d = decide(rules, dir);
  if (!d.excluded) return { gap: false, by: -1 };
  const under = files.filter((f) => f.startsWith(dir + '/'));
  const reincluded = under.some((f) => {
    const x = decide(rules, f);
    return !x.excluded && x.by > d.by;
  });
  return { gap: !reincluded, by: d.by };
}

function globRe(p: string): RegExp {
  return patternToRe(p);
}

/** Returns the deciding ignore line when `src` (repo-relative) is a gap, else null. */
function gapOf(rules: Rule[], src: string, files: string[]): string | null {
  const s = posix.normalize(src).replace(/\/+$/, '');
  if (/[*?]/.test(s)) {
    const re = globRe(s);
    const dirs = new Set<string>();
    for (const f of files) parents(f).slice(0, -1).forEach((d) => dirs.add(d));
    const fileMatches = files.filter((f) => re.test(f));
    const dirMatches = [...dirs].filter((d) => re.test(d));
    if (fileMatches.length + dirMatches.length === 0) return null;
    let last = -1;
    for (const f of fileMatches) {
      const d = decide(rules, f);
      if (!d.excluded) return null;
      last = d.by;
    }
    for (const d of dirMatches) {
      const x = dirExcluded(rules, d, files);
      if (!x.gap) return null;
      last = x.by;
    }
    return rules[last].line;
  }
  if (files.includes(s)) {
    const d = decide(rules, s);
    return d.excluded ? rules[d.by].line : null;
  }
  if (files.some((f) => f.startsWith(s + '/'))) {
    const x = dirExcluded(rules, s, files);
    return x.gap ? rules[x.by].line : null;
  }
  return null; // missing sources are dockerfile-copy-sources.test.ts's business
}

// ---- compose contexts ----------------------------------------------------------

const indentOf = (l: string) => l.length - l.trimStart().length;

function composeBuilds(file: string): { dockerfile: string; context: string }[] {
  const lines = readFileSync(join(repoRoot, file), 'utf8').split('\n').map((l) => l.replace(/\s+#.*$/, '').replace(/^\s*#.*$/, ''));
  const out: { dockerfile: string; context: string }[] = [];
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
    out.push({ dockerfile: posix.normalize(posix.join(ctxDir, dockerfile)), context: ctxDir === '.' ? '' : ctxDir });
  }
  return out;
}

const contexts = new Map<string, string>();
for (const f of composeFiles) for (const b of composeBuilds(f)) if (!contexts.has(b.dockerfile)) contexts.set(b.dockerfile, b.context);

// ---- Dockerfile sources --------------------------------------------------------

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

function contextSources(file: string): string[] {
  const raw = readFileSync(join(repoRoot, file), 'utf8').split('\n');
  const ins: { op: string; args: string }[] = [];
  let cur: { op: string; args: string } | null = null;
  for (const l of raw) {
    const t = l.trim();
    if (t.startsWith('#') || (!cur && !t)) continue;
    const cont = /\\\s*$/.test(l);
    const body = l.replace(/\\\s*$/, '').trim();
    if (cur) cur.args += ' ' + body;
    else {
      const m = /^(\w+)\s*(.*)$/.exec(body);
      if (!m) continue;
      cur = { op: m[1].toUpperCase(), args: m[2] };
    }
    if (!cont) {
      ins.push(cur);
      cur = null;
    }
  }
  const global = new Map<string, string>();
  let vars = global;
  let seenFrom = false;
  const out: string[] = [];
  for (const i of ins) {
    if (i.op === 'FROM') {
      seenFrom = true;
      vars = new Map(global);
      continue;
    }
    if (i.op === 'ARG') {
      const m = /^(\w+)(?:=(.*))?$/.exec(i.args.trim());
      if (m && m[2] !== undefined) vars.set(m[1], m[2].replace(/^["']|["']$/g, ''));
      continue;
    }
    if (!seenFrom || (i.op !== 'COPY' && i.op !== 'ADD')) continue;
    let rest = i.args.trim();
    let fromStage = false;
    for (;;) {
      const f = /^--(\w[\w-]*)(?:=(\S+))?\s*/.exec(rest);
      if (!f) break;
      if (f[1] === 'from') fromStage = true;
      rest = rest.slice(f[0].length);
    }
    if (fromStage) continue;
    const parts: string[] = rest.startsWith('[') ? JSON.parse(rest) : rest.split(/\s+/).filter(Boolean);
    for (const p of parts.slice(0, -1)) {
      if (/^[a-z][a-z0-9+.-]*:\/\//i.test(p) || /^git@/.test(p)) continue;
      const s = subst(p, vars);
      if (s !== null) out.push(s);
    }
  }
  return out;
}

function ignoreFor(df: string, ctx: string): { file: string; rules: Rule[] } | null {
  const own = posix.join(dirname(df), posix.basename(df) + '.dockerignore');
  const root = posix.join(ctx || '.', '.dockerignore');
  for (const c of [own, root]) {
    const n = posix.normalize(c);
    if (existsSync(join(repoRoot, n))) return { file: n, rules: parseIgnore(readFileSync(join(repoRoot, n), 'utf8')) };
  }
  return null;
}

interface Row {
  df: string;
  ignoreFile: string | null;
  checked: number;
  gaps: string[];
}

const rows: Row[] = dockerfiles.map((df) => {
  const ctx = contexts.get(df) ?? '';
  const ig = ignoreFor(df, ctx);
  const srcs = contextSources(df);
  const gaps: string[] = [];
  if (ig) {
    const prefix = ctx ? ctx + '/' : '';
    const files = tracked.filter((f) => f.startsWith(prefix)).map((f) => f.slice(prefix.length));
    for (const s of srcs) {
      const line = gapOf(ig.rules, s, files);
      if (line !== null) gaps.push(`${df} :: ${s} :: ${ig.file}: ${line}`);
    }
  }
  return { df, ignoreFile: ig?.file ?? null, checked: ig ? srcs.length : 0, gaps };
});

// ---- tests ---------------------------------------------------------------------

describe('matcher', () => {
  const m = (text: string, path: string) => decide(parseIgnore(text), path).excluded;

  it('excludes a plain name, also by a parent folder, and a trailing or leading slash', () => {
    expect(m('secret.txt', 'secret.txt')).toBe(true);
    expect(m('secret.txt', 'other.txt')).toBe(false);
    expect(m('/build/', 'build/out/a.js')).toBe(true);
    expect(m('build/', 'src/build/a.js')).toBe(false);
  });

  it('handles * and ** wildcards', () => {
    expect(m('**', 'a/b/c')).toBe(true);
    expect(m('a/**/x.key', 'a/x.key')).toBe(true);
    expect(m('a/**/x.key', 'a/b/c/x.key')).toBe(true);
    expect(m('a/*.key', 'a/b/x.key')).toBe(false);
    expect(m('**/node_modules/', 'p/q/node_modules/z.js')).toBe(true);
  });

  it('lets the last matching line decide, with ! re-including', () => {
    expect(m('**\n!src/**', 'src/a.go')).toBe(false);
    expect(m('**\n!src/**', 'docs/a.md')).toBe(true);
    expect(m('**\n!src/**\nsrc/**/*.pem', 'src/k/a.pem')).toBe(true);
    expect(m('!src/**\n**', 'src/a.go')).toBe(true);
  });

  it('ignores comment and blank lines', () => {
    expect(m('# a.txt\n\n', 'a.txt')).toBe(false);
    expect(m('#x\n  \nb.txt', 'b.txt')).toBe(true);
  });

  it('judges folder sources by what is re-included under them', () => {
    const files = ['sdk/a.go', 'doc/b.md'];
    expect(gapOf(parseIgnore('**\n!sdk/**'), 'sdk', files)).toBeNull();
    expect(gapOf(parseIgnore('**\n!sdk/**'), 'doc', files)).toBe('**');
    expect(gapOf(parseIgnore('**\n!sdk/**'), 'sdk/*.go', files)).toBeNull();
    expect(gapOf(parseIgnore('doc'), 'doc/*.md', files)).toBe('doc');
  });
});

describe('Dockerfile COPY sources are not excluded by the build context ignore file (gaps listed)', () => {
  it('has Dockerfiles that copy from a context with an ignore file', () => {
    expect(dockerfiles.length).toBeGreaterThanOrEqual(3);
    expect(rows.filter((r) => r.ignoreFile && r.checked > 0).length).toBeGreaterThanOrEqual(1);
  });

  it('no copied source is excluded, apart from the listed gaps', () => {
    const found = rows.flatMap((r) => r.gaps);
    const unlisted = found.filter((k) => !(k in KNOWN_GAPS));
    const stale = Object.keys(KNOWN_GAPS).filter((k) => !found.includes(k));
    expect(unlisted, 'copied sources excluded by the ignore file and not listed').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that are no longer gaps; remove them').toEqual([]);
    for (const why of Object.values(KNOWN_GAPS)) expect(why.trim()).not.toBe('');
  });
});
