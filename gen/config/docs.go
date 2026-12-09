package genconfig

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
)

// fieldDoc returns the doc comment (or trailing line comment) of a struct
// field. Fields of other packages are found by parsing their source file at
// the position the type checker recorded. A field whose source cannot be read
// is a problem, not an empty description: the generated files would silently
// lose every description of that package.
func (l *loader) fieldDoc(f *types.Var, at pos) string {
	p := l.fset.Position(f.Pos())
	if p.Filename == "" {
		l.problemf(at, docFix, "%s: the type checker recorded no source position for the field", f.Name())
		return ""
	}
	if file, ok := l.docs[p.Filename]; ok {
		return docAtLine(file, l.fset, p, f.Name())
	}
	file, seen := l.ext[p.Filename]
	if !seen {
		parsed, err := parser.ParseFile(l.extFset, p.Filename, nil, parser.ParseComments)
		if err != nil {
			l.problemf(at, docFix, "%s: read its doc comment: %v", f.Name(), err)
			parsed = nil
		}
		l.ext[p.Filename], file = parsed, parsed
	}
	if file == nil {
		return ""
	}
	return docAtLine(file, l.extFset, p, f.Name())
}

// docFix is the fix for a field doc comment the generator cannot read.
const docFix = "make the field's source file readable at the path the go command reports " +
	"(go mod download fetches a module's source), then run nanostack gen again"

// docAtLine finds the field called name declared on pos's line.
func docAtLine(file *ast.File, fset *token.FileSet, pos token.Position, name string) string {
	var doc string
	ast.Inspect(file, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if doc != "" || !ok {
			return doc == ""
		}
		for _, id := range field.Names {
			if id.Name != name || fset.Position(id.Pos()).Line != pos.Line {
				continue
			}
			switch {
			case field.Doc != nil:
				doc = field.Doc.Text()
			case field.Comment != nil:
				doc = field.Comment.Text()
			}
		}
		return true
	})
	return strings.TrimSpace(doc)
}
