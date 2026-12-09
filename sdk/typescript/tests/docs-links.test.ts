import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every relative link and heading anchor in the README and the docs resolves.
 *
 * The root README sends a reader on through relative links and heading anchors
 * (docs/quick-start.md#sign-in-from-your-dashboard, sdk/java/README.md#quick-start
 * and others), and the guides link to each other the same way. A renamed
 * heading or a moved file leaves such a link pointing at nothing, and nothing
 * else in the repository notices.
 *
 * Read: README.md at the repository's root, every Markdown file under docs/,
 * and the README.md of each SDK under sdk/. For every Markdown link and image,
 * inline (`[text](target)`, `![alt](target)`) or a reference definition
 * (`[label]: target`), whose target is relative (it has no URI scheme such as
 * http:, https: or mailto:, and does not start with //), outside fenced code
 * blocks, inline code spans and HTML comments:
 *
 *   - the target file or folder exists in the repository: git tracks it, or it
 *     is an untracked file git does not ignore. The name is compared with its
 *     letter case, as GitHub compares it. A target starting with / is read from
 *     the repository's root, as GitHub reads it; any other from the folder of
 *     the file the link stands in;
 *   - where the link carries an anchor and the target is a Markdown file (or a
 *     folder with a README.md, which GitHub shows), that file has a heading
 *     whose anchor, as GitHub derives it, is the anchor, or an HTML element
 *     with that `id` or `name`. A link of the form `#anchor` is checked against
 *     the file it stands in. GitHub derives a heading's anchor from its text as
 *     rendered: lower case, every character that is not a letter, a digit, a
 *     space, a hyphen or an underscore dropped, each space a hyphen, and `-1`,
 *     `-2` ... added for a heading that repeats an earlier one.
 *
 * An anchor on a file that is not Markdown (a line anchor such as #L10 on a
 * source file) is not checked.
 *
 * KNOWN_BROKEN names the links that were broken when this test was added. The
 * test tolerates exactly those, by file and link, and fails when one of them
 * resolves again, so that the entry is removed with the mend.
 */

/**
 * The list of links to mend: each was broken when this test was added, and is
 * written as `<file>: <link>`. Remove an entry when its link is mended.
 */
const KNOWN_BROKEN: readonly string[] = [
  'docs/API.md: #webhooks-endpoints',
  'docs/API.md: #admin-endpoints',
  'docs/API.md: ../postman/AIM.postman_collection.json',
  'docs/DEPLOYMENT.md: #-environment-configuration',
  'docs/DEPLOYMENT.md: #-kubernetes-deployment',
  'docs/DOCUMENTATION_INDEX.md: ./deployment/azure.md',
  'docs/DOCUMENTATION_INDEX.md: ./deployment/docker-compose.md',
  'docs/DOCUMENTATION_INDEX.md: ./deployment/kubernetes.md',
  'docs/DOCUMENTATION_INDEX.md: ./deployment/environment.md',
  'docs/DOCUMENTATION_INDEX.md: ./security/architecture.md',
  'docs/DOCUMENTATION_INDEX.md: ./security/compliance.md',
  'docs/DOCUMENTATION_INDEX.md: ./security/audit-logs.md',
  'docs/DOCUMENTATION_INDEX.md: ./security/best-practices.md',
  'docs/DOCUMENTATION_INDEX.md: ./api/rest.md',
  'docs/DOCUMENTATION_INDEX.md: ./api/auth.md',
  'docs/DOCUMENTATION_INDEX.md: ./api/agents.md',
  'docs/DOCUMENTATION_INDEX.md: ./api/mcp.md',
  'docs/DOCUMENTATION_INDEX.md: ../production-readiness/PRODUCTION_READINESS_SUMMARY.md',
  'docs/examples/database-agent.md: ../security/architecture.md',
  'docs/examples/database-agent.md: ../security/compliance.md',
  'docs/examples/database-agent.md: ../deployment/azure.md',
  'docs/examples/database-agent.md: ../deployment/kubernetes.md',
  'docs/examples/database-agent.md: ./index.md',
  'docs/examples/flight-tracker.md: ../deployment/azure.md',
  'docs/examples/flight-tracker.md: ./index.md',
  'docs/examples/weather-agent.md: ../deployment/azure.md',
  'docs/examples/weather-agent.md: ../security/best-practices.md',
  'docs/examples/weather-agent.md: ./index.md',
  'docs/integrations/crewai.md: ../security/audit-logs.md',
  'docs/integrations/crewai.md: ../deployment/azure.md',
  'docs/integrations/crewai.md: ../security/best-practices.md',
  'docs/integrations/crewai.md: ./index.md',
  'docs/integrations/langchain.md: ./index.md',
  'docs/integrations/mcp.md: ./index.md',
  'docs/quick-start.md: ./DEPLOYMENT.md#-kubernetes-deployment',
  'docs/sdk/authentication.md: ./index.md',
  'docs/sdk/auto-detection.md: ./index.md',
  'docs/sdk/java.md: ./index.md',
  'docs/sdk/python.md: ./index.md',
  'docs/sdk/trust-scoring.md: ./index.md',
  'docs/tutorials/mcp-registration.md: ../guides/SECURITY.md#mcp-attestation',
];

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

/** The repository's files, as git lists them (tracked, and untracked but not ignored). */
function gitRepo(root: string): Repo {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: root,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
  const files = new Set<string>();
  const dirs = new Set<string>(['.']);
  for (const path of listed) {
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

/** The Markdown files the test reads: the root README, everything under docs/, and each SDK's README. */
function documentsOf(root: string): string[] {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: root,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0);
  return listed
    .filter(
      (p) =>
        p === 'README.md' ||
        (p.startsWith('docs/') && /\.md$/i.test(p)) ||
        /^sdk\/[^/]+\/README\.md$/.test(p),
    )
    .sort();
}

function describeBroken(b: BrokenLink): string {
  return `${b.file}:${b.line}: (${b.link}) ${b.missing}`;
}

describe('relative links in the README and docs', () => {
  it('reports a link to a file that does not exist', () => {
    const repo = memoryRepo({
      'README.md': '# Title\n\nSee [the guide](docs/guide.md) and [the other](docs/missing.md).\n',
      'docs/guide.md': '# Guide\n\nBack to [the README](../README.md), [setup](./setup/) and ![shot](img/none.png).\n',
      'docs/setup/notes.txt': 'notes\n',
    });
    expect(checkFile(repo, 'README.md')).toEqual([
      { file: 'README.md', line: 3, link: 'docs/missing.md', missing: 'no file or folder docs/missing.md' },
    ]);
    expect(checkFile(repo, 'docs/guide.md')).toEqual([
      { file: 'docs/guide.md', line: 3, link: 'img/none.png', missing: 'no file or folder docs/img/none.png' },
    ]);
  });

  it('reports a link outside the repository, and none to a scheme or inside code', () => {
    const repo = memoryRepo({
      'README.md': [
        '[up](../elsewhere.md)',
        '[web](https://example.com/x.md) [mail](mailto:a@example.com) [ssl](//example.com/y)',
        '`[code](nothing.md)`',
        '```',
        '[fenced](nothing.md)',
        '```',
        '<!-- [comment](nothing.md) -->',
        '[ref]: nothing-either.md',
      ].join('\n'),
    });
    expect(checkFile(repo, 'README.md').map((b) => `${b.line} ${b.link}`)).toEqual([
      '1 ../elsewhere.md',
      '8 nothing-either.md',
    ]);
  });

  it('reports an anchor no heading has', () => {
    const repo = memoryRepo({
      'README.md': [
        '# Project',
        '',
        '[ok](docs/guide.md#sign-in-from-your-dashboard)',
        '[renamed](docs/guide.md#sign-in-from-the-dashboard)',
        '[local](#quick-start) [local-missing](#install)',
        '[repeat](docs/guide.md#notes-1) [no-repeat](docs/guide.md#notes-2)',
        '[code](docs/guide.md#local-mode-with-opena2aaim-core)',
        '[folder](docs/#guide)',
        '',
        '## Quick start',
      ].join('\n'),
      'docs/README.md': '# Guide\n',
      'docs/guide.md': [
        '# Guide',
        '## Sign in from your dashboard',
        '## Notes',
        '## Notes',
        '## Local mode with `@opena2a/aim-core`',
      ].join('\n'),
    });
    expect(checkFile(repo, 'README.md')).toEqual([
      {
        file: 'README.md',
        line: 4,
        link: 'docs/guide.md#sign-in-from-the-dashboard',
        missing: 'no heading in docs/guide.md has the anchor #sign-in-from-the-dashboard',
      },
      { file: 'README.md', line: 5, link: '#install', missing: 'no heading in README.md has the anchor #install' },
      {
        file: 'README.md',
        line: 6,
        link: 'docs/guide.md#notes-2',
        missing: 'no heading in docs/guide.md has the anchor #notes-2',
      },
    ]);
  });

  it('derives anchors as GitHub does', () => {
    const anchors = anchorsOf(
      [
        '# Trust-gated capabilities',
        '## What is AIM?',
        '### Step 1: Install (5 min)',
        'Setext title',
        '============',
        '## [Linked](https://example.com) heading',
        '## snake_case and **bold**',
        '<a id="custom-anchor"></a>',
        '```',
        '# not a heading',
        '```',
      ].join('\n'),
    );
    expect([...anchors].sort()).toEqual(
      [
        'trust-gated-capabilities',
        'what-is-aim',
        'step-1-install-5-min',
        'setext-title',
        'linked-heading',
        'snake_case-and-bold',
        'custom-anchor',
      ].sort(),
    );
  });

  it('every relative link in the README and docs resolves', () => {
    const repo = gitRepo(REPO_ROOT);
    const documents = documentsOf(REPO_ROOT);
    expect(documents).toContain('README.md');
    expect(documents).toContain('docs/quick-start.md');
    expect(documents).toContain('sdk/typescript/README.md');

    const broken = documents.flatMap((file) => checkFile(repo, file));
    const known = new Set(KNOWN_BROKEN);
    const unexpected = broken.filter((b) => !known.has(`${b.file}: ${b.link}`));
    const stillBroken = new Set(broken.map((b) => `${b.file}: ${b.link}`));
    const mended = KNOWN_BROKEN.filter((entry) => !stillBroken.has(entry));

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
