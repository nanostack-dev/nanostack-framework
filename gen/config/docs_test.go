package genconfig

import (
	"bytes"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDocsSurviveTrimpath generates the fixture with -trimpath in GOFLAGS, a
// common developer setting. The descriptions of httpconf's fields come from
// its source, at the positions its export data records; -trimpath would
// rewrite those to import paths and empty every description.
func TestDocsSurviveTrimpath(t *testing.T) {
	t.Setenv("GOFLAGS", "-trimpath")
	files, err := Generate(Options{Dir: fixture})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		want, readErr := os.ReadFile(f.Path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Equal(want, f.Data) {
			t.Errorf("%s differs from the golden file under GOFLAGS=-trimpath", f.Path)
		}
	}
}

// TestUnreadableFieldSourceFails checks that a field whose source file
// cannot be read fails the run instead of losing its description.
func TestUnreadableFieldSourceFails(t *testing.T) {
	fset := token.NewFileSet()
	missing := filepath.Join(t.TempDir(), "gone", "conf.go")
	file := fset.AddFile(missing, -1, 100)
	file.SetLinesForContent([]byte(strings.Repeat("\n", 99)))
	field := types.NewField(file.Pos(40), nil, "Addr", types.Typ[types.String], false)
	l := &loader{fset: fset, docs: map[string]*ast.File{}, ext: map[string]*ast.File{}, extFset: token.NewFileSet()}
	if doc := l.fieldDoc(field, pos{file: missing, line: 41}); doc != "" {
		t.Errorf("doc = %q, want none", doc)
	}
	l.fieldDoc(field, pos{file: missing, line: 41})
	if len(l.problems) != 1 {
		t.Fatalf("problems = %v, want one for the unreadable file", l.problems)
	}
	msg := l.problems[0].Error()
	for _, part := range []string{"Addr: read its doc comment", missing, "go mod download"} {
		if !strings.Contains(msg, part) {
			t.Errorf("problem %q does not mention %q", msg, part)
		}
	}
}
