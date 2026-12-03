package notifier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promauth"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promrelabel"
)

func TestAlertManager_SendAsync(t *testing.T) {
	var mu sync.Mutex
	var received [][]string
	var headers []string
	unblockCh := make(chan struct{})
	reqCh := make(chan struct{}, 100)
	mux := http.NewServeMux()
	mux.HandleFunc(alertManagerPath, func(w http.ResponseWriter, r *http.Request) {
		<-unblockCh
		var a []struct {
			Labels map[string]string `json:"labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			t.Errorf("cannot unmarshal alerts: %s", err)
		}
		var names []string
		for _, al := range a {
			names = append(names, al.Labels["alertname"])
		}
		mu.Lock()
		received = append(received, names)
		headers = append(headers, r.Header.Get("X-Tenant"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		reqCh <- struct{}{}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	oldMaxQueueSize := *maxQueueSize
	*maxQueueSize = 4
	defer func() { *maxQueueSize = oldMaxQueueSize }()

	am, err := NewAlertManager(srv.URL+alertManagerPath, func(_ Alert) string { return "" }, promauth.HTTPClientConfig{}, nil, 0)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	defer am.Close()
	// release the blocked handler on every path before am.Close and srv.Close,
	// otherwise they wait for the blocked request forever if the test fails.
	unblock := sync.OnceFunc(func() { close(unblockCh) })
	defer unblock()
	am.mu.Lock()
	am.maxBatchSize = 3
	am.mu.Unlock()

	send := func(hdrs map[string]string, names ...string) {
		t.Helper()
		var alerts []Alert
		var lbls [][]prompb.Label
		for _, n := range names {
			alerts = append(alerts, Alert{Labels: map[string]string{"alertname": n}})
			lbls = append(lbls, []prompb.Label{{Name: "alertname", Value: n}})
		}
		start := time.Now()
		am.Send(alerts, lbls, hdrs)
		if d := time.Since(start); d > time.Second {
			t.Fatalf("Send must not block on slow notifier; took %s", d)
		}
	}

	// the first item is picked by the worker and blocks in the handler
	send(nil, "a0")
	if !waitFor(func() bool {
		am.mu.Lock()
		defer am.mu.Unlock()
		return am.queuedAlerts == 0
	}, 5*time.Second) {
		t.Fatalf("timeout waiting for the worker to pick up the first item")
	}

	// these items are queued while the notifier is blocked
	send(nil, "a1")
	send(nil, "a2", "a3")
	send(map[string]string{"X-Tenant": "foo"}, "a4")
	// queue overflow: the oldest item "a1" must be dropped
	send(map[string]string{"X-Tenant": "foo"}, "a5")
	if n := am.metrics.alertsDropped.Get(); n != 1 {
		t.Fatalf("expected 1 dropped alert; got %d", n)
	}

	unblock()
	for range 3 {
		select {
		case <-reqCh:
		case <-time.After(5 * time.Second):
			t.Fatalf("timeout waiting for alerts delivery")
		}
	}

	mu.Lock()
	defer mu.Unlock()
	expReceived := [][]string{{"a0"}, {"a2", "a3"}, {"a4", "a5"}}
	if !reflect.DeepEqual(received, expReceived) {
		t.Fatalf("unexpected received alerts; got %v; want %v", received, expReceived)
	}
	expHeaders := []string{"", "", "foo"}
	if !reflect.DeepEqual(headers, expHeaders) {
		t.Fatalf("unexpected received headers; got %v; want %v", headers, expHeaders)
	}
}

func TestAlertManager_CloseFlush(t *testing.T) {
	// enqueue alerts without waking up the worker,
	// so they are still in the queue when Close is called
	enqueue := func(am *AlertManager, names ...string) {
		t.Helper()
		am.mu.Lock()
		defer am.mu.Unlock()
		for _, n := range names {
			am.queue = append(am.queue, queueItem{
				alerts:      []Alert{{Labels: map[string]string{"alertname": n}}},
				alertLabels: [][]prompb.Label{{{Name: "alertname", Value: n}}},
			})
			am.queuedAlerts++
		}
	}

	t.Run("queued alerts are sent on Close", func(t *testing.T) {
		var mu sync.Mutex
		var received []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var a []struct {
				Labels map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				t.Errorf("cannot unmarshal alerts: %s", err)
			}
			mu.Lock()
			for _, al := range a {
				received = append(received, al.Labels["alertname"])
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		am, err := NewAlertManager(srv.URL, func(_ Alert) string { return "" }, promauth.HTTPClientConfig{}, nil, 0)
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		enqueue(am, "a1", "a2")
		am.Close()

		mu.Lock()
		defer mu.Unlock()
		if exp := []string{"a1", "a2"}; !reflect.DeepEqual(received, exp) {
			t.Fatalf("unexpected received alerts; got %v; want %v", received, exp)
		}
		if n := am.metrics.alertsDropped.Get(); n != 0 {
			t.Fatalf("expected 0 dropped alerts; got %d", n)
		}
	})

	t.Run("queued alerts are dropped on flush timeout", func(t *testing.T) {
		blockCh := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-blockCh:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		defer close(blockCh)

		am, err := NewAlertManager(srv.URL, func(_ Alert) string { return "" }, promauth.HTTPClientConfig{}, nil, 100*time.Millisecond)
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		enqueue(am, "a1", "a2")
		start := time.Now()
		am.Close()
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("Close must be limited by the notifier timeout; took %s", d)
		}
		if n := am.metrics.alertsDropped.Get(); n != 2 {
			t.Fatalf("expected 2 dropped alerts; got %d", n)
		}
	})
}

func TestAlertManager_SendAfterClose(t *testing.T) {
	am, err := NewAlertManager("http://localhost", nil, promauth.HTTPClientConfig{}, nil, 0)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	am.Close()
	// double close must be safe
	am.Close()
	// Send after Close must not panic or block, and the alerts must be accounted as dropped
	am.Send([]Alert{{}}, [][]prompb.Label{{}}, nil)
	if n := am.metrics.alertsDropped.Get(); n != 1 {
		t.Fatalf("expected 1 dropped alert; got %d", n)
	}
}

func TestAlertManager_Addr(t *testing.T) {
	const addr = "http://localhost"
	am, err := NewAlertManager(addr, nil, promauth.HTTPClientConfig{}, nil, 0)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if am.Addr() != addr {
		t.Fatalf("expected to have %q; got %q", addr, am.Addr())
	}
}

func TestAlertManager_Send(t *testing.T) {
	const baUser, baPass = "foo", "bar"
	const headerKey, headerValue = "TenantID", "foo"
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatalf("should not be called")
	})
	c := -1
	mux.HandleFunc(alertManagerPath, func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok {
			t.Fatalf("unauthorized request")
		}
		if user != baUser || pass != baPass {
			t.Fatalf("wrong creds %q:%q; expected %q:%q", user, pass, baUser, baPass)
		}
		c++
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST method got %s", r.Method)
		}
		switch c {
		case 0:
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		case 1:
			if r.Header.Get(headerKey) != headerValue {
				t.Fatalf("expected header %q to be set to %q; got %q instead", headerKey, headerValue, r.Header.Get(headerKey))
			}
			w.WriteHeader(500)
		case 2:
			var a []struct {
				Labels       map[string]string `json:"labels"`
				StartsAt     time.Time         `json:"startsAt"`
				EndAt        time.Time         `json:"endsAt"`
				Annotations  map[string]string `json:"annotations"`
				GeneratorURL string            `json:"generatorURL"`
			}
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				t.Fatalf("can not unmarshal data into alert %s", err)
			}
			if len(a) != 1 {
				t.Fatalf("expected 1 alert in array got %d", len(a))
			}
			if a[0].GeneratorURL != "0/0" {
				t.Fatalf("expected 0/0 as generatorURL got %s", a[0].GeneratorURL)
			}
			if a[0].StartsAt.IsZero() {
				t.Fatalf("expected non-zero start time")
			}
			if a[0].EndAt.IsZero() {
				t.Fatalf("expected non-zero end time")
			}
			if len(a[0].Labels) != 1 {
				t.Fatalf("expected 1 labels got %d", len(a[0].Labels))
			}
			if len(a[0].Annotations) != 2 {
				t.Fatalf("expected 2 annotations got %d", len(a[0].Annotations))
			}
			if r.Header.Get(headerKey) != "bar" {
				t.Fatalf("expected header %q to be set to %q; got %q instead", headerKey, headerValue, r.Header.Get(headerKey))
			}
		case 3:
			var a []struct {
				Labels map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				t.Fatalf("can not unmarshal data into alert %s", err)
			}
			if len(a) != 1 {
				t.Fatalf("expected 1 alert in array got %d", len(a))
			}
			if len(a[0].Labels) != 3 {
				t.Fatalf("expected 3 labels got %d", len(a[0].Labels))
			}
			if a[0].Labels["env"] != "prod" {
				t.Fatalf("expected env label to be prod during relabeling, got %s", a[0].Labels["env"])
			}
			if r.Header.Get(headerKey) != "bar" {
				t.Fatalf("expected header %q to be set to %q; got %q instead", headerKey, "bar", r.Header.Get(headerKey))
			}
		case 4:
			var a []struct {
				Labels map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				t.Fatalf("can not unmarshal data into alert %s", err)
			}
			if len(a) != 1 {
				t.Fatalf("expected 1 alert in array got %d", len(a))
			}
		case 5:
			var a []struct {
				Labels map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				t.Fatalf("can not unmarshal data into alert %s", err)
			}
			if len(a) != 1 {
				t.Fatalf("expected 1 alert in array got %d", len(a))
			}
			envLabelValue := a[0].Labels["env"]
			wantLabel := "production"
			if envLabelValue != wantLabel {
				t.Fatalf("unexpected env label value want: %q; got: %q", wantLabel, envLabelValue)
			}
		case 6:
			var a []struct {
				Labels map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
				t.Fatalf("can not unmarshal data into alert %s", err)
			}
			if len(a) != 1 {
				t.Fatalf("expected 1 alert in array got %d", len(a))
			}
			envLabelValue := a[0].Labels["env"]
			wantLabel := "dev"
			if envLabelValue != wantLabel {
				t.Fatalf("unexpected env label value want: %q; got: %q", wantLabel, envLabelValue)
			}

		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	aCfg := promauth.HTTPClientConfig{
		BasicAuth: &promauth.BasicAuthConfig{
			Username: baUser,
			Password: promauth.NewSecret(baPass),
		},
		Headers: []string{fmt.Sprintf("%s:%s", headerKey, headerValue)},
	}
	parsedConfigs, err := promrelabel.ParseRelabelConfigsData([]byte(`
- action: drop
  if: '{tenant="0"}'
  regex: ".*"
- target_label: "env"
  replacement: "prod"
  if: '{tenant="1"}'
`))
	if err != nil {
		t.Fatalf("unexpected error when parse relabeling config: %s", err)
	}
	am, err := NewAlertManager(srv.URL+alertManagerPath, func(alert Alert) string {
		return strconv.FormatUint(alert.GroupID, 10) + "/" + strconv.FormatUint(alert.ID, 10)
	}, aCfg, parsedConfigs, 0)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if err := am.deliverBatch(context.Background(), []Alert{{Labels: map[string]string{"a": "b"}}}, [][]prompb.Label{{{Name: "a", Value: "b"}}}, nil); err == nil {
		t.Fatalf("expected connection error got nil")
	}

	if err := am.deliverBatch(context.Background(), []Alert{{Labels: map[string]string{"a": "b"}}}, [][]prompb.Label{{{Name: "a", Value: "b"}}}, nil); err == nil {
		t.Fatalf("expected wrong http code error got nil")
	}

	if err := am.deliverBatch(context.Background(), []Alert{{
		GroupID:     0,
		Name:        "alert0",
		Start:       time.Now().UTC(),
		End:         time.Now().UTC(),
		Labels:      map[string]string{"alertname": "alert0"},
		Annotations: map[string]string{"a": "b", "c": "d"},
	}}, [][]prompb.Label{{{Name: "alertname", Value: "alert0"}}}, map[string]string{headerKey: "bar"}); err != nil {
		t.Fatalf("unexpected error %s", err)
	}

	if err := am.deliverBatch(context.Background(), []Alert{
		// drop tenant0 alert message during relabeling
		{
			Name:   "alert1",
			Labels: map[string]string{"rule": "test", "tenant": "0"},
		},
		{
			Name:   "alert2",
			Labels: map[string]string{"rule": "test", "tenant": "1"},
		},
	}, [][]prompb.Label{{{Name: "rule", Value: "test"}, {Name: "tenant", Value: "0"}}, {{Name: "rule", Value: "test"}, {Name: "tenant", Value: "1"}}}, map[string]string{headerKey: "bar"}); err != nil {
		t.Fatalf("unexpected error %s", err)
	}

	if err := am.deliverBatch(context.Background(), []Alert{
		{
			Name:   "alert1",
			Labels: map[string]string{"rule": "test"},
		},
		{
			Name:   "alert2",
			Labels: map[string]string{},
		},
	}, [][]prompb.Label{{{Name: "rule", Value: "test"}}, {{}}}, map[string]string{}); err != nil {
		t.Fatalf("unexpected error %s", err)
	}

	if c != 4 {
		t.Fatalf("expected 4 calls(count from zero) to server got %d", c)
	}

	// test shared alert labels modification
	// relabel configs must set different values
	// and do not modify shared
	am1ParsedConfigs, err := promrelabel.ParseRelabelConfigsData([]byte(`
- target_label: "env"
  replacement: "production"
  if: '{env="unset"}'
`))
	if err != nil {
		t.Fatalf("unexpected error when parse relabeling config: %s", err)
	}
	am2Parsed2Configs, err := promrelabel.ParseRelabelConfigsData([]byte(`
- target_label: "env"
  replacement: "dev"
  if: '{env="unset"}'
`))
	if err != nil {
		t.Fatalf("unexpected error when parse relabeling config: %s", err)
	}
	mustBuildAlertManager := func(t *testing.T, pc *promrelabel.ParsedConfigs) *AlertManager {
		t.Helper()
		newAm, err := NewAlertManager(srv.URL+alertManagerPath, func(alert Alert) string {
			return strconv.FormatUint(alert.GroupID, 10) + "/" + strconv.FormatUint(alert.ID, 10)
		}, aCfg, pc, 0)
		if err != nil {
			t.Fatalf("unexpected build alertmanager error: %s", err)
		}
		return newAm
	}
	assertCalls := func(t *testing.T, want int) {
		t.Helper()
		if c != want {
			t.Fatalf("expected %d calls(count from zero) to server got %d", want, c)
		}
	}
	am1 := mustBuildAlertManager(t, am1ParsedConfigs)
	defer am1.Close()
	am2 := mustBuildAlertManager(t, am2Parsed2Configs)
	defer am2.Close()
	alertsToSend := []Alert{
		{
			Name:   "alert2",
			Labels: map[string]string{"rule": "test", "tenant": "1"},
		},
	}
	alertsLabels := [][]prompb.Label{
		{
			{Name: "rule", Value: "test"},
			{Name: "tenant", Value: "1"},
			{Name: "env", Value: "unset"},
		},
	}
	headersToSend := map[string]string{headerKey: "bar"}
	if err := am1.deliverBatch(t.Context(), alertsToSend, alertsLabels, headersToSend); err != nil {
		t.Fatalf("unexpected Send error %s", err)
	}
	assertCalls(t, 5)
	if err := am2.deliverBatch(t.Context(), alertsToSend, alertsLabels, headersToSend); err != nil {
		t.Fatalf("unexpected Send error %s", err)
	}
	assertCalls(t, 6)

}
