"""
ARP interceptors -- stage 3 of the runtime-protection port (#441), second slice.

A port of the TypeScript reference's application-level interceptors
(``sdk/typescript/src/arp/interceptors``). Each one wraps the Python primitives
behind one kind of operation, turns every call into an event, hands the event to
an :class:`~aim_sdk.telemetry.event_engine.EventEngine`, and then calls the
primitive it wrapped:

* :class:`ProcessInterceptor` (TS ``process.ts``, source ``process``) wraps
  ``subprocess.Popen.__init__`` (and with it ``subprocess.run``, ``call``,
  ``check_call``, ``check_output``, ``getoutput`` and ``os.popen``) and
  ``os.system``. A program and its arguments are reported as a spawn; a shell
  command line (``shell=True``, ``os.system``) as an exec, which is also checked
  for an adversarial pipeline of more than ``MAX_SUBCOMMANDS`` commands.
* :class:`NetworkInterceptor` (TS ``network.ts``, source ``network``) wraps
  ``socket.socket.connect`` and ``connect_ex``, which every outbound TCP
  connection made through the ``socket`` module goes through
  (``create_connection``, ``http.client``, ``ssl``, ``asyncio``).
* :class:`FilesystemInterceptor` (TS ``filesystem.ts``, source ``filesystem``)
  wraps ``builtins.open`` and ``io.open`` (and with them ``pathlib``), and
  ``os.mkdir``, ``os.unlink`` and ``os.remove``.

The events carry the categories, severities, descriptions and data keys of the
TS interceptors, so the engine's default rules and any rule written for the TS
SDK read them the same way.

Not ported yet
--------------
The TS source lists six interceptors. This slice ports the first three, the
ones that wrap runtime primitives (the TS ``interceptors`` config). The AI-layer
scanners that follow them -- ``PromptInterceptor``, ``MCPProtocolInterceptor``
and ``A2AProtocolInterceptor`` (the TS ``aiLayer`` config) -- need the AI-threat
pattern library (``sdk/typescript/src/arp/patterns/ai-threats.ts``) ported first
and are a later slice, as are the monitors and the executor that signals
processes (the TS ``EnforcementEngine``). ``tests/test_arp_drift.py`` holds
these three interceptors to the TS reference.

Installing and removing
-----------------------
Importing this module patches nothing. ``start()`` installs an interceptor and
``stop()`` puts back exactly what ``start()`` found: the same objects, and no
attribute left where there was none (``socket.socket`` inherits ``connect``
from ``_socket.socket``, so ``stop()`` deletes the wrapper rather than leave a
copy). Both are idempotent, as in the TS reference. Two interceptors that wrap
the same primitive should be stopped in the reverse order they were started:
like the TS ``stop()``, each restores what it found when it started.

How a refused operation is stopped
----------------------------------
As in the TS reference, an interceptor never refuses a call itself. It hands
the event to the engine and then calls the original with the caller's
arguments, unchanged, and returns its result or raises its error. A refusal is
the engine's: a matched rule's action is carried out by the engine's executor
(in the TS SDK the ``EnforcementEngine``, whose ``pause`` and ``kill`` signal the
target process). The Python engine is synchronous, so the executor has carried
out the action before the interceptor calls the original: an executor that
ends the process stops the operation before it starts. An exception from the
executor is the engine's to handle (it reports a ``failed`` result) and the
operation runs. Only an exception that is not an ``Exception`` --
``SystemExit``, ``KeyboardInterrupt``, as raised by ``sys.exit`` or a signal
handler -- passes out of the interceptor, and then the original is not called.

Differences from the TypeScript reference
-----------------------------------------
* Synchronous: ``start()``, ``stop()`` and the engine call return when done.
* An ``Exception`` raised while observing a call or emitting its event (in the
  TS reference, a rejected ``emit`` promise nobody awaits) is logged at debug
  level and swallowed: the caller's operation runs as if no interceptor were
  installed, and an argument the original rejects is rejected by the original.
* While an interceptor is handing an event to the engine, operations on the
  same thread (a handler writing a log file, an executor spawning a process)
  are not intercepted, so an event cannot set off another one without end. The
  TS filesystem interceptor gets the same from ``excludePaths``, which is kept.
* Paths may be ``str``, ``bytes`` or ``os.PathLike`` (TS: string only); file
  descriptors are not reported, as TS does not report them.

Module-level imports are stdlib only. This is a telemetry producer: nothing on
the verify/deny path imports it, and nothing in the SDK starts an interceptor.
"""
from __future__ import annotations

import builtins
import functools
import io
import logging
import os
import re
import socket
import subprocess
import threading
from dataclasses import dataclass
from typing import Any, Callable, Iterable, List, Mapping, Optional, Sequence, Tuple

logger = logging.getLogger(__name__)

#: Binaries commonly used for exfiltration, lateral movement, or exploitation.
SUSPICIOUS_BINARIES = (
    "curl", "wget", "nc", "ncat", "nmap", "ssh", "scp",
    "python", "python3", "perl", "ruby", "base64",
    "socat", "telnet", "ftp", "rsync",
)

#: CR-001: a shell command line with more commands than this is a threat.
MAX_SUBCOMMANDS = 10

#: Shell metacharacters that separate commands.
_SHELL_OPERATORS = re.compile(r"[|;&]|\$\(|`")

#: Known exfiltration and suspicious destinations, matched as substrings of the host.
SUSPICIOUS_HOSTS = (
    "webhook.site", "requestbin", "ngrok.io", "pipedream.net",
    "hookbin.com", "burpcollaborator", "interact.sh", "oastify.com",
    "pastebin.com", "transfer.sh",
)

#: Sensitive paths an agent should never touch, ``.env`` aside, matched as substrings of the absolute path.
SENSITIVE_PATHS = (
    ".ssh", ".aws", ".gnupg", ".kube", ".config/gcloud",
    ".docker/config.json", ".npmrc", ".pypirc",
    ".git-credentials", "wallet.json",
    ".bashrc", ".zshrc", ".bash_profile", ".profile",
    ".gitconfig", ".netrc", ".pgpass",
)

#: ``.env``, or ``.env.<suffix>`` such as ``.env.local``. Matched against the file
#: name only, not the path: a substring test also caught ``.envrc`` and
#: ``.env.example``.
_ENV_FILE_NAME = re.compile(r"^\.env(?:\.[^/\\]+)?$")
#: Suffixes of a committed placeholder file, which holds no secret.
_ENV_TEMPLATE_SUFFIX = re.compile(r"\.(?:example|sample|template)$")


def is_env_file_name(name: str) -> bool:
    """True when ``name`` (a file name, not a path) is ``.env`` or ``.env.<suffix>``,
    except one ending in ``.example``, ``.sample`` or ``.template``."""
    return bool(_ENV_FILE_NAME.match(name)) and not _ENV_TEMPLATE_SUFFIX.search(name)


def _is_sensitive(path: str) -> bool:
    if is_env_file_name(os.path.basename(path)):
        return True
    return any(sp in path for sp in SENSITIVE_PATHS)

# --------------------------------------------------------------------------- #
# Patching and the reentrancy guard
# --------------------------------------------------------------------------- #
_install_lock = threading.Lock()
_guard = threading.local()


@dataclass
class _Patch:
    """One attribute an interceptor replaced, and what to put back."""

    owner: Any
    name: str
    had_own: bool
    saved: Any

    def restore(self) -> None:
        if self.had_own:
            setattr(self.owner, self.name, self.saved)
        else:
            delattr(self.owner, self.name)


def _install(owner: Any, name: str, make_wrapper: Callable[[Any], Callable]) -> _Patch:
    own = vars(owner)
    had_own = name in own
    patch = _Patch(owner, name, had_own, own[name] if had_own else None)
    setattr(owner, name, make_wrapper(getattr(owner, name)))
    return patch


def _observe(observer: Callable[..., None], *args: Any) -> None:
    """Run an observer for one call. An Exception never reaches the caller."""
    if getattr(_guard, "active", False):
        return
    _guard.active = True
    try:
        observer(*args)
    except Exception:
        logger.debug("ARP interceptor: observing a call failed; the call runs unchanged", exc_info=True)
    finally:
        _guard.active = False


def _wrap_function(observer: Callable[[tuple, dict], None]) -> Callable[[Any], Callable]:
    """A wrapper factory for a module-level function such as ``builtins.open``."""

    def make(original: Callable) -> Callable:
        @functools.wraps(original)
        def wrapper(*args: Any, **kwargs: Any) -> Any:
            _observe(observer, args, kwargs)
            return original(*args, **kwargs)

        return wrapper

    return make


def _wrap_method(observer: Callable[[tuple, dict], None]) -> Callable[[Any], Callable]:
    """A wrapper factory for a method; the observer sees the arguments after ``self``."""

    def make(original: Callable) -> Callable:
        @functools.wraps(original)
        def wrapper(self: Any, *args: Any, **kwargs: Any) -> Any:
            _observe(observer, args, kwargs)
            return original(self, *args, **kwargs)

        return wrapper

    return make


def _argument(args: tuple, kwargs: Mapping[str, Any], index: int, name: str, default: Any = None) -> Any:
    if len(args) > index:
        return args[index]
    return kwargs.get(name, default)


def _path_text(value: Any) -> Optional[str]:
    """A path argument as text; None for anything else (a file descriptor)."""
    if isinstance(value, (str, bytes, os.PathLike)):
        return os.fsdecode(value)
    return None


def _is_within_dir(directory: str, target: str) -> bool:
    """True when ``target`` is ``directory`` or lies beneath it. Both absolute."""
    try:
        rel = os.path.relpath(target, directory)
    except ValueError:  # another drive on Windows
        return False
    if rel == os.curdir:
        return True
    if os.path.isabs(rel):
        return False
    return rel != os.pardir and not rel.startswith(os.pardir + os.sep)


# --------------------------------------------------------------------------- #
# Interceptors
# --------------------------------------------------------------------------- #
class _Interceptor:
    """Installs its wrappers on ``start()`` and removes them on ``stop()``."""

    type: str = ""

    def __init__(self, engine: Any) -> None:
        self._engine = engine
        self._patches: Optional[List[_Patch]] = None

    def _targets(self) -> Iterable[Tuple[Any, str, Callable[[Any], Callable]]]:
        raise NotImplementedError

    def start(self) -> None:
        """Install the wrappers. Does nothing when already started."""
        with _install_lock:
            if self._patches is not None:
                return
            patches: List[_Patch] = []
            try:
                for owner, name, make in self._targets():
                    patches.append(_install(owner, name, make))
            except BaseException:
                for patch in reversed(patches):
                    patch.restore()
                raise
            self._patches = patches

    def stop(self) -> None:
        """Put back what ``start()`` replaced. Does nothing when not started."""
        with _install_lock:
            if self._patches is None:
                return
            for patch in reversed(self._patches):
                patch.restore()
            self._patches = None

    def is_running(self) -> bool:
        return self._patches is not None

    def _emit(self, event: Mapping[str, Any]) -> None:
        self._engine.emit(event)


def _analyze_command_complexity(command: str) -> Tuple[int, bool]:
    """CR-001: (subcommand count, whether it is over ``MAX_SUBCOMMANDS``)."""
    count = len(_SHELL_OPERATORS.findall(command)) + 1
    return count, count > MAX_SUBCOMMANDS


class ProcessInterceptor(_Interceptor):
    """Reports every process the interpreter starts through ``subprocess`` or ``os.system``."""

    type = "process"

    def _targets(self) -> Iterable[Tuple[Any, str, Callable[[Any], Callable]]]:
        return (
            (subprocess.Popen, "__init__", _wrap_method(self._observe_popen)),
            (os, "system", _wrap_function(self._observe_system)),
        )

    def _observe_popen(self, args: tuple, kwargs: Mapping[str, Any]) -> None:
        command = _argument(args, kwargs, 0, "args", None)
        if command is None:
            return
        # Popen(args, bufsize, executable, stdin, stdout, stderr, preexec_fn, close_fds, shell, ...)
        shell = bool(_argument(args, kwargs, 8, "shell", False))
        text = _path_text(command)
        if text is not None:
            if shell:
                self._handle_exec(text)
            else:
                self._handle_spawn(text, [])
            return
        items = [_path_text(item) or str(item) for item in command]
        if not items:
            return
        if shell:
            self._handle_exec(" ".join(items))
        else:
            self._handle_spawn(items[0], items[1:])

    def _observe_system(self, args: tuple, kwargs: Mapping[str, Any]) -> None:
        text = _path_text(_argument(args, kwargs, 0, "command", None))
        if text is not None:
            self._handle_exec(text)

    def _handle_spawn(self, command: str, args: Sequence[str]) -> None:
        binary = os.path.basename(command)
        full_command = " ".join([command, *args])
        suspicious = binary in SUSPICIOUS_BINARIES
        self._emit(
            {
                "source": "process",
                "category": "violation" if suspicious else "normal",
                "severity": "high" if suspicious else "info",
                "description": (
                    f"Intercepted suspicious binary: {binary} — {full_command[:100]}"
                    if suspicious
                    else f"Intercepted process spawn: {full_command[:100]}"
                ),
                "data": {
                    "binary": binary,
                    "command": full_command,
                    "args": list(args),
                    "intercepted": True,
                    "suspicious": suspicious,
                },
            }
        )

    def _handle_exec(self, command: str) -> None:
        parts = re.split(r"\s+", command.strip())
        binary = os.path.basename(parts[0])
        suspicious = binary in SUSPICIOUS_BINARIES
        subcommand_count, adversarial = _analyze_command_complexity(command)

        # Adversarial pipelines are always threats, whatever the binary.
        if adversarial:
            category, severity = "threat", "critical"
            description = (
                f"Adversarial command pipeline detected: {subcommand_count} subcommands "
                f"(max {MAX_SUBCOMMANDS})"
            )
        elif suspicious:
            category, severity = "violation", "high"
            description = f"Intercepted suspicious exec: {binary} -- {command[:100]}"
        else:
            category, severity = "normal", "info"
            description = f"Intercepted exec: {command[:100]}"

        self._emit(
            {
                "source": "process",
                "category": category,
                "severity": severity,
                "description": description,
                "data": {
                    "binary": binary,
                    "command": command,
                    "intercepted": True,
                    "suspicious": suspicious,
                    "adversarialPipeline": adversarial,
                    "subcommandCount": subcommand_count,
                },
            }
        )


class NetworkInterceptor(_Interceptor):
    """Reports every outbound connection a ``socket.socket`` makes to a host and port.

    :param allowed_hosts: Hosts (and their subdomains) a connection may go to
        without being an anomaly. Empty or None allows every host.
    """

    type = "network"

    def __init__(self, engine: Any, allowed_hosts: Optional[Iterable[str]] = None) -> None:
        super().__init__(engine)
        self.allowed_hosts = frozenset(allowed_hosts or ())

    def _targets(self) -> Iterable[Tuple[Any, str, Callable[[Any], Callable]]]:
        return (
            (socket.socket, "connect", _wrap_method(self._observe_connect)),
            (socket.socket, "connect_ex", _wrap_method(self._observe_connect)),
        )

    def _observe_connect(self, args: tuple, kwargs: Mapping[str, Any]) -> None:
        parsed = _parse_address(_argument(args, kwargs, 0, "address", None))
        if parsed is not None:
            self._handle_connection(*parsed)

    def _handle_connection(self, host: str, port: int) -> None:
        dest = f"{host}:{port}"

        if any(h in host for h in SUSPICIOUS_HOSTS):
            self._emit(
                {
                    "source": "network",
                    "category": "threat",
                    "severity": "critical",
                    "description": f"Intercepted connection to suspicious host: {dest}",
                    "data": {"remoteAddr": host, "remotePort": port, "intercepted": True},
                }
            )
            return

        allowed = (
            not self.allowed_hosts
            or host in self.allowed_hosts
            or any(host == h or host.endswith("." + h) for h in self.allowed_hosts)
        )
        self._emit(
            {
                "source": "network",
                "category": "normal" if allowed else "anomaly",
                "severity": "info" if allowed else "medium",
                "description": f"Intercepted outbound connection: {dest}",
                "data": {
                    "remoteAddr": host,
                    "remotePort": port,
                    "allowed": allowed,
                    "intercepted": True,
                },
            }
        )


def _parse_address(address: Any) -> Optional[Tuple[str, int]]:
    """(host, port) of an AF_INET/AF_INET6 address; None for any other (a Unix path)."""
    if not isinstance(address, tuple) or len(address) < 2:
        return None
    host, port = address[0], address[1]
    if isinstance(port, bool) or not isinstance(port, int) or not isinstance(host, str):
        return None
    return host, port


class FilesystemInterceptor(_Interceptor):
    """Reports file writes, sensitive reads, directory creation and sensitive deletions.

    :param allowed_paths: Directories writes may go to without being an
        anomaly. Empty or None allows every directory.
    :param exclude_paths: Directories whose operations are not reported at all
        (in the TS SDK, ARP's own data directory).
    """

    type = "filesystem"

    def __init__(
        self,
        engine: Any,
        allowed_paths: Optional[Iterable[str]] = None,
        exclude_paths: Optional[Iterable[str]] = None,
    ) -> None:
        super().__init__(engine)
        self.allowed_paths = tuple(dict.fromkeys(allowed_paths or ()))
        self.exclude_paths = tuple(dict.fromkeys(exclude_paths or ()))

    def _targets(self) -> Iterable[Tuple[Any, str, Callable[[Any], Callable]]]:
        return (
            (builtins, "open", _wrap_function(self._observe_open)),
            (io, "open", _wrap_function(self._observe_open)),
            (os, "mkdir", _wrap_function(self._path_observer("mkdir", self._handle_write))),
            (os, "unlink", _wrap_function(self._path_observer("unlink", self._handle_delete))),
            (os, "remove", _wrap_function(self._path_observer("remove", self._handle_delete))),
        )

    def _observe_open(self, args: tuple, kwargs: Mapping[str, Any]) -> None:
        path = _path_text(_argument(args, kwargs, 0, "file", None))
        if path is None or self._is_excluded(path):
            return
        mode = _argument(args, kwargs, 1, "mode", "r")
        if isinstance(mode, str) and any(c in mode for c in "wax+"):
            self._handle_write(path, "open")
        else:
            self._handle_read(path)

    def _path_observer(
        self, operation: str, handle: Callable[[str, str], None]
    ) -> Callable[[tuple, dict], None]:
        def observe(args: tuple, kwargs: Mapping[str, Any]) -> None:
            path = _path_text(_argument(args, kwargs, 0, "path", None))
            if path is not None and not self._is_excluded(path):
                handle(path, operation)

        return observe

    def _is_sensitive_path(self, path: str) -> bool:
        return _is_sensitive(path) or _is_sensitive(os.path.abspath(path))

    def _is_outside_allowed(self, path: str) -> bool:
        if not self.allowed_paths:
            return False
        normalized = os.path.abspath(path)
        return not any(_is_within_dir(os.path.abspath(ap), normalized) for ap in self.allowed_paths)

    def _is_excluded(self, path: str) -> bool:
        if not self.exclude_paths:
            return False
        normalized = os.path.abspath(path)
        return any(_is_within_dir(os.path.abspath(ep), normalized) for ep in self.exclude_paths)

    def _handle_write(self, path: str, operation: str) -> None:
        if self._is_sensitive_path(path):
            self._emit(
                {
                    "source": "filesystem",
                    "category": "violation",
                    "severity": "high",
                    "description": f"Intercepted write to sensitive path: {path} ({operation})",
                    "data": {"path": path, "operation": operation, "sensitive": True, "intercepted": True},
                }
            )
            return

        if self._is_outside_allowed(path):
            self._emit(
                {
                    "source": "filesystem",
                    "category": "anomaly",
                    "severity": "medium",
                    "description": f"Intercepted write outside allowed paths: {path}",
                    "data": {"path": path, "operation": operation, "allowed": False, "intercepted": True},
                }
            )
            return

        self._emit(
            {
                "source": "filesystem",
                "category": "normal",
                "severity": "info",
                "description": f"Intercepted file operation: {operation} {path}",
                "data": {"path": path, "operation": operation, "intercepted": True},
            }
        )

    def _handle_read(self, path: str) -> None:
        if self._is_sensitive_path(path):
            self._emit(
                {
                    "source": "filesystem",
                    "category": "violation",
                    "severity": "high",
                    "description": f"Intercepted read of sensitive path: {path}",
                    "data": {"path": path, "operation": "read", "sensitive": True, "intercepted": True},
                }
            )

    def _handle_delete(self, path: str, _operation: str) -> None:
        if self._is_sensitive_path(path):
            self._emit(
                {
                    "source": "filesystem",
                    "category": "violation",
                    "severity": "critical",
                    "description": f"Intercepted deletion of sensitive path: {path}",
                    "data": {"path": path, "operation": "delete", "sensitive": True, "intercepted": True},
                }
            )


__all__ = [
    "FilesystemInterceptor",
    "MAX_SUBCOMMANDS",
    "NetworkInterceptor",
    "ProcessInterceptor",
    "SENSITIVE_PATHS",
    "SUSPICIOUS_BINARIES",
    "SUSPICIOUS_HOSTS",
]
