"""`aim-sdk demo` with a stored sign-in whose server address is not a string ends in one message, no traceback."""
import json
from unittest import mock

import pytest

from aim_sdk import credentials, demo as demo_mod


@pytest.mark.parametrize("address", [12345, None, ["http://a"], {"u": 1}, True],
                         ids=["number", "null", "list", "object", "bool"])
@pytest.mark.parametrize("cleanup", [False, True], ids=["demo", "cleanup"])
def test_demo_non_string_server_address_ends_without_traceback(tmp_path, monkeypatch, capsys, address, cleanup):
    home = tmp_path / ".aim"
    home.mkdir()
    stored = home / "sdk_credentials.json"
    stored.write_text(json.dumps({"aimUrl": address, "refreshToken": "rt", "accessToken": "at",
                                  "sdkTokenId": "FAKE-TOKEN-ID"}))
    monkeypatch.setattr(credentials, "AIM_DIR", home)
    monkeypatch.setattr(credentials, "SDK_CREDENTIALS_FILE", stored)
    monkeypatch.setattr(credentials, "LEGACY_CREDENTIALS_FILE", home / "credentials.json")

    with mock.patch("requests.sessions.Session.request") as request, \
         mock.patch("requests.get") as get, mock.patch("requests.post") as post, \
         mock.patch("requests.delete") as delete:
        rc = demo_mod.run(ci=True, cleanup=cleanup)

    out = capsys.readouterr()
    text = out.out + out.err
    assert rc != 0
    assert "Traceback" not in text
    assert str(stored) in text and "not valid" in text and "aim-sdk login" in text
    assert len(text.strip().splitlines()) == 1
    for fake in (request, get, post, delete):
        fake.assert_not_called()
