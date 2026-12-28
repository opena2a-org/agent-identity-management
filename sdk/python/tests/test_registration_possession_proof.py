"""
A registration proves that the agent holds the key it registers.

A server that offers POST /api/v1/agents/registration-challenges answers a
challenge id and a 32-byte challenge in base64. The SDK signs, with the new
agent's private key, the bytes

    "aim-agent-registration-v1\\n" + organizationId + "\\n" + challengeId + "\\n" + challenge + "\\n" + publicKey

and sends possessionProof {challengeId, signature} with POST /api/v1/agents.
A server without the route answers 404 and the registration is the one of
before, with no proof.

The server is a listener on 127.0.0.1 that records every request it gets, so
the bodies and headers checked here are the ones that crossed the socket. The
signed bytes are pinned by the backend's fixed vector
(TestTheSignedBytesOfAPossessionProofAreAFixedVector), which the SDK's signing
code reproduces here.
"""

import base64
import json
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import MagicMock

import pytest
import requests
from nacl.exceptions import BadSignatureError
from nacl.signing import SigningKey, VerifyKey

from aim_sdk import AIMClient, client, secure
from aim_sdk.exceptions import VerificationError
from aim_sdk.registration_proof import (
    PROOF_REQUEST_TIMEOUT_SECONDS,
    possession_proof,
    registration_proof_message,
    sign_registration_proof,
)

NAME = "proof-agent"
AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
ORGANIZATION_ID = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
CHALLENGE_ID = "0b6f2a1e-3c55-4d0a-9d0e-8a5f1c2b3d4e"
CHALLENGE = base64.b64encode(bytes(range(100, 132))).decode("ascii")
API_KEY = "aim_live_" + "not_real"

CHALLENGE_ROUTE = "/api/v1/agents/registration-challenges"
ORGANIZATION_ROUTE = "/api/v1/a2a/security/settings"
AGENTS_ROUTE = "/api/v1/agents"

BACKEND_VECTOR_TEST = (
    Path(__file__).resolve().parent.parent.parent.parent
    / "apps" / "backend" / "internal" / "application" / "agent_registration_verification_test.go"
)

# The backend's fixed vector.
VECTOR_ORGANIZATION_ID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
VECTOR_CHALLENGE_ID = "5d6e7f80-9a1b-4c2d-8e3f-4a5b6c7d8e9f"
VECTOR_CHALLENGE = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
VECTOR_PUBLIC_KEY = "Kay64UG8yvCyLhqU000LxzYeUm0L/hLIl5S8kyKWbdc="
VECTOR_SIGNATURE = "THHeUErKz6CNEl6UcxnlSUgcnvZ9d9tmanZO1IFZ9kr/lgRfCG1x29CmIxTYpw/JRFTUIwffrlauzMIfllFZCQ=="


def pinned_bytes(organization_id, challenge_id, challenge, public_key):
    """The signed bytes, written out here and not taken from the SDK."""
    return (
        b"aim-agent-registration-v1\n"
        + organization_id.encode("ascii") + b"\n"
        + challenge_id.encode("ascii") + b"\n"
        + challenge.encode("ascii") + b"\n"
        + public_key.encode("ascii")
    )


def verifies(body, organization_id=ORGANIZATION_ID, challenge_id=CHALLENGE_ID, challenge=CHALLENGE):
    """Whether the body's proof is the agent's signature over the pinned bytes,
    checked against the public key of the same body, as the server checks it."""
    proof = body["possessionProof"]
    assert set(proof) == {"challengeId", "signature"}
    assert proof["challengeId"] == challenge_id
    signature = base64.b64decode(proof["signature"], validate=True)
    assert len(signature) == 64
    key = VerifyKey(base64.b64decode(body["publicKey"], validate=True))
    try:
        key.verify(pinned_bytes(organization_id, challenge_id, challenge, body["publicKey"]), signature)
    except BadSignatureError:
        return False
    return True


def offers_the_route(record):
    """Answer as a server that offers the challenge route does."""
    path = record["path"]
    if record["method"] == "POST" and path == CHALLENGE_ROUTE:
        return 201, {"challengeId": CHALLENGE_ID, "challenge": CHALLENGE, "expiresAt": "2099-01-01T00:05:00Z"}
    if record["method"] == "GET" and path == ORGANIZATION_ROUTE:
        return 200, {"organizationId": ORGANIZATION_ID, "enforcementMode": "monitor"}
    if record["method"] == "POST" and path == AGENTS_ROUTE:
        body = json.loads(record["body"])
        return 201, {"id": AGENT_ID, "name": body["name"], "publicKey": body["publicKey"], "status": "verified"}
    return 404, {"error": "no such route"}


def without_the_route(record):
    """Answer as a server from before the challenge route does: 404 there."""
    if record["path"] == CHALLENGE_ROUTE:
        return 404, {"error": "Cannot POST " + CHALLENGE_ROUTE}
    return offers_the_route(record)


class StandIn:
    """A server on 127.0.0.1 that records each request and answers by `answer`."""

    def __init__(self, answer):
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

            do_GET = do_POST = _serve

            def log_message(self, *args):
                pass

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        self.thread = threading.Thread(target=self.httpd.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        self.thread.start()

    def sent(self):
        return [f"{record['method']} {record['path']}" for record in self.requests]

    def registration(self):
        """The body of the one registration the server got."""
        found = [r for r in self.requests if r["method"] == "POST" and r["path"] == AGENTS_ROUTE]
        assert len(found) == 1, self.sent()
        return json.loads(found[0]["body"])

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(5)


@pytest.fixture
def stand_in():
    started = []

    def start(answer):
        started.append(StandIn(answer))
        return started[-1]

    yield start
    for server in started:
        server.close()


@pytest.fixture(autouse=True)
def quiet_registration(monkeypatch):
    """This machine is reached directly, and a registration writes and prints nothing."""
    monkeypatch.setenv("NO_PROXY", "127.0.0.1,localhost")
    monkeypatch.setenv("no_proxy", "127.0.0.1,localhost")
    monkeypatch.setattr(client, "_save_credentials", MagicMock())
    monkeypatch.setattr(client, "_print_registration_success", MagicMock())
    monkeypatch.setattr(client, "security_logger", MagicMock())


def register_by_api_key(url):
    return client._register_via_api_key(
        name=NAME,
        aim_url=url,
        api_key=API_KEY,
        registration_data={"name": NAME, "displayName": NAME, "description": "d", "agentType": "ai_agent"},
        sdk_token_id=None,
        mcp_server_names=[],
        mcp_full_definitions=[],
    )


def access_token(**claims):
    """A bearer token in the form the server issues, built from parts and signed by nothing."""
    def part(value):
        return base64.urlsafe_b64encode(json.dumps(value).encode("utf-8")).rstrip(b"=").decode("ascii")

    return ".".join([part({"alg": "HS256", "typ": "JWT"}), part(claims), part("not a signature")])


def register_by_sign_in(url, token, monkeypatch):
    manager = MagicMock()
    manager.get_access_token.return_value = token
    manager.credentials = {}
    monkeypatch.setattr(client, "OAuthTokenManager", MagicMock(return_value=manager))
    return client._register_via_oauth(
        name=NAME,
        aim_url=url,
        sdk_creds={},
        registration_data={"name": NAME, "displayName": NAME, "description": "d", "agentType": "ai_agent"},
        sdk_token_id=None,
        mcp_server_names=[],
        mcp_full_definitions=[],
    )


def create_by_client(url):
    creator = AIMClient(agent_id="creator", aim_url=url, api_key=API_KEY, auto_retry=False)
    return creator.create_new_agent(name=NAME, description="d")


# Every way the SDK registers an agent with POST /api/v1/agents. Each asks the
# organization route too: the sign-in's token names no organization. `aim-sdk
# init` and enrolment by a platform's token use other routes and send no proof
# (tests/test_registration_proof_documents.py).
REGISTRATIONS = {
    "api key": lambda url, monkeypatch: register_by_api_key(url),
    "sign-in": lambda url, monkeypatch: register_by_sign_in(url, access_token(user_id="u-1"), monkeypatch),
    "create_new_agent": lambda url, monkeypatch: create_by_client(url),
}

# What each route of the proof answers on a server that offers the challenge.
PROOF_ROUTE_ANSWERS = {
    CHALLENGE_ROUTE: {"challengeId": CHALLENGE_ID, "challenge": CHALLENGE},
    ORGANIZATION_ROUTE: {"organizationId": ORGANIZATION_ID},
}


# --- the signed bytes ---------------------------------------------------------


def test_the_backends_fixed_vector_verifies_with_the_sdks_signing_code():
    signing_key = SigningKey(bytes(range(0x20, 0x40)))
    public_key = base64.b64encode(bytes(signing_key.verify_key)).decode("ascii")
    assert public_key == VECTOR_PUBLIC_KEY
    assert base64.b64encode(bytes(range(32))).decode("ascii") == VECTOR_CHALLENGE

    message = registration_proof_message(VECTOR_ORGANIZATION_ID, VECTOR_CHALLENGE_ID, VECTOR_CHALLENGE, public_key)
    assert message == (
        b"aim-agent-registration-v1\n"
        b"0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d\n"
        b"5d6e7f80-9a1b-4c2d-8e3f-4a5b6c7d8e9f\n"
        b"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=\n"
        b"Kay64UG8yvCyLhqU000LxzYeUm0L/hLIl5S8kyKWbdc="
    )

    signature = sign_registration_proof(
        signing_key, VECTOR_ORGANIZATION_ID, VECTOR_CHALLENGE_ID, VECTOR_CHALLENGE, public_key
    )
    assert signature == VECTOR_SIGNATURE
    signing_key.verify_key.verify(message, base64.b64decode(VECTOR_SIGNATURE))


def test_the_vector_here_is_the_one_the_backends_test_pins():
    if not BACKEND_VECTOR_TEST.is_file():
        pytest.skip("the backend's sources are not beside the SDK")
    backend = BACKEND_VECTOR_TEST.read_text(encoding="utf-8")
    start = backend.index("func TestTheSignedBytesOfAPossessionProofAreAFixedVector")
    vector = backend[start:backend.index("\n}\n", start)]
    for value in (VECTOR_ORGANIZATION_ID, VECTOR_CHALLENGE_ID, VECTOR_CHALLENGE, VECTOR_PUBLIC_KEY, VECTOR_SIGNATURE):
        assert f'"{value}' in vector, f"the backend's fixed vector no longer holds {value}"
    assert '"aim-agent-registration-v1\\n"' in vector


# --- a server that offers the route -------------------------------------------


def test_an_api_key_registration_sends_a_proof_that_verifies_with_the_agents_key(stand_in):
    server = stand_in(offers_the_route)

    registered = register_by_api_key(server.url)

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}", f"GET {ORGANIZATION_ROUTE}", f"POST {AGENTS_ROUTE}"]
    body = server.registration()
    assert verifies(body)
    assert registered.public_key == body["publicKey"], "the key proven is the key the client holds"
    for record in server.requests:
        assert record["headers"]["x-api-key"] == API_KEY
    assert server.requests[0]["body"] == b"", "the challenge is asked for with no body"


def test_the_public_secure_call_registers_the_agent_and_returns_its_client(stand_in):
    server = stand_in(offers_the_route)

    registered = secure(NAME, aim_url=server.url, api_key=API_KEY, capabilities=["db:read"],
                        auto_detect=False, auto_hooks=False, force_new=True)

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}", f"GET {ORGANIZATION_ROUTE}", f"POST {AGENTS_ROUTE}"]
    body = server.registration()
    assert body["name"] == NAME
    assert body["capabilities"] == ["db:read"]
    assert verifies(body)
    assert registered.public_key == body["publicKey"]
    assert registered.agent_id == AGENT_ID


def test_a_signed_in_registration_signs_for_the_organization_of_its_token(stand_in, monkeypatch):
    server = stand_in(offers_the_route)
    token = access_token(user_id="u-1", organization_id=ORGANIZATION_ID)

    register_by_sign_in(server.url, token, monkeypatch)

    assert server.sent() == [
        f"GET /api/v1/sdk-api/agents/{NAME}", f"POST {CHALLENGE_ROUTE}", f"POST {AGENTS_ROUTE}",
    ], "the token names the organization, so the server is not asked for it"
    assert verifies(server.registration())
    assert server.requests[1]["headers"]["authorization"] == f"Bearer {token}"


def test_a_token_that_names_no_organization_asks_the_server_for_it(stand_in, monkeypatch):
    server = stand_in(offers_the_route)

    register_by_sign_in(server.url, access_token(user_id="u-1"), monkeypatch)

    assert f"GET {ORGANIZATION_ROUTE}" in server.sent()
    assert verifies(server.registration())


def test_create_new_agent_sends_a_proof_that_verifies_with_the_new_agents_key(stand_in):
    server = stand_in(offers_the_route)
    creator = AIMClient(agent_id="creator", aim_url=server.url, api_key=API_KEY, auto_retry=False)

    created = creator.create_new_agent(name=NAME, description="d")

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}", f"GET {ORGANIZATION_ROUTE}", f"POST {AGENTS_ROUTE}"]
    body = server.registration()
    assert verifies(body)
    assert created["public_key"] == body["publicKey"]


def test_the_proof_is_over_the_text_the_server_answered_and_no_other(stand_in):
    """A proof for another organization, challenge id or challenge does not verify."""
    server = stand_in(offers_the_route)
    register_by_api_key(server.url)
    body = server.registration()

    assert verifies(body)
    assert not verifies(body, organization_id=str(uuid.uuid4()))
    assert not verifies(body, challenge=base64.b64encode(bytes(32)).decode("ascii"))
    other = dict(body, possessionProof=dict(body["possessionProof"], challengeId=str(uuid.uuid4())))
    assert not verifies(other, challenge_id=other["possessionProof"]["challengeId"])


# --- a server without the route -----------------------------------------------


def test_against_a_server_without_the_route_an_api_key_registration_goes_through_with_no_proof(stand_in):
    server = stand_in(without_the_route)

    registered = register_by_api_key(server.url)

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}", f"POST {AGENTS_ROUTE}"]
    body = server.registration()
    assert "possessionProof" not in body
    assert set(body) == {"name", "displayName", "description", "agentType", "publicKey"}, "the body of before"
    assert registered.agent_id == AGENT_ID
    assert registered.public_key == body["publicKey"]


def test_against_a_server_without_the_route_a_signed_in_registration_goes_through_with_no_proof(
    stand_in, monkeypatch
):
    server = stand_in(without_the_route)

    registered = register_by_sign_in(
        server.url, access_token(user_id="u-1", organization_id=ORGANIZATION_ID), monkeypatch
    )

    assert server.sent() == [
        f"GET /api/v1/sdk-api/agents/{NAME}", f"POST {CHALLENGE_ROUTE}", f"POST {AGENTS_ROUTE}",
    ]
    assert "possessionProof" not in server.registration()
    assert registered.agent_id == AGENT_ID


def test_against_a_server_without_the_route_create_new_agent_goes_through_with_no_proof(stand_in):
    server = stand_in(without_the_route)
    creator = AIMClient(agent_id="creator", aim_url=server.url, api_key=API_KEY, auto_retry=False)

    created = creator.create_new_agent(name=NAME, description="d")

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}", f"POST {AGENTS_ROUTE}"]
    assert "possessionProof" not in server.registration()
    assert created["agent_id"] == AGENT_ID


# --- an answer that is not the route's ----------------------------------------


def challenge_route_answers(status, payload, headers=None):
    def answer(record):
        if record["path"] == CHALLENGE_ROUTE:
            return status, payload, headers or {}
        return offers_the_route(record)

    return answer


@pytest.mark.parametrize("status, payload", [
    (500, {"error": "internal"}),
    (401, {"error": "Authentication required"}),
    (201, {"challengeId": "not-a-uuid", "challenge": CHALLENGE}),
    (201, {"challengeId": CHALLENGE_ID, "challenge": base64.b64encode(b"short").decode("ascii")}),
    (201, {"challengeId": CHALLENGE_ID, "challenge": "not base64!"}),
    (201, {"challengeId": CHALLENGE_ID}),
    (201, ["a list"]),
    (201, {"id": AGENT_ID, "name": NAME}),
], ids=["500", "401", "id not a uuid", "challenge not 32 bytes", "challenge not base64", "no challenge",
        "a list", "another route's answer"])
def test_an_answer_that_is_not_a_challenge_leaves_the_registration_without_a_proof(stand_in, status, payload):
    server = stand_in(challenge_route_answers(status, payload))

    register_by_api_key(server.url)

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}", f"POST {AGENTS_ROUTE}"]
    assert "possessionProof" not in server.registration()


def test_a_redirect_from_the_challenge_route_is_not_followed(stand_in):
    elsewhere = stand_in(offers_the_route)
    server = stand_in(challenge_route_answers(307, {}, {"Location": elsewhere.url + CHALLENGE_ROUTE}))

    register_by_api_key(server.url)

    assert elsewhere.requests == [], "the API key went to the address it was given for, only"
    assert "possessionProof" not in server.registration()


@pytest.mark.parametrize("status", [301, 302, 303, 307, 308])
@pytest.mark.parametrize("route", [CHALLENGE_ROUTE, ORGANIZATION_ROUTE], ids=["challenge", "organization"])
@pytest.mark.parametrize("register", list(REGISTRATIONS))
def test_no_registration_follows_a_redirect_from_a_request_of_the_proof(stand_in, monkeypatch, register, route, status):
    """The redirect carries the body the route would answer, and is still no answer."""
    elsewhere = stand_in(offers_the_route)

    def answer(record):
        if record["path"] == route:
            return status, PROOF_ROUTE_ANSWERS[route], {"Location": elsewhere.url + route}
        return offers_the_route(record)

    server = stand_in(answer)

    REGISTRATIONS[register](server.url, monkeypatch)

    assert elsewhere.requests == [], "the credentials went to the address they were given for, only"
    assert "possessionProof" not in server.registration()


@pytest.mark.parametrize("register", list(REGISTRATIONS))
def test_each_request_of_the_proof_is_sent_with_no_redirect_and_the_proofs_timeout(stand_in, monkeypatch, register):
    """Read where every request of the SDK meets the HTTP library."""
    server = stand_in(offers_the_route)
    sent = []
    send = requests.Session.request

    def recorded(self, method, url, **options):
        sent.append((method.upper(), url[len(server.url):], options.get("allow_redirects"), options.get("timeout")))
        return send(self, method, url, **options)

    monkeypatch.setattr(requests.Session, "request", recorded)

    REGISTRATIONS[register](server.url, monkeypatch)

    assert [request for request in sent if request[1] in PROOF_ROUTE_ANSWERS] == [
        ("POST", CHALLENGE_ROUTE, False, PROOF_REQUEST_TIMEOUT_SECONDS),
        ("GET", ORGANIZATION_ROUTE, False, PROOF_REQUEST_TIMEOUT_SECONDS),
    ]
    assert verifies(server.registration())


def test_the_proof_names_no_redirect_and_its_timeout_to_whatever_sends_its_requests():
    """The two are set where the proof is made, so no sender of its requests sets them."""
    asked = []

    def ask(method, path, **options):
        asked.append((method, path, options))
        return PROOF_ROUTE_ANSWERS[path]

    assert possession_proof(SigningKey.generate(), "key", ask) is not None

    options = {"timeout": PROOF_REQUEST_TIMEOUT_SECONDS, "allow_redirects": False}
    assert asked == [("POST", CHALLENGE_ROUTE, options), ("GET", ORGANIZATION_ROUTE, options)]


@pytest.mark.parametrize("status", [301, 302, 303, 307, 308])
def test_a_client_request_told_not_to_follow_a_redirect_raises_and_sends_nothing_more(stand_in, status):
    elsewhere = stand_in(offers_the_route)

    def answer(record):
        return status, {"id": AGENT_ID}, {"Location": elsewhere.url + record["path"]}

    server = stand_in(answer)
    creator = AIMClient(agent_id="creator", aim_url=server.url, api_key=API_KEY)

    with pytest.raises(VerificationError, match=f"redirect \\({status}\\)"):
        creator._make_request(method="POST", endpoint=CHALLENGE_ROUTE, allow_redirects=False)

    assert server.sent() == [f"POST {CHALLENGE_ROUTE}"]
    assert elsewhere.requests == []


def test_a_server_that_does_not_name_the_organization_gets_no_proof(stand_in):
    def answer(record):
        if record["path"] == ORGANIZATION_ROUTE:
            return 200, {"enforcementMode": "monitor"}
        return offers_the_route(record)

    server = stand_in(answer)

    register_by_api_key(server.url)

    assert "possessionProof" not in server.registration()


def test_a_request_that_fails_gives_no_proof_and_no_error():
    def refused(method, path, **options):
        raise ConnectionError("refused")

    assert possession_proof(SigningKey.generate(), "key", refused) is None


def test_the_ids_are_signed_in_the_text_form_the_server_uses():
    """Lowercase hyphenated UUID text, whatever case the answers came in."""
    signing_key = SigningKey.generate()
    public_key = base64.b64encode(bytes(signing_key.verify_key)).decode("ascii")
    answers = {
        CHALLENGE_ROUTE: {"challengeId": CHALLENGE_ID.upper(), "challenge": CHALLENGE},
        ORGANIZATION_ROUTE: {"organizationId": ORGANIZATION_ID.upper()},
    }

    proof = possession_proof(signing_key, public_key, lambda method, path, **options: answers[path])

    assert proof["challengeId"] == CHALLENGE_ID
    assert verifies({"publicKey": public_key, "possessionProof": proof})
