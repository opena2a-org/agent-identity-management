"""
docs/quick-start.md walks the path the root README gives: run the quickstart
script, sign in, install the SDK download from the dashboard, call `secure()`
with a capability, verify the agent, make the call.

Three things hold the guide to that path:

- its first install command is the one under the README's "Install AIM
  (self-hosted)";
- it does not name `AIM_PRIVATE_KEY`, a variable `secure()` does not read: the
  SDK generates the agent's key and stores it under `~/.aim/`;
- every dashboard label it puts in quotes after "Click" is text a file under
  apps/web holds.

Everything here runs offline and reads only files in this repository.
"""

import os
import re
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent.parent.parent
README = REPO_ROOT / "README.md"
GUIDE = REPO_ROOT / "docs" / "quick-start.md"
WEB_APP = REPO_ROOT / "apps" / "web"

README_INSTALL_HEADING = "## Install AIM (self-hosted)"

BASH_FENCE = re.compile(r"^```bash\n(.*?)^```\s*$", re.MULTILINE | re.DOTALL)
# **Click** "Label", Click "Label": the label is the quoted text.
CLICKED_LABEL = re.compile(r"""\bClick\*{0,2}\s+["“]([^"”\n]+)["”]""")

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
