package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/apptest"
)

type testLegacyIndexCleanupOpts struct {
	storageDataPath     string
	startSUT            func(retentionDays int) apptest.PrometheusWriteQuerier
	stopSUT             func()
	startLegacySUT      func(retentionDays int) apptest.PrometheusWriteQuerier
	stopLegacySUT       func()
	activeIndexCleanups func(t *testing.T, sut any) int
}

func TestLegacySingleIndexCleanup(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()

	storageDataPath := filepath.Join(tc.Dir(), "vmsingle")

	opts := testLegacyIndexCleanupOpts{
		storageDataPath: storageDataPath,
		startSUT: func(retentionDays int) apptest.PrometheusWriteQuerier {
			return tc.MustStartVmsingle("vmsingle", []string{
				"-storageDataPath=" + storageDataPath,
				fmt.Sprintf("-retentionPeriod=%dd", retentionDays),
			})
		},
		stopSUT: func() {
			tc.StopApp("vmsingle")
		},
		startLegacySUT: func(retentionDays int) apptest.PrometheusWriteQuerier {
			return tc.MustStartVmsingle_v1_132_0("vmsingle-legacy", []string{
				"-storageDataPath=" + storageDataPath,
				fmt.Sprintf("-retentionPeriod=%dd", retentionDays),
			})
		},
		stopLegacySUT: func() {
			tc.StopApp("vmsingle-legacy")
		},
		activeIndexCleanups: func(t *testing.T, sut any) int {
			t.Helper()
			vmsingle := sut.(*apptest.Vmsingle)
			return vmsingle.GetIntMetric(t, "vm_active_index_cleanups")
		},
	}

	testLegacyIndexCleanup(tc, opts)
}

func TestLegacyClusterIndexCleanup(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()

	storageDataPath := filepath.Join(tc.Dir(), "vmstorage")

	opts := testLegacyIndexCleanupOpts{
		storageDataPath: storageDataPath,
		startSUT: func(retentionDays int) apptest.PrometheusWriteQuerier {
			vmstorage := tc.MustStartVmstorage("vmstorage", []string{
				"-storageDataPath=" + storageDataPath,
				fmt.Sprintf("-retentionPeriod=%dd", retentionDays),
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
		startLegacySUT: func(retentionDays int) apptest.PrometheusWriteQuerier {
			vmstorage := tc.MustStartVmstorage("vmstorage-legacy", []string{
				"-storageDataPath=" + storageDataPath,
				fmt.Sprintf("-retentionPeriod=%dd", retentionDays),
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
		stopLegacySUT: func() {
			tc.StopApp("vminsert")
			tc.StopApp("vmselect")
			tc.StopApp("vmstorage-legacy")
		},
		activeIndexCleanups: func(t *testing.T, sut any) int {
			t.Helper()
			vmcluster := sut.(*apptest.Vmcluster)
			return vmcluster.Vmstorages[0].GetIntMetric(t, "vm_active_index_cleanups")
		},
	}

	testLegacyIndexCleanup(tc, opts)
}

func testLegacyIndexCleanup(tc *apptest.TestCase, opts testLegacyIndexCleanupOpts) {
	t := tc.T()

	const retentionDays = 1 + 1 + 7 + 30 + 60

	now := time.Now().UTC()
	start := now.Add(-retentionDays * 24 * time.Hour).UnixMilli()
	end := now.UnixMilli()
	prevSamples, prevSeries := indexCleanupTestData("prev", start, end)
	currSamples, currSeries := indexCleanupTestData("curr", start, end)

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

	sut := opts.startLegacySUT(retentionDays)
	sut.PrometheusAPIV1ImportPrometheus(t, prevSamples, apptest.QueryOpts{})
	sut.ForceFlush(t)
	opts.stopLegacySUT()

	rotateLegacyIndexDBs(t, opts.storageDataPath)

	sut = opts.startLegacySUT(retentionDays)
	sut.PrometheusAPIV1ImportPrometheus(t, currSamples, apptest.QueryOpts{})
	sut.ForceFlush(t)
	opts.stopLegacySUT()

	sut = opts.startSUT(retentionDays)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "prev.*", "", start, end, prevSeries)
	apptest.AssertSeries(tc, sut, "curr.*", "", start, end, currSeries)
	opts.stopSUT()

	sut = opts.startSUT(retentionDays - 60)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "prev.*", "", start, end, prevSeries[60:])
	apptest.AssertSeries(tc, sut, "curr.*", "", start, end, currSeries[60:])
	opts.stopSUT()

	sut = opts.startSUT(retentionDays - 60 - 30)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "prev.*", "", start, end, prevSeries[60+30:])
	apptest.AssertSeries(tc, sut, "curr.*", "", start, end, currSeries[60+30:])
	opts.stopSUT()

	sut = opts.startSUT(retentionDays - 60 - 30 - 7)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "prev.*", "", start, end, prevSeries[60+30+7:])
	apptest.AssertSeries(tc, sut, "curr.*", "", start, end, currSeries[60+30+7:])
	opts.stopSUT()

	sut = opts.startSUT(retentionDays - 60 - 30 - 7 - 1)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "prev.*", "", start, end, prevSeries[60+30+7+1:])
	apptest.AssertSeries(tc, sut, "curr.*", "", start, end, currSeries[60+30+7+1:])
	opts.stopSUT()

	// Restore retention period to the original one.
	sut = opts.startSUT(retentionDays)
	forceIndexCleanupBlocking(sut)
	apptest.AssertSeries(tc, sut, "prev.*", "", start, end, prevSeries[60+30+7+1:])
	apptest.AssertSeries(tc, sut, "curr.*", "", start, end, currSeries[60+30+7+1:])
	opts.stopSUT()

}

func rotateLegacyIndexDBs(t *testing.T, storageDataPath string) {
	legacyIndexDBPath := filepath.Join(storageDataPath, "indexdb")
	des, err := os.ReadDir(legacyIndexDBPath)
	if err != nil {
		t.Fatalf("could not read legacy indexdb dir %q: %s", legacyIndexDBPath, err)
	}

	nameRE := regexp.MustCompile("^[0-9A-F]{16}$")
	var idbNames []string
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		idbName := de.Name()
		if !nameRE.MatchString(idbName) {
			continue
		}
		idbNames = append(idbNames, idbName)
	}
	slices.Sort(idbNames)
	if got, want := len(idbNames), 3; got != want {
		t.Fatalf("unexpected number of legacy indexDBs: got %d, want %d (%v)", got, want, idbNames)
	}

	idbPrevPath := filepath.Join(legacyIndexDBPath, idbNames[0])
	if err := os.RemoveAll(idbPrevPath); err != nil {
		t.Fatalf("could not remove prev indexDB at %q: %s", idbPrevPath, err)
	}
}
