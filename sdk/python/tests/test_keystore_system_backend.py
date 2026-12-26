"""
The system key store holds the agents' keys and the SDK token where there is
one, and a copy of the ``.aim`` folder is then no copy of an agent's identity.

The key store here is a simulated one (tests/simulated_key_store.py). The last
test runs on the key store of the machine, and only when it is asked to:

    AIM_SDK_TEST_SYSTEM_KEY_STORE=1 python -m pytest tests/test_keystore_system_backend.py

It writes an agent key made for the test under a temporary folder's name, and
deletes it.
"""
import ast
import base64
import json
import os
import shutil
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import pytest
from nacl.signing import VerifyKey

from aim_sdk import cli, credentials, keystore
from aim_sdk.client import AIMClient
from aim_sdk.crypto.pqc import Algorithm, MLDSAKeyPair, PQCKeyError
from aim_sdk.keystore import FileKeyStore, KeyStoreError, SystemKeyStore, get_key_store

from .simulated_key_store import SimulatedRing

keyring = pytest.importorskip("keyring")

SDK_ROOT = Path(__file__).resolve().parents[1]
PACKAGE_DIR = Path(keystore.__file__).resolve().parent
SERVER = "https://aim.example.test"


def _agent_record(agent_id="agent-1"):
    private_key, public_key = cli._generate_agent_keypair()
    return {"agent_id": agent_id, "public_key": public_key, "private_key": private_key, "aim_url": SERVER}


def _sdk_token(token="refresh-1"):
    return {"aimUrl": SERVER, "refreshToken": token, "sdkTokenId": "token-id-1"}


def _signs(agent_name) -> bool:
    agent = AIMClient.from_credentials(agent_name)
    signed = agent.signing_key.sign(b"message")
    VerifyKey(base64.b64decode(credentials.load_agent_credentials(agent_name)["public_key"])).verify(signed)
    return True


def _use_folder(monkeypatch, home):
    """What a process started with this home directory would use, and a new start of the SDK."""
    folder = Path(home) / ".aim"
    monkeypatch.setenv("HOME", str(home))
    monkeypatch.setattr(credentials, "AIM_DIR", folder)
    monkeypatch.setattr(credentials, "SDK_CREDENTIALS_FILE", folder / "sdk_credentials.json")
    monkeypatch.setattr(credentials, "AGENTS_DIR", folder / "agents")
    monkeypatch.setattr(credentials, "LEGACY_CREDENTIALS_FILE", folder / "credentials.json")
    monkeypatch.setattr(keystore, "_key_store", None)


def _start_again(monkeypatch):
    monkeypatch.setattr(keystore, "_key_store", None)


@pytest.fixture
def ring(monkeypatch, tmp_path):
    """The machine has a system key store, and the SDK has not chosen its store yet."""
    ring = SimulatedRing(tmp_path / "system-key-store.json")
    monkeypatch.setattr(keyring, "get_keyring", lambda: ring)
    monkeypatch.setattr(keystore, "_key_store", None)
    return ring


@pytest.fixture
def no_ring(monkeypatch):
    """The machine has none, as in a container: tests/conftest.py sets that."""
    monkeypatch.setattr(keystore, "_key_store", None)


def _secrets_in(folder, *secrets):
    return [path for path in Path(folder).rglob("*") if path.is_file()
            for secret in secrets if secret in path.read_text(errors="replace")]


# --- a copy of the folder is not a copy of the identity -------------------------


def test_a_copy_of_the_folder_of_a_registered_agent_cannot_sign(ring, isolated_home, tmp_path, monkeypatch, capsys):
    record = _agent_record()
    assert credentials.save_agent_credentials("my-agent", dict(record))
    assert credentials.save_sdk_credentials(_sdk_token())
    assert get_key_store().kind == "system"
    assert _signs("my-agent")

    second_home = tmp_path / "second-home"
    shutil.copytree(isolated_home / ".aim", second_home / ".aim")
    assert _secrets_in(second_home, record["private_key"], "refresh-1") == []
    assert (second_home / ".aim" / "keystore.json").exists(), "the copy is of the whole folder"
    capsys.readouterr()

    # On the same machine, as the same user, with the same key store.
    _use_folder(monkeypatch, second_home)
    assert get_key_store().kind == "system"
    assert credentials.load_agent_credentials("my-agent") is None
    with pytest.raises(Exception, match="my-agent"):
        AIMClient.from_credentials("my-agent")
    assert credentials.load_sdk_credentials() is None
    assert "the folder is a copy or was moved" in capsys.readouterr().err

    # On another machine: the same path, another key store.
    _use_folder(monkeypatch, isolated_home)
    monkeypatch.setattr(keyring, "get_keyring", lambda: SimulatedRing(tmp_path / "another-machine.json"))
    assert credentials.load_agent_credentials("my-agent") is None

    # The original still signs.
    _use_folder(monkeypatch, isolated_home)
    monkeypatch.setattr(keyring, "get_keyring", lambda: ring)
    assert _signs("my-agent")


def test_with_the_file_backend_the_same_copy_signs(no_ring, isolated_home, tmp_path, monkeypatch):
    # What the test above would miss if it copied nothing that matters.
    credentials.save_agent_credentials("my-agent", _agent_record())
    shutil.copytree(isolated_home / ".aim", tmp_path / "second-home" / ".aim")

    _use_folder(monkeypatch, tmp_path / "second-home")
    assert _signs("my-agent")


# --- no other way to write one: a walk of the package ---------------------------

_WRITING_CALLS = {
    "write_text", "write_bytes", "mkstemp", "mktemp", "NamedTemporaryFile", "TemporaryFile", "SpooledTemporaryFile",
    "copyfile", "copyfileobj", "copy2", "copytree", "fdopen", "dump", "FileHandler", "RotatingFileHandler",
    "set_password", "savetxt",
}
_OPENING_CALLS = {"open", "os.open", "io.open", "codecs.open", "gzip.open", "bz2.open", "lzma.open"}
_WRITING_FUNCTIONS = {"os.write", "os.replace", "os.rename", "os.link", "os.symlink", "shutil.copy", "shutil.move",
                      "sqlite3.connect", "shelve.open", "dbm.open"}

# Every function outside the key store that writes a file or a keyring entry,
# with what it writes. None is a key or a token. A new one fails the test below
# until it is listed, and a secret does not belong here: it is a new pair of
# methods on KeyStore.
_WRITES_NO_SECRET = {
    ("attestation_cache.py", "AttestationCache._save_cache"): "attestation results of MCP servers",
    ("capability_detection.py", "save_capabilities_config"): "the names of an agent's capabilities",
    ("security_logging.py", "SecurityLogger.configure"): "the security log, where a token is named by the start of its id",
    ("secure_storage.py", "SecureCredentialStorage._get_cipher"): "the encryption key of that class, in the keyring",
    ("telemetry/local_writer.py", "_rotate_if_needed"): "renames the local record file",
    ("telemetry/local_writer.py", "write_correlated_record"): "a denial record",
    ("telemetry/relay.py", "_load_or_create_salt"): "the salt of the relay's hashes",
    ("telemetry/relay.py", "_write_marker"): "the install date",
    ("telemetry/relay.py", "CorrelatedRelay._write_cursor"): "how far the relay has read",
    ("tool_observation.py", "ToolObservation.write"): "a proposed policy",
}
# The functions of the key store that open a file to write it.
_KEY_STORE_WRITES = {
    "_write_private_json",
    "FileKeyStore.check_agent_keys_writable", "FileKeyStore._lock_named_file",
    "FileKeyStore.write_sdk_token_shadow", "FileKeyStore.write_legacy",
    "SystemKeyStore._set", "SystemKeyStore.check_agent_keys_writable",
}


def _writes(call: ast.Call) -> bool:
    """Whether the call can write a file or a keyring entry."""
    function = call.func
    name = function.attr if isinstance(function, ast.Attribute) else getattr(function, "id", None)
    owner = function.value.id if isinstance(function, ast.Attribute) and isinstance(function.value, ast.Name) else None
    full = f"{owner}.{name}" if owner else name
    if owner == "webbrowser":
        return False
    if name in _WRITING_CALLS or full in _WRITING_FUNCTIONS:
        return True
    if name != "open":
        return False
    # An open is a read only when it says so.
    first = 1 if full in _OPENING_CALLS else 0
    mode = next((k.value for k in call.keywords if k.arg in ("mode", "flags")), None)
    if mode is None and len(call.args) > first:
        mode = call.args[first]
    if mode is None:
        return full == "os.open"
    if isinstance(mode, ast.Constant) and isinstance(mode.value, str):
        return bool(set(mode.value) & set("wax+"))
    named = {node.attr for node in ast.walk(mode) if isinstance(node, ast.Attribute)}
    return "O_RDONLY" not in named


def _writing_functions(package: Path):
    """``{(module, function)}`` of every call in the package that can write."""
    found = set()

    def walk(node, module, inside):
        for child in ast.iter_child_nodes(node):
            if isinstance(child, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
                walk(child, module, inside + [child.name])
                continue
            if isinstance(child, ast.Call) and _writes(child):
                found.add((module, ".".join(inside)))
            walk(child, module, inside)

    modules = sorted(package.rglob("*.py"))
    for path in modules:
        walk(ast.parse(path.read_text(encoding="utf-8")), path.relative_to(package).as_posix(), [])
    return found


def _unlisted_writes(package: Path):
    key_store = {("keystore.py", function) for function in _KEY_STORE_WRITES}
    return sorted(_writing_functions(package) - key_store - set(_WRITES_NO_SECRET))


def test_no_module_but_the_key_store_can_write_a_secret():
    assert _unlisted_writes(PACKAGE_DIR) == []
    # The lists hold nothing that is no longer there.
    assert set(_WRITES_NO_SECRET) <= _writing_functions(PACKAGE_DIR)


@pytest.mark.parametrize("module, planted", [
    ("grant_client.py", "import json\ndef keep(token):\n    with open('/tmp/t', 'w') as f:\n        json.dump(token, f)\n"),
    ("crypto/pqc.py", "from pathlib import Path\ndef keep(key):\n    (Path.home() / '.aim' / 'pq.key').write_text(key)\n"),
    ("client.py", "import os\ndef keep(key):\n    fd = os.open('k', os.O_WRONLY | os.O_CREAT, 0o600)\n    os.write(fd, key)\n"),
    ("keystore.py", "def keep(key, path):\n    with path.open('wb') as f:\n        f.write(key)\n"),
    ("oauth.py", "def keep(key, mode):\n    open('k', mode).write(key)\n"),
])
def test_the_walk_finds_a_new_secret_written_straight_to_a_file(tmp_path, module, planted):
    package = tmp_path / "aim_sdk"
    shutil.copytree(PACKAGE_DIR, package, ignore=shutil.ignore_patterns("__pycache__"))
    with open(package / module, "a", encoding="utf-8") as source:
        source.write("\n\n" + planted)

    assert _unlisted_writes(package) == [(module, "keep")]


def test_the_system_backend_writes_no_file_but_its_list():
    tree = ast.parse((PACKAGE_DIR / "keystore.py").read_text(encoding="utf-8"))
    backend = next(node for node in tree.body if isinstance(node, ast.ClassDef) and node.name == "SystemKeyStore")
    written = [ast.unparse(node.args[0]) for node in ast.walk(backend)
               if isinstance(node, ast.Call) and getattr(node.func, "id", None) == "_write_private_json"]
    assert written and set(written) == {"_index_location()"}
    delegated = {node.func.attr for node in ast.walk(backend)
                 if isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute)
                 and ast.unparse(node.func.value) == "self._files" and node.func.attr.startswith("write")}
    assert delegated == {"write_sdk_token_shadow"}, "the one write to a file is of bytes that are already encrypted"


# --- which backend, said once -----------------------------------------------------


def _store_lines(text):
    return [line for line in text.splitlines() if line.startswith("AIM key store:")]


def test_the_system_key_store_is_used_where_there_is_one_and_named_once(ring, capsys):
    credentials.save_agent_credentials("my-agent", _agent_record())
    credentials.save_sdk_credentials(_sdk_token())
    assert _signs("my-agent")

    out, err = capsys.readouterr()
    assert _store_lines(out) == []
    assert _store_lines(err) == ["AIM key store: Secret Service, the system key store."]


def test_with_no_key_store_the_files_are_used_and_the_line_says_so(no_ring, isolated_home, capsys):
    record = _agent_record()
    assert credentials.save_agent_credentials("my-agent", dict(record))
    assert credentials.save_sdk_credentials(_sdk_token())
    assert _signs("my-agent")

    assert type(get_key_store()) is FileKeyStore
    assert _store_lines(capsys.readouterr().err) == [
        f"AIM key store: plain files in {isolated_home / '.aim'} (no system key store is available: the keyring package "
        f"found none on this machine). Whoever copies them has the agents' keys and the SDK token."
    ]
    assert len(_secrets_in(isolated_home / ".aim", record["private_key"])) == 1


@pytest.mark.parametrize("machine", ["a keyring that is no system key store", "a locked key store"])
def test_only_a_system_key_store_that_answers_is_used(ring, monkeypatch, machine, capsys):
    if machine == "a locked key store":
        monkeypatch.setattr(ring, "set_password", mock.Mock(side_effect=RuntimeError("the collection is locked")),
                            raising=False)
        why = "Secret Service refused a write: the collection is locked"
    else:
        monkeypatch.setattr(keyring, "get_keyring", lambda: SimpleNamespace())
        why = "the keyring package found none on this machine"

    assert type(get_key_store()) is FileKeyStore
    assert f"(no system key store is available: {why})" in capsys.readouterr().err


def test_the_setting_chooses_and_system_never_falls_back(ring, monkeypatch, capsys):
    monkeypatch.setenv("AIM_KEY_STORE", "file")
    assert type(get_key_store()) is FileKeyStore
    assert "(AIM_KEY_STORE=file asks for files)" in capsys.readouterr().err

    _start_again(monkeypatch)
    monkeypatch.setenv("AIM_KEY_STORE", "system")
    assert get_key_store().kind == "system"

    _start_again(monkeypatch)
    monkeypatch.setattr(keyring, "get_keyring", lambda: SimpleNamespace())
    with pytest.raises(KeyStoreError, match="AIM_KEY_STORE=system, but no system key store is available"):
        get_key_store()
    monkeypatch.setenv("AIM_KEY_STORE", "keychain")
    with pytest.raises(KeyStoreError, match="can be auto, system or file"):
        get_key_store()
    monkeypatch.setattr(sys, "argv", ["aim-sdk", "key-store"])
    assert cli.main() == 1
    assert "Error: AIM_KEY_STORE is 'keychain'" in capsys.readouterr().err


def test_a_key_in_the_key_store_is_not_reported_missing_by_a_run_without_one(ring, monkeypatch, capsys):
    # A caller told there is no key would register a second agent of this name.
    credentials.save_agent_credentials("my-agent", _agent_record())
    capsys.readouterr()
    _start_again(monkeypatch)
    monkeypatch.setattr(keyring, "get_keyring", lambda: SimpleNamespace())

    with pytest.raises(KeyStoreError, match="'my-agent' is in the system key store"):
        credentials.load_agent_credentials("my-agent")
    assert "not usable in this run: the key of agent 'my-agent'." in capsys.readouterr().err
    assert credentials.delete_agent_credentials("my-agent") is False
    assert credentials.load_agent_credentials("another") is None


def test_a_refused_read_is_an_error_and_not_a_missing_key(ring, monkeypatch):
    credentials.save_agent_credentials("my-agent", _agent_record())
    monkeypatch.setattr(ring, "get_password", mock.Mock(side_effect=RuntimeError("locked")), raising=False)
    with pytest.raises(KeyStoreError, match="refused a read: locked"):
        credentials.load_agent_credentials("my-agent")


def test_the_status_commands_name_the_store(ring, isolated_home, monkeypatch, capsys):
    credentials.save_agent_credentials("my-agent", _agent_record())
    credentials.save_sdk_credentials(_sdk_token())
    capsys.readouterr()

    assert cli.key_store(SimpleNamespace(json=True)) == 0
    assert json.loads(capsys.readouterr().out) == {
        "keyStore": "system", "name": "Secret Service",
        "reason": "it is the system key store, and it answered a write, a read and a delete",
        "folder": str(isolated_home / ".aim"), "agents": ["my-agent"], "sdkToken": True,
    }
    assert cli.key_store(SimpleNamespace(json=False)) == 0
    assert capsys.readouterr().out.splitlines()[0] == "Key store: Secret Service"
    assert cli.status(SimpleNamespace(json=False)) == 0
    printed = capsys.readouterr().out
    assert "   Credentials: Secret Service\n" in printed
    assert "Agents saved on this machine, in Secret Service:" in printed
    assert cli.status(SimpleNamespace(json=True)) == 0
    assert json.loads(capsys.readouterr().out)["credentialsPath"] is None
    assert cli.signed_in_lines(_sdk_token(), SERVER)[1] == "Credentials: Secret Service"


def test_the_key_store_command_with_files(no_ring, isolated_home, capsys):
    assert cli.key_store(SimpleNamespace(json=True)) == 0
    answer = json.loads(capsys.readouterr().out)
    assert (answer["keyStore"], answer["agents"], answer["sdkToken"]) == ("file", [], False)
    assert answer["reason"].startswith("no system key store is available: ")


# --- the move of an existing file store -------------------------------------------


def _file_store(home, record, name="my-agent"):
    agents = Path(home) / ".aim" / "agents"
    agents.mkdir(parents=True, mode=0o700)
    (agents / f"{name}.json").write_text(json.dumps(record, indent=2))
    return agents / f"{name}.json"


def test_an_existing_file_store_is_moved_on_first_use(ring, isolated_home, capsys):
    record, token = _agent_record(), _sdk_token()
    _file_store(isolated_home, record)
    (isolated_home / ".aim" / "sdk_credentials.json").write_text(json.dumps(token))
    (isolated_home / ".aim" / "credentials.json").write_text(json.dumps({"old": dict(_agent_record("agent-0"))}))
    stale = isolated_home / ".aim" / "agents" / ".my-agent.json.abc.tmp"
    stale.write_text(json.dumps(record))
    os.utime(stale, (time.time() - 7200,) * 2)

    get_key_store()

    assert sorted(path.name for path in (isolated_home / ".aim").rglob("*") if path.is_file()) == [
        "keystore.json", "keystore.json.lock", "sdk_credentials.json.lock"]
    assert "moved the SDK token, the legacy credentials, the key of agent 'my-agent' from files" in capsys.readouterr().err
    assert credentials.load_agent_credentials("my-agent") == record
    assert credentials.load_sdk_credentials() == token
    assert credentials.load_agent_credentials("old")["agent_id"] == "agent-0"
    assert _signs("my-agent")


def _child(home, ring, step, remove_first=False):
    env = dict(os.environ, HOME=str(home), USERPROFILE=str(home),
               PYTHONPATH=os.pathsep.join(filter(None, [str(SDK_ROOT), os.environ.get("PYTHONPATH")])))
    return subprocess.run(
        [sys.executable, "-c", "import sys; from tests.simulated_key_store import start_and_be_killed as start; "
                               "start(sys.argv[1], int(sys.argv[2]), sys.argv[3] == 'True')",
         str(ring.path), str(step), str(remove_first)],
        cwd=str(home), env=env, capture_output=True, text=True, timeout=60)


def _complete_copies(home, ring, record):
    """Where a complete copy of the record is: the file, and each slot of the key store."""
    path = Path(home) / ".aim" / "agents" / "my-agent.json"
    texts = {"file": path.read_text()} if path.exists() else {}
    texts.update({key: text for key, text in ring.entries().items() if ":check:" not in key})
    return [where for where, text in texts.items() if json.loads(text) == record]


def _killed_at_each_step(tmp_path, record, remove_first=False):
    """``[(home, ring, exit code)]``: one start of the SDK for each step it can be killed before."""
    def run(step):
        home = tmp_path / f"home-{step}"
        _file_store(home, record)
        ring = SimulatedRing(tmp_path / f"key-store-{step}.json")
        child = _child(home, ring, step, remove_first)
        assert child.returncode in (0, 9), child.stderr
        return home, ring, child.returncode

    with ThreadPoolExecutor(4) as pool:
        return list(pool.map(run, range(1, 21)))


def test_a_move_killed_at_any_step_leaves_a_complete_copy_and_the_agent_still_signs(tmp_path, monkeypatch):
    record = _agent_record()
    runs = _killed_at_each_step(tmp_path, record)
    codes = [code for _, _, code in runs]
    assert codes[0] == 9 and codes[-1] == 0, f"the steps do not cover the whole move: {codes}"
    held = [tuple("file" if where == "file" else "store" for where in _complete_copies(home, ring, record))
            for home, ring, _ in runs]
    # Killed early only the file is there, later both, and at the end the store alone.
    assert set(held) == {("file",), ("file", "store"), ("store",)}, held

    for home, ring, _ in runs:
        _use_folder(monkeypatch, home)
        monkeypatch.setattr(keyring, "get_keyring", lambda ring=ring: ring)
        assert _signs("my-agent")
        copies = _complete_copies(home, ring, record)
        assert len(copies) == 1 and copies != ["file"], copies


def test_that_check_finds_a_move_that_removes_the_file_first(tmp_path):
    record = _agent_record()
    runs = _killed_at_each_step(tmp_path, record, remove_first=True)
    assert [] in [_complete_copies(home, ring, record) for home, ring, _ in runs]


def test_a_write_that_fails_leaves_the_file_in_use(ring, isolated_home, monkeypatch, capsys):
    record = _agent_record()
    path = _file_store(isolated_home, record)
    real = ring.set_password
    monkeypatch.setattr(ring, "set_password", lambda service, user, value: real(service, user, value[:-1])
                        if "agents/" in service else real(service, user, value), raising=False)

    assert _signs("my-agent")
    assert json.loads(path.read_text()) == record
    assert f"{path} was not moved to Secret Service and is still used" in capsys.readouterr().err
    assert _complete_copies(isolated_home, ring, record) == ["file"]


def test_a_refused_update_keeps_the_token_it_would_replace(ring, monkeypatch):
    credentials.save_sdk_credentials(_sdk_token("refresh-1"))
    monkeypatch.setattr(ring, "set_password", mock.Mock(side_effect=RuntimeError("full")), raising=False)
    assert credentials.save_sdk_credentials(_sdk_token("refresh-2")) is False
    assert credentials.load_sdk_credentials()["refreshToken"] == "refresh-1"


def test_a_replaced_token_is_not_kept(ring):
    for number in range(1, 4):
        assert credentials.save_sdk_credentials(_sdk_token(f"refresh-{number}"))
    assert credentials.load_sdk_credentials()["refreshToken"] == "refresh-3"
    assert [text for text in ring.entries().values() if "refresh-1" in text or "refresh-2" in text] == []


def test_a_file_put_there_later_is_moved_and_another_agents_key_is_not_overwritten(ring, isolated_home, capsys):
    record = _agent_record()
    credentials.save_agent_credentials("my-agent", record)
    credentials.save_sdk_credentials(_sdk_token("refresh-1"))
    # The sign-in of a downloaded SDK, copied into place as the guides say.
    (isolated_home / ".aim" / "sdk_credentials.json").write_text(json.dumps(_sdk_token("refresh-2")))
    assert credentials.load_sdk_credentials()["refreshToken"] == "refresh-2"
    assert not (isolated_home / ".aim" / "sdk_credentials.json").exists()

    other = _agent_record("agent-2")
    path = _file_store(isolated_home, other)
    assert credentials.load_agent_credentials("my-agent")["agent_id"] == "agent-1"
    assert json.loads(path.read_text()) == other
    assert "holds another key" in capsys.readouterr().err


def test_sign_out_and_delete_leave_nothing_in_the_key_store(ring, isolated_home):
    credentials.save_agent_credentials("my-agent", _agent_record())
    credentials.save_sdk_credentials(_sdk_token())
    assert get_key_store().delete_sdk_token() is True
    assert get_key_store().delete_sdk_token() is False
    credentials.remove_sdk_credentials_lock()
    assert credentials.delete_agent_credentials("my-agent") is True
    assert ring.entries() == {}
    assert credentials.list_agent_credentials() == []
    assert not credentials.get_sdk_credentials_lock_path().exists()


# --- the post-quantum half ----------------------------------------------------------


def _pqc_pair(algorithm=Algorithm.MLDSA_65, size=4032):
    return MLDSAKeyPair(algorithm=algorithm, public_key=os.urandom(1952), private_key=os.urandom(size))


@pytest.mark.parametrize("backend", ["system", "file"])
def test_the_post_quantum_half_names_its_algorithm_and_is_replaced_alone(ring, monkeypatch, backend):
    monkeypatch.setenv("AIM_KEY_STORE", backend)
    record = _agent_record()
    credentials.save_agent_credentials("my-agent", dict(record))
    # A record of the older suite, Ed25519 alone, loads and signs.
    assert credentials.load_agent_pqc_key("my-agent") is None
    assert _signs("my-agent")

    first, second = _pqc_pair(), _pqc_pair(Algorithm.MLDSA_87, 4896)
    credentials.save_agent_pqc_key("my-agent", first)
    _start_again(monkeypatch)
    assert credentials.load_agent_pqc_key("my-agent") == first
    assert credentials.load_agent_credentials("my-agent")["post_quantum_key"]["algorithm"] == "ML-DSA-65"
    credentials.save_agent_pqc_key("my-agent", second)
    assert credentials.load_agent_pqc_key("my-agent") == second
    assert credentials.load_agent_credentials("my-agent")["private_key"] == record["private_key"]
    assert _signs("my-agent")

    # A suite of a later release: refused by name, and the Ed25519 half still signs.
    later = credentials.load_agent_credentials("my-agent")
    later["post_quantum_key"]["algorithm"] = "ML-DSA-NEXT"
    get_key_store().write_agent_key("my-agent", later)
    with pytest.raises(PQCKeyError, match="ML-DSA-NEXT"):
        credentials.load_agent_pqc_key("my-agent")
    assert _signs("my-agent")
    with pytest.raises(LookupError):
        credentials.save_agent_pqc_key("no-such-agent", first)


def test_a_record_longer_than_one_windows_entry_is_kept_in_parts(monkeypatch, tmp_path):
    ring = SimulatedRing(tmp_path / "windows.json", entry_bytes=2560)
    monkeypatch.setattr(keystore, "_key_store",
                        SystemKeyStore(ring, "Windows Credential Manager", keystore.WINDOWS_PART_CHARS))
    credentials.save_agent_credentials("my-agent", _agent_record())
    pair = _pqc_pair()
    credentials.save_agent_pqc_key("my-agent", pair)
    assert credentials.load_agent_pqc_key("my-agent") == pair
    assert len(ring.entries()) > 5
    # A shorter record leaves no part of the longer one behind.
    credentials.save_agent_credentials("my-agent", _agent_record())
    assert len(ring.entries()) == 1
    assert _signs("my-agent")


# --- the key store of this machine --------------------------------------------------


@pytest.mark.skipif(os.environ.get("AIM_SDK_TEST_SYSTEM_KEY_STORE") != "1",
                    reason="writes to this machine's key store: set AIM_SDK_TEST_SYSTEM_KEY_STORE=1")
def test_the_key_store_of_this_machine(isolated_home, tmp_path, monkeypatch):
    from keyring.backend import get_all_keyring

    rings = [ring for ring in get_all_keyring() if type(ring).__module__ in keystore.SYSTEM_KEYRINGS]
    assert rings, "the keyring package finds no system key store on this machine"
    monkeypatch.setattr(keyring, "get_keyring", lambda: max(rings, key=lambda ring: ring.priority))
    # The Keychain of macOS is found through the home directory.
    monkeypatch.setenv("AIM_KEY_STORE", "system")
    monkeypatch.setattr(keystore, "_key_store", None)
    import pwd
    monkeypatch.setenv("HOME", pwd.getpwuid(os.getuid()).pw_dir)
    path = _file_store(isolated_home, dict(_agent_record(), padding="x" * 6000))
    try:
        assert _signs("my-agent")
        assert not path.exists()
        credentials.save_agent_credentials("my-agent", _agent_record("agent-2"))
        assert credentials.load_agent_credentials("my-agent")["agent_id"] == "agent-2"
        shutil.copytree(isolated_home / ".aim", tmp_path / "copy" / ".aim")
        with monkeypatch.context() as copy:
            copy.setattr(credentials, "AIM_DIR", tmp_path / "copy" / ".aim")
            copy.setattr(credentials, "AGENTS_DIR", tmp_path / "copy" / ".aim" / "agents")
            assert credentials.load_agent_credentials("my-agent") is None
    finally:
        assert credentials.delete_agent_credentials("my-agent") is True
    assert credentials.load_agent_credentials("my-agent") is None
