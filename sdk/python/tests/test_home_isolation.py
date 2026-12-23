"""
No part of a pytest session of this SDK sees the real home directory.

The SDK keeps an agent's keypair and the stored sign-in under ~/.aim, so a test
that reaches the real home can read or overwrite a developer's sign-in, and two
runs side by side can disturb each other through it. conftest.py points the
home at a folder made for the session before aim_sdk is imported, and
isolated_home gives each test an empty home under the session's base temp.

The names ending in _AT_IMPORT are read while pytest collects this file, when
no fixture is active: they hold what the SDK and the test modules compute from
the home directory at import time.
"""
import os
import subprocess
import sys
from pathlib import Path

import pytest

from aim_sdk import credentials

HOME_AT_IMPORT = Path.home()
AIM_DIR_AT_IMPORT = credentials.AIM_DIR


def _inside(path, root) -> bool:
    path, root = Path(path).resolve(), Path(root).resolve()
    return path == root or root in path.parents


def _account_home() -> Path:
    """The current user's home in the account database, whatever HOME says."""
    pwd = pytest.importorskip("pwd", reason="no account database on this platform")
    return Path(pwd.getpwuid(os.getuid()).pw_dir).resolve()


def test_home_in_a_test_is_a_folder_of_the_session(tmp_path_factory):
    home = Path.home()
    base = tmp_path_factory.getbasetemp()
    assert home.is_dir(), f"the home directory {home} is not a folder"
    assert _inside(home, base), f"the home directory {home} is outside the session's {base}"
    assert home.resolve() != _account_home(), f"the home directory {home} is the account's own"


def test_home_at_import_is_the_folder_made_for_the_session(session_home):
    assert HOME_AT_IMPORT == session_home, (
        f"the home directory at collection was {HOME_AT_IMPORT}, not the session's {session_home}"
    )
    assert HOME_AT_IMPORT.is_dir(), f"the home directory {HOME_AT_IMPORT} is not a folder"
    assert HOME_AT_IMPORT.resolve() != _account_home(), (
        f"the home directory at collection, {HOME_AT_IMPORT}, is the account's own"
    )


def test_expanded_aim_folder_is_inside_the_session_folder(tmp_path_factory):
    aim_dir = os.path.expanduser("~/.aim")
    for root in (Path.home(), tmp_path_factory.getbasetemp()):
        assert _inside(aim_dir, root), f"~/.aim expands to {aim_dir}, outside {root}"


def test_child_process_has_the_same_home():
    child = subprocess.run(
        [sys.executable, "-c", "from pathlib import Path; print(Path.home())"],
        capture_output=True, text=True, timeout=60,
    )
    assert child.returncode == 0, child.stderr
    found = child.stdout.strip()
    assert found == str(Path.home()), (
        f"the home directory of a child process is {found}, not {Path.home()}"
    )


def test_sdk_credentials_folder_is_inside_the_session_folder(session_home):
    assert _inside(credentials.AIM_DIR, Path.home()), (
        f"the SDK stores credentials in {credentials.AIM_DIR}, outside {Path.home()}"
    )
    assert _inside(AIM_DIR_AT_IMPORT, session_home), (
        f"the SDK computed {AIM_DIR_AT_IMPORT} when it was imported, outside {session_home}"
    )
