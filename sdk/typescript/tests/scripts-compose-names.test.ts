import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync, existsSync } from 'fs';
import { join, dirname, posix } from 'path';
import { load } from 'js-yaml';

/**
 * The services, containers and volumes the shell scripts name are ones the compose files define.
 *
 * Walk: every `.sh` file git tracks under scripts/, infrastructure/ and tests/. Each logical line
 * (`\` continuations joined, comment lines left out) is searched for `docker` / `docker-compose`
 * commands, in code and in the text a script prints. Held for them:
 *   (a) a compose file named with -f or --file exists in the tree (relative to the repository
 *       root, to the script's folder, or as the name of a tracked compose file);
 *   (b) a service name given to `docker compose exec | run | logs | up | stop | restart | rm` is a
 *       service of the compose file(s) the command names (docker-compose.yml when it names none);
 *   (c) a literal container name given to `docker exec | logs | inspect | stop | rm` is a
 *       `container_name` of a compose file of the tree, and a literal volume name given to
 *       `docker volume rm | inspect` is a volume a compose file declares, alone or with a project
 *       prefix (`<project>_key`, `<project>-key`), the rule markdown-docker-object-names.test.ts uses.
 * A name built from a variable or a command substitution is left out, and so is a name the same
 * script creates itself (`docker volume create`, `docker run --name`). Files are read only: docker
 * is never run.
 *
 * KNOWN_GAPS lists each name that fails, by script, name and reason. A new failure fails the test,
 * so does a listed entry that no longer fails, and so does a walk that collects no name.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

interface Gap {
  script: string;
  name: string;
  kind: 'compose-file' | 'service' | 'container' | 'volume';
  reason: string;
}

const KNOWN_GAPS: readonly Gap[] = [
];

function tracked(): string[] {
  const out = execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 1 << 26 });
  return out.split('\0').filter((f) => f && !LEFT_OUT_DIR.test(f) && existsSync(join(REPO_ROOT, f)));
}

const ALL = tracked();
const SCRIPTS = ALL.filter((f) => /\.sh$/.test(f) && /^(scripts|infrastructure|tests)\//.test(f)).sort();
const COMPOSE = ALL.filter((f) => /(^|\/)(docker-)?compose([.-][\w-]+)*\.ya?ml$/.test(f));

function expandDefaults(s: string): string {
  return s.replace(/\$\{[A-Za-z_]\w*:?-([^}]*)\}/g, '$1');
}

interface ComposeDoc {
  services: Set<string>;
}
const DOCS = new Map<string, ComposeDoc>();
const CONTAINERS = new Set<string>();
const VOLUME_KEYS: string[] = [];
const VOLUME_NAMES = new Set<string>();
for (const f of COMPOSE) {
  const doc = load(readFileSync(join(REPO_ROOT, f), 'utf8')) as any;
  if (!doc || typeof doc !== 'object') continue;
  DOCS.set(f, { services: new Set(Object.keys(doc.services ?? {})) });
  for (const svc of Object.values<any>(doc.services ?? {})) {
    if (svc && typeof svc.container_name === 'string') CONTAINERS.add(expandDefaults(svc.container_name));
  }
  for (const [key, v] of Object.entries<any>(doc.volumes ?? {})) {
    VOLUME_KEYS.push(key);
    if (v && typeof v.name === 'string') VOLUME_NAMES.add(expandDefaults(v.name));
  }
}

/** Words of one shell line, split into commands at control operators; a redirection ends a command's words. */
function shellCommands(line: string): string[][] {
  const cmds: string[][] = [];
  let words: string[] = [];
  let word = '';
  let inWord = false;
  let quote: string | null = null;
  const endWord = () => {
    if (inWord) words.push(word);
    word = '';
    inWord = false;
  };
  const endCmd = () => {
    endWord();
    if (words.length) cmds.push(words);
    words = [];
  };
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quote) {
      if (c === quote) quote = null;
      else if (c === '\\' && quote === '"' && i + 1 < line.length) word += line[++i];
      else word += c;
      continue;
    }
    if (c === '"' || c === "'") {
      quote = c;
      inWord = true;
    } else if (c === '\\' && i + 1 < line.length) {
      word += line[++i];
      inWord = true;
    } else if (c === '#' && !inWord) break;
    else if (/\s/.test(c)) endWord();
    else if (c === '|' || c === ';' || c === '&' || c === '(' || c === ')') endCmd();
    else if (c === '>' || c === '<') {
      // a redirection: drop a numeric fd word before it, and the target after it
      if (inWord && /^\d+$/.test(word)) {
        word = '';
        inWord = false;
      }
      endWord();
      while (line[i + 1] === '>' || line[i + 1] === '&') i++;
      while (line[i + 1] === ' ') i++;
      while (i + 1 < line.length && !/[\s|;&]/.test(line[i + 1])) i++;
    } else {
      word += c;
      inWord = true;
    }
  }
  endCmd();
  return cmds;
}


function isSkipped(name: string): boolean {
  return !name || /[<>$`{}\[\]*%\\]|\.\.\.|…/.test(name) || !/^[\w][\w.-]*$/.test(name);
}

const COMPOSE_GLOBAL_VALUE = new Set(['-f', '--file', '-p', '--project-name', '--profile', '--env-file', '--project-directory', '--ansi', '--parallel', '--progress']);
const COMPOSE_SUB_VALUE: Record<string, Set<string>> = {
  exec: new Set(['-e', '--env', '-u', '--user', '-w', '--workdir', '--index']),
  run: new Set(['-e', '--env', '-u', '--user', '-w', '--workdir', '-v', '--volume', '-p', '--publish', '--name', '--entrypoint', '-l', '--label', '--cap-add', '--cap-drop', '--pull']),
  logs: new Set(['-n', '--tail', '--since', '--until', '--index']),
  up: new Set(['--scale', '-t', '--timeout', '--wait-timeout', '--attach', '--no-attach', '--exit-code-from', '--pull', '--abort-on-container-exit-code']),
  stop: new Set(['-t', '--timeout']),
  restart: new Set(['-t', '--timeout']),
  rm: new Set([]),
};
const DOCKER_VALUE: Record<string, Set<string>> = {
  exec: new Set(['-e', '-u', '-w', '--env', '--user', '--workdir', '--env-file', '--detach-keys']),
  logs: new Set(['-n', '--tail', '--since', '--until']),
  inspect: new Set(['-f', '--format', '--type']),
  stop: new Set(['-t', '--time', '-s', '--signal']),
  rm: new Set([]),
};

interface Use {
  script: string;
  kind: 'compose-file' | 'service' | 'container' | 'volume';
  name: string;
  /** For a service: the compose files the command names. */
  files?: string[];
}

function logicalLines(text: string): string[] {
  const lines = text.split(/\r?\n/);
  const out: string[] = [];
  for (let n = 0; n < lines.length; n++) {
    let joined = lines[n];
    while (/\\\s*$/.test(joined) && n + 1 < lines.length) joined = joined.replace(/\\\s*$/, ' ') + lines[++n];
    if (!/^\s*#/.test(joined)) out.push(joined);
  }
  return out;
}

/** The text after each `docker` command word, cut where a printed string's quote closes. */
function dockerSegments(line: string): string[][] {
  const out: string[][] = [];
  const re = /(?<![\w./$-])docker(-compose)?(?=\s)/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(line))) {
    let rest = line.slice(m.index);
    const nl = rest.indexOf('\\n');
    if (nl >= 0) rest = rest.slice(0, nl);
    const q = /[\w%)]["']/.exec(rest);
    if (q) rest = rest.slice(0, q.index + 1);
    for (const w of shellCommands(rest)) if (w[0] === m[0]) out.push(m[1] ? ['docker', 'compose', ...w.slice(1)] : w);
  }
  return out;
}

function analyse(script: string, text: string): { uses: Use[]; created: Set<string> } {
  const uses: Use[] = [];
  const created = new Set<string>();
  for (const line of logicalLines(text)) {
    for (const words of dockerSegments(line)) {
      let i = 1;
      while (i < words.length && words[i].startsWith('-')) i++;
      const sub = words[i];
      if (sub === 'compose') {
        const files: string[] = [];
        let j = i + 1;
        let unknownFile = false;
        while (j < words.length && words[j].startsWith('-')) {
          const w = words[j];
          if (w === '-f' || w === '--file') {
            const v = words[j + 1] ?? '';
            if (isSkipped(v.replace(/[/]/g, '_'))) unknownFile = true;
            else files.push(v);
            uses.push({ script, kind: 'compose-file', name: v });
            j += 2;
          } else if (w.startsWith('--file=')) {
            files.push(w.slice(7));
            uses.push({ script, kind: 'compose-file', name: w.slice(7) });
            j++;
          } else j += COMPOSE_GLOBAL_VALUE.has(w) ? 2 : 1;
        }
        const cs = words[j];
        if (!cs || !(cs in COMPOSE_SUB_VALUE)) continue;
        const valueOpts = COMPOSE_SUB_VALUE[cs];
        const pos: string[] = [];
        for (let k = j + 1; k < words.length; k++) {
          const w = words[k];
          if (w.startsWith('-') && w.length > 1) {
            if (valueOpts.has(w)) k++;
            continue;
          }
          pos.push(w);
          if (cs === 'exec' || cs === 'run') break;
        }
        if (unknownFile) continue;
        for (const p of pos) uses.push({ script, kind: 'service', name: p, files: files.length ? files : ['docker-compose.yml'] });
        continue;
      }
      if (sub === 'volume') {
        const vs = words[i + 1];
        for (const w of words.slice(i + 2)) {
          if (w.startsWith('-')) continue;
          if (vs === 'create') created.add(w);
          else if (vs === 'rm' || vs === 'inspect') uses.push({ script, kind: 'volume', name: w });
        }
        continue;
      }
      if (sub === 'run' || sub === 'create') {
        for (let j = i + 1; j < words.length; j++) {
          if (words[j] === '--name' && words[j + 1]) created.add(words[j + 1]);
          else if (words[j].startsWith('--name=')) created.add(words[j].slice(7));
        }
        continue;
      }
      if (sub && sub in DOCKER_VALUE) {
        const valueOpts = DOCKER_VALUE[sub];
        for (let j = i + 1; j < words.length; j++) {
          const w = words[j];
          if (w.startsWith('-') && w.length > 1) {
            if (valueOpts.has(w)) j++;
            continue;
          }
          uses.push({ script, kind: 'container', name: w });
          if (sub === 'exec' || sub === 'logs') break;
        }
      }
    }
  }
  return { uses, created };
}

function composeFileExists(script: string, name: string): boolean {
  const n = posix.normalize(name);
  if (ALL.includes(n)) return true;
  if (ALL.includes(posix.normalize(posix.join(dirname(script), name)))) return true;
  return !n.includes('/') && COMPOSE.some((c) => c.endsWith(`/${n}`));
}

function resolveFiles(script: string, name: string): ComposeDoc[] {
  const n = posix.normalize(name);
  const cands = [n, posix.normalize(posix.join(dirname(script), name))];
  if (!n.includes('/')) cands.push(...COMPOSE.filter((c) => c.endsWith(`/${n}`)));
  return cands.filter((c) => DOCS.has(c)).map((c) => DOCS.get(c)!);
}

function findFailures(): { failures: Use[]; total: number } {
  const failures: Use[] = [];
  let total = 0;
  for (const script of SCRIPTS) {
    const { uses, created } = analyse(script, readFileSync(join(REPO_ROOT, script), 'utf8'));
    const seen = new Set<string>();
    for (const u of uses) {
      if (u.kind === 'compose-file') {
        if (isSkipped(u.name.replace(/[/]/g, '_'))) continue;
      } else if (isSkipped(u.name) || created.has(u.name)) continue;
      const id = `${u.kind} ${u.name} ${(u.files ?? []).join(',')}`;
      if (seen.has(id)) continue;
      seen.add(id);
      total++;
      let ok: boolean;
      if (u.kind === 'compose-file') ok = composeFileExists(script, u.name);
      else if (u.kind === 'service') {
        const docs = u.files!.flatMap((f) => resolveFiles(script, f));
        // an absent file is reported by its own entry; only judge the services of files that exist
        ok = docs.length === 0 || docs.some((d) => d.services.has(u.name));
      } else if (u.kind === 'container') ok = CONTAINERS.has(u.name);
      else ok = VOLUME_NAMES.has(u.name) || VOLUME_KEYS.some((k) => u.name === k || u.name.endsWith(`_${k}`) || u.name.endsWith(`-${k}`));
      if (!ok) failures.push(u);
    }
  }
  return { failures, total };
}

const key = (g: { script: string; kind: string; name: string }) => `${g.script} ${g.kind} ${g.name}`;

describe('services, containers and volumes the shell scripts name', () => {
  const { failures, total } = findFailures();

  it('walks the tracked scripts and collects names', () => {
    expect(SCRIPTS.length).toBeGreaterThan(0);
    expect(total).toBeGreaterThan(0);
  });

  it('every failing name is listed in KNOWN_GAPS', () => {
    const known = new Set(KNOWN_GAPS.map(key));
    expect(failures.map(key).filter((k) => !known.has(k))).toEqual([]);
  });

  it('every KNOWN_GAPS entry still fails', () => {
    const now = new Set(failures.map(key));
    expect(KNOWN_GAPS.map(key).filter((k) => !now.has(k))).toEqual([]);
  });

  it('every KNOWN_GAPS entry gives a reason', () => {
    expect(KNOWN_GAPS.filter((g) => !g.reason.trim())).toEqual([]);
  });
});
