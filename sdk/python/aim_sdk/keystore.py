"""
The key store: where the SDK keeps an agent's private key and the SDK token.

Every read and every write of an agent's key record, of the SDK token, and of
the legacy file that held both, goes through the ``KeyStore`` interface, and
``get_key_store()`` is the one place that decides which backend answers. No
other module of the SDK opens those files.

There are two backends, and ``get_key_store()`` picks one, once per process:

- ``SystemKeyStore`` keeps every record in the operating system's key store
  (macOS Keychain, Windows Credential Manager, the Secret Service or KWallet on
  Linux), reached through the ``keyring`` package. It is used wherever one
  answers a write, a read and a delete.
- ``FileKeyStore`` keeps every record as plain JSON, readable by its owner
  only. It is used where no system key store answers (a container, a job with
  no session), and where ``AIM_KEY_STORE=file`` asks for it.

The choice is printed in one line on stderr, with the reason when it is files,
and ``aim-sdk key-store`` reports it. ``AIM_KEY_STORE=system`` refuses to run
on files: ``KeyStoreError`` is raised when no system key store answers.

The files of the file backend are the ones the SDK has always written:

    ~/.aim/
    ├── sdk_credentials.json        # the SDK token (0600)
    ├── sdk_credentials.json.lock   # serializes refreshes of the SDK token
    ├── sdk_credentials.encrypted   # LEGACY: an encrypted copy of the SDK token (0600)
    ├── agents/                     # 0700
    │   └── my-agent.json           # the key record of agent "my-agent" (0600)
    └── credentials.json            # LEGACY: an SDK token or agent keys

The system backend leaves two files there, and neither holds a secret:

    ~/.aim/
    ├── keystore.json               # which records the system key store holds
    └── keystore.json.lock          # serializes writes to it

A new kind of secret is a new pair of methods on ``KeyStore``. They are
abstract, so each backend has to answer them, and a test reads the package for
a file written anywhere else. A backend bound to hardware would be one more
class here and one more choice in ``_choose_key_store``; the SDK has none. Such
a backend cannot hand a private key back, so it would also need a method that
signs, which this interface does not have.

``aim_sdk.credentials`` names the paths (``AIM_DIR``, ``SDK_CREDENTIALS_FILE``,
``AGENTS_DIR``, ``LEGACY_CREDENTIALS_FILE``, ``get_agent_credentials_path``)
and says what a record means: its type, its schema fields, migration from the
legacy file, and the security log. It opens none of them. The backends
read those names from that module at the time of each call, so a value
replaced there is the one used. They read the same way how long to wait for the
lock (``SDK_CREDENTIALS_LOCK_TIMEOUT``), how a file it has opened is locked
(``_try_lock``, ``_unlock``) and the folder a downloaded SDK sits in
(``_sdk_package_root``).

``aim_sdk.secure_storage`` and the token manager in ``aim_sdk.oauth`` can be
handed the path of a credentials file. They pass that path to the store as a
location, and the path of its encrypted copy with it, and the store opens both.

A record is read as text in the locale's encoding, as each was read before the
store. One reader has always named UTF-8: sign-out, reading the legacy file. It
names it still (``read_legacy(encoding="utf-8")``).
"""

import abc
import errno
import json
import locale
import os
import stat
import sys
import tempfile
import threading
import time
from contextlib import contextmanager
from pathlib import Path
from typing import Any, ContextManager, Dict, FrozenSet, Iterator, List, Optional, Tuple


class SDKCredentialsLockTimeout(TimeoutError):
    """Another process held the SDK credentials lock for longer than the timeout."""


class KeyStoreError(OSError):
    """The key store asked for is not available, or refused a read or a write.

    An ``OSError``, as a refused file is, so a caller that handles a record it
    cannot read handles this too.
    """


# =============================================================================
# THE INTERFACE
# =============================================================================

class KeyStore(abc.ABC):
    """Where agent key records and the SDK token are kept.

    A record is the JSON object the SDK stores: the store keeps it as given and
    gives it back as stored. A read raises ``OSError`` when the record cannot
    be read and ``ValueError`` when what is stored is not JSON; the callers in
    ``aim_sdk.credentials`` decide what a missing or unreadable record means.

    A location is what a message shows the user to name where a record is
    kept. For the file backend it is the file's path. A method that takes a
    location acts on the record kept there, and on the store's own when given
    none.
    """

    # "file", "system", or what another backend calls itself.
    kind = "other"
    # What the backend is called in a message.
    title = "a key store"
    # Why this backend is the one in use.
    reason = "chosen by the program"
    # Whether a location is a file that holds the record.
    holds_files = True

    def describe_sdk_token(self) -> str:
        """Where the SDK token is kept, for a message."""
        return str(self.sdk_token_location())

    def describe_agent_key(self, agent_name: str) -> str:
        """Where the agent's key record is kept, for a message."""
        return str(self.agent_key_location(agent_name))

    # --- agent key records ---------------------------------------------------

    @abc.abstractmethod
    def agent_key_location(self, agent_name: str) -> Path:
        """Where the key record of the agent named ``agent_name`` is kept."""

    @abc.abstractmethod
    def agent_keys_location(self) -> Path:
        """Where the key records of all agents are kept."""

    @abc.abstractmethod
    def has_agent_key(self, agent_name: str) -> bool:
        """Whether a key record is stored for the agent."""

    @abc.abstractmethod
    def read_agent_key(self, agent_name: str) -> Any:
        """The agent's stored key record."""

    @abc.abstractmethod
    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        """Store the agent's key record, readable by the owner only from the start."""

    @abc.abstractmethod
    def delete_agent_key(self, agent_name: str) -> bool:
        """Delete the agent's key record. False when none was stored."""

    @abc.abstractmethod
    def agent_keys(self) -> Iterator[Tuple[Path, Any]]:
        """``(location, record)`` of every stored agent key record that can be read."""

    @abc.abstractmethod
    def prepare_agent_keys(self) -> None:
        """Make the place that holds agent key records, private to the owner."""

    @abc.abstractmethod
    def check_agent_keys_writable(self) -> None:
        """Prepare the place that holds agent key records and prove a record
        can be written there, storing none. Raises ``OSError`` when it cannot."""

    # --- the SDK token -------------------------------------------------------

    @abc.abstractmethod
    def sdk_token_location(self) -> Path:
        """Where the SDK token is kept."""

    @abc.abstractmethod
    def has_sdk_token(self, location: Optional[Path] = None) -> bool:
        """Whether an SDK token is stored, at ``location`` when one is given."""

    @abc.abstractmethod
    def read_sdk_token(self, location: Optional[Path] = None) -> Any:
        """The stored SDK token record, the one at ``location`` when one is given."""

    @abc.abstractmethod
    def write_sdk_token(self, record: Dict[str, Any]) -> None:
        """Store the SDK token record, readable by the owner only, under the token lock."""

    @abc.abstractmethod
    def delete_sdk_token(self, location: Optional[Path] = None) -> bool:
        """Delete the SDK token, at ``location`` when one is given. False when none was stored."""

    @abc.abstractmethod
    def sdk_token_is_owner_only(self) -> bool:
        """Whether the stored SDK token is readable and writable by its owner alone."""

    @abc.abstractmethod
    def sdk_token_candidates(self) -> Iterator[Tuple[Any, Path]]:
        """``(record, location)`` of what an SDK download or a sign-in left on
        this machine outside the store, nearest first, for the caller to adopt."""

    @abc.abstractmethod
    def sdk_token_lock_location(self) -> Path:
        """Where the lock that serializes refreshes of the SDK token is kept."""

    @abc.abstractmethod
    def sdk_token_lock(self, timeout: Optional[float] = None) -> ContextManager[None]:
        """Hold the cross-process lock on the SDK token, reentrant within a thread.

        Raises ``SDKCredentialsLockTimeout`` when another holder keeps it past
        ``timeout`` seconds, or past the store's own wait when none is given.
        """

    @abc.abstractmethod
    def remove_sdk_token_lock(self) -> None:
        """Remove the lock once the SDK token it guards is gone, unless it is held."""

    # --- the encrypted copy of the SDK token earlier releases wrote ----------

    @abc.abstractmethod
    def sdk_token_shadow_location(self, location: Optional[Path] = None) -> Path:
        """Where the encrypted copy of the SDK token kept at ``location`` would be."""

    # ``shadow`` below is the location of an encrypted copy, as
    # ``sdk_token_shadow_location`` gives it: the copy of the store's own SDK
    # token when none is given.

    @abc.abstractmethod
    def has_sdk_token_shadow(self, shadow: Optional[Path] = None) -> bool:
        """Whether the encrypted copy exists."""

    @abc.abstractmethod
    def read_sdk_token_shadow(self, shadow: Optional[Path] = None) -> bytes:
        """The encrypted copy, as the bytes that were stored."""

    @abc.abstractmethod
    def write_sdk_token_shadow(self, data: bytes, shadow: Optional[Path] = None) -> None:
        """Store ``data`` as the encrypted copy, readable by the owner only."""

    @abc.abstractmethod
    def delete_sdk_token_shadow(self, shadow: Optional[Path] = None) -> None:
        """Delete the encrypted copy."""

    # --- the legacy record: one file that held an SDK token or agent keys ----

    @abc.abstractmethod
    def legacy_location(self) -> Path:
        """Where the legacy record is kept."""

    @abc.abstractmethod
    def has_legacy(self) -> bool:
        """Whether a legacy record is stored."""

    @abc.abstractmethod
    def read_legacy(self, encoding: Optional[str] = None) -> Any:
        """The stored legacy record.

        ``encoding`` is the text encoding a caller has always read the record
        in, for a store that keeps it as text; with none, the store reads it as
        it reads every other record.
        """

    @abc.abstractmethod
    def write_legacy(self, record: Dict[str, Any]) -> None:
        """Replace the legacy record."""

    @abc.abstractmethod
    def delete_legacy(self) -> None:
        """Delete the legacy record."""


# =============================================================================
# FILE HELPERS
# =============================================================================

# The encoding argument that leaves the choice to the locale, as ``open`` does
# when given none. Every record is read in it but where a caller names another.
LOCALE_ENCODING = None


def ensure_private_dir(path: Path) -> None:
    """Create ``path`` with mode 0700; a missing folder above it gets the default mode.

    A ``path`` that exists keeps its mode when it has no group or other
    permission bits. Otherwise those bits are removed and its owner bits kept,
    and when that changes its mode, one line on stderr names it with its old
    and new modes. A folder an earlier SDK version created has the default mode.
    """
    path.parent.mkdir(parents=True, exist_ok=True)
    try:
        path.mkdir(mode=0o700)
        return
    except FileExistsError:
        if not path.is_dir():
            raise
    before = stat.S_IMODE(path.stat().st_mode)
    if not before & 0o077:
        return
    os.chmod(path, before & ~0o077)
    after = stat.S_IMODE(path.stat().st_mode)
    if after != before:
        print(f"Changed the mode of {path} from {before:04o} to {after:04o}, "
              f"removing its group and other permissions.", file=sys.stderr)


def _write_private_json(path: Path, data: Dict[str, Any]) -> None:
    """Replace ``path`` with ``data`` in one step, readable by the owner only.

    A reader in another process sees the old file or the new one, never a
    truncated one, except on Windows when another process has the file open:
    the replace is refused there and the file is rewritten in place.
    """
    fd, tmp = tempfile.mkstemp(dir=str(path.parent), prefix=f".{path.name}.", suffix=".tmp")
    try:
        with os.fdopen(fd, "w") as f:
            json.dump(data, f, indent=2)
            f.flush()
            os.fsync(f.fileno())
        try:
            os.replace(tmp, str(path))
        except PermissionError:
            if sys.platform != "win32":
                raise
            # Windows refuses to replace a file another process has open.
            with open(path, "w") as f:
                json.dump(data, f, indent=2)
            try:
                os.unlink(tmp)
            except OSError:
                pass
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise
    os.chmod(path, 0o600)


def _read_json(path: Path, encoding: Optional[str]) -> Any:
    """The JSON in the file at ``path``, read as text in ``encoding``.

    ``LOCALE_ENCODING`` reads it as ``open`` does when given no encoding. The
    encoding has no default: each read names the one it has always been made
    in, so that a read moved into this module is not made in another.
    """
    with open(path, "r", encoding=encoding) as f:
        return json.load(f)


def _names_open_file(path: Path, fd: int) -> bool:
    """Whether ``path`` names the file open on ``fd``."""
    try:
        named = os.stat(path)
    except FileNotFoundError:
        return False
    opened = os.fstat(fd)
    return (named.st_dev, named.st_ino) == (opened.st_dev, opened.st_ino)


# =============================================================================
# THE FILE BACKEND
# =============================================================================

def _names():
    """The module that names the paths. Imported here: it imports this module."""
    from . import credentials

    return credentials


_lock_depth = threading.local()


class FileKeyStore(KeyStore):
    """Agent key records and the SDK token as JSON files, at the paths
    ``aim_sdk.credentials`` names: under ``~/.aim`` unless replaced there.

    ``elsewhere`` names the agents whose key records this folder keeps in a
    system key store that this run does not use. They are refused by name, not
    reported missing: a caller told that there is no key registers a new agent.
    """

    kind = "file"
    title = "files"

    def __init__(self, elsewhere: FrozenSet[str] = frozenset()):
        self.elsewhere = elsewhere

    def _refuse_elsewhere(self, agent_name: str) -> None:
        if self.agent_key_location(agent_name).stem in self.elsewhere:
            raise KeyStoreError(
                f"the key of agent {agent_name!r} is in the system key store, which this run does not use "
                f"(see: aim-sdk key-store)"
            )

    # --- agent key records ---------------------------------------------------

    def agent_key_location(self, agent_name: str) -> Path:
        return Path(_names().get_agent_credentials_path(agent_name))

    def agent_keys_location(self) -> Path:
        return Path(_names().AGENTS_DIR)

    def has_agent_key(self, agent_name: str) -> bool:
        if self.agent_key_location(agent_name).exists():
            return True
        self._refuse_elsewhere(agent_name)
        return False

    def read_agent_key(self, agent_name: str) -> Any:
        return _read_json(self.agent_key_location(agent_name), LOCALE_ENCODING)

    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        self.prepare_agent_keys()
        _write_private_json(self.agent_key_location(agent_name), record)

    def delete_agent_key(self, agent_name: str) -> bool:
        agent_file = self.agent_key_location(agent_name)
        if not agent_file.exists():
            self._refuse_elsewhere(agent_name)
            return False
        agent_file.unlink()
        return True

    def agent_keys(self) -> Iterator[Tuple[Path, Any]]:
        agents_dir = self.agent_keys_location()
        if not agents_dir.exists():
            return
        for agent_file in agents_dir.glob("*.json"):
            try:
                record = _read_json(agent_file, LOCALE_ENCODING)
            except Exception:
                continue
            yield agent_file, record

    def prepare_agent_keys(self) -> None:
        agents_dir = self.agent_keys_location()
        ensure_private_dir(agents_dir.parent)
        ensure_private_dir(agents_dir)

    def check_agent_keys_writable(self) -> None:
        self.prepare_agent_keys()
        fd, probe = tempfile.mkstemp(dir=str(self.agent_keys_location()), prefix=".", suffix=".probe")
        os.close(fd)
        os.unlink(probe)

    # --- the SDK token -------------------------------------------------------

    def sdk_token_location(self) -> Path:
        return Path(_names().SDK_CREDENTIALS_FILE)

    def has_sdk_token(self, location: Optional[Path] = None) -> bool:
        return Path(location or self.sdk_token_location()).exists()

    def read_sdk_token(self, location: Optional[Path] = None) -> Any:
        return _read_json(Path(location or self.sdk_token_location()), LOCALE_ENCODING)

    def write_sdk_token(self, record: Dict[str, Any]) -> None:
        ensure_private_dir(Path(_names().AIM_DIR))
        with self.sdk_token_lock():
            ensure_private_dir(self.sdk_token_location().parent)
            _write_private_json(self.sdk_token_location(), record)

    def delete_sdk_token(self, location: Optional[Path] = None) -> bool:
        token_file = Path(location or self.sdk_token_location())
        if not token_file.exists():
            return False
        token_file.unlink()
        return True

    def sdk_token_is_owner_only(self) -> bool:
        try:
            return stat.S_IMODE(os.stat(self.sdk_token_location()).st_mode) == 0o600
        except OSError:
            return False

    def sdk_token_candidates(self) -> Iterator[Tuple[Any, Path]]:
        search_paths = []

        # 1. Current working directory (when user runs from extracted SDK folder)
        cwd = Path.cwd()
        search_paths.append(cwd / ".aim" / "sdk_credentials.json")
        search_paths.append(cwd / ".aim" / "credentials.json")

        # 2. SDK package installation directory
        sdk_root = _names()._sdk_package_root()
        if sdk_root is not None:
            search_paths.append(sdk_root / ".aim" / "sdk_credentials.json")
            search_paths.append(sdk_root / ".aim" / "credentials.json")

        # 3. Parent directories (if running from subdirectory of SDK)
        for parent in cwd.parents:
            aim_dir = parent / ".aim"
            if aim_dir.exists():
                search_paths.append(aim_dir / "sdk_credentials.json")
                search_paths.append(aim_dir / "credentials.json")
                break  # Only check first parent with .aim

        for path in search_paths:
            if path.exists():
                try:
                    record = _read_json(path, LOCALE_ENCODING)
                except Exception:
                    continue
                yield record, path

    def sdk_token_lock_location(self) -> Path:
        token_file = self.sdk_token_location()
        return token_file.with_name(token_file.name + ".lock")

    def sdk_token_lock(self, timeout: Optional[float] = None) -> ContextManager[None]:
        return self.hold_lock(self.sdk_token_lock_location(), timeout)

    @contextmanager
    def hold_lock(self, path: Path, timeout: Optional[float] = None):
        """Hold the cross-process lock on the file at ``path``, reentrant within a thread."""
        key = str(path)
        held = getattr(_lock_depth, "held", None)
        if held is None:
            held = _lock_depth.held = {}

        if held.get(key):
            held[key] += 1
            try:
                yield
            finally:
                held[key] -= 1
            return

        wait = _names().SDK_CREDENTIALS_LOCK_TIMEOUT if timeout is None else timeout
        fd = self._lock_named_file(path, time.monotonic() + wait, wait)
        try:
            held[key] = 1
            try:
                yield
            finally:
                held[key] = 0
                _names()._unlock(fd)
        finally:
            os.close(fd)

    def _lock_named_file(self, path: Path, deadline: float, wait: float) -> int:
        """Open and lock the file at ``path``; return its descriptor, locked.

        A process that opened the lock file before ``remove_sdk_token_lock``
        removed it locks a file no process opening the path afterwards sees, so
        holding that lock would keep nobody out. Such a lock is let go and the
        path opened again, until ``deadline``.
        """
        while True:
            ensure_private_dir(path.parent)
            fd = os.open(str(path), os.O_RDWR | os.O_CREAT, 0o600)
            try:
                while not _names()._try_lock(fd):
                    if time.monotonic() >= deadline:
                        raise SDKCredentialsLockTimeout(
                            f"Another process held {path} for more than {wait:g} seconds"
                        )
                    time.sleep(0.05)
                if _names_open_file(path, fd):
                    return fd
                _names()._unlock(fd)
            except BaseException:
                os.close(fd)
                raise
            os.close(fd)
            if time.monotonic() >= deadline:
                raise SDKCredentialsLockTimeout(
                    f"Could not lock {path} within {wait:g} seconds: it was removed "
                    f"while this process waited for it"
                )

    def remove_sdk_token_lock(self) -> None:
        path = self.sdk_token_lock_location()
        if not path.exists():
            return
        try:
            with self.sdk_token_lock(0):
                if self.sdk_token_location().exists():
                    return
                path.unlink()
        except OSError:
            pass

    # --- the encrypted copy of the SDK token earlier releases wrote ----------

    def sdk_token_shadow_location(self, location: Optional[Path] = None) -> Path:
        return Path(location or self.sdk_token_location()).with_suffix(".encrypted")

    def _shadow(self, shadow: Optional[Path]) -> Path:
        return Path(shadow or self.sdk_token_shadow_location())

    def has_sdk_token_shadow(self, shadow: Optional[Path] = None) -> bool:
        return self._shadow(shadow).exists()

    def read_sdk_token_shadow(self, shadow: Optional[Path] = None) -> bytes:
        return self._shadow(shadow).read_bytes()

    def write_sdk_token_shadow(self, data: bytes, shadow: Optional[Path] = None) -> None:
        path = self._shadow(shadow)
        path.write_bytes(data)
        os.chmod(path, 0o600)

    def delete_sdk_token_shadow(self, shadow: Optional[Path] = None) -> None:
        self._shadow(shadow).unlink()

    # --- the legacy record ---------------------------------------------------

    def legacy_location(self) -> Path:
        return Path(_names().LEGACY_CREDENTIALS_FILE)

    def has_legacy(self) -> bool:
        return self.legacy_location().exists()

    def read_legacy(self, encoding: Optional[str] = None) -> Any:
        return _read_json(self.legacy_location(), LOCALE_ENCODING if encoding is None else encoding)

    def write_legacy(self, record: Dict[str, Any]) -> None:
        legacy = self.legacy_location()
        legacy.write_text(json.dumps(record, indent=2), encoding="utf-8")
        os.chmod(legacy, 0o600)

    def delete_legacy(self) -> None:
        self.legacy_location().unlink()


# =============================================================================
# THE SYSTEM KEY STORE BACKEND
# =============================================================================

# The system key stores the SDK accepts, by the module of the ``keyring``
# package that reaches each. Any other keyring is not one: some of those a user
# can install or configure keep passwords in a plain file.
SYSTEM_KEYRINGS = {
    "keyring.backends.macOS": "macOS Keychain",
    "keyring.backends.Windows": "Windows Credential Manager",
    "keyring.backends.SecretService": "Secret Service",
    "keyring.backends.libsecret": "Secret Service (libsecret)",
    "keyring.backends.kwallet": "KWallet",
}

# Windows Credential Manager holds at most 2560 bytes in one entry, and
# ``keyring`` stores text there as UTF-16. A longer record is kept in parts.
WINDOWS_PART_CHARS = 1200

_SERVICE = "aim-sdk"
_SDK_TOKEN = "sdk-token"
_LEGACY = "legacy"
_AGENTS = "agents/"

# What answers for a record whose file may still be in the folder.
_FROM_STORE, _FROM_FILE, _TWO_KEYS = "store", "file", "two keys"

# A temporary file left by a write that was killed is removed once it is this old.
_STALE_TEMPORARY_SECONDS = 3600


def _say(line: str) -> None:
    print(line, file=sys.stderr)


def _first_line(error: BaseException) -> str:
    text = str(error).strip().splitlines()
    return text[0] if text else type(error).__name__


def _index_location() -> Path:
    return Path(_names().AIM_DIR) / "keystore.json"


def _read_index() -> Dict[str, Any]:
    """What ``keystore.json`` lists: ``{"records": {record: {"slot", "parts", "revision"}}}``."""
    path = _index_location()
    try:
        index = _read_json(path, "utf-8")
    except FileNotFoundError:
        return {"version": 1, "records": {}}
    except ValueError:
        index = None
    records = index.get("records") if isinstance(index, dict) else None
    if not isinstance(records, dict) or not all(
        isinstance(entry, dict) and entry.get("slot") in ("a", "b")
        and isinstance(entry.get("parts"), int) and isinstance(entry.get("revision"), int)
        for entry in records.values()
    ):
        raise KeyStoreError(f"{path}, which lists the records in the system key store, is damaged")
    return index


class SystemKeyStore(KeyStore):
    """Agent key records and the SDK token in the operating system's key store.

    Each record is one entry (several on Windows, for a long one), named after
    the ``.aim`` folder it belongs to. A copy of that folder in another place
    names other entries, and a copy on another machine meets another key store,
    so in neither can it read a key. The name is no secret: another program
    that runs as the same user, and that the system lets read the entry, can.

    ``keystore.json`` in the folder lists the records, because ``keyring``
    cannot. A record has two slots. A write fills the free one, reads it back,
    points the list at it and empties the other, so a write that is killed
    leaves the old record or the new one, complete. (On macOS ``keyring``
    replaces an entry by deleting it first, which would leave neither.)

    A file the file backend, an earlier release or another SDK left is moved
    when the store is first used, and later when its record is asked for:

    1. the file is read;
    2. the record is written to the key store;
    3. it is read back and compared, and ``keystore.json`` lists it;
    4. only then is the file removed.

    Killed before 4, the file is still there and the next start does it again.
    """

    kind = "system"
    holds_files = False

    def __init__(self, ring: Any, title: str, part_chars: Optional[int] = None):
        self.title = title
        self._ring = ring
        self._part_chars = part_chars
        self._files = FileKeyStore()
        self._said = set()
        self._moved: List[str] = []

    def describe_sdk_token(self) -> str:
        return self.title

    def describe_agent_key(self, agent_name: str) -> str:
        return self.title

    # --- entries of the key store ----------------------------------------------

    def _service(self, record: str, slot: str, part: int) -> str:
        folder = os.path.realpath(str(_names().AIM_DIR))
        folder = os.fsencode(folder).decode("utf-8", "backslashreplace")
        return f"{_SERVICE}:{folder}:{record}:{slot}{part}"

    def _get(self, service: str) -> Optional[str]:
        try:
            return self._ring.get_password(service, _SERVICE)
        except Exception as e:
            raise KeyStoreError(f"{self.title} refused a read: {_first_line(e)}") from e

    def _set(self, service: str, value: str) -> None:
        try:
            self._ring.set_password(service, _SERVICE, value)
        except Exception as e:
            raise KeyStoreError(f"{self.title} refused a write: {_first_line(e)}") from e

    def _remove(self, service: str) -> None:
        try:
            self._ring.delete_password(service, _SERVICE)
        except Exception as e:
            raise KeyStoreError(f"{self.title} refused to delete an entry: {_first_line(e)}") from e

    def _empty_slot(self, record: str, slot: str) -> None:
        # Last part first: parts are found by counting from the first.
        parts = 0
        while self._get(self._service(record, slot, parts)) is not None:
            parts += 1
        for part in reversed(range(parts)):
            self._remove(self._service(record, slot, part))

    def check(self) -> None:
        """Write, read and delete an entry that holds no secret. Raises ``KeyStoreError``."""
        service = f"{_SERVICE}:check:{os.getpid()}:{threading.get_ident()}"
        self._set(service, "check")
        if self._get(service) != "check":
            raise KeyStoreError(f"{self.title} did not give back what was written to it")
        self._remove(service)

    # --- records ---------------------------------------------------------------

    def _change_index(self) -> ContextManager[None]:
        path = _index_location()
        return self._files.hold_lock(path.with_name(path.name + ".lock"))

    def _read(self, record: str) -> Any:
        for _ in range(5):
            entry = _read_index()["records"].get(record)
            if entry is None:
                break
            parts = [self._get(self._service(record, entry["slot"], part)) for part in range(entry["parts"])]
            if _read_index()["records"].get(record) != entry:
                continue  # Another process replaced the record meanwhile.
            if None not in parts:
                return json.loads("".join(parts))
            self._say_once(
                f"AIM key store: {_index_location()} lists {self._called(record)}, but {self.title} has none for this "
                f"folder: the folder is a copy or was moved, or the entry was deleted."
            )
            break
        else:
            raise KeyStoreError(f"{self._called(record)} kept changing while it was read")
        raise FileNotFoundError(errno.ENOENT, f"{self.title} holds no such record", record)

    def _holds(self, record: str) -> bool:
        try:
            self._read(record)
        except FileNotFoundError:
            return False
        except ValueError:
            pass
        return True

    def _write(self, record: str, value: Any) -> None:
        text = json.dumps(value)
        size = self._part_chars or len(text)
        parts = [text[start:start + size] for start in range(0, len(text), size)]
        with self._change_index():
            index = _read_index()
            entry = index["records"].get(record) or {"slot": "b", "revision": 0}
            old, new = entry["slot"], "a" if entry["slot"] == "b" else "b"
            self._empty_slot(record, new)
            for number, part in enumerate(parts):
                self._set(self._service(record, new, number), part)
            back = [self._get(self._service(record, new, number)) for number in range(len(parts))]
            if back != parts:
                self._empty_slot(record, new)
                raise KeyStoreError(f"{self.title} did not give back {self._called(record)} as it was written")
            index["records"][record] = {"slot": new, "parts": len(parts), "revision": entry["revision"] + 1}
            _write_private_json(_index_location(), index)
            try:
                self._empty_slot(record, old)
            except KeyStoreError as e:
                self._say_once(f"AIM key store: an older copy of {self._called(record)} is still in the key store: {e}")

    def _erase(self, record: str) -> bool:
        if not _index_location().parent.exists():
            return False
        with self._change_index():
            index = _read_index()
            for slot in ("a", "b"):
                self._empty_slot(record, slot)
            if index["records"].pop(record, None) is None:
                return False
            _write_private_json(_index_location(), index)
            return True

    # --- files that still hold a record ----------------------------------------

    def _file(self, record: str) -> Path:
        if record == _SDK_TOKEN:
            return self.sdk_token_location()
        if record == _LEGACY:
            return self.legacy_location()
        return self.agent_keys_location() / f"{record[len(_AGENTS):]}.json"

    def _called(self, record: str) -> str:
        """The record in words, for a message."""
        if record == _SDK_TOKEN:
            return "the SDK token"
        if record == _LEGACY:
            return "the legacy credentials"
        return f"the key of agent {record[len(_AGENTS):]!r}"

    def _say_once(self, line: str) -> None:
        if line not in self._said:
            self._said.add(line)
            _say(line)

    def _say_moved(self) -> None:
        if self._moved:
            _say(f"AIM key store: moved {', '.join(self._moved)} from files in {_names().AIM_DIR} to {self.title}; "
                 f"the files were removed.")
            self._moved = []

    def _settle(self, record: str) -> str:
        """Move the record's file into the key store if there is one, and name what answers now."""
        path = self._file(record)
        if not os.path.lexists(str(path)):
            return _FROM_STORE
        try:
            if record == _SDK_TOKEN:
                with self.sdk_token_lock():
                    return self._move(record, path)
            return self._move(record, path)
        except OSError as e:
            self._say_once(f"AIM key store: {path} was not moved to {self.title} and is still used: {_first_line(e)}")
            return _FROM_FILE

    def _move(self, record: str, path: Path) -> str:
        with self._change_index():
            try:
                before = path.read_bytes()
            except FileNotFoundError:
                return _FROM_STORE
            if path.is_symlink():
                self._say_once(f"AIM key store: {path} is a link, so it was not moved to {self.title} and is still used.")
                return _FROM_FILE
            try:
                value = _parse_record(before)
            except ValueError:
                return _FROM_STORE if self._holds(record) else _FROM_FILE
            try:
                held = self._read(record)
            except (FileNotFoundError, ValueError):
                held = None
            if (
                record.startswith(_AGENTS) and isinstance(held, dict) and held.get("private_key")
                and held["private_key"] != value.get("private_key")
            ):
                self._say_once(
                    f"AIM key store: {path} holds another key than {self.title} does for that agent. The one in "
                    f"{self.title} is used; move or delete the file."
                )
                return _TWO_KEYS
            if held != value:
                self._write(record, value)
            if path.read_bytes() != before:
                raise KeyStoreError("it changed while it was moved")
            path.unlink()
            self._moved.append(self._called(record))
            return _FROM_STORE

    def move_files(self) -> None:
        """Move every file that holds a record into the key store."""
        for record in (_SDK_TOKEN, _LEGACY):
            self._settle(record)
        agents_dir = self.agent_keys_location()
        for path in sorted(agents_dir.glob("*.json")):
            self._settle(_AGENTS + path.stem)
        self._say_moved()
        token_file = self.sdk_token_location()
        leftovers = [*agents_dir.glob(".*.json.*.tmp"), *token_file.parent.glob(f".{token_file.name}.*.tmp")]
        for path in leftovers:
            try:
                if time.time() - path.stat().st_mtime > _STALE_TEMPORARY_SECONDS:
                    path.unlink()
            except OSError:
                pass

    def _has(self, record: str) -> bool:
        answers = self._settle(record)
        self._say_moved()
        return answers == _FROM_FILE or self._holds(record)

    def _load(self, record: str, encoding: Optional[str] = LOCALE_ENCODING) -> Any:
        answers = self._settle(record)
        self._say_moved()
        if answers == _FROM_FILE:
            return _read_json(self._file(record), encoding)
        return self._read(record)

    def _store(self, record: str, value: Any) -> None:
        # The file goes first: one left after this write would be moved over it.
        answers = self._settle(record)
        self._say_moved()
        self._write(record, value)
        if answers != _TWO_KEYS:
            self._unlink(record)

    def _delete(self, record: str) -> bool:
        answers = self._settle(record)
        self._moved = []
        removed = self._unlink(record) if answers != _TWO_KEYS else False
        return self._erase(record) or removed

    def _unlink(self, record: str) -> bool:
        try:
            self._file(record).unlink()
            return True
        except FileNotFoundError:
            return False

    # --- agent key records ---------------------------------------------------

    def _agent(self, agent_name: str) -> str:
        return _AGENTS + self.agent_key_location(agent_name).stem

    def agent_key_location(self, agent_name: str) -> Path:
        return self._files.agent_key_location(agent_name)

    def agent_keys_location(self) -> Path:
        return self._files.agent_keys_location()

    def has_agent_key(self, agent_name: str) -> bool:
        return self._has(self._agent(agent_name))

    def read_agent_key(self, agent_name: str) -> Any:
        return self._load(self._agent(agent_name))

    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        self.prepare_agent_keys()
        self._store(self._agent(agent_name), record)

    def delete_agent_key(self, agent_name: str) -> bool:
        return self._delete(self._agent(agent_name))

    def agent_keys(self) -> Iterator[Tuple[Path, Any]]:
        listed = {record for record in _read_index()["records"] if record.startswith(_AGENTS)}
        listed.update(_AGENTS + path.stem for path in self.agent_keys_location().glob("*.json"))
        for record in sorted(listed):
            try:
                value = self._load(record)
            except Exception:
                continue
            yield self._file(record), value

    def prepare_agent_keys(self) -> None:
        ensure_private_dir(Path(_names().AIM_DIR))

    def check_agent_keys_writable(self) -> None:
        self.prepare_agent_keys()
        self.check()
        fd, probe = tempfile.mkstemp(dir=str(_index_location().parent), prefix=".", suffix=".probe")
        os.close(fd)
        os.unlink(probe)

    # --- the SDK token -------------------------------------------------------

    def _record_at(self, location: Optional[Path]) -> Optional[str]:
        """The record a location names, or None for a file the store was handed the path of."""
        if location is None or Path(location) == self.sdk_token_location():
            return _SDK_TOKEN
        return _LEGACY if Path(location) == self.legacy_location() else None

    def sdk_token_location(self) -> Path:
        return self._files.sdk_token_location()

    def has_sdk_token(self, location: Optional[Path] = None) -> bool:
        record = self._record_at(location)
        return self._has(record) if record else self._files.has_sdk_token(location)

    def read_sdk_token(self, location: Optional[Path] = None) -> Any:
        record = self._record_at(location)
        return self._load(record) if record else self._files.read_sdk_token(location)

    def write_sdk_token(self, record: Dict[str, Any]) -> None:
        ensure_private_dir(Path(_names().AIM_DIR))
        with self.sdk_token_lock():
            self._store(_SDK_TOKEN, record)

    def delete_sdk_token(self, location: Optional[Path] = None) -> bool:
        record = self._record_at(location)
        return self._delete(record) if record else self._files.delete_sdk_token(location)

    def sdk_token_is_owner_only(self) -> bool:
        if self._settle(_SDK_TOKEN) == _FROM_FILE:
            return self._files.sdk_token_is_owner_only()
        return self._holds(_SDK_TOKEN)

    def sdk_token_candidates(self) -> Iterator[Tuple[Any, Path]]:
        return self._files.sdk_token_candidates()

    def sdk_token_lock_location(self) -> Path:
        return self._files.sdk_token_lock_location()

    def sdk_token_lock(self, timeout: Optional[float] = None) -> ContextManager[None]:
        return self._files.sdk_token_lock(timeout)

    def remove_sdk_token_lock(self) -> None:
        path = self.sdk_token_lock_location()
        if not path.exists():
            return
        try:
            with self.sdk_token_lock(0):
                if not self.has_sdk_token():
                    path.unlink()
        except OSError:
            pass

    # --- the encrypted copy of the SDK token earlier releases wrote ----------
    #
    # It stays a file: it is encrypted under a key that is in the system key
    # store already, and it is only there to be read once and removed.

    def sdk_token_shadow_location(self, location: Optional[Path] = None) -> Path:
        return self._files.sdk_token_shadow_location(location)

    def has_sdk_token_shadow(self, shadow: Optional[Path] = None) -> bool:
        return self._files.has_sdk_token_shadow(shadow)

    def read_sdk_token_shadow(self, shadow: Optional[Path] = None) -> bytes:
        return self._files.read_sdk_token_shadow(shadow)

    def write_sdk_token_shadow(self, data: bytes, shadow: Optional[Path] = None) -> None:
        self._files.write_sdk_token_shadow(data, shadow)

    def delete_sdk_token_shadow(self, shadow: Optional[Path] = None) -> None:
        self._files.delete_sdk_token_shadow(shadow)

    # --- the legacy record ---------------------------------------------------

    def legacy_location(self) -> Path:
        return self._files.legacy_location()

    def has_legacy(self) -> bool:
        return self._has(_LEGACY)

    def read_legacy(self, encoding: Optional[str] = None) -> Any:
        return self._load(_LEGACY, encoding)

    def write_legacy(self, record: Dict[str, Any]) -> None:
        self._store(_LEGACY, record)

    def delete_legacy(self) -> None:
        self._delete(_LEGACY)


def _parse_record(data: bytes) -> Dict[str, Any]:
    """The JSON object in ``data``: UTF-8, or else the locale's encoding, which
    is what the SDK wrote before it wrote ASCII. ``ValueError`` when it is neither."""
    try:
        value = json.loads(data.decode("utf-8"))
    except UnicodeDecodeError:
        value = json.loads(data.decode(locale.getpreferredencoding(False)))
    if not isinstance(value, dict):
        raise ValueError("not a JSON object")
    return value


# =============================================================================
# THE STORE IN USE
# =============================================================================

KEY_STORE_ENV = "AIM_KEY_STORE"

_key_store: Optional[KeyStore] = None
_choosing = threading.RLock()


def _open_system_key_store() -> SystemKeyStore:
    """The system key store, checked. Raises ``KeyStoreError`` with the reason there is none."""
    try:
        import keyring
    except Exception as e:
        raise KeyStoreError(f"the keyring package cannot be imported: {_first_line(e)}") from e
    try:
        ring = keyring.get_keyring()
        # The chainer holds every keyring installed, some of which may be files.
        rings = [ring] if type(ring).__module__ != "keyring.backends.chainer" else list(ring.backends)
    except Exception as e:
        raise KeyStoreError(f"the keyring package offers none: {_first_line(e)}") from e
    for ring in rings:
        module = type(ring).__module__
        if module in SYSTEM_KEYRINGS:
            part_chars = WINDOWS_PART_CHARS if module == "keyring.backends.Windows" else None
            store = SystemKeyStore(ring, SYSTEM_KEYRINGS[module], part_chars)
            store.check()
            return store
    raise KeyStoreError("the keyring package found none on this machine")


def _records_elsewhere() -> List[str]:
    """The records this folder keeps in a system key store."""
    try:
        return sorted(_read_index()["records"])
    except OSError:
        return []


def _choose_key_store() -> Tuple[KeyStore, str]:
    """The store this process uses, and the line that says so."""
    asked = os.environ.get(KEY_STORE_ENV, "").strip().lower() or "auto"
    if asked not in ("auto", "system", "file"):
        raise KeyStoreError(f"{KEY_STORE_ENV} is {asked!r}; it can be auto, system or file")
    if asked == "file":
        why = f"{KEY_STORE_ENV}=file asks for files"
    else:
        try:
            store = _open_system_key_store()
            store.reason = "it is the system key store, and it answered a write, a read and a delete"
            return store, f"AIM key store: {store.title}, the system key store."
        except KeyStoreError as e:
            if asked == "system":
                raise KeyStoreError(f"{KEY_STORE_ENV}=system, but no system key store is available: {e}") from e
            why = f"no system key store is available: {e}"
    line = (f"AIM key store: plain files in {_names().AIM_DIR} ({why}). "
            f"Whoever copies them has the agents' keys and the SDK token.")
    elsewhere = _records_elsewhere()
    agents = [record[len(_AGENTS):] for record in elsewhere if record.startswith(_AGENTS)]
    if elsewhere:
        kept = [f"the key of agent {agent!r}" for agent in agents]
        kept += ["the SDK token"] if _SDK_TOKEN in elsewhere else []
        line += f" In the system key store, so not usable in this run: {', '.join(kept or ['the legacy credentials'])}."
    files = FileKeyStore(frozenset(agents))
    files.reason = why
    return files, line


def get_key_store() -> KeyStore:
    """The key store every module of the SDK reads and writes through.

    The first call in a process decides which backend that is, says so in one
    line on stderr, and moves the files of an existing file store when it is
    the system key store. Raises ``KeyStoreError`` when ``AIM_KEY_STORE`` asks
    for a store that is not available.
    """
    global _key_store
    if _key_store is None:
        with _choosing:
            if _key_store is None:
                store, line = _choose_key_store()
                _say(line)
                if isinstance(store, SystemKeyStore):
                    store.move_files()
                _key_store = store
    return _key_store


def key_store_to_read() -> KeyStore:
    """The key store, for a caller that only reads.

    A folder that keeps nothing reads the same in every backend, so no choice is
    made for it, and nothing printed: a signed-out ``aim-sdk status`` imports no
    keyring. Whoever writes calls ``get_key_store``.
    """
    if _key_store is None:
        files = FileKeyStore()
        if not (
            _index_location().exists() or files.has_sdk_token() or files.has_legacy()
            or any(files.agent_keys_location().glob("*.json"))
        ):
            return files
    return get_key_store()
