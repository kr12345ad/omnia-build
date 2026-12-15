package codeintel

import (
	"fmt"
	"go/ast"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"
)

// Index is a deterministic symbol and call-site index over Go files.
type Index struct {
	root    string
	files   []string
	symbols []Symbol
	callers []callSite
}

type callSite struct {
	file      string
	line      int
	callee    string
	enclosing string
}

type callerKey struct {
	file      string
	line      int
	enclosing string
}

// IndexDir walks root and indexes non-generated Go files, skipping vendor,
// testdata, node_modules, and .git directories beneath root. Unparseable files
// are skipped so one bad file does not fail a repository scan. Indexed File
// paths are slash-normalized and relative to root.
func IndexDir(root string) (*Index, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("codeintel: %s is not a directory", displayPath(root))
	}
	var files []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p == root {
				return nil
			}
			switch d.Name() {
			case "vendor", "testdata", "node_modules", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if isGoPath(d.Name()) {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	idx := &Index{root: displayPath(root)}
	for _, full := range files {
		rel, relErr := filepath.Rel(root, full)
		if relErr != nil {
			rel = full
		}
		disp := displayPath(rel)
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		if IsGenerated(data) {
			continue
		}
		pf, err := parseSource(disp, data)
		if err != nil {
			continue
		}
		idx.addFile(pf)
	}
	return idx, nil
}

// IndexFiles indexes the given Go files in deterministic path order. Non-Go
// paths and generated files are skipped; unreadable or unparseable Go files
// return an error. Indexed File paths are slash-normalized paths as provided.
func IndexFiles(paths []string) (*Index, error) {
	cleaned := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if !isGoPath(p) {
			continue
		}
		cp := filepath.Clean(p)
		if seen[cp] {
			continue
		}
		seen[cp] = true
		cleaned = append(cleaned, cp)
	}
	sort.Slice(cleaned, func(i, j int) bool {
		return displayPath(cleaned[i]) < displayPath(cleaned[j])
	})

	idx := &Index{}
	for _, full := range cleaned {
		disp := displayPath(full)
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		if IsGenerated(data) {
			continue
		}
		pf, err := parseSource(disp, data)
		if err != nil {
			return nil, fmt.Errorf("codeintel: parse %s: %w", disp, err)
		}
		idx.addFile(pf)
	}
	return idx, nil
}

func (idx *Index) addFile(pf *parsedFile) {
	idx.files = append(idx.files, pf.path)
	for _, d := range pf.decls {
		idx.symbols = append(idx.symbols, d.symbol)
	}
	idx.callers = append(idx.callers, collectCallSites(pf)...)
}

// Symbols returns a copy of every indexed symbol in file and source order.
func (idx *Index) Symbols() []Symbol {
	if idx == nil {
		return nil
	}
	out := make([]Symbol, len(idx.symbols))
	copy(out, idx.symbols)
	return out
}

// Lookup returns symbols whose name matches symbol. Methods also match
// "Receiver.Method", "(*Receiver).Method", and generic receiver forms such as
// "(*Set[T]).Add".
func (idx *Index) Lookup(symbol string) []Symbol {
	if idx == nil {
		return nil
	}
	raw := strings.TrimSpace(symbol)
	norm := normalizeSelector(raw)
	if raw == "" {
		return nil
	}
	var out []Symbol
	for _, sym := range idx.symbols {
		if sym.Name == raw {
			out = append(out, sym)
			continue
		}
		if sym.Kind == KindMethod && sym.Receiver != "" &&
			normalizeSelector(sym.Receiver+"."+sym.Name) == norm {
			out = append(out, sym)
		}
	}
	return out
}

// FindCallers scans the indexed call expressions for calls to symbol and
// returns deterministic file:line matches with their enclosing top-level
// symbol. Matching is name-based, so every Caller is marked Approximate.
func (idx *Index) FindCallers(symbol string) []Caller {
	if idx == nil {
		return nil
	}
	norm := normalizeSelector(symbol)
	if norm == "" {
		return nil
	}
	target := norm
	if i := strings.LastIndex(norm, "."); i >= 0 {
		target = norm[i+1:]
	}
	if target == "" {
		return nil
	}
	seen := make(map[callerKey]bool)
	var out []Caller
	for _, cs := range idx.callers {
		if cs.callee != target {
			continue
		}
		key := callerKey{file: cs.file, line: cs.line, enclosing: cs.enclosing}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Caller{
			File:        cs.file,
			Line:        cs.line,
			Enclosing:   cs.enclosing,
			Approximate: true,
			Note:        "name-based call-site match; receiver, package, and argument types are not resolved",
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Enclosing < out[j].Enclosing
	})
	return out
}

// FindCallers indexes root with IndexDir and returns the approximate callers
// of symbol.
func FindCallers(root, symbol string) ([]Caller, error) {
	idx, err := IndexDir(root)
	if err != nil {
		return nil, err
	}
	return idx.FindCallers(symbol), nil
}

// Outline returns a compact repo/package outline of top-level symbols grouped
// by directory and file, in deterministic slash-path order.
func Outline(root string) (string, error) {
	idx, err := IndexDir(root)
	if err != nil {
		return "", err
	}
	return idx.Outline(), nil
}

// Outline renders the compact top-level symbol outline for the index.
func (idx *Index) Outline() string {
	if idx == nil {
		return ""
	}
	byDir := make(map[string]map[string][]Symbol)
	for _, sym := range idx.symbols {
		dir := pathpkg.Dir(sym.File)
		base := pathpkg.Base(sym.File)
		if byDir[dir] == nil {
			byDir[dir] = make(map[string][]Symbol)
		}
		byDir[dir][base] = append(byDir[dir][base], sym)
	}
	dirs := make([]string, 0, len(byDir))
	for dir := range byDir {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)

	var b strings.Builder
	for di, dir := range dirs {
		if di > 0 {
			b.WriteByte('\n')
		}
		if dir == "." {
			b.WriteString(".\n")
		} else {
			b.WriteString(dir)
			b.WriteString("/\n")
		}
		files := make([]string, 0, len(byDir[dir]))
		for file := range byDir[dir] {
			files = append(files, file)
		}
		sort.Strings(files)
		for _, file := range files {
			b.WriteString("  ")
			b.WriteString(file)
			b.WriteByte('\n')
			for _, sym := range byDir[dir][file] {
				b.WriteString("    ")
				b.WriteString(outlineSignature(sym))
				b.WriteString(" // ")
				b.WriteString(lineRangeLabel(sym.StartLine, sym.EndLine))
				b.WriteByte('\n')
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func outlineSignature(sym Symbol) string {
	s := singleLine(sym.Signature)
	switch sym.Kind {
	case KindStruct, KindInterface:
		kw := "struct"
		if sym.Kind == KindInterface {
			kw = "interface"
		}
		i := 0
		if idx := strings.Index(s, sym.Name); idx >= 0 {
			i = idx + len(sym.Name)
			i = skipTypeParamList(s, i)
		}
		if i < len(s) {
			if j := strings.Index(s[i:], kw); j >= 0 {
				head := strings.TrimSpace(s[:i+j+len(kw)])
				s = head + "{}"
			}
		}
	}
	return truncateRunes(s, 120)
}

// skipTypeParamList advances past a bracketed type parameter list at s[i].
func skipTypeParamList(s string, i int) int {
	if i >= len(s) || s[i] != '[' {
		return i
	}
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return i
}

func collectCallSites(pf *parsedFile) []callSite {
	var sites []callSite
	for _, decl := range pf.file.Decls {
		enclosing := enclosingName(pf, decl)
		ast.Inspect(decl, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := calleeName(call.Fun)
			if name == "" {
				return true
			}
			sites = append(sites, callSite{
				file:      pf.path,
				line:      pf.lineOf(call.Pos()),
				callee:    name,
				enclosing: enclosing,
			})
			return true
		})
	}
	return sites
}

func enclosingName(pf *parsedFile, decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		base := d.Name.Name
		if d.Recv != nil && len(d.Recv.List) > 0 {
			if recv := receiverTypeName(d.Recv.List[0].Type); recv != "" {
				return recv + "." + base
			}
		}
		return base
	case *ast.GenDecl:
		if len(d.Specs) == 1 {
			switch spec := d.Specs[0].(type) {
			case *ast.ValueSpec:
				if len(spec.Names) == 1 {
					return spec.Names[0].Name
				}
			case *ast.TypeSpec:
				return spec.Name.Name
			}
		}
	}
	return "package " + pf.pkgName
}

func calleeName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		case *ast.SelectorExpr:
			return e.Sel.Name
		default:
			return ""
		}
	}
}
