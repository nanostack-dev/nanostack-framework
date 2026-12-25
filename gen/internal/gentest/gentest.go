// Package gentest holds test helpers for the generator contract of package
// gen.
package gentest

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/nanostack-dev/nanostack-framework/gen"
)

// Problems returns the problems in err and fails the test when err is nil,
// when a problem is not a *gen.Error the generator built, or when one has no
// Fix: every generator error names its fix.
func Problems(t testing.TB, err error) []*gen.Error {
	t.Helper()
	if err == nil {
		t.Fatal("got no error")
	}
	problems := gen.Errors(err)
	for _, p := range problems {
		if p.Fix == "" {
			t.Errorf("problem %q has no Fix (cause %T); build it with gen.Errorf", p.Msg, p.Err)
		}
		if p.Msg == "" {
			t.Errorf("problem with fix %q has no Msg", p.Fix)
		}
	}
	return problems
}

// Golden compares every file that generate returns with the file on disk,
// or writes it when update is set. pkg is the package under gen, for the
// command that a failure names.
func Golden(t *testing.T, pkg string, update bool, generate func() ([]gen.File, error)) {
	t.Helper()
	files, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if update {
			if err = os.WriteFile(f.Path, f.Data, 0o644); err != nil { //nolint:gosec // a committed file
				t.Fatal(err)
			}
			continue
		}
		want, readErr := os.ReadFile(f.Path)
		if readErr != nil {
			t.Fatalf("%v; run go -C gen test ./%s -update", readErr, pkg)
		}
		if !bytes.Equal(want, f.Data) {
			t.Errorf("%s differs from generator output; run go -C gen test ./%s -update and review the diff",
				f.Path, pkg)
		}
	}
}

// Deterministic fails the test when generate returns other bytes on a later run.
func Deterministic(t *testing.T, generate func() ([]gen.File, error)) {
	t.Helper()
	first, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		again, againErr := generate()
		if againErr != nil {
			t.Fatal(againErr)
		}
		for i := range first {
			if !bytes.Equal(first[i].Data, again[i].Data) {
				t.Fatalf("%s changed between runs", first[i].Path)
			}
		}
	}
}

// Environment reports whether any problem in err wraps gen.ErrEnvironment.
func Environment(err error) bool {
	for _, p := range gen.Errors(err) {
		if errors.Is(p, gen.ErrEnvironment) {
			return true
		}
	}
	return false
}
