"""
One key store stands in front of every read and write of an agent's private key
and of the SDK token, and its only backend writes the files the SDK has always
written.

aim_sdk.keystore holds the interface (KeyStore), the file backend
(FileKeyStore) and get_key_store(), which names the store in use. The tests
here check that:

- no module of the SDK but keystore.py opens a path under the agents folder,
  the SDK credentials file or the legacy credentials file, while the SDK
  registers an agent, loads it, signs in, refreshes, reports and signs out;
- the same holds for the encrypted copy of a credentials file, and for a
  credentials file whose path a module was handed (secure_storage.py);
- no module but keystore.py calls a file operation on one of those paths in
  its source, or builds one from its parts, credentials.py's definitions of
  the default paths aside;
- each read is made in the text encoding it was made in before the key store:
  the locale's, except the read sign-out makes of the legacy file, which is
  UTF-8;
- with another store in use, the same calls store everything there and
  nothing under the home directory;
- the file backend writes the same files, at the same paths, with the same
  modes and contents, and loads what an earlier release wrote.
"""
import ast
import builtins
import io
import json
import os
import stat
import sys
import threading
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from types import SimpleNamespace

import pytest

from aim_sdk import cli, client, credentials, keystore, secure_storage
from aim_sdk import oauth as oauth_module
from aim_sdk.client import AIMClient
from aim_sdk.keystore import FileKeyStore, KeyStore, get_key_store
from aim_sdk.oauth import OAuthTokenManager

PACKAGE_DIR = Path(keystore.__file__).resolve().parent
KEY_STORE_MODULE = "keystore.py"

TOKEN = "aim_ob_" + "Xk3q9TfA" + "b" * 35
AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
ORG_ID = "660e8400-e29b-41d4-a716-446655440000"
AGENT_NAME = "first-agent"


def _mode(path) -> int:
    return stat.S_IMODE(os.stat(path).st_mode)


def _sdk_token(server_url="https://aim.example.test"):
    return {"aimUrl": server_url, "refreshToken": "refresh-1", "sdkTokenId": "token-id-1", "userEmail": "dev@example.test"}


# --- a loopback server that registers an agent and refreshes a token ----------


class _FakeAIM:
    def __init__(self):
        fake = self
        self.paths = []

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(length).decode() or "{}") if length else {}
                fake.paths.append(self.path)
                if self.path.endswith("/bootstrap-tokens/exchange"):
                    status, payload = 201, {
                        "agentId": AGENT_ID,
                        "organizationId": ORG_ID,
                        "name": body.get("name"),
                        "status": "pending",
                        "publicKey": body.get("publicKey"),
                    }
                elif self.path.endswith("/auth/refresh"):
                    status, payload = 200, {"accessToken": "not-a-jwt", "refreshToken": "refresh-2"}
                elif self.path.endswith("/auth/logout"):
                    status, payload = 200, {"revoked": {"refreshToken": True}}
                else:
                    status, payload = 404, {"error": "no such route"}
                data = json.dumps(payload).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_port}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def server():
    fake = _FakeAIM()
    yield fake
    fake.close()


# --- the SDK's own paths: register, load, sign in, refresh, report, sign out --


def _use_the_sdk(server, monkeypatch):
    """Run every route by which the SDK reads or writes a key or the token."""
    # Register: `aim-sdk init` generates the key and saves the agent.
    monkeypatch.setenv(cli.BOOTSTRAP_TOKEN_ENV, TOKEN)
    assert cli.init(SimpleNamespace(token=None, url=server.url, name=AGENT_NAME)) == 0
    # Registering the same name again is refused from the stored key alone.
    assert cli.init(SimpleNamespace(token=None, url=server.url, name=AGENT_NAME)) == 1

    # Load: the client is built from the stored key.
    loaded = AIMClient.from_credentials(AGENT_NAME)
    assert loaded.agent_id == AGENT_ID
    saved = credentials.load_agent_credentials(AGENT_NAME)
    assert saved["private_key"]

    # The route secure() and register_agent() save a new agent by.
    client._save_credentials("second-agent", dict(saved, agent_id="agent-2"))
    assert client._load_credentials("second-agent")["agent_id"] == "agent-2"
    assert sorted(agent["name"] for agent in credentials.list_agent_credentials()) == [AGENT_NAME, "second-agent"]
    assert credentials.delete_agent_credentials("second-agent") is True
    credentials.check_agent_credentials_dir()

    # Sign in, refresh with rotation, report.
    assert credentials.save_sdk_credentials(_sdk_token(server.url)) is True
    assert cli.signed_in_lines(_sdk_token(server.url), server.url)[1].endswith("(owner read/write only)")
    manager = OAuthTokenManager()
    assert manager.has_credentials()
    assert manager.get_access_token() == "not-a-jwt"
    assert credentials.read_sdk_credentials_file()["refreshToken"] == "refresh-2"
    assert credentials.load_sdk_credentials()["refreshToken"] == "refresh-2"
    assert cli.status(SimpleNamespace(json=True)) == 0

    # Sign out, and report with nothing stored.
    assert cli.logout(SimpleNamespace()) == 0
    assert credentials.load_sdk_credentials() is None
    assert cli.status(SimpleNamespace(json=True)) in (0, 1)
    assert cli.logout(SimpleNamespace()) == 0

    # A legacy file holding a token, then one holding agent keys: both migrate.
    credentials.LEGACY_CREDENTIALS_FILE.write_text(json.dumps(_sdk_token(server.url)))
    assert credentials.load_sdk_credentials()["refreshToken"] == "refresh-1"
    assert cli.logout(SimpleNamespace()) in (0, 1)
    credentials.LEGACY_CREDENTIALS_FILE.write_text(
        json.dumps({"legacy-agent": {"agent_id": "agent-3", "private_key": "k"}})
    )
    assert credentials.load_agent_credentials("legacy-agent")["agent_id"] == "agent-3"
    assert credentials.load_sdk_credentials() is None


# --- proof 1: which module opens the files, seen from the calls themselves ----


def _guarded(path, roots, files) -> bool:
    if isinstance(path, bytes):
        path = os.fsdecode(path)
    if isinstance(path, int) or not isinstance(path, (str, os.PathLike)):
        return False
    path = os.path.abspath(os.fspath(path))
    return path in files or any(path == root or path.startswith(root + os.sep) for root in roots)


def _sdk_module_calling():
    """The file of the innermost aim_sdk frame on the stack, or None."""
    frame = sys._getframe(2)
    while frame is not None:
        filename = Path(frame.f_code.co_filename)
        if PACKAGE_DIR in filename.parents:
            return filename, frame.f_lineno
        frame = frame.f_back
    return None


@contextmanager
def _watch_file_calls(roots, files):
    """Record each file call on a guarded path made by an SDK module other than the key store."""
    offences = []
    seen = []
    patcher = pytest.MonkeyPatch()

    def watch(owner, name, path_arguments=1):
        real = getattr(owner, name)

        def call(*args, **kwargs):
            paths = list(args[:path_arguments]) + [kwargs.get(key) for key in ("path", "file", "src", "dst")]
            for path in paths:
                if _guarded(path, roots, files):
                    caller = _sdk_module_calling()
                    if caller is None:
                        continue
                    seen.append(name)
                    if caller[0].name != KEY_STORE_MODULE:
                        offences.append(
                            f"{caller[0].relative_to(PACKAGE_DIR)}:{caller[1]} {name}({os.fspath(path)})"
                        )
            return real(*args, **kwargs)

        patcher.setattr(owner, name, call)

    watch(builtins, "open")
    watch(io, "open")
    for name in ("open", "stat", "lstat", "unlink", "remove", "chmod", "mkdir", "rmdir", "scandir", "listdir"):
        watch(os, name)
    for name in ("replace", "rename"):
        watch(os, name, path_arguments=2)
    try:
        yield offences, seen
    finally:
        patcher.undo()


def test_only_the_key_store_opens_the_agents_folder_and_the_sdk_credentials_file(server, monkeypatch, capsys):
    roots = [os.path.abspath(credentials.AGENTS_DIR)]
    files = {os.path.abspath(credentials.SDK_CREDENTIALS_FILE), os.path.abspath(credentials.LEGACY_CREDENTIALS_FILE)}

    with _watch_file_calls(roots, files) as (offences, seen):
        _use_the_sdk(server, monkeypatch)

    # The watch saw the store at work: files opened, replaced, removed and listed.
    assert {"open", "replace", "unlink", "stat", "scandir"} <= set(seen), sorted(set(seen))
    assert offences == [], "\n".join(sorted(set(offences)))
    assert TOKEN not in capsys.readouterr().out


# --- proof 2: the same, read from the package source ---------------------------

_GUARDED_NAMES = {
    "SDK_CREDENTIALS_FILE", "AGENTS_DIR", "LEGACY_CREDENTIALS_FILE",
    # The path of a credentials file a module was handed, and of its encrypted copy.
    "credentials_path", "encrypted_path",
}
_GUARDED_PARTS = {"sdk_credentials.json", "agents"}
_FILE_METHODS = {
    "exists", "is_file", "is_dir", "open", "read_text", "read_bytes", "write_text", "write_bytes",
    "unlink", "glob", "rglob", "iterdir", "stat", "lstat", "chmod", "mkdir", "rmdir", "touch",
    "rename", "replace",
}
_FILE_FUNCTIONS = {
    "open", "stat", "lstat", "unlink", "remove", "chmod", "mkdir", "makedirs", "replace", "rename",
    "scandir", "listdir", "mkstemp", "exists", "isfile", "isdir",
}
# credentials.py names the default paths, as before the key store, and opens none.
_PATH_DEFINITIONS = {("credentials.py", "SDK_CREDENTIALS_FILE"), ("credentials.py", "AGENTS_DIR")}


def _names_a_guarded_path(node) -> bool:
    return (isinstance(node, ast.Name) and node.id in _GUARDED_NAMES) or (
        isinstance(node, ast.Attribute) and node.attr in _GUARDED_NAMES
    )


def _source_offences(module: Path):
    tree = ast.parse(module.read_text(encoding="utf-8"), filename=str(module))
    relative = module.relative_to(PACKAGE_DIR).as_posix()
    defined = set()
    for node in tree.body:
        if isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
            if (relative, node.targets[0].id) in _PATH_DEFINITIONS:
                defined.update(id(child) for child in ast.walk(node))

    for node in ast.walk(tree):
        if id(node) in defined:
            continue
        # A path built with `/` or os.path.join from "agents" or "sdk_credentials.json".
        if isinstance(node, ast.BinOp) and isinstance(node.op, ast.Div):
            for side in (node.left, node.right):
                if isinstance(side, ast.Constant) and side.value in _GUARDED_PARTS:
                    yield f"{relative}:{node.lineno} builds a path with {side.value!r}"
        if isinstance(node, ast.Call):
            function = node.func
            called = function.attr if isinstance(function, ast.Attribute) else getattr(function, "id", None)
            if called == "join":
                for argument in node.args:
                    if isinstance(argument, ast.Constant) and argument.value in _GUARDED_PARTS:
                        yield f"{relative}:{node.lineno} joins a path with {argument.value!r}"
            # A file operation on one of the path names.
            if isinstance(function, ast.Attribute) and function.attr in _FILE_METHODS:
                if _names_a_guarded_path(function.value):
                    yield f"{relative}:{node.lineno} calls .{function.attr}() on a key store path"
            if called in _FILE_FUNCTIONS and any(_names_a_guarded_path(argument) for argument in node.args):
                yield f"{relative}:{node.lineno} passes a key store path to {called}()"


def test_no_other_module_opens_a_key_store_path_in_its_source():
    modules = sorted(PACKAGE_DIR.rglob("*.py"))
    assert PACKAGE_DIR / KEY_STORE_MODULE in modules
    assert len(modules) > 20

    offences = [
        offence
        for module in modules
        if module.name != KEY_STORE_MODULE
        for offence in _source_offences(module)
    ]

    assert offences == [], "\n".join(offences)


def test_the_source_check_finds_a_path_opened_outside_the_key_store(tmp_path, monkeypatch):
    package = tmp_path / "package"
    package.mkdir()
    (package / "other.py").write_text(
        "from pathlib import Path\n"
        "from .credentials import AGENTS_DIR, SDK_CREDENTIALS_FILE\n"
        "def read():\n"
        "    key = Path.home() / '.aim' / 'agents' / 'a.json'\n"
        "    if SDK_CREDENTIALS_FILE.exists():\n"
        "        return open(SDK_CREDENTIALS_FILE).read()\n"
        "    return [f for f in AGENTS_DIR.glob('*.json')]\n"
    )
    monkeypatch.setattr(sys.modules[__name__], "PACKAGE_DIR", package)

    assert list(_source_offences(package / "other.py")) != []
    assert len(list(_source_offences(package / "other.py"))) == 4


def test_the_source_check_finds_a_handed_path_opened_outside_the_key_store(tmp_path, monkeypatch):
    package = tmp_path / "package"
    package.mkdir()
    (package / "other.py").write_text(
        "import json, os\n"
        "class Storage:\n"
        "    def load(self):\n"
        "        if self.encrypted_path.exists():\n"
        "            return self.encrypted_path.read_bytes()\n"
        "        with open(self.credentials_path, 'r') as f:\n"
        "            return json.load(f)\n"
        "    def delete(self):\n"
        "        os.chmod(self.encrypted_path, 0o600)\n"
        "        self.credentials_path.unlink()\n"
    )
    monkeypatch.setattr(sys.modules[__name__], "PACKAGE_DIR", package)

    assert len(list(_source_offences(package / "other.py"))) == 5


# --- the encrypted copy, and a credentials file a module is handed the path of --


class _PlainCipher:
    """Stands in for the key in the system keyring."""

    def encrypt(self, data):
        return b"sealed:" + data

    def decrypt(self, data):
        if not data.startswith(b"sealed:"):
            raise ValueError("not sealed with this key")
        return data[len(b"sealed:"):]


@pytest.fixture
def plain_cipher(monkeypatch):
    monkeypatch.setattr(secure_storage, "CRYPTOGRAPHY_AVAILABLE", True)
    monkeypatch.setattr(secure_storage, "KEYRING_AVAILABLE", True)
    monkeypatch.setattr(secure_storage.SecureCredentialStorage, "_get_cipher", lambda self: _PlainCipher())
    monkeypatch.setattr(oauth_module, "SECURE_STORAGE_AVAILABLE", True)
    monkeypatch.setattr(oauth_module, "SecureCredentialStorage", secure_storage.SecureCredentialStorage, raising=False)


def _sealed(record) -> bytes:
    return _PlainCipher().encrypt(json.dumps(record, indent=2).encode("utf-8"))


def _use_the_encrypted_copy(capsys):
    """Run every route by which the SDK reads or writes an encrypted copy, or
    a credentials file whose path it was handed."""
    token_file = Path(credentials.SDK_CREDENTIALS_FILE)
    shadow = token_file.with_suffix(".encrypted")
    credentials.AIM_DIR.mkdir(mode=0o700)

    # An earlier release left an encrypted copy of the SDK token: the token
    # manager reads it into the SDK credentials file and removes it.
    shadow.write_bytes(_sealed(_sdk_token()))
    assert OAuthTokenManager().credentials["refreshToken"] == "refresh-1"
    assert json.loads(token_file.read_text())["refreshToken"] == "refresh-1"
    assert not shadow.exists()

    # The storage class, handed the SDK credentials file: it seals the file it
    # finds, in a file readable by the owner only, and removes the plain one.
    token_file.write_text(json.dumps(_sdk_token(), indent=2))
    storage = secure_storage.SecureCredentialStorage(str(token_file))
    assert storage.credentials_exist() is True
    assert storage.load_credentials() == _sdk_token()
    assert not token_file.exists()
    assert shadow.read_bytes() == _sealed(_sdk_token())
    assert oct(_mode(shadow)) == oct(0o600)
    assert storage.load_credentials() == _sdk_token()
    assert storage.credentials_exist() is True

    token_file.write_text(json.dumps(dict(_sdk_token(), refreshToken="refresh-9")))
    assert storage.migrate_to_encrypted() is True
    assert not token_file.exists()
    assert storage.load_credentials()["refreshToken"] == "refresh-9"

    token_file.write_text(json.dumps(_sdk_token()))
    capsys.readouterr()
    storage.delete_credentials()
    assert capsys.readouterr().out.splitlines() == [
        f"Deleted encrypted credentials at {shadow}",
        f"Deleted plaintext credentials at {token_file}",
    ]
    assert not shadow.exists() and not token_file.exists()
    assert storage.credentials_exist() is False
    assert storage.load_credentials() is None
    assert storage.migrate_to_encrypted() is False
    storage.delete_credentials()
    assert "Deleted" not in capsys.readouterr().out

    # The storage class, handed no path: the legacy credentials file.
    legacy = Path(credentials.LEGACY_CREDENTIALS_FILE)
    agent_keys = {"agent_id": "agent-3", "private_key": "k"}
    by_default = secure_storage.SecureCredentialStorage()
    assert by_default.credentials_path == legacy
    by_default.save_credentials(dict(agent_keys))
    assert legacy.with_suffix(".encrypted").read_bytes() == _sealed(agent_keys)
    assert by_default.load_credentials() == agent_keys
    legacy.write_text(json.dumps(agent_keys))
    by_default.delete_credentials()
    assert not legacy.exists() and not legacy.with_suffix(".encrypted").exists()


def test_only_the_key_store_opens_the_encrypted_copy_and_a_credentials_file_it_is_handed(plain_cipher, capsys):
    token_file = os.path.abspath(credentials.SDK_CREDENTIALS_FILE)
    legacy = os.path.abspath(credentials.LEGACY_CREDENTIALS_FILE)
    files = {token_file, legacy} | {os.path.splitext(path)[0] + ".encrypted" for path in (token_file, legacy)}

    with _watch_file_calls([os.path.abspath(credentials.AGENTS_DIR)], files) as (offences, seen):
        _use_the_encrypted_copy(capsys)

    assert {"open", "unlink", "stat", "chmod"} <= set(seen), sorted(set(seen))
    assert offences == [], "\n".join(sorted(set(offences)))


# --- each read is made in the encoding it was made in before the key store -----


@contextmanager
def _locale_encoding(name):
    """Text files opened with no encoding given are read in ``name``, as they
    are under a locale with that encoding."""
    real = builtins.open

    def open_under_the_locale(file, mode="r", buffering=-1, encoding=None, *args, **kwargs):
        if "b" not in mode and encoding in (None, "locale"):
            encoding = name
        return real(file, mode, buffering, encoding, *args, **kwargs)

    patcher = pytest.MonkeyPatch()
    patcher.setattr(builtins, "open", open_under_the_locale)
    patcher.setattr(io, "open", open_under_the_locale)
    try:
        yield
    finally:
        patcher.undo()


def _write_utf8(path, record):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(json.dumps(record, indent=2, ensure_ascii=False).encode("utf-8"))


NAME = "Zo\u00eb Fa\u00dfbender"
# What a reader that takes UTF-8 bytes for the locale's cp1252 makes of NAME.
NAME_READ_AS_CP1252 = NAME.encode("utf-8").decode("cp1252")


def test_sign_out_removes_a_token_from_a_legacy_file_the_locale_cannot_decode(server):
    # The legacy file holds a name outside ASCII, as UTF-8 text; the locale's
    # encoding is ASCII. Sign-out has always read this file as UTF-8.
    legacy = Path(credentials.LEGACY_CREDENTIALS_FILE)
    _write_utf8(legacy, dict(_sdk_token(server.url), userEmail=NAME))
    _write_utf8(credentials.SDK_CREDENTIALS_FILE, dict(_sdk_token(server.url), schemaVersion="1.0", type="sdk_oauth"))

    with _locale_encoding("ascii"):
        assert cli.logout(SimpleNamespace()) == 0

    assert not Path(credentials.SDK_CREDENTIALS_FILE).exists()
    assert not legacy.exists(), "sign-out left the refresh token in the legacy file"


def test_sign_out_keeps_the_agent_fields_of_a_legacy_file_as_they_were_written():
    legacy = Path(credentials.LEGACY_CREDENTIALS_FILE)
    agent_fields = {"agent_id": "agent-3", "private_key": "k", "display_name": NAME}
    _write_utf8(legacy, dict(agent_fields, refreshToken="refresh-1", accessToken="access-1"))

    with _locale_encoding("cp1252"):
        cli._clear_legacy_sdk_credentials()

    assert json.loads(legacy.read_text(encoding="utf-8")) == agent_fields
    assert legacy.read_text(encoding="utf-8") == json.dumps(agent_fields, indent=2)
    assert oct(_mode(legacy)) == oct(0o600)


def test_every_other_read_is_made_in_the_locale_encoding_as_before():
    agent = {"agent_id": AGENT_ID, "private_key": "k", "display_name": NAME, "name": "an-agent"}
    token = dict(_sdk_token(), userEmail=NAME, schemaVersion="1.0", type="sdk_oauth")
    _write_utf8(credentials.get_agent_credentials_path("an-agent"), agent)
    _write_utf8(credentials.SDK_CREDENTIALS_FILE, token)
    _write_utf8(credentials.LEGACY_CREDENTIALS_FILE, {"legacy-agent": dict(agent, name="legacy-agent")})
    # The working directory is the home directory here, so the files above are
    # also the first two an SDK download would have left beside it.
    assert Path.cwd() / ".aim" == credentials.AIM_DIR
    store = get_key_store()

    with _locale_encoding("cp1252"):
        assert store.read_agent_key("an-agent")["display_name"] == NAME_READ_AS_CP1252
        assert [record["display_name"] for _, record in store.agent_keys()] == [NAME_READ_AS_CP1252]
        assert store.read_sdk_token()["userEmail"] == NAME_READ_AS_CP1252
        assert store.read_sdk_token(credentials.SDK_CREDENTIALS_FILE)["userEmail"] == NAME_READ_AS_CP1252
        assert store.read_legacy()["legacy-agent"]["display_name"] == NAME_READ_AS_CP1252
        assert [record.get("userEmail") for record, _ in store.sdk_token_candidates()][0] == NAME_READ_AS_CP1252
        # The one read that names its encoding.
        assert store.read_legacy(encoding="utf-8")["legacy-agent"]["display_name"] == NAME

        # The same, from the functions the SDK calls.
        assert credentials.load_agent_credentials("an-agent")["display_name"] == NAME_READ_AS_CP1252
        assert credentials.read_sdk_credentials_file()["userEmail"] == NAME_READ_AS_CP1252
        assert credentials.load_sdk_credentials()["userEmail"] == NAME_READ_AS_CP1252
        assert cli._unreadable_credentials() is None

    with _locale_encoding("ascii"):
        # A file the locale cannot decode is reported as not JSON, and not loaded.
        assert cli._unreadable_credentials() == (Path(credentials.SDK_CREDENTIALS_FILE), "it is not JSON")
        assert credentials.read_sdk_credentials_file() is None
        assert credentials.load_agent_credentials("an-agent") is None
        with pytest.raises(ValueError):
            store.read_legacy()


def test_a_text_read_in_the_key_store_names_its_encoding():
    # No read in the key store leaves its encoding to a default: each call of
    # the one reader passes it, so a read moved here keeps the one it had.
    tree = ast.parse((PACKAGE_DIR / KEY_STORE_MODULE).read_text(encoding="utf-8"))
    reads = [
        node for node in ast.walk(tree)
        if isinstance(node, ast.Call) and getattr(node.func, "id", None) == "_read_json"
    ]
    assert len(reads) >= 5
    for call in reads:
        assert len(call.args) == 2 or [k.arg for k in call.keywords] == ["encoding"], f"line {call.lineno}"
    text_reads = [
        node.lineno for node in ast.walk(tree)
        if isinstance(node, ast.Call)
        and (getattr(node.func, "attr", None) == "read_text" or (
            getattr(node.func, "id", None) == "open"
            and len(node.args) > 1 and isinstance(node.args[1], ast.Constant) and node.args[1].value == "r"
            and "encoding" not in [k.arg for k in node.keywords]
        ))
    ]
    assert text_reads == [], f"a text read with no encoding named, at line {text_reads}"


# --- with another store in use, nothing is written under the home directory ----


class MemoryKeyStore(KeyStore):
    """A key store that keeps every record in this object."""

    def __init__(self, home):
        self.home = Path(home) / "memory"
        self.agents = {}
        self.sdk_token = None
        self.legacy = None
        self.calls = []

    def _called(self, name):
        self.calls.append(name)

    def agent_key_location(self, agent_name):
        return self.home / "agents" / agent_name

    def agent_keys_location(self):
        return self.home / "agents"

    def has_agent_key(self, agent_name):
        self._called("has_agent_key")
        return agent_name in self.agents

    def read_agent_key(self, agent_name):
        self._called("read_agent_key")
        return json.loads(self.agents[agent_name])

    def write_agent_key(self, agent_name, record):
        self._called("write_agent_key")
        self.agents[agent_name] = json.dumps(record)

    def delete_agent_key(self, agent_name):
        self._called("delete_agent_key")
        return self.agents.pop(agent_name, None) is not None

    def agent_keys(self):
        self._called("agent_keys")
        for name, text in self.agents.items():
            yield self.agent_key_location(name), json.loads(text)

    def prepare_agent_keys(self):
        self._called("prepare_agent_keys")

    def check_agent_keys_writable(self):
        self._called("check_agent_keys_writable")

    def sdk_token_location(self):
        return self.home / "sdk-token"

    def has_sdk_token(self, location=None):
        self._called("has_sdk_token")
        return self.sdk_token is not None

    def read_sdk_token(self, location=None):
        self._called("read_sdk_token")
        if self.sdk_token is None:
            raise FileNotFoundError("no SDK token")
        return json.loads(self.sdk_token)

    def write_sdk_token(self, record):
        self._called("write_sdk_token")
        self.sdk_token = json.dumps(record)

    def delete_sdk_token(self, location=None):
        self._called("delete_sdk_token")
        had, self.sdk_token = self.sdk_token is not None, None
        return had

    def sdk_token_is_owner_only(self):
        return self.sdk_token is not None

    def sdk_token_candidates(self):
        return iter(())

    def sdk_token_lock_location(self):
        return self.home / "sdk-token.lock"

    @contextmanager
    def sdk_token_lock(self, timeout=None):
        self._called("sdk_token_lock")
        yield

    def remove_sdk_token_lock(self):
        self._called("remove_sdk_token_lock")

    def sdk_token_shadow_location(self, location=None):
        return self.home / "sdk-token.encrypted"

    def has_sdk_token_shadow(self, shadow=None):
        return False

    def read_sdk_token_shadow(self, shadow=None):
        raise FileNotFoundError("no encrypted copy")

    def write_sdk_token_shadow(self, data, shadow=None):
        raise AssertionError("this release writes no encrypted copy of the SDK token")

    def delete_sdk_token_shadow(self, shadow=None):
        raise FileNotFoundError("no encrypted copy")

    def legacy_location(self):
        return self.home / "legacy"

    def has_legacy(self):
        return self.legacy is not None

    def read_legacy(self, encoding=None):
        if self.legacy is None:
            raise FileNotFoundError("no legacy record")
        return json.loads(self.legacy)

    def write_legacy(self, record):
        self.legacy = json.dumps(record)

    def delete_legacy(self):
        self.legacy = None


def test_every_key_and_token_read_and_write_goes_to_the_store_in_use(isolated_home, monkeypatch, capsys):
    store = MemoryKeyStore(isolated_home)
    monkeypatch.setattr(keystore, "_key_store", store)
    assert get_key_store() is store
    record = {"agent_id": AGENT_ID, "public_key": "pub", "private_key": "priv", "aim_url": "https://aim.example.test"}

    client._save_credentials(AGENT_NAME, dict(record))
    assert client._load_credentials(AGENT_NAME)["private_key"] == "priv"
    assert [agent["agent_id"] for agent in credentials.list_agent_credentials()] == [AGENT_ID]
    monkeypatch.setenv(cli.BOOTSTRAP_TOKEN_ENV, TOKEN)
    assert cli.init(SimpleNamespace(token=None, url="https://aim.example.test", name=AGENT_NAME)) == 1
    assert "already exist" in capsys.readouterr().out

    assert credentials.save_sdk_credentials(_sdk_token()) is True
    assert credentials.load_sdk_credentials()["refreshToken"] == "refresh-1"
    assert credentials.read_sdk_credentials_file()["sdkTokenId"] == "token-id-1"
    manager = OAuthTokenManager()
    assert manager.has_credentials()
    with credentials.sdk_credentials_lock():
        pass

    monkeypatch.setattr(oauth_module.requests, "post", _refuse_the_request)
    assert cli.logout(SimpleNamespace()) == 1
    assert store.sdk_token is None
    assert credentials.delete_agent_credentials(AGENT_NAME) is True
    assert store.agents == {}

    assert {
        "write_agent_key", "read_agent_key", "has_agent_key", "agent_keys", "delete_agent_key",
        "write_sdk_token", "read_sdk_token", "has_sdk_token", "delete_sdk_token",
        "sdk_token_lock", "remove_sdk_token_lock",
    } <= set(store.calls)
    # Nothing reached the files the file backend would have written.
    assert not credentials.AIM_DIR.exists()
    assert list(isolated_home.iterdir()) == []


def _refuse_the_request(*args, **kwargs):
    raise oauth_module.requests.exceptions.ConnectionError("no server in this test")


# --- the file backend: the same files, paths, modes and contents ---------------


def test_the_store_in_use_is_one_file_backend():
    store = get_key_store()

    assert isinstance(store, FileKeyStore)
    assert get_key_store() is store
    assert store.sdk_token_location() == credentials.SDK_CREDENTIALS_FILE
    assert store.agent_keys_location() == credentials.AGENTS_DIR
    assert store.legacy_location() == credentials.LEGACY_CREDENTIALS_FILE
    assert store.agent_key_location("my agent/1") == credentials.AGENTS_DIR / "my_agent_1.json"
    assert store.agent_key_location("my agent/1") == credentials.get_agent_credentials_path("my agent/1")
    assert store.sdk_token_lock_location() == credentials.get_sdk_credentials_lock_path()
    with pytest.raises(TypeError):
        KeyStore()


def test_an_agent_key_is_written_to_the_same_file_with_the_same_mode_and_contents(isolated_home):
    record = {"agent_id": AGENT_ID, "public_key": "pub", "private_key": "priv", "aim_url": "https://aim.example.test"}

    assert credentials.save_agent_credentials("my-agent", dict(record)) is True

    agent_file = isolated_home / ".aim" / "agents" / "my-agent.json"
    stored = dict(record, schemaVersion="1.0", type="agent", name="my-agent")
    assert agent_file.read_text() == json.dumps(stored, indent=2)
    assert oct(_mode(agent_file)) == oct(0o600)
    assert oct(_mode(agent_file.parent)) == oct(0o700)
    assert oct(_mode(agent_file.parent.parent)) == oct(0o700)
    assert sorted(p.name for p in agent_file.parent.iterdir()) == ["my-agent.json"]
    assert get_key_store().read_agent_key("my-agent") == stored


def test_the_sdk_token_is_written_to_the_same_file_with_the_same_mode_and_contents(isolated_home):
    assert credentials.save_sdk_credentials(_sdk_token()) is True

    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    stored = dict(_sdk_token(), schemaVersion="1.0", type="sdk_oauth")
    assert token_file.read_text() == json.dumps(stored, indent=2)
    assert oct(_mode(token_file)) == oct(0o600)
    assert oct(_mode(token_file.parent)) == oct(0o700)
    assert sorted(p.name for p in token_file.parent.iterdir()) == ["sdk_credentials.json", "sdk_credentials.json.lock"]
    assert oct(_mode(token_file.parent / "sdk_credentials.json.lock")) == oct(0o600)
    assert get_key_store().read_sdk_token() == stored
    assert get_key_store().sdk_token_is_owner_only() is True


def test_what_an_earlier_release_wrote_still_loads(isolated_home):
    # Written the way a release before the key store left them: plain JSON
    # files in folders with the default mode.
    agents = isolated_home / ".aim" / "agents"
    agents.mkdir(parents=True)
    private_key, public_key = cli._generate_agent_keypair()
    agent = {
        "agent_id": AGENT_ID, "public_key": public_key, "private_key": private_key,
        "aim_url": "https://aim.example.test", "status": "verified", "trust_score": None,
        "registered_at": "2026-01-01T00:00:00+00:00", "schemaVersion": "1.0", "type": "agent", "name": "old-agent",
    }
    (agents / "old-agent.json").write_text(json.dumps(agent, indent=2))
    token = dict(_sdk_token(), schemaVersion="1.0", type="sdk_oauth")
    (isolated_home / ".aim" / "sdk_credentials.json").write_text(json.dumps(token, indent=2))

    assert credentials.load_agent_credentials("old-agent") == agent
    assert AIMClient.from_credentials("old-agent").agent_id == AGENT_ID
    assert credentials.list_agent_credentials() == [
        {"name": "old-agent", "agent_id": AGENT_ID, "file": str(agents / "old-agent.json")}
    ]
    assert credentials.load_sdk_credentials() == token
    assert OAuthTokenManager().credentials == token
    # Reading changed neither file.
    assert (agents / "old-agent.json").read_text() == json.dumps(agent, indent=2)
    assert (isolated_home / ".aim" / "sdk_credentials.json").read_text() == json.dumps(token, indent=2)
