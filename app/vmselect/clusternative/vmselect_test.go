package clusternative

import (
	"flag"
	"testing"
)

func TestDisableWritesFlag(t *testing.T) {
	f := flag.Lookup("clusternative.disableWrites")
	if f == nil {
		t.Fatalf("missing -clusternative.disableWrites flag")
	}
	if f.DefValue != "false" {
		t.Fatalf("unexpected default value for -clusternative.disableWrites: got %q, want %q", f.DefValue, "false")
	}
}
