"""
A dashboard page the SDKs' or the backend's own text sends a person to is a page
the web app has.

A message, a mail or a redirect can send a person to a page of the dashboard. When
that page is moved or renamed they land on a 404, and nothing else in the source
notices. These tests collect those paths and look each one up in apps/web.

What is read: the files git tracks as Python under sdk/python, TypeScript under
sdk/typescript/src, Java under sdk/java/src/main, and Go and mail templates under
apps/backend. Tests, their data and the stand-in servers they use are not read.

The rule that finds a path. Only string literals and templates count: comments and
Python docstrings are not text a person is sent. A literal is read together with what
it is joined to (`+`, an f-string or template literal, a `%s` and its argument), and a
value put into it stands as {}. A constant of the same file that holds a path is read
where it is joined. A path in that text is a dashboard path when one of these is true:

  1. its first segment is `dashboard`, whatever address it is joined to
     ("/dashboard/mcp", f"{AIM_URL}/dashboard/agents");
  2. it is joined to the dashboard's base address: an expression with `dashboard` or
     `frontend` in a name (dashboardUrl + "/settings", {{.DashboardURL}}/auth/login), a
     name listed in OTHER_BASE_NAMES, or an origin in DASHBOARD_ORIGINS. An href that
     holds the base address alone is the path /;
  3. it is the target of a redirect call or of a Location header;
  4. the text calls it a page ("the dashboard's /device page", "page /device").

Left out: paths under /api/, the route a Go router call registers (admin.Get(
"/dashboard/stats", ...)), and an absolute address on any other host. The query string
and the fragment are dropped. Not seen: a page named by its menu ("Settings -> SDK
Downloads"), a path that is not under /dashboard and is joined to a base address whose
name does not say so, and a constant that is not under /dashboard and is joined in
another file than its own.

A path resolves when a page file under apps/web/app has a matching route, as the
Next.js app router matches it (a (group) adds nothing, [id] takes one segment, [...x]
one or more, [[...x]] any number), or when a redirect or rewrite matches it that
apps/web/next.config.ts or apps/web/lib/redirects.ts writes as a source and a
destination; a destination inside the web app has to resolve too. A {} segment matches
only a dynamic segment. The web app has no middleware; should it get one that redirects,
this file has to learn to read it. A route handler (route.ts) is not a page.

KNOWN_GAPS lists the paths that resolve to nothing and are still to be mended.
Everything here runs offline and reads only files in this repository.
"""

import ast
import re
import subprocess
from pathlib import Path, PurePosixPath
from typing import List, NamedTuple, Tuple

REPO_ROOT = Path(__file__).resolve().parents[3]

# (source file, path, one sentence) for each path that resolves to no page. An entry
# whose path is mended or gone fails the test: remove it.
KNOWN_GAPS = [
    (
        "apps/backend/internal/application/compliance_service.go",
        "/dashboard/monitoring",
        "Two compliance checks (audit logging and PHI access logging) give this page as their action URL, "
        "and the web app has no monitoring page.",
    ),
    (
        "sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java",
        "/settings/sdk",
        "The demo agent prints this address for a fresh SDK when registration fails, and the web app has no "
        "settings pages; the SDK download is at /dashboard/sdk.",
    ),
]

# source root: the suffixes read under it
SOURCES = {
    "sdk/python": {".py"},
    "sdk/typescript/src": {".ts", ".tsx"},
    "sdk/java/src/main": {".java"},
    "apps/backend": {".go", ".html", ".tmpl", ".gohtml", ".txt"},
}
SKIPPED_FOLDERS = {"test", "tests", "__tests__", "testdata", "testutil", "fixtures", "node_modules", "vendor"}
TEST_PACKAGE = re.compile(r"^apps/backend/(?:.*/)?[a-z]+test/")  # Go's name for a stand-in server tests use: oidctest
TEST_FILE = re.compile(r"^test_.*\.py$|^conftest\.py$|_test\.(?:py|go)$|\.(?:test|spec)\.tsx?$")

DASHBOARD_ORIGINS = {"aim.opena2a.org", "localhost:3000", "127.0.0.1:3000"}
BASE_NAME = re.compile(r"dashboard|frontend", re.IGNORECASE)
# A source with none of these has no path the rule finds, and is not taken apart.
MAY_HOLD_A_PATH = re.compile(
    r"dashboard|frontend|redirect|\.To\(|\bLocation\b|\bpage\b|" + "|".join(map(re.escape, DASHBOARD_ORIGINS)),
    re.IGNORECASE,
)
# The names that hold the dashboard's base address without saying so, by source file.
OTHER_BASE_NAMES = {
    # cmd/server/main.go passes FRONTEND_URL, under which the web app serves /device.
    "apps/backend/internal/application/device_auth_service.go": {"baseURL"},
}

ROUTER_CALLS = {"Get", "Post", "Put", "Patch", "Delete", "Head", "Options", "All", "Use", "Group", "Handle", "HandleFunc"}
REDIRECT_CALLS = {"Redirect", "redirect", "To", "sendRedirect", "RedirectResponse"}

WEB = "apps/web"
WEB_CONFIG = (f"{WEB}/next.config.ts", f"{WEB}/lib/redirects.ts")
PAGE_FILE = re.compile(r"page\.(?:tsx|ts|jsx|js)")


# --- The text of a source file -----------------------------------------------------
#
# Each reader below returns the texts a file's literals make. An expression joined into
# a text stands in it as START + the names in the expression + END.

START, END = "\x01", "\x02"
VALUE = f"{START}[^{END}]*{END}"
REDIRECT_TARGET = f"{START}dashboard{END}"  # put before a redirect's target, as its base address


def _value(names):
    return START + " ".join(re.findall(r"\w+", names)) + END


def _filled(text, values):
    """`text` with each printf verb replaced by the value of its argument."""
    values = iter(values)

    def fill(verb):
        if verb[0] in ("%%", "%n"):
            return "%" if verb[0] == "%%" else "\n"
        return next(values, _value(""))

    return re.sub(r"%(?:%|[-+# 0-9.]*[a-zA-Z])", fill, text)


def _is_redirect(callee, first_text):
    return callee in REDIRECT_CALLS or first_text == "Location"


def python_texts(source):
    tree = ast.parse(source)
    constants = {
        target.id: node.value.value
        for node in ast.walk(tree) if isinstance(node, ast.Assign)
        for target in node.targets
        if isinstance(target, ast.Name) and isinstance(node.value, ast.Constant)
        and isinstance(node.value.value, str) and node.value.value.startswith("/")
    }
    texts = []

    def is_text(node):
        return isinstance(node, ast.JoinedStr) or (isinstance(node, ast.Constant) and isinstance(node.value, str))

    def is_join(node):
        return isinstance(node, ast.BinOp) and isinstance(node.op, ast.Add)

    def is_printf(node):
        return isinstance(node, ast.BinOp) and isinstance(node.op, ast.Mod) and is_text(node.left)

    def render(node):
        if isinstance(node, ast.Constant) and isinstance(node.value, str):
            return node.value
        if isinstance(node, ast.JoinedStr):
            return "".join(render(part) for part in node.values)
        if isinstance(node, ast.FormattedValue):
            return render(node.value)
        if is_join(node):
            return render(node.left) + render(node.right)
        if is_printf(node):
            values = node.right.elts if isinstance(node.right, ast.Tuple) else [node.right]
            return _filled(render(node.left), [render(value) for value in values])
        if isinstance(node, ast.Name) and node.id in constants:
            return constants[node.id]
        names = [getattr(part, "id", None) or getattr(part, "attr", None) for part in ast.walk(node)]
        return _value(" ".join(name for name in names if isinstance(name, str)))

    def visit(node, joined=False):
        """Emit the text of each outermost literal or join, then of those inside its expressions."""
        if isinstance(node, ast.Expr) and isinstance(node.value, ast.Constant):
            return  # a docstring
        joins = is_text(node) or is_join(node) or is_printf(node)
        if joins and not joined:
            texts.append(render(node))
        if isinstance(node, ast.Call) and node.args:
            callee = getattr(node.func, "attr", None) or getattr(node.func, "id", None)
            if _is_redirect(callee, render(node.args[0])):
                texts.extend(REDIRECT_TARGET + render(arg) for arg in node.args)
        for child in ast.iter_child_nodes(node):
            visit(child, joined=joins)

    visit(tree)
    return texts


class Token(NamedTuple):
    kind: str           # "text", "name", "mark" or "group"
    text: str           # of a group: its opening bracket
    inside: tuple = ()  # the tokens of a group, or of the values in a template literal


ESCAPES = {"n": "\n", "r": "\n", "t": "\t", "b": " ", "f": " ", "0": " ", "\n": ""}
BEFORE_A_REGEX = set("(,=:[!&|?{};+")


def _unescaped(text):
    def char(escape):
        return chr(int(escape[1][1:], 16)) if len(escape[1]) == 5 else ESCAPES.get(escape[1], escape[1])

    return re.sub(r"\\(u[0-9a-fA-F]{4}|[\s\S])", char, text)


def tokens_of(source, suffix):
    """The tokens of a Go, TypeScript or Java source, without its comments, brackets nested."""
    position, size = 0, len(source)

    def literal(quote, raw):
        """The text from `position` up to the closing `quote`, and the values in it."""
        nonlocal position
        parts, values, start = [], [], position
        while position < size and not source.startswith(quote, position):
            if source[position] == "\\" and not raw:
                position += 2
            elif quote == "`" and not raw and source.startswith("${", position):
                parts.append(_unescaped(source[start:position]))
                position += 2
                value = Token("group", "(", group("}"))
                parts.append(_value(_names([value])))
                values.append(value)
                start = position
            else:
                position += 1
        parts.append(source[start:position] if raw else _unescaped(source[start:position]))
        position += len(quote)
        return Token("text", "".join(parts), tuple(values))

    def group(closing):
        nonlocal position
        found = []
        while position < size:
            char = source[position]
            if source.startswith("//", position):
                end = source.find("\n", position)
                position = size if end < 0 else end
            elif source.startswith("/*", position):
                end = source.find("*/", position + 2)
                position = size if end < 0 else end + 2
            elif suffix == ".java" and source.startswith('"""', position):
                position += 3
                found.append(literal('"""', raw=False))
            elif char in "\"'`":
                position += 1
                found.append(literal(char, raw=char == "`" and suffix == ".go"))
            elif char == "/" and suffix in (".ts", ".tsx") and (
                not found or found[-1].text in BEFORE_A_REGEX | {"return"} and found[-1].kind in ("mark", "name")
            ):
                regex = re.compile(r"/(?:\\.|\[(?:\\.|[^\]\\\n])*\]|[^/\\\[\n])+/\w*").match(source, position)
                position = regex.end() if regex else position + 1
                found.append(Token("name", "regex"))
            elif char.isalnum() or char in "_$":
                name = re.compile(r"[\w$]+").match(source, position)
                position = name.end()
                found.append(Token("name", name[0]))
            elif char in "([{":
                position += 1
                found.append(Token("group", char, group({"(": ")", "[": "]", "{": "}"}[char])))
            else:
                position += 1
                if char == closing:
                    break
                if not char.isspace():
                    found.append(Token("mark", char))
        return tuple(found)

    return group(None)


def _names(tokens):
    return " ".join(token.text if token.kind == "name" else _names(token.inside) for token in tokens if token.kind != "mark")


def _arguments(tokens):
    arguments = [[]]
    for token in tokens:
        if token == Token("mark", ","):
            arguments.append([])
        else:
            arguments[-1].append(token)
    return [tuple(argument) for argument in arguments if argument]


def _path_constants(tokens):
    """{name: path} for each `name = "/path"`, `name := "/path"` and `name string = "/path"`."""
    constants = {}
    for index, token in enumerate(tokens):
        constants.update(_path_constants(token.inside))
        if token.kind != "text" or not token.text.startswith("/") or tokens[index + 1:index + 2] == (Token("mark", "+"),):
            continue
        before = list(tokens[max(0, index - 4):index])
        if before and before.pop().text == "=":
            if before and before[-1].text == ":":
                before.pop()
            for name in reversed(before):
                if name.kind == "name":
                    constants[name.text] = token.text
                elif name.text != ":":
                    break
    return constants


def brace_texts(source, suffix):
    tokens = tokens_of(source, suffix)
    constants = _path_constants(tokens)
    texts = []

    def call(callee, group):
        """Emit the texts of a call's arguments. Returns its first text, with its verbs filled."""
        arguments = _arguments(group.inside)
        values = [rendered(argument) for argument in arguments]
        first = next((k for k, argument in enumerate(arguments) if any(t.kind == "text" for t in argument)), None)
        filled = None if first is None else _filled(values[first], values[first + 1:])
        if suffix == ".go" and callee in ROUTER_CALLS and values and values[0].startswith("/"):
            arguments = arguments[1:]
        elif filled is not None and len(values) > first + 1:
            texts.append(filled)
        if _is_redirect(callee, values[0] if values else ""):
            texts.extend(REDIRECT_TARGET + value for value in values)
        for argument in arguments:
            walk(argument)
        return filled

    def operand(tokens, index, emit):
        """(text, index after it) of the operand that starts at `index`, or None."""
        token = tokens[index] if index < len(tokens) else None
        if token is None or token.kind == "mark" or (token.kind == "group" and token.text != "("):
            return None
        names, text, called, last = [_names([token])], None, False, token.text
        if token.kind == "text":
            text = token.text
        if emit:
            walk(token.inside)
        index += 1
        while index < len(tokens):
            following = tokens[index]
            if following.kind == "group" and following.text in "([" and token.kind != "text" or (
                following.kind == "group" and following.text == "(" and last == "formatted"
            ):
                names.append(_names([following]))
                if following.text == "(":
                    filled = call(last, following) if emit else _first_filled(following)
                    if last == "formatted" and text is not None:
                        text = _filled(text, [rendered(argument) for argument in _arguments(following.inside)])
                    elif last in ("Sprintf", "format") and filled is not None:
                        text = filled
                elif emit:
                    walk(following.inside)
                called = True
                index += 1
            elif following.text in (".", "?", "!") and following.kind == "mark":
                ahead = index + 1
                while ahead < len(tokens) and tokens[ahead] == Token("mark", "."):
                    ahead += 1
                is_member = ahead > index + 1 or following.text == "."
                if not is_member or ahead >= len(tokens) or tokens[ahead].kind != "name":
                    break
                last = tokens[ahead].text
                if token.kind == "text" and last != "formatted":
                    break
                names.append(last)
                index = ahead + 1
            else:
                break
        if text is None:
            text = constants.get(last) if token.kind == "name" and not called else None
        return (_value(" ".join(names)) if text is None else text), index

    def _first_filled(group):
        values = [(argument, rendered(argument)) for argument in _arguments(group.inside)]
        for k, (argument, value) in enumerate(values):
            if any(t.kind == "text" for t in argument):
                return _filled(value, [later for _, later in values[k + 1:]])
        return None

    def chain(tokens, index, emit):
        """The text of `a + b + ...` from `index`, or None when no operand starts there."""
        found = operand(tokens, index, emit)
        if found is None:
            return None
        text, index = found
        while index < len(tokens) and tokens[index] == Token("mark", "+"):
            found = operand(tokens, index + 1, emit)
            if found is None:
                break
            text, index = text + found[0], found[1]
        return text, index

    def rendered(tokens):
        """The text of a whole argument: its value, unless it is one chain of operands."""
        found = chain(tokens, 0, emit=False)
        return found[0] if found and found[1] == len(tokens) else _value(_names(tokens))

    def walk(tokens):
        index = 0
        while index < len(tokens):
            found = chain(tokens, index, emit=True)
            if found:
                texts.append(found[0])
                index = found[1]
            else:
                walk(tokens[index].inside)
                index += 1

    walk(tokens)
    return texts


def texts_of(source, suffix):
    source = source.replace(START, "").replace(END, "")
    if suffix == ".py":
        return python_texts(source)
    if suffix in (".go", ".ts", ".tsx", ".java"):
        return brace_texts(source, suffix)
    return [re.sub(r"<!--.*?-->|\{\{-?\s*/\*.*?\*/\s*-?\}\}", "", source, flags=re.DOTALL)]


# --- The dashboard paths in a text --------------------------------------------------

SEGMENT = rf"(?:(?:[\w.~%@-]|{VALUE})+|\{{[^{{}}\s/]*\}}|<[\w -]+>|:\w+)"
PATH = re.compile(
    rf"(?:(?P<url>https?://(?:[^/\s\"'`<>?#{START}]|{VALUE})*)|(?<!/)(?P<base>{VALUE})|(?<![\w/.~}})>{END}-]))"
    rf"(?P<path>(?:/{SEGMENT})+)"
)
HREF_TO_BASE = re.compile(rf"href=[\"'](?:https?://(?P<host>[^/\"']+)|(?P<base>{VALUE}))/?[\"']")
PLACEHOLDER = re.compile(rf"{VALUE}|%[sdvq]|\{{[^{{}}]*\}}|<[^<>]*>|(?<=/):\w+")


def dashboard_paths(name, source):
    """The dashboard paths in the source text of the file `name`, by the rule in the docstring."""
    other_names = OTHER_BASE_NAMES.get(name, set())
    if not other_names and not MAY_HOLD_A_PATH.search(source):
        return set()

    def is_base(value):
        return bool(BASE_NAME.search(value)) or not other_names.isdisjoint(value.strip(START + END).split())

    paths = set()
    for text in texts_of(source, PurePosixPath(name).suffix):
        text = re.sub(r"\{\{(.*?)\}\}", lambda action: _value(action[1]), text)  # a template's action
        for href in HREF_TO_BASE.finditer(text):
            if href["host"] in DASHBOARD_ORIGINS or is_base(href["base"] or ""):
                paths.add("/")
        for found in PATH.finditer(text):
            path = PLACEHOLDER.sub("{}", found["path"]).rstrip(".").rstrip("/") or "/"
            first = path.split("/")[1]
            if first == "api":
                continue
            if found["url"]:
                host = found["url"].split("://", 1)[1]
                sent = host in DASHBOARD_ORIGINS or is_base("".join(re.findall(VALUE, host)))
            else:
                called_a_page = not found["base"] and (
                    re.search(r"\bpage:? $", text[:found.start()]) or re.match(r" page\b", text[found.end():])
                )
                sent = first == "dashboard" or is_base(found["base"] or "") or called_a_page
            if sent:
                paths.add(path)
    return paths


# --- The pages of the web app -------------------------------------------------------

class Site(NamedTuple):
    pages: List[Tuple[str, ...]]  # the route segments of each page file
    moves: List[Tuple[str, str]]  # (source, destination) of each redirect and rewrite


def route_of(page):
    """The route segments of a page file under apps/web/app, or None when it has no route."""
    parts = PurePosixPath(page).relative_to(f"{WEB}/app").parts
    if not PAGE_FILE.fullmatch(parts[-1]):
        return None
    segments = []
    for folder in parts[:-1]:
        if folder.startswith("_") or re.match(r"\(\.+\)", folder):
            return None  # a private folder, or a route shown only on a move inside the app
        if not folder.startswith("@") and not re.fullmatch(r"\(.*\)", folder):
            segments.append(folder)
    return tuple(segments)


def moves_in(config):
    """(source, destination) of each redirect or rewrite a TypeScript text writes as such a pair."""
    moves = []

    def walk(tokens):
        for index, token in enumerate(tokens):
            walk(token.inside)
            pair = tokens[index:index + 7]
            if [t.text for t in pair[:2] + pair[3:6]] == ["source", ":", ",", "destination", ":"] and (
                len(pair) == 7 and pair[2].kind == pair[6].kind == "text"
            ):
                moves.append((pair[2].text, pair[6].text))

    walk(tokens_of(config, ".ts"))
    return moves


def _matches(route, segments):
    """The value of each dynamic segment when `route` matches `segments`, else None.

    A route is written as a folder path ([id], [...x], [[...x]]) or as a redirect's source
    (:id, :x+, :x*)."""
    if not route:
        return None if segments else {}
    dynamic = re.fullmatch(r"\[\[\.\.\.(?P<any>\w+)\]\]|\[\.\.\.(?P<many>\w+)\]|\[(?P<one>[\w-]+)\]"
                           r"|:(?P<any_>\w+)\*|:(?P<many_>\w+)\+|:(?P<one_>\w+)", route[0])
    if not dynamic:
        return _matches(route[1:], segments[1:]) if segments and segments[0] == route[0] else None
    kind, name = dynamic.lastgroup.rstrip("_"), dynamic[dynamic.lastgroup]
    fewest, most = {"any": (0, len(segments)), "many": (1, len(segments)), "one": (1, 1)}[kind]
    for taken in range(fewest, min(most, len(segments)) + 1):
        rest = _matches(route[1:], segments[taken:])
        if rest is not None:
            return {name: "/".join(segments[:taken]), **rest}
    return None


def resolves(path, site, hops=5):
    """Whether the web app answers `path` with a page. Next.js applies redirects before pages."""
    segments = tuple(part for part in path.split("/") if part)
    for source, destination in site.moves:
        values = _matches(tuple(part for part in source.split("/") if part), segments)
        if values is not None:
            if not destination.startswith("/"):
                return True  # sent on to another server
            target = re.sub(r":(\w+)[*+]?", lambda name: values.get(name[1], name[0]), destination)
            return hops > 0 and resolves(re.split(r"[?#]", target)[0], site, hops - 1)
    return any(_matches(page, segments) is not None for page in site.pages)


def missing_pages(name, source, site):
    """Each (file, path) a source text sends a person to that is no page of the web app."""
    return {(name, path) for path in dashboard_paths(name, source) if not resolves(path, site)}


def disagreements(missing, gaps):
    """What the missing pages found and the listed gaps do not agree on, one line each."""
    listed = {(source, path) for source, path, _ in gaps}
    return [f"{source}: {path}: no page of {WEB} has this route" for source, path in sorted(missing - listed)] + [
        f"{source}: {path}: listed in KNOWN_GAPS and no longer a gap there; remove the entry"
        for source, path in sorted(listed - missing)
    ]


# --- The tree -----------------------------------------------------------------------

def tracked_files():
    listed = subprocess.run(["git", "ls-files", "-z"], cwd=REPO_ROOT, capture_output=True, check=True)
    return sorted(name for name in listed.stdout.decode("utf-8").split("\0") if name and (REPO_ROOT / name).is_file())


def read(name):
    return (REPO_ROOT / name).read_text(encoding="utf-8")


def source_root(name):
    """The source root `name` is read under, or None when it is not read."""
    path = PurePosixPath(name)
    if SKIPPED_FOLDERS.intersection(path.parts[:-1]) or TEST_FILE.search(path.name) or TEST_PACKAGE.match(name):
        return None
    if path.suffix == ".txt" and "templates" not in path.parts:
        return None
    return next((root for root, kinds in SOURCES.items() if name.startswith(root + "/") and path.suffix in kinds), None)


def web_app(files):
    pages = [route_of(name) for name in files if name.startswith(f"{WEB}/app/")]
    moves = [move for config in WEB_CONFIG for move in moves_in(read(config))]
    return Site([page for page in pages if page is not None], moves)


def test_every_dashboard_page_the_source_sends_a_person_to_exists_or_is_listed():
    files = tracked_files()
    site = web_app(files)
    found = {name: dashboard_paths(name, read(name)) for name in files if source_root(name)}

    for root in SOURCES:
        assert any(paths for name, paths in found.items() if source_root(name) == root), f"no path found under {root}"
    for name in OTHER_BASE_NAMES:
        assert found.get(name), f"{name}: in OTHER_BASE_NAMES, and no path is joined to that name there"

    missing = {(name, path) for name, paths in found.items() for path in paths if not resolves(path, site)}
    problems = disagreements(missing, KNOWN_GAPS)
    assert not problems, "dashboard pages the source sends a person to:\n" + "\n".join(problems)


def test_each_known_gap_is_listed_once_with_a_one_line_reason():
    keys = [(source, path) for source, path, _ in KNOWN_GAPS]
    assert len(keys) == len(set(keys)), "KNOWN_GAPS lists a path twice"
    for source, path, reason in KNOWN_GAPS:
        assert reason.strip() and "\n" not in reason, f"{source}: {path}: give a one-line reason"


def test_an_unlisted_missing_page_and_a_mended_gap_both_fail():
    missing = {("a.py", "/dashboard/x"), ("b.go", "/y")}
    listed = [("a.py", "/dashboard/x", "moved"), ("b.go", "/y", "deleted")]
    assert disagreements(missing, listed) == []
    assert disagreements(missing, listed[:1]) == ["b.go: /y: no page of apps/web has this route"]
    assert disagreements(set(), listed[:1]) == [
        "a.py: /dashboard/x: listed in KNOWN_GAPS and no longer a gap there; remove the entry"
    ]


def test_a_planted_page_the_web_app_does_not_have_is_reported():
    site = web_app(tracked_files())
    planted = {
        "planted.py": 'print(f"Approve at {dashboard_url}/dashboard/no-such-page or {dashboard_url}/device")\n',
        "planted.ts": "out(`Dashboard: ${dashboard}/no-such-page/${agentId}, ${dashboard}/dashboard/agents/${agentId}`);\n",
        "planted.java": 'class A { String a = dashboardUrl + "/no-such-page"; String b = dashboardUrl + "/dashboard/mcp"; }\n',
        "planted.go": 'link := fmt.Sprintf("%s/auth/no-such-page?token=%s", frontendURL, token)\n'
                      'home := fmt.Sprintf("%s/auth/login", frontendURL)\n',
        "planted.html": '<a href="{{.DashboardURL}}/no-such-page">x</a> <a href="{{.DashboardURL}}">y</a>\n',
    }
    assert {name: missing_pages(name, text, site) for name, text in planted.items()} == {
        "planted.py": {("planted.py", "/dashboard/no-such-page")},
        "planted.ts": {("planted.ts", "/no-such-page/{}")},
        "planted.java": {("planted.java", "/no-such-page")},
        "planted.go": {("planted.go", "/auth/no-such-page")},
        "planted.html": {("planted.html", "/no-such-page")},
    }


def test_the_rule_finds_each_form_of_a_dashboard_path():
    for name, source, paths in [
        # 1: under /dashboard, whatever it is joined to
        ("a.py", 'print("dashboard page /dashboard/admin/x.")', {"/dashboard/admin/x"}),
        ("a.py", 'print(f"{AIM_URL}/dashboard/agents/{agent.id}?tab=y")', {"/dashboard/agents/{}"}),
        ("a.py", 'print("%s/dashboard/agents/%s" % (url, agent_id))', {"/dashboard/agents/{}"}),
        ("a.py", 'PAGE = "/dashboard/x"\n', {"/dashboard/x"}),
        ("a.go", 'actionURL = "/dashboard/agents?filter=x"', {"/dashboard/agents"}),
        ("a.go", "const page = `see /dashboard/x`", {"/dashboard/x"}),
        ("a.java", 'String s = """\n  %s/dashboard | %s/dashboard/x\n  """.formatted(a, b);',
         {"/dashboard", "/dashboard/x"}),
        ("a.java", 'f(url + "/dashboard/agents/" + agent.getId() + "/keys");', {"/dashboard/agents/{}/keys"}),
        # 2: joined to the dashboard's base address
        ("a.py", 'x = dashboard_url_for(self.aim_url) + "/x"', {"/x"}),
        ("a.py", 'PAGE = "/x"\nurl = f"{ctx.dashboard_url}{PAGE}"', {"/x"}),
        ("a.py", 'print("http://localhost:3000" + "/x")', {"/x"}),
        ("a.ts", "const a = `${dashboardUrlFor(`${host}`)}/x`;", {"/x"}),
        ("a.ts", "const a = b.replace(/[\"'`/]+$/, '') + dashboardUrl + '/x';", {"/x"}),
        ("a.go", 'const page = "/auth/x"\nvar u = strings.TrimRight(dashboardURL, "/") + page', {"/auth/x"}),
        ("a.go", 'f(log, fmt.Sprintf("%d %s/x", n, s.frontendURL))', {"/x"}),
        ("a.go", 'const signIn = "https://aim.opena2a.org/auth/login"', {"/auth/login"}),
        ("a.java", 'f(String.format("%s/x%n", dashboardUrl));', {"/x"}),
        ("a.html", '<a href="{{.DashboardURL}}">x</a>', {"/"}),
        ("apps/backend/internal/application/device_auth_service.go", 'u := s.baseURL + "/device"', {"/device"}),
        # 3: a redirect
        ("a.go", 'return c.Redirect().To("/x")', {"/x"}),
        ("a.go", 'w.Header().Set("Location", "/x")', {"/x"}),
        ("a.py", 'return redirect("/x")', {"/x"}),
        # 4: called a page
        ("a.py", 'print("Approve on the dashboard\'s /x page")', {"/x"}),
        ("a.ts", "err('Open the page /x and sign in');", {"/x"}),
    ]:
        assert dashboard_paths(name, source) == paths, source


def test_the_rule_leaves_out_what_sends_nobody_to_the_dashboard():
    for name, source in [
        ("a.py", '"""Serves no /dashboard route."""\n# see /dashboard/x\n'),
        ("a.py", 'def f():\n    "The /x page."\n    return f"{aim_url}/agents/{agent_id}"\n'),
        ("a.py", 'get(f"{dashboard_url}/api/v1/agents")\nget(f"{url}/api/v1/{kind}/dashboard")\n'),
        ("a.py", 'print("SIEM/dashboard, ~/dashboard/x, https://example.com/dashboard/x")'),
        ("a.ts", "// `${dashboard}/x`\nconst a = /* '/dashboard/x' */ `${base}/agents`;"),
        ("a.go", 'admin.Get("/dashboard/stats", h.Stats)\n// "/dashboard/x"\n'),
        ("a.go", 'u := s.baseURL + "/device"'),
        ("a.java", '/** See "/dashboard/x". */ class A { String a = baseUrl + "/agents/"; }'),
        ("a.html", '<!-- {{.DashboardURL}}/x --><a href="{{.VerificationURL}}">x</a>'),
    ]:
        assert dashboard_paths(name, source) == set(), source


def test_a_path_resolves_as_the_app_router_and_the_redirects_resolve_it():
    files = ["page.tsx", "(signed-in)/device/page.tsx", "agents/[id]/page.tsx", "agents/new/page.tsx", "login/route.ts",
             "docs/[...slug]/page.tsx", "help/[[...slug]]/page.js", "_lib/page.tsx", "feed/(.)photo/page.tsx",
             "team/@side/page.tsx", "agents/[id]/page.test.tsx", "only-layout/layout.tsx"]
    pages = [route_of(f"{WEB}/app/{name}") for name in files]
    site = Site([page for page in pages if page is not None], moves_in("""
        // { source: '/commented', destination: '/device' },
        export const MOVES = [
          { source: "/old/:id/done", destination: "/agents/:id" },
          { source: '/stale', destination: '/gone' },
          { source: '/loop', destination: '/loop' },
          { source: '/relay/:path*', destination: `${backendUrl}/relay/:path*`, permanent: true },
        ];
    """))
    assert len(site.moves) == 4
    for path in ["/", "/device", "/agents/{}", "/agents/new", "/agents/some-id", "/docs/a/{}", "/help", "/help/a/b",
                 "/team", "/old/{}/done", "/relay", "/relay/a/b"]:
        assert resolves(path, site), path
    for path in ["/Device", "/agents", "/agents/{}/keys", "/{}", "/login", "/docs", "/(signed-in)/device", "/_lib",
                 "/feed/photo", "/team/side", "/only-layout", "/commented", "/stale", "/loop", "/old/done"]:
        assert not resolves(path, site), path


def test_sources_leave_out_tests_their_data_and_other_files():
    read_files = ["sdk/python/aim_sdk/cli.py", "sdk/typescript/src/cli/init.ts", "sdk/java/src/main/java/A.java",
                  "apps/backend/cmd/server/main.go", "apps/backend/internal/infrastructure/email/templates/a.html",
                  "apps/backend/internal/infrastructure/email/templates/a.subject.txt"]
    left_out = ["sdk/python/tests/test_a.py", "sdk/python/test_sdk_comprehensive.py", "sdk/python/README.md",
                "sdk/typescript/src/cli/init.test.ts", "sdk/typescript/tests/a.ts", "sdk/java/src/test/java/A.java",
                "apps/backend/cmd/server/main_test.go", "apps/backend/internal/a/testdata/a.html",
                "apps/backend/internal/infrastructure/oauth/oidctest/provider.go",
                "apps/backend/cmd/timestamptz-lint/historical-baseline.txt", "apps/web/app/page.tsx"]
    assert [name for name in read_files + left_out if source_root(name)] == read_files
