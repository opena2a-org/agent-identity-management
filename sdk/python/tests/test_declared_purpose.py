"""verify_capability can state what the call is for, and says nothing new when it does not.

The declared purpose is the agent's own statement. It is sent beside the
signed message, in the members the server reads (declaredPurpose and
purposeRef), and a call without it sends the body it always sent.
"""

import base64
import json
import re

import pytest
import responses
from nacl.encoding import Base64Encoder
from nacl.signing import SigningKey

from aim_sdk.client import AIMClient

AIM_URL = "https://aim.example.com"
AGENT_ID = "6f1c2a52-9a1e-4c39-9d0c-2b3f5f4c7a10"
ROUTE = f"{AIM_URL}/api/v1/sdk-api/verifications"
PLANTED = '<script>alert("p")</script> %s %n {0} ${jndi:x}'


@pytest.fixture
def client():
    signing_key = SigningKey.generate()
    return AIMClient(
        agent_id=AGENT_ID,
        public_key=signing_key.verify_key.encode(encoder=Base64Encoder).decode("utf-8"),
        private_key=base64.b64encode(bytes(signing_key)).decode("utf-8"),
        aim_url=AIM_URL,
        timeout=5,
        auto_retry=False,
    )


def _approve():
    responses.add(
        responses.POST,
        ROUTE,
        json={
            "id": "0b9d6c1e-58a4-4d0f-8a55-0e6f3a1d2c47",
            "status": "approved",
            "enforcementMode": "strict",
            "trustScore": 0.9,
            "riskLevel": "low",
            "riskAutoDetected": True,
        },
        status=201,
    )


def _sent_bodies():
    return [json.loads(c.request.body) for c in responses.calls if c.request.url == ROUTE]


@responses.activate
def test_a_call_without_a_purpose_sends_the_body_it_always_sent(client):
    _approve()
    result = client.verify_capability("db:read", resource="customers")
    assert result["verified"] is True
    (body,) = _sent_bodies()
    assert set(body) == {"agentId", "capability", "resource", "context", "timestamp", "signature", "publicKey"}


@responses.activate
def test_a_declared_purpose_is_sent_beside_the_signed_message_unchanged(client):
    _approve()
    _approve()
    plain = client.verify_capability("db:read", resource="customers")
    stated = client.verify_capability(
        "db:read", resource="customers", declared_purpose=PLANTED, purpose_ref="task-42"
    )
    without, with_purpose = _sent_bodies()
    assert with_purpose["declaredPurpose"] == PLANTED
    assert with_purpose["purposeRef"] == "task-42"
    assert set(with_purpose) - set(without) == {"declaredPurpose", "purposeRef"}
    # The purpose is not part of the context the signature covers.
    assert with_purpose["context"] == without["context"] == {}
    assert set(stated) == set(plain)
    assert PLANTED not in json.dumps(stated)


@responses.activate
def test_a_reference_without_a_purpose_is_not_sent(client):
    _approve()
    client.verify_capability("db:read", resource="customers", purpose_ref="task-42")
    (body,) = _sent_bodies()
    assert "purposeRef" not in body and "declaredPurpose" not in body


@responses.activate
def test_perform_action_states_the_purpose_of_the_decorated_call(client):
    _approve()
    responses.add(responses.POST, re.compile(AIM_URL + r"/.*"), json={}, status=200)

    @client.perform_action(
        capability="db:read", resource="customers", auto_register=False,
        declared_purpose=PLANTED, purpose_ref="task-42",
    )
    def read_customers():
        return "rows"

    assert read_customers() == "rows"
    (body,) = _sent_bodies()
    assert body["declaredPurpose"] == PLANTED
    assert body["purposeRef"] == "task-42"
    assert "declaredPurpose" not in body["context"]
