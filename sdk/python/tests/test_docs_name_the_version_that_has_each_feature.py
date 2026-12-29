"""
The root README.md, docs/quick-start.md and llm-instructions.md tell a developer
how the SDK they installed differs from the one in this repository: the sign-in,
where the sign-in and the keys are kept, the commands, and the mark the
registration prints. They said it of "the release on PyPI", which was true while 2.0.3 was
the newest release and stops being true the day this tree is published.

Each of those sentences in docs/quick-start.md and llm-instructions.md now names
the version: 2.0.3 and earlier lacks the thing, 3.0.0 and later has it. That is
true before the release and after it.

The root README is the short form and carries no version and no date. It tells
an older release from a newer one by what the release has, "the last release
before the device sign-in", and each sentence that does so links the notes in
docs/quick-start.md, which name the versions.

Held here:
- no sentence of the root README speaks of a release without a link to those
  notes, and the notes give each thing the README tells releases apart by, with
  its version;
- no page says of the release on PyPI, or of the published version, what
  is true of 2.0.3 only;
- no sentence of a page says what "the PyPI release" or "the release on PyPI"
  does, did or lacks: it names the version;
- each thing the pages say 3.0.0 has is in this tree, read from the code that
  does it, and the version this tree builds is 3.0.0 or later.

Everything here runs offline and reads only files in this repository.
"""

import re
import sys
from pathlib import Path

import pytest

SDK_DIR = Path(__file__).resolve().parent.parent          # .../sdk/python
REPO_ROOT = SDK_DIR.parent.parent                         # repo root
ROOT_README = REPO_ROOT / "README.md"
QUICK_START_DOC = REPO_ROOT / "docs" / "quick-start.md"
LLM_INSTRUCTIONS = REPO_ROOT / "llm-instructions.md"
TRACKING_ISSUE = "https://github.com/opena2a-org/agent-identity-management/issues/789"
PAGES = [
    pytest.param(ROOT_README, id="root-readme"),
    pytest.param(QUICK_START_DOC, id="docs-quick-start"),
    pytest.param(LLM_INSTRUCTIONS, id="llm-instructions"),
]

# What 2.0.3 lacks or does differently, as the pages word it.
ONLY_TRUE_OF_2_0_3 = re.compile(
    r"no device sign-in|no system key store|always uses the files|saves its credentials in files"
    r"|does not yet|always stores credentials at"
    r"|keeps both in files|prints `✓`|also prints `✓|run only from a source build"
    r"|has `login` \(with `--url` and `--force`\)"
)
# A name for whatever PyPI serves on the day the page is read.
NEWEST_RELEASE = re.compile(
    r"\b(?:the )?release on PyPI\b|\bPyPI release\b|\bpublished (?:version|2\.0\.3)\b"
    r"|\buntil this repository's SDK is on PyPI\b|\bbetween PyPI and this repository\b",
    re.IGNORECASE,
)
# The newest release named as the one that does, did or lacks something. Which release
# that is changes the day a version is published, so a page names the version.
RELEASE_ON_PYPI = re.compile(r"\b(?:PyPI release|release on PyPI)\b", re.IGNORECASE)
SENTENCE_END = re.compile(r"(?<=[.;])\s+(?=[A-Za-z`\[*])")


def sentences(page):
    """Each sentence of the page's prose, with its line number; fenced blocks left out.
    The page is a file, or the text of one."""
    found, in_fence = [], False
    for number, line in enumerate((page if isinstance(page, str) else page.read_text(encoding="utf-8")).split("\n"), 1):
        if line.lstrip().startswith("```"):
            in_fence = not in_fence
            continue
        if not in_fence:
            found.extend((number, s) for s in SENTENCE_END.split(line) if s.strip())
    return found


def build_version():
    return tuple(int(part) for part in (SDK_DIR / "VERSION").read_text(encoding="utf-8").strip().split("."))


@pytest.mark.parametrize("page", PAGES)
def test_no_sentence_says_of_the_newest_release_what_is_true_of_2_0_3_only(page):
    wrong = [
        f"{page.name}:{number}: {sentence}"
        for number, sentence in sentences(page)
        if ONLY_TRUE_OF_2_0_3.search(sentence) and NEWEST_RELEASE.search(sentence)
    ]
    assert not wrong, (
        "these sentences say of the release on PyPI what is true of 2.0.3 and earlier only; "
        "name the version:\n" + "\n".join(wrong)
    )


@pytest.mark.parametrize("page", PAGES)
def test_no_sentence_says_what_the_release_on_pypi_does_did_or_lacks(page):
    wrong = [f"{page.name}:{number}: {s}" for number, s in sentences(page) if RELEASE_ON_PYPI.search(s)]
    assert not wrong, (
        "these sentences say it of the release on PyPI, which is 2.0.3 one day and 3.0.0 the next; "
        "name the version:\n" + "\n".join(wrong)
    )


@pytest.mark.parametrize("sentence", [
    "the release on PyPI prints `✓` where it prints `[OK]`:",
    "`aim-sdk login` prints a code you approve on your dashboard's `/device` page; the PyPI release does not yet.",
    "the PyPI release always stores credentials at `~/.aim/`.",
    "What the PyPI release printed, trimmed ([full output](docs/captures/quick-start.txt)):",
])
def test_the_guard_catches_each_sentence_of_the_root_readme_as_it_stood(sentence):
    assert RELEASE_ON_PYPI.search(sentence), f"the guard misses {sentence!r}"
    assert "printed" in sentence or (ONLY_TRUE_OF_2_0_3.search(sentence) and NEWEST_RELEASE.search(sentence)), (
        f"the guard for what is true of 2.0.3 only misses {sentence!r}"
    )


# The notes in docs/quick-start.md that name the versions, as the root README links them.
VERSIONS_HEADING = "Notes on the root README's Quick start"
VERSIONS_LINK = "](docs/quick-start.md#notes-on-the-root-readmes-quick-start)"
# A sentence of the root README that speaks of a release, or of the package PyPI serves.
SPEAKS_OF_A_RELEASE = re.compile(r"\breleases?\b|\bPyPI\b", re.IGNORECASE)
# The three places the root README tells an older release from a newer one: the mark the
# registration prints, the device sign-in, where credentials are kept, and whose output
# the second capture shows. The sign-in and the credentials share a line.
README_TELLS_RELEASES_APART = [
    "prints `✓` where it",
    "`aim-sdk login` prints a code you approve",
    "always stores credentials at `~/.aim/`",
    "printed, trimmed",
]
# The root README as main had it, and as this change first left it with the versions named.
README_AS_IT_STOOD = [
    "What the SDK built from this repository prints, trimmed ([full output](docs/captures/quick-start.txt)); "
    "the release on PyPI prints `✓` where it prints `[OK]`:",
    "`aim-sdk login` prints a code you approve on your dashboard's `/device` page; the PyPI release does not yet "
    "([self-hosted sign-in](docs/quick-start.md#sign-in-from-your-dashboard), [#789](https://example.invalid/789)). "
    "`secure()` generates an Ed25519 keypair and keeps it and your sign-in in the system key store, or in `~/.aim/` "
    "files where none works, and [prints which](sdk/python/README.md#credential-storage) in a `Key store:` line; "
    "the PyPI release always stores credentials at `~/.aim/`.",
    "AIM refuses it before the function body runs. What the PyPI release printed, trimmed "
    "([full output](docs/captures/quick-start.txt)):",
]
README_WITH_THE_VERSIONS_NAMED = [
    "What the SDK built from this repository prints, trimmed ([full output](docs/captures/quick-start.txt)); "
    "aim-sdk 2.0.3 prints `✓` where it and aim-sdk 3.0.0 on print `[OK]`:",
    "`aim-sdk login` prints a code you approve on your dashboard's `/device` page from aim-sdk 3.0.0; 2.0.3 does not "
    "([self-hosted sign-in](docs/quick-start.md#sign-in-from-your-dashboard), [#789](https://example.invalid/789)). "
    "`secure()` generates an Ed25519 keypair and keeps it and your sign-in in the system key store, or in `~/.aim/` "
    "files where none works, and [prints which](sdk/python/README.md#credential-storage) in a `Key store:` line; "
    "2.0.3 always stores credentials at `~/.aim/`.",
    "AIM refuses it before the function body runs. What aim-sdk 2.0.3 printed, trimmed "
    "([full output](docs/captures/quick-start.txt)):",
]
README_AS_IT_IS_WORDED = [
    "What the SDK built from this repository prints, trimmed ([full output](docs/captures/quick-start.txt)); "
    "[the last release before the device sign-in](docs/quick-start.md#notes-on-the-root-readmes-quick-start) "
    "prints `✓` where it prints `[OK]`:",
    "`aim-sdk login` prints a code you approve on your dashboard's `/device` page; "
    "[releases before this sign-in](docs/quick-start.md#notes-on-the-root-readmes-quick-start) do not "
    "([self-hosted sign-in](docs/quick-start.md#sign-in-from-your-dashboard), [#789](https://example.invalid/789)). "
    "`secure()` generates an Ed25519 keypair and keeps it and your sign-in in the system key store, or in `~/.aim/` "
    "files where none works, and [prints which](sdk/python/README.md#credential-storage) in a `Key store:` line; "
    "[such a release](docs/quick-start.md#notes-on-the-root-readmes-quick-start) always stores "
    "credentials at `~/.aim/`.",
    "AIM refuses it before the function body runs. What "
    "[the last release before the device sign-in](docs/quick-start.md#notes-on-the-root-readmes-quick-start) "
    "printed, trimmed ([full output](docs/captures/quick-start.txt)):",
]


def readme_faults(readme):
    """What is wrong with how the root README, given as text, tells releases apart."""
    said = sentences(readme)
    lines = readme.split("\n")
    faults = [
        f"line {number} says it of the release on PyPI, which is one version one day and another the next: {s}"
        for number, s in said if RELEASE_ON_PYPI.search(s)
    ]
    faults += [
        f"line {number} speaks of a release and does not link the notes that name the versions: {s}"
        for number, s in said if SPEAKS_OF_A_RELEASE.search(s) and VERSIONS_LINK not in s
    ]
    for marker in README_TELLS_RELEASES_APART:
        found = [(number, line) for number, line in enumerate(lines, 1) if marker in line]
        if len(found) != 1:
            faults.append(f"the README must say {marker!r} on one line: {[number for number, _ in found]}")
        elif VERSIONS_LINK not in found[0][1]:
            faults.append(f"line {found[0][0]} says {marker!r} and does not link the notes that name the versions")
        elif not any(marker in s and (VERSIONS_LINK in s or not SPEAKS_OF_A_RELEASE.search(s))
                     for number, s in said if number == found[0][0]):
            faults.append(f"line {found[0][0]} says {marker!r} in a sentence that speaks of a release without the link")
    return faults


def test_the_root_readme_tells_releases_apart_by_a_link_to_the_notes_that_name_the_versions():
    """The README names no version, so each of its sentences that tells an older release
    from a newer one links the notes that do, and none says it of the release on PyPI."""
    faults = readme_faults(ROOT_README.read_text(encoding="utf-8"))
    assert not faults, "README.md:\n" + "\n".join(faults)
    released = [s for _, s in sentences(ROOT_README) if SPEAKS_OF_A_RELEASE.search(s)]
    assert len(released) == 4, f"the README tells releases apart in four sentences on three lines: {released}"


def test_the_readme_guard_fails_the_wording_main_had():
    faults = readme_faults("\n\n".join(README_AS_IT_STOOD))
    assert len([f for f in faults if "says it of the release on PyPI" in f]) == 4, faults
    assert len([f for f in faults if "speaks of a release and does not link" in f]) == 4, faults
    for marker in README_TELLS_RELEASES_APART:
        assert any(repr(marker) in f and "does not link" in f for f in faults), f"no fault for {marker!r}: {faults}"


def test_the_readme_guard_fails_a_sentence_with_no_link_whatever_it_calls_the_release():
    """The link is what tells a reader which versions are meant: a version number in its
    place fails too, here and in the test that keeps versions out of the README."""
    faults = readme_faults("\n\n".join(README_WITH_THE_VERSIONS_NAMED))
    for marker in README_TELLS_RELEASES_APART:
        assert any(repr(marker) in f and "does not link" in f for f in faults), f"no fault for {marker!r}: {faults}"
    for at in range(len(README_AS_IT_IS_WORDED)):
        one_unlinked = [README_AS_IT_STOOD[n] if n == at else line for n, line in enumerate(README_AS_IT_IS_WORDED)]
        assert readme_faults("\n\n".join(one_unlinked)), f"the guard passes {README_AS_IT_STOOD[at]!r}"
    elsewhere = README_AS_IT_IS_WORDED + ["A release from before the key store keeps them in files."]
    assert any("speaks of a release" in f for f in readme_faults("\n\n".join(elsewhere)))


def test_the_readme_guard_passes_the_wording_the_readme_has():
    assert readme_faults("\n\n".join(README_AS_IT_IS_WORDED)) == []
    readme = ROOT_README.read_text(encoding="utf-8")
    for line in README_AS_IT_IS_WORDED:
        for sentence in SENTENCE_END.split(line.replace("https://example.invalid/789", TRACKING_ISSUE)):
            assert sentence in readme, f"the README no longer says, as this test quotes it: {sentence!r}"


def versions_notes():
    """The notes the root README links, as their paragraphs."""
    page = QUICK_START_DOC.read_text(encoding="utf-8")
    heading = f"### {VERSIONS_HEADING}\n"
    assert page.count(heading) == 1, f"docs/quick-start.md must hold {heading.strip()!r} once"
    anchor = re.sub(r"[^\w\- ]", "", VERSIONS_HEADING.lower()).replace(" ", "-")
    assert VERSIONS_LINK == f"](docs/quick-start.md#{anchor})", "the link the README carries must land on that heading"
    rest = page.split(heading)[1]
    return [p for p in re.split(r"\n\s*\n", re.split(r"^#{1,3} ", rest, flags=re.MULTILINE)[0]) if p.strip()]


def note(marker):
    found = [p for p in versions_notes() if marker in p]
    assert len(found) == 1, f"the notes in docs/quick-start.md must say {marker!r} in one paragraph: {found}"
    return found[0]


def test_the_notes_the_root_readme_links_name_the_version_for_each_thing_it_tells_releases_apart_by():
    """The README says "the last release before the device sign-in" and "releases before
    this sign-in". The notes say which versions those are, and give the key store, the
    mark and the second capture by version, so the README needs no number."""
    import json

    sign_in = note("is the first release with it")
    assert "device sign-in" in sign_in and re.search(
        r"aim-sdk 3\.0\.0 is the first release with it, and aim-sdk 2\.0\.3 is the last release before it\.", sign_in
    ), sign_in
    assert "With 2.0.3, `aim-sdk login` prints no code" in sign_in and "`aim-sdk --version`" in sign_in, sign_in
    kept = note("in the operating system's key store")
    assert kept.startswith("aim-sdk 3.0.0 and later") and "aim-sdk 2.0.3 and earlier has no system key store" in kept
    assert "as aim-sdk 3.0.0 does, where aim-sdk 2.0.3 prints `✓`" in note("printed `[OK]` above")
    assert "The refusal the root README shows is the one aim-sdk 2.0.3 printed." in note("files a capability request")
    captures = json.loads((REPO_ROOT / "docs" / "captures" / "quick-start.json").read_text(encoding="utf-8"))["captures"]
    refusal = [c for c in captures if "delete_customer" in c["command"]]
    assert len(refusal) == 1 and refusal[0]["sdk"]["version"] == "2.0.3", (
        "the notes say aim-sdk 2.0.3 printed the refusal; the capture's record names another version"
    )


def test_what_the_root_readme_says_of_the_sdk_in_this_repository_is_in_this_tree():
    """The README describes the SDK in this repository: the code on the `/device` page, the
    key store and its `Key store:` line. The notes give them to 3.0.0, and this tree builds
    3.0.0 or later and has each."""
    from aim_sdk import cli as cli_module
    from aim_sdk import keystore

    assert build_version() >= (3, 0, 0)
    readme = [s for _, s in sentences(ROOT_README)]
    assert len([s for s in readme if "prints a code you approve on your dashboard's `/device` page" in s]) == 1
    assert callable(cli_module.request_device_code) and callable(cli_module.poll_device_token)
    assert len([s for s in readme if "in the system key store" in s and "`Key store:` line" in s]) == 1
    assert "Key store:" in Path(keystore.__file__).read_text(encoding="utf-8"), "the README quotes the `Key store:` line"
    # The mark itself is printed and read in test_the_mark_the_pages_give_3_0_0_is_the_one_this_tree_prints.
    printed = [s for _, s in sentences(ROOT_README) if "printed, trimmed" in s]
    assert len(printed) == 1 and "the last release before the device sign-in" in printed[0], (
        f"the refusal the README shows was captured with the last release before the device sign-in; say so: {printed}"
    )


@pytest.mark.parametrize("page", PAGES)
def test_each_sentence_about_what_2_0_3_lacks_names_2_0_3(page):
    """In the root README, which carries no version, such a sentence links the notes that
    name 2.0.3 instead."""
    said = [(number, s) for number, s in sentences(page) if ONLY_TRUE_OF_2_0_3.search(s)]
    assert said, f"{page.name} no longer says how 2.0.3 differs; this test reads nothing"
    names_it = VERSIONS_LINK if page == ROOT_README else "2.0.3"
    unnamed = [f"{page.name}:{number}: {s}" for number, s in said if names_it not in s]
    assert not unnamed, "these sentences must name the version they are true of:\n" + "\n".join(unnamed)
    if page == ROOT_README:
        assert len(said) == 2, f"the README says what 2.0.3 prints and where it stores credentials: {said}"
        assert "2.0.3" in note("printed `[OK]` above") and "2.0.3" in note("in the operating system's key store")


@pytest.mark.parametrize("sentence", [
    "The release on PyPI, aim-sdk 2.0.3, has no device sign-in: with it, `aim-sdk login` waits.",
    "The release on PyPI has no system key store and always uses the files.",
    "An SDK that prints no such line, such as the release on PyPI, keeps both in files under `~/.aim/`.",
    "The SDK built from this repository prints `[OK]` where the PyPI release prints `✓`.",
    "The release on PyPI also prints `✓ Registered db:write (medium)` after the first line;",
    "The published 2.0.3 has `login` (with `--url` and `--force`), `logout`, `status`, `version` and `--version`.",
    "The release on PyPI saves its credentials in files under `~/.aim/`.",
])
def test_the_guard_catches_each_sentence_as_it_stood(sentence):
    assert ONLY_TRUE_OF_2_0_3.search(sentence) and NEWEST_RELEASE.search(sentence), (
        f"the guard misses {sentence!r}"
    )


@pytest.mark.parametrize("sentence", [
    "Releases before it, such as aim-sdk 2.0.3, have no device sign-in: with 2.0.3, `aim-sdk login` waits.",
    "aim-sdk 2.0.3 and earlier has no system key store and always uses the files.",
    "On AIM Cloud, install the SDK from PyPI, where it is published as `aim-sdk`, and sign in:",
    "[#789](https://example.invalid/789) tracks publishing this repository's SDK to PyPI.",
])
def test_the_guard_passes_a_sentence_that_names_the_version(sentence):
    assert not (ONLY_TRUE_OF_2_0_3.search(sentence) and NEWEST_RELEASE.search(sentence)), (
        f"the guard flags {sentence!r}"
    )


def said_of_3_0_0(page, marker):
    """The one sentence of the page that names 3.0.0 and contains marker."""
    found = [s for _, s in sentences(page) if "3.0.0" in s and marker in s]
    assert len(found) == 1, f"{page.name} must say once, of 3.0.0, {marker!r}: {found}"
    return found[0]


def test_this_tree_builds_the_version_the_pages_name_or_a_later_one():
    assert build_version() >= (3, 0, 0), (
        "the pages say 3.0.0 and later has the device sign-in, the key store, `init` and `demo`; "
        "sdk/python/VERSION is earlier than that"
    )


def test_the_device_sign_in_the_pages_give_3_0_0_is_in_this_tree():
    from aim_sdk import cli as cli_module

    # docs/quick-start.md says it of the SDK in this repository, and then that 3.0.0 does the same.
    described = [s for _, s in sentences(QUICK_START_DOC) if "signs in with a code" in s and "`/device` page" in s]
    assert len(described) == 1 and "The SDK in this repository" in described[0], described
    said_of_3_0_0(QUICK_START_DOC, "sign in the same way")
    assert "`/device` page" in said_of_3_0_0(LLM_INSTRUCTIONS, "signs in with a device code")
    assert callable(cli_module.request_device_code) and callable(cli_module.poll_device_token)
    assert "/api/v1/oauth/device/code" in Path(cli_module.__file__).read_text(encoding="utf-8")


def test_the_key_store_the_pages_give_3_0_0_is_in_this_tree():
    from aim_sdk import keystore

    said_of_3_0_0(QUICK_START_DOC, "uses the system key store where it can")
    said_of_3_0_0(QUICK_START_DOC, "in the operating system's key store")
    source = Path(keystore.__file__).read_text(encoding="utf-8")
    assert "Key store:" in source, "the pages quote the line that starts `Key store:`"
    assert "AIM_KEY_STORE" in source, "the pages name AIM_KEY_STORE=file"


def test_the_commands_the_pages_give_3_0_0_run_in_this_tree(monkeypatch, capsys):
    from aim_sdk import cli as cli_module

    sentence = said_of_3_0_0(LLM_INSTRUCTIONS, "are in 3.0.0 and later")
    named = re.findall(r"`([^`]+)`", sentence.split("are in 3.0.0 and later")[0])
    assert named == ["init", "demo", "login --no-browser", "login --allow-http"], named
    for command in named:
        name, _, flag = command.partition(" ")
        monkeypatch.setattr(sys, "argv", ["aim-sdk", name, "--help"])
        with pytest.raises(SystemExit) as stopped:
            cli_module.main()
        shown = capsys.readouterr()
        assert stopped.value.code == 0, f"`aim-sdk {name} --help` failed: {shown.err}"
        assert f"aim-sdk {name}" in shown.out, f"`aim-sdk {name} --help` printed no usage of its own: {shown.out}"
        assert not flag or flag in shown.out, f"`aim-sdk {name}` has no {flag}"


def test_the_mark_the_pages_give_3_0_0_is_the_one_this_tree_prints(monkeypatch, capsys):
    from aim_sdk import console as console_module

    said_of_3_0_0(QUICK_START_DOC, "printed `[OK]` above")
    said_of_3_0_0(LLM_INSTRUCTIONS, "prints `[OK]` where")
    monkeypatch.setattr(console_module, "RICH_AVAILABLE", False)
    console_module.AIMConsole().agent_registered(
        name="my-first-agent", agent_id="00000000-0000-0000-0000-000000000000", agent_type="ai_agent",
        version="1.0.0", trust_score=59, status="pending", capabilities=["db:read"],
    )
    printed = capsys.readouterr().out
    assert "[OK]" in printed and "✓" not in printed, printed


# Sentences on other pages that say where the SDK keeps a sign-in or a key. Each said
# the files under ~/.aim and nothing more, which is all 2.0.3 does. From 3.0.0 the
# system key store holds them where one works, so each sentence now says that too.
WHERE_CREDENTIALS_ARE_KEPT = [
    ("SECURITY.md", "does not encrypt the credentials it stores"),
    ("llm-instructions.md", "and stores credentials at `~/.aim/`"),
    ("docs/examples/database-agent.md", "keypair locally and saves it to"),
    ("docs/examples/flight-tracker.md", "keypair locally and saves it to"),
    ("docs/examples/weather-agent.md", "keypair locally and saves it to"),
    ("docs/integrations/crewai.md", "keypair locally and saves it to"),
    ("docs/integrations/langchain.md", "keypair locally and saves it to"),
    ("docs/tutorials/sdk-quickstart.md", "saves its credentials to `~/.aim/`"),
    ("docs/sdk/python.md", "saves its credentials to `~/.aim/`"),
    ("docs/sdk/python.md", "generated locally and saved in `~/.aim/agents/<name>.json`"),
    ("docs/sdk/python.md", "saves it, with the agent ID, to"),
    ("docs/sdk/authentication.md", "saves each agent's credentials, including its private key"),
    ("docs/sdk/authentication.md", "saves the agent ID and keypair to"),
    ("docs/guides/SECURITY.md", "SDK credentials are stored as JSON at"),
    ("docs/guides/SECURITY.md", "stored plaintext at `~/.aim/sdk_credentials.json`"),
    ("docs/guides/SECURITY.md", "are plaintext JSON protected by file permissions only"),
    ("docs/use-cases/register-my-agent.md", "writes credentials to `~/.aim/`"),
    ("sdk/python/README.md", "and stores credentials at `~/.aim/`"),
    ("sdk/python/README.md", "Credentials save to `~/.aim/sdk_credentials.json`"),
]


@pytest.mark.parametrize("page,marker", WHERE_CREDENTIALS_ARE_KEPT)
def test_a_line_that_says_where_credentials_are_kept_names_the_key_store_3_0_0_has(page, marker):
    lines = [line for line in (REPO_ROOT / page).read_text(encoding="utf-8").split("\n") if marker in line]
    assert len(lines) == 1, f"{page} must say {marker!r} on one line: {lines}"
    assert "system key store" in lines[0] and "3.0.0" in lines[0], (
        f"{page}: this line says the SDK keeps credentials in files under ~/.aim, which is all 2.0.3 does; "
        f"from 3.0.0 the system key store holds them where one works, and the line must say so: {lines[0]!r}"
    )
    assert not RELEASE_ON_PYPI.search(lines[0]), f"{page}: name the version, not the release on PyPI: {lines[0]!r}"


def test_the_key_store_those_lines_give_3_0_0_is_in_this_tree():
    from aim_sdk import keystore

    assert build_version() >= (3, 0, 0)
    assert isinstance(keystore.RecordInSystemKeyStore, type) and callable(keystore.get_key_store)
    assert "AIM_KEY_STORE" in Path(keystore.__file__).read_text(encoding="utf-8"), "the lines name AIM_KEY_STORE=file"
