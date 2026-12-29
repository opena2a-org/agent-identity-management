"""
The root README's Quick start and docs/quick-start.md install the SDK from PyPI
for AIM Cloud. aim-sdk 2.0.3 and earlier has no device sign-in: its
`aim-sdk login --url http://localhost:8080` prints an
`http://localhost:8080/auth/login?response_type=code&...` address and waits,
and the API registers no `/auth/login` route. So both pages send a self-hosted
user to the SDK download in the dashboard as the install, and neither puts the
release on PyPI in one fence with the self-hosted sign-in. The README sentence
that says `aim-sdk login` prints a code you approve on the dashboard's
`/device` page says that releases before this sign-in do not, and links the notes
in docs/quick-start.md that name the versions, 3.0.0 that does and 2.0.3 that does
not. It names no version itself, and never "the PyPI release", which is 2.0.3 one
day and 3.0.0 the next. It links the
issue that records the publish and the self-hosted sign-in in docs/quick-start.md: the
archive the dashboard's SDK & docs page downloads, its sign-in copied to the
first file the SDK reads one from, and its SDK installed from the unzipped folder.

The steps there are held to what the server and the dashboard send: the page
and its button, the archive's file name, its top folder and the path of the
sign-in inside it, each read from the source that produces it, and to the
file the SDK reads its sign-in from. What the release on PyPI then sends the
server is sent by cmd/server's readme_quick_start_pypi_release_integration_test.go.

Everything here runs offline and reads only files in this repository.
"""

import json
import re
from pathlib import Path

import pytest

from aim_sdk import credentials

# The autouse isolated_home fixture replaces this function for every test; the
# test of the lookup itself keeps the one the module defines.
FIND_PACKAGE_CREDENTIALS = credentials._find_sdk_package_credentials

SDK_DIR = Path(__file__).resolve().parent.parent          # .../sdk/python
REPO_ROOT = SDK_DIR.parent.parent                         # repo root
ROOT_README = REPO_ROOT / "README.md"
QUICK_START_DOC = REPO_ROOT / "docs" / "quick-start.md"
WEB_APP = REPO_ROOT / "apps" / "web" / "app"
SDK_PAGE = WEB_APP / "dashboard" / "sdk" / "page.tsx"
SDK_HANDLER = REPO_ROOT / "apps" / "backend" / "internal" / "interfaces" / "http" / "handlers" / "sdk_handler.go"
SERVER_DIR = REPO_ROOT / "apps" / "backend" / "cmd" / "server"
BACKEND_DOCKERFILE = REPO_ROOT / "infrastructure" / "docker" / "Dockerfile.backend"

CREDENTIALS_MODULE = SDK_DIR / "aim_sdk" / "credentials.py"

TRACKING_ISSUE = "https://github.com/opena2a-org/agent-identity-management/issues/789"
SELF_HOSTED_HEADING = "Sign in from your dashboard"

# The file the SDK reads its sign-in from before any other. The release on PyPI,
# aim-sdk 2.0.3, defines it in aim_sdk/credentials.py with the same two lines as
# this repository's SDK, and its load_sdk_credentials reads it first as well.
SIGN_IN_FILE = "~/.aim/sdk_credentials.json"


def github_anchor(heading):
    """The fragment GitHub gives a markdown heading."""
    return re.sub(r"[^\w\- ]", "", heading.strip().lower()).replace(" ", "-")


def without_fences(text):
    return re.sub(r"^```\w*\n.*?^```\s*$", "", text, flags=re.MULTILINE | re.DOTALL)


def device_sentence():
    """The one sentence of the root README's Quick start prose that names `/device`."""
    lines = ROOT_README.read_text(encoding="utf-8").split("\n")
    start = lines.index("## Quick start")
    end = next(i for i, line in enumerate(lines) if i > start and line.startswith("## "))
    paragraphs = re.split(r"\n\s*\n", without_fences("\n".join(lines[start:end])))
    found = [s for p in paragraphs for s in re.split(r"(?<=[.!?])\s+", p.strip()) if "`/device`" in s]
    assert len(found) == 1, f"the Quick start must name `/device` in one sentence: {found}"
    return found[0]


def doc_section(path, heading):
    """The lines under a markdown heading, up to the next heading of the same or a higher
    level; lines inside fenced code are never headings."""
    lines = path.read_text(encoding="utf-8").split("\n")
    in_fence, start, level = False, None, None
    for number, line in enumerate(lines):
        if re.match(r"^\s*```", line):
            in_fence = not in_fence
            continue
        m = None if in_fence else re.match(r"^(#{1,6})\s+(.*\S)\s*$", line)
        if not m:
            continue
        if start is None:
            if m.group(2) == heading:
                start, level = number, len(m.group(1))
        elif len(m.group(1)) <= level:
            return lines[start + 1:number]
    assert start is not None, f"{path.name} has no heading {heading!r}"
    return lines[start + 1:]


def sprintf_format(source, variable):
    """The format string of `variable := fmt.Sprintf("...", ...)` in Go source."""
    m = re.search(rf'\b{variable} := fmt\.Sprintf\("([^"]+)"', source)
    assert m, f"{SDK_HANDLER.name} no longer builds {variable} with fmt.Sprintf"
    return m.group(1)


VERSIONS_HEADING = "Notes on the root README's Quick start"


def test_the_device_sign_in_sentence_says_releases_before_it_do_not_and_links_their_versions_and_the_install():
    sentence = device_sentence()
    versions = f"](docs/quick-start.md#{github_anchor(VERSIONS_HEADING)})"
    assert re.search(r"\[releases before this sign-in\]\(docs/quick-start\.md#[\w-]+\) do not\b", sentence), (
        "the sentence that says `aim-sdk login` prints a code must say that releases before this "
        f"sign-in do not: {sentence!r}"
    )
    assert f"[releases before this sign-in{versions}" in sentence, (
        f"the sentence must link the notes that name those releases' versions, {versions!r}: {sentence!r}"
    )
    assert not re.search(r"\bPyPI\b|\bnot yet\b|\d+\.\d+\.\d+", sentence), (
        "the sentence must tell the releases apart by the sign-in, with no version number; what PyPI "
        f"serves changes the day 3.0.0 is published: {sentence!r}"
    )
    notes = "\n".join(doc_section(QUICK_START_DOC, VERSIONS_HEADING))
    assert re.search(
        r"device sign-in[^\n]*aim-sdk 3\.0\.0 is the first release with it, and aim-sdk 2\.0\.3 is the last release before it\.",
        notes,
    ), "the notes the sentence links must name the first release with the device sign-in and the last before it"
    assert "With 2.0.3, `aim-sdk login` prints no code" in notes
    version = tuple(int(part) for part in (SDK_DIR / "VERSION").read_text(encoding="utf-8").strip().split("."))
    assert version >= (3, 0, 0), "the sentence gives the device sign-in to 3.0.0; this tree builds an earlier version"
    from aim_sdk import cli as cli_module
    assert callable(cli_module.request_device_code) and callable(cli_module.poll_device_token)
    link = f"](docs/quick-start.md#{github_anchor(SELF_HOSTED_HEADING)})"
    assert link in sentence, f"the sentence must link the self-hosted sign-in, {link!r}: {sentence!r}"
    assert f"]({TRACKING_ISSUE})" in sentence, f"the sentence must link {TRACKING_ISSUE}: {sentence!r}"


# `pip install aim-sdk`, quoted or with extras: the published package, by name.
PUBLISHED_INSTALL = re.compile(r"""pip install\s+["']?aim-sdk(?![\w-])""")
SELF_HOSTED_LOGIN = "aim-sdk login --url"


def bash_fences(text):
    return re.findall(r"^```bash\n(.*?)^```\s*$", text, re.MULTILINE | re.DOTALL)


@pytest.mark.parametrize("page, heading, link", [
    pytest.param(ROOT_README, "Quick start", f"](docs/quick-start.md#{github_anchor(SELF_HOSTED_HEADING)})",
                 id="root-README"),
    pytest.param(QUICK_START_DOC, "Step 3: Install the AIM SDK (15 seconds)",
                 f"](#{github_anchor(SELF_HOSTED_HEADING)})", id="docs-quick-start"),
])
def test_the_self_hosted_path_installs_the_dashboard_download_not_the_published_package(page, heading, link):
    """The release on PyPI cannot complete `aim-sdk login --url`; the SDK in the dashboard's
    download can. The paragraph that opens the self-hosted path names that download as the
    install and links its steps, and no fence installs the release and then signs in with it."""
    section = "\n".join(doc_section(page, heading))
    mixed = [f for f in bash_fences(section) if PUBLISHED_INSTALL.search(f) and SELF_HOSTED_LOGIN in f]
    assert not mixed, f"{page.name} installs the published package for a self-hosted sign-in: {mixed}"

    paragraphs = re.split(r"\n\s*\n", re.sub(r"^```\w*\n.*?^```\s*$", "\n\n", section, flags=re.M | re.S))
    path = [p.strip() for p in paragraphs if p.strip().lower().startswith("self-hosted")]
    assert len(path) == 1, f"{page.name} must open the self-hosted path in one paragraph under {heading!r}: {path}"
    assert re.search(r"\binstall the SDK download in your dashboard\b", path[0]) and link in path[0], (
        f"the self-hosted path must install the SDK download in the dashboard and link {link!r}: {path[0]!r}"
    )
    assert not PUBLISHED_INSTALL.search(path[0]), f"the self-hosted path names the published package: {path[0]!r}"


def test_the_self_hosted_steps_install_the_archives_sdk_after_its_sign_in():
    """The steps both pages link end with the archive's own SDK installed, from the folder the
    first fence unzips, and never install the published package."""
    section = "\n".join(doc_section(QUICK_START_DOC, SELF_HOSTED_HEADING))
    assert not PUBLISHED_INSTALL.search(section), (
        f"the steps under {SELF_HOSTED_HEADING!r} name the published package as an install"
    )
    assert "in place of the release on PyPI" not in section, "the archive's SDK is the install, not an alternative"
    fenced = bash_fences(section)
    installs = [i for i, body in enumerate(fenced) if re.search(r"^pip install -e ", body, re.MULTILINE)]
    assert installs == [1], f"the fence after the one that unzips must install the archive's SDK: {fenced}"


def test_the_quick_start_doc_names_the_issue_that_tracks_the_publish():
    assert f"]({TRACKING_ISSUE})" in QUICK_START_DOC.read_text(encoding="utf-8"), (
        f"docs/quick-start.md must link {TRACKING_ISSUE}, the issue that tracks the publish"
    )


def test_the_self_hosted_install_names_the_page_button_archive_folder_and_sign_in_the_server_sends():
    section = doc_section(QUICK_START_DOC, SELF_HOSTED_HEADING)
    prose = without_fences("\n".join(section))
    commands = [
        line.strip()
        for block in re.findall(r"^```bash\n(.*?)^```\s*$", "\n".join(section), re.MULTILINE | re.DOTALL)
        for line in block.split("\n")
    ]

    page = "/" + SDK_PAGE.parent.relative_to(WEB_APP).as_posix()
    assert SDK_PAGE.is_file() and f"`{page}`" in prose, f"the install must name the dashboard page {page}"
    button = re.search(
        r"selectedSDK === 'python' \? 'Downloading\.\.\.' : '([^']+)'", SDK_PAGE.read_text(encoding="utf-8")
    )
    assert button, f"{SDK_PAGE.name} no longer labels its Python download button this way"
    assert f'"{button.group(1)}"' in prose, f"the install must name the button {button.group(1)!r}"

    handler = SDK_HANDLER.read_text(encoding="utf-8")
    archive = sprintf_format(handler, "filename").replace("%s", "python", 1).replace("%s", "*", 1)
    folder = sprintf_format(handler, "zipPrefix").replace("%s", "python")
    sign_in = re.search(r'credPath := filepath\.Join\(zipPrefix, "([^"]+)", "([^"]+)"\)', handler)
    assert sign_in, f"{SDK_HANDLER.name} no longer places the sign-in this way"
    # A browser saves a second download of the archive as "<name> (1).zip", and given two
    # archives unzip extracts nothing, so the install unzips the newest one.
    newest = f'unzip "$(ls -t ~/Downloads/{archive} | head -n 1)"'
    assert newest in commands, f"the install must unzip the newest {archive}: {commands}"
    assert f"unzip ~/Downloads/{archive}" not in commands, f"the install must not unzip every {archive}: {commands}"
    assert f"cd {folder}" in commands, f"the install must enter the archive's folder, {folder}: {commands}"
    assert any(re.fullmatch(r'pip install -e "?\.(\[[a-z,]+\])?"?', c) for c in commands), (
        f"the install must be editable, so the SDK reads the archive's sign-in from any directory: {commands}"
    )
    assert f"`{folder}/{sign_in.group(1)}/{sign_in.group(2)}`" in prose, "the install must name where the sign-in is"


def test_the_self_hosted_sign_in_copies_the_archives_sign_in_to_the_file_the_pypi_release_reads():
    """The first fence of the self-hosted sign-in unzips the archive, copies its sign-in to the
    file the SDK reads first, and restricts it. The release on PyPI reads the same file first,
    so a reader who already has it is signed in by this fence alone. The archive's SDK is
    installed in the fence after it."""
    section = doc_section(QUICK_START_DOC, SELF_HOSTED_HEADING)
    fenced = re.findall(r"^```bash\n(.*?)^```\s*$", "\n".join(section), re.MULTILINE | re.DOTALL)
    assert fenced, f"docs/quick-start.md has no bash fence under {SELF_HOSTED_HEADING!r}"
    first = [line.strip() for line in fenced[0].split("\n") if line.strip()]

    handler = SDK_HANDLER.read_text(encoding="utf-8")
    archive = sprintf_format(handler, "filename").replace("%s", "python", 1).replace("%s", "*", 1)
    folder = sprintf_format(handler, "zipPrefix").replace("%s", "python")
    sign_in = re.search(r'credPath := filepath\.Join\(zipPrefix, "([^"]+)", "([^"]+)"\)', handler)
    assert sign_in, f"{SDK_HANDLER.name} no longer places the sign-in this way"

    unzip = f'unzip "$(ls -t ~/Downloads/{archive} | head -n 1)"'
    copy = f"mkdir -p ~/.aim && cp {folder}/{sign_in.group(1)}/{sign_in.group(2)} {SIGN_IN_FILE}"
    restrict = f"chmod 600 {SIGN_IN_FILE}"
    for command in (unzip, copy, restrict):
        assert command in first, f"the first fence under {SELF_HOSTED_HEADING!r} must run {command!r}: {first}"
    assert first.index(unzip) < first.index(copy) < first.index(restrict), (
        f"the first fence must unzip the archive, then copy its sign-in, then restrict the copy: {first}"
    )
    assert not [c for c in first if c.startswith("pip install")], (
        f"the copy alone signs in; the first fence installs nothing: {first}"
    )


def test_the_sdk_reads_the_copied_sign_in_before_the_archives(monkeypatch, tmp_path):
    """The copy's destination is ~/.aim/sdk_credentials.json, and load_sdk_credentials reads
    it before the sign-in in the folder that holds the package."""
    source = CREDENTIALS_MODULE.read_text(encoding="utf-8")
    assert 'AIM_DIR = Path.home() / ".aim"' in source
    assert 'SDK_CREDENTIALS_FILE = AIM_DIR / "sdk_credentials.json"' in source
    assert credentials.SDK_CREDENTIALS_FILE.relative_to(credentials.AIM_DIR.parent).as_posix() == SIGN_IN_FILE[2:]

    copied = {"schemaVersion": "1.0", "type": "sdk_oauth", "aimUrl": "http://localhost:8080",
              "refreshToken": "copied-not-a-real-token", "sdkTokenId": "not-a-real-token-id"}
    credentials.SDK_CREDENTIALS_FILE.parent.mkdir(parents=True, exist_ok=True)
    credentials.SDK_CREDENTIALS_FILE.write_text(json.dumps(copied), encoding="utf-8")
    credentials.SDK_CREDENTIALS_FILE.chmod(0o600)
    in_archive = dict(copied, refreshToken="archive-not-a-real-token")
    monkeypatch.setattr(credentials, "_find_sdk_package_credentials",
                        lambda: (in_archive, tmp_path / "aim-sdk-python" / ".aim" / "sdk_credentials.json"))

    loaded = credentials.load_sdk_credentials()
    assert loaded is not None and loaded["refreshToken"] == "copied-not-a-real-token", (
        f"the SDK does not read {SIGN_IN_FILE} first"
    )


def test_the_archive_is_the_sdk_tree_the_server_image_copies():
    assert re.search(r"^COPY sdk \./sdk$", BACKEND_DOCKERFILE.read_text(encoding="utf-8"), re.MULTILINE), (
        "the server image no longer copies the sdk/ tree the download is built from"
    )
    handler = SDK_HANDLER.read_text(encoding="utf-8")
    assert 'sdkBaseDir = filepath.Join(".", "sdk")' in handler
    assert "return filepath.Join(sdkBaseDir, sdkType)" in handler
    assert "sdkRoot := sdkDir(sdkType)" in handler


def test_the_api_registers_no_auth_login_route_at_its_root():
    """The page the release on PyPI opens is <url>/auth/login; the API's sign-in routes
    are under /api/v1."""
    sources = [p for p in sorted(SERVER_DIR.glob("*.go")) if not p.name.endswith("_test.go")]
    assert sources
    root_auth = re.compile(r'\bapp\.(Get|Post|Put|Patch|Delete|All|Group|Use)\("/auth\b')
    found = [
        f"{p.name}: {line.strip()}"
        for p in sources
        for line in p.read_text(encoding="utf-8").split("\n")
        if root_auth.search(line) or '"/auth/login"' in line
    ]
    assert not found, f"the API registers an /auth route at its root: {found}"


def test_the_sdk_reads_the_archives_sign_in_from_the_folder_that_holds_the_package(tmp_path, monkeypatch):
    """After `pip install -e` from the unzipped archive the package is that folder's aim_sdk,
    so the lookup finds the folder's sign-in from any working directory."""
    archive = tmp_path / "aim-sdk-python"
    (archive / "aim_sdk").mkdir(parents=True)
    (archive / ".aim").mkdir()
    sign_in = archive / ".aim" / "sdk_credentials.json"
    sign_in.write_text(json.dumps({"type": "sdk_oauth", "refreshToken": "not-a-real-token"}), encoding="utf-8")
    elsewhere = tmp_path / "elsewhere"
    elsewhere.mkdir()
    monkeypatch.chdir(elsewhere)

    import aim_sdk

    monkeypatch.setattr(aim_sdk, "__file__", str(archive / "aim_sdk" / "__init__.py"))
    found = FIND_PACKAGE_CREDENTIALS()
    assert found is not None, "the SDK does not read the sign-in in the folder that holds its package"
    data, path = found
    assert path == sign_in
    assert data["refreshToken"] == "not-a-real-token"
