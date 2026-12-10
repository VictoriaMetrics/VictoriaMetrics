package s3fifoblockcache

import (
	"testing"
)

func TestEntryQueue(t *testing.T) {
	f := func(itemsCount int) {
		t.Helper()

		var q entryQueue
		if e := q.pop(); e != nil {
			t.Fatalf("unexpected entry from empty queue")
		}

		// Interleave pushes and pops in order to wrap around the ring buffer.
		entries := make([]*entry, itemsCount)
		for i := range entries {
			entries[i] = &entry{sizeBytes: i}
		}
		next := 0
		for i, e := range entries {
			q.push(e)
			if i%3 == 0 {
				e1 := q.pop()
				if e1 != entries[next] {
					t.Fatalf("unexpected entry; got %d; want %d", e1.sizeBytes, next)
				}
				next++
			}
		}
		for next < itemsCount {
			e1 := q.pop()
			if e1 != entries[next] {
				t.Fatalf("unexpected entry; got %d; want %d", e1.sizeBytes, next)
			}
			next++
		}
		if q.size != 0 {
			t.Fatalf("unexpected queue length; got %d; want 0", q.size)
		}
		if len(q.items) > minQueueCap {
			t.Fatalf("the queue must shrink after popping all the items; got capacity %d", len(q.items))
		}
	}

	f(1)
	f(minQueueCap)
	f(minQueueCap + 1)
	f(10000)
}

func TestEntryQueueCompact(t *testing.T) {
	var q entryQueue
	for i := range 1000 {
		q.push(&entry{sizeBytes: i})
	}
	// Wrap around the ring buffer.
	for range 100 {
		q.push(q.pop())
	}
	for i := range q.size {
		e := q.items[(q.head+i)&q.mask]
		if e.sizeBytes%4 != 0 {
			e.removed = true
			q.removedCount++
		}
	}
	q.compactIfNeeded()

	if q.removedCount != 0 {
		t.Fatalf("unexpected removedCount after compaction; got %d; want 0", q.removedCount)
	}
	if q.size != 250 {
		t.Fatalf("unexpected queue length after compaction; got %d; want 250", q.size)
	}
	prev := -1
	for range 250 {
		e := q.pop()
		if e.removed || e.sizeBytes%4 != 0 {
			t.Fatalf("unexpected entry after compaction: %d", e.sizeBytes)
		}
		// The order must be preserved, except of the wrap at 100.
		if e.sizeBytes < prev && e.sizeBytes != 0 {
			t.Fatalf("unexpected order after compaction; got %d after %d", e.sizeBytes, prev)
		}
		prev = e.sizeBytes
	}
}

func TestGhostQueue(t *testing.T) {
	var g ghostQueue

	for h := range uint64(100) {
		g.add(h, 10)
	}
	if g.size != 10 {
		t.Fatalf("unexpected ghost length; got %d; want 10", g.size)
	}
	if len(g.seqs) != 10 {
		t.Fatalf("unexpected ghost seqs length; got %d; want 10", len(g.seqs))
	}
	if g.remove(89) {
		t.Fatalf("expired hash must be missing in ghost")
	}
	if !g.remove(90) {
		t.Fatalf("recent hash must be in ghost")
	}
	if g.remove(90) {
		t.Fatalf("removed hash must be missing in ghost")
	}

	// Re-adding a hash, which is still in the queue, must keep it until its latest push expires.
	g.add(95, 10)
	for h := uint64(1000); h < 1005; h++ {
		g.add(h, 10)
	}
	// The first push of 95 has expired, but the second one must be still there.
	if !g.remove(95) {
		t.Fatalf("hash 95 must be in ghost after re-adding")
	}

	// The queue must shrink when maxLen drops.
	for h := range uint64(10000) {
		g.add(h, 10000)
	}
	g.add(1, 1)
	if g.size != 1 || len(g.seqs) != 1 {
		t.Fatalf("unexpected ghost length; got size=%d, seqs=%d; want 1", g.size, len(g.seqs))
	}
	if len(g.items) > 2*minQueueCap {
		t.Fatalf("the ghost must shrink; got capacity %d", len(g.items))
	}
}
