"""
The dashboard labels the root README's Quick start names are labels the web
app's source has.

The Quick start sends its reader into the dashboard by name: an administrator
verifies the agent "under Agents in the dashboard", and strict mode is set at
"dashboard: Security, then Policies, Global Enforcement Mode: Strict". A label
the dashboard no longer shows leaves that reader looking for a control that is
not there.

Sentences. The section runs from "## Quick start" to the next "## " heading.
Fenced blocks are left out, what is left is cut into sentences, and every
sentence that has the word "dashboard" must be a row of ROWS, written as it
reads (a link is its text, white space is single). A sentence with no row
fails, and so does a row whose sentence the section no longer has, so an edit
of the README brings its editor here. A row names the labels its sentence
tells the reader to use, or says what the sentence names instead of a label.

Labels. A label is searched in the TypeScript and TSX files under apps/web
(node_modules, build output and test files left out) as a whole visible
string: a JSX text or a string literal equal to the label, comments left out.
A setting and its value (a row's `together`) must be in the same file.

One holder for each label. Two tests already hold every label the section
names today, so this file does not hold them a second time: HELD_ELSEWHERE
names the test that holds each, and this file checks only that the test is
still there and still does it. A label or a pair that is not in HELD_ELSEWHERE
is held here: the test fails when the web app's source lacks it, unless
KNOWN_GAPS lists it, and fails when a listed gap is no longer one, so that
list can only shrink.

Everything here reads files of this repository: no server, no browser and no
network.
"""

import os
import re
from dataclasses import dataclass
from functools import lru_cache
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent.parent.parent
README = REPO_ROOT / "README.md"
WEB = REPO_ROOT / "apps" / "web"

# ---------------------------------------------------------------- the table


@dataclass(frozen=True)
class Holder:
    """A test elsewhere in the tree that already holds a label of the README."""

    test: str    # the test file, from the repository's root
    how: str     # one line: what it does with the label
    marks: tuple  # (text, times): the test file has the text this many times


@dataclass(frozen=True)
class Row:
    """One sentence of the Quick start that has the word "dashboard"."""

    sentence: str         # as it reads: a link is its text, white space is single
    labels: tuple = ()    # the dashboard labels it tells the reader to use
    together: tuple = ()  # (setting, value) pairs of those labels: one file has both
    names_only: str = ""  # for a row with no label: what the sentence names instead


@dataclass(frozen=True)
class Gap:
    """A label, or a (setting, value) pair, this file holds and the web app's source lacks."""

    what: object   # the label, or the pair
    searched: str  # one line: what was searched


NAVIGATION = Holder(
    test="sdk/typescript/tests/docs-navigation-labels.test.ts",
    how=(
        'collects "under X in the dashboard" and "(dashboard: A, then B, C)" from README.md and fails when '
        "the first name is not a navigation label or a later one is not a text literal of the web app"
    ),
    marks=(
        ("expect(readme).toContain('Agents');", 1),
        ("expect(readme).toContain('Security → Policies → Global Enforcement Mode: Strict');", 1),
        ("file: 'README.md'", 0),  # none of its known gaps is a path of README.md
    ),
)

CONTROL = Holder(
    test="sdk/typescript/tests/readme-server-wording.test.ts",
    how=(
        "reads the security policies page and fails unless the switch under the heading "
        "Global Enforcement Mode shows Strict"
    ),
    marks=(("id: 'enforcement-mode-control'", 1),),  # the row; a second one would be a known gap
)

ROWS = (
    Row(
        sentence="Self-hosted: install the SDK download in your dashboard instead.",
        names_only="the dashboard as the place of the SDK download, through a link to the guide; no label",
    ),
    Row(
        sentence=(
            "`aim-sdk login` prints a code you approve on your dashboard's `/device` page; "
            "releases before this sign-in do not (self-hosted sign-in, #789)."
        ),
        names_only="the page path /device; no label",
    ),
    Row(
        sentence=(
            "The agent starts `pending` until an administrator verifies it under Agents in the dashboard, "
            "unless the server verified it at registration (next paragraph)."
        ),
        labels=("Agents",),
    ),
    Row(
        sentence=(
            "The refusal below needs strict mode (dashboard: Security, then Policies, "
            "Global Enforcement Mode: Strict); in the default monitoring mode, `db:write` runs "
            "and deletes the record."
        ),
        labels=("Security", "Policies", "Global Enforcement Mode", "Strict"),
        together=(("Global Enforcement Mode", "Strict"),),
    ),
)

# The labels, and the pairs, another test holds already. Remove an entry when its
# test stops holding it: this file holds whatever is not listed here.
HELD_ELSEWHERE = {
    "Agents": NAVIGATION,
    "Security": NAVIGATION,
    "Policies": NAVIGATION,
    "Global Enforcement Mode": NAVIGATION,
    "Strict": NAVIGATION,
    ("Global Enforcement Mode", "Strict"): CONTROL,
}

# What this file holds and the web app's source lacks today. Nothing: every
# label of ROWS is held elsewhere, and each is in the source.
KNOWN_GAPS = ()

# ---------------------------------------------------------------- the README

FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})")
LINK = re.compile(r"!?\[([^\]]*)\]\([^)]*\)")
CODE_SPAN = re.compile(r"(`+).*?\1")
DASHBOARD = re.compile(r"\bdashboard\b", re.IGNORECASE)


def quick_start(markdown):
    """The lines from `## Quick start` up to the next `## ` heading."""
    lines = markdown.split("\n")
    start = next(i for i, line in enumerate(lines) if re.match(r"^## quick start\s*$", line, re.IGNORECASE))
    end = next((i for i, line in enumerate(lines) if i > start and line.startswith("## ")), len(lines))
    return lines[start:end]


def paragraphs(lines):
    """The prose of the lines: fenced blocks and headings left out, each run of lines as one text."""
    out, run, fence = [], [], None
    for line in lines:
        marker = FENCE.match(line)
        if fence:
            if marker and marker.group(1)[0] == fence[0] and len(marker.group(1)) >= len(fence):
                fence = None
            continue
        if marker or not line.strip() or line.startswith("#"):
            fence = marker.group(1) if marker else None
            if run:
                out.append(" ".join(run))
            run = []
            continue
        run.append(line.strip())
    if run:
        out.append(" ".join(run))
    return out


def sentences(paragraph):
    """The sentences of a paragraph, as they read: a link is its text and white space is single.
    A sentence ends at ".", "!" or "?" before white space; one in a code span ends nothing."""
    text = re.sub(r"\s+", " ", LINK.sub(r"\1", paragraph)).strip()
    masked = CODE_SPAN.sub(lambda m: "`" * len(m.group(0)), text)
    out, start = [], 0
    for stop in re.finditer(r"[.!?][)\"'”’]*\s+", masked):
        out.append(text[start:stop.end()].strip())
        start = stop.end()
    if text[start:].strip():
        out.append(text[start:].strip())
    return out


def dashboard_sentences(markdown):
    """Every prose sentence of the Quick start that has the word "dashboard"."""
    return [
        s
        for paragraph in paragraphs(quick_start(markdown))
        for s in sentences(paragraph)
        if DASHBOARD.search(s)
    ]


def rows_against(found, rows):
    """(sentences with no row, rows whose sentence is not among the sentences)."""
    listed = [row.sentence for row in rows]
    return [s for s in found if s not in listed], [s for s in listed if s not in found]


# ---------------------------------------------------------------- the web app

SKIPPED_DIRS = {
    "node_modules", ".next", ".turbo", ".vercel", "out", "dist", "build", "coverage",  # dependencies, build output
    "tests", "__tests__", "e2e", "test-results", "playwright-report",                  # tests
}
TEST_FILE = re.compile(r"(\.(test|spec)\.tsx?|^vitest\.[\w.]+\.ts|^playwright\.[\w.]+\.ts)$")

# A string literal (kept) or a comment (removed). A quote opens a literal only
# when it closes on its line, so an apostrophe in JSX text swallows no more.
LITERAL_OR_COMMENT = re.compile(
    r'"(?:\\.|[^"\\\n])*"' r"|'(?:\\.|[^'\\\n])*'" r"|`(?:\\.|[^`\\])*`"
    r"|(?P<comment>\{\s*/\*.*?\*/\s*\}|/\*.*?\*/|(?<!:)//[^\n]*)",
    re.DOTALL,
)
STRING_LITERALS = (
    re.compile(r'"((?:[^"\\\n]|\\.)*)"'),
    re.compile(r"'((?:[^'\\\n]|\\.)*)'"),
    re.compile(r"`((?:[^`\\$]|\\.)*)`"),
)
JSX_TEXT = re.compile(r"(?:>|\})([^<>{}]+)(?=<|\{)")
ENTITIES = {"&amp;": "&", "&apos;": "'", "&#39;": "'", "&quot;": '"', "&nbsp;": " "}


def without_comments(source):
    return LITERAL_OR_COMMENT.sub(lambda m: " " if m.group("comment") else m.group(0), source)


def visible_strings(source):
    """The whole strings a TSX source can show: its string literals and its JSX texts,
    comments left out, each with single white space and no entity."""
    code = without_comments(source)
    raw = [m.group(1) for kind in STRING_LITERALS for m in kind.finditer(code)]
    raw += [m.group(1) for m in JSX_TEXT.finditer(code)]
    out = set()
    for text in raw:
        for entity, char in ENTITIES.items():
            text = text.replace(entity, char)
        out.add(re.sub(r"\s+", " ", text).strip())
    out.discard("")
    return out


def web_source_files(root=WEB):
    """The web app's own TypeScript and TSX files, from the repository's root:
    no dependency, no build output, no test file, no type declaration."""
    out = []
    for folder, dirs, files in os.walk(root):
        dirs[:] = sorted(d for d in dirs if d not in SKIPPED_DIRS)
        for name in sorted(files):
            if name.endswith((".ts", ".tsx")) and not name.endswith(".d.ts") and not TEST_FILE.search(name):
                out.append((Path(folder) / name).relative_to(REPO_ROOT).as_posix())
    return out


@lru_cache(maxsize=1)
def web_app():
    """file -> the visible strings of the file, for the web app's own source."""
    return {
        file: visible_strings((REPO_ROOT / file).read_text(encoding="utf-8"))
        for file in web_source_files()
    }


def files_showing(app, *labels):
    """The files that have every one of the labels as a whole visible string."""
    return [file for file, strings in app.items() if all(label in strings for label in labels)]


def is_missing(app, what):
    """Whether the source lacks a label, or lacks a file with both labels of a pair."""
    return not files_showing(app, *([what] if isinstance(what, str) else what))


SEARCHED = (
    "the string literals and JSX texts of the .ts and .tsx files under apps/web, "
    "without node_modules, build output, test files and comments"
)


def describe(what):
    if isinstance(what, str):
        return f'"{what}", as a whole visible string in {SEARCHED}'
    return f'"{what[0]}" and "{what[1]}", each as a whole visible string of one file, in {SEARCHED}'


def held_here(rows, held_elsewhere):
    """The labels and the pairs of the rows no other test holds, in the rows' order, once."""
    out = []
    for row in rows:
        for what in (*row.labels, *row.together):
            if what not in held_elsewhere and what not in out:
                out.append(what)
    return out


def judge(app, rows, held_elsewhere, gaps):
    """(what this file holds, the source lacks and no gap lists; the listed gaps that are no gap)."""
    listed = [gap.what for gap in gaps]
    holds = held_here(rows, held_elsewhere)
    unlisted = [describe(w) for w in holds if is_missing(app, w) and w not in listed]
    closed = [describe(w) for w in listed if w not in holds or not is_missing(app, w)]
    return unlisted, closed


# ---------------------------------------------------------------- tests


def test_every_dashboard_sentence_of_the_quick_start_is_a_row():
    found = dashboard_sentences(README.read_text(encoding="utf-8"))
    assert len(found) >= 2, f'the Quick start should speak of the dashboard; sentences read: {found}'
    assert len(set(found)) == len(found), f"the Quick start says one dashboard sentence twice: {found}"
    without_row, without_sentence = rows_against(found, ROWS)
    assert not without_row, (
        'README.md, Quick start: a sentence with the word "dashboard" is no row of ROWS. Add it, as '
        "written below, with the labels it tells the reader to use, or with names_only:\n  "
        + "\n  ".join(without_row)
    )
    assert not without_sentence, (
        "ROWS has a sentence the Quick start of README.md no longer has. Remove the row, or write it as "
        "the section now reads:\n  " + "\n  ".join(without_sentence)
    )


def test_the_sentences_are_read_outside_fences_and_as_they_read():
    markdown = "\n".join([
        "# Title",
        "The dashboard of the title section.",
        "## Quick start",
        "```bash",
        "open the dashboard   # in a fence",
        "```",
        "Self-hosted: [use your dashboard](docs/a.md#b) instead. Later sign-ins:",
        "```",
        "To permit it, grant it in the AIM dashboard under Agents.",
        "```",
        "",
        "It prints `a. b` on the dashboard's `/device` page; [older ones](x.md#dashboard) do not. No such word here.",
        "Set strict mode (dashboard: Security, then Policies, Mode: Strict); `db:write` runs. See [the guide](docs/dashboard.md)!",
        "### A dashboard heading",
        "Dashboard at `localhost:3000`",
        "## Install",
        "The dashboard after the section.",
    ])
    assert dashboard_sentences(markdown) == [
        "Self-hosted: use your dashboard instead.",
        "It prints `a. b` on the dashboard's `/device` page; older ones do not.",
        "Set strict mode (dashboard: Security, then Policies, Mode: Strict); `db:write` runs.",
        "Dashboard at `localhost:3000`",
    ]
    rows = (Row(sentence="Self-hosted: use your dashboard instead.", names_only="a link"), Row(sentence="Gone.", labels=("X",)))
    assert rows_against(dashboard_sentences(markdown), rows) == (
        [
            "It prints `a. b` on the dashboard's `/device` page; older ones do not.",
            "Set strict mode (dashboard: Security, then Policies, Mode: Strict); `db:write` runs.",
            "Dashboard at `localhost:3000`",
        ],
        ["Gone."],
    )


def test_each_row_names_labels_of_its_sentence_or_says_what_it_names_instead():
    assert len({row.sentence for row in ROWS}) == len(ROWS), "ROWS lists a sentence twice"
    named = set()
    for row in ROWS:
        assert DASHBOARD.search(row.sentence), f'a row\'s sentence has no word "dashboard": {row.sentence}'
        assert bool(row.labels) != bool(row.names_only.strip()), (
            f"a row names labels, or says in names_only what it names instead, not both and not neither: {row.sentence}"
        )
        assert "\n" not in row.names_only
        for label in row.labels:
            assert re.search(rf"(?<!\w){re.escape(label)}(?!\w)", row.sentence), (
                f'the row names the label "{label}", which its sentence does not have: {row.sentence}'
            )
        for pair in row.together:
            assert len(pair) == 2 and set(pair) <= set(row.labels), f"{pair} is not a pair of the row's labels"
        named.update(row.labels)
        named.update(row.together)
    assert set(HELD_ELSEWHERE) <= named, (
        f"HELD_ELSEWHERE lists what no row names: {sorted(map(str, set(HELD_ELSEWHERE) - named))}"
    )
    assert len({gap.what for gap in KNOWN_GAPS}) == len(KNOWN_GAPS), "KNOWN_GAPS lists a gap twice"
    for gap in KNOWN_GAPS:
        assert gap.what in named, f"KNOWN_GAPS lists what no row names: {gap.what}"
        assert gap.what not in HELD_ELSEWHERE, f"{gap.what} is held elsewhere; its gap belongs to that test"
        assert gap.searched.strip() and "\n" not in gap.searched, f"the gap {gap.what} needs one line saying what was searched"


def test_a_label_held_elsewhere_is_still_held_there():
    for holder in dict.fromkeys(HELD_ELSEWHERE.values()):
        path = REPO_ROOT / holder.test
        held = [str(what) for what, by in HELD_ELSEWHERE.items() if by is holder]
        assert path.is_file(), (
            f"{holder.test} is gone, so nothing holds {held}. Remove them from HELD_ELSEWHERE: this file then holds them."
        )
        text = path.read_text(encoding="utf-8")
        for mark, times in holder.marks:
            assert text.count(mark) == times, (
                f"{holder.test} should have {mark!r} {times} time(s) and has it {text.count(mark)}. It {holder.how}. "
                f"Read whether it still holds {held}: correct the mark if it does, and if not remove them "
                "from HELD_ELSEWHERE, so that this file holds them."
            )
        assert holder.how.strip() and "\n" not in holder.how


def test_the_labels_held_here_are_in_the_web_app_source_apart_from_the_known_gaps():
    unlisted, closed = judge(web_app(), ROWS, HELD_ELSEWHERE, KNOWN_GAPS)
    assert not unlisted, (
        "the Quick start of README.md names a dashboard label the web app's source does not have. "
        "Searched and not found:\n  " + "\n  ".join(unlisted)
    )
    assert not closed, (
        "KNOWN_GAPS lists a gap that is no longer one (the source has it now, or this file no longer holds it). "
        "Remove it from the list:\n  " + "\n  ".join(closed)
    )


def test_the_search_is_not_empty_handed():
    app = web_app()
    made_up = "Zorblat Quux Enforcement Panel"
    assert files_showing(app, made_up) == []
    assert is_missing(app, made_up)
    assert is_missing(app, (made_up, "Strict")) and is_missing(app, ("Global Enforcement Mode", made_up))
    row = Row(sentence=f"Open {made_up} in the dashboard.", labels=(made_up, "Agents"), together=((made_up, "Agents"),))
    unlisted, closed = judge(app, (row,), {}, ())
    assert len(unlisted) == 2 and all(made_up in line for line in unlisted) and closed == []

    assert len(app) > 50, f"the search read {len(app)} files under apps/web"
    assert not [f for f in app if "node_modules" in f or "/.next/" in f or ".test." in f or f.startswith("apps/web/tests/")]
    real = [label for r in ROWS for label in r.labels]
    found = {label: files_showing(app, label) for label in real}
    assert any(found.values()), f"the search found none of the labels the README names: {real}"
    for label, files in found.items():
        for file in files:
            source = (REPO_ROOT / file).read_text(encoding="utf-8")
            assert label in source, f"{file} was reported to show {label!r} and does not have it"


def test_a_label_is_found_only_as_a_whole_visible_string():
    page = "\n".join([
        'import { Agents } from "@/lib/agents";',
        "// the old menu said 'Policies'",
        "/* <b>Violations</b> and \"Alerts\" */",
        "export default function SecurityPage({ strictMode }: { strictMode: boolean }) {",
        "  const tabs = [{ name: \"Security\" }, { name: 'MCP servers' }, { name: `Developers` }];",
        "  return (",
        "    <div className=\"Strict\">",
        "      {/* Global Enforcement Mode Toggle */}",
        "      <h3 className=\"text-xl\">Global Enforcement Mode</h3>",
        "      <span>{strictMode ? 'Strict' : 'Monitoring'}</span>",
        "      <p>Don't see it? Enable Strict Mode</p>",
        "      <a href=\"https://example.com/docs\">SDK &amp; docs</a>",
        "      <b>",
        "        All",
        "        agents",
        "      </b>",
        "    </div>",
        "  );",
        "}",
    ])
    strings = visible_strings(page)
    for shown in ["Security", "MCP servers", "Developers", "Global Enforcement Mode", "Strict", "Monitoring", "SDK & docs", "All agents"]:
        assert shown in strings, f"{shown!r} is a whole visible string of the page"
    for not_shown in [
        "Agents",                          # an identifier
        "SecurityPage", "strictMode",      # identifiers that hold a label
        "Policies", "Violations", "Alerts",  # in comments
        "Global Enforcement Mode Toggle",  # a JSX comment
        "Strict Mode", "Mode", "Enable",   # parts of a longer text
        "strict", "STRICT",                # another case
    ]:
        assert not_shown not in strings, f"{not_shown!r} is no whole visible string of the page"

    app = {"a/page.tsx": strings, "b/menu.ts": visible_strings('export const tabs = [{ name: "Policies" }, { name: "Strict" }];')}
    assert files_showing(app, "Policies") == ["b/menu.ts"]
    assert files_showing(app, "Global Enforcement Mode", "Strict") == ["a/page.tsx"]
    assert not is_missing(app, ("Global Enforcement Mode", "Strict"))
    assert is_missing(app, ("Global Enforcement Mode", "Policies")), "a setting and its value in two files are no pair"


def test_a_gap_fails_until_it_is_listed_and_a_listed_gap_fails_once_it_closes():
    app = {"a/page.tsx": {"Agents", "Global Enforcement Mode"}, "b/menu.ts": {"Strict"}}
    row = Row(
        sentence="In the dashboard: Agents, Rules, Global Enforcement Mode: Strict.",
        labels=("Agents", "Rules", "Global Enforcement Mode", "Strict"),
        together=(("Global Enforcement Mode", "Strict"),),
    )
    pair = ("Global Enforcement Mode", "Strict")
    assert held_here((row,), {"Agents": NAVIGATION, pair: CONTROL}) == ["Rules", "Global Enforcement Mode", "Strict"]

    unlisted, closed = judge(app, (row,), {}, ())
    assert unlisted == [describe("Rules"), describe(pair)] and closed == []
    gaps = (Gap(what="Rules", searched="x"), Gap(what=pair, searched="x"))
    assert judge(app, (row,), {}, gaps) == ([], [])
    # Another test holds it: its absence is that test's to report, and a gap listed here for it is stale.
    assert judge(app, (row,), {"Rules": NAVIGATION, pair: CONTROL}, ()) == ([], [])
    assert judge(app, (row,), {"Rules": NAVIGATION}, gaps) == ([], [describe("Rules")])
    # The source gains the label and the pair: both listed gaps have closed.
    mended = {"a/page.tsx": {"Agents", "Rules", "Global Enforcement Mode", "Strict"}}
    assert judge(mended, (row,), {}, gaps) == ([], [describe("Rules"), describe(pair)])
    assert "Rules" in describe("Rules") and "apps/web" in describe("Rules") and "\n" not in describe(pair)
