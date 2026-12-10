import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every command llm-instructions.md tells a reader to run, of something this
 * repository defines, exists in the repository.
 *
 * llm-instructions.md, at the repository's root, tells an AI coding assistant
 * how to get a developer started with AIM. An assistant runs what it says, so a
 * command there that names a script, subcommand, target or package that is not
 * in the repository sends the developer's first minutes wrong.
 * llm-instructions-paths.test.ts holds the paths and links the file names; this
 * test holds its commands.
 *
 * It reads the lines of fenced shell blocks (bash, sh, shell, zsh, console;
 * one `cd` holds for the rest of its block) and every inline code span outside
 * them whose first word is a command (one `cd` holds for the rest of the span).
 * A line is split at `&&`, `||`, `;` and `|`, and `#` comments are dropped.
 * Each command is checked by its kind; the folder a command runs in is the
 * repository's root, moved by `cd`:
 *
 *   - `npm run <script>`: the package.json of the folder has the script.
 *     `npm install <name>`: a package.json of this repository declares the name.
 *     `npm ci` and a bare `npm install`: the folder has a package.json;
 *   - `pip install <name>[extras]` (also pip3 and `python -m pip`): this
 *     repository's setup.py or pyproject.toml declares the name and the extras;
 *     `pip install ./<folder>[extras]`: the folder holds such a manifest and it
 *     declares the extras;
 *   - `mvn <goals>`: the folder (or the `-f` file) has a pom.xml;
 *     `-Dartifact=group:artifact:...`: a pom.xml of this repository declares it;
 *   - `make <target>`: the Makefile of the folder (or `-C`, `-f`) has the target;
 *   - `docker compose` / `docker-compose`: the named (`-f`) or default compose
 *     file exists, and holds every service the command names;
 *   - a command-line tool this repository ships (a `console_scripts` entry of a
 *     setup.py, a `bin` entry of a package.json): its subcommand, and each option,
 *     is one the tool's source defines. The source is read, never run. A shipped
 *     tool this test has no reader for fails, so a new one is not let through;
 *   - a script run by its path (`bash x.sh`, `./x.sh`, `scripts/x.sh`): the file
 *     exists. A file an earlier `curl -O` in the same block fetched from this
 *     repository's raw GitHub address stands for the repository file it fetched.
 *
 * Commands of other tools (git, curl, docker itself, openssl) are left alone.
 * A package name that no manifest of this repository declares fails unless it
 * is listed in OTHER_PROJECTS_PACKAGES, so a misspelt name of ours is not taken
 * for someone else's.
 *
 * A command that does not exist is a gap. Today's gaps are listed in
 * KNOWN_GAPS, each with the line that names it and a one-line reason; that
 * list is the record of what to mend next. The test fails on a gap that is not
 * listed, and on a listed gap that is no longer one.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const INSTRUCTIONS = 'llm-instructions.md';

/** A command that llm-instructions.md names and that does not exist, kept until it is mended. */
interface Gap {
  /** The line (1-based) of llm-instructions.md that names it. */
  line: number;
  /** The command as written, whitespace collapsed. */
  command: string;
  /** Why it does not exist, in one line. */
  reason: string;
}

/**
 * Today's gaps. On the tree as this test was added, every command
 * llm-instructions.md names exists, so the list is empty.
 */
const KNOWN_GAPS: Gap[] = [];

/** Packages of other projects that llm-instructions.md installs by name (none today). */
const OTHER_PROJECTS_PACKAGES: { pip: string[]; npm: string[]; maven: string[] } = { pip: [], npm: [], maven: [] };

/** What the test reads of the repository. */
interface Repo {
  /** Whether the path (relative to the root, `/`-separated) is a file of the repository. */
  isFile(path: string): boolean;
  /** The text of a file of the repository, or null. */
  read(path: string): string | null;
  /** Every file of the repository. */
  files(): string[];
}

/** One command llm-instructions.md names. */
interface Command {
  line: number;
  /** The command as written, whitespace collapsed. */
  written: string;
  words: string[];
  /** The repository folder it runs in, or null when a `cd` left the repository. */
  folder: string | null;
  /** Files fetched earlier in the block from this repository: the local name and the repository path. */
  fetched: ReadonlyMap<string, string>;
}

// ---------------------------------------------------------------- Markdown

const SHELL_FENCES = new Set(['bash', 'sh', 'shell', 'zsh', 'console', 'terminal']);

/** The inline code spans of one line. */
function codeSpans(line: string): string[] {
  const spans: string[] = [];
  let i = 0;
  while (i < line.length) {
    if (line[i] !== '`') {
      i += 1;
      continue;
    }
    let run = 1;
    while (line[i + run] === '`') run += 1;
    const fence = '`'.repeat(run);
    let close = line.indexOf(fence, i + run);
    while (close >= 0 && line[close + run] === '`') {
      let next = close;
      while (line[next] === '`') next += 1;
      close = line.indexOf(fence, next);
    }
    if (close < 0) {
      i += run;
      continue;
    }
    let content = line.slice(i + run, close);
    if (/^ .*[^ ].* $/.test(content)) content = content.slice(1, -1);
    spans.push(content);
    i = close + run;
  }
  return spans;
}

/** The shell text llm-instructions.md holds: each fenced shell block, and each inline code span, with the line of each line. */
function shellTexts(text: string): { kind: 'block' | 'inline'; lines: { line: number; text: string }[] }[] {
  const out: { kind: 'block' | 'inline'; lines: { line: number; text: string }[] }[] = [];
  let fence: { char: string; length: number; shell: boolean; lines: { line: number; text: string }[] } | null = null;
  let inComment = false;
  text.split(/\r?\n/).forEach((raw, index) => {
    const line = index + 1;
    if (fence) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(raw);
      if (close && close[1][0] === fence.char && close[1].length >= fence.length) {
        if (fence.shell) out.push({ kind: 'block', lines: fence.lines });
        fence = null;
      } else {
        fence.lines.push({ line, text: raw });
      }
      return;
    }
    const open = /^\s{0,3}(`{3,}|~{3,})\s*([^\s`]*)/.exec(raw);
    if (!inComment && open) {
      fence = { char: open[1][0], length: open[1].length, shell: SHELL_FENCES.has(open[2].toLowerCase()), lines: [] };
      return;
    }
    let kept = '';
    let rest = raw;
    while (rest.length > 0) {
      const mark = inComment ? rest.indexOf('-->') : rest.indexOf('<!--');
      if (mark < 0) {
        if (!inComment) kept += rest;
        rest = '';
      } else {
        if (!inComment) kept += rest.slice(0, mark);
        rest = rest.slice(mark + (inComment ? 3 : 4));
        inComment = !inComment;
      }
    }
    for (const span of codeSpans(kept)) out.push({ kind: 'inline', lines: [{ line, text: span }] });
  });
  return out;
}

// ---------------------------------------------------------------- shell

/** The commands of one shell line: words with quotes removed, split at `&&`, `||`, `;`, `|`, comments dropped. */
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
    } else if (c === ';' || c === '|' || (c === '&' && text[i + 1] === '&')) {
      endCommand();
      i += text[i + 1] === c ? 2 : 1;
    } else {
      word = (word ?? '') + c;
      written += c;
      i += 1;
    }
  }
  endCommand();
  return commands;
}

/** The first word of an inline code span that makes it a command: a tool word, or a path run as a script. */
function looksLikeCommand(words: string[], shippedTools: ReadonlySet<string>): boolean {
  const first = words[0];
  if (first === undefined) return false;
  // `./aim` alone names a folder; `./x.sh` alone, or `./x` with arguments, runs something.
  if (/^(\.\.?\/)/.test(first)) return words.length > 1 || /\.(sh|bash|zsh|py|js|mjs|cjs)$/.test(first);
  if (/^(sudo|cd|npm|pip|pip3|python|python3|mvn|make|docker|docker-compose|bash|sh|zsh|curl)$/.test(first)) return words.length > 1;
  return shippedTools.has(first) && words.length > 1; // `aim-sdk` alone names the tool
}

/** The repository path a `cd` target leads to from `folder`, or null when it leaves the repository. */
function moveFolder(folder: string | null, target: string | undefined): string | null {
  if (folder === null || target === undefined || /^[~/$]/.test(target) || target === '-') return null;
  const joined = posix.normalize(posix.join(folder || '.', target));
  if (joined === '..' || joined.startsWith('../')) return null;
  return joined === '.' ? '' : joined.replace(/\/+$/, '');
}

const RAW_REPOSITORY = /^https:\/\/raw\.githubusercontent\.com\/opena2a-org\/agent-identity-management\/[^/]+\/(.+)$/;

/** Every command llm-instructions.md names, with the folder it runs in. */
function namedCommands(text: string, shippedTools: ReadonlySet<string>): Command[] {
  const found: Command[] = [];
  for (const piece of shellTexts(text)) {
    let folder: string | null = '';
    const fetched = new Map<string, string>();
    // Join continued lines, keeping the line a command starts on.
    const joined: { line: number; text: string }[] = [];
    for (const { line, text: raw } of piece.lines) {
      const body = piece.kind === 'block' ? raw.replace(/^\s*\$\s+/, '') : raw;
      const last = joined[joined.length - 1];
      if (last && last.text.endsWith('\\')) last.text = `${last.text.slice(0, -1)} ${body}`;
      else joined.push({ line, text: body });
    }
    const commands = joined.flatMap(({ line, text: shell }) =>
      splitShell(shell)
        .map(({ written, words }) => {
          let at = 0;
          while (at < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[at]) || words[at] === 'sudo')) at += 1;
          return { line, written, words: words.slice(at) };
        })
        .filter((c) => c.words.length > 0),
    );
    // An inline code span is a command only when it starts with one; `login` or `scripts/quickstart.sh` alone is not.
    if (piece.kind === 'inline' && (commands.length === 0 || !looksLikeCommand(commands[0].words, shippedTools))) continue;
    for (const { line, written, words } of commands) {
      if (words[0] === 'cd') {
        folder = moveFolder(folder, words[1]);
        continue;
      }
      if (words[0] === 'curl') {
        for (const [local, path] of curlFetches(words)) fetched.set(local, path);
        continue;
      }
      found.push({ line, written, words, folder, fetched: new Map(fetched) });
    }
  }
  return found;
}

/** The files a curl command saves from this repository's raw address: the local name, and the repository path. */
function curlFetches(words: string[]): [string, string][] {
  const out: [string, string][] = [];
  let remoteName = false;
  let output: string | null = null;
  const urls: string[] = [];
  for (let i = 1; i < words.length; i += 1) {
    const w = words[i];
    if (w === '-o' || w === '--output') output = words[(i += 1)] ?? null;
    else if (w === '--remote-name' || w === '--remote-name-all') remoteName = true;
    else if (/^-[A-Za-z]+$/.test(w) && w.includes('O')) remoteName = true;
    else if (/^-[A-Za-z]*o$/.test(w)) output = words[(i += 1)] ?? null;
    else if (!w.startsWith('-')) urls.push(w);
  }
  for (const url of urls) {
    const match = RAW_REPOSITORY.exec(url.replace(/[?#].*$/, ''));
    if (!match) continue;
    if (output !== null) out.push([output, match[1]]);
    else if (remoteName) out.push([posix.basename(match[1]), match[1]]);
  }
  return out;
}

// ---------------------------------------------------------------- manifests

/** A Python package this repository defines: its folder, name, extras and console scripts. */
interface PythonPackage {
  folder: string;
  name: string;
  extras: Set<string>;
  scripts: Map<string, string>;
}

function normalizePython(name: string): string {
  return name.toLowerCase().replace(/[-_.]+/g, '-');
}

/** The text of a bracketed block that starts at `open` (an index of `{` or `[`), quotes respected. */
function bracketed(text: string, open: number): string {
  const pairs: Record<string, string> = { '{': '}', '[': ']', '(': ')' };
  const stack: string[] = [];
  for (let i = open; i < text.length; i += 1) {
    const c = text[i];
    if (c === '#') {
      const end = text.indexOf('\n', i);
      i = end < 0 ? text.length : end;
    } else if (c === '"' || c === "'") {
      const end = text.indexOf(c, i + 1);
      i = end < 0 ? text.length : end;
    } else if (pairs[c]) {
      stack.push(pairs[c]);
    } else if (c === stack[stack.length - 1]) {
      stack.pop();
      if (stack.length === 0) return text.slice(open, i + 1);
    }
  }
  return text.slice(open);
}

/** The Python package a setup.py or pyproject.toml declares. */
function pythonPackage(folder: string, repo: Repo): PythonPackage | null {
  const setup = repo.read(posix.join(folder || '.', 'setup.py').replace(/^\.\//, ''));
  if (setup !== null) {
    const name = /\bname\s*=\s*["']([^"']+)["']/.exec(setup)?.[1];
    if (!name) return null;
    const extras = new Set<string>();
    const extrasAt = /\bextras_require\s*=\s*\{/.exec(setup);
    if (extrasAt) {
      const block = bracketed(setup, extrasAt.index + extrasAt[0].length - 1);
      let depth = 0;
      for (let i = 0; i < block.length; i += 1) {
        const c = block[i];
        if (c === '#') {
          const end = block.indexOf('\n', i);
          i = end < 0 ? block.length : end;
        } else if (c === '"' || c === "'") {
          const end = block.indexOf(c, i + 1);
          if (depth === 1 && /^\s*:/.test(block.slice(end + 1))) extras.add(block.slice(i + 1, end));
          i = end;
        } else if ('{[('.includes(c)) depth += 1;
        else if ('}])'.includes(c)) depth -= 1;
      }
    }
    const scripts = new Map<string, string>();
    const entryAt = /["']console_scripts["']\s*:\s*\[/.exec(setup);
    if (entryAt) {
      const block = bracketed(setup, entryAt.index + entryAt[0].length - 1);
      for (const m of block.matchAll(/["']\s*([A-Za-z0-9_.-]+)\s*=\s*([A-Za-z0-9_.]+)(?::[A-Za-z0-9_.]+)?\s*["']/g)) {
        scripts.set(m[1], m[2]);
      }
    }
    return { folder, name, extras, scripts };
  }
  const pyproject = repo.read(posix.join(folder || '.', 'pyproject.toml').replace(/^\.\//, ''));
  if (pyproject !== null) {
    const project = /^\[project\]\s*$([\s\S]*?)(?=^\[|(?![\s\S]))/m.exec(pyproject)?.[1] ?? '';
    const name = /^name\s*=\s*["']([^"']+)["']/m.exec(project)?.[1];
    if (!name) return null;
    const optional = /^\[project\.optional-dependencies\]\s*$([\s\S]*?)(?=^\[|(?![\s\S]))/m.exec(pyproject)?.[1] ?? '';
    const extras = new Set([...optional.matchAll(/^([A-Za-z0-9_.-]+)\s*=/gm)].map((m) => m[1]));
    const scriptsText = /^\[project\.scripts\]\s*$([\s\S]*?)(?=^\[|(?![\s\S]))/m.exec(pyproject)?.[1] ?? '';
    const scripts = new Map<string, string>();
    for (const m of scriptsText.matchAll(/^["']?([A-Za-z0-9_.-]+)["']?\s*=\s*["']([A-Za-z0-9_.]+)/gm)) scripts.set(m[1], m[2]);
    return { folder, name, extras, scripts };
  }
  return null;
}

/** What this repository's manifests declare. */
interface Manifests {
  python: PythonPackage[];
  npm: { folder: string; name: string; bin: Map<string, string> }[];
  maven: { folder: string; coordinates: string }[];
}

function manifests(repo: Repo): Manifests {
  const out: Manifests = { python: [], npm: [], maven: [] };
  const files = repo.files().filter((f) => !f.split('/').includes('node_modules'));
  const folders = new Set<string>();
  for (const file of files) {
    const base = posix.basename(file);
    const folder = posix.dirname(file) === '.' ? '' : posix.dirname(file);
    if (base === 'setup.py' || base === 'pyproject.toml') folders.add(folder);
    if (base === 'package.json') {
      try {
        const json = JSON.parse(repo.read(file) ?? '') as { name?: unknown; bin?: unknown };
        if (typeof json.name !== 'string') continue;
        const bin = new Map<string, string>();
        if (typeof json.bin === 'string') bin.set(json.name.replace(/^@[^/]+\//, ''), json.bin);
        else if (json.bin && typeof json.bin === 'object') {
          for (const [k, v] of Object.entries(json.bin as Record<string, unknown>)) if (typeof v === 'string') bin.set(k, v);
        }
        out.npm.push({ folder, name: json.name, bin });
      } catch {
        // A package.json that is not JSON declares nothing.
      }
    }
    if (base === 'pom.xml') {
      const pom = (repo.read(file) ?? '').replace(/<parent>[\s\S]*?<\/parent>/, '').replace(/<dependencies>[\s\S]*$/, '');
      const group = /<groupId>([^<]+)<\/groupId>/.exec(pom)?.[1];
      const artifact = /<artifactId>([^<]+)<\/artifactId>/.exec(pom)?.[1];
      if (group && artifact) out.maven.push({ folder, coordinates: `${group.trim()}:${artifact.trim()}` });
    }
  }
  for (const folder of folders) {
    const pkg = pythonPackage(folder, repo);
    if (pkg) out.python.push(pkg);
  }
  return out;
}

// ---------------------------------------------------------------- shipped tools

/** A command-line tool this repository ships, with the subcommands and options its source defines. */
interface Tool {
  /** The source file read, relative to the root. */
  source: string;
  /** Options of the tool itself. */
  options: Set<string>;
  /** Each subcommand, with its options. */
  subcommands: Map<string, Set<string>>;
}

/** The subcommands and options an argparse-based Python module defines. */
function argparseTool(source: string, text: string): Tool {
  const parserOf = new Map<string, string | null>(); // variable -> subcommand (null for the tool itself)
  for (const m of text.matchAll(/(\w+)\s*=\s*argparse\.ArgumentParser\(/g)) parserOf.set(m[1], null);
  const subcommands = new Map<string, Set<string>>();
  for (const m of text.matchAll(/(?:(\w+)\s*=\s*)?\w+\.add_parser\(\s*["']([^"']+)["']/g)) {
    subcommands.set(m[2], new Set());
    if (m[1]) parserOf.set(m[1], m[2]);
  }
  const options = new Set<string>();
  for (const m of text.matchAll(/(\w+)\.add_argument\(\s*((?:["'][^"']*["']\s*,\s*)*["'][^"']*["'])/g)) {
    if (!parserOf.has(m[1])) continue;
    const target = parserOf.get(m[1]);
    const set = target === null || target === undefined ? options : subcommands.get(target);
    for (const s of m[2].matchAll(/["']([^"']*)["']/g)) if (s[1].startsWith('-')) set?.add(s[1]);
  }
  return { source, options, subcommands };
}

/** The tools this repository ships, by command name: each a reader's result, or the reason no reader reads it. */
function shippedTools(repo: Repo, declared: Manifests): Map<string, Tool | string> {
  const tools = new Map<string, Tool | string>();
  for (const pkg of declared.python) {
    for (const [name, module] of pkg.scripts) {
      const base = posix.join(pkg.folder || '.', module.replace(/\./g, '/')).replace(/^\.\//, '');
      const source = repo.isFile(`${base}.py`) ? `${base}.py` : repo.isFile(`${base}/__init__.py`) ? `${base}/__init__.py` : null;
      const text = source === null ? null : repo.read(source);
      if (source === null || text === null) tools.set(name, `the source of ${name} (${module}) is not in ${pkg.folder}`);
      else if (!/\bargparse\.ArgumentParser\(/.test(text)) tools.set(name, `${source} does not build its commands with argparse, which is all this test reads`);
      else tools.set(name, argparseTool(source, text));
    }
  }
  for (const pkg of declared.npm) {
    for (const name of pkg.bin.keys()) {
      if (!tools.has(name)) tools.set(name, `this test has no reader for the commands of ${name} (bin of ${pkg.name})`);
    }
  }
  return tools;
}

// ---------------------------------------------------------------- checks

interface Context {
  repo: Repo;
  declared: Manifests;
  tools: Map<string, Tool | string>;
}

function inFolder(folder: string, path: string): string | null {
  return moveFolder(folder, path);
}

/** Why a command does not exist, or null when it does (or is not one this test checks). */
function missing(command: Command, ctx: Context): string | null {
  const { words, folder } = command;
  const [first] = words;
  const tool = ctx.tools.get(first);
  if (tool !== undefined) return toolMissing(first, words.slice(1), tool);
  if (first === 'pip' || first === 'pip3') return pipMissing(words.slice(1), folder, ctx);
  if ((first === 'python' || first === 'python3') && words[1] === '-m' && (words[2] === 'pip' || words[2] === 'pip3')) {
    return pipMissing(words.slice(3), folder, ctx);
  }
  if (first === 'npm') return npmMissing(words.slice(1), folder, ctx);
  if (first === 'mvn') return mvnMissing(words.slice(1), folder, ctx);
  if (first === 'make') return makeMissing(words.slice(1), folder, ctx);
  if (first === 'docker-compose') return composeMissing(words.slice(1), folder, ctx);
  if (first === 'docker' && words[1] === 'compose') return composeMissing(words.slice(2), folder, ctx);
  if (first === 'bash' || first === 'sh' || first === 'zsh') {
    const script = words.slice(1).find((w) => !w.startsWith('-'));
    return script === undefined ? null : scriptMissing(script, command, ctx);
  }
  if (first.includes('/')) return scriptMissing(first, command, ctx);
  return null;
}

function toolMissing(name: string, args: string[], tool: Tool | string): string | null {
  if (typeof tool === 'string') return tool;
  const sub = args.find((a) => !a.startsWith('-'));
  const subAt = sub === undefined ? args.length : args.indexOf(sub);
  const always = new Set(['-h', '--help']);
  for (const option of args.slice(0, subAt).filter((a) => a.startsWith('-'))) {
    const bare = option.replace(/=.*$/, '');
    if (!tool.options.has(bare) && !always.has(bare)) return `${tool.source} defines no option ${bare} of ${name}`;
  }
  if (sub === undefined) return null;
  const options = tool.subcommands.get(sub);
  if (options === undefined) return `${tool.source} defines no subcommand ${sub} of ${name}`;
  for (const option of args.slice(subAt + 1).filter((a) => a.startsWith('-'))) {
    const bare = option.replace(/=.*$/, '');
    if (!options.has(bare) && !always.has(bare)) return `${tool.source} defines no option ${bare} of ${name} ${sub}`;
  }
  return null;
}

function pipMissing(args: string[], folder: string | null, ctx: Context): string | null {
  if (args[0] !== 'install') return null;
  const withValue = new Set(['-r', '--requirement', '-c', '--constraint', '-i', '--index-url', '--extra-index-url', '-t', '--target', '--prefix', '--root', '-f', '--find-links']);
  for (let i = 1; i < args.length; i += 1) {
    let arg = args[i];
    if (withValue.has(arg)) {
      i += 1;
      continue;
    }
    if (arg === '-e' || arg === '--editable') arg = args[(i += 1)] ?? '';
    else if (arg.startsWith('-')) continue;
    const extras = /\[([^\]]*)\]/.exec(arg)?.[1].split(',').map((e) => e.trim()).filter(Boolean) ?? [];
    if (/^(\.|\/|~)/.test(arg) || arg.includes('/')) {
      if (folder === null) continue;
      const path = inFolder(folder, arg.replace(/\[.*$/, ''));
      if (path === null) continue;
      const pkg = ctx.declared.python.find((p) => p.folder === path);
      if (!pkg) return `${path || '.'} holds no setup.py or pyproject.toml that declares a package`;
      const extra = extras.find((e) => !pkg.extras.has(e));
      if (extra !== undefined) return `${pkg.name} in ${path} declares no extra ${extra}`;
      continue;
    }
    const name = arg.replace(/\[.*$/, '').replace(/[<>=!~;@ ].*$/, '');
    const pkg = ctx.declared.python.find((p) => normalizePython(p.name) === normalizePython(name));
    if (!pkg) {
      if (OTHER_PROJECTS_PACKAGES.pip.some((n) => normalizePython(n) === normalizePython(name))) continue;
      return `no setup.py or pyproject.toml of this repository declares the Python package ${name} (it declares ${ctx.declared.python.map((p) => p.name).join(', ')})`;
    }
    const extra = extras.find((e) => !pkg.extras.has(e));
    if (extra !== undefined) return `${pkg.name} (${pkg.folder}) declares no extra ${extra}`;
  }
  return null;
}

function packageJson(path: string, ctx: Context): { scripts?: Record<string, unknown> } | null {
  const text = ctx.repo.read(path ? `${path}/package.json` : 'package.json');
  if (text === null) return null;
  try {
    return JSON.parse(text) as { scripts?: Record<string, unknown> };
  } catch {
    return null;
  }
}

function npmMissing(args: string[], folder: string | null, ctx: Context): string | null {
  if (folder === null) return null;
  let at = folder;
  const rest: string[] = [];
  for (let i = 0; i < args.length; i += 1) {
    if (args[i] === '--prefix' || args[i] === '-C') {
      const moved = inFolder(folder, args[(i += 1)] ?? '');
      if (moved === null) return null;
      at = moved;
    } else rest.push(args[i]);
  }
  const [verb, ...more] = rest;
  const where = at || 'the repository root';
  if (verb === 'run' || verb === 'run-script') {
    const script = more.find((a) => !a.startsWith('-'));
    if (script === undefined) return null;
    const json = packageJson(at, ctx);
    if (json === null) return `${where} has no package.json`;
    if (!json.scripts || typeof json.scripts[script] !== 'string') return `${at ? `${at}/` : ''}package.json has no script ${script}`;
    return null;
  }
  if (verb === 'ci' || verb === 'install' || verb === 'i' || verb === 'add') {
    const names = more.filter((a) => !a.startsWith('-'));
    if (names.length === 0 || verb === 'ci') return packageJson(at, ctx) === null ? `${where} has no package.json` : null;
    for (const spec of names) {
      if (/^(\.|\/)/.test(spec)) {
        const path = inFolder(at, spec);
        if (path !== null && packageJson(path, ctx) === null) return `${path || '.'} has no package.json`;
        continue;
      }
      const name = spec.replace(/^(@?[^@]+)@.*$/, '$1');
      if (ctx.declared.npm.some((p) => p.name === name) || OTHER_PROJECTS_PACKAGES.npm.includes(name)) continue;
      return `no package.json of this repository declares the npm package ${name}`;
    }
  }
  return null;
}

function mvnMissing(args: string[], folder: string | null, ctx: Context): string | null {
  if (folder === null) return null;
  let pom = folder ? `${folder}/pom.xml` : 'pom.xml';
  for (let i = 0; i < args.length; i += 1) {
    if (args[i] === '-f' || args[i] === '--file') {
      const path = inFolder(folder, args[(i += 1)] ?? '');
      if (path === null) return null;
      pom = ctx.repo.isFile(path) ? path : `${path}/pom.xml`;
    }
    const artifact = /^-Dartifact=([^:]+):([^:]+)/.exec(args[i]);
    if (artifact) {
      const coordinates = `${artifact[1]}:${artifact[2]}`;
      if (!ctx.declared.maven.some((m) => m.coordinates === coordinates) && !OTHER_PROJECTS_PACKAGES.maven.includes(coordinates)) {
        return `no pom.xml of this repository declares ${coordinates}`;
      }
    }
  }
  if (args.some((a) => a.startsWith('-Dartifact='))) return null;
  return ctx.repo.isFile(pom) ? null : `${pom} does not exist`;
}

/** The targets a Makefile defines. */
function makeTargets(text: string): Set<string> {
  const targets = new Set<string>();
  for (const line of text.split(/\r?\n/)) {
    if (/^\s/.test(line) || line.startsWith('#')) continue;
    const m = /^([^:=#]+?)\s*::?(?!=)/.exec(line);
    if (m) for (const t of m[1].split(/\s+/)) if (t && !t.startsWith('.')) targets.add(t);
  }
  return targets;
}

function makeMissing(args: string[], folder: string | null, ctx: Context): string | null {
  if (folder === null) return null;
  let at = folder;
  let file: string | null = null;
  const targets: string[] = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '-C' || a === '--directory') {
      const moved = inFolder(at, args[(i += 1)] ?? '');
      if (moved === null) return null;
      at = moved;
    } else if (a === '-f' || a === '--file' || a === '--makefile') file = args[(i += 1)] ?? null;
    else if (!a.startsWith('-') && !a.includes('=')) targets.push(a);
  }
  const candidates = file !== null ? [inFolder(at, file)] : ['GNUmakefile', 'makefile', 'Makefile'].map((m) => inFolder(at, m));
  const makefile = candidates.find((c): c is string => c !== null && ctx.repo.isFile(c));
  if (makefile === undefined) return `${file ?? 'a Makefile'} does not exist in ${at || 'the repository root'}`;
  const defined = makeTargets(ctx.repo.read(makefile) ?? '');
  const target = targets.find((t) => !defined.has(t));
  return target === undefined ? null : `${makefile} has no target ${target}`;
}

/** The services a compose file defines: the keys one level under a top-level `services:`. */
function composeServices(text: string): Set<string> {
  const services = new Set<string>();
  let inServices = false;
  let indent: number | null = null;
  for (const line of text.split(/\r?\n/)) {
    if (/^\s*(#.*)?$/.test(line)) continue;
    if (!/^\s/.test(line)) {
      inServices = /^services:\s*(#.*)?$/.test(line);
      indent = null;
      continue;
    }
    if (!inServices) continue;
    const m = /^(\s+)["']?([A-Za-z0-9._-]+)["']?:/.exec(line);
    const width = /^\s*/.exec(line)?.[0].length ?? 0;
    if (indent === null && m) indent = m[1].length;
    if (m && width === indent) services.add(m[2]);
  }
  return services;
}

function composeMissing(args: string[], folder: string | null, ctx: Context): string | null {
  if (folder === null) return null;
  const files: string[] = [];
  let i = 0;
  const globalWithValue = new Set(['-p', '--project-name', '--profile', '--env-file', '--project-directory', '--ansi', '--progress', '--parallel']);
  for (; i < args.length; i += 1) {
    const a = args[i];
    if (a === '-f' || a === '--file') {
      const path = inFolder(folder, args[(i += 1)] ?? '');
      if (path === null) return null;
      files.push(path);
    } else if (globalWithValue.has(a)) i += 1;
    else if (!a.startsWith('-')) break;
  }
  if (files.length === 0) {
    const found = ['compose.yaml', 'compose.yml', 'docker-compose.yaml', 'docker-compose.yml']
      .map((f) => (folder ? `${folder}/${f}` : f))
      .find((f) => ctx.repo.isFile(f));
    if (found === undefined) return `${folder || 'the repository root'} has no compose file`;
    files.push(found);
  }
  const absent = files.find((f) => !ctx.repo.isFile(f));
  if (absent !== undefined) return `${absent} does not exist`;
  const sub = args[i];
  const rest = args.slice(i + 1);
  const subWithValue = new Set(['-e', '--env', '-u', '--user', '-w', '--workdir', '-t', '--timeout', '--scale', '--index', '--entrypoint', '-l', '--label', '-p', '--publish', '-v', '--volume', '--name', '--tail', '--since', '--until', '--pull', '--wait-timeout', '--exit-code-from', '--attach', '--no-attach']);
  const named: string[] = [];
  for (let j = 0; j < rest.length; j += 1) {
    if (subWithValue.has(rest[j])) j += 1;
    else if (!rest[j].startsWith('-')) named.push(rest[j]);
  }
  let services: string[] = [];
  if (sub === 'run' || sub === 'exec') services = named.slice(0, 1);
  else if (['up', 'start', 'stop', 'restart', 'logs', 'build', 'pull', 'push', 'rm', 'create', 'kill', 'pause', 'unpause', 'ps', 'top', 'images', 'events'].includes(sub ?? '')) services = named;
  const defined = new Set(files.flatMap((f) => [...composeServices(ctx.repo.read(f) ?? '')]));
  const service = services.find((s) => !defined.has(s));
  return service === undefined ? null : `${files.join(', ')} define${files.length === 1 ? 's' : ''} no service ${service}`;
}

function scriptMissing(script: string, command: Command, ctx: Context): string | null {
  const fetched = command.fetched.get(script.replace(/^\.\//, ''));
  if (fetched !== undefined) {
    return ctx.repo.isFile(fetched) ? null : `${script} is fetched from ${fetched} of this repository, which does not exist`;
  }
  if (command.folder === null) return null;
  const path = inFolder(command.folder, script);
  if (path === null) return null;
  return ctx.repo.isFile(path) ? null : `the script ${path} does not exist`;
}

// ---------------------------------------------------------------- gaps

/** Each command that does not exist, as a gap with its line and reason. */
function gaps(text: string, ctx: Context): Gap[] {
  return namedCommands(text, new Set(ctx.tools.keys())).flatMap((command) => {
    const reason = missing(command, ctx);
    return reason === null ? [] : [{ line: command.line, command: command.written, reason }];
  });
}

/** The gaps not listed, and the listed gaps that are no longer gaps, each as a line to print. */
function compareWithListed(found: Gap[], listed: Gap[]): { unlisted: string[]; mended: string[] } {
  const same = (a: Gap, b: Gap) => a.line === b.line && a.command === b.command;
  return {
    unlisted: found
      .filter((g) => !listed.some((l) => same(l, g)))
      .map((g) => `${INSTRUCTIONS}:${g.line}: \`${g.command}\`: ${g.reason}`),
    mended: listed
      .filter((l) => !found.some((g) => same(l, g)))
      .map((l) => `${INSTRUCTIONS}:${l.line}: \`${l.command}\` is listed in KNOWN_GAPS (${l.reason}) but is no longer a gap there; remove it`),
  };
}

// ---------------------------------------------------------------- the repository

/** The repository's files: those git tracks and the untracked ones git does not ignore, that are on disk. */
function repositoryOnDisk(root: string): Repo {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: root,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(root, p)));
  const files = new Set(listed);
  return {
    isFile: (path) => files.has(path),
    read: (path) => (files.has(path) ? readFileSync(join(root, path), 'utf8') : null),
    files: () => listed,
  };
}

function sampleRepo(contents: Record<string, string>): Repo {
  const files = Object.keys(contents);
  return {
    isFile: (path) => path in contents,
    read: (path) => (path in contents ? contents[path] : null),
    files: () => files,
  };
}

function contextOf(repo: Repo): Context {
  const declared = manifests(repo);
  return { repo, declared, tools: shippedTools(repo, declared) };
}

// ---------------------------------------------------------------- tests

describe('llm-instructions.md command extraction and checks', () => {
  const repo = sampleRepo({
    'package.json': JSON.stringify({ name: 'root', scripts: { lint: 'eslint .' } }),
    'web/package.json': JSON.stringify({ name: '@acme/web', scripts: { build: 'next build' } }),
    'tool/package.json': JSON.stringify({ name: '@acme/tool', bin: { 'acme-tool': './cli.js' } }),
    'py/setup.py': [
      'setup(',
      '    name="acme-sdk",',
      '    extras_require={',
      '        "rich": ["rich>=13"],  # pretty',
      '        "dev": ["pytest"],',
      '    },',
      '    entry_points={"console_scripts": ["acme=acme.cli:main"]},',
      ')',
    ].join('\n'),
    'py/acme/cli.py': [
      'import argparse',
      'def main():',
      "    parser = argparse.ArgumentParser(prog='acme')",
      "    parser.add_argument('--version', '-V', action='version')",
      "    sub = parser.add_subparsers(dest='command')",
      "    login_parser = sub.add_parser('login', help='Log in')",
      "    login_parser.add_argument('--url', default='x')",
      "    sub.add_parser('logout')",
    ].join('\n'),
    'java/pom.xml': '<project><groupId>org.acme</groupId><artifactId>acme-sdk</artifactId></project>',
    'tests/Makefile': 'all: test\n\ntest: lint\n\t@echo ok\n.PHONY: all test\n',
    'compose.yml': 'name: acme\nservices:\n  api:\n    image: a\n    environment:\n      X: y\n  web:\n    image: b\nvolumes:\n  data:\n',
    'scripts/quickstart.sh': '#!/bin/sh\n',
  });
  const ctx = contextOf(repo);
  const sample = [
    '# Sample', // 1
    '', // 2
    '```bash', // 3
    'pip install "acme-sdk[rich]"   # with colour', // 4
    'acme login --url http://localhost:8080', // 5
    'acme logon', // 6
    'cd web && npm run build && npm run start', // 7
    'npm run lint', // 8
    'make -C tests test deploy', // 9
    'docker compose -f compose.yml up -d api worker', // 10
    'curl -sSLO https://raw.githubusercontent.com/opena2a-org/agent-identity-management/main/scripts/quickstart.sh', // 11
    'bash quickstart.sh', // 12
    '```', // 13
    '', // 14
    'Install `pip install acme_sdk` or `pip install "./py[dev,pqc]"`, then `cd java && mvn install`.', // 15
    'Run `git status`, the `login` command, `acme --verbose` and `./scripts/gone.sh`; read `scripts/quickstart.sh` and `./py`.', // 16
    'Also `npm install @acme/web` and `npm install @acme/wbe`, and `acme-tool init`.', // 17
    '<!-- `make nothing` -->', // 18
    '```python', // 19
    'import os  # `make nothing` either', // 20
    '```', // 21
  ].join('\n');

  it('reads the declared names, extras, console scripts, bins and argparse subcommands', () => {
    expect(ctx.declared.python.map((p) => [p.name, [...p.extras], [...p.scripts.keys()]])).toEqual([['acme-sdk', ['rich', 'dev'], ['acme']]]);
    const acme = ctx.tools.get('acme');
    expect(typeof acme).toBe('object');
    if (typeof acme === 'object') {
      expect([...acme.options]).toEqual(['--version', '-V']);
      expect([...acme.subcommands.keys()]).toEqual(['login', 'logout']);
      expect([...(acme.subcommands.get('login') ?? [])]).toEqual(['--url']);
    }
    expect(typeof ctx.tools.get('acme-tool')).toBe('string');
    expect(ctx.declared.maven).toEqual([{ folder: 'java', coordinates: 'org.acme:acme-sdk' }]);
    expect([...composeServices(repo.read('compose.yml') ?? '')]).toEqual(['api', 'web']);
    expect([...makeTargets(repo.read('tests/Makefile') ?? '')]).toEqual(['all', 'test']);
  });

  it('collects commands from shell blocks and inline code, with their folders, and leaves out the rest', () => {
    const found = namedCommands(sample, new Set(ctx.tools.keys())).map((c) => `${c.line} [${c.folder}] ${c.written}`);
    expect(found).toEqual([
      '4 [] pip install "acme-sdk[rich]"',
      '5 [] acme login --url http://localhost:8080',
      '6 [] acme logon',
      '7 [web] npm run build',
      '7 [web] npm run start',
      '8 [web] npm run lint',
      '9 [web] make -C tests test deploy',
      '10 [web] docker compose -f compose.yml up -d api worker',
      '12 [web] bash quickstart.sh',
      '15 [] pip install acme_sdk',
      '15 [] pip install "./py[dev,pqc]"',
      '15 [java] mvn install',
      '16 [] acme --verbose',
      '16 [] ./scripts/gone.sh',
      '17 [] npm install @acme/web',
      '17 [] npm install @acme/wbe',
      '17 [] acme-tool init',
    ]);
  });

  it('reports each command that does not exist, with its line and reason', () => {
    const found = gaps(sample, ctx).map((g) => `${g.line} ${g.command}: ${g.reason}`);
    expect(found).toEqual([
      '6 acme logon: py/acme/cli.py defines no subcommand logon of acme',
      '7 npm run start: web/package.json has no script start',
      '8 npm run lint: web/package.json has no script lint',
      '9 make -C tests test deploy: a Makefile does not exist in web/tests',
      '10 docker compose -f compose.yml up -d api worker: web/compose.yml does not exist',
      '15 pip install "./py[dev,pqc]": acme-sdk in py declares no extra pqc',
      '16 acme --verbose: py/acme/cli.py defines no option --verbose of acme',
      '16 ./scripts/gone.sh: the script scripts/gone.sh does not exist',
      '17 npm install @acme/wbe: no package.json of this repository declares the npm package @acme/wbe',
      '17 acme-tool init: this test has no reader for the commands of acme-tool (bin of @acme/tool)',
    ]);
  });

  it('checks make targets, compose services, package names and fetched scripts from the root', () => {
    const at = (written: string) => gaps(['```sh', written, '```'].join('\n'), ctx).map((g) => g.reason);
    expect(at('make -C tests test all')).toEqual([]);
    expect(at('make -C tests deploy')).toEqual(['tests/Makefile has no target deploy']);
    expect(at('docker compose -f compose.yml up -d api web')).toEqual([]);
    expect(at('docker compose up worker')).toEqual(['compose.yml defines no service worker']);
    expect(at('docker compose -f other.yml up')).toEqual(['other.yml does not exist']);
    expect(at('pip install acme-sdk')).toEqual([]);
    expect(at('pip install acme-sdk2')).toEqual(['no setup.py or pyproject.toml of this repository declares the Python package acme-sdk2 (it declares acme-sdk)']);
    expect(at('python -m pip install "acme-sdk[pqc]"')).toEqual(['acme-sdk (py) declares no extra pqc']);
    expect(at('mvn dependency:get -Dartifact=org.acme:acme-sdk:1.0')).toEqual([]);
    expect(at('mvn dependency:get -Dartifact=org.acme:acme:1.0')).toEqual(['no pom.xml of this repository declares org.acme:acme']);
    expect(at('mvn install')).toEqual(['pom.xml does not exist']);
    expect(at('bash scripts/quickstart.sh')).toEqual([]);
    expect(at('bash quickstart.sh')).toEqual(['the script quickstart.sh does not exist']);
    expect(at('curl -sSL -o qs.sh https://raw.githubusercontent.com/opena2a-org/agent-identity-management/main/scripts/gone.sh\nbash qs.sh')).toEqual([
      'qs.sh is fetched from scripts/gone.sh of this repository, which does not exist',
    ]);
    expect(at('cd /tmp && npm run nothing && git push && curl https://example.com && docker run x')).toEqual([]);
  });

  it('fails on a gap that is not listed and on a listed gap that is no longer one', () => {
    const found = gaps(sample, ctx);
    expect(compareWithListed(found, found)).toEqual({ unlisted: [], mended: [] });
    const listed = [...found.slice(1), { line: 4, command: 'pip install "acme-sdk[rich]"', reason: 'was misspelt' }];
    const { unlisted, mended } = compareWithListed(found, listed);
    expect(unlisted).toEqual([`${INSTRUCTIONS}:6: \`acme logon\`: py/acme/cli.py defines no subcommand logon of acme`]);
    expect(mended).toHaveLength(1);
    expect(mended[0]).toContain(':4: `pip install "acme-sdk[rich]"` is listed in KNOWN_GAPS (was misspelt) but is no longer a gap');
  });
});

describe('llm-instructions.md', () => {
  const path = join(REPO_ROOT, INSTRUCTIONS);

  it('exists where llm-instructions-paths.test.ts reads it', () => {
    expect(existsSync(path), `${path} is not there`).toBe(true);
  });

  it('names commands for this test to check, among them commands of tools this repository ships', () => {
    const ctx = contextOf(repositoryOnDisk(REPO_ROOT));
    expect(ctx.tools.get('aim-sdk'), 'sdk/python/setup.py no longer ships aim-sdk from an argparse module').toBeTypeOf('object');
    const commands = namedCommands(readFileSync(path, 'utf8'), new Set(ctx.tools.keys()));
    expect(commands.length).toBeGreaterThan(0);
    expect(commands.some((c) => ctx.tools.has(c.words[0]))).toBe(true);
  });

  it('names only commands that exist, but for the gaps listed in KNOWN_GAPS', () => {
    const ctx = contextOf(repositoryOnDisk(REPO_ROOT));
    const { unlisted, mended } = compareWithListed(gaps(readFileSync(path, 'utf8'), ctx), KNOWN_GAPS);
    expect(unlisted, 'commands llm-instructions.md names that do not exist').toEqual([]);
    expect(mended, 'listed gaps that are mended').toEqual([]);
  });
});
