import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { readFileSync } from 'fs';
import { join, posix } from 'path';

/**
 * Every image of this project that the Markdown under examples/, sdk/ and
 * infrastructure/ tells a reader to pull or run is defined outside that
 * Markdown. A self-hoster copies an image name from the deployment pages and
 * the SDK's container examples; a name nothing in the repository builds,
 * publishes or composes fails at the first command they run.
 *
 * tests/docs-docker-images.test.ts holds README.md and docs/ to this; this test
 * carries its rules to the examples, SDK and infrastructure Markdown. That
 * file's reader is repeated here (importing a test file would run its tests a
 * second time), changed only where noted below.
 *
 * Documents: the Markdown files git tracks under examples/, sdk/ and
 * infrastructure/ (asked of `git ls-files`, as tests/outer-markdown-shell.test.ts
 * does), dependency and build folders left out.
 *
 * Image files, as tests/docs-docker-images.test.ts reads them: every tracked
 * compose file, every tracked file under scripts/ and infrastructure/ that is
 * not Markdown (the Dockerfiles under infrastructure/docker and the deploy
 * scripts among them), and every workflow file under .github/workflows.
 *
 * Collected, as there, from fenced code blocks and from code spans: the image
 * argument of `docker pull` / `docker run`, the value of an `image:` line (a
 * compose fragment shown in the page), the image of a `FROM` line.
 *
 * Project images. Kept, as there: opena2a/<name> on Docker Hub and
 * ghcr.io/opena2a-org/<name>. Kept as well, because these pages run the
 * project's images under local names: a name with no registry and no namespace
 * that is one of PROJECT_IMAGE_NAMES, the names the project builds or publishes
 * its server and dashboard as (aim-server, aim-dashboard on the registries;
 * aim-backend, aim-frontend from infrastructure/docker by the deploy scripts).
 * Images of other projects (a database, a cache, python:3.11-slim, the reader's
 * own my-agent) are not judged, nor is a reference built from a variable or a
 * placeholder.
 *
 * Defined. A namespaced name is defined when an image file writes it, the rule
 * of tests/docs-docker-images.test.ts. A local name is also a container and
 * service name, written in comments and `--name` values, so for it the image
 * files are read for image references only: an `image:` or `FROM` line, the
 * image of `docker pull` / `docker run`, a `-t` / `--tag` of `docker build`,
 * the target of `docker tag`. Either name is also defined when the same page
 * builds it, `docker build -t <name>` from a Dockerfile git tracks: the
 * Dockerfile, outside the Markdown, defines the image, and the page names it.
 *
 * KNOWN_GAPS lists what fails today, each with the page that names it. A new
 * gap that is not listed fails, and so does a listed gap that is no longer
 * one, so the list only shrinks. Nothing calls Docker or the network; files are
 * read, never changed.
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
  {
    page: 'sdk/python/docs/ENV_CONFIG.md',
    image: 'aim-backend',
    reason:
      'the Docker Compose example runs the server as image: aim-backend:latest with no build:, and nothing builds or publishes ' +
      'that name; the published server image is ghcr.io/opena2a-org/aim-server',
  },
];

/**
 * The names, with no registry or namespace, of the images this project builds
 * or publishes. The test below holds each to an image file that builds or
 * publishes it under that last name.
 */
const PROJECT_IMAGE_NAMES: readonly string[] = ['aim-server', 'aim-dashboard', 'aim-backend', 'aim-frontend'];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const FOLDERS = ['examples', 'sdk', 'infrastructure'];
const LEFT_OUT_DIR = /(^|\/)(node_modules|vendor|dist|build|out|\.next|coverage|target|\.venv|venv|site-packages)\//;

// ---------------------------------------------------------------------------
// Files
// ---------------------------------------------------------------------------

function gitFiles(args: readonly string[]): string[] {
  const out = execFileSync('git', ['ls-files', '-z', ...args], { cwd: REPO_ROOT, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  return out.split('\0').filter((f) => f.length > 0);
}

function isMarkdown(file: string): boolean {
  return /\.(md|mdx|markdown)$/i.test(file);
}

/** The pages whose image references are judged, from the paths git lists. */
export function isPage(file: string): boolean {
  return isMarkdown(file) && FOLDERS.some((d) => file.startsWith(`${d}/`)) && !LEFT_OUT_DIR.test(file);
}

/** A tracked file that builds, tags, pushes or runs images. */
export function isImageFile(file: string): boolean {
  if (isMarkdown(file) || LEFT_OUT_DIR.test(file)) return false;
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

/** Options of `docker build` that take a value as the next word, other than -t and -f. */
const BUILD_VALUE_FLAGS = new Set([
  '--add-host', '--build-arg', '--build-context', '--cache-from', '--cache-to', '--cgroup-parent', '--iidfile', '--label',
  '--metadata-file', '--network', '--output', '-o', '--platform', '--progress', '--secret', '--shm-size', '--ssh',
  '--target', '--ulimit', '--attest', '--annotation', '--builder', '--allow', '--call',
]);

export interface DockerBuild {
  tags: string[];
  /** The -f value, or null when the Dockerfile is the default one of the context. */
  file: string | null;
  context: string | null;
}

/** The tags, Dockerfile and context of a `docker build` (`docker buildx build`, `docker image build`), or null. */
export function dockerBuild(words: readonly string[]): DockerBuild | null {
  let i = 0;
  while (i < words.length && /^(sudo|env|[A-Za-z_][A-Za-z0-9_]*=.*)$/.test(words[i])) i++;
  if (words[i] !== 'docker') return null;
  i++;
  while (i < words.length && words[i].startsWith('-')) {
    if (DOCKER_VALUE_FLAGS.has(words[i])) i++;
    i++;
  }
  if ((words[i] === 'buildx' || words[i] === 'image') && words[i + 1] === 'build') i++;
  if (words[i] !== 'build') return null;
  const build: DockerBuild = { tags: [], file: null, context: null };
  for (i++; i < words.length; i++) {
    const w = words[i];
    const eq = /^(--tag|--file|-t|-f)=(.*)$/.exec(w);
    if (eq) {
      if (eq[1] === '--tag' || eq[1] === '-t') build.tags.push(eq[2]);
      else build.file = eq[2];
      continue;
    }
    if (w === '-t' || w === '--tag') {
      if (i + 1 < words.length) build.tags.push(words[++i]);
      continue;
    }
    if (w === '-f' || w === '--file') {
      if (i + 1 < words.length) build.file = words[++i];
      continue;
    }
    if (w.startsWith('-')) {
      if (!w.includes('=') && BUILD_VALUE_FLAGS.has(w)) i++;
      continue;
    }
    if (build.context === null) build.context = w;
  }
  return build;
}

/** The target image of `docker tag <source> <target>` (`docker image tag`), or null. */
export function dockerTagTarget(words: readonly string[]): string | null {
  let i = 0;
  while (i < words.length && /^(sudo|env|[A-Za-z_][A-Za-z0-9_]*=.*)$/.test(words[i])) i++;
  if (words[i] !== 'docker') return null;
  i++;
  if (words[i] === 'image' && words[i + 1] === 'tag') i++;
  if (words[i] !== 'tag') return null;
  const args = words.slice(i + 1).filter((w) => !w.startsWith('-'));
  return args.length >= 2 ? args[1] : null;
}

/**
 * The project image a reference names, tag and digest taken off and a Docker
 * Hub registry prefix dropped; null for another project's image, or for a
 * reference built from a variable or a placeholder. Beside the namespaced
 * names of tests/docs-docker-images.test.ts, a bare name of
 * PROJECT_IMAGE_NAMES is kept.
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
  if (PROJECT_IMAGE_NAMES.includes(name)) return name;
  return null;
}

/** Whether an image is a bare local name rather than a registry or namespace one. */
function isLocalName(image: string): boolean {
  return !image.includes('/');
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

/**
 * Every image a file of the repository refers to as an image: `image:` and
 * `FROM` lines, `docker pull` / `docker run`, the tags of `docker build` and
 * the target of `docker tag`, anywhere in the text.
 */
export function imageFileReferences(text: string): string[] {
  const lines = text.split(/\r?\n/);
  const refs: string[] = [];
  for (const line of lines) {
    const img = imageLineImage(line) ?? fromLineImage(line);
    if (img !== null) refs.push(img);
  }
  for (const line of logicalLines(lines)) {
    for (const cmd of shellCommands(line)) {
      const run = dockerCommandImage(cmd);
      if (run !== null) refs.push(run);
      const build = dockerBuild(cmd);
      if (build !== null) refs.push(...build.tags);
      const tag = dockerTagTarget(cmd);
      if (tag !== null) refs.push(tag);
    }
  }
  return refs;
}

/**
 * The images a page builds itself from a Dockerfile that exists: the tags of
 * each `docker build` in its code whose -f file (or the context's Dockerfile)
 * `isTracked` accepts, resolved against the repository root or the page's
 * folder.
 */
export function pageBuiltImages(markdown: string, page: string, isTracked: (path: string) => boolean): string[] {
  const pageDir = posix.dirname(page);
  const resolves = (p: string) =>
    [posix.normalize(p), posix.normalize(posix.join(pageDir, p))].some((c) => !c.startsWith('..') && isTracked(c));
  const out: string[] = [];
  const fromText = (lines: readonly string[]) => {
    for (const line of logicalLines(lines)) {
      for (const cmd of shellCommands(line)) {
        const build = dockerBuild(cmd);
        if (build === null || build.tags.length === 0) continue;
        const dockerfile = build.file ?? posix.join(build.context ?? '.', 'Dockerfile');
        if (/[$<>{}*]/.test(dockerfile) || !resolves(dockerfile)) continue;
        for (const t of build.tags) {
          const image = projectImage(t);
          if (image !== null) out.push(image);
        }
      }
    }
  };
  for (const block of codeBlocks(markdown)) fromText(block);
  for (const span of codeSpans(markdown)) fromText([span]);
  return out;
}

// ---------------------------------------------------------------------------
// The repository
// ---------------------------------------------------------------------------

function gapKey(g: Gap): string {
  return `${g.page} :: ${g.image}`;
}

function collect(): { judged: Gap[]; gaps: Gap[]; pages: string[]; imageFiles: string[]; imageTexts: string[] } {
  const tracked = gitFiles([]);
  const trackedSet = new Set(tracked);
  const pages = gitFiles(['--', ...FOLDERS]).filter(isPage).sort();
  const imageFiles = tracked.filter(isImageFile);
  const imageTexts = imageFiles.map((f) => readFileSync(join(REPO_ROOT, f), 'utf8'));
  const definedLocally = new Set<string>();
  for (const t of imageTexts) {
    for (const ref of imageFileReferences(t)) {
      const image = projectImage(ref);
      if (image !== null && isLocalName(image)) definedLocally.add(image);
    }
  }
  const judged: Gap[] = [];
  const gaps: Gap[] = [];
  const seen = new Set<string>();
  for (const page of pages) {
    const markdown = readFileSync(join(REPO_ROOT, page), 'utf8');
    const built = new Set(pageBuiltImages(markdown, page, (p) => trackedSet.has(p)));
    for (const ref of imageReferences(markdown)) {
      const image = projectImage(ref);
      if (image === null) continue;
      const g = { page, image };
      if (seen.has(gapKey(g))) continue;
      seen.add(gapKey(g));
      judged.push(g);
      const defined =
        built.has(image) ||
        (isLocalName(image) ? definedLocally.has(image) : imageTexts.some((t) => namesImage(t, image)));
      if (!defined) gaps.push(g);
    }
  }
  return { judged, gaps, pages, imageFiles, imageTexts };
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('extraction', () => {
  it('reads the image of docker pull and docker run, options skipped', () => {
    expect(dockerCommandImage(['docker', 'pull', 'opena2a/aim-server'])).toBe('opena2a/aim-server');
    expect(
      dockerCommandImage(['docker', 'run', '-p', '8080:8080', '-e', 'DATABASE_URL=postgresql://...', 'aim-backend:latest']),
    ).toBe('aim-backend:latest');
    expect(dockerCommandImage(['docker', 'image', 'pull', 'x/y'])).toBe('x/y');
    expect(dockerCommandImage(['docker', 'logs', 'aim-backend'])).toBeNull();
    expect(dockerCommandImage(['docker', 'exec', 'aim-backend', 'env'])).toBeNull();
  });

  it('reads image: and FROM lines', () => {
    expect(imageLineImage('    image: aim-backend:latest')).toBe('aim-backend:latest');
    expect(imageLineImage('        image: my-agent:latest')).toBe('my-agent:latest');
    expect(fromLineImage('FROM python:3.11-slim')).toBe('python:3.11-slim');
  });

  it('reads the tags and Dockerfile of docker build and the target of docker tag', () => {
    expect(dockerBuild(['docker', 'build', '-f', 'infrastructure/docker/Dockerfile.backend', '-t', 'aim-backend:latest', '.'])).toEqual({
      tags: ['aim-backend:latest'],
      file: 'infrastructure/docker/Dockerfile.backend',
      context: '.',
    });
    expect(dockerBuild(['docker', 'buildx', 'build', '--platform', 'linux/amd64', '--tag=a/b:1', 'ctx'])).toEqual({
      tags: ['a/b:1'],
      file: null,
      context: 'ctx',
    });
    expect(dockerBuild(['docker', 'run', 'x'])).toBeNull();
    expect(dockerTagTarget(['docker', 'tag', 'aim-backend:latest', 'aim-backend:1'])).toBe('aim-backend:1');
    expect(dockerTagTarget(['docker', 'tag', 'only-one'])).toBeNull();
  });

  it('keeps only the project images, tag and digest taken off', () => {
    expect(projectImage('opena2a/aim-server:latest')).toBe('opena2a/aim-server');
    expect(projectImage('ghcr.io/opena2a-org/aim-dashboard:1.1.0')).toBe('ghcr.io/opena2a-org/aim-dashboard');
    expect(projectImage('aim-backend:latest')).toBe('aim-backend');
    expect(projectImage('aim-frontend')).toBe('aim-frontend');
    expect(projectImage('my-agent:latest')).toBeNull();
    expect(projectImage('python:3.11-slim')).toBeNull();
    expect(projectImage('postgres:16')).toBeNull();
    expect(projectImage('someone/aim-backend')).toBeNull();
    expect(projectImage('${ACR_LOGIN_SERVER}/aim-backend:latest')).toBeNull();
  });

  it('collects from fenced blocks, continued lines, compose fragments and code spans', () => {
    const md = [
      'Run `docker pull opena2a/one:2` first.',
      '',
      '```bash',
      'docker run -p 3000:3000 \\',
      '  -e NEXT_PUBLIC_API_URL=http://localhost:8080 \\',
      '  aim-frontend:latest',
      '```',
      '',
      '```yaml',
      'services:',
      '  aim-backend:',
      '    image: aim-backend:latest',
      '```',
    ].join('\n');
    expect(imageReferences(md).sort()).toEqual(['aim-backend:latest', 'aim-frontend:latest', 'opena2a/one:2']);
  });

  it('finds the images a page builds from a Dockerfile that exists', () => {
    const md = [
      '```bash',
      'docker build -f infrastructure/docker/Dockerfile.backend -t aim-backend:latest .',
      'docker build -f missing/Dockerfile -t aim-frontend:latest .',
      'docker build -t aim-server ./server',
      '```',
    ].join('\n');
    const tracked = new Set(['infrastructure/docker/Dockerfile.backend', 'infrastructure/server/Dockerfile']);
    expect(pageBuiltImages(md, 'infrastructure/README.md', (p) => tracked.has(p)).sort()).toEqual(['aim-backend', 'aim-server']);
  });

  it('reads image references, not mentions, from an image file', () => {
    const text = [
      '#   AIM_PROJECT=aim   (prefix of every container name: aim-postgres, aim-backend, ...)',
      'docker build -t "${ACR_LOGIN_SERVER}/aim-frontend:latest" .',
      'docker build -t aim-server:dev .',
      '    image: ghcr.io/opena2a-org/aim-dashboard:latest',
    ].join('\n');
    const local = imageFileReferences(text).map(projectImage).filter((i): i is string => i !== null && isLocalName(i));
    expect(local).toEqual(['aim-server']);
  });

  it('reads the right files', () => {
    expect(isPage('infrastructure/README.md')).toBe(true);
    expect(isPage('sdk/python/docs/ENV_CONFIG.md')).toBe(true);
    expect(isPage('examples/flight-search-agent/README.md')).toBe(true);
    expect(isPage('examples/x/node_modules/pkg/README.md')).toBe(false);
    expect(isPage('sdk/typescript/dist/README.md')).toBe(false);
    expect(isPage('docs/DEPLOYMENT.md')).toBe(false);
    expect(isPage('README.md')).toBe(false);
    expect(isImageFile('docker-compose.yml')).toBe(true);
    expect(isImageFile('infrastructure/docker/Dockerfile.backend')).toBe(true);
    expect(isImageFile('infrastructure/deployment/azure/deploy.sh')).toBe(true);
    expect(isImageFile('.github/workflows/docker-publish.yml')).toBe(true);
    expect(isImageFile('infrastructure/README.md')).toBe(false);
  });
});

describe('project Docker images the examples, SDK and infrastructure Markdown name', () => {
  const { judged, gaps, pages, imageFiles, imageTexts } = collect();

  it('judges at least one project image, from pages and against image files it found', () => {
    expect(pages.length).toBeGreaterThan(0);
    expect(pages).toContain('infrastructure/README.md');
    expect(imageFiles.length).toBeGreaterThan(0);
    expect(judged.length).toBeGreaterThan(0);
    expect(judged.map(gapKey)).toContain('infrastructure/README.md :: aim-backend');
  });

  it('each local project image name is one the repository builds or publishes', () => {
    for (const name of PROJECT_IMAGE_NAMES) {
      const re = new RegExp(`/${escapeRegExp(name)}(?=[:@"'\\s]|$)`, 'm');
      expect(
        imageFiles.filter((_, i) => re.test(imageTexts[i])),
        `${name}: no image file builds or publishes an image of that name`,
      ).not.toEqual([]);
    }
  });

  it('every project image a page names is defined outside the Markdown', () => {
    const known = new Set(KNOWN_GAPS.map(gapKey));
    const unlisted = gaps.filter((g) => !known.has(gapKey(g))).map(gapKey);
    expect(unlisted, 'project images nothing builds, publishes or composes; mend the page or list it in KNOWN_GAPS').toEqual([]);
  });

  it('every KNOWN_GAPS entry still fails', () => {
    const current = new Set(gaps.map(gapKey));
    const stale = KNOWN_GAPS.filter((g) => !current.has(gapKey(g))).map(gapKey);
    expect(stale, 'listed gaps that no longer fail; remove them from KNOWN_GAPS').toEqual([]);
  });
});
