#!/usr/bin/env python3
"""Walks an onboarding page as written, from an empty folder, and prints what it costs its reader.

    python3 scripts/onboarding-walk/walk.py README.md           walk, print the table, write the record
    python3 scripts/onboarding-walk/walk.py README.md --count   count from the text; run and write nothing
    python3 scripts/onboarding-walk/walk.py README.md --check   compare the record with the page; run nothing

The page is an argument and no step of any page is in this file. What the text
of a page cannot say for itself is in pages/<name>.json: the routes a reader can
take through it, who does a step, what is copied or chosen there, and the
stand-in for a step a program may not or cannot do. A page with no such file is
walked from its top, each line as written, with no stand-in.

What counts
  act      a command typed (each line of a shell block, each top-level statement
           of a Python block, and the `python` that opens the session), a value
           copied from one place to another, a choice made
  trip     leaving the terminal: steps in a dashboard, a browser or an email with
           no command between them are one trip, and so is a command that opens a
           browser
  people   the roles the steps need; one person can hold several
  seconds  the wall time of each step. A stand-in takes a program's time, not a
           person's, and its seconds are also given apart

A walk stops where the server lists an agent that is verified and bound to a
policy (stand_ins.py goal), or at the first step it cannot do. A step is done
when its command exits 0 and prints what the page says it prints. A step that
only a stand-in did is marked so and is never counted as done.
"""

import argparse
import ast
import datetime
import json
import os
import platform
import re
import select
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[1]
SCHEMA = "onboarding-walk/1"
SHELL = {"bash", "sh", "shell", "zsh", "console"}
OUTPUT = {"", "text", "output"}
FENCE = re.compile(r"^\s*```\s*([\w+-]*)\s*$")
HEADING = re.compile(r"^(#{1,6})\s+(.*\S)\s*$")
AWAY = re.compile(r"\b(dashboard|browser|e-?mails?|inbox|web console|portal)\b", re.IGNORECASE)
BY_HAND = re.compile(r"^\s*\d+\.\s+(.*\*\*(?:open|click|sign in|log in|visit|go to|select|choose)\*\*.*)$", re.IGNORECASE)
PLACEHOLDER = re.compile(r"<[a-z][a-z0-9_ -]*>|\byour[-_][a-z0-9_-]+", re.IGNORECASE)
SECRET_NAME = re.compile(r"PASSWORD|TOKEN|SECRET|KEY|CODE")
COLOUR = re.compile(r"\x1b\[[0-9;]*m")
JWT = re.compile(r"eyJ[\w-]+\.[\w-]+\.[\w-]+")
# What pages/<name>.json may say of one step.
NOTE_FIELDS = {"text", "nth", "on", "role", "copies", "choices", "trip", "why", "skip", "follow", "notRun", "needs",
               "mayDiffer", "gives", "capture", "standIn", "undo"}

GIVEN = [
    "a new, empty home folder and an empty working folder in it",
    "a new Python virtual environment, first on PATH, so that `pip` and `python` are commands",
    "AIM_KEY_STORE=file and a null keyring, so that the walk writes nothing to this machine's own key store",
    "BROWSER set to a program that notes the address it is given and opens nothing",
]


class PageUnusable(Exception):
    pass


# --- reading a page -------------------------------------------------------------

def slug(heading):
    """The anchor GitHub gives a heading."""
    return re.sub(r"\s", "-", re.sub(r"[^\w\s-]", "", heading.lower()).strip(" "))


def section(text, anchor, file):
    """(line number, text) of each line under the heading with this anchor; of the whole page for none."""
    lines = list(enumerate(text.split("\n"), 1))
    if not anchor:
        return lines
    found, level, fenced = [], None, False
    for number, line in lines:
        if FENCE.match(line):
            fenced = not fenced
        heading = None if fenced else HEADING.match(line)
        if heading and level is not None and len(heading.group(1)) <= level:
            break
        if level is not None:
            found.append((number, line))
        elif heading and slug(heading.group(2)).strip("-") == anchor.strip("-"):
            level = len(heading.group(1))
    if level is None:
        raise PageUnusable(f"{file} has no section #{anchor}")
    return found


def shell_commands(body):
    held, first = "", None
    for number, line in body:
        stripped = line.strip()
        if not held and (not stripped or stripped.startswith("#")):
            continue
        first = first or number
        if stripped.endswith("\\"):
            held += stripped[:-1].rstrip() + " "
            continue
        yield first, (held + re.split(r"\s+#\s", stripped, maxsplit=1)[0]).strip()
        held, first = "", None


def python_statements(body, file):
    source = [line for _, line in body]
    try:
        tree = ast.parse("\n".join(source))
    except SyntaxError as err:
        raise PageUnusable(f"{file}:{body[0][0]}: the Python block does not parse: {err}") from err
    for node in tree.body:
        first = min([node.lineno] + [d.lineno for d in getattr(node, "decorator_list", [])])
        yield body[first - 1][0], "\n".join(source[first - 1:node.end_lineno])


def sentences(line):
    """The sentences of a prose line, link targets dropped."""
    return [s.strip() for s in re.split(r"(?<=[.!?])\s+(?=[^a-z])", re.sub(r"\]\([^)]*\)", "]", line)) if s.strip()]


def read_items(text, anchor, file, session):
    """The steps a section gives, in its order: commands, and lines that send the reader away."""
    items, fence, body = [], None, []
    awaiting = None
    for number, line in section(text, anchor, file):
        opened = FENCE.match(line)
        if opened and fence is None:
            fence, body = opened.group(1).lower(), []
        elif opened:
            if fence in SHELL and body:
                found = [("shell", n, t) for n, t in shell_commands(body)]
            elif fence == "python" and body:
                found = [("python", n, t) for n, t in python_statements(body, file)]
                if found and not session["open"]:
                    session["open"] = True
                    items.append({"kind": "command", "in": "shell", "file": file, "line": found[0][1], "text": "python",
                                  "implied": "the page asks for a Python session"})
            else:
                found = []
                if fence in OUTPUT and awaiting is not None:
                    awaiting["expected"] = [entry.rstrip() for _, entry in body if entry.strip()]
                    awaiting["expectedLines"] = [n for n, entry in body if entry.strip()]
                    awaiting = None
            for where, n, t in found:
                items.append({"kind": "command", "in": where, "file": file, "line": n, "text": t})
                awaiting = items[-1]
            fence = None
        elif fence is not None:
            body.append((number, line))
        elif not HEADING.match(line):
            by_hand = BY_HAND.match(line)
            for sentence in [by_hand.group(1).strip()] if by_hand else sentences(line):
                if by_hand or AWAY.search(re.sub(r"`[^`]*`", "", sentence)):
                    items.append({"kind": "away", "file": file, "line": number, "text": sentence})
    if fence is not None:
        raise PageUnusable(f"{file} ends inside a code block")
    return items


def load_plan(page, plans=HERE / "pages"):
    for path in sorted(Path(plans).glob("*.json")):
        plan = json.loads(path.read_text(encoding="utf-8"))
        if plan["page"] == page:
            unknown = {field for note in plan["steps"] for field in note} - NOTE_FIELDS
            if unknown:
                raise PageUnusable(f"{path.name} says {sorted(unknown)} of a step, which the walk does not know")
            return plan
    return {"page": page, "routes": [{"name": "as written", "read": [page]}], "steps": []}


def read_route(plan, route, base=REPO_ROOT):
    """(steps of the route, lines of the page the route passes over and why)."""
    steps, passed, session, seen = [], [], {"open": False}, {}

    def add(target):
        file, _, anchor = target.partition("#")
        path = Path(base) / file
        if not path.is_file():
            raise PageUnusable(f"{file} is not in the repository")
        for item in read_items(path.read_text(encoding="utf-8"), anchor, file, session):
            nth = seen[item["text"]] = seen.get(item["text"], 0) + 1
            note = next((n for n in plan["steps"] if n["text"] == item["text"] and n.get("nth", nth) == nth
                         and route["name"] in n.get("on", [route["name"]])), {})
            if note.get("skip") or note.get("trip") is False and item["kind"] == "away":
                passed.append({"file": item["file"], "line": item["line"], "text": item["text"], "why": note.get("why") or note["skip"]})
            else:
                item.update({k: v for k, v in note.items() if k not in ("text", "nth", "on", "follow")})
                for placeholder in PLACEHOLDER.findall(item["text"]) if item["kind"] == "command" else []:
                    item["copies"] = item.get("copies", []) + [placeholder]
                steps.append(item)
            if note.get("follow"):
                add(note["follow"])

    for target in route["read"]:
        add(target)
    return steps, passed


# --- counting ---------------------------------------------------------------------

def count(steps, entries=None, choices=()):
    """The acts, trips and people of these steps; entries are what a walk of them recorded."""
    copies = [c for s in steps for c in s.get("copies", [])]
    chosen = list(choices) + [c for s in steps for c in s.get("choices", [])]
    trips, away = 0, False
    for index, step in enumerate(steps):
        opened = bool(entries and index < len(entries) and entries[index].get("openedBrowser"))
        if step["kind"] == "away":
            trips += 0 if away else 1
        elif step.get("trip") or opened:
            trips += 1
        away = step["kind"] == "away"
    commands = sum(1 for s in steps if s["kind"] == "command")
    return {"acts": commands + len(copies) + len(chosen), "commands": commands, "copies": len(copies), "choices": len(chosen),
            "trips": trips, "people": sorted({s.get("role", "developer") for s in steps})}


def output_read(step, lines):
    """What the page says this step prints, looked for in these printed lines: (the page's lines that fail the step,
    those the page itself lets differ, the places of the printed lines the judgement of the step reads). A line of
    the page is given as (its line number in the page's file, its text)."""
    squeezed = [" ".join(line.split()) for line in lines]
    fails, differs, read, at = [], [], [], 0
    for number, line in zip(step["expectedLines"], step["expected"]) if step.get("expected") else []:
        wanted = " ".join(line.split())
        if wanted in ("...", "…"):
            continue
        found = next((i for i in range(at, len(squeezed)) if wanted in squeezed[i]), None)
        if found is not None:
            at = found
            read.append(found)
        elif any(wanted.startswith(" ".join(start.split())) for start in step.get("mayDiffer", {})):
            differs.append((number, wanted))
            read += [i for i, other in enumerate(squeezed) if other.split()[:1] == wanted.split()[:1]][:1]  # nearest reads it
        else:
            fails.append((number, wanted))
    return fails, differs, read


def missing_output(step, printed):
    """The lines the page says this step prints and it did not, each with its line number on the page: (those that
    fail it, those the page itself lets differ)."""
    return output_read(step, printed.split("\n"))[:2]


def written_down(step, printed, most=15):
    """What is kept of what a step printed: every line its judgement reads and its last lines, `...` where lines are
    left out. Judged again, what is kept gives what all of it gave."""
    lines = [line.rstrip() for line in printed.split("\n") if line.strip()]
    keep = sorted(set(output_read(step, lines)[2]) | set(range(max(0, len(lines) - most), len(lines))))
    kept = []
    for before, place in zip([-1] + keep, keep):
        kept += ([] if place == before + 1 else ["..."]) + [lines[place]]
    return "\n".join(kept)


def judge(step, entry):
    """(result, reason) of one step from what was recorded: done, stand-in or failed."""
    tried, stood_in = entry.get("asWritten"), entry.get("standIn")
    if tried is None:
        reason = step.get("notRun") or "a step outside the terminal: no program does it as the page gives it"
    elif tried.get("timedOut"):
        reason = f"did not end within {tried['timedOut']} s; last printed: {last_line(tried['printed']) or 'nothing'}"
    elif tried["exit"] != 0:
        reason = f"exit {tried['exit']}: {last_line(tried['printed']) or 'nothing printed'}"
    else:
        fails, _ = missing_output(step, tried["printed"])
        if not fails:
            return "done", None
        reason = "did not print what " + " | ".join(f"{step['file']}:{number} says it prints: {line}" for number, line in fails)
    if stood_in and stood_in["ok"]:
        return "stand-in", reason
    if stood_in:
        reason += f"; its stand-in failed too: {stood_in['detail']}"
    return "failed", reason


def last_line(text):
    lines = [line.strip() for line in text.split("\n") if line.strip()]
    return lines[-1] if lines else ""


def tally(steps, entries, choices=(), goal=None):
    """Everything the table and the record say of a walk, from its recorded entries alone."""
    walked = steps[:len(entries)]
    rows, findings = [], []
    for step, entry in zip(walked, entries):
        result, reason = judge(step, entry)
        rows.append({"file": step["file"], "line": step["line"], "text": step["text"], "kind": step["kind"],
                     "role": step.get("role", "developer"), "result": result, "seconds": entry["seconds"], "reason": reason,
                     "standIn": (entry.get("standIn") or {}).get("detail") if result == "stand-in" else None})
        tried = entry.get("asWritten")
        if tried and reason and not step.get("needs"):
            findings.append({"file": step["file"], "line": step["line"], "what": f"`{step['text']}`: {reason}"})
        for number, line in missing_output(step, tried["printed"])[1] if tried and tried["exit"] == 0 else []:
            why = next(w for start, w in step["mayDiffer"].items() if line.startswith(" ".join(start.split())))
            findings.append({"file": step["file"], "line": number, "what": f"the page shows `{line}`, this walk printed "
                             f"`{nearest(line, tried['printed'])}` ({why})"})
    result = count(walked, entries, choices)
    result.update({
        "stepsDone": sum(r["result"] == "done" for r in rows),
        "stepsByStandIn": sum(r["result"] == "stand-in" for r in rows),
        "stepsFailed": sum(r["result"] == "failed" for r in rows),
        "seconds": round(sum(e["seconds"] for e in entries), 1),
        "secondsInStandIns": round(sum((e.get("standIn") or {}).get("seconds", 0) for e in entries), 1),
        "reached": bool(goal),
        "goal": goal,
        "firstStepNotDoneAsWritten": next((f"{r['file']}:{r['line']} {r['text']}" for r in rows if r["result"] != "done"), None),
        "stoppedAt": f"{rows[-1]['file']}:{rows[-1]['line']}" if rows else None,
        "rows": rows,
        "findings": findings,
    })
    return result


def nearest(line, printed):
    """The printed line that opens with the same word as the page's."""
    word = line.split()[0]
    return next((" ".join(p.split()) for p in printed.split("\n") if p.split()[:1] == [word]), "no such line")


def signature(steps):
    return [[s["kind"], s["text"], s.get("expected")] for s in steps]


def differences(record, plan, base=REPO_ROOT):
    """What the page says now that the record was not measured on; empty when they agree."""
    again = f"walk it again: {record['command']}"
    found = []
    if [r["name"] for r in record["routes"]] != [r["name"] for r in plan["routes"]]:
        found.append(f"the record's routes are not the page's; {again}")
    for route, kept in zip(plan["routes"], record["routes"]):
        steps, _ = read_route(plan, route, base)
        now, then = signature(steps), signature(kept["steps"])
        if now != then:
            new = [f"{s['file']}:{s['line']} {s['text']}" for s, sig in zip(steps, now) if sig not in then]
            gone = [sig[1] for sig in then if sig not in now]
            found.append(f"route {route['name']}: new or changed on the page: {new}; no longer there: {gone}; {again}")
        whole = count(steps, None, route.get("choices", []))
        if whole != kept["wholeRoute"]:
            found.append(f"route {route['name']}: the page now gives {whole['acts']} acts and {whole['trips']} trips, "
                         f"the record says {kept['wholeRoute']['acts']} and {kept['wholeRoute']['trips']}; {again}")
    return found


# --- walking ------------------------------------------------------------------------

PYTHON_SESSION = r'''
import json, sys, traceback
names = {"__name__": "__main__"}
for line in sys.stdin:
    asked, code = json.loads(line), 0
    try:
        exec(compile(asked["text"] + "\n", "<page>", "single"), names)
    except BaseException:
        traceback.print_exc()
        code = 1
    sys.stderr.flush()
    print("\n" + asked["marker"], code, flush=True)
'''


class Session:
    """One shell or one Python session, kept as a reader keeps it: a `cd` or a name holds for the lines after it."""

    def __init__(self, argv, env, cwd):
        self.python = len(argv) > 1
        self.proc = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                     env=env, cwd=cwd, start_new_session=True)

    def enter(self, text, timeout):
        """{exit, printed} of one line typed; timedOut as well when it did not end."""
        marker = "walk-" + uuid.uuid4().hex
        if self.python:
            typed = json.dumps({"text": text, "marker": marker}) + "\n"
        else:
            typed = f"{{ {text}\n}} </dev/null\nprintf '\\n{marker} %s\\n' $?\n"
        printed, end = b"", time.monotonic() + timeout
        try:
            self.proc.stdin.write(typed.encode())
            self.proc.stdin.flush()
        except BrokenPipeError:
            return {"exit": 1, "printed": "the session has ended"}
        done = re.compile(rb"\n?" + marker.encode() + rb" (\d+)\n")
        while not done.search(printed):
            ready, _, _ = select.select([self.proc.stdout], [], [], max(0, end - time.monotonic()))
            chunk = os.read(self.proc.stdout.fileno(), 65536) if ready else b""
            if not chunk:
                self.close(force=True)
                answer = {"exit": 1, "printed": printed.decode("utf-8", "replace")}
                return answer if ready else {**answer, "timedOut": timeout}
            printed += chunk
        return {"exit": int(done.search(printed).group(1)),
                "printed": COLOUR.sub("", done.sub(b"", printed).decode("utf-8", "replace"))}

    def close(self, force=False):
        try:
            self.proc.stdin.close()
        except OSError:
            pass
        try:
            self.proc.wait(timeout=0 if force else 5)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(self.proc.pid, signal.SIGKILL)  # the session's own group, started above
            except (ProcessLookupError, PermissionError):
                pass  # it was ending by itself: macOS refuses a signal to a group whose processes have all ended
            self.proc.wait()


class Walk:
    def __init__(self, timeout, python=sys.executable, pip=True, prepare=(), build=None):
        self.timeout, self.build = timeout, build
        self.work = Path(tempfile.mkdtemp(prefix="onboarding-walk-")).resolve()
        self.home, self.folder, self.state = self.work / "home", self.work / "home" / "walk", self.work / "state"
        self.folder.mkdir(parents=True)
        self.state.mkdir(mode=0o700)
        self.given, self.undo = {}, []
        self.browser_log = self.state / "browser.log"
        browser = self.state / "browser"
        browser.write_text(f"#!/bin/sh\nprintf '%s\\n' \"$1\" >> '{self.browser_log}'\n")
        browser.chmod(0o755)
        # What the walk hands on is named here: no other variable of the caller reaches the page's commands.
        keep = ("LANG", "LC_ALL", "TMPDIR", "USER", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy")
        self.env = {name: os.environ[name] for name in keep if name in os.environ}
        self.env.update({"HOME": str(self.home), "PATH": f"{self.state / 'venv' / 'bin'}:{os.environ['PATH']}",
                         "BROWSER": str(browser), "AIM_KEY_STORE": "file",
                         "PYTHON_KEYRING_BACKEND": "keyring.backends.null.Keyring", "PYTHONIOENCODING": "utf-8"})
        # Before any clock starts: what the stand-ins build, beside the reader's Python environment.
        self.not_ready = []
        building = threading.Thread(target=lambda: self.not_ready.extend(
            a["detail"] for a in map(self.helper, prepare) if not a["ok"]))
        building.start()
        try:
            subprocess.run([python, "-m", "venv", *([] if pip else ["--without-pip"]), str(self.state / "venv")],
                           check=True, capture_output=True)
        finally:
            building.join()
        self.shell = Session(["bash"], self.env, self.folder)
        self.python = None

    def named(self, text):
        """What was printed with no secret given or captured and no path of this machine in it."""
        for name, value in self.given.items():
            if SECRET_NAME.search(name):
                text = text.replace(value, "***")
        text = JWT.sub("***", text)
        for path, name in ((self.work, "<walk>"), (REPO_ROOT, "<repository>"), (Path.home(), "~")):
            text = text.replace(str(path), name).replace(re.sub(r"^/private", "", str(path)), name)
        return text

    def clean(self, text):
        """What may be written down of what a stand-in said: named, and its end only."""
        return written_down({}, self.named(text))

    def helper(self, argv):
        """One stand-in's answer."""
        env = {**self.env, "PATH": os.environ["PATH"], "WALK_STATE": str(self.state), "WALK_BUILD": str(self.build or self.state),
               **{k: os.environ[k] for k in ("GOCACHE", "GOMODCACHE", "GOPATH", "GOFLAGS") if k in os.environ},
               **{f"WALK_{k}": v for k, v in self.given.items()}}
        if argv[-1] == "build":  # the build is this machine's, not the reader's: it uses the caller's Go cache
            env["HOME"] = os.environ["HOME"]
        done = subprocess.run([sys.executable, str(HERE / argv[0])] + argv[1:], env=env, capture_output=True, text=True,
                              timeout=self.timeout)
        try:
            answer = json.loads(done.stdout.strip().split("\n")[-1])
        except ValueError:
            return {"ok": False, "detail": self.clean(f"the stand-in ended with exit {done.returncode}: {last_line(done.stderr)}")}
        self.given.update(answer.pop("gives", {}))
        return {**answer, "detail": self.clean(answer["detail"])}

    def type(self, step, text):
        if step.get("in") == "python":
            return self.python.enter(text, self.timeout) if self.python else {"exit": 1, "printed": "no Python session is open"}
        if step.get("implied"):
            folder = self.shell.enter("pwd", 10)["printed"].strip()
            self.python = Session([str(self.state / "venv" / "bin" / "python"), "-uc", PYTHON_SESSION], self.env, folder)
            return self.python.enter("pass", self.timeout)
        return self.shell.enter(text, self.timeout)

    def step(self, step):
        """Does one step: as written where that is allowed, then by its stand-in where that failed."""
        opened = self.browser_log.read_text() if self.browser_log.exists() else ""
        began, entry = time.monotonic(), {}
        if step["kind"] == "command" and not step.get("notRun"):
            tried = self.type(step, step["text"])
            for name, pattern in step.get("capture", {}).items():
                found = re.search(pattern, tried["printed"])
                if found:
                    self.given[name] = found.group(1)
            if step.get("undo"):
                self.undo.append(step["undo"])
            entry["asWritten"] = tried
            if tried["exit"] == 0:
                self.given.update(step.get("gives", {}))
        # Not all that was printed is written down, and a step is judged from what is: the walk, its table and a later
        # reading of its record judge one text, in which every line the page asks for that was printed is kept.
        if entry.get("asWritten"):
            entry["asWritten"]["printed"] = written_down(step, self.named(entry["asWritten"]["printed"]))
        result, _ = judge(step, entry)
        stand_in = step.get("standIn")
        if result != "done" and stand_in:
            started = time.monotonic()
            if stand_in.get("undo"):
                self.undo.append(stand_in["undo"])
            if "type" in stand_in:
                answer = self.type(step, stand_in["type"])
                did = {"ok": answer["exit"] == 0, "detail": f"typed `{stand_in['type']}` instead"}
            else:
                did = self.helper(stand_in["run"])
            entry["standIn"] = {**did, "seconds": round(time.monotonic() - started, 1)}
        entry["seconds"] = round(time.monotonic() - began, 1)
        now = self.browser_log.read_text() if self.browser_log.exists() else ""
        if now != opened:
            entry["openedBrowser"] = sorted({urllib.parse.urlsplit(u).netloc for u in now[len(opened):].split()})
        return entry

    def versions(self):
        python = str(self.state / "venv" / "bin" / "python")
        listed = subprocess.run([python, "-m", "pip", "list", "--format=json", "--disable-pip-version-check"],
                                env=self.env, capture_output=True, text=True)
        found = {p["name"]: p["version"] for p in json.loads(listed.stdout or "[]")}
        return {"python": tool_version(python, "--version"), "installed": dict(sorted(found.items()))}

    def close(self):
        for session in (self.python, self.shell):
            if session:
                session.close()
        for undo in reversed(self.undo):
            if isinstance(undo, list):
                self.helper(undo)
            else:
                subprocess.run(["bash", "-c", undo], cwd=self.folder, env=self.env, capture_output=True, timeout=300)
        shutil.rmtree(self.work, ignore_errors=True)


def walk_route(steps, timeout=300, python=sys.executable, pip=True, build=None, goal=("stand_ins.py", "goal"), say=lambda text: None):
    """(entries, what the server said of the goal, versions installed) of one walk, from an empty folder."""
    walk = Walk(timeout, python, pip, [s["standIn"]["prepare"] for s in steps if s.get("standIn", {}).get("prepare")], build)
    try:
        for why in walk.not_ready:
            say(f"  not ready: {why}")
        entries, reached = [], None
        for step in steps:
            entry = walk.step(step)
            entries.append(entry)
            say(f"  {step['file']}:{step['line']} {judge(step, entry)[0]} {entry['seconds']} s")
            # The question to the server is the walk's own and is not in the seconds.
            answer = walk.helper(list(goal))
            if answer["ok"]:
                reached = answer["detail"]
                break
            if judge(step, entry)[0] == "failed":
                break
        return entries, reached, walk.versions()
    finally:
        walk.close()


# --- printing and writing ---------------------------------------------------------------

def table(route, result, runs):
    lines = [f"Route: {route}", ""]
    rows = [["#", "line", "step", "who", "s", "result"]]
    for number, row in enumerate(result["rows"], 1):
        text = row["text"].split("\n")[0]
        rows.append([str(number), f"{row['file']}:{row['line']}", text if len(text) <= 58 else text[:57] + "…",
                     row["role"], f"{row['seconds']:.1f}", row["result"]])
    widths = [max(len(r[i]) for r in rows) for i in range(6)]
    lines += ["  ".join(cell.ljust(width) for cell, width in zip(row, widths)).rstrip() for row in rows]
    lines += ["",
              f"acts    {result['acts']} ({result['commands']} commands typed, {result['copies']} values copied, {result['choices']} choices made)",
              f"trips   {result['trips']} out of the terminal",
              f"people  {len(result['people'])} ({', '.join(result['people'])})",
              f"seconds {result['seconds']} ({result['secondsInStandIns']} of them in stand-ins)",
              f"steps   {result['stepsDone']} done as written, {result['stepsByStandIn']} by a stand-in, {result['stepsFailed']} failed",
              f"agent   {'registered and bound: ' + result['goal'] if result['reached'] else 'none registered and bound'}"]
    if len(runs) > 1:
        seconds = [r["seconds"] for r in runs]
        lines.append(f"runs    {len(runs)}: {', '.join(str(s) for s in seconds)} s, a spread of {round(max(seconds) - min(seconds), 1)} s")
    not_done = [(n, r) for n, r in enumerate(result["rows"], 1) if r["result"] != "done"]
    if not_done:
        lines += ["", "Not done as written:"]
        lines += [f"  {n}. {r['reason']}" + (f"\n     stand-in: {r['standIn']}" if r["standIn"] else "") for n, r in not_done]
    if result["findings"]:
        lines += ["", "Findings on the page:"] + [f"  {f['file']}:{f['line']} {f['what']}" for f in result["findings"]]
    return "\n".join(lines)


def git(*argv):
    return subprocess.run(["git", "-C", str(REPO_ROOT), *argv], capture_output=True, text=True).stdout.strip()


def tool_version(*argv):
    try:
        done = subprocess.run(argv, capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.TimeoutExpired):
        return None
    return last_line(done.stdout) or None


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("page", help="the page to walk, from the repository's root")
    parser.add_argument("--count", action="store_true", help="count from the text; run and write nothing")
    parser.add_argument("--check", action="store_true", help="compare the record with the page; run and write nothing")
    parser.add_argument("--route", help="walk this route only, and write no record unless --out names one")
    parser.add_argument("--runs", type=int, default=2, help="walks of each route (default 2)")
    parser.add_argument("--timeout", type=int, default=300, help="seconds one command may take (default 300)")
    parser.add_argument("--python", default=sys.executable, help="the Python the reader has (default: the one running this)")
    parser.add_argument("--out", type=Path, help="where to write the record")
    asked = parser.parse_args()
    try:
        plan = load_plan(asked.page)
        routes = [r for r in plan["routes"] if asked.route in (None, r["name"])]
        if not routes:
            parser.error(f"{asked.page} has no route {asked.route}")
        read = [(route, *read_route(plan, route)) for route in routes]
        if asked.count:
            for route, steps, _ in read:
                whole = count(steps, None, route.get("choices", []))
                print(f"{route['name']}: {whole['acts']} acts, {whole['trips']} trips, {len(whole['people'])} people on the whole route")
            return 0
        kept = REPO_ROOT / plan["record"] if plan.get("record") else None
        if asked.check:
            if not kept or not kept.is_file():
                raise PageUnusable(f"{asked.page} has no record")
            found = differences(json.loads(kept.read_text(encoding="utf-8")), plan)
            print("\n".join(found) or "the record agrees with the page")
            return 1 if found else 0
    except PageUnusable as err:
        print(f"walk: {err}", file=sys.stderr)
        return 2

    record = {
        "schema": SCHEMA, "page": asked.page, "command": f"python3 scripts/onboarding-walk/walk.py {asked.page}"
        + ("" if asked.python == sys.executable else f" --python {asked.python}"),
        "commit": git("rev-parse", "HEAD"), "uncommittedChanges": bool(git("status", "--porcelain")),
        "date": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "machine": {"system": f"{platform.system()} {platform.release()}", "processor": platform.machine(),
                    "docker": tool_version("docker", "version", "--format", "{{.Server.Version}}") or "no daemon answers",
                    "go": tool_version("go", "version"), "bash": (tool_version("bash", "-c", "echo $BASH_VERSION"))},
        "given": GIVEN,
        "clock": "the sum of the steps' wall seconds; building the server a stand-in starts, and asking the server after each "
                 "step whether the agent is registered and bound, are outside it",
        "routes": [],
    }
    same, build = True, tempfile.TemporaryDirectory(prefix="onboarding-walk-build-")
    for route, steps, passed in read:
        runs, first, choices = [], None, route.get("choices", [])
        for number in range(asked.runs):
            print(f"{asked.page}, route {route['name']}, walk {number + 1} of {asked.runs}", file=sys.stderr)
            entries, goal, versions = walk_route(steps, asked.timeout, asked.python, build=build.name,
                                                 say=lambda text: print(text, file=sys.stderr))
            result = tally(steps, entries, choices, goal)
            runs.append({k: result[k] for k in ("acts", "trips", "stepsDone", "stepsByStandIn", "stepsFailed", "reached",
                                                "seconds", "secondsInStandIns")})
            first = first or (entries, goal, versions, result)
        entries, goal, versions, result = first
        same = same and all({k: v for k, v in r.items() if not k.startswith("seconds")}
                            == {k: v for k, v in runs[0].items() if not k.startswith("seconds")} for r in runs)
        record["routes"].append({
            "name": route["name"], "reads": route["read"], "choices": choices, "versions": versions, "result": result,
            "runs": runs, "wholeRoute": count(steps, None, choices), "steps": steps, "passedOver": passed, "transcript": entries})
        print(table(route["name"], result, runs) + "\n")
    out = asked.out or (None if asked.route else kept)
    if out:
        out.write_text(json.dumps(record, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
        print(f"record: {out}")
    if not same:
        print("walk: two walks of one route did not give the same acts", file=sys.stderr)
    return 0 if same else 1


if __name__ == "__main__":
    sys.exit(main())
