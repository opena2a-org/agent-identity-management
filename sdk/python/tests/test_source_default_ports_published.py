"""
Every localhost port named in the SDKs, the examples and the root env samples is one a
compose file publishes, or is listed here.

The address a program dials when nothing is configured is a default in its source or in an
env sample file. A default port that nothing serves fails a new user at their first call.
test_markdown_localhost_ports.py holds the addresses in the Markdown; this file holds the
ones in source, comments and messages included, and reads the compose files as that one does.

Read: sdk/python/aim_sdk, sdk/typescript/src, sdk/java/src/main, the programs and env
samples under examples/, and the root .env.example and .env.quickstart. Not read: tests,
Markdown, lock files, installed packages, build output, and the data files of an example.

An address is localhost, 127.0.0.1 or 0.0.0.0 with a port in digits, written in one of the
ways of test_planted_address_gives_its_port. That includes a port which is the default of a
variable, as in `localhost:${AIM_BACKEND_PORT:-8080}`. A port worked out in any other way
(`{aim_frontend_port()}`) is not judged, and neither is port 0, which is any free port.

The port has to be a host port of docker-compose.yml or docker-compose.quickstart.yml or,
for a file in an example's folder, of that example's own compose file. Any other is listed
in KNOWN_GAPS, which is held both ways: an entry goes when its address is gone or its port
is published. What is compared is the port alone, so an address that gives a published port
to another server passes: the SDKs' docstrings do that with an MCP server on 3000.
"""

import re
from pathlib import PurePosixPath
from typing import NamedTuple

import pytest

from .test_examples_readme_paths import REPO_ROOT, repository
from .test_markdown_compose_service_names import COMPOSE_FILE
from .test_markdown_localhost_ports import COMPOSE_FILES, SKIPPED, published_ports

SDK_FOLDERS = ("sdk/python/aim_sdk/", "sdk/typescript/src/", "sdk/java/src/main/")
ENV_SAMPLES = (".env.example", ".env.quickstart")

# (file, port) -> why no compose file publishes the port. For a wrong default, the sentence
# says so and names the right port.
KNOWN_GAPS = {
    ("examples/mcp-server-demo/mcp-server.py", 5151):
        "The port of the MCP server this example itself starts.",
    ("sdk/java/src/main/java/org/opena2a/aim/demo/DemoAgent.java", 3001):
        "The demo's placeholder for the URL of an MCP server of the user's own, which the stack does not run.",
    ("sdk/python/aim_sdk/demo.py", 3001):
        "The demo's placeholder for the URL of an MCP server of the user's own, which the stack does not run.",
    ("sdk/typescript/src/arp/intelligence/adapters.ts", 11434):
        "The default port of Ollama, which the user runs and the Ollama adapter calls.",
}


# ---------------------------------------------------------------------------
# The files

PROGRAM = re.compile(r".+\.(?:py|sh|bash|js|mjs|cjs|jsx|ts|mts|cts|tsx|java|kt|go|rb|rs|cs|php|ipynb)")
ENV_SAMPLE = re.compile(r"(?:.*\.)?env(?:\..+)?")
TEST_FILE = re.compile(r"test_.+\.py|.+_test\.(?:py|go)|conftest\.py|.+\.(?:test|spec)\.\w+|.+Tests?\.java")
TEST_FOLDERS = {"test", "tests", "__tests__"}
LOCK_FILE = re.compile(r".+\.lock|.+-lock\.(?:json|yaml)")


def is_read(name):
    path = PurePosixPath(name)
    if name in ENV_SAMPLES:
        return True
    if (SKIPPED | TEST_FOLDERS).intersection(path.parts[:-1]) or TEST_FILE.fullmatch(path.name):
        return False
    if name.startswith(SDK_FOLDERS):
        return path.suffix.lower() not in (".md", ".mdx", ".markdown") and not LOCK_FILE.fullmatch(path.name)
    return path.parts[0] == "examples" and bool(PROGRAM.fullmatch(path.name) or ENV_SAMPLE.fullmatch(path.name))


def example_of(name):
    """The folder of the example a file is in, or None."""
    parts = PurePosixPath(name).parts
    return "/".join(parts[:2]) if parts[0] == "examples" and len(parts) > 2 else None


# ---------------------------------------------------------------------------
# The addresses

HOST = r"(?:localhost|127\.0\.0\.1|0\.0\.0\.0)"
# The name before it ends there: `my-localhost` and `10.127.0.0.1` are other hosts.
ADDRESS = re.compile(
    rf"""(?<![\w-])(?<!\w\.){HOST}(?:
        :(?P<digits>\d{{1,5}})(?!\d)                                   # localhost:8080
      | :(?:\$\{{\w+:?-)+(?P<fallback>\d{{1,5}})\}}                    # localhost:${{PORT:-8080}}
      | :\$\{{?(?P<variable>\w+)                                       # localhost:$PORT, given its default elsewhere
      | :(?:\{{|["']\s*\+\s*)[\w.]+\([^()]*["'](?P<call>\d{{1,5}})["']\s*\)  # f"localhost:{{value('PORT', '8080')}}"
      | ["']\s*,\s*(?:port\s*[=:]\s*)?(?P<argument>\d{{1,5}})(?!\d)    # host="localhost", port=8080
    )""",
    re.IGNORECASE | re.VERBOSE,
)
SHELL_DEFAULT = re.compile(r"\$\{(\w+):?-(\d{1,5})\}")


class Address(NamedTuple):
    file: str
    line: int
    port: int


def addresses(file, text):
    """Each address with a port in the text of a file."""
    defaults = {}
    for variable, port in SHELL_DEFAULT.findall(text):
        defaults.setdefault(variable, set()).add(int(port))
    found = []
    for match in ADDRESS.finditer(text):
        if match["variable"]:
            ports = sorted(defaults.get(match["variable"], ()))
        else:
            ports = [int(match["digits"] or match["fallback"] or match["call"] or match["argument"])]
        line = text.count("\n", 0, match.start()) + 1
        found += [Address(file, line, port) for port in ports if port]
    return found


def judge(sources, compose_files, gaps):
    """(the addresses whose port is neither published nor listed, the gaps that are none any more).

    `sources` and `compose_files` are {path from the repository's root: text}.
    """
    published = {
        name: {port for ports in published_ports(text).values() for port in ports}
        for name, text in compose_files.items()
    }
    unpublished = [
        address
        for file, text in sources.items()
        for address in addresses(file, text)
        if not any(
            address.port in ports
            for name, ports in published.items()
            if example_of(name) in (None, example_of(file))
        )
    ]
    unlisted = [address for address in unpublished if (address.file, address.port) not in gaps]
    return unlisted, sorted(set(gaps) - {(address.file, address.port) for address in unpublished})


# ---------------------------------------------------------------------------
# The tree


def test_every_localhost_port_in_source_is_published_or_listed():
    def read(names):
        return {name: (REPO_ROOT / name).read_text(encoding="utf-8") for name in sorted(names)}

    files = repository().files
    compose_files = read(
        {*COMPOSE_FILES} | {name for name in files if example_of(name) and COMPOSE_FILE.fullmatch(name)}
    )
    for name in COMPOSE_FILES:
        assert any(published_ports(compose_files[name]).values()), f"no published port was read from {name}"

    sources = read({*ENV_SAMPLES} | {name for name in files if is_read(name)})
    for folder in (*SDK_FOLDERS, "examples/"):
        assert any(addresses(name, text) for name, text in sources.items() if name.startswith(folder)), (
            f"no address was read from {folder}"
        )

    unlisted, stale = judge(sources, compose_files, KNOWN_GAPS)
    assert not unlisted, (
        "these localhost ports are published by no compose file; mend the address, or list it in KNOWN_GAPS:\n"
        + "\n".join(f"{one.file}:{one.line}: port {one.port}" for one in unlisted)
    )
    assert not stale, f"no unpublished address matches these entries any more; remove them from KNOWN_GAPS: {stale}"


def test_each_known_gap_has_a_reason_of_one_sentence():
    for entry, reason in KNOWN_GAPS.items():
        assert re.fullmatch(r"\S.*\.", reason), f"{entry}: one line, a sentence"


# ---------------------------------------------------------------------------
# The reading, on sources and compose files written here

COMPOSE = """
services:
  api:
    ports:
      - "127.0.0.1:${API_PORT:-8080}:80"
"""
ROOT = {"docker-compose.yml": COMPOSE}


def test_planted_unpublished_port_is_reported():
    source = 'API = "http://localhost:8080"\nWEB = "http://localhost:7777"\n'
    file = "sdk/python/aim_sdk/planted.py"
    assert judge({file: source}, ROOT, {}) == ([Address(file, 2, 7777)], [])
    assert judge({file: source}, ROOT, {(file, 7777): "Any."}) == ([], [])
    # An entry is for one file and one port.
    other = ("sdk/python/aim_sdk/other.py", 7777)
    assert judge({file: source}, ROOT, {other: "Any."}) == ([Address(file, 2, 7777)], [other])


def test_planted_container_port_is_not_a_published_one():
    assert judge({"examples/a/run.py": "localhost:80"}, ROOT, {})[0] == [Address("examples/a/run.py", 1, 80)]


@pytest.mark.parametrize("source", ["", "http://localhost:8080"])
def test_planted_gap_that_is_none_any_more_is_reported(source):
    gone = ("examples/a/run.py", 8080)
    assert judge({"examples/a/run.py": source}, ROOT, {gone: "Gone."}) == ([], [gone])


def test_planted_compose_file_of_an_example_serves_that_example_alone():
    compose_files = {**ROOT, "examples/a/docker-compose.yml": COMPOSE.replace("8080", "7777")}
    sources = {name: "localhost:7777 localhost:8080" for name in ("examples/a/x/run.py", "examples/b/run.py")}
    assert judge(sources, compose_files, {}) == ([Address("examples/b/run.py", 1, 7777)], [])


@pytest.mark.parametrize("text", [
    "http://localhost:7777/health",
    "redis://LOCALHOST:7777",
    "listen: 127.0.0.1:7777",
    "AIM_URL=http://0.0.0.0:7777",
    "http://localhost:${API_PORT:-7777}/health",
    "http://localhost:${API_PORT:-${PORT:-7777}}",
    'PORT="${PORT:-7777}"\nURL="http://localhost:$PORT/health"',
    'PORT="${PORT:-7777}"\nURL="http://localhost:${PORT}"',
    "f\"http://localhost:{stack_value('API_PORT', '7777')}\"",
    "f\"http://localhost:{os.getenv('API_PORT', '7777')}\"",
    '"http://localhost:" + stackValue("API_PORT", "7777")',
    "app.run(host='0.0.0.0', port=7777)",
    "app.run(\n    host='0.0.0.0',\n    port=7777,\n)",
    "connect({ host: '127.0.0.1', port: 7777 })",
    'new InetSocketAddress("localhost", 7777)',
])
def test_planted_address_gives_its_port(text):
    assert [one.port for one in addresses("a.py", text)] == [7777]


@pytest.mark.parametrize("text", [
    "http://localhost/health",
    "http://localhost:$PORT, http://localhost:${PORT}, http://localhost:{port} and http://localhost:<port>",
    "http://my-localhost:81, http://api.localhost:81 and http://10.127.0.0.1:81",
    "http://example.com:81",
    "localhost:123456",
    'HTTPServer(("127.0.0.1", 0), Handler)',
])
def test_planted_text_without_a_port_to_judge_gives_nothing(text):
    assert addresses("a.py", text) == []


def test_planted_files_are_chosen_by_folder_and_kind():
    read = [
        ".env.example", ".env.quickstart", "sdk/python/aim_sdk/a.py", "sdk/typescript/src/a/b.ts",
        "sdk/java/src/main/java/A.java", "examples/a/run.py", "examples/a/stack-env.sh",
        "examples/a/.env.example", "examples/a/env.sample",
    ]
    not_read = [
        "README.md", "scripts/a.py", "sdk/python/tests/a.py", "sdk/python/aim_sdk/a.md",
        "sdk/typescript/src/a.test.ts", "sdk/typescript/src/package-lock.json", "sdk/java/src/test/java/A.java",
        "examples/a/test_run.py", "examples/a/tests/helper.py", "examples/a/README.md", "examples/a/data.json",
        "examples/a/requirements.txt", "examples/a/node_modules/b/index.js", "examples/a/dist/run.js",
    ]
    assert [name for name in read + not_read if is_read(name)] == read
