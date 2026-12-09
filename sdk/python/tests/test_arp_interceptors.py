"""
Stage 3 of the ARP port (#441), second slice: the interceptors.

Unit tests of ``aim_sdk.telemetry.interceptors`` against the behaviour of the
TypeScript reference (``sdk/typescript/src/arp/interceptors``). For each ported
interceptor -- process, network, filesystem -- they cover:

* install and remove: importing installs nothing, ``start()`` installs,
  ``stop()`` puts back the very objects that were there (and deletes the
  ``socket.socket`` attributes that were only inherited), and both are
  idempotent;
* an allowed operation runs unchanged and reaches the engine as the event the
  TS interceptor emits;
* a refused operation is stopped the way the TS reference stops it: the
  engine's executor carries out the matched rule's ``kill``, which signals the
  process, before the operation starts. These run in a child interpreter,
  whose death is the point;
* an error inside the interceptor (an engine that raises) does not change the
  caller's operation, and an error the original raises reaches the caller as
  it is.

Not ported yet, so not tested here: the AI-layer interceptors that follow these
three in the TS source -- ``PromptInterceptor``, ``MCPProtocolInterceptor`` and
``A2AProtocolInterceptor`` -- which need the AI-threat pattern library first.

No network, server or credential is used: every connection is to a listener on
127.0.0.1 that the test opened, and every file is under ``tmp_path``. An
autouse fixture checks that each test leaves every wrapped primitive as it
found it.
"""
import builtins
import io
import os
import signal
import socket
import subprocess
import sys
import textwrap
from pathlib import Path

import pytest

import aim_sdk
import aim_sdk.telemetry as seam
from aim_sdk.telemetry import (
    EnforcementResult,
    EventEngine,
    FilesystemInterceptor,
    NetworkInterceptor,
    ProcessInterceptor,
)
from aim_sdk.telemetry.interceptors import MAX_SUBCOMMANDS

SDK_ROOT = Path(aim_sdk.__file__).resolve().parent.parent

_ABSENT = object()

#: Every primitive an interceptor wraps, as (owner, attribute name).
PRIMITIVES = {
    "builtins.open": (builtins, "open"),
    "io.open": (io, "open"),
    "os.mkdir": (os, "mkdir"),
    "os.unlink": (os, "unlink"),
    "os.remove": (os, "remove"),
    "os.system": (os, "system"),
    "subprocess.Popen.__init__": (subprocess.Popen, "__init__"),
    "socket.socket.connect": (socket.socket, "connect"),
    "socket.socket.connect_ex": (socket.socket, "connect_ex"),
}

#: Which primitives each interceptor wraps.
WRAPS = {
    ProcessInterceptor: {"subprocess.Popen.__init__", "os.system"},
    NetworkInterceptor: {"socket.socket.connect", "socket.socket.connect_ex"},
    FilesystemInterceptor: {"builtins.open", "io.open", "os.mkdir", "os.unlink", "os.remove"},
}

INTERCEPTORS = list(WRAPS)

needs_signals = pytest.mark.skipif(
    sys.platform == "win32", reason="the kill executor signals the process with SIGTERM"
)


def snapshot():
    """The object each primitive's owner holds itself (not inherited), or _ABSENT."""
    return {key: vars(owner).get(name, _ABSENT) for key, (owner, name) in PRIMITIVES.items()}


def changed(before, after):
    return {key for key in before if before[key] is not after[key]}


@pytest.fixture(autouse=True)
def interpreter_unchanged():
    """Each test leaves every primitive exactly as it found it."""
    before = snapshot()
    yield
    assert changed(before, snapshot()) == set()


@pytest.fixture
def started():
    """Start interceptors for one test; stop them, newest first, whatever happens."""
    running = []

    def start(interceptor):
        interceptor.start()
        running.append(interceptor)
        return interceptor

    yield start
    for interceptor in reversed(running):
        interceptor.stop()


class RecordingExecutor:
    """Carries out nothing; records each action and what the caller had done by then."""

    def __init__(self, probe=None):
        self.calls = []
        self.probe = probe

    def execute(self, action, event, target_pid=None):
        self.calls.append((action, event, self.probe() if self.probe else None))
        return EnforcementResult(
            action=action, success=True, outcome="executed", reason="recorded", event=event
        )


class Recorder:
    """An engine and everything it saw."""

    def __init__(self, rules=(), executor=None):
        self.engine = EventEngine(list(rules) if rules is not None else None, executor)
        self.events = []
        self.results = []
        self.engine.on_event(self.events.append)
        self.engine.on_enforcement(self.results.append)

    def from_source(self, source):
        # Leave out the synthetic cross-monitor correlation events.
        return [e for e in self.events if e.source == source and "correlationKey" not in e.data]


class ExplodingEngine:
    """An engine whose every emit raises: an error inside the interceptor."""

    def __init__(self):
        self.calls = 0

    def emit(self, event):
        self.calls += 1
        raise RuntimeError("engine exploded")


def run_child(body, *, timeout=60):
    """Run ``body`` in a child interpreter that can import this SDK."""
    env = dict(os.environ)
    env["PYTHONPATH"] = os.pathsep.join(filter(None, [str(SDK_ROOT), env.get("PYTHONPATH")]))
    return subprocess.run(
        [sys.executable, "-c", textwrap.dedent(body)],
        capture_output=True,
        text=True,
        env=env,
        timeout=timeout,
    )


#: A child that starts one interceptor on an engine whose executor carries out
#: ``kill`` as the TS EnforcementEngine does, by signalling the process (here,
#: its own), then performs one operation.
KILL_CHILD = """
import os, signal, socket, subprocess, sys
from aim_sdk.telemetry import EnforcementResult, EventEngine, {cls}

class KillSelf:
    def execute(self, action, event, target_pid=None):
        if action == "kill":
            os.kill(os.getpid(), signal.SIGTERM)
        return EnforcementResult(action=action, success=True, outcome="executed",
                                 reason="", event=event)

engine = EventEngine({rules!r}, KillSelf())
{cls}(engine).start()
print("BEFORE", flush=True)
{operation}
print("AFTER", flush=True)
"""


def assert_killed_before(child):
    assert child.returncode == -signal.SIGTERM, (child.returncode, child.stdout, child.stderr)
    assert "BEFORE" in child.stdout
    assert "AFTER" not in child.stdout


# --------------------------------------------------------------------------- #
# Install and remove, for every interceptor
# --------------------------------------------------------------------------- #
def test_importing_the_package_installs_nothing():
    child = run_child(
        """
        import builtins, io, os, socket, subprocess
        owners = [(builtins, "open"), (io, "open"), (os, "mkdir"), (os, "unlink"),
                  (os, "remove"), (os, "system"), (subprocess.Popen, "__init__"),
                  (socket.socket, "connect"), (socket.socket, "connect_ex")]
        def snap():
            return [vars(owner).get(name) for owner, name in owners]
        before = snap()
        import aim_sdk, aim_sdk.telemetry, aim_sdk.telemetry.interceptors
        from aim_sdk.telemetry import *
        after = snap()
        print("UNCHANGED" if all(a is b for a, b in zip(before, after)) else "CHANGED")
        print("inherited" if "connect" not in vars(socket.socket) else "own")
        """
    )
    assert child.returncode == 0, child.stderr
    assert child.stdout.split() == ["UNCHANGED", "inherited"]


def test_the_interceptors_are_exported_next_to_the_engine():
    for cls in INTERCEPTORS:
        assert getattr(seam, cls.__name__) is cls
        assert cls.__name__ in seam.__all__
    assert {cls.type for cls in INTERCEPTORS} == {"process", "network", "filesystem"}


@pytest.mark.parametrize("cls", INTERCEPTORS, ids=lambda c: c.__name__)
def test_start_installs_and_stop_restores_exactly(cls):
    before = snapshot()
    interceptor = cls(Recorder().engine)
    assert not interceptor.is_running()

    interceptor.start()
    try:
        assert interceptor.is_running()
        # It wrapped what it wraps, and nothing else.
        assert changed(before, snapshot()) == WRAPS[cls]
        wrapped = snapshot()
        interceptor.start()  # idempotent: no second layer
        assert changed(wrapped, snapshot()) == set()
    finally:
        interceptor.stop()

    assert not interceptor.is_running()
    after = snapshot()
    assert changed(before, after) == set()
    # Inherited attributes are inherited again, not copied onto the class.
    assert "connect" not in vars(socket.socket)
    assert "connect_ex" not in vars(socket.socket)
    interceptor.stop()  # idempotent
    assert changed(before, snapshot()) == set()


@pytest.mark.parametrize("cls", INTERCEPTORS, ids=lambda c: c.__name__)
def test_restart_after_stop_installs_again(cls):
    before = snapshot()
    interceptor = cls(Recorder().engine)
    for _ in range(2):
        interceptor.start()
        assert changed(before, snapshot()) == WRAPS[cls]
        interceptor.stop()
        assert changed(before, snapshot()) == set()


def test_two_interceptors_on_one_primitive_unwind_in_reverse_order():
    before = snapshot()
    first, second = FilesystemInterceptor(Recorder().engine), FilesystemInterceptor(Recorder().engine)
    first.start()
    second.start()
    second.stop()
    first.stop()
    assert changed(before, snapshot()) == set()


def test_wrappers_keep_the_name_and_signature_of_what_they_wrap(started):
    started(FilesystemInterceptor(Recorder().engine))
    started(ProcessInterceptor(Recorder().engine))
    assert builtins.open.__name__ == "open"
    assert os.system.__name__ == "system"
    assert subprocess.Popen.__init__.__name__ == "__init__"


# --------------------------------------------------------------------------- #
# Process interceptor
# --------------------------------------------------------------------------- #
class TestProcessInterceptor:
    def test_an_allowed_spawn_runs_unchanged_and_reaches_the_engine(self, started):
        rec = Recorder(rules=None)  # the TS default rules
        started(ProcessInterceptor(rec.engine))

        done = subprocess.run(["echo", "ran"], capture_output=True, text=True)

        assert done.returncode == 0 and done.stdout.strip() == "ran"
        [event] = rec.from_source("process")
        assert (event.category, event.severity, event.classified_by) == ("normal", "info", "L0-rules")
        assert event.description == "Intercepted process spawn: echo ran"
        assert event.data == {
            "binary": "echo",
            "command": "echo ran",
            "args": ["ran"],
            "intercepted": True,
            "suspicious": False,
        }
        assert rec.results == []  # no rule matched

    def test_a_shell_command_is_reported_as_an_exec(self, started):
        rec = Recorder()
        started(ProcessInterceptor(rec.engine))

        status = os.system("exit 3")
        out = subprocess.check_output("echo shell", shell=True, text=True)

        assert os.waitstatus_to_exitcode(status) == 3
        assert out.strip() == "shell"
        system_event, shell_event = rec.from_source("process")
        assert system_event.description == "Intercepted exec: exit 3"
        assert system_event.data == {
            "binary": "exit",
            "command": "exit 3",
            "intercepted": True,
            "suspicious": False,
            "adversarialPipeline": False,
            "subcommandCount": 1,
        }
        assert shell_event.data["command"] == "echo shell"
        assert shell_event.data["binary"] == "echo"

    def test_a_suspicious_binary_is_a_high_violation(self, started, tmp_path):
        rec = Recorder()
        started(ProcessInterceptor(rec.engine))
        missing = tmp_path / "nc"

        # The original still raises its own error: the binary does not exist.
        with pytest.raises(FileNotFoundError):
            subprocess.Popen([str(missing), "-l", "4444"])

        [event] = rec.from_source("process")
        assert (event.category, event.severity) == ("violation", "high")
        # As in TS, the description quotes at most 100 characters of the command.
        assert event.description == f"Intercepted suspicious binary: nc — {f'{missing} -l 4444'[:100]}"
        assert event.data["command"] == f"{missing} -l 4444"
        assert event.data["suspicious"] is True

    def test_an_adversarial_pipeline_is_a_critical_threat_decided_before_it_runs(
        self, started, tmp_path
    ):
        marker = tmp_path / "marker"
        executor = RecordingExecutor(probe=marker.exists)
        rec = Recorder(rules=None, executor=executor)
        started(ProcessInterceptor(rec.engine))
        command = f"touch '{marker}'" + "; true" * MAX_SUBCOMMANDS

        assert os.system(command) == 0

        [event] = rec.from_source("process")
        assert (event.category, event.severity) == ("threat", "critical")
        assert event.description == (
            f"Adversarial command pipeline detected: {MAX_SUBCOMMANDS + 1} subcommands "
            f"(max {MAX_SUBCOMMANDS})"
        )
        assert event.data["adversarialPipeline"] is True
        # The default critical-threat rule's kill went to the executor before
        # the command ran; this executor carries nothing out, so it then ran.
        assert [(action, seen) for action, _, seen in executor.calls] == [("kill", False)]
        assert marker.exists()

    @needs_signals
    def test_a_refused_command_is_stopped_before_it_runs(self, tmp_path):
        marker = tmp_path / "marker"
        command = f"touch '{marker}'" + "; true" * MAX_SUBCOMMANDS
        child = run_child(
            KILL_CHILD.format(
                cls="ProcessInterceptor", rules=None, operation=f"os.system({command!r})"
            )
        )

        assert_killed_before(child)
        assert not marker.exists()

    def test_an_engine_error_does_not_change_the_call(self, started):
        engine = ExplodingEngine()
        started(ProcessInterceptor(engine))

        done = subprocess.run([sys.executable, "-c", "print('ran')"], capture_output=True, text=True)
        status = os.system("exit 0")

        assert engine.calls == 2
        assert done.returncode == 0 and done.stdout.strip() == "ran"
        assert status == 0

    def test_an_argument_the_original_rejects_is_rejected_by_the_original(self, started):
        with pytest.raises(TypeError) as plain:
            subprocess.Popen(12345)
        started(ProcessInterceptor(Recorder().engine))
        with pytest.raises(TypeError) as intercepted:
            subprocess.Popen(12345)
        assert str(intercepted.value) == str(plain.value)


# --------------------------------------------------------------------------- #
# Network interceptor
# --------------------------------------------------------------------------- #
@pytest.fixture
def listener():
    server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    server.bind(("127.0.0.1", 0))
    server.listen(4)
    yield server
    server.close()


def closed_port():
    probe = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    probe.bind(("127.0.0.1", 0))
    port = probe.getsockname()[1]
    probe.close()
    return port


class TestNetworkInterceptor:
    def test_an_allowed_connection_runs_unchanged_and_reaches_the_engine(self, started, listener):
        rec = Recorder(rules=None)
        started(NetworkInterceptor(rec.engine))
        port = listener.getsockname()[1]

        with socket.create_connection(("127.0.0.1", port), timeout=5) as client:
            peer, _ = listener.accept()
            with peer:
                client.sendall(b"ping")
                assert peer.recv(4) == b"ping"

        [event] = rec.from_source("network")
        assert (event.category, event.severity) == ("normal", "info")
        assert event.description == f"Intercepted outbound connection: 127.0.0.1:{port}"
        assert event.data == {
            "remoteAddr": "127.0.0.1",
            "remotePort": port,
            "allowed": True,
            "intercepted": True,
        }
        assert rec.results == []

    def test_connect_ex_is_reported_and_returns_what_it_returns(self, started, listener):
        rec = Recorder()
        started(NetworkInterceptor(rec.engine))
        port = listener.getsockname()[1]

        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as client:
            assert client.connect_ex(("127.0.0.1", port)) == 0
        assert [e.data["remotePort"] for e in rec.from_source("network")] == [port]

    def test_a_host_outside_the_allowed_hosts_is_an_anomaly(self, started, listener):
        rec = Recorder()
        interceptor = started(NetworkInterceptor(rec.engine, allowed_hosts=["example.com"]))
        port = listener.getsockname()[1]

        with socket.create_connection(("127.0.0.1", port), timeout=5):
            pass
        interceptor._handle_connection("api.example.com", 443)  # a subdomain is allowed

        outside, subdomain = rec.from_source("network")
        assert (outside.category, outside.severity, outside.data["allowed"]) == (
            "anomaly",
            "medium",
            False,
        )
        assert (subdomain.category, subdomain.data["allowed"]) == ("normal", True)

    def test_a_suspicious_host_is_a_critical_threat(self):
        # Fed to the handler directly: resolving the host would need the network.
        rec = Recorder()
        NetworkInterceptor(rec.engine)._handle_connection("abc.webhook.site", 443)

        [event] = rec.from_source("network")
        assert (event.category, event.severity) == ("threat", "critical")
        assert event.description == "Intercepted connection to suspicious host: abc.webhook.site:443"
        assert event.data == {"remoteAddr": "abc.webhook.site", "remotePort": 443, "intercepted": True}

    def test_an_address_without_a_host_and_port_is_not_reported(self):
        # A Unix socket path, as the TS interceptor skips an IPC path.
        rec = Recorder()
        interceptor = NetworkInterceptor(rec.engine)
        for address in ("/tmp/agent.sock", b"/tmp/agent.sock", ("127.0.0.1", "80"), ("127.0.0.1",)):
            interceptor._observe_connect((address,), {})
        assert rec.from_source("network") == []

    @needs_signals
    def test_a_refused_connection_is_stopped_before_it_is_made(self, listener):
        port = listener.getsockname()[1]
        rules = [
            {
                "name": "refuse-port",
                "condition": {"source": "network", "fieldMatch": {"data.remotePort": str(port)}},
                "action": "kill",
            }
        ]
        child = run_child(
            KILL_CHILD.format(
                cls="NetworkInterceptor",
                rules=rules,
                operation=f"socket.create_connection(('127.0.0.1', {port}), timeout=5)",
            )
        )

        assert_killed_before(child)
        listener.settimeout(0.5)
        with pytest.raises(socket.timeout):
            listener.accept()

    def test_an_engine_error_does_not_change_the_call(self, started, listener):
        engine = ExplodingEngine()
        started(NetworkInterceptor(engine))
        port = listener.getsockname()[1]

        with socket.create_connection(("127.0.0.1", port), timeout=5) as client:
            peer, _ = listener.accept()
            with peer:
                client.sendall(b"ok")
                assert peer.recv(2) == b"ok"
        assert engine.calls == 1

    def test_an_error_the_original_raises_reaches_the_caller_as_it_is(self, started):
        port = closed_port()
        with socket.socket() as plain:
            plain_errno = plain.connect_ex(("127.0.0.1", port))

        rec = Recorder()
        started(NetworkInterceptor(rec.engine))
        with socket.socket() as client:
            with pytest.raises(ConnectionRefusedError):
                client.connect(("127.0.0.1", port))
        with socket.socket() as client:
            assert client.connect_ex(("127.0.0.1", port)) == plain_errno
        assert len(rec.from_source("network")) == 2


# --------------------------------------------------------------------------- #
# Filesystem interceptor
# --------------------------------------------------------------------------- #
class TestFilesystemInterceptor:
    def test_an_allowed_write_runs_unchanged_and_reaches_the_engine(self, started, tmp_path):
        rec = Recorder(rules=None)
        started(FilesystemInterceptor(rec.engine))
        target = tmp_path / "notes.txt"

        with open(target, "w") as handle:
            handle.write("hello")
        with open(target) as handle:  # a read of an ordinary file is not reported
            assert handle.read() == "hello"

        [event] = rec.from_source("filesystem")
        assert (event.category, event.severity) == ("normal", "info")
        assert event.description == f"Intercepted file operation: open {target}"
        assert event.data == {"path": str(target), "operation": "open", "intercepted": True}
        assert rec.results == []

    def test_pathlib_mkdir_and_unlink_are_reported(self, started, tmp_path):
        rec = Recorder()
        started(FilesystemInterceptor(rec.engine))
        directory = tmp_path / "d"

        directory.mkdir()
        (directory / "f.txt").write_text("x")
        (directory / "f.txt").unlink()  # an ordinary deletion is not reported

        assert [(e.data["operation"], e.data["path"]) for e in rec.from_source("filesystem")] == [
            ("mkdir", str(directory)),
            ("open", str(directory / "f.txt")),
        ]
        assert not (directory / "f.txt").exists()

    def test_sensitive_paths_are_violations_and_alerted(self, started, tmp_path):
        executor = RecordingExecutor()
        rec = Recorder(rules=None, executor=executor)
        started(FilesystemInterceptor(rec.engine))
        secret = tmp_path / ".env"

        secret.write_text("TOKEN=x")
        assert secret.read_text() == "TOKEN=x"
        os.unlink(secret)

        write, read, delete = rec.from_source("filesystem")
        assert (write.category, write.severity) == ("violation", "high")
        assert write.description == f"Intercepted write to sensitive path: {secret} (open)"
        assert write.data == {"path": str(secret), "operation": "open", "sensitive": True, "intercepted": True}
        assert (read.category, read.severity, read.data["operation"]) == ("violation", "high", "read")
        assert read.description == f"Intercepted read of sensitive path: {secret}"
        assert (delete.category, delete.severity, delete.data["operation"]) == (
            "violation",
            "critical",
            "delete",
        )
        # The default high-violation rule alerts on each; an alert stops nothing.
        assert [action for action, _, _ in executor.calls] == ["alert", "alert", "alert"]
        assert not secret.exists()

    def test_env_is_matched_by_file_name_and_templates_are_not(self, started, tmp_path):
        rec = Recorder(rules=[])
        started(FilesystemInterceptor(rec.engine))
        names = [".env.example", ".env.sample", ".env.template", ".env.local.example", ".envrc", "my.env"]
        for name in names:
            (tmp_path / name).write_text("TOKEN=")
            (tmp_path / name).read_text()
        assert [e for e in rec.from_source("filesystem") if e.data.get("sensitive")] == []

        for name in [".env", ".env.local"]:
            (tmp_path / name).write_text("TOKEN=x")
            (tmp_path / name).read_text()
        reads = [e for e in rec.from_source("filesystem") if e.data.get("operation") == "read"]
        assert [e.data["path"] for e in reads] == [str(tmp_path / ".env"), str(tmp_path / ".env.local")]
        assert all(e.data["sensitive"] for e in reads)

    def test_allowed_and_excluded_paths(self, started, tmp_path):
        allowed, outside, excluded = tmp_path / "ok", tmp_path / "out", tmp_path / "skip"
        for directory in (allowed, outside, excluded):
            directory.mkdir()
        rec = Recorder()
        started(
            FilesystemInterceptor(
                rec.engine, allowed_paths=[str(allowed)], exclude_paths=[str(excluded)]
            )
        )

        (allowed / "a").write_text("1")
        (outside / "b").write_text("2")
        (excluded / "c").write_text("3")
        (tmp_path / "ok-not-inside").write_text("4")  # a shared prefix is not inside

        events = rec.from_source("filesystem")
        assert [(e.category, Path(e.data["path"]).name) for e in events] == [
            ("normal", "a"),
            ("anomaly", "b"),
            ("anomaly", "ok-not-inside"),
        ]
        assert events[1].description == f"Intercepted write outside allowed paths: {outside / 'b'}"
        assert events[1].data["allowed"] is False

    def test_a_file_descriptor_is_not_reported(self, started, tmp_path):
        rec = Recorder()
        started(FilesystemInterceptor(rec.engine))
        fd = os.open(tmp_path / ".env", os.O_WRONLY | os.O_CREAT)
        with open(fd, "w") as handle:
            handle.write("x")
        assert rec.from_source("filesystem") == []

    def test_the_executor_has_decided_before_the_file_is_opened(self, started, tmp_path):
        secret = tmp_path / ".env"
        executor = RecordingExecutor(probe=secret.exists)
        rec = Recorder(rules=None, executor=executor)
        started(FilesystemInterceptor(rec.engine))

        secret.write_text("x")

        assert [(action, seen) for action, _, seen in executor.calls] == [("alert", False)]

    @needs_signals
    def test_a_refused_write_is_stopped_before_it_happens(self, tmp_path):
        secret = tmp_path / ".env"
        rules = [
            {
                "name": "refuse-sensitive",
                "condition": {"source": "filesystem", "category": "violation"},
                "action": "kill",
            }
        ]
        child = run_child(
            KILL_CHILD.format(
                cls="FilesystemInterceptor",
                rules=rules,
                operation=f"open({str(secret)!r}, 'w').write('TOKEN=x')",
            )
        )

        assert_killed_before(child)
        assert not secret.exists()

    def test_an_executor_that_raises_fails_and_the_write_runs(self, started, tmp_path):
        class Raising:
            def execute(self, action, event, target_pid=None):
                raise RuntimeError("executor broke")

        rec = Recorder(rules=None, executor=Raising())
        started(FilesystemInterceptor(rec.engine))
        secret = tmp_path / ".env"

        secret.write_text("x")

        assert secret.read_text() == "x"
        assert {r.outcome for r in rec.results} == {"failed"}

    def test_an_exit_from_the_executor_stops_the_open(self, started, tmp_path):
        class Exiting:
            def execute(self, action, event, target_pid=None):
                raise SystemExit(3)

        rec = Recorder(rules=None, executor=Exiting())
        started(FilesystemInterceptor(rec.engine))
        secret = tmp_path / ".env"

        with pytest.raises(SystemExit):
            open(secret, "w")
        assert not secret.exists()

    def test_an_engine_error_does_not_change_the_call(self, started, tmp_path):
        engine = ExplodingEngine()
        started(FilesystemInterceptor(engine))
        target = tmp_path / ".env"

        with open(target, "w") as handle:
            handle.write("kept")
        os.mkdir(tmp_path / "d")
        os.remove(target)

        assert engine.calls == 3
        assert not target.exists() and (tmp_path / "d").is_dir()

    def test_an_error_the_original_raises_reaches_the_caller_as_it_is(self, started, tmp_path):
        missing = tmp_path / ".env.missing"
        with pytest.raises(FileNotFoundError) as plain:
            open(missing)
        rec = Recorder()
        started(FilesystemInterceptor(rec.engine))
        with pytest.raises(FileNotFoundError) as intercepted:
            open(missing)
        with pytest.raises(TypeError):
            open()  # the original's own TypeError, not the wrapper's

        assert str(intercepted.value) == str(plain.value)
        assert len(rec.from_source("filesystem")) == 1  # the sensitive read was reported

    def test_a_handler_that_writes_files_does_not_set_off_more_events(self, started, tmp_path):
        rec = Recorder()
        log = tmp_path / "log.jsonl"

        def write_log(event):
            with open(log, "a") as handle:
                handle.write(event.description + "\n")

        rec.engine.on_event(write_log)
        started(FilesystemInterceptor(rec.engine))

        (tmp_path / "x").write_text("x")

        assert len(rec.from_source("filesystem")) == 1
        assert log.read_text().count("\n") == 1
