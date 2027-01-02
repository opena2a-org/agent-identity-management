"""
AIM Client - Core SDK functionality for automatic identity verification
"""

import atexit
import base64
import contextvars
import functools
import hashlib
import json
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor, as_completed
from typing import Any, Callable, Optional, Dict, List
from datetime import datetime, timezone
from urllib.parse import urlencode

import requests
from nacl.signing import SigningKey
from nacl.encoding import Base64Encoder

import re
import warnings

from .exceptions import (
    AIMError,
    AuthenticationError,
    VerificationError,
    ActionDeniedError,
    VerificationUnavailableError,
    RevocationUnknownError,
    ConfigurationError,
    StaleCredentialsError,
)
from dataclasses import replace
from .decision import (
    EnforcementMode,
    ModeSource,
    Outcome,
    UnknownSource,
    VerificationDecision,
    _sanitize_reason,
    parse_enforcement_mode,
    resolve_mode,
)
from .enforcement import (
    PendingEnforcementChange,
    evaluate as _evaluate_enforcement,
    evaluate_approval as _evaluate_approval,
)
from .strict_mode import strict_mode_override
from .oauth import OAuthTokenManager, load_sdk_credentials
from .capability_detection import auto_detect_capabilities
from .console import console
from ._dashboard import JIT_APPROVALS_PAGE, dashboard_url_for
from .risk_detector import detect_risk_level
from .security_logging import (
    security_logger,
    AuthzEventType,
    AgentEventType,
)
from .telemetry import (
    CorrelationJoiner,
    CorrelatedRelay,
    EnforcementInput,
    correlation_headers,
    mint_correlation_id,
    open_a2a_home,
)
from .registration_proof import (
    CALLER_ORGANIZATION_PATH,
    REGISTRATION_CHALLENGE_PATH,
    possession_proof,
)
from .credentials import (
    load_agent_credentials as _load_agent_creds_from_module,
    save_agent_credentials as _save_agent_creds_to_module,
    refresh_rejected_fix,
    LEGACY_CREDENTIALS_FILE,
)

# Get version - we need to compute it directly to avoid circular import
import os as _os
def _get_client_version():
    """Get version from VERSION file or fallback."""
    version_file = _os.path.join(_os.path.dirname(__file__), "..", "VERSION")
    if _os.path.exists(version_file):
        with open(version_file, "r", encoding="utf-8") as vf:
            return vf.read().strip()
    try:
        from importlib.metadata import version
        return version("aim-sdk")
    except Exception:
        return "0.0.0"
__version__ = _get_client_version()

# Warn once per process that verify_capability's dict return goes away in 4.0.0.
_WARNED_LEGACY_RETURN = False


class _ApprovalWatch:
    """
    What `require_approval` reads of the one verification it asked for.

    `verify_capability` returns a dict that holds no status, so an answer of
    "approved" and one of "auto-approved" look the same to its caller. The
    decorator has to tell them apart, and has to know when the server answered
    "pending". While a watch is set for the calling thread, the verification
    path writes the typed decision into it and calls `on_pending` once, at the
    moment the server answered "pending" and before the wait starts. Nothing
    else reads or sets it, so every other caller is as it was.
    """

    def __init__(self, on_pending: Optional[Callable[[], None]] = None):
        self.on_pending = on_pending
        self.decision: Optional[VerificationDecision] = None

    def server_answered_pending(self) -> None:
        if self.on_pending is not None:
            try:
                self.on_pending()
            except Exception:
                # A console that cannot print does not decide anything.
                pass


_approval_watch: "contextvars.ContextVar[Optional[_ApprovalWatch]]" = contextvars.ContextVar(
    "aim_sdk_approval_watch", default=None
)

# A 429 is our OWN rate limiter declining to answer, not a decision. The
# limiter short-circuits before the handler runs, so no verification event
# exists and a retry cannot duplicate one -- which is why a retry is safe here
# and is NOT safe on a 5xx, where the handler may have partially executed.
# Retrying obtains the decision instead of enforcing on its absence.
#
# Both numbers below are UNMEASURED DEFAULTS, stated as such. No production rate
# of 429s on the verification routes has been measured. They bound the retry so a
# rate-limited agent degrades in latency rather than stalling.
RATE_LIMIT_RETRY_ATTEMPTS = 2
RATE_LIMIT_RETRY_MAX_DELAY_SECONDS = 5

# The execution-status report is fire-and-forget and must never become the
# slowest thing in a wrapped call. Before 2.0.0 it inherited the client's
# request timeout (default 30s); it also never actually sent, because the id it
# was given was always None. Fixing the id turns eight no-op calls into eight
# real POSTs, so an unbounded inherited timeout would have shipped a 30s stall
# per invocation onto the exact path that is already degraded -- silently, since
# the call cannot raise. UNMEASURED DEFAULT.
EXECUTION_REPORT_TIMEOUT_SECONDS = 5

# What log_capability_result and log_action_result warn with. Both posted to
# /api/v1/sdk-api/verifications/{id}/result, and the server refuses every
# request to that route.
RESULT_REPORT_WITHDRAWN = (
    "{method}() is deprecated and sends nothing: the server refuses every "
    "request to the result route it posted to"
)

# The enforcement deadline: how long the SDK waits for the SERVER to answer. It
# is no limit on how long a person may take to approve. One deadline, started
# when the enforcement call (`verify_capability`) begins, bounds the
# verifications POST together with its bounded 429 retry loop. In the approval
# wait it starts again after every answer, so it ends a poll, or a run of polls,
# that gets no answer for its length; while the server keeps answering
# "pending", the wait lasts `timeout_seconds`. It is not a per-attempt timeout:
# with defaults the per-request `timeout` alone left a stalled verification
# holding the caller for 30s. No production latency distribution for the
# verification routes has been measured, so the value is a choice, not a
# finding. UNMEASURED DEFAULT.
DEFAULT_ENFORCEMENT_TIMEOUT_SECONDS = 5.0

# Environment override for the enforcement deadline, in integer MILLISECONDS.
# Milliseconds on purpose: the TypeScript SDK's `enforcementTimeout` is in
# milliseconds and both SDKs read this one spelling, so a single value in one
# .env means the same thing to both. There is no seconds-spelled variant.
ENFORCEMENT_TIMEOUT_ENV_VAR = "AIM_ENFORCEMENT_TIMEOUT_MS"

# Warn once per distinct rejected AIM_ENFORCEMENT_TIMEOUT_MS value per process,
# following the warn-once pattern in strict_mode.py: clients may be constructed
# per call, and a misconfigured environment must not warn on every construction.
_enforcement_env_warned = set()
_enforcement_env_warned_lock = threading.Lock()


def _warn_enforcement_env_once(value: str, message: str) -> None:
    if console.quiet:
        # Not shown, so not counted as shown: the first client made where the
        # console writes still warns. Under `aim-sdk run` the SDK makes a
        # client in the program before the program can make one of its own.
        return
    with _enforcement_env_warned_lock:
        if value in _enforcement_env_warned:
            return
        _enforcement_env_warned.add(value)
    console.warning(message)


def reset_enforcement_timeout_warning_state() -> None:
    """Clear the warn-once memory for the enforcement-deadline env var. For tests only."""
    with _enforcement_env_warned_lock:
        _enforcement_env_warned.clear()


def _resolve_enforcement_timeout(enforcement_timeout: "Optional[float]") -> float:
    """
    Resolve the enforcement deadline, in seconds: the constructor argument,
    then AIM_ENFORCEMENT_TIMEOUT_MS (integer milliseconds), then the module
    default. An invalid environment value (non-integer, zero or negative)
    warns once per process per distinct value and falls back to the default.
    """
    if enforcement_timeout is not None:
        return float(enforcement_timeout)
    raw = _os.environ.get(ENFORCEMENT_TIMEOUT_ENV_VAR)
    if raw is None:
        return DEFAULT_ENFORCEMENT_TIMEOUT_SECONDS
    stripped = raw.strip()
    if not stripped:
        return DEFAULT_ENFORCEMENT_TIMEOUT_SECONDS
    try:
        millis = int(stripped)
    except ValueError:
        millis = None
    if millis is None or millis <= 0:
        _warn_enforcement_env_once(
            stripped.lower(),
            f"{ENFORCEMENT_TIMEOUT_ENV_VAR}={stripped} is not a positive integer "
            f"number of milliseconds and is ignored. Using the default "
            f"enforcement deadline of {DEFAULT_ENFORCEMENT_TIMEOUT_SECONDS} "
            f"seconds.",
        )
        return DEFAULT_ENFORCEMENT_TIMEOUT_SECONDS
    return millis / 1000.0


# Default enforcement-source label stamped on captured telemetry records.
DEFAULT_ENFORCEMENT_SOURCE = "aim-sdk"


# The requests/urllib3 exception chain -- "HTTPConnectionPool(host='x', port=1):
# Max retries exceeded with url: /... (Caused by NewConnectionError(...))" -- is
# the internals of a library the caller did not choose, and it names the pool
# and the retry machinery rather than the thing that is wrong. Every transport
# failure the SDK reports is rendered from `_transport_failure_message` instead,
# which reads the host off `aim_url` (the value the caller configured), states
# the failure class, and names the URL to check.
_LIBRARY_CHAIN_MARKERS = (
    "HTTPConnectionPool",
    "HTTPSConnectionPool",
    "Max retries exceeded",
    "NewConnectionError",
)

_TRANSPORT_CLASS_MARKERS = (
    ("timed out", "timed out"),
    ("timeout", "timed out"),
    ("refused", "connection refused"),
    ("name or service not known", "host not found"),
    ("nodename nor servname", "host not found"),
    ("temporary failure in name resolution", "host not found"),
    ("no route to host", "no route to host"),
    ("network is unreachable", "network unreachable"),
    ("certificate", "TLS certificate rejected"),
)


def _transport_target(aim_url: str) -> str:
    """The host (and port) the SDK was configured to reach, from `aim_url`."""
    try:
        from urllib.parse import urlsplit

        parts = urlsplit(aim_url)
        if parts.hostname:
            return f"{parts.hostname}:{parts.port}" if parts.port else parts.hostname
    except Exception:
        pass
    from .credentials import without_user_info

    return without_user_info(aim_url)


def _transport_failure_class(exc: BaseException) -> str:
    """
    Name what went wrong on the wire, without quoting the library's own chain.

    Falls back to the exception's type name, which is what the caller would see
    in a traceback and never contains the urllib3 pool text.
    """
    if isinstance(exc, requests.exceptions.Timeout):
        return "timed out"
    text = str(exc).lower()
    for marker, label in _TRANSPORT_CLASS_MARKERS:
        if marker in text:
            return label
    if isinstance(exc, requests.exceptions.ConnectionError):
        return "could not connect"
    return type(exc).__name__


def _is_usable_aim_url(aim_url: Any) -> bool:
    """Whether the SDK could send a request to this value."""
    if not isinstance(aim_url, str) or not aim_url:
        return False
    from urllib.parse import urlsplit

    try:
        parts = urlsplit(aim_url)
    except Exception:
        return False
    return parts.scheme in ("http", "https") and bool(parts.hostname)


def _validate_aim_url(aim_url: str) -> None:
    """
    An aim_url the SDK cannot send a request to is a configuration error, and
    so is one with a user name or password, a query string or a fragment: the
    message then does not repeat the address (#859).
    """
    from .credentials import may_hold_user_info, server_address_part_refusal

    part = server_address_part_refusal(aim_url)
    if part:
        raise ConfigurationError(
            f"aim_url {part}; pass the server's address alone, e.g. "
            f"https://aim.example.com"
        )
    if not _is_usable_aim_url(aim_url):
        got = "" if may_hold_user_info(aim_url) else f" -- got {aim_url!r}"
        raise ConfigurationError(
            f"aim_url must be an http or https URL with a host, e.g. "
            f"https://aim.example.com{got}"
        )


def _validate_timeout(timeout: Any) -> None:
    """The per-request HTTP timeout must be a positive number of seconds."""
    if isinstance(timeout, bool) or not isinstance(timeout, (int, float)):
        raise ConfigurationError(
            f"timeout must be a positive number of seconds -- got "
            f"{timeout!r} ({type(timeout).__name__})"
        )
    if timeout <= 0:
        raise ConfigurationError(
            f"timeout must be a positive number of seconds -- got {timeout!r}. "
            f"A zero or negative timeout does not disable the timeout; it makes "
            f"every request fail immediately."
        )


def _validate_max_retries(max_retries: Any) -> None:
    """Retry count must be a non-negative integer (0 disables retries)."""
    if isinstance(max_retries, bool) or not isinstance(max_retries, int):
        raise ConfigurationError(
            f"max_retries must be a non-negative integer -- got "
            f"{max_retries!r} ({type(max_retries).__name__})"
        )
    if max_retries < 0:
        raise ConfigurationError(
            f"max_retries must be a non-negative integer -- got {max_retries!r}. "
            f"Pass 0 to disable retries."
        )


def _transport_failure_message(exc: BaseException, aim_url: str) -> str:
    """
    ONE shape for every transport failure this SDK reports.

    Whatever method failed and whichever branch caught it, the reader gets the
    same three things: the host that was contacted, the class of failure, and
    the next step. Before this, `_make_request` raised the bare literals
    "Request timeout" and "Connection failed" -- neither naming the server --
    while the verification path forwarded requests' own text verbatim, so the
    same unreachable AIM produced three unrelated messages depending on which
    method the caller happened to be in. A user name or password in `aim_url`
    is left out of the message (#859).
    """
    from .credentials import without_user_info

    return (
        f"Could not reach AIM at {_transport_target(aim_url)}: "
        f"{_transport_failure_class(exc)} ({type(exc).__name__}). "
        f"Check that the AIM server is running and that the aim_url "
        f"{without_user_info(aim_url)} is correct and reachable from this host."
    )


def _is_transport_failure(exc: BaseException) -> bool:
    """
    Whether the request never got an answer.

    A refused connection and a timeout are transport failures; an HTTP error
    status is NOT -- the server was reached and answered, and telling its
    operator to "check that the AIM server is running" because it answered 404
    sends them to look at the wrong thing.
    """
    return isinstance(
        exc, (requests.exceptions.ConnectionError, requests.exceptions.Timeout)
    ) and not isinstance(exc, requests.exceptions.HTTPError)


def _without_library_chain(text: str) -> str:
    """
    An exception's own text, or "" when it is really urllib3's chain.

    Any exception `requests` raises may carry the pool/retry chain in its
    ``str()``; the caller gets the type name instead of a sentence about a
    connection pool they never configured.
    """
    text = (text or "").strip()
    if any(marker in text for marker in _LIBRARY_CHAIN_MARKERS):
        return ""
    return text


def _request_failure_message(exc: BaseException, aim_url: str) -> str:
    """
    THE rendering for every message this SDK builds from a `requests` failure.

    Two shapes, one entry point: a transport failure reads as
    ``_transport_failure_message`` (host, failure class, next step), and a
    failure that did reach the server reads as "Request failed: <what the
    server said>". Neither can carry the requests/urllib3 chain, so no method
    can reintroduce it by interpolating `str(e)` into its own sentence.
    """
    if _is_transport_failure(exc):
        return _transport_failure_message(exc, aim_url)
    detail = _without_library_chain(str(exc))
    return f"Request failed: {detail}" if detail else (
        f"Request failed: {type(exc).__name__}"
    )


def _render_error(exc: BaseException, aim_url: str) -> str:
    """
    For the best-effort handlers that catch bare `Exception`.

    A `requests` failure is rendered like every other one; anything else keeps
    its own text, because a bug in this SDK's own code is not a transport
    failure and must not be dressed up as one.
    """
    if isinstance(exc, requests.exceptions.RequestException):
        return _request_failure_message(exc, aim_url)
    return str(exc)


def _revocation_unknown(response) -> Optional[RevocationUnknownError]:
    """
    The RevocationUnknownError of an answer of 503 whose JSON body's `error`
    is `atc_revocation_unknown`, or None for any other answer.

    Its `retry_after` is `Retry-After` when that is a whole number of seconds
    of at most nine digits, and None otherwise: no wait is made up.
    """
    if response.status_code != RevocationUnknownError.status:
        return None
    try:
        body = response.json()
    except ValueError:
        return None
    if not isinstance(body, dict) or body.get("error") != RevocationUnknownError.code:
        return None
    raw = response.headers.get("Retry-After")
    retry_after = None
    if isinstance(raw, str) and re.fullmatch(r"[0-9]{1,9}", raw.strip()):
        retry_after = int(raw.strip())
    return RevocationUnknownError(
        retry_after=retry_after,
        revocation_state=body.get("revocationState"),
        reason=body.get("reason"),
    )


# Capability format validation pattern (namespace:action)
CAPABILITY_PATTERN = re.compile(r'^[a-z][a-z0-9]*:[a-z][a-z0-9_]*$')

# Reserved namespaces for core capabilities
RESERVED_NAMESPACES = ['file', 'db', 'api', 'network', 'system', 'user', 'mcp', 'data']

# Track pending MCP registration threads so we can wait for them on exit
_pending_mcp_threads: List = []

def _cleanup_mcp_threads():
    """Wait for any pending MCP registration threads to complete on program exit."""
    for thread in _pending_mcp_threads:
        if thread.is_alive():
            thread.join(timeout=10.0)  # Wait up to 10s per thread
    _pending_mcp_threads.clear()

# Register cleanup function to run at program exit
atexit.register(_cleanup_mcp_threads)


# =============================================================================
# Agent Type Constants
# =============================================================================
# These constants define the valid agent types for registration and filtering.
# Use these constants instead of raw strings to prevent typos and enable IDE
# autocomplete.

class AgentType:
    """
    Constants for agent types used during registration and filtering.

    Agent types are organized into categories:

    **LLM Providers** - Agents built directly on LLM provider APIs:
        - CLAUDE: Anthropic Claude models
        - GPT: OpenAI GPT models
        - GEMINI: Google Gemini models
        - LLAMA: Meta Llama models
        - MISTRAL: Mistral AI models
        - COHERE: Cohere models

    **Frameworks** - Agents built using AI/LLM frameworks:
        - LANGCHAIN: LangChain framework agents
        - LLAMAINDEX: LlamaIndex framework agents
        - AUTOGEN: Microsoft AutoGen agents
        - CREWAI: CrewAI multi-agent systems
        - LANGGRAPH: LangGraph workflow agents
        - HAYSTACK: Haystack pipeline agents
        - SEMANTIC_KERNEL: Microsoft Semantic Kernel agents

    **Copilots & Assistants** - Interactive assistant agents:
        - COPILOT: GitHub Copilot and similar code assistants
        - ASSISTANT: General-purpose assistants
        - CHATBOT: Conversational chatbots

    **Autonomous Agents** - Self-directed agent systems:
        - AUTOGPT: AutoGPT autonomous agents
        - BABYAGI: BabyAGI task-driven agents

    **Generic Types**:
        - CUSTOM: Custom/other agent types
        - AI_AGENT: Legacy type for backward compatibility

    Example:
        >>> from aim_sdk import register_agent, AgentType
        >>> agent = register_agent("my-agent", agent_type=AgentType.LANGCHAIN)
    """

    # LLM Provider-based agents
    CLAUDE = "claude"
    GPT = "gpt"
    GEMINI = "gemini"
    LLAMA = "llama"
    MISTRAL = "mistral"
    COHERE = "cohere"

    # Framework-based agents
    LANGCHAIN = "langchain"
    LLAMAINDEX = "llamaindex"
    AUTOGEN = "autogen"
    CREWAI = "crewai"
    LANGGRAPH = "langgraph"
    HAYSTACK = "haystack"
    SEMANTIC_KERNEL = "semantic_kernel"

    # Copilot/Assistant types
    COPILOT = "copilot"
    ASSISTANT = "assistant"
    CHATBOT = "chatbot"

    # Autonomous agents
    AUTOGPT = "autogpt"
    BABYAGI = "babyagi"

    # Generic types
    CUSTOM = "custom"

    # Demo agents: registered by `aim-sdk demo`. Visibly a demo everywhere it
    # appears; excluded from adoption and trust analytics by this one value.
    DEMO = "demo"

    # Legacy support (deprecated, use specific types instead)
    AI_AGENT = "ai_agent"

    @classmethod
    def all_types(cls) -> list:
        """Return all valid agent types."""
        return [
            cls.CLAUDE, cls.GPT, cls.GEMINI, cls.LLAMA, cls.MISTRAL, cls.COHERE,
            cls.LANGCHAIN, cls.LLAMAINDEX, cls.AUTOGEN, cls.CREWAI, cls.LANGGRAPH,
            cls.HAYSTACK, cls.SEMANTIC_KERNEL,
            cls.COPILOT, cls.ASSISTANT, cls.CHATBOT,
            cls.AUTOGPT, cls.BABYAGI,
            cls.CUSTOM, cls.DEMO, cls.AI_AGENT
        ]

    @classmethod
    def llm_providers(cls) -> list:
        """Return LLM provider agent types."""
        return [cls.CLAUDE, cls.GPT, cls.GEMINI, cls.LLAMA, cls.MISTRAL, cls.COHERE]

    @classmethod
    def frameworks(cls) -> list:
        """Return framework-based agent types."""
        return [
            cls.LANGCHAIN, cls.LLAMAINDEX, cls.AUTOGEN, cls.CREWAI,
            cls.LANGGRAPH, cls.HAYSTACK, cls.SEMANTIC_KERNEL
        ]

    @classmethod
    def copilots_and_assistants(cls) -> list:
        """Return copilot and assistant agent types."""
        return [cls.COPILOT, cls.ASSISTANT, cls.CHATBOT]

    @classmethod
    def autonomous_agents(cls) -> list:
        """Return autonomous agent types."""
        return [cls.AUTOGPT, cls.BABYAGI]


def validate_capability_format(capability: str) -> tuple[bool, str]:
    """
    Validate that a capability string matches the namespace:action format.

    Args:
        capability: The capability string to validate

    Returns:
        Tuple of (is_valid, error_message)

    Example:
        >>> validate_capability_format("file:read")
        (True, "")
        >>> validate_capability_format("read_files")
        (False, "Capability must match format 'namespace:action' (e.g., 'file:read', 'payment:process')")
    """
    if not capability:
        return False, "Capability cannot be empty"

    if not CAPABILITY_PATTERN.match(capability):
        return False, (
            f"Capability '{capability}' must match format 'namespace:action' "
            "(e.g., 'file:read', 'payment:process'). "
            "Namespace and action must be lowercase alphanumeric, action can contain underscores."
        )

    return True, ""


def _warn_deprecated_capability_format(capability: str):
    """Warn if capability doesn't match the new namespace:action format.

    The docs link below was https://docs.aim.dev/capabilities until 2026-08-11.
    That domain is not ours and does not resolve to anything about AIM: verified
    HTTPS times out and HTTP serves a domain-parking redirect. Do not reintroduce
    it or any *.aim.dev / *.aim.dev-shaped URL without confirming we control it.
    """
    is_valid, error_msg = validate_capability_format(capability)
    if not is_valid:
        warnings.warn(
            f"DEPRECATION WARNING: {error_msg}\n"
            "The old capability format (e.g., 'read_files') is deprecated. "
            "Please update to the new namespace:action format (e.g., 'file:read').\n"
            "See https://opena2a.org/docs/aim for the full list of standard capabilities.",
            DeprecationWarning,
            stacklevel=3
        )


def _func_accepts_param(func: Callable, name: str) -> bool:
    """True if `func` declares a parameter `name` or accepts arbitrary **kwargs."""
    import inspect
    try:
        sig = inspect.signature(func)
    except (TypeError, ValueError):
        return False
    for p in sig.parameters.values():
        if p.kind is inspect.Parameter.VAR_KEYWORD:
            return True
        if p.name == name and p.kind in (
            inspect.Parameter.POSITIONAL_OR_KEYWORD,
            inspect.Parameter.KEYWORD_ONLY,
        ):
            return True
    return False


class AIMClient:
    """
    AIM SDK Client for automatic identity verification.

    This client handles all cryptographic signing and verification automatically,
    allowing agents to focus on business logic while AIM ensures security compliance.

    The verification entry point is :meth:`verify_capability`. ``verify_action``
    is a deprecated alias for it and will be removed in a future version. Since
    2.0.0 ``verify_capability`` returns a dict, and in aim-sdk 4.0.0 it returns a
    typed :class:`aim_sdk.decision.VerificationDecision` instead -- the same
    object the deprecation warning on the dict return names. Read
    ``verification_id``, ``approved_by`` and ``expires_at`` as attributes and
    the migration is a no-op.

    Args:
        agent_id: Identifier of the agent registered with AIM. A UUID in OAuth
            mode; a server-issued string in API-key mode. Not validated as a
            UUID here -- the server owns that format.
        public_key: Base64-encoded Ed25519 public key (from AIM registration)
        private_key: Base64-encoded Ed25519 private key (from AIM registration)
        aim_url: Base URL of AIM server (e.g., https://aim.example.com). Must
            carry an http/https scheme and a host.
        timeout: HTTP request timeout in seconds; a positive number (default: 30)
        enforcement_timeout: Longest time in seconds (float) an enforcement call
            waits for the server to answer: one deadline over the verification
            POST and its bounded 429 retries, started again in the approval
            wait after every answer. How long a person may take to approve is
            `timeout_seconds` of the call. Resolution order: this argument, then the
            AIM_ENFORCEMENT_TIMEOUT_MS environment variable (integer
            milliseconds), then 5.0s.
        auto_retry: Whether to automatically retry failed requests (default: True)
        max_retries: Maximum number of retry attempts; a non-negative integer
            (default: 3)

    Raises:
        ConfigurationError: If agent_id, aim_url or a credential is missing, if
            aim_url has no http/https scheme and host, if timeout is not a
            positive number, or if max_retries is not a non-negative integer.

    Example:
        client = AIMClient(
            agent_id="550e8400-e29b-41d4-a716-446655440000",
            public_key="base64-public-key",
            private_key="base64-private-key",
            aim_url="https://aim.example.com"
        )

        @client.perform_action("read_database", resource="users_table")
        def get_users():
            return database.query("SELECT * FROM users")
    """

    def __init__(
        self,
        agent_id: str,
        public_key: str = None,
        private_key: str = None,
        aim_url: str = None,
        api_key: str = None,
        timeout: int = 30,
        enforcement_timeout: Optional[float] = None,
        auto_retry: bool = True,
        max_retries: int = 3,
        sdk_token_id: Optional[str] = None,
        oauth_token_manager: Optional[Any] = None,
        telemetry: Optional[Dict[str, Any]] = None,
    ):
        # Validate required parameters
        if not agent_id:
            raise ConfigurationError("agent_id is required")
        if not aim_url:
            raise ConfigurationError("aim_url is required")

        # Require either API key OR (public_key + private_key)
        if not api_key and (not public_key or not private_key):
            raise ConfigurationError(
                "Either api_key OR (public_key + private_key) is required.\n"
                "Use api_key for SDK API mode or keys for cryptographic signing."
            )

        # Nonsense values are refused here, at construction, rather than at the
        # first request. `timeout=0` and `max_retries=-1` were accepted and then
        # surfaced as an unrelated urllib3 failure or as silently-skipped
        # retries on whatever call happened to run first, sometimes hours later;
        # `aim_url="not a url"` was accepted and produced a MissingSchema deep
        # inside requests. agent_id is deliberately NOT validated as a UUID:
        # API-key mode ids are server-issued strings, not UUIDs.
        _validate_aim_url(aim_url)
        _validate_timeout(timeout)
        _validate_max_retries(max_retries)

        self.agent_id = agent_id
        self.aim_url = aim_url.rstrip('/')
        self.api_key = api_key
        self.timeout = timeout
        self.enforcement_timeout = _resolve_enforcement_timeout(enforcement_timeout)
        self.auto_retry = auto_retry
        self.max_retries = max_retries
        self.oauth_token_manager = oauth_token_manager

        # Initialize Ed25519 signing key (only if using cryptographic mode)
        self.signing_key = None
        self.public_key = public_key

        if private_key and public_key:
            try:
                private_key_bytes = base64.b64decode(private_key)
                # Ed25519 private key from Go is 64 bytes (32-byte seed + 32-byte public key)
                # PyNaCl SigningKey expects only the 32-byte seed
                if len(private_key_bytes) == 64:
                    # Extract seed (first 32 bytes)
                    seed = private_key_bytes[:32]
                    self.signing_key = SigningKey(seed)
                elif len(private_key_bytes) == 32:
                    # Already just the seed
                    self.signing_key = SigningKey(private_key_bytes)
                else:
                    raise ValueError(f"Invalid private key length: {len(private_key_bytes)} bytes (expected 32 or 64)")
            except Exception as e:
                raise ConfigurationError(f"Invalid private key format: {e}")

            # Verify public key matches
            try:
                expected_public_key = self.signing_key.verify_key.encode(encoder=Base64Encoder).decode('utf-8')
                if expected_public_key != public_key:
                    raise ConfigurationError("Public key does not match private key")
            except Exception as e:
                raise ConfigurationError(f"Key validation failed: {e}")

        # Load SDK token ID from credentials if not provided (only in OAuth mode)
        # Skip if using API key mode to avoid unnecessary credential loading
        if not sdk_token_id and not api_key:
            sdk_creds = load_sdk_credentials(use_secure_storage=False)  # Disable secure storage for speed
            if sdk_creds and 'sdk_token_id' in sdk_creds:
                sdk_token_id = sdk_creds['sdk_token_id']

        self.sdk_token_id = sdk_token_id

        # Session for connection pooling
        self.session = requests.Session()
        headers = {
            'User-Agent': f'AIM-Python-SDK/{__version__}',
            'Content-Type': 'application/json'
        }

        # Add SDK token header for usage tracking if available
        if sdk_token_id:
            headers['X-SDK-Token'] = sdk_token_id

        self.session.headers.update(headers)

        # Lazy-initialized secrets client
        self._secrets = None

        # ------------------------------------------------------------------ #
        # Causal-denial telemetry -- opt-in, best-effort, off the enforcement
        # path. Two-stage consent: capture (telemetry.enabled) is stage 1; the
        # upload relay (telemetry.relay.enabled) is a SEPARATE stage-2 opt-in.
        # Both default OFF -- no surprise timers, disk writes, or headers.
        # ------------------------------------------------------------------ #
        telemetry = telemetry or {}
        self._telemetry_enabled = telemetry.get("enabled") is True
        self._enforcement_source = telemetry.get("enforcement_source") or DEFAULT_ENFORCEMENT_SOURCE
        self._supplied_joiner = telemetry.get("joiner")
        self._relay_config = telemetry.get("relay")
        # Resolve ONE telemetry dir shared by the auto-joiner sink and the relay,
        # so the relay always reads exactly where the joiner writes (the dataDir
        # alignment lesson). A relay.data_dir override wins; else ~/.opena2a.
        relay_data_dir = None
        if isinstance(self._relay_config, dict):
            relay_data_dir = self._relay_config.get("data_dir")
        self._telemetry_dir = relay_data_dir or open_a2a_home()
        self._own_joiner: Optional[CorrelationJoiner] = None
        self._own_relay: Optional[CorrelatedRelay] = None

    @property
    def secrets(self):
        """Identity-native secrets client for credential resolution and management."""
        if self._secrets is None:
            from .secrets import SecretsClient
            self._secrets = SecretsClient(self)
        return self._secrets

    @classmethod
    def from_credentials(cls, agent_name: str, aim_url: str = None) -> "AIMClient":
        """
        Load an AIMClient from previously saved credentials.

        Args:
            agent_name: Name of the agent whose credentials to load
            aim_url: AIM server URL (overrides stored URL if provided)

        Returns:
            AIMClient instance configured with the stored credentials

        Raises:
            FileNotFoundError: If no credentials exist for the agent
        """
        creds = _load_credentials(agent_name)
        if not creds:
            out_of_reach = _agent_key_out_of_reach(agent_name)
            if out_of_reach:
                # A key is stored: registering again is not what gets it back.
                raise FileNotFoundError(out_of_reach)
            raise FileNotFoundError(
                f"No credentials found for agent '{agent_name}'. "
                f"Register first with register_agent('{agent_name}', ...)"
            )
        return cls(
            agent_id=creds["agent_id"],
            public_key=creds.get("public_key"),
            private_key=creds.get("private_key"),
            aim_url=aim_url or creds.get("aim_url"),
        )

    @classmethod
    def auto_register_or_load(
        cls,
        name: str,
        aim_url: str = None,
        display_name: str = None,
        description: str = None,
        agent_type: str = "ai_agent",
        version: str = "1.0.0",
        force_register: bool = False,
        **kwargs,
    ) -> "AIMClient":
        """
        Load existing credentials or register a new agent.

        Convenience method that wraps register_agent(). If credentials
        already exist for this agent name (and force_register is False),
        they are loaded. Otherwise, a new registration is performed.

        Args:
            name: Agent name
            aim_url: AIM server URL
            display_name: Human-readable name
            description: Agent description
            agent_type: Type of agent
            version: Agent version
            force_register: Force new registration even if credentials exist
            **kwargs: Additional arguments passed to register_agent()

        Returns:
            AIMClient instance
        """
        return register_agent(
            name=name,
            aim_url=aim_url,
            display_name=display_name,
            description=description,
            agent_type=agent_type,
            version=version,
            force_new=force_register,
            **kwargs,
        )

    def _sign_message(self, message: str) -> str:
        """
        Sign a message using Ed25519 private key.

        Args:
            message: The message to sign

        Returns:
            Base64-encoded signature
        """
        message_bytes = message.encode('utf-8')
        signed = self.signing_key.sign(message_bytes)
        signature = signed.signature
        return base64.b64encode(signature).decode('utf-8')

    def _make_request(
        self,
        method: str,
        endpoint: str,
        data: Optional[Dict] = None,
        retry_count: int = 0,
        custom_headers: Optional[Dict] = None,
        accept_status: tuple = (),
        allow_redirects: bool = True,
        timeout: Optional[float] = None
    ) -> Optional[Dict]:
        """
        Make authenticated HTTP request to AIM server.

        Args:
            method: HTTP method (GET, POST, etc.)
            endpoint: API endpoint path
            data: Request payload (for POST/PUT)
            retry_count: Current retry attempt number
            accept_status: Error status codes whose JSON body is returned
                instead of raised, for routes that answer an outcome with one
                (capability registration answers a repeat with 409 and a body)
            allow_redirects: False sends the request, with its credentials, to
                this client's server only: a 3xx answer is then raised, not
                followed and not returned
            timeout: Seconds this request waits, in place of the client's
                ``timeout``

        Returns:
            Response JSON data, or None for a status in ``accept_status``
            whose body is not JSON

        Raises:
            AuthenticationError: If authentication fails
            RevocationUnknownError: At the first answer of 503 with
                ``atc_revocation_unknown``, which is not retried
            VerificationError: If request fails after retries
        """
        url = f"{self.aim_url}{endpoint}"

        # Prepare additional headers (merge with session headers)
        additional_headers = {}

        # Add Ed25519 signature authentication if signing key is available (highest priority)
        if self.signing_key and self.public_key and self.agent_id:
            try:
                # `time` and `json` are already imported at module level
                # (:9, :11). Re-importing them here, even though it looks
                # harmless, makes Python treat both names as LOCAL to this
                # entire function -- a local binding anywhere in a function
                # body shadows the module-level name for the WHOLE function,
                # not just from that line down. The retry/backoff loop below
                # (`time.sleep(2 ** retry_count)`, outside this branch) then
                # raises `UnboundLocalError: cannot access local variable
                # 'time' where it is not associated with a value` for any
                # caller that reaches a retry without signing_key/public_key/
                # agent_id all being set -- api_key-only ("Manual mode")
                # clients hitting a 429/5xx/network error, which masks the
                # real error behind a confusing one. Pre-existing on
                # origin/main; unrelated to the 2.0.0 enforcement work.

                # Create timestamp
                timestamp = str(int(time.time()))

                # Create message to sign: method + endpoint + timestamp + body
                message_parts = [method.upper(), endpoint, timestamp]
                json_body_str = None
                if data:
                    json_body_str = json.dumps(data, sort_keys=True)
                    message_parts.append(json_body_str)
                message = '\n'.join(message_parts)

                # Sign the message
                signature = self.signing_key.sign(message.encode('utf-8')).signature
                signature_b64 = Base64Encoder.encode(signature).decode('utf-8')

                # Add Ed25519 signature headers
                additional_headers['X-Agent-ID'] = self.agent_id
                additional_headers['X-Signature'] = signature_b64
                additional_headers['X-Timestamp'] = timestamp
                additional_headers['X-Public-Key'] = self.public_key

                # CRITICAL: Use pre-serialized JSON to ensure exact same format as signed
                if json_body_str:
                    additional_headers['Content-Type'] = 'application/json'

            except Exception as e:
                # If Ed25519 signing fails, fall back to other methods
                import logging
                logger = logging.getLogger(__name__)
                logger.warning(f"Ed25519 signing failed: {e}")

        # Add API key authentication if available (fallback)
        elif self.api_key:
            additional_headers[API_KEY_HEADER] = self.api_key

        # Add OAuth authorization if token manager is available (fallback)
        elif self.oauth_token_manager:
            try:
                access_token = self.oauth_token_manager.get_access_token()
                if access_token:
                    additional_headers['Authorization'] = f'Bearer {access_token}'
            except Exception:
                # If OAuth token fails, no authentication will be added
                pass

        # Merge session headers with additional headers (additional_headers take precedence).
        # custom_headers (e.g. the best-effort correlation ID) are layered last but
        # never override the auth headers above.
        merged_headers = {**self.session.headers, **additional_headers}
        if custom_headers:
            for k, v in custom_headers.items():
                if k not in additional_headers:
                    merged_headers[k] = v

        # What the caller set for this one request. A request that sets nothing
        # is sent as it always was.
        transport = {"timeout": self.timeout if timeout is None else timeout}
        if not allow_redirects:
            transport["allow_redirects"] = False

        try:
            # CRITICAL: If we have pre-serialized JSON (for Ed25519 signing), use it directly
            # Otherwise use json=data to let requests serialize it
            if 'json_body_str' in locals() and json_body_str is not None:
                response = self.session.request(
                    method=method,
                    url=url,
                    data=json_body_str,
                    headers=merged_headers,
                    **transport
                )
            else:
                response = self.session.request(
                    method=method,
                    url=url,
                    json=data,
                    headers=merged_headers,
                    **transport
                )

            # A redirect the caller said not to follow is not the route's
            # answer, whatever body it carries.
            if not allow_redirects and 300 <= response.status_code < 400:
                raise VerificationError(
                    f"{method} {endpoint} answered a redirect ({response.status_code}), which is not followed"
                )

            # Handle authentication errors
            if response.status_code == 401:
                raise AuthenticationError("Authentication failed - invalid agent credentials")

            # Handle forbidden errors
            if response.status_code == 403:
                raise AuthenticationError("Forbidden - insufficient permissions")

            # AIM could not read the revocation state of the request's ATC and
            # did not decide. Raised before the retry below: the answer names
            # its wait in Retry-After, which the backoff would not keep.
            revocation_unknown = _revocation_unknown(response)
            if revocation_unknown is not None:
                raise revocation_unknown

            # Retry on server errors if enabled
            if response.status_code >= 500 and self.auto_retry and retry_count < self.max_retries:
                time.sleep(2 ** retry_count)  # Exponential backoff
                return self._make_request(
                    method, endpoint, data, retry_count + 1, custom_headers, accept_status, allow_redirects, timeout
                )

            # Debug 400 errors (disabled in production)
            # if response.status_code == 400:
            #     print(f"[DEBUG] 400 Bad Request - Response body: {response.text}")

            if response.status_code in accept_status:
                # An accepted status whose body is not JSON carries no
                # outcome: the caller's outcome check refuses the None.
                try:
                    return response.json()
                except ValueError:
                    return None

            response.raise_for_status()
            return response.json()

        except requests.exceptions.Timeout as e:
            if self.auto_retry and retry_count < self.max_retries:
                time.sleep(2 ** retry_count)
                return self._make_request(
                    method, endpoint, data, retry_count + 1, custom_headers, accept_status, allow_redirects, timeout
                )
            raise VerificationError(_transport_failure_message(e, self.aim_url))

        except requests.exceptions.ConnectionError as e:
            # No retry and no backoff here, unlike the timeout branch above: a
            # refused or unroutable connection fails immediately and does not
            # heal in a 1+2+4s sleep, so retrying it only made an unreachable
            # AIM cost ~7s per request while returning the same error.
            raise VerificationError(_transport_failure_message(e, self.aim_url))

        except requests.exceptions.RequestException as e:
            # Everything else `requests` can raise. `_request_failure_message`
            # sorts it: the remaining transport classes get the same shape as
            # the two branches above, while a failure that DID reach the server
            # (a 4xx/5xx from raise_for_status, a body that would not parse)
            # keeps saying what the server said. `str(e)` is never interpolated
            # raw -- on the common failures it is the urllib3 pool chain, which
            # names the retry machinery instead of the server.
            raise VerificationError(_request_failure_message(e, self.aim_url))

    @staticmethod
    def _retry_after_seconds(response) -> float:
        """
        Read Retry-After off a 429, in seconds.

        Returns a small positive default when the header is absent or is not a
        delta-seconds value, so a rate limiter that omits it still gets a bounded
        retry rather than an immediate one. A negative or zero value is floored at
        the default: a server asking us to retry in the past is not a reason to
        hot-loop against a rate limiter.
        """
        default = 1.0
        raw = None
        try:
            raw = response.headers.get("Retry-After")
        except Exception:
            return default
        if raw is None:
            return default
        try:
            value = float(str(raw).strip())
        except (TypeError, ValueError):
            # The HTTP-date form is legal but our limiter emits delta-seconds.
            return default
        if value <= 0:
            return default
        return value

    def _undetermined(self, reason: str, source: UnknownSource) -> VerificationDecision:
        """
        Build an UNKNOWN decision, resolving the enforcement mode from the cache.

        No mode came with this non-answer, so the resolver falls back to the
        process-scoped last-known mode and then to UNKNOWN. `source` decides
        whether the outcome may ever be handled permissively: only a transport
        failure may. A server that answered is an answer, whatever it said.
        """
        mode, mode_source = resolve_mode(EnforcementMode.UNKNOWN, self.agent_id)
        return VerificationDecision(
            outcome=Outcome.UNKNOWN,
            mode=mode,
            mode_source=mode_source,
            reason=reason,
            unknown_source=source,
        )

    def _enforcement_deadline_expired(self) -> VerificationDecision:
        """
        The decision an enforcement call returns when its deadline expires.

        Classified TRANSPORT, not SERVER_ANSWER: the deadline is the SDK's own
        clock giving up on the wire, the same class as the per-request
        ReadTimeout it subsumes. `_undetermined` resolves the mode by reading
        the cache only -- an expired deadline never refreshes nor evicts the
        cached enforcement mode.
        """
        return self._undetermined(
            f"Enforcement deadline of {self.enforcement_timeout}s expired before "
            f"a verification decision was obtained",
            UnknownSource.TRANSPORT,
        )

    def _decide_capability(
        self,
        capability: str,
        resource: Optional[str] = None,
        context: Optional[Dict[str, Any]] = None,
        timeout_seconds: int = 300,
        telemetry: Optional[Dict[str, Any]] = None,
        _deadline: Optional[float] = None,
        declared_purpose: Optional[str] = None,
        purpose_ref: Optional[str] = None,
    ) -> VerificationDecision:
        """
        Ask AIM to decide on a capability, and return a typed three-state decision.

        Added in 2.0.0. PRIVATE ON PURPOSE. ``verify_capability`` is the single
        public entry point into the verification path, and every decorator in this
        SDK goes through it. A second public entry point with different failure
        semantics would be an escape hatch out of an authorization fix -- and a
        decorator calling this method directly would silently walk past the test
        stubs that patch the public one, leaving them green while testing nothing.

        This method NEVER raises for a denial: a denial is a decision, returned as
        ``Outcome.DENY``. It still raises ``AuthenticationError`` for a credential
        failure, which is a misconfiguration rather than a decision about the
        action.

        This method:
        1. Creates a verification request with capability details
        2. Signs the request with the agent's private key
        3. Sends the request to AIM
        4. Waits for approval/denial (up to timeout_seconds)
        5. Returns the decision, with the organization's enforcement mode and
           where that mode was resolved from

        Args:
            capability: Capability to verify (e.g., "db:read", "email:send", "file:write")
            resource: Resource being accessed (e.g., "users_table", "admin@example.com")
            context: Additional context about the capability usage
            timeout_seconds: Maximum time to wait for approval (default: 300s = 5min)
            telemetry: Optional causal-denial telemetry seam (best-effort, off the
                enforcement path). A dict with optional ``intent`` (IntentInput)
                and ``detection`` (DetectionInput) parts that the injection
                detector / intent classifier populate; joined with the enforcement
                outcome into one correlated record. Ignored unless telemetry
                capture was opted in at client construction.

        Returns:
            A :class:`~aim_sdk.decision.VerificationDecision`:
            - outcome: ALLOW, DENY or UNKNOWN
            - unknown_source: on UNKNOWN, whether the server answered or the
              transport failed. Only a transport failure may be handled
              permissively.
            - mode / mode_source: the organization's enforcement mode, and
              whether it came from this response, from the process-scoped cache,
              or was unavailable.
            - verification_id, status, reason, approved_by, expires_at

        Raises:
            AuthenticationError: If the agent's credentials were rejected (401)
        """
        # The enforcement deadline. `verify_capability` starts it on entry and
        # threads it here; a direct call (tests, future internal callers) gets
        # the same bound starting now. Monotonic, so a wall-clock step cannot
        # stretch or collapse it.
        if _deadline is None:
            _deadline = time.monotonic() + self.enforcement_timeout

        def _deadline_remaining() -> float:
            return _deadline - time.monotonic()

        # Create verification request payload
        # The same text datetime.utcnow() gave, which warns from Python 3.12 on:
        # in a program that shows warnings the line was written to its standard
        # error, and in one that turns them into errors nothing was sent.
        timestamp = datetime.now(timezone.utc).replace(tzinfo=None).isoformat() + 'Z'  # Match backend expected format

        # Build base request payload
        request_payload = {
            "agentId": self.agent_id,
            "capability": capability,
            "resource": resource,
            "context": context or {},
            "timestamp": timestamp,
        }

        if self.signing_key:
            # Ed25519 cryptographic signing mode
            # Backend expects "action_type" not "capability" for signature verification
            signature_payload = {
                "action_type": capability,
                "agent_id": self.agent_id,
                "context": context or {},
                "resource": resource,
                "timestamp": timestamp
            }
            signature_message = json.dumps(
                signature_payload, sort_keys=True, separators=(', ', ': ')
            )
            signature = self._sign_message(signature_message)
            request_payload["signature"] = signature
            request_payload["publicKey"] = self.public_key
        elif not self.api_key:
            raise ConfigurationError(
                "Ed25519 keys required for action verification. "
                "Initialize with private_key/public_key or use "
                "register_agent() to generate keys automatically."
            )

        # The declared purpose rides beside the signed message, as the server
        # reads it: it is this agent's own statement, AIM does not verify it and
        # decides nothing from it. Absent, the body is the one it always was.
        if declared_purpose is not None:
            request_payload["declaredPurpose"] = declared_purpose
            if purpose_ref is not None:
                request_payload["purposeRef"] = purpose_ref

        # SDK API endpoint
        endpoint = "/api/v1/sdk-api/verifications"

        # Mint the correlation ID at the earliest ingestion point and propagate it
        # best-effort. Minting/headers are skipped entirely when telemetry is off.
        correlation_id = mint_correlation_id() if self._telemetry_enabled else None

        # Send verification request using direct HTTP call to avoid double-signing
        try:
            url = f"{self.aim_url}{endpoint}"

            # Prepare headers based on authentication mode
            headers = {
                'Content-Type': 'application/json',
                'User-Agent': f'AIM-Python-SDK/{__version__}'
            }

            # Add API key header for API-key-only mode
            if self.api_key and not self.signing_key:
                headers[API_KEY_HEADER] = self.api_key

            # Add SDK token header if available (for usage tracking only, not auth)
            if self.sdk_token_id:
                headers['X-SDK-Token'] = self.sdk_token_id

            # Attach the correlation ID (best-effort, never overrides auth headers).
            headers.update(correlation_headers(correlation_id))

            def _send():
                # Every socket timeout on the enforcement path is the smaller
                # of the general per-request timeout and the time left on the
                # enforcement deadline -- never a fresh budget per attempt.
                return self.session.request(
                    method="POST",
                    url=url,
                    json=request_payload,
                    headers=headers,
                    timeout=min(self.timeout, max(_deadline_remaining(), 0.001))
                )

            if _deadline_remaining() <= 0:
                return self._enforcement_deadline_expired()
            response = _send()

            # A 429 is our own rate limiter declining to answer.
            # Retry it, bounded, honouring Retry-After, BEFORE classifying the
            # outcome -- obtaining the decision beats enforcing on its absence.
            # 429 only: the limiter returns without invoking the handler, so no
            # verification event exists and a retry cannot duplicate one. On a
            # 5xx the handler may have partly run, so a 5xx is never retried.
            attempts = 0
            while response.status_code == 429 and attempts < RATE_LIMIT_RETRY_ATTEMPTS:
                delay = self._retry_after_seconds(response)
                if delay > RATE_LIMIT_RETRY_MAX_DELAY_SECONDS or delay > timeout_seconds:
                    break
                if delay > _deadline_remaining():
                    # A 429 delay that would cross the enforcement deadline is
                    # not slept; the 429 is classified below as a server answer.
                    break
                attempts += 1
                console.warning(
                    f"AIM rate-limited this verification (429). Retrying in {delay}s "
                    f"(attempt {attempts} of {RATE_LIMIT_RETRY_ATTEMPTS})."
                )
                time.sleep(delay)
                if _deadline_remaining() <= 0:
                    # No request is started once the deadline has passed.
                    return self._enforcement_deadline_expired()
                response = _send()

            # Handle authentication errors
            if response.status_code == 401:
                try:
                    error_detail = response.json().get("error", "unknown error")
                except Exception:
                    error_detail = response.text
                # Server text sanitised where it enters the message (#384 class).
                raise AuthenticationError(
                    f"Authentication failed - invalid agent credentials: {_sanitize_reason(error_detail)}"
                )

            # Handle forbidden errors (denied action or agent status issue).
            # A 403 on this route is the server refusing the action -- the wire
            # form of a denial. It is returned as DENY rather than raised as an
            # authentication problem: telling a developer their credentials are
            # bad when policy refused them sends them to the wrong fix. The
            # server's own detail is carried in the reason so a revoked-agent 403
            # is still legible.
            if response.status_code == 403:
                # The body is a full VerificationResponse, not an error envelope:
                # `CreateVerification` builds the same struct for a denial and
                # returns it with status 403. It carries `denialReason`, `id` and
                # `enforcementMode`. This block used to read `error` -- a key the
                # backend never sends -- and nothing else, which is why every
                # production denial arrived with the reason "insufficient
                # permissions", an unresolved mode, and no verification id.
                try:
                    body = response.json()
                except Exception:
                    body = None
                if not isinstance(body, dict):
                    body = {}

                error_detail = _sanitize_reason(
                    body.get("denialReason")
                    or body.get("error")  # a proxy or gateway 403, not ours
                    or (response.text if not body else None)
                    or "insufficient permissions"
                )

                # Defect (A). The mode was resolved from a hard-coded None, so a
                # 403 never learned the org's mode from the one response that
                # states it. This is safe to honour only because an explicit DENY
                # now blocks in every mode; the two changes may not be separated
                # (see `enforcement.py`) -- reading a fresh `monitoring` off the
                # wire while the DENY row still consulted the mode would have
                # flipped warm-strict processes to RUN, because `resolve_mode`
                # correctly prefers a fresh RESPONSE over a stale CACHE.
                mode, mode_source = resolve_mode(
                    parse_enforcement_mode(body.get("enforcementMode")), self.agent_id
                )

                # Defect (B). Without the id, `report_execution_status` returns at
                # its first line, so AIM is never told the blocked action was
                # blocked and no row records that the control fired.
                #
                # Deliberately NOT claimed: that anyone sees this today. Migration
                # 053's execution columns (`executed`, `strict_mode`,
                # `executed_at`, `execution_error`) are write-only -- no
                # production SELECT names them; the only readers are in an
                # integration test. The cost of (B) is that the evidence does not
                # EXIST, not that a reader is currently misled. It starts being
                # read when the execution-outcome channel gets its own columns,
                # and a channel switched on over a gap in the data reads as "the
                # SDK ran denied actions" for every verification written before
                # this fix.
                verification_id = body.get("id")

                if correlation_id:
                    self._record_verification_telemetry(
                        correlation_id, capability, resource, "deny", error_detail, telemetry
                    )
                security_logger.log_authorization(
                    AuthzEventType.CAPABILITY_DENIED,
                    action=capability,
                    resource=resource,
                    granted=False,
                    agent_id=self.agent_id,
                    details={
                        "http_status": 403,
                        "denial_reason": error_detail,
                        "verification_id": verification_id,
                    },
                )
                return VerificationDecision(
                    outcome=Outcome.DENY,
                    mode=mode,
                    mode_source=mode_source,
                    verification_id=verification_id,
                    status="denied",
                    reason=str(error_detail),
                )

            # Every remaining status >= 400 is a server ANSWER that carried no
            # decision -- 400, 404, 409, 429, and all 5xx. Before 2.0.0 each of
            # these returned `verified: False` and the decorators read that as
            # "not permitted, but carry on", which is how a 429 turned
            # verification off for an IP at zero cost to an attacker. They are
            # UNKNOWN with SERVER_ANSWER, which is never permissive.
            if response.status_code >= 400:
                error_msg = f"HTTP {response.status_code} error"
                try:
                    # Server text sanitised where it enters the string that both
                    # the console warning and the decision reason are built from
                    # (#384 class) — this print happens BEFORE the decision
                    # exists, so construction-time sanitisation cannot cover it.
                    error_detail = _sanitize_reason(response.json().get("error", response.text))
                    error_msg = f"{error_msg}: {error_detail}"
                except Exception:
                    error_msg = f"{error_msg}: {_sanitize_reason(response.text[:200])}"

                console.warning(f"Verification request failed: {error_msg}")
                return self._undetermined(error_msg, UnknownSource.SERVER_ANSWER)

            response.raise_for_status()
            result = response.json()

            verification_id = result.get("id")
            status = result.get("status")

            # The organization's enforcement mode, finally read off the wire. The
            # backend has always sent this; before 2.0.0 the decorator looked for
            # it on the client's return value, which no return site ever set, so
            # it fell back to "monitoring" on every single call and the dashboard
            # setting had no effect on the Python SDK at all.
            #
            # An absent or unrecognised value resolves to UNKNOWN, never to
            # monitoring: the backend emits "unknown" when its own organization
            # lookup failed, and a degraded upstream must not be able to produce
            # the lenient outcome by failing.
            response_mode = parse_enforcement_mode(result.get("enforcementMode"))
            mode, mode_source = resolve_mode(response_mode, self.agent_id)

            # If approved (or auto-approved in monitoring mode), return immediately
            if status in ("approved", "auto-approved"):
                # Record the enforcement outcome (allow) BEFORE returning, so the
                # causal-denial joiner sees the matching enforcement fact.
                if correlation_id:
                    self._record_verification_telemetry(
                        correlation_id, capability, resource, "allow", None, telemetry
                    )
                security_logger.log_authorization(
                    AuthzEventType.CAPABILITY_GRANTED,
                    action=capability,
                    resource=resource,
                    granted=True,
                    agent_id=self.agent_id,
                    details={
                        "verification_id": verification_id,
                        "approved_by": result.get("approvedBy"),
                        "auto_approved": True
                    }
                )
                return VerificationDecision(
                    outcome=Outcome.ALLOW,
                    mode=mode,
                    mode_source=mode_source,
                    verification_id=verification_id,
                    status=status,
                    approved_by=result.get("approvedBy"),
                    expires_at=result.get("expiresAt"),
                )

            # A denial is a DECISION, so it is returned, not raised. The public
            # verify_capability raises on it; keeping the raise out of here is
            # what lets a caller distinguish "AIM said no" from "AIM never
            # answered" without catching anything.
            if status == "denied":
                # `denialReason`, not `denial_reason`. Every field on this route is
                # a `VerificationResponse` json tag and those are camelCase; the
                # snake_case spelling read here since 1.x matches nothing the
                # backend has ever sent, so the administrator's stated reason was
                # replaced by this literal default on every denial.
                reason = result.get("denialReason") or "Action denied by policy"
                # Record the enforcement outcome (deny) BEFORE the raise -- this is
                # the causal-denial case the telemetry exists to capture.
                if correlation_id:
                    self._record_verification_telemetry(
                        correlation_id, capability, resource, "deny", reason, telemetry
                    )
                security_logger.log_authorization(
                    AuthzEventType.CAPABILITY_DENIED,
                    action=capability,
                    resource=resource,
                    granted=False,
                    agent_id=self.agent_id,
                    details={"verification_id": verification_id, "denial_reason": reason}
                )
                return VerificationDecision(
                    outcome=Outcome.DENY,
                    mode=mode,
                    mode_source=mode_source,
                    verification_id=verification_id,
                    status=status,
                    reason=reason,
                )

            # If pending, poll for result (thread the telemetry context through so
            # a JIT approval/denial is captured the same way).
            if status == "pending":
                # `require_approval` says "waiting" only now, when the server
                # has said so.
                watch = _approval_watch.get()
                if watch is not None:
                    watch.server_answered_pending()
                # The server has answered the POST, so the first poll gets the
                # whole deadline and not what the POST left of it.
                return self._wait_for_approval(
                    verification_id, timeout_seconds,
                    correlation_id=correlation_id, capability=capability,
                    resource=resource, telemetry=telemetry,
                    fallback_mode=mode, fallback_mode_source=mode_source,
                    deadline=time.monotonic() + self.enforcement_timeout,
                )

            # A status we do not recognise is a server answer that carried no
            # decision we can act on. Not permissive.
            return self._undetermined(
                f"Unexpected verification status: {status}", UnknownSource.SERVER_ANSWER
            )

        except (AuthenticationError, ActionDeniedError) as e:
            # A rejected credential is not a policy denial: AIM never verified
            # anything, so the check renders UNVERIFIED, distinguishable in the
            # result field from an administrator's deny. An ActionDeniedError
            # raised through here IS a denial and keeps the DENIED literal.
            security_logger.log_authorization(
                AuthzEventType.CAPABILITY_CHECK,
                action=capability,
                resource=resource,
                granted=False,
                agent_id=self.agent_id,
                error=str(e),
                result="UNVERIFIED" if isinstance(e, AuthenticationError) else None
            )
            raise
        except requests.exceptions.RequestException as e:
            # Handle network errors (connection refused, timeout, etc.).
            # AIM was never asked, so the event must not carry the policy-denial
            # literal DENIED: a SOC reading DENIED for an action that then ran
            # (the monitoring/unresolved leniency below) would chase a denial
            # nobody issued. UNAVAILABLE states what happened: no answer.
            #
            # The reason is the SAME rendering `_make_request` raises, so the
            # host, the failure class and the next step read identically
            # whether the caller was verifying or reporting.
            transport_reason = _transport_failure_message(e, self.aim_url)
            security_logger.log_authorization(
                AuthzEventType.CAPABILITY_CHECK,
                action=capability,
                resource=resource,
                granted=False,
                agent_id=self.agent_id,
                error=transport_reason,
                result="UNAVAILABLE"
            )
            # NOT warned on here. This method only produces a decision; whether
            # that decision is raised or acted on permissively is the caller's
            # to decide, and printing from here put a "Warning: Network error
            # during verification: ..." line on stdout immediately before
            # `verify_capability` raised a VerificationUnavailableError saying
            # the same thing -- a print beside a raise, with the raw urllib3
            # chain in it. The permissive path still warns: `_verify_and_enforce`
            # prints the verdict's warning before it runs the body.
            #
            # THE transport allowlist. UNKNOWN is populated from the transport
            # exception here and nowhere else -- never from a status code -- so
            # the permissive class cannot grow by someone adding a status to a
            # denylist somewhere.
            return self._undetermined(transport_reason, UnknownSource.TRANSPORT)
        except json.JSONDecodeError as e:
            # The server answered; the body was not JSON. It answered, so this is
            # not the transport class and is not permissive.
            console.warning(f"Invalid JSON response from server: {str(e)}")
            return self._undetermined(
                f"JSON decode error: {str(e)}", UnknownSource.SERVER_ANSWER
            )
        except Exception as e:
            # An unexpected failure inside our own code. It is not provably a
            # transport failure, so it does not get the transport allowlist's
            # leniency.
            console.warning(f"Unexpected error during verification: {type(e).__name__}: {str(e)}")
            return self._undetermined(
                f"Unexpected error: {type(e).__name__}: {str(e)}",
                UnknownSource.SERVER_ANSWER,
            )

    # ---------------------------------------------------------------------- #
    # Causal-denial telemetry helpers (best-effort, off the enforcement path).
    # ---------------------------------------------------------------------- #
    def _record_verification_telemetry(
        self,
        correlation_id: str,
        capability: str,
        resource: Optional[str],
        decision: str,
        denied_reason: Optional[str],
        telemetry_seam: Optional[Dict[str, Any]],
    ) -> None:
        """
        Feed the enforcement outcome (and any supplied intent/detection) into the
        correlation joiner. Fully best-effort: a missing joiner, missing agent, or
        any raised error is swallowed so capability verification is never affected.
        """
        try:
            joiner = self._get_joiner()
            if joiner is None or not self.agent_id:
                return

            enforcement = EnforcementInput(
                decision=decision,
                outcome="ALLOW" if decision == "allow" else "DENY",
                capability=capability,
                resource=resource or "",
                source=self._enforcement_source,
                denied_reason=None if decision == "allow" else denied_reason,
            )
            joiner.ingest_enforcement(correlation_id, self.agent_id, enforcement)

            if telemetry_seam:
                intent = telemetry_seam.get("intent")
                detection = telemetry_seam.get("detection")
                if intent is not None:
                    joiner.ingest_intent(correlation_id, intent)
                if detection is not None:
                    joiner.ingest_detection(correlation_id, detection)
        except Exception as error:  # pragma: no cover - defensive
            try:
                console.debug(f"telemetry error (ignored): {error}")
            except Exception:
                pass

    def _get_joiner(self) -> Optional[CorrelationJoiner]:
        """
        Resolve the joiner: a caller-supplied one wins; otherwise lazily create
        and start an internally managed joiner with a daemon flush thread. Returns
        None when telemetry is disabled.
        """
        if not self._telemetry_enabled:
            return None
        # Spin up the upload relay alongside the joiner when stage-2 sharing is on.
        self._ensure_relay()
        if self._supplied_joiner is not None:
            return self._supplied_joiner
        if self._own_joiner is None:
            # Write to the same dir the relay reads, so an enabled relay actually
            # finds the records this joiner produces.
            self._own_joiner = CorrelationJoiner(data_dir=self._telemetry_dir)
            self._own_joiner.start()
        return self._own_joiner

    def _ensure_relay(self) -> None:
        """
        Lazily start the managed upload relay. No-op unless telemetry capture AND
        relay sharing are both opted in (two-stage consent). The relay drains the
        local correlated-events log to the Registry on its own daemon timer.
        """
        if not self._telemetry_enabled or not isinstance(self._relay_config, dict):
            return
        if self._relay_config.get("enabled") is not True:
            return
        if self._own_relay is not None:
            return
        # Pin the relay to the same resolved dir as the auto-joiner sink.
        relay_kwargs = {k: v for k, v in self._relay_config.items() if k != "data_dir"}
        self._own_relay = CorrelatedRelay(data_dir=self._telemetry_dir, **relay_kwargs)
        self._own_relay.start()

    def close_telemetry(self) -> None:
        """
        Stop the internally managed telemetry joiner thread and upload relay, if
        created. A caller-supplied joiner is left untouched (the caller owns its
        lifecycle). Safe to call multiple times.
        """
        if self._own_joiner is not None:
            try:
                self._own_joiner.stop()
            except Exception:
                pass
            self._own_joiner = None
        if self._own_relay is not None:
            try:
                self._own_relay.stop()
            except Exception:
                pass
            self._own_relay = None

    # Backwards compatibility alias
    def verify_capability(
        self,
        capability: str,
        resource: Optional[str] = None,
        context: Optional[Dict[str, Any]] = None,
        timeout_seconds: int = 300,
        telemetry: Optional[Dict[str, Any]] = None,
        declared_purpose: Optional[str] = None,
        purpose_ref: Optional[str] = None,
    ) -> Dict:
        """
        Request verification for a capability from AIM.

        THE single public entry point into the verification path. Every decorator
        in this SDK goes through it.

        Returns ONLY when the capability is permitted. Since 2.0.0 the three
        states are carried by Python's own type system rather than by a boolean:
        an allow returns, a denial raises, and "no decision was obtained" raises a
        different type. There is no longer any ``verified: False`` in this SDK, so
        "denied" and "could not determine" can no longer be confused -- previously
        both produced the same falsy dict and the decorators treated the pair as
        "not permitted, but carry on".

        Two limits apply. The client's ``enforcement_timeout`` (default 5.0s)
        bounds how long the SDK waits for the server to answer: the verification
        request with its 429 retries, and then, started again after every
        answer, the polls of an approval wait. ``timeout_seconds`` bounds how
        long a person may take to approve while the server answers "pending".

        Args:
            capability: Capability to verify (e.g., "db:read", "email:send", "file:write")
            resource: Resource being accessed (e.g., "users_table", "admin@example.com")
            context: Additional context about the capability usage
            timeout_seconds: Maximum time to wait for approval (default: 300s = 5min)
            telemetry: Optional causal-denial telemetry seam (best-effort, off the
                enforcement path). A dict with optional ``intent`` (IntentInput)
                and ``detection`` (DetectionInput) parts that the injection
                detector / intent classifier populate; joined with the enforcement
                outcome into one correlated record. Ignored unless telemetry
                capture was opted in at client construction.
            declared_purpose: Optional. This agent's own statement of the task
                the call serves: free text of at most 280 characters. AIM does
                not verify it and makes no decision from it. A deployment that
                stores declared purposes keeps it beside the decision; any
                other drops it. It is sent beside the signed message, not inside
                it, and is not part of any telemetry record. ``None`` sends
                nothing.
            purpose_ref: Optional reference to the task or credential the
                purpose came from, at most 128 characters. Sent only with
                ``declared_purpose``.

        Returns:
            Verification result dict with keys:
            - verified: bool (always True -- a non-allow raises)
            - verification_id: str (unique ID for this verification)
            - approved_by: str (user who approved, if applicable)
            - expires_at: str (ISO timestamp when approval expires)
            - mode: str (the organization's enforcement mode; new in 2.0.0)
            - mode_source: str (where that mode came from; new in 2.0.0)

            DEPRECATED SHAPE: in 4.0.0 this returns a
            :class:`~aim_sdk.decision.VerificationDecision` instead of a dict.

        Raises:
            ActionDeniedError: If capability is explicitly denied
            VerificationUnavailableError: If no decision could be obtained
            VerificationError: If verification request fails
            AuthenticationError: If the agent's credentials were rejected
        """
        # ONE deadline over the verification POST and its bounded 429 retries,
        # started on entry. An approval wait starts it again after every answer
        # and is itself bounded by `timeout_seconds`.
        deadline = time.monotonic() + self.enforcement_timeout
        decision = self._decide_capability(
            capability=capability,
            resource=resource,
            context=context,
            timeout_seconds=timeout_seconds,
            telemetry=telemetry,
            _deadline=deadline,
            declared_purpose=declared_purpose,
            purpose_ref=purpose_ref,
        )

        # The dict returned below holds no status. `require_approval` reads the
        # server's own status from here.
        watch = _approval_watch.get()
        if watch is not None:
            watch.decision = decision

        if decision.outcome is Outcome.ALLOW:
            self._warn_legacy_return_shape()
            return decision.to_legacy_dict()

        if decision.outcome is Outcome.DENY:
            raise ActionDeniedError(
                f"Action denied: {decision.reason or 'Action denied by policy'}",
                decision=decision,
            )

        raise VerificationUnavailableError(
            f"AIM returned no verification decision: "
            f"{decision.reason or 'no detail available'}",
            decision=decision,
        )

    def _warn_legacy_return_shape(self) -> None:
        """
        Announce, once per process, that the dict return goes away in 4.0.0.

        Required by the deprecation timeline in ``docs/VERSIONING.md``: a shape
        that changes in a major must have warned in a prior minor.

        Deliberately a module-level once-per-process warning rather than a
        warning-emitting dict subclass. A subclass changes behaviour under
        ``json.dumps``, ``**`` spread, ``copy()`` and pickling -- a subtle
        serialization bug is a worse defect than the one this release fixes -- and
        it would fire inside this SDK's own decorators, warning every user who
        never reads the return value at all.
        """
        global _WARNED_LEGACY_RETURN
        if _WARNED_LEGACY_RETURN:
            return
        _WARNED_LEGACY_RETURN = True
        warnings.warn(
            "verify_capability() returns a dict today and will return a typed "
            "aim_sdk.decision.VerificationDecision in aim-sdk 4.0.0. The 'verified' "
            "key is superseded by the decision's outcome. Reading 'verification_id', "
            "'approved_by' and 'expires_at' keeps working via attributes of the same "
            "name.",
            DeprecationWarning,
            stacklevel=3,
        )

    def _verify_and_enforce(
        self,
        capability: str,
        resource: Optional[str] = None,
        context: Optional[Dict[str, Any]] = None,
        timeout_seconds: int = 300,
        what: Optional[str] = None,
        telemetry: Optional[Dict[str, Any]] = None,
        declared_purpose: Optional[str] = None,
        purpose_ref: Optional[str] = None,
    ):
        """
        Verify a capability and apply the one enforcement rule.

        Every decorator on this client uses this, and so does ``aim_verify``. It
        deliberately calls the PUBLIC ``verify_capability`` rather than the
        private decision method: that is the single entry point into the
        authorization path, and it is the method existing tests stub. A decorator
        that shortcut to the private method would walk straight past those stubs
        and leave them green while testing nothing.

        Returns:
            (verdict, decision). The caller runs the wrapped body iff
            ``verdict.run``, and raises ``verdict.error`` otherwise.
        """
        label = what or f"'{capability}'"

        decision = self._verification_decision(
            capability=capability,
            resource=resource,
            context=context,
            timeout_seconds=timeout_seconds,
            telemetry=telemetry,
            declared_purpose=declared_purpose,
            purpose_ref=purpose_ref,
        )

        verdict = _evaluate_enforcement(
            decision, strict_override=strict_mode_override(), what=label
        )

        if verdict.warning:
            console.warning(verdict.warning)
        if verdict.pending_change:
            # One stream only: the typed warning (filterable, stderr). Printing
            # the same sentence through console.warning as well made every
            # unreachable-AIM verification say it twice, once per stream.
            warnings.warn(verdict.pending_change, PendingEnforcementChange, stacklevel=3)

        return verdict, decision

    def _verification_decision(
        self,
        capability: str,
        resource: Optional[str] = None,
        context: Optional[Dict[str, Any]] = None,
        timeout_seconds: int = 300,
        telemetry: Optional[Dict[str, Any]] = None,
        declared_purpose: Optional[str] = None,
        purpose_ref: Optional[str] = None,
    ) -> VerificationDecision:
        """
        Ask through the PUBLIC ``verify_capability`` and return the decision it
        stood for, whether it returned or raised. No rule is applied here and
        nothing is printed: the caller decides what the decision means.
        """
        def _synthetic(outcome, reason, unknown_source=UnknownSource.NONE):
            # A caller (or a test stub) can raise ActionDeniedError without a
            # decision attached. Mode UNKNOWN, never MONITORING: an exception that
            # carries no mode is not evidence that the organization chose leniency.
            return VerificationDecision(
                outcome=outcome,
                mode=EnforcementMode.UNKNOWN,
                mode_source=ModeSource.UNAVAILABLE,
                reason=reason,
                unknown_source=unknown_source,
            )

        # Passed only when the caller stated one, so the call is the one it
        # always was otherwise.
        purpose_args: Dict[str, Any] = {}
        if declared_purpose is not None:
            purpose_args["declared_purpose"] = declared_purpose
            if purpose_ref is not None:
                purpose_args["purpose_ref"] = purpose_ref

        try:
            result = self.verify_capability(
                capability=capability,
                resource=resource,
                context=context,
                timeout_seconds=timeout_seconds,
                telemetry=telemetry,
                **purpose_args,
            )
        except ActionDeniedError as e:
            decision = e.decision or _synthetic(Outcome.DENY, str(e))
        except VerificationUnavailableError as e:
            decision = e.decision or _synthetic(
                Outcome.UNKNOWN, str(e), UnknownSource.SERVER_ANSWER
            )
        except (AuthenticationError, ConfigurationError):
            # A credential or configuration failure is not a decision about the
            # action, and it is not something enforcement mode should soften.
            raise
        except VerificationError as e:
            decision = _synthetic(Outcome.UNKNOWN, str(e), UnknownSource.SERVER_ANSWER)
        else:
            # An ALLOW. Tolerate a stubbed or pre-2.0.0-shaped dict: read the
            # mode if it is there, and treat its absence as UNKNOWN.
            if isinstance(result, VerificationDecision):
                decision = result
            else:
                payload = result if isinstance(result, dict) else {}
                decision = VerificationDecision(
                    outcome=Outcome.ALLOW,
                    mode=parse_enforcement_mode(payload.get("mode")),
                    mode_source=(
                        ModeSource.RESPONSE
                        if payload.get("mode_source") == ModeSource.RESPONSE.value
                        else ModeSource.CACHE
                        if payload.get("mode_source") == ModeSource.CACHE.value
                        else ModeSource.UNAVAILABLE
                    ),
                    verification_id=payload.get("verification_id"),
                    approved_by=payload.get("approved_by"),
                    expires_at=payload.get("expires_at"),
                    status="approved",
                )

        return decision

    def _log_unverified_execution(self, capability: str, resource: Optional[str],
                                  decision: "VerificationDecision") -> None:
        """
        Record locally that an action is executing WITHOUT a completed
        verification (the enforcement rule's monitoring / unresolved-mode
        leniency). Without this event the security log showed only the failed
        check -- once rendered DENIED -- and nothing recording that
        the action then ran, so "AIM said no" and "AIM was never asked, and
        the action executed anyway" were indistinguishable to a SOC. No request
        to the server can cover this case: in the unreachable-server scenario
        it fails on the same dead transport.
        """
        security_logger.log_authorization(
            AuthzEventType.ACTION_EXECUTED,
            action=capability,
            resource=resource,
            granted=False,
            agent_id=self.agent_id,
            result="EXECUTED_UNVERIFIED",
            details={
                "outcome": decision.outcome.value,
                "reason": decision.reason,
            }
        )

    def verify_action(
        self,
        action_type: str,
        resource: Optional[str] = None,
        context: Optional[Dict[str, Any]] = None,
        timeout_seconds: int = 300,
        telemetry: Optional[Dict[str, Any]] = None,
    ) -> Dict:
        """
        DEPRECATED: Use verify_capability() instead.

        This method is kept for backwards compatibility but will be removed in a future version.
        """
        import warnings
        warnings.warn(
            "verify_action() is deprecated, use verify_capability() instead",
            DeprecationWarning,
            stacklevel=2
        )
        return self.verify_capability(
            capability=action_type,
            resource=resource,
            context=context,
            timeout_seconds=timeout_seconds,
            telemetry=telemetry,
        )

    def _wait_for_approval(
        self,
        verification_id: str,
        timeout_seconds: int,
        correlation_id: Optional[str] = None,
        capability: Optional[str] = None,
        resource: Optional[str] = None,
        telemetry: Optional[Dict[str, Any]] = None,
        fallback_mode: "EnforcementMode" = EnforcementMode.UNKNOWN,
        fallback_mode_source: "ModeSource" = ModeSource.UNAVAILABLE,
        deadline: Optional[float] = None,
    ) -> VerificationDecision:
        """
        Poll AIM server for verification approval.

        Args:
            verification_id: ID of the verification request
            timeout_seconds: Maximum time to wait. While the server keeps
                answering "pending", this alone ends the wait.
            deadline: the `time.monotonic()` instant by which the server must
                have answered a poll. Each answer to a poll starts it again,
                `enforcement_timeout` long, for the next poll. When it expires,
                no further poll or sleep is started and the call returns
                UNKNOWN/TRANSPORT. None (a direct caller) sets no such limit.
            fallback_mode: enforcement mode from the request that created this
                verification, used when a poll response does not carry one.
            fallback_mode_source: where that fallback came from.

        Returns:
            A VerificationDecision. A JIT request that is never answered returns
            UNKNOWN with SERVER_ANSWER -- the server is reachable and answering
            "pending", we simply never got a decision. Before 2.0.0 this raised
            VerificationError, which the decorators' blanket `except Exception`
            routed into the fail-open branch, so an unanswered approval request
            executed the action it was waiting on.

        Raises:
            AuthenticationError: If the agent's credentials were rejected
            VerificationError: If the client is not configured to poll at all
        """
        start_time = time.time()
        poll_interval = 2  # Start with 2 second polls

        # Whether the server answered the latest poll, with any HTTP status.
        answered = False

        def _deadline_remaining() -> Optional[float]:
            return None if deadline is None else deadline - time.monotonic()

        def _wait_remaining() -> float:
            return timeout_seconds - (time.time() - start_time)

        def _sleep_between_polls(seconds: float) -> None:
            # A sleep never crosses the end of the approval wait. After a poll
            # that got no answer it does not cross the enforcement deadline
            # either, and the top-of-loop check expires the call on wake. After
            # an answered poll nothing is owed by the server, so the deadline
            # does not run.
            seconds = min(seconds, _wait_remaining())
            remaining = _deadline_remaining()
            if remaining is not None and not answered:
                seconds = min(seconds, remaining)
            if seconds > 0:
                time.sleep(seconds)

        deadline_expired = False

        # Defect #160: this endpoint is signature-authed and agent-scoped.
        # We Ed25519-sign the canonical request and send three headers; the
        # backend rejects the request if any are missing, the timestamp is
        # outside +/- a small skew window, the signature doesn't verify,
        # or the verification event isn't owned by this agent.
        #
        # Canonical message (newline-separated, no trailing newline):
        #   GET\n/api/v1/sdk-api/verifications/<id>\n<agent_id>\n<unix_ts>
        if not self.signing_key or not self.agent_id:
            raise VerificationError(
                "Cannot poll verification: agent signing key or agent_id missing. "
                "AIM SDK 1.22.0+ requires Ed25519 signing for verification polling."
            )

        # Normalize both UUIDs to canonical lowercase before signing so that the
        # SDK and backend (which uses Go uuid.UUID.String(), always lowercase)
        # produce byte-identical canonical messages regardless of caller casing.
        import uuid as _uuid
        try:
            vid_norm = str(_uuid.UUID(str(verification_id)))
        except (ValueError, AttributeError):
            vid_norm = str(verification_id).lower()
        try:
            agent_id_norm = str(_uuid.UUID(str(self.agent_id)))
        except (ValueError, AttributeError):
            agent_id_norm = str(self.agent_id).lower()

        while _wait_remaining() > 0:
            if answered and deadline is not None:
                # The latest poll was answered: the deadline starts again.
                deadline = time.monotonic() + self.enforcement_timeout
            answered = False
            remaining = _deadline_remaining()
            if remaining is not None and remaining <= 0:
                # No poll is started once the enforcement deadline has passed.
                deadline_expired = True
                break
            try:
                url = f"{self.aim_url}/api/v1/sdk-api/verifications/{vid_norm}"

                ts = str(int(time.time()))
                canonical = (
                    f"GET\n/api/v1/sdk-api/verifications/{vid_norm}\n"
                    f"{agent_id_norm}\n{ts}"
                )
                signature_b64 = base64.b64encode(
                    self.signing_key.sign(canonical.encode('utf-8')).signature
                ).decode('utf-8')

                headers = {
                    'Content-Type': 'application/json',
                    'User-Agent': f'AIM-Python-SDK/{__version__}',
                    'X-AIM-Agent-ID': agent_id_norm,
                    'X-AIM-Timestamp': ts,
                    'X-AIM-Signature': signature_b64,
                }

                # SDK token / api key / oauth tokens are accepted but no longer
                # gate this endpoint; kept for telemetry continuity.
                if self.api_key:
                    headers[API_KEY_HEADER] = self.api_key
                elif self.oauth_token_manager:
                    try:
                        access_token = self.oauth_token_manager.get_access_token()
                        if access_token:
                            headers['Authorization'] = f'Bearer {access_token}'
                    except Exception:
                        pass

                if self.sdk_token_id:
                    headers['X-SDK-Token'] = self.sdk_token_id

                # Each poll's socket timeout is the smallest of the general
                # per-request timeout, the time left of the approval wait and
                # the time left on the deadline.
                poll_timeout = min(self.timeout, _wait_remaining())
                if remaining is not None:
                    poll_timeout = min(poll_timeout, remaining)
                response = self.session.request(
                    method="GET",
                    url=url,
                    headers=headers,
                    timeout=max(poll_timeout, 0.001)
                )
                answered = True

                # Handle authentication errors
                if response.status_code == 401:
                    raise AuthenticationError("Authentication failed - invalid agent credentials")

                # Handle forbidden errors
                if response.status_code == 403:
                    raise AuthenticationError("Forbidden - insufficient permissions")

                # Handle 404 - endpoint not found. A server answer with no
                # decision: undetermined, and never permissive.
                if response.status_code == 404:
                    console.warning("Verification endpoint not found (404). Cannot poll for approval.")
                    return self._undetermined(
                        "Verification endpoint not available - cannot complete approval process",
                        UnknownSource.SERVER_ANSWER,
                    )

                # Handle other HTTP errors
                if response.status_code >= 400:
                    error_msg = f"HTTP {response.status_code} error"
                    try:
                        # Server text sanitised at entry (#384 class).
                        error_detail = _sanitize_reason(response.json().get("error", response.text))
                        error_msg = f"{error_msg}: {error_detail}"
                    except Exception:
                        error_msg = f"{error_msg}: {_sanitize_reason(response.text[:200])}"
                    # Continue polling on transient errors, but log the issue
                    console.warning(f"Error polling verification status: {error_msg}")
                    _sleep_between_polls(poll_interval)
                    poll_interval = min(poll_interval * 1.5, 10)
                    continue

                response.raise_for_status()
                result = response.json()

                status = result.get("status")

                if status in ("approved", "auto-approved"):
                    if correlation_id and capability:
                        self._record_verification_telemetry(
                            correlation_id, capability, resource, "allow", None, telemetry
                        )
                    security_logger.log_authorization(
                        AuthzEventType.JIT_APPROVED,
                        action="capability_verification",
                        resource=None,
                        granted=True,
                        agent_id=self.agent_id,
                        details={
                            "verification_id": verification_id,
                            "approved_by": result.get("approvedBy"),
                            "expires_at": result.get("expiresAt")
                        }
                    )
                    poll_mode, poll_mode_source = resolve_mode(
                        parse_enforcement_mode(result.get("enforcementMode")), self.agent_id
                    )
                    if poll_mode is EnforcementMode.UNKNOWN:
                        poll_mode, poll_mode_source = fallback_mode, fallback_mode_source
                    return VerificationDecision(
                        outcome=Outcome.ALLOW,
                        mode=poll_mode,
                        mode_source=poll_mode_source,
                        verification_id=verification_id,
                        status=status,
                        approved_by=result.get("approvedBy"),
                        expires_at=result.get("expiresAt"),
                    )

                if status == "denied":
                    # THE JIT denial. `writeVerificationResponse` copies the
                    # administrator's reason into `denialReason`; reading
                    # `denial_reason` matched nothing, so a developer blocked by a
                    # human decision was told only "Action denied" and never why.
                    reason = result.get("denialReason") or "Action denied"
                    if correlation_id and capability:
                        self._record_verification_telemetry(
                            correlation_id, capability, resource, "deny", reason, telemetry
                        )
                    security_logger.log_authorization(
                        AuthzEventType.JIT_DENIED,
                        action="capability_verification",
                        resource=None,
                        granted=False,
                        agent_id=self.agent_id,
                        details={"verification_id": verification_id, "denial_reason": reason}
                    )
                    poll_mode, poll_mode_source = resolve_mode(
                        parse_enforcement_mode(result.get("enforcementMode")), self.agent_id
                    )
                    if poll_mode is EnforcementMode.UNKNOWN:
                        poll_mode, poll_mode_source = fallback_mode, fallback_mode_source
                    return VerificationDecision(
                        outcome=Outcome.DENY,
                        mode=poll_mode,
                        mode_source=poll_mode_source,
                        verification_id=verification_id,
                        status=status,
                        reason=reason,
                    )

                # Still pending, wait and retry
                _sleep_between_polls(poll_interval)
                poll_interval = min(poll_interval * 1.5, 10)  # Exponential backoff up to 10s

            except (AuthenticationError, ActionDeniedError, VerificationError, VerificationUnavailableError):
                raise
            except requests.exceptions.RequestException as e:
                # Handle network errors - continue polling on transient network
                # issues. Same rendering as every other transport report, so a
                # caller watching an approval wait is not shown a urllib3 pool
                # chain where every other method shows the host and the class.
                console.warning(
                    f"Still waiting for approval; "
                    f"{_request_failure_message(e, self.aim_url)}"
                )
                _sleep_between_polls(poll_interval)
                poll_interval = min(poll_interval * 1.5, 10)
            except json.JSONDecodeError as e:
                # Handle JSON parsing errors - continue polling
                console.warning(f"Invalid JSON response while polling: {str(e)}")
                _sleep_between_polls(poll_interval)
                poll_interval = min(poll_interval * 1.5, 10)
            except Exception as e:
                # Continue polling on any other transient errors
                console.warning(f"Unexpected error while polling: {type(e).__name__}: {str(e)}")
                _sleep_between_polls(poll_interval)
                poll_interval = min(poll_interval * 1.5, 10)

        if deadline_expired:
            # The ENFORCEMENT deadline expired, not the approval wait's own
            # `timeout_seconds`: UNKNOWN with TRANSPORT (the class the deadline
            # subsumes), where the exhausted approval wait below stays
            # SERVER_ANSWER -- there the server kept answering "pending".
            expired = self._enforcement_deadline_expired()
            if expired.mode is EnforcementMode.UNKNOWN and fallback_mode is not EnforcementMode.UNKNOWN:
                return replace(expired, mode=fallback_mode, mode_source=fallback_mode_source)
            return expired

        security_logger.log_authorization(
            AuthzEventType.JIT_TIMEOUT,
            action="capability_verification",
            resource=None,
            granted=False,
            agent_id=self.agent_id,
            details={"verification_id": verification_id, "timeout_seconds": timeout_seconds}
        )
        # A JIT request nobody answered. The server is reachable and kept saying
        # "pending", so this is a server answer, not a transport failure, and it is
        # never permissive. Before 2.0.0 this raised VerificationError, which the
        # decorators' blanket `except Exception` routed into the fail-open branch --
        # so an approval request that timed out executed the very action it was
        # waiting for a human to approve.
        # The status is the last one the server stated: the request was still
        # pending when the wait ended.
        timed_out = replace(
            self._undetermined(
                f"Verification timeout after {timeout_seconds} seconds - no decision was made",
                UnknownSource.SERVER_ANSWER,
            ),
            status="pending",
        )
        if timed_out.mode is EnforcementMode.UNKNOWN and fallback_mode is not EnforcementMode.UNKNOWN:
            return replace(timed_out, mode=fallback_mode, mode_source=fallback_mode_source)
        return timed_out

    def log_capability_result(
        self,
        verification_id: str,
        success: bool,
        result_summary: Optional[str] = None,
        error_message: Optional[str] = None
    ):
        """
        DEPRECATED: sends nothing and records nothing.

        This method posted the result of a capability execution to
        POST /api/v1/sdk-api/verifications/{id}/result. The server refuses
        every request to that route, so the post recorded nothing, and the
        method no longer sends it. It is kept so that code that calls it
        keeps running. The decorators of this client do not call it.

        Args:
            verification_id: accepted and not used
            success: accepted and not used
            result_summary: accepted and not used
            error_message: accepted and not used
        """
        warnings.warn(RESULT_REPORT_WITHDRAWN.format(method="log_capability_result"),
                      DeprecationWarning, stacklevel=2)

    def report_execution_status(
        self,
        verification_id: str,
        executed: bool,
        strict_mode: bool,
        execution_error: Optional[str] = None
    ):
        """
        Report execution status to AIM backend.

        This method is called by decorators after a function execution attempt to report
        whether the function was actually executed. This enables accurate dashboard messaging:
        - If strict_mode=True and verification denied: executed=False (blocked)
        - If strict_mode=False and verification denied: executed=True (logged but allowed)
        - If verification approved: executed=True (normal execution)

        Args:
            verification_id: ID from verify_capability response
            executed: Whether the decorated function was actually executed
            strict_mode: Whether SDK was in strict mode (AIM_STRICT_MODE env var).
                Not sent: the server takes the enforcement mode from the agent's
                organization, and the request it binds has no member for it.
            execution_error: Error message if execution failed

        Note:
            This method is fire-and-forget - it won't raise exceptions on failure.
        """
        if not verification_id:
            return  # Can't report without verification ID

        try:
            url = f"{self.aim_url}/api/v1/sdk-api/verifications/{verification_id}/execution-status"

            headers = {
                'Content-Type': 'application/json',
                'User-Agent': f'AIM-Python-SDK/{__version__}'
            }

            if self.api_key:
                headers[API_KEY_HEADER] = self.api_key
            elif self.oauth_token_manager:
                try:
                    access_token = self.oauth_token_manager.get_access_token()
                    if access_token:
                        headers['Authorization'] = f'Bearer {access_token}'
                except Exception:
                    pass  # Continue without OAuth if it fails

            if self.sdk_token_id:
                headers['X-SDK-Token'] = self.sdk_token_id

            payload = {
                "executed": executed,
                "executedAt": datetime.now(timezone.utc).isoformat()
            }

            if execution_error:
                payload["executionError"] = execution_error

            response = self.session.request(
                method="POST",
                url=url,
                json=payload,
                headers=headers,
                # NOT self.timeout. This call is fire-and-forget, so it can never
                # raise -- which means an unbounded wait here does not fail loudly,
                # it just makes every wrapped invocation slower with no signal.
                # Before 2.0.0 that was masked because the id was always None and
                # the function returned before building a URL; fixing the id makes
                # these calls real, so the timeout has to be bounded now.
                timeout=min(EXECUTION_REPORT_TIMEOUT_SECONDS, self.timeout)
            )

            # Don't raise on errors - this is fire-and-forget
            response.raise_for_status()
        except Exception:
            # Don't fail the action if reporting fails
            pass

    def _report_blocked_execution(
        self,
        verification_id: Optional[str],
        error: BaseException,
    ) -> None:
        """
        Record that an entry point refused to run a denied action (#382).

        Every entry point calls this on its blocked path, immediately before
        raising, so a denial is followed by the record that proves the action
        stopped. Before this, only `aim_verify` and its wrappers reported; a
        denial from `perform_action`, `track_action`, `require_approval` or the
        LangChain wrapper left no execution record, which is indistinguishable
        from an SDK that received the denial and ran the action anyway.

        Fire-and-forget with the bounded report timeout. Nothing here can turn
        a blocked action into an allowed one: every failure is swallowed and
        the caller raises regardless.
        """
        try:
            self.report_execution_status(
                verification_id=verification_id,
                executed=False,
                strict_mode=True,
                execution_error=f"Blocked by AIM: {error}",
            )
        except Exception:
            pass

    # Backwards compatibility alias
    def log_action_result(
        self,
        verification_id: str,
        success: bool,
        result_summary: Optional[str] = None,
        error_message: Optional[str] = None
    ):
        """
        DEPRECATED: sends nothing and records nothing, like
        log_capability_result(), whose older name it is.
        """
        warnings.warn(RESULT_REPORT_WITHDRAWN.format(method="log_action_result"),
                      DeprecationWarning, stacklevel=2)

    def request_capability(
        self,
        capability_type: str,
        reason: str,
        metadata: Optional[Dict] = None
    ) -> Dict:
        """
        Request an additional capability for the agent.

        When an agent needs a capability that wasn't granted during registration,
        it can request it through this method. The request will be sent to admins
        for approval.

        Args:
            capability_type: Type of capability being requested (e.g., "write_database", "send_bulk_email")
            reason: Business justification for the capability request (minimum 10 characters)
            metadata: Optional additional context for the request (e.g., {"target_table": "users", "scope": "read-write"})

        Returns:
            Dict containing:
            - id: str - Capability request ID
            - agent_id: str - Agent ID
            - capability_type: str - Requested capability
            - status: str - Request status ("pending", "approved", "rejected")
            - requested_at: str - ISO timestamp of request
            - metadata: dict - Optional metadata provided with the request

        Raises:
            ConfigurationError: If reason is too short or capability_type is invalid
            VerificationError: If request fails

        Example:
            result = client.request_capability(
                capability_type="write_database",
                reason="Need to update user records in the database for analytics",
                metadata={"target_table": "users", "scope": "read-write"}
            )
            print(f"Request ID: {result['id']}, Status: {result['status']}")
        """
        # Validate inputs
        if not capability_type or not isinstance(capability_type, str):
            raise ConfigurationError("capability_type must be a non-empty string")

        if not reason or len(reason) < 10:
            raise ConfigurationError("reason must be at least 10 characters")

        # Prepare request payload (using camelCase for API consistency)
        request_data = {
            "capabilityType": capability_type,
            "reason": reason
        }

        # Add metadata if provided
        if metadata:
            request_data["metadata"] = metadata

        try:
            # Make request to SDK API endpoint
            result = self._make_request(
                method="POST",
                endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/capability-requests",
                data=request_data
            )

            return result

        except VerificationError as e:
            # Handle 409 Conflict - capability request already exists
            if "409" in str(e):
                # Fetch existing capability requests and return the matching one
                try:
                    existing = self._make_request(
                        method="GET",
                        endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/capability-requests"
                    )
                    # Find the matching capability request
                    requests_list = existing.get("requests", existing) if isinstance(existing, dict) else existing
                    if isinstance(requests_list, list):
                        for req in requests_list:
                            if req.get("capabilityType") == capability_type or req.get("capability_type") == capability_type:
                                console.info(f"Capability request for '{capability_type}' already exists (status: {req.get('status', 'unknown')})")
                                return req
                    # If we can't find the specific request, return a helpful message
                    return {
                        "status": "already_exists",
                        "message": f"A capability request for '{capability_type}' already exists for this agent",
                        "capability_type": capability_type
                    }
                except Exception:
                    # If we can't fetch existing, return helpful info
                    return {
                        "status": "already_exists",
                        "message": f"A capability request for '{capability_type}' already exists for this agent",
                        "capability_type": capability_type
                    }
            raise VerificationError(f"Capability request failed: {e}")
        except Exception as e:
            raise VerificationError(f"Capability request failed: {e}")

    def register_capability(
        self,
        capability_type: str,
        description: str = "",
        risk_level: str = "medium"
    ) -> Dict:
        """
        Register a capability that this agent intends to use.

        This is different from request_capability() - it declares the agent's
        intended capabilities for visibility and tracking, rather than requesting
        admin approval for a new capability.

        Behavior depends on organization's enforcement mode:
        - MONITORING mode: Capabilities are automatically granted
        - STRICT mode: Creates a pending request requiring admin approval

        Note: Capabilities declared during initial agent registration (via the
        `capabilities` parameter in `secure()`) are ALWAYS auto-granted regardless
        of enforcement mode. This method is for adding capabilities AFTER registration.

        Args:
            capability_type: The capability to register (e.g., "weather:check", "db:read")
            description: Optional description of what this capability does
            risk_level: Risk level ("low", "medium", "high", "critical")

        Returns:
            Dict containing:
            - success: bool - Whether registration succeeded
            - capability_type: str - The registered capability
            - status: str - "granted" (monitoring), "pending" (strict), "already_exists"
            - message: str - Human-readable message
            - request_id: str - Only present if status is "pending"

        Example:
            # Register capabilities after agent startup
            result = agent.register_capability("weather:check", "Check weather data", risk_level="low")
            if result["status"] == "pending":
                print("Awaiting admin approval...")
            elif result["status"] == "granted":
                print("Capability granted!")
        """
        # Track locally to avoid duplicate registrations in same session
        if not hasattr(self, '_registered_capabilities'):
            self._registered_capabilities = set()

        if capability_type in self._registered_capabilities:
            return {
                "success": True,
                "capability_type": capability_type,
                "status": "already_registered",
                "message": f"Capability '{capability_type}' already registered in this session"
            }

        # Validate capability format
        _warn_deprecated_capability_format(capability_type)

        try:
            # Use the capability registration endpoint
            request_data = {
                "capabilityType": capability_type,
                "description": description or f"Registered capability: {capability_type}",
                "riskLevel": risk_level,
            }

            result = self._make_request(
                method="POST",
                endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/capabilities/register",
                data=request_data
            )

            # Track as registered (even if pending - we don't want duplicate requests)
            self._registered_capabilities.add(capability_type)

            status = result.get("status", "registered")
            message = result.get("message", f"Capability '{capability_type}' registered")

            # Display appropriate console output based on status
            if status == "granted":
                console.capability_registered(capability_type, risk_level)
            elif status == "pending":
                console.info(f"Capability '{capability_type}' pending admin approval (strict mode)")
            elif status == "already_exists":
                pass  # Silent - already exists

            response = {
                "success": True,
                "capability_type": capability_type,
                "status": status,
                "message": message
            }

            # Include request_id if pending
            if status == "pending" and "requestId" in result:
                response["request_id"] = result["requestId"]

            return response

        except VerificationError as e:
            error_str = str(e)
            # Handle 409 Conflict - capability already exists
            if "409" in error_str or "already" in error_str.lower():
                self._registered_capabilities.add(capability_type)
                return {
                    "success": True,
                    "capability_type": capability_type,
                    "status": "already_exists",
                    "message": f"Capability '{capability_type}' already exists"
                }
            # Handle 404 - endpoint not available (older server version)
            if "404" in error_str:
                # Silently succeed - server doesn't support capability registration
                self._registered_capabilities.add(capability_type)
                return {
                    "success": True,
                    "capability_type": capability_type,
                    "status": "not_tracked",
                    "message": "Capability registration not supported by server"
                }
            raise
        except Exception as e:
            # Don't fail the agent if registration fails - just log it
            console.warning(f"Failed to register capability '{capability_type}': {e}")
            return {
                "success": False,
                "capability_type": capability_type,
                "status": "error",
                "message": str(e)
            }

    def report_detections(
        self,
        detections: list
    ) -> Dict:
        """
        Report detected MCP servers to AIM.

        This allows agents to automatically report MCP servers they discover
        through various detection methods (SDK imports, Claude config parsing, etc.).

        Args:
            detections: List of detection events, each containing:
                - mcpServer: str - Name/identifier of the MCP server
                - detectionMethod: str - Method used to detect (sdk_import, claude_config, etc.)
                - confidence: float - Confidence score (0-100)
                - details: Dict - Optional additional details
                - sdkVersion: str - Optional SDK version
                - timestamp: str - ISO timestamp of detection

        Returns:
            Dict with keys:
                - success: bool
                - detectionsProcessed: int
                - newMCPs: List[str] - New MCP servers added
                - existingMCPs: List[str] - Previously detected MCP servers
                - message: str

        Example:
            detections = [
                {
                    "mcpServer": "@modelcontextprotocol/server-filesystem",
                    "detectionMethod": "sdk_import",
                    "confidence": 95.0,
                    "details": {
                        "packageName": "@modelcontextprotocol/server-filesystem",
                        "version": "0.1.0"
                    },
                    "sdkVersion": "aim-sdk-python@1.0.0",
                    "timestamp": "2025-10-09T12:00:00Z"
                }
            ]
            result = client.report_detections(detections)
            print(f"Processed {result['detectionsProcessed']} detections")
            print(f"New MCPs: {result['newMCPs']}")

        Raises:
            AuthenticationError: If authentication fails
            VerificationError: If request fails
        """
        try:
            result = self._make_request(
                method="POST",
                endpoint=f"/api/v1/detection/agents/{self.agent_id}/report",
                data={"detections": detections}
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Detection report failed: {e}")

    def register_mcp(
        self,
        mcp_server_id: str,
        detection_method: str = "manual",
        confidence: float = 100.0,
        metadata: Optional[Dict[str, Any]] = None
    ) -> Dict:
        """
        Register an MCP server to this agent's mcp_servers list.

        This creates a relationship between the agent and an MCP server,
        indicating that the agent communicates with this MCP server. It does
        not create the MCP server: the agent's list shows a server once one
        with this ID or name is registered in the organization.

        AIM adds to an agent's list only for a signed-in user with the member
        role or higher, so the call needs the SDK sign-in ('aim-sdk login'): a
        client that secure() created after it sends the user's token. A client
        that holds only an API key or the agent's signing keys is refused.

        Args:
            mcp_server_id: MCP server ID or name to register
            detection_method: How the MCP was detected ("manual", "auto_sdk", "auto_config", "cli")
            confidence: Detection confidence score (0-100, default: 100 for manual)
            metadata: Optional additional context about the detection

        Returns:
            Dict with keys:
                - message: str
                - talksTo: List[str] - The agent's list after the call
                - added_servers: List[str] - What this call added (empty when
                  the server was already on the list)
                - total_count: int - Length of the agent's list

        Example:
            # Register filesystem MCP server
            result = client.register_mcp(
                mcp_server_id="filesystem-mcp-server",
                detection_method="manual",
                confidence=100.0
            )
            print(f"Registered {len(result['added_servers'])} MCP server(s)")

        Raises:
            AuthenticationError: If AIM refuses the credentials sent
            VerificationError: If request fails
        """
        # PUT /api/v1/agents/{id}/mcp-servers admits a signed-in user, not an
        # API key or an agent signature, so the user's token goes with the
        # request when this client holds one.
        user_token = None
        if self.oauth_token_manager:
            try:
                user_token = self.oauth_token_manager.get_access_token()
            except Exception:
                user_token = None

        try:
            result = self._make_request(
                method="PUT",
                endpoint=f"/api/v1/agents/{self.agent_id}/mcp-servers",
                data={
                    "mcpServerIds": [mcp_server_id],
                    "detectedMethod": detection_method,
                    "confidence": confidence,
                    "metadata": metadata or {}
                },
                custom_headers={"Authorization": f"Bearer {user_token}"} if user_token else None
            )
            return result

        except AuthenticationError as e:
            reason = (
                f"{e}. AIM adds an MCP server to an agent's list only for a "
                "signed-in user with the member role or higher."
            )
            if not user_token and self.oauth_token_manager:
                reason += (
                    " This client sent no user token: its saved sign-in yielded no "
                    "token, as happens when the sign-in can no longer be refreshed. "
                    "Run 'aim-sdk login' and create the client with secure()."
                )
            elif not user_token:
                reason += (
                    " This client sent no user token: it holds an API key or the "
                    "agent's signing keys only. Run 'aim-sdk login' and create the "
                    "client with secure()."
                )
            raise AuthenticationError(reason)
        except VerificationError:
            raise
        except Exception as e:
            raise VerificationError(f"MCP registration failed: {e}")

    def attest_mcp(
        self,
        mcp_server_id: str,
        capabilities: Optional[List[str]] = None,
        connection_successful: bool = True,
        health_check_passed: bool = True,
        connection_latency_ms: float = 0.0,
        mcp_url: Optional[str] = None,
        mcp_name: Optional[str] = None
    ) -> Dict:
        """
        Attest to an MCP server's capabilities and availability.

        This creates a cryptographically signed attestation that this agent
        has verified the MCP server is operational and provides the claimed capabilities.
        Attestations from multiple agents build trust in MCP servers.

        The attestation flow:
        1. Request a challenge from the server (proof of private key possession)
        2. Sign the attestation payload including the challenge
        3. Submit the signed attestation

        Args:
            mcp_server_id: UUID of the MCP server to attest
            capabilities: List of MCP capabilities/tools verified (e.g., ["read_file", "write_file"])
            connection_successful: Whether connection to MCP server succeeded
            health_check_passed: Whether MCP server health check passed
            connection_latency_ms: Connection latency in milliseconds
            mcp_url: Optional MCP server URL (for audit trail)
            mcp_name: Optional MCP server name (for audit trail)

        Returns:
            Dict with keys:
                - success: bool
                - attestationId: str - Unique attestation ID
                - mcpConfidenceScore: float - Updated MCP confidence score
                - attestationCount: int - Total attestations for this MCP
                - message: str

        Example:
            # Attest to filesystem MCP server
            result = client.attest_mcp(
                mcp_server_id="550e8400-e29b-41d4-a716-446655440000",
                capabilities=["read_file", "write_file", "list_directory"],
                connection_successful=True,
                health_check_passed=True,
                connection_latency_ms=45
            )
            print(f"Attestation recorded: {result['attestationId']}")
            print(f"MCP confidence score: {result['mcpConfidenceScore']}%")

        Raises:
            AuthenticationError: If authentication fails or agent not verified
            VerificationError: If attestation request fails
            ConfigurationError: If signing keys not configured
        """
        if not self.signing_key:
            raise ConfigurationError(
                "attest_mcp requires Ed25519 signing keys. "
                "API key mode does not support cryptographic attestations."
            )

        try:
            # Step 1: Request a challenge for proof of private key possession
            challenge_url = f"{self.aim_url}/api/v1/mcp-servers/{mcp_server_id}/challenge?agent_id={self.agent_id}"
            challenge_response = self.session.get(challenge_url, timeout=self.timeout)

            if challenge_response.status_code == 404:
                raise VerificationError(f"MCP server {mcp_server_id} not found")
            if challenge_response.status_code == 403:
                raise AuthenticationError("Only verified agents can attest MCP servers")

            challenge_response.raise_for_status()
            challenge_data = challenge_response.json()
            challenge = challenge_data.get("challenge")

            if not challenge:
                raise VerificationError("Failed to obtain attestation challenge")

            # Step 2: Create attestation payload
            timestamp = datetime.now(timezone.utc).isoformat()

            attestation_payload = {
                "agentId": self.agent_id,
                "mcpUrl": mcp_url or "",
                "mcpName": mcp_name or "",
                "capabilitiesFound": capabilities or [],
                "connectionSuccessful": connection_successful,
                "healthCheckPassed": health_check_passed,
                "connectionLatencyMs": float(connection_latency_ms),  # Ensure float for consistent JSON serialization
                "timestamp": timestamp,
                "sdkVersion": f"aim-sdk-python@{__version__}",
                "challenge": challenge  # Include server-generated challenge
            }

            # Step 3: Create canonical JSON and sign it
            # The backend verifies by reconstructing this exact JSON
            canonical_json = json.dumps(attestation_payload, sort_keys=True, separators=(',', ':'))
            signature = self._sign_message(canonical_json)

            # Step 4: Submit the attestation
            attest_url = f"{self.aim_url}/api/v1/mcp-servers/{mcp_server_id}/attest"
            attest_request = {
                "attestation": attestation_payload,
                "signature": signature
            }

            attest_response = self.session.post(
                attest_url,
                json=attest_request,
                timeout=self.timeout
            )

            if attest_response.status_code == 403:
                error_msg = attest_response.json().get("message", "Attestation forbidden")
                raise AuthenticationError(f"Attestation denied: {error_msg}")

            attest_response.raise_for_status()
            return attest_response.json()

        except (AuthenticationError, ConfigurationError):
            raise
        except requests.exceptions.RequestException as e:
            # This method posts with `self.session` directly rather than through
            # `_make_request`, so it needs the rendering explicitly: without it
            # an unreachable AIM raised "MCP attestation failed: " followed by
            # the whole urllib3 pool chain, the one method that still did.
            raise VerificationError(
                f"MCP attestation failed: "
                f"{_request_failure_message(e, self.aim_url)}"
            )
        except Exception as e:
            raise VerificationError(f"MCP attestation failed: {e}")

    def attest_isolation(
        self,
        sandbox: str = "none",
        network: str = "none",
        filesystem: str = "none",
        process: str = "none",
        auto_detect: bool = False,
    ) -> Dict:
        """Submit an isolation attestation for this agent.

        Reports the agent's runtime isolation posture (sandbox, network,
        filesystem, process isolation) to AIM. This contributes to the
        Execution Isolation trust factor (Factor 9).

        Args:
            sandbox: Sandbox type (none, docker, vm, gvisor, firecracker, wasm, kata)
            network: Network isolation (none, firewall, namespace, vpc, airgap)
            filesystem: Filesystem isolation (none, chroot, tmpfs, readonly, overlay)
            process: Process isolation (none, pidns, seccomp, apparmor, selinux, full)
            auto_detect: If True, auto-detect isolation posture instead of using provided values

        Returns:
            Dict with attestation ID and computed isolation score
        """
        if auto_detect:
            from aim_sdk.isolation import auto_detect_isolation
            detected = auto_detect_isolation()
            sandbox = detected["sandbox"].value
            network = detected["network"].value
            filesystem = detected["filesystem"].value
            process = detected["process"].value

        # The four members SubmitIsolationAttestation binds. The request is
        # authenticated like every other SDK request (_make_request signs it
        # with the agent's key); a signature inside the body was never read.
        payload = {
            "sandbox": sandbox,
            "network": network,
            "filesystem": filesystem,
            "process": process,
        }

        result = self._make_request(
            method="POST",
            endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/isolation-attestation",
            data=payload,
        )
        return result

    def use_mcp_tool(
        self,
        server_id: str,
        tool_name: str,
        mcp_url: str = "",
        mcp_name: str = "",
        auto_attest: bool = True,
        force_attest: bool = False,
        discovery_timeout: float = 30.0
    ) -> Dict:
        """
        Record MCP tool usage with smart attestation for supply chain security.

        This is a convenience method that wraps integrations.mcp.use_mcp_tool(),
        providing smart attestation that automatically creates attestations when:
        - First use of an MCP server by this agent
        - First use of a NEW tool on a known server
        - Attestation is stale (>24 hours old)
        - Capability drift detected (tools added/removed)

        Args:
            server_id: UUID of the MCP server being used
            tool_name: Name of the tool being used (e.g., "read_file", "search")
            mcp_url: URL of the MCP server (required for attestation on first use)
            mcp_name: Name of the MCP server (required for attestation on first use)
            auto_attest: Enable smart attestation (default: True)
            force_attest: Force attestation even if cached (default: False)
            discovery_timeout: Timeout for capability discovery in seconds (default: 30.0)

        Returns:
            Dict containing connection response and attestation info

        Example:
            result = client.use_mcp_tool(
                server_id="04531081-dd02-43aa-9067-a4e656de5591",
                tool_name="read_file",
                mcp_url="npx -y @modelcontextprotocol/server-filesystem /tmp",
                mcp_name="filesystem-mcp"
            )

            if result.get("attestation"):
                print(f"Attestation: {result['attestation']['reason']}")
        """
        from aim_sdk.integrations.mcp import use_mcp_tool
        return use_mcp_tool(
            aim_client=self,
            server_id=server_id,
            tool_name=tool_name,
            mcp_url=mcp_url,
            mcp_name=mcp_name,
            auto_attest=auto_attest,
            force_attest=force_attest,
            discovery_timeout=discovery_timeout
        )

    def get_attestation_cache(self):
        """
        Get the attestation cache for this agent.

        Returns:
            AttestationCache instance for this agent

        Example:
            cache = client.get_attestation_cache()
            stats = cache.get_supply_chain_report()
            print(f"MCP servers used: {stats['mcpServerCount']}")
        """
        from aim_sdk.attestation_cache import AttestationCache
        return AttestationCache(agent_id=self.agent_id)

    def report_mcp_supply_chain(self) -> Dict:
        """
        Report MCP supply chain analytics to the AIM backend.

        This syncs local tool usage statistics to the backend for:
        - Dashboard visualization of MCP usage patterns
        - Anomaly detection (sudden spike in dangerous tool usage)
        - Compliance reporting (which agents used which tools when)

        Returns:
            Dict with keys:
                - success: bool
                - serversReported: int
                - totalInvocations: int
                - message: str

        Example:
            result = client.report_mcp_supply_chain()
            print(f"Reported {result['serversReported']} MCP servers")
        """
        try:
            from aim_sdk.attestation_cache import AttestationCache

            cache = AttestationCache(agent_id=self.agent_id)
            report = cache.get_supply_chain_report()

            # Transform report for backend
            payload = {
                "agentId": self.agent_id,
                "mcpServers": {},
                "reportedAt": report["generatedAt"]
            }

            # Get full cache data for detailed reporting
            full_stats = cache.get_all_stats()
            servers_data = full_stats.get("mcpServers", {})

            for server_id, server_stats in servers_data.items():
                payload["mcpServers"][server_id] = {
                    "toolUsage": server_stats.get("toolsUsed", {}),
                    "lastAttestedAt": server_stats.get("lastAttestedAt"),
                    "capabilitiesAttested": server_stats.get("capabilitiesAttested", []),
                    "confidenceScore": server_stats.get("confidenceScore"),
                    "firstSeenAt": server_stats.get("firstSeenAt")
                }

            # Submit to backend
            self._make_request(
                method="POST",
                endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/mcp-usage-report",
                data=payload
            )

            return {
                "success": True,
                "serversReported": len(payload["mcpServers"]),
                "totalInvocations": report["totalToolInvocations"],
                "message": f"Reported {len(payload['mcpServers'])} MCP servers with {report['totalToolInvocations']} tool invocations"
            }

        except Exception as e:
            console.warning(f"Failed to report MCP supply chain: {e}")
            return {
                "success": False,
                "serversReported": 0,
                "totalInvocations": 0,
                "error": str(e)
            }

    def get_mcp_supply_chain_report(self) -> Dict:
        """
        Generate a local MCP supply chain analytics report.

        Returns a comprehensive view of MCP usage patterns for this agent,
        including attestation status, tool usage counts, and top tools.

        Returns:
            Dict with supply chain analytics:
                - agentId: str
                - mcpServerCount: int
                - totalToolsUsed: int
                - totalToolInvocations: int
                - servers: dict of server stats
                - generatedAt: str

        Example:
            report = client.get_mcp_supply_chain_report()
            for server_id, stats in report["servers"].items():
                print(f"{server_id}: {stats['invocationCount']} invocations")
                for tool, count in stats["topTools"]:
                    print(f"  {tool}: {count}")
        """
        from aim_sdk.attestation_cache import AttestationCache
        cache = AttestationCache(agent_id=self.agent_id)
        return cache.get_supply_chain_report()

    # The outcomes POST /sdk-api/agents/:id/capabilities/register answers with.
    # "already_exists" (409) is a capability the agent already holds; "pending"
    # (202, or 409 on a repeat) is a strict-mode request awaiting approval.
    _CAPABILITY_REGISTRATION_OUTCOMES = ("granted", "already_exists", "pending")

    def report_capabilities(
        self,
        capabilities: List[str],
        scope: Optional[Dict[str, Any]] = None
    ) -> Dict:
        """
        Report agent capabilities to AIM (API key mode).

        Each distinct capability is registered once, one at a time and in the
        order it first appears, through the registration route that follows the
        organization's enforcement mode: in monitoring mode a capability is
        granted, in strict mode it stays pending until an administrator
        approves it.

        Args:
            capabilities: List of capability types to report
            scope: Deprecated and ignored. The registration route takes no
                scope; passing one emits a DeprecationWarning.

        Returns:
            Dict with keys:
                - granted: int - Capabilities the agent holds: granted now or
                  already held ("already_exists")
                - pending: int - Capabilities awaiting approval (strict mode)
                - total: int - Distinct capabilities reported
                - results: list - One dict per distinct capability, in order,
                  with ``capability_type``, ``status`` ("granted",
                  "already_exists" or "pending"), ``message`` and, for a newly
                  created pending request, ``request_id``

        Example:
            result = client.report_capabilities([
                "network:access",
                "api:call",
                "file:read"
            ])
            print(f"Granted {result['granted']}/{result['total']}, "
                  f"{result['pending']} awaiting approval")

        Raises:
            ConfigurationError: If the client is not in API key mode, or an
                entry is not a non-empty string (nothing is sent)
            AuthenticationError: If authentication fails
            VerificationError: If AIM refuses or fails a registration, or
                answers without a known outcome. Capabilities after the one
                that failed are not sent.
        """
        if not self.api_key:
            raise ConfigurationError("report_capabilities requires API key authentication mode")

        if scope is not None:
            warnings.warn(
                "The 'scope' parameter of report_capabilities() is deprecated and is "
                "ignored: capability registration does not take a scope.",
                DeprecationWarning,
                stacklevel=2
            )

        distinct: List[str] = []
        for capability_type in capabilities:
            if not isinstance(capability_type, str) or not capability_type:
                raise ConfigurationError(
                    f"report_capabilities takes capability types as non-empty strings, got {capability_type!r}"
                )
            if capability_type not in distinct:
                distinct.append(capability_type)

        results = []
        for capability_type in distinct:
            answer = self._make_request(
                method="POST",
                endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/capabilities/register",
                data={"capabilityType": capability_type},
                accept_status=(409,),
            )
            status = answer.get("status") if isinstance(answer, dict) else None
            if status not in self._CAPABILITY_REGISTRATION_OUTCOMES:
                raise VerificationError(
                    f"AIM answered the registration of capability '{capability_type}' "
                    f"without a known outcome (status {status!r})"
                )
            outcome = {
                "capability_type": capability_type,
                "status": status,
                "message": answer.get("message", ""),
            }
            if status == "pending" and answer.get("requestId"):
                outcome["request_id"] = answer["requestId"]
            results.append(outcome)

        return {
            "granted": sum(1 for r in results if r["status"] in ("granted", "already_exists")),
            "pending": sum(1 for r in results if r["status"] == "pending"),
            "total": len(distinct),
            "results": results,
        }

    def report_sdk_integration(
        self,
        sdk_version: Optional[str] = None,
        platform: str = "python",
        capabilities: Optional[List[str]] = None
    ) -> Dict:
        """
        Report SDK integration status to AIM dashboard.

        This updates the Detection tab to show that the AIM SDK is installed
        and integrated with the agent, enabling auto-detection features.

        Args:
            sdk_version: SDK version string (e.g., "aim-sdk-python@1.0.0").
                Defaults to the installed package version, resolved by the same
                function ``MCPDetector`` uses -- so the one caller who has no
                opinion about the version cannot report a stale one.
            platform: Platform/language (e.g., "python", "javascript", "go")
            capabilities: Optional list of SDK capabilities enabled

        Returns:
            Dict with keys:
                - success: bool
                - detectionsProcessed: int
                - message: str

        Example:
            # Report SDK integration with the installed version
            result = client.report_sdk_integration(
                capabilities=["auto_detect_mcps", "capability_detection"]
            )
            print(f"SDK integration reported: {result['message']}")

        Raises:
            AuthenticationError: If authentication fails
            VerificationError: If request fails
        """
        if sdk_version is None:
            # Lazy import: aim_sdk.detection is imported by the package after
            # this module, so a module-scope import would be a cycle.
            from .detection import _default_sdk_version

            sdk_version = _default_sdk_version()

        try:
            # Create SDK integration detection event
            detection_event = {
                "mcpServer": "aim-sdk-integration",
                "detectionMethod": "sdk_integration",
                "confidence": 100.0,
                "details": {
                    "platform": platform,
                    "capabilities": capabilities or [],
                    "integrated": True
                },
                "sdkVersion": sdk_version,
                "timestamp": datetime.now(timezone.utc).isoformat()
            }

            result = self._make_request(
                method="POST",
                endpoint=f"/api/v1/sdk-api/agents/{self.agent_id}/detection/report",
                data={"detections": [detection_event]}
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"SDK integration report failed: {e}")

    # ==========================================================================
    # Agent Management Methods
    # These methods allow authenticated users to manage agents programmatically
    # Consistent with Generic SDK feature set
    # ==========================================================================

    def create_new_agent(
        self,
        name: str,
        display_name: Optional[str] = None,
        description: Optional[str] = None,
        agent_type: str = "ai_agent",
        version: Optional[str] = None,
        repository_url: Optional[str] = None,
        documentation_url: Optional[str] = None,
        capabilities: Optional[List[str]] = None,
        mcp_servers: Optional[List[str]] = None,
        # Backward compatibility alias
        talks_to: Optional[List[str]] = None  # DEPRECATED: Use mcp_servers instead
    ) -> Dict:
        """
        Create/register a new agent through an authenticated client.

        This method allows an authenticated user (via OAuth or API key) to create
        a new agent programmatically. The agent will be associated with the user's
        organization.

        This is the "Generic SDK" way to register agents - use this when you need
        to create agents on behalf of others or automate agent provisioning.

        Args:
            name: Unique name/identifier for the agent (required)
            display_name: Human-readable display name (defaults to name)
            description: Agent description (defaults to auto-generated)
            agent_type: Type of agent. Use AgentType constants for type safety.
                Valid types include:
                - LLM Providers: "claude", "gpt", "gemini", "llama", "mistral", "cohere"
                - Frameworks: "langchain", "llamaindex", "autogen", "crewai",
                  "langgraph", "haystack", "semantic_kernel"
                - Copilots: "copilot", "assistant", "chatbot"
                - Autonomous: "autogpt", "babyagi"
                - Generic: "custom", "ai_agent" (legacy)
                Default: "ai_agent"
            version: Agent version (e.g., "1.0.0")
            repository_url: GitHub/GitLab repository URL
            documentation_url: Documentation URL
            capabilities: List of capabilities the agent has
            mcp_servers: List of MCP server names the agent communicates with

        Returns:
            Dict containing the newly created agent details:
            - id: str - Agent ID (UUID)
            - name: str - Agent name
            - display_name: str - Display name
            - description: str - Description
            - agent_type: str - Agent type
            - status: str - Verification status
            - trust_score: float - Initial trust score
            - public_key: str - Agent's public key (for verification)
            - private_key: str - Agent's private key (STORE SECURELY!)
            - organization_id: str - Organization ID
            - created_at: str - ISO timestamp

        Example:
            # Using OAuth credentials (SDK download mode)
            from aim_sdk import AgentType
            client = AIMClient(agent_id="admin-agent", aim_url="https://aim.example.com", ...)

            # Create a LangChain agent
            new_agent = client.create_new_agent(
                name="my-langchain-agent",
                display_name="My LangChain Agent",
                description="An agent for processing data",
                agent_type=AgentType.LANGCHAIN,
                capabilities=["db:read", "file:write"]
            )

            # SECURITY: Never print private keys - they're saved to secure file storage
            # Credentials are stored in ~/.aim/agents/{name}.json with 0600 permissions
            print(f"[OK] Created agent: {new_agent['id']}")
            print(f"Credentials saved to: ~/.aim/agents/{name}.json")

        Raises:
            ConfigurationError: If name is missing or invalid
            AuthenticationError: If authentication fails
            VerificationError: If agent creation fails
        """
        # Validate required parameters
        if not name or not isinstance(name, str):
            raise ConfigurationError("name is required and must be a non-empty string")

        # Generate Ed25519 keypair for the new agent
        from nacl.signing import SigningKey

        signing_key = SigningKey.generate()
        private_key_bytes = bytes(signing_key)  # 32-byte seed
        public_key_bytes = signing_key.verify_key.encode()  # 32-byte public key

        # For Go compatibility, create 64-byte private key (seed + public key)
        private_key_full = private_key_bytes + public_key_bytes
        private_key_b64 = base64.b64encode(private_key_full).decode('utf-8')
        public_key_b64 = base64.b64encode(public_key_bytes).decode('utf-8')

        # Handle backward compatibility: merge talks_to into mcp_servers
        if talks_to is not None:
            import warnings
            warnings.warn(
                "The 'talks_to' parameter is deprecated. Use 'mcp_servers' instead.",
                DeprecationWarning,
                stacklevel=2
            )
            if mcp_servers is None:
                mcp_servers = talks_to
            else:
                # Merge both, preferring mcp_servers but adding any unique from talks_to
                mcp_servers = list(set(mcp_servers + talks_to))

        # Prepare registration payload
        registration_data = {
            "name": name,
            "displayName": display_name or name,
            "description": description or f"Agent {name} created via AIM SDK",
            "agentType": agent_type,
            "publicKey": public_key_b64
        }

        if version:
            registration_data["version"] = version
        if repository_url:
            registration_data["repositoryUrl"] = repository_url
        if documentation_url:
            registration_data["documentationUrl"] = documentation_url
        if capabilities:
            registration_data["capabilities"] = capabilities
        if mcp_servers:
            registration_data["talksTo"] = mcp_servers  # Backend still uses talksTo

        try:
            # The proof that this process holds the new key, when the server
            # offers the challenge route. One attempt each, with no retry: a
            # registration without a proof is the registration of before. The
            # proof sets the timeout and that no redirect is followed.
            def ask_for_proof(method: str, path: str, timeout: float, allow_redirects: bool) -> Any:
                # Each route is written out, as every other call of this client is.
                answer = None
                if path == REGISTRATION_CHALLENGE_PATH:
                    answer = self._make_request(
                        method="POST",
                        endpoint="/api/v1/agents/registration-challenges",
                        retry_count=self.max_retries,
                        allow_redirects=allow_redirects,
                        timeout=timeout
                    )
                elif path == CALLER_ORGANIZATION_PATH:
                    answer = self._make_request(
                        method="GET",
                        endpoint="/api/v1/a2a/security/settings",
                        retry_count=self.max_retries,
                        allow_redirects=allow_redirects,
                        timeout=timeout
                    )
                return answer

            proof = possession_proof(signing_key, public_key_b64, ask_for_proof)
            if proof:
                registration_data["possessionProof"] = proof

            # Use authenticated endpoint
            result = self._make_request(
                method="POST",
                endpoint="/api/v1/agents",
                data=registration_data
            )

            # Add the private key to the result (backend doesn't store it)
            if result:
                result["private_key"] = private_key_b64
                
                # CRITICAL: Use the backend's public key (what's in database), not what we generated
                # The backend's public key is the source of truth since it's stored in the database
                backend_pub_key = result.get('public_key') or result.get('publicKey')
                if backend_pub_key:
                    result["public_key"] = backend_pub_key
                else:
                    # Fallback: use generated key if backend didn't return one
                    result["public_key"] = public_key_b64

                # Normalize agent_id field
                if "id" in result and "agent_id" not in result:
                    result["agent_id"] = result["id"]

            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Agent creation failed: {e}")

    def list_agents(
        self,
        limit: int = 50,
        offset: int = 0,
        status: Optional[str] = None,
        agent_type: Optional[str] = None
    ) -> Dict:
        """
        List agents in the user's organization.

        Args:
            limit: Maximum number of agents to return (default: 50, max: 100)
            offset: Pagination offset (default: 0)
            status: Keep the agents with exactly this status ("pending",
                "verified", "suspended" or "revoked")
            agent_type: Keep the agents of exactly this type (for example
                "ai_agent", "langchain" or "custom")

            The server applies both filters. A value no agent holds returns
            no agent. A server that predates the filters ignores them and
            returns the unfiltered list.

        Returns:
            Dict containing:
            - agents: List[Dict] - List of agent objects
            - total: int - Number of agents that pass the filters, on every
              page; with no filter, the organization's agents
            - limit: int - Items per page
            - offset: int - Current offset

        Example:
            result = client.list_agents(limit=10, status="verified")
            for agent in result["agents"]:
                print(f"{agent['name']}: {agent['status']} (trust: {agent['trustScore']})")

        Raises:
            AuthenticationError: If authentication fails
            VerificationError: If request fails
        """
        # Build query params. urlencode writes each value as one value: a
        # status holding "&" or "=" stays a status and adds no parameter.
        params = [("limit", min(limit, 100)), ("offset", offset)]
        if status:
            params.append(("status", status))
        if agent_type:
            params.append(("agent_type", agent_type))

        query_string = urlencode(params)

        try:
            result = self._make_request(
                method="GET",
                endpoint=f"/api/v1/agents?{query_string}"
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to list agents: {e}")

    def get_agent_details(
        self,
        agent_id: Optional[str] = None
    ) -> Dict:
        """
        Get details of a specific agent.

        Args:
            agent_id: Agent ID to fetch (defaults to current agent)

        Returns:
            Dict containing full agent details:
            - id: str - Agent ID
            - name: str - Agent name
            - display_name: str - Display name
            - description: str - Description
            - agent_type: str - Agent type
            - status: str - Verification status
            - trust_score: float - Current trust score
            - capabilities: List[str] - Granted capabilities
            - mcp_servers: List[str] - MCP servers the agent communicates with
            - organization_id: str - Organization ID
            - created_at: str - ISO timestamp
            - updated_at: str - ISO timestamp

        Example:
            # Get current agent details
            my_agent = client.get_agent_details()
            print(f"Trust Score: {my_agent['trust_score']}")

            # Get another agent's details
            other_agent = client.get_agent_details("uuid-of-other-agent")

        Raises:
            AuthenticationError: If authentication fails
            VerificationError: If request fails
        """
        target_agent_id = agent_id or self.agent_id

        try:
            result = self._make_request(
                method="GET",
                endpoint=f"/api/v1/agents/{target_agent_id}"
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to get agent details: {e}")

    def get_trust_score(
        self,
        agent_id: Optional[str] = None
    ) -> Dict:
        """
        Get an agent's current trust score.

        Calls GET /api/v1/agents/{id}/trust-score. When the server holds no
        stored score for the agent, it calculates one for this response.

        Args:
            agent_id: Agent ID to query (defaults to current agent)

        Returns:
            Dict containing:
            - agentId: str
            - agentName: str
            - score: float - 0.0 to 1.0
            - factors: Dict[str, float] - each 0.0 to 1.0: verificationStatus,
              uptime, successRate, securityAlerts, compliance, age,
              driftDetection, userFeedback, executionIsolation
            - calculatedAt: str - ISO timestamp
            - excludedFactors: List[str] - present when one or more factors
              had no data; their values in factors are placeholders, not
              measurements, and count in score only through its cap

        Example:
            result = client.get_trust_score()
            print(f"Trust score: {result['score']:.2f}")

        Raises:
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If request fails
        """
        target_agent_id = agent_id or self.agent_id

        try:
            return self._make_request(
                method="GET",
                endpoint=f"/api/v1/agents/{target_agent_id}/trust-score"
            )

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to get trust score: {e}")

    def get_trust_score_history(
        self,
        agent_id: Optional[str] = None,
        limit: Optional[int] = None
    ) -> Dict:
        """
        Get an agent's recorded trust score changes, newest first.

        Calls GET /api/v1/agents/{id}/trust-score/history.

        Args:
            agent_id: Agent ID to query (defaults to current agent)
            limit: Number of entries to return, a positive integer. When
                omitted the server returns up to 30.

        Returns:
            Dict containing:
            - agentId: str
            - agentName: str
            - history: List of entries, each with trustScore (0.0 to 1.0),
              previousScore (absent when none was recorded), reason, timestamp
              and changedBy (absent for automated changes)
            - total: int - number of entries returned

        Example:
            result = client.get_trust_score_history(limit=10)
            for entry in result["history"]:
                print(entry["timestamp"], entry["trustScore"], entry["reason"])

        Raises:
            ConfigurationError: If limit is not a positive integer
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If request fails
        """
        if limit is not None and (
            isinstance(limit, bool) or not isinstance(limit, int) or limit < 1
        ):
            raise ConfigurationError(
                f"limit must be a positive integer -- got {limit!r}"
            )

        target_agent_id = agent_id or self.agent_id
        endpoint = f"/api/v1/agents/{target_agent_id}/trust-score/history"
        if limit is not None:
            endpoint += f"?limit={limit}"

        try:
            return self._make_request(method="GET", endpoint=endpoint)

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to get trust score history: {e}")

    def get_audit_logs(
        self,
        agent_id: Optional[str] = None,
        limit: Optional[int] = None,
        offset: Optional[int] = None
    ) -> Dict:
        """
        Get an agent's audit log: the audit records whose resource is the
        agent, such as its creation, updates, verification and suspension.

        Calls GET /api/v1/agents/{id}/audit-logs. A client that signs its
        requests reads its own agent's log only: the server answers another
        agent's ID with 403.

        Args:
            agent_id: Agent ID to query (defaults to current agent)
            limit: Number of records to return, a positive integer. When
                omitted the server returns up to 50; it returns at most 100.
            offset: Number of records to skip, a non-negative integer. When
                omitted the server skips none.

        Returns:
            Dict containing:
            - agentId: str
            - agentName: str
            - logs: List of records, each with id, action, resourceType,
              resourceId, timestamp and actorType ("user", "agent" or
              "system")
            - total: int - number of the agent's records
            - limit: int - the limit the server applied
            - offset: int

        Example:
            result = client.get_audit_logs(limit=20)
            for record in result["logs"]:
                print(record["timestamp"], record["action"], record["actorType"])

        Raises:
            ConfigurationError: If limit is not a positive integer or offset is
                not a non-negative integer
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If request fails
        """
        if limit is not None and (
            isinstance(limit, bool) or not isinstance(limit, int) or limit < 1
        ):
            raise ConfigurationError(
                f"limit must be a positive integer -- got {limit!r}"
            )
        if offset is not None and (
            isinstance(offset, bool) or not isinstance(offset, int) or offset < 0
        ):
            raise ConfigurationError(
                f"offset must be a non-negative integer -- got {offset!r}"
            )

        target_agent_id = agent_id or self.agent_id
        endpoint = f"/api/v1/agents/{target_agent_id}/audit-logs"
        query = [
            f"{name}={value}"
            for name, value in (("limit", limit), ("offset", offset))
            if value is not None
        ]
        if query:
            endpoint += "?" + "&".join(query)

        try:
            return self._make_request(method="GET", endpoint=endpoint)

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to get audit logs: {e}")

    def get_user_feedback(
        self,
        agent_id: Optional[str] = None
    ) -> Dict:
        """
        Get a summary of the 1-5 ratings users have given an agent. The trust
        score's user feedback factor is calculated from its total,
        positiveCount and negativeCount.

        Calls GET /api/v1/agents/{id}/feedback. The answer carries no rating's
        comment and not the user who left it. A client that signs its requests
        reads its own agent's summary only: the server answers another agent's
        ID with 403.

        Args:
            agent_id: Agent ID to query (defaults to current agent)

        Returns:
            Dict containing:
            - agentId: str
            - agentName: str
            - total: int - number of ratings
            - positiveCount: int - ratings of 4 or 5
            - neutralCount: int - ratings of 3
            - negativeCount: int - ratings of 1 or 2
            - averageRating: float - the mean rating, or None when the agent
              has no ratings

        Example:
            summary = client.get_user_feedback()
            print(f"{summary['total']} ratings, average {summary['averageRating']}")

        Raises:
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If request fails
        """
        target_agent_id = agent_id or self.agent_id

        try:
            return self._make_request(
                method="GET",
                endpoint=f"/api/v1/agents/{target_agent_id}/feedback"
            )

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to get user feedback: {e}")

    def update_agent(
        self,
        agent_id: Optional[str] = None,
        display_name: Optional[str] = None,
        description: Optional[str] = None,
        version: Optional[str] = None,
        repository_url: Optional[str] = None,
        documentation_url: Optional[str] = None
    ) -> Dict:
        """
        Update an agent's details.

        Args:
            agent_id: Agent ID to update (defaults to current agent)
            display_name: New display name
            description: New description
            version: New version
            repository_url: New repository URL
            documentation_url: New documentation URL

        Returns:
            Dict containing updated agent details

        Example:
            # Update current agent
            updated = client.update_agent(
                display_name="My Updated Agent",
                version="2.0.0"
            )

        Raises:
            ConfigurationError: If no updates provided
            AuthenticationError: If authentication fails
            VerificationError: If request fails
        """
        target_agent_id = agent_id or self.agent_id

        # Build update payload
        update_data = {}
        if display_name is not None:
            update_data["display_name"] = display_name
        if description is not None:
            update_data["description"] = description
        if version is not None:
            update_data["version"] = version
        if repository_url is not None:
            update_data["repository_url"] = repository_url
        if documentation_url is not None:
            update_data["documentation_url"] = documentation_url

        if not update_data:
            raise ConfigurationError("At least one field must be provided for update")

        try:
            result = self._make_request(
                method="PUT",
                endpoint=f"/api/v1/agents/{target_agent_id}",
                data=update_data
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to update agent: {e}")

    def delete_agent(
        self,
        agent_id: str
    ) -> Dict:
        """
        Delete/deactivate an agent (soft delete).

        WARNING: This action cannot be easily undone. The agent will be marked
        as deleted and will no longer be able to authenticate or perform actions.

        Args:
            agent_id: Agent ID to delete (required, cannot delete current agent)

        Returns:
            Dict containing:
            - success: bool
            - message: str

        Example:
            result = client.delete_agent("uuid-of-agent-to-delete")
            print(result["message"])

        Raises:
            ConfigurationError: If trying to delete current agent
            AuthenticationError: If authentication fails
            VerificationError: If request fails
        """
        if agent_id == self.agent_id:
            raise ConfigurationError("Cannot delete the currently authenticated agent")

        try:
            result = self._make_request(
                method="DELETE",
                endpoint=f"/api/v1/agents/{agent_id}"
            )
            return result or {"success": True, "message": "Agent deleted successfully"}

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to delete agent: {e}")

    def perform_action(
        self,
        capability: str = None,
        resource: Optional[str] = None,
        context: Optional[Dict[str, Any]] = None,
        timeout_seconds: int = 300,
        jit_access: bool = False,
        risk_level: str = None,
        auto_register: bool = True,
        grant: Optional[str] = None,
        declared_purpose: Optional[str] = None,
        purpose_ref: Optional[str] = None,
    ):
        """
        Decorator for automatic capability verification and action tracking.

        ``declared_purpose`` is this agent's own statement of the task the
        decorated call serves (free text, at most 280 characters), and
        ``purpose_ref`` an optional reference to the task or credential it came
        from. AIM does not verify the statement and makes no decision from it; a
        deployment that stores declared purposes keeps it beside the decision.
        Left out, the request is the one it always was.

        This decorator wraps a function to automatically:
        1. Auto-register the capability if not already registered (configurable)
        2. Request capability verification from AIM before execution
        3. Wait for approval (if jit_access=True, waits for admin approval)
        4. Execute the function if approved
        5. Log the result back to AIM

        Args:
            capability: Capability being used (e.g., "file:read", "db:query").
                       If not provided, uses the function name.
            resource: Resource being accessed (optional)
            context: Additional context (optional)
            timeout_seconds: Max time to wait for approval (default: 5 minutes)
            jit_access: If True, requires real-time admin approval for sensitive operations
            risk_level: Risk level ("low", "medium", "high", "critical"). If not provided,
                       auto-detects based on capability name.
            auto_register: If True (default), automatically registers capability on first use
            grant: Optional AAP grant reference (e.g. "grant://orders-db"). When set, a
                   GrantSession bound to the Secretless broker is made available to the
                   wrapped function — injected as a ``grant`` keyword argument if the
                   function declares one, and always via ``aim_sdk.current_grant()``. The
                   agent references the grant; the broker resolves it and returns only the
                   operation result. No credential or backend identifier enters the agent
                   process (Agent Authorization Protocol §4).
                   PROVISIONAL / EXPERIMENTAL: AAP is at spec 0.4.0-draft; this argument and the
                   broker wire format may change in a future minor release. Opt-in only —
                   omitting ``grant`` leaves behavior unchanged.

        Example - AAP grant (no secret ever reaches the agent):
            @agent.perform_action(capability="orders:read", grant="grant://orders-db")
            def recent_orders(customer_id, grant):
                return grant.request("GET", "/orders", query={"customer": customer_id})

        Example - Simple usage (uses function name as capability):
            @agent.perform_action()  # auto-detects risk level
            def search_flights(destination):
                return api.search(destination)

        Example - Explicit capability:
            @agent.perform_action(capability="db:read", resource="users_table")
            def get_users():
                return database.query("SELECT * FROM users")

        Example - JIT Access (waits for admin approval):
            @agent.perform_action(capability="payment:refund", jit_access=True, risk_level="critical")
            def process_refund(order_id: str, amount: float):
                '''Waits for AIM approval before executing'''
                return stripe.refund(order_id, amount)

        Risk Levels:
            - "low": Read operations, safe actions (auto-approved)
            - "medium": Write operations, data modification
            - "high": Sensitive operations (may require approval)
            - "critical": Destructive operations (requires approval)

        Raises:
            ActionDeniedError: If AIM denies the capability
            VerificationError: If verification fails or times out
        """
        def decorator(func: Callable) -> Callable:
            # Use function name as capability if not provided
            cap = capability or func.__name__

            # Auto-detect risk level if not explicitly provided
            detected_risk = risk_level if risk_level else detect_risk_level(cap)

            @functools.wraps(func)
            def wrapper(*args, **kwargs):
                # Warn if using deprecated capability format (snake_case instead of namespace:action)
                _warn_deprecated_capability_format(cap)

                # Auto-register capability on first use (if enabled)
                if auto_register:
                    try:
                        registration = self.register_capability(
                            capability_type=cap,
                            description=f"Auto-registered by @perform_action decorator for {func.__name__}",
                            risk_level=detected_risk
                        )
                    except Exception as e:
                        # Don't fail the action if registration fails - just log it
                        console.warning(f"Auto-registration of '{cap}' failed: {e}")
                    else:
                        # register_capability already spoke for every status it
                        # resolves itself (granted prints, pending informs, a
                        # swallowed rejection warns). Announce only the plain
                        # "registered" success it stays silent on: a 404's
                        # not_tracked and a 401's error dict return without
                        # raising, and announcing those claimed a registration
                        # the server had just rejected.
                        if (
                            isinstance(registration, dict)
                            and registration.get("success")
                            and registration.get("status") == "registered"
                        ):
                            console.capability_registered(cap, detected_risk)

                # Build context with JIT access info
                merged_context = context.copy() if context else {}
                if jit_access:
                    merged_context["jit_access"] = True
                    merged_context["risk_level"] = detected_risk
                    merged_context["function"] = func.__name__
                    merged_context["module"] = func.__module__
                    console.jit_waiting(cap, detected_risk, timeout_seconds,
                                        dashboard_url=dashboard_url_for(self.aim_url) + JIT_APPROVALS_PAGE)

                # Request capability verification and apply the one enforcement
                # rule. Before 2.0.0 this read no decision at all -- it never
                # inspected `verified` -- so it executed the wrapped function on a
                # 404, a 429, a 5xx and every network failure, contradicting its
                # own docstring above. It blocked a denial only by the accident of
                # an exception propagating.
                verdict, decision = self._verify_and_enforce(
                    capability=cap,
                    resource=resource,
                    context=merged_context,
                    timeout_seconds=timeout_seconds,
                    what=f"'{cap}'",
                    declared_purpose=declared_purpose,
                    purpose_ref=purpose_ref,
                )
                if verdict.blocked:
                    self._report_blocked_execution(decision.verification_id, verdict.error)
                    raise verdict.error
                if decision.outcome is not Outcome.ALLOW:
                    # Running without a completed verification: record it.
                    self._log_unverified_execution(cap, resource, decision)

                # AAP: when a grant reference is set, bind a GrantSession to the broker and
                # make it available to the function. The agent references the grant; the
                # broker resolves it and returns only the operation result. No credential or
                # backend identifier ever enters this process.
                call_kwargs = kwargs
                grant_token = None
                if grant is not None:
                    from .grant_client import GrantSession, BrokerClient, _current_grant
                    broker = getattr(self, "_grant_broker", None) or BrokerClient()
                    atx = getattr(self, "atx", None) or {}
                    session = GrantSession(
                        broker=broker, grant=grant, agent_id=self.agent_id, atx=atx
                    )
                    grant_token = _current_grant.set(session)
                    if _func_accepts_param(func, "grant") and "grant" not in kwargs:
                        call_kwargs = {**kwargs, "grant": session}

                # Execute the function. No result is posted afterwards: the
                # server refuses every request to the result route.
                try:
                    return func(*args, **call_kwargs)
                finally:
                    if grant_token is not None:
                        from .grant_client import _current_grant
                        _current_grant.reset(grant_token)

            return wrapper
        return decorator

    def track_action(
        self,
        risk_level: str = "low",
        action_name: Optional[str] = None,
        resource: Optional[str] = None
    ):
        """
        DEPRECATED: Use @agent.perform_action() instead.

        This method is deprecated and will be removed in a future version.
        Use perform_action() which provides the same functionality plus JIT access support.

        Migration:
            # Old (deprecated):
            @agent.track_action(risk_level="medium")
            def my_function(): pass

            # New (recommended):
            @agent.perform_action(capability="my_function", risk_level="medium")
            def my_function(): pass
        """
        import warnings
        warnings.warn(
            "track_action() is deprecated. Use perform_action() instead. "
            "Example: @agent.perform_action(capability='action_name', risk_level='medium')",
            DeprecationWarning,
            stacklevel=2
        )
        def decorator(func: Callable) -> Callable:
            @functools.wraps(func)
            def wrapper(*args, **kwargs):
                # Use function name if action_name not provided
                action = action_name or func.__name__

                # Warn if using deprecated capability format (snake_case instead of namespace:action)
                _warn_deprecated_capability_format(action)

                # Build context with risk level
                context = {
                    "risk_level": risk_level,
                    "function_name": func.__name__,
                    "module": func.__module__
                }

                # Add args/kwargs to context (for audit trail)
                if args:
                    context["args"] = str(args)
                if kwargs:
                    context["kwargs"] = str(kwargs)

                # Request capability verification and apply the one enforcement
                # rule. Before 2.0.0 this returned a sentinel dict instead of the
                # wrapped function's value on every non-allow path, so a caller
                # that ignored the return proceeded exactly as if the work had
                # happened. It now raises, like every other entry point.
                verdict, decision = self._verify_and_enforce(
                    capability=action,
                    resource=resource,
                    context=context,
                    timeout_seconds=300,
                    what=f"'{action}'",
                )
                if verdict.blocked:
                    self._report_blocked_execution(decision.verification_id, verdict.error)
                    raise verdict.error
                if decision.outcome is not Outcome.ALLOW:
                    # Running without a completed verification: record it.
                    self._log_unverified_execution(action, resource, decision)

                try:
                    # Execute the function. No result is posted afterwards:
                    # the server refuses every request to the result route.
                    return func(*args, **kwargs)

                except Exception as e:
                    # Return error result instead of raising
                    console.error(f"Error executing capability '{action}': {type(e).__name__}: {str(e)}")
                    return {
                        "error": True,
                        "error_type": type(e).__name__,
                        "error_message": str(e),
                        "capability": action,
                        "status": "execution_failed"
                    }

            return wrapper
        return decorator

    def require_approval(
        self,
        risk_level: str = "high",
        action_name: Optional[str] = None,
        resource: Optional[str] = None,
        timeout_seconds: int = 3600
    ):
        """
        Decorator for actions that run only after a person approved them.

        The wrapped function runs only when AIM answered that the call is
        approved by a person: at once, by a grant that names who gave it, or
        after a pending request that an administrator approved within
        ``timeout_seconds``. In every other case the function does not run and
        the call raises: ``ActionDeniedError`` when the call was denied or the
        organisation is in monitoring mode, ``VerificationUnavailableError``
        when the wait ended with no decision, the server could not be reached
        or its answer was not understood. In monitoring mode no person decides
        a call, so this decorator runs nothing there; set the organisation to
        strict mode to have an administrator decide. No environment variable
        and no setting of the SDK changes this.

        Args:
            risk_level: Risk level ("high" or "critical")
            action_name: Custom action name (default: function name)
            resource: Resource being accessed (optional)
            timeout_seconds: Max time to wait for approval (default: 1 hour)

        Example:
            @agent.require_approval(risk_level="critical")
            def delete_all_users():
                database.execute("DELETE FROM users")

            # In strict mode the call waits here while the request is pending.
            # An administrator approves or denies it in the dashboard.
            # The function runs only after an approval; otherwise this raises.
            delete_all_users()

        Risk Levels:
            - "high": Sensitive operations requiring review
            - "critical": Destructive operations requiring urgent approval

        Raises:
            ActionDeniedError: the call was denied, or the organisation is in
                monitoring mode
            VerificationUnavailableError: no decision was obtained
            AuthenticationError: the agent's credentials were rejected
        """
        # Validate risk level
        if risk_level not in ["high", "critical"]:
            raise ValueError(
                f"require_approval() only supports 'high' or 'critical' risk levels, "
                f"got: {risk_level}. Use perform_action() for lower risk levels."
            )

        def decorator(func: Callable) -> Callable:
            @functools.wraps(func)
            def wrapper(*args, **kwargs):
                # Use function name if action_name not provided
                action = action_name or func.__name__

                # `jit_access` as the JSON boolean true is the one member the
                # server reads to mark a call as needing a person's approval.
                context = {
                    "jit_access": True,
                    "risk_level": risk_level,
                    "function_name": func.__name__,
                    "module": func.__module__,
                }

                # Add args/kwargs to context
                if args:
                    context["args"] = str(args)
                if kwargs:
                    context["kwargs"] = str(kwargs)

                # The waiting box is printed by the verification path, and only
                # when the server answered "pending". The wait itself is the
                # one `perform_action(jit_access=True)` uses.
                watch = _ApprovalWatch(
                    on_pending=lambda: console.jit_waiting(
                        action, risk_level, timeout_seconds,
                        dashboard_url=dashboard_url_for(self.aim_url) + JIT_APPROVALS_PAGE,
                    )
                )
                token = _approval_watch.set(watch)
                try:
                    asked = self._verification_decision(
                        capability=action,
                        resource=resource,
                        context=context,
                        timeout_seconds=timeout_seconds,
                    )
                finally:
                    _approval_watch.reset(token)

                # The server's own status is on the decision the verification
                # path recorded. `asked` was rebuilt from a dict that holds no
                # status, so an allow that was not recorded (a replaced
                # `verify_capability`) carries no status and is not run.
                if watch.decision is not None:
                    decision = watch.decision
                elif asked.outcome is Outcome.ALLOW:
                    decision = replace(asked, status=None)
                else:
                    decision = asked

                # The rule of this decorator: run after a person's approval,
                # refuse everything else. It reads no environment variable and
                # no enforcement mode.
                verdict = _evaluate_approval(
                    decision, what=f"'{action}'", timeout_seconds=timeout_seconds
                )
                if verdict.blocked:
                    if decision.outcome is Outcome.DENY:
                        console.jit_denied(action, decision.reason)
                    else:
                        console.jit_not_run(action, verdict.reason)
                    self._report_blocked_execution(decision.verification_id, verdict.error)
                    raise verdict.error

                console.jit_approved(action)

                try:
                    # Execute the function. No result is posted afterwards:
                    # the server refuses every request to the result route.
                    return func(*args, **kwargs)

                except Exception as e:
                    # Return error result instead of raising
                    console.error(f"Error executing capability '{action}': {type(e).__name__}: {str(e)}")
                    return {
                        "error": True,
                        "error_type": type(e).__name__,
                        "error_message": str(e),
                        "capability": action,
                        "status": "execution_failed"
                    }

            return wrapper
        return decorator

    def close(self):
        """Close the HTTP session and stop any managed telemetry threads."""
        self.close_telemetry()
        self.session.close()

    def __enter__(self):
        """Context manager entry."""
        return self

    def __exit__(self, exc_type, exc_val, exc_tb):
        """Context manager exit."""
        self.close()

    # =========================================================================
    # POST-QUANTUM CRYPTOGRAPHY (PQC) METHODS
    # =========================================================================

    # Hybrid mode marks an agent as requiring both an Ed25519 and an ML-DSA
    # signature. No AIM SDK signs requests in that form, so register_pqc_key()
    # and set_hybrid_mode() refuse to turn it on before sending anything.
    _HYBRID_MODE_UNAVAILABLE = (
        "Hybrid mode is not available from this SDK: it marks the agent as "
        "requiring both an Ed25519 and an ML-DSA signature, and no AIM SDK "
        "signs requests in that form yet. Register the key without it: "
        "register_pqc_key(pqc_public_key, enable_hybrid_mode=False)."
    )

    def register_pqc_key(
        self,
        pqc_public_key: str,
        algorithm: str = "ML-DSA-65",
        enable_hybrid_mode: bool = False,
        agent_id: Optional[str] = None,
    ) -> Dict:
        """
        Register an ML-DSA public key for an agent that has none.

        Sends POST /api/v1/agents/{id}/pqc-key. The server stores the key and
        its algorithm, and get_pqc_key_info() then returns them. To replace a
        key the agent already has, use rotate_pqc_key().

        The route admits an AIM user's access token with role member, manager
        or admin. It does not admit the agent's own signature or an API key.

        Args:
            pqc_public_key: Base64-encoded ML-DSA public key
            algorithm: ML-DSA-44, ML-DSA-65 or ML-DSA-87; must match the key
            enable_hybrid_mode: Must be False. True raises ConfigurationError
                               before any request is sent, because no AIM SDK
                               signs requests in the hybrid form.
            agent_id: Agent to update (defaults to current agent)

        Returns:
            The server's response: agentId, pqcKeyAlgorithm, hybridModeEnabled,
            pqcKeyCreatedAt and message.

        Example:
            from aim_sdk.crypto import generate_mldsa_keypair, Algorithm

            keypair = generate_mldsa_keypair(Algorithm.MLDSA_65)
            result = client.register_pqc_key(
                pqc_public_key=keypair.public_key_base64(),
                algorithm="ML-DSA-65",
            )

        Raises:
            ConfigurationError: If algorithm is not an ML-DSA variant, or
                enable_hybrid_mode is True
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If the request fails otherwise
        """
        target_agent_id = agent_id or self.agent_id

        # Validate algorithm
        valid_algorithms = ["ML-DSA-44", "ML-DSA-65", "ML-DSA-87"]
        if algorithm not in valid_algorithms:
            raise ConfigurationError(
                f"Invalid PQC algorithm: {algorithm}. "
                f"Valid options: {', '.join(valid_algorithms)}"
            )
        if enable_hybrid_mode:
            raise ConfigurationError(self._HYBRID_MODE_UNAVAILABLE)

        try:
            # Members of RegisterPQCKeyRequest; pinned by
            # tests/fixtures/pqc_requests/register_pqc_key.json.
            result = self._make_request(
                method="POST",
                endpoint=f"/api/v1/agents/{target_agent_id}/pqc-key",
                data={
                    "publicKey": pqc_public_key,
                    "algorithm": algorithm,
                    "enableHybrid": enable_hybrid_mode,
                }
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to register PQC key: {e}")

    def rotate_pqc_key(
        self,
        new_pqc_public_key: str,
        algorithm: str = "ML-DSA-65",
        agent_id: Optional[str] = None,
    ) -> Dict:
        """
        Replace the agent's registered ML-DSA public key.

        Sends PUT /api/v1/agents/{id}/pqc-key. The server replaces the stored
        key and its algorithm, and get_pqc_key_info() then returns the new
        key. The agent must already have a key from register_pqc_key().

        The route admits an AIM user's access token with role member, manager
        or admin. It does not admit the agent's own signature or an API key.

        Args:
            new_pqc_public_key: Base64-encoded new ML-DSA public key
            algorithm: ML-DSA variant of the new key
            agent_id: Agent to update (defaults to current agent)

        Returns:
            The server's response: agentId, pqcKeyAlgorithm, pqcKeyCreatedAt,
            hasPreviousPqcKey and message.

        Example:
            from aim_sdk.crypto import generate_mldsa_keypair, Algorithm

            new_keypair = generate_mldsa_keypair(Algorithm.MLDSA_65)
            result = client.rotate_pqc_key(
                new_pqc_public_key=new_keypair.public_key_base64(),
                algorithm="ML-DSA-65",
            )

        Raises:
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If the request fails otherwise
        """
        target_agent_id = agent_id or self.agent_id

        try:
            # Members of RotatePQCKeyRequest; pinned by
            # tests/fixtures/pqc_requests/rotate_pqc_key.json.
            result = self._make_request(
                method="PUT",
                endpoint=f"/api/v1/agents/{target_agent_id}/pqc-key",
                data={
                    "newPublicKey": new_pqc_public_key,
                    "algorithm": algorithm,
                }
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to rotate PQC key: {e}")

    def set_hybrid_mode(
        self,
        enabled: bool,
        agent_id: Optional[str] = None,
    ) -> Dict:
        """
        Turn the agent's hybrid mode off.

        Sends POST /api/v1/agents/{id}/hybrid-mode, and the response's
        hybridModeEnabled is false. set_hybrid_mode(True) raises
        ConfigurationError before any request is sent: hybrid mode marks the
        agent as requiring both an Ed25519 and an ML-DSA signature, and no
        AIM SDK signs requests in that form.

        The route admits an AIM user's access token with role member, manager
        or admin. It does not admit the agent's own signature or an API key.

        Args:
            enabled: Must be False; True raises ConfigurationError
            agent_id: Agent to update (defaults to current agent)

        Returns:
            The server's response: agentId, hybridModeEnabled and message.

        Example:
            result = client.set_hybrid_mode(enabled=False)

        Raises:
            ConfigurationError: If enabled is True
            AuthenticationError: If the server answers 401 or 403
            VerificationError: If the request fails otherwise
        """
        target_agent_id = agent_id or self.agent_id
        if enabled:
            raise ConfigurationError(self._HYBRID_MODE_UNAVAILABLE)

        try:
            # Members of EnableHybridModeRequest; pinned by
            # tests/fixtures/pqc_requests/set_hybrid_mode.json.
            result = self._make_request(
                method="POST",
                endpoint=f"/api/v1/agents/{target_agent_id}/hybrid-mode",
                data={"enable": enabled}
            )
            return result

        except (AuthenticationError, VerificationError):
            raise
        except Exception as e:
            raise VerificationError(f"Failed to set hybrid mode: {e}")

    def get_pqc_key_info(
        self,
        agent_id: Optional[str] = None,
    ) -> Dict:
        """
        Get the PQC key information for an agent.

        Returns the agent's current PQC public key, algorithm, and
        hybrid mode status. Does NOT return private keys.

        Args:
            agent_id: Agent ID to query (defaults to current agent)

        Returns:
            Dict containing:
            - agentId: str
            - pqcPublicKey: str (base64-encoded, may be empty)
            - pqcKeyAlgorithm: str (may be empty)
            - hybridModeEnabled: bool
            - ed25519PublicKey: str (base64-encoded)
            - effectiveAlgorithm: str (Ed25519, ML-DSA-65, or Ed25519+ML-DSA-65)

        Example:
            info = client.get_pqc_key_info()
            if info["hybridModeEnabled"]:
                print("Hybrid PQC authentication is enabled")

        Raises:
            VerificationError: If request fails
        """
        target_agent_id = agent_id or self.agent_id

        try:
            result = self._make_request(
                method="GET",
                endpoint=f"/api/v1/agents/{target_agent_id}/pqc-key"
            )
            return result

        except Exception as e:
            raise VerificationError(f"Failed to get PQC key info: {e}")

    def get_supported_algorithms(self) -> Dict:
        """
        Get the list of cryptographic algorithms supported by the server.

        Returns information about all supported signature algorithms
        including classical (Ed25519), post-quantum (ML-DSA), and
        hybrid variants.

        Returns:
            Dict containing:
            - algorithms: List of algorithm info dicts with:
              - name: str (algorithm name)
              - type: str (classical, post_quantum, or hybrid)
              - securityLevel: int (NIST security level)
              - publicKeySize: int (bytes)
              - signatureSize: int (bytes)
              - recommended: bool

        Example:
            algos = client.get_supported_algorithms()
            for algo in algos["algorithms"]:
                if algo["recommended"]:
                    print(f"Recommended: {algo['name']}")

        Raises:
            VerificationError: If request fails
        """
        try:
            result = self._make_request(
                method="GET",
                endpoint="/api/v1/crypto/algorithms"
            )
            return result

        except Exception as e:
            raise VerificationError(f"Failed to get supported algorithms: {e}")


# ============================================================================
# ONE-LINE AGENT REGISTRATION - Enterprise security simplified
# ============================================================================


def _get_credentials_path():
    """
    Get path to credentials file.

    DEPRECATED: This function is kept for backward compatibility.
    Agent credentials are now stored per-agent in ~/.aim/agents/{agent-name}.json

    Returns:
        Legacy credentials path for migration purposes
    """
    return LEGACY_CREDENTIALS_FILE


def _update_agent_capabilities(aim_url: str, headers: Dict[str, str], agent_id: str, capabilities: List[str]):
    """
    Update an existing agent's capabilities.

    Behavior depends on organization's enforcement mode:
    - MONITORING MODE: New capabilities are auto-granted (permissive)
    - STRICT MODE: New capabilities are rejected, must use request_capability()

    This function will:
    - Identify new capabilities
    - In strict mode: warn that escalations are rejected
    - In monitoring mode: capabilities are auto-granted by the backend
    - Capability reductions are always allowed (safe direction)

    Args:
        aim_url: AIM server URL
        headers: Request headers with auth token
        agent_id: Agent ID
        capabilities: List of capability strings requested
    """
    try:
        # Get existing capabilities first
        get_url = f"{aim_url.rstrip('/')}/api/v1/agents/{agent_id}/capabilities"
        get_response = requests.get(get_url, headers=headers, timeout=30)

        existing_caps = set()
        if get_response.status_code == 200:
            caps_data = get_response.json()
            # Handle both formats: {"capabilities": [...]} or just [...]
            if isinstance(caps_data, list):
                caps_list = caps_data
            else:
                caps_list = caps_data.get("capabilities", [])
            # Backend returns capabilityType (e.g., "db:read") not action
            existing_caps = {cap.get("capabilityType") or cap.get("action") for cap in caps_list if isinstance(cap, dict)}

        # Identify capability changes
        requested_caps = set(capabilities)
        new_caps = requested_caps - existing_caps  # New capabilities
        removed_caps = existing_caps - requested_caps  # Reductions (safe)

        # Inform about new capabilities
        # Note: Backend handles enforcement mode - in monitoring mode these will be auto-granted,
        # in strict mode they will be rejected
        if new_caps:
            console.info(
                f"New capabilities requested: {list(new_caps)}\n"
                "   In MONITORING mode: auto-granted by backend\n"
                "   In STRICT mode: rejected - use agent.request_capability() for admin approval"
            )

        # Capability reductions are allowed (safe direction)
        if removed_caps:
            console.info(f"Capabilities to be removed: {list(removed_caps)}")

        # Report what capabilities are currently active
        if existing_caps:
            console.info(f"Current capabilities: {list(existing_caps)}")

    except Exception as e:
        console.warning(f"Failed to check capabilities: {_render_error(e, aim_url)}")


# The spellings of a tag ID the backend's UUID parser reads: the 36-character
# form of a UUID, as the backend returns it, that form after "urn:uuid:" (in
# either letter case) or between braces, and its 32 hexadecimal digits without
# the hyphens.
_UUID_36 = r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}"
_TAG_ID_FORM = re.compile(
    rf"(?i:urn:uuid:)(?P<urn>{_UUID_36})"
    rf"|\{{(?P<braced>{_UUID_36})\}}"
    rf"|(?P<plain>{_UUID_36})"
    r"|(?P<digits>[0-9a-fA-F]{32})"
)


def _as_tag_id(entry: Any) -> Optional[str]:
    """Return a tag ID in the form the backend returns it, or None for a tag name."""
    import uuid as _uuid
    if not isinstance(entry, str):
        return None
    spelled = _TAG_ID_FORM.fullmatch(entry)
    if not spelled:
        return None
    digits = next(group for group in spelled.groups() if group)
    return str(_uuid.UUID(digits))


def _sync_agent_tags(aim_url: str, headers: Dict[str, str], agent_id: str, tags: List[str]):
    """
    Add tags to an agent that already exists.

    POST /api/v1/agents/{id}/tags reads tag IDs (UUIDs) only and refuses the
    whole request when one entry is not a UUID, so only the tag IDs that are
    not on the agent yet are sent. The backend resolves a tag name only when
    the agent is first registered: a name that is not on the agent yet is not
    sent, and a warning names it.

    Args:
        aim_url: AIM server URL
        headers: Request headers with auth token
        agent_id: Agent ID
        tags: List of tag IDs or tag names
    """
    try:
        # Get existing tags for this agent
        get_url = f"{aim_url.rstrip('/')}/api/v1/agents/{agent_id}/tags"
        get_response = requests.get(get_url, headers=headers, timeout=30)

        existing_tag_ids = set()
        existing_tag_keys = set()
        if get_response.status_code == 200:
            tags_data = get_response.json()
            # Extract tag IDs and keys from response
            if isinstance(tags_data, dict):
                tags_data = tags_data.get("tags")
            if isinstance(tags_data, list):
                for t in tags_data:
                    if isinstance(t, dict):
                        existing_tag_ids.add(_as_tag_id(t.get("id")))
                        existing_tag_keys.add(t.get("key"))

        # Identify which tag IDs need to be added, and which names cannot be
        new_tag_ids = []
        unsent_names = []
        for tag in tags:
            tag_id = _as_tag_id(tag)
            if tag_id is None:
                if tag not in existing_tag_keys and tag not in unsent_names:
                    unsent_names.append(tag)
            elif tag_id not in existing_tag_ids and tag_id not in new_tag_ids:
                new_tag_ids.append(tag_id)

        if unsent_names:
            console.warning(
                f"Tag name(s) not sent: {', '.join(str(name) for name in unsent_names)}. "
                "AIM applies a tag name only when the agent is first registered; for an agent "
                "that already exists it adds tags by ID. Pass the ID of an existing tag "
                "(GET /api/v1/tags lists them) to add it to this agent."
            )

        if not new_tag_ids:
            return  # No tag ID left to add

        # Add new tags via POST /agents/{id}/tags
        add_url = f"{aim_url.rstrip('/')}/api/v1/agents/{agent_id}/tags"
        add_response = requests.post(
            add_url,
            json={"tagIds": new_tag_ids},
            headers=headers,
            timeout=30
        )

        # The route answers 204 with no body when the tags are added
        if add_response.status_code in [200, 201, 204]:
            console.success(f"Applied {len(new_tag_ids)} tag(s): {', '.join(new_tag_ids)}")
        else:
            error_msg = add_response.json().get("error", "Unknown error")
            console.warning(f"Failed to apply tags: {error_msg}")

    except Exception as e:
        console.warning(f"Failed to sync tags: {_render_error(e, aim_url)}")


def _save_credentials(agent_name: str, credentials: Dict[str, Any]):
    """
    Save agent credentials to per-agent file.

    Credentials are stored in ~/.aim/agents/{agent-name}.json
    This ensures clean separation from SDK credentials and allows
    multiple agents to have their own credential files.

    Args:
        agent_name: Name of the agent
        credentials: Credentials dict from registration response
    """
    # Prepare the agent credential data
    agent_data = {
        "agent_id": credentials["agent_id"],
        "public_key": credentials["public_key"],
        "private_key": credentials["private_key"],
        "aim_url": credentials["aim_url"],
        "status": credentials.get("status", "unknown"),
        "trust_score": credentials.get("trust_score"),
        "registered_at": datetime.now(timezone.utc).isoformat()
    }

    # Use centralized credentials module for storage
    _save_agent_creds_to_module(agent_name, agent_data)


def _load_credentials(agent_name: str) -> Optional[Dict[str, Any]]:
    """
    Load agent credentials from per-agent file.

    Credentials are stored in ~/.aim/agents/{agent-name}.json
    This function also handles migration from legacy format
    where all agents were stored in a single credentials.json file.

    Args:
        agent_name: Name of the agent

    Returns:
        Credentials dict if found, None otherwise
    """
    # Use centralized credentials module (handles migration automatically)
    return _load_agent_creds_from_module(agent_name)


def _agent_key_out_of_reach(agent_name: str) -> Optional[str]:
    """What to say when the agent's key is stored and this session cannot read
    it, and None when it can be read or the agent has no stored key.

    The agent's file is then a reference to a record in the system key store
    (``aim_sdk.keystore.agent_key_out_of_reach``). ``_load_credentials`` gives
    None for it as for an agent with no key, so a caller that would register
    the agent, or make it a new key, asks this first and stops.
    """
    from .keystore import KEY_STORE_ENV, agent_key_out_of_reach, get_key_store

    why = agent_key_out_of_reach(agent_name)
    if why is None:
        return None
    path = get_key_store().agent_key_location(agent_name)
    return (
        f"Agent '{agent_name}' has a key stored on this machine that this session cannot read: "
        f"{path} is a reference to a record in the system key store, and {why}.\n"
        f"Nothing was sent to the server and nothing was changed.\n"
        f"\n"
        f"TO RECOVER:\n"
        f"  1. Run again in a session that uses the system key store that holds the key "
        f"({KEY_STORE_ENV} unset or set to system).\n"
        f"  2. To register under this name with a new key, delete the stored key first, "
        f"in such a session, in Python:\n"
        f"       from aim_sdk.credentials import delete_agent_credentials\n"
        f"       delete_agent_credentials({agent_name!r})\n"
    )


def _validate_cached_credentials(
    agent_id: str,
    aim_url: str,
    agent_name: str,
    api_key: Optional[str] = None,
) -> tuple[bool, Optional[str]]:
    """
    Validate cached agent credentials against the backend.

    This is CRITICAL for production reliability. Cached credentials can become
    stale when:
    - Database is reset/wiped
    - Agent is deleted from the backend
    - Backend is moved to a different server
    - Organization changes

    Without this validation, the SDK would silently fail with confusing errors
    like "invalid agent credentials" deep in capability registration.

    Args:
        agent_id: Agent UUID from cached credentials
        aim_url: AIM server URL
        agent_name: Agent name (for error messages)
        api_key: Optional API key for authentication

    Returns:
        Tuple of (is_valid, error_message)
        - (True, None) if credentials are valid
        - (False, "error reason") if credentials are stale/invalid
    """
    try:
        # Try to fetch the agent from the backend
        # This validates both that the backend is reachable AND the agent exists
        url = f"{aim_url.rstrip('/')}/api/v1/agents/{agent_id}"

        headers = {
            "Content-Type": "application/json",
            "User-Agent": f"AIM-Python-SDK/{__version__}",
            "X-SDK-Version": __version__,
        }

        # Add API key if provided
        if api_key:
            headers[API_KEY_HEADER] = api_key

        # Try to use SDK OAuth credentials for auth if available
        sdk_creds = load_sdk_credentials()
        if sdk_creds:
            try:
                # Create a temporary token manager to get an access token
                # Note: suppress_errors=True because we have Ed25519 fallback auth
                from pathlib import Path
                temp_creds_path = Path.home() / ".aim" / "temp_validation_creds.json"
                token_manager = OAuthTokenManager(str(temp_creds_path))
                token_manager.credentials = sdk_creds
                access_token = token_manager.get_access_token(suppress_errors=True)
                if access_token:
                    headers["Authorization"] = f"Bearer {access_token}"
            except Exception:
                # If OAuth fails, continue without it - we'll get a 401 which is still useful
                pass

        # Make the validation request with a short timeout
        response = requests.get(url, headers=headers, timeout=5)

        if response.status_code == 200:
            # Agent exists and is accessible
            return True, None

        elif response.status_code == 404:
            # Agent not found - credentials are definitely stale
            return False, f"Agent '{agent_name}' (ID: {agent_id[:8]}...) not found in backend"

        elif response.status_code == 401:
            # Authentication failed - but this doesn't mean credentials are stale
            # It could be an SDK auth issue. We should still try to use the agent credentials
            # since agent auth uses Ed25519 signatures, not OAuth tokens
            console.debug("Backend auth check returned 401 - proceeding with agent credentials")
            return True, None

        elif response.status_code == 403:
            # Forbidden - agent exists but we don't have permission
            # This is a valid state, credentials aren't stale
            return True, None

        else:
            # Other error - log but don't invalidate credentials
            console.debug(f"Backend validation returned {response.status_code} - proceeding with cached credentials")
            return True, None

    except requests.exceptions.ConnectionError:
        # Backend unreachable - can't validate, but don't invalidate credentials
        # The user might be offline or backend is down temporarily
        from .credentials import without_user_info

        console.warning(f"Cannot reach AIM backend at {without_user_info(aim_url)} - using cached credentials")
        return True, None

    except requests.exceptions.Timeout:
        # Timeout - same as connection error, don't invalidate
        console.warning("Timeout connecting to AIM backend - using cached credentials")
        return True, None

    except Exception as e:
        # Unexpected error - log and proceed with cached credentials
        console.debug(f"Credential validation error: {e} - proceeding with cached credentials")
        return True, None


def _in_ipython_kernel() -> bool:
    """True when the code runs in an IPython kernel (a notebook): its shell carries the kernel."""
    get_ipython = getattr(sys.modules.get("IPython"), "get_ipython", None)
    if not callable(get_ipython):
        return False
    try:
        shell = get_ipython()
    except Exception:
        return False
    return getattr(shell, "kernel", None) is not None


def _a_person_can_approve_a_sign_in() -> bool:
    """
    True when secure() may start a device sign-in and wait for a person to
    approve the code: the CI variable is unset or empty, and standard input is
    a terminal or the code runs in an IPython kernel. Otherwise (CI set, or
    standard input a pipe, a file or None outside an IPython kernel) secure()
    raises the no-credentials ConfigurationError before any request.
    """
    if _os.environ.get("CI"):
        return False
    try:
        if sys.stdin is not None and sys.stdin.isatty():
            return True
    except (AttributeError, ValueError):
        pass
    return _in_ipython_kernel()


def register_agent(
    name: str,
    aim_url: Optional[str] = None,
    api_key: Optional[str] = None,
    display_name: Optional[str] = None,
    description: Optional[str] = None,
    agent_type: str = "ai_agent",
    version: str = "1.0.0",  # Default version for new agents
    repository_url: Optional[str] = None,
    documentation_url: Optional[str] = None,
    organization_domain: Optional[str] = None,
    mcp_servers: Optional[list] = None,  # Explicit MCP servers to register
    capabilities: Optional[list] = None,
    tags: Optional[list] = None,  # Tag IDs to apply during registration
    metadata: Optional[dict] = None,  # Custom metadata (model, department, etc.)
    auto_detect: bool = True,
    auto_detect_mcp: bool = False,  # Explicitly opt-in to scan user's Claude config for MCP servers
    force_new: bool = False,
    sdk_token_id: Optional[str] = None,
    community_intelligence_opt_in: bool = False,
    # Backward compatibility alias
    talks_to: Optional[list] = None,  # DEPRECATED: Use mcp_servers instead
    *,
    auto_hooks: bool = True,  # Install the framework instrumentation hooks (LangChain, CrewAI, OpenAI, Anthropic)
) -> AIMClient:
    """
    ONE-LINE agent registration with AIM - Radical simplicity meets enterprise security

    This is the magic function that makes AIM effortless to use while maintaining production-ready protection.
    Call this once and your agent is registered, verified, and ready to use.

    Agent type is automatically detected from your imports (LangChain, CrewAI, Anthropic, OpenAI, etc.)

    **ZERO CONFIG MODE** (SDK Download):
        from aim_sdk import secure
        agent = secure("my-agent")
        # That's it! Agent type + capabilities auto-detected from imports.

    **MANUAL MODE** (pip install):
        from aim_sdk import secure
        agent = secure("my-agent", aim_url="http://localhost:8080", api_key="aim_live_...")
        # Still auto-detects agent type, capabilities + MCPs

        api_key is an agent API key issued for an agent that already exists in
        your organization: the apiKey.key value the server returns once when an
        agent is created from the dashboard or with POST /api/v1/agents and a
        signed-in member's access token, or a key minted with POST /api/v1/api-keys
        (dashboard: API keys). The key registers a new agent in that
        organization through POST /api/v1/agents (header X-API-Key); the
        agent's keypair is generated locally and saved in the local credential
        store. Requires a self-hosted backend built on or after 2026-08-26
        (the published edge image qualifies). aim_url is required.

    **SIGN IN ON DEMAND** (pip install, no credentials yet):
        from aim_sdk import secure
        agent = secure("my-agent", capabilities=["db:read"])
        # With no SDK credentials (from `aim-sdk login` or a dashboard
        # download) and no api_key, and a person present (the CI variable
        # unset or empty, and standard input a terminal or an IPython kernel),
        # the call first signs this machine in with the device grant
        # `aim-sdk login` uses, to aim_url or https://aim.opena2a.org. It
        # writes the page and the code to standard error, waits for the
        # approval, stores the credentials `aim-sdk login` stores, then
        # registers. With neither and no person present, it raises
        # ConfigurationError before any request.

    **ENROL BY THE PLATFORM'S TOKEN** (a program that starts with no person present):
        # AIM_ENROLL_URL=https://aim.example.com
        # AIM_ENROLL_TOKEN_FILE=/var/run/secrets/tokens/aim
        from aim_sdk import secure
        agent = secure("report-runner", capabilities=["read:files"])
        # When AIM_ENROLL_URL is set and not empty, there is no api_key, and
        # this machine holds no credentials (no file of this agent, no stored
        # sign-in), the call sends the token the platform signed in one
        # POST /api/v1/workload/enroll to that address, with a new Ed25519
        # public key and a proof that it holds the key. A workload enrolment
        # rule stored on the server accepts the token, and the answer is a
        # verified agent. The key stays in memory and nothing is written to
        # disk: each start enrols again, with a new token.
        #
        # The token is read from exactly one of AIM_ENROLL_TOKEN (the text)
        # and AIM_ENROLL_TOKEN_FILE (a path), never from an argument. The
        # audience the proof names is AIM_ENROLL_AUDIENCE, or the token's
        # `aud` when that is one string. The address is https, or http to
        # this machine only. The route reads name, display_name, description,
        # agent_type and capabilities; a warning names any other argument
        # given, and any capability the rule dropped.
        #
        # A refusal raises AuthenticationError with the server's reason code,
        # and every other failure ConfigurationError. The token is sent once:
        # after a failure the call tries no other way. A stored credential
        # wins: with the agent's file, a stored sign-in or an api_key the
        # variables are not read. AIM_ENROLL_URL comes before the device
        # sign-in, also with a person present.

    Args:
        name: Agent name (unique identifier)
        aim_url: AIM server URL (auto-detected from SDK credentials if available;
            with no SDK credentials and no api_key, the server the call signs in to)
        api_key: AIM agent API key (aim_live_...) issued for an existing agent in your
            organization; only required if no SDK credentials are found. Requires aim_url.
        display_name: Human-readable display name (defaults to name)
        description: Agent description (defaults to auto-generated)
        agent_type: Type of agent. Use AgentType constants for type safety.
            Valid types include:
            - LLM Providers: "claude", "gpt", "gemini", "llama", "mistral", "cohere"
            - Frameworks: "langchain", "llamaindex", "autogen", "crewai",
              "langgraph", "haystack", "semantic_kernel"
            - Copilots: "copilot", "assistant", "chatbot"
            - Autonomous: "autogpt", "babyagi"
            - Generic: "custom", "ai_agent" (legacy)
            Default: "ai_agent"
        version: Agent version (default: "1.0.0")
        repository_url: GitHub/GitLab repository URL
        documentation_url: Documentation URL
        organization_domain: Deprecated and ignored; passing it emits a DeprecationWarning.
            It is not sent: POST /api/v1/agents registers the agent in the organization of
            the credential the request authenticates with, and reads no domain from the body.
        mcp_servers: MCP servers this agent communicates with (must be configured in Claude Desktop).
            - Simple names: ["github", "filesystem"]
            - With description: [{"name": "github", "description": "GitHub API for code operations"}]
            The SDK automatically looks up the server configuration from Claude Desktop,
            discovers capabilities, and derives URL from the Claude config command+args.
            Only 'name' and optional 'description' are accepted - URL/version are auto-derived.
        capabilities: Override auto-detected capabilities (manual specification).
            Note: On re-registration, new capabilities are REJECTED to prevent
            privilege escalation. Use agent.request_capability() for new capabilities.
        tags: Tag names or tag IDs for categorization (e.g., ["production", "customer-facing"]).
            They are sent with the registration of a new agent, where AIM uses the tag with
            each name or creates one. In OAuth mode, when the agent is already on the server
            and the SDK syncs its tags, only tag IDs (UUIDs) are added: a name that is not on
            the agent yet is not sent, and a warning names it.
        metadata: Custom metadata dict (e.g., {"model": "gpt-4", "department": "support"})
        auto_detect: Auto-detect capabilities and agent type (default: True)
        auto_detect_mcp: Auto-detect MCP servers from user's Claude config (default: False).
            Requires explicit opt-in for privacy - set to True to scan Claude config files.
        force_new: Force new registration even if credentials exist
        sdk_token_id: SDK token for usage tracking (auto-loaded if available)
        community_intelligence_opt_in: Deprecated and ignored. The community intelligence
            channel no longer exists: nothing is shared with the OpenA2A Registry on behalf of
            an organization, so this flag is not sent. It is accepted so existing callers keep
            working.
        talks_to: DEPRECATED - Use mcp_servers instead (kept for backward compatibility)
        auto_hooks: Install the framework instrumentation hooks for LangChain, CrewAI, OpenAI and Anthropic (default: True): at this call for each library the program has imported, and for each other one at the end of its first import after the call, so the call works above the program's imports as below them. One import finder for the process does the second part. False installs no hook, now or later, and leaves the import system as it is. Keyword-only. The hooks never raise and enforce nothing.

    Security:
        Capability changes on re-registration depend on organization enforcement mode:

        STRICT MODE (default):
            - New capabilities are REJECTED to prevent privilege escalation
            - To add new capabilities:
              1. Use agent.request_capability("new:capability", "reason")
              2. Admin approves in dashboard
              3. Capability is granted

        MONITORING MODE:
            - New capabilities are auto-granted (permissive for development/testing)
            - All capability changes are logged for audit

        In both modes:
            - Capability reduction is always allowed (removing capabilities is safe)
            - All changes are logged for security audit

    Returns:
        AIMClient instance ready to use

    Examples:
        # SDK Download Mode (ZERO CONFIG) - agent type auto-detected from imports:
        >>> from aim_sdk import secure
        >>> agent = secure("my-agent")

        # With explicit agent type:
        >>> from aim_sdk import secure, AgentType
        >>> agent = secure("my-agent", agent_type=AgentType.LANGCHAIN)

        # Manual Install Mode:
        >>> from aim_sdk import secure
        >>> agent = secure("my-agent", api_key="aim_abc123")

        # Explicit MCP Server Mode (recommended):
        >>> from aim_sdk import secure
        >>> agent = secure(
        ...     "my-agent",
        ...     mcp_servers=["github", "filesystem"]  # Must be in Claude Desktop config
        ... )

        # Auto-detect MCP from Claude config (requires explicit opt-in):
        >>> from aim_sdk import secure
        >>> agent = secure("my-agent", auto_detect_mcp=True)

        # Power User Mode (disable all auto-detection):
        >>> from aim_sdk import secure, AgentType
        >>> agent = secure(
        ...     "my-agent",
        ...     api_key="aim_abc123",
        ...     agent_type=AgentType.CREWAI,
        ...     auto_detect=False,
        ...     capabilities=["db:read", "api:call"],
        ...     mcp_servers=["custom-mcp-server"]
        ... )

    Raises:
        ConfigurationError: If registration fails or required credentials missing
        AuthenticationError: If authentication fails, or the server refuses an
            enrolment by the platform's token (the text holds the reason code)
    """
    if organization_domain is not None:
        warnings.warn(
            "The 'organization_domain' parameter of register_agent() is deprecated and is "
            "ignored: the agent is registered in the organization of the credential it "
            "authenticates with, and the server reads no domain from the registration.",
            DeprecationWarning,
            stacklevel=2
        )
    del organization_domain

    # Before any request: an address with a user name or password, a query
    # string or a fragment is refused, without repeating it (#859).
    if aim_url:
        from .credentials import server_address_part_refusal

        url_part = server_address_part_refusal(aim_url)
        if url_part:
            raise ConfigurationError(
                f"aim_url {url_part}; pass the server's address alone, e.g. "
                f"aim_url=\"https://aim.example.com\"."
            )

    # Before any request, and with force_new too: a key that is stored for this
    # name and that this session cannot read is not an agent with no key. Going
    # on would replace the agent's public key on the server, or register a new
    # agent, with a key that could not be stored over the reference.
    out_of_reach = _agent_key_out_of_reach(name)
    if out_of_reach:
        raise ConfigurationError(out_of_reach)

    # 1. Check for existing credentials (unless force_new)
    if not force_new:
        existing_creds = _load_credentials(name)
        if existing_creds:
            # CRITICAL: Validate credentials against backend before using
            # This prevents the "credentials worked yesterday, fail today" production issue
            # where local credentials become stale (e.g., after database reset)
            agent_id = existing_creds['agent_id']
            cached_aim_url = existing_creds.get('aim_url', aim_url or 'http://localhost:8080')

            # Before any request: an address with a user name or password in
            # the agent's file is not used, and the message does not repeat it
            # (#859). The file's address is read in preference to a given
            # aim_url, so passing another one does not help. Any '@' counts,
            # whatever the slashes, so a malformed spelling is not quoted.
            from .credentials import get_agent_credentials_path, may_hold_user_info

            if may_hold_user_info(existing_creds.get('aim_url')):
                raise ConfigurationError(
                    f"The server address saved for agent '{name}' in "
                    f"{get_agent_credentials_path(name)} has a user name or "
                    f"password, so it is not used for a request; set the "
                    f"file's \"aim_url\" to the server's address alone, e.g. "
                    f"https://aim.example.com"
                )

            # Validate agent still exists in backend
            is_valid, validation_error = _validate_cached_credentials(
                agent_id=agent_id,
                aim_url=cached_aim_url,
                agent_name=name,
                api_key=api_key,
            )

            if not is_valid:
                # Stale credentials: the agent ID in the local file no longer
                # exists in the backend. Silently re-registering would create a
                # fresh agent row with default state, wiping any admin-curated
                # status, trust score, granted capabilities, or MCP grants
                # applied to the original agent under this name (#178).
                from .credentials import get_agent_credentials_path as _agent_creds_path
                _creds_path = _agent_creds_path(name)

                security_logger.log_agent_event(
                    AgentEventType.AGENT_STALE_CREDENTIALS,
                    agent_id=agent_id,
                    agent_name=name,
                    details={
                        "error": "stale_credentials",
                        "reason": validation_error,
                        "action": "refused_silent_reregistration",
                    }
                )

                from .credentials import without_user_info
                from .keystore import is_reference_file

                if is_reference_file(_creds_path):
                    # The file holds a reference: removing it would leave the key in the key store.
                    _remove_cached = (
                        f"delete the stored key explicitly, in Python:\n"
                        f"       from aim_sdk.credentials import delete_agent_credentials\n"
                        f"       delete_agent_credentials({name!r})\n"
                        f"     (the key is in the system key store; {_creds_path} holds a "
                        f"reference to it, and removing that file would leave the key there)"
                    )
                else:
                    _remove_cached = f"remove the cached file explicitly:\n       rm {_creds_path}"

                shown_aim_url = without_user_info(cached_aim_url)
                raise StaleCredentialsError(
                    f"\nCached agent credentials for '{name}' reference agent "
                    f"{agent_id[:8]}... which is no longer present in the AIM "
                    f"backend at {shown_aim_url}.\n"
                    f"\n"
                    f"Reason: {validation_error}\n"
                    f"\n"
                    f"The SDK will not silently re-register, because doing so "
                    f"would create a fresh agent row and wipe any admin-set "
                    f"state (status, trust score, granted capabilities, MCP "
                    f"grants) applied to the previous agent under this name.\n"
                    f"\n"
                    f"TO RECOVER:\n"
                    f"  1. Confirm the AIM URL is correct: {shown_aim_url}\n"
                    f"  2. Check the dashboard to see if the agent was deleted.\n"
                    f"  3. If you intend to register a new agent under this "
                    f"name, {_remove_cached}\n"
                    f"     then re-run your script.\n"
                )

            else:
                # Credentials are valid - use them
                # Log agent loaded from cache
                security_logger.log_agent_event(
                    AgentEventType.AGENT_LOADED,
                    agent_id=existing_creds['agent_id'],
                    agent_name=name,
                    details={
                        "source": "cached_credentials",
                        "status": existing_creds.get('status', 'active'),
                        "trust_score": existing_creds.get('trust_score'),
                        "validated": True
                    }
                )

                # Use beautiful console output. Note: cached status + trust
                # score from existing_creds are intentionally NOT passed —
                # they are stale snapshots from registration time and would
                # mislead operators (#175). Live values live on the dashboard.
                console.agent_found(
                    name=name,
                    agent_id=existing_creds['agent_id'],
                )

                # Create OAuth token manager - prefer SDK credentials (which have refresh_token)
                # over agent credentials (which typically don't)
                token_manager = None
                sdk_creds_for_oauth = load_sdk_credentials()
                if sdk_creds_for_oauth and "refreshToken" in sdk_creds_for_oauth:
                    # Use SDK credentials for OAuth (auto-refresh support)
                    token_manager = OAuthTokenManager()
                elif "refresh_token" in existing_creds or "access_token" in existing_creds:
                    # Fallback: use tokens from agent credentials if present
                    from pathlib import Path
                    temp_creds_path = Path.home() / ".aim" / f"temp_{name}_creds.json"
                    token_manager = OAuthTokenManager(str(temp_creds_path))
                    token_manager.credentials = existing_creds
                    token_manager.access_token = existing_creds.get("access_token")

                client = AIMClient(
                    agent_id=existing_creds["agent_id"],
                    public_key=existing_creds["public_key"],
                    private_key=existing_creds["private_key"],
                    aim_url=existing_creds["aim_url"],
                    api_key=api_key,  # Pass API key for verification requests
                    oauth_token_manager=token_manager
                )

                # Register MCP servers even for cached credentials (user may have changed mcp_servers param)
                if mcp_servers:
                    # Build headers for MCP registration
                    _headers = {
                        "Content-Type": "application/json",
                        "User-Agent": f"AIM-Python-SDK/{__version__}",
                    }
                    if api_key:
                        _headers[API_KEY_HEADER] = api_key
                    # Split raw mcp_servers into names vs full definitions
                    _mcp_names = []
                    _mcp_defs = []
                    for mcp in mcp_servers:
                        if isinstance(mcp, str):
                            _mcp_names.append(mcp)
                        elif isinstance(mcp, dict):
                            _mcp_defs.append(mcp)
                    _start_background_mcp_registration(
                        client, existing_creds["aim_url"], _headers,
                        _mcp_names, _mcp_defs, existing_creds["agent_id"]
                    )

                # Auto-activate framework hooks (LangChain, CrewAI, OpenAI, Anthropic)
                try:
                    from .auto_hooks import activate_hooks, hook_later_imports
                    hooked = activate_hooks(client, auto_hooks=auto_hooks)
                    # A library the program imports after this call is hooked at that import.
                    hook_later_imports(client, auto_hooks=auto_hooks)
                    if hooked:
                        console.info(f"Auto-instrumented: {', '.join(hooked)}")
                except Exception:
                    pass  # Never fail registration due to hook activation errors

                return client

    # 2. Detect authentication mode (SDK vs Manual)
    sdk_creds = load_sdk_credentials()

    # Enrolment by the platform's token is taken only on its own signal:
    # AIM_ENROLL_URL set and not empty, with no api_key and no stored sign-in
    # (step 1 has returned or raised when the agent's own credentials exist).
    # aim_url alone never starts one. The address, the token and the audience
    # are checked here, before any request, and from here on the call tries no
    # other way: no device sign-in, no saved file.
    enrolment = None
    enrolment_unread: List[str] = []
    if not sdk_creds and not api_key and _os.environ.get(_ENROLL_URL_ENV):
        enrolment = _enrolment_settings(aim_url)
        aim_url = enrolment["address"]
        # The arguments the route does not read and the caller gave.
        enrolment_unread = [
            argument for argument, given in (
                ("tags", tags),
                ("metadata", metadata),
                ("repository_url", repository_url),
                ("documentation_url", documentation_url),
                ("mcp_servers", mcp_servers),
                ("talks_to", talks_to),
                ("auto_detect_mcp", auto_detect_mcp),
                ("version", version != "1.0.0"),
                ("sdk_token_id", sdk_token_id),
            ) if given
        ]

    if enrolment is None and not sdk_creds and not api_key and _a_person_can_approve_a_sign_in():
        # No SDK credentials and no api_key, and a person at a terminal or in
        # a notebook: sign this machine in now with the device grant `aim-sdk
        # login` uses, then register in OAuth mode with what it stored. Stored
        # SDK credentials the server refuses never reach this branch.
        from .cli import DEFAULT_AIM_URL, sign_in_inline
        sdk_creds = sign_in_inline(aim_url or DEFAULT_AIM_URL, agent_name=name)

    if enrolment is not None:
        # ENROLMENT MODE: the platform's token, sent once in step 5
        auth_mode = "enrolment"
    # Force API key mode if sdk_token_id is explicitly set to None
    elif sdk_token_id is None and api_key:
        # FORCE API KEY MODE: Skip SDK credentials check
        auth_mode = "api_key"
        if not aim_url:
            raise ConfigurationError("aim_url is required when using API key mode")
        console.info("API Key Mode: Using API key authentication")
    elif sdk_creds:
        # SDK MODE: Use embedded OAuth credentials
        auth_mode = "oauth"
        # Support both camelCase and snake_case for backward compatibility
        signed_in_url = sdk_creds.get("aimUrl") or sdk_creds.get("aim_url")
        # Before any request: OAuthTokenManager obtains and refreshes the
        # token at the stored sign-in's server (http://localhost:8080 when the
        # sign-in stores none), so the token is sent to that server only. An
        # aim_url naming another server is refused, as `aim-sdk demo
        # --cleanup` refuses one; the stored address, which may hold a user
        # name or password, is compared and not repeated.
        if aim_url:
            wanted = aim_url.strip().rstrip("/")
            if wanted != (signed_in_url or "http://localhost:8080").strip().rstrip("/"):
                raise ConfigurationError(
                    f"The sign-in stored on this machine is for another server, so its token is not sent to {wanted}.\n"
                    f"To register there, sign in to it first: aim-sdk login --force --url {wanted}"
                )
        aim_url = aim_url or signed_in_url
        sdk_token_id = sdk_token_id or sdk_creds.get("sdkTokenId") or sdk_creds.get("sdk_token_id")

        from .credentials import STORED_ADDRESS_HAS_USER_INFO, has_user_info

        if has_user_info(aim_url):
            raise ConfigurationError(STORED_ADDRESS_HAS_USER_INFO)

        if not aim_url:
            raise ConfigurationError("aim_url not found in SDK credentials")

      

    elif api_key:
        # MANUAL MODE: Use API key
        auth_mode = "api_key"

        if not aim_url:
            raise ConfigurationError("aim_url is required when using API key mode")

        console.info("Manual Mode: Using API key authentication")

    else:
        # No authentication found. Name the fixes that actually exist for a
        # pip install: `aim-sdk login` (the README's own step), the dashboard
        # SDK download, or api_key mode -- which also requires aim_url, so
        # saying "provide api_key" alone sent users into the very
        # ConfigurationError raised above.
        raise ConfigurationError(
            "No authentication credentials found.\n"
            "Fix one of:\n"
            "  - Run 'aim-sdk login' to authenticate this machine (works for pip installs), or\n"
            "  - Download the SDK from the AIM dashboard (OAuth mode), or\n"
            "  - Pass api_key= together with aim_url= (API key mode requires aim_url)."
        )

    # 2.5. Handle backward compatibility: merge talks_to into mcp_servers
    if talks_to is not None:
        warnings.warn(
            "The 'talks_to' parameter is deprecated. Use 'mcp_servers' instead.",
            DeprecationWarning,
            stacklevel=2
        )
        if mcp_servers is None:
            mcp_servers = talks_to
        else:
            # Merge both, preferring mcp_servers but adding any unique from talks_to
            mcp_servers = list(set(mcp_servers + talks_to))

    # 3. Auto-detect capabilities, MCPs, and agent type (unless manually specified)
    if auto_detect:
        # Auto-detect agent type (unless manually provided)
        # Only auto-detect if agent_type is at the default value "ai_agent"
        if agent_type == "ai_agent":
            from .capability_detection import auto_detect_agent_type

            detected_type, detection_reason = auto_detect_agent_type()
            if detected_type != "custom":
                agent_type = detected_type
                console.detection_result("Agent Type", agent_type, detection_reason)
            else:
                # Keep ai_agent as default when nothing specific is detected
                console.detection_none("Agent Type", fallback="ai_agent")

        # Auto-detect capabilities (unless manually provided)
        if not capabilities:
            from .detection import auto_detect_mcps

            detected_caps = auto_detect_capabilities()
            if detected_caps:
                capabilities = detected_caps
                cap_display = ', '.join(capabilities[:5])
                if len(capabilities) > 5:
                    cap_display += f" (+{len(capabilities) - 5} more)"
                console.detection_result("Capabilities", cap_display, f"{len(capabilities)} detected")
            else:
                console.detection_none("Capabilities")

        # Auto-detect MCP servers only if explicitly opted-in via auto_detect_mcp=True
        # This requires explicit consent to scan user's Claude config files for privacy
        # (not in enrolment mode: its route reads no MCP server)
        if auto_detect_mcp and not mcp_servers and enrolment is None:
            from .detection import auto_detect_mcps

            mcp_detections = auto_detect_mcps()
            if mcp_detections:
                mcp_servers = [d["mcpServer"] for d in mcp_detections]
                mcp_display = ', '.join(mcp_servers[:3])
                if len(mcp_servers) > 3:
                    mcp_display += f" (+{len(mcp_servers) - 3} more)"
                console.detection_result("MCP Servers", mcp_display, f"{len(mcp_servers)} detected")
            else:
                console.detection_none("MCP Servers")

    # 4. Prepare registration request
    registration_data = {
        "name": name,
        "displayName": display_name or name,
        "description": description or f"Agent {name} registered via AIM SDK",
        "agentType": agent_type,
        "version": version  # Always include version (defaults to "1.0.0")
    }

    # community_intelligence_opt_in is deliberately not sent: the channel it
    # opted into no longer exists (see the SDK changelog).
    del community_intelligence_opt_in

    if metadata:
        registration_data["metadata"] = metadata
    if repository_url:
        registration_data["repositoryUrl"] = repository_url
    if documentation_url:
        registration_data["documentationUrl"] = documentation_url

    # Process MCP servers: extract names for talksTo
    # URL is NOT accepted - SDK derives it from Claude Desktop config
    mcp_server_names = []
    mcp_full_definitions = []  # Store definitions for post-registration MCP creation
    if mcp_servers and enrolment is None:
        for mcp in mcp_servers:
            if isinstance(mcp, str):
                # Simple string name
                mcp_server_names.append(mcp)
            elif isinstance(mcp, dict):
                mcp_name = mcp.get("name")
                if not mcp_name:
                    console.warning(f"MCP server definition missing 'name' field: {mcp}")
                    continue
                # Reject URL and version - these are auto-derived from Claude config
                # Description is allowed since it can't be auto-detected
                rejected_fields = []
                if mcp.get("url"):
                    rejected_fields.append("url")
                if mcp.get("version"):
                    rejected_fields.append("version")
                if rejected_fields:
                    fields_str = ", ".join(f"'{f}'" for f in rejected_fields)
                    raise ConfigurationError(
                        f"MCP server '{mcp_name}' has {fields_str} specified. "
                        f"These fields are not accepted - the SDK auto-derives them from Claude Desktop config. "
                        f"Just use: mcp_servers=['{mcp_name}'] or mcp_servers=[{{'name': '{mcp_name}', 'description': '...'}}]"
                    )
                mcp_server_names.append(mcp_name)
                # Keep name and optional description
                mcp_def = {"name": mcp_name}
                if mcp.get("description"):
                    mcp_def["description"] = mcp["description"]
                mcp_full_definitions.append(mcp_def)
            else:
                console.warning(f"Invalid MCP server format (expected str or dict): {mcp}")
        if mcp_server_names:
            registration_data["talksTo"] = mcp_server_names  # Backend expects list of names

    if capabilities:
        registration_data["capabilities"] = capabilities
    if tags:
        registration_data["tagIds"] = tags  # Tags applied during registration

    # 5. Register agent (mode-specific endpoint)
    try:
        if enrolment is not None:
            # Enrolment Mode: one POST with the platform's token; the key
            # stays in memory and nothing is saved
            client = _register_via_enrolment(
                name=name,
                enrolment=enrolment,
                display_name=display_name,
                description=description,
                agent_type=agent_type,
                capabilities=capabilities,
                unread_arguments=enrolment_unread
            )
        elif auth_mode == "oauth":
            # OAuth Mode: Use authenticated endpoint with OAuth token
            client = _register_via_oauth(
                name=name,
                aim_url=aim_url,
                sdk_creds=sdk_creds,
                registration_data=registration_data,
                sdk_token_id=sdk_token_id,
                mcp_server_names=mcp_server_names,
                mcp_full_definitions=mcp_full_definitions
            )
        else:
            # API Key Mode: Use public endpoint with API key header
            client = _register_via_api_key(
                name=name,
                aim_url=aim_url,
                api_key=api_key,
                registration_data=registration_data,
                sdk_token_id=sdk_token_id,
                mcp_server_names=mcp_server_names,
                mcp_full_definitions=mcp_full_definitions
            )

        # Auto-activate framework hooks (LangChain, CrewAI, OpenAI, Anthropic)
        try:
            from .auto_hooks import activate_hooks, hook_later_imports
            hooked = activate_hooks(client, auto_hooks=auto_hooks)
            # A library the program imports after this call is hooked at that import.
            hook_later_imports(client, auto_hooks=auto_hooks)
            if hooked:
                console.info(f"Auto-instrumented: {', '.join(hooked)}")
        except Exception:
            pass  # Never fail registration due to hook activation errors

        return client

    except requests.RequestException as e:
        # `from None`: the requests/urllib3 chain beneath this adds host/port
        # noise ("Max retries exceeded with url: ...") and no remedy; the
        # remedy is in this message.
        raise ConfigurationError(
            f"Could not connect to the AIM server at {aim_url} "
            f"({type(e).__name__}). Check that the URL is correct and that an "
            f"AIM server is listening there: start one locally with "
            f"'docker compose up', or pass aim_url= / run 'aim-sdk login "
            f"--url <URL>' to point the SDK at your server."
        ) from None
    except AIMError:
        # The inner helpers (_register_via_oauth / _register_via_api_key) already
        # raise typed, well-messaged errors (e.g. "Registration failed: <reason>").
        # Re-raise as-is — re-wrapping them here produced the doubled
        # "Registration failed: Registration failed: ..." prefix.
        raise
    except Exception as e:
        raise ConfigurationError(f"Registration failed: {e}")


# The HTTP statuses BOTH registration endpoints treat as success. Before 2.0.3
# the API-key path required exactly 201 while the OAuth path accepted 200 or
# 201, so the same server answer registered on one path and failed on the other.
REGISTRATION_SUCCESS_STATUSES = (200, 201)

# The header the backend reads for an API key (apps/backend/.../middleware/api_key.go,
# after "Authorization: Bearer"). One name, every site; the TypeScript SDK sends the same.
API_KEY_HEADER = "X-API-Key"


def _raise_registration_failure(response, name: str, registration_mode: str):
    """
    Turn a non-success registration response into a typed error.

    A 401 raises AuthenticationError — the same class a 401 on the
    verification path raises — and every other status ConfigurationError. A
    body with no JSON 'error' field is reported as malformed, naming the
    statuses the SDK requires, never as the literal "Unknown error".
    """
    try:
        body = response.json()
    except Exception:
        body = None
    error_msg = body.get("error") if isinstance(body, dict) else None
    body_malformed = not error_msg
    if body_malformed:
        error_msg = (
            f"the AIM server answered HTTP {response.status_code} with a malformed or "
            f"unexpected body (no JSON 'error' field; the SDK requires HTTP 200 or 201 "
            f"with the agent's credentials)"
        )
    security_logger.log_agent_event(
        AgentEventType.AGENT_REGISTRATION_FAILED,
        agent_name=name,
        error=error_msg,
        details={
            "registration_mode": registration_mode,
            "http_status": response.status_code,
            "body_malformed": body_malformed,
        }
    )
    if response.status_code == 401:
        if registration_mode == "api_key":
            raise AuthenticationError(
                f"Registration failed: the API key was not accepted ({error_msg}). "
                "api_key= takes an agent API key issued for an existing agent in your "
                "organization: the apiKey.key value returned once when an agent is "
                "created, or a key from POST /api/v1/api-keys (dashboard: API keys). "
                "A revoked, expired or foreign key is refused the same way."
            )
        raise AuthenticationError(f"Registration failed: {error_msg}")
    raise ConfigurationError(f"Registration failed: {error_msg}")


def _parse_registration_body(response, name: str, registration_mode: str) -> Dict[str, Any]:
    """
    Parse a success-status registration response, raising a malformed-response
    ConfigurationError (never a bare parse error) when the body is not a JSON
    object.
    """
    try:
        credentials = response.json()
    except Exception:
        credentials = None
    if not isinstance(credentials, dict):
        _log_malformed_registration_body(response, name, registration_mode, "not a JSON object")
    return credentials


def _require_registration_fields(credentials: Dict[str, Any], response, name: str,
                                 registration_mode: str, required: List[str]):
    """Reject a success-status body that lacks the fields the SDK needs."""
    missing = [key for key in required if not credentials.get(key)]
    if missing:
        got = ", ".join(sorted(credentials)) if credentials else "an empty JSON object"
        _log_malformed_registration_body(
            response, name, registration_mode, f"missing {', '.join(missing)} (got {got})"
        )


def _log_malformed_registration_body(response, name: str, registration_mode: str, detail: str):
    message = (
        f"Registration failed: the AIM server answered HTTP {response.status_code} "
        f"(a status the SDK accepts as success; it requires HTTP 200 or 201) but the "
        f"response body was malformed or unexpected: {detail}."
    )
    security_logger.log_agent_event(
        AgentEventType.AGENT_REGISTRATION_FAILED,
        agent_name=name,
        error=message,
        details={
            "registration_mode": registration_mode,
            "http_status": response.status_code,
            "body_malformed": True,
        }
    )
    raise ConfigurationError(message)


def _attach_possession_proof(
    registration_data: Dict[str, Any],
    signing_key: SigningKey,
    public_key_b64: str,
    aim_url: str,
    headers: Dict[str, str],
    access_token: Optional[str] = None,
) -> None:
    """Set ``possessionProof`` in a registration body when the server offers
    the challenge route (``aim_sdk.registration_proof``).

    The challenge is asked for at the registration's own address, with its own
    headers, and with the timeout and the no-redirect rule the proof sets.
    Against a server without the route (404), or when the proof cannot be
    made, the body is left as it was before the route existed.
    """
    base = aim_url.rstrip('/')

    def ask(method: str, path: str, timeout: float, allow_redirects: bool) -> Any:
        send = requests.post if method == "POST" else requests.get
        response = send(
            f"{base}{path}",
            headers=headers,
            timeout=timeout,
            allow_redirects=allow_redirects,
        )
        if response.status_code not in (200, 201):
            return None
        return response.json()

    registration_data.pop("possessionProof", None)
    proof = possession_proof(signing_key, public_key_b64, ask, access_token)
    if proof:
        registration_data["possessionProof"] = proof


def _register_via_oauth(
    name: str,
    aim_url: str,
    sdk_creds: Dict[str, Any],
    registration_data: Dict[str, Any],
    sdk_token_id: Optional[str],
    mcp_server_names: List[str],
    mcp_full_definitions: List[Dict[str, Any]]
) -> AIMClient:
    """Register agent using OAuth token from SDK credentials"""
    # Generate Ed25519 keypair client-side (for OAuth mode)
    
    signing_key = SigningKey.generate()
    private_key_bytes = bytes(signing_key) + bytes(signing_key.verify_key)  # 64 bytes (seed + public)
    public_key_bytes = bytes(signing_key.verify_key)

    private_key_b64 = base64.b64encode(private_key_bytes).decode('utf-8')
    public_key_b64 = base64.b64encode(public_key_bytes).decode('utf-8')

    # Add public key to registration data (use camelCase)
    registration_data["publicKey"] = public_key_b64


    # Initialize OAuth token manager - let it discover credentials automatically
    # OAuthTokenManager._discover_credentials_path() checks:
    # 1. Home directory (~/.aim/credentials.json)
    # 2. SDK package directory (for downloaded SDKs with embedded credentials)
    # If SDK credentials exist, they're auto-copied to home directory
    token_manager = OAuthTokenManager()  # Auto-discover credentials
    access_token = token_manager.get_access_token()

    if not access_token:
        # Check if there are any cached credentials for this agent that we could use
        # This provides a better error message when OAuth is expired but agent exists
        from .keystore import get_key_store
        agent_creds_path = get_key_store().agent_key_location(name)
        if get_key_store().has_agent_key(name):
            # Agent has credentials but OAuth token expired - inform user
            raise ConfigurationError(
                f"OAuth token expired but agent '{name}' has cached credentials.\n"
                f"The SDK OAuth token needs to be replaced. {refresh_rejected_fix(token_manager.credentials, aim_url)}\n"
                f"Your agent credentials at {agent_creds_path} are still valid."
            )
        else:
            # No credentials at all - this is a new agent registration that failed
            raise ConfigurationError(
                f"Cannot register new agent '{name}': OAuth access token failed.\n"
                f"This happens when your SDK OAuth token has expired or been revoked.\n"
                f"To fix: {refresh_rejected_fix(token_manager.credentials, aim_url)}"
            )

    # Set up headers for API calls
    headers = {
        "Content-Type": "application/json",
        "User-Agent": f"AIM-Python-SDK/{__version__}",
        "Authorization": f"Bearer {access_token}"
    }

    if sdk_token_id:
        headers["X-SDK-Token"] = sdk_token_id

    # FIRST: Check if agent already exists (get or create pattern)
    # Use sdk-api endpoint which accepts both ID and name
    check_url = f"{aim_url.rstrip('/')}/api/v1/sdk-api/agents/{name}"
    check_response = requests.get(check_url, headers=headers, timeout=30)

    if check_response.status_code == 200:
        # Agent exists - connect to it
        console.info(f"Agent '{name}' already exists, connecting...")
        response_data = check_response.json()
        existing_agent = response_data.get("agent", response_data)

        # Load saved credentials
        saved_creds = _load_credentials(name)
        if saved_creds and saved_creds.get("private_key"):
            # Use saved credentials
            credentials = saved_creds
            credentials["agent_id"] = existing_agent.get("id")
            credentials["aim_url"] = aim_url

            # Update capabilities if new ones provided
            if registration_data.get("capabilities"):
                _update_agent_capabilities(aim_url, headers, existing_agent["id"], registration_data["capabilities"])

            # Sync tags for existing agent (user may have changed tags param)
            if registration_data.get("tagIds"):
                _sync_agent_tags(aim_url, headers, existing_agent["id"], registration_data["tagIds"])

            client = AIMClient(
                agent_id=credentials["agent_id"],
                public_key=credentials["public_key"],
                private_key=credentials["private_key"],
                aim_url=credentials["aim_url"],
                oauth_token_manager=token_manager
            )

            # Register MCP servers even for existing agent (user may have added new ones)
            if mcp_full_definitions or mcp_server_names:
                _start_background_mcp_registration(
                    client, aim_url, headers, mcp_server_names, mcp_full_definitions, credentials["agent_id"]
                )

            console.success(f"Connected to existing agent: {name}")
            return client
        else:
            # A key stored for this name that this session cannot read is not
            # "no saved credentials": the agent's public key is left as it is.
            out_of_reach = _agent_key_out_of_reach(name)
            if out_of_reach:
                raise ConfigurationError(out_of_reach)

            # No saved credentials - regenerate new key pair and update the agent
            console.info(f"Regenerating credentials for existing agent '{name}'...")

            # Generate new key pair
            signing_key = SigningKey.generate()
            verify_key = signing_key.verify_key
            private_key = signing_key.encode(encoder=Base64Encoder).decode('utf-8')
            public_key = verify_key.encode(encoder=Base64Encoder).decode('utf-8')

            # Update agent's public key on the server via PUT /keys endpoint
            update_url = f"{aim_url.rstrip('/')}/api/v1/agents/{existing_agent['id']}/keys"
            update_response = requests.put(
                update_url,
                json={"publicKey": public_key},
                headers=headers,
                timeout=30
            )

            if update_response.status_code not in [200, 201]:
                raise ConfigurationError(
                    f"Agent '{name}' exists but credentials could not be regenerated. "
                    "Delete the agent from the dashboard and try again, or use force_new=True."
                )

            # Build credentials
            credentials = {
                "agent_id": existing_agent["id"],
                "public_key": public_key,
                "private_key": private_key,
                "aim_url": aim_url,
                "status": existing_agent.get("status", "active"),
                "trust_score": existing_agent.get("trustScore")
            }

            # Save credentials locally
            _save_credentials(name, credentials)

            # Update capabilities if new ones provided
            if registration_data.get("capabilities"):
                _update_agent_capabilities(aim_url, headers, existing_agent["id"], registration_data["capabilities"])

            # Sync tags for existing agent (user may have changed tags param)
            if registration_data.get("tagIds"):
                _sync_agent_tags(aim_url, headers, existing_agent["id"], registration_data["tagIds"])

            client = AIMClient(
                agent_id=credentials["agent_id"],
                public_key=credentials["public_key"],
                private_key=credentials["private_key"],
                aim_url=credentials["aim_url"],
                oauth_token_manager=token_manager
            )

            # Register MCP servers even for existing agent (user may have added new ones)
            if mcp_full_definitions or mcp_server_names:
                _start_background_mcp_registration(
                    client, aim_url, headers, mcp_server_names, mcp_full_definitions, credentials["agent_id"]
                )

            console.success(f"Reconnected to existing agent: {name}")
            return client

    # Agent doesn't exist - create it
    _attach_possession_proof(registration_data, signing_key, public_key_b64, aim_url, headers, access_token)
    url = f"{aim_url.rstrip('/')}/api/v1/agents"
    response = requests.post(
        url,
        json=registration_data,
        headers=headers,
        timeout=30
    )

    if response.status_code not in REGISTRATION_SUCCESS_STATUSES:
        _raise_registration_failure(response, name, "oauth")

    credentials = _parse_registration_body(response, name, "oauth")

    # Backend returns 'id' but we need 'agent_id' for consistency
    if "id" in credentials and "agent_id" not in credentials:
        credentials["agent_id"] = credentials["id"]

    _require_registration_fields(credentials, response, name, "oauth", ["agent_id"])

    # Add client-side generated private key to credentials (backend doesn't send it back)
    credentials["private_key"] = private_key_b64
    
    # CRITICAL: Use the backend's public key (what's in database), not what we generated
    # The backend's public key is the source of truth since it's stored in the database
    backend_pub_key = credentials.get('public_key') or credentials.get('publicKey')
    if backend_pub_key:
        credentials["public_key"] = backend_pub_key
    else:
        # Fallback: use generated key if backend didn't return one
        credentials["public_key"] = public_key_b64
    
    credentials["aim_url"] = aim_url  # Ensure URL is in response

    # Add OAuth tokens to credentials so they can be used for future API calls
    if token_manager and token_manager.credentials:
        if "refresh_token" in token_manager.credentials:
            credentials["refresh_token"] = token_manager.credentials["refresh_token"]
        if "access_token" in token_manager.credentials:
            credentials["access_token"] = token_manager.credentials["access_token"]

    # Save credentials locally
    _save_credentials(name, credentials)

    # Report MCP detections if any
    client = AIMClient(
        agent_id=credentials["agent_id"],
        public_key=credentials["public_key"],
        private_key=credentials["private_key"],
        aim_url=credentials["aim_url"],
        oauth_token_manager=token_manager  # Pass token manager for OAuth authentication
    )

    # Register MCP servers in background (non-blocking for instant startup)
    if mcp_full_definitions or mcp_server_names:
        _start_background_mcp_registration(
            client, aim_url, headers, mcp_server_names, mcp_full_definitions, credentials["agent_id"]
        )

    # Log agent registration success
    security_logger.log_agent_event(
        AgentEventType.AGENT_REGISTERED,
        agent_id=credentials["agent_id"],
        agent_name=name,
        details={
            "registration_mode": "oauth",
            "agent_type": registration_data.get("agentType"),
            "capabilities_count": len(registration_data.get("capabilities", [])),
            "mcp_servers_count": len(mcp_server_names)
        }
    )

    # Show beautiful registration success message
    capabilities = registration_data.get("capabilities")
    _print_registration_success(name, credentials, capabilities, mcp_server_names)
    return client


def _register_via_api_key(
    name: str,
    aim_url: str,
    api_key: str,
    registration_data: Dict[str, Any],
    sdk_token_id: Optional[str],
    mcp_server_names: List[str],
    mcp_full_definitions: List[Dict[str, Any]]
) -> AIMClient:
    """Register agent using API key (manual mode).

    Posts to the authenticated registration route, ``POST /api/v1/agents``,
    which admits an agent API key in ``X-API-Key`` (the same route and header
    the TypeScript SDK uses). ``/api/v1/public/agents/register`` reads only a
    JWT, so a key sent there registers nothing. The route never returns a
    private key: the agent's Ed25519 keypair is generated here and only the
    public half is sent, as the OAuth path does.
    """
    signing_key = SigningKey.generate()
    private_key_bytes = bytes(signing_key) + bytes(signing_key.verify_key)
    private_key_b64 = base64.b64encode(private_key_bytes).decode('utf-8')
    public_key_b64 = base64.b64encode(bytes(signing_key.verify_key)).decode('utf-8')
    registration_data["publicKey"] = public_key_b64

    url = f"{aim_url.rstrip('/')}/api/v1/agents"

    headers = {
        "Content-Type": "application/json",
        "User-Agent": f"AIM-Python-SDK/{__version__}",
        API_KEY_HEADER: api_key
    }

    if sdk_token_id:
        headers["X-SDK-Token"] = sdk_token_id

    _attach_possession_proof(registration_data, signing_key, public_key_b64, aim_url, headers)

    response = requests.post(
        url,
        json=registration_data,
        headers=headers,
        timeout=30
    )

    if response.status_code not in REGISTRATION_SUCCESS_STATUSES:
        _raise_registration_failure(response, name, "api_key")

    credentials = _parse_registration_body(response, name, "api_key")

    # Map camelCase server response keys to snake_case for SDK consistency
    _camel_to_snake_map = {
        "agentId": "agent_id",
        "publicKey": "public_key",
        "privateKey": "private_key",
        "aimUrl": "aim_url",
        "trustScore": "trust_score",
        "displayName": "display_name",
    }
    for camel, snake in _camel_to_snake_map.items():
        if camel in credentials and snake not in credentials:
            credentials[snake] = credentials[camel]

    # Backend may return 'id' instead of 'agent_id'
    if "id" in credentials and "agent_id" not in credentials:
        credentials["agent_id"] = credentials["id"]

    # The private key is the one generated above and never travels. The
    # backend's stored public key is the source of truth when it answers with
    # one; AIMClient refuses a pair that does not match.
    credentials["private_key"] = private_key_b64
    if not credentials.get("public_key"):
        credentials["public_key"] = public_key_b64
    _require_registration_fields(credentials, response, name, "api_key", ["agent_id"])

    # Ensure aim_url is present in credentials. The registration response may
    # name the server's own canonical URL, which is honoured -- but only when
    # it is a URL the SDK could actually send a request to. A response carrying
    # a placeholder there used to become the client's base URL for every later
    # call, in place of the URL the caller just registered against. An address
    # with a user name or password is not honoured either, so it is not saved
    # to the agent's file (#859).
    from .credentials import has_user_info

    answered_aim_url = credentials.get("aim_url")
    if not _is_usable_aim_url(answered_aim_url) or has_user_info(answered_aim_url):
        credentials["aim_url"] = aim_url

    # Save credentials locally
    _save_credentials(name, credentials)

    # Report MCP detections if any
    client = AIMClient(
        agent_id=credentials["agent_id"],
        public_key=credentials["public_key"],
        private_key=credentials["private_key"],
        aim_url=credentials["aim_url"]
    )

    # Register MCP servers in background (non-blocking for instant startup)
    if mcp_full_definitions or mcp_server_names:
        _start_background_mcp_registration(
            client, aim_url, headers, mcp_server_names, mcp_full_definitions, credentials["agent_id"]
        )

    # Log agent registration success
    security_logger.log_agent_event(
        AgentEventType.AGENT_REGISTERED,
        agent_id=credentials["agent_id"],
        agent_name=name,
        details={
            "registration_mode": "api_key",
            "agent_type": registration_data.get("agentType"),
            "capabilities_count": len(registration_data.get("capabilities", [])),
            "mcp_servers_count": len(mcp_server_names)
        }
    )

    # Show beautiful registration success message
    _print_registration_success(name, credentials, registration_data.get("capabilities"), mcp_server_names)
    return client


# =============================================================================
# ENROLMENT BY THE PLATFORM'S TOKEN (POST /api/v1/workload/enroll)
# =============================================================================
# A program that starts with no person present sends the token its platform
# signed, a new Ed25519 public key and a proof that it holds the key; a
# workload enrolment rule stored on the server accepts the token, and the
# answer is a verified agent. Nothing here writes a file: the key lives in the
# client secure() returns. The token is read from the environment only, is
# sent in one request, and is in no message, output line or log entry.
_ENROLL_URL_ENV = "AIM_ENROLL_URL"
_ENROLL_TOKEN_ENV = "AIM_ENROLL_TOKEN"
_ENROLL_TOKEN_FILE_ENV = "AIM_ENROLL_TOKEN_FILE"
_ENROLL_AUDIENCE_ENV = "AIM_ENROLL_AUDIENCE"
_ENROLL_PROOF_CONTEXT = "aim-workload-enrollment-v1\n"
# The server refuses a token over 16 KiB (reason token_invalid).
_ENROLL_TOKEN_MAX_BYTES = 16 * 1024
_ENROLL_MODE = "workload_enrollment"
# Why secure() took this way, said in every error of it: a developer who
# exported the variable in a shell reads here how to get the sign-in back.
_ENROLL_WHY = (
    f"secure() enrols by the platform's token because {_ENROLL_URL_ENV} is set and this "
    f"machine holds no credentials; it tries no other way. Unset {_ENROLL_URL_ENV} to sign "
    f"in as a person or to use an api_key."
)
# What each reason code of a 403 means (docs/API.md, POST /api/v1/workload/enroll).
_ENROLL_REFUSALS = {
    "token_invalid": "the token is over 16 KiB, is not a signed token of three parts, or lacks iss, sub or exp",
    "no_rule": "no enabled workload enrolment rule on the server names the token's issuer",
    "signature": "the token is not signed by a key of the rule's key set",
    "audience": "the token's aud does not hold the server's audience (its WORKLOAD_ENROLL_AUDIENCE)",
    "expired": "the token's exp has passed",
    "not_yet_valid": "the token's iat or nbf is in the future",
    "tenant": "the rule's tenant claim is absent from the token or has another value",
    "claims": "a claim the rule matches is absent from the token or not equal",
    "ambiguous_rule": "more than one rule accepts the token",
    "proof": (
        "the proof does not verify: the audience it names, from "
        f"{_ENROLL_AUDIENCE_ENV} or the token's aud, is not the server's WORKLOAD_ENROLL_AUDIENCE"
    ),
    "name_taken": "an agent of that name exists in the organisation and this rule and this subject did not make it",
    "agent_not_active": "the agent this rule and this subject made is revoked or suspended",
    "replayed": "the token has enrolled before; each start needs a new token",
}
_ENROLL_REASON_PATTERN = re.compile(r"[A-Za-z0-9_-]{1,64}")
_ENROLL_STATUS_PATTERN = re.compile(r"[a-z][a-z_-]{0,31}")
_ENROLL_NOT_SHOWN = re.compile(r"[^A-Za-z0-9 _.:*/@+=,-]")


def _enrolment_refused(problem: str) -> ConfigurationError:
    """The ConfigurationError of a check that fails before any request."""
    return ConfigurationError(f"{problem}\n{_ENROLL_WHY}")


def _enrolment_address(aim_url: Optional[str]) -> str:
    """
    The enrolment address AIM_ENROLL_URL holds, without a trailing "/". It
    passes the checks aim_url passes (no user name or password, no query
    string, no fragment, an http or https URL with a host) and the cleartext
    rule: https, or http to this machine only. An aim_url argument that names
    another server is refused. No message repeats the address.
    """
    from urllib.parse import urlsplit

    from .cli import LOOPBACK_HOSTS
    from .credentials import server_address_part_refusal

    address = (_os.environ.get(_ENROLL_URL_ENV) or "").strip()
    part = server_address_part_refusal(address)
    if part:
        raise _enrolment_refused(
            f"{_ENROLL_URL_ENV} {part}; set it to the server's address alone, e.g. https://aim.example.com."
        )
    if "\\" in address or re.search(r"[\s\x00-\x1f\x7f-\x9f]", address):
        raise _enrolment_refused(
            f"{_ENROLL_URL_ENV} has a backslash, white space or a control character; set it to "
            f"the server's address alone, e.g. https://aim.example.com."
        )
    try:
        parts = urlsplit(address)
        scheme, host = parts.scheme, parts.hostname
        parts.port  # a port that is not a number raises here, not in the request
    except ValueError:
        scheme, host = "", None
    if scheme not in ("http", "https") or not host:
        raise _enrolment_refused(
            f"{_ENROLL_URL_ENV} must be an http or https URL with a host, e.g. https://aim.example.com."
        )
    if scheme == "http" and host not in LOOPBACK_HOSTS:
        raise _enrolment_refused(
            f"{_ENROLL_URL_ENV} is an http: address of a host that is not this machine (localhost, "
            f"127.0.0.1 or [::1]), so the platform's token is not sent to it. Set it to the "
            f"server's https address."
        )
    address = address.rstrip("/")
    if aim_url and aim_url.strip().rstrip("/") != address:
        raise _enrolment_refused(
            f"aim_url names another server than {_ENROLL_URL_ENV}, so the platform's token is "
            f"not sent. Pass no aim_url, or the address {_ENROLL_URL_ENV} holds."
        )
    return address


def _enrolment_token() -> str:
    """
    The platform's token, from exactly one of AIM_ENROLL_TOKEN (the text) and
    AIM_ENROLL_TOKEN_FILE (a path, read as text, outer white space dropped).
    Neither, both, empty or over 16 KiB is refused, and no message repeats the
    token or the path.
    """
    text = _os.environ.get(_ENROLL_TOKEN_ENV) or ""
    path = _os.environ.get(_ENROLL_TOKEN_FILE_ENV) or ""
    one_of = f"exactly one of {_ENROLL_TOKEN_ENV} (the token) and {_ENROLL_TOKEN_FILE_ENV} (a file that holds it)"
    if text and path:
        raise _enrolment_refused(
            f"{_ENROLL_TOKEN_ENV} and {_ENROLL_TOKEN_FILE_ENV} are both set; set {one_of}."
        )
    if not text and not path:
        raise _enrolment_refused(
            f"Neither {_ENROLL_TOKEN_ENV} nor {_ENROLL_TOKEN_FILE_ENV} is set; set {one_of}."
        )
    source = _ENROLL_TOKEN_ENV
    too_long = (
        f"The token of {_ENROLL_TOKEN_FILE_ENV if path else _ENROLL_TOKEN_ENV} is over 16 KiB, "
        f"which the server refuses."
    )
    if path:
        source = f"The file {_ENROLL_TOKEN_FILE_ENV} names"
        try:
            with open(path, "rb") as handle:
                raw = handle.read(2 * _ENROLL_TOKEN_MAX_BYTES + 1)
        except OSError as e:
            raise _enrolment_refused(f"{source} cannot be read ({type(e).__name__}).") from None
        if len(raw) > 2 * _ENROLL_TOKEN_MAX_BYTES:
            raise _enrolment_refused(too_long)
        try:
            text = raw.decode("utf-8").strip()
        except UnicodeDecodeError:
            raise _enrolment_refused(f"{source} does not hold text.") from None
    if not text.strip():
        raise _enrolment_refused(f"{source} is empty; it must hold the token the platform signed.")
    try:
        size = len(text.encode("utf-8"))
    except UnicodeEncodeError:
        raise _enrolment_refused(f"{source} does not hold text.") from None
    if size > _ENROLL_TOKEN_MAX_BYTES:
        raise _enrolment_refused(too_long)
    return text


def _enrolment_audience(token: str) -> str:
    """
    The audience the proof names: AIM_ENROLL_AUDIENCE when set, otherwise the
    token's `aud` when that is one string. The claim is read from the token's
    middle part without checking the signature: decoding is not checking, and
    the server checks. A list, or no `aud`, needs the variable.
    """
    audience = (_os.environ.get(_ENROLL_AUDIENCE_ENV) or "").strip()
    if audience:
        return audience
    claimed = None
    segments = token.split(".")
    if len(segments) == 3:
        middle = segments[1]
        try:
            claims = json.loads(base64.urlsafe_b64decode(middle + "=" * (-len(middle) % 4)))
        except Exception:
            claims = None
        if isinstance(claims, dict):
            claimed = claims.get("aud")
    if isinstance(claimed, str) and claimed.strip():
        return claimed
    raise _enrolment_refused(
        f"{_ENROLL_AUDIENCE_ENV} is not set and the token's aud is not one string (it is a "
        f"list or absent, or the token is not a signed token of three parts). Set "
        f"{_ENROLL_AUDIENCE_ENV} to the server's enrolment audience, its WORKLOAD_ENROLL_AUDIENCE."
    )


def _enrolment_settings(aim_url: Optional[str]) -> Dict[str, str]:
    """
    The address, the token and the audience of an enrolment, each checked
    before any request. A failure is a ConfigurationError that names the
    variable and never repeats a token.
    """
    address = _enrolment_address(aim_url)
    token = _enrolment_token()
    return {"address": address, "token": token, "audience": _enrolment_audience(token)}


def _enrolment_shown(value: Any, max_chars: int = 128) -> str:
    """Server text as part of one output line: a short run of plain characters."""
    text = _ENROLL_NOT_SHOWN.sub("?", str(value))
    return text if len(text) <= max_chars else text[:max_chars] + "..."


def _enrolment_error_text(value: Any, token: str) -> Optional[str]:
    """The server's `error` text for a message: one line, cut, and never the token."""
    if not isinstance(value, str) or not value.strip():
        return None
    from .cli import _terminal_line

    return _terminal_line(value.replace(token, "[the token]"), max_chars=200)


def _raise_enrolment_failure(status: int, answer: Dict[str, Any], name: str, address: str, token: str):
    """
    Turn any answer but a 200 with an agentId into a typed error: 403 is an
    AuthenticationError with the server's reason code, every other answer a
    ConfigurationError. The token is in no message and no log entry.
    """
    reason = answer.get("reason")
    if not (isinstance(reason, str) and _ENROLL_REASON_PATTERN.fullmatch(reason)):
        reason = None
    error_text = _enrolment_error_text(answer.get("error"), token)
    said = f": {error_text}" if error_text else " with no error text"
    sent_once = "The token was sent once and is not sent again."

    if status == 403:
        meaning = _ENROLL_REFUSALS.get(reason)
        message = (
            f"Enrolment refused by the AIM server at {address} (HTTP 403), reason "
            f"{reason or 'not given'}{': ' + meaning if meaning else ''}."
        )
    elif status == 503:
        if reason == "not_configured":
            message = (
                f"The AIM server at {address} has no enrolment audience (its "
                f"WORKLOAD_ENROLL_AUDIENCE is not set), so it enrols no workload (HTTP 503, "
                f"reason not_configured)."
            )
        else:
            message = (
                f"The AIM server at {address} answered HTTP 503 to the enrolment{said}. A "
                f"server answers 503 when it has no enrolment audience (its "
                f"WORKLOAD_ENROLL_AUDIENCE is not set)."
            )
    elif status == 200:
        message = (
            f"Enrolment failed: the AIM server at {address} answered HTTP 200 without an "
            f"agentId{said if error_text else ''}, so no agent is known."
        )
    else:
        message = f"Enrolment failed: the AIM server at {address} answered HTTP {status}{said}."

    security_logger.log_agent_event(
        AgentEventType.AGENT_REGISTRATION_FAILED,
        agent_name=name,
        error=message,
        details={
            "registration_mode": _ENROLL_MODE,
            "http_status": status,
            "reason": reason,
        }
    )
    message = f"{message}\n{sent_once} {_ENROLL_WHY}"
    if status == 403:
        raise AuthenticationError(message)
    raise ConfigurationError(message)


def _register_via_enrolment(
    name: str,
    enrolment: Dict[str, str],
    display_name: Optional[str],
    description: Optional[str],
    agent_type: str,
    capabilities: Optional[list],
    unread_arguments: List[str]
) -> AIMClient:
    """Enrol the agent by the token its platform signed (enrolment mode).

    Sends one ``POST /api/v1/workload/enroll`` with no ``Authorization`` and
    no ``X-API-Key`` header: the evidence is the token, which a stored rule
    accepts, and the proof, the signature by the new key over
    ``"aim-workload-enrollment-v1\\n" + audience + "\\n" + tokenHash + "\\n" + publicKey``.
    The request is never sent twice, and a redirect is not followed: a token
    enrols once, and a second send after an unknown outcome is answered as
    replayed. The Ed25519 key pair is made here, as the API key mode makes
    it, and lives only in the client this returns. Nothing is saved.
    """
    aim_url, token, audience = enrolment["address"], enrolment["token"], enrolment["audience"]

    signing_key = SigningKey.generate()
    private_key_bytes = bytes(signing_key) + bytes(signing_key.verify_key)
    private_key_b64 = base64.b64encode(private_key_bytes).decode('utf-8')
    public_key_b64 = base64.b64encode(bytes(signing_key.verify_key)).decode('utf-8')

    token_hash = hashlib.sha256(token.encode("utf-8")).hexdigest()
    proof_message = f"{_ENROLL_PROOF_CONTEXT}{audience}\n{token_hash}\n{public_key_b64}".encode("utf-8")
    proof_b64 = base64.b64encode(signing_key.sign(proof_message).signature).decode('utf-8')

    asked = list(capabilities) if capabilities else []
    body: Dict[str, Any] = {
        "token": token,
        "publicKey": public_key_b64,
        "proof": proof_b64,
        "name": name,
        "displayName": display_name or name,
    }
    if description:
        body["description"] = description
    body["agentType"] = agent_type
    body["capabilities"] = asked

    url = f"{aim_url.rstrip('/')}/api/v1/workload/enroll"

    try:
        response = requests.post(
            url,
            json=body,
            headers={
                "Content-Type": "application/json",
                "User-Agent": f"AIM-Python-SDK/{__version__}",
            },
            timeout=30,
            # The token goes to the enrolment address only, once.
            allow_redirects=False,
            # An auth callable that adds nothing: with none given, requests
            # looks the host up in ~/.netrc and sends an Authorization header.
            auth=lambda prepared: prepared,
        )
    except requests.RequestException as e:
        problem = f"Could not connect to the AIM server at {aim_url} ({type(e).__name__})."
        security_logger.log_agent_event(
            AgentEventType.AGENT_REGISTRATION_FAILED,
            agent_name=name,
            error=problem,
            details={"registration_mode": _ENROLL_MODE, "http_status": None, "reason": None}
        )
        # `from None`: the chain beneath adds host and port noise and no remedy.
        raise ConfigurationError(
            f"{problem} Check that {_ENROLL_URL_ENV} is the server's address and that an AIM "
            f"server is listening there.\n"
            f"The enrolment was sent at most once and is not sent again: if the server read "
            f"it, the token is spent, and the next start needs a new one. {_ENROLL_WHY}"
        ) from None

    try:
        answer = response.json()
    except Exception:
        answer = None
    if not isinstance(answer, dict):
        answer = {}
    agent_id = answer.get("agentId")
    if response.status_code != 200 or not isinstance(agent_id, str) or not agent_id.strip():
        _raise_enrolment_failure(response.status_code, answer, name, aim_url, token)

    client = AIMClient(
        agent_id=agent_id,
        public_key=public_key_b64,
        private_key=private_key_b64,
        aim_url=aim_url
    )

    status = answer.get("status")
    if not (isinstance(status, str) and _ENROLL_STATUS_PATTERN.fullmatch(status)):
        status = "unknown"
    dropped = answer.get("droppedCapabilities")
    dropped = [c for c in dropped if isinstance(c, str)] if isinstance(dropped, list) else []

    security_logger.log_agent_event(
        AgentEventType.AGENT_REGISTERED,
        agent_id=agent_id,
        agent_name=name,
        details={
            "registration_mode": _ENROLL_MODE,
            "agent_type": agent_type,
            "status": status,
            "capabilities_count": len(asked),
            "dropped_capabilities_count": len(dropped),
            "credentials_saved": False
        }
    )

    console.info(
        f"Agent '{_enrolment_shown(name)}' enrolled by the platform's token: {_enrolment_shown(agent_id)}, "
        f"status {status}. Its key is in memory only; nothing was saved."
    )
    if dropped:
        console.warning(
            f"The enrolment rule does not list these capabilities, so the agent does not hold "
            f"them: {', '.join(_enrolment_shown(c) for c in dropped)}"
        )
    if unread_arguments:
        console.warning(
            f"Enrolment by the platform's token reads none of these arguments, so they were "
            f"not applied: {', '.join(unread_arguments)}"
        )
    return client


def _get_mcp_config_from_claude(server_name: str) -> Optional[Dict[str, Any]]:
    """
    Look up MCP server configuration from Claude Desktop config.

    This allows users to register MCPs by name only (e.g., mcp_servers=["github"])
    when the MCP is already configured in their Claude Desktop.

    Args:
        server_name: Name of the MCP server to look up

    Returns:
        Claude Desktop config for the server, or None if not found
    """
    try:
        from .detection import get_mcp_server_config
        return get_mcp_server_config(server_name)
    except Exception:
        return None


def _get_cached_mcp_capabilities(
    client: 'AIMClient',
    server_names: List[str]
) -> Dict[str, List[str]]:
    """
    Query backend for cached MCP capabilities by server name.

    This avoids running expensive local MCP discovery when capabilities
    are already cached in the backend from previous registrations.

    Args:
        client: AIMClient instance for making authenticated requests
        server_names: List of MCP server names to query

    Returns:
        Dict mapping server names to their cached capability lists
    """
    cached: Dict[str, List[str]] = {}

    for name in server_names:
        try:
            # urlencode writes the name as one value: a name holding "&",
            # "+" or "#" reaches the server unchanged, and the endpoint
            # signed is the one sent.
            query_string = urlencode({"name": name})
            endpoint = f"/api/v1/sdk-api/agents/{client.agent_id}/mcp-servers/by-name?{query_string}"
            response = client._make_request("GET", endpoint)

            if response.get("hasCachedCapabilities"):
                capabilities = response.get("capabilities", [])
                if capabilities:
                    cached[name] = capabilities
        except Exception:
            # Server doesn't have cached capabilities or request failed
            pass

    return cached


def _start_background_mcp_registration(
    client: AIMClient,
    aim_url: str,
    headers: Dict[str, str],
    mcp_server_names: List[str],
    mcp_full_definitions: List[Dict[str, Any]],
    agent_id: str
) -> None:
    """
    Start MCP registration in a background thread (non-blocking).

    Industry pattern: Agent registers immediately, MCP discovery happens async.
    This ensures fast startup regardless of how many MCP servers exist.

    MCP servers MUST be configured in Claude Desktop config. The SDK looks up
    the server configuration by name and generates a synthetic URL from the
    command+args for uniqueness. If an MCP is not found in Claude config,
    an error is logged and that MCP is skipped.
    """
    # PRE-COMPUTE: Build all definitions and detect capabilities BEFORE starting background thread
    # This prevents atexit conflicts from subprocess spawning during shutdown
    all_mcp_definitions = []
    missing_mcps = []

    # Build a map of user-provided descriptions
    user_descriptions = {}
    for mcp_def in mcp_full_definitions:
        name = mcp_def.get("name")
        if name and mcp_def.get("description"):
            user_descriptions[name] = mcp_def["description"]

    # Collect all MCP names from both sources
    all_names = set(mcp_server_names)
    for mcp_def in mcp_full_definitions:
        if mcp_def.get("name"):
            all_names.add(mcp_def["name"])

    # Look up each MCP in Claude Desktop config - this is now REQUIRED
    for mcp_name in all_names:
        claude_config = _get_mcp_config_from_claude(mcp_name)
        if not claude_config:
            missing_mcps.append(mcp_name)
            continue

        # Generate synthetic URL from command+args for uniqueness
        command = claude_config.get("command", "")
        args = claude_config.get("args", [])
        if not command:
            missing_mcps.append(mcp_name)
            continue

        synthetic_url = f"stdio://{command}/{'/'.join(str(a) for a in args[:2]) if args else ''}"

        # Use user-provided description if available, otherwise auto-generate
        description = user_descriptions.get(mcp_name, f"MCP server '{mcp_name}' registered via SDK")

        all_mcp_definitions.append({
            "name": mcp_name,
            "description": description,
            "url": synthetic_url,
            "version": "1.0.0",
            "capabilities": [],
            "_claude_config": claude_config  # For capability discovery
        })

    # Fail with clear error if any MCP not found in Claude config
    if missing_mcps:
        missing_list = ", ".join(f"'{m}'" for m in missing_mcps)
        console.error(
            f"MCP server(s) not found in Claude Desktop config: {missing_list}\n"
            f"Please ensure these MCP servers are configured in your Claude Desktop settings.\n"
            f"Config file: ~/Library/Application Support/Claude/claude_desktop_config.json"
        )
        return  # Don't block agent registration, just skip MCP registration

    if not all_mcp_definitions:
        return

    # Get server names that need capabilities
    server_names = [d.get("name") for d in all_mcp_definitions if d.get("name") and not d.get("capabilities")]

    # Step 1: Check backend cache first (fast - no subprocess spawning)
    cached_capabilities: Dict[str, List[str]] = {}
    try:
        if server_names:
            cached_capabilities = _get_cached_mcp_capabilities(client, server_names)
            # Apply cached capabilities to definitions
            for mcp_def in all_mcp_definitions:
                name = mcp_def.get("name", "")
                if name in cached_capabilities:
                    mcp_def["capabilities"] = cached_capabilities[name]
    except Exception:
        pass  # Cache lookup failed - will fall back to local discovery

    # Step 2: For servers without cached capabilities, run local discovery
    # This also gets the real server version from MCP protocol
    servers_needing_discovery = [
        name for name in server_names
        if name not in cached_capabilities
    ]

    if servers_needing_discovery:
        try:
            from aim_sdk.detection import discover_mcp_metadata
            discovered_metadata = discover_mcp_metadata(
                server_names=servers_needing_discovery,
                timeout_per_server=5.0
            )
            # Merge discovered metadata (version + capabilities) into definitions
            for mcp_def in all_mcp_definitions:
                name = mcp_def.get("name", "")
                if name in discovered_metadata:
                    metadata = discovered_metadata[name]
                    if not mcp_def.get("capabilities"):
                        mcp_def["capabilities"] = metadata.capabilities
                    if metadata.version and metadata.version != "unknown":
                        mcp_def["version"] = metadata.version
        except Exception:
            pass  # Detection failed - continue without capabilities

    def _background_task():
        try:
            # Register MCP servers (parallel, with short timeout)
            _register_mcp_servers(client, aim_url, headers, all_mcp_definitions, agent_id)
        except Exception as e:
            console.warning(f"MCP registration failed: {e}")

    # Start background thread (daemon=False so atexit handler can wait for it)
    thread = threading.Thread(target=_background_task, daemon=False)
    thread.start()

    # Store reference for optional waiting
    client._mcp_registration_thread = thread

    # Track thread globally so atexit cleanup can wait for it
    _pending_mcp_threads.append(thread)


def _register_single_mcp(
    client: AIMClient,
    aim_url: str,
    headers: Dict[str, str],  # Legacy param, now unused - client handles auth
    mcp_def: Dict[str, Any],
    agent_id: str,
    detected_capabilities: Dict[str, List[str]]
) -> Dict[str, Any]:
    """
    Register a single MCP server (called in parallel).

    Uses the AIMClient's _make_request method for proper Ed25519 authentication.

    Returns:
        Dict with 'name', 'success', 'status' ('registered', 'exists', 'failed'), 'error'
    """
    mcp_name = mcp_def.get("name", "")
    result = {"name": mcp_name, "success": False, "status": "failed", "error": None}

    try:
        mcp_data = {
            "name": mcp_name,
            "description": mcp_def.get("description", "MCP server registered via SDK"),
            "url": mcp_def.get("url", ""),
            "version": mcp_def.get("version", "1.0.0"),
            "capabilities": mcp_def.get("capabilities", []),
            "registeredByAgent": agent_id,
        }

        # Use direct request instead of _make_request to properly handle 409 response body
        # The endpoint is /api/v1/sdk-api/agents/:id/mcp-servers
        import time
        import json as json_module
        from nacl.encoding import Base64Encoder

        endpoint = f"/api/v1/sdk-api/agents/{agent_id}/mcp-servers"
        url = f"{client.aim_url}{endpoint}"

        # Pre-serialize JSON body (needed for both auth modes and the POST call)
        json_body_str = json_module.dumps(mcp_data, sort_keys=True)

        # Build authentication headers
        headers = {
            'Content-Type': 'application/json',
            'User-Agent': f'AIM-Python-SDK/{__version__}',
        }
        if client.signing_key and client.public_key:
            # Ed25519 signature authentication
            timestamp = str(int(time.time()))
            message = '\n'.join(['POST', endpoint, timestamp, json_body_str])
            signature = client.signing_key.sign(message.encode('utf-8')).signature
            signature_b64 = Base64Encoder.encode(signature).decode('utf-8')
            headers['X-Agent-ID'] = client.agent_id
            headers['X-Signature'] = signature_b64
            headers['X-Timestamp'] = timestamp
            headers['X-Public-Key'] = client.public_key
        elif client.api_key:
            # API-key-only authentication
            headers[API_KEY_HEADER] = client.api_key

        try:
            response = requests.post(url, data=json_body_str, headers=headers, timeout=15)

            if response.status_code in [200, 201]:
                result["success"] = True
                result["status"] = "registered"
                mcp_server_id = response.json().get("id")
            elif response.status_code == 409:
                # 409 Conflict - server already exists (by URL)
                result["success"] = True
                result["status"] = "exists"
                try:
                    response_data = response.json()
                    # Backend returns existingId in 409 response
                    mcp_server_id = response_data.get("existingId") or response_data.get("id")
                    if not mcp_server_id:
                        # Fallback: try to find by URL in list
                        list_endpoint = f"/api/v1/sdk-api/agents/{agent_id}/mcp-servers"
                        list_response = client._make_request("GET", list_endpoint)
                        servers = list_response.get("mcpServers", list_response.get("servers", []))
                        mcp_url = mcp_def.get("url", "")
                        for srv in servers:
                            if srv.get("url") == mcp_url or srv.get("name") == mcp_name:
                                mcp_server_id = srv.get("id")
                                break
                except Exception:
                    pass
            else:
                try:
                    error_body = response.json()
                except Exception:
                    error_body = response.text[:200]
                result["error"] = f"HTTP {response.status_code}: {error_body}"
                return result
        except requests.RequestException as e:
            # Returned, not raised -- and a returned message is read by exactly
            # the same person, so it gets the same rendering. The bare "timeout"
            # this used to return named neither the server nor the URL, and the
            # `str(e)` beside it returned the urllib3 pool chain.
            result["error"] = _request_failure_message(e, aim_url)
            return result
        except Exception as e:
            result["error"] = str(e)
            return result

        # Auto-attest to the MCP server with detected capabilities
        if mcp_server_id and client.signing_key:
            try:
                mcp_capabilities = detected_capabilities.get(mcp_name, [])
                if mcp_def.get("capabilities"):
                    mcp_capabilities = mcp_def.get("capabilities")

                client.attest_mcp(
                    mcp_server_id=mcp_server_id,
                    capabilities=mcp_capabilities,
                    connection_successful=True,
                    health_check_passed=True,
                    mcp_url=mcp_def.get("url", ""),
                    mcp_name=mcp_name
                )
                result["attested"] = True
                result["capabilities_count"] = len(mcp_capabilities)
            except Exception as e:
                result["attest_error"] = str(e)

    except Exception as e:
        result["error"] = str(e)

    return result


def _register_mcp_servers(
    client: AIMClient,
    aim_url: str,
    headers: Dict[str, str],
    mcp_definitions: List[Dict[str, Any]],
    agent_id: str
) -> None:
    """
    Register MCP server definitions in parallel for fast registration.

    Uses ThreadPoolExecutor to register multiple MCPs concurrently,
    dramatically reducing registration time for agents with many MCP servers.

    Args:
        client: AIMClient instance for API calls
        aim_url: Base URL of the AIM server
        headers: HTTP headers with authentication
        mcp_definitions: List of MCP server definitions with name, url, version, etc.
        agent_id: ID of the agent registering these servers
    """
    if not mcp_definitions:
        return

    # Note: Capability detection is done in _start_background_mcp_registration
    # BEFORE this function is called, so capabilities are already in mcp_definitions
    detected_capabilities: Dict[str, List[str]] = {}

    # Use parallel registration for performance (max 10 concurrent)
    max_workers = min(10, len(mcp_definitions))

    console.info(f"Registering {len(mcp_definitions)} MCP servers...")

    results = []
    with ThreadPoolExecutor(max_workers=max_workers) as executor:
        # Submit all registration tasks
        futures = {
            executor.submit(
                _register_single_mcp,
                client, aim_url, headers, mcp_def, agent_id, detected_capabilities
            ): mcp_def.get("name", "unknown")
            for mcp_def in mcp_definitions
        }

        # Collect results as they complete
        for future in as_completed(futures):
            mcp_name = futures[future]
            try:
                result = future.result(timeout=15)  # 15s per result max
                results.append(result)
            except Exception as e:
                results.append({"name": mcp_name, "success": False, "error": str(e)})

    # Summarize results
    registered = [r for r in results if r.get("status") == "registered"]
    existing = [r for r in results if r.get("status") == "exists"]
    failed = [r for r in results if not r.get("success")]

    if registered:
        console.success(f"Registered {len(registered)} MCP server(s)")
    if existing:
        console.info(f"{len(existing)} MCP server(s) already exist")
    if failed:
        failed_names = [r.get("name", "?") for r in failed[:3]]  # Show max 3
        failed_errors = [r.get("error", "unknown") for r in failed[:3]]
        if len(failed) > 3:
            console.warning(f"Failed to register {len(failed)} MCP server(s): {', '.join(failed_names)}... and {len(failed)-3} more")
        else:
            console.warning(f"Failed to register: {', '.join(failed_names)}")
        # Log first error for debugging
        if failed_errors and failed_errors[0]:
            console.warning(f"Error: {failed_errors[0]}")


def _detect_mcp_capabilities_from_config(
    server_names: Optional[List[str]] = None,
    timeout_per_server: float = 15.0  # 15s per server (runs in parallel)
) -> Dict[str, List[str]]:
    """
    Dynamically discover MCP server capabilities by querying each server.

    This function uses the official MCP protocol to query each server for its
    actual tools, resources, and prompts. Returns empty dict if discovery
    times out - registration will still succeed without capability info.

    Args:
        server_names: Optional list of specific server names to discover.
                      If None, discovers all servers in Claude Desktop config.
        timeout_per_server: Timeout for each server query (seconds)

    Returns:
        Dict mapping MCP server names to their list of capability names
    """
    try:
        from aim_sdk.detection import discover_mcp_capabilities

        return discover_mcp_capabilities(
            server_names=server_names,
            timeout_per_server=timeout_per_server
        )

    except ImportError:
        # MCP SDK not available - silently continue without capabilities
        return {}
    except Exception:
        # Discovery failed - silently continue without capabilities
        return {}


def _print_registration_success(
    name: str,
    credentials: Dict[str, Any],
    capabilities: Optional[List[str]] = None,
    mcp_servers: Optional[List[str]] = None
):
    """Print beautiful success message after registration using AIMConsole."""
    agent_id = credentials.get("agent_id") or credentials.get("id", "")
    agent_type = credentials.get("agentType") or credentials.get("agent_type", "ai_agent")
    version = credentials.get("version", "1.0.0")
    # An absent trust score stays absent. Two things were wrong here: the 0.85
    # default announced an unscored agent as "Trust Score: 85%", and `or` made a
    # genuine server-sent 0 -- a real, maximally-untrusted score -- falsy, so it
    # fell through to that same fabricated 85%. Test both spellings explicitly
    # for presence, not truthiness.
    trust_score = credentials.get("trust_score")
    if trust_score is None:
        trust_score = credentials.get("trustScore")
    status = credentials.get("status", "active")
    # An agent the server left pending is answered with why (`pendingReason`):
    # strict mode, no possession proof, a trust score under the minimum. It is
    # the server's text, so it is cleaned and bounded before it is printed, and
    # it is printed for a pending agent only.
    pending_reason = None
    answered_reason = credentials.get("pendingReason")
    if status == "pending" and isinstance(answered_reason, str) and answered_reason.strip():
        pending_reason = _sanitize_reason(answered_reason)

    console.agent_registered(
        name=name,
        agent_id=agent_id,
        agent_type=agent_type,
        version=version,
        trust_score=trust_score,
        status=status,
        capabilities=capabilities,
        mcp_servers=mcp_servers,
        pending_reason=pending_reason
    )
