import { describe, it, expect } from 'vitest';
import { existsSync, lstatSync, readdirSync, readFileSync } from 'fs';
import { builtinModules } from 'module';
import { basename, dirname, join, relative, resolve, sep } from 'path';
import * as ts from 'typescript';

/**
 * The npm names the tree's Markdown gives a reader, of a package this tree
 * holds, are ones that package's package.json declares.
 *
 * tests/install-instructions-declared.test.ts holds the pip extras and Maven
 * coordinates the tree names; this is the npm half. The first thing a new
 * TypeScript user copies is an install line, an `npx` line or an import, and a
 * package, command or subpath the manifest does not declare fails right there.
 *
 * Read, as text only (no network, no install, nothing run): every Markdown
 * file of the tree and every package.json of the tree, found by walking the
 * folder three levels above this file, with installed packages, virtual
 * environments and build output left out. A package.json with no `name` (the
 * SDK's subpath stubs such as sdk/typescript/arp/package.json) is no package.
 *
 * Collected, from fenced code blocks and from inline code spans outside them:
 *
 *   1. Package names: each argument of `npm install`, `npm i`, `npm add`,
 *      `yarn add` and `pnpm add` (flags, paths, URLs and placeholders
 *      skipped, an @version split off), and the package an `npx` line runs
 *      (`npx <pkg>`, `npx -p <pkg> <command>`, `npx --package=<pkg> ...`).
 *   2. Command names: the command an `npx` line runs, and a command written
 *      first on a code line (after a `$ ` prompt, `VAR=value` words and
 *      `sudo`, or after `&&`, `||`, `;`, `|`) that is a bin of a package of
 *      this tree; and, in prose, a code span the line calls a `command` or a
 *      `bin` of a package of this tree, the line naming that package or, for
 *      the TypeScript SDK, saying "TypeScript SDK".
 *   3. Module specifiers: every static import, `export ... from`, dynamic
 *      `import()`, `import x = require()` and `require()` in fenced blocks
 *      tagged js, javascript, jsx, mjs, cjs, ts, typescript or tsx, read with
 *      the TypeScript parser. Relative paths, URLs and Node built-ins are not
 *      package names.
 *
 * Whose name it is. A name is of a package of this tree when it is the name of
 * one of the tree's package.json files, or is in the npm scope of one of them
 * (`@opena2a/`, `@aim/`) and is not on OTHER_REPOSITORIES (a package of the
 * same organisation built in another repository). A command is of a package of
 * this tree when it is a bin key of one of them or when an `npx` line runs
 * such a package. Any other name is not judged; the test counts those and
 * prints the count.
 *
 * Judged:
 *   - a package name must be the name of a package.json of the tree;
 *   - a command must be a key of that package's `bin`; `npx <pkg>` with no
 *     `-p` runs the bin whose key is the package's name without its scope, or
 *     the only bin it has, so the package must have such a bin;
 *   - a subpath (`@opena2a/aim-sdk/arp`) must be one the package lets a user
 *     import: a key of its `exports` (a `*` pattern key matching), or, where
 *     it has no `exports`, a path its `files` list publishes (any path, when
 *     it has no `files`) that is there in its folder as a file, a `.js` file,
 *     or a folder with an index.js or a package.json; the bare name needs a
 *     `main` or an index.js.
 *
 * Not held again here. tests/docs-install-coordinates.test.ts,
 * tests/outer-markdown-packages.test.ts and
 * tests/docs-root-tests-apps-install-coordinates.test.ts hold that an
 * `@opena2a/` name on an install line, in the Markdown at the root and under
 * docs/, examples/, sdk/, infrastructure/, tests/ and apps/, is a package.json
 * name of the tree or published elsewhere; those install names are collected
 * here and left to them. tests/docs-typescript-imports.test.ts holds that a
 * subpath of the TypeScript SDK imported in the root README.md and the
 * Markdown under docs/, examples/, sdk/ and infrastructure/ is a key of its
 * `exports`; those subpaths are collected here and left to it. Imports of the
 * SDK by its exact name from the Markdown elsewhere (the other root pages,
 * tests/, apps/, scripts/) and every other kind of name are judged here.
 *
 * KNOWN_GAPS lists the gaps of the tree today, each with its Markdown file,
 * its line and one sentence saying what is named and not declared. An unlisted
 * gap fails, a listed gap that is no longer found fails, and the scan must
 * collect at least the floors below, so it cannot pass by finding nothing.
 * The Markdown is not mended here.
 */

interface Gap {
  file: string;
  line: number;
  /** The name as the Markdown writes it: a package, a command or a specifier. */
  named: string;
  /** One sentence: what is named and not declared. */
  why: string;
}

/**
 * The gaps found when this test was added: none. Every name of a package of this tree the Markdown
 * gives was declared; the made-up page below shows each kind of gap being caught. Add an entry
 * here only for a gap that is to stay for a while, and remove it when its Markdown is mended.
 */
const KNOWN_GAPS: readonly Gap[] = [];

/** Packages in a scope of this tree that are built in another repository, each with where. */
const OTHER_REPOSITORIES: Readonly<Record<string, string>> = {
  '@opena2a/aim-core': 'local mode; built and published from packages/aim-core of opena2a-org/opena2a',
};

/** The fewest names of each kind the scan collects: a little under the 27, 79 and 30 it found when added. */
const FLOOR = { packages: 24, commands: 70, specifiers: 28 };

const REPO_ROOT = resolve(__dirname, '..', '..', '..');

const LEFT_OUT_DIRS = new Set([
  'node_modules', 'venv', '.venv', 'env', 'ENV', '__pycache__', 'site-packages',
  'dist', 'build', 'out', 'target', 'coverage', '.next', '.turbo', 'vendor',
]);

function rel(path: string): string {
  return relative(REPO_ROOT, path).split(sep).join('/');
}

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name);
    const st = lstatSync(path);
    if (st.isSymbolicLink()) continue;
    if (st.isDirectory()) {
      if (name === '.git' || LEFT_OUT_DIRS.has(name) || name.endsWith('.egg-info') || existsSync(join(path, 'pyvenv.cfg'))) continue;
      walk(path, out);
    } else if (st.isFile()) {
      out.push(path);
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// Manifests
// ---------------------------------------------------------------------------

interface Manifest {
  /** The package.json, from the repository's root. */
  file: string;
  /** Its folder, absolute. */
  dir: string;
  name: string;
  bin: Readonly<Record<string, string>>;
  exports: unknown;
  main: string | undefined;
  files: readonly string[] | undefined;
}

function unscoped(name: string): string {
  return name.startsWith('@') ? name.slice(name.indexOf('/') + 1) : name;
}

function scopeOf(name: string): string | undefined {
  return name.startsWith('@') && name.includes('/') ? name.slice(0, name.indexOf('/') + 1) : undefined;
}

function readManifest(path: string): Manifest | null {
  const json = JSON.parse(readFileSync(path, 'utf8')) as Record<string, unknown>;
  if (typeof json.name !== 'string') return null;
  const name = json.name;
  let bin: Record<string, string> = {};
  if (typeof json.bin === 'string') bin = { [unscoped(name)]: json.bin };
  else if (json.bin && typeof json.bin === 'object') bin = json.bin as Record<string, string>;
  return {
    file: rel(path),
    dir: dirname(path),
    name,
    bin,
    exports: json.exports,
    main: typeof json.main === 'string' ? json.main : undefined,
    files: Array.isArray(json.files) ? (json.files as string[]) : undefined,
  };
}

const allFiles = walk(REPO_ROOT);
const manifests: Manifest[] = allFiles
  .filter((p) => basename(p) === 'package.json')
  .map(readManifest)
  .filter((m): m is Manifest => m !== null);
const byName = new Map(manifests.map((m) => [m.name, m]));
const treeScopes = new Set(manifests.map((m) => scopeOf(m.name)).filter((s): s is string => s !== undefined));
const binOwners = new Map<string, Manifest>();
for (const m of manifests) for (const key of Object.keys(m.bin)) binOwners.set(key, m);

/** True when a package name is this tree's to declare. */
function isTreeName(name: string): boolean {
  if (byName.has(name)) return true;
  const scope = scopeOf(name);
  return scope !== undefined && treeScopes.has(scope) && !Object.prototype.hasOwnProperty.call(OTHER_REPOSITORIES, name);
}

/** The subpath keys of an `exports` field (`.`, `./arp`), for its string, conditions and subpath forms. */
function exportKeys(field: unknown): string[] {
  if (typeof field === 'string' || Array.isArray(field)) return ['.'];
  if (field && typeof field === 'object') {
    const keys = Object.keys(field);
    if (keys.length > 0 && keys.every((k) => k.startsWith('.'))) return keys;
    return ['.'];
  }
  return [];
}

/** Why a subpath (`.` or `./x`) of a package of this tree cannot be imported, or null when it can. */
function subpathRefused(m: Manifest, subpath: string): string | null {
  if (m.exports !== undefined) {
    const keys = exportKeys(m.exports);
    const ok = keys.some((k) => {
      const star = k.indexOf('*');
      if (star < 0) return k === subpath;
      return subpath.startsWith(k.slice(0, star)) && subpath.endsWith(k.slice(star + 1)) &&
        subpath.length >= k.length - 1;
    });
    return ok ? null : `${m.file} "exports" has no key ${subpath} (keys: ${keys.join(', ')})`;
  }
  if (subpath === '.') {
    return m.main !== undefined || existsSync(join(m.dir, 'index.js')) ? null : `${m.file} has no "exports", no "main" and no index.js`;
  }
  const path = subpath.slice(2);
  if (m.files !== undefined) {
    const published = m.files.some((f) => {
      const entry = f.replace(/^\.\//, '').replace(/\/$/, '');
      return path === entry || path.startsWith(`${entry}/`) || path.replace(/\.js$/, '') === entry.replace(/\.js$/, '');
    });
    if (!published) return `${m.file} has no "exports" and its "files" do not publish ${path}`;
  }
  const abs = join(m.dir, path);
  const found = [abs, `${abs}.js`, join(abs, 'index.js'), join(abs, 'package.json')].some((p) => existsSync(p));
  return found ? null : `${m.file} has no "exports" and its folder holds no ${path}`;
}

// ---------------------------------------------------------------------------
// Markdown
// ---------------------------------------------------------------------------

interface CodeText {
  /** 1-based line of the Markdown file where the text starts. */
  line: number;
  text: string;
  /** The fence's info tag, lower-cased; '' for a code span or an untagged block. */
  tag: string;
  span: boolean;
}

/** The fenced blocks and, outside them, the inline code spans of a Markdown text; HTML comments blanked. */
function codeTexts(markdown: string): CodeText[] {
  const src = markdown.replace(/<!--[\s\S]*?-->/g, (c) => c.replace(/[^\n]/g, ' '));
  const lines = src.split(/\r?\n/);
  const out: CodeText[] = [];
  let open: { char: string; length: number; indent: number; tag: string; start: number; body: string[] } | null = null;
  lines.forEach((text, i) => {
    if (open) {
      const close = text.match(/^(\s*)(`{3,}|~{3,})\s*$/);
      if (close && close[2][0] === open.char && close[2].length >= open.length) {
        out.push({ line: open.start, text: open.body.join('\n'), tag: open.tag, span: false });
        open = null;
        return;
      }
      const indent = open.indent;
      open.body.push(text.slice(0, indent).trim() === '' ? text.slice(indent) : text);
      return;
    }
    const fence = text.match(/^(\s*)(`{3,}|~{3,})\s*([^\s`{]*)/);
    if (fence) {
      open = { char: fence[2][0], length: fence[2].length, indent: fence[1].length, tag: fence[3].toLowerCase(), start: i + 2, body: [] };
      return;
    }
    for (const m of text.matchAll(/(`+)([^`]+?)\1(?!`)/g)) out.push({ line: i + 1, text: m[2], tag: '', span: true });
  });
  if (open !== null) {
    const last: { tag: string; start: number; body: string[] } = open;
    out.push({ line: last.start, text: last.body.join('\n'), tag: last.tag, span: false });
  }
  return out;
}

/** The command lines of a code text: continuation lines joined, each with its 1-based Markdown line. */
function commandLines(code: CodeText): { line: number; text: string }[] {
  const lines = code.text.split('\n');
  const out: { line: number; text: string }[] = [];
  for (let i = 0; i < lines.length; i++) {
    const start = i;
    let text = lines[i];
    while (/\\\s*$/.test(text) && i + 1 < lines.length) text = text.replace(/\\\s*$/, ' ') + lines[++i];
    out.push({ line: code.line + start, text });
  }
  return out;
}

/** The words of each command of a line: cut at `&&`, `||`, `;`, `|`, `(`, `)`, a `#` comment dropped, quotes taken off. */
function commandsOf(text: string): string[][] {
  const body = text.replace(/(^|\s)#.*$/, '$1');
  return body
    .split(/&&|\|\||[;|()]/)
    .map((c) => c.trim().split(/\s+/).filter(Boolean).map((w) => w.replace(/^["']+|["']+$/g, '')))
    .filter((words) => words.length > 0);
}

/** The words of a command from its command word on: a `$ ` / `> ` prompt, `VAR=value` words and `sudo` dropped. */
function fromCommandWord(words: string[]): string[] {
  let i = 0;
  if (words[i] === '$' || words[i] === '>' || words[i] === '%') i++;
  while (i < words.length && (/^[A-Za-z_][A-Za-z0-9_]*=/.test(words[i]) || words[i] === 'sudo')) i++;
  return words.slice(i);
}

/** Split `name@version` or `@scope/name@version` into its name. */
function nameOfSpec(spec: string): string {
  const at = spec.indexOf('@', spec.startsWith('@') ? 1 : 0);
  return at <= 0 ? spec : spec.slice(0, at);
}

/** True for a word that reads as an npm package name (not a path, URL, placeholder or variable). */
function looksLikePackage(word: string): boolean {
  return /^(?:@[a-z0-9][\w.-]*\/)?[a-z0-9][\w.-]*(?:@[^\s]*)?$/i.test(word) && !/^\d/.test(word);
}

interface Found {
  file: string;
  line: number;
  named: string;
}

interface PackageName extends Found {
  name: string;
  /** `install` for an install line, `npx` for the package an npx line runs. */
  via: 'install' | 'npx';
}

interface CommandName extends Found {
  /** The command; undefined when an npx line runs a package's default bin. */
  command: string | undefined;
  /** The package it is the bin of, when the Markdown says which. */
  pkg: string | undefined;
}

interface Specifier extends Found {
  name: string;
  subpath: string;
}

const INSTALL = new Set(['npm install', 'npm i', 'npm add', 'yarn add', 'pnpm add']);
const NPX_FLAGS_WITH_VALUE = new Set(['-p', '--package', '-c', '--call', '--cache', '--registry', '--userconfig']);

function scanCommands(file: string, codes: CodeText[], packages: PackageName[], commands: CommandName[]): void {
  for (const code of codes) {
    if (!code.span && code.tag !== '' && !/^(bash|sh|shell|zsh|console|shell-session|terminal|text|cmd|powershell|ps1)$/.test(code.tag)) continue;
    for (const { line, text } of commandLines(code)) {
      for (const raw of commandsOf(text)) {
        const words = fromCommandWord(raw);
        if (words.length === 0) continue;
        const head = `${words[0]} ${words[1] ?? ''}`.trim();
        if (INSTALL.has(head)) {
          for (const word of words.slice(2)) {
            if (word.startsWith('-') || !looksLikePackage(word)) continue;
            packages.push({ file, line, named: word, name: nameOfSpec(word), via: 'install' });
          }
          continue;
        }
        if (words[0] === 'npx') {
          let pkg: string | undefined;
          let i = 1;
          for (; i < words.length; i++) {
            const w = words[i];
            if (w === '--') { i++; break; }
            if (w.startsWith('--package=')) { pkg = w.slice('--package='.length); continue; }
            if (w === '-p' || w === '--package') { pkg = words[++i]; continue; }
            if (NPX_FLAGS_WITH_VALUE.has(w)) { i++; continue; }
            if (!w.startsWith('-')) break;
          }
          const target = words[i];
          if (target === undefined || !looksLikePackage(target)) continue;
          if (pkg !== undefined) {
            if (looksLikePackage(pkg)) packages.push({ file, line, named: pkg, name: nameOfSpec(pkg), via: 'npx' });
            commands.push({ file, line, named: `npx -p ${pkg} ${target}`, command: target, pkg: nameOfSpec(pkg) });
          } else if (isTreeName(nameOfSpec(target))) {
            packages.push({ file, line, named: target, name: nameOfSpec(target), via: 'npx' });
            commands.push({ file, line, named: `npx ${target}`, command: undefined, pkg: nameOfSpec(target) });
          } else {
            // npx runs an installed bin of that name first: a bin of this tree, or another package's.
            commands.push({ file, line, named: `npx ${target}`, command: nameOfSpec(target), pkg: undefined });
          }
          continue;
        }
        if (binOwners.has(words[0])) {
          commands.push({ file, line, named: words[0], command: words[0], pkg: binOwners.get(words[0])!.name });
        }
      }
    }
  }
}

/** Code spans prose calls a command or bin of a package of this tree. */
function scanProseCommands(file: string, markdown: string, commands: CommandName[]): void {
  const lines = markdown.split(/\r?\n/);
  let inFence: string | null = null;
  lines.forEach((text, i) => {
    const fence = text.match(/^\s*(`{3,}|~{3,})/);
    if (fence) {
      if (inFence === null) inFence = fence[1][0];
      else if (fence[1][0] === inFence) inFence = null;
      return;
    }
    if (inFence !== null) return;
    const owners = manifests.filter(
      (m) => Object.keys(m.bin).length > 0 &&
        (text.includes(m.name) || (rel(m.dir) === 'sdk/typescript' && /TypeScript SDK/.test(text))),
    );
    if (owners.length !== 1) return;
    const claims = [
      ...text.matchAll(/`([a-z][\w-]*)`\s+(?:command|bin|CLI)\b/g),
      ...text.matchAll(/\b(?:command|bin|CLI)\s+`([a-z][\w-]*)`/g),
    ];
    for (const m of claims) {
      commands.push({ file, line: i + 1, named: m[1], command: m[1], pkg: owners[0].name });
    }
  });
}

const CODE_TAGS = new Set(['js', 'javascript', 'jsx', 'mjs', 'cjs', 'ts', 'typescript', 'tsx']);
const BUILTINS = new Set(builtinModules);

function scanSpecifiers(file: string, codes: CodeText[], specifiers: Specifier[]): void {
  for (const code of codes) {
    if (code.span || !CODE_TAGS.has(code.tag)) continue;
    const jsx = code.tag === 'tsx' || code.tag === 'jsx';
    const sf = ts.createSourceFile(`block.${jsx ? 'tsx' : 'ts'}`, code.text, ts.ScriptTarget.Latest, true,
      jsx ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
    const add = (node: ts.Node, spec: string) => {
      if (spec.startsWith('.') || spec.startsWith('/') || spec.startsWith('node:') || /^[a-z]+:/i.test(spec)) return;
      const parts = spec.split('/');
      const nameParts = spec.startsWith('@') ? 2 : 1;
      if (parts.length < nameParts || parts.slice(0, nameParts).some((p) => p === '')) return;
      const name = parts.slice(0, nameParts).join('/');
      if (BUILTINS.has(name) || !looksLikePackage(name)) return;
      const rest = parts.slice(nameParts).join('/');
      const line = code.line + sf.getLineAndCharacterOfPosition(node.getStart(sf)).line;
      specifiers.push({ file, line, named: spec, name, subpath: rest === '' ? '.' : `./${rest}` });
    };
    const visit = (node: ts.Node): void => {
      if ((ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) && node.moduleSpecifier && ts.isStringLiteral(node.moduleSpecifier)) {
        add(node, node.moduleSpecifier.text);
      } else if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference) &&
        ts.isStringLiteral(node.moduleReference.expression)) {
        add(node, node.moduleReference.expression.text);
      } else if (ts.isCallExpression(node) && node.arguments.length >= 1 && ts.isStringLiteralLike(node.arguments[0]) &&
        (node.expression.kind === ts.SyntaxKind.ImportKeyword ||
          (ts.isIdentifier(node.expression) && node.expression.text === 'require'))) {
        add(node, node.arguments[0].text);
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }
}

// ---------------------------------------------------------------------------
// Judging
// ---------------------------------------------------------------------------

/** Markdown whose `@opena2a/` install names the three install-coordinate tests hold. */
function installHeldElsewhere(file: string): boolean {
  return !file.includes('/') || /^(docs|examples|sdk|infrastructure|tests|apps)\//.test(file);
}

/** Markdown whose imports of the TypeScript SDK by its exact name tests/docs-typescript-imports.test.ts holds. */
function sdkImportHeldElsewhere(file: string): boolean {
  return file === 'README.md' || /^(docs|examples|sdk|infrastructure)\//.test(file);
}

const SDK = manifests.find((m) => rel(m.dir) === 'sdk/typescript');

interface Names {
  packages: PackageName[];
  commands: CommandName[];
  specifiers: Specifier[];
}

interface Verdict {
  gaps: Gap[];
  notOfTree: number;
  heldElsewhere: number;
}

/** The three kinds of name in the given Markdown texts, keyed by their path from the root. */
function scan(pages: ReadonlyMap<string, string>): Names {
  const names: Names = { packages: [], commands: [], specifiers: [] };
  for (const [file, markdown] of pages) {
    const codes = codeTexts(markdown);
    scanCommands(file, codes, names.packages, names.commands);
    scanProseCommands(file, markdown, names.commands);
    scanSpecifiers(file, codes, names.specifiers);
  }
  return names;
}

function judge({ packages, commands, specifiers }: Names): Verdict {
  const gaps: Gap[] = [];
  let notOfTree = 0;
  let heldElsewhere = 0;
  const noManifest = (name: string) =>
    `${name} is in the ${scopeOf(name)} scope of this tree, but no package.json of the tree is named so`;

  for (const p of packages) {
    if (!isTreeName(p.name)) { notOfTree++; continue; }
    if (p.via === 'install' && p.name.startsWith('@opena2a/') && installHeldElsewhere(p.file)) { heldElsewhere++; continue; }
    if (!byName.has(p.name)) gaps.push({ file: p.file, line: p.line, named: p.named, why: noManifest(p.name) });
  }

  for (const c of commands) {
    if (c.pkg === undefined) {
      if (c.command !== undefined && !binOwners.has(c.command)) notOfTree++;
      continue;
    }
    if (!isTreeName(c.pkg)) { notOfTree++; continue; }
    const m = byName.get(c.pkg);
    if (!m) continue; // the package name is judged above
    const keys = Object.keys(m.bin);
    if (c.command === undefined) {
      if (!keys.includes(unscoped(m.name)) && keys.length !== 1) {
        gaps.push({
          file: c.file, line: c.line, named: c.named,
          why: `npx runs ${m.name}'s default bin, but ${m.file} has ${keys.length === 0 ? 'no "bin"' : `bins ${keys.join(', ')} and none named ${unscoped(m.name)}`}`,
        });
      }
    } else if (!keys.includes(c.command)) {
      gaps.push({
        file: c.file, line: c.line, named: c.named,
        why: `${c.command} is named as a command of ${m.name}, but ${m.file} "bin" has ${keys.length === 0 ? 'no keys' : `only ${keys.join(', ')}`}`,
      });
    }
  }

  for (const s of specifiers) {
    if (!isTreeName(s.name)) { notOfTree++; continue; }
    const m = byName.get(s.name);
    if (!m) { gaps.push({ file: s.file, line: s.line, named: s.named, why: noManifest(s.name) }); continue; }
    if (m === SDK && sdkImportHeldElsewhere(s.file)) { heldElsewhere++; continue; }
    const refused = subpathRefused(m, s.subpath);
    if (refused) gaps.push({ file: s.file, line: s.line, named: s.named, why: `${s.subpath} of ${m.name} cannot be imported: ${refused}` });
  }

  return { gaps, notOfTree, heldElsewhere };
}

const key = (g: Pick<Gap, 'file' | 'line' | 'named'>) => `${g.file}:${g.line} ${g.named}`;

const pages = new Map(
  allFiles.filter((p) => /\.(md|markdown)$/i.test(p)).map((p) => [rel(p), readFileSync(p, 'utf8')] as const),
);
const names = scan(pages);
const verdict = judge(names);

/** A made-up page outside the folders other tests read, with one good and one bad name of each kind. */
const MADE_UP = [
  'The TypeScript SDK installs an `aim-arp` command, and its `aim-arp-x` command too.',
  '',
  '```bash',
  '$ npm install --save @opena2a/aim-sdk@1.0.0 left-pad @opena2a/aim-sdkk',
  'npx -y @opena2a/aim-sdk init && npx -p @opena2a/aim-sdk aim-arpp telemetry',
  'AIM_URL=http://localhost:8080 aim-arp telemetry status',
  '```',
  '',
  '```ts',
  "import { AIMClient } from '@opena2a/aim-sdk';",
  "import { AgentRuntimeProtection } from '@opena2a/aim-sdk/arp';",
  "import { x } from '@opena2a/aim-sdk/src/client';",
  "const fs = require('node:fs'); const path = require('path'); const y = await import('./local');",
  "import { Button } from '@/components/ui/button';",
  "import { AIMCore } from '@opena2a/aim-core';",
  '```',
].join('\n');

describe('npm names the Markdown gives are declared in package.json', () => {
  console.log(
    `markdown-npm-names-declared: ${names.packages.length} package names, ${names.commands.length} commands, ` +
      `${names.specifiers.length} module specifiers from ${pages.size} Markdown files and ${manifests.length} ` +
      `package.json files; ${verdict.notOfTree} names of packages not of this tree (not judged), ` +
      `${verdict.heldElsewhere} left to the tests that hold them, ${verdict.gaps.length} gaps`,
  );

  it('reads the TypeScript SDK manifest with its bin and exports, and no installed package', () => {
    expect(SDK?.name).toBe('@opena2a/aim-sdk');
    expect(SDK!.bin).toHaveProperty('aim-arp');
    expect(exportKeys(SDK!.exports)).toEqual(expect.arrayContaining(['.', './arp', './express', './fastify']));
    expect(manifests.every((m) => !m.file.split('/').includes('node_modules'))).toBe(true);
    expect(pages.has('README.md') && pages.has('sdk/typescript/README.md')).toBe(true);
  });

  it('judges a subpath by exports, and by files and the folder where there are no exports', () => {
    expect(subpathRefused(SDK!, '.')).toBeNull();
    expect(subpathRefused(SDK!, './arp')).toBeNull();
    expect(subpathRefused(SDK!, './dist/index.js')).not.toBeNull();
    const noExports: Manifest = { ...SDK!, exports: undefined, files: ['express', 'README.md'] };
    expect(subpathRefused(noExports, './express')).toBeNull();
    expect(subpathRefused(noExports, './arp')).not.toBeNull();
    expect(subpathRefused({ ...noExports, files: undefined }, './no-such-folder')).not.toBeNull();
  });

  it('collects and judges each kind on a made-up page', () => {
    const made = scan(new Map([['scripts/made-up.md', MADE_UP]]));
    expect(made.packages.map((p) => `${p.line} ${p.name} ${p.via}`)).toEqual([
      '4 @opena2a/aim-sdk install', '4 left-pad install', '4 @opena2a/aim-sdkk install',
      '5 @opena2a/aim-sdk npx', '5 @opena2a/aim-sdk npx',
    ]);
    expect(made.commands.map((c) => `${c.line} ${c.command ?? '(default bin)'} ${c.pkg}`)).toEqual([
      '1 aim-arp @opena2a/aim-sdk', '5 (default bin) @opena2a/aim-sdk', '5 aim-arpp @opena2a/aim-sdk', '6 aim-arp @opena2a/aim-sdk',
      '1 aim-arp @opena2a/aim-sdk', '1 aim-arp-x @opena2a/aim-sdk',
    ]);
    expect(made.specifiers.map((s) => `${s.line} ${s.name} ${s.subpath}`)).toEqual([
      '10 @opena2a/aim-sdk .', '11 @opena2a/aim-sdk ./arp', '12 @opena2a/aim-sdk ./src/client',
      '15 @opena2a/aim-core .',
    ]);
    const judged = judge(made);
    expect(judged.gaps.map(key)).toEqual([
      'scripts/made-up.md:4 @opena2a/aim-sdkk',
      'scripts/made-up.md:5 npx -p @opena2a/aim-sdk aim-arpp',
      'scripts/made-up.md:1 aim-arp-x',
      'scripts/made-up.md:12 @opena2a/aim-sdk/src/client',
    ]);
    // left-pad and @opena2a/aim-core are not of this tree.
    expect(judged.notOfTree).toBe(2);
    expect(judged.heldElsewhere).toBe(0);
    // The same page under docs/: its @opena2a install name and SDK imports are left to the tests that hold them.
    const asDocs = judge(scan(new Map([['docs/made-up.md', MADE_UP]])));
    expect(asDocs.heldElsewhere).toBe(5);
    expect(asDocs.gaps.map((g) => g.named)).toEqual(['npx -p @opena2a/aim-sdk aim-arpp', 'aim-arp-x']);
  });

  it('collects at least the floor of each kind', () => {
    expect(names.packages.length).toBeGreaterThanOrEqual(FLOOR.packages);
    expect(names.commands.length).toBeGreaterThanOrEqual(FLOOR.commands);
    expect(names.specifiers.length).toBeGreaterThanOrEqual(FLOOR.specifiers);
  });

  it('every gap is listed', () => {
    const listed = new Set(KNOWN_GAPS.map(key));
    expect(verdict.gaps.filter((g) => !listed.has(key(g))).map((g) => `${key(g)}: ${g.why}`)).toEqual([]);
  });

  it('every listed gap is still a gap', () => {
    const found = new Set(verdict.gaps.map(key));
    expect(KNOWN_GAPS.map(key).filter((k) => !found.has(k))).toEqual([]);
  });
});
