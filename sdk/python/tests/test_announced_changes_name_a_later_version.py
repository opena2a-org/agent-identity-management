"""
A warning that announces a change for a version must name a version after the
one that prints it.

2.0.0 announced two changes "in aim-sdk 3.0.0": the block when AIM cannot be
reached and no enforcement mode is known, and the typed return of
``verify_capability``. 3.0.0 was cut without either, so with the old text the
3.0.0 release printed "Starting in aim-sdk 3.0.0 this case will block" while
running the action. Each announcement is read here from the code that prints
it and held to the VERSION file.
"""
import re
import warnings
from pathlib import Path

import aim_sdk.client as client_module
from aim_sdk.decision import (
    EnforcementMode,
    ModeSource,
    Outcome,
    UnknownSource,
    VerificationDecision,
)
from aim_sdk.enforcement import evaluate

SDK_ROOT = Path(__file__).resolve().parent.parent
VERSION = (SDK_ROOT / "VERSION").read_text(encoding="utf-8").strip()
ANNOUNCED = re.compile(r"aim-sdk (\d+)\.(\d+)\.(\d+)")


def _as_tuple(text):
    return tuple(int(part) for part in text.split("."))


def _announced_versions(message):
    return [tuple(int(part) for part in found) for found in ANNOUNCED.findall(message)]


def _pending_change_messages():
    """Every pending-change text evaluate() can give, over all its cells."""
    messages = []
    for outcome in Outcome:
        for mode in EnforcementMode:
            for source in UnknownSource:
                decision = VerificationDecision(
                    outcome=outcome,
                    mode=mode,
                    mode_source=ModeSource.RESPONSE,
                    reason="connection refused",
                    unknown_source=source,
                )
                verdict = evaluate(decision, strict_override=False, what="'db:read'")
                if verdict.pending_change:
                    messages.append(verdict.pending_change)
    assert messages, (
        "no cell of evaluate() carries a pending change; this test must read the "
        "announcement from where it now lives"
    )
    return messages


def _legacy_return_message(monkeypatch):
    """The text the once-per-process warning about the dict return carries."""
    monkeypatch.setattr(client_module, "_WARNED_LEGACY_RETURN", False)
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        client_module.AIMClient._warn_legacy_return_shape(object())
    messages = [str(w.message) for w in caught if issubclass(w.category, DeprecationWarning)]
    assert len(messages) == 1, f"expected one DeprecationWarning, got {messages!r}"
    return messages[0]


def test_the_block_is_announced_for_a_version_after_this_one():
    announced = [v for m in _pending_change_messages() for v in _announced_versions(m)]
    assert announced, "the pending change names no aim-sdk version"
    for version in announced:
        assert version > _as_tuple(VERSION), (
            f"aim-sdk {VERSION} announces the block for {'.'.join(map(str, version))}, "
            "which is not a later version"
        )


def test_the_typed_return_is_announced_for_a_version_after_this_one(monkeypatch):
    announced = _announced_versions(_legacy_return_message(monkeypatch))
    assert announced, "the deprecation warning names no aim-sdk version"
    for version in announced:
        assert version > _as_tuple(VERSION), (
            f"aim-sdk {VERSION} announces the typed return for "
            f"{'.'.join(map(str, version))}, which is not a later version"
        )


def test_both_announcements_name_the_same_version(monkeypatch):
    block = {v for m in _pending_change_messages() for v in _announced_versions(m)}
    typed = set(_announced_versions(_legacy_return_message(monkeypatch)))
    assert block == typed, f"the block names {block}, the typed return names {typed}"
