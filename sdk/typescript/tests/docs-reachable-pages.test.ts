import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every page under docs/ is reached by links starting at the README.
 *
 * A visitor starts at README.md and reaches the documentation by its links. A
 * page under docs/ that no chain of links from the README reaches is a page no
 * reader finds, and nothing else stops a new page from being added with no
 * link to it.
 *
 * The walk starts from README.md at the repository's root. In each Markdown
 * file it reaches it reads every Markdown link, inline (`[text](target)`) or a
 * reference definition (`[label]: target`), outside fenced code blocks, inline
 * code spans and HTML comments. A target that is relative (no URI scheme such
 * as http:, https: or mailto:, and not starting with //) has any #anchor and
 * ?query removed and is resolved from the folder of the file that holds the
 * link (a target starting with / from the repository's root). Where it names a
 * Markdown file of the repository (one git tracks, or an untracked file git
 * does not ignore, its letter case compared as GitHub compares it, and not
 * under node_modules or .venv), that file is reached and its links are read in
 * turn, until no new file is reached.
 *
 * UNREACHED names the pages under docs/ the walk did not reach when this test
 * was added. A folder is named whole, as a path ending in /, when no page
 * under it was reached. The test fails for an unreached page not in the list,
 * and for a listed page or folder that is now reached, so the list can only
 * shrink.
 */

/**
 * The pages under docs/ that no chain of links from README.md reaches. Remove
 * an entry when a link to it is added, or when the page is removed.
 */
const UNREACHED: readonly string[] = [
  'docs/DEMO_SCRIPT_ECHOLEAK.md',
  // The demo videos of the README's Quick start, and the narration they are recorded from.
  'docs/demo/',
  // Design notes drafted for the maintainers' decision.
  'docs/design/',
  'docs/guides/API_ENDPOINT_SUMMARY.md',
  'docs/guides/CONTRIBUTING.md',
  'docs/guides/QUICK_DEPLOYMENT_REFERENCE.md',
  'docs/guides/QUICK_START.md',
  'docs/guides/SETUP_GUIDE.md',
  'docs/guides/START_HERE.md',
  // The draft release notes of platform 1.1.0 and the changelog reconciliation behind them.
  'docs/releases/',
  'docs/specs/atc-verification-v1.md',
  'docs/specs/deploy-azure-digest-pinning.md',
  // The release smoke-test contract and the TypeScript SDK's publish gate.
  'docs/testing/',
  // Contrast receipts: measurements of the dashboard's readability sweeps.
  'docs/ux/',
];

const REPO_ROOT = join(__dirname, '..', '..', '..');

/** The Markdown files of a repository the walk may reach, and the text of each. */
interface Repo {
  /** True when `path` (relative to the root, `/`-separated) is a Markdown file the walk may reach. */
  isMarkdown(path: string): boolean;
  /** The text of the file at `path`, or undefined when there is none. */
  read(path: string): string | undefined;
}

/** The lines of `text` with fenced code blocks, HTML comments and inline code spans blanked. */
function proseLines(text: string): string[] {
  const out: string[] = [];
  let fence: { char: string; length: number } | null = null;
  let inComment = false;
  for (const raw of text.split(/\r?\n/)) {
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
    out.push(kept.replace(/(`+)(?:(?!\1)[\s\S])*?\1/g, ''));
  }
  return out;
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

/** Every Markdown link target in `text`, inline or a reference definition, outside code and comments. */
function linkTargets(text: string): string[] {
  const found: string[] = [];
  for (const line of proseLines(text)) {
    const definition = line.match(/^ {0,3}\[[^\]]+\]:\s*(<[^>]*>|\S+)/);
    if (definition) {
      found.push(definition[1].replace(/^<|>$/g, ''));
      continue;
    }
    let from = 0;
    for (;;) {
      const at = line.indexOf('](', from);
      if (at < 0) break;
      const target = readInlineTarget(line, at + 2);
      if (target !== null && target.length > 0) found.push(target);
      from = at + 2;
    }
  }
  return found;
}

const SCHEME = /^[a-zA-Z][a-zA-Z0-9+.-]*:/;

function decode(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return part;
  }
}

/** The repository path a link `target` in `file` names, or null when it names none (a scheme, an anchor alone, outside the root). */
function resolveTarget(file: string, target: string): string | null {
  if (SCHEME.test(target) || target.startsWith('//')) return null;
  const pathPart = target.replace(/#.*$/, '').replace(/\?.*$/, '');
  if (pathPart === '') return null;
  const decoded = decode(pathPart);
  const joined = decoded.startsWith('/')
    ? posix.normalize(decoded.slice(1))
    : posix.normalize(posix.join(posix.dirname(file), decoded));
  const resolved = joined.replace(/\/+$/, '');
  if (resolved === '' || resolved === '.' || resolved === '..' || resolved.startsWith('../')) return null;
  return resolved;
}

/** Every Markdown file reached from `start` by following relative links to Markdown files. */
function reachedFrom(repo: Repo, start: string): Set<string> {
  const reached = new Set<string>([start]);
  const queue = [start];
  while (queue.length > 0) {
    const file = queue.shift() as string;
    const text = repo.read(file);
    if (text === undefined) continue;
    for (const target of linkTargets(text)) {
      const path = resolveTarget(file, target);
      if (path === null || reached.has(path) || !repo.isMarkdown(path)) continue;
      reached.add(path);
      queue.push(path);
    }
  }
  return reached;
}

/** True when `path` lies under node_modules or .venv, which the walk does not enter. */
function isExcluded(path: string): boolean {
  return path.split('/').some((part) => part === 'node_modules' || part === '.venv');
}

function isMarkdownName(path: string): boolean {
  return /\.md$/i.test(path);
}

/** The repository's Markdown files, as git lists them (tracked, and untracked but not ignored). */
function gitRepo(root: string): { repo: Repo; markdown: string[] } {
  const markdown = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: root,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && isMarkdownName(p) && !isExcluded(p))
    .sort();
  const files = new Set(markdown);
  return {
    markdown,
    repo: {
      isMarkdown: (path) => files.has(path),
      read: (path) => {
        if (!files.has(path)) return undefined;
        try {
          return readFileSync(join(root, path), 'utf8');
        } catch {
          return undefined;
        }
      },
    },
  };
}

/** A repository held in memory: the given files, Markdown or not. */
function memoryRepo(contents: Record<string, string>): Repo {
  return {
    isMarkdown: (path) => path in contents && isMarkdownName(path) && !isExcluded(path),
    read: (path) => contents[path],
  };
}

/** True when `page` is named in `list`, by its own path or by a listed folder (a path ending in /) above it. */
function isListed(list: readonly string[], page: string): boolean {
  return list.some((entry) => (entry.endsWith('/') ? page.startsWith(entry) : page === entry));
}

/** The pages under docs/ that the walk from README.md does not reach and `list` does not name. */
function unlistedGaps(pages: readonly string[], reached: Set<string>, list: readonly string[]): string[] {
  return pages.filter((p) => !reached.has(p) && !isListed(list, p));
}

/** The entries of `list` that are reached now: a page reached, or a folder with a page under it reached. */
function staleEntries(pages: readonly string[], reached: Set<string>, list: readonly string[]): string[] {
  return list.filter((entry) =>
    entry.endsWith('/')
      ? pages.some((p) => p.startsWith(entry) && reached.has(p)) || !pages.some((p) => p.startsWith(entry))
      : reached.has(entry) || !pages.includes(entry),
  );
}

describe('docs pages reached by links from the README', () => {
  it('follows inline and reference links, from the folder of the linking file, through any Markdown file', () => {
    const repo = memoryRepo({
      'README.md': [
        '# Project',
        '[start](docs/start.md#install) and [ref][guide]',
        '[web](https://example.com/docs/web.md) [mail](mailto:a@example.com) [local](#install)',
        '',
        '[guide]: ./sdk/README.md',
      ].join('\n'),
      'docs/start.md': '[next](./next.md?plain=1) [image](img/shot.png)',
      'docs/next.md': '[up](../README.md) [deep](/docs/deep/page.md)',
      'docs/deep/page.md': 'The end.',
      'docs/img/shot.png': '',
      'sdk/README.md': '[api](../docs/api%20guide.md)',
      'docs/api guide.md': '[outside](../../elsewhere.md)',
      'docs/web.md': 'Reached only from the web.',
    });
    expect([...reachedFrom(repo, 'README.md')].sort()).toEqual([
      'README.md',
      'docs/api guide.md',
      'docs/deep/page.md',
      'docs/next.md',
      'docs/start.md',
      'sdk/README.md',
    ]);
  });

  it('does not follow links inside fenced code, inline code or comments, nor into node_modules or .venv', () => {
    const repo = memoryRepo({
      'README.md': [
        '```markdown',
        '[fenced](docs/fenced.md)',
        '```',
        '~~~',
        '[tilde](docs/tilde.md)',
        '~~~',
        '`[code](docs/code.md)`',
        '<!-- [comment](docs/comment.md) -->',
        '[module](node_modules/pkg/README.md) [venv](.venv/lib/README.md)',
        '[Case](docs/CASE.md) [folder](docs/)',
      ].join('\n'),
      'docs/fenced.md': '',
      'docs/tilde.md': '',
      'docs/code.md': '',
      'docs/comment.md': '',
      'docs/case.md': '',
      'docs/README.md': '',
      'node_modules/pkg/README.md': '',
      '.venv/lib/README.md': '',
    });
    expect([...reachedFrom(repo, 'README.md')]).toEqual(['README.md']);
  });

  it('reports an unlisted gap, and a listed page or folder that is now reached', () => {
    const pages = ['docs/a.md', 'docs/b.md', 'docs/old/x.md', 'docs/old/y.md', 'docs/new/z.md'];
    const reached = new Set(['README.md', 'docs/a.md', 'docs/new/z.md']);
    expect(unlistedGaps(pages, reached, ['docs/old/'])).toEqual(['docs/b.md']);
    expect(unlistedGaps(pages, reached, ['docs/b.md', 'docs/old/'])).toEqual([]);
    expect(staleEntries(pages, reached, ['docs/b.md', 'docs/old/'])).toEqual([]);
    expect(staleEntries(pages, reached, ['docs/a.md', 'docs/new/', 'docs/gone.md', 'docs/gone/'])).toEqual([
      'docs/a.md',
      'docs/new/',
      'docs/gone.md',
      'docs/gone/',
    ]);
  });

  const { repo, markdown } = gitRepo(REPO_ROOT);
  const reached = reachedFrom(repo, 'README.md');
  const pages = markdown.filter((p) => p.startsWith('docs/'));

  it('reaches docs/quick-start.md from the README', () => {
    expect(reached.has('docs/quick-start.md')).toBe(true);
  });

  it('every page under docs/ is reached from the README or is a listed gap', () => {
    const gaps = unlistedGaps(pages, reached, UNREACHED);
    expect(
      gaps,
      `pages under docs/ no chain of links from README.md reaches; link each from a page the README reaches:\n${gaps.join('\n')}`,
    ).toEqual([]);
  });

  it('no listed gap is reached now', () => {
    const stale = staleEntries(pages, reached, UNREACHED);
    expect(
      stale,
      `entries of UNREACHED that are now reached or no longer exist; remove them from the list:\n${stale.join('\n')}`,
    ).toEqual([]);
  });
});
