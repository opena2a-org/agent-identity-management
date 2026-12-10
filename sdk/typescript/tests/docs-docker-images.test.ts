import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every image of this project that the documents tell a reader to pull or run
 * is named by a file of the repository that builds, tags, pushes or runs
 * images. A reader who pulls an image name nothing here publishes fails at the
 * first step of a self-hosted install.
 *
 * Read, at test time and without changing them: the tracked Markdown files of
 * README.md, docs/, infrastructure/, examples/ and sdk/; and, as the files that
 * build, tag, push or run images, every tracked compose file, every tracked
 * file under scripts/ and infrastructure/ that is not Markdown, and every
 * workflow file under .github/workflows.
 *
 * Collected from fenced code blocks and from code spans:
 *   - the image argument of `docker pull` / `docker run` (also
 *     `docker image pull`, `docker container run`), options and their values
 *     skipped;
 *   - the value of an `image:` line;
 *   - the image of a `FROM` line.
 *
 * Kept: the project's own images, opena2a/<name> on Docker Hub (with or
 * without a docker.io/ prefix) and ghcr.io/opena2a-org/<name>. Images of other
 * projects (a database, a cache) are not judged, nor is a reference built from
 * a variable or a placeholder.
 *
 * Judged: each kept name, its tag or digest taken off, is written in at least
 * one of the image files above.
 *
 * KNOWN_GAPS lists what fails today, each with the page that names it. A new
 * gap that is not listed fails, and so does a listed gap that is no longer
 * one, so the list only shrinks.
 */

interface Gap {
  /** The page, from the repository root, that names the image. */
  page: string;
  /** The image name, tag and digest taken off, docker.io/ prefix dropped. */
  image: string;
}

interface KnownGap extends Gap {
  reason: string;
}

/** Image names that fail today; remove an entry when its page or the image files are mended. */
const KNOWN_GAPS: readonly KnownGap[] = [
  // When this test was added every project image the pages name was written
  // in a compose file, script or workflow, so the list is empty.
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const PAGE_DIRS = ['docs/', 'infrastructure/', 'examples/', 'sdk/'];
const LEFT_OUT = /(^|\/)(node_modules|vendor|dist|build|\.next)\//;

// ---------------------------------------------------------------------------
// Files
// ---------------------------------------------------------------------------

function trackedFiles(): string[] {
  const out = execFileSync('git', ['ls-files', '-z'], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  return out.split('\0').filter((f) => f.length > 0 && !LEFT_OUT.test(f));
}

function isMarkdown(file: string): boolean {
  return /\.(md|mdx|markdown)$/i.test(file);
}

/** The pages whose image references are judged. */
export function isPage(file: string): boolean {
  if (!isMarkdown(file)) return false;
  return file === 'README.md' || PAGE_DIRS.some((d) => file.startsWith(d));
}

/** A tracked file that builds, tags, pushes or runs images. */
export function isImageFile(file: string): boolean {
  if (isMarkdown(file)) return false;
  const base = file.slice(file.lastIndexOf('/') + 1);
  if (/^(docker-)?compose(\.[\w.-]+)?\.ya?ml$/i.test(base)) return true;
  if (file.startsWith('scripts/') || file.startsWith('infrastructure/')) return true;
  return /^\.github\/workflows\/[^/]+\.ya?ml$/.test(file);
}

// ---------------------------------------------------------------------------
// Extraction: pure functions on strings.
// ---------------------------------------------------------------------------

/** The fenced code blocks of a Markdown text, each as its lines. */
export function codeBlocks(markdown: string): string[][] {
  const blocks: string[][] = [];
  let fence: { ch: string; len: number } | null = null;
  let current: string[] = [];
  for (const line of markdown.split(/\r?\n/)) {
    const f = /^\s*(?:>\s*)?(`{3,}|~{3,})/.exec(line);
    if (f) {
      if (fence === null) {
        fence = { ch: f[1][0], len: f[1].length };
        current = [];
        continue;
      }
      if (f[1][0] === fence.ch && f[1].length >= fence.len && line.trim().replace(/^>\s*/, '') === f[1]) {
        blocks.push(current);
        fence = null;
        continue;
      }
    }
    if (fence !== null) current.push(line);
  }
  return blocks;
}

/** The code spans of the prose of a Markdown text (fenced blocks left out). */
export function codeSpans(markdown: string): string[] {
  const prose: string[] = [];
  let fence: { ch: string; len: number } | null = null;
  for (const line of markdown.split(/\r?\n/)) {
    const f = /^\s*(?:>\s*)?(`{3,}|~{3,})/.exec(line);
    if (f) {
      if (fence === null) {
        fence = { ch: f[1][0], len: f[1].length };
        continue;
      }
      if (f[1][0] === fence.ch && f[1].length >= fence.len) {
        fence = null;
        continue;
      }
    }
    if (fence === null) prose.push(line);
  }
  const spans: string[] = [];
  const re = /(`+)([^`]|[^`][\s\S]*?[^`])\1(?!`)/g;
  for (const para of prose.join('\n').split(/\n\s*\n/)) {
    let m: RegExpExecArray | null;
    while ((m = re.exec(para)) !== null) spans.push(m[2].replace(/\s*\n\s*/g, ' ').trim());
  }
  return spans;
}

/** The lines of a code block with `\` continuations joined and a leading prompt removed. */
export function logicalLines(block: readonly string[]): string[] {
  const out: string[] = [];
  let pending = '';
  for (const raw of block) {
    const line = raw.replace(/^\s*[$#>]\s+(?=docker\b)/, '').replace(/^\s*\$\s+/, '');
    if (/\\\s*$/.test(line)) {
      pending += line.replace(/\\\s*$/, ' ');
      continue;
    }
    out.push(pending + line);
    pending = '';
  }
  if (pending) out.push(pending);
  return out;
}

/** Splits one shell line into commands, each a list of words. Quotes are honoured; `#` starts a comment. */
export function shellCommands(line: string): string[][] {
  const commands: string[][] = [];
  let words: string[] = [];
  let word = '';
  let inWord = false;
  let quote: string | null = null;
  const endWord = () => {
    if (inWord) words.push(word);
    word = '';
    inWord = false;
  };
  const endCommand = () => {
    endWord();
    if (words.length) commands.push(words);
    words = [];
  };
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quote) {
      if (c === quote) quote = null;
      else word += c;
      continue;
    }
    if (c === '"' || c === "'") {
      quote = c;
      inWord = true;
      continue;
    }
    if (/\s/.test(c)) {
      endWord();
      continue;
    }
    if (c === '#' && !inWord) break;
    if (line.startsWith('&&', i) || line.startsWith('||', i)) {
      endCommand();
      i++;
      continue;
    }
    if (c === ';' || c === '|' || (c === '&' && !/[<>]$/.test(word))) {
      endCommand();
      continue;
    }
    if ((c === '(' || c === ')') && !inWord) {
      endCommand();
      continue;
    }
    word += c;
    inWord = true;
  }
  endCommand();
  return commands;
}

/** Options of `docker run` that take a value as the next word. */
const RUN_VALUE_FLAGS = new Set([
  '-a', '--attach', '--add-host', '--annotation', '--blkio-weight', '--blkio-weight-device', '--cap-add', '--cap-drop',
  '--cgroup-parent', '--cgroupns', '--cidfile', '--cpu-period', '--cpu-quota', '--cpu-rt-period', '--cpu-rt-runtime',
  '-c', '--cpu-shares', '--cpus', '--cpuset-cpus', '--cpuset-mems', '--device', '--device-cgroup-rule',
  '--device-read-bps', '--device-read-iops', '--device-write-bps', '--device-write-iops', '--dns', '--dns-option',
  '--dns-search', '--domainname', '--entrypoint', '-e', '--env', '--env-file', '--expose', '--gpus', '--group-add',
  '--health-cmd', '--health-interval', '--health-retries', '--health-start-interval', '--health-start-period',
  '--health-timeout', '-h', '--hostname', '--ip', '--ip6', '--ipc', '--isolation', '--kernel-memory', '-l', '--label',
  '--label-file', '--link', '--link-local-ip', '--log-driver', '--log-opt', '--mac-address', '-m', '--memory',
  '--memory-reservation', '--memory-swap', '--memory-swappiness', '--mount', '--name', '--network', '--net',
  '--network-alias', '--oom-score-adj', '--pid', '--pids-limit', '--platform', '-p', '--publish', '--pull',
  '--restart', '--runtime', '--security-opt', '--shm-size', '--stop-signal', '--stop-timeout', '--storage-opt',
  '--sysctl', '--tmpfs', '--ulimit', '-u', '--user', '--userns', '--uts', '-v', '--volume', '--volume-driver',
  '--volumes-from', '-w', '--workdir',
]);

/** Options of `docker pull` that take a value as the next word. */
const PULL_VALUE_FLAGS = new Set(['--platform']);

/** Options of `docker` itself, before the subcommand, that take a value. */
const DOCKER_VALUE_FLAGS = new Set(['-c', '--context', '-H', '--host', '-l', '--log-level', '--config']);

/** The image a `docker pull` or `docker run` command names, or null when the command is neither. */
export function dockerCommandImage(words: readonly string[]): string | null {
  let i = 0;
  while (i < words.length && /^(sudo|env|[A-Za-z_][A-Za-z0-9_]*=.*)$/.test(words[i])) i++;
  if (words[i] !== 'docker') return null;
  i++;
  while (i < words.length && words[i].startsWith('-')) {
    if (DOCKER_VALUE_FLAGS.has(words[i])) i++;
    i++;
  }
  let sub = words[i];
  if ((sub === 'image' && words[i + 1] === 'pull') || (sub === 'container' && words[i + 1] === 'run')) {
    i++;
    sub = words[i];
  }
  if (sub !== 'pull' && sub !== 'run') return null;
  const valueFlags = sub === 'run' ? RUN_VALUE_FLAGS : PULL_VALUE_FLAGS;
  for (i++; i < words.length; i++) {
    const w = words[i];
    if (w === '--') continue;
    if (w.startsWith('-')) {
      if (!w.includes('=') && valueFlags.has(w)) i++;
      continue;
    }
    return w;
  }
  return null;
}

/** The image of an `image:` line, or null. */
export function imageLineImage(line: string): string | null {
  const m = /^\s*(?:-\s+)?image:\s*["']?([^\s"'#]+)/.exec(line);
  return m ? m[1] : null;
}

/** The image of a Dockerfile `FROM` line, or null. */
export function fromLineImage(line: string): string | null {
  const m = /^\s*FROM\s+(?:--platform=\S+\s+)?(\S+)/.exec(line);
  return m ? m[1] : null;
}

/** Every image reference a page shows, as written. */
export function imageReferences(markdown: string): string[] {
  const refs: string[] = [];
  const fromText = (lines: readonly string[]) => {
    for (const line of lines) {
      const img = imageLineImage(line) ?? fromLineImage(line);
      if (img !== null) refs.push(img);
    }
    for (const line of logicalLines(lines)) {
      for (const cmd of shellCommands(line)) {
        const img = dockerCommandImage(cmd);
        if (img !== null) refs.push(img);
      }
    }
  };
  for (const block of codeBlocks(markdown)) fromText(block);
  for (const span of codeSpans(markdown)) fromText([span]);
  return refs;
}

/**
 * The project image a reference names, tag and digest taken off and a Docker
 * Hub registry prefix dropped; null for another project's image, or for a
 * reference built from a variable or a placeholder.
 */
export function projectImage(ref: string): string | null {
  if (/[$<>{}*]/.test(ref)) return null;
  let name = ref.toLowerCase();
  const at = name.indexOf('@');
  if (at >= 0) name = name.slice(0, at);
  const colon = name.lastIndexOf(':');
  if (colon > name.lastIndexOf('/')) name = name.slice(0, colon);
  name = name.replace(/^(?:index\.|registry-1\.)?docker\.io\//, '');
  if (/^opena2a\/[a-z0-9][a-z0-9._-]*(\/[a-z0-9][a-z0-9._-]*)*$/.test(name)) return name;
  if (/^ghcr\.io\/opena2a-org\/[a-z0-9][a-z0-9._-]*(\/[a-z0-9][a-z0-9._-]*)*$/.test(name)) return name;
  return null;
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/** Whether a text writes the image name as a whole name, with any tag or digest. */
export function namesImage(text: string, image: string): boolean {
  const prefix = image.startsWith('opena2a/') ? '(?:(?:index\\.|registry-1\\.)?docker\\.io/)?' : '';
  const re = new RegExp(`(?<![\\w.@/-])${prefix}${escapeRegExp(image)}(?![\\w./-])`, 'i');
  return re.test(text);
}

// ---------------------------------------------------------------------------
// The repository
// ---------------------------------------------------------------------------

function gapKey(g: Gap): string {
  return `${g.page} :: ${g.image}`;
}

function collect(): { judged: Gap[]; gaps: Gap[]; imageFiles: string[] } {
  const files = trackedFiles();
  const imageFiles = files.filter(isImageFile);
  const imageTexts = imageFiles.map((f) => readFileSync(join(REPO_ROOT, f), 'utf8'));
  const judged: Gap[] = [];
  const seen = new Set<string>();
  for (const page of files.filter(isPage)) {
    for (const ref of imageReferences(readFileSync(join(REPO_ROOT, page), 'utf8'))) {
      const image = projectImage(ref);
      if (image === null) continue;
      const g = { page, image };
      if (seen.has(gapKey(g))) continue;
      seen.add(gapKey(g));
      judged.push(g);
    }
  }
  const gaps = judged.filter((g) => !imageTexts.some((t) => namesImage(t, g.image)));
  return { judged, gaps, imageFiles };
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('extraction', () => {
  it('reads the image of docker pull and docker run, options skipped', () => {
    expect(dockerCommandImage(['docker', 'pull', 'opena2a/aim-server'])).toBe('opena2a/aim-server');
    expect(dockerCommandImage(['docker', 'pull', '--platform', 'linux/amd64', 'opena2a/aim-server:1'])).toBe('opena2a/aim-server:1');
    expect(
      dockerCommandImage(['docker', 'run', '-d', '--name', 'aim', '-p', '8080:8080', '-e', 'A=b', '--rm', 'ghcr.io/opena2a-org/aim-server:latest', 'serve']),
    ).toBe('ghcr.io/opena2a-org/aim-server:latest');
    expect(dockerCommandImage(['docker', 'container', 'run', '--network=host', 'x/y'])).toBe('x/y');
    expect(dockerCommandImage(['docker', 'image', 'pull', 'x/y'])).toBe('x/y');
    expect(dockerCommandImage(['sudo', 'docker', 'run', 'redis:7'])).toBe('redis:7');
    expect(dockerCommandImage(['docker', 'compose', 'pull'])).toBeNull();
    expect(dockerCommandImage(['docker', 'image', 'ls', 'opena2a/aim-server'])).toBeNull();
  });

  it('reads image: and FROM lines', () => {
    expect(imageLineImage('    image: opena2a/aim-server:latest')).toBe('opena2a/aim-server:latest');
    expect(imageLineImage('  - image: "ghcr.io/opena2a-org/aim-dashboard"')).toBe('ghcr.io/opena2a-org/aim-dashboard');
    expect(imageLineImage('imageToDeploy: ghcr.io/opena2a-org/aim-server:latest')).toBeNull();
    expect(fromLineImage('FROM --platform=linux/amd64 opena2a/aim-server:1 AS base')).toBe('opena2a/aim-server:1');
    expect(fromLineImage('# FROM here on')).toBeNull();
  });

  it('collects from fenced blocks, continued lines and code spans', () => {
    const md = [
      'Run `docker pull opena2a/one:2` first.',
      '',
      '```bash',
      '$ docker run -d \\',
      '    -p 1:1 \\',
      '    ghcr.io/opena2a-org/two@sha256:abc',
      '```',
      '',
      '```yaml',
      'services:',
      '  x:',
      '    image: opena2a/three',
      '```',
    ].join('\n');
    expect(imageReferences(md).sort()).toEqual(['ghcr.io/opena2a-org/two@sha256:abc', 'opena2a/one:2', 'opena2a/three']);
  });

  it('keeps only the project images, tag and digest taken off', () => {
    expect(projectImage('opena2a/aim-server:latest')).toBe('opena2a/aim-server');
    expect(projectImage('docker.io/opena2a/aim-server@sha256:00')).toBe('opena2a/aim-server');
    expect(projectImage('ghcr.io/opena2a-org/aim-dashboard:1.1.0')).toBe('ghcr.io/opena2a-org/aim-dashboard');
    expect(projectImage('postgres:16')).toBeNull();
    expect(projectImage('redis:7-alpine')).toBeNull();
    expect(projectImage('ghcr.io/other-org/aim-server')).toBeNull();
    expect(projectImage('${AIM_SERVER_IMAGE}')).toBeNull();
    expect(projectImage('opena2a/<image>')).toBeNull();
  });

  it('finds a name only when it is written whole', () => {
    expect(namesImage('images: opena2a/aim-server\n', 'opena2a/aim-server')).toBe(true);
    expect(namesImage('HUB_IMAGE: docker.io/opena2a/aim-server', 'opena2a/aim-server')).toBe(true);
    expect(namesImage('image: ghcr.io/opena2a-org/aim-server:latest', 'ghcr.io/opena2a-org/aim-server')).toBe(true);
    expect(namesImage('opena2a/aim-server-extra', 'opena2a/aim-server')).toBe(false);
    expect(namesImage('npm i @opena2a/aim-server', 'opena2a/aim-server')).toBe(false);
    expect(namesImage('quay.io/opena2a/aim-server', 'opena2a/aim-server')).toBe(false);
  });

  it('reads the right files', () => {
    expect(isPage('README.md')).toBe(true);
    expect(isPage('docs/use-cases/fleet-governance.md')).toBe(true);
    expect(isPage('apps/web/README.md')).toBe(false);
    expect(isImageFile('docker-compose.quickstart.yml')).toBe(true);
    expect(isImageFile('docs/demo/stack/compose.yml')).toBe(true);
    expect(isImageFile('.github/workflows/docker-publish.yml')).toBe(true);
    expect(isImageFile('scripts/test-quickstart.sh')).toBe(true);
    expect(isImageFile('infrastructure/scripts/bootstrap-azure.sh')).toBe(true);
    expect(isImageFile('infrastructure/DEPLOYMENT.md')).toBe(false);
    expect(isImageFile('apps/backend/main.go')).toBe(false);
  });
});

describe('project Docker images the documents name', () => {
  const { judged, gaps, imageFiles } = collect();

  it('judges at least one image name, against at least one image file', () => {
    expect(imageFiles.length).toBeGreaterThan(0);
    expect(judged.length).toBeGreaterThan(0);
    expect(judged.map((g) => g.image)).toContain('opena2a/aim-server');
  });

  it('every project image a page names is written in a compose file, script or workflow', () => {
    const known = new Set(KNOWN_GAPS.map(gapKey));
    const unlisted = gaps.filter((g) => !known.has(gapKey(g))).map(gapKey);
    expect(unlisted, 'image names no compose file, script or workflow writes; mend the page or list it in KNOWN_GAPS').toEqual([]);
  });

  it('every KNOWN_GAPS entry still fails', () => {
    const current = new Set(gaps.map(gapKey));
    const stale = KNOWN_GAPS.filter((g) => !current.has(gapKey(g))).map(gapKey);
    expect(stale, 'listed gaps that no longer fail; remove them from KNOWN_GAPS').toEqual([]);
  });
});
