"""
docs/captures/first-agent-walk.json records what the root README's Quick start
costs a reader: the commands typed, the trips out of the terminal, and the
seconds to a first agent whose call a policy refuses. scripts/first-agent-walk.py
counts the acts from the README's text and writes the record.

These tests hold the record to the README: they count the acts again and fail
when the Quick start changed and the record was not measured again. They also
hold the counting rules on small texts, so that a typed line or a dashboard
sentence added to the Quick start moves the number it should.

A time in seconds is in the record only from a run that started the quick
start stack itself and walked from the first step, and only while the Quick
start's text, the files the walk starts the stack from and the SDK version are
those of that walk. The tests here refuse every other record that holds one.

The walk itself needs a Docker daemon, ports 8080 and 3000 and the stack's
images. It runs here wherever Docker answers; where none does, the last test
says "walk not run" with the reason, and the counts are still checked.
Everything else runs offline and reads only files in this repository.
"""

import copy
import http.server
import importlib.util
import json
import re
import threading
import time
import subprocess
import sys
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[3]
README = REPO_ROOT / "README.md"
SCRIPT = REPO_ROOT / "scripts" / "first-agent-walk.py"
RECORD = REPO_ROOT / "docs" / "captures" / "first-agent-walk.json"
AGAIN = "measure it again: python3 scripts/first-agent-walk.py"


def _walker():
    spec = importlib.util.spec_from_file_location("first_agent_walk", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


walker = _walker()


def _record():
    assert RECORD.is_file(), f"there is no record at docs/captures/first-agent-walk.json; {AGAIN}"
    return json.loads(RECORD.read_text(encoding="utf-8"))


def _measured():
    return walker.measure(README.read_text(encoding="utf-8"))


def test_the_recorded_counts_are_the_ones_the_readme_quick_start_gives():
    record, measured = _record(), _measured()
    assert record["typedCommands"] == measured["typedCommands"], f"typed commands; {AGAIN}"
    assert record["tripsOutOfTerminal"] == measured["tripsOutOfTerminal"], f"trips out of the terminal; {AGAIN}"
    assert walker.differences(record, measured) == []


def test_the_record_names_its_readme_its_command_and_the_commit_it_was_measured_at():
    record = _record()
    assert record["schema"] == walker.SCHEMA
    assert (record["readme"], record["section"]) == ("README.md", "Quick start")
    assert record["command"] == "python3 scripts/first-agent-walk.py"
    assert re.fullmatch(r"[0-9a-f]{40}", record["commit"] or ""), "the record names no commit"


def test_every_recorded_act_is_a_line_of_the_readme():
    lines = README.read_text(encoding="utf-8").split("\n")
    for act in _record()["acts"]:
        first = act["text"].split("\n")[0]
        if act["kind"] == "command":
            assert first in lines[act["line"] - 1], act
        else:
            # A trip is a sentence of the prose with its link targets dropped.
            assert re.sub(r"\]\([^)]*\)", "]", lines[act["line"] - 1]).count(first) == 1, act


def test_each_trip_out_of_the_terminal_names_the_api_call_that_stands_in_for_it():
    trips = [act for act in _record()["acts"] if act["kind"] == "trip"]
    assert trips, "the Quick start is recorded with no trip out of the terminal"
    for act in trips:
        assert act["byHandToday"] is True, act
        assert re.fullmatch(r"(GET|POST|PUT) /api/v1/\S+", act["request"] or ""), (
            f"the walk has no API call for the dashboard step at README line {act['line']}: {act['text']}")


def test_the_committed_record_holds_seconds_only_from_a_walk_of_this_quick_start():
    record = _record()
    assert walker.faults(record, walker.walk_inputs(README.read_text(encoding="utf-8"))) == []
    if record["walk"]["ran"]:
        assert record["seconds"] == record["walk"]["seconds"] > 0
        assert re.fullmatch(r"[0-9a-f]{40}", record["walk"]["commit"])
        assert record["walk"]["refusedAtLine"] in [act["line"] for act in record["acts"]]
    else:
        assert record["seconds"] is None
        assert record["walk"]["reason"].startswith("walk not run")


QUICK_START = """# Title

## Quick start
```bash
pip install example
tool login                 # the hosted service
```
Self-hosted:
```bash
tool login --url http://localhost:8080
```
Approve the code on your dashboard's `/device` page. Nothing else to do here.

```python
from example import secure
agent = secure("a")

@agent.perform_action(capability="db:write")
def delete(i):
    del rows[i]

delete(1)
```
```
this output names the dashboard and is not a step
pip install not-a-command
```

## Next
Open the dashboard.
```bash
not counted
```
"""


def test_the_counts_come_from_the_quick_start_text():
    measured = walker.measure(QUICK_START)
    assert [act["text"] for act in measured["acts"] if act["kind"] == "command" and act["on"] == "local stack"] == [
        "pip install example",
        "tool login --url http://localhost:8080",
        "from example import secure",
        'agent = secure("a")',
        '@agent.perform_action(capability="db:write")\ndef delete(i):\n    del rows[i]',
        "delete(1)",
    ]
    assert measured["typedCommands"] == 6
    assert measured["commandsForTheHostedServiceOnly"] == 1
    assert measured["tripsOutOfTerminal"] == 1
    trip = next(act for act in measured["acts"] if act["kind"] == "trip")
    assert (trip["line"], trip["step"], trip["byHandToday"]) == (12, "approve-device-code", True)


@pytest.mark.parametrize("old, new, moved", [
    ("pip install example\n", "pip install example\nexport AIM_URL=http://localhost:8080\n", "typedCommands"),
    ("delete(1)\n", "delete(1)\ndelete(2)\n", "typedCommands"),
    ("Nothing else to do here.", "Then set strict mode in the dashboard.", "tripsOutOfTerminal"),
    ("Self-hosted:", "Self-hosted, in your browser:", "tripsOutOfTerminal"),
])
def test_a_new_act_in_the_quick_start_moves_its_count_and_fails_the_check(old, new, moved):
    before = walker.measure(QUICK_START)
    assert old in QUICK_START
    after = walker.measure(QUICK_START.replace(old, new))
    assert after[moved] == before[moved] + 1
    record = dict(before)
    assert walker.differences(record, before) == []
    found = walker.differences(record, after)
    assert any(line.startswith(moved + ":") for line in found), found


def test_a_reworded_quick_start_fails_the_check_until_it_is_measured_again():
    before = walker.measure(QUICK_START)
    after = walker.measure(QUICK_START.replace("Nothing else to do here.", "That is all."))
    assert (after["typedCommands"], after["tripsOutOfTerminal"]) == (before["typedCommands"], before["tripsOutOfTerminal"])
    assert walker.differences(dict(before), after) == [
        "the README's Quick start changed after the record was written; " + AGAIN]
    # Text outside the Quick start is not part of the record.
    assert walker.differences(dict(before), walker.measure(QUICK_START.replace("Open the dashboard.", "Read on."))) == []


def test_the_check_command_fails_with_no_record_and_passes_on_the_committed_one(tmp_path):
    def check(*extra):
        return subprocess.run([sys.executable, str(SCRIPT), "--check", *extra], capture_output=True, text=True)

    missing = check("--record", str(tmp_path / "none.json"))
    assert missing.returncode == 1 and "there is no record" in missing.stderr
    committed = check()
    assert committed.returncode == 0, committed.stderr

    changed = tmp_path / "README.md"
    changed.write_text(README.read_text(encoding="utf-8").replace(
        'aim-sdk login --url http://localhost:8080\n', 'aim-sdk login --url http://localhost:8080\naim-sdk whoami\n', 1),
        encoding="utf-8")
    stale = check("--readme", str(changed))
    assert stale.returncode == 1 and "typedCommands: the record says" in stale.stderr, stale.stderr


def test_the_walk_writes_the_record_with_no_walk_when_asked_to_start_nothing(tmp_path):
    target = tmp_path / "record.json"
    done = subprocess.run([sys.executable, str(SCRIPT), "--no-walk", "--record", str(target)], capture_output=True, text=True)
    assert done.returncode == 0, done.stderr
    assert "walk not run" in done.stdout
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] is None and written["walk"]["ran"] is False
    assert walker.differences(written, _measured()) == []


def test_the_section_a_step_sends_the_reader_to_is_counted_from_its_text_and_named_as_not_typed():
    """The README has a self-hosted reader install the dashboard's SDK download, with
    the commands of a section of docs/quick-start.md. The walk does not type them, and
    the record says so with their count instead of passing them over."""
    record, measured = _record(), _measured()
    sent = [act for act in measured["acts"] if act.get("sendsTo")]
    assert [(act["step"], act["sendsTo"]["section"]) for act in sent] == [
        ("sdk-download", "docs/quick-start.md#sign-in-from-your-dashboard")]
    there = walker.linked_section("docs/quick-start.md#sign-in-from-your-dashboard")
    text = "\n".join(line for _, line in there)
    assert 'pip install -e ".[rich]"' in text and "## Step 4" not in text
    commands = [act for act in walker._acts_of(there, "the section") if act["kind"] == "command"]
    assert sent[0]["sendsTo"] == {"section": "docs/quick-start.md#sign-in-from-your-dashboard",
                                  "commandsThere": len(commands), "typedByTheWalk": False}
    assert record["commandsInSectionsTheQuickStartSendsTo"] == len(commands) > 0
    # A command added to that section fails the check until it is measured again.
    stale = dict(record, commandsInSectionsTheQuickStartSendsTo=len(commands) - 1)
    assert any(line.startswith("commandsInSectionsTheQuickStartSendsTo:") for line in walker.differences(stale, measured))
    # A link that is not to a section of a Markdown file here sends the reader nowhere the walk can count.
    for other in ("https://example.com/a.md#b", "docs/quick-start.md", "../outside.md#a", "docs/quick-start.md#no-such-heading"):
        assert walker.linked_section(other) is None


def _walked(readme_text):
    """A record as a walk that started the stack would have written it for this text."""
    measured = walker.measure(readme_text)
    walk = {"ran": True, "startedTheStack": True, "fromTheFirstStep": True, "seconds": 41.5, "refusedAtLine": 20,
            "refusal": "AIM denied 'db:write'", "commit": "a" * 40, "inputs": walker.walk_inputs(readme_text)}
    return walker.record_of(measured, walk, "a" * 40)


def _main(capsys, *argv):
    code = walker.main(list(argv))
    return code, capsys.readouterr()


def test_a_record_with_seconds_and_no_walk_is_refused(tmp_path, capsys):
    inputs = walker.walk_inputs(QUICK_START)
    honest = walker.record_of(walker.measure(QUICK_START), walker.not_run("no Docker daemon answers on this machine"), "a" * 40)
    assert honest["seconds"] is None and walker.faults(honest, inputs) == []

    for place in ("record", "walk"):
        claimed = copy.deepcopy(honest)
        (claimed if place == "record" else claimed["walk"])["seconds"] = 12.0
        found = walker.faults(claimed, inputs)
        assert found and "no walk" in found[0], found

    # The check command refuses it too, and so does writing it.
    readme, target = tmp_path / "README.md", tmp_path / "record.json"
    readme.write_text(QUICK_START, encoding="utf-8")
    claimed = copy.deepcopy(honest)
    claimed["seconds"] = 12.0
    target.write_text(json.dumps(claimed), encoding="utf-8")
    code, said = _main(capsys, "--check", "--readme", str(readme), "--record", str(target))
    assert code == 1 and "no walk" in said.err
    with pytest.raises(ValueError):
        walker.write_record(target, claimed, inputs)


@pytest.mark.parametrize("missing", ["startedTheStack", "fromTheFirstStep"])
def test_seconds_of_a_walk_that_did_not_start_the_stack_itself_are_refused(missing):
    record = _walked(QUICK_START)
    inputs = walker.walk_inputs(QUICK_START)
    assert walker.faults(record, inputs) == []
    record["walk"][missing] = False
    assert walker.faults(record, inputs)
    # record_of is the one place a record is made, and it gives such a walk no seconds.
    assert walker.record_of(walker.measure(QUICK_START), record["walk"], "a" * 40)["seconds"] is None


def test_a_walk_on_a_stack_that_was_already_up_writes_no_seconds(tmp_path, capsys, monkeypatch):
    readme, target = tmp_path / "README.md", tmp_path / "record.json"
    readme.write_text(QUICK_START, encoding="utf-8")
    seen = {}

    def stand_in(url, email, password, new_password, acts, work, log):
        seen["url"] = url
        return {"seconds": 37.2, "refusedAtLine": 22, "refusal": "AIM denied 'db:write'", "doneThroughTheApi": []}

    monkeypatch.setattr(walker, "walk_on", stand_in)
    monkeypatch.setattr(walker, "_port_in_use", lambda port: True)
    monkeypatch.setenv("AIM_WALK_ADMIN_EMAIL", "admin@example.com")
    monkeypatch.setenv("AIM_WALK_ADMIN_PASSWORD", "stand-in")
    code, said = _main(capsys, "--running-stack", "--readme", str(readme), "--record", str(target))
    assert code == 0, said.err
    assert seen["url"] == "http://localhost:8080"
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] is None
    assert written["walk"]["ran"] is False and "seconds" not in written["walk"]
    assert written["walk"]["reason"].startswith("walk not run from the first step")
    assert "37.2" not in target.read_text(encoding="utf-8")
    # The time is said on the screen, named for what it is.
    assert "37.2" in said.out and "not a walk from the first step" in said.out
    assert walker.faults(written, walker.walk_inputs(QUICK_START)) == []


def test_a_walk_that_starts_the_stack_itself_writes_its_seconds(tmp_path, capsys, monkeypatch):
    """The one run that writes a time, on stand-ins: Docker is not asked, and the
    compose commands and the acts are not run."""
    readme, target = tmp_path / "README.md", tmp_path / "record.json"
    readme.write_text(QUICK_START, encoding="utf-8")
    compose = []

    def stand_in(url, email, password, new_password, acts, work, log):
        assert compose and compose[-1][-3:] == ["up", "-d", "--wait"], "the acts began before this run started the stack"
        return {"seconds": 37.2, "refusedAtLine": 22, "refusal": "AIM denied 'db:write'", "doneThroughTheApi": [],
                "_started": time.monotonic()}

    monkeypatch.setattr(walker, "docker_missing", lambda: None)
    monkeypatch.setattr(walker, "_port_in_use", lambda port: False)
    monkeypatch.setattr(walker, "_run", lambda argv, what, timeout, **kwargs: compose.append(list(argv)))
    monkeypatch.setattr(walker, "_stop_stack", lambda argv: compose.append(list(argv) + ["down"]))
    monkeypatch.setattr(walker, "walk_on", stand_in)
    code, said = _main(capsys, "--readme", str(readme), "--record", str(target))
    assert code == 0, said.err
    assert [argv[-1] for argv in compose] == ["--wait", "down"]
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] == written["walk"]["seconds"] == 37.2
    assert (written["walk"]["ran"], written["walk"]["startedTheStack"], written["walk"]["fromTheFirstStep"]) == (True, True, True)
    assert written["walk"]["inputs"] == walker.walk_inputs(QUICK_START)
    assert walker.faults(written, walker.walk_inputs(QUICK_START)) == []

    # Where no Docker answers afterwards, the same text keeps that walk's seconds, and says nothing new of them.
    monkeypatch.setattr(walker, "docker_missing", lambda: "no Docker daemon answers on this machine")
    code, said = _main(capsys, "--readme", str(readme), "--record", str(target))
    assert code == 0 and json.loads(target.read_text(encoding="utf-8"))["walk"] == written["walk"]


def test_a_stack_that_does_not_start_is_a_walk_not_run_with_its_reason(tmp_path, capsys, monkeypatch):
    readme, target = tmp_path / "README.md", tmp_path / "record.json"
    readme.write_text(QUICK_START, encoding="utf-8")

    def no_stack(argv, what, timeout, **kwargs):
        raise walker.WalkFailed(f"{what} failed (exit 1): pull access denied")

    monkeypatch.setattr(walker, "docker_missing", lambda: None)
    monkeypatch.setattr(walker, "_port_in_use", lambda port: False)
    monkeypatch.setattr(walker, "_run", no_stack)
    monkeypatch.setattr(walker, "_stop_stack", lambda argv: None)
    monkeypatch.setattr(walker, "walk_on", lambda *args: pytest.fail("the acts began with no stack"))
    code, said = _main(capsys, "--readme", str(readme), "--record", str(target))
    assert code == 0, said.err
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] is None and written["walk"]["ran"] is False
    assert written["walk"]["reason"].startswith("walk not run: the quick start stack did not start on this machine")
    assert "pull access denied" in written["walk"]["reason"]


def test_a_changed_quick_start_text_sets_the_seconds_back_to_null(tmp_path, capsys):
    readme, target = tmp_path / "README.md", tmp_path / "record.json"
    readme.write_text(QUICK_START, encoding="utf-8")
    target.write_text(json.dumps(_walked(QUICK_START)), encoding="utf-8")

    # Nothing changed: the earlier walk's seconds still describe this text.
    code, said = _main(capsys, "--no-walk", "--readme", str(readme), "--record", str(target))
    assert code == 0, said.err
    assert json.loads(target.read_text(encoding="utf-8"))["seconds"] == 41.5

    readme.write_text(QUICK_START.replace("Nothing else to do here.", "That is all."), encoding="utf-8")
    # Until it is measured again, the check refuses the seconds of the other text.
    code, said = _main(capsys, "--check", "--readme", str(readme), "--record", str(target))
    assert code == 1 and "the Quick start's text" in said.err
    code, said = _main(capsys, "--no-walk", "--readme", str(readme), "--record", str(target))
    assert code == 0, said.err
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] is None and written["walk"]["ran"] is False
    assert "seconds" not in written["walk"]
    assert "the Quick start's text" in written["walk"]["reason"]


@pytest.mark.parametrize("changed, named", [
    ("sdkVersion", "the SDK version"),
    ("files", "docker-compose.quickstart.yml"),
])
def test_a_changed_sdk_version_or_stack_file_sets_the_seconds_back_to_null(tmp_path, capsys, changed, named):
    readme, target = tmp_path / "README.md", tmp_path / "record.json"
    readme.write_text(QUICK_START, encoding="utf-8")
    record = _walked(QUICK_START)
    if changed == "sdkVersion":
        record["walk"]["inputs"]["sdkVersion"] = "0.0.1"
    else:
        record["walk"]["inputs"]["files"]["docker-compose.quickstart.yml"] = "0" * 64
    assert any(named in line for line in walker.faults(record, walker.walk_inputs(QUICK_START)))
    target.write_text(json.dumps(record), encoding="utf-8")
    code, said = _main(capsys, "--no-walk", "--readme", str(readme), "--record", str(target))
    assert code == 0, said.err
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] is None and named in written["walk"]["reason"]


def test_the_seconds_describe_the_stack_files_the_walker_and_the_sdk_version():
    inputs = walker.walk_inputs(README.read_text(encoding="utf-8"))
    assert set(inputs["files"]) >= {"docker-compose.quickstart.yml", ".env.quickstart", "scripts/first-agent-walk.py"}
    assert inputs["sdkVersion"] == (REPO_ROOT / "sdk" / "python" / "VERSION").read_text(encoding="utf-8").strip()
    assert inputs["quickStartSha256"] == _measured()["quickStartSha256"]


def test_the_clock_starts_before_the_readme_installs_the_sdk():
    """The README's first command installs the SDK, and a reader waits for it: the
    walk may build the checkout's wheel beforehand, and installs nothing."""
    source = SCRIPT.read_text(encoding="utf-8")
    body = source[source.index("def walk_on("):source.index("def _commit(")]
    before_the_clock = body[:body.index("first = time.monotonic()")]
    assert not re.search(r'"install"', before_the_clock), "the SDK is installed before the clock starts"
    assert "PIP_FIND_LINKS" in before_the_clock


class _Dashboard(http.server.BaseHTTPRequestHandler):
    """Stands in for the three answers of the server the administrator's sign-in reads."""
    seen = []

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        type(self).seen.append((self.path, body, self.headers.get("Authorization")))
        if self.path == "/api/v1/auth/login/local" and body["password"] == "first":
            answer = {"accessToken": "t-first", "user": {"forcePasswordChange": True}}
        elif self.path == "/api/v1/auth/login/local" and body["password"] == "chosen":
            answer = {"accessToken": "t-chosen", "user": {"forcePasswordChange": False}}
        elif self.path == "/api/v1/public/change-password" and body["oldPassword"] == "first":
            answer = {"accessToken": "t-changed"}
        else:
            self.send_response(401)
            self.end_headers()
            return
        content = json.dumps(answer).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(content)))
        self.end_headers()
        self.wfile.write(content)

    def log_message(self, *args):
        pass


def test_the_administrators_sign_in_chooses_a_new_password_when_the_server_asks():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Dashboard)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        base = f"http://127.0.0.1:{server.server_address[1]}"
        first = walker.Api(base)
        assert first.sign_in("admin@example.com", "first", "chosen") is True
        assert first.token == "t-changed"
        later = walker.Api(base)
        assert later.sign_in("admin@example.com", "chosen") is False and later.token == "t-chosen"
        with pytest.raises(walker.WalkFailed):
            walker.Api(base).sign_in("admin@example.com", "wrong")
        with pytest.raises(walker.WalkFailed):
            walker.Api(base).sign_in("admin@example.com", "first")
        # The password change is made without the session of the sign-in before it.
        assert [auth for path, _, auth in _Dashboard.seen if path.endswith("change-password")] == [None]
    finally:
        server.shutdown()
        server.server_close()


class _Server(http.server.BaseHTTPRequestHandler):
    """Stands in for the server's side of each dashboard step the README names."""
    seen = []

    def _answer(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length)) if length else None
        type(self).seen.append((self.command, self.path, body, self.headers.get("Authorization")))
        answers = {
            ("POST", "/api/v1/auth/login/local"): {"accessToken": "t-admin", "user": {}},
            ("GET", "/api/v1/sdk/download?sdk=python"): {},
            ("POST", "/api/v1/oauth/device/approve"): {},
            ("GET", "/api/v1/agents?limit=100"): {"agents": [{"id": "a1", "name": "my-first-agent", "status": "pending"}]},
            ("POST", "/api/v1/agents/a1/verify"): {},
            ("PUT", "/api/v1/admin/enforcement-settings"): {},
        }
        answer = answers.get((self.command, self.path))
        content = b"" if answer is None else json.dumps(answer).encode()
        self.send_response(404 if answer is None else 200)
        self.send_header("Content-Length", str(len(content)))
        self.end_headers()
        self.wfile.write(content)

    do_GET = do_POST = do_PUT = _answer

    def log_message(self, *args):
        pass


def test_a_rehearsal_does_each_act_of_the_readme_in_its_order_and_records_no_seconds(tmp_path, capsys, monkeypatch):
    """The walk's own order of acts, on stand-ins: the server's answers come from
    a local stand-in, and the shell and the Python session are not started. It
    runs as --running-stack does, so what it times is printed and not written."""
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Server)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    base = f"http://127.0.0.1:{server.server_address[1]}"
    _Server.seen.clear()
    events = []

    def run(argv, what, timeout, **kwargs):
        events.append(("prepared", [str(part) for part in argv]))

    def shell(command, env, cwd, on_line=None, timeout=600):
        events.append(("typed", command, env.get("PIP_FIND_LINKS")))
        if command.startswith("pip install"):
            time.sleep(0.3)
        if command.startswith("aim-sdk login"):
            on_line("  Code: ABCD-1234\n")

    class Session:
        def __init__(self, python, env):
            pass

        def enter(self, statement, timeout=180):
            events.append(("entered", statement.split("\n")[0]))
            if statement.startswith("delete_customer("):
                return {"raised": "ActionDeniedError", "message": "AIM denied 'db:write'"}
            return {"raised": None}

        def close(self):
            events.append(("closed",))

    monkeypatch.setattr(walker, "_run", run)
    monkeypatch.setattr(walker, "_shell", shell)
    monkeypatch.setattr(walker, "PythonSession", Session)
    monkeypatch.setattr(walker, "_the_checkouts_sdk", lambda python, env: events.append(("compared the SDK",)))
    monkeypatch.setattr(walker, "_local_url", lambda acts: base)
    monkeypatch.setenv("AIM_WALK_ADMIN_EMAIL", "admin@example.com")
    monkeypatch.setenv("AIM_WALK_ADMIN_PASSWORD", "stand-in")
    target = tmp_path / "record.json"
    try:
        code, said = _main(capsys, "--running-stack", "--record", str(target))
    finally:
        server.shutdown()
        server.server_close()
    assert code == 0, said.err

    # Each dashboard step is the page's own call, made where the README has the step.
    assert [(method, path) for method, path, _, _ in _Server.seen] == [
        ("POST", "/api/v1/auth/login/local"),
        ("GET", "/api/v1/sdk/download?sdk=python"),
        ("POST", "/api/v1/oauth/device/approve"),
        ("GET", "/api/v1/agents?limit=100"),
        ("POST", "/api/v1/agents/a1/verify"),
        ("PUT", "/api/v1/admin/enforcement-settings"),
    ]
    assert _Server.seen[2][2] == {"userCode": "ABCD-1234"}
    assert _Server.seen[5][2] == {"enforcementMode": "strict"}
    assert all(auth == "Bearer t-admin" for _, _, _, auth in _Server.seen[1:])

    # Nothing is installed before the first act: the README's own line installs the SDK, from the wheel built here.
    first_typed = next(i for i, event in enumerate(events) if event[0] == "typed")
    assert all(event[0] == "prepared" and "install" not in event[1] for event in events[:first_typed])
    assert any("wheel" in event[1] for event in events[:first_typed])
    typed = [event for event in events if event[0] == "typed"]
    assert [event[1] for event in typed] == ['pip install "aim-sdk[rich]"', "aim-sdk login --url http://localhost:8080"]
    assert typed[0][2] and typed[0][2].endswith("wheels")
    entered = [event[1] for event in events if event[0] == "entered"]
    assert entered[0] == "from aim_sdk import secure" and entered[-1] == "delete_customer(42)"
    assert events.index(("compared the SDK",)) < events.index(("entered", "from aim_sdk import secure"))
    assert events[-1] == ("closed",)

    # The time holds the install a reader waits for; it is printed, and the record holds none.
    printed = float(re.search(r"^([0-9.]+) seconds", said.out, re.MULTILINE).group(1))
    assert printed >= 0.3 and "not a walk from the first step" in said.out
    written = json.loads(target.read_text(encoding="utf-8"))
    assert written["seconds"] is None and written["walk"]["ran"] is False
    assert not re.search(r'econds": [0-9]', target.read_text(encoding="utf-8"))
    assert walker.faults(written, walker.walk_inputs(README.read_text(encoding="utf-8"))) == []


def test_the_walk_on_the_quick_start_stack(tmp_path):
    reason = walker.docker_missing()
    if reason:
        pytest.skip(f"walk not run: {reason}; the counts are checked above")
    target = tmp_path / "record.json"
    done = subprocess.run([sys.executable, str(SCRIPT), "--record", str(target)], capture_output=True, text=True)
    assert done.returncode == 0, done.stderr[-2000:]
    written = json.loads(target.read_text(encoding="utf-8"))
    if not written["walk"]["ran"]:
        pytest.skip(written["walk"]["reason"])
    assert written["seconds"] == written["walk"]["seconds"] > 0
    assert written["walk"]["startedTheStack"] is True and written["walk"]["fromTheFirstStep"] is True
    assert "db:write" in written["walk"]["refusal"]
