import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync, existsSync } from 'fs';
import { join } from 'path';
import { load } from 'js-yaml';

/**
 * The container and volume names the Markdown's plain `docker` commands use are names the
 * repository's compose files define.
 *
 * Walk: every tracked Markdown file (the union of the scopes the other Markdown tests walk:
 * README.md and docs/, the root, tests/ and apps/, examples, SDK and infrastructure pages),
 * node_modules and build output left out. Shell code blocks (bash, sh, shell, zsh, console or
 * untagged; a `$ ` prompt and `\` continuations are read) and inline code are read.
 *
 * Collected:
 *   (a) the container names of `docker logs | exec | restart | stop | start | inspect | rm | kill
 *       | cp` (also as `docker container <sub>`), and
 *   (b) the volume names of `docker volume rm | inspect`.
 * A name that is a placeholder (`<name>`, `NAME`-style words in angle brackets, `...`) or holds a
 * shell variable (`$X`, `${X}`) is skipped.
 *
 * Defined: a container name is defined when some compose file of the repository sets it as
 * `container_name` (a `${VAR:-default}` counts as its default), or when a `docker run --name`
 * (or `docker create --name`) in the same Markdown file creates it. A volume name is defined when
 * a compose file declares it by its explicit `name` or as a top-level `volumes:` key, alone or with
 * a project prefix (`<project>_key`, `<project>-key`) as Compose writes it.
 *
 * KNOWN_GAPS lists each name nothing defines, by file, line and name. A new gap fails the test, so
 * does a listed gap that is no longer a mismatch, and so does a walk that collects no name. Files
 * are read only: docker is never run.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;
const SHELL_TAGS = new Set(['', 'bash', 'sh', 'shell', 'zsh', 'console']);

interface Gap {
  file: string;
  line: number;
  name: string;
  kind: 'container' | 'volume';
  note?: string;
}

const KNOWN_GAPS: readonly Gap[] = [
];

type Use = { file: string; line: number; name: string; kind: 'container' | 'volume' };

const CONTAINER_SUBS = new Set(['logs', 'exec', 'restart', 'stop', 'start', 'inspect', 'rm', 'kill', 'cp']);
/** Options that take a separate value, per subcommand. */
const VALUE_OPTS: Record<string, Set<string>> = {
  logs: new Set(['-n', '--tail', '--since', '--until']),
  exec: new Set(['-e', '-u', '-w', '--env', '--user', '--workdir', '--env-file', '--detach-keys']),
  restart: new Set(['-t', '--time', '-s', '--signal']),
  stop: new Set(['-t', '--time', '-s', '--signal']),
  start: new Set(['--detach-keys']),
  inspect: new Set(['-f', '--format', '--type']),
  rm: new Set([]),
  kill: new Set(['-s', '--signal']),
  cp: new Set([]),
};

function trackedMarkdown(): string[] {
  const out = execFileSync('git', ['ls-files', '-z', '--', '*.md'], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 1 << 26 });
  return out.split('\0').filter((f) => f && !LEFT_OUT_DIR.test(f) && existsSync(join(REPO_ROOT, f))).sort();
}

function trackedCompose(): string[] {
  const out = execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 1 << 26 });
  return out.split('\0').filter((f) => /(^|\/)(docker-)?compose([.-][\w-]+)*\.ya?ml$/.test(f) && !LEFT_OUT_DIR.test(f));
}

function expandDefaults(s: string): string {
  return s.replace(/\$\{[A-Za-z_]\w*:?-([^}]*)\}/g, '$1');
}

function composeNames(): { containers: Set<string>; volumeKeys: string[]; volumeNames: Set<string> } {
  const containers = new Set<string>();
  const volumeKeys: string[] = [];
  const volumeNames = new Set<string>();
  for (const f of trackedCompose()) {
    const doc = load(readFileSync(join(REPO_ROOT, f), 'utf8')) as any;
    if (!doc || typeof doc !== 'object') continue;
    for (const svc of Object.values<any>(doc.services ?? {})) {
      if (svc && typeof svc.container_name === 'string') containers.add(expandDefaults(svc.container_name));
    }
    for (const [key, v] of Object.entries<any>(doc.volumes ?? {})) {
      volumeKeys.push(key);
      if (v && typeof v.name === 'string') volumeNames.add(expandDefaults(v.name));
    }
  }
  return { containers, volumeKeys, volumeNames };
}

/** Words of one shell line, split into commands at control operators; a redirection ends a command's words. */
export function shellCommands(line: string): string[][] {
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
  return !name || /[<>$`{}\[\]*]|\.\.\.|…/.test(name) || !/^[\w][\w.-]*$/.test(name);
}

function dockerUses(words: string[], created: Set<string>): { kind: 'container' | 'volume'; name: string }[] {
  const out: { kind: 'container' | 'volume'; name: string }[] = [];
  let i = words.indexOf('docker');
  if (i < 0) return out;
  i++;
  while (i < words.length && words[i].startsWith('-')) i++;
  let sub = words[i];
  if (sub === 'container') sub = words[++i];
  else if (sub === 'volume') {
    const vs = words[i + 1];
    if (vs === 'rm' || vs === 'inspect') {
      for (const w of words.slice(i + 2)) {
        if (w.startsWith('-')) continue;
        out.push({ kind: 'volume', name: w });
      }
    }
    return out;
  }
  if (sub === 'run' || sub === 'create') {
    for (let j = i + 1; j < words.length; j++) {
      if (words[j] === '--name' && words[j + 1]) created.add(words[j + 1]);
      else if (words[j].startsWith('--name=')) created.add(words[j].slice(7));
    }
    return out;
  }
  if (!sub || !CONTAINER_SUBS.has(sub)) return out;
  const valueOpts = VALUE_OPTS[sub];
  const pos: string[] = [];
  for (let j = i + 1; j < words.length; j++) {
    const w = words[j];
    if (w.startsWith('-') && w.length > 1) {
      if (valueOpts.has(w)) j++;
      continue;
    }
    pos.push(w);
    if (sub === 'logs' || sub === 'exec') break; // the rest is a command, or nothing
  }
  if (sub === 'cp') {
    for (const p of pos) {
      const m = /^([^:/.][^:/]*):/.exec(p);
      if (m) out.push({ kind: 'container', name: m[1] });
    }
  } else {
    for (const p of pos) out.push({ kind: 'container', name: p });
  }
  return out;
}

function collect(file: string, text: string): { uses: Use[]; created: Set<string> } {
  const uses: Use[] = [];
  const created = new Set<string>();
  const lines = text.split(/\r?\n/);
  const handle = (cmdText: string, line: number) => {
    for (const w of shellCommands(cmdText.replace(/^\s*\$\s+/, ''))) {
      for (const u of dockerUses(w, created)) uses.push({ file, line, ...u });
    }
  };
  let fence: { ch: string; len: number; tag: string } | null = null;
  for (let n = 0; n < lines.length; n++) {
    const line = lines[n];
    const f = /^\s*(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(line);
    if (fence === null) {
      if (f) {
        fence = { ch: f[1][0], len: f[1].length, tag: f[2].toLowerCase() };
        continue;
      }
      for (const m of line.matchAll(/(`+)(?!`)([^`]+?)(?<!`)\1(?!`)/g)) handle(m[2], n + 1);
    } else if (f && f[1][0] === fence.ch && f[1].length >= fence.len && line.trim() === f[1]) {
      fence = null;
    } else if (SHELL_TAGS.has(fence.tag)) {
      let joined = line;
      const start = n + 1;
      while (/\\\s*$/.test(joined) && n + 1 < lines.length) joined = joined.replace(/\\\s*$/, ' ') + lines[++n];
      handle(joined, start);
    }
  }
  return { uses, created };
}

function findMismatches(): { mismatches: Use[]; total: number } {
  const { containers, volumeKeys, volumeNames } = composeNames();
  const mismatches: Use[] = [];
  let total = 0;
  for (const file of trackedMarkdown()) {
    const { uses, created } = collect(file, readFileSync(join(REPO_ROOT, file), 'utf8'));
    for (const u of uses) {
      if (isSkipped(u.name)) continue;
      total++;
      if (u.kind === 'container') {
        if (!containers.has(u.name) && !created.has(u.name)) mismatches.push(u);
      } else {
        const ok =
          volumeNames.has(u.name) ||
          volumeKeys.some((k) => u.name === k || u.name.endsWith(`_${k}`) || u.name.endsWith(`-${k}`));
        if (!ok) mismatches.push(u);
      }
    }
  }
  return { mismatches, total };
}

const key = (g: { file: string; line: number; name: string; kind: string }) => `${g.file}:${g.line} ${g.kind} ${g.name}`;

describe('container and volume names in the Markdown docker commands', () => {
  const { mismatches, total } = findMismatches();

  it('collects names from the Markdown', () => {
    expect(total).toBeGreaterThan(0);
  });

  it('every mismatch is listed in KNOWN_GAPS', () => {
    const known = new Set(KNOWN_GAPS.map(key));
    expect(mismatches.map(key).filter((k) => !known.has(k))).toEqual([]);
  });

  it('every KNOWN_GAPS entry is still a mismatch', () => {
    const now = new Set(mismatches.map(key));
    expect(KNOWN_GAPS.map(key).filter((k) => !now.has(k))).toEqual([]);
  });
});
