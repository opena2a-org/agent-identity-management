import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every relative link and heading anchor in the Markdown beyond the README and
 * the docs resolves.
 *
 * tests/docs-links.test.ts reads README.md at the root, every Markdown file
 * under docs/, and sdk/<name>/README.md. The Markdown a visitor opens next lies
 * outside that: examples/README.md and each example's README, the
 * infrastructure guides, tests/README.md, the root files (STATUS.md,
 * HARDENING.md, ROADMAP.md, CONTRIBUTING.md, SECURITY.md ...) and the rest.
 * This test reads every tracked Markdown file that one does not, leaving out
 * node_modules, build output and each CHANGELOG.md.
 *
 * It applies the same rules: for every Markdown link and image, inline
 * (`[text](target)`, `![alt](target)`) or a reference definition
 * (`[label]: target`), whose target is relative (no URI scheme such as http:,
 * https: or mailto:, and not starting with //), outside fenced code blocks,
 * inline code spans and HTML comments:
 *
 *   - the target file or folder exists in the repository: git tracks it, or it
 *     is an untracked file git does not ignore, its letter case compared as
 *     GitHub compares it. A target starting with / is read from the
 *     repository's root; any other from the folder of the file it stands in;
 *   - where the link carries an anchor and the target is a Markdown file (or a
 *     folder with a README.md), that file has a heading whose anchor, as GitHub
 *     derives it, is the anchor, or an HTML element with that `id` or `name`.
 *     A link of the form `#anchor` is checked against its own file.
 *
 * The resolver is a copy of the one in tests/docs-links.test.ts, which exports
 * nothing (and importing a test file would run its tests a second time).
 *
 * KNOWN_BROKEN names the links that were broken when this test was added and
 * could not be mended then. The test tolerates exactly those, by file and link,
 * and fails when one of them resolves again, so the list can only shrink.
 */

/**
 * The list of links to mend, as `<file>: <link>`, each with the reason it was
 * not mended when this test was added. Remove an entry when its link is mended.
 */
const KNOWN_BROKEN: Readonly<Record<string, string>> = {
  'examples/README.md: ../docs/agent-registration.md':
    'no such page was ever committed, and no one page under docs/ covers agent registration alone',
  'examples/README.md: ../docs/verification-workflow.md':
    'no such page was ever committed, and no page under docs/ describes the verification workflow as a whole',
  'sdk/python/docs/CREWAI_INTEGRATION.md: ../../README.md':
    'sdk/python is held by an open task; the link points at sdk/README.md, likely meant ../README.md',
  'sdk/python/docs/ENV_CONFIG.md: ./AUTHENTICATION.md':
    'sdk/python is held by an open task; no AUTHENTICATION.md exists under sdk/python/docs',
  'sdk/python/docs/ENV_CONFIG.md: ./DEPLOYMENT.md':
    'sdk/python is held by an open task; no DEPLOYMENT.md exists under sdk/python/docs',
  'sdk/python/docs/ENV_CONFIG.md: ./API_REFERENCE.md':
    'sdk/python is held by an open task; no API_REFERENCE.md exists under sdk/python/docs',
  'sdk/python/docs/LANGCHAIN_INTEGRATION.md: ../../README.md':
    'sdk/python is held by an open task; the link points at sdk/README.md, likely meant ../README.md',
  'sdk/python/docs/LANGCHAIN_INTEGRATION.md: ../../LANGCHAIN_INTEGRATION_DESIGN.md':
    'sdk/python is held by an open task; no LANGCHAIN_INTEGRATION_DESIGN.md exists anywhere',
  'sdk/python/docs/MCP_INTEGRATION.md: ../../README.md':
    'sdk/python is held by an open task; the link points at sdk/README.md, likely meant ../README.md',
  'sdk/python/examples/README.md: ./example_stripe_moment.py':
    'sdk/python is held by an open task; no example_stripe_moment.py exists under sdk/python/examples',
};

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** The files of a repository the checker reads: which paths exist, and the text of a file. */
interface Repo {
  /** True when `path` (relative to the root, `/`-separated) is a file or a folder of the repository. */
  exists(path: string): boolean;
  /** True when `path` is a folder of the repository. */
  isDir(path: string): boolean;
  /** The text of the file at `path`, or undefined when there is none. */
  read(path: string): string | undefined;
}

interface BrokenLink {
  file: string;
  line: number;
  link: string;
  missing: string;
}

interface FoundLink {
  line: number;
  target: string;
}

/** The lines of `text` with fenced code blocks, HTML comments and inline code spans blanked, line count kept. */
function proseLines(text: string): string[] {
  const lines = text.split(/\r?\n/);
  const out: string[] = [];
  let fence: { char: string; length: number } | null = null;
  let inComment = false;
  for (const raw of lines) {
    if (fence) {
      const close = raw.match(/^ {0,3}(`{3,}|~{3,})\s*$/);
      if (close && close[1][0] === fence.char && close[1].length >= fence.length) fence = null;
      out.push('');
      continue;
    }
    if (!inComment) {
      const open = raw.match(/^ {0,3}(`{3,}|~{3,})/);
      if (open) {
        fence = { char: open[1][0], length: open[1].length };
        out.push('');
        continue;
      }
    }
    let line = raw;
    let kept = '';
    while (line.length > 0) {
      if (inComment) {
        const end = line.indexOf('-->');
        if (end < 0) {
          line = '';
        } else {
          line = line.slice(end + 3);
          inComment = false;
        }
      } else {
        const start = line.indexOf('<!--');
        if (start < 0) {
          kept += line;
          line = '';
        } else {
          kept += line.slice(0, start);
          line = line.slice(start + 4);
          inComment = true;
        }
      }
    }
    out.push(stripCodeSpans(kept));
  }
  return out;
}

/** `line` with each inline code span (`` `x` ``, ``` ``x`` ```) removed. */
function stripCodeSpans(line: string): string {
  return line.replace(/(`+)(?:(?!\1)[\s\S])*?\1/g, '');
}

/** The target written after a `](` at `start` of `line`, or null when the text there is not a link target. */
function readInlineTarget(line: string, start: number): string | null {
  let i = start;
  while (line[i] === ' ' || line[i] === '\t') i++;
  if (line[i] === '<') {
    const end = line.indexOf('>', i + 1);
    return end < 0 ? null : line.slice(i + 1, end);
  }
  let depth = 0;
  let target = '';
  for (; i < line.length; i++) {
    const c = line[i];
    if (c === '\\' && i + 1 < line.length) {
      target += line[i + 1];
      i++;
      continue;
    }
    if (c === ' ' || c === '\t') break;
    if (c === '(') depth++;
    if (c === ')') {
      if (depth === 0) break;
      depth--;
    }
    target += c;
  }
  return target;
}

/** Every Markdown link and image target in `text`, with its line, outside code and comments. */
function findLinks(text: string): FoundLink[] {
  const found: FoundLink[] = [];
  proseLines(text).forEach((line, index) => {
    const definition = line.match(/^ {0,3}\[[^\]]+\]:\s*(<[^>]*>|\S+)/);
    if (definition) {
      const target = definition[1].replace(/^<|>$/g, '');
      found.push({ line: index + 1, target });
      return;
    }
    let from = 0;
    for (;;) {
      const at = line.indexOf('](', from);
      if (at < 0) break;
      const target = readInlineTarget(line, at + 2);
      if (target !== null && target.length > 0) found.push({ line: index + 1, target });
      from = at + 2;
    }
  });
  return found;
}

/** The text of a heading as GitHub renders it: links and images to their text, code, emphasis and HTML tags removed. */
function renderedHeadingText(raw: string): string {
  return raw
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\[[^\]]*\]/g, '$1')
    .replace(/<[^>]+>/g, '')
    .replace(/`+/g, '')
    .replace(/(^|[^\p{L}\p{N}])(__|_)(?=\S)([\s\S]*?\S)\2(?![\p{L}\p{N}])/gu, '$1$3')
    .replace(/\\(.)/g, '$1');
}

/** The anchor GitHub gives a heading whose rendered text is `text`, before a repeat suffix. */
function slugOf(text: string): string {
  return text
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N}\p{Pc} -]/gu, '')
    .replace(/ /g, '-');
}

/** Every anchor `text` offers: one per heading, as GitHub numbers repeats, and each HTML `id` or `name`. */
function anchorsOf(text: string): Set<string> {
  const anchors = new Set<string>();
  const seen = new Map<string, number>();
  const add = (headingText: string) => {
    // As github-slugger numbers a repeat: the first `base`, then `base-1`, `base-2` ...
    const base = slugOf(renderedHeadingText(headingText));
    let slug = base;
    while (seen.has(slug)) {
      const count = (seen.get(base) ?? 0) + 1;
      seen.set(base, count);
      slug = `${base}-${count}`;
    }
    seen.set(slug, 0);
    anchors.add(slug);
  };
  const lines = proseLines(text);
  const rawLines = text.split(/\r?\n/);
  let previousIsParagraph = false;
  lines.forEach((line, index) => {
    const atx = line.match(/^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/);
    // Inline code is part of a heading's text, so the heading is read from the raw line.
    const rawAtx = rawLines[index].match(/^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/);
    if (atx && rawAtx) {
      add(rawAtx[2] ?? '');
      previousIsParagraph = false;
      return;
    }
    if (previousIsParagraph && /^ {0,3}(=+|-+)[ \t]*$/.test(line)) {
      add(rawLines[index - 1].trim());
      previousIsParagraph = false;
      return;
    }
    for (const m of line.matchAll(/<[a-zA-Z][^>]*?\s(?:id|name)\s*=\s*["']([^"']+)["']/g)) anchors.add(m[1]);
    previousIsParagraph =
      line.trim().length > 0 &&
      rawLines[index].trim().length > 0 &&
      !/^ {0,3}([-*+]\s|\d+[.)]\s|>|\||<)/.test(line) &&
      !/^ {0,3}([-*_])(\s*\1){2,}\s*$/.test(line);
  });
  return anchors;
}

const SCHEME = /^[a-zA-Z][a-zA-Z0-9+.-]*:/;

function decode(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

/** Every relative link in `file` that does not resolve in `repo`. */
function checkFile(repo: Repo, file: string): BrokenLink[] {
  const text = repo.read(file);
  if (text === undefined) return [{ file, line: 0, link: file, missing: 'the file itself' }];
  const broken: BrokenLink[] = [];
  const anchorCache = new Map<string, Set<string>>();
  const anchorsFor = (path: string): Set<string> => {
    let anchors = anchorCache.get(path);
    if (!anchors) {
      anchors = anchorsOf(repo.read(path) ?? '');
      anchorCache.set(path, anchors);
    }
    return anchors;
  };
  for (const { line, target } of findLinks(text)) {
    if (SCHEME.test(target) || target.startsWith('//')) continue;
    const hashAt = target.indexOf('#');
    const pathPart = (hashAt < 0 ? target : target.slice(0, hashAt)).replace(/\?.*$/, '');
    const anchor = hashAt < 0 ? null : decode(target.slice(hashAt + 1));
    let resolved: string;
    if (pathPart === '') {
      resolved = file;
    } else {
      const decoded = decode(pathPart);
      const joined = decoded.startsWith('/')
        ? posix.normalize(decoded.slice(1))
        : posix.normalize(posix.join(posix.dirname(file), decoded));
      resolved = joined.replace(/\/+$/, '');
      if (resolved === '' || resolved === '.') resolved = '.';
      if (resolved.startsWith('../') || resolved === '..') {
        broken.push({ file, line, link: target, missing: `${decoded} lies outside the repository` });
        continue;
      }
      if (resolved !== '.' && !repo.exists(resolved)) {
        broken.push({ file, line, link: target, missing: `no file or folder ${resolved}` });
        continue;
      }
    }
    if (anchor === null || anchor === '') continue;
    let page = resolved;
    if (repo.isDir(page)) {
      const readme = page === '.' ? 'README.md' : `${page}/README.md`;
      if (!repo.exists(readme)) continue;
      page = readme;
    }
    if (!/\.(md|markdown|mdx)$/i.test(page)) continue;
    if (!anchorsFor(page).has(anchor)) {
      broken.push({ file, line, link: target, missing: `no heading in ${page} has the anchor #${anchor}` });
    }
  }
  return broken;
}

function gitFiles(root: string, args: string[]): string[] {
  return execFileSync('git', ['ls-files', '-z', ...args], { cwd: root, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
}

/** The repository's files, as git lists them (tracked, and untracked but not ignored). */
function gitRepo(root: string): Repo {
  const files = new Set<string>();
  const dirs = new Set<string>(['.']);
  for (const path of gitFiles(root, ['--cached', '--others', '--exclude-standard'])) {
    files.add(path);
    let dir = posix.dirname(path);
    while (dir !== '.' && !dirs.has(dir)) {
      dirs.add(dir);
      dir = posix.dirname(dir);
    }
  }
  return {
    exists: (path) => files.has(path) || dirs.has(path),
    isDir: (path) => dirs.has(path),
    read: (path) => {
      if (!files.has(path)) return undefined;
      try {
        return readFileSync(join(root, path), 'utf8');
      } catch {
        return undefined;
      }
    },
  };
}

/** A repository held in memory: the given files, and the folders above them. */
function memoryRepo(contents: Record<string, string>): Repo {
  const dirs = new Set<string>(['.']);
  for (const path of Object.keys(contents)) {
    let dir = posix.dirname(path);
    while (dir !== '.') {
      dirs.add(dir);
      dir = posix.dirname(dir);
    }
  }
  return {
    exists: (path) => path in contents || dirs.has(path),
    isDir: (path) => dirs.has(path),
    read: (path) => contents[path],
  };
}

/** True for a file tests/docs-links.test.ts reads: the root README, everything under docs/, each SDK's README. */
function readByDocsLinksTest(path: string): boolean {
  return (
    path === 'README.md' ||
    (path.startsWith('docs/') && /\.md$/i.test(path)) ||
    /^sdk\/[^/]+\/README\.md$/.test(path)
  );
}

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

/** The tracked Markdown files this test reads, from the paths git lists. */
function documentsAmong(paths: readonly string[]): string[] {
  return paths
    .filter(
      (p) =>
        /\.(md|markdown|mdx)$/i.test(p) &&
        !readByDocsLinksTest(p) &&
        !LEFT_OUT_DIR.test(p) &&
        posix.basename(p) !== 'CHANGELOG.md',
    )
    .sort();
}

function describeBroken(b: BrokenLink): string {
  return `${b.file}:${b.line}: (${b.link}) ${b.missing}`;
}

describe('relative links in the Markdown beyond the README and docs', () => {
  it('reads every tracked Markdown file but those docs-links reads, node_modules, build output and changelogs', () => {
    expect(
      documentsAmong([
        'README.md',
        'docs/quick-start.md',
        'docs/sdk/java.md',
        'sdk/java/README.md',
        'sdk/typescript/README.md',
        'CHANGELOG.md',
        'sdk/typescript/CHANGELOG.md',
        'sdk/typescript/node_modules/x/README.md',
        'apps/web/.next/x.md',
        'sdk/typescript/dist/README.md',
        'examples/README.md',
        'examples/goal-check/README.md',
        'sdk/python/docs/ENV_CONFIG.md',
        'infrastructure/DEPLOYMENT.md',
        'STATUS.md',
        'apps/backend/main.go',
      ]),
    ).toEqual([
      'STATUS.md',
      'examples/README.md',
      'examples/goal-check/README.md',
      'infrastructure/DEPLOYMENT.md',
      'sdk/python/docs/ENV_CONFIG.md',
    ]);
  });

  it('reports a missing file, a missing heading and a link outside the repository, and none inside code', () => {
    const repo = memoryRepo({
      'examples/README.md': [
        '# Examples',
        '',
        '[demo](./demo/) [demo-anchor](demo/#running-it) [demo-bad](demo/#run-it)',
        '[gone](./gone/README.md) [up](../../elsewhere.md) [root](/docs/guide.md#setup)',
        '[web](https://example.com/x.md) `[code](nothing.md)`',
        '[self](#examples) [self-bad](#example)',
      ].join('\n'),
      'examples/demo/README.md': '# Demo\n\n## Running it\n',
      'docs/guide.md': '# Guide\n\n## Setup\n',
    });
    expect(checkFile(repo, 'examples/README.md').map(describeBroken)).toEqual([
      'examples/README.md:3: (demo/#run-it) no heading in examples/demo/README.md has the anchor #run-it',
      'examples/README.md:4: (./gone/README.md) no file or folder examples/gone/README.md',
      'examples/README.md:4: (../../elsewhere.md) ../../elsewhere.md lies outside the repository',
      'examples/README.md:6: (#example) no heading in examples/README.md has the anchor #example',
    ]);
  });

  it('every relative link in the Markdown beyond the README and docs resolves', () => {
    const repo = gitRepo(REPO_ROOT);
    const documents = documentsAmong(gitFiles(REPO_ROOT, ['--cached']));
    expect(documents.length, 'no Markdown files found to read').toBeGreaterThan(0);
    expect(documents).toContain('examples/README.md');
    expect(documents).toContain('infrastructure/DEPLOYMENT.md');
    expect(documents).toContain('tests/README.md');
    expect(documents).toContain('STATUS.md');

    const broken = documents.flatMap((file) => checkFile(repo, file));
    const known = new Set(Object.keys(KNOWN_BROKEN));
    const unexpected = broken.filter((b) => !known.has(`${b.file}: ${b.link}`));
    const stillBroken = new Set(broken.map((b) => `${b.file}: ${b.link}`));
    const mended = Object.keys(KNOWN_BROKEN).filter((entry) => !stillBroken.has(entry));

    const report: string[] = [];
    if (unexpected.length > 0) {
      report.push(`${unexpected.length} broken relative link(s):`, ...unexpected.map((b) => `  ${describeBroken(b)}`));
    }
    if (mended.length > 0) {
      report.push(
        `${mended.length} KNOWN_BROKEN entr(y/ies) now resolve; remove them from the list:`,
        ...mended.map((m) => `  ${m}`),
      );
    }
    if (report.length > 0) console.error(report.join('\n'));
    expect(report, report.join('\n')).toEqual([]);
  });
});
