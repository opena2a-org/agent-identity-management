import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import { dirname, join } from 'path';
import { pathToFileURL } from 'url';

/**
 * docs/claims-java-sdk.json gives each statement sdk/java/README.md makes about
 * what the SDK does an id, the README's words for it, and the test that proves
 * it or a place on the known-gap list. This test holds the README, the index and
 * the tests together. It is the counterpart of docs/claims.json with
 * claims-index.test.ts and of docs/claims-typescript-sdk.json with
 * sdk-readme-claims.test.ts, and reads statements and proofs with the same
 * script, scripts/check-claims.mjs.
 *
 * What is the same: a statement is each sentence of a list item, each table row
 * below a header, and each sentence of a paragraph; fenced code is not read. As
 * in the TypeScript SDK's index the whole page is read, an entry carries the
 * statement itself as `text` and is found by its words, and each statement is
 * in one of two lists: `claims`, when it says what the SDK does, or
 * `otherStatements`, with `why`, when it does not (a pointer, a lead-in, advice,
 * the licence, how the SDK is built or published). `proof` and `furtherProofs`
 * together prove a sentence that says several things.
 *
 * What differs:
 *
 *   - A gap is not a reason written on the claim. A claim without a proof has
 *     `"proof": null` and one entry in `knownGaps`, `{ id, missing }`, where
 *     `missing` is one sentence saying what is missing. A claim that has a
 *     proof and is still on that list is reported, so the list only shrinks.
 *     A `missing` that begins with "contradicted:" names the file and line of
 *     the source that contradict the statement.
 *   - What a gap's sentence says of the tree is held where it can be read. A
 *     test the sentence names is in the tree: a Java test as `Class.method` or
 *     as a class whose name ends in Test, under sdk/java/src/test; a Go test
 *     by its name, under apps/backend; a test file by its name. A sentence
 *     that rests on where the source uses something ("the classes that call",
 *     "has no caller") carries `uses`: the text, the folder under sdk/java,
 *     and each file with the number of times the text stands in its code
 *     (comments and strings are not counted, a declaration is). `ciRuns`
 *     names those of the files the CI command for sdk/java selects. A file
 *     that gains or loses a use fails the test, so the sentence is read again.
 *   - What an entry says of a test is held to the test's body, not to its
 *     name. Each proof carries `holds`, the words of the statement it proves,
 *     and `asserts`, lines of the named test's body of which one at least
 *     asserts; the words of a statement that no proof holds are reported, so a
 *     statement is proven only when each thing it names is. A gap whose
 *     sentence says that no test, none or only one test holds something carries
 *     what was looked for: `uses`, or `searched`, which is the text, the
 *     folder or file anywhere in the tree, and each file with the number of
 *     times the text stands in it as written (comments and strings counted).
 *     A proof carries `searched` when what it proves rests on a list or a
 *     source that the test reads and its body does not name.
 *   - A gap's sentence is read against every test that touches its statement,
 *     not against the tests its writer thought of. Each test the sentence
 *     names, a Java `Class.method` or a Go test, has a row in `tests` with
 *     lines of that test's body, so what the sentence says of the test stands
 *     beside what the test does. The sentence names every class under
 *     sdk/java/src/test whose code uses a code name of the statement (what the
 *     README writes between backticks as one name), and every test file that a
 *     search the gap records found: a test that asserts a part of the
 *     statement, or the opposite of it, cannot be left out unread.
 *   - A proof in a Java file is a test class and method under sdk/java, written
 *     `{ path, class, name }`. The repository's check runs no Java build, and
 *     the CI command for sdk/java runs only some packages, so such a proof is
 *     read and not run: the file is there, it declares the class, and the class
 *     has a method of that name marked as a test and not disabled. No Java
 *     build tool is started.
 *   - Every other proof is a test the check runs, read by the checker as for
 *     docs/claims.json: it exists, is not skipped, and its suite's command runs
 *     it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const CHECKER = join(REPO_ROOT, 'scripts', 'check-claims.mjs');
const INDEX = 'docs/claims-java-sdk.json';
const README = 'sdk/java/README.md';
const JAVA_TESTS = 'sdk/java/';

interface Searched { of: string; under: string; in: Record<string, number> }
interface Proof { path: string; class?: string; name: string; holds?: string; asserts?: string[]; searched?: Searched[] }
interface Suite { path: string; command: string }
interface Claim {
  id: string;
  page: string;
  kind: string;
  text: string;
  proof: Proof | null;
  furtherProofs?: Proof[];
}
interface Uses { of: string; under: string; in: Record<string, number>; ciRuns?: string[] }
/** A test a gap's sentence names, `Class.method` of a Java test or the name of a Go test, with lines of its body. */
interface Named { test: string; lines: string[] }
interface Gap { id: string; missing: string; tests?: Named[]; uses?: Uses[]; searched?: Searched[] }
interface Index {
  schemaVersion: number;
  pages: { path: string; statements: string[] }[];
  retiredIds: string[];
  suites: Suite[];
  claims: Claim[];
  knownGaps: Gap[];
  otherStatements: { text: string; why: string }[];
}

interface Block { form: string; line: number; text: string }

/** What this test uses of scripts/check-claims.mjs, which has no type declarations. */
interface Checker {
  KINDS: string[];
  blocksOf(text: string): { blocks: Block[] };
  statementsOf(block: Block): { line: number; text: string }[];
  isClaim(block: Block, forms: string[]): boolean;
  normalise(text: string): string;
  maskSource(source: string, language: string): string;
  suitesOf(root: string, suites: Suite[]): unknown[];
  proofProblem(root: string, proof: Proof, suites: unknown[]): string | null;
}

const ID = /^AIM-JAVA-README-\d{3}$/;
const CONTRADICTED = /^contradicted: ([\w./-]+):(\d+) \S/;
const JAVA_NAME = /^[A-Za-z_]\w*$/;
const JAVA_TEST_SOURCE = 'sdk/java/src/test';
const JAVA_SOURCE = 'sdk/java/src';
const GO_TESTS = 'apps/backend';
const VITEST_TESTS = 'sdk/typescript/tests';
/** In a gap's sentence: a Java test method, a Java test class, a Go test, a test file. */
const NAMED_JAVA_METHOD = /\b([A-Z]\w*Test)\.(?!java\b)([a-z_]\w*)/g;
const NAMED_JAVA_CLASS = /\b[A-Z]\w*Test(?:Runner)?\b(?!\.(?!java\b)[a-z_])/g;
/** In a gap's sentence: a line, or the first of a run of lines, of a Java file of the SDK. */
const NAMED_JAVA_LINE = /(?<![\w/])([A-Z]\w*\.java):(\d+)/g;
const NAMED_GO_TEST = /\bTest[A-Z]\w*\b/g;
const NAMED_TEST_FILE = /\b[\w-]+(?:_test\.go|\.test\.tsx?)\b/g;

/** In a statement: what stands between backticks, when it is one name, with or without `()` or ` = value`. */
const CODE = /`([^`]+)`/g;
const CODE_NAME = /^([A-Za-z_]\w*)(?:\(\)|\s*=\s*\w+)?$/;
const NO_NAME = ['true', 'false', 'null'];
/** A file of tests, in any of the five suites. */
const TEST_FILE = /(?:Test(?:Runner)?\.java|_test\.go|\.test\.tsx?|\/test_[^/]*\.py)$/;

/** In a line of a test's body: a call that asserts. */
const ASSERTION = /\b(?:assert\w*|expect|require)\b|\bt\.(?:Fatal|Error)f?\(/;
/** In a gap's sentence: it says that tests were looked through and what they do not hold. */
const NOTHING_FOUND = /\bno test\b|\bnone\b|\bonly by\b/i;
/** Words of a statement that join the things it names and are none of them. */
const JOINING = ['and', 'or'];

let checker: Checker;
let index: Index;
let readme: string;

beforeAll(async () => {
  checker = (await import(pathToFileURL(CHECKER).href)) as Checker;
  index = JSON.parse(readFileSync(join(REPO_ROOT, INDEX), 'utf8')) as Index;
  readme = readFileSync(join(REPO_ROOT, README), 'utf8');
});

/**
 * What is wrong with a proof in a Java file, or null. The file is read and
 * nothing is run. Comments and the insides of strings are blanked first, so a
 * name in a comment is no class and no test.
 */
function javaProofProblem(root: string, proof: Proof): string | null {
  const { path, class: cls, name } = proof;
  if (typeof cls !== 'string' || !JAVA_NAME.test(cls) || !JAVA_NAME.test(name)) {
    return `a proof in a Java file names a test by path, class and name: ${path}`;
  }
  const named = `the test ${cls}.${name} in ${path}`;
  if (!path.startsWith(JAVA_TESTS) || path.split('/').includes('..')) return `${named} is not under ${JAVA_TESTS}`;
  const full = join(root, path);
  if (!existsSync(full) || !statSync(full).isFile()) return `${named} does not exist: there is no such file`;

  const masked = checker.maskSource(readFileSync(full, 'utf8'), 'java');
  const heading = new RegExp(`\\bclass\\s+${cls}\\b[^{;]*\\{`).exec(masked);
  if (!heading) return `${named} does not exist: the file declares no class ${cls}`;
  const classMarks = masked.slice(Math.max(0, masked.lastIndexOf(';', heading.index)), heading.index);

  // The annotations of a method are what stands between the end of the member before it and its type.
  const methods = [...masked.slice(heading.index).matchAll(new RegExp(`([^;{}]*)\\b${name}\\s*\\([^)]*\\)[^;{}]*\\{`, 'g'))];
  const tests = methods.filter(([, marks]) => /@(?:Test|ParameterizedTest|RepeatedTest)\b/.test(marks));
  if (!tests.length) return `${named} does not exist: the class has no test method ${name}`;
  if (tests.every(([, marks]) => /@Disabled\b/.test(marks)) || /@Disabled\b/.test(classMarks)) {
    return `${named} is skipped: @Disabled covers it`;
  }
  return null;
}

/** The answer for a proof, kept: the tests of this file read the same proofs many times. */
const answers = new Map<string, string | null>();
function problemOfProof(root: string, proof: Proof, suites: unknown[]): string | null {
  const key = JSON.stringify([root, proof.path, proof.class, proof.name]);
  if (!answers.has(key)) {
    let answer: string | null;
    if (typeof proof.path === 'string' && proof.path.endsWith('.java')) answer = javaProofProblem(root, proof);
    else if (proof.class !== undefined) answer = `only a proof in a Java file names a class: ${proof.path}`;
    else answer = checker.proofProblem(root, proof, suites);
    answers.set(key, answer);
  }
  return answers.get(key) ?? null;
}

/** The files under a folder of `root` whose names have the ending, by their path from `root`, kept. */
const listings = new Map<string, string[]>();
function filesUnder(root: string, folder: string, ending: string): string[] {
  const key = JSON.stringify([root, folder, ending]);
  if (!listings.has(key)) {
    const found: string[] = [];
    const walk = (dir: string) => {
      for (const entry of readdirSync(join(root, dir), { withFileTypes: true })) {
        const path = `${dir}/${entry.name}`;
        if (entry.isDirectory()) {
          if (!['node_modules', 'target', 'vendor'].includes(entry.name)) walk(path);
        } else if (entry.name.endsWith(ending)) found.push(path);
      }
    };
    if (existsSync(join(root, folder)) && statSync(join(root, folder)).isDirectory()) walk(folder);
    listings.set(key, found.sort());
  }
  return listings.get(key)!;
}

/** The names of the Go tests declared under apps/backend of `root`, kept. */
const goTests = new Map<string, Set<string>>();
function goTestsOf(root: string): Set<string> {
  if (!goTests.has(root)) {
    const names = new Set<string>();
    for (const path of filesUnder(root, GO_TESTS, '_test.go')) {
      for (const [, name] of readFileSync(join(root, path), 'utf8').matchAll(/^func (Test\w*)\(/gm)) names.add(name);
    }
    goTests.set(root, names);
  }
  return goTests.get(root)!;
}

/** Each test a gap's sentence names that is not in the tree under `root`, one a line. */
function namedTestProblems(root: string, missing: string): string[] {
  const problems: string[] = [];
  const classFile = (cls: string) => filesUnder(root, JAVA_TEST_SOURCE, '.java').find((path) => path.endsWith(`/${cls}.java`));
  for (const [, cls, name] of missing.matchAll(NAMED_JAVA_METHOD)) {
    const path = classFile(cls);
    const wrong = path ? javaProofProblem(root, { path, class: cls, name }) : `there is no ${cls}.java under ${JAVA_TEST_SOURCE}`;
    if (wrong) problems.push(`names the test ${cls}.${name}: ${wrong}`);
  }
  for (const [cls] of missing.matchAll(NAMED_JAVA_CLASS)) {
    if (!classFile(cls)) problems.push(`names the test class ${cls}: there is no ${cls}.java under ${JAVA_TEST_SOURCE}`);
  }
  for (const [cited, file, line] of missing.matchAll(NAMED_JAVA_LINE)) {
    const sources = filesUnder(root, JAVA_SOURCE, '.java').filter((path) => path.endsWith(`/${file}`));
    if (!sources.some((path) => readFileSync(join(root, path), 'utf8').split('\n')[Number(line) - 1]?.trim())) {
      problems.push(`cites ${cited}, which is no line of code of a ${file} under ${JAVA_SOURCE}`);
    }
  }
  for (const [name] of missing.matchAll(NAMED_GO_TEST)) {
    if (/Test(?:Runner)?$/.test(name)) continue; // a Java class, read above
    if (!goTestsOf(root).has(name)) problems.push(`names the test ${name}: no _test.go file under ${GO_TESTS} declares it`);
  }
  for (const [file] of missing.matchAll(NAMED_TEST_FILE)) {
    const there = file.endsWith('.go')
      ? filesUnder(root, GO_TESTS, '_test.go').some((path) => path.endsWith(`/${file}`))
      : existsSync(join(root, VITEST_TESTS, file));
    if (!there) problems.push(`names the test file ${file}, which is under neither ${GO_TESTS} nor ${VITEST_TESTS}`);
  }
  return problems;
}

/**
 * Whether the CI command for sdk/java selects a test class: it is named by one
 * of the patterns of the command's -Dtest and by none that begins with `!`. A
 * pattern with a dot is held to the class's full name, one without to its own
 * name, and `*` stands for any run of characters that has no dot.
 */
function ciRunsJava(root: string, path: string): boolean {
  const workflow = join(root, '.github', 'workflows', 'ci.yml');
  const given = existsSync(workflow) ? /\bmvn\b[^\n]*\s-Dtest='([^'\n]+)'/.exec(readFileSync(workflow, 'utf8')) : null;
  if (!given) return false;
  const full = path.replace(/^.*\/src\/test\/java\//, '').replace(/\.java$/, '').split('/').join('.');
  const names = (pattern: string) => {
    const form = pattern.split('*').map((part) => part.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('[^.]*');
    return new RegExp(`^${form}$`).test(pattern.includes('.') ? full : full.split('.').pop()!);
  };
  const patterns = given[1].split(',').map((pattern) => pattern.trim());
  return patterns.some((pattern) => !pattern.startsWith('!') && names(pattern))
    && !patterns.some((pattern) => pattern.startsWith('!') && names(pattern.slice(1)));
}

/** The files under a folder of `root` whose code has a text, each with how often, kept. */
const counts = new Map<string, Record<string, number>>();
function usesIn(root: string, of: string, under: string): Record<string, number> {
  const key = JSON.stringify([root, of, under]);
  if (!counts.has(key)) {
    const found: Record<string, number> = {};
    for (const path of filesUnder(root, under, '.java')) {
      const times = checker.maskSource(readFileSync(join(root, path), 'utf8'), 'java').split(of).length - 1;
      if (times) found[path] = times;
    }
    counts.set(key, found);
  }
  return counts.get(key)!;
}

/** How what a gap counts of the source under `root` differs from the source, one a line. */
function usesProblems(root: string, uses: Uses): string[] {
  const { of, under, in: counted, ciRuns } = uses;
  if (typeof of !== 'string' || !of.trim() || typeof under !== 'string' || !counted || typeof counted !== 'object') {
    return ['has a `uses` without `of`, `under` and `in`'];
  }
  if (!`${under}/`.startsWith(JAVA_TESTS) || under.split('/').includes('..')) return [`counts "${of}" in ${under}, which is not under ${JAVA_TESTS}`];
  const problems: string[] = [];
  const found = usesIn(root, of, under);
  for (const path of [...new Set([...Object.keys(counted), ...Object.keys(found)])].sort()) {
    if ((counted[path] ?? 0) !== (found[path] ?? 0)) {
      problems.push(`counts ${counted[path] ?? 0} of "${of}" in ${path}, whose code has ${found[path] ?? 0}`);
    }
  }
  if (ciRuns) {
    const runs = Object.keys(found).filter((path) => ciRunsJava(root, path)).sort();
    if (JSON.stringify(runs) !== JSON.stringify([...ciRuns].sort())) {
      problems.push(`says the CI command for sdk/java selects [${ciRuns.join(', ')}] of the files with "${of}"; it selects [${runs.join(', ')}]`);
    }
  }
  return problems;
}

/** The files at or under a path of `root` that have a text as written, each with how often, kept. */
const searches = new Map<string, Record<string, number>>();
function searchedIn(root: string, of: string, under: string): Record<string, number> {
  const key = JSON.stringify([root, of, under]);
  if (!searches.has(key)) {
    const found: Record<string, number> = {};
    const files = statSync(join(root, under)).isFile() ? [under] : filesUnder(root, under, '');
    for (const path of files) {
      const times = readFileSync(join(root, path), 'utf8').split(of).length - 1;
      if (times) found[path] = times;
    }
    searches.set(key, found);
  }
  return searches.get(key)!;
}

/** How what an entry says a search of the tree under `root` found differs from the tree, one a line. */
function searchedProblems(root: string, searched: Searched): string[] {
  const { of, under, in: counted } = searched;
  if (typeof of !== 'string' || !of.trim() || typeof under !== 'string' || !under.trim() || !counted || typeof counted !== 'object') {
    return ['has a `searched` without `of`, `under` and `in`'];
  }
  if (under.split('/').includes('..') || under.startsWith('/') || !existsSync(join(root, under))) {
    return [`searched for "${of}" in ${under}, which is not in the tree`];
  }
  const found = searchedIn(root, of, under);
  return [...new Set([...Object.keys(counted), ...Object.keys(found)])].sort()
    .filter((path) => (counted[path] ?? 0) !== (found[path] ?? 0))
    .map((path) => `counts ${counted[path] ?? 0} of "${of}" in ${path}, which has ${found[path] ?? 0}`);
}

/** The source of the test a proof names, from where it begins to where it ends, or null when it is not found. */
function bodyOfTest(root: string, proof: Proof): string | null {
  const { path, class: cls, name } = proof;
  const full = join(root, path);
  if (!existsSync(full) || !statSync(full).isFile()) return null;
  const source = readFileSync(full, 'utf8');
  if (path.endsWith('.java')) {
    if (typeof cls !== 'string' || !JAVA_NAME.test(cls) || !JAVA_NAME.test(name)) return null;
    const masked = checker.maskSource(source, 'java');
    const heading = new RegExp(`\\bclass\\s+${cls}\\b[^{;]*\\{`).exec(masked);
    const method = heading && new RegExp(`\\b${name}\\s*\\([^)]*\\)[^;{}]*\\{`).exec(masked.slice(heading.index));
    if (!heading || !method) return null;
    const open = heading.index + method.index + method[0].length - 1;
    let depth = 0;
    for (let at = open; at < masked.length; at += 1) {
      if (masked[at] === '{') depth += 1;
      else if (masked[at] === '}' && (depth -= 1) === 0) return source.slice(open, at + 1);
    }
    return null;
  }
  if (path.endsWith('.go')) {
    const from = source.indexOf(`\nfunc ${name}(`);
    const to = from < 0 ? -1 : source.indexOf('\n}\n', from);
    return to < 0 ? null : source.slice(from, to + 2);
  }
  // A test of vitest: from the call that has the title, with the table of an it.each, to the next call.
  const title = ['"', "'", '`'].map((quote) => source.indexOf(`${quote}${name}${quote}`)).find((at) => at >= 0);
  if (title === undefined) return null;
  const calls = [...source.matchAll(/^[ \t]*(?:it|test|describe)(?:\.\w+)?\(/gm)].map((call) => call.index);
  return source.slice(calls.filter((at) => at <= title).pop() ?? 0, calls.find((at) => at > title) ?? source.length);
}

/** How what a proof says its test holds differs from the statement and from the test's body, one a line. */
function heldProblems(root: string, text: string, proof: Proof): string[] {
  const { normalise } = checker;
  const named = `the proof ${proof.class ? `${proof.class}.` : ''}"${proof.name}"`;
  const problems: string[] = [];
  if (!proof.holds?.trim() || !normalise(text).includes(normalise(proof.holds))) {
    problems.push(`${named} does not say, in words of the statement, what it holds`);
  }
  const body = bodyOfTest(root, proof);
  if (body === null) return [...problems, `${named} is a test whose body was not found`];
  const lines = proof.asserts ?? [];
  if (!lines.length) problems.push(`${named} names no line of the test's body`);
  for (const line of lines) {
    if (!line?.trim() || !normalise(body).includes(normalise(line))) problems.push(`${named} names a line the test's body does not have: "${line}"`);
  }
  if (lines.length && !lines.some((line) => ASSERTION.test(line))) problems.push(`${named} names no line that asserts`);
  for (const searched of proof.searched ?? []) problems.push(...searchedProblems(root, searched).map((one) => `${named} ${one}`));
  return problems;
}

/** The words of a statement that none of its proofs says it holds. */
function unheldWords(text: string, proofs: Proof[]): string[] {
  const { normalise } = checker;
  const whole = normalise(text);
  // Each proof is read against the statement as written, so two proofs may hold the same words.
  const held = new Array<boolean>(whole.length).fill(false);
  for (const { holds } of proofs) {
    const part = normalise(holds ?? '');
    for (let at = part ? whole.indexOf(part) : -1; at >= 0; at = whole.indexOf(part, at + 1)) held.fill(true, at, at + part.length);
  }
  const left = [...whole].map((letter, at) => (held[at] ? ' ' : letter)).join('');
  return left.split(/[^\p{L}\p{N}_]+/u).filter((word) => word && !JOINING.includes(word.toLowerCase()));
}

/** The code names a statement gives. */
function codeNamesOf(text: string): string[] {
  const names = [...text.matchAll(CODE)].map(([, code]) => CODE_NAME.exec(code)?.[1]).filter((name): name is string => !!name);
  return [...new Set(names)].filter((name) => !NO_NAME.includes(name));
}

/** The files under the Java tests of `root` whose code has a name as a word, or as the whole of a string, kept. */
const namings = new Map<string, string[]>();
function javaTestsNaming(root: string, name: string): string[] {
  const key = JSON.stringify([root, name]);
  if (!namings.has(key)) {
    const word = new RegExp(`(?<!\\w)${name}(?!\\w)`);
    namings.set(key, filesUnder(root, JAVA_TEST_SOURCE, '.java').filter((path) => {
      const source = readFileSync(join(root, path), 'utf8');
      return word.test(checker.maskSource(source, 'java')) || source.includes(`"${name}"`);
    }));
  }
  return namings.get(key)!;
}

/** The file of each Go test declared under apps/backend of `root`, kept. */
const goTestFiles = new Map<string, Map<string, string>>();
function goTestFilesOf(root: string): Map<string, string> {
  if (!goTestFiles.has(root)) {
    const files = new Map<string, string>();
    for (const path of filesUnder(root, GO_TESTS, '_test.go')) {
      for (const [, name] of readFileSync(join(root, path), 'utf8').matchAll(/^func (Test\w*)\(/gm)) files.set(name, path);
    }
    goTestFiles.set(root, files);
  }
  return goTestFiles.get(root)!;
}

/** The tests a gap's sentence names that are in the tree under `root`: each as it is named, with where it is, kept. */
const namedTests = new Map<string, { test: string; proof: Proof }[]>();
function testsNamedIn(root: string, missing: string): { test: string; proof: Proof }[] {
  const key = JSON.stringify([root, missing]);
  if (!namedTests.has(key)) namedTests.set(key, readTestsNamedIn(root, missing));
  return namedTests.get(key)!;
}

function readTestsNamedIn(root: string, missing: string): { test: string; proof: Proof }[] {
  const found = new Map<string, Proof>();
  for (const [, cls, name] of missing.matchAll(NAMED_JAVA_METHOD)) {
    const path = filesUnder(root, JAVA_TEST_SOURCE, '.java').find((one) => one.endsWith(`/${cls}.java`));
    if (path && !javaProofProblem(root, { path, class: cls, name })) found.set(`${cls}.${name}`, { path, class: cls, name });
  }
  for (const [name] of missing.matchAll(NAMED_GO_TEST)) {
    const path = /Test(?:Runner)?$/.test(name) ? undefined : goTestFilesOf(root).get(name);
    if (path) found.set(name, { path, name });
  }
  return [...found].map(([test, proof]) => ({ test, proof }));
}

/** Each test class or test file a gap's sentence has to name, with why: by its statement's code names, and by its searches. */
function mustNameOf(root: string, text: string, gap: Gap): { name: string; why: string }[] {
  const must: { name: string; why: string }[] = [];
  for (const code of codeNamesOf(text)) {
    for (const path of javaTestsNaming(root, code)) {
      must.push({ name: path.split('/').pop()!.replace(/\.java$/, ''), why: `whose code has \`${code}\` of the statement` });
    }
  }
  const inTree = (under: string) => typeof under === 'string' && !!under.trim() && !under.startsWith('/')
    && !under.split('/').includes('..') && existsSync(join(root, under));
  const looked = [
    ...(gap.uses ?? []).filter(({ under }) => inTree(under)).map(({ of, under }) => ({ of, files: Object.keys(usesIn(root, of, under)) })),
    ...(gap.searched ?? []).filter(({ under }) => inTree(under)).map(({ of, under }) => ({ of, files: Object.keys(searchedIn(root, of, under)) })),
  ];
  for (const { of, files } of looked) {
    for (const path of files.filter((one) => TEST_FILE.test(one))) {
      must.push({ name: path.split('/').pop()!.replace(/\.java$/, ''), why: `which its search for "${of}" found` });
    }
  }
  return must;
}

/** Whether a sentence has a name as a whole word. */
function says(sentence: string, name: string): boolean {
  return new RegExp(`(?<![\\w.])${name.replace(/[.+?^${}()|[\]\\]/g, '\\$&')}(?!\\w)`).test(sentence);
}

/**
 * How a gap's sentence was not read against the tests under `root`, one a line: a test it names without
 * a line of its body, a line the body does not have, a test class or file it has to name and does not.
 */
function readProblems(root: string, text: string, gap: Gap): string[] {
  const missing = gap.missing ?? '';
  if (!missing.trim()) return [];
  const { normalise } = checker;
  const problems: string[] = [];
  for (const { test, proof } of testsNamedIn(root, missing)) {
    const lines = gap.tests?.find((row) => row.test === test)?.lines ?? [];
    const body = bodyOfTest(root, proof);
    if (!lines.length || body === null) problems.push(`names the test ${test} and gives no line of its body`);
    else {
      for (const line of lines) {
        if (!line?.trim() || !normalise(body).includes(normalise(line))) problems.push(`says of the test ${test} a line its body does not have: "${line}"`);
      }
    }
  }
  for (const { name, why } of mustNameOf(root, text, gap)) {
    const problem = `does not name ${name}, ${why}`;
    if (!says(missing, name) && !problems.includes(problem)) problems.push(problem);
  }
  return problems;
}

/** Why what a gap says is missing does not stand, or null. */
function missingProblem(root: string, missing: string | undefined): string | null {
  if (!missing?.trim()) return 'does not say what is missing';
  if (missing.includes('\n')) return 'says what is missing in more than one line';
  if (!/contradicted/i.test(missing)) return null;
  const cited = CONTRADICTED.exec(missing);
  if (!cited) return 'says "contradicted" and does not begin with "contradicted: <file>:<line>"';
  const [, file, line] = cited;
  const path = join(root, file);
  if (!existsSync(path)) return `cites ${file}, which does not exist`;
  const text = readFileSync(path, 'utf8').split('\n')[Number(line) - 1];
  return text?.trim() ? null : `cites ${file}:${line}, which is no line of code`;
}

/** Each way the index, the page and the tests under `root` disagree, one a line, empty when they hold. */
function problemsOf(given: Index, page: string, root: string = REPO_ROOT): string[] {
  const { KINDS, blocksOf, statementsOf, isClaim, normalise, suitesOf } = checker;
  const problems: string[] = [];
  const forms = given.pages[0].statements;
  const statements = blocksOf(page).blocks.filter((block) => isClaim(block, forms)).flatMap(statementsOf);
  const onPage = new Set(statements.map(({ text }) => text));
  const suites = suitesOf(root, given.suites);

  const listed = new Map<string, string>();
  const list = (text: string, where: string) => {
    const words = normalise(text);
    const before = listed.get(words);
    if (before) problems.push(`${where}: has the same words as ${before}`);
    listed.set(words, where);
    if (!onPage.has(words)) problems.push(`${where}: its words are not in ${README}: "${words}"`);
  };

  const gaps = new Map<string, Gap>();
  given.knownGaps.forEach((gap, i) => {
    if (gaps.has(gap.id)) problems.push(`knownGaps[${i}]: ${gap.id} is on the known-gap list twice`);
    gaps.set(gap.id, gap);
    if (!given.claims.some(({ id }) => id === gap.id)) problems.push(`knownGaps[${i}]: ${gap.id} is the id of no claim`);
    const wrong = missingProblem(root, gap.missing);
    if (wrong) problems.push(`${gap.id}: its entry on the known-gap list ${wrong}`);
    const held = [
      ...namedTestProblems(root, gap.missing ?? ''),
      ...(gap.uses ?? []).flatMap((uses) => usesProblems(root, uses)),
      ...(gap.searched ?? []).flatMap((searched) => searchedProblems(root, searched)),
      ...readProblems(root, given.claims.find(({ id }) => id === gap.id)?.text ?? '', gap),
    ];
    if (NOTHING_FOUND.test(gap.missing ?? '') && !gap.uses?.length && !gap.searched?.length) {
      held.push('says what no test holds and not what was searched for');
    }
    for (const one of held) problems.push(`${gap.id}: its entry on the known-gap list ${one}`);
  });

  const ids = new Set<string>();
  for (const { id, page: named, kind, text, proof, furtherProofs } of given.claims) {
    if (!ID.test(id)) problems.push(`${id}: is not an id of the form AIM-JAVA-README-001`);
    if (ids.has(id)) problems.push(`${id}: is used twice`);
    if (given.retiredIds.includes(id)) problems.push(`${id}: is retired`);
    ids.add(id);
    if (named !== README) problems.push(`${id}: names the page ${named}, not ${README}`);
    if (!KINDS.includes(kind)) problems.push(`${id}: kind "${kind}" is not one of ${KINDS.join(', ')}`);
    list(text, id);

    if (!proof) {
      if (!gaps.has(id)) problems.push(`${id}: has neither a proof nor an entry on the known-gap list`);
      if (furtherProofs) problems.push(`${id}: has furtherProofs and no proof`);
      continue;
    }
    const wrong = [proof, ...(furtherProofs ?? [])].map((one) => problemOfProof(root, one, suites)).filter(Boolean);
    for (const one of wrong) problems.push(`${id}: ${one}`);
    if (gaps.has(id) && !wrong.length) problems.push(`${id}: is on the known-gap list although its proof exists`);
    else if (gaps.has(id)) problems.push(`${id}: is on the known-gap list and names a proof`);
    if (gaps.has(id) || wrong.length) continue;
    const proofs = [proof, ...(furtherProofs ?? [])];
    for (const one of proofs.flatMap((each) => heldProblems(root, text, each))) problems.push(`${id}: ${one}`);
    const unheld = unheldWords(text, proofs);
    if (unheld.length) problems.push(`${id}: no proof says it holds these words of the statement: ${unheld.join(' ')}`);
  }
  given.otherStatements.forEach(({ text, why }, i) => {
    list(text, `otherStatements[${i}]`);
    if (!why?.trim()) problems.push(`otherStatements[${i}]: does not say why it is no claim`);
  });

  for (const { line, text } of statements) {
    if (!listed.has(text)) {
      problems.push(`${README}:${line}: is in neither claims nor otherStatements of ${INDEX}: "${text}"`);
    }
  }
  return problems;
}

describe('the claims index of the Java SDK README', () => {
  it('has each statement of the README, in its words, with a proof that exists or a listed gap', () => {
    expect(problemsOf(index, readme)).toEqual([]);
  }, 60_000);

  it('reads the whole README, by the three forms the root README is read by', () => {
    expect(index.schemaVersion).toBe(1);
    expect(index.pages).toEqual([{ path: README, statements: ['list', 'table', 'prose'] }]);
    expect(index.claims.length).toBeGreaterThan(0);
  });

  it('counts each claim once, as proven or as a gap', () => {
    const proven = index.claims.filter(({ proof }) => proof).length;
    expect(proven).toBeGreaterThan(0);
    expect(proven + index.knownGaps.length).toBe(index.claims.length);
  });

  it('has proofs of both sorts: Java tests that are read, and tests the check runs', () => {
    const proofs = index.claims.flatMap(({ proof, furtherProofs }) => (proof ? [proof, ...(furtherProofs ?? [])] : []));
    const java = proofs.filter(({ path }) => path.endsWith('.java'));
    expect(java.length).toBeGreaterThan(0);
    expect(java.length).toBeLessThan(proofs.length);
    for (const { path } of java) expect(path.startsWith(`${JAVA_TESTS}src/test/java/`), path).toBe(true);
  });

  it('reads from the CI workflow which test classes of sdk/java its command selects', () => {
    const at = (name: string) => `${JAVA_TEST_SOURCE}/java/org/opena2a/aim/${name}.java`;
    expect(ciRunsJava(REPO_ROOT, at('client/AIMClientServerContractTest'))).toBe(true);
    expect(ciRunsJava(REPO_ROOT, at('client/AIMClientIntegrationTest'))).toBe(true);
    expect(ciRunsJava(REPO_ROOT, at('atx/CrlCacheTest'))).toBe(true);
    expect(ciRunsJava(REPO_ROOT, at('client/LiveBackendTest'))).toBe(false);
    expect(ciRunsJava(REPO_ROOT, at('client/SdkApiRouteTable'))).toBe(false);
    expect(ciRunsJava(REPO_ROOT, at('RealWorldIntegrationTest'))).toBe(false);
    expect(ciRunsJava(REPO_ROOT, at('credentials/CredentialManagerTest'))).toBe(false);
  });

  // A gap's sentence is the result of this index, so what it says of the tree is read from the tree.
  it('has, for each gap that counts uses in the source, the files and the numbers the source has today', () => {
    const counted = index.knownGaps.flatMap(({ id, uses }) => (uses ?? []).map((one) => ({ id, ...one })));
    for (const { id, of, under, in: files, ciRuns } of counted) {
      expect(usesIn(REPO_ROOT, of, under), `${id}: "${of}" under ${under}`).toEqual(files);
      for (const path of ciRuns ?? []) expect(Object.keys(files), `${id}: ${path}`).toContain(path);
    }
  });

  // What an entry says of a test is read from the body of the test, not from its name: one table over
  // every proof and every gap. A proof names the words it proves and a line its test asserts, the proofs
  // of a statement leave none of its words unheld, and a gap that is no contradiction says what was
  // searched for and where it stands, with every test and line it names in the tree.
  it('holds every entry to the bodies of the tests: each proof of each statement, and each gap that says what no test holds', () => {
    const { normalise } = checker;
    const rows: string[] = [];
    for (const { id, text, proof, furtherProofs } of index.claims) {
      if (!proof) continue;
      const proofs = [proof, ...(furtherProofs ?? [])];
      for (const one of proofs) {
        const row = `${id}: ${one.path}: ${one.name}`;
        const body = bodyOfTest(REPO_ROOT, one);
        expect(body, row).not.toBeNull();
        expect(one.holds?.trim(), row).toBeTruthy();
        expect(normalise(text), row).toContain(normalise(one.holds!));
        expect(one.asserts?.length, row).toBeGreaterThan(0);
        for (const line of one.asserts!) expect(normalise(body!), row).toContain(normalise(line));
        expect(one.asserts!.filter((line) => ASSERTION.test(line)).length, row).toBeGreaterThan(0);
        expect(heldProblems(REPO_ROOT, text, one), row).toEqual([]);
        rows.push(row);
      }
      expect(unheldWords(text, proofs), id).toEqual([]);
    }
    expect(rows.length).toBeGreaterThan(index.claims.filter(({ proof }) => proof).length);

    for (const { id, missing, uses, searched } of index.knownGaps) {
      const looked = [
        ...(uses ?? []).map((one) => usesProblems(REPO_ROOT, one)),
        ...(searched ?? []).map((one) => searchedProblems(REPO_ROOT, one)),
      ];
      expect(CONTRADICTED.test(missing) || looked.length > 0, `${id}: is no contradiction and says of no search`).toBe(true);
      if (NOTHING_FOUND.test(missing)) expect(looked.length, id).toBeGreaterThan(0);
      expect(looked.flat(), id).toEqual([]);
      expect(namedTestProblems(REPO_ROOT, missing), id).toEqual([]);
      rows.push(id);
    }
    expect(rows.filter((row) => !row.includes(': '))).toHaveLength(index.knownGaps.length);
  }, 60_000);

  // The fault three readers found is one: a gap's sentence said what no test holds, or what a test is, from a
  // search that was narrower than the statement or from a test's name. One table over every gap: each test the
  // sentence names stands beside lines of its body, and the sentence names every test class whose code uses a
  // code name of the statement and every test file its own searches found.
  it('holds every gap to the tests that touch its statement: lines of each test it names, and the name of each test class or file a search finds', () => {
    const rows: string[] = [];
    for (const gap of index.knownGaps) {
      const { text } = index.claims.find(({ id }) => id === gap.id)!;
      expect(readProblems(REPO_ROOT, text, gap), gap.id).toEqual([]);
      for (const { test, proof } of testsNamedIn(REPO_ROOT, gap.missing)) {
        const lines = gap.tests!.find((row) => row.test === test)!.lines;
        const body = checker.normalise(bodyOfTest(REPO_ROOT, proof)!);
        for (const line of lines) expect(body, `${gap.id}: ${test}`).toContain(checker.normalise(line));
        rows.push(`${gap.id}: ${test}`);
      }
      for (const { name } of mustNameOf(REPO_ROOT, text, gap)) {
        expect(says(gap.missing, name), `${gap.id}: ${name}`).toBe(true);
        rows.push(`${gap.id}: names ${name}`);
      }
    }
    // What the readers named: the route test of the server, and on each row of the risk table the tests that
    // agree or disagree with it.
    const risk = (row: number, test: string) => `AIM-JAVA-README-0${row}: ${test}`;
    expect(rows).toEqual(expect.arrayContaining([
      'AIM-JAVA-README-002: TestVerificationRoute_ACallOutsideTheGrantsIsDeniedOnceStrictModeIsOn',
      'AIM-JAVA-README-002: names capability_restriction_routes_test.go',
      ...[14, 15, 16, 17].flatMap((row) => [
        risk(row, 'SecurityFeaturesTest.testRiskLevelRequiresApproval'),
        risk(row, 'AIMToolExecutorTest.testRiskDetection'),
        risk(row, 'AIMClientTest.riskLevel_hasCorrectValues'),
        risk(row, 'names SecurityFeaturesTest'),
        risk(row, 'names AIMClientTest'),
      ]),
      ...[15, 16, 17].map((row) => risk(row, 'names AIMToolExecutorTest')),
      risk(14, 'SecurityFeaturesTest.testRiskDetectorMediumRead'),
      risk(14, 'SecurityFeaturesTest.testRiskDetectorLowUnknown'),
      risk(15, 'SecurityFeaturesTest.testRiskDetectorMediumWrite'),
      risk(16, 'SecurityFeaturesTest.testRiskDetectorHighPayment'),
      risk(16, 'SecurityFeaturesTest.testRiskDetectorHighDelete'),
      risk(17, 'SecurityFeaturesTest.testRiskDetectorCriticalAdmin'),
      risk(17, 'SecurityFeaturesTest.testRiskDetectorHighDelete'),
      ...[16, 17].map((row) => risk(row, 'TestJITFlag_StrictModeDenialIsPendingAndKeepsTheServersReason')),
    ]));
    // The third gap that named that test of the server, AIM-JAVA-README-018, is closed: the aspect passes
    // jitAccess on, and the "JIT access" section's statements are proven. The test is now the first proof of
    // the statement that a call strict mode would deny becomes an approval request, and no gap of that
    // section is left.
    const strict = index.claims.filter(({ proof, furtherProofs }) => [proof, ...(furtherProofs ?? [])]
      .some((one) => one?.name === 'TestJITFlag_StrictModeDenialIsPendingAndKeepsTheServersReason'));
    expect(strict.map(({ id }) => id)).toEqual(['AIM-JAVA-README-031']);
    expect(strict[0].proof!.name).toBe('TestJITFlag_StrictModeDenialIsPendingAndKeepsTheServersReason');
    const section = ['018', '019', '031', '032', '033', '034', '035', '036', '037', '038'].map((row) => `AIM-JAVA-README-${row}`);
    for (const id of section) expect(index.claims.find((claim) => claim.id === id)?.proof, id).toBeTruthy();
    expect(index.knownGaps.filter(({ id }) => section.includes(id))).toEqual([]);
    // No gap is left that names no test and has nothing a search would find.
    expect(new Set(rows.map((row) => row.split(': ')[0])).size).toBe(index.knownGaps.length);
  }, 60_000);

  // The command is what tells whether a proof is run, so it has to be the one a test job runs.
  it('names, for each suite of its proofs, a command one job of the CI workflow runs in that folder', () => {
    const jobs = readFileSync(join(REPO_ROOT, '.github', 'workflows', 'ci.yml'), 'utf8').split(/^ {2}(?=[\w-]+:\s*$)/m);
    for (const { path, command } of index.suites) {
      const runs = jobs.filter((job) => job.includes(`working-directory: ${path}\n`) && job.includes(command));
      expect(runs, `${path}: ${command}`).toHaveLength(1);
    }
  });
});

describe('a planted fault in the claims index of the Java SDK README', () => {
  let copy: Index;
  let proven: Claim;
  let javaProven: Claim;
  let gap: Claim;

  beforeAll(() => {
    copy = structuredClone(index);
    proven = copy.claims.find(({ proof }) => proof && !proof.path.endsWith('.java'))!;
    javaProven = copy.claims.find(({ proof }) => proof?.path.endsWith('.java'))!;
    gap = copy.claims.find(({ proof }) => !proof)!;
  });

  /** The problems with one entry changed, and the entry put back. */
  function withChange<T extends object>(entry: T, change: Partial<T>): string[] {
    const before = { ...entry };
    Object.assign(entry, change);
    try {
      return problemsOf(copy, readme);
    } finally {
      for (const key of Object.keys(entry)) delete (entry as Record<string, unknown>)[key];
      Object.assign(entry, before);
    }
  }

  it('is reported when the words of an entry are not in the README', () => {
    const problems = withChange(proven, { text: `${proven.text} Reworded.` });
    expect(problems).toHaveLength(3);
    expect(problems[0]).toContain(`${proven.id}: its words are not in ${README}`);
    expect(problems[1]).toBe(`${proven.id}: no proof says it holds these words of the statement: Reworded`);
    expect(problems[2]).toContain(`is in neither claims nor otherStatements of ${INDEX}: "${proven.text}"`);
  });

  it('is reported when a proof names a file or a test that does not exist, first or further', () => {
    const { path, name } = proven.proof!;
    for (const wrong of [{ path: `${path}.gone.test.ts`, name }, { path, name: `${name}, reworded` }]) {
      for (const change of [{ proof: wrong }, { furtherProofs: [wrong] }]) {
        const problems = withChange(proven, change);
        expect(problems).toHaveLength(1);
        expect(problems[0]).toContain(`${proven.id}: `);
      }
    }
  });

  it('is reported when a Java proof names a file, a class or a test method that is not there', () => {
    const proof = javaProven.proof!;
    for (const [wrong, finding] of [
      [{ ...proof, path: proof.path.replace(/\.java$/, 'Gone.java') }, 'there is no such file'],
      [{ ...proof, class: `${proof.class}Gone` }, `the file declares no class ${proof.class}Gone`],
      [{ ...proof, name: `${proof.name}Gone` }, `the class has no test method ${proof.name}Gone`],
      [{ ...proof, name: 'registeredClient' }, 'the class has no test method registeredClient'],
      [{ path: proof.path, name: proof.name }, 'names a test by path, class and name'],
      [{ ...proof, path: proof.path.replace(JAVA_TESTS, 'sdk/python/') }, `is not under ${JAVA_TESTS}`],
    ] as const) {
      for (const change of [{ proof: wrong }, { furtherProofs: [wrong] }]) {
        const problems = withChange(javaProven, change);
        expect(problems, finding).toHaveLength(1);
        expect(problems[0]).toContain(`${javaProven.id}: `);
        expect(problems[0]).toContain(finding);
      }
    }
  });

  it('is reported when an entry has neither a proof nor a place on the known-gap list', () => {
    expect(withChange(proven, { proof: null, furtherProofs: undefined })).toEqual([
      `${proven.id}: has neither a proof nor an entry on the known-gap list`,
    ]);
    const listing = copy.knownGaps.find(({ id }) => id === gap.id)!;
    expect(withChange(listing, { id: 'AIM-JAVA-README-999' })).toEqual([
      expect.stringContaining('AIM-JAVA-README-999 is the id of no claim'),
      `${gap.id}: has neither a proof nor an entry on the known-gap list`,
    ]);
    expect(withChange(listing, { missing: ' ' })).toEqual([
      `${gap.id}: its entry on the known-gap list does not say what is missing`,
    ]);
  });

  it('is reported when an entry is on the known-gap list although a proof for it exists', () => {
    for (const { proof } of [proven, javaProven]) {
      expect(withChange(gap, { proof })).toEqual([`${gap.id}: is on the known-gap list although its proof exists`]);
    }
  });

  // Over every proof of every statement that has more than one: taken away, the words it alone held are reported.
  it('is reported for every proof that alone holds words of its statement, when that proof is taken away', () => {
    const alone: string[] = [];
    for (const claim of copy.claims) {
      const proofs = claim.proof ? [claim.proof, ...(claim.furtherProofs ?? [])] : [];
      if (proofs.length < 2) continue;
      proofs.forEach((taken, at) => {
        const rest = proofs.filter((_, other) => other !== at);
        const left = unheldWords(claim.text, rest);
        const row = `${claim.id}: ${taken.name}`;
        expect(withChange(claim, { proof: rest[0], furtherProofs: rest.slice(1) }), row).toEqual(
          left.length ? [`${claim.id}: no proof says it holds these words of the statement: ${left.join(' ')}`] : [],
        );
        if (left.length) alone.push(`${row}: ${left.join(' ')}`);
      });
    }
    expect(alone.length).toBeGreaterThan(0);
    // The test that reads the state of an expired row is the one proof that the page shows the request as expired.
    expect(alone).toContain('AIM-JAVA-README-020: renders no button on a row that is %s, and says who decided it: the page shows it as expired');
  }, 60_000);

  // Over every gap that says what no test holds: without what was searched for, it is reported.
  it('is reported for every gap that says what no test holds, when what was searched for is taken away', () => {
    const said = copy.knownGaps.filter(({ missing }) => NOTHING_FOUND.test(missing));
    expect(said.length).toBeGreaterThan(0);
    expect(said.map(({ id }) => id)).toEqual(expect.arrayContaining([14, 15, 16, 17].map((row) => `AIM-JAVA-README-0${row}`)));
    for (const listing of said) {
      expect(withChange(listing, { uses: undefined, searched: undefined }), listing.id).toEqual([
        `${listing.id}: its entry on the known-gap list says what no test holds and not what was searched for`,
      ]);
    }
  }, 60_000);

  // Over every gap: each name its sentence has to have, taken out, and each row of lines, taken away, is reported.
  it('is reported for every gap, when a test class or file its sentence has to name is taken out, or the lines of a test it names', () => {
    let taken = 0;
    for (const listing of copy.knownGaps) {
      const { text } = copy.claims.find(({ id }) => id === listing.id)!;
      for (const name of new Set(mustNameOf(REPO_ROOT, text, listing).map((one) => one.name))) {
        const without = { ...listing, missing: listing.missing.split(name).join('Elsewhere') };
        const problems = readProblems(REPO_ROOT, text, without);
        expect(problems.filter((one) => one.startsWith(`does not name ${name}, `)).length, `${listing.id}: ${name}`).toBeGreaterThan(0);
        taken += 1;
      }
      for (const { test } of testsNamedIn(REPO_ROOT, listing.missing)) {
        const rest = (listing.tests ?? []).filter((row) => row.test !== test);
        expect(readProblems(REPO_ROOT, text, { ...listing, tests: rest }), `${listing.id}: ${test}`).toEqual([
          `names the test ${test} and gives no line of its body`,
        ]);
        const other = [...rest, { test, lines: ['assertEquals("not", "a line of this test");'] }];
        expect(readProblems(REPO_ROOT, text, { ...listing, tests: other }), `${listing.id}: ${test}`).toEqual([
          `says of the test ${test} a line its body does not have: "assertEquals("not", "a line of this test");"`,
        ]);
        taken += 1;
      }
    }
    expect(taken).toBeGreaterThan(copy.knownGaps.length);
    // Wired into the whole reading: the route test of the server, named without its lines.
    const routes = copy.knownGaps.find(({ missing }) => missing.includes('TestVerificationRoute_ACallOutsideTheGrantsIsDeniedOnceStrictModeIsOn'))!;
    expect(withChange(routes, { tests: [] }).filter((one) => one.includes('TestVerificationRoute_'))).toEqual([
      `${routes.id}: its entry on the known-gap list names the test TestVerificationRoute_ACallOutsideTheGrantsIsDeniedOnceStrictModeIsOn and gives no line of its body`,
    ]);
  }, 60_000);

  it('is reported when a contradiction cites no line of code', () => {
    const listing = copy.knownGaps.find(({ id }) => id === gap.id)!;
    for (const missing of [
      'the code has contradicted this',
      'contradicted: sdk/java/src/main/java/org/opena2a/aim/Gone.java:1 does otherwise',
      'contradicted: sdk/java/pom.xml:99999 does otherwise',
    ]) {
      // The sentence put in names no test, which is reported too and is not what this case is about.
      const problems = withChange(listing, { missing }).filter((one) => !one.includes(' does not name '));
      expect(problems, missing).toHaveLength(1);
      expect(problems[0]).toContain(`${gap.id}: `);
    }
  });

  it('is reported when the README gains a sentence, a list item or a table row, and not for fenced code', () => {
    const added = (markdown: string) => problemsOf(index, `${readme}\n${markdown}\n`);
    for (const [markdown, text] of [
      ['The SDK also sings.', 'The SDK also sings.'],
      ['- **Songs**: The SDK also sings', '**Songs**: The SDK also sings'],
      ['| Call | Does |\n|---|---|\n| `sing()` | Sings |', '| `sing()` | Sings |'],
    ]) {
      const problems = added(markdown);
      expect(problems, markdown).toHaveLength(1);
      expect(problems[0]).toContain(`"${text}"`);
    }
    expect(added('```java\nagent.sing();\n```')).toEqual([]);
  });
});

/**
 * The same rule on a small repository made here: a README of three statements,
 * one Java test class, and an index. Each case changes one thing.
 */
describe('a README, an index and a Java test made for this test', () => {
  const TEST = 'sdk/java/src/test/java/tool/GreeterTest.java';
  const PAGE = [
    '# Greeter',
    '',
    'A small SDK.',
    '',
    '`greet()` returns a greeting. `part()` returns a farewell.',
    '',
    '```java',
    'greeter.sing();',
    '```',
    '',
  ].join('\n');
  let root: string;

  const small = (): Index => ({
    schemaVersion: 1,
    pages: [{ path: README, statements: ['list', 'table', 'prose'] }],
    retiredIds: [],
    suites: [],
    claims: [
      {
        id: 'AIM-JAVA-README-001', page: README, kind: 'does', text: '`greet()` returns a greeting.',
        proof: {
          path: TEST, class: 'GreeterTest', name: 'greetReturnsAGreeting',
          holds: '`greet()` returns a greeting', asserts: ['assertEquals("hello", greeting);'],
        },
      },
      { id: 'AIM-JAVA-README-002', page: README, kind: 'does', text: '`part()` returns a farewell.', proof: null },
    ],
    knownGaps: [{
      id: 'AIM-JAVA-README-002',
      missing: 'no test calls part(): GreeterTest.greetReturnsAGreeting calls helper() and nothing else, as TestGreets in greeter_test.go and greeter.test.ts do',
      tests: [
        { test: 'GreeterTest.greetReturnsAGreeting', lines: ['helper();', 'assertEquals("hello", greeting);'] },
        { test: 'TestGreets', lines: ['greet()'] },
      ],
      uses: [{ of: 'helper(', under: 'sdk/java/src', in: { [TEST]: 2 }, ciRuns: [TEST] }],
    }],
    otherStatements: [{ text: 'A small SDK.', why: 'what the package is' }],
  });

  beforeAll(() => {
    root = mkdtempSync(join(tmpdir(), 'java-sdk-readme-claims-'));
    mkdirSync(dirname(join(root, TEST)), { recursive: true });
    writeFileSync(join(root, TEST), [
      'package tool;',
      '',
      'import org.junit.jupiter.api.Disabled;',
      'import org.junit.jupiter.api.DisplayName;',
      'import org.junit.jupiter.api.Test;',
      '',
      '// class CommentedTest { @Test void partReturnsAFarewell() {} }',
      'class GreeterTest {',
      '    @Test',
      '    @DisplayName("greet() returns a greeting; void partReturnsAFarewell() {")',
      '    void greetReturnsAGreeting() throws Exception {',
      '        helper();',
      '        assertEquals("hello", greeting);',
      '    }',
      '',
      '    @Test',
      '    @Disabled("not yet")',
      '    void partIsDisabled() {',
      '        assertEquals("bye", farewell);',
      '    }',
      '',
      '    private void helper() {',
      '    }',
      '}',
      '',
    ].join('\n'));

    const write = (path: string, text: string) => {
      mkdirSync(dirname(join(root, path)), { recursive: true });
      writeFileSync(join(root, path), text);
    };
    write('apps/backend/greeter/greeter_test.go', 'package greeter\n\nimport "testing"\n\nfunc TestGreets(t *testing.T) {\n\tgreet()\n}\n');
    write('sdk/typescript/tests/greeter.test.ts', "it('greets', () => {});\n");
    write('.github/workflows/ci.yml', "jobs:\n  java:\n    steps:\n      - run: mvn -B test -Dtest='tool.*Test,!SlowTest'\n");
  });

  afterAll(() => rmSync(root, { recursive: true, force: true }));

  it('holds as written', () => {
    expect(problemsOf(small(), PAGE, root)).toEqual([]);
  });

  it('catches a statement without a proof: no entry, no proof and no listed gap, or a proof that is not there', () => {
    const noEntry = small();
    noEntry.claims.pop();
    noEntry.knownGaps = [];
    expect(problemsOf(noEntry, PAGE, root)).toEqual([
      `${README}:5: is in neither claims nor otherStatements of ${INDEX}: "\`part()\` returns a farewell."`,
    ]);

    const unlisted = small();
    unlisted.knownGaps = [];
    expect(problemsOf(unlisted, PAGE, root)).toEqual([
      'AIM-JAVA-README-002: has neither a proof nor an entry on the known-gap list',
    ]);

    // Named in a comment and in a string of the file, declared nowhere; a helper; a disabled test; another class.
    for (const [proof, finding] of [
      [{ path: TEST, class: 'GreeterTest', name: 'partReturnsAFarewell' }, 'the class has no test method partReturnsAFarewell'],
      [{ path: TEST, class: 'GreeterTest', name: 'helper' }, 'the class has no test method helper'],
      [{ path: TEST, class: 'GreeterTest', name: 'partIsDisabled' }, 'is skipped: @Disabled covers it'],
      [{ path: TEST, class: 'CommentedTest', name: 'partReturnsAFarewell' }, 'the file declares no class CommentedTest'],
      [{ path: TEST.replace('Greeter', 'Parter'), class: 'ParterTest', name: 'partReturnsAFarewell' }, 'there is no such file'],
    ] as const) {
      const unproven = small();
      unproven.claims[1].proof = proof;
      unproven.knownGaps = [];
      const problems = problemsOf(unproven, PAGE, root);
      expect(problems, finding).toHaveLength(1);
      expect(problems[0]).toContain('AIM-JAVA-README-002: ');
      expect(problems[0]).toContain(finding);
    }
  });

  it('catches a gap that is listed although its proof exists, and words that left the README', () => {
    const mended = small();
    mended.claims[1].proof = { path: TEST, class: 'GreeterTest', name: 'greetReturnsAGreeting' };
    expect(problemsOf(mended, PAGE, root)).toEqual([
      'AIM-JAVA-README-002: is on the known-gap list although its proof exists',
    ]);

    const problems = problemsOf(small(), PAGE.replace('a greeting', 'a salute'), root);
    expect(problems).toHaveLength(2);
    expect(problems[0]).toContain(`AIM-JAVA-README-001: its words are not in ${README}`);
    expect(problems[1]).toContain('"`greet()` returns a salute."');
  });

  it('catches an entry that the body of a test does not bear out: a line of another test, no assertion, words no proof holds, a search that found otherwise', () => {
    const proofWith = (change: Partial<Proof>): string[] => {
      const changed = small();
      Object.assign(changed.claims[0].proof!, change);
      return problemsOf(changed, PAGE, root);
    };
    const said = 'AIM-JAVA-README-001: the proof GreeterTest."greetReturnsAGreeting" ';

    // The line is in the file, in the body of the test after this one.
    expect(proofWith({ asserts: ['assertEquals("bye", farewell);'] })).toEqual([
      `${said}names a line the test's body does not have: "assertEquals("bye", farewell);"`,
    ]);
    expect(proofWith({ asserts: ['helper();'] })).toEqual([`${said}names no line that asserts`]);
    expect(proofWith({ asserts: [] })).toEqual([`${said}names no line of the test's body`]);
    expect(proofWith({ asserts: undefined })).toEqual([`${said}names no line of the test's body`]);
    expect(proofWith({ holds: '`greet()` returns' })).toEqual([
      'AIM-JAVA-README-001: no proof says it holds these words of the statement: a greeting',
    ]);
    expect(proofWith({ holds: '`part()` returns a farewell' })).toEqual([
      `${said}does not say, in words of the statement, what it holds`,
      'AIM-JAVA-README-001: no proof says it holds these words of the statement: greet returns a greeting',
    ]);
    // Two proofs may hold the same words, the one that holds fewer named first.
    const both = small();
    both.claims[0].furtherProofs = [{ ...both.claims[0].proof! }];
    both.claims[0].proof!.holds = 'returns a greeting';
    expect(problemsOf(both, PAGE, root)).toEqual([]);
    expect(proofWith({ searched: [{ of: 'helper(', under: TEST, in: { [TEST]: 2 } }] })).toEqual([]);
    expect(proofWith({ searched: [{ of: 'helper(', under: TEST, in: {} }] })).toEqual([
      `${said}counts 0 of "helper(" in ${TEST}, which has 2`,
    ]);

    const gapWith = (change: Partial<Gap>): string[] => {
      const changed = small();
      Object.assign(changed.knownGaps[0], change);
      return problemsOf(changed, PAGE, root);
    };
    const listed = 'AIM-JAVA-README-002: its entry on the known-gap list ';
    expect(gapWith({ uses: undefined })).toEqual([`${listed}says what no test holds and not what was searched for`]);
    for (const missing of ['none calls part()', 'part() is held only by a test that skips itself']) {
      expect(gapWith({ missing, uses: undefined }), missing).toEqual([`${listed}says what no test holds and not what was searched for`]);
    }
    // As written: the name in the comment and in the string of the file is counted, which `uses` leaves out.
    expect(gapWith({ uses: undefined, searched: [{ of: 'partReturnsAFarewell(', under: 'sdk/java/src/test', in: { [TEST]: 2 } }] })).toEqual([]);
    expect(gapWith({ uses: undefined, searched: [{ of: 'partReturnsAFarewell(', under: 'sdk/java/src/test', in: {} }] })).toEqual([
      `${listed}counts 0 of "partReturnsAFarewell(" in ${TEST}, which has 2`,
    ]);
    expect(gapWith({ searched: [{ of: 'TestGreets', under: 'apps/backend', in: { 'apps/backend/greeter/greeter_test.go': 1, [TEST]: 1 } }] })).toEqual([
      `${listed}counts 1 of "TestGreets" in ${TEST}, which has 0`,
    ]);
    expect(gapWith({ searched: [{ of: 'part(', under: 'sdk/python', in: {} }] })).toEqual([
      `${listed}searched for "part(" in sdk/python, which is not in the tree`,
    ]);
    expect(gapWith({ searched: [{ of: 'part(', under: '../elsewhere', in: {} }] })).toEqual([
      `${listed}searched for "part(" in ../elsewhere, which is not in the tree`,
    ]);
    expect(gapWith({ missing: 'no test calls part(), which GreeterTest.java:11 would' })).toEqual([]);
    expect(gapWith({ missing: 'no test calls part(), which GreeterTest.java:999 would' })).toEqual([
      `${listed}cites GreeterTest.java:999, which is no line of code of a GreeterTest.java under sdk/java/src`,
    ]);
  });

  it('catches a gap whose sentence the tree does not bear out: a use it does not count, a class CI does not select, a test that is not there', () => {
    const gapWith = (change: Partial<Uses>, missing?: string): string[] => {
      const changed = small();
      Object.assign(changed.knownGaps[0].uses![0], change);
      if (missing) changed.knownGaps[0].missing = missing;
      return problemsOf(changed, PAGE, root);
    };
    const said = 'AIM-JAVA-README-002: its entry on the known-gap list ';

    // The call and the declaration are two uses; the name in a comment and in a string is none.
    expect(gapWith({ in: { [TEST]: 1 } })).toEqual([`${said}counts 1 of "helper(" in ${TEST}, whose code has 2`]);
    expect(gapWith({ in: {} })).toEqual([`${said}counts 0 of "helper(" in ${TEST}, whose code has 2`]);
    const other = TEST.replace('Greeter', 'Parter');
    expect(gapWith({ in: { [TEST]: 2, [other]: 1 } })).toEqual([`${said}counts 1 of "helper(" in ${other}, whose code has 0`]);
    expect(gapWith({ of: 'partReturnsAFarewell(', ciRuns: undefined })).toEqual([
      `${said}counts 2 of "partReturnsAFarewell(" in ${TEST}, whose code has 0`,
    ]);
    expect(gapWith({ of: 'partReturnsAFarewell(', in: {}, ciRuns: [] })).toEqual([]);

    expect(gapWith({ ciRuns: [] })).toEqual([
      `${said}says the CI command for sdk/java selects [] of the files with "helper("; it selects [${TEST}]`,
    ]);
    expect(gapWith({ under: 'sdk/python' })).toEqual([`${said}counts "helper(" in sdk/python, which is not under ${JAVA_TESTS}`]);
    expect(gapWith({ of: ' ' })).toEqual([`${said}has a \`uses\` without \`of\`, \`under\` and \`in\``]);

    for (const [missing, finding] of [
      ['GreeterTest.partReturnsAFarewell holds part()', 'names the test GreeterTest.partReturnsAFarewell: '],
      ['GreeterTest.partIsDisabled holds part()', 'names the test GreeterTest.partIsDisabled: '],
      ['ParterTest.partReturnsAFarewell holds part()', 'names the test ParterTest.partReturnsAFarewell: there is no ParterTest.java'],
      ['only ParterTest calls part()', 'names the test class ParterTest: there is no ParterTest.java'],
      ['TestParts holds part()', 'names the test TestParts: no _test.go file under apps/backend declares it'],
      ['parter_test.go holds part()', 'names the test file parter_test.go'],
      ['parter.test.ts holds part()', 'names the test file parter.test.ts'],
    ] as const) {
      // GreeterTest is named beside it: the search for helper( finds that class.
      const problems = gapWith({}, `${missing}, unlike GreeterTest`);
      expect(problems, missing).toHaveLength(1);
      expect(problems[0]).toContain(`${said}${finding}`);
    }
  });

  it('catches a gap whose sentence was not read against the tests: a test named without a line of its body, a line of another test, a class a search finds and the sentence leaves out', () => {
    const gapWith = (change: Partial<Gap>, page: string = PAGE): string[] => {
      const changed = small();
      Object.assign(changed.knownGaps[0], change);
      if (page !== PAGE) changed.claims[1].text = '`helper()` returns a farewell.';
      return problemsOf(changed, page, root);
    };
    const listed = 'AIM-JAVA-README-002: its entry on the known-gap list ';
    const java = { test: 'GreeterTest.greetReturnsAGreeting', lines: ['helper();'] };
    const go = { test: 'TestGreets', lines: ['greet()'] };

    expect(gapWith({ tests: undefined })).toEqual([
      `${listed}names the test GreeterTest.greetReturnsAGreeting and gives no line of its body`,
      `${listed}names the test TestGreets and gives no line of its body`,
    ]);
    expect(gapWith({ tests: [java] })).toEqual([`${listed}names the test TestGreets and gives no line of its body`]);
    expect(gapWith({ tests: [{ ...java, lines: [] }, go] })).toEqual([
      `${listed}names the test GreeterTest.greetReturnsAGreeting and gives no line of its body`,
    ]);
    // The line is in the file, in the body of the test after the one named.
    expect(gapWith({ tests: [{ ...java, lines: ['assertEquals("bye", farewell);'] }, go] })).toEqual([
      `${listed}says of the test GreeterTest.greetReturnsAGreeting a line its body does not have: "assertEquals("bye", farewell);"`,
    ]);
    expect(gapWith({ tests: [java, { ...go, lines: ['part()'] }] })).toEqual([
      `${listed}says of the test TestGreets a line its body does not have: "part()"`,
    ]);

    // The search for helper( finds GreeterTest, and the sentence says "no test" without naming it.
    const unread = 'no test calls part(), as TestGreets in greeter_test.go shows';
    expect(gapWith({ missing: unread })).toEqual([`${listed}does not name GreeterTest, which its search for "helper(" found`]);
    expect(gapWith({ missing: unread, uses: undefined, searched: [{ of: 'TestGreets', under: 'apps/backend', in: { 'apps/backend/greeter/greeter_test.go': 1 } }] })).toEqual([]);
    expect(gapWith({ missing: 'no test calls part()', uses: undefined, searched: [{ of: 'TestGreets', under: 'apps/backend', in: { 'apps/backend/greeter/greeter_test.go': 1 } }] })).toEqual([
      `${listed}does not name greeter_test.go, which its search for "TestGreets" found`,
    ]);

    // A statement that gives a code name: the class whose code uses it is named, searched for or not.
    const helped = PAGE.replace('`part()` returns a farewell.', '`helper()` returns a farewell.');
    expect(gapWith({}, helped)).toEqual([]);
    expect(gapWith({ missing: 'none calls it', uses: undefined, searched: [{ of: 'TestGreets', under: 'apps/backend/greeter/greeter_test.go', in: { 'apps/backend/greeter/greeter_test.go': 1 } }] }, helped)).toEqual([
      `${listed}does not name GreeterTest, whose code has \`helper\` of the statement`,
      `${listed}does not name greeter_test.go, which its search for "TestGreets" found`,
    ]);
  });
});
