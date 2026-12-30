import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readFileSync } from 'fs';
import { join } from 'path';

/**
 * Every custom header a curl command in the Markdown sends to the AIM server
 * is one the backend's source names.
 *
 * tests/markdown-curl-body-fields.test.ts and markdown-curl-query-params.test.ts
 * hold this for body fields and query parameters. An API key, agent identity or
 * signature sent under a header name the server does not read is refused with
 * no hint that the name is the cause.
 *
 * THE COMMANDS. The tracked Markdown files those tests walk: at the root and
 * under docs/, examples/, sdk/, infrastructure/, apps/ and tests/, without
 * node_modules and build output. In them, each curl command in a shell block or
 * in an inline code span on one line, with continued lines joined; the body of
 * a here-document is not read. A header is what -H or --header gives in the
 * form `Name: value`. `Name:` with no value sends nothing and is not counted.
 *
 * WHICH COMMANDS ARE LEFT ALONE. A command is left alone, and counted, when it
 * has an address and every address it has is plainly another service:
 *   - its host is one of OTHER_HOSTS, compared whole; or
 *   - its host is this machine (localhost, 127.0.0.1, 0.0.0.0, [::1]), its port
 *     is one of OTHER_LOCAL_PORTS, and its path is not under /api/v1/, the AIM
 *     API's own prefix.
 * Everything else is examined: a variable or placeholder host, an example
 * domain, a host or port not listed here. So a new outside service is never
 * passed over unseen: a custom header sent to it fails until its host is added.
 *
 * THE NAMES. STANDARD_HEADERS are left alone. Any other name must be the whole
 * of a string literal in a Go file under apps/backend that is not a _test.go
 * file, without regard to case; a name in a comment does not count. The test
 * holds that the name exists there, not that the route in question reads it.
 *
 * KNOWN_GAPS lists the names the backend does not hold today. An unlisted gap
 * fails, and so does a listed one that is no longer found. No curl is run and
 * nothing is sent.
 */

/** A header a documented command sends and the backend does not name. */
interface Gap {
  file: string;
  /** Line (1-based) the header stands on. */
  line: number;
  /** The header's name as the document writes it. */
  header: string;
}

/** Today every custom header the Markdown sends to the AIM server is named by the backend. */
const KNOWN_GAPS: readonly Gap[] = [];

/** Hosts of other services the documents fetch from. */
const OTHER_HOSTS = new Set([
  'aka.ms',
  'api.github.com',
  'awscli.amazonaws.com',
  'get.docker.com',
  'github.com',
  'raw.githubusercontent.com',
  'registry.npmjs.org',
  'sdk.cloud.google.com',
]);

/** Ports on this machine the documents give to other services. */
const OTHER_LOCAL_PORTS = new Set([
  '3000', // the dashboard
  '3001', // the dashboard, on the port docs/DEPLOYMENT.md moves it to
  '5151', // the demo MCP server, examples/mcp-server-demo
  '9200', // Elasticsearch
]);

/** Standard HTTP request headers, lower-cased. */
const STANDARD_HEADERS = new Set([
  'accept',
  'accept-charset',
  'accept-encoding',
  'accept-language',
  'authorization',
  'cache-control',
  'connection',
  'content-encoding',
  'content-language',
  'content-length',
  'content-type',
  'cookie',
  'date',
  'expect',
  'forwarded',
  'host',
  'if-match',
  'if-modified-since',
  'if-none-match',
  'if-range',
  'if-unmodified-since',
  'origin',
  'pragma',
  'proxy-authorization',
  'range',
  'referer',
  'te',
  'transfer-encoding',
  'upgrade',
  'user-agent',
  'via',
]);

const REPO_ROOT = join(__dirname, '..', '..', '..');

// --- The files (as in tests/markdown-curl-query-params.test.ts) ---

/** Folders of installed packages and build output, at any depth. */
const LEFT_OUT_DIR = /(^|\/)(node_modules|dist|build|out|\.next|coverage|target|\.venv|venv)\//;

const WALKED = /^(?:[^/]+|(?:docs|examples|sdk|infrastructure|apps|tests)\/.+)\.(?:md|markdown|mdx)$/i;

function trackedFiles(pathspec: string): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', pathspec], { cwd: REPO_ROOT, maxBuffer: 256 * 1024 * 1024 })
    .toString('utf8')
    .split('\0')
    .filter((p) => p !== '' && existsSync(join(REPO_ROOT, p)))
    .filter((p, i, all) => all.indexOf(p) === i)
    .sort();
}

const read = (file: string): string => readFileSync(join(REPO_ROOT, file), 'utf8');

// --- The shell text of a document ---

const TAGS = new Set(['', 'bash', 'sh', 'shell', 'console', 'zsh']);

interface Block {
  /** Line (1-based) of the document the block's first line of text stands on. */
  firstLine: number;
  text: string;
}

/** The shell blocks of the document, at any indentation, and its inline code spans that hold a curl command. */
function shellBlocks(markdown: string): Block[] {
  const blocks: Block[] = [];
  const lines = markdown.split(/\r?\n/);
  let i = 0;
  while (i < lines.length) {
    const open = /^\s*(`{3,}|~{3,})\s*([A-Za-z0-9_+-]*)/.exec(lines[i]);
    if (!open) {
      for (const span of lines[i].matchAll(/(?<!`)(`+)(?!`)(.+?)(?<!`)\1(?!`)/g)) {
        if (/\bcurl\s/.test(span[2])) blocks.push({ firstLine: i + 1, text: span[2] });
      }
      i++;
      continue;
    }
    const fence = open[1];
    const body: string[] = [];
    i++;
    const firstLine = i + 1;
    while (i < lines.length) {
      const close = /^\s*(`{3,}|~{3,})\s*$/.exec(lines[i]);
      if (close && close[1][0] === fence[0] && close[1].length >= fence.length) break;
      body.push(lines[i]);
      i++;
    }
    i++;
    if (TAGS.has(open[2].toLowerCase())) blocks.push({ firstLine, text: body.join('\n') });
  }
  return blocks;
}

// --- Shell words ---

interface Word {
  text: string;
  /** Line (0-based) within the block the word starts on. */
  line: number;
}

/**
 * The simple commands of a shell text, each as its words without quotes. The
 * commands inside $( ) and ( ) are commands of their own, also within double
 * quotes. Redirections are dropped; a <placeholder> is part of its word.
 */
function shellCommands(src: string): Word[][] {
  const commands: Word[][] = [];
  let i = 0;

  /** Reads commands up to the end of the text, or past the `)` that closes the one it is in. */
  const readCommands = (nested: boolean): void => {
    let words: Word[] = [];
    let cur: Word | null = null;
    /** The next word is the target of a redirection. */
    let target = false;
    let heredocs: string[] = [];
    const add = (text: string): void => {
      cur ??= { text: '', line: src.slice(0, i).split('\n').length - 1 };
      cur.text += text;
    };
    const endWord = (): void => {
      if (cur && !target) words.push(cur);
      if (cur) target = false;
      cur = null;
    };
    const endCommand = (): void => {
      endWord();
      target = false;
      if (words.length > 0) commands.push(words);
      words = [];
    };
    /** Reads the commands of the $( ) whose text starts here; the word keeps only its marks. */
    const substitution = (): void => {
      add(src[i] + '()');
      i += 2;
      readCommands(true);
    };

    while (i < src.length) {
      const c = src[i];
      const placeholder = c === '<' ? /^<[A-Za-z](?:[^<>\n|;&]*[^<>\s|;&])?>/.exec(src.slice(i)) : null;
      if (c === '\\' && src[i + 1] === '\n') {
        i += 2;
      } else if (c === '\\' && i + 1 < src.length) {
        add(src[i + 1]);
        i += 2;
      } else if (c === "'") {
        const end = src.indexOf("'", i + 1);
        const stop = end < 0 ? src.length : end;
        add(src.slice(i + 1, stop));
        i = stop + 1;
      } else if (c === '"') {
        add('');
        i++;
        while (i < src.length && src[i] !== '"') {
          if (src[i] === '\\' && src[i + 1] === '\n') {
            i += 2;
          } else if (src[i] === '\\' && i + 1 < src.length) {
            add('"\\$`'.includes(src[i + 1]) ? src[i + 1] : src[i] + src[i + 1]);
            i += 2;
          } else if (src.startsWith('$(', i)) {
            substitution();
          } else {
            add(src[i]);
            i++;
          }
        }
        i++;
      } else if ('$<>'.includes(c) && src[i + 1] === '(') {
        substitution();
      } else if (placeholder) {
        add(placeholder[0]);
        i += placeholder[0].length;
      } else if (c === '<' || c === '>') {
        // A number written against the operator is a file descriptor.
        if (cur && /^\d+$/.test((cur as Word).text)) cur = null;
        endWord();
        const heredoc = /^<<-?[ \t]*(['"]?)([A-Za-z_][A-Za-z0-9_]*)\1/.exec(src.slice(i));
        if (heredoc) heredocs.push(heredoc[2]);
        else target = true;
        i += heredoc ? heredoc[0].length : /^[<>]+[&|]?/.exec(src.slice(i))![0].length;
      } else if (c === '(') {
        endCommand();
        i++;
        readCommands(true);
      } else if (c === ')') {
        endCommand();
        i++;
        if (nested) return;
      } else if (c === '\n') {
        endCommand();
        i++;
        for (const end of heredocs) {
          while (i < src.length) {
            const nl = src.indexOf('\n', i);
            const line = src.slice(i, nl < 0 ? src.length : nl);
            i = nl < 0 ? src.length : nl + 1;
            if (line.trim() === end) break;
          }
        }
        heredocs = [];
      } else if (';|&`'.includes(c)) {
        endCommand();
        i++;
      } else if (/\s/.test(c)) {
        endWord();
        i++;
      } else if (c === '#' && !cur) {
        while (i < src.length && src[i] !== '\n') i++;
      } else {
        add(c);
        i++;
      }
    }
    endCommand();
  };

  while (i < src.length) readCommands(false);
  return commands;
}

// --- The curl commands ---

interface Header {
  name: string;
  /** Line (1-based) of the document it stands on. */
  line: number;
}

interface Curl {
  file: string;
  /** Line (1-based) of the document `curl` stands on. */
  line: number;
  addresses: string[];
  headers: Header[];
}

/** curl's one-letter options that take a value. */
const SHORT_WITH_VALUE = 'AbcCdDeEFHKmoPQrtTuUwxXyYz';

/** curl's long options that take a value, as far as documents are likely to use them. */
const LONG_WITH_VALUE = new Set([
  '--cacert', '--capath', '--cert', '--cert-type', '--ciphers', '--config', '--connect-timeout', '--connect-to',
  '--continue-at', '--cookie', '--cookie-jar', '--data', '--data-ascii', '--data-binary', '--data-raw',
  '--data-urlencode', '--dump-header', '--form', '--form-string', '--header', '--interface', '--json', '--key',
  '--limit-rate', '--max-redirs', '--max-time', '--noproxy', '--oauth2-bearer', '--output', '--output-dir', '--pass',
  '--proxy', '--proxy-header', '--proxy-user', '--range', '--referer', '--request', '--resolve', '--retry',
  '--retry-delay', '--retry-max-time', '--unix-socket', '--upload-file', '--url', '--user', '--user-agent',
  '--write-out',
]);

/** The curl commands of a document, with their addresses and the headers they send. */
function curlCommands(file: string, markdown: string): Curl[] {
  const out: Curl[] = [];
  for (const block of shellBlocks(markdown)) {
    for (const words of shellCommands(block.text)) {
      const at = words.findIndex((w) => w.text === 'curl');
      if (at < 0) continue;
      const curl: Curl = { file, line: block.firstLine + words[at].line, addresses: [], headers: [] };
      const option = (name: string, value: Word | undefined): void => {
        if (!value) return;
        if (name === '--url') curl.addresses.push(value.text);
        if (name !== '-H' && name !== '--header') return;
        const header = /^\s*([^:;]*[^:;\s])\s*:\s*\S/.exec(value.text);
        if (header) curl.headers.push({ name: header[1], line: block.firstLine + value.line });
      };
      for (let k = at + 1; k < words.length; k++) {
        const { text, line } = words[k];
        if (text.startsWith('--')) {
          const eq = text.indexOf('=');
          if (eq > 0) option(text.slice(0, eq), { text: text.slice(eq + 1), line });
          else if (LONG_WITH_VALUE.has(text)) option(text, words[++k]);
        } else if (/^-./.test(text)) {
          // Letters may stand together; the first that takes a value takes the rest of the word, or the next word.
          const v = [...text].findIndex((letter, n) => n > 0 && SHORT_WITH_VALUE.includes(letter));
          if (v > 0) option(`-${text[v]}`, v + 1 < text.length ? { text: text.slice(v + 1), line } : words[++k]);
        } else {
          curl.addresses.push(text);
        }
      }
      // "install curl jq" or "add a curl example" has no word that could be an address.
      const addressed = curl.addresses.some((a) => /[/:.$<]|^localhost$/.test(a));
      if (addressed || curl.headers.length > 0) out.push(curl);
    }
  }
  return out;
}

/** The rule at the top of this file, for one address. */
function isOtherService(address: string): boolean {
  const m = /^(?:[a-z][a-z0-9+.-]*:\/\/)?(?:[^/?#@]*@)?(\[[^\]]*\]|[^/?#:]*)(?::([^/?#]*))?([^?#]*)/i.exec(address)!;
  const host = m[1].toLowerCase();
  if (OTHER_HOSTS.has(host)) return true;
  const local = ['localhost', '127.0.0.1', '0.0.0.0', '[::1]'].includes(host);
  return local && OTHER_LOCAL_PORTS.has(m[2] ?? '') && !/^\/api\/v1(?:\/|$)/.test(m[3]);
}

// --- The backend's names and the comparison ---

/** Adds the string literals of a Go source to the set, lower-cased. Comments and runes are passed over. */
function addGoStrings(src: string, to: Set<string>): void {
  const token = /\/\/[^\n]*|\/\*[\s\S]*?\*\/|'(?:\\.|[^'\\\n])+'|"((?:\\.|[^"\\\n])*)"|`([^`]*)`/g;
  for (const m of src.matchAll(token)) {
    const literal = m[1] ?? m[2];
    if (literal !== undefined) to.add(literal.toLowerCase());
  }
}

interface Findings {
  /** Commands whose headers were examined. */
  examined: Curl[];
  /** Commands to other services. */
  leftAlone: Curl[];
  /** Header names on the examined commands. */
  headers: number;
  /** Those of them that are not standard. */
  custom: number;
  gaps: Gap[];
}

function check(commands: readonly Curl[], named: ReadonlySet<string>): Findings {
  const isLeftAlone = (c: Curl): boolean => c.addresses.length > 0 && c.addresses.every(isOtherService);
  const examined = commands.filter((c) => !isLeftAlone(c));
  const headers = examined.flatMap((c) => c.headers.map((h): Gap => ({ file: c.file, line: h.line, header: h.name })));
  const custom = headers.filter((h) => !STANDARD_HEADERS.has(h.header.toLowerCase()));
  return {
    examined,
    leftAlone: commands.filter(isLeftAlone),
    headers: headers.length,
    custom: custom.length,
    gaps: custom.filter((h) => !named.has(h.header.toLowerCase())),
  };
}

const describeGap = (g: Gap): string => `${g.file}:${g.line} ${g.header}`;

/** The gaps the list does not hold, and the listed ones that were not found. */
function compareWithList(found: readonly Gap[], listed: readonly Gap[]): { unlisted: string[]; stale: string[] } {
  const inFound = found.map(describeGap);
  const inList = listed.map(describeGap);
  return {
    unlisted: inFound.filter((g) => !inList.includes(g)).map((g) => `${g}: no Go source under apps/backend names this header`),
    stale: inList.filter((g) => !inFound.includes(g)).map((g) => `${g}: no longer a gap, take it out of KNOWN_GAPS`),
  };
}

const NONE = { unlisted: [], stale: [] };

const backendNames = new Set<string>();
for (const file of trackedFiles('apps/backend')) {
  if (file.endsWith('.go') && !file.endsWith('_test.go')) addGoStrings(read(file), backendNames);
}

describe('the reader, on made-up commands', () => {
  /** A document with the text in a shell block; its first line is line 4. */
  const page = (text: string): string => ['# Page', '', '```bash', text, '```', ''].join('\n');
  const commandsOf = (text: string): Curl[] => curlCommands('made-up.md', page(text));
  const namesOf = (text: string): string[] => commandsOf(text).flatMap((c) => c.headers.map((h) => h.name));
  const leftAlone = (address: string): boolean => check(commandsOf(`curl -H "X-Made-Up: 1" ${address}`), backendNames).leftAlone.length === 1;

  it('reports a header no source holds, by file, line and name', () => {
    const { gaps } = check(commandsOf('curl http://localhost:8080/api/v1/agents \\\n  -H "X-No-Source-Holds-This: 1"'), backendNames);
    expect(gaps).toEqual([{ file: 'made-up.md', line: 5, header: 'X-No-Source-Holds-This' }]);
    expect(compareWithList(gaps, KNOWN_GAPS).unlisted).toEqual([
      'made-up.md:5 X-No-Source-Holds-This: no Go source under apps/backend names this header',
    ]);
  });

  it('accepts a listed gap, and reports a listed one that is no longer a gap', () => {
    const gap: Gap = { file: 'made-up.md', line: 5, header: 'X-No-Source-Holds-This' };
    expect(compareWithList([gap], [gap])).toEqual(NONE);
    expect(compareWithList([], [gap])).toEqual({
      unlisted: [],
      stale: ['made-up.md:5 X-No-Source-Holds-This: no longer a gap, take it out of KNOWN_GAPS'],
    });
    expect(compareWithList([{ ...gap, line: 6 }], [gap]).unlisted).toHaveLength(1);
  });

  it('accepts a name the backend holds in any case, and the standard headers', () => {
    const { headers, custom, gaps } = check(commandsOf(`curl -H 'x-api-KEY: k' -H 'content-type: a/b' -H 'Cookie: a=b' $URL/x`), backendNames);
    expect({ headers, custom, gaps }).toEqual({ headers: 3, custom: 1, gaps: [] });
  });

  it('reads the headers of a command continued over several lines, each on its own line', () => {
    const commands = commandsOf(
      ['curl -s -X POST "$URL/api/v1/agents" \\', '  -H "X-First: 1" \\', "  --header 'X-Second: 2' \\", `  -d '{"a": "-H X-Body: 1"}'`, 'echo -H "X-Echo: 1"'].join('\n'),
    );
    expect(commands).toEqual([
      {
        file: 'made-up.md',
        line: 4,
        addresses: ['$URL/api/v1/agents'],
        headers: [
          { name: 'X-First', line: 5 },
          { name: 'X-Second', line: 6 },
        ],
      },
    ]);
  });

  it('reads the ways a header can be written, and only what is sent', () => {
    expect(namesOf(`curl -H'X-A: 1' -sSH "X-B:2" --header="X-C: $V" $URL`)).toEqual(['X-A', 'X-B', 'X-C']);
    expect(namesOf(`curl -H "X-Gone:" -H @file -H "$HEADER" -o -H $URL # -H "X-Comment: 1"`)).toEqual([]);
  });

  it('finds a command inside a substitution, after a pipe, beside a placeholder and in an inline span', () => {
    expect(namesOf(`ID="$(curl -H "X-A: 1" "$URL" | jq -r '.id')"\nT=$(curl -H "X-B: 1" $URL)`)).toEqual(['X-A', 'X-B']);
    expect(namesOf(`cat body | curl https://<api host>/x 2>/dev/null -d @- -H "X-C: 1" > out.json`)).toEqual(['X-C']);
    expect(namesOf(`cat <<EOF > a.txt\ncurl -H "X-Text: 1" $URL\nEOF\ncurl -H "X-D: 1" $URL`)).toEqual(['X-D']);
    const spans = curlCommands('made-up.md', 'Needs `curl` and `jq`.\nRun `curl -H "X-E: 1" $URL` now.');
    expect(spans.map((c) => [c.line, c.headers])).toEqual([[2, [{ name: 'X-E', line: 2 }]]]);
    expect(commandsOf('apt install curl jq\nAdd a curl example for login')).toEqual([]);
    expect(curlCommands('made-up.md', '```python\ncurl -H "X-F: 1" x\n```')).toEqual([]);
  });

  it('leaves alone only a command whose every address is plainly another service', () => {
    expect(['https://api.github.com/repos', 'http://localhost:9200/_cluster/health', 'localhost:3000'].map(leftAlone)).toEqual([true, true, true]);
    expect(
      [
        'http://localhost:8080/health',
        'http://localhost:3000/api/v1/agents',
        'http://localhost:9999/x',
        '"$AIM_URL/api/v1/agents"',
        'https://aim.example.com/api/v1/agents',
        'https://github.com.example.com/',
        'https://github.com/a http://localhost:8080/b',
      ].map(leftAlone),
    ).toEqual([false, false, false, false, false, false, false]);
  });

  it('takes string literals from Go source, not comments', () => {
    const names = new Set<string>();
    addGoStrings('// "X-Line"\n/* "X-Block" */\nq := \'"\'\nc.Get("X-Read") // `X-After`\nconst h = `X-Raw`\n', names);
    expect([...names]).toEqual(['x-read', 'x-raw']);
  });
});

describe('the headers the curl commands in the Markdown send are ones the backend names', () => {
  const files = trackedFiles('.').filter((p) => WALKED.test(p) && !LEFT_OUT_DIR.test(p));
  const found = check(files.flatMap((f) => curlCommands(f, read(f))), backendNames);

  it('finds curl commands and headers, and the names the backend holds', () => {
    console.log(
      `${files.length} Markdown files: ${found.examined.length} curl commands examined, with ${found.headers} header names ` +
        `(${found.custom} not standard, ${found.gaps.length} not named by the backend); ` +
        `${found.leftAlone.length} curl commands to other services left alone`,
    );
    expect(found.examined.length).toBeGreaterThan(0);
    expect(found.headers).toBeGreaterThan(0);
    expect(backendNames.has('x-api-key')).toBe(true);
  });

  it('every custom header is named by the backend, except the listed gaps, and no listed gap is stale', () => {
    expect(compareWithList(found.gaps, KNOWN_GAPS)).toEqual(NONE);
  });
});
