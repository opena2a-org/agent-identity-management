import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every `npm run <script>`, lifecycle call that needs a script (`npm test`,
 * `npm start`), `yarn` or `pnpm` run of a named script, `turbo run <task>` and
 * `make <target>` the repository's own files make is a script a tracked
 * package.json defines, or a target a tracked Makefile defines.
 *
 * A call to a script that was renamed or removed breaks an image build, the
 * quick start or a contributor's first run. The sibling test
 * docs-make-npm-targets.test.ts holds the same for the Markdown; this one holds
 * the calls the files themselves make.
 *
 * Read, without changing them (tracked files only, node_modules left out):
 *   - shell scripts (`*.sh`) under scripts/, tests/scripts/ and
 *     infrastructure/scripts/, test data under a `testdata` directory left out;
 *   - every Makefile (recipe lines only);
 *   - the `scripts` of every package.json, and turbo.json;
 *   - the Dockerfiles under infrastructure/docker (`RUN`, `CMD`, `ENTRYPOINT`);
 *   - the docker-compose*.yml files at the root (`command`, `entrypoint`,
 *     healthcheck `test` and the lines of their block scalars).
 *
 * A line is cut into commands at `&&`, `||`, `;`, `|`, `(` and `)`, a `#`
 * comment is dropped, and heredoc bodies are skipped. A command is a call when
 * npm, yarn, pnpm, turbo (also after npx) or make stands first in it, after
 * `VAR=value`, `sudo`, `exec`, `then`, `do` and the like.
 *
 * The rule for which manifest counts is that of the Markdown test: a call whose
 * directory is known (`cd dir` earlier in the file or line, `-C`, `--prefix`,
 * or the directory of the package.json the script is in) is checked against
 * that directory's package.json or Makefile alone; a call whose directory is
 * not known may be answered by any tracked one. `turbo run` is answered by a
 * script of any tracked package.json. A name built from a shell or make
 * variable is not judged.
 *
 * Files are read only; nothing is run, no network, Docker or make is needed.
 * Calls with no definition are listed in KNOWN_GAPS; the test fails on one that
 * is not listed and on a listed one that is no longer a gap.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');

interface Gap {
  /** The file, relative to the repository's root. */
  file: string;
  /** The line (1-based) the call starts on. */
  line: number;
  /** What is undefined: `make <target>` or `npm run <script>`. */
  item: string;
  /** Why, in one line. */
  reason: string;
}

/** Calls with no definition today. */
const KNOWN_GAPS: readonly Gap[] = [
  {
    file: 'tests/Makefile',
    line: 84,
    item: 'npm run coverage',
    reason: 'the coverage-typescript recipe runs `npm run coverage`, but sdk/typescript/package.json has no coverage script',
  },
];

// ---------------------------------------------------------------- the repository

interface Repo {
  files: string[];
  read: (path: string) => string | null;
}

function realRepo(): Repo {
  const files = execFileSync('git', ['ls-files', '-z', '--cached'], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(REPO_ROOT, p)));
  return {
    files,
    read: (path) => {
      const full = join(REPO_ROOT, path);
      return existsSync(full) ? readFileSync(full, 'utf8') : null;
    },
  };
}

const inNodeModules = (path: string) => path.split('/').includes('node_modules');
const MAKEFILE_NAMES = ['GNUmakefile', 'makefile', 'Makefile'];

function makeTargets(text: string): Set<string> {
  const targets = new Set<string>();
  for (const line of text.replace(/\\\r?\n/g, ' ').split(/\r?\n/)) {
    if (line.startsWith('\t')) continue;
    const rule = /^([^\s:#=][^:#=]*?)\s*::?(?!=)/.exec(line);
    if (!rule) continue;
    if (/^\s*(ifn?eq|ifn?def|else|endif|include|-include|define|endef|export|override)\b/.test(line)) continue;
    for (const target of rule[1].trim().split(/\s+/)) {
      if (target.startsWith('.') || target.includes('%') || target.includes('$')) continue;
      targets.add(target);
    }
  }
  return targets;
}

function npmScripts(text: string): Set<string> {
  const parsed = JSON.parse(text) as { scripts?: Record<string, unknown> };
  return new Set(Object.keys(parsed.scripts ?? {}));
}

interface Definitions {
  makefiles: Map<string, Set<string>>;
  /** By directory ('' for the root). */
  packages: Map<string, Set<string>>;
  dirs: Set<string>;
}

function dirOf(path: string): string {
  const d = posix.dirname(path);
  return d === '.' ? '' : d;
}
const under = (dir: string, name: string) => (dir === '' ? name : `${dir}/${name}`);

function definitionsOf(repo: Repo): Definitions {
  const makefiles = new Map<string, Set<string>>();
  const packages = new Map<string, Set<string>>();
  const dirs = new Set<string>(['']);
  for (const file of repo.files) {
    for (let d = posix.dirname(file); d !== '.' && !dirs.has(d); d = posix.dirname(d)) dirs.add(d);
    if (inNodeModules(file)) continue;
    const name = posix.basename(file);
    if (MAKEFILE_NAMES.includes(name)) {
      const text = repo.read(file);
      if (text !== null) makefiles.set(file, makeTargets(text));
    } else if (name === 'package.json') {
      const text = repo.read(file);
      if (text !== null) packages.set(dirOf(file), npmScripts(text));
    }
  }
  return { makefiles, packages, dirs };
}

function makefileIn(defs: Definitions, dir: string): string | null {
  for (const name of MAKEFILE_NAMES) if (defs.makefiles.has(under(dir, name))) return under(dir, name);
  return null;
}

// ---------------------------------------------------------------- shell

type Dir = string | null;

function splitShell(text: string): { written: string; words: string[] }[] {
  const commands: { written: string; words: string[] }[] = [];
  let words: string[] = [];
  let word: string | null = null;
  let written = '';
  const endWord = () => {
    if (word !== null) words.push(word);
    word = null;
  };
  const endCommand = () => {
    endWord();
    if (words.length > 0) commands.push({ written: written.trim().replace(/\s+/g, ' '), words });
    words = [];
    written = '';
  };
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c === "'" || c === '"') {
      const end = text.indexOf(c, i + 1);
      const stop = end < 0 ? text.length : end;
      word = (word ?? '') + text.slice(i + 1, stop);
      written += text.slice(i, stop + 1);
      i = stop + 1;
    } else if (c === '\\' && i + 1 < text.length) {
      word = (word ?? '') + text[i + 1];
      written += text.slice(i, i + 2);
      i += 2;
    } else if (/\s/.test(c)) {
      endWord();
      written += c;
      i += 1;
    } else if (c === '#' && word === null) {
      break;
    } else if (c === ';' || c === '|' || c === '(' || c === ')' || c === '`' || (c === '&' && text[i + 1] === '&')) {
      endCommand();
      i += (c === '|' || c === '&') && text[i + 1] === c ? 2 : 1;
    } else {
      word = (word ?? '') + c;
      written += c;
      i += 1;
    }
  }
  endCommand();
  return commands;
}

/** A word that is a variable or other expression rather than a name. */
const isPlaceholder = (word: string) => !/^[A-Za-z0-9_][A-Za-z0-9_.:/@+-]*$/.test(word);

function resolveDir(from: Dir, path: string, dirs: Set<string>): Dir {
  if (path === '' || isPlaceholder(path.replace(/\/+$/, '') || '.') || path.startsWith('/') || path.startsWith('~')) return null;
  const bases = from === null || from === '' ? [''] : [from, ''];
  for (const base of bases) {
    const joined = posix.normalize(posix.join(base, path)).replace(/\/+$/, '');
    const dir = joined === '.' ? '' : joined;
    if (dir === '..' || dir.startsWith('../')) continue;
    if (dirs.has(dir)) return dir;
  }
  return null;
}

/** One call to a script or target. */
interface Call {
  file: string;
  line: number;
  kind: 'make' | 'npm' | 'turbo';
  name: string;
  dir: Dir;
  makefile: string | null;
  written: string;
}

function makeCommand(args: string[], cwd: Dir, dirs: Set<string>): { dir: Dir; makefile: string | null; targets: string[] } {
  let dir = cwd;
  let file: string | null = null;
  const targets: string[] = [];
  const takesValue = new Set(['-C', '--directory', '-f', '--file', '--makefile', '-o', '--old-file', '-W', '--what-if', '-I', '--include-dir']);
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    let flag: string | null = null;
    let value: string | null = null;
    if (/^--[^=]+=/.test(a)) {
      flag = a.slice(0, a.indexOf('='));
      value = a.slice(a.indexOf('=') + 1);
    } else if (takesValue.has(a)) {
      flag = a;
      value = args[i + 1] ?? null;
      i += 1;
    } else if (/^-[CfoWI]./.test(a)) {
      flag = a.slice(0, 2);
      value = a.slice(2);
    } else if (a === '-j' || a === '-l' || a === '--jobs' || a === '--load-average') {
      if (/^\d+(\.\d+)?$/.test(args[i + 1] ?? '')) i += 1;
      continue;
    } else if (a.startsWith('-')) {
      continue;
    } else if (/^[A-Za-z_][A-Za-z0-9_]*\+?:?=/.test(a)) {
      continue;
    } else {
      if (!isPlaceholder(a)) targets.push(a);
      continue;
    }
    if (value === null) continue;
    if (flag === '-C' || flag === '--directory') dir = resolveDir(dir, value, dirs);
    if (flag === '-f' || flag === '--file' || flag === '--makefile') file = value;
  }
  let makefile: string | null = null;
  if (file !== null && !isPlaceholder(file) && !file.startsWith('/')) {
    const joined = posix.normalize(posix.join(dir ?? '', file));
    if (!joined.startsWith('../')) makefile = joined;
  }
  return { dir, makefile, targets };
}

/** The scripts one npm, yarn or pnpm command runs. */
function packageCommand(tool: string, args: string[], cwd: Dir, dirs: Set<string>): { dir: Dir; script: string | null } {
  let dir = cwd;
  const words: string[] = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') break;
    if (a === '--prefix' || a === '-C' || a === '--cwd' || a === '--dir') {
      dir = args[i + 1] === undefined ? null : resolveDir(dir, args[i + 1], dirs);
      i += 1;
    } else if (/^--(prefix|cwd|dir)=/.test(a)) {
      dir = resolveDir(dir, a.slice(a.indexOf('=') + 1), dirs);
    } else if (a === '--workspace' || a === '-w' || a === '--filter' || a === '-F') {
      dir = null;
      i += 1;
    } else if (/^--(workspace|filter)=/.test(a) || a === '--workspaces' || a === '-ws' || a === '-r' || a === '--recursive') {
      dir = null;
    } else if (!a.startsWith('-')) {
      words.push(a);
    }
  }
  const [command, script] = words;
  if (command === 'test' || command === 't' || command === 'tst') return { dir, script: 'test' };
  if (command === 'start') return { dir, script: 'start' };
  if ((command === 'run' || (tool !== 'npm' && command === 'run-script')) && script !== undefined && !isPlaceholder(script)) return { dir, script };
  if (command === 'run-script' && script !== undefined && !isPlaceholder(script)) return { dir, script };
  return { dir, script: null };
}

const LEADING = new Set(['sudo', 'exec', 'then', 'do', 'else', 'if', 'elif', 'while', 'until', '!', '{', 'time', 'nohup', 'command', 'env', 'npx', 'RUN']);

/** The calls on the logical lines of a text; `style` says how the lines are cut. */
function callsIn(file: string, text: string, style: 'shell' | 'makefile' | 'dockerfile' | 'compose' | 'script', dirs: Set<string>, startDir: Dir): Call[] {
  const found: Call[] = [];
  const raw = text.split(/\r?\n/);
  let cwd: Dir = startDir;
  let heredoc: string | null = null;
  let workdir: Dir = null;
  for (let n = 0; n < raw.length; n += 1) {
    const startLine = n + 1;
    let line = raw[n];
    if (heredoc !== null) {
      if (line.trim() === heredoc) heredoc = null;
      continue;
    }
    if (style === 'makefile') {
      if (!line.startsWith('\t')) continue;
    }
    // join continuations
    while (/\\\s*$/.test(line) && n + 1 < raw.length) {
      line = line.replace(/\\\s*$/, ' ') + raw[n + 1].replace(/^\s*#.*$/, '');
      n += 1;
    }
    const doc = /<<-?\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)\1/.exec(line);
    if (doc) heredoc = doc[2];
    let body = line;
    if (style === 'makefile') {
      body = line.replace(/^\t[@+\-\s]*/, '').replace(/\$[({]MAKE[)}]/g, 'make').replace(/\$\$/g, '$');
      cwd = null;
    } else if (style === 'dockerfile') {
      const m = /^\s*(RUN|CMD|ENTRYPOINT|WORKDIR)\s+(.*)$/i.exec(line);
      if (!m) continue;
      const rest = m[2].trim();
      if (m[1].toUpperCase() === 'WORKDIR') {
        workdir = resolveDir(null, rest.replace(/^\/+/, ''), dirs);
        continue;
      }
      cwd = workdir;
      body = rest.replace(/^(--[^\s]+\s+)+/, '');
      if (body.startsWith('[')) {
        try {
          body = (JSON.parse(body) as string[]).join(' ');
        } catch {
          // not JSON: read as shell
        }
      }
    } else if (style === 'compose') {
      if (/^\s*#/.test(line)) continue;
      body = line.replace(/^\s*-\s+/, '').replace(/^\s*(command|entrypoint|test)\s*:\s*/, '');
      if (body.startsWith('[')) {
        try {
          body = (JSON.parse(body) as string[]).filter((w) => w !== 'CMD' && w !== 'CMD-SHELL').join(' ');
        } catch {
          // read as text
        }
      }
      cwd = null;
    }
    for (const { written, words } of splitShell(body)) {
      let at = 0;
      while (at < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[at]) || LEADING.has(words[at]))) at += 1;
      const command = words[at];
      const args = words.slice(at + 1);
      if (command === 'cd') {
        cwd = resolveDir(cwd, args[0] ?? '', dirs);
      } else if (command === 'make' || command === '$(MAKE)' || command === '${MAKE}') {
        const { dir, makefile, targets } = makeCommand(args, cwd, dirs);
        for (const name of targets) found.push({ file, line: startLine, kind: 'make', name, dir, makefile, written });
      } else if (command === 'npm' || command === 'yarn' || command === 'pnpm') {
        const { dir, script } = packageCommand(command, args, cwd, dirs);
        if (script !== null) found.push({ file, line: startLine, kind: 'npm', name: script, dir, makefile: null, written });
      } else if (command === 'turbo' && args[0] === 'run') {
        for (const a of args.slice(1)) {
          if (a.startsWith('-')) break;
          if (!isPlaceholder(a)) found.push({ file, line: startLine, kind: 'turbo', name: a, dir: null, makefile: null, written });
        }
      }
    }
  }
  return found;
}

/** The calls the scripts of a package.json make. */
function packageCalls(file: string, text: string, dirs: Set<string>): Call[] {
  const parsed = JSON.parse(text) as { scripts?: Record<string, unknown> };
  const found: Call[] = [];
  const dir = dirOf(file);
  for (const [name, value] of Object.entries(parsed.scripts ?? {})) {
    if (typeof value !== 'string') continue;
    for (const c of callsIn(file, value, 'script', dirs, dir)) {
      found.push({ ...c, line: lineOfScript(text, name) });
    }
  }
  return found;
}

function lineOfScript(text: string, name: string): number {
  const lines = text.split(/\r?\n/);
  const i = lines.findIndex((l) => l.includes(`"${name}"`) && /"\s*:\s*"/.test(l));
  return i < 0 ? 1 : i + 1;
}

// ---------------------------------------------------------------- the files read

function filesRead(files: string[]): { path: string; style: 'script' | 'makefile' | 'dockerfile' | 'compose' | 'package' | 'turbo' }[] {
  const out: { path: string; style: 'script' | 'makefile' | 'dockerfile' | 'compose' | 'package' | 'turbo' }[] = [];
  for (const f of [...files].sort()) {
    if (inNodeModules(f)) continue;
    const base = posix.basename(f);
    if (/^(scripts|tests\/scripts|infrastructure\/scripts)\//.test(f) && f.endsWith('.sh') && !f.split('/').includes('testdata')) out.push({ path: f, style: 'script' });
    else if (MAKEFILE_NAMES.includes(base)) out.push({ path: f, style: 'makefile' });
    else if (base === 'package.json') out.push({ path: f, style: 'package' });
    else if (f === 'turbo.json') out.push({ path: f, style: 'turbo' });
    else if (/^infrastructure\/docker\/Dockerfile[^/]*$/.test(f)) out.push({ path: f, style: 'dockerfile' });
    else if (/^docker-compose[^/]*\.ya?ml$/.test(f)) out.push({ path: f, style: 'compose' });
  }
  return out;
}

function allCalls(repo: Repo, defs: Definitions): Call[] {
  const found: Call[] = [];
  for (const { path, style } of filesRead(repo.files)) {
    const text = repo.read(path);
    if (text === null) continue;
    if (style === 'package') found.push(...packageCalls(path, text, defs.dirs));
    else if (style === 'turbo') found.push(...callsIn(path, text.replace(/[",]/g, ' '), 'script', defs.dirs, null));
    else if (style === 'makefile') found.push(...callsIn(path, text, 'makefile', defs.dirs, null).map((c) => ({ ...c, dir: c.kind === 'make' && c.dir === null ? dirOf(path) : c.dir })));
    else found.push(...callsIn(path, text, style, defs.dirs, null));
  }
  return found;
}

// ---------------------------------------------------------------- the check

const itemOf = (c: Call) => (c.kind === 'make' ? `make ${c.name}` : c.kind === 'turbo' ? `turbo run ${c.name}` : `npm run ${c.name}`);

function undefinedReason(c: Call, defs: Definitions): string | null {
  if (c.kind === 'make') {
    const path = c.makefile ?? (c.dir === null ? null : makefileIn(defs, c.dir));
    if (path !== null) {
      const targets = defs.makefiles.get(path);
      if (targets === undefined) return `the repository tracks no Makefile ${path}`;
      return targets.has(c.name) ? null : `${path} defines no target ${c.name}`;
    }
    if (c.dir !== null) return `the repository tracks no Makefile in ${c.dir || 'its root'}`;
    return [...defs.makefiles.values()].some((t) => t.has(c.name)) ? null : `no tracked Makefile defines a target ${c.name}`;
  }
  if (c.kind === 'npm' && c.dir !== null) {
    const scripts = defs.packages.get(c.dir);
    const where = c.dir === '' ? 'package.json' : `${c.dir}/package.json`;
    if (scripts === undefined) return `the repository tracks no ${where}`;
    return scripts.has(c.name) ? null : `${where} defines no script ${c.name}`;
  }
  return [...defs.packages.values()].some((s) => s.has(c.name)) ? null : `no tracked package.json defines a script ${c.name}`;
}

function gapsOf(found: Call[], defs: Definitions): (Gap & { written: string })[] {
  const out: (Gap & { written: string })[] = [];
  for (const c of found) {
    const reason = undefinedReason(c, defs);
    if (reason !== null) out.push({ file: c.file, line: c.line, item: itemOf(c), reason, written: c.written });
  }
  return out;
}

function compareWithListed(found: (Gap & { written?: string })[], listed: readonly Gap[]): { unlisted: string[]; mended: string[] } {
  const same = (a: Gap, b: Gap) => a.file === b.file && a.line === b.line && a.item === b.item;
  return {
    unlisted: found.filter((g) => !listed.some((l) => same(l, g))).map((g) => `${g.file}:${g.line}: \`${g.written ?? g.item}\`: ${g.reason}`),
    mended: listed
      .filter((l) => !found.some((g) => same(l, g)))
      .map((l) => `${l.file}:${l.line}: ${l.item} is listed in KNOWN_GAPS (${l.reason}) but is no longer a gap there; remove it`),
  };
}

// ---------------------------------------------------------------- tests

function sampleRepo(files: Record<string, string>): Repo {
  return { files: Object.keys(files), read: (p) => files[p] ?? null };
}

describe('npm scripts and make targets the repository files call', () => {
  it('finds the calls in each kind of file and judges them', () => {
    const repo = sampleRepo({
      'package.json': JSON.stringify({ scripts: { build: 'turbo run build', lint: 'npm run nope && turbo run gone', test: 'x' } }),
      'sub/package.json': JSON.stringify({ scripts: { dev: 'x' } }),
      'Makefile': 'all:\n\tmake other\n\t$(MAKE) missing\nother:\n\techo make nothing\n',
      'scripts/a.sh': 'cd sub\nnpm run dev\nnpm run "$X"\ncat <<EOF\nnpm run inside\nEOF\nif npm test; then yarn run build; fi\n',
      'infrastructure/docker/Dockerfile.x': 'WORKDIR /app\nRUN --mount=x npm ci && npm run build\nCMD ["npm","start"]\n',
      'docker-compose.yml': 'services:\n  a:\n    command: npm run dev\n',
    });
    const defs = definitionsOf(repo);
    const calls = allCalls(repo, defs);
    const shown = calls.map((c) => `${c.file}:${itemOf(c)}@${c.dir ?? '*'}`);
    expect(shown).toContain('scripts/a.sh:npm run dev@sub');
    expect(shown).not.toContain('scripts/a.sh:npm run inside@sub');
    expect(shown).toContain('scripts/a.sh:npm run test@sub');
    expect(shown.some((s) => s.includes('$X'))).toBe(false);
    expect(shown).toContain('infrastructure/docker/Dockerfile.x:npm run start@*');
    expect(shown).toContain('docker-compose.yml:npm run dev@*');
    expect(gapsOf(calls, defs).map((g) => `${g.file}:${g.item}`).sort()).toEqual(
      ['Makefile:make missing', 'package.json:npm run nope', 'package.json:turbo run gone', 'scripts/a.sh:npm run test', 'scripts/a.sh:npm run build', 'infrastructure/docker/Dockerfile.x:npm run start'].sort(),
    );
  });

  it('calls only scripts and targets the repository defines, apart from the listed gaps', () => {
    const repo = realRepo();
    const defs = definitionsOf(repo);
    const calls = allCalls(repo, defs);
    expect(calls.length).toBeGreaterThan(0);
    const { unlisted, mended } = compareWithListed(gapsOf(calls, defs), KNOWN_GAPS);
    expect(unlisted, `calls with no definition behind them:\n${unlisted.join('\n')}`).toEqual([]);
    expect(mended, mended.join('\n')).toEqual([]);
  });
});
