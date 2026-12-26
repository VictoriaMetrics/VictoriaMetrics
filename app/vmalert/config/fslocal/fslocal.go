package fslocal

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

var ignoreDotFiles = flag.Bool("rule.ignoreDotFiles", false, "Skip files whose names start with a dot when matching local -rule glob patterns. Explicit file paths are still loaded.")

// FS represents a local file system
type FS struct {
	// Pattern is used for matching one or multiple files.
	// The pattern may describe hierarchical names such as
	// /usr/*/bin/ed (assuming the Separator is '/').
	Pattern string
}

// Init verifies that configured Pattern is correct
func (fs *FS) Init() error {
	_, err := doublestar.FilepathGlob(fs.Pattern)
	return err
}

// String implements Stringer interface
func (fs *FS) String() string {
	return fmt.Sprintf("Local FS{MatchPattern: %q}", fs.Pattern)
}

// List returns the list of file names which will be read via Read fn
func (fs *FS) List() ([]string, error) {
	matches, err := doublestar.FilepathGlob(fs.Pattern)
	if err != nil {
		return nil, fmt.Errorf("error while matching files via pattern %s: %w", fs.Pattern, err)
	}
	if *ignoreDotFiles && hasGlobMeta(fs.Pattern) {
		matches = slices.DeleteFunc(matches, func(path string) bool {
			return strings.HasPrefix(filepath.Base(path), ".")
		})
	}
	return matches, nil
}

// Match doublestar's metacharacters, respecting escaped literals on Unix.
func hasGlobMeta(pattern string) bool {
	pattern = filepath.ToSlash(filepath.Clean(pattern))
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '*', '?', '[', '{':
			return true
		}
	}
	return false
}

// Read returns a map of read files where
// key is the file name and value is file's content.
func (fs *FS) Read(files []string) (map[string][]byte, error) {
	result := make(map[string][]byte)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("error while reading file %q: %w", path, err)
		}
		result[path] = data
	}
	return result, nil
}
