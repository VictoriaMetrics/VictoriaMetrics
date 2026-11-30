package flagutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPassword(t *testing.T) {
	p := Password{
		flagname: "foo",
	}

	// Verify that String returns "secret"
	expectedSecret := "secret"
	if s := p.String(); s != expectedSecret {
		t.Fatalf("unexpected value returned from Password.String; got %q; want %q", s, expectedSecret)
	}

	// set regular password
	expectedPassword := "top-secret-password"
	if err := p.Set(expectedPassword); err != nil {
		t.Fatalf("cannot set password: %s", err)
	}
	for range 5 {
		if s := p.Get(); s != expectedPassword {
			t.Fatalf("unexpected password; got %q; want %q", s, expectedPassword)
		}
		if s := p.String(); s != expectedSecret {
			t.Fatalf("unexpected value returned from Password.String; got %q; want %q", s, expectedSecret)
		}
	}

	// read the password from file by relative path
	absPassFile := writePasswordFile(t, "foo-bar-baz\n")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot get working directory: %s", err)
	}
	localPassFile, err := filepath.Rel(wd, absPassFile)
	if err != nil {
		t.Fatalf("cannot get relative path: %s", err)
	}
	expectedPassword = "foo-bar-baz"
	path := "file://" + localPassFile
	if err := p.Set(path); err != nil {
		t.Fatalf("cannot set password to file: %s", err)
	}
	for range 5 {
		if s := p.Get(); s != expectedPassword {
			t.Fatalf("unexpected password; got %q; want %q", s, expectedPassword)
		}
		if s := p.String(); s != expectedSecret {
			t.Fatalf("unexpected value returned from Password.String; got %q; want %q", s, expectedSecret)
		}
	}

	// read the password from file by absolute path
	expectedPassword = "foo-bar-baz"
	path = "file://" + absPassFile
	if err := p.Set(path); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	for range 5 {
		if s := p.Get(); s != expectedPassword {
			t.Fatalf("unexpected password; got %q; want %q", s, expectedPassword)
		}
		if s := p.String(); s != expectedSecret {
			t.Fatalf("unexpected value returned from Password.String; got %q; want %q", s, expectedSecret)
		}
	}

	// try reading the password from non-existing url
	if err := p.Set("http://127.0.0.1:56283/aaa/bb?cc=dd"); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	for range 5 {
		if s := p.Get(); len(s) != 64 {
			t.Fatalf("unexpected password obtained: %q; must be random 64-byte password", s)
		}
		if s := p.String(); s != expectedSecret {
			t.Fatalf("unexpected value returned from Password.String; got %q; want %q", s, expectedSecret)
		}
	}
}

func writePasswordFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "password.txt")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("cannot write password file: %s", err)
	}
	return path
}

func TestPasswordGetMultiLine(t *testing.T) {
	p := Password{
		flagname: "foo",
	}
	if err := p.Set("file://" + writePasswordFile(t, "old-secret\n\nnew-secret  \n")); err != nil {
		t.Fatalf("cannot set password: %s", err)
	}
	if s := p.Get(); s != "old-secret" {
		t.Fatalf("unexpected password; got %q; want %q", s, "old-secret")
	}
}

func TestPasswordIsEmpty(t *testing.T) {
	f := func(value string, expected bool) {
		t.Helper()
		p := Password{
			flagname: "foo",
		}
		if err := p.Set(value); err != nil {
			t.Fatalf("cannot set password: %s", err)
		}
		if ok := p.IsEmpty(); ok != expected {
			t.Fatalf("unexpected IsEmpty() result for value %q; got %v; want %v", value, ok, expected)
		}
	}

	f("", true)
	f("top-secret-password", false)
	f("file://"+writePasswordFile(t, "foo-bar-baz\n"), false)
	f("file://"+writePasswordFile(t, "old-secret\nnew-secret\n"), false)
	f("file://"+writePasswordFile(t, " \n\n"), true)
	f("http://127.0.0.1:56283/aaa/bb?cc=dd", false)
}

func TestPasswordMatches(t *testing.T) {
	f := func(value, s string, expected bool) {
		t.Helper()
		p := Password{
			flagname: "foo",
		}
		if err := p.Set(value); err != nil {
			t.Fatalf("cannot set password: %s", err)
		}
		if ok := p.Matches(s); ok != expected {
			t.Fatalf("unexpected Matches(%q) result for value %q; got %v; want %v", s, value, ok, expected)
		}
	}

	f("", "", true)
	f("", "foo", false)
	f("top-secret-password", "top-secret-password", true)
	f("top-secret-password", "wrong", false)
	f("foo\nbar", "foo\nbar", true)
	f("foo\nbar", "foo", false)
	f("file://"+writePasswordFile(t, "foo-bar-baz\n"), "foo-bar-baz", true)
	passwordsFile := "file://" + writePasswordFile(t, "old-secret\n\nnew-secret  \n")
	f(passwordsFile, "old-secret", true)
	f(passwordsFile, "new-secret", true)
	f(passwordsFile, "", false)
	f(passwordsFile, "old-secret\n\nnew-secret", false)
}
