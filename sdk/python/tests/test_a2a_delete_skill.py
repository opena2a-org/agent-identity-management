"""
``A2AClient.delete_skill`` calls ``DELETE /api/v1/a2a/skills/:id`` with the
stored skill's id and returns when the server has deleted the skill.

The route answers 204 with no body. ``delete_skill`` returns an empty dict for
it, and raises ``A2AError`` with the server's status for a skill the server
does not delete: 404 for one that does not exist or is not the caller's, 400
for an id that is not a stored skill's id.

What the route answers is read from the backend's handler, so a change on
either side fails here.
"""

import re
from pathlib import Path
from unittest.mock import Mock

import pytest
import responses

from aim_sdk.a2a import A2AClient, A2AError


AIM_URL = "https://aim.example.com"
AGENT_ID = "550e8400-e29b-41d4-a716-446655440000"
SKILL_ROW_ID = "5f0c1c2e-7f7b-4c55-9a3e-0d6a4f1f2b90"
SKILL_URL = f"{AIM_URL}/api/v1/a2a/skills/{SKILL_ROW_ID}"

HANDLERS_DIR = Path(__file__).resolve().parents[3] / "apps/backend/internal/interfaces/http/handlers"
HANDLER_SOURCE = HANDLERS_DIR / "a2a_handler.go"


def _delete_skill_handler():
    assert HANDLER_SOURCE.is_file(), (
        f"{HANDLER_SOURCE} was not found. This test reads the backend's A2A "
        "handlers and has to run inside the repository."
    )
    match = re.search(
        r"func \(h \*A2AHandler\) DeleteSkill\(c fiber\.Ctx\) error \{(.*?)\n\}\n",
        HANDLER_SOURCE.read_text(encoding="utf-8"),
        re.S,
    )
    assert match, f"DeleteSkill is not declared in {HANDLER_SOURCE}"
    return match.group(1)


@pytest.fixture
def client():
    aim = Mock()
    aim.agent_id = AGENT_ID
    aim.aim_url = AIM_URL
    aim.api_key = "not-a-real-key"
    aim.signing_key = None
    aim.public_key = None
    aim.oauth_token_manager = None
    return A2AClient(aim)


def test_the_route_answers_a_delete_with_204_and_no_row_with_404():
    handler = _delete_skill_handler()
    assert "h.a2aWriter.DeleteSkill(c.Context(), skillID, orgID, callerAgentID)" in handler
    assert handler.rstrip().endswith("return c.SendStatus(fiber.StatusNoContent)")
    assert "respondA2AFailure(c, a2aNotFound)" in handler
    assert "respondA2AFailure(c, a2aInvalidSkillID)" in handler


@responses.activate
def test_delete_skill_sends_the_stored_id_and_returns_for_the_204(client):
    responses.add(responses.DELETE, SKILL_URL, status=204)

    assert client.delete_skill(SKILL_ROW_ID) == {}

    assert len(responses.calls) == 1
    request = responses.calls[0].request
    assert request.method == "DELETE"
    assert request.url == SKILL_URL
    assert not request.body


@responses.activate
@pytest.mark.parametrize(
    "status, error",
    [
        (404, "not found"),
        (400, "Invalid skill ID: the route takes the id of a stored skill (a UUID), not its skillId"),
    ],
)
def test_delete_skill_raises_the_servers_refusal(client, status, error):
    responses.add(responses.DELETE, SKILL_URL, status=status, json={"error": error})

    with pytest.raises(A2AError) as raised:
        client.delete_skill(SKILL_ROW_ID)

    assert raised.value.status_code == status
    assert error in str(raised.value)
