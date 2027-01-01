"""
Every file the deployment pages tell an operator to run, copy, edit or pass to a
command is in the tree.

An operator deploys from three pages: infrastructure/README.md,
infrastructure/DEPLOYMENT.md and docs/DEPLOYMENT.md. A script the page runs, or a
compose file it passes, that the tree does not have stops the operator at that step.
This file reads the three pages, collects those names, and holds each to the files
git lists.

The reading is the one test_examples_readme_paths.py gives the examples' READMEs,
and its functions are used here: the code blocks tagged as shell and the untagged
ones, with comments and the blocks that draw a folder tree left out, and inline code
that is not the text of a link. A command names the script it runs (directly, or
through bash, sh, python3 or node), the files it copies or opens, the file an option
such as `-f` or `--env-file` takes, the folder of a `cd`, and its other arguments
that are written as a path.

Three things differ from that test, because these pages are written for an operator
who stands at the repository's root as often as beside the page, and hold much prose:

- Where a path is read from. A path is met when it exists from the repository's
  root, from the page's own folder, or from the folder the last `cd` before it in
  the same block names.
- What counts as a path where the text is not known to be a command. Inline code,
  a line of an untagged block, and an argument of a program the helper does not
  know (`helm`, `vault`, `cosign`) hold image names, chart names, routes and media
  types. There a word is a path only when it is marked as one: it starts with `./`
  or `../`, ends with `/`, ends with a file extension the helper knows, or starts
  with the name of a file or folder at the repository's root or beside the page.
  Inline code is read as a command only when it starts with a command the helper
  knows or with such a path; one word of inline code that is such a path is a file
  the prose names.
- What is inside a container. After `exec` or `run`, the words of a `docker`,
  `docker compose` or `kubectl` command are the container's; only the file an
  option takes (`--env-file`) is the operator's.

Left out, by rule: a URL, an absolute path, a path under `~`, a pattern, and a path
that holds a placeholder or a variable (`<...>`, `$NAME`, `{...}`). Left out too is
a file that a command shown earlier on the same page creates: the target of a cp or
mv, a touch, a mkdir, an output redirect, and the other outputs the helper's
created_by() knows (a `git clone`, the `-o` of curl). Two more commands create
files here: `curl -O <URL>` writes the URL's last name, and after an `unzip`, or a
`tar` that extracts, the rest of the block is not judged, since nothing on the page
says what the archive holds.

Every other named path that is missing is a gap, listed in KNOWN_GAPS with what the
reader meets. The pages are not mended here.
"""

import posixpath
import re
from typing import NamedTuple

from .test_examples_readme_paths import (
    FILE_NAME,
    KNOWN_COMMANDS,
    PATH_OPTIONS,
    PREFIXES,
    REPO_ROOT,
    WORKS_IN,
    Tree,
    code_of,
    command_lines,
    created_by,
    is_python,
    looks_like_a_path,
    paths_read,
    relative_path,
    repository,
    words_of,
)

PAGES = ("infrastructure/README.md", "infrastructure/DEPLOYMENT.md", "docs/DEPLOYMENT.md")

# Pages of PAGES that name no path at all. None today. A page listed here fails the
# test once it names a path, and a page not listed here fails it when none is read.
PAGES_THAT_NAME_NO_PATH = ()

# (page, the path as the page writes it) -> what the reader meets.
# An entry goes when the page or the tree is mended: the test fails on an entry that
# is no longer missing, or that the page no longer names.
KNOWN_GAPS = {
    ("docs/DEPLOYMENT.md", "aim-cloud/.github/workflows/deploy.yml"):
        "The reader finds no aim-cloud folder in this repository: the page says the workflow is in the private "
        "mirror opena2a-org/aim-cloud, so the path cannot be opened from here.",
    ("docs/DEPLOYMENT.md", "145_agent_revoked_at.sql"):
        "The reader finds no file of that name at the root or in docs/: the migration is "
        "apps/backend/migrations/145_agent_revoked_at.sql, and the page names it without its folder.",
    ("docs/DEPLOYMENT.md", "154_audit_rows_stay_when_a_user_or_organization_is_deleted.sql"):
        "The reader finds no file of that name at the root or in docs/: the migration is in "
        "apps/backend/migrations/, and the page names it without its folder.",
}


# ---------------------------------------------------------------------------
# The paths a page names

# After one of these words, the rest of the command is run in a container.
IN_A_CONTAINER = {"docker": ("exec", "run"), "docker-compose": ("exec", "run"), "kubectl": ("exec", "run")}


class Named(NamedTuple):
    line: int
    written: str
    places: tuple  # the paths, from the repository's root, that the name may stand for
    created: bool  # by a command the page shows before it

    def missing_from(self, tree):
        return not self.created and not any(tree.has(place) for place in self.places)


def host_side(program, args):
    """The arguments of a command that are the operator's own: after `exec` or `run`
    only an option that takes a file, and the file it takes, are kept."""
    starts = [at for at, arg in enumerate(args) if arg in IN_A_CONTAINER.get(program, ())]
    if not starts:
        return args
    options, kept, rest = PATH_OPTIONS.get(program, ()), args[: starts[0] + 1], args[starts[0] + 1 :]
    for at, arg in enumerate(rest):
        if arg.partition("=")[0] in options or (at and rest[at - 1] in options):
            kept.append(arg)
    return kept


def downloaded(program, args):
    """The files `curl -O <URL>` and `wget <URL>` write: the last name of each URL."""
    short = "".join(arg[1:] for arg in args if re.fullmatch(r"-[A-Za-z]+", arg))
    if program == "curl":
        writes = "O" in short or "--remote-name" in args
    else:
        writes = program == "wget" and "O" not in short and "--output-document" not in args
    urls = [arg.split("?")[0].rstrip("/") for arg in args if "://" in arg] if writes else []
    return [name for name in map(posixpath.basename, urls) if name]


def unpacks(program, args):
    """Whether a command unpacks an archive, whose files no line of the page lists."""
    if program == "tar":
        return "--extract" in args or any(re.fullmatch(r"-?[A-Za-z]*x[A-Za-z]*", arg) for arg in args[:1])
    return program == "unzip"


class Reader:
    """Collects the paths one page names, in the order it names them."""

    def __init__(self, page, tree):
        self.home, self.tree = posixpath.dirname(page), tree
        self.named, self.made = [], []
        self.entered = None  # the folder of the last `cd` of the block, when the tree has it
        self.unpacked = False  # an archive was unpacked earlier in the block

    def places(self, written):
        """Where `written` may be, from the repository's root: read from the folder of
        the last `cd`, from the root, and from the page's folder. Empty when it is not
        a path this file judges."""
        path = relative_path(written)
        if path is None:
            return ()
        folders = ([] if self.entered is None else [self.entered]) + ["", self.home]
        return tuple(dict.fromkeys(posixpath.normpath(posixpath.join(folder, path)) for folder in folders))

    def marked(self, word):
        """Whether a word is written as a path of the repository. Asked where a word
        may as well be an image, a chart, a route or a media type."""
        path = relative_path(word)
        if path is None:
            return False
        if word.startswith(("./", "../")) or path.endswith("/") or FILE_NAME.fullmatch(posixpath.basename(path)):
            return True
        first = path.split("/")[0]
        return "/" in path and any(self.tree.has(posixpath.join(folder, first)) for folder in ("", self.home))

    def name(self, line, written):
        places = self.places(written)
        if places:
            created = self.unpacked or any(
                place == made or place.startswith(made + "/") for place in places for made in self.made
            )
            self.named.append(Named(line, written, places, created))

    def enter(self, line, target):
        """The folder a `cd` to `target` leads to, which the page thereby names. None
        when the tree has no such folder, as after a `git clone`: the paths after it
        are then read from the root and from the page's folder alone."""
        self.name(line, target)
        return next((place for place in self.places(target) if place in self.tree.folders), None)

    def run(self, line, words, redirected, shell):
        """Read one command: its words without the operators, and its `>` targets.
        `shell` says the text is known to be a command, as in a block tagged as shell."""
        while words and (words[0] in PREFIXES or re.match(r"\w+=", words[0])):
            words = words[1:]
        if not words:
            return
        program, args = words[0], words[1:]
        known = program in KNOWN_COMMANDS or is_python(program)
        is_a_file = program != "." and (looks_like_a_path(program) if shell else self.marked(program))
        if not (shell or known or is_a_file):
            return  # prose, or the output of a command
        if is_a_file:
            self.name(line, program)
        if program in ("cd", "pushd"):
            self.entered = self.enter(line, args[0] if args else "~")
            return
        outer = self.entered
        if program in WORKS_IN and WORKS_IN[program] in args[:-1]:
            at = args.index(WORKS_IN[program])
            self.entered = self.enter(line, args[at + 1])
            args = args[:at] + args[at + 2 :]
        if program == "uv" and args[:2] == ["pip", "install"]:
            program, args = "pip", args[1:]
        elif is_python(program) and args[:2] == ["-m", "pip"]:
            program, args = "pip", args[2:]
        program = "pip" if program == "pip3" else program
        args = host_side(program, args)

        made = created_by(program, args, redirected, lambda target: any(
            place in self.tree.folders for place in self.places(target)
        ))
        made += downloaded(program, args)
        for written in paths_read(program, args):
            if written in made or (program in ("cp", "mv") and written == args[-1]):
                continue
            if known or is_a_file or self.marked(written):
                self.name(line, written)
        self.made += [place for target in made for place in self.places(target)]
        self.unpacked = self.unpacked or unpacks(program, args)
        self.entered = outer

    def read(self, markdown):
        for code in code_of(markdown):
            self.entered, self.unpacked, outer = None, False, []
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
                        self.run(line, words, redirected, shell=code.kind == "shell")
                    words, redirected, closed = [], [], word.endswith(")")
                    for character in word:  # a subshell's `cd` ends with it
                        if character == "(":
                            outer.append(self.entered)
                        elif character == ")" and outer:
                            self.entered = outer.pop()
        return self.named


def named_paths(page, markdown, tree):
    return Reader(page, tree).read(markdown)


def missing_paths(page, markdown, tree):
    """{(page, path as written): where the page names it} of each named path that is
    in none of the places it is read from."""
    missing = {}
    for named in named_paths(page, markdown, tree):
        if named.missing_from(tree):
            missing.setdefault(
                (page, named.written),
                f"{page}:{named.line}: {named.written} is not at {' or '.join(named.places)}",
            )
    return missing


def pages():
    return {page: (REPO_ROOT / page).read_text(encoding="utf-8") for page in PAGES}


# ---------------------------------------------------------------------------
# Tests


def test_each_page_names_paths_unless_it_is_listed_as_naming_none():
    tree = repository()
    assert set(PAGES_THAT_NAME_NO_PATH) <= set(PAGES), "PAGES_THAT_NAME_NO_PATH lists a page this file does not read"
    for page, markdown in pages().items():
        named = named_paths(page, markdown, tree)
        if page in PAGES_THAT_NAME_NO_PATH:
            assert not named, (
                f"{page} is listed as naming no path and now names {named[0].written} on line {named[0].line}: "
                "remove it from PAGES_THAT_NAME_NO_PATH"
            )
        else:
            assert named, f"no path was read from {page}: the reading is broken, or the page now names none"
            assert any(tree.has(place) for path in named for place in path.places), (
                f"no path read from {page} is in the tree"
            )


def test_every_path_a_page_names_exists_or_is_a_listed_gap():
    tree = repository()
    missing = {}
    for page, markdown in pages().items():
        missing.update(missing_paths(page, markdown, tree))
    unlisted = [where for key, where in missing.items() if key not in KNOWN_GAPS]
    assert not unlisted, "the deployment pages name paths that are not in the tree:\n" + "\n".join(unlisted)
    mended = [f"{page}: {written}" for page, written in KNOWN_GAPS if (page, written) not in missing]
    assert not mended, "no longer missing, or no longer named; remove from KNOWN_GAPS:\n" + "\n".join(mended)


def test_each_listed_gap_names_one_of_the_pages_and_says_what_the_reader_meets():
    for (page, written), meets in KNOWN_GAPS.items():
        assert page in PAGES, f"{page} is not a page this file reads"
        assert written.strip(), f"{page}: an entry without a path"
        assert meets.strip().endswith("."), f"{page}: {written}: one sentence on what the reader meets"


SAMPLE_TREE = Tree([
    "compose.yml", "scripts/there.sh", "scripts/settings.example", "ops/README.md", "ops/local.sh", "ops/stack/up.sh",
    "ops/stack/compose.yml", "ops/guide.md",
])


def read_sample(markdown):
    """(path as written, whether it is reported missing) of each path a sample names."""
    named = named_paths("ops/README.md", markdown, SAMPLE_TREE)
    return [(path.written, path.missing_from(SAMPLE_TREE)) for path in named]


def reported(markdown):
    return [written for _, written in missing_paths("ops/README.md", markdown, SAMPLE_TREE)]


def test_a_command_that_runs_a_missing_script_is_reported():
    markdown = "```bash\n./scripts/absent.sh\nbash scripts/gone.sh --now\npython3 tools/lost.py\nnode lost.js\n```\n"
    assert reported(markdown) == ["./scripts/absent.sh", "scripts/gone.sh", "tools/lost.py", "lost.js"]
    where = missing_paths("ops/README.md", markdown, SAMPLE_TREE)[("ops/README.md", "scripts/gone.sh")]
    assert where == "ops/README.md:3: scripts/gone.sh is not at scripts/gone.sh or ops/scripts/gone.sh"


def test_a_command_that_runs_an_existing_script_is_not_reported():
    markdown = "```bash\n./scripts/there.sh\nsh scripts/there.sh\n```\n\nRun `bash scripts/there.sh` again.\n"
    assert read_sample(markdown) == [
        ("./scripts/there.sh", False), ("scripts/there.sh", False), ("scripts/there.sh", False),
    ]


def test_a_path_is_read_from_the_root_from_the_page_folder_and_from_the_folder_of_a_cd():
    markdown = "```bash\n./local.sh\ndocker compose -f compose.yml up -d\ncd ops/stack\n./up.sh\n./down.sh\n```\n"
    assert read_sample(markdown) == [
        ("./local.sh", False),  # beside the page
        ("compose.yml", False),  # at the root
        ("ops/stack", False),
        ("./up.sh", False),  # in the folder of the cd
        ("./down.sh", True),
    ]
    # The cd ends with its block.
    assert reported("```bash\ncd ops/stack\n```\n\n```bash\n./up.sh\n```\n") == ["./up.sh"]
    assert reported("```bash\n(cd ops/stack && ./up.sh)\n./up.sh\n```\n") == ["./up.sh"]
    assert reported("```bash\ncd ops/nowhere\n```\n") == ["ops/nowhere"]


def test_a_file_given_with_an_option_and_the_source_of_a_cp_are_read():
    markdown = (
        "```bash\ndocker compose -f absent.yml --env-file prod.env up -d\ncp scripts/settings.sample settings.json\n"
        "kubectl apply -f k8s/backend.yaml\n```\n"
    )
    assert reported(markdown) == ["absent.yml", "prod.env", "scripts/settings.sample", "k8s/backend.yaml"]


def test_a_file_made_by_an_earlier_command_is_not_reported():
    markdown = (
        "```bash\ncp scripts/settings.example settings.json\nnano settings.json\n./scripts/there.sh > out.env\n"
        "mkdir -p work/logs\ntouch work/run.sh\nmv settings.json work/final.json\n```\n\n"
        "Then run `bash work/run.sh`, and `docker compose --env-file out.env -f work/final.json up`.\n"
    )
    assert read_sample(markdown) == [
        ("scripts/settings.example", False),
        ("settings.json", False),
        ("./scripts/there.sh", False),
        ("settings.json", False),
        ("work/run.sh", False),
        ("out.env", False),
        ("work/final.json", False),
    ]
    # Before the command that makes it, the file is missing.
    too_early = "```bash\nnano settings.json\ncp scripts/settings.example settings.json\n```\n"
    assert reported(too_early) == ["settings.json"]


def test_a_downloaded_script_and_a_cloned_folder_are_not_reported():
    markdown = (
        "```bash\ncurl -sSLO https://example.com/scripts/install.sh\nbash install.sh\n"
        "curl -fsSL https://example.com/get -o get.sh\nsh get.sh\n"
        "git clone https://example.com/org/project.git\ncd project\n./scripts/there.sh\n./scripts/absent.sh\n```\n"
    )
    assert reported(markdown) == ["./scripts/absent.sh"]
    printed_only = "```bash\ncurl -sSL https://example.com/scripts/install.sh\nbash install.sh\n```\n"
    assert reported(printed_only) == ["install.sh"]


def test_what_an_unpacked_archive_holds_is_not_judged_to_the_end_of_its_block():
    markdown = "```bash\n./before/install\nunzip tool.zip\nsudo ./tool/install\n```\n\n```bash\n./tool/install\n```\n"
    assert read_sample(markdown) == [("./before/install", True), ("./tool/install", False), ("./tool/install", True)]


def test_a_path_with_a_placeholder_or_a_variable_is_left_out():
    markdown = (
        "```bash\nkubectl apply -f <manifests>/backend.yaml\nbash $HOME/run.sh\n./scripts/${NAME}.sh\n"
        "cp deploy/{provider}/env.example .env\n```\n\nEdit `<manifests>/ingress.yaml` and `deploy/{provider}/`.\n"
    )
    assert read_sample(markdown) == []


def test_a_url_an_absolute_path_and_a_path_in_a_container_are_left_out():
    markdown = (
        "```bash\nbash /opt/aim/run.sh\nopen http://localhost:3000/setup.html\ncat ~/notes.md\n"
        "docker compose -f compose.yml exec -T backend ./aim-check scripts/inside.sh\n"
        "docker compose exec backend /app/aim-bootstrap --yes\n"
        "docker run --env-file absent.env image ./entry.sh\n```\n"
    )
    assert read_sample(markdown) == [("compose.yml", False), ("absent.env", True)]


def test_only_a_word_written_as_a_path_is_read_from_prose_and_from_unknown_programs():
    markdown = (
        "Pull `ghcr.io/org/aim-server`, accept `application/vnd.oci.image+json` and call `POST /api/v1/agents`.\n"
        "The rule allows `127.0.0.0/8`. Open `guide.md`, `scripts/there.sh` and `ops/stack/`, then edit `absent.yml`,\n"
        "`scripts/gone/` and `ops/lost`. See [`linked.md`](linked.md). `aim-server migrate` reads `POSTGRES_HOST`.\n\n"
        "```bash\nhelm install postgres bitnami/postgresql\nvault kv put kv/aim/production name=value\n"
        "cosign verify ghcr.io/org/aim-server:latest\nhelm install aim charts/aim\nhelm upgrade aim ./chart\n```\n\n"
        "```\n./scripts/there.sh\nStarted scripts/printed.sh in 2s\n```\n"
    )
    assert read_sample(markdown) == [
        ("guide.md", False),
        ("scripts/there.sh", False),
        ("ops/stack/", False),
        ("absent.yml", True),
        ("scripts/gone/", True),
        ("ops/lost", True),
        ("./chart", True),
        ("./scripts/there.sh", False),
    ]


def test_a_block_that_is_not_shell_is_not_read():
    markdown = "```yaml\n# deploy/ingress.yaml\nscript: ./scripts/absent.sh\n```\n\n```env\nCONFIG=./absent.env\n```\n"
    assert read_sample(markdown) == []
