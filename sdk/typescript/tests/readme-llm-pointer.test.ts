import { describe, it, expect } from 'vitest';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * The root README points an AI coding assistant at llm-instructions.md near
 * its top.
 *
 * The link was the last entry of the README's job list, on line 92, below the
 * whole quick start, where a reader who stops after the first screen does not
 * meet it. It belongs in the first 40 lines, and once: a second link further
 * down spends words the README's word budget does not have.
 *
 * The test reads files only.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const INSTRUCTIONS = 'llm-instructions.md';
const FIRST_LINES = 40;

/** The relative link targets of a Markdown text that name `file`, anchor dropped, with the line (1-based) of each. */
function relativeLinksTo(file: string, markdown: string): { line: number; target: string }[] {
  return markdown.split(/\r?\n/).flatMap((text, index) =>
    [...text.matchAll(/\]\(\s*<?([^)\s>]+)/g)]
      .map((match) => match[1].split('#')[0])
      .filter((target) => !/^([a-z][a-z0-9+.-]*:|\/)/i.test(target))
      .filter((target) => posix.normalize(target) === file)
      .map((target) => ({ line: index + 1, target })),
  );
}

describe('root README pointer to llm-instructions.md', () => {
  it('the root README links llm-instructions.md within its first 40 lines', () => {
    const readme = readFileSync(join(REPO_ROOT, 'README.md'), 'utf-8');
    const links = relativeLinksTo(INSTRUCTIONS, readme);
    const lines = links.map((link) => link.line).join(', ') || 'none';

    expect(
      links.filter((link) => link.line <= FIRST_LINES).length,
      `README.md must link ${INSTRUCTIONS} in lines 1-${FIRST_LINES}; it is linked on line(s): ${lines}`,
    ).toBeGreaterThan(0);
    for (const link of links) {
      expect(
        existsSync(join(REPO_ROOT, link.target)),
        `README.md:${link.line} links ${link.target}, which does not exist`,
      ).toBe(true);
    }
    expect(links.length, `README.md must link ${INSTRUCTIONS} once; it is linked on line(s): ${lines}`).toBe(1);
  });
});
