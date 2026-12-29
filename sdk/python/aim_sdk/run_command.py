"""
`aim-sdk run -- <program> [argument ...]`: run an agent program that does not
call the SDK, under the SDK's instrumentation.

The command registers the agent with secure(), says so in one line on standard
error, and starts the program as a child. In the child, before the program's
first line, `attach` installs the hooks secure() installs.

HOW THE INSTRUMENTATION GETS IN. Python imports `sitecustomize` when it starts,
and the child's PYTHONPATH, no other process's, names a folder of this package
that has one (aim_sdk/_child_start). It works for `python agent.py`, for
`python -m package` and for an installed console script alike, and needs no file
outside the package. `python -E`, `-I` and `-S` turn it off.

HOW THE IDENTITY GETS IN. The agent's key goes to the child through a pipe the
child inherits, and is in no file, environment variable or argument. An agent
enrolled by the platform's token has its key in memory only, and a second
enrolment in the child would need a second token.

WHICH PROCESS REPORTS. The first Python process that reads the pipe. Under a
launcher that is not Python, a shell for one, every later Python process gets
the same environment and descriptors: it finds the pipe read, closed, or another
file under its number, and runs with nothing loaded and nothing written.

A PROCESS THE PROGRAM LEAVES RUNNING. A start script can put its Python in the
background and end first. That Python still holds the pipe and reads it when it
starts, so the command leaves the pipe alone while any process holds what was
handed over. It knows that from a second pipe, whose writing end every started
process has until it ends or its Python has loaded the instrumentation. Only
when no process holds it does the command look whether the first was read, and
say so if it was not.

THE PROGRAM'S OUTPUT IS THE PROGRAM'S. Nothing the SDK does in the child is
written to the child's standard output or standard error:
- The SDK's own loggers (`aim.security`, and `aim_sdk` with the loggers of its
  modules) pass no record on to the root logger, which is the program's to set
  up, and write to no stream of the program. The security log still goes to its
  file (AIM_SECURITY_LOG_FILE); its copy of errors on standard error, and the
  copy AIM_SECURITY_LOG_STDOUT asks for, are left out in the child. With no
  file the log is written nowhere, and with it the OpenAI and Anthropic calls,
  which the hooks record there only: the line that names the agent says so.
- A record the HTTP library logs while the SDK sends a report is dropped where
  it is made, in the thread that reports and nowhere else. The program's own
  requests are logged as the program has set up.
- A warning of the SDK's own code is not raised while the instrumentation
  loads, and the code that reports raises none.
- No line of the SDK's console is written by the SDK at work: while the
  instrumentation loads, while the client the hooks report with is made, in
  any method a hook calls on that client, and while a hook is installed at the
  program's import of a framework. An error line is left out like any other.
  It is by thread: a program that calls the SDK itself gets the SDK's lines for
  its own calls, and a warning the SDK gives once is not used up unseen.
- While the instrumentation loads, a line the SDK writes with print() reaches
  no stream of the program either.
- A security log file that cannot be written puts no traceback of the logging
  module on standard error.
- A Python process in which the instrumentation fails to load runs the program
  with nothing loaded and nothing written. It is not reported, and the command
  says so in one line of its own when the program has ended.
None of this touches the root logger, a handler, a level or a warning filter of
the program.
"""

import contextlib
import functools
import io
import json
import logging
import os
import re
import shutil
import signal
import subprocess
import sys
import threading
import time
import types
from base64 import b64encode

from .client import AIMClient

NOT_SIGNED_IN = (
    "This machine is not signed in to an AIM server: run `aim-sdk login` first, "
    "or set AIM_ENROLL_URL to enrol by the platform's token"
    " (nothing was started)."
)
NOT_LOADED = (
    "aim-sdk run: the program did not load the SDK's instrumentation, so nothing it did was reported "
    "(it must be a Python program whose environment has this aim-sdk, not started with -E, -I or -S)"
)
# The end of the line that names the agent, when the security log has no file. The hooks record an OpenAI or
# Anthropic call in that log only, and in the started program the log is written to its file and nowhere else.
NO_LOG_FILE = "; OpenAI and Anthropic calls are recorded nowhere: the security log has no file (AIM_SECURITY_LOG_FILE)"
USAGE = "Usage: aim-sdk run [--name NAME] [--quiet] -- <program> [argument ...], e.g. aim-sdk run -- python agent.py"

EXIT_FAILED = 1
EXIT_USAGE = 2
# What a shell answers for a program it cannot start and for one it cannot find.
EXIT_NOT_STARTED = 126
EXIT_NOT_FOUND = 127

# What a stored sign-in holds as text, in either spelling.
_SIGN_IN_TEXTS = ("aimUrl", "aim_url", "refreshToken", "refresh_token")

_PYTHON = re.compile(r"(?:python|pypy)w?[\d.]*(?:\.exe)?", re.IGNORECASE)


def program_name(command):
    """
    The agent's name when --name gives none: the file name of the program,
    without .py. For a Python interpreter it is that of the script it is given,
    or the module after -m. No other argument is ever used, since one can hold
    a secret.
    """
    program = os.path.basename(command[0])
    if _PYTHON.fullmatch(program):
        program = _python_program(command[1:]) or program
    return re.sub(r"\.pyw?$", "", program)


def _python_program(arguments):
    """The script or module a Python command line runs, or None for code given as text."""
    arguments = iter(arguments)
    for argument in arguments:
        if argument == "--check-hash-based-pycs":
            next(arguments, None)
        elif argument == "-":
            return None
        elif not argument.startswith("-"):
            return os.path.basename(os.path.abspath(argument))
        elif not argument.startswith("--"):
            # One-letter options can share one dash; the rest of the word after
            # one that takes a value, or the next word, is the value.
            for at, letter in enumerate(argument[1:], start=2):
                if letter == "c":
                    return None
                if letter in "mWX":
                    value = argument[at:] or next(arguments, None)
                    if letter == "m":
                        return value
                    break
    return None


def _say(line):
    print(line, file=sys.stderr, flush=True)


def _register(name):
    """The client secure() returns for `name`, or None after saying why there is none."""
    from . import secure
    from .client import _ENROLL_URL_ENV, _agent_key_out_of_reach, _load_credentials
    from .exceptions import AIMError
    from .keystore import KeyStoreUnavailable, get_key_store, leave_decision_to_status
    from .oauth import load_sdk_credentials

    leave_decision_to_status()
    try:
        signed_in = load_sdk_credentials()
        wrong_type = signed_in and any(not isinstance(signed_in.get(key, ""), str) for key in _SIGN_IN_TEXTS)
        # With none of these secure() would start a device sign-in when a person is present.
        if wrong_type or not (signed_in or os.environ.get(_ENROLL_URL_ENV)
                              or _load_credentials(name) or _agent_key_out_of_reach(name)):
            store = get_key_store()
            if store.has_sdk_token():
                _say(f"The sign-in stored in {store.sdk_token_location()} cannot be read, so nothing was started: "
                     "run `aim-sdk login --force` first.")
            else:
                _say(NOT_SIGNED_IN)
            return None
        # Standard output belongs to the program.
        with contextlib.redirect_stdout(io.StringIO()):
            return secure(name, auto_hooks=False)
    except (AIMError, KeyStoreUnavailable) as e:
        _say(f"Could not register the agent, so nothing was started: {str(e).strip()}")
    except Exception as e:
        _say(f"Could not register the agent, so nothing was started ({type(e).__name__}).")
    return None


def _record_address(client):
    """The agent's page on the dashboard."""
    from ._dashboard import dashboard_origin
    from .oauth import load_sdk_credentials

    signed_in = load_sdk_credentials() or {}
    signed_in_url = str(signed_in.get("aimUrl") or signed_in.get("aim_url") or "").rstrip("/")
    stated = signed_in.get("dashboardUrl") if signed_in_url == client.aim_url else None
    return f"{dashboard_origin(client.aim_url, stated)}/dashboard/agents/{client.agent_id}"


def run(command, name=None, quiet=False):
    """Register the agent, run `command` as a child and return its exit code."""
    from .cli import _terminal_line

    if not command:
        _say(USAGE)
        return EXIT_USAGE
    if os.name == "nt":
        _say("aim-sdk run does not run on Windows yet, so nothing was started; call secure() in the program instead.")
        return EXIT_FAILED
    name = program_name(command) if name is None else name.strip()
    if not name or "/" in name or "\\" in name or name in (".", ".."):
        _say("An agent name cannot be empty, hold '/' or '\\', or be '.' or '..', so nothing was started; "
             "give one with --name.")
        return EXIT_USAGE
    if not shutil.which(command[0]):
        _say("The program after `--` was not found or is not executable, so nothing was started.")
        return EXIT_NOT_FOUND

    # Standard output belongs to the program: the copy of the security log that
    # AIM_SECURITY_LOG_STDOUT asks for is not written into it by this command either.
    from . import security_logging  # noqa: F401  (sets the log's handlers up)
    security = _security_log_to_its_file_only(but=(sys.stderr,))
    client = _register(name)
    if client is None:
        return EXIT_FAILED
    if not quiet:
        # The started program sets the log up from the same environment, so what holds here holds there.
        no_file = "" if _has_a_file(security) else NO_LOG_FILE
        _say(f"aim-sdk run: agent '{_terminal_line(name)}', record at {_terminal_line(_record_address(client))}"
             f"{no_file}")
    return _run_child(command, client)


def _run_child(command, client):
    unread, handed_over = os.pipe()
    # Reading this one tells whether a process still has its other end, and whether one wrote that it could not load.
    held, holding = os.pipe()
    try:
        with open(handed_over, "w", encoding="utf-8") as pipe:
            json.dump({
                "agent_id": client.agent_id,
                "public_key": client.public_key,
                "private_key": b64encode(bytes(client.signing_key)).decode("ascii"),
                "aim_url": client.aim_url,
            }, pipe)
        folder = os.path.join(os.path.dirname(os.path.abspath(__file__)), "_child_start")
        python_path = os.environ.get("PYTHONPATH")
        env = dict(
            os.environ,
            # For each of the two: the number, and what tells this pipe from another file under the number
            # in a later process.
            AIM_SDK_RUN_FD=",".join(_stated(number) for number in (unread, holding)),
            PYTHONPATH=folder + os.pathsep + python_path if python_path else folder,
        )
        try:
            child = subprocess.Popen(command, env=env, pass_fds=(unread, holding))
        except OSError as e:
            _say(f"The program could not be started ({type(e).__name__}).")
            return EXIT_NOT_STARTED
        finally:
            os.close(holding)
        status = _wait(child)
        # A process the program left running can still read what was handed over, so not a byte of it is
        # taken while one holds it. With none left, what is still in it was read by no one and never will be.
        held_by_none, one_could_not_load = _left(held)
        if one_could_not_load or (held_by_none and os.read(unread, 1)):
            _say(NOT_LOADED)
    finally:
        os.close(unread)
        os.close(held)
    # A program a signal ended: the number a shell gives for it.
    return status if status >= 0 else 128 - status


def _stated(number):
    found = os.fstat(number)
    return f"{number}:{found.st_dev}:{found.st_ino}"


def _left(held):
    """
    Whether every process that got the writing end of this pipe has closed it
    or ended, and whether one of them wrote to it: a Python process does that
    when it has read what was handed over and could not load the instrumentation.
    """
    os.set_blocking(held, False)
    one_could_not_load = False
    while True:
        try:
            written = os.read(held, 64)
        except BlockingIOError:
            return False, one_could_not_load
        if not written:
            return True, one_could_not_load
        one_could_not_load = True


def _wait(child):
    """The child's exit status. Ctrl-C reaches the child from the terminal; other ends are passed on."""
    def pass_on(number, frame):
        child.send_signal(number)

    before = {
        signal.SIGINT: signal.signal(signal.SIGINT, signal.SIG_IGN),
        signal.SIGTERM: signal.signal(signal.SIGTERM, pass_on),
        signal.SIGHUP: signal.signal(signal.SIGHUP, pass_on),
    }
    try:
        return child.wait()
    finally:
        for number, handler in before.items():
            signal.signal(number, handler)


_reporting = threading.local()


@contextlib.contextmanager
def _reporting_in_this_thread():
    before = getattr(_reporting, "now", False)
    _reporting.now = True
    try:
        yield
    finally:
        _reporting.now = before


class _NotWhileReporting(logging.Filter):
    """Drops a record made in a thread while the SDK sends a report in it; every other record passes."""

    def filter(self, record):
        return not getattr(_reporting, "now", False)


# The libraries a report is sent with. Their loggers are the program's too.
_REPORTING_LIBRARIES = ("urllib3", "requests", "charset_normalizer")


def _security_log_to_its_file_only(but=()):
    """
    Take the security log's handlers on standard output and standard error
    away, but for those on a stream in `but`. The file of the log stays: a file
    handler is a stream handler too, so it is told by its own type.
    """
    security = logging.getLogger("aim.security")
    security.handlers[:] = [handler for handler in security.handlers
                            if isinstance(handler, logging.FileHandler) or getattr(handler, "stream", None) in but]
    return security


def _has_a_file(security):
    return any(isinstance(handler, logging.FileHandler) for handler in security.handlers)


def _nothing(record):
    pass


def _keep_the_sdks_lines_out_of_the_programs_output():
    """The SDK's loggers write to no stream of the program and pass nothing on to the root logger."""
    security = _security_log_to_its_file_only()
    for handler in security.handlers:
        # For a log file that cannot be written, a full disk for one, logging writes a traceback to standard error.
        handler.handleError = _nothing
    for own in (security, logging.getLogger("aim_sdk")):
        own.propagate = False
        # With no handler at all Python writes a warning to standard error itself.
        own.addHandler(logging.NullHandler())
    not_while_reporting = _NotWhileReporting()
    # A logger filters only the records made on it, so each one of a library gets the filter.
    names = set(_REPORTING_LIBRARIES)
    names.update(name for name in list(logging.root.manager.loggerDict)
                 if name.startswith(tuple(library + "." for library in _REPORTING_LIBRARIES)))
    for name in names:
        logging.getLogger(name).addFilter(not_while_reporting)


@contextlib.contextmanager
def _the_sdk_at_work():
    """What the SDK does in this thread inside the block: no line of its console, none of the HTTP library's."""
    from .console import silent_in_this_thread

    with silent_in_this_thread(), _reporting_in_this_thread():
        yield


class _HookClient(AIMClient):
    """
    The client the hooks report with in the child. It sends what secure()'s
    client sends for them, and leaves the program's output alone: no console
    line, no deprecation warning about a call the program did not make, and
    no line of the HTTP library's about a request the program did not make.

    That holds for the making of the client and for every method a hook can
    call on it, not for one of them: each runs as the SDK at work.
    """

    def __init__(self, **agent):
        with _the_sdk_at_work():
            super().__init__(**agent)

    def __getattribute__(self, name):
        found = super().__getattribute__(name)
        if name.startswith("_") or not isinstance(found, types.MethodType):
            return found

        @functools.wraps(found)
        def at_work(*arguments, **named):
            with _the_sdk_at_work():
                return found(*arguments, **named)

        return at_work

    def verify_action(self, action_type, resource=None, context=None, timeout_seconds=300, telemetry=None):
        self._decide_capability(
            capability=action_type,
            resource=resource,
            context=context,
            timeout_seconds=timeout_seconds,
            telemetry=telemetry,
            _deadline=time.monotonic() + self.enforcement_timeout,
        )
        return {}


@contextlib.contextmanager
def _before_the_programs_first_line():
    """
    Whatever the SDK does while it loads, it writes to no stream of the program.

    Not every line of the SDK goes through its console: those about the stored
    sign-in and the key store, for two, are written with print() to standard
    output or standard error. No line of the program has run yet, so for this
    block the two names lead nowhere, and the program finds them as they were.
    """
    from .console import silent_in_this_thread

    nowhere = io.StringIO()
    with silent_in_this_thread(), contextlib.redirect_stdout(nowhere), contextlib.redirect_stderr(nowhere):
        yield


def attach(descriptor):
    """In the child, before the program: install the hooks for the agent `run` registered."""
    from .auto_hooks import activate_hooks_on_import
    from .keystore import leave_decision_to_status

    with open(descriptor, encoding="utf-8") as pipe:
        handed_over = pipe.read()
    if not handed_over:
        return  # A Python process before this one read it, and is the one that reports.
    agent = json.loads(handed_over)
    with _before_the_programs_first_line():
        leave_decision_to_status()
        _keep_the_sdks_lines_out_of_the_programs_output()
        activate_hooks_on_import(_HookClient(**agent))
