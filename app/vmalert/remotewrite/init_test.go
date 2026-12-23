package remotewrite

import (
	"context"
	"testing"
)

func TestInit(t *testing.T) {
	oldAddr := *addr
	defer func() { *addr = oldAddr }()

	*addr = "http://localhost:8428"
	for _, block := range []bool{false, true} {
		cl, err := Init(context.Background(), block)
		if err != nil {
			t.Fatal(err)
		}
		if err := cl.Close(); err != nil {
			t.Fatal(err)
		}
		if cl.blockOnFullQueue != block {
			t.Fatalf("unexpected blockOnFullQueue: got %t; want %t", cl.blockOnFullQueue, block)
		}
	}
}
