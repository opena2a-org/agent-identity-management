import { describe, it, expect } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'fs';
import { basename, join, relative, resolve } from 'path';

/**
 * Every variable a compose file interpolates with no default is set by the
 * env file the tree tells a user to run that compose file with.
 *
 * tests/outer-markdown-compose.test.ts and its siblings hold that the compose
 * files and services the tree's docker compose commands name exist. The next
 * thing a self-hoster meets is interpolation: a variable nobody set either
 * stops compose (`${VAR:?msg}`, `${VAR?msg}`) or turns into a blank string
 * with a warning (`${VAR}`, `$VAR`). This test reads files as text only; it
 * starts no container and runs no docker command.
 *
 * COMPOSE FILES. Every docker-compose*.yml / compose*.yml (and .yaml) in the
 * tree outside dependency and build folders (SKIP_DIRS). EXPECTED_COMPOSE
 * pins the set, so a scan that finds nothing cannot pass.
 *
 * NEEDED. In each compose file, with YAML comments cut off, every `${VAR}`,
 * `$VAR`, `${VAR:?msg}` and `${VAR?msg}`. A variable with a default
 * (`${VAR:-x}`, `${VAR-x}`) or an alternative (`${VAR:+x}`, `${VAR+x}`) is
 * exempt, and `$$` is an escaped dollar. A default or message that itself
 * interpolates is read the same way.
 *
 * PAIRINGS. Which env file a user is told to run each compose file with, as
 * the tree shows it: an `--env-file` on a docker compose command in its
 * scripts or Markdown, otherwise the `.env` beside the compose file as the
 * tree's instructions create it. Each row names the file and line that show
 * it, and its EVIDENCE strings must still be in those files. Every
 * `--env-file` the tree passes next to a compose file must have a row.
 *
 * PROVIDED. A variable is provided for a pairing when one of its env files
 * (the file itself or the example it is copied from) assigns it on an
 * uncommented line, or when the block of a script that writes the env file
 * writes it (`echo "VAR=`, a printf format holding `VAR=`, a heredoc line
 * `VAR=`) or exports it (`export VAR=`).
 *
 * KNOWN_GAPS lists, per pairing, the needed variables not provided today. The
 * test fails when a gap appears that is not listed, and when a listed entry
 * is no longer a gap.
 */

const repoRoot = resolve(__dirname, '..', '..', '..');

const SKIP_DIRS = new Set([
  '.git',
  'node_modules',
  '.next',
  'out',
  'build',
  'dist',
  'coverage',
  '.turbo',
  '.venv',
  'venv',
  '.tox',
  '__pycache__',
  '.pytest_cache',
  '.mypy_cache',
  'vendor',
  'target',
  'playwright-report',
  'test-results',
]);

const COMPOSE_NAME = /^(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml$/;

const EXPECTED_COMPOSE = [
  'apps/backend/deployments/otel-demo/docker-compose.yml',
  'docker-compose.quickstart.yml',
  'docker-compose.yml',
  'docs/demo/stack/compose.yml',
];

type Kind = 'refuses to start' | 'blank with a warning';

interface Writer {
  file: string; // repository-relative script
  from: RegExp; // first line of the block that writes the env file
  to: RegExp; // last line of that block (first match at or after `from`)
}

interface Pairing {
  compose: string; // repository-relative compose file
  envFile: string; // the env file as the command or instruction names it
  envFiles: string[]; // tracked files whose assignments end up in it
  writers: Writer[]; // script blocks that write or export into it
  envFileArgs: string[]; // `--env-file` arguments in the tree this row covers, as written
  evidence: { file: string; text: string }[]; // must still be in the tree
}

// The pairing the tree shows for each compose file. Do not add a row the tree
// does not show; each row's comment names where it is shown.
const PAIRINGS: Pairing[] = [
  // docs/quick-start.md:30 (and docs/DEPLOYMENT.md:63, docs/guides/DEPLOYMENT_CHECKLIST.md:252):
  // `./scripts/gen-dev-secrets.sh > .env` in the repository root, then `docker compose up -d`
  // (docs/quick-start.md:33). The .env is the heredoc at scripts/gen-dev-secrets.sh:62-73.
  {
    compose: 'docker-compose.yml',
    envFile: '.env (./scripts/gen-dev-secrets.sh > .env)',
    envFiles: [],
    writers: [{ file: 'scripts/gen-dev-secrets.sh', from: /^cat <<EOF$/, to: /^EOF$/ }],
    envFileArgs: [],
    evidence: [
      { file: 'docs/quick-start.md', text: './scripts/gen-dev-secrets.sh > .env' },
      { file: 'docs/quick-start.md', text: 'docker compose up -d' },
    ],
  },
  // docs/guides/INSTALLATION.md:40: `cp .env.example .env` in the repository root, then
  // `docker compose up -d` (docs/guides/INSTALLATION.md:63).
  {
    compose: 'docker-compose.yml',
    envFile: '.env (cp .env.example .env)',
    envFiles: ['.env.example'],
    writers: [],
    envFileArgs: [],
    evidence: [
      { file: 'docs/guides/INSTALLATION.md', text: 'cp .env.example .env' },
      { file: 'docs/guides/INSTALLATION.md', text: 'docker compose up -d' },
    ],
  },
  // docker-compose.quickstart.yml:5-6 (its usage header): download .env.quickstart and
  // `mv .env.quickstart .env` beside the compose file, then
  // `docker compose -f docker-compose.quickstart.yml up -d` (line 9).
  {
    compose: 'docker-compose.quickstart.yml',
    envFile: '.env (mv .env.quickstart .env)',
    envFiles: ['.env.quickstart'],
    writers: [],
    envFileArgs: [],
    evidence: [
      { file: 'docker-compose.quickstart.yml', text: 'mv .env.quickstart .env' },
      { file: 'docker-compose.quickstart.yml', text: 'docker compose -f docker-compose.quickstart.yml up -d' },
    ],
  },
  // scripts/test-quickstart.sh:64: `docker compose -f "$DIR/docker-compose.quickstart.yml"
  // --env-file "$DIR/.env" up -d` (its teardown hint at line 27 names the same file). The
  // .env is the printf at scripts/test-quickstart.sh:58-60.
  {
    compose: 'docker-compose.quickstart.yml',
    envFile: '"$DIR/.env" (scripts/test-quickstart.sh)',
    envFiles: [],
    writers: [{ file: 'scripts/test-quickstart.sh', from: /^\(umask 077 && printf /, to: /> "\$DIR\/\.env"\)$/ }],
    envFileArgs: ['"$DIR/.env"', '%s/.env'],
    evidence: [
      { file: 'scripts/test-quickstart.sh', text: 'docker compose -f "$DIR/docker-compose.quickstart.yml" --env-file "$DIR/.env" up -d' },
    ],
  },
  // apps/backend/deployments/otel-demo/docker-compose.yml:16-17: "copy env.example to .env"
  // beside the compose file (also apps/backend/deployments/otel-demo/README.md:74).
  {
    compose: 'apps/backend/deployments/otel-demo/docker-compose.yml',
    envFile: '.env (copy of env.example)',
    envFiles: ['apps/backend/deployments/otel-demo/env.example'],
    writers: [],
    envFileArgs: [],
    evidence: [
      { file: 'apps/backend/deployments/otel-demo/docker-compose.yml', text: 'env.example to .env' },
    ],
  },
  // docs/demo/render.sh:45: `compose ... -f "$HERE/stack/compose.yml" --env-file "$RUN/compose.env"`.
  // The file is written at docs/demo/render.sh:69-85, which copies in the uncommented
  // lines of docs/demo/stack/images.env (line 80).
  {
    compose: 'docs/demo/stack/compose.yml',
    envFile: '"$RUN/compose.env" (docs/demo/render.sh)',
    envFiles: ['docs/demo/stack/images.env'],
    writers: [{ file: 'docs/demo/render.sh', from: /^RUN="\$\(mktemp /, to: /^\} > "\$RUN\/compose\.env"$/ }],
    envFileArgs: ['"$RUN/compose.env"'],
    evidence: [
      { file: 'docs/demo/render.sh', text: '-f "$HERE/stack/compose.yml" --env-file "$RUN/compose.env"' },
      { file: 'docs/demo/render.sh', text: `grep -v '^#' "$HERE/stack/images.env"` },
    ],
  },
  // docs/demo/record-quickstart.sh:215: the same compose file and --env-file "$RUN/compose.env",
  // written at docs/demo/record-quickstart.sh:242-258 with images.env copied in (line 254).
  {
    compose: 'docs/demo/stack/compose.yml',
    envFile: '"$RUN/compose.env" (docs/demo/record-quickstart.sh)',
    envFiles: ['docs/demo/stack/images.env'],
    writers: [{ file: 'docs/demo/record-quickstart.sh', from: /^RUN="\$\(mktemp /, to: /^\} > "\$RUN\/compose\.env"$/ }],
    envFileArgs: ['"$RUN/compose.env"'],
    evidence: [
      { file: 'docs/demo/record-quickstart.sh', text: '-f "$HERE/stack/compose.yml" --env-file "$RUN/compose.env"' },
      { file: 'docs/demo/record-quickstart.sh', text: `grep -v '^#' "$HERE/stack/images.env"` },
    ],
  },
];

interface Gap {
  compose: string;
  envFile: string; // the pairing's envFile
  variable: string;
  kind: Kind;
}

// Needed variables not provided today. Remove an entry when its gap is mended.
const KNOWN_GAPS: Gap[] = [
  // .env.example sets JWT_SECRET, KEYVAULT_MASTER_KEY and POSTGRES_PASSWORD only.
  { compose: 'docker-compose.yml', envFile: '.env (cp .env.example .env)', variable: 'GRAFANA_ADMIN_PASSWORD', kind: 'refuses to start' },
  { compose: 'docker-compose.yml', envFile: '.env (cp .env.example .env)', variable: 'METRICS_AUTH_TOKEN', kind: 'refuses to start' },
  { compose: 'docker-compose.yml', envFile: '.env (cp .env.example .env)', variable: 'MINIO_ROOT_PASSWORD', kind: 'refuses to start' },
  { compose: 'docker-compose.yml', envFile: '.env (cp .env.example .env)', variable: 'REDIS_PASSWORD', kind: 'refuses to start' },
];

// ---------------------------------------------------------------------------

const toPosix = (p: string) => p.split('\\').join('/');
const rel = (full: string) => toPosix(relative(repoRoot, full));
const read = (relPath: string) => readFileSync(join(repoRoot, relPath), 'utf8');

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    if (SKIP_DIRS.has(name)) continue;
    const full = join(dir, name);
    let st;
    try {
      st = statSync(full);
    } catch {
      continue; // dangling link
    }
    if (st.isDirectory()) out.push(...walk(full));
    else if (st.isFile()) out.push(full);
  }
  return out;
}

const allFiles = walk(repoRoot);

// YAML comment: a '#' at the start of a line or after whitespace, outside an
// interpolation's braces.
function stripYamlComment(line: string): string {
  let depth = 0;
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (c === '$' && line[i + 1] === '$') {
      i++;
      continue;
    }
    if (c === '$' && line[i + 1] === '{') {
      depth++;
      i++;
      continue;
    }
    if (c === '}' && depth > 0) {
      depth--;
      continue;
    }
    if (c === '#' && depth === 0 && (i === 0 || /\s/.test(line[i - 1]))) return line.slice(0, i);
  }
  return line;
}

interface Use {
  variable: string;
  kind: Kind;
  line: number;
}

const NAME = /^[A-Za-z_][A-Za-z0-9_]*/;

function scanInterpolations(text: string, line: number, uses: Use[], unparsed: string[]): void {
  let i = 0;
  while (i < text.length) {
    if (text[i] !== '$') {
      i++;
      continue;
    }
    const next = text[i + 1];
    if (next === '$') {
      i += 2; // escaped dollar
      continue;
    }
    if (next === '{') {
      let depth = 1;
      let j = i + 2;
      while (j < text.length && depth > 0) {
        if (text[j] === '$' && text[j + 1] === '$') {
          j += 2;
          continue;
        }
        if (text[j] === '$' && text[j + 1] === '{') {
          depth++;
          j += 2;
          continue;
        }
        if (text[j] === '}') depth--;
        j++;
      }
      if (depth > 0) {
        unparsed.push(`line ${line}: ${text.slice(i)}`);
        return;
      }
      const body = text.slice(i + 2, j - 1);
      const m = /^([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])([\s\S]*))?$/.exec(body);
      if (!m) {
        unparsed.push(`line ${line}: \${${body}}`);
      } else {
        const [, variable, op, rest] = m;
        if (op === undefined) uses.push({ variable, kind: 'blank with a warning', line });
        else if (op.endsWith('?')) uses.push({ variable, kind: 'refuses to start', line });
        if (rest) scanInterpolations(rest, line, uses, unparsed);
      }
      i = j;
      continue;
    }
    const m = NAME.exec(text.slice(i + 1));
    if (m) {
      uses.push({ variable: m[0], kind: 'blank with a warning', line });
      i += 1 + m[0].length;
      continue;
    }
    i++;
  }
}

function neededVariables(text: string): { needed: Map<string, { kind: Kind; lines: number[] }>; unparsed: string[] } {
  const uses: Use[] = [];
  const unparsed: string[] = [];
  text.split('\n').forEach((raw, idx) => scanInterpolations(stripYamlComment(raw), idx + 1, uses, unparsed));
  const needed = new Map<string, { kind: Kind; lines: number[] }>();
  for (const u of uses) {
    const cur = needed.get(u.variable);
    if (!cur) needed.set(u.variable, { kind: u.kind, lines: [u.line] });
    else {
      cur.lines.push(u.line);
      if (u.kind === 'refuses to start') cur.kind = 'refuses to start';
    }
  }
  return { needed, unparsed };
}

// Assignments on uncommented lines of an env file.
function envFileAssigns(text: string): Set<string> {
  const out = new Set<string>();
  for (const raw of text.split('\n')) {
    const m = /^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=/.exec(raw);
    if (m) out.add(m[1]);
  }
  return out;
}

// Names a script block writes into an env file, or exports.
function writerAssigns(w: Writer): { names: Set<string>; blockLines: number } {
  const lines = read(w.file).split('\n');
  const start = lines.findIndex((l) => w.from.test(l));
  if (start < 0) return { names: new Set(), blockLines: 0 };
  let end = -1;
  for (let k = start; k < lines.length; k++) {
    if (w.to.test(lines[k])) {
      end = k;
      break;
    }
  }
  if (end < 0) return { names: new Set(), blockLines: 0 };
  const block = lines.slice(start, end + 1);
  const names = new Set<string>();
  let heredocEnd: string | null = null;
  for (const l of block) {
    if (heredocEnd !== null) {
      if (l.trim() === heredocEnd) {
        heredocEnd = null;
        continue;
      }
      const m = /^\s*(?:\$\{\w+\}|\$\w+|export\s+)?([A-Za-z_][A-Za-z0-9_]*)=/.exec(l);
      if (m) names.add(m[1]);
      continue;
    }
    const hd = /<<-?\s*['"]?(\w+)['"]?/.exec(l);
    if (hd) heredocEnd = hd[1];
    for (const m of l.matchAll(/\becho\s+(?:-[ne]+\s+)?["']?([A-Za-z_][A-Za-z0-9_]*)=/g)) names.add(m[1]);
    for (const m of l.matchAll(/\bexport\s+([A-Za-z_][A-Za-z0-9_]*)=/g)) names.add(m[1]);
    for (const m of l.matchAll(/\bprintf\s+(['"])(.*?)\1/g)) {
      for (const piece of m[2].split('\\n')) {
        const a = /^([A-Za-z_][A-Za-z0-9_]*)=/.exec(piece);
        if (a) names.add(a[1]);
      }
    }
  }
  return { names, blockLines: block.length };
}

const composeFiles = allFiles.filter((f) => COMPOSE_NAME.test(basename(f))).map(rel).sort();

describe('compose variables with no default are provided by the env file the tree pairs with each compose file', () => {
  it('finds the compose files it expects and reads variables from them', () => {
    expect(composeFiles).toEqual([...EXPECTED_COMPOSE].sort());
    const counts = composeFiles.map((c) => neededVariables(read(c)).needed.size);
    // The root compose file and the demo stack interpolate required variables today.
    expect(neededVariables(read('docker-compose.yml')).needed.size).toBeGreaterThan(5);
    expect(neededVariables(read('docs/demo/stack/compose.yml')).needed.size).toBeGreaterThan(5);
    expect(counts.reduce((a, b) => a + b, 0)).toBeGreaterThan(10);
  });

  it('parses every interpolation in the compose files', () => {
    const bad: string[] = [];
    for (const c of composeFiles) for (const u of neededVariables(read(c)).unparsed) bad.push(`${c} ${u}`);
    expect(bad).toEqual([]);
  });

  it('the scanner tells required, defaulted, escaped and commented variables apart', () => {
    const sample = [
      '# ${IN_COMMENT} $IN_COMMENT_TOO',
      'services:',
      '  a:',
      '    image: ${IMAGE}',
      '    command: run $$ESCAPED $BARE',
      '    environment:',
      '      - A=${REQUIRED:?set it}',
      '      - B=${REQUIRED_UNSET_ONLY?set it}',
      '      - C=${WITH_DEFAULT:-x} ${WITH_DASH-x} ${ALT:+y}',
      '      - D=${OUTER:-http://h:${INNER_NEEDED}}',
      '    ports: ["${PORT:-80}:80"]   # ${TRAILING_COMMENT}',
    ].join('\n');
    const { needed, unparsed } = neededVariables(sample);
    expect(unparsed).toEqual([]);
    expect(Object.fromEntries([...needed].map(([k, v]) => [k, v.kind]))).toEqual({
      IMAGE: 'blank with a warning',
      BARE: 'blank with a warning',
      REQUIRED: 'refuses to start',
      REQUIRED_UNSET_ONLY: 'refuses to start',
      INNER_NEEDED: 'blank with a warning',
    });
  });

  it('each pairing still has the evidence its row names, and its env files and writers read something', () => {
    const problems: string[] = [];
    for (const p of PAIRINGS) {
      if (!composeFiles.includes(p.compose)) problems.push(`${p.compose}: not a compose file the scan found`);
      for (const e of p.evidence) if (!read(e.file).includes(e.text)) problems.push(`${e.file}: no longer holds ${JSON.stringify(e.text)}`);
      for (const f of p.envFiles) if (envFileAssigns(read(f)).size === 0) problems.push(`${f}: assigns nothing`);
      for (const w of p.writers) {
        const { names, blockLines } = writerAssigns(w);
        if (blockLines === 0) problems.push(`${w.file}: the block ${w.from} .. ${w.to} is not found`);
        else if (names.size === 0) problems.push(`${w.file}: the block ${w.from} .. ${w.to} writes nothing`);
      }
    }
    expect(problems).toEqual([]);
  });

  it('every compose file has a pairing', () => {
    const unpaired = composeFiles.filter((c) => !PAIRINGS.some((p) => p.compose === c));
    expect(unpaired).toEqual([]);
  });

  it('every --env-file the tree passes beside a compose file is covered by a pairing', () => {
    const TEXT = /\.(sh|bash|md|mk|ya?ml|mjs|js|ts|py)$|(^|\/)Makefile$/;
    const uncovered: string[] = [];
    let seen = 0;
    for (const full of allFiles) {
      const r = rel(full);
      if (!TEXT.test(r) || r.startsWith('sdk/typescript/tests/') || /_test\.go$/.test(r)) continue;
      if (/(^|\/)CHANGELOG\.md$/.test(r)) continue;
      const lines = readFileSync(full, 'utf8').split('\n');
      lines.forEach((l, idx) => {
        if (!/compose/.test(l)) return;
        const f = /(?:^|\s)(?:-f|--file)[\s=]+("[^"]+"|'[^']+'|\S+)/.exec(l);
        const e = /--env-file[\s=]+("[^"]+"|'[^']+'|\S+)/.exec(l);
        if (!f || !e) return;
        const composeName = basename(f[1].replace(/^["']|["']$/g, ''));
        if (!COMPOSE_NAME.test(composeName)) return;
        seen++;
        const ok = PAIRINGS.some((p) => basename(p.compose) === composeName && p.envFileArgs.includes(e[1]));
        if (!ok) uncovered.push(`${r}:${idx + 1}: -f ${f[1]} --env-file ${e[1]}`);
      });
    }
    expect(uncovered).toEqual([]);
    // render.sh, record-quickstart.sh and test-quickstart.sh pass one today.
    expect(seen).toBeGreaterThanOrEqual(3);
  });

  it('every needed variable is provided, apart from the listed gaps, and each listed gap is still a gap', () => {
    const found: Gap[] = [];
    for (const p of PAIRINGS) {
      const provided = new Set<string>();
      for (const f of p.envFiles) for (const n of envFileAssigns(read(f))) provided.add(n);
      for (const w of p.writers) for (const n of writerAssigns(w).names) provided.add(n);
      for (const [variable, { kind }] of neededVariables(read(p.compose)).needed) {
        if (!provided.has(variable)) found.push({ compose: p.compose, envFile: p.envFile, variable, kind });
      }
    }
    const key = (g: Gap) => `${g.compose} | ${g.envFile} | ${g.variable} | ${g.kind}`;
    const foundKeys = new Set(found.map(key));
    const listedKeys = new Set(KNOWN_GAPS.map(key));
    const newGaps = [...foundKeys].filter((k) => !listedKeys.has(k)).sort();
    const stale = [...listedKeys].filter((k) => !foundKeys.has(k)).sort();
    expect(newGaps, 'variables a compose file needs that its paired env file does not provide').toEqual([]);
    expect(stale, 'KNOWN_GAPS entries that are no longer gaps; remove them').toEqual([]);
  });
});
