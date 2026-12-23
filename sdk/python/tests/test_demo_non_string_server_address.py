"""
`aim-sdk demo` with a stored sign-in whose server address is not a string ends
in one line that names `aim-sdk login --force`, exit code 1, and no traceback.

The address is checked once, in demo._load_stored_sign_in, the one function
through which every demo command loads the stored sign-in, so `demo --ci`,
`demo --cleanup` and `demo --cleanup --url ...` all end the same way.
"""
import json
from unittest import mock

import pytest

from aim_sdk import credentials, demo as demo_mod

OTHER_URL = "https://aim.example.test"

COMMANDS = [["--ci"], ["--cleanup"], ["--cleanup", "--url", OTHER_URL], [], ["--ci", "--url", OTHER_URL]]


def _store_sign_in(tmp_path, monkeypatch, sign_in):
    """A sign-in file under the temporary directory, never the real home."""
    home = tmp_path / ".aim"
    home.mkdir()
    stored = home / "sdk_credentials.json"
    stored.write_text(json.dumps(sign_in))
    monkeypatch.setattr(credentials, "AIM_DIR", home)
    monkeypatch.setattr(credentials, "SDK_CREDENTIALS_FILE", stored)
    monkeypatch.setattr(credentials, "LEGACY_CREDENTIALS_FILE", home / "credentials.json")
    return stored


def _sign_in(**address):
    return {"refreshToken": "made-up-refresh", "accessToken": "made-up-access",
            "sdkTokenId": "FAKE-TOKEN-ID", **address}


def _run_demo(argv, capsys):
    """The exit code and everything printed by `aim-sdk demo <argv>`, with any request counted."""
    with mock.patch("requests.sessions.Session.request") as request, \
         mock.patch("requests.get") as get, mock.patch("requests.post") as post, \
         mock.patch("requests.delete") as delete:
        rc = demo_mod.main(argv)
    out = capsys.readouterr()
    for fake in (request, get, post, delete):
        fake.assert_not_called()
    return rc, out.out + out.err


@pytest.mark.parametrize("argv", COMMANDS, ids=lambda argv: " ".join(argv) or "no flags")
def test_demo_with_a_stored_address_of_123_prints_one_line_and_exits_1(tmp_path, monkeypatch, capsys, argv):
    stored = _store_sign_in(tmp_path, monkeypatch, _sign_in(aimUrl=123))

    rc, text = _run_demo(argv, capsys)

    assert rc == 1
    assert "Traceback" not in text
    lines = text.strip().splitlines()
    assert len(lines) == 1, text
    assert "stored sign-in's server address is not a URL" in lines[0]
    assert "aim-sdk login --force" in lines[0]
    assert str(stored) in lines[0]


@pytest.mark.parametrize("address", [None, ["http://a"], {"u": 1}, True, 1.5],
                         ids=["null", "list", "object", "bool", "float"])
@pytest.mark.parametrize("key", ["aimUrl", "aim_url"])
def test_demo_with_any_non_string_stored_address_ends_the_same_way(tmp_path, monkeypatch, capsys, address, key):
    _store_sign_in(tmp_path, monkeypatch, _sign_in(**{key: address}))

    for argv in (["--ci"], ["--cleanup"]):
        rc, text = _run_demo(argv, capsys)
        assert rc == 1
        assert "Traceback" not in text
        assert len(text.strip().splitlines()) == 1, text
        assert "is not a URL" in text and "aim-sdk login --force" in text


def test_the_one_loader_refuses_the_address_for_every_command(tmp_path, monkeypatch):
    """The check lives in the loader: _setup and _cleanup hold none of their own."""
    _store_sign_in(tmp_path, monkeypatch, _sign_in(aimUrl=123))

    with pytest.raises(demo_mod._StoredAddressNotAUrl) as refused:
        demo_mod._load_stored_sign_in()

    message = str(refused.value)
    assert "\n" not in message
    assert "stored sign-in's server address is not a URL" in message
    assert "aim-sdk login --force" in message


def test_the_one_loader_returns_a_valid_sign_in_unchanged(tmp_path, monkeypatch):
    sign_in = _sign_in(aimUrl="https://aim.example.test")
    _store_sign_in(tmp_path, monkeypatch, sign_in)

    assert demo_mod._load_stored_sign_in() == sign_in


def test_the_one_loader_returns_none_when_no_sign_in_is_stored():
    assert demo_mod._load_stored_sign_in() is None
