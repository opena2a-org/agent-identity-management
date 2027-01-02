"""
No script of the repository writes under a fixed temporary path that is not
listed here with a reason.

Several tasks may run the same script on one machine at the same time. A file
with a fixed name in the system's temporary folder is one file for all of them,
and on a shared host another user can create that name first. A script makes its
files under the temporary folder it was given instead: mktemp, TMPDIR,
os.tmpdir() or Python's tempfile.

What is read: every shell, Node and Python file below a folder named scripts,
anywhere in the tree. Dependency folders and build output are left out, and so
are the test files, by name; test_tests_name_no_fixed_tmp.py is about those.

What is found: a line whose literal path under /tmp, /var/tmp or /private/tmp is
created or written. That is a shell redirection, an argument of a command that
writes (tee, cp, mkdir, mktemp, ...), the value of an output flag, a call that
writes in Node or Python, or a command line that Node or Python runs. A literal
that is first put in a variable is found on the line that holds the literal,
when the same file writes to that variable. Comments, text that is printed and
paths that are only read are not found.

What is not seen: a path that reaches the write through a function's positional
parameter, a file written in the current folder after a cd, a writing command or
call that the tables below do not name, and a second line of the same file with
exactly the text of a listed one.
"""

import os
import re
from pathlib import Path
from typing import NamedTuple

import pytest

from .test_tests_name_no_fixed_tmp import BEFORE_REGEX, LEFT_OUT, REGEX, TMP

# ---------------------------------------------------------------------------
# The exceptions: (file, text of the line, one sentence)
# ---------------------------------------------------------------------------
# The sentence says why the line is harmless, or that it is a gap to mend.

EXCEPTIONS = [
    ("infrastructure/scripts/bootstrap-azure.sh",
     f'CREDS_FILE="{TMP}/aim-production-creds-$(date +%Y%m%d).txt"',
     "A gap to mend: the production credentials are written to a name anyone on the host can guess and create first."),
]

# ---------------------------------------------------------------------------
# The files that are read
# ---------------------------------------------------------------------------

SCRIPT = re.compile(r"\.(?:sh|bash|mjs|js|cjs|ts|py)$")
TEST_FILE = re.compile(r"^test[-_]|\.test\.[^.]+$")


def repo_root(start=Path(__file__)):
    """The nearest folder above `start` that holds the repository's parts."""
    for folder in Path(start).resolve().parents:
        if all((folder / part).is_dir() for part in ("scripts", "apps/backend", "sdk/python")):
            return folder
    raise AssertionError(f"the repository's root is not found above {start}")


def files_read(root):
    """The script files of the tree at `root`, as paths relative to it."""
    files = []
    for parent, dirs, names in os.walk(root):
        dirs[:] = sorted(d for d in dirs if d not in LEFT_OUT and d != ".git")
        folder = Path(parent).relative_to(root)
        if "scripts" in folder.parts:
            files += [
                (folder / name).as_posix() for name in sorted(names)
                if SCRIPT.search(name) and not TEST_FILE.search(name)
            ]
    return sorted(files)


# ---------------------------------------------------------------------------
# Paths
# ---------------------------------------------------------------------------
# A lookup takes the name of a variable and returns the lines of the fixed
# literals the variable may hold.

FIXED = re.compile(rf"(?:/private|/var)?{TMP}(?:/|$)")


def _closing_brace(text, at):
    """The position after the brace that closes the one at `at`."""
    depth = 0
    for index in range(at, len(text)):
        depth += {"{": 1, "}": -1}.get(text[index], 0)
        if depth == 0:
            return index + 1
    return len(text)


def path_lines(text, line, lookup):
    """The lines of the fixed literals that the path `text`, on `line`, begins with."""
    if FIXED.match(text):
        return {line}
    if text.startswith("${"):
        end = _closing_brace(text, 1)
        inner = text[2:end - 1]
        default = re.match(r"(\w+):?[-=](.*)", inner, re.DOTALL)
        if default:
            found = lookup(default[1])
            # The fallback for TMPDIR stands for the folder the run was given.
            return found if default[1] == "TMPDIR" else found | path_lines(default[2] + text[end:], line, lookup)
        name = re.match(r"(?:\w+\.)*(\w+)", inner)
    else:
        name = re.match(r"\$(\w+)", text)
    return lookup(name[1]) if name else set()


def _lookup_in(values, lines_of, outer=lambda name: set()):
    """A lookup in {name: [value]}; a name that is defined by itself ends there."""
    open_names = set()

    def lookup(name):
        if name in open_names:
            return set()
        open_names.add(name)
        try:
            return outer(name).union(*(lines_of(value, lookup) for value in values.get(name, [])))
        finally:
            open_names.remove(name)

    return lookup


# ---------------------------------------------------------------------------
# Shell
# ---------------------------------------------------------------------------


def _plain(text):
    """`text` with its backslash escapes replaced by what they stand for."""
    return re.sub(r"\\(.)", lambda m: {"n": "\n", "t": "\t", "\n": ""}.get(m[1], m[1]), text, flags=re.DOTALL)


class Word(NamedTuple):
    text: str
    line: int


class Command:
    def __init__(self):
        self.words = []
        self.targets = []  # of its output redirections
        self.piped = False


OPERATOR = re.compile(r"&>>|&>|<<<|<<-|<<|>>|>\||>&|<&|<>|>|<")
WRITES_TO = {">", ">>", ">|", ">&", "&>", "&>>", "<>"}
ASSIGNMENT = re.compile(r"(\w+)\+?=(.*)", re.DOTALL)
BEFORE_COMMAND = {
    "if", "then", "elif", "else", "do", "while", "until", "!", "{", "time", "exec", "command", "sudo", "env", "nohup",
    "export", "local", "declare", "readonly", "typeset",
}
# Commands whose arguments are text or are only read.
NO_WRITE = re.compile(
    r"(?:echo|printf|e?grep|rg|test|\[\[?|cat|type|which|set|log\w*|info|warn\w*|err\w*|die|fail\w*|ok|pass\w*"
    r"|success|note|say|print_\w+|usage|abort|step|header|debug)$"
)
ALL_ARGUMENTS = {"mkdir", "touch", "tee", "truncate", "mkfifo", "mktemp"}
LAST_ARGUMENT = {"cp", "mv", "install", "ln", "rsync", "scp", "ditto"}
PACKAGE_MANAGERS = {"npm", "pnpm", "yarn", "pip", "pip3", "go", "brew", "apt", "apt-get", "apk", "playwright"}
GO_FOLDERS = {"GOBIN", "GOPATH", "GOCACHE", "GOMODCACHE"}  # variables that tell go where to write
RUNNERS = {"sh", "bash", "zsh", "dash", "ksh", "eval", "trap", "ssh", "awk", "gawk"}
CODE_RUNNERS = {"python": True, "python3": True, "node": False}
OUTPUT_PARTS = {
    "out", "output", "outfile", "outdir", "outputfile", "keyout", "log", "logfile", "dest", "destination", "target",
    "prefix", "junitxml", "jar", "coverprofile", "cpuprofile", "memprofile", "pidfile", "iidfile", "cidfile",
}


def read_shell(text, line, commands, at=0, nested=False):
    """Append the commands of `text` from `at` on; the position where they end."""
    command, operator, word, word_at = Command(), None, None, 0
    depth, heredocs = 0, []

    def line_at(position):
        return line + text.count("\n", 0, position)

    def end_word():
        nonlocal word, operator
        if word is not None:
            ended = Word(word, line_at(word_at))
            if operator in WRITES_TO:
                command.targets.append(ended)
            elif operator in ("<<", "<<-"):
                heredocs.append((word, command))
            elif operator is None:
                command.words.append(ended)
            operator = word = None

    def end_command():
        nonlocal command, operator
        end_word()
        operator = None
        if command.words or command.targets:
            commands.append(command)
        command = Command()

    def expansion(position):
        """The text of the expansion at `position` and the position after it."""
        if text.startswith("$((", position):
            end = text.find("))", position)
            return "$(())", len(text) if end < 0 else end + 2
        if text.startswith("$(", position):
            return "$()", read_shell(text, line, commands, position + 2, nested=True)
        if text[position] == "`":
            end = text.find("`", position + 1)
            end = len(text) if end < 0 else end
            read_shell(text[position + 1:end], line_at(position), commands)
            return "$()", end + 1
        if text.startswith("${", position):
            end = _closing_brace(text, position + 1)
            return text[position:end], end
        return "$", position + 1

    while at < len(text):
        char, start, piece = text[at], at, None
        if char == "\\":
            piece, at = ("" if text[at + 1:at + 2] == "\n" else text[at + 1:at + 2]), at + 2
            if not piece and word is None:
                continue
        elif char == "'":
            end = text.find("'", at + 1)
            end = len(text) if end < 0 else end
            piece, at = text[at + 1:end], end + 1
        elif text.startswith("$'", at):
            quoted = re.compile(r"\$'((?:[^'\\]|\\.)*)'?", re.DOTALL).match(text, at)
            piece, at = _plain(quoted[1]), quoted.end()
        elif char == '"':
            piece, at = "", at + 1
            while at < len(text) and text[at] != '"':
                if text[at] == "\\" and text[at + 1:at + 2] in ('"', "\\", "$", "`"):
                    more, at = text[at + 1], at + 2
                elif text[at] in "$`":
                    more, at = expansion(at)
                else:
                    more, at = text[at], at + 1
                piece += more
            at += 1
        elif char in "$`":
            piece, at = expansion(at)
        elif char == "#" and word is None:
            end = text.find("\n", at)
            at = len(text) if end < 0 else end
            continue
        elif OPERATOR.match(text, at):
            if text[at + 1:at + 2] == "(" and char in "<>":  # a process substitution
                end_word()
                operator = None
                at = read_shell(text, line, commands, at + 2, nested=True)
                continue
            if word is not None and word.isdigit():
                word = None
            end_word()
            operator = OPERATOR.match(text, at)[0]
            at += len(operator)
            continue
        elif char == "\n":
            end_command()
            at += 1
            for delimiter, reader in heredocs:
                end = re.compile(rf"^\t*{re.escape(delimiter)}$", re.MULTILINE).search(text, at)
                body, body_line = text[at:end.start() if end else len(text)], line_at(at)
                at = end.end() if end else len(text)
                names = {Path(w.text).name for w in reader.words}
                to_file = any(not re.match(r"\d$|/dev/", t.text) for t in reader.targets)
                if names.isdisjoint({"cat"}) or to_file or reader.piped:
                    runner = next((name for name in CODE_RUNNERS if name in names), "sh")
                    shown = Command()
                    shown.words = [Word(runner, body_line), Word(body + "\n", body_line)]
                    commands.append(shown)
            heredocs.clear()
            continue
        elif char in " \t;&|()":
            if char == "|":
                command.piped = True
            end_word() if char in " \t" else end_command()
            at += 1
            depth += {"(": 1, ")": -1}.get(char, 0)
            if nested and depth < 0:
                return at
            continue
        else:
            piece, at = char, at + 1
        if word is None:
            word, word_at = "", start
        word += piece
    end_command()
    return at


def _flag_values(words):
    """The values of the flags that name an output."""
    for index, (text, line) in enumerate(words):
        flag, equals, value = text.partition("=")
        glued = re.match(r"-[A-Za-z]*[oO](?=[/$])", text)
        if glued:
            yield Word(text[glued.end():], line)
        elif re.match(r"-[A-Za-z]*[oO]$", flag) or (
            flag.startswith("-") and not OUTPUT_PARTS.isdisjoint(re.split(r"[-.]", flag.lower()))
        ):
            if equals:
                yield Word(value, line)
            else:
                yield from words[index + 1:index + 2]


def _written_arguments(words):
    """The words of a command that name what it creates or writes."""
    names = [Path(word.text).name for word in words]
    first = 0
    while first < len(words) and (names[first] in BEFORE_COMMAND or ASSIGNMENT.match(words[first].text)):
        first += 1
    if first < len(words) and NO_WRITE.match(names[first]):
        return
    yield from _flag_values(words)
    for index in range(first, len(words)):
        name, rest = names[index], words[index + 1:]
        flags = [word.text for word in rest if word.text.startswith("-")]
        plain = [word for word in rest if not word.text.startswith("-") and word.text not in (";", "+")]
        if name == "install" and index > first and not PACKAGE_MANAGERS.isdisjoint(names[first:index]):
            return
        if name in ALL_ARGUMENTS or (name == "install" and "-d" in flags):
            yield from plain
            # mktemp --tmpdir=FOLDER
            yield from (Word(w.text.partition("=")[2], w.line) for w in rest if w.text.startswith("--tmpdir="))
        elif name in LAST_ARGUMENT:
            into = [rest[i + 1] for i, w in enumerate(rest[:-1]) if w.text in ("-t", "--target-directory")]
            into += [Word(w.text.partition("=")[2], w.line) for w in rest if w.text.startswith("--target-directory=")]
            yield from into or plain[-1:]
        elif name == "dd":
            yield from (Word(w.text[3:], w.line) for w in rest if w.text.startswith("of="))
        elif name in ("sed", "perl") and any(re.match(r"-\w*i|--in-place", flag) for flag in flags):
            yield from plain
        elif name == "git" and not {"clone", "init", "worktree"}.isdisjoint(names[index:]):
            yield from plain
        elif name == "zip":
            yield from plain[:1]
        elif name in ("tar", "unzip", "wget"):
            creates = name == "tar" and any(re.match(r"-?[a-zA-Z]*c[a-zA-Z]*$", w.text) for w in rest[:1])
            into = {"tar": r"-C$|--directory$", "unzip": r"-d$", "wget": r"-P$"}[name]
            value_of = r"-?[a-zA-Z]*f$" if creates else into
            yield from (rest[i + 1] for i, w in enumerate(rest[:-1]) if re.match(value_of, w.text))
        else:
            continue
        return


def command_lines(command, lookup):
    """The lines of the fixed literals that one command creates or writes."""
    found = set()
    assigned = [(ASSIGNMENT.match(word.text), word.line) for word in command.words]
    folders = [Word(match[2], line) for match, line in assigned if match and match[1] in GO_FOLDERS]
    for word in [*command.targets, *folders, *_written_arguments(command.words)]:
        found |= path_lines(word.text, word.line, lookup)
    names = {Path(word.text).name for word in command.words}
    for word in command.words:
        if re.search(r"[\s(>]", word.text):
            if not RUNNERS.isdisjoint(names) or {"-c", "-lc", "-ec"} & names and names.isdisjoint(CODE_RUNNERS):
                found |= shell_lines(word.text, word.line, lookup)
            for runner in names & CODE_RUNNERS.keys():
                found |= code_lines(word.text, CODE_RUNNERS[runner], word.line)
    return found


def shell_lines(source, line=1, outer=lambda name: set()):
    """The lines of the fixed literals that a shell source creates or writes."""
    commands, values = [], {}
    read_shell(source, line, commands)
    for command in commands:
        words = command.words
        for index, word in enumerate(words):
            assigned = ASSIGNMENT.match(word.text)
            if assigned and all(ASSIGNMENT.match(w.text) or w.text in BEFORE_COMMAND or w.text[:1] == "-"
                                for w in words[:index]):
                values.setdefault(assigned[1], []).append(Word(assigned[2], word.line))
            for name, default in re.findall(r"\$\{(\w+):?=([^}]*)\}", word.text):
                values.setdefault(name, []).append(Word(default, word.line))
        if len(words) > 2 and words[0].text == "for":
            values.setdefault(words[1].text, []).extend(words[3:])
    lookup = _lookup_in(values, lambda word, look: path_lines(word.text, word.line, look), outer)
    return set().union(*(command_lines(command, lookup) for command in commands))


# ---------------------------------------------------------------------------
# Node and Python
# ---------------------------------------------------------------------------


class Token(NamedTuple):
    kind: str  # "string", "name" or "mark"
    text: str
    line: int


PYTHON_STRING = re.compile(
    r"([a-zA-Z]{0,2})(?:(\"\"\"|''')((?:\\.|(?!\2).)*)\2|(\"|')((?:\\.|(?!\4)[^\\\n])*)\4)", re.DOTALL
)
NODE_STRING = re.compile(r"()(?:(?!)()()|(\"|')((?:\\.|(?!\4)[^\\\n])*)\4)", re.DOTALL)
NODE_COMMENT = re.compile(r"//[^\n]*|/\*.*?\*/", re.DOTALL)
PYTHON_COMMENT = re.compile(r"#[^\n]*")
NAME = re.compile(r"[^\W\d][\w$]*|\$[\w$]*")
MARK = re.compile(r"===|!==|\?\?=|\|\|=|\*\*|//|=>|==|!=|<=|>=|:=|\+=|-=|\|\||&&|\?\?|\?\.|\.\.\.|.", re.DOTALL)


def read_code(text, python, line, tokens, at=0, nested=False):
    """Append the tokens of `text` from `at` on, without comments; the position where they end."""
    comment = PYTHON_COMMENT if python else NODE_COMMENT
    string = PYTHON_STRING if python else NODE_STRING
    depth, inner = 0, []
    while at < len(text):
        here = line + text.count("\n", 0, at)
        char = text[at]
        quoted = string.match(text, at)
        skipped = re.compile(r"\s+").match(text, at) or comment.match(text, at)
        if not skipped and not python and char == "/" and BEFORE_REGEX.search(text[max(0, at - 40):at]):
            skipped = REGEX.match(text, at)
        if skipped:
            at = skipped.end()
        elif quoted:
            prefix = quoted[1].lower()
            value = quoted[3] if quoted[2] else quoted[5]
            value = value if "r" in prefix else _plain(value)
            if "f" in prefix:  # {name} is written as the shell and Node write it
                value = re.sub(r"(?<!\{)\{([\w.]+)[^{}]*\}", r"${\1}", value)
            tokens.append(Token("string", value, here))
            at = quoted.end()
        elif char == "`" and not python:
            value, at = "", at + 1
            while at < len(text) and text[at] != "`":
                if text[at] == "\\":
                    more, at = _plain(text[at:at + 2]), at + 2
                elif text.startswith("${", at):
                    end = read_code(text, python, line, inner, at + 2, nested=True)
                    more, at = text[at:end], end
                    inner.append(Token("mark", ";", here))
                else:
                    more, at = text[at], at + 1
                value += more
            tokens.append(Token("string", value, here))
            at += 1
        else:
            name = NAME.match(text, at)
            token = Token("name" if name else "mark", (name or MARK.match(text, at))[0], here)
            at += len(token.text)
            depth += {"{": 1, "}": -1}.get(token.text, 0)
            if nested and depth < 0:
                break
            tokens.append(token)
    tokens += [Token("mark", ";", 0), *inner] if inner else []
    return at


OPENS, CLOSES = {"(", "[", "{"}, {")", "]", "}"}
ALTERNATIVES = {"||", "??", "?", ":", "or", "if", "else"}
GOES_ON = {"+", "||", "??", "?", ":", ".", "?.", "/", "=", "or", "and"}
GIVEN = {"TMPDIR", "tmpdir", "gettempdir"}
# Calls that return a path made from their first argument, and methods that
# return one made from the object they are called on.
MAKES_PATH = {"join", "Path", "PurePath", "str", "String", "abspath", "realpath", "expanduser", "normalize", "fspath"}
SAME_PATH = {"resolve", "absolute", "expanduser", "joinpath", "with_suffix", "with_name", "format", "as_posix"}

WRITES_FIRST = {
    "writeFile", "writeFileSync", "appendFile", "appendFileSync", "createWriteStream", "mkdir", "mkdirSync", "mkdtemp",
    "mkdtempSync", "truncate", "truncateSync", "outputFile", "outputFileSync", "ensureDir", "ensureDirSync", "saveAs",
    "makedirs", "mkfifo", "mknod", "make_archive", "extractall", "FileHandler", "RotatingFileHandler",
}
WRITES_SECOND = {
    "copyFile", "copyFileSync", "cp", "cpSync", "symlink", "symlinkSync", "link", "linkSync", "renameSync",
    "copy", "copy2", "copyfile", "copytree", "move", "unpack_archive", "urlretrieve",
}
WRITES_OBJECT = {"write_text", "write_bytes", "mkdir", "touch", "symlink_to", "hardlink_to"}
OPENS_FILE = {"open", "openSync", "ZipFile", "TarFile"}
OPENING_MODULES = {"io", "os", "codecs", "gzip", "bz2", "lzma", "tarfile", "fs", "fsp", "fsPromises", "promises"}
MAKES_TEMPORARY = {
    "mkstemp", "mkdtemp", "mktemp", "NamedTemporaryFile", "TemporaryDirectory", "TemporaryFile", "SpooledTemporaryFile",
}
# {call: the names of its options that hold a path it writes}
OPTIONS = {
    **dict.fromkeys(MAKES_TEMPORARY, {"dir", "prefix"}), **dict.fromkeys(WRITES_SECOND, {"dst"}),
    "basicConfig": {"filename"}, "extractall": {"path"}, "screenshot": {"path"}, "pdf": {"path"},
    "storageState": {"path"},
}
RUNS = re.compile(
    r"(?:run\w*|sh|shell|exec|execSync|execFile|execFileSync|execa\w*|spawn|spawnSync|fork|system|popen|Popen|call"
    r"|check_call|check_output|getoutput|create_subprocess_\w+)$"
)


def _split(tokens, marks):
    """`tokens` cut at each of `marks` that lies in no bracket."""
    parts, depth = [[]], 0
    for token in tokens:
        mark = token.text if token.kind != "string" else None
        depth += (mark in OPENS) - (mark in CLOSES)
        if depth == 0 and mark in marks:
            parts.append([])
        else:
            parts[-1].append(token)
    return [part for part in parts if part]


def _inside(tokens, at):
    """The tokens between the bracket at `at` and the one that closes it."""
    depth = 0
    for index in range(at, len(tokens)):
        if tokens[index].kind == "mark":
            depth += (tokens[index].text in OPENS) - (tokens[index].text in CLOSES)
            if depth == 0:
                return tokens[at + 1:index]
    return tokens[at + 1:]


def _is(token, *texts):
    return token.kind != "string" and token.text in texts


def value_lines(tokens, lookup):
    """The lines of the fixed literals that the path of an expression may begin with."""
    found = set()
    for part in _split(tokens, ALTERNATIVES):
        whole = part
        while part and _is(part[0], "(", "await", "new"):
            part = _inside(part, 0) + part[len(_inside(part, 0)) + 2:] if part[0].text == "(" else part[1:]
        if part and part[0].kind == "string":
            found |= path_lines(part[0].text, part[0].line, lookup)
        elif part and part[0].kind == "name":
            end = 1
            while end + 1 < len(part) and _is(part[end], ".", "?.") and part[end + 1].kind == "name":
                end += 2
            name = part[end - 1].text
            if end < len(part) and _is(part[end], "("):
                arguments = _split(_inside(part, end), {","})
                if name in ("get", "getenv"):
                    if not any(token.text in GIVEN for token in part):
                        found |= value_lines(arguments[1] if len(arguments) > 1 else [], lookup)
                elif name in MAKES_PATH and arguments:
                    found |= value_lines(arguments[0], lookup)
                elif name == "resolve" and arguments:
                    found = found.union(*(value_lines(argument, lookup) for argument in arguments))
                elif name in SAME_PATH and end > 2:
                    found |= lookup(part[end - 3].text)
            else:
                found |= lookup(name)
        # What follows a use of the given folder is the fallback for it.
        if any(token.text in GIVEN for token in whole):
            break
    return found


def _object(tokens, dot):
    """The tokens of the object whose method follows the dot at `dot`."""
    start = dot
    while start > 0:
        before = tokens[start - 1]
        if _is(before, ")", "]"):
            depth = 0
            while start > 0:
                start -= 1
                if tokens[start].kind == "mark":
                    depth += (tokens[start].text in CLOSES) - (tokens[start].text in OPENS)
                if depth == 0:
                    break
            if start and tokens[start - 1].kind == "name" and not _is(tokens[start - 1], "in", "return", "await"):
                continue
        elif before.kind in ("name", "string"):
            start -= 1
        else:
            break
        if not (start and _is(tokens[start - 1], ".", "?.")):
            break
        start -= 1
    return tokens[start:dot]


def _assigned(tokens):
    """{name: [the tokens of each value it is given in the file]}."""
    values = {}
    for at, token in enumerate(tokens[1:-1], 1):
        before = tokens[at - 1]
        if _is(token, "=", ":=", "||=", "??="):
            names = {before.text}
            for back in range(at - 1, max(0, at - 8), -1):  # name: type = value
                if tokens[back].line != before.line or _is(tokens[back], ",", ";", "(", "{", "="):
                    break
                if _is(tokens[back], ":"):
                    names.add(tokens[back - 1].text)
                    break
            value, depth = [], 0
            for follows in tokens[at + 1:]:
                previous = value[-1] if value else token
                ends_line = follows.line != previous.line and not (_is(previous, *GOES_ON) or _is(follows, *GOES_ON))
                mark = follows.text if follows.kind != "string" else None
                if depth == 0 and (mark in CLOSES or mark in (",", ";") or ends_line):
                    break
                depth += (mark in OPENS) - (mark in CLOSES)
                value.append(follows)
            for name in names:
                values.setdefault(name, []).append(value)
        elif _is(token, ":") and tokens[at + 1].kind == "string" and at > 1 and _is(tokens[at - 2], "{", ","):
            values.setdefault(before.text, []).append([tokens[at + 1]])  # { name: "value" }
        elif _is(token, "(") and _is(before, "add_argument"):
            arguments = _split(_inside(tokens, at), {","})
            flags = [a[0].text for a in arguments if len(a) == 1 and a[0].kind == "string"]
            flags.sort(key=lambda flag: not flag.startswith("--"))
            for argument in arguments:
                if flags and _is(argument[0], "default"):
                    values.setdefault(flags[0].lstrip("-").replace("-", "_"), []).append(argument[2:])
    return values


def _command_words(arguments, values, lookup):
    """The words of a command line that is given as strings and lists of strings."""
    words = []
    for argument in arguments:
        if len(argument) == 1 and argument[0].kind == "name":
            argument = next((v for v in values.get(argument[0].text, []) if v and v[0].text == "["), argument)
        listed = _is(argument[0], "[")
        for item in _split(_inside(argument, 0), {","}) if listed else [argument]:
            if item[0].kind == "string":
                # "text" + name + "text"
                text = "".join(t.text if t.kind == "string" else f"${{{t.text}}}" for t in item if t.kind != "mark")
                words.append(Word(text, item[0].line))
            elif listed:
                words += [Word(TMP + "/", line) for line in value_lines(item, lookup)] or [Word("", item[0].line)]
    return words


def code_lines(source, python, line=1):
    """The lines of the fixed literals that a Node or Python source creates or writes."""
    tokens = []
    read_code(re.sub(r"\A#![^\n]*", "", source), python, line, tokens)
    values = _assigned(tokens)
    lookup = _lookup_in(values, value_lines)
    found = set()
    for at in range(1, len(tokens)):
        call = tokens[at - 1]
        if call.kind != "name" or not _is(tokens[at], "(") or (at > 1 and _is(tokens[at - 2], "def", "function")):
            continue
        name = call.text
        positional, options = [], {}
        for argument in _split(_inside(tokens, at), {","}):
            pairs = _split(_inside(argument, 0), {","}) if _is(argument[0], "{") else [argument]
            named = [pair for pair in pairs if len(pair) > 2 and _is(pair[1], "=", ":")]
            options.update((pair[0].text, pair[2:]) for pair in named)
            if not named:
                positional.append(argument)
        owner = _object(tokens, at - 2) if at > 2 and _is(tokens[at - 2], ".", "?.") else []

        written = [options[option] for option in OPTIONS.get(name, ()) if option in options]
        if name in WRITES_FIRST:
            written += positional[:1]
        if name in WRITES_SECOND:
            written += positional[1:2]
        if name in WRITES_OBJECT:
            written.append(owner)
        if name in MAKES_TEMPORARY:
            written += positional[2:3]
        if name == "connect" and owner and owner[-1].text == "sqlite3":
            written += positional[:1]
        if name == "rename":
            written += positional[1:2] or positional[:1]
        if name == "replace" and (len(positional) == 1 or owner and owner[-1].text == "os"):
            written += positional[-1:]
        if name in OPENS_FILE:
            of_path = bool(owner) and owner[-1].text not in OPENING_MODULES and name == "open"
            mode = options.get("mode") or options.get("flags") or next(iter(positional[0 if of_path else 1:]), [])
            if len(mode) == 1 and mode[0].kind == "string":
                writes = not {"w", "a", "x", "+"}.isdisjoint(mode[0].text)
            else:  # flags such as os.O_RDONLY, or a mode that is not known here
                writes = bool(mode) and not (len(mode) <= 5 and mode[-1].text == "O_RDONLY")
            if writes:
                written += [owner] if of_path else [options["file"]] if "file" in options else positional[:1]
        for value in written:
            found |= value_lines(value, lookup)

        if RUNS.match(name):
            words = _command_words(positional, values, lookup)
            if words and re.search(r"\s", words[0].text):
                found |= shell_lines(words[0].text, words[0].line, lookup)
            command = Command()
            command.words = words
            found |= command_lines(command, lookup)
    return found


# ---------------------------------------------------------------------------
# The tree
# ---------------------------------------------------------------------------


def fixed_writes(name, source):
    """[(line, its text)] for each line of `source` that the detector flags."""
    if TMP not in source:
        return []
    suffix = Path(name).suffix
    lines = shell_lines(source) if suffix in (".sh", ".bash") else code_lines(source, python=suffix == ".py")
    texts = source.split("\n")
    return [(line, texts[line - 1].strip()) for line in sorted(lines)]


def problems(root, exceptions):
    """What is wrong in the tree at `root`, one line for each fault."""
    listed = {(file, text) for file, text, _reason in exceptions}
    seen, faults = set(), []
    for file in files_read(root):
        for line, text in fixed_writes(file, (root / file).read_text(encoding="utf-8", errors="replace")):
            seen.add((file, text))
            if (file, text) not in listed:
                faults.append(f"{file}:{line}: writes under a fixed path: {text}")
    return faults + [f"{file}: listed for a line that is not found: {text}" for file, text in sorted(listed - seen)]


# ---------------------------------------------------------------------------
# The tests
# ---------------------------------------------------------------------------


def test_no_script_writes_under_an_unlisted_fixed_temporary_path():
    faults = problems(repo_root(), EXCEPTIONS)
    assert not faults, (
        "Make the file with mktemp, or under TMPDIR, os.tmpdir() or Python's tempfile. A line that is harmless may "
        "be added to EXCEPTIONS in this file with its reason; an entry whose line is gone is removed:\n"
        + "\n".join(faults)
    )


def test_each_scripts_folder_is_read():
    files = files_read(repo_root())
    for folder in ("scripts", "infrastructure/scripts", "apps/backend/scripts", "apps/web/scripts",
                   "sdk/python/scripts", "sdk/typescript/scripts"):
        assert any(file.startswith(folder + "/") for file in files), f"no script is read in {folder}"


def test_each_exception_is_listed_once_with_one_sentence():
    keys = [(file, text) for file, text, _reason in EXCEPTIONS]
    assert sorted(keys) == sorted(set(keys))
    assert [entry for entry in EXCEPTIONS if not re.fullmatch(r"\S[^\n]*\.", entry[2])] == []


def test_a_root_that_is_not_found_is_a_failure(tmp_path):
    with pytest.raises(AssertionError, match="root is not found"):
        repo_root(tmp_path / "sdk" / "python" / "tests" / "test_a.py")


@pytest.mark.parametrize("name, line", [
    # Shell: redirections
    ("a.sh", f"echo hi > {TMP}/a.log"),
    ("a.sh", f"make 2>>{TMP}/a.log"),
    ("a.sh", f'run &> "/var{TMP}/a.log" || exit 1'),
    ("a.sh", f'x="$(date | sort >/private{TMP}/a)"'),
    ("a.sh", f"(umask 077 && cat > {TMP}/a <<EOF\ntext\nEOF\n)"),
    # Shell: commands that write, and output flags
    ("a.sh", f"T=$(mktemp {TMP}/a.XXXXXX)"),
    ("a.sh", f'T="$(mktemp -d "{TMP}/a.XXXXXX")"'),
    ("a.sh", f"mktemp -p {TMP} a.XXXXXX"),
    ("a.bash", f"date | tee -a {TMP}/a"),
    ("a.sh", f"if ! sudo cp a b {TMP}/; then exit 1; fi"),
    ("a.sh", f"mv a {TMP}/a"),
    ("a.sh", f"install -m 600 a {TMP}/a"),
    ("a.sh", f"mkdir -p {TMP}/a"),
    ("a.sh", f"touch {TMP}/a"),
    ("a.sh", f"curl -fsSLo {TMP}/a https://example.com"),
    ("a.sh", f"node a.mjs --in b --out-diff={TMP}/a"),
    ("a.sh", f"go build -o {TMP}/a ./cmd"),
    ("a.sh", f"docker exec db sh -c 'pg_dump > {TMP}/a'"),
    ("a.sh", f"python3 -c 'open(\"{TMP}/a\",\"w\")'"),
    # Shell: through a variable
    ("a.sh", f'OUT="{TMP}/a-$(date +%s)"\nDIR="$OUT/b"\nmkdir -p "${{DIR}}"'),
    ("a.sh", f'OUT="${{OUT:-{TMP}/a}}"\necho hi > "$OUT"'),
    ("a.sh", f'for f in {TMP}/a; do touch "$f"; done'),
    ("a.sh", f"GOBIN={TMP}/a go install ./cmd"),
    # Node
    ("a.mjs", f"fs.writeFileSync('{TMP}/a', body)"),
    ("a.ts", f"await mkdir(`{TMP}/${{name}}`, {{ recursive: true }})"),
    ("a.cjs", f"fs.copyFileSync(from, path.join('{TMP}', 'a'))"),
    ("a.js", f"fs.openSync('{TMP}/a', 'w')"),
    ("a.mjs", f"const out = process.env.OUT ?? '{TMP}/a';\nfs.createWriteStream(out)"),
    ("a.mjs", f"execSync(`git diff > {TMP}/a`)"),
    ("a.mjs", f"spawnSync('cp', ['a', '{TMP}/a'])"),
    ("a.mjs", f"await page.screenshot({{ path: '{TMP}/a.png' }})"),
    # Python
    ("a.py", f'with open("{TMP}/a", "w") as f:\n    f.write(text)'),
    ("a.py", f'open(f"{TMP}/{{name}}", mode="ab")'),
    ("a.py", f'Path("{TMP}/a").write_text(text)'),
    ("a.py", f'(Path("{TMP}") / "a").open("w")'),
    ("a.py", f'os.makedirs(os.path.join("{TMP}", "a"), exist_ok=True)'),
    ("a.py", f'shutil.copy(source, "/var{TMP}/a")'),
    ("a.py", f'tempfile.mkdtemp(dir="{TMP}")'),
    ("a.py", f'subprocess.run(["tee", "{TMP}/a"], input=text)'),
    ("a.py", f'OUT: Path = Path("{TMP}/a")\nOUT.mkdir()'),
    ("a.py", f'self.out = "{TMP}/a"\nopen(self.out, "w")'),
    ("a.py", f'parser.add_argument("--out-file", default="{TMP}/a")\nopen(args.out_file, "w")'),
])
def test_the_detector_flags_a_write_under_a_fixed_path(name, line):
    # The line that holds the literal is the one that is flagged.
    assert fixed_writes(name, "\n" + line + "\n") == [(2, line.split("\n")[0].strip())]


@pytest.mark.parametrize("before", [
    "# don't",
    "while read -r a; do :; done < <(sort a)",
    "P=($'it\\'s')",
    "cat <<EOF\nit's (text\nEOF",
    "awk '/\"/ { n++ }  # a (comment' a",
    'A="$(grep -c "it\'s" a | tr -d " ")"; (( n << 2 > 1 ))',
])
def test_what_comes_before_a_write_does_not_hide_it(before):
    line = f"touch {TMP}/a"
    assert fixed_writes("a.sh", f"{before}\n{line}\n") == [(before.count("\n") + 2, line)]


@pytest.mark.parametrize("name, line", [
    # Shell: the folder the run was given
    ("a.sh", f'D="$(mktemp -d "${{TMPDIR:-{TMP}}}/a.XXXXXX")"\necho hi > "$D/a"'),
    ("a.sh", f't=${{TMPDIR:-{TMP}}}; mktemp "${{t%/}}/a.XXXXXX"'),
    ("a.sh", f'BIN="${{BIN:-${{TMPDIR:-{TMP}}}/a}}"\nmkdir -p "$BIN"'),
    ("a.sh", f'echo hi > "$TMPDIR/a"; touch "$WORK{TMP}/a"; T=$(mktemp)  # not {TMP}/a'),
    # Shell: comments, printed text and reads
    ("a.sh", f"# echo hi > {TMP}/a"),
    ("a.sh", f'echo "run: make > {TMP}/a"; printf "%s\\n" "-o {TMP}/a" >&2'),
    ("a.sh", f"cat <<EOF\n  make > {TMP}/a\nEOF\ncat >&2 <<EOF\n  make > {TMP}/a\nEOF"),
    ("a.sh", f"[ -f {TMP}/a ] && cat {TMP}/a | sort < {TMP}/b > out"),
    ("a.sh", f"cp {TMP}/a ./a; IN={TMP}/a; grep -o x $IN"),
    # Node
    ("a.mjs", f"// not {TMP}/a\nfs.mkdtempSync(path.join(os.tmpdir(), 'a-'))"),
    ("a.mjs", f"const t = process.env.TMPDIR || '{TMP}';\nfs.writeFileSync(`${{t}}/a`, '')"),
    ("a.mjs", f"console.log('run: make > {TMP}/a'); fs.readFileSync('{TMP}/a')"),
    ("a.mjs", f"fs.writeFileSync(out, '{TMP}/a'); fs.openSync('{TMP}/a', 'r')"),
    # Python
    ("a.py", f'"""Not {TMP}/a."""\nopen(os.path.join(tempfile.gettempdir(), "a"), "w")  # not {TMP}/a'),
    ("a.py", f'open(os.environ.get("TMPDIR", "{TMP}") + "/a", "w")'),
    ("a.py", f'print("make > {TMP}/a")\ntempfile.mkstemp(prefix="a")'),
    ("a.py", f'IN = "{TMP}/a"\nopen(IN); open(IN, "r"); Path(IN).read_text()'),
    ("a.py", f'usages = [("filesystem", "write_file", "{TMP}/a")]\nname.replace("/a", "{TMP}/a")'),
])
def test_the_detector_leaves_out_what_writes_no_fixed_path(name, line):
    assert fixed_writes(name, line + "\n") == []


def test_an_unlisted_write_and_an_entry_that_is_gone_are_reported(tmp_path):
    for file in (
        "scripts/a.sh", "scripts/lib/b.bash", "sdk/new/scripts/c.sh",
        "scripts/test-a.sh", "scripts/test_a.sh", "scripts/a.txt", "other/a.sh",
        "scripts/node_modules/a.sh", ".venv/scripts/a.sh", ".git/scripts/a.sh", "apps/web/dist/scripts/a.sh",
    ):
        path = tmp_path / file
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(f"\n  touch {TMP}/a\n", encoding="utf-8")
    (tmp_path / "scripts/d.test.mjs").write_text(f"fs.mkdirSync('{TMP}/a')\n", encoding="utf-8")

    listed = [("scripts/a.sh", f"touch {TMP}/a", "Listed."), ("scripts/a.sh", f"touch {TMP}/b", "Gone.")]
    assert problems(tmp_path, listed) == [
        f"scripts/lib/b.bash:2: writes under a fixed path: touch {TMP}/a",
        f"sdk/new/scripts/c.sh:2: writes under a fixed path: touch {TMP}/a",
        f"scripts/a.sh: listed for a line that is not found: touch {TMP}/b",
    ]
