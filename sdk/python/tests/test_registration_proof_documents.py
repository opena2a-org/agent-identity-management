"""
The documents name the registrations that send a possession proof, and no other.

The SDK registers an agent by five senders. Three post to POST /api/v1/agents
and send the proof: secure() and register_agent() after a sign-in, the same two
with an API key, and AIMClient.create_new_agent(). Two use routes that read no
such proof: `aim-sdk init` exchanges a bootstrap token, and its agent stays
pending; secure() with AIM_ENROLL_URL enrols by a platform's token, by that
route's own rule.

So the sentence that says an agent is verified at registration because it
proves it holds its key names the calls it holds for. A sentence about "an
agent registered with the SDK" would say it of `aim-sdk init` too.
"""

import ast
import base64
import json
import re
import subprocess
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest
from nacl.signing import SigningKey

import aim_sdk
from aim_sdk import cli

REPO_ROOT = Path(__file__).resolve().parent.parent.parent.parent
SDK_SOURCE = Path(aim_sdk.__file__).resolve().parent

CHALLENGE_ROUTE = "/api/v1/agents/registration-challenges"
ORGANIZATION_ROUTE = "/api/v1/a2a/security/settings"
EXCHANGE_ROUTE = "/api/v1/onboarding/bootstrap-tokens/exchange"

# The routes a registration is posted to, and whether the sender of each
# function sends the proof. A sender added to the SDK is added here, and the
# documents' sentence is read again against it.
REGISTRATION_ROUTES = ("/api/v1/agents", EXCHANGE_ROUTE, "/api/v1/workload/enroll")
SENDS_THE_PROOF = {
    "client.py:create_new_agent": True,
    "client.py:_register_via_oauth": True,
    "client.py:_register_via_api_key": True,
    "cli.py:exchange_bootstrap_token": False,
    "client.py:_register_via_enrolment": False,
}
PROOF_CALLS = ("possession_proof", "_attach_possession_proof")

# The documents that say when an agent is verified at registration.
DOCUMENTS = ["README.md", "sdk/python/README.md", "sdk/python/docs/README.md"]
# The calls whose registration sends the proof, as a document names them.
NAMED_CALLS = ["`secure()`", "`register_agent()`", "`AIMClient.create_new_agent()`"]
# Pages that record what a release or a design said when it was written.
RECORDS = re.compile(r"(^|/)CHANGELOG\.md$|^docs/(releases|design)/|^apps/backend/")


# --- what the SDK sends -------------------------------------------------------


def registration_senders():
    """Each outermost function of the SDK that names a registration route in a
    string it sends, with whether its body calls the proof."""
    found = {}
    for path in sorted(SDK_SOURCE.rglob("*.py")):
        tree = ast.parse(path.read_text(encoding="utf-8"))
        outermost = [node for node in tree.body if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef))]
        for holder in tree.body:
            if isinstance(holder, ast.ClassDef):
                outermost += [n for n in holder.body if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef))]
        for function in outermost:
            docstring = ast.get_docstring(function, clean=False)
            texts = [
                node.value for node in ast.walk(function)
                if isinstance(node, ast.Constant) and isinstance(node.value, str) and node.value != docstring
            ]
            if not any(text.endswith(route) for text in texts for route in REGISTRATION_ROUTES):
                continue
            names = {node.id for node in ast.walk(function) if isinstance(node, ast.Name)}
            found[f"{path.name}:{function.name}"] = any(call in names for call in PROOF_CALLS)
    return found


def test_the_registrations_that_send_the_proof_are_the_three_the_documents_name():
    assert registration_senders() == SENDS_THE_PROOF


class OffersTheChallenge:
    """A server on 127.0.0.1 that offers the challenge route and the bootstrap
    token exchange, and records each request."""

    def __init__(self):
        self.requests = []
        server = self

        class Handler(BaseHTTPRequestHandler):
            def _serve(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length)) if length else None
                server.requests.append({"method": self.command, "path": self.path, "body": body})
                if self.path == CHALLENGE_ROUTE:
                    status, payload = 201, {
                        "challengeId": "0b6f2a1e-3c55-4d0a-9d0e-8a5f1c2b3d4e",
                        "challenge": base64.b64encode(bytes(range(32))).decode("ascii"),
                    }
                elif self.path == ORGANIZATION_ROUTE:
                    status, payload = 200, {"organizationId": "7c9e6679-7425-40de-944b-e07fc1f90ae7"}
                elif self.path == EXCHANGE_ROUTE:
                    status, payload = 201, {
                        "agentId": "550e8400-e29b-41d4-a716-446655440000",
                        "name": body["name"],
                        "publicKey": body["publicKey"],
                        "status": "pending",
                    }
                else:
                    status, payload = 404, {"error": "no such route"}
                data = json.dumps(payload).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            do_GET = do_POST = _serve

            def log_message(self, *args):
                pass

        self.httpd = HTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.httpd.server_port}"
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(5)


def test_aim_sdk_init_asks_for_no_challenge_and_sends_no_proof(monkeypatch):
    """Against a server that offers the challenge, `aim-sdk init` sends its one
    request, the exchange, with the public key and nothing that proves the key
    is held: the exchange reads no proof, and the agent it answers is pending."""
    monkeypatch.setenv("NO_PROXY", "127.0.0.1,localhost")
    monkeypatch.setenv("no_proxy", "127.0.0.1,localhost")
    public_key = base64.b64encode(SigningKey.generate().verify_key.encode()).decode("ascii")
    server = OffersTheChallenge()
    try:
        answer = cli.exchange_bootstrap_token(server.url, "aim_ob_" + "not_real", "my-first-agent", public_key)
    finally:
        server.close()

    assert answer["status"] == "pending"
    assert [(r["method"], r["path"]) for r in server.requests] == [("POST", EXCHANGE_ROUTE)]
    assert server.requests[0]["body"] == {"name": "my-first-agent", "agentType": "custom", "publicKey": public_key}


# --- what the documents say ---------------------------------------------------


def sentences(text):
    """The sentences of a page's paragraphs, split after '.', '!' or '?' and a space."""
    paragraphs = [" ".join(block.split()) for block in re.split(r"\n\s*\n", text)]
    return [s for paragraph in paragraphs for s in re.split(r"(?<=[.!?])\s+", paragraph)]


def proof_sentences(text):
    """The sentences that say an agent is verified at registration on its proof."""
    return [s for s in sentences(text) if "verified at registration" in s and "holds its key" in s]


def pages():
    """Every Markdown page of the repository that is not a record of a release or a design."""
    listed = subprocess.run(
        ["git", "ls-files", "-z", "--", "*.md", "*.mdx"], cwd=REPO_ROOT, capture_output=True, check=True
    ).stdout.decode("utf-8").split("\0")
    return [name for name in listed if name and not RECORDS.search(name) and (REPO_ROOT / name).is_file()]


def read(name):
    return (REPO_ROOT / name).read_text(encoding="utf-8")


def test_the_sentence_is_in_the_three_documents_and_on_no_other_page():
    holding = sorted(name for name in pages() if proof_sentences(read(name)))
    assert holding == sorted(DOCUMENTS)


@pytest.mark.parametrize("name", DOCUMENTS)
def test_the_sentence_names_the_calls_that_send_the_proof(name):
    """One sentence, about the three calls, with the credentials they register
    by: secure() enrols by a platform's token when it has neither, and that
    registration sends no such proof."""
    said = proof_sentences(read(name))
    assert len(said) == 1, f"{name}: one sentence says when an agent is verified at registration: {said!r}"
    sentence = said[0]
    for call in NAMED_CALLS:
        assert call in sentence, f"{name}: the sentence must name {call}: {sentence!r}"
    named = set(re.findall(r"`[^`]*\(\)`", sentence))
    assert named == set(NAMED_CALLS), f"{name}: the sentence names a call that sends no proof: {sorted(named)}"
    assert "after a sign-in or with an API key" in sentence, f"{name}: {sentence!r}"
    assert "the SDK built from this repository" in sentence, f"{name}: {sentence!r}"
    assert "against a server that offers the registration challenge" in sentence.lower(), f"{name}: {sentence!r}"
    assert "is verified at registration in monitoring mode" in sentence, f"{name}: {sentence!r}"
    assert "stays pending in strict mode" in sentence, f"{name}: {sentence!r}"


@pytest.mark.parametrize("name", DOCUMENTS)
def test_the_sentence_is_not_about_every_agent_the_sdk_registers(name):
    """`aim-sdk init` registers an agent with the SDK too, and that agent stays pending."""
    for sentence in proof_sentences(read(name)):
        assert not re.search(r"registered with the SDK\b", sentence), (
            f"{name}: the sentence holds for the calls it names, not for every agent the SDK registers: {sentence!r}"
        )


@pytest.mark.parametrize("name", DOCUMENTS)
def test_a_document_that_offers_aim_sdk_init_says_its_agent_stays_pending(name):
    """A page that offers `aim-sdk init` says, in the same sentence, that the
    agent it registers sends no proof and stays pending. A page that does not
    offer it says nothing of it."""
    text = read(name)
    sentence = proof_sentences(text)[0]
    offers_init = "aim-sdk init" in text.replace(sentence, "")
    says = "registered with `aim-sdk init` sends no proof and stays pending" in sentence
    assert says == offers_init, f"{name}: offers aim-sdk init: {offers_init}; the sentence: {sentence!r}"
