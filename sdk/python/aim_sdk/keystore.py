"""
The key store: where the SDK keeps an agent's private key and the SDK token.

Every read and every write of an agent's key record, of the SDK token, and of
the legacy file that held both, goes through the ``KeyStore`` interface, and
``get_key_store()`` is the one place that decides which backend answers. No
other module of the SDK opens those files.

There is one backend, ``FileKeyStore``. It writes the files the SDK has always
written, at the same paths, with the same modes and contents:

    ~/.aim/
    ├── sdk_credentials.json        # the SDK token (0600)
    ├── sdk_credentials.json.lock   # serializes refreshes of the SDK token
    ├── sdk_credentials.encrypted   # LEGACY: an encrypted copy of the SDK token (0600)
    ├── agents/                     # 0700
    │   └── my-agent.json           # the key record of agent "my-agent" (0600)
    └── credentials.json            # LEGACY: an SDK token or agent keys

``aim_sdk.credentials`` names the paths (``AIM_DIR``, ``SDK_CREDENTIALS_FILE``,
``AGENTS_DIR``, ``LEGACY_CREDENTIALS_FILE``, ``get_agent_credentials_path``)
and says what a record means: its type, its schema fields, migration from the
legacy file, and the security log. It opens none of them. The file backend
reads those names from that module at the time of each call, so a value
replaced there is the one used. It reads the same way how long to wait for the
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
import json
import os
import stat
import sys
import tempfile
import threading
import time
from contextlib import contextmanager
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
        return _read_json(self.agent_key_location(agent_name), LOCALE_ENCODING)

    def write_agent_key(self, agent_name: str, record: Dict[str, Any]) -> None:
        self.prepare_agent_keys()
        _write_private_json(self.agent_key_location(agent_name), record)

    def delete_agent_key(self, agent_name: str) -> bool:
        agent_file = self.agent_key_location(agent_name)
        if not agent_file.exists():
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

    @contextmanager
    def sdk_token_lock(self, timeout: Optional[float] = None):
        path = self.sdk_token_lock_location()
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
# THE STORE IN USE
# =============================================================================

_key_store: Optional[KeyStore] = None


def get_key_store() -> KeyStore:
    """The key store every module of the SDK reads and writes through."""
    global _key_store
    if _key_store is None:
        _key_store = FileKeyStore()
    return _key_store
