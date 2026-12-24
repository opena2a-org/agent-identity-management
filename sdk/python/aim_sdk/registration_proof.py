"""
The proof, at registration, that an agent holds the key it registers.

A server that offers ``POST /api/v1/agents/registration-challenges`` answers a
challenge id and a 32-byte challenge. The agent signs, with its Ed25519 private
key, the bytes::

    "aim-agent-registration-v1\\n" + organizationId + "\\n" + challengeId + "\\n" + challenge + "\\n" + publicKey

and sends ``possessionProof: {challengeId, signature}`` with its registration
(``POST /api/v1/agents``). ``organizationId`` and ``challengeId`` are lowercase
hyphenated UUID text, ``challenge`` is the standard padded base64 the challenge
route answered, and ``publicKey`` is the ``publicKey`` text of the registration
body. The signature travels in standard padded base64.

A server without the route answers 404 and the registration is sent as it was
before, with no proof. So is a registration whose proof cannot be made for any
other reason: a proof is never a condition of registering.
"""

import base64
import binascii
import json
import uuid
from typing import Any, Callable, Dict, Optional

REGISTRATION_PROOF_CONTEXT = "aim-agent-registration-v1\n"
REGISTRATION_CHALLENGE_PATH = "/api/v1/agents/registration-challenges"
# Answers the organization of the caller's credentials, to an API key as to a
# bearer token. The challenge route does not name it.
CALLER_ORGANIZATION_PATH = "/api/v1/a2a/security/settings"
# Each request of the proof waits this long at most, in seconds, whichever
# registration sends it: ``possession_proof`` names it to the sender.
PROOF_REQUEST_TIMEOUT_SECONDS = 10

_CHALLENGE_SIZE = 32


def registration_proof_message(organization_id: str, challenge_id: str, challenge: str, public_key: str) -> bytes:
    """The bytes an agent signs to prove that it holds the key it registers."""
    return (
        f"{REGISTRATION_PROOF_CONTEXT}{organization_id}\n{challenge_id}\n{challenge}\n{public_key}"
    ).encode("utf-8")


def sign_registration_proof(
    signing_key: Any, organization_id: str, challenge_id: str, challenge: str, public_key: str
) -> str:
    """The signature of ``registration_proof_message`` by ``signing_key`` (a
    ``nacl.signing.SigningKey``), in standard padded base64."""
    message = registration_proof_message(organization_id, challenge_id, challenge, public_key)
    return base64.b64encode(signing_key.sign(message).signature).decode("ascii")


def _uuid_text(value: Any) -> Optional[str]:
    """``value`` as lowercase hyphenated UUID text, or None when it is not a UUID."""
    if not isinstance(value, str):
        return None
    try:
        return str(uuid.UUID(value))
    except ValueError:
        return None


def _challenge_text(value: Any) -> Optional[str]:
    """``value`` when it is 32 bytes in standard padded base64, or None."""
    if not isinstance(value, str):
        return None
    try:
        raw = base64.b64decode(value, validate=True)
    except (binascii.Error, ValueError):
        return None
    if len(raw) != _CHALLENGE_SIZE or base64.b64encode(raw).decode("ascii") != value:
        return None
    return value


def organization_of_access_token(access_token: Any) -> Optional[str]:
    """The ``organization_id`` claim of a bearer token, as UUID text, or None.

    The claim is read from the token's middle part without checking the
    signature: the server checks the token, and a proof signed for another
    organization than the server's is not accepted.
    """
    if not isinstance(access_token, str):
        return None
    segments = access_token.split(".")
    if len(segments) != 3:
        return None
    middle = segments[1]
    try:
        claims = json.loads(base64.urlsafe_b64decode(middle + "=" * (-len(middle) % 4)))
    except Exception:
        return None
    if not isinstance(claims, dict):
        return None
    return _uuid_text(claims.get("organization_id"))


def possession_proof(
    signing_key: Any,
    public_key: str,
    ask: Callable[..., Any],
    access_token: Optional[str] = None,
) -> Optional[Dict[str, str]]:
    """The ``possessionProof`` member of a registration, or None.

    ``ask(method, path, timeout=..., allow_redirects=False)`` sends one
    request to the registration's own server with the registration's own
    credentials, and returns the JSON body the route answered. For an error or
    a redirect it returns None or raises. It is called once for the challenge,
    and once more for the caller's organization when ``access_token`` does not
    name it.

    The timeout and the rule that no redirect is followed are set here, for
    every registration, and each sender hands them to the HTTP library: a
    redirect would carry the registration's credentials to another address.

    Returns None, and the registration goes without a proof, when the server
    does not offer the challenge route, when an answer is not the one the
    route gives, or when a request fails.
    """
    def answered(method: str, path: str) -> Any:
        return ask(method, path, timeout=PROOF_REQUEST_TIMEOUT_SECONDS, allow_redirects=False)

    try:
        issued = answered("POST", REGISTRATION_CHALLENGE_PATH)
        if not isinstance(issued, dict):
            return None
        challenge_id = _uuid_text(issued.get("challengeId"))
        challenge = _challenge_text(issued.get("challenge"))
        if challenge_id is None or challenge is None:
            return None

        organization_id = organization_of_access_token(access_token)
        if organization_id is None:
            settings = answered("GET", CALLER_ORGANIZATION_PATH)
            if not isinstance(settings, dict):
                return None
            organization_id = _uuid_text(settings.get("organizationId"))
        if organization_id is None:
            return None

        return {
            "challengeId": challenge_id,
            "signature": sign_registration_proof(signing_key, organization_id, challenge_id, challenge, public_key),
        }
    except Exception:
        return None
