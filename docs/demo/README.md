# Demo videos

Recorded walkthroughs of the README's Quick start, generated from the
documentation on a throwaway stack of released images with fixture data only.
The instrument is the source of truth for every video: re-running it
re-creates the recording, and the typed lines are extracted from the README at
the recorded commit, so a video cannot drift from the docs it shows.

## One command

```bash
docs/demo/render.sh quickstart-selfhosted --rehearsal
```

Prerequisites: Docker (Desktop or Engine with Compose v2), Node 22 on the
host for the lint and the census, and the VHS base image built once from a
hackmyagent checkout:

```bash
docker build -t hma-vhs:0.33.0 <hackmyagent>/docs/vhs/docker
```

Output: `docs/demo/out/quickstart-selfhosted/<video>.mp4`, its sidecar
`recording.json` (versions, digests, README commit, scene boundaries, edits,
hashes), `captions.srt`, and the census report. The `out/` directory is
ignored by git; this video is never committed.

## Terminal recording (README format)

```bash
docs/demo/record-quickstart.sh            # --dry-run prints what it would use and write
```

`quickstart.tape` records the Quick start in the terminal only: `aim-sdk
login --url http://localhost:8080`, then `secure()`, a call the agent holds and
a call it does not, at a reading pace (100 ms per typed character, a pause
before each Enter, and a hold after each step sized from
`quickstart.narration.json` and the lines on screen). The record script starts
the API alone from `stack/compose.yml` (nothing published on the host), renders
the tape in the terminal container with this checkout's `sdk/python`, and
writes, only when its checks pass:

| File | What it is |
|---|---|
| `quickstart.gif` | the recording (committed) |
| `quickstart-s1.png` to `-s4.png` | the last screen of each step (committed) |
| `quickstart-capture.txt` | the same lines run once more with `NO_COLOR=1`: the text version (committed) |
| `quickstart.json` | the sidecar, schema `demo-sidecar/2`: version, `prerelease`, hashes, steps, pace, edits (committed) |
| `out/quickstart.mp4` | the same recording as MP4 (not committed) |

Three dashboard steps happen off screen, through the API the dashboard calls,
by `quickstart-admin.py`: strict mode is set before the tape, the device code
is approved, and the agent is verified once it registers. The sidecar lists
them under `edits`. The checks: the README's outcomes appear in the recorded
session and the text version, a census of both finds no run secret, credential
shape, local path, email outside example.com or host outside the allow-list,
and the pace rule holds. Prerequisites are the ones above. Exit 0
rendered, 2 precondition, 3 a check failed (nothing written to `docs/demo`),
4 stack-safety refusal.

## How a render works

1. `render.sh` generates the run's secrets (0600, in a directory `mktemp -d`
   creates under `$TMPDIR`, deleted at the end) and starts `stack/compose.yml` as its own compose project
   `aimdemo-<utc-stamp>`: the quickstart's Postgres, Redis, AIM server and
   dashboard images pinned by digest (`stack/images.env`), a loopback
   forwarder (`lib/gw.mjs`), and the two recorders. Nothing is published on
   the host and no container has a fixed name, so it cannot collide with a
   quickstart stack on the same machine.
2. The terminal recorder (`terminal/`, VHS) plays `<slug>/tape.tape`. Every
   visible typed line is a Quick start line (`lib/lint.mjs` refuses anything
   else); Hide blocks prepare and wait, and never change an outcome.
3. The browser recorder (`browser/`, Playwright) follows the terminal through
   its transcript and cue files, performs every step the viewer would
   perform on the real dashboard, and writes its scene timestamps and a text
   snapshot of every scene.
4. `lib/edit.mjs` joins the threads at the recorded boundaries, holds frames
   where captions need reading time, burns the captions from
   `<slug>/narration.md` into their own band under the 1600x900 content, adds
   the title and end cards (`lib/card.html`), and writes an H.264 MP4 at
   1920x1080, 30 fps, no audio, plus the sidecar.
5. `lib/census.mjs` scans the transcript, the dashboard text snapshots, the
   captions and the cards for the run's secrets, credential shapes, local
   paths, foreign emails and hosts, with a planted-canary control. A
   tab-separated file of extra classes (`class`, regex, canary) can be added
   through `DEMO_FORBIDDEN_FILE`; the lint reads it too.
6. The stack is stopped and removed with its volumes and network.

## Rehearsal and counted renders

A rehearsal (`--rehearsal`) installs this checkout's `sdk/python` instead of
the published package, may type the lines listed in
`<slug>/rehearsal-lines.txt` (each one a gap the README owes), and burns a
REHEARSAL watermark on every frame. It is for measuring the walkthrough and is
never uploaded.

A counted render types `pip install "aim-sdk[rich]"` against PyPI and refuses to run
(exit 2) unless the README shows the self-hosted login, PyPI carries a release
whose login is the device grant, and the pinned images were built at or after
the commit that added it. Exit 3 is a lint or census failure, exit 4 a
stack-safety refusal.

## Narration

`<slug>/narration.md` (format `aim-demo-narration/1`) is the single source of
the on-screen captions and of the voice track a later change adds: one scene
header per scene, one caption per line, plain sentences, at most 84 characters
wrapped at 42, never faster than 15 characters per second. The cards' text
comes from the same file.

## Fixture identities

Organization and administrator as the server creates them, the administrator's
email `admin@example.com`, a password generated per run and only ever typed
masked, the agent `my-first-agent` with `db:read` granted and `db:write`
refused, hosts `localhost:3000` and `localhost:8080`. No token, code, log line
or credential file content appears on screen; the census enforces it.

## Measured walk

```bash
python3 scripts/first-agent-walk.py       # --check compares the record with the README and writes nothing
```

Counts the acts of the README's Quick start from its text (commands typed,
trips out of the terminal). A dashboard step is listed with the API call the
page makes, as a step a person does by hand today. Where a Docker daemon
answers and ports 8080 and 3000 are free, it starts
`docker-compose.quickstart.yml` itself, does each act in the README's order and
times it from the first command, the SDK's install, to the refused call.

The record is `docs/captures/first-agent-walk.json`, with the commit it was
measured at. It holds a time only from such a run, and only while the Quick
start's text, the section it sends a self-hosted reader to, the files the stack
starts from, the script and the SDK version are those of that run; every other
run, `--running-stack` on a stack that was already up among them, writes
`"seconds": null` with the reason. The commands of the section the Quick start
sends a self-hosted reader to for the dashboard's SDK download are counted from
that section and named in the record as not typed by the walk.
`sdk/python/tests/test_first_agent_walk_record.py` fails when the Quick start
changes and the record was not measured again, and when a record holds a time
no such run gave.
