"""
AIM SDK - ``aim-sdk approve``: the proposed capability policy becomes the approved one

``observe_tools()`` writes a proposal, ``aim-proposed-policy.json``. This
command is the one reader of that file. It shows how the proposal differs from
the approved policy (tools added, removed, and changed in class) and asks.
On a yes it writes the approved policy, ``aim-approved-policy.json``, a file of
its own kind that holds the time of the approval and the sha256 of the proposal
it came from. Without a yes nothing is written.

An approval is for what was shown. The approved policy is built from the bytes
that were read for the showing, and both files are read again after the answer:
if either changed in between, the approval is refused and the proposal is shown
again.

Where no one can answer (standard input or output is not a terminal) nothing
is written and the exit status is 1, unless ``--yes`` is given.

Nothing is enforced yet: no code in the SDK reads the approved policy, and no
call is refused, delayed or changed from either file. No server is asked and no
file of the application is edited.
"""

import hashlib
import json
import os
import sys
import tempfile
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Dict, List, NamedTuple, Optional, Tuple

from .capability_detection import UNCLASSIFIED, needs_review
from .cli import _terminal_line
from .tool_observation import (
    DEFAULT_PROPOSED_POLICY_FILE,
    PROPOSED_POLICY_CLASSIFIER,
    PROPOSED_POLICY_KIND,
    PROPOSED_POLICY_VERSION,
)

__all__ = [
    "APPROVED_POLICY_KIND",
    "APPROVED_POLICY_VERSION",
    "DEFAULT_APPROVED_POLICY_FILE",
    "PolicyFileError",
    "difference",
    "load_approved",
    "load_proposal",
    "run",
]

# Written beside the proposal unless the command is given a path.
DEFAULT_APPROVED_POLICY_FILE = "aim-approved-policy.json"

# The ``kind`` of the approved policy. A file with this kind was written by
# this command and is replaced by the next approval; any other file at the
# path is refused and left as it is.
APPROVED_POLICY_KIND = "aim.approved-policy"
APPROVED_POLICY_VERSION = 1

# The versions of a proposal this command reads. Version 1 has no
# ``class_rule`` and no ``needs_review``; the mark is worked out from the class.
_READ_PROPOSAL_VERSIONS = tuple(range(1, PROPOSED_POLICY_VERSION + 1))

NOTHING_IS_ENFORCED_YET = (
    "Nothing is enforced yet: the approved policy is a record of what you approved, "
    "and no call is refused or changed from it."
)

_NAME_COLUMN_MAX = 40


class PolicyFileError(Exception):
    """A policy file that cannot be used. The message names the file."""


class Proposal(NamedTuple):
    path: Path
    sha256: str
    document: Dict[str, Any]
    tools: List[Dict[str, Any]]


class Approved(NamedTuple):
    path: Path
    sha256: str
    document: Dict[str, Any]
    tools: List[Dict[str, Any]]


class Difference(NamedTuple):
    added: List[Dict[str, Any]]
    removed: List[Dict[str, Any]]
    changed: List[Tuple[Dict[str, Any], Dict[str, Any]]]  # (approved, proposed)
    unchanged: List[Dict[str, Any]]

    @property
    def any(self) -> bool:
        return bool(self.added or self.removed or self.changed)


# ---------------------------------------------------------------- reading

def _sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _sha256_of(path: Path) -> Optional[str]:
    """The sha256 of the file's bytes; None when there is no file to read."""
    try:
        return _sha256(path.read_bytes())
    except OSError:
        return None


def _read_document(path: Path, what: str) -> Tuple[Dict[str, Any], str]:
    try:
        data = path.read_bytes()
    except OSError as exc:
        raise PolicyFileError(f"{path} cannot be read ({exc.strerror or type(exc).__name__}).") from None
    try:
        document = json.loads(data.decode("utf-8"))
    except (UnicodeDecodeError, ValueError) as exc:
        detail = f"line {exc.lineno}, column {exc.colno}" if isinstance(exc, json.JSONDecodeError) else "not UTF-8"
        raise PolicyFileError(f"{path} is damaged: it is not JSON ({detail}).") from None
    if not isinstance(document, dict):
        raise PolicyFileError(f"{path} is not {what}: it holds no JSON object.")
    return document, _sha256(data)


def _tools_of(document: Dict[str, Any], path: Path) -> List[Dict[str, Any]]:
    tools = document.get("tools")
    if not isinstance(tools, list):
        raise PolicyFileError(f"{path} is damaged: it has no list of tools.")
    seen = set()
    for number, tool in enumerate(tools, 1):
        if not isinstance(tool, dict):
            raise PolicyFileError(f"{path} is damaged: tool {number} is not an object.")
        name, capability_class = tool.get("name"), tool.get("capability_class")
        if not isinstance(name, str) or not name:
            raise PolicyFileError(f"{path} is damaged: tool {number} has no name.")
        if not isinstance(capability_class, str) or not capability_class:
            raise PolicyFileError(
                f"{path} is damaged: tool {number} ({_terminal_line(name, 80)}) has no capability_class.")
        if name in seen:
            raise PolicyFileError(
                f"{path} is damaged: the tool {_terminal_line(name, 80)} is listed twice.")
        seen.add(name)
    return sorted(tools, key=lambda tool: tool["name"])


def _version_of(document: Dict[str, Any]) -> Any:
    version = document.get("version")
    return version if isinstance(version, int) and not isinstance(version, bool) else None


def load_proposal(path: Path) -> Proposal:
    """Read a proposal of any version this SDK wrote. Raises PolicyFileError."""
    if not path.exists():
        raise PolicyFileError(
            f"there is no proposed policy at {path}. Add the line "
            "`from aim_sdk import observe_tools; observe_tools()` to the agent and run it once.")
    document, sha256 = _read_document(path, "a proposed policy")
    if document.get("kind") != PROPOSED_POLICY_KIND:
        raise PolicyFileError(
            f'{path} is not a proposed policy: its kind is not "{PROPOSED_POLICY_KIND}".')
    if _version_of(document) not in _READ_PROPOSAL_VERSIONS:
        raise PolicyFileError(
            f"{path} is a proposed policy of a version this SDK does not read "
            f"(it reads {' and '.join(str(v) for v in _READ_PROPOSAL_VERSIONS)}).")
    return Proposal(path, sha256, document, _tools_of(document, path))


def load_approved(path: Path) -> Optional[Approved]:
    """Read the approved policy; None when nothing is approved yet. Raises PolicyFileError."""
    if not path.exists():
        return None
    document, sha256 = _read_document(path, "an approved policy")
    if document.get("kind") != APPROVED_POLICY_KIND:
        raise PolicyFileError(
            f'{path} is not an approved policy: its kind is not "{APPROVED_POLICY_KIND}". '
            "It is left as it is; name another file with --approved.")
    if _version_of(document) != APPROVED_POLICY_VERSION:
        raise PolicyFileError(
            f"{path} is an approved policy of a version this SDK does not read "
            f"(it reads {APPROVED_POLICY_VERSION}).")
    return Approved(path, sha256, document, _tools_of(document, path))


# ---------------------------------------------------------------- the difference

def difference(proposed: List[Dict[str, Any]], approved: List[Dict[str, Any]]) -> Difference:
    """What approving ``proposed`` would change in ``approved``, each part ordered by name."""
    before = {tool["name"]: tool for tool in approved}
    after = {tool["name"]: tool for tool in proposed}
    both = sorted(set(before) & set(after))
    return Difference(
        added=[after[name] for name in sorted(set(after) - set(before))],
        removed=[before[name] for name in sorted(set(before) - set(after))],
        changed=[(before[name], after[name]) for name in both
                 if before[name]["capability_class"] != after[name]["capability_class"]],
        unchanged=[after[name] for name in both
                   if before[name]["capability_class"] == after[name]["capability_class"]],
    )


def _review(capability_class: str) -> str:
    if capability_class == UNCLASSIFIED:
        return "REVIEW: no class"
    if needs_review(capability_class):
        return "REVIEW: risky class"
    return ""


def _rule(tool: Dict[str, Any]) -> str:
    rule = tool.get("class_rule")
    return f"rule: {_terminal_line(rule, 40)}" if isinstance(rule, str) and rule else "rule: not recorded"


def _line(mark: str, name: str, width: int, *columns: str) -> str:
    shown = _terminal_line(name, _NAME_COLUMN_MAX)
    return "  ".join([f"  {mark} {shown.ljust(width)}", *(c for c in columns if c)]).rstrip()


def _shown_lines(proposal: Proposal, approved_path: Path, approved: Optional[Approved],
                 found: Difference) -> List[str]:
    document = proposal.document
    names = [tool["name"] for tool in proposal.tools] + [tool["name"] for tool in found.removed]
    width = min(max((len(_terminal_line(name)) for name in names), default=0), _NAME_COLUMN_MAX)
    classifier = document.get("classifier", PROPOSED_POLICY_CLASSIFIER)

    lines = [
        f"Proposed policy: {proposal.path}",
        f"  written {_terminal_line(document.get('generated_at', 'at a time it does not give'), 60)}"
        f" by observe_tools(); classes given by: {_terminal_line(classifier, 40)}",
        f"  sha256 {proposal.sha256}",
    ]
    if approved is None:
        lines.append(f"Approved policy: {approved_path}")
        lines.append("  Nothing is approved yet: every tool of the proposal is new.")
    else:
        lines.append(f"Approved policy: {approved.path}")
        lines.append(
            f"  approved {_terminal_line(approved.document.get('approved_at', 'at a time it does not give'), 60)}")
    lines.append("")

    lines.append(f"Added ({len(found.added)}):")
    for tool in found.added:
        capability_class = tool["capability_class"]
        lines.append(_line("+", tool["name"], width, _terminal_line(capability_class, 40).ljust(22),
                           _rule(tool).ljust(24), _review(capability_class)))
    lines.append(f"Removed ({len(found.removed)}):")
    for tool in found.removed:
        lines.append(_line("-", tool["name"], width, f"was {_terminal_line(tool['capability_class'], 40)}"))
    lines.append(f"Changed in class ({len(found.changed)}):")
    for before, after in found.changed:
        capability_class = after["capability_class"]
        change = f"{_terminal_line(before['capability_class'], 40)} -> {_terminal_line(capability_class, 40)}"
        lines.append(_line("~", after["name"], width, change.ljust(22), _rule(after).ljust(24),
                           _review(capability_class)))
    lines.append(f"Unchanged: {len(found.unchanged)}")
    lines.append("")
    lines.append(NOTHING_IS_ENFORCED_YET)
    return lines


# ---------------------------------------------------------------- the approval

def _approved_document(proposal: Proposal) -> Dict[str, Any]:
    """The approved policy, from the proposal as it was read for the showing."""
    document = proposal.document
    tools = []
    for tool in proposal.tools:
        entry = {"name": tool["name"], "capability_class": tool["capability_class"]}
        if isinstance(tool.get("class_rule"), str):
            entry["class_rule"] = tool["class_rule"]
        entry["needs_review"] = needs_review(tool["capability_class"])
        tools.append(entry)
    return {
        "kind": APPROVED_POLICY_KIND,
        "version": APPROVED_POLICY_VERSION,
        "status": "approved",
        "enforced": False,
        "note": (
            "Written by `aim-sdk approve` on a developer's yes, from the proposal named below. "
            "A record of what was approved: nothing is enforced from this file yet."
        ),
        "approved_at": datetime.now(timezone.utc).isoformat(),
        "proposal": {
            "file": proposal.path.name,
            "sha256": proposal.sha256,
            "version": _version_of(document),
            "generated_at": document.get("generated_at"),
        },
        "classifier": document.get("classifier", PROPOSED_POLICY_CLASSIFIER),
        "tools": tools,
    }


def _write(path: Path, document: Dict[str, Any]) -> None:
    text = json.dumps(document, indent=2) + "\n"
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temporary = tempfile.mkstemp(dir=str(path.parent), prefix=f".{path.name}.", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(text)
        os.replace(temporary, path)
    except BaseException:
        try:
            os.unlink(temporary)
        except OSError:
            pass
        raise


def _at_terminal() -> bool:
    """True when a person can read the showing and answer it."""
    try:
        return bool(sys.stdin.isatty() and sys.stdout.isatty())
    except Exception:
        return False


def _ask() -> bool:
    """The developer's answer. Only y or yes is a yes."""
    try:
        answer = input("Approve this proposal as the policy? [y/N] ")
    except (EOFError, KeyboardInterrupt):
        print()
        return False
    return answer.strip().lower() in ("y", "yes")


def _refuse(message: str) -> int:
    print(f"aim-sdk approve: {message}", file=sys.stderr, flush=True)
    return 1


def _absolute(path: str) -> Path:
    return Path(os.path.abspath(os.path.expanduser(os.fspath(path))))


def run(proposal: Optional[str] = None, approved: Optional[str] = None, yes: bool = False) -> int:
    """
    Show how the proposal differs from the approved policy and, on a yes, write
    the approved policy.

    Args:
        proposal: The proposal to read. Default: ``aim-proposed-policy.json`` in
            the working directory.
        approved: The approved policy to compare with and to write. Default:
            ``aim-approved-policy.json`` beside the proposal.
        yes: Stands for the developer's yes; nothing is asked.

    Returns:
        0 when the proposal was approved or there is nothing to approve, 1
        otherwise. Nothing is written unless the return is 0.
    """
    proposal_path = _absolute(proposal or DEFAULT_PROPOSED_POLICY_FILE)
    approved_path = _absolute(approved) if approved else proposal_path.with_name(DEFAULT_APPROVED_POLICY_FILE)
    if approved_path == proposal_path:
        return _refuse(f"--proposal and --approved name the same file, {proposal_path}. Nothing was written.")

    refused = False
    while True:
        try:
            shown = load_proposal(proposal_path)
            current = load_approved(approved_path)
        except PolicyFileError as problem:
            return _refuse(f"{problem} Nothing was written.")
        found = difference(shown.tools, current.tools if current else [])
        print("\n".join(_shown_lines(shown, approved_path, current, found)), flush=True)

        if current is not None and not found.any:
            print("No difference: the approved policy already holds these tools and classes. Nothing was written.")
            return 0
        if refused and yes:
            return _refuse("run the command again to approve what is shown now. Nothing was written.")
        if not yes:
            if not _at_terminal():
                return _refuse(
                    "no terminal to answer at, so nothing was approved and nothing was written. "
                    "Run it in a terminal, or give --yes to approve what is shown above.")
            if not _ask():
                print("Not approved. Nothing was written.")
                return 1

        # The yes is for what was shown: both files must still be what was read.
        if _sha256_of(proposal_path) != shown.sha256:
            changed = proposal_path
        elif _sha256_of(approved_path) != (current.sha256 if current else None):
            changed = approved_path
        else:
            break
        print(f"aim-sdk approve: refused: {changed} changed after it was shown. "
              "Nothing was written. This is what it holds now:", file=sys.stderr, flush=True)
        print()
        refused = True

    try:
        _write(approved_path, _approved_document(shown))
    except OSError as exc:
        return _refuse(f"{approved_path} could not be written ({exc.strerror or type(exc).__name__}). "
                       "Nothing was approved.")
    print(f"Approved: wrote {approved_path} ({len(shown.tools)} tool(s)) "
          f"from the proposal with sha256 {shown.sha256}.")
    print("Nothing is enforced yet.")
    return 0
