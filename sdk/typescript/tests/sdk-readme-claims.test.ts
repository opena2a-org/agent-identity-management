import { beforeAll, describe, expect, it } from 'vitest';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';
import { pathToFileURL } from 'url';

/**
 * docs/claims-typescript-sdk.json gives each statement sdk/typescript/README.md
 * makes about what the SDK does an id, the README's words for it, and the test
 * that proves it or the reason there is none. This test holds the README, the
 * index and the tests together. It is the counterpart of docs/claims.json and
 * claims-index.test.ts, and reads statements and proofs with the same script,
 * scripts/check-claims.mjs.
 *
 * What is the same: a statement is each sentence of a list item, each table row
 * below a header, and each sentence of a paragraph; fenced code is not read. A
 * proof is a test that exists, is not left out by a marker and is run by its
 * suite's command. A gap is an entry with `"proof": null` and a `reason`.
 *
 * Two parts of the root README's rule cannot be applied to this README:
 *
 *   - That rule finds an entry by an id written in the page, in a
 *     `<!--claim:ID-->` comment after the statement. This README has no such
 *     comments. An entry here carries the statement itself, as `text`, in place
 *     of a `textHash`, and is found by its words, with each run of whitespace
 *     read as one space.
 *   - That rule reads one section, "What you can do", in which every sentence
 *     is a claim. This README has no such section: what the SDK does is said on
 *     the whole page, among sentences that say something else. So the whole
 *     page is read, and each statement is in one of two lists: `claims`, when it
 *     says what the SDK does, or `otherStatements`, with `why`, when it does not
 *     (a pointer, a lead-in, advice, the licence, another product). A sentence
 *     added or reworded anywhere on the page is reported until it is in one.
 *
 * `furtherProofs` is an addition: many sentences here say several things, and no
 * one test proves them all. `proof` and `furtherProofs` together prove the
 * sentence. A sentence with a part that no test proves is a gap, and its reason
 * names that part. The reason of a statement the code contradicts begins with
 * "contradicted:" and the file and line that contradict it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const CHECKER = join(REPO_ROOT, 'scripts', 'check-claims.mjs');
const INDEX = 'docs/claims-typescript-sdk.json';
const README = 'sdk/typescript/README.md';

interface Proof { path: string; name: string }
interface Suite { path: string; command: string }
interface Claim {
  id: string;
  page: string;
  kind: string;
  text: string;
  proof: Proof | null;
  furtherProofs?: Proof[];
  reason?: string;
}
interface Index {
  schemaVersion: number;
  pages: { path: string; statements: string[] }[];
  retiredIds: string[];
  suites: Suite[];
  claims: Claim[];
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
  suitesOf(root: string, suites: Suite[]): unknown[];
  proofProblem(root: string, proof: Proof, suites: unknown[]): string | null;
}

const ID = /^AIM-TS-README-\d{3}$/;
const CONTRADICTED = /^contradicted: ([\w./-]+):(\d+) \S/;

let checker: Checker;
let index: Index;
let readme: string;

beforeAll(async () => {
  checker = (await import(pathToFileURL(CHECKER).href)) as Checker;
  index = JSON.parse(readFileSync(join(REPO_ROOT, INDEX), 'utf8')) as Index;
  readme = readFileSync(join(REPO_ROOT, README), 'utf8');
});

/** The checker's answer for a proof, kept: the tests of this file read the same proofs many times. */
const answers = new Map<string, string | null>();
function problemOfProof(proof: Proof, suites: unknown[]): string | null {
  const key = JSON.stringify([proof.path, proof.name]);
  if (!answers.has(key)) answers.set(key, checker.proofProblem(REPO_ROOT, proof, suites));
  return answers.get(key) ?? null;
}

/** Why the reason of a gap that says "contradicted" is not one, or null. */
function contradictionProblem(reason: string): string | null {
  if (!/contradicted/i.test(reason)) return null;
  const cited = CONTRADICTED.exec(reason);
  if (!cited) return 'says "contradicted" and does not begin with "contradicted: <file>:<line>"';
  const [, file, line] = cited;
  const path = join(REPO_ROOT, file);
  if (!existsSync(path)) return `cites ${file}, which does not exist`;
  const text = readFileSync(path, 'utf8').split('\n')[Number(line) - 1];
  return text?.trim() ? null : `cites ${file}:${line}, which is no line of code`;
}

/** Each way the index and the page disagree, one a line, empty when they hold. */
function problemsOf(given: Index, page: string): string[] {
  const { KINDS, blocksOf, statementsOf, isClaim, normalise, suitesOf } = checker;
  const problems: string[] = [];
  const forms = given.pages[0].statements;
  const statements = blocksOf(page).blocks.filter((block) => isClaim(block, forms)).flatMap(statementsOf);
  const onPage = new Set(statements.map(({ text }) => text));
  const suites = suitesOf(REPO_ROOT, given.suites);

  const listed = new Map<string, string>();
  const list = (text: string, where: string) => {
    const words = normalise(text);
    const before = listed.get(words);
    if (before) problems.push(`${where}: has the same words as ${before}`);
    listed.set(words, where);
    if (!onPage.has(words)) problems.push(`${where}: its words are not in ${README}: "${words}"`);
  };

  const ids = new Set<string>();
  for (const { id, page: named, kind, text, proof, furtherProofs, reason } of given.claims) {
    if (!ID.test(id)) problems.push(`${id}: is not an id of the form AIM-TS-README-001`);
    if (ids.has(id)) problems.push(`${id}: is used twice`);
    if (given.retiredIds.includes(id)) problems.push(`${id}: is retired`);
    ids.add(id);
    if (named !== README) problems.push(`${id}: names the page ${named}, not ${README}`);
    if (!KINDS.includes(kind)) problems.push(`${id}: kind "${kind}" is not one of ${KINDS.join(', ')}`);
    list(text, id);

    if (!proof) {
      if (!reason?.trim()) problems.push(`${id}: has neither a proof nor a reason for the gap`);
      else if (reason.includes('\n')) problems.push(`${id}: the reason is longer than one line`);
      else {
        const wrong = contradictionProblem(reason);
        if (wrong) problems.push(`${id}: ${wrong}`);
      }
      if (furtherProofs) problems.push(`${id}: has furtherProofs and no proof`);
      continue;
    }
    if (reason !== undefined) problems.push(`${id}: has a proof and a reason for a gap`);
    for (const one of [proof, ...(furtherProofs ?? [])]) {
      const wrong = problemOfProof(one, suites);
      if (wrong) problems.push(`${id}: ${wrong}`);
    }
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

describe('the claims index of the TypeScript SDK README', () => {
  it('has each statement of the README, in its words, with a proof that exists or a reason for the gap', () => {
    expect(problemsOf(index, readme)).toEqual([]);
  }, 60_000);

  it('reads the whole README, by the three forms the root README is read by', () => {
    expect(index.schemaVersion).toBe(1);
    expect(index.pages).toEqual([{ path: README, statements: ['list', 'table', 'prose'] }]);
    expect(index.claims.length).toBeGreaterThan(0);
  });

  // The command is what tells whether a proof is run, so it has to be the one a test job runs.
  it('names, for each suite of its proofs, a command one job of the CI workflow runs in that folder', () => {
    const jobs = readFileSync(join(REPO_ROOT, '.github', 'workflows', 'ci.yml'), 'utf8').split(/^ {2}(?=[\w-]+:\s*$)/m);
    for (const { path, command } of index.suites) {
      const runs = jobs.filter((job) => job.includes(`working-directory: ${path}\n`) && job.includes(command));
      expect(runs, `${path}: ${command}`).toHaveLength(1);
    }
  });
});

describe('a planted fault in the claims index of the TypeScript SDK README', () => {
  let copy: Index;
  let proven: Claim;
  let gap: Claim;

  beforeAll(() => {
    copy = structuredClone(index);
    proven = copy.claims.find(({ proof }) => proof)!;
    gap = copy.claims.find(({ proof }) => !proof)!;
  });

  /** The problems with one entry changed, and the entry put back. */
  function withChange(entry: Claim, change: Partial<Claim>): string[] {
    const before = { ...entry };
    Object.assign(entry, change);
    try {
      return problemsOf(copy, readme);
    } finally {
      for (const key of Object.keys(entry)) delete (entry as unknown as Record<string, unknown>)[key];
      Object.assign(entry, before);
    }
  }

  it('is reported when the words of an entry are not in the README', () => {
    const problems = withChange(proven, { text: `${proven.text} Reworded.` });
    expect(problems).toHaveLength(2);
    expect(problems[0]).toContain(`${proven.id}: its words are not in ${README}`);
    expect(problems[1]).toContain(`is in neither claims nor otherStatements of ${INDEX}: "${proven.text}"`);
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

  it('is reported when an entry has neither a proof nor a reason', () => {
    expect(withChange(proven, { proof: null, furtherProofs: undefined })).toEqual([
      `${proven.id}: has neither a proof nor a reason for the gap`,
    ]);
    expect(withChange(gap, { reason: ' ' })).toEqual([`${gap.id}: has neither a proof nor a reason for the gap`]);
  });

  it('is reported when a contradiction cites no line of code', () => {
    for (const reason of [
      'the code has contradicted this',
      'contradicted: sdk/typescript/src/gone.ts:1 does otherwise',
      'contradicted: sdk/typescript/src/version.ts:99999 does otherwise',
    ]) {
      const problems = withChange(gap, { reason });
      expect(problems, reason).toHaveLength(1);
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
    expect(added('```ts\nsing();\n```')).toEqual([]);
  });
});
