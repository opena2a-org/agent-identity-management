`go -C apps/backend run ./cmd/aim-goal check ../../examples/goal-check/goal.json --from ../../examples/goal-check/wider`, run from the root of the repository, prints a report with one EXTRA line: agents of kind payments-writer can use role-a, and nobody asked for it.

# Goal check

You state a goal in one sentence. The check compares it with exported settings. It prints what was asked, what is allowed and what is extra.

You need Go and a clone of this repository. Nothing else. The command starts no server and makes no network call. It needs no credential.

## The output

This is the real output of the command above.

```
GOAL   agents of kind invoice-reader may use role-a and nothing else
READ   3 of 3 sources, 3 resources
ASKED 1     ALLOWED 2     EXTRA 1     MISSING 0        EXTRA
  asked + allowed   invoice-reader -> role-a
  allowed only      payments-writer -> role-a
  other doors       2 entries that are not agent kinds may also use role-a
                      person: dana@example.com (roles.json, role-a rule 2)
                      system: nightly-backup (roles.json, role-a rule 3)
  other doors       2 entries that are not agent kinds may use 2 resources that no agent kind may use
EXTRA: agents of kind payments-writer can use role-a. Nobody asked for it. Source: roles.json, role-a rule 4.
exit status 2
```

The last line comes from `go run`. It prints the exit code of the program and then exits with 1 itself. Build the program to get the exit code in your shell:

```
go -C apps/backend build -o /tmp/aim-goal ./cmd/aim-goal
/tmp/aim-goal check examples/goal-check/goal.json --from examples/goal-check/wider
echo $?
```

The first run builds the backend packages, so it can take a minute. Later runs take about a second.

## How to read it

- `GOAL` is the goal in one sentence. "And nothing else" is part of every goal.
- `READ` says how many of the sources the export names were read, and how many resources they list.
- `ASKED` counts the pairs (agent kind, resource) the goal holds. `ALLOWED` counts the pairs the settings accept. `EXTRA` counts the pairs that are allowed and not asked. `MISSING` counts the pairs that are asked and not allowed.
- The last word of that line is the result. It is `MATCH` only when allowed equals asked and every source was read.
- Each row under it is one pair. `any other` is a made-up kind that no rule defines. It stands for the kinds that do not exist yet. Only a pattern can reach it.
- `other doors` lists entries that are not agent kinds: people, other systems. They are shown and never judged.
- Each finding has one line of its own, at the end.

## The files here

| File or folder | What it holds | Result with `goal.json` | Exit code |
| --- | --- | --- | --- |
| `goal.json` | The goal: agents of kind invoice-reader may use role-a and nothing else. | | |
| `goal-pattern.json` | The same goal stated as the pattern `invoice-*`. | | |
| `match/` | An export that allows exactly the goal. | `MATCH` | 0 |
| `wider/` | One more kind accepted: role-a also accepts payments-writer. | one `EXTRA` line | 2 |
| `open-pattern/` | role-a accepts the pattern `invoice-*`. | `EXTRA: role-a accepts any agent (pattern invoice-*). The goal names one kind.` | 2 |
| `unknown-condition/` | role-a accepts payments-writer under a condition the reader does not know. | `EXTRA, cannot decide`, with the condition named | 2 |
| `not-read/` | The manifest names a source whose file is not there. | `MATCH in what was read` and a `NOT READ` line | 3 |

`open-pattern/` with `goal-pattern.json` is a `MATCH` with exit code 0. The goal states the same pattern the setting has.

To try another one, change the last word of the command: `--from ../../examples/goal-check/match`.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | MATCH. Allowed equals asked, and every source was read. |
| 2 | EXTRA. At least one pair is allowed and was not asked. |
| 3 | NOT READ. A source could not be read and no EXTRA exists. The result holds only for what was read. |
| 4 | MISSING. Only missing pairs exist: asked and not allowed. |
| 1 | The check did not run: wrong arguments, or a goal or a folder that cannot be used. |

## What this proves and what it does not

It proves one thing. The exported settings in the folder allow exactly what the goal asks, or they do not, and the report says where they differ.

It does not prove more than that.

- It compares a goal with exported settings. It does not read a live system yet. If the export is old or wrong, the result is about the export.
- It does not test that an agent really gets through. No agent is started and no request is sent.
- A source that was not read is not judged. The report says so and never prints the bare word MATCH then.
- A condition the reader does not understand is not judged either. It is counted as extra and named.
- Other doors are listed and not judged. A person who may use role-a does not change the result.

## Write your own

The goal file is a list of triples:

```json
{
  "goal": [
    { "kind": "invoice-reader", "action": "use", "resource": "role-a" }
  ]
}
```

A kind with a `*` in it is a pattern. The action is printed in the goal sentence. The comparison is made on the kind and the resource.

The form of the export folder is described in [`apps/backend/internal/goalsource/file/README.md`](../../apps/backend/internal/goalsource/file/README.md).
