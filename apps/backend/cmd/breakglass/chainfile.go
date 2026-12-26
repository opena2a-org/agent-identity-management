package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/record"
	recordstore "github.com/opena2a-org/agent-identity-management/apps/backend/internal/record/store"
)

// A chain file holds one chain: one JSON line per record, in sequence order.
// chain export writes it and chain verify reads it.

// exportTimeout bounds one export's database work, connection included.
const exportTimeout = 10 * time.Minute

const chainExportUsage = `Usage: aim-breakglass chain export --organization <id> --out <file>

Writes an organization's audit record chain to a new local file, one JSON line
per record in sequence order: seq, keyId, recordHash and the stored signed
envelope. The tenant part and the personal part of a record are left out: the
signed bytes are the retained part alone, which carries a salted commitment to
each of the other two. The file is created for its owner alone, and a file
that exists is left as it is.

Flags:
`

const chainVerifyUsage = `Usage: aim-breakglass chain verify --in <file> --public-key <hex>

Checks a file chain export wrote. It checks every signature and every link
from the chain's first public key, and accepts a later key only through a key
rotation record of the chain. It prints "verified, N records" with the chain's
id and the head of the file, or the first position that fails; a position is a
line of the file, counted from 1. It opens no database and reads no database
setting.

Flags:
`

// chainLine is one line of a chain file: one record of the chain.
type chainLine struct {
	// Seq is the sequence number the record's signed bytes name, null when
	// they name none.
	Seq *int64 `json:"seq"`
	// KeyID is the key identifier of the envelope's signature.
	KeyID string `json:"keyId"`
	// RecordHash is the stored record hash.
	RecordHash string `json:"recordHash"`
	// Envelope is the stored signed envelope.
	Envelope record.Envelope `json:"envelope"`
}

// lineOf returns the line of a record. It takes the envelope and the record
// hash and nothing else of the record, so the tenant part and the personal
// part, and their salts, never reach a chain file.
func lineOf(rec record.Record) chainLine {
	line := chainLine{
		Seq:        signedSeq(rec.Envelope),
		RecordHash: rec.RecordHash,
		Envelope:   rec.Envelope,
	}
	if len(rec.Envelope.Signatures) > 0 {
		line.KeyID = rec.Envelope.Signatures[0].KeyID
	}
	return line
}

// signedSeq reads opena2a.chain.seq from an envelope's payload. It returns
// nil when the payload names no sequence number that can be read. The value
// is only copied to the line: the verifier reads the payload itself.
func signedSeq(env record.Envelope) *int64 {
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil
	}
	var doc struct {
		OpenA2A struct {
			Chain struct {
				Seq *int64 `json:"seq"`
			} `json:"chain"`
		} `json:"opena2a"`
	}
	if err := json.Unmarshal(payload, &doc); err != nil {
		return nil
	}
	return doc.OpenA2A.Chain.Seq
}

// writeChainFile writes records to w, one line each.
func writeChainFile(w io.Writer, records []record.Record) error {
	out := bufio.NewWriter(w)
	for _, rec := range records {
		line, err := json.Marshal(lineOf(rec))
		if err != nil {
			return err
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Flush()
}

// lineFailure is the first line of a chain file that is not a line chain
// export writes.
type lineFailure struct {
	// position is the zero-based index of the line.
	position int
	detail   string
}

// readChainFile reads the lines of a chain file as records, up to the first
// line that is not a line chain export writes. A line is accepted only when
// it is, byte for byte, the line of the envelope and record hash it holds, so
// its seq and keyId are the ones its envelope names.
func readChainFile(data []byte) ([]record.Record, *lineFailure) {
	var records []record.Record
	for position := 0; len(data) > 0; position++ {
		var raw []byte
		raw, data, _ = bytes.Cut(data, []byte{'\n'})
		var line chainLine
		if err := json.Unmarshal(raw, &line); err != nil {
			return records, &lineFailure{position, "the line is not a JSON record line"}
		}
		rec := record.Record{Envelope: line.Envelope, RecordHash: line.RecordHash}
		want, err := json.Marshal(lineOf(rec))
		if err != nil || !bytes.Equal(raw, want) {
			return records, &lineFailure{position, "the line is not the line chain export writes for the envelope it holds"}
		}
		records = append(records, rec)
	}
	return records, nil
}

// chainExport runs chain export.
func chainExport(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("aim-breakglass chain export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	organization := fs.String("organization", "", "the organization's id (a UUID)")
	outPath := fs.String("out", "", "the file to write; it must not exist")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), chainExportUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "aim-breakglass chain export: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if *organization == "" {
		fmt.Fprintln(stderr, "aim-breakglass chain export: --organization is required")
		return exitUsage
	}
	orgID, err := uuid.Parse(*organization)
	if err != nil {
		fmt.Fprintf(stderr, "aim-breakglass chain export: --organization %q is not a UUID\n", *organization)
		return exitUsage
	}
	if *outPath == "" {
		fmt.Fprintln(stderr, "aim-breakglass chain export: --out is required")
		return exitUsage
	}

	ctx, cancel := context.WithTimeout(ctx, exportTimeout)
	defer cancel()
	db, code := openDatabase(getenv, stderr)
	if db == nil {
		return code
	}
	defer db.Close()

	status, ok := readChainState(ctx, db, "chain export", orgID, stderr)
	if !ok {
		return exitFailure
	}
	if status.ChainID == nil {
		fmt.Fprintf(stderr, "aim-breakglass chain export: the chain of organization %s has not started, so there is nothing to export\n", orgID)
		return exitFailure
	}
	records, err := recordstore.ReadChain(ctx, db, *status.ChainID)
	if err != nil {
		fmt.Fprintf(stderr, "aim-breakglass: %v\n", err)
		return exitFailure
	}
	if len(records) == 0 {
		fmt.Fprintf(stderr, "aim-breakglass chain export: chain %s holds no record, so there is nothing to export\n", *status.ChainID)
		return exitFailure
	}

	// The file is new and its owner's alone. One that exists is not opened.
	file, err := os.OpenFile(*outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "aim-breakglass chain export: %v\n", err)
		return exitFailure
	}
	err = writeChainFile(file, records)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		// The file is this invocation's own: it did not exist before.
		_ = os.Remove(*outPath)
		fmt.Fprintf(stderr, "aim-breakglass chain export: write %s: %v\n", *outPath, err)
		return exitFailure
	}
	fmt.Fprintf(stdout, "exported %s of chain %s to %s\n", countRecords(len(records)), *status.ChainID, *outPath)
	return exitOK
}

// chainVerify runs chain verify. It takes no environment and no database: the
// file and the key are all it reads.
func chainVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("aim-breakglass chain verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inPath := fs.String("in", "", "the file chain export wrote")
	publicKey := fs.String("public-key", "", "the chain's first public key: the raw Ed25519 key in hex, 64 characters")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), chainVerifyUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "aim-breakglass chain verify: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if *inPath == "" {
		fmt.Fprintln(stderr, "aim-breakglass chain verify: --in is required")
		return exitUsage
	}
	if *publicKey == "" {
		fmt.Fprintln(stderr, "aim-breakglass chain verify: --public-key is required")
		return exitUsage
	}
	rawKey, err := hex.DecodeString(*publicKey)
	if err != nil || len(rawKey) != ed25519.PublicKeySize {
		fmt.Fprintln(stderr, "aim-breakglass chain verify: --public-key is not an Ed25519 public key in hex, 64 characters")
		return exitUsage
	}
	key := record.PublicKey{Alg: record.AlgEd25519, Key: rawKey}

	data, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(stderr, "aim-breakglass chain verify: %v\n", err)
		return exitFailure
	}
	records, unread := readChainFile(data)
	res, err := record.Verify(records, key)
	if err != nil {
		fmt.Fprintf(stderr, "aim-breakglass chain verify: %v\n", err)
		return exitFailure
	}
	// The walk covers the lines before the first one that could not be read,
	// so a failure it reports comes first in the file.
	switch {
	case res.Failure != nil:
		fmt.Fprintf(stdout, "failed at position %d: %s: %s\n", res.Failure.Position+1, res.Failure.Kind, res.Failure.Detail)
		return exitFailure
	case unread != nil:
		fmt.Fprintf(stdout, "failed at position %d: not_an_export_line: %s\n", unread.position+1, unread.detail)
		return exitFailure
	case !res.OK():
		fmt.Fprintln(stdout, "failed: the file holds no record")
		return exitFailure
	}
	fmt.Fprintf(stdout, "verified, %s\n", countRecords(res.Verified))
	fmt.Fprintf(stdout, "%-18s%s\n", "chainId", res.Head.ChainID)
	fmt.Fprintf(stdout, "%-18s%s\n", "head", fmt.Sprintf("seq %d, hash %s", res.Head.Seq, res.Head.Hash))
	return exitOK
}

// countRecords writes a number of records in words.
func countRecords(n int) string {
	if n == 1 {
		return "1 record"
	}
	return fmt.Sprintf("%d records", n)
}
