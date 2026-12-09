# TS-reference ARP cases (tests/test_arp_drift.py)

Reference cases for the stage 3 drift suite of the ARP port (#441). Each group
holds the inputs, written by hand, and what the **TypeScript reference** did
with them, written by running it:

| Inputs | Expectations | TS reference | Cases |
| --- | --- | --- | --- |
| `engine.json` | `engine.expected.json` | `src/arp/engine/event-engine.ts`, `correlation.ts` | 34 |
| `correlation.json` | `correlation.expected.json` | `src/arp/engine/correlation.ts` | 12 |
| `interceptors.json` | `interceptors.expected.json` | `src/arp/interceptors/{process,network,filesystem}.ts`, `suspicious-binaries.ts`, `sensitive-paths.ts` with the engine | 23 |
| `monitors.json` | `monitors.expected.json` | `src/arp/monitors/{process,network,filesystem}.ts`, `suspicious-binaries.ts`, `sensitive-paths.ts` with the engine | 17 |

## Regenerating the expectations

After changing an input file, or when the suite reports that a TS source
changed, run from the repository root:

    cd sdk/typescript && npx vite-node ../python/tests/fixtures/ts_arp/generate.ts

`generate.ts` imports the TS engine, correlation engine, interceptors and
monitors from `sdk/typescript/src/arp`, runs every case, and rewrites the four
`*.expected.json` files. Each records the sha256 of the TS files it was made
from (`tsSources`, line endings normalised to `\n`); the Python suite fails
when one of those files no longer matches. Review the diff of the expectations
before committing it: a changed expectation is a change in the reference's
behaviour, and the Python port must follow it (or the case must become an
expected failure in `EXPECTED_FAILURES`, with a reason).

## How a case is run on each side

* **Clock.** Both sides start at `clockStartMs` and move only on an
  `advanceMs` step: the generator replaces `Date`, the Python side passes
  `now=`. Timestamps are therefore compared exactly. Event ids are random on
  both sides and are checked for format only (a v4 UUID; `corr-<ms>-<suffix>`
  for a synthetic correlation event straight from `CorrelationEngine`).
* **Recording.** Every event an `onEvent` handler sees and every result an
  `onEnforcement` handler sees is recorded in order, with the event's data as it
  stands at the end of the step (after rules have tagged it). A result names
  its event by index. Executor calls are recorded the same way.
* **Interceptors.** The generator puts recording stubs where the TS
  interceptors find `child_process`, `fs` and `net.Socket.prototype.connect`,
  starts the interceptors, and calls the primitive, so the real TS wrapper runs
  and then the stub. The Python side takes, from each interceptor's own install
  list, the wrapper `start()` would install, builds it around a recording stub,
  and calls it; nothing global is patched and no real process, file or socket is
  touched. Both sides check the original was called exactly once with the
  caller's arguments.

* **Monitors.** Neither side starts a monitor's timer or runs `ps`, `lsof`,
  `ss` or `fs.watch`. A case gives the process table or the connection list the
  monitor's snapshot is taken from (`initial`), and each `poll` step the one its
  next poll reads; the generator puts it where the TS monitor reads it
  (`readProcessTable`, `getConnections`) and calls the private `poll()`, the
  Python side passes it as `read_table` or `read_connections`. An `fsEvent`
  step is one `fs.watch` callback, `handleEvent(eventType, filename, basePath)`
  in TS and `handle_event` in Python. The agent's pid is fixed by the case, and
  no row runs as root (the TS root check reads the real user). A connection
  with no pid has no `pid` key on either side.

## Primitive mapping

Each interceptor step names one TS call and the Python call it corresponds to.

| TS | Python |
| --- | --- |
| `spawn`, `spawnSync`, `execFileSync` (program and arguments) | `subprocess.Popen([program, *args])` |
| `spawn("a string")` | `subprocess.Popen("a string")` |
| `exec`, `execSync` (a shell command line) | `os.system(line)`, `subprocess.Popen(line, shell=True)` |
| `net.Socket.prototype.connect({host, port})`, `connect(port, host)` | `socket.socket.connect((host, port))`, `connect_ex` |
| `readFileSync`, `readFile` | `open(path)`, `open(path, "rb")`, `io.open(path)` |
| `writeFileSync`, `writeFile`, `appendFileSync` | `open(path, "w" / "a" / "x" / "w+" / "wb")`, `io.open` |
| `mkdir` | `os.mkdir` |
| `unlink`, `unlinkSync` | `os.unlink`, `os.remove` |

A write event names the hooked function in `data.operation` and in its
description. For a write through `open`, Python names `open` where TS names
`writeFileSync` (or `appendFileSync`, `writeFile`); a step that says
`"operation": "open"` has that one name swapped in the TS expectation before
comparing. `mkdir` and the read and delete events name the same thing on both
sides.

## Not compared, by design

These are documented differences of the Python port (see the module
docstrings), not drift, and no case relies on them: the Python engine is
synchronous and its executor runs before the intercepted call (TS: after);
the Python engine keeps a copy of the event's `data` and rejects an event whose
`source`, `category`, `severity` or `description` is not a string; TS-only
call shapes (`fork`, `connect` with no host, Node's internal `[options, cb]`
form) and Python-only ones (`bytes` and `os.PathLike` paths, file descriptors)
have no counterpart. The TS monitors do not await `emit`, so an event a poll
emits after one that matched a rule is recorded before that rule's result; the
Python monitors record the result first. The cases put a matched event last in
its poll. The TS process monitor's `sustain()` of a finding still present on a
later poll, and the filesystem monitor's judgement of ARP's own log appends
(`excludeDirs`), are not ported and no case relies on them.
