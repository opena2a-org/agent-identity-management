"""requirements.txt and setup.py's install_requires name the same dependencies.

The two lists are maintained by hand: ``pip install -r requirements.txt`` reads
one and ``pip install aim-sdk`` reads the other. A dependency added to, dropped
from or re-floored in only one of them fails here.
"""

import ast
import re
from pathlib import Path

SDK_ROOT = Path(__file__).resolve().parents[1]

# Where the two lists differ today: name -> (requirements.txt, setup.py). Each
# side is held exactly, so changing either one means updating or removing the
# entry.
KNOWN_GAPS = {
    "requests": (">=2.31.0", ">=2.28.0"),
}


def _by_name(lines):
    """Map each normalised distribution name to the rest of its requirement."""
    found = {}
    for line in lines:
        requirement = line.split("#", 1)[0].strip()
        if not requirement:
            continue
        match = re.match(r"([A-Za-z0-9][A-Za-z0-9._-]*)(.*)", requirement)
        assert match, f"not a requirement: {line!r}"
        name = re.sub(r"[-_.]+", "-", match.group(1)).lower()
        assert name not in found, f"{name} is listed twice"
        found[name] = match.group(2).replace(" ", "")
    return found


def _requirements_txt():
    text = (SDK_ROOT / "requirements.txt").read_text(encoding="utf-8")
    return _by_name(text.splitlines())


def _install_requires():
    """Read the list from setup.py's source, without running setup()."""
    tree = ast.parse((SDK_ROOT / "setup.py").read_text(encoding="utf-8"))
    values = [
        keyword.value
        for node in ast.walk(tree)
        if isinstance(node, ast.Call)
        for keyword in node.keywords
        if keyword.arg == "install_requires"
    ]
    assert len(values) == 1, "setup.py should pass install_requires once"
    return _by_name(ast.literal_eval(values[0]))


def test_both_files_list_the_same_dependencies():
    assert sorted(_requirements_txt()) == sorted(_install_requires())


def test_both_files_give_each_dependency_the_same_versions():
    listed = _requirements_txt()
    installed = _install_requires()
    differing = {
        name: (listed[name], installed[name])
        for name in listed.keys() & installed.keys()
        if listed[name] != installed[name]
    }
    assert differing == KNOWN_GAPS


def test_both_files_require_pyjwt_2_8_0_or_later():
    assert _requirements_txt().get("pyjwt") == ">=2.8.0"
    assert _install_requires().get("pyjwt") == ">=2.8.0"
