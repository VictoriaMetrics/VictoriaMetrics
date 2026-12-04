package fs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestMustWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "parts.json")

	// Initial write when destination does not exist.
	MustWriteAtomic(path, []byte(`["part1"]`), false)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %q: %s", path, err)
	}
	if string(got) != `["part1"]` {
		t.Fatalf("unexpected content; got %q; want %q", got, `["part1"]`)
	}

	// Overwrite existing file when canOverwrite is true.
	MustWriteAtomic(path, []byte(`["part1","part2"]`), true)
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %q: %s", path, err)
	}
	if string(got) != `["part1","part2"]` {
		t.Fatalf("unexpected content after overwrite; got %q; want %q", got, `["part1","part2"]`)
	}
}

func TestRenameFileWithFallback_ReplaceFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "parts.json.tmp.1")
	dst := filepath.Join(dir, "parts.json")

	if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
		t.Fatalf("cannot write dst: %s", err)
	}
	if err := os.WriteFile(src, []byte("new-via-replace"), 0600); err != nil {
		t.Fatalf("cannot write src: %s", err)
	}

	renameErr := &os.LinkError{Op: "rename", Old: src, New: dst, Err: windows.ERROR_PATH_NOT_FOUND}
	failingRename := func(_, _ string) error {
		return renameErr
	}

	if err := renameFileWithFallback(src, dst, true, failingRename, replaceFile); err != nil {
		t.Fatalf("unexpected error from renameFileWithFallback: %s", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("cannot read dst: %s", err)
	}
	if string(got) != "new-via-replace" {
		t.Fatalf("unexpected dst content; got %q; want %q", got, "new-via-replace")
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected src to be removed, got stat err=%v", err)
	}
}

func TestRenameFileWithFallback_RemoveThenRename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "parts.json.tmp.2")
	dst := filepath.Join(dir, "parts.json")

	if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
		t.Fatalf("cannot write dst: %s", err)
	}
	if err := os.WriteFile(src, []byte("new-via-remove-rename"), 0600); err != nil {
		t.Fatalf("cannot write src: %s", err)
	}

	renameCalls := 0
	renameFn := func(oldpath, newpath string) error {
		renameCalls++
		if renameCalls == 1 {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: windows.ERROR_PATH_NOT_FOUND}
		}
		return os.Rename(oldpath, newpath)
	}
	failingReplace := func(_, _ string) error {
		return windows.ERROR_PATH_NOT_FOUND
	}

	if err := renameFileWithFallback(src, dst, true, renameFn, failingReplace); err != nil {
		t.Fatalf("unexpected error from renameFileWithFallback: %s", err)
	}
	if renameCalls != 2 {
		t.Fatalf("expected 2 rename attempts; got %d", renameCalls)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("cannot read dst: %s", err)
	}
	if string(got) != "new-via-remove-rename" {
		t.Fatalf("unexpected dst content; got %q; want %q", got, "new-via-remove-rename")
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected src to be removed, got stat err=%v", err)
	}
}

func TestRenameFileWithFallback_CopyFallback(t *testing.T) {
	t.Run("dst-exists", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "parts.json.tmp.3")
		dst := filepath.Join(dir, "parts.json")

		if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
			t.Fatalf("cannot write dst: %s", err)
		}
		if err := os.WriteFile(src, []byte("new-via-copy"), 0600); err != nil {
			t.Fatalf("cannot write src: %s", err)
		}

		alwaysFailRename := func(oldpath, newpath string) error {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: windows.ERROR_PATH_NOT_FOUND}
		}
		alwaysFailReplace := func(_, _ string) error {
			return windows.ERROR_PATH_NOT_FOUND
		}

		if err := renameFileWithFallback(src, dst, true, alwaysFailRename, alwaysFailReplace); err != nil {
			t.Fatalf("unexpected error from renameFileWithFallback: %s", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("cannot read dst: %s", err)
		}
		if string(got) != "new-via-copy" {
			t.Fatalf("unexpected dst content; got %q; want %q", got, "new-via-copy")
		}
		if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected src to be removed, got stat err=%v", err)
		}
	})

	t.Run("dst-missing", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "parts.json.tmp.4")
		dst := filepath.Join(dir, "parts.json")

		if err := os.WriteFile(src, []byte("brand-new-via-copy"), 0600); err != nil {
			t.Fatalf("cannot write src: %s", err)
		}

		alwaysFailRename := func(oldpath, newpath string) error {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: windows.ERROR_PATH_NOT_FOUND}
		}
		alwaysFailReplace := func(_, _ string) error {
			return windows.ERROR_PATH_NOT_FOUND
		}

		if err := renameFileWithFallback(src, dst, false, alwaysFailRename, alwaysFailReplace); err != nil {
			t.Fatalf("unexpected error from renameFileWithFallback: %s", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("cannot read dst: %s", err)
		}
		if string(got) != "brand-new-via-copy" {
			t.Fatalf("unexpected dst content; got %q; want %q", got, "brand-new-via-copy")
		}
		if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected src to be removed, got stat err=%v", err)
		}
	})
}

func TestRenameFileWithFallback_NoFallbackCases(t *testing.T) {
	t.Run("missing-src", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "missing.tmp")
		dst := filepath.Join(dir, "parts.json")
		wantErr := &os.LinkError{Op: "rename", Old: src, New: dst, Err: windows.ERROR_PATH_NOT_FOUND}

		err := renameFileWithFallback(src, dst, true, func(_, _ string) error { return wantErr }, replaceFile)
		if !errors.Is(err, wantErr) {
			t.Fatalf("unexpected error; got %v; want %v", err, wantErr)
		}
	})

	t.Run("missing-dst-dir", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "parts.json.tmp")
		dst := filepath.Join(dir, "nonexistent", "parts.json")
		if err := os.WriteFile(src, []byte("data"), 0600); err != nil {
			t.Fatalf("cannot write src: %s", err)
		}
		wantErr := &os.LinkError{Op: "rename", Old: src, New: dst, Err: windows.ERROR_PATH_NOT_FOUND}

		err := renameFileWithFallback(src, dst, true, func(_, _ string) error { return wantErr }, replaceFile)
		if !errors.Is(err, wantErr) {
			t.Fatalf("unexpected error; got %v; want %v", err, wantErr)
		}
	})

	t.Run("cannot-overwrite-existing-dst", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "parts.json.tmp")
		dst := filepath.Join(dir, "parts.json")
		if err := os.WriteFile(dst, []byte("keep"), 0600); err != nil {
			t.Fatalf("cannot write dst: %s", err)
		}
		if err := os.WriteFile(src, []byte("overwrite"), 0600); err != nil {
			t.Fatalf("cannot write src: %s", err)
		}
		wantErr := &os.LinkError{Op: "rename", Old: src, New: dst, Err: windows.ERROR_PATH_NOT_FOUND}

		err := renameFileWithFallback(src, dst, false, func(_, _ string) error { return wantErr }, replaceFile)
		if !errors.Is(err, wantErr) {
			t.Fatalf("unexpected error; got %v; want %v", err, wantErr)
		}
		got, readErr := os.ReadFile(dst)
		if readErr != nil {
			t.Fatalf("cannot read dst: %s", readErr)
		}
		if string(got) != "keep" {
			t.Fatalf("dst was modified despite canOverwrite=false; got %q", got)
		}
	})

	t.Run("non-path-not-found-error", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "parts.json.tmp")
		dst := filepath.Join(dir, "parts.json")
		if err := os.WriteFile(dst, []byte("keep"), 0600); err != nil {
			t.Fatalf("cannot write dst: %s", err)
		}
		if err := os.WriteFile(src, []byte("new"), 0600); err != nil {
			t.Fatalf("cannot write src: %s", err)
		}
		wantErr := &os.LinkError{Op: "rename", Old: src, New: dst, Err: windows.ERROR_DISK_FULL}

		err := renameFileWithFallback(src, dst, true, func(_, _ string) error { return wantErr }, replaceFile)
		if !errors.Is(err, wantErr) {
			t.Fatalf("unexpected error; got %v; want %v", err, wantErr)
		}
	})
}
