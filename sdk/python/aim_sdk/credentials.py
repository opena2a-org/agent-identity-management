"""
Centralized Credential Management for AIM SDK.

This module provides a clean separation between:
1. SDK credentials (OAuth tokens for authenticating the SDK itself)
2. Agent credentials (Ed25519 keys for registered agents)

Where they are kept is the key store's choice (``aim_sdk.keystore``): the
system key store where one is available, files where none is. The files:
    ~/.aim/
    ├── sdk_credentials.json      # SDK OAuth tokens
    ├── agents/
    │   ├── my-agent.json         # Agent "my-agent" keys
    │   └── other-agent.json      # Agent "other-agent" keys
    └── credentials.json          # LEGACY (auto-migrated)

This design ensures:
- No credential collisions (SDK auth vs Agent auth)
- Per-agent isolation (each agent has its own file)
- Clear error messages when wrong credential type found
- Automatic migration from legacy format
"""

import base64
import os
import sys
import json  # noqa: F401 - part of this module's namespace since before the key store
import errno
from contextlib import contextmanager
from pathlib import Path
from typing import Optional, Dict, Any, Tuple

if sys.platform == "win32":
    import msvcrt
else:
    import fcntl

# Every file this module names is read and written by the key store.
from .keystore import (
    KeyStoreError,
    SDKCredentialsLockTimeout,  # noqa: F401 - raised by sdk_credentials_lock
    ensure_private_dir as _ensure_private_dir,  # noqa: F401 - other modules import it from here
    get_key_store,
    key_store_to_read,
)

# Security logging for SOC monitoring
from .security_logging import security_logger, CredEventType


# =============================================================================
# PATH CONSTANTS
# =============================================================================

AIM_DIR = Path.home() / ".aim"
SDK_CREDENTIALS_FILE = AIM_DIR / "sdk_credentials.json"
AGENTS_DIR = AIM_DIR / "agents"
LEGACY_CREDENTIALS_FILE = AIM_DIR / "credentials.json"

# Schema version for future evolution
SCHEMA_VERSION = "1.0"

# How long a process waits for another process's refresh of the SDK credentials
# before giving up on its own. The holder makes at most two HTTP calls (refresh,
# then recovery), each with a 10-second timeout.
SDK_CREDENTIALS_LOCK_TIMEOUT = 60.0


# =============================================================================
# CREDENTIAL TYPE DETECTION
# =============================================================================

class CredentialType:
    """Types of credentials in the AIM ecosystem."""
    SDK_OAUTH = "sdk_oauth"      # SDK authentication (refreshToken, sdkTokenId)
    AGENT = "agent"              # Agent keys (agentId, privateKey)
    UNKNOWN = "unknown"          # Unrecognized format


class CredentialOrigin:
    """Where an SDK OAuth credential came from. It decides the recovery command."""
    LOGIN = "login"                # written by `aim-sdk login` (device grant)
    SDK_DOWNLOAD = "sdk_download"  # bundled with an SDK downloaded from the dashboard


# Keys only `aim-sdk login` writes into sdk_credentials.json. The dashboard's
# download bundle carries neither, and no refresh or recovery adds them.
# sdkTokenId, schemaVersion and type do NOT tell the two apart: every save
# stamps schemaVersion and type, and every token rotation writes sdkTokenId.
_LOGIN_ONLY_KEYS = ("accessToken", "organizationId")


# =============================================================================
# SERVER ADDRESS PARTS
# =============================================================================

# What a command prints, in one line, instead of using or showing a stored
# server address with a user name or password. `requests` sends that part as an
# `Authorization: Basic` header in place of the bearer token, and the address
# is never printed, so the user name and password stay off the screen.
STORED_ADDRESS_HAS_USER_INFO = (
    "The server address stored with the sign-in has a user name or password, so it is "
    "not used for a request; sign in again with: "
    "aim-sdk login --force --url <server address>"
)


def has_user_info(aim_url: Any) -> bool:
    """Whether the address holds a user name or password (an '@' before the host)."""
    if not isinstance(aim_url, str):
        return False
    rest = aim_url.strip().partition("//")[2] if "//" in aim_url else ""
    authority = rest.split("/", 1)[0].split("?", 1)[0].split("#", 1)[0]
    return "@" in authority


def may_hold_user_info(aim_url: Any) -> bool:
    """
    Whether the address text has an '@' anywhere, so it may hold a user name
    or password however it is spelled: one, three or no slashes after the
    scheme, backslashes, or no scheme at all. has_user_info only finds an '@'
    in the part after '//'. Such an address is never quoted in a message.
    """
    return isinstance(aim_url, str) and "@" in aim_url


def server_address_part_refusal(aim_url: Any) -> Optional[str]:
    """
    What a server address holds besides the scheme, host, port and path, as
    "has a user name or password", "has a query string" or "has a fragment",
    or None. The words do not repeat the address.
    """
    if not isinstance(aim_url, str):
        return None
    if has_user_info(aim_url):
        return "has a user name or password"
    url = aim_url.strip()
    if "#" in url:
        return "has a fragment"
    if "?" in url:
        return "has a query string"
    return None


def without_user_info(aim_url: str) -> str:
    """The address with any user name or password part left out, for output."""
    if not has_user_info(aim_url):
        return aim_url
    scheme, _, rest = aim_url.partition("//")
    end = len(rest)
    for mark in "/?#":
        index = rest.find(mark)
        if index != -1:
            end = min(end, index)
    authority, tail = rest[:end], rest[end:]
    return f"{scheme}//{authority.rpartition('@')[2]}{tail}"


def detect_credential_origin(data: Optional[Dict[str, Any]]) -> str:
    """Tell a credential written by ``aim-sdk login`` from an SDK-download one.

    Anything not recognisably a login credential, including no data at all, is
    treated as an SDK download, which keeps the long-standing recovery advice
    for every older file.
    """
    if isinstance(data, dict) and any(key in data for key in _LOGIN_ONLY_KEYS):
        return CredentialOrigin.LOGIN
    return CredentialOrigin.SDK_DOWNLOAD


def detect_credential_type(data: Dict[str, Any]) -> str:
    """
    Detect the type of credentials from their structure.

    Args:
        data: Parsed JSON credential data

    Returns:
        CredentialType constant
    """
    # SDK OAuth credentials have refreshToken
    if "refreshToken" in data or "refresh_token" in data:
        return CredentialType.SDK_OAUTH

    # Agent credentials have agent_id or agentId and private_key or privateKey
    has_agent_id = "agent_id" in data or "agentId" in data
    has_private_key = "private_key" in data or "privateKey" in data
    if has_agent_id or has_private_key:
        return CredentialType.AGENT

    # Check for nested agent credentials (old format: {"agent-name": {...}})
    for key, value in data.items():
        if isinstance(value, dict):
            if "agent_id" in value or "private_key" in value:
                return CredentialType.AGENT

    return CredentialType.UNKNOWN


# =============================================================================
# SDK CREDENTIALS (OAuth tokens for SDK authentication)
# =============================================================================

def get_sdk_credentials_path() -> Path:
    """Get the path to SDK credentials file."""
    return SDK_CREDENTIALS_FILE


def get_sdk_credentials_lock_path() -> Path:
    """The lock file that serializes refreshes of the SDK credentials file.

    It sits next to the credentials file and is never replaced: the
    credentials file itself is replaced on every save, so a lock taken on it
    would not be seen by a process that opened the new file. It is removed
    only with the credentials it guards, by ``remove_sdk_credentials_lock``.
    """
    return SDK_CREDENTIALS_FILE.with_name(SDK_CREDENTIALS_FILE.name + ".lock")


# The key store opens the lock file and calls these two on its descriptor.
def _try_lock(fd: int) -> bool:
    try:
        if sys.platform == "win32":
            os.lseek(fd, 0, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_NBLCK, 1)
        else:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        return True
    except OSError as e:
        if sys.platform != "win32" and e.errno not in (errno.EAGAIN, errno.EACCES, errno.EWOULDBLOCK):
            raise
        return False


def _unlock(fd: int) -> None:
    if sys.platform == "win32":
        os.lseek(fd, 0, os.SEEK_SET)
        msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
    else:
        fcntl.flock(fd, fcntl.LOCK_UN)


@contextmanager
def sdk_credentials_lock(timeout: Optional[float] = None):
    """Hold the cross-process lock on the SDK credentials file.

    Refresh tokens are single-use, so two processes sharing the credentials file
    must not both present the stored token: the one that loses the race presents
    a token the other already rotated, which the server refuses, and for a sign-in
    from ``aim-sdk login`` the server then ends the sign-in for both.
    Holding this lock across read, refresh and save makes the refresh happen
    once. The lock is reentrant within a thread, so a save made while it is held
    does not wait on itself.

    The lock keeps processes of this SDK apart. On Linux it does not keep a
    process of this SDK apart from a process of the Java SDK. That SDK locks the
    same file with a record lock (``FileChannel.tryLock``), which Linux holds
    separately from the ``flock`` taken here, so each takes its lock while the
    other holds its own. On macOS the two locks exclude each other.

    The lock is held on the file the lock path names once it is taken: a lock
    on a file that was removed while this process waited for it is let go and
    the path opened again (see ``remove_sdk_credentials_lock``).

    Raises:
        SDKCredentialsLockTimeout: another holder kept the lock past ``timeout``
            seconds (default ``SDK_CREDENTIALS_LOCK_TIMEOUT``).
    """
    with get_key_store().sdk_token_lock(timeout):
        yield


def remove_sdk_credentials_lock() -> None:
    """Remove the lock file once the SDK credentials file it guards is gone.

    ``aim-sdk logout`` calls this after deleting the credentials. The lock is
    taken without waiting, and the file is removed while it is held and only
    when no credentials file exists by then. A process of this SDK that opened
    the lock file before the removal finds, once it holds the lock, that the
    path no longer names that file, and opens the path again. A process of the
    Java SDK makes no such check: one that opened the file before the removal
    holds, for that one locked action, a lock on the removed file.

    The file is left in place when another holder has the lock, when the
    credentials file exists again, or when the removal fails.
    """
    get_key_store().remove_sdk_token_lock()


def read_sdk_credentials_file() -> Optional[Dict[str, Any]]:
    """Read the SDK credentials file alone, with no migration or discovery.

    Returns None when the file is missing, unreadable or not SDK credentials.
    """
    try:
        data = get_key_store().read_sdk_token()
    except (OSError, ValueError):
        return None
    if isinstance(data, dict) and detect_credential_type(data) == CredentialType.SDK_OAUTH:
        return data
    return None


def load_sdk_credentials() -> Optional[Dict[str, Any]]:
    """
    Load SDK OAuth credentials with intelligent fallback and migration.

    Lookup order:
    1. ~/.aim/sdk_credentials.json (new location)
    2. ~/.aim/credentials.json (legacy - migrate if SDK type)
    3. SDK package .aim/sdk_credentials.json (fresh download)

    Returns:
        SDK credentials dict or None if not found
    """
    store = key_store_to_read()

    # 1. Check new location first
    if store.has_sdk_token():
        try:
            data = store.read_sdk_token()
            if detect_credential_type(data) == CredentialType.SDK_OAUTH:
                security_logger.log_credential_event(
                    CredEventType.CREDENTIAL_LOADED,
                    credential_type="sdk_oauth",
                    success=True,
                    details={"source": "sdk_credentials.json", "token_id": data.get("sdkTokenId", "")[:8] + "..."}
                )
                return data
        except KeyStoreError:
            # The record is there and was refused: not the same as none.
            raise
        except Exception as e:
            security_logger.log_credential_event(
                CredEventType.CREDENTIAL_LOADED,
                credential_type="sdk_oauth",
                success=False,
                error=str(e),
                details={"source": "sdk_credentials.json"}
            )

    # 2. Check legacy location and migrate if SDK type
    if store.has_legacy():
        try:
            data = store.read_legacy()

            cred_type = detect_credential_type(data)

            if cred_type == CredentialType.SDK_OAUTH:
                # Migrate to new location
                _migrate_sdk_credentials(data)
                security_logger.log_credential_event(
                    CredEventType.CREDENTIAL_MIGRATED,
                    credential_type="sdk_oauth",
                    success=True,
                    details={"from": "credentials.json", "to": "sdk_credentials.json"}
                )
                return data

            elif cred_type == CredentialType.AGENT:
                # Agent credentials in legacy location - migrate them too
                _migrate_legacy_agent_credentials(data)
                security_logger.log_credential_event(
                    CredEventType.CREDENTIAL_TYPE_MISMATCH,
                    credential_type="agent",
                    success=False,
                    details={"expected": "sdk_oauth", "found": "agent", "source": "credentials.json"}
                )
                # Fall through to check SDK package

        except Exception as e:
            security_logger.log_credential_event(
                CredEventType.CREDENTIAL_LOADED,
                credential_type="sdk_oauth",
                success=False,
                error=str(e),
                details={"source": "credentials.json (legacy)"}
            )

    # 3. Check SDK package for fresh download
    found = _find_sdk_package_credentials()
    if found:
        sdk_package_creds, source_path = found
        # Install to home directory
        _install_sdk_credentials(sdk_package_creds, source_path)
        security_logger.log_credential_event(
            CredEventType.CREDENTIAL_CREATED,
            credential_type="sdk_oauth",
            success=True,
            details={"source": str(source_path), "installed_to": "sdk_credentials.json"}
        )
        return sdk_package_creds

    security_logger.log_credential_event(
        CredEventType.CREDENTIAL_LOADED,
        credential_type="sdk_oauth",
        success=False,
        error="SDK credentials not found in any location"
    )
    return None


def _kept_in(store, place: str) -> Dict[str, Any]:
    """What the security log says of where a record was saved."""
    return {"path": place, "permissions": "0600"} if store.holds_files else {"path": place}


def save_sdk_credentials(credentials: Dict[str, Any]) -> bool:
    """
    Save SDK OAuth credentials to the proper location.

    Args:
        credentials: SDK credentials dict

    Returns:
        True if saved successfully
    """
    try:
        # Add schema info
        credentials["schemaVersion"] = SCHEMA_VERSION
        credentials["type"] = CredentialType.SDK_OAUTH

        get_key_store().write_sdk_token(credentials)

        security_logger.log_credential_event(
            CredEventType.CREDENTIAL_SAVED,
            credential_type="sdk_oauth",
            success=True,
            details=_kept_in(get_key_store(), get_key_store().describe_sdk_token())
        )
        return True
    except Exception as e:
        security_logger.log_credential_event(
            CredEventType.CREDENTIAL_SAVED,
            credential_type="sdk_oauth",
            success=False,
            error=str(e)
        )
        print(f"Warning: Failed to save SDK credentials: {e}", file=sys.stderr)
        return False


def _find_sdk_package_credentials() -> Optional[Tuple[Dict[str, Any], Path]]:
    """
    Find SDK credentials in the installed package (for fresh downloads).

    Search order:
    1. Current working directory .aim/sdk_credentials.json
    2. SDK package root .aim/sdk_credentials.json
    3. Legacy locations with credentials.json
    """
    # The key store reads each place in that order; _sdk_package_root names the second.
    for data, path in key_store_to_read().sdk_token_candidates():
        try:
            if detect_credential_type(data) == CredentialType.SDK_OAUTH:
                return data, path
        except Exception:
            continue

    return None


def _sdk_package_root() -> Optional[Path]:
    """The folder that holds the installed package, where a downloaded SDK carries its ``.aim`` folder."""
    try:
        import aim_sdk
        return Path(aim_sdk.__file__).parent.parent
    except Exception:
        return None


def _install_sdk_credentials(credentials: Dict[str, Any], source_path: Optional[Path] = None) -> None:
    """Adopt SDK credentials discovered on this machine into the home directory.

    The credentials are read from the first existing path in the search order
    (CWD, the installed package dir, or the nearest ancestor ``.aim/``) -- they
    are NOT baked into the published package. The home location is the long-term
    source of truth; on subsequent runs the SDK reads from there first and
    ignores the discovered file (#178).
    """
    try:
        token_id = credentials.get("sdkTokenId") or credentials.get("sdk_token_id") or ""
        token_id_short = (token_id[:8] + "...") if token_id else "unknown"
        # Name the ACTUAL source path so this line is never mistaken for a
        # credential shipped inside the package -- it is not (see docstring).
        # Audit #37: the silent install path was how stale tokens crept into the
        # home file across demo-prep runs, so the adoption stays visible.
        origin = str(source_path) if source_path else "a discovered .aim directory"
        print(
            f"INFO: Adopting existing SDK credentials found at {origin} "
            f"(token {token_id_short}). Long-term source: {get_key_store().describe_sdk_token()}.",
            file=sys.stderr,
        )
        if save_sdk_credentials(credentials):
            print(f"SDK credentials installed to {get_key_store().describe_sdk_token()}", file=sys.stderr)
        else:
            print(f"SDK credentials were not installed to {get_key_store().describe_sdk_token()}; "
                  f"using them from {origin} for this run only.", file=sys.stderr)
    except Exception as e:
        print(f"Failed to install SDK credentials: {e}", file=sys.stderr)


def _migrate_sdk_credentials(credentials: Dict[str, Any]) -> None:
    """Migrate SDK credentials from legacy to new location."""
    try:
        # save_sdk_credentials reports its own failure and returns False; the
        # [OK] line used to print regardless, over a file that was never
        # written (#409).
        if save_sdk_credentials(credentials):
            print(f"[OK] SDK credentials migrated to {get_key_store().describe_sdk_token()}", file=sys.stderr)
        else:
            print(f"SDK credentials were not migrated to {get_key_store().describe_sdk_token()}; "
                  f"still reading them from {LEGACY_CREDENTIALS_FILE}.", file=sys.stderr)
    except Exception:
        pass


# =============================================================================
# AGENT CREDENTIALS (Ed25519 keys for registered agents)
# =============================================================================

def get_agent_credentials_path(agent_name: str) -> Path:
    """Get the path to an agent's credentials file."""
    # Sanitize agent name for filesystem
    safe_name = "".join(c if c.isalnum() or c in "-_" else "_" for c in agent_name)
    return AGENTS_DIR / f"{safe_name}.json"


def load_agent_credentials(agent_name: str) -> Optional[Dict[str, Any]]:
    """
    Load credentials for a specific agent.

    Lookup order:
    1. ~/.aim/agents/{agent_name}.json (new location)
    2. ~/.aim/credentials.json with nested agent data (legacy)

    Args:
        agent_name: Name of the agent

    Returns:
        Agent credentials dict or None if not found
    """
    store = key_store_to_read()

    # 1. Check new location
    if store.has_agent_key(agent_name):
        try:
            data = store.read_agent_key(agent_name)
            agent_id = data.get("agent_id", "")
            security_logger.log_credential_event(
                CredEventType.CREDENTIAL_LOADED,
                credential_type="agent",
                agent_name=agent_name,
                success=True,
                details={"source": f"agents/{agent_name}.json", "agent_id": (agent_id[:8] + "...") if agent_id else None}
            )
            return data
        except KeyStoreError:
            # The record is there and was refused. A caller told that there is
            # none would register a second agent under this name.
            raise
        except Exception as e:
            security_logger.log_credential_event(
                CredEventType.CREDENTIAL_LOADED,
                credential_type="agent",
                agent_name=agent_name,
                success=False,
                error=str(e)
            )

    # 2. Check legacy location (nested format)
    if store.has_legacy():
        try:
            data = store.read_legacy()

            # Check for nested agent data: {"agent-name": {...}}
            if agent_name in data and isinstance(data[agent_name], dict):
                agent_data = data[agent_name]
                # Migrate to new location
                save_agent_credentials(agent_name, agent_data)
                security_logger.log_credential_event(
                    CredEventType.CREDENTIAL_MIGRATED,
                    credential_type="agent",
                    agent_name=agent_name,
                    success=True,
                    details={"from": "credentials.json (nested)", "to": f"agents/{agent_name}.json"}
                )
                return agent_data

            # Check for flat agent data with matching name
            if data.get("name") == agent_name or data.get("agent_name") == agent_name:
                save_agent_credentials(agent_name, data)
                security_logger.log_credential_event(
                    CredEventType.CREDENTIAL_MIGRATED,
                    credential_type="agent",
                    agent_name=agent_name,
                    success=True,
                    details={"from": "credentials.json (flat)", "to": f"agents/{agent_name}.json"}
                )
                return data

        except Exception:
            pass

    return None


def _ensure_agents_dir() -> None:
    """Make the agents folder and the ``.aim`` folder that holds it private (``_ensure_private_dir``)."""
    get_key_store().prepare_agent_keys()


def check_agent_credentials_dir() -> None:
    """Prepare the agents folder as ``save_agent_credentials`` does, then create
    and remove an owner-only file in it.

    ``aim-sdk init`` runs this before it spends its single-use token, so a
    folder that cannot hold the key file is found while the token is unused:
    a folder with no group or other permission bits is left as it is, write
    permission included. Raises the ``OSError`` the file system raised.
    """
    get_key_store().check_agent_keys_writable()


def save_agent_credentials(agent_name: str, credentials: Dict[str, Any]) -> bool:
    """
    Save credentials for a specific agent.

    The ``.aim`` and agents folders are created with mode 0700, and one that
    exists with group or other permission bits loses them
    (``_ensure_private_dir``). The agent file is created with mode 0600, so it
    is never readable by other users, not even briefly.

    Args:
        agent_name: Name of the agent
        credentials: Agent credentials dict

    Returns:
        True if saved successfully
    """
    try:
        store = get_key_store()

        # Add schema info
        credentials["schemaVersion"] = SCHEMA_VERSION
        credentials["type"] = CredentialType.AGENT
        credentials["name"] = agent_name

        store.write_agent_key(agent_name, credentials)

        agent_id = credentials.get("agent_id", "")
        security_logger.log_credential_event(
            CredEventType.CREDENTIAL_SAVED,
            credential_type="agent",
            agent_name=agent_name,
            success=True,
            details=dict(
                _kept_in(store, store.describe_agent_key(agent_name)),
                agent_id=(agent_id[:8] + "...") if agent_id else None,
            )
        )
        return True
    except Exception as e:
        security_logger.log_credential_event(
            CredEventType.CREDENTIAL_SAVED,
            credential_type="agent",
            agent_name=agent_name,
            success=False,
            error=str(e)
        )
        print(f"Warning: Failed to save agent credentials: {e}", file=sys.stderr)
        return False


def delete_agent_credentials(agent_name: str) -> bool:
    """Delete credentials for a specific agent."""
    try:
        store = get_key_store()
        if store.delete_agent_key(agent_name):
            security_logger.log_credential_event(
                CredEventType.CREDENTIAL_DELETED,
                credential_type="agent",
                agent_name=agent_name,
                success=True,
                details={"path": store.describe_agent_key(agent_name)}
            )
        return True
    except Exception as e:
        security_logger.log_credential_event(
            CredEventType.CREDENTIAL_DELETED,
            credential_type="agent",
            agent_name=agent_name,
            success=False,
            error=str(e)
        )
        return False


# =============================================================================
# THE POST-QUANTUM HALF OF AN AGENT'S KEY
# =============================================================================
#
# It is a part of the agent's key record, beside the Ed25519 key, and names its
# own algorithm, so it can be replaced alone and a record without one (every
# record an earlier release wrote) is an Ed25519 record. It is always kept as a
# record and used in software: a store that binds the Ed25519 key to hardware
# would leave this half where a software update can change it.

PQC_KEY_FIELD = "post_quantum_key"


def save_agent_pqc_key(agent_name: str, keypair: Any) -> None:
    """Store an ML-DSA key pair with the agent's Ed25519 key, in place of any it had.

    Args:
        agent_name: Name of an agent whose credentials are saved.
        keypair: An ``aim_sdk.crypto`` ``MLDSAKeyPair``.

    Raises:
        LookupError: no credentials are saved for the agent.
        OSError: the key store refused the write. What was stored is unchanged.
    """
    record = load_agent_credentials(agent_name)
    if record is None:
        raise LookupError(f"No credentials are saved for agent {agent_name!r}")
    record[PQC_KEY_FIELD] = {
        "algorithm": getattr(keypair.algorithm, "value", keypair.algorithm),
        "public_key": keypair.public_key_base64(),
        "private_key": keypair.private_key_base64(),
    }
    get_key_store().write_agent_key(agent_name, record)


def load_agent_pqc_key(agent_name: str) -> Optional[Any]:
    """The agent's ML-DSA key pair as an ``MLDSAKeyPair``, or None when it has none.

    Raises:
        PQCKeyError: the stored key names an algorithm this release does not
            know. The Ed25519 key of the same record still loads.
    """
    stored = (load_agent_credentials(agent_name) or {}).get(PQC_KEY_FIELD)
    if not stored:
        return None
    from .crypto.pqc import Algorithm, MLDSAKeyPair, PQCKeyError

    try:
        algorithm = Algorithm(stored["algorithm"])
    except ValueError:
        raise PQCKeyError(
            f"The post-quantum key of agent {agent_name!r} is for {stored['algorithm']!r}, "
            f"which this release does not know"
        ) from None
    return MLDSAKeyPair(
        algorithm=algorithm,
        public_key=base64.b64decode(stored["public_key"]),
        private_key=base64.b64decode(stored["private_key"]),
    )


def list_agent_credentials() -> list:
    """List all agents with saved credentials.

    ``file`` is the agent's key file, and None when the key is in the system
    key store.
    """
    agents = []
    store = key_store_to_read()
    for f, data in store.agent_keys():
        try:
            agents.append({
                "name": data.get("name", f.stem),
                "agent_id": data.get("agent_id") or data.get("agentId"),
                "file": str(f) if store.holds_files else None
            })
        except Exception:
            pass
    return agents


def _agent_keys_place() -> str:
    """Where agent keys are kept, for a message."""
    store = get_key_store()
    return str(AGENTS_DIR) if store.holds_files else store.title


def _migrate_legacy_agent_credentials(data: Dict[str, Any]) -> None:
    """Migrate agent credentials from legacy format to new per-agent files."""
    try:
        _ensure_agents_dir()

        # Check for nested format: {"agent-name": {...}}
        for key, value in data.items():
            if isinstance(value, dict) and ("agent_id" in value or "private_key" in value):
                save_agent_credentials(key, value)
                print(f"[OK] Agent '{key}' credentials migrated to {_agent_keys_place()}", file=sys.stderr)

        # Check for flat format with name field
        if "agent_id" in data or "private_key" in data:
            name = data.get("name") or data.get("agent_name") or "default"
            save_agent_credentials(name, data)
            print(f"[OK] Agent '{name}' credentials migrated to {_agent_keys_place()}", file=sys.stderr)

    except Exception as e:
        print(f"Warning: Failed to migrate agent credentials: {e}", file=sys.stderr)


# =============================================================================
# ERROR MESSAGES
# =============================================================================

def print_sdk_credentials_not_found_error(aim_url: str = "http://localhost:8080") -> None:
    """Print a clear error message when SDK credentials are not found."""
    print()
    print("=" * 72)
    print("[FAIL] SDK CREDENTIALS NOT FOUND")
    print("=" * 72)
    print()
    print("No SDK authentication credentials found.")
    print()
    print("The SDK needs OAuth credentials to authenticate with the AIM server.")
    print("These are different from agent credentials (which store agent keys).")
    print()
    print("TO FIX:")
    print(f"  1. Visit your AIM dashboard: {aim_url}")
    print("  2. Go to Developers, then SDK & docs")
    print("  3. Download the Python SDK")
    print("  4. Extract and install: pip install -e aim-sdk-python/")
    print()
    print("Your downloaded SDK includes authentication credentials.")
    print("=" * 72)
    print()


def print_wrong_credential_type_error(found_type: str, agent_name: str = None, aim_url: str = "http://localhost:8080") -> None:
    """Print a clear error message when wrong credential type is found."""
    print()
    print("=" * 72)
    print("Warning: WRONG CREDENTIAL TYPE")
    print("=" * 72)
    print()

    if found_type == CredentialType.AGENT:
        if agent_name:
            print(f"Found agent credentials for '{agent_name}' but SDK credentials are needed.")
        else:
            print("Found agent credentials but SDK credentials are needed.")
        print()
        print("Agent credentials (Ed25519 keys for registered agents) and")
        print("SDK credentials (OAuth tokens for SDK authentication) are different.")
    else:
        print("Found unrecognized credential format.")

    print()
    print("TO FIX:")
    print(f"  1. Download a fresh SDK from: {aim_url}")
    print("  2. Go to Developers, then SDK & docs")
    print("  3. Extract and install: pip install -e aim-sdk-python/")
    print()
    print("Your existing agent credentials are safe and unchanged.")
    print("=" * 72)
    print()


def login_recovery_command(aim_url: str) -> str:
    """The command that replaces a rejected credential by signing in again.

    --force skips the "Re-authenticate? [y/N]" prompt the stale file would
    otherwise trigger, and save_sdk_credentials overwrites the file. An address
    with a user name or password is named by a placeholder, not printed.
    """
    if has_user_info(aim_url):
        aim_url = "<server address>"
    return f"aim-sdk login --url {aim_url} --force"


def refresh_rejected_fix(credentials: Optional[Dict[str, Any]], aim_url: str) -> str:
    """One-line recovery instruction for a rejected SDK refresh token."""
    if detect_credential_origin(credentials) == CredentialOrigin.LOGIN:
        return f"Sign in again: {login_recovery_command(aim_url)}"
    return (
        "Download a fresh SDK from your AIM dashboard (Developers, then SDK & docs), "
        f"or sign in from this machine: {login_recovery_command(aim_url)}"
    )


def print_token_expired_error(
    aim_url: str = "http://localhost:8080",
    credentials: Optional[Dict[str, Any]] = None,
) -> None:
    """Print a clear error message when the SDK refresh token is rejected.

    Audit #12: the prior wording told the user to "download a fresh SDK"
    without explaining WHY the local token stopped working — the most
    common cause is that another SDK installation rotated the refresh
    token (server-side rotation invalidates prior copies). This version
    names the cause and surfaces the local path so recovery is obvious.

    The fix depends on where the credential came from. One written by
    ``aim-sdk login`` is renewed by signing in again, which overwrites the
    file. One bundled with a dashboard SDK download is replaced by a fresh
    download, after removing the stale home copy the SDK would otherwise
    read first, and its causes include the server's maximum age for a
    download, which refreshing does not extend. Without ``credentials`` the
    download text is printed.
    """
    origin = detect_credential_origin(credentials)
    print()
    print("=" * 72)
    print("Warning: SDK REFRESH TOKEN REJECTED")
    print("=" * 72)
    print()
    print(f"The AIM server rejected the refresh token at {get_key_store().describe_sdk_token()}.")
    if origin == CredentialOrigin.LOGIN:
        print("This credential was created by `aim-sdk login`.")
        print()
        print("WHAT HAPPENED:")
        print("  The sign-in behind this token is no longer valid. One of these")
        print("  happened:")
        print()
        print("  • The sign-in expired or reached the server's maximum session age.")
        print("  • The session was signed out or revoked from the dashboard.")
        print("  • Another installation holding a copy of this file refreshed the")
        print("    token, and the server only honors the latest one.")
        print()
        print("TO RECOVER:")
        print("  Sign in again. This replaces the stored credential:")
        print(f"    {login_recovery_command(aim_url)}")
    else:
        print()
        print("WHAT HAPPENED:")
        print("  The server no longer accepts the refresh token in your local")
        print("  file. One of these happened:")
        print()
        print("  • Another SDK installation (different machine, different venv)")
        print("    refreshed the token and now holds the current one. The SDK")
        print("    rotates its refresh token on every successful refresh and")
        print("    the server only honors the latest one.")
        print("  • A previously bundled SDK download was used elsewhere.")
        print("  • The token was revoked manually from the dashboard.")
        print("  • The refresh token reached its 90-day expiry.")
        print("  • The SDK download reached the server's maximum age")
        print("    (SDK_TOKEN_FAMILY_MAX_AGE, 365 days by default). Refreshing")
        print("    does not extend it; a fresh download starts a new one.")
        print()
        print("TO RECOVER:")
        store = get_key_store()
        if store.holds_files:
            print(f"  1. Remove the stale file:  rm {store.describe_sdk_token()}")
        else:
            print("  1. Remove the stale token:  aim-sdk logout")
        print(f"  2. Download a fresh SDK from {aim_url} (Developers, then SDK & docs).")
        print("  3. Extract and install: pip install -e aim-sdk-python/")
        print()
        print("  Or sign in from this machine instead, which replaces the file:")
        print(f"    {login_recovery_command(aim_url)}")
    print()
    print("Your registered agents are not affected; only the SDK auth")
    print("credential needs replacing. Agent Ed25519 keys are separate and")
    print("remain valid.")
    print("=" * 72)
    print()
