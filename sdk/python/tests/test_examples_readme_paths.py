"""
Every file and folder an example's README tells a reader to use is in the tree.

A developer who follows a README under examples/ runs scripts, installs from a
requirements file, copies files and changes into folders by the names the page
gives. This file reads examples/README.md and every README.md in the folders below
it, collects those names, and holds each to the files git lists.

Read, in each README:
- code blocks tagged as shell, and untagged blocks, where only a line that starts
  with a command this file knows, or with the path of a program, is a command (the
  rest is output). A block that draws a folder tree is not read, nor are comments;
- inline code: a command, or a file or folder named on its own. Inline code that is
  the text of a link is left out, since the reader follows the link.

Each path is read from the README's own folder, moved by the `cd` lines before it in
the same block. A `cd` to a folder that is not there is one missing path; the lines
after it are then read from the folder of that name at the repository's root, if
there is one, and not judged otherwise. Not judged either: an absolute path, one
under `~`, a URL, a pattern, a placeholder, and the bare name `.env`, which is the
reader's own settings file.

Held elsewhere, and not here: sdk/typescript/tests/outer-markdown-paths.test.ts
accepts a path that exists from the root or from the page's folder, and reads only
paths that start with `./` or with a root folder, so a bare `flight_agent.py` or
`requirements.txt` is not seen there. markdown-links-beyond-docs.test.ts, beside it,
holds the links. examples/mcp-server-demo/test_readme.py holds that README's routes,
port and environment variables to its server.
"""

import posixpath
import re
import shlex
import subprocess
from pathlib import Path
from typing import NamedTuple

REPO_ROOT = Path(__file__).resolve().parents[3]

# (README, path from the repository's root that it leads to) -> why nothing is there.
# An entry goes when the README or the example is mended: the test fails on an entry
# that is no longer missing.
KNOWN_GAPS = {
    # Written from the repository's root, or from another folder than the README's.
    ("examples/README.md", "examples/examples/flight-search-agent"):
        "`cd examples/flight-search-agent/` is written from the repository's root, and the page does not say so",
    ("examples/README.md", "examples/examples"):
        "`examples/`, where a new example goes, is written from the repository's root",
    ("examples/README.md", "../sdk/python"):
        "`pip install -e ../../sdk/python` is written from inside an example's folder; from here it is ../sdk/python",
    ("examples/a2a-multi-agent-demo/README.md", "examples/a2a-multi-agent-demo/run_demo.py"):
        "the script is python/run_demo.py; only the comment above the command says to run it from python/",
    ("examples/a2a-multi-agent-demo/README.md", "examples/a2a-multi-agent-demo/sdk/python"):
        "`cd sdk/python` is written from the repository's root, and the page does not say so",
    ("examples/a2a-multi-agent-demo/README.md", "sdk/python/sdk/java"):
        "`cd sdk/java` is written from the repository's root, and follows `cd sdk/python` in the same block",
    ("examples/flight-search-agent/README.md",
     "examples/flight-search-agent/apps/backend/deployments/otel-demo/smoke-backend.sh"):
        "the script is there from the repository's root, and the page does not say so",
    ("examples/goal-check/README.md", "examples/goal-check/apps/backend"):
        "`go -C apps/backend` runs from the repository's root, as the page's first sentence says",
    ("examples/goal-check/README.md", "examples/goal-check/examples/goal-check/goal.json"):
        "the built program is run from the repository's root, as the page's first sentence says of the first command",
    ("examples/goal-check/README.md", "examples/goal-check/examples/goal-check/wider"):
        "the built program is run from the repository's root, as the page's first sentence says of the first command",
    ("examples/langchain-crud-agent/README.md", "examples/langchain-crud-agent/flight_agent.py"):
        "the file is in ../flight-search-agent/; this example's own is langchain_crud_agent.py",
    ("examples/mcp-server-demo/README.md", "examples/mcp-server-demo/docker-compose.yml"):
        "the compose file is at the repository's root; the page names it without its folder",
    # In no folder of the repository.
    ("examples/flight-search-agent/README.md", "examples/flight-search-agent/NEXT_STEPS.md"):
        "no file of that name is in the repository",
    ("examples/flight-search-agent/README.md", "examples/flight-search-agent/PRODUCTION_READINESS_REPORT.md"):
        "no file of that name is in the repository",
    ("examples/flight-search-agent/README.md",
     "examples/flight-search-agent/presentations/linux-foundation/demo-script.md"):
        "the repository has no presentations/ folder",
    # Brought or written by the reader, with no command shown that does it.
    ("examples/README.md", "examples/requirements.in"):
        "the reader writes it in the folder of the example they add",
    ("examples/flight-search-agent/README.md", "examples/flight-search-agent/.aim/credentials.json"):
        "the credentials come with the SDK the reader downloads from the dashboard; git ignores them",
    ("examples/flight-search-agent/README.md", "examples/flight-search-agent/fresh-sdk/aim-sdk-python/.aim"):
        "the reader extracts the downloaded SDK; no step tells them to extract it into fresh-sdk/",
    ("examples/langchain-crud-agent/README.md", "examples/langchain-crud-agent/aim-sdk-python"):
        "the reader extracts the downloaded SDK there, as the sentence says",
}


# ---------------------------------------------------------------------------
# The rule for paths the instructions create


def created_by(program, args, redirected, is_folder):
    """The paths a shown command makes, as written. This is the one place that says so.

    A path the instructions themselves create need not exist, and neither need
    anything below it, from that command to the end of the README:
    - the destination of a cp or mv (the copy inside it, when it is a folder in the tree);
    - a file a command writes: a `>` target, an output option, an argument of tee or touch;
    - a folder made by mkdir or git clone;
    - a virtual environment folder.
    What the reader has to fetch or write without a shown command is not created by
    the instructions: it belongs in KNOWN_GAPS.
    """
    plain = [arg for arg in args if not arg.startswith("-")]
    made = list(redirected)
    if program in ("cp", "mv") and len(plain) > 1:
        *sources, target = plain
        if is_folder(target):
            made += [posixpath.join(target, posixpath.basename(source.rstrip("/"))) for source in sources]
        else:
            made.append(target)
    elif program in ("tee", "touch", "mkdir"):
        made += plain
    elif program == "git" and plain[:1] == ["clone"] and len(plain) > 1:
        made.append(plain[2] if len(plain) > 2 else re.sub(r"\.git$", "", posixpath.basename(plain[1].rstrip("/"))))
    elif program == "virtualenv" or (program == "uv" and plain[:1] == ["venv"]):
        made += plain[-1:]
    elif is_python(program) and args[:2] == ["-m", "venv"]:
        made += plain[1:]
    for option, value in zip(args, args[1:]):
        if option in OUTPUT_OPTIONS.get(program, ()):
            made.append(value)
    return made


OUTPUT_OPTIONS = {
    "curl": ("-o", "--output"),
    "go": ("-o",),
    "openssl": ("-out", "-keyout"),
    "pip-compile": ("-o", "--output-file"),
    "uv": ("-o", "--output-file"),
    "wget": ("-O",),
}


# ---------------------------------------------------------------------------
# The paths a command reads

# Every argument of these is a path, whatever it looks like.
ALL_PATHS = {
    ".", "cat", "code", "cp", "emacs", "head", "less", "more", "mv", "nano", "open", "source", "tail", "vi", "vim",
    "xdg-open",
}
# The first argument of these, and of python, is a script.
RUNS_A_SCRIPT = {"bash", "node", "sh", "zsh"}
# The value of these options is a path.
PATH_OPTIONS = {
    "docker": ("-f", "--file", "--env-file", "--project-directory"),
    "docker-compose": ("-f", "--file", "--env-file", "--project-directory"),
    "kubectl": ("-f", "--filename"),
    "make": ("-f",),
    "mvn": ("-f", "--file"),
    "npm": ("--prefix",),
    "pip": ("-r", "--requirement", "-c", "--constraint", "-e", "--editable"),
}
# These take a folder to work in, which their other arguments are read from.
WORKS_IN = {"git": "-C", "go": "-C", "make": "-C"}
# A slash or a dot in an argument of these is mostly an image, a package or a remote
# name; only ./ and ../ mark a path.
NAMES_NOT_PATHS = {"curl", "docker", "docker-compose", "git", "npm", "npx", "wget"}
NO_PATHS = {"echo", "export", "printf", "unset"}
PREFIXES = {"env", "exec", "nohup", "sudo", "time"}
OTHER_COMMANDS = {"cd", "chmod", "mkdir", "pushd", "rm", "tee", "touch", "uv", "virtualenv"}
KNOWN_COMMANDS = (
    ALL_PATHS | RUNS_A_SCRIPT | NAMES_NOT_PATHS | NO_PATHS | OTHER_COMMANDS | {"pip3"}
    | PATH_OPTIONS.keys() | WORKS_IN.keys() | OUTPUT_OPTIONS.keys()
)

FILE_NAME = re.compile(
    r"[^/]+\.(?:cfg|conf|css|csv|env|example|go|html|in|ini|ipynb|java|js|json|lock|md|mjs|pem|properties|py|sh|sql"
    r"|toml|ts|txt|xml|ya?ml)"
)


def is_python(program):
    return re.fullmatch(r"python[\d.]*", program) is not None


def relative_path(word):
    """The path `word` names from the folder it is used in, or None when it names none:
    an option, an absolute path, one under ~, a URL, a pattern or a placeholder."""
    word = re.sub(r"\[[\w,-]*\]$", "", word)  # the extras of `pip install -e ./sdk[rich]`
    if "://" in word or "..." in word or re.search(r"[\s<>*?${}()@=,\\]", word):
        return None
    word = word.split(":")[0]  # a :line suffix, or the container's side of a volume
    return None if not word or word.isdigit() or word[0] in "-/~" else word


def looks_like_a_path(word):
    word = word.split(":")[0]
    return word in (".", "..") or "/" in word or FILE_NAME.fullmatch(word) is not None


def paths_read(program, args):
    """The arguments of a command that name a path it reads, as written."""
    if program in NO_PATHS:
        return []
    options = PATH_OPTIONS.get(program, ())
    script_due = is_python(program) or program in RUNS_A_SCRIPT
    read, previous = [], ""
    for arg in args:
        option, equals, value = arg.partition("=")
        if arg.startswith("-"):
            script_due = script_due and option not in ("-m", "-c", "-e")
        if arg.startswith("-") and equals:
            previous, arg = option, value
        certain = previous in options or program in ALL_PATHS or (script_due and not arg.startswith("-"))
        marked = arg.startswith(("./", "../")) if program in NAMES_NOT_PATHS else looks_like_a_path(arg)
        if certain or marked:
            read.append(arg)
        script_due = script_due and arg.startswith("-")
        previous = arg
    return read


# ---------------------------------------------------------------------------
# The Markdown


class Code(NamedTuple):
    """A code block or one piece of inline code, with the line it starts on."""

    line: int
    kind: str  # "shell", "untagged" or "inline"
    lines: list


def code_of(markdown):
    """The code of a page that may hold commands or paths."""
    found, fence, tag, block = [], None, "", []
    for number, line in enumerate(markdown.split("\n"), 1):
        mark = re.match(r"\s*(`{3,}|~{3,})\s*([\w-]*)", line)
        if fence:
            if mark and mark[1].startswith(fence) and not line.strip().strip(fence[0]):
                kind = {"": "untagged"}.get(tag, "shell" if tag in SHELL_TAGS else "other")
                if kind != "other" and not re.search("[├└]", "".join(block)):
                    found.append(Code(number - len(block), kind, block))
                fence = None
            else:
                block.append(line)
        elif mark:
            fence, tag, block = mark[1], mark[2].lower(), []
        else:
            for span in re.finditer(r"(?<!`)(`+)(?!`)(.+?)(?<!`)\1(?!`)", line):
                if not (line[: span.start()].endswith("[") and line[span.end() :].startswith("](")):
                    found.append(Code(number, "inline", [span[2].strip()]))
    return found


SHELL_TAGS = {"bash", "console", "sh", "shell", "shell-session", "zsh"}


def command_lines(code):
    """(line number, text) of each command line: continuations joined, a here-document's
    body and the lines typed at another program's prompt (`flightagent> ...`) left out."""
    joined, start, ends_at = "", code.line, None
    for number, line in enumerate(code.lines, code.line):
        if ends_at is not None:
            if line.strip() == ends_at:
                ends_at = None
            continue
        start = start if joined else number
        if line.endswith("\\"):
            joined += line[:-1] + " "
            continue
        text, joined = re.sub(r"^\s*[$%] ", "", joined + line), ""
        here = re.search(r"<<-?\s*['\"]?(\w+)['\"]?", text)
        if here:
            ends_at, text = here[1], text.replace(here[0], " ")
        if not re.match(r"\s*[\w-]+> ", text):
            yield start, text


def words_of(text):
    """The words and the operators of a line of shell, its comment left out."""
    text = re.sub(r"<[A-Za-z](?:[^<>]*[^<>\s])?>", "$PLACEHOLDER", text)
    lexer = shlex.shlex(text, posix=True, punctuation_chars="();<>|&")
    lexer.whitespace_split = True
    try:
        return list(lexer)
    except ValueError:  # a quote that closes on another line, or an apostrophe in prose
        return text.split()


# ---------------------------------------------------------------------------
# The paths a README names


class Tree:
    """The files of the repository and the folders that hold them, from its root."""

    def __init__(self, files):
        self.files = set(files)
        self.folders = {"."}
        for name in self.files:
            self.folders.update(str(parent) for parent in Path(name).parents)

    def has(self, path):
        return path in self.files or path in self.folders


class Named(NamedTuple):
    line: int
    written: str
    path: str  # from the repository's root
    created: bool  # by a command the README shows before it


class Reader:
    """Collects the paths one README names, in the order it names them."""

    def __init__(self, readme, tree):
        self.home, self.tree = posixpath.dirname(readme), tree
        self.named, self.made = [], []
        self.folder = self.home  # None once a `cd` has left the tree

    def at(self, folder, written):
        path = relative_path(written)
        return None if path is None or folder is None else posixpath.normpath(posixpath.join(folder, path))

    def name(self, line, folder, written):
        path = self.at(folder, written)
        if path is not None:
            created = any(path == made or path.startswith(made + "/") for made in self.made)
            self.named.append(Named(line, written, path, created))

    def enter(self, line, folder, target):
        """The folder a `cd` to `target` leads to, which the README thereby names."""
        self.name(line, folder, target)
        path = self.at(folder, target)
        if path is None or path in self.tree.folders or self.named[-1].created:
            return path
        from_root = self.at("", target)
        return from_root if from_root in self.tree.folders else None

    def run(self, line, words, redirected, known_only):
        """Read one command: its words without the operators, and its `>` targets."""
        while words and (words[0] in PREFIXES or re.match(r"\w+=", words[0])):
            words = words[1:]
        if not words:
            return
        program, args = words[0], words[1:]
        if known_only and not (program in KNOWN_COMMANDS or is_python(program) or "/" in program):
            return
        if looks_like_a_path(program) and program != ".":
            self.name(line, self.folder, program)
        if program in ("cd", "pushd"):
            self.folder = self.enter(line, self.folder, args[0] if args else "~")
            return
        folder = self.folder
        if program in WORKS_IN and WORKS_IN[program] in args[:-1]:
            at = args.index(WORKS_IN[program])
            folder = self.enter(line, folder, args[at + 1])
            args = args[:at] + args[at + 2 :]
        if program == "uv" and args[:1] == ["pip"]:
            program, args = ("pip", args[1:]) if args[1:2] == ["install"] else (program, args)
        elif is_python(program) and args[:2] == ["-m", "pip"]:
            program, args = "pip", args[2:]
        program = "pip" if program == "pip3" else program

        made = created_by(program, args, redirected, lambda target: self.at(folder, target) in self.tree.folders)
        for written in paths_read(program, args):
            if written not in made and not (program in ("cp", "mv") and written == args[-1]):
                self.name(line, folder, written)
        self.made += [path for path in (self.at(folder, target) for target in made) if path is not None]

    def read(self, markdown):
        for code in code_of(markdown):
            self.folder, outer = self.home, []
            for line, text in command_lines(code):
                words, redirected, operator, closed = [], [], "", False
                for word in [*words_of(text), ";"]:
                    if not re.fullmatch(r"[();<>|&]+", word):
                        (redirected if ">" in operator and not operator.endswith("&") else words).append(word)
                        operator = ""
                        continue
                    operator = word
                    if "<" in word or ">" in word:
                        continue
                    if not closed:  # what follows a `)` directly is prose, not a command
                        self.run(line, words, redirected, known_only=code.kind == "untagged")
                    words, redirected, closed = [], [], word.endswith(")")
                    for character in word:  # a subshell's `cd` ends with it
                        if character == "(":
                            outer.append(self.folder)
                        elif character == ")" and outer:
                            self.folder = outer.pop()
        return self.named


def named_paths(readme, markdown, tree):
    return Reader(readme, tree).read(markdown)


def missing_paths(readme, markdown, tree):
    """{(README, path): how the README writes it} of each named path that is not there."""
    missing = {}
    for named in named_paths(readme, markdown, tree):
        if not named.created and not tree.has(named.path):
            missing.setdefault((readme, named.path), f"{readme}:{named.line}: {named.written} leads to {named.path}")
    return missing


def repository():
    """The files git tracks, and the new ones it does not ignore, that are on disk."""
    listed = subprocess.run(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
        cwd=REPO_ROOT, capture_output=True, check=True,
    ).stdout.decode("utf-8")
    return Tree(name for name in listed.split("\0") if name and (REPO_ROOT / name).is_file())


def example_readmes(tree):
    names = sorted(name for name in tree.files if name.startswith("examples/") and name.endswith("/README.md"))
    return {name: (REPO_ROOT / name).read_text(encoding="utf-8") for name in names}


# ---------------------------------------------------------------------------
# Tests


def test_the_readmes_name_paths():
    tree = repository()
    readmes = example_readmes(tree)
    assert "examples/README.md" in readmes and len(readmes) > 1, f"READMEs not found, only {list(readmes)}"
    assert [path for name, text in readmes.items() for path in named_paths(name, text, tree)], (
        "no path was collected from the READMEs under examples/"
    )


def test_every_path_a_readme_names_exists_or_is_a_listed_gap():
    tree = repository()
    missing = {}
    for name, text in example_readmes(tree).items():
        missing.update(missing_paths(name, text, tree))
    unlisted = [where for key, where in missing.items() if key not in KNOWN_GAPS]
    assert not unlisted, "READMEs name paths that are not in the tree:\n" + "\n".join(unlisted)
    mended = [f"{readme}: {path}" for readme, path in KNOWN_GAPS if (readme, path) not in missing]
    assert not mended, "no longer missing, or no longer named; remove from KNOWN_GAPS:\n" + "\n".join(mended)
    assert all(reason.strip() for reason in KNOWN_GAPS.values()), "each entry of KNOWN_GAPS gives its reason"


SAMPLE = """\
Run `python3 there.py`, then read `GONE.md`. See [`linked.md`](../linked.md).

```bash
cd code && pip install -r requirements.txt   # not-a-path.py
python3 absent.py
python3 -m venv .venv
. .venv/bin/activate
cp settings.example settings.json
cat settings.json
docker compose -f ../../../compose.yml up -d
```

```
node missing.js > out.txt
printed output names other.py
```
"""
SAMPLE_TREE = Tree(["compose.yml", "demo/a/there.py", "demo/a/code/requirements.txt", "demo/a/code/settings.example"])


def test_the_extractor_tells_a_present_path_from_a_missing_one():
    named = [(path.written, path.path) for path in named_paths("demo/a/README.md", SAMPLE, SAMPLE_TREE)]
    assert named == [
        ("there.py", "demo/a/there.py"),
        ("GONE.md", "demo/a/GONE.md"),
        ("code", "demo/a/code"),
        ("requirements.txt", "demo/a/code/requirements.txt"),
        ("absent.py", "demo/a/code/absent.py"),
        (".venv/bin/activate", "demo/a/code/.venv/bin/activate"),
        ("settings.example", "demo/a/code/settings.example"),
        ("settings.json", "demo/a/code/settings.json"),
        ("../../../compose.yml", "compose.yml"),
        ("missing.js", "demo/a/missing.js"),
    ]
    assert [path for _, path in missing_paths("demo/a/README.md", SAMPLE, SAMPLE_TREE)] == [
        "demo/a/GONE.md", "demo/a/code/absent.py", "demo/a/missing.js",
    ]
