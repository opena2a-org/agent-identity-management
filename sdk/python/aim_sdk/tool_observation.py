"""
AIM SDK - Tool Observation and the Proposed Capability Policy

One line observes the tools an application registered with its framework::

    from aim_sdk import observe_tools; observe_tools()

The hook is taken at the framework's tool boundary (LangChain's ``BaseTool``),
so the application's own tool code is not edited. It records which tools exist
and how often each one was called. It consults no policy, asks no server and
never refuses or changes a call.

When the run ends the SDK writes a proposed capability policy: one entry for
each registered tool with its name, whether it was called, how many times, the
capability class ``capability_detection.classify_tool`` gives it, the rule that
placed it there (``class_rule``) and whether a person should look at it before
approving (``needs_review``: the class is a risky one, or there is none). A
tool that cannot be placed is listed as ``"unclassified"``.

The file is a proposal. The command ``aim-sdk approve`` reads it
(``policy_command.py``): it shows how the proposal differs from the approved
policy and, on a yes, records it as approved. Nothing is enforced from it.
"""

import atexit
import contextvars
import json
import os
import tempfile
import threading
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Tuple, Union

from .capability_detection import classify_tool_with_rule, needs_review

__all__ = [
    "DEFAULT_PROPOSED_POLICY_FILE",
    "PROPOSED_POLICY_CLASSIFIER",
    "PROPOSED_POLICY_KIND",
    "PROPOSED_POLICY_VERSION",
    "ToolObservation",
    "observe_tools",
]

# Written in the working directory of the run unless observe_tools() is given a path.
DEFAULT_PROPOSED_POLICY_FILE = "aim-proposed-policy.json"

# The ``kind`` of the document. A file with this kind was written by the SDK
# and is replaced by the next run; any other file at the path is left alone.
PROPOSED_POLICY_KIND = "aim.proposed-policy"
# Version 2 added ``classifier`` to the document and ``class_rule`` and
# ``needs_review`` to each tool. A version 1 file is still a proposal: the next
# run replaces it, and ``aim-sdk approve`` reads it.
PROPOSED_POLICY_VERSION = 2

# What gave the tools their classes: the three exact-match rules of
# ``capability_detection.classify_tool``. No model is asked.
PROPOSED_POLICY_CLASSIFIER = "rules"

# The names of the tools being called in the current context. A tool that
# wraps another tool of the same name (AIMToolWrapper) crosses the boundary
# twice for one call; the inner crossing is not counted again.
_active_calls: "contextvars.ContextVar[Tuple[str, ...]]" = contextvars.ContextVar(
    "aim_sdk_tool_observation_active_calls", default=()
)

_current: Optional["ToolObservation"] = None
_current_lock = threading.Lock()


def _tool_name(tool: Any) -> str:
    name = getattr(tool, "name", None)
    if isinstance(name, str) and name:
        return name
    return type(tool).__name__


class ToolObservation:
    """
    The record of one observed run: the registered tools and their call counts.

    ``observe_tools()`` returns the active one. The record is written when the
    process ends; ``finish()`` writes it earlier, and ``stop()`` removes the
    hooks without writing.
    """

    def __init__(self, path: Union[str, "os.PathLike[str]", None] = None):
        chosen = os.fspath(path) if path is not None else DEFAULT_PROPOSED_POLICY_FILE
        # Resolved now: the application may change its working directory later.
        self.path = Path(os.path.abspath(os.path.expanduser(chosen)))
        self.frameworks: List[str] = []
        self.written_path: Optional[Path] = None
        self._calls: Dict[str, int] = {}
        self._lock = threading.Lock()
        self._unhooks: List[Callable[[], None]] = []
        self._finished = False

    # -- the record, filled by the framework hooks ---------------------------

    def register_tool(self, tool: Any) -> None:
        """Record that ``tool`` is registered with the framework."""
        name = _tool_name(tool)
        with self._lock:
            self._calls.setdefault(name, 0)

    def begin_call(self, tool: Any) -> Tuple[str, ...]:
        """Record one call of ``tool``. Returns the value ``end_call`` takes."""
        name = _tool_name(tool)
        active = _active_calls.get()
        if name in active:
            return active
        with self._lock:
            self._calls[name] = self._calls.get(name, 0) + 1
        _active_calls.set(active + (name,))
        return active

    def end_call(self, previous: Tuple[str, ...]) -> None:
        _active_calls.set(previous)

    # -- the proposal ---------------------------------------------------------

    @property
    def active(self) -> bool:
        """True while a framework hook is installed."""
        return bool(self._unhooks)

    def entries(self) -> List[Dict[str, Any]]:
        """One entry for each registered tool, ordered by name."""
        with self._lock:
            calls = dict(self._calls)
        entries = []
        for name in sorted(calls):
            capability_class, rule = classify_tool_with_rule(name)
            entries.append({
                "name": name,
                "called": calls[name] > 0,
                "call_count": calls[name],
                "capability_class": capability_class,
                "class_rule": rule,
                "needs_review": needs_review(capability_class),
            })
        return entries

    def proposed_policy(self) -> Dict[str, Any]:
        """The document ``write()`` writes."""
        return {
            "kind": PROPOSED_POLICY_KIND,
            "version": PROPOSED_POLICY_VERSION,
            "status": "proposed",
            "enforced": False,
            "note": (
                "Written by aim_sdk.observe_tools() from one observed run. "
                "A proposal: the command `aim-sdk approve` reads this file, "
                "and nothing is enforced from it."
            ),
            "classifier": PROPOSED_POLICY_CLASSIFIER,
            "frameworks": list(self.frameworks),
            "generated_at": datetime.now(timezone.utc).isoformat(),
            "tools": self.entries(),
        }

    def _target(self) -> Path:
        """The path to write: ``self.path``, unless a file that is not a proposal is there."""
        candidate = self.path
        number = 0
        while candidate.exists() and not _is_proposal(candidate):
            number += 1
            candidate = self.path.with_name(f"{self.path.stem}.{number}{self.path.suffix}")
        return candidate

    def write(self) -> Path:
        """
        Write the proposed policy and return the path written.

        An earlier proposal at the path is replaced. A file there that is not
        a proposal is kept, and the proposal goes to ``<name>.1<suffix>`` (then
        ``.2``, ...) beside it.
        """
        document = json.dumps(self.proposed_policy(), indent=2) + "\n"
        target = self._target()
        target.parent.mkdir(parents=True, exist_ok=True)
        fd, temporary = tempfile.mkstemp(
            dir=str(target.parent), prefix=f".{target.name}.", suffix=".tmp"
        )
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as handle:
                handle.write(document)
            os.replace(temporary, target)
        except BaseException:
            try:
                os.unlink(temporary)
            except OSError:
                pass
            raise
        self.written_path = target
        return target

    def stop(self) -> None:
        """Remove the framework hooks. Nothing is written."""
        global _current
        unhooks, self._unhooks = self._unhooks, []
        for unhook in reversed(unhooks):
            try:
                unhook()
            except Exception:
                pass
        with _current_lock:
            if _current is self:
                _current = None
        try:
            atexit.unregister(self.finish)
        except Exception:
            pass

    def finish(self) -> Optional[Path]:
        """
        End the observation: write the proposal, print the line that names it,
        remove the hooks. Runs once; the process's exit calls it. Never raises.
        """
        if self._finished:
            return self.written_path
        self._finished = True
        was_active = self.active
        try:
            if was_active:
                target = self.write()
                tools = self.entries()
                called = sum(1 for entry in tools if entry["called"])
                _say(
                    f"AIM: wrote a proposed capability policy to {target} "
                    f"({len(tools)} registered tool(s), {called} called). "
                    "Nothing is enforced yet."
                )
        except Exception as exc:
            _say(
                f"AIM: the proposed capability policy could not be written to {self.path} "
                f"({type(exc).__name__}: {exc}). Nothing is enforced."
            )
        finally:
            self.stop()
        return self.written_path


def _is_proposal(path: Path) -> bool:
    try:
        with open(path, "r", encoding="utf-8") as handle:
            document = json.load(handle)
    except Exception:
        return False
    return isinstance(document, dict) and document.get("kind") == PROPOSED_POLICY_KIND


def _say(line: str) -> None:
    """Print one line, unless the SDK's console output was silenced with set_quiet()."""
    try:
        from .console import console

        if getattr(console, "quiet", False):
            return
    except Exception:
        pass
    try:
        print(line, flush=True)
    except Exception:
        pass


def observe_tools(path: Union[str, "os.PathLike[str]", None] = None) -> ToolObservation:
    """
    Observe the tools this application registered with its framework, and write
    a proposed capability policy when the run ends.

    Supported framework: LangChain (``langchain_core.tools.BaseTool``). Tools
    created before and after this call are both listed. No call is blocked,
    delayed for a server or changed, and no agent has to be registered.

    Args:
        path: Where to write the proposal. Default: ``aim-proposed-policy.json``
            in the working directory at the time of this call.

    Returns:
        The :class:`ToolObservation`. A second call while one is active returns
        the same object.

    Example:
        from aim_sdk import observe_tools; observe_tools()
    """
    global _current
    with _current_lock:
        if _current is not None and _current.active:
            return _current

        observation = ToolObservation(path)
        try:
            from .auto_hooks import activate_tool_observation

            observation.frameworks, observation._unhooks = activate_tool_observation(observation)
        except Exception:
            observation.frameworks, observation._unhooks = [], []

        if not observation.active:
            _say(
                "AIM: observe_tools() found no supported tool framework (LangChain is "
                "not installed). Nothing is observed and no file is written."
            )
            return observation

        _current = observation
    atexit.register(observation.finish)
    return observation
