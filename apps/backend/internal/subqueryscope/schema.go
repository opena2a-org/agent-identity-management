package subqueryscope

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// organizationColumn is the column that makes a table organization-scoped.
const organizationColumn = "organization_id"

// schema holds the columns of each table the migrations leave standing. A
// table whose columns no migration writes out (made from a query or from
// another table's shape) has a nil set.
type schema map[string]map[string]bool

// OrganizationTables applies the migrations of a folder, in the order
// cmd/migrate applies them (by file name, subfolders left out), and returns
// the tables that have an organization_id column after the last one. It fails
// for a table whose columns the migrations do not write out, since whether
// that one has the column cannot be read.
func OrganizationTables(fsys fs.FS, dir string) (map[string]bool, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		// cmd/migrate leaves the consolidated schema out too.
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && !strings.HasPrefix(e.Name(), "V1__consolidated") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	s := schema{}
	for _, name := range names {
		text, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		s.apply(lex(string(text)))
	}
	tables := map[string]bool{}
	for name, columns := range s {
		if columns == nil {
			return nil, fmt.Errorf("the migrations create table %s without writing its columns out: whether it has %s cannot be read", name, organizationColumn)
		}
		if columns[organizationColumn] {
			tables[name] = true
		}
	}
	return tables, nil
}

func skipWords(toks []tok, i int, words ...string) int {
	for i < len(toks) && toks[i].is(words...) {
		i++
	}
	return i
}

// tableName reads a table's name at i, past the schema written before it.
func tableName(toks []tok, i int) (name string, next int) {
	if i >= len(toks) || toks[i].kind != kWord {
		return "", i
	}
	for i+2 < len(toks) && toks[i+1].punct(".") && toks[i+2].kind == kWord {
		i += 2
	}
	return toks[i].text, i + 1
}

// closing returns the index of the parenthesis that closes the one at i.
func closing(toks []tok, i int) int {
	depth := 0
	for j := i; j < len(toks); j++ {
		if toks[j].punct("(") {
			depth++
		} else if toks[j].punct(")") {
			if depth--; depth == 0 {
				return j
			}
		}
	}
	return len(toks)
}

// splitTop splits tokens at the commas outside any parenthesis.
func splitTop(toks []tok) [][]tok {
	var parts [][]tok
	depth, start := 0, 0
	for i, t := range toks {
		switch {
		case t.punct("("):
			depth++
		case t.punct(")"):
			depth--
		case t.punct(",") && depth == 0:
			parts = append(parts, toks[start:i])
			start = i + 1
		}
	}
	return append(parts, toks[start:])
}

// apply follows the CREATE TABLE, ALTER TABLE and DROP TABLE statements of one
// migration, those inside a DO block included.
func (s schema) apply(toks []tok) {
	n := len(toks)
	for i := 0; i < n; i++ {
		switch {
		case toks[i].is("create"):
			j := skipWords(toks, i+1, "unlogged")
			if j >= n || !toks[j].is("table") {
				continue // a temporary table does not stand after the migration
			}
			name, next := tableName(toks, skipWords(toks, j+1, "if", "not", "exists"))
			if name == "" {
				continue
			}
			if _, standing := s[name]; standing {
				continue // a table that exists is left as it is
			}
			if next >= n || !toks[next].punct("(") {
				s[name] = nil
				continue
			}
			end := closing(toks, next)
			columns := map[string]bool{}
			for _, part := range splitTop(toks[next+1 : end]) {
				switch {
				case len(part) == 0 || part[0].kind != kWord:
				case part[0].is("like"):
					columns = nil
				case part[0].is("constraint", "primary", "unique", "check", "foreign", "exclude"):
				case columns != nil:
					columns[part[0].text] = true
				}
			}
			s[name] = columns
			i = end
		case toks[i].is("alter") && i+1 < n && toks[i+1].is("table"):
			name, next := tableName(toks, skipWords(toks, i+2, "if", "exists", "only"))
			if name == "" {
				continue
			}
			end := next
			for end < n && !toks[end].punct(";") {
				end++
			}
			for _, action := range splitTop(toks[next:end]) {
				name = s.alter(name, action)
			}
			i = end
		case toks[i].is("drop") && i+1 < n && toks[i+1].is("table"):
			j := skipWords(toks, i+2, "if", "exists")
			for {
				name, next := tableName(toks, j)
				delete(s, name)
				if next >= n || !toks[next].punct(",") {
					break
				}
				j = next + 1
			}
		}
	}
}

// alter follows one action of an ALTER TABLE and returns the table's name
// after it.
func (s schema) alter(name string, a []tok) string {
	columns := s[name]
	if columns == nil || len(a) < 2 {
		return name
	}
	word := func(i int) string {
		if i < len(a) && a[i].kind == kWord {
			return a[i].text
		}
		return ""
	}
	switch {
	case a[0].is("add") && !a[1].is("constraint", "primary", "unique", "check", "foreign", "exclude"):
		columns[word(skipWords(a, 1, "column", "if", "not", "exists"))] = true
	case a[0].is("drop") && !a[1].is("constraint"):
		delete(columns, word(skipWords(a, 1, "column", "if", "exists")))
	case a[0].is("rename") && a[1].is("to"):
		delete(s, name)
		s[word(2)] = columns
		return word(2)
	case a[0].is("rename") && !a[1].is("constraint"):
		k := skipWords(a, 1, "column")
		if k+2 < len(a) && a[k+1].is("to") {
			delete(columns, word(k))
			columns[word(k+2)] = true
		}
	}
	return name
}
