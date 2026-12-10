"""
secure() enrols by the platform's token. A program that starts with no person
present gets its identity in one call: when AIM_ENROLL_URL is set and not
empty, there is no api_key, and the machine holds no credentials (no file of
the agent, no stored sign-in), secure() sends the token its platform signed in
one POST /api/v1/workload/enroll, with a new Ed25519 public key and a proof
that it holds the key. The key stays in memory and nothing is written.

Before this change the client read no enrolment variable: with the variables
set and no credentials, secure() raised "No authentication credentials found."
and sent nothing.

The server is a listener on 127.0.0.1 that records every request it gets, so
the headers and the body checked here are the ones that crossed the socket. No
request leaves the machine. Every token is built at run time from parts and is
signed by nothing: the stand-in checks the proof, as the server does, and
never the token's signature.
"""

import base64
import hashlib
import json
import os
import shutil
import socket
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest
import requests
from nacl.signing import VerifyKey

from aim_sdk import AIMClient, cli, client, credentials, secure
from aim_sdk.exceptions import AIMError, AuthenticationError, ConfigurationError
from aim_sdk.security_logging import configure_security_logging

NAME = "report-runner"
AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
AUDIENCE = "https://aim.example.test/enrol"
ROUTE = "/api/v1/workload/enroll"
VARIABLES = ("AIM_ENROLL_URL", "AIM_ENROLL_TOKEN", "AIM_ENROLL_TOKEN_FILE", "AIM_ENROLL_AUDIENCE")
NO_CREDENTIALS = (
    "No authentication credentials found.\n"
    "Fix one of:\n"
    "  - Run 'aim-sdk login' to authenticate this machine (works for pip installs), or\n"
    "  - Download the SDK from the AIM dashboard (OAuth mode), or\n"
    "  - Pass api_key= together with aim_url= (API key mode requires aim_url)."
)


def _part(value):
    return base64.urlsafe_b64encode(json.dumps(value).encode("utf-8")).rstrip(b"=").decode("ascii")


def platform_token(**claims):
    """A token in the form a platform signs, built from parts; the last part is random bytes."""
    payload = {"iss": "https://issuer.example.test", "sub": "job:report-runner", "exp": 4102444800,
               "aud": AUDIENCE}
    payload.update(claims)
    last = base64.urlsafe_b64encode(os.urandom(48)).rstrip(b"=").decode("ascii")
    return ".".join([_part({"alg": "RS256", "typ": "JWT"}), _part(payload), last])


def accepted(record):
    """Answer as the server does when a rule accepts the token."""
    body = json.loads(record["body"])
    return 200, {
        "agentId": AGENT_ID,
        "agentDid": f"did:aip:aim_{AGENT_ID}",
        "status": "verified",
        "organizationId": "7c9e6679-7425-40de-944b-e07fc1f90ae7",
        "ruleId": "0b6f2a1e-3c55-4d0a-9d0e-8a5f1c2b3d4e",
        "grantedCapabilities": body.get("capabilities") or [],
        "droppedCapabilities": [],
    }


def no_route(record):
    return 404, {"error": "no such route"}


class StandIn:
    """A server on 127.0.0.1 that records each request and answers by `answer`."""

    def __init__(self, answer=accepted):
        self.requests = []
        self.answer = answer
        stand_in = self

        class Handler(BaseHTTPRequestHandler):
            def _serve(self):
                length = int(self.headers.get("Content-Length") or 0)
                record = {
                    "method": self.command,
                    "path": self.path,
                    "headers": {key.lower(): value for key, value in self.headers.items()},
                    "body": self.rfile.read(length) if length else b"",
                }
                stand_in.requests.append(record)
                status, payload, *more = stand_in.answer(record)
                data = json.dumps(payload).encode("utf-8")
                self.send_response(status)
                for name, value in (more[0] if more else {}).items():
                    self.send_header(name, value)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            do_GET = do_POST = do_PUT = do_DELETE = _serve

            def log_message(self, *args):
                pass

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        self.thread = threading.Thread(target=self.httpd.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        self.thread.start()

    def bodies(self):
        return [json.loads(record["body"]) for record in self.requests]

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(5)


@pytest.fixture
def stand_in():
    """stand_in(answer) starts one more server; each is closed when the test ends."""
    started = []

    def start(answer=accepted):
        started.append(StandIn(answer))
        return started[-1]

    yield start
    for server in started:
        server.close()


@pytest.fixture(autouse=True)
def no_enrolment_variables(monkeypatch):
    """Each test starts with none of the four variables, and reaches this machine directly."""
    for variable in VARIABLES:
        monkeypatch.delenv(variable, raising=False)
    monkeypatch.setenv("NO_PROXY", "127.0.0.1,localhost")
    monkeypatch.setenv("no_proxy", "127.0.0.1,localhost")


@pytest.fixture
def sent(monkeypatch):
    """Every request the process sends, to any address, for the tests that expect none."""
    seen = []
    send = getattr(requests.Session, "send", None)
    if send is not None:
        def recording(session, request, **kwargs):
            seen.append(f"{request.method} {request.url}")
            return send(session, request, **kwargs)

        monkeypatch.setattr(requests.Session, "send", recording)
        return seen

    # The offline stand-in for requests (conftest.py) has no Session.send:
    # there the module's own functions are the way out.
    def through(method):
        call = getattr(requests, method)

        def recording(url, **kwargs):
            seen.append(f"{method.upper()} {url}")
            return call(url, **kwargs)

        return recording

    for method in ("get", "post", "put"):
        monkeypatch.setattr(requests, method, through(method))
    return seen


class _Terminal:
    def isatty(self):
        return True


@pytest.fixture
def sign_ins(monkeypatch):
    """A person at a terminal, and the device sign-in replaced: each call of it is listed."""
    monkeypatch.delenv("CI", raising=False)
    monkeypatch.setattr(sys, "stdin", _Terminal())
    calls = []

    def sign_in_inline(aim_url, agent_name=None, **kwargs):
        calls.append((aim_url, agent_name))
        return {"aimUrl": aim_url, "refreshToken": "rt", "accessToken": "at"}

    monkeypatch.setattr(cli, "sign_in_inline", sign_in_inline)
    return calls


@pytest.fixture
def keys_made(monkeypatch):
    """Every key pair the client makes, so a test can look for a key of a failed call too."""
    made = []
    generate = client.SigningKey.generate

    def recording():
        made.append(generate())
        return made[-1]

    monkeypatch.setattr(client.SigningKey, "generate", staticmethod(recording))
    return made


def enrol_with(monkeypatch, server_url, token, audience=None):
    monkeypatch.setenv("AIM_ENROLL_URL", server_url)
    monkeypatch.setenv("AIM_ENROLL_TOKEN", token)
    if audience is not None:
        monkeypatch.setenv("AIM_ENROLL_AUDIENCE", audience)


def enrol(**kwargs):
    arguments = dict(capabilities=["read:files"], agent_type="custom", auto_hooks=False)
    arguments.update(kwargs)
    return secure(NAME, **arguments)


def proof_bytes(audience, token, public_key):
    return (
        "aim-workload-enrollment-v1\n" + audience + "\n"
        + hashlib.sha256(token.encode("utf-8")).hexdigest() + "\n" + public_key
    ).encode("utf-8")


def files_under(root):
    """Every file and folder under `root`: its name, and a file's size and hash."""
    found = {}
    for path in sorted(Path(root).rglob("*")):
        relative = str(path.relative_to(root))
        if path.is_file():
            data = path.read_bytes()
            found[relative] = (len(data), hashlib.sha256(data).hexdigest())
        else:
            found[relative] = ("folder", None)
    return found


def key_forms(signing_key):
    """The private key in the forms it could be written in."""
    seed, public = bytes(signing_key), bytes(signing_key.verify_key)
    forms = [seed, seed + public, seed.hex().encode("ascii"), (seed + public).hex().encode("ascii")]
    for raw in (seed, seed + public):
        forms.append(base64.b64encode(raw))
        forms.append(base64.urlsafe_b64encode(raw))
    return forms


def one_line(text):
    return " ".join(text.split())


# (a) Enrols.

def test_secure_enrols_by_the_platform_token_in_one_request(monkeypatch, stand_in, capsys):
    server = stand_in()
    token = platform_token()
    enrol_with(monkeypatch, server.url, token)

    agent = enrol(display_name="Report runner", description="Runs the nightly reports")

    assert len(server.requests) == 1, "exactly one request"
    request = server.requests[0]
    assert (request["method"], request["path"]) == ("POST", ROUTE)
    assert "authorization" not in request["headers"]
    assert "x-api-key" not in request["headers"]
    assert request["headers"]["content-type"] == "application/json"

    body = json.loads(request["body"])
    assert sorted(body) == ["agentType", "capabilities", "description", "displayName", "name",
                            "proof", "publicKey", "token"]
    assert body["token"] == token
    assert body["name"] == NAME
    assert body["displayName"] == "Report runner"
    assert body["description"] == "Runs the nightly reports"
    assert body["agentType"] == "custom"
    assert body["capabilities"] == ["read:files"]

    public_key = base64.b64decode(body["publicKey"], validate=True)
    assert len(public_key) == 32 and len(body["publicKey"]) == 44
    signature = base64.b64decode(body["proof"], validate=True)
    assert len(signature) == 64
    VerifyKey(public_key).verify(proof_bytes(AUDIENCE, token, body["publicKey"]), signature)

    assert isinstance(agent, AIMClient)
    assert agent.agent_id == AGENT_ID
    assert agent.aim_url == server.url
    assert agent.public_key == body["publicKey"]
    assert agent.api_key is None and agent.oauth_token_manager is None

    out = one_line(capsys.readouterr().out)
    assert (f"Agent '{NAME}' enrolled by the platform's token: {AGENT_ID}, status verified. "
            "Its key is in memory only; nothing was saved.") in out
    assert "Warning" not in out
    shown = dict(body, token=body["token"][:12] + "...", proof=body["proof"][:12] + "...")
    print("request body: " + json.dumps(shown))


def test_the_request_holds_no_description_when_none_is_given_and_the_type_and_capabilities_of_the_call(
        monkeypatch, stand_in):
    server = stand_in()
    enrol_with(monkeypatch, server.url, platform_token())

    secure(NAME, auto_detect=False, auto_hooks=False)

    body = server.bodies()[0]
    assert sorted(body) == ["agentType", "capabilities", "displayName", "name", "proof", "publicKey", "token"]
    assert body["displayName"] == NAME
    assert body["agentType"] == "ai_agent"
    assert body["capabilities"] == []


def test_the_hooks_are_installed_after_an_enrolment_as_after_the_other_modes(monkeypatch, stand_in):
    server = stand_in()
    enrol_with(monkeypatch, server.url, platform_token())
    hooked = []
    monkeypatch.setattr("aim_sdk.auto_hooks.activate_hooks",
                        lambda agent, auto_hooks=True: hooked.append((agent, auto_hooks)) or [])

    agent = enrol(auto_hooks=True)

    assert hooked == [(agent, True)]


def test_the_agent_own_address_is_the_enrolment_address_with_a_trailing_slash_dropped(monkeypatch, stand_in):
    server = stand_in()
    enrol_with(monkeypatch, server.url + "/", platform_token())

    agent = enrol(aim_url=server.url)

    assert agent.aim_url == server.url
    assert [record["path"] for record in server.requests] == [ROUTE]


def test_with_a_person_present_the_enrolment_comes_before_the_device_sign_in(monkeypatch, stand_in, sign_ins):
    server = stand_in()
    enrol_with(monkeypatch, server.url, platform_token())

    agent = enrol()

    assert agent.agent_id == AGENT_ID
    assert [record["path"] for record in server.requests] == [ROUTE]
    assert sign_ins == [], "the device sign-in is not called"
    assert not credentials.AIM_DIR.exists()


# (b) Nothing written.

def test_an_enrolment_writes_no_file_and_the_key_and_the_token_are_in_no_file(monkeypatch, stand_in):
    server = stand_in()
    token = platform_token()
    enrol_with(monkeypatch, server.url, token)
    home = Path.home()
    assert Path.cwd().resolve() == home.resolve()
    (home / "notes.txt").write_text("a file that was here before\n", encoding="utf-8")
    before = files_under(home)

    agent = enrol()

    assert files_under(home) == before
    assert not credentials.AIM_DIR.exists()
    secrets = key_forms(agent.signing_key) + [token.encode("ascii")]
    for path in home.rglob("*"):
        if path.is_file():
            data = path.read_bytes()
            assert not any(secret in data for secret in secrets), path
    assert agent.signing_key is not None, "the key is in the client, in memory"


# (c) Each enrolment makes a new key.

def test_two_enrolments_send_two_different_public_keys(monkeypatch, stand_in):
    server = stand_in()
    enrol_with(monkeypatch, server.url, platform_token())
    first = enrol()
    monkeypatch.setenv("AIM_ENROLL_TOKEN", platform_token())
    second = enrol()

    sent_keys = [body["publicKey"] for body in server.bodies()]
    assert len(sent_keys) == 2 and sent_keys[0] != sent_keys[1]
    assert [first.public_key, second.public_key] == sent_keys
    assert first.agent_id == second.agent_id == AGENT_ID


# (d) The token's source.

def test_the_token_from_a_file_gives_the_same_request(monkeypatch, stand_in, tmp_path):
    server = stand_in()
    token = platform_token()
    enrol_with(monkeypatch, server.url, token)
    enrol()

    token_file = tmp_path / "platform-token"
    token_file.write_text(f"\n  {token}\n\n", encoding="utf-8")
    monkeypatch.delenv("AIM_ENROLL_TOKEN")
    monkeypatch.setenv("AIM_ENROLL_TOKEN_FILE", str(token_file))
    agent = enrol()

    from_variable, from_file = server.bodies()
    assert from_file["token"] == token, "outer white space is dropped"
    fresh = ("publicKey", "proof")
    assert {k: v for k, v in from_file.items() if k not in fresh} == \
           {k: v for k, v in from_variable.items() if k not in fresh}
    VerifyKey(base64.b64decode(from_file["publicKey"])).verify(
        proof_bytes(AUDIENCE, token, from_file["publicKey"]), base64.b64decode(from_file["proof"]))
    assert [r["path"] for r in server.requests] == [ROUTE, ROUTE]
    assert sorted(server.requests[0]["headers"]) == sorted(server.requests[1]["headers"])
    assert agent.agent_id == AGENT_ID


@pytest.mark.parametrize("case", ["neither", "both", "empty-file", "blank-variable", "no-such-file",
                                  "over-16-KiB", "file-over-16-KiB"])
def test_a_token_that_is_not_exactly_one_is_refused_before_any_request(case, monkeypatch, stand_in, sent, tmp_path):
    server = stand_in()
    token = platform_token()
    token_file = tmp_path / "platform-token"
    token_file.write_text(token, encoding="utf-8")
    monkeypatch.setenv("AIM_ENROLL_URL", server.url)
    named = "AIM_ENROLL_TOKEN_FILE"
    if case == "both":
        monkeypatch.setenv("AIM_ENROLL_TOKEN", token)
        monkeypatch.setenv("AIM_ENROLL_TOKEN_FILE", str(token_file))
    elif case == "empty-file":
        token_file.write_text(" \n", encoding="utf-8")
        monkeypatch.setenv("AIM_ENROLL_TOKEN_FILE", str(token_file))
    elif case == "blank-variable":
        monkeypatch.setenv("AIM_ENROLL_TOKEN", "  ")
        named = "AIM_ENROLL_TOKEN"
    elif case == "no-such-file":
        monkeypatch.setenv("AIM_ENROLL_TOKEN_FILE", str(tmp_path / "absent"))
    elif case == "over-16-KiB":
        token = platform_token(pad="p" * (16 * 1024))
        monkeypatch.setenv("AIM_ENROLL_TOKEN", token)
        named = "AIM_ENROLL_TOKEN"
    elif case == "file-over-16-KiB":
        token = platform_token(pad="p" * (16 * 1024))
        token_file.write_text(token, encoding="utf-8")
        monkeypatch.setenv("AIM_ENROLL_TOKEN_FILE", str(token_file))

    with pytest.raises(ConfigurationError) as refused:
        enrol()

    text = str(refused.value)
    assert named in text and "AIM_ENROLL_URL" in text
    assert token not in text and str(tmp_path) not in text
    assert server.requests == [] and sent == []
    assert not credentials.AIM_DIR.exists()


# (e) The audience.

def test_the_one_aud_of_the_token_is_the_audience_of_the_proof(monkeypatch, stand_in):
    server = stand_in()
    token = platform_token(aud="aim-of-the-token")
    enrol_with(monkeypatch, server.url, token)

    enrol()

    body = server.bodies()[0]
    VerifyKey(base64.b64decode(body["publicKey"])).verify(
        proof_bytes("aim-of-the-token", token, body["publicKey"]), base64.b64decode(body["proof"]))


@pytest.mark.parametrize("aud", ["aim-of-the-token", ["one", "two"]], ids=["one-aud", "a-list"])
def test_the_audience_variable_wins_over_the_token(aud, monkeypatch, stand_in):
    server = stand_in()
    token = platform_token(aud=aud)
    enrol_with(monkeypatch, server.url, token, audience="aim-of-the-variable")

    enrol()

    body = server.bodies()[0]
    public_key, signature = base64.b64decode(body["publicKey"]), base64.b64decode(body["proof"])
    VerifyKey(public_key).verify(proof_bytes("aim-of-the-variable", token, body["publicKey"]), signature)
    assert proof_bytes("aim-of-the-variable", token, body["publicKey"]) != \
        proof_bytes("aim-of-the-token", token, body["publicKey"])


@pytest.mark.parametrize("case", ["a-list", "absent", "not-three-parts", "a-number"])
def test_a_token_with_no_single_aud_and_no_variable_is_refused_before_any_request(case, monkeypatch, stand_in, sent):
    server = stand_in()
    token = {
        "a-list": platform_token(aud=["one", "two"]),
        "absent": platform_token(aud=None),
        "not-three-parts": "opaque-" + platform_token().replace(".", "-"),
        "a-number": platform_token(aud=7),
    }[case]
    enrol_with(monkeypatch, server.url, token)

    with pytest.raises(ConfigurationError) as refused:
        enrol()

    assert "AIM_ENROLL_AUDIENCE" in str(refused.value)
    assert token not in str(refused.value)
    assert server.requests == [] and sent == []


# (f) The old ways are unchanged with the variables set.

def _signed_in_token():
    return ".".join([_part({"alg": "none"}), _part({"exp": 4102444800, "user_id": "u-1"}), "sig"])


def _old_server_answer(record):
    if record["method"] == "GET" and record["path"] == f"/api/v1/agents/{AGENT_ID}":
        return 200, {"id": AGENT_ID, "name": NAME, "status": "verified"}
    if record["method"] == "POST" and record["path"] == "/api/v1/auth/refresh":
        return 200, {"accessToken": _signed_in_token(), "refreshToken": "rt-stand-in"}
    if record["method"] == "POST" and record["path"] == "/api/v1/agents":
        body = json.loads(record["body"])
        return 201, {"id": AGENT_ID, "name": body["name"], "publicKey": body["publicKey"], "status": "pending"}
    return 404, {"error": "no such route"}


def _prepare(way, old_url, own_key):
    """Put the machine in the state of one old way and give the arguments of the call."""
    shutil.rmtree(credentials.AIM_DIR, ignore_errors=True)
    if way == "the-agent-own-credentials":
        public = base64.b64encode(bytes(own_key.verify_key)).decode("ascii")
        private = base64.b64encode(bytes(own_key) + bytes(own_key.verify_key)).decode("ascii")
        client._save_credentials(NAME, {"agent_id": AGENT_ID, "public_key": public, "private_key": private,
                                        "aim_url": old_url, "status": "verified"})
        return {}
    if way == "a-stored-sign-in":
        assert credentials.save_sdk_credentials({
            "aimUrl": old_url, "refreshToken": "rt-stand-in", "accessToken": _signed_in_token(),
            "userId": "u-1", "sdkTokenId": "sdk-stand-in",
        }) is True
        return {}
    return {"aim_url": old_url, "api_key": "aim_live_" + "not_real"}


def _records(server):
    """What each request was, all but the fresh public key."""
    records = []
    for record in server.requests:
        body = json.loads(record["body"]) if record["body"] else None
        if isinstance(body, dict) and "publicKey" in body:
            body["publicKey"] = "<fresh>"
        headers = record["headers"]
        records.append({
            "method": record["method"],
            "path": record["path"],
            "header names": sorted(headers),
            "authorization": headers.get("authorization"),
            "x-api-key": headers.get("x-api-key"),
            "x-sdk-token": headers.get("x-sdk-token"),
            "body": body,
        })
    return records


@pytest.mark.parametrize("way", ["the-agent-own-credentials", "a-stored-sign-in", "an-api-key"])
def test_an_old_way_sends_and_returns_the_same_with_the_variables_set(way, monkeypatch, stand_in, capsys):
    old = stand_in(_old_server_answer)
    enrolment = stand_in()
    own_key = client.SigningKey.generate()

    def call():
        arguments = _prepare(way, old.url, own_key)
        del old.requests[:]
        capsys.readouterr()
        try:
            agent = enrol(**arguments)
            result = ("client", agent.agent_id, agent.aim_url, agent.api_key)
        except AIMError as error:
            result = (type(error).__name__, str(error))
        saved = credentials.load_agent_credentials(NAME) or {}
        saved = {key: value for key, value in saved.items()
                 if key not in ("public_key", "private_key", "publicKey", "registered_at", "last_rotated_at")}
        return _records(old), result, saved, one_line(capsys.readouterr().out)

    unset = call()
    enrol_with(monkeypatch, enrolment.url, platform_token(), audience=AUDIENCE)
    with_variables = call()

    assert enrolment.requests == [], "the enrolment address gets no request"
    assert unset[1][0] == "client", unset[1]
    assert with_variables[0] == unset[0]
    assert with_variables[1] == unset[1]
    assert with_variables[2] == unset[2]
    assert with_variables[3] == unset[3]
    assert len(unset[0]) >= 1
    print(f"{way}, variables unset: " + json.dumps(unset[0]))
    print(f"{way}, variables set:   " + json.dumps(with_variables[0]))


# (g) Without AIM_ENROLL_URL nothing changes.

@pytest.mark.parametrize("variables", [{}, {"AIM_ENROLL_TOKEN": None}, {"AIM_ENROLL_URL": "", "AIM_ENROLL_TOKEN": None}],
                         ids=["none", "the-token-alone", "an-empty-address"])
def test_with_no_enrolment_address_and_no_person_the_error_is_the_one_of_today(variables, monkeypatch, sent):
    for variable, value in variables.items():
        monkeypatch.setenv(variable, platform_token() if value is None else value)

    with pytest.raises(ConfigurationError) as raised:
        enrol()

    assert type(raised.value) is ConfigurationError
    assert str(raised.value) == NO_CREDENTIALS
    assert sent == []


def test_with_no_enrolment_address_and_a_person_the_device_sign_in_is_called(monkeypatch, sign_ins, sent):
    monkeypatch.setenv("AIM_ENROLL_TOKEN", platform_token())
    registered = []
    monkeypatch.setattr(client, "_register_via_oauth", lambda **kwargs: registered.append(kwargs) or object())

    enrol(aim_url="http://127.0.0.1:8080")

    assert sign_ins == [("http://127.0.0.1:8080", NAME)]
    assert len(registered) == 1 and registered[0]["aim_url"] == "http://127.0.0.1:8080"
    assert sent == []


# (h) Refusals.

REFUSALS = [
    (403, {"error": "enrolment refused", "reason": "audience"}, AuthenticationError, ["403", "reason audience"]),
    (403, {"error": "enrolment refused", "reason": "replayed"}, AuthenticationError, ["403", "reason replayed"]),
    (403, {"error": "enrolment refused", "reason": "no_rule"}, AuthenticationError, ["403", "reason no_rule"]),
    (503, {"error": "enrolment refused", "reason": "not_configured"}, ConfigurationError,
     ["503", "has no enrolment audience"]),
    (400, {"error": "the body is not the JSON object of an enrolment"}, ConfigurationError,
     ["HTTP 400", "the body is not the JSON object of an enrolment"]),
    (429, {"error": "Too many requests"}, ConfigurationError, ["HTTP 429", "Too many requests"]),
    (500, {"error": "Internal Server Error"}, ConfigurationError, ["HTTP 500", "Internal Server Error"]),
    (200, {"status": "verified"}, ConfigurationError, ["HTTP 200", "without an agentId"]),
    (200, {"error": "no agent was made"}, ConfigurationError,
     ["HTTP 200", "without an agentId", "no agent was made"]),
]


@pytest.mark.parametrize("status,answer,error,holds", REFUSALS,
                         ids=["403-audience", "403-replayed", "403-no_rule", "503", "400", "429", "500",
                              "200-without-agentId", "200-with-an-error-text"])
def test_an_answer_that_is_not_an_enrolment_raises_and_tries_no_other_way(
        status, answer, error, holds, monkeypatch, stand_in, sign_ins):
    server = stand_in(lambda record: (status, answer))
    token = platform_token()
    enrol_with(monkeypatch, server.url, token)
    before = files_under(Path.home())

    with pytest.raises(AIMError) as raised:
        enrol()

    text = str(raised.value)
    print(f"{status} {json.dumps(answer)} -> {type(raised.value).__name__}: {text!r}")
    assert type(raised.value) is error
    for part in holds:
        assert part in text
    assert token not in text
    assert "AIM_ENROLL_URL" in text
    assert len(server.requests) == 1, "one request, never a second"
    assert sign_ins == [], "no device sign-in after a failure"
    assert files_under(Path.home()) == before


def test_a_closed_port_raises_as_a_transport_failure_and_tries_no_other_way(monkeypatch, sign_ins, sent):
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        closed = f"http://127.0.0.1:{probe.getsockname()[1]}"
    token = platform_token()
    enrol_with(monkeypatch, closed, token)
    before = files_under(Path.home())

    with pytest.raises(ConfigurationError) as raised:
        enrol()

    text = str(raised.value)
    print(f"closed port -> {type(raised.value).__name__}: {text!r}")
    assert text.startswith(f"Could not connect to the AIM server at {closed} (ConnectionError).")
    assert "AIM_ENROLL_URL" in text and token not in text
    assert sent == [f"POST {closed}{ROUTE}"], "one attempt, never a second"
    assert sign_ins == []
    assert files_under(Path.home()) == before


def test_a_redirect_is_not_followed_so_the_token_reaches_one_address(monkeypatch, stand_in):
    elsewhere = stand_in()
    server = stand_in(lambda record: (307, {"error": "moved"}, {"Location": elsewhere.url + ROUTE}))
    token = platform_token()
    enrol_with(monkeypatch, server.url, token)

    with pytest.raises(ConfigurationError) as raised:
        enrol()

    assert "HTTP 307" in str(raised.value)
    assert len(server.requests) == 1 and elsewhere.requests == []


# (i) The address.

@pytest.mark.parametrize("address,aim_url,holds", [
    ("{server}", "http://127.0.0.1:9", "aim_url names another server than AIM_ENROLL_URL"),
    ("http://aim.example.test", None, "is not this machine"),
    ("http://aim.example.test:8080/", "http://aim.example.test:8080", "is not this machine"),
    ("https://FAKE-user:FAKE-word@aim.example.test", None, "has a user name or password"),
    ("https://aim.example.test/?next=1", None, "has a query string"),
    ("https://aim.example.test/#part", None, "has a fragment"),
    ("aim.example.test", None, "must be an http or https URL with a host"),
    ("ftp://aim.example.test", None, "must be an http or https URL with a host"),
    ("   ", None, "must be an http or https URL with a host"),
], ids=["aim_url-names-another-server", "http-not-this-machine", "http-not-this-machine-with-aim_url",
        "user-name", "query", "fragment", "no-scheme", "not-http", "blank"])
def test_an_address_the_token_must_not_go_to_is_refused_before_any_request(
        address, aim_url, holds, monkeypatch, stand_in, sent, sign_ins):
    server = stand_in()
    token = platform_token()
    enrol_with(monkeypatch, address.format(server=server.url), token)

    with pytest.raises(ConfigurationError) as refused:
        enrol(**({} if aim_url is None else {"aim_url": aim_url}))

    text = str(refused.value)
    assert holds in text and "AIM_ENROLL_URL" in text
    assert token not in text and "FAKE-" not in text
    assert server.requests == [] and sent == []
    assert sign_ins == []


# (j) The token and the key are in no output and no log line.

def test_the_token_and_the_private_key_are_in_no_output_and_no_security_log_line(
        monkeypatch, stand_in, capfd, caplog, tmp_path, keys_made):
    log_file = tmp_path / "security.log"
    monkeypatch.setenv("AIM_SECURITY_LOG_FILE", str(log_file))
    monkeypatch.setenv("AIM_DEBUG", "1")
    configure_security_logging()
    caplog.set_level("DEBUG")
    tokens = [platform_token(), platform_token(), platform_token()]
    try:
        accepts = stand_in(lambda record: (200, dict(accepted(record)[1], droppedCapabilities=["read:files"])))
        enrol_with(monkeypatch, accepts.url, tokens[0])
        enrol(tags=["nightly"])

        refuses = stand_in(lambda record: (403, {"error": "enrolment refused: " + json.loads(record["body"])["token"],
                                                 "reason": "signature"}))
        enrol_with(monkeypatch, refuses.url, tokens[1])
        with pytest.raises(AuthenticationError) as refused:
            enrol()

        echoes = stand_in(lambda record: (400, {"error": "bad token " + json.loads(record["body"])["token"]}))
        enrol_with(monkeypatch, echoes.url, tokens[2])
        with pytest.raises(ConfigurationError) as malformed:
            enrol()
    finally:
        monkeypatch.delenv("AIM_SECURITY_LOG_FILE")
        configure_security_logging()

    captured = capfd.readouterr()
    log_lines = log_file.read_text(encoding="utf-8").splitlines()
    enrolment_lines = [line for line in log_lines if "workload_enrollment" in line]
    assert sum("AGENT_REGISTERED" in line for line in enrolment_lines) == 1, log_lines
    assert sum("AGENT_REGISTRATION_FAILED" in line for line in enrolment_lines) == 2, log_lines
    everything = "\n".join([captured.out, captured.err, caplog.text, str(refused.value), str(malformed.value)]
                           + log_lines).encode("utf-8")
    assert "enrolled by the platform's token" in one_line(captured.out)
    assert len(keys_made) == 3
    for token in tokens:
        assert token.encode("ascii") not in everything
        assert token.split(".")[2].encode("ascii") not in everything
    for signing_key in keys_made:
        assert not any(form in everything for form in key_forms(signing_key))
    assert "[the token]" in str(malformed.value), "a token the server repeats is cut from the error"


# (k) Dropped capabilities and unread arguments.

def test_dropped_capabilities_and_unread_arguments_are_each_named_in_a_warning(monkeypatch, stand_in, capsys):
    server = stand_in(lambda record: (200, dict(accepted(record)[1], grantedCapabilities=["read:files"],
                                                droppedCapabilities=["write:files", "admin:all"])))
    enrol_with(monkeypatch, server.url, platform_token())

    agent = enrol(
        capabilities=["read:files", "write:files", "admin:all"],
        tags=["nightly"],
        metadata={"team": "reports"},
        repository_url="https://code.example.test/reports",
        documentation_url="https://docs.example.test/reports",
        mcp_servers=["filesystem", {"name": "search", "url": "http://127.0.0.1:1"}],
    )

    assert agent.agent_id == AGENT_ID
    body = server.bodies()[0]
    assert sorted(body) == ["agentType", "capabilities", "displayName", "name", "proof", "publicKey", "token"]
    assert body["capabilities"] == ["read:files", "write:files", "admin:all"]
    assert len(server.requests) == 1, "no request registers an MCP server"

    out = one_line(capsys.readouterr().out)
    assert out.count("Warning:") == 2
    assert ("Warning: The enrolment rule does not list these capabilities, so the agent does not hold them: "
            "write:files, admin:all") in out
    assert ("Warning: Enrolment by the platform's token reads none of these arguments, so they were not "
            "applied: tags, metadata, repository_url, documentation_url, mcp_servers") in out
