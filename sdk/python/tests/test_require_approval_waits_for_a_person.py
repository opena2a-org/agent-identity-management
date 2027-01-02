"""
``require_approval`` runs the body only after a person's approval.

The decorator marks its call with ``jit_access`` as the boolean true, the one
member the server reads, and then reads the server's own status. The body runs
on "approved" only: at once, by a grant that names who gave it, or after a
pending request that an administrator approved. Every other answer is refused
with an error, and the body is not called. That includes "auto-approved", the
status of an allowed call in monitoring mode, where no person decides.

Each test drives the real client and the real decorator and replaces only
``session.request``. Whether the body ran is read from a counter, not from
what was printed.
"""

import base64
import io
import json
from contextlib import redirect_stdout

import pytest
import requests
from nacl.encoding import Base64Encoder
from nacl.signing import SigningKey

import aim_sdk.client as client_module
from aim_sdk import console as console_module
from aim_sdk.client import AIMClient
from aim_sdk.decision import get_mode_cache
from aim_sdk.enforcement import MONITORING_MODE_REFUSAL
from aim_sdk.exceptions import ActionDeniedError, VerificationUnavailableError
from aim_sdk.strict_mode import reset_warning_state

AGENT_ID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
VERIFICATION_ID = "11111111-2222-3333-4444-555555555555"
ADMIN_ID = "99999999-8888-7777-6666-555555555555"

MONITORING_SENTENCE = (
    "this organisation is in monitoring mode, where no person decides a call; "
    "require_approval runs nothing there. Set the organisation to strict mode "
    "to have an administrator decide."
)

UNREACHABLE = "unreachable"

APPROVED = (200, {"id": VERIFICATION_ID, "status": "approved", "approvedBy": ADMIN_ID,
                  "enforcementMode": "strict"})
AUTO_APPROVED = (200, {"id": VERIFICATION_ID, "status": "auto-approved",
                       "enforcementMode": "monitoring"})
PENDING = (200, {"id": VERIFICATION_ID, "status": "pending", "enforcementMode": "strict"})
DENIED_AT_ONCE = (403, {"id": VERIFICATION_ID, "status": "denied",
                        "denialReason": "agent lacks capability", "enforcementMode": "strict"})
DENIED_BY_ADMIN = (200, {"id": VERIFICATION_ID, "status": "denied",
                         "denialReason": "not today", "enforcementMode": "strict"})
UNKNOWN_STATUS = (200, {"id": VERIFICATION_ID, "status": "escalated",
                        "enforcementMode": "strict"})


@pytest.fixture(autouse=True)
def _isolate(monkeypatch):
    get_mode_cache().clear()
    reset_warning_state()
    monkeypatch.delenv("AIM_STRICT_MODE", raising=False)
    monkeypatch.setattr(client_module, "RATE_LIMIT_RETRY_ATTEMPTS", 0)
    yield
    get_mode_cache().clear()


class _Response:
    def __init__(self, status_code, payload):
        self.status_code = status_code
        self._payload = payload
        self.text = json.dumps(payload)
        self.headers = {}

    def json(self):
        return self._payload

    def raise_for_status(self):
        if self.status_code >= 400:
            raise requests.exceptions.HTTPError(f"HTTP {self.status_code}")


class _Server:
    """What the client's session sends, and the answers it gets.

    ``post`` answers the verification request. ``polls`` answer the polls of a
    pending request in order; the last one answers every later poll.
    """

    def __init__(self, post, polls=()):
        self.post = post
        self.polls = list(polls)
        self.contexts = []
        self.poll_count = 0
        self.execution_reports = []

    def request(self, method, url, **kwargs):
        if url.endswith("/execution-status"):
            self.execution_reports.append((url, kwargs.get("json")))
            return _Response(200, {"ok": True})
        if method == "POST" and url.endswith("/api/v1/sdk-api/verifications"):
            self.contexts.append(kwargs["json"]["context"])
            return self._answer(self.post)
        if method == "GET" and "/api/v1/sdk-api/verifications/" in url:
            answer = self.polls[min(self.poll_count, len(self.polls) - 1)]
            self.poll_count += 1
            return self._answer(answer)
        return _Response(200, {"ok": True})

    @staticmethod
    def _answer(answer):
        if answer == UNREACHABLE:
            raise requests.exceptions.ConnectionError("connection refused")
        status_code, payload = answer
        return _Response(status_code, payload)


def _client(server):
    sk = SigningKey.generate()
    client = AIMClient(
        agent_id=AGENT_ID,
        public_key=sk.verify_key.encode(encoder=Base64Encoder).decode(),
        private_key=base64.b64encode(bytes(sk)).decode(),
        aim_url="http://aim.invalid",
        sdk_token_id="test-token",
        telemetry={"enabled": False},
    )
    client.session.request = server.request
    return client


def _call(server, timeout_seconds=3600):
    """Call a decorated function once.

    Returns (times the body was called, what the call returned, what it
    raised, what the console printed).
    """
    client = _client(server)
    calls = {"body": 0}

    @client.require_approval(risk_level="critical", action_name="users:delete",
                             timeout_seconds=timeout_seconds)
    def delete_users():
        calls["body"] += 1
        return "DELETED"

    buf = io.StringIO()
    rich_console = console_module.console.console
    # The raw handle, not the ``file`` property: see
    # test_require_approval_output_honesty.py.
    previous_file = rich_console._file if rich_console is not None else None
    if rich_console is not None:
        rich_console.file = buf
    returned, raised = None, None
    try:
        with redirect_stdout(buf):
            try:
                returned = delete_users()
            except Exception as exc:  # noqa: BLE001 - the type is asserted
                raised = exc
    finally:
        if rich_console is not None:
            rich_console.file = previous_file
    return calls["body"], returned, raised, buf.getvalue()


# --------------------------------------------------------------------------- #
# What is sent.
# --------------------------------------------------------------------------- #
def test_the_context_marks_the_call_with_jit_access_true():
    server = _Server(APPROVED)
    _call(server)

    assert len(server.contexts) == 1
    context = server.contexts[0]
    assert context.get("jit_access") is True
    assert "requires_approval" not in context
    # No text that claims a state.
    assert "warning" not in context


# --------------------------------------------------------------------------- #
# One test for each answer of the server.
# --------------------------------------------------------------------------- #
def test_approved_by_a_named_grant_runs_the_body():
    server = _Server(APPROVED)
    body_calls, returned, raised, _ = _call(server)

    # The approval answers a call that was marked as needing one.
    assert [context.get("jit_access") for context in server.contexts] == [True]
    assert body_calls == 1
    assert returned == "DELETED"
    assert raised is None


def test_pending_then_approved_runs_the_body():
    server = _Server(PENDING, polls=[APPROVED])
    body_calls, returned, raised, _ = _call(server)

    assert [context.get("jit_access") for context in server.contexts] == [True]
    assert server.poll_count == 1
    assert body_calls == 1
    assert returned == "DELETED"
    assert raised is None


def test_pending_then_denied_does_not_run_the_body():
    server = _Server(PENDING, polls=[DENIED_BY_ADMIN])
    body_calls, _, raised, _ = _call(server)

    assert body_calls == 0
    assert isinstance(raised, ActionDeniedError)
    assert "the call was denied (not today)" in str(raised)


def test_pending_until_the_timeout_does_not_run_the_body():
    server = _Server(PENDING, polls=[PENDING])
    body_calls, _, raised, _ = _call(server, timeout_seconds=1)

    assert server.poll_count >= 1
    assert body_calls == 0
    assert isinstance(raised, VerificationUnavailableError)
    assert "the wait of 1 seconds ended and no administrator had decided" in str(raised)


@pytest.mark.parametrize("strict_mode_variable", [None, "false", "true"])
def test_auto_approved_does_not_run_the_body(monkeypatch, strict_mode_variable):
    if strict_mode_variable is not None:
        monkeypatch.setenv("AIM_STRICT_MODE", strict_mode_variable)
    server = _Server(AUTO_APPROVED)
    body_calls, _, raised, _ = _call(server)

    assert body_calls == 0
    assert isinstance(raised, ActionDeniedError)
    assert MONITORING_SENTENCE in str(raised)
    assert MONITORING_MODE_REFUSAL == MONITORING_SENTENCE
    # AIM is told that the call it allowed was not run.
    assert [(url.split("/")[-2], body["executed"]) for url, body in server.execution_reports] == [
        (VERIFICATION_ID, False)
    ]


def test_denied_does_not_run_the_body():
    body_calls, _, raised, _ = _call(_Server(DENIED_AT_ONCE))

    assert body_calls == 0
    assert isinstance(raised, ActionDeniedError)
    assert "the call was denied (agent lacks capability)" in str(raised)


@pytest.mark.parametrize("cached_mode", [None, "monitoring", "strict"])
def test_an_unreachable_server_does_not_run_the_body(cached_mode):
    if cached_mode is not None:
        # A mode the server stated earlier, as a running process holds it.
        warm = _Server((200, {"id": VERIFICATION_ID, "status": "approved",
                              "enforcementMode": cached_mode}))
        _client(warm).verify_capability(capability="warm:up")

    body_calls, _, raised, _ = _call(_Server(UNREACHABLE))

    assert body_calls == 0
    assert isinstance(raised, VerificationUnavailableError)
    assert "the server could not be reached" in str(raised)


def test_an_answer_with_an_unknown_status_does_not_run_the_body():
    body_calls, _, raised, _ = _call(_Server(UNKNOWN_STATUS))

    assert body_calls == 0
    assert isinstance(raised, VerificationUnavailableError)
    assert "the server's answer was not understood" in str(raised)


def test_a_server_error_under_monitoring_mode_does_not_run_the_body():
    warm = _Server(AUTO_APPROVED)
    _client(warm).verify_capability(capability="warm:up")

    body_calls, _, raised, _ = _call(_Server((500, {"error": "internal server error"})))

    assert body_calls == 0
    assert isinstance(raised, VerificationUnavailableError)


# --------------------------------------------------------------------------- #
# The console says only what happened.
# --------------------------------------------------------------------------- #
WAITING = "Awaiting Admin Approval"


def test_the_console_says_waiting_only_after_the_server_answered_pending():
    _, _, _, out = _call(_Server(PENDING, polls=[APPROVED]))
    assert WAITING in out
    assert out.index(WAITING) < out.index("approved - executing")

    for answer in (APPROVED, AUTO_APPROVED, DENIED_AT_ONCE, UNREACHABLE, UNKNOWN_STATUS):
        _, _, _, out = _call(_Server(answer))
        assert WAITING not in out, f"said waiting on {answer!r}:\n{out}"


def test_the_console_says_approved_for_a_persons_approval():
    server = _Server(APPROVED)
    _, _, _, out = _call(server)
    assert [context.get("jit_access") for context in server.contexts] == [True]
    assert "users:delete approved - executing" in out


def test_the_console_says_neither_approved_nor_executing_when_auto_approved():
    body_calls, _, _, out = _call(_Server(AUTO_APPROVED))

    assert body_calls == 0
    assert "approved" not in out.lower()
    assert "executing" not in out.lower()
    assert "users:delete not run" in out
    assert "monitoring mode" in " ".join(out.split())


@pytest.mark.parametrize("answer, polls", [
    (DENIED_AT_ONCE, ()),
    (PENDING, (DENIED_BY_ADMIN,)),
    (UNREACHABLE, ()),
    (UNKNOWN_STATUS, ()),
])
def test_the_console_says_neither_approved_nor_executing_when_refused(answer, polls):
    body_calls, _, _, out = _call(_Server(answer, polls=polls))

    assert body_calls == 0
    assert "approved -" not in out.lower()
    assert "executing" not in out.lower()


# --------------------------------------------------------------------------- #
# What did not move.
# --------------------------------------------------------------------------- #
def test_perform_action_with_jit_access_still_runs_when_auto_approved():
    client = _client(_Server(AUTO_APPROVED))
    calls = {"body": 0}

    @client.perform_action(capability="users:delete", jit_access=True,
                           risk_level="critical", auto_register=False)
    def delete_users():
        calls["body"] += 1

    delete_users()
    assert calls["body"] == 1
