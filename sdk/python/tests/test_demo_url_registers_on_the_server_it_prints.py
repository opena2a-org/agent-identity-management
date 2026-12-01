"""
`aim-sdk demo --url <server>` registers the demo agent on the server it
prints, and sends the stored sign-in's token to no other server.

Before this change the demo printed the --url server as its "API Server" and
then called secure() with no address, so secure() registered the agent on the
server of the sign-in stored under ~/.aim/: a user who pointed the demo at a
self-hosted server was told the agent was there when it was on another one.

Now, with --url, the demo registers on that server when the stored sign-in is
for it, and otherwise stops before any request, exits 1, and prints one
message naming both servers and the `aim-sdk login --url` to run. A demo agent
saved for another server is not reconnected to from --url either. Without
--url the demo runs as before.

Every test runs in the temporary home conftest.isolated_home sets up, and the
HTTP layer is replaced, so no request leaves the process.
"""

import json
import sys
from unittest import mock
from urllib.parse import urlsplit

import pytest

from aim_sdk import cli, credentials
from aim_sdk import demo as demo_mod

SERVER_A = "http://aim-a.example.test:8080"
SERVER_B = "http://aim-b.example.test:8080"


def store_sign_in(server):
    """Writes an `aim-sdk login` sign-in for `server` under the temporary home."""
    credentials.AIM_DIR.mkdir(parents=True, exist_ok=True)
    credentials.SDK_CREDENTIALS_FILE.write_text(json.dumps({
        "aimUrl": server,
        "accessToken": "FAKE-ACCESS-TOKEN",
        "refreshToken": "FAKE-REFRESH-TOKEN",
        "sdkTokenId": "fake-sdk-token-id",
        "userEmail": "dev@example.test",
    }))


def save_demo_agent(server):
    """Writes the agent file secure() leaves for the demo agent registered on `server`."""
    credentials.AGENTS_DIR.mkdir(parents=True, exist_ok=True)
    credentials.get_agent_credentials_path(demo_mod.DEMO_AGENT_NAME).write_text(json.dumps({
        "agent_id": "00000000-0000-4000-8000-000000000001",
        "public_key": "FAKE-PUBLIC-KEY",
        "private_key": "FAKE-PRIVATE-KEY",
        "aim_url": server,
        "name": demo_mod.DEMO_AGENT_NAME,
    }))


def origin(url):
    parts = urlsplit(url)
    return f"{parts.scheme}://{parts.netloc}"


class FakeHTTP:
    """
    Stands in for every way the SDK sends a request with `requests`: records
    the method and URL and answers 200 with an empty agent record, so a run
    that went ahead would get as far as the answers allow without a network.
    """

    def __init__(self, monkeypatch):
        import requests

        self.calls = []

        def answer(method, url):
            self.calls.append((method.upper(), url))
            response = mock.MagicMock()
            response.status_code = 200
            response.ok = True
            response.headers = {"content-type": "application/json"}
            response.json.return_value = {"id": "00000000-0000-4000-8000-000000000002"}
            response.text = response.content = "{}"
            return response

        for verb in ("get", "post", "put", "patch", "delete"):
            monkeypatch.setattr(requests, verb, lambda url, *a, _verb=verb, **k: answer(_verb, url))
        monkeypatch.setattr(requests, "request", lambda method, url, *a, **k: answer(method, url))
        monkeypatch.setattr(requests.Session, "request", lambda self, method, url, *a, **k: answer(method, url))

    def to(self, server):
        return [call for call in self.calls if origin(call[1]) == origin(server)]


def aim_sdk(monkeypatch, *args):
    """Runs the `aim-sdk` command with `args` and returns its exit status."""
    monkeypatch.setattr(sys, "argv", ["aim-sdk", *args])
    return cli.main()


def test_demo_url_never_registers_on_another_server(monkeypatch, capsys):
    store_sign_in(SERVER_A)
    http = FakeHTTP(monkeypatch)

    rc = aim_sdk(monkeypatch, "demo", "--ci", "--url", SERVER_B)

    out = capsys.readouterr().out
    assert http.to(SERVER_A) == []
    registered_on_b = any(method == "POST" for method, _ in http.to(SERVER_B))
    if rc == 0:
        assert registered_on_b
        assert f"API Server:  {SERVER_B}" in out
        assert SERVER_A not in out
    else:
        assert http.calls == []
        assert SERVER_A in out and SERVER_B in out
        assert f"aim-sdk login --url {SERVER_B}" in out
        assert "Registering demo agent" not in out


def test_the_stop_is_one_message_naming_both_servers(monkeypatch, capsys):
    store_sign_in(SERVER_A)
    http = FakeHTTP(monkeypatch)

    rc = aim_sdk(monkeypatch, "demo", "--ci", "--url", SERVER_B)

    assert rc == 1
    assert http.calls == []
    assert capsys.readouterr().out.splitlines() == [
        f"The sign-in stored on this machine is for {SERVER_A}, not {SERVER_B}, "
        "so the demo registers no agent and sends that sign-in's token to neither server.",
        f"To run the demo on {SERVER_B}, sign in to it first: aim-sdk login --url {SERVER_B}",
    ]


def test_the_stop_does_not_print_a_stored_address_with_a_user_name_or_password(monkeypatch, capsys):
    store_sign_in("http://FAKE-user:FAKE-password@aim-a.example.test:8080")
    http = FakeHTTP(monkeypatch)

    rc = aim_sdk(monkeypatch, "demo", "--ci", "--url", SERVER_B)

    out = capsys.readouterr().out
    assert rc == 1
    assert http.calls == []
    assert "FAKE-user" not in out and "FAKE-password" not in out
    assert f"aim-sdk login --url {SERVER_B}" in out


def test_a_demo_agent_saved_on_another_server_is_not_reconnected_from_url(monkeypatch, capsys):
    store_sign_in(SERVER_B)
    save_demo_agent(SERVER_A)
    http = FakeHTTP(monkeypatch)

    rc = aim_sdk(monkeypatch, "demo", "--ci", "--url", SERVER_B)

    out = capsys.readouterr().out
    assert rc == 1
    assert http.calls == []
    assert SERVER_A in out and SERVER_B in out
    assert "Registering demo agent" not in out


@pytest.mark.parametrize("url", [SERVER_B, SERVER_B + "/"], ids=["as-stored", "trailing-slash"])
def test_a_url_naming_the_signed_in_server_registers_there(monkeypatch, capsys, url):
    store_sign_in(SERVER_B)
    http = FakeHTTP(monkeypatch)
    secure = mock.MagicMock(side_effect=RuntimeError("stop after the hand-off"))
    monkeypatch.setattr("aim_sdk.secure", secure)

    rc = aim_sdk(monkeypatch, "demo", "--ci", "--url", url)

    out = capsys.readouterr().out
    assert rc == 1
    assert f"API Server:  {SERVER_B}" in out
    assert secure.call_args.kwargs["aim_url"] == SERVER_B
    assert http.to(SERVER_A) == []


def test_without_url_the_demo_uses_the_stored_sign_in_as_before(monkeypatch, capsys):
    store_sign_in(SERVER_A)
    FakeHTTP(monkeypatch)
    secure = mock.MagicMock(side_effect=RuntimeError("stop after the hand-off"))
    monkeypatch.setattr("aim_sdk.secure", secure)

    rc = aim_sdk(monkeypatch, "demo", "--ci")

    assert rc == 1
    assert f"API Server:  {SERVER_A}" in capsys.readouterr().out
    assert secure.call_args.kwargs["aim_url"] is None
