// @vitest-environment node
import { describe, expect, it } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import ts from "typescript";

// A dashboard page opens on a closed network, and under a strict content security
// policy, only when it asks no other host for a font, script, style, image, frame or
// media file. This reads the web app's own source and fails for each such load that is
// not in LISTED. A plain link a person clicks (<a href>, <Link href>) is not a load.
//
// An address the source does not hold, such as <img src={user.picture}>, can name any
// host, so it counts as a load from RUN_TIME. The reader does not follow a spread
// ({...props}) or a value through a variable: src={LOGO_URL} counts as RUN_TIME too.
// API calls are not covered here; the page's connect-src policy limits those.
const root = join(__dirname, "..");

const RUN_TIME = "(known at run time)";
// next/font/google reads its stylesheet from this host while the build runs.
const FONT_SERVICE = "fonts.googleapis.com";

interface Load {
  file: string;
  line: number;
  kind: string;
  host: string;
}

interface Listed {
  file: string;
  host: string;
  reason: string;
}

// The loads the app is known to make. An entry covers each load of its file from its
// host; remove it with the last of them.
const LISTED: Listed[] = [
  {
    file: "components/admin/registration-request-card.tsx",
    host: RUN_TIME,
    reason: "Shows the profile picture address stored with a registration request, from whatever host it names.",
  },
];

// Left out: installed packages, dot folders (.next is one), the output folders at the
// top of the app, and tests, none of which a page is made from.
const OUTPUT_FOLDERS = new Set(["build", "coverage", "dist", "out", "playwright-report", "test-results", "tests"]);
const TEST_FILE = /\.(?:test|spec)\.[cm]?[jt]sx?$/;
const CODE = /\.[cm]?[jt]sx?$/;
const STYLES = /\.(?:css|scss|sass|less)$/;
const MARKUP = /\.(?:x?html?|svg)$/;
const NEXT_CONFIG = /^next\.config\.[cm]?[jt]s$/;

function sourceFiles(folder = root, out: string[] = []): string[] {
  for (const entry of readdirSync(folder)) {
    if (entry === "node_modules" || entry.startsWith(".")) continue;
    if (folder === root && OUTPUT_FOLDERS.has(entry)) continue;
    const path = join(folder, entry);
    if (statSync(path).isDirectory()) sourceFiles(path, out);
    else if ([CODE, STYLES, MARKUP].some((type) => type.test(entry)) && !TEST_FILE.test(entry)) out.push(relative(root, path));
  }
  return out;
}

// The host an address names, RUN_TIME when a ${...} stands where the host would be, and
// null for an address on the page's own host (a path, a data: or blob: URL).
function hostOf(address: string): string | null {
  const text = address.trim();
  if (text.startsWith("${")) return RUN_TIME;
  const host = /^(?:https?:)?\/\/([^/?#\s]+)/i.exec(text)?.[1];
  if (!host) return null;
  return host.includes("${") ? RUN_TIME : host.toLowerCase();
}

// src, srcset and poster load on any element; href and data on these.
const HREF_LOADS = new Set(["link", "image", "use", "feimage"]);
// <link> relations a browser does not fetch.
const UNFETCHED_RELATIONS = new Set(["alternate", "author", "canonical", "help", "license", "me", "next", "prev", "search"]);

function loadsFrom(tag: string, attribute: string, rel: string | null): boolean {
  const element = tag.toLowerCase();
  if (["src", "srcset", "poster"].includes(attribute)) return true;
  if (attribute === "data") return element === "object";
  // In a component, <Link> is next/link, which a person clicks; <link> is the element.
  if (!/^(?:xlink:?)?href$/.test(attribute) || tag === "Link" || !HREF_LOADS.has(element)) return false;
  return element !== "link" || rel === null || rel.toLowerCase().split(/\s+/).some((name) => !UNFETCHED_RELATIONS.has(name));
}

// The addresses an attribute's text holds: srcset carries several.
const addressesIn = (attribute: string, text: string): string[] => (attribute === "srcset" ? text.split(/,\s*/) : [text]);

type Found = { at: number; kind: string; host: string };

const blanked = (text: string, comment: RegExp): string => text.replace(comment, (match) => match.replace(/[^\n]/g, " "));

// The loads of CSS text: an @import, and a url() anywhere.
function cssLoads(css: string): Found[] {
  const text = blanked(css, /\/\*[\s\S]*?\*\//g);
  return [...text.matchAll(/(?:(@import)\s+(?:url\(\s*)?|url\(\s*)["']?([^\s"')]+)/gi)].flatMap((match) => {
    const host = hostOf(match[2]);
    return host ? [{ at: match.index, kind: match[1] ? "CSS @import" : "CSS url()", host }] : [];
  });
}

// The loads of HTML or SVG text, its styles included.
function markupLoads(markup: string): Found[] {
  const text = blanked(markup, /<!--[\s\S]*?-->/g);
  const found = cssLoads(text);
  for (const element of text.matchAll(/<([a-z][\w:-]*)((?:"[^"]*"|'[^']*'|[^"'>])*)>/gi)) {
    const attributes = [...element[2].matchAll(/([\w:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))/g)].map((match) => ({
      at: element.index + 1 + element[1].length + match.index,
      name: match[1].toLowerCase(),
      value: match[2] ?? match[3] ?? match[4],
    }));
    const rel = attributes.find(({ name }) => name === "rel")?.value ?? null;
    for (const { at, name, value } of attributes) {
      if (!loadsFrom(element[1].toLowerCase(), name, rel)) continue;
      for (const address of addressesIn(name, value)) {
        const host = hostOf(address);
        if (host) found.push({ at, kind: `<${element[1]} ${name}>`, host });
      }
    }
  }
  return found;
}

// The text of a string or template, with each ${...} of a template left as written.
function literalText(node: ts.Node, source: ts.SourceFile): string | null {
  if (ts.isStringLiteralLike(node)) return node.text;
  return ts.isTemplateExpression(node) ? node.getText(source).slice(1, -1) : null;
}

// The loads of a script or component: its elements and imports, an address assigned to
// .src, the page's icons, the CSS and HTML its strings hold, and, in the Next
// configuration, the hosts images and built files may come from.
function codeLoads(path: string, text: string): Found[] {
  const source = ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true);
  const found: Found[] = [];
  const add = (node: ts.Node, kind: string, host: string | null) => {
    if (host) found.push({ at: node.getStart(source), kind, host });
  };

  // A picture file the app imports is served by the app.
  const ownFiles = new Set(
    source.statements
      .filter(ts.isImportDeclaration)
      .filter(({ moduleSpecifier }) => /^(?:\.|@\/).*\.(?:avif|gif|ico|jpe?g|png|svg|webp)$/i.test((moduleSpecifier as ts.StringLiteral).text))
      .map(({ importClause }) => importClause?.name?.text),
  );

  // The hosts an expression can name: each branch of a choice, RUN_TIME when unreadable.
  const hostsOf = (node: ts.Expression, attribute = "src"): (string | null)[] => {
    if (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) || ts.isNonNullExpression(node)) return hostsOf(node.expression, attribute);
    if (ts.isConditionalExpression(node)) return [...hostsOf(node.whenTrue, attribute), ...hostsOf(node.whenFalse, attribute)];
    if (ts.isBinaryExpression(node)) {
      const operator = node.operatorToken.kind;
      if (operator === ts.SyntaxKind.AmpersandAmpersandToken) return hostsOf(node.right, attribute);
      if (operator === ts.SyntaxKind.BarBarToken || operator === ts.SyntaxKind.QuestionQuestionToken) {
        return [...hostsOf(node.left, attribute), ...hostsOf(node.right, attribute)];
      }
      if (operator === ts.SyntaxKind.PlusToken) return hostsOf(node.left, attribute);
    }
    if (ts.isIdentifier(node) && (node.text === "undefined" || ownFiles.has(node.text))) return [null];
    if (node.kind === ts.SyntaxKind.NullKeyword) return [null];
    const literal = literalText(node, source);
    return literal === null ? [RUN_TIME] : addressesIn(attribute, literal).map(hostOf);
  };

  const readElement = (element: ts.JsxOpeningLikeElement) => {
    const tag = element.tagName.getText(source);
    const attributes = element.attributes.properties.filter(ts.isJsxAttribute).map((node) => {
      const value = node.initializer && ts.isJsxExpression(node.initializer) ? node.initializer.expression : node.initializer;
      return { node, name: node.name.getText(source).toLowerCase(), value };
    });
    const relValue = attributes.find(({ name }) => name === "rel")?.value;
    const rel = relValue ? literalText(relValue, source) : null;
    for (const { node, name, value } of attributes) {
      if (!value || !loadsFrom(tag, name, rel)) continue;
      for (const host of hostsOf(value, name)) add(node, `<${tag} ${name}>`, host);
    }
  };

  const readModule = (specifier: ts.Node | undefined) => {
    if (!specifier || !ts.isStringLiteralLike(specifier)) return;
    const fontModule = /^@?next\/font\/google$/.test(specifier.text);
    add(specifier, fontModule ? "font import" : "import", fontModule ? FONT_SERVICE : hostOf(specifier.text));
  };

  const readImageHosts = (setting: string, value: ts.Expression) => {
    const entries = ts.isArrayLiteralExpression(value) ? value.elements : [value];
    for (const entry of entries) {
      let host: ts.Expression | undefined = entry;
      if (setting === "remotePatterns") {
        if (ts.isNewExpression(entry) && entry.arguments?.length) {
          for (const named of hostsOf(entry.arguments[0])) add(entry, "remote image host", named);
          continue;
        }
        host = ts.isObjectLiteralExpression(entry)
          ? entry.properties.filter(ts.isPropertyAssignment).find((property) => property.name.getText(source) === "hostname")?.initializer
          : undefined;
      }
      add(entry, "remote image host", (host && ts.isStringLiteralLike(host) && host.text) || RUN_TIME);
    }
  };

  const visit = (node: ts.Node): void => {
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) readElement(node);
    if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) readModule(node.moduleSpecifier);
    if (ts.isCallExpression(node) && (node.expression.kind === ts.SyntaxKind.ImportKeyword || node.expression.getText(source) === "require")) {
      readModule(node.arguments[0]);
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isPropertyAccessExpression(node.left) &&
      ["src", "srcset"].includes(node.left.name.text)
    ) {
      for (const host of hostsOf(node.right, node.left.name.text)) add(node, `.${node.left.name.text} =`, host);
    }
    if (ts.isPropertyAssignment(node)) {
      const name = node.name.getText(source);
      if (name === "icons") {
        const readIcons = (child: ts.Node): void => {
          const literal = literalText(child, source);
          if (literal !== null) add(child, "page icon", hostOf(literal));
          else ts.forEachChild(child, readIcons);
        };
        readIcons(node.initializer);
      }
      if (NEXT_CONFIG.test(path)) {
        if (name === "domains" || name === "remotePatterns") readImageHosts(name, node.initializer);
        if (name === "assetPrefix") for (const host of hostsOf(node.initializer)) add(node, "assetPrefix", host);
      }
    }
    if (ts.isStringLiteralLike(node) || ts.isTemplateExpression(node)) {
      const start = node.getStart(source);
      // An escaped quote is read as a quote; the space keeps each position.
      const written = node.getText(source).replace(/\\(["'`])/g, " $1");
      for (const load of markupLoads(written)) found.push({ ...load, at: start + load.at });
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return found;
}

// The loads of one file, in line order, each once.
function loadsOf(file: string, text: string): Load[] {
  const found = CODE.test(file) ? codeLoads(file, text) : STYLES.test(file) ? cssLoads(text) : markupLoads(text);
  const loads = found
    .sort((a, b) => a.at - b.at)
    .map(({ at, kind, host }) => ({ file, line: text.slice(0, at).split("\n").length, kind, host }));
  return [...new Map(loads.map((load) => [describeLoad(load), load])).values()];
}

const describeLoad = ({ file, line, kind, host }: Load): string => `${file}:${line}: ${kind} from ${host}`;

const covers = (entry: Listed, load: Load): boolean => entry.file === load.file && entry.host === load.host;

const unlisted = (loads: Load[], listed: Listed[]): string[] =>
  loads.filter((load) => !listed.some((entry) => covers(entry, load))).map(describeLoad);

const stale = (loads: Load[], listed: Listed[]): string[] =>
  listed.filter((entry) => !loads.some((load) => covers(entry, load))).map(({ file, host }) => `${file}: ${host}`);

const planted = (file: string, ...lines: string[]): string[] => loadsOf(file, lines.join("\n")).map(describeLoad);

describe("loads from another host", () => {
  it("are found in a planted import from a font service", () => {
    expect(planted("app/a.tsx", 'import "./own.css";', 'import { Inter } from "next/font/google";')).toEqual([
      "app/a.tsx:2: font import from fonts.googleapis.com",
    ]);
    expect(planted("app/a.tsx", 'import localFont from "next/font/local";', '// from "next/font/google"')).toEqual([]);
  });

  it.each([
    ['<script src="https://cdn.example.com/a.js" />', "<script src>"],
    ['<Script src={"https://cdn.example.com/a.js"} />', "<Script src>"],
    ['<link rel="stylesheet" href="https://cdn.example.com/a.css" />', "<link href>"],
    ['<img src="http://cdn.example.com/a.png" />', "<img src>"],
    ['<img src={dark ? "/aim-mark.png" : "//cdn.example.com/a.png"} />', "<img src>"],
    ['<img srcSet="/a.png 1x, https://cdn.example.com/b.png 2x" />', "<img srcset>"],
    ["<Image src={`https://cdn.example.com/${name}.png`} />", "<Image src>"],
    ['<iframe src="https://cdn.example.com/" />', "<iframe src>"],
    ['<video poster="https://cdn.example.com/a.png" />', "<video poster>"],
    ['<audio src="https://cdn.example.com/a.mp3" />', "<audio src>"],
    ['<source src="https://cdn.example.com/a.mp4" />', "<source src>"],
  ])("are found in a planted element: %s", (element, kind) => {
    expect(planted("app/a.tsx", "export const a = (", `  ${element}`, ");")).toEqual([`app/a.tsx:2: ${kind} from cdn.example.com`]);
  });

  it("are found in planted static HTML, and not in a comment of it", () => {
    expect(
      planted(
        "public/a.html",
        '<link rel="canonical" href="https://aim.example.com/">',
        '<link rel="stylesheet" href="https://cdn.example.com/a.css">',
        "<script async src='https://cdn.example.com/a.js'></script>",
        '<!-- <img src="https://cdn.example.com/a.png"> -->',
        '<p style="background: url(https://img.example.com/a.png)">',
      ),
    ).toEqual([
      "public/a.html:2: <link href> from cdn.example.com",
      "public/a.html:3: <script src> from cdn.example.com",
      "public/a.html:5: CSS url() from img.example.com",
    ]);
  });

  it("are found in a planted CSS @import and url(), and not in a comment or a file of the app", () => {
    expect(
      planted(
        "app/a.css",
        '@import url("https://fonts.example.com/inter.css");',
        "@import 'https://cdn.example.com/a.css';",
        "/* url(https://cdn.example.com/a.png) */",
        '.a { background: url("./a.png"), url(data:image/png;base64,AA), url(#grid); }',
        ".b { background: url(https://cdn.example.com/a.png); }",
      ),
    ).toEqual([
      "app/a.css:1: CSS @import from fonts.example.com",
      "app/a.css:2: CSS @import from cdn.example.com",
      "app/a.css:5: CSS url() from cdn.example.com",
    ]);
  });

  it("are found in the planted strings, icons and assignments of a component", () => {
    expect(
      planted(
        "app/a.tsx",
        "const a = { backgroundImage: 'url(\"https://cdn.example.com/a.png\")' };",
        "const b = `<p>",
        '  <img src="https://cdn.example.com/b.png">`;',
        'const c = "<img src=\\"https://cdn.example.com/b.png\\">";',
        'script.src = "https://cdn.example.com/c.js";',
        'export const metadata = { icons: { icon: "https://cdn.example.com/d.svg", apple: "/icon.png" } };',
      ),
    ).toEqual([
      "app/a.tsx:1: CSS url() from cdn.example.com",
      "app/a.tsx:3: <img src> from cdn.example.com",
      "app/a.tsx:4: <img src> from cdn.example.com",
      "app/a.tsx:5: .src = from cdn.example.com",
      "app/a.tsx:6: page icon from cdn.example.com",
    ]);
  });

  it("are found in a planted remote image host of the Next configuration", () => {
    expect(
      planted(
        "next.config.ts",
        "export default {",
        '  assetPrefix: "https://cdn.example.com",',
        "  images: {",
        '    domains: ["a.example.com"],',
        "    remotePatterns: [",
        '      { protocol: "https", hostname: "**.example.com" },',
        '      new URL("https://b.example.com/**"),',
        "    ],",
        '    localPatterns: [{ pathname: "/a/**" }],',
        "  },",
        "};",
      ),
    ).toEqual([
      "next.config.ts:2: assetPrefix from cdn.example.com",
      "next.config.ts:4: remote image host from a.example.com",
      "next.config.ts:6: remote image host from **.example.com",
      "next.config.ts:7: remote image host from b.example.com",
    ]);
  });

  it("are found where the planted address is known at run time, and not for a path or a file of the app", () => {
    expect(
      planted(
        "app/a.tsx",
        'import logo from "./logo.png";',
        "export const a = [",
        "  <img src={user.picture} />,",
        "  <img src={`https://${host}/a.png`} />,",
        "  <img src={`/pictures/${id}`} />,",
        "  <img src={logo} />,",
        "];",
      ),
    ).toEqual([`app/a.tsx:3: <img src> from ${RUN_TIME}`, `app/a.tsx:4: <img src> from ${RUN_TIME}`]);
  });

  it("are not reported for a planted plain link", () => {
    expect(
      planted(
        "app/a.tsx",
        "export const a = [",
        '  <a href="https://docs.example.com/">Documentation</a>,',
        '  <Link href="https://docs.example.com/">Documentation</Link>,',
        '  <input placeholder="https://docs.example.com/" />,',
        "];",
      ),
    ).toEqual([]);
    expect(planted("public/a.html", '<a href="https://docs.example.com/">Documentation</a>')).toEqual([]);
  });

  it("fail when a planted list lacks the load or names one that is gone", () => {
    const loads = loadsOf("app/a.tsx", 'export const a = <img src="https://cdn.example.com/a.png" />;');
    const entry = { file: "app/a.tsx", host: "cdn.example.com", reason: "Planted." };
    const gone = { ...entry, host: "old.example.com" };

    expect([unlisted(loads, [entry]), stale(loads, [entry])]).toEqual([[], []]);
    expect(unlisted(loads, [gone])).toEqual(["app/a.tsx:1: <img src> from cdn.example.com"]);
    expect(stale(loads, [entry, gone])).toEqual(["app/a.tsx: old.example.com"]);
  });
});

describe("the web app", () => {
  const files = sourceFiles();
  const loads = files.flatMap((file) => loadsOf(file, readFileSync(join(root, file), "utf8")));

  it("is read whole: pages, components, styles, static files and the Next configuration", () => {
    expect(files).toEqual(
      expect.arrayContaining([
        "app/layout.tsx",
        "app/globals.css",
        "app/fonts/inter.css",
        "components/sidebar.tsx",
        "public/opena2a-logo.svg",
        "next.config.ts",
      ]),
    );
    expect(files.filter((file) => /(?:^|\/)(?:node_modules|\.next)\//.test(file) || TEST_FILE.test(file))).toEqual([]);
  });

  it("loads nothing from another host but what LISTED names", () => {
    expect(unlisted(loads, LISTED), "serve the file from the app, or add it to LISTED with a reason").toEqual([]);
  });

  it("still makes each load LISTED names, each with a one-line reason", () => {
    expect(stale(loads, LISTED), "remove the entry from LISTED").toEqual([]);
    expect(LISTED.filter(({ reason }) => !/^\S.*$/.test(reason))).toEqual([]);
  });
});
