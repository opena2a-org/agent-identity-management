"""
`aim-sdk run -- <program>` starts an agent program that does not call the SDK
as a child, under the SDK's instrumentation, and registers it by the path
secure() uses.

Before this command a program had to be edited to call secure() before AIM saw
it: `aim-sdk run` was "invalid choice".

Each test runs the real command in a process of its own, on a script written
into a temporary directory. The server is a listener on 127.0.0.1 that records
every request, so what is checked is what crossed the socket. No request leaves
the machine. The script imports small stand-ins for langchain_core and openai
that lie next to it: the SDK's hooks are the real ones. Every value is made up.
"""

import base64
import hashlib
import json
import os
import re
import signal
import subprocess
import sys
import textwrap
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest
import requests

from aim_sdk import run_command

SDK_ROOT = Path(__file__).resolve().parents[1]
README = SDK_ROOT / "README.md"
AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
DASHBOARD = "https://aim.example.com"
# Handed to the program as an argument; it must reach nothing but the program.
ARGUMENT = "made-up-argument-value-7f3a"
ENROL_ROUTE = "/api/v1/workload/enroll"

pytestmark = [
    pytest.mark.skipif(os.name == "nt", reason="the command refuses to run on Windows"),
    pytest.mark.skipif("shim" in requests.__version__, reason="a child process has no stand-in for requests"),
]

STAND_INS = {
    "langchain_core/__init__.py": "",
    "langchain_core/callbacks.py": """
        class BaseCallbackHandler:
            pass

        class CallbackManager:
            def __init__(self):
                self.handlers = []

            def add_handler(self, handler):
                self.handlers.append(handler)
        """,
    "langchain_core/tools.py": """
        class BaseTool:
            pass

        class StructuredTool(BaseTool):
            pass
        """,
    "pydantic.py": """
        class BaseModel:
            pass

        def Field(*args, **kwargs):
            return None
        """,
    # A library of a shape the hook for it does not know.
    "anthropic/__init__.py": "",
    "openai/__init__.py": "from . import resources\n",
    "openai/resources/__init__.py": "from . import chat\n",
    "openai/resources/chat/__init__.py": "from . import completions\n",
    "openai/resources/chat/completions.py": """
        class Completions:
            def create(self, **kwargs):
                return "an answer"
        """,
}

# An agent program with no line about AIM: one model call and one tool run.
AGENT = """
    import os
    import sys

    from langchain_core.callbacks import CallbackManager
    from openai.resources.chat.completions import Completions

    print(Completions().create(model="made-up-model"))
    for handler in CallbackManager().handlers:
        handler.on_tool_start({"name": "lookup_order"}, "order 42", run_id="run-1")
        handler.on_tool_end("shipped", run_id="run-1")
    print("arguments:", len(sys.argv) - 1, "PYTHONPATH kept:",
          os.environ.get("PYTHONPATH") == os.environ["EXPECTED_PYTHONPATH"])
    print("a line on standard error", file=sys.stderr)
    sys.exit(7)
    """
AGENT_OUTPUT = "an answer\narguments: 2 PYTHONPATH kept: True\n"


class StandIn:
    """The routes one run calls, on 127.0.0.1; each request is recorded."""

    def __init__(self):
        self.requests = []
        self.verification_status = 200
        stand_in = self

        class Handler(BaseHTTPRequestHandler):
            def _serve(self):
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode("utf-8")
                stand_in.requests.append((self.command, self.path, dict(self.headers.items()), body))
                status, answer = stand_in.answer(self.command, self.path, body)
                if status is None:  # The connection ends with no answer.
                    self.close_connection = True
                    return
                data = json.dumps(answer).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            do_GET = do_POST = do_PUT = _serve

            def log_message(self, *args):
                pass

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        self.thread = threading.Thread(target=self.httpd.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        self.thread.start()

    def answer(self, method, path, body):
        if path == "/api/v1/auth/refresh":
            return 200, {"accessToken": token(), "refreshToken": token(jti="made-up-id")}
        if (method, path) == ("POST", "/api/v1/agents"):
            return 201, {"id": AGENT_ID, "status": "verified", "publicKey": json.loads(body)["publicKey"]}
        if path == ENROL_ROUTE:
            return 200, {"agentId": AGENT_ID, "status": "verified", "droppedCapabilities": []}
        if (method, path) == ("GET", f"/api/v1/agents/{AGENT_ID}"):
            return 200, {"id": AGENT_ID}
        if path == "/api/v1/sdk-api/verifications":
            return self.verification_status, {"id": "made-up-verification", "status": "approved"}
        return 404, {"error": "not found"}

    def sent(self, method, path):
        return [json.loads(body) for m, p, _, body in self.requests if (m, p) == (method, path)]

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(5)


def token(**claims):
    """A token in the form a server issues, signed by nothing."""
    def part(value):
        return base64.urlsafe_b64encode(json.dumps(value).encode("utf-8")).rstrip(b"=").decode("ascii")

    payload = {"iss": "agent-identity-management", "exp": 4102444800, "aud": "made-up-audience", **claims}
    return ".".join([part({"alg": "HS256", "typ": "JWT"}), part(payload), "c2lnbmVkLWJ5LW5vdGhpbmc"])


@pytest.fixture
def server():
    stand_in = StandIn()
    yield stand_in
    stand_in.close()


@pytest.fixture
def program(tmp_path):
    """Writes a script, with the stand-in packages next to it."""
    def write(source=AGENT, name="report_agent.py"):
        folder = tmp_path / "program"
        for relative, text in {**STAND_INS, name: source}.items():
            path = folder / relative
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(textwrap.dedent(text), encoding="utf-8")
        return str(folder / name)

    return write


@pytest.fixture
def env():
    """The environment of the command: the test's empty home, and no AIM variable but these."""
    found = {k: v for k, v in os.environ.items() if not k.startswith("AIM_")}
    found.update(
        AIM_KEY_STORE="file",
        AIM_SECURITY_LOG_FILE=str(Path.home() / "security.log"),
        AIM_SECURITY_LOG_LEVEL="DEBUG",
        NO_PROXY="127.0.0.1,localhost",
        no_proxy="127.0.0.1,localhost",
        PYTHONPATH=str(SDK_ROOT),
        EXPECTED_PYTHONPATH=str(SDK_ROOT),
    )
    return found


def sign_in(server):
    folder = Path.home() / ".aim"
    folder.mkdir(mode=0o700)
    (folder / "sdk_credentials.json").write_text(json.dumps(
        {"aimUrl": server.url, "refreshToken": token(), "dashboardUrl": DASHBOARD}), encoding="utf-8")


def aim_sdk_run(env, *arguments, **options):
    return subprocess.run([sys.executable, "-m", "aim_sdk", "run", *arguments], cwd=Path.home(), env=env,
                          capture_output=True, text=True, timeout=60, **options)


def security_log():
    path = Path.home() / "security.log"
    return path.read_text(encoding="utf-8") if path.exists() else ""


def record_line(name):
    return f"aim-sdk run: agent '{name}', record at {DASHBOARD}/dashboard/agents/{AGENT_ID}"


def test_a_program_that_does_not_call_the_sdk_is_registered_once_and_reported(server, program, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--", sys.executable, program(), "--token", ARGUMENT)

    assert ran.returncode == 7, ran.stderr
    assert ran.stdout == AGENT_OUTPUT
    assert ran.stderr == record_line("report_agent") + "\na line on standard error\n"

    registered = server.sent("POST", "/api/v1/agents")
    assert [body["name"] for body in registered] == ["report_agent"]
    # The tool run reaches the server, signed with the key that was registered.
    reported = server.sent("POST", "/api/v1/sdk-api/verifications")
    assert len(reported) == 1
    assert "langchain_tool:lookup_order" in json.dumps(reported[0])
    assert reported[0]["agentId"] == AGENT_ID
    assert reported[0]["publicKey"] == registered[0]["publicKey"] and reported[0]["signature"]
    # The model call is in the security log, as the hook records it after secure().
    events = [json.loads(line) for line in security_log().splitlines()]
    calls = [event["details"] for event in events if event.get("details", {}).get("action") == "llm_call"]
    assert calls == [{"action": "llm_call", "resource": "openai:made-up-model", "method": "chat.completions.create"}]


def test_an_argument_of_the_program_is_in_no_request_and_no_log_line(server, program, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--", sys.executable, "-u", program(), f"--api-key={ARGUMENT}", ARGUMENT)

    assert ran.returncode == 7, ran.stderr
    assert server.requests and security_log()
    assert ARGUMENT not in repr(server.requests)
    assert ARGUMENT not in security_log()
    assert ARGUMENT not in ran.stdout + ran.stderr


def test_with_no_sign_in_one_sentence_says_what_to_run_and_nothing_starts(program, env):
    marker = Path.home() / "started"
    script = program(f"open({str(marker)!r}, 'w').close()")

    ran = aim_sdk_run(env, "--", sys.executable, script, ARGUMENT)

    assert ran.returncode == 1
    assert ran.stdout == ""
    assert ran.stderr == run_command.NOT_SIGNED_IN + "\n"
    assert "aim-sdk login" in ran.stderr and ran.stderr.count(".") == 1
    assert not marker.exists()
    assert ARGUMENT not in security_log()


def test_a_failed_registration_starts_nothing_and_names_no_argument(server, program, env):
    sign_in(server)
    server.close()
    marker = Path.home() / "started"

    ran = aim_sdk_run(env, "--", sys.executable, program(f"open({str(marker)!r}, 'w').close()"), ARGUMENT)

    assert ran.returncode == 1
    assert "nothing was started" in ran.stderr
    assert not marker.exists()
    assert ARGUMENT not in ran.stdout + ran.stderr + security_log()


def test_enrolment_by_the_platform_token_sends_one_enrolment_and_writes_no_key(server, program, env):
    platform_token = token(sub="job:report")
    env.update(AIM_ENROLL_URL=server.url, AIM_ENROLL_TOKEN=platform_token)

    ran = aim_sdk_run(env, "--name", "nightly-report", "--quiet", "--", sys.executable, program(), "a", "b")

    assert ran.returncode == 7, ran.stderr
    assert (ran.stdout, ran.stderr) == (AGENT_OUTPUT, "a line on standard error\n")
    enrolled = server.sent("POST", ENROL_ROUTE)
    assert [body["name"] for body in enrolled] == ["nightly-report"]
    reported = server.sent("POST", "/api/v1/sdk-api/verifications")
    assert [body["publicKey"] for body in reported] == [enrolled[0]["publicKey"]]
    assert not (Path.home() / ".aim" / "agents").exists()
    assert platform_token not in security_log()


def test_a_second_run_uses_the_same_agent(server, program, env):
    sign_in(server)
    script = program()

    for _ in range(2):
        assert aim_sdk_run(env, "--", sys.executable, script, "a", "b").returncode == 7

    assert len(server.sent("POST", "/api/v1/agents")) == 1
    assert len(server.sent("POST", "/api/v1/sdk-api/verifications")) == 2


def test_a_report_the_server_does_not_take_changes_nothing_of_the_program(server, program, env):
    sign_in(server)
    server.verification_status = 400

    ran = aim_sdk_run(env, "--quiet", "--", sys.executable, program(), "a", "b")

    assert len(server.sent("POST", "/api/v1/sdk-api/verifications")) == 1
    assert (ran.returncode, ran.stdout, ran.stderr) == (7, AGENT_OUTPUT, "a line on standard error\n")


def test_the_sitecustomize_of_the_environment_still_runs_and_child_programs_are_left_alone(
        server, program, env, tmp_path):
    sign_in(server)
    own = tmp_path / "own"
    own.mkdir()
    (own / "sitecustomize.py").write_text("import builtins\nbuiltins.OWN = 'own'\n", encoding="utf-8")
    env["PYTHONPATH"] = os.pathsep.join([str(own), str(SDK_ROOT)])
    script = program("""
        import subprocess, sys
        print(OWN, sys.modules["sitecustomize"].__file__.endswith("own/sitecustomize.py"), flush=True)
        subprocess.run([sys.executable, "-c", "import sys; print(OWN, 'aim_sdk' in sys.modules)"])
        """)

    ran = aim_sdk_run(env, "--", sys.executable, script)

    assert ran.stdout == "own True\nown False\n", ran.stderr


def test_a_program_that_loads_no_instrumentation_runs_and_the_command_says_so(server, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--", "sh", "-c", "echo made-up; exit 3")

    assert (ran.returncode, ran.stdout) == (3, "made-up\n")
    assert ran.stderr == record_line("sh") + "\n" + run_command.NOT_LOADED + "\n"


def test_a_python_without_this_sdk_runs_the_program_and_the_command_says_so_once(server, program, env, tmp_path):
    sign_in(server)
    # A package of the same name without the part the child needs, as an older SDK is.
    (tmp_path / "other" / "aim_sdk").mkdir(parents=True)
    for module in ("__init__.py", "run_command.py"):
        (tmp_path / "other" / "aim_sdk" / module).write_text("", encoding="utf-8")
    script = program("print('ran')")
    env["OTHER"] = str(tmp_path / "other")

    ran = aim_sdk_run(env, "--quiet", "--", "sh", "-c",
                      f'PYTHONPATH="${{PYTHONPATH%%:*}}:$OTHER" exec "{sys.executable}" "{script}"')

    assert (ran.returncode, ran.stdout) == (0, "ran\n")
    assert ran.stderr == run_command.NOT_LOADED + "\n"


def test_under_a_shell_the_first_python_process_reports_and_the_ones_after_it_run_unchanged(server, program, env):
    """
    A shell hands its environment and its open descriptors to every program it
    starts, so each Python process after the first finds the pipe already read.
    It wrote "Error in sitecustomize" and a traceback to standard error.
    """
    sign_in(server)
    script = program()

    ran = aim_sdk_run(env, "--", "sh", "-c", 'for turn in 1 2 3; do "$0" "$1" a b; done; exit 5',
                      sys.executable, script)

    assert ran.returncode == 5, ran.stderr
    assert ran.stdout == AGENT_OUTPUT * 3
    assert ran.stderr == record_line("sh") + "\n" + "a line on standard error\n" * 3
    assert len(server.sent("POST", "/api/v1/agents")) == 1
    assert len(server.sent("POST", "/api/v1/sdk-api/verifications")) == 1


# A program with no library a hook is for: two lines and an exit code.
PLAIN = "import sys\nprint('ran')\nprint('a line on standard error', file=sys.stderr)\nsys.exit(4)\n"


def test_python_processes_a_shell_starts_at_once_change_no_output(server, program, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--quiet", "--", "sh", "-c", '"$0" "$1" & "$0" "$1" & "$0" "$1" & wait',
                      sys.executable, program(PLAIN))

    assert (ran.returncode, ran.stdout) == (0, "ran\n" * 3)
    assert ran.stderr == "a line on standard error\n" * 3


def test_a_python_process_the_launcher_leaves_running_reports_and_its_output_is_not_changed(server, program, env):
    """
    A start script that puts the agent in the background ends before its Python
    has started. The command then took the first byte of what it had handed
    over to see whether it was read, so that Python found a broken record: it
    wrote "Error in sitecustomize" and a traceback to standard error and
    reported nothing.
    """
    sign_in(server)

    # The output is read to its end, which is when the process left running has ended.
    ran = aim_sdk_run(env, "--", "sh", "-c", '"$0" "$1" a b & exit 5', sys.executable, program())

    assert ran.returncode == 5, ran.stderr
    assert ran.stdout == AGENT_OUTPUT
    assert ran.stderr == record_line("sh") + "\na line on standard error\n"
    assert len(server.sent("POST", "/api/v1/agents")) == 1
    reported = server.sent("POST", "/api/v1/sdk-api/verifications")
    assert len(reported) == 1 and "langchain_tool:lookup_order" in json.dumps(reported[0])


def run_then_open_the_gate(env, tmp_path, *arguments):
    """
    Runs the command on a launcher that leaves a process waiting at "$GATE", a
    FIFO, and lets that process go on only when the command has ended. Returns
    the command's exit code and all that was written, the process's part too.
    """
    gate = tmp_path / "gate"
    os.mkfifo(gate)
    with subprocess.Popen([sys.executable, "-m", "aim_sdk", "run", *arguments], cwd=Path.home(),
                          env={**env, "GATE": str(gate)}, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                          text=True) as running:
        code = running.wait(timeout=60)
        until = time.monotonic() + 30
        while True:
            try:
                os.close(os.open(gate, os.O_WRONLY | os.O_NONBLOCK))
                break
            except OSError:  # The process has not opened it yet.
                assert time.monotonic() < until
                time.sleep(0.01)
        return (code, *running.communicate(timeout=60))


def test_a_python_process_started_after_the_command_has_ended_reports(server, program, env, tmp_path):
    """What was handed over is whole for a Python process that starts when the command is gone."""
    sign_in(server)

    code, out, err = run_then_open_the_gate(
        env, tmp_path, "--", "sh", "-c", '(cat "$GATE"; exec "$0" "$1" a b) & exit 5', sys.executable, program())

    assert (code, out) == (5, AGENT_OUTPUT)
    assert err == record_line("sh") + "\na line on standard error\n"
    assert len(server.sent("POST", "/api/v1/sdk-api/verifications")) == 1


def test_while_a_process_is_left_running_the_command_does_not_say_that_nothing_was_loaded(server, env, tmp_path):
    """That process can still start a Python program, which then loads the instrumentation."""
    sign_in(server)

    code, out, err = run_then_open_the_gate(
        env, tmp_path, "--quiet", "--", "sh", "-c", '(cat "$GATE"; echo made-up) & exit 3')

    assert (code, out, err) == (3, "made-up\n", "")


def test_the_program_is_started_with_no_descriptor_of_the_command_left_open(server, program, env):
    """What the command hands over is closed before the program's first line."""
    sign_in(server)
    script = program("""
        import os, stat
        pipes = []
        for number in range(3, 64):
            try:
                pipes.append(stat.S_ISFIFO(os.fstat(number).st_mode))
            except OSError:
                pass
        print("pipes:", sum(pipes))
        """)

    ran = aim_sdk_run(env, "--quiet", "--", sys.executable, script, pass_fds=())

    assert (ran.returncode, ran.stdout, ran.stderr) == (0, "pipes: 0\n", "")


# A launcher that loads no instrumentation and keeps the environment it was
# given, as a shell does. `change` gets the number of the descriptor the command
# handed over, and says which descriptors the program is started with.
LAUNCHER = """
    import os, subprocess, sys
    number = int(os.environ["AIM_SDK_RUN_FD"].split(":")[0])
    {change}
    code = subprocess.run([sys.executable, sys.argv[1]], pass_fds=passed).returncode
    {after}
    sys.exit(code)
    """


def test_a_launcher_that_closed_the_descriptor_changes_no_output(server, program, env):
    sign_in(server)
    launcher = program(LAUNCHER.format(change="passed = ()", after=""), name="launcher.py")

    ran = aim_sdk_run(env, "--quiet", "--", sys.executable, "-S", launcher, program(PLAIN))

    assert (ran.returncode, ran.stdout) == (4, "ran\n")
    assert ran.stderr == "a line on standard error\n" + run_command.NOT_LOADED + "\n"


def test_another_open_file_with_the_number_of_the_descriptor_is_not_read(server, program, env):
    """In a later process the number in the environment can name a file of the launcher's own."""
    sign_in(server)
    launcher = program(LAUNCHER.format(
        change='own, filled = os.pipe(); os.write(filled, b"of the launcher"); os.dup2(own, number); passed = (number,)',
        after="os.close(filled); print(os.read(number, 100).decode())",
    ), name="launcher.py")

    ran = aim_sdk_run(env, "--quiet", "--", sys.executable, "-S", launcher, program(PLAIN))

    assert (ran.returncode, ran.stdout) == (4, "ran\nof the launcher\n")
    assert ran.stderr == "a line on standard error\n" + run_command.NOT_LOADED + "\n"


def test_a_program_that_is_not_there_is_not_registered(server, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--", "no-such-program-here", ARGUMENT)

    assert ran.returncode == 127
    assert ran.stderr.count("\n") == 1 and "nothing was started" in ran.stderr
    assert ARGUMENT not in ran.stderr
    assert server.requests == []


def test_no_program_is_a_usage_error(env):
    ran = aim_sdk_run(env, "--name", "x", "--")

    assert ran.returncode == 2
    assert "aim-sdk run -- python agent.py" in ran.stderr


def test_a_termination_signal_reaches_the_program_and_its_end_is_the_exit_code(server, program, env):
    sign_in(server)
    script = program("import time\nprint('up', flush=True)\ntime.sleep(60)\n")
    with subprocess.Popen([sys.executable, "-m", "aim_sdk", "run", "--quiet", "--", sys.executable, script],
                          cwd=Path.home(), env=env, stdout=subprocess.PIPE, text=True) as running:
        assert running.stdout.readline() == "up\n"
        started = time.monotonic()
        running.send_signal(signal.SIGTERM)
        assert running.wait(timeout=30) == 128 + signal.SIGTERM
        assert time.monotonic() - started < 30


@pytest.mark.parametrize("command, name", [
    (["python", "agent.py", "x.py"], "agent"),
    (["/usr/bin/python3.12", "-u", "-X", "dev", "-W", "ignore", "jobs/nightly.py"], "nightly"),
    (["python3", "-Wignore", "agent.pyw"], "agent"),
    (["python", "-m", "crew.main", "secret"], "crew.main"),
    (["python", "-um", "crew"], "crew"),
    (["python", "-ucprint('secret')", "secret"], "python"),
    (["python", "-c", "print('secret')", "secret"], "python"),
    (["python", "-"], "python"),
    (["python", "--check-hash-based-pycs", "always", "agent.py"], "agent"),
    (["./bin/serve-agent", "secret"], "serve-agent"),
    (["agent.py", "secret"], "agent"),
])
def test_the_name_is_the_file_name_of_the_program(command, name):
    assert run_command.program_name(command) == name


def test_the_readme_quick_start_shows_the_line_a_real_run_prints(server, program, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--", sys.executable, program(name="agent.py"), "a", "b")

    line = ran.stderr.splitlines()[0]
    quick_start = README.read_text(encoding="utf-8").split("## Quick start", 1)[1].split("\n## ", 1)[0]
    assert "aim-sdk run -- python agent.py\n" in quick_start
    assert re.search(rf"^{re.escape(line)}$", quick_start, re.MULTILINE), line


def test_the_command_writes_nothing_into_the_sdk_folder(server, program, env):
    """The files that load the instrumentation are part of the package; a run changes none."""
    sign_in(server)

    def sources():
        return {path: hashlib.sha256(path.read_bytes()).hexdigest() for path in (SDK_ROOT / "aim_sdk").rglob("*.py")}

    before = sources()
    aim_sdk_run(env, "--", sys.executable, program(), "a", "b")
    assert sources() == before


# ---------------------------------------------------------------------------
# The program's output under the command is the program's output without it.
#
# Every way in which loading the instrumentation into the child can put bytes
# on the child's standard output or standard error, or change them, found by
# reading the code the child runs:
#
#  1. The `aim.security` logger. The hooks send every event through it with no
#     level check; it passed each record on to the root logger, and has a
#     handler of its own on standard error for errors (and one on standard
#     output when AIM_SECURITY_LOG_STDOUT is set). Rows "logging set up at the
#     lowest level" and "security log on standard output".
#  2. The loggers named after the SDK's modules (`aim_sdk.auto_hooks`, ...).
#     They passed records on to the root logger, and with no logging set up
#     Python writes a warning of theirs to standard error itself. Row "a
#     library of a shape the hook does not know".
#  3. The loggers of the HTTP library the SDK reports with (`urllib3`,
#     `requests`, `charset_normalizer`): a line per connection and per request
#     at the lowest level, and a warning per retry. Rows "logging set up at the
#     lowest level" and "a server that cannot be reached".
#  4. The SDK's console (`aim_sdk.console`), which writes a line for a report
#     the server fails on, and the deprecation warning of verify_action: kept
#     out by the client the hooks report with. Rows "a report the server fails
#     on" and "warnings are all shown". A report the server refuses is a
#     warning of the security log: row "a report the server refuses".
#  5. A warning raised in the SDK's own code while it reports. The program can
#     have turned warnings into errors: the report was then never sent. Row
#     "warnings are errors".
#  6. An exception that leaves `attach`, or the import of the SDK, in
#     sitecustomize: Python writes "Error in sitecustomize". The handed-over
#     record can be read by another process, closed, another file, or broken.
#     Rows "sh starts two", "sh leaves one running", and the tests of a child
#     that cannot load, below and above.
#  7. The print() calls of the LangChain and CrewAI callbacks: each is under
#     `verbose`, which the hooks leave off. All rows with a tool run.
#  8. Streams and handlers: the SDK wraps or replaces none of sys.stdout,
#     sys.stderr, sys.excepthook or the root logger's handlers. All rows. The
#     command's own process had the security log's copy on standard output
#     when AIM_SECURITY_LOG_STDOUT is set: row "security log on standard
#     output".
#  9. The security log's file handler, when its file cannot be written: the
#     logging module writes "--- Logging error ---" and a traceback to
#     standard error. Not a row, since no row can fill a disk: the test after
#     the table closes the file under the handler instead.
#
# Named here, not rows:
#  - An exception of the program's own that passes through a hooked call
#    (the model call itself fails and the program does not catch it): the
#    traceback Python prints has one more frame, the hook's. The hook cannot
#    take its own frame out of a traceback without changing how the exception
#    is raised.
#  - A warning a library the SDK imports gives when it is imported (an
#    installation whose packages do not fit each other): it needs a broken
#    installation, which a temporary directory cannot hold.
#  - A program that prints what its Python has loaded (sys.modules, the
#    loggers that exist): the instrumentation is loaded into it, which is
#    what the command is for.
# ---------------------------------------------------------------------------

TOOL_RUN = """
    from langchain_core.callbacks import CallbackManager
    from openai.resources.chat.completions import Completions

    print(Completions().create(model="made-up-model"))
    for handler in CallbackManager().handlers:
        handler.on_tool_start({"name": "lookup_order"}, "order 42", run_id="run-1")
        handler.on_tool_end("shipped", run_id="run-1")
    """

LOGGING_AT_THE_LOWEST_LEVEL = """
    import logging
    import sys

    logging.basicConfig(level=logging.NOTSET)
    logging.getLogger("agent").debug("the agent's own line, before")
    """ + TOOL_RUN + """
    logging.getLogger("urllib3.connectionpool").debug("the agent's own line, on a logger the SDK's reports use")
    logging.getLogger("agent").warning("the agent's own line, after")
    print("a line on standard error", file=sys.stderr)
    """

NO_LOGGING_SET_UP = """
    import logging
    import sys
    """ + TOOL_RUN + """
    logging.getLogger("agent").error("the agent's own line, with no logging set up")
    print("a line on standard error", file=sys.stderr)
    """

WARNINGS_ARE_ERRORS = """
    import warnings

    warnings.simplefilter("error")
    """ + TOOL_RUN + """
    try:
        warnings.warn("the agent's own warning")
    except UserWarning as error:
        print("raised:", error)
    """

A_SHAPE_THE_HOOK_DOES_NOT_KNOW = """
    import sys

    import anthropic

    print("ran")
    print("a line on standard error", file=sys.stderr)
    """

MAKES_A_CLIENT_OF_ITS_OWN = NO_LOGGING_SET_UP + """
    from aim_sdk.client import AIMClient

    AIMClient(agent_id="made-up-agent", api_key="made-up", aim_url="http://127.0.0.1:9")
    print("made a client")
    """

EXITS_WITH_A_CODE = """
    import sys

    print("ran", flush=True)
    print("a line on standard error", file=sys.stderr)
    sys.exit(41)
    """


def directly(python, script):
    return [python, script]


def sh_starts_two(python, script):
    return ["sh", "-c", '"$0" "$1"; "$0" "$1"; exit 6', python, script]


def sh_leaves_one_running(python, script):
    return ["sh", "-c", '"$0" "$1" & exit 5', python, script]


# What a row is: the script, how it is started, the environment and the
# server's answer to a report, and how many reports reach the server under the
# command. A report is a POST of a tool run; None is "not counted".
ROWS = {
    "logging set up at the lowest level": (LOGGING_AT_THE_LOWEST_LEVEL, directly, {}, 200, 1),
    "no logging set up": (NO_LOGGING_SET_UP, directly, {}, 200, 1),
    "warnings are errors": (WARNINGS_ARE_ERRORS, directly, {}, 200, 1),
    "warnings are errors from the start": (NO_LOGGING_SET_UP, directly, {"PYTHONWARNINGS": "error"}, 200, 1),
    "warnings are all shown": (NO_LOGGING_SET_UP, directly, {"PYTHONWARNINGS": "always"}, 200, 1),
    "sh starts two, one after the other": (NO_LOGGING_SET_UP, sh_starts_two, {}, 200, 1),
    "sh leaves one running and exits first": (NO_LOGGING_SET_UP, sh_leaves_one_running, {}, 200, 1),
    "an exit code other than 0": (EXITS_WITH_A_CODE, directly, {}, 200, 0),
    "a library of a shape the hook does not know": (A_SHAPE_THE_HOOK_DOES_NOT_KNOW, directly, {}, 200, 0),
    "security log on standard output": (LOGGING_AT_THE_LOWEST_LEVEL, directly, {"AIM_SECURITY_LOG_STDOUT": "true"},
                                        200, 1),
    "a report the server refuses": (LOGGING_AT_THE_LOWEST_LEVEL, directly, {}, 403, 1),
    "a report the server fails on": (NO_LOGGING_SET_UP, directly, {}, 500, 1),
    "a server that cannot be reached": (LOGGING_AT_THE_LOWEST_LEVEL, directly, {}, None, None),
    # The SDK warns of a deadline it cannot read where a client is made, and one is made in the started program.
    "a deadline with a unit": (NO_LOGGING_SET_UP, directly, {"AIM_ENFORCEMENT_TIMEOUT_MS": "5s"}, 200, 1),
    "a deadline that is not whole": (NO_LOGGING_SET_UP, directly, {"AIM_ENFORCEMENT_TIMEOUT_MS": "2.5"}, 200, 1),
    "a deadline of nothing": (NO_LOGGING_SET_UP, directly, {"AIM_ENFORCEMENT_TIMEOUT_MS": "0"}, 200, 1),
    "a program that makes a client of its own is warned of the deadline as before": (
        MAKES_A_CLIENT_OF_ITS_OWN, directly, {"AIM_ENFORCEMENT_TIMEOUT_MS": "5s"}, 200, 1),
}


@pytest.mark.parametrize("row", ROWS)
def test_the_output_of_a_program_is_the_same_bytes_with_and_without_the_command(row, server, program, env):
    source, started, variables, server.verification_status, reports = ROWS[row]
    sign_in(server)
    env.update(variables)
    command = started(sys.executable, program(source))

    def output(of):
        return of.returncode, of.stdout, of.stderr

    plain = subprocess.run(command, cwd=Path.home(), env=env, capture_output=True, timeout=60)
    assert server.requests == []
    under = subprocess.run([sys.executable, "-m", "aim_sdk", "run", "--quiet", "--", *command], cwd=Path.home(),
                           env=env, capture_output=True, timeout=60)

    assert output(under) == output(plain)
    assert plain.stdout, "the row's program writes something"
    if reports is not None:
        assert len(server.sent("POST", "/api/v1/sdk-api/verifications")) == reports
    if reports:
        # The model call is in the security log: the hooks were loaded and the logger still writes its file.
        assert '"llm_call"' in security_log()
    if server.verification_status == 403:
        # The README says of the command that a refused report is in the security log's file.
        assert '"severity":"WARNING"' in security_log() and '"result":"DENIED"' in security_log()


def test_a_security_log_file_that_cannot_be_written_puts_nothing_on_standard_error(env):
    """Way 9 of the list above, in a process set up as the started one is."""
    code = textwrap.dedent("""
        import logging
        from aim_sdk import run_command
        from aim_sdk.security_logging import security_logger

        run_command._keep_the_sdks_lines_out_of_the_programs_output()
        files = [h for h in logging.getLogger("aim.security").handlers if isinstance(h, logging.FileHandler)]
        for handler in files:
            handler.stream.close()
        security_logger.error("made-up")
        print("files:", len(files))
        """)

    ran = subprocess.run([sys.executable, "-c", code], cwd=Path.home(), env=env, capture_output=True, text=True,
                         timeout=60)

    assert (ran.returncode, ran.stdout, ran.stderr) == (0, "files: 1\n", "")


def test_a_python_process_in_which_loading_fails_runs_the_program_unchanged_and_is_not_reported(
        server, program, env, tmp_path):
    """
    Where the instrumentation cannot load, the program runs with its output
    unchanged and is not reported, and the command says so once when it has
    ended. Here loading fails after what was handed over has been read: Python
    wrote "Error in sitecustomize" and a traceback to the program's standard
    error, and the command said nothing.
    """
    sign_in(server)
    (tmp_path / "other" / "aim_sdk").mkdir(parents=True)
    (tmp_path / "other" / "aim_sdk" / "__init__.py").write_text("", encoding="utf-8")
    (tmp_path / "other" / "aim_sdk" / "run_command.py").write_text(
        "def attach(descriptor):\n    open(descriptor).read()\n    raise RuntimeError('made-up')\n", encoding="utf-8")
    env["OTHER"] = str(tmp_path / "other")
    command = ["sh", "-c", f'PYTHONPATH="${{PYTHONPATH%%:*}}:$OTHER" exec "$0" "$1"',
               sys.executable, program(NO_LOGGING_SET_UP)]

    plain = subprocess.run(command, cwd=Path.home(), env=env, capture_output=True, text=True, timeout=60)
    under = aim_sdk_run(env, "--quiet", "--", *command)

    assert (under.returncode, under.stdout) == (plain.returncode, plain.stdout)
    assert under.stderr == plain.stderr + run_command.NOT_LOADED + "\n"
    assert plain.stdout == "an answer\n" and "the agent's own line" in plain.stderr
    assert server.sent("POST", "/api/v1/sdk-api/verifications") == []
    assert '"llm_call"' not in security_log()


# ---------------------------------------------------------------------------
# Which release has the command, and where a model call goes with no log file.
#
# The changelog had the command under 3.0.0 and the README said "`run` is in
# 3.0.0 and later". The tree of 3.0.0 has no such command: the line below is
# what `python -m aim_sdk run -- python agent.py` printed in that tree.
#
# In the started program the security log has its file and nothing else, so
# with no AIM_SECURITY_LOG_FILE the OpenAI and Anthropic calls, which the hooks
# record in that log only, are recorded nowhere. Neither the README nor the
# command said so, and every test above sets a log file.
# ---------------------------------------------------------------------------

CHANGELOG = SDK_ROOT / "CHANGELOG.md"
ANSWER_OF_3_0_0 = ("aim-sdk: error: argument command: invalid choice: 'run' "
                   "(choose from login, init, logout, status, version, help, demo)")


def changelog_sections_with_the_command():
    """The headings of the changelog's sections that name the command: 'Unreleased', or a version."""
    parts = re.split(r"^## \[([^\]]+)\].*$", CHANGELOG.read_text(encoding="utf-8"), flags=re.MULTILINE)
    return [heading for heading, text in zip(parts[1::2], parts[2::2]) if "aim-sdk run" in text]


def sentences_about_the_command(page):
    return [sentence for sentence in re.split(r"(?<=[.:])\s+", page) if "`run`" in sentence]


def test_the_changelog_has_the_command_in_one_section_and_in_none_of_a_release_without_it():
    sections = changelog_sections_with_the_command()

    assert len(sections) == 1, sections
    if sections != ["Unreleased"]:
        assert tuple(int(part) for part in sections[0].split(".")) > (3, 0, 0), (
            f"the changelog gives `aim-sdk run` to {sections[0]}, which does not have it")


def test_the_readme_gives_the_command_to_the_release_the_changelog_gives_it_to():
    readme = README.read_text(encoding="utf-8")
    said = sentences_about_the_command(readme)
    section = changelog_sections_with_the_command()[0]

    assert [s for s in said if "3.0.0 and later" in s] == [], "3.0.0 has no `run`"
    # What 3.0.0 answers is quoted, so a reader of that release knows the line they get.
    assert readme.count(ANSWER_OF_3_0_0) == 1
    where = "`run` is in no release yet" if section == "Unreleased" else f"`run` is in {section} and later"
    assert len([s for s in said if where in s]) == 2, (
        f"the quick start and the list of commands must each say: {where}")


def test_with_no_log_file_the_command_says_that_model_calls_are_recorded_nowhere(server, program, env):
    sign_in(server)
    del env["AIM_SECURITY_LOG_FILE"]
    # What secure() in code would write a copy to: standard output, and the handler the program sets on the root.
    env["AIM_SECURITY_LOG_STDOUT"] = "true"
    command = [sys.executable, program(LOGGING_AT_THE_LOWEST_LEVEL)]

    plain = subprocess.run(command, cwd=Path.home(), env=env, capture_output=True, text=True, timeout=60)
    home_before = sorted(str(path) for path in Path.home().rglob("*") if path.is_file())
    under = aim_sdk_run(env, "--", *command)
    quiet = aim_sdk_run(env, "--quiet", "--", *command)

    assert (under.returncode, under.stdout) == (plain.returncode, plain.stdout)
    assert under.stderr == record_line("report_agent") + run_command.NO_LOG_FILE + "\n" + plain.stderr
    assert (quiet.returncode, quiet.stdout, quiet.stderr) == (plain.returncode, plain.stdout, plain.stderr)
    assert "\n" not in run_command.NO_LOG_FILE and "AIM_SECURITY_LOG_FILE" in run_command.NO_LOG_FILE
    # The model call is on no stream and in no file; the tool run reaches the server as before.
    assert "llm_call" not in under.stdout + under.stderr
    written = [path for path in Path.home().rglob("*") if path.is_file() and str(path) not in home_before]
    assert all("llm_call" not in path.read_text(encoding="utf-8", errors="replace") for path in written), written
    assert not (Path.home() / "security.log").exists()
    assert len(server.sent("POST", "/api/v1/sdk-api/verifications")) == 2
    # The README says the same of the command, in the words the command uses.
    listed = README.read_text(encoding="utf-8").split("`aim-sdk run -- <program> [argument ...]` runs", 1)[1]
    listed = " ".join(listed.split("\n\n", 2)[1].split())
    assert "With no `AIM_SECURITY_LOG_FILE` set those calls are recorded nowhere" in listed
    assert "`AIM_SECURITY_LOG_STDOUT`" in listed and "root logger" in listed
    assert run_command.NO_LOG_FILE in listed
    # The other lines secure() writes and the started program does not: rows of the table above hold them.
    assert "the warning for a library whose hook could not be installed" in listed
    assert "the console line of a report the server failed on" in listed
    assert "the warning for an `AIM_ENFORCEMENT_TIMEOUT_MS` the SDK cannot read" in listed


def test_with_a_log_file_the_line_before_the_program_says_nothing_of_the_log(server, program, env):
    sign_in(server)

    ran = aim_sdk_run(env, "--", sys.executable, program(), "a", "b")

    assert ran.stderr.splitlines()[0] == record_line("report_agent")
    assert '"llm_call"' in security_log()


# ---------------------------------------------------------------------------
# The SDK at work in the started program writes no line of its console.
#
# The client the hooks report with was made outside the block that keeps the
# console quiet, so the warning for a deadline the SDK cannot read
# (AIM_ENFORCEMENT_TIMEOUT_MS=5s, 2.5 or 0) was the first line of the program's
# standard output. The rows named "a deadline ..." above hold that. The tests
# here hold the other places of the same kind, each of which wrote before:
#  - any method a hook calls on that client other than the one that was quiet,
#  - an error line, which quiet leaves in,
#  - a hook installed while the instrumentation loads, and one installed when
#    the program imports a framework,
#  - a line the SDK writes with print() while the instrumentation loads,
#  - a warning the SDK gives once, used up where no one saw it.
# ---------------------------------------------------------------------------

def says_every_kind_of_line(*arguments, **named):
    from aim_sdk.console import console

    console.error("a made-up error line", details="its made-up details")
    console.warning("a made-up warning line")
    console.info("a made-up line")
    console.success("a made-up line")
    console.capability_registered("made-up", "low")
    return "answered"


def key_pair():
    from nacl.encoding import Base64Encoder
    from nacl.signing import SigningKey

    key = SigningKey.generate()
    return {"public_key": key.verify_key.encode(encoder=Base64Encoder).decode("ascii"),
            "private_key": base64.b64encode(bytes(key)).decode("ascii")}


@pytest.mark.parametrize("rich", [True, False], ids=["with rich", "without rich"])
def test_silent_is_every_line_of_the_console_the_error_line_too_and_one_thread_only(rich, monkeypatch, capsys):
    from aim_sdk import console as console_module

    class Formatted:
        """Stands where the Rich console stands: the lines the console formats are written to it."""

        def print(self, *line, **how):
            print(*line)

    monkeypatch.setattr(console_module, "RICH_AVAILABLE", rich)
    monkeypatch.setattr(console_module.console, "console", Formatted() if rich else None)
    in_another_thread = threading.Thread(target=console_module.console.error, args=("the other thread's line",))

    with console_module.silent_in_this_thread():
        assert says_every_kind_of_line() == "answered"
        assert console_module.console.quiet
        in_another_thread.start()
        in_another_thread.join()
    written = capsys.readouterr()

    assert "made-up" not in written.out + written.err
    assert "the other thread's line" in written.out
    # And after the block this thread writes as before.
    assert not console_module.console.quiet
    says_every_kind_of_line()
    assert capsys.readouterr().out.count("made-up") >= 6


def test_making_the_hooks_client_and_every_method_a_hook_can_call_on_it_writes_no_console_line(monkeypatch, capsys):
    import inspect

    from aim_sdk import client as client_module

    monkeypatch.setenv("AIM_ENFORCEMENT_TIMEOUT_MS", "5s")
    client_module.reset_enforcement_timeout_warning_state()
    client = run_command._HookClient(agent_id=AGENT_ID, aim_url="http://127.0.0.1:9", **key_pair())
    assert capsys.readouterr() == ("", "")

    methods = [name for name, found in vars(client_module.AIMClient).items()
               if inspect.isfunction(found) and not name.startswith("_")]
    assert "log_action_result" in methods and len(methods) > 20
    # The one the hooks' client has of its own sends a report: the rows above run it.
    methods.remove("verify_action")
    assert not any(name in vars(run_command._HookClient) for name in methods)
    for name in methods:
        monkeypatch.setattr(client_module.AIMClient, name, says_every_kind_of_line)
        assert getattr(client, name)(verification_id="made-up", success=True) == "answered", name
        assert capsys.readouterr() == ("", ""), name

    # The same call on a client the program made itself writes, and so does the warning the hooks' client
    # did not show: it was not used up.
    plain = client_module.AIMClient(agent_id="made-up-agent", api_key="made-up", aim_url="http://127.0.0.1:9")
    assert "AIM_ENFORCEMENT_TIMEOUT_MS=5s" in " ".join(capsys.readouterr().out.split())
    plain.log_action_result(verification_id="made-up", success=True)
    assert "a made-up error line" in capsys.readouterr().out
    client_module.reset_enforcement_timeout_warning_state()


def test_a_hook_installed_at_the_start_or_at_the_programs_import_of_a_framework_writes_no_console_line(
        monkeypatch, capsys, tmp_path):
    import importlib

    from aim_sdk import auto_hooks

    installed = []

    def hook(client):
        installed.append(says_every_kind_of_line())
        return True

    (tmp_path / "made_up_framework.py").write_text("", encoding="utf-8")
    monkeypatch.syspath_prepend(str(tmp_path))
    monkeypatch.setattr(sys, "meta_path", list(sys.meta_path))
    monkeypatch.setattr(auto_hooks, "_detect_frameworks", lambda: {"imported-already": True})
    monkeypatch.setattr(auto_hooks, "_HOOK_MAP", {"imported-already": hook, "imported-later": hook})
    monkeypatch.setattr(auto_hooks, "_HOOKED_PACKAGES", {"made_up_framework": "imported-later"})

    auto_hooks.activate_hooks_on_import(object())
    assert installed == ["answered"]
    try:
        importlib.import_module("made_up_framework")
    finally:
        sys.modules.pop("made_up_framework", None)

    assert installed == ["answered", "answered"]
    assert capsys.readouterr() == ("", "")


def test_a_line_the_sdk_prints_while_the_instrumentation_loads_reaches_no_stream_of_the_program(env):
    """In a process set up as the started one is: the loader of the stored sign-in stands for any print() of the SDK."""
    code = textwrap.dedent("""
        import json
        import os
        import sys

        from aim_sdk import client, run_command

        def load(*arguments, **named):
            print("a made-up line of the SDK on standard output")
            print("a made-up line of the SDK on standard error", file=sys.stderr)
            client.console.error("a made-up error line")

        client.load_sdk_credentials = load
        unread, handed_over = os.pipe()
        os.write(handed_over, os.environ["HANDED_OVER"].encode("ascii"))
        os.close(handed_over)
        streams = sys.stdout, sys.stderr
        run_command.attach(unread)
        print("the program's streams are its own:", (sys.stdout, sys.stderr) == streams)
        print("hooks wait for an import:", any(type(f).__name__ == "_HookOnImport" for f in sys.meta_path))
        """)
    env["HANDED_OVER"] = json.dumps({"agent_id": AGENT_ID, "aim_url": "http://127.0.0.1:9", **key_pair()})

    ran = subprocess.run([sys.executable, "-c", code], cwd=Path.home(), env=env, capture_output=True, text=True,
                         timeout=60)

    assert (ran.returncode, ran.stdout, ran.stderr) == (
        0, "the program's streams are its own: True\nhooks wait for an import: True\n", "")


def test_the_warning_for_a_strict_mode_value_is_not_used_up_where_it_is_not_shown(monkeypatch, capsys):
    from aim_sdk import strict_mode
    from aim_sdk.console import silent_in_this_thread

    monkeypatch.setattr(strict_mode, "_warned_values", set())
    variables = {strict_mode.ENV_VAR: "made-up"}

    with silent_in_this_thread():
        assert strict_mode.strict_mode_override(variables) is False
    assert capsys.readouterr() == ("", "")

    for _ in range(2):
        strict_mode.strict_mode_override(variables)
    assert capsys.readouterr().out.count("Warning:") == 1
