"""
Every command and flag the aim-sdk CLI accepts can be found by a new user: it
has a description in the CLI's own help, and a Markdown file of the repository
names it.

The other direction, that what the Markdown names is something the CLI accepts,
is held by three tests in sdk/typescript/tests: outer-markdown-aim-sdk-cli,
markdown-aim-sdk-flag-values and markdown-aim-sdk-positionals.

THE CLI. The parser cli.main() builds, taken from it before it parses anything.
Every command, every subcommand below it, and every spelling of every flag
(`--force` and `-f` are two) is held. `--help` of each parser and the program's
`--version` (`-V`) are left out.

HELP. A description is the `help` of the command or flag. A flag hidden from the
help (argparse.SUPPRESS) has none.

THE MARKDOWN. Every Markdown file git tracks, changelogs included. Commands are
looked for where the three tests above look: in fenced code blocks (lines ending
in a backslash joined to the next) and inline code spans, where a command can
stand. The npm package's program, `npx @opena2a/aim-sdk`, is another program.
- A command is named by `aim-sdk <command>`.
- A flag is named on a command line of its command, `aim-sdk <command> --flag`,
  or in a code span that starts with a flag, in a paragraph, list item or table
  row that names that command and no other command of aim-sdk. Where several
  are named, or in a fenced block, only the command line says whose flag it is.

NO_HELP_TEXT and NOT_IN_THE_MARKDOWN list today's gaps. One that is not listed
fails, and so does an entry that is no longer a gap.
"""
import argparse
import re
import subprocess
from pathlib import Path
from unittest import mock

import pytest

from aim_sdk import cli

REPO_ROOT = Path(__file__).resolve().parents[3]

# Commands and flags without a description in the CLI's help.
NO_HELP_TEXT = [
    # Hidden on purpose: `init` defines it only to refuse it, because a token
    # on the command line is visible in the process list and shell history.
    "aim-sdk init --token",
]

# Commands and flags no Markdown file names.
NOT_IN_THE_MARKDOWN = []


# ---------------------------------------------------------------- the CLI

class _Parser(Exception):
    """Carries the CLI's parser out of main() before it parses anything."""


def _cli_parser():
    def stop(parser, *args, **kwargs):
        raise _Parser(parser)

    with mock.patch.object(argparse.ArgumentParser, "parse_args", stop):
        with pytest.raises(_Parser) as built:
            cli.main()
    return built.value.args[0]


def _described(text):
    return bool(text and text.strip() and text != argparse.SUPPRESS)


def _accepted(parser, path=()):
    """{(command path, flag or None): whether the help describes it}"""
    found = {}
    for action in parser._actions:
        if isinstance(action, argparse._SubParsersAction):
            # argparse keeps a command's help apart from its parser, under the
            # command's first name; an alias is another name of the same parser.
            described = {id(action.choices[choice.dest]): _described(choice.help)
                         for choice in action._choices_actions}
            for name, command in action.choices.items():
                found[path + (name,), None] = described.get(id(command), False)
                found.update(_accepted(command, path + (name,)))
        elif isinstance(action, argparse._HelpAction) or (not path and "--version" in action.option_strings):
            continue
        else:
            for flag in action.option_strings:
                found[path, flag] = _described(action.help)
    return found


def _written(entry):
    path, flag = entry
    return " ".join(["aim-sdk", *path, *([flag] if flag else [])])


# ---------------------------------------------------------------- the Markdown

_FENCE = re.compile(r"[\s>]*(?:(?:[-*+]|\d+[.)])\s+)?(`{3,}|~{3,})([^`]*)$")
# A blank line, heading, list item, quote or table row ends the paragraph before it.
_NEW_BLOCK = re.compile(r"\s*(?:$|#|[-*+]\s|\d+[.)]\s|>|\|)")
_SPAN = re.compile(r"(?<!`)(`+)(?!`)(.*?[^`])\1(?!`)", re.DOTALL)

_PROGRAM = re.compile(r"(?<![\w@/.-])(?:(?:[\w.~-]*/)*bin/)?aim-sdk(?=\s)")
# What may stand before `aim-sdk` for it to be a command.
_COMMAND_PLACE = re.compile(
    r"""(?:^|[\n;&|({"']|:\s|\brun\s)\s*"""
    r"""(?:(?:[$>%!]|\w+=(?:"[^"]*"|'[^']*'|[^\s"'])*|sudo|env|exec|time|if|then|else|do|while|until"""
    r"""|uvx|pipx\ run|uv\ run)\s+)*$""",
    re.IGNORECASE)
_COMMAND_END = re.compile(r"[;|]|&&|\s#|(?<![\w@/.-])aim-sdk\s")
_FLAG = re.compile(r"--?[A-Za-z][\w-]*")


def _blocks(markdown):
    """(prose, pieces of code) of each block: a paragraph's code spans, or one fenced command line."""
    fence, code, paragraph = None, [], []

    def spans():
        return True, [span[2] for span in _SPAN.finditer("\n".join(paragraph))]

    for line in markdown.splitlines():
        mark = _FENCE.match(line)
        if fence:
            if mark and mark[1].startswith(fence) and not mark[2].strip():
                fence = None
            else:
                code.append(re.sub(r"\\\s*$", "", line))
                if re.search(r"\\\s*$", line):
                    continue
            if code:
                yield False, [" ".join(code)]
            code = []
        elif mark:
            yield spans()
            fence, paragraph = mark[1], []
        else:
            if _NEW_BLOCK.match(line):
                yield spans()
                paragraph = []
            paragraph.append(line)
    yield spans()
    if code:
        yield False, [" ".join(code)]


def _words(text):
    """The words of a command line, without quotes, usage brackets and the punctuation of a sentence."""
    return [word for word in (raw.strip("\"'[]()").rstrip(".,:!?\"'") for raw in text.split()) if word]


def _flags(words):
    return [match[0] for match in map(_FLAG.match, words) if match]


def _command_lines(code, commands):
    """(command path, flags) of each aim-sdk command line in a piece of code."""
    for program in _PROGRAM.finditer(code):
        before = code[:program.start()]
        if re.search(r"(?:^|\s)#", before) or not _COMMAND_PLACE.search(before):
            continue
        words = _words(_COMMAND_END.split(code[program.end():], maxsplit=1)[0])
        path = ()
        for i, word in enumerate(words):
            if path + (word,) in commands:
                path += (word,)
            elif not path and not word.startswith("-") and not (i and words[i - 1].startswith("-")):
                break  # a version, or a command the CLI does not have
        else:
            if words:
                yield path, _flags(words)


def _named(markdown, commands):
    """What a document names, as (command path, flag or None)."""
    found = set()
    for prose, pieces in _blocks(markdown):
        lines = [line for code in pieces for line in _command_lines(code, commands)]
        for path, flags in lines:
            found.update((path[:end], None) for end in range(1, len(path) + 1))
            found.update((path, flag) for flag in flags)
        paths = {path for path, _ in lines}
        if prose and len(paths) == 1:
            path = paths.pop()
            for code in pieces:
                if _FLAG.match(code):
                    found.update((path, flag) for flag in _flags(_words(code)))
    return found


def _tracked_markdown():
    listed = subprocess.run(
        ["git", "ls-files", "-z", "--", "*.md", "*.mdx"], cwd=REPO_ROOT, capture_output=True, check=True)
    paths = [REPO_ROOT / name for name in listed.stdout.decode("utf-8").split("\0") if name]
    return [path.read_text(encoding="utf-8") for path in paths if path.is_file()]


# ---------------------------------------------------------------- the check

def _without_help(parser):
    return sorted(_written(entry) for entry, described in _accepted(parser).items() if not described)


def _not_named(parser, documents):
    accepted = _accepted(parser)
    commands = {path for path, flag in accepted if flag is None}
    named = set().union(*(_named(document, commands) for document in documents))
    return sorted(_written(entry) for entry in accepted if entry not in named)


def _assert_listed(gaps, listed, name, lacks):
    new = sorted(set(gaps) - set(listed))
    closed = sorted(set(listed) - set(gaps))
    assert not new, f"{lacks}: {new}. Add it, or list the gap in {name}."
    assert not closed, f"no longer a gap (or no longer in the CLI), remove from {name}: {closed}"
    assert len(listed) == len(set(listed)), f"{name} lists an entry twice"


def test_every_command_and_flag_has_help_text_or_is_a_listed_gap():
    _assert_listed(_without_help(_cli_parser()), NO_HELP_TEXT, "NO_HELP_TEXT",
                   "no description in the CLI's help")


def test_every_command_and_flag_is_named_in_the_markdown_or_is_a_listed_gap():
    _assert_listed(_not_named(_cli_parser(), _tracked_markdown()), NOT_IN_THE_MARKDOWN, "NOT_IN_THE_MARKDOWN",
                   "named in no Markdown file")


# ---------------------------------------------------------------- the check itself

def _sample_parser():
    parser = argparse.ArgumentParser(prog="aim-sdk")
    parser.add_argument("--version", "-V", action="version", version="1", help="Show the version")
    commands = parser.add_subparsers(dest="command")
    login = commands.add_parser("login", help="Sign in")
    login.add_argument("--url", help="The server")
    login.add_argument("--force", "-f", action="store_true", help="Sign in again")
    login.add_argument("--hidden", help=argparse.SUPPRESS)
    login.add_argument("--blank", help=" ")
    agent = commands.add_parser("agent")
    agent.add_subparsers().add_parser("list", help="List the agents").add_argument("--json")
    return parser


def test_the_cli_is_read_from_its_parser():
    accepted = {_written(entry) for entry in _accepted(_cli_parser())}
    assert {"aim-sdk login", "aim-sdk login --force", "aim-sdk login -f", "aim-sdk demo --url"} <= accepted
    assert not {entry for entry in accepted if re.search(r" (?:--help|-h|--version|-V)$", entry)}


def test_a_missing_description_is_found():
    assert _without_help(_sample_parser()) == [
        "aim-sdk agent", "aim-sdk agent list --json", "aim-sdk login --blank", "aim-sdk login --hidden"]


@pytest.mark.parametrize("markdown, names", [
    ("```bash\n$ aim-sdk login --url <server> \\\n    --force  # not --blank\n```",
     ["aim-sdk login", "aim-sdk login --force", "aim-sdk login --url"]),
    ("Run `aim-sdk agent list --json`.", ["aim-sdk agent", "aim-sdk agent list", "aim-sdk agent list --json"]),
    ("`aim-sdk login` takes `--url <server>`\nand `--force` (`-f`).",
     ["aim-sdk login", "aim-sdk login --force", "aim-sdk login --url", "aim-sdk login -f"]),
    ("| `aim-sdk login` | `--force` |\n| `aim-sdk agent` | `--url` |",
     ["aim-sdk agent", "aim-sdk login", "aim-sdk login --force"]),
    # Whose flag it is cannot be told, or it is another program's.
    ("`aim-sdk login` and `aim-sdk agent list` differ in `--url`.",
     ["aim-sdk agent", "aim-sdk agent list", "aim-sdk login"]),
    ("```\naim-sdk login\ndocker compose -f x.yml up\n```", ["aim-sdk login"]),
    ("```\naim-sdk login && curl --url x\n```", ["aim-sdk login"]),
    ("`aim-sdk login`\n\n`--force`", ["aim-sdk login"]),
    # Not a command of this program.
    ("aim-sdk login, `npx @opena2a/aim-sdk login`, `aim-sdk 2.0.3`, `pip install aim-sdk login`", []),
    ("`aim-sdk logon --force`", []),
    ("```\n# aim-sdk login\n```", []),
])
def test_what_a_document_names(markdown, names):
    parser = _sample_parser()
    everything = {_written(entry) for entry in _accepted(parser)}
    assert sorted(everything - set(_not_named(parser, [markdown]))) == names


def test_a_new_gap_and_a_closed_gap_both_fail():
    _assert_listed(["aim-sdk a"], ["aim-sdk a"], "LIST", "gap")
    with pytest.raises(AssertionError, match="aim-sdk new"):
        _assert_listed(["aim-sdk a", "aim-sdk new"], ["aim-sdk a"], "LIST", "gap")
    with pytest.raises(AssertionError, match="no longer a gap"):
        _assert_listed([], ["aim-sdk a"], "LIST", "gap")
