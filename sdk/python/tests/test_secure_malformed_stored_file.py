"""
What secure() does when a file it reads under ~/.aim is malformed.

secure() should either succeed without using the damaged content, or raise one
of the SDK's own exceptions (aim_sdk.exceptions) whose message names the path
of the damaged file. SITUATIONS lists the files and what else is stored when
secure() reads each one, and every state of the file runs through secure().

GAPS lists each situation and state that falls short today, with the exception
seen, or USED when secure() succeeds and the damaged content is in a request it
sent, in the client it returned or in another stored file. A pair that is not
in GAPS has to meet the contract, and a listed gap has to be seen exactly as
listed, so a fix to the SDK removes its entry here.

The server is a stand-in that answers inside this process. Not covered: the
lock file next to the sign-in, which is opened but not read;
attestation_cache.json, which later calls read and secure() does not; and the
search for a sign-in around the working directory, which the isolated_home
fixture turns off for every test.
"""
import base64
import json
import re
import sys
import uuid
from pathlib import Path
from typing import Any, Callable, Dict, NamedTuple, Optional

import pytest
import responses
from nacl.signing import SigningKey

from aim_sdk import oauth, secure, secure_storage
from aim_sdk.exceptions import AIMError

from .test_cli_malformed_stored_file import SERVER, STATES

AIM_URL = "http://aim.test"
NAME = "my-agent"
SAVED_ID = "11111111-2222-4333-8444-555555555555"
REGISTERED_ID = "66666666-7777-4888-9999-000000000000"
_KEY = SigningKey(bytes(range(32)))
WRONG = 90210  # the value of a key that holds the wrong type

# --- The sound content of each kind of file ----------------------------------

# The file under test holds SIGN_IN; a sound sign-in next to it is OTHER_SIGN_IN,
# so that a value in a request tells which of the two files it came from.
SIGN_IN = {"aimUrl": AIM_URL, "refreshToken": "made-up-refresh", "accessToken": "made-up-access",
           "sdkTokenId": "made-up-token-id"}
OTHER_SIGN_IN = {"aimUrl": AIM_URL, "refreshToken": "other-refresh", "accessToken": "other-access",
                 "sdkTokenId": "other-token-id"}
AGENT = {
    "agent_id": SAVED_ID,
    "public_key": base64.b64encode(bytes(_KEY.verify_key)).decode("ascii"),
    "private_key": base64.b64encode(bytes(_KEY) + bytes(_KEY.verify_key)).decode("ascii"),
    "aim_url": AIM_URL,
}
CAPABILITIES = {"capabilities": ["reports:read"]}

# --- The malformed states of each kind of file -------------------------------


def _without(content, key):
    return json.dumps({k: v for k, v in content.items() if k != key})


def _states(content):
    """The file's text by state: not JSON, a list, each key missing, each key a number."""
    text = json.dumps(content)
    return {
        "not JSON": text[:len(text) // 2],
        "a list": json.dumps(list(content)),
        **{f"no {key}": _without(content, key) for key in content},
        **{f"{key} is a number": json.dumps({**content, key: WRONG}) for key in content},
    }


# The states the aim-sdk commands are run against, and the two keys secure()
# cannot do without.
SIGN_IN_STATES = {
    **{state: text.replace(SERVER, AIM_URL) for state, text in STATES.items()},
    "no aimUrl": _without(SIGN_IN, "aimUrl"),
    "no refreshToken": _without(SIGN_IN, "refreshToken"),
}
AGENT_STATES = _states(AGENT)
NESTED_AGENT_STATES = {
    state: text if state in ("not JSON", "a list") else json.dumps({NAME: json.loads(text)})
    for state, text in AGENT_STATES.items()
}
# With force_new secure() takes the id and the address from the server.
FORCE_NEW_STATES = {state: text for state, text in AGENT_STATES.items()
                    if state not in ("no agent_id", "no aim_url")}
CAPABILITIES_STATES = {
    **_states(CAPABILITIES),
    "capabilities holds a number": json.dumps({"capabilities": [WRONG]}),
    "capabilities holds a list": json.dumps({"capabilities": [[WRONG]]}),
}

# --- The files, and when secure() reads them ---------------------------------


class Situation(NamedTuple):
    file: str  # the file under test, under ~/.aim
    sound: Dict[str, Any]
    states: Dict[str, str]
    beside: Dict[str, Dict[str, Any]] = {}  # sound files stored next to it
    arguments: Dict[str, Any] = {}
    on_the_server: bool = False  # whether the server already has an agent of this name


_SIGN_IN_FILE = "sdk_credentials.json"
_AGENT_FILE = f"agents/{NAME}.json"

SITUATIONS = {
    "sign-in, new agent": Situation(_SIGN_IN_FILE, SIGN_IN, SIGN_IN_STATES),
    "sign-in, saved agent": Situation(
        _SIGN_IN_FILE, SIGN_IN, SIGN_IN_STATES, beside={_AGENT_FILE: AGENT}),
    "legacy sign-in": Situation("credentials.json", SIGN_IN, SIGN_IN_STATES),
    "legacy agent": Situation("credentials.json", {NAME: AGENT}, NESTED_AGENT_STATES),
    "legacy agent, flat": Situation(
        "credentials.json", {"name": NAME, **AGENT}, _states({"name": NAME, **AGENT})),
    "agent": Situation(_AGENT_FILE, AGENT, AGENT_STATES),
    "agent, force_new": Situation(
        _AGENT_FILE, AGENT, FORCE_NEW_STATES, beside={_SIGN_IN_FILE: OTHER_SIGN_IN},
        arguments={"force_new": True}, on_the_server=True),
    "capabilities": Situation(
        "capabilities.json", CAPABILITIES, CAPABILITIES_STATES, beside={_SIGN_IN_FILE: OTHER_SIGN_IN}),
    # Left by an SDK version that stored the sign-in encrypted; read once and
    # copied into sdk_credentials.json.
    "encrypted sign-in": Situation(
        "sdk_credentials.encrypted", SIGN_IN, SIGN_IN_STATES, beside={_SIGN_IN_FILE: OTHER_SIGN_IN}),
    "encrypted sign-in, validation copy": Situation(
        "temp_validation_creds.encrypted", SIGN_IN, SIGN_IN_STATES,
        beside={_SIGN_IN_FILE: OTHER_SIGN_IN, _AGENT_FILE: AGENT}),
    "encrypted sign-in, agent copy": Situation(
        f"temp_{NAME}_creds.encrypted", SIGN_IN, SIGN_IN_STATES,
        beside={_AGENT_FILE: {**AGENT, "access_token": "agent-access"}}),
}
CASES = [(situation, state) for situation, s in SITUATIONS.items() for state in s.states]

# --- The gaps ----------------------------------------------------------------

# An exception of the SDK is listed with the first line of its message, and a
# bare built-in one by its name, since Python words its message.
USED = "no exception: the damaged content is used"
_NO_SIGN_IN = "ConfigurationError: No authentication credentials found."
_NO_ADDRESS = "ConfigurationError: aim_url not found in SDK credentials"
_TOKEN_FAILED = "ConfigurationError: Cannot register new agent 'my-agent': OAuth access token failed."
_KEYS_DIFFER = "ConfigurationError: Key validation failed: Public key does not match private key"
_KEY_FORMAT = ("ConfigurationError: Invalid private key format: argument should be a bytes-like object "
               "or ASCII string, not 'int'")
_ADDRESS_FORMAT = ("ConfigurationError: aim_url must be an http or https URL with a host, "
                   "e.g. https://aim.example.com -- got 90210")

GAPS = {
    # sdk_credentials.json
    ("sign-in, new agent", "not JSON"): _NO_SIGN_IN,
    ("sign-in, new agent", "a list"): _NO_SIGN_IN,
    ("sign-in, new agent", "address is a number"): _TOKEN_FAILED,
    ("sign-in, new agent", "tokens are numbers"): _TOKEN_FAILED,
    ("sign-in, new agent", "token id is a number"): _NO_SIGN_IN,
    ("sign-in, new agent", "no aimUrl"): _NO_ADDRESS,
    ("sign-in, new agent", "no refreshToken"): _NO_SIGN_IN,

    # sdk_credentials.json
    ("sign-in, saved agent", "address is a number"): USED,
    ("sign-in, saved agent", "tokens are numbers"): USED,
    ("sign-in, saved agent", "no aimUrl"): USED,

    # credentials.json
    ("legacy sign-in", "not JSON"): _NO_SIGN_IN,
    ("legacy sign-in", "a list"): "AttributeError",
    ("legacy sign-in", "address is a number"): _TOKEN_FAILED,
    ("legacy sign-in", "tokens are numbers"): _TOKEN_FAILED,
    ("legacy sign-in", "token id is a number"):
        "ConfigurationError: Registration failed: 'int' object is not subscriptable",
    ("legacy sign-in", "no aimUrl"): _NO_ADDRESS,
    ("legacy sign-in", "no refreshToken"): _NO_SIGN_IN,

    # credentials.json
    ("legacy agent", "not JSON"): _NO_SIGN_IN,
    ("legacy agent", "a list"): _NO_SIGN_IN,
    ("legacy agent", "no agent_id"): "KeyError",
    ("legacy agent", "no public_key"): "KeyError",
    ("legacy agent", "no private_key"): "KeyError",
    ("legacy agent", "no aim_url"): "KeyError",
    ("legacy agent", "agent_id is a number"): USED,
    ("legacy agent", "public_key is a number"): _KEYS_DIFFER,
    ("legacy agent", "private_key is a number"): _KEY_FORMAT,
    ("legacy agent", "aim_url is a number"): _ADDRESS_FORMAT,

    # credentials.json
    ("legacy agent, flat", "not JSON"): _NO_SIGN_IN,
    ("legacy agent, flat", "a list"): _NO_SIGN_IN,
    ("legacy agent, flat", "no name"): _NO_SIGN_IN,
    ("legacy agent, flat", "no agent_id"): "KeyError",
    ("legacy agent, flat", "no public_key"): "KeyError",
    ("legacy agent, flat", "no private_key"): "KeyError",
    ("legacy agent, flat", "no aim_url"): "KeyError",
    ("legacy agent, flat", "name is a number"): _NO_SIGN_IN,
    ("legacy agent, flat", "agent_id is a number"): USED,
    ("legacy agent, flat", "public_key is a number"): _KEYS_DIFFER,
    ("legacy agent, flat", "private_key is a number"): _KEY_FORMAT,
    ("legacy agent, flat", "aim_url is a number"): _ADDRESS_FORMAT,

    # agents/my-agent.json
    ("agent", "not JSON"): _NO_SIGN_IN,
    ("agent", "a list"): _NO_SIGN_IN,
    ("agent", "no agent_id"): "KeyError",
    ("agent", "no public_key"): "KeyError",
    ("agent", "no private_key"): "KeyError",
    ("agent", "no aim_url"): "KeyError",
    ("agent", "agent_id is a number"): _NO_SIGN_IN,
    ("agent", "public_key is a number"): _KEYS_DIFFER,
    ("agent", "private_key is a number"): _KEY_FORMAT,
    ("agent", "aim_url is a number"): _ADDRESS_FORMAT,

    # agents/my-agent.json
    ("agent, force_new", "no public_key"): "ConfigurationError: Registration failed: 'public_key'",
    ("agent, force_new", "public_key is a number"): _KEYS_DIFFER,
    ("agent, force_new", "private_key is a number"): _KEY_FORMAT,

    # capabilities.json
    ("capabilities", "capabilities holds a number"): "TypeError",
    ("capabilities", "capabilities holds a list"): "TypeError",

    # sdk_credentials.encrypted
    ("encrypted sign-in", "address is a number"): _TOKEN_FAILED,
    ("encrypted sign-in", "tokens are numbers"): _TOKEN_FAILED,
    ("encrypted sign-in", "token id is a number"): _TOKEN_FAILED,
    ("encrypted sign-in", "no aimUrl"): _TOKEN_FAILED,
    ("encrypted sign-in", "no refreshToken"): _TOKEN_FAILED,

    # temp_validation_creds.encrypted
    ("encrypted sign-in, validation copy", "address is a number"): USED,
    ("encrypted sign-in, validation copy", "tokens are numbers"): USED,
    ("encrypted sign-in, validation copy", "token id is a number"): USED,
    ("encrypted sign-in, validation copy", "no aimUrl"): USED,

    # temp_my-agent_creds.encrypted
    ("encrypted sign-in, agent copy", "address is a number"): USED,
    ("encrypted sign-in, agent copy", "tokens are numbers"): USED,
    ("encrypted sign-in, agent copy", "token id is a number"): USED,
    ("encrypted sign-in, agent copy", "no aimUrl"): USED,
    ("encrypted sign-in, agent copy", "no refreshToken"): USED,
}


# --- Running secure() --------------------------------------------------------


class _PlainCipher:
    """Stands in for the keyring-backed cipher, so no keyring is read."""

    def encrypt(self, data):
        return data

    def decrypt(self, data):
        return data


def _server(on_the_server):
    """The routes secure() asks, answered as the backend answers them."""
    def answer(status, body):
        return status, {"Content-Type": "application/json"}, json.dumps(body)

    def refresh(request):
        if not isinstance(json.loads(request.body).get("refreshToken"), str):
            return answer(400, {"error": "Invalid request body"})
        return answer(200, {"accessToken": "issued-access"})

    def saved_agent(request):
        try:
            uuid.UUID(request.url.rpartition("/")[2])
        except ValueError:
            return answer(400, {"error": "Invalid agent ID"})
        return answer(200, {"id": SAVED_ID, "name": NAME})

    def register(request):
        body = json.loads(request.body)
        return answer(201, {"id": REGISTERED_ID, "name": NAME, "publicKey": body["publicKey"]})

    server = responses.RequestsMock(assert_all_requests_are_fired=False)
    agents = f"{AIM_URL}/api/v1/agents"
    by_name = f"{AIM_URL}/api/v1/sdk-api/agents/{NAME}"
    if on_the_server:
        server.add(responses.GET, by_name, json={"id": REGISTERED_ID, "name": NAME})
        server.add(responses.PUT, f"{agents}/{REGISTERED_ID}/keys", json={})
    else:
        server.add(responses.GET, by_name, status=404, json={"error": "Agent not found"})
    server.add_callback(responses.POST, f"{AIM_URL}/api/v1/auth/refresh", refresh)
    server.add(responses.POST, f"{agents}/registration-challenges", status=404, json={"error": "Not found"})
    server.add_callback(responses.POST, agents, register)
    server.add_callback(responses.GET, re.compile(f"{agents}/[^/]+$"), saved_agent)
    return server


def _values(content):
    """The strings and numbers in a JSON value, as text."""
    if isinstance(content, dict):
        content = list(content.values())
    if isinstance(content, list):
        return {value for item in content for value in _values(item)}
    return {str(content)}


def _parsed(text):
    try:
        return _values(json.loads(text))
    except ValueError:
        return set()


def _damaged_values(situation, text):
    """What must not be used: the values the damage put in, or else, when it
    only took something away, the values left in the file."""
    sound = _values(situation.sound)
    return (_parsed(text) - sound or sound) - {AIM_URL, NAME}


def _reached(calls, client, aim_dir, file):
    """The values in the requests, in the client and in the other stored files."""
    values = set()
    for call in calls:
        values.update(call.request.url.split("/"))
        values.update(call.request.headers.get("Authorization", "").split())
        values.add(call.request.headers.get("X-SDK-Token"))
        values |= _parsed(call.request.body or "null")
    values |= {str(value) for value in vars(client).values()}
    if client.oauth_token_manager:
        values |= _values(client.oauth_token_manager.credentials)
    for other in aim_dir.rglob("*"):
        if other.is_file() and other != file:
            values |= _parsed(other.read_text(encoding="utf-8"))
    return values


_opened = None  # the paths opened for reading while secure() runs


def _note_open(event, args):
    if event == "open" and _opened is not None and str(args[1]).startswith("r"):
        _opened.add(str(args[0]))


@pytest.fixture(scope="module", autouse=True)
def _audit_hook():
    sys.addaudithook(_note_open)  # cannot be removed; it notes nothing outside a run


class Result(NamedTuple):
    file: Path
    error: Optional[Exception]
    used: bool
    opened: set  # the files that were read under ~/.aim, as SITUATIONS names them

    def gap(self):
        """How the run breaks the contract, as GAPS words it, or None."""
        if self.error is None:
            return USED if self.used else None
        if isinstance(self.error, AIMError) and str(self.file) in str(self.error):
            return None
        name = type(self.error).__name__
        if not isinstance(self.error, AIMError):
            return name
        return f"{name}: {str(self.error).strip().partition(chr(10))[0]}"


@pytest.fixture
def run(isolated_home, monkeypatch) -> Callable[..., Result]:
    """run(situation, text): secure() with the file under test holding `text`."""
    monkeypatch.delenv("AIM_ENROLL_URL", raising=False)
    monkeypatch.setattr(oauth, "SECURE_STORAGE_AVAILABLE", True)
    monkeypatch.setattr(secure_storage, "KEYRING_AVAILABLE", True)
    monkeypatch.setattr(secure_storage, "CRYPTOGRAPHY_AVAILABLE", True)
    monkeypatch.setattr(secure_storage.SecureCredentialStorage, "_get_cipher", lambda self: _PlainCipher())
    aim_dir = isolated_home / ".aim"

    def run_secure(situation, text):
        global _opened
        (aim_dir / "agents").mkdir(mode=0o700, parents=True)
        aim_dir.chmod(0o700)
        for name, content in situation.beside.items():
            (aim_dir / name).write_text(json.dumps(content), encoding="utf-8")
        file = aim_dir / situation.file
        file.write_text(text, encoding="utf-8")

        client = error = None
        with _server(situation.on_the_server) as server:
            _opened = set()
            try:
                client = secure(NAME, auto_hooks=False, **situation.arguments)
            except Exception as e:  # noqa: BLE001 - what is raised is the result
                error = e
            finally:
                opened, _opened = _opened, None
            used = error is None and bool(
                _damaged_values(situation, text) & _reached(server.calls, client, aim_dir, file))
        return Result(file, error, used, {Path(path).relative_to(aim_dir).as_posix()
                                          for path in opened if path.startswith(str(aim_dir))})

    return run_secure


@pytest.mark.parametrize("name", SITUATIONS)
def test_the_sound_file_is_read_and_used(run, name):
    situation = SITUATIONS[name]
    result = run(situation, json.dumps(situation.sound))

    assert result.error is None
    assert result.used


@pytest.mark.parametrize("name, state", CASES)
def test_secure_names_the_malformed_file_or_does_without_it(run, name, state):
    situation = SITUATIONS[name]
    result = run(situation, situation.states[state])

    assert situation.file in result.opened, "secure() does not read the file in this situation"
    assert result.opened <= {s.file for s in SITUATIONS.values()}, (
        "secure() reads a file under ~/.aim that SITUATIONS does not list")

    expected = GAPS.get((name, state))
    assert result.gap() == expected, (
        "a listed gap that is not seen as listed: correct or remove its entry in GAPS"
        if expected else f"{result.file} is malformed and secure() neither names it nor does without it")


def test_the_gaps_name_only_cases_that_run():
    assert set(GAPS) <= set(CASES)
