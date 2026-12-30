import { describe, it, expect } from 'vitest';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Each output line the root README's Quick start shows is a whole line of the
 * full output it links, docs/captures/quick-start.txt.
 *
 * Read, at test time and without changing them: README.md, the section under
 * "Quick start" up to the next heading of its level, and the capture.
 *
 * An output block is the first fenced block with no language tag (or the tag
 * `text`) after a paragraph that says "trimmed" and links the capture, with
 * only blank lines and other fenced blocks between. Every line of it, other
 * than a blank line and a line that only marks an omission ("..."), must equal
 * a line of the capture, leading and trailing spaces removed from both.
 *
 * docs-captured-output.test.ts pairs every page with every capture and accepts
 * a shown line that is part of a captured one. This file holds the README's
 * lines whole, so a line cut short fails too, and names the README line.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const README = 'README.md';
const CAPTURE = 'docs/captures/quick-start.txt';
const HEADING = '## Quick start';

interface ShownLine {
  /** Line number in the README, from 1. */
  at: number;
  /** The line, leading and trailing spaces removed. */
  text: string;
}

interface Found {
  /** Line numbers of the paragraphs that introduce trimmed output from the capture. */
  introductions: number[];
  /** The lines to compare of each output block, one entry a block. */
  blocks: ShownLine[][];
}

function trimmedOutput(readme: string): Found {
  const lines = readme.split(/\r?\n/);
  const found: Found = { introductions: [], blocks: [] };
  const start = lines.findIndex((line) => line.trim() === HEADING);
  if (start === -1) return found;

  let paragraph: string[] = [];
  let introduced = false; // the latest paragraph introduces a block not yet met
  const endParagraph = (next: number) => {
    if (paragraph.length === 0) return;
    const text = paragraph.join(' ');
    introduced = /\btrimmed\b/.test(text) && text.includes(`](${CAPTURE})`);
    if (introduced) found.introductions.push(next - paragraph.length + 1);
    paragraph = [];
  };

  let i = start + 1;
  for (; i < lines.length; i++) {
    const open = /^\s*(`{3,}|~{3,})\s*(\S*)/.exec(lines[i]);
    if (open) {
      endParagraph(i);
      const shown: ShownLine[] = [];
      for (i++; i < lines.length && !lines[i].trim().startsWith(open[1]); i++) {
        const text = lines[i].trim();
        if (text !== '' && text !== '...') shown.push({ at: i + 1, text });
      }
      if (introduced && (open[2] === '' || open[2] === 'text')) {
        found.blocks.push(shown);
        introduced = false;
      }
    } else if (/^##?\s/.test(lines[i])) {
      break;
    } else if (lines[i].trim() === '') {
      endParagraph(i);
    } else {
      paragraph.push(lines[i]);
    }
  }
  endParagraph(i);
  return found;
}

/** The shown lines the capture lacks, each named by its place in the README. */
function lacking(readme: string, capture: string): string[] {
  const captured = new Set(capture.split(/\r?\n/).map((line) => line.trim()));
  return trimmedOutput(readme)
    .blocks.flat()
    .filter((line) => !captured.has(line.text))
    .map((line) => `${README}:${line.at}: ${line.text}`);
}

const read = (path: string) => readFileSync(join(REPO_ROOT, path), 'utf-8');

describe("the README quick start's trimmed output", () => {
  it('links a full output that exists', () => {
    expect(existsSync(join(REPO_ROOT, CAPTURE)), `${README} links ${CAPTURE}, which does not exist`).toBe(true);
  });

  it('is found: at least two blocks, one for each introduction, none without a line to compare', () => {
    const { introductions, blocks } = trimmedOutput(read(README));
    expect(blocks.length, `output blocks introduced as trimmed with a link to ${CAPTURE}`).toBeGreaterThanOrEqual(2);
    expect(blocks.length, `introductions at ${README} lines ${introductions.join(', ')}`).toBe(introductions.length);
    expect(blocks.filter((block) => block.length === 0)).toEqual([]);
  });

  it('shows only lines the full output holds', () => {
    const missing = lacking(read(README), read(CAPTURE));
    expect(missing, `README lines that ${CAPTURE} lacks:\n${missing.join('\n')}`).toEqual([]);
  });

  it('is reported by its README line when any one shown line is altered or cut short', () => {
    const readme = read(README);
    const capture = read(CAPTURE);
    for (const { at, text } of trimmedOutput(readme).blocks.flat()) {
      for (const altered of [`${text} altered`, text.slice(0, -1).trim()]) {
        const lines = readme.split(/\r?\n/);
        lines[at - 1] = altered;
        expect(lacking(lines.join('\n'), capture)).toContain(`${README}:${at}: ${altered}`);
      }
    }
  });
});
