package storage

import (
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"regexp"
	"sort"
	"sync"
	"testing"
	"testing/quick"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestSearchQueryMarshalUnmarshal(t *testing.T) {
	rnd := rand.New(rand.NewSource(0))
	typ := reflect.TypeFor[*SearchQuery]()
	var buf []byte
	var sq2 SearchQuery

	for i := range 1000 {
		v, ok := quick.Value(typ, rnd)
		if !ok {
			t.Fatalf("cannot create random SearchQuery via testing/quick.Value")
		}
		sq1 := v.Interface().(*SearchQuery)
		if sq1 == nil {
			// Skip nil sq1.
			continue
		}
		tt := TenantToken{
			AccountID: sq1.AccountID,
			ProjectID: sq1.ProjectID,
		}
		buf = tt.Marshal(buf[:0])
		buf = sq1.MarshalWithoutTenant(buf)

		tail, err := sq2.Unmarshal(buf)
		if err != nil {
			t.Fatalf("cannot unmarshal SearchQuery: %s", err)
		}
		if len(tail) > 0 {
			t.Fatalf("unexpected tail left after SearchQuery unmarshaling; tail (len=%d): %q", len(tail), tail)
		}
		if sq2.AccountID != sq1.AccountID {
			t.Fatalf("unexpected AccountID; got %d; want %d", sq2.AccountID, sq1.AccountID)
		}
		if sq2.ProjectID != sq1.ProjectID {
			t.Fatalf("unexpected ProjectID; got %d; want %d", sq2.ProjectID, sq1.ProjectID)
		}
		if sq1.MinTimestamp != sq2.MinTimestamp {
			t.Fatalf("unexpected MinTimestamp; got %d; want %d", sq2.MinTimestamp, sq1.MinTimestamp)
		}
		if sq1.MaxTimestamp != sq2.MaxTimestamp {
			t.Fatalf("unexpected MaxTimestamp; got %d; want %d", sq2.MaxTimestamp, sq1.MaxTimestamp)
		}
		if len(sq1.TagFilterss) != len(sq2.TagFilterss) {
			t.Fatalf("unexpected TagFilterss len; got %d; want %d", len(sq2.TagFilterss), len(sq1.TagFilterss))
		}
		for ii := range sq1.TagFilterss {
			tagFilters1 := sq1.TagFilterss[ii]
			tagFilters2 := sq2.TagFilterss[ii]
			for j := range tagFilters1 {
				tf1 := &tagFilters1[j]
				tf2 := &tagFilters2[j]
				if string(tf1.Key) != string(tf2.Key) {
					t.Fatalf("unexpected Key on iteration %d,%d; got %X; want %X", i, j, tf2.Key, tf1.Key)
				}
				if string(tf1.Value) != string(tf2.Value) {
					t.Fatalf("unexpected Value on iteration %d,%d; got %X; want %X", i, j, tf2.Value, tf1.Value)
				}
				if tf1.IsNegative != tf2.IsNegative {
					t.Fatalf("unexpected IsNegative on iteration %d,%d; got %v; want %v", i, j, tf2.IsNegative, tf1.IsNegative)
				}
				if tf1.IsRegexp != tf2.IsRegexp {
					t.Fatalf("unexpected IsRegexp on iteration %d,%d; got %v; want %v", i, j, tf2.IsRegexp, tf1.IsRegexp)
				}
			}
		}
	}
}

func TestSearch(t *testing.T) {
	defer testRemoveAll(t)

	st := MustOpenStorage(t.Name(), OpenOptions{})
	defer st.MustClose()

	// Add rows to storage.
	const rowsCount = 2e4
	const rowsPerBlock = 1e3
	const metricGroupsCount = rowsCount / 5
	const accountsCount = 2

	mrs := make([]MetricRow, rowsCount)
	var mn MetricName
	mn.Tags = []Tag{
		{[]byte("job"), []byte("super-service")},
		{[]byte("instance"), []byte("8.8.8.8:1234")},
	}
	startTimestamp := timestampFromTime(time.Now())
	startTimestamp -= startTimestamp % (1e3 * 60 * 30)
	blockRowsCount := 0
	for i := range int(rowsCount) {
		mn.AccountID = uint32(i % accountsCount)
		mn.MetricGroup = fmt.Appendf(nil, "metric_%d", i%metricGroupsCount)

		mr := &mrs[i]
		mr.MetricNameRaw = mn.marshalRaw(nil)
		mr.Timestamp = startTimestamp + int64(i)
		mr.Value = float64(i)

		blockRowsCount++
		if blockRowsCount == rowsPerBlock {
			st.AddRows(mrs[i-blockRowsCount+1:i+1], defaultPrecisionBits)
			blockRowsCount = 0
		}
	}
	st.AddRows(mrs[rowsCount-blockRowsCount:], defaultPrecisionBits)
	st.DebugFlush()
	endTimestamp := mrs[len(mrs)-1].Timestamp

	// Run search.
	tr := TimeRange{
		MinTimestamp: startTimestamp + int64(rowsCount)/3,
		MaxTimestamp: endTimestamp - int64(rowsCount)/3,
	}

	t.Run("serial", func(t *testing.T) {
		if err := testSearchInternal(st, tr, mrs, accountsCount); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		ch := make(chan error, 3)
		for range cap(ch) {
			go func() {
				ch <- testSearchInternal(st, tr, mrs, accountsCount)
			}()
		}
		var firstError error
		for range cap(ch) {
			select {
			case err := <-ch:
				if err != nil && firstError == nil {
					firstError = err
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("timeout")
			}
		}
		if firstError != nil {
			t.Fatalf("unexpected error: %s", firstError)
		}
	})
}

func TestSearch_StaleMarkersWithLargeValues(t *testing.T) {
	defer testRemoveAll(t)

	const (
		accountID = 12
		projectID = 34
	)

	s := MustOpenStorage(t.Name(), OpenOptions{})
	defer s.MustClose()

	metricNameRaw := MarshalMetricNameRaw(nil, accountID, projectID, []prompb.Label{{Name: "__name__", Value: "gauge"}})
	ts := timestampFromTime(time.Now()) - 3600*1000
	var want []MetricRow
	addBatch := func(values ...float64) {
		mrs := make([]MetricRow, len(values))
		for i, v := range values {
			mrs[i] = MetricRow{MetricNameRaw: metricNameRaw, Timestamp: ts, Value: v}
			ts += 1000
		}
		s.AddRows(mrs, 64)
		s.DebugFlush()
		want = append(want, mrs...)
	}

	// Every batch is flushed into a separate part, so stale-only blocks
	// are merged with blocks containing large values on ForceMergePartitions.
	addBatch(-6669038595, 6669038595)
	addBatch(decimal.StaleNaN, decimal.StaleNaN)
	addBatch(-6669038595, decimal.StaleNaN, 0.001)
	addBatch(decimal.StaleNaN)
	addBatch(-6669038595)

	tr := TimeRange{
		MinTimestamp: want[0].Timestamp,
		MaxTimestamp: want[len(want)-1].Timestamp,
	}
	assertValues := func(t *testing.T) {
		t.Helper()

		tfs := NewTagFilters(accountID, projectID)
		if err := tfs.Add(nil, []byte("gauge"), false, false); err != nil {
			t.Fatalf("cannot add tag filter: %s", err)
		}
		var sr Search
		sr.Init(noDeadlineContext, nil, s, []*TagFilters{tfs}, tr, 1e5)
		defer sr.MustClose()

		var b Block
		var got []MetricRow
		for sr.NextMetricBlock(noDeadlineContext) {
			sr.MetricBlockRef.BlockRef.MustReadBlock(&b)
			if err := b.UnmarshalData(); err != nil {
				t.Fatalf("cannot unmarshal block data: %s", err)
			}
			timestamps, values := b.AppendRowsWithTimeRangeFilter(nil, nil, tr)
			for i := range timestamps {
				got = append(got, MetricRow{MetricNameRaw: metricNameRaw, Timestamp: timestamps[i], Value: values[i]})
			}
		}
		if err := sr.Error(); err != nil {
			t.Fatalf("search error: %s", err)
		}

		testSortMetricRows(got)
		testSortMetricRows(want)
		if len(got) != len(want) {
			t.Fatalf("unexpected number of rows; got %d; want %d", len(got), len(want))
		}
		for i := range want {
			if got[i].Timestamp != want[i].Timestamp || math.Float64bits(got[i].Value) != math.Float64bits(want[i].Value) {
				t.Fatalf("unexpected row #%d; got (%d, %v); want (%d, %v)", i, got[i].Timestamp, got[i].Value, want[i].Timestamp, want[i].Value)
			}
		}
	}

	assertValues(t)
	if err := s.ForceMergePartitions(""); err != nil {
		t.Fatalf("ForceMergePartitions() failed unexpectedly: %s", err)
	}
	assertValues(t)
}

func TestSearch_VariousTimeRanges(t *testing.T) {
	defer testRemoveAll(t)

	const numMetrics = 10000
	const accountsCount = 1

	f := func(t *testing.T, tr TimeRange) {
		t.Helper()

		mrs := make([]MetricRow, numMetrics)
		step := (tr.MaxTimestamp - tr.MinTimestamp) / int64(numMetrics)
		for i := range numMetrics {
			name := fmt.Sprintf("metric_%d", i)
			mn := MetricName{MetricGroup: []byte(name)}
			mrs[i].MetricNameRaw = mn.marshalRaw(nil)
			mrs[i].Timestamp = tr.MinTimestamp + int64(i)*step
			mrs[i].Value = float64(i)
		}

		s := MustOpenStorage(t.Name(), OpenOptions{
			FutureRetention: time.Duration(math.MaxInt64),
		})
		defer s.MustClose()
		s.AddRows(mrs, defaultPrecisionBits)
		s.DebugFlush()

		if err := testSearchInternal(s, tr, mrs, accountsCount); err != nil {
			t.Fatalf("search test failed: %v", err)
		}
	}

	testStorageOpOnVariousTimeRanges(t, f)
}

// TestStorageAddFlushSearchDataConcurrently verifies that concurrent goroutines
// can read their own writes.
//
// This test focuses on reading the data. For reading the index see
// TestStorageAddFlushSearchMetricNamesConcurrently in storage_test.go.
func TestStorageAddFlushSearchDataConcurrently(t *testing.T) {
	defer testRemoveAll(t)

	const (
		accountID = 12
		projectID = 34
	)

	s := MustOpenStorage(t.Name(), OpenOptions{})
	defer s.MustClose()

	const numMetrics = 100
	f := func(workerID int, tr TimeRange) error {
		mrs := make([]MetricRow, numMetrics)
		step := (tr.MaxTimestamp - tr.MinTimestamp) / int64(numMetrics)
		for i := range numMetrics {
			name := fmt.Sprintf("metric_%04d_%04d", workerID, i)
			mn := MetricName{
				AccountID:   accountID,
				ProjectID:   projectID,
				MetricGroup: []byte(name),
			}
			mrs[i].MetricNameRaw = mn.marshalRaw(nil)
			mrs[i].Timestamp = tr.MinTimestamp + int64(i)*step
			mrs[i].Value = float64(i)
		}

		s.AddRows(mrs, defaultPrecisionBits)
		s.DebugFlush()

		tfs := NewTagFilters(accountID, projectID)
		re := fmt.Sprintf(`metric_%04d.*`, workerID)
		if err := tfs.Add(nil, []byte(re), false, true); err != nil {
			return fmt.Errorf("tfs.Add(%q) failed unexpectedly: %w", re, err)
		}
		return testAssertSearchResult(s, tr, tfs, mrs)
	}

	const concurrency = 20
	var wg sync.WaitGroup
	errs := make([]error, concurrency)
	for workerID := range concurrency {
		wg.Go(func() {
			for m := time.Month(1); m <= 12; m++ {
				tr := TimeRange{
					MinTimestamp: time.Date(2025, m, 1, 0, 0, 0, 0, time.UTC).UnixMilli(),
					MaxTimestamp: time.Date(2025, m+1, 0, 0, 0, 0, 0, time.UTC).UnixMilli() - 1,
				}
				err := f(workerID, tr)
				if err != nil {
					errs[workerID] = fmt.Errorf("worker %d failed on tr=%v: %w", workerID, &tr, err)
					break
				}
			}
		})
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			t.Errorf("%s", err)
		}
	}
}

func testSearchInternal(s *Storage, tr TimeRange, mrs []MetricRow, accountsCount int) error {
	for i := range 10 {
		// Prepare TagFilters for search.
		tfs := NewTagFilters(uint32(i%accountsCount), 0)
		metricGroupRe := fmt.Sprintf(`metric_\d*%d%d`, i, i)
		if err := tfs.Add(nil, []byte(metricGroupRe), false, true); err != nil {
			return fmt.Errorf("cannot add metricGroupRe=%q: %w", metricGroupRe, err)
		}
		if err := tfs.Add([]byte("job"), []byte("nonexisting-service"), true, false); err != nil {
			return fmt.Errorf("cannot add tag filter %q=%q: %w", "job", "nonexsitsing-service", err)
		}
		if err := tfs.Add([]byte("instance"), []byte(".*"), false, true); err != nil {
			return fmt.Errorf("cannot add tag filter %q=%q: %w", "instance", ".*", err)
		}

		// Build expectedMrs.
		var expectedMrs []MetricRow
		metricGroupRegexp := regexp.MustCompile(fmt.Sprintf("^%s$", metricGroupRe))
		var mn MetricName
		for j := range mrs {
			mr := &mrs[j]
			if mr.Timestamp < tr.MinTimestamp || mr.Timestamp > tr.MaxTimestamp {
				continue
			}
			if err := mn.UnmarshalRaw(mr.MetricNameRaw); err != nil {
				return fmt.Errorf("cannot unmarshal MetricName: %w", err)
			}
			if !metricGroupRegexp.Match(mn.MetricGroup) {
				continue
			}
			expectedMrs = append(expectedMrs, *mr)
		}

		if err := testAssertSearchResult(s, tr, tfs, expectedMrs); err != nil {
			return err
		}
	}
	return nil
}

func testAssertSearchResult(st *Storage, tr TimeRange, tfs *TagFilters, want []MetricRow) error {
	type metricBlock struct {
		MetricName []byte
		Block      *Block
	}

	var s Search
	s.Init(noDeadlineContext, nil, st, []*TagFilters{tfs}, tr, 1e5)
	defer s.MustClose()
	var mbs []metricBlock
	for s.NextMetricBlock(noDeadlineContext) {
		var b Block
		s.MetricBlockRef.BlockRef.MustReadBlock(&b)

		var mb metricBlock
		mb.MetricName = append(mb.MetricName, s.MetricBlockRef.MetricName...)
		mb.Block = &b
		mbs = append(mbs, mb)
	}
	if err := s.Error(); err != nil {
		return fmt.Errorf("search error: %w", err)
	}

	var got []MetricRow
	var mn MetricName
	for _, mb := range mbs {
		rb := newTestRawBlock(mb.Block, tr)
		if err := mn.Unmarshal(mb.MetricName); err != nil {
			return fmt.Errorf("cannot unmarshal MetricName: %w", err)
		}
		metricNameRaw := mn.marshalRaw(nil)
		for i, timestamp := range rb.Timestamps {
			mr := MetricRow{
				MetricNameRaw: metricNameRaw,
				Timestamp:     timestamp,
				Value:         rb.Values[i],
			}
			got = append(got, mr)
		}
	}

	testSortMetricRows(got)
	testSortMetricRows(want)
	if diff := cmp.Diff(want, got, cmpopts.EquateApprox(0, 1e-4)); diff != "" {
		return fmt.Errorf("unexpected rows found (-want, +got):\n%s", diff)
	}

	return nil
}

func testSortMetricRows(mrs []MetricRow) {
	sort.Slice(mrs, func(i, j int) bool {
		a, b := &mrs[i], &mrs[j]
		cmp := bytes.Compare(a.MetricNameRaw, b.MetricNameRaw)
		if cmp < 0 {
			return true
		}
		if cmp > 0 {
			return false
		}
		return a.Timestamp < b.Timestamp
	})
}

func mrsToString(mrs []MetricRow) string {
	var bb bytes.Buffer
	fmt.Fprintf(&bb, "len=%d\n", len(mrs))
	for i := range mrs {
		mr := &mrs[i]
		fmt.Fprintf(&bb, "[%q, Timestamp=%d, Value=%f]\n", mr.MetricNameRaw, mr.Timestamp, mr.Value)
	}
	return bb.String()
}
