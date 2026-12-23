package tests

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/apptest"
)

type testIndexCleanupOpts struct {
	startSUT            func(pastRetentionDays, futureRetentionDays int) apptest.PrometheusWriteQuerier
	stopSUT             func()
	activeIndexCleanups func(t *testing.T, sut any) int
}

func TestSingleIndexCleanup(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()

	opts := testIndexCleanupOpts{
		startSUT: func(pastRetentionDays, futureRetentionDays int) apptest.PrometheusWriteQuerier {
			return tc.MustStartVmsingle("vmsingle", []string{
				"-storageDataPath=" + filepath.Join(tc.Dir(), "vmsingle"),
				fmt.Sprintf("-retentionPeriod=%dd", pastRetentionDays),
				fmt.Sprintf("-futureRetention=%dd", futureRetentionDays),
			})
		},
		stopSUT: func() {
			tc.StopApp("vmsingle")
		},
		activeIndexCleanups: func(t *testing.T, sut any) int {
			t.Helper()
			vmsingle := sut.(*apptest.Vmsingle)
			return vmsingle.GetIntMetric(t, "vm_active_index_cleanups")
		},
	}

	testIndexCleanup(tc, opts)
}

func TestClusterIndexCleanup(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()

	opts := testIndexCleanupOpts{
		startSUT: func(pastRetentionDays, futureRetentionDays int) apptest.PrometheusWriteQuerier {
			vmstorage := tc.MustStartVmstorage("vmstorage", []string{
				"-storageDataPath=" + filepath.Join(tc.Dir(), "vmstorage"),
				fmt.Sprintf("-retentionPeriod=%dd", pastRetentionDays),
				fmt.Sprintf("-futureRetention=%dd", futureRetentionDays),
			})
			vmstorages := []*apptest.Vmstorage{vmstorage}
			vminsert := tc.MustStartVminsert("vminsert", []string{
				"-storageNode=" + vmstorage.VminsertAddr(),
			})
			vmselect := tc.MustStartVmselect("vmselect", []string{
				"-storageNode=" + vmstorage.VmselectAddr(),
			})
			apptest.EnsureBlockingIngestion(tc.T(), vminsert, vmstorages)
			return &apptest.Vmcluster{
				Vminsert:   vminsert,
				Vmselect:   vmselect,
				Vmstorages: vmstorages,
			}
		},
		stopSUT: func() {
			tc.StopApp("vminsert")
			tc.StopApp("vmselect")
			tc.StopApp("vmstorage")
		},
		activeIndexCleanups: func(t *testing.T, sut any) int {
			t.Helper()
			vmcluster := sut.(*apptest.Vmcluster)
			return vmcluster.Vmstorages[0].GetIntMetric(t, "vm_active_index_cleanups")
		},
	}

	testIndexCleanup(tc, opts)
}

func indexCleanupTestData(prefix string, start, end int64) ([]string, []map[string]string) {
	const (
		msecsPerDay = 24 * 3600 * 1000
		numSamples  = 100
		stepMilli   = msecsPerDay / numSamples
	)

	minDate := start / msecsPerDay
	maxDate := end / msecsPerDay
	numDays := maxDate - minDate + 1
	samples := make([]string, 0, numSamples*numDays)
	wantSeries := make([]map[string]string, 0, numDays)

	for date := minDate; date <= maxDate; date++ {
		t := time.UnixMilli(date * msecsPerDay)
		metricName := fmt.Sprintf("%s_%04d_%02d_%02d", prefix, t.Year(), t.Month(), t.Day())
		wantSeries = append(wantSeries, map[string]string{"__name__": metricName})
		for i := range numSamples {
			value := i
			timestamp := t.UnixMilli() + int64(i*stepMilli)
			sample := fmt.Sprintf(`%s %d %d`, metricName, value, timestamp)
			samples = append(samples, sample)
		}
	}
	return samples, wantSeries
}

func testIndexCleanup(tc *apptest.TestCase, opts testIndexCleanupOpts) {
	t := tc.T()

	const (
		pastRetentionDays   = 5
		futureRetentionDays = 5
	)

	now := time.Now().UTC()

	const (
		pastDays    = pastRetentionDays + 20
		pastMetrics = pastDays
	)
	pastStart := now.Add(-pastDays * 24 * time.Hour).UnixMilli()
	pastEnd := now.UnixMilli()
	pastSamples, pastSeries := indexCleanupTestData("past", pastStart, pastEnd)

	const (
		futureDays    = futureRetentionDays + 20
		futureMetrics = futureDays
	)
	futureStart := now.UnixMilli()
	futureEnd := now.Add(futureDays * 24 * time.Hour).UnixMilli()
	futureSamples, futureSeries := indexCleanupTestData("future", futureStart, futureEnd)

	forceIndexCleanupBlocking := func(sut apptest.PrometheusWriteQuerier) {
		t.Helper()
		sut.ForceIndexCleanup(t)
		tc.Assert(&apptest.AssertOptions{
			Msg: "unexpected vm_active_index_cleanups metric value",
			Got: func() any {
				return opts.activeIndexCleanups(t, sut)
			},
			Want:    0,
			FailNow: true,
		})
	}

	sut := opts.startSUT(pastRetentionDays, futureRetentionDays)
	sut.PrometheusAPIV1ImportPrometheus(t, pastSamples, apptest.QueryOpts{})
	sut.PrometheusAPIV1ImportPrometheus(t, futureSamples, apptest.QueryOpts{})
	sut.ForceFlush(t)
	opts.stopSUT()

	sut = opts.startSUT(pastRetentionDays, futureRetentionDays)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "past.*", "", pastStart, futureEnd, pastSeries[20:])
	apptest.AssertSeries(tc, sut, "future.*", "", pastStart, futureEnd, futureSeries[:futureRetentionDays+1])
	opts.stopSUT()

	sut = opts.startSUT(pastRetentionDays-1, futureRetentionDays-1)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "past.*", "", pastStart, futureEnd, pastSeries[20+1:])
	apptest.AssertSeries(tc, sut, "future.*", "", pastStart, futureEnd, futureSeries[:futureRetentionDays])
	opts.stopSUT()

	sut = opts.startSUT(pastRetentionDays-2, futureRetentionDays-2)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "past.*", "", pastStart, futureEnd, pastSeries[20+2:])
	apptest.AssertSeries(tc, sut, "future.*", "", pastStart, futureEnd, futureSeries[:futureRetentionDays-1])
	opts.stopSUT()

	sut = opts.startSUT(pastRetentionDays-3, futureRetentionDays-3)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "past.*", "", pastStart, futureEnd, pastSeries[20+3:])
	apptest.AssertSeries(tc, sut, "future.*", "", pastStart, futureEnd, futureSeries[:futureRetentionDays-2])
	opts.stopSUT()

	// Future retention is still futureRetentionDays-3 because it cannot be
	// smaller than 2 days.
	sut = opts.startSUT(pastRetentionDays-4, futureRetentionDays-3)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "past.*", "", pastStart, futureEnd, pastSeries[20+4:])
	apptest.AssertSeries(tc, sut, "future.*", "", pastStart, futureEnd, futureSeries[:futureRetentionDays-2])
	opts.stopSUT()
}
