import { describe, it, expect } from 'vitest';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * A visitor reads the root README's Quick start and moves on to
 * docs/quick-start.md at the step where they become a user. The two pages give
 * the same commands, the same calls of the SDK and the same values, so the
 * guide never tells the visitor something the README did not.
 *
 * Read, at test time and without changing them:
 *   - README.md: the section under "Quick start", from that heading to the
 *     next heading of its level;
 *   - docs/quick-start.md: the whole page.
 *
 * Judged, with the README as the reference:
 *   1. each shell command line in a fenced block of the README section is in a
 *      fenced block of the guide, compared without trailing comments and
 *      surrounding whitespace;
 *   2. each call or decorator of aim_sdk in the README section's Python blocks
 *      is used with the same keyword names in the guide's Python blocks;
 *   3. each value of STATED that the README section states is the value the
 *      guide states.
 *
 * A difference where the SDK's or the backend's own code shows the README is
 * the page that is wrong goes in README_IS_WRONG, with file, line and reason.
 * A difference listed there that the pages no longer have fails the test, so
 * the list can only shrink.
 *
 * tests/docs-python-readme-quick-start.test.ts holds the Python SDK's README to
 * the same section and reads both pages through the exports of this file.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
export const README = 'README.md';
const GUIDE = 'docs/quick-start.md';
export const HEADING = 'Quick start';

/** How a row of STATED is judged. */
type Rule =
  /** the guide states the README's values and no other */
  | 'same'
  /** the guide states each of the README's values; it is the longer page and may state more */
  | 'readme-in-guide';

interface Stated {
  what: string;
  /** Finds the value in the README section: the first group of each match. */
  readme: RegExp;
  /** Finds the value in the guide: the first group of each match. */
  guide: RegExp;
  /** The heading of the guide's section the value is read from; the whole page when absent. */
  guideUnder?: string;
  rule: Rule;
}

/** A name with an underscore in capitals, as an environment variable is written; not a file such as DOCUMENTATION_INDEX.md. */
const ENVIRONMENT_VARIABLE = /\b([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)\b(?!\.md)/g;

/** The values both pages state, each with the pattern that finds it on each page. */
const STATED: readonly Stated[] = [
  {
    what: 'the package name',
    readme: /pip install\s+["']?([a-z][\w-]*)/g,
    guide: /pip install\s+["']?([a-z][\w-]*)/g,
    rule: 'same',
  },
  {
    what: "the package's extra",
    readme: /pip install[^\n`]*?\[([a-z,]+)\]/g,
    guide: /pip install[^\n`]*?\[([a-z,]+)\]/g,
    rule: 'same',
  },
  {
    what: 'the self-hosted URL and port',
    readme: /--url\s+(https?:\/\/[\w.-]+:\d+)/g,
    guide: /--url\s+(https?:\/\/[\w.-]+:\d+)/g,
    rule: 'same',
  },
  {
    what: 'the folder credentials are kept in',
    readme: /`(~\/\.\w+\/)`/g,
    guide: /`(~\/\.\w+\/)`/g,
    rule: 'same',
  },
  {
    what: 'the store credentials are kept in',
    readme: /\b(system key store)\b/g,
    guide: /\b(system key store)\b/g,
    rule: 'same',
  },
  {
    what: 'the line that says where credentials are kept',
    readme: /`(Key store:)`/g,
    guide: /`(Key store:)`/g,
    rule: 'same',
  },
  {
    what: 'the names of environment variables',
    readme: ENVIRONMENT_VARIABLE,
    guide: ENVIRONMENT_VARIABLE,
    rule: 'readme-in-guide',
  },
  {
    what: 'the status word a new agent starts with',
    readme: /\bstarts `(\w+)`/g,
    guide: /\bstarts `(\w+)`/g,
    rule: 'same',
  },
  {
    // The README's walk-through grants one capability and calls a second. The guide's own
    // example is another agent; it names the README's two calls where it explains them.
    what: 'the capability names of the walk-through',
    readme: /["'`]([a-z_]+:[a-z_]+)["'`]/g,
    guide: /`([a-z_]+:[a-z_]+)`/g,
    guideUnder: 'See it work',
    rule: 'same',
  },
];

interface Listed {
  /** The line differences() reports, as it reports it. */
  difference: string;
  /** Where the code shows the README is wrong. */
  file: string;
  line: number;
  reason: string;
}

/** Differences left on the pages because the code shows the README is the page that is wrong. */
const README_IS_WRONG: readonly Listed[] = [];

export const read = (file: string) => readFileSync(join(REPO_ROOT, file), 'utf8');

// --- reading a page ----------------------------------------------------------

const FENCE = /^\s*```\s*([\w+-]*)\s*$/;
const HEADING_LINE = /^(#{1,6})\s+(.*\S)\s*$/;
export const SHELL = new Set(['bash', 'sh', 'shell', 'zsh', 'console']);
export const PYTHON = new Set(['python', 'py', 'python3']);

export interface Fence {
  lang: string;
  lines: string[];
  /** Where the first of its lines stands in the text, counted from 0. */
  first: number;
}

/** The fenced blocks of a page, in its order. */
export function fences(text: string): Fence[] {
  const found: Fence[] = [];
  let open: Fence | undefined;
  for (const [number, line] of text.split('\n').entries()) {
    const mark = FENCE.exec(line);
    if (mark && open === undefined) {
      open = { lang: mark[1].toLowerCase(), lines: [], first: number + 1 };
    } else if (mark && open !== undefined) {
      found.push(open);
      open = undefined;
    } else {
      open?.lines.push(line);
    }
  }
  if (open !== undefined) throw new Error('the page ends inside a fenced block');
  return found;
}

/** The text under a heading, up to the next heading of its level or above; a line of a fenced block is never a heading. */
export function sectionUnder(page: string, heading: string, name: string): string {
  const lines = page.split('\n');
  let inFence = false;
  let start = -1;
  let level = 0;
  let end = lines.length;
  for (const [number, line] of lines.entries()) {
    if (FENCE.test(line)) {
      inFence = !inFence;
      continue;
    }
    const found = inFence ? null : HEADING_LINE.exec(line);
    if (!found) continue;
    if (found[2] === heading) {
      if (start !== -1) throw new Error(`${name} has more than one heading "${heading}"`);
      start = number;
      level = found[1].length;
      end = lines.length;
    } else if (start !== -1 && end === lines.length && found[1].length <= level) {
      end = number;
    }
  }
  if (start === -1) throw new Error(`${name} has no heading "${heading}"`);
  return lines.slice(start + 1, end).join('\n');
}

/** A line of a fenced block as a command: no trailing comment, no prompt, no surrounding whitespace. */
export const asCommand = (line: string) => line.replace(/(^|\s)#.*$/, '').replace(/^\s*\$\s+/, '').trim();

/** The command lines of a page's fenced blocks: of its shell blocks, or of every block. */
function commandLines(text: string, everyFence: boolean): string[] {
  return fences(text)
    .filter((fence) => everyFence || SHELL.has(fence.lang))
    .flatMap((fence) => fence.lines.map(asCommand))
    .filter((line) => line !== '');
}

/** Python source with each string emptied and each comment removed, so that only code is read. */
export function codeOnly(python: string): string {
  let out = '';
  let at = 0;
  while (at < python.length) {
    const char = python[at];
    if (char === '#') {
      const end = python.indexOf('\n', at);
      at = end === -1 ? python.length : end;
    } else if (char === '"' || char === "'") {
      const quote = python.startsWith(char.repeat(3), at) ? char.repeat(3) : char;
      let close = at + quote.length;
      while (close < python.length && !python.startsWith(quote, close)) close += python[close] === '\\' ? 2 : 1;
      out += '""';
      at = close + quote.length;
    } else {
      out += char;
      at += 1;
    }
  }
  return out;
}

/** The keyword names of the call whose "(" is at `open`, sorted. */
function keywordNames(code: string, open: number): string[] {
  let depth = 0;
  let top = '';
  for (let at = open; at < code.length; at += 1) {
    const char = code[at];
    if ('([{'.includes(char)) {
      depth += 1;
      if (depth === 1) continue;
    } else if (')]}'.includes(char)) {
      depth -= 1;
      if (depth === 0) {
        return top
          .split(',')
          .flatMap((argument) => /^\s*([A-Za-z_]\w*)\s*=(?!=)/.exec(argument)?.[1] ?? [])
          .sort();
      }
    }
    if (depth === 1) top += char;
  }
  throw new Error(`a call is never closed: ${code.slice(open, open + 60)}`);
}

/**
 * The calls and decorators of aim_sdk in a page's Python blocks, each as its name and keyword
 * names: `secure(capabilities=)` for a name imported from aim_sdk, and
 * `secure().perform_action(capability=)` for a method of what such a call returned. The blocks
 * of a page are one session: a name imported or bound in one block holds in the next.
 */
function sdkUses(text: string): string[] {
  const code = codeOnly(
    fences(text)
      .filter((fence) => PYTHON.has(fence.lang))
      .map((fence) => fence.lines.join('\n'))
      .join('\n'),
  );
  // name in the page -> what it is called in a use
  const names = new Map<string, string>();
  for (const [, list] of code.matchAll(/^\s*from\s+aim_sdk(?:\.\w+)*\s+import\s+\(?([^\n)]+)\)?\s*$/gm)) {
    for (const item of list.split(',')) {
      const [name, , alias] = item.trim().split(/\s+/);
      if (name) names.set(alias ?? name, name);
    }
  }
  if (/^\s*import\s+aim_sdk\s*$/m.test(code)) {
    for (const [, name] of code.matchAll(/(?<![\w.])aim_sdk\.(\w+)\s*\(/g)) names.set(`aim_sdk.${name}`, name);
  }
  const escaped = (name: string) => name.replace(/[.$]/g, '\\$&');
  // what a call of the SDK returned, by the name the page gave it
  const bound = new Map<string, string>();
  for (const [name, called] of names) {
    for (const [, variable] of code.matchAll(new RegExp(`^\\s*(\\w+)\\s*=\\s*${escaped(name)}\\s*\\(`, 'gm'))) {
      bound.set(variable, `${called}()`);
    }
  }
  const uses = new Set<string>();
  const collect = (pattern: RegExp, called: (match: RegExpMatchArray) => string) => {
    for (const match of code.matchAll(pattern)) {
      const keywords = keywordNames(code, (match.index ?? 0) + match[0].length - 1);
      uses.add(`${called(match)}(${keywords.map((keyword) => `${keyword}=`).join(', ')})`);
    }
  };
  for (const [name, called] of names) {
    collect(new RegExp(`(?<![\\w.])${escaped(name)}\\s*\\(`, 'g'), () => called);
  }
  for (const [variable, origin] of bound) {
    collect(new RegExp(`(?<![\\w.])${variable}\\.(\\w+)\\s*\\(`, 'g'), (match) => `${origin}.${match[1]}`);
  }
  return [...uses].sort();
}

/** The values a pattern finds in a text, each once, sorted. */
function values(text: string, pattern: RegExp): string[] {
  return [...new Set([...text.matchAll(pattern)].map((match) => match[1]))].sort();
}

// --- the comparison ----------------------------------------------------------

/**
 * What the guide says that the README's Quick start does not, one line for each difference;
 * empty when they agree. `readme` is the whole README: its section is read here.
 */
function differences(readme: string, guide: string): string[] {
  const section = sectionUnder(readme, HEADING, README);
  const found: string[] = [];

  const guideCommands = new Set(commandLines(guide, true));
  for (const command of new Set(commandLines(section, false))) {
    if (!guideCommands.has(command)) {
      found.push(`command: ${README} runs \`${command}\`; no fenced block of ${GUIDE} has that line`);
    }
  }

  const guideUses = sdkUses(guide);
  for (const use of sdkUses(section)) {
    if (guideUses.includes(use)) continue;
    const name = use.slice(0, use.lastIndexOf('('));
    const there = guideUses.filter((other) => other.slice(0, other.lastIndexOf('(')) === name);
    found.push(
      `call: ${README} uses ${use}; ${GUIDE} ` +
        (there.length ? `uses ${there.join(' and ')}` : `has no call of ${name}`),
    );
  }

  for (const row of STATED) {
    const inReadme = values(section, row.readme);
    if (inReadme.length === 0) continue;
    const inGuide = values(row.guideUnder ? sectionUnder(guide, row.guideUnder, GUIDE) : guide, row.guide);
    const agrees =
      row.rule === 'same'
        ? inReadme.join('\n') === inGuide.join('\n')
        : inReadme.every((value) => inGuide.includes(value));
    if (!agrees) {
      const where = row.guideUnder ? `${GUIDE} under "${row.guideUnder}"` : GUIDE;
      found.push(
        `value: ${row.what}: ${README} states ${inReadme.join(', ')}; ` +
          `${where} states ${inGuide.length ? inGuide.join(', ') : 'none'}`,
      );
    }
  }
  return found;
}

/** The differences nobody listed, and the listed ones the pages no longer have. */
function judged(found: readonly string[], listed: readonly Listed[]): { open: string[]; stale: string[] } {
  const known = new Set(listed.map((entry) => entry.difference));
  return {
    open: found.filter((difference) => !known.has(difference)),
    stale: listed
      .filter((entry) => !found.includes(entry.difference))
      .map((entry) => `${entry.difference} (listed for ${entry.file}:${entry.line}: ${entry.reason})`),
  };
}

// --- two small pages ----------------------------------------------------------

export const page = (...lines: string[]) => lines.join('\n');
export const FENCE_MARK = '```';

export const SMALL_README = page(
  '# Tool',
  '',
  '## Quick start',
  `${FENCE_MARK}bash`,
  'pip install "aim-sdk[rich]"',
  'aim-sdk login                 # the hosted service',
  'aim-sdk login --url http://localhost:8080',
  FENCE_MARK,
  'Credentials are kept in the system key store, or in `~/.aim/`; `AIM_KEY_STORE` chooses.',
  '',
  `${FENCE_MARK}python`,
  'from aim_sdk import secure',
  'agent = secure("my-first-agent", capabilities=["db:read"])  # the grant',
  '',
  '@agent.perform_action(capability="db:read")',
  'def get_customer(customer_id):',
  '    return customers[customer_id]',
  '',
  '@agent.perform_action(capability="db:write")',
  'def delete_customer(customer_id):',
  '    del customers[customer_id]',
  FENCE_MARK,
  '',
  'The agent starts `pending`.',
  '',
  '## Deployment',
  `${FENCE_MARK}bash`,
  'docker compose up -d',
  FENCE_MARK,
  'Set `DATABASE_URL` and call `agent.rotate_key(force=True)`.',
);

const SMALL_GUIDE = page(
  '# Guide',
  '',
  '## Install',
  `${FENCE_MARK}bash`,
  '# The package, with its extra',
  '  pip install "aim-sdk[rich]"',
  'aim-sdk login',
  FENCE_MARK,
  'Later sign-ins:',
  `${FENCE_MARK}bash`,
  'aim-sdk login --url http://localhost:8080  # a server of your own',
  FENCE_MARK,
  'Credentials are kept in the system key store, or in `~/.aim/`; `AIM_KEY_STORE` and `AIM_DIR` are read.',
  '',
  '## Register',
  `${FENCE_MARK}python`,
  'from aim_sdk import secure',
  'guard = secure("weather-agent", capabilities=["weather:read"])',
  FENCE_MARK,
  'The agent starts `pending`.',
  `${FENCE_MARK}python`,
  '@guard.perform_action(capability="weather:read")',
  'def get_weather(city):',
  '    return lookup(city, units="metric")',
  '',
  '@guard.perform_action(capability="weather:read", risk_level="low")',
  'def get_forecast(city):',
  '    return lookup(city)',
  FENCE_MARK,
  '',
  '## See it work',
  'The README makes two calls, one allowed `db:read` and one refused `db:write`.',
);

export const changed = (text: string, from: string, to: string) => {
  if (!text.includes(from)) throw new Error(`the small page has no "${from}"`);
  return text.replace(from, to);
};

describe('the quick start guide agrees with the README quick start', () => {
  it('reads commands, calls and values from the README section', () => {
    const section = sectionUnder(read(README), HEADING, README);
    expect(commandLines(section, false), 'no shell command in the README section').not.toEqual([]);
    expect(sdkUses(section), 'no call of aim_sdk in the README section').not.toEqual([]);
    const silent = STATED.filter((row) => values(section, row.readme).length === 0).map((row) => row.what);
    expect(silent, 'rows of STATED whose pattern finds nothing in the README section').toEqual([]);
  });

  it('gives the commands, the calls and the values the README gives', () => {
    const { open } = judged(differences(read(README), read(GUIDE)), README_IS_WRONG);
    expect(open, `${GUIDE} differs from the "${HEADING}" section of ${README}:\n${open.join('\n')}`).toEqual([]);
  });

  it('lists no difference the pages no longer have, and cites a line for each one listed', () => {
    const { stale } = judged(differences(read(README), read(GUIDE)), README_IS_WRONG);
    expect(stale, `listed in README_IS_WRONG and no longer a difference; remove:\n${stale.join('\n')}`).toEqual([]);
    for (const entry of README_IS_WRONG) {
      const cited = read(entry.file).split('\n')[entry.line - 1];
      expect(cited?.trim(), `${entry.file}:${entry.line} is no line of code`).toBeTruthy();
      expect(entry.reason.trim(), `no reason for ${entry.difference}`).not.toBe('');
    }
  });
});

describe('the comparison, on two small pages', () => {
  it('finds no difference between two pages that agree', () => {
    expect(differences(SMALL_README, SMALL_GUIDE)).toEqual([]);
  });

  it('reads only the Quick start section of the README', () => {
    const section = sectionUnder(SMALL_README, HEADING, README);
    expect(commandLines(section, false)).toEqual([
      'pip install "aim-sdk[rich]"',
      'aim-sdk login',
      'aim-sdk login --url http://localhost:8080',
    ]);
    expect(sdkUses(section)).toEqual(['secure().perform_action(capability=)', 'secure(capabilities=)']);
    expect(values(section, ENVIRONMENT_VARIABLE)).toEqual(['AIM_KEY_STORE']);
  });

  it('reports a command of the README that no fenced block of the guide has', () => {
    const guide = changed(SMALL_GUIDE, '  pip install "aim-sdk[rich]"', '  pip install aim-sdk');
    expect(differences(SMALL_README, guide)).toEqual([
      `command: ${README} runs \`pip install "aim-sdk[rich]"\`; no fenced block of ${GUIDE} has that line`,
      `value: the package's extra: ${README} states rich; ${GUIDE} states none`,
    ]);
  });

  it('reports a command the guide gives in its text and in no fenced block', () => {
    const fenced = page(`${FENCE_MARK}bash`, 'aim-sdk login --url http://localhost:8080  # a server of your own', FENCE_MARK);
    const guide = changed(SMALL_GUIDE, fenced, 'Run `aim-sdk login --url http://localhost:8080`.');
    expect(differences(SMALL_README, guide)).toEqual([
      `command: ${README} runs \`aim-sdk login --url http://localhost:8080\`; no fenced block of ${GUIDE} has that line`,
    ]);
  });

  it('reports a call the guide makes with other keyword names', () => {
    const noGrant = changed(SMALL_GUIDE, 'secure("weather-agent", capabilities=["weather:read"])', 'secure("weather-agent")');
    expect(differences(SMALL_README, noGrant)).toEqual([
      `call: ${README} uses secure(capabilities=); ${GUIDE} uses secure()`,
    ]);
    const otherKeywords = changed(
      SMALL_GUIDE,
      '@guard.perform_action(capability="weather:read")',
      '@guard.perform_action(action="weather:read")',
    );
    expect(differences(SMALL_README, otherKeywords)).toEqual([
      `call: ${README} uses secure().perform_action(capability=); ` +
        `${GUIDE} uses secure().perform_action(action=) and secure().perform_action(capability=, risk_level=)`,
    ]);
  });

  it('reports a call the guide never makes', () => {
    const guide = changed(SMALL_GUIDE, 'from aim_sdk import secure', 'from aim_sdk import AIMClient');
    expect(differences(SMALL_README, guide)).toEqual([
      `call: ${README} uses secure().perform_action(capability=); ${GUIDE} has no call of secure().perform_action`,
      `call: ${README} uses secure(capabilities=); ${GUIDE} has no call of secure`,
    ]);
  });

  it.each([
    ['the self-hosted URL and port', 'aim-sdk login --url http://localhost:8080  #', 'aim-sdk login --url http://localhost:9090  #',
      [
        `command: ${README} runs \`aim-sdk login --url http://localhost:8080\`; no fenced block of ${GUIDE} has that line`,
        `value: the self-hosted URL and port: ${README} states http://localhost:8080; ${GUIDE} states http://localhost:9090`,
      ]],
    ['the folder credentials are kept in', 'or in `~/.aim/`;', 'or in `~/.config/`;',
      [`value: the folder credentials are kept in: ${README} states ~/.aim/; ${GUIDE} states ~/.config/`]],
    ['the store credentials are kept in', 'in the system key store,', 'in the keychain,',
      [`value: the store credentials are kept in: ${README} states system key store; ${GUIDE} states none`]],
    ['the names of environment variables', '`AIM_KEY_STORE` and `AIM_DIR`', '`AIM_KEYSTORE` and `AIM_DIR`',
      [`value: the names of environment variables: ${README} states AIM_KEY_STORE; ${GUIDE} states AIM_DIR, AIM_KEYSTORE`]],
    ['the status word a new agent starts with', 'The agent starts `pending`.', 'The agent starts `active`.',
      [`value: the status word a new agent starts with: ${README} states pending; ${GUIDE} states active`]],
    ['the capability names of the walk-through', 'one refused `db:write`', 'one refused `db:delete`',
      [
        `value: the capability names of the walk-through: ${README} states db:read, db:write; ` +
          `${GUIDE} under "See it work" states db:delete, db:read`,
      ]],
  ])('reports %s when the guide states another', (_what, from, to, expected) => {
    expect(differences(SMALL_README, changed(SMALL_GUIDE, from, to))).toEqual(expected);
  });

  it('reports the package name when the guide states another', () => {
    const guide = SMALL_GUIDE.replace(/aim-sdk/g, 'aim-kit');
    expect(differences(SMALL_README, guide)).toContain(
      `value: the package name: ${README} states aim-sdk; ${GUIDE} states aim-kit`,
    );
  });

  it('holds no value the README section does not state', () => {
    // The small README has no `Key store:` line; a guide that has one states nothing the README could differ from.
    const section = sectionUnder(SMALL_README, HEADING, README);
    const unstated = STATED.filter((row) => values(section, row.readme).length === 0).map((row) => row.what);
    expect(unstated).toEqual(['the line that says where credentials are kept']);
    expect(differences(SMALL_README, `${SMALL_GUIDE}\nThe SDK prints a \`Key store:\` line.`)).toEqual([]);
  });

  it('fails a listed difference that the pages no longer have, and passes one they still have', () => {
    const guide = changed(SMALL_GUIDE, 'The agent starts `pending`.', 'The agent starts `active`.');
    const difference = `value: the status word a new agent starts with: ${README} states pending; ${GUIDE} states active`;
    const listed: Listed[] = [{ difference, file: 'apps/backend/internal/domain/agent.go', line: 55, reason: 'a small case' }];
    expect(judged(differences(SMALL_README, guide), listed)).toEqual({ open: [], stale: [] });
    expect(judged(differences(SMALL_README, SMALL_GUIDE), listed)).toEqual({
      open: [],
      stale: [`${difference} (listed for apps/backend/internal/domain/agent.go:55: a small case)`],
    });
    expect(judged(differences(SMALL_README, guide), [])).toEqual({ open: [difference], stale: [] });
  });
});
