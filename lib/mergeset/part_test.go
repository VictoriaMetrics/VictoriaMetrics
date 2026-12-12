package mergeset

import (
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/blockcache"
)

func TestReleaseSparseCache(t *testing.T) {
	k := blockcache.Key{Part: &part{}}

	AcquireSparseCache()
	AcquireSparseCache()
	if !ibSparseCache.TryPutBlock(k, &inmemoryBlock{}) {
		t.Fatalf("cannot put block into the sparse cache")
	}

	ReleaseSparseCache()
	if ibSparseCache.GetBlock(k) == nil {
		t.Fatalf("the sparse cache must keep blocks while it has users")
	}

	ReleaseSparseCache()
	if ibSparseCache.GetBlock(k) != nil {
		t.Fatalf("the sparse cache must be reset when it has no users")
	}
}
