#!/usr/bin/env node
// Holds the statements a repository's pages make about its product to the
// tests that prove them.
//
// docs/claims.json is the index. It names the pages and which of their
// statements are claims, and lists one entry per claim:
//
//   {
//     "schemaVersion": 1,
//     "pages": [
//       { "path": "README.md", "section": "What you can do",
//         "statements": ["list", "table", "prose"] }
//     ],
//     "retiredIds": [],
//     "suites": [
//       { "path": "tests", "command": "npx vitest run" }
//     ],
//     "claims": [
//       { "id": "TOOL-README-001", "page": "README.md", "kind": "does",
//         "textHash": "sha256:<64 hex characters>",
//         "proof": { "path": "tests/a.test.ts", "name": "the test's name" } },
//       { "id": "TOOL-README-002", "page": "README.md", "kind": "blocks",
//         "textHash": "sha256:...", "proof": null, "reason": "why no test" }
//     ]
//   }
//
// On a page, a claim's id is an HTML comment directly after the statement:
//
//   - The tool blocks a call it was not granted.<!--claim:TOOL-README-002-->
//
// `statements` says what a page's claims are:
//   list           each sentence of each bulleted or numbered list item
//   table          each table row below a header
//   numbered-rows  each table row whose first cell is a number
//   prose          each sentence of each paragraph
// `section` limits a page to the section under that heading, with its
// subsections. Without it the whole page is read. Fenced code is never read.
//
// `kind` is one of does, blocks, records, integrates.
//
// `textHash` is the SHA-256 of the statement as written in Markdown, without
// its id and with each run of whitespace as one space.
//
// `proof.name` is, by the language of `proof.path`:
//   Go                       the test function
//   Python                   the test function, or Class::function
//   Java                     the test method
//   JavaScript, TypeScript   the title of the it() or test() call
//
// `suites` says where the proofs are run: each is a folder and the command a
// test job runs in it. A proof belongs to the nearest suite above its file,
// and a proof under no suite is not run.
//
// The check fails, naming the claim, when a statement has no id, an id is not
// in the index or not on the page, an id is used twice, a retired id is used
// again, a text hash differs, a proof is missing with no reason, or a named
// test does not exist, can skip itself or is not run. It reads the tests and
// does not run them: whether they pass is for the suites they belong to.
//
// A test counts as skipped when a skip marker covers it, or when it or a
// helper, fixture or conftest hook it runs under calls the runner's skip.
//
// A test counts as not run when the configuration of its runner, or the
// command of its suite, leaves it out:
//   pytest   pytest.ini, pyproject.toml, tox.ini or setup.cfg: addopts (-m,
//            -k, --ignore, --ignore-glob, --deselect), testpaths, python_files,
//            python_classes, python_functions; the same options and file
//            arguments in the command; collect_ignore and collect_ignore_glob
//            written as a list of strings in a conftest.py
//   go test  build tags the command does not pass with -tags, a file name that
//            ends in a platform, a folder or file go leaves out, no go.mod, a
//            TestMain that does not call Run; -run, -skip and the packages of
//            the command
//   maven    pom.xml outside its profiles: skipTests, maven.test.skip,
//            testFailureIgnore, and surefire's skip, includes, excludes,
//            groups and excludedGroups; the test source folder and surefire's
//            class names; -Dtest, -Dgroups, -DexcludedGroups, -DskipTests and
//            -Dmaven.test.skip in the command
//   vitest,  include and exclude of the test block of vitest.config.* or
//   jest     vite.config.*, testMatch and testPathIgnorePatterns of
//            jest.config.*; --exclude, -t and file arguments in the command; a
//            command `npm test` or `npm run <script>` is read as that script
//            of the suite's package.json
// A command or a configuration file of another runner fails the proof rather
// than passing it. The check runs no code, so it does not see what is decided
// when a run starts: a collect_ignore that a conftest.py computes when it is
// imported, an environment variable such as PYTEST_ADDOPTS, a plugin.
//
// Exit status:
//   0  the index holds; one line on standard output counts the claims
//   1  one or more findings on standard error, one a line, and no count
//   2  the index or a page could not be read
//
// Node built-ins only, so no install step has to run before it.
//
// Usage:
//   node scripts/check-claims.mjs [--root <dir>] [--index <file>]

import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const KINDS = ['does', 'blocks', 'records', 'integrates'];
const STATEMENT_FORMS = ['list', 'table', 'numbered-rows', 'prose'];
const ID = /^[A-Z][A-Z0-9]*(?:-[A-Z0-9]+)*-\d{3}$/;
const MARKER = /[ \t]*<!--\s*claim:\s*([^\s>]*?)\s*-->/g;
const HASH = /^sha256:[0-9a-f]{64}$/;

class Unreadable extends Error {}

// ---------------------------------------------------------------------------
// Pages
// ---------------------------------------------------------------------------

const FENCE = /^\s*(`{3,}|~{3,})/;
const HEADING = /^(#{1,6})\s+(.*?)\s*#*\s*$/;
const LIST_ITEM = /^\s*(?:[-*+]|\d+[.)])\s+/;
const TABLE_ROW = /^\s*\|/;
const DELIMITER_ROW = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;

/** The blocks of a page: list items, table rows below a header, paragraphs. */
export function blocksOf(text, section) {
  const blocks = [];
  let fence = null;
  let level = section === undefined ? 0 : null; // heading level read, null outside
  let found = section === undefined;
  let open = null;
  let table = 0; // rows seen of the current table
  let blank = true;

  text.split('\n').forEach((line, index) => {
    const mark = FENCE.exec(line);
    if (fence) {
      if (mark && mark[1][0] === fence[0] && mark[1].length >= fence.length) fence = null;
      return;
    }
    if (mark) {
      fence = mark[1];
      open = null;
      return;
    }
    const heading = HEADING.exec(line);
    if (heading) {
      open = null;
      table = 0;
      if (section !== undefined) {
        if (level !== null && heading[1].length <= level) level = null;
        if (level === null && heading[2] === section) {
          level = heading[1].length;
          found = true;
        }
      }
      return;
    }
    if (level === null) return;
    if (!line.trim()) {
      if (open?.form === 'prose') open = null;
      table = 0;
      blank = true;
      return;
    }
    const start = { line: index + 1, text: line };
    if (TABLE_ROW.test(line)) {
      open = null;
      table += 1;
      if (table > 1 && !DELIMITER_ROW.test(line)) blocks.push({ form: 'table', ...start });
    } else if (LIST_ITEM.test(line)) {
      open = { form: 'list', line: index + 1, text: line.replace(LIST_ITEM, '') };
      blocks.push(open);
    } else if (open && (!blank || /^\s{2,}/.test(line))) {
      open.text += `\n${line}`;
    } else {
      open = { form: 'prose', ...start };
      blocks.push(open);
    }
    blank = false;
  });
  return { blocks, found };
}

/** Same-length copy of text with code, link targets and quotations blanked. */
function blankInline(text) {
  const blank = (match) => 'x'.repeat(match.length);
  return text
    .replace(/(`+)[\s\S]*?\1/g, blank)
    .replace(/\]\([^)\s]*\)/g, blank)
    .replace(/"[^"]*"/g, blank);
}

/** [start, end) of each sentence of text. */
function sentencesOf(text) {
  const blanked = blankInline(text);
  const ranges = [];
  let start = 0;
  for (const end of blanked.matchAll(/(?<!\b(?:e\.g|i\.e|etc|vs))[.!?][)\]]*(?=\s+[A-Z0-9x[(*_])/g)) {
    ranges.push([start, end.index + end[0].length]);
    start = end.index + end[0].length;
  }
  ranges.push([start, text.length]);
  return ranges;
}

export const normalise = (text) => text.replace(/\s+/g, ' ').trim();
export const hashOf = (text) => `sha256:${createHash('sha256').update(normalise(text), 'utf8').digest('hex')}`;

/** The statements of a block, each with the ids written directly after it. */
export function statementsOf(block) {
  const ids = [];
  let removed = 0;
  const text = block.text.replace(MARKER, (match, id, offset) => {
    ids.push({ id, at: offset - removed });
    removed += match.length;
    return '';
  });
  // A table row is one statement: its cells are not sentences of their own.
  const ranges = block.form === 'table' ? [[0, text.length]] : sentencesOf(text);
  return ranges.map(([start, end], i) => {
    const next = i + 1 < ranges.length ? ranges[i + 1][0] : Infinity;
    const last = i + 1 === ranges.length;
    return {
      line: block.line + (text.slice(0, start).match(/\n/g) ?? []).length,
      text: normalise(text.slice(start, end)),
      ids: ids.filter(({ at }) => (at > start || (start === 0 && at === 0)) && (last || at <= next)).map(({ id }) => id),
    };
  }).filter(({ text: statement, ids: own }) => statement || own.length);
}

export function isClaim(block, forms) {
  if (forms.includes(block.form)) return true;
  return block.form === 'table' && forms.includes('numbered-rows') && /^\s*\|\s*\d+\s*\|/.test(block.text);
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

/**
 * Same-length copy of source with comments and the insides of strings blanked,
 * newlines kept, so that a name in a comment is not a test and a brace in a
 * string is not a block.
 */
export function maskSource(source, language) {
  const out = source.split('');
  const blank = (from, to) => {
    for (let i = from; i < to && i < out.length; i += 1) if (out[i] !== '\n') out[i] = ' ';
  };
  const until = (from, close, escapes) => {
    let i = from;
    while (i < source.length && !source.startsWith(close, i)) i += escapes && source[i] === '\\' ? 2 : 1;
    return Math.min(i, source.length);
  };
  let i = 0;
  let previous = ''; // last character that is not a space, to tell a regex from a division
  while (i < source.length) {
    const c = source[i];
    const line = language === 'python' ? c === '#' : source.startsWith('//', i);
    if (line) {
      const end = until(i, '\n', false);
      blank(i, end);
      i = end;
      continue;
    }
    if (language !== 'python' && source.startsWith('/*', i)) {
      const end = until(i + 2, '*/', false) + 2;
      blank(i, end);
      i = end;
      continue;
    }
    const triple = language === 'python' || language === 'java'
      ? ['"""', "'''"].find((quote) => source.startsWith(quote, i))
      : undefined;
    const regex = language === 'javascript' && c === '/' && /[(,=:[!&|?{};\n]|^$/.test(previous);
    const quote = triple ?? (regex ? '/' : [`"`, `'`, '`'].includes(c) ? c : undefined);
    if (quote) {
      const raw = language === 'go' && quote === '`';
      let end = until(i + quote.length, quote, !raw);
      // A one-line string that is not closed on its line is not a string.
      const oneLine = !triple && quote !== '`';
      const newline = source.indexOf('\n', i);
      if (oneLine && newline !== -1 && newline < end) end = i;
      if (end > i) {
        blank(i + quote.length, end);
        i = end + quote.length;
        previous = quote;
        continue;
      }
    }
    if (!/\s/.test(c)) previous = c;
    i += 1;
  }
  return out.join('');
}

/** Index after the bracket that closes the one at `at`. */
function closing(masked, at) {
  const pairs = { '(': ')', '{': '}', '[': ']' };
  const stack = [];
  for (let i = at; i < masked.length; i += 1) {
    if (pairs[masked[i]]) stack.push(pairs[masked[i]]);
    else if (masked[i] === stack[stack.length - 1]) {
      stack.pop();
      if (!stack.length) return i + 1;
    }
  }
  return masked.length;
}

/**
 * The first function among `start` and what it uses, by name, for which `skips`
 * says it skips. Functions are { name, text, method }.
 */
function reachesSkip(start, functions, skips) {
  const seen = new Set();
  const queue = [...start];
  while (queue.length) {
    const fn = queue.shift();
    if (seen.has(fn)) continue;
    seen.add(fn);
    if (skips(fn.text)) return fn;
    fn.words ??= new Set(fn.text.match(/\.?\b[A-Za-z_]\w*/g) ?? []);
    for (const other of functions) {
      if (!seen.has(other) && fn.words.has(other.method ? `.${other.name}` : other.name)) queue.push(other);
    }
  }
  return null;
}

/** fn, with its answer kept for each first argument for the life of the process. */
function kept(fn) {
  const answers = new Map();
  return (key, ...rest) => {
    if (!answers.has(key)) answers.set(key, fn(key, ...rest));
    return answers.get(key);
  };
}

// ---------------------------------------------------------------------------
// What a runner is told to run
// ---------------------------------------------------------------------------

const under = (file, folder) => folder === '.' || file === folder || file.startsWith(`${folder}/`);
const within = (folder, file) => path.posix.relative(folder, file);

/** The words of a command line or an option string, quotes taken off. */
export function wordsOf(text) {
  const words = [];
  for (const m of text.replace(/\\\n/g, ' ').matchAll(/(?:[^\s"']+|"[^"]*"|'[^']*')+/g)) {
    words.push(m[0].replace(/"([^"]*)"|'([^']*)'/g, (_all, double, single) => double ?? single));
  }
  return words;
}

/** A glob as a regular expression: **, *, ?, [abc] and {a,b}. */
function globOf(glob) {
  let out = '';
  let braces = 0;
  for (let i = 0; i < glob.length; i += 1) {
    const c = glob[i];
    const close = c === '[' ? glob.indexOf(']', i + 2) : -1;
    if (c === '*' && glob[i + 1] === '*') {
      i += 1;
      if (glob[i + 1] === '/') {
        i += 1;
        out += '(?:.*/)?';
      } else out += '.*';
    } else if (c === '*') out += '[^/]*';
    else if (c === '?') out += '[^/]';
    else if (close !== -1) {
      out += `[${glob.slice(i + 1, close).replace(/^!/, '^').replace(/\\/g, '\\\\')}]`;
      i = close;
    } else if (c === '{') {
      braces += 1;
      out += '(?:';
    } else if (c === '}' && braces) {
      braces -= 1;
      out += ')';
    } else if (c === ',' && braces) out += '|';
    else out += c.replace(/[.+^$()|\\[\]{}]/g, '\\$&');
  }
  return new RegExp(`^${out}$`);
}

const matches = (glob, file) => globOf(glob.replace(/^\.\//, '')).test(file);

/** Whether a pattern given on a command line finds text; one that cannot be read finds nothing. */
function finds(pattern, text) {
  try {
    return new RegExp(pattern).test(text);
  } catch {
    return false;
  }
}

/** Whether an expression of names joined by and, or, not and brackets holds. */
export function holds(expression, has) {
  const tokens = expression.match(/\(|\)|[^\s()]+/g) ?? [];
  let i = 0;
  let either;
  const one = () => {
    if (tokens[i] === 'not') {
      i += 1;
      return !one();
    }
    if (tokens[i] === '(') {
      i += 1;
      const value = either();
      i += 1;
      return value;
    }
    i += 1;
    return has(tokens[i - 1] ?? '');
  };
  const both = () => {
    let value = one();
    while (tokens[i] === 'and') {
      i += 1;
      const next = one();
      value = value && next;
    }
    return value;
  };
  either = () => {
    let value = both();
    while (tokens[i] === 'or') {
      i += 1;
      const next = both();
      value = value || next;
    }
    return value;
  };
  return either();
}

/**
 * What follows the runner on a command line, up to the next command: `rest`,
 * and in `files` the words of it that are neither options nor the value of
 * one of the options `taking` lists.
 */
function argumentsOf(words, runner, taking = []) {
  const at = words.findIndex(runner);
  const rest = [];
  const files = [];
  for (let i = at + 1; at !== -1 && i < words.length && !/^(?:&&|\|\|?|;)$/.test(words[i]); i += 1) {
    rest.push(words[i]);
    if (!words[i].startsWith('-')) files.push(words[i]);
    else if (taking.includes(words[i]) && i + 1 < words.length) {
      i += 1;
      rest.push(words[i]);
    }
  }
  return { rest, files };
}

/** Each value given to one of the options `names`, in order, with the source it was given in. */
function given(sources, ...names) {
  const values = [];
  for (const source of sources) {
    for (let i = 0; i < source.words.length; i += 1) {
      const word = source.words[i];
      const name = names.find((n) => word === n || word.startsWith(`${n}=`));
      if (name === undefined) continue;
      if (word !== name) values.push({ ...source, value: word.slice(name.length + 1) });
      else if (i + 1 < source.words.length) {
        i += 1;
        values.push({ ...source, value: source.words[i] });
      }
    }
  }
  return values;
}

const COMMAND = 'in the command of its suite';

/** The nearest folder at or above `file`'s for which `find` answers, with the answer. */
function above(file, find) {
  for (let folder = path.posix.dirname(file); ; folder = path.posix.dirname(folder)) {
    const found = find(folder);
    if (found) return { folder, found };
    if (folder === '.') return null;
  }
}

const skipReason = (test, fn) => (fn === test ? 'it calls skip' : `its helper ${fn.name} calls skip`);

const goFunctions = kept((file) => {
  const masked = maskSource(fs.readFileSync(file, 'utf8'), 'go');
  return [...masked.matchAll(/^func\s+(\([^)]*\)\s*)?(\w+)\s*(?:\[[^\]]*\])?\(/gm)].map((m) => {
    const body = masked.indexOf('{', closing(masked, m.index + m[0].length - 1));
    return { name: m[2], method: Boolean(m[1]), text: masked.slice(m.index, closing(masked, body)) };
  });
});

const GO_PLATFORMS = ('aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 '
  + 'windows zos 386 amd64 arm arm64 loong64 mips mips64 mips64le mipsle ppc64 ppc64le riscv64 s390x wasm').split(' ');
const GO_TAKING = ['run', 'skip', 'tags', 'timeout', 'count', 'cpu', 'parallel', 'p', 'coverprofile', 'covermode', 'coverpkg',
  'bench', 'benchtime', 'o', 'exec', 'shuffle', 'fuzz', 'list', 'outputdir', 'ldflags', 'gcflags', 'mod', 'vet']
  .flatMap((flag) => [`-${flag}`, `--${flag}`]);

/** The build constraint of a Go file that the tags given do not meet, or null. */
function goConstraint(source, tags) {
  const header = source.split(/^package\s/m)[0];
  const has = (tag) => tags.includes(tag) || /^go1\.\d+$/.test(tag);
  for (const line of header.split('\n')) {
    const modern = /^\/\/go:build\s+(.*)$/.exec(line);
    const old = /^\/\/\s*\+build\s+(.*)$/.exec(line);
    const expression = modern
      ? modern[1].replace(/&&/g, ' and ').replace(/\|\|/g, ' or ').replace(/!/g, ' not ')
      // The old form: a space is or, a comma is and.
      : old && old[1].trim().split(/\s+/).map((option) => `(${option.replace(/,/g, ' and ').replace(/!/g, ' not ')})`).join(' or ');
    if (expression && !holds(expression, has)) return (modern ?? old)[1].trim();
  }
  return null;
}

function goProblem(root, file, name, suite) {
  const full = path.join(root, file);
  const source = fs.readFileSync(full, 'utf8');
  const test = file.endsWith('_test.go') && /^Test(?![a-z])/.test(name)
    ? goFunctions(full).find((fn) => fn.name === name && !fn.method)
    : undefined;
  if (!test) return 'does not exist';

  const folder = path.dirname(full);
  const base = path.posix.basename(file);
  const left = path.posix.dirname(file).split('/').find((part) => part === 'testdata' || part === 'vendor' || /^[._]./.test(part));
  if (left) return `is not run: go leaves out the folder ${left}`;
  if (/^[._]/.test(base)) return 'is not run: go leaves out a file whose name starts with . or _';
  const platform = base.replace(/_test\.go$/, '').split('_').slice(1).pop();
  if (GO_PLATFORMS.includes(platform)) return `is not run: its file name limits it to ${platform}`;
  const module = above(file, (at) => fs.existsSync(path.join(root, at, 'go.mod')));
  if (!module) return 'is not run: its file is in no Go module';
  if (module.folder !== suite.path && under(module.folder, suite.path)) {
    return `is not run: its file is in the Go module of ${module.folder}, which the command of its suite does not reach`;
  }

  const { rest, files: packages } = argumentsOf(suite.words, (word, i) => word === 'test' && suite.words[i - 1] === 'go', GO_TAKING);
  const options = [{ words: rest }];
  const tags = given(options, '-tags', '--tags').flatMap(({ value }) => value.split(/[,\s]+/));
  if (rest.includes('-race') || rest.includes('--race')) tags.push('race');
  const constraint = goConstraint(source, tags);
  if (constraint) return `is skipped: its file has a build tag (${constraint}) the command of its suite does not pass`;
  const directory = path.posix.dirname(file);
  const reaches = (pattern) => {
    const target = path.posix.join(suite.path, pattern.replace(/\/?\.\.\.$/, '') || '.');
    return pattern.endsWith('...') ? under(directory, target) : directory === target;
  };
  if (!(packages.length ? packages : ['.']).some(reaches)) return 'is not run: the command of its suite names other packages';
  // A pattern with a slash is matched part by part; the test's own name is the first part.
  const run = given(options, '-run', '--run').pop();
  if (run && !finds(run.value.split('/')[0], name)) return `is not run: -run "${run.value}" ${COMMAND} leaves it out`;
  const skipped = given(options, '-skip', '--skip').pop();
  if (skipped && !skipped.value.includes('/') && finds(skipped.value, name)) return `is not run: -skip "${skipped.value}" ${COMMAND} leaves it out`;

  const functions = fs.readdirSync(folder).filter((entry) => entry.endsWith('_test.go'))
    .flatMap((entry) => goFunctions(path.join(folder, entry)));
  const helpers = functions.filter((fn) => !/^Test(?![a-z])/.test(fn.name));
  const main = functions.find((fn) => fn.name === 'TestMain' && !fn.method);
  if (main && !reachesSkip([main], helpers, (text) => /\.Run\(/.test(text))) return 'is not run: TestMain in its package does not call Run';
  const skip = reachesSkip([test], helpers, (text) => /\.(?:Skip|Skipf|SkipNow)\(/.test(text));
  return skip ? `is skipped: ${skipReason(test, skip)}` : null;
}

const PYTHON_SKIP = /\bpytest\s*\.\s*(?:skip|importorskip|xfail)\s*\(|\.skipTest\s*\(|\bSkipTest\b/;
const PYTHON_SKIP_MARK = /\b(?:skip|skipif|skipIf|skipUnless|xfail)\b/;

function pythonFunctions(source) {
  const masked = maskSource(source, 'python');
  const lines = masked.split('\n');
  const starts = []; // offset of each line
  lines.reduce((offset, line) => starts.push(offset) && offset + line.length + 1, 0);
  const functions = [];
  const classes = []; // open classes: { name, indent, marks }
  let marks = '';
  let module = '';
  let fileMarks = '';
  // A statement that starts on line i: to the end of its line, or of the bracket it opens.
  const statement = (i) => {
    const open = lines[i].search(/[[(]/);
    return open === -1 ? lines[i] : masked.slice(starts[i], closing(masked, starts[i] + open));
  };
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    if (!line.trim()) continue;
    const indent = line.length - line.trimStart().length;
    while (classes.length && indent <= classes[classes.length - 1].indent) classes.pop();
    const inFunction = functions.some((fn) => i < fn.end);
    if (!inFunction && !classes.length && !/^\s*(?:@|class\s|(?:async\s+)?def\s)/.test(line)) module += `${line}\n`;
    // Marks set on a class, or on the file, by a pytestmark of its own.
    if (!inFunction && /^\s*pytestmark\s*=/.test(line)) {
      if (classes.length) classes[classes.length - 1].marks += `${statement(i)}\n`;
      else fileMarks += `${statement(i)}\n`;
    }
    if (/^\s*@/.test(line)) {
      marks += `${line}\n`;
      // A decorator's arguments may take several lines.
      const from = starts[i];
      const open = line.indexOf('(');
      if (open !== -1) {
        const end = closing(masked, from + open);
        const taken = masked.slice(from, end).split('\n').length - 1;
        marks += masked.slice(from, end);
        i += taken;
      }
      continue;
    }
    const cls = /^\s*class\s+(\w+)/.exec(line);
    const def = /^\s*(?:async\s+)?def\s+(\w+)\s*\(/.exec(line);
    if (cls) classes.push({ name: cls[1], indent, marks });
    if (def) {
      const from = starts[i];
      const header = masked.slice(from, closing(masked, from + def[0].length - 1)).split('\n').length;
      let end = i + header;
      while (end < lines.length && (!lines[end].trim() || lines[end].length - lines[end].trimStart().length > indent)) end += 1;
      functions.push({
        name: def[1],
        method: classes.length > 0,
        qualified: [...classes.map((c) => c.name), def[1]].join('::'),
        classes: [...classes],
        own: marks,
        text: lines.slice(i, end).join('\n'),
        end,
        nested: inFunction,
      });
    }
    if (!/^\s*@/.test(line)) marks = '';
  }
  // A class's pytestmark may be written below the first of its tests.
  for (const fn of functions) fn.marks = fileMarks + fn.classes.map((c) => c.marks).join('') + fn.own;
  return { functions, module, masked };
}

const PYTEST_SETTINGS = [['pytest.ini', 'pytest'], ['pyproject.toml', 'tool.pytest.ini_options'], ['tox.ini', 'pytest'], ['setup.cfg', 'tool:pytest']];
const PYTEST_TAKING = ['-m', '-k', '-p', '-c', '-o', '-W', '-n', '--ignore', '--ignore-glob', '--deselect', '--junitxml', '--rootdir',
  '--maxfail', '--tb', '--durations', '--timeout', '--basetemp', '--confcutdir', '--override-ini', '--log-level', '--cov', '--cov-report',
  '--cov-config', '--import-mode', '--dist', '--color'];
const PYTEST_HOOK_LEAVES_OUT = /\badd_marker\s*\(|\bpytest_deselected\b|\bitems\s*\[\s*:\s*\]\s*=|\bitems\s*\.\s*(?:remove|pop|clear)\s*\(|\bdel\s+items\b/;

/** The settings one section of a configuration file gives pytest, or null without the section. */
function pytestSection(text, section, toml) {
  const lines = text.split('\n');
  const start = lines.findIndex((line) => line.trim() === `[${section}]`);
  if (start === -1) return null;
  const values = {};
  let key = null;
  for (let i = start + 1; i < lines.length && !/^\[[^\]"']*\]\s*$/.test(lines[i]); i += 1) {
    if (!lines[i].trim() || /^\s*[#;]/.test(lines[i])) continue;
    const pair = /^([A-Za-z_][\w.-]*)\s*=\s*(.*)$/.exec(lines[i]);
    if (pair) {
      [, key] = pair;
      values[key] = pair[2];
    } else if (key) values[key] += `\n${lines[i]}`;
  }
  const separate = (value) => value.split(/\s+/).filter(Boolean);
  const list = (name, split = separate) => {
    if (values[name] === undefined) return undefined;
    if (!toml) return split(values[name]);
    const strings = [...values[name].matchAll(/"((?:[^"\\]|\\.)*)"|'([^']*)'/g)].map((m) => (m[1] ?? m[2]).replace(/\\(.)/g, '$1'));
    return values[name].trimStart().startsWith('[') ? strings : strings.flatMap(split);
  };
  return {
    addopts: list('addopts', wordsOf) ?? [],
    testpaths: list('testpaths'),
    python_files: list('python_files'),
    python_classes: list('python_classes'),
    python_functions: list('python_functions'),
  };
}

/** What pytest's configuration and the command of the suite leave out of the run, or null. */
function pytestLeavesOut(root, file, test, suite) {
  const config = above(file, (folder) => {
    for (const [name, section] of PYTEST_SETTINGS) {
      const full = path.join(root, folder, name);
      const settings = fs.existsSync(full) && pytestSection(fs.readFileSync(full, 'utf8'), section, name.endsWith('.toml'));
      if (settings) return { ...settings, name: path.posix.join(folder, name) };
    }
    return null;
  });
  const settings = config?.found ?? { addopts: [] };
  const base = path.posix.basename(file);
  const classes = test.classes.map((c) => c.name);

  // What pytest collects, by name. A pattern without a wildcard is the start of a name.
  const named = (key, fallback, value, whole) => {
    const patterns = settings[key] ?? fallback;
    if (patterns.some((pattern) => (whole || /[*?[]/.test(pattern) ? matches(pattern, value) : value.startsWith(pattern)))) return null;
    return `is not run: ${key} ${settings[key] ? `in ${settings.name}` : `(${fallback.join(', ')} when no configuration sets it)`} does not name ${value}`;
  };
  const unnamed = named('python_files', ['test_*.py', '*_test.py'], base, true)
    ?? classes.map((name) => named('python_classes', ['Test'], name)).find(Boolean)
    ?? named('python_functions', ['test'], test.name);
  if (unnamed) return unnamed;

  const { rest, files } = argumentsOf(suite.words, (word) => /(?:^|\/)(?:pytest|py\.test)$/.test(word), PYTEST_TAKING);
  const node = `::${test.qualified}`;
  if (files.length) {
    const here = within(suite.path, file);
    const reaches = (argument) => (argument.includes('::')
      ? `${here}${node}::`.startsWith(`${argument}::`)
      : under(here, path.posix.normalize(argument)));
    if (!files.some(reaches)) return 'is not run: the command of its suite names other files';
  } else if (settings.testpaths && !settings.testpaths.some((folder) => under(file, path.posix.join(config.folder, folder)))) {
    return `is not run: its file is outside the testpaths of ${settings.name}`;
  }

  const sources = [
    { words: settings.addopts, origin: `in ${settings.name}`, folder: config?.folder },
    { words: rest, origin: COMMAND, folder: suite.path },
  ];
  const marks = new Set([...test.marks.matchAll(/\bmark\s*\.\s*(\w+)/g)].map((m) => m[1]));
  const mark = given(sources, '-m').pop();
  if (mark && !holds(mark.value, (name) => marks.has(name))) return `is not run: -m "${mark.value}" ${mark.origin} leaves it out`;
  // -k looks for each word in the names of the file, the classes and the test, whatever the case.
  const names = [base, ...classes, test.name].map((name) => name.toLowerCase());
  const keyword = given(sources, '-k').pop();
  if (keyword && !holds(keyword.value, (word) => names.some((name) => name.includes(word.toLowerCase())) || marks.has(word))) {
    return `is not run: -k "${keyword.value}" ${keyword.origin} leaves it out`;
  }
  for (const { value, origin, folder } of given(sources, '--ignore')) {
    if (under(within(folder, file), path.posix.normalize(value))) return `is not run: --ignore ${value} ${origin} leaves its file out`;
  }
  for (const { value, origin, folder } of given(sources, '--ignore-glob')) {
    if (matches(value, within(folder, file)) || matches(value, base)) return `is not run: --ignore-glob ${value} ${origin} leaves its file out`;
  }
  for (const { value, origin, folder } of given(sources, '--deselect')) {
    if (`${within(folder, file)}${node}::`.startsWith(`${value}::`)) return `is not run: --deselect ${value} ${origin} leaves it out`;
  }
  return null;
}

/** What a conftest.py above the test leaves out or can skip, or null. `functions` gathers its fixtures. */
function conftestProblem(root, file, functions) {
  for (let folder = path.posix.dirname(file); ; folder = path.posix.dirname(folder)) {
    const name = path.posix.join(folder, 'conftest.py');
    if (fs.existsSync(path.join(root, name))) {
      const source = fs.readFileSync(path.join(root, name), 'utf8');
      const conftest = pythonFunctions(source);
      functions.push(...conftest.functions);
      const { masked } = conftest;
      for (const m of masked.matchAll(/^(collect_ignore(?:_glob)?)\s*(?:\+?=|\.\s*(?:append|extend)\s*\()/gm)) {
        const line = masked.indexOf('\n', m.index) === -1 ? masked.length : masked.indexOf('\n', m.index);
        const open = masked.slice(m.index, line).search(/[[(]/);
        const end = open === -1 ? line : closing(masked, m.index + open);
        const entries = [...source.slice(m.index, end).matchAll(/(["'])(.*?)\1/g)].map((entry) => entry[2]);
        const here = within(folder, file);
        const out = m[1] === 'collect_ignore'
          ? entries.some((entry) => under(here, path.posix.normalize(entry)))
          : entries.some((entry) => matches(entry, here) || matches(entry, path.posix.basename(file)));
        if (out) return `is not run: ${m[1]} in ${name} leaves its file out`;
      }
      // A hook runs for every test below it, named or not.
      for (const hook of conftest.functions.filter((fn) => /^pytest_/.test(fn.name) && !fn.nested && !fn.method)) {
        const helpers = conftest.functions.filter((fn) => !/^pytest_/.test(fn.name));
        if (hook.name === 'pytest_ignore_collect'
          || reachesSkip([hook], helpers, (text) => PYTHON_SKIP.test(text) || PYTEST_HOOK_LEAVES_OUT.test(text))) {
          return `is skipped: the hook ${hook.name} in ${name} can skip a test or leave it out`;
        }
      }
    }
    if (folder === '.') return null;
  }
}

function pythonProblem(root, file, name, suite) {
  const { functions, module } = pythonFunctions(fs.readFileSync(path.join(root, file), 'utf8'));
  const test = functions.filter((fn) => !fn.nested && fn.qualified === name).pop();
  if (!test) return 'does not exist';
  if (PYTHON_SKIP_MARK.test(test.marks)) return 'is skipped: a skip marker covers it';
  if (PYTHON_SKIP.test(module)) return 'is skipped: its file can skip itself when it is imported';
  const fixtures = [];
  const left = pytestLeavesOut(root, file, test, suite) ?? conftestProblem(root, file, fixtures);
  if (left) return left;
  const helpers = [...functions, ...fixtures].filter((fn) => fn !== test && !/^test_/.test(fn.name));
  const automatic = helpers.filter((fn) => /\bautouse\s*=\s*True\b/.test(fn.marks));
  const skip = reachesSkip([test, ...automatic], helpers, (text) => PYTHON_SKIP.test(text));
  return skip ? `is skipped: ${skipReason(test, skip)}` : null;
}

/** What the Maven build above a Java test, and the command of its suite, leave out of the run, or null. */
function mavenLeavesOut(root, file, name, annotations, suite) {
  const build = above(file, (folder) => fs.existsSync(path.join(root, folder, 'pom.xml')));
  if (!build) return 'is not run: there is no pom.xml above its file';
  const pomName = path.posix.join(build.folder, 'pom.xml');
  // A profile is off until a command turns it on.
  const pom = fs.readFileSync(path.join(root, pomName), 'utf8').replace(/<!--[\s\S]*?-->/g, '').replace(/<profiles>[\s\S]*?<\/profiles>/g, '');
  const surefire = [...pom.matchAll(/<plugin>(?:(?!<\/plugin>)[\s\S])*?<artifactId>\s*maven-surefire-plugin\s*<\/artifactId>(?:(?!<\/plugin>)[\s\S])*/g)]
    .map((m) => m[0]).join('\n');
  const { rest } = argumentsOf(suite.words, (word) => /(?:^|\/)mvnw?$/.test(word));
  const defined = (key) => {
    const word = rest.filter((w) => w === `-D${key}` || w.startsWith(`-D${key}=`)).pop();
    if (word === undefined) return undefined;
    return word.includes('=') ? word.slice(word.indexOf('=') + 1) : 'true';
  };

  for (const key of ['skipTests', 'maven.test.skip']) {
    if (defined(key) !== undefined && defined(key) !== 'false') return `is not run: -D${key} ${COMMAND}`;
    if (new RegExp(`<${key.replace(/\./g, '\\.')}>\\s*true\\s*<`).test(pom)) return `is not run: ${pomName} sets ${key}`;
  }
  if (/<skip>\s*true\s*</.test(surefire)) return `is not run: ${pomName} sets skip for its tests`;
  if (/<testFailureIgnore>\s*true\s*</.test(pom) || (defined('maven.test.failure.ignore') ?? 'false') !== 'false') {
    return `is not held: ${pomName} sets testFailureIgnore, or the command does, so the build passes when the test fails`;
  }

  const sources = path.posix.join(build.folder, /<testSourceDirectory>\s*([^<]+?)\s*</.exec(pom)?.[1] ?? 'src/test/java');
  if (!under(file, sources) || file === sources) return `is not run: its file is outside ${sources}`;
  const here = within(sources, file);
  const only = defined('test');
  if (only !== undefined) {
    // org.example.*Test names a class by its package; ATest names it in any package; #method names one test.
    const meets = (pattern) => {
      const [written, method] = pattern.split('#');
      let cls = written.replace(/\.(?:java|class)$/, '');
      if (!cls.includes('/')) cls = cls.replace(/\./g, '/');
      if (!cls.includes('/')) cls = `**/${cls}`;
      return (matches(cls, here.replace(/\.java$/, '')) || !written)
        && (!method || method.split('+').some((one) => matches(one, name)));
    };
    const patterns = only.split(',').map((pattern) => pattern.trim()).filter(Boolean);
    const wanted = patterns.filter((pattern) => !pattern.startsWith('!'));
    if ((wanted.length && !wanted.some(meets)) || patterns.some((pattern) => pattern.startsWith('!') && meets(pattern.slice(1)))) {
      return `is not run: -Dtest ${COMMAND} (${only}) leaves it out`;
    }
  } else {
    const listed = (tag) => [...surefire.matchAll(new RegExp(`<${tag}>\\s*([^<]+?)\\s*</${tag}>`, 'g'))].map((m) => m[1]);
    if (listed('exclude').some((pattern) => matches(pattern, here))) return `is not run: excludes in ${pomName} leaves its file out`;
    const includes = listed('include');
    if (includes.length && !includes.some((pattern) => matches(pattern, here))) return `is not run: includes in ${pomName} does not name its file`;
    if (!includes.length && !/^(?:Test.*|.*Tests?|.*TestCase)\.java$/.test(path.posix.basename(file))) {
      return 'is not run: its file name is none the build runs (Test*, *Test, *Tests, *TestCase)';
    }
  }

  const tags = new Set([...annotations.matchAll(/@Tag\(\s*"([^"]*)"\s*\)/g)].map((m) => m[1]));
  for (const [key, runs] of [['groups', (names) => names.some((tag) => tags.has(tag))], ['excludedGroups', (names) => !names.some((tag) => tags.has(tag))]]) {
    const inPom = new RegExp(`<${key}>\\s*([^<]*?)\\s*</${key}>`).exec(surefire)?.[1];
    const value = defined(key) ?? inPom;
    if (value && !runs(value.split(/[,|\s]+/).filter(Boolean))) {
      return `is not run: ${key} ${defined(key) !== undefined ? COMMAND : `in ${pomName}`} (${value}) leaves it out`;
    }
  }
  return null;
}

function javaProblem(root, file, name, suite) {
  const source = fs.readFileSync(path.join(root, file), 'utf8');
  const masked = maskSource(source, 'java');
  const functions = [];
  const method = /((?:@\w+(?:\s*\([^)]*\))?\s*)*)(?:(?:public|protected|private|static|final|synchronized)\s+)*(?:<[^>{;]*>\s*)?[\w.<>[\],?]+\s+(\w+)\s*\([^)]*\)\s*(?:throws\s+[\w.,\s]+)?\{/g;
  for (const m of masked.matchAll(method)) {
    const body = m.index + m[0].length - 1;
    functions.push({
      name: m[2], method: false, marks: m[1], written: source.slice(m.index, m.index + m[1].length), text: masked.slice(m.index, closing(masked, body)),
    });
  }
  const isTest = (fn) => /@(?:Test|ParameterizedTest|RepeatedTest)\b/.test(fn.marks);
  const test = functions.find((fn) => fn.name === name && isTest(fn));
  if (!test) return 'does not exist';
  const conditional = /@(?:Disabled|Enabled|Ignore)\w*/;
  if (conditional.test(test.marks)) return 'is skipped: a skip marker covers it';
  const heading = masked.search(/\bclass\s+\w+/);
  if (conditional.test(masked.slice(0, heading))) return 'is skipped: a skip marker covers its class';
  const left = mavenLeavesOut(root, file, name, source.slice(0, heading) + test.written, suite);
  if (left) return left;
  const before = functions.filter((fn) => /@Before(?:Each|All)?\b/.test(fn.marks));
  const helpers = functions.filter((fn) => fn !== test && !isTest(fn));
  const skip = reachesSkip([test, ...before], helpers, (text) => /\bassum(?:e(?:True|False|That|NoException)|ingThat)\s*\(/.test(text));
  return skip ? `is skipped: ${skipReason(test, skip)}` : null;
}

const JS_CONFIG = /^(vitest|vite|jest)\.config\.[cm]?[jt]s$/;
const JS_TAKING = ['--reporter', '--outputFile', '--exclude', '-t', '--testNamePattern', '--config', '-c', '--root', '-r', '--dir',
  '--maxWorkers', '--minWorkers', '--project', '--pool', '--environment', '--shard', '--bail', '--retry', '--testTimeout',
  '--hookTimeout', '--mode', '--testPathIgnorePatterns', '--testPathPattern', '--coverageDirectory'];

/** What the configuration of vitest or jest above a test, and the command of its suite, leave out, or null. */
function javascriptLeavesOut(root, file, fullName, suite) {
  const config = above(file, (folder) => fs.readdirSync(path.join(root, folder)).filter((entry) => JS_CONFIG.test(entry)).sort().pop());
  if (config) {
    const name = path.posix.join(config.folder, config.found);
    const source = fs.readFileSync(path.join(root, name), 'utf8');
    const masked = maskSource(source, 'javascript');
    const depthAt = (at) => [...masked.slice(0, at)].reduce((depth, c) => depth + (c === '{') - (c === '}'), 0);
    // The strings of the list a key is given, between two places and at one depth of braces.
    const listOf = (key, from = 0, to = masked.length, depth = undefined) => [...masked.slice(from, to).matchAll(new RegExp(`\\b${key}\\s*:\\s*\\[`, 'g'))]
      .map((m) => from + m.index)
      .filter((at) => depth === undefined || depthAt(at) === depth)
      .map((at) => {
        const open = masked.indexOf('[', at);
        return [...source.slice(open, closing(masked, open)).matchAll(/(["'`])(.*?)\1/g)].map((m) => m[2].replace(/^<rootDir>\//, ''));
      })[0];
    const here = within(config.folder, file);
    if (config.found.startsWith('jest')) {
      const match = listOf('testMatch');
      if (match && !match.some((glob) => matches(glob, here))) return `is not run: testMatch in ${name} does not name its file`;
      if ((listOf('testPathIgnorePatterns') ?? ['/node_modules/']).some((pattern) => finds(pattern.replace('<rootDir>', ''), `/${here}`))) {
        return `is not run: testPathIgnorePatterns in ${name} leaves its file out`;
      }
    } else {
      const block = /\btest\s*:\s*\{/.exec(masked);
      const open = block ? block.index + block[0].length - 1 : 0;
      const [from, to, depth] = block ? [open, closing(masked, open), depthAt(open) + 1] : [0, 0, 0];
      const include = listOf('include', from, to, depth);
      if (include ? !include.some((glob) => matches(glob, here)) : !/\.(?:test|spec)\.[cm]?[jt]sx?$/.test(here)) {
        return include ? `is not run: include in ${name} does not name its file` : 'is not run: its file name is none the runner collects';
      }
      const exclude = listOf('exclude', from, to, depth) ?? ['**/node_modules/**', '**/dist/**'];
      if (exclude.some((glob) => matches(glob, here))) return `is not run: exclude in ${name} leaves its file out`;
    }
  }
  const { rest, files } = argumentsOf(suite.words, (word) => /(?:^|\/)(?:vitest|jest)$/.test(word), JS_TAKING);
  const options = [{ words: rest }];
  const here = within(suite.path, file);
  for (const { value } of given(options, '--exclude')) {
    if (matches(value, here) || matches(`**/${value}`, here)) return `is not run: --exclude ${value} ${COMMAND} leaves its file out`;
  }
  for (const { value } of given(options, '--testPathIgnorePatterns')) {
    if (finds(value, here)) return `is not run: --testPathIgnorePatterns ${value} ${COMMAND} leaves its file out`;
  }
  const filters = files.filter((word) => !/^(?:run|watch|dev|related|bench|list)$/.test(word));
  if (filters.length && !filters.some((filter) => here.includes(filter.replace(/^\.\//, '')))) {
    return 'is not run: the command of its suite names other files';
  }
  const title = given(options, '-t', '--testNamePattern').pop();
  if (title && !finds(title.value, fullName)) return `is not run: -t "${title.value}" ${COMMAND} leaves it out`;
  return null;
}

function javascriptProblem(root, file, name, suite) {
  const source = fs.readFileSync(path.join(root, file), 'utf8');
  const masked = maskSource(source, 'javascript');
  const calls = [];
  for (const m of masked.matchAll(/(?<![.\w$])(it|test|describe|suite|xit|xtest|xdescribe)((?:\s*\.\s*\w+(?:\([^()]*\))?)*)\s*(?=[(`])/g)) {
    let open = m.index + m[0].length;
    let modifiers = m[2];
    // it.each(table)(title, body) and it.skipIf(condition)(title, body)
    while (masked[open] === '(' || masked[open] === '`') {
      const end = masked[open] === '`' ? masked.indexOf('`', open + 1) + 1 : closing(masked, open);
      const next = /^\s*\(/.exec(masked.slice(end));
      if (!next) break;
      open = end + next[0].length - 1;
    }
    if (masked[open] !== '(') continue;
    if (m[1].startsWith('x')) modifiers += '.skip';
    const title = /^\(\s*(['"`])/.exec(masked.slice(open));
    let text;
    if (title) {
      const from = open + title[0].length;
      text = source.slice(from, masked.indexOf(title[1], from)).replace(/\\(['"`\\])/g, '$1');
    }
    calls.push({
      suite: /describe|suite/.test(m[1]), modifiers, title: text, from: m.index, to: closing(masked, open),
    });
  }
  const test = calls.find((call) => !call.suite && call.title === name);
  if (!test) return 'does not exist';
  const covering = calls.filter((call) => call.from <= test.from && call.to >= test.to);
  if (covering.some((call) => /\b(?:skip|skipIf|runIf|todo|fails|failing)\b/.test(call.modifiers))) {
    return 'is skipped: a skip marker covers it';
  }
  if (/\.\s*skip\s*\(/.test(masked.slice(test.from, test.to))) return 'is skipped: it calls skip';
  if (calls.some((call) => /\bonly\b/.test(call.modifiers)) && !covering.some((call) => /\bonly\b/.test(call.modifiers))) {
    return 'is skipped: another test in its file is marked only';
  }
  return javascriptLeavesOut(root, file, covering.map((call) => call.title ?? '').join(' '), suite);
}

// For each language: its files, what reads a test of it, and the command that runs one.
const LANGUAGES = [
  [/\.go$/, goProblem, (words) => words.some((word, i) => word === 'test' && words[i - 1] === 'go')],
  [/\.py$/, pythonProblem, (words) => words.some((word) => /(?:^|\/)(?:pytest|py\.test)$/.test(word))],
  [/\.java$/, javaProblem, (words) => {
    const { rest } = argumentsOf(words, (word) => /(?:^|\/)mvnw?$/.test(word));
    return rest.some((word) => /^(?:test|verify|package|install|deploy)$/.test(word));
  }],
  [/\.[cm]?[jt]sx?$/, javascriptProblem, (words) => words.some((word) => /(?:^|\/)(?:vitest|jest)$/.test(word))],
];

/**
 * The suites of an index as { path, command, words }. A command `npm test` or
 * `npm run <script>` is read as that script of the suite's package.json, with
 * what the command adds after `--`.
 */
export function suitesOf(root, suites) {
  return suites.map((suite) => {
    const folder = path.posix.normalize(String(suite.path ?? '')).replace(/\/$/, '') || '.';
    let words = wordsOf(String(suite.command ?? ''));
    if (/^(?:npm|pnpm|yarn)$/.test(words[0] ?? '')) {
      const script = words.slice(1).find((word) => !/^(?:run|run-script)$/.test(word) && !word.startsWith('-'));
      const added = words.includes('--') ? words.slice(words.indexOf('--') + 1) : [];
      try {
        const { scripts } = JSON.parse(fs.readFileSync(path.join(root, folder, 'package.json'), 'utf8'));
        if (typeof scripts?.[script] === 'string') words = [...wordsOf(scripts[script]), ...added];
      } catch {
        // No package.json to read: the command stays as written, and runs no test this check knows.
      }
    }
    return { path: folder, command: suite.command, words };
  });
}

/** What is wrong with a proof, or null. `suites` is what suitesOf gives. */
export function proofProblem(root, proof, suites = []) {
  if (typeof proof.path !== 'string' || typeof proof.name !== 'string' || !proof.path || !proof.name) {
    return 'a proof names a test by path and name';
  }
  const named = `the test ${JSON.stringify(proof.name)} in ${proof.path}`;
  const full = path.resolve(root, proof.path);
  if (path.isAbsolute(proof.path) || path.relative(root, full).startsWith('..')) return `${named} is outside the repository`;
  const language = LANGUAGES.find(([pattern]) => pattern.test(proof.path));
  if (!language) return `${named} is in a language this check does not read`;
  if (!fs.existsSync(full) || !fs.statSync(full).isFile()) return `${named} does not exist: there is no such file`;
  const file = path.posix.normalize(proof.path.split(path.sep).join('/'));
  const suite = suites.filter((one) => under(file, one.path)).sort((a, b) => b.path.length - a.path.length)[0];
  if (!suite) return `${named} is not run: its file is under no suite of the index`;
  if (!language[2](suite.words)) {
    return `${named} is not run: the command of its suite (${suite.command}) is none this check reads as running a test of its language`;
  }
  const problem = language[1](root, file, proof.name, suite);
  return problem && `${named} ${problem}`;
}

// ---------------------------------------------------------------------------
// The check
// ---------------------------------------------------------------------------

function read(root, file) {
  try {
    return fs.readFileSync(path.join(root, file), 'utf8');
  } catch (error) {
    throw new Unreadable(`${file} could not be read: ${error.message}`);
  }
}

export function checkClaims(root, indexFile = 'docs/claims.json') {
  let index;
  try {
    index = JSON.parse(read(root, indexFile));
  } catch (error) {
    if (error instanceof Unreadable) throw error;
    throw new Unreadable(`${indexFile} is not JSON: ${error.message}`);
  }
  if (index?.schemaVersion !== 1) throw new Unreadable(`${indexFile}: schemaVersion must be 1`);
  if (!Array.isArray(index.pages) || !index.pages.length || !Array.isArray(index.claims)) {
    throw new Unreadable(`${indexFile} must hold a list of pages and a list of claims`);
  }

  const problems = [];
  if (index.suites !== undefined && !Array.isArray(index.suites)) throw new Unreadable(`${indexFile}: suites must be a list`);
  const suites = suitesOf(root, index.suites ?? []);
  for (const suite of suites) {
    const at = `${indexFile}: the suite ${suite.path}`;
    const full = path.resolve(root, suite.path);
    if (path.relative(root, full).startsWith('..')) problems.push(`${at}: the folder is outside the repository`);
    else if (!fs.existsSync(full) || !fs.statSync(full).isDirectory()) problems.push(`${at}: there is no such folder`);
    if (typeof suite.command !== 'string' || !suite.command.trim()) problems.push(`${at}: a suite names the command that runs its tests`);
    if (suites.filter((other) => other.path === suite.path).length > 1) problems.push(`${at}: the folder is listed twice`);
  }
  const entries = new Map();
  const retired = new Set(index.retiredIds ?? []);
  for (const claim of index.claims) {
    const at = `${indexFile}: ${claim.id}`;
    if (!ID.test(claim.id ?? '')) problems.push(`${at}: an id is upper-case words and a three-digit number, as in TOOL-README-001`);
    if (entries.has(claim.id)) problems.push(`${at}: the id is reused: the index lists it twice`);
    if (retired.has(claim.id)) problems.push(`${at}: the id is reused: it is listed under retiredIds`);
    entries.set(claim.id, claim);
    if (!KINDS.includes(claim.kind)) problems.push(`${at}: kind must be one of ${KINDS.join(', ')}`);
    if (!HASH.test(claim.textHash ?? '')) problems.push(`${at}: textHash must be sha256: and 64 hex characters`);
    if (claim.proof === null) {
      if (typeof claim.reason !== 'string' || !claim.reason.trim()) problems.push(`${at}: a claim with proof null needs a reason`);
    } else if (typeof claim.proof !== 'object') {
      problems.push(`${at}: proof must be a test, or null with a reason`);
    } else {
      if (claim.reason !== undefined) problems.push(`${at}: a claim with a proof has no reason for lacking one`);
      const problem = proofProblem(root, claim.proof, suites);
      if (problem) problems.push(`${at}: ${problem}`);
    }
  }

  const seen = new Map();
  for (const page of index.pages) {
    const forms = page.statements;
    if (!Array.isArray(forms) || !forms.length || forms.some((form) => !STATEMENT_FORMS.includes(form))) {
      throw new Unreadable(`${indexFile}: ${page.path}: statements must list some of ${STATEMENT_FORMS.join(', ')}`);
    }
    const text = read(root, page.path);
    const { blocks, found } = blocksOf(text, page.section);
    if (!found) problems.push(`${page.path}: there is no section ${JSON.stringify(page.section)}`);
    const read_ = blocks.filter((block) => isClaim(block, forms)).flatMap(statementsOf);
    if (found && !read_.length) problems.push(`${page.path}: no statement was found to check`);
    for (const statement of read_) {
      const at = `${page.path}:${statement.line}`;
      if (!statement.ids.length) problems.push(`${at}: the statement has no id: ${JSON.stringify(statement.text)}`);
      if (statement.ids.length > 1) problems.push(`${at}: the statement has more than one id: ${statement.ids.join(', ')}`);
      for (const id of statement.ids) {
        if (seen.has(id)) {
          problems.push(`${at}: ${id}: the id is reused: ${seen.get(id)} has it`);
          continue;
        }
        seen.set(id, at);
        const claim = entries.get(id);
        if (!claim) {
          problems.push(`${at}: ${id}: the id is missing from ${indexFile}`);
          continue;
        }
        if (claim.page !== page.path) problems.push(`${at}: ${id}: the index gives its page as ${claim.page}`);
        const hash = hashOf(statement.text);
        if (HASH.test(claim.textHash ?? '') && claim.textHash !== hash) {
          problems.push(`${at}: ${id}: the text hash differs: the statement now reads ${JSON.stringify(statement.text)} (${hash}). `
            + 'Check that its proof still proves it before the index takes the new hash');
        }
      }
    }
    // An id outside the statements the index reads would look held and is not.
    const written = [...text.matchAll(MARKER)].map((m) => m[1]);
    const inStatements = read_.flatMap((statement) => statement.ids);
    for (const id of new Set(written)) {
      const outside = written.filter((w) => w === id).length - inStatements.filter((w) => w === id).length;
      const elsewhere = index.pages.some((other) => other !== page && other.path === page.path);
      if (outside > 0 && !elsewhere) problems.push(`${page.path}: ${id}: the id is not beside a statement the index reads`);
    }
  }
  for (const id of entries.keys()) {
    if (!seen.has(id)) problems.push(`${indexFile}: ${id}: the id is on no page`);
  }

  return { problems, claims: index.claims };
}

/** One line: every claim, how many are proven, and both again by kind. */
export function countLine(claims) {
  const count = (list) => `${list.length} (${list.filter((c) => c.proof).length} proven, ${list.filter((c) => !c.proof).length} unproven)`;
  return `claims: ${count(claims)}; ${KINDS.map((kind) => `${kind}: ${count(claims.filter((c) => c.kind === kind))}`).join('; ')}`;
}

function main(argv) {
  let root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
  let index;
  for (let i = 0; i < argv.length; i += 2) {
    if (argv[i] === '--root' && argv[i + 1]) root = path.resolve(argv[i + 1]);
    else if (argv[i] === '--index' && argv[i + 1]) index = argv[i + 1];
    else {
      console.error('usage: node scripts/check-claims.mjs [--root <dir>] [--index <file>]');
      return 2;
    }
  }
  try {
    const { problems, claims } = checkClaims(root, index);
    if (!problems.length) {
      console.log(countLine(claims));
      return 0;
    }
    for (const problem of problems) console.error(problem);
    return 1;
  } catch (error) {
    if (!(error instanceof Unreadable)) throw error;
    console.error(error.message);
    return 2;
  }
}

if (process.argv[1] && fs.realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = main(process.argv.slice(2));
}
