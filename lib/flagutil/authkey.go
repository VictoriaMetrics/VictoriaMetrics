package flagutil

import (
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs/fscore"
)

// NewAuthKey returns new `authKey` flag with the given name and description.
//
// The key value is hidden when calling AuthKey.String() for security reasons,
// since the returned value can be put in logs.
// Call AuthKey.Matches() for checking the given key against the accepted keys.
func NewAuthKey(name, description string) *AuthKey {
	description += fmt.Sprintf("\nFlag value can be read from the given file when using -%s=file:///abs/path/to/file or -%s=file://./relative/path/to/file."+
		"\nFlag value can be read from the given http/https url when using -%s=http://host/path or -%s=https://host/path", name, name, name, name)
	k := &AuthKey{
		flagname: name,
	}
	k.storeValue("")
	flag.Var(k, name, description)
	return k
}

// AuthKey is a flag holding one or more auth keys.
//
// If the flag value is file:///path/to/file or http://host/path ,
// then its contents is automatically re-read from the given file or url.
// Every non-empty line of the flag value, file or url contents is accepted as a valid key.
type AuthKey struct {
	nextRefreshTimestamp atomic.Uint64

	values atomic.Pointer[[]string]

	flagname string

	sourcePath string
}

// Name returns the name of k flag.
func (k *AuthKey) Name() string {
	return k.flagname
}

// IsEmpty returns true if k has no accepted keys.
//
// It re-reads k values from the file:///path/to/file or http://host/path
// if they were passed to AuthKey.Set.
func (k *AuthKey) IsEmpty() bool {
	k.maybeRereadValues()
	return len(*k.values.Load()) == 0
}

// Matches returns true if s equals to any of the accepted k keys.
//
// It re-reads k values from the file:///path/to/file or http://host/path
// if they were passed to AuthKey.Set.
func (k *AuthKey) Matches(s string) bool {
	k.maybeRereadValues()
	for _, v := range *k.values.Load() {
		if v == s {
			return true
		}
	}
	return false
}

func (k *AuthKey) maybeRereadValues() {
	if k.sourcePath == "" {
		return
	}
	tsCurr := fasttime.UnixTimestamp()
	tsNext := k.nextRefreshTimestamp.Load()
	if tsCurr < tsNext {
		return
	}

	k.nextRefreshTimestamp.Store(tsCurr + 2)
	s, err := fscore.ReadPasswordFromFileOrHTTP(k.sourcePath)
	if err != nil {
		log.Printf("flagutil: fall back to the previous keys for -%s, since failed to re-read them from %q: %s\n", k.flagname, k.sourcePath, err)
		return
	}
	k.storeValue(s)
}

func (k *AuthKey) storeValue(s string) {
	var values []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if line != "" {
			values = append(values, line)
		}
	}
	k.values.Store(&values)
}

// String implements flag.Value interface.
func (k *AuthKey) String() string {
	return "secret"
}

// Set implements flag.Value interface.
func (k *AuthKey) Set(value string) error {
	k.nextRefreshTimestamp.Store(0)
	switch {
	case strings.HasPrefix(value, "file://"):
		k.sourcePath = strings.TrimPrefix(value, "file://")
		k.initRandomValue()
		return nil
	case strings.HasPrefix(value, "http://"), strings.HasPrefix(value, "https://"):
		k.sourcePath = value
		k.initRandomValue()
		return nil
	default:
		k.sourcePath = ""
		k.storeValue(value)
		return nil
	}
}

func (k *AuthKey) initRandomValue() {
	var buf [64]byte
	_, err := io.ReadFull(rand.Reader, buf[:])
	if err != nil {
		panic(fmt.Errorf("FATAL: cannot read random data: %w", err))
	}
	values := []string{string(buf[:])}
	k.values.Store(&values)
}
