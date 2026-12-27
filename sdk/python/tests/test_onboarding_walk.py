"""
scripts/onboarding-walk/walk.py walks an onboarding page as written and records
what it costs its reader; the record of each page is under docs/captures/.

These tests hold each record to its page: when a command, a line that sends the
reader away from the terminal, or an expected output of the page changes, they
fail until the page is walked again. They hold the counting to the recorded
transcript, on copies of the README with one fault planted. The last ones walk a
small page of their own, in a real shell and a real Python session, with no
network and no server.
"""

import copy
import importlib.util
import json
import re
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[3]
SCRIPTS = REPO_ROOT / "scripts" / "onboarding-walk"


def _load(name):
    spec = importlib.util.spec_from_file_location(f"onboarding_{name}", SCRIPTS / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


walk = _load("walk")
PLANS = {p.stem: json.loads(p.read_text(encoding="utf-8")) for p in sorted((SCRIPTS / "pages").glob("*.json"))}


def _record(plan):
    return json.loads((REPO_ROOT / plan["record"]).read_text(encoding="utf-8"))


def _retally(route, entries=None):
    return walk.tally(route["steps"], entries or route["transcript"], route["choices"], route["result"]["goal"])


@pytest.fixture
def readme():
    plan = PLANS["readme"]
    return plan, _record(plan)


@pytest.fixture
def copied(tmp_path, readme):
    """A copy of the pages the README's routes read, to plant a fault in."""
    for route in readme[0]["routes"]:
        for step in walk.read_route(readme[0], route)[0]:
            target = tmp_path / step["file"]
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text((REPO_ROOT / step["file"]).read_text(encoding="utf-8"), encoding="utf-8")
    return tmp_path


def _plant(folder, old, new):
    page = folder / "README.md"
    text = page.read_text(encoding="utf-8")
    assert old in text
    page.write_text(text.replace(old, new, 1), encoding="utf-8")


# --- the records ---------------------------------------------------------------

@pytest.mark.parametrize("name", PLANS)
def test_the_record_was_walked_on_the_page_as_it_is(name):
    found = walk.differences(_record(PLANS[name]), PLANS[name])
    assert not found, "\n".join(found)


@pytest.mark.parametrize("name", PLANS)
def test_the_recorded_transcript_gives_the_recorded_counts(name):
    for route in _record(PLANS[name])["routes"]:
        assert _retally(route) == route["result"], route["name"]


@pytest.mark.parametrize("name", PLANS)
def test_every_step_named_in_a_page_file_is_on_the_page(name):
    plan = PLANS[name]
    on_page = set()
    for route in plan["routes"]:
        steps, passed = walk.read_route(plan, route)
        on_page |= {s["text"] for s in steps} | {s["text"] for s in passed}
    assert [n["text"] for n in plan["steps"] if n["text"] not in on_page] == []


@pytest.mark.parametrize("name", PLANS)
def test_the_runs_of_a_record_made_the_same_acts(name):
    for route in _record(PLANS[name])["routes"]:
        runs = [{k: v for k, v in run.items() if not k.startswith("seconds")} for run in route["runs"]]
        assert len(runs) > 1 and all(run == runs[0] for run in runs)


@pytest.mark.parametrize("name", PLANS)
def test_a_record_holds_no_sign_in_and_no_path_of_the_machine(name):
    text = (REPO_ROOT / PLANS[name]["record"]).read_text(encoding="utf-8")
    assert not re.search(r"eyJ[\w-]+\.[\w-]+\.|Aa1!|/Users/|/home/(?!walk|projects)\w|BEGIN [A-Z ]*PRIVATE", text)


def test_no_step_of_a_page_is_named_in_the_walk():
    source = (SCRIPTS / "walk.py").read_text(encoding="utf-8")
    texts = {n["text"] for plan in PLANS.values() for n in plan["steps"]}
    assert [t for t in texts if t in source] == []


# --- planted faults ---------------------------------------------------------------

def test_one_more_command_on_the_page_is_one_more_act_and_fails_the_drift_check(readme, copied):
    plan, record = readme
    _plant(copied, "from aim_sdk import secure\n", "from aim_sdk import secure\nimport os\n")
    for route, kept in zip(plan["routes"], record["routes"]):
        steps, _ = walk.read_route(plan, route, copied)
        assert walk.count(steps, None, route["choices"])["acts"] == kept["wholeRoute"]["acts"] + 1
    found = walk.differences(record, plan, copied)
    assert any("import os" in line and "walk it again" in line for line in found)


def test_a_new_dashboard_step_on_the_page_fails_the_drift_check(readme, copied):
    _plant(copied, "Once it is verified, protect", "Approve it in the dashboard. Once it is verified, protect")
    assert any("Approve it in the dashboard." in line for line in walk.differences(readme[1], readme[0], copied))


def test_a_changed_expected_output_fails_the_drift_check(readme, copied):
    _plant(copied, "[OK] Agent registered: my-first-agent", "[OK] Registered my-first-agent")
    assert walk.differences(readme[1], readme[0], copied)


def test_an_unchanged_copy_passes_the_drift_check(readme, copied):
    assert walk.differences(readme[1], readme[0], copied) == []


def test_a_step_whose_expected_output_is_gone_is_failed_and_not_done(readme):
    route = next(r for r in readme[1]["routes"] if r["name"] == "self-hosted")
    index = next(i for i, s in enumerate(route["steps"]) if s.get("expected") and i < len(route["transcript"]))
    assert route["result"]["rows"][index]["result"] == "done"
    entries = copy.deepcopy(route["transcript"])
    entries[index]["asWritten"]["printed"] = ""
    faulty = _retally(route, entries)
    assert faulty["rows"][index]["result"] == "failed"
    assert "did not print what README.md:" in faulty["rows"][index]["reason"]
    assert "Agent registered" in faulty["rows"][index]["reason"]
    assert faulty["stepsDone"] == route["result"]["stepsDone"] - 1
    assert faulty["stepsFailed"] == route["result"]["stepsFailed"] + 1


def test_a_stand_in_is_never_counted_as_done(readme):
    for route in readme[1]["routes"]:
        for entry, row in zip(route["transcript"], route["result"]["rows"]):
            if "standIn" in entry:
                assert row["result"] != "done" and row["reason"]


# --- a page of its own, walked --------------------------------------------------------

PAGE = """# Start
```bash
cd made-here   # the folder
echo "a \\
b" > note.txt && cat note.txt
```
```
a b
```
1. **Open** the dashboard
2. **Click** "Approve"

```python
import os
print(os.path.exists("note.txt"))
```
```
True
```
```bash
cat <your-file>
```
"""

STAND_IN = """import json, os, sys
state = os.environ["WALK_STATE"] + "/approved"
if sys.argv[1] == "approve":
    open(state, "w").close()
    print(json.dumps({"ok": True, "detail": "approved with hunter2-long", "gives": {"PASSWORD": "hunter2-long"}}))
else:
    print(json.dumps({"ok": os.path.exists(state) and sys.argv[1] == "reached", "detail": "bound", "gives": {}}))
"""


@pytest.fixture
def page(tmp_path):
    (tmp_path / "PAGE.md").write_text(PAGE, encoding="utf-8")
    (tmp_path / "stand_in.py").write_text(STAND_IN, encoding="utf-8")
    run = [str(tmp_path / "stand_in.py"), "approve"]
    return tmp_path, {"page": "PAGE.md", "routes": [{"name": "only", "read": ["PAGE.md"]}], "steps": [
        {"text": "cd made-here", "standIn": {"type": "mkdir made-here && cd made-here"}},
        {"text": "**Open** the dashboard", "role": "administrator", "standIn": {"run": run}},
        {"text": '**Click** "Approve"', "role": "administrator", "standIn": {"run": run}}]}


def _walked(page, goal):
    folder, plan = page
    steps, _ = walk.read_route(plan, plan["routes"][0], folder)
    entries, reached, _ = walk.walk_route(steps, 60, pip=False, goal=(str(folder / "stand_in.py"), goal))
    return steps, walk.tally(steps, entries, (), reached)


def test_a_page_is_walked_to_the_first_step_that_cannot_be_done(page):
    steps, result = _walked(page, "never")
    assert [r["result"] for r in result["rows"]] == ["stand-in", "done", "stand-in", "stand-in", "done", "done", "done", "failed"]
    assert (result["commands"], result["copies"], result["trips"]) == (6, 1, 1)
    assert result["people"] == ["administrator", "developer"]
    assert result["reached"] is False and result["stoppedAt"] == "PAGE.md:21"
    assert result["rows"][0]["reason"].startswith("exit 1: ")
    assert [f["line"] for f in result["findings"]] == [3, 21]
    assert "hunter2" not in json.dumps(result) and "***" in result["rows"][2]["standIn"]


def test_a_walk_stops_where_the_agent_is_registered_and_bound(page):
    _, result = _walked(page, "reached")
    assert result["reached"] and result["goal"] == "bound"
    assert result["stoppedAt"] == "PAGE.md:10" and len(result["rows"]) == 3


def test_a_page_with_no_file_of_its_own_is_walked_with_no_stand_in(page):
    folder, _ = page
    plan = walk.load_plan("PAGE.md", folder)
    steps, _ = walk.read_route(plan, plan["routes"][0], folder)
    entries, reached, _ = walk.walk_route(steps, 60, pip=False, goal=(str(folder / "stand_in.py"), "never"))
    result = walk.tally(steps, entries)
    assert reached is None and [r["result"] for r in result["rows"]] == ["failed"]


def test_a_command_that_opens_a_browser_is_a_trip_and_one_that_waits_is_failed(tmp_path):
    (tmp_path / "PAGE.md").write_text("```bash\npython -c \"import webbrowser; webbrowser.open('https://example.com/a?code=1')\"\n"
                                      "sleep 30\n```\n", encoding="utf-8")
    plan = {"page": "PAGE.md", "routes": [{"name": "only", "read": ["PAGE.md"]}], "steps": []}
    steps, _ = walk.read_route(plan, plan["routes"][0], tmp_path)
    entries, _, _ = walk.walk_route(steps, 5, pip=False, goal=(str(SCRIPTS / "stand_ins.py"), "goal"))
    result = walk.tally(steps, entries)
    assert entries[0]["openedBrowser"] == ["example.com"] and result["trips"] == 1
    assert result["rows"][1]["reason"].startswith("did not end within 5 s")
