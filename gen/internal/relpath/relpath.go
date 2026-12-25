// Package relpath writes the paths that go into generated files.
package relpath

import "path/filepath"

// To returns path relative to dir, slash-separated, so the header of a
// generated file is the same on every machine.
func To(dir, path string) string {
	absPath, errPath := filepath.Abs(path)
	absDir, errDir := filepath.Abs(dir)
	if errPath != nil || errDir != nil {
		return filepath.ToSlash(path)
	}
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
