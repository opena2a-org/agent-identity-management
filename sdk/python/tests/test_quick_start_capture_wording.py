"""
The wording in docs/captures/quick-start.txt is wording this tree prints.

The root README's quick start shows lines of that capture and links it as the
full output. sdk/typescript/tests/docs-readme-output-in-capture.test.ts holds
the README to the capture; this file holds the capture to the code. It reads
the capture and the sources, and starts no server, opens no connection and
needs no installed release.

- Every line of the capture is held, a gap, or left out under a rule named in
  LEFT_OUT. The three counts are asserted, so a change to the capture or to a
  rule shows up.
- VALUES is the one rule that separates a line's fixed wording from the values
  of that one run: each match is set aside, and what stays is wording.
- Sources are read as test_quick_start_page_output_wording.py reads them:
  string literals with docstrings, comments and Go tests left out, an f-string
  field as a break, and each Python string also as Rich prints it. A Go
  formatting verb such as `%s` is read as a break here too.
- Held: one string of sdk/python/aim_sdk is the whole line, first character to
  last, indentation aside. Where that string has a field, the line has a value,
  or words that are themselves the whole of another SDK string (`pending`,
  `strict`) or of a string of apps/backend (the reason for a denial). The class
  name Python writes before an exception's message has to be a class the named
  module defines.
- GAPS lists the lines no source holds, each with its reason. A line that is
  neither held nor listed fails, and so does a listed line that is held now or
  that the capture no longer has.

The sources are read, not run: a string counts wherever it stands in them.
test_readme_quick_start_runs_as_written.py runs the console for the register
output.
"""

import ast
import re
from functools import lru_cache

import pytest

from .test_quick_start_page_output_wording import (
    BACKEND,
    HOLE,
    PYTHON_SDK,
    REPO_ROOT,
    is_go_source,
    python_strings,
    rich_rendered,
    scan,
    squeeze,
    walk,
)

CAPTURE = REPO_ROOT / "docs" / "captures" / "quick-start.txt"

# Lines that are not output. Name of the rule -> the lines it leaves out.
LEFT_OUT = {
    "blank line": re.compile(r"\s*"),
    "prompt": re.compile(r"(?:>>>|\.\.\.)(?: .*)?"),  # what the reader types, not what is printed
}

# The values of one run, set aside in this order. All else in a line is wording.
VALUES = [
    ("a name in quotes", re.compile(r"(?<=(?<!\w)')[^']+(?='(?!\w))")),
    ("a date, with or without a time", re.compile(r"\b\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2})?Z?)?")),
    ("a file path", re.compile(r"(?<!\S)(?:~|\.{1,2})?/[^\s,;)]+")),
    ("a shortened id", re.compile(r"\b[0-9a-f]{8}\.{3}(?:[0-9a-f]{4}\b)?")),
    ("a list of capabilities", re.compile(r"\[[a-z]\w*:\w+(?: [a-z]\w*:\w+)*\]")),
    ("a capability", re.compile(r"\b[a-z]\w*:\w+")),
    ("an agent's name or type", re.compile(r"\b[a-z0-9]+(?:[-_][a-z0-9]+)+\b")),
    ("a percentage", re.compile(r"\b\d+(?:\.\d+)?%")),
    ("a version", re.compile(r"\b\d+(?:\.\d+)+\b")),
]

# Line of the capture no source holds -> why.
GAPS = {
    "  ✓ Registered db:write (medium)":
        "The aim-sdk 2.0.3 release on PyPI printed this line; this tree's console prints `[OK] Registered`, "
        "and does not print it for a capability request the server leaves pending.",
}

HELD_COUNT = 8
GAP_COUNT = 1
LEFT_OUT_COUNTS = {"blank line": 2, "prompt": 7}


# ---------------------------------------------------------------------------
# The capture


def capture_lines():
    return CAPTURE.read_text(encoding="utf-8").splitlines()


def left_out_by(line):
    """The name of the rule that leaves the line out, or None."""
    return next((name for name, pattern in LEFT_OUT.items() if pattern.fullmatch(line)), None)


def wording(line):
    """The line's fixed wording, each value of the run a HOLE."""
    for _, pattern in VALUES:
        line = pattern.sub(HOLE, line)
    return squeeze(line)


# ---------------------------------------------------------------------------
# The sources


def has_words(string):
    return any(c.isalpha() for c in string)


@lru_cache(maxsize=None)
def sdk_strings():
    found = set()
    for path in walk(PYTHON_SDK, lambda p: p.suffix == ".py"):
        strings = python_strings(path.read_text(encoding="utf-8"))
        found.update(map(squeeze, strings))
        found.update(squeeze(rich_rendered(string)) for string in strings)
    return frozenset(found - {""})


@lru_cache(maxsize=None)
def backend_strings():
    def verbs_as_holes(string):
        return re.sub(r"%(?:%|[-+# 0]*\d*(?:\.\d+)?[a-zA-Z])", lambda m: "%" if m[0] == "%%" else HOLE, string)

    found = set()
    for path in walk(BACKEND, is_go_source):
        strings, _ = scan(path.read_text(encoding="utf-8"), raw_backtick=True)
        found.update(squeeze(verbs_as_holes(string)) for string in strings)
    return frozenset(filter(has_words, found))


RAISED = re.compile(r"(aim_sdk(?:\.\w+)*)\.(\w+): ")


def without_exception_name(line):
    """The line without the `module.Class: ` Python writes before an exception's
    message, when that module of the SDK defines that class."""
    raised = RAISED.match(line)
    if not raised:
        return line
    module = PYTHON_SDK.parent.joinpath(*raised[1].split(".")).with_suffix(".py")
    if not module.is_file():
        return line
    classes = {n.name for n in ast.parse(module.read_text(encoding="utf-8")).body if isinstance(n, ast.ClassDef)}
    return line[raised.end():] if raised[2] in classes else line


# ---------------------------------------------------------------------------
# Held


def is_whole(text, parts, fillers):
    """Whether `text` is `parts` in order, start to end, with one of `fillers` between each two."""
    if not text.startswith(parts[0]):
        return False
    text = text[len(parts[0]):]
    if len(parts) == 1:
        return not text
    return any(
        text[:end] in fillers and is_whole(text[end:], parts[1:], fillers)
        for end in range(1, len(text) + 1)
    )


def is_held(text, sdk, backend):
    """Whether one SDK string with words of its own prints the wording `text`, whole."""
    fillers = sdk | backend | {HOLE}
    return any(is_whole(text, string.split(HOLE), fillers) for string in sdk if has_words(string))


def survey(lines, sdk, backend):
    """(held lines, lines no source holds, {rule: lines it leaves out})"""
    held, not_held, left_out = [], [], {name: [] for name in LEFT_OUT}
    for line in lines:
        rule = left_out_by(line)
        if rule:
            left_out[rule].append(line)
        elif is_held(wording(without_exception_name(line)), sdk, backend):
            held.append(line)
        else:
            not_held.append(line)
    return held, not_held, left_out


def survey_now():
    return survey(capture_lines(), sdk_strings(), backend_strings())


# ---------------------------------------------------------------------------
# The capture against the sources


def test_every_line_is_held_by_a_source_or_listed_as_a_gap():
    _, not_held, _ = survey_now()
    unlisted = [line for line in not_held if line not in GAPS]
    assert not unlisted, (
        "docs/captures/quick-start.txt has lines this tree's sources do not print "
        "(capture the call again, or list the line in GAPS with its reason):\n" + "\n".join(unlisted)
    )


def test_every_listed_gap_is_still_a_gap():
    held, not_held, _ = survey_now()
    now_held = [line for line in GAPS if line in held]
    assert not now_held, "GAPS lists lines a source prints now (drop them):\n" + "\n".join(now_held)
    gone = [line for line in GAPS if line not in held + not_held]
    assert not gone, "GAPS lists lines the capture does not have (drop them):\n" + "\n".join(gone)
    assert all(reason.strip() for reason in GAPS.values()), "each gap needs its reason"


def test_every_line_is_counted():
    held, not_held, left_out = survey_now()
    assert {rule: len(lines) for rule, lines in left_out.items()} == LEFT_OUT_COUNTS
    assert (len(held), len(not_held)) == (HELD_COUNT, GAP_COUNT)
    assert HELD_COUNT + GAP_COUNT + sum(LEFT_OUT_COUNTS.values()) == len(capture_lines())


# ---------------------------------------------------------------------------
# The method


def test_a_held_line_with_any_one_word_changed_is_not_held():
    sdk, backend = sdk_strings(), backend_strings()
    for line in survey_now()[0]:
        text = wording(without_exception_name(line))
        words = list(re.finditer(r"[^\W\d_]+", text))
        assert words, f"no wording is left to hold in {line!r}"
        for word in words:
            changed = f"{text[:word.end()]}x{text[word.end():]}"
            assert not is_held(changed, sdk, backend), f"held with {word[0]!r} changed: {line!r}"


def test_the_backend_holds_the_reason_for_the_denial_and_no_other_line():
    held = survey_now()[0]
    without_backend = survey(capture_lines(), sdk_strings(), frozenset())[0]
    lost = [line for line in held if line not in without_backend]
    assert len(lost) == 1 and lost[0].startswith("aim_sdk.exceptions.ActionDeniedError: AIM denied "), lost


def test_a_gap_a_source_comes_to_print_is_held():
    sdk = sdk_strings() | {f"✓ Registered {HOLE} ({HOLE})"}
    assert all(is_held(wording(line), sdk, backend_strings()) for line in GAPS)


def test_an_exception_the_sdk_does_not_define_keeps_its_name():
    assert without_exception_name("aim_sdk.exceptions.ActionDeniedError: no") == "no"
    for line in ("aim_sdk.exceptions.NoSuchError: no", "aim_sdk.no_such_module.ActionDeniedError: no"):
        assert without_exception_name(line) == line


@pytest.mark.parametrize("line, fixed", [
    ("[OK] Agent registered: my-first-agent", "[OK] Agent registered: *"),
    ("  ID: dbb0c4b4...a56a  Type: ai_agent  Version: 1.0.0", "ID: * Type: * Version: *"),
    ("  Status: ○ pending  Trust: 59%", "Status: ○ pending Trust: *"),
    ("revoked (new id: 69d423bb...)", "revoked (new id: *)"),
    ("capability 'db:write' (allowed: [db:read mcp:call])", "capability '*' (allowed: *)"),
    ("your organization's mode, not the agent's", "your organization's mode, not the agent's"),
    ("Saved ~/.aim/agents.json on 2026-10-16 14:32", "Saved * on *"),
])
def test_wording_sets_the_values_aside(line, fixed):
    assert wording(line) == fixed.replace("*", HOLE)
