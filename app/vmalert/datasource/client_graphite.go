package datasource

import (
	"encoding/json"
	"fmt"
	"net/http"
)

type graphiteResponse []graphiteResponseTarget

type graphiteResponseTarget struct {
	Target string            `json:"target"`
	Tags   map[string]string `json:"tags"`
	// DataPoints contains [value, timestamp] pairs. The value is null if there is no data for the given timestamp.
	DataPoints [][2]*float64 `json:"datapoints"`
}

func (r graphiteResponse) metrics() []Metric {
	var ms []Metric
	for _, res := range r {
		// add only the last non-null value to the result.
		i := len(res.DataPoints) - 1
		for i >= 0 && (res.DataPoints[i][0] == nil || res.DataPoints[i][1] == nil) {
			i--
		}
		if i < 0 {
			continue
		}
		var m Metric
		last := res.DataPoints[i]
		m.Values = append(m.Values, *last[0])
		m.Timestamps = append(m.Timestamps, int64(*last[1]))
		for k, v := range res.Tags {
			m.AddLabel(k, v)
		}
		ms = append(ms, m)
	}
	return ms
}

func parseGraphiteResponse(resp *http.Response) (Result, error) {
	r := &graphiteResponse{}
	if err := json.NewDecoder(resp.Body).Decode(r); err != nil {
		return Result{}, fmt.Errorf("error parsing graphite metrics: %w", err)
	}
	return Result{Data: r.metrics()}, nil
}

const (
	graphitePath   = "/render"
	graphitePrefix = "/graphite"
)

func (c *Client) setGraphiteReqParams(r *http.Request, query string) {
	if c.appendTypePrefix {
		r.URL.Path += graphitePrefix
	}
	r.URL.Path += graphitePath
	q := r.URL.Query()
	from := "-5min"
	q.Set("from", from)
	q.Set("format", "json")
	q.Set("target", query)
	q.Set("until", "now")

	for k, vs := range c.extraParams {
		if q.Has(k) { // extraParams are prior to params in URL
			q.Del(k)
		}
		for _, v := range vs {
			q.Add(k, v)
		}
	}

	r.URL.RawQuery = q.Encode()
}
