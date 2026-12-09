import { describe, it, expect } from 'vitest';
import { execFileSync } from 'child_process';
import { existsSync, readdirSync, readFileSync, statSync } from 'fs';
import { join } from 'path';

/**
 * Every class the documents' Java code blocks import from the Java SDK exists
 * in its source. This is the Java counterpart of docs-python-imports.test.ts
 * and docs-typescript-imports.test.ts; nothing in the repository's check
 * builds Java, so the imports are resolved statically against
 * sdk/java/src/main/java.
 *
 * Read: README.md and every tracked Markdown file under docs/, sdk/java/ and
 * examples/ (vendored and build folders left out). In each fenced block tagged
 * java, every `import [static] org.opena2a.aim...;` is collected with its file
 * and line, and checked:
 *
 *   - class import: the class's .java file exists, or, for a nested class, the
 *     outer class's file declares that nested name;
 *   - static import: the class's file declares the member (or nested class);
 *   - wildcard import: the package folder holds at least one .java file (for a
 *     static wildcard, the class's file must exist).
 *
 * KNOWN_GAPS lists the imports that failed when this test was added. An
 * unlisted failure fails the test, and so does a listed gap that no longer is
 * one, so the list only shrinks. The test also fails if it finds no import.
 */

interface Gap {
  file: string;
  line: number;
  name: string;
}

/** Imports that do not resolve today; remove an entry when its document is mended. */
const KNOWN_GAPS: readonly Gap[] = [
  // When this test was added all 37 imports resolved, so the list is empty.
];

const REPO_ROOT = join(__dirname, '..', '..', '..');
const JAVA_SRC = join(REPO_ROOT, 'sdk', 'java', 'src', 'main', 'java');
const ROOT_PACKAGE = 'org.opena2a.aim';
const WALK_FILES = new Set(['README.md']);
const WALK_DIRS = ['docs/', 'sdk/java/', 'examples/'];
const LEFT_OUT_SEGMENTS = new Set([
  'node_modules', 'dist', 'build', 'out', 'target', '.next', 'coverage',
  'vendor', 'vendored', 'third_party', 'third-party', '.venv', 'venv', '.gradle',
]);

interface JavaImport {
  file: string;
  line: number;
  name: string;
  isStatic: boolean;
}

function trackedMarkdown(): string[] {
  return execFileSync('git', ['ls-files', '-z', '--cached', '--', '*.md'], {
    cwd: REPO_ROOT,
    maxBuffer: 256 * 1024 * 1024,
  })
    .toString('utf8')
    .split('\0')
    .filter((p) => p.length > 0)
    .filter((p) => WALK_FILES.has(p) || WALK_DIRS.some((d) => p.startsWith(d)))
    .filter((p) => !p.split('/').some((s) => LEFT_OUT_SEGMENTS.has(s)))
    .filter((p) => existsSync(join(REPO_ROOT, p)))
    .sort();
}

/** The imports of the SDK in the java-tagged fenced blocks of a document. */
function javaImports(file: string, markdown: string): JavaImport[] {
  const out: JavaImport[] = [];
  const lines = markdown.split(/\r?\n/);
  let open: { char: string; length: number; java: boolean } | null = null;
  lines.forEach((text, i) => {
    const fence = text.match(/^\s*(`{3,}|~{3,})\s*([^\s`{]*)/);
    if (open) {
      if (fence && fence[1][0] === open.char && fence[1].length >= open.length && fence[2] === '') {
        open = null;
        return;
      }
      if (!open.java) return;
      const m = text.match(/^\s*import\s+(static\s+)?([\w.]+(?:\.\*)?)\s*;/);
      if (m && (m[2] === ROOT_PACKAGE || m[2].startsWith(ROOT_PACKAGE + '.'))) {
        out.push({ file, line: i + 1, name: m[2], isStatic: !!m[1] });
      }
    } else if (fence) {
      open = { char: fence[1][0], length: fence[1].length, java: fence[2].toLowerCase() === 'java' };
    }
  });
  return out;
}

function stripComments(src: string): string {
  return src.replace(/\/\*[\s\S]*?\*\//g, ' ').replace(/\/\/[^\n]*/g, ' ');
}

const sourceCache = new Map<string, string | null>();
function source(path: string): string | null {
  if (!sourceCache.has(path)) {
    sourceCache.set(path, existsSync(path) && statSync(path).isFile() ? stripComments(readFileSync(path, 'utf8')) : null);
  }
  return sourceCache.get(path)!;
}

function packageHasJava(dir: string): boolean {
  if (!existsSync(dir) || !statSync(dir).isDirectory()) return false;
  return readdirSync(dir).some((f) => f.endsWith('.java'));
}

function declaresType(src: string, name: string): boolean {
  return new RegExp(`\\b(class|interface|enum|record|@interface)\\s+${name}\\b`).test(src);
}

function declaresMember(src: string, name: string): boolean {
  if (declaresType(src, name)) return true;
  // a field, a method, or an enum constant
  return new RegExp(`\\b${name}\\s*(\\(|=|;|,|\\{|$)`, 'm').test(src);
}

/** Whether the import resolves against the Java source. */
function resolves(imp: JavaImport, root: string = JAVA_SRC): boolean {
  const parts = imp.name.split('.');
  const wildcard = parts[parts.length - 1] === '*';
  if (wildcard) parts.pop();
  // The first segment from which a file exists: package = parts[0..k), class = parts[k].
  for (let k = parts.length - 1; k >= 0; k--) {
    const src = source(join(root, ...parts.slice(0, k), parts[k] + '.java'));
    if (src === null) continue;
    let rest = parts.slice(k + 1);
    if (wildcard) {
      // Outer.Nested.* or static Outer.*: every named nested class must be declared.
      return rest.every((n) => declaresType(src, n));
    }
    if (imp.isStatic) {
      if (rest.length === 0) return false;
      const member = rest.pop()!;
      return rest.every((n) => declaresType(src, n)) && declaresMember(src, member);
    }
    return rest.every((n) => declaresType(src, n));
  }
  // No class file on the path: only a plain wildcard over a package folder can resolve.
  return wildcard && !imp.isStatic && packageHasJava(join(root, ...parts));
}

const describeImport = (i: { file: string; line: number; name: string }) => `${i.file}:${i.line} ${i.name}`;
const keyOf = (i: { file: string; line: number; name: string }) => `${i.file}\0${i.line}\0${i.name}`;

function check(found: JavaImport[], gaps: readonly Gap[], root: string = JAVA_SRC) {
  const listed = new Set(gaps.map(keyOf));
  const broken = found.filter((i) => !resolves(i, root));
  const brokenKeys = new Set(broken.map(keyOf));
  const foundKeys = new Set(found.map(keyOf));
  return {
    unlisted: broken.filter((i) => !listed.has(keyOf(i))).map(describeImport),
    stale: gaps.filter((g) => !brokenKeys.has(keyOf(g))).map((g) => describeImport(g) + (foundKeys.has(keyOf(g)) ? ' (now resolves)' : ' (no longer in the document)')),
  };
}

describe('Java imports in the documents', () => {
  const found = trackedMarkdown().flatMap((f) => javaImports(f, readFileSync(join(REPO_ROOT, f), 'utf8')));

  it('finds Java imports of the SDK and a Java source folder to check them against', () => {
    expect(existsSync(JAVA_SRC)).toBe(true);
    expect(found.length).toBeGreaterThan(0);
  });

  it('resolves every import, apart from the listed gaps', () => {
    expect(check(found, KNOWN_GAPS).unlisted).toEqual([]);
  });

  it('lists no gap that is no longer one', () => {
    expect(check(found, KNOWN_GAPS).stale).toEqual([]);
  });

  it('resolves class, nested, static and wildcard imports as described', () => {
    const imp = (name: string, isStatic = false): JavaImport => ({ file: 'x.md', line: 1, name, isStatic });
    expect(resolves(imp('org.opena2a.aim.client.AIMClient'))).toBe(true);
    expect(resolves(imp('org.opena2a.aim.client.NoSuchClass'))).toBe(false);
    expect(resolves(imp('org.opena2a.aim.client.*'))).toBe(true);
    expect(resolves(imp('org.opena2a.aim.nosuchpkg.*'))).toBe(false);
    expect(resolves(imp('org.opena2a.aim.client.AIMClient.NoSuchNested'))).toBe(false);
    expect(resolves(imp('org.opena2a.aim.client.AIMClient.noSuchMember', true))).toBe(false);
  });

  it('reads only java-tagged fences', () => {
    const md = ['```java', 'import org.opena2a.aim.a.B;', 'import static org.opena2a.aim.a.B.c;', '```', '```python', 'import org.opena2a.aim.a.D;', '```'].join('\n');
    expect(javaImports('d.md', md).map((i) => [i.line, i.name, i.isStatic])).toEqual([
      [2, 'org.opena2a.aim.a.B', false],
      [3, 'org.opena2a.aim.a.B.c', true],
    ]);
  });

  it('fails an unlisted gap and a stale listing', () => {
    const one = [{ file: 'x.md', line: 1, name: 'org.opena2a.aim.client.Nope', isStatic: false }];
    expect(check(one, []).unlisted).toHaveLength(1);
    expect(check(one, [{ file: 'x.md', line: 1, name: 'org.opena2a.aim.client.Nope' }])).toEqual({ unlisted: [], stale: [] });
    const fine = [{ file: 'x.md', line: 1, name: 'org.opena2a.aim.client.AIMClient', isStatic: false }];
    expect(check(fine, [{ file: 'x.md', line: 1, name: 'org.opena2a.aim.client.AIMClient' }]).stale).toHaveLength(1);
  });
});
