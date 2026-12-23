//go:build synctest

package storage

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestLegacyStorageIndexCleanup(t *testing.T) {
	defer testRemoveAll(t)

	genMetricRows := func(nowMilli, numDays int64, prefix string) ([]MetricRow, []string) {
		mrs := make([]MetricRow, numDays)
		mns := make([]string, numDays)
		for day := range numDays {
			timestamp := nowMilli - day*msecPerDay + 60*1000
			date := time.UnixMilli(timestamp).UTC()

			name := fmt.Sprintf("%s_%04d_%02d_%02d", prefix, date.Year(), date.Month(), date.Day())
			mn := MetricName{
				MetricGroup: []byte(name),
			}
			mr := &mrs[day]
			mr.MetricNameRaw = mn.marshalRaw(nil)
			mr.Value = float64(day)
			mr.Timestamp = timestamp

			mn.sortTags()
			mns[numDays-1-day] = string(mn.Marshal(nil))
		}
		return mrs, mns
	}

	assertMetricNames := func(s *Storage, re string, tr TimeRange, want []string) error {
		tfs := NewTagFilters()
		if err := tfs.Add(nil, []byte(re), false, true); err != nil {
			return fmt.Errorf("TagFilters.Add() failed unexpectedly: %w", err)
		}
		tfss := []*TagFilters{tfs}
		got, err := s.SearchMetricNames(noDeadlineContext, nil, tfss, tr, 1e9)
		if err != nil {
			return fmt.Errorf("SearchMetricNames() failed unexpectedly: %w", err)
		}
		slices.Sort(got)
		wantCopy := slices.Clone(want)
		slices.Sort(wantCopy)
		if diff := cmp.Diff(wantCopy, got); diff != "" {
			return fmt.Errorf("[%v] unexpected metric names (-want, +got):\n%s", time.Now().UTC(), diff)
		}
		return nil
	}

	openStorage := func(retentionDays int) *Storage {
		return MustOpenStorage(t.Name(), OpenOptions{
			Retention: time.Duration(retentionDays) * 24 * time.Hour,
		})
	}

	synctest.Test(t, func(t *testing.T) {
		const retentionDays = 60
		nowMilli := time.Now().UnixMilli()
		const pastDays = retentionDays + 20
		mrsPrev, mnsPrev := genMetricRows(nowMilli, pastDays, "prev")
		mnsPrev = mnsPrev[19:]
		mrsCurr, mnsCurr := genMetricRows(nowMilli, pastDays, "curr")
		mnsCurr = mnsCurr[19:]

		s := openStorage(retentionDays)

		s.AddRows(mrsPrev, 64)
		time.Sleep(time.Second)

		s = mustConvertToLegacy(s)
		time.Sleep(time.Second)

		s.AddRows(mrsCurr, 64)
		time.Sleep(time.Second)

		s = mustConvertToLegacy(s)
		time.Sleep(time.Second)

		s.DebugFlush()

		tr := TimeRange{
			MinTimestamp: nowMilli - pastDays*msecPerDay,
			MaxTimestamp: nowMilli,
		}

		for d := range retentionDays {
			if err := assertMetricNames(s, "prev.*", tr, mnsPrev[d:]); err != nil {
				s.MustClose()
				t.Fatalf("%s", err)
			}
			if err := assertMetricNames(s, "curr.*", tr, mnsCurr[d:]); err != nil {
				s.MustClose()
				t.Fatalf("%s", err)
			}

			// Advance time to the next day.
			// Restart storage during the advancing time. Otherwise the test
			// will take too long because the Storage will need to execute
			// all of its background tasks many times during a single day.
			s.MustClose()
			today := time.Now().UTC()
			nextDay := time.Date(today.Year(), today.Month(), today.Day()+1, 0, 0, 0, 0, time.UTC)
			time.Sleep(nextDay.Sub(today))
			s = openStorage(retentionDays)
			// Trigger index cleaner manually, because Storage does not
			// trigger it at the startup time.
			forceIndexCleanupBlocking(t, s)
			// Wait for a few minutes to let storage remove a partition that
			// is outside the retention period.
			time.Sleep(2 * time.Minute)
		}

		s.MustClose()
	})
}
