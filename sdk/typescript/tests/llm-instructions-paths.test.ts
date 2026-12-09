import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every repository path and relative link that llm-instructions.md names exists.
 *
 * llm-instructions.md, at the repository's root, tells an AI coding assistant
 * how to get a developer started with AIM and where things are. When a file it
 * names moves or is renamed, every assistant that reads it sends its developer
 * to a path that is not there. The link test (docs-links.test.ts) reads the
 * README, docs/ and the SDK READMEs, not this file, so this test reads it.
 *
 * Outside fenced code blocks and HTML comments, it collects:
 *
 *   - every relative Markdown link target, inline (`[text](target)`,
 *     `![alt](target)`) or a reference definition (`[label]: target`), with any
 *     `#anchor` or `?query` removed. A target with a URI scheme (http:,
 *     mailto:), one starting with //, and a bare `#anchor` are left out. A
 *     target starting with / is read from the repository's root, any other from
 *     the folder of llm-instructions.md, which is the root;
 *   - every inline code span that is a path in this repository: after a
 *     leading `./`, its first segment is a file or folder at the repository's
 *     root and something follows it (`scripts/quickstart.sh`, `apps/web/app/`).
 *     A span with whitespace (a command line), a glob character (`*`, `?`,
 *     `[`, `{`), a placeholder (`<name>`, `...`), a URI scheme, or a leading
 *     `~` or `/` (the user's home, a route) is not a repository path.
 *
 * Each one must exist on disk, with its letter case as git and GitHub compare
 * it: a file git tracks or an untracked file git does not ignore, or a folder
 * holding one. A failure names the path and the line that holds it.
 */

const REPO_ROOT = join(__dirname, '..', '..', '..');
const INSTRUCTIONS = 'llm-instructions.md';

/** A path or link target llm-instructions.md names, with the line (1-based) that holds it. */
interface NamedPath {
  line: number;
  kind: 'link' | 'code';
  /** The text as written: the link target, or the code span's text. */
  written: string;
  /** The repository path it names, relative to the root, `/`-separated, no trailing slash. */
  path: string;
}

/** The lines of `text` with fenced code blocks and HTML comments blanked, line count kept. */
function proseLines(text: string): string[] {
  const lines = text.split(/\r?\n/);
  const out: string[] = [];
  let fence: { char: string; length: number } | null = null;
  let inComment = false;
  for (const line of lines) {
    if (fence) {
      const close = /^\s{0,3}(`{3,}|~{3,})\s*$/.exec(line);
      if (close && close[1][0] === fence.char && close[1].length >= fence.length) fence = null;
      out.push('');
      continue;
    }
    const open = /^\s{0,3}(`{3,}|~{3,})/.exec(line);
    if (!inComment && open) {
      fence = { char: open[1][0], length: open[1].length };
      out.push('');
      continue;
    }
    let kept = '';
    let rest = line;
    while (rest.length > 0) {
      if (inComment) {
        const end = rest.indexOf('-->');
        if (end < 0) {
          rest = '';
        } else {
          inComment = false;
          rest = rest.slice(end + 3);
        }
      } else {
        const start = rest.indexOf('<!--');
        if (start < 0) {
          kept += rest;
          rest = '';
        } else {
          kept += rest.slice(0, start);
          inComment = true;
          rest = rest.slice(start + 4);
        }
      }
    }
    out.push(kept);
  }
  return out;
}

/** The inline code spans of one line, and the line with each span blanked to spaces. */
function codeSpans(line: string): { spans: string[]; blanked: string } {
  const spans: string[] = [];
  let blanked = '';
  let i = 0;
  while (i < line.length) {
    if (line[i] !== '`') {
      blanked += line[i];
      i += 1;
      continue;
    }
    let run = 1;
    while (line[i + run] === '`') run += 1;
    const fence = '`'.repeat(run);
    let close = line.indexOf(fence, i + run);
    while (close >= 0 && line[close + run] === '`') {
      let next = close;
      while (line[next] === '`') next += 1;
      close = line.indexOf(fence, next);
    }
    if (close < 0) {
      blanked += line.slice(i, i + run);
      i += run;
      continue;
    }
    let content = line.slice(i + run, close);
    if (/^ .*[^ ].* $/.test(content)) content = content.slice(1, -1);
    spans.push(content);
    blanked += ' '.repeat(close + run - i);
    i = close + run;
  }
  return { spans, blanked };
}

/** The link targets of one line, code spans already blanked. */
function linkTargets(line: string): string[] {
  const targets: string[] = [];
  const reference = /^\s{0,3}\[[^\]]+\]:\s*(<[^>]*>|\S+)/.exec(line);
  if (reference) targets.push(reference[1]);
  const inline = /\]\(\s*(<[^>]*>|[^)\s]+)(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)/g;
  for (const match of line.matchAll(inline)) targets.push(match[1]);
  return targets.map((t) => (t.startsWith('<') && t.endsWith('>') ? t.slice(1, -1) : t));
}

/** The repository path a relative link target names, or null when it names none (a web address, a bare anchor). */
function linkPath(target: string): string | null {
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(target) || target.startsWith('//')) return null;
  const bare = target.replace(/[#?].*$/, '');
  if (bare === '') return null;
  let decoded = bare;
  try {
    decoded = decodeURIComponent(bare);
  } catch {
    // A target that is not valid percent-encoding is checked as written.
  }
  const normalized = posix.normalize(decoded.replace(/^\/+/, '')).replace(/\/+$/, '');
  return normalized === '.' ? '' : normalized;
}

/** The repository path a code span names, or null when it is not one. */
function codePath(span: string, rootEntries: ReadonlySet<string>): string | null {
  const text = span.trim();
  if (text === '' || /\s/.test(text)) return null; // a command line
  if (/[*?[\]{}]/.test(text)) return null; // a glob, or an extra such as [rich]
  if (/[<>]|\.\.\./.test(text)) return null; // a placeholder
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(text)) return null; // a web address
  if (text.startsWith('~') || text.startsWith('/')) return null; // the user's home, a route
  const relative = text.replace(/^(\.\/)+/, '');
  const slash = relative.indexOf('/');
  if (slash <= 0) return null;
  const first = relative.slice(0, slash);
  const rest = relative.slice(slash + 1).replace(/\/+$/, '');
  if (!rootEntries.has(first) || rest === '') return null;
  return posix.normalize(relative).replace(/\/+$/, '');
}

/** Every relative link target and repository path in a code span that `text` names. */
function namedPaths(text: string, rootEntries: ReadonlySet<string>): NamedPath[] {
  const found: NamedPath[] = [];
  proseLines(text).forEach((line, index) => {
    const { spans, blanked } = codeSpans(line);
    for (const target of linkTargets(blanked)) {
      const path = linkPath(target);
      if (path !== null) found.push({ line: index + 1, kind: 'link', written: target, path });
    }
    for (const span of spans) {
      const path = codePath(span, rootEntries);
      if (path !== null) found.push({ line: index + 1, kind: 'code', written: span, path });
    }
  });
  return found;
}

/** The named paths that do not exist, each as a line naming the path and the line of the file that holds it. */
function missingPaths(file: string, text: string, rootEntries: ReadonlySet<string>, exists: (path: string) => boolean): string[] {
  const lines = text.split(/\r?\n/);
  return namedPaths(text, rootEntries)
    .filter((named) => !exists(named.path))
    .map(
      (named) =>
        `${file}:${named.line}: ${named.kind === 'link' ? 'link' : 'path'} ${named.written} ` +
        `(${named.path || '.'}) does not exist; the line: ${lines[named.line - 1].trim()}`,
    );
}

/** The repository's files: those git tracks and the untracked ones git does not ignore, that are on disk. */
function repositoryFiles(root: string): { rootEntries: Set<string>; exists: (path: string) => boolean } {
  const listed = execFileSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard'], {
    cwd: root,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0 && existsSync(join(root, p)));
  const files = new Set(listed);
  const folders = new Set<string>(['']);
  for (const file of listed) {
    const parts = file.split('/');
    for (let i = 1; i < parts.length; i += 1) folders.add(parts.slice(0, i).join('/'));
  }
  const rootEntries = new Set(listed.map((p) => p.split('/')[0]));
  return { rootEntries, exists: (path) => files.has(path) || folders.has(path) };
}

describe('llm-instructions.md path extraction', () => {
  const sampleRoot = new Set(['README.md', 'docs', 'scripts', 'sdk']);
  const sampleFiles = new Set(['README.md', 'docs/quick-start.md', 'scripts/quickstart.sh', 'sdk/python/README.md']);
  const sampleExists = (path: string): boolean =>
    path === '' || sampleFiles.has(path) || [...sampleFiles].some((f) => f.startsWith(`${path}/`));
  const sample = [
    '# Sample',
    '',
    'Read the [README](README.md#quick-start) and [the guide](docs/quick-start.md).',
    'Run `scripts/quickstart.sh`, then see `sdk/python/` and `scripts/gone.sh`.',
    'Credentials are stored at `~/.aim/` and the API is at `aim.opena2a.org`.',
    'Install with `pip install "./sdk/python[rich]"` or open `docs/<page>.md` or `docs/*.md`.',
    'See [the site](https://opena2a.org), [above](#sample) and `/device`.',
    '',
    '```bash',
    'cat docs/inside-a-fence.md',
    '```',
    '<!-- [hidden](docs/hidden.md) -->',
    'And [an old page](docs/moved.md).',
  ].join('\n');

  it('collects relative link targets without their anchors and repository paths in code spans', () => {
    const found = namedPaths(sample, sampleRoot).map((n) => `${n.line} ${n.kind} ${n.path}`);
    expect(found).toEqual([
      '3 link README.md',
      '3 link docs/quick-start.md',
      '4 code scripts/quickstart.sh',
      '4 code sdk/python',
      '4 code scripts/gone.sh',
      '13 link docs/moved.md',
    ]);
  });

  it('leaves out home paths, web addresses, command lines, placeholders, globs and fenced code', () => {
    const paths = namedPaths(sample, sampleRoot).map((n) => n.path);
    for (const left of ['~/.aim', '.aim', 'aim.opena2a.org', 'sdk/python[rich]', 'docs/<page>.md', 'docs/*.md', 'device', 'docs/inside-a-fence.md', 'docs/hidden.md']) {
      expect(paths).not.toContain(left);
    }
  });

  it('reports each missing path with the line that holds it', () => {
    const missing = missingPaths('sample.md', sample, sampleRoot, sampleExists);
    expect(missing).toHaveLength(2);
    expect(missing[0]).toContain('sample.md:4: path scripts/gone.sh');
    expect(missing[0]).toContain('the line: Run `scripts/quickstart.sh`');
    expect(missing[1]).toContain('sample.md:13: link docs/moved.md');
  });
});

describe('llm-instructions.md', () => {
  const text = readFileSync(join(REPO_ROOT, INSTRUCTIONS), 'utf8');
  const repo = repositoryFiles(REPO_ROOT);

  it('names links and repository paths for this test to check', () => {
    const found = namedPaths(text, repo.rootEntries);
    expect(found.filter((n) => n.kind === 'link').length).toBeGreaterThan(0);
    expect(found.filter((n) => n.kind === 'code').length).toBeGreaterThan(0);
  });

  it('names only repository paths and relative links that exist', () => {
    expect(missingPaths(INSTRUCTIONS, text, repo.rootEntries, repo.exists)).toEqual([]);
  });
});
