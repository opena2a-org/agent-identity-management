"""
One line, ``observe_tools()``, observes the tools a LangChain application
registered and writes a proposed capability policy when the run ends.

The application below registers three tools by subclassing
``langchain_core.tools.BaseTool`` and calls two of them through ``invoke``.
Its tool code is the same with and without the line.

With ``langchain-core`` installed (the ``langchain`` extra) the tests run
against it. Without it they run against the stand-in written by
``_STAND_IN_TOOLS``: a ``langchain_core.tools.BaseTool`` with the same tool
boundary (``__init__``, ``invoke`` -> ``run``, ``ainvoke`` -> ``arun``), which is
all the hook touches.
"""

import asyncio
import importlib
import importlib.util
import json
import os
import re
import subprocess
import sys
from pathlib import Path

import pytest

SDK_ROOT = Path(__file__).resolve().parents[1]

_REAL_LANGCHAIN = importlib.util.find_spec("langchain_core") is not None

_STAND_IN_TOOLS = '''
"""A stand-in for langchain_core.tools: the tool boundary and nothing else."""


class BaseTool:
    name = ""
    description = ""

    def __init__(self, **kwargs):
        for key, value in kwargs.items():
            setattr(self, key, value)

    def _call(self, tool_input):
        if isinstance(tool_input, dict):
            return self._run(**tool_input)
        return self._run(tool_input)

    def run(self, tool_input, **kwargs):
        return self._call(tool_input)

    async def arun(self, tool_input, **kwargs):
        return self._call(tool_input)

    def invoke(self, input, config=None, **kwargs):
        return self.run(input, **kwargs)

    async def ainvoke(self, input, config=None, **kwargs):
        return await self.arun(input, **kwargs)
'''

# The application. Three registered tools; a run calls read_file twice and
# lookup_order once, and never send_email.
_APPLICATION = '''
from langchain_core.tools import BaseTool


class ReadFile(BaseTool):
    name: str = "read_file"
    description: str = "Read a file and return its text."

    def _run(self, path: str) -> str:
        return "contents of " + path


class SendEmail(BaseTool):
    name: str = "send_email"
    description: str = "Send an email."

    def _run(self, to: str) -> str:
        return "sent to " + to


class LookupOrder(BaseTool):
    name: str = "lookup_order"
    description: str = "Look up an order by its number."

    def _run(self, number: str) -> str:
        return "order " + number + " is shipped"


def build_tools():
    return [ReadFile(), SendEmail(), LookupOrder()]


def run_agent(tools):
    by_name = {tool.name: tool for tool in tools}
    return [
        by_name["read_file"].invoke({"path": "a.txt"}),
        by_name["lookup_order"].invoke({"number": "17"}),
        by_name["read_file"].invoke({"path": "b.txt"}),
    ]
'''

_EXPECTED_RESULTS = ["contents of a.txt", "order 17 is shipped", "contents of b.txt"]

_EXPECTED_TOOLS = [
    {"name": "lookup_order", "called": True, "call_count": 1, "capability_class": "unclassified",
     "class_rule": "none", "needs_review": True},
    {"name": "read_file", "called": True, "call_count": 2, "capability_class": "read_files",
     "class_rule": "action_name", "needs_review": False},
    {"name": "send_email", "called": False, "call_count": 0, "capability_class": "send_email",
     "class_rule": "capability_name", "needs_review": True},
]


def _write_sources(folder: Path) -> Path:
    """Write the application, and the stand-in when langchain-core is absent."""
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "observed_app.py").write_text(_APPLICATION, encoding="utf-8")
    if not _REAL_LANGCHAIN:
        package = folder / "langchain_core"
        package.mkdir()
        (package / "__init__.py").write_text("", encoding="utf-8")
        (package / "tools.py").write_text(_STAND_IN_TOOLS, encoding="utf-8")
    return folder


@pytest.fixture
def app(tmp_path, monkeypatch):
    """The application module, imported fresh; nothing of it outlives the test."""
    folder = _write_sources(tmp_path / "src")
    monkeypatch.syspath_prepend(str(folder))
    before = set(sys.modules)
    importlib.invalidate_caches()
    module = importlib.import_module("observed_app")
    yield module
    from aim_sdk import tool_observation

    if tool_observation._current is not None:
        tool_observation._current.stop()
    for name in set(sys.modules) - before:
        if name == "observed_app" or (
            not _REAL_LANGCHAIN and name.split(".")[0] == "langchain_core"
        ):
            del sys.modules[name]


def _base_tool_methods():
    from langchain_core.tools import BaseTool

    return {name: BaseTool.__dict__.get(name) for name in ("__init__", "run", "arun")}


def test_three_registered_tools_two_called_are_written_as_a_proposal(app, tmp_path, capsys):
    from aim_sdk import observe_tools

    policy = tmp_path / "proposed-policy.json"
    assert not policy.exists()

    observation = observe_tools(policy)  # the one line
    results = app.run_agent(app.build_tools())

    # No call was refused, delayed for a server or changed.
    assert results == _EXPECTED_RESULTS
    # The file is written when the run ends, not while it runs.
    assert not policy.exists()

    assert observation.finish() == policy
    document = json.loads(policy.read_text(encoding="utf-8"))
    assert document["tools"] == _EXPECTED_TOOLS
    assert document["kind"] == "aim.proposed-policy"
    assert document["status"] == "proposed"
    assert document["enforced"] is False
    assert document["frameworks"] == ["langchain"]

    lines = [line for line in capsys.readouterr().out.splitlines() if line.strip()]
    assert len(lines) == 1, lines
    assert str(policy) in lines[0]
    assert "Nothing is enforced yet." in lines[0]
    assert "3 registered tool(s), 2 called" in lines[0]


def test_without_the_line_no_file_and_identical_results(app, tmp_path, capsys):
    from aim_sdk import observe_tools

    untouched = _base_tool_methods()

    # Without the line.
    plain_results = app.run_agent(app.build_tools())
    assert plain_results == _EXPECTED_RESULTS
    assert _base_tool_methods() == untouched
    assert list(tmp_path.glob("*.json")) == []
    assert list(Path.cwd().glob("*.json")) == []
    assert capsys.readouterr().out == ""

    # With it: the same results, and the framework is as it was afterwards.
    observation = observe_tools(tmp_path / "proposed-policy.json")
    assert _base_tool_methods() != untouched
    assert app.run_agent(app.build_tools()) == plain_results
    observation.finish()
    assert _base_tool_methods() == untouched

    # After the observation ended nothing is counted or written again.
    (tmp_path / "proposed-policy.json").unlink()
    assert app.run_agent(app.build_tools()) == plain_results
    assert list(tmp_path.glob("*.json")) == []


def test_a_tool_error_reaches_the_caller_unchanged_and_is_counted(app, tmp_path):
    from langchain_core.tools import BaseTool

    from aim_sdk import observe_tools

    class Failing(BaseTool):
        name: str = "fails"
        description: str = "Always fails."

        def _run(self, reason: str) -> str:
            raise RuntimeError("the tool's own error: " + reason)

    observation = observe_tools(tmp_path / "p.json")
    tool = Failing()
    with pytest.raises(RuntimeError, match="the tool's own error: disk"):
        tool.invoke({"reason": "disk"})
    assert observation.entries() == [
        {"name": "fails", "called": True, "call_count": 1, "capability_class": "unclassified",
         "class_rule": "none", "needs_review": True},
    ]


def test_tools_created_before_the_line_and_async_calls_are_listed(app, tmp_path):
    from aim_sdk import observe_tools

    tools = app.build_tools()  # registered before the line runs
    observation = observe_tools(tmp_path / "p.json")
    by_name = {tool.name: tool for tool in tools}

    result = asyncio.run(by_name["send_email"].ainvoke({"to": "ops@example.com"}))
    assert result == "sent to ops@example.com"

    counts = {entry["name"]: entry["call_count"] for entry in observation.entries()}
    assert counts == {"lookup_order": 0, "read_file": 0, "send_email": 1}


def test_a_second_call_returns_the_active_observation(app, tmp_path):
    from aim_sdk import observe_tools

    first = observe_tools(tmp_path / "p.json")
    assert observe_tools(tmp_path / "other.json") is first
    app.run_agent(app.build_tools())
    first.finish()
    assert first.finish() == tmp_path / "p.json"  # runs once
    assert not (tmp_path / "other.json").exists()
    assert [entry["call_count"] for entry in json.loads((tmp_path / "p.json").read_text())["tools"]] == [1, 2, 0]


def test_a_file_that_is_not_a_proposal_is_kept(app, tmp_path):
    from aim_sdk import observe_tools

    target = tmp_path / "policy.json"
    target.write_text('{"mine": true}', encoding="utf-8")

    observation = observe_tools(target)
    app.run_agent(app.build_tools())
    written = observation.finish()

    assert json.loads(target.read_text(encoding="utf-8")) == {"mine": True}
    assert written == tmp_path / "policy.1.json"
    assert json.loads(written.read_text(encoding="utf-8"))["tools"] == _EXPECTED_TOOLS

    # An earlier proposal is replaced by the next run.
    again = observe_tools(written)
    app.build_tools()
    assert again.finish() == written
    assert [e["call_count"] for e in json.loads(written.read_text(encoding="utf-8"))["tools"]] == [0, 0, 0]


def test_the_file_is_written_when_the_process_ends(tmp_path):
    """The whole path as a developer runs it: one line, one run, a file at exit."""
    folder = _write_sources(tmp_path / "src")
    script = folder / "main.py"
    body = (
        "import observed_app\n"
        "{line}"
        "print(observed_app.run_agent(observed_app.build_tools()))\n"
    )
    env = dict(os.environ)
    env["PYTHONPATH"] = os.pathsep.join(
        [str(folder), str(SDK_ROOT)] + ([env["PYTHONPATH"]] if env.get("PYTHONPATH") else [])
    )

    def run(line, cwd):
        cwd.mkdir()
        script.write_text(body.format(line=line), encoding="utf-8")
        return subprocess.run(
            [sys.executable, str(script)],
            cwd=cwd, env=env, capture_output=True, text=True, timeout=120,
        )

    without = run("", tmp_path / "without")
    assert without.returncode == 0, without.stderr
    assert list((tmp_path / "without").iterdir()) == []

    with_line = run("from aim_sdk import observe_tools; observe_tools()\n", tmp_path / "with")
    assert with_line.returncode == 0, with_line.stderr
    policy = (tmp_path / "with" / "aim-proposed-policy.json").resolve()
    assert [p.name for p in (tmp_path / "with").iterdir()] == ["aim-proposed-policy.json"]
    assert json.loads(policy.read_text(encoding="utf-8"))["tools"] == _EXPECTED_TOOLS

    # The application's own output is the same; the SDK adds its one line after it.
    assert without.stdout.splitlines() == [repr(_EXPECTED_RESULTS)]
    out = with_line.stdout.splitlines()
    assert out[0] == without.stdout.splitlines()[0]
    assert len(out) == 2, out
    assert out[1].startswith("AIM: wrote a proposed capability policy to ")
    assert "aim-proposed-policy.json" in out[1]
    assert out[1].endswith("Nothing is enforced yet.")


def test_classes_come_from_capability_detection_and_nothing_is_guessed():
    from aim_sdk.capability_detection import CapabilityDetector, classify_tool

    detector = CapabilityDetector()
    classes = set(detector.import_to_capability.values()) | set(detector.action_to_capability.values())

    assert classify_tool("read_file") == "read_files"
    assert classify_tool("Send-Email") == "send_email"
    assert classify_tool("query_database") == "access_database"
    assert classify_tool("execute_code") == "execute_code"
    assert classify_tool("terminal") == "execute_code"
    for name in ("read_file", "Send-Email", "query_database", "execute_code", "terminal"):
        assert classify_tool(name) in classes

    # A name that only resembles a known one is not placed.
    for name in ("lookup_order", "read_customer_file", "email", "search", "", None, 7):
        assert classify_tool(name) == "unclassified"


def test_no_sdk_module_reads_the_proposal():
    """The proposal has one writer and one reader, the module of `aim-sdk approve`:
    only those two name it."""
    naming = sorted(
        path.relative_to(SDK_ROOT).as_posix()
        for path in (SDK_ROOT / "aim_sdk").rglob("*.py")
        if "aim-proposed-policy" in path.read_text(encoding="utf-8")
        or "aim.proposed-policy" in path.read_text(encoding="utf-8")
    )
    assert naming == ["aim_sdk/policy_command.py", "aim_sdk/tool_observation.py"]


# Every way a module could come to the proposal or to the approved policy: the
# two file names, the two kinds, the constants and readers of the two modules
# that hold them, and an import of either module.
_POLICY_FILE_NAMES = (
    "aim-proposed-policy", "aim.proposed-policy", "aim-approved-policy", "aim.approved-policy",
    "policy_command", "PROPOSED_POLICY", "APPROVED_POLICY", "load_proposal", "load_approved",
)
_IMPORTS_A_POLICY_MODULE = re.compile(
    r"^\s*(?:from|import)\s+\S*(?:tool_observation|policy_command)\b", re.MULTILINE)


@pytest.mark.parametrize("module", [
    "enforcement.py", "decision.py", "strict_mode.py", "decorators.py", "auto_hooks.py",
])
def test_no_module_that_decides_a_call_reads_either_policy_file(module):
    """Nothing is enforced yet: the modules a call passes through read neither
    the proposal nor the approved policy."""
    source = (SDK_ROOT / "aim_sdk" / module).read_text(encoding="utf-8")
    assert [name for name in _POLICY_FILE_NAMES if name in source] == []
    assert _IMPORTS_A_POLICY_MODULE.findall(source) == []
