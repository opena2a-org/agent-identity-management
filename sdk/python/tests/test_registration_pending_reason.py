"""The registration output says why an agent is pending.

``POST /api/v1/agents`` answers an agent it left pending with ``pendingReason``
(strict mode, no possession proof, a trust score under the minimum, ...). The
SDK printed ``Status: pending`` and nothing more. These tests register through
``_register_via_api_key`` against a server that answers as the backend does and
read what is printed, in both renderings, for a pending answer and for a
verified one.

rich is an optional extra and is not installed where these tests run, so the
rich rendering is driven through ``_RecordingConsole``, which stands in for
``rich.console.Console``: it records each ``print`` call with its keyword
arguments and renders the line the way rich reads it (style tags removed when
markup is on, the text as it is when markup is off).
"""

import contextlib
import io
import json
import re
from unittest.mock import patch

import pytest
import responses

import aim_sdk.console as console_module
from aim_sdk import client as client_module
from aim_sdk.client import _register_via_api_key
from aim_sdk.console import AIMConsole

AIM_URL = "http://localhost:8080"
AGENTS_URL = f"{AIM_URL}/api/v1/agents"
CHALLENGE_URL = f"{AGENTS_URL}/registration-challenges"
AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
AGENT_NAME = "my-first-agent"
BORDER_WIDTH = 51

# The reasons the backend gives (agent_registration_verification.go).
STRICT_MODE = "strict mode: the agent is verified by an administrator"
TRUST_TOO_LOW = "trust score below the minimum for automatic verification"
NO_PROOF = "no possession proof"

_STYLE_TAG = re.compile(r"(?<!\\)\[/?[a-z#][^\[\]]*\]|\[/\]")


class _RecordingConsole:
    """Stands in for rich.console.Console: the calls made, and the text shown."""

    def __init__(self, out):
        self.out = out
        self.calls = []

    def print(self, *objects, sep=" ", end="\n", markup=None, **kwargs):
        text = sep.join(str(o) for o in objects)
        self.calls.append({"text": text, "markup": markup, "end": end, **kwargs})
        if markup is not False:
            text = _STYLE_TAG.sub("", text).replace("\\[", "[")
        self.out.write(text + end)


def _answer(status, **extra):
    def callback(request):
        body = json.loads(request.body)
        answer = {
            "id": AGENT_ID,
            "name": body["name"],
            "publicKey": body["publicKey"],
            "status": status,
            "trustScore": 0.59,
        }
        answer.update(extra)
        return 201, {"Content-Type": "application/json"}, json.dumps(answer)

    return callback


def _register(monkeypatch, rich, status, **extra):
    """Register one agent; return what the SDK printed and the console it printed with."""
    buf = io.StringIO()
    # Built before the switch: AIMConsole() makes a rich Console when rich is on.
    monkeypatch.setattr(console_module, "RICH_AVAILABLE", False)
    fresh = AIMConsole()
    fresh.console = _RecordingConsole(buf) if rich else None
    monkeypatch.setattr(console_module, "RICH_AVAILABLE", rich)
    monkeypatch.setattr(client_module, "console", fresh)

    with responses.RequestsMock() as server:
        server.add(responses.POST, CHALLENGE_URL, status=404)
        server.add_callback(responses.POST, AGENTS_URL, callback=_answer(status, **extra))
        with patch("aim_sdk.client._save_credentials"), patch("aim_sdk.client.security_logger"), \
                contextlib.redirect_stdout(buf):
            _register_via_api_key(
                name=AGENT_NAME,
                aim_url=AIM_URL,
                api_key="aim_live_test_not_real",
                registration_data={"name": AGENT_NAME, "capabilities": ["db:read"]},
                sdk_token_id=None,
                mcp_server_names=[],
                mcp_full_definitions=[],
            )
    return buf.getvalue(), fresh.console


def _printed_by_registration(monkeypatch, rich, status, **extra):
    return _register(monkeypatch, rich, status, **extra)[0]


def _panel_text(output):
    """The plain-text panel's rows joined as one line of words, borders removed."""
    rows = [line.strip("│ ") for line in output.splitlines() if line.startswith("│")]
    return " ".join(" ".join(rows).split())


@pytest.mark.parametrize("reason", [STRICT_MODE, TRUST_TOO_LOW, NO_PROOF])
def test_a_pending_agent_prints_the_reason_with_rich(monkeypatch, reason):
    out = _printed_by_registration(monkeypatch, True, "pending", pendingReason=reason)
    lines = [line.strip() for line in out.splitlines()]
    assert "Status: ○ pending  Trust: 59%" in lines
    assert f"Reason: {reason}" in lines
    assert lines.index(f"Reason: {reason}") == lines.index("Status: ○ pending  Trust: 59%") + 1


@pytest.mark.parametrize("reason", [STRICT_MODE, TRUST_TOO_LOW, NO_PROOF])
def test_a_pending_agent_prints_the_reason_without_rich(monkeypatch, reason):
    out = _printed_by_registration(monkeypatch, False, "pending", pendingReason=reason)
    text = _panel_text(out)
    assert "Status: pending" in text
    # The whole reason, wrapped over the panel's rows and never cut with "...".
    assert f"Reason: {reason}" in text
    assert "..." not in text.split("Reason:")[1].split("Trust Score:")[0]
    rows = [line for line in out.splitlines() if line and line[0] in "╭├│╰"]
    assert {len(row) for row in rows} == {BORDER_WIDTH}


@pytest.mark.parametrize("rich", [True, False])
def test_a_verified_agent_prints_its_status_and_no_reason(monkeypatch, rich):
    out = _printed_by_registration(monkeypatch, rich, "verified")
    assert "verified" in out
    assert "pending" not in out
    assert "Reason" not in out


@pytest.mark.parametrize("rich", [True, False])
def test_a_reason_is_printed_for_a_pending_agent_only(monkeypatch, rich):
    out = _printed_by_registration(monkeypatch, rich, "verified", pendingReason=NO_PROOF)
    assert "Reason" not in out
    assert NO_PROOF not in out


@pytest.mark.parametrize("rich", [True, False])
@pytest.mark.parametrize("absent", [{}, {"pendingReason": ""}, {"pendingReason": "   "},
                                    {"pendingReason": None}, {"pendingReason": 7},
                                    {"pendingReason": {"why": "x"}}])
def test_a_pending_answer_without_a_reason_prints_the_status_alone(monkeypatch, rich, absent):
    out = _printed_by_registration(monkeypatch, rich, "pending", **absent)
    assert "pending" in out
    assert "Reason" not in out


def test_a_reason_is_text_and_never_markup_or_terminal_control(monkeypatch):
    hostile = "strict mode\x1b[2J\r\n[bold red]not\tmarkup[/] [link=http://x]y[/link] :smile:"
    shown = "Reason: strict mode[2J [bold red]not markup[/] [link=http://x]y[/link] :smile:"

    out, recorder = _register(monkeypatch, True, "pending", pendingReason=hostile)
    assert "\x1b" not in out and "\r" not in out
    assert [line.strip() for line in out.splitlines() if "Reason:" in line] == [shown]
    # rich is told to read the reason as text: no markup, no emoji code, no highlighting.
    reason_call = next(call for call in recorder.calls if "[bold red]" in call["text"])
    assert reason_call["markup"] is False
    assert reason_call["emoji"] is False
    assert reason_call["highlight"] is False
    assert reason_call["text"] == shown[len("Reason: "):]

    plain = _printed_by_registration(monkeypatch, False, "pending", pendingReason=hostile)
    assert "\x1b" not in plain and "\r" not in plain
    assert shown in _panel_text(plain)
    rows = [line for line in plain.splitlines() if line and line[0] in "╭├│╰"]
    assert {len(row) for row in rows} == {BORDER_WIDTH}


def test_a_very_long_reason_is_bounded(monkeypatch):
    out = _printed_by_registration(monkeypatch, False, "pending", pendingReason="word " * 5000)
    text = _panel_text(out)
    assert text.count("word") <= 101
    assert "[truncated]" in text


def test_quiet_console_prints_nothing(monkeypatch):
    buf = io.StringIO()
    quiet = AIMConsole(quiet=True)
    with contextlib.redirect_stdout(buf):
        quiet.agent_registered(AGENT_NAME, AGENT_ID, "ai_agent", "1.0.0", 0.59, "pending",
                               pending_reason=NO_PROOF)
    assert buf.getvalue() == ""
