"""
What each aim-sdk command does when the stored sign-in file is malformed.

`~/.aim/sdk_credentials.json` holds the sign-in and the server address. When it
is damaged (a half-written file, a hand edit, an older release's format) a
command that reads it should exit nonzero, print no traceback, and name the
file. The commands come from the CLI's own argument parser, and each one that
reads the file runs as a child process against each state in STATES.

GAPS lists every command and state that falls short today, with the exit code
and the line it prints. A pair that is not in GAPS is handled cleanly. A listed
gap has to reproduce, so a fix to the CLI removes its entry here.

A command added to the CLI is run with no arguments and has to handle every
state, unless ARGUMENTS gives it some or DOES_NOT_READ_THE_FILE names it.

Not covered, because they need a browser or a prompt:
- `login` after the server has answered: a person approves the code in a
  browser. The runs here end before that, at the closed port or at the
  "Re-authenticate?" question, which gets no answer from an empty input.
- the menu of `demo --interactive`: it reads choices at a prompt. The stored
  file is read before the menu, by the code the plain `demo` run covers.
`login --force` is left out too: it replaces the stored file, and is what the
other commands tell a person to run when the file is wrong.
"""
import argparse
import json
import os
import socket
import subprocess
import sys
from pathlib import Path
from typing import NamedTuple
from unittest import mock

import pytest

from aim_sdk import cli, credentials

SDK_ROOT = Path(__file__).resolve().parents[1]

# In the arguments, the states and the gaps: the address of a closed port on
# this machine, and the path of the stored file.
SERVER = "<server>"
FILE = "<file>"

# The content of the stored file, by state.
STATES = {
    "not JSON": '{"aimUrl": "' + SERVER + '", "refreshTok',
    "a list": json.dumps(["refreshToken", "accessToken"]),
    "address is a number": json.dumps(
        {"aimUrl": 123, "refreshToken": "made-up-refresh", "accessToken": "made-up-access"}),
    "tokens are numbers": json.dumps(
        {"aimUrl": SERVER, "refreshToken": 123, "accessToken": 456}),
    "token id is a number": json.dumps(
        {"aimUrl": SERVER, "refreshToken": "made-up-refresh", "accessToken": "made-up-access",
         "sdkTokenId": 789}),
}

# The runs of a command that takes more than its bare name: arguments that keep
# it on this machine, or an option that takes another path through the file.
ARGUMENTS = {
    "login": [["--url", SERVER]],
    "init": [["--url", SERVER]],
    "status": [[], ["--json"]],
    "demo": [[], ["--cleanup"]],
    "run": [["--", sys.executable, "-c", "pass"]],
}

# Held by test_command_does_not_read_the_file.
DOES_NOT_READ_THE_FILE = {
    "init": "registers an agent with a bootstrap token and saves it in a file of its own",
    "version": "prints the version",
    "help": "prints the command list",
    "approve": "reads the proposed and the approved policy of the working directory, and no sign-in",
}


class Gap(NamedTuple):
    exit_code: int
    prints: str  # one whole line of the output


_LOGIN_IGNORES_THE_FILE = Gap(
    75, "The AIM server at <server> is unavailable: it gave no HTTP answer (connection refused).")
_LOGIN_KEEPS_THE_FILE = Gap(
    0, "No input received; keeping existing credentials. Pass --force to re-authenticate non-interactively.")
_LOGOUT_BLAMES_THE_SERVER = Gap(
    1, "Signed out locally only: the local credentials were cleared, but the server did not confirm "
       "the revocation (see above). Verify with: aim-sdk status")
_STATUS_ACCEPTS_THE_FILE = Gap(
    0, "Authenticated. The access token's expiry could not be read; the SDK refreshes it if the "
       "server rejects it.")
_DEMO_SEES_NO_SIGN_IN = Gap(1, "Not authenticated. The demo registers an agent in your own")
_CLEANUP_SEES_NO_SIGN_IN = Gap(1, "Not authenticated. Run: aim-sdk login")

GAPS = {
    ("login", "not JSON"): _LOGIN_IGNORES_THE_FILE,
    ("login", "a list"): _LOGIN_IGNORES_THE_FILE,
    ("login", "address is a number"): _LOGIN_KEEPS_THE_FILE,
    ("login", "tokens are numbers"): _LOGIN_KEEPS_THE_FILE,
    ("login", "token id is a number"): _LOGIN_IGNORES_THE_FILE,

    ("logout", "not JSON"): _LOGOUT_BLAMES_THE_SERVER,
    ("logout", "a list"): _LOGOUT_BLAMES_THE_SERVER,
    ("logout", "address is a number"): Gap(
        1, "Revocation not confirmed: the request failed (AttributeError). The refresh token stays "
           "usable until it expires (JWT_REFRESH_TTL, 7 days by default); the local credentials "
           "were deleted."),
    ("logout", "tokens are numbers"): _LOGOUT_BLAMES_THE_SERVER,
    ("logout", "token id is a number"): _LOGOUT_BLAMES_THE_SERVER,

    ("status", "address is a number"): _STATUS_ACCEPTS_THE_FILE,
    ("status", "tokens are numbers"): _STATUS_ACCEPTS_THE_FILE,
    ("status", "token id is a number"): Gap(1, "Not authenticated."),

    ("status --json", "address is a number"): Gap(
        0, '{"authenticated": true, "server": 123, "user": "Unknown", '
           '"credentialsPath": "<file>", "tokenState": "unknown"}'),
    ("status --json", "tokens are numbers"): Gap(
        0, '{"authenticated": true, "server": "<server>", "user": "Unknown", '
           '"credentialsPath": "<file>", "tokenState": "unknown"}'),
    ("status --json", "token id is a number"): Gap(
        1, '{"authenticated": false, "server": null, "user": null, '
           '"credentialsPath": "<file>", "tokenState": "absent"}'),

    ("demo", "not JSON"): _DEMO_SEES_NO_SIGN_IN,
    ("demo", "a list"): _DEMO_SEES_NO_SIGN_IN,
    ("demo", "tokens are numbers"): Gap(
        1, "Could not register the demo agent: Could not reach AIM at <host>: connection refused "
           "(ConnectionError). Check that the AIM server is running and that the aim_url <server> "
           "is correct and reachable from this host."),
    ("demo", "token id is a number"): _DEMO_SEES_NO_SIGN_IN,

    ("demo --cleanup", "not JSON"): _CLEANUP_SEES_NO_SIGN_IN,
    ("demo --cleanup", "a list"): _CLEANUP_SEES_NO_SIGN_IN,
    ("demo --cleanup", "tokens are numbers"): Gap(
        1, "Could not get an access token. Run: aim-sdk login --force"),
    ("demo --cleanup", "token id is a number"): _CLEANUP_SEES_NO_SIGN_IN,
}


class _Parser(Exception):
    """Carries the CLI's parser out of main() before it parses anything."""


def _commands():
    """The names of the commands in the argument parser cli.main() builds."""
    def stop(parser, *args, **kwargs):
        raise _Parser(parser)

    with mock.patch.object(argparse.ArgumentParser, "parse_args", stop):
        try:
            cli.main()
        except _Parser as built:
            parser = built.args[0]
    return [name for action in parser._actions if isinstance(action, argparse._SubParsersAction)
            for name in action.choices]


def _runs(command):
    """{label: argv} for a command; the label leaves out the server address and the interpreter."""
    return {" ".join([command, *(a for a in arguments if a not in ("--url", SERVER, sys.executable))]): [command, *arguments]
            for arguments in ARGUMENTS.get(command, [[]])}


COMMANDS = _commands()
RUNS = {label: argv for command in COMMANDS if command not in DOES_NOT_READ_THE_FILE
        for label, argv in _runs(command).items()}
CLEAN = [(label, state) for label in RUNS for state in STATES if (label, state) not in GAPS]

# Runs the CLI's entry point as the installed `aim-sdk` does. The audit hook
# notes whether the stored file is opened, and stops a browser and any
# connection that leaves this machine. The package's own folder is not searched
# for a sign-in, as in the isolated_home fixture.
_PROBE = """
import atexit, json, os, sys

seen = {"file_opened": False, "stopped": []}

def watch(event, args):
    if event == "open":
        if args[0] == os.environ["PROBE_FILE"]:
            seen["file_opened"] = True
        return
    if event == "socket.connect":
        host = args[1][0] if isinstance(args[1], tuple) else "127.0.0.1"
    elif event == "socket.getaddrinfo":
        host = args[0]
    elif event == "webbrowser.open":
        host = "a browser"
    else:
        return
    if host not in ("127.0.0.1", "::1", "localhost"):
        seen["stopped"].append(str(host))
        raise OSError("stopped by the test: " + str(host))

@atexit.register
def report():
    with open(os.environ["PROBE_OUT"], "w", encoding="utf-8") as out:
        json.dump(seen, out)

sys.addaudithook(watch)
from aim_sdk import credentials
from aim_sdk.cli import main
credentials._find_sdk_package_credentials = lambda: None
sys.argv[0] = "aim-sdk"
sys.exit(main())
"""


class Result(NamedTuple):
    exit_code: int
    output: str
    file_opened: bool
    file: str
    server: str

    def problems(self):
        """How the run falls short of handling the malformed file cleanly."""
        found = []
        if self.exit_code == 0:
            found.append("it exits 0")
        if "Traceback" in self.output:
            found.append("it prints a traceback")
        if not self._names_the_file():
            found.append("its message does not name the file")
        return found

    def _names_the_file(self):
        try:
            answer = json.loads(self.output)
        except ValueError:
            return self.file in self.output
        # `status --json` gives the path of a good file too: it names the file
        # as the problem only when it also says the file is unreadable.
        return answer.get("credentialsPath") == self.file and answer.get("tokenState") == "unreadable"

    def prints(self, line):
        line = line.replace("<host>", self.server.partition("//")[2]).replace(SERVER, self.server)
        # In a JSON line the path is written as JSON writes it.
        path = json.dumps(self.file)[1:-1] if line.startswith("{") else self.file
        return line.replace(FILE, path) in self.output.splitlines()


@pytest.fixture
def closed_server():
    """An address on this machine that refuses a connection at once."""
    with socket.socket() as taken:
        taken.bind(("127.0.0.1", 0))
        port = taken.getsockname()[1]
    return f"http://127.0.0.1:{port}"


@pytest.fixture
def run(tmp_path, closed_server):
    """run(argv, state): one aim-sdk command in the test's temporary home."""
    def run_command(argv, state):
        stored = credentials.SDK_CREDENTIALS_FILE
        stored.parent.mkdir(mode=0o700, exist_ok=True)
        stored.write_text(STATES[state].replace(SERVER, closed_server), encoding="utf-8")
        stored.chmod(0o600)

        report = tmp_path / "report.json"
        env = {k: v for k, v in os.environ.items() if not k.startswith("AIM_")}
        env.update({
            # The file backend, as the session's own setting names it: the
            # states here are files, and the command reads them as files.
            "AIM_KEY_STORE": "file",
            "PYTHONPATH": os.pathsep.join(filter(None, [str(SDK_ROOT), env.get("PYTHONPATH")])),
            "NO_PROXY": "127.0.0.1",
            "no_proxy": "127.0.0.1",
            "AIM_BOOTSTRAP_TOKEN": "aim_ob_made-up",
            "PROBE_FILE": str(stored),
            "PROBE_OUT": str(report),
        })
        done = subprocess.run(
            [sys.executable, "-c", _PROBE, *(a.replace(SERVER, closed_server) for a in argv)],
            cwd=Path.home(), env=env, stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=60,
        )
        seen = json.loads(report.read_text(encoding="utf-8"))
        assert seen["stopped"] == [], f"aim-sdk {' '.join(argv)} left this machine:\n{done.stdout}"
        return Result(done.returncode, done.stdout, seen["file_opened"], str(stored), closed_server)

    return run_command


@pytest.mark.parametrize("label, state", CLEAN)
def test_command_handles_the_malformed_file_cleanly(run, label, state):
    result = run(RUNS[label], state)

    assert result.file_opened, (
        f"aim-sdk {label} does not read the stored file: name it in DOES_NOT_READ_THE_FILE\n{result.output}")
    assert result.problems() == [], f"aim-sdk {label}, {state}:\n{result.output}"


@pytest.mark.parametrize("label, state", GAPS)
def test_listed_gap_still_reproduces(run, label, state):
    gap = GAPS[label, state]
    result = run(RUNS[label], state)

    assert result.file_opened, result.output
    assert result.problems(), f"aim-sdk {label} handles this state now: remove it from GAPS\n{result.output}"
    assert "Traceback" not in result.output, result.output
    assert result.exit_code == gap.exit_code, result.output
    assert result.prints(gap.prints), f"GAPS says it prints:\n{gap.prints}\nit prints:\n{result.output}"


@pytest.mark.parametrize("command", DOES_NOT_READ_THE_FILE)
def test_command_does_not_read_the_file(run, command):
    for argv in _runs(command).values():
        result = run(argv, "not JSON")
        assert not result.file_opened, f"aim-sdk {command} reads the stored file:\n{result.output}"
        assert "Traceback" not in result.output, result.output


def test_the_lists_name_only_commands_the_cli_has():
    assert COMMANDS
    assert set(ARGUMENTS) | set(DOES_NOT_READ_THE_FILE) <= set(COMMANDS)
    assert {label for label, _ in GAPS} <= set(RUNS)
    assert {state for _, state in GAPS} <= set(STATES)
