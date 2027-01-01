"""
No test file of the repository names a fixed temporary path that is not listed
here with a reason.

Several runs of the tests may share one machine. A path such as the system's
temporary folder plus a fixed name is the same path in every run, so two runs at
once overwrite each other's files and fail for no fault of the change they test.
CONTRIBUTING.md asks each test to make a folder of its own under the temporary
folder it is given; this file holds the tests to it.

What is read: the Go tests of apps/backend, the Python files under
sdk/python/tests, the TypeScript tests of sdk/typescript and apps/web with the
helpers in their test folders, scripts/test-*.sh, and every file under tests/.
Dependency folders and build output are left out.

What is found: a string that holds one of the two fixed temporary folders, alone
or followed by a path. Comments and Python docstrings are not strings a test
uses and are not read. A folder that follows another one ("$WORK" plus a folder
of the same name) is not the fixed one, and the fallback of an expression that
reads TMPDIR first is a folder the test was given.

What is not seen: a path put together from parts, as the ones in this file are,
and a second use, in the same file, of a path that is listed for that file.
"""

import io
import os
import re
import tokenize
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[3]

# The two fixed folders, in parts so that this file does not name them itself.
TMP = "/" + "tmp"
VAR_TMP = "/var" + TMP

# ---------------------------------------------------------------------------
# The exceptions: (file, text, reason)
# ---------------------------------------------------------------------------

RESOURCE = "the resource named in an authorization request; it is compared and recorded, never opened"
PRINTED = "part of a hint the script prints; the test neither reads nor writes it"
CONFIG_VALUE = "a value in a configuration that is only validated; the monitors are not started"
ACCESS = "a path handed to the capability monitor, which compares it with the declared ones"
SOCKET = "the fallback parent of a unique socket folder when the given one is too long for a unix socket"
STAND_IN = "text of a stand-in mktemp that makes a template under the fixed folder in the test's own folder instead"

QUICKSTART = "apps/backend/cmd/server/quickstart_temp_files_test.go"
APPLICATION = "apps/backend/internal/application"
HANDLERS = "apps/backend/internal/interfaces/http/handlers"
TS_TESTS = "sdk/typescript/tests"

EXCEPTIONS = [
    (QUICKSTART, f"{TMP}/*/*", STAND_IN),
    (QUICKSTART, f"{TMP}/*", STAND_IN),
    (QUICKSTART, f"{TMP}/", STAND_IN),
    (QUICKSTART, TMP, STAND_IN),
    (f"{APPLICATION}/agent_service_capabilities_unreadable_test.go", f"{TMP}/report.csv", RESOURCE),
    (f"{APPLICATION}/agent_service_capability_trust_threshold_test.go", f"{TMP}/report.csv", RESOURCE),
    (f"{APPLICATION}/agent_service_config_path_test.go", f"{TMP}/claude_desktop_config.json",
     "a path the validator must refuse; it is never opened"),
    (f"{APPLICATION}/agent_service_enforcement_mode_unreadable_test.go", f"{TMP}/report.csv", RESOURCE),
    (f"{APPLICATION}/capability_service_test.go", TMP,
     "the scope of a capability held in a mock repository; it is only compared"),
    (f"{APPLICATION}/fga_context_scan_verdict_integration_test.go", f"{TMP}/scan-verdict", RESOURCE),
    (f"{APPLICATION}/fga_engine_context_unavailable_test.go", f"{TMP}/aim08", RESOURCE),
    (f"{APPLICATION}/fga_engine_genai_attrs_test.go", f"{TMP}/genai-agent-id", RESOURCE),
    (f"{APPLICATION}/fga_engine_intent_contract_test.go", f"{TMP}/intent-contract-test", RESOURCE),
    (f"{APPLICATION}/fga_engine_step5_metrics_test.go", f"{TMP}/step5-status-test", RESOURCE),
    (f"{APPLICATION}/tool_call_decision_event_test.go", f"{TMP}/report.csv", RESOURCE),
    (f"{APPLICATION}/verify_reads_test.go", f"{TMP}/x", RESOURCE),
    (f"{HANDLERS}/agent_handler_integration_test.go", f"{TMP}/test.txt", RESOURCE),
    (f"{HANDLERS}/agent_key_refusal_test.go", f"{TMP}/x", RESOURCE),
    (f"{HANDLERS}/audit_write_failure_test.go", f"{TMP}/a", RESOURCE),
    (f"{HANDLERS}/authorize_handler_test.go", f"{TMP}/x", RESOURCE),
    (f"{HANDLERS}/verification_refusal_audit_test.go", f"{TMP}/x", RESOURCE),
    ("apps/backend/tests/integration/authorize_test.go", f"{TMP}/integration-test", RESOURCE),
    ("apps/backend/tests/integration/authorize_test.go", f"{TMP}/x", RESOURCE),
    ("apps/backend/tests/integration/capability_reporting_test.go", TMP,
     "a path listed in a capability report sent to the server; it is stored, never opened"),
    ("sdk/python/tests/test_arp_interceptors.py", f"{TMP}/agent.sock",
     "a socket address handed straight to the interceptor's observer; nothing connects to it"),
    ("sdk/python/tests/test_cli_version_names_a_source_build.py", f"{TMP}/aim_sdk-1-py3-none-any.whl",
     "the wheel URL in a sample of pip's install record; it is only parsed"),
    ("sdk/python/tests/test_detection_sdk_version_from_package.py", TMP,
     "an argument in a sample MCP server configuration; the server is never started"),
    ("sdk/python/tests/test_fixed_org_agent.py", f"{TMP}/aim_backend.log", PRINTED),
    ("sdk/python/tests/test_telemetry_guard_client.py", TMP, SOCKET),
    ("sdk/python/tests/test_verification_event_creation.py", f"{TMP}/aim_backend.log", PRINTED),
    ("sdk/typescript/src/telemetry/joiner.defer.test.ts", f"{TMP}/never-written",
     "the data folder a mocked writer reports; the mock writes nothing"),
    ("sdk/typescript/src/telemetry/relay.test.ts", f"{TMP}/secret.key",
     "free text inside a tampered technique id that the relay must leave out"),
    ("sdk/typescript/src/telemetry/relay.test.ts", f"{TMP}/opena2a-home/../opena2a-home2",
     "a home folder setting that is only resolved to a path"),
    ("sdk/typescript/src/telemetry/relay.test.ts", f"{TMP}/opena2a-home2",
     "the path the home folder setting must resolve to; it is only compared"),
    (f"{TS_TESTS}/arp/config/validate-config.test.ts", TMP, CONFIG_VALUE),
    (f"{TS_TESTS}/arp/intelligence/anomaly-persistence.test.ts", f"{TMP}/nonexistent-dir-12345",
     "a folder that must be absent when the detector loads from it; it is read, never written"),
    (f"{TS_TESTS}/arp/intelligence/behavioral-risk.test.ts", TMP, SOCKET),
    (f"{TS_TESTS}/arp/intelligence/classification-annotator.test.ts",
     f"{TMP}/nonexistent-nanomind-guard-annotator-test.sock",
     "a socket that must be absent when the provider connects to it; it is never made"),
    (f"{TS_TESTS}/arp/intelligence/coordinator-l2-prompt-command.test.ts", TMP,
     "an argument of a sample command line that is masked as text and never run"),
    (f"{TS_TESTS}/arp/interceptors/mcp-protocol.test.ts", f"{TMP}/out.txt",
     "an argument of a tool call that is scanned as text; the tool is never run"),
    (f"{TS_TESTS}/arp/monitors/skill-capability-monitor.test.ts", f"{TMP}/data",
     "a path declared in a sample SKILL.md; it is only parsed"),
    (f"{TS_TESTS}/arp/monitors/skill-capability-monitor.test.ts", f"{TMP}/allowed", ACCESS),
    (f"{TS_TESTS}/arp/monitors/skill-capability-monitor.test.ts", f"{TMP}/file", ACCESS),
    (f"{TS_TESTS}/dockerfile-frontend-base-pins.test.ts", f"{TMP}/npm.tgz",
     "a line of a sample Dockerfile that is only parsed"),
    (f"{TS_TESTS}/dockerfile-frontend-base-pins.test.ts", f"{TMP}/build",
     "a line of a sample Dockerfile that is only parsed"),
    (f"{TS_TESTS}/llm-instructions-commands.test.ts", TMP,
     "part of a sample command line that is only parsed"),
    (f"{TS_TESTS}/scripts-called-paths.test.ts", f"{TMP}/",
     "a prefix compared with the paths that scripts name"),
    (f"{TS_TESTS}/test-scratch-names.test.ts", f"{TMP}/bare-",
     "sample source text for that file's own scanner; it is only parsed"),
]

# ---------------------------------------------------------------------------
# The files that are read
# ---------------------------------------------------------------------------

LEFT_OUT = {
    "node_modules", ".venv", "venv", "vendor", "__pycache__", ".pytest_cache",
    "build", "dist", "out", "target", "coverage", ".next", ".turbo", "test-results", "playwright-report",
}
SCRIPT = re.compile(r"\.[cm]?[jt]sx?$")
SCRIPT_TEST = re.compile(r"\.(?:test|spec)\.[cm]?[jt]sx?$")


def _is_script_test(path):
    """A TypeScript or JavaScript test, or a helper that lies in a test folder."""
    return bool(SCRIPT_TEST.search(path.name)) or (
        bool(SCRIPT.search(path.name)) and not {"test", "tests"}.isdisjoint(path.parts[:-1])
    )


# (folder, whether a file, given by its path in that folder's tree, is read)
SCOPE = [
    ("apps/backend", lambda path: path.name.endswith("_test.go")),
    ("sdk/python/tests", lambda path: path.suffix == ".py"),
    ("sdk/typescript", _is_script_test),
    ("apps/web", _is_script_test),
    ("scripts", lambda path: len(path.parts) == 1 and bool(re.match(r"test-.*\.sh$", path.name))),
    ("tests", lambda path: True),
]


def files_read(root):
    """{folder of SCOPE: the files read in it, as paths relative to `root`}."""
    read = {}
    for folder, is_read in SCOPE:
        read[folder] = []
        for parent, dirs, names in os.walk(root / folder):
            dirs[:] = sorted(d for d in dirs if d not in LEFT_OUT)
            for name in sorted(names):
                path = Path(parent, name)
                if is_read(path.relative_to(root / folder)):
                    read[folder].append(path.relative_to(root).as_posix())
    return read


# ---------------------------------------------------------------------------
# The finder
# ---------------------------------------------------------------------------
# Each reader below returns its source with everything but the strings blanked
# out. The result is as long as the source, so a position in one is the same
# position in the other.


def _blank(text):
    return re.sub(r"[^\n]", " ", text)


def _unescape(text):
    """`text` with each escape as two characters: a blank, then what it stands for."""
    return re.sub(r"\\(.)", lambda m: "  " if m[1] in "abfnrtv0" else " " + m[1], text, flags=re.DOTALL)


def _python_strings(source):
    starts = [0]
    for line in source.split("\n"):
        starts.append(starts[-1] + len(line) + 1)

    fstring_starts = {getattr(tokenize, n, None) for n in ("FSTRING_START", "TSTRING_START")} - {None}
    fstring_ends = {getattr(tokenize, n, None) for n in ("FSTRING_END", "TSTRING_END")} - {None}
    ignored = {tokenize.COMMENT, tokenize.NL}
    tokens = [t for t in tokenize.generate_tokens(io.StringIO(source).readline) if t.type not in ignored]

    spans = []
    opened = []
    statement_start = True
    for index, token in enumerate(tokens):
        start, end = (starts[row - 1] + col for row, col in (token.start, token.end))
        if token.type in fstring_starts:
            opened.append(start)
        elif token.type in fstring_ends:
            start = opened.pop()
            if not opened:
                spans.append((start, end))
        elif token.type == tokenize.STRING and not opened:
            # A string that is a whole statement is a docstring.
            docstring = statement_start and tokens[index + 1].type in (tokenize.NEWLINE, tokenize.ENDMARKER)
            if not docstring:
                spans.append((start, end))
        statement_start = token.type in (tokenize.NEWLINE, tokenize.INDENT, tokenize.DEDENT)

    out, at = [], 0
    for start, end in spans:
        out += [_blank(source[at:start]), _unescape(source[start:end])]
        at = end
    return "".join(out) + _blank(source[at:])


QUOTED = re.compile(r"'(?:[^'\\\n]|\\.)*'|\"(?:[^\"\\\n]|\\.)*\"", re.DOTALL)
COMMENT = re.compile(r"//[^\n]*|/\*.*?\*/", re.DOTALL)
REGEX = re.compile(r"/(?:[^\\/\[\n]|\\.|\[(?:[^\]\\\n]|\\.)*\])+/[a-z]*")
BEFORE_REGEX = re.compile(r"(?:^|[(,=:\[!&|?{;+*%~^-]|=>|\b(?:return|typeof|case))\s*$")


def _script_strings(source, go=False):
    """The strings of a JavaScript, TypeScript or Go source."""
    out = []
    # One entry for each template literal around the position: the depth of braces
    # in its open `${ }`, or None while the position is in the template's text.
    templates = []
    at = 0
    while at < len(source):
        char = source[at]
        step, shown = 1, False
        if templates and templates[-1] is None:
            shown = True
            if char == "\\":
                step = 2
            elif char == "`":
                templates.pop()
            elif source.startswith("${", at):
                step = 2
                templates[-1] = 0
        elif char == "`":
            shown = True
            if go:
                step = source.index("`", at + 1) + 1 - at
            else:
                templates.append(None)
        elif char in "'\"":
            # An apostrophe in the text of a JSX element opens no string.
            quoted = QUOTED.match(source, at)
            if quoted:
                step, shown = len(quoted[0]), True
        elif char == "/":
            skipped = COMMENT.match(source, at)
            if not skipped and not go and BEFORE_REGEX.search(source[max(0, at - 40):at]):
                skipped = REGEX.match(source, at)
            if skipped:
                step = len(skipped[0])
        elif templates and char == "{":
            templates[-1] += 1
        elif templates and char == "}":
            if templates[-1] == 0:
                templates[-1], shown = None, True
            else:
                templates[-1] -= 1
        text = source[at:at + step]
        out.append(_unescape(text) if shown else _blank(text))
        at += step
    if templates:
        raise ValueError("a template literal is not closed")
    return "".join(out)


def _hash_comment_strings(source):
    """A shell script, Makefile or YAML file without its comments."""
    lines = []
    for line in source.split("\n"):
        for mark in re.finditer(r"(?:^|(?<=\s))#", line):
            before = line[:mark.start()]
            if before.count('"') % 2 == 0 and before.count("'") % 2 == 0:
                line = before + _blank(line[mark.start():])
                break
        lines.append(line)
    # The quote that closes "$WORK" or "$(pwd)" does not open the path after it.
    return re.sub(r'(\$\w+|[})])"(?=/)', r"\1}", _unescape("\n".join(lines)))


def _strings(name, source):
    suffix = Path(name).suffix
    if suffix == ".py":
        return _python_strings(source)
    if suffix == ".go":
        return _script_strings(source, go=True)
    if SCRIPT.search(name):
        return _script_strings(source)
    if suffix in (".sh", ".yaml", ".yml") or Path(name).name == "Makefile":
        return _hash_comment_strings(source)
    return _unescape(source)


# A fixed folder, where no other path comes before it, and the path after it.
FIXED = re.compile(
    r"(?:(?<![\w.~*$)}\]/])|(?<=://))(?:/var)?" + TMP + r"(?![\w-]|\.\w)(?:/[^\s\"'`;,|&<>()\[\]{}$\\]*)?"
)
# What stands before a fallback for TMPDIR: ${TMPDIR:-...}, process.env.TMPDIR || '...',
# os.environ.get("TMPDIR", "..."), cmp.Or(os.Getenv("TMPDIR"), "...").
GIVEN = re.compile(
    r"""\$\{TMPDIR:?[-=]$"""
    r"""|\bTMPDIR["']?[\])]?\s*(?:\|\||\?\?|or\b)\s*["'`]$"""
    r"""|get(?:env)?\(\s*["']TMPDIR["']\s*,\s*["']$"""
    r"""|\bOr\(os\.Getenv\("TMPDIR"\),\s*["`]$"""
)


def fixed_paths(name, source):
    """[(line, text)] for each fixed temporary path in the strings of `source`."""
    if TMP not in source:
        return []
    return [
        (source.count("\n", 0, match.start()) + 1, match[0].rstrip(".:!?"))
        for match in FIXED.finditer(_strings(name, source))
        if not GIVEN.search(source[max(0, match.start() - 80):match.start()])
    ]


def problems(root, exceptions):
    """What is wrong in the tree at `root`, one line for each fault."""
    listed = {(file, text) for file, text, _reason in exceptions}
    seen = set()
    faults = []
    for files in files_read(root).values():
        for file in files:
            source = (root / file).read_text(encoding="utf-8", errors="replace")
            for line, text in fixed_paths(file, source):
                seen.add((file, text))
                if (file, text) not in listed:
                    faults.append(f"{file}:{line}: names the fixed path {text}")
    faults += [f"{file}: listed for {text}, which it does not name" for file, text in sorted(listed - seen)]
    return faults


# ---------------------------------------------------------------------------
# The tests
# ---------------------------------------------------------------------------


def test_no_test_file_names_an_unlisted_fixed_temporary_path():
    faults = problems(REPO_ROOT, EXCEPTIONS)
    assert not faults, (
        "Make a folder under the temporary folder the test is given (see CONTRIBUTING.md). A path that is "
        "never written may be added to EXCEPTIONS in this file with its reason; an entry whose path is gone "
        "is removed:\n" + "\n".join(faults)
    )


def test_each_part_of_the_tree_has_files_to_read():
    assert [folder for folder, files in files_read(REPO_ROOT).items() if not files] == []


def test_each_exception_is_listed_once_with_a_one_line_reason():
    keys = [(file, text) for file, text, _reason in EXCEPTIONS]
    assert sorted(keys) == sorted(set(keys))
    assert [entry for entry in EXCEPTIONS if not entry[2].strip() or "\n" in entry[2]] == []


@pytest.mark.parametrize("name, source, found", [
    ("a_test.go", f'os.WriteFile("{TMP}/a", b, 0o600)', f"{TMP}/a"),
    ("a_test.go", f"body := `{{\"path\":\"{VAR_TMP}/a\"}}`", f"{VAR_TMP}/a"),
    ("a.py", f'open("{TMP}/a.txt", "w")', f"{TMP}/a.txt"),
    ("a.py", f'open(f"{TMP}/{{name}}", "w")', f"{TMP}/"),
    ("a.py", f'monkeypatch.setenv("TMPDIR", "{TMP}")', TMP),
    ("a.test.ts", f"mkdtempSync('{TMP}/a-')", f"{TMP}/a-"),
    ("a.test.ts", f"run(`cd ${{dir}} && touch {TMP}/a`)", f"{TMP}/a"),
    ("a.test.ts", f"const quote = /['\"`]/; write('{VAR_TMP}')", VAR_TMP),
    ("a.test.tsx", f"<p>Don't</p>;\nwrite('{TMP}/a')", f"{TMP}/a"),
    ("test-a.sh", f"echo hi >{TMP}/a.log", f"{TMP}/a.log"),
    ("test-a.sh", f'OUT="${{OUT:-{TMP}/out}}"', f"{TMP}/out"),
    ("test-a.sh", f"TMPDIR={TMP} ./run", TMP),
    ("a.json", f'{{"url": "file://{TMP}/a.whl"}}', f"{TMP}/a.whl"),
])
def test_the_finder_finds_a_fixed_path(name, source, found):
    assert [text for _line, text in fixed_paths(name, source)] == [found]


@pytest.mark.parametrize("name, source", [
    ("a_test.go", f'// not {TMP}/a\ndir := t.TempDir()\nq := \'"\' /* {TMP} */'),
    ("a_test.go", f'dir := cmp.Or(os.Getenv("TMPDIR"), "{TMP}")'),
    ("a.py", f'"""Not {TMP}/a."""\nopen(tmp_path / "a")  # not {TMP}/a'),
    ("a.py", f'open(f"{{root}}{TMP}/a")'),
    ("a.py", f'os.environ.get("TMPDIR", "{TMP}")'),
    ("a.py", f'os.environ.get("TMPDIR") or "{TMP}"'),
    ("a.test.ts", f"mkdtempSync(join(tmpdir(), 'a-')) // not {TMP}/a"),
    ("a.test.ts", f"write(`${{dir}}{TMP}/a`)"),
    ("a.test.ts", f"process.env.TMPDIR ?? '{TMP}'"),
    ("a.test.ts", f"const mounts = ['{TMP}fs', '/srv{TMP}/a', '.{TMP}/a']"),
    ("test-a.sh", f'# not {TMP}/a\nDIR="$(mktemp -d "${{TMPDIR:-{TMP}}}/a.XXXXXX")"'),
    ("test-a.sh", f'touch "$WORK"{TMP}/a "$WORK{TMP}/a"  # not {TMP}/a'),
])
def test_the_finder_leaves_out_what_is_not_a_fixed_path(name, source):
    assert fixed_paths(name, source) == []


def test_an_unlisted_path_and_an_entry_that_is_gone_are_reported(tmp_path):
    line = f"write('{TMP}/a')\n"
    for file in (
        "apps/backend/a_test.go", "apps/backend/a.go", "apps/backend/vendor/b_test.go",
        "sdk/python/tests/test_a.py", "sdk/python/a.py",
        "sdk/typescript/src/a.test.ts", "sdk/typescript/src/a.ts", "sdk/typescript/tests/helper.ts",
        "apps/web/a.test.tsx", "apps/web/node_modules/b/a.test.ts", "apps/web/.next/a.test.ts",
        "scripts/test-a.sh", "scripts/a.sh", "tests/deep/a.txt",
    ):
        path = tmp_path / file
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("\n" + line, encoding="utf-8")

    listed = [("tests/deep/a.txt", f"{TMP}/a", "listed"), ("tests/deep/a.txt", f"{TMP}/b", "gone")]
    assert problems(tmp_path, listed) == [
        f"{file}:2: names the fixed path {TMP}/a" for file in (
            "apps/backend/a_test.go", "sdk/python/tests/test_a.py", "sdk/typescript/src/a.test.ts",
            "sdk/typescript/tests/helper.ts", "apps/web/a.test.tsx", "scripts/test-a.sh",
        )
    ] + [f"tests/deep/a.txt: listed for {TMP}/b, which it does not name"]
