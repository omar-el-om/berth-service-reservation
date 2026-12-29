// Package telemetry déclare les mesures lues par Prometheus.
package telemetry

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

type Metrics struct {
	Registry *prometheus.Registry
	Requests *prometheus.HistogramVec
	Cache    *prometheus.CounterVec
	Watchers prometheus.Gauge
}

func New() *Metrics {
	m := &Metrics{
		Registry: prometheus.NewRegistry(),
		Requests: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "berth_request_duration_seconds",
			Help:    "Durée des appels gRPC.",
			Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5},
		}, []string{"method", "code"}),
		Cache: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "berth_cache_reads_total",
			Help: "Lectures du cache : hit, miss ou error.",
		}, []string{"result"}),
		Watchers: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "berth_watchers",
			Help: "Clients qui suivent les réservations en direct.",
		}),
	}
	m.Registry.MustRegister(m.Requests, m.Cache, m.Watchers,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

func (m *Metrics) CacheRead(result string) { m.Cache.WithLabelValues(result).Inc() }

func (m *Metrics) WatchPool(pool *pgxpool.Pool) {
	gauge := func(name, help string, value func(*pgxpool.Stat) float64) {
		m.Registry.MustRegister(prometheus.NewGaugeFunc(
			prometheus.GaugeOpts{Name: name, Help: help},
			func() float64 { return value(pool.Stat()) }))
	}
	gauge("berth_db_connections_used", "Connexions PostgreSQL occupées.",
		func(s *pgxpool.Stat) float64 { return float64(s.AcquiredConns()) })
	gauge("berth_db_connections_max", "Connexions PostgreSQL autorisées.",
		func(s *pgxpool.Stat) float64 { return float64(s.MaxConns()) })
}
