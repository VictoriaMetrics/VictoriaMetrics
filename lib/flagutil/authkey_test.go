package flagutil

import (
	"os"
	"path/filepath"
	"testing"
)

func writeKeysFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.txt")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("cannot write keys file: %s", err)
	}
	return path
}

func TestAuthKeyIsEmpty(t *testing.T) {
	f := func(value string, expected bool) {
		t.Helper()
		k := AuthKey{
			flagname: "foo",
		}
		if err := k.Set(value); err != nil {
			t.Fatalf("cannot set value: %s", err)
		}
		if ok := k.IsEmpty(); ok != expected {
			t.Fatalf("unexpected IsEmpty() result for value %q; got %v; want %v", value, ok, expected)
		}
	}

	f("", true)
	f("top-secret-key", false)
	f("file://"+writeKeysFile(t, "foo-bar-baz\n"), false)
	f("file://"+writeKeysFile(t, "old-secret\nnew-secret\n"), false)
	f("file://"+writeKeysFile(t, " \n\n"), true)
	f("http://127.0.0.1:56283/aaa/bb?cc=dd", false)
}

func TestAuthKeyMatches(t *testing.T) {
	f := func(value, s string, expected bool) {
		t.Helper()
		k := AuthKey{
			flagname: "foo",
		}
		if err := k.Set(value); err != nil {
			t.Fatalf("cannot set value: %s", err)
		}
		if ok := k.Matches(s); ok != expected {
			t.Fatalf("unexpected Matches(%q) result for value %q; got %v; want %v", s, value, ok, expected)
		}
	}

	f("", "", false)
	f("", "foo", false)

	f("secret", "secret", true)
	f("secret", "secre", false)
	f("secret", "secrets", false)
	f("secret", "", false)

	f("old\nnew", "old", true)
	f("old\nnew", "new", true)
	f("old\n\nnew  \n", "new", true)
	f("old\nnew", "old\nnew", false)

	keys := "file://" + writeKeysFile(t, "old-secret\n\nnew-secret  \r\n")
	f(keys, "old-secret", true)
	f(keys, "new-secret", true)
	f(keys, "wrong-secret", false)
	f(keys, "", false)
	f(keys, "old-secret\nnew-secret", false)

	f("file://"+writeKeysFile(t, " \n\n"), "", false)
}

func TestAuthKeyRereadFromFile(t *testing.T) {
	path := writeKeysFile(t, "old-secret\n")
	k := AuthKey{
		flagname: "foo",
	}
	if err := k.Set("file://" + path); err != nil {
		t.Fatalf("cannot set value: %s", err)
	}
	if !k.Matches("old-secret") {
		t.Fatalf("expecting old-secret to match")
	}

	if err := os.WriteFile(path, []byte("old-secret\nnew-secret\n"), 0o600); err != nil {
		t.Fatalf("cannot update keys file: %s", err)
	}
	k.nextRefreshTimestamp.Store(0)
	if !k.Matches("old-secret") || !k.Matches("new-secret") {
		t.Fatalf("expecting both old-secret and new-secret to match")
	}

	if err := os.WriteFile(path, []byte("new-secret\n"), 0o600); err != nil {
		t.Fatalf("cannot update keys file: %s", err)
	}
	k.nextRefreshTimestamp.Store(0)
	if k.Matches("old-secret") || !k.Matches("new-secret") {
		t.Fatalf("expecting only new-secret to match")
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("cannot remove keys file: %s", err)
	}
	k.nextRefreshTimestamp.Store(0)
	if !k.Matches("new-secret") {
		t.Fatalf("expecting new-secret to match after the failed re-read")
	}
}

func TestAuthKeyPlaceholderIsNotSplit(t *testing.T) {
	k := AuthKey{
		flagname: "foo",
	}
	if err := k.Set("file://" + filepath.Join(t.TempDir(), "missing.txt")); err != nil {
		t.Fatalf("cannot set value: %s", err)
	}
	values := *k.values.Load()
	if len(values) != 1 || len(values[0]) != 64 {
		t.Fatalf("unexpected placeholder values: got %d values; want a single 64-byte value", len(values))
	}
}
