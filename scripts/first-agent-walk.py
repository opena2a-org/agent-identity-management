#!/usr/bin/env python3
"""Walks the README's Quick start as written and records what it costs a reader.

    python3 scripts/first-agent-walk.py            count, walk where Docker runs, write the record
    python3 scripts/first-agent-walk.py --no-walk  count and write the record; start nothing
    python3 scripts/first-agent-walk.py --check    compare the record with the README; write nothing
    python3 scripts/first-agent-walk.py --running-stack
                                                   a rehearsal: do the acts on a stack already answering
                                                   at the README's address, signed in from
                                                   AIM_WALK_ADMIN_EMAIL and AIM_WALK_ADMIN_PASSWORD (and,
                                                   for an administrator who has not signed in yet, the
                                                   password to choose from AIM_WALK_ADMIN_NEW_PASSWORD);
                                                   start and stop no stack. It registers my-first-agent
                                                   there and sets the organization to strict mode. Its
                                                   time is printed and never written: the record it
                                                   writes says the walk was not run.

The record, docs/captures/first-agent-walk.json, holds three numbers and the
acts behind them:

  typedCommands        commands a person types: each command line of a shell
                       block and each top-level statement of a Python block in
                       the README's `## Quick start`. A command the section
                       also gives with `--url http://localhost...` is the
                       hosted service's form of it and is listed, not counted.
  commandsInSectionsTheQuickStartSendsTo
                       commands of a section of this repository that a step out
                       of the terminal links to for how it is done (today: the
                       dashboard's SDK download, which a self-hosted reader is
                       told to install instead of the first block). They are
                       counted from that section's text and are NOT in
                       typedCommands, and the walk does not type them: it
                       installs with the Quick start's own `pip install` line
                       and signs in with its `--url` line. The act says so in
                       `sendsTo`.
  tripsOutOfTerminal   times a person leaves the terminal: each sentence of the
                       section's prose (never its code or output blocks) that
                       names the dashboard or a browser.
  seconds              from the first command to the moment a call by the
                       registered agent is refused, on the quick start stack
                       (docker-compose.quickstart.yml with .env.quickstart) on
                       this machine. Only a run that started that stack itself
                       and did every act from the first writes it; every other
                       run writes null. An earlier walk's seconds are kept only
                       while the Quick start's text, the files the stack is
                       started from, this script and the SDK version are those
                       of that walk; when one changed, seconds goes back to
                       null and the reason names what changed.

Every act is read from the README's text; nothing here lists them by hand.
A step the README gives for the dashboard is done through the API the page
calls, and the record names it as a step a person does by hand today.

The walk needs a Docker daemon, ports 8080 and 3000 free (the README's own
addresses) and a package index for the SDK's dependencies. The SDK it walks
with is this checkout's: its wheel is built before the clock starts and nothing
is installed then, so the README's `pip install` line, run as written inside
the clock, is the install a reader waits for. Without Docker the record is
written with the counts and says the walk was not run.

Exit 0 written or in step, 1 the record and the README differ or the record
holds seconds no walk of this Quick start gave (--check) or the walk failed,
2 the README's Quick start could not be read.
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
SDK_VERSION_FILE = REPO_ROOT / "sdk" / "python" / "VERSION"
# What a walk's seconds depend on besides the Quick start's text: the files the
# stack is started from, and this script, which does the acts.
INPUT_FILES = ["docker-compose.quickstart.yml", ".env.quickstart", "scripts/quickstart.sh", "scripts/first-agent-walk.py"]
SCHEMA = "first-agent-walk/1"
COUNTS = ("typedCommands", "tripsOutOfTerminal", "commandsForTheHostedServiceOnly", "commandsInSectionsTheQuickStartSendsTo")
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
    """(sentence, link targets in it) for each sentence of one prose line. The
    targets are dropped from the sentence, so that a link to a page about the
    dashboard is not itself a step."""
    text = re.sub(r"\]\(([^)\s]*)\)", "]\x00\\1\x00", line)
    return [(re.sub(r"\x00[^\x00]*\x00", "", s).strip(), re.findall(r"\x00([^\x00]*)\x00", s))
            for s in re.split(r"(?<=[.!?])\s+", text) if s.strip()]


def _slug(heading):
    """The anchor GitHub gives a heading."""
    return re.sub(r"\s", "-", re.sub(r"[^\w\s-]", "", heading.lower()).strip())


def linked_section(target):
    """(line number, text) of the section a link in the Quick start names, for a
    link to a heading of a Markdown file of this repository; None for any other."""
    file, _, anchor = target.partition("#")
    path = (REPO_ROOT / file).resolve()
    if not file.endswith(".md") or not anchor or REPO_ROOT not in path.parents or not path.is_file():
        return None
    start = level = None
    fenced, found = False, []
    for number, line in enumerate(path.read_text(encoding="utf-8").split("\n"), 1):
        if re.match(r"^\s*```", line):
            fenced = not fenced
        heading = None if fenced else re.match(r"^(#{1,6})\s+(.*\S)\s*$", line)
        if start is None:
            if heading and _slug(heading.group(2)) == anchor:
                start, level = number, len(heading.group(1))
            continue
        if heading and len(heading.group(1)) <= level:
            break
        found.append((number, line))
    return found if start is not None else None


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
    acts = _acts_of(quick_start_lines(readme_text), "the Quick start")
    named = set()
    for act in acts:
        # A step that sends the reader to another section of this repository for
        # its commands: they are counted there from that section's text and named
        # in the record, because the walk types the Quick start's own lines only.
        # A section is counted at the first step that links to it.
        for target in act.pop("links", []) if act["kind"] == "trip" else []:
            there = None if target in named else linked_section(target)
            typed = [a for a in _acts_of(there, target) if a["kind"] == "command"] if there else []
            if typed:
                named.add(target)
                act["sendsTo"] = {"section": target, "commandsThere": len(typed), "typedByTheWalk": False}
                break

    shell = [a["text"] for a in acts if a.get("shell") == "shell"]
    for act in acts:
        if act["kind"] == "command":
            hosted = act["shell"] == "shell" and any(other.startswith(act["text"] + LOCAL_URL) for other in shell)
            act["on"] = "hosted service" if hosted else "local stack"
    return acts


def _acts_of(numbered_lines, where):
    """The commands and trips of some lines of a page, in their order."""
    acts, fence, body = [], None, []
    for number, line in numbered_lines:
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
        for sentence, links in _sentences(line):
            if OUT_OF_TERMINAL.search(sentence):
                step = next(((name, request) for name, words, request in BROWSER_STEPS if words.search(sentence)), None)
                acts.append({
                    "kind": "trip",
                    "line": number,
                    "text": sentence,
                    "step": step[0] if step else None,
                    "request": step[1] if step else None,
                    "byHandToday": True,
                    "links": links,
                })
    if fence is not None:
        raise QuickStartUnreadable(f"{where} ends inside a code block")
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
        "commandsInSectionsTheQuickStartSendsTo": sum(a["sendsTo"]["commandsThere"] for a in acts if a.get("sendsTo")),
        "acts": acts,
    }


def differences(record, measured):
    """What the record says that the README's text no longer does; empty when in step."""
    again = f"measure it again: {COMMAND}"
    found = []
    for name in COUNTS:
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


# --- what a record may say ------------------------------------------------------

def walk_inputs(readme_text):
    """What a walk's seconds describe: the Quick start's text, the files the stack
    is started from with this script, and the SDK version the walk installs."""
    section = "\n".join(line for _, line in quick_start_lines(readme_text))
    sent_to = [a["sendsTo"]["section"] for a in read_acts(readme_text) if a.get("sendsTo")]
    return {
        "quickStartSha256": hashlib.sha256(section.encode("utf-8")).hexdigest(),
        "sectionsSentTo": {target: hashlib.sha256("\n".join(line for _, line in linked_section(target)).encode("utf-8")).hexdigest()
                           for target in sent_to},
        "files": {name: hashlib.sha256((REPO_ROOT / name).read_bytes()).hexdigest() for name in INPUT_FILES},
        "sdkVersion": SDK_VERSION_FILE.read_text(encoding="utf-8").strip(),
    }


def changed_inputs(then, now):
    """The names of what changed between a walk's inputs and the ones given; empty when none did."""
    then = then or {}
    changed = []
    if then.get("quickStartSha256") != now["quickStartSha256"]:
        changed.append("the Quick start's text")
    if (then.get("sectionsSentTo") or {}) != now["sectionsSentTo"]:
        changed.append("a section the Quick start sends its reader to (" + ", ".join(
            sorted(set(then.get("sectionsSentTo") or {}) | set(now["sectionsSentTo"]))) + ")")
    files = then.get("files") or {}
    changed += [name for name, digest in now["files"].items() if files.get(name) != digest]
    if then.get("sdkVersion") != now["sdkVersion"]:
        changed.append(f"the SDK version ({then.get('sdkVersion')} then, {now['sdkVersion']} now)")
    return changed


def not_run(reason):
    """The walk's part of a record when no walk gave a time."""
    return {"ran": False, "reason": reason if reason.startswith("walk not run") else f"walk not run: {reason}"}


def _timed(walk):
    """True for the one kind of run whose seconds are recorded: it started the
    stack itself and did every act from the first."""
    return walk.get("ran") is True and walk.get("startedTheStack") is True and walk.get("fromTheFirstStep") is True


def record_of(measured, walk, commit):
    """The record. Every record is made here, and seconds come only from a walk
    that started the stack itself and went from the first step."""
    if not _timed(walk):
        walk = {name: value for name, value in walk.items() if "econds" not in name}
        walk["ran"] = False
        walk.setdefault("reason", "walk not run: this run did not start the stack and walk from the first step")
    return {
        "schema": SCHEMA,
        "readme": "README.md",
        "section": "Quick start",
        "command": COMMAND,
        "commit": commit,
        "quickStartSha256": measured["quickStartSha256"],
        "typedCommands": measured["typedCommands"],
        "tripsOutOfTerminal": measured["tripsOutOfTerminal"],
        "seconds": walk["seconds"] if walk["ran"] else None,
        "commandsForTheHostedServiceOnly": measured["commandsForTheHostedServiceOnly"],
        "commandsInSectionsTheQuickStartSendsTo": measured["commandsInSectionsTheQuickStartSendsTo"],
        "walk": walk,
        "acts": measured["acts"],
    }


def faults(record, inputs):
    """What a record says of seconds that it may not; empty for a record that may stand."""
    again = f"measure it again: {COMMAND}"
    walk = record.get("walk") or {}
    timed = [name for name in ("seconds",) if record.get(name) is not None]
    timed += [f"walk.{name}" for name, value in walk.items() if "econds" in name and value is not None]
    if not _timed(walk):
        found = []
        if timed:
            found.append(f"the record holds {', '.join(timed)} and no walk that started the stack itself and went from "
                         f"the first step; {again}")
        if walk.get("ran") is not False or not str(walk.get("reason", "")).startswith("walk not run"):
            found.append("a record with no such walk says `ran: false` and a reason that starts with `walk not run`; "
                         + again)
        return found
    seconds = walk.get("seconds")
    if isinstance(seconds, bool) or not isinstance(seconds, (int, float)) or seconds <= 0 or record.get("seconds") != seconds:
        return [f"the record's seconds ({record.get('seconds')}) are not the walk's ({seconds}); {again}"]
    changed = changed_inputs(walk.get("inputs"), inputs)
    if changed:
        return [f"the record's seconds are of a walk made before these changed: {', '.join(changed)}; {again}"]
    return []


def write_record(path, record, inputs):
    found = faults(record, inputs)
    if found:
        raise ValueError("a record that may not be written: " + "; ".join(found))
    path.write_text(json.dumps(record, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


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


def docker_missing():
    """Why no stack can be started here; None where a Docker daemon answers."""
    if not shutil.which("docker"):
        return "no docker command is on this machine"
    try:
        answered = subprocess.run(["docker", "info"], capture_output=True, timeout=60).returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        answered = False
    return None if answered else "no Docker daemon answers on this machine"


def _checked(acts):
    unknown = [a["text"] for a in acts if a["kind"] == "trip" and not a["step"]]
    if unknown:
        raise WalkNotRun(f"the README gives a step out of the terminal this walk has no API call for: {unknown}")
    return _local_url(acts)


def walk(acts, log):
    """Starts the quick start stack, does every act in the README's order, and
    returns the walk's part of the record. Raises WalkNotRun or WalkFailed."""
    missing = docker_missing()
    if missing:
        raise WalkNotRun(missing)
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
        try:
            _run(compose + ["up", "-d", "--wait"], "starting the quick start stack", 900)
        except (WalkFailed, subprocess.TimeoutExpired) as err:
            # No stack, so no act was done and nothing was timed: a walk not run, with its reason.
            raise WalkNotRun("the quick start stack did not start on this machine: "
                             + " ".join(str(err).split())[:300]) from err
        result = walk_on(url, email, password, secrets.token_urlsafe(21) + "Aa1!", acts, work, log)
        # Only here: this run started the stack, and walk_on did every act from the first.
        result.update(ran=True, startedTheStack=True, fromTheFirstStep=True)
        result["stack"] = "docker-compose.quickstart.yml with .env.quickstart, images as the file names them"
        result["stackStartSeconds"] = round(result.pop("_started") - started, 1)
        return result
    finally:
        _stop_stack(compose)
        shutil.rmtree(work, ignore_errors=True)


def _stop_stack(compose):
    """Takes down the stack this run started, by its own project name, with its volumes."""
    subprocess.run(compose + ["down", "-v", "--remove-orphans"], capture_output=True, timeout=300)


def walk_running(acts, log):
    """A rehearsal: the same acts on a stack that already answers at the README's
    address. It is not a walk from the first step, so main() prints its time and
    records none. The administrator's sign-in comes from AIM_WALK_ADMIN_EMAIL and
    AIM_WALK_ADMIN_PASSWORD, and AIM_WALK_ADMIN_NEW_PASSWORD is the password a
    first sign-in has to choose."""
    url = _checked(acts)
    email, password = os.environ.get("AIM_WALK_ADMIN_EMAIL"), os.environ.get("AIM_WALK_ADMIN_PASSWORD")
    if not email or not password:
        raise WalkNotRun("--running-stack needs AIM_WALK_ADMIN_EMAIL and AIM_WALK_ADMIN_PASSWORD")
    if not _port_in_use(int(url.rsplit(":", 1)[1])):
        raise WalkNotRun(f"nothing answers at {url}")
    work = Path(tempfile.mkdtemp(prefix="aim-first-agent-walk-"))
    try:
        result = walk_on(url, email, password, os.environ.get("AIM_WALK_ADMIN_NEW_PASSWORD"), acts, work, log)
        result.pop("_started", None)
        result["stack"] = f"a stack already running at {url}, not started by this run"
        return result
    finally:
        shutil.rmtree(work, ignore_errors=True)


def walk_on(url, email, password, new_password, acts, work, log):
    """Does every act in the README's order against the stack at url, and returns
    what happened with the seconds from the first act to the refusal. Whether
    those seconds are a measurement is the caller's to say: walk() alone does."""
    session = None
    try:
        started = time.monotonic()
        home = work / "home"
        home.mkdir()
        venv = work / "venv"
        _run([sys.executable, "-m", "venv", str(venv)], "creating a virtual environment", 300)
        # The checkout's SDK is built here and installed by no one: the README's own
        # `pip install` line finds the wheel and installs it inside the clock.
        wheels = work / "wheels"
        _run([str(venv / "bin" / "pip"), "wheel", "--quiet", "--no-deps", "--wheel-dir", str(wheels),
              str(REPO_ROOT / "sdk" / "python")], "building the SDK's wheel from this checkout", 900)
        env = dict(os.environ, HOME=str(home), PATH=str(venv / "bin") + os.pathsep + os.environ.get("PATH", ""),
                   BROWSER="true", NO_COLOR="1", PYTHONUNBUFFERED="1", VIRTUAL_ENV=str(venv),
                   PIP_FIND_LINKS=str(wheels), PIP_DISABLE_PIP_VERSION_CHECK="1")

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
                _the_checkouts_sdk(str(venv / "bin" / "python"), env)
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
            "seconds": refused["seconds"],
            "refusedAtLine": refused["line"],
            "refusal": refused["message"],
            "sdk": "this checkout's sdk/python: its wheel was built before the clock started, and the README's "
                   "`pip install` line installed it inside the clock, its dependencies from the package index",
            "agentStatusAtRegistration": agent_status,
            "doneThroughTheApi": done,
            "_started": started,
        }
    finally:
        if session is not None:
            session.close()


def _the_checkouts_sdk(python, env):
    """Fails the walk when the README's install line put another aim_sdk in the
    session than this checkout's: the seconds would be of another SDK."""
    found = subprocess.run([python, "-c", "import aim_sdk, os; print(os.path.dirname(aim_sdk.__file__))"],
                           capture_output=True, text=True, env=env, timeout=120)
    if found.returncode != 0:
        raise WalkFailed(f"the README's install line left no aim_sdk to import: {found.stderr.strip()[-400:]}")
    installed, source = Path(found.stdout.strip()), REPO_ROOT / "sdk" / "python" / "aim_sdk"
    for file in sorted(source.rglob("*.py")):
        other = installed / file.relative_to(source)
        if not other.is_file() or other.read_bytes() != file.read_bytes():
            raise WalkFailed(f"the README's install line installed another aim-sdk than this checkout's "
                             f"({file.relative_to(source)} differs), so the walk would time another SDK")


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
        readme_text = args.readme.read_text(encoding="utf-8")
        measured = measure(readme_text)
    except QuickStartUnreadable as err:
        print(f"first-agent-walk: {err}", file=sys.stderr)
        return 2
    inputs = walk_inputs(readme_text)
    previous = json.loads(args.record.read_text(encoding="utf-8")) if args.record.is_file() else {}

    if args.check:
        found = (differences(previous, measured) + faults(previous, inputs)) if previous else [
            f"there is no record at {args.record}; {COMMAND}"]
        for line in found:
            print(f"first-agent-walk: {line}", file=sys.stderr)
        if not found:
            print(f"first-agent-walk: the record matches the README: {measured['typedCommands']} typed commands, "
                  f"{measured['tripsOutOfTerminal']} trips out of the terminal")
        return 1 if found else 0

    log = lambda message: print(f"first-agent-walk: {message}", file=sys.stderr, flush=True)
    commit = _commit()
    try:
        if args.no_walk:
            result = not_run("--no-walk")
        elif args.running_stack:
            rehearsal = walk_running(measured["acts"], log)
            # Said on the screen and written nowhere: the stack was already up.
            print(f"{rehearsal['seconds']} seconds from the first command to the refused call on {rehearsal['stack']}: "
                  "not a walk from the first step, and not recorded")
            result = not_run("walk not run from the first step: --running-stack did the acts on a stack that was "
                             "already up, and the time of such a run is not recorded")
        else:
            result = walk(measured["acts"], log)
            result.update(commit=commit, measuredAt=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), inputs=inputs)
    except WalkNotRun as err:
        result = not_run(str(err))
    except (WalkFailed, subprocess.TimeoutExpired) as err:
        # A failed walk measured nothing: the record is left as it was.
        print(f"first-agent-walk: walk failed: {err}", file=sys.stderr)
        return 1

    earlier = previous.get("walk") or {}
    if not result["ran"] and _timed(earlier):
        changed = changed_inputs(earlier.get("inputs"), inputs)
        if not changed and not faults(previous, inputs):
            # Nothing the seconds depend on changed since the last walk: they still describe this Quick start.
            log(result["reason"] + "; keeping the seconds of the walk at " + str(earlier.get("commit")))
            result = earlier
        else:
            result["reason"] += (f"; the seconds of the walk at {earlier.get('commit')} were dropped, because these "
                                 f"changed after it: {', '.join(changed) or 'the record itself'}")

    record = record_of(measured, result, commit)
    write_record(args.record, record, inputs)

    print(json.dumps({name: record[name] for name in ("commit", "typedCommands", "tripsOutOfTerminal", "seconds")}, indent=2))
    if not record["walk"]["ran"]:
        print(record["walk"]["reason"])
    print(f"written to {args.record}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
