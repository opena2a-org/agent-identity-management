"""
The second key store backend: the operating system's key store.

aim_sdk.keystore.SystemKeyStore keeps an agent's key record, the SDK token and
the legacy record in the system key store and leaves a reference in the file
each had. The tests here hand it a key store of their own, an object with the
three calls of the keyring module that keeps what it is given in memory: no
test reads or writes the key store of the machine it runs on. They check that:

- a copy of the whole ~/.aim folder of an agent, taken to a second home
  folder, cannot sign, and that the same copy can sign with the file backend;
- no module of the SDK but keystore.py has a call that writes a file or a key
  store entry, a short list of named writers of other things aside, and a
  module that writes a new secret straight to a file fails that walk;
- a move from the file backend that is killed at any of its steps leaves one
  complete copy, and on the next start the agent signs;
- with no key store available the file backend is used, one line says so, and
  the SDK works; told to use the system key store, it refuses to start;
- the backend is decided once, said in one line, and printed by aim-sdk status;
- a stored record names its signature algorithm, a hybrid record too long for
  one entry is stored in parts, and a record of an older suite still loads;
- two processes that probe the key store at the same moment both find it;
- a delete the key store does not carry out raises, keeps the reference, and
  is not reported as a sign-out;
- the SDK token is moved under its lock: a token another process stored
  meanwhile is not replaced by the one before it;
- an agent's key record is moved, written and deleted under a lock of its own:
  two processes that first use it together make one move and leave one whole
  record, and with the lock taken away both write it;
- no sign-out and no revocation says a record was deleted while the key store
  still holds it;
- the file backend keeps a reference the system backend left: a sign-out or
  an agent delete there does not remove it and is not reported as done, a
  save there does not write over it, a token a downloaded SDK carries
  included, and a later run with the system key store still reaches the key
  or token;
- a message that tells the user to remove a stored key or token names a
  command that removes it from the key store, not the file, whenever the file
  is a reference, whichever key store the session uses;
- a key that is stored and that the session cannot read is not taken for no
  key: registering under its name stops before any request, so the agent's
  public key on the server is not replaced and no agent is registered whose
  key could not be stored, and a sign-in that could not be stored is not
  started.

Every key in this file is generated when the test runs, and every token and
address is put together from made-up parts.
"""
import ast
import base64
import json
import os
import shutil
import subprocess
import sys
import textwrap
import threading
import time
import types
from pathlib import Path
from contextlib import contextmanager
from types import SimpleNamespace

import pytest

from aim_sdk import cli, client, credentials, keystore, oauth
from aim_sdk.client import AIMClient
from aim_sdk.keystore import FileKeyStore, KeyNotInStore, KeyStoreUnavailable, SystemKeyStore

PACKAGE_DIR = Path(keystore.__file__).resolve().parent
KEY_STORE_MODULE = "keystore.py"

AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
AGENT_NAME = "first-agent"
SERVER = "https" + "://" + "aim.example.test"
MESSAGE = "a message to sign"

# The search for the token a downloaded SDK carries, as the SDK has it: the
# isolated_home fixture puts a stand-in that finds nothing in its place.
FIND_PACKAGE_CREDENTIALS = credentials._find_sdk_package_credentials


def _made_up(label):
    """A made-up token value: a label and filler, never one a server issued."""
    return "-".join(["made", "up", label, "x" * 12])


def _sdk_token():
    return {
        "aimUrl": SERVER,
        "refreshToken": _made_up("refresh"),
        "sdkTokenId": _made_up("id"),
        "userEmail": "dev@example.test",
    }


def _agent_record():
    private_key, public_key = cli._generate_agent_keypair()
    return {"agent_id": AGENT_ID, "public_key": public_key, "private_key": private_key, "aim_url": SERVER}


def _signature(private_key):
    """What the key signs MESSAGE as, made without the store."""
    from nacl.signing import SigningKey

    seed = base64.b64decode(private_key)[:32]
    return base64.b64encode(SigningKey(seed).sign(MESSAGE.encode("utf-8")).signature).decode("utf-8")


class Killed(BaseException):
    """The process ended here."""


class Vault:
    """A key store in memory, with the three calls of the keyring module."""

    def __init__(self):
        self.items = {}
        self.calls = 0
        self.dies_at = None

    def _step(self):
        self.calls += 1
        if self.dies_at is not None and self.calls == self.dies_at:
            raise Killed()

    def get_password(self, service, name):
        self._step()
        return self.items.get((service, name))

    def set_password(self, service, name, text):
        self._step()
        self.items[service, name] = text

    def delete_password(self, service, name):
        self._step()
        del self.items[service, name]

    def text(self):
        return "\n".join(self.items.values())


def _use_home(monkeypatch, home):
    """Point the SDK at ``home``, as the isolated_home fixture does."""
    home.mkdir(parents=True, exist_ok=True)
    aim_dir = home / ".aim"
    monkeypatch.setenv("HOME", str(home))
    monkeypatch.setenv("USERPROFILE", str(home))
    monkeypatch.setattr(credentials, "AIM_DIR", aim_dir)
    monkeypatch.setattr(credentials, "SDK_CREDENTIALS_FILE", aim_dir / "sdk_credentials.json")
    monkeypatch.setattr(credentials, "AGENTS_DIR", aim_dir / "agents")
    monkeypatch.setattr(credentials, "LEGACY_CREDENTIALS_FILE", aim_dir / "credentials.json")
    return aim_dir


def _use_store(monkeypatch, store):
    monkeypatch.setattr(keystore, "_key_store", store)
    return store


def _files_under(folder):
    return sorted(path for path in Path(folder).rglob("*") if path.is_file())


def _text_of_files(folder):
    return "\n".join(path.read_text(encoding="utf-8", errors="replace") for path in _files_under(folder))


def _can_sign(agent_name=AGENT_NAME):
    """The signature the stored agent makes of MESSAGE, or None when it cannot sign."""
    try:
        agent = AIMClient.from_credentials(agent_name)
    except FileNotFoundError:
        return None
    if agent.signing_key is None:
        return None
    return agent._sign_message(MESSAGE)


def _register(record):
    """Store an agent the way registration does, and a sign-in the way login does."""
    client._save_credentials(AGENT_NAME, dict(record))
    assert credentials.save_sdk_credentials(_sdk_token()) is True


# --- proof 1: a copy of the home folder's files is not a copy of the identity --


def test_a_copy_of_the_aim_folder_cannot_sign(isolated_home, tmp_path, monkeypatch, capsys):
    vault = Vault()
    _use_store(monkeypatch, SystemKeyStore(vault))
    record = _agent_record()
    _register(record)

    # The agent signs, with the key that was registered.
    assert _can_sign() == _signature(record["private_key"])
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("refresh")

    # The folder names the agent and the sign-in and holds neither secret.
    aim_dir = isolated_home / ".aim"
    names = sorted(path.relative_to(aim_dir).as_posix() for path in _files_under(aim_dir))
    assert names == ["agents/first-agent.json", "sdk_credentials.json", "sdk_credentials.json.lock"]
    on_disk = _text_of_files(aim_dir)
    assert record["private_key"] not in on_disk
    assert base64.b64decode(record["private_key"])[:32] not in b"".join(p.read_bytes() for p in _files_under(aim_dir))
    assert _made_up("refresh") not in on_disk
    assert record["private_key"] in vault.text() and _made_up("refresh") in vault.text()
    for path in (aim_dir / "agents" / "first-agent.json", aim_dir / "sdk_credentials.json"):
        assert json.loads(path.read_text())["type"] == "key_store_reference"
        assert oct(os.stat(path).st_mode & 0o777) == oct(0o600)

    # The whole folder, copied to a second home folder.
    second_home = tmp_path / "second-home"
    second_home.mkdir()
    shutil.copytree(aim_dir, second_home / ".aim")
    _use_home(monkeypatch, second_home)
    assert _files_under(second_home / ".aim") != []

    # On another machine: its own key store, which holds nothing of this agent.
    _use_store(monkeypatch, SystemKeyStore(Vault()))
    assert _can_sign() is None
    assert credentials.load_agent_credentials(AGENT_NAME) is None
    assert credentials.load_sdk_credentials() is None
    with pytest.raises(KeyNotInStore, match="a copy of the folder is not a copy of the keys"):
        keystore.get_key_store().read_agent_key(AGENT_NAME)

    # On the same machine, in a second home folder, with the same key store.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() is None
    assert credentials.load_sdk_credentials() is None

    # With the file backend, which reads what the files hold.
    _use_store(monkeypatch, FileKeyStore())
    assert _can_sign() is None
    assert credentials.load_sdk_credentials() is None
    with pytest.raises(KeyNotInStore, match="reference to a record in the system key store"):
        keystore.get_key_store().read_agent_key(AGENT_NAME)

    # The first home still signs.
    _use_home(monkeypatch, isolated_home)
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() == _signature(record["private_key"])
    assert record["private_key"] not in capsys.readouterr().err


def test_the_same_copy_can_sign_with_the_file_backend(isolated_home, tmp_path, monkeypatch):
    # What the test above would see if the key were in the folder: it is, here.
    _use_store(monkeypatch, FileKeyStore())
    record = _agent_record()
    _register(record)
    assert record["private_key"] in _text_of_files(isolated_home / ".aim")

    second_home = tmp_path / "second-home"
    second_home.mkdir()
    shutil.copytree(isolated_home / ".aim", second_home / ".aim")
    _use_home(monkeypatch, second_home)

    assert _can_sign() == _signature(record["private_key"])
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("refresh")


def test_sign_out_and_delete_leave_nothing_in_the_key_store(isolated_home, monkeypatch):
    vault = Vault()
    _use_store(monkeypatch, SystemKeyStore(vault))
    _register(_agent_record())
    assert vault.items != {}

    assert credentials.delete_agent_credentials(AGENT_NAME) is True
    assert keystore.get_key_store().delete_sdk_token() is True

    assert vault.items == {}
    assert not (isolated_home / ".aim" / "agents" / "first-agent.json").exists()
    assert not (isolated_home / ".aim" / "sdk_credentials.json").exists()
    assert credentials.list_agent_credentials() == []


# --- proof 2: no other write path exists ---------------------------------------

# Every call in the package, outside keystore.py, that can create or change a
# file or a key store entry, with what it writes. None writes an agent key, the
# SDK token or a refresh token to a file; run_command.py writes an agent key to
# a pipe, which is memory. A call that is not listed here fails the walk:
# a new secret is stored through the key store, and a new writer of something
# else is added to this list with what it writes.
_OTHER_WRITERS = {
    "attestation_cache.py:AttestationCache._save_cache":
        "the cache of attestations the server issued for MCP servers",
    "capability_detection.py:save_capabilities_config":
        "the list of capabilities an agent declares, at a path the caller names",
    "policy_command.py:_write":
        "the approved policy: the names and classes of the tools a developer approved",
    "run_command.py:_run_child":
        "the agent's key, to the pipe from os.pipe() the started program inherits; no file is opened",
    "secure_storage.py:SecureCredentialStorage._get_cipher":
        "the key of the encrypted copy earlier releases wrote, in the system keyring",
    "security_logging.py:SecurityLogger.configure":
        "the security log, which records events and no key or token",
    "telemetry/local_writer.py:_rotate_if_needed":
        "renames the local telemetry file when it is full",
    "telemetry/local_writer.py:write_correlated_record":
        "one telemetry record",
    "telemetry/relay.py:_load_or_create_salt":
        "the salt telemetry hashes identifiers with before they leave the machine",
    "telemetry/relay.py:_write_marker":
        "the marker that says telemetry relay was configured",
    "telemetry/relay.py:CorrelatedRelay._write_cursor":
        "how far into the telemetry file the relay has read",
    "tool_observation.py:ToolObservation.write":
        "the policy proposed from observed tool calls",
}

_OPEN_FLAGS_THAT_WRITE = ("O_WRONLY", "O_RDWR", "O_CREAT", "O_APPEND", "O_TRUNC")
_WRITE_METHODS = {"write_text", "write_bytes", "touch", "set_password"}
_WRITE_FUNCTIONS = {
    "mkstemp", "NamedTemporaryFile", "TemporaryFile", "SpooledTemporaryFile",
    "FileHandler", "RotatingFileHandler", "TimedRotatingFileHandler", "WatchedFileHandler",
}
_WRITE_CALLS_BY_OWNER = {
    "os": {"replace", "rename", "link", "symlink"},
    "shutil": {"copy", "copy2", "copyfile", "copytree", "move"},
    "sqlite3": {"connect"},
    "shelve": {"open"},
    "pickle": {"dump"},
}
_OPENS_NO_FILE = {"webbrowser"}


def _write_of(call):
    """What ``call`` writes with, or None when it writes nothing."""
    function = call.func
    name = function.attr if isinstance(function, ast.Attribute) else getattr(function, "id", None)
    owner = None
    if isinstance(function, ast.Attribute) and isinstance(function.value, ast.Name):
        owner = function.value.id
    if name in _WRITE_CALLS_BY_OWNER.get(owner, ()):
        return f"{owner}.{name}()"
    if name in _WRITE_METHODS or name in _WRITE_FUNCTIONS:
        return f"{name}()"
    if name != "open" or owner in _OPENS_NO_FILE:
        return None
    keywords = {keyword.arg: keyword.value for keyword in call.keywords}
    if owner == "os":
        flags = keywords.get("flags", call.args[1] if len(call.args) > 1 else None)
        spelled = ast.dump(flags) if flags is not None else ""
        if any(flag in spelled for flag in _OPEN_FLAGS_THAT_WRITE) or "O_RDONLY" not in spelled:
            return "os.open() for writing"
        return None
    # open(path, mode), io.open(path, mode) and codecs.open(path, mode) take the
    # mode second; path.open(mode) takes it first.
    position = 0 if isinstance(function, ast.Attribute) and owner not in ("io", "codecs") else 1
    mode = keywords.get("mode", call.args[position] if len(call.args) > position else ast.Constant("r"))
    if not (isinstance(mode, ast.Constant) and isinstance(mode.value, str)):
        return "open() with a mode the source does not spell out"
    if set(mode.value) & set("wax+"):
        return f"open(..., {mode.value!r})"
    return None


def _writes(module, package):
    """``(site, call)`` for each call in ``module`` that can create or change a
    file or a key store entry. A site is ``path/in/package.py:function``."""
    tree = ast.parse(module.read_text(encoding="utf-8"), filename=str(module))
    relative = module.relative_to(package).as_posix()

    def visit(node, scope):
        for child in ast.iter_child_nodes(node):
            inner = scope
            if isinstance(child, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
                inner = f"{scope}.{child.name}" if scope else child.name
            if isinstance(child, ast.Call):
                write = _write_of(child)
                if write:
                    yield f"{relative}:{scope or '<module>'}", write
            yield from visit(child, inner)

    return list(visit(tree, ""))


def _unlisted_writes(package):
    """The writes in ``package`` that are neither in keystore.py nor listed."""
    return sorted(
        f"{site} calls {write}"
        for module in sorted(Path(package).rglob("*.py"))
        if module.relative_to(package).as_posix() != KEY_STORE_MODULE
        for site, write in _writes(module, package)
        if site not in _OTHER_WRITERS
    )


def test_no_module_but_the_key_store_writes_a_file_that_is_not_listed():
    modules = sorted(PACKAGE_DIR.rglob("*.py"))
    assert PACKAGE_DIR / KEY_STORE_MODULE in modules
    assert len(modules) > 20

    assert _unlisted_writes(PACKAGE_DIR) == []

    # Every listed writer is still there: the list names no call that has gone.
    found = {site for module in modules for site, _ in _writes(module, PACKAGE_DIR)}
    assert sorted(set(_OTHER_WRITERS) - found) == []
    # And the walk sees the key store's own writes, so it can see one elsewhere.
    in_key_store = {write for _, write in _writes(PACKAGE_DIR / KEY_STORE_MODULE, PACKAGE_DIR)}
    assert {"mkstemp()", "os.replace()", "write_text()", "write_bytes()", "os.open() for writing"} <= in_key_store


def _package_copy(tmp_path):
    package = tmp_path / "aim_sdk"
    shutil.copytree(PACKAGE_DIR, package, ignore=shutil.ignore_patterns("__pycache__"))
    return package


def test_planted_fault_a_new_secret_written_straight_to_a_file_fails_the_walk(tmp_path):
    package = _package_copy(tmp_path)
    assert _unlisted_writes(package) == []

    # A later change adds a new kind of secret and writes it beside the others.
    (package / "session_keys.py").write_text(
        "import json\n"
        "from pathlib import Path\n"
        "def save_session_key(agent_name, session_key):\n"
        "    path = Path.home() / '.aim' / 'sessions' / (agent_name + '.json')\n"
        "    path.parent.mkdir(parents=True, exist_ok=True)\n"
        "    with open(path, 'w') as f:\n"
        "        json.dump({'session_key': session_key}, f)\n"
    )

    assert _unlisted_writes(package) == ["session_keys.py:save_session_key calls open(..., 'w')"]


@pytest.mark.parametrize("statement, call", [
    ("path.write_text(secret)", "write_text()"),
    ("path.write_bytes(secret)", "write_bytes()"),
    ("path.open('a').write(secret)", "open(..., 'a')"),
    ("open(path, mode).write(secret)", "open() with a mode the source does not spell out"),
    ("os.write(os.open(path, os.O_WRONLY | os.O_CREAT, 0o600), secret)", "os.open() for writing"),
    ("os.write(os.open(path, flags), secret)", "os.open() for writing"),
    ("os.replace(tempfile.mkstemp()[1], path)", "os.replace()"),
    ("shutil.copy(source, path)", "shutil.copy()"),
    ("keyring.set_password('aim', 'refresh', secret)", "set_password()"),
    ("sqlite3.connect(path).execute('insert into t values (?)', (secret,))", "sqlite3.connect()"),
])
def test_planted_fault_each_way_of_writing_is_seen_in_a_module_and_in_a_listed_one(tmp_path, statement, call):
    package = _package_copy(tmp_path)

    # In a new module.
    (package / "other.py").write_text(f"def keep(path, secret, mode, flags, source):\n    {statement}\n")
    assert f"other.py:keep calls {call}" in _unlisted_writes(package)
    (package / "other.py").unlink()

    # In a new function of a module that has a listed writer: the list names
    # the function that writes, not the module.
    with open(package / "attestation_cache.py", "a", encoding="utf-8") as f:
        f.write(f"\n\ndef keep(path, secret, mode, flags, source):\n    {statement}\n")
    assert f"attestation_cache.py:keep calls {call}" in _unlisted_writes(package)


def test_a_read_is_not_taken_for_a_write(tmp_path):
    package = tmp_path / "package"
    package.mkdir()
    (package / "reader.py").write_text(
        "import json, os, webbrowser\n"
        "def read(path, url):\n"
        "    webbrowser.open(url)\n"
        "    fd = os.open(path, os.O_RDONLY)\n"
        "    with open(path) as f, open(path, 'rb') as g, path.open('r') as h, path.open() as i:\n"
        "        return json.load(f), path.read_text(), 'a'.replace('a', 'b')\n"
    )

    assert _writes(package / "reader.py", package) == []


# --- proof 3: the move from the file backend, killed between its steps ---------


def _file_store(monkeypatch, home, record):
    """A home folder as the file backend left it: an agent and a sign-in."""
    _use_home(monkeypatch, home)
    _use_store(monkeypatch, FileKeyStore())
    _register(record)
    agent_file = home / ".aim" / "agents" / "first-agent.json"
    assert json.loads(agent_file.read_text())["private_key"] == record["private_key"]
    return agent_file


def _complete_copies(agent_file, vault, record):
    """Where a complete copy of the agent's key record is: the file, the key store."""
    found = []
    on_disk = json.loads(agent_file.read_text())
    if on_disk.get("private_key") == record["private_key"]:
        found.append("file")
    if on_disk.get("type") == "key_store_reference":
        stored = SystemKeyStore(Vault.__new__(Vault))
        stored.vault = SimpleNamespace(
            get_password=lambda service, name: vault.items.get((service, name)),
        )
        if stored._vault_read(stored._account(agent_file), agent_file)["private_key"] == record["private_key"]:
            found.append("key store")
    return found


def test_the_move_reads_writes_reads_back_and_only_then_replaces_the_file(isolated_home, monkeypatch, capsys):
    record = _agent_record()
    agent_file = _file_store(monkeypatch, isolated_home, record)
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    vault = Vault()
    steps = []
    replace = os.replace

    def watched_replace(source, target):
        steps.append(("the file is replaced", Path(target).name, record["private_key"] in vault.text()))
        return replace(source, target)

    monkeypatch.setattr(os, "replace", watched_replace)
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    capsys.readouterr()

    assert store.read_agent_key(AGENT_NAME)["private_key"] == record["private_key"]

    # The file was replaced once, after the key store held the record.
    assert steps == [("the file is replaced", "first-agent.json", True)]
    assert _complete_copies(agent_file, vault, record) == ["key store"]
    assert record["private_key"] not in _text_of_files(isolated_home / ".aim" / "agents")
    moved = [line for line in capsys.readouterr().err.splitlines() if line.startswith("Key store: moved")]
    assert len(moved) == 1 and str(agent_file) in moved[0]

    # The sign-in moves the same way the first time it is read.
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("refresh")
    assert json.loads(token_file.read_text())["type"] == "key_store_reference"
    assert _made_up("refresh") not in _text_of_files(isolated_home / ".aim")
    assert _can_sign() == _signature(record["private_key"])
    assert len([line for line in capsys.readouterr().err.splitlines() if line.startswith("Key store: moved")]) == 1

    # A second read moves nothing.
    steps.clear()
    assert store.read_agent_key(AGENT_NAME)["private_key"] == record["private_key"]
    assert steps == []
    assert "moved" not in capsys.readouterr().err


def test_planted_fault_the_move_is_killed_between_its_steps(tmp_path, monkeypatch, capsys):
    # How many calls a whole move makes of the key store.
    record = _agent_record()
    _file_store(monkeypatch, tmp_path / "whole", record)
    whole = Vault()
    _use_store(monkeypatch, SystemKeyStore(whole)).read_agent_key(AGENT_NAME)
    calls = whole.calls
    assert calls >= 6

    outcomes = []
    # Killed at each call of the key store in turn, and then at the step after
    # the last of them: the replacement of the file.
    for step in range(1, calls + 2):
        home = tmp_path / f"killed-at-{step}"
        agent_file = _file_store(monkeypatch, home, record)
        vault = Vault()
        store = _use_store(monkeypatch, SystemKeyStore(vault))
        with monkeypatch.context() as killing:
            if step <= calls:
                vault.dies_at = step
            else:
                def killed(*args, **kwargs):
                    raise Killed()
                killing.setattr(keystore, "_write_private_json", killed)
            with pytest.raises(Killed):
                store.read_agent_key(AGENT_NAME)
        vault.dies_at = None

        # What the kill left: one complete copy, in the file, and never none.
        copies = _complete_copies(agent_file, vault, record)
        assert copies == ["file"], f"killed at step {step}: {copies}"
        outcomes.append(bool(vault.items))

        # The next start: the agent signs, and the move is finished.
        _use_store(monkeypatch, SystemKeyStore(vault))
        assert _can_sign() == _signature(record["private_key"]), f"killed at step {step}"
        assert _complete_copies(agent_file, vault, record) == ["key store"], f"killed at step {step}"
        assert record["private_key"] not in _text_of_files(home / ".aim" / "agents")
        # Nothing of the interrupted attempt is left beside the finished record.
        account = store._account(agent_file)
        header = json.loads(vault.items[keystore.SYSTEM_SERVICE, account])
        entries = [name for _, name in vault.items if name == account or name.startswith(account + "#")]
        assert len(entries) == 1 + header["parts"], f"killed at step {step}: {entries}"

    # The kills covered a key store still empty and one already holding the record.
    assert outcomes[0] is False and outcomes[-1] is True


def test_planted_fault_a_kill_after_the_file_is_replaced_leaves_the_key_store_copy(tmp_path, monkeypatch):
    record = _agent_record()
    agent_file = _file_store(monkeypatch, tmp_path / "home", record)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    replace = os.replace

    def replaced_then_killed(source, target):
        replace(source, target)
        raise Killed()

    with monkeypatch.context() as killing:
        killing.setattr(os, "replace", replaced_then_killed)
        with pytest.raises(Killed):
            store.read_agent_key(AGENT_NAME)

    assert _complete_copies(agent_file, vault, record) == ["key store"]
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() == _signature(record["private_key"])


def test_a_key_store_that_refuses_the_record_leaves_the_file_and_says_so(isolated_home, monkeypatch, capsys):
    record = _agent_record()
    agent_file = _file_store(monkeypatch, isolated_home, record)

    class Refusing(Vault):
        def set_password(self, service, name, text):
            raise RuntimeError("the key store is locked")

    vault = Refusing()
    _use_store(monkeypatch, SystemKeyStore(vault))
    capsys.readouterr()

    assert _can_sign() == _signature(record["private_key"])

    assert _complete_copies(agent_file, vault, record) == ["file"]
    # Said once for the file, however often it is read.
    assert _can_sign() == _signature(record["private_key"])
    said = [line for line in capsys.readouterr().err.splitlines() if line.startswith("Key store:")]
    # One line for the agent's file and one for the sign-in the client reads.
    assert len(said) == 2
    said = [line for line in said if str(agent_file) in line]
    assert len(said) == 1
    assert "could not move" in said[0] and "the key store is locked" in said[0] and "The file is unchanged" in said[0]

    # A new record is not written to a file in its place.
    with pytest.raises(OSError, match="the key store is locked"):
        keystore.get_key_store().write_agent_key("second-agent", _agent_record())
    assert not (isolated_home / ".aim" / "agents" / "second-agent.json").exists()


def test_the_legacy_file_moves_too(isolated_home, monkeypatch):
    record = _agent_record()
    aim_dir = _use_home(monkeypatch, isolated_home)
    aim_dir.mkdir()
    legacy = aim_dir / "credentials.json"
    legacy.write_text(json.dumps({AGENT_NAME: record}), encoding="utf-8")
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))

    store.move_file_store()

    assert json.loads(legacy.read_text())["type"] == "key_store_reference"
    assert record["private_key"] not in _text_of_files(aim_dir)
    assert store.read_legacy(encoding="utf-8") == {AGENT_NAME: record}
    assert _can_sign() == _signature(record["private_key"])


# --- proof 4: no key store available -------------------------------------------


def _decide_again(monkeypatch, setting=None):
    """Forget the decision made for the test session; the next use decides."""
    monkeypatch.setattr(keystore, "_key_store", None)
    monkeypatch.setattr(keystore, "_key_store_status", None)
    monkeypatch.setattr(keystore, "_say_decision", True)
    if setting is None:
        monkeypatch.delenv(keystore.KEY_STORE_ENV, raising=False)
    else:
        monkeypatch.setenv(keystore.KEY_STORE_ENV, setting)


def _key_store_lines(text):
    return [line for line in text.splitlines() if line.startswith("Key store:")]


def test_with_no_key_store_available_the_file_backend_is_used_and_one_line_says_so(isolated_home, monkeypatch, capsys):
    _decide_again(monkeypatch)
    # A machine where the keyring package is not installed.
    monkeypatch.setitem(sys.modules, "keyring", None)
    record = _agent_record()

    _register(record)
    assert _can_sign() == _signature(record["private_key"])
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("refresh")

    lines = _key_store_lines(capsys.readouterr().err)
    aim_dir = isolated_home / ".aim"
    assert lines == [
        f"Key store: files under {aim_dir}, because no system key store is available "
        f"(the keyring package is not installed). Agent keys and the SDK token are JSON files "
        f"there that only their owner can read."
    ]
    assert isinstance(keystore.get_key_store(), FileKeyStore)
    assert not isinstance(keystore.get_key_store(), SystemKeyStore)
    assert json.loads((aim_dir / "agents" / "first-agent.json").read_text())["private_key"] == record["private_key"]
    status = keystore.key_store_status()
    assert status["backend"] == "file" and status["line"] == lines[0]
    assert status["reason"] == "no system key store is available: the keyring package is not installed"

    # The status command prints the same line.
    cli.status(SimpleNamespace(json=False))
    assert lines[0] in capsys.readouterr().out.splitlines()


def _fake_keyring(monkeypatch, vault, module="keyring.backends.macOS", broken=None):
    """Put a keyring package in place whose backend is ``vault``."""
    backend = type("Keyring", (), {"__module__": module})()

    def call(name):
        def made(*args):
            if broken:
                raise RuntimeError(broken)
            return getattr(vault, name)(*args)
        return made

    fake = types.ModuleType("keyring")
    fake.get_keyring = lambda: backend
    fake.get_password = call("get_password")
    fake.set_password = call("set_password")
    fake.delete_password = call("delete_password")
    monkeypatch.setitem(sys.modules, "keyring", fake)
    return fake


@pytest.mark.parametrize("module, broken, why", [
    ("keyring.backends.fail", None, "this session has no key store the keyring package can reach"),
    ("keyring.backends.null", None, "this session has no key store the keyring package can reach"),
    ("keyrings.alt.file", None,
     "the only backend is keyrings.alt.file.Keyring, which keeps what it is given in a file"),
    ("keyring.backends.SecretService", "no D-Bus session",
     "keyring.backends.SecretService.Keyring did not store a probe record: no D-Bus session"),
])
def test_a_session_whose_key_store_cannot_be_used_gets_the_file_backend_and_the_reason(
    isolated_home, monkeypatch, capsys, module, broken, why
):
    _decide_again(monkeypatch)
    vault = Vault()
    _fake_keyring(monkeypatch, vault, module, broken)
    record = _agent_record()

    _register(record)

    assert _can_sign() == _signature(record["private_key"])
    lines = _key_store_lines(capsys.readouterr().err)
    assert len(lines) == 1
    assert lines[0].startswith(f"Key store: files under {isolated_home / '.aim'}, because no system key store")
    assert f"({why})" in lines[0]
    assert vault.items == {}
    assert record["private_key"] in _text_of_files(isolated_home / ".aim")


def test_told_to_use_the_system_key_store_the_sdk_does_not_write_files_instead(isolated_home, monkeypatch, capsys):
    _decide_again(monkeypatch, "system")
    monkeypatch.setitem(sys.modules, "keyring", None)

    with pytest.raises(KeyStoreUnavailable, match="AIM_KEY_STORE=system, and no system key store is available"):
        keystore.get_key_store().write_agent_key(AGENT_NAME, _agent_record())

    assert not (isolated_home / ".aim").exists()
    assert _key_store_lines(capsys.readouterr().err) == []

    _decide_again(monkeypatch, "keychain")
    with pytest.raises(KeyStoreUnavailable, match="names no key store"):
        keystore.get_key_store().write_agent_key(AGENT_NAME, _agent_record())
    assert not (isolated_home / ".aim").exists()


# --- the backend is decided once, said in one line, and read by status ---------


def test_the_system_key_store_is_chosen_when_it_stores_a_probe_and_said_once(isolated_home, monkeypatch, capsys):
    _decide_again(monkeypatch)
    vault = Vault()
    _fake_keyring(monkeypatch, vault)
    record = _agent_record()

    # Nothing stored, nothing decided: no key store was asked for anything.
    assert credentials.load_sdk_credentials() is None
    assert credentials.list_agent_credentials() == []
    assert credentials.load_agent_credentials(AGENT_NAME) is None
    assert vault.calls == 0
    assert keystore.key_store_status()["backend"] is None
    assert keystore.key_store_status()["line"].startswith("Key store: not chosen yet, because nothing is stored")
    assert _key_store_lines(capsys.readouterr().err) == []

    _register(record)
    assert _can_sign() == _signature(record["private_key"])
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("refresh")
    assert [agent["name"] for agent in credentials.list_agent_credentials()] == [AGENT_NAME]

    aim_dir = isolated_home / ".aim"
    lines = _key_store_lines(capsys.readouterr().err)
    assert lines == [
        f"Key store: the system key store (keyring.backends.macOS.Keyring). Agent keys and the SDK token "
        f"are kept there; the files under {aim_dir} hold references to them."
    ]
    store = keystore.get_key_store()
    assert isinstance(store, SystemKeyStore) and keystore.get_key_store() is store
    assert record["private_key"] not in _text_of_files(aim_dir)
    assert record["private_key"] in vault.text()
    # The probe that proved the key store works is gone from it.
    assert [name for _, name in vault.items if name.startswith("probe")] == []
    status = keystore.key_store_status()
    assert (status["backend"], status["name"], status["line"]) == (
        "system", "keyring.backends.macOS.Keyring", lines[0])

    # The status command prints the line and lists the agent.
    cli.status(SimpleNamespace(json=False))
    printed = capsys.readouterr()
    assert lines[0] in printed.out.splitlines()
    assert "first-agent" in printed.out
    assert record["private_key"] not in printed.out + printed.err


def test_status_json_stays_one_object_and_says_nothing_else(isolated_home, monkeypatch, capsys):
    _decide_again(monkeypatch)
    _fake_keyring(monkeypatch, Vault())
    (isolated_home / ".aim").mkdir()
    (isolated_home / ".aim" / "sdk_credentials.json").write_text(json.dumps(dict(_sdk_token(), type="sdk_oauth")))

    cli.status(SimpleNamespace(json=True))

    printed = capsys.readouterr()
    assert set(json.loads(printed.out)) == {"authenticated", "server", "user", "credentialsPath", "tokenState"}
    # The decision is not said here; the sign-in an earlier run left in a file
    # was moved, which is said once, on stderr.
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    assert printed.err.splitlines() == [
        f"Key store: moved {token_file} to the system key store (keyring.backends.macOS.Keyring). "
        f"The file now holds a reference and no key or token."
    ]
    assert keystore.key_store_status()["backend"] == "system"
    cli.status(SimpleNamespace(json=True))
    printed = capsys.readouterr()
    assert json.loads(printed.out)["credentialsPath"] == str(token_file) and printed.err == ""


def test_a_file_setting_names_the_file_backend_and_the_line_says_why(isolated_home, monkeypatch, capsys):
    _decide_again(monkeypatch, "file")
    vault = Vault()
    _fake_keyring(monkeypatch, vault)

    _register(_agent_record())

    assert _key_store_lines(capsys.readouterr().err) == [
        f"Key store: files under {isolated_home / '.aim'}, because AIM_KEY_STORE=file. Agent keys and the "
        f"SDK token are JSON files there that only their owner can read."
    ]
    assert vault.calls == 0
    assert keystore.key_store_status()["reason"] == "AIM_KEY_STORE=file"


# --- the stored record names its algorithm, and an older suite still loads -----


def _header(vault, store, agent_name):
    return json.loads(vault.items[keystore.SYSTEM_SERVICE, store._account(store.agent_key_location(agent_name))])


def test_a_stored_record_names_its_algorithm_and_every_suite_loads(isolated_home, monkeypatch):
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))

    # An Ed25519 record, as every release so far writes it: it names no algorithm.
    classical = dict(_agent_record(), name="classical")
    store.write_agent_key("classical", classical)
    assert _header(vault, store, "classical")["algorithm"] == "Ed25519"
    assert _header(vault, store, "classical")["kind"] == "agent-key"

    # A hybrid record: a classical key and a post-quantum key, both software
    # keys the record holds. The key is filler of the length of an ML-DSA-65
    # private key in base64; no part of this test signs with it.
    post_quantum = base64.b64encode(os.urandom(4032)).decode("ascii")
    hybrid = dict(_agent_record(), name="hybrid", algorithm="Ed25519+ML-DSA-65", pqc_private_key=post_quantum)
    store.write_agent_key("hybrid", hybrid)
    header = _header(vault, store, "hybrid")
    assert header["algorithm"] == "Ed25519+ML-DSA-65"
    assert header["parts"] > 5
    assert all(len(text) <= keystore.SYSTEM_PART_CHARS for text in vault.items.values())
    assert store.read_agent_key("hybrid") == hybrid
    assert post_quantum not in _text_of_files(isolated_home / ".aim")

    # An algorithm this SDK has never heard of is stored and returned as given.
    later = dict(_agent_record(), name="later", algorithm="a-suite-of-a-later-release")
    store.write_agent_key("later", later)
    assert _header(vault, store, "later")["algorithm"] == "a-suite-of-a-later-release"
    assert store.read_agent_key("later") == later

    # The classical record still loads beside them, and signs.
    assert store.read_agent_key("classical") == classical
    assert _can_sign("classical") == _signature(classical["private_key"])
    assert sorted(record["name"] for _, record in store.agent_keys()) == ["classical", "hybrid", "later"]

    # A header written before headers named an algorithm still loads.
    account = store._account(store.agent_key_location("classical"))
    older = _header(vault, store, "classical")
    del older["algorithm"]
    vault.items[keystore.SYSTEM_SERVICE, account] = json.dumps(older)
    assert store.read_agent_key("classical") == classical

    # Replacing the hybrid key with one of another suite leaves no part of the old.
    replaced = dict(_agent_record(), name="hybrid", algorithm="Ed25519")
    store.write_agent_key("hybrid", replaced)
    assert store.read_agent_key("hybrid") == replaced
    assert post_quantum[:200] not in vault.text()
    assert _header(vault, store, "hybrid")["parts"] == 1


def test_a_record_that_does_not_match_its_checksum_is_not_returned(isolated_home, monkeypatch):
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    store.write_agent_key(AGENT_NAME, _agent_record())
    part = next(name for name in vault.items if "#" in name[1])
    vault.items[part] = vault.items[part][:-1]

    with pytest.raises(OSError, match="does not match its checksum"):
        store.read_agent_key(AGENT_NAME)
    assert _can_sign() is None


def test_the_keyring_package_as_installed_is_asked_the_way_the_backend_asks_it(isolated_home, monkeypatch, capsys):
    # The real keyring package, with a backend of this test's in place of the
    # machine's: the choice, the probe and a round trip go through its API.
    keyring = pytest.importorskip("keyring")
    backend_module = pytest.importorskip("keyring.backend")
    held = {}

    class InMemory(backend_module.KeyringBackend):
        priority = 1

        def get_password(self, service, username):
            return held.get((service, username))

        def set_password(self, service, username, password):
            held[service, username] = password

        def delete_password(self, service, username):
            del held[service, username]

    before = keyring.get_keyring()
    keyring.set_keyring(InMemory())
    try:
        _decide_again(monkeypatch)
        record = _agent_record()
        _register(record)

        assert isinstance(keystore.get_key_store(), SystemKeyStore)
        assert _can_sign() == _signature(record["private_key"])
        assert record["private_key"] in "\n".join(held.values())
        assert record["private_key"] not in _text_of_files(isolated_home / ".aim")
        assert len(_key_store_lines(capsys.readouterr().err)) == 1
        assert credentials.delete_agent_credentials(AGENT_NAME) is True
        assert keystore.get_key_store().delete_sdk_token() is True
        assert held == {}
    finally:
        keyring.set_keyring(before)


# --- two processes that start together -----------------------------------------


def test_two_processes_that_probe_the_key_store_together_both_find_it(isolated_home, monkeypatch):
    vault = Vault()
    fake = _fake_keyring(monkeypatch, vault)
    get_password, set_password = fake.get_password, fake.set_password
    probes, second = [], []

    def noted(service, name, text):
        probes.append(name)
        set_password(service, name, text)

    def a_second_process_probes_first(service, name):
        # Between the first process's write of its probe and its read of it, a
        # second process stores, reads and deletes a probe of its own.
        if not second:
            second.append(None)
            second[0] = keystore._system_vault()
        return get_password(service, name)

    fake.set_password = noted
    fake.get_password = a_second_process_probes_first

    first = keystore._system_vault()

    assert (first[0], first[2]) == (fake, None)
    assert (second[0][0], second[0][2]) == (fake, None)
    # Each probed under a name of its own, and neither left its probe behind.
    assert len(probes) == 2 and probes[0] != probes[1]
    assert vault.items == {}


def test_a_probe_the_key_store_cannot_read_back_is_not_left_in_it(isolated_home, monkeypatch):
    vault = Vault()
    fake = _fake_keyring(monkeypatch, vault)

    def unreadable(service, name):
        raise RuntimeError("the key store is locked")

    fake.get_password = unreadable

    found = keystore._system_vault()

    assert found[0] is None and "did not store a probe record: the key store is locked" in found[2]
    assert vault.items == {}


# --- a delete the key store does not carry out ---------------------------------


class Failing(Vault):
    """A key store whose call named in ``fails`` raises, from its ``after``-th use on."""

    def __init__(self):
        super().__init__()
        self.fails = None
        self.after = 1
        self.used = 0

    def _failing(self, call):
        if self.fails == call:
            self.used += 1
            if self.used >= self.after:
                raise RuntimeError("the key store is locked")

    def get_password(self, service, name):
        self._failing("get_password")
        return super().get_password(service, name)

    def delete_password(self, service, name):
        self._failing("delete_password")
        super().delete_password(service, name)


def _is_reference_file(path):
    return json.loads(path.read_text())["type"] == "key_store_reference"


@pytest.mark.parametrize("call", ["get_password", "delete_password"])
def test_a_delete_the_key_store_does_not_carry_out_raises_and_keeps_the_reference(
    isolated_home, monkeypatch, call
):
    vault = Failing()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    record = _agent_record()
    _register(record)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    held = dict(vault.items)

    vault.fails = call
    with pytest.raises(OSError, match="the key store is locked"):
        store.delete_agent_key(AGENT_NAME)
    assert credentials.delete_agent_credentials(AGENT_NAME) is False
    with pytest.raises(OSError, match="the key store is locked"):
        store.delete_sdk_token()

    # Nothing is reported as deleted: the key store holds what it held, and the
    # references to it are where they were.
    assert vault.items == held
    assert record["private_key"] in vault.text() and _made_up("refresh") in vault.text()
    assert _is_reference_file(agent_file) and _is_reference_file(token_file)

    # Once the key store answers, the same deletes remove everything.
    vault.fails = None
    assert _can_sign() == _signature(record["private_key"])
    assert credentials.delete_agent_credentials(AGENT_NAME) is True
    assert store.delete_sdk_token() is True
    assert vault.items == {}
    assert not agent_file.exists() and not token_file.exists()


def test_a_delete_that_fails_part_way_can_be_finished(isolated_home, monkeypatch):
    vault = Failing()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    # A record too long for one entry of the key store.
    record = dict(_agent_record(), note="n" * (3 * keystore.SYSTEM_PART_CHARS))
    store.write_agent_key(AGENT_NAME, record)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    account = store._account(agent_file)
    assert json.loads(vault.items[keystore.SYSTEM_SERVICE, account])["parts"] >= 3

    # The key store removes one entry and refuses the next.
    vault.fails, vault.after = "delete_password", 2
    with pytest.raises(OSError, match="the key store is locked"):
        store.delete_agent_key(AGENT_NAME)

    # What is left can still be found: the reference, and the header that
    # names the entries not yet removed.
    assert _is_reference_file(agent_file)
    assert (keystore.SYSTEM_SERVICE, account) in vault.items
    assert len(vault.items) >= 3

    vault.fails = None
    assert store.delete_agent_key(AGENT_NAME) is True
    assert vault.items == {}
    assert not agent_file.exists()


def test_sign_out_is_not_reported_when_the_key_store_keeps_the_token(isolated_home, monkeypatch, capsys):
    from aim_sdk import oauth

    vault = Failing()
    _use_store(monkeypatch, SystemKeyStore(vault))
    _register(_agent_record())
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)

    def the_server_revokes(url, **kwargs):
        body = {"message": "Logged out successfully", "revoked": {"accessToken": True, "refreshToken": True}}
        return SimpleNamespace(status_code=200, content=json.dumps(body).encode(), text=json.dumps(body),
                               json=lambda: body)

    monkeypatch.setattr(oauth.requests, "post", the_server_revokes)
    capsys.readouterr()

    vault.fails = "delete_password"
    assert cli.logout(SimpleNamespace()) == 1

    said = capsys.readouterr()
    assert "could not be removed" in said.err and "the key store is locked" in said.err
    assert "were cleared" not in said.out + said.err
    assert "Signed out" not in said.out + said.err
    assert _made_up("refresh") in vault.text()
    assert _is_reference_file(token_file)

    vault.fails = None
    cli.logout(SimpleNamespace())
    assert "were cleared" in capsys.readouterr().out
    assert _made_up("refresh") not in vault.text()
    assert not token_file.exists()


# --- the SDK token is moved under its lock -------------------------------------


def _token_left_in_a_file(monkeypatch, home):
    """A sign-in as the file backend left it: the token file and what it holds."""
    _file_store(monkeypatch, home, _agent_record())
    token_file = home / ".aim" / "sdk_credentials.json"
    stored = json.loads(token_file.read_text())
    assert stored["refreshToken"] == _made_up("refresh")
    return token_file, stored


def _after_the_first_read_of(monkeypatch, token_file, happens):
    """Run ``happens`` once, between a read of the token file and what the reader does next."""
    read_json = keystore._read_json
    done = []

    def read(path, encoding):
        data = read_json(path, encoding)
        if Path(path) == token_file and not done:
            done.append(path)
            happens()
        return data

    monkeypatch.setattr(keystore, "_read_json", read)


def test_a_token_stored_while_this_process_read_the_file_is_not_replaced_by_the_one_before_it(
    isolated_home, monkeypatch, capsys
):
    token_file, before = _token_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    rotated = dict(before, refreshToken=_made_up("rotated"))
    # Another process refreshes the token, under the lock, after this one has
    # read the file and before it moves what it read.
    _after_the_first_read_of(monkeypatch, token_file, lambda: SystemKeyStore(vault).write_sdk_token(rotated))

    assert store.read_sdk_token() == rotated

    assert SystemKeyStore(vault).read_sdk_token() == rotated
    assert _is_reference_file(token_file)
    assert _made_up("refresh") not in vault.text()
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("rotated")


def test_a_token_deleted_while_this_process_read_the_file_is_not_stored_again(isolated_home, monkeypatch):
    token_file, _before = _token_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    # Another process signs out after this one has read the file.
    _after_the_first_read_of(monkeypatch, token_file, token_file.unlink)

    with pytest.raises(FileNotFoundError):
        store.read_sdk_token()

    assert vault.items == {}
    assert not token_file.exists()


def test_the_token_is_not_moved_while_another_holder_has_its_lock(isolated_home, monkeypatch, capsys):
    token_file, before = _token_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    monkeypatch.setattr(keystore, "SDK_TOKEN_MOVE_LOCK_WAIT", 0.2)
    capsys.readouterr()
    holding, release = threading.Event(), threading.Event()

    def hold():
        with FileKeyStore().sdk_token_lock():
            holding.set()
            release.wait(30)

    holder = threading.Thread(target=hold)
    holder.start()
    try:
        assert holding.wait(10)
        # The read is answered from the file, and nothing is written anywhere.
        assert store.read_sdk_token() == before
        assert store.read_sdk_token() == before
        assert vault.items == {}
        assert json.loads(token_file.read_text()) == before
    finally:
        release.set()
        holder.join()
    said = [line for line in _key_store_lines(capsys.readouterr().err) if str(token_file) in line]
    assert len(said) == 1
    assert "could not move" in said[0] and "The file is unchanged" in said[0]

    # The lock is free: the next read moves the token.
    assert store.read_sdk_token() == before
    assert _is_reference_file(token_file)
    assert SystemKeyStore(vault).read_sdk_token() == before


def test_first_uses_at_the_same_moment_leave_one_complete_token(isolated_home, monkeypatch, capsys):
    token_file, before = _token_left_in_a_file(monkeypatch, isolated_home)

    class Slow(Vault):
        """A key store whose every call gives the other threads time to run."""

        def _step(self):
            time.sleep(0.002)

    vault = Slow()
    capsys.readouterr()
    together = threading.Barrier(6)
    read, failed = [], []

    def first_use():
        store = SystemKeyStore(vault)
        together.wait(10)
        try:
            read.append(store.read_sdk_token())
        except BaseException as e:  # noqa: BLE001 - reported below, in the test's thread
            failed.append(e)

    threads = [threading.Thread(target=first_use) for _ in range(6)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()

    assert failed == []
    assert read == [before] * 6
    # One of them moved the token and the others read what it stored.
    said = [line for line in _key_store_lines(capsys.readouterr().err) if str(token_file) in line]
    assert len(said) == 1 and "moved" in said[0] and "could not" not in said[0]
    assert _is_reference_file(token_file)
    store = SystemKeyStore(vault)
    assert store.read_sdk_token() == before
    # The key store holds that one record whole, and nothing of another write.
    account = store._account(token_file)
    header = json.loads(vault.items[keystore.SYSTEM_SERVICE, account])
    assert sorted(name for _, name in vault.items) == sorted(
        [account] + [f"{account}#{header['generation']}#{index}" for index in range(header["parts"])]
    )


# --- an agent's key record is moved, written and deleted under its own lock ----


def _agent_left_in_a_file(monkeypatch, home):
    """An agent as the file backend left it: its key file and the record it holds."""
    record = _agent_record()
    agent_file = _file_store(monkeypatch, home, record)
    return agent_file, json.loads(agent_file.read_text())


def _moved_lines(text, path):
    return [line for line in _key_store_lines(text) if line.startswith("Key store: moved") and str(path) in line]


def _whole_record_and_nothing_else(vault, agent_file):
    """Whether the key store holds one whole record for the file and no other entry of it."""
    store = SystemKeyStore(vault)
    account = store._account(agent_file)
    header = json.loads(vault.items[keystore.SYSTEM_SERVICE, account])
    held = sorted(name for _, name in vault.items if name == account or name.startswith(account + "#"))
    return held == sorted([account] + [f"{account}#{header['generation']}#{index}" for index in range(header["parts"])])


def _lock_files(folder):
    return [path for path in _files_under(folder) if path.name.endswith(".lock") and path.parent.name == "agents"]


def test_an_agent_key_another_process_moved_while_this_one_read_the_file_is_not_written_again(
    isolated_home, monkeypatch, capsys
):
    agent_file, before = _agent_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    capsys.readouterr()
    after_the_other = {}

    def another_process_moves_the_key():
        assert SystemKeyStore(vault).read_agent_key(AGENT_NAME) == before
        after_the_other.update(vault.items)

    # Another process makes the whole move after this one has read the file
    # and before it has the record's lock.
    _after_the_first_read_of(monkeypatch, agent_file, another_process_moves_the_key)

    assert store.read_agent_key(AGENT_NAME) == before

    # This process read what the other stored and wrote nothing over it.
    assert after_the_other != {} and vault.items == after_the_other
    assert len(_moved_lines(capsys.readouterr().err, agent_file)) == 1
    assert _is_reference_file(agent_file)
    assert _whole_record_and_nothing_else(vault, agent_file)
    assert _can_sign() == _signature(before["private_key"])
    assert _lock_files(isolated_home / ".aim") == []


def test_an_agent_key_deleted_while_this_process_read_the_file_is_not_stored_again(isolated_home, monkeypatch):
    agent_file, _before = _agent_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    # Another process deletes the agent after this one has read its file.
    _after_the_first_read_of(
        monkeypatch, agent_file, lambda: SystemKeyStore(vault).delete_agent_key(AGENT_NAME))

    with pytest.raises(FileNotFoundError):
        store.read_agent_key(AGENT_NAME)

    assert vault.items == {}
    assert not agent_file.exists()
    assert _can_sign() is None


@contextmanager
def _no_lock(self, path, timeout=None):
    """What ``SystemKeyStore._record_locked`` is with the lock taken away."""
    yield


@pytest.mark.parametrize("locked", [True, False], ids=["under-the-lock", "planted-fault-no-lock"])
def test_a_second_first_use_waits_for_the_lock_and_with_the_lock_taken_away_both_write_the_key(
    isolated_home, monkeypatch, capsys, locked
):
    agent_file, before = _agent_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    monkeypatch.setattr(keystore, "RECORD_MOVE_LOCK_WAIT", 0.2)
    if not locked:
        monkeypatch.setattr(SystemKeyStore, "_record_locked", _no_lock)
    capsys.readouterr()
    this_thread = threading.current_thread()
    read_json = keystore._read_json
    reads, other = [], {}

    def another_process_uses_the_key_first():
        try:
            other["read"] = SystemKeyStore(vault).read_agent_key(AGENT_NAME)
            other["key store"] = dict(vault.items)
        except BaseException as e:  # noqa: BLE001 - reported below, in the test's thread
            other["failed"] = e

    def read(path, encoding):
        data = read_json(path, encoding)
        if Path(path) == agent_file and threading.current_thread() is this_thread:
            reads.append(path)
            if len(reads) == 2:
                # This process has read the file a second time, as it does
                # once it holds the lock, and is about to move what it read:
                # a second process first uses the same key at that moment.
                second = threading.Thread(target=another_process_uses_the_key_first)
                second.start()
                second.join()
        return data

    monkeypatch.setattr(keystore, "_read_json", read)

    assert store.read_agent_key(AGENT_NAME) == before

    said = capsys.readouterr().err
    assert "failed" not in other and other["read"] == before
    assert len(reads) == 2
    if locked:
        # The second process did not get the lock: it wrote nothing, said so,
        # and was answered from the file, which was still the whole record.
        assert other["key store"] == {}
        assert len(_moved_lines(said, agent_file)) == 1
        assert len([line for line in _key_store_lines(said) if "could not move" in line]) == 1
    else:
        # The fault the lock keeps out: both processes wrote the record, the
        # second over what the first had stored and read back.
        assert other["key store"] != {}
        assert len(_moved_lines(said, agent_file)) == 2
        assert vault.items != other["key store"]
    assert _is_reference_file(agent_file)
    assert _whole_record_and_nothing_else(vault, agent_file)


def test_first_uses_of_an_agent_key_at_the_same_moment_leave_one_complete_key(isolated_home, monkeypatch, capsys):
    agent_file, before = _agent_left_in_a_file(monkeypatch, isolated_home)

    class Slow(Vault):
        """A key store whose every call gives the other threads time to run."""

        def _step(self):
            time.sleep(0.002)

    vault = Slow()
    capsys.readouterr()
    together = threading.Barrier(6)
    read, failed = [], []

    def first_use():
        store = SystemKeyStore(vault)
        together.wait(10)
        try:
            read.append(store.read_agent_key(AGENT_NAME))
        except BaseException as e:  # noqa: BLE001 - reported below, in the test's thread
            failed.append(e)

    threads = [threading.Thread(target=first_use) for _ in range(6)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()

    assert failed == []
    assert read == [before] * 6
    # One of them moved the key and the others read what it stored.
    said = [line for line in _key_store_lines(capsys.readouterr().err) if str(agent_file) in line]
    assert len(said) == 1 and "moved" in said[0] and "could not" not in said[0]
    assert _is_reference_file(agent_file)
    assert _whole_record_and_nothing_else(vault, agent_file)
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() == _signature(before["private_key"])
    assert _lock_files(isolated_home / ".aim") == []


# Two real processes share a key store that is a folder: one file an entry,
# named by the entry's name in hexadecimal. Every call takes a few
# milliseconds, as a call of a system key store does, so that the two moves
# would overlap if nothing kept them apart.
AGENT_FIRST_USE_CHILD = textwrap.dedent(
    """
    import json, os, sys, time
    from pathlib import Path
    from aim_sdk import keystore

    class FolderVault:
        def __init__(self, folder):
            self.folder = Path(folder)

        def _file(self, service, name):
            return self.folder / (service + "/" + name).encode("utf-8").hex()

        def get_password(self, service, name):
            time.sleep(0.005)
            try:
                return self._file(service, name).read_text(encoding="utf-8")
            except FileNotFoundError:
                return None

        def set_password(self, service, name, text):
            time.sleep(0.005)
            target = self._file(service, name)
            written = target.with_name(target.name + "." + str(os.getpid()))
            written.write_text(text, encoding="utf-8")
            os.replace(written, target)

        def delete_password(self, service, name):
            time.sleep(0.005)
            self._file(service, name).unlink()

    folder, go, ready, agent_name = sys.argv[1:5]
    store = keystore.SystemKeyStore(FolderVault(folder))
    Path(ready).write_text("ready")
    deadline = time.monotonic() + 30
    while not Path(go).exists() and time.monotonic() < deadline:
        time.sleep(0.001)
    print("RESULT " + json.dumps(store.read_agent_key(agent_name)), flush=True)
    """
)


def test_two_processes_that_first_use_an_agent_key_together_leave_one_complete_key(tmp_path, monkeypatch):
    home = tmp_path / "home"
    agent_file, before = _agent_left_in_a_file(monkeypatch, home)
    folder = tmp_path / "key-store"
    folder.mkdir()
    env = {k: v for k, v in os.environ.items() if "proxy" not in k.lower()}
    env.update(HOME=str(home), USERPROFILE=str(home), PYTHONPATH=str(PACKAGE_DIR.parent))

    go = tmp_path / "go"
    processes = []
    for n in range(2):
        ready = tmp_path / f"ready-{n}"
        process = subprocess.Popen(
            [sys.executable, "-c", AGENT_FIRST_USE_CHILD, str(folder), str(go), str(ready), AGENT_NAME],
            env=env, cwd=str(tmp_path), stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        )
        processes.append((process, ready))
    deadline = time.monotonic() + 60
    while not all(ready.exists() for _, ready in processes) and time.monotonic() < deadline:
        time.sleep(0.01)
    go.write_text("go")

    said = ""
    for process, _ in processes:
        out, err = process.communicate(timeout=120)
        assert process.returncode == 0, err
        said += err
        # Each process was given the whole key record.
        line = next(line for line in out.splitlines() if line.startswith("RESULT "))
        assert json.loads(line[len("RESULT "):]) == before

    # One process moved the key; the other waited for it and read what it stored.
    assert len(_moved_lines(said, agent_file)) == 1
    assert "could not move" not in said
    assert _is_reference_file(agent_file)
    # What the two left in the key store they shared: one whole record.
    vault = Vault()
    for entry in folder.iterdir():
        service, _, name = bytes.fromhex(entry.name).decode("utf-8").partition("/")
        vault.items[service, name] = entry.read_text(encoding="utf-8")
    assert _whole_record_and_nothing_else(vault, agent_file)
    assert _complete_copies(agent_file, vault, before) == ["key store"]
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() == _signature(before["private_key"])
    if sys.platform != "win32":
        assert _lock_files(home / ".aim") == []


def test_a_write_and_a_delete_wait_for_the_lock_of_the_record(isolated_home, monkeypatch):
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    record = _agent_record()
    store.write_agent_key(AGENT_NAME, record)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    held = dict(vault.items)
    monkeypatch.setattr(credentials, "SDK_CREDENTIALS_LOCK_TIMEOUT", 0.2)
    holding, release = threading.Event(), threading.Event()

    def hold():
        # Another process is part way through a change of this record.
        with SystemKeyStore(vault)._record_locked(agent_file):
            holding.set()
            release.wait(30)

    holder = threading.Thread(target=hold)
    holder.start()
    try:
        assert holding.wait(10)
        with pytest.raises(keystore.SDKCredentialsLockTimeout):
            store.write_agent_key(AGENT_NAME, _agent_record())
        with pytest.raises(keystore.SDKCredentialsLockTimeout):
            store.delete_agent_key(AGENT_NAME)
        assert credentials.delete_agent_credentials(AGENT_NAME) is False
        # Neither touched the record: the key store and the file are as they were.
        assert vault.items == held and _is_reference_file(agent_file)
    finally:
        release.set()
        holder.join()

    # Another agent's record has another lock, and the lock is free again.
    assert store.delete_agent_key(AGENT_NAME) is True
    assert vault.items == {} and not agent_file.exists()
    assert _lock_files(isolated_home / ".aim") == []


def test_a_delete_removes_what_an_interrupted_move_left_in_the_key_store(isolated_home, monkeypatch):
    agent_file, before = _agent_left_in_a_file(monkeypatch, isolated_home)
    vault = Vault()
    store = _use_store(monkeypatch, SystemKeyStore(vault))

    def killed(*args, **kwargs):
        raise Killed()

    # The move is killed after the key store holds the record and before the
    # file is replaced: the file is still the record, and the key store has a copy.
    with monkeypatch.context() as killing:
        killing.setattr(keystore, "_write_private_json", killed)
        with pytest.raises(Killed):
            store.read_agent_key(AGENT_NAME)
    assert before["private_key"] in vault.text()
    assert json.loads(agent_file.read_text()) == before

    assert store.delete_agent_key(AGENT_NAME) is True

    assert vault.items == {}
    assert not agent_file.exists()


def test_a_replaced_key_the_key_store_did_not_remove_is_removed_by_the_delete(isolated_home, monkeypatch):
    vault = Failing()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    # A hybrid record, too long for one entry, and the record that replaces it.
    post_quantum = base64.b64encode(os.urandom(4032)).decode("ascii")
    first = dict(_agent_record(), algorithm="Ed25519+ML-DSA-65", pqc_private_key=post_quantum)
    second = _agent_record()
    store.write_agent_key(AGENT_NAME, first)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"

    # The key store stores the new record and refuses to remove the parts of the old.
    vault.fails = "delete_password"
    with pytest.raises(OSError, match="the key store is locked"):
        store.write_agent_key(AGENT_NAME, second)
    vault.fails = None

    # The new record is the one stored, and the old key is still in the key store.
    assert store.read_agent_key(AGENT_NAME) == second
    assert post_quantum[:200] in vault.text()

    # The delete removes it with the rest: nothing of either key is left.
    assert store.delete_agent_key(AGENT_NAME) is True
    assert vault.items == {}
    assert not agent_file.exists()

    # And a write that follows one the key store cut short removes it too.
    store.write_agent_key(AGENT_NAME, first)
    vault.fails = "delete_password"
    with pytest.raises(OSError, match="the key store is locked"):
        store.write_agent_key(AGENT_NAME, second)
    vault.fails = None
    store.write_agent_key(AGENT_NAME, second)
    assert post_quantum[:200] not in vault.text()
    assert _whole_record_and_nothing_else(vault, agent_file)


def test_a_record_another_process_replaces_while_it_is_read_is_read_as_the_new_one(isolated_home, monkeypatch):
    class ReplacedDuringTheRead(Vault):
        """A key store in which another process stores a new record between
        this reader's read of the header and its read of the first part."""

        replace = None

        def get_password(self, service, name):
            if self.replace is not None and name.endswith("#0"):
                replace, self.replace = self.replace, None
                replace()
            return super().get_password(service, name)

    vault = ReplacedDuringTheRead()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    first, second = _agent_record(), _agent_record()
    store.write_agent_key(AGENT_NAME, first)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"

    # A refresh or a key rotation in another process, under the record's lock.
    vault.replace = lambda: SystemKeyStore(vault).write_agent_key(AGENT_NAME, second)

    assert store.read_agent_key(AGENT_NAME) == second

    assert vault.replace is None
    assert first["private_key"] not in vault.text()
    assert _whole_record_and_nothing_else(vault, agent_file)

    # A record that is incomplete and was not replaced is still refused.
    header = json.loads(vault.items[keystore.SYSTEM_SERVICE, store._account(agent_file)])
    del vault.items[keystore.SYSTEM_SERVICE, f"{store._account(agent_file)}#{header['generation']}#0"]
    with pytest.raises(OSError, match="holds an incomplete record"):
        store.read_agent_key(AGENT_NAME)

    # And one deleted while it is read is reported as not in the key store.
    store.write_agent_key(AGENT_NAME, first)
    vault.replace = lambda: SystemKeyStore(vault)._vault_delete(store._account(agent_file))
    with pytest.raises(KeyNotInStore):
        store.read_agent_key(AGENT_NAME)


# --- nothing says a record was deleted while the key store holds it ------------


def _server_answers(monkeypatch, status, body):
    def post(url, **kwargs):
        text = json.dumps(body)
        return SimpleNamespace(status_code=status, content=text.encode(), text=text, json=lambda: body)

    monkeypatch.setattr(oauth.requests, "post", post)


@pytest.mark.parametrize("status, body, confirmed", [
    (200, {"message": "Logged out successfully", "revoked": {"accessToken": True, "refreshToken": True}}, True),
    (503, {"error": "the denylist is unavailable"}, False),
])
def test_revoking_does_not_say_the_credentials_were_deleted_when_the_key_store_keeps_them(
    isolated_home, monkeypatch, capsys, status, body, confirmed
):
    vault = Failing()
    _use_store(monkeypatch, SystemKeyStore(vault))
    _register(_agent_record())
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)
    _server_answers(monkeypatch, status, body)
    manager = oauth.OAuthTokenManager()
    assert manager.has_credentials()
    capsys.readouterr()

    vault.fails = "delete_password"
    assert manager.revoke_token() is confirmed

    said = capsys.readouterr()
    # The refresh token is still in the key store, and that is what is said.
    assert _made_up("refresh") in vault.text() and _is_reference_file(token_file)
    assert "deleted" not in said.out + said.err
    assert "The local credentials were not removed (" in said.err and "the key store is locked" in said.err
    assert "still stored on this machine" in said.err and str(token_file) in said.err
    assert "the key store is locked" in manager.local_credentials_not_removed
    if not confirmed:
        assert "Revocation not confirmed: the server answered HTTP 503" in said.out
        assert "The refresh token stays usable" in said.out

    # Once the key store answers, the same call removes them and says so.
    vault.fails = None
    manager = oauth.OAuthTokenManager()
    assert manager.revoke_token() is confirmed
    said = capsys.readouterr()
    assert _made_up("refresh") not in vault.text() and not token_file.exists()
    assert manager.local_credentials_not_removed is None
    assert said.err == ""
    assert ("the local credentials were deleted" in said.out) is (not confirmed)


def test_sign_out_is_not_reported_when_the_key_store_keeps_the_legacy_record(isolated_home, monkeypatch, capsys):
    class KeepsTheLegacyRecord(Vault):
        """A key store that, while it refuses, removes every entry but those of the legacy record."""

        refuses = False

        def delete_password(self, service, name):
            if self.refuses and "/legacy" in name:
                raise RuntimeError("the key store is locked")
            super().delete_password(service, name)

    vault = KeepsTheLegacyRecord()
    store = _use_store(monkeypatch, SystemKeyStore(vault))
    aim_dir = isolated_home / ".aim"
    aim_dir.mkdir(exist_ok=True)
    legacy = aim_dir / "credentials.json"
    token_file = aim_dir / "sdk_credentials.json"
    # A sign-in an early release left in the legacy record, and nowhere else.
    store.write_legacy(dict(_sdk_token(), refreshToken=_made_up("legacy")))
    assert _is_reference_file(legacy) and _made_up("legacy") in vault.text()
    vault.refuses = True
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)
    _server_answers(monkeypatch, 200, {"revoked": {"accessToken": True, "refreshToken": True}})
    capsys.readouterr()

    assert cli.logout(SimpleNamespace()) == 1

    said = capsys.readouterr()
    assert "could not be removed" in said.err and "the key store is locked" in said.err
    assert "were cleared" not in said.out + said.err
    assert "Signed out" not in said.out + said.err
    assert _made_up("legacy") in vault.text()
    assert _is_reference_file(legacy)

    vault.refuses = False
    cli.logout(SimpleNamespace())
    assert "were cleared" in capsys.readouterr().out
    assert _made_up("legacy") not in vault.text()
    assert not legacy.exists() and not token_file.exists()



# --- the file backend and a reference the system backend left ------------------
#
# A run with no key store (a container, a job with no session), or one told to
# use files, finds under ~/.aim the references an earlier run left. It cannot
# reach the records they name. It keeps each reference and says the record was
# not deleted: a reference that was removed would leave the key or token in
# the key store with nothing under ~/.aim that names it. A reference that was
# written over would leave it there the same way, so no write replaces one.


def _stored_by_the_system_backend(monkeypatch):
    """An agent and a sign-in stored by a run that used the system key store."""
    vault = Vault()
    _use_store(monkeypatch, SystemKeyStore(vault))
    record = _agent_record()
    _register(record)
    return vault, record


def test_sign_out_with_the_file_backend_keeps_the_reference_and_does_not_say_the_token_was_cleared(
    isolated_home, monkeypatch, capsys
):
    vault, _record = _stored_by_the_system_backend(monkeypatch)
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    assert _is_reference_file(token_file) and _made_up("refresh") in vault.text()
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)
    _server_answers(monkeypatch, 200, {"revoked": {"accessToken": True, "refreshToken": True}})

    _use_store(monkeypatch, FileKeyStore())
    capsys.readouterr()
    assert cli.logout(SimpleNamespace()) == 1

    said = capsys.readouterr()
    assert "were cleared" not in said.out + said.err
    assert "Signed out" not in said.out + said.err
    assert "could not be removed" in said.err and "system key store" in said.err
    assert _is_reference_file(token_file)
    assert _made_up("refresh") in vault.text()

    # The reference is still there, so a run that uses the system key store
    # reaches the token and removes it.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert cli.logout(SimpleNamespace()) == 0
    assert "were cleared" in capsys.readouterr().out
    assert _made_up("refresh") not in vault.text() and not token_file.exists()


def test_an_agent_delete_with_the_file_backend_keeps_the_reference_and_is_not_logged_as_done(
    isolated_home, monkeypatch
):
    vault, record = _stored_by_the_system_backend(monkeypatch)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    assert _is_reference_file(agent_file) and record["private_key"] in vault.text()
    logged = []
    monkeypatch.setattr(
        credentials.security_logger, "log_credential_event",
        lambda event, **said: logged.append((event, said.get("success"))),
    )

    _use_store(monkeypatch, FileKeyStore())
    assert credentials.delete_agent_credentials(AGENT_NAME) is False

    assert logged == [(credentials.CredEventType.CREDENTIAL_DELETED, False)]
    assert _is_reference_file(agent_file)
    assert record["private_key"] in vault.text()

    # A later delete with the system key store reaches the key.
    del logged[:]
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert credentials.delete_agent_credentials(AGENT_NAME) is True
    assert logged == [(credentials.CredEventType.CREDENTIAL_DELETED, True)]
    assert record["private_key"] not in vault.text() and not agent_file.exists()


def test_the_file_backend_deletes_a_file_that_is_the_record_and_keeps_one_that_is_a_reference(
    isolated_home, monkeypatch
):
    aim_dir = isolated_home / ".aim"
    vault = Vault()
    system = _use_store(monkeypatch, SystemKeyStore(vault))
    _register(_agent_record())
    system.write_legacy(dict(_sdk_token(), refreshToken=_made_up("legacy")))
    files = [aim_dir / "agents" / "first-agent.json", aim_dir / "sdk_credentials.json", aim_dir / "credentials.json"]
    held = dict(vault.items)

    files_only = FileKeyStore()
    deletes = [lambda: files_only.delete_agent_key(AGENT_NAME), files_only.delete_sdk_token, files_only.delete_legacy]
    for path, delete in zip(files, deletes):
        with pytest.raises(keystore.RecordInSystemKeyStore) as refused:
            delete()
        assert "still in the system key store" in str(refused.value) and str(path) in str(refused.value)
        assert isinstance(refused.value, OSError)
        assert _is_reference_file(path)
    assert vault.items == held

    # A file that is the record itself is deleted, as it always was.
    for path in files:
        path.write_text(json.dumps(_sdk_token()), encoding="utf-8")
    assert files_only.delete_agent_key(AGENT_NAME) is True
    assert files_only.delete_sdk_token() is True
    files_only.delete_legacy()
    assert not any(path.exists() for path in files)
    assert files_only.delete_agent_key(AGENT_NAME) is False and files_only.delete_sdk_token() is False


def test_sign_out_with_the_file_backend_is_not_reported_when_the_legacy_record_is_a_reference(
    isolated_home, monkeypatch, capsys
):
    vault = Vault()
    system = _use_store(monkeypatch, SystemKeyStore(vault))
    aim_dir = isolated_home / ".aim"
    aim_dir.mkdir(exist_ok=True)
    legacy = aim_dir / "credentials.json"
    token_file = aim_dir / "sdk_credentials.json"
    system.write_legacy(dict(_sdk_token(), refreshToken=_made_up("legacy")))
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)
    _server_answers(monkeypatch, 200, {"revoked": {"accessToken": True, "refreshToken": True}})

    # A sign-in made since with the file backend: its token is a file.
    files_only = _use_store(monkeypatch, FileKeyStore())
    files_only.write_sdk_token(_sdk_token())
    capsys.readouterr()

    assert cli.logout(SimpleNamespace()) == 1

    said = capsys.readouterr()
    assert "could not be removed" in said.err and "system key store" in said.err
    assert "were cleared" not in said.out + said.err
    assert "Signed out" not in said.out + said.err
    assert _is_reference_file(legacy) and _made_up("legacy") in vault.text()


def test_the_file_backend_does_not_write_over_a_reference_and_writes_over_a_file_that_is_the_record(
    isolated_home, monkeypatch
):
    aim_dir = isolated_home / ".aim"
    vault = Vault()
    system = _use_store(monkeypatch, SystemKeyStore(vault))
    record = _agent_record()
    _register(record)
    system.write_legacy(dict(_sdk_token(), refreshToken=_made_up("legacy")))
    files = [aim_dir / "agents" / "first-agent.json", aim_dir / "sdk_credentials.json", aim_dir / "credentials.json"]
    references = [path.read_text(encoding="utf-8") for path in files]
    held = dict(vault.items)

    files_only = FileKeyStore()
    later = dict(_sdk_token(), refreshToken=_made_up("later"))
    writes = [lambda: files_only.write_agent_key(AGENT_NAME, later), lambda: files_only.write_sdk_token(later),
              lambda: files_only.write_legacy(later)]
    for path, write in zip(files, writes):
        with pytest.raises(keystore.RecordInSystemKeyStore) as refused:
            write()
        assert "nothing was written over the reference" in str(refused.value) and str(path) in str(refused.value)
        assert isinstance(refused.value, OSError)
    # Each file is the reference it was, byte for byte, and names what the key store still holds.
    assert [path.read_text(encoding="utf-8") for path in files] == references
    assert vault.items == held
    assert _made_up("later") not in _text_of_files(aim_dir)

    # A file that is the record itself is written over, as it always was, and so is one that is not JSON.
    for path, text in zip(files, [json.dumps(_sdk_token()), "not JSON", json.dumps(_sdk_token())]):
        path.write_text(text, encoding="utf-8")
    for path, write in zip(files, writes):
        write()
        assert json.loads(path.read_text(encoding="utf-8")) == later
    # And a record that has no file yet is written.
    for path in files:
        path.unlink()
    for path, write in zip(files, writes):
        write()
        assert json.loads(path.read_text(encoding="utf-8")) == later


def test_a_save_with_the_file_backend_keeps_the_reference_and_a_later_delete_still_reaches_the_key(
    isolated_home, monkeypatch, capsys
):
    vault, record = _stored_by_the_system_backend(monkeypatch)
    aim_dir = isolated_home / ".aim"
    agent_file = aim_dir / "agents" / "first-agent.json"
    token_file = aim_dir / "sdk_credentials.json"
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)
    _server_answers(monkeypatch, 200, {"revoked": {"accessToken": True, "refreshToken": True}})

    # A registration and a sign-in made with the file backend under the same names are not saved.
    _use_store(monkeypatch, FileKeyStore())
    capsys.readouterr()
    later = _agent_record()
    assert credentials.save_agent_credentials(AGENT_NAME, dict(later)) is False
    assert credentials.save_sdk_credentials(dict(_sdk_token(), refreshToken=_made_up("later"))) is False
    said = capsys.readouterr().err
    assert "Failed to save agent credentials" in said and "Failed to save SDK credentials" in said
    assert said.count("nothing was written over the reference") == 2
    assert _is_reference_file(agent_file) and _is_reference_file(token_file)
    assert later["private_key"] not in _text_of_files(aim_dir) and _made_up("later") not in _text_of_files(aim_dir)

    # So neither delete finds a file it can remove, and neither is reported as done.
    assert credentials.delete_agent_credentials(AGENT_NAME) is False
    assert cli.logout(SimpleNamespace()) == 1
    said = capsys.readouterr()
    assert "were cleared" not in said.out + said.err and "Signed out" not in said.out + said.err
    assert record["private_key"] in vault.text() and _made_up("refresh") in vault.text()

    # The references still name the first key and token: a run with the system key store removes both.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert credentials.delete_agent_credentials(AGENT_NAME) is True
    assert cli.logout(SimpleNamespace()) == 0
    assert vault.items == {} and not agent_file.exists() and not token_file.exists()


def test_sign_out_with_the_file_backend_does_not_put_a_downloaded_token_over_the_reference(
    isolated_home, tmp_path, monkeypatch, capsys
):
    vault, _record = _stored_by_the_system_backend(monkeypatch)
    credentials.delete_agent_credentials(AGENT_NAME)
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    assert _is_reference_file(token_file) and _made_up("refresh") in vault.text()
    monkeypatch.setattr(oauth, "get_sdk_credentials_path", lambda: token_file)
    _server_answers(monkeypatch, 200, {"revoked": {"accessToken": True, "refreshToken": True}})

    # The command is run from the folder of a downloaded SDK, which carries a token of its own.
    download = tmp_path / "aim-sdk-python"
    (download / ".aim").mkdir(parents=True)
    carried = download / ".aim" / "sdk_credentials.json"
    carried.write_text(json.dumps(dict(_sdk_token(), refreshToken=_made_up("carried"))), encoding="utf-8")
    monkeypatch.chdir(download)
    monkeypatch.setattr(credentials, "_sdk_package_root", lambda: None)
    monkeypatch.setattr(credentials, "_find_sdk_package_credentials", FIND_PACKAGE_CREDENTIALS)

    _use_store(monkeypatch, FileKeyStore())
    capsys.readouterr()
    assert credentials.load_sdk_credentials()["refreshToken"] == _made_up("carried")
    said = capsys.readouterr().err
    assert f"SDK credentials were not installed to {token_file}" in said
    assert f"SDK credentials installed to {token_file}" not in said
    assert _is_reference_file(token_file)

    assert cli.logout(SimpleNamespace()) == 1

    said = capsys.readouterr()
    assert "were cleared" not in said.out + said.err
    assert "Signed out" not in said.out + said.err
    assert "could not be removed" in said.err and "system key store" in said.err
    assert _is_reference_file(token_file)
    assert _made_up("carried") not in token_file.read_text(encoding="utf-8")
    assert _made_up("refresh") in vault.text()

    # The reference still names the first token: a run that uses the system key store removes it.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert cli.logout(SimpleNamespace()) == 0
    assert "were cleared" in capsys.readouterr().out
    assert vault.items == {} and not token_file.exists()


# --- what a message tells the user to remove ------------------------------------


def _stale_agent_message(monkeypatch, record):
    """What registering under a stored agent's name says when the server no longer has that agent."""
    monkeypatch.setattr(client, "_validate_cached_credentials", lambda **asked: (False, "the agent was not found"))
    with pytest.raises(client.StaleCredentialsError) as stale:
        client.register_agent(AGENT_NAME)
    return str(stale.value)


def test_with_the_system_key_store_no_message_tells_the_user_to_remove_a_file(isolated_home, monkeypatch, capsys):
    vault, record = _stored_by_the_system_backend(monkeypatch)
    aim_dir = isolated_home / ".aim"
    capsys.readouterr()

    # The sign-in the server no longer accepts: sign-out removes it from the key store.
    credentials.print_token_expired_error(SERVER, credentials.load_sdk_credentials())
    banner = capsys.readouterr().out
    assert " rm " not in banner
    assert "Remove the stale sign-in:  aim-sdk logout" in banner
    assert "system key store" in banner and str(aim_dir / "sdk_credentials.json") in banner

    # The agent the server no longer has: the SDK's own delete removes its key.
    message = _stale_agent_message(monkeypatch, record)
    assert " rm " not in message
    assert "system key store" in message and str(aim_dir / "agents" / "first-agent.json") in message
    assert "delete_agent_credentials('first-agent')" in message
    assert record["private_key"] in vault.text()
    assert credentials.delete_agent_credentials("first-agent") is True
    assert record["private_key"] not in vault.text()


def test_with_the_file_backend_the_messages_name_the_file_to_remove(isolated_home, monkeypatch, capsys):
    _use_store(monkeypatch, FileKeyStore())
    record = _agent_record()
    _register(record)
    aim_dir = isolated_home / ".aim"
    capsys.readouterr()

    credentials.print_token_expired_error(SERVER, credentials.load_sdk_credentials())
    assert f"Remove the stale file:  rm {aim_dir / 'sdk_credentials.json'}" in capsys.readouterr().out
    assert f"rm {aim_dir / 'agents' / 'first-agent.json'}" in _stale_agent_message(monkeypatch, record)


# --- a key that is stored and cannot be read is not an agent with no key --------

# A reference names a key or token that is stored. A session that cannot follow
# it (the file backend, or a key store that does not hold the record) is told
# the record is present and out of reach. It is not told there is none: the SDK
# would then make the agent a new key, put its public half on the server in
# place of the one the stored key signs for, and fail to store the new key.


def _no_request_is_made(monkeypatch):
    """Every request the SDK makes from here on is listed and fails."""
    import requests

    made = []

    def request(self, method, url, **kwargs):
        made.append((method, url))
        raise AssertionError(f"a request was made: {method} {url}")

    monkeypatch.setattr(requests.sessions.Session, "request", request)
    return made


def _a_reference_this_session_cannot_follow(monkeypatch, session):
    """An agent and a sign-in stored in the system key store, read by a session
    that cannot follow the references: one that keeps keys in files, or one
    whose key store holds no record of them."""
    vault, record = _stored_by_the_system_backend(monkeypatch)
    _use_store(monkeypatch, FileKeyStore() if session == "file" else SystemKeyStore(Vault()))
    return vault, record


@pytest.mark.parametrize("session", ["file", "another key store"])
@pytest.mark.parametrize("asked", [{}, {"force_new": True}, {"api_key": "-".join(["made", "up", "api", "key"])}])
def test_registering_under_a_key_this_session_cannot_read_stops_before_any_request(
    isolated_home, monkeypatch, capsys, session, asked
):
    vault, record = _a_reference_this_session_cannot_follow(monkeypatch, session)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    before = (agent_file.read_text(), dict(vault.items))
    made = _no_request_is_made(monkeypatch)

    with pytest.raises(client.ConfigurationError) as stopped:
        client.register_agent(AGENT_NAME, aim_url=SERVER, **asked)

    message = str(stopped.value)
    assert made == []
    assert "has a key stored on this machine that this session cannot read" in message
    assert str(agent_file) in message and "reference to a record in the system key store" in message
    assert "Nothing was sent to the server" in message
    assert " rm " not in message and "delete_agent_credentials('first-agent')" in message
    assert keystore.KEY_STORE_ENV in message
    assert record["private_key"] not in message + "".join(capsys.readouterr())
    # The reference and the stored key are as they were.
    assert (agent_file.read_text(), dict(vault.items)) == before

    # Loading the agent says a key is stored, not that the agent is to be registered.
    with pytest.raises(FileNotFoundError, match="has a key stored on this machine") as absent:
        AIMClient.from_credentials(AGENT_NAME)
    assert "Register first" not in str(absent.value)

    # The session that stored the key still signs with it.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() == _signature(record["private_key"])


def test_the_public_key_of_an_agent_is_not_replaced_when_its_key_is_a_reference_the_file_backend_cannot_read(
    isolated_home, monkeypatch
):
    """The agent is on the server and this machine is signed in: the path that
    makes an agent with no saved key a new one, and puts its public half on
    the server."""
    vault = Vault()
    _use_store(monkeypatch, SystemKeyStore(vault))
    record = _agent_record()
    client._save_credentials(AGENT_NAME, dict(record))
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    assert _is_reference_file(agent_file)

    # The session keeps keys in files, and its sign-in is a file of its own.
    _use_store(monkeypatch, FileKeyStore())
    assert credentials.save_sdk_credentials(_sdk_token()) is True
    monkeypatch.setattr(oauth.OAuthTokenManager, "get_access_token", lambda self, *a, **k: _made_up("access"))
    sent = []

    def answer(method):
        def call(url, **kwargs):
            sent.append((method, url, kwargs.get("json")))
            return SimpleNamespace(status_code=200, json=lambda: {"agent": {"id": AGENT_ID, "status": "active"}})
        return call

    for method in ("get", "post", "put", "delete"):
        monkeypatch.setattr(client.requests, method, answer(method))

    with pytest.raises(client.ConfigurationError, match="this session cannot read"):
        client.register_agent(AGENT_NAME, aim_url=SERVER)

    assert sent == []
    assert _is_reference_file(agent_file)

    # The key the server knows is still the one in the key store, and still signs.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert _can_sign() == _signature(record["private_key"])

    # Asked once the agent is found on the server, the path that would replace
    # its public key stops too, before it sends one.
    _use_store(monkeypatch, FileKeyStore())
    with pytest.raises(client.ConfigurationError, match="this session cannot read"):
        client._register_via_oauth(AGENT_NAME, SERVER, _sdk_token(), {"name": AGENT_NAME}, None, [], [])
    assert [method for method, _url, _body in sent] == ["get"]
    assert _is_reference_file(agent_file)


@pytest.mark.parametrize("origin", ["download", "login"])
def test_with_the_file_backend_the_rejected_token_message_does_not_name_a_reference_to_remove(
    isolated_home, monkeypatch, capsys, origin
):
    vault, _record = _a_reference_this_session_cannot_follow(monkeypatch, "file")
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    assert _is_reference_file(token_file)
    # The token in use is one a downloaded SDK carries, or one a sign-in elsewhere left: the
    # file backend does not read the stored one.
    in_use = dict(_sdk_token(), refreshToken=_made_up("carried"))
    if origin == "login":
        in_use["organizationId"] = "made-up-organization"
        assert credentials.detect_credential_origin(in_use) == credentials.CredentialOrigin.LOGIN
    capsys.readouterr()

    credentials.print_token_expired_error(SERVER, in_use)

    banner = capsys.readouterr().out
    assert " rm " not in banner and "Remove the stale file" not in banner
    assert "which replaces the file" not in banner
    assert "a session that uses the system key store" in banner and keystore.KEY_STORE_ENV in banner
    assert "this session keeps keys in files" in banner
    assert str(token_file) in banner
    if origin == "download":
        assert "Remove the stale sign-in:  aim-sdk logout" in banner
    assert _is_reference_file(token_file) and _made_up("refresh") in vault.text()


def test_a_sign_in_the_file_backend_could_not_store_over_a_reference_is_not_started(
    isolated_home, monkeypatch, capsys
):
    vault, _record = _a_reference_this_session_cannot_follow(monkeypatch, "file")
    token_file = isolated_home / ".aim" / "sdk_credentials.json"
    before = (token_file.read_text(), dict(vault.items))
    made = _no_request_is_made(monkeypatch)
    capsys.readouterr()

    args = SimpleNamespace(url=SERVER, force=True, allow_http=False, no_browser=True)
    assert cli.login(args) == 1
    said = capsys.readouterr().out
    assert "holds a reference to a sign-in kept in the system key store" in said
    assert "Nothing was sent to the server" in said and str(token_file) in said

    with pytest.raises(client.ConfigurationError, match="Nothing was sent to the server"):
        cli.sign_in_inline(SERVER, AGENT_NAME)

    assert made == []
    assert (token_file.read_text(), dict(vault.items)) == before

    # With the system key store the same sign-in is stored: nothing stops it there.
    _use_store(monkeypatch, SystemKeyStore(vault))
    assert cli._sign_in_cannot_be_stored() is None


def test_told_to_use_a_key_store_that_cannot_be_used_a_stored_key_is_still_not_taken_for_no_key(
    isolated_home, monkeypatch, capsys
):
    vault, record = _stored_by_the_system_backend(monkeypatch)
    agent_file = isolated_home / ".aim" / "agents" / "first-agent.json"
    before = (agent_file.read_text(), dict(vault.items))
    made = _no_request_is_made(monkeypatch)

    # The next session is told to use the system key store, and has none it can use.
    _decide_again(monkeypatch, "system")
    monkeypatch.setattr(keystore, "_system_vault", lambda: (None, None, "this session has no key store"))

    with pytest.raises(client.ConfigurationError, match="this session cannot read") as stopped:
        client.register_agent(AGENT_NAME, aim_url=SERVER)
    assert "no system key store is available" in str(stopped.value)
    assert made == []

    # The messages are still printed: neither asks a key store that cannot be used and fails.
    assert keystore.sdk_token_kept_from_file_store() is False
    capsys.readouterr()
    credentials.print_token_expired_error(SERVER, dict(_sdk_token(), refreshToken=_made_up("carried")))
    banner = capsys.readouterr().out
    assert " rm " not in banner and "Remove the stale sign-in:  aim-sdk logout" in banner
    assert (agent_file.read_text(), dict(vault.items)) == before
