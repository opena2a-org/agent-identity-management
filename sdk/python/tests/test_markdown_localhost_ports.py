"""
Every localhost port the Markdown names is one the compose files publish, or is listed here.

A reader copies addresses such as `http://localhost:8080` from the pages. A port that
nothing serves fails them at that step. This file reads the addresses and holds their
ports to the host ports of docker-compose.yml and docker-compose.quickstart.yml.

Read: README.md and the Markdown under docs, examples, infrastructure, sdk, apps and
tests, changelogs too, in prose and in code alike. An address is localhost, 127.0.0.1 or
0.0.0.0 with a port in digits, or with a default as in `${AIM_BACKEND_PORT:-8080}`. An
address whose port is only a name (`$AIM_BACKEND_PORT`, `<port>`) is not judged.

A port that is not published has to be on one of two lists, by port and file pattern:
- NOT_OF_THE_STACK: the port is right, and something else serves it;
- GAPS: the page gets the port wrong.
An entry that matches nothing fails, so an entry goes when its page is mended. An entry
of NOT_OF_THE_STACK also fails once the stack publishes its port.

What is compared is the port alone. A page that gives a published port to another server
passes, so such a page is found by reading; the ones known are in GAPS too.

Held elsewhere too, in part: docs-compose-names.test.ts, outer-markdown-compose.test.ts,
docs-root-tests-apps-compose-names.test.ts and docs-localhost-ports-published.test.ts in
sdk/typescript/tests/ judge the ports of some of these pages, each with its own list.
"""

import re
from fnmatch import fnmatchcase
from pathlib import PurePosixPath
from typing import NamedTuple

import pytest
import yaml  # installed with `responses`, one of setup.py's dev packages

from .test_examples_readme_paths import REPO_ROOT, repository
from .test_markdown_compose_service_names import with_defaults

COMPOSE_FILES = ("docker-compose.yml", "docker-compose.quickstart.yml")
FOLDERS = {"docs", "examples", "infrastructure", "sdk", "apps", "tests"}
# Git ignores these, so they are left out even where one is not ignored.
SKIPPED = {"node_modules", ".venv", "venv", "site-packages", ".next", "dist", "build", "target", "vendor"}

# (port, file pattern, or None for every file) -> what serves the port. `*` in a pattern
# matches `/` too.
NOT_OF_THE_STACK = {
    (9, "sdk/*/CHANGELOG.md"): "An address nothing answers at, in the record of a refused connection.",
    (3001, "apps/backend/deployments/otel-demo/README.md"): "Grafana of the otel-demo stack, by its own compose file.",
    (3001, "apps/backend/docs/OBSERVABILITY.md"): "Grafana of the otel-demo stack, by its own compose file.",
    (3001, "docs/DEPLOYMENT.md"): "The dashboard of the second stack the page starts with AIM_FRONTEND_PORT=3001.",
    (3001, "docs/integrations/mcp.md"): "An example MCP server of the reader's own.",
    (3001, "docs/sdk/java.md"): "An example MCP server of the reader's own.",
    (3001, "sdk/python/docs/MCP_INTEGRATION.md"): "An example MCP server of the reader's own.",
    (3737, "docs/testing/release-smoke.md"): "The dashboard build the same command starts with PORT=3737.",
    (4317, "apps/backend/deployments/otel-demo/README.md"): "The collector of the otel-demo stack.",
    (4317, "apps/backend/docs/OBSERVABILITY.md"): "The backend's default collector endpoint.",
    (4317, "docs/DEPLOYMENT.md"): "The backend's default collector endpoint; the operator runs the collector.",
    (5151, "examples/mcp-server-demo/README.md"): "The MCP server the page starts, mcp-server.py.",
    (8000, "docs/guides/A2A.md"): "An example MCP server of the reader's own.",
    (8081, "docs/DEPLOYMENT.md"): "The API of the second stack the page starts with AIM_BACKEND_PORT=8081.",
    (9464, "docs/DEPLOYMENT.md"): "The default of METRICS_LISTEN_ADDR, the backend's metrics listener.",
    (9464, "docs/guides/INSTALLATION.md"): "The metrics listener of a backend run on the host; the page says so.",
    (9464, "docs/releases/platform-v2.0.0.md"): "The default of METRICS_LISTEN_ADDR, the backend's metrics listener.",
    (11434, "sdk/typescript/README.md"): "The default address of Ollama, which the reader runs.",
    (18080, "sdk/python/CHANGELOG.md"): "A self-hosted API on another port than 8080, which the entry is about.",
    (18471, "sdk/java/CHANGELOG.md"): "An address nothing answers at, in the record of a failed test.",
    (47200, "docs/server-features.md"): "The default of FGA_DAEMON_URL; the page says no compose file starts it.",
    (59321, "sdk/typescript/CHANGELOG.md"): "An address nothing answers at, in the record of a refused connection.",
}

# The same key -> what is wrong with the port.
GAPS = {
    (3000, "sdk/java/README.md"): "An example MCP server is given 3000, the stack's dashboard port.",
    (3000, "sdk/python/docs/MCP_INTEGRATION.md"): "Example MCP servers are given 3000, the stack's dashboard port.",
    (5432, "docs/examples/database-agent.md"): "The page starts its own database on 5432, the stack's PostgreSQL port.",
    (9000, "docs/guides/A2A.md"): "An example MCP server is given 9000, the stack's MinIO port.",
}


# ---------------------------------------------------------------------------
# The ports the compose files publish


def host_ports(mapping):
    """The host ports of one entry of `ports:`, short or long: none when it leaves the
    host port to Docker."""
    if isinstance(mapping, dict):
        written = with_defaults(mapping.get("published", ""))
    else:  # [[IP:]HOST:]CONTAINER[/PROTOCOL]
        host, _, _ = with_defaults(mapping).rpartition(":")
        written = host.rpartition(":")[2]
    if not written:
        return set()
    ports = re.fullmatch(r"(\d+)(?:-(\d+))?", written)
    if ports is None:
        raise ValueError(f"no host port can be read from {mapping!r}")
    return set(range(int(ports[1]), int(ports[2] or ports[1]) + 1))


def published_ports(compose):
    """{service: its host ports} of the text of a compose file."""
    # BaseLoader leaves each value the text it is: YAML may read 22:22 as a number.
    services = yaml.load(compose, Loader=yaml.BaseLoader)["services"]
    return {
        name: {port for mapping in settings.get("ports", []) for port in host_ports(mapping)}
        for name, settings in services.items()
    }


# ---------------------------------------------------------------------------
# The addresses the pages name

# Not the end of a longer name or number, as in `my-localhost` and `10.127.0.0.1`.
ADDRESS = re.compile(r"(?<![\w-])(?<!\w\.)(?:localhost|127\.0\.0\.1|0\.0\.0\.0):(\d{1,5})(?!\d)", re.IGNORECASE)


class Address(NamedTuple):
    page: str
    line: int
    port: int


def is_read(name):
    path = PurePosixPath(name)
    return name == "README.md" or (
        path.suffix.lower() in (".md", ".markdown", ".mdx")
        and path.parts[0] in FOLDERS
        and not SKIPPED.intersection(path.parts)
    )


def addresses(page, markdown):
    """Each address with a port, in prose and in code."""
    return [
        Address(page, number, int(found[1]))
        for number, line in enumerate(markdown.split("\n"), 1)
        for found in ADDRESS.finditer(with_defaults(line))
    ]


def judge(named, published, not_of_the_stack, gaps):
    """(the addresses whose port is neither published nor listed, the entries that match nothing)."""
    unlisted, used = [], set()
    for address in named:
        is_published = address.port in published
        listed = [
            (port, pattern)
            for port, pattern in (gaps if is_published else [*not_of_the_stack, *gaps])
            if port == address.port and (pattern is None or fnmatchcase(address.page, pattern))
        ]
        used.update(listed)
        if not is_published and not listed:
            unlisted.append(address)
    return unlisted, [entry for entry in [*not_of_the_stack, *gaps] if entry not in used]


# ---------------------------------------------------------------------------
# The tree


def test_every_localhost_port_in_the_markdown_is_published_or_listed():
    services = {name: published_ports((REPO_ROOT / name).read_text(encoding="utf-8")) for name in COMPOSE_FILES}
    for name, ports in services.items():
        assert any(ports.values()), f"no published port was read from {name}"
    published = {port for ports in services.values() for of_service in ports.values() for port in of_service}

    pages = sorted(name for name in repository().files if is_read(name))
    named = [one for page in pages for one in addresses(page, (REPO_ROOT / page).read_text(encoding="utf-8"))]
    assert any(one.page == "README.md" for one in named), "no address was read from README.md"

    unlisted, stale = judge(named, published, NOT_OF_THE_STACK, GAPS)
    assert not unlisted, (
        "the Markdown names localhost ports that no compose file publishes:\n"
        + "\n".join(f"{one.page}:{one.line}: port {one.port}" for one in unlisted)
        + "\npublished:\n"
        + "\n".join(
            f"{name}: {service}: {', '.join(map(str, sorted(of_service)))}"
            for name, ports in services.items() for service, of_service in ports.items() if of_service
        )
    )
    assert not stale, f"these entries match nothing any more; remove them from the lists: {stale}"


def test_each_entry_is_on_one_list_and_has_a_reason_of_one_line():
    assert not set(NOT_OF_THE_STACK) & set(GAPS)
    for entry, reason in [*NOT_OF_THE_STACK.items(), *GAPS.items()]:
        assert re.fullmatch(r"\S.*\.", reason), f"{entry}: one line, a sentence"


# ---------------------------------------------------------------------------
# The reading, on compose files and pages written here


@pytest.mark.parametrize("mapping, ports", [
    ("8080:80", {8080}),
    ("8080:80/udp", {8080}),
    ("127.0.0.1:8080:80", {8080}),
    ("[::1]:8080:80", {8080}),
    ("${API_PORT:-8080}:80", {8080}),
    ("${API_PORT-8080}:80", {8080}),
    ("127.0.0.1:${API_PORT:-8080}:80", {8080}),
    ("${BIND:-127.0.0.1}:${API_PORT:-${PORT:-8080}}:80", {8080}),
    ("8080-8082:80-82", {8080, 8081, 8082}),
    ("80", set()),
    ("127.0.0.1::80", set()),
    ({"target": "80", "published": "8080", "host_ip": "127.0.0.1"}, {8080}),
    ({"target": "80", "published": "${API_PORT:-8080}"}, {8080}),
    ({"target": "80"}, set()),
])
def test_planted_mapping_gives_its_host_ports(mapping, ports):
    assert host_ports(mapping) == ports


@pytest.mark.parametrize("mapping", ["${API_PORT}:80", "${API_PORT:?set it}:80", {"published": "$API_PORT"}])
def test_planted_host_port_without_a_default_is_an_error(mapping):
    with pytest.raises(ValueError, match="no host port"):
        host_ports(mapping)


def test_planted_compose_file_is_read_by_service():
    compose = """
services:
  api:
    ports:
      - "127.0.0.1:${API_PORT:-8080}:80"
      - 22:22
  web:
    ports:
      - target: 3000
        published: 3003
  worker:
    image: worker
"""
    assert published_ports(compose) == {"api": {8080, 22}, "web": {3003}, "worker": set()}


def test_planted_addresses_are_read_in_prose_and_in_a_code_fence():
    markdown = """\
Open [localhost:3000](http://localhost:3000/login), or `127.0.0.1:3001`.

```bash
curl http://localhost:8080/health
redis-cli -u redis://LOCALHOST:6379
docker run -p 0.0.0.0:9000:80 web
curl http://localhost:${API_PORT:-8081}/health
```
"""
    assert [(one.line, one.port) for one in addresses("page.md", markdown)] == [
        (1, 3000), (1, 3000), (1, 3001), (4, 8080), (5, 6379), (6, 9000), (7, 8081),
    ]


@pytest.mark.parametrize("text", [
    "http://localhost/health",
    "http://localhost:$API_PORT and http://localhost:<port>",
    "http://my-localhost:81, http://api.localhost:81 and http://10.127.0.0.1:81",
    "http://example.com:81",
    "localhost:123456",
])
def test_planted_text_without_a_localhost_port_gives_nothing(text):
    assert addresses("page.md", text) == []


def test_planted_pages_are_chosen_by_folder():
    names = [
        "README.md", "docs/a.md", "sdk/python/CHANGELOG.md", "apps/web/b.mdx",
        "CHANGELOG.md", "scripts/c.md", "docs/a.txt",
        "sdk/typescript/node_modules/d/README.md", "sdk/python/.venv/e.md",
    ]
    assert [name for name in names if is_read(name)] == names[:4]


def test_planted_port_fails_unless_it_is_published_or_listed():
    named = [Address("docs/a.md", 1, 8080), Address("docs/a.md", 2, 7777), Address("sdk/b.md", 3, 7777)]
    assert judge(named, {8080}, {}, {}) == (named[1:], [])
    assert judge(named, {8080}, {(7777, None): "Any."}, {}) == ([], [])
    assert judge(named, {8080}, {}, {(7777, None): "Any."}) == ([], [])
    assert judge(named, {8080}, {(7777, "docs/*"): "One."}, {}) == (named[2:], [])


def test_planted_entry_that_matches_nothing_is_reported():
    named = [Address("docs/a.md", 1, 8080)]
    assert judge(named, {8080}, {(7777, None): "Gone."}, {(8080, "sdk/*"): "Gone."}) == (
        [], [(7777, None), (8080, "sdk/*")],
    )
    # A published port can be wrong for its page, but it is of the stack.
    assert judge(named, {8080}, {}, {(8080, "docs/a.md"): "Wrong."}) == ([], [])
    assert judge(named, {8080}, {(8080, "docs/a.md"): "Of the stack."}, {}) == ([], [(8080, "docs/a.md")])
