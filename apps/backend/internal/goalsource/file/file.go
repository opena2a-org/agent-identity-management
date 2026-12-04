// Package file reads exported settings from a folder of JSON files. The form
// of the files is written down in the README of this folder.
package file

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/domain"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/goalsource"
)

// ManifestName is the file that names every source of an export.
const ManifestName = "manifest.json"

// Condition types this reader understands. Any other type is a condition it
// cannot decide.
const (
	// ConditionAlways changes nothing: the entry holds as written.
	ConditionAlways = "always"
	// ConditionNever turns the entry off: it accepts nobody.
	ConditionNever = "never"
)

type manifest struct {
	Sources []manifestSource `json:"sources"`
}

type manifestSource struct {
	Name    string `json:"name"`
	File    string `json:"file"`
	NotRead string `json:"notRead"`
}

type sourceFile struct {
	Kinds     []string       `json:"kinds"`
	Resources []resourceJSON `json:"resources"`
}

type resourceJSON struct {
	Name       string        `json:"name"`
	Accepts    []acceptJSON  `json:"accepts"`
	Patterns   []patternJSON `json:"patterns"`
	OtherDoors []doorJSON    `json:"otherDoors"`
	Refuses    []refusalJSON `json:"refuses"`
}

type acceptJSON struct {
	Kind       string          `json:"kind"`
	Where      string          `json:"where"`
	Conditions []conditionJSON `json:"conditions"`
}

type patternJSON struct {
	Pattern    string          `json:"pattern"`
	Where      string          `json:"where"`
	Conditions []conditionJSON `json:"conditions"`
}

type conditionJSON struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type doorJSON struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Where string `json:"where"`
}

type refusalJSON struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

type resource struct {
	accepts   []goalsource.Accepted
	patterns  []goalsource.Pattern
	undecided []goalsource.Condition
	doors     []goalsource.Door
	refusals  []goalsource.Refusal
}

// Export is one folder of exported settings, read once by Load.
type Export struct {
	kinds     map[string]bool
	resources map[string]*resource
	named     int
	notRead   []goalsource.Unread
}

var _ goalsource.Source = (*Export)(nil)

// Load reads the manifest of a folder and every source the manifest names. A
// source that cannot be read does not stop the load: it is kept and reported
// by NotRead. Load fails only when the manifest itself cannot be used, since
// then nothing says what the export holds.
func Load(folder string) (*Export, error) {
	// The folder is the one the operator named on their own command line.
	// os.Root keeps every read inside it: a file name in the manifest that
	// points outside the folder is refused, not followed.
	root, err := os.OpenRoot(folder) //nolint:gosec // G304: the operator's own --from folder; every later read goes through os.Root and cannot leave it
	if err != nil {
		return nil, fmt.Errorf("cannot open the folder %s: %s", folder, plainReason(err))
	}
	defer root.Close()

	raw, err := root.ReadFile(ManifestName) //nolint:gosec // G304: a constant file name, read through os.Root inside the operator's own folder
	if err != nil {
		return nil, fmt.Errorf("cannot read %s in %s: %s", ManifestName, folder, plainReason(err))
	}
	var m manifest
	if err := decodeStrict(raw, &m); err != nil {
		return nil, fmt.Errorf("cannot use %s in %s: %s", ManifestName, folder, err)
	}
	if len(m.Sources) == 0 {
		return nil, fmt.Errorf("%s in %s names no source", ManifestName, folder)
	}

	e := &Export{
		kinds:     map[string]bool{},
		resources: map[string]*resource{},
		named:     len(m.Sources),
	}
	for i, s := range m.Sources {
		name := s.Name
		if name == "" {
			name = s.File
		}
		if name == "" {
			name = fmt.Sprintf("source %d", i+1)
		}
		switch {
		case s.NotRead != "":
			e.notRead = append(e.notRead, goalsource.Unread{Source: name, Reason: s.NotRead})
		case s.File == "":
			e.notRead = append(e.notRead, goalsource.Unread{Source: name, Reason: "the manifest gives no file for it"})
		default:
			if reason := e.readSource(root, s.File); reason != "" {
				e.notRead = append(e.notRead, goalsource.Unread{Source: name, Reason: reason})
			}
		}
	}
	return e, nil
}

// readSource reads one source file into the export. It returns the reason
// when the file could not be read, and adds nothing from the file then.
func (e *Export) readSource(root *os.Root, name string) string {
	raw, err := root.ReadFile(name) //nolint:gosec // G304: the name comes from the manifest and is read through os.Root, which refuses any path that leaves the operator's folder
	if err != nil {
		return plainReason(err)
	}
	var f sourceFile
	if err := decodeStrict(raw, &f); err != nil {
		return "not in the form this reader knows: " + err.Error()
	}
	if reason := validate(f); reason != "" {
		return reason
	}

	for _, k := range f.Kinds {
		e.kinds[k] = true
	}
	for _, r := range f.Resources {
		res := e.resources[r.Name]
		if res == nil {
			res = &resource{}
			e.resources[r.Name] = res
		}
		for _, a := range r.Accepts {
			where := whereText(name, r.Name, a.Where)
			open, off := sortConditions(a.Conditions)
			switch {
			case off:
				// A "never" condition: the entry accepts nobody.
			case len(open) > 0:
				for _, text := range open {
					res.undecided = append(res.undecided, goalsource.Condition{Text: text, Kind: a.Kind, Where: where})
				}
			default:
				res.accepts = append(res.accepts, goalsource.Accepted{Kind: a.Kind, Where: where})
			}
			e.kinds[a.Kind] = true
		}
		for _, p := range r.Patterns {
			where := whereText(name, r.Name, p.Where)
			open, off := sortConditions(p.Conditions)
			switch {
			case off:
			case len(open) > 0:
				for _, text := range open {
					res.undecided = append(res.undecided, goalsource.Condition{Text: text, Where: where})
				}
			default:
				res.patterns = append(res.patterns, goalsource.Pattern{Pattern: p.Pattern, Where: where})
			}
		}
		for _, d := range r.OtherDoors {
			res.doors = append(res.doors, goalsource.Door{Name: d.Name, Type: d.Type, Where: whereText(name, r.Name, d.Where)})
		}
		for _, x := range r.Refuses {
			res.refusals = append(res.refusals, goalsource.Refusal{Kind: x.Kind, Reason: x.Reason})
		}
	}
	return ""
}

// validate returns why a source file cannot be used, or "" when it can.
func validate(f sourceFile) string {
	for _, k := range f.Kinds {
		if reason := badKind(k); reason != "" {
			return reason
		}
	}
	for i, r := range f.Resources {
		if strings.TrimSpace(r.Name) == "" {
			return fmt.Sprintf("resource %d has no name", i+1)
		}
		for _, a := range r.Accepts {
			if reason := badKind(a.Kind); reason != "" {
				return "resource " + r.Name + ": " + reason
			}
			if domain.IsKindPattern(a.Kind) {
				return fmt.Sprintf("resource %s: the kind %q is a pattern and belongs under patterns", r.Name, a.Kind)
			}
		}
		for _, p := range r.Patterns {
			if !domain.IsKindPattern(p.Pattern) {
				return fmt.Sprintf("resource %s: the pattern %q has no * and belongs under accepts", r.Name, p.Pattern)
			}
		}
		for _, d := range r.OtherDoors {
			if strings.TrimSpace(d.Name) == "" {
				return "resource " + r.Name + ": an other door has no name"
			}
		}
	}
	return ""
}

func badKind(kind string) string {
	switch {
	case strings.TrimSpace(kind) == "":
		return "a kind has no name"
	case kind == domain.AnyOtherKind:
		return fmt.Sprintf("the kind name %q is reserved", domain.AnyOtherKind)
	}
	return ""
}

// sortConditions splits the conditions of an entry into the ones this reader
// cannot decide, and whether a "never" turns the entry off.
func sortConditions(conditions []conditionJSON) (open []string, off bool) {
	for _, c := range conditions {
		switch c.Type {
		case ConditionAlways:
		case ConditionNever:
			off = true
		default:
			open = append(open, conditionText(c))
		}
	}
	return open, off
}

func conditionText(c conditionJSON) string {
	switch {
	case c.Type != "" && c.Text != "":
		return c.Type + " (" + c.Text + ")"
	case c.Text != "":
		return c.Text
	case c.Type != "":
		return c.Type
	}
	return "a condition with no type"
}

func whereText(file, resourceName, where string) string {
	if where == "" {
		return file + ", resource " + resourceName
	}
	return file + ", " + where
}

// decodeStrict refuses a field this reader does not know. A field it skipped
// would be a setting it did not compare.
func decodeStrict(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value in the file")
	}
	return nil
}

// plainReason turns a file error into a few plain words, with no local path.
func plainReason(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "file not found"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return err.Error()
}

// Kinds lists every agent kind the export names, sorted.
func (e *Export) Kinds() []string {
	out := make([]string, 0, len(e.kinds))
	for k := range e.kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Resources lists every resource the export lists, sorted.
func (e *Export) Resources() []string {
	out := make([]string, 0, len(e.resources))
	for r := range e.resources {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// Accepts lists the kinds a resource accepts by name.
func (e *Export) Accepts(name string) []goalsource.Accepted {
	if r := e.resources[name]; r != nil {
		return r.accepts
	}
	return nil
}

// Patterns lists the patterns a resource accepts.
func (e *Export) Patterns(name string) []goalsource.Pattern {
	if r := e.resources[name]; r != nil {
		return r.patterns
	}
	return nil
}

// Undecided lists the conditions on a resource this reader cannot decide.
func (e *Export) Undecided(name string) []goalsource.Condition {
	if r := e.resources[name]; r != nil {
		return r.undecided
	}
	return nil
}

// OtherDoors lists the entries of a resource that are not agent kinds.
func (e *Export) OtherDoors(name string) []goalsource.Door {
	if r := e.resources[name]; r != nil {
		return r.doors
	}
	return nil
}

// Refusals lists the reasons the export gives for kinds a resource refuses.
func (e *Export) Refusals(name string) []goalsource.Refusal {
	if r := e.resources[name]; r != nil {
		return r.refusals
	}
	return nil
}

// SourcesNamed is the number of sources the manifest names.
func (e *Export) SourcesNamed() int {
	return e.named
}

// NotRead lists the sources the manifest names that could not be read.
func (e *Export) NotRead() []goalsource.Unread {
	return e.notRead
}
