import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync } from 'fs';
import { join, posix, resolve } from 'path';
import { load } from 'js-yaml';

/**
 * Build arguments the compose files and scripts pass are ARGs the Dockerfiles
 * declare and use, and the web app's public variables exist when its image is
 * built (gaps listed).
 *
 * The earlier tests of this family hold the files an image build needs. This
 * one holds the variables. A build argument no ARG takes is dropped without a
 * word, an ARG with no default that a build leaves out is empty, and a
 * NEXT_PUBLIC_ variable next build does not see is written into the bundle as
 * undefined: each gives a self-hosting user an image that ignores the setting.
 * The test reads files as text only; it runs no docker command and starts no
 * process.
 *
 * FILES. Found by walking the tree, leaving out node_modules, .git and build
 * output folders: Dockerfiles (`Dockerfile`, `Dockerfile.*`), compose files
 * (`compose*.yml`, `docker-compose*.yml`), scripts (`*.sh`, `*.bash`, extension-less
 * files with a shell shebang), Makefiles and the `scripts` of each package.json.
 *
 * USE. An ARG is used when a later instruction of its scope names it (`$X`,
 * `${X}`); a global ARG's scope is the FROM lines, a stage ARG's scope the rest
 * of its stage, where every later RUN also sees it in its environment, so a
 * later RUN in the stage counts as a use too. The platform ARGs BuildKit sets on
 * its own (TARGETARCH and the like) and the predefined proxy ARGs need no one
 * to pass them.
 *
 * 1. PASSED ARGS ARE DECLARED. Each key under a compose service's build.args,
 *    and each name given with --build-arg to a `docker build` in a script,
 *    Makefile or npm script, is an ARG the Dockerfile of that build declares
 *    and uses. A script's Dockerfile is its -f, otherwise `<context>/Dockerfile`,
 *    read against the directory the script has `cd`ed to (the repository root at
 *    first) or a variable it sets to its own directory.
 *
 * 2. NEEDED ARGS ARE PASSED. Each ARG a Dockerfile declares with no default and
 *    uses is a key of build.args in each compose service that builds it.
 *
 * 3. PUBLIC WEB VARIABLES EXIST AT BUILD TIME. Each NEXT_PUBLIC_ variable that
 *    apps/web's own source (tests and node_modules left out) reads from
 *    process.env is set by an ARG or an ENV in each Dockerfile that builds the
 *    web app (a stage that copies from apps/web and then runs its build), in the
 *    building stage (or, for an ENV, a stage it is built FROM) and before the
 *    RUN of the build. One set only in a compose file's environment reaches the
 *    running server, not the bundle, and counts as a gap.
 *
 * GAPS. KNOWN_GAPS lists today's gaps; the test fails on a gap that is not
 * listed and on a listed gap that no longer exists, so the list only shrinks.
 */

const repoRoot = resolve(__dirname, '..', '..', '..');

// ---- tree walk -----------------------------------------------------------------

const SKIP_DIRS = new Set([
  'node_modules', '.git', '.next', '.venv', 'venv', '.turbo', 'dist', 'build', 'out', 'coverage', 'target',
  '__pycache__', '.pytest_cache', '.mypy_cache',
]);

function walk(dir = ''): string[] {
  const out: string[] = [];
  for (const e of readdirSync(join(repoRoot, dir), { withFileTypes: true })) {
    const rel = dir ? `${dir}/${e.name}` : e.name;
    if (e.isDirectory()) {
      if (!SKIP_DIRS.has(e.name)) out.push(...walk(rel));
    } else if (e.isFile()) out.push(rel);
  }
  return out;
}

const files = walk().sort();
const fileSet = new Set(files);
const base = (f: string) => posix.basename(f);
const read = (f: string) => readFileSync(join(repoRoot, f), 'utf8');

const dockerfiles = files.filter((f) => /^Dockerfile(\.[^/]*)?$/.test(base(f)) && !base(f).endsWith('.dockerignore'));
const composeFiles = files.filter((f) => /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/.test(base(f)));

function isShellScript(f: string): boolean {
  if (/\.(sh|bash)$/.test(f)) return true;
  if (base(f).includes('.') || f.startsWith('.github/')) return false;
  const head = readFileSync(join(repoRoot, f)).subarray(0, 64).toString('utf8');
  return /^#!.*\b(ba|z|da)?sh\b/.test(head);
}
const shellScripts = files.filter(isShellScript);
const makefiles = files.filter((f) => /^(GNUmakefile|Makefile|makefile)$|\.mk$/.test(base(f)));
const packageJsons = files.filter((f) => base(f) === 'package.json');

// ---- known gaps ----------------------------------------------------------------

// "<relation> :: <file> :: <name>" -> why it is accepted for now.
const KNOWN_GAPS: Record<string, string> = {
  // 1. passed args are declared
  'passed :: docker-compose.yml service frontend -> infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_API_URL':
    'no ARG takes it, on purpose: the dashboard reads the URL at run time, so the build arg reaches nothing',
  'passed :: infrastructure/deployment/azure/deploy.sh -> apps/web/Dockerfile :: NEXT_PUBLIC_API_URL':
    'the script builds apps/web/Dockerfile, which is not in the tree, so no ARG declares what it passes',
  // 2. needed args are passed
  'needed :: docker-compose.yml service backend -> infrastructure/docker/Dockerfile.backend :: COMMIT':
    'the compose build passes no COMMIT, so a self-built server reports "commit": null',
  // 3. public web variables exist at build time
  'web :: infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_API_URL':
    'kept out of the build on purpose (dockerfile-frontend-takes-no-api-url.test.ts); runtime-config.ts reads it per render',
  'web :: infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_APP_NAME':
    'no ARG or ENV in the builder stage, so next.config.ts bakes in its default name',
  'web :: infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_IDLE_TIMEOUT_MS':
    'no ARG or ENV in the builder stage, so the bundle keeps the default idle timeout',
  'web :: infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_IDLE_WARN_MS':
    'no ARG or ENV in the builder stage, so the bundle keeps the default idle warning',
  'web :: infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_SESSION_CAP_MS':
    'no ARG or ENV in the builder stage, so the bundle keeps the default session cap',
  'web :: infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_SUPPORT_EMAIL':
    'no ARG or ENV in the builder stage, so the registration-pending page shows the default info@opena2a.org',
  'web :: apps/backend/infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_API_URL':
    'kept out of the build on purpose (dockerfile-frontend-takes-no-api-url.test.ts); runtime-config.ts reads it per render',
  'web :: apps/backend/infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_APP_NAME':
    'no ARG or ENV in the builder stage, so next.config.ts bakes in its default name',
  'web :: apps/backend/infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_IDLE_TIMEOUT_MS':
    'no ARG or ENV in the builder stage, so the bundle keeps the default idle timeout',
  'web :: apps/backend/infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_IDLE_WARN_MS':
    'no ARG or ENV in the builder stage, so the bundle keeps the default idle warning',
  'web :: apps/backend/infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_SESSION_CAP_MS':
    'no ARG or ENV in the builder stage, so the bundle keeps the default session cap',
  'web :: apps/backend/infrastructure/docker/Dockerfile.frontend :: NEXT_PUBLIC_SUPPORT_EMAIL':
    'no ARG or ENV in the builder stage, so the registration-pending page shows the default info@opena2a.org',
};

// ---- Dockerfile model ----------------------------------------------------------

const AUTOMATIC_ARGS = new Set([
  'TARGETPLATFORM', 'TARGETOS', 'TARGETARCH', 'TARGETVARIANT', 'BUILDPLATFORM', 'BUILDOS', 'BUILDARCH', 'BUILDVARIANT',
  'HTTP_PROXY', 'http_proxy', 'HTTPS_PROXY', 'https_proxy', 'FTP_PROXY', 'ftp_proxy', 'NO_PROXY', 'no_proxy',
  'ALL_PROXY', 'all_proxy',
]);

interface Instruction {
  op: string;
  args: string;
}

interface ArgDecl {
  name: string;
  hasDefault: boolean;
  used: boolean;
}

interface Stage {
  name: string | null;
  parent: string;
  ins: Instruction[];
}

interface DockerModel {
  args: ArgDecl[];
  stages: Stage[];
}

function instructions(text: string): Instruction[] {
  const out: Instruction[] = [];
  let cur: Instruction | null = null;
  let heredocs: string[] = [];
  for (const l of text.split('\n')) {
    const t = l.trim();
    if (heredocs.length > 0) {
      if (t === heredocs[0]) heredocs.shift();
      else cur!.args += '\n' + l;
      if (heredocs.length === 0) {
        out.push(cur!);
        cur = null;
      }
      continue;
    }
    if (t.startsWith('#') || (!cur && !t)) continue;
    const cont = /\\\s*$/.test(l);
    const body = l.replace(/\\\s*$/, '').trim();
    if (cur) cur.args += ' ' + body;
    else {
      const m = /^(\w+)\s*([\s\S]*)$/.exec(body);
      if (!m) continue;
      cur = { op: m[1].toUpperCase(), args: m[2] };
    }
    if (!cont) {
      heredocs = [...body.matchAll(/<<-?\s*(['"]?)([A-Za-z_]\w*)\1/g)].map((m) => m[2]);
      if (heredocs.length === 0) {
        out.push(cur);
        cur = null;
      }
    }
  }
  if (cur) out.push(cur);
  return out;
}

const names = (text: string, name: string) => new RegExp(`\\$(?:\\{${name}\\b|${name}\\b)`).test(text);

function argDecls(args: string): { name: string; hasDefault: boolean }[] {
  return [...args.matchAll(/(?:^|\s)([A-Za-z_]\w*)(=?)/g)].map((m) => ({ name: m[1], hasDefault: m[2] === '=' }));
}

function envNames(args: string): string[] {
  const t = args.trim();
  if (/^[A-Za-z_]\w*\s+[^=\s]/.test(t) && !/^[A-Za-z_]\w*=/.test(t)) return [t.split(/\s+/)[0]];
  return [...t.matchAll(/(?:^|\s)([A-Za-z_]\w*)=/g)].map((m) => m[1]);
}

function model(text: string): DockerModel {
  const ins = instructions(text);
  const args: ArgDecl[] = [];
  const stages: Stage[] = [];
  const firstFrom = ins.findIndex((i) => i.op === 'FROM');
  const globalEnd = firstFrom < 0 ? ins.length : firstFrom;
  ins.forEach((i, idx) => {
    if (i.op === 'FROM') {
      const m = /^(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?/i.exec(i.args.trim());
      stages.push({ name: m?.[2] ?? null, parent: m?.[1] ?? '', ins: [] });
      return;
    }
    if (stages.length) stages[stages.length - 1].ins.push(i);
    if (i.op !== 'ARG') return;
    let end = ins.findIndex((j, k) => k > idx && j.op === 'FROM');
    if (end < 0) end = ins.length;
    const scope = idx < globalEnd ? ins.filter((j) => j.op === 'FROM') : ins.slice(idx + 1, end);
    for (const d of argDecls(i.args)) {
      const used = scope.some((j) => names(j.args, d.name) || (idx >= globalEnd && j.op === 'RUN'));
      args.push({ ...d, used });
    }
  });
  return { args, stages };
}

const modelCache = new Map<string, DockerModel | null>();
function dockerModel(df: string): DockerModel | null {
  if (!modelCache.has(df)) modelCache.set(df, fileSet.has(df) ? model(read(df)) : null);
  return modelCache.get(df)!;
}

/** Why `name` passed to a build of this Dockerfile goes nowhere, or null when an ARG takes it. */
function passedGap(m: DockerModel | null, df: string, name: string): string | null {
  if (!m) return `${df} is not in the tree`;
  const decls = m.args.filter((a) => a.name === name);
  if (decls.length === 0) return 'no ARG declares it';
  if (!decls.some((a) => a.used)) return 'its ARG reaches no instruction';
  return null;
}

/** ARGs a build of this Dockerfile must be given: no default, used, not set by BuildKit. */
function neededArgs(m: DockerModel): string[] {
  const withDefault = new Set(m.args.filter((a) => a.hasDefault).map((a) => a.name));
  return [
    ...new Set(m.args.filter((a) => !a.hasDefault && a.used && !withDefault.has(a.name) && !AUTOMATIC_ARGS.has(a.name)).map((a) => a.name)),
  ];
}

// ---- compose builds ------------------------------------------------------------

interface ComposeBuild {
  file: string;
  service: string;
  dockerfile: string;
  context: string;
  args: string[];
}

function composeBuilds(file: string): ComposeBuild[] {
  const doc = load(read(file)) as { services?: Record<string, { build?: unknown }> } | null;
  const out: ComposeBuild[] = [];
  for (const [service, def] of Object.entries(doc?.services ?? {})) {
    const b = def?.build;
    if (b === undefined || b === null) continue;
    const spec = (typeof b === 'string' ? { context: b } : b) as {
      context?: string;
      dockerfile?: string;
      dockerfile_inline?: string;
      args?: Record<string, unknown> | string[];
    };
    if (spec.dockerfile_inline !== undefined) continue;
    const ctx = posix.normalize(posix.join(posix.dirname(file), spec.context ?? '.'));
    const args = Array.isArray(spec.args)
      ? spec.args.map((a) => String(a).split('=')[0].trim())
      : Object.keys(spec.args ?? {});
    out.push({
      file,
      service,
      context: ctx,
      dockerfile: posix.normalize(posix.join(ctx, spec.dockerfile ?? 'Dockerfile')),
      args,
    });
  }
  return out;
}

const builds = composeFiles.flatMap(composeBuilds);

// ---- script builds -------------------------------------------------------------

interface ScriptBuild {
  file: string;
  dockerfile: string | null;
  context: string | null;
  buildArgs: string[];
}

const VALUE_OPTS = new Set([
  '-t', '--tag', '-f', '--file', '--build-arg', '--target', '--platform', '--label', '--cache-from', '--cache-to',
  '--secret', '--ssh', '--network', '--progress', '--iidfile', '--build-context', '--add-host', '--cgroup-parent',
  '--output', '-o', '--builder', '--shm-size', '-m', '--memory', '--ulimit', '--metadata-file', '--attest',
  '--provenance', '--sbom', '--allow', '--annotation',
]);

/** Shell words of one command, up to the first operator; quotes removed, `$` kept. */
function words(cmd: string): string[] {
  const out: string[] = [];
  let w = '';
  let has = false;
  for (let i = 0; i < cmd.length; i++) {
    const c = cmd[i];
    if (c === '"') {
      // a $( ... ) inside double quotes keeps its own quotes
      let j = i + 1;
      let depth = 0;
      for (; j < cmd.length; j++) {
        if (cmd[j] === '$' && cmd[j + 1] === '(') {
          depth++;
          j++;
        } else if (cmd[j] === ')' && depth > 0) depth--;
        else if (cmd[j] === '"' && depth === 0) break;
      }
      w += cmd.slice(i + 1, j);
      has = true;
      i = j;
    } else if (c === "'") {
      const j = cmd.indexOf(c, i + 1);
      w += cmd.slice(i + 1, j < 0 ? undefined : j);
      has = true;
      i = j < 0 ? cmd.length : j;
    } else if (c === '$' && cmd[i + 1] === '(') {
      let depth = 0;
      let j = i + 1;
      for (; j < cmd.length; j++) {
        if (cmd[j] === '(') depth++;
        else if (cmd[j] === ')' && --depth === 0) break;
      }
      w += cmd.slice(i, j + 1);
      has = true;
      i = j;
    } else if (/\s/.test(c)) {
      if (has) out.push(w);
      w = '';
      has = false;
    } else if (/[|;&<>]/.test(c) || (c === '2' && cmd[i + 1] === '>' && !has)) {
      break;
    } else {
      w += c;
      has = true;
    }
  }
  if (has) out.push(w);
  return out;
}

/** The --build-arg names, -f and context of each `docker build` in one logical command line. */
function parseDockerBuilds(line: string): { buildArgs: string[]; file: string | null; context: string | null }[] {
  const out: { buildArgs: string[]; file: string | null; context: string | null }[] = [];
  const re = /(?:\bdocker|\bpodman|\$\{?DOCKER\}?"?)\s+(?:buildx\s+)?build\b/g;
  for (const m of line.matchAll(re)) {
    const ws = words(line.slice(m.index! + m[0].length));
    const buildArgs: string[] = [];
    let file: string | null = null;
    let context: string | null = null;
    for (let i = 0; i < ws.length; i++) {
      const w = ws[i];
      const eq = /^(--?[\w-]+)=([\s\S]*)$/.exec(w);
      const opt = eq ? eq[1] : w;
      if (opt.startsWith('-')) {
        let val: string | undefined;
        if (eq) val = eq[2];
        else if (VALUE_OPTS.has(opt)) val = ws[++i];
        if (opt === '--build-arg' && val !== undefined) buildArgs.push(val.split('=')[0]);
        if ((opt === '-f' || opt === '--file') && val !== undefined) file = val;
        continue;
      }
      context = w;
    }
    out.push({ buildArgs, file, context });
  }
  return out;
}

/** Logical lines of a shell text: backslash continuations joined. */
function logicalLines(text: string): string[] {
  const out: string[] = [];
  let cur = '';
  for (const l of text.split('\n')) {
    if (/\\\s*$/.test(l)) cur += l.replace(/\\\s*$/, ' ');
    else {
      out.push(cur + l);
      cur = '';
    }
  }
  if (cur) out.push(cur);
  return out;
}

const SCRIPT_DIR = /\$\(\s*dirname\s+(?:--\s+)?"?\$(?:0|\{0\}|\{BASH_SOURCE(?:\[0\])?\}|BASH_SOURCE)"?\s*\)/g;

/**
 * Builds a shell text runs. `cwd` follows each literal `cd` (null once it
 * cannot be known); a variable set from the script's own directory resolves.
 */
function scriptBuilds(file: string, text: string, startCwd: string | null = ''): ScriptBuild[] {
  const scriptDir = posix.dirname(file);
  const vars = new Map<string, string>();
  let cwd: string | null = startCwd;
  const expand = (s: string): string | null => {
    let bad = false;
    const r = s
      .replace(SCRIPT_DIR, '@@' + scriptDir)
      .replace(/\$\(\s*cd\s+"?([^")]+)"?\s*&&\s*pwd\s*\)/g, (_m, inner: string) => {
        const e = expand(inner);
        if (e === null) bad = true;
        return e ?? '';
      })
      .replace(/\$\{(\w+)\}|\$(\w+)/g, (_m, a, b) => {
        const v = vars.get(a ?? b);
        if (v === undefined) bad = true;
        return v ?? '';
      });
    return bad || r.includes('$') ? null : r;
  };
  // '@@<path>' marks a path already relative to the repository root
  const toRepo = (p: string): string | null => {
    const e = expand(p);
    if (e === null) return null;
    const at = e.lastIndexOf('@@');
    let path: string;
    if (at >= 0) path = e.slice(at + 2);
    else if (e.startsWith('/') || cwd === null) return null;
    else path = posix.join(cwd || '.', e);
    const n = posix.normalize(path.replace(/^\/+/, '') || '.');
    return n === '.' ? '' : n;
  };
  const out: ScriptBuild[] = [];
  for (const raw of logicalLines(text)) {
    const line = raw.replace(/^\s*#.*$/, '');
    const asg = /^\s*(?:export\s+|local\s+|readonly\s+)?([A-Za-z_]\w*)=(\S.*)$/.exec(line);
    if (asg) {
      const w = words(asg[2])[0] ?? '';
      const e = expand(w);
      const p = e !== null && e.includes('@@') ? toRepo(w) : null;
      if (p !== null) vars.set(asg[1], '@@' + p);
      else vars.delete(asg[1]);
    }
    const cd = /(?:^|[;&|]\s*|\s)cd\s+(.*)$/.exec(line);
    if (cd) cwd = toRepo(words(cd[1])[0] ?? '');
    for (const b of parseDockerBuilds(line)) {
      if (b.buildArgs.length === 0) continue;
      const context = b.context === null ? null : toRepo(b.context);
      let dockerfile: string | null = null;
      if (b.file !== null) dockerfile = toRepo(b.file);
      else if (context !== null) dockerfile = posix.join(context || '.', 'Dockerfile');
      out.push({ file, dockerfile: dockerfile === null ? null : posix.normalize(dockerfile), context, buildArgs: b.buildArgs });
    }
  }
  return out;
}

const scriptCommands: { file: string; text: string }[] = [
  ...shellScripts.map((f) => ({ file: f, text: read(f) })),
  ...makefiles.map((f) => ({ file: f, text: read(f).replace(/\$\$/g, '$') })),
  ...packageJsons.flatMap((f) => {
    let scripts: Record<string, string> = {};
    try {
      scripts = (JSON.parse(read(f)) as { scripts?: Record<string, string> }).scripts ?? {};
    } catch {
      return [];
    }
    return Object.values(scripts).map((s) => ({ file: f, text: String(s) }));
  }),
];

const scriptBuildList = scriptCommands.flatMap(({ file, text }) =>
  scriptBuilds(file, text, file.endsWith('package.json') ? posix.dirname(file).replace(/^\.$/, '') : ''),
);

// ---- web app -------------------------------------------------------------------

const WEB = 'apps/web';

function isWebSource(f: string): boolean {
  if (!f.startsWith(WEB + '/') || !/\.(tsx?|jsx?|mjs|cjs)$/.test(f)) return false;
  const rel = f.slice(WEB.length + 1);
  if (/(^|\/)(tests?|__tests__|e2e|__mocks__)\//.test(rel)) return false;
  if (/\.(test|spec)\.[^/]+$/.test(rel)) return false;
  if (/^(vitest|playwright|jest)\.[^/]*$/.test(rel)) return false;
  return true;
}

/** NEXT_PUBLIC_ names a source text reads from process.env, outside comment lines. */
function publicReads(text: string): string[] {
  const code = text
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .split('\n')
    .filter((l) => !/^\s*\/\//.test(l))
    .join('\n');
  const found = new Set<string>();
  for (const m of code.matchAll(/process\.env(?:\.(NEXT_PUBLIC_\w+)|\[\s*['"`](NEXT_PUBLIC_\w+)['"`]\s*\])/g)) found.add(m[1] ?? m[2]);
  for (const m of code.matchAll(/\{([^{}]*)\}\s*=\s*process\.env\b/g))
    for (const n of m[1].matchAll(/\b(NEXT_PUBLIC_\w+)\b/g)) found.add(n[1]);
  return [...found];
}

const webVars = [...new Set(files.filter(isWebSource).flatMap((f) => publicReads(read(f))))].sort();

const BUILD_RUN = /\b(?:npm\s+run\s+build|next\s+build|yarn\s+(?:run\s+)?build|pnpm\s+(?:run\s+)?build)\b/;

/**
 * For a Dockerfile that builds the web app, the names an ARG or ENV sets before
 * the RUN of the build in the building stage; null when it does not build it.
 */
function webBuildNames(m: DockerModel, context: string): Set<string> | null {
  for (let s = 0; s < m.stages.length; s++) {
    const st = m.stages[s];
    const run = st.ins.findIndex((i) => i.op === 'RUN' && BUILD_RUN.test(i.args));
    if (run < 0) continue;
    const copiesWeb = st.ins.slice(0, run).some((i) => {
      if (i.op !== 'COPY' && i.op !== 'ADD') return false;
      if (/(?:^|\s)--from[=\s]/.test(i.args)) return false;
      const parts = i.args.replace(/(?:^|\s)--[\w-]+(?:=\S+)?/g, ' ').trim().split(/\s+/);
      return parts.slice(0, -1).some((p) => {
        const src = posix.normalize(posix.join(context || '.', p)).replace(/\/+$/, '');
        return src === WEB || src.startsWith(WEB + '/');
      });
    });
    if (!copiesWeb) continue;
    const set = new Set<string>();
    for (const i of st.ins.slice(0, run)) {
      if (i.op === 'ARG') argDecls(i.args).forEach((d) => set.add(d.name));
      if (i.op === 'ENV') envNames(i.args).forEach((n) => set.add(n));
    }
    // ENV carries over from the stages this one is built FROM
    let parent = st.parent;
    const seen = new Set<number>();
    for (;;) {
      const p = m.stages.findIndex((x, k) => k < s && x.name !== null && x.name.toLowerCase() === parent.toLowerCase());
      if (p < 0 || seen.has(p)) break;
      seen.add(p);
      for (const i of m.stages[p].ins) if (i.op === 'ENV') envNames(i.args).forEach((n) => set.add(n));
      parent = m.stages[p].parent;
    }
    return set;
  }
  return null;
}

// ---- relations -----------------------------------------------------------------

interface Item {
  key: string;
  gap: string | null;
}

const passedItems: Item[] = [
  ...builds.flatMap((b) =>
    b.args.map((a) => ({
      key: `passed :: ${b.file} service ${b.service} -> ${b.dockerfile} :: ${a}`,
      gap: passedGap(dockerModel(b.dockerfile), b.dockerfile, a),
    })),
  ),
  ...scriptBuildList.flatMap((b) =>
    b.buildArgs.map((a) => ({
      key: `passed :: ${b.file} -> ${b.dockerfile ?? '(unresolved)'} :: ${a}`,
      gap: b.dockerfile === null ? 'the Dockerfile it builds cannot be resolved' : passedGap(dockerModel(b.dockerfile), b.dockerfile, a),
    })),
  ),
];

const neededItems: Item[] = builds.flatMap((b) => {
  const m = dockerModel(b.dockerfile);
  if (!m) return [];
  return neededArgs(m).map((a) => ({
    key: `needed :: ${b.file} service ${b.service} -> ${b.dockerfile} :: ${a}`,
    gap: b.args.includes(a) ? null : 'the service does not pass it',
  }));
});

const contextOf = (df: string) => builds.find((b) => b.dockerfile === df)?.context.replace(/^\.$/, '') ?? '';
const webDockerfiles = dockerfiles.filter((df) => webBuildNames(dockerModel(df)!, contextOf(df)) !== null);

const webItems: Item[] = webDockerfiles.flatMap((df) => {
  const set = webBuildNames(dockerModel(df)!, contextOf(df))!;
  return webVars.map((v) => ({ key: `web :: ${df} :: ${v}`, gap: set.has(v) ? null : 'no ARG or ENV before the build' }));
});

const allItems = [...passedItems, ...neededItems, ...webItems];

// ---- tests ---------------------------------------------------------------------

describe('parsers', () => {
  it('reads ARG declarations, defaults and uses by scope', () => {
    const m = model(
      'ARG BASE=x\nARG UNUSED_GLOBAL\nFROM ${BASE} AS b\nARG A\nARG B=1\nENV X=$A\nFROM alpine\nARG C\nCOPY . .\nARG D\nRUN true\n',
    );
    const by = Object.fromEntries(m.args.map((a) => [a.name, a]));
    expect(by.BASE).toEqual({ name: 'BASE', hasDefault: true, used: true });
    expect(by.UNUSED_GLOBAL.used).toBe(false);
    expect(by.A).toEqual({ name: 'A', hasDefault: false, used: true });
    expect(by.B.used).toBe(false);
    expect(by.C.used).toBe(true); // a later RUN of the stage sees it
    expect(by.D.used).toBe(true);
    expect(neededArgs(m)).toEqual(['A', 'C', 'D']);
    expect(passedGap(m, 'D', 'NOPE')).toBe('no ARG declares it');
    expect(passedGap(m, 'D', 'B')).toBe('its ARG reaches no instruction');
    expect(passedGap(m, 'D', 'A')).toBeNull();
    expect(neededArgs(model('FROM a\nARG TARGETARCH\nRUN echo $TARGETARCH\n'))).toEqual([]);
  });

  it('reads --build-arg, -f and the context of a docker build', () => {
    expect(parseDockerBuilds('docker build -q --build-arg "A=$X" --build-arg=B -t img -f d/Dockerfile ctx >&2 || fail')).toEqual([
      { buildArgs: ['A', 'B'], file: 'd/Dockerfile', context: 'ctx' },
    ]);
    expect(parseDockerBuilds('"$DOCKER" buildx build --platform linux/amd64 --build-arg C=1 .')).toEqual([
      { buildArgs: ['C'], file: null, context: '.' },
    ]);
  });

  it('follows cd and a variable set to the script directory', () => {
    const text = [
      'HERE="$(cd "$(dirname "$0")" && pwd)"',
      'docker build --build-arg A=1 "$HERE/sub"',
      'cd apps/x',
      'docker build --build-arg B=1 -f Dockerfile .',
      'cd ../y',
      'docker build \\',
      '  --build-arg C=1 .',
    ].join('\n');
    expect(scriptBuilds('tools/s.sh', text).map((b) => [b.dockerfile, b.buildArgs])).toEqual([
      ['tools/sub/Dockerfile', ['A']],
      ['apps/x/Dockerfile', ['B']],
      ['apps/y/Dockerfile', ['C']],
    ]);
  });

  it('reads NEXT_PUBLIC_ variables from process.env, not from comments', () => {
    const src = [
      '// process.env.NEXT_PUBLIC_IN_COMMENT',
      '/* process.env.NEXT_PUBLIC_IN_BLOCK */',
      "const a = process.env.NEXT_PUBLIC_A || 'http://x';",
      "const b = process.env['NEXT_PUBLIC_B'];",
      'const { NEXT_PUBLIC_C, OTHER } = process.env;',
      'const d = process.env.OTHER_D;',
    ].join('\n');
    expect(publicReads(src).sort()).toEqual(['NEXT_PUBLIC_A', 'NEXT_PUBLIC_B', 'NEXT_PUBLIC_C']);
  });

  it('finds the names set before the web build, ENV carried from a parent stage', () => {
    const m = model(
      'FROM node AS base\nENV NEXT_PUBLIC_P=1\nFROM base AS b\nARG NEXT_PUBLIC_A\nCOPY apps/web/ ./\nRUN npm run build\nENV NEXT_PUBLIC_LATE=1\nFROM alpine\nENV NEXT_PUBLIC_RT=1\n',
    );
    expect([...webBuildNames(m, '')!].sort()).toEqual(['NEXT_PUBLIC_A', 'NEXT_PUBLIC_P']);
    expect(webBuildNames(model('FROM node\nCOPY other/ ./\nRUN npm run build\n'), '')).toBeNull();
    expect(webBuildNames(model('FROM node\nCOPY . ./\nRUN npm run build\n'), 'apps/web')).not.toBeNull();
  });
});

describe('build args the compose files and scripts pass are ARGs the Dockerfiles declare and use (gaps listed)', () => {
  it('finds Dockerfiles, compose files and items to check', () => {
    expect(dockerfiles.length).toBeGreaterThanOrEqual(1);
    expect(composeFiles.length).toBeGreaterThanOrEqual(1);
    expect(allItems.length).toBeGreaterThanOrEqual(1);
    expect(existsSync(join(repoRoot, WEB))).toBe(true);
  });

  it('no relation is broken, apart from the listed gaps', () => {
    const found = allItems.filter((i) => i.gap !== null);
    const foundKeys = found.map((i) => i.key);
    const unlisted = found.filter((i) => !(i.key in KNOWN_GAPS)).map((i) => `${i.key} (${i.gap})`);
    const stale = Object.keys(KNOWN_GAPS).filter((k) => !foundKeys.includes(k));
    expect(unlisted, 'build inputs that go nowhere or are missing, and are not listed').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that are no longer gaps; remove them').toEqual([]);
    for (const why of Object.values(KNOWN_GAPS)) expect(why.trim()).not.toBe('');
  });
});
