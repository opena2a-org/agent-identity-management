# Exported settings as a folder of JSON files

This folder holds one source of settings for the goal check: a reader for a folder of JSON files. The form is neutral. It names no system. An exporter for any system can write it.

The reader makes no network call and needs no credential. It reads only files inside the folder it is given. A file name that points outside the folder is refused.

## The folder

```
FOLDER/
  manifest.json     names every source of the export
  kinds.json        one source file
  roles.json        another source file
```

The file names are free, apart from `manifest.json`.

## manifest.json

```json
{
  "sources": [
    { "name": "agent kinds", "file": "kinds.json" },
    { "name": "roles", "file": "roles.json" },
    { "name": "roles of team b", "notRead": "the exporter was refused access" }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `name` | The name the report uses for the source. When it is left out, the file name is used. |
| `file` | The source file, inside the folder. |
| `notRead` | Set by the exporter when it could not read the source. It holds the reason. No file is read for this source. |

Every source the export should cover belongs in the manifest, also the ones the exporter could not read. That is how the check knows what it did not see.

A folder with no `manifest.json`, or with a manifest that names no source, is refused. The check does not run then.

## A source file

```json
{
  "kinds": ["invoice-reader", "payments-writer"],
  "resources": [
    {
      "name": "role-a",
      "accepts": [
        { "kind": "invoice-reader", "where": "role-a rule 1" },
        {
          "kind": "payments-writer",
          "where": "role-a rule 4",
          "conditions": [
            { "type": "source-network", "text": "the caller comes from network 10.20.0.0/16" }
          ]
        }
      ],
      "patterns": [
        { "pattern": "invoice-*", "where": "role-a rule 5" }
      ],
      "otherDoors": [
        { "name": "dana@example.com", "type": "person", "where": "role-a rule 2" }
      ],
      "refuses": [
        { "kind": "report-builder", "reason": "role-a rule 6 was removed on review" }
      ]
    }
  ]
}
```

Both top fields are optional. A file may hold only kinds, only resources, or both.

| Field | Meaning |
| --- | --- |
| `kinds` | Agent kinds that exist. A kind a resource accepts is counted as well, so it need not be listed twice. |
| `resources[].name` | The resource. The same resource in two files is one resource. |
| `accepts[]` | A setting that accepts agents of one kind, by name. |
| `patterns[]` | A setting that accepts every kind whose name matches a pattern. `*` stands for any run of characters. A pattern must hold a `*`. |
| `where` | Where the setting says so, in words a person can follow back. The report prints it after the file name. |
| `conditions[]` | Conditions on an `accepts` or a `patterns` entry. See below. |
| `otherDoors[]` | Entries that are not agent kinds and may also use the resource: people, other systems. `type` is free text. |
| `refuses[]` | The reason the export gives for a kind the resource does not accept. The report prints it on a MISSING line. |

The kind name `any other` is reserved. The check uses it for the kinds that do not exist yet.

## Conditions

This reader understands two condition types.

| Type | Meaning |
| --- | --- |
| `always` | Changes nothing. The entry holds as written. |
| `never` | Turns the entry off. It accepts nobody. |

Any other type is a condition this reader cannot decide. The entry is not counted as a plain accept. The check counts the pair as extra and names the condition, as the type followed by the `text` in brackets.

- On an `accepts` entry, the pair is the kind of the entry and the resource.
- On a `patterns` entry, the pair is the `any other` kind and the resource.

A kind that another entry accepts with no open condition is decided, and its condition is not reported.

## What is not read

A source is reported as not read, and nothing from it is used, when:

- its file is not there or cannot be opened;
- its file is not JSON;
- its file holds a field this reader does not know. A field it skipped would be a setting it did not compare;
- a resource has no name, a kind has no name, a kind under `accepts` is a pattern, or a pattern under `patterns` has no `*`;
- it uses the reserved kind name;
- the exporter set `notRead`.

The check then prints `NOT READ`, with the source and the reason, and never prints the bare word MATCH.

## Adding a reader for another form

A reader implements the `Source` interface in `../source.go` and lives in a folder of its own beside this one. The goal, the comparison and the interface name no product. A test in `../neutral_test.go` keeps the list of names and fails if one appears in those three files.
