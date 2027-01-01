"""
A link in the SDK, backend and web app source that points at a file of this
repository names a file that exists.

An error message, a help text or a dashboard link can send a user to a page of
this repository on GitHub. When the file moves or goes, that link is a 404 and
nothing else in the source notices. These tests read every source file git
tracks under SOURCE_ROOTS and collect the links of these forms, comments
included:

    github.com/opena2a-org/agent-identity-management/blob/<ref>/<path>
    github.com/opena2a-org/agent-identity-management/tree/<ref>/<path>
    raw.githubusercontent.com/opena2a-org/agent-identity-management/<ref>/<path>

Where <ref> is main, master or HEAD, <path> has to be in the tree, and a
#fragment on a Markdown file has to be the anchor of one of its headings. A link
with another ref (a tag, a commit) and a link to anything else (issues, releases,
another repository or host, the top of the tree with no path) is counted, not
checked.

Not read: Markdown, tests and their data, lock files, dependency folders and
build output. scripts/lint-docs-repo-links.sh holds links to the wrong GitHub
account, and the SDK suites hold the links in Markdown.

KNOWN_GAPS lists the broken links that are still to be mended. Everything here
runs offline and reads only files in this repository.
"""

import html
import re
import subprocess
from pathlib import Path, PurePosixPath
from typing import NamedTuple, Optional
from urllib.parse import unquote

REPO_ROOT = Path(__file__).resolve().parents[3]

SOURCE_ROOTS = ("sdk/python", "sdk/typescript", "sdk/java", "apps/backend", "apps/web")

# (source file, URL as written there, one-line reason) for each broken link that is
# not mended yet. An entry whose link is mended or gone fails the test: remove it.
KNOWN_GAPS = []

SKIPPED_FOLDERS = {
    # dependencies
    "node_modules", ".venv", "venv", "vendor",
    # build output
    "build", "dist", "out", "target", "coverage", ".next", "__pycache__",
    # tests and their data
    "test", "tests", "__tests__", "testdata", "testutil", "fixtures",
}
TEST_FILE = re.compile(r"^test_.*\.py$|^conftest\.py$|_test\.(?:py|go)\b|\.(?:test|spec)\.[cm]?[jt]sx?$")
LOCK_FILE = re.compile(r"^(?:package-lock\.json|npm-shrinkwrap\.json|pnpm-lock\.yaml|go\.sum|.*\.lock)$")
MARKDOWN_SUFFIXES = {".md", ".mdx", ".markdown"}

REPOSITORY = "opena2a-org/agent-identity-management"
CHECKED_REFS = {"main", "master", "HEAD"}

# GitHub reads the owner and the repository in any letter case, and the path as written.
REPOSITORY_FILE = re.compile(
    rf"(?:https?://)?(?:(?:www\.)?github\.com/{REPOSITORY}/(?:blob|tree)|(?P<raw>raw\.githubusercontent\.com/{REPOSITORY}))"
    r"/(?:refs/heads/)?(?P<ref>[^/?#]+)/(?P<path>[^?#]+)(?:\?[^#]*)?(?:#(?P<fragment>.*))?",
    re.IGNORECASE,
)
# A link starts at its scheme. One to this repository's files also counts without a scheme.
LINK_START = re.compile(
    rf"https?://|(?<![\w.-])(?:(?:www\.)?github\.com/{REPOSITORY}/(?:blob|tree)/|raw\.githubusercontent\.com/{REPOSITORY}/)",
    re.IGNORECASE,
)
LINK_TEXT = re.compile(r"[^\s\"'`<>\\|]+")
CLOSING = {")": "(", "]": "[", "}": "{"}


class Link(NamedTuple):
    url: str
    path: Optional[str] = None      # None when the link is not one to check
    fragment: Optional[str] = None
    raw: bool = False


def _url_at(text, start):
    """The URL that starts at `start`, without the bracket or the punctuation that
    follows it in prose. A bracket the URL opens itself, as in `app/[id]`, stays."""
    url = LINK_TEXT.match(text, start).group(0)
    opened = []
    for index, char in enumerate(url):
        if char in CLOSING.values():
            opened.append(char)
        elif char in CLOSING:
            if not opened or opened.pop() != CLOSING[char]:
                url = url[:index]
                break
    return url.rstrip(".,;:!?*")


def links_in(text):
    """Every link in `text`, in order, each occurrence counted."""
    links, position = [], 0
    while True:
        start = LINK_START.search(text, position)
        if not start:
            return links
        url = _url_at(text, start.start())
        position = max(start.end(), start.start() + len(url))
        target = REPOSITORY_FILE.fullmatch(url)
        path = unquote(target["path"]).strip("/") if target else ""
        if path and target["ref"] in CHECKED_REFS:
            fragment = unquote(target["fragment"]) if target["fragment"] else None
            links.append(Link(url, path, fragment, target["raw"] is not None))
        else:
            links.append(Link(url))


def _rendered(heading):
    """The text GitHub shows for a heading: code as written, other markup dropped."""
    parts = re.split(r"(`+)(.+?)\1", heading)
    shown = []
    for index in range(0, len(parts), 3):
        prose = re.sub(r"!\[[^\]]*\]\([^)]*\)", "", parts[index])
        prose = re.sub(r"\[([^\]]*)\](?:\([^)]*\)|\[[^\]]*\])", r"\1", prose)
        prose = re.sub(r"</?[A-Za-z][^>]*>", "", prose)
        prose = re.sub(r"(?<!\w)(_{1,3})(\S(?:.*?\S)?)\1(?!\w)", r"\2", prose)
        shown.append(html.unescape(prose))
        shown.extend(parts[index + 2:index + 3])
    return "".join(shown)


def heading_anchors(markdown):
    """The anchors GitHub gives the headings of a Markdown text: lower case, punctuation
    dropped, spaces as hyphens, and -1, -2 after a repeat. A line in a fenced block or in
    an HTML comment is no heading."""
    headings, fence, paragraph = [], None, None
    without_comments = re.sub(r"^ {0,3}<!--.*?-->", "", markdown, flags=re.MULTILINE | re.DOTALL)
    for line in without_comments.splitlines():
        mark = re.match(r" {0,3}(`{3,}|~{3,})(.*)$", line)
        if fence:
            if mark and mark[1].startswith(fence) and not mark[2].strip():
                fence = None
            continue
        if mark:
            fence, paragraph = mark[1], None
            continue
        atx = re.match(r" {0,3}#{1,6}(?:[ \t]+(.*?))??(?:[ \t]+#+)?[ \t]*$", line)
        if atx:
            headings.append(atx[1] or "")
            paragraph = None
        elif paragraph and re.match(r" {0,3}(?:=+|-+)[ \t]*$", line):
            headings.append(paragraph)
            paragraph = None
        else:
            # A list item, a quote, a table row or indented code is not underlined as a heading.
            plain = line.strip() and not re.match(r" {4}|\t| {0,3}(?:[-*+>|]|\d+[.)])(?:\s|$)", line)
            paragraph = line.strip() if plain else None

    anchors, repeats = set(), {}
    for heading in headings:
        base = re.sub(r"[^\w\- ]", "", _rendered(heading).strip().lower()).replace(" ", "-")
        anchor = base
        while anchor in anchors:
            repeats[base] = repeats.get(base, 0) + 1
            anchor = f"{base}-{repeats[base]}"
        anchors.add(anchor)
    return anchors


def broken_reason(link, files, root):
    """Why a link to check does not resolve in the tree of `files` under `root`, or None.

    The names come from git and not from the disk, which on some systems finds a file
    under a name in another letter case, where GitHub does not. GitHub sends a blob link
    to a folder, and a tree link to a file, on to the right page; a raw link needs a file."""
    if link.path not in files:
        if link.raw or not any(name.startswith(link.path + "/") for name in files):
            return f"no {'file' if link.raw else 'file or folder'} {link.path}"
    elif link.fragment and PurePosixPath(link.path).suffix.lower() in MARKDOWN_SUFFIXES:
        if link.fragment not in heading_anchors((root / link.path).read_text(encoding="utf-8")):
            return f"no heading of {link.path} has the anchor #{link.fragment}"
    return None


def tracked_files():
    listed = subprocess.run(["git", "ls-files", "-z"], cwd=REPO_ROOT, capture_output=True, check=True)
    return {name for name in listed.stdout.decode("utf-8").split("\0") if name and (REPO_ROOT / name).is_file()}


def is_source(name):
    path = PurePosixPath(name)
    return (
        any(name.startswith(root + "/") for root in SOURCE_ROOTS)
        and path.suffix.lower() not in MARKDOWN_SUFFIXES
        and not SKIPPED_FOLDERS.intersection(path.parts[:-1])
        and not TEST_FILE.search(path.name)
        and not LOCK_FILE.match(path.name)
    )


def scan(names, files, root):
    """(broken, checked, unchecked): {(source file, URL): reason} and two counts of links."""
    broken, checked, unchecked = {}, 0, 0
    for name in sorted(names):
        try:
            text = (root / name).read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue  # an image or another binary file
        for link in links_in(text):
            if link.path is None:
                unchecked += 1
                continue
            checked += 1
            reason = broken_reason(link, files, root)
            if reason:
                broken[(name, link.url)] = reason
    return broken, checked, unchecked


def disagreements(broken, gaps):
    """What the broken links found and the listed gaps do not agree on, one line each."""
    listed = {(source, url) for source, url, _ in gaps}
    return [
        f"{source}: {url}: {reason}" for (source, url), reason in sorted(broken.items()) if (source, url) not in listed
    ] + [
        f"{source}: {url}: listed in KNOWN_GAPS and no longer broken there; remove the entry"
        for source, url in sorted(listed - broken.keys())
    ]


def test_every_source_link_into_this_repository_resolves_or_is_listed(capsys):
    files = tracked_files()
    sources = {name for name in files if is_source(name)}
    for root in SOURCE_ROOTS:
        assert any(name.startswith(root + "/") for name in sources), f"no source file was read under {root}"

    broken, checked, unchecked = scan(sources, files, REPO_ROOT)
    with capsys.disabled():  # the counts are shown when the test passes too
        print(
            f"\nsource links into this repository: {checked} checked, {len(broken)} broken; "
            f"{unchecked} other links left unchecked"
        )
    problems = disagreements(broken, KNOWN_GAPS)
    assert not problems, "source links into this repository:\n" + "\n".join(problems)


def test_each_known_gap_is_listed_once_with_a_one_line_reason():
    keys = [(source, url) for source, url, _ in KNOWN_GAPS]
    assert len(keys) == len(set(keys)), "KNOWN_GAPS lists a link twice"
    for source, url, reason in KNOWN_GAPS:
        assert reason.strip() and "\n" not in reason, f"{source}: {url}: give a one-line reason"


BLOB = f"https://github.com/{REPOSITORY}/blob"
TREE = f"https://github.com/{REPOSITORY}/tree"
RAW = f"https://raw.githubusercontent.com/{REPOSITORY}"


def test_collector_finds_a_link_that_resolves_and_one_that_does_not():
    text = f'# see {BLOB}/main/sdk/python/setup.py.\nraise Error("read {TREE}/main/sdk/no-such-folder")\n'
    files = tracked_files()
    found = {link.url: broken_reason(link, files, REPO_ROOT) for link in links_in(text)}
    assert found == {
        f"{BLOB}/main/sdk/python/setup.py": None,
        f"{TREE}/main/sdk/no-such-folder": "no file or folder sdk/no-such-folder",
    }


def test_collector_reads_each_form_and_ends_the_link_where_it_ends():
    for written, path, fragment in [
        (f'"{BLOB}/master/a/b.go"', "a/b.go", None),
        (f"<{TREE}/HEAD/a/>", "a", None),
        (f"{RAW}/main/a.sh\\nbash a.sh", "a.sh", None),
        (f"{RAW}/refs/heads/main/a.sh", "a.sh", None),
        (f"[guide]({BLOB}/main/a.md#set-up), then", "a.md", "set-up"),
        (f"{{@link {BLOB}/main/a.md?plain=1}}", "a.md", None),
        (f"{BLOB}/main/app/(auth)/[id]/page.tsx", "app/(auth)/[id]/page.tsx", None),
        (f"{BLOB}/main/a%20b.md", "a b.md", None),
        (f"{BLOB}/main/a.md".replace("https://", ""), "a.md", None),
        (f"{BLOB}/main/a.md".replace("opena2a-org", "OpenA2A-org"), "a.md", None),
    ]:
        assert [(link.path, link.fragment) for link in links_in(written)] == [(path, fragment)], written


def test_collector_counts_every_other_link_as_unchecked():
    others = [
        f"{BLOB}/v1.2.3/gone.md",
        f"{RAW}/0123456789abcdef0123456789abcdef01234567/gone.md",
        f"{TREE}/main",
        f"https://github.com/{REPOSITORY}/issues/355",
        f"https://github.com/{REPOSITORY}/releases",
        "https://github.com/opena2a-org/another-repository/blob/main/gone.md",
        "https://example.com/blob/main/gone.md",
    ]
    assert links_in("\n".join(others)) == [Link(url) for url in others]


def test_scan_of_a_planted_tree_names_each_broken_link(tmp_path):
    planted = {
        "guide.md": "# Guide\n\n## Set up\n",
        "docs/page.txt": "text\n",
        "source.py": "\n".join([
            f"{BLOB}/main/guide.md#set-up",
            f"{BLOB}/main/guide.md#gone",
            f"{BLOB}/main/Guide.md",
            f"{TREE}/main/docs",
            f"{TREE}/main/doc",
            f"{RAW}/main/docs",
            f"{RAW}/v1/gone",
        ]),
    }
    for name, text in planted.items():
        (tmp_path / name).parent.mkdir(exist_ok=True)
        (tmp_path / name).write_text(text, encoding="utf-8")

    broken, checked, unchecked = scan(["source.py"], set(planted), tmp_path)
    assert broken == {
        ("source.py", f"{BLOB}/main/guide.md#gone"): "no heading of guide.md has the anchor #gone",
        ("source.py", f"{BLOB}/main/Guide.md"): "no file or folder Guide.md",
        ("source.py", f"{TREE}/main/doc"): "no file or folder doc",
        ("source.py", f"{RAW}/main/docs"): "no file docs",
    }
    assert (checked, unchecked) == (6, 1)


def test_an_unlisted_broken_link_and_a_mended_gap_both_fail():
    broken = {("a.py", "url-1"): "no file x", ("b.py", "url-2"): "no file y"}
    listed = [("a.py", "url-1", "moved"), ("b.py", "url-2", "deleted")]
    assert disagreements(broken, listed) == []
    assert disagreements(broken, listed[:1]) == ["b.py: url-2: no file y"]
    assert disagreements({}, listed[:1]) == [
        "a.py: url-1: listed in KNOWN_GAPS and no longer broken there; remove the entry"
    ]


def test_heading_anchors_follow_the_rule_github_uses():
    markdown = "\n".join([
        "# What's new in 1.2?",
        "## Set up",
        "## Set up ##",
        "### The `aim_sdk` & [client](https://example.com/x) _now_",
        "Underlined title",
        "================",
        "- item",
        "---",
        "```bash",
        "# not a heading",
        "```",
        "<!--",
        "# not one either",
        "-->",
        "#no-space",
    ])
    assert heading_anchors(markdown) == {
        "whats-new-in-12", "set-up", "set-up-1", "the-aim_sdk--client-now", "underlined-title",
    }


def test_sources_leave_out_markdown_tests_lock_files_dependencies_and_build_output():
    kept = ["sdk/python/aim_sdk/client.py", "apps/web/lib/sdk-tabs.ts", "sdk/java/pom.xml", "apps/backend/go.mod"]
    left_out = [
        "README.md", "scripts/quickstart.sh", "sdk/python/README.md", "sdk/python/tests/conftest.py",
        "sdk/python/test_sdk_comprehensive.py", "sdk/java/src/test/java/A.java", "apps/backend/cmd/a_test.go",
        "apps/web/routing.test.ts", "apps/web/package-lock.json", "apps/backend/go.sum",
        "apps/web/node_modules/a/index.js", "apps/backend/vendor/a.go", "sdk/typescript/dist/index.js",
    ]
    assert [name for name in kept + left_out if is_source(name)] == kept
