"""
Every service and container the Markdown's docker commands name is one the compose
files define.

Docker is the main way to host AIM, and the pages tell an operator to type commands
such as `docker compose logs backend` and `docker logs aim-backend`. A service renamed
in a compose file leaves those commands answering "no such service". This file reads
the commands and holds the names in them to the compose files in the tree.

Read: every Markdown file git tracks, except those named CHANGELOG.md and those under
docs/releases/, which are history. In them, the code blocks tagged as shell, the
untagged ones, and inline code, as test_examples_readme_paths.py reads them, and also
the lines of a here-document, since a page may have the operator write a script with one.

Services. The names `docker compose` and `docker-compose` give to the subcommands in
COMPOSE_COMMANDS. Each has to be under `services:` of a compose file the command reads:
- with -f or --file, the files it names, each read from the folder of the last `cd` in
  the same block, then from the page's folder, then from the repository's root. A file
  that is in none of them is a finding, whatever the subcommand;
- with no -f, the default compose file of the folder of the last `cd` in the block. As
  Compose does, a folder without one is left for the folder above it. Where no `cd`
  leads to a folder of the tree, it is the default compose file beside the page, and
  without one there, the one at the root.

Containers. The names plain `docker` gives to the subcommands in DOCKER_COMMANDS. Each
has to be a `container_name` of some compose file, where `${NAME:-default}` stands for
its default, or a name the same page gives with `docker run --name`. A name in the form
Compose makes itself (project, service, number) is judged by its service.

Not judged: `docker compose ps` and `docker compose cp`, a placeholder, a word of digits
alone (what `2>&1` leaves), an image given to `docker inspect`, and a compose file named
by an absolute path.

Held elsewhere too, in part: docs-compose-names.test.ts, outer-markdown-compose.test.ts,
docs-root-tests-apps-compose-names.test.ts and markdown-docker-object-names.test.ts in
sdk/typescript/tests/ read fewer subcommands, and take no name of the form Compose makes.

A name that fails is listed in KNOWN_GAPS, which is held both ways: a finding that is not
listed fails, and so does an entry that is no longer found. No page is mended here.
"""

import posixpath
import re
from typing import NamedTuple

import pytest
import yaml  # installed with `responses`, one of setup.py's dev packages

from .test_deployment_docs_name_files_that_exist import Reader
from .test_examples_readme_paths import (
    PREFIXES,
    REPO_ROOT,
    Tree,
    relative_path,
    repository,
)
from .test_markdown_python_imports import markdown_files

# (page, "service", "container" or "compose file", the name as the page writes it) ->
# what is wrong. An entry goes when the page or the compose file is mended.
KNOWN_GAPS = {
    ("docs/use-cases/fleet-governance.md", "service", "aim-server"):
        "No compose file in the tree has this service: the page has the reader write a docker-compose.yml of their own "
        "that defines it, and the repository's compose files call the same server backend.",
}


# ---------------------------------------------------------------------------
# The compose files

# The names Compose looks for when it is given no file, in its order.
DEFAULT_FILES = ("compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml")
COMPOSE_FILE = re.compile(r"(?:.*/)?(?:docker-)?compose(?:[.-][\w.-]+)?\.ya?ml")
WITH_DEFAULT = re.compile(r"\$\{\w+:?-([^{}]*)\}")


def with_defaults(value):
    """`value` with each `${NAME:-default}` replaced by its default, the innermost first."""
    while WITH_DEFAULT.search(value):
        value = WITH_DEFAULT.sub(lambda variable: variable[1], value)
    return value


class ComposeFiles:
    """What the compose files of a tree define. `read` gives the text of a file."""

    def __init__(self, tree, read):
        self.tree, self.read, self.known = tree, read, {}
        self.files = sorted(name for name in tree.files if COMPOSE_FILE.fullmatch(name))
        defined = [self.services(name) for name in self.files]
        self.all_services = {service for services in defined for service in services}
        self.containers = {
            with_defaults(str(settings["container_name"]))
            for services in defined for settings in services.values() if (settings or {}).get("container_name")
        }

    def services(self, name):
        if name not in self.known:
            self.known[name] = (yaml.safe_load(self.read(name)) or {}).get("services") or {}
        return self.known[name]

    def default_in(self, folder):
        """The file Compose reads in a folder, when the folder holds one."""
        places = [posixpath.normpath(posixpath.join(folder, name)) for name in DEFAULT_FILES]
        return next((place for place in places if place in self.tree.files), None)

    def default_from(self, folder):
        """The file Compose reads when run in a folder: its own, or that of the nearest folder above."""
        while True:
            found = self.default_in(folder)
            if found or folder in ("", "."):
                return found
            folder = posixpath.dirname(folder)

    def has_container(self, name):
        if name in self.containers:
            return True
        made = re.fullmatch(r"(.+)[-_]\d+", name)
        return made is not None and any(
            re.fullmatch(r".+[-_]" + re.escape(service), made[1]) for service in self.all_services
        )


# ---------------------------------------------------------------------------
# The names in a command

# The options that take a value, before the subcommand and after it. An option that is
# not here takes none. `-f` is a file before the subcommand of `docker compose`, and is
# "follow" or "force" after it.
COMPOSE_OPTIONS = {
    "-f", "--file", "-p", "--project-name", "--profile", "--env-file", "--project-directory", "--ansi", "--progress",
    "--parallel",
}
DOCKER_OPTIONS = {
    "-c", "--context", "-H", "--host", "-l", "--log-level", "--config", "--tlscacert", "--tlscert", "--tlskey",
}
COMPOSE_COMMANDS = {
    "build": {"--build-arg", "--builder", "-m", "--memory", "--progress", "--provenance", "--sbom", "--ssh"},
    "create": {"--pull", "--scale"},
    "exec": {"-e", "--env", "--index", "-u", "--user", "-w", "--workdir"},
    "kill": {"-s", "--signal"},
    "logs": {"--index", "-n", "--tail", "--since", "--until"},
    "pause": set(),
    "port": {"--index", "--protocol"},
    "pull": {"--policy"},
    "restart": {"-t", "--timeout"},
    "rm": set(),
    "run": {
        "--cap-add", "--cap-drop", "-e", "--env", "--env-from-file", "--entrypoint", "-l", "--label", "--name", "-p",
        "--publish", "--pull", "-u", "--user", "-v", "--volume", "-w", "--workdir",
    },
    "start": {"--wait-timeout"},
    "stop": {"-t", "--timeout"},
    "top": set(),
    "unpause": set(),
    "up": {
        "--attach", "--exit-code-from", "--no-attach", "--pull", "--scale", "-t", "--timeout", "--wait-timeout",
    },
}
DOCKER_COMMANDS = {
    "cp": set(),
    "exec": {"--detach-keys", "-e", "--env", "--env-file", "-u", "--user", "-w", "--workdir"},
    "inspect": {"-f", "--format", "--type"},
    "kill": {"-s", "--signal"},
    "logs": {"-n", "--tail", "--since", "--until"},
    "port": set(),
    "restart": {"-s", "--signal", "-t", "--time", "--timeout"},
    "rm": set(),
    "start": {"--checkpoint", "--checkpoint-dir", "--detach-keys"},
    "stats": {"--format"},
    "stop": {"-s", "--signal", "-t", "--time", "--timeout"},
    "top": set(),
    "wait": set(),
}
# After the one name these take stands a command, a port or the options of ps.
COMPOSE_TAKES_ONE = {"exec", "port", "run"}
DOCKER_TAKES_ONE = {"exec", "port", "top"}

# Words that may stand before a command on its line, beside the ones PREFIXES has.
SHELL_WORDS = {"!", "do", "else", "if", "then", "until", "while"}

STAND_IN = re.compile(
    r"[A-Z][A-Z0-9_-]*|(?:(?:your|my|the)[-_])?(?:container|service)(?:[-_]?(?:id|name))?", re.ASCII
)


def is_placeholder(name):
    return re.search(r"[<>${}]|\.\.\.|…", name) is not None or STAND_IN.fullmatch(name.strip("[]")) is not None


def first_argument(args, takes_value):
    """(options, where the first argument that is no option stands) of a command's words.
    An option is (its name, its value or None)."""
    options, at = [], 0
    while at < len(args) and args[at].startswith("-") and args[at] != "-":
        word, at = args[at], at + 1
        if word == "--":
            break
        name, equals, value = word.partition("=")
        if not word.startswith("--"):  # `-it`, `-uroot`, `-itu root`
            name = next((f"-{letter}" for letter in word[1:] if f"-{letter}" in takes_value), word)
            value = re.sub("^=", "", word[word.index(name[1]) + 1 :]) if name in takes_value else ""
            equals = value
        if equals:
            options.append((name, value))
        elif name in takes_value and at < len(args):
            options.append((name, args[at]))
            at += 1
        else:
            options.append((name, None))
    return options, at


def arguments(args, takes_value, only_first):
    """(options, arguments that are no option). Options stand between the arguments too,
    unless only the first argument is asked for: what follows it is another command's."""
    options, at = first_argument(args, takes_value)
    found = args[at : at + 1]
    while not only_first and at + 1 < len(args):
        args = args[at + 1 :]
        more, at = first_argument(args, takes_value)
        options += more
        found += args[at : at + 1]
    return options, found


# What opens a here-document. `<<<` does not.
HERE_DOCUMENT = re.compile(r"(?<!<)<<-?\s*(['\"]?)\w+\1")


class Judged(NamedTuple):
    line: int
    kind: str  # "service", "container" or "compose file"
    name: str
    wrong: str  # what is wrong with it; empty when nothing is


class DockerReader(Reader):
    """Collects the names in the docker commands of one page. Reader splits the page into
    commands, and ends the `cd` of a block or a subshell with it."""

    def __init__(self, page, tree, compose):
        super().__init__(page, tree)
        self.compose = compose
        self.commands = []  # the names judged in each command that has one
        self.containers = []  # (line, names) of each docker command: a later `docker run` may give the name
        self.given = set()

    def folders(self):
        """The folders a path is read from: that of the last `cd`, the page's, the root."""
        return ([] if self.entered is None else [self.entered]) + [self.home, ""]

    def resolve(self, written, among):
        """The first of the places `written` may stand for that the tree has."""
        path = relative_path(written)
        places = [] if path is None else [posixpath.normpath(posixpath.join(at, path)) for at in self.folders()]
        return next((place for place in places if place in among), None)

    def run(self, line, words, redirected, shell):
        while words and (words[0] in PREFIXES | SHELL_WORDS or re.match(r"-|\w+=", words[0])):
            words = words[1:]
        program, args = (words[0], words[1:]) if words else ("", [])
        if program in ("cd", "pushd"):
            self.entered = self.resolve(args[0], self.tree.folders) if args else None
        elif program == "docker-compose":
            self.run_compose(line, args)
        elif program == "docker":
            _, at = first_argument(args, DOCKER_OPTIONS)
            if args[at : at + 1] == ["compose"]:
                self.run_compose(line, args[at + 1 :])
            else:
                self.run_docker(line, args[at + 1 :] if args[at : at + 1] == ["container"] else args[at:])

    def run_compose(self, line, args):
        options, at = first_argument(args, COMPOSE_OPTIONS)
        written = [value for name, value in options if name in ("-f", "--file") and value]
        readable = [name for name in written if relative_path(name) is not None]
        files = {name: self.resolve(name, self.tree.files) for name in readable}
        judged = [
            Judged(line, "compose file", name, "" if place else "no such file is in the tree")
            for name, place in files.items()
        ]
        command = args[at] if at < len(args) else ""
        # What a file that cannot be read defines is not known, so no service is judged then.
        if command in COMPOSE_COMMANDS and len(readable) == len(written) and all(files.values()):
            _, names = arguments(args[at + 1 :], COMPOSE_COMMANDS[command], command in COMPOSE_TAKES_ONE)
            read = list(files.values()) or [self.default_file()]
            defined = {service for name in read if name for service in self.compose.services(name)}
            judged += [
                Judged(line, "service", name, "" if name in defined else f"no service of {' or '.join(map(str, read))}")
                for name in names if not is_placeholder(name) and not name.isdigit()
            ]
        if judged:
            self.commands.append(judged)

    def default_file(self):
        if self.entered is not None:
            return self.compose.default_from(self.entered)
        return self.compose.default_in(self.home) or self.compose.default_in("")

    def run_docker(self, line, args):
        command, args = (args[0], args[1:]) if args else ("", [])
        if command == "run":
            for word, following in zip(args, [*args[1:], ""]):
                if word == "--name" or word.startswith("--name="):
                    self.given.add(word.partition("=")[2] or following)
        if command not in DOCKER_COMMANDS:
            return
        options, names = arguments(args, DOCKER_COMMANDS[command], command in DOCKER_TAKES_ONE)
        if command == "cp":  # the side without a colon, or that starts as a path, is the host's
            names = [name.partition(":")[0] for name in names if ":" in name and not name.startswith((".", "/", "~"))]
        if command == "inspect":
            if dict(options).get("--type") not in (None, "container"):
                return
            names = [name for name in names if not re.search("[/:@]", name)]
        names = [name for name in names if not is_placeholder(name) and not name.isdigit()]
        if names:
            self.containers.append((line, names))

    def judge(self, markdown):
        """The names judged in each command of the page that has one."""
        self.read(HERE_DOCUMENT.sub("", markdown))  # the lines of a here-document are then lines like the others
        for line, names in self.containers:
            self.commands.append([
                Judged(line, "container", name, "" if name in self.given or self.compose.has_container(name)
                       else "no container_name of a compose file, and no `docker run --name` of the page")
                for name in names
            ])
        return self.commands


def findings(pages, tree, compose):
    """(number of commands judged, {(page, kind, name): where and what is wrong}) of {page: Markdown}."""
    count, found = 0, {}
    for page, markdown in pages.items():
        commands = DockerReader(page, tree, compose).judge(markdown)
        count += len(commands)
        for judged in (one for command in commands for one in command if one.wrong):
            found.setdefault((page, judged.kind, judged.name), []).append(
                f"{page}:{judged.line}: {judged.kind} {judged.name}: {judged.wrong}"
            )
    return count, {key: "\n".join(places) for key, places in found.items()}


def disagreements(found, listed):
    """(where each finding that is not listed stands, the entries that are no longer found)."""
    return [where for key, where in found.items() if key not in listed], [key for key in listed if key not in found]


# ---------------------------------------------------------------------------
# The tree


@pytest.fixture(scope="module")
def tree_compose():
    return ComposeFiles(repository(), lambda name: (REPO_ROOT / name).read_text(encoding="utf-8"))


def test_every_name_in_a_docker_command_is_defined_or_is_a_listed_gap(tree_compose):
    assert any(tree_compose.services(name) for name in tree_compose.files), "no compose file with services was found"
    pages = {page: (REPO_ROOT / page).read_text(encoding="utf-8") for page in markdown_files()}
    count, found = findings(pages, tree_compose.tree, tree_compose)
    print(f"{count} docker commands judged, {len(KNOWN_GAPS)} gaps listed")
    assert count, "no docker command was judged: the reading is broken, or no page shows one"
    unlisted, mended = disagreements(found, KNOWN_GAPS)
    assert not unlisted, "the Markdown's docker commands name what no compose file defines:\n" + "\n".join(unlisted)
    assert not mended, f"no longer found; remove from KNOWN_GAPS: {mended}"


def test_each_listed_gap_says_what_is_wrong_in_a_sentence():
    for (page, kind, name), wrong in KNOWN_GAPS.items():
        assert kind in ("service", "container", "compose file"), f"{page}: {name}: {kind}"
        assert wrong.strip().endswith("."), f"{page}: {name}: one sentence on what is wrong"


# ---------------------------------------------------------------------------
# The checker, on pages and compose files written here

PLANTED_FILES = {
    "docker-compose.yml": (
        "services:\n  api:\n    container_name: ${PREFIX:-demo}-api\n  db:\n    image: postgres\n"
        "volumes:\n  data:\n"
    ),
    "docker-compose.small.yml": "services:\n  web:\n    container_name: small-web\n",
    "ops/stack/compose.yml": "services:\n  otel-collector:\n    image: otel\n",
    "ops/stack/README.md": "",
    "ops/tools/run.sh": "",
    "guide/README.md": "",
}


def planted(markdown, page="guide/README.md", files=PLANTED_FILES):
    """(number of commands judged, [(kind, name) of each finding]) of a planted page."""
    tree = Tree(files)
    count, found = findings({page: markdown}, tree, ComposeFiles(tree, files.__getitem__))
    return count, [(kind, name) for _, kind, name in found]


def block(*lines):
    return "\n".join(["```bash", *lines, "```", ""])


def test_planted_wrong_names_are_reported_and_right_ones_are_not():
    markdown = block(
        "docker compose logs -f backend",
        "docker compose logs --tail 50 api",
        "docker compose exec -u postgres db psql -U admin app",
        "docker compose restart <service>",
        "docker logs demo-backend 2>&1 | grep migration",
        "docker exec -it demo-api ls web",
        "docker stop CONTAINER_ID",
    ) + "\nThen run `docker-compose up -d worker` and `docker restart $NAME`.\n"
    assert planted(markdown) == (
        6, [("service", "backend"), ("service", "worker"), ("container", "demo-backend")],
    )


def test_planted_finding_says_where_it_is_and_which_file_was_read():
    tree = Tree(PLANTED_FILES)
    compose = ComposeFiles(tree, PLANTED_FILES.__getitem__)
    page = block("docker compose up -d api", "docker compose stop web")
    _, found = findings({"guide/README.md": page}, tree, compose)
    assert found == {
        ("guide/README.md", "service", "web"):
            "guide/README.md:3: service web: no service of docker-compose.yml",
    }


@pytest.mark.parametrize("command", sorted(COMPOSE_COMMANDS))
def test_planted_wrong_service_is_reported_for_each_compose_command(command):
    assert planted(block(f"docker compose {command} gone")) == (1, [("service", "gone")])
    both = [] if command in COMPOSE_TAKES_ONE else [("service", "gone")]
    assert planted(block(f"docker compose {command} api gone")) == (1, both)


@pytest.mark.parametrize("command", sorted(DOCKER_COMMANDS))
def test_planted_wrong_container_is_reported_for_each_docker_command(command):
    path = ":/srv/a ./a" if command == "cp" else ""
    assert planted(block(f"docker {command} gone{path}")) == (1, [("container", "gone")])
    assert planted(block(f"docker container {command} gone{path}")) == (1, [("container", "gone")])
    assert planted(block(f"docker {command} demo-api{path}")) == (1, [])


@pytest.mark.parametrize("line", [
    "docker compose -p other --profile extra --env-file my.env logs api",
    "docker compose logs --tail=5 --since 1h api",
    "docker compose logs -n5 -f api db",
    "docker compose up -d --scale api=2 -t 5 api --build",
    "docker compose exec -T -e KEY=value --user root api sh -c 'docker logs gone'",
    "docker compose run --rm -p 8080:80 --name once api gone --flag",
    "docker compose kill -s SIGINT -- api",
    "docker compose port --protocol udp api 53",
    "sudo docker compose restart api  # not gone",
    "KEY=value docker compose restart api && echo done",
    "until docker compose exec db pg_isready; do sleep 1; done",
    "docker --context far logs -n 5 demo-api",
    "docker exec -itu root -w /app demo-api ls",
    "docker inspect -f '{{.State.Status}}' demo-api",
    "docker top demo-api aux",
    "docker cp ./local demo-api:/srv/local",
])
def test_planted_options_and_their_values_are_no_names(line):
    assert planted(block(line)) == (1, [])


@pytest.mark.parametrize("line", [
    "docker compose logs ${SERVICE}",
    "docker compose logs {service}",
    "docker compose logs SERVICE_NAME",
    "docker logs <container-name>",
    "docker logs container_id",
    "docker rm -f $(docker ps -aq)",
    "docker inspect ghcr.io/org/image:latest",
    "docker inspect --type volume data",
    "docker compose up -d",
    "docker stats --no-stream",
    "docker compose -f /opt/other.yml logs gone",
    "docker build -t gone .",
    "echo docker logs gone",
])
def test_planted_placeholders_and_other_things_are_not_judged(line):
    assert planted(block(line)) == (0, [])


def test_planted_command_reads_the_files_it_names():
    assert planted(block("docker compose -f docker-compose.small.yml logs web")) == (1, [])
    assert planted(block("docker compose -f docker-compose.small.yml logs api")) == (1, [("service", "api")])
    assert planted(block("docker compose -f docker-compose.yml --file=docker-compose.small.yml up api web")) == (1, [])
    assert planted(block("docker compose -f ../docker-compose.yml logs api")) == (1, [])
    assert planted(block("cd ops/stack", "docker compose -f compose.yml logs otel-collector")) == (1, [])


def test_planted_compose_file_that_does_not_exist_is_reported_alone():
    gone = [("compose file", "docker-compose.prod.yml")]
    assert planted(block("docker compose -f docker-compose.prod.yml logs gone")) == (1, gone)
    assert planted(block("docker compose -f docker-compose.prod.yml down")) == (1, gone)


def test_planted_command_without_a_file_reads_the_default_of_its_folder():
    logs = "docker compose logs otel-collector"
    wrong = (1, [("service", "otel-collector")])
    assert planted(block(logs)) == wrong  # the root's
    assert planted(block(logs), page="ops/stack/README.md") == (1, [])  # the one beside the page
    assert planted(block("cd ops/stack", logs)) == (1, [])
    assert planted(block("cd ops", "cd stack", logs)) == (1, [])
    assert planted(block("(cd ops/stack && docker compose stop)", logs)) == wrong  # the subshell's cd ended
    assert planted(block("cd ops/stack") + block(logs)) == wrong  # and so did the block's
    assert planted(block("cd ops/tools", "docker compose logs api")) == (1, [])  # from the folder above
    assert planted(block("git clone https://example.com/org/demo.git", "cd demo", "docker compose logs api")) == (1, [])


def test_planted_container_the_page_starts_itself_is_not_reported():
    run = block("docker run -d \\", "  --name test-db \\", "  postgres:16")
    assert planted(run + block("docker exec -i test-db psql < schema.sql")) == (1, [])
    assert planted(block("docker run --name=test-db postgres", "docker stop test-db other-db")) == (
        1, [("container", "other-db")],
    )


def test_planted_container_named_as_compose_does_is_judged_by_its_service():
    assert planted(block("docker logs my-project-db-1", "docker logs project_otel-collector_2")) == (2, [])
    assert planted(block("docker logs my-project-cache-1")) == (1, [("container", "my-project-cache-1")])
    assert planted(block("docker logs db-1")) == (1, [("container", "db-1")])  # no project


def test_planted_command_in_a_script_the_page_writes_is_judged():
    script = block("cat > backup.sh <<'EOF'", "docker exec gone pg_dump > \\", "  out.sql", "EOF", "docker stop away")
    assert planted(script) == (2, [("container", "gone"), ("container", "away")])


def test_planted_gap_list_is_held_both_ways():
    found = {("page.md", "service", "gone"): "page.md:1: service gone"}
    assert disagreements(found, {}) == (["page.md:1: service gone"], [])
    assert disagreements(found, dict.fromkeys(found, "Renamed.")) == ([], [])
    assert disagreements({}, dict.fromkeys(found, "Renamed.")) == ([], [("page.md", "service", "gone")])
