"""
Every package and extra the Markdown's install commands name is one the SDKs'
manifests define.

The first command a new user runs is an install. pip only warns about an extra the
package does not define and installs without it, so a page that names one leaves the
user with an ImportError later. A misspelt npm name or Maven coordinate either fails
or installs a package that is not ours. This file reads the install commands the
pages show and holds the names in them to the three manifests in the tree.

What the tree defines:
- sdk/python/setup.py: the distribution's name and its extras, from the literal
  `name=` and `extras_require=` of its setup() call. The file is parsed, not run.
- sdk/typescript/package.json: the package's name, with its scope.
- sdk/java/pom.xml: the project's groupId and artifactId.

Read: README.md at the root, and every Markdown file under docs, examples, sdk,
infrastructure and apps. A folder that is installed or generated (node_modules,
.venv, build output, the folders in SKIPPED_FOLDERS) is not entered. In each file,
every line of every fenced block, whatever its tag, inline code, and a line outside
both that starts with one of the commands below, as an indented block or the text of
a slide has it. In a block, a line that ends with a backslash is read with the line
after it. A command in the middle of a sentence, outside code, is not read.

Commands:
- Python: `pip install`, `pip3 install`, `python -m pip install`, `uv pip install`,
  `uv add` and `poetry add`. Each word after the command is a requirement, up to the
  end of the command (`&&`, `;`, `|`, a comment, a dash alone, a quote that does not
  close). An option is not a requirement, nor is the value of an option that takes
  one.
- npm: `npm install`, `npm i`, `npm add`, `pnpm add`, `pnpm install` and `yarn add`.
- Java: a Maven `<dependency>` element, a Gradle dependency line in either notation,
  and inline code that is a coordinate alone, such as `org.example:library:1.0`.

Three things fail, each with its file and line:
- An extra the SDK's packaging does not define, where the command installs the Python
  SDK: by its name, or from its folder. That folder is sdk/python, or one whose own
  name starts with the distribution's, as the folder of the dashboard's archive does
  (aim-sdk-python). `-e "sdk/python[dev]"` names it, and so does `".[dev]"` where the
  `cd` lines of the block lead to it, or where no `cd` says otherwise and the page's
  folder holds no Python project of its own. Extras are compared as pip compares
  them, without regard to case, hyphen, underscore or dot. `uv add --extra` and
  `poetry add --extras` name extras too.
- A name that is one of these packages once case, hyphen, underscore, dot and npm
  scope are set aside, and that is not spelt as its manifest spells it. A pip command
  is held to setup.py's name, an npm command to package.json's.
- A Java dependency with the SDK's artifact in another group, or with its group and an
  artifact pom.xml does not define.

Not judged: the version a command pins, a package that is none of the three, a
requirement that is a URL alone, an extra written as a placeholder (`<extra>`), and
a coordinate with a property in it (`${project.groupId}`).

A name that fails is listed in KNOWN_GAPS, which is held both ways: a finding that is
not listed fails, and so does an entry that is no longer found. No page and no
manifest is mended here.

Held elsewhere, in part: sdk/typescript/tests/install-instructions-declared.test.ts
holds the extras written after the distribution's name or after sdk/python, in
Markdown and in scripts, and the Java coordinates in Markdown. It reads no command:
a misspelt pip name, an npm name, a bare `.[extra]` and the extras of
`uv add --extra` are not seen there. test_docs_install_matches_published_package.py
holds that eight pages under docs/ give `pip install aim-sdk`.
"""

import ast
import json
import os
import posixpath
import re
import xml.etree.ElementTree as ElementTree
from pathlib import Path
from typing import NamedTuple

REPO_ROOT = Path(__file__).resolve().parents[3]

PYTHON_MANIFEST = "sdk/python/setup.py"
NPM_MANIFEST = "sdk/typescript/package.json"
JAVA_MANIFEST = "sdk/java/pom.xml"
SDK_FOLDER = posixpath.dirname(PYTHON_MANIFEST)

# (page, the name as the page writes it) -> what is wrong. An entry goes when the page
# or the manifest is mended.
KNOWN_GAPS = {
    # None today. An entry is ("docs/page.md", "aim-sdk[extra]"): "reason",
}


# ---------------------------------------------------------------------------
# What the tree defines


class Defined(NamedTuple):
    python: str  # the distribution's name
    extras: frozenset
    npm: str  # the package's name, with its scope
    group: str
    artifact: str


def python_packaging(path):
    """(name, extras) of the setup() call in a setup.py, which is parsed and not run."""
    for node in ast.walk(ast.parse(Path(path).read_text(encoding="utf-8"))):
        if isinstance(node, ast.Call) and getattr(node.func, "id", getattr(node.func, "attr", None)) == "setup":
            given = {keyword.arg: keyword.value for keyword in node.keywords}
            name, extras = given.get("name"), given.get("extras_require", ast.Dict(keys=[], values=[]))
            assert isinstance(name, ast.Constant) and isinstance(name.value, str), f"{path}: name= is not a literal"
            assert isinstance(extras, ast.Dict) and all(
                isinstance(key, ast.Constant) and isinstance(key.value, str) for key in extras.keys
            ), f"{path}: extras_require= is not a dictionary with literal keys"
            return name.value, frozenset(key.value for key in extras.keys)
    raise AssertionError(f"{path} has no setup() call")


def npm_name(path):
    return json.loads(Path(path).read_text(encoding="utf-8"))["name"]


def java_coordinates(path):
    """(groupId, artifactId) of the project a pom.xml builds; the group may be its parent's."""
    project = ElementTree.parse(path).getroot()
    namespace = project.tag[: project.tag.index("}") + 1] if project.tag.startswith("{") else ""
    group = project.findtext(f"{namespace}groupId") or project.findtext(f"{namespace}parent/{namespace}groupId")
    artifact = project.findtext(f"{namespace}artifactId")
    assert group and artifact, f"{path} names no groupId or no artifactId"
    return group.strip(), artifact.strip()


def defined_in(root):
    name, extras = python_packaging(Path(root) / PYTHON_MANIFEST)
    return Defined(name, extras, npm_name(Path(root) / NPM_MANIFEST), *java_coordinates(Path(root) / JAVA_MANIFEST))


def normal(name):
    """A name without what pip, npm and a hurried writer do not tell apart: scope, case, hyphen, underscore, dot."""
    return re.sub(r"[-_.]", "", name.rpartition("/")[2].lower())


# ---------------------------------------------------------------------------
# The Markdown

ROOT_PAGES = ("README.md",)
FOLDERS = ("docs", "examples", "sdk", "infrastructure", "apps")
# Folders that hold what was installed or built, not what the repository says.
SKIPPED_FOLDERS = {
    "node_modules", ".venv", "venv", "site-packages", "__pycache__", ".git", ".tox", ".pytest_cache", ".next",
    ".turbo", "dist", "build", "target", "coverage",
}
MARKDOWN = (".md", ".markdown", ".mdx")


def is_skipped(folder):
    return folder in SKIPPED_FOLDERS or folder.endswith((".egg-info", ".dist-info"))


def markdown_files(root):
    """The pages that are read, as paths from the root."""
    names = [name for name in ROOT_PAGES if (Path(root) / name).is_file()]
    for top in FOLDERS:
        for folder, folders, files in os.walk(Path(root) / top):
            folders[:] = sorted(name for name in folders if not is_skipped(name))
            here = Path(folder).relative_to(root).as_posix()
            names += [f"{here}/{name}" for name in sorted(files) if name.lower().endswith(MARKDOWN)]
    return names


# What may stand before a fence: block quote marks, list markers, indentation.
FENCE = re.compile(r"(?P<lead>[\s>]*(?:(?:[-*+]|\d+[.)])\s+)*)(?P<fence>`{3,}(?=[^`]*$)|~{3,})(?P<info>.*)")
INLINE = re.compile(r"(?<!`)(`+)(?!`)(.+?)(?<!`)\1(?!`)")
# What may stand before a command on a line of its own: the same, and a prompt.
LEAD = re.compile(r"[\s>]*(?:(?:[-*+]|\d+[.)])\s+)*(?:[$%]\s+)?")


class Code(NamedTuple):
    line: int
    text: str
    block: int  # which fenced block of the page, from 1; 0 for inline code


def code_of(markdown):
    """Each line of each fenced block and, outside them, each piece of inline code and each line that is a command."""
    lines = markdown.split("\n")
    at, block, closing = 0, 0, None
    while at < len(lines):
        number, line = at + 1, lines[at]
        at += 1
        if closing is None:
            opened = FENCE.fullmatch(line)
            if opened:
                block += 1
                closing = re.compile(r"[\s>]*%s{%d,}\s*" % (opened["fence"][0], len(opened["fence"])))
            else:
                yield from (Code(number, span[2], 0) for span in INLINE.finditer(line))
                bare = line[LEAD.match(line).end():]
                if any(installer.match(bare) for installer in INSTALLERS.values()):
                    yield Code(number, bare, 0)
        elif closing.fullmatch(line):
            closing = None
        else:
            while line.endswith("\\") and at < len(lines) and not closing.fullmatch(lines[at]):
                line = line[:-1] + " " + lines[at]
                at += 1
            yield Code(number, line, block)


# ---------------------------------------------------------------------------
# The commands

NOT_IN_A_WORD = r"(?<![\w-])"
INSTALLERS = {
    "pip": re.compile(
        NOT_IN_A_WORD
        + r"(?:(?:pip3?(?:\.\d+)?|py(?:thon[\d.]*)?\s+-m\s+pip|uv\s+pip)\s+install|(?:uv|poetry)\s+add)(?=\s|$)"
    ),
    "npm": re.compile(NOT_IN_A_WORD + r"(?:npm\s+(?:install|i|add)|pnpm\s+(?:add|install|i)|yarn\s+add)(?=\s|$)"),
}
CD = re.compile(r"""(?:^[\s>]*(?:[$%]\s+)?|&&|;|\()\s*cd\s+(?P<folder>"[^"]*"|'[^']*'|[^\s;&|)"']+)""")
# A word of a command, or what ends the command. A quote that does not close ends it
# too: the command is then inside a string of the code around it.
WORD = re.compile(r"""\s*(?:(?P<end>&&?|\|\|?|[;()<>`]|\#|$)|(?P<word>(?:"[^"]*"|'[^']*'|[^\s"';|&()<>`])+))""")
QUOTED = re.compile(r""""([^"]*)"|'([^']*)'""")

# Options whose next word is their value, and so not a package.
TAKES_A_VALUE = {
    "pip": {
        "-r", "--requirement", "-c", "--constraint", "-i", "--index-url", "--extra-index-url", "--index", "-f",
        "--find-links", "-t", "--target", "--prefix", "--root", "--python", "-p", "--python-version", "--platform",
        "--only-binary", "--no-binary", "--group", "-G", "--optional", "--source", "--trusted-host", "--cache-dir",
    },
    "npm": {"--prefix", "--registry", "-w", "--workspace", "--tag", "-C", "--dir", "--filter", "--cwd"},
}
# Options of `uv add` and `poetry add` whose value names extras of the package.
NAMES_EXTRAS = {"--extra", "--extras", "-E"}
DASHES = {"-", "--", "\u2013", "\u2014"}


class Command(NamedTuple):
    file: str
    line: int
    installer: str  # a key of INSTALLERS
    words: tuple  # the words after the command, without their quotes
    folder: str  # where the `cd`s before it in its block lead, as written; "" without one


def words_after(text, at):
    words = []
    while True:
        found = WORD.match(text, at)
        if not found or found["word"] is None:
            return tuple(words)
        words.append(QUOTED.sub(lambda quoted: quoted[1] or quoted[2] or "", found["word"]))
        at = found.end()


def commands_of(page, markdown):
    block, folder = 0, ""
    for code in code_of(markdown):
        if code.block != block or not code.block:  # a cd holds to the end of its block
            block, folder = code.block, ""
        found = [(moved.start(), None, moved) for moved in CD.finditer(code.text)]
        for name, pattern in INSTALLERS.items():
            found += [(use.start(), name, use) for use in pattern.finditer(code.text)]
        for _, installer, match in sorted(found, key=lambda entry: entry[0]):
            if installer is None:
                folder = posixpath.join(folder, match["folder"].strip("\"'"))
            else:
                yield Command(page, code.line, installer, words_after(code.text, match.end()), folder)


class Requirement(NamedTuple):
    name: str  # the package or the path, as written
    extras: tuple
    is_path: bool


REQUIREMENT = re.compile(r"(?P<name>[A-Za-z0-9][A-Za-z0-9._-]*?)\s*(?:\[(?P<extras>[^\]]*)\])?\s*(?:[=<>!~;@,].*)?")
PATH = re.compile(r"(?P<name>[^\[\]]+)(?:\[(?P<extras>[^\]]*)\])?")
URL = re.compile(r"[\w+.-]+://|git\+")
NPM_PACKAGE = re.compile(r"(?P<name>(?:@[^/@\s]+/)?[^/@\s]+)(?:@.*)?")


def extras_in(written):
    return tuple(extra.strip() for extra in re.split(r"[,\s]+", written or "") if extra.strip())


def packages_of(command):
    """(the requirements a command installs, the extras its options name)."""
    requirements, from_options, words = [], [], list(command.words)
    while words:
        word = words.pop(0)
        option, _, value = word.partition("=")
        if word in DASHES:  # a sentence goes on, in a comment: "do not pip install - the folder is downloaded"
            break
        if word.startswith("-"):
            if option in NAMES_EXTRAS and command.installer == "pip":
                from_options += extras_in(value if "=" in word else words.pop(0) if words else "")
            elif option in TAKES_A_VALUE[command.installer] and "=" not in word and words:
                words.pop(0)
            continue
        word = word.rstrip(",:;")
        word = word.rstrip(".") if word.strip(".") else word  # the end of a sentence, but not the folder `.`
        if command.installer == "npm":
            found = NPM_PACKAGE.fullmatch(word)
            if found and not word.startswith((".", "~")):
                requirements.append(Requirement(found["name"], (), False))
        elif not URL.match(word):
            is_path = word.startswith((".", "/", "~")) or "/" in re.split(r"[\[@;=<>!\s]", word, maxsplit=1)[0]
            found = (PATH if is_path else REQUIREMENT).fullmatch(word)
            if found:
                requirements.append(Requirement(found["name"], extras_in(found["extras"]), is_path))
    return requirements, tuple(from_options)


# ---------------------------------------------------------------------------
# What is wrong with a command

PROJECT_FILES = ("setup.py", "pyproject.toml", "setup.cfg")


class Finding(NamedTuple):
    file: str
    line: int
    name: str  # as the page writes it, and as KNOWN_GAPS lists it
    problem: str

    def __str__(self):
        return f"{self.file}:{self.line}: `{self.name}` {self.problem}"


def is_the_sdk_folder(path, command, defined, root):
    """Whether a path given to pip is the Python SDK's folder, in the tree or unpacked from its archive."""

    def leads_to_the_sdk(folder):
        folder = posixpath.normpath(folder)
        in_the_tree = folder == SDK_FOLDER or folder.endswith("/" + SDK_FOLDER)
        return in_the_tree or normal(folder).startswith(normal(defined.python))

    beside = posixpath.dirname(command.file)
    if command.folder:
        return any(leads_to_the_sdk(posixpath.join(start, command.folder, path)) for start in (beside, ""))
    if leads_to_the_sdk(path) or leads_to_the_sdk(posixpath.join(beside, path)):
        return True
    # A bare `.` with no cd before it: the SDK, the tree's one Python project, unless the page has one beside it.
    return posixpath.normpath(path) == "." and not any((Path(root) / beside / name).is_file() for name in PROJECT_FILES)


def is_a_placeholder(extra):
    return not re.fullmatch(r"[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?", extra)


def pip_findings(command, defined, root):
    requirements, from_options = packages_of(command)
    known = {normal(extra) for extra in defined.extras}
    only = f"{PYTHON_MANIFEST} defines only {', '.join(sorted(defined.extras))}"
    for requirement in requirements:
        if requirement.is_path:
            if not requirement.extras or not is_the_sdk_folder(requirement.name, command, defined, root):
                continue
        elif normal(requirement.name) != normal(defined.python):
            continue
        elif requirement.name != defined.python:
            yield Finding(
                command.file, command.line, requirement.name,
                f"is the Python SDK, which {PYTHON_MANIFEST} names {defined.python}",
            )
        for extra in requirement.extras + from_options:
            if not is_a_placeholder(extra) and normal(extra) not in known:
                name = f"{requirement.name}[{extra}]"
                yield Finding(command.file, command.line, name, f"asks for the extra {extra}, and {only}")


def npm_findings(command, defined):
    for requirement in packages_of(command)[0]:
        if normal(requirement.name) == normal(defined.npm) and requirement.name != defined.npm:
            yield Finding(
                command.file, command.line, requirement.name,
                f"is the TypeScript SDK, which {NPM_MANIFEST} names {defined.npm}",
            )


MAVEN_DEPENDENCY = re.compile(r"<dependency>(.*?)</dependency>", re.S)
MAVEN_PART = r"<%s>\s*([^<>\s]+)\s*</%s>"
CONFIGURATION = r"(?:api|implementation|compile|compileOnly|runtimeOnly|annotationProcessor|classpath|test[A-Z]\w+)"
GRADLE = (
    # implementation 'group:artifact:version', implementation("group:artifact:version")
    re.compile(
        r"""\b%s\b[\s(]*(?:platform\(\s*)?["'](?P<group>[\w.-]+):(?P<artifact>[\w.-]+)(?::[^"']*)?["']"""
        % CONFIGURATION
    ),
    # implementation group: 'group', name: 'artifact', version: 'version'
    re.compile(r"""\bgroup\s*[:=]\s*["'](?P<group>[^"']+)["']\s*,\s*name\s*[:=]\s*["'](?P<artifact>[^"']+)["']"""),
)
# Inline code that is a coordinate and nothing else. The group has a dot, which a host with a port may have too,
# and an image with a tag: neither is judged unless it has the SDK's group or artifact.
COORDINATE = re.compile(r"(?P<group>[A-Za-z][\w-]*(?:\.[\w-]+)+):(?P<artifact>[A-Za-z][\w.-]*)(?::[\w.${}+-]+)?")


def java_dependencies(markdown):
    """(line, group, artifact) of each Java dependency a page shows."""
    for block in MAVEN_DEPENDENCY.finditer(markdown):
        group, artifact = (re.search(MAVEN_PART % (part, part), block[1]) for part in ("groupId", "artifactId"))
        if group and artifact:
            yield markdown.count("\n", 0, block.start(1) + artifact.start()) + 1, group[1], artifact[1]
    for code in code_of(markdown):
        patterns = GRADLE if code.block else GRADLE + (COORDINATE,)
        for pattern in patterns:
            matches = [pattern.fullmatch(code.text)] if pattern is COORDINATE else pattern.finditer(code.text)
            yield from ((code.line, found["group"], found["artifact"]) for found in matches if found)


def java_problem(group, artifact, defined):
    ours = f"{defined.group}:{defined.artifact}"
    same_group, same_artifact = normal(group) == normal(defined.group), normal(artifact) == normal(defined.artifact)
    if (group, artifact) == (defined.group, defined.artifact) or not (same_group or same_artifact):
        return None
    if "$" in group + artifact:  # a property of the reader's own build
        return None
    if same_group and same_artifact:
        return f"is the Java SDK, which {JAVA_MANIFEST} names {ours}"
    if same_artifact:
        return f"has the Java SDK's artifact in another group: {JAVA_MANIFEST} names {ours}"
    return f"has the Java SDK's group, and {JAVA_MANIFEST} defines no artifact but {defined.artifact}"


def findings_in(page, markdown, defined, root=REPO_ROOT):
    found = []
    for command in commands_of(page, markdown):
        found += pip_findings(command, defined, root) if command.installer == "pip" else npm_findings(command, defined)
    for line, group, artifact in java_dependencies(markdown):
        problem = java_problem(group, artifact, defined)
        if problem:
            found.append(Finding(page, line, f"{group}:{artifact}", problem))
    return sorted(set(found))


def findings_of(root):
    defined = defined_in(root)
    return [
        finding
        for page in markdown_files(root)
        for finding in findings_in(page, (Path(root) / page).read_text(encoding="utf-8"), defined, root)
    ]


def disagreements(found, known):
    """(findings KNOWN_GAPS does not list, entries of KNOWN_GAPS that are no longer found)."""
    named = {(finding.file, finding.name) for finding in found}
    return [finding for finding in found if (finding.file, finding.name) not in known], sorted(set(known) - named)


# ---------------------------------------------------------------------------
# The repository


def test_the_manifests_name_a_package_each_and_the_python_one_has_extras():
    defined = defined_in(REPO_ROOT)
    assert all(defined), defined


def test_each_sdk_is_installed_by_a_command_that_is_read():
    """Were the reading to find no command for one of the three, the test below would hold nothing for it."""
    defined = defined_in(REPO_ROOT)
    pages = markdown_files(REPO_ROOT)
    assert "README.md" in pages
    installed, java = {"pip": set(), "npm": set()}, set()
    for page in pages:
        markdown = (REPO_ROOT / page).read_text(encoding="utf-8")
        for command in commands_of(page, markdown):
            installed[command.installer] |= set(packages_of(command)[0])
        java |= {(group, artifact) for _, group, artifact in java_dependencies(markdown)}
    with_an_extra = [requirement for requirement in installed["pip"] if requirement.extras]
    assert Requirement(defined.python, (), False) in installed["pip"], f"no page installs {defined.python} with pip"
    assert any(requirement.name == defined.python for requirement in with_an_extra), "no page installs an extra"
    assert Requirement(defined.npm, (), False) in installed["npm"], f"no page installs {defined.npm} with npm"
    assert (defined.group, defined.artifact) in java, f"no page shows {defined.group}:{defined.artifact}"


def test_every_install_command_names_what_the_manifests_define():
    unlisted, stale = disagreements(findings_of(REPO_ROOT), KNOWN_GAPS)
    assert not unlisted, (
        "an install command names a package or an extra the SDKs' manifests do not define. Mend the page, or list it "
        "in KNOWN_GAPS with its reason:\n" + "\n".join(map(str, unlisted))
    )
    assert not stale, (
        "KNOWN_GAPS lists what no install command names any more. Remove the entry:\n"
        + "\n".join(f"{file}: {name}" for file, name in stale)
    )


def test_every_known_gap_has_a_reason_of_one_line():
    for entry, reason in KNOWN_GAPS.items():
        assert len(entry) == 2 and reason.strip() and "\n" not in reason, entry


# ---------------------------------------------------------------------------
# Planted samples: the reading, held on its own

SAMPLE_EXTRAS = frozenset({"dev", "mcp", "rich", "key-store"})
SAMPLE = Defined("aim-sdk", SAMPLE_EXTRAS, "@opena2a/aim-sdk", "org.opena2a", "aim-sdk")


def names(markdown, page="docs/page.md", root=REPO_ROOT):
    return [(finding.line, finding.name) for finding in findings_in(page, markdown, SAMPLE, root)]


def installed_by(text):
    return [packages_of(command)[0] for command in commands_of("page.md", text)]


def test_quoted_extras_are_read():
    block = "```bash\npip install \"aim-sdk[rich]\"\npip install 'aim-sdk[mcp]'\npip install aim-sdk[dev]\n```\n"
    assert installed_by(block) == [
        [Requirement("aim-sdk", ("rich",), False)],
        [Requirement("aim-sdk", ("mcp",), False)],
        [Requirement("aim-sdk", ("dev",), False)],
    ]
    assert names(block) == []
    wrong = (
        "```bash\npip install \"aim-sdk[richer]\"\npip install 'aim-sdk[quantum]'\n```\n\n"
        "Or `pip install \"aim-sdk[tui]\"`.\n"
    )
    assert names(wrong) == [(2, "aim-sdk[richer]"), (3, "aim-sdk[quantum]"), (6, "aim-sdk[tui]")]


def test_several_extras_in_one_bracket_are_read_one_by_one():
    block = "```bash\npip install \"aim-sdk[rich,mcp]\"\npip install 'aim-sdk[dev, langchain , mcp,crew]'\n```\n"
    assert installed_by(block) == [
        [Requirement("aim-sdk", ("rich", "mcp"), False)],
        [Requirement("aim-sdk", ("dev", "langchain", "mcp", "crew"), False)],
    ]
    assert names(block) == [(3, "aim-sdk[crew]"), (3, "aim-sdk[langchain]")]


def test_a_version_pin_after_the_extras_is_not_part_of_the_name():
    block = (
        "```bash\npip install \"aim-sdk[rich]>=3.0.0,<4\"\npip install 'aim-sdk[pqc]==3.0.0'\n"
        "pip install aim-sdk==2.0.3 \"requests>=2.28\"\npip install \"aim-sdk[tui] ; python_version >= '3.9'\"\n"
        "pip install \"aim-sdk[gui] @ git+https://example.com/aim.git\"\n```\n"
    )
    assert installed_by(block)[:3] == [
        [Requirement("aim-sdk", ("rich",), False)],
        [Requirement("aim-sdk", ("pqc",), False)],
        [Requirement("aim-sdk", (), False), Requirement("requests", (), False)],
    ]
    assert names(block) == [(3, "aim-sdk[pqc]"), (5, "aim-sdk[tui]"), (6, "aim-sdk[gui]")]


def test_a_scoped_npm_name_is_read_with_its_scope_and_without_its_version():
    block = (
        "```bash\nnpm install @opena2a/aim-sdk\nnpm i --save-exact @opena2a/aim-sdk@1.5.0 express\n"
        "pnpm add @opena2a/aim-sdk@latest\nyarn add @opena2a/aim-sdk\nnpm install --prefix web @opena2a/aim-core\n```\n"
    )
    assert installed_by(block) == [
        [Requirement("@opena2a/aim-sdk", (), False)],
        [Requirement("@opena2a/aim-sdk", (), False), Requirement("express", (), False)],
        [Requirement("@opena2a/aim-sdk", (), False)],
        [Requirement("@opena2a/aim-sdk", (), False)],
        [Requirement("@opena2a/aim-core", (), False)],
    ]
    assert names(block) == []


def test_an_npm_name_with_another_scope_or_spelling_is_reported():
    block = (
        "```bash\nnpm install aim-sdk\nnpm add @opena2a/aim_sdk@2\npnpm add @OpenA2A/aim-sdk\n"
        "yarn add @opena2a-org/aim-sdk\nnpm install\nnpm install ./aim-sdk user/aim-sdk\n"
        "npm run install aim-sdk\n```\n\n"
        "In short, `npm i @openA2A/AIM-SDK`.\n"
    )
    assert names(block) == [
        (2, "aim-sdk"), (3, "@opena2a/aim_sdk"), (4, "@OpenA2A/aim-sdk"), (5, "@opena2a-org/aim-sdk"),
        (11, "@openA2A/AIM-SDK"),
    ]
    assert "is the TypeScript SDK" in findings_in("page.md", block, SAMPLE)[0].problem


def test_a_python_name_that_is_the_sdk_under_another_spelling_is_reported():
    block = (
        "```bash\npip install aim_sdk\npip3 install AIM-SDK\npython -m pip install --upgrade aim.sdk\n"
        "python3.12 -m pip install Aim_Sdk[rich]\nuv add aimsdk\nuv pip install aim-sdk\npoetry add aim_sdk\n"
        "pip install aim-sdk-python aim-core aims\n```\n"
    )
    assert names(block) == [
        (2, "aim_sdk"), (3, "AIM-SDK"), (4, "aim.sdk"), (5, "Aim_Sdk"), (6, "aimsdk"), (8, "aim_sdk"),
    ]
    finding = findings_in("docs/page.md", "Run `pip install aim_sdk`.\n", SAMPLE)[0]
    assert str(finding) == f"docs/page.md:1: `aim_sdk` is the Python SDK, which {PYTHON_MANIFEST} names aim-sdk"


def test_an_extra_is_compared_as_pip_compares_it_and_a_placeholder_is_left_out():
    block = "```bash\npip install \"aim-sdk[Rich,key_store]\"\npip install \"aim-sdk[<extra>]\" \"aim-sdk[...]\"\n```\n"
    assert names(block) == []
    assert names("Run `pip install 'aim_sdk[Richer]'`.\n") == [(1, "aim_sdk"), (1, "aim_sdk[Richer]")]


def test_options_and_their_values_are_not_packages():
    block = (
        "```bash\npip install -r aim_sdk --upgrade -c AIM-SDK --index-url https://example.com/aim_sdk aim-sdk\n"
        "pip install --target=aim_sdk -q aim-sdk\nnpm install --registry aim-sdk -D @opena2a/aim-sdk\n```\n"
    )
    assert installed_by(block) == [
        [Requirement("aim-sdk", (), False)],
        [Requirement("aim-sdk", (), False)],
        [Requirement("@opena2a/aim-sdk", (), False)],
    ]


def test_uv_and_poetry_name_extras_with_an_option_too():
    block = (
        "```bash\nuv add aim-sdk --extra rich --extra tui\npoetry add aim-sdk --extras \"mcp gui\"\n"
        "poetry add aim-sdk -E dev\nuv add \"aim-sdk[cli]\"\nuv add requests --extra socks\n```\n"
    )
    assert names(block) == [(2, "aim-sdk[tui]"), (3, "aim-sdk[gui]"), (5, "aim-sdk[cli]")]


def test_a_command_ends_where_the_shell_ends_it():
    block = (
        "```bash\npip install aim-sdk && echo aim_sdk\npip install aim-sdk; pip install aim_sdk\n"
        "pip install aim-sdk  # not aim_sdk\npip install aim-sdk | tee aim_sdk\n(pip install aim-sdk) aim_sdk\n"
        "pip install \\\n    requests \\\n    aim_sdk[tui]\npip install aim-sdk\n```\n"
    )
    assert names(block) == [(3, "aim_sdk"), (7, "aim_sdk"), (7, "aim_sdk[tui]")]
    # Inside a string of other code, the command ends with the string.
    other = (
        "```python\nprint(\"Install it: pip install aim_sdk\")\n"
        "subprocess.run('pip install aimsdk', shell=True)\n```\n\n"
        "```yaml\n- run: pip install AIM_SDK\n# DO NOT pip install - the aim_sdk folder is downloaded\n```\n\n"
        "```dockerfile\nRUN pip install --no-cache-dir aim-sdk[tui]\n```\n"
    )
    assert names(other) == [(2, "aim_sdk"), (3, "aimsdk"), (7, "AIM_SDK"), (12, "aim-sdk[tui]")]


def test_commands_are_read_in_code_and_on_a_line_of_their_own():
    prose = (
        "To pip install aim_sdk, or to npm install aim-sdk, see below.\n"
        "Run `pip install aim-sdk`, not `pipx install aim_sdk`.\n"
    )
    assert names(prose) == []
    alone = "Run it yourself\npip install aim_sdk\n\n- $ npm install aim-sdk\n\n    uv add aim_sdk  # indented\n"
    assert names(alone) == [(2, "aim_sdk"), (4, "aim-sdk"), (6, "aim_sdk")]
    nested = (
        "> ```\n> $ pip install aim_sdk\n> ```\n\n"
        "1. Then:\n   ~~~sh\n   sudo -H .venv/bin/pip install aim_sdk\n   ~~~\n"
    )
    assert names(nested) == [(2, "aim_sdk"), (7, "aim_sdk")]


def test_the_sdk_installed_from_its_folder_is_held_to_its_extras(tmp_path):
    (tmp_path / "examples" / "agent").mkdir(parents=True)
    (tmp_path / "examples" / "agent" / "pyproject.toml").write_text("[project]\nname = 'agent'\n", encoding="utf-8")

    def found(markdown, page="docs/page.md"):
        return names(markdown, page, tmp_path)

    assert found("```bash\npip install -e \"sdk/python[dev,mcp]\"\npip install -e 'sdk/python[dev,docs]'\n```\n") == [
        (3, "sdk/python[docs]"),
    ]
    assert found("```bash\npip install \"./sdk/python[tui]\" '../../sdk/python[gui]' \"other/python[x]\"\n```\n") == [
        (2, "../../sdk/python[gui]"), (2, "./sdk/python[tui]"),
    ]
    # A bare `.` is the folder the block's cd lines lead to, from the page or from the root.
    moved = "```bash\ngit clone https://example.com/aim.git\ncd aim/sdk/python\npip install -e \".[tui]\"\n```\n"
    assert found(moved) == [(4, ".[tui]")]
    assert found("```bash\ncd sdk/python && pip install -e '.[tui]'\n```\n") == [(2, ".[tui]")]
    assert found("```console\n$ cd sdk/python\n$ pip install -e '.[tui]'.\n```\n") == [(3, ".[tui]")]
    assert found("```bash\ncd ../sdk\ncd python\npip install '.[tui]'\n```\n") == [(4, ".[tui]")]
    assert found("```bash\ncd my-agent\npip install -e \".[test]\"\n```\n") == []
    # The folder the dashboard's archive unpacks to is the SDK too.
    unpacked = "```bash\ncd ~/projects  # where the archive is\ncd aim-sdk-python\npip install -e \".[tui]\"\n```\n"
    assert found(unpacked) == [(4, ".[tui]")]
    assert found("Run `pip install \"./aim-sdk-python[tui]\" \"./aim-core[x]\"`.\n") == [(1, "./aim-sdk-python[tui]")]
    assert found("```bash\ncd sdk/python\n```\n\n```bash\ncd ../web && pip install '.[test]'\n```\n") == []
    # With no cd, it is the SDK unless the page stands beside a Python project of its own.
    assert found("Then `pip install -e \".[tui]\"`.\n") == [(1, ".[tui]")]
    assert found("Then `pip install -e \".[tui]\"`.\n", "sdk/python/docs/page.md") == [(1, ".[tui]")]
    assert found("Then `pip install -e \".[tui]\"`.\n", "examples/agent/README.md") == []
    assert found("Then `pip install -e .` or `pip install -e \".[dev]\"`.\n") == []


def test_a_maven_dependency_is_held_to_the_group_and_the_artifact():
    def dependency(group, artifact):
        return (
            f"```xml\n<dependency>\n    <groupId>{group}</groupId>\n    <artifactId>{artifact}</artifactId>\n"
            "    <version>2.0.0</version>\n</dependency>\n```\n"
        )

    assert names(dependency("org.opena2a", "aim-sdk")) == []
    assert names(dependency("org.slf4j", "slf4j-api")) == []
    assert names(dependency("${project.groupId}", "aim-sdk")) == []
    assert names(dependency("com.opena2a", "aim-sdk")) == [(4, "com.opena2a:aim-sdk")]
    assert names(dependency("org.opena2a", "aim-core")) == [(4, "org.opena2a:aim-core")]
    assert names(dependency("org.opena2a", "aim_sdk")) == [(4, "org.opena2a:aim_sdk")]
    both = dependency("org.opena2a", "aim-sdk") + "\n" + dependency("io.opena2a", "aim-sdk")
    assert names(both) == [(12, "io.opena2a:aim-sdk")]
    problems = [
        findings_in("page.md", dependency(*pair), SAMPLE)[0].problem
        for pair in (("com.opena2a", "aim-sdk"), ("org.opena2a", "aim-core"), ("Org.OpenA2A", "aim-sdk"))
    ]
    assert problems == [
        f"has the Java SDK's artifact in another group: {JAVA_MANIFEST} names org.opena2a:aim-sdk",
        f"has the Java SDK's group, and {JAVA_MANIFEST} defines no artifact but aim-sdk",
        f"is the Java SDK, which {JAVA_MANIFEST} names org.opena2a:aim-sdk",
    ]


def test_a_gradle_dependency_line_and_an_inline_coordinate_are_read():
    block = (
        "```groovy\ndependencies {\n    implementation 'org.opena2a:aim-sdk:2.0.0'\n"
        "    implementation 'org.opena2a:aim:2.0.0'\n    testImplementation(\"com.opena2a:aim-sdk:2.0.0\")\n"
        "    api group: 'org.opena2a', name: 'aim-java', version: '2.0.0'\n"
        "    runtimeOnly 'org.slf4j:slf4j-simple:2.0.9'\n}\n```\n\n"
        "Add `org.opena2a:aim-sdk`, not `org.opena2a.aim:aim-sdk:2.0.0`,\n"
        "to reach `localhost:8080` and `did:opena2a:aim-sdk:1`.\n"
    )
    assert names(block) == [
        (4, "org.opena2a:aim"), (5, "com.opena2a:aim-sdk"), (6, "org.opena2a:aim-java"),
        (11, "org.opena2a.aim:aim-sdk"),
    ]


def test_the_manifests_are_read_and_installed_folders_are_not(tmp_path):
    def write(name, text):
        path = tmp_path / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    write(
        PYTHON_MANIFEST,
        "from setuptools import setup\nsetup(\n    name='planted-sdk',\n    install_requires=['requests'],\n"
        "    extras_require={'fast': ['orjson'], 'cli': ['rich']},\n)\n",
    )
    write(NPM_MANIFEST, '{"name": "@planted/sdk", "version": "1.0.0"}\n')
    write(
        JAVA_MANIFEST,
        '<?xml version="1.0" encoding="UTF-8"?>\n<project xmlns="http://maven.apache.org/POM/4.0.0">\n'
        "  <parent><groupId>org.parent</groupId><artifactId>parent</artifactId></parent>\n"
        "  <groupId>org.planted</groupId>\n  <artifactId>planted-sdk</artifactId>\n  <dependencies>\n"
        "    <dependency><groupId>org.other</groupId><artifactId>other</artifactId></dependency>\n"
        "  </dependencies>\n</project>\n",
    )
    planted = Defined("planted-sdk", frozenset({"fast", "cli"}), "@planted/sdk", "org.planted", "planted-sdk")
    assert defined_in(tmp_path) == planted

    wrong = "```bash\npip install \"planted_sdk[slow]\"\nnpm install @Planted/sdk\n```\n\nAdd `org.planted:sdk`.\n"
    write("README.md", "```bash\npip install \"planted-sdk[fast,cli]\"\nnpm install @planted/sdk\n```\n")
    write("docs/guide.md", wrong)
    write("apps/web/README.mdx", "Run `pnpm add sdk`.\n")
    write("notes/page.md", wrong)  # not a folder that is read
    write("NOTES.md", wrong)
    write("docs/node_modules/sdk/README.md", wrong)
    write("sdk/python/.venv/lib/python3.12/site-packages/sdk/README.md", wrong)
    write("sdk/python/planted_sdk.egg-info/NOTES.md", wrong)

    assert markdown_files(tmp_path) == ["README.md", "docs/guide.md", "apps/web/README.mdx"]
    found = findings_of(tmp_path)
    assert [(finding.file, finding.line, finding.name) for finding in found] == [
        ("docs/guide.md", 2, "planted_sdk"),
        ("docs/guide.md", 2, "planted_sdk[slow]"),
        ("docs/guide.md", 3, "@Planted/sdk"),
        ("docs/guide.md", 6, "org.planted:sdk"),
        ("apps/web/README.mdx", 1, "sdk"),
    ]
    assert "defines only cli, fast" in found[1].problem


def test_known_gaps_are_held_both_ways():
    found = findings_in("docs/page.md", "```bash\npip install aim_sdk\npip install aim_sdk\n```\n", SAMPLE)
    listed = {("docs/page.md", "aim_sdk"): "The page spells the import name."}
    assert disagreements(found, {}) == (found, [])
    assert disagreements(found, listed) == ([], [])
    assert disagreements([], listed) == ([], [("docs/page.md", "aim_sdk")])
    elsewhere = {("docs/other.md", "aim_sdk"): "Another page."}
    assert disagreements(found, elsewhere) == (found, [("docs/other.md", "aim_sdk")])
