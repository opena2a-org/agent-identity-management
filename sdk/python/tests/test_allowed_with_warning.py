"""
The server allows an action with a violation, such as a missing permission in
monitoring mode, and says so beside the approval. The decision and the dict
`verify_capability` returns carry it.
"""

import pytest

from aim_sdk.decision import (
    EnforcementMode,
    ModeSource,
    Outcome,
    VerificationDecision,
)
from tests.test_enforcement_matrix import ALLOW, _make_client

REASON = "Action allowed by MONITORING mode - logged for review"


@pytest.mark.parametrize(
    "extra, warned, reason",
    [
        ({"allowedWithWarning": True, "warningReason": REASON}, True, REASON),
        ({"allowedWithWarning": False}, False, None),
        ({}, False, None),  # a server that does not send the flag
        ({"allowedWithWarning": "yes"}, False, None),
    ],
)
def test_the_answer_of_an_allowed_action_carries_the_warning(extra, warned, reason):
    client = _make_client(ALLOW, {"exec_reports": 0, "result_reports": 0}, wire_mode="monitoring")
    answer = client.session.request

    def with_extra(method, url, **kwargs):
        response = answer(method, url, **kwargs)
        response._payload.update(extra)
        return response

    client.session.request = with_extra

    result = client.verify_capability(capability="flights:book")

    assert result["verified"] is True
    assert result["mode"] == "monitoring"
    assert result["allowed_with_warning"] is warned
    assert result["warning_reason"] == reason


def test_the_warning_reason_is_sanitised():
    decision = VerificationDecision(
        outcome=Outcome.ALLOW,
        mode=EnforcementMode.MONITORING,
        mode_source=ModeSource.RESPONSE,
        allowed_with_warning=True,
        warning_reason="no permission\x1b[2K\r",
    )
    assert decision.allowed is True
    assert decision.warning_reason == "no permission[2K"
