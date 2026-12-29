import { describe, it, expect } from 'vitest';
import {
  FENCE_MARK,
  HEADING,
  PYTHON,
  README,
  SHELL,
  SMALL_README,
  asCommand,
  changed,
  codeOnly,
  fences,
  page,
  read,
  sectionUnder,
} from './docs-quick-start-agrees-with-readme.test';

/**
 * sdk/python/README.md is the page the package index shows, so many readers
 * meet its Quick start before the root README's. The two sections give the
 * same steps: the same commands, names and values.
 *
 * Read, at test time and without changing them: the section under "Quick
 * start" of README.md and of sdk/python/README.md. Sections and fenced blocks
 * are read as tests/docs-quick-start-agrees-with-readme.test.ts reads them,
 * through its exports.
 *
 * Judged, with the root README as the reference: the lines of STEPS in the
 * fenced blocks of each section, compared whole, without comments and without
 * regard to how a call is broken over lines. A line of a step that only one of
 * the sections shows is a difference, whichever section it is. Not judged: the
 * text around the blocks, and commands that are no step of the root README
 * (`aim-sdk run`, `aim-sdk init`).
 *
 * A difference that is meant goes in MEANT with its reason. An entry that no
 * longer matches a difference fails the test, so the list cannot rot.
 */

const SDK_README = 'sdk/python/README.md';

interface Step {
  what: string;
  /** The languages of the fenced blocks the step is shown in. */
  languages: ReadonlySet<string>;
  /** Tells a line of the step from the other lines of those blocks. */
  line: RegExp;
}

const STEPS: readonly Step[] = [
  { what: 'install command', languages: SHELL, line: /\bpip3?\s+install\b/ },
  { what: 'login command', languages: SHELL, line: /\baim-sdk\s+login\b/ },
  { what: 'import line', languages: PYTHON, line: /^(?:from|import)\s+aim_sdk\b/ },
  { what: 'secure() call', languages: PYTHON, line: /(?<![\w.])secure\s*\(/ },
  { what: 'perform_action decorator', languages: PYTHON, line: /^@.*\.perform_action\b/ },
];

interface Difference {
  /** The step, as STEPS names it. */
  what: string;
  /** The line the root README shows; null when only the SDK README shows one. */
  root: string | null;
  /** The line the SDK README shows; null when it leaves the root README's out. */
  sdk: string | null;
}

interface Meant extends Difference {
  reason: string;
}

/** Differences that are meant, and those where the root README is the page that is wrong. */
const MEANT: readonly Meant[] = [];

/** A line of a step, and its 1-based line number on the page. */
interface Shown {
  text: string;
  at: number;
}

interface Found extends Difference {
  message: string;
}

/** Whether a command or statement goes on in the next line: a shell line ends in "\", a Python bracket is open. */
function goesOn(text: string, languages: ReadonlySet<string>): boolean {
  if (languages === SHELL) return text.endsWith('\\');
  const code = codeOnly(text);
  return (code.match(/[([{]/g) ?? []).length > (code.match(/[)\]}]/g) ?? []).length;
}

/** The lines of a step in a page's Quick start, each once, in the page's order. */
function shown(text: string, name: string, step: Step): Shown[] {
  const section = sectionUnder(text, HEADING, name);
  const sectionAt = text.slice(0, text.indexOf(section)).split('\n').length;
  const found = new Map<string, Shown>();
  for (const fence of fences(section)) {
    if (!step.languages.has(fence.lang)) continue;
    for (let index = 0; index < fence.lines.length; index += 1) {
      const at = sectionAt + fence.first + index;
      let whole = asCommand(fence.lines[index]);
      while (goesOn(whole, step.languages) && index + 1 < fence.lines.length) {
        index += 1;
        whole = `${whole.replace(/\s*\\$/, '')} ${asCommand(fence.lines[index])}`;
      }
      // a call broken over lines reads as the same call on one line
      const line = whole.replace(/([([{])\s+/g, '$1').replace(/,?\s+([)\]}])/g, '$1');
      if (step.line.test(line) && !found.has(line)) found.set(line, { text: line, at });
    }
  }
  return [...found.values()];
}

/**
 * The differences between the two Quick starts, step by step; empty when they agree. The lines
 * of a step that only one page shows are paired in their order, so a changed line is one
 * difference that names it on both pages.
 */
function differences(rootPage: string, sdkPage: string): Found[] {
  const says = (name: string, line: Shown | undefined) =>
    line ? `${name}:${line.at} shows \`${line.text}\`` : `the "${HEADING}" of ${name} shows no line for it`;
  return STEPS.flatMap((step) => {
    const inRoot = shown(rootPage, README, step);
    const inSdk = shown(sdkPage, SDK_README, step);
    const root = inRoot.filter((line) => !inSdk.some((other) => other.text === line.text));
    const sdk = inSdk.filter((line) => !inRoot.some((other) => other.text === line.text));
    return Array.from({ length: Math.max(root.length, sdk.length) }, (_, index) => ({
      what: step.what,
      root: root[index]?.text ?? null,
      sdk: sdk[index]?.text ?? null,
      message: `${step.what}: ${says(README, root[index])}; ${says(SDK_README, sdk[index])}`,
    }));
  });
}

/** The differences nobody listed, and the listed ones the pages no longer have. */
function judged(found: readonly Found[], meant: readonly Meant[]): { open: string[]; stale: string[] } {
  const same = (one: Difference, other: Difference) =>
    one.what === other.what && one.root === other.root && one.sdk === other.sdk;
  return {
    open: found.filter((one) => !meant.some((entry) => same(one, entry))).map((one) => one.message),
    stale: meant
      .filter((entry) => !found.some((one) => same(one, entry)))
      .map((entry) => `${entry.what}: ${entry.root ?? 'no line'} / ${entry.sdk ?? 'no line'} (${entry.reason})`),
  };
}

describe('the Python SDK README quick start agrees with the root README quick start', () => {
  it('finds every step in the root README', () => {
    const root = read(README);
    const silent = STEPS.filter((step) => shown(root, README, step).length === 0).map((step) => step.what);
    expect(silent, `steps with no line in the "${HEADING}" of ${README}`).toEqual([]);
  });

  it('shows the commands, names and values the root README shows', () => {
    const { open } = judged(differences(read(README), read(SDK_README)), MEANT);
    expect(open, `the "${HEADING}" sections differ:\n${open.join('\n')}`).toEqual([]);
  });

  it('lists no meant difference the pages no longer have, and gives a reason for each one listed', () => {
    const { stale } = judged(differences(read(README), read(SDK_README)), MEANT);
    expect(stale, `listed in MEANT and no longer a difference; remove:\n${stale.join('\n')}`).toEqual([]);
    expect(MEANT.filter((entry) => entry.reason.trim() === '')).toEqual([]);
  });
});

// The root page of these cases is the small README of the test the helpers come from.
const SMALL_SDK_README = page(
  '# Python SDK',
  '',
  '## Quick start',
  `${FENCE_MARK}bash`,
  'pip install "aim-sdk[rich]"',
  'aim-sdk login',
  'aim-sdk login --url http://localhost:8080  # or your own server',
  FENCE_MARK,
  `${FENCE_MARK}python`,
  'from aim_sdk import secure',
  '',
  'agent = secure("my-first-agent", capabilities=["db:read"])',
  '',
  '@agent.perform_action(capability="db:read")',
  'def get_customer(customer_id):',
  '    return customers[customer_id]',
  '',
  '@agent.perform_action(capability="db:write")',
  'def delete_customer(customer_id):',
  '    del customers[customer_id]',
  FENCE_MARK,
  'An existing program needs no edit:',
  `${FENCE_MARK}bash`,
  'aim-sdk run -- python agent.py',
  FENCE_MARK,
  '',
  '## Manual mode',
  `${FENCE_MARK}python`,
  'agent = secure("my-agent", api_key="aim_live_...")',
  FENCE_MARK,
);

const messages = (sdkPage: string) => differences(SMALL_README, sdkPage).map((one) => one.message);

describe('the comparison of the two quick starts, on two small pages', () => {
  it('finds no difference between two sections that agree, and reads no other section', () => {
    expect(messages(SMALL_SDK_README)).toEqual([]);
  });

  it.each([
    ['install command', 'pip install "aim-sdk[rich]"', 'pip install aim-sdk', 5, 5],
    ['login command', 'aim-sdk login --url http://localhost:8080', 'aim-sdk login --url http://localhost:9090', 7, 7],
    ['login command', 'aim-sdk login --url http://localhost:8080', 'aim-sdk login --server http://localhost:8080', 7, 7],
    ['import line', 'from aim_sdk import secure', 'from aim_sdk.client import secure', 12, 10],
    ['secure() call', 'agent = secure("my-first-agent", capabilities=["db:read"])',
      'agent = secure("my-agent", capabilities=["db:read"])', 13, 12],
    ['secure() call', 'agent = secure("my-first-agent", capabilities=["db:read"])',
      'agent = secure("my-first-agent", capabilities=["db:list"])', 13, 12],
    ['perform_action decorator', '@agent.perform_action(capability="db:read")',
      '@agent.perform_action(capability="db:list")', 15, 14],
    ['perform_action decorator', '@agent.perform_action(capability="db:write")',
      '@agent.perform_action(action="db:write")', 19, 18],
  ])('names both lines of a changed %s: %s', (what, root, sdk, rootAt, sdkAt) => {
    expect(messages(changed(SMALL_SDK_README, root, sdk))).toEqual([
      `${what}: ${README}:${rootAt} shows \`${root}\`; ${SDK_README}:${sdkAt} shows \`${sdk}\``,
    ]);
  });

  it('reports a step the SDK README leaves out', () => {
    expect(messages(changed(SMALL_SDK_README, 'aim-sdk login\n', ''))).toEqual([
      `login command: ${README}:6 shows \`aim-sdk login\`; the "${HEADING}" of ${SDK_README} shows no line for it`,
    ]);
  });

  it('reports a line of a step that only the SDK README shows', () => {
    expect(messages(changed(SMALL_SDK_README, 'aim-sdk login\n', 'aim-sdk login\naim-sdk login --no-browser\n'))).toEqual([
      `login command: the "${HEADING}" of ${README} shows no line for it; ${SDK_README}:7 shows \`aim-sdk login --no-browser\``,
    ]);
  });

  it('reads a command or a call broken over lines as one line', () => {
    const call = 'agent = secure("my-first-agent", capabilities=["db:read"])';
    const broken = (name: string) =>
      changed(
        changed(SMALL_SDK_README, call, page('agent = secure(', `    "${name}",  # its name`, '    capabilities=["db:read"],', ')')),
        'aim-sdk login --url',
        'aim-sdk login \\\n  --url',
      );
    expect(messages(broken('my-first-agent'))).toEqual([]);
    expect(messages(broken('my-agent'))).toEqual([
      `secure() call: ${README}:13 shows \`${call}\`; ` +
        `${SDK_README}:13 shows \`agent = secure("my-agent", capabilities=["db:read"])\``,
    ]);
  });

  it('passes a listed difference the pages have, and fails one they no longer have', () => {
    const found = differences(SMALL_README, changed(SMALL_SDK_README, 'aim-sdk login\n', ''));
    const meant: Meant[] = [{ what: 'login command', root: 'aim-sdk login', sdk: null, reason: 'a small case' }];
    expect(judged(found, meant)).toEqual({ open: [], stale: [] });
    expect(judged(differences(SMALL_README, SMALL_SDK_README), meant)).toEqual({
      open: [],
      stale: ['login command: aim-sdk login / no line (a small case)'],
    });
  });
});
