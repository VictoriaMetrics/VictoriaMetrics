package streamaggr

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// labelsCleanupInterval is the interval between cleanupLabels calls.
const labelsCleanupInterval = 5 * time.Minute

func init() {
	go func() {
		ticker := time.NewTicker(labelsCleanupInterval)
		for range ticker.C {
			cleanupLabels()
		}
	}()
}

// labelsCleanupLock serializes cleanupLabels calls.
var labelsCleanupLock sync.Mutex

// cleanupLabels frees lc labels that no aggregator or deduplicator uses,
// so label churn doesn't grow memory until restart. It returns the number of freed labels.
func cleanupLabels() int {
	labelsCleanupLock.Lock()
	defer labelsCleanupLock.Unlock()

	if pushesInFlight[(pushesGen.Load()+1)%2].Load() != 0 {
		// A Push that started before the previous cleanup may still hold keys it didn't store.
		return 0
	}
	freed := lc.Cleanup(func(mark func([]byte)) {
		labelsUsers.Range(func(u, _ any) bool {
			switch u := u.(type) {
			case *aggregator:
				u.markLabels(mark)
			case *Deduplicator:
				u.markLabels(mark)
			default:
				logger.Panicf("BUG: unexpected type in labelsUsers: %T", u)
			}
			return true
		})
	})
	pushesGen.Add(1)
	return freed
}

// pushesInFlight counts in-flight Push calls per generation.
// A Push compresses keys before it stores them, so markLabels can't see them yet. This can take long,
// since a flush calls pushFunc while it holds the lock of an output that the Push may wait for.
// Every cleanup starts a new generation and is skipped while Push calls of the previous generation are in flight.
var (
	pushesGen      atomic.Uint64
	pushesInFlight [2]atomic.Int64
)

// startPush counts a Push in the current generation of pushesInFlight and returns the generation.
// Call finishPush with it when the Push stored its keys.
func startPush() uint64 {
	for {
		gen := pushesGen.Load()
		pushesInFlight[gen%2].Add(1)
		if pushesGen.Load() == gen {
			return gen
		}
		// A cleanup started a new generation meanwhile, so count the Push in it.
		pushesInFlight[gen%2].Add(-1)
	}
}

// finishPush ends a Push that startPush counted in gen.
func finishPush(gen uint64) {
	pushesInFlight[gen%2].Add(-1)
}

// labelsUsers holds every running aggregator and deduplicator.
var labelsUsers sync.Map

func (a *aggregator) markLabels(mark func([]byte)) {
	// A dedup flush moves keys from a.da to a.aggrOutputs, so mark a.da first.
	if a.da != nil {
		a.da.markKeys(func(key string) {
			markKeyLabels(mark, key)
		})
	}
	a.aggrOutputs.markLabels(mark)
}

func (d *Deduplicator) markLabels(mark func([]byte)) {
	d.da.markKeys(func(key string) {
		mark(bytesutil.ToUnsafeBytes(key))
	})
}

// markKeys calls mark for every key in da, including the keys a flush took but didn't pass on yet.
func (da *dedupAggr) markKeys(mark func(key string)) {
	for i := range da.shards {
		shard := &da.shards[i]
		for _, state := range []*dedupAggrState{&shard.blue, &shard.green} {
			state.mu.Lock()
			for key := range state.m {
				mark(key)
			}
			for key := range state.flushing {
				mark(key)
			}
			state.mu.Unlock()
		}
	}
}

// markLabels calls mark for the labels of every output key and every input key stored in ao.
func (ao *aggrOutputs) markLabels(mark func([]byte)) {
	markInputKey := func(key string) {
		if ao.useInputKey {
			mark(bytesutil.ToUnsafeBytes(key))
		} else {
			markKeyLabels(mark, key)
		}
	}
	ao.m.Range(func(k, v any) bool {
		mark(bytesutil.ToUnsafeBytes(k.(string)))
		av := v.(*aggrValues)
		av.mu.Lock()
		for _, outputs := range [][]aggrValue{av.blue, av.green} {
			for _, o := range outputs {
				// Every output that stores input keys must be here.
				switch o := o.(type) {
				case *totalAggrValue:
					o.markInputKeys(markInputKey)
				case *increaseAggrValue:
					o.markInputKeys(markInputKey)
				case *rateAggrValue:
					o.markInputKeys(markInputKey)
				case *countSeriesAggrValue:
					o.markInputKeys(markInputKey)
				}
			}
		}
		av.mu.Unlock()
		return true
	})
}

// markKeyLabels calls mark for the output and input labels of a key made by compressLabels.
func markKeyLabels(mark func([]byte), key string) {
	src := bytesutil.ToUnsafeBytes(key)
	outputKeyLen, nSize := encoding.UnmarshalVarUint64(src)
	if nSize <= 0 {
		logger.Panicf("BUG: cannot unmarshal outputKeyLen from uvarint")
	}
	src = src[nSize:]
	mark(src[:outputKeyLen])
	mark(src[outputKeyLen:])
}
