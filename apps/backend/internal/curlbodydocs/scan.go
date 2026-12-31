package curlbodydocs

import (
	"os"
	"path/filepath"
	"sort"
)

// ReasonNoRoute is the reason for a command whose method and path reach no
// route the scanner read from the server's source.
const ReasonNoRoute = "no route read from the server's source answers this method and path"

// Mismatch is a top-level key of a curl body that is not a JSON field name of
// the type the route's handler parses the body into.
type Mismatch struct {
	File  string
	Line  int
	Route string // the registered route, as METHOD /path/:param
	Key   string
}

// UnreadCommand is a command that could not be compared, with the reason.
type UnreadCommand struct {
	File   string
	Line   int
	Route  string // method and path as the document writes them
	Reason string
}

// Report is what one scan found.
type Report struct {
	Found      int // curl commands that send a body to a path under /api/
	Checked    int // of those, the ones compared with a handler's body type
	Mismatches []Mismatch
	Unread     []UnreadCommand
}

// Document is one Markdown file: its slash-separated name under the
// repository root, and its text.
type Document struct {
	Name string
	Text string
}

// Scan compares the curl bodies of the Markdown documents with the body types
// of the handlers the package in routeDir registers. It is handed each
// document's text and opens no Markdown file itself: the caller, which knows
// where the documents are, reads them.
func Scan(markdown []Document, src *Source, routeDir string) (Report, error) {
	var report Report
	table, err := src.Routes(routeDir)
	if err != nil {
		return report, err
	}
	fields := map[string]*BodyType{}
	reasons := map[string]string{}
	for _, doc := range markdown {
		for _, cmd := range MarkdownCommands(doc.Name, doc.Text) {
			report.Found++
			unread := func(reason string) {
				report.Unread = append(report.Unread, UnreadCommand{File: cmd.File, Line: cmd.Line, Route: cmd.Route(), Reason: reason})
			}
			if cmd.Unread != "" {
				unread(cmd.Unread)
				continue
			}
			route, ok := table.Resolve(cmd.Method, cmd.Path)
			if !ok {
				unread(ReasonNoRoute)
				continue
			}
			key := route.Method + " " + route.Path
			if _, done := reasons[key]; !done {
				fields[key], reasons[key] = table.BodyFields(route)
			}
			if fields[key] == nil {
				unread(reasons[key])
				continue
			}
			report.Checked++
			for _, k := range cmd.Keys {
				if !fields[key].Reads(k) {
					report.Mismatches = append(report.Mismatches, Mismatch{File: cmd.File, Line: cmd.Line, Route: key, Key: k})
				}
			}
		}
	}
	return report, nil
}

// MarkdownFiles returns the Markdown files the test reads: README.md, every
// .md file under docs/, and the three SDK READMEs, as slash-separated names
// under root, sorted.
func MarkdownFiles(root string) ([]string, error) {
	files := []string{"README.md", "sdk/python/README.md", "sdk/java/README.md", "sdk/typescript/README.md"}
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(path string, d os.DirEntry, err error) error {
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
