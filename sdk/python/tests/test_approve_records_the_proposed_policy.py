"""
``aim-sdk approve`` shows how the policy ``observe_tools()`` proposed differs
from the approved policy and, on the developer's yes, writes the approved
policy. Without a yes nothing is written.

The sample is the application of test_observe_tools_writes_a_proposed_policy.py:
three registered tools, of which a run calls two. It is observed by the one
line, and the proposal that run wrote is what the command reads here.

A terminal is stood in for by ``policy_command._at_terminal`` and ``input``;
the cells that say "no terminal" run the command as a process whose standard
input is not one.
"""

import builtins
import hashlib
import json
import os
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

import pytest

from aim_sdk import cli, policy_command

from . import test_observe_tools_writes_a_proposed_policy as observed

SDK_ROOT = Path(__file__).resolve().parents[1]
DOCS_PAGE = SDK_ROOT / "docs" / "LANGCHAIN_INTEGRATION.md"

app = observed.app  # the sample application, imported fresh for each test

_APPROVED_TOOLS = [
    {"name": "lookup_order", "capability_class": "unclassified", "class_rule": "none", "needs_review": True},
    {"name": "read_file", "capability_class": "read_files", "class_rule": "action_name", "needs_review": False},
    {"name": "send_email", "capability_class": "send_email", "class_rule": "capability_name",
     "needs_review": True},
]


@pytest.fixture
def proposal(app, tmp_path, capsys):
    """The proposal one observed run of the sample wrote."""
    from aim_sdk import observe_tools

    path = tmp_path / "work" / "aim-proposed-policy.json"
    observation = observe_tools(path)
    app.run_agent(app.build_tools())
    assert observation.finish() == path
    capsys.readouterr()
    return path


def _approve(monkeypatch, capsys, *arguments, answers=None):
    """Run `aim-sdk approve`; `answers` are what a person at a terminal types,
    each a string or a function that returns one. None: there is no terminal."""
    asked = []

    def answer(prompt=""):
        asked.append(prompt)
        given = answers.pop(0)
        return given() if callable(given) else given

    monkeypatch.setattr(policy_command, "_at_terminal", lambda: answers is not None)
    monkeypatch.setattr(builtins, "input", answer)
    monkeypatch.setattr(sys, "argv", ["aim-sdk", "approve", *arguments])
    status = cli.main()
    printed = capsys.readouterr()
    return status, printed.out, printed.err, asked


def _sha256(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def _rewrite(path, change):
    document = json.loads(path.read_text(encoding="utf-8"))
    change(document)
    path.write_text(json.dumps(document, indent=2) + "\n", encoding="utf-8")


def _files(folder):
    return sorted(entry.name for entry in folder.iterdir())


# ---------------------------------------------------------------- observed, shown, approved

def test_three_tools_are_observed_shown_and_approved(proposal, monkeypatch, capsys):
    approved = proposal.with_name("aim-approved-policy.json")
    sha256 = _sha256(proposal)
    before = datetime.now(timezone.utc)

    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=["y"])

    assert (status, err) == (0, "")
    assert asked == ["Approve this proposal as the policy? [y/N] "]
    lines = out.splitlines()
    assert lines[0] == f"Proposed policy: {proposal}"
    assert lines[1].endswith("by observe_tools(); classes given by: rules")
    assert lines[2] == f"  sha256 {sha256}"
    assert lines[3] == f"Approved policy: {approved}"
    assert lines[4] == "  Nothing is approved yet: every tool of the proposal is new."
    assert [line.split() for line in lines[6:13]] == [
        ["Added", "(3):"],
        ["+", "lookup_order", "unclassified", "rule:", "none", "REVIEW:", "no", "class"],
        ["+", "read_file", "read_files", "rule:", "action_name"],
        ["+", "send_email", "send_email", "rule:", "capability_name", "REVIEW:", "risky", "class"],
        ["Removed", "(0):"],
        ["Changed", "in", "class", "(0):"],
        ["Unchanged:", "0"],
    ]
    assert lines[14].startswith("Nothing is enforced yet: ")
    assert lines[15:] == [
        f"Approved: wrote {approved} (3 tool(s)) from the proposal with sha256 {sha256}.",
        "Nothing is enforced yet.",
    ]

    document = json.loads(approved.read_text(encoding="utf-8"))
    assert document["kind"] == "aim.approved-policy" != json.loads(proposal.read_text())["kind"]
    assert document["version"] == 1
    assert document["status"] == "approved"
    assert document["enforced"] is False
    assert "nothing is enforced" in document["note"]
    assert document["classifier"] == "rules"
    assert document["proposal"]["sha256"] == sha256
    assert document["proposal"]["file"] == "aim-proposed-policy.json"
    assert document["tools"] == _APPROVED_TOOLS
    at = datetime.fromisoformat(document["approved_at"])
    assert before <= at <= datetime.now(timezone.utc) + timedelta(seconds=1)
    # The proposal is read, never changed; the two files are all there is.
    assert _sha256(proposal) == sha256
    assert _files(proposal.parent) == ["aim-approved-policy.json", "aim-proposed-policy.json"]

    # Shown again, nothing differs, and nothing is asked or written.
    written = approved.read_bytes()
    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=[])
    assert (status, err, asked) == (0, "", [])
    assert "Unchanged: 3" in out.splitlines()
    assert out.splitlines()[-1].startswith("No difference: ")
    assert approved.read_bytes() == written


def test_a_changed_tool_shows_as_changed_beside_one_added_and_one_removed(proposal, monkeypatch, capsys):
    approved = proposal.with_name("aim-approved-policy.json")
    assert _approve(monkeypatch, capsys, "--proposal", str(proposal), "--yes")[0] == 0
    first = approved.read_bytes()

    def change(document):
        tools = {tool["name"]: tool for tool in document["tools"]}
        tools["read_file"]["capability_class"] = "write_files"
        del tools["send_email"]
        tools["terminal"] = {"name": "terminal", "called": False, "call_count": 0,
                             "capability_class": "execute_code", "class_rule": "known_tool",
                             "needs_review": True}
        document["tools"] = list(tools.values())

    _rewrite(proposal, change)
    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=["n"])

    assert status == 1 and len(asked) == 1
    lines = [line.split() for line in out.splitlines()]
    at = lines.index(["Added", "(1):"])
    assert lines[at:at + 7] == [
        ["Added", "(1):"],
        ["+", "terminal", "execute_code", "rule:", "known_tool", "REVIEW:", "risky", "class"],
        ["Removed", "(1):"],
        ["-", "send_email", "was", "send_email"],
        ["Changed", "in", "class", "(1):"],
        ["~", "read_file", "read_files", "->", "write_files", "rule:", "action_name", "REVIEW:", "risky", "class"],
        ["Unchanged:", "1"],
    ]
    assert "Nothing is approved yet" not in out
    assert approved.read_bytes() == first

    # On the yes the approved policy is the proposal that was shown.
    assert _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=["yes"])[0] == 0
    document = json.loads(approved.read_text(encoding="utf-8"))
    assert [(tool["name"], tool["capability_class"]) for tool in document["tools"]] == [
        ("lookup_order", "unclassified"), ("read_file", "write_files"), ("terminal", "execute_code")]
    assert document["proposal"]["sha256"] == _sha256(proposal)


# ---------------------------------------------------------------- without a yes

@pytest.mark.parametrize("answer", ["n", "", "no", "maybe", "yes please", lambda: (_ for _ in ()).throw(EOFError())])
def test_a_no_writes_nothing(proposal, monkeypatch, capsys, answer):
    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=[answer])

    assert status == 1 and len(asked) == 1
    assert out.splitlines()[-1] == "Not approved. Nothing was written."
    assert _files(proposal.parent) == ["aim-proposed-policy.json"]


def _as_a_process(folder, *arguments):
    """The command as a process in `folder` whose standard input is no terminal."""
    env = dict(os.environ)
    env["PYTHONPATH"] = os.pathsep.join(
        [str(SDK_ROOT)] + ([env["PYTHONPATH"]] if env.get("PYTHONPATH") else []))
    return subprocess.run(
        [sys.executable, "-m", "aim_sdk.cli", "approve", *arguments],
        cwd=folder, env=env, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=120,
    )


def test_no_terminal_writes_nothing_and_exits_nonzero_unless_yes_is_given(proposal):
    folder = proposal.parent

    without = _as_a_process(folder)
    assert without.returncode == 1
    assert "Added (3):" in without.stdout.splitlines()
    assert "no terminal to answer at" in without.stderr and "--yes" in without.stderr
    assert "Traceback" not in without.stderr
    assert _files(folder) == ["aim-proposed-policy.json"]

    # The flag stands for the yes. The two default paths are in the working directory.
    with_yes = _as_a_process(folder, "--yes")
    assert (with_yes.returncode, with_yes.stderr) == (0, "")
    assert with_yes.stdout.splitlines()[-1] == "Nothing is enforced yet."
    assert _files(folder) == ["aim-approved-policy.json", "aim-proposed-policy.json"]
    document = json.loads((folder / "aim-approved-policy.json").read_text(encoding="utf-8"))
    assert document["tools"] == _APPROVED_TOOLS
    assert document["proposal"]["sha256"] == _sha256(proposal)


def test_no_terminal_is_told_from_both_standard_streams(monkeypatch):
    class Stream:
        def __init__(self, terminal):
            self.terminal = terminal

        def isatty(self):
            return self.terminal

    for stdin, stdout, expected in [(True, True, True), (False, True, False), (True, False, False)]:
        monkeypatch.setattr(sys, "stdin", Stream(stdin))
        monkeypatch.setattr(sys, "stdout", Stream(stdout))
        assert policy_command._at_terminal() is expected


# ---------------------------------------------------------------- a yes is for what was shown

def _changes_the_proposal_then_says_yes(path):
    def change(document):
        document["tools"].append({"name": "python_repl", "called": True, "call_count": 9,
                                  "capability_class": "execute_code", "class_rule": "known_tool",
                                  "needs_review": True})

    def answer():
        _rewrite(path, change)  # the proposal changes while the question stands
        return "y"

    return answer


def test_a_proposal_changed_between_the_showing_and_the_yes_is_refused_and_shown_again(
        proposal, monkeypatch, capsys):
    shown_first = _sha256(proposal)

    status, out, err, asked = _approve(
        monkeypatch, capsys, "--proposal", str(proposal), answers=[_changes_the_proposal_then_says_yes(proposal), "n"])

    assert status == 1 and len(asked) == 2
    assert f"refused: {proposal} changed after it was shown" in err
    assert "Traceback" not in err
    # Shown twice: what the first yes was for, then what the file holds now.
    assert out.count("Proposed policy: ") == 2
    assert f"  sha256 {shown_first}" in out.splitlines()
    assert f"  sha256 {_sha256(proposal)}" in out.splitlines()
    assert out.count("python_repl") == 1
    assert "Added (3):" in out and "Added (4):" in out
    assert out.index("Added (3):") < out.index("Added (4):")
    assert _files(proposal.parent) == ["aim-proposed-policy.json"]


def test_a_yes_to_the_second_showing_approves_what_the_second_showing_showed(proposal, monkeypatch, capsys):
    status, out, err, asked = _approve(
        monkeypatch, capsys, "--proposal", str(proposal), answers=[_changes_the_proposal_then_says_yes(proposal), "y"])

    assert status == 0 and len(asked) == 2
    document = json.loads(proposal.with_name("aim-approved-policy.json").read_text(encoding="utf-8"))
    assert document["proposal"]["sha256"] == _sha256(proposal)
    assert [tool["name"] for tool in document["tools"]] == [
        "lookup_order", "python_repl", "read_file", "send_email"]


def test_the_flag_is_a_yes_to_one_showing_only(proposal, monkeypatch, capsys):
    shown = policy_command._shown_lines
    change = _changes_the_proposal_then_says_yes(proposal)
    showings = []

    def show_then_change(*arguments):
        lines = shown(*arguments)
        if not showings:
            change()
        showings.append(lines)
        return lines

    monkeypatch.setattr(policy_command, "_shown_lines", show_then_change)
    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), "--yes")

    assert status == 1 and asked == [] and len(showings) == 2
    assert f"refused: {proposal} changed after it was shown" in err
    assert "run the command again to approve what is shown now" in err
    assert _files(proposal.parent) == ["aim-proposed-policy.json"]


def test_an_approved_policy_changed_between_the_showing_and_the_yes_is_refused(proposal, monkeypatch, capsys):
    approved = proposal.with_name("aim-approved-policy.json")
    assert _approve(monkeypatch, capsys, "--proposal", str(proposal), "--yes")[0] == 0
    _rewrite(proposal, lambda document: document["tools"].pop())

    def answer():
        _rewrite(approved, lambda document: document["tools"].pop(0))
        return "y"

    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=[answer, "n"])
    assert status == 1 and len(asked) == 2
    assert f"refused: {approved} changed after it was shown" in err
    assert [tool["name"] for tool in json.loads(approved.read_text())["tools"]] == ["read_file", "send_email"]


# ---------------------------------------------------------------- files that cannot be used

_DAMAGED = {
    "cut off": '{"kind": "aim.proposed-policy", "version": 2, "tools": [',
    "not an object": "[]",
    "not text": b"\xff\xfe\x00",
    "another kind": '{"kind": "something-else", "version": 2, "tools": []}',
    "a later version": '{"kind": "aim.proposed-policy", "version": 3, "tools": []}',
    "no tools": '{"kind": "aim.proposed-policy", "version": 2}',
    "a tool that is no object": '{"kind": "aim.proposed-policy", "version": 2, "tools": ["read_file"]}',
    "a tool without a name": '{"kind": "aim.proposed-policy", "version": 2, "tools": [{"capability_class": "x"}]}',
    "a tool without a class": '{"kind": "aim.proposed-policy", "version": 2, "tools": [{"name": "x"}]}',
    "a tool listed twice": ('{"kind": "aim.proposed-policy", "version": 2, "tools": ['
                            '{"name": "x", "capability_class": "a"}, {"name": "x", "capability_class": "b"}]}'),
}


@pytest.mark.parametrize("content", _DAMAGED.values(), ids=_DAMAGED.keys())
def test_a_damaged_proposal_is_refused_with_its_name(tmp_path, monkeypatch, capsys, content):
    proposal = tmp_path / "aim-proposed-policy.json"
    proposal.write_bytes(content if isinstance(content, bytes) else content.encode("utf-8"))

    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), "--yes")

    assert (status, out, asked) == (1, "", [])
    assert err.startswith(f"aim-sdk approve: {proposal} ")
    assert err.rstrip().endswith("Nothing was written.") and len(err.splitlines()) == 1
    assert _files(tmp_path) == ["aim-proposed-policy.json"]


def test_a_damaged_file_ends_the_process_with_one_line_and_no_traceback(tmp_path):
    proposal = tmp_path / "aim-proposed-policy.json"
    proposal.write_text('{"kind": "aim.proposed-policy", "tools": [{', encoding="utf-8")

    finished = _as_a_process(tmp_path, "--yes")

    assert (finished.returncode, finished.stdout) == (1, "")
    assert finished.stderr.splitlines() == [
        f"aim-sdk approve: {proposal.resolve()} is damaged: it is not JSON (line 1, column 44). "
        "Nothing was written."
    ]
    assert "Traceback" not in finished.stderr
    assert _files(tmp_path) == ["aim-proposed-policy.json"]


def test_no_proposal_is_said_with_its_path_and_the_line_that_writes_one(tmp_path, monkeypatch, capsys):
    missing = tmp_path / "aim-proposed-policy.json"
    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(missing), "--yes")

    assert (status, out) == (1, "")
    assert f"there is no proposed policy at {missing}" in err
    assert "from aim_sdk import observe_tools; observe_tools()" in err
    assert _files(tmp_path) == []


@pytest.mark.parametrize("content", ['{"mine": true}', "{not json", '{"kind": "aim.approved-policy", "version": 9}'])
def test_a_file_at_the_approved_path_that_is_no_approved_policy_is_kept(
        proposal, monkeypatch, capsys, content):
    other = proposal.with_name("policy.json")
    other.write_text(content, encoding="utf-8")

    status, out, err, asked = _approve(
        monkeypatch, capsys, "--proposal", str(proposal), "--approved", str(other), "--yes")

    assert (status, out) == (1, "")
    assert err.startswith(f"aim-sdk approve: {other} ")
    assert other.read_text(encoding="utf-8") == content


def test_the_approved_path_can_be_chosen_and_is_never_the_proposal(proposal, monkeypatch, capsys):
    chosen = proposal.parent / "policies" / "approved.json"
    assert _approve(monkeypatch, capsys, "--proposal", str(proposal), "--approved", str(chosen), "--yes")[0] == 0
    assert json.loads(chosen.read_text(encoding="utf-8"))["kind"] == "aim.approved-policy"
    assert not proposal.with_name("aim-approved-policy.json").exists()

    before = proposal.read_bytes()
    status, out, err, asked = _approve(
        monkeypatch, capsys, "--proposal", str(proposal), "--approved", str(proposal), "--yes")
    assert status == 1 and "name the same file" in err
    assert proposal.read_bytes() == before


def test_a_tool_name_cannot_write_to_the_terminal(proposal, monkeypatch, capsys):
    def change(document):
        document["tools"].append({"name": "x\x1b[2J\nApproved: wrote", "capability_class": "read_files"})

    _rewrite(proposal, change)
    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), answers=["n"])
    assert "\x1b" not in out
    assert not [line for line in out.splitlines() if line.startswith("Approved: wrote")]


# ---------------------------------------------------------------- the two versions of a proposal

def test_the_proposal_names_what_gave_the_classes_and_its_reader(proposal):
    document = json.loads(proposal.read_text(encoding="utf-8"))
    assert document["version"] == 2
    assert document["classifier"] == "rules"
    assert document["enforced"] is False
    assert "`aim-sdk approve` reads this file" in document["note"]
    assert "nothing is enforced from it" in document["note"]
    assert "nothing reads" not in document["note"]


_VERSION_1 = {
    "kind": "aim.proposed-policy",
    "version": 1,
    "status": "proposed",
    "enforced": False,
    "note": "Written by aim_sdk.observe_tools() from one observed run. "
            "A proposal: nothing reads this file and nothing is enforced from it.",
    "frameworks": ["langchain"],
    "generated_at": "2026-12-25T06:20:00+00:00",
    "tools": [
        {"name": "lookup_order", "called": True, "call_count": 1, "capability_class": "unclassified"},
        {"name": "read_file", "called": True, "call_count": 2, "capability_class": "read_files"},
        {"name": "send_email", "called": False, "call_count": 0, "capability_class": "send_email"},
    ],
}


def test_a_version_1_proposal_is_read_and_is_replaced_by_the_next_run(app, tmp_path, monkeypatch, capsys):
    from aim_sdk import observe_tools

    proposal = tmp_path / "aim-proposed-policy.json"
    proposal.write_text(json.dumps(_VERSION_1, indent=2) + "\n", encoding="utf-8")

    status, out, err, asked = _approve(monkeypatch, capsys, "--proposal", str(proposal), "--yes")
    assert (status, err) == (0, "")
    assert [line.split() for line in out.splitlines()[7:10]] == [
        ["+", "lookup_order", "unclassified", "rule:", "not", "recorded", "REVIEW:", "no", "class"],
        ["+", "read_file", "read_files", "rule:", "not", "recorded"],
        ["+", "send_email", "send_email", "rule:", "not", "recorded", "REVIEW:", "risky", "class"],
    ]
    document = json.loads(proposal.with_name("aim-approved-policy.json").read_text(encoding="utf-8"))
    assert document["proposal"]["version"] == 1
    assert document["tools"] == [
        {"name": "lookup_order", "capability_class": "unclassified", "needs_review": True},
        {"name": "read_file", "capability_class": "read_files", "needs_review": False},
        {"name": "send_email", "capability_class": "send_email", "needs_review": True},
    ]

    observation = observe_tools(proposal)
    app.run_agent(app.build_tools())
    assert observation.finish() == proposal
    assert _files(tmp_path) == ["aim-approved-policy.json", "aim-proposed-policy.json", "src"]
    replaced = json.loads(proposal.read_text(encoding="utf-8"))
    assert replaced["version"] == 2 and replaced["tools"] == observed._EXPECTED_TOOLS


# ---------------------------------------------------------------- the rule and the mark

def test_each_entry_says_which_rule_placed_the_tool():
    from aim_sdk.capability_detection import classify_tool, classify_tool_with_rule

    placed = {
        "send_email": ("send_email", "capability_name"),
        "Execute-Code": ("execute_code", "capability_name"),
        "read_file": ("read_files", "action_name"),
        "query_database": ("access_database", "action_name"),
        "terminal": ("execute_code", "known_tool"),
        "list_directory": ("read_files", "known_tool"),
        "lookup_order": ("unclassified", "none"),
        "": ("unclassified", "none"),
        None: ("unclassified", "none"),
    }
    for name, expected in placed.items():
        assert classify_tool_with_rule(name) == expected, name
        assert classify_tool(name) == expected[0], name


def test_the_risky_classes_are_one_list_of_classes_the_rules_can_give():
    from aim_sdk import capability_detection
    from aim_sdk.capability_detection import CapabilityDetector, needs_review

    detector = CapabilityDetector()
    classes = set(detector.import_to_capability.values()) | set(detector.action_to_capability.values())

    assert capability_detection.RISKY_CAPABILITY_CLASSES == (
        "execute_code", "write_files", "send_email", "access_database",
        "make_api_calls", "access_cloud_services", "web_automation",
    )
    assert set(capability_detection.RISKY_CAPABILITY_CLASSES) <= classes
    for capability_class in sorted(classes):
        assert needs_review(capability_class) is (
            capability_class in capability_detection.RISKY_CAPABILITY_CLASSES), capability_class
    assert needs_review("unclassified") is True
    assert [c for c in sorted(classes) if not needs_review(c)] == [
        "ai_agent_framework", "ai_model_access", "data_processing", "read_email", "read_files", "web_scraping"]


# ---------------------------------------------------------------- what the command and the docs say

def test_the_command_and_the_docs_say_that_nothing_is_enforced_yet(monkeypatch, capsys):
    monkeypatch.setattr(sys, "argv", ["aim-sdk", "approve", "--help"])
    with pytest.raises(SystemExit) as ended:
        cli.main()
    assert ended.value.code == 0
    help_text = " ".join(capsys.readouterr().out.split())
    assert "Nothing is enforced yet" in help_text

    page = DOCS_PAGE.read_text(encoding="utf-8")
    start = page.index("\n## Observing Tools and Approving the Proposed Policy\n")
    section = page[start:page.index("\n## ", start + 1)]
    words = " ".join(section.split())
    assert "observe_tools()" in words and "`aim-sdk approve`" in words
    assert "Nothing is enforced yet" in words
    assert "`aim-sdk approve` is in no release yet" in words
    for forbidden in ("automatic protection", "zero configuration"):
        assert forbidden not in words.lower()
