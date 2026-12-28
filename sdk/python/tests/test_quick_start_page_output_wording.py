"""
The output docs/quick-start.md shows is wording the Python SDK, the backend
or the web app prints.

The root README sends self-hosted readers on to docs/quick-start.md, and a
reader who follows that page should see on screen what the page shows. This
test reads the page and the three source trees, and changes none of them. It
starts no server, opens no connection and reads nothing outside the
repository.

The method is that of sdk/typescript/tests/markdown-python-output-held.test.ts,
which holds the output the README's quick start shows to the Python SDK and
the backend: the same tags mark a block as shown output, a source string is
read with its placeholders as breaks and also as Rich prints it, and a match
may not cut a word in two. That test reads, in every Markdown file, only the
first such block after a Python example with no heading between the two, and
docs/quick-start.md has none: a heading stands between its example and the
output. This one reads every such block of the page, and the web app beside
the SDK and the backend, since most of what the page shows is the dashboard.

- Shown output: a fenced block of the page with no language tag, or tagged
  text, txt, console or output. A block tagged bash or python is a command or
  code to type and is not read. A block every non-blank line of which opens
  with a box-drawing character is a drawing, not output; DRAWINGS names the
  ones the page holds, so a new one has to be looked at.
- Shown lines: each non-blank line of such a block, with its line number in
  the page.
- Fixed text: the line with the parts that vary by run set aside: addresses,
  timestamps, ids, quoted names, calls and other names that are not plain
  words (`get_weather`, `db:read`, `api.example.org`), and numbers with a
  percent sign or unit. What is left is the line's fixed pieces, whitespace
  runs read as one space; a piece with no letter and no mark (brackets, a
  bar) is dropped. A mark such as a tick is fixed text.
- Source strings: the string literals of the Python under sdk/python/aim_sdk
  (docstrings left out, f-string fields read as a break, and each also as
  Rich prints it, with `[bold]`-style tags dropped), of the Go under
  apps/backend (tests left out) and of the TypeScript under apps/web (tests,
  scripts, configuration and build output left out), and for the web app
  also the text between tags, with `{...}` read as a break. Comments are not
  strings.
- Held: one source string holds all of a line's fixed pieces, in the line's
  order, with the same letter case, and none of them cutting a word of the
  string in two. A line with no fixed piece has nothing to hold. A value that
  reads as a plain word (a status such as `pending`) is not set aside, so the
  sources have to print it beside the rest for the line to be held.

GAPS lists the shown lines no source string held when this test was added,
by line of the page and the wording shown, each with what the sources do
print. A shown line that is not held and not listed fails; so does a listed
line that is held now, or that the page no longer shows at that line.
"""

import ast
import html
import os
import re
from functools import lru_cache
from pathlib import Path

import pytest

SDK_DIR = Path(__file__).resolve().parent.parent          # .../sdk/python
REPO_ROOT = SDK_DIR.parent.parent                         # repo root
PAGE = REPO_ROOT / "docs" / "quick-start.md"
PYTHON_SDK = SDK_DIR / "aim_sdk"
BACKEND = REPO_ROOT / "apps" / "backend"
WEB = REPO_ROOT / "apps" / "web"

OUTPUT_TAGS = {"", "text", "txt", "console", "output"}

# Stands where a part that varies was set aside, in a line and in a string.
HOLE = "\x00"

# The first framed text of each block of the page that is a drawing.
DRAWINGS = ["WITHOUT @agent.perform_action"]

EXAMPLE = "The page's own weather_agent.py writes this line with print(); no SDK, backend or web app string does."
CARD = "The agent page's trust score card (apps/web/components/agent/trust-score-breakdown.tsx) "
FRAMEWORK = "No source string prints a framework's name and 'Compliance:' with a tick before it and a percentage after."


def factor(label):
    return CARD + f"names this factor '{label}', in sentence case and with no mark before it."


# (line of the page, the wording shown) -> what the sources print instead.
GAPS = {
    (156, "🌤️  Weather in San Francisco:"): EXAMPLE,
    (157, "Temperature: 62.5°F"): EXAMPLE,
    (158, "Conditions: clear sky"): EXAMPLE,
    (159, "Humidity: 65%"): EXAMPLE,
    (174, "✅ ACTIVE"):
        "The agent page prints the agent's status word in a badge, its first letter capitalised, with no tick before it.",
    (175, "Trust Score: 0.835 (Good)"):
        "The agent page prints 'Trust Score:'; no source string prints it with a '(Good)' grade after the score.",
    (176, "Last Verified: 3 seconds ago"):
        "No source string prints 'Last Verified:'; the agent page prints 'Last Updated:'.",
    (177, "Total Actions: 1"):
        "The agent page's audit log tab prints 'Total Actions' as a label of its own, with no colon.",
    (182, '✅ get_weather("San Francisco")  |  3 seconds ago  |  SUCCESS'):
        "No source string prints an activity row of a tick, a call, its age between bars and 'SUCCESS'.",
    (183, "Response time: 245ms"):
        "No source string prints 'Response time'.",
    (189, "✅ Verification Status:     100% (1.00)  [25%]"): factor("Verification status"),
    (190, "✅ Uptime & Availability:   100% (1.00)  [15%]"): factor("Uptime & availability"),
    (191, "✅ Action Success Rate:     100% (1.00)  [15%]"): factor("Action success rate"),
    (192, "✅ Security Alerts:           0  (1.00)  [15%]"): factor("Security alerts"),
    (193, "➖ Compliance Score:    No snapshot (excluded)  [10%]"): factor("Compliance score"),
    (194, "✅ Age & History:           New  (0.30)  [ 5%]"): factor("Age & history"),
    (195, "✅ Drift Detection:         None (1.00)  [ 3%]"): factor("Drift detection"),
    (196, "➖ User Feedback:          None  (excluded)  [ 2%]"): factor("User feedback"),
    (197, "⚠️  Execution Isolation:  Not attested (0.30)  [10%]"): factor("Execution isolation"),
    (199, "Overall Trust Score: 0.835 / 1.00"):
        CARD + "titles the figure 'Overall trust score', in sentence case and with no colon.",
    (211, "📝 2025-10-21 14:32:15 UTC  |  Agent registered"):
        "The SDK prints '[OK] Agent registered:' and the agent's name; no source string prints an audit row "
        "of this mark, a time, a bar and 'Agent registered'.",
    (212, "📝 2025-10-21 14:35:42 UTC  |  Action verified: get_weather"):
        "The SDK's MCP integration prints 'Action verified:' and a verification id; no source string prints "
        "an audit row of this mark, a time, a bar and 'Action verified:'.",
    (218, "No security alerts. Your agent is behaving normally."):
        "The security page prints 'No security alerts'; no source string prints 'Your agent is behaving normally.'",
    (224, "✅ SOC 2 Compliance:  100%"): FRAMEWORK,
    (225, "✅ HIPAA Compliance:  100%"): FRAMEWORK,
    (226, "✅ GDPR Compliance:   100%"): FRAMEWORK,
    (228, "Export Report: [CSV] [PDF] [JSON]"):
        "The compliance page has an 'Export Report' button; no source string prints it with a colon and "
        "'[CSV] [PDF] [JSON]' after it.",
}


# ---------------------------------------------------------------------------
# The page

BOX_DRAWING = re.compile(r"[\u2500-\u257f]")


def fences(markdown):
    """(tag, [(line number, text)]) for every fenced block, in order."""
    out = []
    lines = markdown.split("\n")
    i = 0
    while i < len(lines):
        opened = re.match(r"^\s*(`{3,}|~{3,})\s*([^`\s]*)", lines[i])
        if not opened:
            i += 1
            continue
        marker, tag = opened.group(1), opened.group(2).lower()
        closing = re.compile(r"^\s*" + re.escape(marker[0]) + "{" + str(len(marker)) + r",}\s*$")
        body = []
        i += 1
        while i < len(lines) and not closing.match(lines[i]):
            body.append((i + 1, lines[i]))
            i += 1
        i += 1
        out.append((tag, body))
    return out


def is_drawing(body):
    filled = [text.strip() for _, text in body if text.strip()]
    return bool(filled) and all(BOX_DRAWING.match(text) for text in filled)


def drawing_title(body):
    """The first text a drawing frames, to name it by."""
    for _, text in body:
        framed = BOX_DRAWING.sub("", text).strip()
        if framed:
            return framed
    return ""


def output_blocks(markdown):
    return [body for tag, body in fences(markdown) if tag in OUTPUT_TAGS and not is_drawing(body)]


def shown_lines(markdown):
    """(line number, text) for every shown line of the page."""
    return [(n, text.strip()) for body in output_blocks(markdown) for n, text in body if text.strip()]


# ---------------------------------------------------------------------------
# A line's fixed text

VARYING = [
    # addresses
    re.compile(r"\b[a-z][a-z0-9+.-]*://\S+"),
    re.compile(r"\S+@[\w-]+(?:\.[\w-]+)+"),
    re.compile(r"\blocalhost(?::\d+)?(?:/\S*)?"),
    re.compile(r"\b(?:[a-z0-9-]+\.)+[a-z]{2,}\b(?:[:/]\S*)?"),
    # timestamps
    re.compile(r"\b\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?)?(?:\s?(?:UTC|GMT|Z|[+-]\d{2}:?\d{2})\b)?"),
    re.compile(r"\b\d{1,2}:\d{2}(?::\d{2})?(?:\s?(?:UTC|GMT|AM|PM)\b)?"),
    # ids
    re.compile(r"\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b"),
    re.compile(r"\b[0-9a-f]{6,}\.{3}[0-9a-f]*"),
    re.compile(r"\b(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{8,}\b"),
    # names: quoted, a call with its arguments, or not a plain word
    re.compile(r'"[^"]*"'),
    re.compile(r"(?<!\w)'[^']*'(?!\w)"),
    re.compile(r"\b[A-Za-z_]\w*\([^()]*\)"),
    re.compile(r"\b[A-Za-z][A-Za-z0-9]*(?:[_:.\-][A-Za-z0-9]+)+\b"),
    # numbers, with a percent sign or a unit written against them
    re.compile(r"\d+(?:[.,]\d+)*(?:%|°?[A-Za-z]{1,3}\b)?"),
]


def squeeze(text):
    return re.sub(r"\s+", " ", text).strip()


def is_fixed(piece):
    """A piece holds wording when it has a letter or a mark, not only brackets and bars."""
    return any(c.isalpha() or ord(c) > 0x7F for c in piece)


def fixed_pieces(line):
    for pattern in VARYING:
        line = pattern.sub(HOLE, line)
    # A bracket left open or closed at a piece's end went round a part set aside.
    pieces = [squeeze(piece).lstrip(")]} ").rstrip("([{ ") for piece in line.split(HOLE)]
    return [piece for piece in pieces if is_fixed(piece)]


# ---------------------------------------------------------------------------
# Source strings

SKIPPED_DIRS = {
    "node_modules", ".git", ".next", ".venv", "venv", "dist", "build", "out", "coverage", "target", "vendor",
    "__pycache__", "tests", "test", "__tests__", "e2e", "testdata", "scripts", "playwright-report",
}
WEB_SUFFIXES = {".ts", ".tsx", ".js", ".jsx", ".mjs"}


def walk(root, keep):
    """The files under `root` that `keep` takes, the folders of SKIPPED_DIRS never entered."""
    out = []
    for folder, folders, names in os.walk(root):
        folders[:] = sorted(name for name in folders if name not in SKIPPED_DIRS)
        out.extend(path for path in (Path(folder) / name for name in sorted(names)) if keep(path))
    return out


def python_strings(source):
    """String literals of a Python file: docstrings left out, f-string fields a HOLE."""
    tree = ast.parse(source)
    docstrings = set()
    for node in ast.walk(tree):
        if isinstance(node, (ast.Module, ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef)):
            first = node.body[0] if node.body else None
            if isinstance(first, ast.Expr) and isinstance(first.value, ast.Constant) and isinstance(first.value.value, str):
                docstrings.add(id(first.value))
    out = []
    inside_fstring = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.JoinedStr):
            parts = []
            for value in node.values:
                if isinstance(value, ast.Constant) and isinstance(value.value, str):
                    inside_fstring.add(id(value))
                    parts.append(value.value)
                else:
                    for inner in ast.walk(value):
                        inside_fstring.add(id(inner))
                    parts.append(HOLE)
            out.append("".join(parts))
    for node in ast.walk(tree):
        if isinstance(node, ast.Constant) and isinstance(node.value, str):
            if id(node) not in docstrings and id(node) not in inside_fstring:
                out.append(node.value)
    return out


def rich_rendered(string):
    """A Python string as Rich prints it: `[bold]`-style tags dropped, `\\[` read as `[`."""
    def tag(match):
        slashes = match.group(1)
        return match.group(0) if len(slashes) % 2 else slashes

    return re.sub(r"(\\*)\[(?:[a-z#/@][^\[\]]*|\x00)\]", tag, string).replace("\\[", "[")


ESCAPES = {"n": "\n", "t": "\t", "r": "\r", "\\": "\\", "'": "'", '"': '"', "`": "`", "0": "\0"}


def unescape(body):
    def one(match):
        code = match.group(1)
        if code[0] in "ux" and len(code) > 1:
            return chr(int(code.strip("ux{}"), 16))
        return ESCAPES.get(code, code)

    return re.sub(r"\\(u\{[0-9a-fA-F]+\}|u[0-9a-fA-F]{4}|x[0-9a-fA-F]{2}|.)", one, body, flags=re.DOTALL)


def scan(source, raw_backtick):
    """
    (strings, source without comments) of a Go or TypeScript file. A quoted
    string ends on its line; a quote with no partner there is read as text
    (an apostrophe between tags). A backtick string runs over lines: raw in
    Go, a template whose `${...}` is a HOLE in TypeScript.
    """
    strings, code = [], []
    i, n = 0, len(source)
    while i < n:
        c = source[i]
        if source.startswith("//", i):
            end = source.find("\n", i)
            i = n if end < 0 else end
        elif source.startswith("/*", i):
            end = source.find("*/", i + 2)
            i = n if end < 0 else end + 2
            code.append(" ")
        elif c in "\"'":
            j = i + 1
            while j < n and source[j] != c and source[j] != "\n":
                j += 2 if source[j] == "\\" else 1
            if j < n and source[j] == c:
                strings.append(unescape(source[i + 1:j]))
                code.append(source[i:j + 1])
                i = j + 1
            else:
                code.append(c)
                i += 1
        elif c == "`":
            j, parts = i + 1, []
            while j < n and source[j] != "`":
                if raw_backtick:
                    parts.append(source[j])
                    j += 1
                elif source[j] == "\\":
                    parts.append(unescape(source[j:j + 2]))
                    j += 2
                elif source.startswith("${", j):
                    depth, j = 1, j + 2
                    while j < n and depth:
                        depth += {"{": 1, "}": -1}.get(source[j], 0)
                        j += 1
                    parts.append(HOLE)
                else:
                    parts.append(source[j])
                    j += 1
            strings.append("".join(parts))
            code.append(source[i:j + 1])
            i = j + 1
        else:
            code.append(c)
            i += 1
    return strings, "".join(code)


def text_between_tags(code):
    """What a .tsx file writes between tags, `{...}` read as a HOLE."""
    out = []
    for match in re.finditer(r">([^<>]*[^\W\d_][^<>]*)<", code):
        text = match.group(1)
        while True:
            holed = re.sub(r"\{[^{}]*\}", HOLE, text)
            if holed == text:
                break
            text = holed
        out.append(html.unescape(text))
    return out


def is_go_source(path):
    return path.suffix == ".go" and not path.name.endswith("_test.go")


def is_web_source(path):
    return path.suffix in WEB_SUFFIXES and not re.search(r"\.(test|spec|config|setup|d)\.[a-z]+$", path.name)


@lru_cache(maxsize=None)
def source_strings():
    """Every source string that carries a letter, whitespace runs read as one space."""
    found = set()
    for path in walk(PYTHON_SDK, lambda p: p.suffix == ".py"):
        strings = python_strings(path.read_text(encoding="utf-8"))
        found.update(strings)
        found.update(map(rich_rendered, strings))
    for path in walk(BACKEND, is_go_source):
        found.update(scan(path.read_text(encoding="utf-8"), raw_backtick=True)[0])
    for path in walk(WEB, is_web_source):
        strings, code = scan(path.read_text(encoding="utf-8"), raw_backtick=False)
        found.update(strings)
        found.update(text_between_tags(code))
    return frozenset(s for s in map(squeeze, found) if any(c.isalpha() for c in s))


# ---------------------------------------------------------------------------
# Held


def find_whole(piece, string, start):
    """Where `piece` next ends in `string` from `start` without cutting a word, or -1."""
    at = string.find(piece, start)
    while at >= 0:
        end = at + len(piece)
        cuts_before = piece[0].isalnum() and at > 0 and string[at - 1].isalnum()
        cuts_after = piece[-1].isalnum() and end < len(string) and string[end].isalnum()
        if not cuts_before and not cuts_after:
            return end
        at = string.find(piece, at + 1)
    return -1


def holds(string, pieces):
    at = 0
    for piece in pieces:
        at = find_whole(piece, string, at)
        if at < 0:
            return False
    return True


def holder(pieces, strings):
    """A source string that holds the pieces, or None."""
    first = pieces[0]
    return next((s for s in sorted(strings) if first in s and holds(s, pieces)), None)


def survey_of(markdown):
    """(compared lines, gaps): a compared line has fixed text; a gap is one no source string holds."""
    strings = source_strings()
    compared, gaps = [], []
    for number, text in shown_lines(markdown):
        pieces = fixed_pieces(text)
        if not pieces:
            continue
        compared.append((number, text))
        if holder(pieces, strings) is None:
            gaps.append((number, text))
    return compared, gaps


@lru_cache(maxsize=None)
def survey():
    return survey_of(PAGE.read_text(encoding="utf-8"))


# ---------------------------------------------------------------------------
# The page against the sources


def test_the_page_shows_output_and_the_sources_are_read():
    compared, _ = survey()
    assert compared, f"{PAGE.name} shows no output: this test holds nothing"
    strings = source_strings()
    # One string of each tree, so a moved folder cannot empty the comparison.
    assert "[OK] Agent registered: \x00" in strings               # sdk/python/aim_sdk/console.py, as Rich prints it
    assert "Agent not verified - all actions denied" in strings  # apps/backend
    assert "Download Python SDK" in strings                      # apps/web


def test_every_shown_line_is_printed_by_a_source_or_listed():
    _, gaps = survey()
    unlisted = [gap for gap in gaps if gap not in GAPS]
    assert not unlisted, (
        "docs/quick-start.md shows output no SDK, backend or web app string prints "
        "(mend the page or the source; do not add to GAPS):\n"
        + "\n".join(f"  line {number}: {text}" for number, text in unlisted)
    )


def test_every_listed_gap_is_still_a_gap():
    compared, gaps = survey()
    gone = [gap for gap in GAPS if gap not in compared]
    held = [gap for gap in GAPS if gap in compared and gap not in gaps]
    assert not gone, "GAPS lists lines the page no longer shows there (drop or renumber them):\n" + "\n".join(
        f"  line {number}: {text}" for number, text in gone
    )
    assert not held, "GAPS lists lines a source prints now (drop them):\n" + "\n".join(
        f"  line {number}: {text}" for number, text in held
    )


def test_a_new_shown_line_no_source_prints_is_a_gap_and_one_a_source_prints_is_not():
    page = PAGE.read_text(encoding="utf-8").rstrip("\n").split("\n")
    added = len(page) + 2
    unprinted = "\n".join(page + ["```", "Agent weather-agent is fully secured and certified", "```", ""])
    assert (added, "Agent weather-agent is fully secured and certified") in survey_of(unprinted)[1]
    printed = "\n".join(page + ["```", "[OK] Agent registered: weather-agent", "```", ""])
    assert survey_of(printed) == ((survey()[0] + [(added, "[OK] Agent registered: weather-agent")]), survey()[1])


def test_every_gap_says_what_the_sources_print():
    assert all(isinstance(reason, str) and reason.strip() for reason in GAPS.values())


def test_the_drawings_set_aside_are_the_ones_named():
    page = PAGE.read_text(encoding="utf-8")
    drawings = [drawing_title(body) for tag, body in fences(page) if tag in OUTPUT_TAGS and is_drawing(body)]
    assert drawings == DRAWINGS, "a block drawn with box characters is set aside as a drawing: name it in DRAWINGS if it is one"


# ---------------------------------------------------------------------------
# The method, on text of its own


def test_commands_and_code_are_not_shown_output():
    page = "```bash\naim-sdk login\n```\n\n```python\nprint('hello there')\n```\n\n```\nSigned in as someone\n```\n"
    assert shown_lines(page) == [(10, "Signed in as someone")]


def test_a_framed_block_is_a_drawing_and_a_block_with_one_framed_line_is_not():
    drawing = "```\n┌────┐\n│ no checks │\n└────┘\n```\n"
    assert shown_lines(drawing) == []
    assert shown_lines("```\nAgent registered\n│ a row │\n```\n") == [(2, "Agent registered"), (3, "│ a row │")]


@pytest.mark.parametrize(
    "line, pieces",
    [
        ("[OK] Agent registered: my-first-agent", ["[OK] Agent registered:"]),
        ("Status: ○ pending  Trust: 59%", ["Status: ○ pending Trust:"]),
        ("ID: dbb0c4b4...a56a  Type: ai_agent  Version: 1.0.0", ["ID:", "Type:", "Version:"]),
        ("📝 2025-10-21 14:32:15 UTC  |  Agent registered", ["📝", "| Agent registered"]),
        ('✅ get_weather("San Francisco")  |  3 seconds ago  |  SUCCESS', ["✅", "seconds ago | SUCCESS"]),
        ("Resource: api.openweathermap.org", ["Resource:"]),
        ("Open http://localhost:3000/dashboard to see it", ["Open", "to see it"]),
        ("Capability 'db:write' pending admin approval (strict mode)", ["Capability", "pending admin approval (strict mode)"]),
        ("✅ Verification Status:     100% (1.00)  [25%]", ["✅ Verification Status:"]),
        ("✅ Age & History:           New  (0.30)  [ 5%]", ["✅ Age & History: New"]),
        ("Trust Score: 0.835 (Good)", ["Trust Score:", "(Good)"]),
        ("12 / 40 (30%)", []),
    ],
)
def test_fixed_pieces(line, pieces):
    assert fixed_pieces(line) == pieces


def test_a_string_holds_pieces_in_order_and_whole():
    assert holds("[bold][OK] Agent registered: \x00[/bold]", ["[OK] Agent registered:"])
    assert holds("ID: \x00 Type: \x00 Version: \x00", ["ID:", "Type:", "Version:"])
    assert not holds("Type: \x00 ID: \x00", ["ID:", "Type:"])
    assert not holds("INACTIVE", ["ACTIVE"])
    assert not holds("Agent registered", ["agent registered"])
    assert not holds("Trust Score", ["Trust Score:"])


def test_python_strings_leave_out_docstrings_and_break_at_fields():
    source = 'def f(name):\n    """Agent registered: in a docstring."""\n    # Agent removed: in a comment\n    print(f"Agent found: {name} here")\n    return "plain " "joined"\n'
    strings = python_strings(source)
    assert "Agent found: \x00 here" in strings
    assert "plain joined" in strings
    assert not any("docstring" in s or "comment" in s for s in strings)


def test_a_python_string_is_also_read_as_rich_prints_it():
    assert rich_rendered("[bold green]\\[OK][/] [bold]Agent registered:[/] [cyan]\x00[/]") == "[OK] Agent registered: \x00"
    assert rich_rendered("Export Report: [CSV]") == "Export Report: [CSV]"


def test_go_and_typescript_strings_leave_out_comments():
    go = 'package x\n// "quoted in a comment"\nvar a = "it\'s \\"said\\""\nvar b = `raw ${kept}\nline`\n/* "block" */\n'
    strings, _ = scan(go, raw_backtick=True)
    assert strings == ['it\'s "said"', "raw ${kept}\nline"]
    ts = "const a = `Trust: ${score}%`; // 'no'\nconst b = <p title=\"Tip\">Don't worry: {count} left</p>;\n"
    strings, code = scan(ts, raw_backtick=False)
    assert strings == ["Trust: \x00%", "Tip"]
    assert "Don't worry: \x00 left" in text_between_tags(code)
