#!/usr/bin/env python3
"""Walks the README's Quick start as written and records what it costs a reader.

    python3 scripts/first-agent-walk.py            count, walk where Docker runs, write the record
    python3 scripts/first-agent-walk.py --no-walk  count and write the record; start nothing
    python3 scripts/first-agent-walk.py --check    compare the record with the README; write nothing
    python3 scripts/first-agent-walk.py --running-stack
                                                   walk on a stack already answering at the README's
                                                   address, signed in from AIM_WALK_ADMIN_EMAIL and
                                                   AIM_WALK_ADMIN_PASSWORD (and, for an administrator
                                                   who has not signed in yet, the password to choose
                                                   from AIM_WALK_ADMIN_NEW_PASSWORD); start and stop
                                                   no stack. It registers my-first-agent there and
                                                   sets the organization to strict mode.

The record, docs/captures/first-agent-walk.json, holds three numbers and the
acts behind them:

  typedCommands        commands a person types: each command line of a shell
                       block and each top-level statement of a Python block in
                       the README's `## Quick start`. A command the section
                       also gives with `--url http://localhost...` is the
                       hosted service's form of it and is listed, not counted.
  tripsOutOfTerminal   times a person leaves the terminal: each sentence of the
                       section's prose (never its code or output blocks) that
                       names the dashboard or a browser.
  seconds              from the first command to the moment a call by the
                       registered agent is refused, on the quick start stack
                       (docker-compose.quickstart.yml with .env.quickstart) on
                       this machine. null until a walk has run.

Every act is read from the README's text; nothing here lists them by hand.
A step the README gives for the dashboard is done through the API the page
calls, and the record names it as a step a person does by hand today.

The walk needs a Docker daemon, ports 8080 and 3000 free (the README's own
addresses) and a package index for the SDK's dependencies. The SDK it walks
with is the one built from this checkout, installed before the clock starts;
the README's `pip install` line then runs as written. Without Docker the
record is written with the counts and says the walk was not run.

Exit 0 written or in step, 1 the record and the README differ (--check) or the
walk failed, 2 the README's Quick start could not be read.
"""
import argparse
import ast
import base64
import hashlib
import json
import os
import re
import secrets
import select
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
README = REPO_ROOT / "README.md"
RECORD = REPO_ROOT / "docs" / "captures" / "first-agent-walk.json"
COMPOSE = REPO_ROOT / "docker-compose.quickstart.yml"
ENV_TEMPLATE = REPO_ROOT / ".env.quickstart"
SCHEMA = "first-agent-walk/1"
COMMAND = "python3 scripts/first-agent-walk.py"

SHELL_FENCES = {"bash", "sh", "shell", "console", "zsh"}
OUT_OF_TERMINAL = re.compile(r"\b(dashboard|browser)\b", re.IGNORECASE)
LOCAL_URL = " --url http://localhost"
DEVICE_CODE = re.compile(r"Code:\s+([A-Z0-9]{4}-[A-Z0-9]{4})")

# How the walk does each dashboard step: the first entry whose words the
# README's sentence carries. `request` is the call the dashboard page makes.
BROWSER_STEPS = [
    ("sdk-download", re.compile(r"SDK download", re.IGNORECASE), "GET /api/v1/sdk/download?sdk=python"),
    ("approve-device-code", re.compile(r"/device\b"), "POST /api/v1/oauth/device/approve"),
    ("verify-agent", re.compile(r"\bverif(y|ies)\b", re.IGNORECASE), "POST /api/v1/agents/:id/verify"),
    ("strict-mode", re.compile(r"strict mode", re.IGNORECASE), "PUT /api/v1/admin/enforcement-settings"),
]


class QuickStartUnreadable(Exception):
    pass


def quick_start_lines(readme_text):
    """(line number, text) for each line under `## Quick start`, up to the next `## `."""
    lines = readme_text.split("\n")
    start = next((i for i, line in enumerate(lines) if re.match(r"^## quick start\s*$", line, re.IGNORECASE)), None)
    if start is None:
        raise QuickStartUnreadable("the README has no `## Quick start` heading")
    end = next((i for i in range(start + 1, len(lines)) if lines[i].startswith("## ")), len(lines))
    return [(i + 1, lines[i]) for i in range(start + 1, end)]


def _sentences(line):
    """The sentences of one prose line, with link targets dropped so that a link
    to a page about the dashboard is not itself a step."""
    text = re.sub(r"\]\([^)]*\)", "]", line)
    return [s.strip() for s in re.split(r"(?<=[.!?])\s+", text) if s.strip()]


def _shell_commands(body):
    for number, line in body:
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        yield number, re.split(r"\s+#\s", stripped, maxsplit=1)[0].rstrip()


def _python_statements(body):
    source = "\n".join(line for _, line in body)
    try:
        tree = ast.parse(source)
    except SyntaxError as err:
        raise QuickStartUnreadable(f"a Python block at README line {body[0][0]} does not parse: {err}") from err
    source_lines = source.split("\n")
    for node in tree.body:
        first = min([node.lineno] + [d.lineno for d in getattr(node, "decorator_list", [])])
        yield body[first - 1][0], "\n".join(source_lines[first - 1:node.end_lineno])


def read_acts(readme_text):
    """The acts of the Quick start, in the README's order."""
    acts, fence, body = [], None, []
    for number, line in quick_start_lines(readme_text):
        opened = re.match(r"^\s*```(\w*)\s*$", line)
        if opened and fence is None:
            fence, body = opened.group(1).lower(), []
            continue
        if opened:
            if fence in SHELL_FENCES:
                acts += [{"kind": "command", "shell": "shell", "line": n, "text": t} for n, t in _shell_commands(body)]
            elif fence == "python":
                acts += [{"kind": "command", "shell": "python", "line": n, "text": t} for n, t in _python_statements(body)]
            fence = None
            continue
        if fence is not None:
            body.append((number, line))
            continue
        for sentence in _sentences(line):
            if OUT_OF_TERMINAL.search(sentence):
                step = next(((name, request) for name, words, request in BROWSER_STEPS if words.search(sentence)), None)
                acts.append({
                    "kind": "trip",
                    "line": number,
                    "text": sentence,
                    "step": step[0] if step else None,
                    "request": step[1] if step else None,
                    "byHandToday": True,
                })
    if fence is not None:
        raise QuickStartUnreadable("the Quick start ends inside a code block")

    shell = [a["text"] for a in acts if a.get("shell") == "shell"]
    for act in acts:
        if act["kind"] == "command":
            hosted = act["shell"] == "shell" and any(other.startswith(act["text"] + LOCAL_URL) for other in shell)
            act["on"] = "hosted service" if hosted else "local stack"
    return acts


def measure(readme_text):
    """The counts and acts the README's text gives, with no walk."""
    acts = read_acts(readme_text)
    section = "\n".join(line for _, line in quick_start_lines(readme_text))
    return {
        "quickStartSha256": hashlib.sha256(section.encode("utf-8")).hexdigest(),
        "typedCommands": sum(1 for a in acts if a["kind"] == "command" and a["on"] == "local stack"),
        "commandsForTheHostedServiceOnly": sum(1 for a in acts if a["kind"] == "command" and a["on"] != "local stack"),
        "tripsOutOfTerminal": sum(1 for a in acts if a["kind"] == "trip"),
        "acts": acts,
    }


def differences(record, measured):
    """What the record says that the README's text no longer does; empty when in step."""
    again = f"measure it again: {COMMAND}"
    found = []
    for name in ("typedCommands", "tripsOutOfTerminal", "commandsForTheHostedServiceOnly"):
        if record.get(name) != measured[name]:
            found.append(f"{name}: the record says {record.get(name)}, the README's Quick start gives {measured[name]}; {again}")
    recorded = [(a.get("kind"), a.get("text")) for a in record.get("acts", [])]
    current = [(a["kind"], a["text"]) for a in measured["acts"]]
    if recorded != current:
        gone = [text for kind, text in recorded if (kind, text) not in current]
        new = [text for kind, text in current if (kind, text) not in recorded]
        found.append(f"the acts differ (no longer in the README: {gone}; not in the record: {new}); {again}")
    if record.get("quickStartSha256") != measured["quickStartSha256"]:
        found.append(f"the README's Quick start changed after the record was written; {again}")
    return found


# --- the walk -----------------------------------------------------------------

class WalkNotRun(Exception):
    """A precondition of the walk is missing on this machine."""


class WalkFailed(Exception):
    pass


class Api:
    """The administrator's side of the dashboard: the calls its pages make."""

    def __init__(self, base):
        self.base = base.rstrip("/")
        self.token = None

    def call(self, method, path, body=None, raw=False):
        data = None if body is None else json.dumps(body).encode()
        request = urllib.request.Request(self.base + path, data=data, method=method)
        request.add_header("Accept", "*/*" if raw else "application/json")
        if data is not None:
            request.add_header("Content-Type", "application/json")
        if self.token:
            request.add_header("Authorization", "Bearer " + self.token)
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                content = response.read()
                return response.status, (content if raw else (json.loads(content) if content else None))
        except urllib.error.HTTPError as err:
            return err.code, None

    def sign_in(self, email, password, new_password=None):
        """Signs in as the dashboard's sign-in page does. A stack's first administrator
        has to choose a new password first, which is new_password; True when this
        sign-in did that."""
        status, body = self.call("POST", "/api/v1/auth/login/local", {"email": email, "password": password})
        if status != 200 or not body or not body.get("accessToken"):
            raise WalkFailed(f"the stack's administrator could not sign in (HTTP {status})")
        self.token = body["accessToken"]
        if not (body.get("user") or {}).get("forcePasswordChange"):
            return False
        if not new_password:
            raise WalkFailed("the stack's administrator has to choose a new password at the first sign-in, and "
                             "AIM_WALK_ADMIN_NEW_PASSWORD gives none")
        self.token = None
        status, body = self.call("POST", "/api/v1/public/change-password",
                                 {"email": email, "oldPassword": password, "newPassword": new_password})
        if status != 200:
            raise WalkFailed(f"the administrator's first password change answered HTTP {status}")
        # The page keeps the session the change answers with; a sign-in in the same
        # second as the change would count as one from before it.
        self.token = (body or {}).get("accessToken")
        if not self.token:
            time.sleep(1.1)
            status, body = self.call("POST", "/api/v1/auth/login/local", {"email": email, "password": new_password})
            if status != 200 or not body or not body.get("accessToken"):
                raise WalkFailed(f"the administrator could not sign in with the new password (HTTP {status})")
            self.token = body["accessToken"]
        return True


def _free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _port_in_use(port):
    with socket.socket() as s:
        s.settimeout(1)
        return s.connect_ex(("127.0.0.1", port)) == 0


def _local_url(acts):
    for act in acts:
        found = re.search(r"--url (http://localhost:\d+)", act["text"]) if act["kind"] == "command" else None
        if found:
            return found.group(1)
    raise WalkNotRun("the Quick start gives no command with --url http://localhost:<port>, so it names no local stack")


def _run(argv, what, timeout, **kwargs):
    done = subprocess.run(argv, capture_output=True, text=True, timeout=timeout, **kwargs)
    if done.returncode != 0:
        raise WalkFailed(f"{what} failed (exit {done.returncode}): {(done.stderr or done.stdout).strip()[-600:]}")
    return done


SESSION = r'''
import json, os, sys, traceback
answers = os.fdopen(int(sys.argv[1]), "w", buffering=1)
names = {"__name__": "__main__"}
for line in sys.stdin:
    try:
        exec(compile(json.loads(line) + "\n", "<README Quick start>", "single"), names)
        answers.write(json.dumps({"raised": None}) + "\n")
    except BaseException as err:
        traceback.print_exc()
        answers.write(json.dumps({"raised": type(err).__name__, "message": str(err)[:400]}) + "\n")
'''


class PythonSession:
    """One Python session, as the README's reader keeps one: each statement is
    entered in turn and the names it binds stay."""

    def __init__(self, python, env):
        read, write = os.pipe()
        self.proc = subprocess.Popen([python, "-c", SESSION, str(write)], stdin=subprocess.PIPE, pass_fds=(write,),
                                     env=env, text=True)
        os.close(write)
        self.read = read
        self.answers = os.fdopen(read)

    def enter(self, statement, timeout=180):
        self.proc.stdin.write(json.dumps(statement) + "\n")
        self.proc.stdin.flush()
        ready, _, _ = select.select([self.read], [], [], timeout)
        line = self.answers.readline() if ready else ""
        if not line:
            raise WalkFailed(f"the Python session gave no answer to: {statement.splitlines()[0]}")
        return json.loads(line)

    def close(self):
        try:
            self.proc.stdin.close()
            self.proc.wait(timeout=30)
        except (OSError, subprocess.TimeoutExpired):
            self.proc.kill()


def _shell(command, env, cwd, on_line=None, timeout=600):
    """Runs one shell line as written; on_line sees each line it prints."""
    proc = subprocess.Popen(["bash", "-c", command], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                            env=env, cwd=cwd)
    timer = threading.Timer(timeout, proc.kill)
    timer.start()
    printed = []
    try:
        for line in proc.stdout:
            printed.append(line)
            if on_line:
                on_line(line)
        code = proc.wait()
    except BaseException:
        proc.kill()
        raise
    finally:
        timer.cancel()
    if code != 0:
        raise WalkFailed(f"`{command}` exited {code}: {''.join(printed).strip()[-600:]}")


def _checked(acts):
    unknown = [a["text"] for a in acts if a["kind"] == "trip" and not a["step"]]
    if unknown:
        raise WalkNotRun(f"the README gives a step out of the terminal this walk has no API call for: {unknown}")
    return _local_url(acts)


def walk(acts, log):
    """Starts the quick start stack, does every act in the README's order, and
    returns the walk's part of the record. Raises WalkNotRun or WalkFailed."""
    if not shutil.which("docker") or subprocess.run(["docker", "info"], capture_output=True).returncode != 0:
        raise WalkNotRun("no Docker daemon answers on this machine")
    url = _checked(acts)
    api_port = int(url.rsplit(":", 1)[1])
    for port in (api_port, 3000):
        if _port_in_use(port):
            raise WalkNotRun(f"port {port} is in use, and the README's addresses need it")

    work = Path(tempfile.mkdtemp(prefix="aim-first-agent-walk-"))
    project = f"aimwalk-{os.getpid()}-{int(time.time())}"
    email, password = "admin@opena2a.org", secrets.token_urlsafe(21) + "Aa1!"
    env_file = work / ".env"
    template = ENV_TEMPLATE.read_text(encoding="utf-8")
    for name, value in (("CHANGE_ME_POSTGRES", secrets.token_hex(16)), ("CHANGE_ME_REDIS", secrets.token_hex(16)),
                        ("CHANGE_ME_JWT", secrets.token_hex(32)),
                        ("CHANGE_ME_KEYVAULT", base64.b64encode(secrets.token_bytes(32)).decode())):
        template = template.replace(name, value)
    env_file.touch(mode=0o600)
    env_file.write_text(template + f"\nADMIN_EMAIL={email}\nADMIN_PASSWORD={password}\nAIM_PROJECT={project}\n"
                        f"AIM_POSTGRES_PORT={_free_port()}\nAIM_REDIS_PORT={_free_port()}\n"
                        f"AIM_BACKEND_PORT={api_port}\nAIM_FRONTEND_PORT=3000\n", encoding="utf-8")
    compose = ["docker", "compose", "-p", project, "--env-file", str(env_file), "-f", str(COMPOSE)]
    try:
        log(f"starting the quick start stack as compose project {project}")
        started = time.monotonic()
        _run(compose + ["up", "-d", "--wait"], "starting the quick start stack", 900)
        result = walk_on(url, email, password, secrets.token_urlsafe(21) + "Aa1!", acts, work, log)
        result["stack"] = "docker-compose.quickstart.yml with .env.quickstart, images as the file names them"
        result["stackStartSeconds"] = round(result.pop("_started") - started, 1)
        return result
    finally:
        subprocess.run(compose + ["down", "-v", "--remove-orphans"], capture_output=True, timeout=300)
        shutil.rmtree(work, ignore_errors=True)


def walk_running(acts, log):
    """The same walk on a stack that already answers at the README's address. The
    administrator's sign-in comes from AIM_WALK_ADMIN_EMAIL and AIM_WALK_ADMIN_PASSWORD,
    and AIM_WALK_ADMIN_NEW_PASSWORD is the password a first sign-in has to choose."""
    url = _checked(acts)
    email, password = os.environ.get("AIM_WALK_ADMIN_EMAIL"), os.environ.get("AIM_WALK_ADMIN_PASSWORD")
    if not email or not password:
        raise WalkNotRun("--running-stack needs AIM_WALK_ADMIN_EMAIL and AIM_WALK_ADMIN_PASSWORD")
    if not _port_in_use(int(url.rsplit(":", 1)[1])):
        raise WalkNotRun(f"nothing answers at {url}")
    work = Path(tempfile.mkdtemp(prefix="aim-first-agent-walk-"))
    try:
        result = walk_on(url, email, password, os.environ.get("AIM_WALK_ADMIN_NEW_PASSWORD"), acts, work, log)
        result.pop("_started")
        result["stack"] = f"a stack already running at {url}, not started by this walk"
        return result
    finally:
        shutil.rmtree(work, ignore_errors=True)


def walk_on(url, email, password, new_password, acts, work, log):
    """Does every act in the README's order against the stack at url."""
    session = None
    try:
        started = time.monotonic()
        home = work / "home"
        home.mkdir()
        venv = work / "venv"
        _run([sys.executable, "-m", "venv", str(venv)], "creating a virtual environment", 300)
        _run([str(venv / "bin" / "pip"), "install", "--quiet", str(REPO_ROOT / "sdk" / "python") + "[rich]"],
             "installing the SDK built from this checkout", 900)
        env = dict(os.environ, HOME=str(home), PATH=str(venv / "bin") + os.pathsep + os.environ.get("PATH", ""),
                   BROWSER="true", NO_COLOR="1", PYTHONUNBUFFERED="1", VIRTUAL_ENV=str(venv))

        admin = Api(url)
        # The agent the README registers: the name its secure("...") call gives.
        named = [re.search(r"""\bsecure\(\s*["']([^"']+)["']""", a["text"]) for a in acts if a.get("shell") == "python"]
        agent_name = next((m.group(1) for m in named if m), None)
        done, refused, agent_status = [], None, None

        def trip(act, code=None):
            nonlocal agent_status
            if admin.token is None and admin.sign_in(email, password, new_password):
                done.append({"line": None, "step": "first-password-change", "request": "POST /api/v1/public/change-password",
                             "http": 200, "note": "the dashboard has the stack's first administrator choose a new password at "
                             "the first sign-in; the Quick start does not name it, so it is not counted as a trip"})
            if act["step"] == "sdk-download":
                status, archive = admin.call("GET", "/api/v1/sdk/download?sdk=python", raw=True)
                note = f"{len(archive or b'')} bytes; the walk signs in with the README's login command"
            elif act["step"] == "approve-device-code":
                status, _ = admin.call("POST", "/api/v1/oauth/device/approve", {"userCode": code})
                note = "done while the login command waited"
            elif act["step"] == "verify-agent":
                _, listed = admin.call("GET", "/api/v1/agents?limit=100")
                agent = next((a for a in (listed or {}).get("agents") or [] if a.get("name") == agent_name), None)
                if agent is None:
                    raise WalkFailed(f"no agent named {agent_name} is registered when the README has it verified")
                agent_status = agent.get("status")
                if agent_status != "pending":
                    done.append({"line": act["line"], "step": act["step"], "http": None,
                                 "note": f"not needed on this run: the server registered the agent {agent_status}"})
                    return
                status, _ = admin.call("POST", f"/api/v1/agents/{agent['id']}/verify")
                note = "the agent was pending"
            else:
                status, _ = admin.call("PUT", "/api/v1/admin/enforcement-settings", {"enforcementMode": "strict"})
                note = None
            if status not in (200, 204):
                raise WalkFailed(f"{act['request']} answered HTTP {status}")
            done.append({"line": act["line"], "step": act["step"], "http": status, "note": note})

        device_trip = next((a for a in acts if a["kind"] == "trip" and a["step"] == "approve-device-code"), None)
        approved = set()

        def approve(line):
            code = DEVICE_CODE.search(line)
            if code and code.group(1) not in approved and device_trip:
                approved.add(code.group(1))
                trip(device_trip, code.group(1))

        first = time.monotonic()
        for act in acts:
            if act["kind"] == "trip":
                if act["step"] != "approve-device-code":
                    trip(act)
                continue
            if act["on"] != "local stack":
                continue
            log(f"README line {act['line']}: {act['text'].splitlines()[0]}")
            if act["shell"] == "shell":
                _shell(act["text"], env, str(work), on_line=approve)
                continue
            if session is None:
                session = PythonSession(str(venv / "bin" / "python"), env)
            answer = session.enter(act["text"])
            if answer["raised"] == "ActionDeniedError":
                refused = {"line": act["line"], "seconds": round(time.monotonic() - first, 1), "message": answer["message"]}
                break
            if answer["raised"]:
                raise WalkFailed(f"README line {act['line']} raised {answer['raised']}: {answer['message']}")
        if refused is None:
            raise WalkFailed("the walk reached the end of the Quick start and no call was refused")
        if device_trip and not approved:
            raise WalkFailed("the login command printed no code to approve")
        return {
            "ran": True,
            "seconds": refused["seconds"],
            "refusedAtLine": refused["line"],
            "refusal": refused["message"],
            "sdk": "built from this checkout's sdk/python, installed before the clock started",
            "agentStatusAtRegistration": agent_status,
            "doneThroughTheApi": done,
            "_started": started,
        }
    finally:
        if session is not None:
            session.close()


def _commit():
    done = subprocess.run(["git", "-C", str(REPO_ROOT), "rev-parse", "HEAD"], capture_output=True, text=True)
    return done.stdout.strip() if done.returncode == 0 else None


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--check", action="store_true", help="compare the record with the README and write nothing")
    parser.add_argument("--no-walk", action="store_true", help="count the acts and write the record without a walk")
    parser.add_argument("--running-stack", action="store_true",
                        help="walk on the stack already answering at the README's address, starting none")
    parser.add_argument("--readme", type=Path, default=README)
    parser.add_argument("--record", type=Path, default=RECORD)
    args = parser.parse_args(argv)

    try:
        measured = measure(args.readme.read_text(encoding="utf-8"))
    except QuickStartUnreadable as err:
        print(f"first-agent-walk: {err}", file=sys.stderr)
        return 2
    previous = json.loads(args.record.read_text(encoding="utf-8")) if args.record.is_file() else {}

    if args.check:
        found = differences(previous, measured) if previous else [f"there is no record at {args.record}; {COMMAND}"]
        for line in found:
            print(f"first-agent-walk: {line}", file=sys.stderr)
        if not found:
            print(f"first-agent-walk: the record matches the README: {measured['typedCommands']} typed commands, "
                  f"{measured['tripsOutOfTerminal']} trips out of the terminal")
        return 1 if found else 0

    log = lambda message: print(f"first-agent-walk: {message}", file=sys.stderr, flush=True)
    if args.no_walk:
        result = {"ran": False, "reason": "walk not run: --no-walk"}
    else:
        try:
            result = (walk_running if args.running_stack else walk)(measured["acts"], log)
        except WalkNotRun as err:
            result = {"ran": False, "reason": f"walk not run: {err}"}
        except (WalkFailed, subprocess.TimeoutExpired) as err:
            # A failed walk measured nothing: the record is left as it was.
            print(f"first-agent-walk: walk failed: {err}", file=sys.stderr)
            return 1
    commit = _commit()
    if result["ran"]:
        result["commit"] = commit
        result["measuredAt"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    elif previous.get("walk", {}).get("ran") and previous.get("quickStartSha256") == measured["quickStartSha256"]:
        # The Quick start has not changed since the last walk: its seconds still describe this text.
        log(result["reason"] + "; keeping the seconds of the walk at " + str(previous["walk"].get("commit")))
        result = previous["walk"]

    record = {
        "schema": SCHEMA,
        "readme": "README.md",
        "section": "Quick start",
        "command": COMMAND,
        "commit": commit,
        "quickStartSha256": measured["quickStartSha256"],
        "typedCommands": measured["typedCommands"],
        "tripsOutOfTerminal": measured["tripsOutOfTerminal"],
        "seconds": result.get("seconds"),
        "commandsForTheHostedServiceOnly": measured["commandsForTheHostedServiceOnly"],
        "walk": result,
        "acts": measured["acts"],
    }
    args.record.write_text(json.dumps(record, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

    print(json.dumps({name: record[name] for name in ("commit", "typedCommands", "tripsOutOfTerminal", "seconds")}, indent=2))
    if not result["ran"]:
        print(result["reason"])
    print(f"written to {args.record}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
