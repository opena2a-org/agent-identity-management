package envdocs

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// exampleFiles are the two files a person who self-hosts starts from, as
// paths from the repository's root.
var exampleFiles = []string{".env.example", ".env.quickstart"}

// backendFolder is the backend's module, as a path from the repository's root.
const backendFolder = "apps/backend"

// leftOut are the folders the walks do not enter: version control, installed
// packages and build output.
var leftOut = map[string]bool{
	".git": true, "node_modules": true, ".venv": true, "venv": true, "site-packages": true,
	"dist": true, "build": true, "out": true, ".next": true, "target": true, "bin": true,
	"coverage": true, ".nyc_output": true, ".turbo": true, "__pycache__": true,
	".pytest_cache": true, "test-results": true, "playwright-report": true, "tmp": true,
}

// maxBytes is the size above which a file is not read: no source file of the
// repository is that large, and a generated one names nothing a person set.
const maxBytes = 2_000_000

// repoRoot returns the repository's root, found by going up from start until
// a folder holds both the first example file and the backend's go.mod.
func repoRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if isFile(filepath.Join(dir, exampleFiles[0])) && isFile(filepath.Join(dir, filepath.FromSlash(backendFolder), "go.mod")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no folder above %s holds %s and %s/go.mod", start, exampleFiles[0], backendFolder)
		}
		dir = parent
	}
}

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.Mode().IsRegular()
}

// readText returns the text of a file, and false for a file that is gone, too
// large or not text. Other tests write and remove files in the tree while
// this one walks it, so a file that is gone is not an error.
func readText(name string) (string, bool, error) {
	info, err := os.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return "", false, nil
	}
	data, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false, nil
	}
	return string(data), true, nil
}

// assignment matches a line of an env file that assigns a variable, with or
// without a leading `#` and with or without `export`.
var assignment = regexp.MustCompile(`^\s*#?\s*(?:export\s+)?([A-Z][A-Z0-9_]*)=`)

// assignedNames returns the variable names an env file assigns, commented-out
// assignments included, in the order of the file and once each. Only names
// are kept: no value is read further or returned.
func assignedNames(text string) []string {
	var names []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if m := assignment.FindStringSubmatch(line); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	return names
}

// exampleNames returns, for each example file, the names it assigns.
func exampleNames(root string) (map[string][]string, error) {
	names := map[string][]string{}
	for _, file := range exampleFiles {
		text, ok, err := readText(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("%s is not a text file the test can read", file)
		}
		names[file] = assignedNames(text)
	}
	return names, nil
}

var word = regexp.MustCompile(`[A-Za-z0-9_]+`)

func addWords(words map[string]bool, text string) {
	for _, w := range word.FindAllString(text, -1) {
		words[w] = true
	}
}

func isMarkdown(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".mdx", ".markdown":
		return true
	}
	return false
}

// isEnvFile reports whether a file is an env file by its name (.env,
// .env.example, images.env). Such a file sets variables and reads none, so one
// that repeats a name of the two example files does not make the name read.
func isEnvFile(name string) bool {
	base := filepath.Base(name)
	return base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env")
}

// treeWords returns every whole word of every file of the repository that can
// name a variable for a program: all text files but Markdown, env files (the
// two example files among them) and the files under the folders in skip
// (paths from the root). The folders in leftOut are not entered.
func treeWords(root string, skip ...string) (map[string]bool, error) {
	skipped := map[string]bool{}
	for _, s := range skip {
		skipped[s] = true
	}
	words := map[string]bool{}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, relErr := filepath.Rel(root, name)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if leftOut[entry.Name()] || skipped[rel] {
				return filepath.SkipDir
			}
			return nil
		}
		if skipped[rel] || isMarkdown(name) || isEnvFile(name) || !entry.Type().IsRegular() {
			return nil
		}
		text, ok, readErr := readText(name)
		if readErr != nil {
			return readErr
		}
		if ok {
			addWords(words, text)
		}
		return nil
	})
	return words, err
}

// documentedWords returns every whole word of the files a person is given to
// find a setting in: the two example files, the Markdown files at the root
// and the Markdown files under docs/.
func documentedWords(root string) (map[string]bool, error) {
	words := map[string]bool{}
	add := func(name string) error {
		text, ok, err := readText(name)
		if err == nil && ok {
			addWords(words, text)
		}
		return err
	}
	for _, file := range exampleFiles {
		if err := add(filepath.Join(root, filepath.FromSlash(file))); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() && isMarkdown(entry.Name()) {
			if err := add(filepath.Join(root, entry.Name())); err != nil {
				return nil, err
			}
		}
	}
	err = filepath.WalkDir(filepath.Join(root, "docs"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if leftOut[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if isMarkdown(name) {
			return add(name)
		}
		return nil
	})
	return words, err
}

// unnamed returns the names, among those given, that are not among words.
func unnamed(names []string, words map[string]bool) []string {
	var missing []string
	for _, name := range names {
		if !words[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// The rest of the file reads the backend's Go source for the names it reads
// from the environment. It reads syntax only, so it needs no build.
//
// A read is a call of a reader with a fixed name in the place of the
// variable's name. The readers are found in the code, not listed:
//
//   - os.Getenv and os.LookupEnv;
//   - a package variable set to a reader (var lookupEnv = os.LookupEnv);
//   - a function or method that hands one of its own parameters to a reader
//     as the name (getEnv, getEnvAsInt, backgroundJobInterval), and so on
//     through the functions that call those, across the backend's packages;
//   - a parameter, a struct field or a local variable whose type is the type
//     of os.Getenv or of os.LookupEnv, or a named type of that form (the
//     getenv a function is handed so that its test can set the environment);
//   - a local function literal that hands its parameter to a reader.
//
// A fixed name is a string literal, or a constant of the backend's own that a
// string literal is the whole value of (crypto.MasterKeyEnvVar). A name built
// at run time (a prefix and a number, a name taken from a list) is left out
// and never guessed.

// goPackage is the non-test Go files of one folder.
type goPackage struct {
	dir   string // path from the repository's root
	files []*goFile
	// consts are the package's constants whose whole value is a string literal.
	consts map[string]string
	// funcs are the package-level functions and variables that read the
	// environment, with the place of the name among their arguments.
	funcs map[string]int
	// members are the methods and struct fields that read the environment,
	// called as value.name(...), with the place of the name.
	members map[string]int
	// readerTypes are the named types of the form of os.Getenv or os.LookupEnv.
	readerTypes map[string]bool
}

type goFile struct {
	rel     string // path from the repository's root
	syntax  *ast.File
	imports map[string]string // the name a file uses for an import -> import path
}

// backendReads returns the variable names the backend's non-test Go source
// reads from the environment by a fixed name, each with the files that read
// it, as sorted paths from the repository's root.
func backendReads(root string) (map[string][]string, error) {
	backend := filepath.Join(root, filepath.FromSlash(backendFolder))
	module, err := modulePath(filepath.Join(backend, "go.mod"))
	if err != nil {
		return nil, err
	}
	packages := map[string]*goPackage{}
	fset := token.NewFileSet()
	err = filepath.WalkDir(backend, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		base := entry.Name()
		if entry.IsDir() {
			if name != backend && (leftOut[base] || base == "testdata" || base == "vendor" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(base, ".go") || strings.HasSuffix(base, "_test.go") {
			return nil
		}
		syntax, parseErr := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			return parseErr
		}
		rel, relErr := filepath.Rel(root, name)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		dir := path.Dir(rel)
		pkg := packages[dir]
		if pkg == nil {
			pkg = &goPackage{dir: dir, consts: map[string]string{}, funcs: map[string]int{}, members: map[string]int{}, readerTypes: map[string]bool{}}
			packages[dir] = pkg
		}
		file := &goFile{rel: rel, syntax: syntax, imports: map[string]string{}}
		for _, spec := range syntax.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			local := path.Base(importPath)
			if spec.Name != nil {
				local = spec.Name.Name
			}
			file.imports[local] = importPath
		}
		pkg.files = append(pkg.files, file)
		return nil
	})
	if err != nil {
		return nil, err
	}

	s := &scan{module: module, packages: packages, reads: map[string]map[string]bool{}}
	for _, pkg := range packages {
		s.declarations(pkg)
	}
	// A function becomes a reader when it is seen to hand a parameter to a
	// reader, which makes its callers readers in turn: go round until a
	// whole pass finds none.
	for s.changed = true; s.changed; {
		s.changed = false
		for _, pkg := range packages {
			for _, file := range pkg.files {
				s.file(pkg, file)
			}
		}
	}

	reads := map[string][]string{}
	for name, files := range s.reads {
		for file := range files {
			reads[name] = append(reads[name], file)
		}
		sort.Strings(reads[name])
	}
	return reads, nil
}

func modulePath(goMod string) (string, error) {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("%s names no module", goMod)
}

type scan struct {
	module   string
	packages map[string]*goPackage
	reads    map[string]map[string]bool // name -> files
	changed  bool
}

// imported returns the backend package a file means by the name before a dot,
// or nil when the name is not an import of the backend's own.
func (s *scan) imported(file *goFile, local string) *goPackage {
	importPath, ok := file.imports[local]
	if !ok || !strings.HasPrefix(importPath, s.module+"/") {
		return nil
	}
	return s.packages[backendFolder+strings.TrimPrefix(importPath, s.module)]
}

// osReader reports whether an expression is os.Getenv or os.LookupEnv.
func osReader(file *goFile, expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "os" && file.imports["os"] == "os" && (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv")
}

// readerForm reports whether a type is written as func(string) string or as
// func(string) (string, bool), the types of os.Getenv and os.LookupEnv.
func readerForm(expr ast.Expr) bool {
	fn, ok := expr.(*ast.FuncType)
	if !ok || fn.Params == nil || fn.Results == nil || len(fn.Params.List) != 1 || len(fn.Params.List[0].Names) > 1 {
		return false
	}
	isNamed := func(e ast.Expr, name string) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == name
	}
	if !isNamed(fn.Params.List[0].Type, "string") {
		return false
	}
	var results []ast.Expr
	for _, field := range fn.Results.List {
		n := len(field.Names)
		if n == 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			results = append(results, field.Type)
		}
	}
	switch len(results) {
	case 1:
		return isNamed(results[0], "string")
	case 2:
		return isNamed(results[0], "string") && isNamed(results[1], "bool")
	}
	return false
}

// readerType reports whether the type of a parameter or a field is the form
// of a reader, written out or by a name the package gives that form.
func (pkg *goPackage) readerType(expr ast.Expr) bool {
	if id, ok := expr.(*ast.Ident); ok {
		return pkg.readerTypes[id.Name]
	}
	return readerForm(expr)
}

// declarations reads what a package declares outside its functions: string
// constants, the named types of a reader's form, the struct fields of such a
// type and the variables set to os.Getenv or os.LookupEnv.
func (s *scan) declarations(pkg *goPackage) {
	for _, file := range pkg.files {
		for _, decl := range file.syntax.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				if ts := spec.(*ast.TypeSpec); readerForm(ts.Type) {
					pkg.readerTypes[ts.Name.Name] = true
				}
			}
		}
	}
	for _, file := range pkg.files {
		for _, decl := range file.syntax.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					if st, ok := spec.Type.(*ast.StructType); ok {
						for _, field := range st.Fields.List {
							if pkg.readerType(field.Type) {
								for _, name := range field.Names {
									pkg.members[name.Name] = 0
								}
							}
						}
					}
				case *ast.ValueSpec:
					for i, name := range spec.Names {
						if i >= len(spec.Values) {
							break
						}
						if lit, ok := spec.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING && gen.Tok == token.CONST {
							if value, err := strconv.Unquote(lit.Value); err == nil {
								pkg.consts[name.Name] = value
							}
						}
						if gen.Tok == token.VAR && osReader(file, spec.Values[i]) {
							pkg.funcs[name.Name] = 0
						}
					}
				}
			}
		}
	}
}

// frame is one function being read: a declared function or a function
// literal inside one.
type frame struct {
	outer  *frame
	params map[string]int // parameter name -> its place
	// locals are the names in the function that are readers: parameters of
	// a reader's type, and variables set to a reader or to a literal that
	// reads.
	locals map[string]int
	// namePlace is the place of the parameter the function hands to a
	// reader as the name, -1 when it hands none.
	namePlace int
}

func newFrame(pkg *goPackage, outer *frame, fn *ast.FuncType) *frame {
	f := &frame{outer: outer, params: map[string]int{}, locals: map[string]int{}, namePlace: -1}
	place := 0
	for _, field := range fn.Params.List {
		if len(field.Names) == 0 {
			place++
			continue
		}
		for _, name := range field.Names {
			f.params[name.Name] = place
			if pkg.readerType(field.Type) {
				f.locals[name.Name] = 0
			}
			place++
		}
	}
	return f
}

func (f *frame) local(name string) (int, bool) {
	for ; f != nil; f = f.outer {
		if place, ok := f.locals[name]; ok {
			return place, true
		}
		if _, ok := f.params[name]; ok {
			return 0, false
		}
	}
	return 0, false
}

// file reads the functions of one file.
func (s *scan) file(pkg *goPackage, file *goFile) {
	for _, decl := range file.syntax.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		f := newFrame(pkg, nil, fn.Type)
		s.body(pkg, file, f, fn.Body)
		if f.namePlace < 0 {
			continue
		}
		known := pkg.funcs
		if fn.Recv != nil {
			known = pkg.members
		}
		if _, ok := known[fn.Name.Name]; !ok {
			known[fn.Name.Name] = f.namePlace
			s.changed = true
		}
	}
}

// body reads the statements of one function for calls of a reader.
func (s *scan) body(pkg *goPackage, file *goFile, f *frame, body ast.Node) {
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			s.literal(pkg, file, f, node)
			return false
		case *ast.AssignStmt:
			if len(node.Lhs) != 1 || len(node.Rhs) != 1 {
				return true
			}
			target, ok := node.Lhs[0].(*ast.Ident)
			if !ok {
				return true
			}
			if lit, ok := node.Rhs[0].(*ast.FuncLit); ok {
				if place := s.literal(pkg, file, f, lit); place >= 0 {
					f.locals[target.Name] = place
				}
				return false
			}
			if place, ok := s.reader(pkg, file, f, node.Rhs[0]); ok {
				f.locals[target.Name] = place
			}
		case *ast.CallExpr:
			place, ok := s.reader(pkg, file, f, node.Fun)
			if !ok || place >= len(node.Args) {
				return true
			}
			s.name(pkg, file, f, node.Args[place])
		}
		return true
	})
}

// literal reads a function literal and returns the place of the parameter it
// hands to a reader as the name, -1 when it hands none.
func (s *scan) literal(pkg *goPackage, file *goFile, outer *frame, lit *ast.FuncLit) int {
	f := newFrame(pkg, outer, lit.Type)
	s.body(pkg, file, f, lit.Body)
	return f.namePlace
}

// reader reports whether an expression is a reader, and the place of the name
// among the arguments of a call of it.
func (s *scan) reader(pkg *goPackage, file *goFile, f *frame, expr ast.Expr) (int, bool) {
	switch expr := expr.(type) {
	case *ast.ParenExpr:
		return s.reader(pkg, file, f, expr.X)
	case *ast.Ident:
		if place, ok := f.local(expr.Name); ok {
			return place, true
		}
		for g := f; g != nil; g = g.outer {
			if _, ok := g.params[expr.Name]; ok {
				return 0, false
			}
		}
		place, ok := pkg.funcs[expr.Name]
		return place, ok
	case *ast.SelectorExpr:
		if osReader(file, expr) {
			return 0, true
		}
		if x, ok := expr.X.(*ast.Ident); ok {
			if _, isImport := file.imports[x.Name]; isImport {
				if other := s.imported(file, x.Name); other != nil {
					place, ok := other.funcs[expr.Sel.Name]
					return place, ok
				}
				return 0, false
			}
		}
		place, ok := pkg.members[expr.Sel.Name]
		return place, ok
	}
	return 0, false
}

// name takes the argument a reader is called with as the variable's name: a
// fixed name is a read, a parameter of the function makes the function a
// reader, and anything else is a name built at run time.
func (s *scan) name(pkg *goPackage, file *goFile, f *frame, arg ast.Expr) {
	switch arg := arg.(type) {
	case *ast.ParenExpr:
		s.name(pkg, file, f, arg.X)
	case *ast.BasicLit:
		if arg.Kind == token.STRING {
			if value, err := strconv.Unquote(arg.Value); err == nil {
				s.read(value, file)
			}
		}
	case *ast.Ident:
		for g := f; g != nil; g = g.outer {
			if place, ok := g.params[arg.Name]; ok {
				if g.namePlace < 0 {
					g.namePlace = place
				}
				return
			}
		}
		if value, ok := pkg.consts[arg.Name]; ok {
			s.read(value, file)
		}
	case *ast.SelectorExpr:
		if x, ok := arg.X.(*ast.Ident); ok {
			if other := s.imported(file, x.Name); other != nil {
				if value, ok := other.consts[arg.Sel.Name]; ok {
					s.read(value, file)
				}
			}
		}
	}
}

func (s *scan) read(name string, file *goFile) {
	if name == "" {
		return
	}
	if s.reads[name] == nil {
		s.reads[name] = map[string]bool{}
	}
	s.reads[name][file.rel] = true
}
