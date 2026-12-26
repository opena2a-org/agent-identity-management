"""
docs/captures/first-agent-walk.json records what the root README's Quick start
costs a reader: the commands typed, the trips out of the terminal, and the
seconds to a first agent whose call a policy refuses. scripts/first-agent-walk.py
counts the acts from the README's text and writes the record.

These tests hold the record to the README: they count the acts again and fail
when the Quick start changed and the record was not measured again. They also
hold the counting rules on small texts, so that a typed line or a dashboard
sentence added to the Quick start moves the number it should.

The walk itself needs a Docker daemon, ports 8080 and 3000 and the stack's
images, so it runs here only when AIM_FIRST_AGENT_WALK=1 asks for it and
Docker answers; otherwise the last test says "walk not run", and the counts
are still checked. Everything else runs offline and reads only files in this
repository.
"""

import importlib.util
import json
import os
import re
import shutil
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


def test_seconds_are_recorded_only_by_a_walk_that_ran():
    record = _record()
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


def test_the_walk_on_the_quick_start_stack(tmp_path):
    if os.environ.get("AIM_FIRST_AGENT_WALK") != "1":
        pytest.skip("walk not run: set AIM_FIRST_AGENT_WALK=1 to start the quick start stack; the counts are checked above")
    if not shutil.which("docker") or subprocess.run(["docker", "info"], capture_output=True).returncode != 0:
        pytest.skip("walk not run: no Docker daemon answers on this machine; the counts are checked above")
    target = tmp_path / "record.json"
    done = subprocess.run([sys.executable, str(SCRIPT), "--record", str(target)], capture_output=True, text=True)
    assert done.returncode == 0, done.stderr[-2000:]
    written = json.loads(target.read_text(encoding="utf-8"))
    if not written["walk"]["ran"]:
        pytest.skip(written["walk"]["reason"])
    assert written["seconds"] > 0
    assert "db:write" in written["walk"]["refusal"]
