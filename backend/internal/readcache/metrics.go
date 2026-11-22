package readcache

import "github.com/prometheus/client_golang/prometheus"

type Metrics struct {
	requests, scripts, records *prometheus.CounterVec
	snapshot, queue            prometheus.Histogram
	fallback                   prometheus.Gauge
}

func (c *Cache) Register(reg prometheus.Registerer) {
	c.metrics = &Metrics{
		records:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "bx_read_cache_records_total", Help: "Redis proof validation outcomes."}, []string{"scope", "result"}),
		snapshot: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "bx_read_cache_snapshot_seconds", Help: "Authoritative repeatable-read snapshot duration.", Buckets: prometheus.DefBuckets}),
		queue:    prometheus.NewHistogram(prometheus.HistogramOpts{Name: "bx_read_cache_queue_seconds", Help: "Time waiting for authoritative fallback capacity.", Buckets: prometheus.DefBuckets}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "bx_read_cache_requests_total", Help: "Conditional reads and authoritative fallback outcomes."}, []string{"scope", "result"}),
		scripts:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "bx_read_cache_scripts_total", Help: "Redis version protocol results."}, []string{"operation", "result"}),
		fallback: prometheus.NewGauge(prometheus.GaugeOpts{Name: "bx_read_cache_fallback_active", Help: "Current bounded authoritative snapshot loads."}),
	}
	reg.MustRegister(c.metrics.requests, c.metrics.scripts, c.metrics.records, c.metrics.snapshot, c.metrics.queue, c.metrics.fallback)
}
func (c *Cache) count(scope, result string) {
	if c.metrics != nil {
		c.metrics.requests.WithLabelValues(scope, result).Inc()
	}
}

func (c *Cache) record(scope, result string) {
	if c.metrics != nil {
		c.metrics.records.WithLabelValues(scope, result).Inc()
	}
}
