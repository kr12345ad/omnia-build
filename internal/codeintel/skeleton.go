package codeintel

import (
	"fmt"
	"os"
	"strings"
)

// Skeleton returns imports plus collapsed type, struct, interface, function,
// method, and value signatures with line ranges and no function bodies. The
// output is deterministic plain text bounded by MaxSelectTokens.
func Skeleton(path string) (string, error) {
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
	text, _ := applyTokenBudget(skeletonText(pf), MaxSelectTokens)
	return text, nil
}

// skeletonText builds the unbatched skeleton for a parsed file.
func skeletonText(pf *parsedFile) string {
	var sections []string
	sections = append(sections, "package "+pf.pkgName)

	if imports := skeletonImports(pf); imports != "" {
		sections = append(sections, imports)
	}

	var decls []string
	for _, d := range pf.decls {
		// Skeleton covers types, structs, interfaces, functions, and methods;
		// package-level values stay in the index and arrive via Slice references.
		switch d.symbol.Kind {
		case KindFunc, KindMethod, KindType, KindStruct, KindInterface:
			decls = append(decls, skeletonDecl(d))
		}
	}
	if len(decls) > 0 {
		sections = append(sections, strings.Join(decls, "\n"))
	}
	return strings.Join(sections, "\n\n")
}

func skeletonImports(pf *parsedFile) string {
	if len(pf.file.Imports) == 0 {
		return ""
	}
	specs := make([]string, 0, len(pf.file.Imports))
	for _, spec := range pf.file.Imports {
		specs = append(specs, importSpecText(pf.fset, spec))
	}
	if len(specs) == 1 {
		return "import " + specs[0]
	}
	var b strings.Builder
	b.WriteString("import (\n")
	for _, spec := range specs {
		b.WriteString("  ")
		b.WriteString(spec)
		b.WriteByte('\n')
	}
	b.WriteByte(')')
	return b.String()
}

func skeletonDecl(d *declInfo) string {
	sym := d.symbol
	label := lineRangeLabel(sym.StartLine, sym.EndLine)
	var body string
	switch sym.Kind {
	case KindFunc, KindMethod:
		body = singleLine(sym.Signature)
	case KindType, KindStruct, KindInterface:
		body = plainFormat(sym.Signature)
	default:
		body = truncateRunes(singleLine(sym.Signature), 120)
	}
	if strings.TrimSpace(body) == "" {
		body = string(sym.Kind) + " " + sym.Name
	}
	return appendLineComment(body, label)
}
