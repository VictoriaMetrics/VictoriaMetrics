package notifier

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/VictoriaMetrics/metrics"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmalert/vmalertutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promauth"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promrelabel"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

// AlertManager represents integration provider with Prometheus alert manager
// https://github.com/prometheus/alertmanager
type AlertManager struct {
	addr    *url.URL
	argFunc AlertURLGenerator
	client  *http.Client
	timeout time.Duration

	authCfg *promauth.Config
	// stores already parsed RelabelConfigs object
	relabelConfigs *promrelabel.ParsedConfigs

	metrics *notifierMetrics

	// maxQueueSize is the max number of alerts to keep in queue.
	maxQueueSize int
	// maxBatchSize is the max number of alerts to send in a single request.
	maxBatchSize int

	// mu protects fields below
	mu           sync.Mutex
	queue        []queueItem
	queuedAlerts int
	lastError    string
	closed       bool

	notifyCh chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// queueItem holds alerts passed to a single Send call
type queueItem struct {
	alerts      []Alert
	alertLabels [][]prompb.Label
	headers     map[string]string
}

type notifierMetrics struct {
	set *metrics.Set

	alertsSent         *metrics.Counter
	alertsSendErrors   *metrics.Counter
	alertsDropped      *metrics.Counter
	alertsSendDuration *metrics.Histogram
}

func newNotifierMetrics(addr string, queueSizeFn func() float64) *notifierMetrics {
	set := metrics.NewSet()
	metrics.RegisterSet(set)

	nm := &notifierMetrics{
		set:                set,
		alertsSent:         set.NewCounter(fmt.Sprintf("vmalert_alerts_sent_total{addr=%q}", addr)),
		alertsSendErrors:   set.NewCounter(fmt.Sprintf("vmalert_alerts_send_errors_total{addr=%q}", addr)),
		alertsDropped:      set.NewCounter(fmt.Sprintf("vmalert_alerts_dropped_total{addr=%q}", addr)),
		alertsSendDuration: set.NewHistogram(fmt.Sprintf("vmalert_alerts_send_duration_seconds{addr=%q}", addr)),
	}
	if queueSizeFn != nil {
		set.NewGauge(fmt.Sprintf("vmalert_alerts_queue_size{addr=%q}", addr), queueSizeFn)
	}
	return nm
}

func (nm *notifierMetrics) close() {
	metrics.UnregisterSet(nm.set, true)
}

// Close is a destructor method for AlertManager
func (am *AlertManager) Close() {
	am.mu.Lock()
	if am.closed {
		am.mu.Unlock()
		return
	}
	am.closed = true
	am.mu.Unlock()

	am.cancel()
	am.wg.Wait()

	// send the remaining queued alerts
	am.flushOnClose()

	am.mu.Lock()
	if n := am.queuedAlerts; n > 0 {
		am.metrics.alertsDropped.Add(n)
	}
	am.queue = nil
	am.queuedAlerts = 0
	am.mu.Unlock()

	am.metrics.close()
}

// Addr returns address where alerts are sent.
func (am *AlertManager) Addr() string {
	if *showNotifierURL {
		return am.addr.String()
	}
	return am.addr.Redacted()
}

// LastError returns error that occurred during last attempt to send data
func (am *AlertManager) LastError() string {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.lastError
}

func (am *AlertManager) setLastError(err error) {
	am.mu.Lock()
	if err == nil {
		am.lastError = ""
	} else {
		am.lastError = err.Error()
	}
	am.mu.Unlock()
}

// Send puts alerts into the queue for asynchronous delivery and returns immediately.
//
// If the queue is full, then the oldest queued alerts are dropped.
func (am *AlertManager) Send(alerts []Alert, alertLabels [][]prompb.Label, headers map[string]string) {
	if len(alerts) != len(alertLabels) {
		logger.Panicf("BUG: unexpected number of alertLabels; got %d; want %d", len(alertLabels), len(alerts))
	}
	if len(alerts) == 0 {
		return
	}

	am.mu.Lock()
	if am.closed {
		am.mu.Unlock()
		am.metrics.alertsDropped.Add(len(alerts))
		return
	}
	am.queue = append(am.queue, queueItem{
		alerts:      alerts,
		alertLabels: alertLabels,
		headers:     headers,
	})
	am.queuedAlerts += len(alerts)
	dropped := 0
	// maxQueueSize is a soft limit,
	// the oldest items are dropped as a whole,
	// the most recent item is always kept, so the queue may exceed maxQueueSize if a single Send passes more alerts.
	// This keeps alerts from a single rule evaluation together.
	for am.queuedAlerts > am.maxQueueSize && len(am.queue) > 1 {
		n := len(am.queue[0].alerts)
		am.queue[0] = queueItem{}
		am.queue = am.queue[1:]
		am.queuedAlerts -= n
		dropped += n
	}
	am.mu.Unlock()

	if dropped > 0 {
		am.metrics.alertsDropped.Add(dropped)
		logger.Warnf("notifier %q: dropped %d oldest alerts because the queue is full; "+
			"consider increasing -notifier.maxQueueSize or check the notifier availability", am.Addr(), dropped)
	}

	select {
	case am.notifyCh <- struct{}{}:
	default:
	}
}

func (am *AlertManager) runWorker() {
	for {
		select {
		case <-am.ctx.Done():
			return
		case <-am.notifyCh:
		}
		for am.ctx.Err() == nil {
			item, ok := am.nextBatch()
			if !ok {
				break
			}
			if err := am.deliverBatch(am.ctx, item.alerts, item.alertLabels, item.headers); err != nil {
				if am.ctx.Err() != nil {
					// The request was interrupted by Close. Return the alerts to the queue, so flushOnClose could send them.
					am.requeue(item)
					break
				}
				logger.Errorf("failed to send %d alerts to %q: %s", len(item.alerts), am.Addr(), err)
			}
		}
	}
}

// flushOnClose sends the queued alerts on Close within the notifier timeout.
// Alerts left in the queue after the timeout are accounted as dropped by Close.
func (am *AlertManager) flushOnClose() {
	timeout := am.timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	for {
		item, ok := am.nextBatch()
		if !ok {
			return
		}
		if err := am.deliverBatch(ctx, item.alerts, item.alertLabels, item.headers); err != nil {
			if ctx.Err() != nil {
				// flush timeout is exceeded, return the alerts to the queue
				am.requeue(item)
				return
			}
			logger.Errorf("failed to send %d alerts to %q on shutdown: %s", len(item.alerts), am.Addr(), err)
		}
	}
}

// requeue puts the item back to the head of the queue.
func (am *AlertManager) requeue(item queueItem) {
	am.mu.Lock()
	am.queue = slices.Insert(am.queue, 0, item)
	am.queuedAlerts += len(item.alerts)
	am.mu.Unlock()
}

// nextBatch pops queued items and merges consecutive items with equal headers into a single batch
func (am *AlertManager) nextBatch() (queueItem, bool) {
	am.mu.Lock()
	defer am.mu.Unlock()

	if len(am.queue) == 0 {
		return queueItem{}, false
	}
	batch := am.queue[0]
	n := 1
	total := len(batch.alerts)
	for n < len(am.queue) {
		next := am.queue[n]
		// maxBatchSize is a soft limit,
		// the first item is always taken as a whole, even if it exceeds maxBatchSize.
		// This keeps alerts from a single rule evaluation in a single request.
		if total+len(next.alerts) > am.maxBatchSize || !maps.Equal(batch.headers, next.headers) {
			break
		}
		total += len(next.alerts)
		n++
	}
	if n > 1 {
		alerts := make([]Alert, 0, total)
		alertLabels := make([][]prompb.Label, 0, total)
		for _, item := range am.queue[:n] {
			alerts = append(alerts, item.alerts...)
			alertLabels = append(alertLabels, item.alertLabels...)
		}
		batch.alerts = alerts
		batch.alertLabels = alertLabels
	}
	clear(am.queue[:n])
	am.queue = am.queue[n:]
	am.queuedAlerts -= len(batch.alerts)
	return batch, true
}

// deliverBatch delivers alerts taken from the queue to Alertmanager
func (am *AlertManager) deliverBatch(ctx context.Context, alerts []Alert, alertLabels [][]prompb.Label, headers map[string]string) error {
	am.metrics.alertsSent.Add(len(alerts))
	startTime := time.Now()
	err := am.postAlerts(ctx, alerts, alertLabels, headers)
	am.metrics.alertsSendDuration.UpdateDuration(startTime)
	if err != nil {
		// request is interrupted by Close
		if errors.Is(err, context.Canceled) {
			return err
		}
		am.metrics.alertsSendErrors.Add(len(alerts))
	}
	am.setLastError(err)
	return err
}

// postAlerts applies the notifier relabeling to alerts and sends them to Alertmanager in a single HTTP request.
func (am *AlertManager) postAlerts(ctx context.Context, alerts []Alert, alertLabels [][]prompb.Label, headers map[string]string) error {
	if am.relabelConfigs != nil {
		// make a shallow copy of alerts and alert labels
		// to prevent possible data race
		tmpAlerts := make([]Alert, 0, len(alerts))
		tmpLabels := make([][]prompb.Label, 0, len(alertLabels))

		auxLabels := promutil.GetLabels()
		dstLabels := auxLabels.Labels[:0]
		defer func() {
			auxLabels.Labels = dstLabels
			promutil.PutLabels(auxLabels)
		}()
		for i, a := range alerts {
			dstLabelsLen := len(dstLabels)
			dstLabels = append(dstLabels, alertLabels[i]...)
			dstLabels = am.relabelConfigs.Apply(dstLabels, dstLabelsLen)
			if len(dstLabels) == dstLabelsLen {
				continue
			}
			tmpLabels = append(tmpLabels, dstLabels[dstLabelsLen:])
			tmpAlerts = append(tmpAlerts, a)
		}
		alerts = tmpAlerts
		alertLabels = tmpLabels
	}

	b := &bytes.Buffer{}
	writeamRequest(b, alerts, am.argFunc, alertLabels)

	req, err := http.NewRequest(http.MethodPost, am.addr.String(), b)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	if am.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, am.timeout)
		defer cancel()
	}

	req = req.WithContext(ctx)

	if am.authCfg != nil {
		err = am.authCfg.SetHeaders(req, true)
		if err != nil {
			return err
		}
	}
	// external headers have higher priority
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := am.client.Do(req)
	if err != nil {
		return err
	}

	defer func() { _ = resp.Body.Close() }()

	amURL := am.addr.Redacted()
	if *showNotifierURL {
		amURL = am.addr.String()
	}
	if resp.StatusCode/100 != 2 {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("failed to read response from %q: %w", amURL, err)
		}
		return fmt.Errorf("invalid SC %d from %q; response body: %s", resp.StatusCode, amURL, string(body))
	}
	return nil
}

// AlertURLGenerator returns URL to single alert by given name
type AlertURLGenerator func(Alert) string

const alertManagerPath = "/api/v2/alerts"

// NewAlertManager is a constructor for AlertManager
func NewAlertManager(alertManagerURL string, fn AlertURLGenerator, authCfg promauth.HTTPClientConfig,
	relabelCfg *promrelabel.ParsedConfigs, timeout time.Duration,
) (*AlertManager, error) {
	tls := &promauth.TLSConfig{}
	if authCfg.TLSConfig != nil {
		tls = authCfg.TLSConfig
	}
	tr, err := promauth.NewTLSTransport(tls.CertFile, tls.KeyFile, tls.CAFile, tls.ServerName, tls.InsecureSkipVerify, "vmalert_notifier")
	if err != nil {
		return nil, fmt.Errorf("failed to create transport for alertmanager URL=%q: %w", alertManagerURL, err)

	}

	ba := new(promauth.BasicAuthConfig)
	oauth := new(promauth.OAuth2Config)
	if authCfg.BasicAuth != nil {
		ba = authCfg.BasicAuth
	}
	if authCfg.OAuth2 != nil {
		oauth = authCfg.OAuth2
	}

	aCfg, err := vmalertutil.AuthConfig(
		vmalertutil.WithBasicAuth(ba.Username, ba.UsernameFile, ba.Password.String(), ba.PasswordFile),
		vmalertutil.WithBearer(authCfg.BearerToken.String(), authCfg.BearerTokenFile),
		vmalertutil.WithOAuth(oauth.ClientID, oauth.ClientSecret.String(), oauth.ClientSecretFile, oauth.TokenURL, strings.Join(oauth.Scopes, ";"), oauth.EndpointParams),
		vmalertutil.WithHeaders(strings.Join(authCfg.Headers, "^^")),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to configure auth: %w", err)
	}

	amURL, err := url.Parse(alertManagerURL)
	if err != nil {
		return nil, fmt.Errorf("provided incorrect notifier url: %w", err)
	}
	if !*showNotifierURL {
		alertManagerURL = amURL.Redacted()
	}
	ctx, cancel := context.WithCancel(context.Background())
	am := &AlertManager{
		addr:           amURL,
		argFunc:        fn,
		authCfg:        aCfg,
		relabelConfigs: relabelCfg,
		client: &http.Client{
			Transport: tr,
		},
		timeout:      timeout,
		maxQueueSize: *maxQueueSize,
		maxBatchSize: *maxBatchSize,
		notifyCh:     make(chan struct{}, 1),
		ctx:          ctx,
		cancel:       cancel,
	}
	am.metrics = newNotifierMetrics(alertManagerURL, func() float64 {
		am.mu.Lock()
		defer am.mu.Unlock()
		return float64(am.queuedAlerts)
	})
	am.wg.Go(am.runWorker)
	return am, nil
}
