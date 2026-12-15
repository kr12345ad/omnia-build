package codeintel

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
)

var generatedRE = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// IsGenerated reports whether src carries the standard Go generated-code
// marker ("// Code generated ... DO NOT EDIT.") before its package clause.
func IsGenerated(src []byte) bool {
	for _, line := range strings.Split(string(src), "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if strings.HasPrefix(t, "package ") {
			return false
		}
		if generatedRE.MatchString(t) {
			return true
		}
	}
	return false
}

func isGoPath(p string) bool {
	return strings.EqualFold(filepath.Ext(p), ".go")
}

func displayPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// splitSourceLines returns CR-stripped lines without a trailing empty line.
func splitSourceLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	raw := strings.Split(string(data), "\n")
	if len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	lines := make([]string, len(raw))
	for i, line := range raw {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

type declInfo struct {
	symbol     Symbol
	node       ast.Node // *ast.FuncDecl or *ast.GenDecl
	genDecl    *ast.GenDecl
	spec       ast.Spec // specific spec for type/value symbols; nil for funcs
	doc        *ast.CommentGroup
	standalone bool // raw source lines form a complete declaration
	src        *parsedFile
}

type parsedFile struct {
	path      string // display path
	data      []byte
	lines     []string
	fset      *token.FileSet
	file      *ast.File
	pkgName   string
	generated bool
	decls     []*declInfo
}

func parseSource(path string, data []byte) (*parsedFile, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, data, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	pf := &parsedFile{
		path:      displayPath(path),
		data:      data,
		lines:     splitSourceLines(data),
		fset:      fset,
		file:      file,
		pkgName:   file.Name.Name,
		generated: IsGenerated(data),
	}
	pf.collectDecls()
	for _, d := range pf.decls {
		d.src = pf
	}
	return pf, nil
}

func (pf *parsedFile) lineOf(pos token.Pos) int {
	return pf.fset.Position(pos).Line
}

func (pf *parsedFile) collectDecls() {
	for _, decl := range pf.file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			kind := KindFunc
			recv := ""
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = KindMethod
				recv = receiverTypeName(d.Recv.List[0].Type)
			}
			doc := docText(d.Doc)
			sym := Symbol{
				Name:      d.Name.Name,
				Kind:      kind,
				File:      pf.path,
				StartLine: pf.lineOf(d.Pos()),
				EndLine:   pf.lineOf(d.End()),
				Signature: funcSignature(pf.fset, d),
				Doc:       doc,
				Exported:  ast.IsExported(d.Name.Name),
				Receiver:  recv,
			}
			pf.decls = append(pf.decls, &declInfo{
				symbol:     sym,
				node:       d,
				doc:        d.Doc,
				standalone: true,
				src:        pf,
			})
		case *ast.GenDecl:
			switch d.Tok {
			case token.IMPORT:
				continue
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					kind := KindType
					switch ts.Type.(type) {
					case *ast.StructType:
						kind = KindStruct
					case *ast.InterfaceType:
						kind = KindInterface
					}
					docGroup := ts.Doc
					if docGroup == nil {
						docGroup = d.Doc
					}
					start, end := d.Pos(), d.End()
					standalone := len(d.Specs) == 1 && !d.Lparen.IsValid()
					if !standalone {
						start, end = ts.Pos(), ts.End()
					}
					sym := Symbol{
						Name:      ts.Name.Name,
						Kind:      kind,
						File:      pf.path,
						StartLine: pf.lineOf(start),
						EndLine:   pf.lineOf(end),
						Signature: typeSignature(pf.fset, ts),
						Doc:       docText(docGroup),
						Exported:  ast.IsExported(ts.Name.Name),
					}
					pf.decls = append(pf.decls, &declInfo{
						symbol:     sym,
						node:       d,
						genDecl:    d,
						spec:       ts,
						doc:        docGroup,
						standalone: standalone,
						src:        pf,
					})
				}
			case token.CONST, token.VAR:
				kind := KindConst
				if d.Tok == token.VAR {
					kind = KindVar
				}
				standalone := len(d.Specs) == 1 && !d.Lparen.IsValid()
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					docGroup := vs.Doc
					if docGroup == nil {
						docGroup = d.Doc
					}
					for _, name := range vs.Names {
						sym := Symbol{
							Name:      name.Name,
							Kind:      kind,
							File:      pf.path,
							StartLine: pf.lineOf(d.Pos()),
							EndLine:   pf.lineOf(d.End()),
							Signature: valueSignature(pf.fset, d.Tok, vs),
							Doc:       docText(docGroup),
							Exported:  ast.IsExported(name.Name),
						}
						pf.decls = append(pf.decls, &declInfo{
							symbol:     sym,
							node:       d,
							genDecl:    d,
							spec:       vs,
							doc:        docGroup,
							standalone: standalone,
							src:        pf,
						})
					}
				}
			}
		}
	}
}

func docText(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}
	return strings.TrimSpace(cg.Text())
}

func receiverTypeName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

func formatNode(fset *token.FileSet, node any) (string, bool) {
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, node); err != nil {
		return "", false
	}
	return buf.String(), true
}

// stripDocs removes doc/line comments from signature nodes so printed
// signatures stay compact. Callers capture doc text before signatures are
// rendered; raw source extraction uses parsed lines, not AST comments.
func stripDocs(root ast.Node) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			x.Doc = nil
			x.Comment = nil
		case *ast.TypeSpec:
			x.Doc = nil
			x.Comment = nil
		case *ast.ValueSpec:
			x.Doc = nil
			x.Comment = nil
		case *ast.GenDecl:
			x.Doc = nil
		case *ast.FuncDecl:
			x.Doc = nil
		}
		return true
	})
}

func funcSignature(fset *token.FileSet, fn *ast.FuncDecl) string {
	clone := *fn
	clone.Body = nil
	clone.Doc = nil
	stripDocs(&clone)
	out, ok := formatNode(fset, &clone)
	if !ok {
		return "func " + fn.Name.Name + "()"
	}
	return singleLine(out)
}

func typeSignature(fset *token.FileSet, spec *ast.TypeSpec) string {
	clone := *spec
	clone.Doc = nil
	clone.Comment = nil
	decl := &ast.GenDecl{Tok: token.TYPE, Specs: []ast.Spec{&clone}}
	stripDocs(decl)
	out, ok := formatNode(fset, decl)
	if !ok {
		return "type " + spec.Name.Name
	}
	// Structs and interfaces keep their lines; other type declarations are one line.
	switch spec.Type.(type) {
	case *ast.StructType, *ast.InterfaceType:
		return plainFormat(out)
	default:
		return singleLine(out)
	}
}

func valueSignature(fset *token.FileSet, tok token.Token, spec *ast.ValueSpec) string {
	clone := *spec
	clone.Doc = nil
	clone.Comment = nil
	decl := &ast.GenDecl{Tok: tok, Specs: []ast.Spec{&clone}}
	stripDocs(decl)
	out, ok := formatNode(fset, decl)
	if !ok {
		return tok.String() + " " + spec.Names[0].Name
	}
	return singleLine(out)
}

func importSpecText(fset *token.FileSet, spec *ast.ImportSpec) string {
	clone := *spec
	clone.Doc = nil
	clone.Comment = nil
	out, ok := formatNode(fset, &clone)
	if !ok {
		return spec.Path.Value
	}
	return strings.TrimSpace(singleLine(out))
}

// singleLine joins non-empty lines with single spaces, then applies plainFormat
// so output never relies on column alignment.
func singleLine(s string) string {
	parts := make([]string, 0, 4)
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.TrimSpace(plainFormat(strings.Join(parts, " ")))
}

// plainFormat collapses runs of whitespace outside string/rune/raw literals to
// one space, replaces leading tabs with two spaces, and drops trailing spaces.
// It never pads columns, so output is stable for any display width.
func plainFormat(s string) string {
	var out strings.Builder
	var indent strings.Builder
	pendingSpace := false
	lineStart := true
	state := byte(0) // 0 normal, '"' double, '\'' rune, '`' raw
	escaped := false
	for _, r := range s {
		if state == '`' {
			out.WriteRune(r)
			if r == '`' {
				state = 0
			}
			continue
		}
		if state == '"' || state == '\'' {
			out.WriteRune(r)
			switch {
			case escaped:
				escaped = false
			case r == '\\':
				escaped = true
			case (state == '"' && r == '"') || (state == '\'' && r == '\''):
				state = 0
			}
			continue
		}
		switch r {
		case '\n':
			pendingSpace = false
			indent.Reset()
			out.WriteByte('\n')
			lineStart = true
		case '\r':
			// Drop CR in plain text.
		case ' ', '\t':
			if lineStart {
				if r == '\t' {
					indent.WriteString("  ")
				} else {
					indent.WriteByte(' ')
				}
			} else {
				pendingSpace = true
			}
		default:
			if lineStart {
				out.WriteString(indent.String())
				indent.Reset()
				lineStart = false
				pendingSpace = false
			} else if pendingSpace {
				out.WriteByte(' ')
				pendingSpace = false
			}
			out.WriteRune(r)
			switch r {
			case '"':
				state = '"'
			case '\'':
				state = '\''
			case '`':
				state = '`'
			}
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max-1]) + "…"
}

func lineRangeLabel(start, end int) string {
	if start == end {
		return fmt.Sprintf("L%d", start)
	}
	return fmt.Sprintf("L%d-%d", start, end)
}

// appendLineComment adds " // comment" to the last non-empty line of text.
func appendLineComment(text, comment string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			lines[i] = strings.TrimRight(lines[i], " \t") + " // " + comment
			break
		}
	}
	return strings.Join(lines, "\n")
}

// sourceSlice returns 1-based inclusive source lines from pf. Out-of-range
// bounds are clamped; a reversed or empty range returns "".
func sourceSlice(pf *parsedFile, startLine, endLine int) string {
	if pf == nil || len(pf.lines) == 0 {
		return ""
	}
	if startLine < 1 {
		startLine = 1
	}
	if endLine > len(pf.lines) {
		endLine = len(pf.lines)
	}
	if startLine > endLine {
		return ""
	}
	return strings.Join(pf.lines[startLine-1:endLine], "\n")
}

func docStartLine(d *declInfo) int {
	if d.doc != nil {
		if line := d.src.lineOf(d.doc.Pos()); line > 0 && line < d.symbol.StartLine {
			return line
		}
	}
	return d.symbol.StartLine
}
