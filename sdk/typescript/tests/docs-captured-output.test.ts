import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { dirname, join, relative, resolve } from 'path';

/**
 * The output lines the README and the docs show from a capture are in the
 * capture file they link.
 *
 * Wherever a paragraph links a file under docs/captures/, the output block it
 * introduces is the first fenced block with no language tag (or the tag
 * `text`) after the paragraph, with only blank lines and other fenced blocks
 * between. Every non-empty line of that block, except a line that is only an
 * ellipsis, must be a substring (whitespace trimmed) of some line of the
 * capture. A linked capture that does not exist fails with its path.
 *
 * KNOWN_GAPS lists the shown lines that are not in the capture today. The test
 * fails on a gap not listed and on a listed gap that is no longer one, so the
 * list only shrinks.
 */

const ROOT = resolve(__dirname, '..', '..', '..');

interface Gap {
  doc: string;
  capture: string;
  line: string;
}

const KNOWN_GAPS: Gap[] = [];

function markdownFiles(dir: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) out.push(...markdownFiles(p));
    else if (name.endsWith('.md')) out.push(p);
  }
  return out;
}

interface Pair {
  doc: string;
  capture: string;
  lines: string[];
}

function pairsOf(file: string): Pair[] {
  const doc = relative(ROOT, file).split('\\').join('/');
  const src = readFileSync(file, 'utf8').split('\n');
  const pairs: Pair[] = [];
  let pending: string[] = []; // captures linked by the latest paragraph
  let para: string[] = [];
  const endPara = () => {
    const caps = new Set<string>();
    for (const l of para) {
      for (const m of l.matchAll(/\]\(([^)\s#]+)(?:#[^)\s]*)?\)/g)) {
        const target = resolve(dirname(file), m[1]);
        const rel = relative(ROOT, target).split('\\').join('/');
        if (rel.startsWith('docs/captures/')) caps.add(rel);
      }
    }
    if (para.length) pending = [...caps];
    para = [];
  };
  for (let i = 0; i < src.length; i++) {
    const line = src[i];
    const open = line.match(/^\s*(```+|~~~+)\s*(\S*)/);
    if (open) {
      endPara();
      const fence = open[1];
      const tag = open[2];
      const body: string[] = [];
      i++;
      while (i < src.length && !src[i].trim().startsWith(fence)) body.push(src[i++]);
      if (pending.length && (tag === '' || tag === 'text')) {
        for (const capture of pending) pairs.push({ doc, capture, lines: body });
        pending = [];
      }
    } else if (line.trim() === '') {
      endPara();
    } else {
      para.push(line);
    }
  }
  endPara();
  return pairs;
}

function allPairs(): Pair[] {
  const files = [join(ROOT, 'README.md'), ...markdownFiles(join(ROOT, 'docs'))];
  return files.flatMap(pairsOf);
}

const key = (g: Gap) => `${g.doc} | ${g.capture} | ${g.line}`;

describe('captured output shown in the docs', () => {
  const pairs = allPairs();

  it('pairs at least the two README blocks', () => {
    const n = pairs.filter((p) => p.doc === 'README.md' && p.capture === 'docs/captures/quick-start.txt').length;
    expect(n).toBeGreaterThanOrEqual(2);
  });

  it('links only captures that exist', () => {
    const missing = [...new Set(pairs.map((p) => p.capture))].filter((c) => !existsSync(join(ROOT, c)));
    expect(missing).toEqual([]);
  });

  it('shows only lines found in the linked capture, gaps listed', () => {
    const found = new Map<string, Gap>();
    for (const p of pairs) {
      const path = join(ROOT, p.capture);
      if (!existsSync(path)) continue;
      const capLines = readFileSync(path, 'utf8').split('\n').map((l) => l.trim());
      for (const raw of p.lines) {
        const line = raw.trim();
        if (line === '' || /^(\.\.\.|…)$/.test(line)) continue;
        if (capLines.some((c) => c.includes(line))) continue;
        const g = { doc: p.doc, capture: p.capture, line };
        found.set(key(g), g);
      }
    }
    const listed = new Set(KNOWN_GAPS.map(key));
    const unlisted = [...found.keys()].filter((k) => !listed.has(k));
    const stale = [...listed].filter((k) => !found.has(k));
    expect({ unlisted, stale }).toEqual({ unlisted: [], stale: [] });
  });
});
