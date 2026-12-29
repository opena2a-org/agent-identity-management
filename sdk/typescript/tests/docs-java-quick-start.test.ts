import { describe, it, expect } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { basename, join, relative } from 'path';
import { codeSpans, mavenCoordinates, pomProject, type MavenProject } from './docs-install-coordinates.test';
import { blank, constructorVerdict, javaBlocks, methodVerdict, type Verdict } from './docs-java-calls.test';

/**
 * The Java quick start in sdk/java/README.md, the Java part of the root
 * README and sdk/java/pom.xml say the same thing about how to install the Java
 * SDK and what to call. The root README sends a reader from its `### Java`
 * section to sdk/java/README.md#quick-start; nothing in the repository's check
 * builds Java, so the three are read as text here, with no network, no Java
 * and no build tool.
 *
 * Where each page is read:
 *
 *   README.md           the `### Java` section (the one linked as #java) and
 *                       the Java row of the SDKs table above it, which is
 *                       where the root README states the coordinate;
 *   sdk/java/README.md  the `## Quick start` section, and the `### Maven`
 *                       section its install line and the root README's Java
 *                       row both link to.
 *
 * Three things are held:
 *
 *   1. Dependency lines. Every Maven coordinate those places show, in a
 *      fenced block (a `<dependency>` block or a Gradle string) or in a code
 *      span written group:artifact or group:artifact:version, has the groupId
 *      and artifactId of sdk/java/pom.xml, and its version where one is shown.
 *      The root README's place, the quick start and the Maven section each
 *      show at least one.
 *   2. The calls. The SDK calls and annotations of the java blocks in the root
 *      README's `### Java` section and in the quick start are the same set:
 *      same class, same method or annotation elements, same literal arguments
 *      (the agent's name, the capability, the resource). A lambda argument is
 *      read as `<action>`, and a call on a variable is written with the
 *      variable's class, `AIMClient#performAction(...)`.
 *   3. The names. Every capitalised name in those blocks, and in the code
 *      spans of the root README's Java row, is a class a source file under
 *      sdk/java/src/main/java declares or stands on NOT_THE_SDKS; and every
 *      method, annotation element, constant and constructor the blocks use on
 *      an SDK class is declared by that class or an SDK supertype.
 *
 * What earlier tests already hold, and how this one uses them:
 * docs-install-coordinates.test.ts holds every `<dependency>` block of both
 * pages against the pom; its `pomProject`, `mavenCoordinates` and `codeSpans`
 * are called here, and this test adds the coordinates in running text and that
 * each place shows one. docs-java-calls.test.ts holds the calls of java blocks
 * that import the SDK; its `blank`, `javaBlocks`, `methodVerdict` and
 * `constructorVerdict` are called here, and this test adds the blocks without
 * an import (the root README's), annotation elements and constants.
 *
 * A mismatch fails with the file and the line. MEANT_DIFFERENCES lists the
 * differences that are meant, each with its reason; an entry that matches no
 * difference found today fails too.
 */

type Kind = 'dependency' | 'call' | 'name';

interface Meant {
  file: string;
  kind: Kind;
  /** The coordinate, the call or the name as the finding words it. */
  what: string;
  reason: string;
}

/** Differences between the two pages that are meant; remove an entry when the difference goes. */
const MEANT_DIFFERENCES: readonly Meant[] = [
  {
    file: 'sdk/java/README.md',
    kind: 'call',
    what: 'AIMClient#performAction("db:read", "users_table", <action>)',
    reason:
      'the root README shows the annotation only, the shape of its Python quick start; the SDK\'s own page ' +
      'shows the direct call first, with the same capability and resource, and the annotation after it',
  },
  {
    file: 'sdk/java/README.md',
    kind: 'call',
    what: '@SecureAction(capability="payment:process", resource="stripe", riskLevel=RiskLevel.HIGH)',
    reason:
      'the SDK\'s own page adds a second annotated method to show an explicit risk level; the root README ' +
      'keeps to one capability',
  },
];

/** Capitalised names the snippets show that are not the SDK's: the reader's own types, and the JDK's. */
const NOT_THE_SDKS: ReadonlySet<string> = new Set(['User', 'UserService', 'PaymentResult', 'PaymentRequest', 'String']);

const REPO_ROOT = join(__dirname, '..', '..', '..');
const ROOT_README = 'README.md';
const JAVA_README = 'sdk/java/README.md';
const POM = 'sdk/java/pom.xml';
const JAVA_SRC_DIR = 'sdk/java/src/main/java';
const JAVA_SRC = join(REPO_ROOT, ...JAVA_SRC_DIR.split('/'));
const SDK_PACKAGE = 'org.opena2a.aim';

interface Finding {
  file: string;
  line: number;
  kind: Kind;
  what: string;
  message: string;
}

// ---------------------------------------------------------------------------
// The places read on each page
// ---------------------------------------------------------------------------

/** A part of a page: the page's text with every other line emptied, so line numbers stay the page's. */
interface Place {
  file: string;
  label: string;
  /** The 1-based line the place starts on. */
  line: number;
  text: string;
}

/** The headings of a page outside its fenced blocks, with their 1-based lines. */
function headings(markdown: string): { line: number; level: number; title: string }[] {
  const out: { line: number; level: number; title: string }[] = [];
  let fence: { char: string; length: number } | null = null;
  markdown.split(/\r?\n/).forEach((text, i) => {
    const f = text.match(/^\s*(`{3,}|~{3,})\s*([^\s`]*)/);
    if (fence) {
      if (f && f[1][0] === fence.char && f[1].length >= fence.length && f[2] === '') fence = null;
      return;
    }
    if (f) {
      fence = { char: f[1][0], length: f[1].length };
      return;
    }
    const h = text.match(/^(#{1,6})\s+(.*?)\s*#*\s*$/);
    if (h) out.push({ line: i + 1, level: h[1].length, title: h[2] });
  });
  return out;
}

function keepLines(markdown: string, from: number, to: number): string {
  return markdown
    .split(/\r?\n/)
    .map((text, i) => (i + 1 >= from && i + 1 < to ? text : ''))
    .join('\n');
}

/** The section under the heading of that level and title, up to the next heading of its level or above. */
function section(file: string, markdown: string, level: number, title: string): Place | null {
  const all = headings(markdown);
  const at = all.findIndex((h) => h.level === level && h.title.toLowerCase() === title.toLowerCase());
  if (at < 0) return null;
  const next = all.slice(at + 1).find((h) => h.level <= level);
  const end = next ? next.line : markdown.split(/\r?\n/).length + 1;
  return {
    file,
    label: `the "${title}" section`,
    line: all[at].line,
    text: keepLines(markdown, all[at].line, end),
  };
}

/** The row of a table in that section whose first cell is the given text. */
function tableRow(file: string, markdown: string, within: Place | null, firstCell: string): Place | null {
  if (within === null) return null;
  const lines = within.text.split('\n');
  const at = lines.findIndex((text) => text.split('|')[1]?.trim() === firstCell && text.trim().startsWith('|'));
  if (at < 0) return null;
  return { file, label: `the ${firstCell} row of the SDKs table`, line: at + 1, text: keepLines(markdown, at + 1, at + 2) };
}

function merge(file: string, label: string, places: readonly (Place | null)[]): Place | null {
  const found = places.filter((p): p is Place => p !== null);
  if (found.length === 0) return null;
  const rows = found.map((p) => p.text.split('\n'));
  const text = rows[0].map((_, i) => rows.map((r) => r[i] ?? '').find((t) => t !== '') ?? '').join('\n');
  return { file, label, line: Math.min(...found.map((p) => p.line)), text };
}

interface Pages {
  rootReadme: string;
  javaReadme: string;
  pomXml: string;
}

interface Places {
  /** Where the root README shows the Java call. */
  rootJava: Place | null;
  /** The Java row of the root README's SDKs table. */
  rootRow: Place | null;
  quickStart: Place | null;
  maven: Place | null;
}

function placesOf(pages: Pages): Places {
  return {
    rootJava: section(ROOT_README, pages.rootReadme, 3, 'Java'),
    rootRow: tableRow(ROOT_README, pages.rootReadme, section(ROOT_README, pages.rootReadme, 2, 'SDKs'), 'Java'),
    quickStart: section(JAVA_README, pages.javaReadme, 2, 'Quick start'),
    maven: section(JAVA_README, pages.javaReadme, 3, 'Maven'),
  };
}

// ---------------------------------------------------------------------------
// 1. Dependency lines
// ---------------------------------------------------------------------------

interface Coordinate {
  line: number;
  groupId: string;
  artifactId: string;
  version: string | undefined;
  shown: string;
}

/** The Maven coordinates a place shows: in its fenced blocks, and in code spans written group:artifact[:version]. */
function coordinates(place: Place): Coordinate[] {
  const out: Coordinate[] = mavenCoordinates(place.text).map((c) => ({ ...c }));
  for (const span of codeSpans(place.text)) {
    // A group is a reversed domain name, so it has a dot; `db:read` and `localhost:3000` are not coordinates.
    const m = span.text.trim().match(/^([A-Za-z][\w-]*(?:\.[\w-]+)+):([\w.-]+)(?::([\w.-]+))?$/);
    if (m) out.push({ line: span.line, groupId: m[1], artifactId: m[2], version: m[3], shown: m[0] });
  }
  return out.sort((a, b) => a.line - b.line);
}

function dependencyFindings(places: Places, pom: MavenProject): Finding[] {
  const out: Finding[] = [];
  const own = `${pom.groupId}:${pom.artifactId}:${pom.version}`;
  const read: Place[] = [];
  const rootPlace = merge(ROOT_README, 'the Java row of the SDKs table and the "Java" section', [places.rootRow, places.rootJava]);
  for (const [place, file, label] of [
    [rootPlace, ROOT_README, 'the Java row of the SDKs table and the "Java" section'],
    [places.quickStart, JAVA_README, 'the "Quick start" section'],
    [places.maven, JAVA_README, 'the "Maven" section'],
  ] as const) {
    if (place === null) {
      out.push({ file, line: 1, kind: 'dependency', what: `no ${label}`, message: `the page has no place this test reads as ${label}` });
    } else {
      read.push(place);
    }
  }
  for (const place of read) {
    const shown = coordinates(place);
    if (shown.length === 0) {
      out.push({
        file: place.file,
        line: place.line,
        kind: 'dependency',
        what: 'no dependency line',
        message: `${place.label} shows no dependency line; ${POM} declares ${own}`,
      });
    }
    for (const c of shown) {
      const same =
        c.groupId === pom.groupId && c.artifactId === pom.artifactId && (c.version === undefined || c.version === pom.version);
      if (same) continue;
      out.push({
        file: place.file,
        line: c.line,
        kind: 'dependency',
        what: c.shown,
        message: `the dependency line shows ${c.shown}; ${POM} declares ${own}`,
      });
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// 2 and 3. The calls the snippets show, and the names they use
// ---------------------------------------------------------------------------

interface Snippet {
  file: string;
  /** The page line of the snippet's first line. */
  firstLine: number;
  raw: string;
  /** `raw` with comments and string literals blanked, offset for offset. */
  code: string;
}

interface Use {
  file: string;
  line: number;
  text: string;
}

/** The java-tagged fenced blocks of a place. */
function javaSnippets(place: Place | null): Snippet[] {
  if (place === null) return [];
  const lines = place.text.split('\n');
  return javaBlocks(place.file, place.text).map((b) => ({
    file: b.file,
    firstLine: b.firstLine,
    raw: lines.slice(b.firstLine - 1, b.firstLine - 1 + b.code.split('\n').length).join('\n'),
    code: b.code,
  }));
}

/** The code spans of a place that begin as Java does with a class or an annotation. */
function javaSpans(place: Place | null): Snippet[] {
  if (place === null) return [];
  return codeSpans(place.text)
    .filter((s) => /^@?[A-Z]/.test(s.text))
    .map((s) => ({ file: place.file, firstLine: s.line, raw: s.text, code: blank(s.text) }));
}

let index: Map<string, string[]> | null = null;
/** Every class file under sdk/java/src/main/java, by simple name. */
function sdkClasses(): Map<string, string[]> {
  if (index === null) {
    const found = new Map<string, string[]>();
    const walk = (dir: string) => {
      for (const name of readdirSync(dir).sort()) {
        const path = join(dir, name);
        if (statSync(path).isDirectory()) walk(path);
        else if (name.endsWith('.java') && name !== 'package-info.java' && name !== 'module-info.java') {
          const simple = basename(name, '.java');
          found.set(simple, [...(found.get(simple) ?? []), path]);
        }
      }
    };
    if (existsSync(JAVA_SRC)) walk(JAVA_SRC);
    index = found;
  }
  return index;
}

const sources = new Map<string, string>();
function blanked(path: string): string {
  if (!sources.has(path)) sources.set(path, blank(readFileSync(path, 'utf8')));
  return sources.get(path)!;
}

/** Whether the class file declares a constant or field of that name. */
function declaresConstant(path: string, name: string): boolean {
  return new RegExp(`(?<![\\w$.])${name.replace(/[$]/g, '\\$')}\\s*[(,;={]`).test(blanked(path));
}

const fromRoot = (path: string): string => relative(REPO_ROOT, path).split('\\').join('/');
const lineAt = (s: Snippet, offset: number): number => s.firstLine + s.code.slice(0, offset).split('\n').length - 1;

/** The offset of the bracket closing the one at `open`, or the snippet's end. */
function closeOf(code: string, open: number): number {
  let depth = 0;
  for (let i = open; i < code.length; i++) {
    if ('([{'.includes(code[i])) depth++;
    else if (')]}'.includes(code[i]) && --depth === 0) return i;
  }
  return code.length;
}

/** The arguments between the bracket at `open` and its close, as [start, end) offsets. */
function argumentSpans(code: string, open: number): [number, number][] {
  const close = closeOf(code, open);
  const out: [number, number][] = [];
  let depth = 0;
  let start = open + 1;
  for (let i = open + 1; i < close; i++) {
    if ('([{'.includes(code[i])) depth++;
    else if (')]}'.includes(code[i])) depth--;
    else if (code[i] === ',' && depth === 0) {
      out.push([start, i]);
      start = i + 1;
    }
  }
  out.push([start, close]);
  return out;
}

const oneLine = (text: string): string => text.trim().replace(/\s+/g, ' ');

/** An argument as the comparison words it: its text on one line, or `<action>` for a lambda or a method reference. */
function argument(s: Snippet, start: number, end: number): string {
  return /->|::/.test(s.code.slice(start, end)) ? '<action>' : oneLine(s.raw.slice(start, end));
}

function callArguments(s: Snippet, open: number): string {
  return argumentSpans(s.code, open)
    .filter(([a, b]) => s.raw.slice(a, b).trim() !== '')
    .map(([a, b]) => argument(s, a, b))
    .join(', ');
}

/** The elements of an annotation's brackets, name to value as written; a lone value is the element `value`. */
function annotationElements(s: Snippet, open: number): { name: string; value: string; offset: number }[] {
  return argumentSpans(s.code, open)
    .filter(([a, b]) => s.raw.slice(a, b).trim() !== '')
    .map(([a, b]) => {
      const eq = s.code.slice(a, b).indexOf('=');
      if (eq < 0) return { name: 'value', value: argument(s, a, b), offset: a };
      return { name: s.raw.slice(a, a + eq).trim(), value: argument(s, a + eq + 1, b), offset: a };
    });
}

interface Reading {
  /** The SDK calls and annotations, in the comparison's words. */
  uses: Use[];
  findings: Finding[];
  /** How many times the snippets name an SDK class. */
  sdkNames: number;
}

/** The SDK classes the snippets import, simple name to source file; an import no file answers is left out. */
function imported(snippets: readonly Snippet[]): Map<string, string> {
  const out = new Map<string, string>();
  for (const s of snippets) {
    for (const m of s.code.matchAll(/^\s*import\s+(static\s+)?([\w.]+)\s*;/gm)) {
      if (m[1] || !m[2].startsWith(SDK_PACKAGE + '.')) continue;
      const parts = m[2].split('.');
      for (let k = parts.length - 1; k >= 0; k--) {
        const path = join(JAVA_SRC, ...parts.slice(0, k), parts[k] + '.java');
        if (existsSync(path)) {
          out.set(parts[parts.length - 1], path);
          break;
        }
      }
    }
  }
  return out;
}

/** Read the snippets of one page together: the classes they name, what they use on them, and what is not declared. */
function read(snippets: readonly Snippet[]): Reading {
  const uses: Use[] = [];
  const findings: Finding[] = [];
  let sdkNames = 0;
  const imports = imported(snippets);
  const filesOf = (name: string): string[] => (imports.has(name) ? [imports.get(name)!] : (sdkClasses().get(name) ?? []));
  const where = (files: readonly string[]): string => files.map(fromRoot).join(' or ');

  const judge = (s: Snippet, offset: number, what: string, shown: string, files: readonly string[], verdicts: Verdict[]) => {
    if (verdicts.includes('declared') || !verdicts.every((v) => v === 'missing')) return;
    findings.push({
      file: s.file,
      line: lineAt(s, offset),
      kind: 'name',
      what,
      message: `the snippet names ${shown}, which ${where(files)} does not declare`,
    });
  };

  const variables = new Map<string, string>();
  for (const s of snippets) {
    for (const m of s.code.matchAll(/(?<![\w$.])([A-Z][\w$]*)/g)) {
      const name = m[1];
      const at = m.index ?? 0;
      const files = filesOf(name);
      if (files.length === 0) {
        if (NOT_THE_SDKS.has(name)) continue;
        findings.push({
          file: s.file,
          line: lineAt(s, at),
          kind: 'name',
          what: name,
          message:
            `the snippet names ${name}, which no source file under ${JAVA_SRC_DIR} declares ` +
            '(and this test does not list as a name that is not the SDK\'s)',
        });
        continue;
      }
      sdkNames++;
      const before = s.code.slice(0, at);
      const after = s.code.slice(at + name.length);
      const member = after.match(/^\s*\.\s*([A-Za-z_$][\w$]*)\s*(\()?/);
      const declaration = after.match(/^\s+([a-z_$][\w$]*)\s*(?=[=;,):])/);
      if (/@\s*$/.test(before)) {
        const brackets = after.match(/^\s*\(/);
        const elements = brackets ? annotationElements(s, at + name.length + brackets[0].length - 1) : [];
        for (const e of elements) {
          judge(s, e.offset, `@${name}.${e.name}`, `the element ${e.name} of @${name}`, files, files.map((f) => methodVerdict(f, name, e.name)));
        }
        const written = elements.map((e) => `${e.name}=${e.value}`).sort().join(', ');
        uses.push({ file: s.file, line: lineAt(s, at), text: `@${name}(${written})` });
      } else if (/\bnew\s+$/.test(before) && /^\s*(?:<[^<>()]*>)?\s*\(/.test(after)) {
        judge(s, at, `new ${name}`, `the constructor new ${name}()`, files, files.map((f) => constructorVerdict(f, name)));
        uses.push({ file: s.file, line: lineAt(s, at), text: `new ${name}(${callArguments(s, at + name.length + after.indexOf('('))})` });
      } else if (member && member[2]) {
        judge(s, at, `${name}.${member[1]}`, `${name}.${member[1]}()`, files, files.map((f) => methodVerdict(f, name, member[1])));
        uses.push({
          file: s.file,
          line: lineAt(s, at),
          text: `${name}.${member[1]}(${callArguments(s, at + name.length + member[0].length - 1)})`,
        });
      } else if (member) {
        const verdicts: Verdict[] = files.map((f) => (declaresConstant(f, member[1]) ? 'declared' : 'missing'));
        judge(s, at, `${name}.${member[1]}`, `the constant ${name}.${member[1]}`, files, verdicts);
      } else if (declaration) {
        variables.set(declaration[1], name);
      }
    }
  }

  for (const s of snippets) {
    for (const [variable, name] of variables) {
      const call = new RegExp(`(?<![\\w$.])${variable.replace(/[$]/g, '\\$')}\\s*\\.\\s*([A-Za-z_$][\\w$]*)\\s*\\(`, 'g');
      for (const m of s.code.matchAll(call)) {
        const at = m.index ?? 0;
        const files = filesOf(name);
        judge(s, at, `${name}.${m[1]}`, `${variable}.${m[1]}() on ${name}`, files, files.map((f) => methodVerdict(f, name, m[1])));
        uses.push({ file: s.file, line: lineAt(s, at), text: `${name}#${m[1]}(${callArguments(s, at + m[0].length - 1)})` });
      }
    }
  }
  return { uses, findings, sdkNames };
}

/** The calls one page shows and the other does not, each at the line that shows it. */
function callDifferences(shown: readonly Use[], other: readonly Use[], otherFile: string, otherLabel: string): Finding[] {
  const there = new Set(other.map((u) => u.text));
  return shown
    .filter((u) => !there.has(u.text))
    .map((u) => ({
      file: u.file,
      line: u.line,
      kind: 'call' as const,
      what: u.text,
      message: `the snippet shows ${u.text}, which ${otherLabel} of ${otherFile} does not show`,
    }));
}

// ---------------------------------------------------------------------------
// Judging
// ---------------------------------------------------------------------------

interface Judged {
  findings: Finding[];
  rootUses: Use[];
  javaUses: Use[];
  sdkNames: number;
}

function judgePages(pages: Pages): Judged {
  const places = placesOf(pages);
  const root = read(javaSnippets(places.rootJava));
  const java = read(javaSnippets(places.quickStart));
  const row = read(javaSpans(places.rootRow));
  return {
    findings: [
      ...dependencyFindings(places, pomProject(pages.pomXml)),
      ...callDifferences(root.uses, java.uses, JAVA_README, 'the "Quick start" section'),
      ...callDifferences(java.uses, root.uses, ROOT_README, 'the "Java" section'),
      ...root.findings,
      ...row.findings,
      ...java.findings,
    ],
    rootUses: root.uses,
    javaUses: java.uses,
    sdkNames: root.sdkNames + java.sdkNames + row.sdkNames,
  };
}

const keyOf = (f: { file: string; kind: Kind; what: string }): string => `${f.file}\0${f.kind}\0${f.what}`;

function compareWithList(findings: readonly Finding[], meant: readonly Meant[]): { unlisted: string[]; stale: string[] } {
  const listed = new Set(meant.map(keyOf));
  const found = new Set(findings.map(keyOf));
  return {
    unlisted: findings.filter((f) => !listed.has(keyOf(f))).map((f) => `${f.file}:${f.line}: ${f.message}`),
    stale: meant
      .filter((m) => !found.has(keyOf(m)))
      .map((m) => `${m.file}: ${m.what} is listed as a meant difference (${m.kind}) and is no difference today`),
  };
}

function load(): Pages {
  const text = (file: string): string => readFileSync(join(REPO_ROOT, ...file.split('/')), 'utf8');
  return { rootReadme: text(ROOT_README), javaReadme: text(JAVA_README), pomXml: text(POM) };
}

/** The page with its first `from` replaced; the text must be there, so an alteration is never empty. */
function altered(page: string, from: string, to: string): string {
  expect(page.includes(from), `the page shows ${from}`).toBe(true);
  return page.replace(from, () => to);
}

/** The 1-based line of the first line of the page that holds the text. */
function lineOf(page: string, text: string): number {
  return page.split(/\r?\n/).findIndex((l) => l.includes(text)) + 1;
}

describe('the Java quick start, the root README and the build file', () => {
  const pages = load();
  const pom = pomProject(pages.pomXml);
  const judged = judgePages(pages);
  const result = compareWithList(judged.findings, MEANT_DIFFERENCES);

  it('reads the places, the build file and the SDK source, so the checks are not empty', () => {
    const places = placesOf(pages);
    expect(places.rootJava, 'README.md has a "### Java" section').not.toBeNull();
    expect(places.rootRow, 'README.md has a Java row in the SDKs table').not.toBeNull();
    expect(places.quickStart, 'sdk/java/README.md has a "## Quick start" section').not.toBeNull();
    expect(places.maven, 'sdk/java/README.md has a "### Maven" section').not.toBeNull();
    expect(pages.rootReadme, 'the root README still sends the reader to the Java quick start').toContain(
      '(sdk/java/README.md#quick-start)',
    );
    expect(pom.groupId).toBe('org.opena2a');
    expect(pom.artifactId).toBe('aim-sdk');
    expect(pom.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(sdkClasses().get('AIMClient')).toHaveLength(1);
    for (const place of [places.rootRow!, places.quickStart!, places.maven!]) {
      expect(coordinates(place).length, place.label).toBeGreaterThan(0);
    }
    expect(coordinates(places.maven!).some((c) => c.version === pom.version), 'the Maven section shows the version').toBe(true);
    for (const uses of [judged.rootUses, judged.javaUses]) {
      expect(uses.some((u) => /^AIMClient\.secure\("[^"]+"\)$/.test(u.text)), 'a call that registers the agent').toBe(true);
      expect(uses.some((u) => u.text.startsWith('@SecureAction(capability=')), 'an annotation that protects a call').toBe(true);
    }
    expect(judged.sdkNames).toBeGreaterThanOrEqual(6);
  });

  it('the dependency lines, the calls and the names agree, apart from the meant differences', () => {
    expect(result.unlisted, 'differences that are not on MEANT_DIFFERENCES').toEqual([]);
  });

  it('lists no meant difference that is no difference today, and gives each a reason', () => {
    expect(result.stale, 'remove these from MEANT_DIFFERENCES').toEqual([]);
    expect(new Set(MEANT_DIFFERENCES.map(keyOf)).size).toBe(MEANT_DIFFERENCES.length);
    for (const m of MEANT_DIFFERENCES) expect(m.reason.trim().length, m.what).toBeGreaterThan(0);
  });

  it('fails an altered dependency line in the Java quick start, with the file and the line', () => {
    const cases: [string, string, string][] = [
      ['`org.opena2a:aim-sdk`', '`org.opena2a:aim-java-sdk`', 'org.opena2a:aim-java-sdk'],
      ['<groupId>org.opena2a</groupId>', '<groupId>com.opena2a</groupId>', `com.opena2a:aim-sdk:${pom.version}`],
      ['<artifactId>aim-sdk</artifactId>', '<artifactId>aim-sdk-java</artifactId>', `org.opena2a:aim-sdk-java:${pom.version}`],
      [`<version>${pom.version}</version>`, '<version>0.0.1</version>', 'org.opena2a:aim-sdk:0.0.1'],
      [`\`org.opena2a:aim-sdk:${pom.version}\``, '`org.opena2a:aim-sdk:0.0.1`', 'org.opena2a:aim-sdk:0.0.1'],
    ];
    for (const [from, to, shown] of cases) {
      const page = altered(pages.javaReadme, from, to);
      const { unlisted } = compareWithList(judgePages({ ...pages, javaReadme: page }).findings, MEANT_DIFFERENCES);
      // A `<dependency>` block is reported at the line it opens on.
      const line = from.startsWith('<') ? lineOf(page, '<dependency>') : lineOf(page, to);
      expect(unlisted, from).toEqual([
        `${JAVA_README}:${line}: the dependency line shows ${shown}; ${POM} declares org.opena2a:aim-sdk:${pom.version}`,
      ]);
    }
  });

  it('fails a quick start that no longer shows a dependency line, and a version the build file does not declare', () => {
    const line = pages.javaReadme.split(/\r?\n/).find((l) => l.includes('`org.opena2a:aim-sdk`'))!;
    const without = altered(pages.javaReadme, line, 'Register an agent and protect a call:');
    expect(compareWithList(judgePages({ ...pages, javaReadme: without }).findings, MEANT_DIFFERENCES).unlisted).toEqual([
      `${JAVA_README}:${lineOf(without, '## Quick start')}: the "Quick start" section shows no dependency line; ` +
        `${POM} declares org.opena2a:aim-sdk:${pom.version}`,
    ]);

    const bumped = altered(pages.pomXml, `<version>${pom.version}</version>`, '<version>99.0.0</version>');
    const { unlisted } = compareWithList(judgePages({ ...pages, pomXml: bumped }).findings, MEANT_DIFFERENCES);
    expect(unlisted.length).toBeGreaterThan(0);
    for (const message of unlisted) expect(message).toMatch(/^sdk\/java\/README\.md:\d+: .*declares org\.opena2a:aim-sdk:99\.0\.0$/);
  });

  it('fails an altered class, method, agent name or capability in the Java quick start, with the file and the line', () => {
    const cases: [string, string, RegExp[]][] = [
      ['AIMClient.secure("my-first-agent")', 'AIMClient.secured("my-first-agent")', [
        /shows AIMClient\.secured\("my-first-agent"\), which the "Java" section of README\.md does not show/,
        /names AIMClient\.secured\(\), which sdk\/java\/src\/main\/java\/org\/opena2a\/aim\/client\/AIMClient\.java does not declare/,
      ]],
      ['AIMClient.secure("my-first-agent")', 'AimClient.secure("my-first-agent")', [
        /names AimClient, which no source file under sdk\/java\/src\/main\/java declares/,
      ]],
      ['AIMClient.secure("my-first-agent")', 'AIMClient.secure("my-agent")', [
        /shows AIMClient\.secure\("my-agent"\), which the "Java" section of README\.md does not show/,
      ]],
      ['agent.performAction("db:read"', 'agent.performActions("db:read"', [
        /shows AIMClient#performActions\("db:read", "users_table", <action>\)/,
        /names agent\.performActions\(\) on AIMClient, which .*AIMClient\.java does not declare/,
      ]],
      ['@SecureAction(capability = "db:read"', '@SecureAction(capability = "db:write"', [
        /shows @SecureAction\(capability="db:write", resource="users_table"\), which the "Java" section of README\.md does not show/,
      ]],
      ['@SecureAction(capability = "db:read"', '@SecureAction(capabilities = "db:read"', [
        /names the element capabilities of @SecureAction, which .*SecureAction\.java does not declare/,
      ]],
      ['riskLevel = RiskLevel.HIGH', 'riskLevel = RiskLevel.SEVERE', [
        /names the constant RiskLevel\.SEVERE, which sdk\/java\/src\/main\/java\/org\/opena2a\/aim\/client\/RiskLevel\.java does not declare/,
      ]],
    ];
    for (const [from, to, expected] of cases) {
      const page = altered(pages.javaReadme, from, to);
      const { unlisted } = compareWithList(judgePages({ ...pages, javaReadme: page }).findings, MEANT_DIFFERENCES);
      const at = `${JAVA_README}:${lineOf(page, to)}: `;
      for (const message of expected) {
        expect(unlisted.some((u) => u.startsWith(at) && message.test(u)), `${to}: ${message} at ${at} in\n${unlisted.join('\n')}`).toBe(true);
      }
    }
  });

  it('names the root README and its line when the root README is the page that differs', () => {
    const page = altered(pages.rootReadme, '@SecureAction(capability = "db:read"', '@SecuredAction(capability = "db:read"');
    const { unlisted } = compareWithList(judgePages({ ...pages, rootReadme: page }).findings, MEANT_DIFFERENCES);
    const line = lineOf(page, '@SecuredAction(');
    expect(unlisted).toContain(
      `${ROOT_README}:${line}: the snippet names SecuredAction, which no source file under ${JAVA_SRC_DIR} declares ` +
        '(and this test does not list as a name that is not the SDK\'s)',
    );
    // The quick start's annotation now has no counterpart on the root page, and is reported where it stands.
    expect(unlisted.some((u) => u.startsWith(`${JAVA_README}:`) && u.includes('@SecureAction(capability="db:read", resource="users_table")'))).toBe(true);

    const row = altered(pages.rootReadme, '`AIMClient.secure("name")`', '`AIMClient.protect("name")`');
    expect(compareWithList(judgePages({ ...pages, rootReadme: row }).findings, MEANT_DIFFERENCES).unlisted).toEqual([
      `${ROOT_README}:${lineOf(row, 'AIMClient.protect(')}: the snippet names AIMClient.protect(), ` +
        `which ${JAVA_SRC_DIR}/org/opena2a/aim/client/AIMClient.java does not declare`,
    ]);
  });

  it('fails a listed difference that is gone, and passes one that is listed', () => {
    // The direct call taken out of the quick start: its listing no longer matches a difference.
    const page = altered(pages.javaReadme, 'agent.performAction("db:read", "users_table", () ->', 'run(() ->');
    const { unlisted, stale } = compareWithList(judgePages({ ...pages, javaReadme: page }).findings, MEANT_DIFFERENCES);
    expect(unlisted).toEqual([]);
    expect(stale).toEqual([
      `${JAVA_README}: AIMClient#performAction("db:read", "users_table", <action>) is listed as a meant difference (call) and is no difference today`,
    ]);

    const one: Finding = { file: 'a.md', line: 3, kind: 'call', what: 'X.y()', message: 'the snippet shows X.y()' };
    expect(compareWithList([one], [])).toEqual({ unlisted: ['a.md:3: the snippet shows X.y()'], stale: [] });
    expect(compareWithList([one], [{ file: 'a.md', kind: 'call', what: 'X.y()', reason: 'meant' }])).toEqual({ unlisted: [], stale: [] });
    expect(compareWithList([one], [{ file: 'a.md', kind: 'name', what: 'X.y()', reason: 'another kind' }]).stale).toHaveLength(1);
  });
});
