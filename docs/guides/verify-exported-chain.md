# Verify an exported record chain with no database

This guide is for someone who has to check AIM's audit records away from the server: an auditor who is handed a file, or an operator after an incident. It exports an organization's chain to a file, gets the public key, and verifies the file on a machine that has no AIM server and no database.

The commands are two subcommands of `aim-breakglass`, the operator's command. [The API reference](../API.md#the-chain-as-a-file-aim-breakglass-chain-export-and-chain-verify) describes the format of the file in full.

> **In this build no server starts a chain.** The export, the verifier and the record key are in place, and nothing writes records to a chain yet ([Record Signing Key](../DEPLOYMENT.md#record-signing-key)). Until a chain has started, `chain export` says so, exits 1 and writes no file:
>
> ```text
> aim-breakglass chain export: the chain of organization 1b4e28ba-2fa1-11d2-883f-0016d3cca427 has not started, so there is nothing to export
> ```

## What the chain is, and what a pass means

**The chain** is an organization's audit records in sequence order, from a genesis record at sequence 0, where each record is signed and each later record holds the SHA-256 hash of the one before it.

**A pass proves** that every record in the file has the bytes that were signed, under the public key you gave or a later key that a key rotation record in the chain names, and that no record is missing, added or out of order between the genesis and the head the command prints.

**A pass does not prove** any of these:

- **That the file reaches the end of the chain.** A file with its last lines cut off still verifies, with an earlier head. [Compare the head](#5-compare-the-head) to find that.
- **That the holder of the record key did not write a different chain.** Whoever holds the signing key can sign new records in place of old ones, and those verify.
- **That what a record says is true, or that every event was recorded.** The check is of signatures and links, not of what the records say. A record's timestamp is signed and is not checked against anything.
- **Anything about the tenant part and the personal part of a record.** The export leaves both out. The file holds only a salted commitment to each.
- **Which organization the chain belongs to.** The command prints the chain's id. The server's operator can say whose chain that is, with `aim-breakglass chain status --organization <organization-id>`.

## 1. Get the command

The backend image that `infrastructure/docker/Dockerfile.backend` builds holds it at `/app/aim-breakglass`. For the machine that verifies, build it from a checkout of this repository, with Go installed:

```bash
cd apps/backend
go build -o /tmp/aim-breakglass ./cmd/breakglass
```

## 2. Export the chain

The operator runs this next to the server, since it reads the server's database: through `POSTGRES_HOST` and the other `POSTGRES_*` variables when `POSTGRES_HOST` is set, and through `DATABASE_URL` otherwise. With the repository's `docker-compose.yml`, the backend container has them already:

```bash
docker compose exec backend /app/aim-breakglass chain export --organization <organization-id> --out /tmp/chain.jsonl
docker compose cp backend:/tmp/chain.jsonl chain.jsonl
docker compose exec backend rm /tmp/chain.jsonl
```

- `--organization` is the organization's id, a UUID.
- `--out` is the file to write. It must not exist: a file that exists is left as it is, and the command exits 1. The new file can be read by its owner alone.

It prints one line:

```text
exported 3 records of chain a0aa5473-3cc6-48cb-9d84-580570dc00a8 to /tmp/chain.jsonl
```

The file holds one JSON line per record, in sequence order, with four members:

| Member | What it is |
|---|---|
| `seq` | The record's sequence number, 0 at the genesis |
| `keyId` | The id of the key that signed the record |
| `recordHash` | The stored SHA-256 hash of the record's signed bytes, in hex |
| `envelope` | The stored signed envelope: the signed bytes in base64, their type and the signature |

## 3. Get the public key

The verifier needs the chain's **first** public key, as 64 hex characters. It fetches no key itself, so you get the key and pass it in. The server publishes the public half of its record key in its key set, `GET /.well-known/jwks.json`, with no sign-in. This prints the status, the key id and the key of each entry whose purpose is `record`:

```bash
curl -s http://localhost:8080/.well-known/jwks.json | jq -r '.keys[] | select(.purpose == "record") | [.status, .kid, .x] | @tsv'
```

Take the entry whose `kid` is the key id on the first line of the file:

```bash
head -n 1 chain.jsonl | jq -r .keyId
```

That entry can have the status `retired`: the record key changes when the server's master key is rotated, and the chain still starts with the earlier one. If no entry has that `kid`, use a copy of the key set saved earlier. [Record Signing Key](../DEPLOYMENT.md#record-signing-key) says when a key leaves the set.

The key set gives the key as `x`, in base64url, and the verifier takes hex. This converts it:

```bash
X='<the x of that entry>'
printf '%s=' "$X" | tr '_-' '/+' | base64 -d | od -An -v -tx1 | tr -d ' \n'
```

Get the key from the server over a connection you trust, or from a copy saved before the incident. Do not take it from the file: the genesis record names its own first key, so a file someone made up verifies under the key it names.

## 4. Verify the file

On any machine, with the file and the key:

```bash
/tmp/aim-breakglass chain verify --in chain.jsonl --public-key <public-key-hex>
```

- `--in` is the file `chain export` wrote.
- `--public-key` is the key from step 3.

The command reads these two and nothing else. It opens no database and reads no database setting.

**On a pass** it prints the number of records, the chain's id and the head, which is the last record of the file, and exits 0:

```text
verified, 3 records
chainId           a0aa5473-3cc6-48cb-9d84-580570dc00a8
head              seq 2, hash 740f5cfdee27f42aef9a7e9c95310bec95cba1bd9445cdfaac3716c53dfccf52
```

**On a file that was changed after export** it prints the first position that fails, the kind of failure and what was found, and exits 1. A position is a line of the file, counted from 1. This is a file whose second record was edited:

```text
failed at position 2: modified_record: the stored record hash is not the hash of the stored canonical bytes
```

This is one whose second line was removed:

```text
failed at position 2: removed_record: sequence number 2 sits where 1 belongs, and 1 is nowhere after it
```

And this is one where a line is no longer in the form `chain export` writes, here because its `seq` was edited:

```text
failed at position 2: not_an_export_line: the line is not the line chain export writes for the envelope it holds
```

A failure at position 1 with this text usually means that the key is not the one that signed the first record, so check step 3 before you suspect the file:

```text
failed at position 1: bad_signature: the verifier holds no key by the signature's key identifier
```

## 5. Compare the head

Lines cut from the end leave nothing in the file to find. To find that, you need a head noted earlier and kept away from the server. The operator reads the current one with `aim-breakglass chain status --organization <organization-id>`, and an organization's admin with `GET /api/v1/admin/audit-logs/chain/head`.

The file must hold the record that head names. For a noted head of sequence number 2, this prints the hash the file has there:

```bash
jq -r 'select(.seq == 2) | .recordHash' chain.jsonl
```

The same hash as the noted one means that the file, once it verifies, holds the same chain up to that record. No output means that the file ends before it. Another hash means that the chain was replaced from that record or an earlier one.

## Exit codes

| Code | `chain export` | `chain verify` |
|---|---|---|
| 0 | The file was written | Every record in the file verified |
| 1 | No file was written: the database cannot be reached, the organization is unknown, its chain has not started, or the file exists or cannot be written | The file does not verify, holds no record or cannot be read |
| 2 | A flag is missing or wrong, or no usable database is configured | A flag is missing or wrong, for example a key that is not 64 hex characters |

What `chain verify` finds in the file goes to standard output. A file it cannot read and a wrong flag are reported on standard error.
