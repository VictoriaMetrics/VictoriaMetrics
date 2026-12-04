package fslocal

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFSListPartsWithTrailingSlashInDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "testfile"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}

	// trailing slash must not cause ListParts to panic
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/10823
	fs := &FS{Dir: dir + string(filepath.Separator)}
	if err := fs.Init(); err != nil {
		t.Fatalf("Init error: %s", err)
	}
	defer fs.MustStop()

	parts, err := fs.ListParts()
	if err != nil {
		t.Fatalf("ListParts error: %s", err)
	}
	if len(parts) != 1 {
		t.Fatalf("expected 1 part, got %d", len(parts))
	}
}

func TestFSListPartsMD5(t *testing.T) {
	dir := t.TempDir()
	partitionDir := filepath.Join(dir, "data", "small", "2026_01")
	if err := os.MkdirAll(partitionDir, 0700); err != nil {
		t.Fatal(err)
	}
	partsJSON := []byte(`["a","b"]`)
	if err := os.WriteFile(filepath.Join(partitionDir, "parts.json"), partsJSON, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partitionDir, "values.bin"), []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}

	fs := &FS{Dir: dir}
	if err := fs.Init(); err != nil {
		t.Fatalf("Init error: %s", err)
	}
	defer fs.MustStop()

	parts, err := fs.ListParts()
	if err != nil {
		t.Fatalf("ListParts error: %s", err)
	}
	md5s := make(map[string]string)
	for _, p := range parts {
		md5s[p.Path] = p.MD5
	}
	sum := md5.Sum(partsJSON)
	if got, want := md5s["data/small/2026_01/parts.json"], hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("unexpected md5 for parts.json; got %q; want %q", got, want)
	}
	if got := md5s["data/small/2026_01/values.bin"]; got != "" {
		t.Fatalf("unexpected md5 for values.bin; got %q; want empty", got)
	}
}
