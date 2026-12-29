// Commande server : démarre le service.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/reflection"

	berthv1 "github.com/omar-el-om/berth-service-reservation/gen/berth/v1"
	"github.com/omar-el-om/berth-service-reservation/internal/booking"
	"github.com/omar-el-om/berth-service-reservation/internal/config"
	"github.com/omar-el-om/berth-service-reservation/internal/grpcapi"
	"github.com/omar-el-om/berth-service-reservation/internal/postgres"
	"github.com/omar-el-om/berth-service-reservation/internal/redisx"
	"github.com/omar-el-om/berth-service-reservation/internal/telemetry"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("arrêt sur erreur", "error", err)
		os.Exit(1)
	}
	log.Info("arrêt propre")
}

func run(ctx context.Context, log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	metrics := telemetry.New()

	poolConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("DATABASE_URL: %w", err)
	}
	poolConfig.MaxConns = int32(min(cfg.DatabaseConns, 500))
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool); err != nil {
		return fmt.Errorf("migration: %w", err)
	}
	metrics.WatchPool(pool)

	rdb := redis.NewClient(&redis.Options{
		Addr: cfg.RedisAddr, Password: cfg.RedisPassword,
		// Délais courts : un Redis en panne ne doit pas ralentir le service.
		DialTimeout: time.Second, ReadTimeout: 300 * time.Millisecond,
		WriteTimeout: 300 * time.Millisecond, MaxRetries: 1,
	})
	defer func() { _ = rdb.Close() }()

	var cache booking.Cache = redisx.NoCache{}
	if cfg.CacheEnabled {
		cache = redisx.NewCache(rdb, log, metrics.CacheRead)
	}
	service := booking.NewService(postgres.NewStore(pool), cache, log)
	hub := grpcapi.NewHub()
	go postgres.Listen(ctx, cfg.DatabaseURL, log, func(ctx context.Context, e booking.Event) {
		service.OnEvent(ctx, e)
		hub.Publish(e)
	}, hub.DisconnectAll)

	guard := &grpcapi.Guard{
		Tokens: cfg.Tokens, Metrics: metrics, Log: log,
		Limiter: redisx.NewLimiter(rdb, cfg.RatePerSecond, cfg.RateBurst),
	}
	server := grpc.NewServer(
		grpc.UnaryInterceptor(guard.Unary),
		grpc.StreamInterceptor(guard.Stream),
		grpc.MaxRecvMsgSize(64<<10),
		// Les connexions se renouvellent : le trafic se répartit sur les nouvelles instances.
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionAge: 10 * time.Minute, MaxConnectionAgeGrace: 30 * time.Second}),
	)
	berthv1.RegisterBerthServiceServer(server, grpcapi.NewServer(service, hub, metrics, log))
	healthServer := health.NewServer()
	healthv1.RegisterHealthServer(server, healthServer)
	if cfg.Reflection {
		reflection.Register(server)
	}

	listener, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	admin := &http.Server{Addr: cfg.HTTPAddr, Handler: adminHandler(metrics, pool),
		ReadHeaderTimeout: 5 * time.Second}

	failed := make(chan error, 2)
	go func() { failed <- server.Serve(listener) }()
	go func() {
		if err := admin.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	log.Info("service prêt", "grpc", cfg.GRPCAddr, "http", cfg.HTTPAddr, "cache", cfg.CacheEnabled)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	// Arrêt en douceur : plus de nouveau trafic, puis fin des appels en cours.
	healthServer.Shutdown()
	hub.DisconnectAll()
	done := make(chan struct{})
	go func() { server.GracefulStop(); close(done) }()
	select {
	case <-done:
	case <-time.After(cfg.ShutdownTimeout):
		log.Warn("délai dépassé, arrêt forcé")
		server.Stop()
	}
	closing, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return admin.Shutdown(closing)
}

func adminHandler(metrics *telemetry.Metrics, pool *pgxpool.Pool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// Redis n'est pas vérifié : sans lui, le service est plus lent mais correct.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			http.Error(w, "PostgreSQL injoignable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}
