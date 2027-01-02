"""
AIM SDK Auto-Hook Activation

Automatically detects and patches AI frameworks after agent registration.
Activates existing AIM integration handlers without requiring manual imports.

The hooks installed here are instrumentation. They consult no policy and
never raise: a hook that cannot be installed is logged as a warning and the
framework's calls proceed unchanged.
"""

import functools
import gc
import importlib.abc
import logging
import sys
import time
import threading
from typing import Any, Callable, Dict, List, Optional, Tuple, TYPE_CHECKING

from .console import silent_in_this_thread
from .exceptions import VerificationUnavailableError

if TYPE_CHECKING:
    from .client import AIMClient

logger = logging.getLogger(__name__)

# The route PolicyCache fetches. No released AIM server registers it: the
# backend exposes organization policies under /api/v1/admin/security-policies
# and evaluation under /api/v1/a2a/policies/evaluate, neither per agent. The
# fetch therefore answers 404 against every server released so far.
POLICY_ROUTE = "/api/v1/agents/{agent_id}/policies"


class PolicyCache:
    """
    Local policy cache with TTL.

    Fetches ``GET {aim_url}/api/v1/agents/{agent_id}/policies`` and keeps the
    document for ``ttl_seconds``. No released AIM server registers that route,
    so against every server released so far no document is ever loaded and
    :meth:`check` raises :class:`~aim_sdk.exceptions.VerificationUnavailableError`
    on every call. No SDK code path consults this cache. The enforcement path is
    the decorators, which ask the server on each call and raise
    :class:`~aim_sdk.exceptions.ActionDeniedError` on an explicit denial.

    Once a document is loaded, :meth:`check` fails closed: a rule for the
    capability decides (its ``action`` must equal ``"allow"``), and with no rule
    the document's ``defaultAction`` must be present and equal ``"allow"``.

    An unloaded cache is never an allow. It is not a silent deny either, because
    "AIM was never asked" must stay distinguishable from "AIM said no".
    """

    def __init__(self, client: 'AIMClient', ttl_seconds: int = 300):
        self._client = client
        self._ttl = ttl_seconds
        self._cache: Dict[str, Any] = {}
        self._loaded: bool = False
        self._last_refresh: float = 0
        self._last_error: Optional[str] = None
        self._lock = threading.Lock()

    @property
    def loaded(self) -> bool:
        """True once a policy document (a JSON object) has been fetched."""
        return self._loaded

    def _policy_url(self) -> str:
        return f"{self._client.aim_url}{POLICY_ROUTE.format(agent_id=self._client.agent_id)}"

    def _refresh_if_needed(self) -> None:
        now = time.time()
        if now - self._last_refresh < self._ttl:
            return
        with self._lock:
            # Double-check after acquiring lock
            if time.time() - self._last_refresh < self._ttl:
                return
            url = self._policy_url()
            try:
                import requests
                from .client import API_KEY_HEADER
                headers: Dict[str, str] = {"Content-Type": "application/json"}
                if getattr(self._client, 'api_key', None):
                    headers[API_KEY_HEADER] = self._client.api_key
                elif getattr(self._client, 'oauth_token_manager', None):
                    token = self._client.oauth_token_manager.get_access_token()
                    if token:
                        headers["Authorization"] = f"Bearer {token}"
                resp = requests.get(url, headers=headers, timeout=10)
                if resp.status_code == 200:
                    policies = resp.json()
                    if isinstance(policies, dict):
                        self._cache = policies
                        self._loaded = True
                        self._last_error = None
                    else:
                        # A body that is not a JSON object is not a policy
                        # document. Keep whatever was loaded before, if anything.
                        self._last_error = f"HTTP 200 with a non-object body from {url}"
                else:
                    self._last_error = f"HTTP {resp.status_code} from {url}"
                self._last_refresh = time.time()
            except Exception as exc:
                # Keep any previously loaded document rather than failing.
                # last_refresh is not updated, so the next call retries.
                self._last_error = f"{type(exc).__name__} fetching {url}: {exc}"

    def check(self, capability: str) -> bool:
        """
        Return whether ``capability`` is allowed by the loaded policy document.

        Raises :class:`~aim_sdk.exceptions.VerificationUnavailableError` when no
        document has been loaded: the fetch failed, answered non-200, or
        returned a body that is not a JSON object. Never returns ``True`` from
        an unloaded cache.
        """
        self._refresh_if_needed()
        if not self._loaded:
            detail = f" ({self._last_error})" if self._last_error else ""
            raise VerificationUnavailableError(
                "No policy document is loaded, so this capability check cannot be "
                f"answered. Attempted {self._policy_url()}{detail}. No released AIM "
                f"server serves {POLICY_ROUTE}, so PolicyCache cannot enforce; the "
                "decorators, which ask the server on each call, are the enforcement path."
            )
        rules = self._cache.get("rules") or []
        for rule in rules:
            if isinstance(rule, dict) and rule.get("capability") == capability:
                return rule.get("action") == "allow"
        return self._cache.get("defaultAction") == "allow"

    def invalidate(self) -> None:
        """Force cache refresh on next check."""
        self._last_refresh = 0


def _detect_frameworks() -> Dict[str, bool]:
    """Detect which AI frameworks are currently imported."""
    return {
        "langchain": "langchain" in sys.modules or "langchain_core" in sys.modules,
        "crewai": "crewai" in sys.modules,
        "openai": "openai" in sys.modules,
        "anthropic": "anthropic" in sys.modules,
    }


def _hook_langchain(client: 'AIMClient') -> bool:
    """Inject AIMCallbackHandler into LangChain's default callback manager."""
    try:
        from .integrations.langchain.callback import AIMCallbackHandler
        from langchain_core.callbacks import CallbackManager

        handler = AIMCallbackHandler(agent=client)

        # Patch CallbackManager.__init__ to always include our handler
        _original_init = CallbackManager.__init__

        def _patched_init(self: Any, *args: Any, **kwargs: Any) -> None:
            _original_init(self, *args, **kwargs)
            # Avoid duplicates
            if not any(isinstance(h, AIMCallbackHandler) for h in self.handlers):
                self.add_handler(handler)

        CallbackManager.__init__ = _patched_init  # type: ignore[assignment]
        return True
    except ImportError:
        return False
    except Exception:
        return False


def _hook_crewai(client: 'AIMClient') -> bool:
    """Inject AIMTaskCallback into CrewAI's Crew class."""
    try:
        from .integrations.crewai.callbacks import AIMTaskCallback
        import crewai

        callback = AIMTaskCallback(agent=client)
        _original_crew_init = crewai.Crew.__init__

        def _patched_crew_init(self: Any, *args: Any, **kwargs: Any) -> None:
            _original_crew_init(self, *args, **kwargs)
            # Attach callback to all tasks that don't have one
            if hasattr(self, 'tasks'):
                for task in self.tasks:
                    if not getattr(task, 'callback', None):
                        task.callback = callback.on_task_complete

        crewai.Crew.__init__ = _patched_crew_init  # type: ignore[assignment]
        return True
    except ImportError:
        return False
    except Exception:
        return False


def _hook_openai(client: 'AIMClient') -> bool:
    """Monkey-patch OpenAI chat completions to record LLM calls via the security logger."""
    try:
        import openai

        if not hasattr(openai, '_aim_hooked'):
            from .security_logging import security_logger, AgentEventType

            _original_create = openai.resources.chat.completions.Completions.create
            # A version without the asynchronous class keeps its synchronous hook.
            _async_cls = getattr(openai.resources.chat.completions, 'AsyncCompletions', None)
            _original_async_create = getattr(_async_cls, 'create', None)

            def _record_call(model: Any) -> None:
                try:
                    security_logger.log_agent_event(
                        AgentEventType.AGENT_ACTION,
                        agent_id=client.agent_id,
                        details={
                            "action": "llm_call",
                            "resource": f"openai:{model}",
                            "method": "chat.completions.create",
                        },
                    )
                except Exception:
                    pass  # Never block LLM calls due to logging failure

            def _patched_create(self: Any, *args: Any, **kwargs: Any) -> Any:
                _record_call(kwargs.get('model', 'unknown'))
                return _original_create(self, *args, **kwargs)

            openai.resources.chat.completions.Completions.create = _patched_create  # type: ignore[assignment]

            if _original_async_create is not None:
                @functools.wraps(_original_async_create)
                async def _patched_async_create(self: Any, *args: Any, **kwargs: Any) -> Any:
                    _record_call(kwargs.get('model', 'unknown'))
                    return await _original_async_create(self, *args, **kwargs)

                _async_cls.create = _patched_async_create  # type: ignore[union-attr]

            openai._aim_hooked = True  # type: ignore[attr-defined]
        return True
    except (ImportError, AttributeError):
        return False
    except Exception:
        return False


def _hook_anthropic(client: 'AIMClient') -> bool:
    """Monkey-patch Anthropic messages to record LLM calls via the security logger."""
    try:
        import anthropic

        if not hasattr(anthropic, '_aim_hooked'):
            from .security_logging import security_logger, AgentEventType

            _original_create = anthropic.resources.messages.Messages.create
            # A version without the asynchronous class keeps its synchronous hook.
            _async_cls = getattr(anthropic.resources.messages, 'AsyncMessages', None)
            _original_async_create = getattr(_async_cls, 'create', None)

            def _record_call(model: Any) -> None:
                try:
                    security_logger.log_agent_event(
                        AgentEventType.AGENT_ACTION,
                        agent_id=client.agent_id,
                        details={
                            "action": "llm_call",
                            "resource": f"anthropic:{model}",
                            "method": "messages.create",
                        },
                    )
                except Exception:
                    pass  # Never block LLM calls due to logging failure

            def _patched_create(self: Any, *args: Any, **kwargs: Any) -> Any:
                _record_call(kwargs.get('model', 'unknown'))
                return _original_create(self, *args, **kwargs)

            anthropic.resources.messages.Messages.create = _patched_create  # type: ignore[assignment]

            if _original_async_create is not None:
                @functools.wraps(_original_async_create)
                async def _patched_async_create(self: Any, *args: Any, **kwargs: Any) -> Any:
                    _record_call(kwargs.get('model', 'unknown'))
                    return await _original_async_create(self, *args, **kwargs)

                _async_cls.create = _patched_async_create  # type: ignore[union-attr]

            anthropic._aim_hooked = True  # type: ignore[attr-defined]
        return True
    except (ImportError, AttributeError):
        return False
    except Exception:
        return False


def _patch_method(cls: Any, name: str, replacement: Any) -> Callable[[], None]:
    """Set ``cls.name`` and return the call that puts back what was there."""
    own = name in cls.__dict__
    previous = cls.__dict__.get(name)
    setattr(cls, name, replacement)

    def restore() -> None:
        # Leave a later patch by someone else in place.
        if cls.__dict__.get(name) is not replacement:
            return
        if own:
            setattr(cls, name, previous)
        else:
            delattr(cls, name)

    return restore


def _hook_langchain_tools(observation: Any) -> Optional[Callable[[], None]]:
    """
    Observe LangChain's tool boundary, ``langchain_core.tools.BaseTool``.

    A tool is registered when it is constructed (``BaseTool.__init__``), and
    the tools that already exist are found once among the live objects. A call
    is every crossing of ``BaseTool.run`` or ``BaseTool.arun``, which
    ``invoke``/``ainvoke`` and the agent executors go through.

    The wrappers pass the arguments, the result and any exception through
    unchanged, and an error in the record itself never reaches the caller.
    Returns the call that removes the hook, or None when LangChain is not
    installed or the hook could not be installed.
    """
    try:
        from langchain_core.tools import BaseTool
    except Exception:
        return None

    try:
        original_init = BaseTool.__init__
        original_run = BaseTool.run
        original_arun = BaseTool.arun
    except AttributeError:
        return None

    def _register(tool: Any) -> None:
        try:
            observation.register_tool(tool)
        except Exception:
            pass

    def _begin(tool: Any) -> Any:
        try:
            return observation.begin_call(tool)
        except Exception:
            return None

    def _end(previous: Any) -> None:
        if previous is None:
            return
        try:
            observation.end_call(previous)
        except Exception:
            pass

    @functools.wraps(original_init)
    def _observed_init(self: Any, *args: Any, **kwargs: Any) -> None:
        original_init(self, *args, **kwargs)
        _register(self)

    @functools.wraps(original_run)
    def _observed_run(self: Any, *args: Any, **kwargs: Any) -> Any:
        previous = _begin(self)
        try:
            return original_run(self, *args, **kwargs)
        finally:
            _end(previous)

    @functools.wraps(original_arun)
    async def _observed_arun(self: Any, *args: Any, **kwargs: Any) -> Any:
        previous = _begin(self)
        try:
            return await original_arun(self, *args, **kwargs)
        finally:
            _end(previous)

    restores: List[Callable[[], None]] = []

    def unhook() -> None:
        for restore in reversed(restores):
            restore()

    try:
        restores.append(_patch_method(BaseTool, "__init__", _observed_init))
        restores.append(_patch_method(BaseTool, "run", _observed_run))
        restores.append(_patch_method(BaseTool, "arun", _observed_arun))
    except Exception:
        unhook()
        return None

    # Tools created before the hook: a module-level @tool above the one line.
    try:
        is_tool: Dict[type, bool] = {}
        for candidate in gc.get_objects():
            kind = type(candidate)
            known = is_tool.get(kind)
            if known is None:
                try:
                    known = issubclass(kind, BaseTool)
                except Exception:
                    known = False
                is_tool[kind] = known
            if known:
                _register(candidate)
    except Exception:
        pass

    return unhook


# The tool boundary of each framework observe_tools() supports.
_TOOL_OBSERVATION_HOOKS = {
    "langchain": _hook_langchain_tools,
}


def activate_tool_observation(observation: Any) -> Tuple[List[str], List[Callable[[], None]]]:
    """
    Install the tool-boundary hook of every supported framework that is
    installed, feeding ``observation`` (an
    :class:`aim_sdk.tool_observation.ToolObservation`).

    Returns the names of the frameworks hooked and the calls that remove the
    hooks. Used by :func:`aim_sdk.observe_tools`; like every hook in this
    module it consults no policy and never raises.
    """
    frameworks: List[str] = []
    unhooks: List[Callable[[], None]] = []
    for framework, hook_fn in _TOOL_OBSERVATION_HOOKS.items():
        try:
            unhook = hook_fn(observation)
        except Exception:
            unhook = None
        if unhook is not None:
            frameworks.append(framework)
            unhooks.append(unhook)
    return frameworks, unhooks


_HOOK_MAP = {
    "langchain": _hook_langchain,
    "crewai": _hook_crewai,
    "openai": _hook_openai,
    "anthropic": _hook_anthropic,
}


def activate_hooks(client: 'AIMClient', auto_hooks: bool = True) -> List[str]:
    """
    Auto-detect and activate framework hooks.

    Args:
        client: AIMClient instance to use for logging
        auto_hooks: If False, skip hook activation (for manual control)

    Returns:
        List of framework names that were successfully hooked: the frameworks
        imported when this is called. A detected framework whose hook could not
        be installed is logged as a warning and left untouched; the hooks never
        raise. A framework imported later is hooked by hook_later_imports().
    """
    if not auto_hooks:
        return []

    detected = _detect_frameworks()
    return [framework for framework, is_present in detected.items()
            if is_present and _install_hook(framework, client)]


def _install_hook(framework: str, client: 'AIMClient') -> bool:
    """Install one framework's hook; a failure is logged as a warning."""
    hook_fn = _HOOK_MAP.get(framework)
    try:
        if hook_fn and hook_fn(client):
            return True
    except Exception:
        pass  # Reported below: a hook never raises into the program.
    logger.warning(
        "AIM auto-instrumentation: the %s hook could not be installed; "
        "its calls proceed uninstrumented.",
        framework,
    )
    return False


# The package whose import makes a framework's hook installable.
_HOOKED_PACKAGES = {
    "langchain_core": "langchain",
    "crewai": "crewai",
    "openai": "openai",
    "anthropic": "anthropic",
}


# The SDK's own package. One of its modules can be what imports a framework
# first, and that module is half loaded at the end of the framework's import.
_SDK_PACKAGE = __name__.rpartition(".")[0]


def _is_of_the_sdk(fullname: str) -> bool:
    return bool(_SDK_PACKAGE) and (fullname == _SDK_PACKAGE or fullname.startswith(_SDK_PACKAGE + "."))


class _HookOnImport(importlib.abc.MetaPathFinder):
    """
    Installs a framework's hook at the end of the framework's import.

    It finds a package the way the other finders of ``sys.meta_path`` do, and
    has the loader they give install the hook after it has run the package.
    One stands in a process: it asks every other finder, so two of this kind
    would ask each other without end.

    A hook imports modules of the SDK that import the framework themselves.
    When the framework's first import comes from inside a module of the SDK
    (``from aim_sdk.integrations.langchain import AIMCallbackHandler``), that
    module is half loaded at the end of the framework's import, and a hook
    installed there would not find the names it needs. So the finder also
    counts the SDK's own modules while they load, and a hook whose framework
    was imported inside one waits: it is installed when the outermost of them
    has loaded, or has failed to.
    """

    # Read by name, so a finder of a copy of this module loaded again counts.
    _aim_hooks_on_import = True

    def __init__(self, client: 'AIMClient', packages: Dict[str, str]):
        self._client = client
        self._packages = packages
        # In each thread: how many of the SDK's modules are loading, and the hooks that wait for them.
        self._loading = threading.local()

    def find_spec(self, fullname: str, path: Any = None, target: Any = None) -> Any:
        own = _is_of_the_sdk(fullname)
        # None of the SDK's modules is counted once every framework has its hook.
        if fullname not in self._packages and not (own and self._packages):
            return None
        for finder in sys.meta_path:
            find = getattr(finder, "find_spec", None)
            spec = find(fullname, path, target) if find and finder is not self else None
            if spec is not None:
                if own:
                    self._count_while_loading(fullname, spec.loader)
                else:
                    self._hook_after(fullname, spec.loader)
                return spec
        return None

    def _hook_after(self, fullname: str, loader: Any) -> None:
        exec_module = getattr(loader, "exec_module", None)

        def exec_then_hook(module: Any) -> None:
            exec_module(module)
            try:
                framework = self._packages.pop(fullname, None)
                if not framework:
                    return
                if getattr(self._loading, "modules", 0):
                    # Imported from inside a module of the SDK: when that one has loaded.
                    self._loading.hooks = getattr(self._loading, "hooks", []) + [framework]
                else:
                    self._install(framework)
            except Exception:
                pass  # The framework is imported; it runs without the hook.

        try:
            if exec_module:
                loader.exec_module = exec_then_hook
        except (AttributeError, TypeError):
            pass  # A loader that takes no attribute: the framework runs without the hook.

    def _count_while_loading(self, fullname: str, loader: Any) -> None:
        exec_module = getattr(loader, "exec_module", None)

        def exec_then_hook_what_waited(module: Any) -> None:
            # A loader that serves several modules is given one of these for each.
            if getattr(module, "__name__", None) != fullname:
                return exec_module(module)
            self._loading.modules = getattr(self._loading, "modules", 0) + 1
            try:
                exec_module(module)
            finally:
                # Also when the module raised, so a failed import leaves no count
                # behind: the framework it imported stays imported, and is hooked.
                self._loading.modules -= 1
                if not self._loading.modules:
                    waited, self._loading.hooks = getattr(self._loading, "hooks", []), []
                    for framework in waited:
                        self._install(framework)

        try:
            if exec_module:
                loader.exec_module = exec_then_hook_what_waited
        except (AttributeError, TypeError):
            pass  # A loader that takes no attribute: the module loads uncounted.

    def _install(self, framework: str) -> None:
        try:
            # In the program's own thread, at its import of the framework.
            with silent_in_this_thread():
                _install_hook(framework, self._client)
        except Exception:
            pass  # A hook never raises into the program's import.


_one_finder = threading.Lock()


def hook_later_imports(client: 'AIMClient', auto_hooks: bool = True) -> None:
    """
    Have each framework that is not imported yet hooked at the end of its first
    import: put the finder that does it first in the import system.

    One finder serves a process, whoever asked first: secure(), a second call
    of it, or `aim-sdk run` before the program's first line. A later call adds
    none and leaves the first one's client in place. With ``auto_hooks`` False
    the import system is left as it is.
    """
    if not auto_hooks:
        return
    with _one_finder:  # Two threads that call secure() at once get one finder too.
        if any(getattr(finder, "_aim_hooks_on_import", False) for finder in sys.meta_path):
            return
        packages = {package: framework for package, framework in _HOOKED_PACKAGES.items()
                    if package not in sys.modules}
        sys.meta_path.insert(0, _HookOnImport(client, packages))


def activate_hooks_on_import(client: 'AIMClient') -> None:
    """
    Install the hook of each framework already imported, and of each other one
    when the program imports it. For `aim-sdk run`, which loads the hooks before
    the program's first line; secure() does the same with activate_hooks() and
    hook_later_imports(), and writes its console line for what it hooked.
    No line of the SDK's console is written while a hook is installed: the
    output is the program's.
    """
    with silent_in_this_thread():
        activate_hooks(client)
    hook_later_imports(client)
