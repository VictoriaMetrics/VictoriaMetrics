package common

import (
	"testing"
)

func TestIsLocalPathInsideDir(t *testing.T) {
	f := func(dir, path string, expected bool) {
		t.Helper()
		p := Part{Path: path}
		if got := p.IsLocalPathInsideDir(dir); got != expected {
			t.Fatalf("IsLocalPathInsideDir(%q, %q): got %v, want %v", dir, path, got, expected)
		}
	}

	// normal path inside dir
	f("/data/storage", "parts/segment1/data.bin", true)

	// dir with trailing slash is normalized
	f("/data/storage/", "parts/segment1/data.bin", true)

	// deeply nested path
	f("/data/storage", "a/b/c/d/e/file.dat", true)

	// traversal that stays inside dir
	f("/data/storage", "foo/../bar/file.dat", true)

	// root dir allows any path
	f("/", "any/path/here", true)

	// root dir allows traversal attempts since nothing is outside /
	f("/", "../outside/marker.txt", true)

	// path with leading slash is treated as relative by filepath.Join and stays inside dir
	f("/data/storage", "/outside/marker.txt", true)

	// dir with .. components is normalized; path inside resolved dir
	f("/data/storage/../foo", "parts/file.dat", true)

	// dir with .. components is normalized; traversal outside resolved dir
	f("/data/storage/../foo", "../storage/evil.txt", false)

	// simple traversal
	f("/data/storage", "../outside/marker.txt", false)

	// traversal with trailing slash in dir
	f("/data/storage/", "../outside/marker.txt", false)

	// deep traversal
	f("/data/storage", "a/../../outside/marker.txt", false)

	// sibling directory whose name shares a prefix with dir
	f("/data/storage", "../storagefoo/evil.txt", false)
}

func TestIsMutable(t *testing.T) {
	f := func(partPath string, expected bool) {
		t.Helper()
		p := Part{Path: partPath}
		if got := p.IsMutable(); got != expected {
			t.Fatalf("IsMutable() for %q: got %v, want %v", partPath, got, expected)
		}
	}

	f("parts.json", true)
	f("data/small/2024_01/parts.json", true)
	f("indexdb/1838A2E6BE5C4E9F/parts.json", true)
	f("appliedRetention.txt", true)
	f("data/appliedRetention.txt", true)

	f("data/small/2024_01/18C736C75B72F86E/metadata.json", false)
	f("data/small/2024_01/18C736C75B72F86E/values.bin", false)
	f("data/small/2024_01/oldparts.json", false)
	f("data/small/2024_01/parts.json/foo", false)
	f("", false)
}

func TestPartsDifferenceMD5(t *testing.T) {
	f := func(path, md5A, md5B string, expectDifferent bool) {
		t.Helper()
		a := []Part{{Path: path, Size: 10, ActualSize: 10, MD5: []byte(md5A)}}
		b := []Part{{Path: path, Size: 10, ActualSize: 10, MD5: []byte(md5B)}}
		if d := PartsDifference(a, b); (len(d) > 0) != expectDifferent {
			t.Fatalf("unexpected PartsDifference for %q with md5 %q and %q; got %d parts; want different: %v", path, md5A, md5B, len(d), expectDifferent)
		}
	}

	// mutable files are compared by md5
	f("data/small/2024_01/parts.json", "aa", "aa", false)
	f("data/small/2024_01/parts.json", "aa", "bb", true)

	// mutable files without md5 are always copied
	f("data/small/2024_01/parts.json", "aa", "", true)
	f("data/small/2024_01/parts.json", "", "", true)

	// immutable parts ignore md5, which listings set whenever the storage provides it
	f("data/small/2024_01/18C736C75B72F86E/values.bin", "aa", "", false)
}
