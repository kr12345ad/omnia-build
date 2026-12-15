package codeintel

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"
)

type sliceResult struct {
	text      string
	startLine int
	endLine   int
	note      string
	omitted   bool
}

// Slice returns the named declaration plus directly referenced local types,
// constants, variables, and helpers from the same package (bounded by
// MaxSliceDeps and MaxSelectTokens). It returns an error wrapping
// ErrSymbolNotFound for a missing symbol and ErrUnsupported for non-Go files.
func Slice(path, symbol string) (string, error) {
	if !isGoPath(path) {
		return "", fmt.Errorf("%w: %s", ErrUnsupported, displayPath(path))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	pf, err := parseSource(displayPath(path), data)
	if err != nil {
		return "", fmt.Errorf("codeintel: parse %s: %w", displayPath(path), err)
	}
	res, err := sliceFile(path, pf, symbol)
	if err != nil {
		return "", err
	}
	text, _ := applyTokenBudget(res.text, MaxSelectTokens)
	return text, nil
}

func sliceFile(fsPath string, pf *parsedFile, query string) (sliceResult, error) {
	target, err := resolveDecl(pf.decls, query, pf.path)
	if err != nil {
		return sliceResult{}, err
	}

	deps, omitted := sliceDependencies(fsPath, pf, target)

	var sections []string
	sections = append(sections, renderSection(target, false))
	for _, dep := range deps {
		sections = append(sections, renderSection(dep, true))
	}

	res := sliceResult{
		text:      strings.Join(sections, "\n\n"),
		startLine: target.symbol.StartLine,
		endLine:   target.symbol.EndLine,
	}
	if omitted > 0 {
		res.omitted = true
		res.note = fmt.Sprintf("%d referenced declarations omitted (limit %d)", omitted, MaxSliceDeps)
		res.text += fmt.Sprintf("\n// … %d more referenced declarations omitted (limit %d)", omitted, MaxSliceDeps)
	}
	return res, nil
}

func normalizeSelector(q string) string {
	q = strings.TrimSpace(q)
	q = strings.ReplaceAll(q, "(*", "")
	q = strings.ReplaceAll(q, "(", "")
	q = strings.ReplaceAll(q, ")", "")
	q = strings.ReplaceAll(q, "*", "")
	q = strings.ReplaceAll(q, " ", "")
	return stripBrackets(q)
}

// stripBrackets removes bracketed type argument or parameter lists.
func stripBrackets(s string) string {
	if !strings.ContainsAny(s, "[]") {
		return s
	}
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func symbolLabel(sym Symbol) string {
	if sym.Kind == KindMethod && sym.Receiver != "" {
		return "(" + sym.Receiver + ")." + sym.Name
	}
	return sym.Name
}

func resolveDecl(decls []*declInfo, query, path string) (*declInfo, error) {
	raw := strings.TrimSpace(query)
	if raw == "" {
		return nil, fmt.Errorf("%w: empty symbol in %s", ErrSymbolNotFound, path)
	}
	norm := normalizeSelector(raw)
	for _, d := range decls {
		sym := d.symbol
		if sym.Kind == KindMethod && sym.Receiver != "" &&
			normalizeSelector(sym.Receiver+"."+sym.Name) == norm {
			return d, nil
		}
	}
	var matches []*declInfo
	for _, d := range decls {
		if d.symbol.Name == raw {
			matches = append(matches, d)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		labels := make([]string, 0, len(matches))
		for _, m := range matches {
			labels = append(labels, symbolLabel(m.symbol))
		}
		return nil, fmt.Errorf("codeintel: ambiguous symbol %q in %s: matches %s", raw, path, strings.Join(labels, ", "))
	}
	return nil, fmt.Errorf("%w: %q in %s", ErrSymbolNotFound, raw, path)
}

func sliceDependencies(fsPath string, pf *parsedFile, target *declInfo) ([]*declInfo, int) {
	all := collectPackageDecls(fsPath, pf)
	byName := make(map[string]*declInfo)
	for _, d := range all {
		if d.symbol.Kind == KindMethod {
			continue
		}
		if _, ok := byName[d.symbol.Name]; !ok {
			byName[d.symbol.Name] = d
		}
	}

	refNode := target.node
	if target.spec != nil {
		refNode = target.spec
	}
	names := referencedNames(refNode)
	seen := make(map[string]bool)
	var deps []*declInfo
	for _, name := range names {
		if name == target.symbol.Name || seen[name] {
			continue
		}
		dep := byName[name]
		if dep == nil || dep == target {
			continue
		}
		if dep.symbol.File == target.symbol.File &&
			dep.symbol.StartLine == target.symbol.StartLine &&
			dep.symbol.Name == target.symbol.Name {
			continue
		}
		seen[name] = true
		deps = append(deps, dep)
	}
	sort.SliceStable(deps, func(i, j int) bool {
		if deps[i].symbol.File != deps[j].symbol.File {
			return deps[i].symbol.File < deps[j].symbol.File
		}
		if deps[i].symbol.StartLine != deps[j].symbol.StartLine {
			return deps[i].symbol.StartLine < deps[j].symbol.StartLine
		}
		return deps[i].symbol.Name < deps[j].symbol.Name
	})
	// Grouped const/var symbols share one declaration; include that source once.
	seenSpan := make(map[string]bool, len(deps))
	unique := deps[:0]
	for _, dep := range deps {
		key := dep.symbol.File + ":" + spanLabel(dep.symbol.StartLine, dep.symbol.EndLine)
		if seenSpan[key] {
			continue
		}
		seenSpan[key] = true
		unique = append(unique, dep)
	}
	deps = unique
	omitted := 0
	if len(deps) > MaxSliceDeps {
		omitted = len(deps) - MaxSliceDeps
		deps = deps[:MaxSliceDeps]
	}
	return deps, omitted
}

// collectPackageDecls returns the target file's declarations followed by
// same-package sibling declarations in deterministic filename order. It skips
// generated siblings, _test.go siblings for non-test targets, and parse errors.
func collectPackageDecls(fsPath string, target *parsedFile) []*declInfo {
	all := make([]*declInfo, 0, len(target.decls)*2)
	all = append(all, target.decls...)
	dir := filepath.Dir(fsPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return all
	}
	targetAbs, absErr := filepath.Abs(fsPath)
	targetIsTest := strings.HasSuffix(fsPath, "_test.go")
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isGoPath(name) {
			continue
		}
		if !targetIsTest && strings.HasSuffix(name, "_test.go") {
			continue
		}
		full := filepath.Join(dir, name)
		if absErr == nil {
			if abs, err := filepath.Abs(full); err == nil && abs == targetAbs {
				continue
			}
		}
		data, err := os.ReadFile(full)
		if err != nil || IsGenerated(data) {
			continue
		}
		disp := pathpkg.Join(pathpkg.Dir(target.path), name)
		sibling, err := parseSource(disp, data)
		if err != nil || sibling.pkgName != target.pkgName {
			continue
		}
		all = append(all, sibling.decls...)
	}
	return all
}

// referencedNames returns sorted identifiers used by root that are not
// selector members, declaration names, or locally defined names.
func referencedNames(root ast.Node) []string {
	selSels := make(map[*ast.Ident]bool)
	defs := make(map[*ast.Ident]bool)
	markIdent := func(e ast.Expr) {
		if id, ok := e.(*ast.Ident); ok {
			defs[id] = true
		}
	}
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			selSels[x.Sel] = true
		case *ast.Field:
			for _, name := range x.Names {
				defs[name] = true
			}
		case *ast.TypeSpec:
			defs[x.Name] = true
		case *ast.ValueSpec:
			for _, name := range x.Names {
				defs[name] = true
			}
		case *ast.FuncDecl:
			if x.Name != nil {
				defs[x.Name] = true
			}
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, lhs := range x.Lhs {
					markIdent(lhs)
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE {
				markIdent(x.Key)
				markIdent(x.Value)
			}
		case *ast.LabeledStmt:
			defs[x.Label] = true
		case *ast.BranchStmt:
			if x.Label != nil {
				defs[x.Label] = true
			}
		}
		return true
	})

	seen := make(map[string]bool)
	ast.Inspect(root, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || id.Name == "_" || selSels[id] || defs[id] {
			return true
		}
		seen[id.Name] = true
		return true
	})
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func spanLabel(start, end int) string {
	if start == end {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func renderSection(d *declInfo, referenced bool) string {
	sym := d.symbol
	name := sym.Name
	if sym.Kind == KindMethod && sym.Receiver != "" {
		name = sym.Receiver + "." + sym.Name
	}
	header := fmt.Sprintf("// %s:%s %s %s", sym.File, spanLabel(sym.StartLine, sym.EndLine), sym.Kind, name)
	if referenced {
		header += " (referenced)"
	}
	body := declSource(d)
	if strings.TrimSpace(body) == "" {
		return header
	}
	return header + "\n" + body
}

func declSource(d *declInfo) string {
	pf := d.src
	if pf == nil {
		return d.symbol.Signature
	}
	switch d.symbol.Kind {
	case KindFunc, KindMethod:
		return sourceSlice(pf, docStartLine(d), d.symbol.EndLine)
	case KindConst, KindVar:
		start := d.symbol.StartLine
		if d.genDecl != nil && d.genDecl.Doc != nil {
			if line := pf.lineOf(d.genDecl.Doc.Pos()); line > 0 && line < start {
				start = line
			}
		}
		return sourceSlice(pf, start, d.symbol.EndLine)
	default:
		if d.standalone {
			return sourceSlice(pf, docStartLine(d), d.symbol.EndLine)
		}
		// Type inside a grouped `type ( ... )` declaration: render it standalone.
		doc := ""
		if d.doc != nil {
			doc = sourceSlice(pf, pf.lineOf(d.doc.Pos()), pf.lineOf(d.doc.End()))
		}
		sig := plainFormat(d.symbol.Signature)
		if doc != "" {
			return doc + "\n" + sig
		}
		return sig
	}
}
