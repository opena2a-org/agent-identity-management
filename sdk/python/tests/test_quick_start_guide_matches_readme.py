"""
docs/quick-start.md walks the path the root README gives: run the quickstart
script, sign in, install the SDK download from the dashboard, call `secure()`
with a capability, verify the agent, make the call.

Four things hold the guide to that path:

- its first install command is the one under the README's "Install AIM
  (self-hosted)";
- it does not name `AIM_PRIVATE_KEY`, a variable `secure()` does not read: the
  SDK generates the agent's key and stores it under `~/.aim/`;
- every dashboard label it puts in quotes after "Click" is text a file under
  apps/web holds;
- every `docker compose` command it gives names the compose file the script
  writes, after a `cd` into the folder the script writes it to (`aim`, or the
  script's own `${AIM_DIR:-aim}`): the script leaves no other compose file
  there, so a bare `docker compose` finds none.

Everything here runs offline and reads only files in this repository.
"""

import os
import re
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent.parent.parent
README = REPO_ROOT / "README.md"
GUIDE = REPO_ROOT / "docs" / "quick-start.md"
WEB_APP = REPO_ROOT / "apps" / "web"
QUICKSTART_SCRIPT = REPO_ROOT / "scripts" / "quickstart.sh"

README_INSTALL_HEADING = "## Install AIM (self-hosted)"

BASH_FENCE = re.compile(r"^```bash\n(.*?)^```\s*$", re.MULTILINE | re.DOTALL)
# **Click** "Label", Click "Label": the label is the quoted text.
CLICKED_LABEL = re.compile(r"""\bClick\*{0,2}\s+["“]([^"”\n]+)["”]""")

# INSTALL_DIR="${AIM_DIR:-aim}": the folder the script sets up when AIM_DIR is not set.
SCRIPT_INSTALL_DIR = re.compile(r'^INSTALL_DIR="(\$\{AIM_DIR:-([^}"]+)\})"$', re.MULTILINE)
# curl -sSL "$COMPOSE_URL" -o docker-compose.quickstart.yml: the one compose file it writes there.
SCRIPT_COMPOSE_DOWNLOAD = re.compile(r'^\s*curl\b.*"\$COMPOSE_URL"\s+-o\s+(\S+)\s*$', re.MULTILINE)
COMPOSE_COMMAND = re.compile(r"\bdocker[ -]compose\b")

# Folders under apps/web that hold no source of the dashboard.
SKIPPED_DIRS = {"node_modules", ".next", "__tests__", "coverage"}
SOURCE_SUFFIXES = (".ts", ".tsx", ".js", ".jsx", ".mdx")
TEST_FILE = re.compile(r"\.(test|spec)\.[jt]sx?$")


def commands(fence):
    """The commands of a bash fence: its lines without blank lines and comments."""
    return [line.strip() for line in fence.split("\n") if line.strip() and not line.strip().startswith("#")]


def readme_install_commands():
    lines = README.read_text(encoding="utf-8").split("\n")
    assert README_INSTALL_HEADING in lines, f"README.md has no heading {README_INSTALL_HEADING!r}"
    start = lines.index(README_INSTALL_HEADING)
    end = next((i for i in range(start + 1, len(lines)) if lines[i].startswith("## ")), len(lines))
    fences = BASH_FENCE.findall("\n".join(lines[start:end]))
    assert fences, f"README.md has no bash fence under {README_INSTALL_HEADING!r}"
    return commands(fences[0])


def script_install():
    """The folder scripts/quickstart.sh sets up, as the script writes it and as its
    default, and the compose file it writes there."""
    script = QUICKSTART_SCRIPT.read_text(encoding="utf-8")
    folders = SCRIPT_INSTALL_DIR.findall(script)
    assert len(folders) == 1, f"scripts/quickstart.sh must set INSTALL_DIR with one default: {folders}"
    written = SCRIPT_COMPOSE_DOWNLOAD.findall(script)
    assert len(written) == 1, f"scripts/quickstart.sh must download one compose file: {written}"
    assert f"docker compose -f {written[0]} up -d" in script, (
        f"scripts/quickstart.sh no longer starts the stack with -f {written[0]}"
    )
    return set(folders[0]), written[0]


def dashboard_sources():
    """Each source file of the dashboard, test files left out."""
    for folder, dirs, files in os.walk(WEB_APP):
        dirs[:] = sorted(d for d in dirs if d not in SKIPPED_DIRS)
        for name in sorted(files):
            if name.endswith(SOURCE_SUFFIXES) and not TEST_FILE.search(name):
                yield Path(folder) / name


def test_the_guides_first_install_command_is_the_readmes():
    install = readme_install_commands()
    assert any("scripts/quickstart.sh" in command for command in install), (
        f"the README's install no longer fetches scripts/quickstart.sh: {install}"
    )
    fences = BASH_FENCE.findall(GUIDE.read_text(encoding="utf-8"))
    assert fences, "docs/quick-start.md has no bash fence"
    first = commands(fences[0])
    assert first == install, (
        f"docs/quick-start.md installs with {first}; the README installs with {install}"
    )


def test_the_guide_does_not_name_a_private_key_variable():
    named = [
        f"{number}: {line.strip()}"
        for number, line in enumerate(GUIDE.read_text(encoding="utf-8").split("\n"), 1)
        if "AIM_PRIVATE_KEY" in line
    ]
    assert not named, (
        "docs/quick-start.md names AIM_PRIVATE_KEY, which secure() does not read:\n" + "\n".join(named)
    )


def test_every_label_the_guide_says_to_click_is_in_the_dashboard():
    labels = sorted(set(CLICKED_LABEL.findall(GUIDE.read_text(encoding="utf-8"))))
    assert labels, 'docs/quick-start.md quotes no label after "Click"; this check reads none'
    sources = [path.read_text(encoding="utf-8", errors="replace") for path in dashboard_sources()]
    assert sources, "no source file found under apps/web"
    missing = [label for label in labels if not any(label in source for source in sources)]
    assert not missing, f"docs/quick-start.md says to click labels no file under apps/web holds: {missing}"


def test_every_compose_command_in_the_guide_names_the_file_the_script_writes():
    folders, compose_file = script_install()
    guide = GUIDE.read_text(encoding="utf-8")
    found = []
    wrong = []
    for fence in BASH_FENCE.findall(guide):
        in_install_folder = False
        for command in commands(fence):
            words = command.split()
            if words[0] == "cd" and len(words) > 1 and words[1].strip("\"'") in folders:
                in_install_folder = True
            if not COMPOSE_COMMAND.search(command):
                continue
            found.append(command)
            if f"docker compose -f {compose_file} " not in command:
                wrong.append(f"{command}  (no -f {compose_file})")
            elif not in_install_folder:
                wrong.append(f"{command}  (no cd into the script's folder before it in its block)")
    assert found, "docs/quick-start.md gives no docker compose command; this check reads none"
    assert not wrong, (
        f"scripts/quickstart.sh writes only {compose_file}, into the folder {sorted(folders)}; "
        "these commands of docs/quick-start.md find no compose file:\n" + "\n".join(wrong)
    )
