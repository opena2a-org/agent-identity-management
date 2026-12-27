"""
The key store: where the SDK keeps an agent's private key and the SDK token.

Every read and every write of an agent's key record, of the SDK token (which
holds the refresh token), and of the legacy file that held both, goes through
the ``KeyStore`` interface, and ``get_key_store()`` is the one place that
decides which backend answers. No other module of the SDK opens those files or
the system key store.

There are two backends.

``SystemKeyStore`` keeps each record in the operating system's key store,
reached through the ``keyring`` package (the Keychain on macOS, the Secret
Service on Linux, the Credential Manager on Windows). Under ``~/.aim`` it
leaves, at the path the file backend would use, a reference: a small JSON file
that says the record is in the system key store and holds no part of it. A
copy of ``~/.aim`` is then a copy of the references and not of the keys.

``FileKeyStore`` writes the files the SDK has always written, at the same
paths, with the same modes and contents:

    ~/.aim/
    ├── sdk_credentials.json        # the SDK token (0600)
    ├── sdk_credentials.json.lock   # serializes refreshes of the SDK token
    ├── sdk_credentials.encrypted   # LEGACY: an encrypted copy of the SDK token (0600)
    ├── agents/                     # 0700
    │   └── my-agent.json           # the key record of agent "my-agent" (0600)
    └── credentials.json            # LEGACY: an SDK token or agent keys

Which backend answers is decided once in a process, the first time a record
that exists is read or a record is written, and said then in one line on
stderr that starts ``Key store:``. A command that finds nothing stored decides
nothing and does not load the ``keyring`` package. ``key_store_status()`` gives the same decision to a caller, and
``aim-sdk status`` prints it. The environment variable ``AIM_KEY_STORE`` names
a backend: ``system``, ``file``, or ``auto`` (the default). With ``auto`` the
system key store is used when one stores, returns and deletes a probe record,
and the file backend otherwise (a container, a job with no session), and the
line gives the reason. With ``system`` and no usable key store the SDK raises
``KeyStoreUnavailable``: it does not write files in place of the store it was
told to use.

The file backend does not follow a reference the system backend left. A read
of one raises ``RecordInSystemKeyStore``, and so do a delete and a write: the
reference is kept as it is, because the key or token it names is still in the
system key store and the file backend cannot remove it there.

A reference whose record the store in use does not give names a key or token
that is stored and out of reach, not one that is absent. What a file is, is
read from the file (``is_reference_file``), whichever backend answers:
``agent_key_out_of_reach`` and ``sdk_token_kept_from_file_store`` say so to a
caller that would otherwise register an agent, make it a new key or start a
sign-in, and a message that tells the user what to remove asks the same.

With the system backend, a record an earlier run left in a file is moved the
first time it is read: the file is read, the record is written to the key
store, it is read back and compared, and only then is the file replaced by
its reference, in one step. A move interrupted at any point leaves the file
complete or the key store complete.

With the system backend every record has a lock of its own that keeps
processes apart: the SDK token the lock a sign-in and a refresh store it under,
and an agent's key record and the legacy record each a lock file beside the
record's file, removed when it is let go. A move, a write and a delete of a
record hold its lock, and act on the file as it is once the lock is held: two
processes that first use a record together make one move, and the second reads
what the first stored.

In the key store a record is kept with a header that names its kind and the
signature algorithm of the key it holds. The key itself, the post-quantum half
of a hybrid key included, is the software key the SDK generated: the store
keeps and returns it and takes no part in signing, so the algorithm can be
replaced by a later SDK and a record of an older suite still loads.

A backend that binds a key to hardware would be a third ``KeyStore`` chosen in
``_decide``. None exists.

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
import hashlib
import json
import os
import secrets
import stat
import sys
import tempfile
import threading
import time
from contextlib import ExitStack, contextmanager
from pathlib import Path
from typing import Any, ContextManager, Dict, Iterator, Optional, Tuple


class SDKCredentialsLockTimeout(TimeoutError):
    """Another process held the SDK credentials lock for longer than the timeout."""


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

# What the system backend leaves in a file whose record it keeps.
REFERENCE_TYPE = "key_store_reference"


def _is_reference(data: Any) -> bool:
    return isinstance(data, dict) and data.get("type") == REFERENCE_TYPE


class KeyNotInStore(OSError):
    """The record a location names is not in the key store that answers."""


class RecordInSystemKeyStore(KeyNotInStore):
    """The file a location names is a reference to a record in the system key
    store, and the file backend answers: it can neither read that record nor
    delete it, and does not write another over the reference."""


def _not_a_reference(data: Any, path: Path) -> Any:
    """``data`` as read from ``path`` by the file backend, unless it is a
    reference to the system key store, which the file backend cannot follow."""
    if _is_reference(data):
        raise RecordInSystemKeyStore(
            errno.ENOENT,
            "it is a reference to a record in the system key store, and the file key store is in use",
            str(path),
        )
    return data


def _unlink_record(path: Path) -> None:
    """Remove the file at ``path`` for the file backend, unless it is a
    reference to a record in the system key store.

    The file backend cannot remove that record. Were the reference removed,
    the key or token would stay in the key store and nothing under the SDK's
    folder would name it, so no later delete would reach it. The reference is
    kept and ``RecordInSystemKeyStore`` is raised: the caller does not report
    as deleted a record that is still stored. A file that cannot be read, or
    is not JSON, is removed as before.
    """
    try:
        data = _read_json(path, LOCALE_ENCODING)
    except (OSError, ValueError):
        data = None
    if _is_reference(data):
        raise RecordInSystemKeyStore(
            errno.EPERM,
            f"it is a reference to a record in the system key store, and the file key store is in use: "
            f"the record is still in the system key store and the reference was kept. Delete it in a "
            f"session that uses the system key store ({KEY_STORE_ENV} unset or set to system)",
            str(path),
        )
    path.unlink()


def _keep_reference(path: Path) -> None:
    """Raise ``RecordInSystemKeyStore`` when the file at ``path``, which the
    file backend is about to write a record over, is a reference to a record
    in the system key store.

    Written over, the reference would be gone as if it had been removed: the
    key or token it names would stay in the key store with nothing under the
    SDK's folder naming it, and a later delete would remove the new file and
    report that as done. The reference is kept and nothing is written. A
    file that cannot be read and one that is not JSON are written over as
    before, and where there is no file none is opened to look.
    """
    if not path.exists():
        return
    try:
        data = _read_json(path, LOCALE_ENCODING)
    except (OSError, ValueError):
        return
    if _is_reference(data):
        raise RecordInSystemKeyStore(
            errno.EPERM,
            f"it is a reference to a record in the system key store, and the file key store is in use: "
            f"the record is still in the system key store, and nothing was written over the reference. "
            f"Delete the record first, in a session that uses the system key store ({KEY_STORE_ENV} unset "
            f"or set to system). Where no session can reach that key store, as with a copy of the folder "
            f"on another machine, remove the file by hand",
            str(path),
        )


def _names():
    """The module that names the paths. Imported here: it imports this module."""
    from . import credentials

    return credentials


_lock_depth = threading.local()


class FileKeyStore(KeyStore):
    """Agent key records and the SDK token as JSON files, at the paths
    ``aim_sdk.credentials`` names: under ``~/.aim`` unless replaced there."""

    # --- agent key records ---------------------------------------------------

    def agent_key_location(self, agent_name: str) -> Path:
        return Path(_names().get_agent_credentials_path(agent_name))

    def agent_keys_location(self) -> Path:
        return Path(_names().AGENTS_DIR)

    def has_agent_key(self, agent_name: str) -> bool:
        return self.agent_key_location(agent_name).exists()

    def read_agent_key(self, agent_name: str) -> Any:
        path = self.agent_key_location(agent_name)
        return _not_a_reference(_read_json(path, LOCALE_ENCODING), path)

    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        self.prepare_agent_keys()
        _keep_reference(self.agent_key_location(agent_name))
        _write_private_json(self.agent_key_location(agent_name), record)

    def delete_agent_key(self, agent_name: str) -> bool:
        agent_file = self.agent_key_location(agent_name)
        if not agent_file.exists():
            return False
        _unlink_record(agent_file)
        return True

    def agent_keys(self) -> Iterator[Tuple[Path, Any]]:
        agents_dir = self.agent_keys_location()
        if not agents_dir.exists():
            return
        for agent_file in agents_dir.glob("*.json"):
            try:
                record = _not_a_reference(_read_json(agent_file, LOCALE_ENCODING), agent_file)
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
        path = Path(location or self.sdk_token_location())
        return _not_a_reference(_read_json(path, LOCALE_ENCODING), path)

    def write_sdk_token(self, record: Dict[str, Any]) -> None:
        ensure_private_dir(Path(_names().AIM_DIR))
        with self.sdk_token_lock():
            ensure_private_dir(self.sdk_token_location().parent)
            # Under the lock the system backend stores the token under, so
            # that no reference is put there between this look and the write.
            _keep_reference(self.sdk_token_location())
            _write_private_json(self.sdk_token_location(), record)

    def delete_sdk_token(self, location: Optional[Path] = None) -> bool:
        token_file = Path(location or self.sdk_token_location())
        if not token_file.exists():
            return False
        _unlink_record(token_file)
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

    @contextmanager
    def sdk_token_lock(self, timeout: Optional[float] = None):
        with self._sdk_token_locked(timeout, prepare=True):
            yield

    @contextmanager
    def _sdk_token_locked(self, timeout: Optional[float], prepare: bool):
        """The lock, as ``sdk_token_lock`` holds it. With ``prepare`` false the
        folder of the lock is left as it is found, for a holder that only
        reads there: it is not created and its mode is not changed."""
        with self._locked(self.sdk_token_lock_location(), timeout, prepare):
            yield

    @contextmanager
    def _locked(self, path: Path, timeout: Optional[float], prepare: bool, remove: bool = False):
        """Hold the cross-process lock that is the file at ``path``, reentrant
        within a thread. With ``remove`` the file is removed as the lock is let
        go, while it is still held: a process that waited on it then finds the
        path no longer names the file it locked and opens the path again."""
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
        fd = self._lock_named_file(path, time.monotonic() + wait, wait, prepare)
        try:
            held[key] = 1
            try:
                yield
            finally:
                held[key] = 0
                if remove:
                    try:
                        os.unlink(path)
                    except OSError:
                        pass  # Windows keeps a file that is open; it is locked again next time.
                _names()._unlock(fd)
        finally:
            os.close(fd)

    def _lock_named_file(self, path: Path, deadline: float, wait: float, prepare: bool = True) -> int:
        """Open and lock the file at ``path``; return its descriptor, locked.

        A process that opened the lock file before ``remove_sdk_token_lock``
        removed it locks a file no process opening the path afterwards sees, so
        holding that lock would keep nobody out. Such a lock is let go and the
        path opened again, until ``deadline``.
        """
        while True:
            if prepare:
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
        path = self.legacy_location()
        return _not_a_reference(_read_json(path, LOCALE_ENCODING if encoding is None else encoding), path)

    def write_legacy(self, record: Dict[str, Any]) -> None:
        legacy = self.legacy_location()
        _keep_reference(legacy)
        legacy.write_text(json.dumps(record, indent=2), encoding="utf-8")
        os.chmod(legacy, 0o600)

    def delete_legacy(self) -> None:
        _unlink_record(self.legacy_location())


# =============================================================================
# THE SYSTEM BACKEND
# =============================================================================

# The service every record is filed under in the system key store.
SYSTEM_SERVICE = "aim-sdk-keystore"

# A record is stored as text in parts of at most this many characters. The
# Windows Credential Manager holds 2560 bytes in one entry and the keyring
# package stores text there as UTF-16, two bytes a character; a hybrid key
# record is longer than that.
SYSTEM_PART_CHARS = 1000

_HEADER_FORMAT = 1

# How many seconds a read of the SDK token waits for the token lock before it
# leaves the move of the token's file to a later read.
SDK_TOKEN_MOVE_LOCK_WAIT = 5.0

# The same for a read of an agent's key record or of the legacy record, and
# the record's own lock.
RECORD_MOVE_LOCK_WAIT = 5.0

# How many times a read starts again on finding that another process replaced
# the record while it was read.
SYSTEM_READ_ATTEMPTS = 5


class KeyStoreUnavailable(RuntimeError):
    """The key store the SDK was told to use cannot be used."""


def _algorithm_of(kind: str, record: Any) -> Optional[str]:
    """The signature algorithm of the key in ``record``, as the record names it.

    An agent key record that names none was written before records named
    their algorithm, when every agent key was Ed25519.
    """
    if not isinstance(record, dict):
        return None
    for field in ("algorithm", "signature_algorithm", "signatureAlgorithm", "key_algorithm", "keyAlgorithm"):
        named = record.get(field)
        if isinstance(named, str) and named:
            return named
    if kind == "agent-key" and record.get("private_key"):
        return "Ed25519"
    return None


class SystemKeyStore(FileKeyStore):
    """Agent key records, the SDK token and the legacy record in the operating
    system's key store.

    ``vault`` is the key store: an object with ``get_password(service, name)``,
    ``set_password(service, name, text)`` and ``delete_password(service,
    name)``, as the ``keyring`` module has. ``name`` is what a message calls it.

    The file each record had is kept as a reference that holds no part of the
    record, so that what exists, what is listed and what a message cites stay
    the paths they were. The lock and the encrypted copy earlier releases
    wrote are files, as in the file backend: neither is written with a secret
    by this release.
    """

    def __init__(self, vault: Any, name: str = "system key store"):
        self.vault = vault
        self.name = name
        # The files whose move the key store refused, each said once.
        self._not_moved: set = set()

    # --- names in the key store ----------------------------------------------

    def _account(self, path: Path) -> str:
        """The name a record is filed under: its kind, and the folder it belongs to.

        The folder is part of the name so that two home folders of one user
        hold two sets of records, and a folder copied elsewhere names records
        the key store does not hold.
        """
        path = Path(os.path.abspath(str(path)))
        home = Path(os.path.abspath(str(_names().AIM_DIR)))
        scope = hashlib.sha256(str(home).encode("utf-8")).hexdigest()[:16]
        if path == Path(os.path.abspath(str(self.sdk_token_location()))):
            return f"{scope}/sdk-token"
        if path == Path(os.path.abspath(str(self.legacy_location()))):
            return f"{scope}/legacy"
        return f"{scope}/agent/{path.stem}"

    def _reference(self, account: str) -> Dict[str, Any]:
        return {"schemaVersion": "1.0", "type": REFERENCE_TYPE, "keyStore": "system", "account": account}

    # --- one record in the key store -----------------------------------------

    def _vault_call(self, what: str, method: str, *args: Any) -> Any:
        try:
            return getattr(self.vault, method)(SYSTEM_SERVICE, *args)
        except Exception as e:
            raise OSError(errno.EIO, f"the system key store could not {what}: {e}") from e

    def _header(self, account: str) -> Optional[Dict[str, Any]]:
        raw = self._vault_call("be read", "get_password", account)
        if raw is None:
            return None
        try:
            header = json.loads(raw)
        except ValueError:
            header = None
        if not isinstance(header, dict) or header.get("format") != _HEADER_FORMAT:
            raise OSError(errno.EIO, "the system key store holds a record this SDK cannot read")
        return header

    def _vault_read(self, account: str, path: Path) -> Any:
        """The record the key store holds under ``account``.

        A read holds no lock, and a write in another process removes the parts
        of the record it replaced once its header is stored. A read that
        finds a part gone, or parts that do not match the header it read,
        reads the header again, and when the header names another generation
        by then, reads the record again: a reader is given the record that was
        stored before the write or the one stored by it. When the header is
        unchanged the record is incomplete or altered, and ``OSError`` says so.
        """
        for _attempt in range(SYSTEM_READ_ATTEMPTS):
            header = self._header(account)
            if header is None:
                raise KeyNotInStore(
                    errno.ENOENT,
                    "the system key store holds no record for it: a copy of the folder is not a copy of the keys",
                    str(path),
                )
            parts = []
            for index in range(int(header.get("parts", 0))):
                part = self._vault_call("be read", "get_password", f"{account}#{header.get('generation')}#{index}")
                if part is None:
                    break
                parts.append(part)
            else:
                text = "".join(parts)
                if hashlib.sha256(text.encode("utf-8")).hexdigest() == header.get("sha256"):
                    return json.loads(text)
                part = text
            now = self._header(account)
            if now is not None and now.get("generation") == header.get("generation"):
                break
        if part is None:
            raise OSError(errno.EIO, "the system key store holds an incomplete record", str(path))
        raise OSError(errno.EIO, "the record in the system key store does not match its checksum", str(path))

    def _vault_write(self, account: str, kind: str, record: Any) -> None:
        """Store ``record``: a note of the generation about to be written and
        of the one it replaces, its parts under that generation, the header
        that names it, and then the removal of the generation before and of
        the note. A write that was interrupted is cleared away by the next
        from its note. A part of the generation before that the key store does
        not remove raises ``OSError`` and leaves the note, which names it, so
        that the next write or the delete of the record removes it: no part of
        a replaced key or token stays in the key store under no name. The
        caller holds the record's lock."""
        text = json.dumps(record)
        self._vault_sweep(account)
        before = None
        try:
            before = self._header(account)
        except OSError:
            pass
        generation = secrets.token_hex(8)
        parts = [text[i:i + SYSTEM_PART_CHARS] for i in range(0, len(text), SYSTEM_PART_CHARS)]
        note = {"generation": generation, "parts": len(parts)}
        if before is not None:
            note["before"] = {"generation": before.get("generation"), "parts": before.get("parts")}
        self._vault_call("be written", "set_password", f"{account}#writing", json.dumps(note))
        for index, part in enumerate(parts):
            self._vault_call("be written", "set_password", f"{account}#{generation}#{index}", part)
        header = {
            "format": _HEADER_FORMAT,
            "kind": kind,
            "algorithm": _algorithm_of(kind, record),
            "generation": generation,
            "parts": len(parts),
            "sha256": hashlib.sha256(text.encode("utf-8")).hexdigest(),
        }
        self._vault_call("be written", "set_password", account, json.dumps(header))
        self._vault_remove_parts(account, before)
        self._vault_call("be written", "delete_password", f"{account}#writing")

    def _vault_sweep(self, account: str) -> None:
        """Remove what a write of this record left when it was interrupted:
        the parts it wrote when it did not reach its header, and the parts of
        the generation before when it did. The caller holds the record's lock,
        so the note is not that of a write another process is making now.
        ``OSError`` when the key store does not remove one: the note stays."""
        raw = self._vault_call("be read", "get_password", f"{account}#writing")
        if raw is None:
            return
        try:
            note = json.loads(raw)
        except ValueError:
            note = None
        if isinstance(note, dict):
            try:
                current = self._header(account)
            except OSError:
                current = None
            if current is None or current.get("generation") != note.get("generation"):
                self._vault_remove_parts(account, note)
            else:
                self._vault_remove_parts(account, note.get("before"))
        self._vault_call("be written", "delete_password", f"{account}#writing")

    def _vault_remove_parts(self, account: str, named: Any) -> None:
        """Remove the parts of the generation ``named`` gives, a header or a
        note; ``OSError`` when the key store does not remove one."""
        if not isinstance(named, dict):
            return
        try:
            count = int(named.get("parts", 0))
        except (TypeError, ValueError):
            return
        for index in range(count):
            self._vault_remove(f"{account}#{named.get('generation')}#{index}")

    def _vault_delete(self, account: str) -> None:
        """Remove the record, and what an interrupted write of it left.

        Raises ``OSError`` when the key store cannot be read or refuses a
        removal: the caller then keeps the reference, and does not report as
        deleted a record the key store still holds. The parts, which are the
        record, go first, and the header and the note that name them go last,
        so that a delete that failed part way finds on the next try what is
        still to be removed.
        """
        header = self._header(account)
        raw = self._vault_call("be read", "get_password", f"{account}#writing")
        try:
            note = json.loads(raw) if raw is not None else None
        except ValueError:
            note = None
        replaced = note.get("before") if isinstance(note, dict) else None
        for named in (note, replaced, header):
            self._vault_remove_parts(account, named)
        self._vault_remove(account)
        self._vault_remove(f"{account}#writing")

    def _vault_remove(self, name: str) -> None:
        """Remove the entry ``name`` when the key store holds it; ``OSError``
        when the key store cannot say whether it does, or does not remove it."""
        if self._vault_call("be read", "get_password", name) is not None:
            self._vault_call("be changed", "delete_password", name)

    def _stored(self, account: str, kind: str, record: Any, path: Path) -> None:
        """Write ``record`` to the key store and prove it reads back the same."""
        self._vault_write(account, kind, record)
        if self._vault_read(account, path) != json.loads(json.dumps(record)):
            raise OSError(errno.EIO, "the system key store did not return the record it was given", str(path))

    # --- one record and the file that stands for it --------------------------

    def _record_lock_location(self, path: Path) -> Path:
        """Where the lock on the record whose file is ``path`` is kept: the
        token lock for the SDK token, and for any other record a file beside
        the record's own."""
        if self._is_own_token(path):
            return self.sdk_token_lock_location()
        return path.with_name(path.name + ".lock")

    @contextmanager
    def _record_locked(self, path: Path, timeout: Optional[float] = None):
        """Hold the cross-process lock on the record whose file is ``path``.

        Every move, write and delete of a record holds it, and with it the
        sweep of what an interrupted write left, so that no two processes
        change one record, in the key store or in its file, at the same time.
        The folder is left as it is found. The lock file of an agent's key
        record or of the legacy record is removed as the lock is let go; the
        token lock stays, as ``remove_sdk_token_lock`` describes.

        Raises ``SDKCredentialsLockTimeout`` when another holder keeps it past
        ``timeout`` seconds, or past the store's own wait when none is given.
        """
        own_token = self._is_own_token(path)
        with self._locked(self._record_lock_location(path), timeout, prepare=False, remove=not own_token):
            yield

    def _read(self, path: Path, kind: str, encoding: Optional[str] = LOCALE_ENCODING) -> Any:
        data = _read_json(path, encoding)
        if _is_reference(data):
            return self._vault_read(self._account(path), path)
        if isinstance(data, dict):
            return self._move_locked(path, kind, data, encoding)
        return data

    def _move_locked(self, path: Path, kind: str, seen: Dict[str, Any], encoding: Optional[str]) -> Any:
        """Move the record an earlier run left in the file at ``path``, under
        the record's lock, and return the record that is stored.

        Another process may be making this same move, or storing or deleting
        the record: a sign-in and a refresh store the SDK token under this
        lock. ``seen`` was read before the lock was held and may be older than
        what is stored by now, so the file is read again once the lock is
        held, and what it holds then is what is moved and returned: a record
        another process moved meanwhile is read from the key store and not
        written again, a record stored meanwhile is not replaced by the one
        before it, a record deleted meanwhile is not stored again, and two
        moves do not write one record at the same time.

        When the lock is not had within the wait for it
        (``SDK_TOKEN_MOVE_LOCK_WAIT`` seconds for the SDK token,
        ``RECORD_MOVE_LOCK_WAIT`` for any other record) nothing is written:
        the file stays as it is, one line on stderr says so, once for the
        file, and the caller is given ``seen``.
        """
        wait = SDK_TOKEN_MOVE_LOCK_WAIT if kind == "sdk-token" else RECORD_MOVE_LOCK_WAIT
        with ExitStack() as held:
            try:
                # A read leaves the folder as it is: the move writes into
                # it and does not change its mode.
                held.enter_context(self._record_locked(path, wait))
            except OSError as e:
                self._say_not_moved(path, e)
                return seen
            data = _read_json(path, encoding)
            if _is_reference(data):
                return self._vault_read(self._account(path), path)
            if isinstance(data, dict):
                self._move(path, kind, data)
            return data

    def _say_not_moved(self, path: Path, why: BaseException) -> None:
        if str(path) not in self._not_moved:
            self._not_moved.add(str(path))
            print(f"Key store: could not move {path} to the {self.name} ({why}). "
                  f"The file is unchanged and is still what the SDK reads.", file=sys.stderr)

    def _move(self, path: Path, kind: str, record: Dict[str, Any]) -> None:
        """Move the record an earlier run left in the file at ``path``. The
        caller holds the record's lock and has read ``record`` under it.

        The record is written to the key store and read back, and only then is
        the file replaced by its reference, in one step: until that step the
        file is the complete copy, and after it the key store is. When the key
        store refuses the record the file stays as it is, one line on stderr
        says so, once for a file, and the caller is given the record the file holds.
        """
        account = self._account(path)
        try:
            self._stored(account, kind, record, path)
        except Exception as e:
            self._say_not_moved(path, e)
            return
        _write_private_json(path, self._reference(account))
        print(f"Key store: moved {path} to the {self.name}. The file now holds a reference and no key or token.",
              file=sys.stderr)

    def _write(self, path: Path, kind: str, record: Dict[str, Any]) -> None:
        account = self._account(path)
        with self._record_locked(path):
            self._stored(account, kind, record, path)
            reference = self._reference(account)
            try:
                if _read_json(path, LOCALE_ENCODING) == reference:
                    os.chmod(path, 0o600)
                    return
            except (OSError, ValueError):
                pass
            _write_private_json(path, reference)

    def _delete(self, path: Path) -> bool:
        """Delete the record whose file is ``path``, under the record's lock.

        Whether there is a file is read again once the lock is held. What the
        key store holds under the record's name is removed first, whatever the
        file holds: a move that was interrupted can have left a copy there
        beside a file that is still the record. ``OSError`` from the key store
        is not passed over: the file then stays, and nothing is reported as
        deleted.
        """
        if not path.exists():
            return False
        with self._record_locked(path):
            if not path.exists():
                return False
            self._vault_delete(self._account(path))
            path.unlink()
            return True

    def _is_own_token(self, location: Optional[Path]) -> bool:
        own = os.path.abspath(str(self.sdk_token_location()))
        return location is None or os.path.abspath(str(location)) == own

    # --- agent key records ---------------------------------------------------

    def read_agent_key(self, agent_name: str) -> Any:
        return self._read(self.agent_key_location(agent_name), "agent-key")

    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        self.prepare_agent_keys()
        self._write(self.agent_key_location(agent_name), "agent-key", record)

    def delete_agent_key(self, agent_name: str) -> bool:
        return self._delete(self.agent_key_location(agent_name))

    def agent_keys(self) -> Iterator[Tuple[Path, Any]]:
        agents_dir = self.agent_keys_location()
        if not agents_dir.exists():
            return
        for agent_file in agents_dir.glob("*.json"):
            try:
                record = self._read(agent_file, "agent-key")
            except Exception:
                continue
            yield agent_file, record

    # --- the SDK token -------------------------------------------------------

    def read_sdk_token(self, location: Optional[Path] = None) -> Any:
        if not self._is_own_token(location):
            return super().read_sdk_token(location)
        return self._read(self.sdk_token_location(), "sdk-token")

    def write_sdk_token(self, record: Dict[str, Any]) -> None:
        ensure_private_dir(Path(_names().AIM_DIR))
        with self.sdk_token_lock():
            ensure_private_dir(self.sdk_token_location().parent)
            self._write(self.sdk_token_location(), "sdk-token", record)

    def delete_sdk_token(self, location: Optional[Path] = None) -> bool:
        if not self._is_own_token(location):
            return super().delete_sdk_token(location)
        return self._delete(self.sdk_token_location())

    # --- the legacy record ---------------------------------------------------

    def read_legacy(self, encoding: Optional[str] = None) -> Any:
        return self._read(self.legacy_location(), "legacy", LOCALE_ENCODING if encoding is None else encoding)

    def write_legacy(self, record: Dict[str, Any]) -> None:
        self._write(self.legacy_location(), "legacy", record)

    def delete_legacy(self) -> None:
        if not self._delete(self.legacy_location()):
            raise FileNotFoundError(errno.ENOENT, "no legacy record", str(self.legacy_location()))

    # --- every record an earlier run left in a file --------------------------

    def move_file_store(self) -> None:
        """Move every record the file backend left under the SDK's folder."""
        for _location, _record in self.agent_keys():
            pass
        for has, read in ((self.has_sdk_token, self.read_sdk_token), (self.has_legacy, self.read_legacy)):
            try:
                if has():
                    read()
            except (OSError, ValueError):
                pass


# =============================================================================
# THE STORE IN USE
# =============================================================================

KEY_STORE_ENV = "AIM_KEY_STORE"

# What the name of every probe record starts with.
_PROBE_ACCOUNT = "probe"

_key_store: Optional[KeyStore] = None
_key_store_status: Optional[Dict[str, Any]] = None


def _system_vault() -> Tuple[Any, Optional[str], Optional[str]]:
    """``(vault, name, None)`` of the system key store when it stores, returns
    and deletes a probe record, and ``(None, None, why)`` when it does not."""
    try:
        import keyring
    except ImportError:
        return None, None, "the keyring package is not installed"
    try:
        backend = keyring.get_keyring()
    except Exception as e:
        return None, None, f"the keyring package found no backend: {e}"
    kind = type(backend)
    name = f"{kind.__module__}.{kind.__name__}"
    if kind.__module__.startswith("keyring.backends.fail") or kind.__module__.startswith("keyring.backends.null"):
        return None, None, "this session has no key store the keyring package can reach"
    if kind.__module__.startswith("keyrings.alt"):
        return None, None, f"the only backend is {name}, which keeps what it is given in a file"
    # The probe has a name of its own, made for this one probe: another
    # process that probes at the same moment stores, reads and deletes its own
    # record, and neither reads nor removes this one.
    account = f"{_PROBE_ACCOUNT}/{secrets.token_hex(16)}"
    probe = secrets.token_hex(8)
    try:
        keyring.set_password(SYSTEM_SERVICE, account, probe)
        try:
            returned = keyring.get_password(SYSTEM_SERVICE, account)
        finally:
            keyring.delete_password(SYSTEM_SERVICE, account)
    except Exception as e:
        reason = " ".join(str(e).split()) or type(e).__name__
        return None, None, f"{name} did not store a probe record: {reason}"
    if returned != probe:
        return None, None, f"{name} did not return the probe record it was given"
    return keyring, name, None


def _decide() -> Tuple[KeyStore, Dict[str, Any]]:
    """The backend this process uses, and what is said about the choice."""
    folder = _names().AIM_DIR
    asked = os.environ.get(KEY_STORE_ENV, "").strip().lower() or "auto"
    if asked not in ("auto", "system", "file"):
        raise KeyStoreUnavailable(
            f"{KEY_STORE_ENV}={os.environ.get(KEY_STORE_ENV)!r} names no key store: use system, file or auto"
        )
    in_files = "Agent keys and the SDK token are JSON files there that only their owner can read."
    if asked == "file":
        return FileKeyStore(), {
            "backend": "file", "name": None, "reason": f"{KEY_STORE_ENV}=file",
            "line": f"Key store: files under {folder}, because {KEY_STORE_ENV}=file. {in_files}",
        }
    vault, name, why = _system_vault()
    if vault is not None:
        return SystemKeyStore(vault, f"system key store ({name})"), {
            "backend": "system", "name": name, "reason": None,
            "line": f"Key store: the system key store ({name}). Agent keys and the SDK token are kept "
                    f"there; the files under {folder} hold references to them.",
        }
    if asked == "system":
        raise KeyStoreUnavailable(
            f"{KEY_STORE_ENV}=system, and no system key store is available: {why}. "
            f"Nothing was written. Unset {KEY_STORE_ENV} or set it to file to keep keys in files under {folder}."
        )
    return FileKeyStore(), {
        "backend": "file", "name": None, "reason": f"no system key store is available: {why}",
        "line": f"Key store: files under {folder}, because no system key store is available ({why}). {in_files}",
    }


_say_decision = True

# Held while the backend is decided, so that two threads decide it once.
_deciding = threading.RLock()


def leave_decision_to_status() -> None:
    """Do not print the line that says which backend was decided.

    For a command whose whole output is one JSON object, which a wrapper may
    read with stderr joined to it. ``key_store_status()`` still gives the line,
    and a record moved out of a file is still said on stderr.
    """
    global _say_decision
    _say_decision = False


def _decide_now() -> KeyStore:
    """Decide the backend, say which in one line on stderr, and with the
    system backend move what the file backend left."""
    global _key_store, _key_store_status
    with _deciding:
        if _key_store is None:
            store, status = _decide()
            _key_store, _key_store_status = store, status
            if _say_decision:
                print(status["line"], file=sys.stderr)
            if isinstance(store, SystemKeyStore):
                store.move_file_store()
        return _key_store


class _FirstNeedKeyStore(FileKeyStore):
    """What ``get_key_store()`` gives until a record is read or written.

    Asking the operating system for its key store loads the ``keyring``
    package and stores a probe record, which a command that finds nothing
    stored has no need of. Whether a file exists, and where one would be, is
    answered from the folder, as both backends answer it. The first call that
    reads a record that exists, or writes or deletes one, decides the backend
    and is answered by it, as is every call after.
    """

    def read_agent_key(self, agent_name: str) -> Any:
        if not self.has_agent_key(agent_name):
            return super().read_agent_key(agent_name)
        return _decide_now().read_agent_key(agent_name)

    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        _decide_now().write_agent_key(agent_name, record)

    def delete_agent_key(self, agent_name: str) -> bool:
        if not self.has_agent_key(agent_name):
            return False
        return _decide_now().delete_agent_key(agent_name)

    def agent_keys(self) -> Iterator[Tuple[Path, Any]]:
        agents_dir = self.agent_keys_location()
        if not agents_dir.exists() or not any(agents_dir.glob("*.json")):
            return iter(())
        return _decide_now().agent_keys()

    def read_sdk_token(self, location: Optional[Path] = None) -> Any:
        if not self.has_sdk_token(location):
            return super().read_sdk_token(location)
        return _decide_now().read_sdk_token(location)

    def write_sdk_token(self, record: Dict[str, Any]) -> None:
        _decide_now().write_sdk_token(record)

    def delete_sdk_token(self, location: Optional[Path] = None) -> bool:
        if not self.has_sdk_token(location):
            return False
        return _decide_now().delete_sdk_token(location)

    def read_legacy(self, encoding: Optional[str] = None) -> Any:
        if not self.has_legacy():
            return super().read_legacy(encoding)
        return _decide_now().read_legacy(encoding)

    def write_legacy(self, record: Dict[str, Any]) -> None:
        _decide_now().write_legacy(record)

    def delete_legacy(self) -> None:
        if not self.has_legacy():
            return super().delete_legacy()
        _decide_now().delete_legacy()

    def holds_nothing(self) -> bool:
        agents_dir = self.agent_keys_location()
        return not (self.has_sdk_token() or self.has_legacy()
                    or (agents_dir.exists() and any(agents_dir.glob("*.json"))))


_first_need = _FirstNeedKeyStore()


def get_key_store() -> KeyStore:
    """The key store every module of the SDK reads and writes through.

    Which backend it is, is decided once in a process and said then in one
    line on stderr: at this call when ``AIM_KEY_STORE=file`` names it, and
    otherwise at the first read of a record that exists or the first write.
    """
    if _key_store is not None:
        return _key_store
    if os.environ.get(KEY_STORE_ENV, "").strip().lower() == "file":
        return _decide_now()
    return _first_need


def is_reference_file(path: Any) -> bool:
    """Whether the file at ``path`` is a reference to a record in the system
    key store. It is read from the file itself, whichever backend answers:
    removing such a file removes no key or token, and a record is stored
    though the file holds none. False when there is no file, or it cannot be
    read, or it is not JSON."""
    try:
        return _is_reference(_read_json(Path(path), LOCALE_ENCODING))
    except (OSError, ValueError):
        return False


def _reason(error: BaseException) -> str:
    return " ".join(str(getattr(error, "strerror", None) or error).split()) or type(error).__name__


def agent_key_out_of_reach(agent_name: str) -> Optional[str]:
    """Why the agent's key record cannot be read though one is stored, and
    None when it can be read or none is stored.

    The agent's file is then a reference to a record in the system key store
    that the store in use does not give: the file backend follows no
    reference, a key store that is not the one the record was put in holds
    nothing under its name, a key store can refuse to be read, and the key
    store the SDK was told to use can be unusable. The key is present and out
    of reach. A caller that would make a new key when the
    agent has none must not take this for an agent with no key.
    """
    store = get_key_store()
    if not is_reference_file(store.agent_key_location(agent_name)):
        return None
    try:
        store.read_agent_key(agent_name)
    except RecordInSystemKeyStore:
        return "the file key store is in use, which reads no record of the system key store"
    except (OSError, ValueError, KeyStoreUnavailable) as e:
        return _reason(e)
    return None


def sdk_token_kept_from_file_store() -> bool:
    """Whether the SDK token's file is a reference to a record in the system
    key store while the file backend answers: this session can then neither
    read the stored token, nor remove it, nor store another in its place."""
    store = get_key_store()
    if not is_reference_file(store.sdk_token_location()):
        return False
    try:
        store.read_sdk_token()
    except RecordInSystemKeyStore:
        return True
    except (OSError, ValueError, KeyStoreUnavailable):
        return False  # no file backend answers: the key store named cannot be used, or did not give the token
    return False


def key_store_status() -> Dict[str, Any]:
    """Which key store is in use: ``backend`` (``system``, ``file``,
    ``custom`` for a store a caller put in place, or None while nothing is
    stored and none has been chosen), ``name`` of the system key store,
    ``reason`` the file backend was chosen, and the ``line`` that says it."""
    store = get_key_store()
    if store is _first_need:
        if _first_need.holds_nothing():
            return {"backend": None, "name": None, "reason": None,
                    "line": f"Key store: not chosen yet, because nothing is stored under {_names().AIM_DIR}. "
                            f"It is chosen when a key or a token is first stored."}
        store = _decide_now()
    if _key_store_status is not None and isinstance(store, (FileKeyStore, SystemKeyStore)):
        expected = "system" if isinstance(store, SystemKeyStore) else "file"
        if _key_store_status["backend"] == expected:
            return dict(_key_store_status)
    if isinstance(store, SystemKeyStore):
        return {"backend": "system", "name": store.name, "reason": None,
                "line": f"Key store: the {store.name}. Agent keys and the SDK token are kept there."}
    if isinstance(store, FileKeyStore):
        return {"backend": "file", "name": None, "reason": None,
                "line": f"Key store: files under {_names().AIM_DIR}."}
    return {"backend": "custom", "name": type(store).__name__, "reason": None,
            "line": f"Key store: {type(store).__name__}, put in place by the program."}
