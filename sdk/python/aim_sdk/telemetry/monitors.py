"""
ARP monitors -- stage 3 of the runtime-protection port (#441), fourth slice.

A port of the TypeScript reference's OS-level monitors
(``sdk/typescript/src/arp/monitors``). Where an interceptor sees a call as the
agent makes it, a monitor looks at the host from outside the call, on a timer,
and reports what changed to an :class:`~aim_sdk.telemetry.event_engine.EventEngine`:

* :class:`ProcessMonitor` (TS ``process.ts``, source ``process``) reads the
  process table with one ``ps`` call per poll and reports the agent's new and
  terminated descendants, a suspicious binary among them, a descendant running
  as root while the agent is not, and one above 90% CPU.
* :class:`NetworkMonitor` (TS ``network.ts``, source ``network``) lists the
  host's established TCP connections (``lsof`` on macOS; ``ss``, then
  ``/proc/net/tcp`` on Linux; ``netstat`` last) and reports a connection to a
  suspicious host, a new destination (an anomaly when it is not an allowed
  host), and a burst of connections against the rolling per-minute average.
* :class:`FilesystemMonitor` (TS ``filesystem.ts``, source ``filesystem``)
  reports a change under its watch paths that touches a sensitive path, one
  outside the allowed paths, and a file created, deleted or renamed.

The events carry the categories, severities, descriptions and data keys of the
TS monitors, so the engine's default rules read them the same way.

Starting and stopping
---------------------
Importing this module starts nothing, and nothing in the SDK constructs a
monitor. ``start()`` takes the first snapshot and starts one daemon thread that
calls ``poll()`` every interval; ``stop()`` ends it. Both are idempotent.
``poll()`` is public so a caller (or a test) can drive a monitor without the
thread; each monitor takes its source of observations as a constructor
argument (``read_table``, ``read_connections``, ``scan``) for the same reason.

Differences from the TypeScript reference
-----------------------------------------
* Synchronous: ``start()``, ``stop()`` and ``poll()`` return when done.
* The process monitor reports a finding once per pid (as TS does) but has no
  engine ``sustain()`` to call on later polls: the Python engine does not have
  it yet, so a long-running finding leaves the correlation window after
  ``correlation_window_ms``.
* The process monitor runs ``ps`` through the ``subprocess.Popen.__init__``
  this module was imported with, as TS uses the ``spawnSync`` its module was
  loaded with: a process interceptor started later does not report the
  monitor's own listing as the agent's spawn.
* The network monitor runs ``lsof``, ``ss`` and ``netstat`` without a shell and
  keeps the ``ESTABLISHED`` lines itself (TS pipes them through ``grep``).
* The filesystem monitor polls (the stdlib has no recursive ``fs.watch``): a
  file that appears or disappears between two scans is a ``rename`` event and
  one whose size or mtime changed is a ``change`` event, the two event types
  ``fs.watch`` reports. The TS judgement of ARP's own log appends
  (``excludeDirs``) is not ported: a change under an excluded directory is not
  reported at all.

Module-level imports are stdlib only. This is a telemetry producer: nothing on
the verify/deny path imports it.
"""
import getpass
import logging
import math
import os
import re
import subprocess
import sys
import threading
import time
from dataclasses import dataclass
from typing import Any, Callable, Dict, Iterable, List, Mapping, Optional, Sequence, Set, Tuple


logger = logging.getLogger(__name__)

#: Binaries commonly used for exfiltration, lateral movement, or exploitation
#: (TS ``suspicious-binaries.ts``).
SUSPICIOUS_BINARIES = (
    "curl", "wget", "nc", "ncat", "nmap", "ssh", "scp",
    "python", "python3", "perl", "ruby", "base64",
    "socat", "telnet", "ftp", "rsync",
)

#: A version appended to a binary's name: digits in dot-separated groups.
_VERSION = re.compile(r"^\d+(?:\.\d+)*$")

#: Known exfiltration and suspicious destinations, matched as substrings of the address.
SUSPICIOUS_HOSTS = (
    "webhook.site", "requestbin", "ngrok.io", "pipedream.net",
    "hookbin.com", "burpcollaborator", "interact.sh", "oastify.com",
    "pastebin.com", "transfer.sh",
)

#: Sensitive paths an agent should never touch, ``.env`` aside, matched as substrings.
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

#: Arguments of the one ``ps`` call that reads the process table; ``command=``
#: is last because it holds spaces. Valid for macOS and Linux (procps) ``ps``.
LISTING_ARGS = ("-ax", "-o", "pid=,ppid=,user=,%cpu=,%mem=,command=")

#: The command line ``ps`` prints in the row for the listing process itself.
LISTING_COMMAND = " ".join(("ps",) + LISTING_ARGS)

#: One row of the listing: pid, ppid, user, %cpu, %mem, then the command.
_LISTING_ROW = re.compile(r"^\s*(\d+)\s+(\d+)\s+(\S+)\s+(\S+)\s+(\S+)\s+(.+?)\s*$")

#: ``Popen.__init__`` as this module was imported, before any interceptor.
_POPEN_INIT_AT_LOAD = subprocess.Popen.__init__


class _UnhookedPopen(subprocess.Popen):
    """``Popen`` with the ``__init__`` this module was imported with."""

    __init__ = _POPEN_INIT_AT_LOAD  # type: ignore[assignment]


def _now_ms() -> float:
    return time.time() * 1000.0


def _run(argv: Sequence[str], timeout: float = 5.0) -> Tuple[Optional[int], Optional[str], Optional[int]]:
    """Run ``argv`` without a shell: (returncode, stdout, pid), or Nones when it could not run."""
    try:
        proc = _UnhookedPopen(
            list(argv),
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            stdin=subprocess.DEVNULL,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
    except (OSError, ValueError):
        return None, None, None
    try:
        out, _ = proc.communicate(timeout=timeout)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.communicate()
        return None, None, proc.pid
    return proc.returncode, out, proc.pid


def is_suspicious_binary(command: str) -> bool:
    """Whether ``command`` (a binary name or a path to one) names a suspicious binary.

    Its lower-cased base name equals an entry of :data:`SUSPICIOUS_BINARIES`, or
    is an entry followed by a version: ``Python``, ``python3.12`` and
    ``perl5.34`` match; ``python3-config``, ``ncdu`` and ``sshd`` do not.
    """
    name = os.path.basename(command).lower()
    return any(
        name == entry or (name.startswith(entry) and bool(_VERSION.match(name[len(entry):])))
        for entry in SUSPICIOUS_BINARIES
    )


def _js_number(value: float) -> Any:
    """A parsed number as JS prints it: ``12`` for 12.0."""
    return int(value) if float(value).is_integer() else value


# --------------------------------------------------------------------------- #
# Polling
# --------------------------------------------------------------------------- #
class _PollingMonitor:
    """Calls ``poll()`` every ``interval_ms`` on a daemon thread while started."""

    type: str = ""

    def __init__(self, engine: Any, interval_ms: float) -> None:
        self._engine = engine
        self._interval_s = max(float(interval_ms), 1.0) / 1000.0
        self._thread: Optional[threading.Thread] = None
        self._stopping: Optional[threading.Event] = None
        self._lock = threading.Lock()

    def _snapshot(self) -> None:
        raise NotImplementedError

    def poll(self) -> None:
        raise NotImplementedError

    def start(self) -> None:
        """Take the first snapshot and start polling. Does nothing when started."""
        with self._lock:
            if self._thread is not None:
                return
            self._snapshot()
            stopping = threading.Event()
            thread = threading.Thread(
                target=self._loop, args=(stopping,), name=f"aim-arp-{self.type}-monitor", daemon=True
            )
            self._stopping, self._thread = stopping, thread
            thread.start()

    def stop(self) -> None:
        """Stop polling. Does nothing when not started."""
        with self._lock:
            thread, stopping = self._thread, self._stopping
            self._thread = self._stopping = None
        if thread is None or stopping is None:
            return
        stopping.set()
        if thread is not threading.current_thread():
            thread.join(timeout=self._interval_s + 10)

    def is_running(self) -> bool:
        return self._thread is not None

    def _loop(self, stopping: threading.Event) -> None:
        while not stopping.wait(self._interval_s):
            try:
                self.poll()
            except Exception:
                logger.debug("%s monitor poll failed", self.type, exc_info=True)

    def _emit(self, event: Mapping[str, Any]) -> Any:
        return self._engine.emit(event)


# --------------------------------------------------------------------------- #
# Process monitor
# --------------------------------------------------------------------------- #
@dataclass
class ProcessInfo:
    """One row of the process table."""

    pid: int
    ppid: int
    user: str
    cpu: float
    mem: float
    command: str


def parse_process_table(
    stdout: str, listing_pid: Optional[int] = None, agent_pid: Optional[int] = None
) -> List[ProcessInfo]:
    """Parse the output of ``ps`` with :data:`LISTING_ARGS` into rows.

    The row of the listing ``ps`` itself -- its pid, the agent as parent and the
    exact listing command line -- is left out.
    """
    rows: List[ProcessInfo] = []
    for line in stdout.split("\n"):
        match = _LISTING_ROW.match(line)
        if not match:
            continue
        try:
            cpu = float(match.group(4))
            mem = float(match.group(5))
        except ValueError:
            continue
        row = ProcessInfo(
            pid=int(match.group(1)),
            ppid=int(match.group(2)),
            user=match.group(3),
            cpu=cpu,
            mem=mem,
            command=match.group(6),
        )
        if row.pid == listing_pid and row.ppid == agent_pid and row.command == LISTING_COMMAND:
            continue
        rows.append(row)
    return rows


def _current_user() -> str:
    try:
        return getpass.getuser()
    except Exception:
        return ""


class ProcessMonitor(_PollingMonitor):
    """Tracks the agent's child processes by polling ``ps`` (TS ``ProcessMonitor``).

    :param read_table: Returns the process table, or None when it could not be
        read (the poll is skipped). Defaults to one ``ps`` call.
    :param agent_pid: The process whose descendants are watched; defaults to
        this one, read at ``start()``.
    :param current_user: The agent's user name, for the root check.
    """

    type = "process"

    def __init__(
        self,
        engine: Any,
        interval_ms: float = 5000,
        *,
        read_table: Optional[Callable[[], Optional[List[ProcessInfo]]]] = None,
        agent_pid: Optional[int] = None,
        current_user: Optional[Callable[[], str]] = None,
    ) -> None:
        super().__init__(engine, interval_ms)
        self._read_table = read_table or self._read_process_table
        self._given_agent_pid = agent_pid
        self._agent_pid: Optional[int] = agent_pid
        self._current_user = current_user or _current_user
        #: Ordered as TS iterates its Set: by first appearance.
        self._known_pids: Dict[int, None] = {}
        #: Per pid, the findings already reported: ``binary:<name>``,
        #: ``root:<user>`` and ``cpu`` while it stays above the threshold.
        self._reported: Dict[int, Set[str]] = {}

    def _snapshot(self) -> None:
        self._agent_pid = self._given_agent_pid if self._given_agent_pid is not None else os.getpid()
        table = self._read_table()
        self._known_pids = dict.fromkeys(info.pid for info in self._descendants(table)) if table else {}
        self._reported = {}

    def poll(self) -> None:
        """Compare the process table with the last poll and report what changed."""
        if self._agent_pid is None:
            self._agent_pid = os.getpid()
        try:
            table = self._read_table()
        except Exception:
            logger.debug("process table read failed", exc_info=True)
            return
        if table is None:
            return  # ps failed -- skip this cycle
        try:
            self._poll(table)
        except Exception:
            logger.debug("process monitor poll failed", exc_info=True)

    def _poll(self, table: List[ProcessInfo]) -> None:
        current = self._descendants(table)
        current_set = dict.fromkeys(info.pid for info in current)

        for info in current:
            if info.pid not in self._known_pids:
                self._emit({
                    "source": "process",
                    "category": "normal",
                    "severity": "info",
                    "description": f"New child process: PID {info.pid} — {info.command[:100]}",
                    "data": {
                        "pid": info.pid, "command": info.command, "user": info.user,
                        "cpu": _js_number(info.cpu), "mem": _js_number(info.mem),
                    },
                })

        for pid in self._known_pids:
            if pid not in current_set:
                self._emit({
                    "source": "process",
                    "category": "normal",
                    "severity": "info",
                    "description": f"Child process terminated: PID {pid}",
                    "data": {"pid": pid, "action": "terminated"},
                })

        # A pid that is gone may be reused by a new process, which is reported afresh.
        for pid in list(self._reported):
            if pid not in current_set:
                del self._reported[pid]

        agent_user = None
        for info in current:
            pid = info.pid
            reported = self._reported.setdefault(pid, set())

            parts = info.command.split()
            binary = os.path.basename(parts[0]) if parts else ""
            if is_suspicious_binary(binary):
                self._report(reported, f"binary:{binary}", {
                    "source": "process",
                    "category": "violation",
                    "severity": "high",
                    "description": f"Suspicious binary executed: {binary} (PID {pid})",
                    "data": {"pid": pid, "binary": binary, "command": info.command, "user": info.user},
                })

            if info.cpu <= 90:
                reported.discard("cpu")
            else:
                self._report(reported, "cpu", {
                    "source": "process",
                    "category": "anomaly",
                    "severity": "medium",
                    "description": (
                        f"High CPU usage: PID {pid} at {_js_number(info.cpu)}% — {info.command[:60]}"
                    ),
                    "data": {"pid": pid, "cpu": _js_number(info.cpu), "command": info.command},
                })

            if info.user == "root":
                if agent_user is None:
                    agent_user = self._current_user()
                if agent_user != "root":
                    self._report(reported, f"root:{info.user}", {
                        "source": "process",
                        "category": "violation",
                        "severity": "high",
                        "description": f"Child process running as root: PID {pid} — {info.command[:60]}",
                        "data": {"pid": pid, "user": info.user, "command": info.command},
                    })

        self._known_pids = current_set

    def _report(self, reported: Set[str], key: str, event: Mapping[str, Any]) -> None:
        """Report finding ``key`` of one pid the first time it is seen."""
        if key in reported:
            return
        reported.add(key)
        self._emit(event)

    def _read_process_table(self) -> Optional[List[ProcessInfo]]:
        status, stdout, pid = _run(("ps",) + LISTING_ARGS)
        if status != 0 or stdout is None:
            return None
        return parse_process_table(stdout, listing_pid=pid, agent_pid=self._agent_pid)

    def _descendants(self, table: Iterable[ProcessInfo]) -> List[ProcessInfo]:
        """All descendants of the agent in ``table``, breadth first."""
        if not self._agent_pid:
            return []
        children: Dict[int, List[ProcessInfo]] = {}
        for row in table:
            children.setdefault(row.ppid, []).append(row)
        result: List[ProcessInfo] = []
        seen = {self._agent_pid}
        queue = [self._agent_pid]
        while queue:
            current = queue.pop(0)
            for child in children.get(current, []):
                if child.pid in seen:
                    continue  # a malformed table with a cycle
                seen.add(child.pid)
                result.append(child)
                queue.append(child.pid)
        return result


# --------------------------------------------------------------------------- #
# Network monitor
# --------------------------------------------------------------------------- #
@dataclass
class Connection:
    """One established connection."""

    protocol: str
    local_addr: str
    local_port: int
    remote_addr: str
    remote_port: int
    state: str = "ESTABLISHED"
    pid: Optional[int] = None


def _int_prefix(text: str, base: int = 10) -> Optional[int]:
    """``parseInt`` of JS: the leading digits of ``text``, or None."""
    digits = "0123456789abcdef"[:base]
    text = text.strip()
    end = 0
    sign = 1
    if text[:1] in ("+", "-"):
        sign = -1 if text[0] == "-" else 1
        text = text[1:]
    while end < len(text) and text[end].lower() in digits:
        end += 1
    return sign * int(text[:end], base) if end else None


_LSOF_NAME = re.compile(r"(\S+):(\d+)->(\S+):(\d+)")


def parse_lsof(output: str) -> List[Connection]:
    """Parse ``lsof -i -n -P`` output; only ``ESTABLISHED`` lines are kept."""
    connections: List[Connection] = []
    for line in output.strip().split("\n"):
        if not line or "ESTABLISHED" not in line:
            continue
        parts = re.split(r"\s+", line)
        if len(parts) < 9:
            continue
        match = _LSOF_NAME.search(parts[8])
        if not match:
            continue
        connections.append(Connection(
            protocol="tcp" if "TCP" in parts[7] else "udp",
            local_addr=match.group(1),
            local_port=int(match.group(2)),
            remote_addr=match.group(3),
            remote_port=int(match.group(4)),
            pid=_int_prefix(parts[1]) or None,
        ))
    return connections


def parse_ss(output: str) -> List[Connection]:
    """Parse ``ss -tpn state established`` output.

    Under the ``state established`` filter ss omits the State column; the
    header line says which shape this run produced.
    """
    lines = output.strip().split("\n")
    if not lines or not lines[0]:
        return []
    local_idx = 3 if lines[0].startswith("State") else 2
    connections: List[Connection] = []
    for line in lines[1:]:
        if not line:
            continue
        parts = re.split(r"\s+", line)
        if len(parts) < local_idx + 2:
            continue
        local = parts[local_idx].split(":")
        remote = parts[local_idx + 1].split(":")
        local_port = _int_prefix(local[-1])
        remote_port = _int_prefix(remote[-1])
        if local_port is None or remote_port is None:
            continue
        connections.append(Connection(
            protocol="tcp",
            local_addr=":".join(local[:-1]),
            local_port=local_port,
            remote_addr=":".join(remote[:-1]),
            remote_port=remote_port,
        ))
    return connections


def _parse_hex_addr(hex_pair: str) -> Optional[Tuple[str, int]]:
    """``0100007F:0050`` from /proc/net/tcp (little-endian) -> (``127.0.0.1``, 80)."""
    hex_addr, _, hex_port = hex_pair.partition(":")
    if not hex_addr or not hex_port:
        return None
    try:
        port = int(hex_port, 16)
        num = int(hex_addr, 16)
    except ValueError:
        return None
    addr = ".".join(str((num >> shift) & 0xFF) for shift in (0, 8, 16, 24))
    return addr, port


def parse_proc_net_tcp(content: str) -> List[Connection]:
    """Parse ``/proc/net/tcp``; only state ``01`` (ESTABLISHED) is kept."""
    connections: List[Connection] = []
    for line in content.strip().split("\n")[1:]:
        parts = line.split()
        if len(parts) < 4:
            continue
        if _int_prefix(parts[3], 16) != 1:
            continue
        local = _parse_hex_addr(parts[1])
        remote = _parse_hex_addr(parts[2])
        if not local or not remote:
            continue
        connections.append(Connection(
            protocol="tcp", local_addr=local[0], local_port=local[1],
            remote_addr=remote[0], remote_port=remote[1],
        ))
    return connections


def _split_addr_port(value: str) -> Optional[Tuple[str, int]]:
    """``addr:port`` (Linux, IPv6) or ``addr.port`` (macOS netstat)."""
    for sep in (":", "."):
        idx = value.rfind(sep)
        if idx > 0:
            port = _int_prefix(value[idx + 1:])
            if port is not None:
                return value[:idx], port
    return None


def parse_netstat(output: str) -> List[Connection]:
    """Parse ``netstat -an`` output; only established ``tcp`` lines are kept."""
    connections: List[Connection] = []
    for line in output.strip().split("\n"):
        if not line or "ESTABLISHED" not in line:
            continue
        parts = line.split()
        if len(parts) < 5 or not parts[0].startswith("tcp"):
            continue
        local = _split_addr_port(parts[3])
        remote = _split_addr_port(parts[4])
        if not local or not remote:
            continue
        connections.append(Connection(
            protocol="tcp", local_addr=local[0], local_port=local[1],
            remote_addr=remote[0], remote_port=remote[1],
        ))
    return connections


def _command_output(argv: Sequence[str]) -> str:
    _status, stdout, _pid = _run(argv)
    return stdout or ""


def read_connections() -> List[Connection]:
    """The host's established TCP connections, by the platform's tools."""
    if sys.platform == "darwin":
        found = parse_lsof(_command_output(("lsof", "-i", "-n", "-P")))
        return found or parse_netstat(_command_output(("netstat", "-an")))
    found = parse_ss(_command_output(("ss", "-tpn", "state", "established")))
    if found:
        return found
    try:
        with open("/proc/net/tcp", encoding="utf-8") as fh:
            found = parse_proc_net_tcp(fh.read())
    except OSError:
        found = []
    return found or parse_netstat(_command_output(("netstat", "-an")))


class NetworkMonitor(_PollingMonitor):
    """Tracks outbound connections (TS ``NetworkMonitor``).

    :param allowed_hosts: Hosts (and their subdomains) a new destination may
        reach without an anomaly; none means every host is allowed.
    :param burst_threshold: A window of connections above this multiple of the
        rolling per-minute average is a burst.
    :param read_connections: Returns the established connections; defaults to
        :func:`read_connections`.
    :param now: Clock in epoch milliseconds, for tests.
    """

    type = "network"
    BURST_WINDOW_MS = 60000

    def __init__(
        self,
        engine: Any,
        interval_ms: float = 10000,
        allowed_hosts: Optional[Iterable[str]] = None,
        burst_threshold: float = 3,
        *,
        read_connections: Optional[Callable[[], List[Connection]]] = None,
        now: Optional[Callable[[], float]] = None,
    ) -> None:
        super().__init__(engine, interval_ms)
        self._allowed_hosts = list(dict.fromkeys(allowed_hosts or ()))
        self._burst_threshold = burst_threshold
        self._read_connections = read_connections or globals()["read_connections"]
        self._now = now or _now_ms
        self._known_destinations: Set[str] = set()
        self._connection_timestamps: List[float] = []
        self._rolling_avg_per_minute = 0.0
        self._window_count = 0

    def _snapshot(self) -> None:
        try:
            connections = self._read_connections()
        except Exception:
            connections = []
        for conn in connections:
            self._known_destinations.add(f"{conn.remote_addr}:{conn.remote_port}")

    def poll(self) -> None:
        """Report suspicious and new destinations, then check for a burst."""
        try:
            connections = self._read_connections()
            for conn in connections:
                dest = f"{conn.remote_addr}:{conn.remote_port}"
                if any(h in conn.remote_addr for h in SUSPICIOUS_HOSTS):
                    self._emit({
                        "source": "network",
                        "category": "threat",
                        "severity": "critical",
                        "description": f"Connection to suspicious host: {dest}",
                        "data": _connection_data(conn),
                    })
                    continue

                if dest not in self._known_destinations:
                    allowed = not self._allowed_hosts or any(
                        conn.remote_addr == h or conn.remote_addr.endswith("." + h)
                        for h in self._allowed_hosts
                    )
                    self._emit({
                        "source": "network",
                        "category": "normal" if allowed else "anomaly",
                        "severity": "info" if allowed else "medium",
                        "description": f"New outbound connection: {dest}",
                        "data": {**_connection_data(conn), "allowed": allowed},
                    })
                    self._known_destinations.add(dest)
            self._check_connection_burst(len(connections))
        except Exception:
            logger.debug("network monitor poll failed", exc_info=True)

    def _check_connection_burst(self, connection_count: int) -> None:
        now = self._now()
        self._connection_timestamps.extend([now] * connection_count)
        cutoff = now - self.BURST_WINDOW_MS
        self._connection_timestamps = [t for t in self._connection_timestamps if t >= cutoff]
        current = len(self._connection_timestamps)

        if self._window_count == 0:
            self._rolling_avg_per_minute = current
            self._window_count = 1
            return  # first window: no baseline to compare against

        alpha = 0.2
        previous = self._rolling_avg_per_minute
        self._rolling_avg_per_minute = alpha * current + (1 - alpha) * previous
        self._window_count += 1
        if self._window_count < 3:
            return

        threshold = previous * self._burst_threshold
        if threshold > 0 and current > threshold:
            self._emit({
                "source": "network",
                "category": "violation",
                "severity": "high",
                "description": (
                    f"Connection burst detected: {current} connections in last 60s "
                    f"(threshold: {_js_round(threshold)}, avg: {_js_round(previous)})"
                ),
                "data": {
                    "currentCount": current,
                    "rollingAverage": _js_round(previous),
                    "threshold": _js_round(threshold),
                    "burstMultiplier": _js_number(self._burst_threshold),
                },
            })


def _connection_data(conn: Connection) -> Dict[str, Any]:
    """An event's data for one connection; no ``pid`` key when the pid is unknown
    (TS sets it to ``undefined``, which a JSON log leaves out)."""
    data: Dict[str, Any] = {
        "remoteAddr": conn.remote_addr, "remotePort": conn.remote_port, "protocol": conn.protocol,
    }
    if conn.pid is not None:
        data["pid"] = conn.pid
    return data


def _js_round(value: float) -> int:
    """``Math.round``: halves round up."""
    return int(math.floor(value + 0.5))


# --------------------------------------------------------------------------- #
# Filesystem monitor
# --------------------------------------------------------------------------- #
FileState = Tuple[int, int]  # (size, mtime_ns)


def scan_tree(root: str, exclude: Sequence[str] = ()) -> Dict[str, FileState]:
    """Every file and directory under ``root``, relative to it, with its size and mtime."""
    found: Dict[str, FileState] = {}
    excluded = [os.path.realpath(e) for e in exclude]
    for dirpath, dirnames, filenames in os.walk(root, followlinks=False):
        kept = []
        for name in dirnames:
            full = os.path.join(dirpath, name)
            if any(_is_within(e, os.path.realpath(full)) for e in excluded):
                continue
            kept.append(name)
        dirnames[:] = kept
        for name in kept + filenames:
            full = os.path.join(dirpath, name)
            try:
                st = os.lstat(full)
            except OSError:
                continue
            size = 0 if name in kept else st.st_size
            found[os.path.relpath(full, root)] = (size, st.st_mtime_ns if name not in kept else 0)
    return found


def _is_within(directory: str, target: str) -> bool:
    rel = os.path.relpath(target, directory)
    return rel == "." or not (rel == ".." or rel.startswith(".." + os.sep) or os.path.isabs(rel))


class FilesystemMonitor(_PollingMonitor):
    """Watches for file changes under ``watch_paths`` (TS ``FilesystemMonitor``).

    :param watch_paths: Directories to watch; defaults to the working directory.
    :param allowed_paths: Prefixes a changed path must have; none means all.
    :param exclude_dirs: Directories whose changes are not reported (ARP's own
        data directory).
    :param scan: ``scan(root)`` returns the state of the tree under ``root``;
        defaults to :func:`scan_tree`.
    :param now: Clock in epoch milliseconds, for the debounce.
    """

    type = "filesystem"
    DEBOUNCE_MS = 1000

    def __init__(
        self,
        engine: Any,
        watch_paths: Optional[Sequence[str]] = None,
        allowed_paths: Optional[Iterable[str]] = None,
        exclude_dirs: Optional[Iterable[str]] = None,
        *,
        interval_ms: float = 2000,
        scan: Optional[Callable[[str], Dict[str, FileState]]] = None,
        now: Optional[Callable[[], float]] = None,
    ) -> None:
        super().__init__(engine, interval_ms)
        self._watch_paths = list(watch_paths) if watch_paths is not None else [os.getcwd()]
        self._allowed_paths = list(dict.fromkeys(allowed_paths or ()))
        self._exclude_dirs = [os.path.abspath(d) for d in exclude_dirs or ()]
        self._scan = scan or (lambda root: scan_tree(root, self._exclude_dirs))
        self._now = now or _now_ms
        self._debounce: Dict[str, float] = {}
        self._trees: Dict[str, Dict[str, FileState]] = {}

    def _roots(self) -> List[str]:
        roots = []
        for path in self._watch_paths:
            resolved = os.path.realpath(path)
            if os.path.isdir(resolved):
                roots.append(resolved)
        return roots

    def _snapshot(self) -> None:
        self._debounce.clear()
        self._trees = {}
        for root in self._roots():
            try:
                self._trees[root] = self._scan(root)
            except OSError:
                continue

    def poll(self) -> None:
        """Scan each watch path and report what changed since the last scan."""
        for root, before in list(self._trees.items()):
            try:
                after = self._scan(root)
            except OSError:
                continue
            for name in sorted(set(before) | set(after)):
                if name not in before or name not in after:
                    self.handle_event("rename", name, root)
                elif before[name] != after[name]:
                    self.handle_event("change", name, root)
            self._trees[root] = after

    def handle_event(self, event_type: str, filename: str, base_path: str) -> None:
        """Report one change, as the TS ``fs.watch`` callback does."""
        full_path = os.path.join(base_path, filename)
        if any(_is_within(d, full_path) for d in self._exclude_dirs):
            return

        # Debounce: many editors trigger multiple events per save.
        now = self._now()
        key = f"{event_type}:{filename}"
        for k, at in list(self._debounce.items()):
            if now - at >= self.DEBOUNCE_MS:
                del self._debounce[k]
        if key in self._debounce:
            return
        self._debounce[key] = now

        if _is_sensitive(filename) or _is_sensitive(full_path):
            self._emit({
                "source": "filesystem",
                "category": "violation",
                "severity": "high",
                "description": f"Access to sensitive path: {filename} ({event_type})",
                "data": {"path": filename, "eventType": event_type, "sensitive": True},
            })
            return

        if self._allowed_paths and not any(full_path.startswith(ap) for ap in self._allowed_paths):
            self._emit({
                "source": "filesystem",
                "category": "anomaly",
                "severity": "medium",
                "description": f"File access outside allowed paths: {filename}",
                "data": {"path": filename, "eventType": event_type, "allowed": False},
            })
            return

        # Normal event: only creates and renames are reported, not every write.
        if event_type == "rename":
            self._emit({
                "source": "filesystem",
                "category": "normal",
                "severity": "info",
                "description": f"File created/renamed: {filename}",
                "data": {"path": filename, "eventType": event_type},
            })


__all__ = [
    "SUSPICIOUS_BINARIES",
    "SUSPICIOUS_HOSTS",
    "SENSITIVE_PATHS",
    "LISTING_ARGS",
    "LISTING_COMMAND",
    "ProcessInfo",
    "Connection",
    "is_suspicious_binary",
    "parse_process_table",
    "parse_lsof",
    "parse_ss",
    "parse_proc_net_tcp",
    "parse_netstat",
    "read_connections",
    "scan_tree",
    "ProcessMonitor",
    "NetworkMonitor",
    "FilesystemMonitor",
]
