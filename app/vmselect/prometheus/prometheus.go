package prometheus

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/VictoriaMetrics/metrics"
	"github.com/VictoriaMetrics/metricsql"
	"github.com/valyala/fastjson/fastfloat"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmselect/netstorage"
	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmselect/promql"
	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmselect/querystats"
	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmselect/searchutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/auth"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bufferedwriter"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/flagutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/httpserver"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/httputil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/netutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/querytracer"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage/metricsmetadata"
)

var (
	latencyOffset = flag.Duration("search.latencyOffset", time.Second*30, "The time when data points become visible in query results after the collection. "+
		"It can be overridden on per-query basis via latency_offset arg. "+
		"Too small value can result in incomplete last points for query results")
	maxLookback = flag.Duration("search.maxLookback", 0, "Synonym to -query.lookback-delta from Prometheus. "+
		"The value is dynamically detected from interval between time series datapoints if not set. It can be overridden on per-query basis via max_lookback or lookback_delta arg. "+
		"See also '-search.maxStalenessInterval' flag, which has the same meaning due to historical reasons")
	maxStalenessInterval = flag.Duration("search.maxStalenessInterval", 0, "The maximum interval for staleness calculations. "+
		"By default, it is automatically calculated from the median interval between samples. This flag could be useful for tuning "+
		"Prometheus data model closer to Influx-style data model. See https://prometheus.io/docs/prometheus/latest/querying/basics/#staleness for details. "+
		"See also '-search.setLookbackToStep' flag")
	setLookbackToStep = flag.Bool("search.setLookbackToStep", false, "Whether to fix lookback interval to 'step' query arg value. "+
		"If set to true, the query model becomes closer to InfluxDB data model. If set to true, then -search.maxLookback and -search.maxStalenessInterval are ignored")
	maxStepForPointsAdjustment = flag.Duration("search.maxStepForPointsAdjustment", time.Minute, "The maximum step when /api/v1/query_range handler adjusts "+
		"points with timestamps closer than -search.latencyOffset to the current time. The adjustment is needed because such points may contain incomplete data")
	selectNodes = flagutil.NewArrayString("selectNode", "A list of vmselect node addresses to propagate the '/internal/resetRollupResultCache?propagate=1' call. "+
		"If either this flag or the 'propagate=1' query parameter is missing, the cache must be purged on each vmselect instance individually."+
		"Comma-separated addresses of vmselect nodes; usage: -selectNode=vmselect-host1,...,vmselect-hostN")
	resetCacheAuthKey = flagutil.NewPassword("search.resetCacheAuthKey", "Optional authKey for resetting rollup cache via /internal/resetRollupResultCache call. It could be passed via authKey query arg. It overrides -httpAuth.*. It'll be used when reset request is propagate to other -selectNode.")

	maxUniqueTimeseries = flag.Int("search.maxUniqueTimeseries", 0, "The maximum number of unique time series the storage can return for a request to the /api/v1/query or /api/v1/query_range API. "+
		"In cluster version the limit applies to each vmstorage node separately. The effective limitation will be capped by the explicitly set corresponding value `-search.maxUniqueTimeseries` on vmstorage or vmsingle side. This option allows limiting memory usage")
	maxFederateSeries = flag.Int("search.maxFederateSeries", 1e6, "The maximum number of unique time series the storage can return for a request to the /federate API. "+
		"In cluster version the limit applies to each vmstorage node separately. The effective limitation will be capped by the explicitly set corresponding value `-search.maxUniqueTimeseries` on vmstorage or vmsingle side. This option allows limiting memory usage")
	maxExportSeries = flag.Int("search.maxExportSeries", 10e6, "The maximum number of unique time series the storage can return for a request to the /api/v1/export* APIs. "+
		"In cluster version the limit applies to each vmstorage node separately. The effective limitation will be capped by the explicitly set corresponding value `-search.maxUniqueTimeseries` on vmstorage or vmsingle side. This option allows limiting memory usage")
	maxTSDBStatusSeries = flag.Int("search.maxTSDBStatusSeries", 10e6, "The maximum number of unique time series the storage can process when applying filters to a request to the /api/v1/status/tsdb API. "+
		"In cluster version the limit applies to each vmstorage node separately. This option allows limiting memory usage")
	maxSeriesLimit = flag.Int("search.maxSeries", 30e3, "The maximum number of unique time series the storage can return for a request to the /api/v1/series API. "+
		"In cluster version the limit applies to each vmstorage node separately. This option allows limiting memory usage")
	maxDeleteSeries = flag.Int("search.maxDeleteSeries", 1e6, "The maximum number of unique time series the storage can delete for a request to the /api/v1/admin/tsdb/delete_series API. "+
		"In cluster version the limit applies to each vmstorage node separately. This option allows limiting memory usage")
	maxTSDBStatusTopNSeries = flag.Int("search.maxTSDBStatusTopNSeries", 1000, "The maximum value of 'topN' argument that can be passed to /api/v1/status/tsdb API. This option allows limiting memory usage. See https://docs.victoriametrics.com/victoriametrics/single-server-victoriametrics/#tsdb-stats")
	maxLabelsAPISeries      = flag.Int("search.maxLabelsAPISeries", 1e6, "The maximum number of unique time series the storage can scan when a request to the /api/v1/labels or /api/v1/label/<labelName>/values API requires a series lookup. "+
		"In cluster version the limit applies to each vmstorage node separately. This option allows limiting memory usage and CPU usage. See also -search.maxLabelsAPIDuration, "+
		"-search.maxTagKeys, -search.maxTagValues and -search.ignoreExtraFiltersAtLabelsAPI")
	maxPointsPerTimeseries = flag.Int("search.maxPointsPerTimeseries", 30e3, "The maximum points per a single timeseries returned from /api/v1/query_range. "+
		"This option doesn't limit the number of scanned raw samples in the database. The main purpose of this option is to limit the number of per-series points "+
		"returned to graphing UI such as VMUI or Grafana. There is no sense in setting this limit to values bigger than the horizontal resolution of the graph. "+
		"See also -search.maxResponseSeries")
	ignoreExtraFiltersAtLabelsAPI = flag.Bool("search.ignoreExtraFiltersAtLabelsAPI", false, "Whether to ignore match[], extra_filters and extra_label query args at "+
		"/api/v1/labels and /api/v1/label/.../values . This may be useful for decreasing load on VictoriaMetrics when extra filters "+
		"match too many time series. The downside is that superfluous labels or series could be returned, which do not match the extra filters. "+
		"Filters on vm_account_id and vm_project_id labels are always applied, since they restrict access to tenants. "+
		"See also -search.maxLabelsAPISeries and -search.maxLabelsAPIDuration")
)

// Default step used if not set.
const defaultStep = 5 * 60 * 1000

// ExpandWithExprs handles the request to /expand-with-exprs
func ExpandWithExprs(w http.ResponseWriter, r *http.Request) {
	query := r.FormValue("query")
	format := r.FormValue("format")
	maxLen := searchutil.GetMaxQueryLen()
	if len(query) > maxLen {
		err := httpserver.InvalidParamError(fmt.Errorf("too long query; got %d bytes; mustn't exceed `-search.maxQueryLen=%d` bytes", len(query), maxLen))
		httpserver.LogHTTPError(r, err.Error())
		httpserver.SendPrometheusError(w, r, err)
		return
	}
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	if format == "json" {
		w.Header().Set("Content-Type", "application/json")
		httpserver.EnableCORS(w, r)
		WriteExpandWithExprsJSONResponse(bw, query)
	} else {
		WriteExpandWithExprsResponse(bw, query)
	}
	_ = bw.Flush()
}

// PrettifyQuery handles the request /prettify-query
func PrettifyQuery(w http.ResponseWriter, r *http.Request) {
	query := r.FormValue("query")
	maxLen := searchutil.GetMaxQueryLen()
	if len(query) > maxLen {
		err := httpserver.InvalidParamError(fmt.Errorf("too long query; got %d bytes; mustn't exceed `-search.maxQueryLen=%d` bytes", len(query), maxLen))
		httpserver.LogHTTPError(r, err.Error())
		httpserver.SendPrometheusError(w, r, err)
		return
	}
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	w.Header().Set("Content-Type", "application/json")
	httpserver.EnableCORS(w, r)

	prettyQuery, err := metricsql.Prettify(query)
	if err != nil {
		fmt.Fprintf(bw, `{"status": "error", "msg": %q}`, err)
	} else {
		fmt.Fprintf(bw, `{"status": "success", "query": %q}`, prettyQuery)
	}
	_ = bw.Flush()
}

const (
	federateEscapeSchemeUnderscore = "underscore"
	federateEscapeSchemeUTF8       = "utf-8"
)

// FederateHandler implements /federate . See https://prometheus.io/docs/prometheus/latest/federation/
func FederateHandler(startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer federateDuration.UpdateDuration(startTime)

	cp, err := getCommonParams(r, startTime, true)
	if err != nil {
		return err
	}
	ctx, cancel := searchutil.GetContextForQuery(r, startTime)
	defer cancel()

	lookbackDelta, err := getMaxLookback(r)
	if err != nil {
		return err
	}
	if lookbackDelta <= 0 {
		lookbackDelta = defaultStep
	}
	if cp.IsDefaultTimeRange() {
		cp.start = cp.end - lookbackDelta
	}
	sq, err := getSearchQuery(ctx, nil, at, cp, *maxFederateSeries)
	if err != nil {
		return fmt.Errorf("cannot obtain search query: %w", err)
	}
	denyPartialResponse := httputil.GetDenyPartialResponse(r)
	rss, isPartial, err := netstorage.ProcessSearchQuery(ctx, nil, denyPartialResponse, sq)
	if err != nil {
		return fmt.Errorf("cannot fetch data for %q: %w", sq, err)
	}
	if isPartial {
		rss.Cancel()
		return fmt.Errorf("cannot export federated metrics, because some of vmstorage nodes are unavailable")
	}

	// add best-effort format negotiation
	// modern version of Prometheus always set allow-utf-8 in order to properly parse utf-8 names and labels
	// prometheus below v3 uses underscore escaping by default and it's the most common standard
	var escapeScheme string
	accept := r.Header.Get("Accept")
	if len(accept) > 0 && strings.Contains(accept, "allow-utf-8") {
		escapeScheme = federateEscapeSchemeUTF8
	}
	// try fallback to legacy underscore escaping if needed for Prometheus only,
	// it's not widely used after Prometheus v3.0 release
	// most of the Prometheus scrapers already use allow-utf-8 header
	isPrometheus := strings.HasPrefix(r.UserAgent(), "Prometheus")
	if len(escapeScheme) == 0 && isPrometheus {
		escapeScheme = federateEscapeSchemeUnderscore
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	sw := newScalableWriter(bw)
	err = rss.RunParallel(ctx, nil, func(rs *netstorage.Result, workerID uint) error {
		if err := bw.Error(); err != nil {
			return err
		}
		bb := sw.getBuffer(workerID)
		WriteFederate(bb, rs, escapeScheme)
		return sw.maybeFlushBuffer(bb)
	})
	if err == nil {
		err = sw.flush()
	}
	if err != nil && !netutil.IsTrivialNetworkError(err) {
		return fmt.Errorf("error during sending data to remote client: %w", err)
	}
	return nil
}

var federateDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/federate"}`)

// ExportCSVHandler exports data in CSV format from /api/v1/export/csv
func ExportCSVHandler(startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer exportCSVDuration.UpdateDuration(startTime)

	cp, err := getExportParams(r, startTime)
	if err != nil {
		return err
	}
	ctx, cancel := searchutil.GetContextForExport(r, startTime)
	defer cancel()

	format := r.FormValue("format")
	if len(format) == 0 {
		return fmt.Errorf("missing `format` arg; see https://docs.victoriametrics.com/victoriametrics/single-server-victoriametrics/#how-to-export-csv-data")
	}
	fieldNames := strings.Split(format, ",")
	reduceMemUsage := httputil.GetBool(r, "reduce_mem_usage")

	sq, err := getSearchQuery(ctx, nil, at, cp, *maxExportSeries)
	if err != nil {
		return fmt.Errorf("cannot obtain search query: %w", err)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteExportCSVHeader(bw, fieldNames)
	sw := newScalableWriter(bw)
	writeCSVLine := func(xb *exportBlock, workerID uint) error {
		if len(xb.timestamps) == 0 {
			return nil
		}
		bb := sw.getBuffer(workerID)
		WriteExportCSVLine(bb, xb, fieldNames)
		return sw.maybeFlushBuffer(bb)
	}
	doneCh := make(chan error, 1)
	if !reduceMemUsage {
		// Unconditionally deny partial response for the exported data,
		// since users usually expect that the exported data is full.
		denyPartialResponse := true
		rss, _, err := netstorage.ProcessSearchQuery(ctx, nil, denyPartialResponse, sq)
		if err != nil {
			return fmt.Errorf("cannot fetch data for %q: %w", sq, err)
		}
		go func() {
			err := rss.RunParallel(ctx, nil, func(rs *netstorage.Result, workerID uint) error {
				if err := bw.Error(); err != nil {
					return err
				}
				xb := exportBlockPool.Get().(*exportBlock)
				xb.mn = &rs.MetricName
				xb.timestamps = rs.Timestamps
				xb.values = rs.Values
				if err := writeCSVLine(xb, workerID); err != nil {
					return err
				}
				// Do not use xb.reset() here
				// and manually reset fields for performance reasons.
				xb.mn = nil
				xb.timestamps = nil
				xb.values = nil
				exportBlockPool.Put(xb)
				return nil
			})
			doneCh <- err
		}()
	} else {
		go func() {
			err := netstorage.ExportBlocks(ctx, nil, sq, func(mn *storage.MetricName, b *storage.Block, tr storage.TimeRange, workerID uint) error {
				if err := bw.Error(); err != nil {
					return err
				}
				if err := b.UnmarshalData(); err != nil {
					return fmt.Errorf("cannot unmarshal block during export: %w", err)
				}
				xb := exportBlockPool.Get().(*exportBlock)
				xb.mn = mn
				xb.timestamps, xb.values = b.AppendRowsWithTimeRangeFilter(xb.timestamps[:0], xb.values[:0], tr)
				if err := writeCSVLine(xb, workerID); err != nil {
					return err
				}
				xb.reset()
				exportBlockPool.Put(xb)
				return nil
			})
			doneCh <- err
		}()
	}
	err = <-doneCh
	if err == nil {
		err = sw.flush()
	}
	if err != nil && !netutil.IsTrivialNetworkError(err) {
		return fmt.Errorf("error during sending the exported csv data to remote client: %w", err)
	}
	return nil
}

var exportCSVDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/export/csv"}`)

// ExportNativeHandler exports data in native format from /api/v1/export/native.
func ExportNativeHandler(startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer exportNativeDuration.UpdateDuration(startTime)

	cp, err := getExportParams(r, startTime)
	if err != nil {
		return err
	}
	ctx, cancel := searchutil.GetContextForExport(r, startTime)
	defer cancel()

	sq, err := getSearchQuery(ctx, nil, at, cp, *maxExportSeries)
	if err != nil {
		return fmt.Errorf("cannot obtain search query: %w", err)
	}
	w.Header().Set("Content-Type", "VictoriaMetrics/native")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	sw := newScalableWriter(bw)

	// Marshal tr
	trBuf := make([]byte, 0, 16)
	trBuf = encoding.MarshalInt64(trBuf, cp.start)
	trBuf = encoding.MarshalInt64(trBuf, cp.end)
	_, _ = bw.Write(trBuf)

	// Marshal native blocks.
	err = netstorage.ExportBlocks(ctx, nil, sq, func(mn *storage.MetricName, b *storage.Block, _ storage.TimeRange, workerID uint) error {
		if err := bw.Error(); err != nil {
			return err
		}
		bb := sw.getBuffer(workerID)
		dst := bb.B
		tmpBuf := bbPool.Get()
		tmp := tmpBuf.B

		// Marshal mn
		tmp = mn.MarshalNoAccountIDProjectID(tmp[:0])
		dst = encoding.MarshalUint32(dst, uint32(len(tmp)))
		dst = append(dst, tmp...)

		// Marshal b
		tmp = b.MarshalPortable(tmp[:0])
		dst = encoding.MarshalUint32(dst, uint32(len(tmp)))
		dst = append(dst, tmp...)

		tmpBuf.B = tmp
		bbPool.Put(tmpBuf)

		bb.B = dst
		return sw.maybeFlushBuffer(bb)
	})
	if err == nil {
		err = sw.flush()
	}
	if err != nil && !netutil.IsTrivialNetworkError(err) {
		return fmt.Errorf("error during sending native data to remote client: %w", err)
	}
	return nil
}

var exportNativeDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/export/native"}`)

var bbPool bytesutil.ByteBufferPool

// ExportHandler exports data in raw format from /api/v1/export.
func ExportHandler(startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer exportDuration.UpdateDuration(startTime)

	cp, err := getExportParams(r, startTime)
	if err != nil {
		return err
	}
	ctx, cancel := searchutil.GetContextForExport(r, startTime)
	defer cancel()

	format := r.FormValue("format")
	maxRowsPerLine := int(fastfloat.ParseInt64BestEffort(r.FormValue("max_rows_per_line")))
	reduceMemUsage := httputil.GetBool(r, "reduce_mem_usage")
	if err := exportHandler(ctx, nil, at, w, cp, format, maxRowsPerLine, reduceMemUsage); err != nil {
		return fmt.Errorf("error when exporting data on the time range (start=%d, end=%d): %w", cp.start, cp.end, err)
	}
	return nil
}

var exportDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/export"}`)

func exportHandler(ctx context.Context, qt *querytracer.Tracer, at *auth.Token, w http.ResponseWriter, cp *commonParams, format string, maxRowsPerLine int, reduceMemUsage bool) error {
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	sw := newScalableWriter(bw)
	writeLineFunc := func(xb *exportBlock, workerID uint) error {
		bb := sw.getBuffer(workerID)
		WriteExportJSONLine(bb, xb)
		return sw.maybeFlushBuffer(bb)
	}
	contentType := "application/stream+json; charset=utf-8"
	switch format {
	case "prometheus":
		contentType = "text/plain; charset=utf-8"
		writeLineFunc = func(xb *exportBlock, workerID uint) error {
			bb := sw.getBuffer(workerID)
			WriteExportPrometheusLine(bb, xb)
			return sw.maybeFlushBuffer(bb)
		}
	case "promapi":
		WriteExportPromAPIHeader(bw)
		var firstLineOnce atomic.Bool
		var firstLineSent atomic.Bool
		writeLineFunc = func(xb *exportBlock, workerID uint) error {
			bb := sw.getBuffer(workerID)
			// Use Load() in front of CompareAndSwap() in order to avoid slow inter-CPU synchronization
			// in fast path after the first line has been already sent.
			if !firstLineOnce.Load() && firstLineOnce.CompareAndSwap(false, true) {
				// Send the first line to sw.bw
				WriteExportPromAPILine(bb, xb)
				_, err := sw.bw.Write(bb.B)
				bb.Reset()
				firstLineSent.Store(true)
				return err
			}
			for !firstLineSent.Load() {
				// Busy wait until the first line is sent to sw.bw
				runtime.Gosched()
			}
			bb.B = append(bb.B, ',')
			WriteExportPromAPILine(bb, xb)
			return sw.maybeFlushBuffer(bb)
		}
	}
	if maxRowsPerLine > 0 {
		writeLineFuncOrig := writeLineFunc
		writeLineFunc = func(xb *exportBlock, workerID uint) error {
			valuesOrig := xb.values
			timestampsOrig := xb.timestamps
			values := valuesOrig
			timestamps := timestampsOrig
			for len(values) > 0 {
				var valuesChunk []float64
				var timestampsChunk []int64
				if len(values) > maxRowsPerLine {
					valuesChunk = values[:maxRowsPerLine]
					timestampsChunk = timestamps[:maxRowsPerLine]
					values = values[maxRowsPerLine:]
					timestamps = timestamps[maxRowsPerLine:]
				} else {
					valuesChunk = values
					timestampsChunk = timestamps
					values = nil
					timestamps = nil
				}
				xb.values = valuesChunk
				xb.timestamps = timestampsChunk
				if err := writeLineFuncOrig(xb, workerID); err != nil {
					return err
				}
			}
			xb.values = valuesOrig
			xb.timestamps = timestampsOrig
			return nil
		}
	}

	sq, err := getSearchQuery(ctx, qt, at, cp, *maxExportSeries)
	if err != nil {
		return fmt.Errorf("cannot obtain search query: %w", err)
	}

	w.Header().Set("Content-Type", contentType)

	doneCh := make(chan error, 1)
	if !reduceMemUsage {
		// Unconditionally deny partial response for the exported data,
		// since users usually expect that the exported data is full.
		denyPartialResponse := true
		rss, _, err := netstorage.ProcessSearchQuery(ctx, qt, denyPartialResponse, sq)
		if err != nil {
			return fmt.Errorf("cannot fetch data for %q: %w", sq, err)
		}
		qtChild := qt.NewChild("background export format=%s", format)
		go func() {
			err := rss.RunParallel(ctx, qtChild, func(rs *netstorage.Result, workerID uint) error {
				if err := bw.Error(); err != nil {
					return err
				}
				xb := exportBlockPool.Get().(*exportBlock)
				xb.mn = &rs.MetricName
				xb.timestamps = rs.Timestamps
				xb.values = rs.Values
				if err := writeLineFunc(xb, workerID); err != nil {
					return err
				}
				// Do not use xb.reset() here
				// and manually reset fields for performance reasons.
				xb.mn = nil
				xb.timestamps = nil
				xb.values = nil
				exportBlockPool.Put(xb)
				return nil
			})
			qtChild.Done()
			doneCh <- err
		}()
	} else {
		qtChild := qt.NewChild("background export format=%s", format)
		go func() {
			err := netstorage.ExportBlocks(ctx, qtChild, sq, func(mn *storage.MetricName, b *storage.Block, tr storage.TimeRange, workerID uint) error {
				if err := bw.Error(); err != nil {
					return err
				}
				if err := b.UnmarshalData(); err != nil {
					return fmt.Errorf("cannot unmarshal block during export: %w", err)
				}
				xb := exportBlockPool.Get().(*exportBlock)
				xb.mn = mn
				xb.timestamps, xb.values = b.AppendRowsWithTimeRangeFilter(xb.timestamps[:0], xb.values[:0], tr)
				if len(xb.timestamps) > 0 {
					if err := writeLineFunc(xb, workerID); err != nil {
						return err
					}
				}
				xb.reset()
				exportBlockPool.Put(xb)
				return nil
			})
			qtChild.Done()
			doneCh <- err
		}()
	}
	err = <-doneCh
	if err == nil {
		err = sw.flush()
	}
	if err == nil {
		if format == "promapi" {
			WriteExportPromAPIFooter(bw, qt)
		}
		err = bw.Flush()
	}
	if err != nil && !netutil.IsTrivialNetworkError(err) {
		return fmt.Errorf("cannot send data to remote client: %w", err)
	}
	return nil
}

type exportBlock struct {
	mn         *storage.MetricName
	timestamps []int64
	values     []float64
}

func (xb *exportBlock) reset() {
	xb.mn = nil
	xb.timestamps = xb.timestamps[:0]
	xb.values = xb.values[:0]
}

var exportBlockPool = &sync.Pool{
	New: func() any {
		return &exportBlock{}
	},
}

// DeleteHandler processes /api/v1/admin/tsdb/delete_series prometheus API request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#delete-series
func DeleteHandler(startTime time.Time, at *auth.Token, r *http.Request) error {
	defer deleteDuration.UpdateDuration(startTime)

	cp, err := getCommonParams(r, startTime, true)
	if err != nil {
		return err
	}
	ctx, cancel := searchutil.GetContextForDelete(r, startTime)
	defer cancel()

	if !cp.IsDefaultTimeRange() {
		return fmt.Errorf("delete API does not support specific time ranges using start and end args, the series can only be deleted completely")
	}
	sq, err := getSearchQuery(ctx, nil, at, cp, *maxDeleteSeries)
	if err != nil {
		return err
	}
	deletedCount, err := netstorage.DeleteSeries(ctx, nil, sq)
	if err != nil {
		return fmt.Errorf("cannot delete time series: %w", err)
	}
	if deletedCount > 0 {
		// Reset rollup result cache on all the vmselect nodes,
		// since the cache may contain deleted data.
		// TODO: reset only cache for (account, project)
		resetRollupResultCachesAndPropagate()
	}
	logger.Infof("/api/v1/admin/tsdb/delete_series has been called for %q. Deleted %d series.", sq.FiltersString(), deletedCount)
	return nil
}

var deleteDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/admin/tsdb/delete_series"}`)

// ResetRollupResultCacheHandler handle request for `/internal/resetRollupResultCache` API.
// It propagates the request if `propagate` argument is set.
func ResetRollupResultCacheHandler(w http.ResponseWriter, r *http.Request) bool {
	// check if we need to propagate the request to other vmselect nodes. this usually happens via manual requests.
	// vmselect propagates requests to other nodes without this argument to avoid dead loops.
	propagate := httputil.GetBool(r, "propagate")
	if propagate {
		resetRollupResultCachesAndPropagate()
		return true
	}
	resetRollupResultCaches()
	return true
}

// GetResetCacheAuthKey returns resetCacheAuthKey value in *Password.
func GetResetCacheAuthKey() *flagutil.Password {
	return resetCacheAuthKey
}

func resetRollupResultCaches() {
	resetRollupResultCacheCalls.Inc()
	// Reset local cache before checking whether selectNodes list is empty.
	// This guarantees that at least local cache is reset if selectNodes list is empty.
	promql.ResetRollupResultCache()
}

func resetRollupResultCachesAndPropagate() {
	resetRollupResultCaches()
	if len(*selectNodes) == 0 {
		logger.Warnf("missing -selectNode flag, cache reset request wont be propagated to the other vmselect nodes." +
			"This can be fixed by enumerating all the vmselect node addresses in `-selectNode` command line flag. " +
			" For example: -selectNode=select-addr-1:8481,select-addr-2:8481")
		return
	}
	rcAuthKey := GetResetCacheAuthKey().Get()
	for _, selectNode := range *selectNodes {
		normalizedAddr, err := netutil.NormalizeAddr(selectNode, 8481)
		if err != nil {
			logger.Fatalf("cannot normalize -selectNode=%q: %s", selectNode, err)
		}
		selectNode = normalizedAddr

		resetURL := fmt.Sprintf("http://%s/internal/resetRollupResultCache", selectNode)
		// usually `-search.resetCacheAuthKey` is set to the same on each vmselect. it's good to propagate with this argument.
		authData := url.Values{}
		if rcAuthKey != "" {
			authData.Add("authKey", rcAuthKey)
		}
		resp, err := httpClient.PostForm(resetURL, authData)
		if err != nil {
			logger.Errorf("error when accessing %q: %s", resetURL, err)
			resetRollupResultCacheErrors.Inc()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			logger.Errorf("unexpected status code %d when propagate cache reset request to %q.", resp.StatusCode, resetURL)
			resetRollupResultCacheErrors.Inc()
			continue
		}
		_ = resp.Body.Close()
	}
}

var (
	resetRollupResultCacheErrors = metrics.NewCounter("vm_reset_rollup_result_cache_errors_total")
	resetRollupResultCacheCalls  = metrics.NewCounter("vm_reset_rollup_result_cache_calls_total")
)

var httpClient = &http.Client{
	Timeout: time.Second * 5,
}

// Tenants processes /admin/tenants request.
func Tenants(qt *querytracer.Tracer, startTime time.Time, w http.ResponseWriter, r *http.Request) error {
	defer tenantsDuration.UpdateDuration(startTime)

	ctx, cancel := searchutil.GetContextForStatusRequest(r, startTime)
	defer cancel()

	start, err := httputil.GetTime(r, "start", 0)
	if err != nil {
		return err
	}
	end, err := httputil.GetTime(r, "end", 0)
	if err != nil {
		return err
	}
	if start == 0 && end == 0 {
		start = startTime.UnixMilli()
		end = startTime.UnixMilli()
	}

	tr := storage.TimeRange{
		MinTimestamp: start,
		MaxTimestamp: end,
	}
	tenants, err := netstorage.Tenants(ctx, qt, tr)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteTenantsResponse(bw, tenants, qt)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("canot flush label values to remote client: %w", err)
	}
	return nil
}

var tenantsDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/admin/tenants"}`)

// LabelValuesHandler processes /api/v1/label/<labelName>/values request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#querying-label-values
func LabelValuesHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, labelName string, w http.ResponseWriter, r *http.Request) error {
	defer labelValuesDuration.UpdateDuration(startTime)

	cp, err := getCommonParamsForLabelsAPI(r, startTime, false)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	ctx, cancel := searchutil.GetContextForLabelsAPI(r, startTime)
	defer cancel()

	limit, err := httputil.GetInt(r, "limit")
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	denyPartialResponse := httputil.GetDenyPartialResponse(r)
	sq, err := getSearchQuery(ctx, qt, at, cp, *maxLabelsAPISeries)
	if err != nil {
		return err
	}
	if strings.HasPrefix(labelName, "U__") {
		// This label seems to be Unicode-encoded according to the Prometheus spec.
		// See https://prometheus.io/docs/prometheus/latest/querying/api/#querying-label-values
		// Spec: https://github.com/prometheus/proposals/blob/main/proposals/0028-utf8.md
		labelName = unescapePrometheusLabelName(labelName)
	}
	labelValues, isPartial, err := netstorage.LabelValues(ctx, qt, denyPartialResponse, labelName, sq, limit)
	if err != nil {
		return fmt.Errorf("cannot obtain values for label %q: %w", labelName, err)
	}
	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteLabelValuesResponse(bw, isPartial, labelValues, qt)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot flush label values to remote client: %w", err)
	}
	return nil
}

var labelValuesDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/label/{}/values"}`)

const secsPerDay = 3600 * 24

// TSDBStatusHandler processes /api/v1/status/tsdb request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#tsdb-stats
//
// It can accept `match[]` filters in order to narrow down the search.
func TSDBStatusHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer tsdbStatusDuration.UpdateDuration(startTime)

	cp, err := getCommonParams(r, startTime, false)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	ctx, cancel := searchutil.GetContextForStatusRequest(r, startTime)
	defer cancel()

	date := fasttime.UnixDate()
	dateStr := r.FormValue("date")
	if len(dateStr) > 0 {
		if dateStr == "0" {
			date = 0
		} else {
			t, err := time.Parse("2006-01-02", dateStr)
			if err != nil {
				return httpserver.InvalidParamError(fmt.Errorf("cannot parse `date` arg %q: %w", dateStr, err))
			}
			date = uint64(t.Unix()) / secsPerDay
		}
	}
	focusLabel := r.FormValue("focusLabel")
	topN := 10
	topNStr := r.FormValue("topN")
	if len(topNStr) > 0 {
		n, err := strconv.Atoi(topNStr)
		if err != nil {
			return httpserver.InvalidParamError(fmt.Errorf("cannot parse `topN` arg %q: %w", topNStr, err))
		}
		if n <= 0 {
			n = 1
		}
		if n > *maxTSDBStatusTopNSeries {
			n = *maxTSDBStatusTopNSeries
		}
		topN = n
	}
	denyPartialResponse := httputil.GetDenyPartialResponse(r)
	cp.start = int64(date*secsPerDay) * 1000
	cp.end = int64((date+1)*secsPerDay)*1000 - 1
	sq, err := getSearchQuery(ctx, qt, at, cp, *maxTSDBStatusSeries)
	if err != nil {
		return err
	}
	status, isPartial, err := netstorage.TSDBStatus(ctx, qt, denyPartialResponse, sq, focusLabel, topN)
	if err != nil {
		return fmt.Errorf("cannot obtain tsdb stats: %w", err)
	}

	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteTSDBStatusResponse(bw, isPartial, status, qt)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot send tsdb status response to remote client: %w", err)
	}
	return nil
}

var tsdbStatusDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/status/tsdb"}`)

// LabelsHandler processes /api/v1/labels request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#getting-label-names
func LabelsHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer labelsDuration.UpdateDuration(startTime)

	cp, err := getCommonParamsForLabelsAPI(r, startTime, false)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	ctx, cancel := searchutil.GetContextForLabelsAPI(r, startTime)
	defer cancel()

	limit, err := httputil.GetInt(r, "limit")
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	denyPartialResponse := httputil.GetDenyPartialResponse(r)
	sq, err := getSearchQuery(ctx, qt, at, cp, *maxLabelsAPISeries)
	if err != nil {
		return err
	}
	labels, isPartial, err := netstorage.LabelNames(ctx, qt, denyPartialResponse, sq, limit)
	if err != nil {
		return fmt.Errorf("cannot obtain labels: %w", err)
	}

	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteLabelsResponse(bw, isPartial, labels, qt)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot send labels response to remote client: %w", err)
	}
	return nil
}

// MetadataHandler processes /api/v1/metadata request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#querying-metric-metadata
func MetadataHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := searchutil.GetContextForLabelsAPI(r, startTime)
	defer cancel()

	limit, err := httputil.GetInt(r, "limit")
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	if limit < 0 {
		limit = 0
	}

	metricName := r.FormValue("metric")

	var tt *storage.TenantToken
	if at != nil {
		tt = &storage.TenantToken{
			AccountID: at.AccountID,
			ProjectID: at.ProjectID,
		}
	}

	denyPartialResponse := httputil.GetDenyPartialResponse(r)

	metadata, isPartial, err := netstorage.GetMetricsMetadata(ctx, qt, tt, denyPartialResponse, limit, metricName)
	if err != nil {
		return fmt.Errorf("cannot get metadata: %w", err)
	}

	slices.SortFunc(metadata, func(a, b *metricsmetadata.Row) int {
		return bytes.Compare(a.MetricFamilyName, b.MetricFamilyName)
	})
	metadata = slices.CompactFunc(metadata, func(a, b *metricsmetadata.Row) bool {
		return bytes.Equal(a.MetricFamilyName, b.MetricFamilyName)
	})
	if limit > 0 && len(metadata) >= limit {
		metadata = metadata[:limit]
	}

	qt.Done()
	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteMetadataResponse(bw, isPartial, metadata, qt)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot send metadata response to remote client: %w", err)
	}

	return nil
}

func getSearchQuery(ctx context.Context, qt *querytracer.Tracer, at *auth.Token, cp *commonParams, maxSeries int) (*storage.SearchQuery, error) {
	if at != nil {
		return storage.NewSearchQuery(at.AccountID, at.ProjectID, cp.start, cp.end, cp.filterss, maxSeries), nil
	}
	tt, tfs, err := netstorage.GetTenantTokensFromFilters(ctx, qt, storage.TimeRange{MinTimestamp: cp.start, MaxTimestamp: cp.end}, cp.filterss, true)
	if err != nil {
		return nil, fmt.Errorf("cannot obtain tenant tokens: %w", err)
	}
	sq := storage.NewMultiTenantSearchQuery(tt, cp.start, cp.end, tfs, maxSeries)
	return sq, nil
}

var labelsDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/labels"}`)

// SeriesCountHandler processes /api/v1/series/count request.
func SeriesCountHandler(startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer seriesCountDuration.UpdateDuration(startTime)
	if at == nil {
		return fmt.Errorf("multi-tenant request to /api/v1/series/count is not supported")
	}
	ctx, cancel := searchutil.GetContextForStatusRequest(r, startTime)
	defer cancel()

	denyPartialResponse := httputil.GetDenyPartialResponse(r)
	n, isPartial, err := netstorage.SeriesCount(ctx, nil, at.AccountID, at.ProjectID, denyPartialResponse)
	if err != nil {
		return fmt.Errorf("cannot obtain series count: %w", err)
	}

	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	WriteSeriesCountResponse(bw, isPartial, n)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot send series count response to remote client: %w", err)
	}
	return nil
}

var seriesCountDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/series/count"}`)

// SeriesHandler processes /api/v1/series request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#finding-series-by-label-matchers
func SeriesHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer seriesDuration.UpdateDuration(startTime)

	// Do not set start to httputil.minTimeMsecs by default as Prometheus does,
	// since this leads to fetching and scanning all the data from the storage,
	// which can take a lot of time for big storages.
	// It is better setting start as end-defaultStep by default.
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/91
	cp, err := getCommonParamsForLabelsAPI(r, startTime, true)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	ctx, cancel := searchutil.GetContextForLabelsAPI(r, startTime)
	defer cancel()

	limit, err := httputil.GetInt(r, "limit")
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	sq, err := getSearchQuery(ctx, qt, at, cp, *maxSeriesLimit)
	if err != nil {
		return err
	}
	denyPartialResponse := httputil.GetDenyPartialResponse(r)
	metricNames, isPartial, err := netstorage.SearchMetricNames(ctx, qt, denyPartialResponse, sq)
	if err != nil {
		return fmt.Errorf("cannot fetch time series for %q: %w", sq, err)
	}
	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	if limit > 0 && limit < len(metricNames) {
		metricNames = metricNames[:limit]
	}
	qtDone := func() {
		qt.Donef("start=%d, end=%d", cp.start, cp.end)
	}
	WriteSeriesResponse(bw, isPartial, metricNames, qt, qtDone)
	return bw.Flush()
}

var seriesDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/series"}`)

// QueryHandler processes /api/v1/query request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#instant-queries
func QueryHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer queryDuration.UpdateDuration(startTime)

	ct := startTime.UnixNano() / 1e6
	noCache := httputil.GetBool(r, "nocache")
	query := r.FormValue("query")
	if len(query) == 0 {
		return httpserver.InvalidParamError(fmt.Errorf("missing `query` arg"))
	}
	start, err := httputil.GetTime(r, "time", ct)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	lookbackDelta, err := getMaxLookback(r)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	step, err := httputil.GetDuration(r, "step", lookbackDelta)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	if step <= 0 {
		step = defaultStep
	}

	maxLen := searchutil.GetMaxQueryLen()
	if len(query) > maxLen {
		return httpserver.InvalidParamError(fmt.Errorf("too long query; got %d bytes; mustn't exceed `-search.maxQueryLen=%d` bytes", len(query), maxLen))
	}
	etfs, err := searchutil.GetExtraTagFilters(r)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	if childQuery, windowExpr, offsetExpr := promql.IsMetricSelectorWithRollup(query); childQuery != "" {
		window, err := windowExpr.NonNegativeDuration(step)
		if err != nil {
			return httpserver.InvalidParamError(fmt.Errorf("cannot parse lookbehind window in square brackets at %s: %w", query, err))
		}
		offset := offsetExpr.Duration(step)
		start -= offset
		end := start
		start = end - window
		// Do not include data point with a timestamp matching the lower boundary of the window as Prometheus does.
		start++
		if end < start {
			end = start
		}

		tagFilterss, err := getTagFilterssFromMatches([]string{childQuery})
		if err != nil {
			return httpserver.InvalidParamError(err)
		}
		filterss := searchutil.JoinTagFilterss(tagFilterss, etfs)

		cp := &commonParams{
			start:    start,
			end:      end,
			filterss: filterss,
		}
		ctx, cancel := searchutil.GetContextForExport(r, startTime)
		defer cancel()

		if err := exportHandler(ctx, qt, at, w, cp, "promapi", 0, false); err != nil {
			return fmt.Errorf("error when exporting data for query=%q on the time range (start=%d, end=%d): %w", childQuery, start, end, err)
		}
		return nil
	}
	if childQuery, windowExpr, stepExpr, offsetExpr := promql.IsRollup(query); childQuery != "" {
		if len(childQuery) > maxLen {
			return httpserver.InvalidParamError(fmt.Errorf("too long query; got %d bytes; mustn't exceed `-search.maxQueryLen=%d` bytes", len(childQuery), maxLen))
		}
		newStep, err := stepExpr.NonNegativeDuration(step)
		if err != nil {
			return httpserver.InvalidParamError(fmt.Errorf("cannot parse step in square brackets at %s: %w", query, err))
		}
		if newStep > 0 {
			step = newStep
		}
		window, err := windowExpr.NonNegativeDuration(step)
		if err != nil {
			return httpserver.InvalidParamError(fmt.Errorf("cannot parse lookbehind window in square brackets at %s: %w", query, err))
		}
		offset := offsetExpr.Duration(step)
		start -= offset
		end := start
		start = end - window
		if err := queryRangeHandler(qt, startTime, at, w, childQuery, start, end, step, lookbackDelta, r, ct, etfs); err != nil {
			return fmt.Errorf("error when executing query=%q on the time range (start=%d, end=%d, step=%d): %w", childQuery, start, end, step, err)
		}
		return nil
	}

	queryOffset, err := getLatencyOffsetMilliseconds(r)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	if !httputil.GetBool(r, "nocache") && ct-start < queryOffset && start-ct < queryOffset {
		// Adjust start time only if `nocache` arg isn't set.
		// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/241
		startPrev := start
		start = ct - queryOffset
		queryOffset = startPrev - start
	} else {
		queryOffset = 0
	}
	ctx, cancel := searchutil.GetContextForQuery(r, startTime)
	defer cancel()

	ec := &promql.EvalConfig{
		Context:             ctx,
		Start:               start,
		End:                 start,
		Step:                step,
		MaxPointsPerSeries:  *maxPointsPerTimeseries,
		MaxSeries:           *maxUniqueTimeseries,
		QuotedRemoteAddr:    httpserver.GetQuotedRemoteAddr(r),
		NoCache:             noCache,
		LookbackDelta:       lookbackDelta,
		RoundDigits:         getRoundDigits(r),
		EnforcedTagFilterss: etfs,
		CacheTagFilters:     etfs,
		GetRequestURI: func() string {
			return httpserver.GetRequestURI(r)
		},

		DenyPartialResponse: httputil.GetDenyPartialResponse(r),
	}
	err = populateAuthTokens(ctx, qt, ec, at)
	if err != nil {
		return fmt.Errorf("cannot populate auth tokens: %w", err)
	}
	qs := promql.NewQueryStats(query, at, ec)
	ec.QueryStats = qs

	result, err := promql.Exec(qt, ec, query, true)
	if err != nil {
		return fmt.Errorf("error when executing query=%q for (time=%d, step=%d): %w", query, start, step, err)
	}
	if queryOffset > 0 {
		for i := range result {
			r := &result[i]
			// Do not modify r.Timestamps, since they may be shared among multiple series.
			// Make a copy instead.
			timestamps := append([]int64{}, r.Timestamps...)
			for j := range timestamps {
				timestamps[j] += queryOffset
			}
			r.Timestamps = timestamps
		}
	}

	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	qtDone := func() {
		qt.Donef("query=%s, time=%d: series=%d", query, start, len(result))
	}

	WriteQueryResponse(bw, ec.IsPartialResponse.Load(), result, qt, qtDone, qs)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot flush query response to remote client: %w", err)
	}

	return nil
}

var queryDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/query"}`)

// QueryRangeHandler processes /api/v1/query_range request.
//
// See https://prometheus.io/docs/prometheus/latest/querying/api/#range-queries
func QueryRangeHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	defer queryRangeDuration.UpdateDuration(startTime)

	ct := startTime.UnixNano() / 1e6
	query := r.FormValue("query")
	if len(query) == 0 {
		return httpserver.InvalidParamError(fmt.Errorf("missing `query` arg"))
	}
	maxLen := searchutil.GetMaxQueryLen()
	if len(query) > maxLen {
		return httpserver.InvalidParamError(fmt.Errorf("too long query; got %d bytes; mustn't exceed `-search.maxQueryLen=%d` bytes", len(query), maxLen))
	}
	start, err := httputil.GetTime(r, "start", ct-defaultStep)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	end, err := httputil.GetTime(r, "end", ct)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	step, err := httputil.GetDuration(r, "step", defaultStep)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	etfs, err := searchutil.GetExtraTagFilters(r)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	lookbackDelta, err := getMaxLookback(r)
	if err != nil {
		return httpserver.InvalidParamError(err)
	}
	if err := queryRangeHandler(qt, startTime, at, w, query, start, end, step, lookbackDelta, r, ct, etfs); err != nil {
		return fmt.Errorf("error when executing query=%q on the time range (start=%d, end=%d, step=%d): %w", query, start, end, step, err)
	}
	return nil
}

func queryRangeHandler(qt *querytracer.Tracer, startTime time.Time, at *auth.Token, w http.ResponseWriter, query string,
	start, end, step, lookbackDelta int64, r *http.Request, ct int64, etfs [][]storage.TagFilter) error {
	ctx, cancel := searchutil.GetContextForQuery(r, startTime)
	defer cancel()

	noCache := httputil.GetBool(r, "nocache")
	optimizeRepeatedBinaryOpSubexprs := httputil.GetBool(r, "optimize_repeated_binary_op_subexprs")
	if start > end {
		end = start + defaultStep
	}
	if err := promql.ValidateMaxPointsPerSeries(start, end, step, *maxPointsPerTimeseries); err != nil {
		return fmt.Errorf("%w; (see -search.maxPointsPerTimeseries command-line flag)", err)
	}
	if !noCache {
		start, end = promql.AdjustStartEnd(start, end, step)
	}

	ec := &promql.EvalConfig{
		Context:                          ctx,
		Start:                            start,
		End:                              end,
		Step:                             step,
		MaxPointsPerSeries:               *maxPointsPerTimeseries,
		MaxSeries:                        *maxUniqueTimeseries,
		QuotedRemoteAddr:                 httpserver.GetQuotedRemoteAddr(r),
		NoCache:                          noCache,
		OptimizeRepeatedBinaryOpSubexprs: optimizeRepeatedBinaryOpSubexprs,
		LookbackDelta:                    lookbackDelta,
		RoundDigits:                      getRoundDigits(r),
		EnforcedTagFilterss:              etfs,
		CacheTagFilters:                  etfs,
		GetRequestURI: func() string {
			return httpserver.GetRequestURI(r)
		},

		DenyPartialResponse: httputil.GetDenyPartialResponse(r),
	}

	if err := populateAuthTokens(ctx, qt, ec, at); err != nil {
		return fmt.Errorf("cannot populate auth tokens: %w", err)
	}
	qs := promql.NewQueryStats(query, at, ec)
	ec.QueryStats = qs

	result, err := promql.Exec(qt, ec, query, false)
	if err != nil {
		return err
	}
	if step < maxStepForPointsAdjustment.Milliseconds() {
		queryOffset, err := getLatencyOffsetMilliseconds(r)
		if err != nil {
			return httpserver.InvalidParamError(err)
		}
		if ct-queryOffset < end {
			result = adjustLastPoints(result, ct-queryOffset, ct+step)
		}
	}

	// Remove NaN values as Prometheus does.
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/153
	result = removeEmptyValuesAndTimeseries(result)

	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	qtDone := func() {
		qt.Donef("start=%d, end=%d, step=%d, query=%q: series=%d", start, end, step, query, len(result))
	}
	WriteQueryRangeResponse(bw, ec.IsPartialResponse.Load(), result, qt, qtDone, qs)
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot send query range response to remote client: %w", err)
	}

	return nil
}

func populateAuthTokens(ctx context.Context, qt *querytracer.Tracer, ec *promql.EvalConfig, at *auth.Token) error {
	if at != nil {
		ec.AuthTokens = []*auth.Token{at}
		return nil
	}

	tt, tfs, err := netstorage.GetTenantTokensFromFilters(ctx, qt, storage.TimeRange{MinTimestamp: ec.Start, MaxTimestamp: ec.End}, ec.EnforcedTagFilterss, ec.MayCache())
	if err != nil {
		return fmt.Errorf("cannot obtain tenant tokens for the given search query: %w", err)
	}
	ec.EnforcedTagFilterss = tfs

	ats := make([]*auth.Token, len(tt))
	for i, t := range tt {
		ats[i] = &auth.Token{
			AccountID: t.AccountID,
			ProjectID: t.ProjectID,
		}
	}
	ec.AuthTokens = ats
	ec.IsMultiTenant = true
	return nil
}

func removeEmptyValuesAndTimeseries(tss []netstorage.Result) []netstorage.Result {
	dst := tss[:0]
	for i := range tss {
		ts := &tss[i]
		if !slices.ContainsFunc(ts.Values, math.IsNaN) {
			// Fast path: nothing to remove.
			if len(ts.Values) > 0 {
				dst = append(dst, *ts)
			}
			continue
		}

		// Slow path: remove NaNs.
		srcTimestamps := ts.Timestamps
		dstValues := ts.Values[:0]
		// Do not reuse ts.Timestamps for dstTimestamps, since ts.Timestamps
		// may be shared among multiple time series.
		dstTimestamps := make([]int64, 0, len(ts.Timestamps))
		for j, v := range ts.Values {
			if math.IsNaN(v) {
				continue
			}
			dstValues = append(dstValues, v)
			dstTimestamps = append(dstTimestamps, srcTimestamps[j])
		}
		ts.Values = dstValues
		ts.Timestamps = dstTimestamps
		if len(ts.Values) > 0 {
			dst = append(dst, *ts)
		}
	}
	return dst
}

var queryRangeDuration = metrics.NewSummary(`vm_request_duration_seconds{path="/api/v1/query_range"}`)

var nan = math.NaN()

// adjustLastPoints substitutes the last point values on the time range (start..end]
// with the previous point values, since these points may contain incomplete values.
func adjustLastPoints(tss []netstorage.Result, start, end int64) []netstorage.Result {
	for i := range tss {
		ts := &tss[i]
		values := ts.Values
		timestamps := ts.Timestamps
		j := len(timestamps) - 1
		if j >= 0 && timestamps[j] > end {
			// It looks like the `offset` is used in the query, which shifts time range beyond the `end`.
			// Leave such a time series as is, since it is unclear which points may be incomplete in it.
			// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/625
			continue
		}
		for j >= 0 && timestamps[j] > start {
			j--
		}
		j++
		lastValue := nan
		if j > 0 {
			lastValue = values[j-1]
		}
		for j < len(timestamps) && timestamps[j] <= end {
			values[j] = lastValue
			j++
		}
	}
	return tss
}

func getMaxLookback(r *http.Request) (int64, error) {
	d := maxLookback.Milliseconds()
	if d == 0 {
		d = maxStalenessInterval.Milliseconds()
	}
	// lookback_delta is the Prometheus name for max_lookback.
	// max_lookback takes precedence if both args are set.
	argKey := "max_lookback"
	if r.FormValue(argKey) == "" && r.FormValue("lookback_delta") != "" {
		argKey = "lookback_delta"
	}
	maxLookback, err := httputil.GetDuration(r, argKey, d)
	if err != nil {
		return 0, err
	}
	d = maxLookback
	if *setLookbackToStep {
		step, err := httputil.GetDuration(r, "step", d)
		if err != nil {
			return 0, err
		}
		d = step
	}
	return d, nil
}

func getTagFilterssFromMatches(matches []string) ([][]storage.TagFilter, error) {
	tfss := make([][]storage.TagFilter, 0, len(matches))
	for _, match := range matches {
		tfssLocal, err := searchutil.ParseMetricSelector(match)
		if err != nil {
			return nil, fmt.Errorf("cannot parse matches[]=%s: %w", match, err)
		}
		tfss = append(tfss, tfssLocal...)
	}
	return tfss, nil
}

func getRoundDigits(r *http.Request) int {
	s := r.FormValue("round_digits")
	if len(s) == 0 {
		return 100
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 100
	}
	return n
}

func getLatencyOffsetMilliseconds(r *http.Request) (int64, error) {
	// Zero latency offset may be useful for some use cases.
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/2061#issuecomment-1299109836
	d := max(latencyOffset.Milliseconds(), 0)
	return httputil.GetDuration(r, "latency_offset", d)
}

// QueryStatsHandler returns query stats at `/api/v1/status/top_queries`
func QueryStatsHandler(at *auth.Token, w http.ResponseWriter, r *http.Request) error {
	topN := 20
	topNStr := r.FormValue("topN")
	if len(topNStr) > 0 {
		n, err := strconv.Atoi(topNStr)
		if err != nil {
			return httpserver.InvalidParamError(fmt.Errorf("cannot parse `topN` arg %q: %w", topNStr, err))
		}
		topN = n
	}
	maxLifetimeMsecs, err := httputil.GetDuration(r, "maxLifetime", 10*60*1000)
	if err != nil {
		return httpserver.InvalidParamError(fmt.Errorf("cannot parse `maxLifetime` arg: %w", err))
	}
	maxLifetime := time.Duration(maxLifetimeMsecs) * time.Millisecond
	w.Header().Set("Content-Type", "application/json")
	bw := bufferedwriter.Get(w)
	defer bufferedwriter.Put(bw)
	if at == nil {
		querystats.WriteJSONQueryStats(bw, topN, maxLifetime)
	} else {
		querystats.WriteJSONQueryStatsForAccountProject(bw, topN, at.AccountID, at.ProjectID, maxLifetime)
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("cannot send query stats response to client: %w", err)
	}
	return nil
}

// commonParams contains common parameters for all /api/v1/* handlers
//
// timeout, start, end, match[], extra_label, extra_filters, DEPRECATED extra_filters[]
type commonParams struct {
	start            int64
	end              int64
	currentTimestamp int64
	filterss         [][]storage.TagFilter
}

func (cp *commonParams) IsDefaultTimeRange() bool {
	return cp.start == 0 && cp.currentTimestamp-cp.end < 1000
}

// getExportParams obtains common params from r, which are used in /api/v1/export* handlers
//
// - timeout
// - start
// - end
// - match[]
// - extra_label
// - extra_filters
// - extra_filters[] DEPRECATED
func getExportParams(r *http.Request, startTime time.Time) (*commonParams, error) {
	cp, err := getCommonParams(r, startTime, true)
	if err != nil {
		return nil, err
	}
	return cp, nil
}

func getCommonParamsForLabelsAPI(r *http.Request, startTime time.Time, requireNonEmptyMatch bool) (*commonParams, error) {
	cp, err := getCommonParamsInternal(r, startTime, requireNonEmptyMatch, true)
	if err != nil {
		return nil, err
	}
	if cp.start == 0 {
		cp.start = cp.end - defaultStep
	}
	return cp, nil
}

// getCommonParams obtains common params from r, which are used in /api/v1/* handlers:
//
// - timeout
// - start
// - end
// - match[]
// - extra_label
// - extra_filters
// - extra_filters[] DEPRECATED
func getCommonParams(r *http.Request, startTime time.Time, requireNonEmptyMatch bool) (*commonParams, error) {
	return getCommonParamsInternal(r, startTime, requireNonEmptyMatch, false)
}

func getCommonParamsInternal(r *http.Request, startTime time.Time, requireNonEmptyMatch, isLabelsAPI bool) (*commonParams, error) {
	start, err := httputil.GetTime(r, "start", 0)
	if err != nil {
		return nil, err
	}
	ct := startTime.UnixNano() / 1e6
	end, err := httputil.GetTime(r, "end", ct)
	if err != nil {
		return nil, err
	}
	maxTS := int64(math.MaxInt64 / 1_000_000)
	if end > maxTS {
		end = maxTS
	}
	if end < start {
		end = start
	}
	matches := append([]string{}, r.Form["match[]"]...)
	matches = append(matches, r.Form["match"]...)
	if requireNonEmptyMatch && len(matches) == 0 {
		return nil, fmt.Errorf("missing `match[]` arg")
	}
	filterss, err := getTagFilterssFromMatches(matches)
	if err != nil {
		return nil, err
	}

	etfs, err := searchutil.GetExtraTagFilters(r)
	if err != nil {
		return nil, err
	}
	// If matches isn't empty, then there is no sense in ignoring extra filters
	// even if ignoreExtraFiltersAtLabelsAPI is set, since extra filters won't slow down
	// the query - they can only improve query performance by reducing the number
	// of matching series at the storage level.
	if len(filterss) == 0 && isLabelsAPI && *ignoreExtraFiltersAtLabelsAPI {
		// Tenant filters restrict access to tenants, so they must never be ignored.
		etfs, _ = netstorage.SplitFiltersByType(etfs)
	}
	filterss = searchutil.JoinTagFilterss(filterss, etfs)

	cp := &commonParams{
		start:            start,
		end:              end,
		currentTimestamp: ct,
		filterss:         filterss,
	}
	return cp, nil
}

type scalableWriter struct {
	bw *bufferedwriter.Writer
	m  sync.Map
}

func newScalableWriter(bw *bufferedwriter.Writer) *scalableWriter {
	return &scalableWriter{
		bw: bw,
	}
}

func (sw *scalableWriter) getBuffer(workerID uint) *bytesutil.ByteBuffer {
	v, ok := sw.m.Load(workerID)
	if !ok {
		v = &bytesutil.ByteBuffer{}
		sw.m.Store(workerID, v)
	}
	return v.(*bytesutil.ByteBuffer)
}

func (sw *scalableWriter) maybeFlushBuffer(bb *bytesutil.ByteBuffer) error {
	if len(bb.B) < 1024*1024 {
		return nil
	}
	_, err := sw.bw.Write(bb.B)
	bb.Reset()
	return err
}

func (sw *scalableWriter) flush() error {
	sw.m.Range(func(_, v any) bool {
		bb := v.(*bytesutil.ByteBuffer)
		_, err := sw.bw.Write(bb.B)
		return err == nil
	})
	return sw.bw.Flush()
}

// copied from https://github.com/prometheus/common/blob/adea6285c1c7447fcb7bfdeb6abfc6eff893e0a7/model/metric.go#L483
// it's not possible to use direct import due to increased binary size
func unescapePrometheusLabelName(name string) string {
	// lower function taken from strconv.atoi.
	lower := func(c byte) byte {
		return c | ('x' - 'X')
	}
	if len(name) == 0 {
		return name
	}
	escapedName, found := strings.CutPrefix(name, "U__")
	if !found {
		return name
	}

	var unescaped strings.Builder
TOP:
	for i := 0; i < len(escapedName); i++ {
		// All non-underscores are treated normally.
		if escapedName[i] != '_' {
			unescaped.WriteByte(escapedName[i])
			continue
		}
		i++
		if i >= len(escapedName) {
			return name
		}
		// A double underscore is a single underscore.
		if escapedName[i] == '_' {
			unescaped.WriteByte('_')
			continue
		}
		// We think we are in a UTF-8 code, process it.
		var utf8Val uint
		for j := 0; i < len(escapedName); j++ {
			// This is too many characters for a utf8 value based on the MaxRune
			// value of '\U0010FFFF'.
			if j >= 6 {
				return name
			}
			// Found a closing underscore, convert to a rune, check validity, and append.
			if escapedName[i] == '_' {
				utf8Rune := rune(utf8Val)
				if !utf8.ValidRune(utf8Rune) {
					return name
				}
				unescaped.WriteRune(utf8Rune)
				continue TOP
			}
			r := lower(escapedName[i])
			utf8Val *= 16
			switch {
			case r >= '0' && r <= '9':
				utf8Val += uint(r) - '0'
			case r >= 'a' && r <= 'f':
				utf8Val += uint(r) - 'a' + 10
			default:
				return name
			}
			i++
		}
		// Didn't find closing underscore, invalid.
		return name
	}
	return unescaped.String()
}
