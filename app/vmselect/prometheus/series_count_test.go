package prometheus

import (
	"context"
	"errors"
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmstorage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/querytracer"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/vmselectapi"
)

type seriesCountAPI struct {
	vmselectapi.API
	searches []*storage.SearchQuery
	err      error
}

func (a *seriesCountAPI) SeriesCount(context.Context, *querytracer.Tracer, uint32, uint32) (uint64, error) {
	return 42, nil
}

func (a *seriesCountAPI) SearchMetricNames(_ context.Context, _ *querytracer.Tracer, sq *storage.SearchQuery) ([]string, error) {
	a.searches = append(a.searches, sq)
	names := []string{"a", "b"}
	return names[:min(len(names), sq.MaxMetrics)], a.err
}

func TestSeriesCountHandler(t *testing.T) {
	oldLimit := *maxSeriesLimit
	defer func() { *maxSeriesLimit = oldLimit }()
	*maxSeriesLimit = 3
	old := vmstorage.VMSelectAPI
	defer func() { vmstorage.VMSelectAPI = old }()
	api := &seriesCountAPI{}
	vmstorage.VMSelectAPI = api
	f := func(args string, want string, groups int) {
		t.Helper()
		api.searches = nil
		r := httptest.NewRequest("GET", "/api/v1/series/count?"+args, nil)
		w := httptest.NewRecorder()
		err := SeriesCountHandler(time.Now(), w, r)
		if (err != nil) != (want == "") || w.Body.String() != want {
			t.Fatalf("args=%q: got %q, err=%v; want %q", args, w.Body, err, want)
		}
		if groups == 0 {
			if len(api.searches) != 0 {
				t.Fatal("unexpected search")
			}
			return
		}
		if len(api.searches) != 1 {
			t.Fatalf("got %d searches; want 1", len(api.searches))
		}
		sq := api.searches[0]
		if len(sq.TagFilterss) != groups {
			t.Fatalf("unexpected search: %+v", sq)
		}
	}
	f("extra_label=", SeriesCountResponse(42), 0)
	f("limit=1", SeriesCountResponse(42), 0)
	f("match[]=a&match=a&match[]=b&extra_label=job=x&start=1700000000&end=1700000010&limit=1", SeriesCountResponse(2), 3)
	sq := api.searches[0]
	if sq.MinTimestamp != 1700000000000 || sq.MaxTimestamp != 1700000010000 {
		t.Fatalf("unexpected range: %s", sq)
	}
	for _, tfs := range sq.TagFilterss {
		if len(tfs) != 2 {
			t.Fatalf("missing extra filter: %v", tfs)
		}
	}
	f("extra_filters=up", SeriesCountResponse(2), 1)
	f("extra_filters[]=up&start=1700000000&end=1700000010", SeriesCountResponse(2), 1)
	if api.searches[0].MinTimestamp != sq.MinTimestamp || api.searches[0].MaxTimestamp != sq.MaxTimestamp {
		t.Fatalf("unexpected extra_filters[] range: %s", api.searches[0])
	}
	f("match[]=up&start=bad", "", 0)
	f("end=1700000010", SeriesCountResponse(42), 0)
	f("start=bad", SeriesCountResponse(42), 0)
	f("match[]=%7B", "", 0)
	checkLimit := func(limit, wantMaxMetrics int, want string) {
		t.Helper()
		*maxSeriesLimit = limit
		f("match[]=up&limit=1", want, 1)
		if got := api.searches[0].MaxMetrics; got != wantMaxMetrics {
			t.Fatalf("-search.maxSeries=%d: got MaxMetrics=%d; want %d", limit, got, wantMaxMetrics)
		}
	}
	checkLimit(3, 4, SeriesCountResponse(2))
	checkLimit(2, 3, SeriesCountResponse(2))
	checkLimit(1, 2, "")

	// The extra metric must fit both a native int and the uint32 wire field.
	upper := int(min(int64(math.MaxInt), int64(math.MaxUint32)))
	checkLimit(upper-1, upper, SeriesCountResponse(2))
	checkLimit(upper, upper, SeriesCountResponse(2))
	if upper < math.MaxInt {
		checkLimit(upper+1, upper+1, SeriesCountResponse(2))
		checkLimit(math.MaxInt, math.MaxInt, SeriesCountResponse(2))
	}

	for _, limit := range []int{0, -1} {
		*maxSeriesLimit = limit
		f("match[]=up", SeriesCountResponse(2), 1)
	}
	*maxSeriesLimit = oldLimit
	api.err = errors.New("too many series")
	f("match[]=up", "", 1)
}
