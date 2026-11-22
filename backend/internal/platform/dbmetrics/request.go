package dbmetrics

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm/logger"
)

type requestKey struct{}
type requestSQL struct {
	queries  prometheus.Counter
	duration prometheus.Observer
}
type RequestMetrics struct {
	queries  *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewRequestMetrics records only SQL carrying an HTTP request context. Periodic
// control renewals and probes are excluded; labels use Gin's static route.
func NewRequestMetrics(reg prometheus.Registerer) *RequestMetrics {
	m := &RequestMetrics{
		queries:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "bx_http_business_sql_total", Help: "Business SQL statements attributed to HTTP routes, excluding background control reads."}, []string{"method", "route"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "bx_http_business_sql_seconds", Help: "Business SQL duration attributed to HTTP routes.", Buckets: prometheus.DefBuckets}, []string{"method", "route"}),
	}
	reg.MustRegister(m.queries, m.duration)
	return m
}
func (m *RequestMetrics) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		counter := &requestSQL{queries: m.queries.WithLabelValues(c.Request.Method, route), duration: m.duration.WithLabelValues(c.Request.Method, route)}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestKey{}, counter))
		c.Next()
	}
}

type requestLogger struct{ logger.Interface }

func TrackRequests(base logger.Interface) logger.Interface { return requestLogger{base} }
func (l requestLogger) LogMode(level logger.LogLevel) logger.Interface {
	return requestLogger{l.Interface.LogMode(level)}
}
func (l requestLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if counter, ok := ctx.Value(requestKey{}).(*requestSQL); ok {
		counter.queries.Inc()
		counter.duration.Observe(time.Since(begin).Seconds())
	}
	l.Interface.Trace(ctx, begin, fc, err)
}
