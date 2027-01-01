package docresponsekeys

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// FreeForm names the keys whose value the pages present as free-form: what
// stands under one is chosen by whoever wrote it, not by the server, so no
// struct tag or map literal could name it. A key under one of these, at any
// depth, is counted and not checked; the key itself is checked like any
// other.
//
//   - metadata: the members stored with an agent by its caller, or with an
//     audit entry by the action it records, handed back as they were stored.
//   - claimMatches: the claims a workload enrolment rule asks of a token,
//     named by the issuer's tokens ("environment").
var FreeForm = []string{"metadata", "claimMatches"}

// Document is one Markdown file: its slash-separated name under the
// repository root, and its text.
type Document struct {
	Name string
	Text string
}

// Finding is a key of a response block that the source cannot emit.
type Finding struct {
	File string
	Line int
	Key  string
	Path string // the keys it stands under, "" at the top
}

// Report is what one scan found.
type Report struct {
	Blocks   []Block        // the response blocks read
	Keys     int            // the keys of those blocks that were checked
	FreeForm map[string]int // the keys left out, by the free-form key they stand under
	Gaps     []Finding
}

// Scan reads the response blocks of the documents, collects their keys and
// reports each one the source cannot emit. It opens no file: the caller reads
// the Markdown and the Go source.
func Scan(docs []Document, src *Source, freeForm []string) Report {
	report := Report{FreeForm: map[string]int{}}
	for _, doc := range docs {
		for _, block := range ResponseBlocks(doc.Name, doc.Text) {
			report.Blocks = append(report.Blocks, block)
		keys:
			for _, key := range Keys(block.Body, block.Line+1) {
				for _, free := range freeForm {
					if under(key.Path, free) {
						report.FreeForm[free]++
						continue keys
					}
				}
				report.Keys++
				if !src.Emits(key.Name) {
					report.Gaps = append(report.Gaps, Finding{File: doc.Name, Line: key.Line, Key: key.Name, Path: key.Path})
				}
			}
		}
	}
	return report
}

// MarkdownFiles returns the pages the test reads: docs/API.md and every .md
// file under docs/api, as slash-separated names under root, sorted.
func MarkdownFiles(root string) ([]string, error) {
	files := []string{"docs/API.md"}
	err := filepath.WalkDir(filepath.Join(root, "docs", "api"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Ext(path) == ".md" {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

// ReadDocuments reads the named files under root.
func ReadDocuments(root string, names []string) ([]Document, error) {
	docs := make([]Document, 0, len(names))
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		docs = append(docs, Document{Name: name, Text: string(data)})
	}
	return docs, nil
}
