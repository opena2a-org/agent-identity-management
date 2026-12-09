"""
ARP port, stage 3 (#441): the process, network and filesystem monitors.

Their behaviour against the TS reference is held by the ``monitors`` group of
``tests/test_arp_drift.py``. These tests cover what the reference cases cannot:
parsing the output of ``ps``, ``lsof``, ``ss``, ``/proc/net/tcp`` and
``netstat``, the polling thread, the filesystem scan, and that a monitor's own
``ps`` is not reported by a process interceptor started after it was imported.
"""
import os
import subprocess
import sys
import time

import pytest

from aim_sdk.telemetry import (
    EventEngine,
    FilesystemMonitor,
    NetworkMonitor,
    ProcessInterceptor,
    ProcessMonitor,
)
from aim_sdk.telemetry import monitors


class Clock:
    def __init__(self, ms=1_796_040_000_000):
        self.ms = ms

    def __call__(self):
        return self.ms


def _engine(clock=None):
    events = []
    engine = EventEngine([], now=clock or Clock())
    engine.on_event(events.append)
    return engine, events


# --------------------------------------------------------------------------- #
# Suspicious binaries
# --------------------------------------------------------------------------- #
@pytest.mark.parametrize(
    "name,expected",
    [
        ("curl", True), ("/usr/bin/curl", True), ("Python", True), ("python3.12", True),
        ("perl5.34", True), ("NC", True), ("python3-config", False), ("ncdu", False),
        ("sshd", False), ("", False), ("ls", False), ("python3.", False),
    ],
)
def test_is_suspicious_binary(name, expected):
    assert monitors.is_suspicious_binary(name) is expected


# --------------------------------------------------------------------------- #
# Parsing
# --------------------------------------------------------------------------- #
def test_parse_process_table_skips_the_listing_row_and_junk():
    out = (
        "    1     0 root      0.0  0.1 /sbin/launchd\n"
        "  100     1 alice     1.5  2.0 python agent.py --flag value\n"
        "  200   100 alice     0.0  0.0 " + monitors.LISTING_COMMAND + "\n"
        "  201   100 alice     0.0  0.0 " + monitors.LISTING_COMMAND + "\n"
        "garbage line\n"
        "\n"
    )
    rows = monitors.parse_process_table(out, listing_pid=200, agent_pid=100)
    assert [r.pid for r in rows] == [1, 100, 201]
    assert rows[1].command == "python agent.py --flag value"
    assert rows[1].cpu == 1.5 and rows[1].user == "alice" and rows[1].ppid == 1


def test_parse_lsof_keeps_established_connections():
    out = (
        "COMMAND   PID USER   FD   TYPE DEVICE SIZE/OFF NODE NAME\n"
        "node    4242 alice   20u  IPv4 0x1      0t0  TCP 10.0.0.2:50123->93.184.216.34:443 (ESTABLISHED)\n"
        "node    4242 alice   21u  IPv4 0x2      0t0  TCP *:8080 (LISTEN)\n"
        "dns       12 alice   22u  IPv4 0x3      0t0  UDP 10.0.0.2:5353->10.0.0.1:53 ESTABLISHED\n"
    )
    conns = monitors.parse_lsof(out)
    assert [(c.protocol, c.remote_addr, c.remote_port, c.pid) for c in conns] == [
        ("tcp", "93.184.216.34", 443, 4242),
        ("udp", "10.0.0.1", 53, 12),
    ]


def test_parse_ss_with_and_without_the_state_column():
    without_state = (
        "Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n"
        "0      0      10.0.0.2:50123     93.184.216.34:443\n"
        "0      0      [::1]:40000        [::1]:5432\n"
    )
    conns = monitors.parse_ss(without_state)
    assert [(c.local_port, c.remote_addr, c.remote_port) for c in conns] == [
        (50123, "93.184.216.34", 443),
        (40000, "[::1]", 5432),
    ]
    with_state = (
        "State Recv-Q Send-Q Local Address:Port Peer Address:Port\n"
        "ESTAB 0      0      10.0.0.2:50123     1.2.3.4:22\n"
    )
    assert [(c.remote_addr, c.remote_port) for c in monitors.parse_ss(with_state)] == [("1.2.3.4", 22)]
    assert monitors.parse_ss("") == []


def test_parse_proc_net_tcp_keeps_state_01():
    content = (
        "  sl  local_address rem_address   st tx_queue rx_queue\n"
        "   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000\n"
        "   1: 0200000A:C350 22D8B85D:01BB 01 00000000:00000000\n"
    )
    conns = monitors.parse_proc_net_tcp(content)
    assert [(c.local_addr, c.local_port, c.remote_addr, c.remote_port) for c in conns] == [
        ("10.0.0.2", 50000, "93.184.216.34", 443)
    ]


def test_parse_netstat_linux_and_macos_shapes():
    out = (
        "tcp        0      0 10.0.0.2:50123          93.184.216.34:443       ESTABLISHED\n"
        "tcp4       0      0  10.0.0.2.50124         1.2.3.4.22              ESTABLISHED\n"
        "udp4       0      0  10.0.0.2.5353          10.0.0.1.53             ESTABLISHED\n"
        "tcp4       0      0  *.8080                 *.*                     LISTEN\n"
    )
    conns = monitors.parse_netstat(out)
    assert [(c.remote_addr, c.remote_port) for c in conns] == [("93.184.216.34", 443), ("1.2.3.4", 22)]


# --------------------------------------------------------------------------- #
# Process monitor
# --------------------------------------------------------------------------- #
def _row(pid, ppid, command, user="alice", cpu=0.0):
    return monitors.ProcessInfo(pid=pid, ppid=ppid, user=user, cpu=cpu, mem=0.0, command=command)


def test_process_monitor_reports_root_children_once_when_the_agent_is_not_root():
    engine, events = _engine()
    table = {"rows": []}
    monitor = ProcessMonitor(
        engine, read_table=lambda: table["rows"], agent_pid=10, current_user=lambda: "alice"
    )
    monitor._snapshot()
    table["rows"] = [_row(11, 10, "sudo thing", user="root")]
    monitor.poll()
    monitor.poll()
    root = [e for e in events if "running as root" in e.description]
    assert len(root) == 1
    assert root[0].category == "violation" and root[0].severity == "high"
    assert root[0].data == {"pid": 11, "user": "root", "command": "sudo thing"}


def test_process_monitor_as_root_does_not_report_root_children():
    engine, events = _engine()
    monitor = ProcessMonitor(
        engine, read_table=lambda: [_row(11, 10, "x", user="root")], agent_pid=10, current_user=lambda: "root"
    )
    monitor.poll()
    assert [e.description for e in events] == ["New child process: PID 11 — x"]


def test_process_monitor_survives_a_failing_reader():
    engine, events = _engine()

    def boom():
        raise RuntimeError("ps exploded")

    monitor = ProcessMonitor(engine, read_table=boom, agent_pid=10)
    monitor.poll()
    assert events == []


def test_process_monitor_ignores_a_cycle_in_a_malformed_table():
    engine, events = _engine()
    rows = [_row(11, 10, "a"), _row(12, 11, "b"), _row(11, 12, "a again")]
    monitor = ProcessMonitor(engine, read_table=lambda: rows, agent_pid=10)
    monitor.poll()
    assert [e.data["pid"] for e in events] == [11, 12]


def _ps_runs():
    status, _out, _pid = monitors._run(("ps",) + monitors.LISTING_ARGS)
    return status == 0


@pytest.mark.skipif(sys.platform == "win32", reason="ps is POSIX")
def test_process_monitor_sees_a_real_child_and_its_own_ps_is_not_listed():
    if not _ps_runs():
        pytest.skip("ps cannot run here (sandboxed host)")
    engine, events = _engine()
    monitor = ProcessMonitor(engine, interval_ms=60_000)
    monitor._snapshot()
    child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"])
    try:
        monitor.poll()
    finally:
        child.kill()
        child.wait()
    new = [e for e in events if e.description.startswith("New child process")]
    assert child.pid in [e.data["pid"] for e in new]
    assert not any(e.data.get("command") == monitors.LISTING_COMMAND for e in events)


def test_a_process_interceptor_does_not_report_the_monitors_own_commands():
    """The monitor runs its tools through the Popen it was imported with."""
    seen = []
    engine = EventEngine([])
    engine.on_event(seen.append)
    interceptor = ProcessInterceptor(engine)
    interceptor.start()
    try:
        status, out, pid = monitors._run((sys.executable, "-c", "print('monitor')"))
        subprocess.run([sys.executable, "-c", "print('agent')"], check=False, capture_output=True)
    finally:
        interceptor.stop()
    assert (status, out.strip()) == (0, "monitor") and pid
    reported = [e.data.get("args") for e in seen]
    assert reported == [["-c", "print('agent')"]]


def test_run_reports_a_missing_tool_as_none():
    assert monitors._run(("aim-arp-no-such-tool-xyz",)) == (None, None, None)


def test_process_monitor_start_and_stop_are_idempotent():
    engine, _events = _engine()
    polls = []
    monitor = ProcessMonitor(engine, interval_ms=10, read_table=lambda: polls.append(1) or [], agent_pid=10)
    assert not monitor.is_running()
    monitor.start()
    monitor.start()
    assert monitor.is_running()
    deadline = time.monotonic() + 5
    while len(polls) < 3 and time.monotonic() < deadline:
        time.sleep(0.01)
    monitor.stop()
    monitor.stop()
    assert not monitor.is_running()
    assert len(polls) >= 3  # the snapshot and at least two polls
    count = len(polls)
    time.sleep(0.05)
    assert len(polls) == count


# --------------------------------------------------------------------------- #
# Network monitor
# --------------------------------------------------------------------------- #
def _conn(addr, port, pid=None):
    return monitors.Connection("tcp", "10.0.0.2", 50000, addr, port, pid=pid)


def test_network_monitor_snapshot_destinations_are_not_new():
    engine, events = _engine()
    conns = [_conn("1.2.3.4", 443)]
    monitor = NetworkMonitor(engine, read_connections=lambda: conns)
    monitor._snapshot()
    conns.append(_conn("5.6.7.8", 80, pid=9))
    monitor.poll()
    assert [e.description for e in events] == ["New outbound connection: 5.6.7.8:80"]
    assert events[0].data == {
        "remoteAddr": "5.6.7.8", "remotePort": 80, "protocol": "tcp", "pid": 9, "allowed": True,
    }


def test_network_monitor_survives_a_failing_reader():
    engine, events = _engine()

    def boom():
        raise OSError("no lsof")

    monitor = NetworkMonitor(engine, read_connections=boom)
    monitor._snapshot()
    monitor.poll()
    assert events == []


# --------------------------------------------------------------------------- #
# Filesystem monitor
# --------------------------------------------------------------------------- #
def test_filesystem_monitor_matches_env_by_file_name(tmp_path):
    clock = Clock()
    engine, events = _engine(clock)
    monitor = FilesystemMonitor(engine, [str(tmp_path)], now=clock)
    monitor._snapshot()
    for name in [".env", ".env.local", ".env.example", ".env.sample", ".env.template", ".envrc"]:
        monitor.handle_event("rename", name, str(tmp_path))
    assert [e.data["path"] for e in events if e.data.get("sensitive")] == [".env", ".env.local"]


def test_filesystem_monitor_polls_a_real_tree(tmp_path):
    clock = Clock()
    engine, events = _engine(clock)
    (tmp_path / "keep.txt").write_text("a")
    excluded = tmp_path / "arp-data"
    excluded.mkdir()
    monitor = FilesystemMonitor(engine, [str(tmp_path)], exclude_dirs=[str(excluded)], now=clock)
    monitor._snapshot()

    (tmp_path / "new.txt").write_text("b")
    (tmp_path / ".ssh").mkdir()
    (excluded / "events.jsonl").write_text("{}\n")
    monitor.poll()
    descriptions = sorted(e.description for e in events)
    assert descriptions == ["Access to sensitive path: .ssh (rename)", "File created/renamed: new.txt"]

    events.clear()
    clock.ms += 2000
    (tmp_path / "keep.txt").write_text("changed")
    os.utime(tmp_path / "keep.txt", ns=(1, 1))
    monitor.poll()
    assert events == []  # a change, without allowed paths, is not reported

    clock.ms += 2000
    (tmp_path / "new.txt").unlink()
    monitor.poll()
    assert [e.description for e in events] == ["File created/renamed: new.txt"]


def test_filesystem_monitor_debounce_expires_with_the_clock():
    clock = Clock()
    engine, events = _engine(clock)
    monitor = FilesystemMonitor(engine, ["/work"], now=clock, scan=lambda root: {})
    monitor.handle_event("rename", "a.txt", "/work")
    monitor.handle_event("rename", "a.txt", "/work")
    clock.ms += FilesystemMonitor.DEBOUNCE_MS
    monitor.handle_event("rename", "a.txt", "/work")
    assert len(events) == 2


def test_filesystem_monitor_skips_missing_watch_paths(tmp_path):
    engine, events = _engine()
    monitor = FilesystemMonitor(engine, [str(tmp_path / "missing")])
    monitor._snapshot()
    monitor.poll()
    assert events == []


# --------------------------------------------------------------------------- #
# Importing starts nothing
# --------------------------------------------------------------------------- #
def test_importing_starts_no_thread():
    import threading

    assert not [t for t in threading.enumerate() if t.name.startswith("aim-arp-")]
